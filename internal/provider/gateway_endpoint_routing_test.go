// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
)

const endpointResource = "logfire_gateway_endpoint.test"

// endpointAzureOpenAI is a second provider with the OpenAI request format, so
// a group can fall back from OpenAI to it.
const endpointAzureOpenAI = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed33"

// endpointProviders lists OpenAI and Azure OpenAI, with the given extra
// attributes on Azure OpenAI.
func endpointProviders(azure string) string {
	return fmt.Sprintf("providers = [{ provider_id = %q }, { provider_id = %q %s }]",
		endpointOpenAI, endpointAzureOpenAI, azure)
}

// smartRouting is a Smart routing policy with every kind of attribute.
func smartRouting(extra string) string {
	return fmt.Sprintf(`routing = {
  strategy = "smart"
  groups = {
    premium = {
      description = "Hard questions"
      targets = [
        { provider_id = %[1]q, model = "gpt-5" },
        { provider_id = %[2]q, model = "gpt-5" },
      ]
      balance          = "latency"
      session_affinity = "end_user"
      health           = { enabled = true, degraded_error_rate = 0.1 }
      circuit_breaker  = { enabled = false }
    }
    standard = {
      targets = [{ provider_id = %[1]q }]
    }
  }
  rules = [{ id = "streaming", when = "request.stream", group = "premium" }]
  default = "standard"
  group_defaults = {
    circuit_breaker = { enabled = true, cooldown_seconds = 60 }
  }
  %[3]s
}`, endpointOpenAI, endpointAzureOpenAI, extra)
}

// wrappedPattern matches pattern in a diagnostic that Terraform wraps at any
// space.
func wrappedPattern(pattern string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(pattern, " ", `\s+`))
}

// wrappedText matches text in a diagnostic that Terraform wraps at any space.
func wrappedText(text string) *regexp.Regexp {
	return wrappedPattern(regexp.QuoteMeta(text))
}

func endpointConfig(baseURL string, body ...string) string {
	return lifecycleConfig(baseURL, "gateway_endpoint",
		"slug = \"default\"\n"+strings.Join(body, "\n"))
}

