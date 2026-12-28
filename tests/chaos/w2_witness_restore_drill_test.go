// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package chaos_test

// TP-IMP-0084 — Wave W2 exit gate custody drill (QA-owned, test-only
// harness). Exercises the hardened WitnessTipAnchor port
// (TP-IMP-0052, FND-007) and the 5D WORM archive port (TP-IMP-0078,
// ADR-CAND-24) through their production file/cloud implementations:
//
//   - Crash mid-anchor: a fresh Verifier over the same on-disk
//     journal+anchor replays exactly the unapplied tail and reports
//     serving-ready (restart is a new process over durable files, not
//     in-memory state).
//   - Forked tip rejection: FileAnchor.Advance refuses a same-seq
//     divergent hash and any sequence regression; a tampered journal
//     entry is rejected as ERR_WITNESS_FORK_DETECTED.
//   - Anti-rollback: a journal truncated below the anchored tip is
//     rejected as ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR.
//   - Restore from copy is read-only: restoring and verifying from a
//     copied tree (and re-verifying the source tree) mutates no file
//     in either tree (hash-compared before/after).
//   - WORM Object-Lock retention: every cloud PUT carries
//     x-amz-object-lock-mode=COMPLIANCE (legal-hold ON for payload
//     objects) over an injected hermetic S3 transport; the local
//     hash-chain sink preserves sequence continuity across a copied
//     restore, and sequence gaps are rejected.
//
// Run: CGO_ENABLED=0 go test ./tests/chaos/ -run TestW2WitnessRestoreDrill -count=1

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/storage/worm"
)

func w2WitnessKey(seed byte) ed25519.PrivateKey {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = seed
	}
	return ed25519.NewKeyFromSeed(s)
}

func w2WitnessPubB64(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
}

type w2WitnessRig struct {
	v       *tombstone.Verifier
	applied atomic.Int64
	nowMs   atomic.Int64
	replay  []int64
	mu      sync.Mutex
	wit     ed25519.PrivateKey
	quorum  []ed25519.PrivateKey
	tip     tombstone.Entry
	entries []tombstone.Entry
}

func w2WitnessNewRig(t *testing.T, journalDir, anchorPath string) *w2WitnessRig {
	t.Helper()
	rig := &w2WitnessRig{
		wit:    w2WitnessKey(0x41),
		quorum: []ed25519.PrivateKey{w2WitnessKey(0xb1), w2WitnessKey(0xb2), w2WitnessKey(0xb3)},
	}
	rig.nowMs.Store(1_700_000_100_000)
	rig.v = w2WitnessVerifier(rig, journalDir, anchorPath)
	return rig
}

func w2WitnessVerifier(rig *w2WitnessRig, journalDir, anchorPath string) *tombstone.Verifier {
	return &tombstone.Verifier{
		Journal:    tombstone.NewFileJournal(journalDir),
		Anchor:     tombstone.NewFileAnchor(anchorPath),
		InstanceID: "inst_w2gate_01",
		GenesisKeys: map[string]ed25519.PublicKey{
			"wit_v1": rig.wit.Public().(ed25519.PublicKey),
		},
		AppliedSeq: func(context.Context) (int64, error) { return rig.applied.Load(), nil },
		Replay: func(_ context.Context, e tombstone.Entry) error {
			rig.mu.Lock()
			defer rig.mu.Unlock()
			rig.replay = append(rig.replay, e.Seq)
			rig.applied.Store(e.Seq)
			return nil
		},
		NowMs: func() int64 { return rig.nowMs.Add(1000) },
	}
}

func (r *w2WitnessRig) publish(t *testing.T, kind tombstone.EntryKind, payload map[string]any) tombstone.Entry {
	t.Helper()
	e, err := r.v.Publish(context.Background(), kind, payload,
		tombstone.Signer{KeyID: "wit_v1", PrivateKey: r.wit}, nil, nil)
	if err != nil {
		t.Fatalf("w2witness publish %s: %v", kind, err)
	}
	r.tip = e
	r.entries = append(r.entries, e)
	return e
}

