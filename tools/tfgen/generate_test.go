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
				"func (r *GatewayProjectSpendingLimitsResource) classify(ctx context.Context, projectID, method, route string, err error) error",
				"logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, projectId, err)",
				"!logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, projectId, err)",
			} {
				if !strings.Contains(src, want) {
					t.Errorf("gateway_project_spending_limits missing %q:\n%s", want, src)
				}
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
				Kind:        "crud",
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
	if err := mBadKind.validate(); err == nil || !strings.Contains(err.Error(), `kind must be "singleton"`) {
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

func TestFallbackOn405ValidationAndCodegen(t *testing.T) {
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
		"/v1/org/": {
			"get": {
				OperationID: "get_org_v1_org__get",
				Responses: map[string]Response{
					"200": {Content: map[string]MediaType{"application/json": {Schema: Schema{Ref: "#/components/schemas/OrgRead"}}}},
				},
			},
		},
	}
	spec.Components.Schemas = map[string]Schema{
		"SettingsRead":  {Type: "object", Required: []string{"enabled"}, Properties: map[string]Schema{"enabled": {Type: "boolean"}}},
		"SettingsPatch": {Type: "object", Required: []string{"enabled"}, Properties: map[string]Schema{"enabled": {Type: "boolean"}}},
		"OrgRead":       {Type: "object", Required: []string{"settings_enabled"}, Properties: map[string]Schema{"settings_enabled": {Type: "boolean"}}},
	}

	baseCfg := ResourceConfig{
		Name:        "settings",
		Kind:        "singleton",
		TypeName:    "SettingsResource",
		ModelName:   "SettingsModel",
		Output:      "internal/provider/settings_gen.go",
		DisplayName: "Settings",
		SingletonID: "organization",
		Read: OperationRef{
			Method: "GET",
			Path:   "/v1/settings/",
			FallbackOn405: &ReadFallbackConfig{
				Method:   "GET",
				Path:     "/v1/org/",
				FieldMap: map[string]string{"enabled": "settings_enabled"},
			},
		},
		Update: &OperationRef{Method: "PATCH", Path: "/v1/settings/"},
		Delete: &DeleteConfig{Reset: map[string]any{"enabled": false}},
	}

	src, err := generateSingletonResource(spec, baseCfg)
	if err != nil {
		t.Fatalf("generateSingletonResource with valid fallback_on_405: %v", err)
	}
	text := string(src)
	if !strings.Contains(text, "logclient.IsMethodNotAllowedError(err)") || !strings.Contains(text, "GetOrgV1OrgGet") || !strings.Contains(text, "out.SettingsEnabled") {
		t.Fatalf("generated code missing expected 405 fallback:\n%s", text)
	}

	badAttr := baseCfg
	badAttr.Read.FallbackOn405 = &ReadFallbackConfig{
		Method:   "GET",
		Path:     "/v1/org/",
		FieldMap: map[string]string{"nonexistent": "settings_enabled"},
	}
	if _, err := generateSingletonResource(spec, badAttr); err == nil || !strings.Contains(err.Error(), "unknown attribute") {
		t.Fatalf("expected unknown attribute error, got %v", err)
	}
}
