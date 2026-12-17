// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

const (
	// tokenExchangePath is the OAuth token endpoint backing the RFC 8693
	// instance-admin exchange that mints short-lived org-scoped credentials.
	tokenExchangePath = "/api/oauth/token"

	// organizationContextScopes are the base scopes of every token that a
	// client from ForOrganization sends, the organization routes included. One
	// set means one exchange per organization, and the token endpoint allows
	// 20 exchanges a minute and 100 an hour from one address. The token is a
	// service caller without a user, so this set is its whole permission
	// boundary. The exchange refuses instance:* and organization:admin. The
	// gateway scopes are absent on purpose: instances before 2026-10-15 reject
	// an unknown scope for the whole exchange, and organization:read and
	// organization:write cover the gateway routes.
	organizationContextScopes = "organization:read organization:write organization:create_project organization:read_member organization:write_member organization:read_channel organization:write_channel organization:create_api_key organization:read_api_key organization:write_api_key project:read project:write project:read_token project:write_token project:read_dashboard project:write_dashboard project:read_alert project:write_alert"

	// organizationContextDelegatedScopes extends organizationContextScopes
	// with the project-bound pass-on scopes accepted alongside
	// organization:create_api_key on Logfire v2026-11-27.01 through
	// v2026-12-14.xx (before project:write_sourcemaps was renamed to
	// project:write_debug_artifacts), so exchanged tokens on 0.16.0-0.16.5
	// can still mint project-scoped gateway, OTLP, and sourcemap API keys.
	organizationContextDelegatedScopes = organizationContextScopes + " project:gateway_proxy project:read_otlp project:write_otlp project:write_sourcemaps"

	// organizationContextExtendedScopes extends organizationContextScopes
	// with the current delegable project-bound scopes (using
	// project:write_debug_artifacts instead of the removed
	// project:write_sourcemaps), dedicated gateway and trust-policy scopes,
	// and the remaining delegable workload scopes (audit logs, datasets,
	// variables) accepted on Logfire v2026-12-15.01+.
	organizationContextExtendedScopes = organizationContextScopes + " project:gateway_proxy project:read_otlp project:write_otlp project:write_debug_artifacts organization:read_gateway organization:write_gateway organization:read_trust_policy organization:write_trust_policy organization:auditlog project:read_datasets project:write_datasets project:read_variables"

	// exchangeExpiresInSeconds mirrors the backend automation example. The
	// server rejects a value above its configured JWT max age.
	exchangeExpiresInSeconds = 900

	// tokenExchangeMinimumRelease is the first release with the
	// instance-admin token exchange.
	tokenExchangeMinimumRelease = "v2026-06-25.01"

	// flightTimeout bounds an exchange that concurrent requests share. It
	// covers fallback retries (without expires_in or delegated scopes) and
	// transient retries.
	flightTimeout = 3 * defaultRequestTimeout

	// tokenExpiryMargin shaves the cached credential's validity so a token is
	// never used seconds before its server-side expiry.
	tokenExpiryMargin = 30 * time.Second

	// organizationContextPath is the org-context route namespace: the org is
	// resolved from the token, not from the path.
	organizationContextPath = "/api/v1/organization/"
)

// organizationContextScopeTiers lists the cumulative token-exchange scope sets
// from newest to oldest. On invalid_scope (other than a missing instance:admin
// subject key), organizationContextToken steps down one tier and latches the
// working index on clientShared so older self-hosted releases keep working
// without repeating rejected exchanges.
var organizationContextScopeTiers = []string{
	organizationContextExtendedScopes,
	organizationContextDelegatedScopes,
	organizationContextScopes,
}

// OAuthTokenError is an RFC 6749 flat-envelope error from the token endpoint
// ({"error": ..., "error_description": ...}). `invalid_target` means the
// audience names no existing organization.
type OAuthTokenError struct {
	StatusCode  int
	Code        string
	Description string
}

func (e *OAuthTokenError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf(
			"token exchange failed (%s): %s", e.Code, e.Description)
	}
	return fmt.Sprintf("token exchange failed (%s)", e.Code)
}

// IsInvalidTargetError reports whether the error is a token-exchange rejection
// whose audience names no existing organization. For a managed organization
// that means it no longer exists.
func IsInvalidTargetError(err error) bool {
	var oauthErr *OAuthTokenError
	return errors.As(err, &oauthErr) && oauthErr.Code == "invalid_target"
}

// InstanceAdminRequiredError reports that the token exchange refused the API
// key because it is not an instance-admin key.
type InstanceAdminRequiredError struct {
	Organization string
	Err          *OAuthTokenError
}

func (e *InstanceAdminRequiredError) Error() string {
	return fmt.Sprintf("cannot act in organization %q: the api_key must be an instance-admin API key (scope instance:admin) created in the self-hosted admin organization. %s", e.Organization, e.Err)
}

func (e *InstanceAdminRequiredError) Unwrap() error { return e.Err }

