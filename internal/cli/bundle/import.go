// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package bundle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/registry"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	auditlog "github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

// ImportOptions configures atomic verification and import of an air-gapped .tpbundle.
type ImportOptions struct {
	BundlePath    string
	PublicKeyPath string
	DataDir       string
	DestDir       string
	DBPath        string
	MirrorTo      string
	Now           func() time.Time
	LookupEnv     func(string) (string, bool)
	// DryRun verifies and previews (serials, packages, revocations)
	// without writing dest dirs, mirrors, or DB rows (TP-IMP-0089).
	DryRun bool
	// BundleOCIMirrorRoot is the explicit --bundle-oci-mirror-root;
	// it beats TANPOPO_BUNDLE_OCI_MIRROR_ROOT and, alone, selects a
	// plain local mirror directory (TP-IMP-0089/AC-111-03).
	BundleOCIMirrorRoot string
	// PGDSNFile points at a bounded file holding the PostgreSQL DSN
	// (inline DSNs on argv are rejected by the CLI layer).
	PGDSNFile string
	// AdminURL + AdminToken enable Remote CLI import parity
	// (POST /admin/v1/extensions/bundles/import).
	AdminURL   string
	AdminToken string
	HTTPClient *http.Client
}

// ImportResult summarizes atomically imported extensions, feeds, and optional local mirrors.
type ImportResult struct {
	Status         string   `json:"status" yaml:"status"`
	BundleSHA256   string   `json:"bundle_sha256" yaml:"bundle_sha256"`
	KeyID          string   `json:"key_id" yaml:"key_id"`
	DestDir        string   `json:"dest_dir" yaml:"dest_dir"`
	MirrorDir      string   `json:"mirror_dir,omitempty" yaml:"mirror_dir,omitempty"`
	ImportedCount  int      `json:"imported_count" yaml:"imported_count"`
	ExtensionSlugs []string `json:"extension_slugs,omitempty" yaml:"extension_slugs,omitempty"`
	AppliedIndex   bool     `json:"applied_index" yaml:"applied_index"`
	AppliedRevoc   bool     `json:"applied_revocations" yaml:"applied_revocations"`
	// DryRun preview fields (TP-IMP-0089/AC-111-03).
	DryRun            bool                       `json:"dry_run" yaml:"dry_run"`
	IndexSerial       int64                      `json:"index_serial,omitempty" yaml:"index_serial,omitempty"`
	RevocationSerial  int64                      `json:"revocation_serial,omitempty" yaml:"revocation_serial,omitempty"`
	RevocationEntries []registry.RevocationEntry `json:"revocation_entries,omitempty" yaml:"revocation_entries,omitempty"`
}

