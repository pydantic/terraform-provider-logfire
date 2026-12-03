// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewaySpendingLimitMaxUSD is the maximum spend limit, in whole US dollars,
// allowed for a gateway API key. It mirrors GATEWAY_SPENDING_LIMIT_MAX_USD in
// the backend's scope_claims module.
const GatewaySpendingLimitMaxUSD = 500_000_000

// Project-bound scopes. Keys carrying one of these must be scoped to a single
// project; they cannot be combined with all_projects. Mirrors
// OAuthScope.project_scoped in the backend.
var projectBoundScopes = map[string]struct{}{
	"project:gateway_proxy":    {},
	"project:read_otlp":        {},
	"project:write_otlp":       {},
	"project:write_sourcemaps": {},
}

// IsProjectBoundScope reports whether the scope requires a specific project_id.
func IsProjectBoundScope(scope string) bool {
	_, ok := projectBoundScopes[scope]
	return ok
}

type (
	OAuthScopeID       = openapi.OAuthScopeId
	GatewayProxyClaims = openapi.GatewayProxyClaims
	GatewayKeySettings = openapi.GatewayKeySettings
	ScopeClaims        = openapi.ScopeClaims
	APIKeyClaims       = openapi.APIKeyClaims
	APIKeyRead         = openapi.APIKeyRead
	APIKeyCreate       = openapi.APIKeyCreate
	APIKeyCreateOutput = openapi.APIKeyCreateOutput
	APIKeyUpdate       = openapi.APIKeyUpdate
)

// CreateAPIKey mints a delegated API key. Creation is not idempotent, so no
// automatic retry is attempted.
func (c *APIClient) CreateAPIKey(ctx context.Context, in APIKeyCreate) (*APIKeyCreateOutput, error) {
	return createOpenAPI[APIKeyCreateOutput](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateOrganizationApiKeyV1ApiKeysPostRequest(server, in)
	}, http.StatusCreated)
}

// ListAPIKeys returns the organization's API keys visible to the calling
// credential, including project-scoped keys. A 404 means the instance predates
// the unified API-keys API, so it maps to an upgrade hint rather than a bare
// API error.
func (c *APIClient) ListAPIKeys(ctx context.Context) ([]APIKeyRead, error) {
	items, err := listOpenAPI[APIKeyRead](ctx, c, openapi.NewListOrganizationApiKeysV1ApiKeysGetRequest)
	if err != nil {
		return nil, unavailableIfNotFound(
			err, http.MethodGet, apiPath("api-keys"), "v2026-06-09.01", "")
	}
	return items, nil
}

// GetAPIKey returns a single API key by ID via GET /api/v1/api-keys/{id}/.
// Instances predating v2026-12-03.01 only allow PATCH and DELETE on that path
// and return 405 Method Not Allowed, while instances predating v2026-06-09.01
// return FastAPI's generic missing-route 404. In both cases GetAPIKey falls
// back to ListAPIKeys (which translates a missing collection 404 into an
// EndpointUnavailableError), and latches legacy list mode once a 405 fallback
// succeeds.
func (c *APIClient) GetAPIKey(ctx context.Context, id string) (*APIKeyRead, error) {
	if err := validatePath(http.MethodGet, apiPath("api-keys", id)); err != nil {
		return nil, err
	}
	fallbackFrom405 := false
	if !c.shared.legacyAPIKeyGet.Load() {
		key, err := callOpenAPI[APIKeyRead](ctx, c, func(server string) (*http.Request, error) {
			return openapi.NewGetOrganizationApiKeyV1ApiKeysApiKeyIdGetRequest(server, id)
		})
		if err == nil {
			return key, nil
		}
		var apiErr *APIError
		is405 := errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusMethodNotAllowed
		if !is405 && !isMissingRouteNotFound(err) {
			return nil, err
		}
		fallbackFrom405 = is405
	}
	keys, err := c.ListAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	if fallbackFrom405 {
		c.shared.legacyAPIKeyGet.Store(true)
	}
	for i := range keys {
		if keys[i].Id == id {
			return &keys[i], nil
		}
	}
	return nil, &APIError{
		StatusCode: http.StatusNotFound,
		Message:    "API key not found",
	}
}

// UpdateAPIKey patches an API key's name, description, and/or claims.
func (c *APIClient) UpdateAPIKey(ctx context.Context, id string, in APIKeyUpdate) (*APIKeyRead, error) {
	return callOpenAPI[APIKeyRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateOrganizationApiKeyV1ApiKeysApiKeyIdPatchRequest(server, id, in)
	})
}

// DeleteAPIKey revokes (soft-deletes) an API key. The key stops
// authenticating immediately.
func (c *APIClient) DeleteAPIKey(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewRevokeOrganizationApiKeyV1ApiKeysApiKeyIdDeleteRequest(server, id)
	})
}
