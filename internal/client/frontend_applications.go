// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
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

func frontendApplicationFromOpenAPI(a openapi.FrontendApplicationRead) FrontendApplication {
	return FrontendApplication{
		ID:               a.Id,
		ProjectID:        a.ProjectId,
		Name:             a.Name,
		ServiceNamespace: nullablePtr(a.ServiceNamespace),
		Environment:      nullablePtr(a.Environment),
		CreatedAt:        a.CreatedAt,
	}
}

func frontendApplicationTokenFromOpenAPI(t openapi.FrontendApplicationTokenOutput) FrontendApplicationToken {
	return FrontendApplicationToken{
		ID:          t.Id,
		Description: nullablePtr(t.Description),
		Status:      string(t.Status),
		Token:       nullablePtr(t.Token),
		CreatedAt:   t.CreatedAt,
		ExpiresAt:   nullablePtr(t.ExpiresAt),
		LastUsedAt:  nullablePtr(t.LastUsedAt),
	}
}

func (c *APIClient) CreateFrontendApplication(ctx context.Context, projectID string, in FrontendApplicationCreate) (*FrontendApplicationCreated, error) {
	body := openapi.FrontendApplicationCreateInput{
		Name:             in.Name,
		ServiceNamespace: nullableFromOptionalPtr(in.ServiceNamespace),
		Environment:      nullableFromOptionalPtr(in.Environment),
	}
	if in.AdoptExistingServiceName {
		adopt := true
		body.AdoptExistingServiceName = &adopt
	}
	out, err := createOpenAPI[openapi.FrontendApplicationCreatedOutput](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateFrontendApplicationV1ProjectsProjectIdFrontendApplicationsPostRequest(server, projectID, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	return &FrontendApplicationCreated{
		FrontendApplication: FrontendApplication{
			ID:               out.Id,
			ProjectID:        out.ProjectId,
			Name:             out.Name,
			ServiceNamespace: nullablePtr(out.ServiceNamespace),
			Environment:      nullablePtr(out.Environment),
			CreatedAt:        out.CreatedAt,
		},
		TokenID: out.TokenId,
		Token:   out.Token,
	}, nil
}

func (c *APIClient) GetFrontendApplication(ctx context.Context, projectID, applicationID string) (*FrontendApplication, error) {
	out, err := callOpenAPI[openapi.FrontendApplicationRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetFrontendApplicationV1ProjectsProjectIdFrontendApplicationsApplicationIdGetRequest(server, projectID, applicationID)
	})
	if err != nil {
		return nil, err
	}
	app := frontendApplicationFromOpenAPI(*out)
	return &app, nil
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
			items := make([]FrontendApplication, len(page.Data))
			for i, item := range page.Data {
				items[i] = frontendApplicationFromOpenAPI(item)
			}
			return items, nullablePtr(page.NextCursor), nil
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
			items := make([]FrontendApplicationToken, len(page.Data))
			for i, item := range page.Data {
				items[i] = frontendApplicationTokenFromOpenAPI(item)
			}
			return items, nullablePtr(page.NextCursor), nil
		},
	)
}

func (c *APIClient) CreateFrontendApplicationToken(ctx context.Context, projectID, applicationID string) (*FrontendApplicationTokenCreated, error) {
	out, err := createOpenAPI[openapi.FrontendApplicationTokenCreatedOutput](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateFrontendApplicationTokenV1ProjectsProjectIdFrontendApplicationsApplicationIdTokensPostRequest(server, projectID, applicationID)
	}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	return &FrontendApplicationTokenCreated{
		TokenID:     out.TokenId,
		Description: nullablePtr(out.Description),
		Status:      string(out.Status),
		Token:       out.Token,
		CreatedAt:   out.CreatedAt,
		ExpiresAt:   nullablePtr(out.ExpiresAt),
		LastUsedAt:  nullablePtr(out.LastUsedAt),
	}, nil
}

func (c *APIClient) RevokeFrontendApplicationToken(ctx context.Context, projectID, applicationID, tokenID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewRevokeFrontendApplicationTokenV1ProjectsProjectIdFrontendApplicationsApplicationIdTokensTokenIdRevokePostRequest(server, projectID, applicationID, tokenID)
	})
}
