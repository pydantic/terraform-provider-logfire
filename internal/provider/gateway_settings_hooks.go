// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// gatewaySettingsHooks provides the legacy < v2026-12-09.01 405 fallback for
// logfire_gateway_settings without adding single-resource compatibility knobs
// to openapi/resources.yaml.
var gatewaySettingsHooks = SingletonHooks[GatewaySettingsResourceModel]{
	ReadFallback: func(ctx context.Context, c *logclient.APIClient, state *GatewaySettingsResourceModel, primaryErr error) (bool, error) {
		if !logclient.IsMethodNotAllowedError(primaryErr) {
			return false, nil
		}
		rawResp, err := c.OpenAPI().GetCurrentOrganizationV1OrganizationGet(ctx)
		out, err := logclient.DecodeOpenAPIResponse[openapi.OrganizationReadV1](
			ctx, http.MethodGet, "", rawResp, err, http.StatusOK)
		if err != nil {
			rv, _ := openapi.LookupRouteVersion(http.MethodPatch, "/api/v1/gateway/settings/")
			return true, logclient.UnavailableIfMissingRoute(err, http.MethodGet, "/api/v1/organization/", rv.MinimumRelease, rv.MinimumChart)
		}
		state.Enabled = types.BoolValue(out.GatewayEnabled)
		return true, nil
	},
}
