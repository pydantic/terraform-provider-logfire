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
type GatewayGuardrailConnectionAuthRead struct {
	Type string `json:"type"`
}

// GatewayGuardrailConnectionRead is the token-free public guardrail connection representation.
type GatewayGuardrailConnectionRead struct {
	ID             string                             `json:"id"`
	Name           string                             `json:"name"`
	Provider       string                             `json:"provider"`
	BaseURL        string                             `json:"base_url"`
	Auth           GatewayGuardrailConnectionAuthRead `json:"auth"`
	TimeoutMS      int64                              `json:"timeout_ms"`
	Enabled        bool                               `json:"enabled"`
	GuardrailCount int64                              `json:"guardrail_count"`
	CreatedAt      string                             `json:"created_at"`
	UpdatedAt      string                             `json:"updated_at"`
}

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

func gatewayGuardrailConnectionReadFromOpenAPI(c openapi.PublicGuardrailConnectionRead) GatewayGuardrailConnectionRead {
	return GatewayGuardrailConnectionRead{
		ID:       c.Id,
		Name:     c.Name,
		Provider: string(c.Provider),
		BaseURL:  c.BaseUrl,
		Auth: GatewayGuardrailConnectionAuthRead{
			Type: string(c.Auth.Type),
		},
		TimeoutMS:      int64(c.TimeoutMs),
		Enabled:        c.Enabled,
		GuardrailCount: int64(c.GuardrailCount),
		CreatedAt:      c.CreatedAt,
		UpdatedAt:      c.UpdatedAt,
	}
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
	auth, err := guardrailConnectionCreateAuthToOpenAPI(in.Auth)
	if err != nil {
		return nil, err
	}
	timeoutMS := int(in.TimeoutMS)
	enabled := in.Enabled
	body := openapi.GuardrailConnectionCreate{
		Name:      in.Name,
		Provider:  openapi.GuardrailConnectionCreateProvider(in.Provider),
		BaseUrl:   in.BaseURL,
		Auth:      auth,
		TimeoutMs: &timeoutMS,
		Enabled:   &enabled,
	}
	out, err := createOpenAPI[openapi.PublicGuardrailConnectionRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayGuardrailConnectionV1GatewayGuardrailConnectionsPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, unavailableIfNotFound(redactSecrets(err, in.Auth.Token), http.MethodPost, gatewayGuardrailConnectionsPath, gatewayGuardrailsMinimumRelease, "")
	}
	read := gatewayGuardrailConnectionReadFromOpenAPI(*out)
	return &read, nil
}

func (c *APIClient) GetGatewayGuardrailConnection(ctx context.Context, id string) (*GatewayGuardrailConnectionRead, error) {
	out, err := callOpenAPI[openapi.PublicGuardrailConnectionRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read := gatewayGuardrailConnectionReadFromOpenAPI(*out)
	return &read, nil
}

// FindGatewayGuardrailConnectionByName returns the organization's connection with the given name.
func (c *APIClient) FindGatewayGuardrailConnectionByName(ctx context.Context, name string) (*GatewayGuardrailConnectionRead, error) {
	limit := 1
	params := &openapi.ListGatewayGuardrailConnectionsV1GatewayGuardrailConnectionsGetParams{
		Name:  &name,
		Limit: &limit,
	}
	out, err := findGatewayGuardrailByName(ctx, c, gatewayGuardrailConnectionsPath, "Gateway guardrail connection", name,
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayGuardrailConnectionsV1GatewayGuardrailConnectionsGetRequest(server, params)
		},
		func(p *openapi.PublicGuardrailConnectionsPage) []openapi.PublicGuardrailConnectionRead {
			return p.Connections
		})
	if err != nil {
		return nil, err
	}
	read := gatewayGuardrailConnectionReadFromOpenAPI(*out)
	return &read, nil
}

// UpdateGatewayGuardrailConnection patches a connection. Logfire tests an
// enabled connection again when its address, authentication, timeout, or state
// changes. A patch without a token makes Logfire test with the stored token.
// So the caller passes the tokens that it knows as storedTokens, and the
// client removes them and the token of the patch from an error.
func (c *APIClient) UpdateGatewayGuardrailConnection(ctx context.Context, id string, in GatewayGuardrailConnectionUpdate, storedTokens ...*string) (*GatewayGuardrailConnectionRead, error) {
	body := openapi.GuardrailConnectionUpdate{
		Name:    in.Name,
		BaseUrl: in.BaseURL,
		Enabled: in.Enabled,
	}
	if in.TimeoutMS != nil {
		ms := int(*in.TimeoutMS)
		body.TimeoutMs = &ms
	}
	if in.Auth != nil {
		auth, err := guardrailConnectionUpdateAuthToOpenAPI(*in.Auth)
		if err != nil {
			return nil, err
		}
		body.Auth = &auth
		storedTokens = append(storedTokens, in.Auth.Token)
	}
	out, err := callOpenAPI[openapi.PublicGuardrailConnectionRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdPatchRequest(server, id, body)
	})
	if err != nil {
		return nil, redactSecrets(err, storedTokens...)
	}
	read := gatewayGuardrailConnectionReadFromOpenAPI(*out)
	return &read, nil
}

// DeleteGatewayGuardrailConnection idempotently deletes a connection. Logfire
// refuses with a 409 while a guardrail uses the connection.
func (c *APIClient) DeleteGatewayGuardrailConnection(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayGuardrailConnectionV1GatewayGuardrailConnectionsConnectionIdDeleteRequest(server, id)
	})
}
