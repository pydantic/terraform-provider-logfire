// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
)

// TestSchemaConventions enforces shared provider schema invariants across every
// resource registered on LogfireProvider so new resources stay consistent across
// Terraform, Pulumi, and Crossplane without manual checklists.
func TestSchemaConventions(t *testing.T) {
	// Legacy exceptions that predated the standard conventions. Do not add new
	// entries here; new resources should follow the standard schema conventions.
	legacyBlockResources := map[string]bool{
		"logfire_channel": true,
	}
	legacyNoImportResources := map[string]bool{
		"logfire_read_token":  true,
		"logfire_write_token": true,
	}
	usedLegacyBlock := map[string]bool{}
	usedLegacyNoImport := map[string]bool{}

	ctx := t.Context()
	p := New("test")()

	var provSchemaResp fwprovider.SchemaResponse
	p.Schema(ctx, fwprovider.SchemaRequest{}, &provSchemaResp)
	if provSchemaResp.Diagnostics.HasError() {
		t.Fatalf("provider Schema() diagnostics: %v", provSchemaResp.Diagnostics)
	}
	checkDescriptionToolNeutral(t, "provider", provSchemaResp.Schema.MarkdownDescription, provSchemaResp.Schema.Description)
	for attrName, attr := range provSchemaResp.Schema.Attributes {
		checkDescriptionToolNeutral(t, "provider."+attrName, attr.GetMarkdownDescription(), attr.GetDescription())
	}

	resources := p.Resources(ctx)
	if len(resources) == 0 {
		t.Fatal("provider registered no resources")
	}

	wantUseStateDesc := stringplanmodifier.UseStateForUnknown().Description(ctx)
	wantRequiresReplaceDesc := stringplanmodifier.RequiresReplace().Description(ctx)

	seenNames := make(map[string]bool, len(resources))
	for _, build := range resources {
		r := build()
		var meta fwresource.MetadataResponse
		r.Metadata(ctx, fwresource.MetadataRequest{ProviderTypeName: "logfire"}, &meta)
		typeName := meta.TypeName
		if typeName == "" || !strings.HasPrefix(typeName, "logfire_") {
			t.Fatalf("invalid resource type name %q", typeName)
		}
		if seenNames[typeName] {
			t.Fatalf("duplicate resource type name %q", typeName)
		}
		seenNames[typeName] = true

		t.Run(typeName, func(t *testing.T) {
			if _, ok := r.(fwresource.ResourceWithConfigure); !ok {
				t.Errorf("%s must implement resource.ResourceWithConfigure", typeName)
			}
			if _, hasImport := r.(fwresource.ResourceWithImportState); !hasImport {
				if legacyNoImportResources[typeName] {
					usedLegacyNoImport[typeName] = true
				} else {
					t.Errorf("%s must implement resource.ResourceWithImportState", typeName)
				}
			}

			var schemaResp fwresource.SchemaResponse
			r.Schema(ctx, fwresource.SchemaRequest{}, &schemaResp)
			if schemaResp.Diagnostics.HasError() {
				t.Fatalf("Schema() diagnostics: %v", schemaResp.Diagnostics)
			}
			s := schemaResp.Schema

			if strings.TrimSpace(s.MarkdownDescription) == "" && strings.TrimSpace(s.Description) == "" {
				t.Errorf("%s must define a non-empty schema description", typeName)
			}
			checkDescriptionToolNeutral(t, typeName, s.MarkdownDescription, s.Description)

			if len(s.Blocks) > 0 {
				if legacyBlockResources[typeName] {
					usedLegacyBlock[typeName] = true
				} else {
					t.Errorf("%s defines %d schema Block(s); new resources must use Attributes instead of Blocks", typeName, len(s.Blocks))
				}
			}

			idAttr, ok := s.Attributes["id"]
			if !ok {
				t.Errorf("%s must define an 'id' attribute", typeName)
			} else {
				idStr, isStr := idAttr.(schema.StringAttribute)
				if !isStr {
					t.Errorf("%s 'id' attribute must be a schema.StringAttribute, got %T", typeName, idAttr)
				} else {
					if !idStr.IsComputed() || idStr.IsRequired() || idStr.IsOptional() {
						t.Errorf("%s 'id' attribute must be Computed-only (computed=%v optional=%v required=%v)", typeName, idStr.IsComputed(), idStr.IsOptional(), idStr.IsRequired())
					}
					if !hasStringPlanModifier(ctx, idStr.PlanModifiers, wantUseStateDesc) {
						t.Errorf("%s 'id' attribute must include stringplanmodifier.UseStateForUnknown()", typeName)
					}
				}
			}

			if projAttr, hasProj := s.Attributes["project_id"]; hasProj {
				projStr, isStr := projAttr.(schema.StringAttribute)
				if !isStr {
					t.Errorf("%s 'project_id' attribute must be a schema.StringAttribute, got %T", typeName, projAttr)
				} else if !hasStringPlanModifier(ctx, projStr.PlanModifiers, wantRequiresReplaceDesc) {
					t.Errorf("%s 'project_id' attribute must include stringplanmodifier.RequiresReplace()", typeName)
				}
			}

			checkAttributesConventions(t, typeName, "", s.Attributes)
			for blockName, blk := range s.Blocks {
				checkBlockConventions(t, typeName, blockName, blk)
			}
		})
	}

	for _, build := range p.DataSources(ctx) {
		d := build()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "logfire"}, &meta)
		typeName := meta.TypeName
		t.Run("data_source_"+typeName, func(t *testing.T) {
			var resp datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("data source %s Schema() diagnostics: %v", typeName, resp.Diagnostics)
			}
			if strings.TrimSpace(resp.Schema.MarkdownDescription) == "" && strings.TrimSpace(resp.Schema.Description) == "" {
				t.Errorf("data source %s must define a non-empty schema description", typeName)
			}
			checkDescriptionToolNeutral(t, "data_source "+typeName, resp.Schema.MarkdownDescription, resp.Schema.Description)
			if len(resp.Schema.Blocks) > 0 {
				t.Errorf("data source %s defines %d schema Block(s); data sources must use Attributes instead of Blocks", typeName, len(resp.Schema.Blocks))
			}
			checkDataSourceAttributesConventions(t, typeName, "", resp.Schema.Attributes)
		})
	}

	for name := range legacyBlockResources {
		if !usedLegacyBlock[name] {
			t.Errorf("stale legacyBlockResources allowlist entry %q can be removed", name)
		}
	}
	for name := range legacyNoImportResources {
		if !usedLegacyNoImport[name] {
			t.Errorf("stale legacyNoImportResources allowlist entry %q can be removed", name)
		}
	}
}

