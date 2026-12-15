// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	testTrustPolicyProjectA = "018f45c0-3cab-7b2f-a8f7-8a0b55a7aa01"
	testTrustPolicyProjectB = "018f45c0-3cab-7b2f-a8f7-8a0b55a7bb02"
)

type trustPolicyMockAPI struct {
	sync.Mutex
	policies       map[string]map[string]any
	nextSeq        int
	requests       map[string]int
	lastPatchBody  map[string]any
	routesMissing  bool
	backendVersion string
	failPatch      bool
	failCreate503  bool
	refuseCreates  int
	refusals       int
}

func normalizeMockTrustPolicyClaims(provider string, raw any) map[string]any {
	in, _ := raw.(map[string]any)
	out := make(map[string]any, len(in))
	for rawKey, rawVal := range in {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		valStr, _ := rawVal.(string)
		val := strings.TrimSpace(valStr)
		if isLowercasedProviderClaim(provider, key) {
			val = strings.ToLower(val)
		}
		out[key] = val
	}
	return out
}

func normalizeMockTrustPolicyIssuer(raw any) any {
	if s, ok := raw.(string); ok {
		return strings.TrimSpace(s)
	}
	return raw
}

func normalizeMockScopeClaims(raw any) map[string]any {
	sc, ok := raw.(map[string]any)
	if !ok || len(sc) == 0 {
		return map[string]any{}
	}
	gw, ok := sc[GatewayProxyScope].(map[string]any)
	if !ok {
		return map[string]any{}
	}
	// Mirror Logfire's _scope_claims() read shape, which always populates all 5 keys (null when unset).
	return map[string]any{
		GatewayProxyScope: map[string]any{
			"spending_limit_daily":   gw["spending_limit_daily"],
			"spending_limit_weekly":  gw["spending_limit_weekly"],
			"spending_limit_monthly": gw["spending_limit_monthly"],
			"spending_limit_total":   gw["spending_limit_total"],
			"cache_enabled":          gw["cache_enabled"],
		},
	}
}

