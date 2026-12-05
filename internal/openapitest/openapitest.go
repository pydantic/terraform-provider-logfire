// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

// Package openapitest validates mock HTTP requests and responses in tests against
// the checked-in OpenAPI 3.1 specification (openapi/api.json).
//
// It is intended to be imported only by *_test.go files so OpenAPI validation
// dependencies are never linked into the production provider binary.
package openapitest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"github.com/pb33f/libopenapi-validator/config"
	"github.com/pb33f/libopenapi-validator/content"
	valerrors "github.com/pb33f/libopenapi-validator/errors"
	"github.com/pb33f/libopenapi-validator/helpers"
	"github.com/pb33f/libopenapi-validator/paths"
	"github.com/pb33f/libopenapi-validator/radix"
	"github.com/pb33f/libopenapi-validator/schema_validation"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/pb33f/libopenapi/orderedmap"
)

const maxLoggedBodyBytes = 2048

// Option configures request/response validation for NewServer, WrapHandler, or WrapTransport.
type Option func(*options)

type options struct {
	validator            *Validator
	skipRequest          []func(*http.Request) bool
	skipRequestBody      []func(*http.Request) bool
	skipResponse         []func(*http.Request, *http.Response) bool
	allowRedirects       bool
	strictErrorResponses bool
	recorder             *Recorder
}

// WithValidator uses a custom compiled Validator instead of the shared default
// compiled from openapi/api.json.
func WithValidator(v *Validator) Option {
	return func(o *options) {
		o.validator = v
	}
}

// SkipRequest skips both request and response OpenAPI validation when pred returns true.
// Use this for legacy self-hosted fallback routes absent from openapi/api.json or
// negative tests that intentionally send malformed requests.
func SkipRequest(pred func(*http.Request) bool) Option {
	return func(o *options) {
		if pred != nil {
			o.skipRequest = append(o.skipRequest, pred)
		}
	}
}

// SkipRequestBody still validates the route, method, path/query/header parameters,
// security headers, and response against OpenAPI, but skips request-body schema
// validation when pred returns true. Use this when a test intentionally sends
// backend-tolerated input aliases not represented in OpenAPI (for example raw Perses
// dashboard exports accepted via Pydantic extra="ignore" / AliasChoices).
func SkipRequestBody(pred func(*http.Request) bool) Option {
	return func(o *options) {
		if pred != nil {
			o.skipRequestBody = append(o.skipRequestBody, pred)
		}
	}
}

// SkipResponse validates the incoming request against OpenAPI, but skips response
// validation when pred returns true. Use this for fault injection (for example
// reverse-proxy plain-text 503s) or legacy self-hosted response compatibility tests.
func SkipResponse(pred func(*http.Request, *http.Response) bool) Option {
	return func(o *options) {
		if pred != nil {
			o.skipResponse = append(o.skipResponse, pred)
		}
	}
}

// AllowRedirects permits 3xx responses without failing response validation.
func AllowRedirects() Option {
	return func(o *options) {
		o.allowRedirects = true
	}
}

// StrictErrorResponses requires even 4xx and 5xx responses to be explicitly declared
// in the matched OpenAPI operation's responses map. By default, undocumented FastAPI
// runtime error status codes (such as 400, 401, 403, 404, 409, 500, 503) are allowed
// as long as any JSON body is syntactically valid, while documented error responses
// with schemas are still validated against their schema.
func StrictErrorResponses() Option {
	return func(o *options) {
		o.strictErrorResponses = true
	}
}

// WithRecorder records every validated OpenAPI operation matched by this server or transport.
func WithRecorder(r *Recorder) Option {
	return func(o *options) {
		o.recorder = r
	}
}

// OperationCall describes one HTTP interaction matched against openapi/api.json.
type OperationCall struct {
	Method       string
	PathTemplate string
	OperationID  string
	StatusCode   int
}

// Recorder collects matched OpenAPI operations across requests in a test.
type Recorder struct {
	mu    sync.Mutex
	calls []OperationCall
}

// Record appends an observed operation call.
func (r *Recorder) Record(call OperationCall) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

// Calls returns a copy of all recorded calls in request order.
func (r *Recorder) Calls() []OperationCall {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]OperationCall, len(r.calls))
	copy(out, r.calls)
	return out
}

// OperationIDs returns the sorted, deduplicated OpenAPI operationIds exercised.
func (r *Recorder) OperationIDs() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := make(map[string]struct{}, len(r.calls))
	ids := make([]string, 0, len(r.calls))
	for _, call := range r.calls {
		if call.OperationID == "" {
			continue
		}
		if _, ok := seen[call.OperationID]; ok {
			continue
		}
		seen[call.OperationID] = struct{}{}
		ids = append(ids, call.OperationID)
	}
	sort.Strings(ids)
	return ids
}

