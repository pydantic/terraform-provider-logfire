// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

type tokenMockAPI struct {
	sync.Mutex
	kind           string
	projectID      string
	tokenID        string
	legacyItem405  bool
	failList       bool
	projectDeleted bool
	tokens         map[string]map[string]any
	requests       map[string]int
}

func newTokenMockAPI(t *testing.T, kind string) (*httptest.Server, *tokenMockAPI) {
	t.Helper()
	const projectID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d101"
	const tokenID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d202"
	api := &tokenMockAPI{
		kind:      kind,
		projectID: projectID,
		tokenID:   tokenID,
		tokens:    map[string]map[string]any{},
		requests:  map[string]int{},
	}
	collectionPath := fmt.Sprintf("/api/v1/projects/%s/%s-tokens/", projectID, kind)
	itemPath := collectionPath + tokenID + "/"
	projectPath := fmt.Sprintf("/api/v1/projects/%s/", projectID)

	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		route := r.Method + " " + r.URL.Path
		api.requests[route]++

		switch {
		case r.Method == http.MethodGet && r.URL.Path == projectPath:
			if api.projectDeleted {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Project not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(testProjectListRead(projectID, "demo"))

		case r.Method == http.MethodPost && r.URL.Path == collectionPath:
			var body struct {
				ExpiresAt *string `json:"expires_at"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("%s invalid JSON: %v", route, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			item := map[string]any{
				"id":              tokenID,
				"project_id":      projectID,
				"project_name":    "demo",
				"token_prefix":    "pylf_v1_test",
				"description":     "Created by Public API",
				"created_at":      "2026-12-09T00:00:00Z",
				"expires_at":      body.ExpiresAt,
				"created_by_name": "Test User",
				"active":          true,
			}
			if kind == "write" {
				item["frontend_application_id"] = nil
				item["frontend_application_name"] = nil
				item["frontend_application_deleted"] = false
			}
			api.tokens[tokenID] = item
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          tokenID,
				"project_id":  projectID,
				"description": "Created by Public API",
				"created_at":  "2026-12-09T00:00:00Z",
				"expires_at":  body.ExpiresAt,
				"token":       "pylf_v1_test_secret_value",
			})

		case r.Method == http.MethodGet && r.URL.Path == itemPath:
			if api.projectDeleted {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"detail":"Forbidden"}`))
				return
			}
			if api.legacyItem405 {
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"detail":"Method Not Allowed"}`))
				return
			}
			item, ok := api.tokens[tokenID]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Token not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(item)

		case r.Method == http.MethodGet && r.URL.Path == collectionPath:
			if api.failList {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"detail":"Internal Server Error"}`))
				return
			}
			items := make([]map[string]any, 0, len(api.tokens))
			for _, item := range api.tokens {
				items = append(items, item)
			}
			_ = json.NewEncoder(w).Encode(items)

		case r.Method == http.MethodDelete && r.URL.Path == itemPath:
			if _, ok := api.tokens[tokenID]; !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Token not found"}`))
				return
			}
			delete(api.tokens, tokenID)
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Errorf("unexpected request: %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return server, api
}

func TestLifecycleProjectTokensDirectItemGet(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"read", "write"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			server, api := newTokenMockAPI(t, kind)
			cfg := lifecycleConfig(server.URL, kind+"_token", fmt.Sprintf("project_id = %q", api.projectID))
			addr := fmt.Sprintf("logfire_%s_token.test", kind)
			collectionPath := fmt.Sprintf("/api/v1/projects/%s/%s-tokens/", api.projectID, kind)
			itemPath := collectionPath + api.tokenID + "/"

			runUnitTest(t,
				resource.TestStep{
					Config: cfg,
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(addr, "id", api.tokenID),
						resource.TestCheckResourceAttr(addr, "token", "pylf_v1_test_secret_value"),
					),
				},
				resource.TestStep{
					Config:           cfg,
					ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionNoop),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(addr, "token_prefix", "pylf_v1_test"),
						resource.TestCheckResourceAttr(addr, "project_name", "demo"),
						resource.TestCheckResourceAttr(addr, "created_by_name", "Test User"),
						resource.TestCheckResourceAttr(addr, "token", "pylf_v1_test_secret_value"),
					),
				},
				resource.TestStep{
					// Out-of-band token deletion returns 404 from item GET and triggers recreate.
					PreConfig: func() {
						api.Lock()
						defer api.Unlock()
						delete(api.tokens, api.tokenID)
					},
					Config:           cfg,
					ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
					Check:            resource.TestCheckResourceAttr(addr, "id", api.tokenID),
				},
			)

			api.Lock()
			defer api.Unlock()
			if got := api.requests["GET "+itemPath]; got == 0 {
				t.Errorf("expected direct item GET requests to %s, got 0", itemPath)
			}
			if got := api.requests["GET "+collectionPath]; got != 0 {
				t.Errorf("unexpected list GET requests to %s: got %d, want 0", collectionPath, got)
			}
		})
	}
}

