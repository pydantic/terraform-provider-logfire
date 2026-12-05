// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/oapi-codegen/nullable"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

func testSmartRouting() GatewayEndpointRoutingInput {
	exposeDecision := false
	return GatewayEndpointRoutingInput{
		Strategy:       "smart",
		ExposeDecision: &exposeDecision,
		Groups: map[string]GatewayRoutingGroupInput{
			"main": {
				Targets: []GatewayRoutingTargetInput{{ProviderId: testClientProviderID}},
			},
		},
	}
}

func TestGatewayEndpointRoutingNeedsRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	extraRouting := `{"detail":[{"type":"extra_forbidden","loc":["body","routing"],"msg":"Extra inputs are not permitted"}]}`
	smartRouting := nullable.NewNullableWithValue(testSmartRouting())
	providers := []GatewayEndpointProviderInput{{ProviderId: testClientProviderID}}
	create := func(routing nullable.Nullable[GatewayEndpointRoutingInput]) func(*APIClient) error {
		return func(c *APIClient) error {
			_, err := c.CreateGatewayEndpoint(ctx, GatewayEndpointCreate{Slug: "default", Providers: providers, Routing: routing})
			return err
		}
	}
	replace := func(c *APIClient) error {
		_, err := c.ReplaceGatewayEndpoint(ctx, testClientEndpointID, GatewayEndpointReplace{Providers: providers, Routing: smartRouting})
		return err
	}
	for _, tc := range []struct {
		name   string
		call   func(*APIClient) error
		status int
		body   string
		// want is the route that the error names, or empty when the error must
		// stay the API error.
		want         string
		skipResponse bool
	}{
		{"replace on a release without the route", replace, http.StatusMethodNotAllowed, `{"detail":"Method Not Allowed"}`,
			"PUT /api/v1/gateway/endpoints/{endpoint_id}/", false},
		{"create with routing on a release without the field", create(smartRouting), http.StatusUnprocessableEntity, extraRouting,
			"POST /api/v1/gateway/endpoints/ with routing", false},
		{"create with routing in a problem detail", create(smartRouting), http.StatusUnprocessableEntity,
			`{"type":"about:blank","errors":[{"type":"extra_forbidden","loc":["body","routing"]}]}`,
			"POST /api/v1/gateway/endpoints/ with routing", true},
		{"create with an invalid policy", create(smartRouting), http.StatusUnprocessableEntity,
			`{"detail":[{"type":"value_error","loc":["body","routing","smart","default"],"msg":"Group 'x' is not defined."}]}`, "", false},
		{"create without routing", create(nil), http.StatusUnprocessableEntity, extraRouting, "", false},
		{"replace of a missing endpoint", replace, http.StatusNotFound, `{"detail":"Endpoint not found in this organization."}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var opts []openapitest.Option
			if tc.skipResponse {
				// RFC 9457 problem-detail 422 shape differs from FastAPI's HTTPValidationError schema.
				opts = append(opts, openapitest.SkipResponse(func(_ *http.Request, resp *http.Response) bool {
					return resp.StatusCode == http.StatusUnprocessableEntity
				}))
			}
			err := tc.call(versionedClient(t, tc.status, tc.body, "v2026-11-30.01", opts...))
			var unavailable *EndpointUnavailableError
			if tc.want == "" {
				if errors.As(err, &unavailable) || !hasStatus(err, tc.status) {
					t.Fatalf("expected the API error with status %d, got %v", tc.status, err)
				}
				return
			}
			if !errors.As(err, &unavailable) {
				t.Fatalf("expected EndpointUnavailableError, got %v", err)
			}
			for _, want := range []string{tc.want, GatewayEndpointRoutingMinimumRelease, "reports version v2026-11-30.01"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}

func TestGatewayEndpointRoutingBodies(t *testing.T) {
	t.Parallel()
	bodies := map[string]map[string]any{}
	c := newStubClient(t, func(req *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(req.Body)
		body := map[string]any{}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("%s body: %v", req.Method, err)
		}
		bodies[req.Method] = body
		status := http.StatusOK
		if req.Method == http.MethodPost {
			status = http.StatusCreated
		}
		return stubResponse(req, status, `{"id":"`+testClientEndpointID+`","slug":"default","description":null,"providers":[],"routing":null,"created_at":"2026-01-01T00:00:00Z"}`), nil
	})
	ctx := context.Background()
	providers := []GatewayEndpointProviderInput{{ProviderId: testClientProviderID}}
	if _, err := c.CreateGatewayEndpoint(ctx, GatewayEndpointCreate{Slug: "default", Providers: providers}); err != nil {
		t.Fatal(err)
	}
	if _, ok := bodies[http.MethodPost]["routing"]; ok {
		t.Error("a create without routing must leave the field out, so an older release accepts it")
	}
	if _, err := c.ReplaceGatewayEndpoint(ctx, testClientEndpointID, GatewayEndpointReplace{
		Description: nullable.NewNullNullable[string](),
		Providers:   providers,
		Routing:     nullable.NewNullNullable[GatewayEndpointRoutingInput](),
	}); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"description", "routing"} {
		if value, ok := bodies[http.MethodPut][field]; !ok || value != nil {
			t.Errorf("a replace must send %s = null to clear it, got %v", field, value)
		}
	}
	if _, err := c.ReplaceGatewayEndpoint(ctx, testClientEndpointID, GatewayEndpointReplace{
		Providers: providers,
		Routing:   nullable.NewNullableWithValue(testSmartRouting()),
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(bodies[http.MethodPut]["routing"])
	want := `{"expose_decision":false,"groups":{"main":{"targets":[{"provider_id":"` + testClientProviderID + `"}]}},"strategy":"smart"}`
	if string(got) != want {
		t.Errorf("routing body = %s, want %s", got, want)
	}
}
