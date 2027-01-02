// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package snapshot

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

func TestWatcherCancellationWaitsForActiveSQLiteRefresh(t *testing.T) {
	st := openTestSQLite(t, clock.NewFakeClock(time.Unix(1_700_000_000, 0)))
	manager, err := NewManager(context.Background(), ManagerConfig{DB: st.RawDB()})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	for attempt := 0; attempt < 20; attempt++ {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			manager.StartWatcher(ctx, time.Nanosecond)
		}()
		time.Sleep(time.Millisecond)
		cancel()
		<-done
		if inUse := st.RawDB().Stats().InUse; inUse != 0 {
			t.Fatalf("watcher returned with %d SQLite connection(s) still in use on attempt %d", inUse, attempt+1)
		}
	}
}

func openTestSQLite(t *testing.T, fk *clock.FakeClock) *sqlite.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "snapshot.db")
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: dbPath,
		NowMs: func() int64 {
			return fk.Now().UTC().UnixMilli()
		},
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	return st
}

func seedTenantAndKey(t *testing.T, st *sqlite.Store, fk *clock.FakeClock, rawKey, envSlug, state string) (orgID, projID, envID, keyID string) {
	t.Helper()
	ctx := context.Background()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		Slug:        "org-" + envSlug + "-" + state,
		DisplayName: "Org " + envSlug,
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{
		Slug:        "proj-" + envSlug,
		DisplayName: "Project " + envSlug,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{
		Slug: envSlug,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	keyID = "vky_01jabcdef01234567890123456"
	if envSlug == "prod" {
		keyID = "vky_01jabcdef01234567890123457"
	}
	sum := sha256.Sum256([]byte(rawKey))
	nowMs := fk.Now().UTC().UnixMilli()
	_, err = st.RawDB().ExecContext(ctx, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
			state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, NULL, ?, ?, ?, ?, NULL, NULL, ?, 'PROVIDER', '["gpt-4o"]', '["*"]', '[]', 60, 20000, 10, 0, NULL, NULL, NULL, 1, ?, ?)`,
		keyID, org.ID, proj.ID, env.ID, "Key "+envSlug, "vk_tp_"+envSlug+"_", rawKey[len(rawKey)-4:], sum[:], state, nowMs, nowMs,
	)
	if err != nil {
		t.Fatalf("insert virtual_key: %v", err)
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID:        &org.ID,
		EntityKind:   "virtual_key",
		EntityID:     keyID,
		MutationType: port.MutationUpsert,
		CreatedAtMs:  nowMs,
	}); err != nil {
		t.Fatalf("Changelog.Append: %v", err)
	}
	return org.ID, proj.ID, env.ID, keyID
}

func TestConfigSnapshotLookupAndEvaluation(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openTestSQLite(t, fk)

	rawKey := "vk_tp_staging_0123456789abcdefABCDEF01234567"
	orgID, projID, envID, keyID := seedTenantAndKey(t, st, fk, rawKey, "staging", KeyStateCreatedActive)

	mgr, err := NewManager(context.Background(), ManagerConfig{
		DB: st.RawDB(),
		NowMs: func() int64 {
			return fk.Now().UTC().UnixMilli()
		},
		MaxStaleMs: 10_000,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	snap := mgr.Current()
	if snap == nil || snap.Epoch == 0 {
		t.Fatalf("expected non-empty snapshot with epoch > 0, got %+v", snap)
	}
	if mgr.IsStale() {
		t.Fatalf("expected fresh snapshot manager not to be stale")
	}

	// Matching env succeeds.
	res, err := snap.AuthenticateKey(rawKey, envID, fk.Now().UTC().UnixMilli())
	if err != nil {
		t.Fatalf("AuthenticateKey matching env: %v", err)
	}
	if res.Key.ID != keyID || res.Config.OrgID != orgID || res.Config.ProjectID != projID {
		t.Fatalf("unexpected match result: %+v", res)
	}

	// Cross-env fails closed with ErrEnvironmentScopeDenied (AUTH-04).
	if _, err := snap.AuthenticateKey(rawKey, "env_prod_other", fk.Now().UTC().UnixMilli()); !errors.Is(err, ErrEnvironmentScopeDenied) {
		t.Fatalf("expected ErrEnvironmentScopeDenied, got %v", err)
	}

	// Advance clock past 10s without polling -> IsStale must trip true (ADR-0006).
	fk.Advance(11 * time.Second)
	if !mgr.IsStale() {
		t.Fatalf("expected manager to report stale after 11s without poll")
	}
}

func TestConfigSnapshotEmergencyRevocationAbortsStreams(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openTestSQLite(t, fk)
	ctx := context.Background()

	rawKey := "vk_tp_live_0123456789abcdefABCDEF01234568"
	orgID, projID, _, keyID := seedTenantAndKey(t, st, fk, rawKey, "live", KeyStateCreatedActive)

	mgr, err := NewManager(ctx, ManagerConfig{
		DB: st.RawDB(),
		NowMs: func() int64 {
			return fk.Now().UTC().UnixMilli()
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		mgr.StartWatcher(watchCtx, 50*time.Millisecond)
	}()

	// Register 10 active in-flight SSE streams (AUTH-06).
	streamCtxs := make([]context.Context, 10)
	for i := 0; i < 10; i++ {
		sctx, scancel := context.WithCancel(ctx)
		streamCtxs[i] = sctx
		mgr.Streams().Register(orgID, projID, keyID, scancel)
	}
	if got := mgr.Streams().ActiveCount(); got != 10 {
		t.Fatalf("expected 10 active streams, got %d", got)
	}

	nowMs := fk.Now().UTC().UnixMilli()
	if _, err := st.RawDB().ExecContext(ctx,
		`UPDATE virtual_keys SET state = ?, revoked_at_ms = ?, revocation_mode = 'EMERGENCY_SECURITY', version = version + 1 WHERE org_id = ? AND id = ?`,
		KeyStateRevoked, nowMs, orgID, keyID,
	); err != nil {
		t.Fatalf("revoke update: %v", err)
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID:        &orgID,
		EntityKind:   "virtual_key",
		EntityID:     keyID,
		MutationType: port.MutationRevoke,
		Emergency:    true,
		CreatedAtMs:  nowMs,
	}); err != nil {
		t.Fatalf("Changelog.Append revoke: %v", err)
	}

	mgr.Notify()

	deadline := time.Now().Add(900 * time.Millisecond)
	for i, sctx := range streamCtxs {
		for sctx.Err() == nil && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if sctx.Err() == nil {
			t.Fatalf("stream %d was not aborted within 900ms", i)
		}
	}

	if mgr.Streams().ActiveCount() != 0 {
		t.Fatalf("expected 0 active streams remaining, got %d", mgr.Streams().ActiveCount())
	}
	if _, err := mgr.Current().AuthenticateKey(rawKey, "", nowMs); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked after swap, got %v", err)
	}

	cancelWatch()
	wg.Wait()
}

func TestConfigSnapshotStatesShredScopesAndErrorGuards(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openTestSQLite(t, fk)
	ctx := context.Background()

	if _, err := NewManager(ctx, ManagerConfig{}); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("nil DB expected ErrInvalidInput, got %v", err)
	}
	var nilSnap *ConfigSnapshot
	if _, err := nilSnap.AuthenticateKey("k", "", 0); !errors.Is(err, ErrSnapshotNotLoaded) {
		t.Fatalf("nil snapshot expected ErrSnapshotNotLoaded, got %v", err)
	}
	var nilMgr *Manager
	if !nilMgr.IsStale() || nilMgr.Current() != nil || nilMgr.Streams() != nil {
		t.Fatalf("nil manager guards failed")
	}

	rawKey := "vk_tp_prod_0123456789abcdefABCDEF01234570"
	orgID, projID, envID, keyID := seedTenantAndKey(t, st, fk, rawKey, "prod", KeyStateSuspended)
	mgr, err := NewManager(ctx, ManagerConfig{
		DB:    st.RawDB(),
		NowMs: func() int64 { return fk.Now().UTC().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	nowMs := fk.Now().UTC().UnixMilli()
	if _, err := mgr.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, ErrKeySuspended) {
		t.Fatalf("expected ErrKeySuspended, got %v", err)
	}
	if _, err := mgr.Current().AuthenticateKey("vk_tp_prod_nonexistent0000000000000000000000", envID, nowMs); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound, got %v", err)
	}
	if v, ok := mgr.Current().LookupVirtualKeyByID(keyID); !ok || v.ID != keyID {
		t.Fatalf("LookupVirtualKeyByID failed: ok=%v v=%+v", ok, v)
	}

	// Verify QUOTA_PAUSED and EXPIRED states in snapshot evaluator.
	for tcState, wantErr := range map[string]error{
		KeyStateQuotaPaused:            ErrKeyQuotaPaused,
		KeyStateExpired:                ErrKeyExpired,
		KeyStatePurgedMetadataRetained: ErrKeyRevoked,
	} {
		if _, err := st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET state = ? WHERE id = ?`, tcState, keyID); err != nil {
			t.Fatalf("update state %s: %v", tcState, err)
		}
		if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
			OrgID: &orgID, EntityKind: "virtual_key", EntityID: keyID, MutationType: port.MutationUpsert, CreatedAtMs: nowMs,
		}); err != nil {
			t.Fatalf("Changelog.Append: %v", err)
		}
		if err := mgr.Refresh(ctx); err != nil {
			t.Fatalf("Refresh: %v", err)
		}
		if _, err := mgr.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, wantErr) {
			t.Fatalf("state %s expected %v, got %v", tcState, wantErr, err)
		}
	}

	// Verify inactive organization triggers ErrTenantSuspended.
	if _, err := st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET state = 'CREATED_ACTIVE' WHERE id = ?`, keyID); err != nil {
		t.Fatalf("restore active state: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `UPDATE organizations SET status = 'SUSPENDED' WHERE id = ?`, orgID); err != nil {
		t.Fatalf("suspend org: %v", err)
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &orgID, EntityKind: "organization", EntityID: orgID, MutationType: port.MutationUpsert, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("Changelog.Append org: %v", err)
	}
	_ = mgr.Refresh(ctx)
	if _, err := mgr.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended org expected ErrTenantSuspended, got %v", err)
	}

	// Verify SHRED changelog aborts streams scoped to project and organization cleanly.
	sCtx1, cancel1 := context.WithCancel(ctx)
	defer cancel1()
	sCtx2, cancel2 := context.WithCancel(ctx)
	defer cancel2()
	h1 := mgr.Streams().Register(orgID, projID, keyID, cancel1)
	h2 := mgr.Streams().Register(orgID, "prj_other", "vky_other", cancel2)
	mgr.Streams().Unregister(keyID, h1)
	if sCtx1.Err() != nil {
		t.Fatalf("unregistered stream should not cancel early")
	}
	mgr.Streams().Register(orgID, projID, keyID, cancel1)
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &orgID, EntityKind: "project", EntityID: projID, MutationType: port.MutationShred, Emergency: true, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("Changelog.Append project shred: %v", err)
	}
	_ = mgr.Refresh(ctx)
	if sCtx1.Err() == nil {
		t.Fatalf("project SHRED expected stream in projID canceled")
	}
	if sCtx2.Err() != nil {
		t.Fatalf("project SHRED should not cancel sibling project stream")
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &orgID, EntityKind: "organization", EntityID: orgID, MutationType: port.MutationShred, Emergency: true, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("Changelog.Append org shred: %v", err)
	}
	_ = mgr.Refresh(ctx)
	if sCtx2.Err() == nil {
		t.Fatalf("org SHRED expected remaining stream in orgID canceled")
	}
	mgr.Streams().Unregister("vky_other", h2)
	if mgr.LastError() != nil {
		t.Fatalf("unexpected LastError: %v", mgr.LastError())
	}

	// Verify AuthenticateDigest, empty-key HashRawVirtualKey, and non-existent ID lookup guards.
	if _, ok := HashRawVirtualKey(""); ok {
		t.Fatalf("expected empty key HashRawVirtualKey ok=false")
	}
	if sum, ok := HashRawVirtualKey(rawKey); !ok {
		t.Fatalf("HashRawVirtualKey failed")
	} else if _, err := mgr.Current().AuthenticateDigest(sum, envID, nowMs); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("AuthenticateDigest suspended org expected ErrTenantSuspended, got %v", err)
	}
	if _, ok := mgr.Current().LookupVirtualKeyByID("vky_does_not_exist"); ok {
		t.Fatalf("expected missing key ID ok=false")
	}
	if _, ok := mgr.Current().LookupEffectiveConfig("org_x", "prj_y", "env_z"); ok {
		t.Fatalf("expected missing effective config ok=false")
	}

	// Verify expired QUOTA_PAUSED key reports ErrKeyExpired (SM-05).
	pastExp := nowMs - 1000
	if _, err := st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET state = 'QUOTA_PAUSED', expires_at_ms = ? WHERE id = ?`, pastExp, keyID); err != nil {
		t.Fatalf("update expired quota_paused: %v", err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `UPDATE organizations SET status = 'ACTIVE' WHERE id = ?`, orgID); err != nil {
		t.Fatalf("reactivate org: %v", err)
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &orgID, EntityKind: "virtual_key", EntityID: keyID, MutationType: port.MutationUpsert, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("append changelog: %v", err)
	}
	_ = mgr.Refresh(ctx)
	if _, err := mgr.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, ErrKeyExpired) {
		t.Fatalf("expired QUOTA_PAUSED key expected ErrKeyExpired, got %v", err)
	}
}

