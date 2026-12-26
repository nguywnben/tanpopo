// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

func appendTestEvents(t *testing.T, logger *Logger, orgID string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		id, err := idgen.New(idgen.PrefixAudit)
		if err != nil {
			t.Fatal(err)
		}
		ev := port.AuditEvent{
			ID: id, CreatedAtMs: int64(1700000000000 + i), OrgID: &orgID,
			ActorKind: "PRINCIPAL", ActorID: "principal-1",
			EntryPoint: port.AuditEntryPointAdminAPI,
			EventType:  "test.event", TargetType: "widget", TargetID: "w1",
			MetadataJSON: `{"i":1}`,
		}
		if err := logger.Append(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTP0080ExportVerifyRoundTripAndTamper(t *testing.T) {
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	store, _ := openAuditTestDB(t, fk)
	logger, err := NewLogger(LoggerConfig{DB: store.RawDB(), NowMs: func() int64 { return fk.Now().UTC().UnixMilli() }})
	if err != nil {
		t.Fatal(err)
	}
	orgID := "org-export-1"
	appendTestEvents(t, logger, orgID, 5)

	events, err := ListExportEvents(context.Background(), store.RawDB(), orgID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 {
		t.Fatalf("export events=%d want 5", len(events))
	}
	var buf bytes.Buffer
	if err := WriteExportJSONL(&buf, events); err != nil {
		t.Fatal(err)
	}
	anchor := &ChainAnchor{ChainKey: orgID, TerminalSeqNo: events[4].SeqNo, TerminalHash: events[4].EntryHash, Source: "audit_chain_heads"}
	report, err := VerifyExportedChain(bytes.NewReader(buf.Bytes()), anchor)
	if err != nil {
		t.Fatalf("verify exported: %v", err)
	}
	if !report.Valid || report.VerifiedCount != 5 || report.LastSeqNo != 5 {
		t.Fatalf("unexpected report %+v", report)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")

	// 1-char payload tamper: change metadata i value in line 2.
	var ev2 map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &ev2); err != nil {
		t.Fatal(err)
	}
	ev2["metadata"] = map[string]any{"i": 2}
	tampered, _ := json.Marshal(ev2)
	bad := append([]string{}, lines...)
	bad[1] = string(tampered)
	_, err = VerifyExportedChain(strings.NewReader(strings.Join(bad, "\n")+"\n"), anchor)
	if !errors.Is(err, ErrAuditTampered) {
		t.Fatalf("tamper: err=%v want ErrAuditTampered", err)
	}

	// Tail truncation: drop last 3 lines, anchor must catch it.
	truncated := strings.Join(lines[:2], "\n") + "\n"
	_, err = VerifyExportedChain(strings.NewReader(truncated), anchor)
	if !errors.Is(err, ErrAuditTampered) {
		t.Fatalf("truncation: err=%v want ErrAuditTampered", err)
	}

	// Without anchor the truncated export is internally consistent;
	// with the genesis-anchored full export it still verifies.
	report, err = VerifyExportedChain(strings.NewReader(truncated), nil)
	if err != nil || !report.Valid {
		t.Fatalf("unanchored truncated verify: report=%+v err=%v", report, err)
	}
}
