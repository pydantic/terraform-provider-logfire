// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/openapitest"
)

const (
	testAPIKey         = "test-token"
	testProject1ID     = "018f45c0-3cab-7b2f-a8f7-8a0b55a71001"
	testProjectTakenID = "018f45c0-3cab-7b2f-a8f7-8a0b55a710fe"
	testProjectOtherID = "018f45c0-3cab-7b2f-a8f7-8a0b55a710ff"
)

// testOrgUUID returns a deterministic valid UUID for a synthetic organization name in tests.
func testOrgUUID(name string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return fmt.Sprintf("018f45c0-3cab-7b2f-a8f7-%012x", h.Sum64()&0xffffffffffff)
}

type testProject struct {
	ID, Name, Description, Visibility, OrganizationID string
}

type testOrgAPIKey struct {
	ID, OrganizationID, Name string
	Description              *string
	Scopes                   []string
	ProjectID                *string
	Claims                   logclient.ScopeClaims
}

// organizationInstance is a self-hosted instance with several organizations. The
// API key belongs to the "admin" organization and can be exchanged for any other.
type organizationInstance struct {
	*httptest.Server
	sync.Mutex
	organizations map[string]string // ID to name
	projects      map[string]*testProject
	apiKeys       map[string]*testOrgAPIKey
	exchanges     int
	creates       int
	deletes       int
	nextProject   int
	nextAPIKey    int
	exchangeScope string
	// exchangeNeedsAdmin makes the token endpoint refuse the key as a non-admin key.
	exchangeNeedsAdmin bool
	// projectListRefused makes the project list answer 403.
	projectListRefused bool
	// proxyForbids makes a project read answer a 403 that the instance did not send.
	proxyForbids bool
	// projectDenied makes every project request answer the instance's 403, as
	// for a key without access to the project.
	projectDenied bool
}

func newOrganizationInstance(t *testing.T, names ...string) *organizationInstance {
	t.Helper()
	api := &organizationInstance{
		organizations: map[string]string{testOrgUUID("admin"): "admin"},
		projects:      map[string]*testProject{},
		apiKeys:       map[string]*testOrgAPIKey{},
	}
	for _, name := range names {
		api.organizations[testOrgUUID(name)] = name
	}
	api.Server = openapitest.NewServer(t, http.HandlerFunc(api.serve))
	return api
}

func (api *organizationInstance) rename(oldName, newName string) {
	api.Lock()
	defer api.Unlock()
	api.organizations[testOrgUUID(oldName)] = newName
}

func (api *organizationInstance) addOrganization(id, name string) {
	api.Lock()
	defer api.Unlock()
	api.organizations[id] = name
}

func (api *organizationInstance) deleteOrganization(name string) {
	api.Lock()
	defer api.Unlock()
	id := testOrgUUID(name)
	delete(api.organizations, id)
	for projectID, project := range api.projects {
		if project.OrganizationID == id {
			delete(api.projects, projectID)
		}
	}
}

func (api *organizationInstance) projectsIn(name string) []string {
	api.Lock()
	defer api.Unlock()
	var names []string
	for _, project := range api.projects {
		if api.organizations[project.OrganizationID] == name {
			names = append(names, project.Name)
		}
	}
	return names
}