func TestLifecycleGatewayEndpointRouting(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	providers := endpointProviders("")
	withRouting := endpointConfig(server.URL, providers, smartRouting(""))
	changed := endpointConfig(server.URL, `description = "Routed"`, providers,
		smartRouting("expose_decision = true"))
	plain := endpointConfig(server.URL, providers)
	described := endpointConfig(server.URL, `description = "Plain"`, providers)
	setRouting := func(routing *logclient.GatewayEndpointRouting) func() {
		return func() {
			api.Lock()
			defer api.Unlock()
			if routing == nil {
				api.endpoint.Routing = nullable.NewNullNullable[logclient.GatewayEndpointRouting]()
			} else {
				api.endpoint.Routing = nullable.NewNullableWithValue(*routing)
			}
		}
	}
	uiPolicy := &logclient.GatewayEndpointRouting{
		Strategy: "smart",
		Groups: map[string]logclient.GatewayRoutingGroup{
			"ui": {Targets: []logclient.GatewayRoutingTarget{{ProviderId: endpointAzureOpenAI}}},
		},
	}
	editedDefault := func() {
		api.Lock()
		defer api.Unlock()
		r := api.endpoint.Routing.MustGet()
		r.Default = nullable.NewNullableWithValue("premium")
		api.endpoint.Routing = nullable.NewNullableWithValue(r)
	}
	runUnitTest(t,
		resource.TestStep{
			Config: withRouting,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(endpointResource, "routing.strategy", "smart"),
				resource.TestCheckResourceAttr(endpointResource, "routing.expose_decision", "false"),
				resource.TestCheckResourceAttr(endpointResource, "routing.default", "standard"),
				resource.TestCheckResourceAttr(endpointResource, "routing.rules.0.group", "premium"),
				resource.TestCheckResourceAttr(endpointResource, "routing.groups.premium.targets.1.provider_id", endpointAzureOpenAI),
				resource.TestCheckResourceAttr(endpointResource, "routing.groups.premium.targets.1.model", "gpt-5"),
				resource.TestCheckResourceAttr(endpointResource, "routing.groups.premium.health.degraded_error_rate", "0.1"),
				resource.TestCheckNoResourceAttr(endpointResource, "routing.groups.premium.health.unhealthy_error_rate"),
				resource.TestCheckResourceAttr(endpointResource, "routing.groups.premium.circuit_breaker.enabled", "false"),
				resource.TestCheckNoResourceAttr(endpointResource, "routing.groups.standard.targets.0.model"),
				resource.TestCheckNoResourceAttr(endpointResource, "routing.groups.standard.balance"),
				resource.TestCheckResourceAttr(endpointResource, "routing.group_defaults.circuit_breaker.cooldown_seconds", "60"),
			),
		},
		// A change of description and routing is one PUT.
		resource.TestStep{
			Config:           changed,
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(endpointResource, "description", "Routed"),
				resource.TestCheckResourceAttr(endpointResource, "routing.expose_decision", "true"),
			),
		},
		resource.TestStep{Config: changed, ResourceName: endpointResource, ImportState: true, ImportStateId: "default", ImportStateVerify: true},
		resource.TestStep{Config: changed, ResourceName: endpointResource, ImportState: true, ImportStateId: endpointTestID, ImportStateVerify: true},
		// A policy edit in the UI is drift that the next apply reverts.
		resource.TestStep{
			PreConfig:        editedDefault,
			Config:           changed,
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(endpointResource, "routing.default", "standard"),
		},
		// An omitted routing removes the policy.
		resource.TestStep{
			Config:           plain,
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckNoResourceAttr(endpointResource, "routing.strategy"),
		},
		// Without routing in the plan or the state, an update uses PATCH.
		resource.TestStep{Config: described},
		// A policy made in the UI is a planned removal.
		resource.TestStep{
			PreConfig:        setRouting(uiPolicy),
			Config:           described,
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckNoResourceAttr(endpointResource, "routing.strategy"),
		},
	)
	api.Lock()
	defer api.Unlock()
	want := map[string]int{
		"POST /api/v1/gateway/endpoints/":       1,
		"PUT " + endpointItemURL:                4,
		"PATCH " + endpointItemURL:              1,
		"PUT " + endpointItemURL + "providers/": 0,
		"DELETE " + endpointItemURL:             1,
	}
	for route, count := range want {
		if api.requests[route] != count {
			t.Errorf("%s requests = %d, want %d", route, api.requests[route], count)
		}
	}
	if body := api.bodies["PUT "+endpointItemURL]; body["routing"] != nil {
		t.Errorf("the last PUT must send routing = null, got %v", body["routing"])
	}
	if _, ok := api.bodies["PUT "+endpointItemURL]["routing"]; !ok {
		t.Error("the last PUT must send the routing field")
	}
	// The body leaves out each option that the configuration omits.
	routing, _ := api.bodies["POST /api/v1/gateway/endpoints/"]["routing"].(map[string]any)
	standard, _ := routing["groups"].(map[string]any)["standard"].(map[string]any)
	if len(standard) != 1 || standard["targets"] == nil {
		t.Errorf("the standard group must send only targets, got %v", standard)
	}
	premium, _ := routing["groups"].(map[string]any)["premium"].(map[string]any)
	if breaker := premium["circuit_breaker"]; fmt.Sprint(breaker) != "map[enabled:false]" {
		t.Errorf("circuit_breaker = %v, want {enabled: false}", breaker)
	}
}

