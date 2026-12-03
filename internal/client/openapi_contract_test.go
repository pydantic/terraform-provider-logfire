// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const openAPIPackageImportPath = "github.com/pydantic/terraform-provider-logfire/internal/client/openapi"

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

type openAPIRoute struct {
	method      string
	path        string
	operationID string
	deprecated  bool
}

var versionedAPIPathPattern = regexp.MustCompile(`^/v[0-9]+/`)

func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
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

// normalizeOperationKey folds an OpenAPI operationId or generated Go builder
// core name to lowercase ASCII alphanumerics so snake_case operationIds match
// oapi-codegen's PascalCase function names regardless of acronym casing.
func normalizeOperationKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		case (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9'):
			b.WriteByte(c)
		}
	}
	return b.String()
}

// builderOperationKey extracts the normalized operation key from an
// oapi-codegen request builder function name (New<Op>Request,
// New<Op>RequestWithBody, New<Op>RequestWithFormdataBody, etc.).
func builderOperationKey(funcName string) (string, bool) {
	if !strings.HasPrefix(funcName, "New") {
		return "", false
	}
	rest := strings.TrimPrefix(funcName, "New")
	idx := strings.LastIndex(rest, "Request")
	if idx <= 0 {
		return "", false
	}
	suffix := rest[idx+len("Request"):]
	if suffix != "" && !strings.HasPrefix(suffix, "With") {
		return "", false
	}
	return normalizeOperationKey(rest[:idx]), true
}

func parseGeneratedOpenAPI(t *testing.T) *ast.File {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join("openapi", "client.gen.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse openapi/client.gen.go: %v", err)
	}
	return file
}

// discoverClientOpenAPIBuilders parses every non-test Go file in internal/client
// and returns all referenced request builder names imported from internal/client/openapi.
func discoverClientOpenAPIBuilders(t *testing.T) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/client dir: %v", err)
	}
	fset := token.NewFileSet()
	builders := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		openAPIAlias := ""
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil || path != openAPIPackageImportPath {
				continue
			}
			if imp.Name != nil {
				openAPIAlias = imp.Name.Name
			} else {
				openAPIAlias = "openapi"
			}
			break
		}
		if openAPIAlias == "" || openAPIAlias == "_" || openAPIAlias == "." {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok || ident.Name != openAPIAlias {
				return true
			}
			if _, isBuilder := builderOperationKey(sel.Sel.Name); isBuilder {
				builders[sel.Sel.Name] = true
			}
			return true
		})
	}
	return builders
}

