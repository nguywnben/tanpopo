// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/testkit/wasmfixtures"
)

// TP-IMP-0053/DEF-082: direct enable of a QUARANTINED installation fails
// with the canonical ErrQuarantinedDirectEnable sentinel (HTTP 409
// quarantined_direct_enable_forbidden at the admin surface); explicit
// unquarantine to INSTALLED_DISABLED then enables cleanly.
func TestQuarantinedDirectEnableForbidden(t *testing.T) {
	t.Parallel()
	h := newInstallerHarness(t, "")
	ctx := context.Background()

	wasmBytes := wasmfixtures.EchoTransformWASM()
	wasmSHA := shaHex(wasmBytes)
	okYAML := makeWasmManifestYAML("@acme/quar-enable", "1.0.0", "0.1", ">=0.1.0", wasmSHA, []string{"api.example.com"}, nil, 16)
	okTPKG, _ := buildTPKGBytes(t, []archiveEntrySpec{
		{name: "manifest.yaml", body: okYAML},
		{name: "dist/adapter.wasm", body: wasmBytes},
	})
	staged, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader: bytes.NewReader(okTPKG),
		Source:        SourceSpec{Kind: SourceKindLocalArchive, URI: "./quar.tpkg"},
		ActorID:       h.opID,
		RequestID:     "req_stage_quar",
	})
	if err != nil {
		t.Fatalf("StageFreshInstall: %v", err)
	}
	active, err := h.svc.ApproveAndActivate(ctx, ApproveInstallRequest{
		InstallationID:      staged.Installation.InstallationID,
		ExpectedVersion:     staged.Installation.Version,
		ApproverPrincipalID: h.opID,
		ActivateImmediately: true,
		RequestID:           "req_act_quar",
	})
	if err != nil {
		t.Fatalf("ApproveAndActivate: %v", err)
	}
	if err := h.svc.QuarantineInstallationIfVersion(ctx, active.InstallationID, active.Version, "fault triage", h.opID); err != nil {
		t.Fatalf("QuarantineInstallationIfVersion: %v", err)
	}
	quar, err := h.svc.GetInstallation(ctx, active.InstallationID)
	if err != nil || quar.State != StateQuarantined {
		t.Fatalf("post-quarantine state: err=%v rec=%+v", err, quar)
	}
	if _, err := h.svc.EnableDisabledInstallation(ctx, quar.InstallationID, quar.Version, h.opID, "", "req_enable_quar"); !errors.Is(err, ErrQuarantinedDirectEnable) {
		t.Fatalf("expected ErrQuarantinedDirectEnable, got %v", err)
	}
	still, err := h.svc.GetInstallation(ctx, active.InstallationID)
	if err != nil || still.State != StateQuarantined {
		t.Fatalf("failed enable must leave QUARANTINED: err=%v rec=%+v", err, still)
	}
}
