// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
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

// GatewayOptimizationTarget selects the Gateway requests that an optimization
// rule applies to. A nil pattern or agent name matches every request on the
// endpoint.
type GatewayOptimizationTarget struct {
	EndpointSlug        string  `json:"endpoint_slug"`
	ModelPattern        *string `json:"model_pattern"`
	AgentName           *string `json:"agent_name"`
	SystemPromptPattern *string `json:"system_prompt_pattern"`
}

// GatewayOptimizationRuleWrite is the complete desired state of a rule. Create
// and replace send the same body.
type GatewayOptimizationRuleWrite struct {
	Name           string                      `json:"name"`
	Description    *string                     `json:"description"`
	Category       string                      `json:"category"`
	Instruction    string                      `json:"instruction"`
	MessageRole    string                      `json:"message_role"`
	TriggerPattern *string                     `json:"trigger_pattern"`
	Priority       int64                       `json:"priority"`
	FailureMode    string                      `json:"failure_mode"`
	Action         string                      `json:"action"`
	Enabled        bool                        `json:"enabled"`
	Targets        []GatewayOptimizationTarget `json:"targets"`
}

// GatewayOptimizationRuleRead is the public optimization rule representation.
type GatewayOptimizationRuleRead struct {
	ID             string                      `json:"id"`
	Name           string                      `json:"name"`
	Description    *string                     `json:"description"`
	Category       string                      `json:"category"`
	Instruction    string                      `json:"instruction"`
	MessageRole    string                      `json:"message_role"`
	TriggerPattern *string                     `json:"trigger_pattern"`
	Priority       int64                       `json:"priority"`
	FailureMode    string                      `json:"failure_mode"`
	Action         string                      `json:"action"`
	Enabled        bool                        `json:"enabled"`
	Source         string                      `json:"source"`
	TemplateSlug   *string                     `json:"template_slug"`
	Targets        []GatewayOptimizationTarget `json:"targets"`
	CreatedAt      string                      `json:"created_at"`
	UpdatedAt      string                      `json:"updated_at"`
}

// GatewayOptimizationRulesPage is one page of the keyset-paginated rule list.
type GatewayOptimizationRulesPage struct {
	Rules      []GatewayOptimizationRuleRead `json:"rules"`
	NextCursor *string                       `json:"next_cursor"`
}

func gatewayOptimizationTargetsToOpenAPI(targets []GatewayOptimizationTarget) []openapi.PublicGatewayOptimizationTargetInput {
	if targets == nil {
		return nil
	}
	out := make([]openapi.PublicGatewayOptimizationTargetInput, len(targets))
	for i, t := range targets {
		out[i] = openapi.PublicGatewayOptimizationTargetInput{
			EndpointSlug:        t.EndpointSlug,
			ModelPattern:        nullableFromClearedPtr(t.ModelPattern, identity[string]),
			AgentName:           nullableFromClearedPtr(t.AgentName, identity[string]),
			SystemPromptPattern: nullableFromClearedPtr(t.SystemPromptPattern, identity[string]),
		}
	}
	return out
}

func gatewayOptimizationRuleReadFromOpenAPI(r openapi.PublicGatewayOptimizationRuleRead) GatewayOptimizationRuleRead {
	var targets []GatewayOptimizationTarget
	if r.Targets != nil {
		targets = make([]GatewayOptimizationTarget, len(r.Targets))
		for i, t := range r.Targets {
			targets[i] = GatewayOptimizationTarget{
				EndpointSlug:        t.EndpointSlug,
				ModelPattern:        nullablePtr(t.ModelPattern),
				AgentName:           nullablePtr(t.AgentName),
				SystemPromptPattern: nullablePtr(t.SystemPromptPattern),
			}
		}
	}
	return GatewayOptimizationRuleRead{
		ID:             r.Id,
		Name:           r.Name,
		Description:    nullablePtr(r.Description),
		Category:       string(r.Category),
		Instruction:    r.Instruction,
		MessageRole:    string(r.MessageRole),
		TriggerPattern: nullablePtr(r.TriggerPattern),
		Priority:       int64(r.Priority),
		FailureMode:    string(r.FailureMode),
		Action:         string(r.Action),
		Enabled:        r.Enabled,
		Source:         string(r.Source),
		TemplateSlug:   nullablePtr(r.TemplateSlug),
		Targets:        targets,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}
}

