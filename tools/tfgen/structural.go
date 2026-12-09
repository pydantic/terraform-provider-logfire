// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type unionVariantPlan struct {
	Key           string
	AttrName      string
	GoField       string
	ModelName     string
	ObjectTypeVar string
	RefName       string
	ConstField    string
	ConstGoType   string
	Children      []attrPlan
}

type generatedModel struct {
	Name          string
	ObjectTypeVar string
	Fields        []modelFieldSpec
}

type modelFieldSpec struct {
	GoField    string
	GoType     string
	TFSDKTag   string
	TFTypeExpr string
}

type structRegistry struct {
	prefix      string
	stdlib      *[]string
	thirdParty  *[]string
	models      []generatedModel
	seenModels  map[string]bool
	helpers     []string
	seenHelpers map[string]bool
}

func newStructRegistry(prefix string, stdlib, thirdParty *[]string) *structRegistry {
	return &structRegistry{
		prefix:      prefix,
		stdlib:      stdlib,
		thirdParty:  thirdParty,
		seenModels:  map[string]bool{},
		seenHelpers: map[string]bool{},
	}
}

func (r *structRegistry) addModel(m generatedModel) {
	if r.seenModels[m.Name] {
		return
	}
	r.seenModels[m.Name] = true
	r.models = append(r.models, m)
}

func applyAttrConfigOverrides(rs *ResolvedSchema, ac AttributeConfig) {
	if ac.Description != "" {
		rs.Description = ac.Description
	}
	if ac.Default != nil {
		rs.Default = ac.Default
		rs.HasDefault = true
	}
	if ac.MinLength != nil {
		rs.MinLength = ac.MinLength
	}
	if ac.MaxLength != nil {
		rs.MaxLength = ac.MaxLength
	}
	if ac.Pattern != "" {
		rs.Pattern = ac.Pattern
	}
}

func resolveCollectionKind(rs ResolvedSchema, ac AttributeConfig) string {
	if ac.CollectionKind != "" {
		return ac.CollectionKind
	}
	if rs.UniqueItems {
		return "set"
	}
	return "list"
}

func populateStructuralPlan(
	reg *structRegistry,
	parentPrefix string,
	ap *attrPlan,
	ac AttributeConfig,
	readSchema *ResolvedSchema,
	createRespSchema *ResolvedSchema,
	updateSchema *ResolvedSchema,
	updateRespSchema *ResolvedSchema,
) error {
	ap.UniqueValues = ac.UniqueValues
	ap.CustomValidator = ac.CustomValidator
	ap.PatternMessage = ac.PatternMessage
	applyAttrConfigOverrides(&ap.Schema, ac)
	if ap.Description == "" {
		ap.Description = ap.Schema.Description
	}

	switch ap.Schema.Kind {
	case "", "scalar":
		ap.Schema.Kind = "scalar"
		return nil
	case "json", "json_any", "json_any_list":
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"`)
		return nil
	case "scalar_list":
		ap.CollectionKind = resolveCollectionKind(ap.Schema, ac)
		return nil
	case "scalar_map":
		return nil
	case "object":
		modelName := ac.ModelName
		if modelName == "" {
			modelName = parentPrefix + ap.GoField + "Model"
		}
		ap.ChildModelName = modelName
		ap.ChildObjectTypeVar = lowerFirst(modelName) + "Type"
		var rObj, cObj, uObj, urObj *ResolvedSchema
		if readSchema != nil && readSchema.Kind == "object" {
			rObj = readSchema
		}
		if createRespSchema != nil && createRespSchema.Kind == "object" {
			cObj = createRespSchema
		}
		if updateSchema != nil && updateSchema.Kind == "object" {
			uObj = updateSchema
		}
		if updateRespSchema != nil && updateRespSchema.Kind == "object" {
			urObj = updateRespSchema
		}
		children, err := buildObjectChildren(reg, modelName, ap.Schema, rObj, cObj, uObj, urObj, ac.Attributes, ac.Order)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", ap.Name, err)
		}
		ap.Children = children
		registerObjectModel(reg, modelName, ap.ChildObjectTypeVar, children)
		return nil
	case "object_list":
		ap.CollectionKind = resolveCollectionKind(ap.Schema, ac)
		if ap.Schema.Items == nil {
			return fmt.Errorf("attribute %q: object_list missing items schema", ap.Name)
		}
		item := *ap.Schema.Items
		modelName := ac.ModelName
		if modelName == "" {
			modelName = parentPrefix + singularizeField(ap.GoField) + "Model"
		}
		ap.ChildModelName = modelName
		ap.ChildObjectTypeVar = lowerFirst(modelName) + "Type"
		if item.Kind == "discriminated_union" {
			variants, err := buildUnionVariants(reg, modelName, item, ac.Attributes)
			if err != nil {
				return fmt.Errorf("attribute %q union items: %w", ap.Name, err)
			}
			ap.UnionVariants = variants
			registerUnionModel(reg, modelName, ap.ChildObjectTypeVar, variants)
			return nil
		}
		var rItem, cItem, uItem, urItem *ResolvedSchema
		if readSchema != nil && readSchema.Items != nil {
			rItem = readSchema.Items
		}
		if createRespSchema != nil && createRespSchema.Items != nil {
			cItem = createRespSchema.Items
		}
		if updateSchema != nil && updateSchema.Items != nil {
			uItem = updateSchema.Items
		}
		if updateRespSchema != nil && updateRespSchema.Items != nil {
			urItem = updateRespSchema.Items
		}
		children, err := buildObjectChildren(reg, modelName, item, rItem, cItem, uItem, urItem, ac.Attributes, ac.Order)
		if err != nil {
			return fmt.Errorf("attribute %q items: %w", ap.Name, err)
		}
		ap.Children = children
		registerObjectModel(reg, modelName, ap.ChildObjectTypeVar, children)
		return nil
	case "discriminated_union":
		modelName := ac.ModelName
		if modelName == "" {
			modelName = parentPrefix + ap.GoField + "Model"
		}
		ap.ChildModelName = modelName
		ap.ChildObjectTypeVar = lowerFirst(modelName) + "Type"
		variants, err := buildUnionVariants(reg, modelName, ap.Schema, ac.Attributes)
		if err != nil {
			return fmt.Errorf("attribute %q union: %w", ap.Name, err)
		}
		ap.UnionVariants = variants
		registerUnionModel(reg, modelName, ap.ChildObjectTypeVar, variants)
		return nil
	default:
		return fmt.Errorf("attribute %q: unsupported schema kind %q", ap.Name, ap.Schema.Kind)
	}
}

