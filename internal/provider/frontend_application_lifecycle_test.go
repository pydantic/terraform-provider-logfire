// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	frontendAppProjectID    = "018f45c0-3cab-7b2f-a8f7-8a0b55a7fa00"
	frontendAppID1          = "018f45c0-3cab-7b2f-a8f7-8a0b55a7fa01"
	frontendAppID2          = "018f45c0-3cab-7b2f-a8f7-8a0b55a7fa02"
	frontendTokenID1        = "018f45c0-3cab-7b2f-a8f7-8a0b55a7fb01"
	frontendApplicationsURL = "/api/v1/projects/" + frontendAppProjectID + "/frontend-applications/"
)

type frontendApplicationAPI struct {
	sync.Mutex
	application *logclient.FrontendApplication
	creates     int
}

func newFrontendApplicationAPI(t *testing.T) (*httptest.Server, *frontendApplicationAPI) {
	t.Helper()
	api := &frontendApplicationAPI{}
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if serveOrgToken(w, r) {
			return
		}
		route := r.Method + " " + strings.TrimPrefix(r.URL.Path, frontendApplicationsURL)
		switch {
		case route == "POST ":
			var in logclient.FrontendApplicationCreate
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Errorf("create body: %v", err)
			}
			api.creates++
			id := fmt.Sprintf("018f45c0-3cab-7b2f-a8f7-8a0b55a7fa%02d", api.creates)
			api.application = &logclient.FrontendApplication{
				Id:               id,
				ProjectId:        frontendAppProjectID,
				Name:             in.Name,
				ServiceNamespace: nullable.NewNullNullable[string](),
				Environment:      nullable.NewNullNullable[string](),
				CreatedAt:        "2026-11-18T00:00:00Z",
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(logclient.FrontendApplicationCreated{
				Id:               api.application.Id,
				ProjectId:        api.application.ProjectId,
				Name:             api.application.Name,
				ServiceNamespace: api.application.ServiceNamespace,
				Environment:      api.application.Environment,
				CreatedAt:        api.application.CreatedAt,
				TokenId:          frontendTokenID1,
				Token:            "secret",
			})
		case api.application == nil || !strings.HasPrefix(route[strings.Index(route, " ")+1:], api.application.Id+"/"):
			w.WriteHeader(http.StatusNotFound)
		case route == "GET "+api.application.Id+"/":
			_ = json.NewEncoder(w).Encode(api.application)
		case route == "GET "+api.application.Id+"/tokens/":
			_, _ = w.Write([]byte(`{"data":[{"id":"` + frontendTokenID1 + `","status":"active","token":"secret","description":null,"expires_at":null,"last_used_at":null,"created_at":"2026-11-18T00:00:00Z"}],"next_cursor":null}`))
		case route == "DELETE "+api.application.Id+"/":
			api.application = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected API request: %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return server, api
}

// The Logfire UI can rename an application, but the public API cannot, so a config change replaces it, unless it matches the name the application already has.
func TestLifecycleFrontendApplicationUIRename(t *testing.T) {
	t.Parallel()
	server, api := newFrontendApplicationAPI(t)
	config := func(name string) string {
		return lifecycleConfig(server.URL, "frontend_application", fmt.Sprintf("project_id = %q\nname = %q", frontendAppProjectID, name))
	}
	const resourceName = "logfire_frontend_application.test"
	runUnitTest(t,
		resource.TestStep{Config: config("browser"), Check: resource.TestCheckResourceAttr(resourceName, "id", frontendAppID1)},
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.application.Name = "renamed-in-ui"
			},
			Config: config("browser"), PlanOnly: true,
		},
		resource.TestStep{
			Config: config("browser"), ResourceName: resourceName, ImportState: true, ImportStateId: frontendAppProjectID + "/" + frontendAppID1,
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if got := states[0].Attributes["name"]; got != "renamed-in-ui" {
					return fmt.Errorf("imported name = %q, want the name from the API", got)
				}
				return nil
			},
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "frontend_application",
				fmt.Sprintf("project_id = %q\nname = \"renamed-in-ui\"\nservice_namespace = \"web\"", frontendAppProjectID)),
			ExpectError: regexp.MustCompile("Same-name replacement requires adoption"),
		},
		resource.TestStep{
			Config:           config("renamed-in-ui"),
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceName, "id", frontendAppID1),
				resource.TestCheckResourceAttr(resourceName, "name", "renamed-in-ui"),
			),
		},
		resource.TestStep{
			Config:           config("other"),
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionDestroyBeforeCreate),
			Check:            resource.TestCheckResourceAttr(resourceName, "id", frontendAppID2),
		},
	)
	api.Lock()
	defer api.Unlock()
	if api.application != nil {
		t.Fatal("destroy left the application in the API")
	}
}

