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
	Name               string
	GoField            string
	ReadField          string
	WriteField         string
	Schema             ResolvedSchema
	ReadSchema         ResolvedSchema
	CreateRespSchema   ResolvedSchema
	UpdateSchema       ResolvedSchema
	UpdateRespSchema   ResolvedSchema
	HasRead            bool
	ReadRequired       bool
	HasCreateResp      bool
	CreateRespRequired bool
	HasWrite           bool
	HasUpdateWrite     bool
	UpdateRequired     bool
	HasUpdateResp      bool
	UpdateRespRequired bool
	OneTimeSecret      bool
	Required           bool
	Optional           bool
	Computed           bool
	Sensitive          bool
	Immutable          bool
	UseState           bool
	ClearOnNull        *bool
	ParamIn            string // "path", "query", or ""
	Description        string
	Validator          string
	CustomValidator    string
	PatternMessage     string
	CollectionKind     string
	UniqueValues       bool
	ChildModelName     string
	ChildObjectTypeVar string
	Children           []attrPlan
	UnionVariants      []unionVariantPlan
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
		needsStringValidator := false
		hasCustomMinLen := false
		switch a.Validator {
		case "lowercase_uuid":
			msg := "must be a lowercase UUID"
			if a.Name == "project_id" {
				msg = "must be a lowercase project UUID"
			}
			exprs = append(exprs, fmt.Sprintf("stringvalidator.RegexMatches(lowercaseUUIDPattern, %q)", msg))
			needsStringValidator = true
		case "non_empty":
			exprs = append(exprs, "stringvalidator.LengthAtLeast(1)")
			needsStringValidator = true
			hasCustomMinLen = true
		case "optional_rfc3339":
			exprs = append(exprs, "newOptionalRFC3339Validator()")
		}
		if len(a.Schema.Enum) > 0 {
			quoted := make([]string, len(a.Schema.Enum))
			for i, v := range a.Schema.Enum {
				quoted[i] = strconv.Quote(v)
			}
			exprs = append(exprs, fmt.Sprintf("stringvalidator.OneOf(%s)", strings.Join(quoted, ", ")))
			needsStringValidator = true
		}
		minLen := a.Schema.MinLength
		if hasCustomMinLen && minLen != nil && *minLen <= 1 {
			minLen = nil
		}
		if minLen != nil && a.Schema.MaxLength != nil {
			exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthBetween(%d, %d)", *minLen, *a.Schema.MaxLength))
			needsStringValidator = true
		} else if minLen != nil {
			exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthAtLeast(%d)", *minLen))
			needsStringValidator = true
		} else if a.Schema.MaxLength != nil {
			exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthAtMost(%d)", *a.Schema.MaxLength))
			needsStringValidator = true
		}
		if a.Schema.Pattern != "" && a.Validator != "lowercase_uuid" {
			if _, err := regexp.Compile(a.Schema.Pattern); err == nil {
				needsRegexp = true
				needsStringValidator = true
				exprs = append(exprs, fmt.Sprintf("stringvalidator.RegexMatches(regexp.MustCompile(%q), %q)", a.Schema.Pattern, "must match pattern "+a.Schema.Pattern))
			}
		}
		if len(exprs) == 0 {
			return nil
		}
		spec := &validatorSpec{
			NeedsRegexp: needsRegexp,
			Iface:       "[]validator.String",
			Exprs:       exprs,
		}
		if needsStringValidator {
			spec.ImportAlias = "stringvalidator"
			spec.ImportPath = "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
		}
		return spec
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
	if !required || sc.WriteOnly || sc.ReadOnly {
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
			if a.Validator == "optional_rfc3339" {
				return fmt.Sprintf("optionalTrimmedNullableString(%s)", fieldRef), nil
			}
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

	if (pointerIfOptional && !a.Required) || a.Schema.WriteOnly || a.Schema.ReadOnly {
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
	switch a.Schema.Kind {
	case "object_list":
		if s, ok := val.([]any); ok && len(s) == 0 && a.Schema.Items != nil && a.Schema.Items.RefName != "" {
			lit = fmt.Sprintf("[]openapi.%s{}", oapiGoName(a.Schema.Items.RefName))
			if a.Schema.Nullable {
				return fmt.Sprintf("nullable.NewNullableWithValue(%s)", lit), nil
			}
			if !a.Required {
				return fmt.Sprintf("new(%s)", lit), nil
			}
			return lit, nil
		}
		return "", fmt.Errorf("delete.reset[%q]: expected empty list [] for object_list, got %T", a.Name, val)
	case "scalar_list":
		if s, ok := val.([]any); ok && len(s) == 0 && a.Schema.Items != nil {
			goT, err := scalarGoType(*a.Schema.Items)
			if err != nil {
				return "", err
			}
			lit = fmt.Sprintf("[]%s{}", goT)
			if a.Schema.Nullable {
				return fmt.Sprintf("nullable.NewNullableWithValue(%s)", lit), nil
			}
			if !a.Required {
				return fmt.Sprintf("new(%s)", lit), nil
			}
			return lit, nil
		}
		return "", fmt.Errorf("delete.reset[%q]: expected empty list [] for scalar_list, got %T", a.Name, val)
	}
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
	var queryParams []Parameter
	var available []string
	for _, p := range op.Parameters {
		if p.In != "path" && p.In != "query" {
			continue
		}
		paramMap[p.Name] = p
		available = append(available, p.Name)
		if p.In == "query" {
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
			if vs.ImportPath != "" {
				addUnique(&thirdParty, fmt.Sprintf("%s %q", vs.ImportAlias, vs.ImportPath))
			}
			if vs.NeedsRegexp {
				addUnique(&stdlib, `"regexp"`)
			}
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
					fmt.Fprintf(&b, "\t%s := %q\n\tif !config.%s.IsNull() && !config.%s.IsUnknown() {\n\t\t%s = config.%s.ValueString()\n\t}\n",
						vName, defStr, a.GoField, a.GoField, vName, a.GoField)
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
	for _, pp := range orderedPathParams(cfg.Read.Path, op) {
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

	omitted := map[string]bool{}
	for _, name := range cfg.OmitAttributes {
		omitted[name] = true
	}

	writeClaimed, readClaimed := claimedWireFields(cfg.Attributes)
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
	propSet := map[string]bool{}
	for k := range updateReqSchema.Properties {
		if omitted[k] || writeClaimed[k] {
			continue
		}
		propSet[k] = true
	}
	for k := range readRespSchema.Properties {
		if omitted[k] || readClaimed[k] {
			continue
		}
		if _, isParam := paramMap[k]; isParam {
			continue
		}
		propSet[k] = true
	}
	var propKeys []string
	for k := range propSet {
		propKeys = append(propKeys, k)
	}
	sort.Strings(propKeys)
	available = append(available, propKeys...)
	order := orderedKeys(cfg.Order, cfg.Attributes, available)

	stdlib := []string{`"context"`, `"net/http"`}
	thirdParty := []string{
		`"github.com/hashicorp/terraform-plugin-framework/diag"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/tfsdk"`,
		`"github.com/hashicorp/terraform-plugin-framework/types"`,
		`logclient "github.com/pydantic/terraform-provider-logfire/internal/client"`,
		`"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"`,
	}
	reg := newStructRegistry(cfg.TypeName, &stdlib, &thirdParty)

	var bodyAttrs []attrPlan
	var paramAttrs []attrPlan
	for _, name := range order {
		if omitted[name] {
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
		reqProp, inReq := updateReqSchema.Properties[writeField]
		readProp, inRead := readRespSchema.Properties[readField]
		if !inReq && !inRead {
			return nil, fmt.Errorf("attribute %q (write_field %q / read_field %q) not found in request or read schema", name, writeField, readField)
		}
		var (
			ap       attrPlan
			rSub     *ResolvedSchema
			urSub    *ResolvedSchema
			reqRes   ResolvedSchema
			readRes  ResolvedSchema
			upRes    ResolvedSchema
			hasUpRes bool
		)
		ap.Name = name
		ap.GoField = goField
		ap.ReadField = readField
		ap.WriteField = writeField
		ap.ClearOnNull = ac.ClearOnNull
		ap.Description = ac.Description
		ap.Validator = ac.Validator

		if inReq {
			reqRes, err = spec.resolvePropertySchema(updateReqName, writeField, reqProp)
			if err != nil {
				return nil, fmt.Errorf("resolve request property %q: %w", writeField, err)
			}
			ap.HasWrite = true
			ap.Schema = reqRes
		}
		if inRead {
			readRes, err = spec.resolvePropertySchema(readRespName, readField, readProp)
			if err != nil {
				return nil, fmt.Errorf("resolve read property %q: %w", readField, err)
			}
			ap.HasRead = true
			ap.ReadSchema = readRes
			ap.ReadRequired = isRequired(readRespSchema, readField)
			rSub = &readRes
			if !inReq {
				ap.Schema = readRes
			}
		}
		upField := writeField
		upProp, okUp := updateRespSchema.Properties[upField]
		if !okUp {
			upField = readField
			upProp, okUp = updateRespSchema.Properties[upField]
		}
		if okUp {
			upRes, err = spec.resolvePropertySchema(updateRespName, upField, upProp)
			if err != nil {
				return nil, fmt.Errorf("resolve update response property %q: %w", upField, err)
			}
			hasUpRes = true
			ap.HasUpdateResp = true
			ap.UpdateRespSchema = upRes
			ap.UpdateRespRequired = isRequired(updateRespSchema, upField)
			urSub = &upRes
		} else if inReq {
			return nil, fmt.Errorf("attribute %q (write_field %q / read_field %q) not found in update response schema %q", name, writeField, readField, updateRespName)
		}
		_ = hasUpRes

		applyAttrConfigOverrides(&ap.Schema, ac)
		if ap.Description == "" {
			ap.Description = ap.Schema.Description
		}
		if ap.HasWrite {
			reqd := isRequired(updateReqSchema, writeField) && !ap.Schema.Nullable && !ap.Schema.HasDefault
			ap.Required = reqd
			ap.Optional = !reqd
			ap.Computed = !reqd && ap.Schema.HasDefault
		} else {
			ap.Computed = true
			ap.UseState = ac.ImmutableComputed
		}
		ap.Sensitive = isSensitiveAttr(name, ac, ap.Schema)

		if err := populateStructuralPlan(reg, cfg.TypeName, &ap, ac, rSub, nil, nil, urSub); err != nil {
			return nil, err
		}
		bodyAttrs = append(bodyAttrs, ap)
	}

	paramByName := map[string]attrPlan{}
	for _, a := range paramAttrs {
		paramByName[a.Name] = a
	}

	allAttrs := append(append([]attrPlan{}, paramAttrs...), bodyAttrs...)

	hasRequiredBool := false
	for _, a := range bodyAttrs {
		if a.HasWrite && a.Required && a.Schema.Type == "boolean" && !a.Schema.Nullable {
			hasRequiredBool = true
			break
		}
	}
	if hasRequiredBool {
		addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/path"`)
	}
	if err := collectStructuralImports(reg, allAttrs); err != nil {
		return nil, err
	}

	var resetFields []string
	if cfg.Delete != nil && !cfg.Delete.ResetAllNull && len(cfg.Delete.Reset) > 0 {
		matchedReset := map[string]bool{}
		for _, a := range bodyAttrs {
			if !a.HasWrite {
				continue
			}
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

	var body bytes.Buffer
	fmt.Fprintf(&body, "// %s manages %s.\n", cfg.TypeName, cfg.DisplayName)
	fmt.Fprintf(&body, "type %s struct{ configured }\n\n", cfg.TypeName)

	fmt.Fprintf(&body, "type %s struct {\n", cfg.ModelName)
	body.WriteString("\tID types.String `tfsdk:\"id\"`\n")
	for _, a := range allAttrs {
		goT, err := attrGoType(a)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&body, "\t%s %s `tfsdk:%q`\n", a.GoField, goT, a.Name)
	}
	body.WriteString("}\n\n")
	emitGeneratedModels(&body, reg)

	fmt.Fprintf(&body, "func (r *%s) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().Metadata(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&body, "func (r *%s) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().Schema(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&body, "func (r *%s) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().Create(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&body, "func (r *%s) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().Read(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&body, "func (r *%s) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().Update(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&body, "func (r *%s) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().Delete(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&body, "func (r *%s) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().ImportState(ctx, req, resp)\n}\n\n")

	if cfg.HasModifyPlan {
		fmt.Fprintf(&body, "func (r *%s) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {\n", cfg.TypeName)
		body.WriteString("\tr.runtime().ModifyPlan(ctx, req, resp)\n}\n\n")
	}

	fmt.Fprintf(&body, "func (r *%s) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, action string) {\n", cfg.TypeName)
	body.WriteString("\tr.runtime().apply(ctx, plan, state, diags, action)\n}\n\n")

	idDesc := cfg.IDDescription
	if idDesc == "" {
		if cfg.SingletonID != "" {
			idDesc = fmt.Sprintf("Always `%s`.", cfg.SingletonID)
		} else {
			idDesc = "Resource identifier."
		}
	}

	var expandPrep bytes.Buffer
	var writeFields []string
	failRet := fmt.Sprintf("openapi.%s{}, false", oapiGoName(updateReqName))
	for _, a := range bodyAttrs {
		if !a.HasWrite {
			continue
		}
		clearNulls := shouldClearNulls(a)
		expr, err := emitExpandField(reg, &expandPrep, "\t\t\t\t", "plan", a, a.Schema, a.Required, clearNulls, failRet)
		if err != nil {
			return nil, err
		}
		writeFields = append(writeFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
	}

	if cfg.Delete != nil && cfg.Delete.ResetAllNull {
		for _, a := range bodyAttrs {
			if !a.HasWrite {
				continue
			}
			expr, err := writeFieldExpr("empty", a, true, true)
			if err != nil {
				return nil, err
			}
			resetFields = append(resetFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
		}
	}

	var readPathBuf bytes.Buffer
	readArgs, err := emitSingletonPathArgs(&readPathBuf, cfg.Read.Path, readOp, paramByName, "state")
	if err != nil {
		return nil, err
	}
	var updatePathBuf bytes.Buffer
	updateArgs, err := emitSingletonPathArgs(&updatePathBuf, cfg.Update.Path, updateOp, paramByName, "model")
	if err != nil {
		return nil, err
	}
	updateArgs = append(updateArgs, "body")

	var sensitiveExprs []string
	for _, a := range allAttrs {
		if a.Sensitive && a.Schema.Type == "string" {
			sensitiveExprs = append(sensitiveExprs, fmt.Sprintf("m.%s.ValueString()", a.GoField))
		}
	}

	fmt.Fprintf(&body, "func (r *%s) runtime() *singletonResource[%s, openapi.%s, openapi.%s, openapi.%s] {\n",
		cfg.TypeName, cfg.ModelName, oapiGoName(updateReqName), oapiGoName(updateRespName), oapiGoName(readRespName))
	fmt.Fprintf(&body, "\treturn &singletonResource[%s, openapi.%s, openapi.%s, openapi.%s]{\n",
		cfg.ModelName, oapiGoName(updateReqName), oapiGoName(updateRespName), oapiGoName(readRespName))
	body.WriteString("\t\tconfigured: r.configured,\n")
	fmt.Fprintf(&body, "\t\tspec: singletonSpec[%s, openapi.%s, openapi.%s, openapi.%s]{\n",
		cfg.ModelName, oapiGoName(updateReqName), oapiGoName(updateRespName), oapiGoName(readRespName))
	fmt.Fprintf(&body, "\t\t\tTypeSuffix: %q,\n", "_"+cfg.Name)
	fmt.Fprintf(&body, "\t\t\tDisplayName: %q,\n", cfg.DisplayName)
	if cfg.SingletonID != "" {
		fmt.Fprintf(&body, "\t\t\tSingletonID: %q,\n", cfg.SingletonID)
	}
	if cfg.ProjectScoped {
		body.WriteString("\t\t\tProjectScoped: true,\n")
	}
	fmt.Fprintf(&body, "\t\t\tGetID: func(m %s) types.String { return m.ID },\n", cfg.ModelName)
	fmt.Fprintf(&body, "\t\t\tSetID: func(m *%s, id string) { m.ID = types.StringValue(id) },\n", cfg.ModelName)
	if cfg.IDFromParam != "" {
		idParam := paramByName[cfg.IDFromParam]
		fmt.Fprintf(&body, "\t\t\tGetProjectID: func(m %s) string { return m.%s.ValueString() },\n", cfg.ModelName, idParam.GoField)
	}
	fmt.Fprintf(&body, "\t\t\tReadMethod: %s,\n", readHTTP)
	fmt.Fprintf(&body, "\t\t\tReadRoute: %q,\n", readRoute)
	fmt.Fprintf(&body, "\t\t\tReadStatus: %d,\n", readStatus)
	fmt.Fprintf(&body, "\t\t\tUpdateMethod: %s,\n", updateHTTP)
	fmt.Fprintf(&body, "\t\t\tUpdateRoute: %q,\n", updateRoute)
	fmt.Fprintf(&body, "\t\t\tUpdateStatus: %d,\n", updateStatus)
	if fb := cfg.Read.MissingRouteFallback; fb != nil {
		fbHTTP, err := httpMethodConst(fb.Method)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&body, "\t\t\tMissingRouteFallbackMethod: %s,\n", fbHTTP)
		fmt.Fprintf(&body, "\t\t\tMissingRouteFallbackRoute: %q,\n", "/api"+fb.Path)
	}
	if cfg.Import.ExampleResource != "" {
		fmt.Fprintf(&body, "\t\t\tImportExampleResource: %q,\n", cfg.Import.ExampleResource)
	}
	if cfg.Import.ExampleID != "" {
		fmt.Fprintf(&body, "\t\t\tImportExampleID: %q,\n", cfg.Import.ExampleID)
	}
	if len(sensitiveExprs) > 0 {
		fmt.Fprintf(&body, "\t\t\tRedact: func(m %s) []string { return []string{%s} },\n", cfg.ModelName, strings.Join(sensitiveExprs, ", "))
	}
	if cfg.HooksVar != "" {
		fmt.Fprintf(&body, "\t\t\tHooks: %s,\n", cfg.HooksVar)
	}

	body.WriteString("\t\t\tSchema: func() schema.Schema {\n")
	body.WriteString("\t\t\t\treturn schema.Schema{\n")
	fmt.Fprintf(&body, "\t\t\t\t\tMarkdownDescription: %q,\n", cfg.Description)
	body.WriteString("\t\t\t\t\tAttributes: map[string]schema.Attribute{\n")
	body.WriteString("\t\t\t\t\t\t\"id\": schema.StringAttribute{\n")
	body.WriteString("\t\t\t\t\t\t\tComputed: true,\n")
	fmt.Fprintf(&body, "\t\t\t\t\t\t\tMarkdownDescription: %q,\n", idDesc)
	body.WriteString("\t\t\t\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},\n")
	body.WriteString("\t\t\t\t\t\t},\n")
	for _, a := range allAttrs {
		if err := emitResourceSchemaAttr(&body, reg, "\t\t\t\t\t\t", a); err != nil {
			return nil, err
		}
	}
	body.WriteString("\t\t\t\t\t},\n\t\t\t\t}\n\t\t\t},\n")

	fmt.Fprintf(&body, "\t\t\tRead: func(ctx context.Context, c *logclient.APIClient, state %s) (*http.Response, error) {\n", cfg.ModelName)
	body.Write(readPathBuf.Bytes())
	fmt.Fprintf(&body, "\t\t\t\treturn c.OpenAPI().%s(%s)\n\t\t\t},\n", readMethodName, strings.Join(readArgs, ", "))

	expandCtx := "_ context.Context"
	if strings.Contains(expandPrep.String(), "ctx") {
		expandCtx = "ctx context.Context"
	}
	fmt.Fprintf(&body, "\t\t\tExpandUpdate: func(%s, plan %s, diags *diag.Diagnostics) (openapi.%s, bool) {\n", expandCtx, cfg.ModelName, oapiGoName(updateReqName))
	var writeBoolAttrs []attrPlan
	for _, a := range bodyAttrs {
		if a.HasWrite {
			writeBoolAttrs = append(writeBoolAttrs, a)
		}
	}
	emitRequiredBoolGuardsReturn(&body, "plan", "diags", oapiGoName(updateReqName), writeBoolAttrs)
	body.Write(expandPrep.Bytes())
	fmt.Fprintf(&body, "\t\t\t\treturn openapi.%s{\n\t\t\t\t\t%s,\n\t\t\t\t}, true\n\t\t\t},\n", oapiGoName(updateReqName), strings.Join(writeFields, ",\n\t\t\t\t\t"))

	fmt.Fprintf(&body, "\t\t\tUpdate: func(ctx context.Context, c *logclient.APIClient, model %s, body openapi.%s) (*http.Response, error) {\n", cfg.ModelName, oapiGoName(updateReqName))
	body.Write(updatePathBuf.Bytes())
	fmt.Fprintf(&body, "\t\t\t\treturn c.OpenAPI().%s(%s)\n\t\t\t},\n", updateMethodName, strings.Join(updateArgs, ", "))

	fmt.Fprintf(&body, "\t\t\tExpandReset: func(_ context.Context, _ %s, _ *diag.Diagnostics) (openapi.%s, bool) {\n", cfg.ModelName, oapiGoName(updateReqName))
	if cfg.Delete != nil && cfg.Delete.ResetAllNull {
		fmt.Fprintf(&body, "\t\t\t\tvar empty %s\n", cfg.ModelName)
	}
	fmt.Fprintf(&body, "\t\t\t\treturn openapi.%s{%s}, true\n\t\t\t},\n", oapiGoName(updateReqName), strings.Join(resetFields, ", "))

	var flattenReadBody bytes.Buffer
	for _, a := range bodyAttrs {
		if !a.HasRead {
			continue
		}
		expr, err := emitFlattenExpr(reg, "out."+oapiGoName(a.ReadField), a, a.ReadSchema, a.ReadRequired)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&flattenReadBody, "\t\t\t\tstate.%s = %s\n", a.GoField, expr)
	}
	frCtx := "_ context.Context"
	if strings.Contains(flattenReadBody.String(), "ctx") {
		frCtx = "ctx context.Context"
	}
	frDiags := "_ *diag.Diagnostics"
	if strings.Contains(flattenReadBody.String(), "diags") {
		frDiags = "diags *diag.Diagnostics"
	}
	fmt.Fprintf(&body, "\t\t\tFlattenRead: func(%s, out *openapi.%s, state *%s, %s) {\n", frCtx, oapiGoName(readRespName), cfg.ModelName, frDiags)
	body.Write(flattenReadBody.Bytes())
	body.WriteString("\t\t\t},\n")

	var flattenUpdateBody bytes.Buffer
	for _, a := range bodyAttrs {
		if !a.HasUpdateResp {
			continue
		}
		upField := a.WriteField
		if _, ok := updateRespSchema.Properties[upField]; !ok {
			upField = a.ReadField
		}
		expr, err := emitFlattenExpr(reg, "out."+oapiGoName(upField), a, a.UpdateRespSchema, a.UpdateRespRequired)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&flattenUpdateBody, "\t\t\t\tmodel.%s = %s\n", a.GoField, expr)
	}
	fuCtx := "_ context.Context"
	if strings.Contains(flattenUpdateBody.String(), "ctx") {
		fuCtx = "ctx context.Context"
	}
	fuDiags := "_ *diag.Diagnostics"
	if strings.Contains(flattenUpdateBody.String(), "diags") {
		fuDiags = "diags *diag.Diagnostics"
	}
	fmt.Fprintf(&body, "\t\t\tFlattenUpdate: func(%s, out *openapi.%s, model *%s, %s) {\n", fuCtx, oapiGoName(updateRespName), cfg.ModelName, fuDiags)
	body.Write(flattenUpdateBody.Bytes())
	body.WriteString("\t\t\t},\n")

	body.WriteString("\t\t},\n\t}\n}\n\n")
	emitGeneratedHelpers(&body, reg)

	var out bytes.Buffer
	writeHeader(&out)
	writeImports(&out, stdlib, thirdParty)
	out.Write(body.Bytes())

	return formatGoFile(out.Bytes())
}

func emitRequiredBoolGuardsReturn(b *bytes.Buffer, modelVar, diagsVar, reqType string, attrs []attrPlan) {
	for _, a := range attrs {
		if a.Required && a.Schema.Type == "boolean" && !a.Schema.Nullable {
			// Guard against callers (such as Upjet) that bypass schema validation, so
			// an unset value never silently coerces to false.
			fmt.Fprintf(b, "\t\t\t\tif %s.%s.IsNull() || %s.%s.IsUnknown() {\n", modelVar, a.GoField, modelVar, a.GoField)
			fmt.Fprintf(b, "\t\t\t\t\t%s.AddAttributeError(path.Root(%q), %q, %q)\n",
				diagsVar, a.Name, "Missing "+a.Name+" value", fmt.Sprintf("The %s attribute must be explicitly set to true or false.", a.Name))
			fmt.Fprintf(b, "\t\t\t\t\treturn openapi.%s{}, false\n\t\t\t\t}\n", reqType)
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

func emitPlanModifiers(b *bytes.Buffer, apiType string, requiresReplace, useState bool) {
	if !requiresReplace && !useState {
		return
	}
	var iface, pkg string
	switch apiType {
	case "string":
		iface, pkg = "planmodifier.String", "stringplanmodifier"
	case "boolean":
		iface, pkg = "planmodifier.Bool", "boolplanmodifier"
	case "integer":
		iface, pkg = "planmodifier.Int64", "int64planmodifier"
	case "number":
		iface, pkg = "planmodifier.Float64", "float64planmodifier"
	default:
		return
	}
	var mods []string
	if requiresReplace {
		mods = append(mods, pkg+".RequiresReplace()")
	}
	if useState {
		mods = append(mods, pkg+".UseStateForUnknown()")
	}
	fmt.Fprintf(b, "\t\t\t\tPlanModifiers: []%s{%s},\n", iface, strings.Join(mods, ", "))
}

func nullValueExpr(apiType string) (string, error) {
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

func emitSingletonPathArgs(b *bytes.Buffer, apiPath string, op *Operation, paramByName map[string]attrPlan, modelVar string) ([]string, error) {
	args := []string{"ctx"}
	for _, p := range orderedPathParams(apiPath, op) {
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
