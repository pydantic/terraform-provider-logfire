// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

// exchangeInstance serves the token endpoint and the routes that the tests call.
// An exchange mints a token named after its audience and a counter.
type exchangeInstance struct {
	*httptest.Server
	mu        sync.Mutex
	exchanges map[string]int
	forms     []map[string]string
	// exchangeStatus answers the first exchanges with a status other than 200.
	exchangeStatus []int
	exchangeBody   string
	exchangeDelay  time.Duration
	// rejectToken makes the project routes answer 401 for the tokens with this prefix.
	rejectToken atomic.Value
	seenAuth    []string
	creates     atomic.Int32
}

func newExchangeInstance(t *testing.T) *exchangeInstance {
	t.Helper()
	in := &exchangeInstance{exchanges: map[string]int{}}
	in.Server = openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == tokenExchangePath:
			_ = r.ParseForm()
			audience := r.PostForm.Get("audience")
			scope := r.PostForm.Get("scope")
			in.mu.Lock()
			form := map[string]string{}
			for k := range r.PostForm {
				form[k] = r.PostForm.Get(k)
			}
			in.forms = append(in.forms, form)
			in.exchanges[audience]++
			n := in.exchanges[audience]
			var status int
			if len(in.exchangeStatus) > 0 {
				status, in.exchangeStatus = in.exchangeStatus[0], in.exchangeStatus[1:]
			}
			body, delay := in.exchangeBody, in.exchangeDelay
			in.mu.Unlock()
			time.Sleep(delay)
			if status != 0 {
				if strings.HasPrefix(strings.TrimSpace(body), "{") {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"access_token":"%s#%d","token_type":"Bearer","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","expires_in":900,"scope":%q}`, audience, n, scope)
		case r.URL.Path == organizationContextPath && r.Method == http.MethodPut:
			in.record(r)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(testOrgReadJSON(testClientOrgID, "team-z")))
		case r.URL.Path == organizationContextPath && r.Method == http.MethodDelete:
			in.record(r)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/v1/instance/organizations/":
			in.record(r)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/v1/projects/" && r.Method == http.MethodPost:
			in.record(r)
			in.creates.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(testProjectReadJSON(testClientProjectID, "team-a", "svc")))
		case r.URL.Path == "/api/v1/projects/":
			in.record(r)
			w.Header().Set("Content-Type", "application/json")
			if rejected, _ := in.rejectToken.Load().(string); rejected != "" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+rejected) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"detail":"expired"}`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	return in
}

func (in *exchangeInstance) record(r *http.Request) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.seenAuth = append(in.seenAuth, r.URL.Path+" "+r.Header.Get("Authorization"))
}

func (in *exchangeInstance) failFirstExchange(status int, body string) {
	in.exchangeStatus, in.exchangeBody = []int{status}, body
}

func (in *exchangeInstance) exchangeCount(organization string) int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.exchanges[in.URL+"/"+organization]
}

