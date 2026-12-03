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

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type (
	GatewayEndpointProviderRead       = openapi.PublicGatewayEndpointProviderRead
	GatewayEndpointProviderInput      = openapi.GatewayEndpointProviderInput
	GatewayEndpointRead               = openapi.PublicGatewayEndpointRead
	GatewayEndpointCreate             = openapi.GatewayEndpointCreate
	GatewayEndpointReplace            = openapi.GatewayEndpointReplace
	GatewayEndpointUpdate             = openapi.GatewayEndpointUpdate
	GatewayEndpointProvidersReplace   = openapi.GatewayEndpointProvidersReplace
	GatewayEndpointsPage              = openapi.PublicGatewayEndpointsPage
	GatewayEndpointRouting            = openapi.PublicSmartRouting
	GatewayEndpointRoutingInput       = openapi.PublicSmartRoutingInput
	GatewayRoutingStrategyInput       = openapi.PublicSmartRoutingInputStrategy
	GatewayRoutingGroup               = openapi.PublicSmartRoutingGroup
	GatewayRoutingGroupInput          = openapi.PublicSmartRoutingGroupInput
	GatewayRoutingGroupBalanceInput   = openapi.PublicSmartRoutingGroupInputBalance
	GatewayRoutingGroupAffinityInput  = openapi.PublicSmartRoutingGroupInputSessionAffinity
	GatewayRoutingGroupOptions        = openapi.PublicGroupRoutingOptions
	GatewayRoutingGroupOptionsInput   = openapi.PublicGroupRoutingOptionsInput
	GatewayRoutingOptionsBalanceInput = openapi.PublicGroupRoutingOptionsInputBalance
	GatewayRoutingOptionsAffinityIn   = openapi.PublicGroupRoutingOptionsInputSessionAffinity
	GatewayRoutingTarget              = openapi.PublicRoutingTarget
	GatewayRoutingTargetInput         = openapi.PublicRoutingTargetInput
	GatewayRoutingRule                = openapi.PublicSmartRoutingRule
	GatewayRoutingRuleInput           = openapi.PublicSmartRoutingRuleInput
	GatewayRoutingHealth              = openapi.PublicGroupHealth
	GatewayRoutingHealthInput         = openapi.PublicGroupHealthInput
	GatewayRoutingCircuitBreaker      = openapi.PublicGroupCircuitBreaker
	GatewayRoutingCircuitBreakerInput = openapi.PublicGroupCircuitBreakerInput
)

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

// CreateGatewayEndpoint sends one create attempt because POST is not
// idempotent.
func (c *APIClient) CreateGatewayEndpoint(ctx context.Context, in GatewayEndpointCreate) (*GatewayEndpointRead, error) {
	out, err := createOpenAPI[GatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayEndpointV1GatewayEndpointsPostRequest(server, in)
	}, http.StatusCreated)
	if in.Routing.IsSpecified() && !in.Routing.IsNull() && rejectsRoutingField(err) {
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
	return out, nil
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
	return callOpenAPI[GatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayEndpointV1GatewayEndpointsEndpointIdGetRequest(server, id)
	})
}

// FindGatewayEndpointBySlug returns the organization's endpoint with the given
// slug.
func (c *APIClient) FindGatewayEndpointBySlug(ctx context.Context, slug string) (*GatewayEndpointRead, error) {
	limit := int64(1)
	params := &openapi.ListGatewayEndpointsV1GatewayEndpointsGetParams{
		Slug:  &slug,
		Limit: &limit,
	}
	return findOneOpenAPI(
		ctx, c,
		gatewayEndpointsPath, gatewayEndpointsMinimumRelease,
		fmt.Sprintf("Gateway endpoint with slug %q not found in the credential's organization", slug),
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayEndpointsV1GatewayEndpointsGetRequest(server, params)
		},
		func(p *GatewayEndpointsPage) []GatewayEndpointRead { return p.Endpoints },
	)
}

// UpdateGatewayEndpoint changes the endpoint description.
func (c *APIClient) UpdateGatewayEndpoint(ctx context.Context, id string, in GatewayEndpointUpdate) (*GatewayEndpointRead, error) {
	return callOpenAPI[GatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGatewayEndpointV1GatewayEndpointsEndpointIdPatchRequest(server, id, in)
	})
}

// ReplaceGatewayEndpointProviders atomically replaces the endpoint's provider
// configuration.
func (c *APIClient) ReplaceGatewayEndpointProviders(ctx context.Context, id string, providers []GatewayEndpointProviderInput) (*GatewayEndpointRead, error) {
	body := GatewayEndpointProvidersReplace{Providers: providers}
	return callOpenAPI[GatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewReplaceGatewayEndpointProvidersV1GatewayEndpointsEndpointIdProvidersPutRequest(server, id, body)
	})
}

// ReplaceGatewayEndpoint stores the description, the providers and the
// routing policy in one transaction. An instance that predates the route
// answers 405, because the item path serves other methods.
func (c *APIClient) ReplaceGatewayEndpoint(ctx context.Context, id string, in GatewayEndpointReplace) (*GatewayEndpointRead, error) {
	out, err := callOpenAPI[GatewayEndpointRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewReplaceGatewayEndpointV1GatewayEndpointsEndpointIdPutRequest(server, id, in)
	})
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
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayEndpointV1GatewayEndpointsEndpointIdDeleteRequest(server, id)
	})
}
