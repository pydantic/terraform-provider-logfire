// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

var readTokenHooks = CRUDHooks[ReadTokenResourceModel]{
	ValidatePlan: func(_ context.Context, plan ReadTokenResourceModel, diags *diag.Diagnostics) {
		invalidExpiresAt(plan.ExpiresAt, diags)
	},
	ReadOverride: func(ctx context.Context, c *logclient.APIClient, state *ReadTokenResourceModel) (bool, bool, error) {
		if !c.LegacyReadTokenGet() {
			return false, false, nil
		}
		found, err := listReadTokenInto(ctx, c, state)
		return true, found, err
	},
	ReadFallback: func(ctx context.Context, c *logclient.APIClient, state *ReadTokenResourceModel, primaryErr error) (bool, bool, error) {
		if !logclient.IsMethodNotAllowedError(primaryErr) {
			return false, false, nil
		}
		found, err := listReadTokenInto(ctx, c, state)
		if err == nil {
			c.SetLegacyReadTokenGet()
		}
		return true, found, err
	},
}

var writeTokenHooks = CRUDHooks[WriteTokenResourceModel]{
	ValidatePlan: func(_ context.Context, plan WriteTokenResourceModel, diags *diag.Diagnostics) {
		invalidExpiresAt(plan.ExpiresAt, diags)
	},
	ReadOverride: func(ctx context.Context, c *logclient.APIClient, state *WriteTokenResourceModel) (bool, bool, error) {
		if !c.LegacyWriteTokenGet() {
			return false, false, nil
		}
		found, err := listWriteTokenInto(ctx, c, state)
		return true, found, err
	},
	ReadFallback: func(ctx context.Context, c *logclient.APIClient, state *WriteTokenResourceModel, primaryErr error) (bool, bool, error) {
		if !logclient.IsMethodNotAllowedError(primaryErr) {
			return false, false, nil
		}
		found, err := listWriteTokenInto(ctx, c, state)
		if err == nil {
			c.SetLegacyWriteTokenGet()
		}
		return true, found, err
	},
}

func listReadTokenInto(ctx context.Context, c *logclient.APIClient, state *ReadTokenResourceModel) (bool, error) {
	rawResp, err := c.OpenAPI().ListReadTokensV1ProjectsProjectIdReadTokensGet(ctx, state.ProjectID.ValueString())
	items, err := logclient.DecodeOpenAPIResponse[[]openapi.ReadTokenRead](ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
	if err != nil {
		return false, err
	}
	prior := *state
	tokenID := state.ID.ValueString()
	for i := range *items {
		if (*items)[i].Id == tokenID {
			var diags diag.Diagnostics
			flattenReadTokenResourceRead(ctx, &(*items)[i], state, prior, &diags)
			return true, nil
		}
	}
	return false, nil
}

func listWriteTokenInto(ctx context.Context, c *logclient.APIClient, state *WriteTokenResourceModel) (bool, error) {
	rawResp, err := c.OpenAPI().ListWriteTokensV1ProjectsProjectIdWriteTokensGet(ctx, state.ProjectID.ValueString())
	items, err := logclient.DecodeOpenAPIResponse[[]openapi.WriteTokenRead](ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
	if err != nil {
		return false, err
	}
	prior := *state
	tokenID := state.ID.ValueString()
	for i := range *items {
		if (*items)[i].Id == tokenID {
			var diags diag.Diagnostics
			flattenWriteTokenResourceRead(ctx, &(*items)[i], state, prior, &diags)
			return true, nil
		}
	}
	return false, nil
}
