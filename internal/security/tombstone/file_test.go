// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tombstone

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFileJournalAndAnchor_Roundtrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	rig := newTestRig(t)
	rig.v.Journal = NewFileJournal(dir)
	rig.v.Anchor = NewFileAnchor(filepath.Join(dir, "witness-tip-anchor.json"))
	genesis := rig.publishGenesis(t)
	e2 := rig.publish(t, KindCredentialRevoked, tenantPayload(), Signer{KeyID: "wit_v1", PrivateKey: rig.witV1})

	// Fresh instances over the same dir see identical state.
	j2 := NewFileJournal(dir)
	entries, err := j2.Entries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].EntrySHA256 != genesis.EntrySHA256 || entries[1].EntrySHA256 != e2.EntrySHA256 {
		t.Fatalf("roundtrip entries = %+v", entries)
	}
	if entries[1].Payload == nil {
		t.Fatal("payload lost in roundtrip")
	}
	a2 := NewFileAnchor(filepath.Join(dir, "witness-tip-anchor.json"))
	anchor, err := a2.Load(ctx)
	if err != nil || anchor == nil || anchor.MinRequiredSeq != 2 || anchor.HeadSHA256 != e2.EntrySHA256 {
		t.Fatalf("anchor roundtrip = %+v err=%v", anchor, err)
	}
	// Conditional-put: re-appending identical head is idempotent; a forked
	// head (same seq, different hash) is rejected.
	if err := j2.Append(ctx, e2); err != nil {
		t.Fatalf("idempotent re-append: %v", err)
	}
	forked := e2
	forked.SignatureB64 = "AAAA"
	if err := j2.Append(ctx, forked); err == nil {
		t.Fatal("forked head append accepted")
	}
	// On-disk shape: one 020d file per seq under witness/.
	names, err := os.ReadDir(filepath.Join(dir, "witness"))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 {
		t.Fatalf("journal files = %v", names)
	}
}
