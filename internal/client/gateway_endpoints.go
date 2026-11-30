// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// GatewayEndpointProvider assigns a provider to an endpoint with its routing
// settings.
type GatewayEndpointProvider struct {
	ProviderID string  `json:"provider_id"`
	Priority   int64   `json:"priority"`
	Weight     float64 `json:"weight"`
	Active     bool    `json:"active"`
}

// GatewayEndpointRouting is the routing policy of an endpoint. The strategy
// selects the policy kind. Only `smart` exists today. The fields of one
// strategy are left out of the JSON when they are empty, so a body for one
// strategy never carries a field of the other.
type GatewayEndpointRouting struct {
	Strategy       string                         `json:"strategy"`
	Groups         map[string]GatewayRoutingGroup `json:"groups"`
	ExposeDecision bool                           `json:"expose_decision"`

	// Smart routing fields.
	Rules         []GatewayRoutingRule        `json:"rules,omitempty"`
	Default       *string                     `json:"default,omitempty"`
	GroupDefaults *GatewayRoutingGroupOptions `json:"group_defaults,omitempty"`
}

// GatewayRoutingGroupOptions are the Smart routing options of a group, or of
// every group through `group_defaults`. A nil option inherits from
// `group_defaults`, then from the platform.
type GatewayRoutingGroupOptions struct {
	Balance         *string                       `json:"balance,omitempty"`
	Health          *GatewayRoutingHealth         `json:"health,omitempty"`
	CircuitBreaker  *GatewayRoutingCircuitBreaker `json:"circuit_breaker,omitempty"`
	SessionAffinity *string                       `json:"session_affinity,omitempty"`
}

// GatewayRoutingGroup is an ordered fallback chain of targets.
type GatewayRoutingGroup struct {
	Description *string                `json:"description,omitempty"`
	Targets     []GatewayRoutingTarget `json:"targets"`
	GatewayRoutingGroupOptions
}

// GatewayRoutingTarget names an endpoint provider and, optionally, the model
// that the attempt sends. A nil model sends the caller's model.
type GatewayRoutingTarget struct {
	ProviderID string  `json:"provider_id"`
	Model      *string `json:"model,omitempty"`
}

// GatewayRoutingRule sends the requests that match a CEL expression to a group.
type GatewayRoutingRule struct {
	ID    string `json:"id"`
	When  string `json:"when"`
	Group string `json:"group"`
}

// GatewayRoutingHealth turns live health on or off. A nil threshold inherits.
type GatewayRoutingHealth struct {
	Enabled            bool     `json:"enabled"`
	DegradedErrorRate  *float64 `json:"degraded_error_rate,omitempty"`
	UnhealthyErrorRate *float64 `json:"unhealthy_error_rate,omitempty"`
	SlowLatencyRatio   *float64 `json:"slow_latency_ratio,omitempty"`
}

// GatewayRoutingCircuitBreaker turns the circuit breaker on or off. A nil
// number inherits.
type GatewayRoutingCircuitBreaker struct {
	Enabled             bool   `json:"enabled"`
	ConsecutiveFailures *int64 `json:"consecutive_failures,omitempty"`
	CooldownSeconds     *int64 `json:"cooldown_seconds,omitempty"`
}

// GatewayEndpointRead is the public endpoint representation. A nil routing
// means weighted routing by provider priority and weight. An instance that
// predates the routing API leaves the field out, which also reads as nil.
type GatewayEndpointRead struct {
	ID          string                    `json:"id"`
	Slug        string                    `json:"slug"`
	Description *string                   `json:"description"`
	Providers   []GatewayEndpointProvider `json:"providers"`
	Routing     *GatewayEndpointRouting   `json:"routing"`
	CreatedAt   string                    `json:"created_at"`
}

// GatewayEndpointCreate creates an endpoint with its complete provider
// configuration and its routing policy. A nil routing is left out of the body,
// so an instance that predates the routing API accepts it.
type GatewayEndpointCreate struct {
	Slug        string                    `json:"slug"`
	Description *string                   `json:"description,omitempty"`
	Providers   []GatewayEndpointProvider `json:"providers"`
	Routing     *GatewayEndpointRouting   `json:"routing,omitempty"`
}

// GatewayEndpointReplace is the complete desired state of an endpoint apart
// from its slug. A nil description clears it, and a nil routing removes the
// routing policy.
type GatewayEndpointReplace struct {
	Description *string                   `json:"description"`
	Providers   []GatewayEndpointProvider `json:"providers"`
	Routing     *GatewayEndpointRouting   `json:"routing"`
}

// GatewayEndpointUpdate sets the description; a nil description clears it.
type GatewayEndpointUpdate struct {
	Description *string `json:"description"`
}

// GatewayEndpointsPage is one page of the keyset-paginated endpoint list.
type GatewayEndpointsPage struct {
	Endpoints  []GatewayEndpointRead `json:"endpoints"`
	NextCursor *string               `json:"next_cursor"`
}

// gatewayEndpointsPath is the endpoint collection route. It has no 404 of its
// own, so a 404 from it means the instance predates the Gateway endpoints API.
const gatewayEndpointsPath = "/api/v1/gateway/endpoints/"

const gatewayEndpointsMinimumRelease = "v2026-10-29.02"

