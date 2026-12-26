// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package batch_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/ingress/batch"
	"github.com/nguywnben/tanpopo/internal/ingress/files"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

type fakeWrapper struct {
	db  *sql.DB
	key []byte
}

func (w *fakeWrapper) ensurePEK(ctx context.Context, orgID, projectID string, now int64) error {
	if _, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, created_at_ms, rotated_at_ms) VALUES (?, 'kek-test', X'00', X'00', ?, ?)`, orgID, now, now); err != nil {
		return err
	}
	_, err := w.db.ExecContext(ctx, `INSERT OR IGNORE INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, created_at_ms, rotated_at_ms) VALUES (?, ?, X'00', X'00', ?, ?)`, orgID, projectID, now, now)
	return err
}

func (w *fakeWrapper) WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) ([]byte, int64, error) {
	if err := w.ensurePEK(ctx, orgID, projectID, 1_700_000_000_000); err != nil {
		return nil, 0, err
	}
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, 0, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, 0, err
	}
	return gcm.Seal(nil, nil, fileDEK, []byte("test-wrap:"+orgID+":"+projectID+":"+fileID)), 1, nil
}

func (w *fakeWrapper) UnwrapFileDEK(_ context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error) {
	block, err := aes.NewCipher(w.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nil, wrapped, []byte("test-wrap:"+orgID+":"+projectID+":"+fileID))
}

// fakePricer: estimates (bytes/4 tokens)*2000 picos + 1 micro floor;
// actuals (in+out+reasoning)*2000 picos.
type fakePricer struct{}

const picoPerToken = 2000

func (fakePricer) EstimateItem(_ context.Context, _ batch.Scope, _ string, itemBody []byte) (string, string, fixedpoint.Uint128Pico, error) {
	tokens := pricing.EstimateTokensFromUTF8Bytes(int64(len(itemBody)))
	p, err := fixedpoint.FromUint64(uint64(tokens * picoPerToken)).Add(fixedpoint.FromUint64(fixedpoint.PicosPerMicro))
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	return "rcv_test000000000000000001", "conn_batch_01", p, nil
}

func (fakePricer) ItemCost(_ context.Context, _ batch.Scope, _ string, _ string, usage batch.Usage) (fixedpoint.Uint128Pico, bool, error) {
	total := usage.InputTokens + usage.OutputTokens + usage.ReasoningTokens
	return fixedpoint.FromUint64(uint64(total * picoPerToken)), false, nil
}

// connByModelPricer pins different connections per model (R7 test).
type connByModelPricer struct{ fakePricer }

func (connByModelPricer) EstimateItem(_ context.Context, _ batch.Scope, model string, itemBody []byte) (string, string, fixedpoint.Uint128Pico, error) {
	_, _, picos, err := fakePricer{}.EstimateItem(context.Background(), batch.Scope{}, model, itemBody)
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	return "rcv_test000000000000000001", "conn_" + model, picos, nil
}

type fakeDispatcher struct{ ref string }

func (d fakeDispatcher) Dispatch(_ context.Context, _ batch.JobSnapshot) (string, error) {
	return d.ref, nil
}

type fakeAuth struct{ scope batch.Scope }

func (a *fakeAuth) Authenticate(_ http.ResponseWriter, _ *http.Request, _ string) (batch.Scope, func(), bool) {
	return a.scope, func() {}, true
}

type env struct {
	svc     *batch.Service
	handler *batch.Handler
	store   *staging.Store
	ledger  *ledger.Service
	auth    *fakeAuth
	scope   batch.Scope
	mux     *http.ServeMux
	mintN   int
}

func fakeMint(prefix string) func(string) (string, error) {
	n := 0
	return func(p string) (string, error) {
		n++
		suffix := fmt.Sprintf("%026d", n)
		switch p {
		case "bat":
			return "bat_" + suffix, nil
		case "esc":
			return "esc_" + suffix, nil
		default:
			return p + "_" + suffix, nil
		}
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	nowMs := int64(1_700_000_000_000)
	nowFn := func() int64 { return nowMs }
	dbPath := filepath.Join(t.TempDir(), "batch.db")
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: dbPath, NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{
		ID: "org_batch_01", Slug: "batch-org", DisplayName: "Batch Org",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Tenancy().CreateProject(ctx, "org_batch_01", port.CreateProjectParams{
		ID: "prj_batch_01", Slug: "batch-proj", DisplayName: "Batch Proj",
	}); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := staging.NewStore(staging.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		RootDir:       filepath.Join(t.TempDir(), "staged"),
		Wrapper:       &fakeWrapper{db: st.RawDB(), key: key},
		NowMs:         nowFn,
		FreeSpaceFunc: func(string) (int64, int64, error) { return 1 << 31, 1 << 32, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ledgerSvc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: nowFn, LeaseTTLMs: 90_000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledgerSvc.UpsertLedger(ctx, ledger.UpsertLedgerParams{
		OrgID: "org_batch_01", ScopeType: ledger.ScopeProject, ScopeID: "prj_batch_01",
		PeriodKind: ledger.PeriodMonthly, PeriodStartMs: nowMs - 10_000,
		PeriodEndMs: nowMs + 86_400_000, HardLimitMicros: 100_000_000,
	}); err != nil {
		t.Fatal(err)
	}
	scope := batch.Scope{OrgID: "org_batch_01", ProjectID: "prj_batch_01", EnvID: "env_01"}
	svc, err := batch.NewService(batch.Service{
		DB: st.RawDB(), Dialect: port.DialectSQLite,
		Ledger: ledgerSvc, Staging: store,
		Pricer:  fakePricer{},
		Scanner: files.GuardrailTextScanner{},
		NowMs:   nowFn, MintID: fakeMint("test"),
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{svc: svc, store: store, ledger: ledgerSvc, scope: scope}
	e.auth = &fakeAuth{scope: scope}
	e.handler, err = batch.NewHandler(batch.Handler{
		Svc: svc, Auth: e.auth,
		Guard: idempotency.NewGuard(idempotency.Config{NowMs: nowFn}),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.mux = http.NewServeMux()
	e.mux.HandleFunc("POST /v1/batches", e.handler.CreateOpenAI)
	e.mux.HandleFunc("GET /v1/batches", e.handler.ListOpenAI)
	e.mux.HandleFunc("GET /v1/batches/{batchId}", e.handler.GetOpenAI)
	e.mux.HandleFunc("POST /v1/batches/{batchId}/cancel", e.handler.CancelOpenAI)
	e.mux.HandleFunc("POST /v1/messages/batches", e.handler.CreateMessages)
	e.mux.HandleFunc("GET /v1/messages/batches/{batchId}", e.handler.GetMessages)
	e.mux.HandleFunc("POST /v1/messages/batches/{batchId}/cancel", e.handler.CancelMessages)
	return e
}

func (e *env) stagedReady(t *testing.T, lines []string) string {
	t.Helper()
	ctx := context.Background()
	data := []byte(strings.Join(lines, "\n") + "\n")
	sess, rec, err := e.store.BeginUpload(ctx, scopeOf(e.scope), staging.UploadMeta{
		Filename: "in.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: int64(len(data)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := sess.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if err := e.store.MarkReady(ctx, scopeOf(e.scope), rec.ID, "application/x-ndjson", hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	return rec.ID
}

func scopeOf(s batch.Scope) staging.Scope {
	return staging.Scope{OrgID: s.OrgID, ProjectID: s.ProjectID}
}

func jsonlItem(id, model string) string {
	return fmt.Sprintf(`{"custom_id":%q,"method":"POST","url":"/v1/chat/completions","body":{"model":%q,"messages":[{"role":"user","content":"hi"}]}}`, id, model)
}

func (e *env) createViaHTTP(t *testing.T, fileID string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"input_file_id":%q,"endpoint":"/v1/chat/completions","completion_window":"24h"}`, fileID)
	req := httptest.NewRequest(http.MethodPost, "/v1/batches", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

func decodeErrCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode err %q: %v", rec.Body.String(), err)
	}
	return body.Error.Code
}

