// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	stringvalidator "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// tokenResource implements logfire_read_token and logfire_write_token, which
// differ only in the client calls behind them.
type tokenResource struct {
	configured
	kind   string
	create func(ctx context.Context, c *logclient.APIClient, projectID string,
		expiresAt nullable.Nullable[string], prior tokenModel) (tokenModel, error)
	// find returns found=false when the project has no token with that ID.
	find func(ctx context.Context, c *logclient.APIClient, projectID,
		tokenID string, prior tokenModel) (tokenModel, bool, error)
	remove func(ctx context.Context, c *logclient.APIClient, projectID,
		tokenID string) error
}

type tokenModel struct {
	ID            types.String `tfsdk:"id"`
	ProjectID     types.String `tfsdk:"project_id"`
	Description   types.String `tfsdk:"description"`
	Token         types.String `tfsdk:"token"`
	CreatedAt     types.String `tfsdk:"created_at"`
	ExpiresAt     types.String `tfsdk:"expires_at"`
	ProjectName   types.String `tfsdk:"project_name"`
	CreatedByName types.String `tfsdk:"created_by_name"`
	TokenPrefix   types.String `tfsdk:"token_prefix"`
}

func NewReadTokenResource() resource.Resource {
	return &tokenResource{
		kind: "read",
		create: func(ctx context.Context, c *logclient.APIClient,
			projectID string, expiresAt nullable.Nullable[string], prior tokenModel) (tokenModel, error) {
			rawResp, err := c.OpenAPI().CreateReadTokenV1ProjectsProjectIdReadTokensPost(
				ctx, projectID, openapi.CreateReadTokenInput{ExpiresAt: expiresAt})
			out, err := logclient.DecodeOpenAPIResponse[openapi.ReadTokenPublicAPIRead](
				ctx, http.MethodPost, "", rawResp, err, http.StatusCreated, http.StatusOK)
			if err != nil {
				return tokenModel{}, err
			}
			return createdTokenToModel(out.Id, out.ProjectId, out.CreatedAt, out.Token, out.Description, out.ExpiresAt, prior), nil
		},
		find: func(ctx context.Context, c *logclient.APIClient,
			projectID, tokenID string, prior tokenModel) (tokenModel, bool, error) {
			fallbackFrom405 := false
			if !c.LegacyReadTokenGet() {
				rawResp, err := c.OpenAPI().GetReadTokenV1ProjectsProjectIdReadTokensTokenIdGet(ctx, projectID, tokenID)
				t, err := logclient.DecodeOpenAPIResponse[openapi.ReadTokenRead](
					ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
				if err == nil {
					return listedTokenToModel(t.Id, t.ProjectId, t.CreatedAt, t.ProjectName, t.TokenPrefix, t.Description, t.ExpiresAt, t.CreatedByName, prior), true, nil
				}
				if logclient.IsNotFoundError(err) {
					return tokenModel{}, false, nil
				}
				if !logclient.IsMethodNotAllowedError(err) {
					return tokenModel{}, false, err
				}
				fallbackFrom405 = true
			}
			rawResp, err := c.OpenAPI().ListReadTokensV1ProjectsProjectIdReadTokensGet(ctx, projectID)
			items, err := logclient.DecodeOpenAPIResponse[[]openapi.ReadTokenRead](
				ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
			if err != nil {
				return tokenModel{}, false, err
			}
			if fallbackFrom405 {
				c.SetLegacyReadTokenGet()
			}
			for _, t := range *items {
				if t.Id == tokenID {
					return listedTokenToModel(t.Id, t.ProjectId, t.CreatedAt, t.ProjectName, t.TokenPrefix, t.Description, t.ExpiresAt, t.CreatedByName, prior), true, nil
				}
			}
			return tokenModel{}, false, nil
		},
		remove: func(ctx context.Context, c *logclient.APIClient,
			projectID, tokenID string) error {
			rawResp, err := c.OpenAPI().RevokeReadTokenV1ProjectsProjectIdReadTokensTokenIdDelete(ctx, projectID, tokenID)
			return logclient.CheckOpenAPIResponse(ctx, http.MethodDelete, "", rawResp, err, http.StatusNoContent)
		},
	}
}

func createdTokenToModel(id, projectID, createdAt, token string, description, expiresAt nullable.Nullable[string], prior tokenModel) tokenModel {
	return tokenModel{
		ID:            types.StringValue(id),
		ProjectID:     stringOr(projectID, prior.ProjectID),
		Description:   nullableStringValue(description),
		Token:         types.StringValue(token),
		CreatedAt:     stringOr(createdAt, prior.CreatedAt),
		ExpiresAt:     nullableStringValue(expiresAt),
		ProjectName:   prior.ProjectName,
		CreatedByName: prior.CreatedByName,
		TokenPrefix:   prior.TokenPrefix,
	}
}

func listedTokenToModel(id, projectID, createdAt, projectName, tokenPrefix string, description, expiresAt, createdByName nullable.Nullable[string], prior tokenModel) tokenModel {
	model := tokenModel{
		ID:            types.StringValue(id),
		ProjectID:     stringOr(projectID, prior.ProjectID),
		Description:   nullableStringValue(description),
		Token:         prior.Token,
		CreatedAt:     stringOr(createdAt, prior.CreatedAt),
		ExpiresAt:     nullableStringValue(expiresAt),
		ProjectName:   stringOr(projectName, prior.ProjectName),
		CreatedByName: prior.CreatedByName,
		TokenPrefix:   stringOr(tokenPrefix, prior.TokenPrefix),
	}
	if v, err := createdByName.Get(); err == nil {
		model.CreatedByName = types.StringValue(v)
	}
	return model
}

func stringOr(s string, fallback types.String) types.String {
	if s == "" {
		return fallback
	}
	return types.StringValue(s)
}

func (r *tokenResource) title() string {
	return strings.ToUpper(r.kind[:1]) + r.kind[1:]
}

func (r *tokenResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.kind + "_token"
}

func (r *tokenResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	useState := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = rschema.Schema{
		MarkdownDescription: fmt.Sprintf("Manages a Logfire %[1]s token. Equivalent to logfire_api_key with scopes `[\"project:%[1]s_otlp\"]`. Creating it requires the `project:%[1]s_token` scope on a credential that can reach the project. Import is not supported: the API returns the token value only at creation, so an imported token could never reproduce its secret in state. Recreate a token with the provider to adopt it.", r.kind),
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: r.title() + " token identifier.",
				PlanModifiers:       useState,
			},
			"project_id": rschema.StringAttribute{
				Required:            true,
				MarkdownDescription: "UUID of the project that owns the token.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"description": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Description is fixed to \"Created by Public API\" for provider-managed tokens.",
				PlanModifiers:       useState,
			},
			"token": rschema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "The generated " + r.kind +
					" token. Only returned on creation.",
				PlanModifiers: useState,
			},
			"created_at": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Timestamp when the token was created.",
				PlanModifiers:       useState,
			},
			"expires_at": rschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional RFC3339 expiration timestamp for the token (for example `2026-12-31T23:59:59Z`). If omitted, the token does not expire.",
				Validators:          []validator.String{newOptionalRFC3339Validator()},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"project_name": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Name of the project that owns the token.",
				PlanModifiers:       useState,
			},
			"created_by_name": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Display name of the user that created the token.",
				PlanModifiers:       useState,
			},
			"token_prefix": rschema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Prefix of the generated " + r.kind + " token.",
				PlanModifiers:       useState,
			},
		},
	}
}

