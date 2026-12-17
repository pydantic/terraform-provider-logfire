// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

// Package client provides the HTTP client and Logfire domain types.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
	"golang.org/x/sync/singleflight"
)

const (
	defaultUserAgent = "terraform-provider-logfire"
	maxErrorBodySize = 8192 // 8KB limit for error response bodies

	// truncatedSuffix ends an error body that the client cut at maxErrorBodySize.
	truncatedSuffix = "... (truncated)"

	// instanceRoutePrefix starts the routes that authorize the instance-admin API
	// key itself. The other routes resolve the organization from the token.
	instanceRoutePrefix = "/api/v1/instance/"
)

type APIClient struct {
	BaseURL *url.URL
	HTTP    *http.Client
	token   string

	userAgent        string
	headers          http.Header
	dashboardManager string

	// organization is the organization that ForOrganization selected. Empty
	// means the organization of the API key.
	organization string

	shared *clientShared
}

// clientShared is the state that a client and the clients derived from it with
// ForOrganization share.
type clientShared struct {
	tokenMu sync.Mutex
	tokens  map[string]orgTokenEntry
	// exchanges lets concurrent requests for one organization share one
	// exchange.
	exchanges singleflight.Group

	// legacySchedules is set once the instance has answered on the deprecated
	// /schedules/ route, so later calls skip the notification windows route.
	legacySchedules atomic.Bool

	// legacyAPIKeyGet is set once GET /api/v1/api-keys/{id}/ has returned 405
	// Method Not Allowed (Logfire releases before v2026-12-03.01), so later
	// reads fall back directly to ListAPIKeys.
	legacyAPIKeyGet atomic.Bool

	// legacyReadTokenGet and legacyWriteTokenGet are set once item GET on
	// /api/v1/projects/{project_id}/{read,write}-tokens/{token_id}/ returns 405
	// Method Not Allowed (Logfire releases before v2026-12-09.01), so later
	// reads fall back directly to listing project tokens.
	legacyReadTokenGet  atomic.Bool
	legacyWriteTokenGet atomic.Bool

	// exchangeScopeTier latches the index into organizationContextScopeTiers
	// accepted by this instance (0 = latest full set, stepping down on
	// invalid_scope for older Logfire releases) so later exchanges skip
	// straight to the highest supported tier without spending rate-limit quota.
	exchangeScopeTier atomic.Int32
}

// ForOrganization returns a client that acts in the named organization. Its
// requests carry a short-lived token that the instance-admin API key exchanges
// for that organization, except on instance routes, which keep the API key. An
// empty name returns a client that acts in the organization of the API key.
func (c *APIClient) ForOrganization(name string) *APIClient {
	derived := *c
	derived.organization = name
	return &derived
}

func (c *APIClient) Organization() string {
	return c.organization
}

// LegacyReadTokenGet reports whether this instance returned 405 for item GET on
// project read tokens and should fall back directly to listing tokens.
func (c *APIClient) LegacyReadTokenGet() bool {
	return c.shared.legacyReadTokenGet.Load()
}

// SetLegacyReadTokenGet latches legacy list fallback for project read tokens.
func (c *APIClient) SetLegacyReadTokenGet() {
	c.shared.legacyReadTokenGet.Store(true)
}

// LegacyWriteTokenGet reports whether this instance returned 405 for item GET on
// project write tokens and should fall back directly to listing tokens.
func (c *APIClient) LegacyWriteTokenGet() bool {
	return c.shared.legacyWriteTokenGet.Load()
}

// SetLegacyWriteTokenGet latches legacy list fallback for project write tokens.
func (c *APIClient) SetLegacyWriteTokenGet() {
	c.shared.legacyWriteTokenGet.Store(true)
}

type Option func(*APIClient)

// WithDashboardManager names the tool recorded as the manager of the
// dashboards this client writes, such as "Pulumi" or "Crossplane". The
// default is Terraform.
func WithDashboardManager(tool string) Option {
	return func(c *APIClient) {
		if trimmed := strings.TrimSpace(tool); trimmed != "" {
			c.dashboardManager = trimmed
		}
	}
}

func WithUserAgent(ua string) Option {
	return func(c *APIClient) {
		if trimmed := strings.TrimSpace(ua); trimmed != "" {
			c.userAgent = trimmed
		}
	}
}

func WithAdditionalHeaders(headers http.Header) Option {
	return func(c *APIClient) {
		for k, vals := range headers {
			for _, v := range vals {
				c.headers.Set(k, v)
			}
		}
	}
}

func NewAPIClient(baseURL, token string, httpClient *http.Client, opts ...Option) (*APIClient, error) {
	if httpClient == nil {
		transport := http.DefaultTransport
		if t, ok := transport.(*http.Transport); ok {
			clone := t.Clone()
			clone.MaxIdleConns = defaultMaxIdleConns
			clone.MaxIdleConnsPerHost = defaultMaxIdleConnsPerHost
			clone.MaxConnsPerHost = defaultMaxConnsPerHost
			clone.IdleConnTimeout = defaultIdleConnTimeout
			clone.ResponseHeaderTimeout = defaultResponseHeaderTimeout
			transport = clone
		}
		httpClient = &http.Client{
			Timeout: defaultRequestTimeout,
			Transport: &retryingTransport{
				next:        transport,
				maxAttempts: defaultRetryMaxAttempts,
				baseDelay:   defaultRetryBaseDelay,
				maxDelay:    defaultRetryMaxDelay,
			},
		}
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint: %w", err)
	}
	apiClient := &APIClient{
		BaseURL:          u,
		HTTP:             httpClient,
		token:            token,
		userAgent:        defaultUserAgent,
		headers:          make(http.Header),
		shared:           &clientShared{tokens: make(map[string]orgTokenEntry)},
		dashboardManager: "terraform",
	}
	for _, opt := range opts {
		opt(apiClient)
	}
	return apiClient, nil
}

