// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package privacy_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/worm"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

type privacy0078Env struct {
	db         *sql.DB
	orgID      string
	projA      string
	projB      string
	vaultStore *vault.Store
	witness    *tombstone.Verifier
	signer     tombstone.Signer
	signerPub  ed25519.PublicKey
	holds      *privacy.LegalHoldService
	subjects   *privacy.SubjectService
	recorder   *privacy.CapsuleRecorder
	clock      *clock.FakeClock
	nowMs      int64
}

func newPrivacy0078Env(t *testing.T) *privacy0078Env {
	t.Helper()
	ctx := context.Background()
	fc := clock.NewFakeClock(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	nowFn := func() int64 { return fc.Now().UnixMilli() }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "privacy0078.db"), NowMs: nowFn})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "privacy-org", DisplayName: "Privacy Org"})
	if err != nil {
		t.Fatal(err)
	}
	projA, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-a", DisplayName: "A"})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-b", DisplayName: "B"})
	if err != nil {
		t.Fatal(err)
	}
	db := st.RawDB()
	kekRaw := make([]byte, 32)
	if _, err := rand.Read(kekRaw); err != nil {
		t.Fatal(err)
	}
	kek, err := vault.NewStaticKEKProvider("kek_v1", kekRaw)
	if err != nil {
		t.Fatal(err)
	}
	vstore, err := vault.NewStore(vault.Config{DB: db, KEK: kek, PostShredHook: st.CheckpointWAL, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := tombstone.Signer{KeyID: "witness_v1", PrivateKey: priv}
	journal := tombstone.NewMemoryJournal()
	anchor := tombstone.NewMemoryAnchor()
	verifier := &tombstone.Verifier{
		Journal: journal, Anchor: anchor, InstanceID: "test-instance",
		GenesisKeys: map[string]ed25519.PublicKey{"witness_v1": pub},
		NowMs:       nowFn,
	}
	wormDir := filepath.Join(t.TempDir(), "tpworm")
	localSink, err := worm.NewLocalHashChainSink(wormDir)
	if err != nil {
		t.Fatal(err)
	}
	holds := &privacy.LegalHoldService{
		DB: db, Dialect: port.DialectSQLite, Signer: &signer, Worm: localSink, NowMs: nowFn,
	}
	subjects := &privacy.SubjectService{
		DB: db, Dialect: port.DialectSQLite, Vault: vstore,
		Witness: verifier, WitnessSigner: &signer, Holds: holds, NowMs: nowFn,
	}
	recorder := &privacy.CapsuleRecorder{
		DB: db, Dialect: port.DialectSQLite, Holds: holds, NowMs: nowFn,
		Tokenize: func(text string) string {
			tok := guardrail.NewTokenizer(&guardrail.Scanner{})
			defer tok.Close()
			return tok.Tokenize(text)
		},
	}
	// DEKs exist before any salt/capsule writes (FK targets).
	for _, proj := range []string{projA.ID, projB.ID} {
		if _, err := vstore.EnsureProjectDEK(ctx, org.ID, proj); err != nil {
			t.Fatalf("EnsureProjectDEK %s: %v", proj, err)
		}
	}
	return &privacy0078Env{
		db: db, orgID: org.ID, projA: projA.ID, projB: projB.ID,
		vaultStore: vstore, witness: verifier, signer: signer, signerPub: pub,
		holds: holds, subjects: subjects, recorder: recorder,
		clock: fc, nowMs: nowFn(),
	}
}

func (e *privacy0078Env) countSalts(t *testing.T, pseudonym string) int {
	t.Helper()
	var n int
	err := e.db.QueryRowContext(context.Background(),
		`SELECT count(*) FROM subject_privacy_salts WHERE org_id = ? AND subject_pseudonym = ?`,
		e.orgID, pseudonym).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TP-IMP-0078 (FEAT-135): psu_* pseudonymisation stability.
func TestTP0078PseudonymizeStable(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	psu1, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "alice@corp.eu")
	if err != nil {
		t.Fatalf("Pseudonymize: %v", err)
	}
	if !strings.HasPrefix(psu1, "psu_") || len(psu1) != 36 {
		t.Fatalf("pseudonym shape: %q (want psu_ + 32 hex)", psu1)
	}
	if strings.Contains(psu1, "alice") {
		t.Fatalf("pseudonym leaks raw identity: %q", psu1)
	}
	psu2, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "alice@corp.eu")
	if err != nil || psu2 != psu1 {
		t.Fatalf("pseudonym must be stable: %q vs %q (%v)", psu1, psu2, err)
	}
	psuBob, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "bob@corp.eu")
	if err != nil || psuBob == psu1 {
		t.Fatalf("distinct subjects must differ: %v", err)
	}
	got, ok, err := env.subjects.LookupPseudonym(ctx, env.orgID, env.projA, "alice@corp.eu")
	if err != nil || !ok || got != psu1 {
		t.Fatalf("LookupPseudonym: %q %v %v", got, ok, err)
	}
}

