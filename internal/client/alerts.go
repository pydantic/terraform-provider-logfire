// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/oapi-codegen/nullable"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type AlertRead struct {
	ID             string             `json:"id"`
	OrganizationID string             `json:"organization_id"`
	ProjectID      string             `json:"project_id"`
	CreatedAt      string             `json:"created_at"`
	UpdatedAt      *string            `json:"updated_at"`
	CreatedByName  *string            `json:"created_by_name"`
	UpdatedByName  *string            `json:"updated_by_name"`
	Name           string             `json:"name"`
	Description    *string            `json:"description"`
	Query          string             `json:"query"`
	TimeWindow     string             `json:"time_window"`
	Frequency      string             `json:"frequency"`
	Watermark      string             `json:"watermark"`
	Environments   []string           `json:"environments"`
	Channels       []AlertChannelRead `json:"channels"`
	// ChannelAssignments is nil on a Logfire release that does not return
	// it. A present empty list decodes to an empty, non-nil slice.
	ChannelAssignments []ChannelAssignment `json:"channel_assignments"`
	NotifyWhen         string              `json:"notify_when"`
	Active             bool                `json:"active"`
	LastRun            *string             `json:"last_run,omitempty"`
	HasMatches         *bool               `json:"has_matches,omitempty"`
	HasErrors          *bool               `json:"has_errors,omitempty"`
	Result             json.RawMessage     `json:"result,omitempty"`
	ResultLength       *int64              `json:"result_length,omitempty"`
	// InstancePolicy is nil when the alert evaluates its whole result as one,
	// and on a Logfire release that predates instance policies.
	InstancePolicy *AlertInstancePolicy `json:"instance_policy"`
}

// AlertInstancePolicy makes an alert track each result row as its own
// occurrence, keyed by the identity columns. The API requires ContinuityRuns
// but deprecates it and ignores it when it settles occurrences.
type AlertInstancePolicy struct {
	IdentityColumns []string `json:"identity_columns"`
	PendingRuns     int64    `json:"pending_runs"`
	MissingRuns     int64    `json:"missing_runs"`
	MissingBehavior string   `json:"missing_behavior"`
	ContinuityRuns  int64    `json:"continuity_runs"`
}

// ChannelAssignment is the API's `AlertChannelAssignment`: one channel an
// alert notifies, optionally limited to the windows of a delivery schedule.
// Normal alerts and SLO burn-rate alerts use the same type.
type ChannelAssignment struct {
	ChannelID  string  `json:"channel_id"`
	ScheduleID *string `json:"schedule_id,omitempty"`
}

type AlertChannelRead struct {
	ChannelRead
	ScheduleID *string `json:"schedule_id"`
}

type AlertCreate struct {
	Name               string               `json:"name"`
	Description        *string              `json:"description"`
	Active             *bool                `json:"active,omitempty"`
	Query              string               `json:"query"`
	TimeWindow         string               `json:"time_window"`
	Frequency          string               `json:"frequency"`
	Watermark          string               `json:"watermark"`
	Environments       []string             `json:"environments,omitempty"`
	ChannelAssignments []ChannelAssignment  `json:"channel_assignments"`
	NotifyWhen         string               `json:"notify_when"`
	InstancePolicy     *AlertInstancePolicy `json:"instance_policy,omitempty"`
}

type AlertUpdate struct {
	Name               *string              `json:"name,omitempty"`
	Description        *string              `json:"description,omitempty"`
	TimeWindow         *string              `json:"time_window,omitempty"`
	Frequency          *string              `json:"frequency,omitempty"`
	Watermark          *string              `json:"watermark,omitempty"`
	Active             *bool                `json:"active,omitempty"`
	Query              *string              `json:"query,omitempty"`
	Environments       *[]string            `json:"environments,omitempty"`
	ChannelAssignments *[]ChannelAssignment `json:"channel_assignments,omitempty"`
	NotifyWhen         *string              `json:"notify_when,omitempty"`
	// InstancePolicy replaces the policy when set, clears it when explicitly
	// null, and leaves the stored policy unchanged when unset.
	InstancePolicy NullableField[AlertInstancePolicy] `json:"instance_policy,omitzero"`
}

func alertChannelAssignmentsToOpenAPI(assignments []ChannelAssignment) []openapi.AlertChannelAssignment {
	if assignments == nil {
		return nil
	}
	out := make([]openapi.AlertChannelAssignment, len(assignments))
	for i, a := range assignments {
		out[i] = openapi.AlertChannelAssignment{
			ChannelId:  a.ChannelID,
			ScheduleId: nullableFromOptionalPtr(a.ScheduleID),
		}
	}
	return out
}

