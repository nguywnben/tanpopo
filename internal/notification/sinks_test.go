// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

func testAuditRow() AuditExportRow {
	return AuditExportRow{
		SeqNo: 42, ChainKey: "org_test", OrgID: "org_test",
		ActorKind: "PRINCIPAL", ActorID: "prc_1",
		EntryPoint: "admin_api", EventType: "kill_switch.triggered",
		TargetType: "kill_switch", TargetID: "ks_1",
		CreatedAtMs:  1_700_000_000_000,
		PrevHash:     strings.Repeat("a", 64),
		EntryHash:    strings.Repeat("b", 64),
		MetadataJSON: `{"reason":"investigation","api_key":"sk-LEAK","nested":{"prompt":"raw prompt text","depth":2}}`,
	}
}

func TestOCSFMapperCarriesChainProofsAndScrubs(t *testing.T) {
	mapped := MapOCSF(testAuditRow())
	raw, _ := json.Marshal(mapped)
	s := string(raw)
	if !strings.Contains(s, strings.Repeat("b", 64)) {
		t.Fatalf("entry_hash proof missing: %s", s)
	}
	if !strings.Contains(s, "kill_switch.triggered") {
		t.Fatalf("event type missing: %s", s)
	}
	if strings.Contains(s, "sk-LEAK") || strings.Contains(s, "raw prompt text") {
		t.Fatalf("secret/prompt material leaked into OCSF export: %s", s)
	}
	if mapped["category_uid"] == nil {
		t.Fatalf("OCSF category_uid missing: %s", s)
	}
	cef := FormatCEF(testAuditRow())
	if !strings.HasPrefix(cef, "CEF:0|") || !strings.Contains(cef, strings.Repeat("b", 64)) {
		t.Fatalf("CEF malformed: %q", cef)
	}
}

func testRollupRow() RollupRow {
	return RollupRow{
		OrgID: "org_test", ProjectID: "prj_1", EnvID: "env_1",
		VirtualKeyID: "vk_1", LogicalModelSlug: "gpt-5",
		BucketStartMs:     1_699_920_000_000,
		RequestCount:      7,
		ExactPicos:        "1500000000000", // $1.50
		EstimatedPicos:    "250000000000",  // $0.25
		UnreconciledPicos: "0",
		InputTokens:       100,
		OutputTokens:      50,
		Pseudonym:         "psu_abc123",
	}
}

func TestFOCUSMapperSplitsAccuracyTiers(t *testing.T) {
	rows, err := MapFOCUS(testRollupRow())
	if err != nil {
		t.Fatal(err)
	}
	// Malformed picos fail closed (never silently dropped).
	bad := testRollupRow()
	bad.ExactPicos = "not-a-number"
	if _, merr := MapFOCUS(bad); merr == nil {
		t.Fatalf("malformed picos must error")
	}
	if len(rows) != 2 {
		t.Fatalf("expected ACTUAL+ESTIMATED rows, got %d: %v", len(rows), rows)
	}
	byTier := map[string]map[string]any{}
	for _, r := range rows {
		byTier[r["usage_accuracy"].(string)] = r
	}
	if byTier["ACTUAL"]["billed_cost"] != "1.500000000000" {
		t.Fatalf("actual billed_cost mismatch: %v", byTier["ACTUAL"]["billed_cost"])
	}
	if byTier["ESTIMATED"]["billed_cost"] != "0.250000000000" {
		t.Fatalf("estimated billed_cost mismatch: %v", byTier["ESTIMATED"]["billed_cost"])
	}
	if byTier["ACTUAL"]["psu_pseudonym"] != "psu_abc123" {
		t.Fatalf("pseudonym must be preserved: %v", byTier["ACTUAL"])
	}
	if byTier["ACTUAL"]["billing_currency"] != "USD" {
		t.Fatalf("currency must be USD")
	}
}

func TestSplunkHECSenderAuthAndFailClosed(t *testing.T) {
	rec := &recordingDoer{status: 200}
	sender := NewSplunkHECSender(
		func(ctx context.Context) (string, func(), error) {
			return "https://splunk.example.test:8088/services/collector/event", func() {}, nil
		},
		func(ctx context.Context) (string, func(), error) { return "hec-token-value", func() {}, nil },
		rec, "tanpopo-audit")
	payload, _ := json.Marshal(MapOCSF(testAuditRow()))
	if err := sender.SendJSON(context.Background(), payload); err != nil {
		t.Fatalf("send: %v", err)
	}
	if rec.last.Header.Get("Authorization") != "Splunk hec-token-value" {
		t.Fatalf("splunk auth header mismatch: %q", rec.last.Header.Get("Authorization"))
	}
	if !strings.Contains(string(rec.raw), `"sourcetype":"tanpopo:audit"`) {
		t.Fatalf("hec envelope missing sourcetype: %s", rec.raw)
	}
	unwired := SplunkHECSender{}
	if err := unwired.SendJSON(context.Background(), payload); !errors.Is(err, ErrChatOpsNotConfigured) {
		t.Fatalf("unwired sender must fail closed, got %v", err)
	}
}

