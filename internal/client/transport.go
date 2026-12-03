// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRequestTimeout        = 90 * time.Second
	defaultRetryMaxAttempts      = 5
	maxRateLimitRetryWait        = defaultRequestTimeout
	defaultRetryBaseDelay        = 500 * time.Millisecond
	defaultRetryMaxDelay         = 15 * time.Second
	defaultMaxIdleConns          = 50
	defaultMaxIdleConnsPerHost   = 10
	defaultMaxConnsPerHost       = 10
	defaultIdleConnTimeout       = 90 * time.Second
	defaultResponseHeaderTimeout = 60 * time.Second
)

type retryingTransport struct {
	next        http.RoundTripper
	maxAttempts int
	baseDelay   time.Duration
	maxDelay    time.Duration
}

type idempotentRetryContextKey struct{}

// WithIdempotentRetry opts a POST request into automatic retries on transient
// 5xx/network errors. Non-POST methods (GET, PUT, PATCH, DELETE) retry by
// default; POST does not unless opted in here.
func WithIdempotentRetry(ctx context.Context) context.Context {
	return context.WithValue(ctx, idempotentRetryContextKey{}, true)
}

// retrySkipFunc reports whether a 5xx response should be returned immediately
// instead of retried by retryingTransport.
type retrySkipFunc func(*http.Response) bool

type retrySkipContextKey struct{}

func withRetrySkip(ctx context.Context, skip retrySkipFunc) context.Context {
	if skip == nil {
		return ctx
	}
	return context.WithValue(ctx, retrySkipContextKey{}, skip)
}