func (api *organizationInstance) serve(w http.ResponseWriter, r *http.Request) {
	api.Lock()
	defer api.Unlock()
	reply := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if body != nil {
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	projectReadJSON := func(p *testProject) map[string]any {
		return map[string]any{
			"id": p.ID, "project_name": p.Name, "description": nilIfEmpty(p.Description),
			"visibility": p.Visibility, "organization_name": api.organizations[p.OrganizationID],
			"created_at": "2026-01-01T00:00:00Z",
		}
	}
	projectListReadJSON := func(p *testProject) map[string]any {
		m := projectReadJSON(p)
		m["updated_at"] = "2026-01-01T00:00:00Z"
		return m
	}
	authorization := r.Header.Get("Authorization")
	callerOrganization := ""
	switch {
	case authorization == "Bearer "+testAPIKey:
		callerOrganization = testOrgUUID("admin")
	case strings.HasPrefix(authorization, "Bearer tok:"):
		callerOrganization = strings.TrimPrefix(authorization, "Bearer tok:")
	}

	if r.URL.Path == "/api/oauth/token" {
		_ = r.ParseForm()
		api.exchanges++
		api.exchangeScope = r.PostForm.Get("scope")
		if api.exchangeNeedsAdmin {
			reply(http.StatusBadRequest, map[string]string{"error": "invalid_scope", "error_description": "subject_token must include instance:admin"})
			return
		}
		name := strings.TrimPrefix(r.PostForm.Get("audience"), "http://"+r.Host+"/")
		for id, organizationName := range api.organizations {
			if organizationName == name {
				reply(http.StatusOK, map[string]any{
					"access_token":      "tok:" + id,
					"token_type":        "Bearer",
					"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
					"expires_in":        900,
					"scope":             api.exchangeScope,
				})
				return
			}
		}
		reply(http.StatusBadRequest, map[string]string{"error": "invalid_target", "error_description": "unknown organization: '" + name + "'"})
		return
	}
	if r.URL.Path == "/api/v1/instance/organizations/" {
		if authorization != "Bearer "+testAPIKey {
			reply(http.StatusForbidden, map[string]string{"detail": "instance:admin is required"})
			return
		}
		if r.Method == http.MethodPost {
			var in struct {
				Name string `json:"organization_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			id := testOrgUUID(in.Name)
			api.organizations[id] = in.Name
			reply(http.StatusCreated, testOrganizationRead(id, in.Name, false))
			return
		}
		list := []map[string]any{}
		for id, name := range api.organizations {
			list = append(list, testOrganizationRead(id, name, false))
		}
		reply(http.StatusOK, list)
		return
	}
	if callerOrganization == "" || api.organizations[callerOrganization] == "" {
		reply(http.StatusUnauthorized, map[string]string{"detail": "invalid token"})
		return
	}

	if r.URL.Path == "/api/v1/organization/" {
		switch r.Method {
		case http.MethodGet:
			reply(http.StatusOK, testOrganizationRead(callerOrganization, api.organizations[callerOrganization], false))
		case http.MethodPut:
			var in struct {
				Name *string `json:"organization_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Name != nil {
				api.organizations[callerOrganization] = *in.Name
			}
			reply(http.StatusOK, testOrganizationRead(callerOrganization, api.organizations[callerOrganization], false))
		case http.MethodDelete:
			delete(api.organizations, callerOrganization)
			reply(http.StatusNoContent, nil)
		}
		return
	}

	if r.URL.Path == "/api/v1/api-keys/" || strings.HasPrefix(r.URL.Path, "/api/v1/api-keys/") {
		apiKeyJSON := func(k *testOrgAPIKey) map[string]any {
			return map[string]any{
				"id": k.ID, "organization_id": k.OrganizationID, "name": k.Name,
				"description": k.Description, "scopes": k.Scopes, "project_id": k.ProjectID,
				"project_name": nil, "all_projects": k.ProjectID == nil,
				"created_by": nil, "created_by_name": nil, "created_at": "2026-11-30T00:00:00Z",
				"last_used_at": nil, "expires_at": nil,
				"user_id": nil, "active": true, "updated_at": nil, "updated_by": nil,
				"claims": k.Claims,
			}
		}
		keyID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/api-keys/"), "/")
		switch {
		case r.URL.Path == "/api/v1/api-keys/" && r.Method == http.MethodGet:
			list := []map[string]any{}
			for _, k := range api.apiKeys {
				if k.OrganizationID == callerOrganization {
					list = append(list, apiKeyJSON(k))
				}
			}
			reply(http.StatusOK, list)
		case r.URL.Path == "/api/v1/api-keys/" && r.Method == http.MethodPost:
			var in logclient.APIKeyCreate
			_ = json.NewDecoder(r.Body).Decode(&in)
			api.nextAPIKey++
			var desc, projID *string
			if v, err := in.Description.Get(); err == nil {
				desc = &v
			}
			if v, err := in.ProjectId.Get(); err == nil {
				projID = &v
			}
			scopes := make([]string, len(in.Scopes))
			for i, s := range in.Scopes {
				scopes[i] = string(s)
			}
			key := &testOrgAPIKey{
				ID:             fmt.Sprintf("11111111-1111-1111-1111-%012d", api.nextAPIKey),
				OrganizationID: callerOrganization, Name: in.Name,
				Description: desc, Scopes: scopes, ProjectID: projID,
			}
			if in.Claims != nil {
				key.Claims = *in.Claims
			}
			api.apiKeys[key.ID] = key
			reply(http.StatusCreated, map[string]any{"api_key": apiKeyJSON(key), "token": "pylf_v2_secret_" + key.ID})
		case keyID != "" && r.Method == http.MethodGet:
			key := api.apiKeys[keyID]
			if key == nil || key.OrganizationID != callerOrganization {
				reply(http.StatusNotFound, map[string]string{"detail": "API key not found"})
				return
			}
			reply(http.StatusOK, apiKeyJSON(key))
		case keyID != "" && r.Method == http.MethodPatch:
			key := api.apiKeys[keyID]
			if key == nil || key.OrganizationID != callerOrganization {
				reply(http.StatusNotFound, map[string]string{"detail": "API key not found"})
				return
			}
			var in struct {
				Name        *string                `json:"name"`
				Description *string                `json:"description"`
				Claims      *logclient.ScopeClaims `json:"claims"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Name != nil {
				key.Name = *in.Name
			}
			if in.Description != nil {
				key.Description = in.Description
			}
			if in.Claims != nil && in.Claims.ProjectGatewayProxy != nil {
				if key.Claims.ProjectGatewayProxy == nil {
					key.Claims.ProjectGatewayProxy = &logclient.GatewayProxyClaims{}
				}
				if in.Claims.ProjectGatewayProxy.SpendingLimitDaily.IsSpecified() {
					key.Claims.ProjectGatewayProxy.SpendingLimitDaily = in.Claims.ProjectGatewayProxy.SpendingLimitDaily
				}
				if in.Claims.ProjectGatewayProxy.CacheEnabled.IsSpecified() {
					key.Claims.ProjectGatewayProxy.CacheEnabled = in.Claims.ProjectGatewayProxy.CacheEnabled
				}
			}
			reply(http.StatusOK, apiKeyJSON(key))
		case keyID != "" && r.Method == http.MethodDelete:
			key := api.apiKeys[keyID]
			if key == nil || key.OrganizationID != callerOrganization {
				reply(http.StatusNotFound, map[string]string{"detail": "API key not found"})
				return
			}
			delete(api.apiKeys, keyID)
			reply(http.StatusNoContent, nil)
		default:
			reply(http.StatusNotFound, map[string]string{"detail": "Not Found"})
		}
		return
	}

	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/projects/"), "/")
	switch {
	case r.URL.Path == "/api/v1/projects/" && r.Method == http.MethodGet && api.projectListRefused:
		reply(http.StatusForbidden, map[string]string{"detail": "This token is missing the required scope: project:read."})
	case r.URL.Path == "/api/v1/projects/" && r.Method == http.MethodGet:
		list := []map[string]any{}
		for _, project := range api.projects {
			if project.OrganizationID == callerOrganization {
				list = append(list, projectListReadJSON(project))
			}
		}
		reply(http.StatusOK, list)
	case r.URL.Path == "/api/v1/projects/" && r.Method == http.MethodPost:
		var in struct {
			ProjectName string  `json:"project_name"`
			Description *string `json:"description"`
			Visibility  *string `json:"visibility"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		api.nextProject++
		project := &testProject{ID: fmt.Sprintf("018f45c0-3cab-7b2f-a8f7-8a0b55a71%03d", api.nextProject), Name: in.ProjectName, Visibility: "public", OrganizationID: callerOrganization}
		if in.Description != nil {
			project.Description = *in.Description
		}
		if in.Visibility != nil {
			project.Visibility = *in.Visibility
		}
		api.projects[project.ID] = project
		api.creates++
		reply(http.StatusCreated, projectReadJSON(project))
	case strings.HasPrefix(r.URL.Path, "/api/v1/projects/") && api.proxyForbids:
		reply(http.StatusForbidden, map[string]string{"detail": "Blocked by proxy"})
	case strings.HasPrefix(r.URL.Path, "/api/v1/projects/"):
		project := api.projects[id]
		if project == nil || project.OrganizationID != callerOrganization || api.projectDenied {
			// Like the server, answer 403 for a missing project or one in another organization.
			reply(http.StatusForbidden, map[string]string{"detail": "You do not have permission to access this project"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			reply(http.StatusOK, projectListReadJSON(project))
		case http.MethodPut:
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if v, ok := in["project_name"].(string); ok {
				project.Name = v
			}
			if v, ok := in["description"].(string); ok {
				project.Description = v
			}
			if v, ok := in["visibility"].(string); ok {
				project.Visibility = v
			}
			reply(http.StatusOK, projectReadJSON(project))
		case http.MethodDelete:
			delete(api.projects, id)
			api.deletes++
			reply(http.StatusNoContent, nil)
		}
	default:
		reply(http.StatusNotFound, map[string]string{"detail": "Not Found"})
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func providerBlock(api *organizationInstance, organization string) string {
	var extra string
	if organization != "" {
		extra += fmt.Sprintf("organization = %q\n", organization)
	}
	return fmt.Sprintf("provider \"logfire\" {\nbase_url = %q\napi_key = %q\n%s}\n", api.URL, testAPIKey, extra)
}

func projectBlock(label, body string) string {
	return fmt.Sprintf("resource \"logfire_project\" %q {\n%s\n}\n", label, body)
}

const svcAddress = "logfire_project.svc"

// svcProject is a project named svc in the provider block's organization, or in
// the key's own organization when organization is empty.
func svcProject(api *organizationInstance, organization string) string {
	return providerBlock(api, organization) + projectBlock("svc", "name = \"svc\"")
}

// svcInOrganization is a project named svc whose organization argument is
// organization, under a provider block without one.
func svcInOrganization(api *organizationInstance, organization string) string {
	body := fmt.Sprintf("organization = %q\nname = \"svc\"", organization)
	return providerBlock(api, "") + projectBlock("svc", body)
}

func expectPlan(address string, action plancheck.ResourceActionType) tfresource.ConfigPlanChecks {
	return tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, action)}}
}

var expectNoChange = tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

// projectIDKept returns a check that records the project's ID and a later check
// that fails when the ID changed, so the project was updated and not replaced.
func projectIDKept() (remember, same tfresource.TestCheckFunc) {
	var projectID string
	remember = func(s *terraform.State) error {
		projectID = s.RootModule().Resources[svcAddress].Primary.ID
		return nil
	}
	same = func(s *terraform.State) error {
		if got := s.RootModule().Resources[svcAddress].Primary.ID; got != projectID {
			return fmt.Errorf("project ID = %s, want %s", got, projectID)
		}
		return nil
	}
	return remember, same
}

func projectModel(organization, organizationID types.String) ProjectModel {
	return ProjectModel{
		ID: types.StringValue(testProject1ID), Organization: organization, OrganizationID: organizationID,
		Name: types.StringValue("svc"), Description: types.StringNull(), Visibility: types.StringValue("public"),
	}
}

// modifyProjectPlan runs the project's ModifyPlan against the instance for a plan
// without refresh, which is the only way to reach an organization rename through
// Terraform.
func modifyProjectPlan(t *testing.T, api *organizationInstance, state, plan ProjectModel) resource.ModifyPlanResponse {
	t.Helper()
	client, err := logclient.NewAPIClient(api.URL, testAPIKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &ProjectResource{configured{client}}
	var schemaResponse resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &schemaResponse)
	schema := schemaResponse.Schema
	empty := tftypes.NewValue(schema.Type().TerraformType(t.Context()), nil)
	priorState := tfsdk.State{Schema: schema, Raw: empty}
	plannedState := tfsdk.Plan{Schema: schema, Raw: empty}
	diags := priorState.Set(t.Context(), &state)
	diags.Append(plannedState.Set(t.Context(), &plan)...)
	if diags.HasError() {
		t.Fatal(diags)
	}
	response := resource.ModifyPlanResponse{Plan: plannedState}
	r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: priorState, Plan: plannedState}, &response)
	return response
}

func TestLifecycleProjectsInTheProviderAndAnotherOrganization(t *testing.T) {
	api := newOrganizationInstance(t, "team-a", "team-b")
	config := providerBlock(api, "team-a") +
		projectBlock("a", "name = \"svc\"") +
		projectBlock("b", "organization = \"team-b\"\nname = \"svc\"")
	runLifecycleSteps(t, []tfresource.TestStep{
		{
			Config: config,
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr("logfire_project.a", "organization", "team-a"),
				tfresource.TestCheckResourceAttr("logfire_project.a", "organization_id", testOrgUUID("team-a")),
				tfresource.TestCheckResourceAttr("logfire_project.b", "organization", "team-b"),
				tfresource.TestCheckResourceAttr("logfire_project.b", "organization_id", testOrgUUID("team-b")),
			),
		},
		{Config: config, ConfigPlanChecks: expectNoChange},
		{Config: config, ResourceName: "logfire_project.a", ImportState: true, ImportStateId: "team-a/svc", ImportStateVerify: true},
		{Config: config, ResourceName: "logfire_project.b", ImportState: true, ImportStateId: "team-b/svc", ImportStateVerify: true},
	})
	for _, name := range []string{"team-a", "team-b", "admin"} {
		if left := api.projectsIn(name); len(left) != 0 {
			t.Errorf("organization %s still holds %v after destroy", name, left)
		}
	}
	if api.creates != 2 || api.deletes != 2 {
		t.Errorf("creates = %d, deletes = %d, want 2 and 2", api.creates, api.deletes)
	}
}

// A provider block without organization uses LOGFIRE_ORGANIZATION, and one with
// organization ignores it.
func TestLifecycleProjectOrganizationFromTheEnvironment(t *testing.T) {
	for name, tc := range map[string]struct{ provider, want string }{
		"provider block omits organization": {"", "team-a"},
		"provider block wins":               {"team-b", "team-b"},
	} {
		t.Run(name, func(t *testing.T) {
			api := newOrganizationInstance(t, "team-a", "team-b")
			t.Setenv("LOGFIRE_ORGANIZATION", "team-a")
			runLifecycleSteps(t, []tfresource.TestStep{{
				Config: svcProject(api, tc.provider),
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr(svcAddress, "organization", tc.want),
					tfresource.TestCheckResourceAttr(svcAddress, "organization_id", testOrgUUID(tc.want)),
				),
			}})
			if left := api.projectsIn(tc.want); len(left) != 0 {
				t.Errorf("organization %s still holds %v after destroy", tc.want, left)
			}
		})
	}
}