func hasStringPlanModifier(ctx context.Context, mods []planmodifier.String, wantDesc string) bool {
	for _, m := range mods {
		if m.Description(ctx) == wantDesc {
			return true
		}
	}
	return false
}

func checkAttributesConventions(t *testing.T, typeName, prefix string, attrs map[string]schema.Attribute) {
	t.Helper()
	for name, attr := range attrs {
		full := name
		if prefix != "" {
			full = prefix + "." + name
		}
		if strings.TrimSpace(attr.GetMarkdownDescription()) == "" && strings.TrimSpace(attr.GetDescription()) == "" {
			t.Errorf("%s attribute %q must define a non-empty description", typeName, full)
		}
		checkDescriptionToolNeutral(t, typeName+"."+full, attr.GetMarkdownDescription(), attr.GetDescription())
		if looksLikeSecretAttr(name) && !attr.IsSensitive() {
			t.Errorf("%s attribute %q looks like a secret/credential and must set Sensitive: true", typeName, full)
		}
		switch nested := attr.(type) {
		case schema.SingleNestedAttribute:
			checkAttributesConventions(t, typeName, full, nested.Attributes)
		case schema.ListNestedAttribute:
			checkAttributesConventions(t, typeName, full, nested.NestedObject.Attributes)
		case schema.SetNestedAttribute:
			checkAttributesConventions(t, typeName, full, nested.NestedObject.Attributes)
		case schema.MapNestedAttribute:
			checkAttributesConventions(t, typeName, full, nested.NestedObject.Attributes)
		}
	}
}

