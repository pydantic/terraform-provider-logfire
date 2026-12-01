// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

type OrganizationLink struct {
	URL  string `json:"url"`
	Icon string `json:"icon"`
	Name string `json:"name"`
}

type OrganizationRead struct {
	ID                        string             `json:"id"`
	OrganizationName          string             `json:"organization_name"`
	SubscriptionPlan          *string            `json:"subscription_plan"`
	HasAdminPanel             bool               `json:"has_admin_panel"`
	CreatedAt                 string             `json:"created_at"`
	UpdatedAt                 string             `json:"updated_at"`
	OrganizationDisplayName   *string            `json:"organization_display_name"`
	GithubHandle              *string            `json:"github_handle"`
	Location                  *string            `json:"location"`
	Avatar                    *string            `json:"avatar"`
	Links                     []OrganizationLink `json:"links"`
	Description               *string            `json:"description"`
	SpendingCap               *int               `json:"spending_cap"`
	SpendingCapReachedAt      *string            `json:"spending_cap_reached_at"`
	PlanlessGracePeriodEndsAt *string            `json:"planless_grace_period_ends_at"`
	GatewayEnabled            bool               `json:"gateway_enabled"`
	AIEnabled                 bool               `json:"ai_enabled"`
}

type OrganizationCreate struct {
	OrganizationName        string             `json:"organization_name"`
	OrganizationDisplayName *string            `json:"organization_display_name,omitempty"`
	GithubHandle            *string            `json:"github_handle,omitempty"`
	Location                *string            `json:"location,omitempty"`
	Avatar                  *string            `json:"avatar,omitempty"`
	Links                   []OrganizationLink `json:"links,omitempty"`
	Description             *string            `json:"description,omitempty"`
}

type OrganizationUpdate struct {
	OrganizationName        *string             `json:"organization_name,omitempty"`
	OrganizationDisplayName *string             `json:"organization_display_name,omitempty"`
	GithubHandle            *string             `json:"github_handle,omitempty"`
	Location                *string             `json:"location,omitempty"`
	Avatar                  *string             `json:"avatar,omitempty"`
	Links                   *[]OrganizationLink `json:"links,omitempty"`
	Description             *string             `json:"description,omitempty"`
}

// instanceOrganizationsPath is the canonical home of the org create and list
// operations. The legacy /organizations/ variants are deprecated.
const instanceOrganizationsPath = "/api/v1/instance/organizations/"

func (c *APIClient) CreateOrganization(ctx context.Context, in OrganizationCreate) (*OrganizationRead, error) {
	return create[OrganizationRead](
		ctx, c, instanceOrganizationsPath, in, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) ListOrganizations(ctx context.Context) ([]OrganizationRead, error) {
	out, err := list[OrganizationRead](ctx, c, instanceOrganizationsPath)
	// On the instance organization collection a 404 can only mean that the
	// route is missing: it has no resource-id path segment and no 404 handler
	// branch.
	return out, unavailableIfNotFound(
		err, http.MethodGet, instanceOrganizationsPath, "v2026-06-03.01", "")
}
