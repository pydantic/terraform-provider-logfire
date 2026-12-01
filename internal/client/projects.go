// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type ProjectRead struct {
	ID               string  `json:"id"`
	ProjectName      string  `json:"project_name"`
	Description      *string `json:"description"`
	Visibility       string  `json:"visibility"`
	OrganizationName string  `json:"organization_name"`
	CreatedAt        string  `json:"created_at"`
}

type ProjectCreate struct {
	ProjectName string  `json:"project_name"`
	Description *string `json:"description,omitempty"`
	Visibility  *string `json:"visibility,omitempty"`
}

type ProjectUpdate struct {
	ProjectName *string               `json:"project_name,omitempty"`
	Description NullableField[string] `json:"description,omitzero"`
	Visibility  NullableField[string] `json:"visibility,omitzero"`
}

func projectReadFromOpenAPI(out openapi.ProjectRead) ProjectRead {
	return ProjectRead{
		ID:               out.Id,
		ProjectName:      out.ProjectName,
		Description:      nullablePtr(out.Description),
		Visibility:       string(out.Visibility),
		OrganizationName: out.OrganizationName,
		CreatedAt:        out.CreatedAt,
	}
}

func (c *APIClient) CreateProject(ctx context.Context, in ProjectCreate) (*ProjectRead, error) {
	body := openapi.ProjectCreate{
		ProjectName: in.ProjectName,
		Description: nullableFromOptionalPtr(in.Description),
	}
	if in.Visibility != nil {
		v := openapi.ProjectCreateVisibility(*in.Visibility)
		body.Visibility = &v
	}
	out, err := createOpenAPI[openapi.ProjectRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateProjectV1ProjectsPostRequest(server, body)
	}, http.StatusCreated, http.StatusOK)
	if err != nil {
		return nil, err
	}
	res := projectReadFromOpenAPI(*out)
	return &res, nil
}

func (c *APIClient) GetProject(ctx context.Context, id string) (*ProjectRead, error) {
	out, err := callOpenAPI[openapi.ProjectRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetProjectInfoV1ProjectsProjectIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	res := projectReadFromOpenAPI(*out)
	return &res, nil
}

func (c *APIClient) UpdateProject(ctx context.Context, id string, in ProjectUpdate) (*ProjectRead, error) {
	body := openapi.ProjectUpdate{
		ProjectName: nullableFromOptionalPtr(in.ProjectName),
		Description: nullableFromTriState(in.Description, func(v string) string { return v }),
		Visibility: nullableFromTriState(in.Visibility, func(v string) openapi.ProjectUpdateVisibility {
			return openapi.ProjectUpdateVisibility(v)
		}),
	}
	out, err := callOpenAPI[openapi.ProjectRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateProjectV1ProjectsProjectIdPutRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	res := projectReadFromOpenAPI(*out)
	return &res, nil
}

func (c *APIClient) DeleteProject(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteProjectV1ProjectsProjectIdDeleteRequest(server, id)
	})
}

func (c *APIClient) ListProjects(ctx context.Context) ([]ProjectRead, error) {
	items, err := listOpenAPI[openapi.ProjectRead](ctx, c, openapi.NewListProjectsV1ProjectsGetRequest)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectRead, len(items))
	for i, item := range items {
		out[i] = projectReadFromOpenAPI(item)
	}
	return out, nil
}