func (r *tokenResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan tokenModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if invalidExpiresAt(plan.ExpiresAt, &resp.Diagnostics) {
		return
	}

	var expiresAt nullable.Nullable[string]
	if p := expiresAtPointer(plan.ExpiresAt); p != nil {
		expiresAt = nullable.NewNullableWithValue(*p)
	}
	state, err := r.create(ctx, r.client, plan.ProjectID.ValueString(),
		expiresAt, tokenModel{ProjectID: plan.ProjectID})
	if err != nil {
		resp.Diagnostics.AddError("Create "+r.kind+" token failed", err.Error())
		return
	}

	tflog.Trace(ctx, "created "+r.kind+" token", map[string]any{
		"id": state.ID.ValueString(), "project_id": state.ProjectID.ValueString(),
	})
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *tokenResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state tokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	projectID := state.ProjectID.ValueString()
	newState, found, err := r.find(ctx, r.client, projectID, state.ID.ValueString(), state)
	if err != nil {
		if projectMissing(ctx, r.client, projectID, err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Read "+r.kind+" token failed", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *tokenResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Update not supported", r.title()+
		" tokens cannot be updated; Terraform should plan a replacement.")
}

func (r *tokenResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state tokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if missingID(state.ID, &resp.Diagnostics) {
		return
	}

	projectID := state.ProjectID.ValueString()
	err := r.remove(ctx, r.client, projectID, state.ID.ValueString())
	if err != nil && !logclient.IsNotFoundError(err) &&
		!projectMissing(ctx, r.client, projectID, err) {
		resp.Diagnostics.AddError("Delete "+r.kind+" token failed", err.Error())
	}
}