func buildObjectChildren(
	reg *structRegistry,
	parentModelName string,
	primary ResolvedSchema,
	readObj *ResolvedSchema,
	createRespObj *ResolvedSchema,
	updateObj *ResolvedSchema,
	updateRespObj *ResolvedSchema,
	attrCfgs map[string]AttributeConfig,
	explicitOrder []string,
) ([]attrPlan, error) {
	writeClaimed, readClaimed := claimedWireFields(attrCfgs)
	var available []string
	seen := map[string]bool{}
	for _, k := range primary.ObjectPropOrder {
		if writeClaimed[k] || readClaimed[k] {
			continue
		}
		if !seen[k] {
			seen[k] = true
			available = append(available, k)
		}
	}
	order := orderedKeys(explicitOrder, attrCfgs, available)
	var children []attrPlan
	for _, name := range order {
		ac := attrCfgs[name]
		goField := ac.GoField
		if goField == "" {
			goField = defaultModelFieldName(name)
		}
		writeField := ac.WriteField
		if writeField == "" {
			writeField = name
		}
		readField := ac.ReadField
		if readField == "" {
			readField = name
		}
		prop, ok := primary.ObjectProps[writeField]
		if !ok {
			prop, ok = primary.ObjectProps[readField]
		}
		if !ok {
			return nil, fmt.Errorf("nested attribute %q (write_field %q / read_field %q) not found in object schema %q", name, writeField, readField, primary.RefName)
		}
		child := attrPlan{
			Name:        name,
			GoField:     goField,
			ReadField:   readField,
			WriteField:  writeField,
			Schema:      prop,
			HasWrite:    true,
			ClearOnNull: ac.ClearOnNull,
			Description: ac.Description,
			Validator:   ac.Validator,
		}
		applyAttrConfigOverrides(&child.Schema, ac)
		if child.Description == "" {
			child.Description = child.Schema.Description
		}
		reqd := slices.Contains(primary.ObjectRequired, writeField) && !child.Schema.Nullable && !child.Schema.HasDefault
		child.Required = reqd
		child.Optional = !reqd
		child.Computed = !reqd && child.Schema.HasDefault
		child.Sensitive = isSensitiveAttr(name, ac, child.Schema)

		var rSub, cSub, uSub, urSub *ResolvedSchema
		if readObj != nil {
			if rp, ok := readObj.ObjectProps[readField]; ok {
				child.HasRead = true
				child.ReadSchema = rp
				child.ReadRequired = slices.Contains(readObj.ObjectRequired, readField)
				rSub = &rp
			}
		} else {
			child.HasRead = true
			child.ReadSchema = prop
			child.ReadRequired = slices.Contains(primary.ObjectRequired, readField)
			rSub = &prop
		}
		if createRespObj != nil {
			if cp, ok := createRespObj.ObjectProps[readField]; ok {
				child.HasCreateResp = true
				child.CreateRespSchema = cp
				child.CreateRespRequired = slices.Contains(createRespObj.ObjectRequired, readField)
				cSub = &cp
			}
		}
		if updateObj != nil {
			if up, ok := updateObj.ObjectProps[writeField]; ok {
				child.HasUpdateWrite = true
				child.UpdateSchema = up
				child.UpdateRequired = slices.Contains(updateObj.ObjectRequired, writeField) && !up.Nullable
				uSub = &up
			}
		}
		if updateRespObj != nil {
			if urp, ok := updateRespObj.ObjectProps[readField]; ok {
				child.HasUpdateResp = true
				child.UpdateRespSchema = urp
				child.UpdateRespRequired = slices.Contains(updateRespObj.ObjectRequired, readField)
				urSub = &urp
			}
		}

		if err := populateStructuralPlan(reg, parentModelName, &child, ac, rSub, cSub, uSub, urSub); err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	return children, nil
}

func buildUnionVariants(
	reg *structRegistry,
	unionModelName string,
	unionSchema ResolvedSchema,
	attrCfgs map[string]AttributeConfig,
) ([]unionVariantPlan, error) {
	var out []unionVariantPlan
	for _, v := range unionSchema.UnionVariants {
		attrName := strings.ReplaceAll(v.Key, "-", "_")
		ac := attrCfgs[attrName]
		goField := ac.GoField
		if goField == "" {
			goField = defaultModelFieldName(attrName)
		}
		vModelName := ac.ModelName
		if vModelName == "" {
			vModelName = unionModelName + goField
		}
		vObjType := lowerFirst(vModelName) + "Type"
		// Strip the discriminator field from the variant's Terraform schema.
		filtered := v.Schema
		filtered.ObjectProps = make(map[string]ResolvedSchema, len(v.Schema.ObjectProps))
		filtered.ObjectPropOrder = nil
		filtered.ObjectRequired = nil
		for _, k := range v.Schema.ObjectPropOrder {
			if k == v.ConstField {
				continue
			}
			filtered.ObjectProps[k] = v.Schema.ObjectProps[k]
			filtered.ObjectPropOrder = append(filtered.ObjectPropOrder, k)
		}
		for _, k := range v.Schema.ObjectRequired {
			if k != v.ConstField {
				filtered.ObjectRequired = append(filtered.ObjectRequired, k)
			}
		}
		children, err := buildObjectChildren(reg, vModelName, filtered, &filtered, &filtered, &filtered, &filtered, ac.Attributes, ac.Order)
		if err != nil {
			return nil, fmt.Errorf("variant %q: %w", v.Key, err)
		}
		constGoType := ""
		if discProp, ok := v.Schema.ObjectProps[v.ConstField]; ok && len(discProp.Enum) > 0 {
			if discProp.RefName != "" {
				constGoType = "openapi." + oapiGoName(discProp.RefName)
			} else {
				constGoType = "openapi." + oapiGoName(v.RefName) + oapiGoName(v.ConstField)
			}
		}
		registerObjectModel(reg, vModelName, vObjType, children)
		out = append(out, unionVariantPlan{
			Key:           v.Key,
			AttrName:      attrName,
			GoField:       goField,
			ModelName:     vModelName,
			ObjectTypeVar: vObjType,
			RefName:       v.RefName,
			ConstField:    v.ConstField,
			ConstGoType:   constGoType,
			Children:      children,
		})
	}
	return out, nil
}

func registerObjectModel(reg *structRegistry, name, objTypeVar string, children []attrPlan) {
	var fields []modelFieldSpec
	for _, c := range children {
		goT, err := attrGoType(c)
		if err != nil {
			continue
		}
		tfT, err := attrTFTypeExpr(c)
		if err != nil {
			continue
		}
		fields = append(fields, modelFieldSpec{
			GoField:    c.GoField,
			GoType:     goT,
			TFSDKTag:   c.Name,
			TFTypeExpr: tfT,
		})
	}
	reg.addModel(generatedModel{Name: name, ObjectTypeVar: objTypeVar, Fields: fields})
}

func registerUnionModel(reg *structRegistry, name, objTypeVar string, variants []unionVariantPlan) {
	var fields []modelFieldSpec
	for _, v := range variants {
		fields = append(fields, modelFieldSpec{
			GoField:    v.GoField,
			GoType:     "*" + v.ModelName,
			TFSDKTag:   v.AttrName,
			TFTypeExpr: v.ObjectTypeVar,
		})
	}
	reg.addModel(generatedModel{Name: name, ObjectTypeVar: objTypeVar, Fields: fields})
}

func emitGeneratedModels(b *bytes.Buffer, reg *structRegistry) {
	if len(reg.models) == 0 {
		return
	}
	for _, m := range reg.models {
		fmt.Fprintf(b, "type %s struct {\n", m.Name)
		for _, f := range m.Fields {
			fmt.Fprintf(b, "\t%s %s `tfsdk:%q`\n", f.GoField, f.GoType, f.TFSDKTag)
		}
		b.WriteString("}\n\n")
		fmt.Fprintf(b, "var %s = types.ObjectType{AttrTypes: map[string]attr.Type{\n", m.ObjectTypeVar)
		for _, f := range m.Fields {
			fmt.Fprintf(b, "\t%q: %s,\n", f.TFSDKTag, f.TFTypeExpr)
		}
		b.WriteString("}}\n\n")
	}
}

func emitGeneratedHelpers(b *bytes.Buffer, reg *structRegistry) {
	for _, h := range reg.helpers {
		b.WriteString(h)
		b.WriteString("\n")
	}
}

func attrGoType(a attrPlan) (string, error) {
	switch a.Schema.Kind {
	case "", "scalar":
		return tfTypeName(a.Schema.Type)
	case "json", "json_any":
		return "jsontypes.Normalized", nil
	case "json_any_list":
		return "types.List", nil
	case "scalar_list", "object_list":
		if a.CollectionKind == "set" {
			return "types.Set", nil
		}
		return "types.List", nil
	case "scalar_map":
		return "types.Map", nil
	case "object", "discriminated_union":
		return "*" + a.ChildModelName, nil
	default:
		return "", fmt.Errorf("unsupported kind %q for attribute %q", a.Schema.Kind, a.Name)
	}
}

func scalarTFTypeExpr(apiType string) (string, error) {
	switch apiType {
	case "string":
		return "types.StringType", nil
	case "integer":
		return "types.Int64Type", nil
	case "number":
		return "types.Float64Type", nil
	case "boolean":
		return "types.BoolType", nil
	default:
		return "", fmt.Errorf("unsupported scalar type %q", apiType)
	}
}

func scalarGoType(sc ResolvedSchema) (string, error) {
	if enumType := sc.enumGoType(); enumType != "" {
		return "openapi." + enumType, nil
	}
	switch sc.Type {
	case "string":
		return "string", nil
	case "integer":
		return "int64", nil
	case "number":
		return "float64", nil
	case "boolean":
		return "bool", nil
	default:
		return "", fmt.Errorf("unsupported scalar Go type %q", sc.Type)
	}
}

func attrTFTypeExpr(a attrPlan) (string, error) {
	switch a.Schema.Kind {
	case "", "scalar":
		return scalarTFTypeExpr(a.Schema.Type)
	case "json", "json_any":
		return "jsontypes.NormalizedType{}", nil
	case "json_any_list":
		return "types.ListType{ElemType: jsontypes.NormalizedType{}}", nil
	case "scalar_list":
		elem, err := scalarTFTypeExpr(a.Schema.Items.Type)
		if err != nil {
			return "", err
		}
		if a.CollectionKind == "set" {
			return fmt.Sprintf("types.SetType{ElemType: %s}", elem), nil
		}
		return fmt.Sprintf("types.ListType{ElemType: %s}", elem), nil
	case "scalar_map":
		elem, err := scalarTFTypeExpr(a.Schema.MapValue.Type)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("types.MapType{ElemType: %s}", elem), nil
	case "object", "discriminated_union":
		return a.ChildObjectTypeVar, nil
	case "object_list":
		if a.CollectionKind == "set" {
			return fmt.Sprintf("types.SetType{ElemType: %s}", a.ChildObjectTypeVar), nil
		}
		return fmt.Sprintf("types.ListType{ElemType: %s}", a.ChildObjectTypeVar), nil
	default:
		return "", fmt.Errorf("unsupported kind %q for attribute %q", a.Schema.Kind, a.Name)
	}
}

func nullValueExprForAttr(a attrPlan) (string, error) {
	switch a.Schema.Kind {
	case "", "scalar":
		return nullValueExpr(a.Schema.Type)
	case "json", "json_any":
		return "jsontypes.NewNormalizedNull()", nil
	case "json_any_list":
		return "types.ListNull(jsontypes.NormalizedType{})", nil
	case "scalar_list":
		elem, err := scalarTFTypeExpr(a.Schema.Items.Type)
		if err != nil {
			return "", err
		}
		if a.CollectionKind == "set" {
			return fmt.Sprintf("types.SetNull(%s)", elem), nil
		}
		return fmt.Sprintf("types.ListNull(%s)", elem), nil
	case "scalar_map":
		elem, err := scalarTFTypeExpr(a.Schema.MapValue.Type)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("types.MapNull(%s)", elem), nil
	case "object", "discriminated_union":
		return "nil", nil
	case "object_list":
		if a.CollectionKind == "set" {
			return fmt.Sprintf("types.SetNull(%s)", a.ChildObjectTypeVar), nil
		}
		return fmt.Sprintf("types.ListNull(%s)", a.ChildObjectTypeVar), nil
	default:
		return "", fmt.Errorf("unsupported kind %q for attribute %q", a.Schema.Kind, a.Name)
	}
}

func collectStructuralImports(reg *structRegistry, attrs []attrPlan) error {
	if len(reg.models) > 0 {
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/attr"`)
	}
	for _, a := range attrs {
		if err := collectAttrImports(reg, a); err != nil {
			return err
		}
	}
	return nil
}

func collectAttrImports(reg *structRegistry, a attrPlan) error {
	switch a.Schema.Kind {
	case "", "scalar":
		if vs := buildValidatorsForAttr(a); vs != nil {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
			if vs.ImportPath != "" {
				addUnique(reg.thirdParty, fmt.Sprintf("%s %q", vs.ImportAlias, vs.ImportPath))
			}
			if vs.NeedsRegexp {
				addUnique(reg.stdlib, `"regexp"`)
			}
		}
		if ds, err := buildResourceDefault(a); err != nil {
			return err
		} else if ds != nil {
			addUnique(reg.thirdParty, fmt.Sprintf("%q", ds.ImportPath))
		}
		if a.Immutable || a.UseState {
			addPlanModifierImport(reg.thirdParty, a.Schema.Type)
		}
	case "json", "json_any":
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"`)
		if a.Immutable || a.UseState {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`)
		}
	case "json_any_list":
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"`)
		if a.Immutable || a.UseState {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"`)
		}
	case "scalar_list":
		if a.Schema.HasDefault && isEmptySliceDefault(a.Schema.Default) && !a.Required {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/attr"`)
			if a.CollectionKind == "set" {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"`)
			} else {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"`)
			}
		}
		if vs := buildCollectionValidators(a, reg); vs != nil {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
		}
		if a.Immutable || a.UseState {
			if a.CollectionKind == "set" {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"`)
			} else {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"`)
			}
		}
	case "scalar_map":
		if a.Schema.HasDefault && isEmptyMapDefault(a.Schema.Default) && !a.Required {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/attr"`)
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"`)
		}
		if a.Immutable || a.UseState {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"`)
		}
	case "object":
		if !a.Required && a.Schema.HasDefault {
			if _, ok := a.Schema.Default.(map[string]any); ok {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/attr"`)
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectdefault"`)
			}
		}
		if a.Immutable || a.UseState {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"`)
		}
		for _, c := range a.Children {
			if err := collectAttrImports(reg, c); err != nil {
				return err
			}
		}
	case "object_list":
		if a.Schema.HasDefault && isEmptySliceDefault(a.Schema.Default) && !a.Required {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/attr"`)
			if a.CollectionKind == "set" {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"`)
			} else {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"`)
			}
		}
		if vs := buildCollectionValidators(a, reg); vs != nil {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
		}
		if a.Immutable || a.UseState {
			if a.CollectionKind == "set" {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"`)
			} else {
				addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"`)
			}
		}
		for _, c := range a.Children {
			if err := collectAttrImports(reg, c); err != nil {
				return err
			}
		}
		if len(a.UnionVariants) > 0 {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"`)
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/path"`)
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
			for _, v := range a.UnionVariants {
				for _, c := range v.Children {
					if err := collectAttrImports(reg, c); err != nil {
						return err
					}
				}
			}
		}
	case "discriminated_union":
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"`)
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/path"`)
		addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/schema/validator"`)
		if a.Immutable || a.UseState {
			addUnique(reg.thirdParty, `"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"`)
		}
		for _, v := range a.UnionVariants {
			for _, c := range v.Children {
				if err := collectAttrImports(reg, c); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func buildValidatorsForAttr(a attrPlan) *validatorSpec {
	vs := buildValidators(a)
	if a.PatternMessage != "" && vs != nil && a.Schema.Type == "string" && a.Schema.Pattern != "" {
		for i, expr := range vs.Exprs {
			oldMsg := strconv.Quote("must match pattern " + a.Schema.Pattern)
			if strings.Contains(expr, oldMsg) {
				vs.Exprs[i] = strings.Replace(expr, oldMsg, strconv.Quote(a.PatternMessage), 1)
			}
		}
	}
	if a.CustomValidator != "" {
		if vs == nil {
			var iface string
			switch a.Schema.Type {
			case "string":
				iface = "[]validator.String"
			case "integer":
				iface = "[]validator.Int64"
			case "number":
				iface = "[]validator.Float64"
			case "boolean":
				iface = "[]validator.Bool"
			}
			if iface != "" {
				vs = &validatorSpec{Iface: iface}
			}
		}
		if vs != nil {
			vs.Exprs = append(vs.Exprs, a.CustomValidator)
		}
	}
	return vs
}

func buildCollectionValidators(a attrPlan, reg *structRegistry) *validatorSpec {
	isSet := a.CollectionKind == "set"
	pkg := "listvalidator"
	imp := `"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"`
	iface := "[]validator.List"
	if isSet {
		pkg = "setvalidator"
		imp = `"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"`
		iface = "[]validator.Set"
	}
	var exprs []string
	usedPkg := false
	if a.Schema.MinItems != nil {
		exprs = append(exprs, fmt.Sprintf("%s.SizeAtLeast(%d)", pkg, *a.Schema.MinItems))
		usedPkg = true
	}
	if a.Schema.MaxItems != nil {
		exprs = append(exprs, fmt.Sprintf("%s.SizeAtMost(%d)", pkg, *a.Schema.MaxItems))
		usedPkg = true
	}
	if !isSet && (a.UniqueValues || a.Schema.UniqueItems) {
		exprs = append(exprs, "listvalidator.UniqueValues()")
		usedPkg = true
	}
	if a.Schema.Kind == "scalar_list" && a.Schema.Items != nil {
		itemPlan := attrPlan{Name: a.Name + "_item", Schema: *a.Schema.Items}
		if ivs := buildValidators(itemPlan); ivs != nil {
			if ivs.ImportPath != "" {
				addUnique(reg.thirdParty, fmt.Sprintf("%s %q", ivs.ImportAlias, ivs.ImportPath))
			}
			if ivs.NeedsRegexp {
				addUnique(reg.stdlib, `"regexp"`)
			}
			switch a.Schema.Items.Type {
			case "string":
				exprs = append(exprs, fmt.Sprintf("%s.ValueStringsAre(%s)", pkg, strings.Join(ivs.Exprs, ", ")))
				usedPkg = true
			case "integer":
				exprs = append(exprs, fmt.Sprintf("%s.ValueInt64sAre(%s)", pkg, strings.Join(ivs.Exprs, ", ")))
				usedPkg = true
			case "number":
				exprs = append(exprs, fmt.Sprintf("%s.ValueFloat64sAre(%s)", pkg, strings.Join(ivs.Exprs, ", ")))
				usedPkg = true
			}
		}
	}
	if a.CustomValidator != "" {
		exprs = append(exprs, a.CustomValidator)
	}
	if len(exprs) == 0 {
		return nil
	}
	if usedPkg {
		addUnique(reg.thirdParty, imp)
	}
	return &validatorSpec{Iface: iface, Exprs: exprs}
}

func isEmptySliceDefault(v any) bool {
	if s, ok := v.([]any); ok && len(s) == 0 {
		return true
	}
	return false
}

func isEmptyMapDefault(v any) bool {
	if m, ok := v.(map[string]any); ok && len(m) == 0 {
		return true
	}
	return false
}

func buildStaticObjectDefault(a attrPlan) (string, error) {
	defMap, ok := a.Schema.Default.(map[string]any)
	if !ok {
		return "", nil
	}
	var entries []string
	for _, c := range a.Children {
		raw, present := defMap[c.WriteField]
		if !present {
			nullExpr, err := nullValueExprForAttr(c)
			if err != nil {
				return "", err
			}
			entries = append(entries, fmt.Sprintf("%q: %s", c.Name, nullExpr))
			continue
		}
		valExpr, err := staticAttrValueExpr(c, raw)
		if err != nil {
			return "", fmt.Errorf("object default %s.%s: %w", a.Name, c.Name, err)
		}
		entries = append(entries, fmt.Sprintf("%q: %s", c.Name, valExpr))
	}
	return fmt.Sprintf("objectdefault.StaticValue(types.ObjectValueMust(%s.AttrTypes, map[string]attr.Value{%s}))",
		a.ChildObjectTypeVar, strings.Join(entries, ", ")), nil
}

func staticAttrValueExpr(a attrPlan, raw any) (string, error) {
	if raw == nil {
		return nullValueExprForAttr(a)
	}
	switch a.Schema.Kind {
	case "", "scalar":
		switch a.Schema.Type {
		case "string":
			s, ok := raw.(string)
			if !ok {
				return "", fmt.Errorf("expected string default, got %T", raw)
			}
			return fmt.Sprintf("types.StringValue(%q)", s), nil
		case "boolean":
			bv, ok := raw.(bool)
			if !ok {
				return "", fmt.Errorf("expected bool default, got %T", raw)
			}
			return fmt.Sprintf("types.BoolValue(%t)", bv), nil
		case "integer":
			fv, ok := raw.(float64)
			if !ok {
				return "", fmt.Errorf("expected numeric default, got %T", raw)
			}
			return fmt.Sprintf("types.Int64Value(%d)", int64(fv)), nil
		case "number":
			fv, ok := raw.(float64)
			if !ok {
				return "", fmt.Errorf("expected numeric default, got %T", raw)
			}
			return fmt.Sprintf("types.Float64Value(%s)", strconv.FormatFloat(fv, 'g', -1, 64)), nil
		}
	case "scalar_map":
		if isEmptyMapDefault(raw) {
			elem, err := scalarTFTypeExpr(a.Schema.MapValue.Type)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("types.MapValueMust(%s, map[string]attr.Value{})", elem), nil
		}
	case "scalar_list":
		if isEmptySliceDefault(raw) {
			elem, err := scalarTFTypeExpr(a.Schema.Items.Type)
			if err != nil {
				return "", err
			}
			if a.CollectionKind == "set" {
				return fmt.Sprintf("types.SetValueMust(%s, []attr.Value{})", elem), nil
			}
			return fmt.Sprintf("types.ListValueMust(%s, []attr.Value{})", elem), nil
		}
	}
	return "", fmt.Errorf("unsupported static default %#v for kind %q", raw, a.Schema.Kind)
}

func emitResourceSchemaAttr(b *bytes.Buffer, reg *structRegistry, indent string, a attrPlan) error {
	switch a.Schema.Kind {
	case "", "scalar":
		attrT, err := schemaAttrType(a.Schema.Type)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "%s%q: %s{\n", indent, a.Name, attrT)
		emitCommonAttrFlags(b, indent+"\t", a)
		if ds, err := buildResourceDefault(a); err != nil {
			return err
		} else if ds != nil {
			fmt.Fprintf(b, "%s\tDefault: %s,\n", indent, ds.Expr)
		}
		if vs := buildValidatorsForAttr(a); vs != nil {
			fmt.Fprintf(b, "%s\tValidators: %s{%s},\n", indent, vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		emitPlanModifiers(b, a.Schema.Type, a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "json", "json_any":
		fmt.Fprintf(b, "%s%q: schema.StringAttribute{\n", indent, a.Name)
		fmt.Fprintf(b, "%s\tCustomType: jsontypes.NormalizedType{},\n", indent)
		emitCommonAttrFlags(b, indent+"\t", a)
		emitPlanModifiers(b, "string", a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "json_any_list":
		fmt.Fprintf(b, "%s%q: schema.ListAttribute{\n", indent, a.Name)
		fmt.Fprintf(b, "%s\tElementType: jsontypes.NormalizedType{},\n", indent)
		emitCommonAttrFlags(b, indent+"\t", a)
		emitCollectionPlanModifiers(b, indent+"\t", "list", a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "scalar_list":
		elem, err := scalarTFTypeExpr(a.Schema.Items.Type)
		if err != nil {
			return err
		}
		attrT := "schema.ListAttribute"
		if a.CollectionKind == "set" {
			attrT = "schema.SetAttribute"
		}
		fmt.Fprintf(b, "%s%q: %s{\n", indent, a.Name, attrT)
		fmt.Fprintf(b, "%s\tElementType: %s,\n", indent, elem)
		emitCommonAttrFlags(b, indent+"\t", a)
		if !a.Required && a.Schema.HasDefault && isEmptySliceDefault(a.Schema.Default) {
			if a.CollectionKind == "set" {
				fmt.Fprintf(b, "%s\tDefault: setdefault.StaticValue(types.SetValueMust(%s, []attr.Value{})),\n", indent, elem)
			} else {
				fmt.Fprintf(b, "%s\tDefault: listdefault.StaticValue(types.ListValueMust(%s, []attr.Value{})),\n", indent, elem)
			}
		}
		if vs := buildCollectionValidators(a, reg); vs != nil {
			fmt.Fprintf(b, "%s\tValidators: %s{%s},\n", indent, vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		emitCollectionPlanModifiers(b, indent+"\t", a.CollectionKind, a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "scalar_map":
		elem, err := scalarTFTypeExpr(a.Schema.MapValue.Type)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "%s%q: schema.MapAttribute{\n", indent, a.Name)
		fmt.Fprintf(b, "%s\tElementType: %s,\n", indent, elem)
		emitCommonAttrFlags(b, indent+"\t", a)
		if !a.Required && a.Schema.HasDefault && isEmptyMapDefault(a.Schema.Default) {
			fmt.Fprintf(b, "%s\tDefault: mapdefault.StaticValue(types.MapValueMust(%s, map[string]attr.Value{})),\n", indent, elem)
		}
		emitCollectionPlanModifiers(b, indent+"\t", "map", a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "object":
		fmt.Fprintf(b, "%s%q: schema.SingleNestedAttribute{\n", indent, a.Name)
		emitCommonAttrFlags(b, indent+"\t", a)
		if !a.Required && a.Schema.HasDefault {
			if defExpr, err := buildStaticObjectDefault(a); err != nil {
				return err
			} else if defExpr != "" {
				fmt.Fprintf(b, "%s\tDefault: %s,\n", indent, defExpr)
			}
		}
		emitCollectionPlanModifiers(b, indent+"\t", "object", a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s\tAttributes: map[string]schema.Attribute{\n", indent)
		for _, c := range a.Children {
			if err := emitResourceSchemaAttr(b, reg, indent+"\t\t", c); err != nil {
				return err
			}
		}
		fmt.Fprintf(b, "%s\t},\n", indent)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "object_list":
		attrT := "schema.ListNestedAttribute"
		if a.CollectionKind == "set" {
			attrT = "schema.SetNestedAttribute"
		}
		fmt.Fprintf(b, "%s%q: %s{\n", indent, a.Name, attrT)
		emitCommonAttrFlags(b, indent+"\t", a)
		if !a.Required && a.Schema.HasDefault && isEmptySliceDefault(a.Schema.Default) {
			if a.CollectionKind == "set" {
				fmt.Fprintf(b, "%s\tDefault: setdefault.StaticValue(types.SetValueMust(%s, []attr.Value{})),\n", indent, a.ChildObjectTypeVar)
			} else {
				fmt.Fprintf(b, "%s\tDefault: listdefault.StaticValue(types.ListValueMust(%s, []attr.Value{})),\n", indent, a.ChildObjectTypeVar)
			}
		}
		if vs := buildCollectionValidators(a, reg); vs != nil {
			fmt.Fprintf(b, "%s\tValidators: %s{%s},\n", indent, vs.Iface, strings.Join(vs.Exprs, ", "))
		}
		emitCollectionPlanModifiers(b, indent+"\t", a.CollectionKind, a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s\tNestedObject: schema.NestedAttributeObject{\n", indent)
		fmt.Fprintf(b, "%s\t\tAttributes: map[string]schema.Attribute{\n", indent)
		if len(a.UnionVariants) > 0 {
			if err := emitUnionVariantAttrs(b, reg, indent+"\t\t\t", a.UnionVariants); err != nil {
				return err
			}
		} else {
			for _, c := range a.Children {
				if err := emitResourceSchemaAttr(b, reg, indent+"\t\t\t", c); err != nil {
					return err
				}
			}
		}
		fmt.Fprintf(b, "%s\t\t},\n", indent)
		fmt.Fprintf(b, "%s\t},\n", indent)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	case "discriminated_union":
		fmt.Fprintf(b, "%s%q: schema.SingleNestedAttribute{\n", indent, a.Name)
		emitCommonAttrFlags(b, indent+"\t", a)
		emitCollectionPlanModifiers(b, indent+"\t", "object", a.Immutable, a.UseState)
		fmt.Fprintf(b, "%s\tAttributes: map[string]schema.Attribute{\n", indent)
		if err := emitUnionVariantAttrs(b, reg, indent+"\t\t", a.UnionVariants); err != nil {
			return err
		}
		fmt.Fprintf(b, "%s\t},\n", indent)
		fmt.Fprintf(b, "%s},\n", indent)
		return nil

	default:
		return fmt.Errorf("unsupported schema kind %q for %q", a.Schema.Kind, a.Name)
	}
}

func emitUnionVariantAttrs(b *bytes.Buffer, reg *structRegistry, indent string, variants []unionVariantPlan) error {
	var peerPaths []string
	for _, v := range variants {
		peerPaths = append(peerPaths, fmt.Sprintf("path.MatchRelative().AtParent().AtName(%q)", v.AttrName))
	}
	for i, v := range variants {
		fmt.Fprintf(b, "%s%q: schema.SingleNestedAttribute{\n", indent, v.AttrName)
		fmt.Fprintf(b, "%s\tOptional: true,\n", indent)
		fmt.Fprintf(b, "%s\tMarkdownDescription: %q,\n", indent, fmt.Sprintf("Configure the `%s` variant.", v.Key))
		if i == 0 && len(peerPaths) > 1 {
			fmt.Fprintf(b, "%s\tValidators: []validator.Object{objectvalidator.ExactlyOneOf(%s)},\n", indent, strings.Join(peerPaths, ", "))
		}
		fmt.Fprintf(b, "%s\tAttributes: map[string]schema.Attribute{\n", indent)
		for _, c := range v.Children {
			if err := emitResourceSchemaAttr(b, reg, indent+"\t\t", c); err != nil {
				return err
			}
		}
		fmt.Fprintf(b, "%s\t},\n", indent)
		fmt.Fprintf(b, "%s},\n", indent)
	}
	return nil
}

func emitCommonAttrFlags(b *bytes.Buffer, indent string, a attrPlan) {
	if a.Required {
		fmt.Fprintf(b, "%sRequired: true,\n", indent)
	}
	if a.Optional {
		fmt.Fprintf(b, "%sOptional: true,\n", indent)
	}
	if a.Computed {
		fmt.Fprintf(b, "%sComputed: true,\n", indent)
	}
	if a.Sensitive {
		fmt.Fprintf(b, "%sSensitive: true,\n", indent)
	}
	fmt.Fprintf(b, "%sMarkdownDescription: %q,\n", indent, a.Description)
}

func emitCollectionPlanModifiers(b *bytes.Buffer, indent, kind string, requiresReplace, useState bool) {
	if !requiresReplace && !useState {
		return
	}
	var iface, pkg string
	switch kind {
	case "set":
		iface, pkg = "planmodifier.Set", "setplanmodifier"
	case "map":
		iface, pkg = "planmodifier.Map", "mapplanmodifier"
	case "object":
		iface, pkg = "planmodifier.Object", "objectplanmodifier"
	default:
		iface, pkg = "planmodifier.List", "listplanmodifier"
	}
	var mods []string
	if requiresReplace {
		mods = append(mods, pkg+".RequiresReplace()")
	}
	if useState {
		mods = append(mods, pkg+".UseStateForUnknown()")
	}
	fmt.Fprintf(b, "%sPlanModifiers: []%s{%s},\n", indent, iface, strings.Join(mods, ", "))
}

// emitExpandField emits any preamble statements into prepBuf and returns the Go
// expression assigning into an OpenAPI request struct field.
func emitExpandField(
	reg *structRegistry,
	prepBuf *bytes.Buffer,
	indent string,
	modelVar string,
	a attrPlan,
	targetSchema ResolvedSchema,
	targetRequired bool,
	clearNulls bool,
	failReturn string,
) (string, error) {
	if targetSchema.Kind == "" || targetSchema.Kind == "scalar" {
		tmp := a
		tmp.Schema = targetSchema
		tmp.Required = targetRequired
		return writeFieldExpr(modelVar, tmp, clearNulls, true)
	}

	fieldRef := modelVar + "." + a.GoField
	varName := oapiVarName(a.Name)

	switch targetSchema.Kind {
	case "json":
		if targetSchema.Nullable {
			fn := "optionalNullableJSONObject"
			if clearNulls {
				fn = "clearedNullableJSONObject"
			}
			fmt.Fprintf(prepBuf, "%s%s, ok := %s(%s, %q, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
				indent, varName, fn, fieldRef, a.Name, indent, indent, failReturn, indent)
			return varName, nil
		}
		fmt.Fprintf(prepBuf, "%s%s, ok := expandJSONObject(%s, %q, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, fieldRef, a.Name, indent, indent, failReturn, indent)
		if !targetRequired {
			return fmt.Sprintf("optionalMapPtr(%s, %s.IsNull() || %s.IsUnknown())", varName, fieldRef, fieldRef), nil
		}
		return varName, nil

	case "json_any":
		fmt.Fprintf(prepBuf, "%s%s, ok := expandJSONAny(%s, %q, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, fieldRef, a.Name, indent, indent, failReturn, indent)
		return varName, nil

	case "json_any_list":
		fmt.Fprintf(prepBuf, "%s%s, ok := expandJSONAnyList(ctx, %s, %q, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, fieldRef, a.Name, indent, indent, failReturn, indent)
		if !targetRequired {
			return fmt.Sprintf("optionalSlicePtr(%s, %s.IsNull() || %s.IsUnknown())", varName, fieldRef, fieldRef), nil
		}
		return varName, nil

	case "scalar_list":
		elemGo, err := scalarGoType(*targetSchema.Items)
		if err != nil {
			return "", err
		}
		isSet := a.CollectionKind == "set"
		if targetSchema.Nullable {
			fn := "optionalNullableList"
			if isSet {
				fn = "optionalNullableSet"
			}
			if clearNulls {
				fn = "clearedNullableList"
				if isSet {
					fn = "clearedNullableSet"
				}
			}
			fmt.Fprintf(prepBuf, "%s%s, ok := %s[%s](ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
				indent, varName, fn, elemGo, fieldRef, indent, indent, failReturn, indent)
			return varName, nil
		}
		fn := "expandScalarList"
		if isSet {
			fn = "expandScalarSet"
		}
		fmt.Fprintf(prepBuf, "%s%s, ok := %s[%s](ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, fn, elemGo, fieldRef, indent, indent, failReturn, indent)
		if !targetRequired {
			return fmt.Sprintf("optionalSlicePtr(%s, %s.IsNull() || %s.IsUnknown())", varName, fieldRef, fieldRef), nil
		}
		return varName, nil

	case "scalar_map":
		valGo, err := scalarGoType(*targetSchema.MapValue)
		if err != nil {
			return "", err
		}
		if targetSchema.Nullable {
			fn := "optionalNullableMap"
			if clearNulls {
				fn = "clearedNullableMap"
			}
			fmt.Fprintf(prepBuf, "%s%s, ok := %s[%s](ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
				indent, varName, fn, valGo, fieldRef, indent, indent, failReturn, indent)
			return varName, nil
		}
		fmt.Fprintf(prepBuf, "%s%s, ok := expandScalarMap[%s](ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, valGo, fieldRef, indent, indent, failReturn, indent)
		if !targetRequired {
			return fmt.Sprintf("optionalMapPtr(%s, %s.IsNull() || %s.IsUnknown())", varName, fieldRef, fieldRef), nil
		}
		return varName, nil

	case "object":
		if targetSchema.RefName == "" {
			return "", fmt.Errorf("object attribute %q has no named OpenAPI schema", a.Name)
		}
		oapiType := "openapi." + oapiGoName(targetSchema.RefName)
		helperName, err := ensureExpandObjectHelper(reg, a.ChildModelName, oapiType, a.Children, targetSchema, clearNulls)
		if err != nil {
			return "", err
		}
		if targetSchema.Nullable {
			addUnique(reg.thirdParty, `"github.com/oapi-codegen/nullable"`)
			fmt.Fprintf(prepBuf, "%svar %s nullable.Nullable[%s]\n", indent, varName, oapiType)
			fmt.Fprintf(prepBuf, "%sif %s != nil {\n", indent, fieldRef)
			fmt.Fprintf(prepBuf, "%s\tv, ok := %s(ctx, %s, diags)\n%s\tif !ok {\n%s\t\treturn %s\n%s\t}\n",
				indent, helperName, fieldRef, indent, indent, failReturn, indent)
			fmt.Fprintf(prepBuf, "%s\t%s = nullable.NewNullableWithValue(v)\n", indent, varName)
			if clearNulls {
				fmt.Fprintf(prepBuf, "%s} else {\n%s\t%s = nullable.NewNullNullable[%s]()\n", indent, indent, varName, oapiType)
			}
			fmt.Fprintf(prepBuf, "%s}\n", indent)
			return varName, nil
		}
		if !targetRequired {
			fmt.Fprintf(prepBuf, "%svar %s *%s\n", indent, varName, oapiType)
			fmt.Fprintf(prepBuf, "%sif %s != nil {\n", indent, fieldRef)
			fmt.Fprintf(prepBuf, "%s\tv, ok := %s(ctx, %s, diags)\n%s\tif !ok {\n%s\t\treturn %s\n%s\t}\n",
				indent, helperName, fieldRef, indent, indent, failReturn, indent)
			fmt.Fprintf(prepBuf, "%s\t%s = &v\n%s}\n", indent, varName, indent)
			return varName, nil
		}
		fmt.Fprintf(prepBuf, "%s%s, ok := %s(ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, helperName, fieldRef, indent, indent, failReturn, indent)
		return varName, nil

	case "object_list":
		if targetSchema.Items == nil || targetSchema.Items.RefName == "" {
			return "", fmt.Errorf("object_list attribute %q items have no named OpenAPI schema", a.Name)
		}
		itemOapiType := "openapi." + oapiGoName(targetSchema.Items.RefName)
		var elemHelper string
		var err error
		if len(a.UnionVariants) > 0 {
			elemHelper, err = ensureExpandUnionHelper(reg, a.ChildModelName, itemOapiType, a.UnionVariants, clearNulls)
		} else {
			elemHelper, err = ensureExpandObjectHelper(reg, a.ChildModelName, itemOapiType, a.Children, *targetSchema.Items, clearNulls)
		}
		if err != nil {
			return "", err
		}
		listHelper := ensureExpandObjectListHelper(reg, a.ChildModelName, itemOapiType, elemHelper, a.CollectionKind == "set")
		if targetSchema.Nullable {
			addUnique(reg.thirdParty, `"github.com/oapi-codegen/nullable"`)
			fmt.Fprintf(prepBuf, "%svar %s nullable.Nullable[[]%s]\n", indent, varName, itemOapiType)
			fmt.Fprintf(prepBuf, "%sif !%s.IsNull() && !%s.IsUnknown() {\n", indent, fieldRef, fieldRef)
			fmt.Fprintf(prepBuf, "%s\tv, ok := %s(ctx, %s, diags)\n%s\tif !ok {\n%s\t\treturn %s\n%s\t}\n",
				indent, listHelper, fieldRef, indent, indent, failReturn, indent)
			fmt.Fprintf(prepBuf, "%s\t%s = nullable.NewNullableWithValue(v)\n", indent, varName)
			if clearNulls {
				fmt.Fprintf(prepBuf, "%s} else {\n%s\t%s = nullable.NewNullNullable[[]%s]()\n", indent, indent, varName, itemOapiType)
			}
			fmt.Fprintf(prepBuf, "%s}\n", indent)
			return varName, nil
		}
		fmt.Fprintf(prepBuf, "%s%s, ok := %s(ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, listHelper, fieldRef, indent, indent, failReturn, indent)
		if !targetRequired {
			return fmt.Sprintf("optionalSlicePtr(%s, %s.IsNull() || %s.IsUnknown())", varName, fieldRef, fieldRef), nil
		}
		return varName, nil

	case "discriminated_union":
		if targetSchema.RefName == "" {
			return "", fmt.Errorf("discriminated_union attribute %q has no named OpenAPI schema", a.Name)
		}
		oapiType := "openapi." + oapiGoName(targetSchema.RefName)
		helperName, err := ensureExpandUnionHelper(reg, a.ChildModelName, oapiType, a.UnionVariants, clearNulls)
		if err != nil {
			return "", err
		}
		if targetSchema.Nullable {
			addUnique(reg.thirdParty, `"github.com/oapi-codegen/nullable"`)
			fmt.Fprintf(prepBuf, "%svar %s nullable.Nullable[%s]\n", indent, varName, oapiType)
			fmt.Fprintf(prepBuf, "%sif %s != nil {\n", indent, fieldRef)
			fmt.Fprintf(prepBuf, "%s\tv, ok := %s(ctx, %s, diags)\n%s\tif !ok {\n%s\t\treturn %s\n%s\t}\n",
				indent, helperName, fieldRef, indent, indent, failReturn, indent)
			fmt.Fprintf(prepBuf, "%s\t%s = nullable.NewNullableWithValue(v)\n", indent, varName)
			if clearNulls {
				fmt.Fprintf(prepBuf, "%s} else {\n%s\t%s = nullable.NewNullNullable[%s]()\n", indent, indent, varName, oapiType)
			}
			fmt.Fprintf(prepBuf, "%s}\n", indent)
			return varName, nil
		}
		if !targetRequired {
			fmt.Fprintf(prepBuf, "%svar %s *%s\n", indent, varName, oapiType)
			fmt.Fprintf(prepBuf, "%sif %s != nil {\n", indent, fieldRef)
			fmt.Fprintf(prepBuf, "%s\tv, ok := %s(ctx, %s, diags)\n%s\tif !ok {\n%s\t\treturn %s\n%s\t}\n",
				indent, helperName, fieldRef, indent, indent, failReturn, indent)
			fmt.Fprintf(prepBuf, "%s\t%s = &v\n%s}\n", indent, varName, indent)
			return varName, nil
		}
		fmt.Fprintf(prepBuf, "%s%s, ok := %s(ctx, %s, diags)\n%sif !ok {\n%s\treturn %s\n%s}\n",
			indent, varName, helperName, fieldRef, indent, indent, failReturn, indent)
		return varName, nil

	default:
		return "", fmt.Errorf("unsupported expand kind %q for %q", targetSchema.Kind, a.Name)
	}
}

func ensureExpandObjectHelper(
	reg *structRegistry,
	modelName string,
	oapiType string,
	children []attrPlan,
	objSchema ResolvedSchema,
	clearNulls bool,
) (string, error) {
	suffix := ""
	if clearNulls {
		suffix = "Clear"
	}
	name := fmt.Sprintf("expand%sTo%s%s", modelName, strings.TrimPrefix(oapiType, "openapi."), suffix)
	if reg.seenHelpers[name] {
		return name, nil
	}
	// Reserve name before recursing to avoid duplicates.
	reg.seenHelpers[name] = true

	var prep bytes.Buffer
	var fields []string
	for _, c := range children {
		prop, ok := objSchema.ObjectProps[c.WriteField]
		if !ok {
			continue
		}
		reqd := slices.Contains(objSchema.ObjectRequired, c.WriteField) && !prop.Nullable
		cClear := clearNulls || shouldClearNulls(c)
		expr, err := emitExpandField(reg, &prep, "\t", "in", c, prop, reqd, cClear, fmt.Sprintf("%s{}, false", oapiType))
		if err != nil {
			return "", err
		}
		fields = append(fields, fmt.Sprintf("\t\t%s: %s,", oapiGoName(c.WriteField), expr))
	}
	ctxParam := "_ context.Context"
	if strings.Contains(prep.String(), "ctx") {
		ctxParam = "ctx context.Context"
	}
	diagsParam := "_ *diag.Diagnostics"
	if strings.Contains(prep.String(), "diags") {
		diagsParam = "diags *diag.Diagnostics"
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(%s, in *%s, %s) (%s, bool) {\n", name, ctxParam, modelName, diagsParam, oapiType)
	b.WriteString("\tif in == nil {\n")
	fmt.Fprintf(&b, "\t\treturn %s{}, true\n\t}\n", oapiType)
	b.Write(prep.Bytes())
	fmt.Fprintf(&b, "\treturn %s{\n%s\n\t}, true\n}\n", oapiType, strings.Join(fields, "\n"))
	reg.helpers = append(reg.helpers, b.String())
	return name, nil
}

func ensureExpandObjectListHelper(
	reg *structRegistry,
	elemModel string,
	itemOapiType string,
	elemHelper string,
	isSet bool,
) string {
	tfType := "types.List"
	kindLabel := "List"
	if isSet {
		tfType = "types.Set"
		kindLabel = "Set"
	}
	name := fmt.Sprintf("expand%s%sTo%s", elemModel, kindLabel, strings.TrimPrefix(itemOapiType, "openapi."))
	if reg.seenHelpers[name] {
		return name
	}
	reg.seenHelpers[name] = true
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(ctx context.Context, in %s, diags *diag.Diagnostics) ([]%s, bool) {\n", name, tfType, itemOapiType)
	b.WriteString("\tif in.IsNull() || in.IsUnknown() {\n\t\treturn nil, true\n\t}\n")
	fmt.Fprintf(&b, "\tvar models []%s\n", elemModel)
	b.WriteString("\td := in.ElementsAs(ctx, &models, false)\n")
	b.WriteString("\tdiags.Append(d...)\n")
	b.WriteString("\tif d.HasError() {\n\t\treturn nil, false\n\t}\n")
	fmt.Fprintf(&b, "\tout := make([]%s, 0, len(models))\n", itemOapiType)
	b.WriteString("\tfor i := range models {\n")
	fmt.Fprintf(&b, "\t\titem, ok := %s(ctx, &models[i], diags)\n", elemHelper)
	b.WriteString("\t\tif !ok {\n\t\t\treturn nil, false\n\t\t}\n")
	b.WriteString("\t\tout = append(out, item)\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn out, true\n}\n")
	reg.helpers = append(reg.helpers, b.String())
	return name
}

func ensureExpandUnionHelper(
	reg *structRegistry,
	unionModel string,
	unionOapiType string,
	variants []unionVariantPlan,
	clearNulls bool,
) (string, error) {
	name := fmt.Sprintf("expand%sTo%s", unionModel, strings.TrimPrefix(unionOapiType, "openapi."))
	if reg.seenHelpers[name] {
		return name, nil
	}
	reg.seenHelpers[name] = true
	var body bytes.Buffer
	body.WriteString("\tswitch {\n")
	for _, v := range variants {
		vOapiType := "openapi." + oapiGoName(v.RefName)
		fmt.Fprintf(&body, "\tcase in.%s != nil:\n", v.GoField)
		var prep bytes.Buffer
		var fields []string
		discGoField := oapiGoName(v.ConstField)
		if v.ConstGoType != "" {
			fields = append(fields, fmt.Sprintf("\t\t\t%s: %s(%q),", discGoField, v.ConstGoType, v.Key))
		} else {
			fields = append(fields, fmt.Sprintf("\t\t\t%s: %q,", discGoField, v.Key))
		}
		for _, c := range v.Children {
			expr, err := emitExpandField(reg, &prep, "\t\t", "in."+v.GoField, c, c.Schema, c.Required, clearNulls, fmt.Sprintf("%s{}, false", unionOapiType))
			if err != nil {
				return "", err
			}
			fields = append(fields, fmt.Sprintf("\t\t\t%s: %s,", oapiGoName(c.WriteField), expr))
		}
		body.Write(prep.Bytes())
		fmt.Fprintf(&body, "\t\tif err := out.From%s(%s{\n%s\n\t\t}); err != nil {\n", oapiGoName(v.RefName), vOapiType, strings.Join(fields, "\n"))
		fmt.Fprintf(&body, "\t\t\tdiags.AddError(%q, err.Error())\n\t\t\treturn %s{}, false\n\t\t}\n", "Encode "+v.Key+" failed", unionOapiType)
		body.WriteString("\t\treturn out, true\n")
	}
	body.WriteString("\tdefault:\n")
	fmt.Fprintf(&body, "\t\tdiags.AddError(%q, %q)\n\t\treturn %s{}, false\n", "Missing union variant", "Exactly one variant must be set.", unionOapiType)
	body.WriteString("\t}\n}\n")

	ctxParam := "_ context.Context"
	if strings.Contains(body.String(), "ctx") {
		ctxParam = "ctx context.Context"
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(%s, in *%s, diags *diag.Diagnostics) (%s, bool) {\n", name, ctxParam, unionModel, unionOapiType)
	fmt.Fprintf(&b, "\tvar out %s\n", unionOapiType)
	b.WriteString("\tif in == nil {\n\t\treturn out, true\n\t}\n")
	b.Write(body.Bytes())
	reg.helpers = append(reg.helpers, b.String())
	return name, nil
}

// emitFlattenExpr returns the Go expression mapping an OpenAPI response field
// (outExpr, e.g. "out.Targets") to the Terraform model field type.
func emitFlattenExpr(
	reg *structRegistry,
	outExpr string,
	a attrPlan,
	srcSchema ResolvedSchema,
	srcRequired bool,
) (string, error) {
	if srcSchema.Kind == "" || srcSchema.Kind == "scalar" {
		// Delegate to scalar helper, adapting outExpr prefix.
		return scalarFlattenExpr(outExpr, srcSchema, a.Name, srcRequired)
	}

	switch srcSchema.Kind {
	case "json":
		if srcSchema.Nullable {
			return fmt.Sprintf("flattenNullableJSONObject(%s, %q, diags)", outExpr, a.Name), nil
		}
		if !srcRequired || srcSchema.WriteOnly || srcSchema.ReadOnly {
			return fmt.Sprintf("flattenJSONObjectPtr(%s, %q, diags)", outExpr, a.Name), nil
		}
		return fmt.Sprintf("flattenJSONObject(%s, %q, diags)", outExpr, a.Name), nil

	case "json_any":
		return fmt.Sprintf("flattenJSONAny(%s, %q, diags)", outExpr, a.Name), nil

	case "json_any_list":
		return fmt.Sprintf("flattenJSONAnyList(ctx, %s, %q, diags)", outExpr, a.Name), nil

	case "scalar_list":
		elemTF, err := scalarTFTypeExpr(srcSchema.Items.Type)
		if err != nil {
			return "", err
		}
		isSet := a.CollectionKind == "set"
		if srcSchema.Nullable {
			fn := "flattenNullableScalarList"
			if isSet {
				fn = "flattenNullableScalarSet"
			}
			return fmt.Sprintf("%s(ctx, %s, %s, diags)", fn, elemTF, outExpr), nil
		}
		if !srcRequired || srcSchema.WriteOnly || srcSchema.ReadOnly {
			fn := "flattenScalarListPtr"
			if isSet {
				fn = "flattenScalarSetPtr"
			}
			return fmt.Sprintf("%s(ctx, %s, %s, diags)", fn, elemTF, outExpr), nil
		}
		fn := "flattenScalarList"
		if isSet {
			fn = "flattenScalarSet"
		}
		return fmt.Sprintf("%s(ctx, %s, %s, diags)", fn, elemTF, outExpr), nil

	case "scalar_map":
		elemTF, err := scalarTFTypeExpr(srcSchema.MapValue.Type)
		if err != nil {
			return "", err
		}
		if srcSchema.Nullable {
			return fmt.Sprintf("flattenNullableScalarMap(ctx, %s, %s, diags)", elemTF, outExpr), nil
		}
		if !srcRequired || srcSchema.WriteOnly || srcSchema.ReadOnly {
			return fmt.Sprintf("flattenScalarMapPtr(ctx, %s, %s, diags)", elemTF, outExpr), nil
		}
		return fmt.Sprintf("flattenScalarMap(ctx, %s, %s, diags)", elemTF, outExpr), nil

	case "object":
		if srcSchema.RefName == "" {
			return "", fmt.Errorf("object response attribute %q has no named OpenAPI schema", a.Name)
		}
		oapiType := "openapi." + oapiGoName(srcSchema.RefName)
		helper, err := ensureFlattenObjectHelper(reg, a.ChildModelName, oapiType, a.Children, srcSchema)
		if err != nil {
			return "", err
		}
		if srcSchema.Nullable {
			wrap := ensureFlattenNullableObjectHelper(reg, a.ChildModelName, oapiType, helper)
			return fmt.Sprintf("%s(ctx, %s, diags)", wrap, outExpr), nil
		}
		if !srcRequired || srcSchema.WriteOnly || srcSchema.ReadOnly {
			wrap := ensureFlattenPtrObjectHelper(reg, a.ChildModelName, oapiType, helper)
			return fmt.Sprintf("%s(ctx, %s, diags)", wrap, outExpr), nil
		}
		return fmt.Sprintf("%s(ctx, %s, diags)", helper, outExpr), nil

	case "object_list":
		if srcSchema.Items == nil || srcSchema.Items.RefName == "" {
			return "", fmt.Errorf("object_list response attribute %q items have no named OpenAPI schema", a.Name)
		}
		itemOapiType := "openapi." + oapiGoName(srcSchema.Items.RefName)
		var elemHelper string
		var err error
		if len(a.UnionVariants) > 0 {
			elemHelper, err = ensureFlattenUnionHelper(reg, a.ChildModelName, itemOapiType, a.UnionVariants)
		} else {
			elemHelper, err = ensureFlattenObjectHelper(reg, a.ChildModelName, itemOapiType, a.Children, *srcSchema.Items)
		}
		if err != nil {
			return "", err
		}
		emptyDefault := a.Schema.HasDefault && isEmptySliceDefault(a.Schema.Default)
		listHelper := ensureFlattenObjectListHelper(reg, a.ChildModelName, a.ChildObjectTypeVar, itemOapiType, elemHelper, a.CollectionKind == "set", emptyDefault)
		if srcSchema.Nullable {
			wrap := ensureFlattenNullableObjectListHelper(reg, a.ChildObjectTypeVar, itemOapiType, listHelper, a.CollectionKind == "set", emptyDefault)
			return fmt.Sprintf("%s(ctx, %s, diags)", wrap, outExpr), nil
		}
		if !srcRequired || srcSchema.WriteOnly || srcSchema.ReadOnly {
			wrap := ensureFlattenPtrObjectListHelper(reg, a.ChildObjectTypeVar, itemOapiType, listHelper, a.CollectionKind == "set", emptyDefault)
			return fmt.Sprintf("%s(ctx, %s, diags)", wrap, outExpr), nil
		}
		return fmt.Sprintf("%s(ctx, %s, diags)", listHelper, outExpr), nil

	case "discriminated_union":
		if srcSchema.RefName == "" {
			return "", fmt.Errorf("discriminated_union response attribute %q has no named OpenAPI schema", a.Name)
		}
		oapiType := "openapi." + oapiGoName(srcSchema.RefName)
		helper, err := ensureFlattenUnionHelper(reg, a.ChildModelName, oapiType, a.UnionVariants)
		if err != nil {
			return "", err
		}
		if srcSchema.Nullable {
			wrap := ensureFlattenNullableObjectHelper(reg, a.ChildModelName, oapiType, helper)
			return fmt.Sprintf("%s(ctx, %s, diags)", wrap, outExpr), nil
		}
		if !srcRequired || srcSchema.WriteOnly || srcSchema.ReadOnly {
			wrap := ensureFlattenPtrObjectHelper(reg, a.ChildModelName, oapiType, helper)
			return fmt.Sprintf("%s(ctx, %s, diags)", wrap, outExpr), nil
		}
		return fmt.Sprintf("%s(ctx, %s, diags)", helper, outExpr), nil

	default:
		return "", fmt.Errorf("unsupported flatten kind %q for %q", srcSchema.Kind, a.Name)
	}
}

func scalarFlattenExpr(fieldRef string, sc ResolvedSchema, attrName string, required bool) (string, error) {
	enumType := sc.enumGoType()
	if sc.Nullable {
		if enumType != "" {
			return fmt.Sprintf("nullableEnumValue(%s)", fieldRef), nil
		}
		switch sc.Type {
		case "string":
			return fmt.Sprintf("nullableStringValue(%s)", fieldRef), nil
		case "integer":
			return fmt.Sprintf("nullableInt64Value(%s)", fieldRef), nil
		case "number":
			return fmt.Sprintf("nullableFloat64Value(%s)", fieldRef), nil
		case "boolean":
			return fmt.Sprintf("nullableBoolValue(%s)", fieldRef), nil
		default:
			return "", fmt.Errorf("unsupported nullable read type %q for %q", sc.Type, attrName)
		}
	}
	if !required || sc.WriteOnly || sc.ReadOnly {
		if enumType != "" {
			return fmt.Sprintf("optionalEnumValue(%s)", fieldRef), nil
		}
		switch sc.Type {
		case "string":
			return fmt.Sprintf("types.StringPointerValue(%s)", fieldRef), nil
		case "integer":
			return fmt.Sprintf("types.Int64PointerValue(%s)", fieldRef), nil
		case "number":
			return fmt.Sprintf("types.Float64PointerValue(%s)", fieldRef), nil
		case "boolean":
			return fmt.Sprintf("types.BoolPointerValue(%s)", fieldRef), nil
		default:
			return "", fmt.Errorf("unsupported optional read type %q for %q", sc.Type, attrName)
		}
	}
	if enumType != "" {
		return fmt.Sprintf("types.StringValue(string(%s))", fieldRef), nil
	}
	switch sc.Type {
	case "string":
		return fmt.Sprintf("types.StringValue(%s)", fieldRef), nil
	case "integer":
		return fmt.Sprintf("types.Int64Value(%s)", fieldRef), nil
	case "number":
		return fmt.Sprintf("types.Float64Value(%s)", fieldRef), nil
	case "boolean":
		return fmt.Sprintf("types.BoolValue(%s)", fieldRef), nil
	default:
		return "", fmt.Errorf("unsupported read type %q for %q", sc.Type, attrName)
	}
}

func ensureFlattenObjectHelper(
	reg *structRegistry,
	modelName string,
	oapiType string,
	children []attrPlan,
	objSchema ResolvedSchema,
) (string, error) {
	name := fmt.Sprintf("flatten%sTo%s", strings.TrimPrefix(oapiType, "openapi."), modelName)
	if reg.seenHelpers[name] {
		return name, nil
	}
	reg.seenHelpers[name] = true
	var fields []string
	usesCtx := false
	usesDiags := false
	for _, c := range children {
		prop, ok := objSchema.ObjectProps[c.ReadField]
		if !ok {
			continue
		}
		reqd := slices.Contains(objSchema.ObjectRequired, c.ReadField)
		expr, err := emitFlattenExpr(reg, "in."+oapiGoName(c.ReadField), c, prop, reqd)
		if err != nil {
			return "", err
		}
		if strings.Contains(expr, "ctx") {
			usesCtx = true
		}
		if strings.Contains(expr, "diags") {
			usesDiags = true
		}
		fields = append(fields, fmt.Sprintf("\t\t%s: %s,", c.GoField, expr))
	}
	ctxParam := "_ context.Context"
	if usesCtx {
		ctxParam = "ctx context.Context"
	}
	diagsParam := "_ *diag.Diagnostics"
	if usesDiags {
		diagsParam = "diags *diag.Diagnostics"
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(%s, in %s, %s) *%s {\n", name, ctxParam, oapiType, diagsParam, modelName)
	fmt.Fprintf(&b, "\treturn &%s{\n%s\n\t}\n}\n", modelName, strings.Join(fields, "\n"))
	reg.helpers = append(reg.helpers, b.String())
	return name, nil
}

func ensureFlattenPtrObjectHelper(reg *structRegistry, modelName, oapiType, baseHelper string) string {
	name := baseHelper + "Ptr"
	if reg.seenHelpers[name] {
		return name
	}
	reg.seenHelpers[name] = true
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(ctx context.Context, in *%s, diags *diag.Diagnostics) *%s {\n", name, oapiType, modelName)
	b.WriteString("\tif in == nil {\n\t\treturn nil\n\t}\n")
	fmt.Fprintf(&b, "\treturn %s(ctx, *in, diags)\n}\n", baseHelper)
	reg.helpers = append(reg.helpers, b.String())
	return name
}

func ensureFlattenNullableObjectHelper(reg *structRegistry, modelName, oapiType, baseHelper string) string {
	addUnique(reg.thirdParty, `"github.com/oapi-codegen/nullable"`)
	name := baseHelper + "Nullable"
	if reg.seenHelpers[name] {
		return name
	}
	reg.seenHelpers[name] = true
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(ctx context.Context, in nullable.Nullable[%s], diags *diag.Diagnostics) *%s {\n", name, oapiType, modelName)
	b.WriteString("\tv, err := in.Get()\n\tif err != nil {\n\t\treturn nil\n\t}\n")
	fmt.Fprintf(&b, "\treturn %s(ctx, v, diags)\n}\n", baseHelper)
	reg.helpers = append(reg.helpers, b.String())
	return name
}

func ensureFlattenObjectListHelper(
	reg *structRegistry,
	elemModel string,
	objTypeVar string,
	itemOapiType string,
	elemHelper string,
	isSet bool,
	emptyDefault bool,
) string {
	tfType := "types.List"
	nullFn := "types.ListNull"
	fromFn := "types.ListValueFrom"
	kindLabel := "List"
	if isSet {
		tfType = "types.Set"
		nullFn = "types.SetNull"
		fromFn = "types.SetValueFrom"
		kindLabel = "Set"
	}
	defSuffix := ""
	if emptyDefault {
		defSuffix = "NonNull"
	}
	name := fmt.Sprintf("flatten%sTo%s%s%s", strings.TrimPrefix(itemOapiType, "openapi."), elemModel, kindLabel, defSuffix)
	if reg.seenHelpers[name] {
		return name
	}
	reg.seenHelpers[name] = true
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(ctx context.Context, in []%s, diags *diag.Diagnostics) %s {\n", name, itemOapiType, tfType)
	if !emptyDefault {
		fmt.Fprintf(&b, "\tif in == nil {\n\t\treturn %s(%s)\n\t}\n", nullFn, objTypeVar)
	}
	fmt.Fprintf(&b, "\tmodels := make([]%s, 0, len(in))\n", elemModel)
	b.WriteString("\tfor _, item := range in {\n")
	fmt.Fprintf(&b, "\t\tmodels = append(models, *%s(ctx, item, diags))\n", elemHelper)
	b.WriteString("\t}\n")
	fmt.Fprintf(&b, "\tval, d := %s(ctx, %s, models)\n", fromFn, objTypeVar)
	b.WriteString("\tdiags.Append(d...)\n\treturn val\n}\n")
	reg.helpers = append(reg.helpers, b.String())
	return name
}

func ensureFlattenPtrObjectListHelper(
	reg *structRegistry,
	objTypeVar string,
	itemOapiType string,
	listHelper string,
	isSet bool,
	emptyDefault bool,
) string {
	tfType := "types.List"
	nullFn := "types.ListNull"
	if isSet {
		tfType = "types.Set"
		nullFn = "types.SetNull"
	}
	name := listHelper + "Ptr"
	if reg.seenHelpers[name] {
		return name
	}
	reg.seenHelpers[name] = true
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(ctx context.Context, in *[]%s, diags *diag.Diagnostics) %s {\n", name, itemOapiType, tfType)
	if emptyDefault {
		fmt.Fprintf(&b, "\tif in == nil {\n\t\treturn %s(ctx, []%s{}, diags)\n\t}\n", listHelper, itemOapiType)
	} else {
		fmt.Fprintf(&b, "\tif in == nil {\n\t\treturn %s(%s)\n\t}\n", nullFn, objTypeVar)
	}
	fmt.Fprintf(&b, "\treturn %s(ctx, *in, diags)\n}\n", listHelper)
	reg.helpers = append(reg.helpers, b.String())
	return name
}

func ensureFlattenNullableObjectListHelper(
	reg *structRegistry,
	objTypeVar string,
	itemOapiType string,
	listHelper string,
	isSet bool,
	emptyDefault bool,
) string {
	addUnique(reg.thirdParty, `"github.com/oapi-codegen/nullable"`)
	tfType := "types.List"
	nullFn := "types.ListNull"
	if isSet {
		tfType = "types.Set"
		nullFn = "types.SetNull"
	}
	name := listHelper + "Nullable"
	if reg.seenHelpers[name] {
		return name
	}
	reg.seenHelpers[name] = true
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(ctx context.Context, in nullable.Nullable[[]%s], diags *diag.Diagnostics) %s {\n", name, itemOapiType, tfType)
	if emptyDefault {
		fmt.Fprintf(&b, "\tv, err := in.Get()\n\tif err != nil {\n\t\treturn %s(ctx, []%s{}, diags)\n\t}\n", listHelper, itemOapiType)
	} else {
		fmt.Fprintf(&b, "\tv, err := in.Get()\n\tif err != nil {\n\t\treturn %s(%s)\n\t}\n", nullFn, objTypeVar)
	}
	fmt.Fprintf(&b, "\treturn %s(ctx, v, diags)\n}\n", listHelper)
	reg.helpers = append(reg.helpers, b.String())
	return name
}

func ensureFlattenUnionHelper(
	reg *structRegistry,
	unionModel string,
	unionOapiType string,
	variants []unionVariantPlan,
) (string, error) {
	name := fmt.Sprintf("flatten%sTo%s", strings.TrimPrefix(unionOapiType, "openapi."), unionModel)
	if reg.seenHelpers[name] {
		return name, nil
	}
	reg.seenHelpers[name] = true
	var body bytes.Buffer
	body.WriteString("\tdisc, err := in.Discriminator()\n")
	body.WriteString("\tif err != nil {\n")
	fmt.Fprintf(&body, "\t\tdiags.AddError(%q, err.Error())\n\t\treturn &%s{}\n\t}\n", "Decode "+unionModel+" failed", unionModel)
	body.WriteString("\tswitch disc {\n")
	for _, v := range variants {
		fmt.Fprintf(&body, "\tcase %q:\n", v.Key)
		fmt.Fprintf(&body, "\t\tv, err := in.As%s()\n", oapiGoName(v.RefName))
		body.WriteString("\t\tif err != nil {\n")
		fmt.Fprintf(&body, "\t\t\tdiags.AddError(%q, err.Error())\n\t\t\treturn &%s{}\n\t\t}\n", "Decode "+v.Key+" failed", unionModel)
		var fields []string
		for _, c := range v.Children {
			expr, err := emitFlattenExpr(reg, "v."+oapiGoName(c.ReadField), c, c.Schema, c.ReadRequired)
			if err != nil {
				return "", err
			}
			fields = append(fields, fmt.Sprintf("\t\t\t\t%s: %s,", c.GoField, expr))
		}
		fmt.Fprintf(&body, "\t\treturn &%s{\n\t\t\t%s: &%s{\n%s\n\t\t\t},\n\t\t}\n",
			unionModel, v.GoField, v.ModelName, strings.Join(fields, "\n"))
	}
	body.WriteString("\tdefault:\n")
	fmt.Fprintf(&body, "\t\tdiags.AddError(%q, \"unsupported discriminator value: \"+disc)\n\t\treturn &%s{}\n", "Decode "+unionModel+" failed", unionModel)
	body.WriteString("\t}\n}\n")

	ctxParam := "_ context.Context"
	if strings.Contains(body.String(), "ctx") {
		ctxParam = "ctx context.Context"
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "func %s(%s, in %s, diags *diag.Diagnostics) *%s {\n", name, ctxParam, unionOapiType, unionModel)
	b.Write(body.Bytes())
	reg.helpers = append(reg.helpers, b.String())
	return name, nil
}

func lowerFirst(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func singularizeField(s string) string {
	if strings.HasSuffix(s, "ies") && len(s) > 3 {
		return s[:len(s)-3] + "y"
	}
	if strings.HasSuffix(s, "s") && len(s) > 1 && !strings.HasSuffix(s, "ss") {
		return s[:len(s)-1]
	}
	return s
}