// ImportBundle verifies the entire .tpbundle before touching destination files or DB,
// then stages and publishes the verified artifacts atomically with full rollback on error.
func ImportBundle(ctx context.Context, opts ImportOptions) (*ImportResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Remote CLI parity (TP-IMP-0089/BR-111-02): --admin-url delegates
	// verification+import to the Control Plane endpoint.
	if strings.TrimSpace(opts.AdminURL) != "" {
		return remoteImportBundle(ctx, opts)
	}
	if strings.TrimSpace(opts.DBPath) != "" && strings.TrimSpace(opts.PGDSNFile) != "" {
		return nil, validationFail("--db and --pg-dsn-file are mutually exclusive", nil)
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	destDir := strings.TrimSpace(opts.DestDir)
	if destDir == "" {
		dataDir := strings.TrimSpace(opts.DataDir)
		if dataDir == "" {
			if v, ok := lookupEnv("TANPOPO_DATA_DIR"); ok && strings.TrimSpace(v) != "" {
				dataDir = strings.TrimSpace(v)
			} else {
				dataDir = "data"
			}
		}
		destDir = filepath.Join(dataDir, "airgap")
	}

	var (
		lastIdxSerial int64
		lastRevSerial int64
		regStore      *registry.SQLStore
		dbClose       func() error
		auditDB       *sql.DB
	)
	if dbPath := strings.TrimSpace(opts.DBPath); dbPath != "" {
		if _, err := os.Lstat(dbPath); err == nil {
			st, serr := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath})
			if serr != nil {
				return nil, fmt.Errorf("open registry database %q: %w", dbPath, serr)
			}
			dbClose = st.Close
			defer func() {
				if dbClose != nil {
					_ = dbClose()
				}
			}()
			rs, rerr := registry.NewSQLStore(st.RawDB(), opts.Now)
			if rerr != nil {
				return nil, rerr
			}
			auditDB = st.RawDB()
			regStore = rs
			if lastIdxSerial, err = regStore.LastIndexSerial(ctx); err != nil {
				return nil, fmt.Errorf("read stored index serial: %w", err)
			}
			if lastRevSerial, err = regStore.LastRevocationSerial(ctx); err != nil {
				return nil, fmt.Errorf("read stored revocation serial: %w", err)
			}
		}
	}

	// PostgreSQL dual-engine path (TP-IMP-0089/AC-111-01): DSN comes
	// from a bounded file only, never argv; schema is operator-managed
	// (SkipMigrate) and the registry store detects the PG dialect.
	if pgFile := strings.TrimSpace(opts.PGDSNFile); pgFile != "" {
		rawDSN, rerr := readRegularFileBounded(pgFile, 64<<10)
		if rerr != nil {
			return nil, validationFail(fmt.Sprintf("failed reading --pg-dsn-file %q", pgFile), rerr)
		}
		dsn := strings.TrimSpace(string(rawDSN))
		if dsn == "" {
			return nil, validationFail("--pg-dsn-file is empty", nil)
		}
		pgStore, perr := postgres.Open(ctx, postgres.Options{DSN: dsn, SkipMigrate: true})
		if perr != nil {
			return nil, contractFail("failed opening PostgreSQL bundle database", perr)
		}
		dbClose = pgStore.Close
		defer func() {
			if dbClose != nil {
				_ = dbClose()
			}
		}()
		rs, rerr := registry.NewSQLStore(pgStore.RawDB(), opts.Now)
		if rerr != nil {
			return nil, rerr
		}
		auditDB = pgStore.RawDB()
		regStore = rs
		var lerr error
		if lastIdxSerial, lerr = regStore.LastIndexSerial(ctx); lerr != nil {
			return nil, fmt.Errorf("read stored index serial: %w", lerr)
		}
		if lastRevSerial, lerr = regStore.LastRevocationSerial(ctx); lerr != nil {
			return nil, fmt.Errorf("read stored revocation serial: %w", lerr)
		}
	}

	// Verify 100% of bundle signatures, digests, .tpkg entries, and revocation expiry BEFORE
	// modifying destination state or mirroring artifacts (CT-31 atomic fail-closed).
	verified, err := verifyAndReadBundle(ctx, VerifyOptions{
		BundlePath:           opts.BundlePath,
		PublicKeyPath:        opts.PublicKeyPath,
		DataDir:              opts.DataDir,
		LastIndexSerial:      lastIdxSerial,
		LastRevocationSerial: lastRevSerial,
		Now:                  opts.Now,
		LookupEnv:            lookupEnv,
	})
	if err != nil {
		return nil, err
	}

	// TP-IMP-0089/AC-111-03: explicit --bundle-oci-mirror-root beats
	// the env fallback inside oci:// resolution; with no --mirror-to
	// it selects a plain local mirror directory.
	mirrorRootOverride := strings.TrimSpace(opts.BundleOCIMirrorRoot)
	absDestEarly, _ := filepath.Abs(destDir)
	if opts.DryRun {
		_ = absDestEarly
		return &ImportResult{
			Status:            "DRY_RUN",
			DryRun:            true,
			BundleSHA256:      verified.Result.BundleSHA256,
			KeyID:             verified.Result.KeyID,
			DestDir:           absDestEarly,
			ImportedCount:     len(verified.Manifest.Artifacts),
			ExtensionSlugs:    verified.Result.ExtensionSlugs,
			IndexSerial:       verified.Result.IndexSerial,
			RevocationSerial:  verified.Result.RevocationSerial,
			RevocationEntries: verified.RevEntries,
		}, nil
	}
	var mirrorDir string
	if rawMirror := strings.TrimSpace(opts.MirrorTo); rawMirror != "" {
		resolvedMirror, merr := resolveOfflineMirrorDir(rawMirror, lookupEnv, mirrorRootOverride)
		if merr != nil {
			return nil, merr
		}
		mirrorDir = resolvedMirror
	} else if mirrorRootOverride != "" {
		mirrorDir = mirrorRootOverride
	}

	// Stage into a sibling temporary directory so any I/O failure preserves destDir untouched.
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o750); err != nil {
		return nil, err
	}
	stageDir, err := os.MkdirTemp(filepath.Dir(absDest), ".tanpopo-airgap-stage-*")
	if err != nil {
		return nil, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	for relPath, content := range verified.Files {
		cleanRel, cerr := cleanArchivePath(relPath)
		if cerr != nil {
			return nil, cerr
		}
		target := filepath.Join(stageDir, filepath.FromSlash(cleanRel))
		if err := writeFileAtomic(target, content, 0o640); err != nil {
			return nil, fmt.Errorf("stage %s: %w", cleanRel, err)
		}
	}

	// Stage optional local mirror before swapping primary destination.
	var stagedMirrorDir string
	if mirrorDir != "" {
		absMirror, merr := filepath.Abs(mirrorDir)
		if merr != nil {
			return nil, merr
		}
		if err := os.MkdirAll(filepath.Dir(absMirror), 0o750); err != nil {
			return nil, err
		}
		stagedMirrorDir, err = os.MkdirTemp(filepath.Dir(absMirror), ".tanpopo-mirror-stage-*")
		if err != nil {
			return nil, err
		}
		defer func() {
			if stagedMirrorDir != "" {
				_ = os.RemoveAll(stagedMirrorDir)
			}
		}()
		for _, art := range verified.Manifest.Artifacts {
			target := filepath.Join(stagedMirrorDir, filepath.FromSlash(art.Path))
			if err := writeFileAtomic(target, verified.Files[art.Path], 0o644); err != nil {
				return nil, fmt.Errorf("stage mirror %s: %w", art.Path, err)
			}
		}
		for _, feedPath := range []string{indexEntryName, revocEntryName, lockfileEntryName} {
			if content, exists := verified.Files[feedPath]; exists {
				target := filepath.Join(stagedMirrorDir, filepath.FromSlash(feedPath))
				if err := writeFileAtomic(target, content, 0o644); err != nil {
					return nil, fmt.Errorf("stage mirror %s: %w", feedPath, err)
				}
			}
		}
	}

	// Publish directories with deferred commit/rollback so later failures revert prior swaps.
	var (
		commits   []func()
		rollbacks []func()
		committed bool
	)
	defer func() {
		if !committed {
			for i := len(rollbacks) - 1; i >= 0; i-- {
				rollbacks[i]()
			}
		}
	}()

	commitDest, rollbackDest, err := prepareDirSwap(stageDir, absDest)
	if err != nil {
		return nil, fmt.Errorf("publish air-gap bundle directory: %w", err)
	}
	cleanupStage = false
	rollbacks = append(rollbacks, rollbackDest)
	commits = append(commits, commitDest)

	if mirrorDir != "" {
		absMirror, _ := filepath.Abs(mirrorDir)
		commitMirror, rollbackMirror, err := prepareDirSwap(stagedMirrorDir, absMirror)
		if err != nil {
			return nil, fmt.Errorf("publish offline mirror directory: %w", err)
		}
		stagedMirrorDir = ""
		rollbacks = append(rollbacks, rollbackMirror)
		commits = append(commits, commitMirror)
		mirrorDir = absMirror
	}

	appliedIndex := false
	appliedRevoc := false
	if regStore != nil {
		if verified.IndexFeed != nil {
			if err := regStore.ApplyIndexFeedWithVersions(ctx, verified.IndexFeed.VersionSerial, verified.IndexFeed.ExpiresAt, verified.IndexFeed.TimestampVersion, verified.IndexFeed.SnapshotVersion, verified.IndexEntries); err != nil {
				return nil, contractFail("failed persisting verified marketplace index", err)
			}
			appliedIndex = true
		}
		if verified.RevFeed != nil {
			if err := regStore.ApplyRevocationFeedWithVersions(ctx, verified.RevFeed.VersionSerial, verified.RevFeed.ExpiresAt, verified.RevFeed.TimestampVersion, verified.RevFeed.SnapshotVersion, verified.RevEntries); err != nil {
				return nil, contractFail("failed persisting verified revocation feed", err)
			}
			appliedRevoc = true
		}
	}

	// TP-IMP-0089/AC-111-01: record bundle.imported in the SYSTEM
	// audit chain whenever feeds landed in a local DB (SQLite or
	// PostgreSQL). Audit failure fails the import closed.
	if regStore != nil && auditDB != nil && (appliedIndex || appliedRevoc) {
		if err := appendBundleImportedAudit(ctx, auditDB, opts.Now, verified, len(verified.Manifest.Artifacts)); err != nil {
			return nil, contractFail("failed recording bundle.imported audit event", err)
		}
	}

	committed = true
	for _, commitFn := range commits {
		commitFn()
	}

	return &ImportResult{
		Status:            "IMPORTED",
		BundleSHA256:      verified.Result.BundleSHA256,
		KeyID:             verified.Result.KeyID,
		DestDir:           absDest,
		MirrorDir:         mirrorDir,
		ImportedCount:     len(verified.Manifest.Artifacts),
		ExtensionSlugs:    verified.Result.ExtensionSlugs,
		AppliedIndex:      appliedIndex,
		AppliedRevoc:      appliedRevoc,
		IndexSerial:       verified.Result.IndexSerial,
		RevocationSerial:  verified.Result.RevocationSerial,
		RevocationEntries: verified.RevEntries,
	}, nil
}

