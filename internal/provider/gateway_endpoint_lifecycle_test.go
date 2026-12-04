// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	endpointTestID  = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00"
	endpointOpenAI  = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed11"
	endpointClaude  = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed22"
	endpointItemURL = "/api/v1/gateway/endpoints/" + endpointTestID + "/"
)

type endpointAPI struct {
	sync.Mutex
	endpoint *logclient.GatewayEndpointRead
	requests map[string]int
	// bodies holds the last request body of each route.
	bodies map[string]map[string]any
	// legacy mimics an instance that predates the routing API. Its reads have no
	// routing field, its create body forbids one, and it has no PUT item route.
	legacy bool
	// routingChanged answers the next PUT with the 409 of a concurrent routing
	// change.
	routingChanged bool
}

// newEndpointAPI mimics the public endpoint API, including float32 weight storage and priority ordering.
func newEndpointAPI(t *testing.T) (*httptest.Server, *endpointAPI) {
	t.Helper()
	api := &endpointAPI{requests: map[string]int{}, bodies: map[string]map[string]any{}}
	server := openapitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if serveOrgToken(w, r) {
			return
		}
		route := r.Method + " " + r.URL.Path
		api.requests[route]++
		// Decode directly into the read shape so the fake endpoint store matches what GET returns.
		var payload logclient.GatewayEndpointRead
		if r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut {
			raw, err := io.ReadAll(r.Body)
			if err == nil {
				err = json.Unmarshal(raw, &payload)
			}
			body := map[string]any{}
			if err == nil {
				err = json.Unmarshal(raw, &body)
			}
			if err != nil {
				t.Errorf("%s body: %v", route, err)
			}
			api.bodies[route] = body
		}
		_, sentRouting := api.bodies[route]["routing"]
		for i := range payload.Providers {
			if payload.Providers[i].Weight == 0 {
				t.Errorf("%s sent provider %s without a weight", route, payload.Providers[i].ProviderId)
			}
			payload.Providers[i].Weight = float64(float32(payload.Providers[i].Weight))
		}
		sort.SliceStable(payload.Providers, func(i, j int) bool {
			return payload.Providers[i].Priority > payload.Providers[j].Priority
		})
		switch route {
		case "POST /api/v1/gateway/endpoints/":
			if api.legacy && sentRouting {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"detail":[{"type":"extra_forbidden","loc":["body","routing"],"msg":"Extra inputs are not permitted"}]}`))
				return
			}
			api.endpoint = &logclient.GatewayEndpointRead{
				Id: endpointTestID, Slug: payload.Slug, Description: payload.Description,
				Providers: payload.Providers, Routing: payload.Routing, CreatedAt: "2026-10-29T00:00:00Z",
			}
			w.WriteHeader(http.StatusCreated)
		case "GET /api/v1/gateway/endpoints/":
			page := map[string]any{"endpoints": []any{}, "next_cursor": nil}
			if api.endpoint != nil && api.endpoint.Slug == r.URL.Query().Get("slug") {
				page["endpoints"] = []any{api.read(t)}
			}
			_ = json.NewEncoder(w).Encode(page)
			return
		case "PATCH " + endpointItemURL:
			api.endpoint.Description = payload.Description
		case "PUT " + endpointItemURL + "providers/":
			api.endpoint.Providers = payload.Providers
		case "PUT " + endpointItemURL:
			if api.routingChanged {
				api.routingChanged = false
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"detail":"The routing of this Endpoint changed during the request. Read the Endpoint, then retry the replace."}`))
				return
			}
			if api.legacy {
				w.WriteHeader(http.StatusMethodNotAllowed)
				_, _ = w.Write([]byte(`{"detail":"Method Not Allowed"}`))
				return
			}
			api.endpoint.Description = payload.Description
			api.endpoint.Providers = payload.Providers
			api.endpoint.Routing = payload.Routing
		case "DELETE " + endpointItemURL:
			api.endpoint = nil
			w.WriteHeader(http.StatusNoContent)
			return
		case "GET " + endpointItemURL:
			if api.endpoint == nil {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"Endpoint not found in this organization."}`))
				return
			}
		default:
			t.Errorf("unexpected API request: %s", route)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.read(t))
	}), openapitest.SkipResponse(func(r *http.Request, resp *http.Response) bool {
		// Scope skips to 200/201 endpoint payloads only so /api/oauth/token, DELETE, and errors stay validated.
		if !strings.HasPrefix(r.URL.Path, "/api/v1/gateway/endpoints/") ||
			(resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated) {
			return false
		}
		api.Lock()
		defer api.Unlock()
		if api.legacy {
			return true
		}
		// Forward-compatibility tests (TestLifecycleGatewayEndpointRoutingUnsupportedStrategy*)
		// intentionally serve a future routing strategy not yet in openapi/api.json.
		if api.endpoint != nil && api.endpoint.Routing != nil {
			if r, err := api.endpoint.Routing.Get(); err == nil && r.Strategy != "" && string(r.Strategy) != "smart" {
				return true
			}
		}
		return false
	}))
	return server, api
}

// read returns the stored endpoint as the API reports it. A current instance
// reports every routing default (with null for unset nullable fields), and a
// legacy one has no routing field.
func (api *endpointAPI) read(t *testing.T) map[string]any {
	t.Helper()
	ep := *api.endpoint
	normalizeUnspecifiedNullables(reflect.ValueOf(&ep))
	raw, err := json.Marshal(&ep)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if api.legacy {
		delete(out, "routing")
	} else if routing, ok := out["routing"].(map[string]any); ok {
		if v, ok := routing["rules"]; !ok || v == nil {
			routing["rules"] = []any{}
		}
		if _, ok := routing["default"]; !ok {
			routing["default"] = nil
		}
	}
	return out
}

// normalizeUnspecifiedNullables sets any unspecified nullable.Nullable[T] field
// (a nil/empty map[bool]T) to explicit null (map[bool]T{false: zero}) so
// generated Read structs marshal the same way FastAPI serializes them.
func normalizeUnspecifiedNullables(v reflect.Value) {
	if !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			normalizeUnspecifiedNullables(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Field(i)
			if f.CanSet() {
				normalizeUnspecifiedNullables(f)
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			normalizeUnspecifiedNullables(v.Index(i))
		}
	case reflect.Map:
		if v.Type().Key().Kind() == reflect.Bool && strings.HasPrefix(v.Type().Name(), "Nullable[") {
			if v.Len() == 0 {
				m := reflect.MakeMapWithSize(v.Type(), 1)
				m.SetMapIndex(reflect.ValueOf(false), reflect.Zero(v.Type().Elem()))
				v.Set(m)
				return
			}
			if val := v.MapIndex(reflect.ValueOf(true)); val.IsValid() {
				cp := reflect.New(val.Type()).Elem()
				cp.Set(val)
				normalizeUnspecifiedNullables(cp)
				v.SetMapIndex(reflect.ValueOf(true), cp)
			}
			return
		}
		for _, k := range v.MapKeys() {
			val := v.MapIndex(k)
			cp := reflect.New(val.Type()).Elem()
			cp.Set(val)
			normalizeUnspecifiedNullables(cp)
			v.SetMapIndex(k, cp)
		}
	}
}

func TestLifecycleGatewayEndpoint(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	config := func(description, providers string) string {
		return lifecycleConfig(server.URL, "gateway_endpoint", fmt.Sprintf("slug = \"default\"\n%s\nproviders = [%s]", description, providers))
	}
	openAI := fmt.Sprintf("{ provider_id = %q, weight = 0.1 }", endpointOpenAI)
	claude := fmt.Sprintf("{ provider_id = %q, priority = 10, active = false }", endpointClaude)
	const resourceName = "logfire_gateway_endpoint.test"
	primary := config(`description = "Primary"`, openAI+", "+claude)
	runUnitTest(t,
		resource.TestStep{
			Config: config("", openAI),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceName, "id", endpointTestID),
				resource.TestCheckNoResourceAttr(resourceName, "description"),
				resource.TestCheckTypeSetElemNestedAttrs(resourceName, "providers.*", map[string]string{
					"provider_id": endpointOpenAI, "weight": "0.1",
				}),
			),
		},
		resource.TestStep{
			Config:           primary,
			ConfigPlanChecks: expectAction(resourceName, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceName, "description", "Primary"),
				resource.TestCheckResourceAttr(resourceName, "providers.#", "2"),
				resource.TestCheckTypeSetElemNestedAttrs(resourceName, "providers.*", map[string]string{
					"provider_id": endpointClaude, "priority": "10", "active": "false",
				}),
			),
		},
		resource.TestStep{Config: primary, ResourceName: resourceName, ImportState: true, ImportStateId: "default", ImportStateVerify: true},
		resource.TestStep{Config: config("", openAI+", "+claude), Check: resource.TestCheckNoResourceAttr(resourceName, "description")},
	)
	api.Lock()
	defer api.Unlock()
	want := map[string]int{
		"POST /api/v1/gateway/endpoints/":       1,
		"PATCH " + endpointItemURL:              2,
		"PUT " + endpointItemURL + "providers/": 1,
		"DELETE " + endpointItemURL:             1,
		"GET /api/v1/gateway/endpoints/":        1,
	}
	for route, count := range want {
		if api.requests[route] != count {
			t.Errorf("%s requests = %d, want %d", route, api.requests[route], count)
		}
	}
	if api.endpoint != nil {
		t.Fatal("destroy left the endpoint in the API")
	}
}

func TestLifecycleGatewayEndpointValidation(t *testing.T) {
	t.Parallel()
	config := func(body string) string {
		return lifecycleConfig("http://127.0.0.1:1", "gateway_endpoint", "slug = \"default\"\n"+body)
	}
	providers := func(elements string) string { return "providers = [" + elements + "]" }
	openAI := fmt.Sprintf("provider_id = %q", endpointOpenAI)
	steps := []resource.TestStep{}
	for body, message := range map[string]string{
		providers(""): "at least 1 elements",
		providers("{ " + openAI + ", active = false }"):                                 "At least one provider must be active",
		providers("{ " + openAI + ", weight = 0 }"):                                     "positive finite number",
		providers("{ " + openAI + ", weight = 1e40 }"):                                  "positive finite number",
		providers("{ provider_id = \"openai\" }"):                                       "must be a lowercase provider UUID",
		providers(fmt.Sprintf("{ provider_id = %q }", strings.ToUpper(endpointOpenAI))): "must be a lowercase provider UUID",
		providers("{ " + openAI + ", priority = -1 }"):                                  "between 0 and 2147483647",
		providers("{ " + openAI + ", priority = 1 }, { " + openAI + " }"):               "Duplicate provider",
		"description = \"Primary\\n\"\n" + providers("{ "+openAI+" }"):                  "must not start or end with whitespace",
		"description = \"Primary\\u00a0\"\n" + providers("{ "+openAI+" }"):              "must not start or end with whitespace",
	} {
		steps = append(steps, resource.TestStep{Config: config(body), PlanOnly: true, ExpectError: regexp.MustCompile(message)})
	}
	runUnitTest(t, steps...)
}

func TestGatewayEndpointValidationDefersUnknownProvider(t *testing.T) {
	t.Parallel()
	r := &GatewayEndpointResource{}
	var schemaResponse fwresource.SchemaResponse
	r.Schema(t.Context(), fwresource.SchemaRequest{}, &schemaResponse)
	providersType, ok := schemaResponse.Schema.Attributes["providers"].GetType().TerraformType(t.Context()).(tftypes.Set)
	if !ok {
		t.Fatal("providers must be a set")
	}
	attributeTypes := map[string]tftypes.Type{}
	attributes := map[string]tftypes.Value{}
	for name, attribute := range schemaResponse.Schema.Attributes {
		attributeTypes[name] = attribute.GetType().TerraformType(t.Context())
		attributes[name] = tftypes.NewValue(attributeTypes[name], nil)
	}
	attributes["slug"] = tftypes.NewValue(tftypes.String, "default")
	attributes["providers"] = tftypes.NewValue(attributeTypes["providers"], []tftypes.Value{
		tftypes.NewValue(providersType.ElementType, tftypes.UnknownValue),
	})
	config := tfsdk.Config{
		Schema: schemaResponse.Schema,
		Raw:    tftypes.NewValue(tftypes.Object{AttributeTypes: attributeTypes}, attributes),
	}
	var response fwresource.ValidateConfigResponse
	r.ValidateConfig(t.Context(), fwresource.ValidateConfigRequest{Config: config}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("unknown provider must defer validation: %v", response.Diagnostics)
	}
}
