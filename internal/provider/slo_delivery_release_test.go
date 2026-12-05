// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	sloDeliveryProjectID     = "018f45c0-3cab-7b2f-a8f7-8a0b55a75100"
	sloDeliverySloID         = "018f45c0-3cab-7b2f-a8f7-8a0b55a75101"
	sloDeliveryPagerdutyID   = "018f45c0-3cab-7b2f-a8f7-8a0b55a75201"
	sloDeliveryIncidentsID   = "018f45c0-3cab-7b2f-a8f7-8a0b55a75202"
	sloDeliveryReliabilityID = "018f45c0-3cab-7b2f-a8f7-8a0b55a75203"
)

var sloDeliveryTierAlertIDs = map[string]string{
	"fast":   "018f45c0-3cab-7b2f-a8f7-8a0b55a75301",
	"medium": "018f45c0-3cab-7b2f-a8f7-8a0b55a75302",
	"slow":   "018f45c0-3cab-7b2f-a8f7-8a0b55a75303",
}

func TestSloDeliveryApplied(t *testing.T) {
	t.Parallel()

	sent := &logclient.SloAlertsDelivery{
		Fast: &logclient.SloTierDelivery{
			ChannelAssignments: []logclient.ChannelAssignment{testPagerduty, testIncidents},
		},
		Slow: &logclient.SloTierDelivery{ChannelAssignments: []logclient.ChannelAssignment{}},
	}
	for _, tt := range []struct {
		name      string
		sent      *logclient.SloAlertsDelivery
		got       *logclient.SloTierAlerts
		wantTiers string
	}{
		{"nothing sent", nil, nil, ""},
		{
			"every sent tier applied, in another order, with an unsent tier that differs",
			sent,
			sloReadWithTiers(
				[]logclient.ChannelAssignment{testIncidents, testPagerduty},
				[]logclient.ChannelAssignment{testReliability},
				nil,
			).Alerts,
			"",
		},
		{"no alerts in the response", sent, nil, "does not return per-tier `alerts`"},
		{
			"alerts in the response without the sent channels",
			sent,
			sloReadWithTiers(nil, nil, nil).Alerts,
			"the `fast` tier alert",
		},
		{
			"a different schedule",
			sent,
			sloReadWithTiers(
				[]logclient.ChannelAssignment{testPagerduty, {ChannelID: "incidents"}},
				nil,
				nil,
			).Alerts,
			"the `fast` tier alert",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			diags := sloDeliveryApplied(tt.sent, tt.got)
			if tt.wantTiers == "" {
				if diags.HasError() {
					t.Fatalf("unexpected diagnostics: %v", diags)
				}
				return
			}
			if !diags.HasError() {
				t.Fatal("expected an error")
			}
			detail := diags[0].Detail()
			if !strings.Contains(detail, tt.wantTiers) || !strings.Contains(detail, sloDeliveryRelease) {
				t.Fatalf("detail = %q", detail)
			}
		})
	}
}

