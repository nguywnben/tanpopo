// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/storage/staging"
)

func mustCreateVideo(t *testing.T, env *mediaEnv, scope media.Scope, durationMs int64) *media.JobRecord {
	t.Helper()
	job, err := env.svc.CreateVideoJob(context.Background(), scope, media.CreateVideoRequest{
		Model: "vid-model", Prompt: "waves crashing", DurationMs: durationMs, ResolutionTier: "1080p",
	})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestVideoLifecycleCompletesAndServesAsset(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000)
	if job.State != media.StateConnectTokenIssued {
		t.Fatalf("state = %s, want CONNECT_TOKEN_ISSUED (LC-08)", job.State)
	}
	if len(env.upstream.submitted) != 1 {
		t.Fatalf("submitted = %d, want create-time submit recorded", len(env.upstream.submitted))
	}
	// 8s hold at 100 picos/ms.
	if job.EscrowedPicos.String() != "800000" {
		t.Fatalf("escrowed = %s, want 800000", job.EscrowedPicos)
	}
	if _, err := env.svc.BeginVideoRender(context.Background(), scope, job.ID); err != nil {
		t.Fatal(err)
	}
	out := stageReady(t, env, scope, staging.PurposeVision, "render.mp4", "video/mp4", []byte("fake-mp4-bytes"))
	done, err := env.svc.FinalizeVideoJob(context.Background(), scope, job.ID, media.FinalizeVideoRequest{
		Model: "vid-model", Outcome: media.StateCompleted,
		RenderedDurationMs: 8000, UsageKnown: true, StagedOutputFileID: out.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.State != media.StateCompleted {
		t.Fatalf("state = %s, want COMPLETED", done.State)
	}
	if done.SettlementState != ledger.EscrowStateSettledActual {
		t.Fatalf("settlement = %s, want SETTLED_ACTUAL", done.SettlementState)
	}
	if done.SettledPicos.String() != "800000" {
		t.Fatalf("settled = %s, want 800000 (8000ms * 100)", done.SettledPicos)
	}
	rc, _, err := env.svc.OpenVideoContent(context.Background(), scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	body, _ := io.ReadAll(rc)
	if string(body) != "fake-mp4-bytes" {
		t.Fatalf("content = %q", body)
	}
}

func TestVideoCancelDuringRenderingSettlesIncurred(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000)
	if _, err := env.svc.BeginVideoRender(context.Background(), scope, job.ID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := env.svc.CancelVideoJob(context.Background(), scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != media.StateClosingSettling {
		t.Fatalf("state = %s, want CLOSING_SETTLING", cancelled.State)
	}
	esc := env.getEscrow(t, job.EscrowID)
	if esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow = %s, want still ACTIVE while closing (never released as zero)", esc.State)
	}
	done, err := env.svc.FinalizeVideoJob(context.Background(), scope, job.ID, media.FinalizeVideoRequest{
		Model: "vid-model", Outcome: media.StateFailed,
		RenderedDurationMs: 3000, UsageKnown: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.SettledPicos.String() != "300000" {
		t.Fatalf("settled = %s, want 300000 incurred (3000ms)", done.SettledPicos)
	}
	if done.SettlementState != ledger.EscrowStateSettledActual {
		t.Fatalf("settlement = %s, want SETTLED_ACTUAL", done.SettlementState)
	}
}

func TestVideoCancelUnknownUsageSettlesFullHoldUnreconciled(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000)
	if _, err := env.svc.BeginVideoRender(context.Background(), scope, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CancelVideoJob(context.Background(), scope, job.ID); err != nil {
		t.Fatal(err)
	}
	// Finalizer omits usage entirely (AC-128-06): full hold, never zero.
	done, err := env.svc.FinalizeVideoJob(context.Background(), scope, job.ID, media.FinalizeVideoRequest{
		Model: "vid-model", Outcome: media.StateFailed, UsageKnown: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.SettledPicos.String() != done.EscrowedPicos.String() || done.SettledPicos.String() == "0" {
		t.Fatalf("settled = %s escrowed = %s, want full-hold non-zero", done.SettledPicos, done.EscrowedPicos)
	}
	if done.SettlementState != ledger.EscrowStateSettledUnreconciled {
		t.Fatalf("settlement = %s, want SETTLED_UNRECONCILED", done.SettlementState)
	}
}

func TestVideoPreRenderCancelReleasesEscrow(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000)
	cancelled, err := env.svc.CancelVideoJob(context.Background(), scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != media.StateTerminatedPolicy {
		t.Fatalf("state = %s, want TERMINATED_POLICY", cancelled.State)
	}
	if cancelled.SettlementState != ledger.EscrowStateReleasedAborted {
		t.Fatalf("settlement = %s, want RELEASED_ABORTED (verified zero-render)", cancelled.SettlementState)
	}
	if cancelled.SettledPicos.String() != "0" {
		t.Fatalf("settled = %s, want 0", cancelled.SettledPicos)
	}
}

func TestVideoAssetExpiryPurgesStagedOutput(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000)
	if _, err := env.svc.BeginVideoRender(context.Background(), scope, job.ID); err != nil {
		t.Fatal(err)
	}
	out := stageReady(t, env, scope, staging.PurposeVision, "render.mp4", "video/mp4", []byte("fake-mp4-bytes"))
	if _, err := env.svc.FinalizeVideoJob(context.Background(), scope, job.ID, media.FinalizeVideoRequest{
		Model: "vid-model", Outcome: media.StateCompleted,
		RenderedDurationMs: 8000, UsageKnown: true, StagedOutputFileID: out.ID,
	}); err != nil {
		t.Fatal(err)
	}
	// Advance past the 7-day asset TTL and poll: purge (AC-128-02).
	env.nowMs = job.AssetExpiresAtMs + 1
	got, err := env.svc.GetVideoJob(context.Background(), scope, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != media.StateAssetTTLExpired {
		t.Fatalf("state = %s, want ASSET_TTL_EXPIRED", got.State)
	}
	shredded, serr := env.store.Get(context.Background(), staging.Scope{OrgID: scope.OrgID, ProjectID: scope.ProjectID}, out.ID)
	if serr != nil || shredded.State != staging.StateShreddedDeleted {
		t.Fatalf("expired asset output state = %v/%v, want SHREDDED_DELETED", shredded, serr)
	}
	if _, _, err := env.svc.OpenVideoContent(context.Background(), scope, job.ID); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("content after expiry err = %v, want ErrNotFound", err)
	}
}

func TestVideoForbiddenGrantAndCrossTenantIsolation(t *testing.T) {
	env := newMediaEnv(t)
	other := fullScope()
	other.OrgID = "org_other_01"
	other.ProjectID = "prj_other_01"
	job := mustCreateVideo(t, env, fullScope(), 8000)
	if _, err := env.svc.GetVideoJob(context.Background(), other, job.ID); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("cross-org get err = %v, want ErrNotFound", err)
	}
	noGrant := scopeWithGrants(media.GrantImageGeneration)
	if _, err := env.svc.CreateVideoJob(context.Background(), noGrant, media.CreateVideoRequest{
		Model: "vid-model", Prompt: "waves", DurationMs: 1000,
	}); !errors.Is(err, media.ErrModalityForbidden) {
		t.Fatalf("err = %v, want ErrModalityForbidden", err)
	}
	if !strings.HasPrefix(job.ID, "tpv_") {
		t.Fatalf("job id = %q, want tpv_ handle", job.ID)
	}
}

// DEV-0083-C repricing cap proof (Tech Lead item-6 ruling condition):
// settlement reprices rendered millis at the effective version, but
// the incurred amount is capped at the escrowed hold through
// SettleMediaEscrow, so an over-rendered continuation settles the
// full hold — never above it, never zero (AC-128-06).
func TestVideoOverRenderSettlesCappedAtEscrowed(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000) // hold = 800_000 picos at fake 100/ms
	if _, err := env.svc.BeginVideoRender(context.Background(), scope, job.ID); err != nil {
		t.Fatal(err)
	}
	out := stageReady(t, env, scope, staging.PurposeVision, "render.mp4", "video/mp4", []byte("fake-mp4-bytes"))
	done, err := env.svc.FinalizeVideoJob(context.Background(), scope, job.ID, media.FinalizeVideoRequest{
		Model: "vid-model", Outcome: media.StateCompleted,
		RenderedDurationMs: 20000, UsageKnown: true, StagedOutputFileID: out.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.SettledPicos.String() != "800000" {
		t.Fatalf("settled = %s, want capped-at-escrowed 800000 (repriced 2000000 capped)", done.SettledPicos)
	}
	if done.SettledPicos.String() == "0" {
		t.Fatal("post-dispatch work must never settle zero (AC-128-06)")
	}
	esc := env.getEscrow(t, job.EscrowID)
	if esc.SettledPicos.String() != "800000" || esc.ReleasedPicos.String() != "0" {
		t.Fatalf("escrow settled/released = %s/%s, want 800000/0 (conservation)", esc.SettledPicos, esc.ReleasedPicos)
	}
}

func TestVideoCrossProjectIsolation(t *testing.T) {
	env := newMediaEnv(t)
	scope := fullScope()
	job := mustCreateVideo(t, env, scope, 8000)
	otherProject := fullScope()
	otherProject.ProjectID = "prj_other_01"
	if _, err := env.svc.GetVideoJob(context.Background(), otherProject, job.ID); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("cross-project get err = %v, want ErrNotFound", err)
	}
	if _, err := env.svc.CancelVideoJob(context.Background(), otherProject, job.ID); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("cross-project cancel err = %v, want ErrNotFound", err)
	}
	if _, _, err := env.svc.OpenVideoContent(context.Background(), otherProject, job.ID); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("cross-project content err = %v, want ErrNotFound", err)
	}
	esc := env.getEscrow(t, job.EscrowID)
	if esc.State != ledger.EscrowStateActive {
		t.Fatalf("escrow = %s, want untouched ACTIVE after cross-project attempts", esc.State)
	}
	// Owner project still sees its job.
	got, err := env.svc.GetVideoJob(context.Background(), scope, job.ID)
	if err != nil || got.ID != job.ID {
		t.Fatalf("owner get = %v %v", got, err)
	}
	// Missing video grant denies lifecycle reads even in-project.
	noGrant := scopeWithGrants(media.GrantImageGeneration)
	if _, err := env.svc.GetVideoJob(context.Background(), noGrant, job.ID); !errors.Is(err, media.ErrModalityForbidden) {
		t.Fatalf("grantless get err = %v, want ErrModalityForbidden", err)
	}
}