func TestLifecycleProjectOrganizationArgument(t *testing.T) {
	api := newOrganizationInstance(t, "team-a", "team-b")
	config := func(organization, description string) string {
		body := fmt.Sprintf("organization = %q\nname = \"svc\"\ndescription = %q", organization, description)
		return providerBlock(api, "") + projectBlock("svc", body)
	}
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config("team-a", "one"), Check: tfresource.TestCheckResourceAttr(svcAddress, "organization_id", testOrgUUID("team-a"))},
		{Config: config("team-a", "one"), ConfigPlanChecks: expectNoChange},
		{
			Config:           config("team-a", "two"),
			ConfigPlanChecks: expectPlan(svcAddress, plancheck.ResourceActionUpdate),
			Check:            tfresource.TestCheckResourceAttr(svcAddress, "description", "two"),
		},
		{Config: config("team-a", "two"), ResourceName: svcAddress, ImportState: true, ImportStateId: "team-a/svc", ImportStateVerify: true},
		{
			Config:           config("team-b", "two"),
			ConfigPlanChecks: expectPlan(svcAddress, plancheck.ResourceActionDestroyBeforeCreate),
			Check:            tfresource.TestCheckResourceAttr(svcAddress, "organization_id", testOrgUUID("team-b")),
		},
	})
	if left := api.projectsIn("team-a"); len(left) != 0 {
		t.Errorf("team-a still holds %v", left)
	}
}

