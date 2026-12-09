// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewayPresidioGuardrailResource manages a Presidio entity guardrail through the public API.
type GatewayPresidioGuardrailResource struct{ configured }

// GatewayPresidioGuardrailModel stores the Presidio guardrail and its targets.
type GatewayPresidioGuardrailModel struct {
	ID             types.String                  `tfsdk:"id"`
	Name           types.String                  `tfsdk:"name"`
	Description    types.String                  `tfsdk:"description"`
	ConnectionID   types.String                  `tfsdk:"connection_id"`
	OnError        types.String                  `tfsdk:"on_error"`
	EntityType     types.String                  `tfsdk:"entity_type"`
	Language       types.String                  `tfsdk:"language"`
	Operator       *GatewayPresidioOperatorModel `tfsdk:"operator"`
	ScoreThreshold types.Float64                 `tfsdk:"score_threshold"`
	Targets        []GatewayGuardrailTargetModel `tfsdk:"targets"`
	SampleTexts    types.List                    `tfsdk:"sample_texts"`
	Status         types.String                  `tfsdk:"status"`
	InactiveReason types.String                  `tfsdk:"inactive_reason"`
	CreatedAt      types.String                  `tfsdk:"created_at"`
}

// GatewayPresidioOperatorModel selects how Presidio anonymizes a detected entity.
type GatewayPresidioOperatorModel struct {
	Type     types.String `tfsdk:"type"`
	NewValue types.String `tfsdk:"new_value"`
}

func (r *GatewayPresidioGuardrailResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	r.runtime().Metadata(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	r.runtime().Schema(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.runtime().Create(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	r.runtime().Read(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.runtime().Update(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.runtime().Delete(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.runtime().ImportState(ctx, req, resp)
}

func (r *GatewayPresidioGuardrailResource) runtime() *crudResource[
	GatewayPresidioGuardrailModel,
	openapi.PresidioGuardrailInput,
	openapi.PublicPresidioGuardrailRead,
	openapi.PresidioGuardrailInput,
	openapi.PublicPresidioGuardrailRead,
	openapi.PublicPresidioGuardrailRead,
	openapi.PublicPresidioGuardrailRead,
] {
	const (
		collectionRoute = "/api/v1/gateway/guardrails/presidio/"
		itemRoute       = "/api/v1/gateway/guardrails/presidio/{guardrail_id}/"
	)
	expand := func(ctx context.Context, plan GatewayPresidioGuardrailModel, diags *diag.Diagnostics) (openapi.PresidioGuardrailInput, bool) {
		targets, ok := gatewayGuardrailTargetsToOpenAPI(plan.Targets, diags)
		if !ok {
			return openapi.PresidioGuardrailInput{}, false
		}
		op, ok := expandPresidioOperator(plan.Operator, diags)
		if !ok {
			return openapi.PresidioGuardrailInput{}, false
		}
		var sampleTexts nullable.Nullable[[]string]
		if cfg, hasCfg := tfConfigFromContext(ctx); hasCfg {
			if samples := gatewayGuardrailSampleTextsToAPI(ctx, cfg, plan.SampleTexts, diags); samples != nil {
				sampleTexts = nullable.NewNullableWithValue(*samples)
			}
		}
		return openapi.PresidioGuardrailInput{
			Name:           plan.Name.ValueString(),
			Description:    clearedNullableString(plan.Description),
			ConnectionId:   plan.ConnectionID.ValueString(),
			OnError:        openapi.GatewayGuardrailOnError(plan.OnError.ValueString()),
			EntityType:     plan.EntityType.ValueString(),
			Language:       plan.Language.ValueString(),
			Operator:       op,
			ScoreThreshold: clearedNullableFloat64(plan.ScoreThreshold),
			Targets:        targets,
			SampleTexts:    sampleTexts,
		}, !diags.HasError()
	}
	flatten := func(ctx context.Context, out *openapi.PublicPresidioGuardrailRead, model *GatewayPresidioGuardrailModel, _ GatewayPresidioGuardrailModel, diags *diag.Diagnostics) {
		model.ID = types.StringValue(out.Id)
		model.Name = types.StringValue(out.Name)
		model.Description = nullableStringValue(out.Description)
		model.ConnectionID = types.StringValue(out.ConnectionId)
		model.OnError = types.StringValue(string(out.OnError))
		model.EntityType = types.StringValue(out.EntityType)
		model.Language = types.StringValue(out.Language)
		model.Operator = flattenPresidioOperator(out.Operator, diags)
		model.ScoreThreshold = nullableFloat64Value(out.ScoreThreshold)
		model.Targets = gatewayGuardrailTargetsFromOpenAPI(out.Targets, diags)
		model.SampleTexts = gatewayGuardrailSampleTextsFromAPI(ctx, out.SampleTexts, diags)
		model.Status = types.StringValue(string(out.Status))
		model.InactiveReason = nullableEnumValue(out.InactiveReason)
		model.CreatedAt = types.StringValue(out.CreatedAt)
	}
	return &crudResource[
		GatewayPresidioGuardrailModel,
		openapi.PresidioGuardrailInput,
		openapi.PublicPresidioGuardrailRead,
		openapi.PresidioGuardrailInput,
		openapi.PublicPresidioGuardrailRead,
		openapi.PublicPresidioGuardrailRead,
		openapi.PublicPresidioGuardrailRead,
	]{
		configured: r.configured,
		spec: crudSpec[
			GatewayPresidioGuardrailModel,
			openapi.PresidioGuardrailInput,
			openapi.PublicPresidioGuardrailRead,
			openapi.PresidioGuardrailInput,
			openapi.PublicPresidioGuardrailRead,
			openapi.PublicPresidioGuardrailRead,
			openapi.PublicPresidioGuardrailRead,
		]{
			TypeSuffix:            "_gateway_presidio_guardrail",
			DisplayName:           "Gateway Presidio guardrail",
			Schema:                gatewayPresidioGuardrailSchema,
			GetID:                 func(m GatewayPresidioGuardrailModel) types.String { return m.ID },
			SetID:                 func(m *GatewayPresidioGuardrailModel, id string) { m.ID = types.StringValue(id) },
			CreateMethod:          http.MethodPost,
			CreateRoute:           collectionRoute,
			CreateStatuses:        []int{http.StatusCreated},
			ReadMethod:            http.MethodGet,
			ReadRoute:             itemRoute,
			ReadStatus:            http.StatusOK,
			UpdateMethod:          http.MethodPut,
			UpdateRoute:           itemRoute,
			UpdateStatus:          http.StatusOK,
			DeleteMethod:          http.MethodDelete,
			DeleteRoute:           itemRoute,
			DeleteStatuses:        []int{http.StatusNoContent, http.StatusOK},
			ImportNoun:            "Gateway Presidio guardrail",
			ImportExampleResource: "email",
			ImportExampleID:       "email-addresses",
			ExpandCreate:          expand,
			Create: func(ctx context.Context, c *logclient.APIClient, _ GatewayPresidioGuardrailModel, body openapi.PresidioGuardrailInput) (*http.Response, error) {
				return c.OpenAPI().CreateGatewayPresidioGuardrailV1GatewayGuardrailsPresidioPost(ctx, body)
			},
			FlattenCreate: flatten,
			Read: func(ctx context.Context, c *logclient.APIClient, state GatewayPresidioGuardrailModel) (*http.Response, error) {
				return c.OpenAPI().GetGatewayPresidioGuardrailV1GatewayGuardrailsPresidioGuardrailIdGet(ctx, state.ID.ValueString())
			},
			FlattenRead: flatten,
			ExpandUpdate: func(ctx context.Context, plan, _ GatewayPresidioGuardrailModel, diags *diag.Diagnostics) (openapi.PresidioGuardrailInput, bool) {
				return expand(ctx, plan, diags)
			},
			Update: func(ctx context.Context, c *logclient.APIClient, _, state GatewayPresidioGuardrailModel, body openapi.PresidioGuardrailInput) (*http.Response, error) {
				return c.OpenAPI().ReplaceGatewayPresidioGuardrailV1GatewayGuardrailsPresidioGuardrailIdPut(ctx, state.ID.ValueString(), body)
			},
			FlattenUpdate: flatten,
			Delete: func(ctx context.Context, c *logclient.APIClient, state GatewayPresidioGuardrailModel) (*http.Response, error) {
				return c.OpenAPI().DeleteGatewayPresidioGuardrailV1GatewayGuardrailsPresidioGuardrailIdDelete(ctx, state.ID.ValueString())
			},
			List: func(ctx context.Context, c *logclient.APIClient, name string) ([]openapi.PublicPresidioGuardrailRead, error) {
				limit := int64(1)
				params := &openapi.ListGatewayPresidioGuardrailsV1GatewayGuardrailsPresidioGetParams{
					Name:  &name,
					Limit: &limit,
				}
				rawResp, err := c.OpenAPI().ListGatewayPresidioGuardrailsV1GatewayGuardrailsPresidioGet(ctx, params)
				out, err := logclient.DecodeOpenAPIResponse[openapi.PublicPresidioGuardrailsPage](ctx, http.MethodGet, collectionRoute, rawResp, err, http.StatusOK)
				if err != nil {
					return nil, err
				}
				return out.Guardrails, nil
			},
			ListItemKeys: func(item *openapi.PublicPresidioGuardrailRead) (string, string) {
				return item.Id, item.Name
			},
			Hooks: CRUDHooks[GatewayPresidioGuardrailModel]{
				WrapError: func(method, _ string, err error) error {
					var unavail *logclient.EndpointUnavailableError
					if method == http.MethodPost && !errors.As(err, &unavail) {
						return withErrorHint(err, ". A failed request may have stored the guardrail. Check the guardrail list and import it by name before retrying if the name already exists.")
					}
					return err
				},
			},
		},
	}
}

func expandPresidioOperator(op *GatewayPresidioOperatorModel, diags *diag.Diagnostics) (nullable.Nullable[openapi.PresidioOperator], bool) {
	if op == nil {
		return nullable.NewNullNullable[openapi.PresidioOperator](), true
	}
	var out openapi.PresidioOperator
	var err error
	switch op.Type.ValueString() {
	case "redact":
		err = out.FromPresidioRedactOperator(openapi.PresidioRedactOperator{
			Type: openapi.PresidioRedactOperatorType("redact"),
		})
	case "replace":
		err = out.FromPresidioReplaceOperator(openapi.PresidioReplaceOperator{
			Type:     openapi.PresidioReplaceOperatorType("replace"),
			NewValue: op.NewValue.ValueString(),
		})
	default:
		diags.AddError("Invalid Presidio operator", "unsupported operator type: "+op.Type.ValueString())
		return nil, false
	}
	if err != nil {
		diags.AddError("Encode Presidio operator failed", err.Error())
		return nil, false
	}
	return nullable.NewNullableWithValue(out), true
}

func flattenPresidioOperator(n nullable.Nullable[openapi.PresidioOperator], diags *diag.Diagnostics) *GatewayPresidioOperatorModel {
	if !n.IsSpecified() || n.IsNull() {
		return nil
	}
	op, err := n.Get()
	if err != nil {
		return nil
	}
	raw, err := op.MarshalJSON()
	if err != nil {
		diags.AddError("Decode Presidio operator failed", err.Error())
		return nil
	}
	var decoded struct {
		Type     string  `json:"type"`
		NewValue *string `json:"new_value"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		diags.AddError("Decode Presidio operator failed", err.Error())
		return nil
	}
	return &GatewayPresidioOperatorModel{
		Type:     types.StringValue(decoded.Type),
		NewValue: types.StringPointerValue(decoded.NewValue),
	}
}
