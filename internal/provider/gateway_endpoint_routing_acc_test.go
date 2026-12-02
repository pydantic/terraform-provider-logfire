// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

// requireGatewayRoutingAcceptance skips the routing acceptance tests unless
// LOGFIRE_GATEWAY_ROUTING_ACC is set. They need an instance with the routing
// API, and an organization with Smart routing and the Gateway routing API.
func requireGatewayRoutingAcceptance(t *testing.T) {
	t.Helper()
	if os.Getenv("LOGFIRE_GATEWAY_ROUTING_ACC") == "" {
		t.Skip("set LOGFIRE_GATEWAY_ROUTING_ACC=1 to test endpoint routing against an instance with the routing API")
	}
}

// testAccGatewayRoutingProviders declares two OpenAI providers with unused
// keys. Nothing sends a Gateway request to them.
func testAccGatewayRoutingProviders(suffix string) string {
	return fmt.Sprintf(`
resource "logfire_gateway_provider" "a" {
  slug    = "acc-routing-a-%[1]s"
  vendor  = "openai"
  api_key = "sk-unused"
}

resource "logfire_gateway_provider" "b" {
  slug    = "acc-routing-b-%[1]s"
  vendor  = "openai"
  api_key = "sk-unused"
}
`, suffix)
}

func testAccGatewayRoutingEndpoint(suffix, providers, routing string) string {
	return testAccProviderConfig() + testAccGatewayRoutingProviders(suffix) + fmt.Sprintf(`
resource "logfire_gateway_endpoint" "test" {
  slug      = "acc-routing-%s"
  providers = [%s]
  %s
}
`, suffix, providers, routing)
}

func testAccSmartRouting(fast, standard, when string) string {
	return fmt.Sprintf(`routing = {
    strategy        = "smart"
    expose_decision = true
    groups = {
      fast = {
        description = "Fast tier"
        targets     = [{ provider_id = logfire_gateway_provider.%s.id, model = "gpt-5-mini" }]
      }
      standard = {
        targets = [{ provider_id = logfire_gateway_provider.%s.id }]
      }
    }
    rules   = [{ id = "fast", group = "fast", when = %q }]
    default = "standard"
  }`, fast, standard, when)
}

func TestAccGatewayEndpointRouting(t *testing.T) {
	requireGatewayRoutingAcceptance(t)
	t.Parallel()
	const address = "logfire_gateway_endpoint.test"
	suffix := strings.ToLower(acctest.RandStringFromCharSet(6, acctest.CharSetAlphaNum))
	onlyA := "{ provider_id = logfire_gateway_provider.a.id }"
	onlyB := "{ provider_id = logfire_gateway_provider.b.id }"
	tier := `"x-routing-tier" in request.headers && request.headers["x-routing-tier"] == "fast"`
	update := accPreApply(plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate))
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccGatewayRoutingEndpoint(suffix, onlyA, ""),
				Check:  resource.TestCheckNoResourceAttr(address, "routing.strategy"),
			},
			{
				Config:           testAccGatewayRoutingEndpoint(suffix, onlyA, testAccSmartRouting("a", "a", tier)),
				ConfigPlanChecks: update,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(address, "routing.strategy", "smart"),
					resource.TestCheckResourceAttr(address, "routing.rules.0.id", "fast"),
					resource.TestCheckResourceAttr(address, "routing.groups.fast.description", "Fast tier"),
				),
			},
			{
				Config:           testAccGatewayRoutingEndpoint(suffix, onlyA, testAccSmartRouting("a", "a", "request.stream")),
				ConfigPlanChecks: update,
				Check:            resource.TestCheckResourceAttr(address, "routing.rules.0.when", "request.stream"),
			},
			// Logfire compiles the CEL at apply time and stores nothing on an error.
			{
				Config:      testAccGatewayRoutingEndpoint(suffix, onlyA, testAccSmartRouting("a", "a", "request.stream &&")),
				ExpectError: wrappedText("invalid CEL expressions"),
			},
			// One apply moves the routing to provider b and removes provider a.
			{
				Config:           testAccGatewayRoutingEndpoint(suffix, onlyB, testAccSmartRouting("b", "b", "request.stream")),
				ConfigPlanChecks: update,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(address, "providers.#", "1"),
					resource.TestCheckResourceAttrPair(address, "routing.groups.standard.targets.0.provider_id",
						"logfire_gateway_provider.b", "id"),
				),
			},
			{
				ResourceName:      address,
				ImportState:       true,
				ImportStateIdFunc: func(*terraform.State) (string, error) { return "acc-routing-" + suffix, nil },
				ImportStateVerify: true,
			},
			{
				Config:           testAccGatewayRoutingEndpoint(suffix, onlyB, ""),
				ConfigPlanChecks: update,
				Check:            resource.TestCheckNoResourceAttr(address, "routing.strategy"),
			},
		},
	})
}