func newTrustPolicyMockAPI(t *testing.T) (*httptest.Server, *trustPolicyMockAPI) {
	t.Helper()
	api := &trustPolicyMockAPI{
		policies: map[string]map[string]any{},
		requests: map[string]int{},
	}
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if api.backendVersion != "" {
			w.Header().Set("Logfire-Version", api.backendVersion)
		}
		route := r.Method + " " + r.URL.Path
		api.requests[route]++

		if api.routesMissing && strings.HasPrefix(r.URL.Path, trustPoliciesRoutePath) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
			return
		}

		if r.URL.Path == trustPoliciesRoutePath && r.Method == http.MethodPost {
			if api.refusals < api.refuseCreates {
				api.refusals++
				w.Header().Set("X-RateLimit-Resource", "public_api")
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"detail":"Rate limit exceeded"}`))
				return
			}
			if api.failCreate503 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"detail":"service unavailable"}`))
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode create body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			api.nextSeq++
			id := fmt.Sprintf("018f45c0-3cab-7b2f-a8f7-8a0b55a7e%03d", api.nextSeq)
			algs := body["allowed_algorithms"]
			if algs == nil {
				algs = []any{"RS256"}
			}
			ttl := body["token_ttl_seconds"]
			if ttl == nil {
				ttl = float64(3600)
			}
			scopeClaims := normalizeMockScopeClaims(body["scope_claims"])
			provStr, _ := body["provider"].(string)
			issuer := normalizeMockTrustPolicyIssuer(body["issuer"])
			if issuer == nil {
				if def, hasDef := defaultIssuerForProvider(provStr); hasDef {
					issuer = def
				}
			}
			claims := normalizeMockTrustPolicyClaims(provStr, body["claims"])
			projectID := body["project_id"]
			if pid, ok := projectID.(string); ok {
				projectID = strings.ToLower(pid)
			}
			item := map[string]any{
				"id":                 id,
				"name":               body["name"],
				"project_id":         projectID,
				"provider":           body["provider"],
				"issuer":             issuer,
				"claims":             claims,
				"allowed_algorithms": algs,
				"scopes":             body["scopes"],
				"token_ttl_seconds":  ttl,
				"scope_claims":       scopeClaims,
				"active":             true,
				"created_by":         nil,
				"created_at":         "2026-12-15T12:00:00Z",
				"updated_at":         "2026-12-15T12:00:00Z",
			}
			api.policies[id] = item
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(item)
			return
		}

		if strings.HasPrefix(r.URL.Path, trustPoliciesRoutePath) && strings.HasSuffix(r.URL.Path, "/") {
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, trustPoliciesRoutePath), "/")
			if id == "" || strings.Contains(id, "/") {
				t.Errorf("unexpected API request: %s", route)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			switch r.Method {
			case http.MethodGet:
				item, ok := api.policies[id]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"detail":"No trust policy with this ID is visible to this token. Check the ID and that the token can access its project."}`))
					return
				}
				_ = json.NewEncoder(w).Encode(item)
				return
			case http.MethodPatch:
				if api.failPatch {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"detail":"patch rejected"}`))
					return
				}
				item, ok := api.policies[id]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"detail":"No trust policy with this ID is visible to this token. Check the ID and that the token can access its project."}`))
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode patch body: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if len(body) == 0 {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"detail":"The request body changes no field of the trust policy."}`))
					return
				}
				api.lastPatchBody = maps.Clone(body)
				for _, field := range []string{"name", "provider", "issuer", "claims", "allowed_algorithms", "scopes", "token_ttl_seconds", "scope_claims", "active"} {
					if val, present := body[field]; present {
						item[field] = val
					}
				}
				provStr, _ := item["provider"].(string)
				item["issuer"] = normalizeMockTrustPolicyIssuer(item["issuer"])
				item["claims"] = normalizeMockTrustPolicyClaims(provStr, item["claims"])
				item["scope_claims"] = normalizeMockScopeClaims(item["scope_claims"])
				item["updated_at"] = "2026-12-15T12:05:00Z"
				_ = json.NewEncoder(w).Encode(item)
				return
			case http.MethodDelete:
				delete(api.policies, id)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		t.Errorf("unexpected API request: %s", route)
		w.WriteHeader(http.StatusNotFound)
	}))
	return server, api
}