// An import of a stored policy that the configuration matches plans no
// change. Logfire reports a schema 1 policy in its schema 2 form, so this also
// covers a policy saved by an older editor.
func TestLifecycleGatewayEndpointRoutingImportNoDiff(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	api.endpoint = &logclient.GatewayEndpointRead{
		Id: endpointTestID, Slug: "default", CreatedAt: "2026-10-29T00:00:00Z",
		Providers: []logclient.GatewayEndpointProviderRead{
			{ProviderId: endpointOpenAI, Weight: 1, Active: true},
			{ProviderId: endpointAzureOpenAI, Weight: 1, Active: true},
		},
		Routing: nullable.NewNullableWithValue(logclient.GatewayEndpointRouting{
			Strategy: "smart",
			Groups: map[string]logclient.GatewayRoutingGroup{
				"fast": {Targets: []logclient.GatewayRoutingTarget{{ProviderId: endpointOpenAI}}},
				"default": {Targets: []logclient.GatewayRoutingTarget{
					{ProviderId: endpointAzureOpenAI}, {ProviderId: endpointOpenAI},
				}},
			},
			Rules:   []logclient.GatewayRoutingRule{{Id: "short", When: "!request.stream", Group: "fast"}},
			Default: nullable.NewNullableWithValue("default"),
		}),
	}
	config := endpointConfig(server.URL, endpointProviders(""), fmt.Sprintf(`routing = {
  strategy = "smart"
  groups = {
    fast    = { targets = [{ provider_id = %[1]q }] }
    default = { targets = [{ provider_id = %[2]q }, { provider_id = %[1]q }] }
  }
  rules   = [{ id = "short", when = "!request.stream", group = "fast" }]
  default = "default"
}`, endpointOpenAI, endpointAzureOpenAI)) + "\nimport {\n  to = " + endpointResource + "\n  id = \"default\"\n}\n"
	runUnitTest(t, resource.TestStep{
		Config:           config,
		ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionNoop),
	})
	api.Lock()
	defer api.Unlock()
	if n := api.requests["PUT "+endpointItemURL]; n != 0 {
		t.Errorf("an import that matches the configuration sent %d PUT requests", n)
	}
}

// An omitted rules list stays null, and an explicit empty list stays empty.
func TestLifecycleGatewayEndpointRoutingEmptyRules(t *testing.T) {
	t.Parallel()
	server, _ := newEndpointAPI(t)
	routing := func(rules string) string {
		return fmt.Sprintf("routing = {\nstrategy = \"smart\"\ngroups = { only = { targets = [{ provider_id = %q }] } }\n%s\n}",
			endpointOpenAI, rules)
	}
	runUnitTest(t,
		resource.TestStep{
			Config: endpointConfig(server.URL, endpointProviders(""), routing("")),
			Check:  resource.TestCheckNoResourceAttr(endpointResource, "routing.rules.#"),
		},
		resource.TestStep{
			Config: endpointConfig(server.URL, endpointProviders(""), routing("rules = []")),
			Check:  resource.TestCheckResourceAttr(endpointResource, "routing.rules.#", "0"),
		},
	)
}

// An instance that predates the routing API still manages an endpoint without
// routing, and names the minimum release when the configuration sets routing.
func TestLifecycleGatewayEndpointRoutingLegacyInstance(t *testing.T) {
	t.Parallel()
	minimum := "requires Logfire " + logclient.GatewayEndpointRoutingMinimumRelease
	t.Run("update", func(t *testing.T) {
		t.Parallel()
		server, api := newEndpointAPI(t)
		api.legacy = true
		runUnitTest(t,
			resource.TestStep{Config: endpointConfig(server.URL, endpointProviders(""))},
			resource.TestStep{Config: endpointConfig(server.URL, `description = "Plain"`, endpointProviders(", active = false"))},
			resource.TestStep{
				Config:      endpointConfig(server.URL, `description = "Plain"`, endpointProviders(""), smartRouting("")),
				ExpectError: wrappedText("does not expose PUT /api/v1/gateway/endpoints/{endpoint_id}/, which " + minimum),
			},
		)
		api.Lock()
		defer api.Unlock()
		if api.requests["PATCH "+endpointItemURL] != 1 || api.requests["PUT "+endpointItemURL+"providers/"] != 1 {
			t.Errorf("requests = %v, want one PATCH and one PUT providers", api.requests)
		}
	})
	t.Run("create", func(t *testing.T) {
		t.Parallel()
		server, api := newEndpointAPI(t)
		api.legacy = true
		runUnitTest(t, resource.TestStep{
			Config:      endpointConfig(server.URL, endpointProviders(""), smartRouting("")),
			ExpectError: wrappedText("does not expose POST /api/v1/gateway/endpoints/ with routing, which " + minimum),
		})
	})
}

