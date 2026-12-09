// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

// SingletonHooks provides typed Go escape hatches for singletonResource without
// adding single-resource compatibility knobs to openapi/resources.yaml.
type SingletonHooks[Model any] struct {
	// BeforeCreate runs before expanding/sending Create (for example, to refuse
	// overwriting an existing instance-wide singleton document).
	BeforeCreate func(ctx context.Context, c *logclient.APIClient, plan Model, diags *diag.Diagnostics)
	// ReadFallback runs when the primary Read returns an error (for example,
	// HTTP 405 on an older self-hosted Logfire release). When handled is true,
	// the runtime skips primary error reporting and either reports err (if
	// non-nil) or persists the updated state.
	ReadFallback func(ctx context.Context, c *logclient.APIClient, state *Model, primaryErr error) (handled bool, err error)
	// AfterRead runs after FlattenRead succeeds (for example, to emit warnings
	// or adjust computed status fields).
	AfterRead func(ctx context.Context, state *Model, diags *diag.Diagnostics)
	// AfterUpdate runs after FlattenUpdate succeeds on Create/Update.
	AfterUpdate func(ctx context.Context, model *Model, diags *diag.Diagnostics)
	// AfterDelete runs after Delete decodes the reset response (when non-nil).
	AfterDelete func(ctx context.Context, state Model, diags *diag.Diagnostics)
	// ValidatePlan runs before expanding Create/Update plans.
	ValidatePlan func(ctx context.Context, plan Model, diags *diag.Diagnostics)
	// ModifyPlan allows custom plan modification when wired on the resource.
	ModifyPlan func(ctx context.Context, c *logclient.APIClient, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse)
	// WrapError transforms API errors after standard missing-route classification.
	WrapError func(method, route string, err error) error
}

// CRUDHooks provides typed Go escape hatches for crudResource without adding
// single-resource compatibility knobs to openapi/resources.yaml.
type CRUDHooks[Model any] struct {
	// WrapClient optionally derives a specialized client for this resource (for
	// example, a legacy route prefix fallback).
	WrapClient func(c *logclient.APIClient) *logclient.APIClient
	// ReadOverride runs before the primary Read call (for example, when an
	// older self-hosted deployment has already latched into a legacy list
	// endpoint). When handled is true, the runtime skips the primary Read and
	// uses (found, err) identically to ReadFallback.
	ReadOverride func(ctx context.Context, c *logclient.APIClient, state *Model) (handled bool, found bool, err error)
	// ReadFallback runs when the primary Read returns an error (for example,
	// HTTP 405 on an older self-hosted Logfire release). When handled is true:
	//   - found=false, err=nil removes the resource from state
	//   - found=true, err=nil persists the updated state
	//   - err!=nil reports the error (subject to projectMissing/WrapError)
	ReadFallback func(ctx context.Context, c *logclient.APIClient, state *Model, primaryErr error) (handled bool, found bool, err error)
	// AfterFlatten runs after FlattenCreate, FlattenRead, and FlattenUpdate
	// succeed (for example, to preserve user-preferred timestamp formatting).
	AfterFlatten func(ctx context.Context, model *Model, prior Model, diags *diag.Diagnostics)
	// ImportVerify optionally verifies or resolves a single-ID import against
	// the remote API (for example, when no list route exists).
	ImportVerify func(ctx context.Context, c *logclient.APIClient, id string) (string, error)
	// ValidatePlan runs before expanding Create/Update plans.
	ValidatePlan func(ctx context.Context, plan Model, diags *diag.Diagnostics)
	// ModifyPlan allows custom plan modification when wired on the resource.
	ModifyPlan func(ctx context.Context, c *logclient.APIClient, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse)
	// WrapError transforms API errors after standard missing-route classification.
	WrapError func(method, route string, err error) error
}

type tfConfigKey struct{}

func withTFConfig(ctx context.Context, cfg tfsdk.Config) context.Context {
	return context.WithValue(ctx, tfConfigKey{}, cfg)
}