func indexOpenAPIRoutes(t *testing.T, doc *openAPIDoc) map[string]openAPIRoute {
	t.Helper()
	byKey := map[string]openAPIRoute{}
	for p, methods := range doc.Paths {
		for m, op := range methods {
			method := strings.ToUpper(m)
			switch method {
			case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			default:
				continue
			}
			if op == nil || op.OperationID == "" {
				t.Errorf("%s %s has no operationId in openapi/api.json", method, p)
				continue
			}
			norm := normalizeOperationKey(op.OperationID)
			if prev, dup := byKey[norm]; dup {
				t.Errorf("duplicate normalized operationId %q for %s %s and %s %s",
					op.OperationID, prev.method, prev.path, method, p)
				continue
			}
			byKey[norm] = openAPIRoute{
				method:      method,
				path:        p,
				operationID: op.OperationID,
				deprecated:  op.Deprecated,
			}
		}
	}
	return byKey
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

// TestOpenAPIRouteCoverage auto-discovers every openapi.New*Request* builder
// called in internal/client/*.go and verifies:
//   - openapi/client.gen.go and openapi/api.json have the exact same set of operations
//   - no production client code calls a deprecated operation
//   - every non-deprecated /vN/* route in openapi/api.json is either called by
//     internal/client or explicitly ignored in openapi/coverage.json
//   - openapi/coverage.json has no stale, already-covered, or graduated entries
func TestOpenAPIRouteCoverage(t *testing.T) {
	doc, _, cov := loadOpenAPI(t)
	genFile := parseGeneratedOpenAPI(t)
	routesByNorm := indexOpenAPIRoutes(t, doc)

	// Collect all generated request builder function names in client.gen.go.
	generatedOps := map[string]string{}
	for _, decl := range genFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		if norm, isBuilder := builderOperationKey(fn.Name.Name); isBuilder {
			generatedOps[norm] = fn.Name.Name
		}
	}
	for norm, route := range routesByNorm {
		if _, ok := generatedOps[norm]; !ok {
			t.Errorf("openapi/client.gen.go is missing a generated builder for %s %s (operationId %q)",
				route.method, route.path, route.operationID)
		}
	}
	for norm, fnName := range generatedOps {
		if _, ok := routesByNorm[norm]; !ok {
			t.Errorf("openapi/client.gen.go has stale builder %s not present in openapi/api.json (run make generate-openapi)", fnName)
		}
	}

	// Map every openapi.New*Request* call in internal/client/*.go to its route.
	calledBuilders := discoverClientOpenAPIBuilders(t)
	if len(calledBuilders) == 0 {
		t.Fatal("discovered 0 openapi.New*Request* calls in internal/client")
	}
	covered := map[string]bool{}
	for builder := range calledBuilders {
		norm, ok := builderOperationKey(builder)
		if !ok {
			t.Errorf("unexpected builder name %q", builder)
			continue
		}
		route, exists := routesByNorm[norm]
		if !exists {
			t.Errorf("internal/client references %s, which matches no operation in openapi/api.json", builder)
			continue
		}
		key := route.method + " " + route.path
		if route.deprecated {
			t.Errorf("internal/client calls deprecated operation %s (%s)", key, builder)
		}
		covered[key] = true
	}

	// Verify every non-deprecated /vN/* operation in api.json is either covered or explicitly ignored.
	activeVersioned := map[string]bool{}
	var uncovered []string
	for _, route := range routesByNorm {
		if !versionedAPIPathPattern.MatchString(route.path) || route.deprecated {
			continue
		}
		key := route.method + " " + route.path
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
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		t.Errorf("uncovered non-deprecated versioned OpenAPI routes (implement in internal/client or add to openapi/coverage.json):\n  %s",
			strings.Join(uncovered, "\n  "))
	}

	for key := range cov.Ignored {
		if !activeVersioned[key] {
			t.Errorf("stale openapi/coverage.json ignored route %q: absent or deprecated in openapi/api.json", key)
		}
		if covered[key] {
			t.Errorf("openapi/coverage.json lists %q as ignored, but internal/client calls it; remove it from ignored", key)
		}
	}

	for key := range cov.SchemaExcludedClientRoutes {
		if activeVersioned[key] {
			t.Errorf("route %q graduated into openapi/api.json; remove it from schema_excluded_client_routes", key)
		}
	}
}

