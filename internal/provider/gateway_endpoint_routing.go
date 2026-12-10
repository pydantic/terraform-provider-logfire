// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"unicode/utf16"

	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

// gatewayRoutingStrategies are the values of `routing.strategy`. AI routing
// adds `ai` with its own attributes.
var gatewayRoutingStrategies = []string{"smart"}

const (
	gatewayRoutingMaxGroups    = 16
	gatewayRoutingMaxTargets   = 16
	gatewayRoutingMaxRules     = 32
	gatewayRoutingMaxProviders = 16
)

var gatewayRoutingIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

const gatewayRoutingIDMessage = "must start with a lowercase letter and contain at most 64 lowercase letters, digits, underscores, or hyphens"

// GatewayEndpointRoutingModel is the routing policy of an endpoint. The
// collections are Go values because a plan value is known at apply time.
// Validation converts the configuration into the same model and skips the
// whole policy when a collection is unknown.
type GatewayEndpointRoutingModel struct {
	Strategy       types.String                        `tfsdk:"strategy"`
	Groups         map[string]GatewayRoutingGroupModel `tfsdk:"groups"`
	ExposeDecision types.Bool                          `tfsdk:"expose_decision"`

	// Smart routing attributes.
	Rules         []GatewayRoutingRuleModel   `tfsdk:"rules"`
	Default       types.String                `tfsdk:"default"`
	GroupDefaults *GatewayRoutingOptionsModel `tfsdk:"group_defaults"`
}

// GatewayRoutingOptionsModel holds the Smart routing options of a group or of
// `group_defaults`.
type GatewayRoutingOptionsModel struct {
	Balance         types.String                       `tfsdk:"balance"`
	Health          *GatewayRoutingHealthModel         `tfsdk:"health"`
	CircuitBreaker  *GatewayRoutingCircuitBreakerModel `tfsdk:"circuit_breaker"`
	SessionAffinity types.String                       `tfsdk:"session_affinity"`
}

// GatewayRoutingGroupModel is an ordered fallback chain of targets.
type GatewayRoutingGroupModel struct {
	Description types.String                `tfsdk:"description"`
	Targets     []GatewayRoutingTargetModel `tfsdk:"targets"`
	GatewayRoutingOptionsModel
}

// GatewayRoutingTargetModel names an endpoint provider and a model.
type GatewayRoutingTargetModel struct {
	ProviderID types.String `tfsdk:"provider_id"`
	Model      types.String `tfsdk:"model"`
}

// GatewayRoutingRuleModel sends the requests that match a CEL expression to a
// group.
type GatewayRoutingRuleModel struct {
	ID    types.String `tfsdk:"id"`
	When  types.String `tfsdk:"when"`
	Group types.String `tfsdk:"group"`
}

// GatewayRoutingHealthModel turns live health on or off.
type GatewayRoutingHealthModel struct {
	Enabled            types.Bool    `tfsdk:"enabled"`
	DegradedErrorRate  types.Float64 `tfsdk:"degraded_error_rate"`
	UnhealthyErrorRate types.Float64 `tfsdk:"unhealthy_error_rate"`
	SlowLatencyRatio   types.Float64 `tfsdk:"slow_latency_ratio"`
}

// GatewayRoutingCircuitBreakerModel turns the circuit breaker on or off.
type GatewayRoutingCircuitBreakerModel struct {
	Enabled             types.Bool  `tfsdk:"enabled"`
	ConsecutiveFailures types.Int64 `tfsdk:"consecutive_failures"`
	CooldownSeconds     types.Int64 `tfsdk:"cooldown_seconds"`
}

