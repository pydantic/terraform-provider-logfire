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
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewayPrebuiltGuardrailResource manages the configuration of one guardrail template.
type GatewayPrebuiltGuardrailResource struct{ configured }

// GatewayPrebuiltGuardrailModel stores the targets of a prebuilt guardrail.
type GatewayPrebuiltGuardrailModel struct {
	ID             types.String                  `tfsdk:"id"`
	TemplateSlug   types.String                  `tfsdk:"template_slug"`
	Targets        []GatewayGuardrailTargetModel `tfsdk:"targets"`
	SampleMessages types.List                    `tfsdk:"sample_messages"`
	Name           types.String                  `tfsdk:"name"`
	Description    types.String                  `tfsdk:"description"`
	Category       types.String                  `tfsdk:"category"`
}

func (r *GatewayPrebuiltGuardrailResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	r.runtime().Metadata(ctx, req, resp)
}

func (r *GatewayPrebuiltGuardrailResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	r.runtime().Schema(ctx, req, resp)
}

func (r *GatewayPrebuiltGuardrailResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.runtime().Create(ctx, req, resp)
}

func (r *GatewayPrebuiltGuardrailResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	r.runtime().Read(ctx, req, resp)
}

func (r *GatewayPrebuiltGuardrailResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.runtime().Update(ctx, req, resp)
}

func (r *GatewayPrebuiltGuardrailResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.runtime().Delete(ctx, req, resp)
}

// ImportState imports a prebuilt guardrail by its template slug.
func (r *GatewayPrebuiltGuardrailResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	slug := strings.TrimSpace(req.ID)
	if slug == "" {
		resp.Diagnostics.AddError("Missing import ID", `Expected the template slug. Example: terraform import logfire_gateway_prebuilt_guardrail.email_addresses "pii-email"`)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), slug)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("template_slug"), slug)...)
}

func (r *GatewayPrebuiltGuardrailResource) runtime() *crudResource[
	GatewayPrebuiltGuardrailModel,
	openapi.PrebuiltGuardrailPut,
	openapi.PrebuiltGuardrailRead,
	openapi.PrebuiltGuardrailPut,
	openapi.PrebuiltGuardrailRead,
	openapi.PrebuiltGuardrailRead,
	struct{},
] {
	const itemRoute = "/api/v1/gateway/guardrails/prebuilt/{template_slug}/"
	expand := func(ctx context.Context, plan GatewayPrebuiltGuardrailModel, diags *diag.Diagnostics) (openapi.PrebuiltGuardrailPut, bool) {
		targets, ok := gatewayGuardrailTargetsToOpenAPI(plan.Targets, diags)
		if !ok {
			return openapi.PrebuiltGuardrailPut{}, false
		}
		body := openapi.PrebuiltGuardrailPut{Targets: targets}
		if cfg, hasCfg := tfConfigFromContext(ctx); hasCfg {
			if samples := gatewayGuardrailSampleMessagesToAPI(ctx, cfg, plan.SampleMessages, diags); samples != nil {
				msgs := make([]openapi.PrebuiltGuardrailSampleMessage, len(*samples))
				for i, m := range *samples {
					msgs[i] = openapi.PrebuiltGuardrailSampleMessage{
						Role:    openapi.GatewayRegexMessageRole(m.Role),
						Content: m.Content,
					}
				}
				body.SampleMessages = &msgs
			}
		}
		return body, !diags.HasError()
	}
	flatten := func(ctx context.Context, out *openapi.PrebuiltGuardrailRead, model *GatewayPrebuiltGuardrailModel, _ GatewayPrebuiltGuardrailModel, diags *diag.Diagnostics) {
		model.ID = types.StringValue(out.TemplateSlug)
		model.TemplateSlug = types.StringValue(out.TemplateSlug)
		model.Name = types.StringValue(out.Name)
		model.Description = types.StringValue(out.Description)
		model.Category = types.StringValue(out.Category)
		model.Targets = gatewayGuardrailTargetsFromOpenAPI(out.Targets, diags)
		samples := make([]logclient.GatewayGuardrailSampleMessage, len(out.SampleMessages))
		for i, m := range out.SampleMessages {
			samples[i] = logclient.GatewayGuardrailSampleMessage{Role: string(m.Role), Content: m.Content}
		}
		model.SampleMessages = gatewayGuardrailSampleMessagesFromAPI(ctx, samples, diags)
	}
	return &crudResource[
		GatewayPrebuiltGuardrailModel,
		openapi.PrebuiltGuardrailPut,
		openapi.PrebuiltGuardrailRead,
		openapi.PrebuiltGuardrailPut,
		openapi.PrebuiltGuardrailRead,
		openapi.PrebuiltGuardrailRead,
		struct{},
	]{
		configured: r.configured,
		spec: crudSpec[
			GatewayPrebuiltGuardrailModel,
			openapi.PrebuiltGuardrailPut,
			openapi.PrebuiltGuardrailRead,
			openapi.PrebuiltGuardrailPut,
			openapi.PrebuiltGuardrailRead,
			openapi.PrebuiltGuardrailRead,
			struct{},
		]{
			TypeSuffix:       "_gateway_prebuilt_guardrail",
			DisplayName:      "Gateway prebuilt guardrail",
			Schema:           gatewayPrebuiltGuardrailSchema,
			GetID:            func(m GatewayPrebuiltGuardrailModel) types.String { return m.ID },
			SetID:            func(m *GatewayPrebuiltGuardrailModel, id string) { m.ID = types.StringValue(id) },
			CreateMethod:     http.MethodPut,
			CreateRoute:      itemRoute,
			CreateStatuses:   []int{http.StatusOK},
			IdempotentCreate: true,
			ReadMethod:       http.MethodGet,
			ReadRoute:        itemRoute,
			ReadStatus:       http.StatusOK,
			UpdateMethod:     http.MethodPut,
			UpdateRoute:      itemRoute,
			UpdateStatus:     http.StatusOK,
			DeleteMethod:     http.MethodDelete,
			DeleteRoute:      itemRoute,
			DeleteStatuses:   []int{http.StatusNoContent, http.StatusOK},
			ExpandCreate:     expand,
			Create: func(ctx context.Context, c *logclient.APIClient, plan GatewayPrebuiltGuardrailModel, body openapi.PrebuiltGuardrailPut) (*http.Response, error) {
				return c.OpenAPI().PutGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugPut(ctx, plan.TemplateSlug.ValueString(), body)
			},
			FlattenCreate: flatten,
			Read: func(ctx context.Context, c *logclient.APIClient, state GatewayPrebuiltGuardrailModel) (*http.Response, error) {
				return c.OpenAPI().GetGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugGet(ctx, state.ID.ValueString())
			},
			FlattenRead: flatten,
			ExpandUpdate: func(ctx context.Context, plan, _ GatewayPrebuiltGuardrailModel, diags *diag.Diagnostics) (openapi.PrebuiltGuardrailPut, bool) {
				return expand(ctx, plan, diags)
			},
			Update: func(ctx context.Context, c *logclient.APIClient, plan, _ GatewayPrebuiltGuardrailModel, body openapi.PrebuiltGuardrailPut) (*http.Response, error) {
				return c.OpenAPI().PutGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugPut(ctx, plan.TemplateSlug.ValueString(), body)
			},
			FlattenUpdate: flatten,
			Delete: func(ctx context.Context, c *logclient.APIClient, state GatewayPrebuiltGuardrailModel) (*http.Response, error) {
				return c.OpenAPI().DeleteGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugDelete(ctx, state.ID.ValueString())
			},
		},
	}
}