func TestLifecycleProjectMoveIntoMissingOrganizationFailsAtApplyAndDeletesNothing(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: svcInOrganization(api, "team-a")},
		{
			Config:      svcInOrganization(api, "team-gone"),
			ExpectError: regexp.MustCompile(`(?s)Update project failed.*team-gone`),
		},
		{
			Config: svcInOrganization(api, "team-a"), ConfigPlanChecks: expectNoChange,
			Check: func(*terraform.State) error {
				if api.deletes != 0 || len(api.projectsIn("team-a")) != 1 {
					return fmt.Errorf("the project was deleted: deletes = %d", api.deletes)
				}
				return nil
			},
		},
	})
}

// The plan checks the exchange for the new organization, so a move that cannot
// create the project there fails before the replacement deletes it.
func TestLifecycleProjectMoveFailsAtPlanWhenTheExchangeFails(t *testing.T) {
	api := newOrganizationInstance(t, "team-b")
	config := svcProject(api, "")
	setRefused := func(on bool) func() { return func() { api.Lock(); api.exchangeNeedsAdmin = on; api.Unlock() } }
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config},
		{
			PreConfig:   setRefused(true),
			Config:      svcInOrganization(api, "team-b"),
			ExpectError: regexp.MustCompile(`(?s)Cannot move the project.*instance-admin`),
		},
		{PreConfig: setRefused(false), Config: config, ConfigPlanChecks: expectNoChange},
	})
	if api.creates != 1 || api.deletes != 1 {
		t.Errorf("creates = %d, deletes = %d, want the project kept until the final destroy", api.creates, api.deletes)
	}
}

