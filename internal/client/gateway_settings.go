// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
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
	org, err := request[OrganizationRead](ctx, c, http.MethodGet, organizationContextPath, nil)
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
	out, err := request[GatewaySettings](ctx, c, http.MethodPatch, gatewaySettingsPath, in)
	if err != nil {
		if isMissingRouteNotFound(err) {
			return nil, unavailableIfNotFound(err, http.MethodPatch,
				gatewaySettingsPath, gatewaySettingsMinimumRelease, "")
		}
		return nil, err
	}
	return out, nil
}