func TestLifecycleGatewayEndpointRoutingValidation(t *testing.T) {
	t.Parallel()
	const baseURL = "http://127.0.0.1:1"
	providers := endpointProviders("")
	routing := func(body string) string {
		return endpointConfig(baseURL, providers, "routing = {\nstrategy = \"smart\"\n"+body+"\n}")
	}
	group := func(targets string, options ...string) string {
		return fmt.Sprintf("{ targets = [%s]\n%s }", targets, strings.Join(options, "\n"))
	}
	target := fmt.Sprintf("{ provider_id = %q }", endpointOpenAI)
	groups := func(entries string) string { return "groups = {\n" + entries + "\n}" }
	one := groups("main = " + group(target))
	option := func(options ...string) string { return groups("main = " + group(target, options...)) }
	var manyTargets, manyGroups []string
	for i := range 17 {
		manyTargets = append(manyTargets, fmt.Sprintf("{ provider_id = \"018f45c0-3cab-7b2f-a8f7-8a0b55a7ee%02d\" }", i))
		manyGroups = append(manyGroups, fmt.Sprintf("g%d = %s", i, group(target)))
	}
	cases := map[string]string{
		endpointConfig(baseURL, providers, "routing = {\nstrategy = \"ai\"\n"+one+"\n}"): `value must be one of: \["smart"\]`,
		routing("groups = {}"):                          "map must contain at least 1",
		routing(groups(strings.Join(manyGroups, "\n"))): "A changed policy may have at most 16",
		routing(groups("Main = " + group(target))):      "must start with a lowercase letter",
		routing(groups("main = " + group(""))):          "list must contain at least 1",
		routing(groups("a = " + group(strings.Join(manyTargets[:9], ", ")) + "\nb = " + group(strings.Join(manyTargets[9:], ", ")))):       "A policy may name at most 16",
		routing(groups("main = " + group(target+", "+target))):                                                                             "Duplicate routing target",
		routing(groups("main = " + group(`{ provider_id = "OPENAI" }`))):                                                                   "must be a lowercase provider UUID",
		routing(groups("main = " + group(fmt.Sprintf("{ provider_id = %q, model = \"\" }", endpointOpenAI)))):                              "from 1 to 256 UTF-16 code units",
		routing(groups("main = " + group(target, "description = \""+strings.Repeat("\U0001F600", 251)+"\""))):                              "from 0 to 500 UTF-16 code units",
		routing(one + "\nrules = [{ id = \"r\", when = \"true\", group = \"missing\" }]"):                                                  `Group "missing" is not a key`,
		routing(one + "\ndefault = \"missing\""):                                                                                           `Group "missing" is not a key`,
		routing(one + "\nrules = [{ id = \"r\", when = \"true\", group = \"main\" }, { id = \"r\", when = \"false\", group = \"main\" }]"): `Rule ID "r" appears more than once`,
		routing(one + "\nrules = [{ id = \"R\", when = \"true\", group = \"main\" }]"):                                                     "must start with a lowercase letter",
		routing(one + "\nrules = [{ id = \"r\", when = \"\", group = \"main\" }]"):                                                         "length must be between 1 and 4096",
		routing(option(`balance = "weighted"`)):                                                                                            "value must be one of",
		routing(option(`session_affinity = "sticky"`)):                                                                                     "value must be one of",
		routing(option("health = { enabled = false, degraded_error_rate = 0.1 }")):                                                         "must not set any other attribute",
		routing(option("health = { enabled = true, degraded_error_rate = 0.3, unhealthy_error_rate = 0.3 }")):                              `must be lower than\s+` + "`health.unhealthy_error_rate`" + ` \(0\.3\)`,
		routing(one + "\ngroup_defaults = { circuit_breaker = { enabled = false, cooldown_seconds = 30 } }"):                               "must not set any other attribute",
		routing(option("health = { enabled = true, degraded_error_rate = 0 }")):                                                            "must be greater than 0",
		routing(option("health = { enabled = true, unhealthy_error_rate = 1.5 }")):                                                         "must be at most 1",
		routing(option("health = { enabled = true, slow_latency_ratio = 11 }")):                                                            "between 1.2",
		routing(option("circuit_breaker = { enabled = true, cooldown_seconds = 1 }")):                                                      "between 5 and 300",
		routing(option("circuit_breaker = { enabled = true, consecutive_failures = 21 }")):                                                 "between 1 and 20",
		routing(groups("main = " + group(fmt.Sprintf("{ provider_id = %q }", "018f45c0-3cab-7b2f-a8f7-8a0b55a7ee99")))):                    "Provider 018f45c0-3cab-7b2f-a8f7-8a0b55a7ee99 is not listed",
		endpointConfig(baseURL, endpointProviders(", active = false"), "routing = {\nstrategy = \"smart\"\n"+
			groups("main = "+group(fmt.Sprintf("{ provider_id = %q }", endpointAzureOpenAI)))+"\n}"): "has active = false",
	}
	steps := []resource.TestStep{}
	for config, message := range cases {
		steps = append(steps, resource.TestStep{Config: config, PlanOnly: true, ExpectError: wrappedPattern(message)})
	}
	runUnitTest(t, steps...)
}