// ValidatorOption configures Validator compilation.
type ValidatorOption func(*validatorConfig)

type validatorConfig struct {
	disableFormatAssertions bool
	disableSecurity         bool
	disableClosedStructs    bool
}

// WithoutFormatValidation disables JSON Schema format assertions (uuid, date-time, uri, etc.).
func WithoutFormatValidation() ValidatorOption {
	return func(c *validatorConfig) {
		c.disableFormatAssertions = true
	}
}

// WithoutSecurityValidation disables OpenAPI security header checks (for example Authorization).
func WithoutSecurityValidation() ValidatorOption {
	return func(c *validatorConfig) {
		c.disableSecurity = true
	}
}

// WithoutClosedStructs disables injecting JSON Schema 2020-12 unevaluatedProperties: false
// on object schemas that declare explicit properties without additionalProperties.
func WithoutClosedStructs() ValidatorOption {
	return func(c *validatorConfig) {
		c.disableClosedStructs = true
	}
}

// Validator holds a compiled OpenAPI 3.1 document and thread-safe validator instance.
type Validator struct {
	rawDoc         libopenapi.Document
	v3Model        *v3.Document
	validator      validator.Validator
	valOpts        *config.ValidationOptions
	serverPrefixes []string
}

var (
	defaultOnce      sync.Once
	defaultValidator *Validator
	defaultErr       error
)

// DefaultSpecPath returns the path to the repository's checked-in openapi/api.json.
func DefaultSpecPath() string {
	if _, file, _, ok := runtime.Caller(0); ok {
		candidate := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "openapi", "api.json"))
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	// Fallback for -trimpath builds where runtime.Caller returns a module-relative path.
	if cwd, err := os.Getwd(); err == nil {
		for dir := cwd; ; dir = filepath.Dir(dir) {
			candidate := filepath.Join(dir, "openapi", "api.json")
			if _, statErr := os.Stat(candidate); statErr == nil {
				return candidate
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
	}
	return filepath.Join("openapi", "api.json")
}

// DefaultValidator returns the shared compiled Validator for the checked-in openapi/api.json.
// The spec is parsed and schema-warmed once per test binary and is safe for concurrent use.
func DefaultValidator(tb testing.TB) *Validator {
	tb.Helper()
	defaultOnce.Do(func() {
		raw, err := os.ReadFile(DefaultSpecPath())
		if err != nil {
			defaultErr = fmt.Errorf("read %s: %w", DefaultSpecPath(), err)
			return
		}
		defaultValidator, defaultErr = NewValidator(raw)
	})
	if defaultErr != nil {
		tb.Fatalf("openapitest: initialize default OpenAPI validator: %v", defaultErr)
	}
	return defaultValidator
}

// NewValidator compiles an OpenAPI 3.1 JSON specification into a thread-safe Validator.
func NewValidator(specJSON []byte, opts ...ValidatorOption) (*Validator, error) {
	var cfg validatorConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	rawDoc, err := libopenapi.NewDocument(specJSON)
	if err != nil {
		return nil, fmt.Errorf("parse raw OpenAPI document: %w", err)
	}

	effectiveJSON := specJSON
	if !cfg.disableClosedStructs {
		closed, closeErr := closeObjectSchemas(specJSON)
		if closeErr != nil {
			return nil, fmt.Errorf("prepare closed struct schemas: %w", closeErr)
		}
		effectiveJSON = closed
	}

	doc, err := libopenapi.NewDocument(effectiveJSON)
	if err != nil {
		return nil, fmt.Errorf("parse OpenAPI document: %w", err)
	}
	model, err := doc.BuildV3Model()
	if err != nil {
		return nil, fmt.Errorf("build OpenAPI v3 model: %w", err)
	}

	// Share a prebuilt radix tree and regex cache between NewValidatorFromV3Model
	// and paths.FindPath so route matching is O(k) without per-request regex recompilation.
	pathTree := radix.BuildPathTree(&model.Model)
	regexCache := &sync.Map{}

	libOpts := []config.Option{
		config.WithOpenAPIMode(),
		config.WithBodyDecoder("application/x-www-form-urlencoded", content.FormDecoder()),
		config.WithRejectUndeclaredRequestBody(),
		config.WithRejectUnsupportedBodyContent(),
		config.WithPathTree(pathTree),
		config.WithRegexCache(regexCache),
	}
	if !cfg.disableFormatAssertions {
		libOpts = append(libOpts,
			config.WithFormatAssertions(),
			// Pydantic v2 emits format:"time" for naive datetime.time values ("HH:MM" / "HH:MM:SS")
			// without a timezone offset, whereas JSON Schema's built-in "time" format requires RFC 3339 full-time.
			config.WithCustomFormat("time", validatePydanticTime),
		)
	}
	if cfg.disableSecurity {
		libOpts = append(libOpts, config.WithoutSecurityValidation())
	} else {
		libOpts = append(libOpts, config.WithAuthenticationFunc(validateSecurityScheme))
	}

	v := validator.NewValidatorFromV3Model(&model.Model, libOpts...)
	valOpts := config.NewValidationOptions(libOpts...)

	return &Validator{
		rawDoc:         rawDoc,
		v3Model:        &model.Model,
		validator:      v,
		valOpts:        valOpts,
		serverPrefixes: extractServerPathPrefixes(&model.Model),
	}, nil
}

func extractServerPathPrefixes(doc *v3.Document) []string {
	if doc == nil || len(doc.Servers) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(doc.Servers))
	prefixes := make([]string, 0, len(doc.Servers))
	for _, srv := range doc.Servers {
		if srv == nil || srv.URL == "" || strings.Contains(srv.URL, "{") {
			// Skip parameterized server templates; let libopenapi handle them.
			return nil
		}
		pathPart := srv.URL
		if strings.Contains(srv.URL, "://") {
			u, err := url.Parse(srv.URL)
			if err != nil {
				return nil
			}
			pathPart = u.Path
		}
		pathPart = strings.TrimRight(pathPart, "/")
		if pathPart == "" {
			// A root server "/" means any root-relative path is valid.
			return nil
		}
		if !strings.HasPrefix(pathPart, "/") {
			pathPart = "/" + pathPart
		}
		if _, ok := seen[pathPart]; !ok {
			seen[pathPart] = struct{}{}
			prefixes = append(prefixes, pathPart)
		}
	}
	sort.Strings(prefixes)
	return prefixes
}

