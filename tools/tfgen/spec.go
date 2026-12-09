// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"
)

// OpenAPISpec is the subset of an OpenAPI 3.1 document needed by tfgen.
type OpenAPISpec struct {
	Paths      map[string]map[string]Operation `json:"paths"`
	Components struct {
		Schemas map[string]Schema `json:"schemas"`
	} `json:"components"`
}

// Operation represents one HTTP operation in an OpenAPI path item.
type Operation struct {
	OperationID string              `json:"operationId"`
	Summary     string              `json:"summary"`
	Description string              `json:"description"`
	Parameters  []Parameter         `json:"parameters"`
	RequestBody *RequestBody        `json:"requestBody"`
	Responses   map[string]Response `json:"responses"`
}

// Parameter represents a path or query parameter.
type Parameter struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
	Schema      Schema `json:"schema"`
}

// RequestBody represents an operation request body.
type RequestBody struct {
	Required bool                 `json:"required"`
	Content  map[string]MediaType `json:"content"`
}

// Response represents an operation response.
type Response struct {
	Description string               `json:"description"`
	Content     map[string]MediaType `json:"content"`
}

// MediaType wraps a schema under a content type such as application/json.
type MediaType struct {
	Schema Schema `json:"schema"`
}

// Discriminator represents an OpenAPI 3.1 discriminator object.
type Discriminator struct {
	PropertyName string            `json:"propertyName"`
	Mapping      map[string]string `json:"mapping"`
}

// Schema represents a JSON Schema / OpenAPI 3.1 schema object.
type Schema struct {
	Ref                  string            `json:"$ref"`
	Type                 any               `json:"type"`
	Format               string            `json:"format"`
	Title                string            `json:"title"`
	Description          string            `json:"description"`
	Default              any               `json:"default"`
	WriteOnly            bool              `json:"writeOnly"`
	ReadOnly             bool              `json:"readOnly"`
	Const                any               `json:"const"`
	Enum                 []any             `json:"enum"`
	MinLength            *int              `json:"minLength"`
	MaxLength            *int              `json:"maxLength"`
	Minimum              *float64          `json:"minimum"`
	Maximum              *float64          `json:"maximum"`
	ExclusiveMinimum     *float64          `json:"exclusiveMinimum"`
	ExclusiveMaximum     *float64          `json:"exclusiveMaximum"`
	Pattern              string            `json:"pattern"`
	MinItems             *int              `json:"minItems"`
	MaxItems             *int              `json:"maxItems"`
	UniqueItems          bool              `json:"uniqueItems"`
	Properties           map[string]Schema `json:"properties"`
	Required             []string          `json:"required"`
	AdditionalProperties any               `json:"additionalProperties"`
	AnyOf                []Schema          `json:"anyOf"`
	OneOf                []Schema          `json:"oneOf"`
	Discriminator        *Discriminator    `json:"discriminator"`
	Items                *Schema           `json:"items"`
}

// UnionVariant represents one branch of an OpenAPI discriminated union.
type UnionVariant struct {
	Key        string
	RefName    string
	ConstField string
	Schema     ResolvedSchema
}

// ResolvedSchema is an OpenAPI 3.1 schema unwrapped from $ref and anyOf-with-null.
type ResolvedSchema struct {
	// Kind is one of: "scalar", "scalar_list", "scalar_map", "object",
	// "object_list", "discriminated_union", "json".
	Kind              string
	Type              string
	Format            string
	Nullable          bool
	WriteOnly         bool
	ReadOnly          bool
	RefName           string
	InlineEnumGoType  string
	Enum              []string
	Default           any
	HasDefault        bool
	MinLength         *int
	MaxLength         *int
	Minimum           *float64
	Maximum           *float64
	ExclusiveMinimum  *float64
	ExclusiveMaximum  *float64
	Pattern           string
	MinItems          *int
	MaxItems          *int
	UniqueItems       bool
	Description       string
	Items             *ResolvedSchema
	MapValue          *ResolvedSchema
	ObjectProps       map[string]ResolvedSchema
	ObjectRequired    []string
	ObjectPropOrder   []string
	DiscriminatorProp string
	UnionVariants     []UnionVariant
}

func loadOpenAPISpec(path string) (*OpenAPISpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read OpenAPI spec %s: %w", path, err)
	}
	var spec OpenAPISpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return nil, fmt.Errorf("parse OpenAPI spec %s: %w", path, err)
	}
	return &spec, nil
}

