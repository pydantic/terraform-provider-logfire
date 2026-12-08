// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

type providerSchemaLock struct {
	Version     int                        `json:"version"`
	Resources   map[string]schemaLockEntry `json:"resources"`
	DataSources map[string]schemaLockEntry `json:"data_sources"`
}

type schemaLockEntry struct {
	SchemaVersion int64                     `json:"schema_version,omitempty"`
	Attributes    map[string]attrLockEntry  `json:"attributes"`
	Blocks        map[string]blockLockEntry `json:"blocks,omitempty"`
}

type attrLockEntry struct {
	Kind        string                   `json:"kind"`
	ElementType string                   `json:"element_type,omitempty"`
	Required    bool                     `json:"required,omitempty"`
	Optional    bool                     `json:"optional,omitempty"`
	Computed    bool                     `json:"computed,omitempty"`
	Sensitive   bool                     `json:"sensitive,omitempty"`
	Attributes  map[string]attrLockEntry `json:"attributes,omitempty"`
}

type blockLockEntry struct {
	Kind       string                    `json:"kind"`
	Attributes map[string]attrLockEntry  `json:"attributes,omitempty"`
	Blocks     map[string]blockLockEntry `json:"blocks,omitempty"`
}

// TestProviderSchemaCompatibility compares the live provider schema against
// openapi/provider-schema-lock.json so additive OpenAPI syncs pass cleanly
// while accidental breaking changes to Terraform state, Pulumi SDKs, or
// Crossplane CRDs fail CI immediately.
func TestProviderSchemaCompatibility(t *testing.T) {
	ctx := t.Context()
	got := captureProviderSchemaLock(t, ctx)

	lockPath := filepath.Join("..", "..", "openapi", "provider-schema-lock.json")
	if os.Getenv("UPDATE_SCHEMA_LOCK") == "1" {
		data, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("marshal schema lock: %v", err)
		}
		if err := os.WriteFile(lockPath, append(data, '\n'), 0o644); err != nil {
			t.Fatalf("write %s: %v", lockPath, err)
		}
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

	breaking, additive := diffProviderSchemaLock(want, got)
	if len(breaking) > 0 {
		t.Errorf("BREAKING provider schema changes detected (require DeprecationMessage / Schema.Version + UpgradeState or major release):\n  - %s",
			strings.Join(breaking, "\n  - "))
	}
	if len(additive) > 0 {
		t.Errorf("Provider schema lock out of date (additive changes):\n  - %s\nRun `UPDATE_SCHEMA_LOCK=1 go test ./internal/provider -run TestProviderSchemaCompatibility` and commit openapi/provider-schema-lock.json.",
			strings.Join(additive, "\n  - "))
	}
}

func TestDiffSchemaLockDetectsBreakingChanges(t *testing.T) {
	t.Parallel()
	base := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":     {Kind: "string", Computed: true},
					"name":   {Kind: "string", Optional: true},
					"secret": {Kind: "string", Optional: true, Sensitive: true},
					"count":  {Kind: "int64", Optional: true},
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
					"secret":      {Kind: "string", Optional: true, Sensitive: true},
					"count":       {Kind: "int64", Optional: true},
					"description": {Kind: "string", Optional: true},
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}
	breaking, additive := diffProviderSchemaLock(base, additiveOnly)
	if len(breaking) != 0 || len(additive) != 1 {
		t.Fatalf("additiveOnly: breaking=%v additive=%v, want 0 breaking and 1 additive", breaking, additive)
	}

	// Breaking mutations must all be flagged.
	broken := providerSchemaLock{
		Version: 1,
		Resources: map[string]schemaLockEntry{
			"logfire_example": {
				Attributes: map[string]attrLockEntry{
					"id":     {Kind: "string", Computed: true},
					"name":   {Kind: "string", Required: true},                   // tightened Optional -> Required
					"secret": {Kind: "string", Optional: true, Sensitive: false}, // Sensitive true -> false
					"count":  {Kind: "string", Optional: true},                   // type change int64 -> string
					// "new_req" added as Required
					"new_req": {Kind: "string", Required: true},
				},
			},
		},
		DataSources: map[string]schemaLockEntry{},
	}
	breaking, _ = diffProviderSchemaLock(base, broken)
	if len(breaking) < 4 {
		t.Fatalf("expected >=4 breaking findings, got %v", breaking)
	}
}

func captureProviderSchemaLock(t *testing.T, ctx context.Context) providerSchemaLock {
	t.Helper()
	p := New("test")()
	lock := providerSchemaLock{
		Version:     1,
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
			Attributes:    captureResourceAttrs(t, resp.Schema.Attributes),
			Blocks:        captureResourceBlocks(t, resp.Schema.Blocks),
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
		}
	}
	return lock
}

