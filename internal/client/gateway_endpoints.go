// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/oapi-codegen/nullable"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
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
// The generated docs read this constant. No code compares the value.
const GatewayEndpointRoutingMinimumRelease = "v2026-12-01.01"

// gatewayEndpointItemPath names the item route in error messages.
const gatewayEndpointItemPath = gatewayEndpointsPath + "{endpoint_id}/"

func gatewayEndpointProvidersToOpenAPI(providers []GatewayEndpointProvider) []openapi.GatewayEndpointProviderInput {
	if providers == nil {
		return nil
	}
	out := make([]openapi.GatewayEndpointProviderInput, len(providers))
	for i, p := range providers {
		active := p.Active
		priority := int(p.Priority)
		weight := p.Weight
		out[i] = openapi.GatewayEndpointProviderInput{
			ProviderId: p.ProviderID,
			Priority:   &priority,
			Weight:     &weight,
			Active:     &active,
		}
	}
	return out
}

func gatewayHealthToOpenAPI(h *GatewayRoutingHealth) nullable.Nullable[openapi.PublicGroupHealthInput] {
	if h == nil {
		return nil
	}
	return nullable.NewNullableWithValue(openapi.PublicGroupHealthInput{
		Enabled:            h.Enabled,
		DegradedErrorRate:  nullableFromOptionalPtr(h.DegradedErrorRate),
		UnhealthyErrorRate: nullableFromOptionalPtr(h.UnhealthyErrorRate),
		SlowLatencyRatio:   nullableFromOptionalPtr(h.SlowLatencyRatio),
	})
}

func gatewayHealthFromOpenAPI(n nullable.Nullable[openapi.PublicGroupHealth]) *GatewayRoutingHealth {
	h, err := n.Get()
	if err != nil {
		return nil
	}
	return &GatewayRoutingHealth{
		Enabled:            h.Enabled,
		DegradedErrorRate:  nullablePtr(h.DegradedErrorRate),
		UnhealthyErrorRate: nullablePtr(h.UnhealthyErrorRate),
		SlowLatencyRatio:   nullablePtr(h.SlowLatencyRatio),
	}
}

func gatewayCircuitBreakerToOpenAPI(cb *GatewayRoutingCircuitBreaker) nullable.Nullable[openapi.PublicGroupCircuitBreakerInput] {
	if cb == nil {
		return nil
	}
	return nullable.NewNullableWithValue(openapi.PublicGroupCircuitBreakerInput{
		Enabled:             cb.Enabled,
		ConsecutiveFailures: nullableOptionalInt(cb.ConsecutiveFailures),
		CooldownSeconds:     nullableOptionalInt(cb.CooldownSeconds),
	})
}

func gatewayCircuitBreakerFromOpenAPI(n nullable.Nullable[openapi.PublicGroupCircuitBreaker]) *GatewayRoutingCircuitBreaker {
	cb, err := n.Get()
	if err != nil {
		return nil
	}
	return &GatewayRoutingCircuitBreaker{
		Enabled:             cb.Enabled,
		ConsecutiveFailures: nullableInt64Ptr(cb.ConsecutiveFailures),
		CooldownSeconds:     nullableInt64Ptr(cb.CooldownSeconds),
	}
}

func gatewayRoutingToOpenAPI(r GatewayEndpointRouting) openapi.PublicSmartRoutingInput {
	exposeDecision := r.ExposeDecision
	out := openapi.PublicSmartRoutingInput{
		Strategy:       openapi.PublicSmartRoutingInputStrategy(r.Strategy),
		ExposeDecision: &exposeDecision,
		Default:        nullableFromOptionalPtr(r.Default),
	}
	if r.Groups != nil {
		groups := make(map[string]any, len(r.Groups))
		for name, g := range r.Groups {
			var targets []openapi.PublicRoutingTargetInput
			if g.Targets != nil {
				targets = make([]openapi.PublicRoutingTargetInput, len(g.Targets))
				for i, t := range g.Targets {
					targets[i] = openapi.PublicRoutingTargetInput{
						ProviderId: t.ProviderID,
						Model:      nullableFromOptionalPtr(t.Model),
					}
				}
			}
			groups[name] = openapi.PublicSmartRoutingGroupInput{
				Description:     nullableFromOptionalPtr(g.Description),
				Targets:         targets,
				Balance:         nullableOptionalEnum[openapi.PublicSmartRoutingGroupInputBalance](g.Balance),
				Health:          gatewayHealthToOpenAPI(g.Health),
				CircuitBreaker:  gatewayCircuitBreakerToOpenAPI(g.CircuitBreaker),
				SessionAffinity: nullableOptionalEnum[openapi.PublicSmartRoutingGroupInputSessionAffinity](g.SessionAffinity),
			}
		}
		out.Groups = groups
	}
	if len(r.Rules) > 0 {
		rules := make([]openapi.PublicSmartRoutingRuleInput, len(r.Rules))
		for i, rule := range r.Rules {
			rules[i] = openapi.PublicSmartRoutingRuleInput{
				Id:    rule.ID,
				When:  rule.When,
				Group: rule.Group,
			}
		}
		out.Rules = &rules
	}
	if r.GroupDefaults != nil {
		gd := r.GroupDefaults
		out.GroupDefaults = nullable.NewNullableWithValue(openapi.PublicGroupRoutingOptionsInput{
			Balance:         nullableOptionalEnum[openapi.PublicGroupRoutingOptionsInputBalance](gd.Balance),
			Health:          gatewayHealthToOpenAPI(gd.Health),
			CircuitBreaker:  gatewayCircuitBreakerToOpenAPI(gd.CircuitBreaker),
			SessionAffinity: nullableOptionalEnum[openapi.PublicGroupRoutingOptionsInputSessionAffinity](gd.SessionAffinity),
		})
	}
	return out
}

