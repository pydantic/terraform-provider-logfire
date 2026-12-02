// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewaySpendingLimitsRead holds one limit per window in whole US dollars.
type GatewaySpendingLimitsRead = openapi.GatewaySpendingLimitsRead

// GatewaySpendingLimitsPatch sets or clears each spending-limit window.
type GatewaySpendingLimitsPatch = openapi.GatewaySpendingLimitsPatch

const (
	gatewayOrganizationSpendingLimitsPath = "/api/v1/gateway/spending-limits/"
	gatewaySpendingLimitsMinimumRelease   = "v2026-10-16.01"
)

// GetGatewayOrganizationSpendingLimits reads the limits of the authenticated
// organization. That route has no 404 of its own, so a 404 means the instance
// predates the Gateway spending limits API.
func (c *APIClient) GetGatewayOrganizationSpendingLimits(ctx context.Context) (*GatewaySpendingLimitsRead, error) {
	out, err := callOpenAPI[GatewaySpendingLimitsRead](
		ctx, c, openapi.NewGetOrganizationSpendingLimitsV1GatewaySpendingLimitsGetRequest)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodGet,
			gatewayOrganizationSpendingLimitsPath,
			gatewaySpendingLimitsMinimumRelease, "")
	}
	return out, nil
}

// SetGatewayOrganizationSpendingLimits sends every window, so a null window
// removes that limit.
func (c *APIClient) SetGatewayOrganizationSpendingLimits(ctx context.Context, in GatewaySpendingLimitsPatch) (*GatewaySpendingLimitsRead, error) {
	out, err := callOpenAPI[GatewaySpendingLimitsRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateOrganizationSpendingLimitsV1GatewaySpendingLimitsPatchRequest(server, in)
	})
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPatch,
			gatewayOrganizationSpendingLimitsPath,
			gatewaySpendingLimitsMinimumRelease, "")
	}
	return out, nil
}

// GetGatewayProjectSpendingLimits reads the limits of one project.
func (c *APIClient) GetGatewayProjectSpendingLimits(ctx context.Context, projectID string) (*GatewaySpendingLimitsRead, error) {
	return callOpenAPI[GatewaySpendingLimitsRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdGetRequest(server, projectID)
	})
}

// SetGatewayProjectSpendingLimits sends every window, so a null window removes
// that limit.
func (c *APIClient) SetGatewayProjectSpendingLimits(ctx context.Context, projectID string, in GatewaySpendingLimitsPatch) (*GatewaySpendingLimitsRead, error) {
	return callOpenAPI[GatewaySpendingLimitsRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdPatchRequest(server, projectID, in)
	})
}

// GatewayProjectSpendingLimitsUnavailableError translates a 404 into an upgrade
// hint. Supported releases answer an unknown or inaccessible project with 403,
// so a 404 means the route is missing. The caller must still confirm that the
// project exists, because the error would otherwise blame the release for a
// deleted project.
func GatewayProjectSpendingLimitsUnavailableError(method string, err error) error {
	return unavailableIfNotFound(err, method,
		gatewayOrganizationSpendingLimitsPath+"projects/{project_id}/",
		gatewaySpendingLimitsMinimumRelease, "")
}