func resolveOfflineMirrorDir(raw string, lookupEnv func(string) (string, bool), rootOverride ...string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		u, err := url.Parse(trimmed)
		if err != nil || strings.TrimSpace(u.Path) == "" {
			return "", validationFail(fmt.Sprintf("invalid file:// mirror URI %q", raw), err)
		}
		return u.Path, nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "oci://") {
		u, err := url.Parse(trimmed)
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return "", validationFail(fmt.Sprintf("invalid oci:// mirror URI %q", raw), err)
		}
		root := ""
		if len(rootOverride) > 0 {
			root = strings.TrimSpace(rootOverride[0])
		}
		if root == "" && lookupEnv != nil {
			root, _ = lookupEnv("TANPOPO_BUNDLE_OCI_MIRROR_ROOT")
		}
		root = strings.TrimSpace(root)
		if root == "" {
			return "", validationFail("offline air-gap mode forbids remote oci:// network pushes; set TANPOPO_BUNDLE_OCI_MIRROR_ROOT or use a local directory / file:// mirror", nil)
		}
		relRepo := strings.TrimPrefix(filepath.Clean("/"+u.Path), "/")
		return filepath.Join(root, u.Host, filepath.FromSlash(relRepo)), nil
	}
	if strings.Contains(trimmed, "://") {
		return "", validationFail(fmt.Sprintf("unsupported mirror URI scheme in offline mode: %q", raw), nil)
	}
	return trimmed, nil
}

