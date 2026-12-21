// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	int64validator "github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	mapvalidator "github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	setvalidator "github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	stringvalidator "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

const (
	trustPoliciesRoutePath  = "/api/v1/trust-policies/"
	trustPolicyItemPath     = "/api/v1/trust-policies/{trust_policy_id}/"
	githubOIDCIssuer        = "https://token.actions.githubusercontent.com"
	gcpOIDCIssuer           = "https://accounts.google.com"
	defaultTrustPolicyTTL   = 3600
	minTrustPolicyTTL       = 60
	maxTrustPolicyTTL       = 86400
	maxTrustPolicyClaims    = 32
	maxTrustPolicyClaimKey  = 128
	maxTrustPolicyClaimVal  = 2048
	maxTrustPolicyIssuerLen = 512
	maxTrustPolicyAlgs      = 9
	maxTrustPolicyScopes    = 16
)

var (
	_ resource.Resource                   = (*TrustPolicyResource)(nil)
	_ resource.ResourceWithConfigure      = (*TrustPolicyResource)(nil)
	_ resource.ResourceWithImportState    = (*TrustPolicyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*TrustPolicyResource)(nil)
)

// TrustPolicyResource manages an OIDC trust policy via /api/v1/trust-policies/.
type TrustPolicyResource struct{ configured }

// TrustPolicyModel is the provider state for logfire_trust_policy.
type TrustPolicyModel struct {
	ID                types.String          `tfsdk:"id"`
	Name              types.String          `tfsdk:"name"`
	ProjectID         types.String          `tfsdk:"project_id"`
	IdentityProvider  types.String          `tfsdk:"identity_provider"`
	Issuer            types.String          `tfsdk:"issuer"`
	Claims            types.Map             `tfsdk:"claims"`
	AllowedAlgorithms types.Set             `tfsdk:"allowed_algorithms"`
	Scopes            types.Set             `tfsdk:"scopes"`
	TokenTTLSeconds   types.Int64           `tfsdk:"token_ttl_seconds"`
	Gateway           *GatewaySettingsModel `tfsdk:"gateway"`
	Active            types.Bool            `tfsdk:"active"`
	CreatedAt         types.String          `tfsdk:"created_at"`
}

// trustPolicyIssuerPlanModifier fills in the provider-managed default issuer
// URL for github and gcp presets whenever issuer is omitted in configuration.
type trustPolicyIssuerPlanModifier struct{}

func (trustPolicyIssuerPlanModifier) Description(_ context.Context) string {
	return "Populates the default issuer URL for github and gcp identity providers when issuer is omitted."
}

func (trustPolicyIssuerPlanModifier) MarkdownDescription(_ context.Context) string {
	return "Populates the default issuer URL for `github` and `gcp` identity providers when `issuer` is omitted."
}

func (trustPolicyIssuerPlanModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	// Skip destroy plans (null plan) and explicit or unknown config values.
	if req.Plan.Raw.IsNull() || !req.ConfigValue.IsNull() {
		return
	}
	var idp types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("identity_provider"), &idp)...)
	if resp.Diagnostics.HasError() || idp.IsUnknown() {
		return
	}
	if issuer, ok := defaultIssuerForProvider(idp.ValueString()); ok {
		resp.PlanValue = types.StringValue(issuer)
		return
	}
	resp.Diagnostics.AddAttributeError(
		req.Path,
		"Missing issuer",
		"Set issuer when identity_provider is omitted or set to aws, gitlab, or spiffe. Only github and gcp populate issuer automatically.",
	)
}

func defaultIssuerForProvider(provider string) (string, bool) {
	switch provider {
	case string(openapi.TrustPolicyProviderGithub):
		return githubOIDCIssuer, true
	case string(openapi.TrustPolicyProviderGcp):
		return gcpOIDCIssuer, true
	default:
		return "", false
	}
}

func (r *TrustPolicyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_trust_policy"
}