func TestLifecycleTrustPolicy(t *testing.T) {
	t.Parallel()
	server, api := newTrustPolicyMockAPI(t)
	const addr = "logfire_trust_policy.test"
	var firstID string

	githubConfig := lifecycleConfig(server.URL, "trust_policy", fmt.Sprintf(`
name              = "github-ci"
project_id        = %q
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:write_otlp"]
`, testTrustPolicyProjectA))

	updatedWithGatewayConfig := lifecycleConfig(server.URL, "trust_policy", fmt.Sprintf(`
name              = "github-ci-gateway"
project_id        = %q
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
  ref                 = "refs/heads/main"
}
allowed_algorithms = ["RS256", "ES256"]
scopes             = ["project:write_otlp", "project:gateway_proxy"]
token_ttl_seconds  = 7200
active             = false
gateway = {
  spending_limit_daily   = 25
  spending_limit_monthly = 250
  cache_enabled          = true
}
`, testTrustPolicyProjectA))

	updatedGatewayMonthlyConfig := lifecycleConfig(server.URL, "trust_policy", fmt.Sprintf(`
name              = "github-ci-gateway"
project_id        = %q
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
  ref                 = "refs/heads/main"
}
allowed_algorithms = ["RS256", "ES256"]
scopes             = ["project:write_otlp", "project:gateway_proxy"]
token_ttl_seconds  = 7200
active             = true
gateway = {
  spending_limit_daily   = 25
  spending_limit_monthly = 500
  cache_enabled          = true
}
`, testTrustPolicyProjectA))

	gcpSwitchedConfig := lifecycleConfig(server.URL, "trust_policy", fmt.Sprintf(`
name              = "gcp-workload"
project_id        = %q
identity_provider = "gcp"
claims = {
  sub   = "1101234567890"
  email = "worker@acme.iam.gserviceaccount.com"
}
scopes = ["project:read"]
`, testTrustPolicyProjectA))

	genericOIDCConfig := lifecycleConfig(server.URL, "trust_policy", fmt.Sprintf(`
name       = "generic-workload"
project_id = %q
issuer     = "https://oidc.example.com"
claims = {
  sub = "system:serviceaccount:prod:api"
}
scopes = ["project:read"]
`, testTrustPolicyProjectA))

	replacedProjectConfig := lifecycleConfig(server.URL, "trust_policy", fmt.Sprintf(`
name       = "generic-workload"
project_id = %q
issuer     = "https://oidc.example.com"
claims = {
  sub = "system:serviceaccount:prod:api"
}
scopes = ["project:read"]
`, testTrustPolicyProjectB))

	runUnitTest(t,
		// Phase 1: Create (GitHub preset populates issuer and defaults).
		resource.TestStep{
			Config: githubConfig,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrSet(addr, "id"),
				resource.TestCheckResourceAttr(addr, "name", "github-ci"),
				resource.TestCheckResourceAttr(addr, "project_id", testTrustPolicyProjectA),
				resource.TestCheckResourceAttr(addr, "identity_provider", "github"),
				resource.TestCheckResourceAttr(addr, "issuer", githubOIDCIssuer),
				resource.TestCheckResourceAttr(addr, "claims.repository", "acme/api"),
				resource.TestCheckResourceAttr(addr, "claims.repository_owner_id", "12345"),
				resource.TestCheckResourceAttr(addr, "allowed_algorithms.#", "1"),
				resource.TestCheckTypeSetElemAttr(addr, "allowed_algorithms.*", "RS256"),
				resource.TestCheckResourceAttr(addr, "scopes.#", "1"),
				resource.TestCheckTypeSetElemAttr(addr, "scopes.*", "project:write_otlp"),
				resource.TestCheckResourceAttr(addr, "token_ttl_seconds", "3600"),
				resource.TestCheckResourceAttr(addr, "active", "true"),
				resource.TestCheckResourceAttr(addr, "created_at", "2026-12-15T12:00:00Z"),
				func(s *terraform.State) error {
					firstID = s.RootModule().Resources[addr].Primary.ID
					return nil
				},
			),
		},
		// Phase 2: No-op plan (idempotency).
		resource.TestStep{
			Config:           githubConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionNoop),
		},
		// Phase 3a: In-place update with gateway settings, algorithms, TTL, claims, and deactivation.
		resource.TestStep{
			Config:           updatedWithGatewayConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrPtr(addr, "id", &firstID),
				resource.TestCheckResourceAttr(addr, "name", "github-ci-gateway"),
				resource.TestCheckResourceAttr(addr, "allowed_algorithms.#", "2"),
				resource.TestCheckTypeSetElemAttr(addr, "allowed_algorithms.*", "ES256"),
				resource.TestCheckResourceAttr(addr, "token_ttl_seconds", "7200"),
				resource.TestCheckResourceAttr(addr, "active", "false"),
				resource.TestCheckResourceAttr(addr, "gateway.spending_limit_daily", "25"),
				resource.TestCheckResourceAttr(addr, "gateway.spending_limit_monthly", "250"),
				resource.TestCheckResourceAttr(addr, "gateway.cache_enabled", "true"),
			),
		},
		// Phase 3b: Updating one gateway field must send the full scope_claims object so existing caps are preserved.
		resource.TestStep{
			Config:           updatedGatewayMonthlyConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "active", "true"),
				resource.TestCheckResourceAttr(addr, "gateway.spending_limit_daily", "25"),
				resource.TestCheckResourceAttr(addr, "gateway.spending_limit_monthly", "500"),
				func(*terraform.State) error {
					api.Lock()
					defer api.Unlock()
					sc, _ := api.lastPatchBody["scope_claims"].(map[string]any)
					gw, _ := sc[GatewayProxyScope].(map[string]any)
					if gw["spending_limit_daily"] != float64(25) || gw["spending_limit_monthly"] != float64(500) || gw["cache_enabled"] != true {
						return fmt.Errorf("PATCH scope_claims must send full gateway settings, got %v", api.lastPatchBody["scope_claims"])
					}
					return nil
				},
			),
		},
		// Phase 3c: Switching identity_provider from github to gcp (with issuer omitted) updates issuer automatically and clears gateway.
		resource.TestStep{
			Config:           gcpSwitchedConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrPtr(addr, "id", &firstID),
				resource.TestCheckResourceAttr(addr, "identity_provider", "gcp"),
				resource.TestCheckResourceAttr(addr, "issuer", gcpOIDCIssuer),
				resource.TestCheckNoResourceAttr(addr, "gateway.spending_limit_daily"),
				func(*terraform.State) error {
					api.Lock()
					defer api.Unlock()
					if api.lastPatchBody["issuer"] != gcpOIDCIssuer {
						return fmt.Errorf("PATCH issuer = %v, want %q", api.lastPatchBody["issuer"], gcpOIDCIssuer)
					}
					sc, ok := api.lastPatchBody["scope_claims"].(map[string]any)
					if !ok || len(sc) != 0 {
						return fmt.Errorf("PATCH scope_claims = %v, want empty object to clear removed gateway", api.lastPatchBody["scope_claims"])
					}
					return nil
				},
			),
		},
		// Phase 3d: Clearing identity_provider to a generic OIDC issuer sends explicit null provider.
		resource.TestStep{
			Config:           genericOIDCConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrPtr(addr, "id", &firstID),
				resource.TestCheckNoResourceAttr(addr, "identity_provider"),
				resource.TestCheckResourceAttr(addr, "issuer", "https://oidc.example.com"),
				func(*terraform.State) error {
					api.Lock()
					defer api.Unlock()
					val, present := api.lastPatchBody["provider"]
					if !present || val != nil {
						return fmt.Errorf("PATCH provider = (%v, present=%v), want explicit null", val, present)
					}
					return nil
				},
			),
		},
		// Phase 4: Out-of-band drift detection and reconciliation.
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.policies[firstID]["name"] = "drifted-name"
				api.policies[firstID]["active"] = false
			},
			Config:           genericOIDCConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "name", "generic-workload"),
				resource.TestCheckResourceAttr(addr, "active", "true"),
			),
		},
		// Phase 5: Import by UUID.
		resource.TestStep{
			Config:            genericOIDCConfig,
			ResourceName:      addr,
			ImportState:       true,
			ImportStateVerify: true,
		},
		// Phase 3e: Changing project_id forces replacement.
		resource.TestStep{
			Config:           replacedProjectConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "project_id", testTrustPolicyProjectB),
				func(s *terraform.State) error {
					newID := s.RootModule().Resources[addr].Primary.ID
					if newID == "" || newID == firstID {
						return fmt.Errorf("expected new policy ID after project_id change, got %q (previous %q)", newID, firstID)
					}
					return nil
				},
			),
		},
		// Phase 6: Out-of-band 404 removes resource from state so Terraform plans recreation.
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				clear(api.policies)
			},
			Config:           replacedProjectConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			Check:            resource.TestCheckResourceAttr(addr, "name", "generic-workload"),
		},
	)

	// Phase 7: Destroy left no live policies.
	api.Lock()
	defer api.Unlock()
	if len(api.policies) != 0 {
		t.Fatalf("expected 0 policies after destroy, got %d", len(api.policies))
	}
}

