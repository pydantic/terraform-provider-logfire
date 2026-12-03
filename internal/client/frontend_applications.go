// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type (
	FrontendApplication             = openapi.FrontendApplicationRead
	FrontendApplicationCreate       = openapi.FrontendApplicationCreateInput
	FrontendApplicationCreated      = openapi.FrontendApplicationCreatedOutput
	FrontendApplicationToken        = openapi.FrontendApplicationTokenOutput
	FrontendApplicationTokenCreated = openapi.FrontendApplicationTokenCreatedOutput
	FrontendApplicationTokenStatus  = openapi.FrontendApplicationTokenOutputStatus
)

func (c *APIClient) CreateFrontendApplication(ctx context.Context, projectID string, in FrontendApplicationCreate) (*FrontendApplicationCreated, error) {
	return createOpenAPI[FrontendApplicationCreated](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateFrontendApplicationV1ProjectsProjectIdFrontendApplicationsPostRequest(server, projectID, in)
	}, http.StatusCreated)
}

func (c *APIClient) GetFrontendApplication(ctx context.Context, projectID, applicationID string) (*FrontendApplication, error) {
	return callOpenAPI[FrontendApplication](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetFrontendApplicationV1ProjectsProjectIdFrontendApplicationsApplicationIdGetRequest(server, projectID, applicationID)
	})
}

func (c *APIClient) ListFrontendApplications(ctx context.Context, projectID string) ([]FrontendApplication, error) {
	limit := int64(100)
	return listOpenAPIPages[openapi.FrontendApplicationsPage, FrontendApplication](
		ctx, c,
		func(server string, cursor *string) (*http.Request, error) {
			return openapi.NewListFrontendApplicationsV1ProjectsProjectIdFrontendApplicationsGetRequest(
				server, projectID,
				&openapi.ListFrontendApplicationsV1ProjectsProjectIdFrontendApplicationsGetParams{Limit: &limit, Cursor: cursor},
			)
		},
		func(page *openapi.FrontendApplicationsPage) ([]FrontendApplication, *string, error) {
			return page.Data, nullablePtr(page.NextCursor), nil
		},
	)
}

func (c *APIClient) DeleteFrontendApplication(ctx context.Context, projectID, applicationID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteFrontendApplicationV1ProjectsProjectIdFrontendApplicationsApplicationIdDeleteRequest(server, projectID, applicationID)
	})
}

func (c *APIClient) ListFrontendApplicationTokens(ctx context.Context, projectID, applicationID string) ([]FrontendApplicationToken, error) {
	limit := int64(100)
	return listOpenAPIPages[openapi.FrontendApplicationTokensPageOutput, FrontendApplicationToken](
		ctx, c,
		func(server string, cursor *string) (*http.Request, error) {
			return openapi.NewListFrontendApplicationTokensV1ProjectsProjectIdFrontendApplicationsApplicationIdTokensGetRequest(
				server, projectID, applicationID,
				&openapi.ListFrontendApplicationTokensV1ProjectsProjectIdFrontendApplicationsApplicationIdTokensGetParams{Limit: &limit, Cursor: cursor},
			)
		},
		func(page *openapi.FrontendApplicationTokensPageOutput) ([]FrontendApplicationToken, *string, error) {
			return page.Data, nullablePtr(page.NextCursor), nil
		},
	)
}

func (c *APIClient) CreateFrontendApplicationToken(ctx context.Context, projectID, applicationID string) (*FrontendApplicationTokenCreated, error) {
	return createOpenAPI[FrontendApplicationTokenCreated](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateFrontendApplicationTokenV1ProjectsProjectIdFrontendApplicationsApplicationIdTokensPostRequest(server, projectID, applicationID)
	}, http.StatusCreated)
}

func (c *APIClient) RevokeFrontendApplicationToken(ctx context.Context, projectID, applicationID, tokenID string) error {
	return c.execOpenAPI(WithIdempotentRetry(ctx), func(server string) (*http.Request, error) {
		return openapi.NewRevokeFrontendApplicationTokenV1ProjectsProjectIdFrontendApplicationsApplicationIdTokensTokenIdRevokePostRequest(server, projectID, applicationID, tokenID)
	})
}