func captureAliceCapsule(t *testing.T, env *privacy0078Env, psu string) (privacy.Capsule, privacy.RecipientKey, []byte) {
	t.Helper()
	ctx := context.Background()
	pubB64, privRaw, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	recipient := privacy.RecipientKey{KeyID: "triage_v1", KEMSuite: vault.HKPESuiteDHKEMP256, PubKeyB64: pubB64}
	secretCanary := strings.Join([]string{"Bearer ", "CANARY", "TOKEN", "xyz"}, "")
	payload := []byte(`{"request_id":"req_502","upstream":"provider-x","contact":"alice@corp.eu","auth":"` + secretCanary + `","error":"bad gateway"}`)
	cap, err := env.recorder.Capture(ctx, recipient, privacy.CaptureInput{
		OrgID: env.orgID, ProjectID: env.projA, RequestID: "req_502",
		SubjectPseudonym: psu, Payload: payload, TTLHours: 24,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	return cap, recipient, privRaw
}

// TP-IMP-0078 (FEAT-134/AC-134-01 + AC-136-03 DEV-0077-A): HPKE capsule
// carries tokenized placeholders, zero provider secrets, and is
// undecryptable by the Project DEK.
func TestTP0078CapsuleTokenizedScrubbedAndHPKESealed(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	psu, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "alice@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	cap, _, privRaw := captureAliceCapsule(t, env, psu)
	exported, err := env.recorder.Export(ctx, env.orgID, env.projA, cap.ID)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if exported.State != privacy.CapsuleStateExportedAudited {
		t.Fatalf("export state: %q", exported.State)
	}
	enc, err := base64.StdEncoding.DecodeString(exported.EncBlobB64)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.StdEncoding.DecodeString(exported.SealedB64)
	if err != nil {
		t.Fatal(err)
	}
	// Project DEK must not decrypt HPKE sealed bytes (AC-134-01).
	if _, err := env.vaultStore.UnsealProjectBlob(ctx, env.orgID, env.projA, vault.RecordKindDebugBlob, "req_502", enc[:12], sealed); err == nil {
		t.Fatal("Project DEK must not open HPKE capsule ciphertext")
	}
	pt, err := privacy.DecryptCapsuleBytes(exported.Capsule, enc, sealed, privRaw)
	if err != nil {
		t.Fatalf("DecryptCapsuleBytes: %v", err)
	}
	defer clear(pt)
	text := string(pt)
	if strings.Contains(text, "alice@corp.eu") {
		t.Fatalf("capsule plaintext leaks raw PII email: %s", text)
	}
	if strings.Contains(text, "CANARY") {
		t.Fatalf("capsule plaintext leaks provider secret: %s", text)
	}
	if !strings.Contains(text, "EMAIL_01") && !strings.Contains(text, "PERSON_") {
		t.Fatalf("capsule plaintext must carry tokenized placeholders (AC-136-03): %s", text)
	}
}

// TP-IMP-0078 (AC-134-02): TTL and four-eyes rejections.
func TestTP0078CapsuleTTLAndFourEyesCaps(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	pubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	recipient := privacy.RecipientKey{KeyID: "triage_v1", KEMSuite: vault.HKPESuiteDHKEMP256, PubKeyB64: pubB64}
	base := privacy.CaptureInput{
		OrgID: env.orgID, ProjectID: env.projA, RequestID: "req_ttl",
		Payload: []byte(`{"e":"x"}`), TTLHours: 168,
	}
	if _, err := env.recorder.Capture(ctx, recipient, base); !errors.Is(err, privacy.ErrCapsuleTTLExceedsHardCap) {
		t.Fatalf("168h TTL: want ErrCapsuleTTLExceedsHardCap, got %v", err)
	}
	base.TTLHours = 2
	base.CustodyMode = privacy.CapsuleCustodyFourEyes
	base.ProposerID = "usr_prop"
	base.ApproverID = "usr_prop"
	if _, err := env.recorder.Capture(ctx, recipient, base); !errors.Is(err, privacy.ErrCapsuleFourEyesRequired) {
		t.Fatalf("single-actor four-eyes: want ErrCapsuleFourEyesRequired, got %v", err)
	}
	base.ApproverID = "usr_appr"
	if _, err := env.recorder.Capture(ctx, recipient, base); !errors.Is(err, privacy.ErrCapsuleTTLExceedsHardCap) {
		t.Fatalf("2h four-eyes session: want ErrCapsuleTTLExceedsHardCap, got %v", err)
	}
}

// TP-IMP-0078 (FEAT-135/AC-135-01): salt shredding with signed
// receipt; trace rows and their pseudonyms survive untouched.
func TestTP0078SubjectErasureReceiptAndCapsuleShred(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	psu, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "alice@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projB, "alice@corp.eu"); err != nil {
		t.Fatal(err)
	}
	cap, _, _ := captureAliceCapsule(t, env, psu)
	// Seed an immutable trace row referencing the pseudonym.
	if _, err := env.db.ExecContext(ctx, `
		INSERT INTO request_traces_meta (request_id, created_at_ms, started_at_ms, org_id, project_id, env_id, subject_pseudonym, entry_point, http_status, proxy_overhead_us, total_duration_ms, waterfall_stages_json)
		VALUES (?, ?, ?, ?, ?, 'env_1', ?, 'unified_http', 200, 120, 45, '[]')`,
		"trc_erasure_keep", env.nowMs, env.nowMs, env.orgID, env.projA, psu); err != nil {
		t.Fatalf("seed trace: %v", err)
	}
	result, err := env.subjects.EraseSubject(ctx, env.orgID, "alice@corp.eu")
	if err != nil {
		t.Fatalf("EraseSubject: %v", err)
	}
	if len(result.Erased) != 2 || len(result.Deferred) != 0 {
		t.Fatalf("erasure result: erased=%d deferred=%d", len(result.Erased), len(result.Deferred))
	}
	for _, e := range result.Erased {
		if err := tombstone.VerifyErasureReceipt(env.signerPub, e.Receipt); err != nil {
			t.Fatalf("receipt verify (%s): %v", e.ProjectID, err)
		}
	}
	if env.countSalts(t, psu) != 0 {
		t.Fatal("salt rows must be deleted after erasure")
	}
	var traces int
	if err := env.db.QueryRowContext(ctx, `SELECT count(*) FROM request_traces_meta WHERE subject_pseudonym = ?`, psu).Scan(&traces); err != nil {
		t.Fatal(err)
	}
	if traces != 1 {
		t.Fatalf("immutable trace rows must survive erasure untouched, got %d", traces)
	}
	if _, err := env.recorder.Export(ctx, env.orgID, env.projA, cap.ID); !errors.Is(err, privacy.ErrCapsuleShredded) {
		t.Fatalf("shredded capsule export: want ErrCapsuleShredded (410), got %v", err)
	}
	if _, err := env.subjects.EraseSubject(ctx, env.orgID, "alice@corp.eu"); !errors.Is(err, privacy.ErrSubjectNotFound) {
		t.Fatalf("second erasure: want ErrSubjectNotFound, got %v", err)
	}
}

// TP-IMP-0078 (AC-135-03): restored salt rows are blocked by the
// witness tombstone.
func TestTP0078RestoreEnforcementBlocksResurrection(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	psu, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "alice@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	var wrapped []byte
	var lookup string
	var created int64
	if err := env.db.QueryRowContext(ctx,
		`SELECT wrapped_subject_salt, subject_lookup_hmac, created_at_ms FROM subject_privacy_salts WHERE org_id = ? AND project_id = ? AND subject_pseudonym = ?`,
		env.orgID, env.projA, psu).Scan(&wrapped, &lookup, &created); err != nil {
		t.Fatal(err)
	}
	if _, err := env.subjects.EraseSubject(ctx, env.orgID, psu); err != nil {
		t.Fatalf("EraseSubject by psu: %v", err)
	}
	// Simulate PITR restore of the pre-erasure salt row.
	if _, err := env.db.ExecContext(ctx, `
		INSERT INTO subject_privacy_salts (org_id, project_id, subject_pseudonym, subject_lookup_hmac, aead_alg, wrapped_subject_salt, created_at_ms)
		VALUES (?, ?, ?, ?, 'AES-256-GCM-RANDNONCE', ?, ?)`,
		env.orgID, env.projA, psu, lookup, wrapped, created); err != nil {
		t.Fatalf("restore salt row: %v", err)
	}
	if err := env.subjects.EnforceCanonicalNotErased(ctx, env.orgID, env.projA, "alice@corp.eu"); !errors.Is(err, privacy.ErrSubjectErasedTombstoned) {
		t.Fatalf("restore enforcement: want ErrSubjectErasedTombstoned, got %v", err)
	}
}

// TP-IMP-0078 (FEAT-137/AC-137-01/03 + AC-135-02): dual-custody hold
// lifecycle, scoped erasure deferral, WORM continuity, matter-HPKE
// recovery with the offline compliance key only.
func TestTP0078LegalHoldDualCustodyScopedErasureAndWorm(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	bobPSU, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "bob@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	carolPSU, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "carol@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	pubB64, matterPriv, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	dayMs := int64(24 * time.Hour / time.Millisecond)
	scope := privacy.HoldScope{
		MatterExternalRef:      "MATTER-07",
		LegalCitationNote:      "subpoena test citation",
		CustodianPseudonyms:    []string{bobPSU},
		ScopedProjectIDs:       []string{env.projA},
		ScopedRecordClasses:    []string{"DEBUG_CAPSULES", "TRACE_METADATA"},
		WindowFromMs:           env.nowMs - dayMs,
		WindowToMs:             env.nowMs + 30*dayMs,
		PeriodicReviewDueAtMs:  env.nowMs + 7*dayMs,
		EnforcementMode:        worm.EnforcementFailClosedStrict,
		WormBackendMode:        "LOCAL_SEALED_HASH_CHAIN",
		KEMSuite:               vault.HKPESuiteDHKEMP256,
		MatterHPKEPublicKeyB64: pubB64,
		MatterHPKEKeyID:        "matter_v1",
	}
	// Incomplete 5D scope (no record classes) fails closed.
	bad := scope
	bad.ScopedRecordClasses = nil
	if _, err := env.holds.Create(ctx, env.orgID, "usr_prop", bad); !errors.Is(err, privacy.ErrLegalHoldInvalidInput) {
		t.Fatalf("incomplete 5D scope: want ErrLegalHoldInvalidInput, got %v", err)
	}
	matter, err := env.holds.Create(ctx, env.orgID, "usr_prop", scope)
	if err != nil {
		t.Fatalf("Create hold: %v", err)
	}
	if matter.State != privacy.HoldStateProposed {
		t.Fatalf("created state: %q", matter.State)
	}
	if _, err := env.holds.Approve(ctx, env.orgID, matter.ID, "usr_prop"); !errors.Is(err, privacy.ErrLegalHoldSingleActorForbidden) {
		t.Fatalf("single-actor approve: want single-actor error, got %v", err)
	}
	matter, err = env.holds.Approve(ctx, env.orgID, matter.ID, "usr_appr")
	if err != nil || matter.State != privacy.HoldStateActive {
		t.Fatalf("Approve: %v state=%q", err, matter.State)
	}
	// AC-135-02: Bob defers (409-equivalent), Carol shreds immediately.
	if _, err := env.subjects.EraseSubject(ctx, env.orgID, "bob@corp.eu"); !privacy.IsLegalHoldScoped(err) {
		t.Fatalf("held subject erasure: want scoped-retention error, got %v", err)
	}
	if env.countSalts(t, bobPSU) != 1 {
		t.Fatal("held subject salt must be preserved")
	}
	carolResult, err := env.subjects.EraseSubject(ctx, env.orgID, "carol@corp.eu")
	if err != nil {
		t.Fatalf("unrelated subject erasure must proceed: %v", err)
	}
	if len(carolResult.Erased) != 1 {
		t.Fatalf("carol erasure result: %+v", carolResult)
	}
	// AC-137-01: archive two records; continuity + offline recovery.
	for _, rec := range []string{"held-record-one", "held-record-two"} {
		if _, err := env.holds.ArchiveRecord(ctx, env.orgID, matter.ID, []byte(rec)); err != nil {
			t.Fatalf("ArchiveRecord %q: %v", rec, err)
		}
	}
	metas, err := env.holds.Worm.List(ctx, env.orgID, matter.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := worm.VerifyContinuity(metas); err != nil {
		t.Fatalf("worm continuity: %v", err)
	}
	obj, _, err := env.holds.Worm.Get(ctx, env.orgID, matter.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	info := []byte("tanpopo:worm:v1\x00" + env.orgID + "\x00" + matter.ID + "\x001")
	pt, err := vault.OpenHPKE(vault.HKPESuiteDHKEMP256, obj.EncBlob, obj.Ciphertext, info, matterPriv)
	if err != nil {
		t.Fatalf("matter HPKE open: %v", err)
	}
	if string(pt) != "held-record-one" {
		t.Fatalf("matter recovery mismatch: %q", pt)
	}
	// AC-137-03: unilateral release forbidden (direct + same actor).
	if _, err := env.holds.ApproveRelease(ctx, env.orgID, matter.ID, "usr_owner"); !errors.Is(err, privacy.ErrLegalHoldSingleActorForbidden) {
		t.Fatalf("direct release: want single-actor error, got %v", err)
	}
	if _, err := env.holds.InitiateRelease(ctx, env.orgID, matter.ID, "usr_prop"); err != nil {
		t.Fatalf("InitiateRelease: %v", err)
	}
	if _, err := env.holds.ApproveRelease(ctx, env.orgID, matter.ID, "usr_prop"); !errors.Is(err, privacy.ErrLegalHoldSingleActorForbidden) {
		t.Fatalf("same-actor release approve: want single-actor error, got %v", err)
	}
	matter, err = env.holds.ApproveRelease(ctx, env.orgID, matter.ID, "usr_appr")
	if err != nil || matter.State != privacy.HoldStateReleased {
		t.Fatalf("ApproveRelease: %v state=%q", err, matter.State)
	}
	// After dual release, Bob shreds.
	if _, err := env.subjects.EraseSubject(ctx, env.orgID, "bob@corp.eu"); err != nil {
		t.Fatalf("post-release erasure must proceed: %v", err)
	}
	if env.countSalts(t, bobPSU) != 0 {
		t.Fatal("released subject salt must shred")
	}
	_ = carolPSU
}

// TP-IMP-0078 (ruling 01a2af86 design note): archive with no WORM
// sink wired fails closed (503 surface at the handler layer).
func TestTP0078ArchiveFailsClosedWithoutSink(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	env.holds.Worm = nil
	if _, err := env.holds.ArchiveRecord(ctx, env.orgID, "hld_missing", []byte("x")); !errors.Is(err, worm.ErrWormSinkUnavailable) {
		t.Fatalf("unset sink: want ErrWormSinkUnavailable, got %v", err)
	}
	if err := worm.GateDelivery(worm.EnforcementFailClosedStrict, worm.ErrWormSinkUnavailable); !worm.IsComplianceArchiveUnavailable(err) {
		t.Fatalf("strict gate with down sink: %v", err)
	}
}

// TP-IMP-0078 CR R2: sequential double transitions must fail, never
// report success from a lost compare-and-swap.
func TestTP0078HoldDoubleTransitionsFail(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	psu, err := env.subjects.Pseudonymize(ctx, env.orgID, env.projA, "dave@corp.eu")
	if err != nil {
		t.Fatal(err)
	}
	pubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	dayMs := int64(24 * time.Hour / time.Millisecond)
	matter, err := env.holds.Create(ctx, env.orgID, "usr_prop", privacy.HoldScope{
		MatterExternalRef: "MATTER-DOUBLE", LegalCitationNote: "citation",
		CustodianPseudonyms: []string{psu}, ScopedProjectIDs: []string{env.projA},
		ScopedRecordClasses: []string{"DEBUG_CAPSULES"},
		WindowFromMs:        env.nowMs - dayMs, WindowToMs: env.nowMs + 30*dayMs,
		PeriodicReviewDueAtMs: env.nowMs + 7*dayMs, EnforcementMode: worm.EnforcementFailClosedStrict,
		WormBackendMode: "LOCAL_SEALED_HASH_CHAIN", KEMSuite: vault.HKPESuiteDHKEMP256,
		MatterHPKEPublicKeyB64: pubB64, MatterHPKEKeyID: "matter_v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.holds.Approve(ctx, env.orgID, matter.ID, "usr_appr"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.holds.Approve(ctx, env.orgID, matter.ID, "usr_other"); !errors.Is(err, privacy.ErrLegalHoldInvalidTransition) {
		t.Fatalf("double approve: want invalid transition, got %v", err)
	}
	if _, err := env.holds.InitiateRelease(ctx, env.orgID, matter.ID, "usr_prop"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.holds.InitiateRelease(ctx, env.orgID, matter.ID, "usr_other"); !errors.Is(err, privacy.ErrLegalHoldInvalidTransition) {
		t.Fatalf("double initiate-release: want invalid transition, got %v", err)
	}
	if _, err := env.holds.ApproveRelease(ctx, env.orgID, matter.ID, "usr_appr"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.holds.ApproveRelease(ctx, env.orgID, matter.ID, "usr_other"); !errors.Is(err, privacy.ErrLegalHoldInvalidTransition) {
		t.Fatalf("double approve-release: want invalid transition, got %v", err)
	}
}

// TP-IMP-0078 CR R3: export after TTL purge must fail 410, never
// return an empty 200.
func TestTP0078CapsuleExportAfterExpiryFails(t *testing.T) {
	env := newPrivacy0078Env(t)
	ctx := context.Background()
	pubB64, _, err := vault.GenerateRecipientKeyPair(vault.HKPESuiteDHKEMP256)
	if err != nil {
		t.Fatal(err)
	}
	recipient := privacy.RecipientKey{KeyID: "triage_v1", KEMSuite: vault.HKPESuiteDHKEMP256, PubKeyB64: pubB64}
	cap, err := env.recorder.Capture(ctx, recipient, privacy.CaptureInput{
		OrgID: env.orgID, ProjectID: env.projA, RequestID: "req_expiry78",
		Payload: []byte(`{"error":"boom"}`), TTLHours: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.clock.Advance(2 * time.Hour)
	if _, err := env.recorder.Export(ctx, env.orgID, env.projA, cap.ID); !errors.Is(err, privacy.ErrCapsuleShredded) {
		t.Fatalf("expired export: want ErrCapsuleShredded, got %v", err)
	}
	if _, err := env.recorder.Export(ctx, env.orgID, env.projA, cap.ID); !errors.Is(err, privacy.ErrCapsuleShredded) {
		t.Fatalf("second export after purge: want ErrCapsuleShredded (no empty 200), got %v", err)
	}
}
