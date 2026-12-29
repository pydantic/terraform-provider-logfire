// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oapi-codegen/nullable"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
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
				Transport: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					gotPaths = append(gotPaths, req.URL.Path)
					gotAuths = append(gotAuths, req.Header.Get("Authorization"))
					if req.URL.Path == "/api/v1/projects/" {
						return stubResponse(req, http.StatusOK, `[]`), nil
					}
					return stubResponse(req, http.StatusOK, `[`+testOrgReadJSON(testClientOrgID, "acme")+`]`), nil
				})),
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
			next: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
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
				return stubResponse(req, http.StatusOK, testProjectReadJSON(testClientProjectID, "acme", "renamed")), nil
			})),
		},
	})
	if err != nil {
		t.Fatalf("NewAPIClient: %v", err)
	}
	got, err := c.UpdateProject(t.Context(), testClientProjectID, ProjectUpdate{ProjectName: nullable.NewNullableWithValue("renamed")})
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
	// Deliberately sends non-UUID "a//b" to test percent-encoded slash handling in validatePath.
	c := newRawServerClient(t, func(w http.ResponseWriter, r *http.Request) {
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
	const (
		u1        = "018f45c0-3cab-7b2f-a8f7-8a0b55a70101"
		u2        = "018f45c0-3cab-7b2f-a8f7-8a0b55a70102"
		u3        = "018f45c0-3cab-7b2f-a8f7-8a0b55a70103"
		installID = "018f45c0-3cab-7b2f-a8f7-8a0b55a70104"
	)
	c := newServerClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"id":"018f45c0-3cab-7b2f-a8f7-8a0b55a700a1","organization_id":"` + testClientOrgID + `","label":"In-app","active":true,"created_at":"2026-01-01T00:00:00Z","updated_at":null,"created_by_name":null,"updated_by_name":null,"config":{"type":"notification","recipients":["` + u1 + `","` + u2 + `"]}},
			{"id":"018f45c0-3cab-7b2f-a8f7-8a0b55a700a2","organization_id":"` + testClientOrgID + `","label":"Browser","active":true,"created_at":"2026-01-01T00:00:00Z","updated_at":null,"created_by_name":null,"updated_by_name":null,"config":{"type":"web-push","recipients":["` + u3 + `"]}},
			{"id":"018f45c0-3cab-7b2f-a8f7-8a0b55a700a3","organization_id":"` + testClientOrgID + `","label":"Teams","active":true,"created_at":"2026-01-01T00:00:00Z","updated_at":null,"created_by_name":null,"updated_by_name":null,"config":{"type":"teams-integration","install_id":"` + installID + `","channel_id":"19:abc@thread.tacv2"}}
		]`))
	})
	channels, err := c.ListChannels(t.Context())
	if err != nil {
		t.Fatalf("ListChannels: %v", err)
	}
	if len(channels) != 3 {
		t.Fatalf("len(channels) = %d, want 3", len(channels))
	}
	if !reflect.DeepEqual(channels[0].Config.Recipients, []string{u1, u2}) {
		t.Fatalf("notification recipients = %v, want [%s %s]", channels[0].Config.Recipients, u1, u2)
	}
	if !reflect.DeepEqual(channels[1].Config.Recipients, []string{u3}) {
		t.Fatalf("web_push recipients = %v, want [%s]", channels[1].Config.Recipients, u3)
	}
	if channels[2].Config.Type != "teams-integration" || derefString(channels[2].Config.InstallID) != installID || derefString(channels[2].Config.ChannelID) != "19:abc@thread.tacv2" {
		t.Fatalf("teams config = %+v, want type=teams-integration install_id=%s channel_id=19:abc@thread.tacv2", channels[2].Config, installID)
	}
}

func TestListAlertsDecodesAlertWithTagsAndTeamsChannel(t *testing.T) {
	t.Parallel()
	const (
		alertID   = "018f45c0-3cab-7b2f-a8f7-8a0b55a70201"
		channelID = "018f45c0-3cab-7b2f-a8f7-8a0b55a70202"
		installID = "018f45c0-3cab-7b2f-a8f7-8a0b55a70203"
	)

	t.Run("current v2026-12-29 AlertWithTags and teams-integration channel", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" {
				t.Errorf("unexpected query params %q on ListAlerts", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{
				"id":"` + alertID + `",
				"organization_id":"` + testClientOrgID + `",
				"project_id":"` + testClientProjectID + `",
				"created_at":"2026-01-01T00:00:00Z",
				"updated_at":null,
				"created_by_name":null,
				"updated_by_name":null,
				"name":"high-errors",
				"description":null,
				"query":"select 1",
				"time_window":"PT5M",
				"frequency":"PT1M",
				"watermark":"PT10S",
				"environments":[],
				"channels":[{
					"id":"` + channelID + `",
					"organization_id":"` + testClientOrgID + `",
					"label":"Teams",
					"active":true,
					"created_at":"2026-01-01T00:00:00Z",
					"updated_at":null,
					"created_by_name":null,
					"updated_by_name":null,
					"schedule_id":null,
					"config":{"type":"teams-integration","install_id":"` + installID + `","channel_id":"19:abc@thread.tacv2"}
				}],
				"channel_assignments":[{"channel_id":"` + channelID + `","schedule_id":null}],
				"notify_when":"has_matches",
				"active":true,
				"snoozed_until":null,
				"suppression":null,
				"last_run":null,
				"has_matches":false,
				"fired":false,
				"has_errors":false,
				"result_length":0,
				"result":null,
				"tags":["prod","critical"]
			}]`))
		})
		alerts, err := c.ListAlerts(t.Context(), testClientProjectID)
		if err != nil {
			t.Fatalf("ListAlerts: %v", err)
		}
		if len(alerts) != 1 || alerts[0].ID != alertID || alerts[0].Name != "high-errors" {
			t.Fatalf("alerts = %+v, want 1 alert id=%s", alerts, alertID)
		}
		if len(alerts[0].Channels) != 1 || alerts[0].Channels[0].Config.Type != "teams-integration" || derefString(alerts[0].Channels[0].Config.InstallID) != installID {
			t.Fatalf("alert channels = %+v, want teams-integration install_id=%s", alerts[0].Channels, installID)
		}
	})

	t.Run("older backend omitting tags still decodes", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{
				"id":"` + alertID + `",
				"organization_id":"` + testClientOrgID + `",
				"project_id":"` + testClientProjectID + `",
				"created_at":"2026-01-01T00:00:00Z",
				"updated_at":null,
				"created_by_name":null,
				"updated_by_name":null,
				"name":"legacy-alert",
				"description":null,
				"query":"select 1",
				"time_window":"PT5M",
				"frequency":"PT1M",
				"watermark":"PT10S",
				"environments":[],
				"channels":[],
				"channel_assignments":[],
				"notify_when":"has_matches",
				"active":true,
				"snoozed_until":null,
				"suppression":null,
				"last_run":null,
				"has_matches":false,
				"fired":false,
				"has_errors":false,
				"result_length":0,
				"result":null
			}]`))
		}, openapitest.SkipResponse(func(_ *http.Request, resp *http.Response) bool {
			return resp.StatusCode == http.StatusOK
		}))
		alerts, err := c.ListAlerts(t.Context(), testClientProjectID)
		if err != nil {
			t.Fatalf("ListAlerts older backend: %v", err)
		}
		if len(alerts) != 1 || alerts[0].Name != "legacy-alert" {
			t.Fatalf("alerts = %+v, want legacy-alert", alerts)
		}
	})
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
	const (
		p1 = "018f45c0-3cab-7b2f-a8f7-8a0b55a70071"
		p2 = "018f45c0-3cab-7b2f-a8f7-8a0b55a70072"
		p3 = "018f45c0-3cab-7b2f-a8f7-8a0b55a70073"
	)
	for _, tc := range []struct {
		name      string
		pages     []string
		wantSlugs []string
		wantCalls int
	}{
		{
			name: "multi-page then null cursor",
			pages: []string{
				`{"providers":[{"id":"` + p1 + `","slug":"openai","provider":{"vendor":"openai"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"c1"}`,
				`{"providers":[{"id":"` + p2 + `","slug":"anthropic","provider":{"vendor":"anthropic"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":null}`,
			},
			wantSlugs: []string{"openai", "anthropic"},
			wantCalls: 2,
		},
		{
			name: "empty string cursor stops",
			pages: []string{
				`{"providers":[{"id":"` + p1 + `","slug":"openai","provider":{"vendor":"openai"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":""}`,
			},
			wantSlugs: []string{"openai"},
			wantCalls: 1,
		},
		{
			name: "repeated cursor stops",
			pages: []string{
				`{"providers":[{"id":"` + p1 + `","slug":"openai","provider":{"vendor":"openai"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"same"}`,
				`{"providers":[{"id":"` + p2 + `","slug":"anthropic","provider":{"vendor":"anthropic"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"same"}`,
			},
			wantSlugs: []string{"openai", "anthropic"},
			wantCalls: 2,
		},
		{
			name: "multi-page cycle stops",
			pages: []string{
				`{"providers":[{"id":"` + p1 + `","slug":"openai","provider":{"vendor":"openai"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"c1"}`,
				`{"providers":[{"id":"` + p2 + `","slug":"anthropic","provider":{"vendor":"anthropic"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"c2"}`,
				`{"providers":[{"id":"` + p3 + `","slug":"google","provider":{"vendor":"google-gla"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"c1"}`,
			},
			wantSlugs: []string{"openai", "anthropic", "google"},
			wantCalls: 3,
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
				w.Header().Set("Content-Type", "application/json")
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

func TestUnionDecodeErrorsAndForwardCompat(t *testing.T) {
	t.Parallel()
	// Every subtest here intentionally returns either a schema-violating payload
	// or a future union discriminator not yet in openapi/api.json; requests are
	// still validated against OpenAPI.
	skipResp := openapitest.SkipResponse(func(_ *http.Request, resp *http.Response) bool {
		return resp.StatusCode == http.StatusOK
	})

	t.Run("malformed channel webhook returns error", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientChannelID + `","organization_id":"` + testClientOrgID + `","label":"wh","active":true,"created_at":"2026-01-01T00:00:00Z","config":{"type":"webhook","format":"auto","url":123}}`))
		}, skipResp)
		if got, err := c.GetChannel(t.Context(), testClientChannelID); err == nil {
			t.Fatalf("GetChannel succeeded with %+v, want error", got)
		}
	})

	t.Run("unknown channel discriminator falls back cleanly", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientChannelID + `","organization_id":"` + testClientOrgID + `","label":"future","active":true,"created_at":"2026-01-01T00:00:00Z","config":{"type":"future-channel"}}`))
		}, skipResp)
		got, err := c.GetChannel(t.Context(), testClientChannelID)
		if err != nil {
			t.Fatalf("GetChannel future variant: %v", err)
		}
		if got.Config.Type != "future-channel" {
			t.Fatalf("Config.Type = %q, want future-channel", got.Config.Type)
		}
	})

	t.Run("malformed guardrail target returns error", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientGuardrailID + `","name":"rule","pattern":"x","flags":"","targets":[{"target":{"type":"endpoint","endpoint_slug":123},"action":"block"}],"sample_messages":[],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
		}, skipResp)
		if got, err := c.GetGatewayRegexGuardrail(t.Context(), testClientGuardrailID); err == nil {
			t.Fatalf("GetGatewayRegexGuardrail succeeded with %+v, want error", got)
		}
	})

	t.Run("missing guardrail target discriminator returns error", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientGuardrailID + `","name":"rule","pattern":"x","flags":"","targets":[{"target":{},"action":"block"}],"sample_messages":[],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
		}, skipResp)
		if got, err := c.GetGatewayRegexGuardrail(t.Context(), testClientGuardrailID); err == nil {
			t.Fatalf("GetGatewayRegexGuardrail succeeded with %+v, want error", got)
		}
	})

	t.Run("malformed gateway provider returns error", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientProviderID + `","slug":"b","provider":{"vendor":"bedrock","config":"not-an-object"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}`))
		}, skipResp)
		if got, err := c.GetGatewayProvider(t.Context(), testClientProviderID); err == nil {
			t.Fatalf("GetGatewayProvider succeeded with %+v, want error", got)
		}
	})

	t.Run("unknown gateway provider with malformed config returns error", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientProviderID + `","slug":"f","provider":{"vendor":"future-vendor","config":"not-an-object"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}`))
		}, skipResp)
		if got, err := c.GetGatewayProvider(t.Context(), testClientProviderID); err == nil {
			t.Fatalf("GetGatewayProvider succeeded with %+v, want error", got)
		}
	})

	t.Run("unknown gateway provider falls back cleanly", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientProviderID + `","slug":"f","provider":{"vendor":"future-vendor"},"pricing":{"required":false},"created_at":"2026-01-01T00:00:00Z"}`))
		}, skipResp)
		got, err := c.GetGatewayProvider(t.Context(), testClientProviderID)
		if err != nil {
			t.Fatalf("GetGatewayProvider future vendor: %v", err)
		}
		if got.Provider.Vendor != "future-vendor" {
			t.Fatalf("Vendor = %q, want future-vendor", got.Provider.Vendor)
		}
	})
}