// TestOpenAPIRequiredNullableGuard verifies that:
//   - no request struct (including nested structs and oapi-codegen union From*
//     variants) reachable from any openapi.New*Request call used by
//     internal/client has a nullable.Nullable[T] field missing json omitempty
//     (which oapi-codegen would marshal as Go's zero value instead of null when
//     unspecified)
//   - every NullableField[T] field anywhere in internal/client/*.go uses json
//     omitzero (otherwise unset fields would marshal as explicit null)
func TestOpenAPIRequiredNullableGuard(t *testing.T) {
	genFile := parseGeneratedOpenAPI(t)
	calledBuilders := discoverClientOpenAPIBuilders(t)

	// Index all type declarations and union From* variant methods in client.gen.go.
	typeSpecs := map[string]ast.Expr{}
	unionVariants := map[string][]ast.Expr{}
	for _, decl := range genFile.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					typeSpecs[ts.Name.Name] = ts.Type
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) != 1 || !strings.HasPrefix(d.Name.Name, "From") {
				continue
			}
			if d.Type.Params == nil || len(d.Type.Params.List) != 1 {
				continue
			}
			recvName := receiverTypeName(d.Recv.List[0].Type)
			if recvName != "" {
				unionVariants[recvName] = append(unionVariants[recvName], d.Type.Params.List[0].Type)
			}
		}
	}

	checked := map[string]bool{}
	var checkType func(owner string, expr ast.Expr)
	checkType = func(owner string, expr ast.Expr) {
		switch e := expr.(type) {
		case *ast.Ident:
			if checked[e.Name] {
				return
			}
			checked[e.Name] = true
			if target, ok := typeSpecs[e.Name]; ok {
				checkType(e.Name, target)
			}
			for _, variant := range unionVariants[e.Name] {
				checkType(e.Name, variant)
			}
		case *ast.StarExpr:
			checkType(owner, e.X)
		case *ast.ArrayType:
			checkType(owner, e.Elt)
		case *ast.MapType:
			checkType(owner, e.Value)
		case *ast.StructType:
			for _, field := range e.Fields.List {
				isNullable := isNullableGenericExpr(field.Type)
				if isNullable {
					fieldName := "<embedded>"
					if len(field.Names) > 0 {
						fieldName = field.Names[0].Name
					}
					jsonTag := ""
					if field.Tag != nil {
						if raw, err := strconv.Unquote(field.Tag.Value); err == nil {
							jsonTag = reflect.StructTag(raw).Get("json")
						}
					}
					if jsonTag != "-" && !hasJSONOption(jsonTag, "omitempty") {
						t.Errorf("generated request struct %s.%s is nullable.Nullable without json omitempty (unspecified values would marshal as zero value)", owner, fieldName)
					}
					if idx, ok := field.Type.(*ast.IndexExpr); ok {
						checkType(owner, idx.Index)
					}
					continue
				}
				checkType(owner, field.Type)
			}
		}
	}

	for _, decl := range genFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !calledBuilders[fn.Name.Name] {
			continue
		}
		if fn.Type.Params == nil {
			continue
		}
		for _, param := range fn.Type.Params.List {
			for _, name := range param.Names {
				if name.Name == "body" {
					checkType(fn.Name.Name, param.Type)
				}
			}
		}
	}

	// Ensure every NullableField[T] field across internal/client/*.go (including
	// nested anonymous structs) carries json omitzero so unset fields are omitted.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/client dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			st, ok := n.(*ast.StructType)
			if !ok {
				return true
			}
			for _, field := range st.Fields.List {
				if !isLocalNullableFieldExpr(field.Type) {
					continue
				}
				fieldName := "<embedded>"
				if len(field.Names) > 0 {
					fieldName = field.Names[0].Name
				}
				jsonTag := ""
				if field.Tag != nil {
					if raw, err := strconv.Unquote(field.Tag.Value); err == nil {
						jsonTag = reflect.StructTag(raw).Get("json")
					}
				}
				if jsonTag != "-" && !hasJSONOption(jsonTag, "omitzero") {
					t.Errorf("%s: NullableField %s must use json omitzero (tag=%q)", name, fieldName, jsonTag)
				}
			}
			return true
		})
	}
}

// TestOpenAPIHandWrittenWireDTOs validates the small set of routes whose
// request or response JSON is marshaled/unmarshaled directly with hand-written
// structs (bypassing generated openapi.* DTOs on the wire): dashboards (opaque
// json.RawMessage Perses definitions), SLO reads (preserving Alerts == nil for
// older backends), and OAuth token exchange responses.
func TestOpenAPIHandWrittenWireDTOs(t *testing.T) {
	doc, _, _ := loadOpenAPI(t)

	contracts := []struct {
		method   string
		path     string
		request  reflect.Type
		response reflect.Type
	}{
		{http.MethodPost, "/oauth/token", nil, typeOf[tokenExchangeResponse]()},
		{http.MethodPost, "/v1/projects/{project_id}/dashboards/", typeOf[DashboardCreateRequest](), typeOf[Dashboard]()},
		{http.MethodGet, "/v1/projects/{project_id}/dashboards/{dashboard_id}/", nil, typeOf[GetDashboardResponse]()},
		{http.MethodPut, "/v1/projects/{project_id}/dashboards/{dashboard_id}/", typeOf[DashboardUpdateRequest](), typeOf[Dashboard]()},
		{http.MethodGet, "/v1/projects/{project_id}/slos/", nil, typeOf[[]SloRead]()},
		{http.MethodPost, "/v1/projects/{project_id}/slos/", nil, typeOf[SloRead]()},
		{http.MethodGet, "/v1/projects/{project_id}/slos/{slo_id}/", nil, typeOf[SloRead]()},
		{http.MethodPatch, "/v1/projects/{project_id}/slos/{slo_id}/", nil, typeOf[SloRead]()},
	}

	for _, c := range contracts {
		key := c.method + " " + c.path
		t.Run(key, func(t *testing.T) {
			op := doc.Paths[c.path][strings.ToLower(c.method)]
			if op == nil {
				t.Fatalf("operation %s not found in openapi/api.json", key)
			}
			if c.request != nil {
				media := op.RequestBody.Content["application/json"]
				validateHandWrittenStruct(t, doc, key+" request", c.request, media.Schema, true)
			}
			if c.response != nil {
				var respSchema *openAPISchema
				for _, code := range []string{"200", "201"} {
					if r := op.Responses[code]; r != nil {
						if s := r.Content["application/json"].Schema; s != nil {
							respSchema = s
							break
						}
					}
				}
				if respSchema == nil {
					t.Fatalf("%s has no 200/201 application/json response schema", key)
				}
				validateHandWrittenStruct(t, doc, key+" response", c.response, respSchema, false)
			}
		})
	}
}

