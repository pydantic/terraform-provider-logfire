// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
)

type openAPIFieldCoverageSpec struct {
	// Schemas lists the primary /v1/ OpenAPI component schema names
	// (create/update/read DTOs) whose properties are checked against the
	// Terraform schema.
	Schemas []string
	// RenamedFields maps OpenAPI wire property names to their corresponding
	// Terraform attribute or block names when the provider intentionally
	// exposes a different name or flattens an envelope object.
	RenamedFields map[string]string
	// IgnoredFields lists OpenAPI properties intentionally not exposed in
	// Terraform (for example server-only metadata, runtime status fields, or
	// legacy write aliases).
	IgnoredFields []string
}

var openAPIResourceFieldMappings = map[string]openAPIFieldCoverageSpec{
	"logfire_alert": {
		Schemas: []string{"AlertCreate", "AlertUpdate", "AlertWithTags"},
		IgnoredFields: []string{
			"channel_ids", "channels", "created_at", "created_by_name", "fired",
			"has_errors", "has_matches", "integration_id", "last_run", "organization_id",
			"result", "result_length", "routes", "schedule_warning", "slo_bucket_tier",
			"slo_id", "slo_tier", "slo_tier_viable", "snoozed_until", "suppression",
			// Deferred to a follow-up feature PR so this OpenAPI sync stays schema-only.
			"tags",
			"updated_at", "updated_by_name",
		},
	},
	"logfire_api_key": {
		Schemas: []string{"APIKeyCreate", "APIKeyUpdate", "APIKeyRead", "APIKeyCreateOutput"},
		RenamedFields: map[string]string{
			"api_key": "token",
			"claims":  "gateway",
		},
		IgnoredFields: []string{
			"created_by", "last_used_at", "organization_id", "updated_at", "updated_by", "user_id",
		},
	},
	"logfire_channel": {
		Schemas: []string{"ChannelCreate", "ChannelUpdate", "ChannelRead"},
		RenamedFields: map[string]string{
			"label": "name",
		},
		IgnoredFields: []string{
			"created_at", "created_by_name", "organization_id", "updated_at", "updated_by_name",
		},
	},
	"logfire_dashboard": {
		Schemas: []string{"ManagedDashboardCreateRequest", "ManagedDashboardUpdateRequest", "Dashboard"},
		RenamedFields: map[string]string{
			"dashboard_name": "name",
			"dashboard_slug": "slug",
		},
		IgnoredFields: []string{
			"created_at", "created_by_name", "managed_by", "managed_by_name",
			"updated_at", "updated_by_name", "version",
		},
	},
	"logfire_frontend_application": {
		Schemas: []string{"FrontendApplicationCreateInput", "FrontendApplicationRead", "FrontendApplicationCreatedOutput"},
	},
	"logfire_frontend_application_token": {
		Schemas: []string{"FrontendApplicationTokenCreatedOutput", "FrontendApplicationTokenOutput"},
		RenamedFields: map[string]string{
			"token_id": "id",
		},
		IgnoredFields: []string{"description", "expires_at"},
	},
	"logfire_gateway_api_key": {
		Schemas: []string{"APIKeyCreate", "APIKeyUpdate", "APIKeyRead", "APIKeyCreateOutput"},
		RenamedFields: map[string]string{
			"api_key": "token",
			"claims":  "cache_enabled",
		},
		IgnoredFields: []string{
			"all_projects", "created_by", "created_by_name", "last_used_at",
			"organization_id", "scopes", "updated_at", "updated_by", "user_id",
		},
	},
	"logfire_gateway_endpoint": {
		Schemas: []string{"GatewayEndpointCreate", "GatewayEndpointUpdate", "GatewayEndpointReplace", "PublicGatewayEndpointRead"},
	},
	"logfire_gateway_guardrail_connection": {
		Schemas: []string{"GuardrailConnectionCreate", "GuardrailConnectionUpdate", "PublicGuardrailConnectionRead"},
		RenamedFields: map[string]string{
			"auth": "auth_type",
		},
		IgnoredFields: []string{"provider", "updated_at"},
	},
	"logfire_gateway_optimization_rule": {
		Schemas:       []string{"PublicGatewayOptimizationRuleCreate", "PublicGatewayOptimizationRuleReplace", "PublicGatewayOptimizationRuleRead"},
		IgnoredFields: []string{"updated_at"},
	},
	"logfire_gateway_prebuilt_guardrail": {
		Schemas: []string{"PrebuiltGuardrailPut", "PrebuiltGuardrailRead"},
	},
	"logfire_gateway_presidio_guardrail": {
		Schemas:       []string{"PresidioGuardrailInput", "PublicPresidioGuardrailRead"},
		IgnoredFields: []string{"updated_at"},
	},
	"logfire_gateway_project_spending_limits": {
		Schemas: []string{"GatewaySpendingLimitsPatch", "GatewaySpendingLimitsRead"},
	},
	"logfire_gateway_provider": {
		Schemas: []string{"GatewayProviderCreate", "GatewayProviderConfigurationUpdate", "GatewayProviderPricingUpdate", "GatewayProviderRead"},
		RenamedFields: map[string]string{
			"pricing":  "require_pricing",
			"provider": "vendor",
		},
	},
	"logfire_gateway_regex_guardrail": {
		Schemas:       []string{"RegexGuardrailWrite", "RegexGuardrailRead"},
		IgnoredFields: []string{"updated_at"},
	},
	"logfire_gateway_settings": {
		Schemas: []string{"GatewaySettingsPatchV1", "GatewaySettingsReadV1"},
	},
	"logfire_gateway_spending_limits": {
		Schemas: []string{"GatewaySpendingLimitsPatch", "GatewaySpendingLimitsRead"},
	},
	"logfire_group_mappings": {
		Schemas: []string{"GroupOrganizationMappingUpdate", "GroupOrganizationMappingStatusRead"},
		RenamedFields: map[string]string{
			"group_organization_mapping": "mapping",
		},
	},
	"logfire_organization": {
		Schemas: []string{"OrganizationCreate", "OrganizationUpdate", "OrganizationReadV1"},
		RenamedFields: map[string]string{
			"organization_display_name": "display_name",
			"organization_name":         "name",
		},
		IgnoredFields: []string{
			"ai_training_enabled", "creation_intent", "links",
			"planless_grace_period_ends_at", "spending_cap", "spending_cap_reached_at",
			"subscription_plan",
		},
	},
	"logfire_project": {
		Schemas: []string{"ProjectCreate", "ProjectUpdate", "ProjectRead", "ProjectListRead"},
		RenamedFields: map[string]string{
			"organization_name": "organization",
			"project_name":      "name",
		},
		IgnoredFields: []string{
			"created_at", "organization_role_name", "project_role_name", "updated_at",
		},
	},
	"logfire_read_token": {
		Schemas:       []string{"CreateReadTokenInput", "ReadTokenRead", "ReadTokenPublicAPIRead"},
		IgnoredFields: []string{"active"},
	},
	"logfire_schedule": {
		Schemas:       []string{"ScheduleCreateRequest", "ScheduleUpdateRequest", "ScheduleRead"},
		IgnoredFields: []string{"created_at", "organization_id", "updated_at"},
	},
	"logfire_slo": {
		Schemas: []string{"SloCreateBody", "SloUpdateBody", "SloWithAlerts"},
		IgnoredFields: []string{
			"budget_remaining_percent", "created_at", "created_by_name", "current_sli_percent",
			"last_checked_at", "predicate_version", "rolling_window_seconds",
			"updated_at", "updated_by_name",
		},
	},
	"logfire_trust_policy": {
		Schemas: []string{"TrustPolicyCreate", "TrustPolicyPatch", "TrustPolicyRead"},
		RenamedFields: map[string]string{
			"provider":     "identity_provider",
			"scope_claims": "gateway",
		},
		IgnoredFields: []string{
			"created_by", "updated_at",
		},
	},
	"logfire_write_token": {
		Schemas: []string{"CreateWriteTokenInput", "WriteTokenRead", "CreateWriteTokenOutput"},
		IgnoredFields: []string{
			"active", "frontend_application_deleted", "frontend_application_id", "frontend_application_name",
		},
	},
}

