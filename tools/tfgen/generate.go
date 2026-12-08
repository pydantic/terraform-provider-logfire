// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"fmt"
	"go/format"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// GeneratedFile represents one formatted Go source file to write.
type GeneratedFile struct {
	RelPath string
	Content []byte
}

func generateAll(spec *OpenAPISpec, manifest *Manifest) ([]GeneratedFile, error) {
	var files []GeneratedFile
	for _, ds := range manifest.DataSources {
		src, err := generateDataSource(spec, ds)
		if err != nil {
			return nil, fmt.Errorf("data_source %q: %w", ds.Name, err)
		}
		files = append(files, GeneratedFile{RelPath: ds.Output, Content: src})
	}
	for _, r := range manifest.Resources {
		var (
			src []byte
			err error
		)
		switch r.Kind {
		case "singleton":
			src, err = generateSingletonResource(spec, r)
		case "crud":
			src, err = generateCRUDResource(spec, r)
		default:
			err = fmt.Errorf("unsupported kind %q", r.Kind)
		}
		if err != nil {
			return nil, fmt.Errorf("resource %q: %w", r.Name, err)
		}
		files = append(files, GeneratedFile{RelPath: r.Output, Content: src})
	}
	return files, nil
}

type attrPlan struct {
	Name         string
	GoField      string
	ReadField    string
	WriteField   string
	Schema       ResolvedSchema
	ReadSchema   ResolvedSchema
	HasRead      bool
	ReadRequired bool
	HasWrite     bool
	Required     bool
	Optional     bool
	Computed     bool
	Sensitive    bool
	Immutable    bool
	UseState     bool
	ClearOnNull  *bool
	ParamIn      string // "path", "query", or ""
	Description  string
	Validator    string
}