// A move into an organization that already has a project of that name fails at
// plan, before the replacement deletes the project.
func TestLifecycleProjectMoveFailsAtPlanOnANameTaken(t *testing.T) {
	api := newOrganizationInstance(t, "team-b")
	config := svcProject(api, "")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config},
		{
			PreConfig: func() {
				api.Lock()
				api.projects[testProjectTakenID] = &testProject{ID: testProjectTakenID, Name: "svc", Visibility: "public", OrganizationID: testOrgUUID("team-b")}
				api.Unlock()
			},
			Config:      svcInOrganization(api, "team-b"),
			ExpectError: regexp.MustCompile(`(?s)Cannot move the project.*already has a project named "svc"`),
		},
		{Config: config, ConfigPlanChecks: expectNoChange},
	})
	if api.creates != 1 || api.deletes != 1 {
		t.Errorf("creates = %d, deletes = %d, want the project kept until the final destroy", api.creates, api.deletes)
	}
}

// A project with a null organization_id is in the key's organization. After that
// organization is renamed, a plan without refresh still holds the old name, so the
// new name looks like a move. The plan finds the project in that organization and
// updates in place, instead of reporting its own name as taken.
func TestProjectPlanForTheKeysRenamedOrganizationIsNoMove(t *testing.T) {
	api := newOrganizationInstance(t)
	api.projects[testProject1ID] = &testProject{ID: testProject1ID, Name: "svc", Visibility: "public", OrganizationID: testOrgUUID("admin")}
	api.rename("admin", "admin-2")
	state := projectModel(types.StringValue("admin"), types.StringNull())
	plan := projectModel(types.StringValue("admin-2"), types.StringNull())
	resp := modifyProjectPlan(t, api, state, plan)
	if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 0 {
		t.Errorf("diagnostics = %v, requires replace = %v, want an update in place", resp.Diagnostics, resp.RequiresReplace)
	}
}

func TestLifecycleProjectFollowsAnOrganizationRename(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	remember, sameID := projectIDKept()
	providerOrganization := svcProject(api, "team-a")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: providerOrganization, Check: remember},
		{
			PreConfig:        func() { api.rename("team-a", "team-z") },
			Config:           providerOrganization,
			ConfigPlanChecks: expectNoChange,
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr(svcAddress, "organization", "team-z"),
				tfresource.TestCheckResourceAttr(svcAddress, "organization_id", testOrgUUID("team-a")),
				sameID,
			),
		},
		// The old name no longer exists, so a configuration that still has it plans an in-place update that fails.
		{Config: svcInOrganization(api, "team-a"), ExpectError: regexp.MustCompile(`(?s)Update project failed.*organization\s+"team-a"\s+does\s+not\s+exist\s+on\s+this\s+instance;\s+if\s+it\s+was\s+renamed,\s+set\s+the\s+new\s+name`)},
		{Config: svcInOrganization(api, "team-z"), ConfigPlanChecks: expectNoChange},
	})
	if api.creates != 1 {
		t.Errorf("creates = %d, want the rename to keep the project", api.creates)
	}
}

