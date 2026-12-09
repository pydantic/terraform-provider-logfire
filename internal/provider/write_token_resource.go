// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// NewWriteTokenResource returns the write token resource, which shares its
// implementation with the read token.
func NewWriteTokenResource() resource.Resource {
	return &tokenResource{
		kind: "write",
		create: func(ctx context.Context, c *logclient.APIClient,
			projectID string, expiresAt nullable.Nullable[string], prior tokenModel) (tokenModel, error) {
			rawResp, err := c.OpenAPI().CreateWriteTokenV1ProjectsProjectIdWriteTokensPost(
				ctx, projectID, openapi.CreateWriteTokenInput{ExpiresAt: expiresAt})
			out, err := logclient.DecodeOpenAPIResponse[openapi.CreateWriteTokenOutput](
				ctx, http.MethodPost, "", rawResp, err, http.StatusCreated, http.StatusOK)
			if err != nil {
				return tokenModel{}, err
			}
			return createdTokenToModel(out.Id, out.ProjectId, out.CreatedAt, out.Token, out.Description, out.ExpiresAt, prior), nil
		},
		find: func(ctx context.Context, c *logclient.APIClient,
			projectID, tokenID string, prior tokenModel) (tokenModel, bool, error) {
			fallbackFrom405 := false
			if !c.LegacyWriteTokenGet() {
				rawResp, err := c.OpenAPI().GetWriteTokenV1ProjectsProjectIdWriteTokensTokenIdGet(ctx, projectID, tokenID)
				t, err := logclient.DecodeOpenAPIResponse[openapi.WriteTokenRead](
					ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
				if err == nil {
					return listedTokenToModel(t.Id, t.ProjectId, t.CreatedAt, t.ProjectName, t.TokenPrefix, t.Description, t.ExpiresAt, t.CreatedByName, prior), true, nil
				}
				if logclient.IsNotFoundError(err) {
					return tokenModel{}, false, nil
				}
				if !logclient.IsMethodNotAllowedError(err) {
					return tokenModel{}, false, err
				}
				fallbackFrom405 = true
			}
			rawResp, err := c.OpenAPI().ListWriteTokensV1ProjectsProjectIdWriteTokensGet(ctx, projectID)
			items, err := logclient.DecodeOpenAPIResponse[[]openapi.WriteTokenRead](
				ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
			if err != nil {
				return tokenModel{}, false, err
			}
			if fallbackFrom405 {
				c.SetLegacyWriteTokenGet()
			}
			for _, t := range *items {
				if t.Id == tokenID {
					return listedTokenToModel(t.Id, t.ProjectId, t.CreatedAt, t.ProjectName, t.TokenPrefix, t.Description, t.ExpiresAt, t.CreatedByName, prior), true, nil
				}
			}
			return tokenModel{}, false, nil
		},
		remove: func(ctx context.Context, c *logclient.APIClient,
			projectID, tokenID string) error {
			rawResp, err := c.OpenAPI().RevokeWriteTokenV1ProjectsProjectIdWriteTokensTokenIdDelete(ctx, projectID, tokenID)
			return logclient.CheckOpenAPIResponse(ctx, http.MethodDelete, "", rawResp, err, http.StatusNoContent)
		},
	}
}
