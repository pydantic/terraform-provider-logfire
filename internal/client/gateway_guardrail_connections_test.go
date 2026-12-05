// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

// An upstream error body that repeats the token where the client cuts the body
// must not show the first part of the token.
func TestGatewayGuardrailConnectionErrorHidesCutToken(t *testing.T) {
	const token = "synthetic-presidio-token"
	for _, kept := range []int{1, len(token) / 2, len(token) - 1, len(token)} {
		server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			prefix := strings.Repeat("x", maxErrorBodySize-kept)
			_, _ = w.Write([]byte(prefix + token + " and more"))
		}), openapitest.SkipResponse(func(_ *http.Request, resp *http.Response) bool {
			// Intentionally returns a raw oversized non-JSON 422 body to test truncation-boundary redaction.
			return resp.StatusCode == http.StatusUnprocessableEntity
		}))
		c, err := NewAPIClient(server.URL, "test-token", server.Client())
		if err != nil {
			t.Fatal(err)
		}
		secret := token
		_, err = c.CreateGatewayGuardrailConnection(t.Context(), GatewayGuardrailConnectionCreate{
			Name: "presidio", Provider: "presidio", BaseURL: "https://presidio.example.com",
			Auth: GatewayGuardrailConnectionAuth{Type: "bearer", Token: &secret}, TimeoutMS: 2000,
		})
		message := err.Error()
		if !strings.HasSuffix(message, "x<redacted>"+truncatedSuffix) {
			t.Fatalf("kept %d bytes of the token: error ends %q", kept, message[len(message)-60:])
		}
	}
}

func TestRedactSecrets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		secret string
		body   string
		cut    bool
		want   string
	}{
		{
			// Python writes `&` as is and Go writes it as \u0026, so only the
			// unescaped JSON form matches the body.
			name: "JSON form without HTML escaping", secret: `foo"bar&baz`,
			body: `{"detail":"Bearer foo\"bar&baz"}`, want: `{"detail":"Bearer <redacted>"}`,
		},
		{
			name: "JSON form with HTML escaping", secret: `foo"bar&baz`,
			body: `{"detail":"Bearer foo\"bar\u0026baz"}`, want: `{"detail":"Bearer <redacted>"}`,
		},
		{
			name: "raw form", secret: `foo"bar&baz`,
			body: `Bearer foo"bar&baz rejected`, want: `Bearer <redacted> rejected`,
		},
		{
			name: "secret ends in a quote", secret: `tok"`,
			body: `{"detail":"Bearer tok\" rejected"}`, want: `{"detail":"Bearer <redacted> rejected"}`,
		},
		{
			// The escaped form is \", so a backslash alone stays in the body.
			name: "secret is a quote", secret: `"`,
			body: `path C:\dir, token \"`, want: `path C:\dir, token <redacted>`,
		},
		{
			// The raw form "fo also ends the body, but the longer escaped form \"fo
			// wins, so no backslash stays in front of the marker.
			name: "secret starts with a quote, cut in the escaped form", secret: `"foo`,
			body: `{"detail":"Bearer \"fo`, cut: true, want: `{"detail":"Bearer <redacted>`,
		},
		{
			name: "secret starts with >, cut in the raw form", secret: `>abc`,
			body: `Bearer >ab`, cut: true, want: `Bearer <redacted>`,
		},
		{
			name: "secret starts with >, cut after the whole secret", secret: `>abc`,
			body: `Bearer >abc`, cut: true, want: `Bearer <redacted>`,
		},
		{
			name: "secret starts with >, cut in the HTML-escaped form", secret: `>abc`,
			body: `Bearer \u003ea`, cut: true, want: `Bearer <redacted>`,
		},
		{
			name: "cut body that does not end in the secret", secret: "synthetic-token",
			body: "Bearer synthetic-token, then more text", cut: true, want: "Bearer <redacted>, then more text",
		},
		{
			name: "cut body that ends in the first byte of the secret", secret: "synthetic-token",
			body: "Bearer s", cut: true, want: "Bearer <redacted>",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			message := tc.body
			want := tc.want
			if tc.cut {
				message += truncatedSuffix
				want += truncatedSuffix
			}
			secret := tc.secret
			err := redactSecrets(&APIError{StatusCode: http.StatusUnprocessableEntity, Message: message}, &secret)
			var apiError *APIError
			if !errors.As(err, &apiError) || apiError.Message != want {
				t.Fatalf("redacted message = %q, want %q", err, want)
			}
		})
	}
}