func checkBlockConventions(t *testing.T, typeName, prefix string, blk schema.Block) {
	t.Helper()
	if strings.TrimSpace(blk.GetMarkdownDescription()) == "" && strings.TrimSpace(blk.GetDescription()) == "" {
		t.Errorf("%s block %q must define a non-empty description", typeName, prefix)
	}
	checkDescriptionToolNeutral(t, typeName+"."+prefix, blk.GetMarkdownDescription(), blk.GetDescription())
	switch b := blk.(type) {
	case schema.SingleNestedBlock:
		checkAttributesConventions(t, typeName, prefix, b.Attributes)
		for childName, child := range b.Blocks {
			checkBlockConventions(t, typeName, prefix+"."+childName, child)
		}
	case schema.ListNestedBlock:
		checkAttributesConventions(t, typeName, prefix, b.NestedObject.Attributes)
		for childName, child := range b.NestedObject.Blocks {
			checkBlockConventions(t, typeName, prefix+"."+childName, child)
		}
	case schema.SetNestedBlock:
		checkAttributesConventions(t, typeName, prefix, b.NestedObject.Attributes)
		for childName, child := range b.NestedObject.Blocks {
			checkBlockConventions(t, typeName, prefix+"."+childName, child)
		}
	}
}

func checkDataSourceAttributesConventions(t *testing.T, typeName, prefix string, attrs map[string]dsschema.Attribute) {
	t.Helper()
	for name, attr := range attrs {
		full := name
		if prefix != "" {
			full = prefix + "." + name
		}
		if strings.TrimSpace(attr.GetMarkdownDescription()) == "" && strings.TrimSpace(attr.GetDescription()) == "" {
			t.Errorf("data source %s attribute %q must define a non-empty description", typeName, full)
		}
		checkDescriptionToolNeutral(t, "data_source "+typeName+"."+full, attr.GetMarkdownDescription(), attr.GetDescription())
		switch nested := attr.(type) {
		case dsschema.SingleNestedAttribute:
			checkDataSourceAttributesConventions(t, typeName, full, nested.Attributes)
		case dsschema.ListNestedAttribute:
			checkDataSourceAttributesConventions(t, typeName, full, nested.NestedObject.Attributes)
		case dsschema.SetNestedAttribute:
			checkDataSourceAttributesConventions(t, typeName, full, nested.NestedObject.Attributes)
		case dsschema.MapNestedAttribute:
			checkDataSourceAttributesConventions(t, typeName, full, nested.NestedObject.Attributes)
		}
	}
}

var (
	terraformWordRe = regexp.MustCompile(`(?i)\bterraform\b`)
	hclLifecycleRe  = regexp.MustCompile(`(?i)\blifecycle\s*\{|\blifecycle\.[a-z_]+`)
)

// checkDescriptionToolNeutral rejects Terraform-specific wording and HCL
// lifecycle syntax in schema descriptions because the Pulumi Terraform bridge
// elides descriptions that mention "Terraform" and Pulumi uses resource options
// rather than HCL lifecycle blocks.
func checkDescriptionToolNeutral(t *testing.T, target, mdDesc, plainDesc string) {
	t.Helper()
	for _, desc := range []string{mdDesc, plainDesc} {
		if terraformWordRe.MatchString(desc) || hclLifecycleRe.MatchString(desc) {
			t.Errorf("%s description contains Terraform-specific phrasing or HCL lifecycle syntax (incompatible with downstream Pulumi docs): %q", target, desc)
		}
	}
}

func looksLikeSecretAttr(name string) bool {
	switch name {
	case "token", "api_key", "secret", "password", "auth_key", "routing_key", "bearer_token", "private_key":
		return true
	}
	for _, suffix := range []string{
		"_token", "_secret", "_password", "_api_key", "_private_key",
		"_auth_key", "_routing_key", "_access_key", "_signing_key",
		"_credential", "_credentials",
	} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
