// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

// NewWriteTokenResource returns the write token resource, which shares its
// implementation with the read token.
func NewWriteTokenResource() resource.Resource {
	return &tokenResource{
		kind: "write",
		create: func(ctx context.Context, c *logclient.APIClient,
			projectID string, expiresAt nullable.Nullable[string], prior tokenModel) (tokenModel, error) {
			out, err := c.CreateWriteToken(ctx, projectID,
				logclient.CreateWriteTokenInput{ExpiresAt: expiresAt})
			if err != nil {
				return tokenModel{}, err
			}
			return createdTokenToModel(out.Id, out.ProjectId, out.CreatedAt, out.Token, out.Description, out.ExpiresAt, prior), nil
		},
		find: func(ctx context.Context, c *logclient.APIClient,
			projectID, tokenID string, prior tokenModel) (tokenModel, bool, error) {
			items, err := c.ListWriteTokens(ctx, projectID)
			if err != nil {
				return tokenModel{}, false, err
			}
			for _, t := range items {
				if t.Id == tokenID {
					return listedTokenToModel(t.Id, t.ProjectId, t.CreatedAt, t.ProjectName, t.TokenPrefix, t.Description, t.ExpiresAt, t.CreatedByName, prior), true, nil
				}
			}
			return tokenModel{}, false, nil
		},
		remove: func(ctx context.Context, c *logclient.APIClient,
			projectID, tokenID string) error {
			return c.DeleteWriteToken(ctx, projectID, tokenID)
		},
	}
}
