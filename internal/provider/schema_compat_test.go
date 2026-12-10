// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/numberplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
)

type providerSchemaLock struct {
	Version     int                        `json:"version"`
	Provider    *schemaLockEntry           `json:"provider,omitempty"`
	Resources   map[string]schemaLockEntry `json:"resources"`
	DataSources map[string]schemaLockEntry `json:"data_sources"`
}

type schemaLockEntry struct {
	SchemaVersion int64                     `json:"schema_version,omitempty"`
	Attributes    map[string]attrLockEntry  `json:"attributes"`
	Blocks        map[string]blockLockEntry `json:"blocks,omitempty"`
}

type attrLockEntry struct {
	Kind            string                   `json:"kind"`
	ElementType     string                   `json:"element_type,omitempty"`
	CustomType      string                   `json:"custom_type,omitempty"`
	Required        bool                     `json:"required,omitempty"`
	Optional        bool                     `json:"optional,omitempty"`
	Computed        bool                     `json:"computed,omitempty"`
	Sensitive       bool                     `json:"sensitive,omitempty"`
	WriteOnly       bool                     `json:"write_only,omitempty"`
	RequiresReplace bool                     `json:"requires_replace,omitempty"`
	DefaultDesc     string                   `json:"default_desc,omitempty"`
	Attributes      map[string]attrLockEntry `json:"attributes,omitempty"`
}

type blockLockEntry struct {
	Kind       string                    `json:"kind"`
	Attributes map[string]attrLockEntry  `json:"attributes,omitempty"`
	Blocks     map[string]blockLockEntry `json:"blocks,omitempty"`
}

// TestProviderSchemaCompatibility compares the live provider schema against
// openapi/provider-schema-lock.json so breaking changes to Terraform state,
// Pulumi SDKs, or Crossplane CRDs fail CI immediately, and additive changes
// require updating the committed lockfile (`UPDATE_SCHEMA_LOCK=1` or
// `UPDATE_SCHEMA_LOCK_ADDITIVE=1` during automated OpenAPI syncs).
func TestProviderSchemaCompatibility(t *testing.T) {
	ctx := t.Context()
	got := captureProviderSchemaLock(t, ctx)

	lockPath := filepath.Join("..", "..", "openapi", "provider-schema-lock.json")
	if os.Getenv("UPDATE_SCHEMA_LOCK") == "1" {
		writeSchemaLock(t, lockPath, got)
		return
	}

	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read %s: %v (run UPDATE_SCHEMA_LOCK=1 go test ./internal/provider -run TestProviderSchemaCompatibility)", lockPath, err)
	}
	var want providerSchemaLock
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("parse %s: %v", lockPath, err)
	}
	if want.Version != 1 {
		t.Fatalf("unsupported provider schema lock version %d in %s (expected 1)", want.Version, lockPath)
	}

	breaking, additive := diffProviderSchemaLock(want, got)
	if len(breaking) > 0 {
		t.Errorf("BREAKING provider schema changes detected (require DeprecationMessage / Schema.Version + UpgradeState or major release):\n  - %s",
			strings.Join(breaking, "\n  - "))
	}
	if len(additive) > 0 {
		if len(breaking) == 0 && os.Getenv("UPDATE_SCHEMA_LOCK_ADDITIVE") == "1" {
			writeSchemaLock(t, lockPath, got)
			return
		}
		t.Errorf("Provider schema lock out of date (additive changes):\n  - %s\nRun `make update-schema-lock` and commit openapi/provider-schema-lock.json.",
			strings.Join(additive, "\n  - "))
	}
}

func writeSchemaLock(t *testing.T, lockPath string, lock providerSchemaLock) {
	t.Helper()
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		t.Fatalf("marshal schema lock: %v", err)
	}
	if err := os.WriteFile(lockPath, append(data, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", lockPath, err)
	}
}

