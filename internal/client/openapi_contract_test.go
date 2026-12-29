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

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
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
	Stability   string                      `json:"x-stability"`
	Security    []map[string][]string       `json:"security"`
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

type openAPIRoute struct {
	method      string
	path        string
	operationID string
	deprecated  bool
	preview     bool
	security    []map[string][]string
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

// responseMethodOperationKey extracts the normalized operation key from an
// oapi-codegen ClientWithResponses method name (<Op>WithResponse,
// <Op>WithBodyWithResponse, <Op>WithFormdataBodyWithResponse, etc.).
func clientMethodOperationKey(methodName string) (string, bool) {
	rest := strings.TrimSuffix(methodName, "WithResponse")
	if idx := strings.LastIndex(rest, "With"); idx > 0 && strings.HasSuffix(rest[idx:], "Body") {
		rest = rest[:idx]
	}
	if rest == "" {
		return "", false
	}
	return normalizeOperationKey(rest), true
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

// indexOpenAPIClientMethods returns all operation method names defined on
// *Client or *ClientWithResponses in client.gen.go mapped to their normalized
// operation keys so AST discovery never false-matches unrelated selectors.
func indexOpenAPIClientMethods(genFile *ast.File) map[string]string {
	generatedOps := map[string]bool{}
	for _, decl := range genFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		if norm, isBuilder := builderOperationKey(fn.Name.Name); isBuilder {
			generatedOps[norm] = true
		}
	}
	methods := map[string]string{}
	for _, decl := range genFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		recv := receiverTypeName(fn.Recv.List[0].Type)
		if recv != "Client" && recv != "ClientWithResponses" {
			continue
		}
		if norm, ok := clientMethodOperationKey(fn.Name.Name); ok && generatedOps[norm] {
			methods[fn.Name.Name] = norm
		}
	}
	return methods
}

// discoverClientOpenAPIBuilders parses every non-test Go file in internal/client
// and internal/provider and returns all referenced OpenAPI request builders
// (openapi.New*Request*) and *Client / *ClientWithResponses operation methods
// mapped to their normalized operation keys.
func discoverClientOpenAPIBuilders(t *testing.T, genFile *ast.File) map[string]string {
	t.Helper()
	knownClientMethods := indexOpenAPIClientMethods(genFile)
	dirs := []string{".", filepath.Join("..", "provider")}
	fset := token.NewFileSet()
	builders := map[string]string{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s dir: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			file, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", fullPath, err)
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
			ast.Inspect(file, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if openAPIAlias != "" && openAPIAlias != "_" && openAPIAlias != "." {
					if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == openAPIAlias {
						if norm, isBuilder := builderOperationKey(sel.Sel.Name); isBuilder {
							builders[sel.Sel.Name] = norm
							return true
						}
					}
				}
				if norm, ok := knownClientMethods[sel.Sel.Name]; ok {
					builders[sel.Sel.Name] = norm
				}
				return true
			})
		}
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
				preview:     op.Stability == "preview",
				security:    op.Security,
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

