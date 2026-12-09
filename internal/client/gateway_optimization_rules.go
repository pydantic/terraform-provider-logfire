// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// gatewayOptimizationRulesPath is the rule collection route. It has no 404 of
// its own, so a 404 from it means the instance predates the optimization rules
// API.
const gatewayOptimizationRulesPath = "/api/v1/gateway/optimization-rules/"

const gatewayOptimizationRulesMinimumRelease = "v2026-11-27.01"

// replaceBusyAttempts bounds the PUT attempts when Logfire answers that the
// rule changed while it saved the request.
const replaceBusyAttempts = 3

type (
	GatewayOptimizationAction      = openapi.GatewayOptimizationAction
	GatewayOptimizationCategory    = openapi.GatewayOptimizationCategory
	GatewayOptimizationFailureMode = openapi.GatewayOptimizationFailureMode
	GatewayOptimizationMessageRole = openapi.GatewayOptimizationMessageRole
	GatewayOptimizationTargetInput = openapi.PublicGatewayOptimizationTargetInput
	GatewayOptimizationTargetRead  = openapi.PublicGatewayOptimizationTargetRead
	GatewayOptimizationRuleCreate  = openapi.PublicGatewayOptimizationRuleCreate
	GatewayOptimizationRuleReplace = openapi.PublicGatewayOptimizationRuleReplace
	GatewayOptimizationRuleRead    = openapi.PublicGatewayOptimizationRuleRead
	GatewayOptimizationRulesPage   = openapi.PublicGatewayOptimizationRulesPage
)

// CreateGatewayOptimizationRule sends one create attempt because POST is not
// idempotent.
func (c *APIClient) CreateGatewayOptimizationRule(ctx context.Context, in GatewayOptimizationRuleCreate) (*GatewayOptimizationRuleRead, error) {
	out, err := createOpenAPI[GatewayOptimizationRuleRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayOptimizationRuleV1GatewayOptimizationRulesPostRequest(server, in)
	}, http.StatusCreated)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPost,
			gatewayOptimizationRulesPath, gatewayOptimizationRulesMinimumRelease, "")
	}
	return out, nil
}

// GetGatewayOptimizationRule reads a rule of the authenticated organization.
func (c *APIClient) GetGatewayOptimizationRule(ctx context.Context, id string) (*GatewayOptimizationRuleRead, error) {
	return callOpenAPI[GatewayOptimizationRuleRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayOptimizationRuleV1GatewayOptimizationRulesRuleIdGetRequest(server, id)
	})
}

// FindGatewayOptimizationRuleByName returns the organization's rule with the
// given name. The list filters by the exact name, and a name is unique in an
// organization.
func (c *APIClient) FindGatewayOptimizationRuleByName(ctx context.Context, name string) (*GatewayOptimizationRuleRead, error) {
	limit := int64(1)
	params := &openapi.ListGatewayOptimizationRulesV1GatewayOptimizationRulesGetParams{
		Name:  &name,
		Limit: &limit,
	}
	return findOneOpenAPI(
		ctx, c,
		gatewayOptimizationRulesPath, gatewayOptimizationRulesMinimumRelease,
		fmt.Sprintf("Gateway optimization rule named %q not found in the credential's organization", name),
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayOptimizationRulesV1GatewayOptimizationRulesGetRequest(server, params)
		},
		func(p *GatewayOptimizationRulesPage) []GatewayOptimizationRuleRead { return p.Rules },
	)
}

// ReplaceGatewayOptimizationRule stores the complete desired state of a rule,
// including its targets. Logfire answers 409 with a Retry-After header when a
// concurrent write changed the rule during the save. The same request then
// succeeds, so the client waits and sends it again, a bounded number of times.
// The other 409 answers carry no Retry-After header, and the client does not
// retry them.
func (c *APIClient) ReplaceGatewayOptimizationRule(ctx context.Context, id string, in GatewayOptimizationRuleReplace) (*GatewayOptimizationRuleRead, error) {
	ctx = withRetrySkip(ctx, isGatewayPatternCheckResponse)
	for attempt := 1; ; attempt++ {
		var out GatewayOptimizationRuleRead
		resp, err := c.runOpenAPI(ctx, func(server string) (*http.Request, error) {
			return openapi.NewReplaceGatewayOptimizationRuleV1GatewayOptimizationRulesRuleIdPutRequest(server, id, in)
		}, &out, http.StatusOK)
		if err == nil {
			return &out, nil
		}
		delay, busy := busyRetryAfter(resp, err)
		if !busy || attempt >= replaceBusyAttempts {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// maxBusyRetryWait is the longest wait before the client sends a busy update again.
const maxBusyRetryWait = 5 * time.Second

// busyRetryAfter returns the wait of a 409 that says the resource is busy.
// Such an answer carries a Retry-After header in seconds. The wait is at most
// maxBusyRetryWait.
func busyRetryAfter(resp *http.Response, err error) (time.Duration, bool) {
	if !IsConflictError(err) || resp == nil {
		return 0, false
	}
	seconds, parseErr := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("Retry-After")), 10, 64)
	if parseErr != nil || seconds < 0 {
		return 0, false
	}
	// The cap comes before the multiplication, so a large value cannot overflow.
	if seconds >= int64(maxBusyRetryWait/time.Second) {
		return maxBusyRetryWait, true
	}
	return time.Duration(seconds) * time.Second, true
}

// DeleteGatewayOptimizationRule idempotently deletes a rule and its targets.
func (c *APIClient) DeleteGatewayOptimizationRule(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayOptimizationRuleV1GatewayOptimizationRulesRuleIdDeleteRequest(server, id)
	})
}

// WithGatewayPatternRetryPolicy returns a derived client whose PUT requests
// skip generic 503 retries for Gateway pattern-check-unavailable responses and
// perform bounded retries on 409 responses carrying a Retry-After header.
func (c *APIClient) WithGatewayPatternRetryPolicy() *APIClient {
	derived := *c
	httpCopy := *c.HTTP
	base := httpCopy.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	httpCopy.Transport = &gatewayPatternTransport{base: base}
	derived.HTTP = &httpCopy
	return &derived
}

type gatewayPatternTransport struct {
	base http.RoundTripper
}

func (t *gatewayPatternTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPut {
		return t.base.RoundTrip(req)
	}
	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	for attempt := 1; ; attempt++ {
		cloned := req.Clone(withRetrySkip(req.Context(), isGatewayPatternCheckResponse))
		if bodyBytes != nil {
			cloned.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			cloned.ContentLength = int64(len(bodyBytes))
		}
		resp, err := t.base.RoundTrip(cloned)
		if err != nil || resp.StatusCode != http.StatusConflict || attempt >= replaceBusyAttempts {
			return resp, err
		}
		seconds, ok := parseRetryAfterSeconds(resp)
		if !ok {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		var delay time.Duration
		if seconds >= int64(maxBusyRetryWait/time.Second) {
			delay = maxBusyRetryWait
		} else {
			delay = time.Duration(seconds) * time.Second
		}
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(delay):
		}
	}
}

func parseRetryAfterSeconds(resp *http.Response) (int64, bool) {
	seconds, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("Retry-After")), 10, 64)
	if err != nil || seconds < 0 {
		return 0, false
	}
	return seconds, true
}
