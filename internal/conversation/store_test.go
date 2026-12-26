// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package conversation_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nguywnben/tanpopo/internal/conversation"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

type storeTestEnv struct {
	store   *conversation.Store
	vault   *vault.Store
	sqlite  *sqlite.Store
	orgID   string
	projID  string
	nowMs   int64
	cleanup func()
}

func newStoreTestEnv(t *testing.T) *storeTestEnv {
	t.Helper()
	ctx := context.Background()
	env := &storeTestEnv{nowMs: 1_700_000_000_000}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tanpopo.db")
	if tmpl, terr := conversationTemplateDB(); terr == nil {
		raw, rerr := os.ReadFile(tmpl)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if werr := os.WriteFile(dbPath, raw, 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	st, err := sqlite.Open(ctx, sqlite.Config{
		DBPath: dbPath,
		NowMs:  func() int64 { return env.nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	kek, err := vault.NewStaticKEKProvider("kek-test", raw)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := vault.NewStore(vault.Config{DB: st.RawDB(), KEK: kek, NowMs: func() int64 { return env.nowMs }, PostShredHook: st.CheckpointWAL})
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "conv-org", DisplayName: "Conv Org"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "conv-proj", DisplayName: "Conv Proj"})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := conversation.NewStore(conversation.Config{
		DB: st.RawDB(), Dialect: port.DialectSQLite, Sealer: vs,
		NowMs: func() int64 { return env.nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}
	env.store, env.vault, env.sqlite = cs, vs, st
	env.orgID, env.projID = org.ID, proj.ID
	env.cleanup = func() { vs.Close(); kek.Close(); _ = st.Close() }
	t.Cleanup(env.cleanup)
	return env
}

func (e *storeTestEnv) setOptIn(t *testing.T) {
	t.Helper()
	if _, err := e.sqlite.RawDB().ExecContext(context.Background(),
		`UPDATE projects SET allow_stateful_threads = 1 WHERE org_id = ? AND id = ?`, e.orgID, e.projID); err != nil {
		t.Fatal(err)
	}
}

func TestPostureDefaultStatelessAndOptIn(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	posture, ttl, err := env.store.ProjectPosture(ctx, env.orgID, env.projID)
	if err != nil {
		t.Fatal(err)
	}
	if posture != conversation.PostureStatelessDefault {
		t.Fatalf("expected STATELESS_DEFAULT, got %s", posture)
	}
	if ttl != conversation.DefaultThreadTTLMs {
		t.Fatalf("expected default TTL %d, got %d", conversation.DefaultThreadTTLMs, ttl)
	}
	env.setOptIn(t)
	posture, _, err = env.store.ProjectPosture(ctx, env.orgID, env.projID)
	if err != nil {
		t.Fatal(err)
	}
	if posture != conversation.PostureGatewayEncryptedThreads {
		t.Fatalf("expected GATEWAY_ENCRYPTED_THREADS, got %s", posture)
	}
	if _, _, err := env.store.ProjectPosture(ctx, env.orgID, "prj_missing"); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("missing project: expected ErrNotFound, got %v", err)
	}
}

func TestCreateAppendHydrateZeroPlaintextInSQL(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	th, err := env.store.CreateThread(ctx, env.orgID, env.projID, "vky_owner", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(th.ID, "cnv_") || len(th.ID) != 30 {
		t.Fatalf("unexpected thread id %q", th.ID)
	}
	secret := "TOP-SECRET-PROMPT-BYTES-0067"
	payload := []byte(`{"input_items":[{"role":"user","content":"` + secret + `"}],"output_items":[{"type":"message","content":[{"type":"output_text","text":"answer"}]}]}`)
	seq, respID, err := env.store.AppendItem(ctx, env.orgID, env.projID, th.ID, "vky_owner", payload, "", "NONE", 42)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1 || !strings.HasPrefix(respID, "tpr_") {
		t.Fatalf("unexpected seq/respID: %d %q", seq, respID)
	}
	var ct []byte
	if err := env.sqlite.RawDB().QueryRowContext(ctx,
		`SELECT aead_ciphertext FROM conversation_items WHERE org_id = ? AND thread_id = ?`, env.orgID, th.ID,
	).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte(secret)) || bytes.Contains(ct, []byte("answer")) {
		t.Fatal("SQL ciphertext must contain 0 plaintext prompt bytes")
	}
	items, err := env.store.HydrateItems(ctx, env.orgID, env.projID, th.ID, "vky_owner")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, it := range items {
			clear(it.Payload)
		}
	}()
	if len(items) != 1 || !bytes.Equal(items[0].Payload, payload) {
		t.Fatalf("hydrate round-trip mismatch: %+v", items)
	}
	byResp, err := env.store.GetThreadByResponseID(ctx, env.orgID, env.projID, respID, "vky_owner")
	if err != nil {
		t.Fatal(err)
	}
	if byResp.ID != th.ID || byResp.HeadTurnSeq != 1 || byResp.TotalTokens != 42 {
		t.Fatalf("unexpected resolved thread: %+v", byResp)
	}
}

func TestCrossOwnerProbeIsNotFound(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	th, err := env.store.CreateThread(ctx, env.orgID, env.projID, "vky_alice", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"input_items":[],"output_items":[]}`)
	_, respID, err := env.store.AppendItem(ctx, env.orgID, env.projID, th.ID, "vky_alice", payload, "", "NONE", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(payload)
	if _, err := env.store.GetThread(ctx, env.orgID, env.projID, th.ID, "vky_bob"); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("cross-owner GetThread: expected ErrNotFound, got %v", err)
	}
	if _, err := env.store.GetThreadByResponseID(ctx, env.orgID, env.projID, respID, "vky_bob"); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("cross-owner probe: expected ErrNotFound, got %v", err)
	}
	if _, err := env.store.HydrateItems(ctx, env.orgID, env.projID, th.ID, "vky_bob"); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("cross-owner hydrate: expected ErrNotFound, got %v", err)
	}
	if _, _, err := env.store.AppendItem(ctx, env.orgID, env.projID, th.ID, "vky_bob", []byte(`{}`), "", "NONE", 0); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("cross-owner append: expected ErrNotFound, got %v", err)
	}
}

func TestDeleteThreadShredsRows(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	th, err := env.store.CreateThread(ctx, env.orgID, env.projID, "vky_owner", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.store.AppendItem(ctx, env.orgID, env.projID, th.ID, "vky_owner", []byte(`{"input_items":[]}`), "", "NONE", 1); err != nil {
		t.Fatal(err)
	}
	if err := env.store.DeleteThread(ctx, env.orgID, env.projID, th.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.GetThreadByIDAdmin(ctx, env.orgID, th.ID); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("deleted thread: expected ErrNotFound, got %v", err)
	}
	var n int
	if err := env.sqlite.RawDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM conversation_items WHERE thread_id = ?`, th.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("expected 0 item rows after shred, got %d", n)
	}
}

func TestExpiredThreadIsNotFound(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	th, err := env.store.CreateThread(ctx, env.orgID, env.projID, "vky_owner", nil, 60_000)
	if err != nil {
		t.Fatal(err)
	}
	env.nowMs += 61_000
	if _, err := env.store.GetThread(ctx, env.orgID, env.projID, th.ID, "vky_owner"); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("expired thread: expected ErrNotFound, got %v", err)
	}
}

func TestProjectDEKShredRendersItemsUnrecoverable(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	th, err := env.store.CreateThread(ctx, env.orgID, env.projID, "vky_owner", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"input_items":[{"role":"user","content":"shred-me"}]}`)
	if _, _, err := env.store.AppendItem(ctx, env.orgID, env.projID, th.ID, "vky_owner", payload, "", "NONE", 1); err != nil {
		t.Fatal(err)
	}
	clear(payload)
	meta, err := env.vault.GetProjectKeyMetadata(ctx, env.orgID, env.projID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.vault.ShredProjectDEK(ctx, env.orgID, env.projID, vault.ShredRequest{RequestID: "test-shred-0067", ExpectedGeneration: meta.KeyGeneration}); err != nil {
		t.Fatal(err)
	}
	// FK cascade removes thread rows with the project key row; any
	// surviving ciphertext copy must also fail to unseal. Hydration
	// must never return plaintext.
	if items, err := env.store.HydrateItems(ctx, env.orgID, env.projID, th.ID, "vky_owner"); err == nil {
		for _, it := range items {
			clear(it.Payload)
		}
		t.Fatal("hydration after DEK shred must fail, got items")
	}
}

var (
	conversationTemplateOnce sync.Once
	conversationTemplatePath string
	conversationTemplateErr  error
)

// conversationTemplateDB builds a fully migrated SQLite template once
// per test process (mirrors the ingress harness pattern).
func conversationTemplateDB() (string, error) {
	conversationTemplateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tanpopo-conversation-template-")
		if err != nil {
			conversationTemplateErr = err
			return
		}
		path := filepath.Join(dir, "tanpopo.db")
		st, err := sqlite.Open(context.Background(), sqlite.Config{DBPath: path})
		if err != nil {
			conversationTemplateErr = err
			return
		}
		if _, cpErr := st.RawDB().ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)"); cpErr != nil {
			conversationTemplateErr = cpErr
			_ = st.Close()
			return
		}
		if closeErr := st.Close(); closeErr != nil {
			conversationTemplateErr = closeErr
			return
		}
		conversationTemplatePath = path
	})
	return conversationTemplatePath, conversationTemplateErr
}

// DEV-B pins: canonical ProjectRecordAAD with conv_item recordID
// "<thread_id>:<turn_seq>"; malformed shapes and cross-project
// unseal must fail.
func TestConvItemAADShapeAndCrossProjectUnsealFails(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	nonce, ct, err := env.vault.SealProjectBlob(ctx, env.orgID, env.projID, vault.RecordKindConvItem, "cnv_threadx:1", []byte("payload-0067"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := env.vault.UnsealProjectBlob(ctx, env.orgID, env.projID, vault.RecordKindConvItem, "cnv_threadx:1", nonce, ct)
	if err != nil || string(pt) != "payload-0067" {
		t.Fatalf("round-trip failed: pt=%q err=%v", pt, err)
	}
	clear(pt)
	for _, bad := range []string{"cnv_threadx", "cnv_threadx:1:2", "cnv_threadx:ab", ":1", "cnv_threadx:"} {
		if _, _, err := env.vault.SealProjectBlob(ctx, env.orgID, env.projID, vault.RecordKindConvItem, bad, []byte("x")); err == nil {
			t.Fatalf("recordID %q must be rejected", bad)
		}
	}
	// Other kinds keep the colon-free rule.
	if _, _, err := env.vault.SealProjectBlob(ctx, env.orgID, env.projID, vault.RecordKindCacheEntry, "cnv_threadx:1", []byte("x")); err == nil {
		t.Fatal("cache_entry recordID with colon must still be rejected")
	}
	// Cross-project unseal fails (AAD binds org+project).
	projB, err := env.sqlite.Tenancy().CreateProject(ctx, env.orgID, port.CreateProjectParams{Slug: "conv-proj-b", DisplayName: "Conv Proj B"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.vault.EnsureProjectDEK(ctx, env.orgID, projB.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.vault.UnsealProjectBlob(ctx, env.orgID, projB.ID, vault.RecordKindConvItem, "cnv_threadx:1", nonce, ct); err == nil {
		t.Fatal("cross-project unseal must fail")
	}
}

// O6: owner-scoped delete refuses cross-owner shred.
func TestDeleteThreadForOwnerCrossOwnerFails(t *testing.T) {
	env := newStoreTestEnv(t)
	ctx := context.Background()
	th, err := env.store.CreateThread(ctx, env.orgID, env.projID, "vky_alice", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.DeleteThreadForOwner(ctx, env.orgID, env.projID, th.ID, "vky_bob"); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("cross-owner delete: expected ErrNotFound, got %v", err)
	}
	if _, err := env.store.GetThread(ctx, env.orgID, env.projID, th.ID, "vky_alice"); err != nil {
		t.Fatalf("thread must survive cross-owner delete attempt: %v", err)
	}
	if err := env.store.DeleteThreadForOwner(ctx, env.orgID, env.projID, th.ID, "vky_alice"); err != nil {
		t.Fatal(err)
	}
}