func gatewayRoutingAttribute() schema.SingleNestedAttribute {
	groupAttributes := gatewayRoutingOptionAttributes(
		"Omit it to use the value of `group_defaults`, then the platform value.")
	groupAttributes["description"] = schema.StringAttribute{
		Optional: true,
		MarkdownDescription: "What the group is for, at most 500 UTF-16 code units. " +
			"Smart routing shows it in the Logfire UI and does not use it to route.",
		Validators: []validator.String{utf16LengthBetween(0, 500)},
	}
	groupAttributes["targets"] = schema.ListNestedAttribute{
		Required: true,
		MarkdownDescription: "Ordered fallback chain of 1 to 16 targets. The first target serves the request. " +
			"Each next target serves it when the target before it fails.",
		Validators: []validator.List{listvalidator.SizeBetween(1, gatewayRoutingMaxTargets)},
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"provider_id": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "UUID of an active entry of `providers`. " +
						"The plan fails when the provider is not listed or has `active = false`.",
					Validators: []validator.String{
						stringvalidator.RegexMatches(lowercaseUUIDPattern,
							"must be a lowercase provider UUID"),
					},
				},
				"model": schema.StringAttribute{
					Optional: true,
					MarkdownDescription: "Model that this target sends, at most 256 UTF-16 code units. " +
						"Omit it to send the model of the request. Logfire does not check the name.",
					Validators: []validator.String{utf16LengthBetween(1, 256)},
				},
			},
		},
	}
	return schema.SingleNestedAttribute{
		Optional: true,
		MarkdownDescription: "Routing policy of the endpoint. Omit it for weighted routing by provider `priority` and `weight`. " +
			"An omitted `routing` removes a policy that was made in the Logfire UI. " +
			"To leave routing to the UI, configure your lifecycle settings to ignore changes to `routing`. " +
			"Needs Logfire " + logclient.GatewayEndpointRoutingMinimumRelease + " or newer. " +
			"Currently in Early Access on Logfire Cloud (disabled on self-hosted instances).",
		Attributes: map[string]schema.Attribute{
			"strategy": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Routing strategy. The only value is `smart`, which routes by CEL rules.",
				Validators:          []validator.String{stringvalidator.OneOf(gatewayRoutingStrategies...)},
			},
			"groups": schema.MapNestedAttribute{
				Required: true,
				MarkdownDescription: "Target groups by group ID. A group ID starts with a lowercase letter " +
					"and has at most 64 lowercase letters, digits, underscores, or hyphens. " +
					"A changed policy has at most 16 groups. A policy that an older Logfire editor saved can " +
					"read as more groups, and the provider keeps it while `routing` stays unchanged.",
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.KeysAre(stringvalidator.RegexMatches(
						gatewayRoutingIDPattern, gatewayRoutingIDMessage)),
				},
				NestedObject: schema.NestedAttributeObject{Attributes: groupAttributes},
			},
			"expose_decision": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Whether each routed response carries the `pydantic-ai-gateway-routing` header, " +
					"which names the strategy, rule, group, and reason. Every key holder on the endpoint can read it. " +
					"Defaults to `false`.",
			},
			"rules": schema.ListNestedAttribute{
				Optional: true,
				MarkdownDescription: "Ordered list of at most 32 rules. The first rule whose `when` matches selects its group. " +
					"Omit it for a policy without rules.",
				Validators: []validator.List{listvalidator.SizeAtMost(gatewayRoutingMaxRules)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Rule ID, unique in the policy. It has the same format as a group ID.",
							Validators: []validator.String{stringvalidator.RegexMatches(
								gatewayRoutingIDPattern, gatewayRoutingIDMessage)},
						},
						"when": schema.StringAttribute{
							Required: true,
							MarkdownDescription: "CEL expression over the request, at most 4,096 bytes in UTF-8, " +
								"for example `request.stream`. Logfire compiles it at apply time.",
							Validators: []validator.String{stringvalidator.LengthBetween(1, 4096)},
						},
						"group": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Key of `groups` that serves a matched request.",
						},
					},
				},
			},
			"default": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Key of `groups` that serves a request that no rule matches. " +
					"Omit it to let the endpoint providers serve such a request by `priority` and `weight`.",
			},
			"group_defaults": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Routing options that each group uses unless the group sets its own.",
				Attributes: gatewayRoutingOptionAttributes(
					"Omit it to use the platform value."),
			},
		},
	}
}