func looksLikeSecretAttr(name string) bool {
	switch name {
	case "token", "api_key", "secret", "password", "auth_key", "routing_key", "bearer_token", "private_key":
		return true
	}
	for _, suffix := range []string{
		"_token", "_secret", "_password", "_api_key", "_private_key",
		"_auth_key", "_routing_key", "_access_key", "_signing_key",
		"_credential", "_credentials",
	} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func isSensitiveAttr(name string, ac AttributeConfig, sc ResolvedSchema) bool {
	return ac.Sensitive || sc.WriteOnly || sc.Format == "password" || looksLikeSecretAttr(name)
}

func claimedWireFields(attrs map[string]AttributeConfig) (writeClaimed, readClaimed map[string]bool) {
	writeClaimed = map[string]bool{}
	readClaimed = map[string]bool{}
	for name, ac := range attrs {
		if ac.WriteField != "" && ac.WriteField != name {
			writeClaimed[ac.WriteField] = true
		}
		if ac.ReadField != "" && ac.ReadField != name {
			readClaimed[ac.ReadField] = true
		}
	}
	return writeClaimed, readClaimed
}

func shouldClearNulls(a attrPlan) bool {
	if a.ClearOnNull != nil {
		return *a.ClearOnNull
	}
	return a.HasRead && a.ReadSchema.Nullable
}

func emitSecretRedaction(b *bytes.Buffer, modelVar string, attrs []attrPlan) {
	var exprs []string
	for _, a := range attrs {
		if a.Sensitive && a.Schema.Type == "string" {
			exprs = append(exprs, fmt.Sprintf("%s.%s.ValueStringPointer()", modelVar, a.GoField))
		}
	}
	if len(exprs) == 0 {
		return
	}
	fmt.Fprintf(b, "\tctx = logclient.WithRedactedSecrets(ctx, %s)\n", strings.Join(exprs, ", "))
}

func tfNullExpr(apiType string) (string, error) {
	switch apiType {
	case "string":
		return "types.StringNull()", nil
	case "integer":
		return "types.Int64Null()", nil
	case "number":
		return "types.Float64Null()", nil
	case "boolean":
		return "types.BoolNull()", nil
	default:
		return "", fmt.Errorf("unsupported OpenAPI scalar type %q", apiType)
	}
}

func tfTypeName(apiType string) (string, error) {
	switch apiType {
	case "string":
		return "types.String", nil
	case "integer":
		return "types.Int64", nil
	case "number":
		return "types.Float64", nil
	case "boolean":
		return "types.Bool", nil
	default:
		return "", fmt.Errorf("unsupported OpenAPI scalar type %q", apiType)
	}
}

func schemaAttrType(apiType string) (string, error) {
	switch apiType {
	case "string":
		return "schema.StringAttribute", nil
	case "integer":
		return "schema.Int64Attribute", nil
	case "number":
		return "schema.Float64Attribute", nil
	case "boolean":
		return "schema.BoolAttribute", nil
	default:
		return "", fmt.Errorf("unsupported OpenAPI scalar type %q", apiType)
	}
}

func httpMethodConst(method string) (string, error) {
	switch strings.ToUpper(method) {
	case http.MethodGet:
		return "http.MethodGet", nil
	case http.MethodPost:
		return "http.MethodPost", nil
	case http.MethodPut:
		return "http.MethodPut", nil
	case http.MethodPatch:
		return "http.MethodPatch", nil
	case http.MethodDelete:
		return "http.MethodDelete", nil
	default:
		return "", fmt.Errorf("unsupported HTTP method %q", method)
	}
}

type validatorSpec struct {
	ImportAlias string
	ImportPath  string
	NeedsRegexp bool
	Iface       string
	Exprs       []string
}

type defaultSpec struct {
	ImportPath string
	Expr       string
}

func buildResourceDefault(a attrPlan) (*defaultSpec, error) {
	if a.Required || !a.Schema.HasDefault {
		return nil, nil
	}
	switch a.Schema.Type {
	case "string":
		s, ok := a.Schema.Default.(string)
		if !ok {
			return nil, fmt.Errorf("attribute %q: expected string default, got %T", a.Name, a.Schema.Default)
		}
		return &defaultSpec{
			ImportPath: "github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault",
			Expr:       fmt.Sprintf("stringdefault.StaticString(%q)", s),
		}, nil
	case "boolean":
		v, ok := a.Schema.Default.(bool)
		if !ok {
			return nil, fmt.Errorf("attribute %q: expected bool default, got %T", a.Name, a.Schema.Default)
		}
		return &defaultSpec{
			ImportPath: "github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault",
			Expr:       fmt.Sprintf("booldefault.StaticBool(%t)", v),
		}, nil
	case "integer":
		var v int64
		switch n := a.Schema.Default.(type) {
		case float64:
			v = int64(n)
		case int64:
			v = n
		case int:
			v = int64(n)
		default:
			return nil, fmt.Errorf("attribute %q: expected integer default, got %T", a.Name, a.Schema.Default)
		}
		return &defaultSpec{
			ImportPath: "github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default",
			Expr:       fmt.Sprintf("int64default.StaticInt64(%d)", v),
		}, nil
	case "number":
		var v float64
		switch n := a.Schema.Default.(type) {
		case float64:
			v = n
		case int64:
			v = float64(n)
		case int:
			v = float64(n)
		default:
			return nil, fmt.Errorf("attribute %q: expected numeric default, got %T", a.Name, a.Schema.Default)
		}
		return &defaultSpec{
			ImportPath: "github.com/hashicorp/terraform-plugin-framework/resource/schema/float64default",
			Expr:       fmt.Sprintf("float64default.StaticFloat64(%s)", strconv.FormatFloat(v, 'g', -1, 64)),
		}, nil
	default:
		return nil, nil
	}
}

func buildValidators(a attrPlan) *validatorSpec {
	switch a.Schema.Type {
	case "string":
		var exprs []string
		needsRegexp := false
		hasCustomMinLen := false
		switch a.Validator {
		case "lowercase_uuid":
			msg := "must be a lowercase UUID"
			if a.Name == "project_id" {
				msg = "must be a lowercase project UUID"
			}
			exprs = append(exprs, fmt.Sprintf("stringvalidator.RegexMatches(lowercaseUUIDPattern, %q)", msg))
		case "non_empty":
			exprs = append(exprs, "stringvalidator.LengthAtLeast(1)")
			hasCustomMinLen = true
		}
		if len(a.Schema.Enum) > 0 {
			quoted := make([]string, len(a.Schema.Enum))
			for i, v := range a.Schema.Enum {
				quoted[i] = strconv.Quote(v)
			}
			exprs = append(exprs, fmt.Sprintf("stringvalidator.OneOf(%s)", strings.Join(quoted, ", ")))
		}
		minLen := a.Schema.MinLength
		if hasCustomMinLen && minLen != nil && *minLen <= 1 {
			minLen = nil
		}
		if minLen != nil && a.Schema.MaxLength != nil {
			exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthBetween(%d, %d)", *minLen, *a.Schema.MaxLength))
		} else if minLen != nil {
			exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthAtLeast(%d)", *minLen))
		} else if a.Schema.MaxLength != nil {
			exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthAtMost(%d)", *a.Schema.MaxLength))
		}
		if a.Schema.Pattern != "" && a.Validator != "lowercase_uuid" {
			if _, err := regexp.Compile(a.Schema.Pattern); err == nil {
				needsRegexp = true
				exprs = append(exprs, fmt.Sprintf("stringvalidator.RegexMatches(regexp.MustCompile(%q), %q)", a.Schema.Pattern, "must match pattern "+a.Schema.Pattern))
			}
		}
		if len(exprs) == 0 {
			return nil
		}
		return &validatorSpec{
			ImportAlias: "stringvalidator",
			ImportPath:  "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator",
			NeedsRegexp: needsRegexp,
			Iface:       "[]validator.String",
			Exprs:       exprs,
		}
	case "integer":
		var minBound, maxBound *int64
		if a.Schema.Minimum != nil {
			v := int64(math.Ceil(*a.Schema.Minimum))
			minBound = &v
		}
		if a.Schema.ExclusiveMinimum != nil {
			v := int64(math.Floor(*a.Schema.ExclusiveMinimum)) + 1
			if minBound == nil || v > *minBound {
				minBound = &v
			}
		}
		if a.Schema.Maximum != nil {
			v := int64(math.Floor(*a.Schema.Maximum))
			maxBound = &v
		}
		if a.Schema.ExclusiveMaximum != nil {
			v := int64(math.Ceil(*a.Schema.ExclusiveMaximum)) - 1
			if maxBound == nil || v < *maxBound {
				maxBound = &v
			}
		}
		var exprs []string
		if minBound != nil && maxBound != nil {
			exprs = append(exprs, fmt.Sprintf("int64validator.Between(%d, %d)", *minBound, *maxBound))
		} else if minBound != nil {
			exprs = append(exprs, fmt.Sprintf("int64validator.AtLeast(%d)", *minBound))
		} else if maxBound != nil {
			exprs = append(exprs, fmt.Sprintf("int64validator.AtMost(%d)", *maxBound))
		}
		if len(exprs) == 0 {
			return nil
		}
		return &validatorSpec{
			ImportAlias: "int64validator",
			ImportPath:  "github.com/hashicorp/terraform-plugin-framework-validators/int64validator",
			Iface:       "[]validator.Int64",
			Exprs:       exprs,
		}
	case "number":
		var exprs []string
		if a.Schema.Minimum != nil && a.Schema.Maximum != nil {
			exprs = append(exprs, fmt.Sprintf("float64validator.Between(%s, %s)",
				strconv.FormatFloat(*a.Schema.Minimum, 'g', -1, 64),
				strconv.FormatFloat(*a.Schema.Maximum, 'g', -1, 64)))
		} else if a.Schema.Minimum != nil {
			exprs = append(exprs, fmt.Sprintf("float64validator.AtLeast(%s)", strconv.FormatFloat(*a.Schema.Minimum, 'g', -1, 64)))
		} else if a.Schema.Maximum != nil {
			exprs = append(exprs, fmt.Sprintf("float64validator.AtMost(%s)", strconv.FormatFloat(*a.Schema.Maximum, 'g', -1, 64)))
		}
		if len(exprs) == 0 {
			return nil
		}
		return &validatorSpec{
			ImportAlias: "float64validator",
			ImportPath:  "github.com/hashicorp/terraform-plugin-framework-validators/float64validator",
			Iface:       "[]validator.Float64",
			Exprs:       exprs,
		}
	default:
		return nil
	}
}

func readAssignExpr(a attrPlan) (string, error) {
	sc := a.Schema
	reqd := true
	if a.HasRead {
		sc = a.ReadSchema
		reqd = a.ReadRequired
	}
	return readAssignExprWithSchema(sc, a.ReadField, a.Name, reqd)
}

func readAssignExprWithSchema(sc ResolvedSchema, readField, attrName string, required bool) (string, error) {
	fieldRef := "out." + oapiGoName(readField)
	enumType := sc.enumGoType()
	if sc.Nullable {
		if enumType != "" {
			return fmt.Sprintf("nullableEnumValue(%s)", fieldRef), nil
		}
		switch sc.Type {
		case "string":
			return fmt.Sprintf("nullableStringValue(%s)", fieldRef), nil
		case "integer":
			return fmt.Sprintf("nullableInt64Value(%s)", fieldRef), nil
		case "number":
			return fmt.Sprintf("nullableFloat64Value(%s)", fieldRef), nil
		case "boolean":
			return fmt.Sprintf("nullableBoolValue(%s)", fieldRef), nil
		default:
			return "", fmt.Errorf("unsupported nullable read type %q for %q", sc.Type, attrName)
		}
	}
	if !required {
		if enumType != "" {
			return fmt.Sprintf("optionalEnumValue(%s)", fieldRef), nil
		}
		switch sc.Type {
		case "string":
			return fmt.Sprintf("types.StringPointerValue(%s)", fieldRef), nil
		case "integer":
			return fmt.Sprintf("types.Int64PointerValue(%s)", fieldRef), nil
		case "number":
			return fmt.Sprintf("types.Float64PointerValue(%s)", fieldRef), nil
		case "boolean":
			return fmt.Sprintf("types.BoolPointerValue(%s)", fieldRef), nil
		default:
			return "", fmt.Errorf("unsupported optional read type %q for %q", sc.Type, attrName)
		}
	}
	if enumType != "" {
		return fmt.Sprintf("types.StringValue(string(%s))", fieldRef), nil
	}
	switch sc.Type {
	case "string":
		return fmt.Sprintf("types.StringValue(%s)", fieldRef), nil
	case "integer":
		return fmt.Sprintf("types.Int64Value(%s)", fieldRef), nil
	case "number":
		return fmt.Sprintf("types.Float64Value(%s)", fieldRef), nil
	case "boolean":
		return fmt.Sprintf("types.BoolValue(%s)", fieldRef), nil
	default:
		return "", fmt.Errorf("unsupported read type %q for %q", sc.Type, attrName)
	}
}

func writeFieldExpr(modelVar string, a attrPlan, clearNulls bool, pointerIfOptional bool) (string, error) {
	fieldRef := modelVar + "." + a.GoField
	enumType := a.Schema.enumGoType()
	if a.Schema.Nullable {
		if clearNulls {
			if enumType != "" {
				return fmt.Sprintf("clearedNullableEnum[openapi.%s](%s)", enumType, fieldRef), nil
			}
			switch a.Schema.Type {
			case "string":
				return fmt.Sprintf("clearedNullableString(%s)", fieldRef), nil
			case "integer":
				return fmt.Sprintf("clearedNullableInt64(%s)", fieldRef), nil
			case "number":
				return fmt.Sprintf("clearedNullableFloat64(%s)", fieldRef), nil
			case "boolean":
				return fmt.Sprintf("clearedNullableBool(%s)", fieldRef), nil
			default:
				return "", fmt.Errorf("unsupported cleared nullable type %q for %q", a.Schema.Type, a.Name)
			}
		}
		if enumType != "" {
			return fmt.Sprintf("optionalNullableEnum[openapi.%s](%s)", enumType, fieldRef), nil
		}
		switch a.Schema.Type {
		case "string":
			return fmt.Sprintf("optionalNullableString(%s)", fieldRef), nil
		case "integer":
			return fmt.Sprintf("optionalNullableInt64(%s)", fieldRef), nil
		case "number":
			return fmt.Sprintf("optionalNullableFloat64(%s)", fieldRef), nil
		case "boolean":
			return fmt.Sprintf("optionalNullableBool(%s)", fieldRef), nil
		default:
			return "", fmt.Errorf("unsupported optional nullable type %q for %q", a.Schema.Type, a.Name)
		}
	}

	if pointerIfOptional && !a.Required {
		if enumType != "" {
			return fmt.Sprintf("optionalEnumPtr[openapi.%s](%s)", enumType, fieldRef), nil
		}
		switch a.Schema.Type {
		case "string":
			return fieldRef + ".ValueStringPointer()", nil
		case "integer":
			return fieldRef + ".ValueInt64Pointer()", nil
		case "number":
			return fieldRef + ".ValueFloat64Pointer()", nil
		case "boolean":
			return fieldRef + ".ValueBoolPointer()", nil
		default:
			return "", fmt.Errorf("unsupported optional write type %q for %q", a.Schema.Type, a.Name)
		}
	}

	if enumType != "" {
		return fmt.Sprintf("openapi.%s(%s.ValueString())", enumType, fieldRef), nil
	}
	switch a.Schema.Type {
	case "string":
		return fieldRef + ".ValueString()", nil
	case "integer":
		return fieldRef + ".ValueInt64()", nil
	case "number":
		return fieldRef + ".ValueFloat64()", nil
	case "boolean":
		return fieldRef + ".ValueBool()", nil
	default:
		return "", fmt.Errorf("unsupported write type %q for %q", a.Schema.Type, a.Name)
	}
}

func resetLiteralExpr(a attrPlan, val any) (string, error) {
	enumType := a.Schema.enumGoType()
	if val == nil {
		if a.Schema.Nullable {
			switch {
			case enumType != "":
				return fmt.Sprintf("nullable.NewNullNullable[openapi.%s]()", enumType), nil
			case a.Schema.Type == "string":
				return "nullable.NewNullNullable[string]()", nil
			case a.Schema.Type == "integer":
				return "nullable.NewNullNullable[int64]()", nil
			case a.Schema.Type == "number":
				return "nullable.NewNullNullable[float64]()", nil
			case a.Schema.Type == "boolean":
				return "nullable.NewNullNullable[bool]()", nil
			}
		}
		return "nil", nil
	}

	var lit string
	switch a.Schema.Type {
	case "string":
		s, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("delete.reset[%q]: expected string, got %T", a.Name, val)
		}
		if enumType != "" {
			lit = fmt.Sprintf("openapi.%s(%q)", enumType, s)
		} else {
			lit = strconv.Quote(s)
		}
	case "boolean":
		b, ok := val.(bool)
		if !ok {
			return "", fmt.Errorf("delete.reset[%q]: expected bool, got %T", a.Name, val)
		}
		lit = strconv.FormatBool(b)
	case "integer":
		var n int64
		switch v := val.(type) {
		case int:
			n = int64(v)
		case int64:
			n = v
		case float64:
			n = int64(v)
		default:
			return "", fmt.Errorf("delete.reset[%q]: expected int, got %T", a.Name, val)
		}
		lit = fmt.Sprintf("int64(%d)", n)
	case "number":
		var f float64
		switch v := val.(type) {
		case float64:
			f = v
		case int:
			f = float64(v)
		case int64:
			f = float64(v)
		default:
			return "", fmt.Errorf("delete.reset[%q]: expected float, got %T", a.Name, val)
		}
		lit = fmt.Sprintf("float64(%s)", strconv.FormatFloat(f, 'g', -1, 64))
	default:
		return "", fmt.Errorf("delete.reset[%q]: unsupported type %q", a.Name, a.Schema.Type)
	}

	if a.Schema.Nullable {
		return fmt.Sprintf("nullable.NewNullableWithValue(%s)", lit), nil
	}
	if !a.Required {
		return fmt.Sprintf("new(%s)", lit), nil
	}
	return lit, nil
}

func formatGoFile(src []byte) ([]byte, error) {
	formatted, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("gofmt generated source: %w\n%s", err, string(src))
	}
	return formatted, nil
}

func writeHeader(b *bytes.Buffer) {
	b.WriteString("// Copyright Pydantic, Inc. 2025, 2026\n")
	b.WriteString("// SPDX-License-Identifier: MPL-2.0\n\n")
	b.WriteString("// Code generated by tools/tfgen from openapi/api.json and openapi/resources.yaml. DO NOT EDIT.\n\n")
	b.WriteString("package provider\n\n")
}

