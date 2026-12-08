// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestNullableAndOptionalHelpers(t *testing.T) {
	t.Parallel()

	type sampleEnum string

	if got := clearedNullableFloat64(types.Float64Null()); !got.IsNull() || !got.IsSpecified() {
		t.Fatalf("clearedNullableFloat64(null): specified=%v null=%v, want specified+null", got.IsSpecified(), got.IsNull())
	}
	if got := clearedNullableFloat64(types.Float64Unknown()); !got.IsNull() || !got.IsSpecified() {
		t.Fatalf("clearedNullableFloat64(unknown): specified=%v null=%v, want specified+null", got.IsSpecified(), got.IsNull())
	}
	if got, err := clearedNullableFloat64(types.Float64Value(1.5)).Get(); err != nil || got != 1.5 {
		t.Fatalf("clearedNullableFloat64(1.5): got=%v err=%v, want 1.5", got, err)
	}

	if got := clearedNullableEnum[sampleEnum](types.StringNull()); !got.IsNull() || !got.IsSpecified() {
		t.Fatalf("clearedNullableEnum(null): specified=%v null=%v, want specified+null", got.IsSpecified(), got.IsNull())
	}
	if got, err := clearedNullableEnum[sampleEnum](types.StringValue("fast")).Get(); err != nil || got != "fast" {
		t.Fatalf("clearedNullableEnum(fast): got=%q err=%v, want fast", got, err)
	}

	if got := optionalEnumPtr[sampleEnum](types.StringNull()); got != nil {
		t.Fatalf("optionalEnumPtr(null) = %v, want nil", *got)
	}
	if got := optionalEnumPtr[sampleEnum](types.StringUnknown()); got != nil {
		t.Fatalf("optionalEnumPtr(unknown) = %v, want nil", *got)
	}
	if got := optionalEnumPtr[sampleEnum](types.StringValue("safe")); got == nil || *got != "safe" {
		t.Fatalf("optionalEnumPtr(safe) = %v, want safe", got)
	}

	if got := optionalEnumValue[sampleEnum](nil); !got.IsNull() {
		t.Fatalf("optionalEnumValue(nil) = %v, want null", got)
	}
	safe := sampleEnum("safe")
	if got := optionalEnumValue(&safe); got.ValueString() != "safe" {
		t.Fatalf("optionalEnumValue(safe) = %q, want safe", got.ValueString())
	}
}