func (r *w2WitnessRig) genesisPayload() map[string]any {
	pubs := make([]any, 0, len(r.quorum))
	for _, q := range r.quorum {
		pubs = append(pubs, w2WitnessPubB64(q))
	}
	sort.Slice(pubs, func(i, j int) bool { return pubs[i].(string) < pubs[j].(string) })
	return map[string]any{
		"ed25519_key_id":               "wit_v1",
		"ed25519_pubkey_b64":           w2WitnessPubB64(r.wit),
		"root_recovery_quorum_pubkeys": pubs,
	}
}

func w2WitnessTreeHash(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		sum := sha256.Sum256(raw)
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		out[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("w2witness tree hash %s: %v", root, err)
	}
	return out
}

func w2WitnessCopyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if merr := os.MkdirAll(filepath.Dir(target), 0o750); merr != nil {
			return merr
		}
		return os.WriteFile(target, raw, 0o640)
	})
	if err != nil {
		t.Fatalf("w2witness copy %s -> %s: %v", src, dst, err)
	}
}

func w2WitnessEqualHashes(t *testing.T, label string, a, b map[string]string) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("w2witness %s: file count drift %d -> %d (%v -> %v)", label, len(a), len(b), a, b)
	}
	for rel, h := range a {
		if b[rel] != h {
			t.Fatalf("w2witness %s: %s mutated %s -> %s (restore must be read-only)", label, rel, h, b[rel])
		}
	}
}

// w2WitnessFakeS3 is a hermetic S3-compatible store recording the
// Object-Lock headers carried by every PUT (the retention witness).
type w2WitnessPut struct {
	Path      string
	LockMode  string
	LegalHold string
}

type w2WitnessFakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    []w2WitnessPut
}

