// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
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

func (c *APIClient) CreateDashboard(ctx context.Context, projectID string, in DashboardCreateRequest) (*Dashboard, error) {
	path := apiPath("projects", projectID, "dashboards")
	return create[Dashboard](ctx, c, path, in, http.StatusOK, http.StatusCreated)
}

func (c *APIClient) GetDashboard(ctx context.Context, projectID, dashboardID string) (*GetDashboardResponse, error) {
	path := apiPath("projects", projectID, "dashboards", dashboardID)
	return request[GetDashboardResponse](ctx, c, http.MethodGet, path, nil)
}

func (c *APIClient) UpdateDashboard(ctx context.Context, projectID, dashboardID string, in DashboardUpdateRequest) (*Dashboard, error) {
	path := apiPath("projects", projectID, "dashboards", dashboardID)
	if in.ReplaceLayout {
		path += "?replace_layout=true"
	}
	return request[Dashboard](ctx, c, http.MethodPut, path, in)
}

func (c *APIClient) DeleteDashboard(ctx context.Context, projectID, dashboardID string) error {
	return c.remove(ctx, apiPath("projects", projectID, "dashboards", dashboardID))
}

func (c *APIClient) ListDashboards(ctx context.Context, projectID string) ([]DashboardSummary, error) {
	return list[DashboardSummary](ctx, c, apiPath("projects", projectID, "dashboards"))
}