func TestAuditExportWatermarkAdvanceOnlyAfter2xx(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	rows := []AuditExportRow{testAuditRow()}
	var advanced int64 = -1
	deps := AuditExportDeps{
		Now: func() time.Time { return now },
		List: func(ctx context.Context, orgID string, afterSeq int64, limit int) ([]AuditExportRow, error) {
			if afterSeq >= 42 {
				return nil, nil
			}
			return rows, nil
		},
		LoadCursor: func(ctx context.Context, orgID, sinkID string) (SinkCursor, bool, error) {
			return SinkCursor{SinkID: sinkID, OrgID: orgID, LastSeqNo: 41, UpdatedAtMs: now.Add(-time.Minute).UnixMilli()}, true, nil
		},
		Advance: func(ctx context.Context, orgID, sinkID string, seq, bucketMs int64) error {
			advanced = seq
			return nil
		},
		Send: func(ctx context.Context, payload []byte) error {
			return errors.New("downstream 503")
		},
	}
	res, err := RunAuditExport(ctx, deps, "splunk-hec", "org_test", 100)
	if err == nil {
		t.Fatalf("send failure must error")
	}
	if advanced != -1 {
		t.Fatalf("cursor must hold on send failure, advanced to %d", advanced)
	}
	if res.Sent != 0 {
		t.Fatalf("no rows may count as sent on failure: %+v", res)
	}
	deps.Send = func(ctx context.Context, payload []byte) error { return nil }
	res, err = RunAuditExport(ctx, deps, "splunk-hec", "org_test", 100)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if res.Sent != 1 || res.CursorSeq != 42 || advanced != 42 {
		t.Fatalf("watermark must advance to 42: %+v advanced=%d", res, advanced)
	}
}

func TestAuditExportLagHook(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	var lagSink string
	deps := AuditExportDeps{
		Now: func() time.Time { return now },
		List: func(ctx context.Context, orgID string, afterSeq int64, limit int) ([]AuditExportRow, error) {
			return nil, nil
		},
		LoadCursor: func(ctx context.Context, orgID, sinkID string) (SinkCursor, bool, error) {
			return SinkCursor{SinkID: sinkID, OrgID: orgID, LastSeqNo: 42, UpdatedAtMs: now.Add(-3 * time.Hour).UnixMilli()}, true, nil
		},
		Advance: func(ctx context.Context, orgID, sinkID string, seq, bucketMs int64) error { return nil },
		Send:    func(ctx context.Context, payload []byte) error { return nil },
		LagHook: func(orgID, sinkID string, lagMs int64) { lagSink = sinkID },
	}
	res, err := RunAuditExport(ctx, deps, "splunk-hec", "org_test", 100)
	if err != nil {
		t.Fatalf("lag export: %v", err)
	}
	if !res.Lagged || lagSink != "splunk-hec" {
		t.Fatalf("sustained lag must raise ALT hook: %+v hook=%q", res, lagSink)
	}
}

func TestRollupBackfillDeterministicBatches(t *testing.T) {
	ctx := context.Background()
	sent := [][]byte{}
	deps := RollupBackfillDeps{
		ListWindow: func(ctx context.Context, orgID string, fromMs, toMs int64) ([]RollupRow, error) {
			return []RollupRow{testRollupRow()}, nil
		},
		Send: func(ctx context.Context, batchID string, payload []byte) error {
			sent = append(sent, append([]byte(nil), payload...))
			return nil
		},
	}
	res1, err := RunRollupBackfill(ctx, deps, "snowflake", "org_test", 1_699_920_000_000, 1_700_006_400_000)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	res2, err := RunRollupBackfill(ctx, deps, "snowflake", "org_test", 1_699_920_000_000, 1_700_006_400_000)
	if err != nil {
		t.Fatalf("backfill2: %v", err)
	}
	if res1.Rows != 2 || len(res1.BatchIDs) != 1 {
		t.Fatalf("unexpected backfill result: %+v", res1)
	}
	if len(res2.BatchIDs) != 1 || res2.BatchIDs[0] != res1.BatchIDs[0] {
		t.Fatalf("batch ids must be deterministic/idempotent: %v vs %v", res1.BatchIDs, res2.BatchIDs)
	}
	if len(sent) != 2 || string(sent[0]) != string(sent[1]) {
		t.Fatalf("backfill payloads must be byte-identical across reruns")
	}
}

func TestSinkPipelineNamesDistinctForSharedPrefix(t *testing.T) {
	// D-0091-D: two sinks sharing an 8-char id prefix must not
	// share a cursor row (plain <sink8> truncation not approved).
	a := sinkPipelineName("splunk-hec-prod-eu")
	b := sinkPipelineName("splunk-hec-prod-us")
	if a == b {
		t.Fatalf("pipeline names collide for shared-prefix sinks: %q", a)
	}
	if len(a) > 32 || len(b) > 32 {
		t.Fatalf("pipeline name exceeds 32 chars: %q %q", a, b)
	}
	if a != sinkPipelineName("splunk-hec-prod-eu") {
		t.Fatalf("pipeline name must be deterministic")
	}
}