func apiPath(segments ...string) string {
	path := "/api/v1"
	for _, segment := range segments {
		path += "/" + url.PathEscape(segment)
	}
	return path + "/"
}

type missingResourceIDError struct {
	method string
	route  string
}

func (e *missingResourceIDError) Error() string {
	return fmt.Sprintf("%s %s: the resource ID is missing. Import the resource, or remove it from state if it cannot be imported", e.method, e.route)
}

func validatePath(method, path string) error {
	// An empty ID segment would address a collection route instead of the
	// resource. Refuse it before any request, including a token exchange.
	if route, _, _ := strings.Cut(path, "?"); strings.Contains(route, "//") {
		return &missingResourceIDError{method: method, route: route}
	}
	return nil
}

// OpenAPI returns a generated OpenAPI client wired through this APIClient's
// authentication, organization-context token exchange, custom headers, path
// validation, secret redaction, and retry transport. Use DecodeOpenAPIResponse
// or CheckOpenAPIResponse to handle status checking, bounded error reading,
// secret redaction, and self-hosted minimum-release 404 classification.
func (c *APIClient) OpenAPI() *openapi.Client {
	cli, err := openapi.NewClient(c.openapiServer(), openapi.WithHTTPClient(&apiTransport{client: c}))
	if err != nil {
		panic(fmt.Sprintf("build OpenAPI client: %v", err))
	}
	return cli
}

func (c *APIClient) doRequest(ctx context.Context, build func(context.Context) (*http.Request, error), expectedStatus ...int) (*http.Response, error) {
	req, err := build(ctx)
	if err != nil {
		return nil, redactError(ctx, err)
	}
	return c.send(req, expectedStatus...)
}

func (c *APIClient) doJSON(ctx context.Context, method, path string, in, out any, expectedStatus ...int) error {
	var payload []byte
	if in != nil {
		var err error
		payload, err = json.Marshal(in)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
	}
	build := func(reqCtx context.Context) (*http.Request, error) {
		req, err := c.newRequest(reqCtx, method, path, nil)
		if err != nil {
			return nil, err
		}
		if payload != nil {
			req.Body = io.NopCloser(bytes.NewReader(payload))
			req.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(payload)), nil
			}
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	}
	resp, err := c.doRequest(ctx, build, expectedStatus...)
	if err != nil {
		return err
	}
	return decodeJSONResponse(resp, out)
}

func decodeJSONResponse(resp *http.Response, out any) error {
	defer drainResponse(resp)

	// A success with no body would leave out empty, and a list would then look
	// like an empty collection.
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	switch err := json.NewDecoder(resp.Body).Decode(out); {
	case errors.Is(err, io.EOF) && resp.StatusCode >= 200 && resp.StatusCode < 300:
		return fmt.Errorf("decode response: the server answered %d with an empty body", resp.StatusCode)
	case err != nil && !errors.Is(err, io.EOF):
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func (c *APIClient) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	reference, err := url.Parse(path)
	if err != nil {
		return nil, fmt.Errorf("parse request path: %w", err)
	}
	u := c.BaseURL.ResolveReference(reference)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	return req, nil
}

// send runs req through apiTransport (path validation, headers, auth, and
// org-context 401 refresh). The caller drains the response of a success. An
// unexpected status comes back with its response, already drained, as an
// *APIError with any context-attached secrets redacted.
func (c *APIClient) send(req *http.Request, expectedStatus ...int) (*http.Response, error) {
	ctx := req.Context()
	resp, err := (&apiTransport{client: c}).RoundTrip(req)
	if err != nil {
		var missingIDErr *missingResourceIDError
		var oauthErr *OAuthTokenError
		var unavailableErr *EndpointUnavailableError
		var exchangeErr *tokenExchangeError
		if errors.As(err, &missingIDErr) || errors.As(err, &oauthErr) || errors.As(err, &unavailableErr) || errors.As(err, &exchangeErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, redactError(ctx, err)
		}
		return nil, redactError(ctx, fmt.Errorf("execute request: %w", err))
	}
	if slices.Contains(expectedStatus, resp.StatusCode) {
		return resp, nil
	}

	defer drainResponse(resp)
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	msg := string(b)
	if len(b) == maxErrorBodySize {
		msg += truncatedSuffix
	}
	version := strings.TrimSpace(resp.Header.Get("Logfire-Version"))
	if !releaseVersionPattern.MatchString(version) {
		version = ""
	}
	return resp, redactError(ctx, &APIError{
		StatusCode:     resp.StatusCode,
		Message:        msg,
		BackendVersion: version,
	})
}

// NullableField helps send explicit nulls (to clear values) while still
// allowing us to omit fields for partial updates.
type NullableField[T any] struct {
	Value *T
	set   bool
}

func NullableFieldValue[T any](v T) NullableField[T] {
	return NullableField[T]{Value: &v, set: true}
}

func NullableFieldNull[T any]() NullableField[T] {
	return NullableField[T]{set: true}
}

func (n NullableField[T]) IsZero() bool {
	return !n.set
}

func (n NullableField[T]) MarshalJSON() ([]byte, error) {
	if !n.set || n.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*n.Value)
}
