// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	defaultRequestTimeout        = 90 * time.Second
	defaultRequestsPerMinute     = 50
	defaultRequestsPerHour       = 1000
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

var (
	// Logfire limits API requests per organization on each backend. Clients
	// share one limiter per (host, organization/credential scope), so calls to
	// one organization never spend another's quota while multiple clients
	// acting on the same organization still coordinate.
	hostLimiters   = map[string]*rateLimiter{}
	hostLimitersMu sync.Mutex
)

type rateLimitScopeContextKey struct{}

func withRateLimitScope(ctx context.Context, scope string) context.Context {
	if scope == "" {
		return ctx
	}
	return context.WithValue(ctx, rateLimitScopeContextKey{}, scope)
}

type rateLimitedTransport struct {
	next http.RoundTripper
}

func (t *rateLimitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	key := strings.ToLower(req.URL.Host)
	if scope, _ := req.Context().Value(rateLimitScopeContextKey{}).(string); scope != "" {
		key += "\x00" + scope
	}
	hostLimitersMu.Lock()
	limiter := hostLimiters[key]
	if limiter == nil {
		limiter = newRateLimiter(defaultRequestsPerMinute, defaultRequestsPerHour)
		hostLimiters[key] = limiter
	}
	hostLimitersMu.Unlock()
	if err := limiter.Wait(req.Context()); err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req)
}

type retryingTransport struct {
	next        http.RoundTripper
	maxAttempts int
	baseDelay   time.Duration
	maxDelay    time.Duration
}

type disableAutomaticRetriesContextKey struct{}

func disableAutomaticRetries(ctx context.Context) context.Context {
	return context.WithValue(ctx, disableAutomaticRetriesContextKey{}, true)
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
	if ctx.Value(disableAutomaticRetriesContextKey{}) == true {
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

// rateLimiter holds a per-minute and a per-hour token bucket. Both start full.
// They refill on demand, so a limiter starts no goroutine and needs no cleanup.
type rateLimiter struct {
	perMinute *rate.Limiter
	perHour   *rate.Limiter
}

func newRateLimiter(requestsPerMinute, requestsPerHour int) *rateLimiter {
	bucket := func(window time.Duration, n int) *rate.Limiter {
		return rate.NewLimiter(rate.Every(window/time.Duration(n)), n)
	}
	return &rateLimiter{
		perMinute: bucket(time.Minute, requestsPerMinute),
		perHour:   bucket(time.Hour, requestsPerHour),
	}
}

func (l *rateLimiter) Wait(ctx context.Context) error {
	if err := l.perMinute.Wait(ctx); err != nil {
		return err
	}
	return l.perHour.Wait(ctx)
}
