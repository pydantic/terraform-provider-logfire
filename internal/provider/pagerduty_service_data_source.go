// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"

	stringvalidator "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

type PagerDutyServiceDataSource struct {
	client *logclient.APIClient
}

type PagerDutyServiceDataSourceModel struct {
	AccountSubdomain   types.String `tfsdk:"account_subdomain"`
	Region             types.String `tfsdk:"region"`
	PagerDutyServiceID types.String `tfsdk:"pagerduty_service_id"`
	InstallID          types.String `tfsdk:"install_id"`
	ServiceID          types.String `tfsdk:"service_id"`
	ServiceName        types.String `tfsdk:"service_name"`
}

func (d *PagerDutyServiceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pagerduty_service"
}

func (d *PagerDutyServiceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Resolves a PagerDuty service approved through a Logfire connection to the IDs required by a `pagerduty-integration` channel. PagerDuty's external service ID is resolved to Logfire's internal installation and resource IDs. The provider API key requires the `organization:read_channel` scope.",
		Attributes: map[string]schema.Attribute{
			"account_subdomain": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "PagerDuty account subdomain, such as `acme` from `acme.pagerduty.com`.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 255)},
			},
			"region": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "PagerDuty account region (`us` or `eu`). Defaults to `us`.",
				Validators:          []validator.String{stringvalidator.OneOf("us", "eu")},
			},
			"pagerduty_service_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "PagerDuty's service ID, such as `PABC123`.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 255)},
			},
			"install_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Internal Logfire installation UUID for `logfire_channel.config.install_id`.",
			},
			"service_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Internal Logfire resource UUID for `logfire_channel.config.service_id`.",
			},
			"service_name": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "PagerDuty service name.",
			},
		},
	}
}

func (d *PagerDutyServiceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	d.client, _ = req.ProviderData.(*logclient.APIClient)
}

func (d *PagerDutyServiceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config PagerDutyServiceDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	region := "us"
	if !config.Region.IsNull() && !config.Region.IsUnknown() {
		region = config.Region.ValueString()
	}
	regionEnum := openapi.PagerdutyRegion(region)
	params := &openapi.GetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGetParams{
		AccountSubdomain: config.AccountSubdomain.ValueString(),
		Region:           &regionEnum,
	}
	rawResp, err := d.client.OpenAPI().GetPagerdutyServiceV1IntegrationsPagerdutyServicesPagerdutyServiceIdGet(ctx, config.PagerDutyServiceID.ValueString(), params)
	out, err := logclient.DecodeOpenAPIResponse[openapi.PagerDutyServiceView](
		ctx, http.MethodGet, "/api/v1/integrations/pagerduty/services/{pagerduty_service_id}/", rawResp, err, 200)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read PagerDuty service", err.Error())
		return
	}

	state := PagerDutyServiceDataSourceModel{
		AccountSubdomain:   config.AccountSubdomain,
		Region:             types.StringValue(region),
		PagerDutyServiceID: types.StringValue(out.PagerdutyServiceId),
		InstallID:          types.StringValue(out.InstallId),
		ServiceID:          types.StringValue(out.ServiceId),
		ServiceName:        types.StringValue(out.ServiceName),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