// gatewayRoutingOptionAttributes returns the Smart routing options of a group
// or of `group_defaults`. inherit tells where an omitted option comes from.
func gatewayRoutingOptionAttributes(inherit string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"balance": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "`ordered` tries the targets in list order. `latency` prefers the targets with the " +
				"lowest measured latency and turns `health` on. The platform value is `ordered`. " + inherit,
			Validators: []validator.String{stringvalidator.OneOf("ordered", "latency")},
		},
		"session_affinity": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "`none`, `conversation`, or `end_user`. Keeps the requests of one conversation or " +
				"one end user on one target. It applies only while `health` is on or `balance` is `latency`. " + inherit,
			Validators: []validator.String{stringvalidator.OneOf("none", "conversation", "end_user")},
		},
		"health": schema.SingleNestedAttribute{
			Optional: true,
			MarkdownDescription: "Live health of the targets. The Gateway skips an unhealthy target. " +
				"The platform value is off. " + inherit,
			Attributes: map[string]schema.Attribute{
				"enabled": schema.BoolAttribute{
					Required:            true,
					MarkdownDescription: "Whether live health is on. With `false`, set no other attribute.",
				},
				"degraded_error_rate": schema.Float64Attribute{
					Optional: true,
					MarkdownDescription: "Error rate, greater than 0 and at most 1, at which a target is degraded. " +
						"It must be lower than `unhealthy_error_rate`. The platform value is 0.05.",
					Validators: []validator.Float64{float64validator.All(
						float64validator.AtMost(1), float64GreaterThan(0))},
				},
				"unhealthy_error_rate": schema.Float64Attribute{
					Optional: true,
					MarkdownDescription: "Error rate, greater than 0 and at most 1, at which a target is unhealthy. " +
						"The platform value is 0.25.",
					Validators: []validator.Float64{float64validator.All(
						float64validator.AtMost(1), float64GreaterThan(0))},
				},
				"slow_latency_ratio": schema.Float64Attribute{
					Optional: true,
					MarkdownDescription: "Latency ratio, from 1.2 to 10, at which a target counts as slow. " +
						"The platform value is 2.",
					Validators: []validator.Float64{float64validator.Between(1.2, 10)},
				},
			},
		},
		"circuit_breaker": schema.SingleNestedAttribute{
			Optional: true,
			MarkdownDescription: "Circuit breaker. The Gateway stops sending requests to a failing target " +
				"for a cooldown. The platform value is off. " + inherit,
			Attributes: map[string]schema.Attribute{
				"enabled": schema.BoolAttribute{
					Required:            true,
					MarkdownDescription: "Whether the circuit breaker is on. With `false`, set no other attribute.",
				},
				"consecutive_failures": schema.Int64Attribute{
					Optional: true,
					MarkdownDescription: "Number of failures in a row, from 1 to 20, that opens the circuit. " +
						"The platform value is 3.",
					Validators: []validator.Int64{int64validator.Between(1, 20)},
				},
				"cooldown_seconds": schema.Int64Attribute{
					Optional:            true,
					MarkdownDescription: "Seconds, from 5 to 300, that the circuit stays open. The platform value is 30.",
					Validators:          []validator.Int64{int64validator.Between(5, 300)},
				},
			},
		},
	}
}

// routingModel converts a routing value into the model. It returns nil when
// the value is null or unknown, or when a collection in it is unknown.
func routingModel(ctx context.Context, value types.Object) *GatewayEndpointRoutingModel {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	var routing GatewayEndpointRoutingModel
	if diags := value.As(ctx, &routing, basetypes.ObjectAsOptions{}); diags.HasError() {
		return nil
	}
	return &routing
}

