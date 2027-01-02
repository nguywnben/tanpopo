// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package idempotency_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
	"github.com/nguywnben/tanpopo/internal/testkit/clock"
)

// FEAT-006 §2.3: payload_sha256 = SHA256(method || \x00 || canonical_path ||
// \x00 || canonical_query || \x00 || JCS(body)). Key order and whitespace in
// the JSON body must not change the fingerprint; endpoint and query must.
func TestTPIMP0065DigestCanonicalFingerprint(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	a := idempotency.ComputePayloadSHA256WithQuery("POST", "/v1/chat/completions", "",
		[]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":false}`))
	b := idempotency.ComputePayloadSHA256WithQuery("POST", "/v1/chat/completions", "",
		[]byte("{\n  \"stream\" : false,\n  \"messages\" : [ { \"content\" : \"hi\", \"role\" : \"user\" } ],\n  \"model\" : \"m\"\n}"))
	if a != b {
		t.Fatalf("JCS-canonical digests must match across key order/whitespace: %s vs %s", a, b)
	}
	if got := idempotency.ComputePayloadSHA256("POST", "/v1/chat/completions",
		[]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":false}`)); got != a {
		t.Fatalf("ComputePayloadSHA256 must equal WithQuery with empty query: %s vs %s", got, a)
	}
	otherPath := idempotency.ComputePayloadSHA256WithQuery("POST", "/v1/responses", "",
		[]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":false}`))
	if otherPath == a {
		t.Fatal("digest must be endpoint-scoped (path binding)")
	}
	otherQuery := idempotency.ComputePayloadSHA256WithQuery("POST", "/v1/chat/completions", "api-version=2025-04-01",
		[]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":false}`))
	if otherQuery == a {
		t.Fatal("digest must bind the canonical query")
	}
	otherBody := idempotency.ComputePayloadSHA256WithQuery("POST", "/v1/chat/completions", "",
		[]byte(`{"model":"m","messages":[{"role":"user","content":"bye"}],"stream":false}`))
	if otherBody == a {
		t.Fatal("digest must change when the payload changes")
	}
}

// FEAT-006 / AC-006-03: a dispatched claim that ends without a deterministic
// outcome is retained as INDETERMINATE_CONFLICT (retries 409), while a
// pre-dispatch claim is released (RELEASED_ABORTED semantics, key reusable).
func TestTPIMP0065IndeterminateLifecycleMemory(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	ctx := context.Background()
	guard := idempotency.NewGuard(idempotency.Config{})
	scope := idempotency.ScopeKey{OrgID: "org1", ProjectID: "proj1", VirtualKeyID: "vk1", IdempotencyKey: "k-indet"}
	digest := idempotency.ComputePayloadSHA256("POST", "/v1/chat/completions", []byte(`{"model":"m"}`))
	otherDigest := idempotency.ComputePayloadSHA256("POST", "/v1/chat/completions", []byte(`{"model":"other"}`))

	res, err := guard.Begin(ctx, scope, digest)
	if err != nil || res.Outcome != idempotency.OutcomeAcquired {
		t.Fatalf("begin k-indet: outcome=%v err=%v", res.Outcome, err)
	}
	res.Claim.MarkDispatched()
	res.Claim.AbortOrMarkIndeterminate(ctx)

	retry, err := guard.Begin(ctx, scope, digest)
	if err != nil || retry.Outcome != idempotency.OutcomeIndeterminate {
		t.Fatalf("retry after indeterminate must be OutcomeIndeterminate, got %v err=%v", retry.Outcome, err)
	}
	mismatch, err := guard.Begin(ctx, scope, otherDigest)
	if err != nil || mismatch.Outcome != idempotency.OutcomeMismatch {
		t.Fatalf("different payload on retained key must be OutcomeMismatch, got %v err=%v", mismatch.Outcome, err)
	}

	// Pre-dispatch release: key becomes acquirable again.
	scope2 := idempotency.ScopeKey{OrgID: "org1", ProjectID: "proj1", VirtualKeyID: "vk1", IdempotencyKey: "k-pre"}
	res2, err := guard.Begin(ctx, scope2, digest)
	if err != nil || res2.Outcome != idempotency.OutcomeAcquired {
		t.Fatalf("begin k-pre: outcome=%v err=%v", res2.Outcome, err)
	}
	res2.Claim.AbortOrMarkIndeterminate(ctx)
	again, err := guard.Begin(ctx, scope2, digest)
	if err != nil || again.Outcome != idempotency.OutcomeAcquired {
		t.Fatalf("pre-dispatch released key must be re-acquirable, got %v err=%v", again.Outcome, err)
	}
}

// Same lifecycle persisted through SQLite idempotency_records so the retained
// INDETERMINATE_CONFLICT state survives a guard restart.
func TestTPIMP0065IndeterminateLifecycleSQLiteSurvivesRestart(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	ctx := context.Background()
	clk := clock.NewFakeClock(time.UnixMilli(1760001000000))
	nowFn := func() int64 { return clk.Now().UnixMilli() }
	tmp := t.TempDir()
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(tmp, "idem.db"), NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	org, err := st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "org-a", DisplayName: "Org A"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.Tenancy().CreateProject(ctx, org.ID, port.CreateProjectParams{Slug: "proj-a", DisplayName: "Proj A"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.Tenancy().CreateEnvironment(ctx, org.ID, proj.ID, port.CreateEnvironmentParams{Slug: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RawDB().ExecContext(ctx, `
		INSERT INTO virtual_keys (id, org_id, project_id, env_id, name, key_prefix, last_four, active_key_hash, state, version, created_at_ms, updated_at_ms)
		VALUES ('vk_a1', ?, ?, ?, 'k', 'vk_tp_test', '1234', ?, 'CREATED_ACTIVE', 1, ?, ?)
	`, org.ID, proj.ID, env.ID, []byte("0123456789abcdef0123456789abcdef"), nowFn(), nowFn()); err != nil {
		t.Fatal(err)
	}

	scope := idempotency.ScopeKey{OrgID: org.ID, ProjectID: proj.ID, VirtualKeyID: "vk_a1", IdempotencyKey: "k-sql-indet"}
	digest := idempotency.ComputePayloadSHA256("POST", "/v1/chat/completions", []byte(`{"model":"m"}`))

	guard := idempotency.NewGuard(idempotency.Config{DB: st.RawDB(), TTL: 24 * time.Hour, NowMs: nowFn})
	res, err := guard.Begin(ctx, scope, digest)
	if err != nil || res.Outcome != idempotency.OutcomeAcquired {
		t.Fatalf("sql begin: outcome=%v err=%v", res.Outcome, err)
	}
	res.Claim.MarkDispatched()
	res.Claim.AbortOrMarkIndeterminate(ctx)

	restarted := idempotency.NewGuard(idempotency.Config{DB: st.RawDB(), TTL: 24 * time.Hour, NowMs: nowFn})
	retry, err := restarted.Begin(ctx, scope, digest)
	if err != nil || retry.Outcome != idempotency.OutcomeIndeterminate {
		t.Fatalf("restarted guard must surface OutcomeIndeterminate, got %v err=%v", retry.Outcome, err)
	}
}

// CR Required: a cleanly settled stream retains a COMPLETED tombstone; a
// retry fails closed as indeterminate instead of re-dispatching.
func TestTPIMP0065StreamTombstoneLifecycle(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	ctx := context.Background()
	guard := idempotency.NewGuard(idempotency.Config{})
	scope := idempotency.ScopeKey{OrgID: "org1", ProjectID: "proj1", VirtualKeyID: "vk1", IdempotencyKey: "k-stream"}
	digest := idempotency.ComputePayloadSHA256("POST", "/v1/chat/completions", []byte(`{"model":"m","stream":true}`))

	res, err := guard.Begin(ctx, scope, digest)
	if err != nil || res.Outcome != idempotency.OutcomeAcquired {
		t.Fatalf("begin: outcome=%v err=%v", res.Outcome, err)
	}
	res.Claim.MarkDispatched()
	res.Claim.CompleteStream(ctx)

	retry, err := guard.Begin(ctx, scope, digest)
	if err != nil || retry.Outcome != idempotency.OutcomeIndeterminate {
		t.Fatalf("settled-stream retry must be OutcomeIndeterminate, got %v err=%v", retry.Outcome, err)
	}
}
