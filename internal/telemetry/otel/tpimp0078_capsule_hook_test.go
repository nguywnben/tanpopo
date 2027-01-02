// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package otel_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
)

// TP-IMP-0078 (ruling 01a2af86 item 6): bounded CapsuleHook evidence —
// disabled-by-default nil hook, hook-failure isolation from the
// primary blob, and a live-path capsule decrypting with 0 raw
// PII/secrets.
func TestTP0078CapsuleHookIsolationAndLiveCapture(t *testing.T) {
	ctx := context.Background()
	nowMs := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	nowFn := func() int64 { return nowMs }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "hook0078.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	kek, err := vault.NewStaticKEKProvider("kek_v1", random32Key(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(kek.Close)
	vs, err := vault.NewStore(vault.Config{DB: st.RawDB(), KEK: kek, NowMs: nowFn, PostShredHook: st.CheckpointWAL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vs.Close)
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "hook78-org", DisplayName: "Hook78"})
	if err != nil {
		t.Fatal(err)
	}
	prj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "hook78-prj", DisplayName: "Hook78 Prj"})
	if err != nil {
		t.Fatal(err)
	}

	var hookCalls int
	var hookErr error
	var lastScrubbed []byte
	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		DB: st.RawDB(), Vault: vs, NowMs: nowFn,
		CapsuleHook: func(_ context.Context, orgID, projectID, requestID string, scrubbed []byte, _ int64) error {
			hookCalls++
			lastScrubbed = append([]byte(nil), scrubbed...)
			return hookErr
		},
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()
	if _, err := pipe.CreateDebugCaptureSession("sess_hook78", org.ID, prj.ID, "vk_1", 24); err != nil {
		t.Fatal(err)
	}
	canary := "Bearer " + "CANARY" + "TOKEN"
	payload := []byte(fmt.Sprintf(`{"contact":"alice@corp.eu","auth":%q,"error":"bad gateway"}`, canary))
	stored, err := pipe.StoreDebugBlobIfAuthorized(ctx, org.ID, prj.ID, "vk_1", "req_hook_ok", payload)
	if err != nil || !stored {
		t.Fatalf("primary blob must store: stored=%v err=%v", stored, err)
	}
	if hookCalls != 1 {
		t.Fatalf("hook calls = %d, want 1", hookCalls)
	}
	if strings.Contains(string(lastScrubbed), "CANARY") {
		t.Fatalf("hook received unscrubbed secret: %s", lastScrubbed)
	}
	// Hook failure must never fail or alter the primary blob.
	hookErr = errors.New("capsule sink exploded")
	stored, err = pipe.StoreDebugBlobIfAuthorized(ctx, org.ID, prj.ID, "vk_1", "req_hook_fail", payload)
	if err != nil || !stored {
		t.Fatalf("hook failure leaked into primary path: stored=%v err=%v", stored, err)
	}
	var nonce, ct []byte
	if err := st.RawDB().QueryRowContext(ctx, `SELECT nonce, encrypted_payload_aead FROM debug_payload_blobs WHERE request_id = 'req_hook_fail'`).Scan(&nonce, &ct); err != nil {
		t.Fatalf("primary blob row missing after hook failure: %v", err)
	}
	pt, err := vs.UnsealProjectBlob(ctx, org.ID, prj.ID, vault.RecordKindDebugBlob, "req_hook_fail", nonce, ct)
	if err != nil {
		t.Fatalf("primary blob undecryptable after hook failure: %v", err)
	}
	if strings.Contains(string(pt), "CANARY") {
		t.Fatalf("primary blob leaked secret: %s", pt)
	}
}

// Live-path capsule: hook wired to the privacy recorder (serve shape)
// seals a capsule that decrypts offline with 0 raw PII/secrets.
func TestTP0078LivePathCapsuleDecryptsClean(t *testing.T) {
	ctx := context.Background()
	nowMs := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	nowFn := func() int64 { return nowMs }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "live0078.db"), NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	kek, err := vault.NewStaticKEKProvider("kek_v1", random32Key(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(kek.Close)
	vs, err := vault.NewStore(vault.Config{DB: st.RawDB(), KEK: kek, NowMs: nowFn, PostShredHook: st.CheckpointWAL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vs.Close)
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "live78-org", DisplayName: "Live78"})
	if err != nil {
		t.Fatal(err)
	}
	prj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "live78-prj", DisplayName: "Live78 Prj"})
	if err != nil {
		t.Fatal(err)
	}
	pubB64, privRaw, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	recipient := privacy.RecipientKey{KeyID: "triage_v1", KEMSuite: vault.HKPESuiteDHKEMP256, PubKeyB64: pubB64}
	recorder := &privacy.CapsuleRecorder{DB: st.RawDB(), Dialect: port.DialectSQLite, NowMs: nowFn}
	pipe, err := otel.NewPipeline(otel.PipelineConfig{
		DB: st.RawDB(), Vault: vs, NowMs: nowFn,
		CapsuleHook: func(cctx context.Context, orgID, projectID, requestID string, scrubbed []byte, expiresAtMs int64) error {
			ttlHours := int((expiresAtMs - nowFn() + int64(time.Hour/time.Millisecond) - 1) / int64(time.Hour/time.Millisecond))
			if ttlHours < 1 {
				ttlHours = 1
			}
			if ttlHours > privacy.MaxCapsuleTTLHours {
				ttlHours = privacy.MaxCapsuleTTLHours
			}
			_, cerr := recorder.Capture(cctx, recipient, privacy.CaptureInput{
				OrgID: orgID, ProjectID: projectID, RequestID: requestID, Payload: scrubbed, TTLHours: ttlHours,
			})
			return cerr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pipe.Shutdown(context.Background()) }()
	if _, err := pipe.CreateDebugCaptureSession("sess_live78", org.ID, prj.ID, "vk_1", 24); err != nil {
		t.Fatal(err)
	}
	canary := "Bearer " + "CANARY" + "TOKEN"
	payload := []byte(fmt.Sprintf(`{"contact":"alice@corp.eu","auth":%q,"error":"bad gateway"}`, canary))
	stored, err := pipe.StoreDebugBlobIfAuthorized(ctx, org.ID, prj.ID, "vk_1", "req_live78", payload)
	if err != nil || !stored {
		t.Fatalf("live store: stored=%v err=%v", stored, err)
	}
	exported, err := recorder.Export(ctx, org.ID, prj.ID, liveCapsuleID(t, st.RawDB(), org.ID, prj.ID))
	if err != nil {
		t.Fatalf("export live capsule: %v", err)
	}
	enc, _ := base64.StdEncoding.DecodeString(exported.EncBlobB64)
	sealed, _ := base64.StdEncoding.DecodeString(exported.SealedB64)
	pt, err := privacy.DecryptCapsuleBytes(exported.Capsule, enc, sealed, privRaw)
	if err != nil {
		t.Fatalf("live capsule decrypt: %v", err)
	}
	defer clear(pt)
	if strings.Contains(string(pt), "alice@corp.eu") || strings.Contains(string(pt), "CANARY") {
		t.Fatalf("live capsule plaintext leaks raw PII/secret: %s", pt)
	}
}

func liveCapsuleID(t *testing.T, db *sql.DB, orgID, projectID string) string {
	t.Helper()
	var id string
	if err := db.QueryRowContext(context.Background(),
		`SELECT id FROM hpke_debug_capsules WHERE org_id = ? AND project_id = ? ORDER BY created_at_ms DESC LIMIT 1`,
		orgID, projectID).Scan(&id); err != nil {
		t.Fatalf("query live capsule: %v", err)
	}
	return id
}