func prepareDirSwap(stageDir, targetDir string) (commit func(), rollback func(), err error) {
	info, lerr := os.Lstat(targetDir)
	if lerr != nil {
		if os.IsNotExist(lerr) {
			if err := os.Rename(stageDir, targetDir); err != nil {
				return nil, nil, err
			}
			return func() {}, func() { _ = os.RemoveAll(targetDir) }, nil
		}
		return nil, nil, lerr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, nil, validationFail(fmt.Sprintf("refusing symlink destination %q", targetDir), nil)
	}
	backupDir := fmt.Sprintf("%s.bak-%d", targetDir, time.Now().UTC().UnixNano())
	if err := os.Rename(targetDir, backupDir); err != nil {
		return nil, nil, err
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		_ = os.Rename(backupDir, targetDir)
		return nil, nil, err
	}
	commit = func() {
		_ = os.RemoveAll(backupDir)
	}
	rollback = func() {
		rollbackTmp := fmt.Sprintf("%s.rollback-%d", targetDir, time.Now().UTC().UnixNano())
		_ = os.Rename(targetDir, rollbackTmp)
		if err := os.Rename(backupDir, targetDir); err == nil {
			_ = os.RemoveAll(rollbackTmp)
		} else {
			_ = os.RemoveAll(stageDir)
		}
	}
	return commit, rollback, nil
}