// sortedGroupIDs returns the group IDs in a fixed order, so diagnostics come
// in the same order on each run.
func (m *GatewayEndpointRoutingModel) sortedGroupIDs() []string {
	ids := make([]string, 0, len(m.Groups))
	for id := range m.Groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// validateGatewayRouting checks the rules of the policy that the attribute
// validators cannot express. It skips each value that is unknown.
func validateGatewayRouting(routing *GatewayEndpointRoutingModel, diags *diag.Diagnostics) {
	root := path.Root("routing")
	defined := func(group types.String, at path.Path) {
		if group.IsNull() || group.IsUnknown() {
			return
		}
		if _, ok := routing.Groups[group.ValueString()]; !ok {
			diags.AddAttributeError(at, "Undefined routing group",
				fmt.Sprintf("Group %q is not a key of routing.groups.", group.ValueString()))
		}
	}

	ruleIDs := map[string]bool{}
	for i, rule := range routing.Rules {
		at := root.AtName("rules").AtListIndex(i)
		if !rule.ID.IsNull() && !rule.ID.IsUnknown() {
			if ruleIDs[rule.ID.ValueString()] {
				diags.AddAttributeError(at.AtName("id"), "Duplicate routing rule",
					fmt.Sprintf("Rule ID %q appears more than once.", rule.ID.ValueString()))
			}
			ruleIDs[rule.ID.ValueString()] = true
		}
		defined(rule.Group, at.AtName("group"))
	}
	defined(routing.Default, root.AtName("default"))

	if routing.GroupDefaults != nil {
		validateGatewayRoutingOptions(routing.GroupDefaults, root.AtName("group_defaults"), diags)
	}
	for _, groupID := range routing.sortedGroupIDs() {
		group := routing.Groups[groupID]
		at := root.AtName("groups").AtMapKey(groupID)
		validateGatewayRoutingOptions(&group.GatewayRoutingOptionsModel, at, diags)
		type pair struct{ provider, model string }
		pairs := map[pair]bool{}
		for i, target := range group.Targets {
			if target.ProviderID.IsUnknown() || target.Model.IsUnknown() {
				continue
			}
			key := pair{target.ProviderID.ValueString(), target.Model.ValueString()}
			if !target.Model.IsNull() {
				// A null model and the model "" never meet, because a model has at
				// least one character.
				key.model = "=" + key.model
			}
			if pairs[key] {
				diags.AddAttributeError(at.AtName("targets").AtListIndex(i),
					"Duplicate routing target",
					"Each provider and model pair may appear only once in a group.")
			}
			pairs[key] = true
		}
	}
}

// checkChangedGatewayRouting applies the limits that Logfire checks only on a
// changed policy. Logfire keeps a policy that a write sends back unchanged
// without these checks, because a policy that an older editor saved can read
// as more than 16 groups. It skips each value that is unknown.
func checkChangedGatewayRouting(routing *GatewayEndpointRoutingModel, diags *diag.Diagnostics) {
	root := path.Root("routing")
	if n := len(routing.Groups); n > gatewayRoutingMaxGroups {
		diags.AddAttributeError(root.AtName("groups"), "Too many routing groups",
			fmt.Sprintf("The policy has %d groups. A changed policy may have at most %d.",
				n, gatewayRoutingMaxGroups))
	}
	providers := map[string]bool{}
	for _, group := range routing.Groups {
		for _, target := range group.Targets {
			if target.ProviderID.IsUnknown() {
				continue
			}
			providers[target.ProviderID.ValueString()] = true
		}
	}
	if len(providers) > gatewayRoutingMaxProviders {
		diags.AddAttributeError(root.AtName("groups"), "Too many routing providers",
			fmt.Sprintf("The groups name %d distinct providers. A policy may name at most %d.",
				len(providers), gatewayRoutingMaxProviders))
	}
}

// validateGatewayRoutingOptions rejects numbers on a switched-off option.
// Logfire stores such an option as `false` and drops the numbers, so the next
// read would differ from the configuration. It skips a number that is unknown,
// because the number can resolve to null at apply time.
func validateGatewayRoutingOptions(options *GatewayRoutingOptionsModel, at path.Path, diags *diag.Diagnostics) {
	off := func(enabled types.Bool, name string, numbers ...attrValue) {
		if enabled.IsUnknown() || enabled.IsNull() || enabled.ValueBool() {
			return
		}
		if slices.ContainsFunc(numbers, func(v attrValue) bool { return !v.IsNull() && !v.IsUnknown() }) {
			diags.AddAttributeError(at.AtName(name), "Settings on a disabled option",
				name+" sets enabled = false, so it must not set any other attribute.")
		}
	}
	if h := options.Health; h != nil {
		off(h.Enabled, "health", h.DegradedErrorRate, h.UnhealthyErrorRate, h.SlowLatencyRatio)
		known := func(v types.Float64) bool { return !v.IsNull() && !v.IsUnknown() }
		// Logfire also compares a rate that the group sets with the rate that it
		// inherits. The plan checks only two rates of the same block.
		if known(h.DegradedErrorRate) && known(h.UnhealthyErrorRate) &&
			h.DegradedErrorRate.ValueFloat64() >= h.UnhealthyErrorRate.ValueFloat64() {
			diags.AddAttributeError(at.AtName("health").AtName("degraded_error_rate"), "Invalid health thresholds",
				fmt.Sprintf("`health.degraded_error_rate` must be lower than `health.unhealthy_error_rate` (%s).",
					strconv.FormatFloat(h.UnhealthyErrorRate.ValueFloat64(), 'g', -1, 64)))
		}
	}
	if cb := options.CircuitBreaker; cb != nil {
		off(cb.Enabled, "circuit_breaker", cb.ConsecutiveFailures, cb.CooldownSeconds)
	}
}

type attrValue interface {
	IsNull() bool
	IsUnknown() bool
}

// checkGatewayRoutingTargets reports each target whose provider is not an
// active entry of providers. It skips a target with an unknown provider ID.
// It reports a provider that is not listed only when every listed provider ID
// is known.
func checkGatewayRoutingTargets(ctx context.Context, routing *GatewayEndpointRoutingModel, providers types.Set, diags *diag.Diagnostics) {
	if providers.IsNull() || providers.IsUnknown() {
		return
	}
	active := map[string]types.Bool{}
	complete := true
	for _, element := range providers.Elements() {
		object, ok := element.(types.Object)
		if !ok || object.IsUnknown() {
			complete = false
			continue
		}
		var provider GatewayEndpointProviderModel
		if object.As(ctx, &provider, basetypes.ObjectAsOptions{}).HasError() ||
			provider.ProviderID.IsUnknown() {
			complete = false
			continue
		}
		active[provider.ProviderID.ValueString()] = provider.Active
	}
	for _, groupID := range routing.sortedGroupIDs() {
		for i, target := range routing.Groups[groupID].Targets {
			if target.ProviderID.IsUnknown() || target.ProviderID.IsNull() {
				continue
			}
			id := target.ProviderID.ValueString()
			at := path.Root("routing").AtName("groups").AtMapKey(groupID).
				AtName("targets").AtListIndex(i).AtName("provider_id")
			isActive, listed := active[id]
			switch {
			case !listed && complete:
				diags.AddAttributeError(at, "Routing target is not an endpoint provider",
					"Each routing target must name an active entry of providers. Provider "+id+" is not listed.")
			case listed && !isActive.IsUnknown() && !isActive.IsNull() && !isActive.ValueBool():
				diags.AddAttributeError(at, "Routing target is not an active endpoint provider",
					"Each routing target must name an active entry of providers. Provider "+id+" has active = false.")
			}
		}
	}
}

func (m *GatewayEndpointRoutingModel) apiOptional() nullable.Nullable[logclient.GatewayEndpointRoutingInput] {
	if m == nil {
		return nil
	}
	return nullable.NewNullableWithValue(m.apiInput())
}

func (m *GatewayEndpointRoutingModel) apiCleared() nullable.Nullable[logclient.GatewayEndpointRoutingInput] {
	if m == nil {
		return nullable.NewNullNullable[logclient.GatewayEndpointRoutingInput]()
	}
	return nullable.NewNullableWithValue(m.apiInput())
}

func (m *GatewayEndpointRoutingModel) apiInput() logclient.GatewayEndpointRoutingInput {
	exposeDecision := m.ExposeDecision.ValueBool()
	out := logclient.GatewayEndpointRoutingInput{
		Strategy:       logclient.GatewayRoutingStrategyInput(m.Strategy.ValueString()),
		Groups:         make(map[string]logclient.GatewayRoutingGroupInput, len(m.Groups)),
		ExposeDecision: &exposeDecision,
		Default:        optionalNullableString(m.Default),
	}
	if m.GroupDefaults != nil {
		out.GroupDefaults = nullable.NewNullableWithValue(logclient.GatewayRoutingGroupOptionsInput{
			Balance:         optionalNullableEnum[logclient.GatewayRoutingOptionsBalanceInput](m.GroupDefaults.Balance),
			Health:          m.GroupDefaults.healthInput(),
			CircuitBreaker:  m.GroupDefaults.circuitBreakerInput(),
			SessionAffinity: optionalNullableEnum[logclient.GatewayRoutingOptionsAffinityIn](m.GroupDefaults.SessionAffinity),
		})
	}
	for id, group := range m.Groups {
		targets := make([]logclient.GatewayRoutingTargetInput, 0, len(group.Targets))
		for _, target := range group.Targets {
			targets = append(targets, logclient.GatewayRoutingTargetInput{
				ProviderId: target.ProviderID.ValueString(),
				Model:      optionalNullableString(target.Model),
			})
		}
		out.Groups[id] = logclient.GatewayRoutingGroupInput{
			Description:     optionalNullableString(group.Description),
			Targets:         targets,
			Balance:         optionalNullableEnum[logclient.GatewayRoutingGroupBalanceInput](group.Balance),
			Health:          group.healthInput(),
			CircuitBreaker:  group.circuitBreakerInput(),
			SessionAffinity: optionalNullableEnum[logclient.GatewayRoutingGroupAffinityInput](group.SessionAffinity),
		}
	}
	if len(m.Rules) > 0 {
		rules := make([]logclient.GatewayRoutingRuleInput, 0, len(m.Rules))
		for _, rule := range m.Rules {
			rules = append(rules, logclient.GatewayRoutingRuleInput{
				Id: rule.ID.ValueString(), When: rule.When.ValueString(), Group: rule.Group.ValueString(),
			})
		}
		out.Rules = &rules
	}
	return out
}

func (m *GatewayRoutingOptionsModel) healthInput() nullable.Nullable[logclient.GatewayRoutingHealthInput] {
	if m == nil || m.Health == nil {
		return nil
	}
	h := m.Health
	return nullable.NewNullableWithValue(logclient.GatewayRoutingHealthInput{
		Enabled:            h.Enabled.ValueBool(),
		DegradedErrorRate:  optionalNullableFloat64(h.DegradedErrorRate),
		UnhealthyErrorRate: optionalNullableFloat64(h.UnhealthyErrorRate),
		SlowLatencyRatio:   optionalNullableFloat64(h.SlowLatencyRatio),
	})
}

func (m *GatewayRoutingOptionsModel) circuitBreakerInput() nullable.Nullable[logclient.GatewayRoutingCircuitBreakerInput] {
	if m == nil || m.CircuitBreaker == nil {
		return nil
	}
	cb := m.CircuitBreaker
	return nullable.NewNullableWithValue(logclient.GatewayRoutingCircuitBreakerInput{
		Enabled:             cb.Enabled.ValueBool(),
		ConsecutiveFailures: optionalNullableInt64(cb.ConsecutiveFailures),
		CooldownSeconds:     optionalNullableInt64(cb.CooldownSeconds),
	})
}

// gatewayRoutingFromAPI returns the model of a stored policy. Logfire reports
// an empty rule list for a policy without rules. The model keeps `rules` null
// in that case unless the prior value was an empty list, so an omitted `rules`
// shows no diff.
func gatewayRoutingFromAPI(in nullable.Nullable[logclient.GatewayEndpointRouting], prior *GatewayEndpointRoutingModel) *GatewayEndpointRoutingModel {
	routing, err := in.Get()
	if err != nil {
		return nil
	}
	out := &GatewayEndpointRoutingModel{
		Strategy:       types.StringValue(string(routing.Strategy)),
		Groups:         make(map[string]GatewayRoutingGroupModel, len(routing.Groups)),
		ExposeDecision: types.BoolValue(routing.ExposeDecision),
		Default:        nullableStringValue(routing.Default),
	}
	if gd, err := routing.GroupDefaults.Get(); err == nil {
		out.GroupDefaults = &GatewayRoutingOptionsModel{
			Balance:         nullableEnumValue(gd.Balance),
			Health:          gatewayRoutingHealthFromAPI(gd.Health),
			CircuitBreaker:  gatewayRoutingCircuitBreakerFromAPI(gd.CircuitBreaker),
			SessionAffinity: nullableEnumValue(gd.SessionAffinity),
		}
	}
	for id, group := range routing.Groups {
		targets := make([]GatewayRoutingTargetModel, 0, len(group.Targets))
		for _, target := range group.Targets {
			targets = append(targets, GatewayRoutingTargetModel{
				ProviderID: types.StringValue(target.ProviderId),
				Model:      nullableStringValue(target.Model),
			})
		}
		out.Groups[id] = GatewayRoutingGroupModel{
			Description: nullableStringValue(group.Description),
			Targets:     targets,
			GatewayRoutingOptionsModel: GatewayRoutingOptionsModel{
				Balance:         nullableEnumValue(group.Balance),
				Health:          gatewayRoutingHealthFromAPI(group.Health),
				CircuitBreaker:  gatewayRoutingCircuitBreakerFromAPI(group.CircuitBreaker),
				SessionAffinity: nullableEnumValue(group.SessionAffinity),
			},
		}
	}
	if len(routing.Rules) > 0 || (prior != nil && prior.Rules != nil) {
		out.Rules = make([]GatewayRoutingRuleModel, 0, len(routing.Rules))
	}
	for _, rule := range routing.Rules {
		out.Rules = append(out.Rules, GatewayRoutingRuleModel{
			ID:    types.StringValue(rule.Id),
			When:  types.StringValue(rule.When),
			Group: types.StringValue(rule.Group),
		})
	}
	return out
}

func gatewayRoutingHealthFromAPI(n nullable.Nullable[logclient.GatewayRoutingHealth]) *GatewayRoutingHealthModel {
	h, err := n.Get()
	if err != nil {
		return nil
	}
	return &GatewayRoutingHealthModel{
		Enabled:            types.BoolValue(h.Enabled),
		DegradedErrorRate:  nullableFloat64Value(h.DegradedErrorRate),
		UnhealthyErrorRate: nullableFloat64Value(h.UnhealthyErrorRate),
		SlowLatencyRatio:   nullableFloat64Value(h.SlowLatencyRatio),
	}
}

func gatewayRoutingCircuitBreakerFromAPI(n nullable.Nullable[logclient.GatewayRoutingCircuitBreaker]) *GatewayRoutingCircuitBreakerModel {
	cb, err := n.Get()
	if err != nil {
		return nil
	}
	return &GatewayRoutingCircuitBreakerModel{
		Enabled:             types.BoolValue(cb.Enabled),
		ConsecutiveFailures: nullableInt64Value(cb.ConsecutiveFailures),
		CooldownSeconds:     nullableInt64Value(cb.CooldownSeconds),
	}
}

// utf16LengthBetweenValidator counts UTF-16 code units, as the Gateway does.
// A character outside the Basic Multilingual Plane counts twice.
type utf16LengthBetweenValidator struct{ min, max int }

func utf16LengthBetween(minimum, maximum int) validator.String {
	return utf16LengthBetweenValidator{min: minimum, max: maximum}
}

func (v utf16LengthBetweenValidator) Description(context.Context) string {
	return fmt.Sprintf("length must be from %d to %d UTF-16 code units", v.min, v.max)
}

func (v utf16LengthBetweenValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v utf16LengthBetweenValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if n := len(utf16.Encode([]rune(req.ConfigValue.ValueString()))); n < v.min || n > v.max {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid length",
			fmt.Sprintf("Attribute %s %s, got %d.", req.Path, v.Description(ctx), n))
	}
}

// float64GreaterThanValidator rejects a value at or below its bound.
type float64GreaterThanValidator struct{ bound float64 }

func float64GreaterThan(bound float64) validator.Float64 {
	return float64GreaterThanValidator{bound: bound}
}

func (v float64GreaterThanValidator) Description(context.Context) string {
	return fmt.Sprintf("value must be greater than %g", v.bound)
}

func (v float64GreaterThanValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v float64GreaterThanValidator) ValidateFloat64(ctx context.Context, req validator.Float64Request, resp *validator.Float64Response) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if req.ConfigValue.ValueFloat64() <= v.bound {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value",
			fmt.Sprintf("Attribute %s %s, got %g.", req.Path, v.Description(ctx), req.ConfigValue.ValueFloat64()))
	}
}
