// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

const defaultGatewayEndpointWeight = 1.0

type GatewayEndpointResource struct{ configured }

// GatewayEndpointModel stores the endpoint and its complete provider
// configuration.
type GatewayEndpointModel struct {
	ID          types.String                   `tfsdk:"id"`
	Slug        types.String                   `tfsdk:"slug"`
	Description types.String                   `tfsdk:"description"`
	Providers   []GatewayEndpointProviderModel `tfsdk:"providers"`
	Routing     *GatewayEndpointRoutingModel   `tfsdk:"routing"`
	CreatedAt   types.String                   `tfsdk:"created_at"`
}

// GatewayEndpointProviderModel assigns one Gateway provider to the endpoint.
type GatewayEndpointProviderModel struct {
	ProviderID types.String  `tfsdk:"provider_id"`
	Priority   types.Int64   `tfsdk:"priority"`
	Weight     types.Float64 `tfsdk:"weight"`
	Active     types.Bool    `tfsdk:"active"`
}

func (r *GatewayEndpointResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gateway_endpoint"
}

// Create stores the endpoint and its providers in one request.
func (r *GatewayEndpointResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan GatewayEndpointModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.client.CreateGatewayEndpoint(ctx, logclient.GatewayEndpointCreate{
		Slug:        plan.Slug.ValueString(),
		Description: optionalNullableString(plan.Description),
		Providers:   plan.apiProviders(),
		Routing:     plan.Routing.apiOptional(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Create Gateway endpoint failed", err.Error()+
			". A failed request may have stored the endpoint. Check the endpoint list and import it by slug before retrying if the slug already exists.")
		return
	}
	resp.Diagnostics.Append(plan.refresh(out)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GatewayEndpointResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GatewayEndpointModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	out, err := r.client.GetGatewayEndpoint(ctx, state.ID.ValueString())
	if logclient.IsNotFoundError(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Read Gateway endpoint failed", err.Error())
		return
	}
	resp.Diagnostics.Append(state.refresh(out)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update replaces the whole endpoint in one request when the routing changes,
// so a change of providers and routing has no order. Otherwise it patches the
// description and replaces the providers, each only when it changed. Those
// requests leave the stored routing as it is, so an apply with an unchanged
// routing does not restore a policy that someone edited after the plan. An
// instance that predates the routing API supports them.
func (r *GatewayEndpointResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state GatewayEndpointModel
	var planProviders, stateProviders types.Set
	var planRouting, stateRouting types.Object
	providersPath := path.Root("providers")
	routingPath := path.Root("routing")
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(
		req.Plan.GetAttribute(ctx, providersPath, &planProviders)...)
	resp.Diagnostics.Append(
		req.State.GetAttribute(ctx, providersPath, &stateProviders)...)
	resp.Diagnostics.Append(
		req.Plan.GetAttribute(ctx, routingPath, &planRouting)...)
	resp.Diagnostics.Append(
		req.State.GetAttribute(ctx, routingPath, &stateRouting)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if missingID(state.ID, &resp.Diagnostics) {
		return
	}
	id := state.ID.ValueString()
	var out *logclient.GatewayEndpointRead
	var err error
	if !planRouting.Equal(stateRouting) {
		out, err = r.client.ReplaceGatewayEndpoint(ctx, id,
			logclient.GatewayEndpointReplace{
				Description: clearedNullableString(plan.Description),
				Providers:   plan.apiProviders(),
				Routing:     plan.Routing.apiCleared(),
			})
		if logclient.IsRoutingChangedError(err) {
			resp.Diagnostics.AddError("Gateway endpoint routing changed during the apply",
				"Someone changed the routing of this endpoint, for example in the Logfire UI, while Logfire stored "+
					"the update. Logfire stored nothing. Run terraform apply again. Its plan shows the current routing. "+
					err.Error())
			return
		}
		if err != nil {
			resp.Diagnostics.AddError("Update Gateway endpoint failed",
				err.Error())
			return
		}
		resp.Diagnostics.Append(plan.refresh(out)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	if !plan.Description.Equal(state.Description) {
		out, err = r.client.UpdateGatewayEndpoint(ctx, id,
			logclient.GatewayEndpointUpdate{
				Description: clearedNullableString(plan.Description),
			})
		if err != nil {
			resp.Diagnostics.AddError("Update Gateway endpoint failed",
				err.Error())
			return
		}
	}
	if !planProviders.Equal(stateProviders) {
		out, err = r.client.ReplaceGatewayEndpointProviders(ctx, id,
			plan.apiProviders())
		if err != nil {
			resp.Diagnostics.AddError("Replace Gateway endpoint providers failed",
				err.Error())
			return
		}
	}
	if out == nil {
		out, err = r.client.GetGatewayEndpoint(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Read Gateway endpoint failed", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(plan.refresh(out)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// ModifyPlan checks that each routing target names an active entry of
// providers. It skips a target whose provider ID is unknown, because a
// provider that the same apply creates has no ID at plan time. Logfire then
// checks the target at apply time. A changed routing also gets the limits that
// Logfire checks only on a change.
func (r *GatewayEndpointResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var routing, prior types.Object
	var providers types.Set
	resp.Diagnostics.Append(
		req.Plan.GetAttribute(ctx, path.Root("routing"), &routing)...)
	resp.Diagnostics.Append(
		req.Plan.GetAttribute(ctx, path.Root("providers"), &providers)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(
			req.State.GetAttribute(ctx, path.Root("routing"), &prior)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	model := routingModel(ctx, routing)
	if model == nil {
		return
	}
	checkGatewayRoutingTargets(ctx, model, providers, &resp.Diagnostics)
	if routingChanged(ctx, routing, prior) {
		checkChangedGatewayRouting(model, &resp.Diagnostics)
	}
}

// routingChanged reports whether the planned routing differs from the prior
// routing. A new policy is a change. A routing with an unknown value can
// resolve to the prior routing, so it is not a known change, and Logfire
// applies its limits at apply time.
func routingChanged(ctx context.Context, routing, prior types.Object) bool {
	if prior.IsNull() {
		return true
	}
	value, err := routing.ToTerraformValue(ctx)
	if err != nil || !value.IsFullyKnown() {
		return false
	}
	return !routing.Equal(prior)
}

func (r *GatewayEndpointResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GatewayEndpointModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if missingID(state.ID, &resp.Diagnostics) {
		return
	}
	err := r.client.DeleteGatewayEndpoint(ctx, state.ID.ValueString())
	if err != nil && !logclient.IsNotFoundError(err) {
		resp.Diagnostics.AddError("Delete Gateway endpoint failed", err.Error())
	}
}

// ImportState imports an endpoint by its UUID or its organization-unique slug.
func (r *GatewayEndpointResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		resp.Diagnostics.AddError("Missing import ID",
			"Expected the endpoint UUID or the endpoint slug. Example: terraform import logfire_gateway_endpoint.default "+
				`"default"`)
		return
	}
	if !uuidPattern.MatchString(id) {
		found, err := r.client.FindGatewayEndpointBySlug(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Import Gateway endpoint failed",
				err.Error())
			return
		}
		id = found.Id
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

func (m *GatewayEndpointModel) apiProviders() []logclient.GatewayEndpointProviderInput {
	providers := make([]logclient.GatewayEndpointProviderInput, 0, len(m.Providers))
	for _, p := range m.Providers {
		priority := p.Priority.ValueInt64()
		weight := defaultGatewayEndpointWeight
		if !p.Weight.IsNull() {
			weight = p.Weight.ValueFloat64()
		}
		active := true
		if !p.Active.IsNull() {
			active = p.Active.ValueBool()
		}
		providers = append(providers, logclient.GatewayEndpointProviderInput{
			ProviderId: p.ProviderID.ValueString(),
			Priority:   &priority,
			Weight:     &weight,
			Active:     &active,
		})
	}
	return providers
}

// refresh keeps an omitted field null while the API reports its default.
// Set-nested attributes cannot use schema defaults because Terraform matches
// set elements by value. It returns an error for a routing strategy that this
// provider does not manage, such as AI routing. Otherwise an omitted `routing`
// would plan the removal of that policy.
func (m *GatewayEndpointModel) refresh(out *logclient.GatewayEndpointRead) diag.Diagnostics {
	var diags diag.Diagnostics
	if routing, err := out.Routing.Get(); err == nil && !slices.Contains(gatewayRoutingStrategies, string(routing.Strategy)) {
		diags.AddAttributeError(path.Root("routing"), "Unsupported Gateway endpoint routing",
			fmt.Sprintf("The endpoint %q uses the routing strategy %q. This provider version manages only the %q "+
				"strategy, so it cannot read or change this routing. Manage the endpoint in the Logfire UI, and "+
				"remove it from Terraform with terraform state rm until a provider version supports the strategy.",
				out.Slug, routing.Strategy, strings.Join(gatewayRoutingStrategies, `", "`)))
		return diags
	}
	prior := map[string]GatewayEndpointProviderModel{}
	for _, p := range m.Providers {
		prior[p.ProviderID.ValueString()] = p
	}
	m.ID = types.StringValue(out.Id)
	m.Slug = types.StringValue(out.Slug)
	m.Description = nullableStringValue(out.Description)
	m.CreatedAt = types.StringValue(out.CreatedAt)
	m.Routing = gatewayRoutingFromAPI(out.Routing, m.Routing)
	m.Providers = make([]GatewayEndpointProviderModel, 0, len(out.Providers))
	for _, p := range out.Providers {
		// A provider that the prior model lacks gets the zero model, whose
		// fields are all null.
		configured := prior[p.ProviderId]
		// Postgres stores weights as float32, so 0.1 reads back as
		// 0.10000000149011612.
		weight, _ := strconv.ParseFloat(
			strconv.FormatFloat(p.Weight, 'g', -1, 32), 64)
		provider := GatewayEndpointProviderModel{
			ProviderID: types.StringValue(p.ProviderId),
			Priority:   types.Int64Value(p.Priority),
			Weight:     types.Float64Value(weight),
			Active:     types.BoolValue(p.Active),
		}
		if configured.Priority.IsNull() && p.Priority == 0 {
			provider.Priority = types.Int64Null()
		}
		apiWeight := float32(p.Weight)
		if configured.Weight.IsNull() {
			if apiWeight == defaultGatewayEndpointWeight {
				provider.Weight = types.Float64Null()
			}
		} else if float32(configured.Weight.ValueFloat64()) == apiWeight {
			provider.Weight = configured.Weight
		}
		if configured.Active.IsNull() && p.Active {
			provider.Active = types.BoolNull()
		}
		m.Providers = append(m.Providers, provider)
	}
	return diags
}