func writeImports(b *bytes.Buffer, stdlib []string, thirdParty []string) {
	sort.Strings(stdlib)
	sort.Strings(thirdParty)
	b.WriteString("import (\n")
	for _, imp := range stdlib {
		fmt.Fprintf(b, "\t%s\n", imp)
	}
	if len(stdlib) > 0 && len(thirdParty) > 0 {
		b.WriteString("\n")
	}
	for _, imp := range thirdParty {
		fmt.Fprintf(b, "\t%s\n", imp)
	}
	b.WriteString(")\n\n")
}

func addUnique(list *[]string, item string) {
	for _, existing := range *list {
		if existing == item {
			return
		}
	}
	*list = append(*list, item)
}

func generateDataSource(spec *OpenAPISpec, cfg DataSourceConfig) ([]byte, error) {
	op, err := spec.lookupOperation(cfg.Read.Method, cfg.Read.Path)
	if err != nil {
		return nil, err
	}
	statusCode, respName, respSchema, err := spec.successResponseSchema(op)
	if err != nil {
		return nil, err
	}
	if respName == "" {
		return nil, fmt.Errorf("response schema for %s %s must be a named $ref", cfg.Read.Method, cfg.Read.Path)
	}

	_, readClaimed := claimedWireFields(cfg.Attributes)
	paramMap := map[string]Parameter{}
	var pathParams []Parameter
	var queryParams []Parameter
	var available []string
	for _, p := range op.Parameters {
		if p.In != "path" && p.In != "query" {
			continue
		}
		paramMap[p.Name] = p
		available = append(available, p.Name)
		switch p.In {
		case "path":
			pathParams = append(pathParams, p)
		case "query":
			queryParams = append(queryParams, p)
		}
	}
	var respKeys []string
	for k := range respSchema.Properties {
		if readClaimed[k] {
			continue
		}
		respKeys = append(respKeys, k)
	}
	sort.Strings(respKeys)
	available = append(available, respKeys...)

	order := orderedKeys(cfg.Order, cfg.Attributes, available)

	var attrs []attrPlan
	for _, name := range order {
		ac := cfg.Attributes[name]
		goField := ac.GoField
		if goField == "" {
			goField = defaultModelFieldName(name)
		}
		readField := ac.ReadField
		if readField == "" {
			readField = name
		}

		p, isParam := paramMap[name]
		respProp, inResp := respSchema.Properties[readField]
		if !isParam && !inResp {
			return nil, fmt.Errorf("attribute %q not found in OpenAPI parameters or response %q", name, respName)
		}

		var resolved ResolvedSchema
		if isParam {
			resolved, err = spec.resolvePropertySchema(oapiGoName(op.OperationID)+"Params", name, p.Schema)
			if err != nil {
				return nil, fmt.Errorf("resolve parameter %q: %w", name, err)
			}
		} else {
			resolved, err = spec.resolvePropertySchema(respName, readField, respProp)
			if err != nil {
				return nil, fmt.Errorf("resolve response property %q: %w", readField, err)
			}
		}

		ap := attrPlan{
			Name:        name,
			GoField:     goField,
			ReadField:   readField,
			Schema:      resolved,
			HasRead:     inResp,
			Sensitive:   isSensitiveAttr(name, ac, resolved),
			Description: ac.Description,
			Validator:   ac.Validator,
		}
		if ap.Description == "" {
			ap.Description = resolved.Description
		}
		if isParam {
			ap.ParamIn = p.In
			if p.Required {
				ap.Required = true
			} else {
				ap.Optional = true
				if resolved.HasDefault {
					ap.Computed = true
				}
			}
		} else {
			ap.Computed = true
		}
		if inResp {
			rs, err := spec.resolvePropertySchema(respName, readField, respProp)
			if err != nil {
				return nil, fmt.Errorf("resolve response property %q: %w", readField, err)
			}
			ap.ReadSchema = rs
			ap.ReadRequired = isRequired(respSchema, readField)
		}
		attrs = append(attrs, ap)
	}

	stdlib := []string{`"context"`, `"net/http"`}
	thirdParty := []string{
		`"github.com/hashicorp/terraform-plugin-framework/datasource"`,
		`"github.com/hashicorp/terraform-plugin-framework/datasource/schema"`,
		`"github.com/hashicorp/terraform-plugin-framework/types"`,
		`logclient "github.com/pydantic/terraform-provider-logfire/internal/client"`,
		`"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"`,
	}

	hasValidators := false
	for _, a := range attrs {
		if vs := buildValidators(a); vs != nil {
			hasValidators = true
			addUnique(&thirdParty, fmt.Sprintf("%s %q", vs.ImportAlias, vs.ImportPath))
			if vs.NeedsRegexp {
				addUnique(&stdlib, `"regexp"`)
			}
		}
		if a.ParamIn == "query" && !a.Required && a.Schema.HasDefault && a.Schema.Type == "string" {
			addUnique(&stdlib, `"cmp"`)
		}
	}
	if hasValidators {
		addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
	}

	var b bytes.Buffer
	writeHeader(&b)
	writeImports(&b, stdlib, thirdParty)

	fmt.Fprintf(&b, "type %s struct {\n\tclient *logclient.APIClient\n}\n\n", cfg.TypeName)
	fmt.Fprintf(&b, "type %s struct {\n", cfg.ModelName)
	for _, a := range attrs {
		tfT, err := tfTypeName(a.Schema.Type)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t%s %s `tfsdk:%q`\n", a.GoField, tfT, a.Name)
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func (d *%s) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tresp.TypeName = req.ProviderTypeName + %q\n}\n\n", "_"+cfg.Name)

	fmt.Fprintf(&b, "func (d *%s) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {\n", cfg.TypeName)
	b.WriteString("\tresp.Schema = schema.Schema{\n")
	fmt.Fprintf(&b, "\t\tMarkdownDescription: %q,\n", cfg.Description)
	b.WriteString("\t\tAttributes: map[string]schema.Attribute{\n")
	for _, a := range attrs {
		attrT, err := schemaAttrType(a.Schema.Type)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t\t\t%q: %s{\n", a.Name, attrT)
		if a.Required {
			b.WriteString("\t\t\t\tRequired: true,\n")
		}
		if a.Optional {
			b.WriteString("\t\t\t\tOptional: true,\n")
		}
		if a.Computed {
			b.WriteString("\t\t\t\tComputed: true,\n")
		}
		if a.Sensitive {
			b.WriteString("\t\t\t\tSensitive: true,\n")
		}
		fmt.Fprintf(&b, "\t\t\t\tMarkdownDescription: %q,\n", a.Description)
		if vs := buildValidators(a); vs != nil {
			fmt.Fprintf(&b, "\t\t\t\tValidators: %s{%s},\n", vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		b.WriteString("\t\t\t},\n")
	}
	b.WriteString("\t\t},\n\t}\n}\n\n")

	fmt.Fprintf(&b, "func (d *%s) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {\n", cfg.TypeName)
	b.WriteString("\td.client, _ = req.ProviderData.(*logclient.APIClient)\n}\n\n")

	methodName := oapiGoName(op.OperationID)
	httpMethod, err := httpMethodConst(cfg.Read.Method)
	if err != nil {
		return nil, err
	}
	errSummary := cfg.Read.ErrorSummary
	if errSummary == "" {
		errSummary = "Unable to read " + cfg.DisplayName
	}

	fmt.Fprintf(&b, "func (d *%s) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar config %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.Config.Get(ctx, &config)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n\n")

	var inputAttrs []attrPlan
	attrByName := map[string]attrPlan{}
	for _, a := range attrs {
		attrByName[a.Name] = a
		if a.ParamIn != "" {
			inputAttrs = append(inputAttrs, a)
		}
	}
	emitSecretRedaction(&b, "config", inputAttrs)

	defaultVars := map[string]string{}
	if len(queryParams) > 0 {
		for _, qp := range queryParams {
			a := attrByName[qp.Name]
			if !a.Required && a.Schema.HasDefault {
				vName := oapiVarName(qp.Name)
				switch a.Schema.Type {
				case "string":
					defStr := fmt.Sprint(a.Schema.Default)
					fmt.Fprintf(&b, "\t%s := cmp.Or(config.%s.ValueString(), %q)\n", vName, a.GoField, defStr)
					defaultVars[qp.Name] = vName
					if enumType := a.Schema.enumGoType(); enumType != "" {
						fmt.Fprintf(&b, "\t%sEnum := openapi.%s(%s)\n", vName, enumType, vName)
					}
				case "integer":
					var defInt int64
					if f, ok := a.Schema.Default.(float64); ok {
						defInt = int64(f)
					}
					fmt.Fprintf(&b, "\t%s := int64(%d)\n\tif !config.%s.IsNull() && !config.%s.IsUnknown() {\n\t\t%s = config.%s.ValueInt64()\n\t}\n",
						vName, defInt, a.GoField, a.GoField, vName, a.GoField)
					defaultVars[qp.Name] = vName
				case "number":
					var defFloat float64
					if f, ok := a.Schema.Default.(float64); ok {
						defFloat = f
					}
					fmt.Fprintf(&b, "\t%s := float64(%s)\n\tif !config.%s.IsNull() && !config.%s.IsUnknown() {\n\t\t%s = config.%s.ValueFloat64()\n\t}\n",
						vName, strconv.FormatFloat(defFloat, 'g', -1, 64), a.GoField, a.GoField, vName, a.GoField)
					defaultVars[qp.Name] = vName
				case "boolean":
					defBool, _ := a.Schema.Default.(bool)
					fmt.Fprintf(&b, "\t%s := %t\n\tif !config.%s.IsNull() && !config.%s.IsUnknown() {\n\t\t%s = config.%s.ValueBool()\n\t}\n",
						vName, defBool, a.GoField, a.GoField, vName, a.GoField)
					defaultVars[qp.Name] = vName
				}
			}
		}
		fmt.Fprintf(&b, "\tparams := &openapi.%sParams{\n", methodName)
		for _, qp := range queryParams {
			a := attrByName[qp.Name]
			oapiField := oapiGoName(qp.Name)
			if vName, ok := defaultVars[qp.Name]; ok {
				if a.Schema.enumGoType() != "" {
					fmt.Fprintf(&b, "\t\t%s: &%sEnum,\n", oapiField, vName)
				} else {
					fmt.Fprintf(&b, "\t\t%s: &%s,\n", oapiField, vName)
				}
			} else {
				paramAttr := a
				paramAttr.Schema.Nullable = false // oapi-codegen emits *T (not nullable.Nullable[T]) for query params
				expr, err := writeFieldExpr("config", paramAttr, false, true)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&b, "\t\t%s: %s,\n", oapiField, expr)
			}
		}
		b.WriteString("\t}\n")
	}

	callArgs := []string{"ctx"}
	for _, pp := range pathParams {
		a := attrByName[pp.Name]
		pathAttr := a
		pathAttr.Schema.Nullable = false
		pathAttr.Required = true
		expr, err := writeFieldExpr("config", pathAttr, false, false)
		if err != nil {
			return nil, err
		}
		callArgs = append(callArgs, expr)
	}
	if len(queryParams) > 0 {
		callArgs = append(callArgs, "params")
	}
	fmt.Fprintf(&b, "\trawResp, err := d.client.OpenAPI().%s(%s)\n", methodName, strings.Join(callArgs, ", "))
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n", oapiGoName(respName), httpMethod, "/api"+cfg.Read.Path, statusCode)
	b.WriteString("\tif err != nil {\n")
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", errSummary)
	b.WriteString("\t\treturn\n\t}\n\n")

	fmt.Fprintf(&b, "\tstate := %s{\n", cfg.ModelName)
	for _, a := range attrs {
		if a.HasRead {
			expr, err := readAssignExpr(a)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, "\t\t%s: %s,\n", a.GoField, expr)
		} else if vName, ok := defaultVars[a.Name]; ok {
			switch a.Schema.Type {
			case "string":
				fmt.Fprintf(&b, "\t\t%s: types.StringValue(%s),\n", a.GoField, vName)
			case "integer":
				fmt.Fprintf(&b, "\t\t%s: types.Int64Value(%s),\n", a.GoField, vName)
			case "number":
				fmt.Fprintf(&b, "\t\t%s: types.Float64Value(%s),\n", a.GoField, vName)
			case "boolean":
				fmt.Fprintf(&b, "\t\t%s: types.BoolValue(%s),\n", a.GoField, vName)
			}
		} else {
			fmt.Fprintf(&b, "\t\t%s: config.%s,\n", a.GoField, a.GoField)
		}
	}
	b.WriteString("\t}\n")
	b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &state)...)\n")
	b.WriteString("}\n")

	return formatGoFile(b.Bytes())
}