// A provider ID that is unknown at plan time skips the provider cross-check.
// Logfire checks the target when the apply sends it.
func TestLifecycleGatewayEndpointRoutingUnknownProvider(t *testing.T) {
	t.Parallel()
	const unlisted = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ee99"
	data := fmt.Sprintf("resource \"terraform_data\" \"provider\" {\n  input = %q\n}\n", unlisted)
	routing := func(providerID string) string {
		return fmt.Sprintf("routing = {\nstrategy = \"smart\"\ngroups = { main = { targets = [{ provider_id = %s }] } }\n}", providerID)
	}
	runUnitTest(t,
		resource.TestStep{
			Config:             data + endpointConfig("http://127.0.0.1:1", endpointProviders(""), routing("terraform_data.provider.output")),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
		// A listed provider with an unknown ID can be the target, so an unlisted
		// known ID is not an error either.
		resource.TestStep{
			Config: data + endpointConfig("http://127.0.0.1:1",
				fmt.Sprintf("providers = [{ provider_id = %q }, { provider_id = terraform_data.provider.output }]", endpointOpenAI),
				routing(fmt.Sprintf("%q", endpointAzureOpenAI))),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
	)
}

// A number on a disabled option that is unknown at plan time is not an error,
// because it can resolve to null. A known number on a disabled option is.
func TestLifecycleGatewayEndpointRoutingUnknownDisabledOption(t *testing.T) {
	t.Parallel()
	data := "resource \"terraform_data\" \"rate\" {\n  input = null\n}\n"
	routing := func(health string) string {
		return fmt.Sprintf("routing = {\nstrategy = \"smart\"\ngroups = { main = { targets = [{ provider_id = %q }], health = %s } }\n}",
			endpointOpenAI, health)
	}
	runUnitTest(t,
		resource.TestStep{
			Config: data + endpointConfig("http://127.0.0.1:1", endpointProviders(""),
				routing("{ enabled = false, degraded_error_rate = terraform_data.rate.output }")),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config: data + endpointConfig("http://127.0.0.1:1", endpointProviders(""),
				routing("{ enabled = false, degraded_error_rate = 0.1 }")),
			PlanOnly:    true,
			ExpectError: wrappedText("must not set any other attribute"),
		},
	)
}

// Terraform drops an attribute that a rule object does not define, so a write
// never sends a key that the API refuses.
func TestLifecycleGatewayEndpointRoutingRuleKeys(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	config := endpointConfig(server.URL, endpointProviders(""), fmt.Sprintf(`routing = {
  strategy = "smart"
  groups   = { main = { targets = [{ provider_id = %q }] } }
  rules    = [{ id = "r", when = "true", group = "main", priority = 1 }]
}`, endpointOpenAI))
	runUnitTest(t, resource.TestStep{Config: config})
	api.Lock()
	defer api.Unlock()
	routing, _ := api.bodies["POST /api/v1/gateway/endpoints/"]["routing"].(map[string]any)
	if got := fmt.Sprint(routing["rules"]); got != "[map[group:main id:r when:true]]" {
		t.Errorf("rules = %s, want only id, when, and group", got)
	}
}

// A policy that an older editor saved can read as more than 16 groups.
// Terraform imports it with no diff, and keeps it while routing stays
// unchanged. A change of such a policy fails at plan time, because Logfire then
// applies the limit.
func TestLifecycleGatewayEndpointRoutingLegacyGroupCount(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	groups := map[string]logclient.GatewayRoutingGroup{}
	var hclGroups []string
	for i := range 17 {
		id := fmt.Sprintf("rule_%d", i)
		groups[id] = logclient.GatewayRoutingGroup{Targets: []logclient.GatewayRoutingTarget{
			{ProviderId: endpointOpenAI, Model: nullable.NewNullableWithValue(fmt.Sprintf("m%d", i))},
		}}
		hclGroups = append(hclGroups, fmt.Sprintf("%s = { targets = [{ provider_id = %q, model = \"m%d\" }] }", id, endpointOpenAI, i))
	}
	api.endpoint = &logclient.GatewayEndpointRead{
		Id: endpointTestID, Slug: "default", CreatedAt: "2026-10-29T00:00:00Z",
		Providers: []logclient.GatewayEndpointProviderRead{
			{ProviderId: endpointOpenAI, Weight: 1, Active: true},
			{ProviderId: endpointAzureOpenAI, Weight: 1, Active: true},
		},
		Routing: nullable.NewNullableWithValue(logclient.GatewayEndpointRouting{Strategy: "smart", Groups: groups, Default: nullable.NewNullableWithValue("rule_0")}),
	}
	config := func(description, defaultGroup string) string {
		return endpointConfig(server.URL, description, endpointProviders(""), fmt.Sprintf(
			"routing = {\nstrategy = \"smart\"\ndefault = %q\ngroups = {\n%s\n}\n}", defaultGroup, strings.Join(hclGroups, "\n")))
	}
	importBlock := "\nimport {\n  to = " + endpointResource + "\n  id = \"default\"\n}\n"
	runUnitTest(t,
		resource.TestStep{
			Config:           config("", "rule_0") + importBlock,
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionNoop),
		},
		resource.TestStep{
			Config:           config(`description = "Legacy"`, "rule_0"),
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(endpointResource, "routing.groups.%", "17"),
		},
		resource.TestStep{
			Config:      config(`description = "Legacy"`, "rule_1"),
			ExpectError: wrappedText("The policy has 17 groups. A changed policy may have at most 16."),
		},
		// A value that is unknown at plan time can resolve to the stored
		// value, so the plan does not apply the group limit.
		resource.TestStep{
			Config: "resource \"terraform_data\" \"expose\" {\n  input = false\n}\n" + strings.Replace(
				config(`description = "Legacy"`, "rule_0"), "strategy = \"smart\"",
				"strategy = \"smart\"\nexpose_decision = terraform_data.expose.output", 1),
			Check: resource.TestCheckResourceAttr(endpointResource, "routing.groups.%", "17"),
		},
	)
	api.Lock()
	defer api.Unlock()
	// An update with an unchanged routing patches the description and sends
	// no replace, so it keeps the stored policy.
	if n := api.requests["PUT "+endpointItemURL]; n != 0 {
		t.Errorf("PUT requests = %d, want 0", n)
	}
	if n := api.requests["PATCH "+endpointItemURL]; n != 1 {
		t.Errorf("PATCH requests = %d, want 1", n)
	}
}

// An update that leaves the routing unchanged uses the requests that keep the
// stored policy. So an apply does not restore a policy that someone edited in
// the Logfire UI after the plan.
func TestLifecycleGatewayEndpointRoutingUnchangedKeepsStoredPolicy(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	routing := smartRouting("")
	runUnitTest(t,
		resource.TestStep{Config: endpointConfig(server.URL, endpointProviders(""), routing)},
		resource.TestStep{
			Config:           endpointConfig(server.URL, `description = "Routed"`, endpointProviders(""), routing),
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(endpointResource, "description", "Routed"),
		},
		resource.TestStep{
			Config:           endpointConfig(server.URL, `description = "Routed"`, endpointProviders(", weight = 2"), routing),
			ConfigPlanChecks: expectAction(endpointResource, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(endpointResource, "routing.strategy", "smart"),
		},
	)
	api.Lock()
	defer api.Unlock()
	want := map[string]int{
		"PUT " + endpointItemURL:                0,
		"PATCH " + endpointItemURL:              1,
		"PUT " + endpointItemURL + "providers/": 1,
	}
	for route, count := range want {
		if api.requests[route] != count {
			t.Errorf("%s requests = %d, want %d", route, api.requests[route], count)
		}
	}
}

// A 409 for a concurrent routing change tells the user to apply again, and
// the next apply succeeds.
func TestLifecycleGatewayEndpointRoutingChangedDuringApply(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	runUnitTest(t,
		resource.TestStep{Config: endpointConfig(server.URL, endpointProviders(""), smartRouting(""))},
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.routingChanged = true
			},
			Config:      endpointConfig(server.URL, endpointProviders(""), smartRouting("expose_decision = true")),
			ExpectError: wrappedText("Run terraform apply again."),
		},
		resource.TestStep{
			Config: endpointConfig(server.URL, endpointProviders(""), smartRouting("expose_decision = true")),
			Check:  resource.TestCheckResourceAttr(endpointResource, "routing.expose_decision", "true"),
		},
	)
}

