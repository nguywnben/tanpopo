// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package bundle

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/registry"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

type tpimp0089Fixture struct {
	pub                                 ed25519.PublicKey
	priv                                ed25519.PrivateKey
	pubPath, privPath, lockPath, pkgDir string
	idxPath, sbomPath                   string
	now                                 time.Time
}

func tpimp0089NewFixture(t *testing.T) *tpimp0089Fixture {
	t.Helper()
	pub, priv, pubPath, privPath, lockPath, pkgDir, idxPath, _, sbomPath, now := buildSignedTestFixtures(t, 48*time.Hour)
	return &tpimp0089Fixture{pub: pub, priv: priv, pubPath: pubPath, privPath: privPath, lockPath: lockPath, pkgDir: pkgDir, idxPath: idxPath, sbomPath: sbomPath, now: now}
}

func (f *tpimp0089Fixture) revFeedPath(t *testing.T, revSerial int64) string {
	t.Helper()
	entries, _ := json.Marshal([]registry.RevocationEntry{{
		PackageSlug: "@bad/revoked-ext", VersionOrSHA256: "0.9.0", Severity: "CRITICAL", Reason: "malicious exfiltration",
	}})
	revPath := filepath.Join(t.TempDir(), "revocations.json")
	if err := os.WriteFile(revPath, signFeedEnvelope(t, registry.FeedRevocation, revSerial, f.now.Add(48*time.Hour), entries, trust.PublicKeyFingerprint(f.pub), f.priv), 0o644); err != nil {
		t.Fatal(err)
	}
	return revPath
}

func (f *tpimp0089Fixture) exportBundle(t *testing.T, revSerial int64) string {
	t.Helper()
	ctx := context.Background()
	outBundle := filepath.Join(t.TempDir(), "bundle.tpbundle")
	if _, err := ExportBundle(ctx, ExportOptions{
		LockfilePath: f.lockPath, PackagesDir: f.pkgDir, SigningKeyPath: f.privPath, PublicKeyPath: f.pubPath,
		IndexFeedPath: f.idxPath, RevocationFeedPath: f.revFeedPath(t, revSerial), SBOMPaths: []string{f.sbomPath},
		OutputPath: outBundle, TanpopoVersion: "1.0.0", Now: func() time.Time { return f.now },
	}); err != nil {
		t.Fatalf("ExportBundle revSerial=%d: %v", revSerial, err)
	}
	return outBundle
}

func tpimp0089SeededDB(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "tanpopo.db")
	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	return dbPath
}

func tpimp0089DBSerial(t *testing.T, dbPath, kind string) int64 {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var serial int64
	if err := st.RawDB().QueryRowContext(ctx, `SELECT version_serial FROM marketplace_feed_cursors WHERE feed_kind = ?`, kind).Scan(&serial); err != nil {
		return 0
	}
	return serial
}

// TP-IMP-0089 (FEAT-111/AC-111-03): --dry-run verifies and previews
// (serials, packages, revocations) with zero dest/DB writes.
func TestTPIMP0089BundleImportDryRunPreview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := tpimp0089NewFixture(t)
	bundlePath := f.exportBundle(t, 4)
	dbPath := tpimp0089SeededDB(t)
	destDir := filepath.Join(t.TempDir(), "airgap-dry")
	res, err := ImportBundle(ctx, ImportOptions{
		BundlePath: bundlePath, PublicKeyPath: f.pubPath, DestDir: destDir, DBPath: dbPath,
		DryRun: true, Now: func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatalf("dry-run import: %v", err)
	}
	if !res.DryRun || res.IndexSerial != 10 || res.RevocationSerial != 4 {
		t.Fatalf("unexpected dry-run preview: %+v", res)
	}
	if len(res.ExtensionSlugs) != 1 || res.ExtensionSlugs[0] != "@acme/offline-adapter" {
		t.Fatalf("preview slugs = %v", res.ExtensionSlugs)
	}
	if len(res.RevocationEntries) != 1 || res.RevocationEntries[0].PackageSlug != "@bad/revoked-ext" {
		t.Fatalf("preview revocations = %+v", res.RevocationEntries)
	}
	if _, err := os.Stat(destDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create dest dir (stat err=%v)", err)
	}
	if s := tpimp0089DBSerial(t, dbPath, "revocations"); s != 0 {
		t.Fatalf("dry-run must not advance DB serial, got %d", s)
	}
}

