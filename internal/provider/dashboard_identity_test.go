// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	dashboardIdentityProjectID     = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d100"
	dashboardIdentityOldID         = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d101"
	dashboardIdentityReplacementID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d102"
)

func newDashboardResource(t *testing.T, handler http.HandlerFunc) *DashboardResource {
	t.Helper()
	server := openapitest.NewServer(t, handler)
	client, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return &DashboardResource{configured{client}}
}

func dashboardIdentityState(t *testing.T, r *DashboardResource, id types.String) tfsdk.State {
	t.Helper()
	var schema resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &schema)
	state := tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(schema.Schema.Type().TerraformType(t.Context()), nil)}
	m := DashboardModel{
		ID:         id,
		ProjectID:  types.StringValue(dashboardIdentityProjectID),
		Name:       types.StringValue("Original"),
		Slug:       types.StringValue("target"),
		Definition: types.StringValue(`{"kind":"Dashboard","metadata":{},"spec":{}}`),
	}
	if diags := state.Set(t.Context(), &m); diags.HasError() {
		t.Fatal(diags)
	}
	return state
}

func runDashboardLifecycleOperation(t *testing.T, r *DashboardResource, state tfsdk.State, operation string) (tfsdk.State, diag.Diagnostics) {
	t.Helper()
	switch operation {
	case "read":
		response := resource.ReadResponse{State: state}
		r.Read(t.Context(), resource.ReadRequest{State: state}, &response)
		return response.State, response.Diagnostics
	case "update":
		var m DashboardModel
		if diags := state.Get(t.Context(), &m); diags.HasError() {
			t.Fatal(diags)
		}
		m.Name = types.StringValue("Updated")
		plan := tfsdk.Plan(state)
		if diags := plan.Set(t.Context(), &m); diags.HasError() {
			t.Fatal(diags)
		}
		response := resource.UpdateResponse{State: state}
		r.Update(t.Context(), resource.UpdateRequest{Plan: plan, State: state}, &response)
		return response.State, response.Diagnostics
	case "delete":
		response := resource.DeleteResponse{State: state}
		r.Delete(t.Context(), resource.DeleteRequest{State: state}, &response)
		return response.State, response.Diagnostics
	default:
		t.Fatalf("unknown operation %q", operation)
		return state, nil
	}
}

// Crossplane observes before create with an absent ID. Terraform CLI cannot
// produce every such state, so keep these caller-specific resource checks.
func TestDashboardLifecycleWithMissingID(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"read", "update", "delete"} {
		for _, missing := range []struct {
			name string
			id   types.String
		}{
			{"null", types.StringNull()},
			{"empty", types.StringValue("")},
			{"unknown", types.StringUnknown()},
		} {
			t.Run(operation+"/"+missing.name, func(t *testing.T) {
				t.Parallel()
				var requests atomic.Int32
				r := newDashboardResource(t, func(w http.ResponseWriter, req *http.Request) {
					requests.Add(1)
					w.WriteHeader(http.StatusNotFound)
				})
				state := dashboardIdentityState(t, r, missing.id)
				got, diags := runDashboardLifecycleOperation(t, r, state, operation)
				if requests.Load() != 0 {
					t.Fatalf("missing ID operation made %d API calls", requests.Load())
				}
				if operation == "read" {
					if diags.HasError() || !got.Raw.IsNull() {
						t.Fatalf("observe-before-create read returned state=%v, diagnostics=%v", got.Raw, diags)
					}
					return
				}
				if !diags.HasError() {
					t.Fatal("missing dashboard ID must require an explicit import")
				}
				found := false
				for _, diagnostic := range diags {
					found = found || strings.Contains(diagnostic.Detail(), "Import the resource, or remove it from state")
				}
				if !found {
					t.Fatalf("missing ID diagnostic lacks import recovery instructions: %v", diags)
				}
				if !got.Raw.Equal(state.Raw) {
					t.Fatal("missing ID operation must preserve state")
				}
			})
		}
	}
}

func TestDashboardLifecycleDoesNotAdoptReusedSlug(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"read", "update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			r := newDashboardResource(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/api/v1/projects/"+dashboardIdentityProjectID+"/":
					_ = json.NewEncoder(w).Encode(testProjectListRead(dashboardIdentityProjectID, "my-project"))
				case req.URL.Path == "/api/v1/projects/"+dashboardIdentityProjectID+"/dashboards/"+dashboardIdentityOldID+"/":
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				case req.Method == http.MethodGet && req.URL.Path == "/api/v1/projects/"+dashboardIdentityProjectID+"/dashboards/":
					_ = json.NewEncoder(w).Encode([]map[string]any{{
						"id":                  dashboardIdentityReplacementID,
						"project_id":          dashboardIdentityProjectID,
						"created_at":          "2026-01-01T00:00:00Z",
						"updated_at":          "2026-01-01T00:00:00Z",
						"created_by_name":     nil,
						"updated_by_name":     nil,
						"dashboard_name":      "Replacement",
						"dashboard_slug":      "target",
						"version":             1,
						"managed_by":          nil,
						"managed_by_name":     nil,
						"managed_allow_edits": false,
					}})
				default:
					t.Errorf("operation adopted another dashboard: %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			state := dashboardIdentityState(t, r, types.StringValue(dashboardIdentityOldID))
			got, diags := runDashboardLifecycleOperation(t, r, state, operation)
			if operation == "update" {
				if !diags.HasError() {
					t.Fatal("updating a deleted dashboard must fail")
				}
				return
			}
			if diags.HasError() {
				t.Fatal(diags)
			}
			if operation == "read" && !got.Raw.IsNull() {
				t.Fatal("read must remove the deleted dashboard from state")
			}
		})
	}
}
