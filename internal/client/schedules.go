// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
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

// doSchedule calls the generated notification windows route. An instance that
// predates that route answers FastAPI's missing-route 404, and doSchedule then
// calls the deprecated /schedules/ route Logfire served before (which is
// excluded from the current OpenAPI schema). A 404 never has an effect, so the
// second call is safe for every method. A 404 for a missing window is final,
// so a failed second call cannot hide it. Once the deprecated route has
// answered, later calls skip the new one. A POST addresses the collection and
// every other method addresses the item id.
func (c *APIClient) doSchedule(
	ctx context.Context,
	method, id string,
	build func(server string) (*http.Request, error),
	legacyIn any,
	expected int,
) (*ScheduleRead, error) {
	if !c.shared.legacySchedules.Load() {
		if expected == http.StatusNoContent {
			err := c.execOpenAPI(ctx, build)
			if !isMissingRouteNotFound(err) {
				return nil, err
			}
		} else {
			out, err := callOpenAPI[openapi.ScheduleRead](ctx, c, build, expected)
			if !isMissingRouteNotFound(err) {
				if err != nil {
					return nil, err
				}
				return scheduleReadFromOpenAPI(*out), nil
			}
		}
	}

	suffix := ""
	if method != http.MethodPost {
		suffix = url.PathEscape(id) + "/"
	}
	var legacyOut *ScheduleRead
	var outTarget any
	if expected != http.StatusNoContent {
		legacyOut = new(ScheduleRead)
		outTarget = legacyOut
	}
	if err := c.doJSON(ctx, method, legacySchedulesPath+suffix, legacyIn, outTarget, expected); err != nil {
		return nil, err
	}
	c.shared.legacySchedules.Store(true)
	return legacyOut, nil
}

func scheduleWindowRequestsToOpenAPI(windows []ScheduleWindow) []openapi.ScheduleWindowRequest {
	if windows == nil {
		return nil
	}
	out := make([]openapi.ScheduleWindowRequest, len(windows))
	for i, w := range windows {
		var days []int
		if w.Days != nil {
			days = make([]int, len(w.Days))
			for j, d := range w.Days {
				days[j] = int(d)
			}
		}
		out[i] = openapi.ScheduleWindowRequest{
			Days:      days,
			StartTime: w.StartTime,
			EndTime:   w.EndTime,
		}
	}
	return out
}

func scheduleReadFromOpenAPI(s openapi.ScheduleRead) *ScheduleRead {
	var windows []ScheduleWindow
	if s.Windows != nil {
		windows = make([]ScheduleWindow, len(s.Windows))
		for i, w := range s.Windows {
			var days []int64
			if w.Days != nil {
				days = make([]int64, len(w.Days))
				for j, d := range w.Days {
					days[j] = int64(d)
				}
			}
			windows[i] = ScheduleWindow{
				Days:      days,
				StartTime: w.StartTime,
				EndTime:   w.EndTime,
			}
		}
	}
	return &ScheduleRead{
		ID:             s.Id,
		OrganizationID: s.OrganizationId,
		Label:          s.Label,
		Timezone:       string(s.Timezone),
		Windows:        windows,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      nullablePtr(s.UpdatedAt),
	}
}

// CreateSchedule is not retried automatically: schedules have no unique
// field, so a retry after a create that reached the server would add a
// second schedule.
func (c *APIClient) CreateSchedule(ctx context.Context, in ScheduleCreate) (*ScheduleRead, error) {
	ctx = disableAutomaticRetries(ctx)
	body := openapi.ScheduleCreateRequest{
		Label:    in.Label,
		Timezone: openapi.ScheduleCreateRequestTimezone(in.Timezone),
		Windows:  scheduleWindowRequestsToOpenAPI(in.Windows),
	}
	out, err := c.doSchedule(ctx, http.MethodPost, "", func(server string) (*http.Request, error) {
		return openapi.NewCreateScheduleV1NotificationWindowsPostRequest(server, body)
	}, in, http.StatusCreated)
	if err != nil {
		// Schedules have no list route and unknown ids live under /{id}/, so a
		// 404 on a create from both routes means the instance predates the
		// schedules API rather than an unknown schedule.
		return nil, unavailableIfNotFound(
			err, http.MethodPost, notificationWindowsPath, "v2026-09-23.01", "logfire-0.13.47")
	}
	return out, nil
}

func (c *APIClient) GetSchedule(ctx context.Context, id string) (*ScheduleRead, error) {
	return c.doSchedule(ctx, http.MethodGet, id, func(server string) (*http.Request, error) {
		return openapi.NewGetScheduleV1NotificationWindowsScheduleIdGetRequest(server, id)
	}, nil, http.StatusOK)
}

func (c *APIClient) UpdateSchedule(ctx context.Context, id string, in ScheduleUpdate) (*ScheduleRead, error) {
	body := openapi.ScheduleUpdateRequest{
		Label: in.Label,
	}
	if in.Timezone != nil {
		tz := openapi.ScheduleUpdateRequestTimezone(*in.Timezone)
		body.Timezone = &tz
	}
	if in.Windows != nil {
		ws := scheduleWindowRequestsToOpenAPI(*in.Windows)
		body.Windows = &ws
	}
	return c.doSchedule(ctx, http.MethodPut, id, func(server string) (*http.Request, error) {
		return openapi.NewUpdateScheduleV1NotificationWindowsScheduleIdPutRequest(server, id, body)
	}, in, http.StatusOK)
}

func (c *APIClient) DeleteSchedule(ctx context.Context, id string) error {
	_, err := c.doSchedule(ctx, http.MethodDelete, id, func(server string) (*http.Request, error) {
		return openapi.NewDeleteScheduleV1NotificationWindowsScheduleIdDeleteRequest(server, id)
	}, nil, http.StatusNoContent)
	return err
}