func TestLifecycleTrustPolicyCreateInactiveAndPartialRecovery(t *testing.T) {
	t.Parallel()
	server, api := newTrustPolicyMockAPI(t)
	const addr = "logfire_trust_policy.test"
	inactiveConfig := lifecycleConfig(server.URL, "trust_policy", `
name              = "inactive-on-create"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
active = false
`)

	// First fail the follow-up active=false PATCH to verify partial create saves state.
	api.failPatch = true
	runUnitTest(t,
		resource.TestStep{
			Config:      inactiveConfig,
			ExpectError: regexp.MustCompile(`saved in state`),
		},
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.failPatch = false
			},
			Config: inactiveConfig,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "active", "false"),
				resource.TestCheckResourceAttr(addr, "issuer", githubOIDCIssuer),
			),
		},
		resource.TestStep{
			Config:           inactiveConfig,
			ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionNoop),
		},
	)
}

// Phase 8: Older self-hosted instances lacking /api/v1/trust-policies/ return
// a clear minimum-version error on Create, Read, and Delete instead of
// silently removing state.
func TestLifecycleTrustPolicyOnOlderLogfire(t *testing.T) {
	t.Parallel()
	server, api := newTrustPolicyMockAPI(t)
	api.routesMissing = true
	api.backendVersion = "v2026-12-14.01"

	runUnitTest(t, resource.TestStep{
		Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "github-ci"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
		ExpectError: regexp.MustCompile(`requires\s+Logfire\s+v2026-12-15\.01\s+or\s+newer.*reports\s+version\s+v2026-12-14\.01`),
	})

	c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	r := &TrustPolicyResource{configured: configured{client: c}}
	state := stateOf(t, r, TrustPolicyModel{
		ID:                types.StringValue("018f45c0-3cab-7b2f-a8f7-8a0b55a7e001"),
		Name:              types.StringValue("github-ci"),
		IdentityProvider:  types.StringValue("github"),
		Issuer:            types.StringValue(githubOIDCIssuer),
		Claims:            types.MapNull(types.StringType),
		AllowedAlgorithms: types.SetNull(types.StringType),
		Scopes:            types.SetNull(types.StringType),
		TokenTTLSeconds:   types.Int64Value(3600),
		Active:            types.BoolValue(true),
	})

	readResp := fwresource.ReadResponse{State: state}
	r.Read(t.Context(), fwresource.ReadRequest{State: state}, &readResp)
	if !readResp.Diagnostics.HasError() ||
		!strings.Contains(readResp.Diagnostics[0].Detail(), "v2026-12-15.01") ||
		!strings.Contains(readResp.Diagnostics[0].Detail(), "reports version v2026-12-14.01") {
		t.Fatalf("Read diags = %v, want EndpointUnavailableError mentioning v2026-12-15.01 and v2026-12-14.01", readResp.Diagnostics)
	}
	if readResp.State.Raw.IsNull() {
		t.Fatal("Read on older Logfire unexpectedly removed resource from state")
	}

	delResp := fwresource.DeleteResponse{State: state}
	r.Delete(t.Context(), fwresource.DeleteRequest{State: state}, &delResp)
	if !delResp.Diagnostics.HasError() ||
		!strings.Contains(delResp.Diagnostics[0].Detail(), "v2026-12-15.01") {
		t.Fatalf("Delete diags = %v, want EndpointUnavailableError mentioning v2026-12-15.01", delResp.Diagnostics)
	}
}

