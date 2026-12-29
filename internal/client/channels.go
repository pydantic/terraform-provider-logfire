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

type channelConfigReadUnion interface {
	Discriminator() (string, error)
	ValueByDiscriminator() (any, error)
	MarshalJSON() ([]byte, error)
}

func channelConfigFromReadUnion(cfg channelConfigReadUnion) (ChannelConfig, error) {
	disc, err := cfg.Discriminator()
	if err != nil {
		return ChannelConfig{}, fmt.Errorf("decode channel config discriminator: %w", err)
	}
	val, err := cfg.ValueByDiscriminator()
	if err != nil {
		if isUnknownDiscriminatorError(err) {
			raw, merr := cfg.MarshalJSON()
			if merr != nil {
				return ChannelConfig{}, fmt.Errorf("marshal channel config %q: %w", disc, merr)
			}
			var out ChannelConfig
			if uerr := json.Unmarshal(raw, &out); uerr != nil {
				return ChannelConfig{}, fmt.Errorf("decode channel config %q: %w", disc, uerr)
			}
			return out, nil
		}
		return ChannelConfig{}, fmt.Errorf("decode channel config %q: %w", disc, err)
	}
	switch v := val.(type) {
	case openapi.Webhook:
		return ChannelConfig{
			Type:   string(v.Type),
			Format: nonEmptyStringPtr(string(v.Format)),
			URL:    nonEmptyStringPtr(v.Url),
		}, nil
	case openapi.Email:
		return ChannelConfig{
			Type:       string(v.Type),
			Recipients: v.Recipients,
		}, nil
	case openapi.Opsgenie:
		return ChannelConfig{
			Type:    string(v.Type),
			AuthKey: nonEmptyStringPtr(v.AuthKey),
			BaseURL: v.BaseUrl,
		}, nil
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
		}, nil
	case openapi.PagerdutyIntegration:
		return ChannelConfig{
			Type:      string(v.Type),
			InstallID: nonEmptyStringPtr(v.InstallId),
			ServiceID: nonEmptyStringPtr(v.ServiceId),
		}, nil
	case openapi.SlackIntegration:
		return ChannelConfig{
			Type:               string(v.Type),
			InstallID:          nonEmptyStringPtr(v.InstallId),
			ChannelID:          nonEmptyStringPtr(v.ChannelId),
			IncludeAgentPrompt: v.IncludeAgentPrompt,
		}, nil
	case openapi.TeamsIntegration:
		return ChannelConfig{
			Type:      string(v.Type),
			InstallID: nonEmptyStringPtr(v.InstallId),
			ChannelID: nonEmptyStringPtr(v.ChannelId),
		}, nil
	case openapi.Notification:
		return ChannelConfig{Type: string(v.Type), Recipients: v.Recipients}, nil
	case openapi.WebPush:
		return ChannelConfig{Type: string(v.Type), Recipients: v.Recipients}, nil
	default:
		return ChannelConfig{}, fmt.Errorf("unexpected channel config variant %T for %q", val, disc)
	}
}

func channelReadFromOpenAPI(ch openapi.ChannelRead) (ChannelRead, error) {
	cfg, err := channelConfigFromReadUnion(ch.Config)
	if err != nil {
		return ChannelRead{}, err
	}
	return ChannelRead{
		ID:             ch.Id,
		OrganizationID: ch.OrganizationId,
		Label:          ch.Label,
		Active:         ch.Active,
		CreatedAt:      ch.CreatedAt,
		UpdatedAt:      nullablePtr(ch.UpdatedAt),
		CreatedByName:  nullablePtr(ch.CreatedByName),
		UpdatedByName:  nullablePtr(ch.UpdatedByName),
		Config:         cfg,
	}, nil
}

type channelConfigUnion interface {
	FromEmail(openapi.Email) error
	FromOpsgenie(openapi.Opsgenie) error
	FromPagerduty(openapi.Pagerduty) error
	FromPagerdutyIntegration(openapi.PagerdutyIntegration) error
	FromSlackIntegration(openapi.SlackIntegration) error
	UnmarshalJSON([]byte) error
}

func populateCommonChannelConfig(out channelConfigUnion, cfg any) error {
	switch v := cfg.(type) {
	case EmailConfig:
		return populateCommonChannelConfig(out, &v)
	case *EmailConfig:
		if v == nil {
			return fmt.Errorf("channel config is nil")
		}
		return out.FromEmail(openapi.Email{
			Type:       openapi.EmailType(v.Type),
			Recipients: v.Recipients,
		})
	case OpsgenieConfig:
		return populateCommonChannelConfig(out, &v)
	case *OpsgenieConfig:
		if v == nil {
			return fmt.Errorf("channel config is nil")
		}
		return out.FromOpsgenie(openapi.Opsgenie{
			Type:    openapi.OpsgenieType(v.Type),
			AuthKey: derefString(v.AuthKey),
			BaseUrl: v.BaseURL,
		})
	case PagerdutyConfig:
		return populateCommonChannelConfig(out, &v)
	case *PagerdutyConfig:
		if v == nil {
			return fmt.Errorf("channel config is nil")
		}
		var region *openapi.PagerdutyRegion
		if v.Region != nil {
			r := openapi.PagerdutyRegion(*v.Region)
			region = &r
		}
		return out.FromPagerduty(openapi.Pagerduty{
			Type:       openapi.PagerdutyType(v.Type),
			RoutingKey: derefString(v.RoutingKey),
			Region:     region,
		})
	case PagerdutyIntegrationConfig:
		return populateCommonChannelConfig(out, &v)
	case *PagerdutyIntegrationConfig:
		if v == nil {
			return fmt.Errorf("channel config is nil")
		}
		return out.FromPagerdutyIntegration(openapi.PagerdutyIntegration{
			Type:      openapi.PagerdutyIntegrationType(v.Type),
			InstallId: derefString(v.InstallID),
			ServiceId: derefString(v.ServiceID),
		})
	case SlackIntegrationConfig:
		return populateCommonChannelConfig(out, &v)
	case *SlackIntegrationConfig:
		if v == nil {
			return fmt.Errorf("channel config is nil")
		}
		return out.FromSlackIntegration(openapi.SlackIntegration{
			Type:               openapi.SlackIntegrationType(v.Type),
			InstallId:          derefString(v.InstallID),
			ChannelId:          derefString(v.ChannelID),
			IncludeAgentPrompt: v.IncludeAgentPrompt,
		})
	default:
		raw, err := json.Marshal(cfg)
		if err != nil {
			return fmt.Errorf("marshal channel config: %w", err)
		}
		return out.UnmarshalJSON(raw)
	}
}