func validatePydanticTime(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	if len(s) < 5 || s[2] != ':' {
		return fmt.Errorf("%q is not a valid ISO 8601 / RFC 3339 time", s)
	}
	for _, layout := range []string{
		"15:04:05.999999999Z07:00",
		"15:04:05Z07:00",
		"15:04:05.999999999",
		"15:04:05",
		"15:04",
	} {
		if _, err := time.Parse(layout, s); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%q is not a valid ISO 8601 / RFC 3339 time", s)
}

func validateSecurityScheme(_ context.Context, input *config.AuthenticationInput) error {
	if input == nil || input.Request == nil || input.SecurityScheme == nil {
		return nil
	}
	scheme := input.SecurityScheme
	switch strings.ToLower(scheme.Type) {
	case "oauth2", "openidconnect":
		return requireAuthPrefix(input.Request, "Bearer ", input.SecuritySchemeName)
	case "http":
		switch strings.ToLower(scheme.Scheme) {
		case "bearer":
			return requireAuthPrefix(input.Request, "Bearer ", input.SecuritySchemeName)
		case "basic":
			return requireAuthPrefix(input.Request, "Basic ", input.SecuritySchemeName)
		default:
			if strings.TrimSpace(input.Request.Header.Get("Authorization")) == "" {
				return fmt.Errorf("missing Authorization header for security scheme %q", input.SecuritySchemeName)
			}
		}
	case "apikey":
		switch strings.ToLower(scheme.In) {
		case "header":
			if strings.TrimSpace(input.Request.Header.Get(scheme.Name)) == "" {
				return fmt.Errorf("missing API key header %q for security scheme %q", scheme.Name, input.SecuritySchemeName)
			}
		case "query":
			if strings.TrimSpace(input.Request.URL.Query().Get(scheme.Name)) == "" {
				return fmt.Errorf("missing API key query parameter %q for security scheme %q", scheme.Name, input.SecuritySchemeName)
			}
		case "cookie":
			c, err := input.Request.Cookie(scheme.Name)
			if err != nil || strings.TrimSpace(c.Value) == "" {
				return fmt.Errorf("missing API key cookie %q for security scheme %q", scheme.Name, input.SecuritySchemeName)
			}
		}
	}
	return nil
}

func requireAuthPrefix(req *http.Request, prefix, schemeName string) error {
	auth := strings.TrimSpace(req.Header.Get("Authorization"))
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) || strings.TrimSpace(auth[len(prefix):]) == "" {
		return fmt.Errorf("missing or invalid %sAuthorization header for security scheme %q", prefix, schemeName)
	}
	return nil
}

