// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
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
	body := openapi.CreateReadTokenInput{ExpiresAt: nullableFromOptionalPtr(in.ExpiresAt)}
	out, err := createOpenAPI[openapi.ReadTokenPublicAPIRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateReadTokenV1ProjectsProjectIdReadTokensPostRequest(server, projectID, body)
	}, http.StatusCreated, http.StatusOK)
	if err != nil {
		return nil, err
	}
	token := out.Token
	return &ReadToken{
		ID:          out.Id,
		ProjectID:   out.ProjectId,
		CreatedAt:   out.CreatedAt,
		ExpiresAt:   nullablePtr(out.ExpiresAt),
		Description: nullablePtr(out.Description),
		Token:       &token,
	}, nil
}

func (c *APIClient) ListReadTokens(ctx context.Context, projectID string) ([]ReadToken, error) {
	items, err := listOpenAPI[openapi.ReadTokenRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListReadTokensV1ProjectsProjectIdReadTokensGetRequest(server, projectID)
	})
	if err != nil {
		return nil, err
	}
	out := make([]ReadToken, len(items))
	for i, item := range items {
		out[i] = ReadToken{
			ID:            item.Id,
			ProjectID:     item.ProjectId,
			CreatedAt:     item.CreatedAt,
			ExpiresAt:     nullablePtr(item.ExpiresAt),
			Description:   nullablePtr(item.Description),
			ProjectName:   item.ProjectName,
			CreatedByName: nullablePtr(item.CreatedByName),
			TokenPrefix:   item.TokenPrefix,
		}
	}
	return out, nil
}

func (c *APIClient) DeleteReadToken(ctx context.Context, projectID, tokenID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewRevokeReadTokenV1ProjectsProjectIdReadTokensTokenIdDeleteRequest(server, projectID, tokenID)
	})
}

type WriteToken ReadToken

type CreateWriteTokenInput CreateReadTokenInput

func (c *APIClient) CreateWriteToken(ctx context.Context, projectID string, in CreateWriteTokenInput) (*WriteToken, error) {
	body := openapi.CreateWriteTokenInput{ExpiresAt: nullableFromOptionalPtr(in.ExpiresAt)}
	out, err := createOpenAPI[openapi.CreateWriteTokenOutput](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateWriteTokenV1ProjectsProjectIdWriteTokensPostRequest(server, projectID, body)
	}, http.StatusCreated, http.StatusOK)
	if err != nil {
		return nil, err
	}
	token := out.Token
	return &WriteToken{
		ID:          out.Id,
		ProjectID:   out.ProjectId,
		CreatedAt:   out.CreatedAt,
		ExpiresAt:   nullablePtr(out.ExpiresAt),
		Description: nullablePtr(out.Description),
		Token:       &token,
	}, nil
}

func (c *APIClient) ListWriteTokens(ctx context.Context, projectID string) ([]WriteToken, error) {
	items, err := listOpenAPI[openapi.WriteTokenRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListWriteTokensV1ProjectsProjectIdWriteTokensGetRequest(server, projectID)
	})
	if err != nil {
		return nil, err
	}
	out := make([]WriteToken, len(items))
	for i, item := range items {
		out[i] = WriteToken{
			ID:            item.Id,
			ProjectID:     item.ProjectId,
			CreatedAt:     item.CreatedAt,
			ExpiresAt:     nullablePtr(item.ExpiresAt),
			Description:   nullablePtr(item.Description),
			ProjectName:   item.ProjectName,
			CreatedByName: nullablePtr(item.CreatedByName),
			TokenPrefix:   item.TokenPrefix,
		}
	}
	return out, nil
}

func (c *APIClient) DeleteWriteToken(ctx context.Context, projectID, tokenID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewRevokeWriteTokenV1ProjectsProjectIdWriteTokensTokenIdDeleteRequest(server, projectID, tokenID)
	})
}