func (r *TrustPolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	useState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	defaultAlgs := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("RS256")})

	resp.Schema = rschema.Schema{
		MarkdownDescription: "Manages an OIDC trust policy (Beta) that lets external workloads exchange OIDC tokens for short-lived Logfire access tokens. Requires an Enterprise Cloud plan or a self-hosted Logfire v2026-12-15.01 or newer deployment, and an organization or project API key, an OIDC workload JWT, or a self-hosted `organization`-exchanged token holding `organization:read_trust_policy` to read, `organization:write_trust_policy` to write, and every scope granted by the policy. Changing `identity_provider`, `issuer`, `claims`, `allowed_algorithms`, or `scopes`, or deactivating or deleting the policy, revokes its live workload tokens.\n\n" +
			"On self-hosted instances, a trust policy in the admin organization (for example `logfire-meta`) can also grant `instance:admin` for keyless CI automation. Bootstrapping an `instance:admin` trust policy requires a **personal** admin API key—service keys such as Helm `adminApiKeys` are rejected. The policy must be organization-wide (`project_id` omitted) and set `token_ttl_seconds` to at most `900`. Because `instance:admin` is omitted from the UI and from `/api/v1/trust-policies/grantable-scopes/` listings, manage these policies through this resource or the API.",
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Trust policy UUID. Use this identifier to import an existing trust policy.",
				PlanModifiers:       useState,
			},
			"name": rschema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Display name for the trust policy, unique within the organization. Can be updated in place.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 128)},
			},
			"project_id": rschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Lowercase UUID of the project that minted workload tokens are bound to. Omit to allow tokens across every project. Must be omitted when `scopes` includes `instance:admin`. Changing this attribute replaces the trust policy.",
				PlanModifiers:       replace,
				Validators:          []validator.String{stringvalidator.RegexMatches(lowercaseUUIDPattern, "must be a lowercase project UUID")},
			},
			"identity_provider": rschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Workload identity provider preset (`github`, `gcp`, `aws`, `gitlab`, or `spiffe`). Omit for a generic OIDC issuer. For `github` and `gcp`, the issuer URL is populated automatically when `issuer` is omitted.",
				Validators: []validator.String{stringvalidator.OneOf(
					string(openapi.TrustPolicyProviderGithub),
					string(openapi.TrustPolicyProviderGcp),
					string(openapi.TrustPolicyProviderAws),
					string(openapi.TrustPolicyProviderGitlab),
					string(openapi.TrustPolicyProviderSpiffe),
				)},
			},
			"issuer": rschema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "HTTPS `iss` claim that the workload token must carry, without leading or trailing whitespace. Required unless `identity_provider` is `github` or `gcp`, which populate the issuer URL automatically.",
				PlanModifiers:       []planmodifier.String{trustPolicyIssuerPlanModifier{}},
				Validators:          []validator.String{stringvalidator.LengthBetween(1, maxTrustPolicyIssuerLen)},
			},
			"claims": rschema.MapAttribute{
				ElementType:         types.StringType,
				Required:            true,
				MarkdownDescription: "Exact-match OIDC claims that the workload token must carry besides `iss` (for example `repository` and `repository_owner_id` for GitHub Actions, or `sub` for GCP/SPIFFE). Set `iss` through the `issuer` attribute instead of `claims`. Claim keys must be lowercase without leading or trailing whitespace, claim values must not have leading or trailing whitespace, and GitHub (`repository`, `repository_owner`, `environment`, `event_name`) and GCP (`email`) values must be lowercase because Logfire normalizes them.",
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(maxTrustPolicyClaims),
					mapvalidator.KeysAre(stringvalidator.LengthBetween(1, maxTrustPolicyClaimKey)),
					mapvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, maxTrustPolicyClaimVal)),
				},
			},
			"allowed_algorithms": rschema.SetAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Default:             setdefault.StaticValue(defaultAlgs),
				MarkdownDescription: "Asymmetric JWS algorithms that the issuer may use to sign workload tokens. Defaults to `[\"RS256\"]`.",
				Validators: []validator.Set{
					setvalidator.SizeBetween(1, maxTrustPolicyAlgs),
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"scopes": rschema.SetAttribute{
				ElementType:         types.StringType,
				Required:            true,
				MarkdownDescription: "OAuth scopes that minted workload tokens may carry at most (for example `project:write_otlp`). Can be updated in place; changing scopes revokes live tokens issued by this policy. On self-hosted instances, `instance:admin` is omitted from the UI and `/api/v1/trust-policies/grantable-scopes/` listings and requires a personal admin API key in the admin organization.",
				Validators: []validator.Set{
					setvalidator.SizeBetween(1, maxTrustPolicyScopes),
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"token_ttl_seconds": rschema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(defaultTrustPolicyTTL),
				MarkdownDescription: "Lifetime of minted workload tokens in seconds (60 to 86400). Defaults to `3600`. Policies granting `instance:admin` are capped at `900` seconds.",
				Validators:          []validator.Int64{int64validator.Between(minTrustPolicyTTL, maxTrustPolicyTTL)},
			},
			"gateway": rschema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "AI Gateway per-scope settings for policies that grant `project:gateway_proxy`. Updatable in place; note that existing spending caps cannot be removed while `project:gateway_proxy` remains in `scopes`.",
				Attributes: map[string]rschema.Attribute{
					"spending_limit_daily": spendingLimitAttribute(
						"Maximum gateway spend in whole US dollars per day. Null means no limit."),
					"spending_limit_weekly": spendingLimitAttribute(
						"Maximum gateway spend in whole US dollars per week. Null means no limit."),
					"spending_limit_monthly": spendingLimitAttribute(
						"Maximum gateway spend in whole US dollars per month. Null means no limit."),
					"spending_limit_total": spendingLimitAttribute(
						"Maximum lifetime gateway spend in whole US dollars. Null means no limit."),
					"cache_enabled": rschema.BoolAttribute{
						Optional:            true,
						MarkdownDescription: "Whether gateway responses are cached. Null inherits the project default.",
					},
				},
			},
			"active": rschema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				MarkdownDescription: "Whether the policy matches workload tokens. Defaults to `true`. Deactivating a policy revokes its live workload tokens.",
			},
			"created_at": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Timestamp when the trust policy was created.",
				PlanModifiers:       useState,
			},
		},
	}
}

