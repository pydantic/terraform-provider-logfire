// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"
	logclient "github.com/pydantic/terraform-provider-logfire/internal/client"
	"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"
)

var (
	_ resource.Resource                = &VariableResource{}
	_ resource.ResourceWithConfigure   = &VariableResource{}
	_ resource.ResourceWithImportState = &VariableResource{}
)

var variableNamePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// VariableResource manages a project variable definition through the public API.
type VariableResource struct{ configured }

// VariableModel stores the declarative state of a Logfire variable definition.
type VariableModel struct {
	ID                   types.String         `tfsdk:"id"`
	ProjectID            types.String         `tfsdk:"project_id"`
	Name                 types.String         `tfsdk:"name"`
	Description          types.String         `tfsdk:"description"`
	JSONSchema           jsontypes.Normalized `tfsdk:"json_schema"`
	TemplateInputsSchema jsontypes.Normalized `tfsdk:"template_inputs_schema"`
	TypeID               types.String         `tfsdk:"type_id"`
	TypeName             types.String         `tfsdk:"type_name"`
	External             types.Bool           `tfsdk:"external"`
	Aliases              types.List           `tfsdk:"aliases"`
	Example              types.String         `tfsdk:"example"`
	CreatedAt            types.String         `tfsdk:"created_at"`
	UpdatedAt            types.String         `tfsdk:"updated_at"`
}

func (r *VariableResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_variable"
}

func (r *VariableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a general variable definition inside a Logfire project. Manages the declarative definition metadata and schema while preserving runtime value versions, labels, traffic rollouts, and targeting overrides managed through the UI or SDKs. Requires a token with `project:read_variables` and `project:write_variables` scopes.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The variable definition UUID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The UUID of the project that owns this variable definition. Changing it replaces the resource.",
				Validators:          []validator.String{stringvalidator.RegexMatches(lowercaseUUIDPattern, "must be a lowercase project UUID")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Unique variable identifier within the project (valid Python identifier, 1 to 100 characters). Can be renamed in place without recreating the variable.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(variableNamePattern, "must be a valid Python identifier matching ^[a-zA-Z_][a-zA-Z0-9_]*$"),
				},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional human-readable description of the variable (at most 500 characters).",
				Validators:          []validator.String{stringvalidator.LengthAtMost(500)},
			},
			"json_schema": schema.StringAttribute{
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				MarkdownDescription: "Inline JSON Schema object (as a JSON string) used to validate variable values. Mutually exclusive with `type_id`.",
			},
			"template_inputs_schema": schema.StringAttribute{
				Optional:            true,
				CustomType:          jsontypes.NormalizedType{},
				MarkdownDescription: "Optional JSON Schema object (as a JSON string) describing template rendering inputs.",
			},
			"type_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional reusable variable type UUID. Mutually exclusive with `json_schema`.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(lowercaseUUIDPattern, "must be a lowercase UUID"),
					stringvalidator.ConflictsWith(path.MatchRoot("json_schema")),
				},
			},
			"type_name": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The name of the linked reusable variable type when `type_id` is set.",
			},
			"external": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether this variable is exposed to external or OFREP clients with restricted read scopes. Defaults to `false`.",
			},
			"aliases": schema.ListAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Optional alternative variable identifiers that resolve to this variable.",
				Validators: []validator.List{
					listvalidator.ValueStringsAre(
						stringvalidator.LengthBetween(1, 100),
						stringvalidator.RegexMatches(variableNamePattern, "must be a valid Python identifier matching ^[a-zA-Z_][a-zA-Z0-9_]*$"),
					),
				},
			},
			"example": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional JSON-serialized example value used as a template when authoring versions.",
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Timestamp when the variable definition was created.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Timestamp when the variable definition was last updated.",
			},
		},
	}
}

