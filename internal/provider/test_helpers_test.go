// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

const (
	testOrgID       = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ec00"
	testOrgTokenStr = `{"access_token":"test-org-token","token_type":"Bearer","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","expires_in":900,"scope":"organization:read organization:write"}`
)

func stringPtr(s string) *string {
	return &s
}

// testOrganizationRead returns a complete OrganizationReadV1 payload matching openapi/api.json.
func testOrganizationRead(id, name string, gatewayEnabled bool) map[string]any {
	return map[string]any{
		"id":                            id,
		"organization_name":             name,
		"subscription_plan":             "non_stripe",
		"has_admin_panel":               false,
		"created_at":                    "2026-01-01T00:00:00Z",
		"updated_at":                    "2026-01-01T00:00:00Z",
		"organization_display_name":     nil,
		"github_handle":                 nil,
		"location":                      nil,
		"avatar":                        nil,
		"links":                         []string{},
		"description":                   nil,
		"spending_cap":                  nil,
		"spending_cap_reached_at":       nil,
		"planless_grace_period_ends_at": nil,
		"gateway_enabled":               gatewayEnabled,
		"ai_enabled":                    false,
		"ai_training_enabled":           false,
	}
}

// testProjectListRead returns a complete ProjectListRead payload matching openapi/api.json.
func testProjectListRead(id, name string) map[string]any {
	return map[string]any{
		"id":                id,
		"project_name":      name,
		"created_at":        "2026-01-01T00:00:00Z",
		"updated_at":        "2026-01-01T00:00:00Z",
		"description":       nil,
		"organization_name": "acme",
		"visibility":        "private",
	}
}
