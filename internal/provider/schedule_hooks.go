// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

var scheduleWindowObjectType = scheduleWindowModelType

// parseScheduleTime accepts the "HH:MM" and "HH:MM:SS" forms.
func parseScheduleTime(s string) (time.Time, bool) {
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// scheduleTimeValue returns the configured spelling when it denotes the same
// time as the API value, and otherwise the API value as "HH:MM" (or
// "HH:MM:SS" when it has seconds).
func scheduleTimeValue(api string, prior types.String) types.String {
	t, ok := parseScheduleTime(api)
	if !ok {
		return types.StringValue(api)
	}
	if p, ok := parseScheduleTime(prior.ValueString()); ok && p.Equal(t) {
		return prior
	}
	if t.Second() != 0 {
		return types.StringValue(t.Format("15:04:05"))
	}
	return types.StringValue(t.Format("15:04"))
}

var scheduleHooks = CRUDHooks[ScheduleModel]{
	WrapClient: func(c *logclient.APIClient) *logclient.APIClient {
		return c.WithLegacySchedulesFallback()
	},
	AfterFlatten: func(ctx context.Context, model *ScheduleModel, prior ScheduleModel, diags *diag.Diagnostics) {
		var current, prev []scheduleWindowModel
		if d := model.Windows.ElementsAs(ctx, &current, false); d.HasError() {
			diags.Append(d...)
			return
		}
		if !prior.Windows.IsNull() && !prior.Windows.IsUnknown() {
			if d := prior.Windows.ElementsAs(ctx, &prev, false); d.HasError() {
				diags.Append(d...)
				return
			}
		}
		for i := range current {
			priorStart, priorEnd := types.StringNull(), types.StringNull()
			if i < len(prev) {
				priorStart, priorEnd = prev[i].StartTime, prev[i].EndTime
			}
			current[i].StartTime = scheduleTimeValue(current[i].StartTime.ValueString(), priorStart)
			current[i].EndTime = scheduleTimeValue(current[i].EndTime.ValueString(), priorEnd)
		}
		list, d := types.ListValueFrom(ctx, scheduleWindowModelType, current)
		diags.Append(d...)
		if !d.HasError() {
			model.Windows = list
		}
	},
	ImportVerify: func(ctx context.Context, c *logclient.APIClient, id string) (string, error) {
		out, err := c.GetSchedule(ctx, id)
		if err != nil {
			if logclient.IsNotFoundError(err) {
				return "", fmt.Errorf("schedule %q not found in the credential's organization; import a schedule by its UUID", id)
			}
			return "", err
		}
		return out.Id, nil
	},
	WrapError: func(method, route string, err error) error {
		if method == http.MethodPost {
			return logclient.UnavailableIfMissingRoute(err, method, route, "v2026-09-23.01", "logfire-0.13.47")
		}
		return err
	},
}