func (in *exchangeInstance) client(t *testing.T, httpClient *http.Client) *APIClient {
	t.Helper()
	c, err := NewAPIClient(in.URL, "admin-key", httpClient)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOrganizationClientExchangesForTheOrganizationRoutes(t *testing.T) {
	t.Parallel()
	in := newExchangeInstance(t)
	c := in.client(t, nil).ForOrganization("team-a")
	if _, err := c.ListProjects(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListOrganizations(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(in.seenAuth, "\n"),
		"/api/v1/projects/ Bearer "+in.URL+"/team-a#1\n/api/v1/instance/organizations/ Bearer admin-key"; got != want {
		t.Fatalf("authorization per route:\n%s\nwant:\n%s", got, want)
	}
	form := in.forms[0]
	if form["subject_token"] != "admin-key" || form["audience"] != in.URL+"/team-a" || form["scope"] != organizationContextExtendedScopes {
		t.Fatalf("exchange form = %v", form)
	}
}

func TestOrganizationClientWithoutOrganizationSendsTheKey(t *testing.T) {
	t.Parallel()
	in := newExchangeInstance(t)
	if _, err := in.client(t, nil).ListProjects(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(in.forms) != 0 || in.seenAuth[0] != "/api/v1/projects/ Bearer admin-key" {
		t.Fatalf("exchanges = %d, requests = %v; want the key and no exchange", len(in.forms), in.seenAuth)
	}
}

func TestConcurrentRequestsShareOneExchangePerOrganization(t *testing.T) {
	t.Parallel()
	in := newExchangeInstance(t)
	in.exchangeDelay = 100 * time.Millisecond
	base := in.client(t, nil)
	var wg sync.WaitGroup
	for i := range 40 {
		organization := []string{"team-a", "team-b"}[i%2]
		wg.Go(func() {
			if _, err := base.ForOrganization(organization).ListProjects(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, organization := range []string{"team-a", "team-b"} {
		if got := in.exchangeCount(organization); got != 1 {
			t.Errorf("exchanges for %s = %d, want 1", organization, got)
		}
	}
	for _, line := range in.seenAuth {
		if !strings.Contains(line, "Bearer "+in.URL+"/team-") {
			t.Errorf("request without an exchanged token: %s", line)
		}
	}
}

func TestRejectedTokenIsReplacedOnce(t *testing.T) {
	t.Parallel()
	in := newExchangeInstance(t)
	c := in.client(t, nil).ForOrganization("team-a")
	if _, err := c.ListProjects(t.Context()); err != nil {
		t.Fatal(err)
	}
	in.rejectToken.Store(in.URL + "/team-a#1")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := c.ListProjects(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := in.exchangeCount("team-a"); got != 2 {
		t.Fatalf("exchanges = %d, want the first and one replacement", got)
	}

	in.rejectToken.Store(in.URL + "/team-a#")
	_, err := c.ListProjects(t.Context())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err = %v, want the 401 after one retry", err)
	}
	if got := in.exchangeCount("team-a"); got != 3 {
		t.Fatalf("exchanges = %d, want one more and no loop", got)
	}
}

func TestCreateWaitsForAnExchangeThatRetries(t *testing.T) {
	t.Parallel()
	in := newExchangeInstance(t)
	in.failFirstExchange(http.StatusServiceUnavailable, `unavailable`)
	c := in.client(t, &http.Client{Transport: &retryingTransport{
		next:        http.DefaultTransport,
		maxAttempts: defaultRetryMaxAttempts,
		baseDelay:   time.Millisecond,
		maxDelay:    2 * time.Millisecond,
	}}).ForOrganization("team-a")
	if _, err := c.CreateProject(t.Context(), ProjectCreate{ProjectName: "svc"}); err != nil {
		t.Fatalf("a create must survive a retryable exchange failure: %v", err)
	}
	if in.exchangeCount("team-a") != 2 || in.creates.Load() != 1 {
		t.Fatalf("exchanges = %d, creates = %d, want 2 and 1", in.exchangeCount("team-a"), in.creates.Load())
	}
}

func TestExchangeDropsExpiresInWhenTheInstanceCapsTheLifetime(t *testing.T) {
	t.Parallel()
	in := newExchangeInstance(t)
	in.failFirstExchange(http.StatusBadRequest, `{"error":"invalid_request","error_description":"expires_in 900 exceeds the maximum of 600"}`)
	if _, err := in.client(t, nil).ForOrganization("team-a").ListProjects(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(in.forms) != 2 || in.forms[0]["expires_in"] != "900" {
		t.Fatalf("forms = %v, want a first request with expires_in", in.forms)
	}
	if _, has := in.forms[1]["expires_in"]; has {
		t.Fatalf("the second exchange still sent expires_in: %v", in.forms[1])
	}
}

func TestExchangeFallsBackThroughScopeTiers(t *testing.T) {
	t.Parallel()
	t.Run("steps down one tier on pre-v2026-12-15 and latches delegated tier", func(t *testing.T) {
		t.Parallel()
		in := newExchangeInstance(t)
		in.failFirstExchange(http.StatusBadRequest, `{"error":"invalid_scope","error_description":"unknown scope: 'organization:write_trust_policy'"}`)
		base := in.client(t, nil)
		if _, err := base.ForOrganization("team-a").ListProjects(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(in.forms) != 2 {
			t.Fatalf("exchanges = %d, want 2", len(in.forms))
		}
		if in.forms[0]["scope"] != organizationContextExtendedScopes {
			t.Fatalf("first scope = %q, want extended scopes", in.forms[0]["scope"])
		}
		if in.forms[1]["scope"] != organizationContextDelegatedScopes {
			t.Fatalf("fallback scope = %q, want delegated scopes", in.forms[1]["scope"])
		}
		// A later exchange for another organization on the same client goes straight
		// to the latched delegated tier without repeating the rejected extended tier.
		if _, err := base.ForOrganization("team-b").ListProjects(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(in.forms) != 3 || in.forms[2]["scope"] != organizationContextDelegatedScopes {
			t.Fatalf("team-b exchange forms = %v, want 1 exchange with delegated scopes", in.forms[2:])
		}
	})

	t.Run("steps down two tiers on pre-v2026-11-27 and latches base tier", func(t *testing.T) {
		t.Parallel()
		var forms []map[string]string
		srv := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case tokenExchangePath:
				_ = r.ParseForm()
				form := map[string]string{}
				for k := range r.PostForm {
					form[k] = r.PostForm.Get(k)
				}
				forms = append(forms, form)
				if r.PostForm.Get("scope") != organizationContextScopes {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_scope","error_description":"project:gateway_proxy, project:read_otlp, project:write_otlp, project:write_sourcemaps require a specific project_id and cannot be combined with all_projects."}`))
					return
				}
				_, _ = fmt.Fprintf(w, `{"access_token":"tok","token_type":"Bearer","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","expires_in":900,"scope":%q}`, r.PostForm.Get("scope"))
			case "/api/v1/projects/":
				_, _ = w.Write([]byte(`[]`))
			default:
				http.NotFound(w, r)
			}
		}))

		base, err := NewAPIClient(srv.URL, "admin-key", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := base.ForOrganization("team-a").ListProjects(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(forms) != 3 {
			t.Fatalf("exchanges = %d, want 3 (extended -> delegated -> base)", len(forms))
		}
		for i, want := range organizationContextScopeTiers {
			if forms[i]["scope"] != want {
				t.Fatalf("forms[%d][scope] = %q, want %q", i, forms[i]["scope"], want)
			}
		}
		// A later exchange for another organization goes straight to base scopes.
		if _, err := base.ForOrganization("team-b").ListProjects(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(forms) != 4 || forms[3]["scope"] != organizationContextScopes {
			t.Fatalf("team-b exchange forms = %v, want 1 exchange with base scopes", forms[3:])
		}
	})
}

func TestExchangeFallsBackOnBothExpiresInAndDelegatedScopes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		scopeFirst bool
		scopeDesc  string
	}{
		{
			name:       "expires_in then project-bound scopes",
			scopeFirst: false,
			scopeDesc:  "project:gateway_proxy, project:read_otlp, project:write_otlp, project:write_sourcemaps require a specific project_id and cannot be combined with all_projects.",
		},
		{
			name:       "unknown scope then expires_in (pre-v2026-11-04.02)",
			scopeFirst: true,
			scopeDesc:  "unknown scope: 'project:write_sourcemaps'",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var forms []map[string]string
			srv := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case tokenExchangePath:
					_ = r.ParseForm()
					form := map[string]string{}
					for k := range r.PostForm {
						form[k] = r.PostForm.Get(k)
					}
					forms = append(forms, form)
					rejectScope := func() bool {
						if r.PostForm.Get("scope") != organizationContextScopes {
							w.WriteHeader(http.StatusBadRequest)
							_, _ = fmt.Fprintf(w, `{"error":"invalid_scope","error_description":%q}`, tc.scopeDesc)
							return true
						}
						return false
					}
					rejectExpires := func() bool {
						if r.PostForm.Has("expires_in") {
							w.WriteHeader(http.StatusBadRequest)
							_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"expires_in must be at most 600 seconds"}`))
							return true
						}
						return false
					}
					if tc.scopeFirst {
						if rejectScope() || rejectExpires() {
							return
						}
					} else {
						if rejectExpires() || rejectScope() {
							return
						}
					}
					_, _ = fmt.Fprintf(w, `{"access_token":"tok","token_type":"Bearer","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","expires_in":600,"scope":%q}`, r.PostForm.Get("scope"))
				case "/api/v1/projects/":
					_, _ = w.Write([]byte(`[]`))
				default:
					http.NotFound(w, r)
				}
			}))

			c, err := NewAPIClient(srv.URL, "admin-key", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.ForOrganization("team-a").ListProjects(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(forms) != 4 {
				t.Fatalf("exchanges = %d, want 4", len(forms))
			}
			if _, has := forms[3]["expires_in"]; has || forms[3]["scope"] != organizationContextScopes {
				t.Fatalf("final form = %v, want no expires_in and base scopes", forms[3])
			}
		})
	}
}

func TestExchangeDelegatedScopeFallbackErrors(t *testing.T) {
	t.Parallel()
	t.Run("unknown scope then non-admin key wraps InstanceAdminRequiredError", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		srv := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			if r.PostForm.Get("scope") != organizationContextScopes {
				_, _ = w.Write([]byte(`{"error":"invalid_scope","error_description":"unknown scope: 'project:write_sourcemaps'"}`))
				return
			}
			_, _ = w.Write([]byte(`{"error":"invalid_scope","error_description":"subject_token must include instance:admin"}`))
		}))

		c, err := NewAPIClient(srv.URL, "user-key", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.ForOrganization("team-a").ListProjects(t.Context())
		var adminErr *InstanceAdminRequiredError
		if !errors.As(err, &adminErr) {
			t.Fatalf("err = %v, want InstanceAdminRequiredError", err)
		}
		if attempts != len(organizationContextScopeTiers) {
			t.Fatalf("attempts = %d, want %d", attempts, len(organizationContextScopeTiers))
		}
	})

	t.Run("persistent invalid_scope stops after fallback", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		srv := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_scope","error_description":"unknown scope: 'organization:read_channel'"}`))
		}))

		c, err := NewAPIClient(srv.URL, "admin-key", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.ForOrganization("team-a").ListProjects(t.Context())
		var oauthErr *OAuthTokenError
		if !errors.As(err, &oauthErr) || oauthErr.Code != "invalid_scope" {
			t.Fatalf("err = %v, want invalid_scope OAuthTokenError", err)
		}
		if attempts != len(organizationContextScopeTiers) {
			t.Fatalf("attempts = %d, want %d", attempts, len(organizationContextScopeTiers))
		}
	})
}

func TestExchangeFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
		check  func(*testing.T, error)
	}{
		{
			name:   "endpoint missing",
			status: http.StatusNotFound,
			body:   `{"detail":"Not Found"}`,
			check: func(t *testing.T, err error) {
				var unavailable *EndpointUnavailableError
				if !errors.As(err, &unavailable) || unavailable.MinimumRelease != tokenExchangeMinimumRelease {
					t.Fatalf("err = %v, want the endpoint to be reported missing", err)
				}
				if IsNotFoundError(err) {
					t.Fatal("a missing token endpoint must never read as a resource that is not found")
				}
			},
		},
		{
			name:   "key without instance:admin",
			status: http.StatusBadRequest,
			body:   `{"error":"invalid_scope","error_description":"subject_token must include instance:admin"}`,
			check: func(t *testing.T, err error) {
				var adminErr *InstanceAdminRequiredError
				if !errors.As(err, &adminErr) || !strings.Contains(err.Error(), "instance-admin API key") {
					t.Fatalf("err = %v, want InstanceAdminRequiredError", err)
				}
			},
		},
		{
			name:   "audience outside the base URL keeps the server text",
			status: http.StatusBadRequest,
			body:   `{"error":"invalid_target","error_description":"audience does not match the configured OIDC base URL"}`,
			check: func(t *testing.T, err error) {
				if !IsInvalidTargetError(err) {
					t.Fatalf("err = %v, want invalid_target", err)
				}
				var unknown *UnknownOrganizationError
				if errors.As(err, &unknown) || !strings.Contains(err.Error(), "audience does not match the configured OIDC base URL") {
					t.Fatalf("err = %q, want the server's base URL message", err)
				}
			},
		},
		{
			name:   "unknown organization from a path in the base URL keeps the server text",
			status: http.StatusBadRequest,
			body:   `{"error":"invalid_target","error_description":"unknown organization: 'wrong'"}`,
			check: func(t *testing.T, err error) {
				var unknown *UnknownOrganizationError
				if errors.As(err, &unknown) || !strings.Contains(err.Error(), "unknown organization: 'wrong'") {
					t.Fatalf("err = %q, want the server's message", err)
				}
			},
		},
		{
			name:   "unknown organization",
			status: http.StatusBadRequest,
			body:   `{"error":"invalid_target","error_description":"unknown organization: 'team-a'"}`,
			check: func(t *testing.T, err error) {
				if !IsInvalidTargetError(err) {
					t.Fatalf("err = %v, want invalid_target", err)
				}
				const want = `organization "team-a" does not exist on this instance; if it was renamed, set the new name`
				if err.Error() != want {
					t.Fatalf("err = %q, want %q", err, want)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := newExchangeInstance(t)
			in.failFirstExchange(tc.status, tc.body)
			_, err := in.client(t, nil).ForOrganization("team-a").ListProjects(t.Context())
			tc.check(t, err)
			if got := in.exchangeCount("team-a"); got != 1 {
				t.Fatalf("exchanges = %d, want 1", got)
			}
		})
	}
}

// A token stays bound to the organization it was exchanged for. After a rename
// or a delete frees a name, a request for that name exchanges again, so that an
// organization that takes the name never gets the old organization's token.
func TestFreedOrganizationNameExchangesAgain(t *testing.T) {
	t.Parallel()
	for name, free := range map[string]func(context.Context, *APIClient) error{
		"rename": func(ctx context.Context, c *APIClient) error {
			_, err := c.UpdateOrganizationContext(ctx, "team-a", OrganizationUpdate{})
			return err
		},
		"delete": func(ctx context.Context, c *APIClient) error {
			return c.DeleteOrganizationContext(ctx, "team-a")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := newExchangeInstance(t)
			c := in.client(t, nil)
			if _, err := c.ForOrganization("team-a").ListProjects(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := free(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if _, err := c.ForOrganization("team-a").ListProjects(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := in.exchangeCount("team-a"); got != 2 {
				t.Fatalf("exchanges for team-a = %d, want 2", got)
			}
		})
	}
}
