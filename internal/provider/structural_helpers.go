// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"
)

func expandJSONObject(v jsontypes.Normalized, attrName string, diags *diag.Diagnostics) (map[string]any, bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(v.ValueString()), &out); err != nil {
		diags.AddError("Invalid "+attrName+" JSON", fmt.Sprintf("Failed to parse %s as a JSON object: %v", attrName, err))
		return nil, false
	}
	return out, true
}

func optionalNullableJSONObject(v jsontypes.Normalized, attrName string, diags *diag.Diagnostics) (nullable.Nullable[map[string]any], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	m, ok := expandJSONObject(v, attrName, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(m), true
}

func clearedNullableJSONObject(v jsontypes.Normalized, attrName string, diags *diag.Diagnostics) (nullable.Nullable[map[string]any], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[map[string]any](), true
	}
	m, ok := expandJSONObject(v, attrName, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(m), true
}

func flattenJSONObject(m map[string]any, attrName string, diags *diag.Diagnostics) jsontypes.Normalized {
	if m == nil {
		return jsontypes.NewNormalizedNull()
	}
	raw, err := json.Marshal(m)
	if err != nil {
		diags.AddError("Encode "+attrName+" JSON failed", err.Error())
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(raw))
}

func flattenJSONObjectPtr(p *map[string]any, attrName string, diags *diag.Diagnostics) jsontypes.Normalized {
	if p == nil {
		return jsontypes.NewNormalizedNull()
	}
	return flattenJSONObject(*p, attrName, diags)
}

func flattenNullableJSONObject(n nullable.Nullable[map[string]any], attrName string, diags *diag.Diagnostics) jsontypes.Normalized {
	m, err := n.Get()
	if err != nil || m == nil {
		return jsontypes.NewNormalizedNull()
	}
	return flattenJSONObject(m, attrName, diags)
}

func expandJSONAny(v jsontypes.Normalized, attrName string, diags *diag.Diagnostics) (any, bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	dec := json.NewDecoder(strings.NewReader(v.ValueString()))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		diags.AddError("Invalid "+attrName+" JSON", fmt.Sprintf("Failed to parse %s as JSON: %v", attrName, err))
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		diags.AddError("Invalid "+attrName+" JSON", fmt.Sprintf("Unexpected trailing data in %s JSON", attrName))
		return nil, false
	}
	return out, true
}

func flattenJSONAny(v any, attrName string, diags *diag.Diagnostics) jsontypes.Normalized {
	raw, err := json.Marshal(v)
	if err != nil {
		diags.AddError("Encode "+attrName+" JSON failed", err.Error())
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(raw))
}

func expandJSONAnyList(ctx context.Context, v types.List, attrName string, diags *diag.Diagnostics) ([]any, bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	var elems []jsontypes.Normalized
	d := v.ElementsAs(ctx, &elems, false)
	diags.Append(d...)
	if d.HasError() {
		return nil, false
	}
	out := make([]any, 0, len(elems))
	for _, elem := range elems {
		val, ok := expandJSONAny(elem, attrName, diags)
		if !ok {
			return nil, false
		}
		out = append(out, val)
	}
	return out, true
}

func flattenJSONAnyList(ctx context.Context, in []any, attrName string, diags *diag.Diagnostics) types.List {
	if in == nil {
		return types.ListNull(jsontypes.NormalizedType{})
	}
	elems := make([]jsontypes.Normalized, 0, len(in))
	for _, item := range in {
		elems = append(elems, flattenJSONAny(item, attrName, diags))
	}
	val, d := types.ListValueFrom(ctx, jsontypes.NormalizedType{}, elems)
	diags.Append(d...)
	return val
}

func expandScalarList[T any](ctx context.Context, v types.List, diags *diag.Diagnostics) ([]T, bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	out := make([]T, 0, len(v.Elements()))
	d := v.ElementsAs(ctx, &out, false)
	diags.Append(d...)
	return out, !d.HasError()
}

func expandScalarSet[T any](ctx context.Context, v types.Set, diags *diag.Diagnostics) ([]T, bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	out := make([]T, 0, len(v.Elements()))
	d := v.ElementsAs(ctx, &out, false)
	diags.Append(d...)
	return out, !d.HasError()
}

func expandScalarMap[T any](ctx context.Context, v types.Map, diags *diag.Diagnostics) (map[string]T, bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	out := make(map[string]T, len(v.Elements()))
	d := v.ElementsAs(ctx, &out, false)
	diags.Append(d...)
	return out, !d.HasError()
}