// TestOpenAPIRouteCoverage auto-discovers every OpenAPI request builder and
// client operation method called in internal/client and internal/provider and verifies:
//   - openapi/client.gen.go and openapi/api.json have the exact same set of operations
//   - no production code calls a deprecated or preview operation
//   - every non-deprecated /vN/* route in openapi/api.json is either called by
//     internal/client or internal/provider, or explicitly ignored in openapi/coverage.json.
//     Routes with x-stability "preview" are skipped, because their response format can
//     still change. The check applies to them when the label is removed.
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

	// Map every referenced OpenAPI builder / *WithResponse call to its route.
	calledBuilders := discoverClientOpenAPIBuilders(t, genFile)
	if len(calledBuilders) == 0 {
		t.Fatal("discovered 0 OpenAPI builder or *WithResponse calls in internal/client or internal/provider")
	}
	covered := map[string]bool{}
	for builder, norm := range calledBuilders {
		route, exists := routesByNorm[norm]
		if !exists {
			t.Errorf("code references %s, which matches no operation in openapi/api.json", builder)
			continue
		}
		key := route.method + " " + route.path
		if route.deprecated {
			t.Errorf("code calls deprecated operation %s (%s)", key, builder)
		}
		if route.preview {
			t.Errorf("code calls preview operation %s (%s)", key, builder)
		}
		covered[key] = true
	}

	// Verify every non-deprecated, non-preview /vN/* operation in api.json is either covered or explicitly ignored.
	activeVersioned := map[string]bool{}
	var uncovered []string
	for _, route := range routesByNorm {
		if !versionedAPIPathPattern.MatchString(route.path) || route.deprecated || route.preview {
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
		t.Errorf("uncovered non-deprecated versioned OpenAPI routes (implement in internal/client or internal/provider, or add to openapi/coverage.json):\n  %s",
			strings.Join(uncovered, "\n  "))
	}

	for key := range cov.Ignored {
		if !activeVersioned[key] {
			t.Errorf("stale openapi/coverage.json ignored route %q: absent, deprecated, or in preview in openapi/api.json", key)
		}
		if covered[key] {
			t.Errorf("openapi/coverage.json lists %q as ignored, but provider/client code calls it; remove it from ignored", key)
		}
	}

	for key := range cov.SchemaExcludedClientRoutes {
		if activeVersioned[key] {
			t.Errorf("route %q graduated into openapi/api.json; remove it from schema_excluded_client_routes", key)
		}
	}

	// Verify every entry in embedded route_versions.json references a valid route
	// in openapi/api.json and carries a valid release tag.
	releasePattern := regexp.MustCompile(`^v\d{4}-\d{2}-\d{2}\.\d+$`)
	for key, rv := range openapi.RouteVersions() {
		method, apiPath, ok := strings.Cut(key, " ")
		if !ok || method != strings.ToUpper(method) || !strings.HasPrefix(apiPath, "/api/") {
			t.Errorf("route_versions.json key %q must have format \"UPPERCASE_METHOD /api/...\"", key)
			continue
		}
		openAPIPath := strings.TrimPrefix(apiPath, "/api")
		methods, exists := doc.Paths[openAPIPath]
		op := (*openAPIOperation)(nil)
		if exists {
			op = methods[strings.ToLower(method)]
		}
		if op == nil {
			t.Errorf("route_versions.json entry %q matches no operation in openapi/api.json", key)
		} else if op.Stability == "preview" {
			t.Errorf("route_versions.json entry %q references a preview operation; preview routes must not be stamped until they leave preview", key)
		}
		if !releasePattern.MatchString(rv.MinimumRelease) {
			t.Errorf("route_versions.json entry %q minimum_release = %q, want vYYYY-MM-DD.NN", key, rv.MinimumRelease)
		}
	}
}

