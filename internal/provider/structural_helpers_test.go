// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"
)

func TestStructuralJSONHelpersRoundTripAndErrors(t *testing.T) {
	t.Parallel()
	var diags diag.Diagnostics

	// Null -> nil / unspecified / explicit null.
	if m, ok := expandJSONObject(jsontypes.NewNormalizedNull(), "json_schema", &diags); !ok || m != nil {
		t.Fatalf("expandJSONObject(null) = (%v, %v), want (nil, true)", m, ok)
	}
	if n, ok := optionalNullableJSONObject(jsontypes.NewNormalizedNull(), "json_schema", &diags); !ok || n != nil {
		t.Fatalf("optionalNullableJSONObject(null) = (%v, %v), want (nil, true)", n, ok)
	}
	if n, ok := clearedNullableJSONObject(jsontypes.NewNormalizedNull(), "json_schema", &diags); !ok || !n.IsNull() {
		t.Fatalf("clearedNullableJSONObject(null) = (%v, %v), want explicit null", n, ok)
	}

	// Valid JSON object round-trip.
	raw := jsontypes.NewNormalizedValue(`{"type": "string", "minLength": 1}`)
	nOpt, ok := optionalNullableJSONObject(raw, "json_schema", &diags)
	if !ok || diags.HasError() {
		t.Fatalf("optionalNullableJSONObject failed: %v", diags)
	}
	nClr, ok := clearedNullableJSONObject(raw, "json_schema", &diags)
	if !ok || diags.HasError() {
		t.Fatalf("clearedNullableJSONObject failed: %v", diags)
	}
	gotFlat := flattenNullableJSONObject(nOpt, "json_schema", &diags)
	if gotFlat.IsNull() || diags.HasError() {
		t.Fatalf("flattenNullableJSONObject failed: %v", diags)
	}
	mVal, _ := nClr.Get()
	if gotPtr := flattenJSONObjectPtr(&mVal, "json_schema", &diags); gotPtr.IsNull() {
		t.Fatal("flattenJSONObjectPtr returned null for non-nil map")
	}
	if gotNilPtr := flattenJSONObjectPtr(nil, "json_schema", &diags); !gotNilPtr.IsNull() {
		t.Fatal("flattenJSONObjectPtr(nil) should return null")
	}
	if gotNull := flattenNullableJSONObject(nullable.NewNullNullable[map[string]any](), "json_schema", &diags); !gotNull.IsNull() {
		t.Fatal("flattenNullableJSONObject(null) should return null")
	}

	// Invalid JSON reports diagnostic error.
	var errDiags diag.Diagnostics
	if _, ok := expandJSONObject(jsontypes.NewNormalizedValue(`{invalid`), "json_schema", &errDiags); ok || !errDiags.HasError() {
		t.Fatalf("expected error on invalid JSON, ok=%v diags=%v", ok, errDiags)
	}

	// JSON any value & list round-trips.
	ctx := t.Context()
	if v, ok := expandJSONAny(jsontypes.NewNormalizedNull(), "value", &diags); !ok || v != nil {
		t.Fatalf("expandJSONAny(null) = (%v, %v), want (nil, true)", v, ok)
	}
	val, ok := expandJSONAny(jsontypes.NewNormalizedValue(`"prod"`), "value", &diags)
	if !ok || val != "prod" {
		t.Fatalf("expandJSONAny = (%v, %v), want (prod, true)", val, ok)
	}
	if flat := flattenJSONAny(val, "value", &diags); flat.ValueString() != `"prod"` {
		t.Fatalf("flattenJSONAny = %q, want %q", flat.ValueString(), `"prod"`)
	}
	if got := flattenJSONAnyList(ctx, nil, "values", &diags); !got.IsNull() {
		t.Fatal("flattenJSONAnyList(nil) should return null")
	}
	anyList := flattenJSONAnyList(ctx, []any{"us", float64(42), true}, "items", &diags)
	if len(anyList.Elements()) != 3 {
		t.Fatalf("flattenJSONAnyList len = %d, want 3", len(anyList.Elements()))
	}
	expandedAnyList, ok := expandJSONAnyList(ctx, anyList, "items", &diags)
	if !ok || len(expandedAnyList) != 3 || expandedAnyList[0] != "us" {
		t.Fatalf("expandJSONAnyList = (%v, %v), want 3 elements", expandedAnyList, ok)
	}
	if got, ok := expandJSONAnyList(ctx, types.ListNull(jsontypes.NormalizedType{}), "values", &diags); !ok || got != nil {
		t.Fatalf("expandJSONAnyList(null) = (%v, %v), want (nil, true)", got, ok)
	}
	var anyErrDiags diag.Diagnostics
	if _, ok := expandJSONAny(jsontypes.NewNormalizedValue(`{bad`), "value", &anyErrDiags); ok || !anyErrDiags.HasError() {
		t.Fatalf("expected error on invalid JSON any, ok=%v diags=%v", ok, anyErrDiags)
	}
	var trailingDiags diag.Diagnostics
	if _, ok := expandJSONAny(jsontypes.NewNormalizedValue(`123 456`), "value", &trailingDiags); ok || !trailingDiags.HasError() {
		t.Fatalf("expected error on trailing JSON tokens, ok=%v diags=%v", ok, trailingDiags)
	}
	// Large 64-bit integers beyond float64 precision must round-trip losslessly via json.Number.
	largeInt, ok := expandJSONAny(jsontypes.NewNormalizedValue(`9007199254740993`), "value", &diags)
	if !ok {
		t.Fatalf("expandJSONAny(largeInt) failed: %v", diags)
	}
	if flat := flattenJSONAny(largeInt, "value", &diags); flat.ValueString() != `9007199254740993` {
		t.Fatalf("flattenJSONAny(largeInt) = %q, want %q", flat.ValueString(), `9007199254740993`)
	}
}

