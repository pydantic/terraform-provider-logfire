// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

type testRuntimeModel struct {
	ID        types.String `tfsdk:"id"`
	ProjectID types.String `tfsdk:"project_id"`
	Name      types.String `tfsdk:"name"`
	Secret    types.String `tfsdk:"secret"`
	Computed  types.String `tfsdk:"computed"`
}

type testRuntimeDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Secret   string `json:"secret,omitempty"`
	Computed string `json:"computed,omitempty"`
}

func testRuntimeSchema() schema.Schema {
	return schema.Schema{
		MarkdownDescription: "Test runtime resource.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{Computed: true},
			"project_id": schema.StringAttribute{Optional: true},
			"name":       schema.StringAttribute{Required: true},
			"secret":     schema.StringAttribute{Optional: true, Computed: true, Sensitive: true},
			"computed":   schema.StringAttribute{Computed: true},
		},
	}
}

func newTestCRUDResource(
	c *logclient.APIClient,
	httpClient *http.Client,
	baseURL string,
	projectScoped bool,
	mutable bool,
	followUp bool,
	hooks CRUDHooks[testRuntimeModel],
	listFn func(context.Context, *logclient.APIClient, string) ([]testRuntimeDTO, error),
) *crudResource[testRuntimeModel, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO] {
	doJSON := func(ctx context.Context, method, url string, body *testRuntimeDTO) (*http.Response, error) {
		var rdr *strings.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = strings.NewReader(string(raw))
		} else {
			rdr = strings.NewReader("")
		}
		req, err := http.NewRequestWithContext(ctx, method, url, rdr)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return httpClient.Do(req)
	}

	spec := crudSpec[testRuntimeModel, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO]{
		TypeSuffix:    "_test_widget",
		DisplayName:   "Test widget",
		Schema:        testRuntimeSchema,
		ProjectScoped: projectScoped,
		GetID:         func(m testRuntimeModel) types.String { return m.ID },
		SetID:         func(m *testRuntimeModel, id string) { m.ID = types.StringValue(id) },
		GetProjectID:  func(m testRuntimeModel) string { return m.ProjectID.ValueString() },
		SetProjectID:  func(m *testRuntimeModel, id string) { m.ProjectID = types.StringValue(id) },
		CreateRoute:   "/api/v1/widgets/",
		ReadRoute:     "/api/v1/widgets/{id}/",
		UpdateRoute:   "/api/v1/widgets/{id}/",
		DeleteRoute:   "/api/v1/widgets/{id}/",
		ExpandCreate: func(_ context.Context, plan testRuntimeModel, _ *diag.Diagnostics) (testRuntimeDTO, bool) {
			return testRuntimeDTO{Name: plan.Name.ValueString(), Secret: plan.Secret.ValueString()}, true
		},
		Create: func(ctx context.Context, _ *logclient.APIClient, _ testRuntimeModel, body testRuntimeDTO) (*http.Response, error) {
			return doJSON(ctx, http.MethodPost, baseURL+"/api/v1/widgets/", &body)
		},
		FlattenCreate: func(_ context.Context, out *testRuntimeDTO, model *testRuntimeModel, _ testRuntimeModel, _ *diag.Diagnostics) {
			model.ID = types.StringValue(out.ID)
			model.Name = types.StringValue(out.Name)
			if out.Secret != "" {
				model.Secret = types.StringValue(out.Secret)
			}
			if out.Computed != "" {
				model.Computed = types.StringValue(out.Computed)
			} else {
				model.Computed = types.StringNull()
			}
		},
		FollowUpReadAfterCreate: followUp,
		Read: func(ctx context.Context, _ *logclient.APIClient, state testRuntimeModel) (*http.Response, error) {
			return doJSON(ctx, http.MethodGet, baseURL+"/api/v1/widgets/"+state.ID.ValueString()+"/", nil)
		},
		FlattenRead: func(_ context.Context, out *testRuntimeDTO, state *testRuntimeModel, prior testRuntimeModel, _ *diag.Diagnostics) {
			state.ID = types.StringValue(out.ID)
			state.Name = types.StringValue(out.Name)
			// Preserve create-only secret from prior state.
			state.Secret = prior.Secret
			state.Computed = types.StringValue(out.Computed)
		},
		Delete: func(ctx context.Context, _ *logclient.APIClient, state testRuntimeModel) (*http.Response, error) {
			return doJSON(ctx, http.MethodDelete, baseURL+"/api/v1/widgets/"+state.ID.ValueString()+"/", nil)
		},
		List: listFn,
		ListItemKeys: func(item *testRuntimeDTO) (string, string) {
			return item.ID, item.Name
		},
		Redact: func(m testRuntimeModel) []string {
			if m.Secret.ValueString() != "" {
				return []string{m.Secret.ValueString()}
			}
			return nil
		},
		Hooks: hooks,
	}

	if mutable {
		spec.ExpandUpdate = func(_ context.Context, plan, _ testRuntimeModel, _ *diag.Diagnostics) (testRuntimeDTO, bool) {
			return testRuntimeDTO{Name: plan.Name.ValueString()}, true
		}
		spec.Update = func(ctx context.Context, _ *logclient.APIClient, _, state testRuntimeModel, body testRuntimeDTO) (*http.Response, error) {
			return doJSON(ctx, http.MethodPatch, baseURL+"/api/v1/widgets/"+state.ID.ValueString()+"/", &body)
		}
		spec.FlattenUpdate = func(_ context.Context, out *testRuntimeDTO, model *testRuntimeModel, prior testRuntimeModel, _ *diag.Diagnostics) {
			model.ID = types.StringValue(out.ID)
			model.Name = types.StringValue(out.Name)
			model.Secret = prior.Secret
			if out.Computed != "" {
				model.Computed = types.StringValue(out.Computed)
			}
		}
		spec.FollowUpReadAfterUpdate = followUp
	}

	return &crudResource[testRuntimeModel, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO, testRuntimeDTO]{
		configured: configured{client: c},
		spec:       spec,
	}
}