func (r *VariableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan VariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ext := plan.External.ValueBool()
	body := openapi.VariableDefinitionCreateV1{
		Name:                 plan.Name.ValueString(),
		Description:          optionalNullableString(plan.Description),
		JsonSchema:           optionalNullableJSONObject(plan.JSONSchema, path.Root("json_schema"), &resp.Diagnostics),
		TemplateInputsSchema: optionalNullableJSONObject(plan.TemplateInputsSchema, path.Root("template_inputs_schema"), &resp.Diagnostics),
		TypeId:               optionalNullableString(plan.TypeID),
		External:             &ext,
		Aliases:              optionalNullableStringSlice(ctx, plan.Aliases, &resp.Diagnostics),
		Example:              optionalNullableString(plan.Example),
	}
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := plan.ProjectID.ValueString()
	rawResp, err := r.client.OpenAPI().CreateVariableDefinitionV1ProjectsProjectIdVariableDefinitionsPost(ctx, projectID, body)
	out, err := logclient.DecodeOpenAPIResponse[openapi.VariableDefinitionReadV1](ctx, http.MethodPost, "", rawResp, err, 201)
	if err != nil {
		resp.Diagnostics.AddError("Create variable failed", err.Error())
		return
	}

	plan.refresh(ctx, out, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VariableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state VariableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.ID.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	projectID := state.ProjectID.ValueString()
	rawResp, err := r.client.OpenAPI().GetVariableDefinitionV1ProjectsProjectIdVariableDefinitionsVariableIdGet(ctx, projectID, state.ID.ValueString())
	out, err := logclient.DecodeOpenAPIResponse[openapi.VariableDefinitionReadV1](ctx, http.MethodGet, "", rawResp, err, 200)
	if logclient.IsNotFoundError(err) || projectMissing(ctx, r.client, projectID, err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Read variable failed", err.Error())
		return
	}

	state.refresh(ctx, out, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VariableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state VariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}

	name := plan.Name.ValueString()
	ext := plan.External.ValueBool()
	body := openapi.VariableDefinitionPatchV1{
		Name:                 &name,
		Description:          clearedNullableString(plan.Description),
		JsonSchema:           clearedNullableJSONObject(plan.JSONSchema, path.Root("json_schema"), &resp.Diagnostics),
		TemplateInputsSchema: clearedNullableJSONObject(plan.TemplateInputsSchema, path.Root("template_inputs_schema"), &resp.Diagnostics),
		TypeId:               clearedNullableString(plan.TypeID),
		External:             &ext,
		Aliases:              clearedNullableStringSlice(ctx, plan.Aliases, &resp.Diagnostics),
		Example:              clearedNullableString(plan.Example),
	}
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := state.ProjectID.ValueString()
	rawResp, err := r.client.OpenAPI().UpdateVariableDefinitionV1ProjectsProjectIdVariableDefinitionsVariableIdPatch(ctx, projectID, state.ID.ValueString(), body)
	out, err := logclient.DecodeOpenAPIResponse[openapi.VariableDefinitionReadV1](ctx, http.MethodPatch, "", rawResp, err, 200)
	if err != nil {
		resp.Diagnostics.AddError("Update variable failed", err.Error())
		return
	}

	plan.refresh(ctx, out, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VariableResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state VariableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || missingID(state.ID, &resp.Diagnostics) {
		return
	}

	projectID := state.ProjectID.ValueString()
	rawResp, err := r.client.OpenAPI().DeleteVariableDefinitionV1ProjectsProjectIdVariableDefinitionsVariableIdDelete(ctx, projectID, state.ID.ValueString())
	err = logclient.CheckOpenAPIResponse(ctx, http.MethodDelete, "", rawResp, err, 204)
	if err != nil && !logclient.IsNotFoundError(err) && !projectMissing(ctx, r.client, projectID, err) {
		resp.Diagnostics.AddError("Delete variable failed", err.Error())
	}
}

func (r *VariableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, match, ok := importProjectItem(ctx, r.client, req, resp, projectImport[openapi.VariableDefinitionReadV1]{
		noun:    "variable",
		counts:  []int{2},
		missing: `Expected a non-empty ID. Use either "project_id/variable_id" or "project_name/variable_name" (also accepts "," or "|").`,
		invalid: `Expected "project_id/variable_id" or "project_name/variable_name" (also accepts "project,variable" or "project|variable").`,
		list:    r.listProjectVariables,
		keys:    func(v *openapi.VariableDefinitionReadV1) (string, string) { return v.Id, v.Name },
	})
	if !ok {
		return
	}

	state := VariableModel{ProjectID: types.StringValue(projectID)}
	state.refresh(ctx, match, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VariableResource) listProjectVariables(ctx context.Context, projectID string) ([]openapi.VariableDefinitionReadV1, error) {
	var all []openapi.VariableDefinitionReadV1
	var cursor *string
	seen := map[string]struct{}{}
	limit := int64(100)

	for {
		rawResp, err := r.client.OpenAPI().ListVariableDefinitionsV1ProjectsProjectIdVariableDefinitionsGet(
			ctx,
			projectID,
			&openapi.ListVariableDefinitionsV1ProjectsProjectIdVariableDefinitionsGetParams{
				Limit:  &limit,
				Cursor: cursor,
			},
		)
		page, err := logclient.DecodeOpenAPIResponse[openapi.VariableDefinitionsPage](ctx, http.MethodGet, "", rawResp, err, 200)
		if err != nil {
			return nil, err
		}
		all = append(all, page.VariableDefinitions...)
		if !page.NextCursor.IsSpecified() || page.NextCursor.IsNull() {
			return all, nil
		}
		next := page.NextCursor.MustGet()
		if next == "" {
			return all, nil
		}
		if _, dup := seen[next]; dup {
			return all, nil
		}
		seen[next] = struct{}{}
		cursor = &next
	}
}

func (m *VariableModel) refresh(ctx context.Context, out *openapi.VariableDefinitionReadV1, diags *diag.Diagnostics) {
	m.ID = types.StringValue(out.Id)
	m.ProjectID = types.StringValue(out.ProjectId)
	m.Name = types.StringValue(out.Name)
	m.Description = nullableStringValue(out.Description)
	m.JSONSchema = nullableJSONObjectValue(out.JsonSchema, path.Root("json_schema"), diags)
	m.TemplateInputsSchema = nullableJSONObjectValue(out.TemplateInputsSchema, path.Root("template_inputs_schema"), diags)
	m.TypeID = nullableStringValue(out.TypeId)
	m.TypeName = nullableStringValue(out.TypeName)
	m.External = types.BoolValue(out.External)
	m.Example = nullableStringValue(out.Example)
	m.CreatedAt = types.StringValue(out.CreatedAt)
	m.UpdatedAt = types.StringValue(out.UpdatedAt)

	aliases, err := out.Aliases.Get()
	if err != nil {
		m.Aliases = types.ListNull(types.StringType)
	} else {
		listVal, listDiags := types.ListValueFrom(ctx, types.StringType, aliases)
		diags.Append(listDiags...)
		m.Aliases = listVal
	}
}

func parseJSONObject(v jsontypes.Normalized, attrPath path.Path, diags *diag.Diagnostics) (map[string]any, bool) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(v.ValueString()), &obj); err != nil {
		diags.AddAttributeError(attrPath, "Invalid JSON object", fmt.Sprintf("Must be a valid JSON object: %v", err))
		return nil, false
	}
	if obj == nil {
		diags.AddAttributeError(attrPath, "Invalid JSON object", "Must be a JSON object, not null.")
		return nil, false
	}
	return obj, true
}

func optionalNullableJSONObject(v jsontypes.Normalized, attrPath path.Path, diags *diag.Diagnostics) nullable.Nullable[map[string]any] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	obj, ok := parseJSONObject(v, attrPath, diags)
	if !ok {
		return nil
	}
	return nullable.NewNullableWithValue(obj)
}

