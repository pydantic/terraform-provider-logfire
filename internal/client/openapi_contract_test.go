// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type openAPIDoc struct {
	OpenAPI    string                                  `json:"openapi"`
	Paths      map[string]map[string]*openAPIOperation `json:"paths"`
	Components struct {
		Schemas map[string]*openAPISchema `json:"schemas"`
	} `json:"components"`
}

type openAPIOperation struct {
	OperationID string                      `json:"operationId"`
	Deprecated  bool                        `json:"deprecated"`
	RequestBody *openAPIRequestBody         `json:"requestBody"`
	Responses   map[string]*openAPIResponse `json:"responses"`
}

type openAPIRequestBody struct {
	Required bool `json:"required"`
	Content  map[string]struct {
		Schema *openAPISchema `json:"schema"`
	} `json:"content"`
}

type openAPIResponse struct {
	Content map[string]struct {
		Schema *openAPISchema `json:"schema"`
	} `json:"content"`
}

type openAPISchema struct {
	Ref                  string                    `json:"$ref"`
	Type                 any                       `json:"type"`
	Const                any                       `json:"const"`
	Enum                 []any                     `json:"enum"`
	Properties           map[string]*openAPISchema `json:"properties"`
	Required             []string                  `json:"required"`
	Items                *openAPISchema            `json:"items"`
	AllOf                []*openAPISchema          `json:"allOf"`
	AnyOf                []*openAPISchema          `json:"anyOf"`
	OneOf                []*openAPISchema          `json:"oneOf"`
	AdditionalProperties any                       `json:"additionalProperties"`
}

type openAPISourceMeta struct {
	SourceURL  string `json:"source_url"`
	ReleaseTag string `json:"release_tag"`
	APIVersion string `json:"api_version"`
}

type openAPICoverageManifest struct {
	Ignored map[string]struct {
		Category string `json:"category"`
		Reason   string `json:"reason"`
	} `json:"ignored"`
	SchemaExcludedClientRoutes map[string]string `json:"schema_excluded_client_routes"`
}

// clientContract binds a route in openapi/api.json to the Go request and
// response DTO types sent and decoded by internal/client.
type clientContract struct {
	method          string
	path            string
	request         reflect.Type // nil when the call sends no JSON body (or formEncoded is true)
	response        reflect.Type // nil when the call expects 204 / no JSON body
	formEncoded     bool         // true when requestBody uses application/x-www-form-urlencoded
	allowDeprecated bool
	// skipReqFields / skipRespFields accept dot-separated field paths (e.g.
	// "last_run" or "config.url") for intentional shared-DTO or custom-marshal
	// fields that do not appear on every operation sharing a Go struct.
	skipReqFields  map[string]bool
	skipRespFields map[string]bool
}

func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
}

var versionedAPIPathPattern = regexp.MustCompile(`^/v[0-9]+/`)

