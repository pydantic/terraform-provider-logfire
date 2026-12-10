// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	variableTestProjectID   = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed55"
	variableTestProjectName = "demo-variables"
	variableTestTypeID      = "01950a1c-0000-7000-8000-000000000099"
	variableTestTypeName    = "ThresholdConfig"
)

type fakeVariableDef struct {
	ID                   string         `json:"id"`
	ProjectID            string         `json:"project_id"`
	Name                 string         `json:"name"`
	Description          *string        `json:"description"`
	JSONSchema           map[string]any `json:"json_schema"`
	TemplateInputsSchema map[string]any `json:"template_inputs_schema"`
	TypeID               *string        `json:"type_id"`
	TypeName             *string        `json:"type_name"`
	External             bool           `json:"external"`
	Aliases              *[]string      `json:"aliases"`
	Example              *string        `json:"example"`
	CreatedAt            string         `json:"created_at"`
	UpdatedAt            string         `json:"updated_at"`
}

type variableAPI struct {
	sync.Mutex
	items          map[string]*fakeVariableDef
	seq            int
	patchCount     int
	projectDeleted bool
	pageSize       int
}

func newVariableAPI(t *testing.T) (*httptest.Server, *variableAPI) {
	t.Helper()
	api := &variableAPI{
		items:    map[string]*fakeVariableDef{},
		pageSize: 1, // Force multi-page cursor pagination during import tests.
	}
	basePath := "/api/v1/projects/" + variableTestProjectID + "/variable-definitions/"
	projectPath := "/api/v1/projects/" + variableTestProjectID + "/"

	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if serveOrgToken(w, r) {
			return
		}

		// Project lookup endpoints (used by importProjectItem and projectMissing).
		if r.URL.Path == "/api/v1/projects/" && r.Method == http.MethodGet {
			if api.projectDeleted {
				_ = json.NewEncoder(w).Encode([]any{})
				return
			}
			_ = json.NewEncoder(w).Encode([]any{testProjectListRead(variableTestProjectID, variableTestProjectName)})
			return
		}
		if r.URL.Path == projectPath && r.Method == http.MethodGet {
			if api.projectDeleted {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(testProjectListRead(variableTestProjectID, variableTestProjectName))
			return
		}

		if api.projectDeleted && strings.HasPrefix(r.URL.Path, basePath) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"Forbidden"}`))
			return
		}

		if r.URL.Path == basePath {
			switch r.Method {
			case http.MethodGet:
				sorted := make([]*fakeVariableDef, 0, len(api.items))
				for _, item := range api.items {
					sorted = append(sorted, item)
				}
				sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

				cursor := r.URL.Query().Get("cursor")
				start := 0
				if cursor != "" {
					for i, item := range sorted {
						if item.Name > cursor {
							start = i
							break
						}
						start = len(sorted)
					}
				}
				end := min(start+api.pageSize, len(sorted))
				var nextCursor *string
				if end < len(sorted) {
					next := sorted[end-1].Name
					nextCursor = &next
				}
				page := sorted[start:end]
				if page == nil {
					page = []*fakeVariableDef{}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"variable_definitions": page,
					"next_cursor":          nextCursor,
				})
				return
			case http.MethodPost:
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				api.seq++
				id := fmt.Sprintf("01950a1c-0000-7000-8000-%012d", api.seq)
				item := &fakeVariableDef{
					ID:        id,
					ProjectID: variableTestProjectID,
					CreatedAt: "2026-12-09T12:00:00Z",
					UpdatedAt: "2026-12-09T12:00:00Z",
				}
				if err := applyVariablePatch(item, body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"detail": err.Error()})
					return
				}
				api.items[id] = item
				w.Header().Set("Location", basePath+id+"/")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(item)
				return
			}
		}

		if strings.HasPrefix(r.URL.Path, basePath) && strings.HasSuffix(r.URL.Path, "/") {
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, basePath), "/")
			item, ok := api.items[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Variable definition not found in this project."}`))
				return
			}
			switch r.Method {
			case http.MethodGet:
				_ = json.NewEncoder(w).Encode(item)
				return
			case http.MethodPatch:
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if err := applyVariablePatch(item, body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"detail": err.Error()})
					return
				}
				api.patchCount++
				item.UpdatedAt = fmt.Sprintf("2026-12-09T12:00:%02dZ", api.patchCount)
				_ = json.NewEncoder(w).Encode(item)
				return
			case http.MethodDelete:
				delete(api.items, id)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	return server, api
}

