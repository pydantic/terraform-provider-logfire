// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest is the top-level structure of openapi/resources.yaml.
type Manifest struct {
	Version     int                `yaml:"version"`
	DataSources []DataSourceConfig `yaml:"data_sources"`
	Resources   []ResourceConfig   `yaml:"resources"`
}

// OperationRef identifies an OpenAPI operation by HTTP method and path.
type OperationRef struct {
	Method               string        `yaml:"method"`
	Path                 string        `yaml:"path"`
	ErrorSummary         string        `yaml:"error_summary"`
	MissingRouteFallback *OperationRef `yaml:"missing_route_fallback"`
}

// AttributeConfig customizes a single Terraform attribute derived from OpenAPI.
type AttributeConfig struct {
	GoField           string                     `yaml:"go_field"`
	ReadField         string                     `yaml:"read_field"`
	WriteField        string                     `yaml:"write_field"`
	Description       string                     `yaml:"description"`
	Validator         string                     `yaml:"validator"`        // optional: "lowercase_uuid", "non_empty", "optional_rfc3339"
	CustomValidator   string                     `yaml:"custom_validator"` // optional Go expression in package provider
	Sensitive         bool                       `yaml:"sensitive"`
	ClearOnNull       *bool                      `yaml:"clear_on_null"`
	ImmutableComputed bool                       `yaml:"immutable_computed"`
	OneTimeSecret     bool                       `yaml:"one_time_secret"`
	CollectionKind    string                     `yaml:"collection_kind"` // optional: "list" or "set"
	UniqueValues      bool                       `yaml:"unique_values"`
	Default           any                        `yaml:"default"`
	MinLength         *int                       `yaml:"min_length"`
	MaxLength         *int                       `yaml:"max_length"`
	Pattern           string                     `yaml:"pattern"`
	PatternMessage    string                     `yaml:"pattern_message"`
	ModelName         string                     `yaml:"model_name"`
	Attributes        map[string]AttributeConfig `yaml:"attributes"`
	Order             []string                   `yaml:"attribute_order"`
}

// ImportConfig controls ResourceWithImportState generation.
type ImportConfig struct {
	Disabled         bool   `yaml:"disabled"`
	Noun             string `yaml:"noun"`
	ExampleResource  string `yaml:"example_resource"`
	ExampleID        string `yaml:"example_id"`
	DuplicateWarning string `yaml:"duplicate_warning"`
}

// DeleteConfig controls delete behavior: singleton reset payloads or CRUD
// HTTP DELETE operations.
type DeleteConfig struct {
	Method       string         `yaml:"method"`
	Path         string         `yaml:"path"`
	ResetAllNull bool           `yaml:"reset_all_null"`
	Reset        map[string]any `yaml:"reset"`
}

// DataSourceConfig describes a generated Terraform data source.
type DataSourceConfig struct {
	Name        string                     `yaml:"name"`
	TypeName    string                     `yaml:"type_name"`
	ModelName   string                     `yaml:"model_name"`
	Output      string                     `yaml:"output"`
	DisplayName string                     `yaml:"display_name"`
	Description string                     `yaml:"description"`
	Read        OperationRef               `yaml:"read"`
	Attributes  map[string]AttributeConfig `yaml:"attributes"`
	Order       []string                   `yaml:"attribute_order"`
}

// ResourceConfig describes a generated Terraform resource.
type ResourceConfig struct {
	Name                    string                     `yaml:"name"`
	Kind                    string                     `yaml:"kind"` // "singleton" or "crud"
	TypeName                string                     `yaml:"type_name"`
	ModelName               string                     `yaml:"model_name"`
	Constructor             string                     `yaml:"constructor"`
	Output                  string                     `yaml:"output"`
	DisplayName             string                     `yaml:"display_name"`
	Description             string                     `yaml:"description"`
	SingletonID             string                     `yaml:"singleton_id"`
	IDFromParam             string                     `yaml:"id_from_param"`
	IDParam                 string                     `yaml:"id_param"`
	IDDescription           string                     `yaml:"id_description"`
	ProjectScoped           bool                       `yaml:"project_scoped"`
	HooksVar                string                     `yaml:"hooks_var"`
	HasModifyPlan           bool                       `yaml:"has_modify_plan"`
	FollowUpReadAfterCreate bool                       `yaml:"follow_up_read_after_create"`
	FollowUpReadAfterUpdate bool                       `yaml:"follow_up_read_after_update"`
	Import                  ImportConfig               `yaml:"import"`
	Create                  *OperationRef              `yaml:"create"`
	Read                    OperationRef               `yaml:"read"`
	Update                  *OperationRef              `yaml:"update"`
	Delete                  *DeleteConfig              `yaml:"delete"`
	List                    *OperationRef              `yaml:"list"`
	ListItemsField          string                     `yaml:"list_items_field"`
	ListNameField           string                     `yaml:"list_name_field"`
	ListNameQueryParam      bool                       `yaml:"list_name_query_param"`
	OmitAttributes          []string                   `yaml:"omit_attributes"`
	Attributes              map[string]AttributeConfig `yaml:"attributes"`
	Order                   []string                   `yaml:"attribute_order"`
}

func loadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if m.Version != 1 {
		return nil, fmt.Errorf("unsupported manifest version %d (expected 1)", m.Version)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func validateOutputPath(owner, output string) error {
	const prefix = "internal/provider/"
	const suffix = "_gen.go"
	if !strings.HasPrefix(output, prefix) || !strings.HasSuffix(output, suffix) ||
		strings.Contains(output[len(prefix):], "/") || len(output) <= len(prefix)+len(suffix) {
		return fmt.Errorf("%s: output %q must match %s*%s", owner, output, prefix, suffix)
	}
	return nil
}

func (m *Manifest) validate() error {
	seenOutputs := map[string]bool{}
	for i, ds := range m.DataSources {
		if ds.Name == "" || ds.TypeName == "" || ds.ModelName == "" || ds.Output == "" {
			return fmt.Errorf("data_sources[%d]: name, type_name, model_name, and output are required", i)
		}
		if err := validateOutputPath("data_sources["+ds.Name+"]", ds.Output); err != nil {
			return err
		}
		if ds.Read.Method == "" || ds.Read.Path == "" {
			return fmt.Errorf("data_sources[%q]: read.method and read.path are required", ds.Name)
		}
		if err := validateAttrConfigs("data_sources["+ds.Name+"]", ds.Attributes); err != nil {
			return err
		}
		if seenOutputs[ds.Output] {
			return fmt.Errorf("duplicate output path %q", ds.Output)
		}
		seenOutputs[ds.Output] = true
	}
	for i, r := range m.Resources {
		if r.Name == "" || r.TypeName == "" || r.ModelName == "" || r.Output == "" {
			return fmt.Errorf("resources[%d]: name, type_name, model_name, and output are required", i)
		}
		if err := validateOutputPath("resources["+r.Name+"]", r.Output); err != nil {
			return err
		}
		switch r.Kind {
		case "singleton":
			if r.Read.Method == "" || r.Read.Path == "" {
				return fmt.Errorf("resources[%q]: read.method and read.path are required", r.Name)
			}
			if r.Update == nil || r.Update.Method == "" || r.Update.Path == "" {
				return fmt.Errorf("resources[%q]: singleton resource requires update.method and update.path", r.Name)
			}
			if r.SingletonID == "" && r.IDFromParam == "" {
				return fmt.Errorf("resources[%q]: singleton resource requires singleton_id or id_from_param", r.Name)
			}
			if r.Delete == nil || (!r.Delete.ResetAllNull && len(r.Delete.Reset) == 0) {
				return fmt.Errorf("resources[%q]: singleton resource requires delete.reset_all_null or non-empty delete.reset", r.Name)
			}
		case "crud":
			if r.Create == nil || r.Create.Method == "" || r.Create.Path == "" {
				return fmt.Errorf("resources[%q]: crud resource requires create.method and create.path", r.Name)
			}
			if r.Read.Method == "" || r.Read.Path == "" {
				return fmt.Errorf("resources[%q]: crud resource requires read.method and read.path", r.Name)
			}
			if r.Update != nil && (r.Update.Method == "" || r.Update.Path == "") {
				return fmt.Errorf("resources[%q]: crud update requires both method and path", r.Name)
			}
			if r.Delete == nil || r.Delete.Method == "" || r.Delete.Path == "" {
				return fmt.Errorf("resources[%q]: crud resource requires delete.method and delete.path", r.Name)
			}
			if r.List != nil && (r.List.Method == "" || r.List.Path == "") {
				return fmt.Errorf("resources[%q]: crud list requires both method and path", r.Name)
			}
		default:
			return fmt.Errorf("resources[%q]: kind must be \"singleton\" or \"crud\", got %q", r.Name, r.Kind)
		}
		if err := validateAttrConfigs("resources["+r.Name+"]", r.Attributes); err != nil {
			return err
		}
		if seenOutputs[r.Output] {
			return fmt.Errorf("duplicate output path %q", r.Output)
		}
		seenOutputs[r.Output] = true
	}
	return nil
}

func orderedKeys(explicit []string, attrs map[string]AttributeConfig, available []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range explicit {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	var rest []string
	for _, k := range available {
		if !seen[k] {
			seen[k] = true
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	out = append(out, rest...)
	var attrOnly []string
	for k := range attrs {
		if !seen[k] {
			seen[k] = true
			attrOnly = append(attrOnly, k)
		}
	}
	sort.Strings(attrOnly)
	out = append(out, attrOnly...)
	return out
}

func validateAttrConfigs(owner string, attrs map[string]AttributeConfig) error {
	for name, ac := range attrs {
		switch ac.Validator {
		case "", "lowercase_uuid", "non_empty", "optional_rfc3339":
		default:
			return fmt.Errorf("%s.attributes[%q]: unsupported validator %q (expected \"lowercase_uuid\", \"non_empty\", or \"optional_rfc3339\")", owner, name, ac.Validator)
		}
		switch ac.CollectionKind {
		case "", "list", "set":
		default:
			return fmt.Errorf("%s.attributes[%q]: unsupported collection_kind %q (expected \"list\" or \"set\")", owner, name, ac.CollectionKind)
		}
		if err := validateAttrConfigs(owner+".attributes["+name+"]", ac.Attributes); err != nil {
			return err
		}
	}
	return nil
}