func TestSloOpenAPIWireFormat(t *testing.T) {
	t.Parallel()
	const sloWithoutAlertsJSON = `{"id":"` + testClientSloID + `","project_id":"` + testClientProjectID + `","scope_kind":"service","scope_value":"api","name":"latency","description":null,"source":"metrics","metric_aggregation":"histogram_threshold","total_query":"true","bad_query":"","threshold":"500","comparison":"less_than","target_percent":"99.9","rolling_window":"P28D","environments":[],"created_at":"2026-12-01T00:00:00Z","updated_at":null,"created_by_name":null,"updated_by_name":null,"current_sli_percent":null,"budget_remaining_percent":null,"last_checked_at":null,"predicate_version":1}`
	const sloWithAlertsJSON = `{"id":"` + testClientSloID + `","project_id":"` + testClientProjectID + `","scope_kind":"service","scope_value":"api","name":"latency","description":null,"source":"metrics","metric_aggregation":"histogram_threshold","total_query":"true","bad_query":"","threshold":"500","comparison":"less_than","target_percent":"99.9","rolling_window":"P28D","environments":[],"created_at":"2026-12-01T00:00:00Z","updated_at":null,"created_by_name":null,"updated_by_name":null,"current_sli_percent":null,"budget_remaining_percent":null,"last_checked_at":null,"predicate_version":1,"alerts":{"fast":{"alert_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a700b1","severity":"page","viable":true,"channel_assignments":[]},"medium":{"alert_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a700b2","severity":"page","viable":true,"channel_assignments":[]},"slow":{"alert_id":"018f45c0-3cab-7b2f-a8f7-8a0b55a700b3","severity":"ticket","viable":true,"channel_assignments":[]}}}`
	var createBody map[string]any
	var patchBodies []map[string]any
	var gotGet, gotList, gotDelete bool
	c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/projects/"+testClientProjectID+"/slos/":
			if err := json.NewDecoder(r.Body).Decode(&createBody); err != nil {
				t.Fatal(err)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(sloWithoutAlertsJSON))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/projects/"+testClientProjectID+"/slos/"+testClientSloID+"/":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			patchBodies = append(patchBodies, body)
			_, _ = w.Write([]byte(sloWithAlertsJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/"+testClientProjectID+"/slos/"+testClientSloID+"/":
			gotGet = true
			_, _ = w.Write([]byte(sloWithAlertsJSON))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/"+testClientProjectID+"/slos/":
			gotList = true
			_, _ = w.Write([]byte(`[` + sloWithAlertsJSON + `]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/projects/"+testClientProjectID+"/slos/"+testClientSloID+"/":
			gotDelete = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}, openapitest.SkipResponse(func(r *http.Request, resp *http.Response) bool {
		// POST intentionally omits `alerts` to test older-backend compatibility; PATCH/GET/List/DELETE stay validated.
		return r.Method == http.MethodPost && resp.StatusCode == http.StatusCreated
	}))

	source := "metrics"
	agg := "histogram_threshold"
	threshold := "500"
	cmp := "less_than"
	created, err := c.CreateSlo(t.Context(), testClientProjectID, SloCreate{
		ScopeKind:            "service",
		ScopeValue:           "api",
		Name:                 "latency",
		Source:               &source,
		MetricAggregation:    &agg,
		TotalQuery:           "true",
		Threshold:            &threshold,
		Comparison:           &cmp,
		TargetPercent:        "99.9",
		RollingWindowSeconds: 86400 * 28,
		Environments:         []string{},
		Alerts: &SloAlertsDelivery{
			Fast: &SloTierDelivery{ChannelAssignments: nil},
		},
	})
	if err != nil {
		t.Fatalf("CreateSlo: %v", err)
	}
	// Missing `alerts` in JSON must stay nil for older-backend compatibility.
	if created.Alerts != nil {
		t.Fatalf("Alerts = %+v, want nil when omitted by server", created.Alerts)
	}
	if createBody["target_percent"] != "99.9" || createBody["threshold"] != "500" || createBody["comparison"] != "less_than" {
		t.Fatalf("unexpected createBody: %v", createBody)
	}
	if _, present := createBody["bad_query"]; present {
		t.Fatalf("bad_query should be omitted on histogram_threshold create, got %v", createBody["bad_query"])
	}
	if _, present := createBody["environments"]; present {
		t.Fatalf("empty environments should be omitted on create, got %v", createBody["environments"])
	}
	alertsObj, ok := createBody["alerts"].(map[string]any)
	if !ok {
		t.Fatalf("alerts should be an object, got %#v", createBody["alerts"])
	}
	fastTier, ok := alertsObj["fast"].(map[string]any)
	if !ok {
		t.Fatalf("alerts.fast should be an object, got %#v", alertsObj["fast"])
	}
	if assigns, ok := fastTier["channel_assignments"].([]any); !ok || len(assigns) != 0 {
		t.Fatalf("nil channel_assignments should serialize as [], got %#v", fastTier["channel_assignments"])
	}

	target := "99.5"
	if _, err := c.UpdateSlo(t.Context(), testClientProjectID, testClientSloID, SloUpdate{
		TargetPercent: &target,
		Threshold:     NullableFieldNull[string](),
		Comparison:    NullableFieldNull[string](),
	}); err != nil {
		t.Fatalf("UpdateSlo null clear: %v", err)
	}
	if thr, ok := patchBodies[0]["threshold"]; !ok || thr != nil {
		t.Fatalf("threshold should be explicit null, got %v (present=%v)", thr, ok)
	}
	if cmpVal, ok := patchBodies[0]["comparison"]; !ok || cmpVal != nil {
		t.Fatalf("comparison should be explicit null, got %v (present=%v)", cmpVal, ok)
	}
	if _, present := patchBodies[0]["description"]; present {
		t.Fatalf("unset description should be omitted, got %v", patchBodies[0]["description"])
	}

	emptyDesc := ""
	emptyEnvs := []string{}
	if _, err := c.UpdateSlo(t.Context(), testClientProjectID, testClientSloID, SloUpdate{
		Description:  &emptyDesc,
		Environments: &emptyEnvs,
		Threshold:    NullableFieldValue("250"),
		Comparison:   NullableFieldValue("greater_than"),
	}); err != nil {
		t.Fatalf("UpdateSlo set values: %v", err)
	}
	if patchBodies[1]["description"] != "" || patchBodies[1]["threshold"] != "250" || patchBodies[1]["comparison"] != "greater_than" {
		t.Fatalf("unexpected set patchBody: %v", patchBodies[1])
	}
	if envs, ok := patchBodies[1]["environments"].([]any); !ok || len(envs) != 0 {
		t.Fatalf("empty environments pointer should serialize as [], got %#v", patchBodies[1]["environments"])
	}

	if _, err := c.UpdateSlo(t.Context(), testClientProjectID, testClientSloID, SloUpdate{}); err != nil {
		t.Fatalf("UpdateSlo unset: %v", err)
	}
	if len(patchBodies[2]) != 0 {
		t.Fatalf("empty SloUpdate should marshal to {}, got %v", patchBodies[2])
	}

	if got, err := c.GetSlo(t.Context(), testClientProjectID, testClientSloID); err != nil || got.ID != testClientSloID || !gotGet {
		t.Fatalf("GetSlo: got=%+v err=%v hit=%v", got, err, gotGet)
	}
	if list, err := c.ListSlos(t.Context(), testClientProjectID); err != nil || len(list) != 1 || !gotList {
		t.Fatalf("ListSlos: list=%+v err=%v hit=%v", list, err, gotList)
	}
	if err := c.DeleteSlo(t.Context(), testClientProjectID, testClientSloID); err != nil || !gotDelete {
		t.Fatalf("DeleteSlo: err=%v hit=%v", err, gotDelete)
	}
}

func TestOpenAPIClientAuthOrgRefreshAndErrors(t *testing.T) {
	t.Parallel()

	var exchanges atomic.Int32
	var puts atomic.Int32
	var gotAuths []string
	var gotBodies []string
	var gotCustomHeader string

	c, err := NewAPIClient("https://example.invalid", "admin-secret", &http.Client{
		Transport: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == tokenExchangePath {
				n := exchanges.Add(1)
				if req.Header.Get("Authorization") != "" {
					t.Errorf("token exchange must not send Authorization header")
				}
				return stubResponse(req, http.StatusOK, `{"access_token":"org-tok-`+string('0'+n)+`","token_type":"Bearer","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","expires_in":900,"scope":"organization:read organization:write"}`), nil
			}
			gotCustomHeader = req.Header.Get("X-Custom")
			gotAuths = append(gotAuths, req.Header.Get("Authorization"))
			raw, _ := io.ReadAll(req.Body)
			gotBodies = append(gotBodies, string(raw))
			if puts.Add(1) == 1 {
				return stubResponse(req, http.StatusUnauthorized, `{"detail":"expired"}`), nil
			}
			return stubResponse(req, http.StatusOK, testProjectReadJSON(testClientProjectID, "acme", "renamed")), nil
		})),
	}, WithAdditionalHeaders(http.Header{"X-Custom": []string{"yes"}}))
	if err != nil {
		t.Fatalf("NewAPIClient: %v", err)
	}

	rawResp, err := c.ForOrganization("acme").OpenAPI().UpdateProjectV1ProjectsProjectIdPut(
		t.Context(),
		testClientProjectID,
		openapi.ProjectUpdate{ProjectName: nullable.NewNullableWithValue("renamed")},
	)
	got, err := DecodeOpenAPIResponse[openapi.ProjectRead](
		t.Context(), http.MethodPut, "/api/v1/projects/{project_id}/", rawResp, err, http.StatusOK)
	if err != nil {
		t.Fatalf("DecodeOpenAPIResponse: %v", err)
	}
	if got.ProjectName != "renamed" {
		t.Fatalf("ProjectName = %q, want renamed", got.ProjectName)
	}
	if gotCustomHeader != "yes" {
		t.Fatalf("X-Custom = %q, want yes", gotCustomHeader)
	}
	if !reflect.DeepEqual(gotAuths, []string{"Bearer org-tok-1", "Bearer org-tok-2"}) {
		t.Fatalf("auth headers = %v, want refresh from org-tok-1 to org-tok-2", gotAuths)
	}
	if len(gotBodies) != 2 || gotBodies[0] != `{"project_name":"renamed"}` || gotBodies[1] != gotBodies[0] {
		t.Fatalf("replayed bodies = %q, want identical bodies on 401 refresh", gotBodies)
	}

	// Empty path param must be refused by apiTransport before reaching the server.
	if resp, err := c.OpenAPI().GetProjectInfoV1ProjectsProjectIdGet(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "resource ID is missing") {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("empty ID err = %v, want missing resource ID error", err)
	}

	// CheckOpenAPIResponse redacts context secrets and maps missing-route 404s using route_versions.json.
	secret := "super-secret-value"
	errCtx := WithRedactedSecrets(t.Context(), &secret)
	err422 := CheckOpenAPIResponse(
		errCtx,
		http.MethodPost,
		"/api/v1/gateway/providers/",
		&http.Response{
			StatusCode: http.StatusUnprocessableEntity,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"detail":"invalid credential super-secret-value"}`)),
		},
		nil,
		http.StatusCreated,
	)
	if err422 == nil || strings.Contains(err422.Error(), secret) || !strings.Contains(err422.Error(), "<redacted>") {
		t.Fatalf("err422 = %v, want secret redacted", err422)
	}

	err404 := CheckOpenAPIResponse(
		t.Context(),
		http.MethodGet,
		"/api/v1/gateway/providers/",
		&http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Logfire-Version": []string{"v2026-07-01.01"}},
			Body:       io.NopCloser(strings.NewReader(`{"detail":"Not Found"}`)),
		},
		nil,
		http.StatusOK,
	)
	var unavailable *EndpointUnavailableError
	if !errors.As(err404, &unavailable) {
		t.Fatalf("err404 = %T (%v), want *EndpointUnavailableError", err404, err404)
	}
	if unavailable.MinimumRelease != "v2026-08-12.01" || unavailable.MinimumChart != "logfire-0.13.40" || unavailable.BackendVersion != "v2026-07-01.01" {
		t.Fatalf("unavailable = %+v, want v2026-08-12.01 / logfire-0.13.40 / v2026-07-01.01", unavailable)
	}
}

