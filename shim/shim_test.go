// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package shim_test

import (
	"net/http"
	"testing"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
	"github.com/pydantic/terraform-provider-logfire/shim"
)

func TestShimWithUserAgent(t *testing.T) {
	t.Parallel()

	const wantUA = "pulumi-logfire/0.4.0 terraform-provider-logfire/0.3.3"

	var gotUA string
	srv := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))

	p := shim.New("0.3.3", shim.WithUserAgent(wantUA))()

	ctx := t.Context()
	var schemaResp fwprovider.SchemaResponse
	p.Schema(ctx, fwprovider.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("Schema returned diagnostics: %v", schemaResp.Diagnostics)
	}

	raw := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"base_url":       tftypes.NewValue(tftypes.String, srv.URL),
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
		t.Fatalf("Configure returned diagnostics: %v", confResp.Diagnostics)
	}

	apiClient, ok := confResp.ResourceData.(*client.APIClient)
	if !ok {
		t.Fatalf("ResourceData = %T, want *client.APIClient", confResp.ResourceData)
	}
	if _, err := apiClient.ListProjects(ctx); err != nil {
		t.Fatalf("ListProjects() error = %v", err)
	}
	if gotUA != wantUA {
		t.Fatalf("User-Agent = %q, want %q", gotUA, wantUA)
	}
}
