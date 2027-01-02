// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

// tpimp0089Seed installs one ENABLED_ACTIVE package version pinned by
// an enabled org policy, with a system (org-less) operator principal
// available as kill-switch trigger actor.
func tpimp0089Seed(t *testing.T, now time.Time) (*SQLStore, *sql.DB, string, string) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "registry89.db"), NowMs: func() int64 { return now.UnixMilli() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db := st.RawDB()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "org-89", DisplayName: "Org 89", MinPluginTrust: port.MinTrustAnyApproved})
	if err != nil {
		t.Fatal(err)
	}
	nowMs := now.UnixMilli()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %q: %v", q[:60], err)
		}
	}
	exec(`INSERT INTO principals (id, org_id, kind, email_or_sub, status, version, created_at_ms, updated_at_ms) VALUES ('prc_system89', NULL, 'HUMAN_LOCAL', 'operator89@example.com', 'ACTIVE', 1, ?, ?)`, nowMs, nowMs)
	exec(`INSERT INTO extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) VALUES ('ext_89', '@acme/helper', 'PROVIDER_ADAPTER', 'publisher89', 'verified', ?)`, nowMs)
	exec(`INSERT INTO extension_versions (id, package_id, semver, contract_version, core_version_range, execution_tier, bundle_sha256, source_uri, manifest_json, created_at_ms) VALUES ('exv_89', 'ext_89', '1.3.2', '0.1', '>=0.1.0', 'DECLARATIVE_T1', ?, ?, '{}', ?)`,
		fmt.Sprintf("%064x", 7), fmt.Sprintf("oci://registry.example.com/acme/helper@sha256:%064x", 7), nowMs)
	exec(`INSERT INTO extension_installations (id, package_id, active_version_id, state, approved_permissions_json, version, created_at_ms, updated_at_ms) VALUES ('ins_89', 'ext_89', 'exv_89', 'ENABLED_ACTIVE', '{}', 1, ?, ?)`, nowMs, nowMs)
	exec(`INSERT INTO org_extension_policies (org_id, package_id, enabled, pinned_installation_id, version, created_at_ms, updated_at_ms) VALUES (?, 'ext_89', 1, 'ins_89', 1, ?, ?)`, org.ID, nowMs, nowMs)
	rs, err := NewSQLStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return rs, db, org.ID, "ins_89"
}

func tpimp0089Count(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// TP-IMP-0089 (FEAT-109/AC-109-02): CRITICAL_MALICIOUS import quarantines
// in the SAME transaction — kill switch + QUARANTINED state + durable
// action + exactly one deduplicated outbox row for the affected org.
func TestTPIMP0089MaliciousSingleTXQuarantine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, orgID, insID := tpimp0089Seed(t, now)
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "CRITICAL_MALICIOUS", Reason: "confirmed compromise"}}
	if err := store.ApplyRevocationFeed(ctx, 10, now.Add(time.Hour), entries); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRowContext(ctx, `SELECT state FROM extension_installations WHERE id = ?`, insID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "QUARANTINED" {
		t.Fatalf("installation state = %s, want QUARANTINED in feed TX", state)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM emergency_kill_switches WHERE level = 'EXTENSION_INSTALLATION' AND target_id = ? AND active = 1`, insID); n != 1 {
		t.Fatalf("active kill switches = %d, want 1", n)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM webhook_event_outbox WHERE org_id = ? AND event_type = 'extension.revocation_quarantined'`, orgID); n != 1 {
		t.Fatalf("outbox quarantine rows = %d, want exactly 1 per org", n)
	}
	pending, err := store.PendingRevocationActions(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("durable action must remain queued for stream sever: pending=%+v err=%v", pending, err)
	}
	// Replay at next serial: dedup holds (still 1 kill switch, 1 outbox).
	if err := store.ApplyRevocationFeed(ctx, 11, now.Add(time.Hour), entries); err != nil {
		t.Fatal(err)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM emergency_kill_switches WHERE level = 'EXTENSION_INSTALLATION' AND target_id = ? AND active = 1`, insID); n != 1 {
		t.Fatalf("after replay kill switches = %d, want 1", n)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM webhook_event_outbox WHERE org_id = ? AND event_type = 'extension.revocation_quarantined'`, orgID); n != 1 {
		t.Fatalf("after replay outbox rows = %d, want 1", n)
	}
}

