// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package openapitest

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// spyTB records Errorf calls without failing the enclosing test, so we can assert
// that openapitest catches specific request/response contract violations.
type spyTB struct {
	testing.TB
	mu     sync.Mutex
	errors []string
}

func newSpyTB(tb testing.TB) *spyTB {
	return &spyTB{TB: tb}
}

func (s *spyTB) Errorf(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errors = append(s.errors, fmt.Sprintf(format, args...))
}

func (s *spyTB) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.errors))
	copy(out, s.errors)
	return out
}

func (s *spyTB) joined() string {
	return strings.Join(s.messages(), "\n---\n")
}

func TestOpenAPIDocumentValid(t *testing.T) {
	t.Parallel()
	ok, errs := DefaultValidator(t).ValidateDocument()
	if !ok || len(errs) > 0 {
		for _, err := range errs {
			t.Errorf("openapi/api.json document error: %s (%s)", err.Message, err.Reason)
		}
	}
}

func TestValidRequestsResponsesAndRecorder(t *testing.T) {
	t.Parallel()
	recorder := &Recorder{}
	server := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/oauth/token":
			_, _ = io.WriteString(w, `{"access_token":"tok","token_type":"Bearer","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","expires_in":900,"scope":"organization:read"}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/gateway/settings/":
			_, _ = io.WriteString(w, `{"enabled":true}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/organization/":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}), WithRecorder(recorder))

	// Form-urlencoded RFC 8693 token exchange.
	form := url.Values{
		"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token":      {"pylf_v2_test"},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"resource":           {server.URL + "/api/v1/organizations/acme"},
	}
	resp, err := http.PostForm(server.URL+"/api/oauth/token", form)
	if err != nil {
		t.Fatalf("POST /api/oauth/token: %v", err)
	}
	_ = resp.Body.Close()

	// JSON PATCH with Bearer auth.
	req, err := http.NewRequest(http.MethodPatch, server.URL+"/api/v1/gateway/settings/", strings.NewReader(`{"enabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH gateway settings: %v", err)
	}
	_ = resp.Body.Close()

	// 204 DELETE with empty body.
	req, err = http.NewRequest(http.MethodDelete, server.URL+"/api/v1/organization/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE organization: %v", err)
	}
	_ = resp.Body.Close()

	gotOps := recorder.OperationIDs()
	wantCount := 3
	if len(gotOps) != wantCount {
		t.Fatalf("recorded operationIds = %v, want %d unique operations", gotOps, wantCount)
	}
}

func TestRequestValidationCatchesContractViolations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		method      string
		path        string
		auth        string
		contentType string
		body        string
		wantSubstr  string
	}{
		{
			name:       "unknown route",
			method:     http.MethodGet,
			path:       "/api/v1/does-not-exist/",
			auth:       "Bearer tok",
			wantSubstr: "REQUEST validation failed",
		},
		{
			name:       "wrong method on existing path",
			method:     http.MethodPost,
			path:       "/api/v1/gateway/settings/",
			auth:       "Bearer tok",
			wantSubstr: "REQUEST validation failed",
		},
		{
			name:        "missing authorization header",
			method:      http.MethodPatch,
			path:        "/api/v1/gateway/settings/",
			contentType: "application/json",
			body:        `{"enabled":true}`,
			wantSubstr:  "REQUEST validation failed",
		},
		{
			name:        "wrong field type in request body",
			method:      http.MethodPatch,
			path:        "/api/v1/gateway/settings/",
			auth:        "Bearer tok",
			contentType: "application/json",
			body:        `{"enabled":"yes"}`,
			wantSubstr:  "REQUEST validation failed",
		},
		{
			name:        "undeclared extra property in closed struct request body",
			method:      http.MethodPatch,
			path:        "/api/v1/gateway/settings/",
			auth:        "Bearer tok",
			contentType: "application/json",
			body:        `{"enabled":true,"typo_field":1}`,
			wantSubstr:  "REQUEST validation failed",
		},
		{
			name:       "undeclared query parameter",
			method:     http.MethodGet,
			path:       "/api/v1/organization/?bogus=1",
			auth:       "Bearer tok",
			wantSubstr: "bogus",
		},
		{
			name:       "invalid uuid path parameter",
			method:     http.MethodGet,
			path:       "/api/v1/projects/not-a-uuid/",
			auth:       "Bearer tok",
			wantSubstr: "REQUEST validation failed",
		},
		{
			name:       "missing /api server base path",
			method:     http.MethodGet,
			path:       "/v1/organization/",
			auth:       "Bearer tok",
			wantSubstr: "server base path",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spy := newSpyTB(t)
			server := NewServer(spy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"detail":"Not Found"}`)
			}))
			req, err := http.NewRequest(tc.method, server.URL+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()

			if got := spy.joined(); !strings.Contains(got, tc.wantSubstr) {
				t.Fatalf("expected validation error containing %q, got:\n%s", tc.wantSubstr, got)
			}
		})
	}
}

