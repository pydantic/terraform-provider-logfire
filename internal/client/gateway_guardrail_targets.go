// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// gatewayGuardrailsMinimumRelease is the first Logfire release with the public
// guardrail and guardrail connection APIs.
const gatewayGuardrailsMinimumRelease = "v2026-11-27.01"

// GatewayGuardrailTargetScope selects the requests a guardrail checks. The type
// "all" selects every endpoint. The type "endpoint" selects one endpoint by slug.
type GatewayGuardrailTargetScope struct {
	Type         string `json:"type"`
	EndpointSlug string `json:"endpoint_slug,omitempty"`
}

// GatewayGuardrailTarget applies a guardrail action to one target scope.
type GatewayGuardrailTarget struct {
	Target GatewayGuardrailTargetScope `json:"target"`
	Action string                      `json:"action"`
}

// GatewayGuardrailSampleMessage is one editor sample of a prebuilt or regex guardrail.
type GatewayGuardrailSampleMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func guardrailTargetsToOpenAPI(targets []GatewayGuardrailTarget) ([]openapi.GuardrailTargetBinding, error) {
	if targets == nil {
		return nil, nil
	}
	out := make([]openapi.GuardrailTargetBinding, len(targets))
	for i, t := range targets {
		var scope openapi.GuardrailTargetBinding_Target
		var err error
		switch t.Target.Type {
		case "all":
			err = scope.FromGuardrailTargetAll(openapi.GuardrailTargetAll{
				Type: openapi.GuardrailTargetAllType(t.Target.Type),
			})
		case "endpoint":
			err = scope.FromGuardrailTargetEndpoint(openapi.GuardrailTargetEndpoint{
				Type:         openapi.GuardrailTargetEndpointType(t.Target.Type),
				EndpointSlug: t.Target.EndpointSlug,
			})
		default:
			var raw []byte
			raw, err = json.Marshal(t.Target)
			if err == nil {
				err = scope.UnmarshalJSON(raw)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("encode guardrail target %d: %w", i, err)
		}
		out[i] = openapi.GuardrailTargetBinding{
			Action: openapi.GatewayGuardrailAction(t.Action),
			Target: scope,
		}
	}
	return out, nil
}

func guardrailTargetsFromOpenAPI(targets []openapi.GuardrailTargetBinding) ([]GatewayGuardrailTarget, error) {
	if targets == nil {
		return nil, nil
	}
	out := make([]GatewayGuardrailTarget, len(targets))
	for i, t := range targets {
		disc, err := t.Target.Discriminator()
		if err != nil {
			return nil, fmt.Errorf("decode guardrail target %d discriminator: %w", i, err)
		}
		var scope GatewayGuardrailTargetScope
		val, err := t.Target.ValueByDiscriminator()
		if err != nil {
			if !isUnknownDiscriminatorError(err) {
				return nil, fmt.Errorf("decode guardrail target %d (%q): %w", i, disc, err)
			}
			raw, merr := t.Target.MarshalJSON()
			if merr != nil {
				return nil, fmt.Errorf("marshal guardrail target %d (%q): %w", i, disc, merr)
			}
			if uerr := json.Unmarshal(raw, &scope); uerr != nil {
				return nil, fmt.Errorf("decode guardrail target %d (%q): %w", i, disc, uerr)
			}
		} else {
			switch v := val.(type) {
			case openapi.GuardrailTargetAll:
				scope = GatewayGuardrailTargetScope{Type: string(v.Type)}
			case openapi.GuardrailTargetEndpoint:
				scope = GatewayGuardrailTargetScope{
					Type:         string(v.Type),
					EndpointSlug: v.EndpointSlug,
				}
			default:
				return nil, fmt.Errorf("unexpected guardrail target %d variant %T for %q", i, val, disc)
			}
		}
		if scope.Type == "" {
			return nil, fmt.Errorf("decode guardrail target %d: empty target type", i)
		}
		out[i] = GatewayGuardrailTarget{
			Target: scope,
			Action: string(t.Action),
		}
	}
	return out, nil
}

func guardrailSampleMessagesFromOpenAPI(messages []openapi.GuardrailSampleMessageRead) []GatewayGuardrailSampleMessage {
	if messages == nil {
		return nil
	}
	out := make([]GatewayGuardrailSampleMessage, len(messages))
	for i, m := range messages {
		out[i] = GatewayGuardrailSampleMessage{
			Role:    string(m.Role),
			Content: m.Content,
		}
	}
	return out
}

// findGatewayGuardrailByName returns the first item of a collection page
// filtered by an organization-unique name. The collection routes have no 404 of
// their own, so a 404 means that the instance predates the guardrail APIs.
func findGatewayGuardrailByName[P any, T any](
	ctx context.Context,
	c *APIClient,
	collection, noun, name string,
	build func(server string) (*http.Request, error),
	items func(*P) []T,
) (*T, error) {
	return findOneOpenAPI(
		ctx, c,
		collection, gatewayGuardrailsMinimumRelease,
		fmt.Sprintf("%s with name %q not found in the credential's organization", noun, name),
		build,
		items,
	)
}