// UnknownOrganizationError reports that the token exchange knows no
// organization of this name. The organization never existed, was deleted, or
// was renamed outside Terraform.
type UnknownOrganizationError struct {
	Organization string
	Err          *OAuthTokenError
}

func (e *UnknownOrganizationError) Error() string {
	return fmt.Sprintf("organization %q does not exist on this instance; if it was renamed, set the new name", e.Organization)
}

func (e *UnknownOrganizationError) Unwrap() error { return e.Err }

// tokenExchangeError marks non-OAuth errors originating from postTokenExchange
// so an outer APIClient.send call does not double-wrap them with "execute request:".
type tokenExchangeError struct {
	err error
}

func (e *tokenExchangeError) Error() string { return e.err.Error() }
func (e *tokenExchangeError) Unwrap() error { return e.err }

type orgTokenEntry struct {
	token   string
	expires time.Time
}

type tokenExchangeResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// organizationContextToken returns a short-lived token for orgName, exchanging
// the instance-admin API key at the OAuth token endpoint and caching the result
// until shortly before its expiry. rejected is a token that the server just
// refused with 401. A cached token that differs from it replaced it already and
// is returned without another exchange.
//
// Concurrent requests for one organization share one exchange. The exchange
// runs on a context that cancellation of the first request does not end, and
// with idempotent POST retries enabled, because every waiting request depends
// on it. The cache lock is never held across the exchange.
func (c *APIClient) organizationContextToken(ctx context.Context, orgName, rejected string) (string, error) {
	cached := func() (string, bool) {
		c.shared.tokenMu.Lock()
		defer c.shared.tokenMu.Unlock()
		entry, ok := c.shared.tokens[orgName]
		return entry.token, ok && time.Now().Before(entry.expires) &&
			entry.token != rejected
	}
	if token, ok := cached(); ok {
		return token, nil
	}
	result := c.shared.exchanges.DoChan(orgName, func() (any, error) {
		if token, ok := cached(); ok {
			return token, nil
		}
		detached := WithIdempotentRetry(context.WithoutCancel(ctx))
		detached, cancel := context.WithTimeout(detached, flightTimeout)
		defer cancel()

		tier := int(c.shared.exchangeScopeTier.Load())
		if tier < 0 || tier >= len(organizationContextScopeTiers) {
			tier = len(organizationContextScopeTiers) - 1
		}
		form := url.Values{
			"grant_type": {
				"urn:ietf:params:oauth:grant-type:token-exchange",
			},
			"subject_token": {c.token},
			"subject_token_type": {
				"urn:ietf:params:oauth:token-type:access_token",
			},
			"audience": {
				strings.TrimSuffix(c.BaseURL.String(), "/") + "/" + orgName,
			},
			"scope":      {organizationContextScopeTiers[tier]},
			"expires_in": {strconv.Itoa(exchangeExpiresInSeconds)},
		}
		var out tokenExchangeResponse
		var err error
		var oauthErr *OAuthTokenError
	retry:
		for {
			err = c.postTokenExchange(detached, form, &out)
			if !errors.As(err, &oauthErr) {
				break
			}
			switch {
			case form.Has("expires_in") && oauthErr.Code == "invalid_request" &&
				strings.HasPrefix(oauthErr.Description, "expires_in"):
				// The instance's JWT max age is shorter. Without expires_in the
				// token lives for that max age.
				form.Del("expires_in")
			case tier+1 < len(organizationContextScopeTiers) &&
				oauthErr.Code == "invalid_scope" &&
				!strings.Contains(oauthErr.Description, "instance:admin"):
				// Older self-hosted instances reject newer or project-bound
				// scopes on token exchange. Step down one tier and latch the
				// lower tier monotonically so subsequent exchanges on this
				// client do not spend extra rate-limit quota.
				tier++
				for {
					prev := c.shared.exchangeScopeTier.Load()
					if int(prev) >= tier || c.shared.exchangeScopeTier.CompareAndSwap(prev, int32(tier)) {
						break
					}
				}
				form.Set("scope", organizationContextScopeTiers[tier])
			default:
				break retry
			}
		}
		if err != nil {
			// Wrap the two refusals that users can act on. The exchange
			// answers invalid_scope with "subject_token must include
			// instance:admin" to a key that is not an instance-admin key. It
			// answers invalid_target "unknown organization" to an organization
			// name it does not know. The server names the organization it read
			// from the audience, and an extra path in base_url makes that
			// another name, which keeps the server's text. IsInvalidTargetError
			// still holds for the wrapped error.
			if errors.As(err, &oauthErr) {
				unknown := "unknown organization: '" + orgName + "'"
				switch {
				case oauthErr.Code == "invalid_scope" &&
					strings.Contains(oauthErr.Description, "instance:admin"):
					err = &InstanceAdminRequiredError{
						Organization: orgName, Err: oauthErr}
				case oauthErr.Code == "invalid_target" &&
					oauthErr.Description == unknown:
					err = &UnknownOrganizationError{
						Organization: orgName, Err: oauthErr}
				}
			}
			return "", err
		}
		if out.AccessToken == "" {
			return "", &tokenExchangeError{err: errors.New("token exchange returned no access token")}
		}

		valid := time.Duration(out.ExpiresIn) * time.Second
		if valid <= 0 {
			valid = exchangeExpiresInSeconds * time.Second
		}
		if valid > 2*tokenExpiryMargin {
			valid -= tokenExpiryMargin
		} else {
			valid /= 2
		}
		c.shared.tokenMu.Lock()
		c.shared.tokens[orgName] = orgTokenEntry{
			token:   out.AccessToken,
			expires: time.Now().Add(valid),
		}
		c.shared.tokenMu.Unlock()
		return out.AccessToken, nil
	})
	select {
	case r := <-result:
		token, _ := r.Val.(string)
		return token, r.Err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// postTokenExchange posts a form-encoded body and decodes a JSON response,
// sharing the retry transport with doJSON. No Authorization header is set: the
// token endpoint authenticates through the request body. It uses the generated
// request builder with raw form bytes because the public OpenAPI schema for
// /oauth/token omits the RFC 8693 token-exchange form fields (subject_token,
// subject_token_type, audience, expires_in).
//
// A failed answer with the RFC 6749 flat envelope becomes an OAuthTokenError. A
// 404 without it means the instance does not serve the exchange. Any other
// answer keeps its message but drops its HTTP status, because callers read a
// 404 from a resource route as a deleted resource, and an exchange failure
// must never look like one.
func (c *APIClient) postTokenExchange(ctx context.Context, form url.Values, out *tokenExchangeResponse) error {
	body := strings.NewReader(form.Encode())
	req, err := openapi.NewOauthTokenOauthTokenPostRequestWithBody(
		c.openapiServer(), nil, "application/x-www-form-urlencoded", body)
	if err != nil {
		return &tokenExchangeError{err: err}
	}
	req = req.WithContext(ctx)

	resp, err := c.send(req, http.StatusOK)
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		var envelope struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		jsonErr := json.Unmarshal([]byte(apiErr.Message), &envelope)
		switch {
		case jsonErr == nil && envelope.Error != "":
			return &OAuthTokenError{
				StatusCode:  apiErr.StatusCode,
				Code:        envelope.Error,
				Description: envelope.ErrorDescription,
			}
		case apiErr.StatusCode == http.StatusNotFound:
			return &EndpointUnavailableError{
				Method:         http.MethodPost,
				Path:           tokenExchangePath,
				MinimumRelease: tokenExchangeMinimumRelease,
				BackendVersion: apiErr.BackendVersion,
			}
		}
		return &tokenExchangeError{err: fmt.Errorf("token exchange failed: %s", apiErr.Error())}
	}
	if err != nil {
		return &tokenExchangeError{err: err}
	}
	defer drainResponse(resp)

	err = json.NewDecoder(resp.Body).Decode(out)
	if err != nil && err != io.EOF {
		return &tokenExchangeError{err: fmt.Errorf("decode response: %w", err)}
	}
	return nil
}

// GetOrganizationContext reads the organization named orgName through the
// org-context route, authenticating with a short-lived exchanged credential.
// An invalid_target error (IsInvalidTargetError) or a 404 (IsNotFoundError)
// means the organization no longer exists.
func (c *APIClient) GetOrganizationContext(ctx context.Context, orgName string) (*OrganizationRead, error) {
	return c.ForOrganization(orgName).getCurrentOrganization(ctx)
}

// UpdateOrganizationContext updates the organization named orgName through the
// org-context route. The audience (orgName) must be the organization's
// current name: a rename is delivered in the payload, not in the audience.
func (c *APIClient) UpdateOrganizationContext(ctx context.Context, orgName string, in OrganizationUpdate) (*OrganizationRead, error) {
	out, err := c.ForOrganization(orgName).updateCurrentOrganization(ctx, in)
	if err != nil {
		return nil, err
	}
	if out.OrganizationName != orgName {
		c.forgetOrganizationToken(orgName)
	}
	return out, nil
}

// forgetOrganizationToken drops the cached token for a name that a rename or a
// delete freed. The token stays bound to the old organization, so another
// organization that takes the name must get its own.
func (c *APIClient) forgetOrganizationToken(orgName string) {
	c.shared.tokenMu.Lock()
	defer c.shared.tokenMu.Unlock()
	delete(c.shared.tokens, orgName)
}

// DeleteOrganizationContext deletes the organization named orgName through
// the org-context route.
func (c *APIClient) DeleteOrganizationContext(ctx context.Context, orgName string) error {
	err := c.ForOrganization(orgName).deleteCurrentOrganization(ctx)
	if err == nil {
		c.forgetOrganizationToken(orgName)
	}
	return err
}
