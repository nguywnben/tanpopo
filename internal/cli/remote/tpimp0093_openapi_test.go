// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestVerbTableBindsOnlyExistingOpenAPIOperations guards ruling Q4: every
// verb spec must bind an operation that exists in openapi/admin-v1.yaml.
// Invented bindings (e.g. GET on an item path the API does not expose)
// fail here instead of shipping as success stubs.
func TestVerbTableBindsOnlyExistingOpenAPIOperations(t *testing.T) {
	root := e2eRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "openapi", "admin-v1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	operations := map[string]bool{}
	for path, methods := range doc.Paths {
		for method := range methods {
			operations[strings.ToUpper(method)+" "+path] = true
		}
	}
	specs := []verbSpec{}
	specs = append(specs, keyWriteSpecs()...)
	specs = append(specs, connectionWriteSpecs()...)
	specs = append(specs, modelWriteSpecs()...)
	specs = append(specs, routeWriteSpecs()...)
	specs = append(specs, budgetWriteSpecs()...)
	// Inline list spec registered in commands.go for the key group.
	specs = append(specs, verbSpec{Method: http.MethodGet, Path: "/admin/v1/virtual-keys", List: true})
	if len(specs) == 0 {
		t.Fatal("no verb specs collected")
	}
	for _, spec := range specs {
		if !operations[spec.Method+" "+spec.Path] {
			t.Errorf("verb %q binds missing OpenAPI operation %s %s", spec.Use, spec.Method, spec.Path)
		}
	}
}
