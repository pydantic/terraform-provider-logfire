// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// GatewaySpendingLimits holds one limit per window in whole US dollars. A nil
// window has no limit.
type GatewaySpendingLimits struct {
	DailyUSD   *int64 `json:"daily_usd"`
	WeeklyUSD  *int64 `json:"weekly_usd"`
	MonthlyUSD *int64 `json:"monthly_usd"`
}

const (
	gatewayOrganizationSpendingLimitsPath = "/api/v1/gateway/spending-limits/"
	gatewaySpendingLimitsMinimumRelease   = "v2026-10-16.01"
)

func spendingLimitsFromOpenAPI(out *openapi.GatewaySpendingLimitsRead) *GatewaySpendingLimits {
	int64Ptr := func(p *int) *int64 {
		if p == nil {
			return nil
		}
		v := int64(*p)
		return &v
	}
	return &GatewaySpendingLimits{
		DailyUSD:   int64Ptr(nullablePtr(out.DailyUsd)),
		WeeklyUSD:  int64Ptr(nullablePtr(out.WeeklyUsd)),
		MonthlyUSD: int64Ptr(nullablePtr(out.MonthlyUsd)),
	}
}

func spendingLimitsToOpenAPI(in GatewaySpendingLimits) openapi.GatewaySpendingLimitsPatch {
	conv := func(v int64) int { return int(v) }
	return openapi.GatewaySpendingLimitsPatch{
		DailyUsd:   nullableFromClearedPtr(in.DailyUSD, conv),
		WeeklyUsd:  nullableFromClearedPtr(in.WeeklyUSD, conv),
		MonthlyUsd: nullableFromClearedPtr(in.MonthlyUSD, conv),
	}
}

// GetGatewayOrganizationSpendingLimits reads the limits of the authenticated
// organization. That route has no 404 of its own, so a 404 means the instance
// predates the Gateway spending limits API.
func (c *APIClient) GetGatewayOrganizationSpendingLimits(ctx context.Context) (*GatewaySpendingLimits, error) {
	out, err := callOpenAPI[openapi.GatewaySpendingLimitsRead](
		ctx, c, openapi.NewGetOrganizationSpendingLimitsV1GatewaySpendingLimitsGetRequest)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodGet,
			gatewayOrganizationSpendingLimitsPath,
			gatewaySpendingLimitsMinimumRelease, "")
	}
	return spendingLimitsFromOpenAPI(out), nil
}

// SetGatewayOrganizationSpendingLimits sends every window, so a nil window
// removes that limit.
func (c *APIClient) SetGatewayOrganizationSpendingLimits(ctx context.Context, in GatewaySpendingLimits) (*GatewaySpendingLimits, error) {
	body := spendingLimitsToOpenAPI(in)
	out, err := callOpenAPI[openapi.GatewaySpendingLimitsRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateOrganizationSpendingLimitsV1GatewaySpendingLimitsPatchRequest(server, body)
	})
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPatch,
			gatewayOrganizationSpendingLimitsPath,
			gatewaySpendingLimitsMinimumRelease, "")
	}
	return spendingLimitsFromOpenAPI(out), nil
}

// GetGatewayProjectSpendingLimits reads the limits of one project.
func (c *APIClient) GetGatewayProjectSpendingLimits(ctx context.Context, projectID string) (*GatewaySpendingLimits, error) {
	out, err := callOpenAPI[openapi.GatewaySpendingLimitsRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdGetRequest(server, projectID)
	})
	if err != nil {
		return nil, err
	}
	return spendingLimitsFromOpenAPI(out), nil
}

// SetGatewayProjectSpendingLimits sends every window, so a nil window removes
// that limit.
func (c *APIClient) SetGatewayProjectSpendingLimits(ctx context.Context, projectID string, in GatewaySpendingLimits) (*GatewaySpendingLimits, error) {
	body := spendingLimitsToOpenAPI(in)
	out, err := callOpenAPI[openapi.GatewaySpendingLimitsRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateProjectSpendingLimitsV1GatewaySpendingLimitsProjectsProjectIdPatchRequest(server, projectID, body)
	})
	if err != nil {
		return nil, err
	}
	return spendingLimitsFromOpenAPI(out), nil
}

// GatewayProjectSpendingLimitsUnavailableError translates a 404 into an upgrade
// hint. Supported releases answer an unknown or inaccessible project with 403,
// so a 404 means the route is missing. The caller must still confirm that the
// project exists, because the error would otherwise blame the release for a
// deleted project.
func GatewayProjectSpendingLimitsUnavailableError(method string, err error) error {
	return unavailableIfNotFound(err, method,
		gatewayOrganizationSpendingLimitsPath+"projects/{project_id}/",
		gatewaySpendingLimitsMinimumRelease, "")
}
