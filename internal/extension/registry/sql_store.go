// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type SQLStore struct {
	db      *sql.DB
	dialect port.Dialect
	now     func() time.Time
}

var _ IndexStore = (*SQLStore)(nil)
var _ RevocationStore = (*SQLStore)(nil)

// RawDB exposes the underlying handle for transactional audit
// appends by callers that already own the connection lifecycle
// (TP-IMP-0089 bundle courier import audit).
func (s *SQLStore) RawDB() *sql.DB { return s.db }

func NewSQLStore(db *sql.DB, now func() time.Time) (*SQLStore, error) {
	if db == nil {
		return nil, errors.New("registry: database is required")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLStore{
		db:      db,
		dialect: port.DetectDialect(context.Background(), db),
		now:     now,
	}, nil
}

func (s *SQLStore) LastRevocationSerial(ctx context.Context) (int64, error) {
	return s.lastSerial(ctx, FeedRevocation)
}

func (s *SQLStore) LastIndexSerial(ctx context.Context) (int64, error) {
	return s.lastSerial(ctx, FeedIndex)
}

func (s *SQLStore) lastSerial(ctx context.Context, kind FeedKind) (int64, error) {
	var serial int64
	err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT version_serial FROM marketplace_feed_cursors WHERE feed_kind = ?`), string(kind)).Scan(&serial)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return serial, err
}

// ApplyIndexFeedWithVersions persists a verified index feed with its
// TUF timestamp/snapshot role versions (TP-IMP-0089/FEAT-109).
func (s *SQLStore) ApplyIndexFeedWithVersions(ctx context.Context, serial int64, expiresAt time.Time, timestampVersion, snapshotVersion int64, entries []IndexEntry) error {
	return s.applyIndexFeed(ctx, serial, timestampVersion, snapshotVersion, expiresAt, entries)
}

func (s *SQLStore) ApplyIndexFeed(ctx context.Context, serial int64, expiresAt time.Time, entries []IndexEntry) error {
	return s.applyIndexFeed(ctx, serial, 0, 0, expiresAt, entries)
}

func (s *SQLStore) applyIndexFeed(ctx context.Context, serial, timestampVersion, snapshotVersion int64, expiresAt time.Time, entries []IndexEntry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.applyIndexFeedTx(ctx, tx, serial, timestampVersion, snapshotVersion, expiresAt, entries); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLStore) applyIndexFeedTx(ctx context.Context, tx *sql.Tx, serial, timestampVersion, snapshotVersion int64, expiresAt time.Time, entries []IndexEntry) error {
	if serial <= 0 || !expiresAt.After(s.now()) {
		return fmt.Errorf("%w: invalid index serial or expiry", ErrInvalidFeed)
	}
	for _, entry := range entries {
		if strings.TrimSpace(entry.PackageSlug) == "" || strings.TrimSpace(entry.Version) == "" || decodeDigest(entry.Digest) != nil || !validOCIURI(entry.OCIURI, entry.Digest) {
			return fmt.Errorf("%w: invalid index entry", ErrInvalidFeed)
		}
	}
	if err := advanceCursorWithVersions(ctx, tx, s.dialect, FeedIndex, serial, timestampVersion, snapshotVersion, expiresAt, s.now()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM marketplace_index_entries`); err != nil {
		return err
	}
	insEntry := port.Rebind(s.dialect, `INSERT INTO marketplace_index_entries (package_slug, version, digest, oci_uri, trust_tier, yanked, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	for _, entry := range entries {
		trustTier := strings.TrimSpace(entry.TrustTier)
		if trustTier == "" {
			trustTier = "OFFICIAL"
		}
		if _, err := tx.ExecContext(ctx, insEntry, entry.PackageSlug, entry.Version, entry.Digest, entry.OCIURI, trustTier, port.BoolVal(s.dialect, entry.Yanked), s.now().UnixMilli()); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLStore) CachedIndex(ctx context.Context) ([]IndexEntry, time.Time, error) {
	var expiresAtMS int64
	err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT feed_expires_at_ms FROM marketplace_feed_cursors WHERE feed_kind = ?`), string(FeedIndex)).Scan(&expiresAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT package_slug, version, digest, oci_uri, trust_tier, yanked FROM marketplace_index_entries ORDER BY package_slug, version`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	var entries []IndexEntry
	for rows.Next() {
		var entry IndexEntry
		var yanked port.FlexBool
		if err := rows.Scan(&entry.PackageSlug, &entry.Version, &entry.Digest, &entry.OCIURI, &entry.TrustTier, &yanked); err != nil {
			return nil, time.Time{}, err
		}
		entry.Yanked = bool(yanked)
		entries = append(entries, entry)
	}
	return entries, time.UnixMilli(expiresAtMS).UTC(), rows.Err()
}

// ErrIndexEntryNotFound reports a MarkYanked target with no index row
// (seeded-only catalogs tolerate it; durable stores must surface others).
var ErrIndexEntryNotFound = errors.New("registry: index entry not found")

// MarkYanked marks one index version YANKED (FEAT-106). The row and its
// digest stay resolvable for exact tanpopo.lock pins; discovery
// (LatestResolvable) excludes yanked rows. Yanked rows are never deleted.
func (s *SQLStore) MarkYanked(ctx context.Context, packageSlug, version string) error {
	if strings.TrimSpace(packageSlug) == "" || strings.TrimSpace(version) == "" {
		return fmt.Errorf("%w: package slug and version are required", ErrInvalidFeed)
	}
	res, err := s.db.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE marketplace_index_entries SET yanked = `+port.BoolExpr(s.dialect, true)+`, updated_at_ms = ? WHERE package_slug = ? AND version = ?`), s.now().UnixMilli(), packageSlug, version)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("%w: index entry %s@%s not found", ErrIndexEntryNotFound, packageSlug, version)
	}
	return nil
}

