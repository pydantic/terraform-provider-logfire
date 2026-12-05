// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/oapi-codegen/nullable"
)

func decodeBody(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

const apiKeyListResponse = `[
  {"id":"11111111-1111-1111-1111-111111111111","organization_id":"22222222-2222-2222-2222-222222222222",
   "name":"otel","description":null,"scopes":["project:read_otlp","project:write_otlp"],
   "project_id":"33333333-3333-3333-3333-333333333333","project_name":"prod","all_projects":false,
   "created_by":null,"created_by_name":"Ada","created_at":"2026-01-01T00:00:00Z","last_used_at":null,
   "expires_at":null,"user_id":null,"active":true,"updated_at":null,"updated_by":null,"claims":{}},
  {"id":"44444444-4444-4444-4444-444444444444","organization_id":"22222222-2222-2222-2222-222222222222",
   "name":"gateway","description":"llm","scopes":["project:gateway_proxy"],
   "project_id":"33333333-3333-3333-3333-333333333333","project_name":"prod","all_projects":false,
   "created_by":null,"created_by_name":null,"created_at":"2026-01-02T00:00:00Z","last_used_at":null,
   "expires_at":null,"user_id":null,"active":true,"updated_at":null,"updated_by":null,
   "claims":{"project:gateway_proxy":{"spending_limit_daily":10,"spending_limit_weekly":null,
   "spending_limit_monthly":null,"spending_limit_total":null,"cache_enabled":true}}}
]`

func TestCreateAPIKeyRequest(t *testing.T) {
	t.Parallel()
	daily := 10
	cache := true
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		requireRequest(t, req, http.MethodPost, "/api/v1/api-keys/")
		body := decodeBody(t, req)
		if body["name"] != "otel" {
			t.Fatalf("name = %v", body["name"])
		}
		if scopes, ok := body["scopes"].([]any); !ok || len(scopes) != 1 || scopes[0] != "project:write_otlp" {
			t.Fatalf("scopes = %v", body["scopes"])
		}
		if body["project_id"] != "33333333-3333-3333-3333-333333333333" {
			t.Fatalf("project_id = %v", body["project_id"])
		}
		claims, ok := body["claims"].(map[string]any)
		if !ok {
			t.Fatalf("claims = %v", body["claims"])
		}
		proxy, ok := claims["project:gateway_proxy"].(map[string]any)
		if !ok || proxy["spending_limit_daily"] != float64(daily) || proxy["cache_enabled"] != cache {
			t.Fatalf("gateway claims = %v", claims)
		}
		return stubResponse(req, http.StatusCreated, `{"api_key": {"id":"11111111-1111-1111-1111-111111111111","organization_id":"22222222-2222-2222-2222-222222222222",
			"name":"otel","description":null,"scopes":["project:write_otlp"],"project_id":"33333333-3333-3333-3333-333333333333",
			"project_name":"prod","all_projects":false,"created_by":null,"created_by_name":null,
			"created_at":"2026-01-01T00:00:00Z","last_used_at":null,"expires_at":null,"user_id":null,
			"active":true,"updated_at":null,"updated_by":null,"claims":{}}, "token":"secret"}`), nil
	})
	expires := "2027-01-01T00:00:00Z"
	description := "ingest"
	projectID := "33333333-3333-3333-3333-333333333333"
	out, err := c.CreateAPIKey(context.Background(), APIKeyCreate{
		Name:        "otel",
		Scopes:      []OAuthScopeID{"project:write_otlp"},
		Description: nullable.NewNullableWithValue(description),
		Claims: &ScopeClaims{ProjectGatewayProxy: &GatewayProxyClaims{
			SpendingLimitDaily: nullable.NewNullableWithValue(int64(daily)),
			CacheEnabled:       nullable.NewNullableWithValue(cache),
		}},
		ProjectId: nullable.NewNullableWithValue(projectID),
		ExpiresAt: nullable.NewNullableWithValue(expires),
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Token != "secret" || out.ApiKey.Id != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("unexpected output: %+v", out)
	}
}

func TestCreateAPIKeyOmitsEmptyOptionals(t *testing.T) {
	t.Parallel()
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		body := decodeBody(t, req)
		for _, key := range []string{"description", "claims", "project_id", "expires_at"} {
			if _, present := body[key]; present {
				t.Fatalf("expected %q to be omitted, got %v", key, body[key])
			}
		}
		return stubResponse(req, http.StatusCreated, `{"api_key": {"id":"11111111-1111-1111-1111-111111111111","organization_id":"22222222-2222-2222-2222-222222222222","name":"mgmt","description":null,"scopes":["organization:read"],"project_id":null,"project_name":null,"all_projects":true,"created_by":null,"created_by_name":null,"created_at":"2026-01-01T00:00:00Z","last_used_at":null,"expires_at":null,"user_id":null,"active":true,"updated_at":null,"updated_by":null,"claims":{}}, "token":"secret"}`), nil
	})
	if _, err := c.CreateAPIKey(context.Background(), APIKeyCreate{Name: "mgmt", Scopes: []OAuthScopeID{"organization:read"}}); err != nil {
		t.Fatal(err)
	}
}

