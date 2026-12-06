// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestOrganizationResourceUpgradeStateV0ToV1(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	r := &OrganizationResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("Schema diagnostics: %v", schemaResp.Diagnostics)
	}
	if schemaResp.Schema.Version != 1 {
		t.Fatalf("Schema.Version = %d, want 1", schemaResp.Schema.Version)
	}
	if _, exists := schemaResp.Schema.Attributes["billing_email"]; exists {
		t.Fatalf("billing_email must be removed from v1 schema")
	}

	upgraders := r.UpgradeState(ctx)
	upgrader, ok := upgraders[0]
	if !ok {
		t.Fatalf("expected v0 state upgrader")
	}

	priorState := tfsdk.State{
		Schema: upgrader.PriorSchema,
		Raw:    tftypes.NewValue(upgrader.PriorSchema.Type().TerraformType(ctx), nil),
	}
	diags := priorState.Set(ctx, &organizationModelV0{
		ID:                 types.StringValue("018f45c0-3cab-7b2f-a8f7-8a0b55a70001"),
		Name:               types.StringValue("acme"),
		DisplayName:        types.StringValue("Acme Corp"),
		BillingEmail:       types.StringValue("billing@example.com"),
		GithubHandle:       types.StringValue("acme"),
		Location:           types.StringValue("NYC"),
		Avatar:             types.StringValue("https://example.com/a.png"),
		Description:        types.StringValue("test org"),
		HasAdminPanel:      types.BoolValue(false),
		GatewayEnabled:     types.BoolValue(true),
		AIEnabled:          types.BoolValue(true),
		CreatedAt:          types.StringValue("2026-01-01T00:00:00Z"),
		UpdatedAt:          types.StringValue("2026-01-02T00:00:00Z"),
		DeletionProtection: types.BoolValue(true),
	})
	if diags.HasError() {
		t.Fatalf("priorState.Set diagnostics: %v", diags)
	}

	upgradeResp := resource.UpgradeStateResponse{
		State: tfsdk.State{
			Schema: schemaResp.Schema,
			Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil),
		},
	}
	upgrader.StateUpgrader(ctx, resource.UpgradeStateRequest{State: &priorState}, &upgradeResp)
	if upgradeResp.Diagnostics.HasError() {
		t.Fatalf("UpgradeState diagnostics: %v", upgradeResp.Diagnostics)
	}

	var got OrganizationModel
	if diags := upgradeResp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("upgraded State.Get diagnostics: %v", diags)
	}
	if got.ID.ValueString() != "018f45c0-3cab-7b2f-a8f7-8a0b55a70001" ||
		got.Name.ValueString() != "acme" ||
		got.DisplayName.ValueString() != "Acme Corp" ||
		got.GithubHandle.ValueString() != "acme" ||
		got.Location.ValueString() != "NYC" ||
		got.Avatar.ValueString() != "https://example.com/a.png" ||
		got.Description.ValueString() != "test org" ||
		got.HasAdminPanel.ValueBool() != false ||
		got.GatewayEnabled.ValueBool() != true ||
		got.AIEnabled.ValueBool() != true ||
		got.CreatedAt.ValueString() != "2026-01-01T00:00:00Z" ||
		got.UpdatedAt.ValueString() != "2026-01-02T00:00:00Z" ||
		got.DeletionProtection.ValueBool() != true {
		t.Fatalf("unexpected upgraded OrganizationModel: %+v", got)
	}
}
