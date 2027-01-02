// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package port

import (
	"errors"
	"strings"
	"testing"
)

// Expected digests computed independently with Python hashlib:
//
//	sha256(b'tanpopo:witness:org:v1:org_test1')
//	sha256(b'tanpopo:witness:project:v1:org_test1:prj_test1')
//	sha256(b'tanpopo:witness:org:v1:org_legacy1') (PG legacy-upgrade oracle)
func TestWitnessDigestVectors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"org", WitnessOrgDigest("org_test1"), "hmac-sha256:4c9d793023ddd5010a8e7857e8720a0f6065f2d16e58b1d6275d1ed02090f110"},
		{"project", WitnessProjectDigest("org_test1", "prj_test1"), "hmac-sha256:fff6c0b0b2d5b50f450e767438d02bfc8247ee659c102cce98c8c5a3d347d012"},
		{"legacy-org", WitnessOrgDigest("org_legacy1"), "hmac-sha256:fd38e27b6e3a2f7775e66c95ae2f47fdb87811e35590c6108f542f3badfaf5ec"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, tc.got, tc.want)
		}
		if !ValidWitnessOrgDigest(tc.got) || !ValidWitnessProjectDigest(tc.got) {
			t.Errorf("%s: digest %q fails format validation", tc.name, tc.got)
		}
	}
	// Domain separation: org and project digests for the same ids differ.
	if WitnessOrgDigest("org_test1") == WitnessProjectDigest("org_test1", "org_test1") {
		t.Error("org/project digest domains collide")
	}
	for _, bad := range []string{
		"",
		"hmac-sha256:xyz",
		"sha256:" + strings.Repeat("a", 64),
		"hmac-sha256:" + strings.Repeat("A", 64), // uppercase hex rejected
		"hmac-sha256:" + strings.Repeat("a", 63),
		"hmac-sha256:" + strings.Repeat("a", 65),
	} {
		if ValidWitnessOrgDigest(bad) {
			t.Errorf("invalid digest %q accepted", bad)
		}
	}
}

func TestPoolRoleClassification(t *testing.T) {
	t.Parallel()
	for _, r := range []PoolRole{PoolRoleDataPlane, PoolRoleControlTenant, PoolRoleControlOps, PoolRoleMigrator, PoolRoleDefiner} {
		if !r.Valid() {
			t.Errorf("role %q should be valid", r)
		}
	}
	if !PoolRoleDataPlane.IsServingPool() || !PoolRoleControlTenant.IsServingPool() || !PoolRoleControlOps.IsServingPool() {
		t.Error("serving pool roles misclassified")
	}
	if PoolRoleMigrator.IsServingPool() || PoolRoleDefiner.IsServingPool() {
		t.Error("non-serving roles misclassified as serving pools")
	}
	if PoolRole("tanpopo_app").Valid() || PoolRole("").Valid() || PoolRole("postgres").Valid() {
		t.Error("legacy/unknown roles must not validate in the 5-role topology")
	}
	if !errors.Is(ErrWrongPoolRole, ErrWrongPoolRole) || ErrWrongPoolRole == nil {
		t.Error("ErrWrongPoolRole sentinel broken")
	}
	if ErrRestoreTombstoneWitnessInvalid == nil {
		t.Error("ErrRestoreTombstoneWitnessInvalid sentinel missing")
	}
}