func alertInstancePolicyToOpenAPI(p AlertInstancePolicy) openapi.AlertInstancePolicy {
	return openapi.AlertInstancePolicy{
		IdentityColumns: p.IdentityColumns,
		PendingRuns:     p.PendingRuns,
		MissingRuns:     p.MissingRuns,
		MissingBehavior: openapi.AlertInstancePolicyMissingBehavior(p.MissingBehavior),
		ContinuityRuns:  p.ContinuityRuns,
	}
}

func alertInstancePolicyFromOpenAPI(n nullable.Nullable[openapi.AlertInstancePolicy]) *AlertInstancePolicy {
	p, err := n.Get()
	if err != nil {
		return nil
	}
	return &AlertInstancePolicy{
		IdentityColumns: p.IdentityColumns,
		PendingRuns:     p.PendingRuns,
		MissingRuns:     p.MissingRuns,
		MissingBehavior: string(p.MissingBehavior),
		ContinuityRuns:  p.ContinuityRuns,
	}
}

func alertChannelsFromOpenAPI(channels []openapi.AlertChannelRead) ([]AlertChannelRead, error) {
	if channels == nil {
		return nil, nil
	}
	out := make([]AlertChannelRead, len(channels))
	for i, ch := range channels {
		cfg, err := channelConfigFromReadUnion(ch.Config)
		if err != nil {
			return nil, err
		}
		out[i] = AlertChannelRead{
			ChannelRead: ChannelRead{
				ID:             ch.Id,
				OrganizationID: ch.OrganizationId,
				Label:          ch.Label,
				Active:         ch.Active,
				CreatedAt:      ch.CreatedAt,
				UpdatedAt:      nullablePtr(ch.UpdatedAt),
				CreatedByName:  nullablePtr(ch.CreatedByName),
				UpdatedByName:  nullablePtr(ch.UpdatedByName),
				Config:         cfg,
			},
			ScheduleID: nullablePtr(ch.ScheduleId),
		}
	}
	return out, nil
}

func alertChannelAssignmentsFromOpenAPI(assignments []openapi.AlertChannelAssignmentRead) []ChannelAssignment {
	if assignments == nil {
		return nil
	}
	out := make([]ChannelAssignment, len(assignments))
	for i, a := range assignments {
		out[i] = ChannelAssignment{
			ChannelID:  a.ChannelId,
			ScheduleID: nullablePtr(a.ScheduleId),
		}
	}
	return out
}

func alertReadFromSaveResult(a openapi.AlertSaveResult) (AlertRead, error) {
	channels, err := alertChannelsFromOpenAPI(a.Channels)
	if err != nil {
		return AlertRead{}, err
	}
	return AlertRead{
		ID:                 a.Id,
		OrganizationID:     a.OrganizationId,
		ProjectID:          a.ProjectId,
		CreatedAt:          a.CreatedAt,
		UpdatedAt:          nullablePtr(a.UpdatedAt),
		CreatedByName:      nullablePtr(a.CreatedByName),
		UpdatedByName:      nullablePtr(a.UpdatedByName),
		Name:               a.Name,
		Description:        nullablePtr(a.Description),
		Query:              a.Query,
		TimeWindow:         a.TimeWindow,
		Frequency:          a.Frequency,
		Watermark:          a.Watermark,
		Environments:       a.Environments,
		Channels:           channels,
		ChannelAssignments: alertChannelAssignmentsFromOpenAPI(a.ChannelAssignments),
		NotifyWhen:         string(a.NotifyWhen),
		Active:             a.Active,
		InstancePolicy:     alertInstancePolicyFromOpenAPI(a.InstancePolicy),
	}, nil
}

