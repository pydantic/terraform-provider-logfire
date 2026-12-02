// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

// GatewayProxyScope is the scope id that carries gateway spend caps and the
// response-cache toggle via claims.
const GatewayProxyScope = "project:gateway_proxy"

// GatewaySettingsModel mirrors logclient.GatewayProxyClaims for the generic
// logfire_api_key resource's nested gateway block. Every field is optional;
// a null spending limit means no limit for that window and a null
// cache_enabled inherits the project default. The zero value is all null.
type GatewaySettingsModel struct {
	SpendingLimitDaily   types.Int64 `tfsdk:"spending_limit_daily"`
	SpendingLimitWeekly  types.Int64 `tfsdk:"spending_limit_weekly"`
	SpendingLimitMonthly types.Int64 `tfsdk:"spending_limit_monthly"`
	SpendingLimitTotal   types.Int64 `tfsdk:"spending_limit_total"`
	CacheEnabled         types.Bool  `tfsdk:"cache_enabled"`
}

// gatewaySettingsIsEmpty reports whether a present block carries no values.
// Sending such a block to the API would be rejected as having no updatable
// claims, so callers must omit claims in this case.
func gatewaySettingsIsEmpty(m *GatewaySettingsModel) bool {
	return m == nil ||
		m.SpendingLimitDaily.IsNull() &&
			m.SpendingLimitWeekly.IsNull() &&
			m.SpendingLimitMonthly.IsNull() &&
			m.SpendingLimitTotal.IsNull() &&
			m.CacheEnabled.IsNull()
}

// scopesRequiringProject returns the subset of scopes that must be bound to a
// specific project.
func scopesRequiringProject(scopes []string) []string {
	var out []string
	for _, s := range scopes {
		if logclient.IsProjectBoundScope(s) {
			out = append(out, s)
		}
	}
	return out
}

// sortedScopeStrings extracts and sorts the strings from a Terraform set for a
// deterministic create payload. Elements that are not known yet are skipped.
func sortedScopeStrings(set types.Set) []string {
	var scopes []string
	for _, e := range set.Elements() {
		if s, ok := e.(types.String); ok && !s.IsNull() && !s.IsUnknown() {
			scopes = append(scopes, s.ValueString())
		}
	}
	sort.Strings(scopes)
	return scopes
}

// sortedScopeIDs converts sorted scope strings into generated OAuthScopeID values.
func sortedScopeIDs(set types.Set) []logclient.OAuthScopeID {
	raw := sortedScopeStrings(set)
	out := make([]logclient.OAuthScopeID, len(raw))
	for i, s := range raw {
		out[i] = logclient.OAuthScopeID(s)
	}
	return out
}

