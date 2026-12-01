// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewaySettings holds the organization-level AI Gateway settings.
type GatewaySettings struct {
	Enabled bool `json:"enabled"`
}

const (
	gatewaySettingsPath           = "/api/v1/gateway/settings/"
	gatewaySettingsMinimumRelease = "v2026-11-27.01"
)

// GetGatewaySettings reads whether the AI Gateway is enabled for the
// authenticated organization from GET /api/v1/organization/.
func (c *APIClient) GetGatewaySettings(ctx context.Context) (*GatewaySettings, error) {
	org, err := c.getCurrentOrganization(ctx)
	if err != nil {
		if isMissingRouteNotFound(err) {
			return nil, unavailableIfNotFound(err, http.MethodGet,
				organizationContextPath, gatewaySettingsMinimumRelease, "")
		}
		return nil, err
	}
	return &GatewaySettings{Enabled: org.GatewayEnabled}, nil
}

// UpdateGatewaySettings switches the AI Gateway on or off for the
// authenticated organization.
func (c *APIClient) UpdateGatewaySettings(ctx context.Context, in GatewaySettings) (*GatewaySettings, error) {
	out, err := callOpenAPI[openapi.GatewaySettingsReadV1](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGatewaySettingsV1GatewaySettingsPatchRequest(
			server, openapi.GatewaySettingsPatchV1{Enabled: in.Enabled})
	})
	if err != nil {
		if isMissingRouteNotFound(err) {
			return nil, unavailableIfNotFound(err, http.MethodPatch,
				gatewaySettingsPath, gatewaySettingsMinimumRelease, "")
		}
		return nil, err
	}
	return &GatewaySettings{Enabled: out.Enabled}, nil
}