func TestRegisterAuthenticatedStreamZeroTOCTOU(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openTestSQLite(t, fk)
	ctx := context.Background()

	rawKey := "vk_tp_prod_0123456789abcdefABCDEF01234571"
	orgID, _, envID, keyID := seedTenantAndKey(t, st, fk, rawKey, "prod", KeyStateCreatedActive)
	mgr, err := NewManager(ctx, ManagerConfig{
		DB:    st.RawDB(),
		NowMs: func() int64 { return fk.Now().UTC().UnixMilli() },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	res, hid, err := mgr.RegisterAuthenticatedStream(rawKey, envID, scancel)
	if err != nil || hid == 0 || res.Key.ID != keyID {
		t.Fatalf("RegisterAuthenticatedStream failed: res=%+v hid=%d err=%v", res, hid, err)
	}

	nowMs := fk.Now().UTC().UnixMilli()
	if _, err := st.RawDB().ExecContext(ctx, `UPDATE virtual_keys SET state = 'REVOKED' WHERE id = ?`, keyID); err != nil {
		t.Fatalf("revoke update: %v", err)
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &orgID, EntityKind: "virtual_key", EntityID: keyID, MutationType: port.MutationRevoke, Emergency: true, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("append revoke: %v", err)
	}
	_ = mgr.Refresh(ctx)

	if sctx.Err() == nil {
		t.Fatalf("expected active registered stream to abort on emergency revoke")
	}
	// Attempting to register another stream after revoke must fail closed and leave 0 streams leaked.
	sctx2, scancel2 := context.WithCancel(ctx)
	defer scancel2()
	if _, _, err := mgr.RegisterAuthenticatedStream(rawKey, envID, scancel2); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("post-revoke RegisterAuthenticatedStream expected ErrKeyRevoked, got %v", err)
	}
	if mgr.Streams().ActiveCount() != 0 {
		t.Fatalf("expected 0 leaked stream handles, got %d (sctx2=%v)", mgr.Streams().ActiveCount(), sctx2.Err())
	}
}

func TestSnapshotStalenessWatcherStopAndLocalRevokeFenceFailClosed(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st := openTestSQLite(t, fk)
	ctx := context.Background()

	rawKey := "vk_tp_prod_0123456789abcdefABCDEF01234572"
	_, _, envID, keyID := seedTenantAndKey(t, st, fk, rawKey, "prod", KeyStateCreatedActive)
	mgr, err := NewManager(ctx, ManagerConfig{
		DB:         st.RawDB(),
		NowMs:      func() int64 { return fk.Now().UTC().UnixMilli() },
		MaxStaleMs: 5_000,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// 1. Healthy fresh snapshot admits stream & authenticates key.
	sctx1, scancel1 := context.WithCancel(ctx)
	defer scancel1()
	if _, hid, err := mgr.RegisterAuthenticatedStream(rawKey, envID, scancel1); err != nil || hid == 0 {
		t.Fatalf("healthy RegisterAuthenticatedStream failed: hid=%d err=%v", hid, err)
	}

	// 2. Advance clock past MaxStaleMs without poll -> Manager.AuthenticateKey & RegisterAuthenticatedStream fail closed (ErrSnapshotStale).
	fk.Advance(6 * time.Second)
	if !mgr.IsStale() {
		t.Fatalf("expected IsStale=true after advancing past MaxStaleMs")
	}
	if _, err := mgr.AuthenticateKey(rawKey, envID); !errors.Is(err, ErrSnapshotStale) {
		t.Fatalf("stale Manager.AuthenticateKey expected ErrSnapshotStale, got %v", err)
	}
	_, scancelStale := context.WithCancel(ctx)
	defer scancelStale()
	if _, _, err := mgr.RegisterAuthenticatedStream(rawKey, envID, scancelStale); !errors.Is(err, ErrSnapshotStale) {
		t.Fatalf("stale RegisterAuthenticatedStream expected ErrSnapshotStale, got %v", err)
	}
	if got := mgr.Streams().ActiveCount(); got != 1 {
		t.Fatalf("expected stale registration not to leak stream handle (want 1, got %d)", got)
	}

	// Refresh restores freshness before testing watcher stop.
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("Refresh restore: %v", err)
	}
	if mgr.IsStale() {
		t.Fatalf("expected IsStale=false after Refresh")
	}

	// 3. Starting and stopping StartWatcher causes immediate fail closed (ErrSnapshotWatcherStopped) even before 5s elapses.
	watchCtx, cancelWatch := context.WithCancel(ctx)
	var watchWG sync.WaitGroup
	watchWG.Add(1)
	go func() {
		defer watchWG.Done()
		mgr.StartWatcher(watchCtx, 25*time.Millisecond)
	}()
	// Wait briefly for watcher to mark started, then cancel it.
	deadline := time.Now().Add(500 * time.Millisecond)
	for !mgr.watcherStarted.Load() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	cancelWatch()
	watchWG.Wait()

	if !mgr.IsWatcherStopped() {
		t.Fatalf("expected IsWatcherStopped=true after watcher context canceled")
	}
	if _, err := mgr.AuthenticateKey(rawKey, envID); !errors.Is(err, ErrSnapshotWatcherStopped) {
		t.Fatalf("stopped watcher AuthenticateKey expected ErrSnapshotWatcherStopped, got %v", err)
	}
	_, scancelStopped := context.WithCancel(ctx)
	defer scancelStopped()
	if _, _, err := mgr.RegisterAuthenticatedStream(rawKey, envID, scancelStopped); !errors.Is(err, ErrSnapshotWatcherStopped) {
		t.Fatalf("stopped watcher RegisterAuthenticatedStream expected ErrSnapshotWatcherStopped, got %v", err)
	}

	// 4. Local FenceKeyRevocation aborts active stream immediately, blocks rawKey on Current(),
	// refuses downgrade to SUSPENDED, and survives lagged Refresh where Epoch < minEpoch.
	mgr2, err := NewManager(ctx, ManagerConfig{
		DB:         st.RawDB(),
		NowMs:      func() int64 { return fk.Now().UTC().UnixMilli() },
		MaxStaleMs: 10_000,
	})
	if err != nil {
		t.Fatalf("NewManager 2: %v", err)
	}
	sctx2, scancel2 := context.WithCancel(ctx)
	defer scancel2()
	if _, _, err := mgr2.RegisterAuthenticatedStream(rawKey, envID, scancel2); err != nil {
		t.Fatalf("mgr2 RegisterAuthenticatedStream failed: %v", err)
	}

	curEpoch := mgr2.Current().Epoch
	nowMs := fk.Now().UTC().UnixMilli()
	mgr2.FenceKeyRevocation(keyID, "EMERGENCY_SECURITY", nowMs, curEpoch+10)

	if sctx1.Err() != nil {
		// sctx1 belonged to mgr (not mgr2), verify isolation; sctx2 on mgr2 must be aborted!
		t.Fatalf("unrelated manager stream should remain untouched")
	}
	if sctx2.Err() == nil {
		t.Fatalf("expected FenceKeyRevocation to abort existing active stream on mgr2")
	}
	if _, err := mgr2.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("expected Current().AuthenticateKey ErrKeyRevoked after FenceKeyRevocation, got %v", err)
	}
	if _, _, err := mgr2.RegisterAuthenticatedStream(rawKey, envID, scancel2); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("post-fence RegisterAuthenticatedStream expected ErrKeyRevoked, got %v", err)
	}

	// Non-downgrade invariant: FenceKeyRestrictiveState cannot weaken REVOKED -> SUSPENDED.
	mgr2.FenceKeyRestrictiveState(keyID, KeyStateSuspended, nowMs, curEpoch+11)
	if _, err := mgr2.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("expected REVOKED fence not to downgrade to SUSPENDED, got %v", err)
	}

	// Simulate lagged Refresh (force rebuild at Epoch < curEpoch+10 by bumping changelog once without updating key row):
	// monotonicity must preserve REVOKED state on rebuilt snapshot!
	if _, err := st.RawDB().ExecContext(ctx, `INSERT INTO config_changelog (org_id, entity_kind, entity_id, mutation_type, emergency, created_at_ms) SELECT org_id, 'virtual_key', id, 'UPSERT', 0, ? FROM virtual_keys WHERE id = ?`, nowMs, keyID); err != nil {
		t.Fatalf("insert synthetic lagging changelog: %v", err)
	}
	if err := mgr2.Refresh(ctx); err != nil {
		t.Fatalf("lagging Refresh: %v", err)
	}
	if _, err := mgr2.Current().AuthenticateKey(rawKey, envID, nowMs); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("expected lagged Refresh (Epoch < minEpoch) to preserve REVOKED fence, got %v", err)
	}

	// Concurrent race coverage across RegisterAuthenticatedStream, AuthenticateKey, Refresh, and FenceKeyRevocation.
	var raceWG sync.WaitGroup
	for g := 0; g < 6; g++ {
		raceWG.Add(1)
		go func(id int) {
			defer raceWG.Done()
			for i := 0; i < 15; i++ {
				_, cFn := context.WithCancel(ctx)
				_, hid, _ := mgr2.RegisterAuthenticatedStream(rawKey, envID, cFn)
				if hid != 0 {
					mgr2.Streams().Unregister(keyID, hid)
				}
				cFn()
				_, _ = mgr2.AuthenticateKey(rawKey, envID)
				if id%2 == 0 {
					_ = mgr2.Refresh(ctx)
				} else {
					mgr2.FenceKeyRevocation(keyID, "EMERGENCY_SECURITY", nowMs, curEpoch+10)
				}
			}
		}(g)
	}
	raceWG.Wait()
}

