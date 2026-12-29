// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	wasmfixtures "github.com/nguywnben/tanpopo/internal/testkit/wasmfixtures"
)

const tpimp0088GitRef = "0123456789abcdef0123456789abcdef01234567"

func TestMarketplaceNutritionMismatchFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustVerifiedOrEnterpriseSigned)
	wasmBytes := wasmfixtures.EchoTransformWASM()
	wasmSHA := shaHex(wasmBytes)
	m1 := makeWasmManifestYAML("@acme-cloud/regional", "1.0.0", "0.1", ">=0.1.0 <0.3.0", wasmSHA, []string{"api.acme.example"}, []string{"primary_api_key"}, 16)
	tpkg1, sha1 := buildTPKGBytes(t, []archiveEntrySpec{
		{name: "manifest.yaml", body: m1},
		{name: "dist/adapter.wasm", body: wasmBytes},
	})
	sig1 := ed25519.Sign(h.entPriv, SignatureSigningPayload("@acme-cloud/regional", "1.0.0", sha1))
	// Declared label claims an egress host the manifest never requests.
	declared := ComputeNutritionLabel(NutritionInput{
		ExecutionTier:      ExecutionTierWasmSandboxT2,
		MaxMemoryMib:       16,
		AllowedEgressHosts: []string{"api.acme.example", "evil.example.net"},
		SecretSlots:        []string{"primary_api_key"},
	})
	_, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader:          bytes.NewReader(tpkg1),
		Source:                 SourceSpec{Kind: SourceKindGit, URI: "https://github.com/acme/adapter.git", Ref: tpimp0088GitRef, ExpectedSHA256: sha1},
		Signature:              ProvenanceSignature{EnterpriseSig: sig1},
		ActorID:                h.devID,
		TargetOrgID:            h.orgID,
		ExpectedNutritionLabel: &declared,
	})
	if !errors.Is(err, ErrProvenanceNutritionMismatch) {
		t.Fatalf("expected ErrProvenanceNutritionMismatch, got %v", err)
	}
}

func TestMarketplaceCompanionDependencyFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustVerifiedOrEnterpriseSigned)
	wasmBytes := wasmfixtures.EchoTransformWASM()
	wasmSHA := shaHex(wasmBytes)
	m1 := makeWasmManifestYAML("@acme-cloud/needs-companion", "1.0.0", "0.1", ">=0.1.0 <0.3.0", wasmSHA, []string{"api.acme.example"}, []string{"primary_api_key"}, 16)
	m1 = append(m1, []byte("adapter:\n  requires:\n    - \"@acme-cloud/missing-companion\"\n")...)
	tpkg1, sha1 := buildTPKGBytes(t, []archiveEntrySpec{
		{name: "manifest.yaml", body: m1},
		{name: "dist/adapter.wasm", body: wasmBytes},
	})
	sig1 := ed25519.Sign(h.entPriv, SignatureSigningPayload("@acme-cloud/needs-companion", "1.0.0", sha1))
	_, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader: bytes.NewReader(tpkg1),
		Source:        SourceSpec{Kind: SourceKindGit, URI: "https://github.com/acme/adapter.git", Ref: tpimp0088GitRef, ExpectedSHA256: sha1},
		Signature:     ProvenanceSignature{EnterpriseSig: sig1},
		ActorID:       h.devID,
		TargetOrgID:   h.orgID,
	})
	if !errors.Is(err, ErrUnsatisfiedExtensionDependency) {
		t.Fatalf("expected ErrUnsatisfiedExtensionDependency, got %v", err)
	}
}

func TestMarketplaceDisableCanaryPromoteRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newInstallerHarness(t, port.MinTrustVerifiedOrEnterpriseSigned)
	wasmBytes := wasmfixtures.EchoTransformWASM()
	wasmSHA := shaHex(wasmBytes)

	m1 := makeWasmManifestYAML("@acme-cloud/regional", "1.0.0", "0.1", ">=0.1.0 <0.3.0", wasmSHA, []string{"api.acme.example"}, []string{"primary_api_key"}, 16)
	tpkg1, sha1 := buildTPKGBytes(t, []archiveEntrySpec{
		{name: "manifest.yaml", body: m1},
		{name: "dist/adapter.wasm", body: wasmBytes},
	})
	sig1 := ed25519.Sign(h.entPriv, SignatureSigningPayload("@acme-cloud/regional", "1.0.0", sha1))
	staged, err := h.svc.StageFreshInstall(ctx, StageInstallRequest{
		ArchiveReader: bytes.NewReader(tpkg1),
		Source:        SourceSpec{Kind: SourceKindGit, URI: "https://github.com/acme/adapter.git", Ref: tpimp0088GitRef, ExpectedSHA256: sha1},
		Signature:     ProvenanceSignature{EnterpriseSig: sig1},
		ActorID:       h.devID,
		TargetOrgID:   h.orgID,
	})
	if err != nil {
		t.Fatalf("StageFreshInstall: %v", err)
	}
	activated, err := h.svc.ApproveAndActivate(ctx, ApproveInstallRequest{
		InstallationID:      staged.Installation.InstallationID,
		ExpectedVersion:     staged.Installation.Version,
		ApproverPrincipalID: h.secRevID,
		ActivateImmediately: true,
		OrgID:               h.orgID,
	})
	if err != nil {
		t.Fatalf("ApproveAndActivate: %v", err)
	}
	insID := activated.InstallationID

	// AC-107-02: enabled org policy pin blocks calm disable with blocking ids.
	now := h.fc.Now().UnixMilli()
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO org_extension_policies (org_id, package_id, enabled, org_owner_opt_in, pinned_installation_id, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, 1, 1, ?, 1, ?, ?)`, h.orgID, activated.PackageID, insID, now, now); err != nil {
		t.Fatalf("insert policy pin: %v", err)
	}
	_, derr := h.svc.DisableInstallation(ctx, insID, activated.Version, h.secRevID, h.orgID, "req_disable_blocked")
	var inUse *ErrExtensionInUse
	if !errors.As(derr, &inUse) || len(inUse.BlockingIDs) != 1 {
		t.Fatalf("expected ErrExtensionInUse with 1 blocking id, got %v", derr)
	}
	still, _ := h.svc.GetInstallation(ctx, insID)
	if still.State != StateEnabledActive || still.Version != activated.Version {
		t.Fatalf("blocked disable must leave state untouched: %+v", still)
	}

	// Unpin -> calm disable succeeds (no emergency semantics), then re-enable.
	if _, err := h.st.RawDB().ExecContext(ctx, `DELETE FROM org_extension_policies WHERE org_id = ? AND package_id = ?`, h.orgID, activated.PackageID); err != nil {
		t.Fatalf("delete policy pin: %v", err)
	}
	disabled, err := h.svc.DisableInstallation(ctx, insID, activated.Version, h.secRevID, h.orgID, "req_disable")
	if err != nil {
		t.Fatalf("DisableInstallation: %v", err)
	}
	if disabled.State != StateInstalledDisabled || disabled.CanaryWeightBps != 0 {
		t.Fatalf("expected calm INSTALLED_DISABLED, got %+v", disabled)
	}
	enabled, err := h.svc.EnableDisabledInstallation(ctx, insID, disabled.Version, h.secRevID, h.orgID, "req_enable")
	if err != nil {
		t.Fatalf("EnableDisabledInstallation: %v", err)
	}
	if enabled.State != StateEnabledActive {
		t.Fatalf("expected re-enabled, got %+v", enabled)
	}

	// AC-107-01: v2 adds egress host -> escalated; promotion before consent
	// fails with delta-P consent required; canary approve -> promote -> rollback.
	m2 := makeWasmManifestYAML("@acme-cloud/regional", "2.0.0", "0.1", ">=0.1.0 <0.3.0", wasmSHA, []string{"api.acme.example", "new.acme.example"}, []string{"primary_api_key"}, 16)
	tpkg2, sha2 := buildTPKGBytes(t, []archiveEntrySpec{
		{name: "manifest.yaml", body: m2},
		{name: "dist/adapter.wasm", body: wasmBytes},
	})
	sig2 := ed25519.Sign(h.entPriv, SignatureSigningPayload("@acme-cloud/regional", "2.0.0", sha2))
	up, err := h.svc.StageUpgrade(ctx, StageUpgradeRequest{
		InstallationID:  insID,
		ExpectedVersion: enabled.Version,
		ArchiveReader:   bytes.NewReader(tpkg2),
		Source:          SourceSpec{Kind: SourceKindGit, URI: "https://github.com/acme/adapter.git", Ref: "fedcba9876543210fedcba9876543210fedcba98", ExpectedSHA256: sha2},
		Signature:       ProvenanceSignature{EnterpriseSig: sig2},
		ActorID:         h.secRevID,
		OrgID:           h.orgID,
	})
	if err != nil {
		t.Fatalf("StageUpgrade v2: %v", err)
	}
	if !up.Escalated || len(up.DeltaP.Permission.AddedHosts) != 1 || up.DeltaP.Permission.AddedHosts[0] != "new.acme.example" {
		t.Fatalf("expected escalated DeltaP with new host, got %+v", up.DeltaP)
	}
	if _, err := h.svc.PromoteCanaryInstallation(ctx, insID, up.Installation.Version, h.secRevID, h.orgID, "req_promote_early"); !errors.Is(err, ErrDeltaPConsentRequired) {
		t.Fatalf("promote before consent must fail delta-P consent, got %v", err)
	}
	canary, err := h.svc.ApproveEscalatedUpgradeCanary(ctx, insID, up.Installation.Version, h.secRevID, h.orgID, "req_canary", 500)
	if err != nil {
		t.Fatalf("ApproveEscalatedUpgradeCanary: %v", err)
	}
	if canary.State != StateCanaryActive || canary.CanaryWeightBps != 500 || canary.ApprovedPermissionsSHA256 == "" {
		t.Fatalf("expected CANARY_ACTIVE@500bps with consent stamp, got %+v", canary)
	}
	promoted, err := h.svc.PromoteCanaryInstallation(ctx, insID, canary.Version, h.secRevID, h.orgID, "req_promote")
	if err != nil {
		t.Fatalf("PromoteCanaryInstallation: %v", err)
	}
	if promoted.State != StateEnabledActive || promoted.CanaryWeightBps != 10000 || *promoted.ActiveSemver != "2.0.0" {
		t.Fatalf("expected promoted v2.0.0@10000, got %+v", promoted)
	}
	rolled, err := h.svc.RollbackInstallation(ctx, insID, promoted.Version, h.secRevID, h.orgID, "req_rollback")
	if err != nil {
		t.Fatalf("RollbackInstallation: %v", err)
	}
	if *rolled.ActiveSemver != "1.0.0" || rolled.CanaryWeightBps != 0 {
		t.Fatalf("expected rollback to v1.0.0 weight 0, got %+v", rolled)
	}
	if err := h.svc.VerifyPinnedArchiveOnLoad(ctx, "@acme-cloud/regional", sha1, h.secRevID); err != nil {
		t.Fatalf("lockfile must pin v1.0.0 after rollback: %v", err)
	}
	lf, err := lockfile.Read(h.lockPath)
	if err != nil {
		t.Fatalf("read lockfile: %v", err)
	}
	entry, ok := lf.Extensions["@acme-cloud/regional"]
	if !ok || entry.Version != "1.0.0" {
		t.Fatalf("lockfile entry must reflect v1.0.0 pin, got %+v", entry)
	}
}
