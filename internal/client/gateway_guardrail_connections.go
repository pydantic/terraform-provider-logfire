// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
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

// redactSecrets removes write-only secrets from an error. An upstream error
// body can repeat the request, so a secret can appear in the API error text.
func redactSecrets(err error, secrets ...*string) error {
	if err == nil {
		return nil
	}
	var forms []string
	for _, secret := range secrets {
		if secret != nil && *secret != "" {
			forms = append(forms, secretForms(*secret)...)
		}
	}
	if len(forms) == 0 {
		return err
	}
	var apiError *APIError
	if errors.As(err, &apiError) {
		message := apiError.Message
		// The client cuts a long error body before this runs, so the body can
		// end in the first part of a secret.
		body, cut := strings.CutSuffix(message, truncatedSuffix)
		message = redactForms(body, forms, cut)
		if cut {
			message += truncatedSuffix
		}
		return &APIError{StatusCode: apiError.StatusCode, Message: message, BackendVersion: apiError.BackendVersion}
	}
	if text := err.Error(); redactForms(text, forms, false) != text {
		return errors.New(redactForms(text, forms, false))
	}
	return err
}

// secretForms returns the texts that an error body can hold for a secret: the
// secret itself, and the secret inside a JSON string. Python writes JSON
// without HTML escaping and Go writes it with HTML escaping, so both forms are
// in the list.
func secretForms(secret string) []string {
	forms := []string{secret}
	for _, escapeHTML := range []bool{false, true} {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(escapeHTML)
		_ = encoder.Encode(secret)
		// The encoder writes the string in quotes and then a newline. Only
		// these outer characters go, because the secret itself can end in a quote.
		quoted := bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))
		if form := string(quoted[1 : len(quoted)-1]); !slices.Contains(forms, form) {
			forms = append(forms, form)
		}
	}
	return forms
}

// redactForms replaces each run of text that is part of a form with one
// "<redacted>". If cut is true, the text ends where the client cut the body.
// The longest first part of a form that ends the text is then also redacted.
func redactForms(text string, forms []string, cut bool) string {
	hidden := make([]bool, len(text))
	for _, form := range forms {
		for start := 0; start < len(text); {
			i := strings.Index(text[start:], form)
			if i < 0 {
				break
			}
			for j := start + i; j < start+i+len(form); j++ {
				hidden[j] = true
			}
			// Occurrences can overlap, so the search goes on from the next byte.
			start += i + 1
		}
	}
	if cut {
		longest := 0
		for _, form := range forms {
			for n := len(form) - 1; n > longest; n-- {
				if strings.HasSuffix(text, form[:n]) {
					longest = n
					break
				}
			}
		}
		for j := len(text) - longest; j < len(text); j++ {
			hidden[j] = true
		}
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if !hidden[i] {
			out.WriteByte(text[i])
			continue
		}
		out.WriteString("<redacted>")
		for i+1 < len(text) && hidden[i+1] {
			i++
		}
	}
	return out.String()
}
