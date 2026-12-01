// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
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

func (c *APIClient) CreateProject(ctx context.Context, in ProjectCreate) (*ProjectRead, error) {
	return create[ProjectRead](ctx, c, apiPath("projects"), in, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) GetProject(ctx context.Context, id string) (*ProjectRead, error) {
	return request[ProjectRead](ctx, c, http.MethodGet, apiPath("projects", id), nil)
}

func (c *APIClient) UpdateProject(ctx context.Context, id string, in ProjectUpdate) (*ProjectRead, error) {
	return request[ProjectRead](ctx, c, http.MethodPut, apiPath("projects", id), in)
}

func (c *APIClient) DeleteProject(ctx context.Context, id string) error {
	return c.remove(ctx, apiPath("projects", id))
}

func (c *APIClient) ListProjects(ctx context.Context) ([]ProjectRead, error) {
	return list[ProjectRead](ctx, c, apiPath("projects"))
}
