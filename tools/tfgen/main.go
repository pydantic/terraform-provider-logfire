// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	specPath := flag.String("spec", "../openapi/api.json", "Path to OpenAPI 3.1 JSON spec")
	configPath := flag.String("config", "../openapi/resources.yaml", "Path to tfgen resource manifest YAML")
	repoRoot := flag.String("repo-root", "..", "Repository root directory for generated output paths")
	checkOnly := flag.Bool("check", false, "Exit non-zero if generated files differ from disk without writing")
	flag.Parse()

	if err := run(*specPath, *configPath, *repoRoot, *checkOnly); err != nil {
		fmt.Fprintf(os.Stderr, "tfgen: %v\n", err)
		os.Exit(1)
	}
}

func run(specPath, configPath, repoRoot string, checkOnly bool) error {
	spec, err := loadOpenAPISpec(specPath)
	if err != nil {
		return err
	}
	manifest, err := loadManifest(configPath)
	if err != nil {
		return err
	}
	files, err := generateAll(spec, manifest)
	if err != nil {
		return err
	}

	var drifted []string
	for _, f := range files {
		dest := filepath.Join(repoRoot, f.RelPath)
		if checkOnly {
			existing, err := os.ReadFile(dest)
			if err != nil || !bytes.Equal(existing, f.Content) {
				drifted = append(drifted, f.RelPath)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("create dir for %s: %w", dest, err)
		}
		if err := os.WriteFile(dest, f.Content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dest, err)
		}
	}

	if checkOnly && len(drifted) > 0 {
		return fmt.Errorf("generated files out of date: %v (run 'make generate-resources')", drifted)
	}
	return nil
}