// ApplyRevocationFeed persists a verified revocation feed (legacy
// signature without TUF role versions; see ApplyRevocationFeedWithVersions).
func (s *SQLStore) ApplyRevocationFeed(ctx context.Context, serial int64, expiresAt time.Time, entries []RevocationEntry) error {
	return s.applyRevocationFeed(ctx, serial, 0, 0, expiresAt, entries)
}

// ApplyRevocationFeedWithVersions persists a verified revocation feed
// with its TUF timestamp/snapshot role versions enforced monotonic
// against the stored cursor (TP-IMP-0089/FEAT-109).
func (s *SQLStore) ApplyRevocationFeedWithVersions(ctx context.Context, serial int64, expiresAt time.Time, timestampVersion, snapshotVersion int64, entries []RevocationEntry) error {
	return s.applyRevocationFeed(ctx, serial, timestampVersion, snapshotVersion, expiresAt, entries)
}

func (s *SQLStore) applyRevocationFeed(ctx context.Context, serial, timestampVersion, snapshotVersion int64, expiresAt time.Time, entries []RevocationEntry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.applyRevocationFeedTx(ctx, tx, serial, timestampVersion, snapshotVersion, expiresAt, entries); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLStore) applyRevocationFeedTx(ctx context.Context, tx *sql.Tx, serial, timestampVersion, snapshotVersion int64, expiresAt time.Time, entries []RevocationEntry) error {
	if serial <= 0 || !expiresAt.After(s.now()) {
		return fmt.Errorf("%w: invalid revocation serial or expiry", ErrInvalidFeed)
	}
	// CR-Required: canonicalize at the store boundary (alias
	// VULNERABILITY_HIGH -> HIGH) so EVERY entry point storing raw
	// caller entries honours the canonical severity vocabulary.
	decoded, err := DecodeRevocationEntries(&VerifiedFeed{Kind: FeedRevocation, Entries: marshalEntries(entries)})
	if err != nil {
		return err
	}
	entries = decoded
	if err := advanceCursorWithVersions(ctx, tx, s.dialect, FeedRevocation, serial, timestampVersion, snapshotVersion, expiresAt, s.now()); err != nil {
		return err
	}
	upsertRev := port.Rebind(s.dialect, `INSERT INTO extension_revocations (id, package_slug, version_or_sha256, severity, version_serial, reason, feed_expires_at_ms, imported_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(package_slug, version_or_sha256) DO UPDATE SET severity = excluded.severity, version_serial = excluded.version_serial, reason = excluded.reason, feed_expires_at_ms = excluded.feed_expires_at_ms, imported_at_ms = excluded.imported_at_ms
			WHERE excluded.version_serial > extension_revocations.version_serial`)
	findInst := port.Rebind(s.dialect, `SELECT ei.id, ei.package_id, ei.state
			FROM extension_installations ei
			JOIN extension_packages ep ON ep.id = ei.package_id
			JOIN extension_versions ev ON ev.id = ei.active_version_id
			WHERE ep.canonical_name = ?
			  AND ei.state NOT IN ('UNINSTALLED', 'QUARANTINED')
			  AND (ev.semver = ? OR lower(ev.bundle_sha256) = lower(?))`)
	insAction := port.Rebind(s.dialect, `INSERT INTO extension_revocation_actions (id, installation_id, package_slug, version_or_sha256, severity, reason, created_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(installation_id, package_slug, version_or_sha256) DO UPDATE SET severity = excluded.severity, reason = excluded.reason
				WHERE extension_revocation_actions.completed_at_ms IS NULL`)
	nowMs := s.now().UnixMilli()
	for _, entry := range entries {
		packageSlug := canonicalPackageSlug(entry.PackageSlug)
		selector := canonicalRevocationSelector(entry.VersionOrSHA256)
		if _, err := tx.ExecContext(ctx, upsertRev,
			revocationID(packageSlug, selector), packageSlug, selector, entry.Severity, serial, entry.Reason, expiresAt.UnixMilli(), nowMs); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, findInst, packageSlug, selector, selector)
		if err != nil {
			return err
		}
		var installations []revocationInstallationRef
		for rows.Next() {
			var ref revocationInstallationRef
			if err := rows.Scan(&ref.id, &ref.packageID, &ref.state); err != nil {
				rows.Close()
				return err
			}
			installations = append(installations, ref)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(installations) == 0 {
			continue
		}
		switch entry.Severity {
		case SeverityHigh:
			// Graduated HIGH policy (AC-109-03): one WARNING outbox row
			// per affected org; live state and kill switches untouched.
			orgs, err := s.affectedOrgsTx(ctx, tx, installations)
			if err != nil {
				return err
			}
			ids := installationIDs(installations)
			for _, orgID := range orgs {
				if err := insertRevocationOutbox(ctx, tx, s.dialect, orgID, "extension.advisory_high", "WARNING", packageSlug, selector, serial, entry.Reason, ids, nowMs); err != nil {
					return err
				}
			}
		case SeverityCritical, SeverityCriticalMalicious:
			for _, inst := range installations {
				if _, err := tx.ExecContext(ctx, insAction,
					revocationActionID(inst.id, packageSlug, selector), inst.id, packageSlug, selector, entry.Severity, entry.Reason, nowMs); err != nil {
					return err
				}
			}
			if entry.Severity == SeverityCriticalMalicious {
				// Single-TX auto-quarantine (AC-109-02): kill switch +
				// QUARANTINED state + action rows + one deduped outbox
				// row per org commit atomically; the durable action
				// queue additionally drives stream severing/INC-03.
				if err := s.quarantineMaliciousTx(ctx, tx, installations, packageSlug, selector, entry.Reason, nowMs); err != nil {
					return err
				}
				orgs, err := s.affectedOrgsTx(ctx, tx, installations)
				if err != nil {
					return err
				}
				ids := installationIDs(installations)
				for _, orgID := range orgs {
					if err := insertRevocationOutbox(ctx, tx, s.dialect, orgID, "extension.revocation_quarantined", "CRITICAL", packageSlug, selector, serial, entry.Reason, ids, nowMs); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

type revocationInstallationRef struct{ id, packageID, state string }

func installationIDs(installations []revocationInstallationRef) []string {
	ids := make([]string, 0, len(installations))
	for _, inst := range installations {
		ids = append(ids, inst.id)
	}
	return ids
}

// affectedOrgsTx returns the distinct orgs holding enabled extension
// policies for any matched installation package. On PostgreSQL the
// policies table is FORCE RLS scoped, so the lookup walks org scopes
// inside the transaction and restores the operator scope afterwards
// (installer pattern). Results are sorted for determinism.
func (s *SQLStore) affectedOrgsTx(ctx context.Context, tx *sql.Tx, installations []revocationInstallationRef) ([]string, error) {
	seenPkg := map[string]bool{}
	var packageIDs []string
	for _, inst := range installations {
		if !seenPkg[inst.packageID] {
			seenPkg[inst.packageID] = true
			packageIDs = append(packageIDs, inst.packageID)
		}
	}
	seenOrg := map[string]bool{}
	var orgs []string
	collect := func(query string, args ...any) error {
		rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var orgID string
			if err := rows.Scan(&orgID); err != nil {
				return err
			}
			if !seenOrg[orgID] {
				seenOrg[orgID] = true
				orgs = append(orgs, orgID)
			}
		}
		return rows.Err()
	}
	if s.dialect == port.DialectPostgres {
		orgIDs, err := port.ListOrgIDsTx(ctx, tx, s.dialect)
		if err != nil {
			return nil, fmt.Errorf("registry: list orgs for revocation outbox: %w", err)
		}
		for _, oid := range orgIDs {
			if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
				return nil, err
			}
			for _, pkgID := range packageIDs {
				if err := collect(`SELECT org_id FROM org_extension_policies WHERE package_id = ? AND enabled = `+port.BoolExpr(s.dialect, true), pkgID); err != nil {
					return nil, fmt.Errorf("registry: query org policies for revocation outbox: %w", err)
				}
			}
		}
		if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
			return nil, err
		}
	} else {
		for _, pkgID := range packageIDs {
			if err := collect(`SELECT org_id FROM org_extension_policies WHERE package_id = ? AND enabled = `+port.BoolExpr(s.dialect, true), pkgID); err != nil {
				return nil, fmt.Errorf("registry: query org policies for revocation outbox: %w", err)
			}
		}
	}
	slices.Sort(orgs)
	return orgs, nil
}

// quarantineMaliciousTx applies the single-TX CRITICAL_MALICIOUS
// quarantine inside the feed transaction (AC-109-02): per installation
// an EXTENSION_INSTALLATION kill-switch row (deduplicated while active)
// plus the QUARANTINED state transition when LC-18 permits it. The
// trigger principal is the instance system operator (org-less
// principal); minimal schemas without one skip only the kill-switch
// row — quarantine state, actions, and outbox still commit atomically.
func (s *SQLStore) quarantineMaliciousTx(ctx context.Context, tx *sql.Tx, installations []revocationInstallationRef, packageSlug, selector, reason string, nowMs int64) error {
	principalID := ""
	{
		var pid sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT id FROM principals WHERE org_id IS NULL ORDER BY created_at_ms, id LIMIT 1`).Scan(&pid)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("registry: resolve system principal for revocation kill switch: %w", err)
		}
		if err == nil {
			principalID = pid.String
		}
	}
	updInst := port.Rebind(s.dialect, `UPDATE extension_installations SET state = ?, quarantine_reason = ?, version = version + 1, updated_at_ms = ? WHERE id = ?`)
	for _, inst := range installations {
		if !installer.IsValidSM01Transition(inst.state, installer.StateQuarantined) {
			// CR-Required: surface skipped transitions loudly; the
			// durable action + kill switch still commit for severing.
			log.Printf("registry: WARNING revocation quarantine state transition skipped for installation %s (current state %s has no LC-18 edge to QUARANTINED)", inst.id, inst.state)
		}
		if installer.IsValidSM01Transition(inst.state, installer.StateQuarantined) {
			res, err := tx.ExecContext(ctx, updInst, installer.StateQuarantined, "signed critical revocation: "+reason, nowMs, inst.id)
			if err != nil {
				return fmt.Errorf("registry: quarantine installation %s in feed tx: %w", inst.id, err)
			}
			if affected, _ := res.RowsAffected(); affected > 0 {
				if _, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, "", "extension_installation", inst.id, port.MutationQuarantine, true, nowMs); err != nil {
					return fmt.Errorf("registry: changelog quarantine %s: %w", inst.id, err)
				}
			}
		}
		if principalID == "" {
			// CR-Required/SA-L3: never silently drop the kill switch.
			// Rolling back the feed TX keeps cursor, state, actions,
			// and outbox consistent; operators must seed/keep the
			// org-less system operator principal.
			log.Printf("registry: WARNING revocation quarantine aborting feed tx for installation %s: no org-less system principal for kill switch", inst.id)
			return fmt.Errorf("%w: installation %s", ErrSystemPrincipalMissing, inst.id)
		}
		var activeCount int
		if err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT COUNT(*) FROM emergency_kill_switches WHERE level = 'EXTENSION_INSTALLATION' AND target_id = ? AND active = ?`), inst.id, port.BoolVal(s.dialect, true)).Scan(&activeCount); err != nil {
			return fmt.Errorf("registry: check active kill switch for %s: %w", inst.id, err)
		}
		if activeCount > 0 {
			continue
		}
		ksID := "ksw_" + stableID("revocation|"+packageSlug+"|"+selector+"|"+inst.id)
		ksReason := "signed CRITICAL_MALICIOUS revocation: " + reason
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO emergency_kill_switches (
				id, org_id, level, target_id, active, abort_active_streams, reason,
				triggered_by_principal_id, cleared_by_principal_id, clear_reason, version,
				triggered_at_ms, cleared_at_ms
			) VALUES (?, NULL, 'EXTENSION_INSTALLATION', ?, ?, ?, ?, ?, NULL, NULL, 1, ?, NULL)
			ON CONFLICT(id) DO NOTHING`),
			ksID, inst.id, port.BoolVal(s.dialect, true), port.BoolVal(s.dialect, true), ksReason, principalID, nowMs); err != nil {
			return fmt.Errorf("registry: insert revocation kill switch for %s: %w", inst.id, err)
		}
		if _, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, "", "emergency_kill_switch", ksID, port.MutationQuarantine, true, nowMs); err != nil {
			return fmt.Errorf("registry: changelog revocation kill switch %s: %w", inst.id, err)
		}
	}
	return nil
}

// insertRevocationOutbox enqueues one deduplicated webhook outbox row
// per affected org (FND-009): the row id is deterministic per
// (org, event, slug, selector), so feed replays never duplicate.
func insertRevocationOutbox(ctx context.Context, tx *sql.Tx, dialect port.Dialect, orgID, eventType, severity, packageSlug, selector string, serial int64, reason string, installationIDs []string, nowMs int64) error {
	payload, err := json.Marshal(map[string]any{
		"package_slug":      packageSlug,
		"version_or_sha256": selector,
		"severity":          severity,
		"version_serial":    serial,
		"reason":            reason,
		"installation_ids":  installationIDs,
	})
	if err != nil {
		return fmt.Errorf("registry: marshal revocation outbox payload: %w", err)
	}
	rowID := "revq_" + stableID(orgID+"|"+eventType+"|"+packageSlug+"|"+selector)
	domainSum := sha256.Sum256([]byte(orgID + "|" + eventType + "|" + packageSlug + "|" + selector + "|" + fmt.Sprint(serial)))
	domainEventID := hex.EncodeToString(domainSum[:])
	_, err = tx.ExecContext(ctx, port.Rebind(dialect, `INSERT INTO webhook_event_outbox (id, org_id, domain_event_id, severity, event_type, payload_json, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`), rowID, orgID, domainEventID, severity, eventType, string(payload), nowMs)
	if err != nil {
		return fmt.Errorf("registry: insert revocation outbox for org %s: %w", orgID, err)
	}
	return nil
}

func (s *SQLStore) PendingRevocationActions(ctx context.Context) ([]RevocationTarget, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, installation_id, package_slug, version_or_sha256, severity, reason
		FROM extension_revocation_actions WHERE completed_at_ms IS NULL ORDER BY created_at_ms, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []RevocationTarget
	for rows.Next() {
		var target RevocationTarget
		if err := rows.Scan(&target.ActionID, &target.InstallationID, &target.PackageSlug, &target.VersionOrSHA256, &target.Severity, &target.Reason); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

func (s *SQLStore) CompleteRevocationAction(ctx context.Context, actionID string) error {
	result, err := s.db.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE extension_revocation_actions SET completed_at_ms = ? WHERE id = ? AND completed_at_ms IS NULL`), s.now().UnixMilli(), actionID)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count == 0 {
		var exists int
		if err := s.db.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT 1 FROM extension_revocation_actions WHERE id = ? AND completed_at_ms IS NOT NULL`), actionID).Scan(&exists); err != nil {
			return err
		}
	}
	return nil
}

func advanceCursor(ctx context.Context, tx *sql.Tx, dialect port.Dialect, kind FeedKind, serial int64, expiresAt, now time.Time) error {
	return advanceCursorWithVersions(ctx, tx, dialect, kind, serial, 0, 0, expiresAt, now)
}

// advanceCursorWithVersions advances the monotonic feed cursor
// (TP-IMP-0089/FEAT-109): serial must strictly increase, and any
// emitted TUF timestamp/snapshot role versions must never decrease
// below the stored cursor (anti-downgrade). Zero role versions mean
// the producer omitted them; stored versions are preserved.
func advanceCursorWithVersions(ctx context.Context, tx *sql.Tx, dialect port.Dialect, kind FeedKind, serial, timestampVersion, snapshotVersion int64, expiresAt, now time.Time) error {
	var last, storedTS, storedSnap int64
	err := tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT version_serial, timestamp_version, snapshot_version FROM marketplace_feed_cursors WHERE feed_kind = ?`), string(kind)).Scan(&last, &storedTS, &storedSnap)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && serial <= last {
		return fmt.Errorf("%w: got %d after %d", ErrFeedRollback, serial, last)
	}
	if timestampVersion > 0 && timestampVersion < storedTS {
		return fmt.Errorf("%w: timestamp_version %d below cursor %d", ErrFeedRollback, timestampVersion, storedTS)
	}
	if snapshotVersion > 0 && snapshotVersion < storedSnap {
		return fmt.Errorf("%w: snapshot_version %d below cursor %d", ErrFeedRollback, snapshotVersion, storedSnap)
	}
	effTS, effSnap := storedTS, storedSnap
	if timestampVersion > effTS {
		effTS = timestampVersion
	}
	if snapshotVersion > effSnap {
		effSnap = snapshotVersion
	}
	if effTS < 1 {
		effTS = 1
	}
	if effSnap < 1 {
		effSnap = 1
	}
	res, err := tx.ExecContext(ctx, port.Rebind(dialect, `INSERT INTO marketplace_feed_cursors (feed_kind, version_serial, timestamp_version, snapshot_version, feed_expires_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(feed_kind) DO UPDATE SET version_serial = excluded.version_serial, timestamp_version = excluded.timestamp_version, snapshot_version = excluded.snapshot_version, feed_expires_at_ms = excluded.feed_expires_at_ms, updated_at_ms = excluded.updated_at_ms
		WHERE excluded.version_serial > marketplace_feed_cursors.version_serial`), string(kind), serial, effTS, effSnap, expiresAt.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	// TP-IMP-0089/SA-M1: under READ COMMITTED a concurrent applier can
	// pass the serial pre-check yet update zero rows here; that loser
	// must fail closed as a rollback instead of applying stale entries
	// under the winner's cursor.
	if affected, aerr := res.RowsAffected(); aerr == nil && affected != 1 {
		return fmt.Errorf("%w: concurrent feed advance suppressed serial %d", ErrFeedRollback, serial)
	}
	return nil
}

func canonicalPackageSlug(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && !strings.HasPrefix(value, "@") {
		return "@" + value
	}
	return value
}

func canonicalRevocationSelector(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "sha256:") {
		value = value[len("sha256:"):]
	}
	if len(value) == 64 && decodeDigest(strings.ToLower(value)) == nil {
		return strings.ToLower(value)
	}
	return value
}

func revocationID(packageSlug, version string) string {
	return "rev_" + stableID(packageSlug+"\x00"+version)
}

func revocationActionID(installationID, packageSlug, version string) string {
	return "rva_" + stableID(installationID+"\x00"+packageSlug+"\x00"+version)
}

func stableID(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:13])
}

func marshalEntries(entries []RevocationEntry) []byte {
	// The structures only contain JSON strings; marshal keeps SQLStore validation
	// aligned with the public feed decoder without retaining caller-owned slices.
	encoded, _ := json.Marshal(entries)
	return encoded
}