// An endpoint whose routing uses a strategy that the provider does not manage,
// such as AI routing, fails its refresh. So an omitted `routing` does not plan
// the removal of that policy, and the provider sends no write.
func TestLifecycleGatewayEndpointRoutingUnsupportedStrategy(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	unsupported := wrappedText(`The endpoint "default" uses the routing strategy "ai".`)
	runUnitTest(t,
		resource.TestStep{Config: endpointConfig(server.URL, endpointProviders(""))},
		resource.TestStep{
			PreConfig: func() {
				api.Lock()
				defer api.Unlock()
				api.endpoint.Routing = nullable.NewNullableWithValue(logclient.GatewayEndpointRouting{
					Strategy: "ai",
					Groups: map[string]logclient.GatewayRoutingGroup{
						"fast": {Targets: []logclient.GatewayRoutingTarget{{ProviderId: endpointOpenAI}}},
					},
				})
			},
			Config:      endpointConfig(server.URL, endpointProviders("")),
			ExpectError: unsupported,
		},
	)
	api.Lock()
	defer api.Unlock()
	if n := api.requests["PUT "+endpointItemURL]; n != 0 {
		t.Errorf("PUT requests = %d, want 0", n)
	}
}

// An import of an endpoint with AI routing fails and sends no write.
func TestLifecycleGatewayEndpointRoutingUnsupportedStrategyImport(t *testing.T) {
	t.Parallel()
	server, api := newEndpointAPI(t)
	api.endpoint = &logclient.GatewayEndpointRead{
		Id: endpointTestID, Slug: "default", CreatedAt: "2026-10-29T00:00:00Z",
		Providers: []logclient.GatewayEndpointProviderRead{
			{ProviderId: endpointOpenAI, Weight: 1, Active: true},
			{ProviderId: endpointAzureOpenAI, Weight: 1, Active: true},
		},
		Routing: nullable.NewNullableWithValue(logclient.GatewayEndpointRouting{
			Strategy: "ai",
			Groups: map[string]logclient.GatewayRoutingGroup{
				"fast": {Targets: []logclient.GatewayRoutingTarget{{ProviderId: endpointOpenAI}}},
			},
		}),
	}
	runUnitTest(t, resource.TestStep{
		Config: endpointConfig(server.URL, endpointProviders("")) +
			"\nimport {\n  to = " + endpointResource + "\n  id = \"default\"\n}\n",
		ExpectError: wrappedText(`The endpoint "default" uses the routing strategy "ai".`),
	})
	api.Lock()
	defer api.Unlock()
	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		if n := api.requests[method+" "+endpointItemURL]; n != 0 {
			t.Errorf("%s requests = %d, want 0", method, n)
		}
	}
}
