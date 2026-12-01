// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
)

type AlertRead struct {
	ID             string             `json:"id"`
	OrganizationID string             `json:"organization_id"`
	ProjectID      string             `json:"project_id"`
	CreatedAt      string             `json:"created_at"`
	UpdatedAt      *string            `json:"updated_at"`
	CreatedByName  *string            `json:"created_by_name"`
	UpdatedByName  *string            `json:"updated_by_name"`
	Name           string             `json:"name"`
	Description    *string            `json:"description"`
	Query          string             `json:"query"`
	TimeWindow     string             `json:"time_window"`
	Frequency      string             `json:"frequency"`
	Watermark      string             `json:"watermark"`
	Environments   []string           `json:"environments"`
	Channels       []AlertChannelRead `json:"channels"`
	// ChannelAssignments is nil on a Logfire release that does not return
	// it. A present empty list decodes to an empty, non-nil slice.
	ChannelAssignments []ChannelAssignment `json:"channel_assignments"`
	NotifyWhen         string              `json:"notify_when"`
	Active             bool                `json:"active"`
	LastRun            *string             `json:"last_run,omitempty"`
	HasMatches         *bool               `json:"has_matches,omitempty"`
	HasErrors          *bool               `json:"has_errors,omitempty"`
	Result             json.RawMessage     `json:"result,omitempty"`
	ResultLength       *int                `json:"result_length,omitempty"`
	// InstancePolicy is nil when the alert evaluates its whole result as one,
	// and on a Logfire release that predates instance policies.
	InstancePolicy *AlertInstancePolicy `json:"instance_policy"`
}

// AlertInstancePolicy makes an alert track each result row as its own
// occurrence, keyed by the identity columns. The API requires ContinuityRuns
// but deprecates it and ignores it when it settles occurrences.
type AlertInstancePolicy struct {
	IdentityColumns []string `json:"identity_columns"`
	PendingRuns     int64    `json:"pending_runs"`
	MissingRuns     int64    `json:"missing_runs"`
	MissingBehavior string   `json:"missing_behavior"`
	ContinuityRuns  int64    `json:"continuity_runs"`
}

// ChannelAssignment is the API's `AlertChannelAssignment`: one channel an
// alert notifies, optionally limited to the windows of a delivery schedule.
// Normal alerts and SLO burn-rate alerts use the same type.
type ChannelAssignment struct {
	ChannelID  string  `json:"channel_id"`
	ScheduleID *string `json:"schedule_id,omitempty"`
}

type AlertChannelRead struct {
	ChannelRead
	ScheduleID *string `json:"schedule_id"`
}

type AlertCreate struct {
	Name               string               `json:"name"`
	Description        *string              `json:"description"`
	Active             *bool                `json:"active,omitempty"`
	Query              string               `json:"query"`
	TimeWindow         string               `json:"time_window"`
	Frequency          string               `json:"frequency"`
	Watermark          string               `json:"watermark"`
	Environments       []string             `json:"environments,omitempty"`
	ChannelAssignments []ChannelAssignment  `json:"channel_assignments"`
	NotifyWhen         string               `json:"notify_when"`
	InstancePolicy     *AlertInstancePolicy `json:"instance_policy,omitempty"`
}

type AlertUpdate struct {
	Name               *string              `json:"name,omitempty"`
	Description        *string              `json:"description,omitempty"`
	TimeWindow         *string              `json:"time_window,omitempty"`
	Frequency          *string              `json:"frequency,omitempty"`
	Watermark          *string              `json:"watermark,omitempty"`
	Active             *bool                `json:"active,omitempty"`
	Query              *string              `json:"query,omitempty"`
	Environments       *[]string            `json:"environments,omitempty"`
	ChannelAssignments *[]ChannelAssignment `json:"channel_assignments,omitempty"`
	NotifyWhen         *string              `json:"notify_when,omitempty"`
	// InstancePolicy replaces the policy when set, clears it when explicitly
	// null, and leaves the stored policy unchanged when unset.
	InstancePolicy NullableField[AlertInstancePolicy] `json:"instance_policy,omitzero"`
}

func (c *APIClient) CreateAlert(ctx context.Context, projectID string, in AlertCreate) (*AlertRead, error) {
	path := apiPath("projects", projectID, "alerts")
	return create[AlertRead](ctx, c, path, in, http.StatusCreated)
}

func (c *APIClient) GetAlert(ctx context.Context, projectID, id string) (*AlertRead, error) {
	return request[AlertRead](ctx, c, http.MethodGet, apiPath("projects", projectID, "alerts", id), nil)
}

func (c *APIClient) UpdateAlert(ctx context.Context, projectID, id string, in AlertUpdate) (*AlertRead, error) {
	path := apiPath("projects", projectID, "alerts", id)
	return request[AlertRead](ctx, c, http.MethodPut, path, in)
}

func (c *APIClient) DeleteAlert(ctx context.Context, projectID, id string) error {
	return c.remove(ctx, apiPath("projects", projectID, "alerts", id))
}

func (c *APIClient) ListAlerts(ctx context.Context, projectID string) ([]AlertRead, error) {
	return list[AlertRead](ctx, c, apiPath("projects", projectID, "alerts"))
}
