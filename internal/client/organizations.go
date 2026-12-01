// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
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

func organizationLinksToOpenAPI(in []OrganizationLink) []openapi.OrganizationLink {
	out := make([]openapi.OrganizationLink, len(in))
	for i, l := range in {
		out[i] = openapi.OrganizationLink{Url: l.URL, Icon: l.Icon, Name: l.Name}
	}
	return out
}

func organizationReadFromOpenAPI(out openapi.OrganizationReadV1) OrganizationRead {
	var links []OrganizationLink
	if raw := nullablePtr(out.Links); raw != nil {
		links = make([]OrganizationLink, len(*raw))
		for i, l := range *raw {
			links[i] = OrganizationLink{URL: l.Url, Icon: l.Icon, Name: l.Name}
		}
	}
	var subPlan *string
	if sp := nullablePtr(out.SubscriptionPlan); sp != nil {
		s := string(*sp)
		subPlan = &s
	}
	return OrganizationRead{
		ID:                        out.Id,
		OrganizationName:          out.OrganizationName,
		SubscriptionPlan:          subPlan,
		HasAdminPanel:             out.HasAdminPanel,
		CreatedAt:                 out.CreatedAt,
		UpdatedAt:                 out.UpdatedAt,
		OrganizationDisplayName:   nullablePtr(out.OrganizationDisplayName),
		GithubHandle:              nullablePtr(out.GithubHandle),
		Location:                  nullablePtr(out.Location),
		Avatar:                    nullablePtr(out.Avatar),
		Links:                     links,
		Description:               nullablePtr(out.Description),
		SpendingCap:               nullablePtr(out.SpendingCap),
		SpendingCapReachedAt:      nullablePtr(out.SpendingCapReachedAt),
		PlanlessGracePeriodEndsAt: nullablePtr(out.PlanlessGracePeriodEndsAt),
		GatewayEnabled:            out.GatewayEnabled,
		AIEnabled:                 out.AiEnabled,
	}
}

// instanceOrganizationsPath is the canonical home of the org create and list
// operations. The legacy /organizations/ variants are deprecated.
const instanceOrganizationsPath = "/api/v1/instance/organizations/"

func (c *APIClient) CreateOrganization(ctx context.Context, in OrganizationCreate) (*OrganizationRead, error) {
	body := openapi.OrganizationCreate{
		OrganizationName:        in.OrganizationName,
		OrganizationDisplayName: in.OrganizationDisplayName,
		GithubHandle:            in.GithubHandle,
		Location:                in.Location,
		Avatar:                  in.Avatar,
		Description:             in.Description,
	}
	if in.Links != nil {
		links := organizationLinksToOpenAPI(in.Links)
		body.Links = &links
	}
	out, err := createOpenAPI[openapi.OrganizationReadV1](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateInstanceOrganizationV1InstanceOrganizationsPostRequest(server, body)
	}, http.StatusCreated, http.StatusOK)
	if err != nil {
		return nil, err
	}
	res := organizationReadFromOpenAPI(*out)
	return &res, nil
}

func (c *APIClient) ListOrganizations(ctx context.Context) ([]OrganizationRead, error) {
	items, err := listOpenAPI[openapi.OrganizationReadV1](ctx, c, openapi.NewListInstanceOrganizationsV1InstanceOrganizationsGetRequest)
	if err != nil {
		// On the instance organization collection a 404 can only mean that the
		// route is missing: it has no resource-id path segment and no 404 handler
		// branch.
		return nil, unavailableIfNotFound(
			err, http.MethodGet, instanceOrganizationsPath, "v2026-06-03.01", "")
	}
	out := make([]OrganizationRead, len(items))
	for i, item := range items {
		out[i] = organizationReadFromOpenAPI(item)
	}
	return out, nil
}

func (c *APIClient) getCurrentOrganization(ctx context.Context) (*OrganizationRead, error) {
	out, err := callOpenAPI[openapi.OrganizationReadV1](ctx, c, openapi.NewGetCurrentOrganizationV1OrganizationGetRequest)
	if err != nil {
		return nil, err
	}
	res := organizationReadFromOpenAPI(*out)
	return &res, nil
}

func (c *APIClient) updateCurrentOrganization(ctx context.Context, in OrganizationUpdate) (*OrganizationRead, error) {
	body := openapi.OrganizationUpdate{
		OrganizationName:        in.OrganizationName,
		OrganizationDisplayName: in.OrganizationDisplayName,
		GithubHandle:            in.GithubHandle,
		Location:                in.Location,
		Avatar:                  in.Avatar,
		Description:             in.Description,
	}
	if in.Links != nil {
		links := organizationLinksToOpenAPI(*in.Links)
		body.Links = &links
	}
	out, err := callOpenAPI[openapi.OrganizationReadV1](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateCurrentOrganizationV1OrganizationPutRequest(server, body)
	})
	if err != nil {
		return nil, err
	}
	res := organizationReadFromOpenAPI(*out)
	return &res, nil
}

func (c *APIClient) deleteCurrentOrganization(ctx context.Context) error {
	return c.execOpenAPI(ctx, openapi.NewDeleteCurrentOrganizationV1OrganizationDeleteRequest)
}
