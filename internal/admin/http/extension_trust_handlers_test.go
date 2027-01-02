// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// AC-108-02: requests beyond the instance ceiling
// (TANPOPO_MAX_RELAXED_PLUGIN_TRUST=PRIVATE_ENTERPRISE) fail 403
// instance_trust_ceiling_exceeded; within-ceiling values map to
// the stored domain.
func TestTPIMP0054InstanceTrustCeiling(t *testing.T) {
	orig := maxRelaxedPluginTrustEnv
	t.Cleanup(func() { maxRelaxedPluginTrustEnv = orig })

	cases := []struct {
		name       string
		ceiling    string
		requested  string
		wantStatus int
		wantStored string
	}{
		{"beyond ceiling unverified", "PRIVATE_ENTERPRISE", "UNVERIFIED", http.StatusForbidden, ""},
		{"beyond ceiling community", "PRIVATE_ENTERPRISE", "COMMUNITY_REVIEWED", http.StatusForbidden, ""},
		{"at ceiling enterprise", "PRIVATE_ENTERPRISE", "PRIVATE_ENTERPRISE", http.StatusOK, "VERIFIED_OR_ENTERPRISE_SIGNED"},
		{"strict stored within", "PRIVATE_ENTERPRISE", "OFFICIAL_ONLY", http.StatusOK, "OFFICIAL_ONLY"},
		{"default ceiling permissive", "", "ANY_APPROVED", http.StatusOK, "ANY_APPROVED"},
		{"five-tier unverified stored", "", "UNVERIFIED", http.StatusOK, "ANY_APPROVED"},
		{"rank4 collapses to ANY_APPROVED (documented)", "", "COMMUNITY_REVIEWED", http.StatusOK, "ANY_APPROVED"},
		{"invalid tier", "", "BOGUS_TIER", http.StatusBadRequest, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			maxRelaxedPluginTrustEnv = func() string { return tc.ceiling }
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/admin/v1/organizations/org_1/extension-policies", strings.NewReader(`{}`))
			stored, ok := enforceExtensionTrustCeiling(rec, req, tc.requested)
			if tc.wantStatus == http.StatusOK {
				if !ok || stored != tc.wantStored {
					t.Fatalf("ok=%v stored=%q want %q (body=%s)", ok, stored, tc.wantStored, rec.Body.String())
				}
				return
			}
			if ok {
				t.Fatalf("expected rejection, got stored=%q", stored)
			}
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusForbidden && !strings.Contains(rec.Body.String(), "instance_trust_ceiling_exceeded") {
				t.Fatalf("expected instance_trust_ceiling_exceeded code, body=%s", rec.Body.String())
			}
		})
	}
}
