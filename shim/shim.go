// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package shim

import (
	tfpfprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/pydantic/terraform-provider-logfire/internal/provider"
)

// Option customizes the provider that New returns.
type Option = provider.Option

// WithDashboardManager names the Go program that embeds the provider, such as
// the Pulumi bridge. Logfire shows it as the manager of the dashboards the
// provider writes. The default is Terraform.
func WithDashboardManager(tool string) Option {
	return provider.WithDashboardManager(tool)
}

// WithUserAgent sets the User-Agent header sent on Logfire API requests so Go
// embedders such as the Pulumi bridge can identify themselves (for example
// "pulumi-logfire/<pulumi-version> terraform-provider-logfire/<tf-version>").
// When unset or blank, the provider defaults to
// "terraform-provider-logfire/<version>" (or "terraform-provider-logfire" when
// version is empty).
func WithUserAgent(ua string) Option {
	return provider.WithUserAgent(ua)
}

// New exposes the upstream provider constructor for external consumers.
func New(version string, opts ...Option) func() tfpfprovider.Provider {
	return provider.New(version, opts...)
}
