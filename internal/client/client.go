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

func (c *APIClient) doJSON(ctx context.Context, method, path string, in, out any, expectedStatus ...int) (*http.Response, error) {
	// An empty ID segment would address a collection route instead of the
	// resource. Refuse it before any request, including a token exchange.
	if route, _, _ := strings.Cut(path, "?"); strings.Contains(route, "//") {
		return nil, fmt.Errorf("%s %s: the resource ID is missing. Import the resource, or remove it from state if it cannot be imported", method, route)
	}
	if c.organization == "" || strings.HasPrefix(path, instanceRoutePrefix) {
		ctx = withRateLimitScope(ctx, c.tokenScope)
		return c.doJSONAuthorized(ctx, c.token, method, path, in, out, expectedStatus...)
	}
	return c.withOrganizationContext(ctx, c.organization, method, path, in, out, expectedStatus...)
}

// doJSONAuthorized is doJSON with an explicit bearer token, for calls made with
// a short-lived exchanged credential instead of the configured provider token.
func (c *APIClient) doJSONAuthorized(ctx context.Context, bearer, method, path string, in, out any, expectedStatus ...int) (*http.Response, error) {
	req, err := c.newRequest(ctx, method, path, nil)
	if err != nil {
		return nil, err
	}
	if in != nil {
		payload, err := json.Marshal(in)
		if err != nil {
			return nil, fmt.Errorf("marshal request body: %w", err)
		}
		req.Body = io.NopCloser(bytes.NewReader(payload))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(payload)), nil
		}
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := c.send(req, expectedStatus...)
	if err != nil {
		return resp, err
	}
	defer drainResponse(resp)

	// A success with no body would leave out empty, and a list would then look
	// like an empty collection.
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return resp, nil
	}
	switch err := json.NewDecoder(resp.Body).Decode(out); {
	case errors.Is(err, io.EOF) && resp.StatusCode >= 200 && resp.StatusCode < 300:
		return resp, fmt.Errorf("decode response: the server answered %d with an empty body", resp.StatusCode)
	case err != nil && !errors.Is(err, io.EOF):
		return resp, fmt.Errorf("decode response: %w", err)
	}
	return resp, nil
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

func request[T any](ctx context.Context, c *APIClient, method, path string, in any) (*T, error) {
	out := new(T)
	if _, err := c.doJSON(ctx, method, path, in, out, http.StatusOK); err != nil {
		return nil, err
	}
	return out, nil
}

// create sends a POST that is not idempotent, so a retry could create a second
// resource.
func create[T any](ctx context.Context, c *APIClient, path string, in any, expectedStatus ...int) (*T, error) {
	out := new(T)
	ctx = disableAutomaticRetries(ctx)
	if _, err := c.doJSON(ctx, http.MethodPost, path, in, out, expectedStatus...); err != nil {
		return nil, err
	}
	return out, nil
}

func list[T any](ctx context.Context, c *APIClient, path string) ([]T, error) {
	out, err := request[[]T](ctx, c, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return *out, nil
}

func (c *APIClient) remove(ctx context.Context, path string) error {
	_, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil, http.StatusNoContent)
	return err
}

type cursorPage[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

// pagePath returns the route of the page after cursor, which is empty for the
// first page.
func pagePath(base, cursor string) string {
	query := url.Values{"limit": []string{"100"}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	return base + "?" + query.Encode()
}

// listCursorPages follows keyset-paginated responses of shape P until the
// server stops returning a new non-empty cursor.
func listCursorPages[P any, T any](ctx context.Context, c *APIClient, base string, extract func(*P) ([]T, *string)) ([]T, error) {
	var all []T
	cursor := ""
	for {
		var page P
		_, err := c.doJSON(ctx, http.MethodGet, pagePath(base, cursor), nil, &page, http.StatusOK)
		if err != nil {
			return nil, err
		}
		items, next := extract(&page)
		all = append(all, items...)
		if next == nil || *next == "" || *next == cursor {
			return all, nil
		}
		cursor = *next
	}
}

func listPages[T any](ctx context.Context, c *APIClient, base string) ([]T, error) {
	return listCursorPages[cursorPage[T]](ctx, c, base, func(p *cursorPage[T]) ([]T, *string) {
		return p.Data, p.NextCursor
	})
}

// findByQuery fetches the first item of a collection filtered by an
// organization-unique query parameter (such as "slug" or "name"). Collection
// routes have no 404 of their own, so a 404 is translated into an
// EndpointUnavailableError for minimumRelease.
func findByQuery[P any, T any](
	ctx context.Context,
	c *APIClient,
	collection, param, value, minimumRelease, notFoundMessage string,
	items func(*P) []T,
) (*T, error) {
	query := url.Values{param: []string{value}, "limit": []string{"1"}}
	page, err := request[P](ctx, c, http.MethodGet, collection+"?"+query.Encode(), nil)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodGet, collection, minimumRelease, "")
	}
	found := items(page)
	if len(found) == 0 {
		return nil, &APIError{
			StatusCode: http.StatusNotFound,
			Message:    notFoundMessage,
		}
	}
	return &found[0], nil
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