func (s *OpenAPISpec) lookupOperation(method, apiPath string) (*Operation, error) {
	pathItem, ok := s.Paths[apiPath]
	if !ok {
		return nil, fmt.Errorf("OpenAPI path %q not found", apiPath)
	}
	op, ok := pathItem[strings.ToLower(method)]
	if !ok {
		return nil, fmt.Errorf("OpenAPI operation %s %s not found", strings.ToUpper(method), apiPath)
	}
	return &op, nil
}

func (s *OpenAPISpec) lookupSchema(ref string) (string, *Schema, error) {
	const prefix = "#/components/schemas/"
	if !strings.HasPrefix(ref, prefix) {
		return "", nil, fmt.Errorf("unsupported schema $ref %q", ref)
	}
	name := strings.TrimPrefix(ref, prefix)
	schema, ok := s.Components.Schemas[name]
	if !ok {
		return "", nil, fmt.Errorf("OpenAPI component schema %q not found", name)
	}
	return name, &schema, nil
}

func (s *OpenAPISpec) requestBodySchema(op *Operation) (string, *Schema, error) {
	if op.RequestBody == nil {
		return "", nil, fmt.Errorf("operation %q has no requestBody", op.OperationID)
	}
	mt, ok := op.RequestBody.Content["application/json"]
	if !ok {
		return "", nil, fmt.Errorf("operation %q has no application/json requestBody", op.OperationID)
	}
	if mt.Schema.Ref != "" {
		return s.lookupSchema(mt.Schema.Ref)
	}
	cp := mt.Schema
	return "", &cp, nil
}

func (s *OpenAPISpec) successResponseSchema(op *Operation) (int, string, *Schema, error) {
	for _, code := range []struct {
		key string
		num int
	}{
		{"200", 200},
		{"201", 201},
	} {
		resp, ok := op.Responses[code.key]
		if !ok {
			continue
		}
		mt, ok := resp.Content["application/json"]
		if !ok {
			continue
		}
		if mt.Schema.Ref != "" {
			name, sc, err := s.lookupSchema(mt.Schema.Ref)
			return code.num, name, sc, err
		}
		cp := mt.Schema
		return code.num, "", &cp, nil
	}
	return 0, "", nil, fmt.Errorf("operation %q has no 200/201 application/json response", op.OperationID)
}

func (s *OpenAPISpec) resolveSchema(sc Schema) (ResolvedSchema, error) {
	return s.resolveSchemaVisited(sc, map[string]bool{})
}

func (s *OpenAPISpec) resolvePropertySchema(parentSchemaName, propName string, sc Schema) (ResolvedSchema, error) {
	rs, err := s.resolveSchema(sc)
	if err != nil {
		return ResolvedSchema{}, err
	}
	if rs.RefName == "" && len(rs.Enum) > 0 && parentSchemaName != "" {
		rs.InlineEnumGoType = oapiGoName(parentSchemaName) + oapiGoName(propName)
	}
	return rs, nil
}

func (rs ResolvedSchema) enumGoType() string {
	if len(rs.Enum) == 0 {
		return ""
	}
	if rs.RefName != "" {
		return oapiGoName(rs.RefName)
	}
	return rs.InlineEnumGoType
}

func mergeOuterConstraints(inner *ResolvedSchema, outer ResolvedSchema) {
	inner.Nullable = inner.Nullable || outer.Nullable
	inner.WriteOnly = inner.WriteOnly || outer.WriteOnly
	inner.ReadOnly = inner.ReadOnly || outer.ReadOnly
	if outer.HasDefault {
		inner.Default = outer.Default
		inner.HasDefault = true
	}
	if outer.Description != "" {
		inner.Description = outer.Description
	}
	if outer.Format != "" {
		inner.Format = outer.Format
	}
	if outer.MinLength != nil {
		inner.MinLength = outer.MinLength
	}
	if outer.MaxLength != nil {
		inner.MaxLength = outer.MaxLength
	}
	if outer.Minimum != nil {
		inner.Minimum = outer.Minimum
	}
	if outer.Maximum != nil {
		inner.Maximum = outer.Maximum
	}
	if outer.ExclusiveMinimum != nil {
		inner.ExclusiveMinimum = outer.ExclusiveMinimum
	}
	if outer.ExclusiveMaximum != nil {
		inner.ExclusiveMaximum = outer.ExclusiveMaximum
	}
	if outer.Pattern != "" {
		inner.Pattern = outer.Pattern
	}
	if outer.MinItems != nil {
		inner.MinItems = outer.MinItems
	}
	if outer.MaxItems != nil {
		inner.MaxItems = outer.MaxItems
	}
	if outer.UniqueItems {
		inner.UniqueItems = true
	}
}

