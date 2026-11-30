// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"encoding/json"
	"errors"
	"net/http"
)

// gatewayPatternCheckDetail is the detail of the 503 that Logfire sends when
// the Gateway cannot check a regular expression of a regex guardrail or an
// optimization rule. Logfire then stores nothing.
const gatewayPatternCheckDetail = "The pattern could not be checked right now. Try saving again shortly."

// IsGatewayPatternCheckUnavailable reports whether err is the 503 of a write
// that Logfire refused because the Gateway could not check a pattern. Another
// 503, for example from a proxy, does not match, because the write may have run.
func IsGatewayPatternCheckUnavailable(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
		return false
	}
	var body struct {
		Detail string `json:"detail"`
	}
	return json.Unmarshal([]byte(apiErr.Message), &body) == nil && body.Detail == gatewayPatternCheckDetail
}
