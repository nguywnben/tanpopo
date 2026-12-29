// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0088 marketplace lifecycle extensions (FEAT-105/107): Security
// Nutrition Label verification at staging, companion-dependency checks,
// calm non-incident disable with dependency projection, and canary
// promotion gated on the recorded Delta-P consent stamp.

// NutritionLabelForManifest recomputes the Security Nutrition Label from a
// validated manifest plus staging provenance facts (AC-105-02).
func NutritionLabelForManifest(vm *ValidatedManifest, trustTier, sbomDigest string) NutritionLabel {
	maxMem := vm.Permissions.MaxMemoryMib
	if maxMem == 0 && vm.Manifest.Runtime != nil && vm.Manifest.Runtime.Quotas != nil {
		maxMem = vm.Manifest.Runtime.Quotas.MaxMemoryMib
	}
	return ComputeNutritionLabel(NutritionInput{
		ExecutionTier:       vm.ExecutionTier,
		MaxMemoryMib:        maxMem,
		InspectRequestBody:  vm.Permissions.InspectRequestBody,
		InspectResponseBody: vm.Permissions.InspectResponseBody,
		AllowedEgressHosts:  vm.Permissions.AllowedHosts,
		SecretSlots:         vm.Permissions.SecretSlots,
		UISlots:             ManifestUISlots(vm.Manifest),
		SPDXLicense:         vm.Manifest.Metadata.License,
		CycloneDXSBOMSHA256: sbomDigest,
		TrustTier:           trustTier,
	})
}

// verifyDeclaredNutrition compares a declared catalog label against
// recomputed evidence. A nil declared label skips verification by design
// at the installer API layer (direct staging without catalog metadata);
// HTTP staging wires the catalog label when one is declared (SA Low).
func (s *LifecycleService) verifyDeclaredNutrition(declared *NutritionLabel, vm *ValidatedManifest, trustTier, sbomDigest string) error {
	if declared == nil {
		return nil
	}
	actual := NutritionLabelForManifest(vm, trustTier, sbomDigest)
	if err := VerifyNutritionLabel(*declared, actual); err != nil {
		return fmt.Errorf("%w: %v", ErrProvenanceNutritionMismatch, err)
	}
	return nil
}

// checkCompanionDependencies enforces manifest `adapter.requires[]`
// companion extensions (AC-107-03): every required canonical package must
// have an ENABLED_ACTIVE or CANARY_ACTIVE installation. Checked at
// staging and rechecked at approve/promote (SA Low: stage-to-approve
// window) so a companion disabled in between blocks activation.
func (s *LifecycleService) checkCompanionDependencies(ctx context.Context, vm *ValidatedManifest) error {
	return s.checkCompanionDependenciesQ(ctx, s.db, vm.Manifest)
}

func (s *LifecycleService) checkCompanionDependenciesTx(ctx context.Context, tx *sql.Tx, manifest ExtensionManifest) error {
	return s.checkCompanionDependenciesQ(ctx, tx, manifest)
}

type companionQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *LifecycleService) checkCompanionDependenciesQ(ctx context.Context, q companionQuerier, manifest ExtensionManifest) error {
	required := ManifestRequiredCompanions(manifest)
	if len(required) == 0 {
		return nil
	}
	var missing []string
	for _, canon := range required {
		var n int
		err := q.QueryRowContext(ctx, s.rebind(`
			SELECT COUNT(*) FROM extension_installations ei
			JOIN extension_packages ep ON ep.id = ei.package_id
			WHERE ep.canonical_name = ? AND ei.state IN (?, ?)`),
			canon, StateEnabledActive, StateCanaryActive,
		).Scan(&n)
		if err != nil {
			return fmt.Errorf("installer: query companion dependency %q: %w", canon, err)
		}
		if n == 0 {
			missing = append(missing, canon)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("%w: required companion extensions not enabled: %s", ErrUnsatisfiedExtensionDependency, strings.Join(missing, ","))
	}
	return nil
}

// listBlockingDependencyIDs projects active references onto an
// installation: enabled org_extension_policies pins and active
// provider_connections routed through its adapters (the FEAT-140 active
// reference set in today's schema; historical traces never block).
func (s *LifecycleService) listBlockingDependencyIDs(ctx context.Context, tx *sql.Tx, installationID string) ([]string, error) {
	var ids []string
	collect := func(query string, args ...any) error {
		rows, err := tx.QueryContext(ctx, s.rebind(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	}
	if s.dialect == port.DialectPostgres {
		orgIDs, err := port.ListOrgIDsTx(ctx, tx, s.dialect)
		if err != nil {
			return nil, fmt.Errorf("installer: list orgs for policy dependency check: %w", err)
		}
		for _, oid := range orgIDs {
			if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
				return nil, err
			}
			if err := collect(`SELECT package_id FROM org_extension_policies WHERE pinned_installation_id = ? AND enabled = `+port.BoolExpr(s.dialect, true), installationID); err != nil {
				return nil, fmt.Errorf("installer: query org_extension_policies dependencies: %w", err)
			}
		}
		for _, oid := range orgIDs {
			if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
				return nil, err
			}
			// Connection tables may not exist in minimal PG schemas; the
			// canonical migrations always create them, so a missing-table
			// error still fails closed here.
			if err := collect(`
				SELECT pc.id FROM provider_connections pc
				JOIN provider_adapters pa ON pa.id = pc.adapter_id
				WHERE pa.installation_id = ? AND pc.state NOT IN ('REVOKED', 'ARCHIVED')`, installationID); err != nil {
				return nil, fmt.Errorf("installer: query provider_connections dependencies: %w", err)
			}
		}
		if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
			return nil, err
		}
	} else {
		if err := collect(`SELECT package_id FROM org_extension_policies WHERE pinned_installation_id = ? AND enabled = 1`, installationID); err != nil {
			return nil, fmt.Errorf("installer: query org_extension_policies dependencies: %w", err)
		}
		var connTables int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM sqlite_master
			WHERE type = 'table' AND name IN ('provider_connections', 'provider_adapters')`).Scan(&connTables); err != nil {
			return nil, fmt.Errorf("installer: inspect connection tables: %w", err)
		}
		if connTables >= 2 {
			if err := collect(`
				SELECT pc.id FROM provider_connections pc
				JOIN provider_adapters pa ON pa.id = pc.adapter_id
				WHERE pa.installation_id = ? AND pc.state NOT IN ('REVOKED', 'ARCHIVED')`, installationID); err != nil {
				return nil, fmt.Errorf("installer: query provider_connections dependencies: %w", err)
			}
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// --- calm disable & canary promotion ---

// DisableInstallation transitions ENABLED_ACTIVE | CANARY_ACTIVE ->
// INSTALLED_DISABLED calmly (DEF-044: zero security-incident semantics,
// config_changelog emergency=false). When active connections or enabled
// org policies reference the installation it fails with *ErrExtensionInUse
// listing the blocking ids (AC-107-02) and leaves state untouched.
func (s *LifecycleService) DisableInstallation(ctx context.Context, installationID string, expectedVersion int64, actorID, orgID, requestID string) (*InstallationRecord, error) {
	if strings.TrimSpace(installationID) == "" || strings.TrimSpace(actorID) == "" || expectedVersion < 1 {
		return nil, fmt.Errorf("%w: installation_id, actor_id, and expected_version >= 1 required", port.ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowMs()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.ensureGlobalApproverRoleTx(ctx, tx, actorID, orgID); err != nil {
		return nil, err
	}
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, err
	}
	rowData, err := s.loadInstallationForTx(ctx, tx, installationID)
	if err != nil {
		return nil, err
	}
	if rowData.version != expectedVersion {
		return nil, port.ErrVersionConflict
	}
	if (rowData.state != StateEnabledActive && rowData.state != StateCanaryActive) || !IsValidSM01Transition(rowData.state, StateInstalledDisabled) {
		return nil, fmt.Errorf("%w: cannot disable installation from state %s", ErrInvalidStateTransition, rowData.state)
	}
	blocking, err := s.listBlockingDependencyIDs(ctx, tx, installationID)
	if err != nil {
		return nil, err
	}
	if len(blocking) > 0 {
		return nil, &ErrExtensionInUse{BlockingIDs: blocking}
	}

	res, err := tx.ExecContext(ctx, s.rebind(`
		UPDATE extension_installations
		SET state = ?, canary_weight_bps = 0, version = version + 1, updated_at_ms = ?
		WHERE id = ? AND version = ? AND state = ?`),
		StateInstalledDisabled, now, installationID, expectedVersion, rowData.state,
	)
	if err != nil {
		return nil, fmt.Errorf("installer: update installation on disable: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return nil, port.ErrVersionConflict
	}
	if _, err := s.appendExtensionChangelogTx(ctx, tx, "extension_installation", installationID, port.MutationUpsert, false, now); err != nil {
		return nil, err
	}
	if _, aerr := s.emitAuditTx(ctx, tx, orgID, actorID, requestID, "extension.disabled_calm", "extension_installation", installationID, map[string]any{
		"canonical_name": rowData.canonicalName,
		"previous_state": rowData.state,
		"blocking_count": 0,
		"security_alert": false,
	}, now); aerr != nil {
		return nil, aerr
	}
	if s.syncAdaptersTx != nil {
		if serr := s.syncAdaptersTx(ctx, tx, installationID, now); serr != nil {
			return nil, serr
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("installer: commit DisableInstallation: %w", err)
	}
	committed = true
	return s.GetInstallation(ctx, installationID)
}

// PromoteCanaryInstallation promotes CANARY_ACTIVE -> ENABLED_ACTIVE at
// 100% (weight 10000). Promotion without a recorded Delta-P consent stamp
// for a non-empty delta fails with ErrDeltaPConsentRequired (409
// delta_p_consent_required); UPDATING_PENDING_RECONSENT (staged escalation
// awaiting consent) likewise fails closed here — consent is granted by the
// approve-permissions flow, never by promotion.
func (s *LifecycleService) PromoteCanaryInstallation(ctx context.Context, installationID string, expectedVersion int64, actorID, orgID, requestID string) (*InstallationRecord, error) {
	if strings.TrimSpace(installationID) == "" || strings.TrimSpace(actorID) == "" || expectedVersion < 1 {
		return nil, fmt.Errorf("%w: installation_id, actor_id, and expected_version >= 1 required", port.ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowMs()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := s.ensureGlobalApproverRoleTx(ctx, tx, actorID, orgID); err != nil {
		return nil, err
	}
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, err
	}
	rowData, err := s.loadInstallationForTx(ctx, tx, installationID)
	if err != nil {
		return nil, err
	}
	if rowData.version != expectedVersion {
		return nil, port.ErrVersionConflict
	}
	if rowData.state == StateUpdatingPendingReconsent || rowData.state == StateStagedPendingConsent {
		return nil, fmt.Errorf("%w: installation %q awaits Delta-P consent approval", ErrDeltaPConsentRequired, installationID)
	}
	if rowData.state != StateCanaryActive || !IsValidSM01Transition(rowData.state, StateEnabledActive) {
		return nil, fmt.Errorf("%w: cannot promote installation from state %s", ErrInvalidStateTransition, rowData.state)
	}
	if rowData.activeVerID == nil {
		return nil, fmt.Errorf("%w: canary installation has no active version", ErrInvalidStateTransition)
	}

	// Consent stamp check: recompute SHA over canonical approved perms.
	currentPermsJSON, err := json.Marshal(rowData.approvedPerms)
	if err != nil {
		return nil, err
	}
	stampOK := rowData.approvedPermsSHA != "" && rowData.approvedPermsSHA == approvedPermissionsSHA256(currentPermsJSON)
	// Note: DB stored JSON may differ in field ordering/omission from a
	// re-marshal of the parsed struct; when the stamp exists from our own
	// approve flows it is over the same marshaled bytes, so an exact match
	// is expected. A missing stamp with a previous pin only blocks when
	// the candidate actually escalated over that pin.
	if !stampOK && rowData.prevPinnedVerID != nil {
		prevInfo, lerr := s.loadVersionInfoTx(ctx, tx, *rowData.prevPinnedVerID)
		if lerr != nil {
			return nil, lerr
		}
		prevVM, verr := ValidateManifestStruct(prevInfo.manifest, s.valPolicy, nil)
		if verr != nil {
			return nil, verr
		}
		candInfo, cerr := s.loadVersionInfoTx(ctx, tx, *rowData.activeVerID)
		if cerr != nil {
			return nil, cerr
		}
		delta := ComputeDeltaP(prevVM.Permissions, rowData.approvedPerms, ManifestCategories(prevInfo.manifest), ManifestCategories(candInfo.manifest), ManifestUISlots(prevInfo.manifest), ManifestUISlots(candInfo.manifest))
		if !delta.IsEmpty() {
			return nil, fmt.Errorf("%w: non-empty Delta-P lacks recorded consent stamp", ErrDeltaPConsentRequired)
		}
	}

	actInfo, err := s.loadVersionInfoTx(ctx, tx, *rowData.activeVerID)
	if err != nil {
		return nil, err
	}
	if cerr := s.checkCompanionDependenciesTx(ctx, tx, actInfo.manifest); cerr != nil {
		return nil, cerr
	}
	if rerr := s.checkRevocationsTx(ctx, tx, rowData.canonicalName, actInfo.semver, actInfo.bundleSHA256, actInfo.treeMerkleSHA256); rerr != nil {
		_ = tx.Rollback()
		s.emitAudit(ctx, orgID, actorID, requestID, "extension.activation_blocked_revoked", "extension_installation", installationID, map[string]any{
			"canonical_name":   rowData.canonicalName,
			"active_version":   actInfo.semver,
			"candidate_sha256": actInfo.bundleSHA256,
		})
		return nil, rerr
	}
	actTrustTier := deriveTrustTierFromVersion(rowData.canonicalName, actInfo, s.keyring)
	actEntSigned := deriveEnterpriseSignedFromVersion(actInfo, s.keyring)
	if perr := s.checkEnabledOrgPoliciesForPackageTx(ctx, tx, rowData.packageID, actTrustTier, actEntSigned); perr != nil {
		return nil, perr
	}

	res, err := tx.ExecContext(ctx, s.rebind(`
		UPDATE extension_installations
		SET state = ?, canary_weight_bps = 10000, version = version + 1, updated_at_ms = ?
		WHERE id = ? AND version = ? AND state = ?`),
		StateEnabledActive, now, installationID, expectedVersion, StateCanaryActive,
	)
	if err != nil {
		return nil, fmt.Errorf("installer: update installation on canary promote: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return nil, port.ErrVersionConflict
	}
	if _, err := s.appendExtensionChangelogTx(ctx, tx, "extension_installation", installationID, port.MutationUpsert, false, now); err != nil {
		return nil, err
	}
	if _, aerr := s.emitAuditTx(ctx, tx, orgID, actorID, requestID, "extension.canary_promoted", "extension_installation", installationID, map[string]any{
		"canonical_name":    rowData.canonicalName,
		"active_version":    actInfo.semver,
		"canary_weight_bps": 10000,
	}, now); aerr != nil {
		return nil, aerr
	}
	if s.syncAdaptersTx != nil {
		if serr := s.syncAdaptersTx(ctx, tx, installationID, now); serr != nil {
			return nil, serr
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("installer: commit PromoteCanaryInstallation: %w", err)
	}
	committed = true
	return s.GetInstallation(ctx, installationID)
}
