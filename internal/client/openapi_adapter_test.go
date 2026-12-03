// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"io"
	"net/http"
	"reflect"
	"testing"

	"github.com/oapi-codegen/nullable"
)

func TestOpenAPIServerResolvesFromOrigin(t *testing.T) {
	t.Parallel()
	for _, baseURL := range []string{
		"https://example.com",
		"https://example.com/",
		"https://example.com/api/",
		"https://example.com/subpath/",
	} {
		t.Run(baseURL, func(t *testing.T) {
			t.Parallel()
			var gotPaths []string
			var gotAuths []string
			c, err := NewAPIClient(baseURL, "inst-secret", &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					gotPaths = append(gotPaths, req.URL.Path)
					gotAuths = append(gotAuths, req.Header.Get("Authorization"))
					if req.URL.Path == "/api/v1/projects/" {
						return stubResponse(req, http.StatusOK, `[]`), nil
					}
					return stubResponse(req, http.StatusOK, `[{"id":"org-1","organization_name":"acme"}]`), nil
				}),
			})
			if err != nil {
				t.Fatalf("NewAPIClient: %v", err)
			}
			if _, err := c.ListProjects(t.Context()); err != nil {
				t.Fatalf("ListProjects: %v", err)
			}
			// Instance routes must still match instanceRoutePrefix even when BaseURL had a path.
			if _, err := c.ForOrganization("acme").ListOrganizations(t.Context()); err != nil {
				t.Fatalf("ListOrganizations: %v", err)
			}
			wantPaths := []string{"/api/v1/projects/", "/api/v1/instance/organizations/"}
			if !reflect.DeepEqual(gotPaths, wantPaths) {
				t.Fatalf("paths = %v, want %v", gotPaths, wantPaths)
			}
			wantAuths := []string{"Bearer inst-secret", "Bearer inst-secret"}
			if !reflect.DeepEqual(gotAuths, wantAuths) {
				t.Fatalf("auths = %v, want %v", gotAuths, wantAuths)
			}
		})
	}
}

func TestOpenAPIWriteReplaysBodyOnRetry(t *testing.T) {
	t.Parallel()
	var bodies []string
	c, err := NewAPIClient("https://example.com", "secret", &http.Client{
		Transport: &retryingTransport{
			maxAttempts: 2,
			next: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				raw, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatalf("read body: %v", err)
				}
				bodies = append(bodies, string(raw))
				if len(bodies) == 1 {
					resp := stubResponse(req, http.StatusServiceUnavailable, "")
					resp.Header.Set("Retry-After", "0")
					return resp, nil
				}
				return stubResponse(req, http.StatusOK, `{"id":"proj-1","organization_name":"acme","project_name":"renamed"}`), nil
			}),
		},
	})
	if err != nil {
		t.Fatalf("NewAPIClient: %v", err)
	}
	got, err := c.UpdateProject(t.Context(), "proj-1", ProjectUpdate{ProjectName: nullable.NewNullableWithValue("renamed")})
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if got.ProjectName != "renamed" {
		t.Fatalf("ProjectName = %q, want renamed", got.ProjectName)
	}
	if len(bodies) != 2 || bodies[0] != `{"project_name":"renamed"}` || bodies[1] != bodies[0] {
		t.Fatalf("replayed bodies = %q, want two identical JSON bodies", bodies)
	}
}

func TestValidatePathAllowsPercentEncodedSlashes(t *testing.T) {
	t.Parallel()
	var gotEscaped string
	c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotEscaped = r.URL.EscapedPath()
		_, _ = w.Write([]byte(`{"id":"a//b","organization_name":"acme","project_name":"demo"}`))
	})
	if _, err := c.GetProject(t.Context(), "a//b"); err != nil {
		t.Fatalf("GetProject with slashes: %v", err)
	}
	if gotEscaped != "/api/v1/projects/a%2F%2Fb/" {
		t.Fatalf("escaped path = %q, want /api/v1/projects/a%%2F%%2Fb/", gotEscaped)
	}
}

