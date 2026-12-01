// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetGatewaySettings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/organization/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"org-1","organization_name":"acme","gateway_enabled":true}`))
	}))
	defer server.Close()

	c, err := NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.GetGatewaySettings(context.Background())
	if err != nil {
		t.Fatalf("GetGatewaySettings: %v", err)
	}
	if !got.Enabled {
		t.Fatalf("Enabled = %v, want true", got.Enabled)
	}
}

func TestUpdateGatewaySettings(t *testing.T) {
	var seen map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/api/v1/gateway/settings/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(seen)
	}))
	defer server.Close()

	c, err := NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.UpdateGatewaySettings(context.Background(), GatewaySettings{Enabled: true})
	if err != nil {
		t.Fatalf("UpdateGatewaySettings: %v", err)
	}
	if !got.Enabled || seen["enabled"] != true || len(seen) != 1 {
		t.Fatalf("got=%+v body=%v, want enabled=true", got, seen)
	}
}

func TestUpdateGatewaySettingsThroughOrganizationExchange(t *testing.T) {
	var authHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/oauth/token":
			_, _ = w.Write([]byte(`{"access_token":"exchanged-org-token","expires_in":900}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/gateway/settings/":
			authHeader = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"enabled":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organization/":
			authHeader = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"id":"org-1","organization_name":"acme","gateway_enabled":true}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	base, err := NewAPIClient(server.URL, "admin-key", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	c := base.ForOrganization("acme")

	if _, err := c.UpdateGatewaySettings(context.Background(), GatewaySettings{Enabled: true}); err != nil {
		t.Fatalf("UpdateGatewaySettings: %v", err)
	}
	if authHeader != "Bearer exchanged-org-token" {
		t.Fatalf("PATCH Authorization = %q, want exchanged token", authHeader)
	}

	authHeader = ""
	got, err := c.GetGatewaySettings(context.Background())
	if err != nil {
		t.Fatalf("GetGatewaySettings: %v", err)
	}
	if !got.Enabled || authHeader != "Bearer exchanged-org-token" {
		t.Fatalf("GET got=%+v auth=%q, want enabled=true with exchanged token", got, authHeader)
	}
}

func TestGatewaySettingsUnavailableOnOlderLogfire(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Logfire-Version", "v2026-11-26.04")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
	}))
	defer server.Close()

	c, err := NewAPIClient(server.URL, "test-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.UpdateGatewaySettings(context.Background(), GatewaySettings{Enabled: true})
	var unavailable *EndpointUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("UpdateGatewaySettings err = %T (%v), want *EndpointUnavailableError", err, err)
	}
	if unavailable.MinimumRelease != "v2026-11-27.01" || !strings.Contains(err.Error(), "v2026-11-27.01") {
		t.Fatalf("unexpected unavailable error: %v", err)
	}

	_, err = c.GetGatewaySettings(context.Background())
	if !errors.As(err, &unavailable) {
		t.Fatalf("GetGatewaySettings err = %T (%v), want *EndpointUnavailableError", err, err)
	}
	if unavailable.MinimumRelease != "v2026-11-27.01" {
		t.Fatalf("GetGatewaySettings MinimumRelease = %q, want v2026-11-27.01", unavailable.MinimumRelease)
	}
}

func TestGatewaySettingsPreservesDomain404(t *testing.T) {
	for _, detail := range []string{"Organization not found", "Gateway feature not available"} {
		t.Run(detail, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"detail": detail})
			}))
			defer server.Close()

			c, err := NewAPIClient(server.URL, "test-token", server.Client())
			if err != nil {
				t.Fatal(err)
			}

			for _, call := range []struct {
				name string
				run  func() error
			}{
				{"get", func() error { _, err := c.GetGatewaySettings(context.Background()); return err }},
				{"update", func() error {
					_, err := c.UpdateGatewaySettings(context.Background(), GatewaySettings{Enabled: true})
					return err
				}},
			} {
				err := call.run()
				var unavailable *EndpointUnavailableError
				if errors.As(err, &unavailable) {
					t.Fatalf("%s returned EndpointUnavailableError for %q: %v", call.name, detail, err)
				}
				if !IsNotFoundError(err) {
					t.Fatalf("%s err = %v, want 404 APIError", call.name, err)
				}
			}
		})
	}
}

func TestGatewaySettingsErrors(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"AI Gateway requires a Growth or Enterprise plan"}`))
		}))
		defer server.Close()

		c, err := NewAPIClient(server.URL, "test-token", server.Client())
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.UpdateGatewaySettings(context.Background(), GatewaySettings{Enabled: true})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("err = %T (%v), want 403 *APIError", err, err)
		}
	})

	t.Run("unknown organization token exchange", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/oauth/token" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_target","error_description":"unknown organization: 'missing'"}`))
				return
			}
			t.Errorf("unexpected request after failed token exchange: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		base, err := NewAPIClient(server.URL, "admin-key", server.Client())
		if err != nil {
			t.Fatal(err)
		}
		c := base.ForOrganization("missing")
		_, err = c.UpdateGatewaySettings(context.Background(), GatewaySettings{Enabled: true})
		if !IsInvalidTargetError(err) {
			t.Fatalf("UpdateGatewaySettings err = %T (%v), want invalid_target", err, err)
		}
		_, err = c.GetGatewaySettings(context.Background())
		if !IsInvalidTargetError(err) {
			t.Fatalf("GetGatewaySettings err = %T (%v), want invalid_target", err, err)
		}
	})
}