func TestDiffSchemaLockDetectsBreakingChanges(t *testing.T) {
	t.Parallel()
	base := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":       {Kind: "string", Computed: true},
					"name":     {Kind: "string", Optional: true},
					"req_only": {Kind: "string", Required: true},
					"plain":    {Kind: "string", Optional: true},
					"mutable":  {Kind: "string", Optional: true},
					"dur":      {Kind: "string", Optional: true, CustomType: "provider.alertDurationType"},
					"secret":   {Kind: "string", Optional: true, Sensitive: true},
					"count":    {Kind: "int64", Optional: true},
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}

	// Additive optional attribute should NOT be breaking.
	additiveOnly := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":          {Kind: "string", Computed: true},
					"name":        {Kind: "string", Optional: true},
					"req_only":    {Kind: "string", Optional: true, Computed: true, DefaultDesc: "value defaults to foo"}, // Required -> Optional+Computed with default is additive
					"plain":       {Kind: "string", Optional: true},
					"mutable":     {Kind: "string", Optional: true},
					"dur":         {Kind: "string", Optional: true, CustomType: "provider.alertDurationType"},
					"secret":      {Kind: "string", Optional: true, Sensitive: true},
					"count":       {Kind: "int64", Optional: true},
					"description": {Kind: "string", Optional: true},
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}
	breaking, additive := diffProviderSchemaLock(base, additiveOnly)
	if len(breaking) != 0 || len(additive) == 0 {
		t.Fatalf("additiveOnly: breaking=%v additive=%v, want 0 breaking and >0 additive", breaking, additive)
	}

	// Breaking mutations must all be flagged.
	broken := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":       {Kind: "string", Computed: true},
					"name":     {Kind: "string", Required: true},                                     // tightened Optional -> Required
					"req_only": {Kind: "string", Computed: true},                                     // Required -> Computed-only
					"plain":    {Kind: "string", Optional: true, Sensitive: true},                    // Sensitive false -> true
					"mutable":  {Kind: "string", Optional: true, RequiresReplace: true},              // added RequiresReplace
					"dur":      {Kind: "string", Optional: true, CustomType: ""},                     // dropped CustomType
					"secret":   {Kind: "string", Optional: true, Sensitive: false},                   // Sensitive true -> false
					"count":    {Kind: "string", Optional: true, DefaultDesc: "value defaults to 1"}, // type change + default added on existing Optional
					"new_req":  {Kind: "string", Required: true},                                     // new Required attribute
					"new_wo":   {Kind: "string", Optional: true, WriteOnly: true},                    // new WriteOnly attribute (requires Terraform 1.11+)
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}
	breaking, _ = diffProviderSchemaLock(base, broken)
	if len(breaking) < 10 {
		t.Fatalf("expected >=10 breaking findings, got %d: %v", len(breaking), breaking)
	}

	// Toggling WriteOnly on an existing attribute must also be breaking.
	woChanged := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":       {Kind: "string", Computed: true},
					"name":     {Kind: "string", Optional: true, WriteOnly: true},
					"req_only": {Kind: "string", Required: true},
					"plain":    {Kind: "string", Optional: true},
					"mutable":  {Kind: "string", Optional: true},
					"dur":      {Kind: "string", Optional: true, CustomType: "provider.alertDurationType"},
					"secret":   {Kind: "string", Optional: true, Sensitive: true},
					"count":    {Kind: "int64", Optional: true},
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}
	woBreaking, _ := diffProviderSchemaLock(base, woChanged)
	if len(woBreaking) != 1 || !strings.Contains(woBreaking[0], "write_only changed") {
		t.Fatalf("woChanged: breaking=%v, want 1 write_only changed error", woBreaking)
	}

	// WriteOnly nested inside a newly added resource, newly added optional nested attribute,
	// or newly added block must also be flagged as breaking.
	nestedWO := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":       {Kind: "string", Computed: true},
					"name":     {Kind: "string", Optional: true},
					"req_only": {Kind: "string", Required: true},
					"plain":    {Kind: "string", Optional: true},
					"mutable":  {Kind: "string", Optional: true},
					"dur":      {Kind: "string", Optional: true, CustomType: "provider.alertDurationType"},
					"secret":   {Kind: "string", Optional: true, Sensitive: true},
					"count":    {Kind: "int64", Optional: true},
					"nested": {
						Kind:     "single_nested",
						Optional: true,
						Attributes: map[string]attrLockEntry{
							"token_wo": {Kind: "string", Optional: true, WriteOnly: true},
						},
					},
				},
				Blocks: map[string]blockLockEntry{
					"auth": {
						Kind: "single_nested_block",
						Attributes: map[string]attrLockEntry{
							"secret_wo": {Kind: "string", Optional: true, WriteOnly: true},
						},
					},
				},
			},
			"logfire_new_resource": {
				Attributes: map[string]attrLockEntry{
					"id":     {Kind: "string", Computed: true},
					"key_wo": {Kind: "string", Optional: true, WriteOnly: true},
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}
	nestedWOBreaking, _ := diffProviderSchemaLock(base, nestedWO)
	if len(nestedWOBreaking) != 3 {
		t.Fatalf("nestedWO: breaking=%v, want 3 WriteOnly breaking findings (new attr, new block, new resource)", nestedWOBreaking)
	}
}

