// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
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

type gatewayGuardrailConnectionsPage struct {
	Connections []GatewayGuardrailConnectionRead `json:"connections"`
}

// CreateGatewayGuardrailConnection sends one create attempt because POST is
// not idempotent. Logfire tests an enabled connection first and answers 422 if
// the test fails.
func (c *APIClient) CreateGatewayGuardrailConnection(ctx context.Context, in GatewayGuardrailConnectionCreate) (*GatewayGuardrailConnectionRead, error) {
	out, err := create[GatewayGuardrailConnectionRead](ctx, c, gatewayGuardrailConnectionsPath, in, http.StatusCreated)
	return out, unavailableIfNotFound(redactSecrets(err, in.Auth.Token), http.MethodPost, gatewayGuardrailConnectionsPath, gatewayGuardrailsMinimumRelease, "")
}

func (c *APIClient) GetGatewayGuardrailConnection(ctx context.Context, id string) (*GatewayGuardrailConnectionRead, error) {
	return request[GatewayGuardrailConnectionRead](ctx, c, http.MethodGet, apiPath("gateway", "guardrail-connections", id), nil)
}

// FindGatewayGuardrailConnectionByName returns the organization's connection with the given name.
func (c *APIClient) FindGatewayGuardrailConnectionByName(ctx context.Context, name string) (*GatewayGuardrailConnectionRead, error) {
	return findGatewayGuardrailByName(ctx, c, gatewayGuardrailConnectionsPath, "Gateway guardrail connection", name,
		func(p *gatewayGuardrailConnectionsPage) []GatewayGuardrailConnectionRead { return p.Connections })
}

// UpdateGatewayGuardrailConnection patches a connection. Logfire tests an
// enabled connection again when its address, authentication, timeout, or state
// changes. A patch without a token makes Logfire test with the stored token.
// So the caller passes the tokens that it knows as storedTokens, and the
// client removes them and the token of the patch from an error.
func (c *APIClient) UpdateGatewayGuardrailConnection(ctx context.Context, id string, in GatewayGuardrailConnectionUpdate, storedTokens ...*string) (*GatewayGuardrailConnectionRead, error) {
	out, err := request[GatewayGuardrailConnectionRead](ctx, c, http.MethodPatch, apiPath("gateway", "guardrail-connections", id), in)
	if in.Auth != nil {
		storedTokens = append(storedTokens, in.Auth.Token)
	}
	return out, redactSecrets(err, storedTokens...)
}

// DeleteGatewayGuardrailConnection idempotently deletes a connection. Logfire
// refuses with a 409 while a guardrail uses the connection.
func (c *APIClient) DeleteGatewayGuardrailConnection(ctx context.Context, id string) error {
	return c.remove(ctx, apiPath("gateway", "guardrail-connections", id))
}