func tfConfigFromContext(ctx context.Context) (tfsdk.Config, bool) {
	cfg, ok := ctx.Value(tfConfigKey{}).(tfsdk.Config)
	return cfg, ok
}

// singletonSpec describes a declarative singleton resource executed by
// singletonResource.
type singletonSpec[Model, UpdateReq, UpdateResp, ReadResp any] struct {
	TypeSuffix    string
	DisplayName   string
	Schema        func() schema.Schema
	SingletonID   string
	ProjectScoped bool

	GetID        func(Model) types.String
	SetID        func(*Model, string)
	GetProjectID func(Model) string

	ReadMethod                 string
	ReadRoute                  string
	ReadStatus                 int
	UpdateMethod               string
	UpdateRoute                string
	UpdateStatus               int
	MissingRouteFallbackMethod string
	MissingRouteFallbackRoute  string

	Read          func(ctx context.Context, c *logclient.APIClient, state Model) (*http.Response, error)
	ExpandUpdate  func(ctx context.Context, plan Model, diags *diag.Diagnostics) (UpdateReq, bool)
	Update        func(ctx context.Context, c *logclient.APIClient, model Model, body UpdateReq) (*http.Response, error)
	ExpandReset   func(ctx context.Context, state Model, diags *diag.Diagnostics) (UpdateReq, bool)
	FlattenRead   func(ctx context.Context, out *ReadResp, state *Model, diags *diag.Diagnostics)
	FlattenUpdate func(ctx context.Context, out *UpdateResp, model *Model, diags *diag.Diagnostics)

	Redact                func(Model) []string
	ImportExampleResource string
	ImportExampleID       string
	Hooks                 SingletonHooks[Model]
}

