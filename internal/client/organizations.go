// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type (
	OrganizationLink   = openapi.OrganizationLink
	OrganizationRead   = openapi.OrganizationReadV1
	OrganizationCreate = openapi.OrganizationCreate
	OrganizationUpdate = openapi.OrganizationUpdate
)

// instanceOrganizationsPath is the canonical home of the org create and list
// operations. The legacy /organizations/ variants are deprecated.
const instanceOrganizationsPath = "/api/v1/instance/organizations/"

func (c *APIClient) CreateOrganization(ctx context.Context, in OrganizationCreate) (*OrganizationRead, error) {
	return createOpenAPI[OrganizationRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateInstanceOrganizationV1InstanceOrganizationsPostRequest(server, in)
	}, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) ListOrganizations(ctx context.Context) ([]OrganizationRead, error) {
	items, err := listOpenAPI[OrganizationRead](ctx, c, openapi.NewListInstanceOrganizationsV1InstanceOrganizationsGetRequest)
	if err != nil {
		// On the instance organization collection a 404 can only mean that the
		// route is missing: it has no resource-id path segment and no 404 handler
		// branch.
		return nil, unavailableIfNotFound(
			err, http.MethodGet, instanceOrganizationsPath, "v2026-06-03.01", "")
	}
	return items, nil
}

func (c *APIClient) getCurrentOrganization(ctx context.Context) (*OrganizationRead, error) {
	return callOpenAPI[OrganizationRead](ctx, c, openapi.NewGetCurrentOrganizationV1OrganizationGetRequest)
}

func (c *APIClient) updateCurrentOrganization(ctx context.Context, in OrganizationUpdate) (*OrganizationRead, error) {
	return callOpenAPI[OrganizationRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateCurrentOrganizationV1OrganizationPutRequest(server, in)
	})
}

func (c *APIClient) deleteCurrentOrganization(ctx context.Context) error {
	return c.execOpenAPI(ctx, openapi.NewDeleteCurrentOrganizationV1OrganizationDeleteRequest)
}