func TestResponseValidationCatchesMockDrift(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		method     string
		path       string
		reqBody    string
		status     int
		respBody   string
		wantSubstr string
	}{
		{
			name:       "missing required fields in OrganizationReadV1",
			method:     http.MethodGet,
			path:       "/api/v1/organization/",
			status:     http.StatusOK,
			respBody:   `{"id":"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00","organization_name":"acme","gateway_enabled":true}`,
			wantSubstr: "RESPONSE validation failed",
		},
		{
			name:       "undeclared extra field in GatewaySettingsUpdateOutput",
			method:     http.MethodPatch,
			path:       "/api/v1/gateway/settings/",
			reqBody:    `{"enabled":true}`,
			status:     http.StatusOK,
			respBody:   `{"enabled":true,"extra_field":"drift"}`,
			wantSubstr: "RESPONSE validation failed",
		},
		{
			name:       "wrong 2xx status code (201 instead of 200)",
			method:     http.MethodPatch,
			path:       "/api/v1/gateway/settings/",
			reqBody:    `{"enabled":true}`,
			status:     http.StatusCreated,
			respBody:   `{"enabled":true}`,
			wantSubstr: "RESPONSE validation failed (201)",
		},
		{
			name:       "204 with non-empty body",
			method:     http.MethodDelete,
			path:       "/api/v1/organization/",
			status:     http.StatusNoContent,
			respBody:   `{"unexpected":true}`,
			wantSubstr: "empty body",
		},
		{
			name:       "documented 429 with wrong schema",
			method:     http.MethodGet,
			path:       "/api/v1/organization/",
			status:     http.StatusTooManyRequests,
			respBody:   `{"wrong_key":123}`,
			wantSubstr: "RESPONSE validation failed (429)",
		},
		{
			name:       "empty 200 JSON body for non-empty response schema",
			method:     http.MethodPatch,
			path:       "/api/v1/gateway/settings/",
			reqBody:    `{"enabled":true}`,
			status:     http.StatusOK,
			respBody:   ``,
			wantSubstr: "empty response body",
		},
		{
			name:       "null 200 JSON body for non-nullable response schema",
			method:     http.MethodPatch,
			path:       "/api/v1/gateway/settings/",
			reqBody:    `{"enabled":true}`,
			status:     http.StatusOK,
			respBody:   `null`,
			wantSubstr: "JSON null for non-nullable schema",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spy := newSpyTB(t)
			server := NewServer(spy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != http.StatusNoContent {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.respBody)
			}))
			var bodyReader io.Reader
			if tc.reqBody != "" {
				bodyReader = strings.NewReader(tc.reqBody)
			}
			req, err := http.NewRequest(tc.method, server.URL+tc.path, bodyReader)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer tok")
			if tc.reqBody != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()

			if got := spy.joined(); !strings.Contains(got, tc.wantSubstr) {
				t.Fatalf("expected validation error containing %q, got:\n%s", tc.wantSubstr, got)
			}
		})
	}
}