// TP-IMP-0089 (FEAT-109/AC-109-03): HIGH advisory enqueues exactly one
// WARNING outbox row per affected org and never quarantines live state.
func TestTPIMP0089HighAdvisoryOutboxWithoutQuarantine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, orgID, insID := tpimp0089Seed(t, now)
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "HIGH", Reason: "CVE-2026-0001"}}
	if err := store.ApplyRevocationFeed(ctx, 10, now.Add(time.Hour), entries); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRowContext(ctx, `SELECT state FROM extension_installations WHERE id = ?`, insID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ENABLED_ACTIVE" {
		t.Fatalf("HIGH must not quarantine, state = %s", state)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM emergency_kill_switches WHERE target_id = ?`, insID); n != 0 {
		t.Fatalf("HIGH kill switches = %d, want 0", n)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM webhook_event_outbox WHERE org_id = ? AND event_type = 'extension.advisory_high' AND severity = 'WARNING'`, orgID); n != 1 {
		t.Fatalf("HIGH WARNING outbox rows = %d, want 1", n)
	}
	if pending, err := store.PendingRevocationActions(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("HIGH must not queue enforcement actions: %+v err=%v", pending, err)
	}
}

// TP-IMP-0089 (FEAT-109): plain CRITICAL keeps the durable-queue path —
// no single-TX quarantine/kill-switch; watcher reconciliation enforces.
func TestTPIMP0089CriticalQueuesWithoutSingleTX(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, _, insID := tpimp0089Seed(t, now)
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "CRITICAL", Reason: "key rotation suspicion"}}
	if err := store.ApplyRevocationFeed(ctx, 10, now.Add(time.Hour), entries); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRowContext(ctx, `SELECT state FROM extension_installations WHERE id = ?`, insID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ENABLED_ACTIVE" {
		t.Fatalf("CRITICAL queue path must not quarantine in feed TX, state = %s", state)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM emergency_kill_switches WHERE target_id = ?`, insID); n != 0 {
		t.Fatalf("CRITICAL kill switches = %d, want 0", n)
	}
	if pending, err := store.PendingRevocationActions(ctx); err != nil || len(pending) != 1 {
		t.Fatalf("CRITICAL must queue one action: %+v err=%v", pending, err)
	}
}

// TP-IMP-0089 (FEAT-109/AC-109-03): the spec spelling
// VULNERABILITY_HIGH canonicalizes to stored HIGH at decode time.
func TestTPIMP0089VulnerabilityHighAlias(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, _, _ := tpimp0089Seed(t, now)
	feed := &VerifiedFeed{Kind: FeedRevocation, Entries: []byte(`[{"package_slug":"@acme/helper","version_or_sha256":"1.3.2","severity":"VULNERABILITY_HIGH","reason":"CVE-2026-0002"}]`)}
	entries, err := DecodeRevocationEntries(feed)
	if err != nil {
		t.Fatalf("decode VULNERABILITY_HIGH alias: %v", err)
	}
	if len(entries) != 1 || entries[0].Severity != "HIGH" {
		t.Fatalf("alias must canonicalize to HIGH, got %+v", entries)
	}
	if err := store.ApplyRevocationFeed(ctx, 10, now.Add(time.Hour), entries); err != nil {
		t.Fatal(err)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM extension_revocations WHERE severity = 'HIGH'`); n != 1 {
		t.Fatalf("stored HIGH rows = %d, want 1", n)
	}
}

// TP-IMP-0089 (FEAT-109/AC-109-01): timestamp/snapshot version downgrade
// is rejected even when the feed serial increases (TUF anti-rollback).
func TestTPIMP0089TimestampSnapshotAntiRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, _, _, _ := tpimp0089Seed(t, now)
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "HIGH", Reason: "CVE-2026-0003"}}
	if err := store.ApplyRevocationFeedWithVersions(ctx, 10, now.Add(time.Hour), 5, 9, entries); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyRevocationFeedWithVersions(ctx, 11, now.Add(time.Hour), 4, 9, entries); !errors.Is(err, ErrFeedRollback) {
		t.Fatalf("timestamp downgrade must fail closed, got %v", err)
	}
	if err := store.ApplyRevocationFeedWithVersions(ctx, 11, now.Add(time.Hour), 5, 8, entries); !errors.Is(err, ErrFeedRollback) {
		t.Fatalf("snapshot downgrade must fail closed, got %v", err)
	}
	if err := store.ApplyRevocationFeedWithVersions(ctx, 11, now.Add(time.Hour), 6, 10, entries); err != nil {
		t.Fatalf("monotonic advance must pass: %v", err)
	}
}

// TP-IMP-0089/SA-M1: concurrent appliers at the same serial — exactly
// one commits; losers fail closed (rollback or busy), never silently
// apply stale entries under the winner's cursor.
func TestTPIMP0089ConcurrentFeedApplyExactlyOneWins(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, _, _, _ := tpimp0089Seed(t, now)
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "HIGH", Reason: "CVE-2026-0004"}}
	const appliers = 4
	errs := make(chan error, appliers)
	for i := 0; i < appliers; i++ {
		go func() { errs <- store.ApplyRevocationFeed(ctx, 20, now.Add(time.Hour), entries) }()
	}
	wins := 0
	for i := 0; i < appliers; i++ {
		if err := <-errs; err == nil {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent same-serial applies: wins=%d, want exactly 1", wins)
	}
}

