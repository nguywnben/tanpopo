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
	// ActorPrincipalID is recorded in bundle.imported audit metadata
	// when the import arrives over HTTP (SA-H1 attribution).
	ActorPrincipalID string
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
	// SA-M2: cursors + index + revocations + audit commit in ONE
	// transaction; no partial-success stranding of advanced cursors.
	appliedIndex, appliedRevoc, err := store.ApplyVerifiedBundle(ctx, verified, opts.ActorPrincipalID)
	if err != nil {
		return nil, contractFail("failed persisting verified marketplace feeds", err)
	}
	res.AppliedIndex = appliedIndex
	res.AppliedRevoc = appliedRevoc
	res.Status = "IMPORTED"
	return res, nil
}

// bundleImportedAuditEvent builds the SYSTEM bundle.imported audit
// event (AC-111-01, SA-H1 actor attribution).
func bundleImportedAuditEvent(nowFn func() time.Time, verified *VerifiedBundleContents, importedCount int, actorPrincipalID string) (port.AuditEvent, error) {
	nowMs := time.Now().UTC().UnixMilli()
	if nowFn != nil {
		nowMs = nowFn().UTC().UnixMilli()
	}
	meta := map[string]any{
		"bundle_sha256":     verified.Result.BundleSHA256,
		"key_id":            verified.Result.KeyID,
		"index_serial":      verified.Result.IndexSerial,
		"revocation_serial": verified.Result.RevocationSerial,
		"imported_count":    importedCount,
	}
	entryPoint := port.AuditEntryPointCLI
	if actorPrincipalID != "" {
		meta["actor_principal_id"] = actorPrincipalID
		entryPoint = port.AuditEntryPointAdminAPI
	}
	metadata, merr := json.Marshal(meta)
	if merr != nil {
		return port.AuditEvent{}, merr
	}
	audID, ierr := idgen.New(idgen.PrefixAudit)
	if ierr != nil {
		return port.AuditEvent{}, ierr
	}
	return port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  nowMs,
		OrgID:        nil,
		ActorKind:    "SYSTEM",
		ActorID:      "bundle_import",
		EntryPoint:   entryPoint,
		EventType:    "bundle.imported",
		TargetType:   "tpbundle",
		TargetID:     verified.Result.BundleSHA256,
		MetadataJSON: string(metadata),
	}, nil
}

// AppendBundleImportedAudit records bundle.imported on the SYSTEM
// audit chain (AC-111-01) through the shared security/audit logger.
func AppendBundleImportedAudit(ctx context.Context, db *sql.DB, nowFn func() time.Time, verified *VerifiedBundleContents, importedCount int, actorPrincipalID string) error {
	logger, err := auditlog.NewLogger(auditlog.LoggerConfig{DB: db, NowMs: func() int64 {
		if nowFn != nil {
			return nowFn().UTC().UnixMilli()
		}
		return time.Now().UTC().UnixMilli()
	}})
	if err != nil {
		return err
	}
	event, err := bundleImportedAuditEvent(nowFn, verified, importedCount, actorPrincipalID)
	if err != nil {
		return err
	}
	return logger.Append(ctx, event)
}

// ApplyVerifiedBundle atomically applies a verified bundle's index
// and revocation feeds plus the bundle.imported audit row in ONE
// store transaction (SA-M2). Any failure rolls back cursors, entries,
// revocations, actions, outbox rows, and audit together.
func (s *SQLStore) ApplyVerifiedBundle(ctx context.Context, verified *VerifiedBundleContents, actorPrincipalID string) (bool, bool, error) {
	// Construct the audit logger BEFORE BeginTx: NewLogger may seed
	// chain heads on the pool, which would deadlock behind the
	// transaction's connection (SQLite single-conn pools).
	logger, err := auditlog.NewLogger(auditlog.LoggerConfig{DB: s.db, NowMs: func() int64 { return s.now().UTC().UnixMilli() }})
	if err != nil {
		return false, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	appliedIndex, appliedRevoc := false, false
	if verified.IndexFeed != nil {
		if err := s.applyIndexFeedTx(ctx, tx, verified.IndexFeed.VersionSerial, verified.IndexFeed.TimestampVersion, verified.IndexFeed.SnapshotVersion, verified.IndexFeed.ExpiresAt, verified.IndexEntries); err != nil {
			return false, false, err
		}
		appliedIndex = true
	}
	if verified.RevFeed != nil {
		if err := s.applyRevocationFeedTx(ctx, tx, verified.RevFeed.VersionSerial, verified.RevFeed.TimestampVersion, verified.RevFeed.SnapshotVersion, verified.RevFeed.ExpiresAt, verified.RevEntries); err != nil {
			return false, false, err
		}
		appliedRevoc = true
	}
	if appliedIndex || appliedRevoc {
		event, err := bundleImportedAuditEvent(s.now, verified, len(verified.Manifest.Artifacts), actorPrincipalID)
		if err != nil {
			return false, false, err
		}
		if err := logger.AppendTx(ctx, tx, event); err != nil {
			return false, false, fmt.Errorf("record bundle.imported audit: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return appliedIndex, appliedRevoc, nil
}
