// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"errors"
	"testing"
)

// DEV-0085-D manifest schema: compatibility.abiVersion declares the guest
// ABI ("1.0" | "1.1") that ingress builders propagate into the Tier-2 wasm
// runtime and Tier-3 sidecar client. Absent preserves legacy pass-through
// for pre-0085 manifests; any other value fails closed at staging time.
func dev0085dManifestYAML(abiVersion string) string {
	abiLine := ""
	if abiVersion != "" {
		abiLine = "  abiVersion: \"" + abiVersion + "\"\n"
	}
	return `apiVersion: tanpopo.dev/extension/v1alpha1
kind: ExtensionManifest
metadata:
  id: "@acme/dev0085d"
  name: "DEV-0085-D Probe"
  version: "1.0.0"
  license: "Apache-2.0"
compatibility:
  contractVersion: "0.1"
  coreVersionRange: ">=0.1.0"
` + abiLine + `runtime:
  tier: "declarative"
capabilities:
  - type: "provider_adapter"
    adapterSlug: "acme-dev0085d"
    supportedDialects: ["openai_compatible"]
permissions:
  networkEgress:
    allowedHosts:
      - "127.0.0.1"
    allowPrivateIp: true
    requireTls: false
  hooks:
    - "provider:transform_request"
`
}

func TestDEV0085DManifestABIVersionDeclared(t *testing.T) {
	vm, err := ParseAndValidateManifest([]byte(dev0085dManifestYAML("1.1")), DefaultValidationPolicy(), nil)
	if err != nil {
		t.Fatalf("manifest with abiVersion 1.1 must validate, got %v", err)
	}
	if vm.Manifest.Compatibility.ABIVersion != "1.1" {
		t.Fatalf("compatibility.abiVersion must round-trip, got %q", vm.Manifest.Compatibility.ABIVersion)
	}
}

func TestDEV0085DManifestABIVersionLegacy10(t *testing.T) {
	vm, err := ParseAndValidateManifest([]byte(dev0085dManifestYAML("1.0")), DefaultValidationPolicy(), nil)
	if err != nil {
		t.Fatalf("manifest with abiVersion 1.0 must validate, got %v", err)
	}
	if vm.Manifest.Compatibility.ABIVersion != "1.0" {
		t.Fatalf("compatibility.abiVersion must round-trip, got %q", vm.Manifest.Compatibility.ABIVersion)
	}
}

func TestDEV0085DManifestABIVersionUnsupportedFailsClosed(t *testing.T) {
	_, err := ParseAndValidateManifest([]byte(dev0085dManifestYAML("9.9")), DefaultValidationPolicy(), nil)
	if err == nil {
		t.Fatal("manifest with unsupported abiVersion 9.9 must be rejected at staging time")
	}
	if !errors.Is(err, ErrManifestInvalid) {
		t.Fatalf("unsupported abiVersion must fail with ErrManifestInvalid, got %v", err)
	}
}

func TestDEV0085DManifestABIVersionPaddedStoredTrimmed(t *testing.T) {
	vm, err := ParseAndValidateManifest([]byte(dev0085dManifestYAML(" 1.1 ")), DefaultValidationPolicy(), nil)
	if err != nil {
		t.Fatalf("padded abiVersion must validate, got %v", err)
	}
	if vm.Manifest.Compatibility.ABIVersion != "1.1" {
		t.Fatalf("stored abiVersion must be trimmed, got %q", vm.Manifest.Compatibility.ABIVersion)
	}
}

func TestDEV0085DManifestABIVersionAbsentLegacy(t *testing.T) {
	vm, err := ParseAndValidateManifest([]byte(dev0085dManifestYAML("")), DefaultValidationPolicy(), nil)
	if err != nil {
		t.Fatalf("pre-0085 manifest without abiVersion must keep validating, got %v", err)
	}
	if vm.Manifest.Compatibility.ABIVersion != "" {
		t.Fatalf("absent abiVersion must stay empty (legacy pass-through), got %q", vm.Manifest.Compatibility.ABIVersion)
	}
}
