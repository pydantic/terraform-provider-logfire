// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type (
	ProjectRead             = openapi.ProjectRead
	ProjectCreate           = openapi.ProjectCreate
	ProjectCreateVisibility = openapi.ProjectCreateVisibility
	ProjectUpdate           = openapi.ProjectUpdate
	ProjectUpdateVisibility = openapi.ProjectUpdateVisibility
)

func (c *APIClient) CreateProject(ctx context.Context, in ProjectCreate) (*ProjectRead, error) {
	return createOpenAPI[ProjectRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateProjectV1ProjectsPostRequest(server, in)
	}, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) GetProject(ctx context.Context, id string) (*ProjectRead, error) {
	return callOpenAPI[ProjectRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetProjectInfoV1ProjectsProjectIdGetRequest(server, id)
	})
}

func (c *APIClient) UpdateProject(ctx context.Context, id string, in ProjectUpdate) (*ProjectRead, error) {
	return callOpenAPI[ProjectRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateProjectV1ProjectsProjectIdPutRequest(server, id, in)
	})
}

func (c *APIClient) DeleteProject(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteProjectV1ProjectsProjectIdDeleteRequest(server, id)
	})
}

func (c *APIClient) ListProjects(ctx context.Context) ([]ProjectRead, error) {
	return listOpenAPI[ProjectRead](ctx, c, openapi.NewListProjectsV1ProjectsGetRequest)
}