// A policy saved in the Logfire UI imports with no diff when the
// configuration matches its public form. The test saves the policy through the
// UI API, so it needs LOGFIRE_ACC_UI_TOKEN and LOGFIRE_ACC_UI_ORGANIZATION for a
// local stack.
func TestAccGatewayEndpointRoutingUISavedPolicy(t *testing.T) {
	requireGatewayRoutingAcceptance(t)
	uiToken, organization := os.Getenv("LOGFIRE_ACC_UI_TOKEN"), os.Getenv("LOGFIRE_ACC_UI_ORGANIZATION")
	if uiToken == "" || organization == "" {
		t.Skip("set LOGFIRE_ACC_UI_TOKEN and LOGFIRE_ACC_UI_ORGANIZATION to save a policy through the UI API")
	}
	t.Parallel()
	const address = "logfire_gateway_endpoint.test"
	suffix := strings.ToLower(acctest.RandStringFromCharSet(6, acctest.CharSetAlphaNum))
	slug := "acc-routing-" + suffix
	providers := "{ provider_id = logfire_gateway_provider.a.id }, { provider_id = logfire_gateway_provider.b.id }"
	weighted := testAccGatewayRoutingEndpoint(suffix, providers, "")
	// A schema 1 policy: each rule lists its own providers by priority. Logfire
	// reads it as one group for each distinct list, named after its first rule,
	// and `standard` for the default. The policy has 17 rules, so it reads as 18
	// groups, more than a changed policy may have.
	var groups, rules []string
	for i := range uiSchema1Rules {
		groups = append(groups, fmt.Sprintf(
			"r%[1]d = { targets = [{ provider_id = logfire_gateway_provider.b.id, model = \"m%[1]d\" }] }", i))
		rules = append(rules, fmt.Sprintf("{ id = \"r%[1]d\", when = \"request.model == 'm%[1]d'\", group = \"r%[1]d\" }", i))
	}
	imported := testAccGatewayRoutingEndpoint(suffix, providers, fmt.Sprintf(`routing = {
    strategy = "smart"
    groups = {
      standard = { targets = [{ provider_id = logfire_gateway_provider.a.id }, { provider_id = logfire_gateway_provider.b.id }] }
      %s
    }
    rules   = [%s]
    default = "standard"
  }`, strings.Join(groups, "\n      "), strings.Join(rules, ", ")))
	var ui uiPolicy
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: weighted},
			{
				PreConfig: func() { ui = saveUISchema1Policy(t, uiToken, organization, slug) },
				Config:    imported,
				// The refresh reads the UI policy, so the plan is a no-op.
				ConfigPlanChecks: accPreApply(plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop)),
			},
			{
				ResourceName:      address,
				ImportState:       true,
				ImportStateIdFunc: func(*terraform.State) (string, error) { return slug, nil },
				ImportStateVerify: true,
			},
			{Config: imported, PlanOnly: true},
			// An unchanged policy is sent back with a description change.
			{
				Config: strings.Replace(imported, "providers = [", "description = \"UI policy\"\n  providers = [", 1),
				ConfigPlanChecks: accPreApply(
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(address, "routing.groups.%", "18"),
					// Logfire kept the stored schema 1 policy and its revision.
					func(*terraform.State) error {
						var stored map[string]any
						ui.call(http.MethodGet, ui.policyPath, nil, &stored)
						policy, _ := stored["policy"].(map[string]any)
						if stored["revision"] != ui.revision || fmt.Sprint(policy["schema_version"]) != "1" {
							return fmt.Errorf("stored policy = %v, want schema 1 at revision %v", stored, ui.revision)
						}
						return nil
					},
				),
			},
		},
	})
}

