// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/postgres"
)

var vaultPGSeq atomic.Int64

func livePGStoreForVault(t *testing.T) *postgres.Store {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_DSN"))
	if baseDSN == "" {
		if os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatalf("TANPOPO_TEST_PG_DSN is required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		return nil
	}
	ctx := context.Background()
	schemaName := fmt.Sprintf("tp_pgvault_%d_%d", time.Now().UnixNano(), vaultPGSeq.Add(1))
	db, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open pg dsn: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schemaName)); err != nil {
		t.Fatalf("create schema %s: %v", schemaName, err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, schemaName))
	})
	sep := "?"
	if strings.Contains(baseDSN, "?") {
		sep = "&"
	}
	isoDSN := fmt.Sprintf("%s%soptions=-c%%20search_path%%3D%s", baseDSN, sep, schemaName)
	pgStore, err := postgres.Open(ctx, postgres.Options{DSN: isoDSN})
	if err != nil {
		t.Fatalf("postgres.Open: %v", err)
	}
	t.Cleanup(func() { _ = pgStore.Close() })
	return pgStore
}

func TestVaultPostgresForceRLSAndFullLifecycle(t *testing.T) {
	pgStore := livePGStoreForVault(t)
	if pgStore == nil {
		return
	}
	ctx := context.Background()
	nowMs := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC).UnixMilli()

	org1, err := pgStore.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: idgen.MustNew(idgen.PrefixOrg), Slug: "vpg-1", DisplayName: "Vault PG 1",
	})
	if err != nil {
		t.Fatalf("CreateOrganization 1: %v", err)
	}
	org2, err := pgStore.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: idgen.MustNew(idgen.PrefixOrg), Slug: "vpg-2", DisplayName: "Vault PG 2",
	})
	if err != nil {
		t.Fatalf("CreateOrganization 2: %v", err)
	}
	prj1, err := pgStore.Tenancy().CreateProject(ctx, org1.ID, port.CreateProjectParams{
		ID: idgen.MustNew(idgen.PrefixProject), Slug: "p1", DisplayName: "Prj 1",
	})
	if err != nil {
		t.Fatalf("CreateProject 1: %v", err)
	}

	kek, err := NewStaticKEKProvider("kek_v1", random32Key(t))
	if err != nil {
		t.Fatalf("NewStaticKEKProvider: %v", err)
	}
	defer kek.Close()

	st, err := NewStore(Config{
		DB:            pgStore.DB(),
		KEK:           kek,
		NowMs:         func() int64 { return nowMs },
		PostShredHook: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	defer st.Close()

	if err := st.CheckServingReady(ctx); err != nil {
		t.Fatalf("CheckServingReady(empty): %v", err)
	}

	// EnsureOrgDEK + EnsureProjectDEK across orgs & projects under PG FORCE RLS.
	if _, err := st.EnsureOrgDEK(ctx, org1.ID); err != nil {
		t.Fatalf("EnsureOrgDEK org1: %v", err)
	}
	if _, err := st.EnsureOrgDEK(ctx, org2.ID); err != nil {
		t.Fatalf("EnsureOrgDEK org2: %v", err)
	}
	prjMeta, err := st.EnsureProjectDEK(ctx, org1.ID, prj1.ID)
	if err != nil || prjMeta.KeyGeneration != 1 {
		t.Fatalf("EnsureProjectDEK: %+v err=%v", prjMeta, err)
	}
	if err := st.CheckServingReady(ctx); err != nil {
		t.Fatalf("CheckServingReady(provisioned): %v", err)
	}

	// SealSecret, UnsealWithCapability, and RotateSecret on org1/prj1 and org2.
	sec, err := st.SealSecret(ctx, SealSecretParams{
		OrgID:          org1.ID,
		OwnerProjectID: &prj1.ID,
		Name:           "pg-api-key",
		SecretKind:     SecretKindAPIKey,
		Plaintext:      []byte("sk-pg-initial"),
	})
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	capTok := MintUnsealCapabilityForBroker()
	unsealed, err := st.UnsealWithCapability(ctx, capTok, org1.ID, sec.ID)
	if err != nil || !bytes.Equal(unsealed.Plaintext, []byte("sk-pg-initial")) {
		t.Fatalf("UnsealWithCapability initial: err=%v pt=%q", err, unsealed.Plaintext)
	}
	unsealed.Zeroize()

	rot, err := st.RotateSecret(ctx, org1.ID, sec.ID, sec.Version, RotateSecretParams{
		Plaintext: []byte("sk-pg-rotated"),
	})
	if err != nil || rot.Version != 2 {
		t.Fatalf("RotateSecret: %+v err=%v", rot, err)
	}
	unsealedRot, err := st.UnsealWithCapability(ctx, capTok, org1.ID, sec.ID)
	if err != nil || !bytes.Equal(unsealedRot.Plaintext, []byte("sk-pg-rotated")) {
		t.Fatalf("UnsealWithCapability rotated: err=%v", err)
	}
	unsealedRot.Zeroize()

	// Cross-org isolation: org2 cannot unseal org1 secret.
	if _, err := st.UnsealWithCapability(ctx, capTok, org2.ID, sec.ID); !errors.Is(err, port.ErrNotFound) {
		t.Fatalf("cross-org Unseal = %v, want port.ErrNotFound", err)
	}

	// SealProjectBlob & SealOAuthSessionValue under PostgreSQL.
	bNonce, bCT, err := st.SealProjectBlob(ctx, org1.ID, prj1.ID, RecordKindDebugBlob, "req_1", []byte("trace-blob"))
	if err != nil {
		t.Fatalf("SealProjectBlob: %v", err)
	}
	bPT, err := st.UnsealProjectBlob(ctx, org1.ID, prj1.ID, RecordKindDebugBlob, "req_1", bNonce, bCT)
	if err != nil || !bytes.Equal(bPT, []byte("trace-blob")) {
		t.Fatalf("UnsealProjectBlob: err=%v pt=%q", err, bPT)
	}
	oNonce, oCT, err := st.SealOAuthSessionValue(ctx, org2.ID, "sess_pg_1", "pkce_verifier", []byte("verifier-xyz"))
	if err != nil {
		t.Fatalf("SealOAuthSessionValue: %v", err)
	}
	oPT, err := st.UnsealOAuthSessionValue(ctx, org2.ID, "sess_pg_1", "pkce_verifier", oNonce, oCT)
	if err != nil || !bytes.Equal(oPT, []byte("verifier-xyz")) {
		t.Fatalf("UnsealOAuthSessionValue: err=%v pt=%q", err, oPT)
	}

	// VerifyAllDEKEnvelopes & VerifyAllSecretEnvelopes + RewrapAllOrgDEKs under kek_v1 -> kek_v2.
	if err := st.VerifyAllDEKEnvelopes(ctx); err != nil {
		t.Fatalf("VerifyAllDEKEnvelopes: %v", err)
	}
	if n, err := st.VerifyAllSecretEnvelopes(ctx); err != nil || n != 1 {
		t.Fatalf("VerifyAllSecretEnvelopes = (%d, %v), want (1, nil)", n, err)
	}
	if err := kek.RegisterKey("kek_v2", random32Key(t), true); err != nil {
		t.Fatalf("RegisterKey kek_v2: %v", err)
	}
	rewrapSum, err := st.RewrapAllOrgDEKs(ctx, "kek_v1", "kek_v2")
	if err != nil || rewrapSum.Rewrapped != 2 {
		t.Fatalf("RewrapAllOrgDEKs = %+v err=%v, want Rewrapped=2", rewrapSum, err)
	}
	if err := st.CheckServingReady(ctx); err != nil {
		t.Fatalf("CheckServingReady(post-rewrap): %v", err)
	}

	// Cryptographic ShredProjectDEK & ShredOrgDEK + FlushPendingShredCleanups.
	if err := st.ShredProjectDEK(ctx, org1.ID, prj1.ID, ShredRequest{
		ExpectedGeneration: 1, RequestID: "shred-prj-pg-1",
	}); err != nil {
		t.Fatalf("ShredProjectDEK: %v", err)
	}
	if _, err := st.UnsealProjectBlob(ctx, org1.ID, prj1.ID, RecordKindDebugBlob, "req_1", bNonce, bCT); err == nil {
		t.Fatalf("expected UnsealProjectBlob failure after ShredProjectDEK")
	}
	if err := st.FlushPendingShredCleanups(ctx); err != nil {
		t.Fatalf("FlushPendingShredCleanups: %v", err)
	}
	if err := st.ShredOrgDEK(ctx, org2.ID, ShredRequest{
		ExpectedGeneration: 1, RequestID: "shred-org-pg-2",
	}); err != nil {
		t.Fatalf("ShredOrgDEK: %v", err)
	}
	if _, err := st.UnsealOAuthSessionValue(ctx, org2.ID, "sess_pg_1", "pkce_verifier", oNonce, oCT); !errors.Is(err, port.ErrNotFound) {
		t.Fatalf("UnsealOAuth after ShredOrgDEK = %v, want port.ErrNotFound", err)
	}
}

// TestVaultPostgresKEKDependents_AC059_01 reproduces FND-001 on live
// PostgreSQL 16 FORCE RLS and proves the remediated retirement gate:
// org_tenant_b holds one org DEK wrapped under kek_v1; a tenant-scoped
// COUNT under app.current_org_id=” returns 0 (the unpatched
// ops_lifecycle.go:196 defect), while tanpopo_count_kek_dependents via the
// operator transaction returns 1 and RetireMasterKEK fails closed with
// ErrKEKHasActiveDependents (HTTP 409 kek_has_active_dependents).
//
// Runs against a scratch database (TP-IMP-0050 pattern) rather than the
// schema-isolated livePGStoreForVault harness: the SECURITY DEFINER
// counter is schema-qualified (tanpopo.*), so schema isolation would count
// a different schema's tables than the vault store writes.
func TestVaultPostgresKEKDependents_AC059_01(t *testing.T) {
	adminDSN := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_ADMIN_DSN"))
	appDSNBase := strings.TrimSpace(os.Getenv("TANPOPO_TEST_PG_DSN"))
	if appDSNBase == "" {
		if os.Getenv("TANPOPO_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatalf("TANPOPO_TEST_PG_DSN is required when TANPOPO_REQUIRE_POSTGRES_TESTS=1")
		}
		return
	}
	if adminDSN == "" {
		adminDSN = appDSNBase
	}
	ctx := context.Background()
	adminDB, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open pg admin dsn: %v", err)
	}
	defer func() { _ = adminDB.Close() }()
	ownerUser := "tanpopo_app"
	appURL, perr := url.Parse(appDSNBase)
	if perr == nil && appURL.User != nil && appURL.User.Username() != "" {
		ownerUser = appURL.User.Username()
	}
	scratch := fmt.Sprintf("tp0052_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, scratch, ownerUser)); err != nil {
		t.Fatalf("create scratch database: %v", err)
	}
	if os.Getenv("TP0052_KEEP_DB") == "" {
		t.Cleanup(func() {
			_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, scratch))
		})
	}
	if perr != nil {
		t.Fatalf("parse app dsn: %v", perr)
	}
	appURL.Path = "/" + scratch
	pgStore, err := postgres.Open(ctx, postgres.Options{DSN: appURL.String()})
	if err != nil {
		t.Fatalf("postgres.Open scratch: %v", err)
	}
	defer func() { _ = pgStore.Close() }()
	// Migration 0008 defers the definer-ownership transfer when the runner
	// lacks membership in tanpopo_definer; the production roles bootstrap
	// (TP-IMP-0050) performs it as superuser. Mirror that one transfer here
	// so the SECURITY DEFINER counter runs with BYPASSRLS as designed.
	{
		scratchAdminURL, perr := url.Parse(adminDSN)
		if perr != nil {
			t.Fatalf("parse admin dsn: %v", perr)
		}
		scratchAdminURL.Path = "/" + scratch
		scratchAdmin, err := sql.Open("pgx", scratchAdminURL.String())
		if err != nil {
			t.Fatalf("open scratch admin: %v", err)
		}
		defer func() { _ = scratchAdmin.Close() }()
		if _, err := scratchAdmin.ExecContext(ctx, `ALTER FUNCTION tanpopo.tanpopo_count_kek_dependents(VARCHAR) OWNER TO tanpopo_definer`); err != nil {
			t.Fatalf("transfer definer ownership: %v", err)
		}
		// EXECUTE is granted to tanpopo_cp_ops_app by migration 0008; this
		// test pool connects as the app role, so mirror the grant for it.
		if _, err := scratchAdmin.ExecContext(ctx, fmt.Sprintf(`GRANT EXECUTE ON FUNCTION tanpopo.tanpopo_count_kek_dependents(VARCHAR) TO %s`, ownerUser)); err != nil {
			t.Fatalf("grant count_kek_dependents execute: %v", err)
		}
	}

	nowMs := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC).UnixMilli()
	orgB, err := pgStore.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: idgen.MustNew(idgen.PrefixOrg), Slug: fmt.Sprintf("vpg-kek-tenant-b-%d", time.Now().UnixNano()), DisplayName: "Vault PG Tenant B",
	})
	if err != nil {
		t.Fatalf("CreateOrganization tenant_b: %v", err)
	}

	ring, err := NewRingKEKProvider("kek_v2")
	if err != nil {
		t.Fatal(err)
	}
	defer ring.Close()
	pNew, err := NewStaticKEKProvider("kek_v2", random32Key(t))
	if err != nil {
		t.Fatal(err)
	}
	pOld, err := NewStaticKEKProvider("kek_v1", random32Key(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v2", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v2"}, pNew); err != nil {
		t.Fatal(err)
	}
	if err := ring.RegisterProvider(KEKProviderInfo{KeyID: "kek_v1", ProviderKind: "LOCAL_ENV", KeyURI: "kek_v1"}, pOld); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(Config{
		DB:            pgStore.DB(),
		KEK:           ring,
		NowMs:         func() int64 { return nowMs },
		PostShredHook: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("vault.NewStore: %v", err)
	}
	defer st.Close()
	if err := st.SyncKEKRegistry(ctx, ring.LoadedInfos(), "kek_v2"); err != nil {
		t.Fatalf("SyncKEKRegistry: %v", err)
	}
	if _, err := st.EnsureOrgDEK(ctx, orgB.ID); err != nil {
		t.Fatalf("EnsureOrgDEK tenant_b: %v", err)
	}
	// Crypto-valid pre-rotation row: unwrap under kek_v2, rewrap under
	// kek_v1, persist under the org GUC (FORCE RLS tenant policy).
	var dekVersion int64
	var nonce, wrapped []byte
	if err := st.withOrgReadTx(ctx, orgB.ID, func(q sqlQueryRowExecutor, _ port.Dialect) error {
		return q.QueryRowContext(ctx, `SELECT dek_version, nonce, wrapped_org_dek FROM org_encryption_keys WHERE org_id = $1`, orgB.ID).Scan(&dekVersion, &nonce, &wrapped)
	}); err != nil {
		t.Fatalf("read tenant_b DEK row: %v", err)
	}
	dek, err := ring.UnwrapDEK(ctx, "kek_v2", orgB.ID, dekVersion, nonce, wrapped)
	if err != nil {
		t.Fatalf("unwrap tenant_b DEK: %v", err)
	}
	nonceOld, wrappedOld, err := ring.WrapDEK(ctx, "kek_v1", orgB.ID, dekVersion, dek)
	clear(dek)
	if err != nil {
		t.Fatalf("rewrap tenant_b DEK under kek_v1: %v", err)
	}
	{
		tx, err := st.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.setOrgRLSTx(ctx, tx, orgB.ID); err != nil {
			t.Fatal(err)
		}
		res, err := tx.ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_v1', nonce = $1, wrapped_org_dek = $2 WHERE org_id = $3`, nonceOld, wrappedOld, orgB.ID)
		if err != nil {
			t.Fatalf("persist kek_v1 row: %v", err)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			t.Fatalf("persist kek_v1 row affected %d rows, want 1", affected)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	// FND-001 reproduction (soft: role switching needs pool-role membership
	// in this cluster; the hard gate is the operator count below).
	{
		tx, err := st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err == nil {
			if _, err := tx.ExecContext(ctx, `SELECT set_config('app.current_org_id', '', true)`); err == nil {
				if _, err := tx.ExecContext(ctx, `SET LOCAL ROLE tanpopo_cp_tenant_app`); err == nil {
					var tenantCount int64
					if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = 'kek_v1'`).Scan(&tenantCount); err == nil && tenantCount != 0 {
						t.Fatalf("FND-001 repro: tenant-scoped count = %d, want 0 (unpatched defect demonstration)", tenantCount)
					} else if err != nil {
						t.Logf("FND-001 repro count unavailable: %v", err)
					}
				} else {
					t.Logf("FND-001 repro role switch unavailable: %v", err)
				}
			}
			_ = tx.Rollback()
		}
	}

	// Read back through the org GUC: the row must carry kek_v1 before counting.
	var persistedKEK string
	if err := st.withOrgReadTx(ctx, orgB.ID, func(q sqlQueryRowExecutor, _ port.Dialect) error {
		return q.QueryRowContext(ctx, `SELECT kek_key_id FROM org_encryption_keys WHERE org_id = $1`, orgB.ID).Scan(&persistedKEK)
	}); err != nil {
		t.Fatalf("read back tenant_b row: %v", err)
	}
	if persistedKEK != "kek_v1" {
		t.Fatalf("tenant_b row kek_key_id = %q after persist, want kek_v1", persistedKEK)
	}

	// Remediated operator counting via tanpopo_count_kek_dependents.
	n, err := st.CountKEKDependents(ctx, "kek_v1")
	if err != nil {
		t.Fatalf("CountKEKDependents(kek_v1): %v", err)
	}
	if n != 1 {
		t.Fatalf("CountKEKDependents(kek_v1) = %d, want 1", n)
	}
	if _, err := st.RetireMasterKEK(ctx, "kek_v1"); !errors.Is(err, ErrKEKHasActiveDependents) {
		t.Fatalf("RetireMasterKEK(kek_v1) err = %v, want ErrKEKHasActiveDependents (409 kek_has_active_dependents)", err)
	}
}
