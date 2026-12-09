// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewayRegexGuardrailResource manages a custom regex guardrail through the public API.
type GatewayRegexGuardrailResource struct{ configured }

// GatewayRegexGuardrailModel stores the regex guardrail and its targets.
type GatewayRegexGuardrailModel struct {
	ID             types.String                  `tfsdk:"id"`
	Name           types.String                  `tfsdk:"name"`
	Description    types.String                  `tfsdk:"description"`
	Pattern        types.String                  `tfsdk:"pattern"`
	Flags          types.String                  `tfsdk:"flags"`
	Targets        []GatewayGuardrailTargetModel `tfsdk:"targets"`
	SampleMessages types.List                    `tfsdk:"sample_messages"`
	CreatedAt      types.String                  `tfsdk:"created_at"`
}

func (r *GatewayRegexGuardrailResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	r.runtime().Metadata(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	r.runtime().Schema(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.runtime().Create(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	r.runtime().Read(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.runtime().Update(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.runtime().Delete(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.runtime().ImportState(ctx, req, resp)
}

func (r *GatewayRegexGuardrailResource) runtime() *crudResource[
	GatewayRegexGuardrailModel,
	openapi.RegexGuardrailWrite,
	openapi.RegexGuardrailRead,
	openapi.RegexGuardrailWrite,
	openapi.RegexGuardrailRead,
	openapi.RegexGuardrailRead,
	openapi.RegexGuardrailRead,
] {
	const (
		collectionRoute = "/api/v1/gateway/guardrails/regex/"
		itemRoute       = "/api/v1/gateway/guardrails/regex/{guardrail_id}/"
	)
	expand := func(ctx context.Context, plan GatewayRegexGuardrailModel, diags *diag.Diagnostics) (openapi.RegexGuardrailWrite, bool) {
		targets, ok := gatewayGuardrailTargetsToOpenAPI(plan.Targets, diags)
		if !ok {
			return openapi.RegexGuardrailWrite{}, false
		}
		flags := plan.Flags.ValueString()
		body := openapi.RegexGuardrailWrite{
			Name:        plan.Name.ValueString(),
			Description: clearedNullableString(plan.Description),
			Pattern:     plan.Pattern.ValueString(),
			Flags:       &flags,
			Targets:     targets,
		}
		if cfg, hasCfg := tfConfigFromContext(ctx); hasCfg {
			if samples := gatewayGuardrailSampleMessagesToAPI(ctx, cfg, plan.SampleMessages, diags); samples != nil {
				msgs := make([]openapi.GuardrailSampleMessage, len(*samples))
				for i, m := range *samples {
					msgs[i] = openapi.GuardrailSampleMessage{
						Role:    openapi.GatewayRegexMessageRole(m.Role),
						Content: m.Content,
					}
				}
				body.SampleMessages = &msgs
			}
		}
		return body, !diags.HasError()
	}
	flatten := func(ctx context.Context, out *openapi.RegexGuardrailRead, model *GatewayRegexGuardrailModel, _ GatewayRegexGuardrailModel, diags *diag.Diagnostics) {
		model.ID = types.StringValue(out.Id)
		model.Name = types.StringValue(out.Name)
		model.Description = nullableStringValue(out.Description)
		model.Pattern = types.StringValue(out.Pattern)
		model.Flags = types.StringValue(out.Flags)
		model.Targets = gatewayGuardrailTargetsFromOpenAPI(out.Targets, diags)
		samples := make([]logclient.GatewayGuardrailSampleMessage, len(out.SampleMessages))
		for i, m := range out.SampleMessages {
			samples[i] = logclient.GatewayGuardrailSampleMessage{Role: string(m.Role), Content: m.Content}
		}
		model.SampleMessages = gatewayGuardrailSampleMessagesFromAPI(ctx, samples, diags)
		model.CreatedAt = types.StringValue(out.CreatedAt)
	}
	return &crudResource[
		GatewayRegexGuardrailModel,
		openapi.RegexGuardrailWrite,
		openapi.RegexGuardrailRead,
		openapi.RegexGuardrailWrite,
		openapi.RegexGuardrailRead,
		openapi.RegexGuardrailRead,
		openapi.RegexGuardrailRead,
	]{
		configured: r.configured,
		spec: crudSpec[
			GatewayRegexGuardrailModel,
			openapi.RegexGuardrailWrite,
			openapi.RegexGuardrailRead,
			openapi.RegexGuardrailWrite,
			openapi.RegexGuardrailRead,
			openapi.RegexGuardrailRead,
			openapi.RegexGuardrailRead,
		]{
			TypeSuffix:            "_gateway_regex_guardrail",
			DisplayName:           "Gateway regex guardrail",
			Schema:                gatewayRegexGuardrailSchema,
			GetID:                 func(m GatewayRegexGuardrailModel) types.String { return m.ID },
			SetID:                 func(m *GatewayRegexGuardrailModel, id string) { m.ID = types.StringValue(id) },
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
			ImportNoun:            "Gateway regex guardrail",
			ImportExampleResource: "order_ids",
			ImportExampleID:       "order-ids",
			ExpandCreate:          expand,
			Create: func(ctx context.Context, c *logclient.APIClient, _ GatewayRegexGuardrailModel, body openapi.RegexGuardrailWrite) (*http.Response, error) {
				return c.OpenAPI().CreateGatewayRegexGuardrailV1GatewayGuardrailsRegexPost(ctx, body)
			},
			FlattenCreate: flatten,
			Read: func(ctx context.Context, c *logclient.APIClient, state GatewayRegexGuardrailModel) (*http.Response, error) {
				return c.OpenAPI().GetGatewayRegexGuardrailV1GatewayGuardrailsRegexGuardrailIdGet(ctx, state.ID.ValueString())
			},
			FlattenRead: flatten,
			ExpandUpdate: func(ctx context.Context, plan, _ GatewayRegexGuardrailModel, diags *diag.Diagnostics) (openapi.RegexGuardrailWrite, bool) {
				return expand(ctx, plan, diags)
			},
			Update: func(ctx context.Context, c *logclient.APIClient, _, state GatewayRegexGuardrailModel, body openapi.RegexGuardrailWrite) (*http.Response, error) {
				return c.OpenAPI().PutGatewayRegexGuardrailV1GatewayGuardrailsRegexGuardrailIdPut(ctx, state.ID.ValueString(), body)
			},
			FlattenUpdate: flatten,
			Delete: func(ctx context.Context, c *logclient.APIClient, state GatewayRegexGuardrailModel) (*http.Response, error) {
				return c.OpenAPI().DeleteGatewayRegexGuardrailV1GatewayGuardrailsRegexGuardrailIdDelete(ctx, state.ID.ValueString())
			},
			List: func(ctx context.Context, c *logclient.APIClient, name string) ([]openapi.RegexGuardrailRead, error) {
				limit := int64(1)
				params := &openapi.ListGatewayRegexGuardrailsV1GatewayGuardrailsRegexGetParams{
					Name:  &name,
					Limit: &limit,
				}
				rawResp, err := c.OpenAPI().ListGatewayRegexGuardrailsV1GatewayGuardrailsRegexGet(ctx, params)
				out, err := logclient.DecodeOpenAPIResponse[openapi.RegexGuardrailsPage](ctx, http.MethodGet, collectionRoute, rawResp, err, http.StatusOK)
				if err != nil {
					return nil, err
				}
				return out.Guardrails, nil
			},
			ListItemKeys: func(item *openapi.RegexGuardrailRead) (string, string) {
				return item.Id, item.Name
			},
			Hooks: CRUDHooks[GatewayRegexGuardrailModel]{
				WrapClient: func(c *logclient.APIClient) *logclient.APIClient {
					return c.WithGatewayPatternRetryPolicy()
				},
				WrapError: func(method, _ string, err error) error {
					switch method {
					case http.MethodPost:
						return replacedError{err: err, msg: gatewayCreateErrorDetail(err,
							". A failed request may have stored the guardrail. Check the guardrail list and import it by name before retrying if the name already exists.")}
					case http.MethodPut:
						return replacedError{err: err, msg: gatewayUpdateErrorDetail(err)}
					default:
						return err
					}
				},
			},
		},
	}
}
