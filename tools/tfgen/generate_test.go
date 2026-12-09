// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOapiGoName(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"get_pagerduty_service_v1_integrations_pagerduty_services__pagerduty_service_id___get": "GetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGet",
		"update_gateway_settings_v1_gateway_settings__patch":                                   "UpdateGatewaySettingsV1GatewaySettingsPatch",
		"daily_usd":            "DailyUsd",
		"pagerduty_service_id": "PagerdutyServiceId",
		"PagerDutyServiceView": "PagerDutyServiceView",
	}
	for in, want := range cases {
		if got := oapiGoName(in); got != want {
			t.Errorf("oapiGoName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveSchemaOpenAPI31(t *testing.T) {
	t.Parallel()
	spec := &OpenAPISpec{}
	spec.Components.Schemas = map[string]Schema{
		"Region": {
			Type: "string",
			Enum: []any{"us", "eu"},
		},
	}

	minVal := 1.0
	maxVal := 500000000.0
	nullableInt := Schema{
		AnyOf: []Schema{
			{Type: "integer", Minimum: &minVal, Maximum: &maxVal},
			{Type: "null"},
		},
	}
	gotInt, err := spec.resolveSchema(nullableInt)
	if err != nil {
		t.Fatalf("resolveSchema(nullableInt): %v", err)
	}
	if gotInt.Type != "integer" || !gotInt.Nullable || gotInt.Minimum == nil || *gotInt.Minimum != 1 || gotInt.Maximum == nil || *gotInt.Maximum != 500000000 {
		t.Fatalf("unexpected resolved nullableInt: %+v", gotInt)
	}

	enumRef := Schema{
		Ref:     "#/components/schemas/Region",
		Default: "us",
	}
	gotEnum, err := spec.resolveSchema(enumRef)
	if err != nil {
		t.Fatalf("resolveSchema(enumRef): %v", err)
	}
	if gotEnum.Type != "string" || gotEnum.RefName != "Region" || len(gotEnum.Enum) != 2 || !gotEnum.HasDefault || gotEnum.Default != "us" {
		t.Fatalf("unexpected resolved enumRef: %+v", gotEnum)
	}

	roSchema := Schema{Type: "string", ReadOnly: true}
	gotRO, err := spec.resolveSchema(roSchema)
	if err != nil {
		t.Fatalf("resolveSchema(roSchema): %v", err)
	}
	if !gotRO.ReadOnly {
		t.Fatalf("expected ReadOnly=true, got %+v", gotRO)
	}
}

func TestWriteOnlyAndReadOnlyRequiredFieldsEmitPointers(t *testing.T) {
	t.Parallel()
	// oapi-codegen emits *T for required writeOnly/readOnly fields; verify writeFieldExpr
	// and readAssignExprWithSchema emit pointer expressions for both scalars and enums.
	writeSecret := attrPlan{
		Name:     "api_key",
		GoField:  "APIKey",
		Required: true,
		Schema:   ResolvedSchema{Type: "string", WriteOnly: true, Format: "password"},
	}
	gotWrite, err := writeFieldExpr("model", writeSecret, false, true)
	if err != nil {
		t.Fatalf("writeFieldExpr(writeOnly): %v", err)
	}
	if gotWrite != "model.APIKey.ValueStringPointer()" {
		t.Fatalf("writeFieldExpr(writeOnly) = %q, want ValueStringPointer()", gotWrite)
	}

	writeEnum := attrPlan{
		Name:     "mode",
		GoField:  "Mode",
		Required: true,
		Schema:   ResolvedSchema{Type: "string", WriteOnly: true, RefName: "ModeEnum", Enum: []string{"a", "b"}},
	}
	gotWriteEnum, err := writeFieldExpr("model", writeEnum, false, true)
	if err != nil {
		t.Fatalf("writeFieldExpr(writeOnly enum): %v", err)
	}
	if gotWriteEnum != "optionalEnumPtr[openapi.ModeEnum](model.Mode)" {
		t.Fatalf("writeFieldExpr(writeOnly enum) = %q, want optionalEnumPtr", gotWriteEnum)
	}

	gotRead, err := readAssignExprWithSchema(ResolvedSchema{Type: "string", ReadOnly: true}, "created_at", "created_at", true)
	if err != nil {
		t.Fatalf("readAssignExprWithSchema(readOnly): %v", err)
	}
	if gotRead != "types.StringPointerValue(out.CreatedAt)" {
		t.Fatalf("readAssignExprWithSchema(readOnly) = %q, want StringPointerValue", gotRead)
	}

	gotReadEnum, err := readAssignExprWithSchema(
		ResolvedSchema{Type: "string", ReadOnly: true, RefName: "ModeEnum", Enum: []string{"a", "b"}},
		"mode", "mode", true,
	)
	if err != nil {
		t.Fatalf("readAssignExprWithSchema(readOnly enum): %v", err)
	}
	if gotReadEnum != "optionalEnumValue(out.Mode)" {
		t.Fatalf("readAssignExprWithSchema(readOnly enum) = %q, want optionalEnumValue", gotReadEnum)
	}
}

func TestGenerateRepoManifestDeterministic(t *testing.T) {
	t.Parallel()
	spec, err := loadOpenAPISpec(filepath.Join("..", "..", "openapi", "api.json"))
	if err != nil {
		t.Fatalf("loadOpenAPISpec: %v", err)
	}
	manifest, err := loadManifest(filepath.Join("..", "..", "openapi", "resources.yaml"))
	if err != nil {
		t.Fatalf("loadManifest: %v", err)
	}

	first, err := generateAll(spec, manifest)
	if err != nil {
		t.Fatalf("generateAll (1st run): %v", err)
	}
	second, err := generateAll(spec, manifest)
	if err != nil {
		t.Fatalf("generateAll (2nd run): %v", err)
	}
	if len(first) != len(second) || len(first) == 0 {
		t.Fatalf("unexpected generated file counts: %d vs %d", len(first), len(second))
	}

	fset := token.NewFileSet()
	for i := range first {
		if first[i].RelPath != second[i].RelPath || !bytes.Equal(first[i].Content, second[i].Content) {
			t.Fatalf("non-deterministic output for %s", first[i].RelPath)
		}
		if !bytes.Contains(first[i].Content, []byte("Code generated by tools/tfgen")) {
			t.Fatalf("%s missing generated header", first[i].RelPath)
		}
		if _, err := parser.ParseFile(fset, first[i].RelPath, first[i].Content, parser.AllErrors); err != nil {
			t.Fatalf("%s failed Go parse: %v", first[i].RelPath, err)
		}
		if first[i].RelPath == "internal/provider/pagerduty_service_data_source_gen.go" {
			src := string(first[i].Content)
			if strings.Contains(src, "cmp.Or") {
				t.Errorf("pagerduty data source should check IsNull/IsUnknown instead of cmp.Or:\n%s", src)
			}
			if !strings.Contains(src, "!config.Region.IsNull() && !config.Region.IsUnknown()") {
				t.Errorf("pagerduty data source missing explicit presence check for defaulted string query param:\n%s", src)
			}
		}
		if first[i].RelPath == "internal/provider/gateway_project_spending_limits_resource_gen.go" {
			src := string(first[i].Content)
			for _, want := range []string{
				"singletonResource[GatewayProjectSpendingLimitsModel",
				"ProjectScoped:",
				"GetProjectID:",
			} {
				if !strings.Contains(src, want) {
					t.Errorf("gateway_project_spending_limits missing %q:\n%s", want, src)
				}
			}
		}
		if first[i].RelPath == "internal/provider/gateway_settings_resource_gen.go" {
			src := string(first[i].Content)
			for _, want := range []string{
				"singletonResource[GatewaySettingsResourceModel",
				"gatewaySettingsHooks",
			} {
				if !strings.Contains(src, want) {
					t.Errorf("gateway_settings missing %q:\n%s", want, src)
				}
			}
		}
		if first[i].RelPath == "internal/provider/read_token_resource_gen.go" || first[i].RelPath == "internal/provider/write_token_resource_gen.go" {
			src := string(first[i].Content)
			for _, want := range []string{
				"crudResource[",
				"newOptionalRFC3339Validator()",
				"optionalTrimmedNullableString(plan.ExpiresAt)",
				"Sensitive:",
				"state.Token = prior.Token",
			} {
				if !strings.Contains(src, want) {
					t.Errorf("%s missing %q:\n%s", first[i].RelPath, want, src)
				}
			}
			if strings.Contains(src, "func (r *") && strings.Contains(src, ") ImportState(") {
				t.Errorf("%s should omit ImportState when import.disabled is true", first[i].RelPath)
			}
		}
	}
	if err := run(
		filepath.Join("..", "..", "openapi", "api.json"),
		filepath.Join("..", "..", "openapi", "resources.yaml"),
		filepath.Join("..", ".."),
		true,
	); err != nil {
		t.Fatalf("tfgen -check failed against repo files: %v", err)
	}
}

func TestGenerateDriftErrors(t *testing.T) {
	t.Parallel()
	spec := &OpenAPISpec{Paths: map[string]map[string]Operation{}}
	manifest := &Manifest{
		Version: 1,
		DataSources: []DataSourceConfig{
			{
				Name:      "missing",
				TypeName:  "MissingDataSource",
				ModelName: "MissingModel",
				Output:    "internal/provider/missing_gen.go",
				Read:      OperationRef{Method: "GET", Path: "/v1/does-not-exist/"},
			},
		},
	}
	if _, err := generateAll(spec, manifest); err == nil || !strings.Contains(err.Error(), "/v1/does-not-exist/") {
		t.Fatalf("expected missing path error, got %v", err)
	}
}

func TestManifestValidationRejectsUnknownFieldsBadOutputAndInvalidKind(t *testing.T) {
	t.Parallel()
	// Unknown YAML field must fail fast via KnownFields(true).
	tmp := filepath.Join(t.TempDir(), "typo.yaml")
	if err := os.WriteFile(tmp, []byte("version: 1\nresources:\n  - name: s\n    kind: singleton\n    sensitve: true\n"), 0o600); err != nil {
		t.Fatalf("write typo manifest: %v", err)
	}
	if _, err := loadManifest(tmp); err == nil || !strings.Contains(err.Error(), "sensitve") {
		t.Fatalf("expected unknown YAML field error, got %v", err)
	}

	mBadOutput := Manifest{
		Version: 1,
		DataSources: []DataSourceConfig{
			{
				Name:      "d",
				TypeName:  "D",
				ModelName: "DM",
				Output:    "d.go",
				Read:      OperationRef{Method: "GET", Path: "/v1/d"},
			},
		},
	}
	if err := mBadOutput.validate(); err == nil || !strings.Contains(err.Error(), "internal/provider/*_gen.go") {
		t.Fatalf("expected output path validation error, got %v", err)
	}

	mBadKind := Manifest{
		Version: 1,
		Resources: []ResourceConfig{
			{
				Name:        "r",
				Kind:        "unknown",
				TypeName:    "R",
				ModelName:   "RM",
				Output:      "internal/provider/r_gen.go",
				SingletonID: "x",
				Read:        OperationRef{Method: "GET", Path: "/v1/r"},
				Update:      &OperationRef{Method: "PATCH", Path: "/v1/r"},
				Delete:      &DeleteConfig{ResetAllNull: true},
			},
		},
	}
	if err := mBadKind.validate(); err == nil || !strings.Contains(err.Error(), `kind must be "singleton" or "crud"`) {
		t.Fatalf("expected kind validation error, got %v", err)
	}

	mMissingDelete := Manifest{
		Version: 1,
		Resources: []ResourceConfig{
			{
				Name:        "s",
				Kind:        "singleton",
				TypeName:    "S",
				ModelName:   "SM",
				Output:      "internal/provider/s_gen.go",
				SingletonID: "organization",
				Read:        OperationRef{Method: "GET", Path: "/v1/a"},
				Update:      &OperationRef{Method: "PATCH", Path: "/v1/a"},
			},
		},
	}
	if err := mMissingDelete.validate(); err == nil || !strings.Contains(err.Error(), "delete") {
		t.Fatalf("expected singleton delete validation error, got %v", err)
	}

	mBadValidator := Manifest{
		Version: 1,
		DataSources: []DataSourceConfig{
			{
				Name:       "d",
				TypeName:   "D",
				ModelName:  "DM",
				Output:     "internal/provider/d_gen.go",
				Read:       OperationRef{Method: "GET", Path: "/v1/d"},
				Attributes: map[string]AttributeConfig{"x": {Validator: "typo_validator"}},
			},
		},
	}
	if err := mBadValidator.validate(); err == nil || !strings.Contains(err.Error(), "unsupported validator") {
		t.Fatalf("expected bad validator error, got %v", err)
	}
}

func TestOrderedKeysDeterministic(t *testing.T) {
	t.Parallel()
	attrs := map[string]AttributeConfig{
		"zeta":  {},
		"alpha": {},
		"mid":   {},
	}
	first := orderedKeys(nil, attrs, nil)
	for range 20 {
		got := orderedKeys(nil, attrs, nil)
		if strings.Join(got, ",") != strings.Join(first, ",") {
			t.Fatalf("orderedKeys non-deterministic: %v vs %v", first, got)
		}
	}
	if strings.Join(first, ",") != "alpha,mid,zeta" {
		t.Fatalf("orderedKeys = %v, want [alpha mid zeta]", first)
	}
}

func TestSingletonHooksVarWiringAndStrictYAML(t *testing.T) {
	t.Parallel()
	spec := &OpenAPISpec{}
	spec.Paths = map[string]map[string]Operation{
		"/v1/settings/": {
			"get": {
				OperationID: "get_settings_v1_settings__get",
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/SettingsRead"}}}},
				},
			},
			"patch": {
				OperationID: "update_settings_v1_settings__patch",
				RequestBody: &RequestBody{
					Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/SettingsPatch"}}},
				},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/SettingsRead"}}}},
				},
			},
		},
	}
	spec.Components.Schemas = map[string]Schema{
		"SettingsRead":  {Type: "object", Required: []string{"enabled"}, Properties: map[string]Schema{"enabled": {Type: "boolean"}}},
		"SettingsPatch": {Type: "object", Required: []string{"enabled"}, Properties: map[string]Schema{"enabled": {Type: "boolean"}}},
	}

	cfg := ResourceConfig{
		Name:        "settings",
		Kind:        "singleton",
		TypeName:    "SettingsResource",
		ModelName:   "SettingsModel",
		Output:      "internal/provider/settings_gen.go",
		DisplayName: "Settings",
		SingletonID: "organization",
		HooksVar:    "settingsHooks",
		Read:        OperationRef{Method: "GET", Path: "/v1/settings/"},
		Update:      &OperationRef{Method: "PATCH", Path: "/v1/settings/"},
		Delete:      &DeleteConfig{Reset: map[string]any{"enabled": false}},
	}

	src, err := generateSingletonResource(spec, cfg)
	if err != nil {
		t.Fatalf("generateSingletonResource with hooks_var: %v", err)
	}
	text := string(src)
	for _, want := range []string{"singletonResource[SettingsModel", "Hooks:", "settingsHooks", "GetSettingsV1SettingsGet"} {
		if !strings.Contains(text, want) {
			t.Fatalf("generated code missing %q:\n%s", want, text)
		}
	}
}