// When a parent project is deleted out-of-band, Logfire returns 403 on project-scoped
// frontend application routes and 404 on GET /api/v1/projects/{id}/. Both
// logfire_frontend_application and logfire_frontend_application_token must treat the
// resource as absent on Read and already deleted on Delete, while still surfacing 403
// when the project still exists or access is genuinely denied.
func TestFrontendApplicationAndTokenParentProjectMissing(t *testing.T) {
	t.Parallel()

	newMock := func(t *testing.T, projectStatus int, allowAppGet bool) (*logclient.APIClient, *[]string, *sync.Mutex) {
		t.Helper()
		var mu sync.Mutex
		var seen []string
		server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen = append(seen, r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/"+frontendAppProjectID+"/" {
				w.WriteHeader(projectStatus)
				if projectStatus == http.StatusOK {
					_ = json.NewEncoder(w).Encode(testProjectListRead(frontendAppProjectID, "demo"))
				} else {
					_, _ = w.Write([]byte(`{"detail":"project lookup status"}`))
				}
				return
			}
			if allowAppGet && r.Method == http.MethodGet && r.URL.Path == frontendApplicationsURL+frontendAppID1+"/" {
				_, _ = w.Write([]byte(`{"id":"` + frontendAppID1 + `","project_id":"` + frontendAppProjectID + `","name":"browser","service_namespace":null,"environment":null,"created_at":"2026-11-18T00:00:00Z"}`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"You do not have permission to access this project"}`))
		}))
		c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
		if err != nil {
			t.Fatal(err)
		}
		return c, &seen, &mu
	}

	t.Run("missing project removes app and succeeds delete", func(t *testing.T) {
		t.Parallel()
		c, seen, mu := newMock(t, http.StatusNotFound, false)
		r := &FrontendApplicationResource{configured: configured{client: c}}
		state := stateOf(t, r, FrontendApplicationModel{
			ID:        types.StringValue(frontendAppID1),
			ProjectID: types.StringValue(frontendAppProjectID),
			Name:      types.StringValue("browser"),
		})

		readResp := fwresource.ReadResponse{State: state}
		r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
		if readResp.Diagnostics.HasError() || !readResp.State.Raw.IsNull() {
			t.Fatalf("Read with missing project: state=%v diags=%v; want removed with no error", readResp.State.Raw, readResp.Diagnostics)
		}

		delResp := fwresource.DeleteResponse{State: state}
		r.Delete(t.Context(), fwresource.DeleteRequest{State: state}, &delResp)
		if delResp.Diagnostics.HasError() {
			t.Fatalf("Delete with missing project returned error: %v", delResp.Diagnostics)
		}

		mu.Lock()
		got := strings.Join(*seen, ", ")
		mu.Unlock()
		want := fmt.Sprintf(
			"GET %s%s/, GET /api/v1/projects/%s/, DELETE %s%s/, GET /api/v1/projects/%s/",
			frontendApplicationsURL, frontendAppID1, frontendAppProjectID, frontendApplicationsURL, frontendAppID1, frontendAppProjectID,
		)
		if got != want {
			t.Fatalf("requests = [%s], want [%s]", got, want)
		}
	})

	t.Run("project deleted between app get and token list removes app", func(t *testing.T) {
		t.Parallel()
		c, seen, mu := newMock(t, http.StatusNotFound, true)
		r := &FrontendApplicationResource{configured: configured{client: c}}
		state := stateOf(t, r, FrontendApplicationModel{
			ID:        types.StringValue(frontendAppID1),
			ProjectID: types.StringValue(frontendAppProjectID),
			Name:      types.StringValue("browser"),
		})

		readResp := fwresource.ReadResponse{State: state}
		r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
		if readResp.Diagnostics.HasError() || !readResp.State.Raw.IsNull() {
			t.Fatalf("Read with project gone on token list: state=%v diags=%v; want removed with no error", readResp.State.Raw, readResp.Diagnostics)
		}

		mu.Lock()
		got := strings.Join(*seen, ", ")
		mu.Unlock()
		want := fmt.Sprintf(
			"GET %s%s/, GET %s%s/tokens/, GET /api/v1/projects/%s/",
			frontendApplicationsURL, frontendAppID1, frontendApplicationsURL, frontendAppID1, frontendAppProjectID,
		)
		if got != want {
			t.Fatalf("requests = [%s], want [%s]", got, want)
		}
	})

	t.Run("missing project removes token and succeeds delete", func(t *testing.T) {
		t.Parallel()
		c, seen, mu := newMock(t, http.StatusNotFound, false)
		r := &FrontendApplicationTokenResource{configured: configured{client: c}}
		state := stateOf(t, r, FrontendApplicationTokenModel{
			ID:              types.StringValue(frontendTokenID1),
			ProjectID:       types.StringValue(frontendAppProjectID),
			ApplicationID:   types.StringValue(frontendAppID1),
			RevokeOnDestroy: types.BoolValue(true),
		})

		readResp := fwresource.ReadResponse{State: state}
		r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
		if readResp.Diagnostics.HasError() || !readResp.State.Raw.IsNull() {
			t.Fatalf("Read with missing project: state=%v diags=%v; want removed with no error", readResp.State.Raw, readResp.Diagnostics)
		}

		delResp := fwresource.DeleteResponse{State: state}
		r.Delete(t.Context(), fwresource.DeleteRequest{State: state}, &delResp)
		if delResp.Diagnostics.HasError() {
			t.Fatalf("Delete with missing project returned error: %v", delResp.Diagnostics)
		}

		mu.Lock()
		got := strings.Join(*seen, ", ")
		mu.Unlock()
		want := fmt.Sprintf(
			"GET %s%s/tokens/, GET /api/v1/projects/%s/, POST %s%s/tokens/%s/revoke/, GET /api/v1/projects/%s/",
			frontendApplicationsURL, frontendAppID1, frontendAppProjectID, frontendApplicationsURL, frontendAppID1, frontendTokenID1, frontendAppProjectID,
		)
		if got != want {
			t.Fatalf("requests = [%s], want [%s]", got, want)
		}
	})

	for _, projectStatus := range []int{http.StatusOK, http.StatusForbidden} {
		t.Run(fmt.Sprintf("existing or forbidden project (%d) preserves error", projectStatus), func(t *testing.T) {
			t.Parallel()
			c, _, _ := newMock(t, projectStatus, false)

			appRes := &FrontendApplicationResource{configured: configured{client: c}}
			appState := stateOf(t, appRes, FrontendApplicationModel{
				ID:        types.StringValue(frontendAppID1),
				ProjectID: types.StringValue(frontendAppProjectID),
				Name:      types.StringValue("browser"),
			})
			appRead := fwresource.ReadResponse{State: appState}
			appRes.Read(t.Context(), fwresource.ReadRequest{State: appState}, &appRead)
			if !appRead.Diagnostics.HasError() || !appRead.State.Raw.Equal(appState.Raw) {
				t.Fatalf("app Read with project status %d: state=%v diags=%v; want error preserving state", projectStatus, appRead.State.Raw, appRead.Diagnostics)
			}
			appDel := fwresource.DeleteResponse{State: appState}
			appRes.Delete(t.Context(), fwresource.DeleteRequest{State: appState}, &appDel)
			if !appDel.Diagnostics.HasError() {
				t.Fatalf("app Delete with project status %d succeeded; want error", projectStatus)
			}

			tokRes := &FrontendApplicationTokenResource{configured: configured{client: c}}
			tokState := stateOf(t, tokRes, FrontendApplicationTokenModel{
				ID:              types.StringValue(frontendTokenID1),
				ProjectID:       types.StringValue(frontendAppProjectID),
				ApplicationID:   types.StringValue(frontendAppID1),
				RevokeOnDestroy: types.BoolValue(true),
			})
			tokRead := fwresource.ReadResponse{State: tokState}
			tokRes.Read(t.Context(), fwresource.ReadRequest{State: tokState}, &tokRead)
			if !tokRead.Diagnostics.HasError() || !tokRead.State.Raw.Equal(tokState.Raw) {
				t.Fatalf("token Read with project status %d: state=%v diags=%v; want error preserving state", projectStatus, tokRead.State.Raw, tokRead.Diagnostics)
			}
			tokDel := fwresource.DeleteResponse{State: tokState}
			tokRes.Delete(t.Context(), fwresource.DeleteRequest{State: tokState}, &tokDel)
			if !tokDel.Diagnostics.HasError() {
				t.Fatalf("token Delete with project status %d succeeded; want error", projectStatus)
			}
		})
	}
}
