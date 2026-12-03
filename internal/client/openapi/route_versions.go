// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package openapi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

//go:embed route_versions.json
var routeVersionsJSON []byte

// RouteVersion records the first Logfire release (and optional Helm chart)
// that exposed a public API route.
type RouteVersion struct {
	MinimumRelease string `json:"minimum_release"`
	MinimumChart   string `json:"minimum_chart,omitempty"`
}

var (
	routeVersionsOnce sync.Once
	routeVersionsMap  map[string]RouteVersion
)

func loadRouteVersions() map[string]RouteVersion {
	routeVersionsOnce.Do(func() {
		if err := json.Unmarshal(routeVersionsJSON, &routeVersionsMap); err != nil {
			panic(fmt.Sprintf("parse embedded route_versions.json: %v", err))
		}
	})
	return routeVersionsMap
}

// RouteVersions returns a copy of all known minimum route versions keyed by
// "METHOD /api/..." (with OpenAPI path templates where parameterized).
func RouteVersions() map[string]RouteVersion {
	src := loadRouteVersions()
	out := make(map[string]RouteVersion, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// LookupRouteVersion returns the known minimum Logfire release for an exact
// "METHOD /api/..." route key.
func LookupRouteVersion(method, apiPath string) (RouteVersion, bool) {
	v, ok := loadRouteVersions()[method+" "+apiPath]
	return v, ok
}