// fakeSloLogfire serves the SLO routes as a Logfire release of the given
// behaviour does, and appends the body of every SLO create request to creates
// when it is not nil. It returns the server URL.
//   - "no-alerts": SLO responses have no `alerts` (before tier alerts).
//   - "ignores-alerts": responses list the tier alerts, but writes ignore
//     `alerts`, so every alert keeps no channels (v2026-09-22.02).
//   - "applies-alerts": writes set the named tiers' channels.
func fakeSloLogfire(t *testing.T, behaviour string, creates *[]map[string]any) string {
	t.Helper()
	var mu sync.Mutex
	var slo map[string]any
	channels := map[string]any{}
	for _, tier := range sloTiers {
		channels[tier] = []any{}
	}
	respond := func(w http.ResponseWriter, status int) {
		body := map[string]any{}
		for k, v := range slo {
			body[k] = v
		}
		if behaviour != "no-alerts" {
			alerts := map[string]any{}
			for _, tier := range sloTiers {
				severity := "page"
				if tier == "slow" {
					severity = "ticket"
				}
				alerts[tier] = map[string]any{
					"alert_id": sloDeliveryTierAlertIDs[tier], "severity": severity, "viable": true,
					"channel_assignments": channels[tier],
				}
			}
			body["alerts"] = alerts
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	var opts []openapitest.Option
	if behaviour == "no-alerts" {
		// Legacy release simulation intentionally omits the `alerts` object required in current OpenAPI.
		opts = append(opts, openapitest.SkipResponse(func(_ *http.Request, resp *http.Response) bool {
			return resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated
		}))
	}
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		const collection = "/api/v1/projects/" + sloDeliveryProjectID + "/slos/"
		var in map[string]any
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			raw, _ := io.ReadAll(r.Body)
			var delivery struct {
				Alerts map[string]struct {
					ChannelAssignments []map[string]any `json:"channel_assignments"`
				} `json:"alerts"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				t.Errorf("request body: %v", err)
			}
			if err := json.Unmarshal(raw, &delivery); err != nil {
				t.Errorf("request alerts: %v", err)
			}
			if r.Method == http.MethodPost {
				// A new SLO's alerts start with no channels.
				for _, tier := range sloTiers {
					channels[tier] = []any{}
				}
				if creates != nil {
					*creates = append(*creates, in)
				}
			}
			if behaviour == "applies-alerts" {
				for tier, d := range delivery.Alerts {
					normalized := make([]any, 0, len(d.ChannelAssignments))
					for _, a := range d.ChannelAssignments {
						entry := map[string]any{
							"channel_id":  a["channel_id"],
							"schedule_id": a["schedule_id"],
						}
						normalized = append(normalized, entry)
					}
					channels[tier] = normalized
				}
			}
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == collection:
			slo = map[string]any{
				"id": sloDeliverySloID, "project_id": sloDeliveryProjectID, "scope_kind": "service", "scope_value": in["scope_value"],
				"name": in["name"], "description": nil, "source": "records", "metric_aggregation": "additive",
				"total_query": in["total_query"], "bad_query": in["bad_query"], "threshold": nil, "comparison": nil,
				"target_percent": "99.9000", "rolling_window": "P30D", "environments": []string{},
				"created_at": "2026-09-22T00:00:00Z", "updated_at": nil,
				"created_by_name": nil, "updated_by_name": nil,
				"current_sli_percent": nil, "budget_remaining_percent": nil, "last_checked_at": nil,
				"predicate_version": 1,
			}
			respond(w, http.StatusCreated)
		case (r.Method == http.MethodGet || r.Method == http.MethodPatch) &&
			r.URL.Path == collection+sloDeliverySloID+"/" && slo != nil:
			respond(w, http.StatusOK)
		case r.Method == http.MethodDelete && r.URL.Path == collection+sloDeliverySloID+"/":
			slo = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}), opts...)
	return server.URL
}

const testSloFastChannels = `
  alerts = {
    fast = { channel_assignments = [{ channel_id = "` + sloDeliveryPagerdutyID + `" }] }
  }
`

const testSloEveryTierChannels = `
  alerts = {
    fast   = { channel_assignments = [{ channel_id = "` + sloDeliveryPagerdutyID + `" }] }
    medium = { channel_assignments = [{ channel_id = "` + sloDeliveryIncidentsID + `" }] }
    slow   = { channel_assignments = [{ channel_id = "` + sloDeliveryReliabilityID + `" }] }
  }
`

func testSloDeliveryReleaseConfig(baseURL, alerts string) string {
	return fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "test-token"
}

resource "logfire_slo" "test" {
  project_id     = "`+sloDeliveryProjectID+`"
  scope_value    = "payments-api"
  name           = "payments"
  total_query    = "parent_span_id IS NULL"
  bad_query      = "otel_status_code = 'ERROR'"
  target_percent = "99.9"
  rolling_window = "30d"
%s}
`, baseURL, alerts)
}

func runSloSteps(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

func sloEmptyPlan() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
}

func sloTierCheck(tier, attribute string, value knownvalue.Check) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(
		"logfire_slo.test",
		tfjsonpath.New("alerts").AtMapKey(tier).AtMapKey(attribute),
		value,
	)
}

// TestSloDeliveryOnOlderLogfire applies SLO channels against Logfire releases
// that do not set them, on create and on an update that adds them. The apply
// must fail, instead of saving the SLO with alerts that notify no channel.
func TestSloDeliveryOnOlderLogfire(t *testing.T) {
	tooOld := regexp.MustCompile(`Logfire release too old for SLO channel assignments`)
	for _, behaviour := range []string{"no-alerts", "ignores-alerts"} {
		t.Run(behaviour+"/create", func(t *testing.T) {
			url := fakeSloLogfire(t, behaviour, nil)
			runSloSteps(t, resource.TestStep{
				Config:      testSloDeliveryReleaseConfig(url, testSloFastChannels),
				ExpectError: tooOld,
			})
		})
		t.Run(behaviour+"/update", func(t *testing.T) {
			url := fakeSloLogfire(t, behaviour, nil)
			runSloSteps(
				t,
				resource.TestStep{Config: testSloDeliveryReleaseConfig(url, "")},
				resource.TestStep{
					Config:      testSloDeliveryReleaseConfig(url, testSloFastChannels),
					ExpectError: tooOld,
				},
			)
		})
	}

	t.Run("applies-alerts", func(t *testing.T) {
		url := fakeSloLogfire(t, "applies-alerts", nil)
		runSloSteps(t, resource.TestStep{
			Config: testSloDeliveryReleaseConfig(url, testSloFastChannels),
			ConfigStateChecks: []statecheck.StateCheck{
				sloTierCheck("fast", "channel_assignments", knownvalue.SetSizeExact(1)),
			},
		})
	})
}

// TestSloUnconfiguredTiersAreNotManaged checks that a tier, or the whole
// `alerts`, that is removed from the configuration plans no change and keeps
// its channels.
func TestSloUnconfiguredTiersAreNotManaged(t *testing.T) {
	url := fakeSloLogfire(t, "applies-alerts", nil)
	fastWithoutAssignments := `
  alerts = {
    fast = {}
  }
`
	runSloSteps(
		t,
		resource.TestStep{Config: testSloDeliveryReleaseConfig(url, testSloEveryTierChannels)},
		resource.TestStep{
			Config:           testSloDeliveryReleaseConfig(url, testSloFastChannels),
			ConfigPlanChecks: sloEmptyPlan(),
			ConfigStateChecks: []statecheck.StateCheck{
				sloTierCheck("slow", "channel_assignments", knownvalue.SetSizeExact(1)),
			},
		},
		resource.TestStep{
			// A tier object without channel_assignments also leaves its
			// current channels unmanaged.
			Config:           testSloDeliveryReleaseConfig(url, fastWithoutAssignments),
			ConfigPlanChecks: sloEmptyPlan(),
			ConfigStateChecks: []statecheck.StateCheck{
				sloTierCheck("fast", "channel_assignments", knownvalue.SetSizeExact(1)),
			},
		},
		resource.TestStep{
			Config:           testSloDeliveryReleaseConfig(url, ""),
			ConfigPlanChecks: sloEmptyPlan(),
		},
		resource.TestStep{
			Config:           testSloDeliveryReleaseConfig(url, "  alerts = null\n"),
			ConfigPlanChecks: sloEmptyPlan(),
		},
	)
}

// TestSloConfiguredUnknownAssignmentsAreNotTakenFromState checks an update
// whose complete assignment set comes from another resource. It is unknown
// during planning, but configured: ModifyPlan must preserve it so Terraform can
// resolve and apply it, rather than substituting the old channels from state.
func TestSloConfiguredUnknownAssignmentsAreNotTakenFromState(t *testing.T) {
	for _, tt := range []struct {
		name       string
		alerts     string
		dependency string
	}{
		{
			name: "assignment set",
			alerts: `
  alerts = {
    fast = { channel_assignments = toset(terraform_data.assignments.output) }
  }
			`,
			dependency: `
resource "terraform_data" "assignments" {
  input = [{ channel_id = "` + sloDeliveryIncidentsID + `" }]
}
			`,
		},
		{
			name: "tier object",
			alerts: `
  alerts = {
    fast = terraform_data.fast.output
  }
			`,
			dependency: `
resource "terraform_data" "fast" {
  input = { channel_assignments = [{ channel_id = "` + sloDeliveryIncidentsID + `" }] }
}
			`,
		},
		{
			name:   "alerts object",
			alerts: "  alerts = terraform_data.alerts.output\n",
			dependency: `
resource "terraform_data" "alerts" {
  input = {
    fast = { channel_assignments = [{ channel_id = "` + sloDeliveryIncidentsID + `" }] }
  }
}
			`,
		},
		{
			name: "nested schedule ID",
			alerts: `
  alerts = {
    fast = {
      channel_assignments = [{
        channel_id  = "` + sloDeliveryIncidentsID + `"
        schedule_id = terraform_data.schedule.id
      }]
    }
  }
			`,
			dependency: `
resource "terraform_data" "schedule" {
  input = "office-hours"
}
			`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			url := fakeSloLogfire(t, "applies-alerts", nil)
			withUnknown := testSloDeliveryReleaseConfig(url, tt.alerts) + tt.dependency
			runSloSteps(
				t,
				resource.TestStep{Config: testSloDeliveryReleaseConfig(url, testSloFastChannels)},
				resource.TestStep{Config: withUnknown},
				resource.TestStep{Config: withUnknown, ConfigPlanChecks: sloEmptyPlan()},
			)
		})
	}
}