// singletonResource implements the Terraform Plugin Framework lifecycle for
// singleton resources (organization, instance, or project-scoped settings).
type singletonResource[Model, UpdateReq, UpdateResp, ReadResp any] struct {
	configured
	spec singletonSpec[Model, UpdateReq, UpdateResp, ReadResp]
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + r.spec.TypeSuffix
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.spec.Schema()
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.spec.Hooks.BeforeCreate != nil {
		var plan Model
		resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
		if resp.Diagnostics.HasError() {
			return
		}
		r.spec.Hooks.BeforeCreate(ctx, r.client, plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Create")
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.GetID(state).ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, state)
	readMethod := defaultMethod(r.spec.ReadMethod, http.MethodGet)
	readStatus := defaultStatusOK(r.spec.ReadStatus)
	decodeRoute := r.spec.ReadRoute
	if r.spec.ProjectScoped || r.spec.MissingRouteFallbackRoute != "" || r.spec.Hooks.ReadFallback != nil || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}

	rawResp, err := r.spec.Read(ctx, r.client, state)
	out, err := logclient.DecodeOpenAPIResponse[ReadResp](ctx, readMethod, decodeRoute, rawResp, err, readStatus)
	if err != nil && r.spec.Hooks.ReadFallback != nil {
		handled, fbErr := r.spec.Hooks.ReadFallback(ctx, r.client, &state, err)
		if handled {
			if fbErr != nil {
				fbErr = r.classifyAndWrap(ctx, state, readMethod, r.spec.ReadRoute, fbErr)
				if r.spec.ProjectScoped && (logclient.IsNotFoundError(fbErr) || projectMissing(ctx, r.client, r.projectID(state), fbErr)) {
					resp.State.RemoveResource(ctx)
					return
				}
				resp.Diagnostics.AddError("Read "+r.spec.DisplayName+" failed", fbErr.Error())
				return
			}
			r.setResolvedID(&state)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}

	if err != nil {
		err = r.classifyAndWrap(ctx, state, readMethod, r.spec.ReadRoute, err)
		if r.spec.ProjectScoped && (logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, r.projectID(state), err)) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Read "+r.spec.DisplayName+" failed", err.Error())
		return
	}

	r.setResolvedID(&state)
	r.spec.FlattenRead(ctx, out, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.Hooks.AfterRead != nil {
		r.spec.Hooks.AfterRead(ctx, &state, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(r.spec.GetID(state), &resp.Diagnostics) {
		return
	}
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, "Update")
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(r.spec.GetID(state), &resp.Diagnostics) {
		return
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, state)
	resetBody, ok := r.spec.ExpandReset(ctx, state, &resp.Diagnostics)
	if !ok || resp.Diagnostics.HasError() {
		return
	}

	updateMethod := defaultMethod(r.spec.UpdateMethod, http.MethodPatch)
	updateStatus := defaultStatusOK(r.spec.UpdateStatus)
	decodeRoute := r.spec.UpdateRoute
	if r.spec.ProjectScoped || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}
	rawResp, err := r.spec.Update(ctx, r.client, state, resetBody)
	if r.spec.Hooks.AfterDelete != nil {
		out, decErr := logclient.DecodeOpenAPIResponse[UpdateResp](ctx, updateMethod, decodeRoute, rawResp, err, updateStatus)
		if decErr != nil {
			decErr = r.classifyAndWrap(ctx, state, updateMethod, r.spec.UpdateRoute, decErr)
			if r.spec.ProjectScoped && (logclient.IsNotFoundError(decErr) || projectMissing(ctx, r.client, r.projectID(state), decErr)) {
				return
			}
			resp.Diagnostics.AddError("Delete "+r.spec.DisplayName+" failed", decErr.Error())
			return
		}
		var after Model
		r.spec.FlattenUpdate(ctx, out, &after, &resp.Diagnostics)
		if !resp.Diagnostics.HasError() {
			r.spec.Hooks.AfterDelete(ctx, after, &resp.Diagnostics)
		}
		return
	}
	err = logclient.CheckOpenAPIResponse(ctx, updateMethod, decodeRoute, rawResp, err, updateStatus)
	if err != nil {
		err = r.classifyAndWrap(ctx, state, updateMethod, r.spec.UpdateRoute, err)
		if r.spec.ProjectScoped && (logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, r.projectID(state), err)) {
			return
		}
		resp.Diagnostics.AddError("Delete "+r.spec.DisplayName+" failed", err.Error())
	}
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	rawID := strings.TrimSpace(req.ID)
	exampleRes := r.spec.ImportExampleResource
	if exampleRes == "" {
		exampleRes = "this"
	}
	if r.spec.SingletonID != "" {
		if rawID != r.spec.SingletonID {
			resp.Diagnostics.AddError("Invalid import ID",
				fmt.Sprintf("Expected %q. Example: terraform import logfire%s.%s %q",
					r.spec.SingletonID, r.spec.TypeSuffix, exampleRes, r.spec.SingletonID))
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
		return
	}
	if r.spec.ProjectScoped {
		if !lowercaseUUIDPattern.MatchString(rawID) {
			exampleID := r.spec.ImportExampleID
			if exampleID == "" {
				exampleID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00"
			}
			resp.Diagnostics.AddError("Invalid import ID",
				fmt.Sprintf("Expected the lowercase project UUID. Example: terraform import logfire%s.%s %q",
					r.spec.TypeSuffix, exampleRes, exampleID))
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), rawID)...)
		return
	}
	if rawID == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected a non-empty import ID.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.spec.Hooks.ModifyPlan != nil {
		r.spec.Hooks.ModifyPlan(ctx, r.client, req, resp)
	}
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, action string) {
	var model Model
	diags.Append(plan.Get(ctx, &model)...)
	if diags.HasError() {
		return
	}
	if r.spec.Hooks.ValidatePlan != nil {
		r.spec.Hooks.ValidatePlan(ctx, model, diags)
		if diags.HasError() {
			return
		}
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, model)
	body, ok := r.spec.ExpandUpdate(ctx, model, diags)
	if !ok || diags.HasError() {
		return
	}

	updateMethod := defaultMethod(r.spec.UpdateMethod, http.MethodPatch)
	updateStatus := defaultStatusOK(r.spec.UpdateStatus)
	decodeRoute := r.spec.UpdateRoute
	if r.spec.ProjectScoped || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}
	rawResp, err := r.spec.Update(ctx, r.client, model, body)
	out, err := logclient.DecodeOpenAPIResponse[UpdateResp](ctx, updateMethod, decodeRoute, rawResp, err, updateStatus)
	if err != nil {
		err = r.classifyAndWrap(ctx, model, updateMethod, r.spec.UpdateRoute, err)
		diags.AddError(action+" "+r.spec.DisplayName+" failed", err.Error())
		return
	}

	r.setResolvedID(&model)
	r.spec.FlattenUpdate(ctx, out, &model, diags)
	if diags.HasError() {
		return
	}
	if r.spec.Hooks.AfterUpdate != nil {
		r.spec.Hooks.AfterUpdate(ctx, &model, diags)
		if diags.HasError() {
			return
		}
	}
	diags.Append(state.Set(ctx, &model)...)
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) projectID(m Model) string {
	if r.spec.GetProjectID == nil {
		return ""
	}
	return r.spec.GetProjectID(m)
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) setResolvedID(m *Model) {
	if r.spec.SetID == nil {
		return
	}
	if r.spec.SingletonID != "" {
		r.spec.SetID(m, r.spec.SingletonID)
	} else if r.spec.GetProjectID != nil {
		r.spec.SetID(m, r.spec.GetProjectID(*m))
	}
}