func TestProjectTokenLegacy405FallbackLatches(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind    string
		build   func() fwresource.Resource
		latched func(*logclient.APIClient) bool
	}{
		{"read", NewReadTokenResource, (*logclient.APIClient).LegacyReadTokenGet},
		{"write", NewWriteTokenResource, (*logclient.APIClient).LegacyWriteTokenGet},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			server, api := newTokenMockAPI(t, tc.kind)
			api.legacyItem405 = true
			api.failList = true
			item := map[string]any{
				"id":              api.tokenID,
				"project_id":      api.projectID,
				"project_name":    "demo",
				"token_prefix":    "pylf_v1_test",
				"description":     "Created by Public API",
				"created_at":      "2026-12-09T00:00:00Z",
				"expires_at":      nil,
				"created_by_name": "Test User",
				"active":          true,
			}
			if tc.kind == "write" {
				item["frontend_application_id"] = nil
				item["frontend_application_name"] = nil
				item["frontend_application_deleted"] = false
			}
			api.tokens[api.tokenID] = item

			c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			r := tc.build()
			rc, ok := r.(fwresource.ResourceWithConfigure)
			if !ok {
				t.Fatalf("unexpected resource type %T", r)
			}
			rc.Configure(t.Context(), fwresource.ConfigureRequest{ProviderData: c}, &fwresource.ConfigureResponse{})

			state := stateOf(t, r, ReadTokenResourceModel{
				ID:        types.StringValue(api.tokenID),
				ProjectID: types.StringValue(api.projectID),
				Token:     types.StringValue("pylf_v1_test_secret_value"),
			})

			// Failed list fallback must NOT latch legacy mode.
			failResp := fwresource.ReadResponse{State: state}
			r.Read(t.Context(), fwresource.ReadRequest{State: state}, &failResp)
			if !failResp.Diagnostics.HasError() || !strings.Contains(failResp.Diagnostics[0].Summary(), "Read "+tc.kind+" token failed") {
				t.Fatalf("unexpected diagnostics on failed list fallback: %v", failResp.Diagnostics)
			}
			if tc.latched(c) {
				t.Fatal("legacy latch was set even though list fallback failed")
			}

			// Successful list fallback after 405 populates state and latches legacy mode.
			api.Lock()
			api.failList = false
			api.Unlock()

			okResp := fwresource.ReadResponse{State: state}
			r.Read(t.Context(), fwresource.ReadRequest{State: state}, &okResp)
			if okResp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics on 405 fallback: %v", okResp.Diagnostics)
			}
			if !tc.latched(c) || !tc.latched(c.ForOrganization("acme")) {
				t.Fatal("expected legacy latch to be set and shared with ForOrganization clients")
			}

			// Second read must skip item GET completely and go straight to list.
			secondResp := fwresource.ReadResponse{State: okResp.State}
			r.Read(t.Context(), fwresource.ReadRequest{State: okResp.State}, &secondResp)
			if secondResp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics on latched list read: %v", secondResp.Diagnostics)
			}

			collectionPath := fmt.Sprintf("/api/v1/projects/%s/%s-tokens/", api.projectID, tc.kind)
			itemPath := collectionPath + api.tokenID + "/"
			api.Lock()
			defer api.Unlock()
			if got := api.requests["GET "+itemPath]; got != 2 {
				t.Fatalf("item GET calls = %d, want 2 (1 failed fallback + 1 latched fallback)", got)
			}
			if got := api.requests["GET "+collectionPath]; got != 3 {
				t.Fatalf("list GET calls = %d, want 3", got)
			}
		})
	}
}

func TestProjectTokenReadRemovesStateWhenProjectDeletedReturns403(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind  string
		build func() fwresource.Resource
	}{
		{"read", NewReadTokenResource},
		{"write", NewWriteTokenResource},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			server, api := newTokenMockAPI(t, tc.kind)
			api.projectDeleted = true

			c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			r := tc.build()
			rc, ok := r.(fwresource.ResourceWithConfigure)
			if !ok {
				t.Fatalf("unexpected resource type %T", r)
			}
			rc.Configure(t.Context(), fwresource.ConfigureRequest{ProviderData: c}, &fwresource.ConfigureResponse{})
			state := stateOf(t, r, ReadTokenResourceModel{
				ID:        types.StringValue(api.tokenID),
				ProjectID: types.StringValue(api.projectID),
				Token:     types.StringValue("pylf_v1_test_secret_value"),
			})

			readResp := fwresource.ReadResponse{State: state}
			r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
			if readResp.Diagnostics.HasError() {
				t.Fatalf("expected clean state removal on deleted project 403, got %v", readResp.Diagnostics)
			}
			if !readResp.State.Raw.IsNull() {
				t.Fatalf("expected resource removed from state when project is deleted, got %v", readResp.State.Raw)
			}
		})
	}
}
