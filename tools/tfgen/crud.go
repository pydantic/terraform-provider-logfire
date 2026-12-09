// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

func generateCRUDResource(spec *OpenAPISpec, cfg ResourceConfig) ([]byte, error) {
	createOp, err := spec.lookupOperation(cfg.Create.Method, cfg.Create.Path)
	if err != nil {
		return nil, err
	}
	createReqName, createReqSchema, err := spec.requestBodySchema(createOp)
	if err != nil {
		return nil, err
	}
	if createReqName == "" {
		return nil, fmt.Errorf("create requestBody for %s %s must be a named $ref", cfg.Create.Method, cfg.Create.Path)
	}
	createStatus, createRespName, createRespSchema, err := spec.successResponseSchema(createOp)
	if err != nil {
		return nil, err
	}
	if createRespName == "" {
		return nil, fmt.Errorf("create response for %s %s must be a named $ref", cfg.Create.Method, cfg.Create.Path)
	}

	readOp, err := spec.lookupOperation(cfg.Read.Method, cfg.Read.Path)
	if err != nil {
		return nil, err
	}
	readStatus, readRespName, readRespSchema, err := spec.successResponseSchema(readOp)
	if err != nil {
		return nil, err
	}
	if readRespName == "" {
		return nil, fmt.Errorf("read response for %s %s must be a named $ref", cfg.Read.Method, cfg.Read.Path)
	}

	var (
		updateOp         *Operation
		updateReqName    string
		updateReqSchema  *Schema
		updateStatus     int
		updateRespName   string
		updateRespSchema *Schema
	)
	if cfg.Update != nil {
		updateOp, err = spec.lookupOperation(cfg.Update.Method, cfg.Update.Path)
		if err != nil {
			return nil, err
		}
		updateReqName, updateReqSchema, err = spec.requestBodySchema(updateOp)
		if err != nil {
			return nil, err
		}
		if updateReqName == "" {
			return nil, fmt.Errorf("update requestBody for %s %s must be a named $ref", cfg.Update.Method, cfg.Update.Path)
		}
		updateStatus, updateRespName, updateRespSchema, err = spec.successResponseSchema(updateOp)
		if err != nil {
			return nil, err
		}
		if updateRespName == "" {
			return nil, fmt.Errorf("update response for %s %s must be a named $ref", cfg.Update.Method, cfg.Update.Path)
		}
	}

	deleteOp, err := spec.lookupOperation(cfg.Delete.Method, cfg.Delete.Path)
	if err != nil {
		return nil, err
	}
	deleteStatuses := crudDeleteStatuses(deleteOp)

	var (
		listOp           *Operation
		listItemTypeName string
		listWrapperName  string
		listStatus       int
		listHasQuery     bool
		listHasCursor    bool
	)
	if cfg.List != nil {
		listOp, err = spec.lookupOperation(cfg.List.Method, cfg.List.Path)
		if err != nil {
			return nil, err
		}
		var listWrapperSchema *Schema
		listStatus, listWrapperName, listWrapperSchema, listItemTypeName, err = resolveListItemType(spec, listOp, cfg.ListItemsField)
		if err != nil {
			return nil, fmt.Errorf("list %s %s: %w", cfg.List.Method, cfg.List.Path, err)
		}
		hasCursorParam := false
		hasLimitParam := false
		for _, p := range listOp.Parameters {
			if p.In == "query" {
				listHasQuery = true
				if p.Name == "cursor" {
					hasCursorParam = true
				}
				if p.Name == "limit" {
					hasLimitParam = true
				}
			}
		}
		if listWrapperSchema != nil && hasCursorParam && hasLimitParam {
			if _, ok := listWrapperSchema.Properties["next_cursor"]; ok {
				listHasCursor = true
			}
		}
	}

	idParam, err := resolveCRUDIDParam(cfg.IDParam, createOp, readOp)
	if err != nil {
		return nil, err
	}
	for _, pair := range []struct {
		label string
		op    *Operation
	}{
		{"read", readOp},
		{"delete", deleteOp},
		{"update", updateOp},
	} {
		if pair.op == nil {
			continue
		}
		if !hasPathParam(pair.op, idParam) {
			return nil, fmt.Errorf("%s operation %q is missing id_param %q", pair.label, pair.op.OperationID, idParam)
		}
	}

	omitted := map[string]bool{"id": true}
	for _, name := range cfg.OmitAttributes {
		omitted[name] = true
	}

	writeClaimed, readClaimed := claimedWireFields(cfg.Attributes)

	paramMap := map[string]Parameter{}
	var available []string
	for _, op := range []*Operation{createOp, readOp, updateOp, deleteOp} {
		if op == nil {
			continue
		}
		for _, p := range op.Parameters {
			if p.In != "path" || p.Name == idParam {
				continue
			}
			if _, seen := paramMap[p.Name]; !seen {
				paramMap[p.Name] = p
				available = append(available, p.Name)
			}
		}
	}

	propSet := map[string]bool{}
	collectProps := func(sc *Schema, claimed map[string]bool) {
		if sc == nil {
			return
		}
		for k := range sc.Properties {
			if omitted[k] || claimed[k] {
				continue
			}
			if _, isParam := paramMap[k]; isParam {
				continue
			}
			propSet[k] = true
		}
	}
	collectProps(createReqSchema, writeClaimed)
	collectProps(updateReqSchema, writeClaimed)
	collectProps(createRespSchema, readClaimed)
	collectProps(readRespSchema, readClaimed)
	collectProps(updateRespSchema, readClaimed)

	var bodyKeys []string
	for k := range propSet {
		bodyKeys = append(bodyKeys, k)
	}
	sort.Strings(bodyKeys)
	available = append(available, bodyKeys...)
	order := orderedKeys(cfg.Order, cfg.Attributes, available)

	stdlib := []string{`"context"`, `"net/http"`}
	thirdParty := []string{
		`"github.com/hashicorp/terraform-plugin-framework/diag"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`,
		`"github.com/hashicorp/terraform-plugin-framework/types"`,
		`logclient "github.com/pydantic/terraform-provider-logfire/internal/client"`,
		`"github.com/pydantic/terraform-provider-logfire/internal/client/openapi"`,
	}
	reg := newStructRegistry(cfg.TypeName, &stdlib, &thirdParty)

	var paramAttrs []attrPlan
	var bodyAttrs []attrPlan
	for _, name := range order {
		if omitted[name] {
			continue
		}
		ac := cfg.Attributes[name]
		goField := ac.GoField
		if goField == "" {
			goField = defaultModelFieldName(name)
		}

		if p, ok := paramMap[name]; ok {
			rs, err := spec.resolveSchema(p.Schema)
			if err != nil {
				return nil, fmt.Errorf("resolve path param %q: %w", name, err)
			}
			desc := ac.Description
			if desc == "" {
				desc = rs.Description
			}
			ap := attrPlan{
				Name:        name,
				GoField:     goField,
				ReadField:   name,
				WriteField:  name,
				Schema:      rs,
				Required:    true,
				Immutable:   true,
				Sensitive:   isSensitiveAttr(name, ac, rs),
				ParamIn:     "path",
				Description: desc,
				Validator:   ac.Validator,
			}
			if prop, ok := createRespSchema.Properties[name]; ok {
				if crs, err := spec.resolvePropertySchema(createRespName, name, prop); err == nil {
					ap.HasCreateResp = true
					ap.CreateRespSchema = crs
					ap.CreateRespRequired = isRequired(createRespSchema, name)
				}
			}
			if prop, ok := readRespSchema.Properties[name]; ok {
				if rrs, err := spec.resolvePropertySchema(readRespName, name, prop); err == nil {
					ap.HasRead = true
					ap.ReadSchema = rrs
					ap.ReadRequired = isRequired(readRespSchema, name)
				}
			}
			if updateRespSchema != nil {
				if prop, ok := updateRespSchema.Properties[name]; ok {
					if urs, err := spec.resolvePropertySchema(updateRespName, name, prop); err == nil {
						ap.HasUpdateResp = true
						ap.UpdateRespSchema = urs
						ap.UpdateRespRequired = isRequired(updateRespSchema, name)
					}
				}
			}
			paramAttrs = append(paramAttrs, ap)
			continue
		}

		writeField := ac.WriteField
		if writeField == "" {
			writeField = name
		}
		readField := ac.ReadField
		if readField == "" {
			readField = name
		}

		var (
			ap           attrPlan
			primaryFound bool
			rSub, cSub   *ResolvedSchema
			uSub, urSub  *ResolvedSchema
		)
		ap.Name = name
		ap.GoField = goField
		ap.ReadField = readField
		ap.WriteField = writeField
		ap.ClearOnNull = ac.ClearOnNull
		ap.Description = ac.Description
		ap.Validator = ac.Validator

		if prop, ok := createReqSchema.Properties[writeField]; ok {
			rs, err := spec.resolvePropertySchema(createReqName, writeField, prop)
			if err != nil {
				return nil, fmt.Errorf("resolve create request property %q: %w", writeField, err)
			}
			ap.HasWrite = true
			ap.Schema = rs
			primaryFound = true
		}
		if updateReqSchema != nil {
			if prop, ok := updateReqSchema.Properties[writeField]; ok {
				rs, err := spec.resolvePropertySchema(updateReqName, writeField, prop)
				if err != nil {
					return nil, fmt.Errorf("resolve update request property %q: %w", writeField, err)
				}
				ap.HasUpdateWrite = true
				ap.UpdateSchema = rs
				ap.UpdateRequired = isRequired(updateReqSchema, writeField) && !rs.Nullable
				uSub = &ap.UpdateSchema
				if !primaryFound {
					ap.Schema = rs
					primaryFound = true
				}
			}
		}
		if prop, ok := createRespSchema.Properties[readField]; ok {
			rs, err := spec.resolvePropertySchema(createRespName, readField, prop)
			if err != nil {
				return nil, fmt.Errorf("resolve create response property %q: %w", readField, err)
			}
			ap.HasCreateResp = true
			ap.CreateRespSchema = rs
			ap.CreateRespRequired = isRequired(createRespSchema, readField)
			cSub = &ap.CreateRespSchema
			if !primaryFound {
				ap.Schema = rs
				primaryFound = true
			}
		}
		if prop, ok := readRespSchema.Properties[readField]; ok {
			rs, err := spec.resolvePropertySchema(readRespName, readField, prop)
			if err != nil {
				return nil, fmt.Errorf("resolve read response property %q: %w", readField, err)
			}
			ap.HasRead = true
			ap.ReadSchema = rs
			ap.ReadRequired = isRequired(readRespSchema, readField)
			rSub = &ap.ReadSchema
			if !primaryFound {
				ap.Schema = rs
				primaryFound = true
			}
		}
		if updateRespSchema != nil {
			if prop, ok := updateRespSchema.Properties[readField]; ok {
				rs, err := spec.resolvePropertySchema(updateRespName, readField, prop)
				if err != nil {
					return nil, fmt.Errorf("resolve update response property %q: %w", readField, err)
				}
				ap.HasUpdateResp = true
				ap.UpdateRespSchema = rs
				ap.UpdateRespRequired = isRequired(updateRespSchema, readField)
				urSub = &ap.UpdateRespSchema
				if !primaryFound {
					ap.Schema = rs
					primaryFound = true
				}
			}
		}
		if !primaryFound {
			return nil, fmt.Errorf("attribute %q not found in create/read/update schemas", name)
		}

		applyAttrConfigOverrides(&ap.Schema, ac)
		if ap.Description == "" {
			ap.Description = ap.Schema.Description
		}

		isOneTimeSecret := ac.OneTimeSecret ||
			(!ap.HasWrite && !ap.HasUpdateWrite && ap.HasCreateResp && !ap.HasRead &&
				(ap.CreateRespSchema.Format == "password" || isSensitiveAttr(name, ac, ap.CreateRespSchema)))
		ap.OneTimeSecret = isOneTimeSecret

		switch {
		case ap.HasWrite || ap.HasUpdateWrite:
			reqd := ap.HasWrite && isRequired(createReqSchema, writeField) && !ap.Schema.Nullable && !ap.Schema.HasDefault
			ap.Required = reqd
			ap.Optional = !reqd
			ap.Computed = !reqd && ap.Schema.HasDefault
			ap.Immutable = updateOp == nil || !ap.HasUpdateWrite
			ap.Sensitive = isSensitiveAttr(name, ac, ap.Schema)
		case isOneTimeSecret:
			ap.Computed = true
			ap.Sensitive = true
			ap.UseState = true
		default:
			ap.Computed = true
			ap.Sensitive = isSensitiveAttr(name, ac, ap.Schema)
			ap.UseState = ac.ImmutableComputed ||
				name == "created_at" ||
				name == "token_prefix" ||
				name == "created_by_name"
		}

		if err := populateStructuralPlan(reg, cfg.TypeName, &ap, ac, rSub, cSub, uSub, urSub); err != nil {
			return nil, err
		}
		bodyAttrs = append(bodyAttrs, ap)
	}

	paramByName := map[string]attrPlan{}
	for _, a := range paramAttrs {
		paramByName[a.Name] = a
	}
	allAttrs := append(append([]attrPlan{}, paramAttrs...), bodyAttrs...)

	hasRequiredBool := false
	for _, a := range bodyAttrs {
		if a.HasWrite && a.Required && a.Schema.Type == "boolean" && !a.Schema.Nullable {
			hasRequiredBool = true
			break
		}
		if a.HasUpdateWrite && a.UpdateRequired && a.UpdateSchema.Type == "boolean" && !a.UpdateSchema.Nullable {
			hasRequiredBool = true
			break
		}
	}
	if hasRequiredBool {
		addUnique(&thirdParty, `"github.com/hashicorp/terraform-plugin-framework/path"`)
	}
	if err := collectStructuralImports(reg, allAttrs); err != nil {
		return nil, err
	}

	createHTTP, err := httpMethodConst(cfg.Create.Method)
	if err != nil {
		return nil, err
	}
	readHTTP, err := httpMethodConst(cfg.Read.Method)
	if err != nil {
		return nil, err
	}
	deleteHTTP, err := httpMethodConst(cfg.Delete.Method)
	if err != nil {
		return nil, err
	}
	var updateHTTP string
	if updateOp != nil {
		updateHTTP, err = httpMethodConst(cfg.Update.Method)
		if err != nil {
			return nil, err
		}
	}

	updateReqType := "struct{}"
	updateRespType := "struct{}"
	if updateOp != nil {
		updateReqType = "openapi." + oapiGoName(updateReqName)
		updateRespType = "openapi." + oapiGoName(updateRespName)
	}
	listItemType := "struct{}"
	if listOp != nil {
		listItemType = "openapi." + oapiGoName(listItemTypeName)
	}

	var b bytes.Buffer

	fmt.Fprintf(&b, "// %s manages %s.\n", cfg.TypeName, cfg.DisplayName)
	fmt.Fprintf(&b, "type %s struct{ configured }\n\n", cfg.TypeName)

	if cfg.Constructor != "" {
		fmt.Fprintf(&b, "// %s returns a new %s instance.\n", cfg.Constructor, cfg.TypeName)
		fmt.Fprintf(&b, "func %s() resource.Resource {\n\treturn &%s{}\n}\n\n", cfg.Constructor, cfg.TypeName)
	}

	fmt.Fprintf(&b, "type %s struct {\n", cfg.ModelName)
	b.WriteString("\tID types.String `tfsdk:\"id\"`\n")
	for _, a := range allAttrs {
		goT, err := attrGoType(a)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t%s %s `tfsdk:%q`\n", a.GoField, goT, a.Name)
	}
	b.WriteString("}\n\n")
	emitGeneratedModels(&b, reg)

	fmt.Fprintf(&b, "func (r *%s) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.runtime().Metadata(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.runtime().Schema(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.runtime().Create(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.runtime().Read(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.runtime().Update(ctx, req, resp)\n}\n\n")

	fmt.Fprintf(&b, "func (r *%s) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {\n", cfg.TypeName)
	b.WriteString("\tr.runtime().Delete(ctx, req, resp)\n}\n\n")

	if !cfg.Import.Disabled {
		fmt.Fprintf(&b, "func (r *%s) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {\n", cfg.TypeName)
		b.WriteString("\tr.runtime().ImportState(ctx, req, resp)\n}\n\n")
	}
	if cfg.HasModifyPlan {
		fmt.Fprintf(&b, "func (r *%s) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {\n", cfg.TypeName)
		b.WriteString("\tr.runtime().ModifyPlan(ctx, req, resp)\n}\n\n")
	}

	// Emit reusable read flattener so typed Go hooks (such as legacy list fallbacks)
	// can map OpenAPI read DTOs into the generated model without duplicating logic.
	flattenReadFunc := "flatten" + cfg.TypeName + "Read"
	var frBody bytes.Buffer
	if idExpr, err := crudIDAssignExpr(spec, readRespName, readRespSchema); err != nil {
		return nil, err
	} else {
		fmt.Fprintf(&frBody, "\tstate.ID = %s\n", idExpr)
	}
	for _, a := range paramAttrs {
		if a.HasRead {
			if a.ReadSchema.Type == "string" && !a.ReadSchema.Nullable && a.ReadRequired {
				fmt.Fprintf(&frBody, "\tstate.%s = stringOr(out.%s, prior.%s)\n", a.GoField, oapiGoName(a.ReadField), a.GoField)
			} else {
				expr, err := emitFlattenExpr(reg, "out."+oapiGoName(a.ReadField), a, a.ReadSchema, a.ReadRequired)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&frBody, "\tstate.%s = %s\n", a.GoField, expr)
			}
		} else {
			fmt.Fprintf(&frBody, "\tstate.%s = prior.%s\n", a.GoField, a.GoField)
		}
	}
	for _, a := range bodyAttrs {
		if a.OneTimeSecret || !a.HasRead {
			fmt.Fprintf(&frBody, "\tstate.%s = prior.%s\n", a.GoField, a.GoField)
			continue
		}
		expr, err := emitFlattenExpr(reg, "out."+oapiGoName(a.ReadField), a, a.ReadSchema, a.ReadRequired)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&frBody, "\tstate.%s = %s\n", a.GoField, expr)
	}
	frCtx := "_ context.Context"
	if strings.Contains(frBody.String(), "ctx") {
		frCtx = "ctx context.Context"
	}
	frDiags := "_ *diag.Diagnostics"
	if strings.Contains(frBody.String(), "diags") {
		frDiags = "diags *diag.Diagnostics"
	}
	fmt.Fprintf(&b, "func %s(%s, out *openapi.%s, state *%s, prior %s, %s) {\n",
		flattenReadFunc, frCtx, oapiGoName(readRespName), cfg.ModelName, cfg.ModelName, frDiags)
	b.Write(frBody.Bytes())
	b.WriteString("}\n\n")

	idDesc := cfg.IDDescription
	if idDesc == "" {
		idDesc = cfg.DisplayName + " identifier."
	}

	var createPrep bytes.Buffer
	var createFields []string
	createFail := fmt.Sprintf("openapi.%s{}, false", oapiGoName(createReqName))
	for _, a := range bodyAttrs {
		if !a.HasWrite {
			continue
		}
		reqd := isRequired(createReqSchema, a.WriteField) && !a.Schema.Nullable
		clearNulls := shouldClearNulls(a) && a.ClearOnNull != nil && *a.ClearOnNull
		expr, err := emitExpandField(reg, &createPrep, "\t\t\t\t", "plan", a, a.Schema, reqd, clearNulls, createFail)
		if err != nil {
			return nil, err
		}
		createFields = append(createFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
	}

	var updatePrep bytes.Buffer
	var updateFields []string
	if updateOp != nil {
		updateFail := fmt.Sprintf("openapi.%s{}, false", oapiGoName(updateReqName))
		for _, a := range bodyAttrs {
			if !a.HasUpdateWrite {
				continue
			}
			clearNulls := shouldClearNulls(a)
			expr, err := emitExpandField(reg, &updatePrep, "\t\t\t\t", "plan", a, a.UpdateSchema, a.UpdateRequired, clearNulls, updateFail)
			if err != nil {
				return nil, err
			}
			updateFields = append(updateFields, fmt.Sprintf("%s: %s", oapiGoName(a.WriteField), expr))
		}
	}

	var createPathBuf, readPathBuf, updatePathBuf, deletePathBuf bytes.Buffer
	createArgs, err := emitCRUDPathArgs(&createPathBuf, cfg.Create.Path, createOp, paramByName, idParam, "plan")
	if err != nil {
		return nil, err
	}
	createArgs = append(createArgs, "body")

	readArgs, err := emitCRUDPathArgs(&readPathBuf, cfg.Read.Path, readOp, paramByName, idParam, "state")
	if err != nil {
		return nil, err
	}

	var updateArgs []string
	if updateOp != nil {
		updateArgs, err = emitCRUDPathArgs(&updatePathBuf, cfg.Update.Path, updateOp, paramByName, idParam, "state")
		if err != nil {
			return nil, err
		}
		updateArgs = append(updateArgs, "body")
	}

	deleteArgs, err := emitCRUDPathArgs(&deletePathBuf, cfg.Delete.Path, deleteOp, paramByName, idParam, "state")
	if err != nil {
		return nil, err
	}

	var sensitiveExprs []string
	for _, a := range allAttrs {
		if a.Sensitive && a.Schema.Type == "string" {
			sensitiveExprs = append(sensitiveExprs, fmt.Sprintf("m.%s.ValueString()", a.GoField))
		}
	}

	typeParams := fmt.Sprintf("[%s, openapi.%s, openapi.%s, %s, %s, openapi.%s, %s]",
		cfg.ModelName, oapiGoName(createReqName), oapiGoName(createRespName),
		updateReqType, updateRespType, oapiGoName(readRespName), listItemType)

	fmt.Fprintf(&b, "func (r *%s) runtime() *crudResource%s {\n", cfg.TypeName, typeParams)
	fmt.Fprintf(&b, "\treturn &crudResource%s{\n", typeParams)
	b.WriteString("\t\tconfigured: r.configured,\n")
	fmt.Fprintf(&b, "\t\tspec: crudSpec%s{\n", typeParams)
	fmt.Fprintf(&b, "\t\t\tTypeSuffix: %q,\n", "_"+cfg.Name)
	fmt.Fprintf(&b, "\t\t\tDisplayName: %q,\n", cfg.DisplayName)
	if cfg.ProjectScoped {
		b.WriteString("\t\t\tProjectScoped: true,\n")
	}
	fmt.Fprintf(&b, "\t\t\tGetID: func(m %s) types.String { return m.ID },\n", cfg.ModelName)
	fmt.Fprintf(&b, "\t\t\tSetID: func(m *%s, id string) { m.ID = types.StringValue(id) },\n", cfg.ModelName)
	if projAttr, ok := paramByName["project_id"]; ok {
		fmt.Fprintf(&b, "\t\t\tGetProjectID: func(m %s) string { return m.%s.ValueString() },\n", cfg.ModelName, projAttr.GoField)
		fmt.Fprintf(&b, "\t\t\tSetProjectID: func(m *%s, id string) { m.%s = types.StringValue(id) },\n", cfg.ModelName, projAttr.GoField)
	}
	fmt.Fprintf(&b, "\t\t\tCreateMethod: %s,\n", createHTTP)
	fmt.Fprintf(&b, "\t\t\tCreateRoute: %q,\n", "/api"+cfg.Create.Path)
	fmt.Fprintf(&b, "\t\t\tCreateStatuses: []int{%d, %d},\n", createStatus, http.StatusOK)
	fmt.Fprintf(&b, "\t\t\tReadMethod: %s,\n", readHTTP)
	fmt.Fprintf(&b, "\t\t\tReadRoute: %q,\n", "/api"+cfg.Read.Path)
	fmt.Fprintf(&b, "\t\t\tReadStatus: %d,\n", readStatus)
	if updateOp != nil {
		fmt.Fprintf(&b, "\t\t\tUpdateMethod: %s,\n", updateHTTP)
		fmt.Fprintf(&b, "\t\t\tUpdateRoute: %q,\n", "/api"+cfg.Update.Path)
		fmt.Fprintf(&b, "\t\t\tUpdateStatus: %d,\n", updateStatus)
	}
	fmt.Fprintf(&b, "\t\t\tDeleteMethod: %s,\n", deleteHTTP)
	fmt.Fprintf(&b, "\t\t\tDeleteRoute: %q,\n", "/api"+cfg.Delete.Path)
	fmt.Fprintf(&b, "\t\t\tDeleteStatuses: []int{%s},\n", formatInts(deleteStatuses))
	if cfg.FollowUpReadAfterCreate {
		b.WriteString("\t\t\tFollowUpReadAfterCreate: true,\n")
	}
	if cfg.FollowUpReadAfterUpdate {
		b.WriteString("\t\t\tFollowUpReadAfterUpdate: true,\n")
	}
	if cfg.Import.Noun != "" {
		fmt.Fprintf(&b, "\t\t\tImportNoun: %q,\n", cfg.Import.Noun)
	}
	if cfg.Import.ExampleResource != "" {
		fmt.Fprintf(&b, "\t\t\tImportExampleResource: %q,\n", cfg.Import.ExampleResource)
	}
	if cfg.Import.ExampleID != "" {
		fmt.Fprintf(&b, "\t\t\tImportExampleID: %q,\n", cfg.Import.ExampleID)
	}
	if cfg.Import.DuplicateWarning != "" {
		fmt.Fprintf(&b, "\t\t\tImportDuplicateWarning: %q,\n", cfg.Import.DuplicateWarning)
	}
	if len(sensitiveExprs) > 0 {
		fmt.Fprintf(&b, "\t\t\tRedact: func(m %s) []string { return []string{%s} },\n", cfg.ModelName, strings.Join(sensitiveExprs, ", "))
	}
	if cfg.HooksVar != "" {
		fmt.Fprintf(&b, "\t\t\tHooks: %s,\n", cfg.HooksVar)
	}

	b.WriteString("\t\t\tSchema: func() schema.Schema {\n")
	b.WriteString("\t\t\t\treturn schema.Schema{\n")
	fmt.Fprintf(&b, "\t\t\t\t\tMarkdownDescription: %q,\n", cfg.Description)
	b.WriteString("\t\t\t\t\tAttributes: map[string]schema.Attribute{\n")
	b.WriteString("\t\t\t\t\t\t\"id\": schema.StringAttribute{\n")
	b.WriteString("\t\t\t\t\t\t\tComputed: true,\n")
	fmt.Fprintf(&b, "\t\t\t\t\t\t\tMarkdownDescription: %q,\n", idDesc)
	b.WriteString("\t\t\t\t\t\t\tPlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},\n")
	b.WriteString("\t\t\t\t\t\t},\n")
	for _, a := range allAttrs {
		if err := emitResourceSchemaAttr(&b, reg, "\t\t\t\t\t\t", a); err != nil {
			return nil, err
		}
	}
	b.WriteString("\t\t\t\t\t},\n\t\t\t\t}\n\t\t\t},\n")

	ecCtx := "_ context.Context"
	if strings.Contains(createPrep.String(), "ctx") {
		ecCtx = "ctx context.Context"
	}
	fmt.Fprintf(&b, "\t\t\tExpandCreate: func(%s, plan %s, diags *diag.Diagnostics) (openapi.%s, bool) {\n", ecCtx, cfg.ModelName, oapiGoName(createReqName))
	var createBoolAttrs []attrPlan
	for _, a := range bodyAttrs {
		if a.HasWrite {
			createBoolAttrs = append(createBoolAttrs, a)
		}
	}
	emitRequiredBoolGuardsReturn(&b, "plan", "diags", oapiGoName(createReqName), createBoolAttrs)
	b.Write(createPrep.Bytes())
	if len(createFields) == 0 {
		fmt.Fprintf(&b, "\t\t\t\treturn openapi.%s{}, true\n\t\t\t},\n", oapiGoName(createReqName))
	} else {
		fmt.Fprintf(&b, "\t\t\t\treturn openapi.%s{\n\t\t\t\t\t%s,\n\t\t\t\t}, true\n\t\t\t},\n",
			oapiGoName(createReqName), strings.Join(createFields, ",\n\t\t\t\t\t"))
	}

	fmt.Fprintf(&b, "\t\t\tCreate: func(ctx context.Context, c *logclient.APIClient, plan %s, body openapi.%s) (*http.Response, error) {\n",
		cfg.ModelName, oapiGoName(createReqName))
	b.Write(createPathBuf.Bytes())
	fmt.Fprintf(&b, "\t\t\t\treturn c.OpenAPI().%s(%s)\n\t\t\t},\n", oapiGoName(createOp.OperationID), strings.Join(createArgs, ", "))

	var fcBody bytes.Buffer
	if idExpr, err := crudIDAssignExpr(spec, createRespName, createRespSchema); err != nil {
		return nil, err
	} else {
		fmt.Fprintf(&fcBody, "\t\t\t\tmodel.ID = %s\n", idExpr)
	}
	for _, a := range paramAttrs {
		if a.HasCreateResp && a.CreateRespSchema.Type == "string" && !a.CreateRespSchema.Nullable && a.CreateRespRequired {
			fmt.Fprintf(&fcBody, "\t\t\t\tmodel.%s = stringOr(out.%s, prior.%s)\n", a.GoField, oapiGoName(a.ReadField), a.GoField)
		}
	}
	for _, a := range bodyAttrs {
		switch {
		case a.HasCreateResp:
			expr, err := emitFlattenExpr(reg, "out."+oapiGoName(a.ReadField), a, a.CreateRespSchema, a.CreateRespRequired)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&fcBody, "\t\t\t\tmodel.%s = %s\n", a.GoField, expr)
		case a.Computed && !a.HasWrite && !a.HasUpdateWrite:
			nullExpr, err := nullValueExprForAttr(a)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&fcBody, "\t\t\t\tmodel.%s = %s\n", a.GoField, nullExpr)
		}
	}
	fcCtx := "_ context.Context"
	if strings.Contains(fcBody.String(), "ctx") {
		fcCtx = "ctx context.Context"
	}
	fcDiags := "_ *diag.Diagnostics"
	if strings.Contains(fcBody.String(), "diags") {
		fcDiags = "diags *diag.Diagnostics"
	}
	fmt.Fprintf(&b, "\t\t\tFlattenCreate: func(%s, out *openapi.%s, model *%s, prior %s, %s) {\n",
		fcCtx, oapiGoName(createRespName), cfg.ModelName, cfg.ModelName, fcDiags)
	b.Write(fcBody.Bytes())
	b.WriteString("\t\t\t},\n")

	fmt.Fprintf(&b, "\t\t\tRead: func(ctx context.Context, c *logclient.APIClient, state %s) (*http.Response, error) {\n", cfg.ModelName)
	b.Write(readPathBuf.Bytes())
	fmt.Fprintf(&b, "\t\t\t\treturn c.OpenAPI().%s(%s)\n\t\t\t},\n", oapiGoName(readOp.OperationID), strings.Join(readArgs, ", "))

	fmt.Fprintf(&b, "\t\t\tFlattenRead: %s,\n", flattenReadFunc)

	if updateOp != nil {
		euCtx := "_ context.Context"
		if strings.Contains(updatePrep.String(), "ctx") {
			euCtx = "ctx context.Context"
		}
		fmt.Fprintf(&b, "\t\t\tExpandUpdate: func(%s, plan, _ %s, diags *diag.Diagnostics) (openapi.%s, bool) {\n",
			euCtx, cfg.ModelName, oapiGoName(updateReqName))
		var updateBoolAttrs []attrPlan
		for _, a := range bodyAttrs {
			if a.HasUpdateWrite {
				upAttr := a
				upAttr.Schema = a.UpdateSchema
				upAttr.Required = a.UpdateRequired
				updateBoolAttrs = append(updateBoolAttrs, upAttr)
			}
		}
		emitRequiredBoolGuardsReturn(&b, "plan", "diags", oapiGoName(updateReqName), updateBoolAttrs)
		b.Write(updatePrep.Bytes())
		if len(updateFields) == 0 {
			fmt.Fprintf(&b, "\t\t\t\treturn openapi.%s{}, true\n\t\t\t},\n", oapiGoName(updateReqName))
		} else {
			fmt.Fprintf(&b, "\t\t\t\treturn openapi.%s{\n\t\t\t\t\t%s,\n\t\t\t\t}, true\n\t\t\t},\n",
				oapiGoName(updateReqName), strings.Join(updateFields, ",\n\t\t\t\t\t"))
		}

		fmt.Fprintf(&b, "\t\t\tUpdate: func(ctx context.Context, c *logclient.APIClient, _, state %s, body openapi.%s) (*http.Response, error) {\n",
			cfg.ModelName, oapiGoName(updateReqName))
		b.Write(updatePathBuf.Bytes())
		fmt.Fprintf(&b, "\t\t\t\treturn c.OpenAPI().%s(%s)\n\t\t\t},\n", oapiGoName(updateOp.OperationID), strings.Join(updateArgs, ", "))

		var fuBody bytes.Buffer
		if _, ok := updateRespSchema.Properties["id"]; ok {
			idExpr, err := crudIDAssignExpr(spec, updateRespName, updateRespSchema)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&fuBody, "\t\t\t\tmodel.ID = %s\n", idExpr)
		} else {
			fuBody.WriteString("\t\t\t\tmodel.ID = prior.ID\n")
		}
		for _, a := range paramAttrs {
			if a.HasUpdateResp && a.UpdateRespSchema.Type == "string" && !a.UpdateRespSchema.Nullable && a.UpdateRespRequired {
				fmt.Fprintf(&fuBody, "\t\t\t\tmodel.%s = stringOr(out.%s, prior.%s)\n", a.GoField, oapiGoName(a.ReadField), a.GoField)
			} else {
				fmt.Fprintf(&fuBody, "\t\t\t\tmodel.%s = prior.%s\n", a.GoField, a.GoField)
			}
		}
		for _, a := range bodyAttrs {
			switch {
			case a.OneTimeSecret:
				fmt.Fprintf(&fuBody, "\t\t\t\tmodel.%s = prior.%s\n", a.GoField, a.GoField)
			case a.HasUpdateResp:
				expr, err := emitFlattenExpr(reg, "out."+oapiGoName(a.ReadField), a, a.UpdateRespSchema, a.UpdateRespRequired)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&fuBody, "\t\t\t\tmodel.%s = %s\n", a.GoField, expr)
			case a.Computed && !a.HasWrite && !a.HasUpdateWrite:
				fmt.Fprintf(&fuBody, "\t\t\t\tmodel.%s = prior.%s\n", a.GoField, a.GoField)
			}
		}
		fuCtx := "_ context.Context"
		if strings.Contains(fuBody.String(), "ctx") {
			fuCtx = "ctx context.Context"
		}
		fuDiags := "_ *diag.Diagnostics"
		if strings.Contains(fuBody.String(), "diags") {
			fuDiags = "diags *diag.Diagnostics"
		}
		fmt.Fprintf(&b, "\t\t\tFlattenUpdate: func(%s, out *openapi.%s, model *%s, prior %s, %s) {\n",
			fuCtx, oapiGoName(updateRespName), cfg.ModelName, cfg.ModelName, fuDiags)
		b.Write(fuBody.Bytes())
		b.WriteString("\t\t\t},\n")
	}

	fmt.Fprintf(&b, "\t\t\tDelete: func(ctx context.Context, c *logclient.APIClient, state %s) (*http.Response, error) {\n", cfg.ModelName)
	b.Write(deletePathBuf.Bytes())
	fmt.Fprintf(&b, "\t\t\t\treturn c.OpenAPI().%s(%s)\n\t\t\t},\n", oapiGoName(deleteOp.OperationID), strings.Join(deleteArgs, ", "))

	if listOp != nil {
		listHTTP, err := httpMethodConst(cfg.List.Method)
		if err != nil {
			return nil, err
		}
		listMethodName := oapiGoName(listOp.OperationID)
		listCallArgs := []string{"ctx"}
		if cfg.ProjectScoped {
			listCallArgs = append(listCallArgs, "projectID")
		}
		if listHasQuery {
			if cfg.ListNameQueryParam && !cfg.ProjectScoped {
				listCallArgs = append(listCallArgs, "params")
			} else {
				listCallArgs = append(listCallArgs, "nil")
			}
		}
		if cfg.ProjectScoped && listHasCursor && listWrapperName != "" {
			fmt.Fprintf(&b, "\t\t\tList: func(ctx context.Context, c *logclient.APIClient, projectID string) ([]%s, error) {\n", listItemType)
			fmt.Fprintf(&b, "\t\t\t\tvar all []%s\n", listItemType)
			b.WriteString("\t\t\t\tlimit := int64(100)\n")
			b.WriteString("\t\t\t\tvar cursor *string\n")
			b.WriteString("\t\t\t\tfor {\n")
			fmt.Fprintf(&b, "\t\t\t\t\tparams := &openapi.%sParams{Limit: &limit, Cursor: cursor}\n", listMethodName)
			fmt.Fprintf(&b, "\t\t\t\t\trawResp, err := c.OpenAPI().%s(ctx, projectID, params)\n", listMethodName)
			fmt.Fprintf(&b, "\t\t\t\t\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](ctx, %s, %q, rawResp, err, %d)\n",
				oapiGoName(listWrapperName), listHTTP, "/api"+cfg.List.Path, listStatus)
			b.WriteString("\t\t\t\t\tif err != nil {\n\t\t\t\t\t\treturn nil, err\n\t\t\t\t\t}\n")
			fmt.Fprintf(&b, "\t\t\t\t\tall = append(all, out.%s...)\n", oapiGoName(cfg.ListItemsField))
			b.WriteString("\t\t\t\t\tnext, err := out.NextCursor.Get()\n")
			b.WriteString("\t\t\t\t\tif err != nil || next == \"\" {\n\t\t\t\t\t\tbreak\n\t\t\t\t\t}\n")
			b.WriteString("\t\t\t\t\tcursor = &next\n")
			b.WriteString("\t\t\t\t}\n")
			b.WriteString("\t\t\t\treturn all, nil\n\t\t\t},\n")
		} else {
			paramName := "projectID"
			if !cfg.ProjectScoped {
				paramName = "name"
			}
			fmt.Fprintf(&b, "\t\t\tList: func(ctx context.Context, c *logclient.APIClient, %s string) ([]%s, error) {\n", paramName, listItemType)
			if !cfg.ProjectScoped && (!listHasQuery || !cfg.ListNameQueryParam) {
				b.WriteString("\t\t\t\t_ = name\n")
			}
			if listHasQuery && cfg.ListNameQueryParam && !cfg.ProjectScoped {
				b.WriteString("\t\t\t\tlimit := int64(1)\n")
				fmt.Fprintf(&b, "\t\t\t\tparams := &openapi.%sParams{Name: &name, Limit: &limit}\n", listMethodName)
			}
			fmt.Fprintf(&b, "\t\t\t\trawResp, err := c.OpenAPI().%s(%s)\n", listMethodName, strings.Join(listCallArgs, ", "))
			if listWrapperName != "" {
				fmt.Fprintf(&b, "\t\t\t\tout, err := logclient.DecodeOpenAPIResponse[openapi.%s](ctx, %s, %q, rawResp, err, %d)\n",
					oapiGoName(listWrapperName), listHTTP, "/api"+cfg.List.Path, listStatus)
				b.WriteString("\t\t\t\tif err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n")
				fmt.Fprintf(&b, "\t\t\t\treturn out.%s, nil\n\t\t\t},\n", oapiGoName(cfg.ListItemsField))
			} else {
				fmt.Fprintf(&b, "\t\t\t\titems, err := logclient.DecodeOpenAPIResponse[[]%s](ctx, %s, %q, rawResp, err, %d)\n",
					listItemType, listHTTP, "/api"+cfg.List.Path, listStatus)
				b.WriteString("\t\t\t\tif err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n")
				b.WriteString("\t\t\t\treturn *items, nil\n\t\t\t},\n")
			}
		}
		nameField := cfg.ListNameField
		if nameField == "" {
			nameField = "name"
		}
		fmt.Fprintf(&b, "\t\t\tListItemKeys: func(item *%s) (string, string) {\n\t\t\t\treturn item.Id, item.%s\n\t\t\t},\n",
			listItemType, oapiGoName(nameField))
	}

	b.WriteString("\t\t},\n\t}\n}\n\n")
	emitGeneratedHelpers(&b, reg)

	var out bytes.Buffer
	writeHeader(&out)
	writeImports(&out, stdlib, thirdParty)
	out.Write(b.Bytes())

	return formatGoFile(out.Bytes())
}