func captureProviderSchemaLock(t *testing.T, ctx context.Context) providerSchemaLock {
	t.Helper()
	p := New("test")()
	var pSchemaResp fwprovider.SchemaResponse
	p.Schema(ctx, fwprovider.SchemaRequest{}, &pSchemaResp)
	if pSchemaResp.Diagnostics.HasError() {
		t.Fatalf("provider Schema() error: %v", pSchemaResp.Diagnostics)
	}
	provEntry := schemaLockEntry{
		Attributes: captureProviderAttrs(t, pSchemaResp.Schema.Attributes),
	}
	lock := providerSchemaLock{
		Version:     1,
		Provider:    &provEntry,
		Resources:   map[string]schemaLockEntry{},
		DataSources: map[string]schemaLockEntry{},
	}
	for _, build := range p.Resources(ctx) {
		r := build()
		var meta fwresource.MetadataResponse
		r.Metadata(ctx, fwresource.MetadataRequest{ProviderTypeName: "logfire"}, &meta)
		var resp fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("resource %s Schema() error: %v", meta.TypeName, resp.Diagnostics)
		}
		lock.Resources[meta.TypeName] = schemaLockEntry{
			SchemaVersion: resp.Schema.Version,
			Attributes:    captureResourceAttrs(t, ctx, resp.Schema.Attributes),
			Blocks:        captureResourceBlocks(t, ctx, resp.Schema.Blocks),
		}
	}
	for _, build := range p.DataSources(ctx) {
		d := build()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "logfire"}, &meta)
		var resp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("data source %s Schema() error: %v", meta.TypeName, resp.Diagnostics)
		}
		lock.DataSources[meta.TypeName] = schemaLockEntry{
			Attributes: captureDataSourceAttrs(t, resp.Schema.Attributes),
			Blocks:     captureDataSourceBlocks(t, resp.Schema.Blocks),
		}
	}
	return lock
}

func customTypeName(ct any) string {
	if ct == nil {
		return ""
	}
	rv := reflect.ValueOf(ct)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return ""
	}
	return reflect.TypeOf(ct).String()
}

func elemTypeString(t interface{ String() string }) string {
	if t == nil {
		return ""
	}
	rv := reflect.ValueOf(t)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return ""
	}
	return t.String()
}

func defaultDesc(ctx context.Context, d interface{ Description(context.Context) string }) string {
	if d == nil {
		return ""
	}
	rv := reflect.ValueOf(d)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return ""
	}
	return d.Description(ctx)
}