func TestAllowsMapSchemasWithClosedStructs(t *testing.T) {
	t.Parallel()
	// PublicSmartRouting.groups is a map schema (additionalProperties: {schema});
	// arbitrary group keys must remain allowed even though struct models are closed.
	server := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{
			"id":"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00",
			"slug":"smart",
			"description":null,
			"providers":[{"provider_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed11","priority":1,"weight":1,"active":true}],
			"routing":{
				"strategy":"smart",
				"groups":{
					"fast":{
						"description":null,
						"targets":[{"provider_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed11","model":"gpt-4o"}],
						"balance":null,
						"health":null,
						"circuit_breaker":null,
						"session_affinity":null
					}
				},
				"rules":[],
				"default":"fast",
				"expose_decision":false,
				"group_defaults":null
			},
			"created_at":"2026-10-29T00:00:00Z"
		}`)
	}))

	reqBody := `{
		"slug":"smart",
		"providers":[{"provider_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed11","priority":1,"weight":1}],
		"routing":{
			"strategy":"smart",
			"groups":{
				"fast":{
					"targets":[{"provider_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a7ed11","model":"gpt-4o"}]
				}
			},
			"default":"fast"
		}
	}`
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/gateway/endpoints/", strings.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

func TestErrorPolicyAndEscapeHatches(t *testing.T) {
	t.Parallel()

	t.Run("undocumented 404 allowed by default, rejected with StrictErrorResponses", func(t *testing.T) {
		t.Parallel()
		// Default allows undocumented 404 on GET /api/v1/organization/.
		defaultServer := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"detail":"Not Found"}`)
		}))
		req, _ := http.NewRequest(http.MethodGet, defaultServer.URL+"/api/v1/organization/", nil)
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		// StrictErrorResponses rejects undocumented 404.
		spy := newSpyTB(t)
		strictServer := NewServer(spy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"detail":"Not Found"}`)
		}), StrictErrorResponses())
		req, _ = http.NewRequest(http.MethodGet, strictServer.URL+"/api/v1/organization/", nil)
		req.Header.Set("Authorization", "Bearer tok")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if !strings.Contains(spy.joined(), "RESPONSE validation failed (404)") {
			t.Fatalf("expected strict 404 error, got: %s", spy.joined())
		}
	})

	t.Run("SkipRequest and SkipResponse", func(t *testing.T) {
		t.Parallel()
		server := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/legacy/" {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `ok`)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "upstream connect error")
		}),
			SkipRequest(func(r *http.Request) bool { return r.URL.Path == "/api/v1/legacy/" }),
			SkipResponse(func(_ *http.Request, resp *http.Response) bool {
				return resp.StatusCode == http.StatusServiceUnavailable
			}),
		)

		resp, err := http.Get(server.URL + "/api/v1/legacy/")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		req, _ := http.NewRequest(http.MethodPatch, server.URL+"/api/v1/gateway/settings/", strings.NewReader(`{"enabled":true}`))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	})

	t.Run("WrapTransport validates round-trips", func(t *testing.T) {
		t.Parallel()
		spy := newSpyTB(t)
		tr := WrapTransport(spy, roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"enabled":true,"extra":1}`)),
				Request:    r,
			}, nil
		}))
		req, _ := http.NewRequest(http.MethodPatch, "https://example.invalid/api/v1/gateway/settings/", strings.NewReader(`{"enabled":true}`))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if !strings.Contains(spy.joined(), "RESPONSE validation failed (200)") {
			t.Fatalf("expected WrapTransport response error, got: %s", spy.joined())
		}
	})

	t.Run("FastAPI 422 HTTPException string detail allowed by default, invalid 422 rejected", func(t *testing.T) {
		t.Parallel()
		okServer := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"detail":"endpoint not found"}`)
		}))
		req, _ := http.NewRequest(http.MethodPatch, okServer.URL+"/api/v1/gateway/settings/", strings.NewReader(`{"enabled":true}`))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		spy := newSpyTB(t)
		badServer := NewServer(spy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"wrong":"shape"}`)
		}))
		req, _ = http.NewRequest(http.MethodPatch, badServer.URL+"/api/v1/gateway/settings/", strings.NewReader(`{"enabled":true}`))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if !strings.Contains(spy.joined(), "RESPONSE validation failed (422)") {
			t.Fatalf("expected 422 validation error, got: %s", spy.joined())
		}
	})

	t.Run("SkipRequestBody still validates parameters and response", func(t *testing.T) {
		t.Parallel()
		spy := newSpyTB(t)
		server := NewServer(spy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"enabled":true}`)
		}), SkipRequestBody(func(*http.Request) bool { return true }))
		// Request body is invalid (skipped), but missing Authorization must still fail.
		req, _ := http.NewRequest(http.MethodPatch, server.URL+"/api/v1/gateway/settings/", strings.NewReader(`{"enabled":"ignored"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if !strings.Contains(spy.joined(), "REQUEST validation failed") {
			t.Fatalf("expected missing auth failure even with SkipRequestBody, got: %s", spy.joined())
		}
	})

	t.Run("Pydantic naive time format accepted and invalid time rejected", func(t *testing.T) {
		t.Parallel()
		for _, valid := range []string{"09:00", "09:00:00", "17:30:15.123456", "09:00:00Z", "09:00:00+02:00"} {
			if err := validatePydanticTime(valid); err != nil {
				t.Errorf("validatePydanticTime(%q) = %v, want nil", valid, err)
			}
		}
		for _, invalid := range []string{"", "25:00", "9:00", "not-a-time"} {
			if err := validatePydanticTime(invalid); err == nil {
				t.Errorf("validatePydanticTime(%q) = nil, want error", invalid)
			}
		}
	})

	t.Run("skip predicates reading Body do not drain validation", func(t *testing.T) {
		t.Parallel()
		server := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"enabled":true}`)
		}),
			SkipRequest(func(r *http.Request) bool {
				_, _ = io.ReadAll(r.Body)
				return false
			}),
			SkipResponse(func(_ *http.Request, resp *http.Response) bool {
				_, _ = io.ReadAll(resp.Body)
				return false
			}),
		)
		req, _ := http.NewRequest(http.MethodPatch, server.URL+"/api/v1/gateway/settings/", strings.NewReader(`{"enabled":true}`))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	})
	t.Run("null JSON response rejected for ambiguous oneOf with two nullable branches", func(t *testing.T) {
		t.Parallel()
		spec := []byte(`{
			"openapi": "3.1.0",
			"info": {"title": "test", "version": "1.0.0"},
			"paths": {
				"/item": {
					"get": {
						"responses": {
							"200": {
								"description": "ok",
								"content": {
									"application/json": {
										"schema": {
											"oneOf": [
												{"type": ["string", "null"]},
												{"type": ["integer", "null"]}
											]
										}
									}
								}
							}
						}
					}
				}
			}
		}`)
		v, err := NewValidator(spec)
		if err != nil {
			t.Fatalf("NewValidator: %v", err)
		}
		spy := newSpyTB(t)
		server := NewServer(spy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `null`)
		}), WithValidator(v))
		resp, err := http.Get(server.URL + "/item")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if !strings.Contains(spy.joined(), "JSON null") {
			t.Fatalf("expected ambiguous oneOf null rejection, got: %s", spy.joined())
		}
	})
}

func TestProductionPackagesDoNotImportOpenAPITest(t *testing.T) {
	t.Parallel()
	repoRoot := filepath.Dir(filepath.Dir(DefaultSpecPath()))
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", ".", "./shim")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps . ./shim: %v\n%s", err, out)
	}
	for _, forbidden := range []string{
		"internal/openapitest",
		"github.com/pb33f/libopenapi",
	} {
		if strings.Contains(string(out), forbidden) {
			t.Fatalf("production package dependency graph must not include %q", forbidden)
		}
	}
}
