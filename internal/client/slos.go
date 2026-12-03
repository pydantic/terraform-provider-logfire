// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type SloRead struct {
	ID                     string   `json:"id"`
	ProjectID              string   `json:"project_id"`
	ScopeKind              string   `json:"scope_kind"`
	ScopeValue             string   `json:"scope_value"`
	Name                   string   `json:"name"`
	Description            *string  `json:"description"`
	Source                 string   `json:"source"`
	MetricAggregation      string   `json:"metric_aggregation"`
	TotalQuery             string   `json:"total_query"`
	BadQuery               string   `json:"bad_query"`
	Threshold              *string  `json:"threshold"`
	Comparison             *string  `json:"comparison"`
	TargetPercent          string   `json:"target_percent"`
	RollingWindow          string   `json:"rolling_window"`
	Environments           []string `json:"environments"`
	CreatedAt              string   `json:"created_at"`
	UpdatedAt              *string  `json:"updated_at"`
	CreatedByName          *string  `json:"created_by_name"`
	UpdatedByName          *string  `json:"updated_by_name"`
	CurrentSliPercent      *string  `json:"current_sli_percent"`
	BudgetRemainingPercent *string  `json:"budget_remaining_percent"`
	LastCheckedAt          *string  `json:"last_checked_at"`
	PredicateVersion       int      `json:"predicate_version"`
	// Alerts is the SLO's burn-rate alerts keyed by tier, with each alert's
	// channels as stored on the alert. It is nil on a Logfire release that
	// does not return it.
	Alerts *SloTierAlerts `json:"alerts,omitempty"`
}

type SloTierAlerts struct {
	Fast   SloTierAlert `json:"fast"`
	Medium SloTierAlert `json:"medium"`
	Slow   SloTierAlert `json:"slow"`
}

func (a *SloTierAlerts) Tier(name string) SloTierAlert {
	switch name {
	case "fast":
		return a.Fast
	case "medium":
		return a.Medium
	default:
		return a.Slow
	}
}

type SloTierAlert struct {
	// AlertID is nil only for an SLO created before every SLO kept all three
	// tier alerts; the SLO's next update creates the alert.
	AlertID *string `json:"alert_id"`
	// Severity is "page" for the fast and medium tiers, "ticket" for slow.
	Severity string `json:"severity"`
	// Viable is false when the tier cannot fire at the SLO's target. The
	// alert keeps its channels but is not evaluated.
	Viable             bool                `json:"viable"`
	ChannelAssignments []ChannelAssignment `json:"channel_assignments"`
}

type SloCreate struct {
	ScopeKind         string  `json:"scope_kind"`
	ScopeValue        string  `json:"scope_value"`
	Name              string  `json:"name"`
	Description       *string `json:"description,omitempty"`
	Source            *string `json:"source,omitempty"`
	MetricAggregation *string `json:"metric_aggregation,omitempty"`
	TotalQuery        string  `json:"total_query"`
	// BadQuery is required for every mode except `histogram_threshold`, which
	// uses Threshold/Comparison instead and omits it (the API rejects an empty
	// string, so it must be absent, not "").
	BadQuery             *string  `json:"bad_query,omitempty"`
	Threshold            *string  `json:"threshold,omitempty"`
	Comparison           *string  `json:"comparison,omitempty"`
	TargetPercent        string   `json:"target_percent"`
	RollingWindowSeconds int64    `json:"rolling_window_seconds"`
	Environments         []string `json:"environments,omitempty"`
	// Alerts sets the channels of the named tier alerts. A tier that is left
	// out starts with no channels. The create-only `page_channel_ids` /
	// `ticket_channel_ids` shorthand is not used.
	Alerts *SloAlertsDelivery `json:"alerts,omitempty"`
}

type SloUpdate struct {
	Name              *string `json:"name,omitempty"`
	Description       *string `json:"description,omitempty"`
	Source            *string `json:"source,omitempty"`
	MetricAggregation *string `json:"metric_aggregation,omitempty"`
	TotalQuery        *string `json:"total_query,omitempty"`
	BadQuery          *string `json:"bad_query,omitempty"`
	// Threshold and Comparison are tri-state on update: unset omits the field,
	// explicit null clears them (when switching a histogram SLO to another
	// mode), and a set value patches them.
	Threshold            NullableField[string] `json:"threshold,omitzero"`
	Comparison           NullableField[string] `json:"comparison,omitzero"`
	TargetPercent        *string               `json:"target_percent,omitempty"`
	RollingWindowSeconds *int64                `json:"rolling_window_seconds,omitempty"`
	Environments         *[]string             `json:"environments,omitempty"`
	// Alerts replaces the channels of each named tier alert. A tier that is
	// left out, or an update without Alerts, keeps its channels.
	Alerts *SloAlertsDelivery `json:"alerts,omitempty"`
}

// SloAlertsDelivery is the request's delivery per burn-rate tier alert. The
// API rejects an unknown tier key.
type SloAlertsDelivery struct {
	Fast   *SloTierDelivery `json:"fast,omitempty"`
	Medium *SloTierDelivery `json:"medium,omitempty"`
	Slow   *SloTierDelivery `json:"slow,omitempty"`
}

func (d *SloAlertsDelivery) Tier(name string) **SloTierDelivery {
	switch name {
	case "fast":
		return &d.Fast
	case "medium":
		return &d.Medium
	default:
		return &d.Slow
	}
}

type SloTierDelivery struct {
	ChannelAssignments []ChannelAssignment `json:"channel_assignments"`
}