// appendBundleImportedAudit records bundle.imported on the SYSTEM
// audit chain (AC-111-01) through the shared security/audit logger.
func appendBundleImportedAudit(ctx context.Context, db *sql.DB, nowFn func() time.Time, verified *verifiedBundleContents, importedCount int) error {
	nowMsFn := func() int64 {
		if nowFn != nil {
			return nowFn().UTC().UnixMilli()
		}
		return time.Now().UTC().UnixMilli()
	}
	logger, err := auditlog.NewLogger(auditlog.LoggerConfig{DB: db, NowMs: nowMsFn})
	if err != nil {
		return err
	}
	metadata, merr := json.Marshal(map[string]any{
		"bundle_sha256":     verified.Result.BundleSHA256,
		"key_id":            verified.Result.KeyID,
		"index_serial":      verified.Result.IndexSerial,
		"revocation_serial": verified.Result.RevocationSerial,
		"imported_count":    importedCount,
	})
	if merr != nil {
		return merr
	}
	audID, ierr := idgen.New(idgen.PrefixAudit)
	if ierr != nil {
		return ierr
	}
	return logger.Append(ctx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  nowMsFn(),
		OrgID:        nil,
		ActorKind:    "SYSTEM",
		ActorID:      "bundle_import",
		EntryPoint:   port.AuditEntryPointCLI,
		EventType:    "bundle.imported",
		TargetType:   "tpbundle",
		TargetID:     verified.Result.BundleSHA256,
		MetadataJSON: string(metadata),
	})
}

// remoteImportBundle implements Remote CLI parity
// (TP-IMP-0089/BR-111-02): POST bundle bytes to the Control Plane
// import endpoint. HTTPS is required off-loopback; a bearer token
// (field or TANPOPO_API_TOKEN) is mandatory and never logged.
func remoteImportBundle(ctx context.Context, opts ImportOptions) (*ImportResult, error) {
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	token := strings.TrimSpace(opts.AdminToken)
	if token == "" {
		if v, ok := lookupEnv("TANPOPO_API_TOKEN"); ok {
			token = strings.TrimSpace(v)
		}
	}
	if token == "" {
		return nil, validationFail("remote bundle import requires --admin-token or TANPOPO_API_TOKEN", nil)
	}
	endpointBase := strings.TrimSuffix(strings.TrimSpace(opts.AdminURL), "/")
	u, err := url.Parse(endpointBase)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return nil, validationFail(fmt.Sprintf("invalid --admin-url %q", opts.AdminURL), err)
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return nil, validationFail("--admin-url requires https for non-loopback hosts", nil)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, validationFail(fmt.Sprintf("unsupported --admin-url scheme %q (https required)", u.Scheme), nil)
	}
	raw, err := readRegularFileBounded(opts.BundlePath, MaxBundleCompressedBytes)
	if err != nil {
		return nil, validationFail(fmt.Sprintf("failed reading bundle %q", opts.BundlePath), err)
	}
	endpoint := endpointBase + "/admin/v1/extensions/bundles/import"
	if opts.DryRun {
		endpoint += "?dry_run=true"
	}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if rerr != nil {
		return nil, validationFail("cannot construct remote bundle import request", rerr)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	defer req.Header.Del("Authorization")
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	resp, derr := client.Do(req)
	if derr != nil {
		return nil, contractFail("remote bundle import request failed", derr)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, contractFail(fmt.Sprintf("remote bundle import returned HTTP %d", resp.StatusCode), nil)
	}
	var result ImportResult
	if derr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); derr != nil {
		return nil, contractFail("remote bundle import returned invalid result document", derr)
	}
	result.DryRun = opts.DryRun
	return &result, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ImportVerifiedBundleToStore verifies a .tpbundle against the