// ValidateDocument validates the underlying raw OpenAPI document against the
// OpenAPI 3.0/3.1/3.2 meta-schema.
func (v *Validator) ValidateDocument() (bool, []*valerrors.ValidationError) {
	rawValidator, errs := validator.NewValidator(v.rawDoc)
	if len(errs) > 0 {
		out := make([]*valerrors.ValidationError, 0, len(errs))
		for _, err := range errs {
			out = append(out, &valerrors.ValidationError{
				ValidationType: "document",
				Message:        err.Error(),
				Reason:         err.Error(),
			})
		}
		return false, out
	}
	return rawValidator.ValidateDocument()
}

// NewServer starts an httptest.Server whose handler is wrapped with OpenAPI 3.1
// request and response validation, and registers server.Close on tb.Cleanup.
func NewServer(tb testing.TB, handler http.Handler, opts ...Option) *httptest.Server {
	tb.Helper()
	server := httptest.NewServer(WrapHandler(tb, handler, opts...))
	tb.Cleanup(server.Close)
	return server
}

// WrapHandler wraps an http.Handler so every incoming request and outgoing response
// is validated against openapi/api.json. Validation failures are reported via tb.Errorf.
func WrapHandler(tb testing.TB, handler http.Handler, opts ...Option) http.Handler {
	tb.Helper()
	cfg := resolveOptions(tb, opts...)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody []byte
		if r.Body != nil {
			var err error
			reqBody, err = io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				tb.Errorf("openapitest: read request body for %s %s: %v", r.Method, r.URL.RequestURI(), err)
				http.Error(w, "failed to read request body", http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(reqBody))
		}

		skipReq := matchesRequestSkip(cfg.skipRequest, r, reqBody)

		var (
			matchedPath *v3.PathItem
			foundPath   string
			operation   *v3.Operation
		)
		if !skipReq {
			skipBody := matchesRequestSkip(cfg.skipRequestBody, r, reqBody)
			matchedPath, foundPath, operation = cfg.validator.validateRequest(tb, cloneRequest(r, reqBody), reqBody, skipBody)
		}

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)

		resp := rec.Result()
		respBody, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			tb.Errorf("openapitest: read recorded response body for %s %s: %v", r.Method, r.URL.RequestURI(), err)
		}

		if !skipReq && matchedPath != nil && operation != nil {
			cfg.recorder.Record(OperationCall{
				Method:       r.Method,
				PathTemplate: foundPath,
				OperationID:  operation.OperationId,
				StatusCode:   resp.StatusCode,
			})
			if !matchesResponseSkip(cfg.skipResponse, r, reqBody, resp, respBody) {
				reqForResp := cloneRequest(r, reqBody)
				respForVal := cloneResponse(resp, reqForResp, respBody)
				cfg.validator.validateResponse(tb, reqForResp, respForVal, respBody, matchedPath, foundPath, operation, cfg)
			}
		}

		copyHeader(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		if len(respBody) > 0 {
			_, _ = w.Write(respBody)
		}
	})
}

// WrapTransport wraps an http.RoundTripper so requests and responses executed directly
// via custom transports are validated against openapi/api.json.
func WrapTransport(tb testing.TB, base http.RoundTripper, opts ...Option) http.RoundTripper {
	tb.Helper()
	if base == nil {
		base = http.DefaultTransport
	}
	cfg := resolveOptions(tb, opts...)
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var reqBody []byte
		if r.Body != nil {
			var err error
			reqBody, err = io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				return nil, err
			}
		}

		skipReq := matchesRequestSkip(cfg.skipRequest, r, reqBody)

		var (
			matchedPath *v3.PathItem
			foundPath   string
			operation   *v3.Operation
		)
		if !skipReq {
			skipBody := matchesRequestSkip(cfg.skipRequestBody, r, reqBody)
			matchedPath, foundPath, operation = cfg.validator.validateRequest(tb, cloneRequest(r, reqBody), reqBody, skipBody)
		}

		// Pass a clone so we honor http.RoundTripper's no-mutation contract on r.
		resp, err := base.RoundTrip(cloneRequest(r, reqBody))
		if err != nil || resp == nil {
			return resp, err
		}

		var respBody []byte
		if resp.Body != nil {
			respBody, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				return nil, err
			}
			resp.Body = io.NopCloser(bytes.NewReader(respBody))
		}

		if !skipReq && matchedPath != nil && operation != nil {
			cfg.recorder.Record(OperationCall{
				Method:       r.Method,
				PathTemplate: foundPath,
				OperationID:  operation.OperationId,
				StatusCode:   resp.StatusCode,
			})
			if !matchesResponseSkip(cfg.skipResponse, r, reqBody, resp, respBody) {
				reqForResp := cloneRequest(r, reqBody)
				respForVal := cloneResponse(resp, reqForResp, respBody)
				cfg.validator.validateResponse(tb, reqForResp, respForVal, respBody, matchedPath, foundPath, operation, cfg)
			}
		}

		return resp, nil
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func resolveOptions(tb testing.TB, opts ...Option) *options {
	tb.Helper()
	cfg := &options{}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}
	if cfg.validator == nil {
		cfg.validator = DefaultValidator(tb)
	}
	return cfg
}