var openAPIDataSourceFieldMappings = map[string]openAPIFieldCoverageSpec{
	"logfire_pagerduty_service": {
		Schemas: []string{"PagerDutyServiceView"},
	},
}

type openAPISchemaNode struct {
	Ref        string                     `json:"$ref"`
	Properties map[string]json.RawMessage `json:"properties"`
	AllOf      []openAPISchemaNode        `json:"allOf"`
	OneOf      []openAPISchemaNode        `json:"oneOf"`
	AnyOf      []openAPISchemaNode        `json:"anyOf"`
}

func collectOpenAPIProperties(
	node openAPISchemaNode,
	allSchemas map[string]openAPISchemaNode,
	visited map[string]struct{},
	out map[string]struct{},
) {
	if strings.HasPrefix(node.Ref, "#/components/schemas/") {
		refName := strings.TrimPrefix(node.Ref, "#/components/schemas/")
		if _, seen := visited[refName]; !seen {
			visited[refName] = struct{}{}
			if target, ok := allSchemas[refName]; ok {
				collectOpenAPIProperties(target, allSchemas, visited, out)
			}
		}
	}
	for prop := range node.Properties {
		out[prop] = struct{}{}
	}
	for _, branch := range node.AllOf {
		collectOpenAPIProperties(branch, allSchemas, visited, out)
	}
	for _, branch := range node.OneOf {
		collectOpenAPIProperties(branch, allSchemas, visited, out)
	}
	for _, branch := range node.AnyOf {
		collectOpenAPIProperties(branch, allSchemas, visited, out)
	}
}

