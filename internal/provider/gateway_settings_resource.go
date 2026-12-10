// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewaySettingsResource manages Gateway settings.
type GatewaySettingsResource struct{ configured }

type GatewaySettingsResourceModel struct {
	ID      types.String `tfsdk:"id"`
	Enabled types.Bool   `tfsdk:"enabled"`
}

func (r *GatewaySettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gateway_settings"
}

func (r *GatewaySettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages whether the AI Gateway is enabled for the organization. New Logfire organizations start with the AI Gateway disabled. Requires a Growth or Enterprise Cloud plan, or a self-hosted deployment (Logfire v2026-11-27.01 or newer), and a token with `organization:read_gateway` (`organization:read` is also accepted; older self-hosted deployments before v2026-12-09.01 fall back to `GET /api/v1/organization/` and require `organization:read`) to read and `organization:write_gateway` (`organization:write` is also accepted) to write. Works with both a direct organization API key and an `instance:admin` key through the provider `organization` setting.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `organization`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"enabled": schema.BoolAttribute{
				Required:            true,
				MarkdownDescription: "Whether the AI Gateway is enabled for the organization. Set to `true` to switch the AI Gateway on, or `false` to switch it off.",
			},
		},
	}
}

func (r *GatewaySettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Create")
}

func (r *GatewaySettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GatewaySettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	rawResp, err := r.client.OpenAPI().GetGatewaySettingsV1GatewaySettingsGet(ctx)
	out, err := logclient.DecodeOpenAPIResponse[openapi.GatewaySettingsReadV1](
		ctx, http.MethodGet, "", rawResp, err, 200)
	if err != nil && logclient.IsMethodNotAllowedError(err) {
		rawResp, err := r.client.OpenAPI().GetCurrentOrganizationV1OrganizationGet(ctx)
		out, err := logclient.DecodeOpenAPIResponse[openapi.OrganizationReadV1](
			ctx, http.MethodGet, "", rawResp, err, 200)
		if err != nil {
			rv, _ := openapi.LookupRouteVersion(http.MethodPatch, "/api/v1/gateway/settings/")
			err = logclient.UnavailableIfMissingRoute(err, http.MethodGet, "/api/v1/organization/", rv.MinimumRelease, rv.MinimumChart)
			resp.Diagnostics.AddError("Read Gateway settings failed", err.Error())
			return
		}
		state.ID = types.StringValue("organization")
		state.Enabled = types.BoolValue(out.GatewayEnabled)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	if err != nil {
		rv, _ := openapi.LookupRouteVersion(http.MethodPatch, "/api/v1/gateway/settings/")
		err = logclient.UnavailableIfMissingRoute(err, http.MethodGet, "/api/v1/gateway/settings/", rv.MinimumRelease, rv.MinimumChart)
		resp.Diagnostics.AddError("Read Gateway settings failed", err.Error())
		return
	}
	state.ID = types.StringValue("organization")
	state.Enabled = types.BoolValue(out.Enabled)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *GatewaySettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state GatewaySettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Update")
}

func (r *GatewaySettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GatewaySettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}
	rawResp, err := r.client.OpenAPI().UpdateGatewaySettingsV1GatewaySettingsPatch(ctx, openapi.GatewaySettingsPatchV1{Enabled: false})
	err = logclient.CheckOpenAPIResponse(ctx, http.MethodPatch, "/api/v1/gateway/settings/", rawResp, err, 200)
	if err != nil {
		resp.Diagnostics.AddError("Delete Gateway settings failed", err.Error())
	}
}

func (r *GatewaySettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	rawID := strings.TrimSpace(req.ID)
	if rawID != "organization" {
		resp.Diagnostics.AddError("Invalid import ID",
			"Expected \"organization\". Example: terraform import logfire_gateway_settings.this \"organization\"")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
}

func (r *GatewaySettingsResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, action string) {
	var model GatewaySettingsResourceModel
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	if model.Enabled.IsNull() || model.Enabled.IsUnknown() {
		diags.AddAttributeError(path.Root("enabled"), "Missing enabled value", "The enabled attribute must be explicitly set to true or false.")
		return
	}
	rawResp, err := r.client.OpenAPI().UpdateGatewaySettingsV1GatewaySettingsPatch(ctx, openapi.GatewaySettingsPatchV1{
		Enabled: model.Enabled.ValueBool(),
	})
	out, err := logclient.DecodeOpenAPIResponse[openapi.GatewaySettingsReadV1](
		ctx, http.MethodPatch, "/api/v1/gateway/settings/", rawResp, err, 200)
	if err != nil {
		diags.AddError(action+" Gateway settings failed", err.Error())
		return
	}
	model.ID = types.StringValue("organization")
	model.Enabled = types.BoolValue(out.Enabled)
	diags.Append(state.Set(ctx, &model)...)
}
