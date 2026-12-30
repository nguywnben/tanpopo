// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	auditlog "github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ImportVerifiedOptions configures store-backed bundle import
// (TP-IMP-0089/FEAT-111). It mirrors the CLI VerifyOptions surface
// without requiring tier-5 callers to import the CLI bundle package.
type ImportVerifiedOptions struct {
	BundlePath    string
	PublicKeyPath string
	DataDir       string
	Now           func() time.Time
	LookupEnv     func(string) (string, bool)
	DryRun        bool
}

// BundleImportResult summarizes a verified bundle import against a
// SQLStore (dry-run preview or applied feeds).
type BundleImportResult struct {
	Status            string            `json:"status" yaml:"status"`
	BundleSHA256      string            `json:"bundle_sha256" yaml:"bundle_sha256"`
	KeyID             string            `json:"key_id" yaml:"key_id"`
	ImportedCount     int               `json:"imported_count" yaml:"imported_count"`
	ExtensionSlugs    []string          `json:"extension_slugs,omitempty" yaml:"extension_slugs,omitempty"`
	AppliedIndex      bool              `json:"applied_index" yaml:"applied_index"`
	AppliedRevoc      bool              `json:"applied_revocations" yaml:"applied_revocations"`
	DryRun            bool              `json:"dry_run" yaml:"dry_run"`
	IndexSerial       int64             `json:"index_serial,omitempty" yaml:"index_serial,omitempty"`
	RevocationSerial  int64             `json:"revocation_serial,omitempty" yaml:"revocation_serial,omitempty"`
	RevocationEntries []RevocationEntry `json:"revocation_entries,omitempty" yaml:"revocation_entries,omitempty"`
}

// ImportVerifiedBundle verifies a .tpbundle against the store's
// monotonic serial cursors BEFORE any write, then (unless DryRun)
// applies the verified index/revocation feeds through the store and
// records bundle.imported on the SYSTEM audit chain. It backs the
// Control Plane streaming import endpoint (AC-111-01..03).
func ImportVerifiedBundle(ctx context.Context, opts ImportVerifiedOptions, store *SQLStore) (*BundleImportResult, error) {
	if store == nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "bundle store is required"}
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
	verified, err := ReadVerifiedBundle(ctx, VerifyOptions{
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
	res := &BundleImportResult{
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
		if err := AppendBundleImportedAudit(ctx, store.RawDB(), opts.Now, verified, len(verified.Manifest.Artifacts)); err != nil {
			return nil, contractFail("failed recording bundle.imported audit event", err)
		}
	}
	res.Status = "IMPORTED"
	return res, nil
}

// AppendBundleImportedAudit records bundle.imported on the SYSTEM
// audit chain (AC-111-01) through the shared security/audit logger.
func AppendBundleImportedAudit(ctx context.Context, db *sql.DB, nowFn func() time.Time, verified *VerifiedBundleContents, importedCount int) error {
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