func captureProviderAttrs(t *testing.T, attrs map[string]pschema.Attribute) map[string]attrLockEntry {
	t.Helper()
	out := make(map[string]attrLockEntry, len(attrs))
	for name, a := range attrs {
		entry := attrLockEntry{
			Required:   a.IsRequired(),
			Optional:   a.IsOptional(),
			Sensitive:  a.IsSensitive(),
			CustomType: customTypeName(a.GetType()),
		}
		switch v := a.(type) {
		case pschema.StringAttribute:
			entry.Kind = "string"
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.Int64Attribute:
			entry.Kind = "int64"
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.Float64Attribute:
			entry.Kind = "float64"
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.NumberAttribute:
			entry.Kind = "number"
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.BoolAttribute:
			entry.Kind = "bool"
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.ListAttribute:
			entry.Kind = "list"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.SetAttribute:
			entry.Kind = "set"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
		case pschema.MapAttribute:
			entry.Kind = "map"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
		default:
			t.Fatalf("unsupported provider attribute %q type %T", name, a)
		}
		out[name] = entry
	}
	return out
}

func hasRequiresReplace[M interface{ Description(context.Context) string }](ctx context.Context, mods []M, want string) bool {
	for _, m := range mods {
		if m.Description(ctx) == want {
			return true
		}
	}
	return false
}

func captureResourceAttrs(t *testing.T, ctx context.Context, attrs map[string]rschema.Attribute) map[string]attrLockEntry {
	t.Helper()
	out := make(map[string]attrLockEntry, len(attrs))
	for name, a := range attrs {
		entry := attrLockEntry{
			Required:  a.IsRequired(),
			Optional:  a.IsOptional(),
			Computed:  a.IsComputed(),
			Sensitive: a.IsSensitive(),
			WriteOnly: a.IsWriteOnly(),
		}
		switch v := a.(type) {
		case rschema.StringAttribute:
			entry.Kind = "string"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, stringplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.Int64Attribute:
			entry.Kind = "int64"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, int64planmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.Float64Attribute:
			entry.Kind = "float64"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, float64planmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.NumberAttribute:
			entry.Kind = "number"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, numberplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.BoolAttribute:
			entry.Kind = "bool"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, boolplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.ListAttribute:
			entry.Kind = "list"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, listplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.SetAttribute:
			entry.Kind = "set"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, setplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.MapAttribute:
			entry.Kind = "map"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, mapplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.ObjectAttribute:
			entry.Kind = "object"
			entry.ElementType = v.GetType().String()
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, objectplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.DynamicAttribute:
			entry.Kind = "dynamic"
			entry.CustomType = customTypeName(v.CustomType)
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
		case rschema.SingleNestedAttribute:
			entry.Kind = "single_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, objectplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
			entry.Attributes = captureResourceAttrs(t, ctx, v.Attributes)
		case rschema.ListNestedAttribute:
			entry.Kind = "list_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, listplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
			entry.Attributes = captureResourceAttrs(t, ctx, v.NestedObject.Attributes)
		case rschema.SetNestedAttribute:
			entry.Kind = "set_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, setplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
			entry.Attributes = captureResourceAttrs(t, ctx, v.NestedObject.Attributes)
		case rschema.MapNestedAttribute:
			entry.Kind = "map_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.RequiresReplace = hasRequiresReplace(ctx, v.PlanModifiers, mapplanmodifier.RequiresReplace().Description(ctx))
			entry.DefaultDesc = defaultDesc(ctx, v.Default)
			entry.Attributes = captureResourceAttrs(t, ctx, v.NestedObject.Attributes)
		default:
			t.Fatalf("unsupported resource attribute %q type %T", name, a)
		}
		out[name] = entry
	}
	return out
}

