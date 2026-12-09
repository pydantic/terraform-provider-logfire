// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

type variableMockAPI struct {
	sync.Mutex
	projectID      string
	projectName    string
	projectDeleted bool
	nextSeq        int
	items          map[string]map[string]any
	requests       map[string]int
}

func newVariableMockAPI(t *testing.T) (*httptest.Server, *variableMockAPI) {
	t.Helper()
	const projectID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d101"
	const projectName = "demo-project"
	api := &variableMockAPI{
		projectID:   projectID,
		projectName: projectName,
		items:       map[string]map[string]any{},
		requests:    map[string]int{},
	}

	projectsListPath := "/api/v1/projects/"
	projectPath := fmt.Sprintf("/api/v1/projects/%s/", projectID)
	collectionPath := fmt.Sprintf("/api/v1/projects/%s/variable-definitions/", projectID)

	normalizeRollout := func(raw any, defaultLatest float64) map[string]any {
		if raw == nil {
			return map[string]any{"labels": map[string]any{}, "latest_weight": defaultLatest}
		}
		m, ok := raw.(map[string]any)
		if !ok {
			return map[string]any{"labels": map[string]any{}, "latest_weight": defaultLatest}
		}
		labels, _ := m["labels"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
		}
		lw := 0.0
		if v, ok := m["latest_weight"].(float64); ok {
			lw = v
		}
		return map[string]any{"labels": labels, "latest_weight": lw}
	}

	normalizeOverrides := func(raw any) []any {
		if raw == nil {
			return []any{}
		}
		list, ok := raw.([]any)
		if !ok {
			return []any{}
		}
		out := make([]any, 0, len(list))
		for _, elem := range list {
			m, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			conds, _ := m["conditions"].([]any)
			if conds == nil {
				conds = []any{}
			}
			out = append(out, map[string]any{
				"name":        m["name"],
				"description": m["description"],
				"conditions":  conds,
				"rollout":     normalizeRollout(m["rollout"], 0.0),
			})
		}
		return out
	}

	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		route := r.Method + " " + r.URL.Path
		api.requests[route]++

		if r.Method == http.MethodGet && r.URL.Path == projectsListPath {
			if api.projectDeleted {
				_ = json.NewEncoder(w).Encode([]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{testProjectListRead(projectID, projectName)})
			return
		}

		if r.Method == http.MethodGet && r.URL.Path == projectPath {
			if api.projectDeleted {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Project not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(testProjectListRead(projectID, projectName))
			return
		}

		if strings.HasPrefix(r.URL.Path, collectionPath) && api.projectDeleted {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"Project not accessible"}`))
			return
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == collectionPath:
			all := make([]map[string]any, 0, len(api.items))
			for _, item := range api.items {
				all = append(all, item)
			}
			sort.Slice(all, func(i, j int) bool {
				li, _ := all[i]["name"].(string)
				lj, _ := all[j]["name"].(string)
				return li < lj
			})
			// Exercise cursor pagination by returning 1 item per page when more than 1 exists.
			cursor := r.URL.Query().Get("cursor")
			start := 0
			if cursor != "" {
				for idx, item := range all {
					if name, _ := item["name"].(string); name > cursor {
						start = idx
						break
					}
					start = len(all)
				}
			}
			end := start + 1
			if end > len(all) {
				end = len(all)
			}
			page := all[start:end]
			var nextCursor any
			if end < len(all) && len(page) > 0 {
				nextCursor = page[len(page)-1]["name"]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"variable_definitions": page,
				"next_cursor":          nextCursor,
			})

		case r.Method == http.MethodPost && r.URL.Path == collectionPath:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("%s invalid JSON: %v", route, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			api.nextSeq++
			id := fmt.Sprintf("018f45c0-3cab-7b2f-a8f7-8a0b55a7d%03d", 200+api.nextSeq)
			external, _ := body["external"].(bool)
			item := map[string]any{
				"id":                     id,
				"project_id":             projectID,
				"name":                   body["name"],
				"description":            body["description"],
				"json_schema":            body["json_schema"],
				"template_inputs_schema": body["template_inputs_schema"],
				"type_id":                body["type_id"],
				"type_name":              nil,
				"external":               external,
				"aliases":                body["aliases"],
				"example":                body["example"],
				"rollout":                normalizeRollout(body["rollout"], 1.0),
				"overrides":              normalizeOverrides(body["overrides"]),
				"created_at":             "2026-12-09T00:00:00Z",
				"updated_at":             "2026-12-09T00:00:00Z",
			}
			api.items[id] = item
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(item)

		case strings.HasPrefix(r.URL.Path, collectionPath):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, collectionPath), "/")
			item, ok := api.items[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Variable definition not found in this project."}`))
				return
			}
			switch r.Method {
			case http.MethodGet:
				_ = json.NewEncoder(w).Encode(item)
			case http.MethodPatch:
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("%s invalid JSON: %v", route, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				for _, k := range []string{"name", "description", "json_schema", "template_inputs_schema", "type_id", "external", "aliases", "example"} {
					if v, present := body[k]; present {
						item[k] = v
					}
				}
				if v, present := body["rollout"]; present {
					item["rollout"] = normalizeRollout(v, 0.0)
				}
				if v, present := body["overrides"]; present {
					item["overrides"] = normalizeOverrides(v)
				}
				item["updated_at"] = "2026-12-09T00:05:00Z"
				_ = json.NewEncoder(w).Encode(item)
			case http.MethodDelete:
				delete(api.items, id)
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}

		default:
			t.Errorf("unexpected request %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return server, api
}

func TestLifecycleVariable(t *testing.T) {
	server, api := newVariableMockAPI(t)
	// Seed a sibling variable so paginated name-based import traverses multiple pages.
	api.items["018f45c0-3cab-7b2f-a8f7-8a0b55a7d199"] = map[string]any{
		"id":                     "018f45c0-3cab-7b2f-a8f7-8a0b55a7d199",
		"project_id":             api.projectID,
		"name":                   "aaa_unrelated_var",
		"description":            nil,
		"json_schema":            nil,
		"template_inputs_schema": nil,
		"type_id":                nil,
		"type_name":              nil,
		"external":               false,
		"aliases":                nil,
		"example":                nil,
		"rollout":                map[string]any{"labels": map[string]any{}, "latest_weight": 1.0},
		"overrides":              []any{},
		"created_at":             "2026-12-09T00:00:00Z",
		"updated_at":             "2026-12-09T00:00:00Z",
	}

	providerCfg := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "test-token"
}
`, server.URL)

	// Multiline formatted JSON schema verifies jsontypes.Normalized produces zero plan drift
	// against the server's compact JSON serialization.
	step1Config := providerCfg + fmt.Sprintf(`
resource "logfire_variable" "test" {
  project_id  = %q
  name        = "checkout_config"
  description = "Checkout flag configuration"
  external    = true
  aliases     = ["legacy_checkout"]
  example     = "{\"enabled\": true}"

  json_schema = <<-JSON
    {
      "type": "object",
      "properties": {
        "enabled": {
          "type": "boolean"
        }
      },
      "required": ["enabled"]
    }
  JSON

  template_inputs_schema = jsonencode({
    type = "object"
    properties = {
      region = { type = "string" }
    }
  })

  rollout = {
    labels        = {}
    latest_weight = 0.5
  }

  overrides = [
    {
      name        = "QA override"
      description = "Match QA users"
      conditions = [
        {
          value_equals = {
            attribute = "env"
            value     = jsonencode("qa")
          }
        },
        {
          value_is_in = {
            attribute = "region"
            values    = [jsonencode("us"), jsonencode("eu")]
          }
        },
        {
          value_matches_regex = {
            attribute = "email"
            pattern   = "^.+@pydantic\\.dev$"
          }
        },
        {
          key_is_present = {
            attribute = "org_id"
          }
        },
      ]
      rollout = {
        labels        = {}
        latest_weight = 1.0
      }
    },
  ]
}
`, api.projectID)

	// Step 3: In-place name rename (UUID id stays identical; RequiresReplace MUST NOT fire).
	step3RenameConfig := strings.Replace(step1Config, `name        = "checkout_config"`, `name        = "checkout_config_v2"`, 1)

	// Step 4: Clear nullable fields via PATCH.
	step4ClearedConfig := providerCfg + fmt.Sprintf(`
resource "logfire_variable" "test" {
  project_id = %q
  name       = "checkout_config_v2"
  external   = false
}
`, api.projectID)

	const expectedID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7d201"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Phase 1: Create with multiline json_schema, external=true, aliases, rollout, overrides.
			{
				Config: step1Config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("logfire_variable.test", "id", expectedID),
					resource.TestCheckResourceAttr("logfire_variable.test", "name", "checkout_config"),
					resource.TestCheckResourceAttr("logfire_variable.test", "description", "Checkout flag configuration"),
					resource.TestCheckResourceAttr("logfire_variable.test", "external", "true"),
					resource.TestCheckResourceAttr("logfire_variable.test", "aliases.#", "1"),
					resource.TestCheckResourceAttr("logfire_variable.test", "aliases.0", "legacy_checkout"),
					resource.TestCheckResourceAttr("logfire_variable.test", "rollout.latest_weight", "0.5"),
					resource.TestCheckResourceAttr("logfire_variable.test", "overrides.#", "1"),
					resource.TestCheckResourceAttr("logfire_variable.test", "overrides.0.conditions.#", "4"),
				),
			},
			// Phase 2: No-op re-plan (zero drift despite formatted multiline json_schema).
			{
				Config:   step1Config,
				PlanOnly: true,
			},
			// Phase 3: In-place name rename (Update in-place, NOT Replace; UUID stays unchanged).
			{
				Config: step3RenameConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("logfire_variable.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("logfire_variable.test", "id", expectedID),
					resource.TestCheckResourceAttr("logfire_variable.test", "name", "checkout_config_v2"),
				),
			},
			// Phase 4: Clear nullable fields via PATCH.
			{
				Config: step4ClearedConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("logfire_variable.test", "id", expectedID),
					resource.TestCheckNoResourceAttr("logfire_variable.test", "description"),
					resource.TestCheckNoResourceAttr("logfire_variable.test", "json_schema"),
					resource.TestCheckNoResourceAttr("logfire_variable.test", "template_inputs_schema"),
					resource.TestCheckNoResourceAttr("logfire_variable.test", "aliases.#"),
					resource.TestCheckNoResourceAttr("logfire_variable.test", "example"),
					resource.TestCheckResourceAttr("logfire_variable.test", "external", "false"),
					resource.TestCheckResourceAttr("logfire_variable.test", "rollout.latest_weight", "1"),
					resource.TestCheckResourceAttr("logfire_variable.test", "overrides.#", "0"),
				),
			},
			// Phase 5: Out-of-band drift detection & reconciliation.
			{
				PreConfig: func() {
					api.Lock()
					defer api.Unlock()
					api.items[expectedID]["description"] = "Drifted in UI"
					api.items[expectedID]["external"] = true
				},
				Config: step4ClearedConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("logfire_variable.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("logfire_variable.test", "description"),
					resource.TestCheckResourceAttr("logfire_variable.test", "external", "false"),
				),
			},
			// Phase 6a: ImportState by <project-name>/<variable-name> (traverses paginated list).
			{
				ResourceName:      "logfire_variable.test",
				ImportState:       true,
				ImportStateId:     api.projectName + "/checkout_config_v2",
				ImportStateVerify: true,
			},
			// Phase 6b: ImportState by <project-uuid>/<variable-uuid>.
			{
				ResourceName:      "logfire_variable.test",
				ImportState:       true,
				ImportStateId:     api.projectID + "/" + expectedID,
				ImportStateVerify: true,
			},
		},
	})

	api.Lock()
	defer api.Unlock()
	if _, exists := api.items[expectedID]; exists {
		t.Fatalf("expected variable %s to be deleted on destroy", expectedID)
	}
}

func TestLifecycleVariableDeletedProject403RemovesState(t *testing.T) {
	server, api := newVariableMockAPI(t)

	cfg := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "test-token"
}

resource "logfire_variable" "test" {
  project_id = %q
  name       = "ephemeral_var"
}
`, server.URL, api.projectID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr("logfire_variable.test", "name", "ephemeral_var"),
			},
			// Phase 7: Simulate project deletion (403 on variable GET + 404 on project GET) -> removes state & plans recreate.
			{
				PreConfig: func() {
					api.Lock()
					defer api.Unlock()
					api.projectDeleted = true
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			// Clean destroy with deleted project (403 treated as already deleted).
			{
				Config: fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "test-token"
}
`, server.URL),
			},
		},
	})
}