func TestRetryingTransportPostDefaultsAndOptIn(t *testing.T) {
	t.Parallel()

	t.Run("plain POST does not retry 503", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		c, err := NewAPIClient("https://example.invalid", "tok", &http.Client{
			Transport: &retryingTransport{
				maxAttempts: 3,
				next: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					attempts++
					resp := stubResponse(req, http.StatusServiceUnavailable, "")
					resp.Header.Set("Retry-After", "0")
					return resp, nil
				})),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.doJSON(t.Context(), http.MethodPost, "/api/v1/projects/", map[string]string{"project_name": "proj"}, nil, http.StatusCreated); err == nil {
			t.Fatal("expected 503 error")
		}
		if attempts != 1 {
			t.Fatalf("plain POST attempts = %d, want 1", attempts)
		}
	})

	t.Run("idempotent POST retries 503 when opted in", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		c, err := NewAPIClient("https://example.invalid", "tok", &http.Client{
			Transport: &retryingTransport{
				maxAttempts: 3,
				next: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					attempts++
					if attempts == 1 {
						resp := stubResponse(req, http.StatusServiceUnavailable, "")
						resp.Header.Set("Retry-After", "0")
						return resp, nil
					}
					return stubResponse(req, http.StatusNoContent, ""), nil
				})),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.RevokeFrontendApplicationToken(t.Context(), testClientProjectID, testClientAppID, testClientTokenID1); err != nil {
			t.Fatalf("RevokeFrontendApplicationToken: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("idempotent POST attempts = %d, want 2", attempts)
		}
	})
}