func isLowercasedProviderClaim(provider, key string) bool {
	switch provider {
	case string(openapi.TrustPolicyProviderGithub):
		switch key {
		case "repository", "repository_owner", "environment", "event_name":
			return true
		}
	case string(openapi.TrustPolicyProviderGcp):
		return key == "email"
	}
	return false
}

func (r *TrustPolicyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var issuer, idp types.String
	var claimsMap types.Map
	var scopesSet types.Set
	var gatewayObj types.Object

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("issuer"), &issuer)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("identity_provider"), &idp)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("claims"), &claimsMap)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("scopes"), &scopesSet)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("gateway"), &gatewayObj)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !issuer.IsNull() && !issuer.IsUnknown() {
		iss := issuer.ValueString()
		if strings.TrimSpace(iss) != iss {
			resp.Diagnostics.AddAttributeError(
				path.Root("issuer"),
				"Invalid issuer whitespace",
				"The issuer attribute must not have leading or trailing whitespace.",
			)
		}
	}

	if !claimsMap.IsNull() && !claimsMap.IsUnknown() {
		var claims map[string]types.String
		resp.Diagnostics.Append(claimsMap.ElementsAs(ctx, &claims, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		keys := make([]string, 0, len(claims))
		for k := range claims {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			trimmedKey := strings.TrimSpace(k)
			if trimmedKey != k {
				resp.Diagnostics.AddAttributeError(
					path.Root("claims"),
					"Invalid claim key whitespace",
					fmt.Sprintf("Claim key %q must not have leading or trailing whitespace.", k),
				)
				continue
			}
			if strings.EqualFold(trimmedKey, "iss") {
				resp.Diagnostics.AddAttributeError(
					path.Root("claims"),
					"Issuer configured in claims",
					"Set the issuer with the issuer attribute, not in claims.",
				)
				continue
			}
			if strings.ToLower(k) != k {
				resp.Diagnostics.AddAttributeError(
					path.Root("claims"),
					"Non-lowercase claim key",
					fmt.Sprintf("Claim key %q must be lowercase (%q) because Logfire normalizes claim keys to lowercase.", k, strings.ToLower(k)),
				)
			}
			v := claims[k]
			if v.IsNull() || v.IsUnknown() {
				continue
			}
			val := v.ValueString()
			if strings.TrimSpace(val) != val {
				resp.Diagnostics.AddAttributeError(
					path.Root("claims").AtMapKey(k),
					"Invalid claim value whitespace",
					fmt.Sprintf("Claim %q value must not have leading or trailing whitespace.", k),
				)
				continue
			}
			if !idp.IsUnknown() && isLowercasedProviderClaim(idp.ValueString(), strings.ToLower(k)) && strings.ToLower(val) != val {
				resp.Diagnostics.AddAttributeError(
					path.Root("claims").AtMapKey(k),
					"Non-lowercase claim value",
					fmt.Sprintf("Claim %q for identity_provider %q must be lowercase (%q) because Logfire normalizes it to lowercase.", k, idp.ValueString(), strings.ToLower(val)),
				)
			}
		}
	}

	if !idp.IsUnknown() && issuer.IsNull() {
		if _, hasDefault := defaultIssuerForProvider(idp.ValueString()); !hasDefault {
			resp.Diagnostics.AddAttributeError(
				path.Root("issuer"),
				"Missing issuer",
				"Set issuer when identity_provider is omitted or set to aws, gitlab, or spiffe. Only github and gcp populate issuer automatically.",
			)
		}
	}

	if gatewayObj.IsNull() || gatewayObj.IsUnknown() {
		return
	}
	var gateway GatewaySettingsModel
	resp.Diagnostics.Append(gatewayObj.As(ctx, &gateway, basetypes.ObjectAsOptions{})...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !scopesSet.IsNull() && !scopesSet.IsUnknown() {
		hasUnknownScope := false
		for _, elem := range scopesSet.Elements() {
			if elem.IsUnknown() {
				hasUnknownScope = true
				break
			}
		}
		if !hasUnknownScope {
			scopes := sortedScopeStrings(scopesSet)
			if !slices.Contains(scopes, GatewayProxyScope) {
				resp.Diagnostics.AddAttributeError(
					path.Root("gateway"),
					"Unexpected gateway settings",
					fmt.Sprintf("The gateway attribute configures the %q scope, which is not in scopes. Add it or remove gateway.", GatewayProxyScope),
				)
			}
		}
	}
	if gatewaySettingsIsEmpty(&gateway) {
		resp.Diagnostics.AddAttributeError(
			path.Root("gateway"),
			"Empty gateway settings",
			"Set at least one spending limit or cache_enabled, or remove gateway.",
		)
	}
}

func trustPolicyUnavailableIfMissingRoute(err error, method string) error {
	if err == nil {
		return nil
	}
	rv, _ := openapi.LookupRouteVersion(http.MethodPost, trustPoliciesRoutePath)
	return logclient.UnavailableIfMissingRoute(err, method, trustPolicyItemPath, rv.MinimumRelease, rv.MinimumChart)
}

func gatewaySettingsFromProxyClaims(g *openapi.GatewayProxyClaims) GatewaySettingsModel {
	if g == nil {
		return GatewaySettingsModel{}
	}
	return GatewaySettingsModel{
		SpendingLimitDaily:   nullableInt64Value(g.SpendingLimitDaily),
		SpendingLimitWeekly:  nullableInt64Value(g.SpendingLimitWeekly),
		SpendingLimitMonthly: nullableInt64Value(g.SpendingLimitMonthly),
		SpendingLimitTotal:   nullableInt64Value(g.SpendingLimitTotal),
		CacheEnabled:         nullableBoolValue(g.CacheEnabled),
	}
}

func gatewaySettingsEqual(a, b *GatewaySettingsModel) bool {
	if gatewaySettingsIsEmpty(a) && gatewaySettingsIsEmpty(b) {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.SpendingLimitDaily.Equal(b.SpendingLimitDaily) &&
		a.SpendingLimitWeekly.Equal(b.SpendingLimitWeekly) &&
		a.SpendingLimitMonthly.Equal(b.SpendingLimitMonthly) &&
		a.SpendingLimitTotal.Equal(b.SpendingLimitTotal) &&
		a.CacheEnabled.Equal(b.CacheEnabled)
}

func claimsMapFromTerraform(ctx context.Context, m types.Map) (map[string]string, diag.Diagnostics) {
	out := map[string]string{}
	if m.IsNull() || m.IsUnknown() {
		return out, nil
	}
	diags := m.ElementsAs(ctx, &out, false)
	if out == nil {
		out = map[string]string{}
	}
	return out, diags
}

func trustPolicyToModel(ctx context.Context, read *openapi.TrustPolicyRead) (TrustPolicyModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	claimsMap := read.Claims
	if claimsMap == nil {
		claimsMap = map[string]string{}
	}
	claims, d := types.MapValueFrom(ctx, types.StringType, claimsMap)
	diags.Append(d...)

	algs, d := types.SetValueFrom(ctx, types.StringType, read.AllowedAlgorithms)
	diags.Append(d...)

	scopeStrings := make([]string, len(read.Scopes))
	for i, s := range read.Scopes {
		scopeStrings[i] = string(s)
	}
	scopes, d := types.SetValueFrom(ctx, types.StringType, scopeStrings)
	diags.Append(d...)

	model := TrustPolicyModel{
		ID:                types.StringValue(read.Id),
		Name:              types.StringValue(read.Name),
		ProjectID:         nullableStringOrNull(read.ProjectId),
		IdentityProvider:  nullableEnumValue(read.Provider),
		Issuer:            nullableStringOrNull(read.Issuer),
		Claims:            claims,
		AllowedAlgorithms: algs,
		Scopes:            scopes,
		TokenTTLSeconds:   types.Int64Value(read.TokenTtlSeconds),
		Active:            types.BoolValue(read.Active),
		CreatedAt:         stringOrNull(&read.CreatedAt),
	}
	if read.ScopeClaims.ProjectGatewayProxy != nil {
		gw := gatewaySettingsFromProxyClaims(read.ScopeClaims.ProjectGatewayProxy)
		if !gatewaySettingsIsEmpty(&gw) {
			model.Gateway = &gw
		}
	}
	return model, diags
}

func (r *TrustPolicyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan TrustPolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	claims, diags := claimsMapFromTerraform(ctx, plan.Claims)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	createBody := openapi.TrustPolicyCreate{
		Name:        plan.Name.ValueString(),
		ProjectId:   optionalNonEmptyNullableString(plan.ProjectID),
		Provider:    optionalNullableEnum[openapi.TrustPolicyProvider](plan.IdentityProvider),
		Issuer:      optionalNonEmptyNullableString(plan.Issuer),
		Claims:      claims,
		Scopes:      sortedScopeIDs(plan.Scopes),
		ScopeClaims: gatewayClaimsForCreate(plan.Gateway),
	}
	if !plan.AllowedAlgorithms.IsNull() && !plan.AllowedAlgorithms.IsUnknown() {
		algs := sortedScopeStrings(plan.AllowedAlgorithms)
		createBody.AllowedAlgorithms = &algs
	}
	if !plan.TokenTTLSeconds.IsNull() && !plan.TokenTTLSeconds.IsUnknown() {
		ttl := plan.TokenTTLSeconds.ValueInt64()
		createBody.TokenTtlSeconds = &ttl
	}

	rawResp, err := r.client.OpenAPI().CreateTrustPolicyV1TrustPoliciesPost(ctx, createBody)
	out, err := logclient.DecodeOpenAPIResponse[openapi.TrustPolicyRead](
		ctx, http.MethodPost, trustPoliciesRoutePath, rawResp, err, http.StatusCreated)
	if err != nil {
		resp.Diagnostics.AddError("Create trust policy failed", err.Error())
		return
	}

	state, diags := trustPolicyToModel(ctx, out)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Active.IsNull() && !plan.Active.IsUnknown() && plan.Active.ValueBool() != out.Active {
		desired := plan.Active.ValueBool()
		patchResp, patchErr := r.client.OpenAPI().UpdateTrustPolicyV1TrustPoliciesTrustPolicyIdPatch(
			ctx, out.Id, openapi.TrustPolicyPatch{Active: &desired})
		updated, patchErr := logclient.DecodeOpenAPIResponse[openapi.TrustPolicyRead](
			ctx, http.MethodPatch, "", patchResp, patchErr, http.StatusOK)
		if patchErr != nil {
			patchErr = trustPolicyUnavailableIfMissingRoute(patchErr, http.MethodPatch)
			resp.Diagnostics.AddError("Create trust policy failed", fmt.Sprintf(
				"setting active flag: %v. The created trust policy %q is saved in state and will be marked tainted. After fixing the error and verifying the saved trust policy, untaint this resource before applying again to update it without replacement.",
				patchErr, state.ID.ValueString(),
			))
			return
		}
		state, diags = trustPolicyToModel(ctx, updated)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}

	tflog.Trace(ctx, "created trust policy", map[string]any{"id": state.ID.ValueString()})
}

func (r *TrustPolicyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state TrustPolicyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	rawResp, err := r.client.OpenAPI().GetTrustPolicyV1TrustPoliciesTrustPolicyIdGet(ctx, state.ID.ValueString())
	out, err := logclient.DecodeOpenAPIResponse[openapi.TrustPolicyRead](
		ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
	if err != nil {
		err = trustPolicyUnavailableIfMissingRoute(err, http.MethodGet)
		if logclient.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Read trust policy failed", err.Error())
		return
	}

	newState, diags := trustPolicyToModel(ctx, out)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func trustPolicyPatchFromPlan(ctx context.Context, plan, state *TrustPolicyModel) (openapi.TrustPolicyPatch, bool, diag.Diagnostics) {
	var patch openapi.TrustPolicyPatch
	var diags diag.Diagnostics
	changed := false

	if !plan.Name.Equal(state.Name) {
		v := plan.Name.ValueString()
		patch.Name = &v
		changed = true
	}
	if !plan.IdentityProvider.Equal(state.IdentityProvider) {
		patch.Provider = clearedNullableEnum[openapi.TrustPolicyProvider](plan.IdentityProvider)
		changed = true
	}
	if !plan.Issuer.Equal(state.Issuer) && !plan.Issuer.IsNull() && !plan.Issuer.IsUnknown() {
		v := plan.Issuer.ValueString()
		patch.Issuer = &v
		changed = true
	}
	if !plan.Claims.Equal(state.Claims) {
		claims, d := claimsMapFromTerraform(ctx, plan.Claims)
		diags.Append(d...)
		if diags.HasError() {
			return patch, false, diags
		}
		patch.Claims = &claims
		changed = true
	}
	if !plan.AllowedAlgorithms.Equal(state.AllowedAlgorithms) {
		algs := sortedScopeStrings(plan.AllowedAlgorithms)
		patch.AllowedAlgorithms = &algs
		changed = true
	}
	if !plan.Scopes.Equal(state.Scopes) {
		scopes := sortedScopeIDs(plan.Scopes)
		patch.Scopes = &scopes
		changed = true
	}
	if !plan.TokenTTLSeconds.Equal(state.TokenTTLSeconds) {
		v := plan.TokenTTLSeconds.ValueInt64()
		patch.TokenTtlSeconds = &v
		changed = true
	}
	if !gatewaySettingsEqual(plan.Gateway, state.Gateway) {
		if gatewaySettingsIsEmpty(plan.Gateway) {
			patch.ScopeClaims = &openapi.ScopeClaims{}
		} else {
			patch.ScopeClaims = gatewayClaimsForCreate(plan.Gateway)
		}
		changed = true
	}
	if !plan.Active.Equal(state.Active) {
		v := plan.Active.ValueBool()
		patch.Active = &v
		changed = true
	}

	return patch, changed, diags
}

func (r *TrustPolicyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state TrustPolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if missingID(state.ID, &resp.Diagnostics) {
		return
	}

	id := state.ID.ValueString()
	patch, changed, diags := trustPolicyPatchFromPlan(ctx, &plan, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var out *openapi.TrustPolicyRead
	if !changed {
		rawResp, err := r.client.OpenAPI().GetTrustPolicyV1TrustPoliciesTrustPolicyIdGet(ctx, id)
		out, err = logclient.DecodeOpenAPIResponse[openapi.TrustPolicyRead](
			ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
		if err != nil {
			err = trustPolicyUnavailableIfMissingRoute(err, http.MethodGet)
			resp.Diagnostics.AddError("Read trust policy failed", err.Error())
			return
		}
	} else {
		rawResp, err := r.client.OpenAPI().UpdateTrustPolicyV1TrustPoliciesTrustPolicyIdPatch(ctx, id, patch)
		out, err = logclient.DecodeOpenAPIResponse[openapi.TrustPolicyRead](
			ctx, http.MethodPatch, "", rawResp, err, http.StatusOK)
		if err != nil {
			err = trustPolicyUnavailableIfMissingRoute(err, http.MethodPatch)
			resp.Diagnostics.AddError("Update trust policy failed", err.Error())
			return
		}
	}

	newState, diags := trustPolicyToModel(ctx, out)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *TrustPolicyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state TrustPolicyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if missingID(state.ID, &resp.Diagnostics) {
		return
	}

	rawResp, err := r.client.OpenAPI().DeleteTrustPolicyV1TrustPoliciesTrustPolicyIdDelete(ctx, state.ID.ValueString())
	err = logclient.CheckOpenAPIResponse(ctx, http.MethodDelete, "", rawResp, err, http.StatusNoContent)
	if err != nil {
		err = trustPolicyUnavailableIfMissingRoute(err, http.MethodDelete)
		if !logclient.IsNotFoundError(err) {
			resp.Diagnostics.AddError("Delete trust policy failed", err.Error())
		}
	}
}

func (r *TrustPolicyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitImportParts(req.ID, 1)
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid import ID format",
			`Expected the trust policy UUID. Example: terraform import logfire_trust_policy.example "018f45c0-3cab-7b2f-a8f7-8a0b55a7c101"`,
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[0])...)
}