func (f *w2WitnessFakeS3) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			f.objects[r.URL.Path] = body
			f.puts = append(f.puts, w2WitnessPut{
				Path:      r.URL.Path,
				LockMode:  r.Header.Get("x-amz-object-lock-mode"),
				LegalHold: r.Header.Get("x-amz-legal-hold"),
			})
			w.Header().Set("ETag", `"w2etag"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			prefix := r.URL.Query().Get("prefix")
			var keys []string
			for k := range f.objects {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var b strings.Builder
			b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
			for _, k := range keys {
				parts := strings.SplitN(strings.TrimPrefix(k, "/"), "/", 2)
				key := parts[1]
				if !strings.HasPrefix(key, prefix) {
					continue
				}
				fmt.Fprintf(&b, `<Contents><Key>%s</Key><ETag>"w2etag"</ETag></Contents>`, key)
			}
			b.WriteString(`</ListBucketResult>`)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(b.String()))
			return
		}
		if r.Method == http.MethodGet {
			body, ok := f.objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
}

func TestW2WitnessRestoreDrill(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	journalDir := filepath.Join(root, "journal-root")
	anchorPath := filepath.Join(root, "anchor.json")

	rig := w2WitnessNewRig(t, journalDir, anchorPath)
	rig.publish(t, tombstone.KindGenesisAnchor, rig.genesisPayload())
	rig.publish(t, tombstone.KindCredentialRevoked, map[string]any{"org_id": "org_w2gate_drill"})
	rig.publish(t, tombstone.KindProjectCryptoShredded, map[string]any{"project_id": "prj_w2gate_drill"})
	tip := rig.publish(t, tombstone.KindSubjectSaltErased, map[string]any{"subject": "subj_w2gate_drill"})
	if tip.Seq != 4 {
		t.Fatalf("w2witness tip seq=%d, want 4", tip.Seq)
	}
	rig.applied.Store(4)

	t.Run("anchor_persisted_at_tip", func(t *testing.T) {
		got, err := tombstone.NewFileAnchor(anchorPath).Load(ctx)
		if err != nil || got == nil {
			t.Fatalf("w2witness anchor load=%+v err=%v", got, err)
		}
		if got.MinRequiredSeq != 4 || got.HeadSHA256 != tip.EntrySHA256 {
			t.Fatalf("w2witness anchor=%+v, want seq4 tip %s", got, tip.EntrySHA256)
		}
	})

	t.Run("crash_restart_replays_unapplied_tail_only", func(t *testing.T) {
		// Crash simulation: discard the live verifier/replay recorder;
		// a new process view over the same durable files starts at
		// watermark 2 and must replay exactly [3 4].
		restarted := w2WitnessNewRig(t, journalDir, anchorPath)
		restarted.wit, restarted.quorum = rig.wit, rig.quorum
		restarted.v = w2WitnessVerifier(restarted, journalDir, anchorPath)
		restarted.applied.Store(2)
		res, err := restarted.v.VerifyAndReplay(ctx)
		if err != nil {
			t.Fatalf("w2witness restart replay: %v", err)
		}
		if len(res.ReplayedSeqs) != 2 || res.ReplayedSeqs[0] != 3 || res.ReplayedSeqs[1] != 4 {
			t.Fatalf("w2witness replayed=%v, want [3 4]", res.ReplayedSeqs)
		}
		if err := restarted.v.CheckServingReady(ctx); err != nil {
			t.Fatalf("w2witness not ready after restart replay: %v", err)
		}
	})

	t.Run("forked_tip_and_regression_rejected", func(t *testing.T) {
		anchor := tombstone.NewFileAnchor(anchorPath)
		if err := anchor.Advance(ctx, 4, strings.Repeat("ab", 32)); err == nil {
			t.Fatal("w2witness anchor accepted same-seq divergent hash (fork)")
		}
		if err := anchor.Advance(ctx, 2, tip.EntrySHA256); err == nil {
			t.Fatal("w2witness anchor accepted sequence regression (rollback)")
		}
		got, err := anchor.Load(ctx)
		if err != nil || got == nil || got.MinRequiredSeq != 4 || got.HeadSHA256 != tip.EntrySHA256 {
			t.Fatalf("w2witness anchor mutated by rejected advances: %+v err=%v", got, err)
		}
	})

	t.Run("restore_from_copy_ready_and_read_only", func(t *testing.T) {
		before := w2WitnessTreeHash(t, root)
		restoreRoot := filepath.Join(t.TempDir(), "restored")
		w2WitnessCopyTree(t, root, restoreRoot)

		restored := w2WitnessNewRig(t, filepath.Join(restoreRoot, "journal-root"), filepath.Join(restoreRoot, "anchor.json"))
		restored.wit, restored.quorum = rig.wit, rig.quorum
		restored.v = w2WitnessVerifier(restored, filepath.Join(restoreRoot, "journal-root"), filepath.Join(restoreRoot, "anchor.json"))
		restored.applied.Store(0)
		res, err := restored.v.VerifyAndReplay(ctx)
		if err != nil {
			t.Fatalf("w2witness restored replay: %v", err)
		}
		if len(res.ReplayedSeqs) != 4 {
			t.Fatalf("w2witness restored replayed=%v, want [1 2 3 4]", res.ReplayedSeqs)
		}
		if err := restored.v.CheckServingReady(ctx); err != nil {
			t.Fatalf("w2witness restored not ready: %v", err)
		}
		// Source tree untouched by restore+verify; restored copy tree
		// untouched by its own verification (no re-lock/rewrite games).
		w2WitnessEqualHashes(t, "source-after-restore", before, w2WitnessTreeHash(t, root))
		w2WitnessEqualHashes(t, "restore-copy", before, w2WitnessTreeHash(t, restoreRoot))
	})

	t.Run("truncated_below_anchor_rejected", func(t *testing.T) {
		truncRoot := filepath.Join(t.TempDir(), "truncated")
		w2WitnessCopyTree(t, root, truncRoot)
		matches, err := filepath.Glob(filepath.Join(truncRoot, "journal-root", "witness", "*0004*"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("w2witness seq4 file glob=%v err=%v", matches, err)
		}
		if err := os.Remove(matches[0]); err != nil {
			t.Fatalf("w2witness truncate: %v", err)
		}
		trunc := w2WitnessNewRig(t, filepath.Join(truncRoot, "journal-root"), filepath.Join(truncRoot, "anchor.json"))
		trunc.wit, trunc.quorum = rig.wit, rig.quorum
		trunc.v = w2WitnessVerifier(trunc, filepath.Join(truncRoot, "journal-root"), filepath.Join(truncRoot, "anchor.json"))
		trunc.applied.Store(3)
		err = trunc.v.CheckServingReady(ctx)
		if err == nil || !strings.Contains(err.Error(), "ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR") {
			t.Fatalf("w2witness truncated journal err=%v, want ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR", err)
		}
	})

	t.Run("tampered_entry_fork_rejected", func(t *testing.T) {
		forkRoot := filepath.Join(t.TempDir(), "forked")
		w2WitnessCopyTree(t, root, forkRoot)
		matches, err := filepath.Glob(filepath.Join(forkRoot, "journal-root", "witness", "*0002*"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("w2witness seq2 file glob=%v err=%v", matches, err)
		}
		raw, err := os.ReadFile(matches[0])
		if err != nil {
			t.Fatalf("w2witness read seq2: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("w2witness parse seq2: %v", err)
		}
		payload, _ := m["payload"].(map[string]any)
		if payload == nil {
			payload = map[string]any{}
		}
		payload["evil"] = "fork"
		m["payload"] = payload
		tampered, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("w2witness marshal tampered: %v", err)
		}
		if err := os.WriteFile(matches[0], tampered, 0o640); err != nil {
			t.Fatalf("w2witness write tampered: %v", err)
		}
		forked := w2WitnessNewRig(t, filepath.Join(forkRoot, "journal-root"), filepath.Join(forkRoot, "anchor.json"))
		forked.wit, forked.quorum = rig.wit, rig.quorum
		forked.v = w2WitnessVerifier(forked, filepath.Join(forkRoot, "journal-root"), filepath.Join(forkRoot, "anchor.json"))
		forked.applied.Store(4)
		err = forked.v.CheckServingReady(ctx)
		if err == nil || !strings.Contains(err.Error(), "ERR_WITNESS_FORK_DETECTED") {
			t.Fatalf("w2witness forked journal err=%v, want ERR_WITNESS_FORK_DETECTED", err)
		}
	})

	t.Run("worm_local_archive_restore_continuity", func(t *testing.T) {
		wormSrc := filepath.Join(t.TempDir(), "worm-src")
		sink, err := worm.NewLocalHashChainSink(wormSrc)
		if err != nil {
			t.Fatalf("w2witness worm sink: %v", err)
		}
		objects := make([]worm.Object, 0, len(rig.entries))
		for _, e := range rig.entries {
			manifest, merr := json.Marshal(e)
			if merr != nil {
				t.Fatalf("w2witness marshal entry %d: %v", e.Seq, merr)
			}
			sealed, merr := tombstone.SigningBytes(e)
			if merr != nil {
				t.Fatalf("w2witness signing bytes %d: %v", e.Seq, merr)
			}
			obj := worm.Object{
				OrgID: "org_w2gate_drill", MatterID: "matter_w2gate_drill", Seq: e.Seq,
				Ciphertext: sealed, ManifestJSON: manifest, CreatedAtMs: 1_700_000_200_000 + e.Seq,
			}
			objects = append(objects, obj)
			if _, perr := sink.Put(ctx, obj); perr != nil {
				t.Fatalf("w2witness worm Put seq %d: %v", e.Seq, perr)
			}
		}
		// Sequence gap rejected before restore is even attempted
		// (head is 4, so 5 would be legal; 6 skips a sequence).
		gap := objects[len(objects)-1]
		gap.Seq += 2
		if _, perr := sink.Put(ctx, gap); !errors.Is(perr, worm.ErrSequenceGap) {
			t.Fatalf("w2witness worm gap Put err=%v, want ErrSequenceGap", perr)
		}
		metas, err := sink.List(ctx, "org_w2gate_drill", "matter_w2gate_drill")
		if err != nil || len(metas) != 4 {
			t.Fatalf("w2witness worm list=%d err=%v, want 4", len(metas), err)
		}
		if err := worm.VerifyContinuity(metas); err != nil {
			t.Fatalf("w2witness worm continuity (source): %v", err)
		}
		before := w2WitnessTreeHash(t, wormSrc)
		wormRestore := filepath.Join(t.TempDir(), "worm-restored")
		w2WitnessCopyTree(t, wormSrc, wormRestore)
		restoredSink, err := worm.NewLocalHashChainSink(wormRestore)
		if err != nil {
			t.Fatalf("w2witness restored worm sink: %v", err)
		}
		rmetas, err := restoredSink.List(ctx, "org_w2gate_drill", "matter_w2gate_drill")
		if err != nil || len(rmetas) != 4 {
			t.Fatalf("w2witness restored worm list=%d err=%v, want 4", len(rmetas), err)
		}
		if err := worm.VerifyContinuity(rmetas); err != nil {
			t.Fatalf("w2witness worm continuity (restored): %v", err)
		}
		for _, want := range objects {
			got, _, gerr := restoredSink.Get(ctx, want.OrgID, want.MatterID, want.Seq)
			if gerr != nil {
				t.Fatalf("w2witness restored worm Get %d: %v", want.Seq, gerr)
			}
			if string(got.Ciphertext) != string(want.Ciphertext) || string(got.ManifestJSON) != string(want.ManifestJSON) {
				t.Fatalf("w2witness restored worm seq %d payload drift", want.Seq)
			}
		}
		w2WitnessEqualHashes(t, "worm-source-after-restore", before, w2WitnessTreeHash(t, wormSrc))
	})

	t.Run("cloud_object_lock_retention_headers", func(t *testing.T) {
		store := &w2WitnessFakeS3{objects: map[string][]byte{}}
		srv := httptest.NewServer(store.handler())
		defer srv.Close()
		sink, err := worm.NewCloudObjectLockSink(srv.URL, "w2gate-bucket", srv.Client(), "COMPLIANCE")
		if err != nil {
			t.Fatalf("w2witness cloud sink: %v", err)
		}
		for _, e := range rig.entries[:2] {
			manifest, merr := json.Marshal(e)
			if merr != nil {
				t.Fatalf("w2witness cloud marshal %d: %v", e.Seq, merr)
			}
			sealed, merr := tombstone.SigningBytes(e)
			if merr != nil {
				t.Fatalf("w2witness cloud signing bytes %d: %v", e.Seq, merr)
			}
			if _, perr := sink.Put(ctx, worm.Object{
				OrgID: "org_w2gate_drill", MatterID: "matter_w2gate_drill", Seq: e.Seq,
				Ciphertext: sealed, ManifestJSON: manifest, CreatedAtMs: 1_700_000_300_000 + e.Seq,
			}); perr != nil {
				t.Fatalf("w2witness cloud Put %d: %v", e.Seq, perr)
			}
		}
		metas, err := sink.List(ctx, "org_w2gate_drill", "matter_w2gate_drill")
		if err != nil || len(metas) != 2 {
			t.Fatalf("w2witness cloud list=%d err=%v, want 2", len(metas), err)
		}
		if err := worm.VerifyContinuity(metas); err != nil {
			t.Fatalf("w2witness cloud continuity: %v", err)
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		if len(store.puts) == 0 {
			t.Fatal("w2witness cloud sink performed no PUTs")
		}
		for _, p := range store.puts {
			if p.LockMode != "COMPLIANCE" {
				t.Fatalf("w2witness PUT %s lock-mode=%q, want COMPLIANCE on every object", p.Path, p.LockMode)
			}
			if strings.HasSuffix(p.Path, ".bin") && p.LegalHold != "ON" {
				t.Fatalf("w2witness PUT %s legal-hold=%q, want ON", p.Path, p.LegalHold)
			}
		}
	})
}