func TestLifecycleProjectFollowsARenameWhenAnotherOrganizationTakesTheOldName(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	config := svcProject(api, "team-a")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config},
		{
			PreConfig: func() {
				api.rename("team-a", "team-z")
				api.addOrganization(testOrgUUID("team-a-new"), "team-a")
			},
			Config:           config,
			ConfigPlanChecks: expectNoChange,
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr(svcAddress, "organization", "team-z"),
				tfresource.TestCheckResourceAttr(svcAddress, "organization_id", testOrgUUID("team-a")),
			),
		},
	})
	if api.creates != 1 {
		t.Errorf("creates = %d, want the project kept in the renamed organization", api.creates)
	}
}

func TestLifecycleProjectLeavesStateWhenItsOrganizationIsDeleted(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	config := svcProject(api, "team-a")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config},
		// The refresh drops the project, so the plan creates it again, and that create fails
		// because the organization is gone. A project that stayed in state would fail the read instead.
		{
			PreConfig:   func() { api.deleteOrganization("team-a") },
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Create project failed.*does not exist`),
		},
	})
}

// The server answers 403, not 404, for a missing project. With the key's own
// organization ("") the key's project list tells that the project is gone.
func TestLifecycleProjectDeletedOutsideTerraformIsCreatedAgain(t *testing.T) {
	for _, organization := range []string{"team-a", ""} {
		t.Run("organization "+organization, func(t *testing.T) {
			api := newOrganizationInstance(t, "team-a")
			config := svcProject(api, organization)
			runLifecycleSteps(t, []tfresource.TestStep{
				{Config: config},
				{
					PreConfig: func() { api.Lock(); clear(api.projects); api.Unlock() },
					Config:    config,
				},
			})
			if api.creates != 2 {
				t.Errorf("creates = %d, want the deleted project created again", api.creates)
			}
		})
	}
}

// Without a project list, the 403 may be a missing scope, so the project stays
// in state.
func TestLifecycleProjectOfTheKeyKeepsStateWhenTheListFails(t *testing.T) {
	api := newOrganizationInstance(t)
	config := svcProject(api, "")
	setListRefused := func(on bool) func() {
		return func() { api.Lock(); api.projectListRefused = on; api.Unlock() }
	}
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config},
		{
			PreConfig:   func() { api.Lock(); clear(api.projects); api.projectListRefused = true; api.Unlock() },
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Read project failed.*permission to access this`),
		},
		{PreConfig: setListRefused(false), Config: config},
	})
	if api.creates != 2 {
		t.Errorf("creates = %d, want the project created again only after the list succeeds", api.creates)
	}
}

// The same 403 answers a project of another organization, so after a switch to
// a key of another organization the project stays in state.
func TestLifecycleProjectKeepsStateWithAKeyOfAnotherOrganization(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	api.projects[testProjectOtherID] = &testProject{ID: testProjectOtherID, Name: "other", Visibility: "public", OrganizationID: testOrgUUID("admin")}
	teamKey := fmt.Sprintf("provider \"logfire\" {\nbase_url = %q\napi_key = \"tok:%s\"\n}\n", api.URL, testOrgUUID("team-a")) +
		projectBlock("svc", "name = \"svc\"")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: teamKey},
		{
			Config:      svcProject(api, ""),
			ExpectError: regexp.MustCompile(`(?s)Read project failed.*permission to access this`),
		},
		{Config: teamKey, ConfigPlanChecks: expectNoChange},
	})
	if api.creates != 1 {
		t.Errorf("creates = %d, want the project kept in state", api.creates)
	}
}

// A destroy without refresh reaches Delete for a project that is already gone.
// Only the key's own project list can tell that it is gone.
func TestProjectDeleteOfAProjectAlreadyGone(t *testing.T) {
	tests := map[string]struct {
		providerOrganization string
		stateOrganization    string
		listRefused          bool
		projectListed        bool
		wantErr              bool
	}{
		"key":                         {},
		"key whose list fails":        {listRefused: true, wantErr: true},
		"key whose list has it":       {projectListed: true, wantErr: true},
		"key of another organization": {stateOrganization: "team-a", wantErr: true},
		"provider organization":       {providerOrganization: "team-a", wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			api := newOrganizationInstance(t, "team-a")
			api.projects[testProjectOtherID] = &testProject{ID: testProjectOtherID, Name: "other", Visibility: "public", OrganizationID: testOrgUUID("admin")}
			if tt.projectListed {
				api.projects[testProject1ID] = &testProject{ID: testProject1ID, Name: "svc", Visibility: "public", OrganizationID: testOrgUUID("admin")}
				api.projectDenied = true
			}
			api.projectListRefused = tt.listRefused
			client, err := logclient.NewAPIClient(api.URL, testAPIKey, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.providerOrganization != "" {
				client = client.ForOrganization(tt.providerOrganization)
			}
			r := &ProjectResource{configured{client}}
			var schemaResponse resource.SchemaResponse
			r.Schema(t.Context(), resource.SchemaRequest{}, &schemaResponse)
			state := tfsdk.State{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(t.Context()), nil)}
			organization := cmp.Or(tt.stateOrganization, "admin")
			if diags := state.Set(t.Context(), projectModel(types.StringValue(organization), types.StringNull())); diags.HasError() {
				t.Fatal(diags)
			}
			response := resource.DeleteResponse{State: state}
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &response)
			if response.Diagnostics.HasError() != tt.wantErr {
				t.Errorf("diagnostics = %v, want error %v", response.Diagnostics, tt.wantErr)
			}
		})
	}
}