// TP-IMP-0089 (FEAT-111/AC-111-02): replayed bundle serial fails closed
// BEFORE any DB transaction or dest write (409 class at HTTP layer).
func TestTPIMP0089BundleImportRollbackBeforeWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := tpimp0089NewFixture(t)
	bundlePath := f.exportBundle(t, 4)
	lowPath := f.exportBundle(t, 3)
	dbPath := tpimp0089SeededDB(t)
	destDir := filepath.Join(t.TempDir(), "airgap")
	if _, err := ImportBundle(ctx, ImportOptions{
		BundlePath: bundlePath, PublicKeyPath: f.pubPath, DestDir: destDir, DBPath: dbPath,
		Now: func() time.Time { return f.now },
	}); err != nil {
		t.Fatalf("initial import: %v", err)
	}
	dest2 := filepath.Join(t.TempDir(), "airgap-replay")
	_, err := ImportBundle(ctx, ImportOptions{
		BundlePath: lowPath, PublicKeyPath: f.pubPath, DestDir: dest2, DBPath: dbPath,
		Now: func() time.Time { return f.now },
	})
	if !errors.Is(err, registry.ErrFeedRollback) {
		t.Fatalf("replayed serial: expected ErrFeedRollback, got %v", err)
	}
	if s := tpimp0089DBSerial(t, dbPath, "revocations"); s != 4 {
		t.Fatalf("DB serial mutated on rollback import: %d", s)
	}
	if _, serr := os.Stat(dest2); !os.IsNotExist(serr) {
		t.Fatalf("rollback import must not create dest dir (stat err=%v)", serr)
	}
}

// TP-IMP-0089 (FEAT-111/AC-111-03): explicit
// --bundle-oci-mirror-root beats the env fallback, and also works as
// the sole mirror selector (plain local mirror root).
func TestTPIMP0089BundleOCIMirrorRootPrecedence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := tpimp0089NewFixture(t)
	bundlePath := f.exportBundle(t, 4)
	envRoot := filepath.Join(t.TempDir(), "env-root")
	flagRoot := filepath.Join(t.TempDir(), "flag-root")
	res, err := ImportBundle(ctx, ImportOptions{
		BundlePath: bundlePath, PublicKeyPath: f.pubPath,
		DestDir:  filepath.Join(t.TempDir(), "airgap"),
		MirrorTo: "oci://harbor.corp.internal/tanpopo-extensions", BundleOCIMirrorRoot: flagRoot,
		Now: func() time.Time { return f.now },
		LookupEnv: func(k string) (string, bool) {
			if k == "TANPOPO_BUNDLE_OCI_MIRROR_ROOT" {
				return envRoot, true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatalf("mirror precedence import: %v", err)
	}
	want := filepath.Join(flagRoot, "harbor.corp.internal", "tanpopo-extensions", "tanpopo.lock")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("flag mirror root artifact missing %q (res.MirrorDir=%q): %v", want, res.MirrorDir, err)
	}
	if _, err := os.Stat(filepath.Join(envRoot, "harbor.corp.internal")); !os.IsNotExist(err) {
		t.Fatalf("env mirror root must stay untouched when flag set (stat err=%v)", err)
	}
	rootOnly := filepath.Join(t.TempDir(), "root-only")
	res2, err := ImportBundle(ctx, ImportOptions{
		BundlePath: bundlePath, PublicKeyPath: f.pubPath,
		DestDir: filepath.Join(t.TempDir(), "airgap2"), BundleOCIMirrorRoot: rootOnly,
		Now: func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatalf("root-only import: %v", err)
	}
	if res2.MirrorDir != rootOnly {
		t.Fatalf("root-only MirrorDir = %q, want %q", res2.MirrorDir, rootOnly)
	}
	if _, err := os.Stat(filepath.Join(rootOnly, "tanpopo.lock")); err != nil {
		t.Fatalf("root-only mirrored lockfile missing: %v", err)
	}
}

// TP-IMP-0089 (FEAT-111/BR-111-02): remote CLI parity — --admin-url
// POSTs the bundle to the Control Plane import endpoint with a bearer
// token; missing token and plain-http off-loopback fail closed locally.
func TestTPIMP0089BundleRemoteAdminURL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := tpimp0089NewFixture(t)
	bundlePath := f.exportBundle(t, 4)
	var gotPath, gotQuery, gotAuth string
	var gotBodyLen int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBodyLen = len(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"IMPORTED","bundle_sha256":"abc","key_id":"k1","dest_dir":"remote","imported_count":1,"applied_index":true,"applied_revocations":true}`))
	}))
	defer srv.Close()

	res, err := ImportBundle(ctx, ImportOptions{
		BundlePath: bundlePath, AdminURL: srv.URL, AdminToken: "pat_test_token",
		DryRun: true, Now: func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatalf("remote dry-run import: %v", err)
	}
	if res.Status != "IMPORTED" || !res.DryRun {
		t.Fatalf("remote result = %+v", res)
	}
	if gotPath != "/admin/v1/extensions/bundles/import" || !strings.Contains(gotQuery, "dry_run=true") {
		t.Fatalf("remote request = %s?%s", gotPath, gotQuery)
	}
	if gotAuth != "Bearer pat_test_token" {
		t.Fatalf("remote auth = %q", gotAuth)
	}
	if gotBodyLen == 0 {
		t.Fatal("remote body must carry bundle bytes")
	}
	if _, err := ImportBundle(ctx, ImportOptions{BundlePath: bundlePath, AdminURL: srv.URL}); err == nil || !strings.Contains(err.Error(), "TANPOPO_API_TOKEN") {
		t.Fatalf("remote import without token must fail closed naming TANPOPO_API_TOKEN, got %v", err)
	}
	if _, err := ImportBundle(ctx, ImportOptions{BundlePath: bundlePath, AdminURL: "http://203.0.113.10:8080", AdminToken: "x"}); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("plain-http off-loopback must be rejected, got %v", err)
	}
}
