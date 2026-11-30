// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import logclient "github.com/pydantic/terraform-provider-logfire/internal/client"

// gatewayPatternCheckHint ends the error of a write that Logfire refused
// because the Gateway could not check a pattern.
const gatewayPatternCheckHint = ". The Gateway could not check a pattern, so Logfire saved nothing. Apply again shortly."

// gatewayCreateErrorDetail explains a failed create. After a pattern-check 503,
// Logfire stored nothing. After any other failure, the create may have stored
// the resource, so the detail ends with mayHaveStored.
func gatewayCreateErrorDetail(err error, mayHaveStored string) string {
	if logclient.IsGatewayPatternCheckUnavailable(err) {
		return err.Error() + gatewayPatternCheckHint
	}
	return err.Error() + mayHaveStored
}

// gatewayUpdateErrorDetail explains a failed update, and says when a
// pattern-check 503 saved nothing.
func gatewayUpdateErrorDetail(err error) string {
	if logclient.IsGatewayPatternCheckUnavailable(err) {
		return err.Error() + gatewayPatternCheckHint
	}
	return err.Error()
}