func applyVariablePatch(item *fakeVariableDef, body map[string]json.RawMessage) error {
	if raw, ok := body["name"]; ok {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			return err
		}
		item.Name = name
	}
	if raw, ok := body["description"]; ok {
		if string(raw) == "null" {
			item.Description = nil
		} else {
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			item.Description = &v
		}
	}
	if raw, ok := body["type_id"]; ok {
		if string(raw) == "null" {
			item.TypeID = nil
			item.TypeName = nil
		} else {
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			item.TypeID = &v
			tn := variableTestTypeName
			item.TypeName = &tn
			item.JSONSchema = nil
		}
	}
	if raw, ok := body["json_schema"]; ok {
		if string(raw) == "null" {
			item.JSONSchema = nil
		} else {
			if item.TypeID != nil {
				return fmt.Errorf("cannot specify both type_id and json_schema")
			}
			var v map[string]any
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			item.JSONSchema = v
		}
	}
	if raw, ok := body["template_inputs_schema"]; ok {
		if string(raw) == "null" {
			item.TemplateInputsSchema = nil
		} else {
			var v map[string]any
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			item.TemplateInputsSchema = v
		}
	}
	if raw, ok := body["external"]; ok {
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		item.External = v
	}
	if raw, ok := body["aliases"]; ok {
		if string(raw) == "null" {
			item.Aliases = nil
		} else {
			var v []string
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			item.Aliases = &v
		}
	}
	if raw, ok := body["example"]; ok {
		if string(raw) == "null" {
			item.Example = nil
		} else {
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			item.Example = &v
		}
	}
	return nil
}

func TestLifecycleVariable(t *testing.T) {
	t.Parallel()
	server, api := newVariableAPI(t)

	// Seed a second variable so list pagination during import spans multiple pages.
	api.items["01950a1c-0000-7000-8000-0000000000aa"] = &fakeVariableDef{
		ID:        "01950a1c-0000-7000-8000-0000000000aa",
		ProjectID: variableTestProjectID,
		Name:      "aaa_seed_var",
		CreatedAt: "2026-12-09T11:00:00Z",
		UpdatedAt: "2026-12-09T11:00:00Z",
	}

	var createdID string

	initialConfig := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "pylf_v2_us_test_token"
}

resource "logfire_variable" "this" {
  project_id  = %q
  name        = "feature_rollout"
  description = "Initial variable description"
  external    = true
  aliases     = ["legacy_rollout", "old_rollout"]
  example     = "{\"enabled\":true}"

  json_schema = <<-JSON
    {
      "type": "object",
      "properties": {
        "enabled": { "type": "boolean" }
      }
    }
  JSON

  template_inputs_schema = jsonencode({
    type = "object"
    properties = {
      region = { type = "string" }
    }
  })
}
`, server.URL, variableTestProjectID)

	renamedTypedConfig := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "pylf_v2_us_test_token"
}

resource "logfire_variable" "this" {
  project_id  = %q
  name        = "renamed_rollout"
  description = "Updated description"
  type_id     = %q
  external    = false
  aliases     = ["renamed_alias"]
  example     = "{\"enabled\":false}"
}
`, server.URL, variableTestProjectID, variableTestTypeID)

	clearedConfig := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "pylf_v2_us_test_token"
}

