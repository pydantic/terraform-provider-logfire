// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"
)

func nullableStringValue(n nullable.Nullable[string]) types.String {
	v, err := n.Get()
	if err != nil {
		return types.StringNull()
	}
	return types.StringValue(v)
}

func nullableStringOrNull(n nullable.Nullable[string]) types.String {
	v, err := n.Get()
	if err != nil || v == "" {
		return types.StringNull()
	}
	return types.StringValue(v)
}

func nullableEnumValue[T ~string](n nullable.Nullable[T]) types.String {
	v, err := n.Get()
	if err != nil {
		return types.StringNull()
	}
	return types.StringValue(string(v))
}

func nullableInt64Value(n nullable.Nullable[int64]) types.Int64 {
	v, err := n.Get()
	if err != nil {
		return types.Int64Null()
	}
	return types.Int64Value(v)
}

func nullableFloat64Value(n nullable.Nullable[float64]) types.Float64 {
	v, err := n.Get()
	if err != nil {
		return types.Float64Null()
	}
	return types.Float64Value(v)
}

func nullableBoolValue(n nullable.Nullable[bool]) types.Bool {
	v, err := n.Get()
	if err != nil {
		return types.BoolNull()
	}
	return types.BoolValue(v)
}

func optionalNullableString(v types.String) nullable.Nullable[string] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return nullable.NewNullableWithValue(v.ValueString())
}

func optionalNonEmptyNullableString(v types.String) nullable.Nullable[string] {
	s := v.ValueString()
	if s == "" {
		return nil
	}
	return nullable.NewNullableWithValue(s)
}

func optionalTrimmedNullableString(v types.String) nullable.Nullable[string] {
	if p := expiresAtPointer(v); p != nil {
		return nullable.NewNullableWithValue(*p)
	}
	return nil
}

func stringOr(s string, fallback types.String) types.String {
	if s == "" {
		return fallback
	}
	return types.StringValue(s)
}

func clearedNullableString(v types.String) nullable.Nullable[string] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(v.ValueString())
}

func optionalNullableInt64(v types.Int64) nullable.Nullable[int64] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return nullable.NewNullableWithValue(v.ValueInt64())
}

func clearedNullableInt64(v types.Int64) nullable.Nullable[int64] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[int64]()
	}
	return nullable.NewNullableWithValue(v.ValueInt64())
}

func optionalNullableFloat64(v types.Float64) nullable.Nullable[float64] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return nullable.NewNullableWithValue(v.ValueFloat64())
}

func clearedNullableFloat64(v types.Float64) nullable.Nullable[float64] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[float64]()
	}
	return nullable.NewNullableWithValue(v.ValueFloat64())
}

func optionalNullableBool(v types.Bool) nullable.Nullable[bool] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return nullable.NewNullableWithValue(v.ValueBool())
}

func clearedNullableBool(v types.Bool) nullable.Nullable[bool] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[bool]()
	}
	return nullable.NewNullableWithValue(v.ValueBool())
}

func optionalNullableEnum[T ~string](v types.String) nullable.Nullable[T] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	return nullable.NewNullableWithValue(T(v.ValueString()))
}

func clearedNullableEnum[T ~string](v types.String) nullable.Nullable[T] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[T]()
	}
	return nullable.NewNullableWithValue(T(v.ValueString()))
}

func optionalEnumPtr[T ~string](v types.String) *T {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	val := T(v.ValueString())
	return &val
}

func optionalEnumValue[T ~string](p *T) types.String {
	if p == nil {
		return types.StringNull()
	}
	return types.StringValue(string(*p))
}