func captureResourceBlocks(t *testing.T, ctx context.Context, blocks map[string]rschema.Block) map[string]blockLockEntry {
	t.Helper()
	if len(blocks) == 0 {
		return nil
	}
	out := make(map[string]blockLockEntry, len(blocks))
	for name, blk := range blocks {
		switch v := blk.(type) {
		case rschema.SingleNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "single_nested_block",
				Attributes: captureResourceAttrs(t, ctx, v.Attributes),
				Blocks:     captureResourceBlocks(t, ctx, v.Blocks),
			}
		case rschema.ListNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "list_nested_block",
				Attributes: captureResourceAttrs(t, ctx, v.NestedObject.Attributes),
				Blocks:     captureResourceBlocks(t, ctx, v.NestedObject.Blocks),
			}
		case rschema.SetNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "set_nested_block",
				Attributes: captureResourceAttrs(t, ctx, v.NestedObject.Attributes),
				Blocks:     captureResourceBlocks(t, ctx, v.NestedObject.Blocks),
			}
		default:
			t.Fatalf("unsupported resource block %q type %T", name, blk)
		}
	}
	return out
}

func captureDataSourceAttrs(t *testing.T, attrs map[string]dsschema.Attribute) map[string]attrLockEntry {
	t.Helper()
	out := make(map[string]attrLockEntry, len(attrs))
	for name, a := range attrs {
		entry := attrLockEntry{
			Required:  a.IsRequired(),
			Optional:  a.IsOptional(),
			Computed:  a.IsComputed(),
			Sensitive: a.IsSensitive(),
			WriteOnly: a.IsWriteOnly(),
		}
		switch v := a.(type) {
		case dsschema.StringAttribute:
			entry.Kind = "string"
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.Int64Attribute:
			entry.Kind = "int64"
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.Float64Attribute:
			entry.Kind = "float64"
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.NumberAttribute:
			entry.Kind = "number"
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.BoolAttribute:
			entry.Kind = "bool"
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.ListAttribute:
			entry.Kind = "list"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.SetAttribute:
			entry.Kind = "set"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.MapAttribute:
			entry.Kind = "map"
			entry.ElementType = elemTypeString(v.ElementType)
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.ObjectAttribute:
			entry.Kind = "object"
			entry.ElementType = v.GetType().String()
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.DynamicAttribute:
			entry.Kind = "dynamic"
			entry.CustomType = customTypeName(v.CustomType)
		case dsschema.SingleNestedAttribute:
			entry.Kind = "single_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.Attributes = captureDataSourceAttrs(t, v.Attributes)
		case dsschema.ListNestedAttribute:
			entry.Kind = "list_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.Attributes = captureDataSourceAttrs(t, v.NestedObject.Attributes)
		case dsschema.SetNestedAttribute:
			entry.Kind = "set_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.Attributes = captureDataSourceAttrs(t, v.NestedObject.Attributes)
		case dsschema.MapNestedAttribute:
			entry.Kind = "map_nested"
			entry.CustomType = customTypeName(v.CustomType)
			entry.Attributes = captureDataSourceAttrs(t, v.NestedObject.Attributes)
		default:
			t.Fatalf("unsupported data source attribute %q type %T", name, a)
		}
		out[name] = entry
	}
	return out
}

func captureDataSourceBlocks(t *testing.T, blocks map[string]dsschema.Block) map[string]blockLockEntry {
	t.Helper()
	if len(blocks) == 0 {
		return nil
	}
	out := make(map[string]blockLockEntry, len(blocks))
	for name, blk := range blocks {
		switch v := blk.(type) {
		case dsschema.SingleNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "single_nested_block",
				Attributes: captureDataSourceAttrs(t, v.Attributes),
				Blocks:     captureDataSourceBlocks(t, v.Blocks),
			}
		case dsschema.ListNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "list_nested_block",
				Attributes: captureDataSourceAttrs(t, v.NestedObject.Attributes),
				Blocks:     captureDataSourceBlocks(t, v.NestedObject.Blocks),
			}
		case dsschema.SetNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "set_nested_block",
				Attributes: captureDataSourceAttrs(t, v.NestedObject.Attributes),
				Blocks:     captureDataSourceBlocks(t, v.NestedObject.Blocks),
			}
		default:
			t.Fatalf("unsupported data source block %q type %T", name, blk)
		}
	}
	return out
}