func TestStructuralCollectionHelpersPreserveNullVsEmpty(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var diags diag.Diagnostics

	// Lists: null vs empty vs populated.
	if got := flattenScalarList[string](ctx, types.StringType, nil, &diags); !got.IsNull() {
		t.Fatal("flattenScalarList(nil) should be null")
	}
	if got := flattenScalarList(ctx, types.StringType, []string{}, &diags); got.IsNull() || len(got.Elements()) != 0 {
		t.Fatalf("flattenScalarList([]) = %v, want empty non-null list", got)
	}
	vals := []string{"a", "b"}
	list := flattenScalarListPtr(ctx, types.StringType, &vals, &diags)
	if len(list.Elements()) != 2 {
		t.Fatalf("flattenScalarListPtr len = %d, want 2", len(list.Elements()))
	}
	if got := flattenScalarListPtr[string](ctx, types.StringType, nil, &diags); !got.IsNull() {
		t.Fatal("flattenScalarListPtr(nil) should be null")
	}
	nList, ok := optionalNullableList[string](ctx, list, &diags)
	if !ok || len(flattenNullableScalarList(ctx, types.StringType, nList, &diags).Elements()) != 2 {
		t.Fatal("optionalNullableList / flattenNullableScalarList round-trip failed")
	}
	cList, ok := clearedNullableList[string](ctx, types.ListNull(types.StringType), &diags)
	if !ok || !cList.IsNull() {
		t.Fatal("clearedNullableList(null) should return explicit null")
	}
	if got := flattenNullableScalarList(ctx, types.StringType, cList, &diags); !got.IsNull() {
		t.Fatal("flattenNullableScalarList(null) should return null")
	}

	// Sets: null vs empty vs populated.
	if got := flattenScalarSet[string](ctx, types.StringType, nil, &diags); !got.IsNull() {
		t.Fatal("flattenScalarSet(nil) should be null")
	}
	set := flattenScalarSetPtr(ctx, types.StringType, &vals, &diags)
	if got := flattenScalarSetPtr[string](ctx, types.StringType, nil, &diags); !got.IsNull() {
		t.Fatal("flattenScalarSetPtr(nil) should be null")
	}
	nSet, ok := optionalNullableSet[string](ctx, set, &diags)
	if !ok || len(flattenNullableScalarSet(ctx, types.StringType, nSet, &diags).Elements()) != 2 {
		t.Fatal("optionalNullableSet / flattenNullableScalarSet round-trip failed")
	}
	cSet, ok := clearedNullableSet[string](ctx, types.SetNull(types.StringType), &diags)
	if !ok || !cSet.IsNull() {
		t.Fatal("clearedNullableSet(null) should return explicit null")
	}
	if items, ok := expandScalarSet[string](ctx, set, &diags); !ok || len(items) != 2 {
		t.Fatalf("expandScalarSet = (%v, %v), want 2 items", items, ok)
	}

	// Maps: null vs empty vs populated.
	weights := map[string]float64{"prod": 0.5}
	if got := flattenScalarMap[float64](ctx, types.Float64Type, nil, &diags); !got.IsNull() {
		t.Fatal("flattenScalarMap(nil) should be null")
	}
	if got := flattenScalarMapPtr[float64](ctx, types.Float64Type, nil, &diags); !got.IsNull() {
		t.Fatal("flattenScalarMapPtr(nil) should be null")
	}
	mVal := flattenScalarMapPtr(ctx, types.Float64Type, &weights, &diags)
	nMap, ok := optionalNullableMap[float64](ctx, mVal, &diags)
	if !ok || len(flattenNullableScalarMap(ctx, types.Float64Type, nMap, &diags).Elements()) != 1 {
		t.Fatal("optionalNullableMap / flattenNullableScalarMap round-trip failed")
	}
	cMap, ok := clearedNullableMap[float64](ctx, types.MapNull(types.Float64Type), &diags)
	if !ok || !cMap.IsNull() {
		t.Fatal("clearedNullableMap(null) should return explicit null")
	}
	if expanded, ok := expandScalarMap[float64](ctx, mVal, &diags); !ok || expanded["prod"] != 0.5 {
		t.Fatalf("expandScalarMap = (%v, %v)", expanded, ok)
	}
	if p := optionalMapPtr(weights, true); p != nil {
		t.Fatal("optionalMapPtr(true) should be nil")
	}
	if p := optionalMapPtr(weights, false); p == nil || (*p)["prod"] != 0.5 {
		t.Fatal("optionalMapPtr(false) should return pointer")
	}
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
}