// clientContracts enumerates every public OpenAPI operation called by
// internal/client. Keeping this table in sync with openapi/api.json catches
// renamed/removed fields (including nested structs), type mismatches, new
// required request parameters, deprecated endpoints, and deleted routes.
var clientContracts = []clientContract{
	// OAuth token exchange (form-encoded request, JSON response).
	{method: http.MethodPost, path: "/oauth/token", formEncoded: true, response: typeOf[tokenExchangeResponse]()},

	// Instance & organization administration.
	{method: http.MethodGet, path: "/v1/instance/organizations/", response: typeOf[[]OrganizationRead]()},
	{method: http.MethodPost, path: "/v1/instance/organizations/", request: typeOf[OrganizationCreate](), response: typeOf[OrganizationRead]()},
	{method: http.MethodGet, path: "/v1/organization/", response: typeOf[OrganizationRead]()},
	{method: http.MethodPut, path: "/v1/organization/", request: typeOf[OrganizationUpdate](), response: typeOf[OrganizationRead]()},
	{method: http.MethodDelete, path: "/v1/organization/"},
	{method: http.MethodGet, path: "/v1/instance/group-mappings/", response: typeOf[GroupMappingsRead]()},
	{method: http.MethodPut, path: "/v1/instance/group-mappings/", request: typeOf[GroupMappingsUpdate](), response: typeOf[openapi.GroupOrganizationMappingRead]()},

	// Projects.
	{method: http.MethodGet, path: "/v1/projects/", response: typeOf[[]ProjectRead]()},
	{method: http.MethodPost, path: "/v1/projects/", request: typeOf[ProjectCreate](), response: typeOf[ProjectRead]()},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/", response: typeOf[ProjectRead]()},
	{method: http.MethodPut, path: "/v1/projects/{project_id}/", request: typeOf[ProjectUpdate](), response: typeOf[ProjectRead]()},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/"},

	// Alerts. POST and PUT return the alert without runtime run fields, while
	// GET includes them; internal/client reuses AlertRead for both.
	{method: http.MethodGet, path: "/v1/projects/{project_id}/alerts/", response: typeOf[[]AlertRead]()},
	{
		method:         http.MethodPost,
		path:           "/v1/projects/{project_id}/alerts/",
		request:        typeOf[AlertCreate](),
		response:       typeOf[AlertRead](),
		skipRespFields: map[string]bool{"last_run": true, "has_errors": true, "has_matches": true, "result_length": true, "result": true},
	},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/alerts/{alert_id}/", response: typeOf[AlertRead]()},
	{
		method:         http.MethodPut,
		path:           "/v1/projects/{project_id}/alerts/{alert_id}/",
		request:        typeOf[AlertUpdate](),
		response:       typeOf[AlertRead](),
		skipRespFields: map[string]bool{"last_run": true, "has_errors": true, "has_matches": true, "result_length": true, "result": true},
	},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/alerts/{alert_id}/"},

	// Channels.
	{method: http.MethodGet, path: "/v1/channels/", response: typeOf[[]ChannelRead]()},
	{method: http.MethodPost, path: "/v1/channels/", request: typeOf[ChannelCreate](), response: typeOf[ChannelRead]()},
	{method: http.MethodGet, path: "/v1/channels/{channel_id}/", response: typeOf[ChannelRead]()},
	{method: http.MethodPut, path: "/v1/channels/{channel_id}/", request: typeOf[ChannelUpdate](), response: typeOf[ChannelRead]()},
	{method: http.MethodDelete, path: "/v1/channels/{channel_id}/"},

	// Notification windows (schedules).
	{method: http.MethodPost, path: "/v1/notification-windows/", request: typeOf[ScheduleCreate](), response: typeOf[ScheduleRead]()},
	{method: http.MethodGet, path: "/v1/notification-windows/{schedule_id}/", response: typeOf[ScheduleRead]()},
	{method: http.MethodPut, path: "/v1/notification-windows/{schedule_id}/", request: typeOf[ScheduleUpdate](), response: typeOf[ScheduleRead]()},
	{method: http.MethodDelete, path: "/v1/notification-windows/{schedule_id}/"},

	// Dashboards.
	{method: http.MethodGet, path: "/v1/projects/{project_id}/dashboards/", response: typeOf[[]DashboardSummary]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/dashboards/", request: typeOf[DashboardCreateRequest](), response: typeOf[Dashboard]()},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/dashboards/{dashboard_id}/", response: typeOf[GetDashboardResponse]()},
	{method: http.MethodPut, path: "/v1/projects/{project_id}/dashboards/{dashboard_id}/", request: typeOf[DashboardUpdateRequest](), response: typeOf[Dashboard]()},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/dashboards/{dashboard_id}/"},

	// Read & write tokens.
	{method: http.MethodGet, path: "/v1/projects/{project_id}/read-tokens/", response: typeOf[[]ReadToken]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/read-tokens/", request: typeOf[CreateReadTokenInput](), response: typeOf[ReadTokenCreateOutput]()},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/read-tokens/{token_id}/"},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/write-tokens/", response: typeOf[[]WriteToken]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/write-tokens/", request: typeOf[CreateWriteTokenInput](), response: typeOf[WriteTokenCreateOutput]()},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/write-tokens/{token_id}/"},

	// API keys.
	{method: http.MethodGet, path: "/v1/api-keys/", response: typeOf[[]APIKeyRead]()},
	{method: http.MethodPost, path: "/v1/api-keys/", request: typeOf[APIKeyCreate](), response: typeOf[APIKeyCreateOutput]()},
	{method: http.MethodGet, path: "/v1/api-keys/{api_key_id}/", response: typeOf[APIKeyRead]()},
	{method: http.MethodPatch, path: "/v1/api-keys/{api_key_id}/", request: typeOf[APIKeyUpdate](), response: typeOf[APIKeyRead]()},
	{method: http.MethodDelete, path: "/v1/api-keys/{api_key_id}/"},

	// SLOs (beta).
	{method: http.MethodGet, path: "/v1/projects/{project_id}/slos/", response: typeOf[[]SloRead]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/slos/", request: typeOf[SloCreate](), response: typeOf[SloRead]()},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/slos/{slo_id}/", response: typeOf[SloRead]()},
	{method: http.MethodPatch, path: "/v1/projects/{project_id}/slos/{slo_id}/", request: typeOf[SloUpdate](), response: typeOf[SloRead]()},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/slos/{slo_id}/"},

	// Frontend applications (beta).
	{method: http.MethodGet, path: "/v1/projects/{project_id}/frontend-applications/", response: typeOf[openapi.FrontendApplicationsPage]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/frontend-applications/", request: typeOf[FrontendApplicationCreate](), response: typeOf[FrontendApplicationCreated]()},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/frontend-applications/{application_id}/", response: typeOf[FrontendApplication]()},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/frontend-applications/{application_id}/"},
	{method: http.MethodGet, path: "/v1/projects/{project_id}/frontend-applications/{application_id}/tokens/", response: typeOf[openapi.FrontendApplicationTokensPageOutput]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/frontend-applications/{application_id}/tokens/", response: typeOf[FrontendApplicationTokenCreated]()},
	{method: http.MethodPost, path: "/v1/projects/{project_id}/frontend-applications/{application_id}/tokens/{token_id}/revoke/"},

	// Integrations.
	{method: http.MethodGet, path: "/v1/integrations/pagerduty/services/{pagerduty_service_id}/", response: typeOf[PagerDutyService]()},

	// Gateway settings.
	{method: http.MethodPatch, path: "/v1/gateway/settings/", request: typeOf[GatewaySettings](), response: typeOf[GatewaySettings]()},

	// Gateway providers.
	{method: http.MethodGet, path: "/v1/gateway/providers/", response: typeOf[openapi.GatewayProvidersPage]()},
	{method: http.MethodPost, path: "/v1/gateway/providers/", request: typeOf[GatewayProviderCreate](), response: typeOf[GatewayProviderRead]()},
	{method: http.MethodGet, path: "/v1/gateway/providers/{provider_id}/", response: typeOf[GatewayProviderRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/providers/{provider_id}/", request: typeOf[GatewayProviderUpdate](), response: typeOf[GatewayProviderRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/providers/{provider_id}/"},

	// Gateway endpoints.
	{method: http.MethodGet, path: "/v1/gateway/endpoints/", response: typeOf[GatewayEndpointsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/endpoints/", request: typeOf[GatewayEndpointCreate](), response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodGet, path: "/v1/gateway/endpoints/{endpoint_id}/", response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/endpoints/{endpoint_id}/", request: typeOf[GatewayEndpointUpdate](), response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodPut, path: "/v1/gateway/endpoints/{endpoint_id}/", request: typeOf[GatewayEndpointReplace](), response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodPut, path: "/v1/gateway/endpoints/{endpoint_id}/providers/", request: typeOf[GatewayEndpointProvidersReplace](), response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/endpoints/{endpoint_id}/"},

	// Gateway spending limits.
	{method: http.MethodGet, path: "/v1/gateway/spending-limits/", response: typeOf[GatewaySpendingLimitsRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/spending-limits/", request: typeOf[GatewaySpendingLimitsPatch](), response: typeOf[GatewaySpendingLimitsRead]()},
	{method: http.MethodGet, path: "/v1/gateway/spending-limits/projects/{project_id}/", response: typeOf[GatewaySpendingLimitsRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/spending-limits/projects/{project_id}/", request: typeOf[GatewaySpendingLimitsPatch](), response: typeOf[GatewaySpendingLimitsRead]()},

	// Gateway optimization rules.
	{method: http.MethodGet, path: "/v1/gateway/optimization-rules/", response: typeOf[GatewayOptimizationRulesPage]()},
	{method: http.MethodPost, path: "/v1/gateway/optimization-rules/", request: typeOf[GatewayOptimizationRuleCreate](), response: typeOf[GatewayOptimizationRuleRead]()},
	{method: http.MethodGet, path: "/v1/gateway/optimization-rules/{rule_id}/", response: typeOf[GatewayOptimizationRuleRead]()},
	{method: http.MethodPut, path: "/v1/gateway/optimization-rules/{rule_id}/", request: typeOf[GatewayOptimizationRuleReplace](), response: typeOf[GatewayOptimizationRuleRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/optimization-rules/{rule_id}/"},

	// Gateway guardrail connections.
	{method: http.MethodGet, path: "/v1/gateway/guardrail-connections/", response: typeOf[openapi.PublicGuardrailConnectionsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/guardrail-connections/", request: typeOf[GatewayGuardrailConnectionCreate](), response: typeOf[GatewayGuardrailConnectionRead]()},
	{method: http.MethodGet, path: "/v1/gateway/guardrail-connections/{connection_id}/", response: typeOf[GatewayGuardrailConnectionRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/guardrail-connections/{connection_id}/", request: typeOf[GatewayGuardrailConnectionUpdate](), response: typeOf[GatewayGuardrailConnectionRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrail-connections/{connection_id}/"},

	// Gateway prebuilt guardrails.
	{method: http.MethodGet, path: "/v1/gateway/guardrails/prebuilt/{template_slug}/", response: typeOf[GatewayPrebuiltGuardrailRead]()},
	{method: http.MethodPut, path: "/v1/gateway/guardrails/prebuilt/{template_slug}/", request: typeOf[GatewayPrebuiltGuardrailSave](), response: typeOf[GatewayPrebuiltGuardrailRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrails/prebuilt/{template_slug}/"},

	// Gateway regex guardrails.
	{method: http.MethodGet, path: "/v1/gateway/guardrails/regex/", response: typeOf[openapi.RegexGuardrailsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/guardrails/regex/", request: typeOf[GatewayRegexGuardrailWrite](), response: typeOf[GatewayRegexGuardrailRead]()},
	{method: http.MethodGet, path: "/v1/gateway/guardrails/regex/{guardrail_id}/", response: typeOf[GatewayRegexGuardrailRead]()},
	{method: http.MethodPut, path: "/v1/gateway/guardrails/regex/{guardrail_id}/", request: typeOf[GatewayRegexGuardrailWrite](), response: typeOf[GatewayRegexGuardrailRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrails/regex/{guardrail_id}/"},

	// Gateway Presidio guardrails.
	{method: http.MethodGet, path: "/v1/gateway/guardrails/presidio/", response: typeOf[openapi.PublicPresidioGuardrailsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/guardrails/presidio/", request: typeOf[GatewayPresidioGuardrailWrite](), response: typeOf[GatewayPresidioGuardrailRead]()},
	{method: http.MethodGet, path: "/v1/gateway/guardrails/presidio/{guardrail_id}/", response: typeOf[GatewayPresidioGuardrailRead]()},
	{method: http.MethodPut, path: "/v1/gateway/guardrails/presidio/{guardrail_id}/", request: typeOf[GatewayPresidioGuardrailWrite](), response: typeOf[GatewayPresidioGuardrailRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrails/presidio/{guardrail_id}/"},
}

func loadOpenAPI(t *testing.T) (*openAPIDoc, *openAPISourceMeta, *openAPICoverageManifest) {
	t.Helper()
	root := filepath.Join("..", "..", "openapi")
	var doc openAPIDoc
	var meta openAPISourceMeta
	var cov openAPICoverageManifest
	readJSON := func(name string, dst any) {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read openapi/%s: %v", name, err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("parse openapi/%s: %v", name, err)
		}
	}
	readJSON("api.json", &doc)
	readJSON("source.json", &meta)
	readJSON("coverage.json", &cov)
	return &doc, &meta, &cov
}

func TestOpenAPISnapshotMetadata(t *testing.T) {
	doc, meta, _ := loadOpenAPI(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Fatalf("openapi version = %q, want 3.x", doc.OpenAPI)
	}
	if len(doc.Paths) == 0 {
		t.Fatal("openapi/api.json has no paths")
	}
	releasePattern := regexp.MustCompile(`^v\d{4}-\d{2}-\d{2}\.\d+$`)
	if !releasePattern.MatchString(meta.ReleaseTag) {
		t.Fatalf("openapi/source.json release_tag = %q, must be a production release tag (vYYYY-MM-DD.NN)", meta.ReleaseTag)
	}
	if meta.SourceURL == "" {
		t.Fatal("openapi/source.json source_url must be non-empty")
	}
}

func TestOpenAPIClientContract(t *testing.T) {
	doc, _, _ := loadOpenAPI(t)

	for _, c := range clientContracts {
		key := c.method + " " + c.path
		t.Run(key, func(t *testing.T) {
			methods, ok := doc.Paths[c.path]
			if !ok {
				t.Fatalf("path %q not found in openapi/api.json", c.path)
			}
			op, ok := methods[strings.ToLower(c.method)]
			if !ok || op == nil {
				t.Fatalf("operation %s not found in openapi/api.json", key)
			}
			if op.Deprecated && !c.allowDeprecated {
				t.Errorf("operation %s is marked deprecated in openapi/api.json; migrate internal/client or explicitly opt in with allowDeprecated", key)
			}

			switch {
			case c.request != nil:
				if op.RequestBody == nil {
					t.Fatalf("%s has Go request type %s, but OpenAPI defines no requestBody", key, c.request.Name())
				}
				media, ok := op.RequestBody.Content["application/json"]
				if !ok || media.Schema == nil {
					t.Fatalf("%s has Go request type %s, but OpenAPI defines no application/json request schema", key, c.request.Name())
				}
				validateGoTypeAgainstSchema(t, doc, key+" request", "", c.request, media.Schema, true, c.skipReqFields)
			case c.formEncoded:
				if op.RequestBody == nil || op.RequestBody.Content["application/x-www-form-urlencoded"].Schema == nil {
					t.Fatalf("%s marked formEncoded, but OpenAPI defines no application/x-www-form-urlencoded requestBody", key)
				}
			default:
				if op.RequestBody != nil && op.RequestBody.Required {
					t.Errorf("%s has a required requestBody in OpenAPI, but clientContract.request is nil", key)
				}
			}

			if c.response != nil {
				var respSchema *openAPISchema
				for _, code := range []string{"200", "201"} {
					if r, ok := op.Responses[code]; ok && r != nil {
						if media, ok := r.Content["application/json"]; ok && media.Schema != nil {
							respSchema = media.Schema
							break
						}
					}
				}
				if respSchema == nil {
					t.Fatalf("%s has Go response type %s, but OpenAPI defines no 200/201 application/json response schema", key, c.response)
				}
				validateGoTypeAgainstSchema(t, doc, key+" response", "", c.response, respSchema, false, c.skipRespFields)
			} else if _, has204 := op.Responses["204"]; !has204 {
				t.Errorf("%s expects no response body (response is nil), but OpenAPI has no 204 response", key)
			}
		})
	}
}

func TestOpenAPIRouteCoverage(t *testing.T) {
	doc, _, cov := loadOpenAPI(t)

	covered := map[string]bool{}
	for _, c := range clientContracts {
		key := c.method + " " + c.path
		if covered[key] {
			t.Errorf("duplicate entry in clientContracts: %s", key)
		}
		covered[key] = true
	}

	// Verify every non-deprecated /vN/* operation in api.json is either covered or explicitly ignored.
	activeVersioned := map[string]bool{}
	var uncovered []string
	for p, methods := range doc.Paths {
		if !versionedAPIPathPattern.MatchString(p) {
			continue
		}
		for m, op := range methods {
			method := strings.ToUpper(m)
			switch method {
			case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			default:
				continue
			}
			if op.Deprecated {
				continue
			}
			key := method + " " + p
			activeVersioned[key] = true
			if covered[key] {
				continue
			}
			if entry, ok := cov.Ignored[key]; ok {
				if entry.Category == "" || entry.Reason == "" {
					t.Errorf("openapi/coverage.json ignored entry %q must set both category and reason", key)
				}
				continue
			}
			uncovered = append(uncovered, key)
		}
	}
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		t.Errorf("uncovered non-deprecated versioned OpenAPI routes (implement in internal/client or add to openapi/coverage.json):\n  %s",
			strings.Join(uncovered, "\n  "))
	}

	// Fail on stale, deprecated, or already-covered entries in openapi/coverage.json.
	for key := range cov.Ignored {
		if !activeVersioned[key] {
			t.Errorf("stale openapi/coverage.json ignored route %q: absent or deprecated in openapi/api.json", key)
		}
		if covered[key] {
			t.Errorf("openapi/coverage.json lists %q as ignored, but it is covered in clientContracts; remove it from ignored", key)
		}
	}

	// Flag any previously schema-excluded client route that has graduated into openapi/api.json.
	for key := range cov.SchemaExcludedClientRoutes {
		if activeVersioned[key] {
			t.Errorf("route %q graduated into openapi/api.json; move it from schema_excluded_client_routes into clientContracts", key)
		}
	}
}

// TestOpenAPICodegenConfigSync verifies that oapi-codegen.yaml includes every
// public operation listed in clientContracts so generated DTOs stay current.
func TestOpenAPICodegenConfigSync(t *testing.T) {
	doc, _, _ := loadOpenAPI(t)

	cfgBytes, err := os.ReadFile(filepath.Join("openapi", "oapi-codegen.yaml"))
	if err != nil {
		t.Fatalf("read oapi-codegen.yaml: %v", err)
	}
	configured := map[string]bool{}
	inOps := false
	for _, line := range strings.Split(string(cfgBytes), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "include-operation-ids:":
			inOps = true
		case inOps && strings.HasPrefix(trimmed, "- "):
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			if idx := strings.IndexByte(raw, '#'); idx >= 0 {
				raw = strings.TrimSpace(raw[:idx])
			}
			opID := strings.Trim(raw, `"'`)
			if opID == "" {
				continue
			}
			if configured[opID] {
				t.Errorf("oapi-codegen.yaml lists duplicate operationId %q", opID)
			}
			configured[opID] = true
		case inOps && trimmed != "" && !strings.HasPrefix(trimmed, "#"):
			inOps = false
		}
	}

	want := map[string]bool{}
	for _, c := range clientContracts {
		op := doc.Paths[c.path][strings.ToLower(c.method)]
		if op == nil || op.OperationID == "" {
			t.Errorf("%s %s has no operationId in openapi/api.json", c.method, c.path)
			continue
		}
		want[op.OperationID] = true
		if !configured[op.OperationID] {
			t.Errorf("oapi-codegen.yaml is missing operationId %q (%s %s)", op.OperationID, c.method, c.path)
		}
	}
	for id := range configured {
		if !want[id] {
			t.Errorf("oapi-codegen.yaml lists operationId %q, which is not in clientContracts", id)
		}
	}
}

type jsonFieldInfo struct {
	field    reflect.StructField
	omitZero bool
	omitEmp  bool
}

var rawMessageType = reflect.TypeOf(json.RawMessage(nil))

func validateGoTypeAgainstSchema(
	t *testing.T,
	doc *openAPIDoc,
	label string,
	fieldPath string,
	goType reflect.Type,
	schema *openAPISchema,
	checkRequired bool,
	skip map[string]bool,
) {
	t.Helper()
	if goType == nil || schema == nil {
		return
	}
	for goType.Kind() == reflect.Pointer {
		goType = goType.Elem()
	}
	// Unwrap NullableField[T] to its inner Value type.
	if goType.Kind() == reflect.Struct && strings.HasPrefix(goType.Name(), "NullableField[") {
		if valueField, ok := goType.FieldByName("Value"); ok {
			goType = valueField.Type
			for goType.Kind() == reflect.Pointer {
				goType = goType.Elem()
			}
		}
	}
	// Unwrap oapi-codegen nullable.Nullable[T] (map[bool]T) to its element type.
	if goType.Kind() == reflect.Map && strings.HasPrefix(goType.Name(), "Nullable[") && goType.Key().Kind() == reflect.Bool {
		goType = goType.Elem()
		for goType.Kind() == reflect.Pointer {
			goType = goType.Elem()
		}
	}
	if goType == rawMessageType || goType.Kind() == reflect.Interface {
		return
	}

	switch goType.Kind() {
	case reflect.Slice:
		elemSchema := extractArrayItemsSchema(doc, schema)
		if elemSchema == nil {
			if !schemaAllowsAny(doc, schema) {
				t.Errorf("%s (%s): Go type is slice %s, but OpenAPI schema is not an array", label, fieldPath, goType)
			}
			return
		}
		validateGoTypeAgainstSchema(t, doc, label, fieldPath+"[]", goType.Elem(), elemSchema, checkRequired, skip)
	case reflect.Map:
		if goType.Key().Kind() != reflect.String {
			return
		}
		valSchema := extractMapValueSchema(doc, schema)
		if valSchema != nil {
			validateGoTypeAgainstSchema(t, doc, label, fieldPath+".*", goType.Elem(), valSchema, checkRequired, skip)
		}
	case reflect.Struct:
		props, required, allowsAny := collectObjectProperties(doc, schema)
		if allowsAny && len(props) == 0 {
			return
		}
		fields := goStructJSONFields(goType)
		for jsonName, info := range fields {
			fullPath := jsonName
			if fieldPath != "" {
				fullPath = fieldPath + "." + jsonName
			}
			if skip[fullPath] || skip[jsonName] {
				continue
			}
			propSchema, ok := props[jsonName]
			if !ok {
				if !allowsAny {
					t.Errorf("%s (%s): Go struct %s has json field %q, which is not in the OpenAPI schema (available: %s)",
						label, fullPath, goType.Name(), jsonName, sortedKeys(props))
				}
				continue
			}
			if checkRequired && required[jsonName] && info.omitEmp && info.field.Type.Kind() != reflect.Pointer {
				t.Errorf("%s (%s): OpenAPI requires %q, but Go field %s.%s is non-pointer with json omitempty (zero values would be omitted)",
					label, fullPath, jsonName, goType.Name(), info.field.Name)
			}
			if strings.HasPrefix(info.field.Type.Name(), "NullableField[") && info.omitEmp && !info.omitZero {
				t.Errorf("%s (%s): NullableField %s.%s uses omitempty instead of omitzero",
					label, fullPath, goType.Name(), info.field.Name)
			}
			// oapi-codegen's nullable.Nullable[T] marshals an unspecified nil value as Go's zero
			// value when the json tag lacks omitempty. Guard request structs against that footgun.
			if checkRequired && info.field.Type.Kind() == reflect.Map &&
				strings.HasPrefix(info.field.Type.Name(), "Nullable[") &&
				info.field.Type.Key().Kind() == reflect.Bool && !info.omitEmp {
				t.Errorf("%s (%s): request nullable.Nullable field %s.%s lacks json omitempty (unspecified values would marshal as zero value instead of null)",
					label, fullPath, goType.Name(), info.field.Name)
			}
			validateGoTypeAgainstSchema(t, doc, label, fullPath, info.field.Type, propSchema, checkRequired, skip)
		}
		if checkRequired {
			for reqName := range required {
				fullPath := reqName
				if fieldPath != "" {
					fullPath = fieldPath + "." + reqName
				}
				if skip[fullPath] || skip[reqName] {
					continue
				}
				if _, ok := fields[reqName]; !ok {
					t.Errorf("%s (%s): OpenAPI requires field %q, but Go struct %s does not define it",
						label, fullPath, reqName, goType.Name())
				}
			}
		}
	default:
		if !primitiveKindCompatible(doc, goType.Kind(), schema) {
			t.Errorf("%s (%s): Go kind %s is incompatible with OpenAPI schema types %v",
				label, fieldPath, goType.Kind(), collectSchemaTypes(doc, schema))
		}
	}
}

func resolveSchema(doc *openAPIDoc, s *openAPISchema) *openAPISchema {
	seen := map[string]bool{}
	for s != nil && s.Ref != "" {
		if seen[s.Ref] {
			return s
		}
		seen[s.Ref] = true
		name := strings.TrimPrefix(s.Ref, "#/components/schemas/")
		next, ok := doc.Components.Schemas[name]
		if !ok {
			return s
		}
		s = next
	}
	return s
}

func extractArrayItemsSchema(doc *openAPIDoc, s *openAPISchema) *openAPISchema {
	s = resolveSchema(doc, s)
	if s == nil {
		return nil
	}
	if s.Items != nil {
		return s.Items
	}
	for _, list := range [][]*openAPISchema{s.AnyOf, s.OneOf, s.AllOf} {
		for _, sub := range list {
			if items := extractArrayItemsSchema(doc, sub); items != nil {
				return items
			}
		}
	}
	return nil
}

func extractMapValueSchema(doc *openAPIDoc, s *openAPISchema) *openAPISchema {
	s = resolveSchema(doc, s)
	if s == nil {
		return nil
	}
	if ap, ok := s.AdditionalProperties.(map[string]any); ok {
		raw, err := json.Marshal(ap)
		if err == nil {
			var sub openAPISchema
			if json.Unmarshal(raw, &sub) == nil {
				return &sub
			}
		}
	}
	for _, list := range [][]*openAPISchema{s.AnyOf, s.OneOf, s.AllOf} {
		for _, sub := range list {
			if val := extractMapValueSchema(doc, sub); val != nil {
				return val
			}
		}
	}
	return nil
}

func schemaAllowsAny(doc *openAPIDoc, s *openAPISchema) bool {
	s = resolveSchema(doc, s)
	if s == nil {
		return true
	}
	if s.Type == nil && s.Const == nil && len(s.Enum) == 0 && len(s.Properties) == 0 &&
		s.Items == nil && len(s.AllOf) == 0 && len(s.AnyOf) == 0 && len(s.OneOf) == 0 {
		return true
	}
	if ap, ok := s.AdditionalProperties.(bool); ok && ap {
		return len(s.Properties) == 0
	}
	return false
}

func collectSchemaTypes(doc *openAPIDoc, s *openAPISchema) []string {
	seen := map[string]bool{}
	var walk func(*openAPISchema)
	walk = func(cur *openAPISchema) {
		cur = resolveSchema(doc, cur)
		if cur == nil {
			return
		}
		switch tv := cur.Type.(type) {
		case string:
			seen[tv] = true
		case []any:
			for _, item := range tv {
				if str, ok := item.(string); ok {
					seen[str] = true
				}
			}
		}
		if cur.Const != nil {
			switch cur.Const.(type) {
			case string:
				seen["string"] = true
			case bool:
				seen["boolean"] = true
			case float64:
				seen["number"] = true
			}
		}
		if len(cur.Enum) > 0 && cur.Type == nil {
			for _, v := range cur.Enum {
				switch v.(type) {
				case string:
					seen["string"] = true
				case bool:
					seen["boolean"] = true
				case float64:
					seen["number"] = true
				}
			}
		}
		for _, list := range [][]*openAPISchema{cur.AllOf, cur.AnyOf, cur.OneOf} {
			for _, sub := range list {
				walk(sub)
			}
		}
	}
	walk(s)
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func primitiveKindCompatible(doc *openAPIDoc, kind reflect.Kind, s *openAPISchema) bool {
	if schemaAllowsAny(doc, s) {
		return true
	}
	types := collectSchemaTypes(doc, s)
	if len(types) == 0 {
		return true
	}
	has := func(want ...string) bool {
		for _, w := range want {
			for _, got := range types {
				if got == w {
					return true
				}
			}
		}
		return false
	}
	switch kind {
	case reflect.String:
		return has("string")
	case reflect.Bool:
		return has("boolean")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return has("integer", "number")
	case reflect.Float32, reflect.Float64:
		return has("number", "integer")
	default:
		return true
	}
}

func collectObjectProperties(doc *openAPIDoc, s *openAPISchema) (props map[string]*openAPISchema, required map[string]bool, allowsAny bool) {
	props = map[string]*openAPISchema{}
	required = map[string]bool{}
	if s == nil {
		return props, required, false
	}
	s = resolveSchema(doc, s)
	if s == nil {
		return props, required, false
	}

	for k, v := range s.Properties {
		props[k] = v
	}
	for _, r := range s.Required {
		required[r] = true
	}
	if ap, ok := s.AdditionalProperties.(bool); ok && ap {
		allowsAny = true
	} else if _, ok := s.AdditionalProperties.(map[string]any); ok {
		allowsAny = true
	}

	for _, sub := range s.AllOf {
		sp, sr, sa := collectObjectProperties(doc, sub)
		for k, v := range sp {
			props[k] = v
		}
		for r := range sr {
			required[r] = true
		}
		allowsAny = allowsAny || sa
	}

	for _, variants := range [][]*openAPISchema{s.AnyOf, s.OneOf} {
		if len(variants) == 0 {
			continue
		}
		var branchRequired []map[string]bool
		allBranchesAllowAny := true
		objectBranches := 0
		for _, v := range variants {
			rv := resolveSchema(doc, v)
			if rv == nil || rv.Type == "null" {
				continue
			}
			vp, vr, va := collectObjectProperties(doc, rv)
			if len(vp) == 0 && !va {
				continue
			}
			objectBranches++
			for k, val := range vp {
				if existing, exists := props[k]; exists {
					// Keep both variant schemas so recursive validation accepts either branch.
					props[k] = &openAPISchema{AnyOf: []*openAPISchema{existing, val}}
				} else {
					props[k] = val
				}
			}
			branchRequired = append(branchRequired, vr)
			allBranchesAllowAny = allBranchesAllowAny && va
		}
		if objectBranches > 0 && allBranchesAllowAny {
			allowsAny = true
		}
		if len(branchRequired) > 0 {
			for r := range branchRequired[0] {
				inAll := true
				for _, br := range branchRequired[1:] {
					if !br[r] {
						inAll = false
						break
					}
				}
				if inAll {
					required[r] = true
				}
			}
		}
	}

	return props, required, allowsAny
}

func goStructJSONFields(t reflect.Type) map[string]jsonFieldInfo {
	fields := map[string]jsonFieldInfo{}
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		// Anonymous embedded structs are flattened only when they have no explicit JSON field name.
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				for k, v := range goStructJSONFields(ft) {
					fields[k] = v
				}
			}
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		optList := strings.Split(opts, ",")
		info := jsonFieldInfo{field: f}
		for _, opt := range optList {
			switch opt {
			case "omitempty":
				info.omitEmp = true
			case "omitzero":
				info.omitZero = true
			}
		}
		fields[name] = info
	}
	return fields
}

func sortedKeys(m map[string]*openAPISchema) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
