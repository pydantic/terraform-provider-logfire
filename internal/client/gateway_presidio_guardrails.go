// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/oapi-codegen/nullable"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

const gatewayPresidioGuardrailsPath = "/api/v1/gateway/guardrails/presidio/"

// GatewayPresidioOperator selects how Presidio anonymizes a detected entity.
// The type is "redact" or "replace". NewValue is set only for "replace".
type GatewayPresidioOperator struct {
	Type     string  `json:"type"`
	NewValue *string `json:"new_value,omitempty"`
}

// GatewayPresidioGuardrailRead is the public Presidio guardrail representation.
type GatewayPresidioGuardrailRead struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	Description    *string                  `json:"description"`
	ConnectionID   string                   `json:"connection_id"`
	OnError        string                   `json:"on_error"`
	EntityType     string                   `json:"entity_type"`
	Language       string                   `json:"language"`
	Operator       *GatewayPresidioOperator `json:"operator"`
	ScoreThreshold *float64                 `json:"score_threshold"`
	Targets        []GatewayGuardrailTarget `json:"targets"`
	SampleTexts    []string                 `json:"sample_texts"`
	Status         string                   `json:"status"`
	InactiveReason *string                  `json:"inactive_reason"`
	CreatedAt      string                   `json:"created_at"`
	UpdatedAt      string                   `json:"updated_at"`
}

// GatewayPresidioGuardrailWrite is the full desired state of a Presidio guardrail.
// A nil SampleTexts leaves the stored samples unchanged.
type GatewayPresidioGuardrailWrite struct {
	Name           string                   `json:"name"`
	Description    *string                  `json:"description"`
	ConnectionID   string                   `json:"connection_id"`
	OnError        string                   `json:"on_error"`
	EntityType     string                   `json:"entity_type"`
	Language       string                   `json:"language"`
	Operator       *GatewayPresidioOperator `json:"operator"`
	ScoreThreshold *float64                 `json:"score_threshold"`
	Targets        []GatewayGuardrailTarget `json:"targets"`
	SampleTexts    *[]string                `json:"sample_texts,omitempty"`
}

func presidioOperatorToOpenAPI(op *GatewayPresidioOperator) (nullable.Nullable[openapi.PresidioOperator], error) {
	if op == nil {
		return nullable.NewNullNullable[openapi.PresidioOperator](), nil
	}
	var out openapi.PresidioOperator
	var err error
	switch op.Type {
	case "redact":
		err = out.FromPresidioRedactOperator(openapi.PresidioRedactOperator{
			Type: openapi.PresidioRedactOperatorType(op.Type),
		})
	case "replace":
		err = out.FromPresidioReplaceOperator(openapi.PresidioReplaceOperator{
			Type:     openapi.PresidioReplaceOperatorType(op.Type),
			NewValue: derefString(op.NewValue),
		})
	default:
		var raw []byte
		raw, err = json.Marshal(op)
		if err == nil {
			err = out.UnmarshalJSON(raw)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("encode Presidio operator: %w", err)
	}
	return nullable.NewNullableWithValue(out), nil
}

func presidioOperatorFromOpenAPI(n nullable.Nullable[openapi.PresidioOperator]) (*GatewayPresidioOperator, error) {
	if !n.IsSpecified() || n.IsNull() {
		return nil, nil
	}
	op, err := n.Get()
	if err != nil {
		return nil, err
	}
	raw, err := op.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("marshal Presidio operator: %w", err)
	}
	var out GatewayPresidioOperator
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode Presidio operator: %w", err)
	}
	return &out, nil
}

func presidioInactiveReasonFromOpenAPI(n nullable.Nullable[openapi.PublicPresidioGuardrailRead_InactiveReason]) *string {
	reason, err := n.Get()
	if err != nil {
		return nil
	}
	if s, err := reason.AsGatewayGuardrailInactiveReason(); err == nil {
		v := string(s)
		return &v
	}
	if s, err := reason.AsPublicPresidioGuardrailReadInactiveReason1(); err == nil {
		v := string(s)
		return &v
	}
	return nil
}

