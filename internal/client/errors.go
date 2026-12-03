// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// APIError is returned when the Logfire API responds with an unexpected status
// code.
type APIError struct {
	StatusCode int
	Message    string
	// BackendVersion is the release tag reported by the instance's
	// Logfire-Version response header, when the server provides one that is a
	// release (vYYYY-MM-DD.NN). Builds with no release tag report an image
	// identity instead, which carries no version meaning and is left empty.
	BackendVersion string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("API error (status %d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("API error: status %d", e.StatusCode)
}

// releaseVersionPattern matches the platform's release tags, e.g.
// v2026-09-14.01. The Logfire-Version response header carries one when the
// deployment sets it. Builds with no release tag answer with an image identity
// instead, which is not a version clients can compare, so it counts as unknown.
var releaseVersionPattern = regexp.MustCompile(`^v\d{4}-\d{2}-\d{2}\.\d+$`)

func hasStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}

// IsRateLimitError reports whether the error represents an HTTP 429.
func IsRateLimitError(err error) bool {
	return hasStatus(err, http.StatusTooManyRequests)
}

// IsNotFoundError reports whether the error represents an HTTP 404.
func IsNotFoundError(err error) bool {
	return hasStatus(err, http.StatusNotFound)
}

// IsConflictError reports whether the error represents an HTTP 409.
func IsConflictError(err error) bool {
	return hasStatus(err, http.StatusConflict)
}

// apiErrorDetail extracts the string "detail" field from a FastAPI/RFC 9457
// JSON error body, or returns "" when the body is not JSON or has no string
// detail.
func apiErrorDetail(body []byte) string {
	var problem struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &problem) != nil {
		return ""
	}
	return problem.Detail
}

// isMissingRouteNotFound reports whether err is a 404 from an absent route
// (FastAPI's default "Not Found" detail or a proxy body with no JSON detail),
// rather than a domain 404 such as "Organization not found" or an unknown
// template slug.
func isMissingRouteNotFound(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		return false
	}
	detail := apiErrorDetail([]byte(apiErr.Message))
	return detail == "" || detail == "Not Found"
}

// BackendVersionFromError returns the instance's release version reported by an
// API error's Logfire-Version response header, when the instance provides a
// release tag. Builds with no release tag answer with the image identity
// instead, which is not comparable, so this is empty for them; instances old
// enough to be missing API routes usually predate the header entirely.
func BackendVersionFromError(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.BackendVersion
	}
	return ""
}

// EndpointUnavailableError reports a 404 from an API collection route whose
// only possible 404 meaning is that the route does not exist on the instance:
// the instance predates that API. Resources surface it directly, so the
// message names the minimum release (and Helm chart, when known) and any
// version the instance did report.
type EndpointUnavailableError struct {
	Method         string
	Path           string
	MinimumRelease string
	MinimumChart   string
	BackendVersion string
}

func (e *EndpointUnavailableError) Error() string {
	message := "this Logfire instance does not expose " + e.Method + " " + e.Path
	if e.MinimumRelease != "" {
		message += ", which requires Logfire " + e.MinimumRelease + " or newer"
		if e.MinimumChart != "" {
			message += " (Helm chart " + e.MinimumChart + " or newer)"
		}
	}
	if e.BackendVersion != "" {
		message += "; the instance reports version " + e.BackendVersion
	}
	return message + ". Upgrade the instance, or manage this resource in the Logfire UI until then."
}

// unavailableIfNotFound turns a 404 from a collection route into an
// EndpointUnavailableError and returns any other error, or nil, unchanged.
func unavailableIfNotFound(err error, method, path, minimumRelease, minimumChart string) error {
	if !IsNotFoundError(err) {
		return err
	}
	if minimumRelease == "" {
		if rv, ok := openapi.LookupRouteVersion(method, path); ok {
			minimumRelease = rv.MinimumRelease
			minimumChart = rv.MinimumChart
		}
	}
	return &EndpointUnavailableError{
		Method:         method,
		Path:           path,
		MinimumRelease: minimumRelease,
		MinimumChart:   minimumChart,
		BackendVersion: BackendVersionFromError(err),
	}
}

// CheckOpenAPIResponse validates the HTTP status code of an oapi-codegen
// *WithResponse result, turning unexpected statuses into an *APIError (or an
// *EndpointUnavailableError when a known route returns a missing-route 404)
// with any context-attached secrets automatically redacted.
func CheckOpenAPIResponse(ctx context.Context, method, routePath string, resp *http.Response, body []byte, expectedStatus ...int) error {
	if resp == nil {
		return errors.New("empty HTTP response")
	}
	if slices.Contains(expectedStatus, resp.StatusCode) {
		return nil
	}
	msg := string(body)
	if len(body) > maxErrorBodySize {
		msg = string(body[:maxErrorBodySize]) + truncatedSuffix
	}
	version := strings.TrimSpace(resp.Header.Get("Logfire-Version"))
	if !releaseVersionPattern.MatchString(version) {
		version = ""
	}
	var err error = &APIError{
		StatusCode:     resp.StatusCode,
		Message:        msg,
		BackendVersion: version,
	}
	err = redactError(ctx, err)
	if isMissingRouteNotFound(err) {
		if rv, ok := openapi.LookupRouteVersion(method, routePath); ok {
			return &EndpointUnavailableError{
				Method:         method,
				Path:           routePath,
				MinimumRelease: rv.MinimumRelease,
				MinimumChart:   rv.MinimumChart,
				BackendVersion: BackendVersionFromError(err),
			}
		}
	}
	return err
}
