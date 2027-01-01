// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	airgapbundle "github.com/nguywnben/tanpopo/internal/cli/bundle"
	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/extension/registry"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const tpimp0089Ref40 = "0123456789abcdef0123456789abcdef01234567"

// TP-IMP-0089 (FEAT-110/AC-110-01..03): extension-source registration
// validates immutable pinning per kind over HTTP.
func TestTPIMP0089ExtensionSourceRegistrationOverHTTP(t *testing.T) {
	e := newTP0088Env(t)
	cases := []struct {
		name       string
		body       map[string]any
		wantStatus int
		wantSubstr string
	}{
		{"git pinned", map[string]any{"source_kind": "GIT_COMMIT_PINNED", "uri": "git+https://gitlab.internal/packs.git//eu?ref=" + tpimp0089Ref40}, http.StatusCreated, "GIT_COMMIT_PINNED"},
		{"git branch prohibited", map[string]any{"source_kind": "GIT_COMMIT_PINNED", "uri": "git+https://gitlab.internal/packs.git//eu?ref=main"}, http.StatusUnprocessableEntity, "mutable_git_ref_prohibited"},
		{"oci pinned", map[string]any{"source_kind": "OCI_REGISTRY", "uri": "oci://harbor.corp.internal/tanpopo/acme@sha256:" + strings.Repeat("a", 64)}, http.StatusCreated, "OCI_REGISTRY"},
		{"oci unpinned", map[string]any{"source_kind": "OCI_REGISTRY", "uri": "oci://harbor.corp.internal/tanpopo/acme:latest"}, http.StatusBadRequest, "unpinned_source_reference"},
		{"mirror pinned", map[string]any{"source_kind": "ENTERPRISE_MIRROR", "uri": "https://mirror.corp.internal/acme.tpkg", "expected_sha256": strings.Repeat("b", 64)}, http.StatusCreated, "ENTERPRISE_MIRROR"},
		{"mirror unpinned", map[string]any{"source_kind": "ENTERPRISE_MIRROR", "uri": "https://mirror.corp.internal/acme.tpkg"}, http.StatusBadRequest, "invalid_request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := e.do(t, e.opTok, http.MethodPost, "/admin/v1/extension-sources", "", tc.body)
			if code != tc.wantStatus || !strings.Contains(string(body), tc.wantSubstr) {
				t.Fatalf("status=%d body=%s, want %d containing %q", code, body, tc.wantStatus, tc.wantSubstr)
			}
		})
	}
}

func (e *tp0088Env) doBytes(t *testing.T, tok, path string, body []byte) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Tanpopo-Org-ID", e.orgID)
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	e.h.srv.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func tpimp0089SignFeed(t *testing.T, kind registry.FeedKind, serial int64, expiresAt time.Time, entries []byte, keyID string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	payloadRaw, _ := json.Marshal(registry.FeedPayload{VersionSerial: serial, ExpiresAt: expiresAt.UTC(), Entries: entries})
	signingInput := append([]byte("tanpopo:marketplace:"+string(kind)+":v1\x00"), payloadRaw...)
	envRaw, _ := json.Marshal(registry.SignedFeed{
		Payload:   payloadRaw,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, signingInput)),
		KeyID:     keyID,
	})
	return envRaw
}

