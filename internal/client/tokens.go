// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type (
	ReadToken              = openapi.ReadTokenRead
	ReadTokenCreateOutput  = openapi.ReadTokenPublicAPIRead
	CreateReadTokenInput   = openapi.CreateReadTokenInput
	WriteToken             = openapi.WriteTokenRead
	WriteTokenCreateOutput = openapi.CreateWriteTokenOutput
	CreateWriteTokenInput  = openapi.CreateWriteTokenInput
)

func (c *APIClient) CreateReadToken(ctx context.Context, projectID string, in CreateReadTokenInput) (*ReadTokenCreateOutput, error) {
	return createOpenAPI[ReadTokenCreateOutput](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateReadTokenV1ProjectsProjectIdReadTokensPostRequest(server, projectID, in)
	}, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) ListReadTokens(ctx context.Context, projectID string) ([]ReadToken, error) {
	return listOpenAPI[ReadToken](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListReadTokensV1ProjectsProjectIdReadTokensGetRequest(server, projectID)
	})
}

func (c *APIClient) DeleteReadToken(ctx context.Context, projectID, tokenID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewRevokeReadTokenV1ProjectsProjectIdReadTokensTokenIdDeleteRequest(server, projectID, tokenID)
	})
}

func (c *APIClient) CreateWriteToken(ctx context.Context, projectID string, in CreateWriteTokenInput) (*WriteTokenCreateOutput, error) {
	return createOpenAPI[WriteTokenCreateOutput](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateWriteTokenV1ProjectsProjectIdWriteTokensPostRequest(server, projectID, in)
	}, http.StatusCreated, http.StatusOK)
}

func (c *APIClient) ListWriteTokens(ctx context.Context, projectID string) ([]WriteToken, error) {
	return listOpenAPI[WriteToken](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListWriteTokensV1ProjectsProjectIdWriteTokensGetRequest(server, projectID)
	})
}

func (c *APIClient) DeleteWriteToken(ctx context.Context, projectID, tokenID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewRevokeWriteTokenV1ProjectsProjectIdWriteTokensTokenIdDeleteRequest(server, projectID, tokenID)
	})
}
