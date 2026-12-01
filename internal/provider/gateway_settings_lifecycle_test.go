// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const (
	gatewaySettingsURL = "/api/v1/gateway/settings/"
	organizationURL    = "/api/v1/organization/"
)

type gatewaySettingsAPI struct {
	sync.Mutex
	enabled       bool
	requests      map[string]int
	authHeaders   []string
	routesMissing bool
}

func newGatewaySettingsAPI(t *testing.T) (*httptest.Server, *gatewaySettingsAPI) {
	t.Helper()
	api := &gatewaySettingsAPI{
		requests: map[string]int{},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if serveOrgToken(w, r) {
			return
		}
		route := r.Method + " " + r.URL.Path
		api.requests[route]++
		api.authHeaders = append(api.authHeaders, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == organizationURL:
			if api.routesMissing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                "org-1",
				"organization_name": "acme",
				"gateway_enabled":   api.enabled,
			})
		case r.Method == http.MethodPatch && r.URL.Path == gatewaySettingsURL:
			if api.routesMissing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				return
			}
			var body struct {
				Enabled *bool `json:"enabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enabled == nil {
				t.Errorf("%s invalid body: %v", route, err)
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"detail":"enabled is required"}`))
				return
			}
			api.enabled = *body.Enabled
			_ = json.NewEncoder(w).Encode(map[string]bool{"enabled": api.enabled})
		default:
			t.Errorf("unexpected API request: %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server, api
}

func TestLifecycleGatewaySettings(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	config := func(enabled bool) string {
		return lifecycleConfig(server.URL, "gateway_settings", fmt.Sprintf("enabled = %t", enabled))
	}
	const resourceName = "logfire_gateway_settings.test"
	runUnitTest(t,
		resource.TestStep{
			Config: config(true),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceName, "id", "organization"),
				resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
			),
		},
		resource.TestStep{
			Config:           config(true),
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionNoop),
		},
		resource.TestStep{
			// Drift changed outside Terraform is detected and reconciled.
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.enabled = false
			},
			Config:           config(true),
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
		},
		resource.TestStep{
			Config:           config(false),
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(resourceName, "enabled", "false"),
		},
		resource.TestStep{
			Config:            config(false),
			ResourceName:      resourceName,
			ImportState:       true,
			ImportStateId:     "organization",
			ImportStateVerify: true,
		},
		resource.TestStep{
			Config: config(true),
			Check:  resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
		},
	)
	api.Lock()
	defer api.Unlock()
	if api.enabled {
		t.Fatal("destroy left AI Gateway enabled; want disabled")
	}
	if got := api.requests["PATCH "+gatewaySettingsURL]; got != 5 {
		t.Errorf("PATCH requests = %d, want 5 (create, drift fix, disable, re-enable, destroy)", got)
	}
}

func TestLifecycleGatewaySettingsThroughOrganizationExchange(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	config := fmt.Sprintf(
		"provider \"logfire\" {\nbase_url = %q\napi_key = \"admin-key\"\norganization = \"acme\"\n}\n"+
			"resource \"logfire_gateway_settings\" \"test\" {\nenabled = true\n}\n",
		server.URL,
	)
	const resourceName = "logfire_gateway_settings.test"
	runUnitTest(t,
		resource.TestStep{
			Config: config,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceName, "id", "organization"),
				resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
			),
		},
	)
	api.Lock()
	defer api.Unlock()
	if api.enabled {
		t.Fatal("destroy left AI Gateway enabled; want disabled")
	}
	if len(api.authHeaders) == 0 {
		t.Fatal("expected API requests")
	}
	for _, header := range api.authHeaders {
		if header != "Bearer test-org-token" {
			t.Fatalf("Authorization = %q, want exchanged org token", header)
		}
	}
}

func TestLifecycleGatewaySettingsOnOlderLogfire(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	api.routesMissing = true
	runUnitTest(t, resource.TestStep{
		Config:      lifecycleConfig(server.URL, "gateway_settings", "enabled = true"),
		ExpectError: regexp.MustCompile(`requires\s+Logfire\s+v2026-11-27\.01\s+or\s+newer`),
	})
}

func TestGatewaySettingsImportRejectsOtherIDs(t *testing.T) {
	t.Parallel()
	server, _ := newGatewaySettingsAPI(t)
	runUnitTest(t, resource.TestStep{
		Config:        lifecycleConfig(server.URL, "gateway_settings", "enabled = true"),
		ResourceName:  "logfire_gateway_settings.test",
		ImportState:   true,
		ImportStateId: "org-123",
		ExpectError:   regexp.MustCompile("Invalid import ID"),
	})
}