func sloAlertsDeliveryToOpenAPI(d *SloAlertsDelivery) *openapi.SloTierDeliveryRequest {
	if d == nil {
		return nil
	}
	convertTier := func(t *SloTierDelivery) *openapi.SloTierDelivery {
		if t == nil {
			return nil
		}
		assignments := alertChannelAssignmentsToOpenAPI(t.ChannelAssignments)
		if assignments == nil {
			assignments = []openapi.AlertChannelAssignment{}
		}
		return &openapi.SloTierDelivery{ChannelAssignments: assignments}
	}
	return &openapi.SloTierDeliveryRequest{
		Fast:   convertTier(d.Fast),
		Medium: convertTier(d.Medium),
		Slow:   convertTier(d.Slow),
	}
}

func sloCreateToOpenAPI(in SloCreate) (openapi.SloCreateBody, error) {
	var target openapi.SloCreateBody_TargetPercent
	if err := target.FromSloCreateBodyTargetPercent1(in.TargetPercent); err != nil {
		return openapi.SloCreateBody{}, err
	}
	body := openapi.SloCreateBody{
		ScopeKind:            openapi.SloCreateBodyScopeKind(in.ScopeKind),
		ScopeValue:           in.ScopeValue,
		Name:                 in.Name,
		Description:          nullableFromOptionalPtr(in.Description),
		TotalQuery:           in.TotalQuery,
		BadQuery:             in.BadQuery,
		TargetPercent:        target,
		RollingWindowSeconds: in.RollingWindowSeconds,
		Alerts:               sloAlertsDeliveryToOpenAPI(in.Alerts),
	}
	if in.Source != nil {
		s := openapi.SloCreateBodySource(*in.Source)
		body.Source = &s
	}
	if in.MetricAggregation != nil {
		m := openapi.SloCreateBodyMetricAggregation(*in.MetricAggregation)
		body.MetricAggregation = &m
	}
	if in.Threshold != nil {
		var thr openapi.SloCreateBody_Threshold
		if err := thr.FromSloCreateBodyThreshold1(*in.Threshold); err != nil {
			return openapi.SloCreateBody{}, err
		}
		body.Threshold = &thr
	}
	if in.Comparison != nil {
		cmp := openapi.SloCreateBodyComparison(*in.Comparison)
		body.Comparison = &cmp
	}
	if len(in.Environments) > 0 {
		envs := in.Environments
		body.Environments = &envs
	}
	return body, nil
}

func sloUpdateToOpenAPI(in SloUpdate) (openapi.SloUpdateBody, error) {
	body := openapi.SloUpdateBody{
		Name:                 in.Name,
		Description:          nullableFromOptionalPtr(in.Description),
		TotalQuery:           in.TotalQuery,
		BadQuery:             in.BadQuery,
		RollingWindowSeconds: in.RollingWindowSeconds,
		Environments:         in.Environments,
		Alerts:               sloAlertsDeliveryToOpenAPI(in.Alerts),
		Comparison: nullableFromTriState(in.Comparison, func(s string) openapi.SloUpdateBodyComparison {
			return openapi.SloUpdateBodyComparison(s)
		}),
	}
	if in.Source != nil {
		s := openapi.SloUpdateBodySource(*in.Source)
		body.Source = &s
	}
	if in.MetricAggregation != nil {
		m := openapi.SloUpdateBodyMetricAggregation(*in.MetricAggregation)
		body.MetricAggregation = &m
	}
	if in.TargetPercent != nil {
		var target openapi.SloUpdateBody_TargetPercent
		if err := target.FromSloUpdateBodyTargetPercent1(*in.TargetPercent); err != nil {
			return openapi.SloUpdateBody{}, err
		}
		body.TargetPercent = &target
	}
	var convErr error
	body.Threshold = nullableFromTriState(in.Threshold, func(s string) openapi.SloUpdateBody_Threshold {
		var thr openapi.SloUpdateBody_Threshold
		if err := thr.FromSloUpdateBodyThreshold1(s); err != nil {
			convErr = err
		}
		return thr
	})
	if convErr != nil {
		return openapi.SloUpdateBody{}, convErr
	}
	return body, nil
}

func (c *APIClient) CreateSlo(ctx context.Context, projectID string, in SloCreate) (*SloRead, error) {
	body, err := sloCreateToOpenAPI(in)
	if err != nil {
		return nil, err
	}
	return createOpenAPI[SloRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateSloV1ProjectsProjectIdSlosPostRequest(server, projectID, body)
	}, http.StatusCreated)
}

func (c *APIClient) GetSlo(ctx context.Context, projectID, id string) (*SloRead, error) {
	return callOpenAPI[SloRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetSloV1ProjectsProjectIdSlosSloIdGetRequest(server, projectID, id)
	})
}

func (c *APIClient) UpdateSlo(ctx context.Context, projectID, id string, in SloUpdate) (*SloRead, error) {
	body, err := sloUpdateToOpenAPI(in)
	if err != nil {
		return nil, err
	}
	return callOpenAPI[SloRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateSloV1ProjectsProjectIdSlosSloIdPatchRequest(server, projectID, id, body)
	})
}

func (c *APIClient) DeleteSlo(ctx context.Context, projectID, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteSloV1ProjectsProjectIdSlosSloIdDeleteRequest(server, projectID, id)
	})
}

func (c *APIClient) ListSlos(ctx context.Context, projectID string) ([]SloRead, error) {
	return listOpenAPI[SloRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListSlosV1ProjectsProjectIdSlosGetRequest(server, projectID, nil)
	})
}
