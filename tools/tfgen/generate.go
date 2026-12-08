// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"fmt"
	"go/format"
	"net/http"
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
	Name        string
	GoField     string
	ReadField   string
	WriteField  string
	Schema      ResolvedSchema
	ReadSchema  ResolvedSchema
	HasRead     bool
	HasWrite    bool
	Required    bool
	Optional    bool
	Computed    bool
	Sensitive   bool
	Immutable   bool
	UseState    bool
	ParamIn     string // "path", "query", or ""
	Description string
	Validator   string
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
	Iface       string
	Exprs       []string
}

func buildValidators(a attrPlan) *validatorSpec {
	switch a.Schema.Type {
	case "string":
		var exprs []string
		switch a.Validator {
		case "lowercase_uuid":
			msg := "must be a lowercase UUID"
			if a.Name == "project_id" {
				msg = "must be a lowercase project UUID"
			}
			exprs = append(exprs, fmt.Sprintf("stringvalidator.RegexMatches(lowercaseUUIDPattern, %q)", msg))
		case "non_empty":
			exprs = append(exprs, "stringvalidator.LengthAtLeast(1)")
		default:
			if len(a.Schema.Enum) > 0 {
				quoted := make([]string, len(a.Schema.Enum))
				for i, v := range a.Schema.Enum {
					quoted[i] = strconv.Quote(v)
				}
				exprs = append(exprs, fmt.Sprintf("stringvalidator.OneOf(%s)", strings.Join(quoted, ", ")))
			}
			if a.Schema.MinLength != nil && a.Schema.MaxLength != nil {
				exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthBetween(%d, %d)", *a.Schema.MinLength, *a.Schema.MaxLength))
			} else if a.Schema.MinLength != nil {
				exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthAtLeast(%d)", *a.Schema.MinLength))
			} else if a.Schema.MaxLength != nil {
				exprs = append(exprs, fmt.Sprintf("stringvalidator.LengthAtMost(%d)", *a.Schema.MaxLength))
			}
		}
		if len(exprs) == 0 {
			return nil
		}
		return &validatorSpec{
			ImportAlias: "stringvalidator",
			ImportPath:  "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator",
			Iface:       "[]validator.String",
			Exprs:       exprs,
		}
	case "integer":
		var exprs []string
		if a.Schema.Minimum != nil && a.Schema.Maximum != nil {
			exprs = append(exprs, fmt.Sprintf("int64validator.Between(%d, %d)", *a.Schema.Minimum, *a.Schema.Maximum))
		} else if a.Schema.Minimum != nil {
			exprs = append(exprs, fmt.Sprintf("int64validator.AtLeast(%d)", *a.Schema.Minimum))
		} else if a.Schema.Maximum != nil {
			exprs = append(exprs, fmt.Sprintf("int64validator.AtMost(%d)", *a.Schema.Maximum))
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
	default:
		return nil
	}
}

func readAssignExpr(a attrPlan) (string, error) {
	sc := a.Schema
	if a.HasRead {
		sc = a.ReadSchema
	}
	fieldRef := "out." + oapiGoName(a.ReadField)
	if sc.Nullable {
		if sc.RefName != "" && len(sc.Enum) > 0 {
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
			return "", fmt.Errorf("unsupported nullable read type %q for %q", sc.Type, a.Name)
		}
	}
	if sc.RefName != "" && len(sc.Enum) > 0 {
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
		return "", fmt.Errorf("unsupported read type %q for %q", sc.Type, a.Name)
	}
}

func writeFieldExpr(modelVar string, a attrPlan, clearNulls bool, pointerIfOptional bool) (string, error) {
	fieldRef := modelVar + "." + a.GoField
	if a.Schema.Nullable {
		if clearNulls {
			switch a.Schema.Type {
			case "string":
				return fmt.Sprintf("clearedNullableString(%s)", fieldRef), nil
			case "integer":
				return fmt.Sprintf("clearedNullableInt64(%s)", fieldRef), nil
			case "boolean":
				return fmt.Sprintf("clearedNullableBool(%s)", fieldRef), nil
			default:
				return "", fmt.Errorf("unsupported cleared nullable type %q for %q", a.Schema.Type, a.Name)
			}
		}
		if a.Schema.RefName != "" && len(a.Schema.Enum) > 0 {
			return fmt.Sprintf("optionalNullableEnum[openapi.%s](%s)", oapiGoName(a.Schema.RefName), fieldRef), nil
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

	var base string
	if a.Schema.RefName != "" && len(a.Schema.Enum) > 0 {
		base = fmt.Sprintf("openapi.%s(%s.ValueString())", oapiGoName(a.Schema.RefName), fieldRef)
	} else {
		switch a.Schema.Type {
		case "string":
			base = fieldRef + ".ValueString()"
		case "integer":
			base = fieldRef + ".ValueInt64()"
		case "number":
			base = fieldRef + ".ValueFloat64()"
		case "boolean":
			base = fieldRef + ".ValueBool()"
		default:
			return "", fmt.Errorf("unsupported write type %q for %q", a.Schema.Type, a.Name)
		}
	}
	if pointerIfOptional && !a.Required {
		return fmt.Sprintf("new(%s)", base), nil
	}
	return base, nil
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

	paramMap := map[string]Parameter{}
	var pathParams []Parameter
	var queryParams []Parameter
	var available []string
	for _, p := range op.Parameters {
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
			resolved, err = spec.resolveSchema(p.Schema)
			if err != nil {
				return nil, fmt.Errorf("resolve parameter %q: %w", name, err)
			}
		} else {
			resolved, err = spec.resolveSchema(respProp)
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
			Sensitive:   ac.Sensitive,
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
			rs, err := spec.resolveSchema(respProp)
			if err != nil {
				return nil, fmt.Errorf("resolve response property %q: %w", readField, err)
			}
			ap.ReadSchema = rs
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

	attrByName := map[string]attrPlan{}
	for _, a := range attrs {
		attrByName[a.Name] = a
	}

	defaultVars := map[string]string{}
	if len(queryParams) > 0 {
		for _, qp := range queryParams {
			a := attrByName[qp.Name]
			if !a.Required && a.Schema.HasDefault && a.Schema.Type == "string" {
				vName := oapiVarName(qp.Name)
				defStr := fmt.Sprint(a.Schema.Default)
				fmt.Fprintf(&b, "\t%s := cmp.Or(config.%s.ValueString(), %q)\n", vName, a.GoField, defStr)
				defaultVars[qp.Name] = vName
				if a.Schema.RefName != "" {
					fmt.Fprintf(&b, "\t%sEnum := openapi.%s(%s)\n", vName, oapiGoName(a.Schema.RefName), vName)
				}
			}
		}
		fmt.Fprintf(&b, "\tparams := &openapi.%sParams{\n", methodName)
		for _, qp := range queryParams {
			a := attrByName[qp.Name]
			oapiField := oapiGoName(qp.Name)
			if vName, ok := defaultVars[qp.Name]; ok {
				if a.Schema.RefName != "" {
					fmt.Fprintf(&b, "\t\t%s: &%sEnum,\n", oapiField, vName)
				} else {
					fmt.Fprintf(&b, "\t\t%s: &%s,\n", oapiField, vName)
				}
			} else if a.Required {
				fmt.Fprintf(&b, "\t\t%s: config.%s.ValueString(),\n", oapiField, a.GoField)
			} else {
				fmt.Fprintf(&b, "\t\t%s: config.%s.ValueStringPointer(),\n", oapiField, a.GoField)
			}
		}
		b.WriteString("\t}\n")
	}

	callArgs := []string{"ctx"}
	for _, pp := range pathParams {
		a := attrByName[pp.Name]
		callArgs = append(callArgs, fmt.Sprintf("config.%s.ValueString()", a.GoField))
	}
	if len(queryParams) > 0 {
		callArgs = append(callArgs, "params")
	}
	fmt.Fprintf(&b, "\trawResp, err := d.client.OpenAPI().%s(%s)\n", methodName, strings.Join(callArgs, ", "))
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, \"\", rawResp, err, %d)\n", oapiGoName(respName), httpMethod, statusCode)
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
			fmt.Fprintf(&b, "\t\t%s: types.StringValue(%s),\n", a.GoField, vName)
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

	paramMap := map[string]Parameter{}
	var available []string
	for _, p := range updateOp.Parameters {
		if p.In == "path" {
			paramMap[p.Name] = p
			available = append(available, p.Name)
		}
	}
	var reqKeys []string
	for k := range updateReqSchema.Properties {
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
		reqResolved, err := spec.resolveSchema(reqProp)
		if err != nil {
			return nil, fmt.Errorf("resolve request property %q: %w", writeField, err)
		}
		readProp, ok := readRespSchema.Properties[readField]
		if !ok {
			return nil, fmt.Errorf("attribute %q (read_field %q) not found in read response schema %q", name, readField, readRespName)
		}
		readResolved, err := spec.resolveSchema(readProp)
		if err != nil {
			return nil, fmt.Errorf("resolve read property %q: %w", readField, err)
		}
		if _, ok := updateRespSchema.Properties[writeField]; !ok {
			return nil, fmt.Errorf("attribute %q not found in update response schema %q", writeField, updateRespName)
		}

		reqd := isRequired(updateReqSchema, writeField) && !reqResolved.Nullable
		desc := ac.Description
		if desc == "" {
			desc = reqResolved.Description
		}
		bodyAttrs = append(bodyAttrs, attrPlan{
			Name:        name,
			GoField:     goField,
			ReadField:   readField,
			WriteField:  writeField,
			Schema:      reqResolved,
			ReadSchema:  readResolved,
			HasRead:     true,
			HasWrite:    true,
			Required:    reqd,
			Optional:    !reqd,
			Sensitive:   ac.Sensitive,
			Description: desc,
			Validator:   ac.Validator,
		})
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
		}
	}
	if hasValidators {
		addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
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
		if a.Sensitive {
			b.WriteString("\t\t\t\tSensitive: true,\n")
		}
		fmt.Fprintf(&b, "\t\t\t\tMarkdownDescription: %q,\n", a.Description)
		if vs := buildValidators(a); vs != nil {
			fmt.Fprintf(&b, "\t\t\t\tValidators: %s{%s},\n", vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		if a.Immutable && a.Schema.Type == "string" {
			b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},\n")
		}
		b.WriteString("\t\t\t},\n")
	}
	b.WriteString("\t\t},\n\t}\n}\n\n")

	// Create
	fmt.Fprintf(&b, "func (r *%s) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, \"Create\")\n}\n\n")

	// Read
	fmt.Fprintf(&b, "func (r *%s) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
	b.WriteString("\tif state.ID.ValueString() == \"\" {\n\t\tresp.State.RemoveResource(ctx)\n\t\treturn\n\t}\n")

	readArgs := []string{"ctx"}
	for _, a := range paramAttrs {
		fmt.Fprintf(&b, "\t%s := state.%s.ValueString()\n", oapiVarName(a.Name), a.GoField)
		readArgs = append(readArgs, oapiVarName(a.Name))
	}
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", readMethodName, strings.Join(readArgs, ", "))
	decodeRoute := readRoute
	if cfg.ProjectScoped || cfg.Read.MissingRouteFallback != nil {
		decodeRoute = ""
	}
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, %q, rawResp, err, %d)\n",
		oapiGoName(readRespName), readHTTP, decodeRoute, readStatus)

	if cfg.ProjectScoped {
		b.WriteString("\terr = r.classify(ctx, projectId, http.MethodGet, err)\n")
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
	delArgs := []string{"ctx"}
	for _, a := range paramAttrs {
		fmt.Fprintf(&b, "\t%s := state.%s.ValueString()\n", oapiVarName(a.Name), a.GoField)
		delArgs = append(delArgs, oapiVarName(a.Name))
	}

	var resetFields []string
	if cfg.Delete != nil && cfg.Delete.ResetAllNull {
		fmt.Fprintf(&b, "\tvar empty %s\n", cfg.ModelName)
		for _, a := range bodyAttrs {
			expr, err := writeFieldExpr("empty", a, true, false)
			if err != nil {
				return nil, err
			}
			resetFields = append(resetFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
		}
	} else if cfg.Delete != nil && len(cfg.Delete.Reset) > 0 {
		for _, a := range bodyAttrs {
			if val, ok := cfg.Delete.Reset[a.Name]; ok {
				resetFields = append(resetFields, fmt.Sprintf("%s: %#v", oapiGoName(a.WriteField), val))
			}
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
		fmt.Fprintf(&b, "\terr = r.classify(ctx, projectId, %s, err)\n", updateHTTP)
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
		var idParam attrPlan
		for _, a := range paramAttrs {
			if a.Name == cfg.IDFromParam {
				idParam = a
			}
		}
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
	for _, a := range bodyAttrs {
		if a.Required && a.Schema.Type == "boolean" && !a.Schema.Nullable {
			// Guard against callers (such as Upjet) that bypass schema validation, so
			// an unset value never silently coerces to false.
			fmt.Fprintf(&b, "\tif model.%s.IsNull() || model.%s.IsUnknown() {\n", a.GoField, a.GoField)
			fmt.Fprintf(&b, "\t\tdiags.AddAttributeError(path.Root(%q), %q, %q)\n",
				a.Name, "Missing "+a.Name+" value", fmt.Sprintf("The %s attribute must be explicitly set to true or false.", a.Name))
			b.WriteString("\t\treturn\n\t}\n")
		}
	}

	applyArgs := []string{"ctx"}
	for _, a := range paramAttrs {
		fmt.Fprintf(&b, "\t%s := model.%s.ValueString()\n", oapiVarName(a.Name), a.GoField)
		applyArgs = append(applyArgs, oapiVarName(a.Name))
	}
	var writeFields []string
	for _, a := range bodyAttrs {
		expr, err := writeFieldExpr("model", a, true, false)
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
		fmt.Fprintf(&b, "\terr = r.classify(ctx, projectId, %s, err)\n", updateHTTP)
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
		updateAttr.ReadField = a.WriteField
		upProp := updateRespSchema.Properties[a.WriteField]
		upResolved, err := spec.resolveSchema(upProp)
		if err != nil {
			return nil, fmt.Errorf("resolve update response property %q: %w", a.WriteField, err)
		}
		updateAttr.ReadSchema = upResolved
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
	if cfg.Update != nil {
		updateOp, err = spec.lookupOperation(cfg.Update.Method, cfg.Update.Path)
		if err != nil {
			return nil, err
		}
		updateReqName, updateReqSchema, err = spec.requestBodySchema(updateOp)
		if err != nil {
			return nil, err
		}
		updateStatus, updateRespName, _, err = spec.successResponseSchema(updateOp)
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
		if k != idField {
			bodyKeys = append(bodyKeys, k)
		}
	}
	sort.Strings(bodyKeys)
	available = append(available, bodyKeys...)
	var readOnlyKeys []string
	for k := range readRespSchema.Properties {
		if k == idField || paramMap[k].Name != "" {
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
		if name == idField {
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
		if !inCreate && !inRead {
			return nil, fmt.Errorf("attribute %q not found in create schema %q or read schema %q", name, createReqName, readRespName)
		}

		if inCreate && !ac.ComputedOnly {
			cs, err := spec.resolveSchema(createProp)
			if err != nil {
				return nil, fmt.Errorf("resolve create property %q: %w", writeField, err)
			}
			var rs ResolvedSchema
			if inRead {
				rs, err = spec.resolveSchema(readProp)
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
				Name:        name,
				GoField:     goField,
				ReadField:   readField,
				WriteField:  writeField,
				Schema:      cs,
				ReadSchema:  rs,
				HasRead:     inRead,
				HasWrite:    true,
				Required:    reqd,
				Optional:    !reqd,
				Sensitive:   ac.Sensitive,
				Immutable:   immutable,
				Description: desc,
				Validator:   ac.Validator,
			})
			continue
		}

		rs, err := spec.resolveSchema(readProp)
		if err != nil {
			return nil, fmt.Errorf("resolve computed property %q: %w", readField, err)
		}
		desc := ac.Description
		if desc == "" {
			desc = rs.Description
		}
		computedAttrs = append(computedAttrs, attrPlan{
			Name:        name,
			GoField:     goField,
			ReadField:   readField,
			Schema:      rs,
			ReadSchema:  rs,
			HasRead:     true,
			Computed:    true,
			UseState:    ac.ImmutableComputed || name == "created_at",
			Sensitive:   ac.Sensitive,
			Description: desc,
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
		}
		if a.Immutable && a.Schema.Type == "boolean" {
			addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"`)
		}
		if a.Immutable && a.Schema.Type == "integer" {
			addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"`)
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
		if vs := buildValidators(a); vs != nil {
			fmt.Fprintf(&b, "\t\t\t\tValidators: %s{%s},\n", vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		if a.Immutable {
			switch a.Schema.Type {
			case "string":
				b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},\n")
			case "boolean":
				b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},\n")
			case "integer":
				b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},\n")
			}
		} else if a.UseState && a.Schema.Type == "string" {
			b.WriteString("\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},\n")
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

	// Create
	createHTTP, err := httpMethodConst(cfg.Create.Method)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "func (r *%s) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar plan %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
	createArgs := []string{"ctx"}
	for _, a := range paramAttrs {
		createArgs = append(createArgs, fmt.Sprintf("plan.%s.ValueString()", a.GoField))
	}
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
	if createRespName == readRespName {
		b.WriteString("\tplan.refresh(out)\n")
	} else {
		fmt.Fprintf(&b, "\tplan.ID = types.StringValue(out.%s)\n", oapiGoName(idField))
		for _, a := range allAttrs {
			if _, ok := createRespSchema.Properties[a.ReadField]; ok && a.HasRead {
				expr, err := readAssignExpr(a)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&b, "\tplan.%s = %s\n", a.GoField, expr)
			}
		}
	}
	b.WriteString("\tresp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)\n}\n\n")

	// Read
	readHTTP, err := httpMethodConst(cfg.Read.Method)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "func (r *%s) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {\n", cfg.TypeName)
	fmt.Fprintf(&b, "\tvar state %s\n", cfg.ModelName)
	b.WriteString("\tresp.Diagnostics.Append(req.State.Get(ctx, &state)...)\n")
	b.WriteString("\tif resp.Diagnostics.HasError() {\n\t\treturn\n\t}\n")
	b.WriteString("\tif state.ID.ValueString() == \"\" {\n\t\tresp.State.RemoveResource(ctx)\n\t\treturn\n\t}\n")
	readArgs := buildItemCallArgs(readOp, paramAttrs, "state")
	fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", oapiGoName(readOp.OperationID), strings.Join(readArgs, ", "))
	fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, \"\", rawResp, err, %d)\n",
		oapiGoName(readRespName), readHTTP, readStatus)
	if cfg.ProjectScoped {
		b.WriteString("\tif logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, state.ProjectID.ValueString(), err) {\n")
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
		updateArgs := buildItemCallArgs(updateOp, paramAttrs, "state")
		var updateFields []string
		for _, a := range writeAttrs {
			if _, ok := updateReqSchema.Properties[a.WriteField]; !ok {
				continue
			}
			upProp := updateReqSchema.Properties[a.WriteField]
			upResolved, err := spec.resolveSchema(upProp)
			if err != nil {
				return nil, fmt.Errorf("resolve update property %q: %w", a.WriteField, err)
			}
			upAttr := a
			upAttr.Schema = upResolved
			upAttr.Required = isRequired(updateReqSchema, a.WriteField) && !upResolved.Nullable
			// 3-way PATCH nullability rule: send explicit JSON null only when
			// the property is also nullable on the Read schema; otherwise omit
			// it when HCL is null so NOT NULL columns never receive null.
			clearNulls := a.HasRead && a.ReadSchema.Nullable
			expr, err := writeFieldExpr("plan", upAttr, clearNulls, true)
			if err != nil {
				return nil, err
			}
			updateFields = append(updateFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
		}
		updateArgs = append(updateArgs, fmt.Sprintf("openapi.%s{\n\t\t%s,\n\t}", oapiGoName(updateReqName), strings.Join(updateFields, ",\n\t\t")))
		fmt.Fprintf(&b, "\trawResp, err := r.client.OpenAPI().%s(%s)\n", oapiGoName(updateOp.OperationID), strings.Join(updateArgs, ", "))
		fmt.Fprintf(&b, "\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](\n\t\tctx, %s, \"\", rawResp, err, %d)\n",
			oapiGoName(updateRespName), updateHTTP, updateStatus)
		b.WriteString("\tif err != nil {\n")
		fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Update "+cfg.DisplayName+" failed")
		b.WriteString("\t\treturn\n\t}\n")
		b.WriteString("\tplan.refresh(out)\n")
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
	fmt.Fprintf(&b, "\terr = logclient.CheckOpenAPIResponse(ctx, %s, \"\", rawResp, err, http.StatusNoContent, http.StatusOK)\n", delHTTP)
	if cfg.ProjectScoped {
		b.WriteString("\tif err != nil && !logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, state.ProjectID.ValueString(), err) {\n")
	} else {
		b.WriteString("\tif err != nil && !logclient.IsNotFoundError(err) {\n")
	}
	fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(%q, err.Error())\n", "Delete "+cfg.DisplayName+" failed")
	b.WriteString("\t}\n}\n\n")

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
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"project_id\"), parts[0])...)\n")
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"id\"), parts[1])...)\n")
	} else {
		b.WriteString("\tid := strings.TrimSpace(req.ID)\n")
		b.WriteString("\tif id == \"\" {\n")
		fmt.Fprintf(&b, "\t\tresp.Diagnostics.AddError(\"Missing import ID\", %q)\n",
			fmt.Sprintf(`Expected the resource ID. Example: terraform import logfire_%s.%s "resource-id"`, cfg.Name, exampleRes))
		b.WriteString("\t\treturn\n\t}\n")
		b.WriteString("\tresp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(\"id\"), id)...)\n")
	}
	b.WriteString("}\n")

	return formatGoFile(b.Bytes())
}

func buildItemCallArgs(op *Operation, paramAttrs []attrPlan, modelVar string) []string {
	args := []string{"ctx"}
	paramField := map[string]string{}
	for _, a := range paramAttrs {
		paramField[a.Name] = a.GoField
	}
	for _, p := range op.Parameters {
		if p.In != "path" {
			continue
		}
		if goField, ok := paramField[p.Name]; ok {
			args = append(args, fmt.Sprintf("%s.%s.ValueString()", modelVar, goField))
		} else {
			args = append(args, fmt.Sprintf("%s.ID.ValueString()", modelVar))
		}
	}
	return args
}
