// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"
	"testing"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

func TestProviderUserAgent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		version           string
		opts              []Option
		wantUserAgent     string
		wantVersionHeader string
	}{
		{
			name:              "default with version",
			version:           "0.3.3",
			wantUserAgent:     "terraform-provider-logfire/0.3.3",
			wantVersionHeader: "0.3.3",
		},
		{
			name:              "default without version",
			version:           "",
			wantUserAgent:     "terraform-provider-logfire",
			wantVersionHeader: "",
		},
		{
			name:              "custom user agent from embedder",
			version:           "0.3.3",
			opts:              []Option{WithUserAgent("pulumi-logfire/0.4.0 terraform-provider-logfire/0.3.3")},
			wantUserAgent:     "pulumi-logfire/0.4.0 terraform-provider-logfire/0.3.3",
			wantVersionHeader: "0.3.3",
		},
		{
			name:              "custom user agent trims whitespace",
			version:           "0.3.3",
			opts:              []Option{WithUserAgent("  pulumi-logfire/0.4.0  ")},
			wantUserAgent:     "pulumi-logfire/0.4.0",
			wantVersionHeader: "0.3.3",
		},
		{
			name:              "blank custom user agent falls back to default",
			version:           "0.3.3",
			opts:              []Option{WithUserAgent("   ")},
			wantUserAgent:     "terraform-provider-logfire/0.3.3",
			wantVersionHeader: "0.3.3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var gotUA, gotVersion string
			srv := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotUA = r.Header.Get("User-Agent")
				gotVersion = r.Header.Get("X-Terraform-Provider-Version")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[]`))
			}))

			p := New(tt.version, tt.opts...)()
			apiClient := configureProviderForTest(t, p, srv.URL)
			if _, err := apiClient.ListProjects(t.Context()); err != nil {
				t.Fatalf("ListProjects() error = %v", err)
			}

			if gotUA != tt.wantUserAgent {
				t.Fatalf("User-Agent = %q, want %q", gotUA, tt.wantUserAgent)
			}
			if gotVersion != tt.wantVersionHeader {
				t.Fatalf("X-Terraform-Provider-Version = %q, want %q", gotVersion, tt.wantVersionHeader)
			}
		})
	}
}

func configureProviderForTest(t *testing.T, p fwprovider.Provider, baseURL string) *client.APIClient {
	t.Helper()

	ctx := context.Background()
	var schemaResp fwprovider.SchemaResponse
	p.Schema(ctx, fwprovider.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("Schema returned diagnostics: %s", diagnosticsString(schemaResp.Diagnostics))
	}

	raw := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"base_url":       tftypes.NewValue(tftypes.String, baseURL),
		"api_key":        tftypes.NewValue(tftypes.String, "test-api-key"),
		"organization":   tftypes.NewValue(tftypes.String, nil),
		"custom_headers": tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, nil),
	})

	var confResp fwprovider.ConfigureResponse
	p.Configure(ctx, fwprovider.ConfigureRequest{
		Config: tfsdk.Config{
			Schema: schemaResp.Schema,
			Raw:    raw,
		},
	}, &confResp)
	if confResp.Diagnostics.HasError() {
		t.Fatalf("Configure returned diagnostics: %s", diagnosticsString(confResp.Diagnostics))
	}

	apiClient, ok := confResp.ResourceData.(*client.APIClient)
	if !ok {
		t.Fatalf("ResourceData = %T, want *client.APIClient", confResp.ResourceData)
	}
	return apiClient
}
