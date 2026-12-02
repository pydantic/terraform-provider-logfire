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
type (
	ScheduleWindow         = openapi.ScheduleWindow
	ScheduleWindowRequest  = openapi.ScheduleWindowRequest
	ScheduleRead           = openapi.ScheduleRead
	ScheduleCreate         = openapi.ScheduleCreateRequest
	ScheduleCreateTimezone = openapi.ScheduleCreateRequestTimezone
	ScheduleUpdate         = openapi.ScheduleUpdateRequest
	ScheduleUpdateTimezone = openapi.ScheduleUpdateRequestTimezone
)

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
			out, err := callOpenAPI[ScheduleRead](ctx, c, build, expected)
			if !isMissingRouteNotFound(err) {
				return out, err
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

// CreateSchedule is not retried automatically: schedules have no unique
// field, so a retry after a create that reached the server would add a
// second schedule.
func (c *APIClient) CreateSchedule(ctx context.Context, in ScheduleCreate) (*ScheduleRead, error) {
	ctx = disableAutomaticRetries(ctx)
	out, err := c.doSchedule(ctx, http.MethodPost, "", func(server string) (*http.Request, error) {
		return openapi.NewCreateScheduleV1NotificationWindowsPostRequest(server, in)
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
	return c.doSchedule(ctx, http.MethodPut, id, func(server string) (*http.Request, error) {
		return openapi.NewUpdateScheduleV1NotificationWindowsScheduleIdPutRequest(server, id, in)
	}, in, http.StatusOK)
}

func (c *APIClient) DeleteSchedule(ctx context.Context, id string) error {
	_, err := c.doSchedule(ctx, http.MethodDelete, id, func(server string) (*http.Request, error) {
		return openapi.NewDeleteScheduleV1NotificationWindowsScheduleIdDeleteRequest(server, id)
	}, nil, http.StatusNoContent)
	return err
}