func TestCreateHappyPathQueuesWithDurableEscrow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1"), jsonlItem("b", "m1"), jsonlItem("c", "m1")})
	rec := e.createViaHTTP(t, fileID)
	if rec.Code != http.StatusOK {
		t.Fatalf("create = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	id, _ := body["id"].(string)
	if !strings.HasPrefix(id, "bat_") || body["status"] != "QUEUED" {
		t.Fatalf("job = %v, want bat_ QUEUED", body)
	}
	job, err := e.svc.Get(ctx, e.scope, batch.DialectOpenAI, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.EscrowID == "" || job.RateCardVersionID == "" || job.PinnedConnectionID != "conn_batch_01" {
		t.Fatalf("job pin/version/escrow = %q/%q/%q", job.PinnedConnectionID, job.RateCardVersionID, job.EscrowID)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateActive || esc.EscrowKind != "BATCH_ESCROW" {
		t.Fatalf("escrow = %s/%s, want ESCROW_ACTIVE/BATCH_ESCROW", esc.State, esc.EscrowKind)
	}
	if esc.BillingPeriodRefMs != job.CreatedAtMs {
		t.Fatalf("billing_period_ref = %d, want created %d", esc.BillingPeriodRefMs, job.CreatedAtMs)
	}
	// Reaper exemption (AC-125-01): advancing past interactive TTLs and
	// reaping reservations must not touch the durable escrow.
	reaper, rerr := ledger.NewOrphanReservationReaper(e.ledger, 0, 10)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if n, rerr := reaper.ReapOnce(ctx); rerr != nil || n != 0 {
		t.Fatalf("reap n=%d err=%v", n, rerr)
	}
	esc2, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil || esc2.State != ledger.EscrowStateActive {
		t.Fatalf("escrow after reap = %v %v", esc2, err)
	}
}

func TestCreateRejectsNonReadyAndQuarantinedInputs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// UPLOADING (never finished): dlp_unscanned_file_egress_blocked.
	sess, upRec, err := e.store.BeginUpload(ctx, scopeOf(e.scope), staging.UploadMeta{
		Filename: "up.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte("{\"a\":1}\n")); err != nil {
		t.Fatal(err)
	}
	rec := e.createViaHTTP(t, upRec.ID)
	if rec.Code != http.StatusUnprocessableEntity || decodeErrCode(t, rec) != "dlp_unscanned_file_egress_blocked" {
		t.Fatalf("uploading create = %d code=%s body=%s", rec.Code, decodeErrCode(t, rec), rec.Body.String())
	}
	// QUARANTINED: quarantined_file_unusable.
	sess2, qRec, berr := e.store.BeginUpload(ctx, scopeOf(e.scope), staging.UploadMeta{
		Filename: "q.jsonl", Purpose: staging.PurposeBatch, DeclaredSize: 9,
	})
	if berr != nil {
		t.Fatal(berr)
	}
	if _, werr := sess2.Write([]byte("{\"a\":1}\n")); werr != nil {
		t.Fatal(werr)
	}
	if ferr := sess2.Finish(ctx); ferr != nil {
		t.Fatal(ferr)
	}
	if qerr := e.store.Quarantine(ctx, scopeOf(e.scope), qRec.ID); qerr != nil {
		t.Fatal(qerr)
	}
	qid := qRec.ID
	rec2 := e.createViaHTTP(t, qid)
	if rec2.Code != http.StatusUnprocessableEntity || decodeErrCode(t, rec2) != "quarantined_file_unusable" {
		t.Fatalf("quarantined create = %d code=%s body=%s", rec2.Code, decodeErrCode(t, rec2), rec2.Body.String())
	}
}

func TestCreateItemDLPRevalidationBlocksWithNoEscrow(t *testing.T) {
	e := newEnv(t)
	// Staged file bypasses the files broker scan (direct MarkReady);
	// batch re-validation must still block the PEM item pre-dispatch.
	evil := "{\"custom_id\":\"evil\",\"body\":{\"model\":\"m1\",\"content\":\"-----BEGIN RSA PRIVATE " + "KEY-----\"}}"
	fileID := e.stagedReady(t, []string{jsonlItem("ok", "m1"), evil})
	rec := e.createViaHTTP(t, fileID)
	if rec.Code != http.StatusUnprocessableEntity || decodeErrCode(t, rec) != "dlp_unscanned_file_egress_blocked" {
		t.Fatalf("evil create = %d code=%s body=%s", rec.Code, decodeErrCode(t, rec), rec.Body.String())
	}
	// No job rows were persisted (list is empty).
	list := e.doList(t)
	if len(list) != 0 {
		t.Fatalf("jobs after blocked create = %d, want 0", len(list))
	}
}

func (e *env) doList(t *testing.T) []map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/batches", nil)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}

func TestCancelQueuedReleasesEscrow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1")})
	job, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := e.svc.Cancel(ctx, e.scope, batch.DialectOpenAI, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != batch.StateCancelled {
		t.Fatalf("state = %s, want CANCELLED", cancelled.State)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateReleasedAborted {
		t.Fatalf("escrow state = %s, want RELEASED_ABORTED", esc.State)
	}
	if esc.ReleasedPicos.Cmp(esc.EscrowedPicos) != 0 {
		t.Fatalf("released = %s escrowed = %s, want full release", esc.ReleasedPicos, esc.EscrowedPicos)
	}
}

func TestFinalizePartialSettlementAndIdempotentReplay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1"), jsonlItem("b", "m1"), jsonlItem("c", "m1")})
	job, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.svc.ClaimNext(ctx, e.scope)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Job.ID != job.ID || snap.Job.State != batch.StateInProgress {
		t.Fatalf("claimed = %+v", snap.Job)
	}
	if _, err := e.svc.DispatchClaimed(ctx, e.scope, fakeDispatcher{ref: "batch_up_1"}, job.ID); err != nil {
		t.Fatal(err)
	}
	outcomes := []batch.ItemOutcome{
		{LineIndex: 0, CustomID: "a", Outcome: batch.OutcomeSucceeded, InputTokens: 100, OutputTokens: 50, UsageKnown: true},
		{LineIndex: 1, CustomID: "b", Outcome: batch.OutcomeFailedBilled, InputTokens: 10, OutputTokens: 5, UsageKnown: true},
		{LineIndex: 2, CustomID: "c", Outcome: batch.OutcomeFailedUnexecuted, UsageKnown: true},
	}
	done, err := e.svc.Finalize(ctx, e.scope, job.ID, batch.StateCompleted, outcomes)
	if err != nil {
		t.Fatal(err)
	}
	wantSettled := fixedpoint.FromUint64(uint64((150 + 15) * picoPerToken))
	if done.State != batch.StateCompleted || done.SettledPicos.Cmp(wantSettled) != 0 {
		t.Fatalf("done state/settled = %s/%s, want COMPLETED/%s", done.State, done.SettledPicos, wantSettled)
	}
	if done.SucceededItems != 1 || done.BilledFailedItems != 1 || done.UnexecutedItems != 1 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/1", done.SucceededItems, done.BilledFailedItems, done.UnexecutedItems)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateSettledActual {
		t.Fatalf("escrow state = %s", esc.State)
	}
	releasedWant, err := esc.EscrowedPicos.Sub(wantSettled)
	if err != nil {
		t.Fatal(err)
	}
	if esc.ReleasedPicos.Cmp(releasedWant) != 0 {
		t.Fatalf("released = %s, want %s", esc.ReleasedPicos, releasedWant)
	}
	// Replay: same settled_at, no double booking.
	again, err := e.svc.Finalize(ctx, e.scope, job.ID, batch.StateCompleted, outcomes)
	if err != nil {
		t.Fatal(err)
	}
	if again.SettledAtMs != done.SettledAtMs || again.SettledPicos.Cmp(wantSettled) != 0 {
		t.Fatalf("replay settled differs: %+v vs %+v", again, done)
	}
}

func TestFinalizeUnknownUsageBooksFullEscrowUnreconciled(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1")})
	job, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ClaimNext(ctx, e.scope); err != nil {
		t.Fatal(err)
	}
	// Upstream omitted usage counters post-dispatch: settle the FULL
	// escrow UNRECONCILED — never zero (AC-125-05).
	done, err := e.svc.Finalize(ctx, e.scope, job.ID, batch.StateFailed, []batch.ItemOutcome{
		{LineIndex: 0, CustomID: "a", Outcome: batch.OutcomeFailedBilled, UsageKnown: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.SettledPicos.Cmp(job.EscrowedPicos) != 0 || done.SettlementState != "SETTLED_UNRECONCILED" {
		t.Fatalf("settled/state = %s/%s, want full escrow SETTLED_UNRECONCILED", done.SettledPicos, done.SettlementState)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateSettledUnreconciled || !esc.ReleasedPicos.IsZero() {
		t.Fatalf("escrow = %s released=%s", esc.State, esc.ReleasedPicos)
	}
}

// CR R3: mixed known/unknown usage books known actuals + unknown
// estimates capped at escrow; the verifiably-unexecuted remainder
// releases instead of being suppressed by a full-escrow booking.
func TestFinalizeMixedUnknownUsageReleasesRemainder(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	lineB := jsonlItem("b", "m1")
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1"), lineB})
	job, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ClaimNext(ctx, e.scope); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DispatchClaimed(ctx, e.scope, fakeDispatcher{ref: "batch_up_1"}, job.ID); err != nil {
		t.Fatal(err)
	}
	done, err := e.svc.Finalize(ctx, e.scope, job.ID, batch.StateCompleted, []batch.ItemOutcome{
		{LineIndex: 0, CustomID: "a", Outcome: batch.OutcomeSucceeded, InputTokens: 10, OutputTokens: 5, UsageKnown: true},
		{LineIndex: 1, CustomID: "b", Outcome: batch.OutcomeFailedBilled, UsageKnown: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	estB, err := fixedpoint.FromUint64(uint64(pricing.EstimateTokensFromUTF8Bytes(int64(len(lineB))) * picoPerToken)).Add(fixedpoint.FromUint64(fixedpoint.PicosPerMicro))
	if err != nil {
		t.Fatal(err)
	}
	wantSettled, err := fixedpoint.FromUint64(uint64(15 * picoPerToken)).Add(estB)
	if err != nil {
		t.Fatal(err)
	}
	if done.SettledPicos.Cmp(wantSettled) != 0 || done.SettlementState != "SETTLED_UNRECONCILED" {
		t.Fatalf("settled/state = %s/%s, want %s/SETTLED_UNRECONCILED", done.SettledPicos, done.SettlementState, wantSettled)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	wantReleased, err := job.EscrowedPicos.Sub(wantSettled)
	if err != nil {
		t.Fatal(err)
	}
	if wantReleased.IsZero() || esc.ReleasedPicos.Cmp(wantReleased) != 0 {
		t.Fatalf("released = %s, want %s (nonzero remainder)", esc.ReleasedPicos, wantReleased)
	}
}

func TestCancelInProgressRetainsEscrowThenContinuedSettles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1"), jsonlItem("b", "m1")})
	job, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ClaimNext(ctx, e.scope); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DispatchClaimed(ctx, e.scope, fakeDispatcher{ref: "batch_up_2"}, job.ID); err != nil {
		t.Fatal(err)
	}
	cancelling, err := e.svc.Cancel(ctx, e.scope, batch.DialectOpenAI, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelling.State != batch.StateCancelling {
		t.Fatalf("state = %s, want CANCELLING", cancelling.State)
	}
	esc, err := e.ledger.GetBudgetEscrow(ctx, e.scope.OrgID, job.EscrowID)
	if err != nil || esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow during CANCELLING = %v %v, want ACTIVE retained", esc, err)
	}
	done, err := e.svc.Finalize(ctx, e.scope, job.ID, batch.StateCancelled, []batch.ItemOutcome{
		{LineIndex: 0, CustomID: "a", Outcome: batch.OutcomeContinuedPostCancel, InputTokens: 10, OutputTokens: 5, UsageKnown: true},
		{LineIndex: 1, CustomID: "b", Outcome: batch.OutcomeCancelledUnexecuted, UsageKnown: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := fixedpoint.FromUint64(uint64(15 * picoPerToken))
	if done.SettledPicos.Cmp(want) != 0 || done.State != batch.StateCancelled {
		t.Fatalf("settled/state = %s/%s, want %s/CANCELLED", done.SettledPicos, done.State, want)
	}
}

// CR R7b: items resolving different connections under one rate-card
// version are rejected, never silently pinned to item 1's connection.
func TestCreateRejectsPerItemConnectionDivergence(t *testing.T) {
	e := newEnv(t)
	e.svc.Pricer = connByModelPricer{}
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1"), jsonlItem("b", "m2")})
	_, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if !errors.Is(err, batch.ErrConnectionUnresolved) {
		t.Fatalf("create err = %v, want ErrConnectionUnresolved", err)
	}
}

func TestMessagesDialectAndCrossProjectProbe(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	msgLine := "{\"custom_id\":\"m1\",\"params\":{\"model\":\"claude\",\"max_tokens\":16,\"messages\":[]}}"
	fileID := e.stagedReady(t, []string{msgLine})
	body := fmt.Sprintf(`{"input_file_id":%q,"endpoint":"/v1/messages","completion_window":"24h"}`, fileID)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages/batches", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages create = %d body=%s", rec.Code, rec.Body.String())
	}
	id, _ := decodeBody(t, rec)["id"].(string)
	job, err := e.svc.Get(ctx, e.scope, batch.DialectAnthropic, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(ctx, e.scope, batch.DialectOpenAI, id); !errors.Is(err, batch.ErrNotFound) {
		t.Fatalf("cross-dialect get err = %v, want ErrNotFound", err)
	}
	if job.Dialect != batch.DialectAnthropic {
		t.Fatalf("dialect = %s, want ANTHROPIC_BATCH", job.Dialect)
	}
	e.auth.scope.ProjectID = "prj_other_01"
	probe := httptest.NewRequest(http.MethodGet, "/v1/messages/batches/"+id, nil)
	prec := httptest.NewRecorder()
	e.mux.ServeHTTP(prec, probe)
	if prec.Code != http.StatusNotFound {
		t.Fatalf("cross-project probe = %d, want 404", prec.Code)
	}
}

func TestFinalizeIncompleteOutcomesRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fileID := e.stagedReady(t, []string{jsonlItem("a", "m1"), jsonlItem("b", "m1")})
	job, err := e.svc.Create(ctx, e.scope, batch.DialectOpenAI, batch.CreateRequest{
		InputFileID: fileID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ClaimNext(ctx, e.scope); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Finalize(ctx, e.scope, job.ID, batch.StateCompleted, []batch.ItemOutcome{
		{LineIndex: 0, CustomID: "a", Outcome: batch.OutcomeSucceeded, InputTokens: 1, UsageKnown: true},
	})
	if err == nil {
		t.Fatal("incomplete outcomes accepted, want rejection")
	}
	after, err := e.svc.Get(ctx, e.scope, batch.DialectOpenAI, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.HasSettledAt {
		t.Fatal("job settled despite incomplete outcomes")
	}
}