// TestOpenAPIResourceFieldCoverage compares every mapped /v1/ OpenAPI request
// and read DTO property in openapi/api.json against each provider resource and
// data source schema so newly added backend fields fail CI and sync-openapi.yml
// deterministically until either exposed in Terraform or explicitly ignored.
func TestOpenAPIResourceFieldCoverage(t *testing.T) {
	t.Parallel()

	specPath := filepath.Join("..", "..", "openapi", "api.json")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read %s: %v", specPath, err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]openAPISchemaNode `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", specPath, err)
	}

	ctx := t.Context()
	p := New("test")()

	resourceAttrs := map[string]map[string]struct{}{}
	for _, build := range p.Resources(ctx) {
		r := build()
		var meta fwresource.MetadataResponse
		r.Metadata(ctx, fwresource.MetadataRequest{ProviderTypeName: "logfire"}, &meta)
		var resp fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("resource %s Schema() error: %v", meta.TypeName, resp.Diagnostics)
		}
		fields := make(map[string]struct{}, len(resp.Schema.Attributes)+len(resp.Schema.Blocks))
		for name := range resp.Schema.Attributes {
			fields[name] = struct{}{}
		}
		for name := range resp.Schema.Blocks {
			fields[name] = struct{}{}
		}
		resourceAttrs[meta.TypeName] = fields
	}

	dataSourceAttrs := map[string]map[string]struct{}{}
	for _, build := range p.DataSources(ctx) {
		d := build()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "logfire"}, &meta)
		var resp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("data source %s Schema() error: %v", meta.TypeName, resp.Diagnostics)
		}
		fields := make(map[string]struct{}, len(resp.Schema.Attributes)+len(resp.Schema.Blocks))
		for name := range resp.Schema.Attributes {
			fields[name] = struct{}{}
		}
		for name := range resp.Schema.Blocks {
			fields[name] = struct{}{}
		}
		dataSourceAttrs[meta.TypeName] = fields
	}

	checkOpenAPIFieldCoverage(t, "resource", resourceAttrs, openAPIResourceFieldMappings, doc.Components.Schemas)
	checkOpenAPIFieldCoverage(t, "data_source", dataSourceAttrs, openAPIDataSourceFieldMappings, doc.Components.Schemas)
}

