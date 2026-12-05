// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

func TestIsGatewayPatternCheckUnavailable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "pattern check detail",
			err: &APIError{StatusCode: http.StatusServiceUnavailable,
				Message: `{"detail":"The pattern could not be checked right now. Try saving again shortly."}` + "\n"},
			want: true,
		},
		{
			name: "problem detail with more fields",
			err: fmt.Errorf("wrapped: %w", &APIError{StatusCode: http.StatusServiceUnavailable,
				Message: `{"type":"about:blank","status":503,"detail":"The pattern could not be checked right now. Try saving again shortly."}`}),
			want: true,
		},
		{
			name: "503 from a proxy",
			err:  &APIError{StatusCode: http.StatusServiceUnavailable, Message: "<html>Service Unavailable</html>"},
		},
		{
			name: "503 with another detail",
			err:  &APIError{StatusCode: http.StatusServiceUnavailable, Message: `{"detail":"Service temporarily unavailable."}`},
		},
		{
			name: "pattern check detail with another status",
			err: &APIError{StatusCode: http.StatusUnprocessableEntity,
				Message: `{"detail":"The pattern could not be checked right now. Try saving again shortly."}`},
		},
		{name: "not an API error", err: errors.New("connection refused")},
		{name: "no error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsGatewayPatternCheckUnavailable(tc.err); got != tc.want {
				t.Fatalf("IsGatewayPatternCheckUnavailable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// The retrying transport returns the pattern-check 503 at once, although it
// carries a Retry-After of 30 seconds. Every other 503 is retried as before.
func TestRetryingTransportPatternCheck(t *testing.T) {
	t.Parallel()
	const patternCheckBody = `{"detail":"The pattern could not be checked right now. Try saving again shortly."}`
	for _, tc := range []struct {
		name       string
		body       string
		retryAfter string
		wantCalls  int
	}{
		{name: "pattern check", body: patternCheckBody, retryAfter: "30", wantCalls: 1},
		{
			name:       "pattern check as problem detail",
			body:       `{"type":"about:blank","status":503,"detail":"The pattern could not be checked right now. Try saving again shortly."}`,
			retryAfter: "30", wantCalls: 1,
		},
		{name: "no body", body: "", retryAfter: "0", wantCalls: 3},
		{name: "no detail", body: "upstream connect error", retryAfter: "0", wantCalls: 3},
		{name: "other detail", body: `{"detail":"Service temporarily unavailable."}`, retryAfter: "0", wantCalls: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, err := NewAPIClient("https://example.com", "test", &http.Client{Transport: &retryingTransport{
				maxAttempts: 3,
				next: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls++
					resp := stubResponse(req, http.StatusServiceUnavailable, tc.body)
					resp.Header.Set("Retry-After", tc.retryAfter)
					return resp, nil
				})),
			}})
			if err != nil {
				t.Fatal(err)
			}
			// A retry after 30 seconds would end at this deadline, not at a quick 503.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err = c.ReplaceGatewayRegexGuardrail(ctx, testClientGuardrailID, GatewayRegexGuardrailWrite{
				Name:    "ssn",
				Pattern: `\d{3}-\d{2}-\d{4}`,
				Targets: []GatewayGuardrailTarget{{
					Target: GatewayGuardrailTargetScope{Type: "all"},
					Action: "observe",
				}},
			})
			if calls != tc.wantCalls {
				t.Fatalf("ReplaceGatewayRegexGuardrail attempts = %d, want %d (err %v)", calls, tc.wantCalls, err)
			}
			if got, want := IsGatewayPatternCheckUnavailable(err), tc.wantCalls == 1; got != want {
				t.Fatalf("IsGatewayPatternCheckUnavailable(%v) = %v, want %v", err, got, want)
			}
			if tc.body != "" && !strings.Contains(err.Error(), tc.body) {
				t.Fatalf("error %q does not keep the response body %q", err, tc.body)
			}
		})
	}

	t.Run("optimization rule skips pattern-check 503", func(t *testing.T) {
		t.Parallel()
		calls := 0
		c, err := NewAPIClient("https://example.com", "test", &http.Client{Transport: &retryingTransport{
			maxAttempts: 3,
			next: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				resp := stubResponse(req, http.StatusServiceUnavailable, patternCheckBody)
				resp.Header.Set("Retry-After", "30")
				return resp, nil
			})),
		}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err = c.ReplaceGatewayOptimizationRule(ctx, testClientRuleID, testOptimizationRuleReplace)
		if calls != 1 || !IsGatewayPatternCheckUnavailable(err) {
			t.Fatalf("calls=%d err=%v, want 1 call and pattern-check unavailable", calls, err)
		}
	})

	t.Run("unrelated route still retries 503", func(t *testing.T) {
		t.Parallel()
		calls := 0
		c, err := NewAPIClient("https://example.com", "test", &http.Client{Transport: &retryingTransport{
			maxAttempts: 3,
			next: openapitest.WrapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				resp := stubResponse(req, http.StatusServiceUnavailable, patternCheckBody)
				resp.Header.Set("Retry-After", "0")
				return resp, nil
			})),
		}})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.GetProject(context.Background(), testClientProjectID)
		if calls != 3 {
			t.Fatalf("GetProject attempts = %d, want 3", calls)
		}
	})
}