func TestLifecycleProjectKeepsStateOnAnotherForbiddenAnswer(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	config := svcProject(api, "team-a")
	setProxy := func(on bool) func() { return func() { api.Lock(); api.proxyForbids = on; api.Unlock() } }
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config},
		{PreConfig: setProxy(true), Config: config, ExpectError: regexp.MustCompile(`Blocked by proxy`)},
		{PreConfig: setProxy(false), Config: config, ConfigPlanChecks: expectNoChange},
	})
	if api.creates != 1 {
		t.Errorf("creates = %d, want the project kept in state", api.creates)
	}
}

// API key resources work through an organization's exchanged service token
// (Logfire v2026-11-27.01+), including project-bound OTLP and gateway scopes.
func TestLifecycleAPIKeysThroughOrganization(t *testing.T) {
	api := newOrganizationInstance(t, "team-a")
	const projectID = "00000000-0000-0000-0000-000000000001"
	config := func(apiKeyName, gwName string, daily int) string {
		return providerBlock(api, "team-a") + fmt.Sprintf(`
resource "logfire_api_key" "otlp" {
  name       = %q
  scopes     = ["project:write_otlp"]
  project_id = %q
}

resource "logfire_gateway_api_key" "gw" {
  name                 = %q
  project_id           = %q
  spending_limit_daily = %d
}
`, apiKeyName, projectID, gwName, projectID, daily)
	}
	checkOrgKeys := func(*terraform.State) error {
		api.Lock()
		defer api.Unlock()
		if len(api.apiKeys) != 2 {
			return fmt.Errorf("api keys = %d, want 2", len(api.apiKeys))
		}
		for _, k := range api.apiKeys {
			if k.OrganizationID != testOrgUUID("team-a") {
				return fmt.Errorf("api key %q organization = %q, want %s", k.Name, k.OrganizationID, testOrgUUID("team-a"))
			}
		}
		return nil
	}
	runLifecycleSteps(t, []tfresource.TestStep{
		{
			Config: config("otlp-v1", "gw-v1", 10),
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr("logfire_api_key.otlp", "name", "otlp-v1"),
				tfresource.TestCheckNoResourceAttr("logfire_api_key.otlp", "created_by_name"),
				tfresource.TestCheckResourceAttrSet("logfire_api_key.otlp", "token"),
				tfresource.TestCheckResourceAttr("logfire_gateway_api_key.gw", "name", "gw-v1"),
				tfresource.TestCheckResourceAttr("logfire_gateway_api_key.gw", "spending_limit_daily", "10"),
				tfresource.TestCheckResourceAttrSet("logfire_gateway_api_key.gw", "token"),
				checkOrgKeys,
			),
		},
		{Config: config("otlp-v1", "gw-v1", 10), ConfigPlanChecks: expectNoChange},
		{
			Config: config("otlp-v2", "gw-v2", 25),
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr("logfire_api_key.otlp", "name", "otlp-v2"),
				tfresource.TestCheckResourceAttr("logfire_gateway_api_key.gw", "name", "gw-v2"),
				tfresource.TestCheckResourceAttr("logfire_gateway_api_key.gw", "spending_limit_daily", "25"),
			),
		},
		{
			ResourceName:            "logfire_api_key.otlp",
			ImportState:             true,
			ImportStateVerify:       true,
			ImportStateVerifyIgnore: []string{"token"},
		},
		{
			ResourceName:            "logfire_gateway_api_key.gw",
			ImportState:             true,
			ImportStateVerify:       true,
			ImportStateVerifyIgnore: []string{"token"},
		},
	})
	if api.exchanges == 0 {
		t.Fatal("expected token exchange for organization team-a")
	}
	for _, scope := range []string{
		"project:gateway_proxy",
		"project:write_otlp",
		"project:read_otlp",
		"project:write_debug_artifacts",
		"organization:read_gateway",
		"organization:write_gateway",
		"organization:read_trust_policy",
		"organization:write_trust_policy",
	} {
		if !strings.Contains(api.exchangeScope, scope) {
			t.Errorf("exchange scope %q missing %q", api.exchangeScope, scope)
		}
	}
	if len(api.apiKeys) != 0 {
		t.Errorf("remaining api keys after destroy = %d, want 0", len(api.apiKeys))
	}
}

func TestLifecycleProjectWithoutOrganizationUsesTheKey(t *testing.T) {
	api := newOrganizationInstance(t)
	config := svcProject(api, "")
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config, Check: tfresource.ComposeTestCheckFunc(
			tfresource.TestCheckResourceAttr(svcAddress, "organization", "admin"),
			tfresource.TestCheckNoResourceAttr(svcAddress, "organization_id"),
		)},
		{Config: config, ConfigPlanChecks: expectNoChange},
		{Config: config, ResourceName: svcAddress, ImportState: true, ImportStateId: "admin/svc", ImportStateVerify: true},
	})
	if api.exchanges != 0 {
		t.Errorf("a provider without an organization made %d token exchanges", api.exchanges)
	}
}