func generateSingletonResource(spec *OpenAPISpec, cfg ResourceConfig) ([]byte, error) {
	readOp, err := spec.lookupOperation(cfg.Read.Method, cfg.Read.Path)
	if err != nil {
		return nil, err
	}
	readStatus, readRespName, readRespSchema, err := spec.successResponseSchema(readOp)
	if err != nil {
		return nil, err
	}
	updateOp, err := spec.lookupOperation(cfg.Update.Method, cfg.Update.Path)
	if err != nil {
		return nil, err
	}
	updateReqName, updateReqSchema, err := spec.requestBodySchema(updateOp)
	if err != nil {
		return nil, err
	}
	updateStatus, updateRespName, updateRespSchema, err := spec.successResponseSchema(updateOp)
	if err != nil {
		return nil, err
	}

	writeClaimed, _ := claimedWireFields(cfg.Attributes)
	paramMap := map[string]Parameter{}
	var available []string
	for _, op := range []*Operation{updateOp, readOp} {
		for _, p := range op.Parameters {
			if p.In == "path" {
				if _, seen := paramMap[p.Name]; !seen {
					paramMap[p.Name] = p
					available = append(available, p.Name)
				}
			}
		}
	}
	var reqKeys []string
	for k := range updateReqSchema.Properties {
		if writeClaimed[k] {
			continue
		}
		reqKeys = append(reqKeys, k)
	}
	sort.Strings(reqKeys)
	available = append(available, reqKeys...)
	order := orderedKeys(cfg.Order, cfg.Attributes, available)

	var bodyAttrs []attrPlan
	var paramAttrs []attrPlan
	for _, name := range order {
		ac := cfg.Attributes[name]
		goField := ac.GoField
		if goField == "" {
			goField = defaultModelFieldName(name)
		}
		if p, ok := paramMap[name]; ok {
			rs, err := spec.resolveSchema(p.Schema)
			if err != nil {
				return nil, fmt.Errorf("resolve path param %q: %w", name, err)
			}
			desc := ac.Description
			if desc == "" {
				desc = rs.Description
			}
			paramAttrs = append(paramAttrs, attrPlan{
				Name:        name,
				GoField:     goField,
				Schema:      rs,
				Required:    true,
				Immutable:   true,
				Sensitive:   isSensitiveAttr(name, ac, rs),
				ParamIn:     "path",
				Description: desc,
				Validator:   ac.Validator,
			})
			continue
		}

		writeField := ac.WriteField
		if writeField == "" {
			writeField = name
		}
		readField := ac.ReadField
		if readField == "" {
			readField = name
		}
		reqProp, ok := updateReqSchema.Properties[writeField]
		if !ok {
			return nil, fmt.Errorf("attribute %q (write_field %q) not found in request schema %q", name, writeField, updateReqName)
		}
		reqResolved, err := spec.resolvePropertySchema(updateReqName, writeField, reqProp)
		if err != nil {
			return nil, fmt.Errorf("resolve request property %q: %w", writeField, err)
		}
		readProp, ok := readRespSchema.Properties[readField]
		if !ok {
			return nil, fmt.Errorf("attribute %q (read_field %q) not found in read response schema %q", name, readField, readRespName)
		}
		readResolved, err := spec.resolvePropertySchema(readRespName, readField, readProp)
		if err != nil {
			return nil, fmt.Errorf("resolve read property %q: %w", readField, err)
		}
		if _, ok := updateRespSchema.Properties[writeField]; !ok {
			if _, okRead := updateRespSchema.Properties[readField]; !okRead {
				return nil, fmt.Errorf("attribute %q (write_field %q / read_field %q) not found in update response schema %q", name, writeField, readField, updateRespName)
			}
		}

		reqd := isRequired(updateReqSchema, writeField) && !reqResolved.Nullable
		desc := ac.Description
		if desc == "" {
			desc = reqResolved.Description
		}
		bodyAttrs = append(bodyAttrs, attrPlan{
			Name:         name,
			GoField:      goField,
			ReadField:    readField,
			WriteField:   writeField,
			Schema:       reqResolved,
			ReadSchema:   readResolved,
			HasRead:      true,
			ReadRequired: isRequired(readRespSchema, readField),
			HasWrite:     true,
			Required:     reqd,
			Optional:     !reqd,
			Computed:     !reqd && reqResolved.HasDefault,
			Sensitive:    isSensitiveAttr(name, ac, reqResolved),
			ClearOnNull:  ac.ClearOnNull,
			Description:  desc,
			Validator:    ac.Validator,
		})
	}

	paramByName := map[string]attrPlan{}
	for _, a := range paramAttrs {
		paramByName[a.Name] = a
	}

	allAttrs := append(append([]attrPlan{}, paramAttrs...), bodyAttrs...)

	stdlib := []string{`"context"`, `"net/http"`, `"strings"`}
	thirdParty := []string{
		`"github.com/hashicorp/terraform-plugin-framework/diag"`,
		`"github.com/hashicorp/terraform-plugin-framework/path"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/tfsdk"`,
		`"github.com/hashicorp/terraform-plugin-framework/types"`,
		`logclient "github.com/pydantic/terraform-provider-logfire/internal/client"`,
		`"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"`,
	}

	hasValidators := false
	for _, a := range allAttrs {
		if vs := buildValidators(a); vs != nil {
			hasValidators = true
			addUnique(&thirdParty, fmt.Sprintf("%s %q", vs.ImportAlias, vs.ImportPath))
			if vs.NeedsRegexp {
				addUnique(&stdlib, `"regexp"`)
			}
		}
		if ds, err := buildResourceDefault(a); err != nil {
			return nil, err
		} else if ds != nil {
			addUnique(&thirdParty, fmt.Sprintf("%q", ds.ImportPath))
		}
		if a.Immutable {
			addPlanModifierImport(&thirdParty, a.Schema.Type)
		}
	}
	if hasValidators {
		addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
	}

	var resetFields []string
	if cfg.Delete != nil && !cfg.Delete.ResetAllNull && len(cfg.Delete.Reset) > 0 {
		matchedReset := map[string]bool{}
		for _, a := range bodyAttrs {
			if val, ok := cfg.Delete.Reset[a.Name]; ok {
				matchedReset[a.Name] = true
				lit, err := resetLiteralExpr(a, val)
				if err != nil {
					return nil, err
				}
				if strings.Contains(lit, "nullable.") {
					addUnique(&thirdParty, `"github.com/oapi-codegen/nullable"`)
				}
				resetFields = append(resetFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), lit))
			}
		}
		var unknownReset []string
		for k := range cfg.Delete.Reset {
			if !matchedReset[k] {
				unknownReset = append(unknownReset, k)
			}
		}
		if len(unknownReset) > 0 {
			sort.Strings(unknownReset)
			return nil, fmt.Errorf("delete.reset references unknown attribute(s): %v", unknownReset)
		}
	}

	var b bytes.Buffer
	writeHeader(&b)
	writeImports(&b, stdlib, thirdParty)

	readMethodName := oapiGoName(readOp.OperationID)
	updateMethodName := oapiGoName(updateOp.OperationID)
	readHTTP, err := httpMethodConst(cfg.Read.Method)
	if err != nil {
		return nil, err
	}
	updateHTTP, err := httpMethodConst(cfg.Update.Method)
	if err != nil {
		return nil, err
	}
	readRoute := "/api" + cfg.Read.Path
	updateRoute := "/api" + cfg.Update.Path

	fmt.Fprintf(&b, "// %s manages %s.\n", cfg.TypeName, cfg.DisplayName)
	fmt.Fprintf(&b, "type %s struct{ configured }\n\n", cfg.TypeName)

	fmt.Fprintf(&b, "type %s struct {\n", cfg.ModelName)
	b.WriteString("\tID types.String `tfsdk:\"id\"`\n")
	for _, a := range allAttrs {
		tfT, err := tfTypeName(a.Schema.Type)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t%s %s `tfsdk:%q`\n", a.GoField, tfT, a.Name)
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tresp.TypeName = req.ProviderTypeName + %q\n}\n\n", "_"+cfg.Name)

	idDesc := cfg.IDDescription
	if idDesc == "" {
		if cfg.SingletonID != "" {
			idDesc = fmt.Sprintf("Always `%s`.", cfg.SingletonID)
		} else {
			idDesc = "Resource identifier."
		}
	}

	fmt.Fprintf(&b, "func (r *%s) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {\n", cfg.TypeName)
	b.WriteString("\tresp.Schema = schema.Schema{\n")
	fmt.Fprintf(&b, "\t\tMarkdownDescription: %q,\n", cfg.Description)
	b.WriteString("\t\tAttributes: map[string]schema.Attribute{\n")
	b.WriteString("\t\t\t\"id\": schema.StringAttribute{\n")
	b.WriteString("\t\t\t\tComputed: true,\n")
	fmt.Fprintf(&b, "\t\t\t\tMarkdownDescription: %q,\n", idDesc)
	b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},\n")
	b.WriteString("\t\t\t},\n")
	for _, a := range allAttrs {
		attrT, err := schemaAttrType(a.Schema.Type)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t\t\t%q: %s{\n", a.Name, attrT)
		if a.Required {
			b.WriteString("\t\t\t\tRequired: true,\n")
		}
		if a.Optional {
			b.WriteString("\t\t\t\tOptional: true,\n")
		}
		if a.Computed {
			b.WriteString("\t\t\t\tComputed: true,\n")
		}
		if a.Sensitive {
			b.WriteString("\t\t\t\tSensitive: true,\n")
		}
		fmt.Fprintf(&b, "\t\t\t\tMarkdownDescription: %q,\n", a.Description)
		if ds, err := buildResourceDefault(a); err != nil {
			return nil, err
		} else if ds != nil {
			fmt.Fprintf(&b, "\t\t\t\tDefault: %s,\n", ds.Expr)
		}
		if vs := buildValidators(a); vs != nil {
			fmt.Fprintf(&b, "\t\t\t\tValidators: %s{%s},\n", vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		if a.Immutable {
			emitRequiresReplaceModifier(&b, a.Schema.Type)
		}
		b.WriteString("\t\t\t},\n")
	}
	b.WriteString("\t\t},\n\t}\n}\n\n")

	// Create
	fmt.Fprintf(&b, "func (r *%s) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, \"Create\")\n}\n\n")

	projectVar := "projectId"
	if cfg.IDFromParam != "" {
		projectVar = oapiVarName(cfg.IDFromParam)
	}

	// Read
	fmt.Fprintf(&b, "func (r *%s) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
	b.WriteString("\tif state.ID.ValueString() == \"\" {\n\t\tresp.State.RemoveResource(ctx)\n\t\treturn\n\t}\n")

	readArgs, err := emitSingletonPathArgs(&b, readOp, paramByName, "state")
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", readMethodName, strings.Join(readArgs, ", "))
	decodeRoute := readRoute
	if cfg.ProjectScoped || cfg.Read.MissingRouteFallback != nil {
		decodeRoute = ""
	}
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n",
		oapiGoName(readRespName), readHTTP, decodeRoute, readStatus)

	if cfg.ProjectScoped {
		fmt.Fprintf(&b, "\terr = r.classify(ctx, %s, http.MethodGet, err)\n", projectVar)
		b.WriteString("\tif logclient.IsNotFoundError(err) {\n\t\tresp.State.RemoveResource(ctx)\n\t\treturn\n\t}\n")
	}
	b.WriteString("\tif err != nil {\n")
	if fb := cfg.Read.MissingRouteFallback; fb != nil {
		fbHTTP, err := httpMethodConst(fb.Method)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t\trv, _ := openapi.LookupRouteVersion(%s, %q)\n", fbHTTP, "/api"+fb.Path)
		fmt.Fprintf(&b, "\t\terr = logclient.UnavailableIfMissingRoute(err, %s, %q, rv.MinimumRelease, rv.MinimumChart)\n", readHTTP, readRoute)
	}
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Read "+cfg.DisplayName+" failed")
	b.WriteString("\t\treturn\n\t}\n")

	if cfg.SingletonID != "" {
		fmt.Fprintf(&b, "\tstate.ID = types.StringValue(%q)\n", cfg.SingletonID)
	} else {
		fmt.Fprintf(&b, "\tstate.ID = types.StringValue(%s)\n", oapiVarName(cfg.IDFromParam))
	}
	for _, a := range bodyAttrs {
		expr, err := readAssignExpr(a)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\tstate.%s = %s\n", a.GoField, expr)
	}
	b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &state)...)\n}\n\n")

	// Update
	fmt.Fprintf(&b, "func (r *%s) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {\n\t\treturn\n\t}\n")
	b.WriteString("\tr.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, \"Update\")\n}\n\n")

	// Delete
	fmt.Fprintf(&b, "func (r *%s) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {\n\t\treturn\n\t}\n")
	delArgs, err := emitSingletonPathArgs(&b, updateOp, paramByName, "state")
	if err != nil {
		return nil, err
	}

	if cfg.Delete != nil && cfg.Delete.ResetAllNull {
		fmt.Fprintf(&b, "\tvar empty %s\n", cfg.ModelName)
		for _, a := range bodyAttrs {
			expr, err := writeFieldExpr("empty", a, true, true)
			if err != nil {
				return nil, err
			}
			resetFields = append(resetFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
		}
	}
	delArgs = append(delArgs, fmt.Sprintf("openapi.%s{%s}", oapiGoName(updateReqName), strings.Join(resetFields, ", ")))
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", updateMethodName, strings.Join(delArgs, ", "))
	checkRoute := updateRoute
	if cfg.ProjectScoped {
		checkRoute = ""
	}
	fmt.Fprintf(&b, "\terr = logclient.CheckOpenAPIResponse(ctx, %s, %q, rawResp, err, %d)\n", updateHTTP, checkRoute, updateStatus)
	if cfg.ProjectScoped {
		fmt.Fprintf(&b, "\terr = r.classify(ctx, %s, %s, err)\n", projectVar, updateHTTP)
		b.WriteString("\tif err != nil && !logclient.IsNotFoundError(err) {\n")
	} else {
		b.WriteString("\tif err != nil {\n")
	}
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Delete "+cfg.DisplayName+" failed")
	b.WriteString("\t}\n}\n\n")

	// ImportState
	exampleRes := cfg.Import.ExampleResource
	if exampleRes == "" {
		exampleRes = "this"
	}
	fmt.Fprintf(&b, "func (r *%s) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {\n", cfg.TypeName)
	b.WriteString("\trawID := strings.TrimSpace(req.ID)\n")
	if cfg.SingletonID != "" {
		fmt.Fprintf(&b, "\tif rawID != %q {\n", cfg.SingletonID)
		fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(\"Invalid import ID\",\n\t\t\t%q)\n",
			fmt.Sprintf(`Expected %q. Example: terraform import logfire_%s.%s %q`, cfg.SingletonID, cfg.Name, exampleRes, cfg.SingletonID))
		b.WriteString("\t\treturn\n\t}\n")
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"id\"), rawID)...)\n")
	} else {
		idParam := paramByName[cfg.IDFromParam]
		exampleID := cfg.Import.ExampleID
		if exampleID == "" {
			exampleID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00"
		}
		if idParam.Validator == "lowercase_uuid" {
			b.WriteString("\tif !lowercaseUUIDPattern.MatchString(rawID) {\n")
			fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(\"Invalid import ID\",\n\t\t\t%q)\n",
				fmt.Sprintf(`Expected the lowercase project UUID. Example: terraform import logfire_%s.%s %q`, cfg.Name, exampleRes, exampleID))
			b.WriteString("\t\treturn\n\t}\n")
		} else {
			b.WriteString("\tif rawID == \"\" {\n")
			fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(\"Invalid import ID\",\n\t\t\t%q)\n",
				fmt.Sprintf(`Expected %s. Example: terraform import logfire_%s.%s %q`, cfg.IDFromParam, cfg.Name, exampleRes, exampleID))
			b.WriteString("\t\treturn\n\t}\n")
		}
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"id\"), rawID)...)\n")
		fmt.Fprintf(&b, "\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(%q), rawID)...)\n", cfg.IDFromParam)
	}
	b.WriteString("}\n\n")

	// apply helper
	fmt.Fprintf(&b, "func (r *%s) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, action string) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar model %s\n", cfg.ModelName)
	b.WriteString("\tdiags.Append(plan.Get(ctx, &model)...)\n")
	b.WriteString("\tif diags.HasError() {\n\t\treturn\n\t}\n")
	emitRequiredBoolGuards(&b, "model", "diags", bodyAttrs)
	emitSecretRedaction(&b, "model", allAttrs)

	applyArgs, err := emitSingletonPathArgs(&b, updateOp, paramByName, "model")
	if err != nil {
		return nil, err
	}
	var writeFields []string
	for _, a := range bodyAttrs {
		clearNulls := shouldClearNulls(a)
		expr, err := writeFieldExpr("model", a, clearNulls, true)
		if err != nil {
			return nil, err
		}
		writeFields = append(writeFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
	}
	applyArgs = append(applyArgs, fmt.Sprintf("openapi.%s{\n\t\t%s,\n\t}", oapiGoName(updateReqName), strings.Join(writeFields, ",\n\t\t")))
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", updateMethodName, strings.Join(applyArgs, ", "))
	applyRoute := updateRoute
	if cfg.ProjectScoped {
		applyRoute = ""
	}
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n",
		oapiGoName(updateRespName), updateHTTP, applyRoute, updateStatus)
	if cfg.ProjectScoped {
		fmt.Fprintf(&b, "\terr = r.classify(ctx, %s, %s, err)\n", projectVar, updateHTTP)
	}
	b.WriteString("\tif err != nil {\n")
	fmt.Fprintf(&b, "\t\tdiags.AddError(action+%q, err.Error())\n", " "+cfg.DisplayName+" failed")
	b.WriteString("\t\treturn\n\t}\n")
	if cfg.SingletonID != "" {
		fmt.Fprintf(&b, "\tmodel.ID = types.StringValue(%q)\n", cfg.SingletonID)
	} else {
		fmt.Fprintf(&b, "\tmodel.ID = types.StringValue(%s)\n", oapiVarName(cfg.IDFromParam))
	}
	for _, a := range bodyAttrs {
		updateAttr := a
		upField := a.WriteField
		upProp, ok := updateRespSchema.Properties[upField]
		if !ok {
			upField = a.ReadField
			upProp = updateRespSchema.Properties[upField]
		}
		updateAttr.ReadField = upField
		upResolved, err := spec.resolvePropertySchema(updateRespName, upField, upProp)
		if err != nil {
			return nil, fmt.Errorf("resolve update response property %q: %w", upField, err)
		}
		updateAttr.ReadSchema = upResolved
		updateAttr.ReadRequired = isRequired(updateRespSchema, upField)
		expr, err := readAssignExpr(updateAttr)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\tmodel.%s = %s\n", a.GoField, expr)
	}
	b.WriteString("\tdiags.Append(state.Set(ctx, &model)...)\n}\n")

	if cfg.ProjectScoped {
		b.WriteString("\n")
		fmt.Fprintf(&b, "func (r *%s) classify(ctx context.Context, projectID, method string, err error) error {\n", cfg.TypeName)
		b.WriteString("\tif logclient.IsNotFoundError(err) &&\n\t\t!projectMissing(ctx, r.client, projectID, err) {\n")
		fmt.Fprintf(&b, "\t\treturn logclient.UnavailableIfMissingRoute(err, method, %q, \"\", \"\")\n", updateRoute)
		b.WriteString("\t}\n\treturn err\n}\n")
	}

	return formatGoFile(b.Bytes())
}