func BenchmarkSnapshotLookup(b *testing.B) {
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: dbPath,
		NowMs: func() int64 {
			return fk.Now().UTC().UnixMilli()
		},
	})
	if err != nil {
		b.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "bench-org", DisplayName: "Bench Org"})
	if err != nil {
		b.Fatalf("CreateOrganization: %v", err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "bench-proj", DisplayName: "Bench Proj"})
	if err != nil {
		b.Fatalf("CreateProject: %v", err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		b.Fatalf("CreateEnvironment: %v", err)
	}

	rawKey := "vk_tp_prod_0123456789abcdefABCDEF98765432"
	sum := sha256.Sum256([]byte(rawKey))
	nowMs := fk.Now().UTC().UnixMilli()
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
			state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
		) VALUES ('vky_01jabcdef01234567890123499', ?, ?, ?, NULL, 'bench', 'vk_tp_prod_', '5432', ?, NULL, NULL, 'CREATED_ACTIVE', 'PROVIDER', '["*"]', '["*"]', '[]', NULL, NULL, 50, 0, NULL, NULL, NULL, 1, ?, ?)`,
		org.ID, proj.ID, env.ID, sum[:], nowMs, nowMs,
	); err != nil {
		b.Fatalf("insert key: %v", err)
	}
	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &org.ID, EntityKind: "virtual_key", EntityID: "vky_01jabcdef01234567890123499", MutationType: port.MutationUpsert, CreatedAtMs: nowMs,
	}); err != nil {
		b.Fatalf("Append: %v", err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DB: st.RawDB(),
		NowMs: func() int64 {
			return fk.Now().UTC().UnixMilli()
		},
	})
	if err != nil {
		b.Fatalf("NewManager: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := mgr.Current()
		res, authErr := snap.AuthenticateKey(rawKey, env.ID, nowMs)
		if authErr != nil || res.Key == nil || res.Config == nil {
			b.Fatalf("AuthenticateKey failed: res=%+v err=%v", res, authErr)
		}
	}
}

func TestSnapshotRejectsMalformedVirtualKeyAllowlists(t *testing.T) {
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	nowMs := fk.Now().UTC().UnixMilli()
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "corrupt_vk.db"),
		NowMs:  func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "bad-vk-org", DisplayName: "Bad VK Org"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "bad-vk-proj", DisplayName: "Bad VK Proj"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// allowed_routes_json holds a JSON string where an allowlist array is
	// expected: valid JSON (passes the TP-IMP-0051 json_valid CHECK) that
	// still fails app-level decode, exercising fail-closed snapshot load.
	rawKey := "vk_tp_prod_corruptallowlist1234567890abcdef"
	sum := sha256.Sum256([]byte(rawKey))
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
			state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
		) VALUES ('vky_01corrupt0000000000000000001', ?, ?, ?, NULL, 'bad-json', 'vk_tp_prod_', 'cdef', ?, NULL, NULL, 'CREATED_ACTIVE', 'PROVIDER', '["*"]', '"bad-json"', '[]', NULL, NULL, 10, 0, NULL, NULL, NULL, 1, ?, ?)`,
		org.ID, proj.ID, env.ID, sum[:], nowMs, nowMs,
	); err != nil {
		t.Fatalf("insert corrupt key: %v", err)
	}

	if _, err := NewManager(ctx, ManagerConfig{
		DB:    st.RawDB(),
		NowMs: func() int64 { return nowMs },
	}); err == nil {
		t.Fatal("expected NewManager to fail closed on malformed allowed_routes_json in virtual_keys")
	}
}