func channelCreateConfigToOpenAPI(cfg any) (openapi.ChannelCreate_Config, error) {
	var out openapi.ChannelCreate_Config
	switch v := cfg.(type) {
	case WebhookConfig:
		return channelCreateConfigToOpenAPI(&v)
	case *WebhookConfig:
		if v == nil {
			return out, fmt.Errorf("channel config is nil")
		}
		return out, out.FromWebhook(openapi.Webhook{
			Type:   openapi.WebhookType(v.Type),
			Format: openapi.WebhookFormat(derefString(v.Format)),
			Url:    derefString(v.URL),
		})
	default:
		return out, populateCommonChannelConfig(&out, cfg)
	}
}

func channelUpdateConfigToOpenAPI(cfg any) (openapi.ChannelUpdate_Config, error) {
	var out openapi.ChannelUpdate_Config
	switch v := cfg.(type) {
	case WebhookConfig:
		return channelUpdateConfigToOpenAPI(&v)
	case *WebhookConfig:
		if v == nil {
			return out, fmt.Errorf("channel config is nil")
		}
		return out, out.FromWebhookUpdate(openapi.WebhookUpdate{
			Type:   openapi.WebhookUpdateType(v.Type),
			Format: openapi.WebhookFormat(derefString(v.Format)),
			Url:    derefString(v.URL),
		})
	default:
		return out, populateCommonChannelConfig(&out, cfg)
	}
}

func channelConfigSecrets(cfg any) []*string {
	switch v := cfg.(type) {
	case WebhookConfig:
		return []*string{v.URL}
	case *WebhookConfig:
		if v != nil {
			return []*string{v.URL}
		}
	case OpsgenieConfig:
		return []*string{v.AuthKey}
	case *OpsgenieConfig:
		if v != nil {
			return []*string{v.AuthKey}
		}
	case PagerdutyConfig:
		return []*string{v.RoutingKey}
	case *PagerdutyConfig:
		if v != nil {
			return []*string{v.RoutingKey}
		}
	case ChannelConfig:
		return []*string{v.URL, v.AuthKey, v.RoutingKey}
	case *ChannelConfig:
		if v != nil {
			return []*string{v.URL, v.AuthKey, v.RoutingKey}
		}
	}
	return nil
}

func (c *APIClient) CreateChannel(ctx context.Context, in ChannelCreate) (*ChannelRead, error) {
	ctx = WithRedactedSecrets(ctx, channelConfigSecrets(in.Config)...)
	cfg, err := channelCreateConfigToOpenAPI(in.Config)
	if err != nil {
		return nil, redactError(ctx, err)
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
	read, err := channelReadFromOpenAPI(*out)
	if err != nil {
		return nil, redactError(ctx, err)
	}
	return &read, nil
}

func (c *APIClient) ListChannels(ctx context.Context) ([]ChannelRead, error) {
	items, err := listOpenAPI[openapi.ChannelRead](ctx, c, openapi.NewListChannelsV1ChannelsGetRequest)
	if err != nil {
		return nil, err
	}
	out := make([]ChannelRead, len(items))
	for i, ch := range items {
		read, err := channelReadFromOpenAPI(ch)
		if err != nil {
			return nil, err
		}
		out[i] = read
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
	read, err := channelReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) UpdateChannel(ctx context.Context, id string, in ChannelUpdate) (*ChannelRead, error) {
	ctx = WithRedactedSecrets(ctx, channelConfigSecrets(in.Config)...)
	body := openapi.ChannelUpdate{
		Label:  nullableFromTriState(in.Label, identity[string]),
		Active: nullableFromTriState(in.Active, identity[bool]),
	}
	if in.Config != nil {
		cfg, err := channelUpdateConfigToOpenAPI(in.Config)
		if err != nil {
			return nil, redactError(ctx, err)
		}
		body.Config = nullable.NewNullableWithValue(cfg)
	}
	out, err := callOpenAPI[openapi.ChannelRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateChannelV1ChannelsChannelIdPutRequest(server, id, body)
	})
	if err != nil {
		return nil, err
	}
	read, err := channelReadFromOpenAPI(*out)
	if err != nil {
		return nil, redactError(ctx, err)
	}
	return &read, nil
}

func (c *APIClient) DeleteChannel(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteChannelV1ChannelsChannelIdDeleteRequest(server, id)
	})
}
