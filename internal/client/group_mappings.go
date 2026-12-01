// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

const groupMappingsPath = "/api/v1/instance/group-mappings/"

const (
	// GroupMappingsStatusActive means the stored mapping is the one that
	// sign-in uses.
	GroupMappingsStatusActive = "active"
	// GroupMappingsStatusOverriddenByEnvironment means the Helm value
	// groupOrganizationMapping is set, so the stored mapping is not used and
	// the API refuses writes.
	GroupMappingsStatusOverriddenByEnvironment = "overridden_by_environment"
)

// The instance answers a route this old without api_mapping_status and
// without the 409 on write, so the provider cannot tell whether the Helm value
// overrides the API.
const (
	groupMappingsMinimumRelease = "v2026-07-22.02"
	groupMappingsMinimumChart   = "logfire-0.13.36"
)

type GroupMappingProjectRole struct {
	ProjectName string `json:"project_name"`
	Role        string `json:"role"`
}

type GroupMappingOrganizationRole struct {
	OrganizationName string                    `json:"organization_name"`
	Role             string                    `json:"role"`
	ProjectRoles     []GroupMappingProjectRole `json:"project_roles"`
}

type GroupMapping struct {
	GroupID           string                         `json:"group_id"`
	OrganizationRoles []GroupMappingOrganizationRole `json:"organization_roles"`
}

type GroupMappingsRead struct {
	GroupOrganizationMapping []GroupMapping `json:"group_organization_mapping"`
	APIMappingStatus         string         `json:"api_mapping_status"`
}

// groupMappingsAnswer decodes a read or write answer. The instance always sends
// the list, so a nil pointer means the answer came from something else, such as
// a proxy.
type groupMappingsAnswer struct {
	GroupOrganizationMapping *[]GroupMapping `json:"group_organization_mapping"`
	APIMappingStatus         string          `json:"api_mapping_status"`
}

func groupMappingsFromOpenAPI(in []openapi.GroupOrganizationMapping) []GroupMapping {
	out := make([]GroupMapping, len(in))
	for i, g := range in {
		orgRoles := make([]GroupMappingOrganizationRole, len(g.OrganizationRoles))
		for j, r := range g.OrganizationRoles {
			var projRoles []GroupMappingProjectRole
			if r.ProjectRoles != nil {
				projRoles = make([]GroupMappingProjectRole, len(*r.ProjectRoles))
				for k, p := range *r.ProjectRoles {
					projRoles[k] = GroupMappingProjectRole{ProjectName: p.ProjectName, Role: p.Role}
				}
			}
			orgRoles[j] = GroupMappingOrganizationRole{
				OrganizationName: r.OrganizationName,
				Role:             r.Role,
				ProjectRoles:     projRoles,
			}
		}
		out[i] = GroupMapping{GroupID: g.GroupId, OrganizationRoles: orgRoles}
	}
	return out
}

func groupMappingsToOpenAPI(in []GroupMapping) []openapi.GroupOrganizationMapping {
	out := make([]openapi.GroupOrganizationMapping, len(in))
	for i, g := range in {
		orgRoles := make([]openapi.OrganizationRoleDefinition, len(g.OrganizationRoles))
		for j, r := range g.OrganizationRoles {
			var projRolesPtr *[]openapi.ProjectRoleDefinition
			if r.ProjectRoles != nil {
				projRoles := make([]openapi.ProjectRoleDefinition, len(r.ProjectRoles))
				for k, p := range r.ProjectRoles {
					projRoles[k] = openapi.ProjectRoleDefinition{ProjectName: p.ProjectName, Role: p.Role}
				}
				projRolesPtr = &projRoles
			}
			orgRoles[j] = openapi.OrganizationRoleDefinition{
				OrganizationName: r.OrganizationName,
				Role:             r.Role,
				ProjectRoles:     projRolesPtr,
			}
		}
		out[i] = openapi.GroupOrganizationMapping{GroupId: g.GroupID, OrganizationRoles: orgRoles}
	}
	return out
}

func errGroupMappingsMissing(method string) error {
	return fmt.Errorf("the answer to %s %s has no group_organization_mapping, so it did not come from the Logfire API. Check that base_url reaches the instance without a proxy or redirect that rewrites it",
		method, groupMappingsPath)
}

// ErrGroupMappingsOverridden is the 409 that a write gets while the Helm value
// groupOrganizationMapping overrides the API.
var ErrGroupMappingsOverridden = errors.New(
	"the group mapping is configured through the environment")

// GroupMappingsInvalidError is the 400 for a mapping that names a missing
// organization or project, or repeats a group ID.
type GroupMappingsInvalidError struct {
	Detail string
}

func (e *GroupMappingsInvalidError) Error() string { return e.Detail }

// GetGroupMappings reads the stored mapping and whether the Helm value
// overrides it.
func (c *APIClient) GetGroupMappings(ctx context.Context) (*GroupMappingsRead, error) {
	out, err := callOpenAPI[openapi.GroupOrganizationMappingStatusRead](
		ctx, c, openapi.NewGetGroupMappingsV1InstanceGroupMappingsGetRequest)
	if err != nil {
		// The collection route has no item ID, so a 404 means that the route is
		// missing.
		return nil, unavailableIfNotFound(err, http.MethodGet,
			groupMappingsPath, groupMappingsMinimumRelease,
			groupMappingsMinimumChart)
	}
	if out.ApiMappingStatus == "" {
		return nil, fmt.Errorf("this Logfire instance does not report api_mapping_status, so the provider cannot tell whether the Helm value groupOrganizationMapping overrides the API. This requires Logfire %s or newer (Helm chart %s or newer). Upgrade the instance, or manage the group mapping with the Helm value until then",
			groupMappingsMinimumRelease, groupMappingsMinimumChart)
	}
	if out.GroupOrganizationMapping == nil {
		return nil, errGroupMappingsMissing(http.MethodGet)
	}
	return &GroupMappingsRead{
		GroupOrganizationMapping: groupMappingsFromOpenAPI(out.GroupOrganizationMapping),
		APIMappingStatus:         string(out.ApiMappingStatus),
	}, nil
}

// GroupMappingsUpdate is the request body for replacing the stored mapping.
type GroupMappingsUpdate struct {
	GroupOrganizationMapping []GroupMapping `json:"group_organization_mapping"`
}

// SetGroupMappings replaces the whole stored mapping and returns what the
// instance stored. The write is idempotent, so the client's automatic retries
// apply.
func (c *APIClient) SetGroupMappings(ctx context.Context, mapping []GroupMapping) ([]GroupMapping, error) {
	if mapping == nil {
		mapping = []GroupMapping{}
	}
	body := openapi.GroupOrganizationMappingUpdate{
		GroupOrganizationMapping: groupMappingsToOpenAPI(mapping),
	}
	out, err := callOpenAPI[openapi.GroupOrganizationMappingRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGroupMappingsV1InstanceGroupMappingsPutRequest(server, body)
	})
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusConflict:
			return nil, ErrGroupMappingsOverridden
		case http.StatusBadRequest:
			// The detail is the FastAPI detail string, or else the raw body.
			detail := apiErrorDetail([]byte(apiErr.Message))
			if detail == "" {
				detail = apiErr.Message
			}
			return nil, &GroupMappingsInvalidError{Detail: detail}
		}
	}
	if err != nil {
		return nil, err
	}
	if out.GroupOrganizationMapping == nil {
		return nil, errGroupMappingsMissing(http.MethodPut)
	}
	return groupMappingsFromOpenAPI(out.GroupOrganizationMapping), nil
}