func TestSnapshotKillSwitchSyncRetryOnFastPath(t *testing.T) {
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	nowMs := fk.Now().UTC().UnixMilli()
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "ks_retry.db"),
		NowMs:  func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "ks-retry-org", DisplayName: "KS Retry Org"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DB:    st.RawDB(),
		NowMs: func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	syncCalls := 0
	failNext := true
	mgr.RegisterKillSwitchSync(func(context.Context) error {
		syncCalls++
		if failNext {
			return errors.New("transient sqlite lock")
		}
		return nil
	})

	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &org.ID, EntityKind: "emergency_kill_switch", EntityID: "ksw_01RETRY", MutationType: port.MutationRevoke, Emergency: true, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("Append changelog: %v", err)
	}

	if err := mgr.Refresh(ctx); err == nil {
		t.Fatal("expected first Refresh with failing OnKillSwitchSync to return error")
	}
	if syncCalls != 1 {
		t.Fatalf("expected 1 sync attempt, got %d", syncCalls)
	}

	// Next Refresh sees targetEpoch == prevEpoch, yet MUST NOT take fast-path because killSwitchSyncDirty is still true.
	failNext = false
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("expected second Refresh to retry OnKillSwitchSync and succeed, got %v", err)
	}
	if syncCalls != 2 {
		t.Fatalf("expected retry sync call count=2, got %d", syncCalls)
	}

	// Subsequent Refresh with no new changelog events may safely take the fast-path without invoking ksSync again.
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("expected steady-state fast-path Refresh to succeed, got %v", err)
	}
	if syncCalls != 2 {
		t.Fatalf("expected steady-state fast-path Refresh not to invoke ksSync again, got %d", syncCalls)
	}
}