func resolveCRUDIDParam(explicit string, createOp, readOp *Operation) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	createParams := map[string]bool{}
	for _, p := range createOp.Parameters {
		if p.In == "path" {
			createParams[p.Name] = true
		}
	}
	var candidates []string
	for _, p := range readOp.Parameters {
		if p.In == "path" && !createParams[p.Name] {
			candidates = append(candidates, p.Name)
		}
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	return "", fmt.Errorf("cannot auto-detect id_param from read operation %q (candidates: %v); set id_param explicitly", readOp.OperationID, candidates)
}

func hasPathParam(op *Operation, name string) bool {
	for _, p := range op.Parameters {
		if p.In == "path" && p.Name == name {
			return true
		}
	}
	return false
}

func crudDeleteStatuses(op *Operation) []int {
	var statuses []int
	if _, ok := op.Responses["204"]; ok {
		statuses = append(statuses, http.StatusNoContent)
	}
	if _, ok := op.Responses["200"]; ok {
		statuses = append(statuses, http.StatusOK)
	}
	if len(statuses) == 0 {
		return []int{http.StatusNoContent, http.StatusOK}
	}
	return statuses
}

func resolveListItemType(spec *OpenAPISpec, op *Operation, itemsField string) (status int, wrapperName string, wrapperSchema *Schema, itemName string, err error) {
	status, respName, respSchema, err := spec.successResponseSchema(op)
	if err != nil {
		return 0, "", nil, "", err
	}
	if itemsField != "" {
		if respName == "" {
			return 0, "", nil, "", fmt.Errorf("list_items_field %q requires a named object response schema", itemsField)
		}
		prop, ok := respSchema.Properties[itemsField]
		if !ok {
			return 0, "", nil, "", fmt.Errorf("list_items_field %q not found in response schema %q", itemsField, respName)
		}
		if prop.Items == nil || prop.Items.Ref == "" {
			return 0, "", nil, "", fmt.Errorf("list_items_field %q in %q must be an array of $ref objects", itemsField, respName)
		}
		itemName, _, err = spec.lookupSchema(prop.Items.Ref)
		return status, respName, respSchema, itemName, err
	}
	if schemaTypeString(respSchema.Type) != "array" || respSchema.Items == nil || respSchema.Items.Ref == "" {
		return 0, "", nil, "", fmt.Errorf("list response must be an array of $ref objects (or set list_items_field)")
	}
	itemName, _, err = spec.lookupSchema(respSchema.Items.Ref)
	return status, "", nil, itemName, err
}