func presidioGuardrailWriteToOpenAPI(in GatewayPresidioGuardrailWrite) (openapi.PresidioGuardrailInput, error) {
	targets, err := guardrailTargetsToOpenAPI(in.Targets)
	if err != nil {
		return openapi.PresidioGuardrailInput{}, err
	}
	op, err := presidioOperatorToOpenAPI(in.Operator)
	if err != nil {
		return openapi.PresidioGuardrailInput{}, err
	}
	return openapi.PresidioGuardrailInput{
		Name:           in.Name,
		Description:    nullableFromClearedPtr(in.Description, identity[string]),
		ConnectionId:   in.ConnectionID,
		OnError:        openapi.GatewayGuardrailOnError(in.OnError),
		EntityType:     in.EntityType,
		Language:       in.Language,
		Operator:       op,
		ScoreThreshold: nullableFromClearedPtr(in.ScoreThreshold, identity[float64]),
		Targets:        targets,
		SampleTexts:    nullableFromOptionalPtr(in.SampleTexts),
	}, nil
}

func presidioGuardrailReadFromOpenAPI(g openapi.PublicPresidioGuardrailRead) (GatewayPresidioGuardrailRead, error) {
	op, err := presidioOperatorFromOpenAPI(g.Operator)
	if err != nil {
		return GatewayPresidioGuardrailRead{}, err
	}
	targets, err := guardrailTargetsFromOpenAPI(g.Targets)
	if err != nil {
		return GatewayPresidioGuardrailRead{}, err
	}
	return GatewayPresidioGuardrailRead{
		ID:             g.Id,
		Name:           g.Name,
		Description:    nullablePtr(g.Description),
		ConnectionID:   g.ConnectionId,
		OnError:        string(g.OnError),
		EntityType:     g.EntityType,
		Language:       g.Language,
		Operator:       op,
		ScoreThreshold: nullablePtr(g.ScoreThreshold),
		Targets:        targets,
		SampleTexts:    g.SampleTexts,
		Status:         string(g.Status),
		InactiveReason: presidioInactiveReasonFromOpenAPI(g.InactiveReason),
		CreatedAt:      g.CreatedAt,
		UpdatedAt:      g.UpdatedAt,
	}, nil
}

// CreateGatewayPresidioGuardrail sends one create attempt because POST is not idempotent.
func (c *APIClient) CreateGatewayPresidioGuardrail(ctx context.Context, in GatewayPresidioGuardrailWrite) (*GatewayPresidioGuardrailRead, error) {
	body, err := presidioGuardrailWriteToOpenAPI(in)
	if err != nil {
		return nil, err
	}
	out, err := createOpenAPI[openapi.PublicPresidioGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayPresidioGuardrailV1GatewayGuardrailsPresidioPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodPost, gatewayPresidioGuardrailsPath, gatewayGuardrailsMinimumRelease, "")
	}
	read, err := presidioGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) GetGatewayPresidioGuardrail(ctx context.Context, id string) (*GatewayPresidioGuardrailRead, error) {
	out, err := callOpenAPI[openapi.PublicPresidioGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayPresidioGuardrailV1GatewayGuardrailsPresidioGuardrailIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read, err := presidioGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// FindGatewayPresidioGuardrailByName returns the organization's Presidio guardrail with the given name.
func (c *APIClient) FindGatewayPresidioGuardrailByName(ctx context.Context, name string) (*GatewayPresidioGuardrailRead, error) {
	limit := int64(1)
	params := &openapi.ListGatewayPresidioGuardrailsV1GatewayGuardrailsPresidioGetParams{
		Name:  &name,
		Limit: &limit,
	}
	out, err := findGatewayGuardrailByName(ctx, c, gatewayPresidioGuardrailsPath, "Gateway Presidio guardrail", name,
		func(server string) (*http.Request, error) {
			return openapi.NewListGatewayPresidioGuardrailsV1GatewayGuardrailsPresidioGetRequest(server, params)
		},
		func(p *openapi.PublicPresidioGuardrailsPage) []openapi.PublicPresidioGuardrailRead {
			return p.Guardrails
		})
	if err != nil {
		return nil, err
	}
	read, err := presidioGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// ReplaceGatewayPresidioGuardrail replaces the Presidio guardrail and its targets.
func (c *APIClient) ReplaceGatewayPresidioGuardrail(ctx context.Context, id string, in GatewayPresidioGuardrailWrite) (*GatewayPresidioGuardrailRead, error) {
	body, err := presidioGuardrailWriteToOpenAPI(in)
	if err != nil {
		return nil, err
	}
	out, err := callOpenAPI[openapi.PublicPresidioGuardrailRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewReplaceGatewayPresidioGuardrailV1GatewayGuardrailsPresidioGuardrailIdPutRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	read, err := presidioGuardrailReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// DeleteGatewayPresidioGuardrail idempotently deletes a Presidio guardrail.
func (c *APIClient) DeleteGatewayPresidioGuardrail(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayPresidioGuardrailV1GatewayGuardrailsPresidioGuardrailIdDeleteRequest(server, id)
	})
}
