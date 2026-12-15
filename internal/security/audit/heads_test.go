// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package audit

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// TP-IMP-0053/FND-002: appends advance audit_chain_heads in O(1); a legacy
// chain whose head row is missing is seeded once from the events tip.
func TestChainHeadsAdvanceAndSeedLegacyChain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fk := clock.NewFakeClock(clock.DefaultFakeStart())
	st, _ := openAuditTestDB(t, fk)
	db := st.RawDB()

	orgA, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "heads-org-a", DisplayName: "Heads Org A"})
	if err != nil {
		t.Fatal(err)
	}
	lg, err := NewLogger(LoggerConfig{DB: db, NowMs: func() int64 { return fk.Now().UTC().UnixMilli() }})
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	appendEv := func(orgPtr *string, i int) {
		t.Helper()
		fk.Advance(10)
		if err := lg.Append(ctx, port.AuditEvent{
			CreatedAtMs:  fk.Now().UTC().UnixMilli(),
			OrgID:        orgPtr,
			ActorKind:    "PRINCIPAL",
			ActorID:      "prn_heads",
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "chain_head.test",
			TargetType:   "virtual_key",
			TargetID:     fmt.Sprintf("vk_heads_%d", i),
			MetadataJSON: `{"ok":true}`,
		}); err != nil {
			t.Fatalf("Append #%d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		appendEv(&orgA.ID, i)
	}
	assertHeadMatchesTip(t, db, orgA.ID, 3)

	// Simulate a pre-heads legacy chain: wipe the head row, append once, and
	// verify the append re-seeds from the events tip without forking seq_no.
	if _, err := db.ExecContext(ctx, `DELETE FROM audit_chain_heads WHERE chain_key = ?`, orgA.ID); err != nil {
		t.Fatalf("wipe head: %v", err)
	}
	appendEv(&orgA.ID, 3)
	assertHeadMatchesTip(t, db, orgA.ID, 4)

	// SYSTEM chain: org_id IS NULL head row with chain_key = 'SYSTEM'.
	appendEv(nil, 0)
	assertHeadMatchesTip(t, db, SystemChainKey, 1)
}

func assertHeadMatchesTip(t *testing.T, db *sql.DB, chainKey string, wantSeq int64) {
	t.Helper()
	ctx := context.Background()
	var headSeq int64
	var headHash string
	var headOrg sql.NullString
	if err := db.QueryRowContext(ctx,
		`SELECT org_id, last_seq_no, last_entry_hash FROM audit_chain_heads WHERE chain_key = ?`, chainKey,
	).Scan(&headOrg, &headSeq, &headHash); err != nil {
		t.Fatalf("read head %q: %v", chainKey, err)
	}
	if headSeq != wantSeq {
		t.Fatalf("head %q seq = %d, want %d", chainKey, headSeq, wantSeq)
	}
	if chainKey == SystemChainKey {
		if headOrg.Valid {
			t.Fatalf("SYSTEM head org_id = %q, want NULL", headOrg.String)
		}
	} else if !headOrg.Valid || headOrg.String != chainKey {
		t.Fatalf("head %q org_id = %v, want %q", chainKey, headOrg, chainKey)
	}
	var tipSeq int64
	var tipHash string
	if err := db.QueryRowContext(ctx,
		`SELECT seq_no, entry_hash FROM audit_events WHERE chain_key = ? ORDER BY seq_no DESC LIMIT 1`, chainKey,
	).Scan(&tipSeq, &tipHash); err != nil {
		t.Fatalf("read events tip %q: %v", chainKey, err)
	}
	if tipSeq != headSeq || tipHash != headHash {
		t.Fatalf("head/tip divergence for %q: head=(%d,%s) tip=(%d,%s)", chainKey, headSeq, headHash, tipSeq, tipHash)
	}
}