func tpimp0089MakeTPKG(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// tpimp0089ExportBundle builds a signed .tpbundle fixture aligned to
// the harness fake clock and returns its bytes plus the trust-root
// public key path.
func tpimp0089ExportBundle(t *testing.T, e *tp0088Env, revSerial int64) ([]byte, string, ed25519.PrivateKey, string) {
	t.Helper()
	ctx := context.Background()
	now := e.h.fk.Now().UTC()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pubDER, _ := x509.MarshalPKIXPublicKey(pub)
	privDER, _ := x509.MarshalPKCS8PrivateKey(priv)
	pubPath := filepath.Join(dir, "trust-root.pub")
	privPath := filepath.Join(dir, "trust-root.key")
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestYAML := "contract_version: \"0.2\"\nid: \"@acme/offline-adapter\"\nname: \"Acme Offline Adapter\"\nversion: \"1.0.0\"\nkind: \"provider_adapter\"\nexecution_tier: \"tier_declarative\"\ndescription: \"Hermetic test extension\"\nlicense: \"Apache-2.0\"\ncapabilities:\n  - \"provider.chat_completions\"\npermissions:\n  egress:\n    allowed_hosts: [\"api.internal.example\"]\n    require_tls: true\n    allow_private_ip: false\nadapter:\n  protocol: \"openai\"\n  base_url: \"https://api.internal.example/v1\"\n  chat_completions_path: \"/chat/completions\"\n  auth:\n    mode: \"bearer\"\n    secret_slot: \"api_key\"\n"
	tpkgBytes := tpimp0089MakeTPKG(t, map[string][]byte{"manifest.yaml": []byte(manifestYAML)})
	sum := sha256.Sum256(tpkgBytes)
	tpkgSHA := hex.EncodeToString(sum[:])
	pkgDir := filepath.Join(dir, "packages")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "acme-offline-adapter.tpkg"), tpkgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	lf := lockfile.NewEmpty(now)
	lf.Extensions["@acme/offline-adapter"] = lockfile.LockedEntry{
		Version: "1.0.0", Origin: "tanpopo-local://acme-offline-adapter.tpkg",
		ArtifactSHA256: tpkgSHA, ContractVersion: "0.2", TrustTier: trust.TierVerified,
		ExecutionTier: "DECLARATIVE_T1",
		ApprovedPermissions: lockfile.ApprovedPermissions{
			ApprovedBy: "sec@acme.test", ApprovedAt: now.Format(time.RFC3339),
			AllowedHosts: []string{"api.internal.example"}, RequireTLS: true, SecretSlots: []string{"api_key"},
		},
	}
	lockPath := filepath.Join(dir, "tanpopo.lock")
	lockBytes, merr := lf.MarshalDeterministic()
	if merr != nil {
		t.Fatal(merr)
	}
	if err := os.WriteFile(lockPath, lockBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	keyID := trust.PublicKeyFingerprint(pub)
	idxEntries, _ := json.Marshal([]registry.IndexEntry{{
		PackageSlug: "@acme/offline-adapter", Version: "1.0.0", Digest: tpkgSHA,
		OCIURI: "oci://harbor.corp.internal/tanpopo-extensions/acme-offline@sha256:" + tpkgSHA,
	}})
	idxPath := filepath.Join(dir, "index.json")
	if err := os.WriteFile(idxPath, tpimp0089SignFeed(t, registry.FeedIndex, 10, now.Add(24*time.Hour), idxEntries, keyID, priv), 0o644); err != nil {
		t.Fatal(err)
	}
	revEntries, _ := json.Marshal([]registry.RevocationEntry{{
		PackageSlug: "@bad/revoked-ext", VersionOrSHA256: "0.9.0", Severity: "CRITICAL", Reason: "malicious exfiltration",
	}})
	revPath := filepath.Join(dir, "revocations.json")
	if err := os.WriteFile(revPath, tpimp0089SignFeed(t, registry.FeedRevocation, revSerial, now.Add(48*time.Hour), revEntries, keyID, priv), 0o644); err != nil {
		t.Fatal(err)
	}
	sbomPath := filepath.Join(dir, "bom.cdx.json")
	if err := os.WriteFile(sbomPath, []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	outBundle := filepath.Join(dir, "bundle.tpbundle")
	if _, err := airgapbundle.ExportBundle(ctx, airgapbundle.ExportOptions{
		LockfilePath: lockPath, PackagesDir: pkgDir, SigningKeyPath: privPath, PublicKeyPath: pubPath,
		IndexFeedPath: idxPath, RevocationFeedPath: revPath, SBOMPaths: []string{sbomPath},
		OutputPath: outBundle, TanpopoVersion: "1.0.0", Now: func() time.Time { return now },
	}); err != nil {
		t.Fatalf("ExportBundle: %v", err)
	}
	body, err := os.ReadFile(outBundle)
	if err != nil {
		t.Fatal(err)
	}
	return body, pubPath, priv, keyID
}

// tpimp0089MutateManifestPath rewrites the first manifest artifact
// path to a traversal value inside a zstd-compressed .tpbundle.
func tpimp0089MutateManifestPath(t *testing.T, bundleBytes []byte, newPath string, priv ed25519.PrivateKey, keyID string) []byte {
	t.Helper()
	zr, err := zstd.NewReader(bytes.NewReader(bundleBytes))
	if err != nil {
		t.Fatal(err)
	}
	rawTar, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(rawTar))
	type entry struct {
		name string
		body []byte
	}
	var entries []entry
	var mutatedManifest []byte
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, rerr := io.ReadAll(tr)
		if rerr != nil {
			t.Fatal(err)
		}
		if hdr.Name == "bundle-manifest.json" {
			var manifest map[string]any
			if jerr := json.Unmarshal(body, &manifest); jerr != nil {
				t.Fatal(jerr)
			}
			artifacts, _ := manifest["artifacts"].([]any)
			mutated := false
			for _, a := range artifacts {
				m := a.(map[string]any)
				if strings.HasSuffix(m["path"].(string), ".tpkg") {
					m["path"] = newPath
					mutated = true
					break
				}
			}
			if !mutated {
				t.Fatal("no .tpkg artifact in manifest")
			}
			body, jerr := json.Marshal(manifest)
			if jerr != nil {
				t.Fatal(jerr)
			}
			mutatedManifest = body
			entries = append(entries, entry{name: hdr.Name, body: body})
			continue
		}
		if hdr.Name == "bundle-manifest.sig" {
			sigBody, serr := json.Marshal(map[string]string{
				"algorithm": "ed25519",
				"key_id":    keyID,
				"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte("tanpopo:airgap-bundle:v1\x00"), mutatedManifest...))),
			})
			if serr != nil {
				t.Fatal(serr)
			}
			entries = append(entries, entry{name: hdr.Name, body: sigBody})
			continue
		}
		entries = append(entries, entry{name: hdr.Name, body: body})
	}
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for _, ent := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: ent.name, Mode: 0o644, Size: int64(len(ent.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(ent.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw, err := zstd.NewWriter(&out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(tarBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func tpimp0089CursorCount(t *testing.T, e *tp0088Env) int {
	t.Helper()
	var n int
	if err := e.h.st.RawDB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM marketplace_feed_cursors`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TP-IMP-0089 (FEAT-111/AC-111-01..03): streaming bundle import over
// HTTP — dry-run preview writes nothing, real import applies feeds +
// SYSTEM bundle.imported audit, replay fails 409, traversal fails 422.
func TestTPIMP0089BundleImportOverHTTP(t *testing.T) {
	e := newTP0088Env(t)
	bundleBytes, pubPath, priv, keyID := tpimp0089ExportBundle(t, e, 4)
	t.Setenv("TANPOPO_TRUST_ROOT_PUB", pubPath)

	// Dry-run preview: verified, zero writes.
	code, body := e.doBytes(t, e.opTok, "/admin/v1/extensions/bundles/import?dry_run=true", bundleBytes)
	if code != http.StatusOK || !strings.Contains(string(body), `"status":"DRY_RUN"`) {
		t.Fatalf("dry-run status=%d body=%s", code, body)
	}
	if n := tpimp0089CursorCount(t, e); n != 0 {
		t.Fatalf("dry-run must not write cursors, count=%d", n)
	}

	// Real import applies feeds and audits bundle.imported.
	code, body = e.doBytes(t, e.opTok, "/admin/v1/extensions/bundles/import", bundleBytes)
	if code != http.StatusOK || !strings.Contains(string(body), `"status":"IMPORTED"`) {
		t.Fatalf("import status=%d body=%s", code, body)
	}
	var audited int
	if err := e.h.st.RawDB().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM audit_events WHERE event_type = 'bundle.imported'`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited < 1 {
		t.Fatalf("bundle.imported audit rows = %d, want >=1", audited)
	}

	// Replay fails closed with 409 before any write.
	code, body = e.doBytes(t, e.opTok, "/admin/v1/extensions/bundles/import", bundleBytes)
	if code != http.StatusConflict || !strings.Contains(string(body), "bundle_rollback_detected") {
		t.Fatalf("replay status=%d body=%s, want 409 bundle_rollback_detected", code, body)
	}

	// Traversal entry fails closed with 422 archive_path_traversal.
	evil := tpimp0089MutateManifestPath(t, bundleBytes, "../../etc/passwd", priv, keyID)
	code, body = e.doBytes(t, e.opTok, "/admin/v1/extensions/bundles/import", evil)
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(body), "archive_path_traversal") {
		t.Fatalf("traversal status=%d body=%s, want 422 archive_path_traversal", code, body)
	}
}

// TP-IMP-0089/SA-H1: in multi-tenant deployments a non-instance-operator
// principal holding extension:stage in one org must NOT mutate global
// bundle-import state or register extension sources (403 gate parity
// with stage-install).
func TestTPIMP0089BundleImportMultiTenantOperatorGate(t *testing.T) {
	e := newTP0088Env(t)
	ctx := context.Background()
	org2, err := e.h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "mkt89-org2", DisplayName: "Mkt89 Org2"})
	if err != nil {
		t.Fatal(err)
	}
	// Org2 member (DEVELOPER binding resolves the org) plus org-scoped
	// OPERATOR role (passes extension:stage authorization for org2),
	// but IsOperator (instance scope) is false, so the gate must deny.
	e.h.registerBearerToken("tok_mkt89_org2op", &rbac.Actor{
		PrincipalID:     "prc_mkt89_org2op",
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings: []rbac.RoleBinding{
			{OrgID: &org2.ID, ScopeType: rbac.ScopeOrg, ScopeID: org2.ID, RoleName: rbac.RoleDeveloper},
			{OrgID: &org2.ID, ScopeType: rbac.ScopeOrg, ScopeID: org2.ID, RoleName: rbac.RoleOperator},
		},
	})
	bundleBytes, pubPath, _, _ := tpimp0089ExportBundle(t, e, 4)
	t.Setenv("TANPOPO_TRUST_ROOT_PUB", pubPath)
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/extensions/bundles/import?dry_run=true", bytes.NewReader(bundleBytes))
	req.Header.Set("Authorization", "Bearer tok_mkt89_org2op")
	req.Header.Set("X-Tanpopo-Org-ID", org2.ID)
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	e.h.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "insufficient_role_permission") {
		t.Fatalf("multi-tenant bundle import gate: status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	// Extension-source registration is gated identically.
	srcReq := httptest.NewRequest(http.MethodPost, "/admin/v1/extension-sources", strings.NewReader(`{"source_kind":"GIT_COMMIT_PINNED","uri":"git+https://gitlab.internal/packs.git?ref=`+tpimp0089Ref40+`"}`))
	srcReq.Header.Set("Authorization", "Bearer tok_mkt89_org2op")
	srcReq.Header.Set("X-Tanpopo-Org-ID", org2.ID)
	srcReq.Header.Set("Content-Type", "application/json")
	srcRec := httptest.NewRecorder()
	e.h.srv.ServeHTTP(srcRec, srcReq)
	if srcRec.Code != http.StatusForbidden || !strings.Contains(srcRec.Body.String(), "insufficient_role_permission") {
		t.Fatalf("multi-tenant source register gate: status=%d body=%s, want 403", srcRec.Code, srcRec.Body.String())
	}
}
