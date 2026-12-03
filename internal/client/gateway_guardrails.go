// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

const gatewayRegexGuardrailsPath = "/api/v1/gateway/guardrails/regex/"

// GatewayPrebuiltGuardrailRead is a configured prebuilt guardrail. Its identity is the template slug.
type GatewayPrebuiltGuardrailRead struct {
	TemplateSlug   string                          `json:"template_slug"`
	Name           string                          `json:"name"`
	Description    string                          `json:"description"`
	Category       string                          `json:"category"`
	Targets        []GatewayGuardrailTarget        `json:"targets"`
	SampleMessages []GatewayGuardrailSampleMessage `json:"sample_messages"`
}

// GatewayPrebuiltGuardrailSave is the full desired state of a prebuilt guardrail.
// A nil SampleMessages leaves the stored samples unchanged.
type GatewayPrebuiltGuardrailSave struct {
	Targets        []GatewayGuardrailTarget         `json:"targets"`
	SampleMessages *[]GatewayGuardrailSampleMessage `json:"sample_messages,omitempty"`
}

// GatewayRegexGuardrailRead is the public custom regex guardrail representation.
type GatewayRegexGuardrailRead struct {
	ID             string                          `json:"id"`
	Name           string                          `json:"name"`
	Description    *string                         `json:"description"`
	Pattern        string                          `json:"pattern"`
	Flags          string                          `json:"flags"`
	Targets        []GatewayGuardrailTarget        `json:"targets"`
	SampleMessages []GatewayGuardrailSampleMessage `json:"sample_messages"`
	CreatedAt      string                          `json:"created_at"`
	UpdatedAt      string                          `json:"updated_at"`
}

// GatewayRegexGuardrailWrite is the full desired state of a regex guardrail.
// A nil SampleMessages leaves the stored samples unchanged.
type GatewayRegexGuardrailWrite struct {
	Name           string                           `json:"name"`
	Description    *string                          `json:"description"`
	Pattern        string                           `json:"pattern"`
	Flags          string                           `json:"flags"`
	Targets        []GatewayGuardrailTarget         `json:"targets"`
	SampleMessages *[]GatewayGuardrailSampleMessage `json:"sample_messages,omitempty"`
}

func prebuiltGuardrailReadFromOpenAPI(g openapi.PrebuiltGuardrailRead) (GatewayPrebuiltGuardrailRead, error) {
	targets, err := guardrailTargetsFromOpenAPI(g.Targets)
	if err != nil {
		return GatewayPrebuiltGuardrailRead{}, err
	}
	return GatewayPrebuiltGuardrailRead{
		TemplateSlug:   g.TemplateSlug,
		Name:           g.Name,
		Description:    g.Description,
		Category:       g.Category,
		Targets:        targets,
		SampleMessages: guardrailSampleMessagesFromOpenAPI(g.SampleMessages),
	}, nil
}

func regexGuardrailReadFromOpenAPI(g openapi.RegexGuardrailRead) (GatewayRegexGuardrailRead, error) {
	targets, err := guardrailTargetsFromOpenAPI(g.Targets)
	if err != nil {
		return GatewayRegexGuardrailRead{}, err
	}
	return GatewayRegexGuardrailRead{
		ID:             g.Id,
		Name:           g.Name,
		Description:    nullablePtr(g.Description),
		Pattern:        g.Pattern,
		Flags:          g.Flags,
		Targets:        targets,
		SampleMessages: guardrailSampleMessagesFromOpenAPI(g.SampleMessages),
		CreatedAt:      g.CreatedAt,
		UpdatedAt:      g.UpdatedAt,
	}, nil
}

func regexGuardrailWriteToOpenAPI(in GatewayRegexGuardrailWrite) (openapi.RegexGuardrailWrite, error) {
	targets, err := guardrailTargetsToOpenAPI(in.Targets)
	if err != nil {
		return openapi.RegexGuardrailWrite{}, err
	}
	flags := in.Flags
	body := openapi.RegexGuardrailWrite{
		Name:        in.Name,
		Description: nullableFromClearedPtr(in.Description, identity[string]),
		Pattern:     in.Pattern,
		Flags:       &flags,
		Targets:     targets,
	}
	if in.SampleMessages != nil {
		msgs := make([]openapi.GuardrailSampleMessage, len(*in.SampleMessages))
		for i, m := range *in.SampleMessages {
			msgs[i] = openapi.GuardrailSampleMessage{
				Role:    openapi.GatewayRegexMessageRole(m.Role),
				Content: m.Content,
			}
		}
		body.SampleMessages = &msgs
	}
	return body, nil
}