func (s *OpenAPISpec) resolveSchemaVisited(sc Schema, visited map[string]bool) (ResolvedSchema, error) {
	out := ResolvedSchema{
		Description:      sc.Description,
		Default:          sc.Default,
		HasDefault:       sc.Default != nil,
		WriteOnly:        sc.WriteOnly,
		ReadOnly:         sc.ReadOnly,
		MinLength:        sc.MinLength,
		MaxLength:        sc.MaxLength,
		Minimum:          sc.Minimum,
		Maximum:          sc.Maximum,
		ExclusiveMinimum: sc.ExclusiveMinimum,
		ExclusiveMaximum: sc.ExclusiveMaximum,
		Pattern:          sc.Pattern,
		MinItems:         sc.MinItems,
		MaxItems:         sc.MaxItems,
		UniqueItems:      sc.UniqueItems,
		Format:           sc.Format,
	}

	// Discriminated union via oneOf (or anyOf) + discriminator.
	unionBranches := sc.OneOf
	if len(unionBranches) == 0 && sc.Discriminator != nil {
		unionBranches = sc.AnyOf
	}
	if sc.Discriminator != nil && len(unionBranches) > 0 {
		var nonNull []Schema
		for _, branch := range unionBranches {
			if schemaTypeString(branch.Type) == "null" {
				out.Nullable = true
			} else {
				nonNull = append(nonNull, branch)
			}
		}
		out.Kind = "discriminated_union"
		out.Type = "object"
		out.DiscriminatorProp = sc.Discriminator.PropertyName
		if len(sc.Discriminator.Mapping) > 0 {
			keys := make([]string, 0, len(sc.Discriminator.Mapping))
			for k := range sc.Discriminator.Mapping {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				ref := sc.Discriminator.Mapping[k]
				refName, target, err := s.lookupSchema(ref)
				if err != nil {
					return ResolvedSchema{}, err
				}
				resolved, err := s.resolveSchemaVisited(*target, visited)
				if err != nil {
					return ResolvedSchema{}, err
				}
				resolved.RefName = refName
				out.UnionVariants = append(out.UnionVariants, UnionVariant{
					Key:        k,
					RefName:    refName,
					ConstField: sc.Discriminator.PropertyName,
					Schema:     resolved,
				})
			}
		} else {
			for _, branch := range nonNull {
				if branch.Ref == "" {
					continue
				}
				refName, target, err := s.lookupSchema(branch.Ref)
				if err != nil {
					return ResolvedSchema{}, err
				}
				resolved, err := s.resolveSchemaVisited(*target, visited)
				if err != nil {
					return ResolvedSchema{}, err
				}
				resolved.RefName = refName
				key := refName
				if prop, ok := target.Properties[sc.Discriminator.PropertyName]; ok {
					if str, ok := prop.Const.(string); ok {
						key = str
					} else if len(prop.Enum) == 1 {
						if str, ok := prop.Enum[0].(string); ok {
							key = str
						}
					}
				}
				out.UnionVariants = append(out.UnionVariants, UnionVariant{
					Key:        key,
					RefName:    refName,
					ConstField: sc.Discriminator.PropertyName,
					Schema:     resolved,
				})
			}
		}
		return out, nil
	}

	// OpenAPI 3.1 nullable pattern: anyOf: [<inner>, {"type": "null"}]
	if len(sc.AnyOf) > 0 {
		var nonNull []Schema
		for _, branch := range sc.AnyOf {
			if schemaTypeString(branch.Type) == "null" {
				out.Nullable = true
			} else {
				nonNull = append(nonNull, branch)
			}
		}
		if len(nonNull) == 1 {
			inner, err := s.resolveSchemaVisited(nonNull[0], visited)
			if err != nil {
				return ResolvedSchema{}, err
			}
			mergeOuterConstraints(&inner, out)
			return inner, nil
		}
	}

	if sc.Ref != "" {
		if visited[sc.Ref] {
			return ResolvedSchema{}, fmt.Errorf("cyclic schema $ref %q", sc.Ref)
		}
		visited[sc.Ref] = true
		defer delete(visited, sc.Ref)

		refName, target, err := s.lookupSchema(sc.Ref)
		if err != nil {
			return ResolvedSchema{}, err
		}
		inner, err := s.resolveSchemaVisited(*target, visited)
		if err != nil {
			return ResolvedSchema{}, err
		}
		if inner.RefName == "" {
			inner.RefName = refName
		}
		mergeOuterConstraints(&inner, out)
		return inner, nil
	}

	switch t := sc.Type.(type) {
	case string:
		out.Type = t
	case []any:
		for _, item := range t {
			if str, ok := item.(string); ok {
				if str == "null" {
					out.Nullable = true
				} else if out.Type == "" {
					out.Type = str
				}
			}
		}
	}

	if len(sc.Enum) > 0 {
		for _, v := range sc.Enum {
			if str, ok := v.(string); ok {
				out.Enum = append(out.Enum, str)
			}
		}
	} else if str, ok := sc.Const.(string); ok {
		out.Enum = []string{str}
		if out.Type == "" {
			out.Type = "string"
		}
	}

	switch out.Type {
	case "":
		out.Kind = "json_any"
	case "array":
		if sc.Items != nil {
			itemResolved, err := s.resolveSchemaVisited(*sc.Items, visited)
			if err != nil {
				return ResolvedSchema{}, err
			}
			out.Items = &itemResolved
			switch itemResolved.Kind {
			case "scalar":
				out.Kind = "scalar_list"
			case "json_any":
				out.Kind = "json_any_list"
			case "object", "discriminated_union":
				out.Kind = "object_list"
			default:
				out.Kind = "scalar_list"
			}
		}
	case "object":
		if len(sc.Properties) > 0 {
			out.Kind = "object"
			out.ObjectProps = make(map[string]ResolvedSchema, len(sc.Properties))
			out.ObjectRequired = append([]string(nil), sc.Required...)
			keys := make([]string, 0, len(sc.Properties))
			for k := range sc.Properties {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			out.ObjectPropOrder = keys
			for _, k := range keys {
				propResolved, err := s.resolveSchemaVisited(sc.Properties[k], visited)
				if err != nil {
					return ResolvedSchema{}, fmt.Errorf("property %q: %w", k, err)
				}
				out.ObjectProps[k] = propResolved
			}
		} else if apMap, ok := sc.AdditionalProperties.(map[string]any); ok && len(apMap) > 0 {
			raw, err := json.Marshal(apMap)
			if err != nil {
				return ResolvedSchema{}, err
			}
			var valSchema Schema
			if err := json.Unmarshal(raw, &valSchema); err != nil {
				return ResolvedSchema{}, err
			}
			valResolved, err := s.resolveSchemaVisited(valSchema, visited)
			if err != nil {
				return ResolvedSchema{}, err
			}
			if valResolved.Kind == "scalar" {
				out.Kind = "scalar_map"
				out.MapValue = &valResolved
			} else {
				out.Kind = "json"
			}
		} else {
			// Free-form JSON object (additionalProperties: true / {} / omitted with no properties).
			out.Kind = "json"
		}
	default:
		out.Kind = "scalar"
	}

	return out, nil
}

func schemaTypeString(t any) string {
	if s, ok := t.(string); ok {
		return s
	}
	return ""
}

func isRequired(sc *Schema, name string) bool {
	return sc != nil && slices.Contains(sc.Required, name)
}

// oapiGoName converts an OpenAPI operationId, schema name, or property name to
// the exact Go identifier emitted by oapi-codegen/v2.
func oapiGoName(s string) string {
	var b strings.Builder
	capNext := true
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			capNext = true
			continue
		}
		if capNext {
			b.WriteRune(unicode.ToUpper(r))
			capNext = false
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// oapiParamName converts an OpenAPI parameter name to the lowerCamelCase Go
// variable name used in generated parameter lists.
func oapiVarName(s string) string {
	goName := oapiGoName(s)
	if goName == "" {
		return ""
	}
	runes := []rune(goName)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

// defaultModelFieldName converts a snake_case attribute name into a Go struct
// field name using idiomatic Go initialisms (ID, URL, USD, etc.).
func defaultModelFieldName(s string) string {
	acronyms := map[string]string{
		"id":   "ID",
		"url":  "URL",
		"usd":  "USD",
		"api":  "API",
		"http": "HTTP",
		"slo":  "SLO",
		"llm":  "LLM",
	}
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		if acr, ok := acronyms[strings.ToLower(p)]; ok {
			b.WriteString(acr)
			continue
		}
		runes := []rune(p)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}
