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
)

type openAPIDoc struct {
	OpenAPI    string                                  `json:"openapi"`
	Paths      map[string]map[string]*openAPIOperation `json:"paths"`
	Components struct {
		Schemas map[string]*openAPISchema `json:"schemas"`
	} `json:"components"`
}

type openAPIOperation struct {
	Deprecated  bool                        `json:"deprecated"`
	RequestBody *openAPIRequestBody         `json:"requestBody"`
	Responses   map[string]*openAPIResponse `json:"responses"`
}

type openAPIRequestBody struct {
	Content map[string]struct {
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
	method   string
	path     string
	request  reflect.Type // nil when the call sends no JSON body (or form-encoded)
	response reflect.Type // nil when the call expects 204 / no JSON body
	// skipRequiredCheck allows routes whose Go client wraps the request body in
	// an inline map or uses dynamic/custom marshaling.
	skipReqFields  map[string]bool
	skipRespFields map[string]bool
}

func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
}

// clientContracts enumerates every public OpenAPI operation called by
// internal/client. Keeping this table in sync with openapi/api.json catches
// renamed/removed fields, new required request parameters, and deleted routes.
var clientContracts = []clientContract{
	// OAuth token exchange (form-encoded request, JSON response).
	{method: http.MethodPost, path: "/oauth/token", response: typeOf[tokenExchangeResponse]()},

	// Instance & organization administration.
	{method: http.MethodGet, path: "/v1/instance/organizations/", response: typeOf[[]OrganizationRead]()},
	{method: http.MethodPost, path: "/v1/instance/organizations/", request: typeOf[OrganizationCreate](), response: typeOf[OrganizationRead]()},
	{method: http.MethodGet, path: "/v1/organization/", response: typeOf[OrganizationRead]()},
	{method: http.MethodPut, path: "/v1/organization/", request: typeOf[OrganizationUpdate](), response: typeOf[OrganizationRead]()},
	{method: http.MethodDelete, path: "/v1/organization/"},
	{method: http.MethodGet, path: "/v1/instance/group-mappings/", response: typeOf[GroupMappingsRead]()},
	{
		method: http.MethodPut,
		path:   "/v1/instance/group-mappings/",
		request: typeOf[struct {
			GroupOrganizationMapping []GroupMapping `json:"group_organization_mapping"`
		}](),
		response: typeOf[groupMappingsAnswer](),
		// groupMappingsAnswer decodes api_mapping_status solely to detect a
		// redirect that turns PUT into GET (see SetGroupMappings).
		skipRespFields: map[string]bool{"api_mapping_status": true},
	},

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

	// Read & write tokens. POST returns the secret token once; GET lists
	// metadata (token_prefix, created_by_name, project_name) without token.
	{
		method:         http.MethodGet,
		path:           "/v1/projects/{project_id}/read-tokens/",
		response:       typeOf[[]ReadToken](),
		skipRespFields: map[string]bool{"token": true},
	},
	{
		method:         http.MethodPost,
		path:           "/v1/projects/{project_id}/read-tokens/",
		request:        typeOf[CreateReadTokenInput](),
		response:       typeOf[ReadToken](),
		skipRespFields: map[string]bool{"created_by_name": true, "project_name": true, "token_prefix": true},
	},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/read-tokens/{token_id}/"},
	{
		method:         http.MethodGet,
		path:           "/v1/projects/{project_id}/write-tokens/",
		response:       typeOf[[]WriteToken](),
		skipRespFields: map[string]bool{"token": true},
	},
	{
		method:         http.MethodPost,
		path:           "/v1/projects/{project_id}/write-tokens/",
		request:        typeOf[CreateWriteTokenInput](),
		response:       typeOf[WriteToken](),
		skipRespFields: map[string]bool{"created_by_name": true, "project_name": true, "token_prefix": true},
	},
	{method: http.MethodDelete, path: "/v1/projects/{project_id}/write-tokens/{token_id}/"},

	// API keys.
	{method: http.MethodGet, path: "/v1/api-keys/", response: typeOf[[]APIKeyRead]()},
	{method: http.MethodPost, path: "/v1/api-keys/", request: typeOf[APIKeyCreate](), response: typeOf[APIKeyCreateOutput]()},
	{method: http.MethodPatch, path: "/v1/api-keys/{api_key_id}/", request: typeOf[APIKeyUpdate](), response: typeOf[APIKeyRead]()},
	{method: http.MethodDelete, path: "/v1/api-keys/{api_key_id}/"},

	// Integrations.
	{method: http.MethodGet, path: "/v1/integrations/pagerduty/services/{pagerduty_service_id}/", response: typeOf[PagerDutyService]()},

	// Gateway providers.
	{method: http.MethodGet, path: "/v1/gateway/providers/", response: typeOf[GatewayProvidersPage]()},
	{method: http.MethodPost, path: "/v1/gateway/providers/", request: typeOf[GatewayProviderCreate](), response: typeOf[GatewayProviderRead]()},
	{method: http.MethodGet, path: "/v1/gateway/providers/{provider_id}/", response: typeOf[GatewayProviderRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/providers/{provider_id}/", request: typeOf[GatewayProviderUpdate](), response: typeOf[GatewayProviderRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/providers/{provider_id}/"},

	// Gateway endpoints.
	{method: http.MethodGet, path: "/v1/gateway/endpoints/", response: typeOf[GatewayEndpointsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/endpoints/", request: typeOf[GatewayEndpointCreate](), response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodGet, path: "/v1/gateway/endpoints/{endpoint_id}/", response: typeOf[GatewayEndpointRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/endpoints/{endpoint_id}/", request: typeOf[GatewayEndpointUpdate](), response: typeOf[GatewayEndpointRead]()},
	{
		method: http.MethodPut,
		path:   "/v1/gateway/endpoints/{endpoint_id}/providers/",
		request: typeOf[struct {
			Providers []GatewayEndpointProvider `json:"providers"`
		}](),
		response: typeOf[GatewayEndpointRead](),
	},
	{method: http.MethodDelete, path: "/v1/gateway/endpoints/{endpoint_id}/"},

	// Gateway spending limits.
	{method: http.MethodGet, path: "/v1/gateway/spending-limits/", response: typeOf[GatewaySpendingLimits]()},
	{method: http.MethodPatch, path: "/v1/gateway/spending-limits/", request: typeOf[GatewaySpendingLimits](), response: typeOf[GatewaySpendingLimits]()},
	{method: http.MethodGet, path: "/v1/gateway/spending-limits/projects/{project_id}/", response: typeOf[GatewaySpendingLimits]()},
	{method: http.MethodPatch, path: "/v1/gateway/spending-limits/projects/{project_id}/", request: typeOf[GatewaySpendingLimits](), response: typeOf[GatewaySpendingLimits]()},

	// Gateway optimization rules.
	{method: http.MethodGet, path: "/v1/gateway/optimization-rules/", response: typeOf[GatewayOptimizationRulesPage]()},
	{method: http.MethodPost, path: "/v1/gateway/optimization-rules/", request: typeOf[GatewayOptimizationRuleWrite](), response: typeOf[GatewayOptimizationRuleRead]()},
	{method: http.MethodGet, path: "/v1/gateway/optimization-rules/{rule_id}/", response: typeOf[GatewayOptimizationRuleRead]()},
	{method: http.MethodPut, path: "/v1/gateway/optimization-rules/{rule_id}/", request: typeOf[GatewayOptimizationRuleWrite](), response: typeOf[GatewayOptimizationRuleRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/optimization-rules/{rule_id}/"},

	// Gateway guardrail connections.
	{method: http.MethodGet, path: "/v1/gateway/guardrail-connections/", response: typeOf[gatewayGuardrailConnectionsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/guardrail-connections/", request: typeOf[GatewayGuardrailConnectionCreate](), response: typeOf[GatewayGuardrailConnectionRead]()},
	{method: http.MethodGet, path: "/v1/gateway/guardrail-connections/{connection_id}/", response: typeOf[GatewayGuardrailConnectionRead]()},
	{method: http.MethodPatch, path: "/v1/gateway/guardrail-connections/{connection_id}/", request: typeOf[GatewayGuardrailConnectionUpdate](), response: typeOf[GatewayGuardrailConnectionRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrail-connections/{connection_id}/"},

	// Gateway prebuilt guardrails.
	{method: http.MethodGet, path: "/v1/gateway/guardrails/prebuilt/{template_slug}/", response: typeOf[GatewayPrebuiltGuardrailRead]()},
	{method: http.MethodPut, path: "/v1/gateway/guardrails/prebuilt/{template_slug}/", request: typeOf[GatewayPrebuiltGuardrailSave](), response: typeOf[GatewayPrebuiltGuardrailRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrails/prebuilt/{template_slug}/"},

	// Gateway regex guardrails.
	{method: http.MethodGet, path: "/v1/gateway/guardrails/regex/", response: typeOf[gatewayRegexGuardrailsPage]()},
	{method: http.MethodPost, path: "/v1/gateway/guardrails/regex/", request: typeOf[GatewayRegexGuardrailWrite](), response: typeOf[GatewayRegexGuardrailRead]()},
	{method: http.MethodGet, path: "/v1/gateway/guardrails/regex/{guardrail_id}/", response: typeOf[GatewayRegexGuardrailRead]()},
	{method: http.MethodPut, path: "/v1/gateway/guardrails/regex/{guardrail_id}/", request: typeOf[GatewayRegexGuardrailWrite](), response: typeOf[GatewayRegexGuardrailRead]()},
	{method: http.MethodDelete, path: "/v1/gateway/guardrails/regex/{guardrail_id}/"},

	// Gateway Presidio guardrails.
	{method: http.MethodGet, path: "/v1/gateway/guardrails/presidio/", response: typeOf[gatewayPresidioGuardrailsPage]()},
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

			if c.request != nil {
				if op.RequestBody == nil {
					t.Fatalf("%s has Go request type %s, but OpenAPI defines no requestBody", key, c.request.Name())
				}
				media, ok := op.RequestBody.Content["application/json"]
				if !ok || media.Schema == nil {
					t.Fatalf("%s has Go request type %s, but OpenAPI defines no application/json request schema", key, c.request.Name())
				}
				validateStructAgainstSchema(t, doc, key+" request", c.request, media.Schema, true, c.skipReqFields)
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
				validateStructAgainstSchema(t, doc, key+" response", c.response, respSchema, false, c.skipRespFields)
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

	// Verify every non-deprecated /v1/* operation in api.json is either covered or explicitly ignored.
	allV1 := map[string]bool{}
	var uncovered []string
	for p, methods := range doc.Paths {
		if !strings.HasPrefix(p, "/v1/") {
			continue
		}
		for m, op := range methods {
			method := strings.ToUpper(m)
			switch method {
			case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			default:
				continue
			}
			key := method + " " + p
			allV1[key] = true
			if op.Deprecated {
				continue
			}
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
		t.Errorf("uncovered non-deprecated /v1/* OpenAPI routes (implement in internal/client or add to openapi/coverage.json):\n  %s",
			strings.Join(uncovered, "\n  "))
	}

	// Fail on stale or already-covered entries in openapi/coverage.json.
	for key := range cov.Ignored {
		if !allV1[key] {
			t.Errorf("stale openapi/coverage.json ignored route %q: not present in openapi/api.json", key)
		}
		if covered[key] {
			t.Errorf("openapi/coverage.json lists %q as ignored, but it is covered in clientContracts; remove it from ignored", key)
		}
	}

	// Flag any previously schema-excluded client route that has graduated into openapi/api.json.
	for key := range cov.SchemaExcludedClientRoutes {
		if allV1[key] {
			t.Errorf("route %q graduated into openapi/api.json; move it from schema_excluded_client_routes into clientContracts", key)
		}
	}
}

func validateStructAgainstSchema(t *testing.T, doc *openAPIDoc, label string, goType reflect.Type, schema *openAPISchema, checkRequired bool, skip map[string]bool) {
	t.Helper()
	for goType.Kind() == reflect.Pointer {
		goType = goType.Elem()
	}
	resolved := resolveSchema(doc, schema)
	if goType.Kind() == reflect.Slice {
		if resolved == nil || resolved.Items == nil {
			t.Errorf("%s: Go type is slice %s, but OpenAPI schema has no items", label, goType)
			return
		}
		validateStructAgainstSchema(t, doc, label+"[]", goType.Elem(), resolved.Items, checkRequired, skip)
		return
	}
	if goType.Kind() != reflect.Struct {
		return
	}

	props, required, allowsAny := collectObjectProperties(doc, resolved)
	if allowsAny && len(props) == 0 {
		return
	}
	fields := goStructJSONFields(goType)

	for jsonName := range fields {
		if skip[jsonName] {
			continue
		}
		if _, ok := props[jsonName]; !ok && !allowsAny {
			t.Errorf("%s: Go struct %s has json field %q, which is not in the OpenAPI schema (available: %s)",
				label, goType.Name(), jsonName, sortedKeys(props))
		}
	}

	if checkRequired {
		for reqName := range required {
			if skip[reqName] {
				continue
			}
			if _, ok := fields[reqName]; !ok {
				t.Errorf("%s: OpenAPI requires field %q, but Go struct %s does not define it",
					label, reqName, goType.Name())
			}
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

	// Direct properties on this object.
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

	// Merge allOf branches (union of properties and required fields).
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

	// Merge anyOf/oneOf object branches: union of properties, intersection of required fields
	// across non-null object variants.
	for _, variants := range [][]*openAPISchema{s.AnyOf, s.OneOf} {
		if len(variants) == 0 {
			continue
		}
		var branchRequired []map[string]bool
		for _, v := range variants {
			rv := resolveSchema(doc, v)
			if rv == nil || rv.Type == "null" {
				continue
			}
			vp, vr, va := collectObjectProperties(doc, rv)
			if len(vp) == 0 && !va {
				continue
			}
			for k, val := range vp {
				props[k] = val
			}
			branchRequired = append(branchRequired, vr)
			allowsAny = allowsAny || va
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

func goStructJSONFields(t reflect.Type) map[string]reflect.StructField {
	fields := map[string]reflect.StructField{}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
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
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			name = f.Name
		}
		fields[name] = f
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