func TestProjectOrganizationNamesAreValidated(t *testing.T) {
	api := newOrganizationInstance(t)
	for name, tc := range map[string]struct{ config, want string }{
		"resource": {providerBlock(api, "") + projectBlock("svc", "organization = \"team-a/\"\nname = \"svc\""), "lowercase letters"},
		"provider": {svcProject(api, "team-a/"), "not an organization name"},
	} {
		t.Run(name, func(t *testing.T) {
			runLifecycleSteps(t, []tfresource.TestStep{{
				Config: tc.config, PlanOnly: true, ExpectError: regexp.MustCompile(tc.want),
			}})
		})
	}
}

// A new organization name replaces the project only when it is another
// organization. Refresh updates the name after a rename, so a plan without
// refresh is the only way to reach the rename case through Terraform.
func TestProjectPlanReplacesOnlyForAnotherKnownOrganization(t *testing.T) {
	api := newOrganizationInstance(t, "team-a", "team-b")
	api.rename("team-a", "team-renamed")
	for name, tc := range map[string]struct {
		planned     types.String
		wantReplace bool
	}{
		"same organization under its new name": {planned: types.StringValue("team-renamed")},
		"another organization":                 {planned: types.StringValue("team-b"), wantReplace: true},
		"a name that is not known yet":         {planned: types.StringUnknown()},
		"a name no organization has":           {planned: types.StringValue("nobody")},
	} {
		t.Run(name, func(t *testing.T) {
			state := projectModel(types.StringValue("team-a"), types.StringValue(testOrgUUID("team-a")))
			response := modifyProjectPlan(t, api, state, projectModel(tc.planned, types.StringUnknown()))
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			if replaced := len(response.RequiresReplace) > 0; replaced != tc.wantReplace {
				t.Fatalf("replace = %v, want %v", replaced, tc.wantReplace)
			}
		})
	}
}

// The organization of a project can be renamed in the same apply that renames the
// organization resource. At plan the instance still knows the old name only.
func TestLifecycleProjectFollowsAManagedOrganizationRename(t *testing.T) {
	api := newOrganizationInstance(t)
	config := func(name string) string {
		return providerBlock(api, "") +
			fmt.Sprintf("resource \"logfire_organization\" \"team\" {\nname = %q\ndeletion_protection = false\n}\n", name) +
			projectBlock("svc", "organization = logfire_organization.team.name\nname = \"svc\"")
	}
	remember, sameID := projectIDKept()
	runLifecycleSteps(t, []tfresource.TestStep{
		{Config: config("team-a"), Check: remember},
		{
			Config:           config("team-z"),
			ConfigPlanChecks: expectPlan(svcAddress, plancheck.ResourceActionUpdate),
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr(svcAddress, "organization", "team-z"),
				sameID,
			),
		},
		{Config: config("team-z"), ConfigPlanChecks: expectNoChange},
	})
	if api.creates != 1 {
		t.Errorf("creates = %d, want the rename to keep the project", api.creates)
	}
}

func TestProjectImportReportsTheFailureOfTheTargetOrganization(t *testing.T) {
	tests := []struct {
		name                 string
		organizations        []string
		providerOrganization string
		exchangeNeedsAdmin   bool
		projectListRefused   bool
		importID             string
		wantErr              string
	}{
		{
			name:               "a key without instance:admin cannot reach another organization",
			organizations:      []string{"team-b"},
			exchangeNeedsAdmin: true,
			importID:           "team-b/svc",
			wantErr:            `"team-b"\s+is\s+another\s+organization,\s+an\s+instance-admin\s+key\s+is\s+needed`,
		},
		{
			name:               "a project missing from the key's own organization is not blamed on the key",
			exchangeNeedsAdmin: true,
			importID:           "admin/missing",
			wantErr:            `(?s)project\s+"missing"\s+was\s+not\s+found\s+with\s+this\s+key;\s+if\s+"admin"\s+is\s+another\s+organization,\s+an\s+instance-admin\s+key\s+is\s+needed`,
		},
		{
			name:               "a shorthand import keeps the own list's error",
			organizations:      []string{"team-b"},
			exchangeNeedsAdmin: true,
			projectListRefused: true,
			importID:           "team-b/svc",
			wantErr:            `(?s)project:read.*instance-admin`,
		},
		{
			name:                 "a bare import reports a failed project list",
			organizations:        []string{"team-b"},
			providerOrganization: "team-b",
			projectListRefused:   true,
			importID:             "svc",
			wantErr:              `project:read`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newOrganizationInstance(t, tt.organizations...)
			api.exchangeNeedsAdmin = tt.exchangeNeedsAdmin
			api.projectListRefused = tt.projectListRefused
			runLifecycleSteps(t, []tfresource.TestStep{{
				Config:        svcProject(api, tt.providerOrganization),
				ResourceName:  svcAddress,
				ImportState:   true,
				ImportStateId: tt.importID,
				ExpectError:   regexp.MustCompile(tt.wantErr),
			}})
		})
	}
}
