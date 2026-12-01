// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

type ChannelConfigBase struct {
	Type string `json:"type"`
}

type WebhookConfig struct {
	ChannelConfigBase
	Format *string `json:"format,omitempty"`
	URL    *string `json:"url,omitempty"`
}

type EmailConfig struct {
	ChannelConfigBase
	Recipients []string `json:"recipients"`
}

type OpsgenieConfig struct {
	ChannelConfigBase
	AuthKey *string `json:"auth_key,omitempty"`
	BaseURL *string `json:"base_url,omitempty"`
}

type PagerdutyConfig struct {
	ChannelConfigBase
	RoutingKey *string `json:"routing_key,omitempty"`
	Region     *string `json:"region,omitempty"`
}

type SlackIntegrationConfig struct {
	ChannelConfigBase
	InstallID          *string `json:"install_id,omitempty"`
	ChannelID          *string `json:"channel_id,omitempty"`
	IncludeAgentPrompt *bool   `json:"include_agent_prompt,omitempty"`
}

// PagerdutyIntegrationConfig pages through the organization's installed Logfire
// PagerDuty App. Unlike PagerdutyConfig it holds no credential: the backend
// resolves the approved service's integration key from the installation at send
// time.
type PagerdutyIntegrationConfig struct {
	ChannelConfigBase
	InstallID *string `json:"install_id,omitempty"`
	ServiceID *string `json:"service_id,omitempty"`
}

type ChannelConfig struct {
	Type               string   `json:"type"`
	Format             *string  `json:"format,omitempty"`
	URL                *string  `json:"url,omitempty"`
	Recipients         []string `json:"recipients,omitempty"`
	AuthKey            *string  `json:"auth_key,omitempty"`
	BaseURL            *string  `json:"base_url,omitempty"`
	RoutingKey         *string  `json:"routing_key,omitempty"`
	Region             *string  `json:"region,omitempty"`
	InstallID          *string  `json:"install_id,omitempty"`
	ChannelID          *string  `json:"channel_id,omitempty"`
	ServiceID          *string  `json:"service_id,omitempty"`
	IncludeAgentPrompt *bool    `json:"include_agent_prompt,omitempty"`
}

type ChannelRead struct {
	ID             string        `json:"id"`
	OrganizationID string        `json:"organization_id"`
	Label          string        `json:"label"`
	Active         bool          `json:"active"`
	CreatedAt      string        `json:"created_at"`
	UpdatedAt      *string       `json:"updated_at"`
	CreatedByName  *string       `json:"created_by_name"`
	UpdatedByName  *string       `json:"updated_by_name"`
	Config         ChannelConfig `json:"config"`
}

// ChannelCreate.Config and ChannelUpdate.Config hold a WebhookConfig,
// EmailConfig, OpsgenieConfig, PagerdutyConfig, PagerdutyIntegrationConfig, or
// SlackIntegrationConfig.
type ChannelCreate struct {
	Label  string `json:"label"`
	Config any    `json:"config"`
}

type ChannelUpdate struct {
	Label  NullableField[string] `json:"label,omitzero"`
	Config any                   `json:"config,omitempty"`
	Active NullableField[bool]   `json:"active,omitzero"`
}

func (c *APIClient) CreateChannel(ctx context.Context, in ChannelCreate) (*ChannelRead, error) {
	return create[ChannelRead](ctx, c, apiPath("channels"), in, http.StatusCreated)
}

func (c *APIClient) ListChannels(ctx context.Context) ([]ChannelRead, error) {
	return list[ChannelRead](ctx, c, apiPath("channels"))
}

func (c *APIClient) GetChannel(ctx context.Context, id string) (*ChannelRead, error) {
	return request[ChannelRead](ctx, c, http.MethodGet, apiPath("channels", id), nil)
}

func (c *APIClient) UpdateChannel(ctx context.Context, id string, in ChannelUpdate) (*ChannelRead, error) {
	return request[ChannelRead](ctx, c, http.MethodPut, apiPath("channels", id), in)
}

func (c *APIClient) DeleteChannel(ctx context.Context, id string) error {
	return c.remove(ctx, apiPath("channels", id))
}