// CreateGatewayOptimizationRule sends one create attempt because POST is not
// idempotent.
func (c *APIClient) CreateGatewayOptimizationRule(ctx context.Context, in GatewayOptimizationRuleWrite) (*GatewayOptimizationRuleRead, error) {
	action := openapi.GatewayOptimizationAction(in.Action)
	enabled := in.Enabled
	failureMode := openapi.GatewayOptimizationFailureMode(in.FailureMode)
	messageRole := openapi.GatewayOptimizationMessageRole(in.MessageRole)
	priority := int(in.Priority)
	targets := gatewayOptimizationTargetsToOpenAPI(in.Targets)
	body := openapi.PublicGatewayOptimizationRuleCreate{
		Name:           in.Name,
		Description:    nullableFromClearedPtr(in.Description, identity[string]),
		Category:       openapi.GatewayOptimizationCategory(in.Category),
		Instruction:    in.Instruction,
		MessageRole:    &messageRole,
		TriggerPattern: nullableFromClearedPtr(in.TriggerPattern, identity[string]),
		Priority:       &priority,
		FailureMode:    &failureMode,
		Action:         &action,
		Enabled:        &enabled,
		Targets:        &targets,
	}
	out, err := createOpenAPI[openapi.PublicGatewayOptimizationRuleRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayOptimizationRuleV1GatewayOptimizationRulesPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPost,
			gatewayOptimizationRulesPath, gatewayOptimizationRulesMinimumRelease, "")
	}
	read := gatewayOptimizationRuleReadFromOpenAPI(*out)
	return &read, nil
}

// GetGatewayOptimizationRule reads a rule of the authenticated organization.
func (c *APIClient) GetGatewayOptimizationRule(ctx context.Context, id string) (*GatewayOptimizationRuleRead, error) {
	out, err := callOpenAPI[openapi.PublicGatewayOptimizationRuleRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayOptimizationRuleV1GatewayOptimizationRulesRuleIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read := gatewayOptimizationRuleReadFromOpenAPI(*out)
	return &read, nil
}

// FindGatewayOptimizationRuleByName returns the organization's rule with the
// given name. The list filters by the exact name, and a name is unique in an
// organization.
func (c *APIClient) FindGatewayOptimizationRuleByName(ctx context.Context, name string) (*GatewayOptimizationRuleRead, error) {
	limit := 1
	params := &openapi.ListGatewayOptimizationRulesV1GatewayOptimizationRulesGetParams{
		Name:  &name,
		Limit: &limit,
	}
	out, err := findOneOpenAPI(
		ctx, c,
		gatewayOptimizationRulesPath, gatewayOptimizationRulesMinimumRelease,
		fmt.Sprintf("Gateway optimization rule named %q not found in the credential's organization", name),
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayOptimizationRulesV1GatewayOptimizationRulesGetRequest(server, params)
		},
		func(p *openapi.PublicGatewayOptimizationRulesPage) []openapi.PublicGatewayOptimizationRuleRead {
			return p.Rules
		},
	)
	if err != nil {
		return nil, err
	}
	read := gatewayOptimizationRuleReadFromOpenAPI(*out)
	return &read, nil
}

// ReplaceGatewayOptimizationRule stores the complete desired state of a rule,
// including its targets. Logfire answers 409 with a Retry-After header when a
// concurrent write changed the rule during the save. The same request then
// succeeds, so the client waits and sends it again, a bounded number of times.
// The other 409 answers carry no Retry-After header, and the client does not
// retry them.
func (c *APIClient) ReplaceGatewayOptimizationRule(ctx context.Context, id string, in GatewayOptimizationRuleWrite) (*GatewayOptimizationRuleRead, error) {
	ctx = withRetrySkip(ctx, isGatewayPatternCheckResponse)
	action := openapi.GatewayOptimizationAction(in.Action)
	enabled := in.Enabled
	failureMode := openapi.GatewayOptimizationFailureMode(in.FailureMode)
	messageRole := openapi.GatewayOptimizationMessageRole(in.MessageRole)
	priority := int(in.Priority)
	body := openapi.PublicGatewayOptimizationRuleReplace{
		Name:           in.Name,
		Description:    nullableFromClearedPtr(in.Description, identity[string]),
		Category:       openapi.GatewayOptimizationCategory(in.Category),
		Instruction:    in.Instruction,
		MessageRole:    &messageRole,
		TriggerPattern: nullableFromClearedPtr(in.TriggerPattern, identity[string]),
		Priority:       &priority,
		FailureMode:    &failureMode,
		Action:         &action,
		Enabled:        &enabled,
		Targets:        gatewayOptimizationTargetsToOpenAPI(in.Targets),
	}
	for attempt := 1; ; attempt++ {
		var out openapi.PublicGatewayOptimizationRuleRead
		resp, err := c.runOpenAPI(ctx, func(server string) (*http.Request, error) {
			return openapi.NewReplaceGatewayOptimizationRuleV1GatewayOptimizationRulesRuleIdPutRequest(server, id, body)
		}, &out, http.StatusOK)
		if err == nil {
			read := gatewayOptimizationRuleReadFromOpenAPI(out)
			return &read, nil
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
