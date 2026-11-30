// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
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