func orderedPathParams(apiPath string, op *Operation) []Parameter {
	var params []Parameter
	for _, p := range op.Parameters {
		if p.In == "path" {
			params = append(params, p)
		}
	}
	sort.SliceStable(params, func(i, j int) bool {
		pi := strings.Index(apiPath, "{"+params[i].Name+"}")
		pj := strings.Index(apiPath, "{"+params[j].Name+"}")
		if pi < 0 || pj < 0 {
			return i < j
		}
		return pi < pj
	})
	return params
}

func emitCRUDPathArgs(b *bytes.Buffer, apiPath string, op *Operation, paramByName map[string]attrPlan, idParam, modelVar string) ([]string, error) {
	args := []string{"ctx"}
	for _, p := range orderedPathParams(apiPath, op) {
		if p.Name == idParam {
			varName := oapiVarName(p.Name)
			fmt.Fprintf(b, "\t\t\t\t%s := %s.ID.ValueString()\n", varName, modelVar)
			args = append(args, varName)
			continue
		}
		a, ok := paramByName[p.Name]
		if !ok {
			return nil, fmt.Errorf("operation %q path parameter %q not mapped to an attribute", op.OperationID, p.Name)
		}
		varName := oapiVarName(a.Name)
		fmt.Fprintf(b, "\t\t\t\t%s := %s.%s.ValueString()\n", varName, modelVar, a.GoField)
		args = append(args, varName)
	}
	return args, nil
}

func crudIDAssignExpr(spec *OpenAPISpec, respName string, respSchema *Schema) (string, error) {
	idProp, ok := respSchema.Properties["id"]
	if !ok {
		return "", fmt.Errorf("response schema %q is missing required \"id\" property", respName)
	}
	rs, err := spec.resolvePropertySchema(respName, "id", idProp)
	if err != nil {
		return "", fmt.Errorf("resolve %s.id: %w", respName, err)
	}
	return readAssignExprWithSchema(rs, "id", "id", isRequired(respSchema, "id"))
}

func formatInts(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = fmt.Sprintf("%d", n)
	}
	return strings.Join(parts, ", ")
}
