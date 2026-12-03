// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

const busyRuleBody = `{"detail":"The optimization rule changed while this request saved it. Send the request again."}`

// busyRuleClient answers each PUT with the next status. A 409 carries
// retryAfter as its Retry-After header when retryAfter is set.
func busyRuleClient(t *testing.T, retryAfter string, statuses ...int) (*APIClient, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		requireRequest(t, req, http.MethodPut, "/api/v1/gateway/optimization-rules/rule-1/")
		status := statuses[min(int(calls.Add(1))-1, len(statuses)-1)]
		if status == http.StatusOK {
			return stubResponse(req, status, `{"id":"rule-1","name":"Concise"}`), nil
		}
		resp := stubResponse(req, status, busyRuleBody)
		if retryAfter != "" {
			resp.Header.Set("Retry-After", retryAfter)
		}
		return resp, nil
	})
	return c, &calls
}

func TestReplaceGatewayOptimizationRuleRetriesBusyConflict(t *testing.T) {
	t.Parallel()
	c, calls := busyRuleClient(t, "0", http.StatusConflict, http.StatusOK)
	out, err := c.ReplaceGatewayOptimizationRule(context.Background(), "rule-1", GatewayOptimizationRuleReplace{Name: "Concise"})
	if err != nil {
		t.Fatalf("a busy 409 followed by a 200 must succeed, got %v", err)
	}
	if out.Id != "rule-1" || calls.Load() != 2 {
		t.Fatalf("out=%v calls=%d, want rule-1 after 2 calls", out, calls.Load())
	}
}

func TestReplaceGatewayOptimizationRuleStopsAfterBusyAttempts(t *testing.T) {
	t.Parallel()
	c, calls := busyRuleClient(t, "0", http.StatusConflict)
	_, err := c.ReplaceGatewayOptimizationRule(context.Background(), "rule-1", GatewayOptimizationRuleReplace{Name: "Concise"})
	if !IsConflictError(err) || calls.Load() != replaceBusyAttempts {
		t.Fatalf("err=%v calls=%d, want a 409 after %d calls", err, calls.Load(), replaceBusyAttempts)
	}
}

func TestReplaceGatewayOptimizationRuleKeepsOtherConflicts(t *testing.T) {
	t.Parallel()
	c, calls := busyRuleClient(t, "", http.StatusConflict, http.StatusOK)
	_, err := c.ReplaceGatewayOptimizationRule(context.Background(), "rule-1", GatewayOptimizationRuleReplace{Name: "Concise"})
	if !IsConflictError(err) || calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d, want one 409 without a retry", err, calls.Load())
	}
}

func TestBusyRetryAfter(t *testing.T) {
	t.Parallel()
	conflict := &APIError{StatusCode: http.StatusConflict}
	for _, tc := range []struct {
		header string
		want   time.Duration
		busy   bool
	}{
		{header: "1", want: time.Second, busy: true},
		{header: " 2 ", want: 2 * time.Second, busy: true},
		{header: "5", want: maxBusyRetryWait, busy: true},
		{header: "3600", want: maxBusyRetryWait, busy: true},
		// time.Duration(seconds) * time.Second overflows to a negative wait for this value.
		{header: "9223372036854775807", want: maxBusyRetryWait, busy: true},
		{header: "-1"},
		{header: "99999999999999999999"},
		{header: "Wed, 21 Oct 2026 07:28:00 GMT"},
		{header: ""},
	} {
		t.Run(tc.header, func(t *testing.T) {
			t.Parallel()
			resp := &http.Response{Header: http.Header{"Retry-After": []string{tc.header}}}
			got, busy := busyRetryAfter(resp, conflict)
			if got != tc.want || busy != tc.busy {
				t.Fatalf("busyRetryAfter(%q) = %v, %v, want %v, %v", tc.header, got, busy, tc.want, tc.busy)
			}
		})
	}
	if _, busy := busyRetryAfter(&http.Response{Header: http.Header{"Retry-After": []string{"1"}}},
		&APIError{StatusCode: http.StatusServiceUnavailable}); busy {
		t.Fatal("only a 409 is a busy answer")
	}
}
