// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	gatewaySettingsURL = "/api/v1/gateway/settings/"
	organizationURL    = "/api/v1/organization/"
)

type gatewaySettingsAPI struct {
	sync.Mutex
	enabled           bool
	requests          map[string]int
	authHeaders       []string
	routesMissing     bool
	legacyReadOnlyOrg bool
	forbidden         bool
}

func newGatewaySettingsAPI(t *testing.T) (*httptest.Server, *gatewaySettingsAPI) {
	t.Helper()
	api := &gatewaySettingsAPI{
		requests: map[string]int{},
	}
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		case r.Method == http.MethodGet && r.URL.Path == gatewaySettingsURL:
			if api.routesMissing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				return
			}
			if api.legacyReadOnlyOrg {
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"detail":"Method Not Allowed"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]bool{"enabled": api.enabled})
		case r.Method == http.MethodGet && r.URL.Path == organizationURL:
			if api.routesMissing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(testOrganizationRead(testOrgID, "acme", api.enabled))
		case r.Method == http.MethodPatch && r.URL.Path == gatewaySettingsURL:
			if api.routesMissing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				return
			}
			if api.forbidden {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"detail":"AI Gateway requires a Growth or Enterprise plan"}`))
				return
			}
			var body struct {
				Enabled *bool `json:"enabled"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enabled == nil {
				t.Errorf("%s invalid body: %v", route, err)
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"detail":[{"loc":["body","enabled"],"msg":"Field required","type":"missing"}]}`))
				return
			}
			api.enabled = *body.Enabled
			_ = json.NewEncoder(w).Encode(map[string]bool{"enabled": api.enabled})
		default:
			t.Errorf("unexpected API request: %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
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
	if got := api.requests["GET "+gatewaySettingsURL]; got == 0 {
		t.Error("expected GET /api/v1/gateway/settings/ requests, got 0")
	}
	if got := api.requests["GET "+organizationURL]; got != 0 {
		t.Errorf("GET /api/v1/organization/ requests = %d, want 0 on modern Logfire", got)
	}
}

func TestLifecycleGatewaySettingsLegacy405Fallback(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	api.legacyReadOnlyOrg = true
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
			Config:            config(true),
			ResourceName:      resourceName,
			ImportState:       true,
			ImportStateId:     "organization",
			ImportStateVerify: true,
		},
	)
	api.Lock()
	defer api.Unlock()
	if api.enabled {
		t.Fatal("destroy left AI Gateway enabled; want disabled")
	}
	if got := api.requests["GET "+gatewaySettingsURL]; got == 0 {
		t.Error("expected primary GET /api/v1/gateway/settings/ probes before fallback")
	}
	if got := api.requests["GET "+organizationURL]; got == 0 {
		t.Error("expected fallback GET /api/v1/organization/ requests after 405")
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

func TestLifecycleGatewaySettingsAdoptsAlreadyEnabled(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	api.enabled = true
	const resourceName = "logfire_gateway_settings.test"
	runUnitTest(t,
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "gateway_settings", "enabled = true"),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceName, "id", "organization"),
				resource.TestCheckResourceAttr(resourceName, "enabled", "true"),
			),
		},
		resource.TestStep{
			Config:           lifecycleConfig(server.URL, "gateway_settings", "enabled = true"),
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionNoop),
		},
	)
	api.Lock()
	defer api.Unlock()
	if api.enabled {
		t.Fatal("destroy left AI Gateway enabled; want disabled")
	}
}

func TestLifecycleGatewaySettingsForbiddenError(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	api.forbidden = true
	runUnitTest(t, resource.TestStep{
		Config:      lifecycleConfig(server.URL, "gateway_settings", "enabled = true"),
		ExpectError: regexp.MustCompile(`AI\s+Gateway\s+requires\s+a\s+Growth\s+or\s+Enterprise\s+plan`),
	})
}

func TestGatewaySettingsApplyRejectsNullEnabled(t *testing.T) {
	t.Parallel()
	server, api := newGatewaySettingsAPI(t)
	api.enabled = true
	c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	res := &GatewaySettingsResource{configured: configured{client: c}}
	ctx := context.Background()
	var schemaResp fwresource.SchemaResponse
	res.Schema(ctx, fwresource.SchemaRequest{}, &schemaResp)

	rawPlan := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"id":      tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		"enabled": tftypes.NewValue(tftypes.Bool, nil),
	})
	plan := tfsdk.Plan{Raw: rawPlan, Schema: schemaResp.Schema}
	state := tfsdk.State{Schema: schemaResp.Schema}
	var diags diag.Diagnostics
	res.apply(ctx, plan, &state, &diags, "Create")
	if !diags.HasError() {
		t.Fatal("expected error for null enabled, got none")
	}
	api.Lock()
	defer api.Unlock()
	if !api.enabled {
		t.Fatal("null enabled mutated live Gateway state")
	}
	if got := api.requests["PATCH "+gatewaySettingsURL]; got != 0 {
		t.Fatalf("PATCH requests = %d, want 0", got)
	}
}

func TestGatewaySettingsPreservesDomain404(t *testing.T) {
	t.Parallel()
	for _, detail := range []string{"Organization not found", "Gateway feature not available"} {
		t.Run(detail, func(t *testing.T) {
			t.Parallel()
			server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"detail": detail})
			}))
			c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			r := &GatewaySettingsResource{configured: configured{client: c}}
			state := stateOf(t, r, GatewaySettingsResourceModel{
				ID:      types.StringValue("organization"),
				Enabled: types.BoolValue(true),
			})

			readResp := fwresource.ReadResponse{State: state}
			r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
			if !readResp.Diagnostics.HasError() || !strings.Contains(readResp.Diagnostics[0].Detail(), detail) || strings.Contains(readResp.Diagnostics[0].Detail(), "does not expose") {
				t.Fatalf("Read diags = %v, want domain 404 %q without EndpointUnavailableError", readResp.Diagnostics, detail)
			}

			updResp := fwresource.UpdateResponse{State: state}
			r.Update(t.Context(), fwresource.UpdateRequest{Plan: tfsdk.Plan(state), State: state}, &updResp)
			if !updResp.Diagnostics.HasError() || !strings.Contains(updResp.Diagnostics[0].Detail(), detail) || strings.Contains(updResp.Diagnostics[0].Detail(), "does not expose") {
				t.Fatalf("Update diags = %v, want domain 404 %q without EndpointUnavailableError", updResp.Diagnostics, detail)
			}

			delResp := fwresource.DeleteResponse{State: state}
			r.Delete(t.Context(), fwresource.DeleteRequest{State: state}, &delResp)
			if !delResp.Diagnostics.HasError() || !strings.Contains(delResp.Diagnostics[0].Detail(), detail) || strings.Contains(delResp.Diagnostics[0].Detail(), "does not expose") {
				t.Fatalf("Delete diags = %v, want domain 404 %q without EndpointUnavailableError", delResp.Diagnostics, detail)
			}
		})
	}
}

func TestGatewaySettingsUnavailableOnOlderLogfireReadAndDelete(t *testing.T) {
	t.Parallel()
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Logfire-Version", "v2026-11-26.04")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
	}))

	c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	r := &GatewaySettingsResource{configured: configured{client: c}}
	state := stateOf(t, r, GatewaySettingsResourceModel{
		ID:      types.StringValue("organization"),
		Enabled: types.BoolValue(true),
	})

	readResp := fwresource.ReadResponse{State: state}
	r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
	if !readResp.Diagnostics.HasError() ||
		!strings.Contains(readResp.Diagnostics[0].Detail(), "v2026-11-27.01") ||
		!strings.Contains(readResp.Diagnostics[0].Detail(), "reports version v2026-11-26.04") {
		t.Fatalf("Read diags = %v, want minimum release v2026-11-27.01 and reported version v2026-11-26.04", readResp.Diagnostics)
	}

	delResp := fwresource.DeleteResponse{State: state}
	r.Delete(t.Context(), fwresource.DeleteRequest{State: state}, &delResp)
	if !delResp.Diagnostics.HasError() ||
		!strings.Contains(delResp.Diagnostics[0].Detail(), "v2026-11-27.01") ||
		!strings.Contains(delResp.Diagnostics[0].Detail(), "reports version v2026-11-26.04") {
		t.Fatalf("Delete diags = %v, want minimum release v2026-11-27.01 and reported version v2026-11-26.04", delResp.Diagnostics)
	}
}

func TestGatewaySettingsUnknownOrganizationTokenExchange(t *testing.T) {
	t.Parallel()
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/oauth/token" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_target","error_description":"unknown organization: 'missing'"}`))
			return
		}
		t.Errorf("unexpected request after failed token exchange: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))

	base, err := logclient.NewAPIClient(server.URL, "admin-key", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	r := &GatewaySettingsResource{configured: configured{client: base.ForOrganization("missing")}}
	state := stateOf(t, r, GatewaySettingsResourceModel{
		ID:      types.StringValue("organization"),
		Enabled: types.BoolValue(true),
	})

	readResp := fwresource.ReadResponse{State: state}
	r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
	if !readResp.Diagnostics.HasError() || !strings.Contains(readResp.Diagnostics[0].Detail(), "does not exist on this instance") {
		t.Fatalf("Read diags = %v, want missing organization token exchange error", readResp.Diagnostics)
	}

	updResp := fwresource.UpdateResponse{State: state}
	r.Update(t.Context(), fwresource.UpdateRequest{Plan: tfsdk.Plan(state), State: state}, &updResp)
	if !updResp.Diagnostics.HasError() || !strings.Contains(updResp.Diagnostics[0].Detail(), "does not exist on this instance") {
		t.Fatalf("Update diags = %v, want missing organization token exchange error", updResp.Diagnostics)
	}
}
