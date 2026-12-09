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

// ReadFallbackConfig describes an alternate GET operation used when the
// primary read operation returns 405 Method Not Allowed on older Logfire
// releases. FieldMap optionally remaps attribute names to response field names.
type ReadFallbackConfig struct {
	Method   string            `yaml:"method"`
	Path     string            `yaml:"path"`
	FieldMap map[string]string `yaml:"field_map"`
}

// OperationRef identifies an OpenAPI operation by HTTP method and path.
type OperationRef struct {
	Method               string              `yaml:"method"`
	Path                 string              `yaml:"path"`
	ErrorSummary         string              `yaml:"error_summary"`
	MissingRouteFallback *OperationRef       `yaml:"missing_route_fallback"`
	FallbackOn405        *ReadFallbackConfig `yaml:"fallback_on_405"`
}

// AttributeConfig customizes a single Terraform attribute derived from OpenAPI.
type AttributeConfig struct {
	GoField     string `yaml:"go_field"`
	ReadField   string `yaml:"read_field"`
	WriteField  string `yaml:"write_field"`
	Description string `yaml:"description"`
	Validator   string `yaml:"validator"` // optional: "lowercase_uuid", "non_empty"
	Sensitive   bool   `yaml:"sensitive"`
	ClearOnNull *bool  `yaml:"clear_on_null"`
}

// ImportConfig controls ResourceWithImportState generation.
type ImportConfig struct {
	ExampleResource string `yaml:"example_resource"`
	ExampleID       string `yaml:"example_id"`
}

// DeleteConfig controls singleton delete reset behavior.
type DeleteConfig struct {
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
	Name          string                     `yaml:"name"`
	Kind          string                     `yaml:"kind"` // "singleton"
	TypeName      string                     `yaml:"type_name"`
	ModelName     string                     `yaml:"model_name"`
	Output        string                     `yaml:"output"`
	DisplayName   string                     `yaml:"display_name"`
	Description   string                     `yaml:"description"`
	SingletonID   string                     `yaml:"singleton_id"`
	IDFromParam   string                     `yaml:"id_from_param"`
	IDDescription string                     `yaml:"id_description"`
	ProjectScoped bool                       `yaml:"project_scoped"`
	Import        ImportConfig               `yaml:"import"`
	Read          OperationRef               `yaml:"read"`
	Update        *OperationRef              `yaml:"update"`
	Delete        *DeleteConfig              `yaml:"delete"`
	Attributes    map[string]AttributeConfig `yaml:"attributes"`
	Order         []string                   `yaml:"attribute_order"`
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
		if r.Kind != "singleton" {
			return fmt.Errorf("resources[%q]: kind must be \"singleton\", got %q", r.Name, r.Kind)
		}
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
		case "", "lowercase_uuid", "non_empty":
		default:
			return fmt.Errorf("%s.attributes[%q]: unsupported validator %q (expected \"lowercase_uuid\" or \"non_empty\")", owner, name, ac.Validator)
		}
	}
	return nil
}
