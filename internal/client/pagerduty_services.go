// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type PagerDutyService struct {
	InstallID          string `json:"install_id"`
	ServiceID          string `json:"service_id"`
	PagerDutyServiceID string `json:"pagerduty_service_id"`
	ServiceName        string `json:"service_name"`
}

func (c *APIClient) GetPagerDutyService(ctx context.Context, accountSubdomain, region, pagerDutyServiceID string) (*PagerDutyService, error) {
	params := &openapi.GetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGetParams{
		AccountSubdomain: accountSubdomain,
	}
	if region != "" {
		r := openapi.PagerdutyRegion(region)
		params.Region = &r
	}
	out, err := callOpenAPI[openapi.PagerDutyServiceView](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGetRequest(server, pagerDutyServiceID, params)
	})
	if err != nil {
		return nil, err
	}
	return &PagerDutyService{
		InstallID:          out.InstallId,
		ServiceID:          out.ServiceId,
		PagerDutyServiceID: out.PagerdutyServiceId,
		ServiceName:        out.ServiceName,
	}, nil
}