func TestGenerateMutableCRUDResourceWithListAndSecret(t *testing.T) {
	t.Parallel()
	spec := &OpenAPISpec{}
	spec.Paths = map[string]map[string]Operation{
		"/v1/projects/{project_id}/widgets/": {
			"post": {
				OperationID: "create_widget_v1_projects__project_id__widgets__post",
				Parameters:  []Parameter{{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}}},
				RequestBody: &RequestBody{
					Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/WidgetCreate"}}},
				},
				Responses: map[string]Response{
					"201": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/WidgetCreateRead"}}}},
				},
			},
			"get": {
				OperationID: "list_widgets_v1_projects__project_id__widgets__get",
				Parameters:  []Parameter{{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}}},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Type: "array", Items: &Schema{Ref: "#/components/schemas/WidgetRead"}}}}},
				},
			},
		},
		"/v1/projects/{project_id}/widgets/{widget_id}/": {
			"get": {
				OperationID: "get_widget_v1_projects__project_id__widgets__widget_id___get",
				// Deliberately reversed parameter order vs URL path to verify orderedPathParams.
				Parameters: []Parameter{
					{Name: "widget_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
					{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
				},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/WidgetRead"}}}},
				},
			},
			"patch": {
				OperationID: "update_widget_v1_projects__project_id__widgets__widget_id___patch",
				Parameters: []Parameter{
					{Name: "widget_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
					{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
				},
				RequestBody: &RequestBody{
					Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/WidgetPatch"}}},
				},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/WidgetRead"}}}},
				},
			},
			"delete": {
				OperationID: "delete_widget_v1_projects__project_id__widgets__widget_id___delete",
				Parameters: []Parameter{
					{Name: "widget_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
					{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
				},
				Responses: map[string]Response{"204": {}},
			},
		},
	}
	spec.Components.Schemas = map[string]Schema{
		"WidgetCreate": {
			Type:     "object",
			Required: []string{"name"},
			Properties: map[string]Schema{
				"name":        {Type: "string"},
				"description": {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
				"region":      {Type: "string", Default: "us"},
			},
		},
		"WidgetPatch": {
			Type: "object",
			Properties: map[string]Schema{
				"name":        {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
				"description": {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
			},
		},
		"WidgetCreateRead": {
			Type:     "object",
			Required: []string{"id", "project_id", "name", "region", "secret", "created_at"},
			Properties: map[string]Schema{
				"id":          {Type: "string"},
				"project_id":  {Type: "string"},
				"name":        {Type: "string"},
				"description": {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
				"region":      {Type: "string"},
				"secret":      {Type: "string", Format: "password"},
				"created_at":  {Type: "string"},
			},
		},
		"WidgetRead": {
			Type:     "object",
			Required: []string{"id", "project_id", "name", "region", "created_at", "updated_at"},
			Properties: map[string]Schema{
				"id":          {Type: "string"},
				"project_id":  {Type: "string"},
				"name":        {Type: "string"},
				"description": {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
				"region":      {Type: "string"},
				"created_at":  {Type: "string"},
				"updated_at":  {Type: "string"},
			},
		},
	}

	cfg := ResourceConfig{
		Name:          "widget",
		Kind:          "crud",
		TypeName:      "WidgetResource",
		ModelName:     "WidgetModel",
		Output:        "internal/provider/widget_resource_gen.go",
		DisplayName:   "Widget",
		ProjectScoped: true,
		Create:        &OperationRef{Method: "POST", Path: "/v1/projects/{project_id}/widgets/"},
		Read:          OperationRef{Method: "GET", Path: "/v1/projects/{project_id}/widgets/{widget_id}/"},
		Update:        &OperationRef{Method: "PATCH", Path: "/v1/projects/{project_id}/widgets/{widget_id}/"},
		Delete:        &DeleteConfig{Method: "DELETE", Path: "/v1/projects/{project_id}/widgets/{widget_id}/"},
		List:          &OperationRef{Method: "GET", Path: "/v1/projects/{project_id}/widgets/"},
	}

	src, err := generateCRUDResource(spec, cfg)
	if err != nil {
		t.Fatalf("generateCRUDResource: %v", err)
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, cfg.Output, src, parser.AllErrors); err != nil {
		t.Fatalf("generated CRUD resource failed Go parse: %v\n%s", err, string(src))
	}
	text := string(src)
	for _, want := range []string{
		"func (r *WidgetResource) ImportState(",
		"GetWidgetV1ProjectsProjectIdWidgetsWidgetIdGet(ctx, projectId, widgetId)",
		"UpdateWidgetV1ProjectsProjectIdWidgetsWidgetIdPatch(ctx, projectId, widgetId, body)",
		"DeleteWidgetV1ProjectsProjectIdWidgetsWidgetIdDelete(ctx, projectId, widgetId)",
		"state.Secret = prior.Secret",
		"model.Secret = prior.Secret",
		"model.UpdatedAt = types.StringNull()",
		"stringdefault.StaticString(\"us\")",
		"stringplanmodifier.RequiresReplace()",
		"clearedNullableString(plan.Description)",
		"ListWidgetsV1ProjectsProjectIdWidgetsGet(ctx, projectID)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("generated CRUD resource missing %q:\n%s", want, text)
		}
	}
}

func TestGenerateStructuralNestedUnionAndJSONMappers(t *testing.T) {
	t.Parallel()
	spec := &OpenAPISpec{}
	spec.Paths = map[string]map[string]Operation{
		"/v1/projects/{project_id}/rules/": {
			"post": {
				OperationID: "create_rule_v1_projects__project_id__rules__post",
				Parameters:  []Parameter{{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}}},
				RequestBody: &RequestBody{
					Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/RuleCreate"}}},
				},
				Responses: map[string]Response{
					"201": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/RuleRead"}}}},
				},
			},
			"get": {
				OperationID: "list_rules_v1_projects__project_id__rules__get",
				Parameters:  []Parameter{{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}}},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/RulesPage"}}}},
				},
			},
		},
		"/v1/projects/{project_id}/rules/{rule_id}/": {
			"get": {
				OperationID: "get_rule_v1_projects__project_id__rules__rule_id___get",
				Parameters: []Parameter{
					{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
					{Name: "rule_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
				},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/RuleRead"}}}},
				},
			},
			"patch": {
				OperationID: "patch_rule_v1_projects__project_id__rules__rule_id___patch",
				Parameters: []Parameter{
					{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
					{Name: "rule_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
				},
				RequestBody: &RequestBody{
					Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/RulePatch"}}},
				},
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/RuleRead"}}}},
				},
			},
			"delete": {
				OperationID: "delete_rule_v1_projects__project_id__rules__rule_id___delete",
				Parameters: []Parameter{
					{Name: "project_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
					{Name: "rule_id", In: "path", Required: true, Schema: Schema{Type: "string"}},
				},
				Responses: map[string]Response{"204": {}},
			},
		},
	}
	spec.Components.Schemas = map[string]Schema{
		"ValueEquals": {
			Type:     "object",
			Required: []string{"kind", "key", "value"},
			Properties: map[string]Schema{
				"kind":  {Type: "string", Const: "value_equals"},
				"key":   {Type: "string"},
				"value": {Type: "string"},
			},
		},
		"KeyIsPresent": {
			Type:     "object",
			Required: []string{"kind", "key"},
			Properties: map[string]Schema{
				"kind": {Type: "string", Const: "key_is_present"},
				"key":  {Type: "string"},
			},
		},
		"RuleCondition": {
			OneOf: []Schema{
				{Ref: "#/components/schemas/ValueEquals"},
				{Ref: "#/components/schemas/KeyIsPresent"},
			},
			Discriminator: &Discriminator{
				PropertyName: "kind",
				Mapping: map[string]string{
					"value_equals":   "#/components/schemas/ValueEquals",
					"key_is_present": "#/components/schemas/KeyIsPresent",
				},
			},
		},
		"Rollout": {
			Type:     "object",
			Required: []string{"labels", "latest_weight"},
			Properties: map[string]Schema{
				"labels":        {Type: "object", AdditionalProperties: map[string]any{"type": "number"}},
				"latest_weight": {Type: "number"},
			},
		},
		"Override": {
			Type:     "object",
			Required: []string{"conditions", "rollout"},
			Properties: map[string]Schema{
				"name":       {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
				"conditions": {Type: "array", Items: &Schema{Ref: "#/components/schemas/RuleCondition"}},
				"rollout":    {Ref: "#/components/schemas/Rollout"},
			},
		},
		"RuleCreate": {
			Type:     "object",
			Required: []string{"name"},
			Properties: map[string]Schema{
				"name":        {Type: "string"},
				"json_schema": {AnyOf: []Schema{{Type: "object", AdditionalProperties: true}, {Type: "null"}}},
				"aliases":     {AnyOf: []Schema{{Type: "array", Items: &Schema{Type: "string"}}, {Type: "null"}}},
				"rollout":     {Ref: "#/components/schemas/Rollout"},
				"overrides":   {Type: "array", Default: []any{}, Items: &Schema{Ref: "#/components/schemas/Override"}},
			},
		},
		"RulePatch": {
			Type: "object",
			Properties: map[string]Schema{
				"name":        {AnyOf: []Schema{{Type: "string"}, {Type: "null"}}},
				"json_schema": {AnyOf: []Schema{{Type: "object", AdditionalProperties: true}, {Type: "null"}}},
				"aliases":     {AnyOf: []Schema{{Type: "array", Items: &Schema{Type: "string"}}, {Type: "null"}}},
				"rollout":     {Ref: "#/components/schemas/Rollout"},
				"overrides":   {Type: "array", Items: &Schema{Ref: "#/components/schemas/Override"}},
			},
		},
		"RuleRead": {
			Type:     "object",
			Required: []string{"id", "project_id", "name", "json_schema", "aliases", "rollout", "overrides"},
			Properties: map[string]Schema{
				"id":          {Type: "string"},
				"project_id":  {Type: "string"},
				"name":        {Type: "string"},
				"json_schema": {AnyOf: []Schema{{Type: "object", AdditionalProperties: true}, {Type: "null"}}},
				"aliases":     {AnyOf: []Schema{{Type: "array", Items: &Schema{Type: "string"}}, {Type: "null"}}},
				"rollout":     {Ref: "#/components/schemas/Rollout"},
				"overrides":   {Type: "array", Items: &Schema{Ref: "#/components/schemas/Override"}},
			},
		},
		"RulesPage": {
			Type:     "object",
			Required: []string{"rules"},
			Properties: map[string]Schema{
				"rules": {Type: "array", Items: &Schema{Ref: "#/components/schemas/RuleRead"}},
			},
		},
	}

	cfg := ResourceConfig{
		Name:           "rule",
		Kind:           "crud",
		TypeName:       "RuleResource",
		ModelName:      "RuleModel",
		Output:         "internal/provider/rule_resource_gen.go",
		DisplayName:    "Rule",
		ProjectScoped:  true,
		Create:         &OperationRef{Method: "POST", Path: "/v1/projects/{project_id}/rules/"},
		Read:           OperationRef{Method: "GET", Path: "/v1/projects/{project_id}/rules/{rule_id}/"},
		Update:         &OperationRef{Method: "PATCH", Path: "/v1/projects/{project_id}/rules/{rule_id}/"},
		Delete:         &DeleteConfig{Method: "DELETE", Path: "/v1/projects/{project_id}/rules/{rule_id}/"},
		List:           &OperationRef{Method: "GET", Path: "/v1/projects/{project_id}/rules/"},
		ListItemsField: "rules",
	}

	src, err := generateCRUDResource(spec, cfg)
	if err != nil {
		t.Fatalf("generateCRUDResource(structural): %v", err)
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, cfg.Output, src, parser.AllErrors); err != nil {
		t.Fatalf("generated structural CRUD resource failed Go parse: %v\n%s", err, string(src))
	}
	text := string(src)
	for _, want := range []string{
		"jsontypes.Normalized",
		"jsontypes.NormalizedType{}",
		"optionalNullableJSONObject(plan.JsonSchema",
		"clearedNullableJSONObject(plan.JsonSchema",
		"flattenNullableJSONObject(out.JsonSchema",
		"schema.MapAttribute",
		"expandScalarMap[float64]",
		"flattenScalarMap(ctx, types.Float64Type",
		"objectvalidator.ExactlyOneOf(",
		"FromValueEquals(openapi.ValueEquals{",
		"FromKeyIsPresent(openapi.KeyIsPresent{",
		"in.Discriminator()",
		"in.AsValueEquals()",
		"in.AsKeyIsPresent()",
		"listdefault.StaticValue(types.ListValueMust(",
		"out.Rules, nil",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("generated structural CRUD resource missing %q:\n%s", want, text)
		}
	}
}
