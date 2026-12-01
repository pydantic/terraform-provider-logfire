// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"runtime"
	"testing"
	"time"
)

func TestNewRateLimiterUsesHourlyBurst(t *testing.T) {
	rl := newRateLimiter(50, 1000)

	if got, want := rl.perMinute.Burst(), 50; got != want {
		t.Fatalf("per-minute burst = %d; want %d", got, want)
	}
	if got, want := rl.perHour.Burst(), 1000; got != want {
		t.Fatalf("per-hour burst = %d; want %d", got, want)
	}
}

func TestRetryDelayHonorsRetryAfterHeader(t *testing.T) {
	resp := &http.Response{
		Header: http.Header{
			"Retry-After": []string{"3"},
		},
	}

	delay := retryDelay(resp, 500*time.Millisecond, 15*time.Second, 0)
	if delay != 3*time.Second {
		t.Fatalf("delay = %v; want 3s", delay)
	}
}

func TestRateLimiterIsPerHost(t *testing.T) {
	transport := &rateLimitedTransport{next: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	for _, u := range []string{"http://a.test/x", "http://A.TEST/y", "http://b.test/x"} {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := transport.RoundTrip(req); err != nil {
			t.Fatal(err)
		}
	}
	hostLimitersMu.Lock()
	defer hostLimitersMu.Unlock()
	if _, ok := hostLimiters["A.TEST"]; ok {
		t.Error("a host in another case got its own limiter")
	}
	if hostLimiters["a.test"] == nil || hostLimiters["a.test"] == hostLimiters["b.test"] {
		t.Fatalf("hosts must have separate limiters: %v", hostLimiters)
	}
}

func TestRateLimiterSeparatesOrganizationsAndCredentials(t *testing.T) {
	transport := &rateLimitedTransport{next: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return stubResponse(req, http.StatusOK, `[]`), nil
	})}
	newScopedClient := func(token string) *APIClient {
		t.Helper()
		c, err := NewAPIClient("https://shared-rl.test", token, &http.Client{Transport: transport})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	c1 := newScopedClient("key-org-1")
	c1Copy := newScopedClient("key-org-1")
	c2 := newScopedClient("key-org-2")
	for _, c := range []*APIClient{c1, c1Copy, c2} {
		if _, err := c.ListProjects(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	orgA := withRateLimitScope(t.Context(), "org:team-a")
	orgB := withRateLimitScope(t.Context(), "org:team-b")
	for _, ctx := range []context.Context{orgA, orgB} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://shared-rl.test/api/v1/projects/", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := transport.RoundTrip(req); err != nil {
			t.Fatal(err)
		}
	}

	hostLimitersMu.Lock()
	defer hostLimitersMu.Unlock()
	lim1 := hostLimiters["shared-rl.test\x00"+c1.tokenScope]
	lim1Copy := hostLimiters["shared-rl.test\x00"+c1Copy.tokenScope]
	lim2 := hostLimiters["shared-rl.test\x00"+c2.tokenScope]
	limOrgA := hostLimiters["shared-rl.test\x00org:team-a"]
	limOrgB := hostLimiters["shared-rl.test\x00org:team-b"]
	if lim1 == nil || lim1 != lim1Copy {
		t.Fatalf("identical credentials must share a limiter: %p vs %p", lim1, lim1Copy)
	}
	if lim2 == nil || lim1 == lim2 {
		t.Fatalf("distinct credentials must have separate limiters: %p vs %p", lim1, lim2)
	}
	if limOrgA == nil || limOrgB == nil || limOrgA == limOrgB {
		t.Fatalf("distinct organizations must have separate limiters: %p vs %p", limOrgA, limOrgB)
	}
}

// A provider embedded in a long-lived process can see many hosts, so a limiter must not
// leave goroutines behind.
func TestRateLimiterStartsNoGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	limiters := make([]*rateLimiter, 128)
	for i := range limiters {
		limiters[i] = newRateLimiter(defaultRequestsPerMinute, defaultRequestsPerHour)
	}
	if grown := runtime.NumGoroutine() - before; grown > 4 {
		t.Fatalf("128 limiters started %d goroutines", grown)
	}
	runtime.KeepAlive(limiters)
}