func (v *Validator) matchesServerPrefix(path string) bool {
	if len(v.serverPrefixes) == 0 {
		return true
	}
	for _, prefix := range v.serverPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func (v *Validator) validateRequest(
	tb testing.TB,
	req *http.Request,
	reqBody []byte,
	skipBody bool,
) (*v3.PathItem, string, *v3.Operation) {
	if !v.matchesServerPrefix(req.URL.Path) {
		tb.Errorf("openapitest: REQUEST validation failed for %s %s: path does not match any OpenAPI server base path %v",
			req.Method, req.URL.RequestURI(), v.serverPrefixes)
		return nil, "", nil
	}

	pathItem, findErrs, foundPath := paths.FindPath(req, v.v3Model, v.valOpts)
	if len(findErrs) > 0 || pathItem == nil {
		tb.Errorf("%s", formatValidationFailure("REQUEST", req, 0, foundPath, reqBody, findErrs))
		return nil, foundPath, nil
	}

	operation := helpers.ExtractOperation(req, pathItem)
	if operation == nil {
		opErr := valerrors.OperationNotFound(pathItem, req, req.Method, foundPath)
		tb.Errorf("%s", formatValidationFailure("REQUEST", req, 0, foundPath, reqBody, []*valerrors.ValidationError{opErr}))
		return pathItem, foundPath, nil
	}

	var (
		ok   bool
		errs []*valerrors.ValidationError
	)
	if skipBody {
		pv := v.validator.GetParameterValidator()
		ok = true
		for _, fn := range []func(*http.Request, *v3.PathItem, string) (bool, []*valerrors.ValidationError){
			pv.ValidatePathParamsWithPathItem,
			pv.ValidateQueryParamsWithPathItem,
			pv.ValidateHeaderParamsWithPathItem,
			pv.ValidateCookieParamsWithPathItem,
			pv.ValidateSecurityWithPathItem,
		} {
			if valid, pErrs := fn(req, pathItem, foundPath); !valid || len(pErrs) > 0 {
				ok = false
				errs = append(errs, pErrs...)
			}
		}
	} else {
		ok, errs = v.validator.ValidateHttpRequestSyncWithPathItem(req, pathItem, foundPath)
	}
	undeclaredQueryErrs := validateDeclaredQueryParams(req, pathItem, operation, foundPath)
	if len(undeclaredQueryErrs) > 0 {
		ok = false
		errs = append(errs, undeclaredQueryErrs...)
	}
	if !ok || len(errs) > 0 {
		if len(errs) == 0 {
			errs = []*valerrors.ValidationError{{
				ValidationType: "request",
				Message:        "request failed OpenAPI validation without detailed errors",
			}}
		}
		tb.Errorf("%s", formatValidationFailure("REQUEST", req, 0, foundPath, reqBody, errs))
	}
	return pathItem, foundPath, operation
}

func (v *Validator) validateResponse(
	tb testing.TB,
	req *http.Request,
	resp *http.Response,
	respBody []byte,
	pathItem *v3.PathItem,
	foundPath string,
	operation *v3.Operation,
	cfg *options,
) {
	status := resp.StatusCode

	// 3xx redirects are rejected by default unless explicitly opted in.
	if status >= 300 && status < 400 {
		if cfg.allowRedirects {
			return
		}
		tb.Errorf("openapitest: unexpected %d redirect response for %s %s (matched %s); pass openapitest.AllowRedirects() or openapitest.SkipResponse(...) for redirect tests",
			status, req.Method, req.URL.RequestURI(), foundPath)
		return
	}

	// RFC 9110 forbids any body bytes on 204 No Content.
	if status == http.StatusNoContent && len(respBody) > 0 {
		tb.Errorf("openapitest: RESPONSE %d for %s %s (matched %s) must have an empty body, got %q",
			status, req.Method, req.URL.RequestURI(), foundPath, truncateBody(respBody))
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	isJSON := strings.Contains(contentType, "json")
	declared := lookupDeclaredResponse(operation, status)

	// FastAPI omits common runtime HTTPException status codes (400/401/403/404/409/500/503)
	// or declares them without content schemas. Validate documented error schemas and headers,
	// while allowing undocumented 4xx/5xx errors unless StrictErrorResponses() is set.
	// FastAPI handlers also raise HTTPException(422, detail="...") returning HTTPExceptionError
	// alongside FastAPI's auto-documented 422 HTTPValidationError array shape.
	if status >= 400 && !cfg.strictErrorResponses {
		if status == http.StatusUnprocessableEntity && isJSON && isFastAPIHTTPExceptionBody(respBody) {
			return
		}
		if declared == nil || orderedmap.Len(declared.Content) == 0 {
			if isJSON && len(bytes.TrimSpace(respBody)) > 0 && !json.Valid(respBody) {
				tb.Errorf("openapitest: RESPONSE %d for %s %s (matched %s) declared %q but returned invalid JSON: %s",
					status, req.Method, req.URL.RequestURI(), foundPath, resp.Header.Get("Content-Type"), truncateBody(respBody))
			}
			// If the content-less response still declares headers, let libopenapi validate them.
			if declared == nil || orderedmap.Len(declared.Headers) == 0 {
				return
			}
		}
	}

	// Guard against libopenapi-validator's silent pass on empty/whitespace/null JSON bodies
	// when the matched OpenAPI response declares a non-nullable schema.
	if declared != nil && orderedmap.Len(declared.Content) > 0 && req.Method != http.MethodHead {
		if mediaType, ok := helpers.FindMediaType(declared.Content, resp.Header.Get("Content-Type")); ok && mediaType != nil && mediaType.Schema != nil {
			trimmed := bytes.TrimSpace(respBody)
			if len(trimmed) == 0 {
				tb.Errorf("openapitest: RESPONSE validation failed (%d) for %s %s (spec path %s): empty response body for declared %q schema",
					status, req.Method, req.URL.RequestURI(), foundPath, resp.Header.Get("Content-Type"))
				return
			}
			if isJSON && bytes.Equal(trimmed, []byte("null")) {
				if nullErr := v.validateNullAgainstSchema(mediaType.Schema.Schema()); nullErr != nil {
					tb.Errorf("openapitest: RESPONSE validation failed (%d) for %s %s (spec path %s): response body is JSON null for non-nullable schema: %v",
						status, req.Method, req.URL.RequestURI(), foundPath, nullErr)
					return
				}
			}
		}
	}

	ok, errs := v.validator.GetResponseBodyValidator().ValidateResponseBodyWithPathItem(req, resp, pathItem, foundPath)
	if !ok || len(errs) > 0 {
		if len(errs) == 0 {
			errs = []*valerrors.ValidationError{{
				ValidationType: "response",
				Message:        "response failed OpenAPI validation without detailed errors",
			}}
		}
		tb.Errorf("%s", formatValidationFailure("RESPONSE", req, status, foundPath, respBody, errs))
	}
}

// validateNullAgainstSchema evaluates a literal JSON null response against the
// compiled OpenAPI 3.1 / JSON Schema 2020-12 response schema (handling oneOf,
// allOf, anyOf, not, enum, const, type, and nullable accurately).
func (v *Validator) validateNullAgainstSchema(schema *base.Schema) error {
	if schema == nil {
		return nil
	}
	compiled, err := schema_validation.CompileSchemaForValidation(
		schema,
		schema_validation.SchemaValidationPurposeResponseBody,
		v.valOpts,
		helpers.VersionToFloat(v.v3Model.Version),
	)
	if err != nil {
		return fmt.Errorf("compile response schema: %w", err)
	}
	if compiled == nil || compiled.CompiledSchema == nil {
		return nil
	}
	return compiled.CompiledSchema.Validate(nil)
}

func isFastAPIHTTPExceptionBody(body []byte) bool {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil || len(payload) != 1 {
		return false
	}
	detail, ok := payload["detail"].(string)
	return ok && detail != ""
}

func lookupDeclaredResponse(op *v3.Operation, status int) *v3.Response {
	if op == nil || op.Responses == nil {
		return nil
	}
	if op.Responses.Codes != nil {
		if resp := op.Responses.Codes.GetOrZero(strconv.Itoa(status)); resp != nil {
			return resp
		}
		if resp := op.Responses.Codes.GetOrZero(fmt.Sprintf("%dXX", status/100)); resp != nil {
			return resp
		}
	}
	return op.Responses.Default
}

func validateDeclaredQueryParams(
	req *http.Request,
	pathItem *v3.PathItem,
	op *v3.Operation,
	specPath string,
) []*valerrors.ValidationError {
	if req.URL.RawQuery == "" {
		return nil
	}
	query, parseErr := url.ParseQuery(req.URL.RawQuery)
	if parseErr != nil {
		return []*valerrors.ValidationError{{
			ValidationType:    "parameter",
			ValidationSubType: "query",
			Message:           fmt.Sprintf("invalid query string %q", req.URL.RawQuery),
			Reason:            parseErr.Error(),
			RequestPath:       req.URL.Path,
			RequestMethod:     req.Method,
			SpecPath:          specPath,
		}}
	}
	if len(query) == 0 {
		return nil
	}
	declared := make(map[string]struct{})
	declaredNames := make([]string, 0)
	addParam := func(p *v3.Parameter) {
		if p == nil || p.In != "query" {
			return
		}
		if _, exists := declared[p.Name]; !exists {
			declared[p.Name] = struct{}{}
			declaredNames = append(declaredNames, p.Name)
		}
	}
	if pathItem != nil {
		for _, p := range pathItem.Parameters {
			addParam(p)
		}
	}
	if op != nil {
		for _, p := range op.Parameters {
			addParam(p)
		}
	}
	sort.Strings(declaredNames)

	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var errs []*valerrors.ValidationError
	for _, k := range keys {
		if _, ok := declared[k]; !ok {
			err := valerrors.UndeclaredQueryParamError(
				"$.query."+k, k, query.Get(k), declaredNames, req.URL.Path, req.Method,
			)
			err.SpecPath = specPath
			errs = append(errs, err)
		}
	}
	return errs
}

func matchesRequestSkip(preds []func(*http.Request) bool, req *http.Request, body []byte) bool {
	for _, pred := range preds {
		if pred(cloneRequest(req, body)) {
			return true
		}
	}
	return false
}

func matchesResponseSkip(
	preds []func(*http.Request, *http.Response) bool,
	req *http.Request,
	reqBody []byte,
	resp *http.Response,
	respBody []byte,
) bool {
	for _, pred := range preds {
		reqClone := cloneRequest(req, reqBody)
		respClone := cloneResponse(resp, reqClone, respBody)
		if pred(reqClone, respClone) {
			return true
		}
	}
	return false
}

func cloneRequest(r *http.Request, body []byte) *http.Request {
	clone := r.Clone(r.Context())
	if len(body) > 0 {
		clone.Body = io.NopCloser(bytes.NewReader(body))
		clone.ContentLength = int64(len(body))
		clone.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	} else {
		clone.Body = http.NoBody
		clone.ContentLength = 0
		clone.GetBody = func() (io.ReadCloser, error) {
			return http.NoBody, nil
		}
	}
	return clone
}

func cloneResponse(resp *http.Response, req *http.Request, body []byte) *http.Response {
	clone := *resp
	clone.Request = req
	clone.Header = resp.Header.Clone()
	if len(body) > 0 {
		clone.Body = io.NopCloser(bytes.NewReader(body))
		clone.ContentLength = int64(len(body))
	} else {
		clone.Body = http.NoBody
		clone.ContentLength = 0
	}
	return &clone
}

func copyHeader(dst, src http.Header) {
	for k, vals := range src {
		dst[k] = append([]string(nil), vals...)
	}
}

func formatValidationFailure(
	direction string,
	req *http.Request,
	status int,
	specPath string,
	body []byte,
	errs []*valerrors.ValidationError,
) string {
	var b strings.Builder
	if status > 0 {
		fmt.Fprintf(&b, "openapitest: %s validation failed (%d) for %s %s", direction, status, req.Method, req.URL.RequestURI())
	} else {
		fmt.Fprintf(&b, "openapitest: %s validation failed for %s %s", direction, req.Method, req.URL.RequestURI())
	}
	if specPath != "" {
		fmt.Fprintf(&b, " (spec path %s)", specPath)
	}
	b.WriteByte('\n')
	for _, err := range errs {
		if err == nil {
			continue
		}
		fmt.Fprintf(&b, "  - [%s/%s] %s", err.ValidationType, err.ValidationSubType, err.Message)
		if err.Reason != "" && err.Reason != err.Message {
			fmt.Fprintf(&b, ": %s", err.Reason)
		}
		b.WriteByte('\n')
		for _, se := range err.SchemaValidationErrors {
			if se == nil {
				continue
			}
			loc := se.FieldPath
			if loc == "" {
				loc = se.KeywordLocation
			}
			if loc != "" {
				fmt.Fprintf(&b, "      schema (%s): %s\n", loc, se.Reason)
			} else {
				fmt.Fprintf(&b, "      schema: %s\n", se.Reason)
			}
		}
	}
	if trimmed := truncateBody(body); trimmed != "" {
		fmt.Fprintf(&b, "  payload: %s", trimmed)
	}
	return b.String()
}

func truncateBody(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	if len(trimmed) <= maxLoggedBodyBytes {
		return string(trimmed)
	}
	return string(trimmed[:maxLoggedBodyBytes]) + "... (truncated)"
}

// closeObjectSchemas walks an OpenAPI 3.1 JSON document and injects JSON Schema 2020-12
// "unevaluatedProperties": false onto standalone object schemas that declare explicit
// "properties" without already declaring "additionalProperties", "patternProperties",
// "unevaluatedProperties", "$ref", or "allOf".
//
// This catches unknown or typo'd fields on both requests and responses for Pydantic
// struct models (which omit additionalProperties by default), while leaving genuine
// map/dictionary schemas (additionalProperties: true or additionalProperties: {schema})
// and composed allOf/$ref schemas untouched.
func closeObjectSchemas(specJSON []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(specJSON))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}

	if components, ok := root["components"].(map[string]any); ok {
		if schemas, ok := components["schemas"].(map[string]any); ok {
			for _, rawSchema := range schemas {
				if schemaMap, ok := rawSchema.(map[string]any); ok {
					closeSchemaNode(schemaMap, false)
				}
			}
		}
		for _, section := range []string{"responses", "requestBodies", "parameters", "headers", "pathItems"} {
			if sec, ok := components[section]; ok {
				walkNonSchemaContainer(sec)
			}
		}
	}
	for _, top := range []string{"paths", "webhooks"} {
		if section, ok := root[top]; ok {
			walkNonSchemaContainer(section)
		}
	}

	return json.Marshal(root)
}

