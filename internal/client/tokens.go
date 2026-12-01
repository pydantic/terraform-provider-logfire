// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

type ReadToken struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"project_id"`
	CreatedAt     string  `json:"created_at"`
	ExpiresAt     *string `json:"expires_at"`
	Description   *string `json:"description"`
	Token         *string `json:"token,omitempty"`
	ProjectName   string  `json:"project_name"`
	CreatedByName *string `json:"created_by_name"`
	TokenPrefix   string  `json:"token_prefix"`
}

type CreateReadTokenInput struct {
	ExpiresAt *string `json:"expires_at,omitempty"`
}

func (c *APIClient) CreateReadToken(ctx context.Context, projectID string, in CreateReadTokenInput) (*ReadToken, error) {
	path := apiPath("projects", projectID, "read-tokens")
	return create[ReadToken](ctx, c, path, in, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) ListReadTokens(ctx context.Context, projectID string) ([]ReadToken, error) {
	return list[ReadToken](ctx, c, apiPath("projects", projectID, "read-tokens"))
}

func (c *APIClient) DeleteReadToken(ctx context.Context, projectID, tokenID string) error {
	return c.remove(ctx, apiPath("projects", projectID, "read-tokens", tokenID))
}

type WriteToken ReadToken

type CreateWriteTokenInput CreateReadTokenInput

func (c *APIClient) CreateWriteToken(ctx context.Context, projectID string, in CreateWriteTokenInput) (*WriteToken, error) {
	path := apiPath("projects", projectID, "write-tokens")
	return create[WriteToken](ctx, c, path, in, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) ListWriteTokens(ctx context.Context, projectID string) ([]WriteToken, error) {
	return list[WriteToken](ctx, c, apiPath("projects", projectID, "write-tokens"))
}

func (c *APIClient) DeleteWriteToken(ctx context.Context, projectID, tokenID string) error {
	return c.remove(ctx, apiPath("projects", projectID, "write-tokens", tokenID))
}