func TestChannelNotificationAndWebPushPreserveRecipients(t *testing.T) {
	t.Parallel()
	c := newServerClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[
			{"id":"ch-1","organization_id":"org-1","label":"In-app","active":true,"config":{"type":"notification","recipients":["u-1","u-2"]}},
			{"id":"ch-2","organization_id":"org-1","label":"Browser","active":true,"config":{"type":"web-push","recipients":["u-3"]}}
		]`))
	})
	channels, err := c.ListChannels(t.Context())
	if err != nil {
		t.Fatalf("ListChannels: %v", err)
	}
	if len(channels) != 2 {
		t.Fatalf("len(channels) = %d, want 2", len(channels))
	}
	if !reflect.DeepEqual(channels[0].Config.Recipients, []string{"u-1", "u-2"}) {
		t.Fatalf("notification recipients = %v, want [u-1 u-2]", channels[0].Config.Recipients)
	}
	if !reflect.DeepEqual(channels[1].Config.Recipients, []string{"u-3"}) {
		t.Fatalf("web_push recipients = %v, want [u-3]", channels[1].Config.Recipients)
	}
}

func TestChannelConfigRejectsTypedNilPointers(t *testing.T) {
	t.Parallel()
	var nilWebhook *WebhookConfig
	var nilEmail *EmailConfig
	for _, cfg := range []any{nilWebhook, nilEmail} {
		if _, err := channelCreateConfigToOpenAPI(cfg); err == nil {
			t.Errorf("channelCreateConfigToOpenAPI(%T) = nil error, want error", cfg)
		}
		if _, err := channelUpdateConfigToOpenAPI(cfg); err == nil {
			t.Errorf("channelUpdateConfigToOpenAPI(%T) = nil error, want error", cfg)
		}
	}
}

func TestListGatewayProvidersPagination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		pages     []string
		wantSlugs []string
		wantCalls int
	}{
		{
			name: "multi-page then null cursor",
			pages: []string{
				`{"providers":[{"id":"p1","slug":"openai","display_name":"OpenAI","provider_type":"openai","enabled":true}],"next_cursor":"c1"}`,
				`{"providers":[{"id":"p2","slug":"anthropic","display_name":"Anthropic","provider_type":"anthropic","enabled":true}],"next_cursor":null}`,
			},
			wantSlugs: []string{"openai", "anthropic"},
			wantCalls: 2,
		},
		{
			name: "empty string cursor stops",
			pages: []string{
				`{"providers":[{"id":"p1","slug":"openai","display_name":"OpenAI","provider_type":"openai","enabled":true}],"next_cursor":""}`,
			},
			wantSlugs: []string{"openai"},
			wantCalls: 1,
		},
		{
			name: "repeated cursor stops",
			pages: []string{
				`{"providers":[{"id":"p1","slug":"openai","display_name":"OpenAI","provider_type":"openai","enabled":true}],"next_cursor":"same"}`,
				`{"providers":[{"id":"p2","slug":"anthropic","display_name":"Anthropic","provider_type":"anthropic","enabled":true}],"next_cursor":"same"}`,
			},
			wantSlugs: []string{"openai", "anthropic"},
			wantCalls: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls >= len(tc.pages) {
					t.Fatalf("pagination did not terminate after %d calls", calls)
				}
				if calls == 1 && tc.wantCalls == 2 {
					if got := r.URL.Query().Get("cursor"); got == "" {
						t.Fatalf("second page missing cursor query param")
					}
				}
				_, _ = w.Write([]byte(tc.pages[calls]))
				calls++
			})
			got, err := c.ListGatewayProviders(t.Context())
			if err != nil {
				t.Fatalf("ListGatewayProviders: %v", err)
			}
			var slugs []string
			for _, p := range got {
				slugs = append(slugs, p.Slug)
			}
			if !reflect.DeepEqual(slugs, tc.wantSlugs) || calls != tc.wantCalls {
				t.Fatalf("slugs=%v calls=%d, want slugs=%v calls=%d", slugs, calls, tc.wantSlugs, tc.wantCalls)
			}
		})
	}
}
