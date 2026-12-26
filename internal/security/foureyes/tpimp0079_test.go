// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package foureyes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TP-IMP-0079 (FEAT-068 / LC-11): base_etag binding (BR-068-02) and
// drift expiry (AC-068-03), plus the JCS diff preview primitive
// (BR-068-01).

func strPtr(v string) *string { return &v }

func TestFourEyesBaseETagBindingAndDriftAC06803(t *testing.T) {
	ctx := context.Background()
	_, svc, orgID, admin1, admin2, _ := setupFourEyesTest(t)

	req, err := svc.Initiate(ctx, InitiateParams{
		OrgID:                &orgID,
		ActionType:           ActionKillSwitchClear,
		TargetType:           "kill_switch",
		TargetID:             "ksw_etag",
		PayloadJSON:          json.RawMessage(`{"clear_reason":"resolved"}`),
		InitiatorPrincipalID: admin1,
		BaseETag:             strPtr(`"v3"`),
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	if req.BaseETag == nil || *req.BaseETag != `"v3"` {
		t.Fatalf("expected bound base_etag \"v3\", got %+v", req.BaseETag)
	}

	loaded, err := svc.Get(ctx, &orgID, req.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if loaded.BaseETag == nil || *loaded.BaseETag != `"v3"` {
		t.Fatalf("expected persisted base_etag, got %+v", loaded.BaseETag)
	}

	// Drifted current etag ("v3" -> "v4") must expire the request as
	// EXPIRED_STALE_DIFF without invoking applyFn (AC-068-03).
	applied := false
	if _, err := svc.Decide(ctx, DecideParams{
		OrgID:               &orgID,
		RequestID:           req.ID,
		ApproverPrincipalID: admin2,
		Decision:            DecisionApprove,
		ExpectedVersion:     req.Version,
		CurrentBaseETag:     strPtr(`"v4"`),
	}, func(context.Context, *ChangeRequest) error {
		applied = true
		return nil
	}); !errors.Is(err, ErrTargetETagConflict) {
		t.Fatalf("expected ErrTargetETagConflict on drift, got %v", err)
	}
	if applied {
		t.Fatalf("applyFn must not run on stale diff")
	}
	after, err := svc.Get(ctx, &orgID, req.ID)
	if err != nil {
		t.Fatalf("Get after drift: %v", err)
	}
	if after.State != StateExpiredStaleDiff {
		t.Fatalf("expected %s after drift, got %s", StateExpiredStaleDiff, after.State)
	}
}

func TestFourEyesBaseETagMatchApproves(t *testing.T) {
	ctx := context.Background()
	_, svc, orgID, admin1, admin2, _ := setupFourEyesTest(t)

	req, err := svc.Initiate(ctx, InitiateParams{
		OrgID:                &orgID,
		ActionType:           ActionKillSwitchClear,
		TargetType:           "kill_switch",
		TargetID:             "ksw_etag_ok",
		PayloadJSON:          json.RawMessage(`{"clear_reason":"resolved"}`),
		InitiatorPrincipalID: admin1,
		BaseETag:             strPtr(`"v3"`),
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	approved, err := svc.Decide(ctx, DecideParams{
		OrgID:               &orgID,
		RequestID:           req.ID,
		ApproverPrincipalID: admin2,
		Decision:            DecisionApprove,
		ExpectedVersion:     req.Version,
		CurrentBaseETag:     strPtr(`"v3"`),
	}, func(context.Context, *ChangeRequest) error { return nil })
	if err != nil {
		t.Fatalf("Decide with matching etag: %v", err)
	}
	if approved.State != StateApprovedApplied {
		t.Fatalf("expected %s, got %s", StateApprovedApplied, approved.State)
	}
}

func TestFourEyesBoundRequestFailsClosedWithoutCurrentETag(t *testing.T) {
	ctx := context.Background()
	_, svc, orgID, admin1, admin2, _ := setupFourEyesTest(t)

	req, err := svc.Initiate(ctx, InitiateParams{
		OrgID:                &orgID,
		ActionType:           ActionKillSwitchClear,
		TargetType:           "kill_switch",
		TargetID:             "ksw_etag_missing",
		PayloadJSON:          json.RawMessage(`{"clear_reason":"resolved"}`),
		InitiatorPrincipalID: admin1,
		BaseETag:             strPtr(`"v3"`),
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	if _, err := svc.Decide(ctx, DecideParams{
		OrgID:               &orgID,
		RequestID:           req.ID,
		ApproverPrincipalID: admin2,
		Decision:            DecisionApprove,
		ExpectedVersion:     req.Version,
	}, nil); !errors.Is(err, ErrTargetETagConflict) {
		t.Fatalf("expected ErrTargetETagConflict when current etag omitted on bound request, got %v", err)
	}
}

func TestFourEyesOverlongBaseETagRejected(t *testing.T) {
	ctx := context.Background()
	_, svc, orgID, admin1, _, _ := setupFourEyesTest(t)

	long := `"` + strings.Repeat("x", 200) + `"`
	if _, err := svc.Initiate(ctx, InitiateParams{
		OrgID:                &orgID,
		ActionType:           ActionKillSwitchClear,
		TargetType:           "kill_switch",
		TargetID:             "ksw_etag_long",
		PayloadJSON:          json.RawMessage(`{}`),
		InitiatorPrincipalID: admin1,
		BaseETag:             strPtr(long),
	}); err == nil {
		t.Fatalf("expected overlong base_etag to be rejected")
	}
}

func TestDiffPayloadRows(t *testing.T) {
	rows, err := DiffPayload(
		[]byte(`{"limits":{"rpm":100,"tpm":1000},"region":"US","legacy":true}`),
		[]byte(`{"limits":{"rpm":250,"tpm":1000},"region":"EU","extra":"new"}`),
	)
	if err != nil {
		t.Fatalf("DiffPayload: %v", err)
	}
	byPath := map[string]DiffRow{}
	for _, r := range rows {
		byPath[r.Path] = r
	}
	if got := byPath["limits.rpm"]; got.Kind != DiffKindChanged || got.Before != "100" || got.After != "250" {
		t.Fatalf("limits.rpm row = %+v", got)
	}
	if got := byPath["region"]; got.Kind != DiffKindChanged || got.Before != `"US"` || got.After != `"EU"` {
		t.Fatalf("region row = %+v", got)
	}
	if got := byPath["legacy"]; got.Kind != DiffKindRemoved || got.After != "" {
		t.Fatalf("legacy row = %+v", got)
	}
	if got := byPath["extra"]; got.Kind != DiffKindAdded || got.Before != "" {
		t.Fatalf("extra row = %+v", got)
	}
	if _, ok := byPath["limits.tpm"]; ok {
		t.Fatalf("unchanged limits.tpm must not produce a row: %+v", rows)
	}
	if len(rows) != 4 {
		t.Fatalf("expected exactly 4 diff rows, got %d: %+v", len(rows), rows)
	}
}

func TestDiffPayloadIdenticalAndInvalid(t *testing.T) {
	rows, err := DiffPayload([]byte(`{"a":1}`), []byte(`{"a":1}`))
	if err != nil || len(rows) != 0 {
		t.Fatalf("identical payloads: rows=%+v err=%v", rows, err)
	}
	if _, err := DiffPayload([]byte(`{`), []byte(`{}`)); err == nil {
		t.Fatalf("expected invalid current JSON to error")
	}
	if _, err := DiffPayload([]byte(`{}`), []byte(`[`)); err == nil {
		t.Fatalf("expected invalid proposed JSON to error")
	}
}

func TestDiffPayloadRejectsTrailingGarbageAndExcessiveDepth(t *testing.T) {
	if _, err := DiffPayload([]byte(`{"a":1} {"b":2}`), []byte(`{}`)); err == nil {
		t.Fatalf("expected trailing-data error")
	}
	deep := strings.Repeat(`{"a":`, 80) + `1` + strings.Repeat(`}`, 80)
	if _, err := DiffPayload([]byte(deep), []byte(`{}`)); err == nil {
		t.Fatalf("expected excessive-depth error")
	}
}

func TestFourEyesCancelServiceLevelActorGate(t *testing.T) {
	ctx := context.Background()
	_, svc, orgID, admin1, admin2, _ := setupFourEyesTest(t)

	req, err := svc.Initiate(ctx, InitiateParams{
		OrgID:                &orgID,
		ActionType:           ActionKillSwitchClear,
		TargetType:           "kill_switch",
		TargetID:             "ksw_cancel_gate",
		PayloadJSON:          json.RawMessage(`{"clear_reason":"x"}`),
		InitiatorPrincipalID: admin1,
	})
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	// Non-initiator without ActorMayCancel must be refused by the service.
	if _, err := svc.Cancel(ctx, CancelParams{
		OrgID:            &orgID,
		RequestID:        req.ID,
		ActorPrincipalID: admin2,
		ExpectedVersion:  req.Version,
	}); !errors.Is(err, ErrCancelForbidden) {
		t.Fatalf("expected ErrCancelForbidden, got %v", err)
	}
	// Initiator may cancel.
	cancelled, err := svc.Cancel(ctx, CancelParams{
		OrgID:            &orgID,
		RequestID:        req.ID,
		ActorPrincipalID: admin1,
		ExpectedVersion:  req.Version,
	})
	if err != nil {
		t.Fatalf("initiator Cancel: %v", err)
	}
	if cancelled.State != StateCancelled {
		t.Fatalf("expected CANCELLED, got %s", cancelled.State)
	}
}

func TestFourEyesCountPending(t *testing.T) {
	ctx := context.Background()
	_, svc, orgID, admin1, _, _ := setupFourEyesTest(t)
	for _, id := range []string{"ksw_count_a", "ksw_count_b"} {
		if _, err := svc.Initiate(ctx, InitiateParams{
			OrgID:                &orgID,
			ActionType:           ActionKillSwitchClear,
			TargetType:           "kill_switch",
			TargetID:             id,
			PayloadJSON:          json.RawMessage(`{}`),
			InitiatorPrincipalID: admin1,
		}); err != nil {
			t.Fatalf("Initiate %s: %v", id, err)
		}
	}
	n, err := svc.CountPending(ctx, &orgID)
	if err != nil {
		t.Fatalf("CountPending: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 pending, got %d", n)
	}
}