// store's monotonic serial cursors BEFORE any write, then (unless
// DryRun) applies the verified index/revocation feeds through the
// store in feed-transaction semantics and records bundle.imported
// when auditDB is non-nil (TP-IMP-0089/FEAT-111, AC-111-01..03).
// It backs the Control Plane streaming import endpoint; the CLI
// ImportBundle path additionally publishes dest/mirror directories.
func ImportVerifiedBundleToStore(ctx context.Context, opts ImportOptions, store *registry.SQLStore) (*ImportResult, error) {
	if store == nil {
		return nil, validationFail("bundle store is required", nil)
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	lastIdx, err := store.LastIndexSerial(ctx)
	if err != nil {
		return nil, fmt.Errorf("read stored index serial: %w", err)
	}
	lastRev, err := store.LastRevocationSerial(ctx)
	if err != nil {
		return nil, fmt.Errorf("read stored revocation serial: %w", err)
	}
	verified, err := verifyAndReadBundle(ctx, VerifyOptions{
		BundlePath:           opts.BundlePath,
		PublicKeyPath:        opts.PublicKeyPath,
		DataDir:              opts.DataDir,
		LastIndexSerial:      lastIdx,
		LastRevocationSerial: lastRev,
		Now:                  opts.Now,
		LookupEnv:            lookupEnv,
	})
	if err != nil {
		return nil, err
	}
	res := &ImportResult{
		BundleSHA256:      verified.Result.BundleSHA256,
		KeyID:             verified.Result.KeyID,
		ImportedCount:     len(verified.Manifest.Artifacts),
		ExtensionSlugs:    verified.Result.ExtensionSlugs,
		IndexSerial:       verified.Result.IndexSerial,
		RevocationSerial:  verified.Result.RevocationSerial,
		RevocationEntries: verified.RevEntries,
	}
	if opts.DryRun {
		res.Status = "DRY_RUN"
		res.DryRun = true
		return res, nil
	}
	if verified.IndexFeed != nil {
		if err := store.ApplyIndexFeedWithVersions(ctx, verified.IndexFeed.VersionSerial, verified.IndexFeed.ExpiresAt, verified.IndexFeed.TimestampVersion, verified.IndexFeed.SnapshotVersion, verified.IndexEntries); err != nil {
			return nil, contractFail("failed persisting verified marketplace index", err)
		}
		res.AppliedIndex = true
	}
	if verified.RevFeed != nil {
		if err := store.ApplyRevocationFeedWithVersions(ctx, verified.RevFeed.VersionSerial, verified.RevFeed.ExpiresAt, verified.RevFeed.TimestampVersion, verified.RevFeed.SnapshotVersion, verified.RevEntries); err != nil {
			return nil, contractFail("failed persisting verified revocation feed", err)
		}
		res.AppliedRevoc = true
	}
	if res.AppliedIndex || res.AppliedRevoc {
		if err := appendBundleImportedAudit(ctx, store.RawDB(), opts.Now, verified, len(verified.Manifest.Artifacts)); err != nil {
			return nil, contractFail("failed recording bundle.imported audit event", err)
		}
	}
	res.Status = "IMPORTED"
	return res, nil
}