func (r *singletonResource[Model, UpdateReq, UpdateResp, ReadResp]) classifyAndWrap(ctx context.Context, model Model, method, route string, err error) error {
	if err == nil {
		return nil
	}
	if r.spec.ProjectScoped {
		projectID := r.projectID(model)
		if logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, projectID, err) {
			err = logclient.UnavailableIfMissingRoute(err, method, route, "", "")
		}
	} else if method == defaultMethod(r.spec.ReadMethod, http.MethodGet) && r.spec.MissingRouteFallbackRoute != "" {
		fbMethod := defaultMethod(r.spec.MissingRouteFallbackMethod, http.MethodPatch)
		rv, _ := openapi.LookupRouteVersion(fbMethod, r.spec.MissingRouteFallbackRoute)
		err = logclient.UnavailableIfMissingRoute(err, method, route, rv.MinimumRelease, rv.MinimumChart)
	} else if route != "" {
		err = logclient.UnavailableIfMissingRoute(err, method, route, "", "")
	}
	if r.spec.Hooks.WrapError != nil {
		err = r.spec.Hooks.WrapError(method, route, err)
	}
	return err
}

// crudSpec describes a standard CRUD (or immutable Create/Read/Delete) resource
// executed by crudResource.
type crudSpec[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem any] struct {
	TypeSuffix    string
	DisplayName   string
	Schema        func() schema.Schema
	ProjectScoped bool

	GetID        func(Model) types.String
	SetID        func(*Model, string)
	GetProjectID func(Model) string
	SetProjectID func(*Model, string)

	CreateMethod     string
	CreateRoute      string
	CreateStatuses   []int
	IdempotentCreate bool

	ReadMethod string
	ReadRoute  string
	ReadStatus int

	UpdateMethod string
	UpdateRoute  string
	UpdateStatus int

	DeleteMethod   string
	DeleteRoute    string
	DeleteStatuses []int

	ExpandCreate            func(ctx context.Context, plan Model, diags *diag.Diagnostics) (CreateReq, bool)
	Create                  func(ctx context.Context, c *logclient.APIClient, plan Model, body CreateReq) (*http.Response, error)
	FlattenCreate           func(ctx context.Context, out *CreateResp, model *Model, prior Model, diags *diag.Diagnostics)
	FollowUpReadAfterCreate bool

	Read        func(ctx context.Context, c *logclient.APIClient, state Model) (*http.Response, error)
	FlattenRead func(ctx context.Context, out *ReadResp, state *Model, prior Model, diags *diag.Diagnostics)

	// Update is optional; when nil, Update returns an unsupported-update error
	// because all writable attributes carry RequiresReplace().
	ExpandUpdate            func(ctx context.Context, plan Model, state Model, diags *diag.Diagnostics) (UpdateReq, bool)
	Update                  func(ctx context.Context, c *logclient.APIClient, plan Model, state Model, body UpdateReq) (*http.Response, error)
	FlattenUpdate           func(ctx context.Context, out *UpdateResp, model *Model, prior Model, diags *diag.Diagnostics)
	FollowUpReadAfterUpdate bool

	Delete func(ctx context.Context, c *logclient.APIClient, state Model) (*http.Response, error)

	// Optional list endpoint for name-or-ID project import via importProjectItem.
	List                   func(ctx context.Context, c *logclient.APIClient, projectID string) ([]ListItem, error)
	ListItemKeys           func(*ListItem) (id, name string)
	ImportNoun             string
	ImportExampleResource  string
	ImportExampleID        string
	ImportDuplicateWarning string

	Redact func(Model) []string
	Hooks  CRUDHooks[Model]
}