func diffProviderSchemaLock(want, got providerSchemaLock) (breaking, additive []string) {
	if want.Provider != nil && got.Provider != nil {
		diffAttrMap("provider", want.Provider.Attributes, got.Provider.Attributes, &breaking, &additive)
	} else if want.Provider == nil && got.Provider != nil {
		additive = append(additive, "provider schema added")
		checkNewAttrsWriteOnly("provider", got.Provider.Attributes, &breaking)
	} else if want.Provider != nil && got.Provider == nil {
		breaking = append(breaking, "provider schema removed")
	}
	diffSchemaMap("resource", want.Resources, got.Resources, &breaking, &additive)
	diffSchemaMap("data_source", want.DataSources, got.DataSources, &breaking, &additive)
	sort.Strings(breaking)
	sort.Strings(additive)
	return breaking, additive
}

func diffSchemaMap(kind string, want, got map[string]schemaLockEntry, breaking, additive *[]string) {
	for name, w := range want {
		g, ok := got[name]
		if !ok {
			*breaking = append(*breaking, fmt.Sprintf("%s %s removed", kind, name))
			continue
		}
		if g.SchemaVersion < w.SchemaVersion {
			*breaking = append(*breaking, fmt.Sprintf("%s %s schema_version downgraded %d -> %d", kind, name, w.SchemaVersion, g.SchemaVersion))
		} else if g.SchemaVersion > w.SchemaVersion {
			*additive = append(*additive, fmt.Sprintf("%s %s schema_version bumped %d -> %d", kind, name, w.SchemaVersion, g.SchemaVersion))
		}
		diffAttrMap(kind+" "+name, w.Attributes, g.Attributes, breaking, additive)
		diffBlockMap(kind+" "+name, w.Blocks, g.Blocks, breaking, additive)
	}
	for name, g := range got {
		if _, ok := want[name]; !ok {
			*additive = append(*additive, fmt.Sprintf("%s %s added", kind, name))
			checkNewAttrsWriteOnly(kind+" "+name, g.Attributes, breaking)
			checkNewBlocksWriteOnly(kind+" "+name, g.Blocks, breaking)
		}
	}
}