func generateCRUDResource(spec *OpenAPISpec, cfg ResourceConfig) ([]byte, error) {
	createOp, err := spec.lookupOperation(cfg.Create.Method, cfg.Create.Path)
	if err != nil {
		return nil, err
	}
	createReqName, createReqSchema, err := spec.requestBodySchema(createOp)
	if err != nil {
		return nil, err
	}
	createStatus, createRespName, createRespSchema, err := spec.successResponseSchema(createOp)
	if err != nil {
		return nil, err
	}

	readOp, err := spec.lookupOperation(cfg.Read.Method, cfg.Read.Path)
	if err != nil {
		return nil, err
	}
	readStatus, readRespName, readRespSchema, err := spec.successResponseSchema(readOp)
	if err != nil {
		return nil, err
	}

	var updateOp *Operation
	var updateReqName string
	var updateReqSchema *Schema
	var updateStatus int
	var updateRespName string
	var updateRespSchema *Schema
	if cfg.Update != nil {
		updateOp, err = spec.lookupOperation(cfg.Update.Method, cfg.Update.Path)
		if err != nil {
			return nil, err
		}
		updateReqName, updateReqSchema, err = spec.requestBodySchema(updateOp)
		if err != nil {
			return nil, err
		}
		updateStatus, updateRespName, updateRespSchema, err = spec.successResponseSchema(updateOp)
		if err != nil {
			return nil, err
		}
	}

	deleteOp, err := spec.lookupOperation(cfg.Delete.Method, cfg.Delete.Path)
	if err != nil {
		return nil, err
	}

	idField := cfg.IDField
	if idField == "" {
		idField = "id"
	}

	writeClaimed, readClaimed := claimedWireFields(cfg.Attributes)

	paramMap := map[string]Parameter{}
	var available []string
	for _, p := range createOp.Parameters {
		if p.In == "path" {
			paramMap[p.Name] = p
			available = append(available, p.Name)
		}
	}
	var bodyKeys []string
	for k := range createReqSchema.Properties {
		if (k == "id" && idField == "id") || writeClaimed[k] {
			continue
		}
		bodyKeys = append(bodyKeys, k)
	}
	sort.Strings(bodyKeys)
	available = append(available, bodyKeys...)
	var readOnlyKeys []string
	for k := range readRespSchema.Properties {
		if (k == "id" && idField == "id") || paramMap[k].Name != "" || readClaimed[k] {
			continue
		}
		if _, inCreate := createReqSchema.Properties[k]; !inCreate {
			readOnlyKeys = append(readOnlyKeys, k)
		}
	}
	sort.Strings(readOnlyKeys)
	available = append(available, readOnlyKeys...)
	order := orderedKeys(cfg.Order, cfg.Attributes, available)

	var paramAttrs, writeAttrs, computedAttrs []attrPlan
	for _, name := range order {
		if name == "id" && idField == "id" {
			continue
		}
		ac := cfg.Attributes[name]
		goField := ac.GoField
		if goField == "" {
			goField = defaultModelFieldName(name)
		}
		if p, ok := paramMap[name]; ok {
			rs, err := spec.resolveSchema(p.Schema)
			if err != nil {
				return nil, fmt.Errorf("resolve path param %q: %w", name, err)
			}
			desc := ac.Description
			if desc == "" {
				desc = rs.Description
			}
			paramAttrs = append(paramAttrs, attrPlan{
				Name:        name,
				GoField:     goField,
				Schema:      rs,
				Required:    true,
				Immutable:   true,
				Sensitive:   isSensitiveAttr(name, ac, rs),
				ParamIn:     "path",
				Description: desc,
				Validator:   ac.Validator,
			})
			continue
		}

		writeField := ac.WriteField
		if writeField == "" {
			writeField = name
		}
		readField := ac.ReadField
		if readField == "" {
			readField = name
		}
		createProp, inCreate := createReqSchema.Properties[writeField]
		readProp, inRead := readRespSchema.Properties[readField]
		createRespProp, inCreateResp := createRespSchema.Properties[readField]
		if !inCreate && !inRead && !inCreateResp {
			return nil, fmt.Errorf("attribute %q not found in create schema %q, create response %q, or read schema %q", name, createReqName, createRespName, readRespName)
		}

		if inCreate && !ac.ComputedOnly {
			cs, err := spec.resolvePropertySchema(createReqName, writeField, createProp)
			if err != nil {
				return nil, fmt.Errorf("resolve create property %q: %w", writeField, err)
			}
			var rs ResolvedSchema
			if inRead {
				rs, err = spec.resolvePropertySchema(readRespName, readField, readProp)
				if err != nil {
					return nil, fmt.Errorf("resolve read property %q: %w", readField, err)
				}
			}
			reqd := isRequired(createReqSchema, writeField) && !cs.Nullable
			desc := ac.Description
			if desc == "" {
				desc = cs.Description
			}
			immutable := ac.Immutable || updateOp == nil
			if updateReqSchema != nil {
				if _, inUpdate := updateReqSchema.Properties[writeField]; !inUpdate {
					immutable = true
				}
			}
			writeAttrs = append(writeAttrs, attrPlan{
				Name:         name,
				GoField:      goField,
				ReadField:    readField,
				WriteField:   writeField,
				Schema:       cs,
				ReadSchema:   rs,
				HasRead:      inRead,
				ReadRequired: inRead && isRequired(readRespSchema, readField),
				HasWrite:     true,
				Required:     reqd,
				Optional:     !reqd,
				Computed:     !reqd && cs.HasDefault,
				Sensitive:    isSensitiveAttr(name, ac, cs),
				Immutable:    immutable,
				ClearOnNull:  ac.ClearOnNull,
				Description:  desc,
				Validator:    ac.Validator,
			})
			continue
		}

		var rs ResolvedSchema
		if inRead {
			rs, err = spec.resolvePropertySchema(readRespName, readField, readProp)
			if err != nil {
				return nil, fmt.Errorf("resolve computed property %q: %w", readField, err)
			}
		} else {
			rs, err = spec.resolvePropertySchema(createRespName, readField, createRespProp)
			if err != nil {
				return nil, fmt.Errorf("resolve create-only computed property %q: %w", readField, err)
			}
		}
		desc := ac.Description
		if desc == "" {
			desc = rs.Description
		}
		computedAttrs = append(computedAttrs, attrPlan{
			Name:         name,
			GoField:      goField,
			ReadField:    readField,
			Schema:       rs,
			ReadSchema:   rs,
			HasRead:      inRead,
			ReadRequired: inRead && isRequired(readRespSchema, readField),
			Computed:     true,
			UseState:     ac.ImmutableComputed || name == "created_at" || !inRead,
			Sensitive:    isSensitiveAttr(name, ac, rs),
			Description:  desc,
		})
	}

	allAttrs := make([]attrPlan, 0, len(paramAttrs)+len(writeAttrs)+len(computedAttrs))
	allAttrs = append(allAttrs, paramAttrs...)
	allAttrs = append(allAttrs, writeAttrs...)
	allAttrs = append(allAttrs, computedAttrs...)

	stdlib := []string{`"context"`, `"net/http"`, `"strings"`}
	thirdParty := []string{
		`"github.com/hashicorp/terraform-plugin-framework/path"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/types"`,
		`logclient "github.com/pydantic/terraform-provider-logfire/internal/client"`,
		`"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"`,
	}

	hasValidators := false
	for _, a := range allAttrs {
		if vs := buildValidators(a); vs != nil {
			hasValidators = true
			addUnique(&thirdParty, fmt.Sprintf("%s %q", vs.ImportAlias, vs.ImportPath))
			if vs.NeedsRegexp {
				addUnique(&stdlib, `"regexp"`)
			}
		}
		if ds, err := buildResourceDefault(a); err != nil {
			return nil, err
		} else if ds != nil {
			addUnique(&thirdParty, fmt.Sprintf("%q", ds.ImportPath))
		}
		if a.Immutable || a.UseState {
			addPlanModifierImport(&thirdParty, a.Schema.Type)
		}
	}
	if hasValidators {
		addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
	}

	var b bytes.Buffer
	writeHeader(&b)
	writeImports(&b, stdlib, thirdParty)

	fmt.Fprintf(&b, "// %s manages %s.\n", cfg.TypeName, cfg.DisplayName)
	fmt.Fprintf(&b, "type %s struct{ configured }\n\n", cfg.TypeName)

	fmt.Fprintf(&b, "type %s struct {\n", cfg.ModelName)
	b.WriteString("\tID types.String `tfsdk:\"id\"`\n")
	for _, a := range allAttrs {
		tfT, err := tfTypeName(a.Schema.Type)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t%s %s `tfsdk:%q`\n", a.GoField, tfT, a.Name)
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tresp.TypeName = req.ProviderTypeName + %q\n}\n\n", "_"+cfg.Name)

	idDesc := cfg.IDDescription
	if idDesc == "" {
		idDesc = fmt.Sprintf("Identifier of the %s.", cfg.DisplayName)
	}

	fmt.Fprintf(&b, "func (r *%s) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {\n", cfg.TypeName)
	b.WriteString("\tresp.Schema = schema.Schema{\n")
	fmt.Fprintf(&b, "\t\tMarkdownDescription: %q,\n", cfg.Description)
	b.WriteString("\t\tAttributes: map[string]schema.Attribute{\n")
	b.WriteString("\t\t\t\"id\": schema.StringAttribute{\n")
	b.WriteString("\t\t\t\tComputed: true,\n")
	fmt.Fprintf(&b, "\t\t\t\tMarkdownDescription: %q,\n", idDesc)
	b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},\n")
	b.WriteString("\t\t\t},\n")
	for _, a := range allAttrs {
		attrT, err := schemaAttrType(a.Schema.Type)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t\t\t%q: %s{\n", a.Name, attrT)
		if a.Required {
			b.WriteString("\t\t\t\tRequired: true,\n")
		}
		if a.Optional {
			b.WriteString("\t\t\t\tOptional: true,\n")
		}
		if a.Computed {
			b.WriteString("\t\t\t\tComputed: true,\n")
		}
		if a.Sensitive {
			b.WriteString("\t\t\t\tSensitive: true,\n")
		}
		fmt.Fprintf(&b, "\t\t\t\tMarkdownDescription: %q,\n", a.Description)
		if ds, err := buildResourceDefault(a); err != nil {
			return nil, err
		} else if ds != nil {
			fmt.Fprintf(&b, "\t\t\t\tDefault: %s,\n", ds.Expr)
		}
		if vs := buildValidators(a); vs != nil {
			fmt.Fprintf(&b, "\t\t\t\tValidators: %s{%s},\n", vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		if a.Immutable {
			emitRequiresReplaceModifier(&b, a.Schema.Type)
		} else if a.UseState {
			emitUseStateForUnknownModifier(&b, a.Schema.Type)
		}
		b.WriteString("\t\t\t},\n")
	}
	b.WriteString("\t\t},\n\t}\n}\n\n")

	// refresh helper
	fmt.Fprintf(&b, "func (m *%s) refresh(out *openapi.%s) {\n", cfg.ModelName, oapiGoName(readRespName))
	fmt.Fprintf(&b, "\tm.ID = types.StringValue(out.%s)\n", oapiGoName(idField))
	for _, a := range allAttrs {
		if !a.HasRead {
			continue
		}
		expr, err := readAssignExpr(a)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\tm.%s = %s\n", a.GoField, expr)
	}
	b.WriteString("}\n\n")

	readHTTP, err := httpMethodConst(cfg.Read.Method)
	if err != nil {
		return nil, err
	}

	// Create
	createHTTP, err := httpMethodConst(cfg.Create.Method)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "func (r *%s) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar plan %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
	emitRequiredBoolGuards(&b, "plan", "&resp.Diagnostics", writeAttrs)
	emitSecretRedaction(&b, "plan", writeAttrs)
	createArgs := buildItemCallArgs(createOp, allAttrs, "plan")
	var createFields []string
	for _, a := range writeAttrs {
		expr, err := writeFieldExpr("plan", a, false, true)
		if err != nil {
			return nil, err
		}
		createFields = append(createFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
	}
	createArgs = append(createArgs, fmt.Sprintf("openapi.%s{\n\t\t%s,\n\t}", oapiGoName(createReqName), strings.Join(createFields, ",\n\t\t")))
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", oapiGoName(createOp.OperationID), strings.Join(createArgs, ", "))
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n",
		oapiGoName(createRespName), createHTTP, "/api"+cfg.Create.Path, createStatus)
	b.WriteString("\tif err != nil {\n")
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Create "+cfg.DisplayName+" failed")
	b.WriteString("\t\treturn\n\t}\n")
	projectField := "ProjectID"
	for _, a := range allAttrs {
		if a.Name == "project_id" {
			projectField = a.GoField
		}
	}

	if createRespName == readRespName {
		b.WriteString("\tplan.refresh(out)\n")
	} else {
		fmt.Fprintf(&b, "\tplan.ID = types.StringValue(out.%s)\n", oapiGoName(idField))
		var missingComputed []attrPlan
		for _, a := range allAttrs {
			if prop, ok := createRespSchema.Properties[a.ReadField]; ok && a.ReadField != "" {
				cs, err := spec.resolvePropertySchema(createRespName, a.ReadField, prop)
				if err != nil {
					return nil, fmt.Errorf("resolve create response property %q: %w", a.ReadField, err)
				}
				expr, err := readAssignExprWithSchema(cs, a.ReadField, a.Name, isRequired(createRespSchema, a.ReadField))
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&b, "\tplan.%s = %s\n", a.GoField, expr)
			} else if a.Computed && a.HasRead {
				nullExpr, err := tfNullExpr(a.Schema.Type)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&b, "\tplan.%s = %s\n", a.GoField, nullExpr)
				missingComputed = append(missingComputed, a)
			}
		}
		if len(missingComputed) > 0 {
			// Persist the created resource before the fallible follow-up Read so a transient GET
			// failure never orphans the remote resource in Terraform state.
			b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)\n")
			b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
			followArgs := buildItemCallArgs(readOp, paramAttrs, "plan")
			fmt.Fprintf(&b, "\treadRaw, readErr := r.client.OpenAPI().%s(%s)\n", oapiGoName(readOp.OperationID), strings.Join(followArgs, ", "))
			followRoute := "/api" + cfg.Read.Path
			if cfg.ProjectScoped {
				followRoute = ""
			}
			fmt.Fprintf(&b, "\treadOut, readErr := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, readRaw, readErr, %d)\n",
				oapiGoName(readRespName), readHTTP, followRoute, readStatus)
			if cfg.ProjectScoped {
				fmt.Fprintf(&b, "\treadErr = r.classify(ctx, plan.%s.ValueString(), %s, %q, readErr)\n", projectField, readHTTP, "/api"+cfg.Read.Path)
			}
			b.WriteString("\tif readErr != nil {\n")
			fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, readErr.Error())\n", "Read "+cfg.DisplayName+" after Create failed")
			b.WriteString("\t\treturn\n\t}\n")
			for _, a := range missingComputed {
				expr, err := readAssignExpr(a)
				if err != nil {
					return nil, err
				}
				expr = strings.ReplaceAll(expr, "out.", "readOut.")
				fmt.Fprintf(&b, "\tplan.%s = %s\n", a.GoField, expr)
			}
		}
	}
	b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)\n}\n\n")

	// Read
	fmt.Fprintf(&b, "func (r *%s) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
	b.WriteString("\tif state.ID.ValueString() == \"\" {\n\t\tresp.State.RemoveResource(ctx)\n\t\treturn\n\t}\n")
	readArgs := buildItemCallArgs(readOp, paramAttrs, "state")
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", oapiGoName(readOp.OperationID), strings.Join(readArgs, ", "))
	readDecodeRoute := "/api" + cfg.Read.Path
	if cfg.ProjectScoped {
		readDecodeRoute = ""
	}
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n",
		oapiGoName(readRespName), readHTTP, readDecodeRoute, readStatus)
	if cfg.ProjectScoped {
		fmt.Fprintf(&b, "\terr = r.classify(ctx, state.%s.ValueString(), %s, %q, err)\n", projectField, readHTTP, "/api"+cfg.Read.Path)
		fmt.Fprintf(&b, "\tif logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, state.%s.ValueString(), err) {\n", projectField)
	} else {
		b.WriteString("\tif logclient.IsNotFoundError(err) {\n")
	}
	b.WriteString("\t\tresp.State.RemoveResource(ctx)\n\t\treturn\n\t}\n")
	b.WriteString("\tif err != nil {\n")
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Read "+cfg.DisplayName+" failed")
	b.WriteString("\t\treturn\n\t}\n")
	b.WriteString("\tstate.refresh(out)\n")
	b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &state)...)\n}\n\n")

	// Update
	fmt.Fprintf(&b, "func (r *%s) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {\n", cfg.TypeName)
	if updateOp == nil {
		fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
		b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
		b.WriteString("\tif resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {\n\t\treturn\n\t}\n")
		fmt.Fprintf(&b, "\tresp.Diagnostics.AddError(\"Update not supported\", %q)\n}\n\n",
			cfg.DisplayName+" cannot be updated in place; Terraform should plan a replacement.")
	} else {
		updateHTTP, err := httpMethodConst(cfg.Update.Method)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\tvar plan, state %s\n", cfg.ModelName)
		b.WriteString("\tresp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)\n")
		b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
		b.WriteString("\tif resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {\n\t\treturn\n\t}\n")
		emitRequiredBoolGuards(&b, "plan", "&resp.Diagnostics", writeAttrs)
		emitSecretRedaction(&b, "plan", writeAttrs)
		updateArgs := buildItemCallArgs(updateOp, paramAttrs, "state")
		var updateFields []string
		for _, a := range writeAttrs {
			upProp, ok := updateReqSchema.Properties[a.WriteField]
			if !ok {
				continue
			}
			upResolved, err := spec.resolvePropertySchema(updateReqName, a.WriteField, upProp)
			if err != nil {
				return nil, fmt.Errorf("resolve update property %q: %w", a.WriteField, err)
			}
			upAttr := a
			upAttr.Schema = upResolved
			upAttr.Required = isRequired(updateReqSchema, a.WriteField) && !upResolved.Nullable
			clearNulls := shouldClearNulls(upAttr)
			expr, err := writeFieldExpr("plan", upAttr, clearNulls, true)
			if err != nil {
				return nil, err
			}
			updateFields = append(updateFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
		}
		updateArgs = append(updateArgs, fmt.Sprintf("openapi.%s{\n\t\t%s,\n\t}", oapiGoName(updateReqName), strings.Join(updateFields, ",\n\t\t")))
		fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", oapiGoName(updateOp.OperationID), strings.Join(updateArgs, ", "))
		updateDecodeRoute := "/api" + cfg.Update.Path
		if cfg.ProjectScoped {
			updateDecodeRoute = ""
		}
		fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n",
			oapiGoName(updateRespName), updateHTTP, updateDecodeRoute, updateStatus)
		if cfg.ProjectScoped {
			fmt.Fprintf(&b, "\terr = r.classify(ctx, state.%s.ValueString(), %s, %q, err)\n", projectField, updateHTTP, "/api"+cfg.Update.Path)
		}
		b.WriteString("\tif err != nil {\n")
		fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Update "+cfg.DisplayName+" failed")
		b.WriteString("\t\treturn\n\t}\n")
		if updateRespName == readRespName {
			b.WriteString("\tplan.refresh(out)\n")
		} else {
			fmt.Fprintf(&b, "\tplan.ID = types.StringValue(out.%s)\n", oapiGoName(idField))
			var missingMutableComputed []attrPlan
			for _, a := range allAttrs {
				if prop, ok := updateRespSchema.Properties[a.ReadField]; ok && a.ReadField != "" {
					us, err := spec.resolvePropertySchema(updateRespName, a.ReadField, prop)
					if err != nil {
						return nil, fmt.Errorf("resolve update response property %q: %w", a.ReadField, err)
					}
					expr, err := readAssignExprWithSchema(us, a.ReadField, a.Name, isRequired(updateRespSchema, a.ReadField))
					if err != nil {
						return nil, err
					}
					fmt.Fprintf(&b, "\tplan.%s = %s\n", a.GoField, expr)
				} else if a.Computed {
					fmt.Fprintf(&b, "\tplan.%s = state.%s\n", a.GoField, a.GoField)
					if a.HasRead && !a.UseState {
						missingMutableComputed = append(missingMutableComputed, a)
					}
				}
			}
			if len(missingMutableComputed) > 0 {
				b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)\n")
				b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
				followArgs := buildItemCallArgs(readOp, paramAttrs, "plan")
				fmt.Fprintf(&b, "\treadRaw, readErr := r.client.OpenAPI().%s(%s)\n", oapiGoName(readOp.OperationID), strings.Join(followArgs, ", "))
				fmt.Fprintf(&b, "\treadOut, readErr := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, readRaw, readErr, %d)\n",
					oapiGoName(readRespName), readHTTP, readDecodeRoute, readStatus)
				if cfg.ProjectScoped {
					fmt.Fprintf(&b, "\treadErr = r.classify(ctx, plan.%s.ValueString(), %s, %q, readErr)\n", projectField, readHTTP, "/api"+cfg.Read.Path)
				}
				b.WriteString("\tif readErr != nil {\n")
				fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, readErr.Error())\n", "Read "+cfg.DisplayName+" after Update failed")
				b.WriteString("\t\treturn\n\t}\n")
				for _, a := range missingMutableComputed {
					expr, err := readAssignExpr(a)
					if err != nil {
						return nil, err
					}
					expr = strings.ReplaceAll(expr, "out.", "readOut.")
					fmt.Fprintf(&b, "\tplan.%s = %s\n", a.GoField, expr)
				}
			}
		}
		b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)\n}\n\n")
	}

	// Delete
	delHTTP, err := httpMethodConst(cfg.Delete.Method)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "func (r *%s) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {\n\t\treturn\n\t}\n")
	delArgs := buildItemCallArgs(deleteOp, paramAttrs, "state")
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", oapiGoName(deleteOp.OperationID), strings.Join(delArgs, ", "))
	delRoute := "/api" + cfg.Delete.Path
	if cfg.ProjectScoped {
		delRoute = ""
	}
	fmt.Fprintf(&b, "\terr = logclient.CheckOpenAPIResponse(ctx, %s, %q, rawResp, err, http.StatusNoContent, http.StatusOK)\n", delHTTP, delRoute)
	if cfg.ProjectScoped {
		fmt.Fprintf(&b, "\terr = r.classify(ctx, state.%s.ValueString(), %s, %q, err)\n", projectField, delHTTP, "/api"+cfg.Delete.Path)
		fmt.Fprintf(&b, "\tif err != nil && !logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, state.%s.ValueString(), err) {\n", projectField)
	} else {
		b.WriteString("\tif err != nil && !logclient.IsNotFoundError(err) {\n")
	}
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Delete "+cfg.DisplayName+" failed")
	b.WriteString("\t}\n}\n\n")

	idAttrName := ""
	if idField != "id" {
		idAttrName = idField
		for _, a := range allAttrs {
			if a.ReadField == idField || a.WriteField == idField || a.Name == idField {
				idAttrName = a.Name
				break
			}
		}
	}

	// ImportState
	exampleRes := cfg.Import.ExampleResource
	if exampleRes == "" {
		exampleRes = "this"
	}
	fmt.Fprintf(&b, "func (r *%s) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {\n", cfg.TypeName)
	if cfg.ProjectScoped {
		b.WriteString("\tparts, err := splitImportParts(strings.TrimSpace(req.ID), 2)\n")
		b.WriteString("\tif err != nil {\n")
		fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(\"Invalid import ID format\", %q)\n",
			fmt.Sprintf(`Expected "project_id/id". Example: terraform import logfire_%s.%s "project-id/resource-id"`, cfg.Name, exampleRes))
		b.WriteString("\t\treturn\n\t}\n")
		for _, a := range paramAttrs {
			if a.Name == "project_id" && a.Validator == "lowercase_uuid" {
				b.WriteString("\tif !lowercaseUUIDPattern.MatchString(parts[0]) {\n")
				b.WriteString("\t\tresp.Diagnostics.AddError(\"Invalid import project_id\", \"Expected a lowercase project UUID.\")\n")
				b.WriteString("\t\treturn\n\t}\n")
			}
		}
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"project_id\"), parts[0])...)\n")
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"id\"), parts[1])...)\n")
		if idAttrName != "" {
			fmt.Fprintf(&b, "\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(%q), parts[1])...)\n", idAttrName)
		}
	} else {
		b.WriteString("\tid := strings.TrimSpace(req.ID)\n")
		b.WriteString("\tif id == \"\" {\n")
		fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(\"Missing import ID\", %q)\n",
			fmt.Sprintf(`Expected the resource ID. Example: terraform import logfire_%s.%s "resource-id"`, cfg.Name, exampleRes))
		b.WriteString("\t\treturn\n\t}\n")
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"id\"), id)...)\n")
		if idAttrName != "" {
			fmt.Fprintf(&b, "\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(%q), id)...)\n", idAttrName)
		}
	}
	b.WriteString("}\n")

	if cfg.ProjectScoped {
		b.WriteString("\n")
		fmt.Fprintf(&b, "func (r *%s) classify(ctx context.Context, projectID, method, route string, err error) error {\n", cfg.TypeName)
		b.WriteString("\tif logclient.IsNotFoundError(err) &&\n\t\t!projectMissing(ctx, r.client, projectID, err) {\n")
		b.WriteString("\t\treturn logclient.UnavailableIfMissingRoute(err, method, route, \"\", \"\")\n")
		b.WriteString("\t}\n\treturn err\n}\n")
	}

	return formatGoFile(b.Bytes())
}

