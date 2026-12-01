// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type DashboardCreateRequest struct {
	Name       string          `json:"name"`
	Slug       string          `json:"slug"`
	Definition json.RawMessage `json:"definition"`
	DashboardManager
}

type DashboardUpdateRequest struct {
	Name          *string          `json:"name,omitempty"`
	Definition    *json.RawMessage `json:"definition,omitempty"`
	ReplaceLayout bool             `json:"-"`
	DashboardManager
}

// DashboardManager marks a dashboard as managed by the tool that writes it.
// Logfire shows the tool on the dashboard and, unless ManagedAllowEdits is
// set, blocks edits from the UI and the MCP server. The dashboards API stays
// open to the manager. Backends without managed dashboards ignore these fields.
type DashboardManager struct {
	ManagedBy         string  `json:"managed_by,omitempty"`
	ManagedByName     *string `json:"managed_by_name,omitempty"`
	ManagedAllowEdits bool    `json:"managed_allow_edits,omitempty"`
}

func (c *APIClient) DashboardManager(allowEdits bool) DashboardManager {
	name := c.dashboardManager
	m := DashboardManager{
		ManagedBy:         "other",
		ManagedByName:     &name,
		ManagedAllowEdits: allowEdits,
	}
	tool := strings.ToLower(c.dashboardManager)
	if tool == "terraform" || tool == "pulumi" {
		m.ManagedBy, m.ManagedByName = tool, nil
	}
	return m
}

type DashboardSummary struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"project_id"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     *string `json:"updated_at"`
	CreatedByName *string `json:"created_by_name"`
	UpdatedByName *string `json:"updated_by_name"`
	DashboardName string  `json:"dashboard_name"`
	DashboardSlug string  `json:"dashboard_slug"`
}

type Dashboard struct {
	ID            string          `json:"id"`
	ProjectID     string          `json:"project_id"`
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     *string         `json:"updated_at"`
	CreatedByName *string         `json:"created_by_name"`
	UpdatedByName *string         `json:"updated_by_name"`
	DashboardName string          `json:"dashboard_name"`
	DashboardSlug string          `json:"dashboard_slug"`
	Definition    json.RawMessage `json:"definition"`
	// Backends without managed dashboards leave these out.
	ManagedBy         *string `json:"managed_by"`
	ManagedAllowEdits *bool   `json:"managed_allow_edits"`
}

type GetDashboardResponse struct {
	Dashboard json.RawMessage `json:"dashboard"`
}

// CreateDashboard, GetDashboard, and UpdateDashboard use the generated OpenAPI
// request builders for paths and query parameters while preserving opaque
// json.RawMessage payloads for Perses dashboard definitions (and optional
// *bool for managed_allow_edits on older backends). Round-tripping arbitrary
// user-supplied Perses JSON through strict generated structs would silently
// drop unknown or newer panel fields.
func (c *APIClient) CreateDashboard(ctx context.Context, projectID string, in DashboardCreateRequest) (*Dashboard, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	return createOpenAPI[Dashboard](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateDashboardV1ProjectsProjectIdDashboardsPostRequestWithBody(
			server, projectID, "application/json", bytes.NewReader(payload))
	}, http.StatusOK, http.StatusCreated)
}

func (c *APIClient) GetDashboard(ctx context.Context, projectID, dashboardID string) (*GetDashboardResponse, error) {
	return callOpenAPI[GetDashboardResponse](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetDashboardV1ProjectsProjectIdDashboardsDashboardIdGetRequest(
			server, projectID, dashboardID)
	})
}

func (c *APIClient) UpdateDashboard(ctx context.Context, projectID, dashboardID string, in DashboardUpdateRequest) (*Dashboard, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	var params *openapi.UpdateDashboardV1ProjectsProjectIdDashboardsDashboardIdPutParams
	if in.ReplaceLayout {
		replaceLayout := true
		params = &openapi.UpdateDashboardV1ProjectsProjectIdDashboardsDashboardIdPutParams{
			ReplaceLayout: &replaceLayout,
		}
	}
	return callOpenAPI[Dashboard](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateDashboardV1ProjectsProjectIdDashboardsDashboardIdPutRequestWithBody(
			server, projectID, dashboardID, params, "application/json", bytes.NewReader(payload))
	})
}

func (c *APIClient) DeleteDashboard(ctx context.Context, projectID, dashboardID string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteDashboardV1ProjectsProjectIdDashboardsDashboardIdDeleteRequest(
			server, projectID, dashboardID)
	})
}

func (c *APIClient) ListDashboards(ctx context.Context, projectID string) ([]DashboardSummary, error) {
	items, err := listOpenAPI[openapi.DashboardSummary](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListDashboardsV1ProjectsProjectIdDashboardsGetRequest(server, projectID)
	})
	if err != nil {
		return nil, err
	}
	out := make([]DashboardSummary, len(items))
	for i, d := range items {
		out[i] = DashboardSummary{
			ID:            d.Id,
			ProjectID:     d.ProjectId,
			CreatedAt:     d.CreatedAt,
			UpdatedAt:     nullablePtr(d.UpdatedAt),
			CreatedByName: nullablePtr(d.CreatedByName),
			UpdatedByName: nullablePtr(d.UpdatedByName),
			DashboardName: d.DashboardName,
			DashboardSlug: d.DashboardSlug,
		}
	}
	return out, nil
}