func captureResourceAttrs(t *testing.T, attrs map[string]rschema.Attribute) map[string]attrLockEntry {
	t.Helper()
	out := make(map[string]attrLockEntry, len(attrs))
	for name, a := range attrs {
		entry := attrLockEntry{
			Required:  a.IsRequired(),
			Optional:  a.IsOptional(),
			Computed:  a.IsComputed(),
			Sensitive: a.IsSensitive(),
		}
		switch v := a.(type) {
		case rschema.StringAttribute:
			entry.Kind = "string"
		case rschema.Int64Attribute:
			entry.Kind = "int64"
		case rschema.Float64Attribute:
			entry.Kind = "float64"
		case rschema.BoolAttribute:
			entry.Kind = "bool"
		case rschema.ListAttribute:
			entry.Kind = "list"
			entry.ElementType = v.ElementType.String()
		case rschema.SetAttribute:
			entry.Kind = "set"
			entry.ElementType = v.ElementType.String()
		case rschema.MapAttribute:
			entry.Kind = "map"
			entry.ElementType = v.ElementType.String()
		case rschema.SingleNestedAttribute:
			entry.Kind = "single_nested"
			entry.Attributes = captureResourceAttrs(t, v.Attributes)
		case rschema.ListNestedAttribute:
			entry.Kind = "list_nested"
			entry.Attributes = captureResourceAttrs(t, v.NestedObject.Attributes)
		case rschema.SetNestedAttribute:
			entry.Kind = "set_nested"
			entry.Attributes = captureResourceAttrs(t, v.NestedObject.Attributes)
		case rschema.MapNestedAttribute:
			entry.Kind = "map_nested"
			entry.Attributes = captureResourceAttrs(t, v.NestedObject.Attributes)
		default:
			t.Fatalf("unsupported resource attribute %q type %T", name, a)
		}
		out[name] = entry
	}
	return out
}

func captureResourceBlocks(t *testing.T, blocks map[string]rschema.Block) map[string]blockLockEntry {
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
				Attributes: captureResourceAttrs(t, v.Attributes),
				Blocks:     captureResourceBlocks(t, v.Blocks),
			}
		case rschema.ListNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "list_nested_block",
				Attributes: captureResourceAttrs(t, v.NestedObject.Attributes),
				Blocks:     captureResourceBlocks(t, v.NestedObject.Blocks),
			}
		case rschema.SetNestedBlock:
			out[name] = blockLockEntry{
				Kind:       "set_nested_block",
				Attributes: captureResourceAttrs(t, v.NestedObject.Attributes),
				Blocks:     captureResourceBlocks(t, v.NestedObject.Blocks),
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
		}
		switch v := a.(type) {
		case dsschema.StringAttribute:
			entry.Kind = "string"
		case dsschema.Int64Attribute:
			entry.Kind = "int64"
		case dsschema.Float64Attribute:
			entry.Kind = "float64"
		case dsschema.BoolAttribute:
			entry.Kind = "bool"
		case dsschema.ListAttribute:
			entry.Kind = "list"
			entry.ElementType = v.ElementType.String()
		case dsschema.SetAttribute:
			entry.Kind = "set"
			entry.ElementType = v.ElementType.String()
		case dsschema.MapAttribute:
			entry.Kind = "map"
			entry.ElementType = v.ElementType.String()
		case dsschema.SingleNestedAttribute:
			entry.Kind = "single_nested"
			entry.Attributes = captureDataSourceAttrs(t, v.Attributes)
		case dsschema.ListNestedAttribute:
			entry.Kind = "list_nested"
			entry.Attributes = captureDataSourceAttrs(t, v.NestedObject.Attributes)
		case dsschema.SetNestedAttribute:
			entry.Kind = "set_nested"
			entry.Attributes = captureDataSourceAttrs(t, v.NestedObject.Attributes)
		case dsschema.MapNestedAttribute:
			entry.Kind = "map_nested"
			entry.Attributes = captureDataSourceAttrs(t, v.NestedObject.Attributes)
		default:
			t.Fatalf("unsupported data source attribute %q type %T", name, a)
		}
		out[name] = entry
	}
	return out
}

func diffProviderSchemaLock(want, got providerSchemaLock) (breaking, additive []string) {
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
	for name := range got {
		if _, ok := want[name]; !ok {
			*additive = append(*additive, fmt.Sprintf("%s %s added", kind, name))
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
			} else {
				*additive = append(*additive, fmt.Sprintf("%s added", full))
			}
			continue
		}
		if w.Kind != g.Kind || w.ElementType != g.ElementType {
			*breaking = append(*breaking, fmt.Sprintf("%s type changed %s(%s) -> %s(%s)", full, w.Kind, w.ElementType, g.Kind, g.ElementType))
		}
		if !w.Required && g.Required {
			*breaking = append(*breaking, fmt.Sprintf("%s tightened to Required", full))
		} else if w.Required && !g.Required {
			*additive = append(*additive, fmt.Sprintf("%s relaxed from Required", full))
		}
		if w.Computed && !g.Computed {
			*breaking = append(*breaking, fmt.Sprintf("%s dropped Computed", full))
		} else if !w.Computed && g.Computed {
			*additive = append(*additive, fmt.Sprintf("%s added Computed", full))
		}
		if w.Optional && !g.Optional && !g.Required {
			*breaking = append(*breaking, fmt.Sprintf("%s dropped Optional", full))
		} else if !w.Optional && g.Optional && !w.Required {
			*additive = append(*additive, fmt.Sprintf("%s added Optional", full))
		}
		if w.Sensitive && !g.Sensitive {
			*breaking = append(*breaking, fmt.Sprintf("%s dropped Sensitive", full))
		} else if !w.Sensitive && g.Sensitive {
			*additive = append(*additive, fmt.Sprintf("%s marked Sensitive", full))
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
	for name := range got {
		if _, ok := want[name]; !ok {
			*additive = append(*additive, fmt.Sprintf("%s.block(%s) added", prefix, name))
		}
	}
}
