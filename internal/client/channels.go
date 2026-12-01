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

func nonEmptyStringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func channelConfigFromDiscriminator(value any, disc string, err error) ChannelConfig {
	if err != nil {
		return ChannelConfig{Type: disc}
	}
	switch v := value.(type) {
	case openapi.Webhook:
		return ChannelConfig{
			Type:   string(v.Type),
			Format: nonEmptyStringPtr(string(v.Format)),
			URL:    nonEmptyStringPtr(v.Url),
		}
	case openapi.Email:
		return ChannelConfig{
			Type:       string(v.Type),
			Recipients: v.Recipients,
		}
	case openapi.Opsgenie:
		return ChannelConfig{
			Type:    string(v.Type),
			AuthKey: nonEmptyStringPtr(v.AuthKey),
			BaseURL: v.BaseUrl,
		}
	case openapi.Pagerduty:
		var region *string
		if v.Region != nil {
			r := string(*v.Region)
			region = &r
		}
		return ChannelConfig{
			Type:       string(v.Type),
			RoutingKey: nonEmptyStringPtr(v.RoutingKey),
			Region:     region,
		}
	case openapi.PagerdutyIntegration:
		return ChannelConfig{
			Type:      string(v.Type),
			InstallID: nonEmptyStringPtr(v.InstallId),
			ServiceID: nonEmptyStringPtr(v.ServiceId),
		}
	case openapi.SlackIntegration:
		return ChannelConfig{
			Type:               string(v.Type),
			InstallID:          nonEmptyStringPtr(v.InstallId),
			ChannelID:          nonEmptyStringPtr(v.ChannelId),
			IncludeAgentPrompt: v.IncludeAgentPrompt,
		}
	case openapi.Notification:
		return ChannelConfig{Type: string(v.Type)}
	case openapi.WebPush:
		return ChannelConfig{Type: string(v.Type)}
	default:
		return ChannelConfig{Type: disc}
	}
}

func channelConfigFromReadUnion(cfg openapi.ChannelRead_Config) ChannelConfig {
	disc, _ := cfg.Discriminator()
	val, err := cfg.ValueByDiscriminator()
	return channelConfigFromDiscriminator(val, disc, err)
}

func channelConfigFromAlertUnion(cfg openapi.AlertChannelRead_Config) ChannelConfig {
	disc, _ := cfg.Discriminator()
	val, err := cfg.ValueByDiscriminator()
	return channelConfigFromDiscriminator(val, disc, err)
}

func channelReadFromOpenAPI(ch openapi.ChannelRead) ChannelRead {
	return ChannelRead{
		ID:             ch.Id,
		OrganizationID: ch.OrganizationId,
		Label:          ch.Label,
		Active:         ch.Active,
		CreatedAt:      ch.CreatedAt,
		UpdatedAt:      nullablePtr(ch.UpdatedAt),
		CreatedByName:  nullablePtr(ch.CreatedByName),
		UpdatedByName:  nullablePtr(ch.UpdatedByName),
		Config:         channelConfigFromReadUnion(ch.Config),
	}
}

func channelCreateConfigToOpenAPI(cfg any) (openapi.ChannelCreate_Config, error) {
	var out openapi.ChannelCreate_Config
	switch v := cfg.(type) {
	case WebhookConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *WebhookConfig:
		return out, out.FromWebhook(openapi.Webhook{
			Type:   openapi.WebhookType(v.Type),
			Format: openapi.WebhookFormat(derefString(v.Format)),
			Url:    derefString(v.URL),
		})
	case EmailConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *EmailConfig:
		return out, out.FromEmail(openapi.Email{
			Type:       openapi.EmailType(v.Type),
			Recipients: v.Recipients,
		})
	case OpsgenieConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *OpsgenieConfig:
		return out, out.FromOpsgenie(openapi.Opsgenie{
			Type:    openapi.OpsgenieType(v.Type),
			AuthKey: derefString(v.AuthKey),
			BaseUrl: v.BaseURL,
		})
	case PagerdutyConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *PagerdutyConfig:
		var region *openapi.PagerdutyRegion
		if v.Region != nil {
			r := openapi.PagerdutyRegion(*v.Region)
			region = &r
		}
		return out, out.FromPagerduty(openapi.Pagerduty{
			Type:       openapi.PagerdutyType(v.Type),
			RoutingKey: derefString(v.RoutingKey),
			Region:     region,
		})
	case PagerdutyIntegrationConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *PagerdutyIntegrationConfig:
		return out, out.FromPagerdutyIntegration(openapi.PagerdutyIntegration{
			Type:      openapi.PagerdutyIntegrationType(v.Type),
			InstallId: derefString(v.InstallID),
			ServiceId: derefString(v.ServiceID),
		})
	case SlackIntegrationConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *SlackIntegrationConfig:
		return out, out.FromSlackIntegration(openapi.SlackIntegration{
			Type:               openapi.SlackIntegrationType(v.Type),
			InstallId:          derefString(v.InstallID),
			ChannelId:          derefString(v.ChannelID),
			IncludeAgentPrompt: v.IncludeAgentPrompt,
		})
	default:
		raw, err := json.Marshal(cfg)
		if err != nil {
			return out, fmt.Errorf("marshal channel config: %w", err)
		}
		return out, out.UnmarshalJSON(raw)
	}
}