// GetGatewayPrebuiltGuardrail reads a configured prebuilt guardrail. A 404
// means that the template is unknown or that the organization has not configured it.
func (c *APIClient) GetGatewayPrebuiltGuardrail(ctx context.Context, templateSlug string) (*GatewayPrebuiltGuardrailRead, error) {
	out, err := callOpenAPI[openapi.PrebuiltGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugGetRequest(server, templateSlug)
	})
	if err != nil {
		return nil, err
	}
	read, err := prebuiltGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// SaveGatewayPrebuiltGuardrail creates or replaces the configuration of a
// prebuilt guardrail. The PUT is idempotent, so the client can retry it.
func (c *APIClient) SaveGatewayPrebuiltGuardrail(ctx context.Context, templateSlug string, in GatewayPrebuiltGuardrailSave) (*GatewayPrebuiltGuardrailRead, error) {
	targets, err := guardrailTargetsToOpenAPI(in.Targets)
	if err != nil {
		return nil, err
	}
	body := openapi.PrebuiltGuardrailPut{
		Targets: targets,
	}
	if in.SampleMessages != nil {
		msgs := make([]openapi.PrebuiltGuardrailSampleMessage, len(*in.SampleMessages))
		for i, m := range *in.SampleMessages {
			msgs[i] = openapi.PrebuiltGuardrailSampleMessage{
				Role:    openapi.GatewayRegexMessageRole(m.Role),
				Content: m.Content,
			}
		}
		body.SampleMessages = &msgs
	}
	out, err := callOpenAPI[openapi.PrebuiltGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewPutGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugPutRequest(server, templateSlug, body)
	})
	if err != nil {
		if isMissingRouteNotFound(err) {
			return nil, unavailableIfNotFound(err, http.MethodPut, "/api/v1/gateway/guardrails/prebuilt/{template_slug}/", gatewayGuardrailsMinimumRelease, "")
		}
		return nil, err
	}
	read, err := prebuiltGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// DeleteGatewayPrebuiltGuardrail removes the configuration of a prebuilt guardrail.
// Logfire answers 204 when the template is not configured, and 404 when the
// template is unknown.
func (c *APIClient) DeleteGatewayPrebuiltGuardrail(ctx context.Context, templateSlug string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayPrebuiltGuardrailV1GatewayGuardrailsPrebuiltTemplateSlugDeleteRequest(server, templateSlug)
	})
}

// CreateGatewayRegexGuardrail sends one create attempt because POST is not idempotent.
func (c *APIClient) CreateGatewayRegexGuardrail(ctx context.Context, in GatewayRegexGuardrailWrite) (*GatewayRegexGuardrailRead, error) {
	body, err := regexGuardrailWriteToOpenAPI(in)
	if err != nil {
		return nil, err
	}
	out, err := createOpenAPI[openapi.RegexGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayRegexGuardrailV1GatewayGuardrailsRegexPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPost, gatewayRegexGuardrailsPath, gatewayGuardrailsMinimumRelease, "")
	}
	read, err := regexGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) GetGatewayRegexGuardrail(ctx context.Context, id string) (*GatewayRegexGuardrailRead, error) {
	out, err := callOpenAPI[openapi.RegexGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayRegexGuardrailV1GatewayGuardrailsRegexGuardrailIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read, err := regexGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// FindGatewayRegexGuardrailByName returns the organization's regex guardrail with the given name.
func (c *APIClient) FindGatewayRegexGuardrailByName(ctx context.Context, name string) (*GatewayRegexGuardrailRead, error) {
	limit := int64(1)
	params := &openapi.ListGatewayRegexGuardrailsV1GatewayGuardrailsRegexGetParams{
		Name:  &name,
		Limit: &limit,
	}
	out, err := findGatewayGuardrailByName(ctx, c, gatewayRegexGuardrailsPath, "Gateway regex guardrail", name,
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayRegexGuardrailsV1GatewayGuardrailsRegexGetRequest(server, params)
		},
		func(p *openapi.RegexGuardrailsPage) []openapi.RegexGuardrailRead { return p.Guardrails })
	if err != nil {
		return nil, err
	}
	read, err := regexGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// ReplaceGatewayRegexGuardrail replaces the regex guardrail and its targets.
func (c *APIClient) ReplaceGatewayRegexGuardrail(ctx context.Context, id string, in GatewayRegexGuardrailWrite) (*GatewayRegexGuardrailRead, error) {
	ctx = withRetrySkip(ctx, isGatewayPatternCheckResponse)
	body, err := regexGuardrailWriteToOpenAPI(in)
	if err != nil {
		return nil, err
	}
	out, err := callOpenAPI[openapi.RegexGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewPutGatewayRegexGuardrailV1GatewayGuardrailsRegexGuardrailIdPutRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	read, err := regexGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// DeleteGatewayRegexGuardrail idempotently deletes a regex guardrail.
func (c *APIClient) DeleteGatewayRegexGuardrail(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayRegexGuardrailV1GatewayGuardrailsRegexGuardrailIdDeleteRequest(server, id)
	})
}
