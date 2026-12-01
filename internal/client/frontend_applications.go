// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

type FrontendApplication struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	Name             string  `json:"name"`
	ServiceNamespace *string `json:"service_namespace"`
	Environment      *string `json:"environment"`
	CreatedAt        string  `json:"created_at"`
}

type FrontendApplicationCreate struct {
	Name                     string  `json:"name"`
	ServiceNamespace         *string `json:"service_namespace,omitempty"`
	Environment              *string `json:"environment,omitempty"`
	AdoptExistingServiceName bool    `json:"adopt_existing_service_name,omitempty"`
}

type FrontendApplicationCreated struct {
	FrontendApplication
	TokenID string `json:"token_id"`
	Token   string `json:"token"`
}

type FrontendApplicationToken struct {
	ID          string  `json:"id"`
	Description *string `json:"description"`
	Status      string  `json:"status"`
	Token       *string `json:"token"`
	CreatedAt   string  `json:"created_at"`
	ExpiresAt   *string `json:"expires_at"`
	LastUsedAt  *string `json:"last_used_at"`
}

type FrontendApplicationTokenCreated struct {
	TokenID     string  `json:"token_id"`
	Description *string `json:"description"`
	Status      string  `json:"status"`
	Token       string  `json:"token"`
	CreatedAt   string  `json:"created_at"`
	ExpiresAt   *string `json:"expires_at"`
	LastUsedAt  *string `json:"last_used_at"`
}

func (c *APIClient) CreateFrontendApplication(ctx context.Context, projectID string, in FrontendApplicationCreate) (*FrontendApplicationCreated, error) {
	path := apiPath("projects", projectID, "frontend-applications")
	return create[FrontendApplicationCreated](ctx, c, path, in, http.StatusCreated)
}

func (c *APIClient) GetFrontendApplication(ctx context.Context, projectID, applicationID string) (*FrontendApplication, error) {
	path := apiPath("projects", projectID, "frontend-applications", applicationID)
	return request[FrontendApplication](ctx, c, http.MethodGet, path, nil)
}

func (c *APIClient) ListFrontendApplications(ctx context.Context, projectID string) ([]FrontendApplication, error) {
	path := apiPath("projects", projectID, "frontend-applications")
	return listPages[FrontendApplication](ctx, c, path)
}

func (c *APIClient) DeleteFrontendApplication(ctx context.Context, projectID, applicationID string) error {
	return c.remove(ctx, apiPath("projects", projectID, "frontend-applications", applicationID))
}

func (c *APIClient) ListFrontendApplicationTokens(ctx context.Context, projectID, applicationID string) ([]FrontendApplicationToken, error) {
	path := apiPath("projects", projectID, "frontend-applications", applicationID, "tokens")
	return listPages[FrontendApplicationToken](ctx, c, path)
}

func (c *APIClient) CreateFrontendApplicationToken(ctx context.Context, projectID, applicationID string) (*FrontendApplicationTokenCreated, error) {
	path := apiPath("projects", projectID, "frontend-applications", applicationID, "tokens")
	return create[FrontendApplicationTokenCreated](ctx, c, path, nil, http.StatusCreated)
}

func (c *APIClient) RevokeFrontendApplicationToken(ctx context.Context, projectID, applicationID, tokenID string) error {
	path := apiPath(
		"projects", projectID, "frontend-applications", applicationID, "tokens", tokenID, "revoke")
	_, err := c.doJSON(ctx, http.MethodPost, path, nil, nil, http.StatusNoContent)
	return err
}
