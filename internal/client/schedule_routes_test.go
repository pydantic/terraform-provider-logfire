// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const (
	notificationWindowsRoute = "/api/v1/notification-windows/"
	legacySchedulesRoute     = "/api/v1/schedules/"
	missingScheduleID        = "018f45c0-3cab-7b2f-a8f7-8a0b55a70049"
)

// scheduleRoutesClient serves the schedule routes under the prefixes in serves, answers any
// other path as FastAPI answers a missing route, and records each "METHOD path" it receives.
// The schedule missingScheduleID does not exist.
func scheduleRoutesClient(t *testing.T, serves []string) (*APIClient, *[]string) {
	t.Helper()
	var calls []string
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.Path)
		status, body := http.StatusNotFound, `{"detail":"Not Found"}`
		if slices.ContainsFunc(serves, func(prefix string) bool { return strings.HasPrefix(req.URL.Path, prefix) }) {
			switch {
			case strings.HasSuffix(req.URL.Path, "/"+missingScheduleID+"/"):
				body = `{"detail":"No notification window with that ID in this organization."}`
			case req.Method == http.MethodPost:
				status, body = http.StatusCreated, testScheduleReadJSON(testClientScheduleID, "office hours", "UTC")
			case req.Method == http.MethodDelete:
				status, body = http.StatusNoContent, ""
			default:
				status, body = http.StatusOK, testScheduleReadJSON(testClientScheduleID, "office hours", "UTC")
			}
		}
		return stubResponse(req, status, body), nil
	})
	return c, &calls
}

func TestScheduleRoutes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		serves []string
		want   []string
	}{
		{
			name:   "current instance uses notification windows",
			serves: []string{notificationWindowsRoute},
			want: []string{
				"POST " + notificationWindowsRoute,
				"GET " + notificationWindowsRoute + testClientScheduleID + "/",
				"PUT " + notificationWindowsRoute + testClientScheduleID + "/",
				"DELETE " + notificationWindowsRoute + testClientScheduleID + "/",
			},
		},
		{
			name:   "older instance falls back once and then skips the missing route",
			serves: []string{legacySchedulesRoute},
			want: []string{
				"POST " + notificationWindowsRoute,
				"POST " + legacySchedulesRoute,
				"GET " + legacySchedulesRoute + testClientScheduleID + "/",
				"PUT " + legacySchedulesRoute + testClientScheduleID + "/",
				"DELETE " + legacySchedulesRoute + testClientScheduleID + "/",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, calls := scheduleRoutesClient(t, tc.serves)
			ctx := context.Background()
			if _, err := c.CreateSchedule(ctx, testScheduleCreate("office hours")); err != nil {
				t.Fatal(err)
			}
			if _, err := c.GetSchedule(ctx, testClientScheduleID); err != nil {
				t.Fatal(err)
			}
			if _, err := c.UpdateSchedule(ctx, testClientScheduleID, ScheduleUpdate{}); err != nil {
				t.Fatal(err)
			}
			if err := c.DeleteSchedule(ctx, testClientScheduleID); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(*calls, tc.want) {
				t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(*calls, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func TestScheduleMissingIDIsNotFound(t *testing.T) {
	t.Parallel()
	for _, serves := range [][]string{
		{notificationWindowsRoute},
		{legacySchedulesRoute},
		{notificationWindowsRoute, legacySchedulesRoute},
	} {
		c, calls := scheduleRoutesClient(t, serves)
		if _, err := c.GetSchedule(context.Background(), missingScheduleID); !IsNotFoundError(err) {
			t.Fatalf("serves %v: error %v; want a not-found error", serves, err)
		}
		// The window's own 404 is final, so a failure on the old route cannot replace it.
		if serves[0] == notificationWindowsRoute && len(*calls) != 1 {
			t.Fatalf("serves %v: requests %v; want only the notification windows route", serves, *calls)
		}
	}
}