func TestTrustPolicyValidationAndImportErrors(t *testing.T) {
	t.Parallel()
	server, _ := newTrustPolicyMockAPI(t)

	runUnitTest(t,
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name = "missing-issuer"
claims = {
  sub = "workload-1"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Missing\s+issuer`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "aws-missing-issuer"
identity_provider = "aws"
claims = {
  sub = "arn:aws:sts::123456789012:assumed-role/ci/job"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Missing\s+issuer`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name   = "iss-in-claims"
issuer = "https://oidc.example.com"
claims = {
  ISS = "https://oidc.example.com"
  sub = "workload-1"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Issuer\s+configured\s+in\s+claims`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "gateway-without-scope"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
gateway = {
  spending_limit_daily = 10
}
`),
			ExpectError: regexp.MustCompile(`Unexpected\s+gateway\s+settings`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "empty-gateway"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes  = ["project:gateway_proxy"]
gateway = {}
`),
			ExpectError: regexp.MustCompile(`Empty\s+gateway\s+settings`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "uppercase-project-id"
project_id        = "018F45C0-3CAB-7B2F-A8F7-8A0B55A7AA01"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`must\s+be\s+a\s+lowercase\s+project\s+UUID`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name   = "issuer-whitespace"
issuer = " https://oidc.example.com "
claims = {
  sub = "workload-1"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Invalid\s+issuer\s+whitespace`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "uppercase-claim-key"
identity_provider = "github"
claims = {
  Repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Non-lowercase\s+claim\s+key`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "whitespace-claim-value"
identity_provider = "github"
claims = {
  repository          = " acme/api "
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Invalid\s+claim\s+value\s+whitespace`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "uppercase-github-repo"
identity_provider = "github"
claims = {
  repository          = "Acme/API"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Non-lowercase\s+claim\s+value`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "uppercase-gcp-email"
identity_provider = "gcp"
claims = {
  sub   = "1101234567890"
  email = "Worker@Acme.iam.gserviceaccount.com"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Non-lowercase\s+claim\s+value`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "valid-for-import-check"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
  ref                 = "refs/heads/Main"
}
scopes = ["project:read"]
`),
		},
		resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "valid-for-import-check"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
  ref                 = "refs/heads/Main"
}
scopes = ["project:read"]
`),
			ResourceName:  "logfire_trust_policy.test",
			ImportState:   true,
			ImportStateId: "proj/policy-id",
			ExpectError:   regexp.MustCompile(`Invalid\s+import\s+ID\s+format`),
		},
	)
}

func TestTrustPolicyUpdate404ReturnsError(t *testing.T) {
	t.Parallel()
	server, _ := newTrustPolicyMockAPI(t)
	c, err := logclient.NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	r := &TrustPolicyResource{configured: configured{client: c}}
	baseModel := func(name string) TrustPolicyModel {
		claims, _ := types.MapValueFrom(t.Context(), types.StringType, map[string]string{
			"repository":          "acme/api",
			"repository_owner_id": "12345",
		})
		algs, _ := types.SetValueFrom(t.Context(), types.StringType, []string{"RS256"})
		scopes, _ := types.SetValueFrom(t.Context(), types.StringType, []string{"project:read"})
		return TrustPolicyModel{
			ID:                types.StringValue("018f45c0-3cab-7b2f-a8f7-8a0b55a7e999"),
			Name:              types.StringValue(name),
			IdentityProvider:  types.StringValue("github"),
			Issuer:            types.StringValue(githubOIDCIssuer),
			Claims:            claims,
			AllowedAlgorithms: algs,
			Scopes:            scopes,
			TokenTTLSeconds:   types.Int64Value(3600),
			Active:            types.BoolValue(true),
		}
	}

	state := stateOf(t, r, baseModel("old-name"))
	// Changed PATCH hitting 404 must surface an error diagnostic (not null state without error).
	planChanged := tfsdk.Plan(stateOf(t, r, baseModel("new-name")))
	respChanged := fwresource.UpdateResponse{State: state}
	r.Update(t.Context(), fwresource.UpdateRequest{Plan: planChanged, State: state}, &respChanged)
	if !respChanged.Diagnostics.HasError() || !strings.Contains(respChanged.Diagnostics[0].Summary(), "Update trust policy failed") {
		t.Fatalf("changed Update on 404 diags = %v, want Update trust policy failed", respChanged.Diagnostics)
	}
	if respChanged.State.Raw.IsNull() {
		t.Fatal("changed Update on 404 unexpectedly nulled state")
	}

	// Unchanged GET fallback hitting 404 must also surface an error diagnostic.
	respSame := fwresource.UpdateResponse{State: state}
	r.Update(t.Context(), fwresource.UpdateRequest{Plan: tfsdk.Plan(state), State: state}, &respSame)
	if !respSame.Diagnostics.HasError() || !strings.Contains(respSame.Diagnostics[0].Summary(), "Read trust policy failed") {
		t.Fatalf("unchanged Update on 404 diags = %v, want Read trust policy failed", respSame.Diagnostics)
	}
}

func TestTrustPolicyValidateConfigUnknownScopeWithGateway(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := &TrustPolicyResource{}
	var schemaResp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &schemaResp)

	rawConfig := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"id":                 tftypes.NewValue(tftypes.String, nil),
		"name":               tftypes.NewValue(tftypes.String, "dynamic-scopes"),
		"project_id":         tftypes.NewValue(tftypes.String, nil),
		"identity_provider":  tftypes.NewValue(tftypes.String, "github"),
		"issuer":             tftypes.NewValue(tftypes.String, nil),
		"claims":             tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{"repository": tftypes.NewValue(tftypes.String, "acme/api")}),
		"allowed_algorithms": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil),
		"scopes": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, []tftypes.Value{
			tftypes.NewValue(tftypes.String, "project:read"),
			tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		}),
		"token_ttl_seconds": tftypes.NewValue(tftypes.Number, nil),
		"gateway": tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{
			"spending_limit_daily":   tftypes.Number,
			"spending_limit_weekly":  tftypes.Number,
			"spending_limit_monthly": tftypes.Number,
			"spending_limit_total":   tftypes.Number,
			"cache_enabled":          tftypes.Bool,
		}}, map[string]tftypes.Value{
			"spending_limit_daily":   tftypes.NewValue(tftypes.Number, 10),
			"spending_limit_weekly":  tftypes.NewValue(tftypes.Number, nil),
			"spending_limit_monthly": tftypes.NewValue(tftypes.Number, nil),
			"spending_limit_total":   tftypes.NewValue(tftypes.Number, nil),
			"cache_enabled":          tftypes.NewValue(tftypes.Bool, nil),
		}),
		"active":     tftypes.NewValue(tftypes.Bool, nil),
		"created_at": tftypes.NewValue(tftypes.String, nil),
	})

	resp := fwresource.ValidateConfigResponse{}
	r.ValidateConfig(ctx, fwresource.ValidateConfigRequest{
		Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: rawConfig},
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ValidateConfig rejected gateway with unknown scope element: %v", resp.Diagnostics)
	}

	// Wholly unknown gateway object must not fail ValidateConfig with Value Conversion Error.
	unknownGatewayConfig := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"id":                 tftypes.NewValue(tftypes.String, nil),
		"name":               tftypes.NewValue(tftypes.String, "dynamic-gateway"),
		"project_id":         tftypes.NewValue(tftypes.String, nil),
		"identity_provider":  tftypes.NewValue(tftypes.String, "github"),
		"issuer":             tftypes.NewValue(tftypes.String, nil),
		"claims":             tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{"repository": tftypes.NewValue(tftypes.String, "acme/api")}),
		"allowed_algorithms": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil),
		"scopes":             tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, []tftypes.Value{tftypes.NewValue(tftypes.String, "project:gateway_proxy")}),
		"token_ttl_seconds":  tftypes.NewValue(tftypes.Number, nil),
		"gateway": tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{
			"spending_limit_daily":   tftypes.Number,
			"spending_limit_weekly":  tftypes.Number,
			"spending_limit_monthly": tftypes.Number,
			"spending_limit_total":   tftypes.Number,
			"cache_enabled":          tftypes.Bool,
		}}, tftypes.UnknownValue),
		"active":     tftypes.NewValue(tftypes.Bool, nil),
		"created_at": tftypes.NewValue(tftypes.String, nil),
	})
	unknownResp := fwresource.ValidateConfigResponse{}
	r.ValidateConfig(ctx, fwresource.ValidateConfigRequest{
		Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: unknownGatewayConfig},
	}, &unknownResp)
	if unknownResp.Diagnostics.HasError() {
		t.Fatalf("ValidateConfig rejected wholly unknown gateway object: %v", unknownResp.Diagnostics)
	}
}