func channelUpdateConfigToOpenAPI(cfg any) (openapi.ChannelUpdate_Config, error) {
	var out openapi.ChannelUpdate_Config
	switch v := cfg.(type) {
	case WebhookConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *WebhookConfig:
		return out, out.FromWebhookUpdate(openapi.WebhookUpdate{
			Type:   openapi.WebhookUpdateType(v.Type),
			Format: openapi.WebhookFormat(derefString(v.Format)),
			Url:    derefString(v.URL),
		})
	case EmailConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *EmailConfig:
		return out, out.FromEmail(openapi.Email{
			Type:       openapi.EmailType(v.Type),
			Recipients: v.Recipients,
		})
	case OpsgenieConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *OpsgenieConfig:
		return out, out.FromOpsgenie(openapi.Opsgenie{
			Type:    openapi.OpsgenieType(v.Type),
			AuthKey: derefString(v.AuthKey),
			BaseUrl: v.BaseURL,
		})
	case PagerdutyConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *PagerdutyConfig:
		var region *openapi.PagerdutyRegion
		if v.Region != nil {
			r := openapi.PagerdutyRegion(*v.Region)
			region = &r
		}
		return out, out.FromPagerduty(openapi.Pagerduty{
			Type:       openapi.PagerdutyType(v.Type),
			RoutingKey: derefString(v.RoutingKey),
			Region:     region,
		})
	case PagerdutyIntegrationConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *PagerdutyIntegrationConfig:
		return out, out.FromPagerdutyIntegration(openapi.PagerdutyIntegration{
			Type:      openapi.PagerdutyIntegrationType(v.Type),
			InstallId: derefString(v.InstallID),
			ServiceId: derefString(v.ServiceID),
		})
	case SlackIntegrationConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *SlackIntegrationConfig:
		return out, out.FromSlackIntegration(openapi.SlackIntegration{
			Type:               openapi.SlackIntegrationType(v.Type),
			InstallId:          derefString(v.InstallID),
			ChannelId:          derefString(v.ChannelID),
			IncludeAgentPrompt: v.IncludeAgentPrompt,
		})
	default:
		raw, err := json.Marshal(cfg)
		if err != nil {
			return out, fmt.Errorf("marshal channel config: %w", err)
		}
		return out, out.UnmarshalJSON(raw)
	}
}

func (c *APIClient) CreateChannel(ctx context.Context, in ChannelCreate) (*ChannelRead, error) {
	cfg, err := channelCreateConfigToOpenAPI(in.Config)
	if err != nil {
		return nil, err
	}
	body := openapi.ChannelCreate{
		Label:  in.Label,
		Config: cfg,
	}
	out, err := createOpenAPI[openapi.ChannelRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateChannelV1ChannelsPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	read := channelReadFromOpenAPI(*out)
	return &read, nil
}

func (c *APIClient) ListChannels(ctx context.Context) ([]ChannelRead, error) {
	items, err := listOpenAPI[openapi.ChannelRead](ctx, c, openapi.NewListChannelsV1ChannelsGetRequest)
	if err != nil {
		return nil, err
	}
	out := make([]ChannelRead, len(items))
	for i, ch := range items {
		out[i] = channelReadFromOpenAPI(ch)
	}
	return out, nil
}

func (c *APIClient) GetChannel(ctx context.Context, id string) (*ChannelRead, error) {
	out, err := callOpenAPI[openapi.ChannelRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetChannelV1ChannelsChannelIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read := channelReadFromOpenAPI(*out)
	return &read, nil
}

func (c *APIClient) UpdateChannel(ctx context.Context, id string, in ChannelUpdate) (*ChannelRead, error) {
	body := openapi.ChannelUpdate{
		Label:  nullableFromTriState(in.Label, identity[string]),
		Active: nullableFromTriState(in.Active, identity[bool]),
	}
	if in.Config != nil {
		cfg, err := channelUpdateConfigToOpenAPI(in.Config)
		if err != nil {
			return nil, err
		}
		body.Config = nullable.NewNullableWithValue(cfg)
	}
	out, err := callOpenAPI[openapi.ChannelRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateChannelV1ChannelsChannelIdPutRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	read := channelReadFromOpenAPI(*out)
	return &read, nil
}

func (c *APIClient) DeleteChannel(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteChannelV1ChannelsChannelIdDeleteRequest(server, id)
	})
}
