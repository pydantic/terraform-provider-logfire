// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

// Package client provides the HTTP client and Logfire domain types.
package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	tokenScope       string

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

	// baseExchangeScopes is set once the token endpoint has refused the
	// project-bound delegation scopes (Logfire releases before v2026-11-27.01),
	// so later exchanges skip straight to organizationContextScopes and do not
	// spend extra rate-limit quota.
	baseExchangeScopes atomic.Bool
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
				next:        &rateLimitedTransport{next: transport},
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
	tokenScope := ""
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		tokenScope = "tok:" + hex.EncodeToString(sum[:8])
	}
	apiClient := &APIClient{
		BaseURL:          u,
		HTTP:             httpClient,
		token:            token,
		tokenScope:       tokenScope,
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

func validatePath(method, path string) error {
	// An empty ID segment would address a collection route instead of the
	// resource. Refuse it before any request, including a token exchange.
	if route, _, _ := strings.Cut(path, "?"); strings.Contains(route, "//") {
		return fmt.Errorf("%s %s: the resource ID is missing. Import the resource, or remove it from state if it cannot be imported", method, route)
	}
	return nil
}

func (c *APIClient) doRequest(ctx context.Context, build func(context.Context) (*http.Request, error), expectedStatus ...int) (*http.Response, error) {
	req, err := build(ctx)
	if err != nil {
		return nil, err
	}
	if err := validatePath(req.Method, req.URL.EscapedPath()); err != nil {
		return nil, err
	}
	if c.organization == "" || strings.HasPrefix(req.URL.Path, instanceRoutePrefix) {
		ctx = withRateLimitScope(ctx, c.tokenScope)
		req = req.WithContext(ctx)
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		return c.send(req, expectedStatus...)
	}
	return c.withOrganizationContextRequest(ctx, c.organization, req, build, expectedStatus...)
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

// send adds the client's headers to req and runs it. The caller drains the
// response of a success. An unexpected status comes back with its response,
// already drained, as an *APIError.
func (c *APIClient) send(req *http.Request, expectedStatus ...int) (*http.Response, error) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	for k, vals := range c.headers {
		for _, v := range vals {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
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
	return resp, &APIError{
		StatusCode:     resp.StatusCode,
		Message:        msg,
		BackendVersion: version,
	}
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