func TestSloPlanAlerts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	state := sloStateFrom(t, sloReadWithTiers(
		[]logclient.ChannelAssignment{testPagerduty},
		[]logclient.ChannelAssignment{testIncidents},
		[]logclient.ChannelAssignment{testReliability},
	))
	stateMedium := sloTier(t, state, "medium")

	// What Terraform plans for `alerts = { fast = { channel_assignments = ... } }`
	// on an update: every computed value, and every other tier, unknown.
	assignments := testChannelAssignments(t, testPagerduty, testIncidents)
	nullTier := types.ObjectNull(sloTierAttrTypes)
	unknownTier := types.ObjectUnknown(sloTierAttrTypes)
	config := sloAlertsObject(t, sloTierObject(t, assignments, false), nullTier, nullTier)
	plan := sloAlertsObject(t, sloTierObject(t, assignments, true), unknownTier, unknownTier)

	for _, tt := range []struct {
		name          string
		targetChanged bool
		wantViable    types.Bool
	}{
		{"same target keeps viable", false, types.BoolValue(true)},
		{"changed target leaves viable unknown", true, types.BoolUnknown()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, diags := sloPlanAlerts(ctx, config, plan, state.Alerts, tt.targetChanged)
			if diags.HasError() {
				t.Fatal(diags)
			}
			m := state
			m.Alerts = got
			f := sloTier(t, m, "fast")
			if !f.ChannelAssignments.Equal(assignments) || f.AlertID.ValueString() != "alert-fast" ||
				f.Severity.ValueString() != "page" || !f.Viable.Equal(tt.wantViable) {
				t.Fatalf("fast: got %+v", f)
			}
			medium := sloTier(t, m, "medium")
			if !medium.ChannelAssignments.Equal(stateMedium.ChannelAssignments) ||
				!medium.AlertID.Equal(stateMedium.AlertID) || !medium.Viable.Equal(tt.wantViable) {
				t.Fatalf("medium: got %+v", medium)
			}
		})
	}
}

// TestSloReplacementWithoutAlertsSendsNoChannels replaces an SLO whose tiers
// have channels, with `alerts` removed from the configuration in the same
// change. The new SLO must be created without the old SLO's channels.
func TestSloReplacementWithoutAlertsSendsNoChannels(t *testing.T) {
	var creates []map[string]any
	url := fakeSloLogfire(t, "applies-alerts", &creates)
	replaced := strings.Replace(testSloDeliveryReleaseConfig(url, ""), `"payments-api"`, `"orders-api"`, 1)
	runSloSteps(
		t,
		resource.TestStep{Config: testSloDeliveryReleaseConfig(url, testSloEveryTierChannels)},
		resource.TestStep{
			Config: replaced,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("logfire_slo.test", plancheck.ResourceActionDestroyBeforeCreate),
				},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				sloTierCheck("fast", "channel_assignments", knownvalue.SetSizeExact(0)),
			},
		},
	)
	if len(creates) != 2 {
		t.Fatalf("got %d create requests, want 2", len(creates))
	}
	if alerts, ok := creates[1]["alerts"]; ok {
		t.Fatalf("the replacement create sent alerts %v, want none", alerts)
	}
}