// GatewayEndpointRoutingMinimumRelease is the first release that reads and
// writes endpoint routing and serves PUT /api/v1/gateway/endpoints/{id}/.
//
// TODO(T2): replace the placeholder with the release tag of the backend
// routing API before the provider release. The generated docs read this
// constant. Also replace "vTODO" in the CHANGELOG entry and add the release
// floor to templates/index.md.tmpl. No code compares the value.
const GatewayEndpointRoutingMinimumRelease = "vTODO"

// gatewayEndpointItemPath names the item route in error messages.
const gatewayEndpointItemPath = gatewayEndpointsPath + "{endpoint_id}/"

// CreateGatewayEndpoint sends one create attempt because POST is not
// idempotent.
func (c *APIClient) CreateGatewayEndpoint(ctx context.Context, in GatewayEndpointCreate) (*GatewayEndpointRead, error) {
	out, err := create[GatewayEndpointRead](
		ctx, c, gatewayEndpointsPath, in, http.StatusCreated)
	if in.Routing != nil && rejectsRoutingField(err) {
		return nil, &EndpointUnavailableError{
			Method:         http.MethodPost,
			Path:           gatewayEndpointsPath + " with routing",
			MinimumRelease: GatewayEndpointRoutingMinimumRelease,
			BackendVersion: BackendVersionFromError(err),
		}
	}
	return out, unavailableIfNotFound(err, http.MethodPost,
		gatewayEndpointsPath, gatewayEndpointsMinimumRelease, "")
}

// rejectsRoutingField reports whether err is the 422 of an instance whose
// create body forbids the unknown field `routing`, so the instance predates
// the routing API.
func rejectsRoutingField(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) ||
		apiErr.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	var body struct {
		Detail json.RawMessage `json:"detail"`
		Errors json.RawMessage `json:"errors"`
	}
	if json.Unmarshal([]byte(apiErr.Message), &body) != nil {
		return false
	}
	for _, raw := range []json.RawMessage{body.Detail, body.Errors} {
		var items []struct {
			Type string `json:"type"`
			Loc  []any  `json:"loc"`
		}
		if json.Unmarshal(raw, &items) != nil {
			continue
		}
		for _, item := range items {
			if item.Type == "extra_forbidden" && len(item.Loc) == 2 &&
				item.Loc[0] == "body" && item.Loc[1] == "routing" {
				return true
			}
		}
	}
	return false
}

func (c *APIClient) GetGatewayEndpoint(ctx context.Context, id string) (*GatewayEndpointRead, error) {
	return request[GatewayEndpointRead](
		ctx, c, http.MethodGet, apiPath("gateway", "endpoints", id), nil)
}

// FindGatewayEndpointBySlug returns the organization's endpoint with the given
// slug.
func (c *APIClient) FindGatewayEndpointBySlug(ctx context.Context, slug string) (*GatewayEndpointRead, error) {
	query := url.Values{"slug": []string{slug}, "limit": []string{"1"}}
	page, err := request[GatewayEndpointsPage](ctx, c, http.MethodGet,
		gatewayEndpointsPath+"?"+query.Encode(), nil)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodGet,
			gatewayEndpointsPath, gatewayEndpointsMinimumRelease, "")
	}
	if len(page.Endpoints) == 0 {
		return nil, &APIError{
			StatusCode: http.StatusNotFound,
			Message:    fmt.Sprintf("Gateway endpoint with slug %q not found in the credential's organization", slug),
		}
	}
	return &page.Endpoints[0], nil
}

// UpdateGatewayEndpoint changes the endpoint description.
func (c *APIClient) UpdateGatewayEndpoint(ctx context.Context, id string, in GatewayEndpointUpdate) (*GatewayEndpointRead, error) {
	return request[GatewayEndpointRead](
		ctx, c, http.MethodPatch, apiPath("gateway", "endpoints", id), in)
}

// ReplaceGatewayEndpointProviders atomically replaces the endpoint's provider
// configuration.
func (c *APIClient) ReplaceGatewayEndpointProviders(ctx context.Context, id string, providers []GatewayEndpointProvider) (*GatewayEndpointRead, error) {
	return request[GatewayEndpointRead](ctx, c, http.MethodPut,
		apiPath("gateway", "endpoints", id, "providers"),
		map[string][]GatewayEndpointProvider{"providers": providers})
}

// ReplaceGatewayEndpoint stores the description, the providers and the
// routing policy in one transaction. An instance that predates the route
// answers 405, because the item path serves other methods.
func (c *APIClient) ReplaceGatewayEndpoint(ctx context.Context, id string, in GatewayEndpointReplace) (*GatewayEndpointRead, error) {
	out, err := request[GatewayEndpointRead](ctx, c, http.MethodPut,
		apiPath("gateway", "endpoints", id), in)
	if hasStatus(err, http.StatusMethodNotAllowed) {
		return nil, &EndpointUnavailableError{
			Method:         http.MethodPut,
			Path:           gatewayEndpointItemPath,
			MinimumRelease: GatewayEndpointRoutingMinimumRelease,
			BackendVersion: BackendVersionFromError(err),
		}
	}
	return out, err
}

// IsRoutingChangedError reports whether err is the 409 of a replace whose
// routing someone else changed while Logfire handled the request. Logfire then
// stored nothing, and the same apply succeeds after a refresh.
func IsRoutingChangedError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict &&
		strings.Contains(apiErr.Message, "changed during the request")
}

// DeleteGatewayEndpoint idempotently deletes an endpoint.
func (c *APIClient) DeleteGatewayEndpoint(ctx context.Context, id string) error {
	return c.remove(ctx, apiPath("gateway", "endpoints", id))
}
