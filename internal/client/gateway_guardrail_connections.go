// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

const gatewayGuardrailConnectionsPath = "/api/v1/gateway/guardrail-connections/"

// GatewayGuardrailConnectionAuth is the write form of connection authentication.
// The type is "none" or "bearer". Token is write-only.
type GatewayGuardrailConnectionAuth struct {
	Type  string  `json:"type"`
	Token *string `json:"token,omitempty"`
}

// GatewayGuardrailConnectionAuthRead is the read form of connection authentication. It has no token.
type GatewayGuardrailConnectionAuthRead = openapi.GuardrailConnectionAuthRead

// GatewayGuardrailConnectionRead is the token-free public guardrail connection representation.
type GatewayGuardrailConnectionRead = openapi.PublicGuardrailConnectionRead

// GatewayGuardrailConnectionCreate creates a connection to an external guardrail service.
type GatewayGuardrailConnectionCreate struct {
	Name      string                         `json:"name"`
	Provider  string                         `json:"provider"`
	BaseURL   string                         `json:"base_url"`
	Auth      GatewayGuardrailConnectionAuth `json:"auth"`
	TimeoutMS int64                          `json:"timeout_ms"`
	Enabled   bool                           `json:"enabled"`
}

// GatewayGuardrailConnectionUpdate changes only the fields it sets.
type GatewayGuardrailConnectionUpdate struct {
	Name      *string                         `json:"name,omitempty"`
	BaseURL   *string                         `json:"base_url,omitempty"`
	Auth      *GatewayGuardrailConnectionAuth `json:"auth,omitempty"`
	TimeoutMS *int64                          `json:"timeout_ms,omitempty"`
	Enabled   *bool                           `json:"enabled,omitempty"`
}

func guardrailConnectionCreateAuthToOpenAPI(a GatewayGuardrailConnectionAuth) (openapi.GuardrailConnectionCreate_Auth, error) {
	var out openapi.GuardrailConnectionCreate_Auth
	switch a.Type {
	case "none":
		return out, out.FromGuardrailConnectionNoAuth(openapi.GuardrailConnectionNoAuth{
			Type: openapi.GuardrailConnectionNoAuthType(a.Type),
		})
	case "bearer":
		return out, out.FromGuardrailConnectionBearerAuth(openapi.GuardrailConnectionBearerAuth{
			Type:  openapi.GuardrailConnectionBearerAuthType(a.Type),
			Token: a.Token,
		})
	default:
		raw, err := json.Marshal(a)
		if err != nil {
			return out, fmt.Errorf("marshal guardrail connection auth: %w", err)
		}
		return out, out.UnmarshalJSON(raw)
	}
}

func guardrailConnectionUpdateAuthToOpenAPI(a GatewayGuardrailConnectionAuth) (openapi.GuardrailConnectionUpdate_Auth, error) {
	var out openapi.GuardrailConnectionUpdate_Auth
	switch a.Type {
	case "none":
		return out, out.FromGuardrailConnectionNoAuth(openapi.GuardrailConnectionNoAuth{
			Type: openapi.GuardrailConnectionNoAuthType(a.Type),
		})
	case "bearer":
		return out, out.FromGuardrailConnectionBearerAuthUpdate(openapi.GuardrailConnectionBearerAuthUpdate{
			Type:  openapi.GuardrailConnectionBearerAuthUpdateType(a.Type),
			Token: a.Token,
		})
	default:
		raw, err := json.Marshal(a)
		if err != nil {
			return out, fmt.Errorf("marshal guardrail connection auth: %w", err)
		}
		return out, out.UnmarshalJSON(raw)
	}
}

// CreateGatewayGuardrailConnection sends one create attempt because POST is
// not idempotent. Logfire tests an enabled connection first and answers 422 if
// the test fails.
func (c *APIClient) CreateGatewayGuardrailConnection(ctx context.Context, in GatewayGuardrailConnectionCreate) (*GatewayGuardrailConnectionRead, error) {
	ctx = WithRedactedSecrets(ctx, in.Auth.Token)
	auth, err := guardrailConnectionCreateAuthToOpenAPI(in.Auth)
	if err != nil {
		return nil, redactError(ctx, err)
	}
	timeoutMS := in.TimeoutMS
	enabled := in.Enabled
	body := openapi.GuardrailConnectionCreate{
		Name:      in.Name,
		Provider:  openapi.GuardrailConnectionCreateProvider(in.Provider),
		BaseUrl:   in.BaseURL,
		Auth:      auth,
		TimeoutMs: &timeoutMS,
		Enabled:   &enabled,
	}
	out, err := createOpenAPI[GatewayGuardrailConnectionRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayGuardrailConnectionV1GatewayGuardrailConnectionsPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPost, gatewayGuardrailConnectionsPath, gatewayGuardrailsMinimumRelease, "")
	}
	return out, nil
}

func (c *APIClient) GetGatewayGuardrailConnection(ctx context.Context, id string) (*GatewayGuardrailConnectionRead, error) {
	return callOpenAPI[GatewayGuardrailConnectionRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdGetRequest(server, id)
	})
}

// FindGatewayGuardrailConnectionByName returns the organization's connection with the given name.
func (c *APIClient) FindGatewayGuardrailConnectionByName(ctx context.Context, name string) (*GatewayGuardrailConnectionRead, error) {
	limit := int64(1)
	params := &openapi.ListGatewayGuardrailConnectionsV1GatewayGuardrailConnectionsGetParams{
		Name:  &name,
		Limit: &limit,
	}
	return findGatewayGuardrailByName(ctx, c, gatewayGuardrailConnectionsPath, "Gateway guardrail connection", name,
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayGuardrailConnectionsV1GatewayGuardrailConnectionsGetRequest(server, params)
		},
		func(p *openapi.PublicGuardrailConnectionsPage) []GatewayGuardrailConnectionRead {
			return p.Connections
		})
}

// UpdateGatewayGuardrailConnection patches a connection. Logfire tests an
// enabled connection again when its address, authentication, timeout, or state
// changes. A patch without a token makes Logfire test with the stored token.
// So the caller passes the tokens that it knows as storedTokens, and the
// client removes them and the token of the patch from an error.
func (c *APIClient) UpdateGatewayGuardrailConnection(ctx context.Context, id string, in GatewayGuardrailConnectionUpdate, storedTokens ...*string) (*GatewayGuardrailConnectionRead, error) {
	if in.Auth != nil {
		storedTokens = append(storedTokens, in.Auth.Token)
	}
	ctx = WithRedactedSecrets(ctx, storedTokens...)
	body := openapi.GuardrailConnectionUpdate{
		Name:      in.Name,
		BaseUrl:   in.BaseURL,
		TimeoutMs: in.TimeoutMS,
		Enabled:   in.Enabled,
	}
	if in.Auth != nil {
		auth, err := guardrailConnectionUpdateAuthToOpenAPI(*in.Auth)
		if err != nil {
			return nil, redactError(ctx, err)
		}
		body.Auth = &auth
	}
	return callOpenAPI[GatewayGuardrailConnectionRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdPatchRequest(server, id, body)
	})
}

// DeleteGatewayGuardrailConnection idempotently deletes a connection. Logfire
// refuses with a 409 while a guardrail uses the connection.
func (c *APIClient) DeleteGatewayGuardrailConnection(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdDeleteRequest(server, id)
	})
}