func TestTrustPolicyIssuerPlanModifier(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := &TrustPolicyResource{}
	var schemaResp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &schemaResp)
	mod := trustPolicyIssuerPlanModifier{}

	// Destroy plan (null Raw) must be a no-op without diagnostics.
	destroyPlan := tfsdk.Plan{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)}
	destroyResp := planmodifier.StringResponse{PlanValue: types.StringNull()}
	mod.PlanModifyString(ctx, planmodifier.StringRequest{
		Path:        path.Root("issuer"),
		ConfigValue: types.StringNull(),
		Plan:        destroyPlan,
		PlanValue:   types.StringNull(),
	}, &destroyResp)
	if destroyResp.Diagnostics.HasError() {
		t.Fatalf("destroy plan emitted unexpected error: %v", destroyResp.Diagnostics)
	}

	// Non-preset identity_provider with omitted issuer must error during plan modification
	// (covers dynamic identity_provider values unknown during ValidateConfig).
	for _, idp := range []types.String{types.StringValue("aws"), types.StringNull()} {
		plan := tfsdk.Plan(stateOf(t, r, TrustPolicyModel{
			Name:              types.StringValue("test"),
			IdentityProvider:  idp,
			Issuer:            types.StringUnknown(),
			Claims:            types.MapNull(types.StringType),
			AllowedAlgorithms: types.SetNull(types.StringType),
			Scopes:            types.SetNull(types.StringType),
		}))
		resp := planmodifier.StringResponse{PlanValue: types.StringUnknown()}
		mod.PlanModifyString(ctx, planmodifier.StringRequest{
			Path:        path.Root("issuer"),
			ConfigValue: types.StringNull(),
			Plan:        plan,
			PlanValue:   types.StringUnknown(),
		}, &resp)
		if !resp.Diagnostics.HasError() || resp.Diagnostics[0].Summary() != "Missing issuer" {
			t.Fatalf("idp=%v diags=%v, want Missing issuer error", idp, resp.Diagnostics)
		}
	}
}

