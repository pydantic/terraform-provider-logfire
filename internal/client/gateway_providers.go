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

// GatewayProviderCredentials contains a write-only upstream API key or service
// account key.
type GatewayProviderCredentials struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// GatewayProviderConfig is the write form of vendor configuration, carrying
// write-only credentials and the optional Bedrock, Azure, or Vertex endpoint
// selection.
type GatewayProviderConfig struct {
	Credentials *GatewayProviderCredentials `json:"credentials,omitempty"`
	API         string                      `json:"api,omitempty"`
	Region      string                      `json:"region,omitempty"`
	Endpoint    string                      `json:"endpoint,omitempty"`
}

// GatewayProviderConfigRead is the credential-free read form of vendor
// configuration returned by the API.
type GatewayProviderConfigRead struct {
	API      string `json:"api,omitempty"`
	Region   string `json:"region,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
}

// GatewayProviderVendor identifies the upstream vendor and its write-side
// configuration.
type GatewayProviderVendor struct {
	Vendor string                 `json:"vendor"`
	Config *GatewayProviderConfig `json:"config,omitempty"`
}

// GatewayProviderVendorRead identifies the upstream vendor and its
// credential-free public configuration.
type GatewayProviderVendorRead struct {
	Vendor string                     `json:"vendor"`
	Config *GatewayProviderConfigRead `json:"config,omitempty"`
}

// GatewayProviderPricing controls whether requests require known pricing.
type GatewayProviderPricing struct {
	Required bool `json:"required"`
}

// GatewayProviderRead is the credential-free public provider representation.
type GatewayProviderRead struct {
	ID        string                    `json:"id"`
	Slug      string                    `json:"slug"`
	Provider  GatewayProviderVendorRead `json:"provider"`
	Pricing   GatewayProviderPricing    `json:"pricing"`
	CreatedAt string                    `json:"created_at"`
}

// GatewayProviderCreate creates an organization-owned provider.
type GatewayProviderCreate struct {
	Slug     string                 `json:"slug"`
	Provider GatewayProviderVendor  `json:"provider"`
	Pricing  GatewayProviderPricing `json:"pricing"`
}

// GatewayProviderUpdate changes credentials, pricing, or endpoint settings.
type GatewayProviderUpdate struct {
	Provider *GatewayProviderVendor `json:"provider,omitempty"`
	Pricing  GatewayProviderPricing `json:"pricing"`
}

const gatewayProvidersPath = "/api/v1/gateway/providers/"

func apiKeyCredentialsToOpenAPI(c *GatewayProviderCredentials) openapi.ApiKeyCredentials {
	if c == nil {
		return openapi.ApiKeyCredentials{}
	}
	v := c.Value
	return openapi.ApiKeyCredentials{
		Type:  openapi.ApiKeyCredentialsType(c.Type),
		Value: &v,
	}
}

func azureCredentialsToOpenAPI(c *GatewayProviderCredentials) openapi.AzureApiKeyCredentials {
	if c == nil {
		return openapi.AzureApiKeyCredentials{}
	}
	v := c.Value
	return openapi.AzureApiKeyCredentials{
		Type:  openapi.AzureApiKeyCredentialsType(c.Type),
		Value: &v,
	}
}

func googleVertexCredentialsToOpenAPI(c *GatewayProviderCredentials) openapi.GoogleServiceAccountJsonCredentials {
	if c == nil {
		return openapi.GoogleServiceAccountJsonCredentials{}
	}
	v := c.Value
	return openapi.GoogleServiceAccountJsonCredentials{
		Type:  openapi.GoogleServiceAccountJsonCredentialsType(c.Type),
		Value: &v,
	}
}

func gatewayProviderCreateVendorToOpenAPI(v GatewayProviderVendor) (openapi.GatewayProviderCreate_Provider, error) {
	var out openapi.GatewayProviderCreate_Provider
	var cfg GatewayProviderConfig
	if v.Config != nil {
		cfg = *v.Config
	}
	switch v.Vendor {
	case "azure":
		return out, out.FromAzureProvider(openapi.AzureProvider{
			Vendor: openapi.AzureProviderVendor(v.Vendor),
			Config: openapi.AzureProviderConfig{
				Credentials: azureCredentialsToOpenAPI(cfg.Credentials),
				Endpoint:    cfg.Endpoint,
			},
		})
	case "bedrock":
		return out, out.FromBedrockProvider(openapi.BedrockProvider{
			Vendor: openapi.BedrockProviderVendor(v.Vendor),
			Config: openapi.BedrockProviderConfig{
				Api:         openapi.BedrockProviderConfigApi(cfg.API),
				Credentials: apiKeyCredentialsToOpenAPI(cfg.Credentials),
				Region:      cfg.Region,
			},
		})
	case "google-vertex":
		return out, out.FromGoogleVertexProvider(openapi.GoogleVertexProvider{
			Vendor: openapi.GoogleVertexProviderVendor(v.Vendor),
			Config: openapi.GoogleVertexProviderConfig{
				Credentials: googleVertexCredentialsToOpenAPI(cfg.Credentials),
				Endpoint:    cfg.Endpoint,
			},
		})
	default:
		return out, out.FromFixedApiKeyProvider(openapi.FixedApiKeyProvider{
			Vendor: openapi.FixedApiKeyProviderVendor(v.Vendor),
			Config: openapi.FixedApiKeyProviderConfig{
				Credentials: apiKeyCredentialsToOpenAPI(cfg.Credentials),
			},
		})
	}
}

func gatewayProviderPatchVendorToOpenAPI(v GatewayProviderVendor) (openapi.GatewayProviderConfigurationUpdate_Provider, error) {
	var out openapi.GatewayProviderConfigurationUpdate_Provider
	var cfg GatewayProviderConfig
	if v.Config != nil {
		cfg = *v.Config
	}
	switch v.Vendor {
	case "azure":
		return out, out.FromAzureProviderPatch(openapi.AzureProviderPatch{
			Vendor: openapi.AzureProviderPatchVendor(v.Vendor),
			Config: openapi.AzureProviderPatchConfig{
				Credentials: azureCredentialsToOpenAPI(cfg.Credentials),
				Endpoint:    nonEmptyStringPtr(cfg.Endpoint),
			},
		})
	case "bedrock":
		var patchCfg openapi.BedrockProviderPatch_Config
		var err error
		switch {
		case cfg.Credentials != nil:
			var api *openapi.BedrockCredentialsProviderPatchConfigApi
			if cfg.API != "" {
				a := openapi.BedrockCredentialsProviderPatchConfigApi(cfg.API)
				api = &a
			}
			err = patchCfg.FromBedrockCredentialsProviderPatchConfig(openapi.BedrockCredentialsProviderPatchConfig{
				Credentials: apiKeyCredentialsToOpenAPI(cfg.Credentials),
				Api:         api,
				Region:      nonEmptyStringPtr(cfg.Region),
			})
		case cfg.Region != "":
			var api *openapi.BedrockRegionProviderPatchConfigApi
			if cfg.API != "" {
				a := openapi.BedrockRegionProviderPatchConfigApi(cfg.API)
				api = &a
			}
			err = patchCfg.FromBedrockRegionProviderPatchConfig(openapi.BedrockRegionProviderPatchConfig{
				Region: cfg.Region,
				Api:    api,
			})
		default:
			err = patchCfg.FromBedrockApiProviderPatchConfig(openapi.BedrockApiProviderPatchConfig{
				Api: openapi.BedrockApiProviderPatchConfigApi(cfg.API),
			})
		}
		if err != nil {
			return out, fmt.Errorf("encode bedrock provider patch config: %w", err)
		}
		return out, out.FromBedrockProviderPatch(openapi.BedrockProviderPatch{
			Vendor: openapi.BedrockProviderPatchVendor(v.Vendor),
			Config: patchCfg,
		})
	case "google-vertex":
		return out, out.FromGoogleVertexProviderPatch(openapi.GoogleVertexProviderPatch{
			Vendor: openapi.GoogleVertexProviderPatchVendor(v.Vendor),
			Config: openapi.GoogleVertexProviderPatchConfig{
				Credentials: googleVertexCredentialsToOpenAPI(cfg.Credentials),
				Endpoint:    nonEmptyStringPtr(cfg.Endpoint),
			},
		})
	default:
		return out, out.FromFixedApiKeyProviderPatch(openapi.FixedApiKeyProviderPatch{
			Vendor: openapi.FixedApiKeyProviderPatchVendor(v.Vendor),
			Config: openapi.FixedApiKeyProviderPatchConfig{
				Credentials: apiKeyCredentialsToOpenAPI(cfg.Credentials),
			},
		})
	}
}

func gatewayProviderReadFromOpenAPI(p openapi.GatewayProviderRead) (GatewayProviderRead, error) {
	disc, err := p.Provider.Discriminator()
	if err != nil {
		return GatewayProviderRead{}, fmt.Errorf("decode gateway provider discriminator: %w", err)
	}
	var vendor GatewayProviderVendorRead
	val, err := p.Provider.ValueByDiscriminator()
	if err != nil {
		if !isUnknownDiscriminatorError(err) {
			return GatewayProviderRead{}, fmt.Errorf("decode gateway provider %q: %w", disc, err)
		}
		raw, merr := p.Provider.MarshalJSON()
		if merr != nil {
			return GatewayProviderRead{}, fmt.Errorf("marshal gateway provider %q: %w", disc, merr)
		}
		if uerr := json.Unmarshal(raw, &vendor); uerr != nil {
			return GatewayProviderRead{}, fmt.Errorf("decode gateway provider %q: %w", disc, uerr)
		}
	} else {
		switch v := val.(type) {
		case openapi.AzureProviderRead:
			vendor = GatewayProviderVendorRead{
				Vendor: string(v.Vendor),
				Config: &GatewayProviderConfigRead{Endpoint: v.Config.Endpoint},
			}
		case openapi.BedrockProviderRead:
			vendor = GatewayProviderVendorRead{
				Vendor: string(v.Vendor),
				Config: &GatewayProviderConfigRead{
					API:    string(v.Config.Api),
					Region: v.Config.Region,
				},
			}
		case openapi.GoogleVertexProviderRead:
			vendor = GatewayProviderVendorRead{
				Vendor: string(v.Vendor),
				Config: &GatewayProviderConfigRead{Endpoint: v.Config.Endpoint},
			}
		case openapi.FixedApiKeyProviderRead:
			vendor = GatewayProviderVendorRead{
				Vendor: string(v.Vendor),
			}
		default:
			return GatewayProviderRead{}, fmt.Errorf("unexpected gateway provider variant %T for %q", val, disc)
		}
	}
	return GatewayProviderRead{
		ID:        p.Id,
		Slug:      p.Slug,
		Provider:  vendor,
		Pricing:   GatewayProviderPricing{Required: p.Pricing.Required},
		CreatedAt: p.CreatedAt,
	}, nil
}

// CreateGatewayProvider sends one create attempt because POST is not
// idempotent. Any echoed credential is redacted from error responses while
// preserving the rest of the error detail.
func (c *APIClient) CreateGatewayProvider(ctx context.Context, in GatewayProviderCreate) (*GatewayProviderRead, error) {
	ctx = WithRedactedSecrets(ctx, gatewayProviderSecret(&in.Provider))
	provider, err := gatewayProviderCreateVendorToOpenAPI(in.Provider)
	if err != nil {
		return nil, redactError(ctx, err)
	}
	body := openapi.GatewayProviderCreate{
		Slug:     in.Slug,
		Provider: provider,
		Pricing:  &openapi.GatewayProviderPricingInput{Required: in.Pricing.Required},
	}
	out, err := createOpenAPI[openapi.GatewayProviderRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewCreateGatewayProviderV1GatewayProvidersPostRequest(server, body)
	}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	read, err := gatewayProviderReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (c *APIClient) GetGatewayProvider(ctx context.Context, id string) (*GatewayProviderRead, error) {
	out, err := callOpenAPI[openapi.GatewayProviderRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewGetGatewayProviderV1GatewayProvidersProviderIdGetRequest(server, id)
	})
	if err != nil {
		return nil, err
	}
	read, err := gatewayProviderReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// ListGatewayProviders returns every provider owned by the authenticated
// organization, following the list endpoint's keyset pagination. A 404 means
// the instance predates the Gateway provider management API, because on the
// public API this route has no 404 of its own (unknown ids live under /{id}/).
// It maps to an upgrade hint rather than a bare API error.
func (c *APIClient) ListGatewayProviders(ctx context.Context) ([]GatewayProviderRead, error) {
	limit := int64(100)
	all, err := listOpenAPIPages[openapi.GatewayProvidersPage, GatewayProviderRead](
		ctx, c,
		func(server string, cursor *string) (*http.Request, error) {
			return openapi.NewListGatewayProvidersV1GatewayProvidersGetRequest(
				server,
				&openapi.ListGatewayProvidersV1GatewayProvidersGetParams{Limit: &limit, Cursor: cursor},
			)
		},
		func(page *openapi.GatewayProvidersPage) ([]GatewayProviderRead, *string, error) {
			items := make([]GatewayProviderRead, len(page.Providers))
			for i, p := range page.Providers {
				read, err := gatewayProviderReadFromOpenAPI(p)
				if err != nil {
					return nil, nil, err
				}
				items[i] = read
			}
			return items, nullablePtr(page.NextCursor), nil
		},
	)
	if err != nil {
		return nil, unavailableIfNotFound(err,
			http.MethodGet, gatewayProvidersPath,
			"v2026-08-12.01", "logfire-0.13.40")
	}
	return all, nil
}

// FindGatewayProviderBySlug lists the organization's providers and returns the
// one whose slug matches. It mirrors the name-based imports of projects and
// organizations so provider imports do not require knowing the UUID upfront.
func (c *APIClient) FindGatewayProviderBySlug(ctx context.Context, slug string) (*GatewayProviderRead, error) {
	providers, err := c.ListGatewayProviders(ctx)
	if err != nil {
		return nil, err
	}
	for i := range providers {
		if providers[i].Slug == slug {
			return &providers[i], nil
		}
	}
	return nil, &APIError{
		StatusCode: http.StatusNotFound,
		Message:    fmt.Sprintf("Gateway provider with slug %q not found in the credential's organization", slug),
	}
}

// UpdateGatewayProvider patches a provider without changing its slug or vendor.
// Any credential in the patch or in storedSecrets is redacted from error
// responses while preserving the rest of the error detail.
func (c *APIClient) UpdateGatewayProvider(ctx context.Context, id string, in GatewayProviderUpdate, storedSecrets ...*string) (*GatewayProviderRead, error) {
	if secret := gatewayProviderSecret(in.Provider); secret != nil {
		storedSecrets = append(storedSecrets, secret)
	}
	ctx = WithRedactedSecrets(ctx, storedSecrets...)
	var body openapi.UpdateGatewayProviderV1GatewayProvidersProviderIdPatchJSONBody
	pricing := openapi.GatewayProviderPricingInput{Required: in.Pricing.Required}
	if in.Provider == nil {
		if err := body.FromGatewayProviderPricingUpdate(openapi.GatewayProviderPricingUpdate{
			Pricing: pricing,
		}); err != nil {
			return nil, redactError(ctx, fmt.Errorf("encode gateway provider pricing update: %w", err))
		}
	} else {
		vendor, err := gatewayProviderPatchVendorToOpenAPI(*in.Provider)
		if err != nil {
			return nil, redactError(ctx, err)
		}
		if err := body.FromGatewayProviderConfigurationUpdate(openapi.GatewayProviderConfigurationUpdate{
			Pricing:  &pricing,
			Provider: vendor,
		}); err != nil {
			return nil, redactError(ctx, fmt.Errorf("encode gateway provider update: %w", err))
		}
	}
	out, err := callOpenAPI[openapi.GatewayProviderRead](ctx, c, func(server string) (*http.Request, error) {
		return openapi.NewUpdateGatewayProviderV1GatewayProvidersProviderIdPatchRequest(
			server, id, openapi.UpdateGatewayProviderV1GatewayProvidersProviderIdPatchJSONRequestBody(body))
	})
	if err != nil {
		return nil, err
	}
	read, err := gatewayProviderReadFromOpenAPI(*out)
	if err != nil {
		return nil, err
	}
	return &read, nil
}

// DeleteGatewayProvider idempotently deletes a provider and refreshes Gateway
// configuration.
func (c *APIClient) DeleteGatewayProvider(ctx context.Context, id string) error {
	return c.execOpenAPI(ctx, func(server string) (*http.Request, error) {
		return openapi.NewDeleteGatewayProviderV1GatewayProvidersProviderIdDeleteRequest(server, id)
	})
}

func gatewayProviderSecret(v *GatewayProviderVendor) *string {
	if v == nil || v.Config == nil || v.Config.Credentials == nil || v.Config.Credentials.Value == "" {
		return nil
	}
	value := v.Config.Credentials.Value
	return &value
}