// crudResource implements the Terraform Plugin Framework lifecycle for standard
// CRUD and immutable create/read/delete resources.
type crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem any] struct {
	configured
	spec crudSpec[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + r.spec.TypeSuffix
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.spec.Schema()
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) apiClient() *logclient.APIClient {
	if r.spec.Hooks.WrapClient != nil {
		return r.spec.Hooks.WrapClient(r.client)
	}
	return r.client
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	ctx = withTFConfig(ctx, req.Config)
	var plan Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.Hooks.ValidatePlan != nil {
		r.spec.Hooks.ValidatePlan(ctx, plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, plan)
	if r.spec.IdempotentCreate {
		ctx = logclient.WithIdempotentRetry(ctx)
	}
	body, ok := r.spec.ExpandCreate(ctx, plan, &resp.Diagnostics)
	if !ok || resp.Diagnostics.HasError() {
		return
	}

	createMethod := defaultMethod(r.spec.CreateMethod, http.MethodPost)
	createStatuses := defaultStatuses(r.spec.CreateStatuses, http.StatusCreated, http.StatusOK)
	decodeRoute := r.spec.CreateRoute
	if r.spec.ProjectScoped || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}
	rawResp, err := r.spec.Create(ctx, r.apiClient(), plan, body)
	out, err := logclient.DecodeOpenAPIResponse[CreateResp](ctx, createMethod, decodeRoute, rawResp, err, createStatuses...)
	if err != nil {
		err = r.classifyAndWrap(ctx, plan, createMethod, r.spec.CreateRoute, err)
		resp.Diagnostics.AddError("Create "+r.spec.DisplayName+" failed", err.Error())
		return
	}

	model := plan
	r.spec.FlattenCreate(ctx, out, &model, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.Hooks.AfterFlatten != nil {
		r.spec.Hooks.AfterFlatten(ctx, &model, plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	// Persist known IDs and create-only secrets before any follow-up GET so a
	// transient read error never orphans the newly created remote resource.
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	if resp.Diagnostics.HasError() || !r.spec.FollowUpReadAfterCreate {
		return
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, model)
	if err := r.followUpRead(ctx, &model, model, &resp.Diagnostics); err != nil {
		resp.Diagnostics.AddError("Read "+r.spec.DisplayName+" after create failed", err.Error())
		return
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.GetID(state).ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, state)
	prior := state
	found, err := r.readInto(ctx, &state, prior, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Read "+r.spec.DisplayName+" failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	ctx = withTFConfig(ctx, req.Config)
	if r.spec.Update == nil {
		resp.Diagnostics.AddError("Update not supported",
			r.spec.DisplayName+" cannot be updated in place; recreate the resource instead.")
		return
	}
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(r.spec.GetID(state), &resp.Diagnostics) {
		return
	}
	var plan Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.Hooks.ValidatePlan != nil {
		r.spec.Hooks.ValidatePlan(ctx, plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, state, plan)
	body, ok := r.spec.ExpandUpdate(ctx, plan, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !ok {
		model := plan
		if err := r.followUpRead(ctx, &model, state, &resp.Diagnostics); err != nil {
			resp.Diagnostics.AddError("Update "+r.spec.DisplayName+" failed", err.Error())
			return
		}
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
		return
	}

	updateMethod := defaultMethod(r.spec.UpdateMethod, http.MethodPatch)
	updateStatus := defaultStatusOK(r.spec.UpdateStatus)
	decodeRoute := r.spec.UpdateRoute
	if r.spec.ProjectScoped || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}
	rawResp, err := r.spec.Update(ctx, r.apiClient(), plan, state, body)
	out, err := logclient.DecodeOpenAPIResponse[UpdateResp](ctx, updateMethod, decodeRoute, rawResp, err, updateStatus)
	if err != nil {
		err = r.classifyAndWrap(ctx, state, updateMethod, r.spec.UpdateRoute, err)
		resp.Diagnostics.AddError("Update "+r.spec.DisplayName+" failed", err.Error())
		return
	}

	model := plan
	r.spec.FlattenUpdate(ctx, out, &model, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.spec.Hooks.AfterFlatten != nil {
		r.spec.Hooks.AfterFlatten(ctx, &model, plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
	if resp.Diagnostics.HasError() || !r.spec.FollowUpReadAfterUpdate {
		return
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, model)
	if err := r.followUpRead(ctx, &model, state, &resp.Diagnostics); err != nil {
		resp.Diagnostics.AddError("Read "+r.spec.DisplayName+" after update failed", err.Error())
		return
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state Model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(r.spec.GetID(state), &resp.Diagnostics) {
		return
	}

	ctx = redactModelSecrets(ctx, r.spec.Redact, state)
	deleteMethod := defaultMethod(r.spec.DeleteMethod, http.MethodDelete)
	deleteStatuses := defaultStatuses(r.spec.DeleteStatuses, http.StatusNoContent, http.StatusOK)
	decodeRoute := r.spec.DeleteRoute
	if r.spec.ProjectScoped || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}
	rawResp, err := r.spec.Delete(ctx, r.apiClient(), state)
	err = logclient.CheckOpenAPIResponse(ctx, deleteMethod, decodeRoute, rawResp, err, deleteStatuses...)
	if err != nil {
		if logclient.IsNotFoundError(err) {
			return
		}
		if r.spec.ProjectScoped && projectMissing(ctx, r.client, r.projectID(state), err) {
			return
		}
		if r.spec.Hooks.WrapError != nil {
			err = r.spec.Hooks.WrapError(deleteMethod, r.spec.DeleteRoute, err)
		}
		resp.Diagnostics.AddError("Delete "+r.spec.DisplayName+" failed", err.Error())
	}
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	exampleRes := r.spec.ImportExampleResource
	if exampleRes == "" {
		exampleRes = "example"
	}
	if r.spec.ProjectScoped {
		if r.spec.List != nil && r.spec.ListItemKeys != nil {
			noun := r.spec.ImportNoun
			if noun == "" {
				noun = strings.ToLower(r.spec.DisplayName)
			}
			exampleID := r.spec.ImportExampleID
			if exampleID == "" {
				exampleID = "my-project/my-" + strings.ReplaceAll(noun, " ", "-")
			}
			projectID, item, ok := importProjectItem(ctx, r.client, req, resp, projectImport[ListItem]{
				noun:    noun,
				counts:  []int{2},
				missing: fmt.Sprintf("Expected <project_id_or_name>/<id_or_name>. Example: terraform import logfire%s.%s %q", r.spec.TypeSuffix, exampleRes, exampleID),
				invalid: fmt.Sprintf("Expected <project_id_or_name>/<id_or_name>. Example: terraform import logfire%s.%s %q", r.spec.TypeSuffix, exampleRes, exampleID),
				list: func(ctx context.Context, projectID string) ([]ListItem, error) {
					return r.spec.List(ctx, r.client, projectID)
				},
				keys:      r.spec.ListItemKeys,
				duplicate: r.spec.ImportDuplicateWarning,
			})
			if !ok {
				return
			}
			itemID, _ := r.spec.ListItemKeys(item)
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), itemID)...)
			return
		}

		parts, err := splitImportParts(req.ID, 2)
		if err != nil {
			exampleID := r.spec.ImportExampleID
			if exampleID == "" {
				exampleID = "<project_id>/<id>"
			}
			resp.Diagnostics.AddError("Invalid import ID",
				fmt.Sprintf("Expected <project_id>/<id>. Example: terraform import logfire%s.%s %q", r.spec.TypeSuffix, exampleRes, exampleID))
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
		return
	}

	rawID := strings.TrimSpace(req.ID)
	noun := r.spec.ImportNoun
	if noun == "" {
		noun = r.spec.DisplayName
	}
	exampleID := r.spec.ImportExampleID
	if exampleID == "" {
		exampleID = "018f45c0-3cab-7b2f-a8f7-8a0b55a7ed00"
	}
	if r.spec.List != nil && r.spec.ListItemKeys != nil {
		if rawID == "" {
			resp.Diagnostics.AddError("Missing import ID",
				fmt.Sprintf("Expected the %s UUID or its name. Example: terraform import logfire%s.%s %q",
					noun, r.spec.TypeSuffix, exampleRes, exampleID))
			return
		}
		if !uuidPattern.MatchString(rawID) {
			items, err := r.spec.List(ctx, r.client, rawID)
			if err != nil {
				resp.Diagnostics.AddError("Import "+noun+" failed", err.Error())
				return
			}
			var matched []string
			for i := range items {
				id, name := r.spec.ListItemKeys(&items[i])
				if name == rawID {
					matched = append(matched, id)
				}
			}
			switch len(matched) {
			case 0:
				resp.Diagnostics.AddError("Import "+noun+" failed",
					fmt.Sprintf("No %s named %q found.", noun, rawID))
				return
			case 1:
				rawID = matched[0]
			default:
				msg := fmt.Sprintf("Multiple %s records are named %q; import by UUID instead.", noun, rawID)
				if r.spec.ImportDuplicateWarning != "" {
					msg = r.spec.ImportDuplicateWarning
				}
				resp.Diagnostics.AddError("Import "+noun+" failed", msg)
				return
			}
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), rawID)...)
		return
	}

	parts, err := splitImportParts(rawID, 1)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID format",
			fmt.Sprintf("Expected the %s UUID. Example: terraform import logfire%s.%s %q",
				strings.ToLower(noun), r.spec.TypeSuffix, exampleRes, exampleID))
		return
	}
	id := parts[0]
	if r.spec.Hooks.ImportVerify != nil {
		verified, err := r.spec.Hooks.ImportVerify(ctx, r.apiClient(), id)
		if err != nil {
			resp.Diagnostics.AddError("Import "+strings.ToLower(noun)+" failed", err.Error())
			return
		}
		id = verified
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.spec.Hooks.ModifyPlan != nil {
		r.spec.Hooks.ModifyPlan(ctx, r.client, req, resp)
	}
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) followUpRead(ctx context.Context, model *Model, prior Model, diags *diag.Diagnostics) error {
	found, err := r.readInto(ctx, model, prior, diags)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%s %q was not found immediately after write", r.spec.DisplayName, r.spec.GetID(*model).ValueString())
	}
	return nil
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) readInto(ctx context.Context, state *Model, prior Model, diags *diag.Diagnostics) (bool, error) {
	readMethod := defaultMethod(r.spec.ReadMethod, http.MethodGet)
	readStatus := defaultStatusOK(r.spec.ReadStatus)
	client := r.apiClient()
	if r.spec.Hooks.ReadOverride != nil {
		handled, found, ovErr := r.spec.Hooks.ReadOverride(ctx, client, state)
		if handled {
			if ovErr != nil {
				ovErr = r.classifyAndWrap(ctx, *state, readMethod, r.spec.ReadRoute, ovErr)
				if logclient.IsNotFoundError(ovErr) || (r.spec.ProjectScoped && projectMissing(ctx, client, r.projectID(*state), ovErr)) {
					return false, nil
				}
				return true, ovErr
			}
			return found, nil
		}
	}
	decodeRoute := r.spec.ReadRoute
	if r.spec.ProjectScoped || r.spec.Hooks.ReadFallback != nil || r.spec.Hooks.WrapError != nil {
		decodeRoute = ""
	}
	rawResp, err := r.spec.Read(ctx, client, *state)
	out, err := logclient.DecodeOpenAPIResponse[ReadResp](ctx, readMethod, decodeRoute, rawResp, err, readStatus)
	if err != nil && r.spec.Hooks.ReadFallback != nil {
		handled, found, fbErr := r.spec.Hooks.ReadFallback(ctx, client, state, err)
		if handled {
			if fbErr != nil {
				fbErr = r.classifyAndWrap(ctx, *state, readMethod, r.spec.ReadRoute, fbErr)
				if logclient.IsNotFoundError(fbErr) || (r.spec.ProjectScoped && projectMissing(ctx, client, r.projectID(*state), fbErr)) {
					return false, nil
				}
				return true, fbErr
			}
			return found, nil
		}
	}
	if err != nil {
		err = r.classifyAndWrap(ctx, *state, readMethod, r.spec.ReadRoute, err)
		if logclient.IsNotFoundError(err) {
			return false, nil
		}
		if r.spec.ProjectScoped && projectMissing(ctx, client, r.projectID(*state), err) {
			return false, nil
		}
		return true, err
	}
	r.spec.FlattenRead(ctx, out, state, prior, diags)
	if !diags.HasError() && r.spec.Hooks.AfterFlatten != nil {
		r.spec.Hooks.AfterFlatten(ctx, state, prior, diags)
	}
	return true, nil
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) projectID(m Model) string {
	if r.spec.GetProjectID == nil {
		return ""
	}
	return r.spec.GetProjectID(m)
}

func (r *crudResource[Model, CreateReq, CreateResp, UpdateReq, UpdateResp, ReadResp, ListItem]) classifyAndWrap(ctx context.Context, model Model, method, route string, err error) error {
	if err == nil {
		return nil
	}
	if r.spec.ProjectScoped {
		projectID := r.projectID(model)
		if logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, projectID, err) {
			err = logclient.UnavailableIfMissingRoute(err, method, route, "", "")
		}
	} else if route != "" {
		err = logclient.UnavailableIfMissingRoute(err, method, route, "", "")
	}
	if r.spec.Hooks.WrapError != nil {
		err = r.spec.Hooks.WrapError(method, route, err)
	}
	return err
}

func redactModelSecrets[Model any](ctx context.Context, fn func(Model) []string, models ...Model) context.Context {
	if fn == nil {
		return ctx
	}
	var ptrs []*string
	for _, m := range models {
		for _, s := range fn(m) {
			if s != "" {
				v := s
				ptrs = append(ptrs, &v)
			}
		}
	}
	if len(ptrs) == 0 {
		return ctx
	}
	return logclient.WithRedactedSecrets(ctx, ptrs...)
}

func defaultMethod(method, fallback string) string {
	if method != "" {
		return method
	}
	return fallback
}

func defaultStatusOK(status int) int {
	if status != 0 {
		return status
	}
	return http.StatusOK
}

func defaultStatuses(statuses []int, fallback ...int) []int {
	if len(statuses) > 0 {
		return statuses
	}
	return fallback
}