func TestLifecycleTrustPolicyCreateRetryPolicy(t *testing.T) {
	t.Parallel()
	// 503 must not retry non-idempotent POST.
	t.Run("503_no_retry", func(t *testing.T) {
		t.Parallel()
		server, api := newTrustPolicyMockAPI(t)
		api.failCreate503 = true
		runUnitTest(t, resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "no-retry"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
			ExpectError: regexp.MustCompile(`Create\s+trust\s+policy\s+failed`),
		})
		api.Lock()
		defer api.Unlock()
		if got := api.requests["POST "+trustPoliciesRoutePath]; got != 1 {
			t.Fatalf("POST requests = %d, want 1", got)
		}
	})

	// 429 with X-RateLimit-Resource: public_api retries before route execution.
	t.Run("429_public_api_retries", func(t *testing.T) {
		t.Parallel()
		server, api := newTrustPolicyMockAPI(t)
		api.refuseCreates = 2
		runUnitTest(t, resource.TestStep{
			Config: lifecycleConfig(server.URL, "trust_policy", `
name              = "rate-limit-retry"
identity_provider = "github"
claims = {
  repository          = "acme/api"
  repository_owner_id = "12345"
}
scopes = ["project:read"]
`),
			Check: resource.TestCheckResourceAttr("logfire_trust_policy.test", "name", "rate-limit-retry"),
		})
		api.Lock()
		defer api.Unlock()
		if api.refusals != 2 || api.requests["POST "+trustPoliciesRoutePath] != 3 {
			t.Fatalf("refusals=%d, POSTs=%d; want 2 refusals and 3 total POSTs", api.refusals, api.requests["POST "+trustPoliciesRoutePath])
		}
	})
}