// stringOrNull maps a nil or empty JSON string to null.
func stringOrNull(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

// gatewayClaimsForCreate builds the create-time claims payload from a gateway
// block. It returns nil when there is no block or the block is empty, so the
// request omits claims entirely.
func gatewayClaimsForCreate(m *GatewaySettingsModel) *logclient.ScopeClaims {
	if gatewaySettingsIsEmpty(m) {
		return nil
	}
	return &logclient.ScopeClaims{ProjectGatewayProxy: &logclient.GatewayProxyClaims{
		SpendingLimitDaily:   optionalNullableInt64(m.SpendingLimitDaily),
		SpendingLimitWeekly:  optionalNullableInt64(m.SpendingLimitWeekly),
		SpendingLimitMonthly: optionalNullableInt64(m.SpendingLimitMonthly),
		SpendingLimitTotal:   optionalNullableInt64(m.SpendingLimitTotal),
		CacheEnabled:         optionalNullableBool(m.CacheEnabled),
	}}
}

// gatewayClaimsForUpdate builds the PATCH-merge claims payload from a plan/state
// gateway block pair. A nil block counts as all null, so removing the block
// clears every cap the key carries and the next refresh converges. Each field
// follows omit/unchanged, value/set, null/clear semantics. The second return
// value is false when there is nothing to send, in which case the caller must
// omit claims to avoid the API's empty-patch 422.
func gatewayClaimsForUpdate(plan, state *GatewaySettingsModel) (*logclient.ScopeClaims, bool) {
	if plan == nil {
		plan = &GatewaySettingsModel{}
	}
	if state == nil {
		state = &GatewaySettingsModel{}
	}
	var proxy logclient.GatewayProxyClaims
	changed := false
	mergeInt := func(p, s types.Int64, dst *nullable.Nullable[int64]) {
		if p.Equal(s) {
			return
		}
		changed = true
		*dst = clearedNullableInt64(p)
	}
	mergeInt(plan.SpendingLimitDaily, state.SpendingLimitDaily, &proxy.SpendingLimitDaily)
	mergeInt(plan.SpendingLimitWeekly, state.SpendingLimitWeekly, &proxy.SpendingLimitWeekly)
	mergeInt(plan.SpendingLimitMonthly, state.SpendingLimitMonthly, &proxy.SpendingLimitMonthly)
	mergeInt(plan.SpendingLimitTotal, state.SpendingLimitTotal, &proxy.SpendingLimitTotal)
	if !plan.CacheEnabled.Equal(state.CacheEnabled) {
		changed = true
		if plan.CacheEnabled.IsNull() {
			proxy.CacheEnabled = nullable.NewNullNullable[bool]()
		} else {
			proxy.CacheEnabled = nullable.NewNullableWithValue(plan.CacheEnabled.ValueBool())
		}
	}
	if !changed {
		return nil, false
	}
	return &logclient.ScopeClaims{ProjectGatewayProxy: &proxy}, true
}

// gatewaySettingsFromClaims converts read-side claims into the Terraform
// model. The zero value, all null, stands for a key without gateway settings.
func gatewaySettingsFromClaims(g *logclient.GatewayKeySettings) GatewaySettingsModel {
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

// apiKeyUpdate builds the PATCH for the in-place changes between plan and
// state. The second return value is false when nothing changed.
func apiKeyUpdate(plan, state *APIKeyModel) (logclient.APIKeyUpdate, bool) {
	var payload logclient.APIKeyUpdate
	changed := false
	if !plan.Name.Equal(state.Name) {
		name := plan.Name.ValueString()
		payload.Name = &name
		changed = true
	}
	if !plan.Description.Equal(state.Description) {
		payload.Description = clearedNullableString(plan.Description)
		changed = true
	}
	if claims, ok := gatewayClaimsForUpdate(plan.Gateway, state.Gateway); ok {
		payload.Claims = claims
		changed = true
	}
	return payload, changed
}

// apiKeyResult turns the outcome of a call that returns a key into the key to
// store. It returns nil when the call failed or the key is gone, after
// reporting the failure or dropping the key from state.
func apiKeyResult(ctx context.Context, read *logclient.APIKeyRead, err error, verb, label string, state *tfsdk.State, diags *diag.Diagnostics) *logclient.APIKeyRead {
	switch {
	case logclient.IsNotFoundError(err):
		state.RemoveResource(ctx)
	case err != nil:
		diags.AddError(verb+" "+label+" failed", err.Error())
	default:
		return read
	}
	return nil
}

// updateAPIKey patches the key when plan and state differ, and otherwise
// reads it back. It returns the key as stored, or nil as apiKeyResult does.
func updateAPIKey(ctx context.Context, c *logclient.APIClient, plan, state *APIKeyModel, label string, resp *resource.UpdateResponse) *logclient.APIKeyRead {
	id := state.ID.ValueString()
	payload, changed := apiKeyUpdate(plan, state)
	if !changed {
		read, err := c.GetAPIKey(ctx, id)
		return apiKeyResult(ctx, read, err, "Read", label, &resp.State,
			&resp.Diagnostics)
	}
	read, err := c.UpdateAPIKey(ctx, id, payload)
	return apiKeyResult(ctx, read, err, "Update", label, &resp.State,
		&resp.Diagnostics)
}
