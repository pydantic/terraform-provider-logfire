// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewayGuardrailConnectionResource manages a Presidio connection through the public API.
type GatewayGuardrailConnectionResource struct{ configured }

// GatewayGuardrailConnectionModel stores the connection and the last configured bearer token.
type GatewayGuardrailConnectionModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	BaseURL        types.String `tfsdk:"base_url"`
	AuthType       types.String `tfsdk:"auth_type"`
	BearerToken    types.String `tfsdk:"bearer_token"`
	TimeoutMS      types.Int64  `tfsdk:"timeout_ms"`
	Enabled        types.Bool   `tfsdk:"enabled"`
	GuardrailCount types.Int64  `tfsdk:"guardrail_count"`
	CreatedAt      types.String `tfsdk:"created_at"`
}

func (r *GatewayGuardrailConnectionResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	r.runtime().Metadata(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	r.runtime().Schema(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.runtime().Create(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	r.runtime().Read(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.runtime().Update(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.runtime().Delete(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.runtime().ImportState(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.runtime().ModifyPlan(ctx, req, resp)
}

func (r *GatewayGuardrailConnectionResource) runtime() *crudResource[
	GatewayGuardrailConnectionModel,
	openapi.GuardrailConnectionCreate,
	openapi.PublicGuardrailConnectionRead,
	openapi.GuardrailConnectionUpdate,
	openapi.PublicGuardrailConnectionRead,
	openapi.PublicGuardrailConnectionRead,
	openapi.PublicGuardrailConnectionRead,
] {
	var authChanged bool
	const (
		collectionRoute = "/api/v1/gateway/guardrail-connections/"
		itemRoute       = "/api/v1/gateway/guardrail-connections/{connection_id}/"
	)
	return &crudResource[
		GatewayGuardrailConnectionModel,
		openapi.GuardrailConnectionCreate,
		openapi.PublicGuardrailConnectionRead,
		openapi.GuardrailConnectionUpdate,
		openapi.PublicGuardrailConnectionRead,
		openapi.PublicGuardrailConnectionRead,
		openapi.PublicGuardrailConnectionRead,
	]{
		configured: r.configured,
		spec: crudSpec[
			GatewayGuardrailConnectionModel,
			openapi.GuardrailConnectionCreate,
			openapi.PublicGuardrailConnectionRead,
			openapi.GuardrailConnectionUpdate,
			openapi.PublicGuardrailConnectionRead,
			openapi.PublicGuardrailConnectionRead,
			openapi.PublicGuardrailConnectionRead,
		]{
			TypeSuffix:            "_gateway_guardrail_connection",
			DisplayName:           "Gateway guardrail connection",
			Schema:                gatewayGuardrailConnectionSchema,
			GetID:                 func(m GatewayGuardrailConnectionModel) types.String { return m.ID },
			SetID:                 func(m *GatewayGuardrailConnectionModel, id string) { m.ID = types.StringValue(id) },
			CreateMethod:          http.MethodPost,
			CreateRoute:           collectionRoute,
			CreateStatuses:        []int{http.StatusCreated},
			ReadMethod:            http.MethodGet,
			ReadRoute:             itemRoute,
			ReadStatus:            http.StatusOK,
			UpdateMethod:          http.MethodPatch,
			UpdateRoute:           itemRoute,
			UpdateStatus:          http.StatusOK,
			DeleteMethod:          http.MethodDelete,
			DeleteRoute:           itemRoute,
			DeleteStatuses:        []int{http.StatusNoContent, http.StatusOK},
			ImportNoun:            "Gateway guardrail connection",
			ImportExampleResource: "presidio",
			ImportExampleID:       "presidio",
			Redact: func(m GatewayGuardrailConnectionModel) []string {
				return []string{m.BearerToken.ValueString()}
			},
			ExpandCreate: func(_ context.Context, plan GatewayGuardrailConnectionModel, diags *diag.Diagnostics) (openapi.GuardrailConnectionCreate, bool) {
				auth, err := plan.createAuth()
				if err != nil {
					diags.AddError("Create Gateway guardrail connection failed", err.Error())
					return openapi.GuardrailConnectionCreate{}, false
				}
				timeoutMS := plan.TimeoutMS.ValueInt64()
				enabled := plan.Enabled.ValueBool()
				return openapi.GuardrailConnectionCreate{
					Name:      plan.Name.ValueString(),
					Provider:  openapi.GuardrailConnectionCreateProvider("presidio"),
					BaseUrl:   plan.BaseURL.ValueString(),
					Auth:      auth,
					TimeoutMs: &timeoutMS,
					Enabled:   &enabled,
				}, true
			},
			Create: func(ctx context.Context, c *logclient.APIClient, _ GatewayGuardrailConnectionModel, body openapi.GuardrailConnectionCreate) (*http.Response, error) {
				return c.OpenAPI().CreateGatewayGuardrailConnectionV1GatewayGuardrailConnectionsPost(ctx, body)
			},
			FlattenCreate: func(_ context.Context, out *openapi.PublicGuardrailConnectionRead, model *GatewayGuardrailConnectionModel, _ GatewayGuardrailConnectionModel, _ *diag.Diagnostics) {
				model.refresh(out)
			},
			Read: func(ctx context.Context, c *logclient.APIClient, state GatewayGuardrailConnectionModel) (*http.Response, error) {
				return c.OpenAPI().GetGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdGet(ctx, state.ID.ValueString())
			},
			FlattenRead: func(_ context.Context, out *openapi.PublicGuardrailConnectionRead, state *GatewayGuardrailConnectionModel, _ GatewayGuardrailConnectionModel, _ *diag.Diagnostics) {
				state.refresh(out)
			},
			ExpandUpdate: func(_ context.Context, plan, state GatewayGuardrailConnectionModel, diags *diag.Diagnostics) (openapi.GuardrailConnectionUpdate, bool) {
				var patch openapi.GuardrailConnectionUpdate
				changed := false
				if !plan.Name.Equal(state.Name) {
					patch.Name = plan.Name.ValueStringPointer()
					changed = true
				}
				if !plan.BaseURL.Equal(state.BaseURL) {
					patch.BaseUrl = plan.BaseURL.ValueStringPointer()
					changed = true
				}
				// The API requires the token with every base_url change of a bearer
				// connection, so a stored token never follows a moved address.
				authChanged = !plan.AuthType.Equal(state.AuthType) || !plan.BearerToken.Equal(state.BearerToken)
				if authChanged || patch.BaseUrl != nil {
					auth, err := plan.updateAuth()
					if err != nil {
						diags.AddError("Update Gateway guardrail connection failed", err.Error())
						return openapi.GuardrailConnectionUpdate{}, false
					}
					patch.Auth = &auth
					changed = true
				}
				if !plan.TimeoutMS.Equal(state.TimeoutMS) {
					patch.TimeoutMs = plan.TimeoutMS.ValueInt64Pointer()
					changed = true
				}
				if !plan.Enabled.Equal(state.Enabled) {
					patch.Enabled = plan.Enabled.ValueBoolPointer()
					changed = true
				}
				return patch, changed
			},
			Update: func(ctx context.Context, c *logclient.APIClient, _, state GatewayGuardrailConnectionModel, body openapi.GuardrailConnectionUpdate) (*http.Response, error) {
				return c.OpenAPI().UpdateGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdPatch(ctx, state.ID.ValueString(), body)
			},
			FlattenUpdate: func(_ context.Context, out *openapi.PublicGuardrailConnectionRead, model *GatewayGuardrailConnectionModel, _ GatewayGuardrailConnectionModel, _ *diag.Diagnostics) {
				model.refresh(out)
			},
			Delete: func(ctx context.Context, c *logclient.APIClient, state GatewayGuardrailConnectionModel) (*http.Response, error) {
				return c.OpenAPI().DeleteGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdDelete(ctx, state.ID.ValueString())
			},
			List: func(ctx context.Context, c *logclient.APIClient, name string) ([]openapi.PublicGuardrailConnectionRead, error) {
				limit := int64(1)
				params := &openapi.ListGatewayGuardrailConnectionsV1GatewayGuardrailConnectionsGetParams{
					Name:  &name,
					Limit: &limit,
				}
				rawResp, err := c.OpenAPI().ListGatewayGuardrailConnectionsV1GatewayGuardrailConnectionsGet(ctx, params)
				out, err := logclient.DecodeOpenAPIResponse[openapi.PublicGuardrailConnectionsPage](ctx, http.MethodGet, collectionRoute, rawResp, err, http.StatusOK)
				if err != nil {
					return nil, err
				}
				return out.Connections, nil
			},
			ListItemKeys: func(item *openapi.PublicGuardrailConnectionRead) (string, string) {
				return item.Id, item.Name
			},
			Hooks: CRUDHooks[GatewayGuardrailConnectionModel]{
				ValidatePlan: func(_ context.Context, plan GatewayGuardrailConnectionModel, diags *diag.Diagnostics) {
					// A value that was unknown in the plan is known now.
					plan.checkAuth(diags)
				},
				ModifyPlan: func(ctx context.Context, _ *logclient.APIClient, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
					if req.Plan.Raw.IsNull() {
						return
					}
					var plan GatewayGuardrailConnectionModel
					resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
					if !resp.Diagnostics.HasError() {
						plan.checkAuth(&resp.Diagnostics)
					}
				},
				WrapError: func(method, _ string, err error) error {
					var unavail *logclient.EndpointUnavailableError
					switch method {
					case http.MethodPost:
						if errors.As(err, &unavail) {
							return err
						}
						return withErrorHint(err, ". A failed request may have stored the connection. Check the connection list and import it by name before retrying if the name already exists.")
					case http.MethodPatch:
						if authChanged {
							return withErrorHint(err, ". Logfire keeps the stored connection and token until an update succeeds, so retry the apply before revoking the previous token.")
						}
					case http.MethodDelete:
						if logclient.IsConflictError(err) {
							return withErrorHint(err, ". Delete the Presidio guardrails that use this connection, or point them at another connection, first.")
						}
					}
					return err
				},
			},
		},
	}
}

func (m *GatewayGuardrailConnectionModel) createAuth() (openapi.GuardrailConnectionAuthCreate, error) {
	var out openapi.GuardrailConnectionAuthCreate
	if m.AuthType.ValueString() != "bearer" {
		return out, out.FromGuardrailConnectionNoAuth(openapi.GuardrailConnectionNoAuth{
			Type: openapi.GuardrailConnectionNoAuthType("none"),
		})
	}
	return out, out.FromGuardrailConnectionBearerAuth(openapi.GuardrailConnectionBearerAuth{
		Type:  openapi.GuardrailConnectionBearerAuthType("bearer"),
		Token: m.BearerToken.ValueStringPointer(),
	})
}

func (m *GatewayGuardrailConnectionModel) updateAuth() (openapi.GuardrailConnectionAuthUpdate, error) {
	var out openapi.GuardrailConnectionAuthUpdate
	if m.AuthType.ValueString() != "bearer" {
		return out, out.FromGuardrailConnectionNoAuth(openapi.GuardrailConnectionNoAuth{
			Type: openapi.GuardrailConnectionNoAuthType("none"),
		})
	}
	return out, out.FromGuardrailConnectionBearerAuthUpdate(openapi.GuardrailConnectionBearerAuthUpdate{
		Type:  openapi.GuardrailConnectionBearerAuthUpdateType("bearer"),
		Token: m.BearerToken.ValueStringPointer(),
	})
}

func (m *GatewayGuardrailConnectionModel) refresh(out *openapi.PublicGuardrailConnectionRead) {
	m.ID = types.StringValue(out.Id)
	m.Name = types.StringValue(out.Name)
	m.BaseURL = types.StringValue(out.BaseUrl)
	m.AuthType = types.StringValue(string(out.Auth.Type))
	m.TimeoutMS = types.Int64Value(out.TimeoutMs)
	m.Enabled = types.BoolValue(out.Enabled)
	m.GuardrailCount = types.Int64Value(out.GuardrailCount)
	m.CreatedAt = types.StringValue(out.CreatedAt)
}

type hintedError struct {
	err  error
	hint string
}

func withErrorHint(err error, hint string) error {
	return hintedError{err: err, hint: hint}
}

func (e hintedError) Error() string { return e.err.Error() + e.hint }
func (e hintedError) Unwrap() error { return e.err }
