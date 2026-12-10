// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"
	"strings"

	int64validator "github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	stringvalidator "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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

// GatewayProjectSpendingLimitsResource manages Gateway project spending limits.
type GatewayProjectSpendingLimitsResource struct{ configured }

type GatewayProjectSpendingLimitsModel struct {
	ID         types.String `tfsdk:"id"`
	ProjectID  types.String `tfsdk:"project_id"`
	DailyUSD   types.Int64  `tfsdk:"daily_usd"`
	WeeklyUSD  types.Int64  `tfsdk:"weekly_usd"`
	MonthlyUSD types.Int64  `tfsdk:"monthly_usd"`
}

func (r *GatewayProjectSpendingLimitsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gateway_project_spending_limits"
}

func (r *GatewayProjectSpendingLimitsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the AI Gateway spending limits of one project. When the project goes over a limit, the Gateway blocks every credential in the project until the window resets. Requires a plan that includes the AI Gateway and a token with `organization:read_gateway` and `organization:write_gateway` scopes (`organization:read` and `organization:write` are also accepted).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The project UUID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The UUID of the project that the limits apply to. Changing it replaces the resource.",
				Validators:          []validator.String{stringvalidator.RegexMatches(lowercaseUUIDPattern, "must be a lowercase project UUID")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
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

func (r *GatewayProjectSpendingLimitsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Create")
}

func (r *GatewayProjectSpendingLimitsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GatewayProjectSpendingLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	projectId := state.ProjectID.ValueString()
	rawResp, err := r.client.OpenAPI().GetProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdGet(ctx, projectId)
	out, err := logclient.DecodeOpenAPIResponse[openapi.GatewaySpendingLimitsRead](
		ctx, http.MethodGet, "", rawResp, err, 200)
	err = r.classify(ctx, projectId, http.MethodGet, "/api/v1/gateway/spending-limits/projects/{project_id}/", err)
	if logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, projectId, err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Read Gateway project spending limits failed", err.Error())
		return
	}
	state.ID = types.StringValue(projectId)
	state.DailyUSD = nullableInt64Value(out.DailyUsd)
	state.WeeklyUSD = nullableInt64Value(out.WeeklyUsd)
	state.MonthlyUSD = nullableInt64Value(out.MonthlyUsd)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *GatewayProjectSpendingLimitsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state GatewayProjectSpendingLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Update")
}

func (r *GatewayProjectSpendingLimitsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GatewayProjectSpendingLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}
	projectId := state.ProjectID.ValueString()
	var empty GatewayProjectSpendingLimitsModel
	rawResp, err := r.client.OpenAPI().UpdateProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdPatch(ctx, projectId, openapi.GatewaySpendingLimitsPatch{DailyUsd: clearedNullableInt64(empty.DailyUSD), WeeklyUsd: clearedNullableInt64(empty.WeeklyUSD), MonthlyUsd: clearedNullableInt64(empty.MonthlyUSD)})
	err = logclient.CheckOpenAPIResponse(ctx, http.MethodPatch, "", rawResp, err, 200)
	err = r.classify(ctx, projectId, http.MethodPatch, "/api/v1/gateway/spending-limits/projects/{project_id}/", err)
	if err != nil && !logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, projectId, err) {
		resp.Diagnostics.AddError("Delete Gateway project spending limits failed", err.Error())
	}
}

func (r *GatewayProjectSpendingLimitsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	rawID := strings.TrimSpace(req.ID)
	if !lowercaseUUIDPattern.MatchString(rawID) {
		resp.Diagnostics.AddError("Invalid import ID",
			"Expected the lowercase project UUID. Example: terraform import logfire_gateway_project_spending_limits.this \"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00\"")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), rawID)...)
}

func (r *GatewayProjectSpendingLimitsResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, action string) {
	var model GatewayProjectSpendingLimitsModel
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	projectId := model.ProjectID.ValueString()
	rawResp, err := r.client.OpenAPI().UpdateProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdPatch(ctx, projectId, openapi.GatewaySpendingLimitsPatch{
		DailyUsd:   clearedNullableInt64(model.DailyUSD),
		WeeklyUsd:  clearedNullableInt64(model.WeeklyUSD),
		MonthlyUsd: clearedNullableInt64(model.MonthlyUSD),
	})
	out, err := logclient.DecodeOpenAPIResponse[openapi.GatewaySpendingLimitsRead](
		ctx, http.MethodPatch, "", rawResp, err, 200)
	err = r.classify(ctx, projectId, http.MethodPatch, "/api/v1/gateway/spending-limits/projects/{project_id}/", err)
	if err != nil {
		diags.AddError(action+" Gateway project spending limits failed", err.Error())
		return
	}
	model.ID = types.StringValue(projectId)
	model.DailyUSD = nullableInt64Value(out.DailyUsd)
	model.WeeklyUSD = nullableInt64Value(out.WeeklyUsd)
	model.MonthlyUSD = nullableInt64Value(out.MonthlyUsd)
	diags.Append(state.Set(ctx, &model)...)
}

func (r *GatewayProjectSpendingLimitsResource) classify(ctx context.Context, projectID, method, route string, err error) error {
	if logclient.IsNotFoundError(err) &&
		!projectMissing(ctx, r.client, projectID, err) {
		return logclient.UnavailableIfMissingRoute(err, method, route, "", "")
	}
	return err
}