// uiSchema1Rules is the rule count of the schema 1 policy that the UI saves.
const uiSchema1Rules = 17

// saveUISchema1Policy saves a schema 1 policy on the endpoint through the UI
// API, as an older editor did. Rule i sends the requests for model m<i> to
// provider b, and the default tries a, then b.
func saveUISchema1Policy(t *testing.T, token, organization, slug string) uiPolicy {
	t.Helper()
	base := strings.TrimSuffix(os.Getenv("LOGFIRE_BASE_URL"), "/")
	call := func(method, path string, body, out any) {
		t.Helper()
		var payload bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&payload).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, &payload)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			var detail bytes.Buffer
			_, _ = detail.ReadFrom(resp.Body)
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, detail.String())
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	api, err := logclient.NewAPIClient(base, os.Getenv("LOGFIRE_API_KEY"), http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := api.FindGatewayEndpointBySlug(t.Context(), slug)
	if err != nil {
		t.Fatal(err)
	}
	endpointID := endpoint.Id
	providerFor := map[string]string{}
	for _, name := range []string{"a", "b"} {
		provider, err := api.FindGatewayProviderBySlug(t.Context(), "acc-routing-"+name+"-"+strings.TrimPrefix(slug, "acc-routing-"))
		if err != nil {
			t.Fatal(err)
		}
		providerFor[provider.ID] = name
	}
	gateway := "/ui-api/organizations/" + organization + "/gateway"
	var members []struct {
		ID         string `json:"id"`
		ProviderID string `json:"provider_id"`
	}
	call(http.MethodGet, gateway+"/endpoints/"+endpointID+"/members/", nil, &members)
	memberFor := map[string]string{}
	for _, member := range members {
		memberFor[providerFor[member.ProviderID]] = member.ID
	}
	if memberFor["a"] == "" || memberFor["b"] == "" {
		t.Fatalf("members of %s: %+v", slug, members)
	}
	rules := make([]any, uiSchema1Rules)
	for i := range rules {
		rules[i] = map[string]any{
			"id": fmt.Sprintf("r%d", i), "when": fmt.Sprintf("request.model == 'm%d'", i),
			"providers": []any{map[string]any{"member_id": memberFor["b"], "model": fmt.Sprintf("m%d", i)}},
		}
	}
	var saved map[string]any
	policyPath := gateway + "/endpoints/" + endpointID + "/routing-policy/"
	call(http.MethodPut, policyPath, map[string]any{
		"expected_revision": nil,
		"policy": map[string]any{
			"schema_version": 1,
			"rules":          rules,
			"default": map[string]any{"providers": []any{
				map[string]any{"member_id": memberFor["a"], "priority": 10},
				map[string]any{"member_id": memberFor["b"]},
			}},
		},
	}, &saved)
	t.Logf("the UI API saved revision %v of endpoint %s", saved["revision"], slug)
	return uiPolicy{call: call, policyPath: policyPath, revision: saved["revision"]}
}

// uiPolicy is a policy that the UI API saved, with a UI API caller.
type uiPolicy struct {
	call       func(method, path string, body, out any)
	policyPath string
	revision   any
}

// A weighted endpoint that v0.3.2 created plans with no diff in this version.
func TestAccGatewayEndpointWeightedFromV032(t *testing.T) {
	requireGatewayRoutingAcceptance(t)
	t.Parallel()
	suffix := strings.ToLower(acctest.RandStringFromCharSet(6, acctest.CharSetAlphaNum))
	config := testAccGatewayRoutingEndpoint(suffix,
		"{ provider_id = logfire_gateway_provider.a.id, priority = 10 }, { provider_id = logfire_gateway_provider.b.id, weight = 0.5 }",
		`description = "Weighted"`)
	resource.Test(t, resource.TestCase{
		PreCheck: func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				ExternalProviders: map[string]resource.ExternalProvider{
					"logfire": {Source: "registry.terraform.io/pydantic/logfire", VersionConstraint: "0.3.2"},
				},
				Config: config,
			},
			{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Config:                   config,
				ConfigPlanChecks: accPreApply(
					plancheck.ExpectResourceAction("logfire_gateway_endpoint.test", plancheck.ResourceActionNoop)),
			},
		},
	})
}