func TestGetAPIKey(t *testing.T) {
	t.Parallel()
	const keyID = "44444444-4444-4444-4444-444444444444"
	const missingID = "55555555-5555-5555-5555-555555555555"
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/v1/api-keys/" + keyID + "/":
			requireRequest(t, req, http.MethodGet, "/api/v1/api-keys/"+keyID+"/")
			return stubResponse(req, http.StatusOK, `{"id":"44444444-4444-4444-4444-444444444444","organization_id":"22222222-2222-2222-2222-222222222222",
   "name":"gateway","description":"llm","scopes":["project:gateway_proxy"],
   "project_id":"33333333-3333-3333-3333-333333333333","project_name":"prod","all_projects":false,
   "created_by":null,"created_by_name":null,"created_at":"2026-01-02T00:00:00Z","last_used_at":null,
   "expires_at":null,"user_id":null,"active":true,"updated_at":null,"updated_by":null,
   "claims":{"project:gateway_proxy":{"spending_limit_daily":10,"spending_limit_weekly":null,
   "spending_limit_monthly":null,"spending_limit_total":null,"cache_enabled":true}}}`), nil
		case "/api/v1/api-keys/" + missingID + "/":
			return stubResponse(req, http.StatusNotFound, `{"detail":"API key not found"}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})
	found, err := c.GetAPIKey(context.Background(), keyID)
	if err != nil {
		t.Fatal(err)
	}
	if found.Name != "gateway" || found.Claims == nil || found.Claims.ProjectGatewayProxy == nil || found.Claims.ProjectGatewayProxy.SpendingLimitDaily.MustGet() != 10 {
		t.Fatalf("unexpected key: %+v", found)
	}
	if _, err := c.GetAPIKey(context.Background(), missingID); !IsNotFoundError(err) {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

func TestGetAPIKeyFallsBackToListOn405(t *testing.T) {
	t.Parallel()
	getByIDCalls := 0
	listCalls := 0
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/v1/api-keys/" {
			listCalls++
			return stubResponse(req, http.StatusOK, apiKeyListResponse), nil
		}
		getByIDCalls++
		return stubResponse(req, http.StatusMethodNotAllowed, `{"detail":"Method Not Allowed"}`), nil
	})
	found, err := c.GetAPIKey(context.Background(), "44444444-4444-4444-4444-444444444444")
	if err != nil {
		t.Fatal(err)
	}
	if found.Name != "gateway" || found.Claims == nil || found.Claims.ProjectGatewayProxy == nil || found.Claims.ProjectGatewayProxy.SpendingLimitDaily.MustGet() != 10 {
		t.Fatalf("unexpected key: %+v", found)
	}
	// Second read skips GET /api/v1/api-keys/{id}/ once 405 was observed.
	if _, err := c.GetAPIKey(context.Background(), "missing"); !IsNotFoundError(err) {
		t.Fatalf("expected not-found error, got %v", err)
	}
	if getByIDCalls != 1 || listCalls != 2 {
		t.Fatalf("getByIDCalls=%d listCalls=%d, want 1 and 2", getByIDCalls, listCalls)
	}
	// Empty ID is still rejected before any network call even after latching 405.
	if _, err := c.GetAPIKey(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "the resource ID is missing") {
		t.Fatalf("empty id err = %v, want missing resource ID", err)
	}
	if listCalls != 2 {
		t.Fatalf("empty id sent a list request: listCalls=%d", listCalls)
	}
	// Derived ForOrganization clients share the instance-level fallback latch.
	if !c.ForOrganization("acme").shared.legacyAPIKeyGet.Load() {
		t.Fatalf("expected ForOrganization client to share legacyAPIKeyGet")
	}
}

func TestGetAPIKeyPreUnifiedAPIReturnsUnavailable(t *testing.T) {
	t.Parallel()
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		return stubResponse(req, http.StatusNotFound, `{"detail":"Not Found"}`), nil
	})
	_, err := c.GetAPIKey(context.Background(), "44444444-4444-4444-4444-444444444444")
	var unavail *EndpointUnavailableError
	if !errors.As(err, &unavail) {
		t.Fatalf("err = %T (%v), want *EndpointUnavailableError", err, err)
	}
}

func TestGetAPIKeyDoesNotLatch405WhenListFails(t *testing.T) {
	t.Parallel()
	getByIDCalls := 0
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/v1/api-keys/" {
			return stubResponse(req, http.StatusInternalServerError, `{"detail":"boom"}`), nil
		}
		getByIDCalls++
		return stubResponse(req, http.StatusMethodNotAllowed, `{"detail":"Method Not Allowed"}`), nil
	})
	if _, err := c.GetAPIKey(context.Background(), "11111111-1111-1111-1111-111111111111"); err == nil {
		t.Fatal("expected error from failing list fallback")
	}
	if _, err := c.GetAPIKey(context.Background(), "11111111-1111-1111-1111-111111111111"); err == nil {
		t.Fatal("expected error on second attempt")
	}
	if getByIDCalls != 2 {
		t.Fatalf("getByIDCalls = %d, want 2 (should not latch before fallback succeeds)", getByIDCalls)
	}
}

func TestUpdateAPIKeyRequest(t *testing.T) {
	t.Parallel()
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		requireRequest(t, req, http.MethodPatch, "/api/v1/api-keys/11111111-1111-1111-1111-111111111111/")
		body := decodeBody(t, req)
		if body["name"] != "renamed" {
			t.Fatalf("name = %v", body["name"])
		}
		if desc, present := body["description"]; !present || desc != nil {
			t.Fatalf("description should be explicit null, got %v (present=%v)", desc, present)
		}
		claims, ok := body["claims"].(map[string]any)
		if !ok {
			t.Fatalf("claims = %v", body["claims"])
		}
		proxy, ok := claims["project:gateway_proxy"].(map[string]any)
		if !ok || proxy["spending_limit_daily"] != nil || proxy["cache_enabled"] != false {
			t.Fatalf("gateway claims = %v", claims)
		}
		return stubResponse(req, http.StatusOK, `{"id":"11111111-1111-1111-1111-111111111111","organization_id":"22222222-2222-2222-2222-222222222222","name":"renamed",
			"description":null,"scopes":["project:write_otlp"],"project_id":"33333333-3333-3333-3333-333333333333","project_name":"prod",
			"all_projects":false,"created_by":null,"created_by_name":null,"created_at":"2026-01-01T00:00:00Z","last_used_at":null,
			"expires_at":null,"user_id":null,"active":true,"updated_at":null,"updated_by":null,"claims":{}}`), nil
	})
	renamed := "renamed"
	claims := ScopeClaims{ProjectGatewayProxy: &GatewayProxyClaims{
		SpendingLimitDaily: nullable.NewNullNullable[int64](),
		CacheEnabled:       nullable.NewNullableWithValue(false),
	}}
	out, err := c.UpdateAPIKey(context.Background(), "11111111-1111-1111-1111-111111111111", APIKeyUpdate{
		Name:        &renamed,
		Description: nullable.NewNullNullable[string](),
		Claims:      &claims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Name != "renamed" {
		t.Fatalf("unexpected output: %+v", out)
	}
}

func TestDeleteAPIKeyRequest(t *testing.T) {
	t.Parallel()
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		requireRequest(t, req, http.MethodDelete, "/api/v1/api-keys/11111111-1111-1111-1111-111111111111/")
		return stubResponse(req, http.StatusNoContent, ""), nil
	})
	if err := c.DeleteAPIKey(context.Background(), "11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
}

func TestAPIKeyUpdateOmitsUnsetFields(t *testing.T) {
	t.Parallel()
	marshal := func(update APIKeyUpdate) (map[string]any, []byte) {
		body, err := json.Marshal(update)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded, body
	}
	// A claims-only update must not send name/description at all: the backend
	// rejects explicit nulls there with 422.
	claims := ScopeClaims{ProjectGatewayProxy: &GatewayProxyClaims{
		CacheEnabled: nullable.NewNullableWithValue(true),
	}}
	decoded, body := marshal(APIKeyUpdate{Claims: &claims})
	if _, present := decoded["name"]; present {
		t.Fatalf("unset name must be omitted, got %s", body)
	}
	if _, present := decoded["description"]; present {
		t.Fatalf("unset description must be omitted, got %s", body)
	}
	// An explicit null description must still serialize as null (clear).
	decoded, body = marshal(APIKeyUpdate{Description: nullable.NewNullNullable[string]()})
	if v, present := decoded["description"]; !present || v != nil {
		t.Fatalf("cleared description must be explicit null, got %s", body)
	}
}