func diffAttrMap(prefix string, want, got map[string]attrLockEntry, breaking, additive *[]string) {
	names := make([]string, 0, len(want)+len(got))
	for k := range want {
		names = append(names, k)
	}
	for k := range got {
		if !slices.Contains(names, k) {
			names = append(names, k)
		}
	}
	sort.Strings(names)

	for _, name := range names {
		full := prefix + "." + name
		w, inWant := want[name]
		g, inGot := got[name]
		if inWant && !inGot {
			*breaking = append(*breaking, fmt.Sprintf("%s removed", full))
			continue
		}
		if !inWant && inGot {
			if g.Required {
				*breaking = append(*breaking, fmt.Sprintf("%s added as Required", full))
			} else if g.WriteOnly {
				*breaking = append(*breaking, fmt.Sprintf("%s added as WriteOnly (requires Terraform 1.11+; CI tests Terraform 1.8.*)", full))
			} else {
				*additive = append(*additive, fmt.Sprintf("%s added", full))
			}
			checkNewAttrsWriteOnly(full, g.Attributes, breaking)
			continue
		}
		if w.Kind != g.Kind || w.ElementType != g.ElementType {
			*breaking = append(*breaking, fmt.Sprintf("%s type changed %s(%s) -> %s(%s)", full, w.Kind, w.ElementType, g.Kind, g.ElementType))
		}
		if w.CustomType != g.CustomType {
			*breaking = append(*breaking, fmt.Sprintf("%s custom_type changed %q -> %q", full, w.CustomType, g.CustomType))
		}
		if (w.Required || w.Optional) && !g.Required && !g.Optional {
			*breaking = append(*breaking, fmt.Sprintf("%s removed configurability (became Computed-only)", full))
		} else {
			if !w.Required && g.Required {
				*breaking = append(*breaking, fmt.Sprintf("%s tightened to Required", full))
			} else if w.Required && !g.Required {
				*additive = append(*additive, fmt.Sprintf("%s relaxed from Required to Optional", full))
			}
			if !w.Optional && g.Optional && !w.Required {
				*additive = append(*additive, fmt.Sprintf("%s added Optional", full))
			}
		}
		if w.Computed && !g.Computed {
			*breaking = append(*breaking, fmt.Sprintf("%s dropped Computed", full))
		} else if !w.Computed && g.Computed {
			*additive = append(*additive, fmt.Sprintf("%s added Computed", full))
		}
		if w.Sensitive && !g.Sensitive {
			*breaking = append(*breaking, fmt.Sprintf("%s dropped Sensitive", full))
		} else if !w.Sensitive && g.Sensitive {
			*breaking = append(*breaking, fmt.Sprintf("%s marked Sensitive (breaks Upjet CRDs and non-sensitive outputs)", full))
		}
		if w.WriteOnly != g.WriteOnly {
			*breaking = append(*breaking, fmt.Sprintf("%s write_only changed %t -> %t", full, w.WriteOnly, g.WriteOnly))
		}
		if !w.RequiresReplace && g.RequiresReplace {
			*breaking = append(*breaking, fmt.Sprintf("%s added RequiresReplace", full))
		} else if w.RequiresReplace && !g.RequiresReplace {
			*additive = append(*additive, fmt.Sprintf("%s dropped RequiresReplace", full))
		}
		if w.DefaultDesc != g.DefaultDesc {
			if w.DefaultDesc == "" && w.Required && !g.Required {
				*additive = append(*additive, fmt.Sprintf("%s added default %q while relaxing from Required", full, g.DefaultDesc))
			} else {
				*breaking = append(*breaking, fmt.Sprintf("%s default changed %q -> %q", full, w.DefaultDesc, g.DefaultDesc))
			}
		}
		diffAttrMap(full, w.Attributes, g.Attributes, breaking, additive)
	}
}

func diffBlockMap(prefix string, want, got map[string]blockLockEntry, breaking, additive *[]string) {
	for name, w := range want {
		full := prefix + ".block(" + name + ")"
		g, ok := got[name]
		if !ok {
			*breaking = append(*breaking, fmt.Sprintf("%s removed", full))
			continue
		}
		if w.Kind != g.Kind {
			*breaking = append(*breaking, fmt.Sprintf("%s kind changed %s -> %s", full, w.Kind, g.Kind))
		}
		diffAttrMap(full, w.Attributes, g.Attributes, breaking, additive)
		diffBlockMap(full, w.Blocks, g.Blocks, breaking, additive)
	}
	for name, g := range got {
		if _, ok := want[name]; !ok {
			full := prefix + ".block(" + name + ")"
			*additive = append(*additive, fmt.Sprintf("%s added", full))
			checkNewAttrsWriteOnly(full, g.Attributes, breaking)
			checkNewBlocksWriteOnly(full, g.Blocks, breaking)
		}
	}
}

func checkNewAttrsWriteOnly(prefix string, attrs map[string]attrLockEntry, breaking *[]string) {
	for name, a := range attrs {
		full := prefix + "." + name
		if a.WriteOnly {
			*breaking = append(*breaking, fmt.Sprintf("%s added as WriteOnly (requires Terraform 1.11+; CI tests Terraform 1.8.*)", full))
		}
		checkNewAttrsWriteOnly(full, a.Attributes, breaking)
	}
}

func checkNewBlocksWriteOnly(prefix string, blocks map[string]blockLockEntry, breaking *[]string) {
	for name, blk := range blocks {
		full := prefix + ".block(" + name + ")"
		checkNewAttrsWriteOnly(full, blk.Attributes, breaking)
		checkNewBlocksWriteOnly(full, blk.Blocks, breaking)
	}
}