func clearedNullableJSONObject(v jsontypes.Normalized, attrPath path.Path, diags *diag.Diagnostics) nullable.Nullable[map[string]any] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[map[string]any]()
	}
	obj, ok := parseJSONObject(v, attrPath, diags)
	if !ok {
		return nil
	}
	return nullable.NewNullableWithValue(obj)
}

func nullableJSONObjectValue(n nullable.Nullable[map[string]any], attrPath path.Path, diags *diag.Diagnostics) jsontypes.Normalized {
	obj, err := n.Get()
	if err != nil {
		return jsontypes.NewNormalizedNull()
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		diags.AddAttributeError(attrPath, "Failed to encode JSON schema", err.Error())
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(encoded))
}

func optionalNullableStringSlice(ctx context.Context, v types.List, diags *diag.Diagnostics) nullable.Nullable[[]string] {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	var items []string
	diags.Append(v.ElementsAs(ctx, &items, false)...)
	if diags.HasError() {
		return nil
	}
	return nullable.NewNullableWithValue(items)
}

func clearedNullableStringSlice(ctx context.Context, v types.List, diags *diag.Diagnostics) nullable.Nullable[[]string] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[[]string]()
	}
	var items []string
	diags.Append(v.ElementsAs(ctx, &items, false)...)
	if diags.HasError() {
		return nil
	}
	return nullable.NewNullableWithValue(items)
}
