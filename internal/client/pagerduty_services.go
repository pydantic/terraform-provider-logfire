// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type PagerDutyService = openapi.PagerDutyServiceView

func (c *APIClient) GetPagerDutyService(ctx context.Context, accountSubdomain, region, pagerDutyServiceID string) (*PagerDutyService, error) {
	params := &openapi.GetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGetParams{
		AccountSubdomain: accountSubdomain,
	}
	if region != "" {
		r := openapi.PagerdutyRegion(region)
		params.Region = &r
	}
	return callOpenAPI[PagerDutyService](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGetRequest(server, pagerDutyServiceID, params)
	})
}
