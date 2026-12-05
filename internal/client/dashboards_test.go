// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func TestUpdateDashboardLayoutReplacementIsOptIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, query string
		replace     bool
	}{
		{"preserve layout", "", false},
		{"replace layout", "replace_layout=true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newServerClient(t, func(w http.ResponseWriter, req *http.Request) {
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Error(err)
				}
				if req.Method != http.MethodPut || req.URL.Path != "/api/v1/projects/"+testClientProjectID+"/dashboards/"+testClientDashboardID+"/" || req.URL.RawQuery != tc.query {
					t.Errorf("unexpected update request: %s %s", req.Method, req.URL)
				}
				const wantBody = `{"definition":{"kind":"Dashboard","spec":{"display":{"name":"Main"},"layouts":[],"panels":{}}}}`
				if string(body) != wantBody {
					t.Errorf("unexpected update body: %s", body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"`+testClientDashboardID+`","project_id":"`+testClientProjectID+`","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","created_by_name":null,"updated_by_name":null,"dashboard_name":"Main","dashboard_slug":"main","version":1,"managed_by":null,"managed_by_name":null,"managed_allow_edits":false,"definition":{"kind":"Dashboard","metadata":{"name":"Main","project":"test"},"spec":{"display":{"name":"Main"},"variables":[],"panels":{},"layouts":[]}}}`)
			})
			definition := json.RawMessage(`{"kind":"Dashboard","spec":{"display":{"name":"Main"},"layouts":[],"panels":{}}}`)
			out, err := client.UpdateDashboard(t.Context(), testClientProjectID, testClientDashboardID, DashboardUpdateRequest{Definition: &definition, ReplaceLayout: tc.replace})
			if err != nil {
				t.Fatal(err)
			}
			if out.ID != testClientDashboardID || out.DashboardName != "Main" {
				t.Fatalf("unexpected dashboard: %+v", out)
			}
		})
	}
}

func TestDashboardManagerNamesTheTool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool       string
		allowEdits bool
		want       string
	}{
		{"", true, `{"name":"Main","slug":"main","definition":{},"managed_by":"terraform","managed_allow_edits":true}`},
		{"Pulumi", false, `{"name":"Main","slug":"main","definition":{},"managed_by":"pulumi"}`},
		{"Crossplane", true, `{"name":"Main","slug":"main","definition":{},"managed_by":"other","managed_by_name":"Crossplane","managed_allow_edits":true}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			client, err := NewAPIClient("http://localhost", "test", nil, WithDashboardManager(tc.tool))
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(DashboardCreateRequest{
				Name: "Main", Slug: "main", Definition: json.RawMessage(`{}`),
				DashboardManager: client.DashboardManager(tc.allowEdits),
			})
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != tc.want {
				t.Fatalf("create body = %s, want %s", body, tc.want)
			}
		})
	}
}
