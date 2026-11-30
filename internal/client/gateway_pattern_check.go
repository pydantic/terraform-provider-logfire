// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusServiceUnavailable &&
		isGatewayPatternCheckBody([]byte(apiErr.Message))
}

// isGatewayPatternCheckResponse reports whether resp is the pattern-check 503.
// The retrying transport does not retry it. Logfire asks for a wait of 30
// seconds, so the retries would only run until the request timeout. The
// function reads the start of the body and puts it back, so the caller still
// reads the whole body.
func isGatewayPatternCheckResponse(resp *http.Response) bool {
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Body == nil {
		return false
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	return err == nil && isGatewayPatternCheckBody(head)
}

// isGatewayPatternCheckBody reports whether body is a JSON error whose detail
// is the pattern-check text.
func isGatewayPatternCheckBody(body []byte) bool {
	var problem struct {
		Detail string `json:"detail"`
	}
	return json.Unmarshal(body, &problem) == nil && problem.Detail == gatewayPatternCheckDetail
}