func gatewayRoutingFromOpenAPI(n nullable.Nullable[openapi.PublicSmartRouting]) *GatewayEndpointRouting {
	r, err := n.Get()
	if err != nil {
		return nil
	}
	out := &GatewayEndpointRouting{
		Strategy:       string(r.Strategy),
		ExposeDecision: r.ExposeDecision,
		Default:        nullablePtr(r.Default),
	}
	if r.Groups != nil {
		out.Groups = make(map[string]GatewayRoutingGroup, len(r.Groups))
		for name, g := range r.Groups {
			var targets []GatewayRoutingTarget
			if g.Targets != nil {
				targets = make([]GatewayRoutingTarget, len(g.Targets))
				for i, t := range g.Targets {
					targets[i] = GatewayRoutingTarget{
						ProviderID: t.ProviderId,
						Model:      nullablePtr(t.Model),
					}
				}
			}
			out.Groups[name] = GatewayRoutingGroup{
				Description: nullablePtr(g.Description),
				Targets:     targets,
				GatewayRoutingGroupOptions: GatewayRoutingGroupOptions{
					Balance:         nullableStringPtr(g.Balance),
					Health:          gatewayHealthFromOpenAPI(g.Health),
					CircuitBreaker:  gatewayCircuitBreakerFromOpenAPI(g.CircuitBreaker),
					SessionAffinity: nullableStringPtr(g.SessionAffinity),
				},
			}
		}
	}
	if r.Rules != nil {
		out.Rules = make([]GatewayRoutingRule, len(r.Rules))
		for i, rule := range r.Rules {
			out.Rules[i] = GatewayRoutingRule{
				ID:    rule.Id,
				When:  rule.When,
				Group: rule.Group,
			}
		}
	}
	if gd, err := r.GroupDefaults.Get(); err == nil {
		out.GroupDefaults = &GatewayRoutingGroupOptions{
			Balance:         nullableStringPtr(gd.Balance),
			Health:          gatewayHealthFromOpenAPI(gd.Health),
			CircuitBreaker:  gatewayCircuitBreakerFromOpenAPI(gd.CircuitBreaker),
			SessionAffinity: nullableStringPtr(gd.SessionAffinity),
		}
	}
	return out
}

func gatewayEndpointReadFromOpenAPI(e openapi.PublicGatewayEndpointRead) GatewayEndpointRead {
	var providers []GatewayEndpointProvider
	if e.Providers != nil {
		providers = make([]GatewayEndpointProvider, len(e.Providers))
		for i, p := range e.Providers {
			providers[i] = GatewayEndpointProvider{
				ProviderID: p.ProviderId,
				Priority:   int64(p.Priority),
				Weight:     p.Weight,
				Active:     p.Active,
			}
		}
	}
	return GatewayEndpointRead{
		ID:          e.Id,
		Slug:        e.Slug,
		Description: nullablePtr(e.Description),
		Providers:   providers,
		Routing:     gatewayRoutingFromOpenAPI(e.Routing),
		CreatedAt:   e.CreatedAt,
	}
}