func TestRegisterKillSwitchSyncDirtyPreservedUntilSyncRegistered(t *testing.T) {
	t.Parallel()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	nowMs := fk.Now().UTC().UnixMilli()
	st, err := sqlite.Open(context.Background(), sqlite.Config{
		DBPath: filepath.Join(t.TempDir(), "ks_late_reg.db"),
		NowMs:  func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "ks-late-org", DisplayName: "KS Late Org"})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DB:    st.RawDB(),
		NowMs: func() int64 { return nowMs },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	if _, err := st.Changelog().Append(ctx, port.ChangelogEntry{
		OrgID: &org.ID, EntityKind: "emergency_kill_switch", EntityID: "ksw_01LATE", MutationType: port.MutationUpsert, Emergency: true, CreatedAtMs: nowMs,
	}); err != nil {
		t.Fatalf("Append changelog: %v", err)
	}

	// Refresh BEFORE RegisterKillSwitchSync must NOT clear killSwitchSyncDirty.
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("pre-register Refresh: %v", err)
	}

	syncCalls := 0
	mgr.RegisterKillSwitchSync(func(context.Context) error {
		syncCalls++
		return nil
	})
	if err := mgr.Refresh(ctx); err != nil {
		t.Fatalf("post-register Refresh: %v", err)
	}
	if syncCalls != 1 {
		t.Fatalf("expected RegisterKillSwitchSync + Refresh to invoke pending ksSync exactly once, got %d", syncCalls)
	}
	// Verify nil clears cleanly without panic.
	mgr.RegisterKillSwitchSync(nil)
}