func (t *retryingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	attempts := t.maxAttempts
	if req.Method == http.MethodPost && ctx.Value(idempotentRetryContextKey{}) != true {
		attempts = 1
	}
	skipRetry, _ := ctx.Value(retrySkipContextKey{}).(retrySkipFunc)

	start := time.Now()
	for attempt, sent := 0, 0; ; sent++ {
		if sent > 0 {
			switch {
			case req.GetBody != nil:
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				req.Body = body
			case req.Body != nil:
				return nil, errors.New("cannot retry request with body: GetBody is nil")
			}
		}

		resp, err := t.next.RoundTrip(req)

		// The Logfire public API rate limit refuses a request before the route
		// runs, so the request had no effect. A retry is then safe for every
		// method, a create included. Other 429 responses do not carry this
		// header, and the provider cannot tell whether those requests ran.
		refused := err == nil && resp.StatusCode == http.StatusTooManyRequests &&
			resp.Header.Get("X-RateLimit-Resource") == "public_api"

		var delay time.Duration
		if refused {
			delay = max(retryDelay(resp, t.baseDelay, t.maxDelay, 0), t.baseDelay)
			// Add up to a quarter of delay, so concurrent requests that got the
			// same Retry-After do not retry together.
			if spread := int64(delay / 4); spread > 0 {
				delay += time.Duration(rand.Int64N(spread))
			}
			if !retryFitsBudget(ctx, start, delay) {
				return resp, nil
			}
		} else {
			var retry bool
			switch {
			case attempt >= attempts-1:
			case err != nil:
				var netErr net.Error
				var opErr *net.OpError
				retry = !errors.Is(err, context.Canceled) &&
					!errors.Is(err, context.DeadlineExceeded) &&
					ctx.Err() == nil &&
					(errors.As(err, &netErr) && netErr.Timeout() ||
						errors.As(err, &opErr))
			default:
				retry = resp.StatusCode == http.StatusTooManyRequests ||
					resp.StatusCode == http.StatusRequestTimeout ||
					(resp.StatusCode >= 500 && resp.StatusCode < 600 && (skipRetry == nil || !skipRetry(resp)))
			}
			if !retry {
				return resp, err
			}
			delay = retryDelay(resp, t.baseDelay, t.maxDelay, attempt)
			attempt++
		}

		if err == nil {
			drainResponse(resp)
		}
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
}

// apiTransport applies APIClient's path validation, default/custom headers,
// Bearer authentication, and self-hosted organization-context token exchange
// (including a single 401 refresh retry). It implements both http.RoundTripper
// and openapi.HttpRequestDoer so generated ClientWithResponses calls share the
// exact same transport pipeline as APIClient methods.
type apiTransport struct {
	client *APIClient
}

func (t *apiTransport) Do(req *http.Request) (*http.Response, error) {
	return t.RoundTrip(req)
}

func (t *apiTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c := t.client
	ctx := req.Context()
	if err := validatePath(req.Method, req.URL.EscapedPath()); err != nil {
		return nil, redactError(ctx, err)
	}

	// Buffer non-replayable bodies once so both retryingTransport (429/5xx) and
	// organization-context 401 token refresh can replay the exact payload.
	getBody := req.GetBody
	if req.Body != nil && req.Body != http.NoBody && getBody == nil {
		raw, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, redactError(ctx, err)
		}
		req = req.Clone(ctx)
		if len(raw) == 0 {
			req.Body = http.NoBody
			req.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
			req.ContentLength = 0
		} else {
			getBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(raw)), nil
			}
			req.Body = io.NopCloser(bytes.NewReader(raw))
			req.GetBody = getBody
			req.ContentLength = int64(len(raw))
		}
	}

	prepare := func(base *http.Request, body io.ReadCloser, bearer string) *http.Request {
		out := base.Clone(ctx)
		if out.Header == nil {
			out.Header = make(http.Header)
		}
		if body != nil {
			out.Body = body
		}
		out.Header.Set("Accept", "application/json")
		out.Header.Set("User-Agent", c.userAgent)
		for k, vals := range c.headers {
			for _, v := range vals {
				out.Header.Set(k, v)
			}
		}
		if bearer != "" {
			out.Header.Set("Authorization", "Bearer "+bearer)
		}
		return out
	}

	if req.URL.Path == tokenExchangePath {
		resp, err := c.HTTP.Do(prepare(req, nil, ""))
		return resp, redactError(ctx, err)
	}
	if c.organization == "" || strings.HasPrefix(req.URL.Path, instanceRoutePrefix) {
		resp, err := c.HTTP.Do(prepare(req, nil, c.token))
		return resp, redactError(ctx, err)
	}

	token, err := c.organizationContextToken(ctx, c.organization, "")
	if err != nil {
		return nil, redactError(ctx, err)
	}
	resp, err := c.HTTP.Do(prepare(req, nil, token))
	if err != nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, redactError(ctx, err)
	}

	drainResponse(resp)
	newToken, err := c.organizationContextToken(ctx, c.organization, token)
	if err != nil {
		return nil, redactError(ctx, err)
	}
	var retryBody io.ReadCloser
	if getBody != nil {
		retryBody, err = getBody()
		if err != nil {
			return nil, redactError(ctx, err)
		}
	}
	resp, err = c.HTTP.Do(prepare(req, retryBody, newToken))
	return resp, redactError(ctx, err)
}

// retryFitsBudget reports whether a wait of delay ends before the request
// deadline and inside maxRateLimitRetryWait from the first attempt. The second
// bound applies to a client without a timeout.
func retryFitsBudget(ctx context.Context, start time.Time, delay time.Duration) bool {
	end := time.Now().Add(delay)
	if deadline, ok := ctx.Deadline(); ok && !end.Before(deadline) {
		return false
	}
	return end.Sub(start) <= maxRateLimitRetryWait
}

func drainResponse(resp *http.Response) {
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func retryDelay(resp *http.Response, base, maxDelay time.Duration, attempt int) time.Duration {
	if base <= 0 {
		base = defaultRetryBaseDelay
	}
	if maxDelay <= 0 {
		maxDelay = defaultRetryMaxDelay
	}

	if resp != nil {
		ra := resp.Header.Get("Retry-After")
		if seconds, err := strconv.Atoi(ra); err == nil && seconds >= 0 {
			return time.Duration(seconds) * time.Second
		}
		if t, err := http.ParseTime(ra); err == nil {
			if delay := time.Until(t); delay > 0 {
				return delay
			}
		}
	}

	delay := min(base*time.Duration(1<<attempt), maxDelay)
	// Add jitter to avoid thundering herd on retries.
	return delay/2 + time.Duration(rand.Int64N(int64(delay/2)))
}