func flattenScalarList[T any](ctx context.Context, elemType attr.Type, in []T, diags *diag.Diagnostics) types.List {
	if in == nil {
		return types.ListNull(elemType)
	}
	val, d := types.ListValueFrom(ctx, elemType, in)
	diags.Append(d...)
	return val
}

func flattenScalarListPtr[T any](ctx context.Context, elemType attr.Type, in *[]T, diags *diag.Diagnostics) types.List {
	if in == nil {
		return types.ListNull(elemType)
	}
	return flattenScalarList(ctx, elemType, *in, diags)
}

func flattenNullableScalarList[T any](ctx context.Context, elemType attr.Type, n nullable.Nullable[[]T], diags *diag.Diagnostics) types.List {
	v, err := n.Get()
	if err != nil {
		return types.ListNull(elemType)
	}
	return flattenScalarList(ctx, elemType, v, diags)
}

func flattenScalarSet[T any](ctx context.Context, elemType attr.Type, in []T, diags *diag.Diagnostics) types.Set {
	if in == nil {
		return types.SetNull(elemType)
	}
	val, d := types.SetValueFrom(ctx, elemType, in)
	diags.Append(d...)
	return val
}

func flattenScalarSetPtr[T any](ctx context.Context, elemType attr.Type, in *[]T, diags *diag.Diagnostics) types.Set {
	if in == nil {
		return types.SetNull(elemType)
	}
	return flattenScalarSet(ctx, elemType, *in, diags)
}

func flattenNullableScalarSet[T any](ctx context.Context, elemType attr.Type, n nullable.Nullable[[]T], diags *diag.Diagnostics) types.Set {
	v, err := n.Get()
	if err != nil {
		return types.SetNull(elemType)
	}
	return flattenScalarSet(ctx, elemType, v, diags)
}

func flattenScalarMap[T any](ctx context.Context, elemType attr.Type, in map[string]T, diags *diag.Diagnostics) types.Map {
	if in == nil {
		return types.MapNull(elemType)
	}
	val, d := types.MapValueFrom(ctx, elemType, in)
	diags.Append(d...)
	return val
}

func flattenScalarMapPtr[T any](ctx context.Context, elemType attr.Type, in *map[string]T, diags *diag.Diagnostics) types.Map {
	if in == nil {
		return types.MapNull(elemType)
	}
	return flattenScalarMap(ctx, elemType, *in, diags)
}

func flattenNullableScalarMap[T any](ctx context.Context, elemType attr.Type, n nullable.Nullable[map[string]T], diags *diag.Diagnostics) types.Map {
	v, err := n.Get()
	if err != nil {
		return types.MapNull(elemType)
	}
	return flattenScalarMap(ctx, elemType, v, diags)
}

func optionalNullableList[T any](ctx context.Context, v types.List, diags *diag.Diagnostics) (nullable.Nullable[[]T], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	items, ok := expandScalarList[T](ctx, v, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(items), true
}

func clearedNullableList[T any](ctx context.Context, v types.List, diags *diag.Diagnostics) (nullable.Nullable[[]T], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[[]T](), true
	}
	items, ok := expandScalarList[T](ctx, v, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(items), true
}

func optionalNullableSet[T any](ctx context.Context, v types.Set, diags *diag.Diagnostics) (nullable.Nullable[[]T], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	items, ok := expandScalarSet[T](ctx, v, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(items), true
}

func clearedNullableSet[T any](ctx context.Context, v types.Set, diags *diag.Diagnostics) (nullable.Nullable[[]T], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[[]T](), true
	}
	items, ok := expandScalarSet[T](ctx, v, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(items), true
}

func optionalNullableMap[T any](ctx context.Context, v types.Map, diags *diag.Diagnostics) (nullable.Nullable[map[string]T], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nil, true
	}
	m, ok := expandScalarMap[T](ctx, v, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(m), true
}

func clearedNullableMap[T any](ctx context.Context, v types.Map, diags *diag.Diagnostics) (nullable.Nullable[map[string]T], bool) {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[map[string]T](), true
	}
	m, ok := expandScalarMap[T](ctx, v, diags)
	if !ok {
		return nil, false
	}
	return nullable.NewNullableWithValue(m), true
}

func optionalSlicePtr[T any](items []T, isNullOrUnknown bool) *[]T {
	if isNullOrUnknown {
		return nil
	}
	return &items
}

func optionalMapPtr[T any](m map[string]T, isNullOrUnknown bool) *map[string]T {
	if isNullOrUnknown {
		return nil
	}
	return &m
}
