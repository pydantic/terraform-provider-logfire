// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// Schedules are organization-scoped. The API has no list route: a schedule is
// addressed by its ID. Update is a partial PUT that changes only the fields it
// names.

// ScheduleWindow is a time window in which a schedule delivers. Days are ISO
// weekday numbers (1 is Monday, 7 is Sunday) and times are 24-hour "HH:MM".
type ScheduleWindow struct {
	Days      []int64 `json:"days"`
	StartTime string  `json:"start_time"`
	EndTime   string  `json:"end_time"`
}

type ScheduleRead struct {
	ID             string           `json:"id"`
	OrganizationID string           `json:"organization_id"`
	Label          string           `json:"label"`
	Timezone       string           `json:"timezone"`
	Windows        []ScheduleWindow `json:"windows"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      *string          `json:"updated_at"`
}

type ScheduleCreate struct {
	Label    string           `json:"label"`
	Timezone string           `json:"timezone"`
	Windows  []ScheduleWindow `json:"windows"`
}

type ScheduleUpdate struct {
	Label    *string           `json:"label,omitempty"`
	Timezone *string           `json:"timezone,omitempty"`
	Windows  *[]ScheduleWindow `json:"windows,omitempty"`
}

const (
	notificationWindowsPath = "/api/v1/notification-windows/"
	legacySchedulesPath     = "/api/v1/schedules/"
)

// doSchedule calls the notification windows route. An instance that predates
// that route answers FastAPI's missing-route 404, and doSchedule then calls the
// deprecated /schedules/ route Logfire served before. A 404 never has an
// effect, so the second call is safe for every method. A 404 for a missing
// window is final, so a failed second call cannot hide it. Once the deprecated
// route has answered, later calls skip the new one. A POST addresses the
// collection and every other method addresses the item id.
func (c *APIClient) doSchedule(ctx context.Context, method, id string, in, out any, expected int) (*http.Response, error) {
	suffix := ""
	if method != http.MethodPost {
		suffix = url.PathEscape(id) + "/"
	}
	if !c.shared.legacySchedules.Load() {
		resp, err := c.doJSON(ctx, method, notificationWindowsPath+suffix, in, out, expected)
		if !isMissingRouteNotFound(err) {
			return resp, err
		}
	}
	resp, err := c.doJSON(ctx, method, legacySchedulesPath+suffix, in, out, expected)
	if err == nil {
		c.shared.legacySchedules.Store(true)
	}
	return resp, err
}

// CreateSchedule is not retried automatically: schedules have no unique
// field, so a retry after a create that reached the server would add a
// second schedule.
func (c *APIClient) CreateSchedule(ctx context.Context, in ScheduleCreate) (*ScheduleRead, error) {
	var out ScheduleRead
	ctx = disableAutomaticRetries(ctx)
	if _, err := c.doSchedule(ctx, http.MethodPost, "", in, &out, http.StatusCreated); err != nil {
		// Schedules have no list route and unknown ids live under /{id}/, so a
		// 404 on a create from both routes means the instance predates the
		// schedules API rather than an unknown schedule.
		return nil, unavailableIfNotFound(
			err, http.MethodPost, notificationWindowsPath, "v2026-09-23.01", "logfire-0.13.47")
	}
	return &out, nil
}

func (c *APIClient) GetSchedule(ctx context.Context, id string) (*ScheduleRead, error) {
	var out ScheduleRead
	if _, err := c.doSchedule(ctx, http.MethodGet, id, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *APIClient) UpdateSchedule(ctx context.Context, id string, in ScheduleUpdate) (*ScheduleRead, error) {
	var out ScheduleRead
	if _, err := c.doSchedule(ctx, http.MethodPut, id, in, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *APIClient) DeleteSchedule(ctx context.Context, id string) error {
	_, err := c.doSchedule(ctx, http.MethodDelete, id, nil, nil, http.StatusNoContent)
	return err
}