// TestOpenAPIExchangeScopeCoverage verifies that the highest token-exchange
// scope tier in token_exchange.go includes every OAuth scope required by every
// non-instance /vN/* route called by internal/client or internal/provider (and
// that all tiers are valid, duplicate-free, strictly cumulative, and exclude
// platform-admin scopes). This catches newly added resource scopes in CI before
// they drift from the self-hosted organization token exchange.
func TestOpenAPIExchangeScopeCoverage(t *testing.T) {
	doc, _, _ := loadOpenAPI(t)
	genFile := parseGeneratedOpenAPI(t)
	routesByNorm := indexOpenAPIRoutes(t, doc)
	calledBuilders := discoverClientOpenAPIBuilders(t, genFile)

	enumSchema := doc.Components.Schemas["OAuthScopeId"]
	if enumSchema == nil || len(enumSchema.Enum) == 0 {
		t.Fatal("openapi/api.json is missing OAuthScopeId enum")
	}
	validScopes := make(map[string]bool, len(enumSchema.Enum))
	for _, raw := range enumSchema.Enum {
		if s, ok := raw.(string); ok {
			validScopes[s] = true
		}
	}

	if len(organizationContextScopeTiers) == 0 {
		t.Fatal("organizationContextScopeTiers must not be empty")
	}
	tierSets := make([]map[string]bool, len(organizationContextScopeTiers))
	seenTiers := map[string]int{}
	for i, tier := range organizationContextScopeTiers {
		set := map[string]bool{}
		for scope := range strings.FieldsSeq(tier) {
			// The newest tier (index 0) and base tier (last index) must contain
			// only scopes present in the current OpenAPI OAuthScopeId enum; this
			// catches renamed/removed scopes (such as project:write_sourcemaps ->
			// project:write_debug_artifacts) as soon as openapi/api.json is synced.
			// Intermediate legacy tiers may retain historical scope names for
			// older self-hosted releases.
			if (i == 0 || i == len(organizationContextScopeTiers)-1) && !validScopes[scope] {
				t.Errorf("organizationContextScopeTiers[%d] contains unknown OAuthScopeId %q", i, scope)
			}
			if strings.HasPrefix(scope, "instance:") || scope == "organization:admin" {
				t.Errorf("organizationContextScopeTiers[%d] must not request platform-admin scope %q", i, scope)
			}
			if set[scope] {
				t.Errorf("organizationContextScopeTiers[%d] contains duplicate scope %q", i, scope)
			}
			set[scope] = true
		}
		if prev, dup := seenTiers[tier]; dup {
			t.Errorf("organizationContextScopeTiers[%d] duplicates tier [%d]", i, prev)
		}
		seenTiers[tier] = i
		tierSets[i] = set
	}
	baseTier := tierSets[len(tierSets)-1]
	for i := range len(tierSets) - 1 {
		for scope := range baseTier {
			if !tierSets[i][scope] {
				t.Errorf("organizationContextScopeTiers[%d] is missing base scope %q", i, scope)
			}
		}
	}

	latest := tierSets[0]
	missing := map[string][]string{}
	for _, norm := range calledBuilders {
		route, ok := routesByNorm[norm]
		if !ok || !versionedAPIPathPattern.MatchString(route.path) || strings.HasPrefix(route.path, "/v1/instance/") {
			continue
		}
		key := route.method + " " + route.path
		for _, sec := range route.security {
			for _, scopes := range sec {
				for _, scope := range scopes {
					if strings.HasPrefix(scope, "instance:") || scope == "organization:admin" {
						continue
					}
					if !latest[scope] {
						missing[scope] = append(missing[scope], key)
					}
				}
			}
		}
	}
	if len(missing) > 0 {
		var lines []string
		for scope, routes := range missing {
			sort.Strings(routes)
			lines = append(lines, scope+" (required by "+strings.Join(routes, ", ")+")")
		}
		sort.Strings(lines)
		t.Errorf("token_exchange.go latest scope tier is missing OAuth scopes required by covered org-context routes:\n  %s",
			strings.Join(lines, "\n  "))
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
	calledBuilders := discoverClientOpenAPIBuilders(t, genFile)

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

	// Check typed request structs for every called operation whose caller uses a
	// typed builder (not raw io.Reader *WithBody / *WithBodyWithResponse).
	typedCalledNorms := map[string]bool{}
	for builder, norm := range calledBuilders {
		if strings.HasSuffix(builder, "WithBody") || strings.HasSuffix(builder, "WithBodyWithResponse") {
			continue
		}
		typedCalledNorms[norm] = true
	}

	for _, decl := range genFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		norm, isBuilder := builderOperationKey(fn.Name.Name)
		if !isBuilder || !typedCalledNorms[norm] {
			continue
		}
		if fn.Type.Params == nil {
			continue
		}
		for _, param := range fn.Type.Params.List {
			if isIOReaderExpr(param.Type) {
				continue
			}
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

func isIOReaderExpr(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == "io" && sel.Sel.Name == "Reader"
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
