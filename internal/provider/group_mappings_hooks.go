// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

// groupMappingsID is the fixed ID, because the instance has one group mapping.
const groupMappingsID = "instance"

const groupMappingsHelmValue = "`groupOrganizationMapping`"

var groupMappingsHooks = SingletonHooks[GroupMappingsModel]{
	BeforeCreate: func(ctx context.Context, c *logclient.APIClient, _ GroupMappingsModel, diags *diag.Diagnostics) {
		current, err := c.GetGroupMappings(ctx)
		if err != nil {
			diags.AddError("Read group mappings failed", err.Error())
			return
		}
		if current.ApiMappingStatus == logclient.GroupMappingsStatusOverriddenByEnvironment {
			appendGroupMappingsOverriddenError(diags, "Create group mappings failed")
			return
		}
		if len(current.GroupOrganizationMapping) > 0 {
			diags.AddError("Group mappings already exist", fmt.Sprintf(
				"The instance already stores a mapping for %d group(s). Creating this resource would replace it and change access at the next sign-in. Import the stored mapping with `terraform import logfire_group_mappings.<name> %s`, copy it into the configuration, and apply.",
				len(current.GroupOrganizationMapping), groupMappingsID))
		}
	},
	AfterRead: func(_ context.Context, state *GroupMappingsModel, diags *diag.Diagnostics) {
		if state.APIMappingStatus.ValueString() == "" {
			diags.AddError("Read group mappings failed",
				"this Logfire instance does not report api_mapping_status, so the provider cannot tell whether the Helm value groupOrganizationMapping overrides the API. This requires Logfire v2026-07-22.02 or newer (Helm chart logfire-0.13.36 or newer). Upgrade the instance, or manage the group mapping with the Helm value until then")
			return
		}
		if state.Mapping.IsNull() {
			diags.AddError("Read group mappings failed",
				"the answer to GET /api/v1/instance/group-mappings/ has no group_organization_mapping, so it did not come from the Logfire API. Check that base_url reaches the instance without a proxy or redirect that rewrites it")
			return
		}
		if state.APIMappingStatus.ValueString() == string(logclient.GroupMappingsStatusOverriddenByEnvironment) {
			diags.AddWarning(
				"Group mappings are overridden by the environment",
				"The Helm value "+groupMappingsHelmValue+" is set, so sign-in ignores the mapping that the API stores. Terraform keeps the stored mapping in state. Remove the Helm value for this resource to take effect.")
		}
	},
	AfterUpdate: func(_ context.Context, model *GroupMappingsModel, diags *diag.Diagnostics) {
		if model.Mapping.IsNull() {
			diags.AddError("Update group mappings failed",
				"the answer to PUT /api/v1/instance/group-mappings/ has no group_organization_mapping, so it did not come from the Logfire API. Check that base_url reaches the instance without a proxy or redirect that rewrites it")
			return
		}
		// A write that the instance accepts cannot hit the override, which answers 409 instead.
		model.APIMappingStatus = types.StringValue(string(logclient.GroupMappingsStatusActive))
	},
	AfterDelete: func(_ context.Context, state GroupMappingsModel, diags *diag.Diagnostics) {
		if state.Mapping.IsNull() {
			diags.AddError("Delete group mappings failed",
				"the answer to PUT /api/v1/instance/group-mappings/ has no group_organization_mapping, so it did not come from the Logfire API. Check that base_url reaches the instance without a proxy or redirect that rewrites it")
			return
		}
		// A redirect turns the PUT into a GET, which answers 200 with the stored mapping.
		if n := len(state.Mapping.Elements()); n > 0 {
			diags.AddError("Delete group mappings failed", fmt.Sprintf(
				"The instance still reports a mapping for %d group(s), so the empty mapping was not stored. A redirect in front of the instance turns the write into a read. Set base_url to the address that serves the API without a redirect and destroy again.", n))
		}
	},
	WrapError: func(method, route string, err error) error {
		if method == http.MethodGet {
			return logclient.UnavailableIfMissingRoute(err, method, route, "v2026-07-22.02", "logfire-0.13.36")
		}
		var apiErr *logclient.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case http.StatusConflict:
				return replacedError{err: err, msg: "The Helm value " + groupMappingsHelmValue + " is set, so the API refuses to change the group mapping and sign-in ignores anything stored through it. Remove the Helm value to manage the mapping with Terraform, or run `terraform state rm` to leave the stored mapping in place."}
			case http.StatusBadRequest:
				detail := extractAPIErrorDetail(apiErr.Message)
				return replacedError{err: err, msg: "The instance rejected the mapping: " + detail}
			}
		}
		return err
	},
}

func appendGroupMappingsOverriddenError(diags *diag.Diagnostics, summary string) {
	diags.AddError(summary,
		"The Helm value "+groupMappingsHelmValue+" is set, so the API refuses to change the group mapping and sign-in ignores anything stored through it. Remove the Helm value to manage the mapping with Terraform, or do not use this resource.")
}

func extractAPIErrorDetail(raw string) string {
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err == nil && body.Detail != "" {
		return body.Detail
	}
	return raw
}

// uniqueGroupIDs rejects a repeated group_id at plan time, which the API
// rejects with a 400.
type uniqueGroupIDs struct{}

func (uniqueGroupIDs) Description(context.Context) string {
	return "each group_id appears once"
}

func (v uniqueGroupIDs) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (uniqueGroupIDs) ValidateList(_ context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	seen := map[string]int{}
	for i, element := range req.ConfigValue.Elements() {
		object, _ := element.(types.Object)
		if object.IsNull() || object.IsUnknown() {
			continue
		}
		id, _ := object.Attributes()["group_id"].(types.String)
		if id.IsNull() || id.IsUnknown() {
			continue
		}
		if first, repeated := seen[id.ValueString()]; repeated {
			resp.Diagnostics.AddAttributeError(
				req.Path.AtListIndex(i).AtName("group_id"),
				"Duplicate group_id",
				fmt.Sprintf("group_id %q already appears at index %d. The API rejects a repeated group ID.",
					id.ValueString(), first))
			continue
		}
		seen[id.ValueString()] = i
	}
}