var rawMessageType = reflect.TypeOf(json.RawMessage(nil))

func validateHandWrittenStruct(t *testing.T, doc *openAPIDoc, label string, goType reflect.Type, schema *openAPISchema, checkRequired bool) {
	t.Helper()
	if goType == nil || schema == nil {
		return
	}
	for goType.Kind() == reflect.Pointer {
		goType = goType.Elem()
	}
	if goType == rawMessageType {
		return
	}
	if goType.Kind() == reflect.Slice {
		s := resolveSchema(doc, schema)
		if s != nil && s.Items != nil {
			validateHandWrittenStruct(t, doc, label+"[]", goType.Elem(), s.Items, checkRequired)
		}
		return
	}
	if goType.Kind() != reflect.Struct {
		return
	}
	props, required, allowsAny := collectObjectProperties(doc, schema)
	fields := collectStructJSONFields(goType)
	for jsonName, f := range fields {
		propSchema, ok := props[jsonName]
		if !ok {
			if !allowsAny {
				t.Errorf("%s: Go struct %s has json field %q not in OpenAPI schema", label, goType.Name(), jsonName)
			}
			continue
		}
		validateHandWrittenStruct(t, doc, label+"."+jsonName, f.Type, propSchema, checkRequired)
	}
	if checkRequired {
		for req := range required {
			if _, ok := fields[req]; !ok {
				t.Errorf("%s: OpenAPI requires field %q missing from Go struct %s", label, req, goType.Name())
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
		for _, v := range variants {
			rv := resolveSchema(doc, v)
			if rv == nil || rv.Type == "null" {
				continue
			}
			vp, _, va := collectObjectProperties(doc, rv)
			for k, val := range vp {
				props[k] = val
			}
			allowsAny = allowsAny || va
		}
	}
	return props, required, allowsAny
}

func collectStructJSONFields(t reflect.Type) map[string]reflect.StructField {
	fields := map[string]reflect.StructField{}
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				for k, v := range collectStructJSONFields(ft) {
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
		fields[name] = f
	}
	return fields
}

func receiverTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func isNullableGenericExpr(expr ast.Expr) bool {
	idx, ok := expr.(*ast.IndexExpr)
	if !ok {
		return false
	}
	sel, ok := idx.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == "nullable" && sel.Sel.Name == "Nullable"
}

func isLocalNullableFieldExpr(expr ast.Expr) bool {
	idx, ok := expr.(*ast.IndexExpr)
	if !ok {
		return false
	}
	ident, ok := idx.X.(*ast.Ident)
	return ok && ident.Name == "NullableField"
}

func hasJSONOption(tag, want string) bool {
	_, opts, ok := strings.Cut(tag, ",")
	if !ok {
		return false
	}
	for _, opt := range strings.Split(opts, ",") {
		if opt == want {
			return true
		}
	}
	return false
}
