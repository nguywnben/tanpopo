// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package builtin

import (
	"regexp"
	"testing"
)

var hex64Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// FND-010: every builtin package carries a deterministic tree pin
// resolvable via TrustedBuiltinTreeSHA256 and enforced through
// StageInstallRequest.ExpectedTreeMerkleSHA256.
func TestBuiltinTreePins(t *testing.T) {
	t.Parallel()
	cat1, err := NewCatalog()
	if err != nil {
		t.Fatalf("NewCatalog: %v", err)
	}
	cat2, err := NewCatalog()
	if err != nil {
		t.Fatalf("NewCatalog 2: %v", err)
	}
	pkgs1 := cat1.Packages()
	pkgs2 := cat2.Packages()
	if len(pkgs1) != len(pkgs2) {
		t.Fatalf("package count mismatch")
	}
	for i := range pkgs1 {
		if !hex64Re.MatchString(pkgs1[i].TreeMerkleSHA256) {
			t.Fatalf("package %s tree pin invalid: %q", pkgs1[i].PackageID, pkgs1[i].TreeMerkleSHA256)
		}
		if pkgs1[i].TreeMerkleSHA256 != pkgs2[i].TreeMerkleSHA256 {
			t.Fatalf("non-deterministic tree for %s", pkgs1[i].PackageID)
		}
		pin, ok := cat1.TrustedBuiltinTreeSHA256(pkgs1[i].SourceURI)
		if !ok || pin != pkgs1[i].TreeMerkleSHA256 {
			t.Fatalf("TrustedBuiltinTreeSHA256(%s) = %q,%v want %q", pkgs1[i].SourceURI, pin, ok, pkgs1[i].TreeMerkleSHA256)
		}
		req, cleanup, rerr := cat1.ResolveStageRequest(pkgs1[i].SourceURI, pkgs1[i].ArchiveSHA256, nil)
		if rerr != nil {
			t.Fatalf("ResolveStageRequest(%s): %v", pkgs1[i].SourceURI, rerr)
		}
		if req.ExpectedTreeMerkleSHA256 != pkgs1[i].TreeMerkleSHA256 {
			t.Fatalf("stage request pin = %q want %q", req.ExpectedTreeMerkleSHA256, pkgs1[i].TreeMerkleSHA256)
		}
		if cleanup != nil {
			cleanup()
		}
	}
	if _, ok := cat1.TrustedBuiltinTreeSHA256("tanpopo-builtin://nope.tpkg"); ok {
		t.Fatalf("expected miss for unknown builtin URI")
	}
}