// TP-IMP-0089/SA-M2: ApplyVerifiedBundle is atomic — a stale
// revocation serial rolls back the index cursor too (no partial
// stranding), and the success path applies both feeds + audit.
func TestTPIMP0089ApplyVerifiedBundleAtomic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, _, _ := tpimp0089Seed(t, now)
	digest := strings.Repeat("a", 64)
	verified := &VerifiedBundleContents{
		Result:    &VerifyResult{BundleSHA256: strings.Repeat("c", 64), KeyID: "k89", IndexSerial: 30, RevocationSerial: 4},
		IndexFeed: &VerifiedFeed{Kind: FeedIndex, VersionSerial: 30, ExpiresAt: now.Add(time.Hour)},
		IndexEntries: []IndexEntry{{
			PackageSlug: "@acme/helper", Version: "1.3.2", Digest: digest,
			OCIURI: "oci://registry.example.com/acme/helper@sha256:" + digest,
		}},
		RevFeed:    &VerifiedFeed{Kind: FeedRevocation, VersionSerial: 4, ExpiresAt: now.Add(time.Hour)},
		RevEntries: []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "9.9.9", Severity: "HIGH", Reason: "stale"}},
	}
	// Pre-advance revocation cursor past the bundle's serial (4).
	if err := store.ApplyRevocationFeed(ctx, 9, now.Add(time.Hour), []RevocationEntry{
		{PackageSlug: "@acme/helper", VersionOrSHA256: "8.8.8", Severity: "HIGH", Reason: "prior"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ApplyVerifiedBundle(ctx, verified, "prc_test89"); !errors.Is(err, ErrFeedRollback) {
		t.Fatalf("stale revocation serial: expected ErrFeedRollback, got %v", err)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM marketplace_feed_cursors WHERE feed_kind = 'index'`); n != 0 {
		t.Fatalf("index cursor must roll back with revocation failure, count=%d", n)
	}
	// Fresh revocation serial: both feeds + audit commit together.
	verified.RevFeed.VersionSerial = 10
	verified.Result.RevocationSerial = 10
	ai, ar, err := store.ApplyVerifiedBundle(ctx, verified, "prc_test89")
	if err != nil || !ai || !ar {
		t.Fatalf("atomic apply: ai=%v ar=%v err=%v", ai, ar, err)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM audit_events WHERE event_type = 'bundle.imported'`); n != 1 {
		t.Fatalf("bundle.imported audit rows = %d, want 1", n)
	}
}

// TP-IMP-0089/CR-Required: the store boundary canonicalizes the
// severity alias on direct ApplyRevocationFeed calls (no prior decode).
func TestTPIMP0089DirectStoreAliasCanonicalizes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, _, _ := tpimp0089Seed(t, now)
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "VULNERABILITY_HIGH", Reason: "CVE-2026-0005"}}
	if err := store.ApplyRevocationFeed(ctx, 10, now.Add(time.Hour), entries); err != nil {
		t.Fatalf("direct alias apply must succeed at store boundary: %v", err)
	}
	if n := tpimp0089Count(t, db, `SELECT COUNT(*) FROM extension_revocations WHERE severity = 'HIGH'`); n != 1 {
		t.Fatalf("stored HIGH rows = %d, want 1", n)
	}
	// Caller's slice must not be mutated by canonicalization.
	if entries[0].Severity != "VULNERABILITY_HIGH" {
		t.Fatalf("caller entry mutated: %s", entries[0].Severity)
	}
}

// TP-IMP-0089/CR-Required: CRITICAL_MALICIOUS with installations to
// quarantine but no org-less system principal rolls back the whole
// feed TX (cursor included) with ErrSystemPrincipalMissing.
func TestTPIMP0089MissingPrincipalRollsBackFeed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store, db, _, insID := tpimp0089Seed(t, now)
	if _, err := db.ExecContext(ctx, `DELETE FROM principals WHERE id = 'prc_system89'`); err != nil {
		t.Fatal(err)
	}
	entries := []RevocationEntry{{PackageSlug: "@acme/helper", VersionOrSHA256: "1.3.2", Severity: "CRITICAL_MALICIOUS", Reason: "compromise"}}
	if err := store.ApplyRevocationFeed(ctx, 10, now.Add(time.Hour), entries); !errors.Is(err, ErrSystemPrincipalMissing) {
		t.Fatalf("expected ErrSystemPrincipalMissing, got %v", err)
	}
	if serial, err := store.LastRevocationSerial(ctx); err != nil || serial != 0 {
		t.Fatalf("cursor must not advance on rollback: serial=%d err=%v", serial, err)
	}
	var state string
	if err := db.QueryRowContext(ctx, `SELECT state FROM extension_installations WHERE id = ?`, insID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ENABLED_ACTIVE" {
		t.Fatalf("installation must stay ENABLED_ACTIVE on rollback, got %s", state)
	}
}