func checkOpenAPIFieldCoverage(
	t *testing.T,
	kind string,
	tfSchemas map[string]map[string]struct{},
	mappings map[string]openAPIFieldCoverageSpec,
	openAPISchemas map[string]openAPISchemaNode,
) {
	t.Helper()

	tfNames := make([]string, 0, len(tfSchemas))
	for name := range tfSchemas {
		tfNames = append(tfNames, name)
	}
	sort.Strings(tfNames)
	for _, name := range tfNames {
		if _, ok := mappings[name]; !ok {
			t.Errorf("%s %s is registered in provider.go but missing from openAPI field coverage mappings in openapi_field_coverage_test.go", kind, name)
		}
	}

	mappedNames := make([]string, 0, len(mappings))
	for name := range mappings {
		mappedNames = append(mappedNames, name)
	}
	sort.Strings(mappedNames)

	for _, name := range mappedNames {
		spec := mappings[name]
		tfFields, ok := tfSchemas[name]
		if !ok {
			t.Errorf("%s %s is mapped in openapi_field_coverage_test.go but not registered in provider.go", kind, name)
			continue
		}
		if len(spec.Schemas) == 0 {
			t.Errorf("%s %s has no OpenAPI schemas configured", kind, name)
			continue
		}

		openAPIProps := map[string]struct{}{}
		for _, schemaName := range spec.Schemas {
			s, exists := openAPISchemas[schemaName]
			if !exists {
				t.Errorf("%s %s references unknown OpenAPI schema %q", kind, name, schemaName)
				continue
			}
			visited := map[string]struct{}{schemaName: {}}
			collectOpenAPIProperties(s, openAPISchemas, visited, openAPIProps)
		}

		for _, ignored := range spec.IgnoredFields {
			if _, exists := openAPIProps[ignored]; !exists {
				t.Errorf("%s %s ignores %q, which does not exist on any mapped OpenAPI schema %v (remove stale ignore)", kind, name, ignored, spec.Schemas)
			}
			if _, inTF := tfFields[ignored]; inTF {
				t.Errorf("%s %s ignores %q, which is already exposed in the Terraform schema (remove stale ignore)", kind, name, ignored)
			}
			if _, renamed := spec.RenamedFields[ignored]; renamed {
				t.Errorf("%s %s lists %q in both RenamedFields and IgnoredFields", kind, name, ignored)
			}
		}

		for wireName, tfName := range spec.RenamedFields {
			if _, exists := openAPIProps[wireName]; !exists {
				t.Errorf("%s %s renames %q -> %q, but %q does not exist on any mapped OpenAPI schema %v", kind, name, wireName, tfName, wireName, spec.Schemas)
			}
			if _, exists := tfFields[tfName]; !exists {
				t.Errorf("%s %s renames %q -> %q, but %q does not exist in the Terraform schema", kind, name, wireName, tfName, tfName)
			}
		}

		propNames := make([]string, 0, len(openAPIProps))
		for prop := range openAPIProps {
			propNames = append(propNames, prop)
		}
		sort.Strings(propNames)

		for _, prop := range propNames {
			if slices.Contains(spec.IgnoredFields, prop) {
				continue
			}
			if _, renamed := spec.RenamedFields[prop]; renamed {
				continue
			}
			if _, exists := tfFields[prop]; !exists {
				t.Errorf("%s %s: OpenAPI property %q (from %v) is not exposed in Terraform schema — add the attribute or explicitly list it in RenamedFields/IgnoredFields in openapi_field_coverage_test.go", kind, name, prop, spec.Schemas)
			}
		}
	}
}