// CreateGatewayEndpoint sends one create attempt because POST is not
// idempotent.
func (c *APIClient) CreateGatewayEndpoint(ctx context.Context, in GatewayEndpointCreate) (*GatewayEndpointRead, error) {
	body := openapi.GatewayEndpointCreate{
		Slug:        in.Slug,
		Description: nullableFromOptionalPtr(in.Description),
		Providers:   gatewayEndpointProvidersToOpenAPI(in.Providers),
	}
	if in.Routing != nil {
		body.Routing = nullable.NewNullableWithValue(gatewayRoutingToOpenAPI(*in.Routing))
	}
	out, err := createOpenAPI[openapi.PublicGatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayEndpointV1GatewayEndpointsPostRequest(server, body)
	}, http.StatusCreated)
	if in.Routing != nil && rejectsRoutingField(err) {
		return nil, &EndpointUnavailableError{
			Method:         http.MethodPost,
			Path:           gatewayEndpointsPath + " with routing",
			MinimumRelease: GatewayEndpointRoutingMinimumRelease,
			BackendVersion: BackendVersionFromError(err),
		}
	}
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPost,
			gatewayEndpointsPath, gatewayEndpointsMinimumRelease, "")
	}
	read := gatewayEndpointReadFromOpenAPI(*out)
	return &read, nil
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
	out, err := callOpenAPI[openapi.PublicGatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayEndpointV1GatewayEndpointsEndpointIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read := gatewayEndpointReadFromOpenAPI(*out)
	return &read, nil
}

// FindGatewayEndpointBySlug returns the organization's endpoint with the given
// slug.
func (c *APIClient) FindGatewayEndpointBySlug(ctx context.Context, slug string) (*GatewayEndpointRead, error) {
	limit := 1
	params := &openapi.ListGatewayEndpointsV1GatewayEndpointsGetParams{
		Slug:  &slug,
		Limit: &limit,
	}
	out, err := findOneOpenAPI(
		ctx, c,
		gatewayEndpointsPath, gatewayEndpointsMinimumRelease,
		fmt.Sprintf("Gateway endpoint with slug %q not found in the credential's organization", slug),
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayEndpointsV1GatewayEndpointsGetRequest(server, params)
		},
		func(p *openapi.PublicGatewayEndpointsPage) []openapi.PublicGatewayEndpointRead { return p.Endpoints },
	)
	if err != nil {
		return nil, err
	}
	read := gatewayEndpointReadFromOpenAPI(*out)
	return &read, nil
}

// UpdateGatewayEndpoint changes the endpoint description.
func (c *APIClient) UpdateGatewayEndpoint(ctx context.Context, id string, in GatewayEndpointUpdate) (*GatewayEndpointRead, error) {
	body := openapi.GatewayEndpointUpdate{
		Description: nullableFromClearedPtr(in.Description, identity[string]),
	}
	out, err := callOpenAPI[openapi.PublicGatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGatewayEndpointV1GatewayEndpointsEndpointIdPatchRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	read := gatewayEndpointReadFromOpenAPI(*out)
	return &read, nil
}

// GatewayEndpointProvidersReplace is the request body for replacing an
// endpoint's provider configuration.
type GatewayEndpointProvidersReplace struct {
	Providers []GatewayEndpointProvider `json:"providers"`
}

// ReplaceGatewayEndpointProviders atomically replaces the endpoint's provider
// configuration.
func (c *APIClient) ReplaceGatewayEndpointProviders(ctx context.Context, id string, providers []GatewayEndpointProvider) (*GatewayEndpointRead, error) {
	body := openapi.GatewayEndpointProvidersReplace{
		Providers: gatewayEndpointProvidersToOpenAPI(providers),
	}
	out, err := callOpenAPI[openapi.PublicGatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewReplaceGatewayEndpointProvidersV1GatewayEndpointsEndpointIdProvidersPutRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	read := gatewayEndpointReadFromOpenAPI(*out)
	return &read, nil
}

// ReplaceGatewayEndpoint stores the description, the providers and the
// routing policy in one transaction. An instance that predates the route
// answers 405, because the item path serves other methods.
func (c *APIClient) ReplaceGatewayEndpoint(ctx context.Context, id string, in GatewayEndpointReplace) (*GatewayEndpointRead, error) {
	body := openapi.GatewayEndpointReplace{
		Description: nullableFromClearedPtr(in.Description, identity[string]),
		Providers:   gatewayEndpointProvidersToOpenAPI(in.Providers),
		Routing:     nullableFromClearedPtr(in.Routing, gatewayRoutingToOpenAPI),
	}
	out, err := callOpenAPI[openapi.PublicGatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewReplaceGatewayEndpointV1GatewayEndpointsEndpointIdPutRequest(server, id, body)
	})
	if hasStatus(err, http.StatusMethodNotAllowed) {
		return nil, &EndpointUnavailableError{
			Method:         http.MethodPut,
			Path:           gatewayEndpointItemPath,
			MinimumRelease: GatewayEndpointRoutingMinimumRelease,
			BackendVersion: BackendVersionFromError(err),
		}
	}
	if err != nil {
		return nil, err
	}
	read := gatewayEndpointReadFromOpenAPI(*out)
	return &read, nil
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
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayEndpointV1GatewayEndpointsEndpointIdDeleteRequest(server, id)
	})
}