func TestCRUDResourceFollowUpReadPersistsPartialStateAndPreservesSecret(t *testing.T) {
	t.Parallel()
	var failGet atomic.Bool
	failGet.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/widgets/":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(testRuntimeDTO{
				ID:     "w-123",
				Name:   "alpha",
				Secret: "super-secret-once",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/widgets/w-123/":
			if failGet.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"detail":"transient failure leaking super-secret-once"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(testRuntimeDTO{
				ID:       "w-123",
				Name:     "alpha",
				Computed: "from-get",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := logclient.NewAPIClient(srv.URL, "test-token", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	res := newTestCRUDResource(c, srv.Client(), srv.URL, false, true, true, CRUDHooks[testRuntimeModel]{}, nil)

	// Secret is null in plan (server-generated on POST); follow-up GET redaction
	// must still scrub the newly issued secret populated by FlattenCreate.
	planState := stateOf(t, res, testRuntimeModel{
		Name:   types.StringValue("alpha"),
		Secret: types.StringNull(),
	})
	createResp := fwresource.CreateResponse{State: tfsdk.State{Schema: planState.Schema}}
	res.Create(t.Context(), fwresource.CreateRequest{Plan: tfsdk.Plan(planState)}, &createResp)
	if !createResp.Diagnostics.HasError() {
		t.Fatal("expected follow-up read error, got none")
	}
	// Known ID and one-time secret must ALREADY be saved in state despite follow-up read failure.
	var saved testRuntimeModel
	if diags := createResp.State.Get(t.Context(), &saved); diags.HasError() {
		t.Fatalf("reading saved partial state: %v", diags)
	}
	if saved.ID.ValueString() != "w-123" || saved.Secret.ValueString() != "super-secret-once" {
		t.Fatalf("partial state lost ID or secret: got %+v", saved)
	}
	// Secret redaction must scrub the secret from the follow-up error message.
	if strings.Contains(createResp.Diagnostics[0].Detail(), "super-secret-once") {
		t.Fatalf("error diagnostic leaked secret: %s", createResp.Diagnostics[0].Detail())
	}

	// Follow-up Read now succeeds and preserves the create-only secret from prior state.
	failGet.Store(false)
	readResp := fwresource.ReadResponse{State: createResp.State}
	res.Read(t.Context(), fwresource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("unexpected Read error: %v", readResp.Diagnostics)
	}
	var refreshed testRuntimeModel
	_ = readResp.State.Get(t.Context(), &refreshed)
	if refreshed.Secret.ValueString() != "super-secret-once" || refreshed.Computed.ValueString() != "from-get" {
		t.Fatalf("refreshed state = %+v, want secret preserved and computed=from-get", refreshed)
	}
}

func TestCRUDResourceImmutableHooksAndImportModes(t *testing.T) {
	t.Parallel()
	const projectID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7e111"
	const itemID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7e222"
	var projectGone atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/":
			_ = json.NewEncoder(w).Encode([]map[string]any{testProjectListRead(projectID, "demo")})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/"+projectID+"/":
			if projectGone.Load() {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Project not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(testProjectListRead(projectID, "demo"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/widgets/"+itemID+"/":
			if projectGone.Load() {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"detail":"Forbidden"}`))
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"detail":"Method Not Allowed"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/widgets/"+itemID+"/":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"Widget not found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := logclient.NewAPIClient(srv.URL, "test-token", srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	var validateCalled, modifyCalled bool
	hooks := CRUDHooks[testRuntimeModel]{
		ValidatePlan: func(_ context.Context, plan testRuntimeModel, diags *diag.Diagnostics) {
			validateCalled = true
			if plan.Name.ValueString() == "bad" {
				diags.AddAttributeError(path.Root("name"), "Invalid name", "name cannot be bad")
			}
		},
		ModifyPlan: func(_ context.Context, _ *logclient.APIClient, _ fwresource.ModifyPlanRequest, _ *fwresource.ModifyPlanResponse) {
			modifyCalled = true
		},
		ReadFallback: func(_ context.Context, _ *logclient.APIClient, state *testRuntimeModel, primaryErr error) (bool, bool, error) {
			if !logclient.IsMethodNotAllowedError(primaryErr) {
				return false, false, nil
			}
			state.Computed = types.StringValue("from-fallback")
			return true, true, nil
		},
		WrapError: func(method, route string, err error) error {
			return errors.Join(err, errors.New("wrapped:"+method+":"+route))
		},
	}

	listFn := func(_ context.Context, _ *logclient.APIClient, _ string) ([]testRuntimeDTO, error) {
		return []testRuntimeDTO{{ID: itemID, Name: "my-widget"}}, nil
	}

	res := newTestCRUDResource(c, srv.Client(), srv.URL, true, false, false, hooks, listFn)

	// Immutable Update returns unsupported-update error.
	state := stateOf(t, res, testRuntimeModel{
		ID:        types.StringValue(itemID),
		ProjectID: types.StringValue(projectID),
		Name:      types.StringValue("alpha"),
	})
	updResp := fwresource.UpdateResponse{State: state}
	res.Update(t.Context(), fwresource.UpdateRequest{Plan: tfsdk.Plan(state), State: state}, &updResp)
	if !updResp.Diagnostics.HasError() || !strings.Contains(updResp.Diagnostics[0].Summary(), "Update not supported") {
		t.Fatalf("immutable Update diags = %v, want Update not supported", updResp.Diagnostics)
	}

	// ValidatePlan blocks Create before any HTTP call.
	badPlan := stateOf(t, res, testRuntimeModel{Name: types.StringValue("bad")})
	createResp := fwresource.CreateResponse{State: tfsdk.State{Schema: badPlan.Schema}}
	res.Create(t.Context(), fwresource.CreateRequest{Plan: tfsdk.Plan(badPlan)}, &createResp)
	if !validateCalled || !createResp.Diagnostics.HasError() {
		t.Fatalf("expected ValidatePlan error, called=%v diags=%v", validateCalled, createResp.Diagnostics)
	}

	// ModifyPlan hook runs.
	res.ModifyPlan(t.Context(), fwresource.ModifyPlanRequest{}, &fwresource.ModifyPlanResponse{})
	if !modifyCalled {
		t.Fatal("expected ModifyPlan hook to be called")
	}

	// ReadFallback handles 405 cleanly.
	readResp := fwresource.ReadResponse{State: state}
	res.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("ReadFallback error: %v", readResp.Diagnostics)
	}
	var got testRuntimeModel
	_ = readResp.State.Get(t.Context(), &got)
	if got.Computed.ValueString() != "from-fallback" {
		t.Fatalf("ReadFallback computed = %q, want from-fallback", got.Computed.ValueString())
	}

	// Deleted project returning 403 removes resource from state.
	projectGone.Store(true)
	readGoneResp := fwresource.ReadResponse{State: state}
	res.Read(t.Context(), fwresource.ReadRequest{State: state}, &readGoneResp)
	if readGoneResp.Diagnostics.HasError() || !readGoneResp.State.Raw.IsNull() {
		t.Fatalf("expected clean state removal on deleted project 403, diags=%v raw=%v", readGoneResp.Diagnostics, readGoneResp.State.Raw)
	}
	projectGone.Store(false)

	// Delete 404 succeeds silently.
	delResp := fwresource.DeleteResponse{State: state}
	res.Delete(t.Context(), fwresource.DeleteRequest{State: state}, &delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("Delete 404 diags = %v, want success", delResp.Diagnostics)
	}

	// Import by <project-name>/<item-name> via importProjectItem.
	emptyState := stateOf(t, res, testRuntimeModel{})
	impResp := fwresource.ImportStateResponse{State: emptyState}
	res.ImportState(t.Context(), fwresource.ImportStateRequest{ID: "demo/my-widget"}, &impResp)
	if impResp.Diagnostics.HasError() {
		t.Fatalf("ImportState(list) error: %v", impResp.Diagnostics)
	}
	var impModel testRuntimeModel
	_ = impResp.State.Get(t.Context(), &impModel)
	if impModel.ProjectID.ValueString() != projectID || impModel.ID.ValueString() != itemID {
		t.Fatalf("imported = %+v, want project=%s id=%s", impModel, projectID, itemID)
	}

	// Import fallback without List splits <project_id>/<id>.
	noListRes := newTestCRUDResource(c, srv.Client(), srv.URL, true, false, false, CRUDHooks[testRuntimeModel]{}, nil)
	impNoList := fwresource.ImportStateResponse{State: emptyState}
	noListRes.ImportState(t.Context(), fwresource.ImportStateRequest{ID: projectID + "/" + itemID}, &impNoList)
	if impNoList.Diagnostics.HasError() {
		t.Fatalf("ImportState(split) error: %v", impNoList.Diagnostics)
	}

	// Org-scoped Import sets id directly.
	orgRes := newTestCRUDResource(c, srv.Client(), srv.URL, false, false, false, CRUDHooks[testRuntimeModel]{}, nil)
	impOrg := fwresource.ImportStateResponse{State: emptyState}
	orgRes.ImportState(t.Context(), fwresource.ImportStateRequest{ID: itemID}, &impOrg)
	if impOrg.Diagnostics.HasError() {
		t.Fatalf("ImportState(org) error: %v", impOrg.Diagnostics)
	}
}