resource "logfire_variable" "this" {
  project_id = %q
  name       = "renamed_rollout"
}
`, server.URL, variableTestProjectID)

	runUnitTest(t,
		// 1. Create with formatted multiline JSON schema.
		resource.TestStep{
			Config: initialConfig,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrWith("logfire_variable.this", "id", func(val string) error {
					if val == "" {
						return fmt.Errorf("expected non-empty id")
					}
					createdID = val
					return nil
				}),
				resource.TestCheckResourceAttr("logfire_variable.this", "project_id", variableTestProjectID),
				resource.TestCheckResourceAttr("logfire_variable.this", "name", "feature_rollout"),
				resource.TestCheckResourceAttr("logfire_variable.this", "description", "Initial variable description"),
				resource.TestCheckResourceAttr("logfire_variable.this", "external", "true"),
				resource.TestCheckResourceAttr("logfire_variable.this", "aliases.#", "2"),
				resource.TestCheckResourceAttr("logfire_variable.this", "aliases.0", "legacy_rollout"),
				resource.TestCheckResourceAttr("logfire_variable.this", "example", `{"enabled":true}`),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "type_id"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "type_name"),
				resource.TestCheckResourceAttr("logfire_variable.this", "created_at", "2026-12-09T12:00:00Z"),
			),
		},
		// 2. Re-planning formatted multiline JSON against compact key-sorted API JSON is a no-op.
		resource.TestStep{
			Config: initialConfig,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		// 3. In-place rename and atomic switch from inline json_schema to type_id (no replacement).
		resource.TestStep{
			Config: renamedTypedConfig,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("logfire_variable.this", plancheck.ResourceActionUpdate),
				},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrWith("logfire_variable.this", "id", func(val string) error {
					if val != createdID {
						return fmt.Errorf("expected in-place update preserving id %s, got %s", createdID, val)
					}
					return nil
				}),
				resource.TestCheckResourceAttr("logfire_variable.this", "name", "renamed_rollout"),
				resource.TestCheckResourceAttr("logfire_variable.this", "description", "Updated description"),
				resource.TestCheckResourceAttr("logfire_variable.this", "type_id", variableTestTypeID),
				resource.TestCheckResourceAttr("logfire_variable.this", "type_name", variableTestTypeName),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "json_schema"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "template_inputs_schema"),
				resource.TestCheckResourceAttr("logfire_variable.this", "external", "false"),
				resource.TestCheckResourceAttr("logfire_variable.this", "aliases.#", "1"),
				resource.TestCheckResourceAttr("logfire_variable.this", "created_at", "2026-12-09T12:00:00Z"),
			),
		},
		// 4. Clear all nullable optional attributes via merge-patch nulls.
		resource.TestStep{
			Config: clearedConfig,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("logfire_variable.this", "name", "renamed_rollout"),
				resource.TestCheckResourceAttr("logfire_variable.this", "external", "false"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "description"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "type_id"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "type_name"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "json_schema"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "template_inputs_schema"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "aliases"),
				resource.TestCheckNoResourceAttr("logfire_variable.this", "example"),
			),
		},
		// 5. Out-of-band drift detection and reconciliation.
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				drifted := "drifted out of band"
				api.items[createdID].Description = &drifted
			},
			Config: clearedConfig,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("logfire_variable.this", plancheck.ResourceActionUpdate),
				},
			},
			Check: resource.TestCheckNoResourceAttr("logfire_variable.this", "description"),
		},
		// 6. Import by <project_name>/<variable_name> (spans multiple cursor pages).
		resource.TestStep{
			ResourceName:      "logfire_variable.this",
			ImportState:       true,
			ImportStateId:     variableTestProjectName + "/renamed_rollout",
			ImportStateVerify: true,
		},
		// 7. Import by <project_uuid>/<variable_uuid>.
		resource.TestStep{
			ResourceName: "logfire_variable.this",
			ImportState:  true,
			ImportStateIdFunc: func(*terraform.State) (string, error) {
				return variableTestProjectID + "/" + createdID, nil
			},
			ImportStateVerify: true,
		},
		// 8. Out-of-band 404 on Read removes from state and plans recreate.
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				delete(api.items, createdID)
			},
			Config:             clearedConfig,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
	)
}

func TestLifecycleVariableProjectDeleted(t *testing.T) {
	t.Parallel()
	server, api := newVariableAPI(t)

	cfg := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "pylf_v2_us_test_token"
}

resource "logfire_variable" "this" {
  project_id = %q
  name       = "deleted_project_var"
}
`, server.URL, variableTestProjectID)

	runUnitTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.projectDeleted = true
			},
			Config:             cfg,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
	)
}

func TestLifecycleVariableTypeIDConflictsWithJSONSchema(t *testing.T) {
	t.Parallel()
	server, _ := newVariableAPI(t)

	cfg := fmt.Sprintf(`
provider "logfire" {
  base_url = %q
  api_key  = "pylf_v2_us_test_token"
}

resource "logfire_variable" "bad" {
  project_id  = %q
  name        = "conflicting_var"
  type_id     = %q
  json_schema = jsonencode({ type = "string" })
}
`, server.URL, variableTestProjectID, variableTestTypeID)

	runUnitTest(t,
		resource.TestStep{
			Config:      cfg,
			ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
		},
	)
}
