// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"
	"strings"

	int64validator "github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewaySpendingLimitsResource manages Gateway spending limits.
type GatewaySpendingLimitsResource struct{ configured }

type GatewaySpendingLimitsModel struct {
	ID         types.String `tfsdk:"id"`
	DailyUSD   types.Int64  `tfsdk:"daily_usd"`
	WeeklyUSD  types.Int64  `tfsdk:"weekly_usd"`
	MonthlyUSD types.Int64  `tfsdk:"monthly_usd"`
}

func (r *GatewaySpendingLimitsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gateway_spending_limits"
}

func (r *GatewaySpendingLimitsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the AI Gateway spending limits of the organization. An organization limit caps the Gateway spend of every project and credential in the organization. Requires a plan that includes the AI Gateway and a token with `organization:read_gateway` and `organization:write_gateway` scopes (`organization:read` and `organization:write` are also accepted).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `organization`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"daily_usd": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "The daily limit in whole US dollars. A day starts at 00:00 UTC. Omit it to have no daily limit.",
				Validators:          []validator.Int64{int64validator.Between(1, 500000000)},
			},
			"weekly_usd": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "The weekly limit in whole US dollars. A week starts on Monday at 00:00 UTC. Omit it to have no weekly limit.",
				Validators:          []validator.Int64{int64validator.Between(1, 500000000)},
			},
			"monthly_usd": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "The monthly limit in whole US dollars. A month starts on the 1st at 00:00 UTC. Omit it to have no monthly limit.",
				Validators:          []validator.Int64{int64validator.Between(1, 500000000)},
			},
		},
	}
}

func (r *GatewaySpendingLimitsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Create")
}

func (r *GatewaySpendingLimitsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GatewaySpendingLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	rawResp, err := r.client.OpenAPI().GetOrganizationSpendingLimitsV1GatewaySpendingLimitsGet(ctx)
	out, err := logclient.DecodeOpenAPIResponse[openapi.GatewaySpendingLimitsRead](
		ctx, http.MethodGet, "/api/v1/gateway/spending-limits/", rawResp, err, 200)
	if err != nil {
		resp.Diagnostics.AddError("Read Gateway spending limits failed", err.Error())
		return
	}
	state.ID = types.StringValue("organization")
	state.DailyUSD = nullableInt64Value(out.DailyUsd)
	state.WeeklyUSD = nullableInt64Value(out.WeeklyUsd)
	state.MonthlyUSD = nullableInt64Value(out.MonthlyUsd)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *GatewaySpendingLimitsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state GatewaySpendingLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Update")
}

func (r *GatewaySpendingLimitsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GatewaySpendingLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}
	var empty GatewaySpendingLimitsModel
	rawResp, err := r.client.OpenAPI().UpdateOrganizationSpendingLimitsV1GatewaySpendingLimitsPatch(ctx, openapi.GatewaySpendingLimitsPatch{DailyUsd: clearedNullableInt64(empty.DailyUSD), WeeklyUsd: clearedNullableInt64(empty.WeeklyUSD), MonthlyUsd: clearedNullableInt64(empty.MonthlyUSD)})
	err = logclient.CheckOpenAPIResponse(ctx, http.MethodPatch, "/api/v1/gateway/spending-limits/", rawResp, err, 200)
	if err != nil {
		resp.Diagnostics.AddError("Delete Gateway spending limits failed", err.Error())
	}
}

func (r *GatewaySpendingLimitsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	rawID := strings.TrimSpace(req.ID)
	if rawID != "organization" {
		resp.Diagnostics.AddError("Invalid import ID",
			"Expected \"organization\". Example: terraform import logfire_gateway_spending_limits.this \"organization\"")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
}

func (r *GatewaySpendingLimitsResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, action string) {
	var model GatewaySpendingLimitsModel
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	rawResp, err := r.client.OpenAPI().UpdateOrganizationSpendingLimitsV1GatewaySpendingLimitsPatch(ctx, openapi.GatewaySpendingLimitsPatch{
		DailyUsd:   clearedNullableInt64(model.DailyUSD),
		WeeklyUsd:  clearedNullableInt64(model.WeeklyUSD),
		MonthlyUsd: clearedNullableInt64(model.MonthlyUSD),
	})
	out, err := logclient.DecodeOpenAPIResponse[openapi.GatewaySpendingLimitsRead](
		ctx, http.MethodPatch, "/api/v1/gateway/spending-limits/", rawResp, err, 200)
	if err != nil {
		diags.AddError(action+" Gateway spending limits failed", err.Error())
		return
	}
	model.ID = types.StringValue("organization")
	model.DailyUSD = nullableInt64Value(out.DailyUsd)
	model.WeeklyUSD = nullableInt64Value(out.WeeklyUsd)
	model.MonthlyUSD = nullableInt64Value(out.MonthlyUsd)
	diags.Append(state.Set(ctx, &model)...)
}