func TestChannelMutationsRedactSecretsInErrors(t *testing.T) {
	t.Parallel()
	const (
		webhookURL = "https://hooks.example.com/services/T000/B000/SUPERSECRETWEBHOOK"
		opsKey     = "opsgenie-secret-key-12345"
		pdKey      = "pagerduty-routing-secret-67890"
	)
	cases := []struct {
		name   string
		cfg    any
		secret string
	}{
		{"webhook value", WebhookConfig{ChannelConfigBase: ChannelConfigBase{Type: "webhook"}, Format: new("auto"), URL: new(webhookURL)}, webhookURL},
		{"webhook ptr", &WebhookConfig{ChannelConfigBase: ChannelConfigBase{Type: "webhook"}, Format: new("auto"), URL: new(webhookURL)}, webhookURL},
		{"opsgenie value", OpsgenieConfig{ChannelConfigBase: ChannelConfigBase{Type: "opsgenie"}, AuthKey: new(opsKey)}, opsKey},
		{"opsgenie ptr", &OpsgenieConfig{ChannelConfigBase: ChannelConfigBase{Type: "opsgenie"}, AuthKey: new(opsKey)}, opsKey},
		{"pagerduty value", PagerdutyConfig{ChannelConfigBase: ChannelConfigBase{Type: "pagerduty"}, RoutingKey: new(pdKey)}, pdKey},
		{"pagerduty ptr", &PagerdutyConfig{ChannelConfigBase: ChannelConfigBase{Type: "pagerduty"}, RoutingKey: new(pdKey)}, pdKey},
		{"channel config value", ChannelConfig{Type: "webhook", Format: new("auto"), URL: new(webhookURL)}, webhookURL},
		{"channel config ptr", &ChannelConfig{Type: "opsgenie", AuthKey: new(opsKey)}, opsKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newServerClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"detail":"invalid credential ` + tc.secret + `"}`))
			})
			for _, op := range []struct {
				name string
				run  func() error
			}{
				{"CreateChannel", func() error {
					_, err := c.CreateChannel(t.Context(), ChannelCreate{Label: "ch", Config: tc.cfg})
					return err
				}},
				{"UpdateChannel", func() error {
					_, err := c.UpdateChannel(t.Context(), testClientChannelID, ChannelUpdate{Config: tc.cfg})
					return err
				}},
			} {
				err := op.run()
				if err == nil {
					t.Fatalf("%s unexpectedly succeeded", op.name)
				}
				if strings.Contains(err.Error(), tc.secret) {
					t.Fatalf("%s error leaked secret %q: %v", op.name, tc.secret, err)
				}
				if !strings.Contains(err.Error(), "<redacted>") {
					t.Fatalf("%s error missing <redacted> placeholder: %v", op.name, err)
				}
			}
		})
	}

	t.Run("nil pointer configs do not panic", func(t *testing.T) {
		t.Parallel()
		for _, cfg := range []any{(*WebhookConfig)(nil), (*OpsgenieConfig)(nil), (*PagerdutyConfig)(nil), (*ChannelConfig)(nil)} {
			if got := channelConfigSecrets(cfg); got != nil {
				t.Fatalf("channelConfigSecrets(%T(nil)) = %v, want nil", cfg, got)
			}
		}
	})
}

func TestDecodeOpenAPIResponseAndRouteHelpers(t *testing.T) {
	t.Parallel()
	type payload struct {
		ID string `json:"id"`
	}

	t.Run("decodes struct and slice across alternate accepted statuses", func(t *testing.T) {
		t.Parallel()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{"id":"p-2"}`)),
		}
		got, err := DecodeOpenAPIResponse[payload](t.Context(), http.MethodPost, "", resp, nil, http.StatusCreated, http.StatusOK)
		if err != nil || got == nil || got.ID != "p-2" {
			t.Fatalf("got=%+v err=%v, want id=p-2", got, err)
		}

		sliceResp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`[{"id":"a"},{"id":"b"}]`)),
		}
		items, err := DecodeOpenAPIResponse[[]payload](t.Context(), http.MethodGet, "", sliceResp, nil, http.StatusOK)
		if err != nil || items == nil || len(*items) != 2 || (*items)[1].ID != "b" {
			t.Fatalf("slice got=%+v err=%v, want 2 items", items, err)
		}
	})

	t.Run("preserves APIError on non-conforming 422 and empty 429 JSON responses and caps error body", func(t *testing.T) {
		t.Parallel()
		c := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/gateway/settings/":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"detail":"enabled is required"}`))
			case "/api/v1/projects/" + testClientProjectID + "/read-tokens/":
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(strings.Repeat("x", maxErrorBodySize+200)))
			}
		}, openapitest.SkipResponse(func(_ *http.Request, resp *http.Response) bool {
			// Intentionally returns empty body with application/json Content-Type on 429 and oversized non-JSON body on 500.
			return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusInternalServerError
		}))

		raw422, err := c.OpenAPI().UpdateGatewaySettingsV1GatewaySettingsPatch(t.Context(), openapi.GatewaySettingsPatchV1{Enabled: true})
		_, err = DecodeOpenAPIResponse[openapi.GatewaySettingsReadV1](t.Context(), http.MethodPatch, "/api/v1/gateway/settings/", raw422, err, http.StatusOK)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(apiErr.Message, "enabled is required") {
			t.Fatalf("422 err = %T (%v), want 422 *APIError preserving detail", err, err)
		}

		raw429, err := c.OpenAPI().ListReadTokensV1ProjectsProjectIdReadTokensGet(t.Context(), testClientProjectID)
		_, err = DecodeOpenAPIResponse[[]openapi.ReadTokenRead](t.Context(), http.MethodGet, "", raw429, err, http.StatusOK)
		if !IsRateLimitError(err) {
			t.Fatalf("429 err = %T (%v), want IsRateLimitError == true", err, err)
		}

		raw500, err := c.OpenAPI().GetCurrentOrganizationV1OrganizationGet(t.Context())
		_, err = DecodeOpenAPIResponse[openapi.OrganizationReadV1](t.Context(), http.MethodGet, "", raw500, err, http.StatusOK)
		if !errors.As(err, &apiErr) || !strings.HasSuffix(apiErr.Message, truncatedSuffix) {
			t.Fatalf("500 err = %T (%v), want truncated *APIError", err, err)
		}
	})

	t.Run("rejects nil response, empty body, and redacts invalid JSON decode errors", func(t *testing.T) {
		t.Parallel()
		if _, err := DecodeOpenAPIResponse[payload](t.Context(), http.MethodGet, "", nil, nil, http.StatusOK); err == nil || !strings.Contains(err.Error(), "empty HTTP response") {
			t.Fatalf("nil resp err = %v, want empty HTTP response", err)
		}
		emptyResp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("   ")),
		}
		if _, err := DecodeOpenAPIResponse[payload](t.Context(), http.MethodGet, "", emptyResp, nil, http.StatusOK); err == nil || !strings.Contains(err.Error(), "empty response body") {
			t.Fatalf("empty body err = %v, want empty response body", err)
		}
		secret := "bad-secret-token"
		secretCtx := WithRedactedSecrets(t.Context(), &secret)
		badJSONResp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("bad-secret-token")),
		}
		if _, err := DecodeOpenAPIResponse[payload](secretCtx, http.MethodGet, "", badJSONResp, nil, http.StatusOK); err == nil || !strings.Contains(err.Error(), "decode response") || strings.Contains(err.Error(), secret) {
			t.Fatalf("invalid json err = %v, want redacted decode response error", err)
		}
	})

	t.Run("UnavailableIfMissingRoute supports route_versions lookup and preserves domain 404", func(t *testing.T) {
		t.Parallel()
		notFound := &APIError{StatusCode: http.StatusNotFound, Message: `{"detail":"Not Found"}`}
		domain404 := &APIError{StatusCode: http.StatusNotFound, Message: `{"detail":"Organization not found"}`}

		var unavailable *EndpointUnavailableError
		if err := UnavailableIfMissingRoute(notFound, http.MethodGet, "/api/v1/gateway/spending-limits/projects/{project_id}/", "", ""); !errors.As(err, &unavailable) || unavailable.MinimumRelease != "v2026-10-16.01" {
			t.Fatalf("UnavailableIfMissingRoute lookup err = %T (%v), want v2026-10-16.01", err, err)
		}
		if err := UnavailableIfMissingRoute(notFound, http.MethodGet, "/api/v1/organization/", "v2026-11-27.01", ""); !errors.As(err, &unavailable) || unavailable.MinimumRelease != "v2026-11-27.01" {
			t.Fatalf("UnavailableIfMissingRoute explicit err = %T (%v), want v2026-11-27.01", err, err)
		}
		if err := UnavailableIfMissingRoute(domain404, http.MethodGet, "/api/v1/organization/", "v2026-11-27.01", ""); err != domain404 {
			t.Fatalf("UnavailableIfMissingRoute domain 404 = %T (%v), want unchanged domain404", err, err)
		}
	})
}