func emitRequiredBoolGuards(b *bytes.Buffer, modelVar, diagsVar string, attrs []attrPlan) {
	for _, a := range attrs {
		if a.Required && a.Schema.Type == "boolean" && !a.Schema.Nullable {
			// Guard against callers (such as Upjet) that bypass schema validation, so
			// an unset value never silently coerces to false.
			fmt.Fprintf(b, "\tif %s.%s.IsNull() || %s.%s.IsUnknown() {\n", modelVar, a.GoField, modelVar, a.GoField)
			fmt.Fprintf(b, "\t\t%s.AddAttributeError(path.Root(%q), %q, %q)\n",
				diagsVar, a.Name, "Missing "+a.Name+" value", fmt.Sprintf("The %s attribute must be explicitly set to true or false.", a.Name))
			b.WriteString("\t\treturn\n\t}\n")
		}
	}
}

func addPlanModifierImport(thirdParty *[]string, apiType string) {
	switch apiType {
	case "boolean":
		addUnique(thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"`)
	case "integer":
		addUnique(thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"`)
	case "number":
		addUnique(thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"`)
	}
}

func emitRequiresReplaceModifier(b *bytes.Buffer, apiType string) {
	switch apiType {
	case "string":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},\n")
	case "boolean":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},\n")
	case "integer":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},\n")
	case "number":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Float64{float64planmodifier.RequiresReplace()},\n")
	}
}