func walkNonSchemaContainer(node any) {
	switch typed := node.(type) {
	case map[string]any:
		for k, v := range typed {
			// Skip example payloads so arbitrary keys named "schema" inside examples are never mutated.
			if k == "example" || k == "examples" {
				continue
			}
			if k == "schema" {
				if schemaMap, ok := v.(map[string]any); ok {
					closeSchemaNode(schemaMap, false)
				}
				continue
			}
			walkNonSchemaContainer(v)
		}
	case []any:
		for _, elem := range typed {
			walkNonSchemaContainer(elem)
		}
	}
}

func closeSchemaNode(schema map[string]any, insideAllOf bool) {
	if schema == nil {
		return
	}

	props, hasProps := schema["properties"].(map[string]any)
	_, hasAdditional := schema["additionalProperties"]
	_, hasPattern := schema["patternProperties"]
	_, hasUnevaluated := schema["unevaluatedProperties"]
	_, hasRef := schema["$ref"]
	_, hasAllOf := schema["allOf"]
	if !insideAllOf && hasProps && !hasAdditional && !hasPattern && !hasUnevaluated && !hasRef && !hasAllOf {
		schema["unevaluatedProperties"] = false
	}

	if hasProps {
		for _, propSchema := range props {
			if m, ok := propSchema.(map[string]any); ok {
				closeSchemaNode(m, false)
			}
		}
	}
	for _, key := range []string{"items", "additionalProperties", "contains", "not", "if", "then", "else", "propertyNames"} {
		if sub, ok := schema[key].(map[string]any); ok {
			closeSchemaNode(sub, false)
		}
	}
	if list, ok := schema["allOf"].([]any); ok {
		for _, elem := range list {
			if m, ok := elem.(map[string]any); ok {
				closeSchemaNode(m, true)
			}
		}
	}
	for _, key := range []string{"anyOf", "oneOf", "prefixItems"} {
		if list, ok := schema[key].([]any); ok {
			for _, elem := range list {
				if m, ok := elem.(map[string]any); ok {
					closeSchemaNode(m, false)
				}
			}
		}
	}
	for _, key := range []string{"$defs", "definitions", "patternProperties", "dependentSchemas"} {
		if subMap, ok := schema[key].(map[string]any); ok {
			for _, elem := range subMap {
				if m, ok := elem.(map[string]any); ok {
					closeSchemaNode(m, false)
				}
			}
		}
	}
}