func alertReadFromWithLastRun(a openapi.AlertWithLastRun) (AlertRead, error) {
	channels, err := alertChannelsFromOpenAPI(a.Channels)
	if err != nil {
		return AlertRead{}, err
	}
	var rawResult json.RawMessage
	if res, err := a.Result.Get(); err == nil {
		if b, err := res.MarshalJSON(); err == nil {
			rawResult = json.RawMessage(b)
		}
	}
	return AlertRead{
		ID:                 a.Id,
		OrganizationID:     a.OrganizationId,
		ProjectID:          a.ProjectId,
		CreatedAt:          a.CreatedAt,
		UpdatedAt:          nullablePtr(a.UpdatedAt),
		CreatedByName:      nullablePtr(a.CreatedByName),
		UpdatedByName:      nullablePtr(a.UpdatedByName),
		Name:               a.Name,
		Description:        nullablePtr(a.Description),
		Query:              a.Query,
		TimeWindow:         a.TimeWindow,
		Frequency:          a.Frequency,
		Watermark:          a.Watermark,
		Environments:       a.Environments,
		Channels:           channels,
		ChannelAssignments: alertChannelAssignmentsFromOpenAPI(a.ChannelAssignments),
		NotifyWhen:         string(a.NotifyWhen),
		Active:             a.Active,
		LastRun:            nullablePtr(a.LastRun),
		HasMatches:         nullablePtr(a.HasMatches),
		HasErrors:          nullablePtr(a.HasErrors),
		Result:             rawResult,
		ResultLength:       nullablePtr(a.ResultLength),
		InstancePolicy:     alertInstancePolicyFromOpenAPI(a.InstancePolicy),
	}, nil
}

func (c *APIClient) CreateAlert(ctx context.Context, projectID string, in AlertCreate) (*AlertRead, error) {
	body := openapi.AlertCreate{
		Name:        in.Name,
		Description: in.Description,
		Active:      in.Active,
		Query:       in.Query,
		TimeWindow:  in.TimeWindow,
		Frequency:   in.Frequency,
		Watermark:   in.Watermark,
		NotifyWhen:  openapi.AlertCreateNotifyWhen(in.NotifyWhen),
	}
	if len(in.Environments) > 0 {
		envs := in.Environments
		body.Environments = &envs
	}
	if in.ChannelAssignments != nil {
		body.ChannelAssignments = nullable.NewNullableWithValue(alertChannelAssignmentsToOpenAPI(in.ChannelAssignments))
	} else {
		body.ChannelAssignments = nullable.NewNullNullable[[]openapi.AlertChannelAssignment]()
	}
	if in.InstancePolicy != nil {
		body.InstancePolicy = nullable.NewNullableWithValue(alertInstancePolicyToOpenAPI(*in.InstancePolicy))
	}
	out, err := createOpenAPI[openapi.AlertSaveResult](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateAlertV1ProjectsProjectIdAlertsPostRequest(server, projectID, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	read, err := alertReadFromSaveResult(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) GetAlert(ctx context.Context, projectID, id string) (*AlertRead, error) {
	out, err := callOpenAPI[openapi.AlertWithLastRun](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetAlertV1ProjectsProjectIdAlertsAlertIdGetRequest(server, projectID, id)
	})
	if err != nil {
		return nil, err
	}
	read, err := alertReadFromWithLastRun(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) UpdateAlert(ctx context.Context, projectID, id string, in AlertUpdate) (*AlertRead, error) {
	body := openapi.AlertUpdate{
		Name:           in.Name,
		Description:    in.Description,
		TimeWindow:     in.TimeWindow,
		Frequency:      in.Frequency,
		Watermark:      in.Watermark,
		Active:         in.Active,
		Query:          in.Query,
		Environments:   in.Environments,
		InstancePolicy: nullableFromTriState(in.InstancePolicy, alertInstancePolicyToOpenAPI),
	}
	if in.ChannelAssignments != nil {
		assignments := alertChannelAssignmentsToOpenAPI(*in.ChannelAssignments)
		body.ChannelAssignments = &assignments
	}
	if in.NotifyWhen != nil {
		nw := openapi.AlertUpdateNotifyWhen(*in.NotifyWhen)
		body.NotifyWhen = &nw
	}
	out, err := callOpenAPI[openapi.AlertSaveResult](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateAlertV1ProjectsProjectIdAlertsAlertIdPutRequest(server, projectID, id, body)
	})
	if err != nil {
		return nil, err
	}
	read, err := alertReadFromSaveResult(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) DeleteAlert(ctx context.Context, projectID, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteAlertV1ProjectsProjectIdAlertsAlertIdDeleteRequest(server, projectID, id)
	})
}

func (c *APIClient) ListAlerts(ctx context.Context, projectID string) ([]AlertRead, error) {
	items, err := listOpenAPI[openapi.AlertWithLastRun](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewListAlertsV1ProjectsProjectIdAlertsGetRequest(server, projectID)
	})
	if err != nil {
		return nil, err
	}
	out := make([]AlertRead, len(items))
	for i, a := range items {
		read, err := alertReadFromWithLastRun(a)
		if err != nil {
			return nil, err
		}
		out[i] = read
	}
	return out, nil
}