func emitUseStateForUnknownModifier(b *bytes.Buffer, apiType string) {
	switch apiType {
	case "string":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},\n")
	case "boolean":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},\n")
	case "integer":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},\n")
	case "number":
		b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},\n")
	}
}

func emitSingletonPathArgs(b *bytes.Buffer, op *Operation, paramByName map[string]attrPlan, modelVar string) ([]string, error) {
	args := []string{"ctx"}
	for _, p := range op.Parameters {
		if p.In != "path" {
			continue
		}
		a, ok := paramByName[p.Name]
		if !ok {
			return nil, fmt.Errorf("operation %q path parameter %q not mapped to an attribute", op.OperationID, p.Name)
		}
		varName := oapiVarName(a.Name)
		fmt.Fprintf(b, "\t%s := %s.%s.ValueString()\n", varName, modelVar, a.GoField)
		args = append(args, varName)
	}
	return args, nil
}

func buildItemCallArgs(op *Operation, attrs []attrPlan, modelVar string) []string {
	args := []string{"ctx"}
	fieldByName := map[string]string{}
	for _, a := range attrs {
		if a.ParamIn != "path" {
			continue
		}
		fieldByName[a.Name] = a.GoField
		if a.WriteField != "" {
			fieldByName[a.WriteField] = a.GoField
		}
		if a.ReadField != "" {
			fieldByName[a.ReadField] = a.GoField
		}
	}
	for _, p := range op.Parameters {
		if p.In != "path" {
			continue
		}
		if goField, ok := fieldByName[p.Name]; ok {
			args = append(args, fmt.Sprintf("%s.%s.ValueString()", modelVar, goField))
		} else {
			args = append(args, fmt.Sprintf("%s.ID.ValueString()", modelVar))
		}
	}
	return args
}