func TestSinkStoreCursorRoundtrip(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ddl := []string{
		`CREATE TABLE rollup_watermarks (org_id TEXT NOT NULL, pipeline_name TEXT NOT NULL DEFAULT 'HOURLY_FINOPS', last_settled_at_ms INTEGER NOT NULL DEFAULT 0, last_settlement_id TEXT NOT NULL DEFAULT '', dirty_since_ms INTEGER, updated_at_ms INTEGER NOT NULL, PRIMARY KEY (org_id, pipeline_name))`,
		`CREATE TABLE audit_events (id TEXT NOT NULL, created_at_ms INTEGER NOT NULL, org_id TEXT, chain_key TEXT NOT NULL, seq_no INTEGER NOT NULL, actor_kind TEXT NOT NULL, actor_id TEXT NOT NULL, entry_point TEXT NOT NULL, event_type TEXT NOT NULL, target_type TEXT NOT NULL, target_id TEXT NOT NULL, request_id TEXT, metadata_json TEXT NOT NULL DEFAULT '{}', prev_hash TEXT NOT NULL, entry_hash TEXT NOT NULL, PRIMARY KEY (chain_key, seq_no, created_at_ms))`,
		`CREATE TABLE usage_rollups_hourly (org_id TEXT NOT NULL, project_id TEXT NOT NULL, env_id TEXT NOT NULL, virtual_key_id TEXT NOT NULL, logical_model_slug TEXT NOT NULL, bucket_start_ms INTEGER NOT NULL, request_count INTEGER NOT NULL DEFAULT 0, exact_picos TEXT NOT NULL DEFAULT '0', estimated_picos TEXT NOT NULL DEFAULT '0', unreconciled_picos TEXT NOT NULL DEFAULT '0', input_tokens_sum INTEGER NOT NULL DEFAULT 0, output_tokens_sum INTEGER NOT NULL DEFAULT 0, updated_at_ms INTEGER NOT NULL, PRIMARY KEY (org_id, project_id, env_id, virtual_key_id, logical_model_slug, bucket_start_ms))`,
	}
	for _, stmt := range ddl {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	store := NewStore(db, port.DialectSQLite)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := store.AdvanceSinkCursorTx(ctx, tx, "org_test", "splunk-hec", 42, 1_699_920_000_000); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cursor, found, err := store.LoadSinkCursor(ctx, db, "org_test", "splunk-hec")
	if err != nil || !found || cursor.LastSeqNo != 42 {
		t.Fatalf("cursor roundtrip: %+v found=%v err=%v", cursor, found, err)
	}
	// Org isolation: another org sees no cursor and no rows.
	if _, found, err := store.LoadSinkCursor(ctx, db, "org_other", "splunk-hec"); err != nil || found {
		t.Fatalf("cross-org cursor leak: found=%v err=%v", found, err)
	}
	if _, err := db.Exec(`INSERT INTO audit_events (id, created_at_ms, org_id, chain_key, seq_no, actor_kind, actor_id, entry_point, event_type, target_type, target_id, metadata_json, prev_hash, entry_hash) VALUES ('a1', 1000, 'org_test', 'org_test', 43, 'PRINCIPAL', 'p1', 'admin_api', 'x.y', 't', 't1', '{}', ?, ?)`,
		strings.Repeat("a", 64), strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListAuditAfter(ctx, db, "org_test", 42, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list audit: %v rows=%d", err, len(rows))
	}
	rows, err = store.ListAuditAfter(ctx, db, "org_other", 0, 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("cross-org audit leak: %v rows=%d", err, len(rows))
	}
	// D-0091-D confirmation hermetics: resume across a fresh Store
	// instance on the same DB, monotonic regression rejection, and
	// Org B advancement never moves Org A rows/cursors.
	fresh := NewStore(db, port.DialectSQLite)
	freshCursor, found, err := fresh.LoadSinkCursor(ctx, db, "org_test", "splunk-hec")
	if err != nil || !found || freshCursor.LastSeqNo != 42 {
		t.Fatalf("fresh-instance resume: %+v found=%v err=%v", freshCursor, found, err)
	}
	tx2, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceSinkCursorTx(ctx, tx2, "org_test", "splunk-hec", 10, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceSinkCursorTx(ctx, tx2, "org_other", "splunk-hec", 99, 1); err != nil {
		t.Fatal(err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	afterRegression, _, err := fresh.LoadSinkCursor(ctx, db, "org_test", "splunk-hec")
	if err != nil || afterRegression.LastSeqNo != 42 {
		t.Fatalf("monotonic guard: seq regressed to %d (err %v)", afterRegression.LastSeqNo, err)
	}
	otherCursor, found, err := fresh.LoadSinkCursor(ctx, db, "org_other", "splunk-hec")
	if err != nil || !found || otherCursor.LastSeqNo != 99 {
		t.Fatalf("org B cursor independent: %+v found=%v err=%v", otherCursor, found, err)
	}
	rows, err = fresh.ListAuditAfter(ctx, db, "org_test", 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("org A rows must survive org B advancement: %v rows=%d", err, len(rows))
	}
}
