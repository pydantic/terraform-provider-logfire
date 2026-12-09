// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

// catalogRuleFixedAttributes are the arguments that Logfire refuses to change on a catalog rule.
var catalogRuleFixedAttributes = []string{
	"name", "description", "category", "instruction", "message_role", "trigger_pattern", "priority",
	"failure_mode", "action",
}

var gatewayOptimizationRuleHooks = CRUDHooks[GatewayOptimizationRuleModel]{
	WrapClient: func(c *logclient.APIClient) *logclient.APIClient {
		return c.WithGatewayPatternRetryPolicy()
	},
	ModifyPlan: func(ctx context.Context, _ *logclient.APIClient, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
		if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
			return
		}
		var source types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("source"), &source)...)
		if resp.Diagnostics.HasError() || source.ValueString() != "builtin" {
			return
		}
		var changed []string
		for _, name := range catalogRuleFixedAttributes {
			var planned, stored attr.Value
			resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(name), &planned)...)
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(name), &stored)...)
			if resp.Diagnostics.HasError() {
				return
			}
			if !planned.IsUnknown() && !planned.Equal(stored) {
				changed = append(changed, name)
			}
		}
		if len(changed) > 0 {
			resp.Diagnostics.AddError("Catalog optimization rule cannot change",
				"This rule comes from the Logfire optimization catalog, so Logfire allows only enabled and targets "+
					"to change. The configuration changes: "+strings.Join(changed, ", ")+". "+
					"Set each of them to the value that Logfire stores. terraform state show lists the stored values.")
		}
	},
	WrapError: func(method, _ string, err error) error {
		switch method {
		case http.MethodPost:
			return replacedError{err: err, msg: gatewayCreateErrorDetail(err,
				". A failed request may have stored the rule. "+
					"Check the optimization rule list and import the rule by name before retrying if the name already exists.")}
		case http.MethodPut:
			return replacedError{err: err, msg: gatewayUpdateErrorDetail(err)}
		default:
			return err
		}
	},
}

type replacedError struct {
	err error
	msg string
}

func (e replacedError) Error() string { return e.msg }
func (e replacedError) Unwrap() error { return e.err }
