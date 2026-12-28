// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0080 (FEAT-071/074): EU AI Act compliance-profile admin
// surface (org scope, monotonic ceiling + 180-day retention floor),
// signed erasure certificates for completed tenant offboarding, and
// the active legal-hold gate used by organization deletion.

package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/ops/compliance"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type complianceProfileDTO struct {
	OrgID              string `json:"org_id"`
	ComplianceProfile  string `json:"compliance_profile"`
	AuditRetentionDays int    `json:"audit_retention_days"`
	RetentionFloorDays int    `json:"retention_floor_days"`
	Version            int64  `json:"version"`
}

type complianceProfilePatchDTO struct {
	ComplianceProfile  *string `json:"compliance_profile,omitempty"`
	AuditRetentionDays *int    `json:"audit_retention_days,omitempty"`
}

var validComplianceProfiles = map[string]bool{
	"STANDARD":            true,
	"EU_AI_ACT_HIGH_RISK": true,
	"HIPAA_COVERED":       true,
	"REGULATED_FINANCIAL": true,
}

func parseRetentionDays(retentionJSON string) int {
	if strings.TrimSpace(retentionJSON) == "" {
		return 0
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(retentionJSON), &cfg); err != nil {
		return 0
	}
	switch v := cfg["audit_retention_days"].(type) {
	case float64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func (s *Server) loadComplianceProfileRow(ctx context.Context, orgID string, operator bool) (profile string, retentionDays int, version int64, err error) {
	queryFn := func(q adminDBQuerier) error {
		var retentionJSON string
		rowErr := q.QueryRowContext(ctx, s.rebind(`
			SELECT compliance_profile, retention_config_json, version
			FROM organizations WHERE id = ?`), orgID).Scan(&profile, &retentionJSON, &version)
		if rowErr != nil {
			return rowErr
		}
		retentionDays = parseRetentionDays(retentionJSON)
		return nil
	}
	if operator {
		err = s.withOperatorReadTx(ctx, queryFn)
	} else {
		err = s.withOrgReadTx(ctx, orgID, queryFn)
	}
	return profile, retentionDays, version, err
}

func profileDTO(orgID, profile string, retentionDays int, version int64) complianceProfileDTO {
	floor := 0
	if audit.IsEUAIActHighRisk(profile) {
		floor = audit.HighRiskRetentionFloorDays
	}
	return complianceProfileDTO{
		OrgID:              orgID,
		ComplianceProfile:  profile,
		AuditRetentionDays: retentionDays,
		RetentionFloorDays: floor,
		Version:            version,
	}
}

// handleGetComplianceProfile serves
// GET /admin/v1/organizations/{orgId}/compliance-profile.
func (s *Server) handleGetComplianceProfile(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID := strings.TrimSpace(r.PathValue("orgId"))
	if orgID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOrgRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	profile, retentionDays, version, err := s.loadComplianceProfileRow(r.Context(), orgID, sc.IsOperator)
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading compliance profile", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(version))
	writeJSON(w, http.StatusOK, profileDTO(orgID, profile, retentionDays, version))
}

// handlePatchComplianceProfile serves
// PATCH /admin/v1/organizations/{orgId}/compliance-profile with
// If-Match optimistic concurrency. Ceiling rules (AC-071-02):
// disabling the org-mandated EU AI Act high-risk profile by a
// non-owner/non-operator fails 422 policy_ceiling_violation;
// retention below the 180-day floor under the high-risk profile
// fails 422 retention_below_compliance_floor; enabling the profile
// auto-elevates retention to the floor (AC-071-01).
func (s *Server) handlePatchComplianceProfile(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID := strings.TrimSpace(r.PathValue("orgId"))
	if orgID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionPolicyProjectWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	var req complianceProfilePatchDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if req.ComplianceProfile == nil && req.AuditRetentionDays == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "compliance_profile or audit_retention_days required", false, nil)
		return
	}
	if req.ComplianceProfile != nil && !validComplianceProfiles[strings.TrimSpace(*req.ComplianceProfile)] {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unsupported compliance_profile", false, nil)
		return
	}
	if req.AuditRetentionDays != nil && (*req.AuditRetentionDays < 0 || *req.AuditRetentionDays > 36500) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "audit_retention_days out of range", false, nil)
		return
	}

	org, err := s.storage.Tenancy().GetOrganization(r.Context(), orgID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading organization", true, nil)
		return
	}
	if org.Version != expectedVer {
		writeOptimisticConflict(w, r, org.Version, toOrganizationDTO(org))
		return
	}

	currentProfileStr, currentRetention, _, err := s.loadComplianceProfileRow(r.Context(), orgID, sc.IsOperator)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading compliance profile", true, nil)
		return
	}
	nextProfile := currentProfileStr
	if req.ComplianceProfile != nil {
		nextProfile = strings.TrimSpace(*req.ComplianceProfile)
	}
	nextRetention := currentRetention
	if req.AuditRetentionDays != nil {
		nextRetention = *req.AuditRetentionDays
	}
	// Floor validation applies only to an explicitly supplied
	// retention (Code Reviewer Required, PR #97): validating the
	// merged stored value would either block AC-071-01
	// auto-elevation (stored 30d, enable with retention omitted)
	// or silently lower an above-floor retention on a
	// profile-only re-PATCH. Elevation below handles sub-floor
	// values without ever lowering above-floor ones.
	explicitRetention := 0
	if req.AuditRetentionDays != nil {
		explicitRetention = nextRetention
	}
	isOwnerOrOperator := (sc.IsOperator || actorIsOrgOwnerOrOperator(sc.Actor, orgID))
	if verr := audit.ValidateProfileTransition(currentProfileStr, nextProfile, true, isOwnerOrOperator, explicitRetention); verr != nil {
		if errors.Is(verr, audit.ErrPolicyCeilingViolation) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, audit.ErrCodePolicyCeilingViolation, "invalid_request_error", "disabling the mandated EU AI Act high-risk profile requires ORG_OWNER or OPERATOR", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, audit.ErrCodeRetentionBelowFloor, "invalid_request_error", "audit retention below the 180-day EU AI Act high-risk floor", false, nil)
		return
	}
	// Auto-elevate a sub-floor retention to the 180d floor under
	// the high-risk profile (AC-071-01); above-floor values are
	// preserved untouched.
	nextRetention = audit.EffectiveRetentionDays(nextProfile, nextRetention)

	now := s.nowMs()
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed starting compliance profile update", true, nil)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed initializing compliance profile tx", true, nil)
		return
	}
	var existingRetentionJSON string
	if err := tx.QueryRowContext(r.Context(), s.rebind(`SELECT retention_config_json FROM organizations WHERE id = ?`), orgID).Scan(&existingRetentionJSON); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading retention config", true, nil)
		return
	}
	cfgMap := map[string]any{}
	if strings.TrimSpace(existingRetentionJSON) != "" {
		_ = json.Unmarshal([]byte(existingRetentionJSON), &cfgMap)
	}
	cfgMap["audit_retention_days"] = nextRetention
	cfgJSON, _ := json.Marshal(cfgMap)
	res, err := tx.ExecContext(r.Context(), s.rebind(`
		UPDATE organizations
		SET compliance_profile = ?, retention_config_json = ?, version = version + 1, updated_at_ms = ?
		WHERE id = ? AND version = ?`), nextProfile, string(cfgJSON), now, orgID, expectedVer)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating compliance profile", true, nil)
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		_ = tx.Rollback()
		latest, lerr := s.storage.Tenancy().GetOrganization(r.Context(), orgID)
		if lerr == nil {
			writeOptimisticConflict(w, r, latest.Version, toOrganizationDTO(latest))
			return
		}
		writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "organization version changed concurrently", false, nil)
		return
	}
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed generating audit id", true, nil)
		return
	}
	metaJSON, _ := json.Marshal(map[string]any{
		"compliance_profile":   nextProfile,
		"previous_profile":     currentProfileStr,
		"audit_retention_days": nextRetention,
	})
	if err := s.txAudit.AppendTx(r.Context(), tx, port.AuditEvent{
		ID: audID, CreatedAtMs: now, OrgID: &orgID,
		ActorKind: "PRINCIPAL", ActorID: sc.Actor.PrincipalID,
		EntryPoint: port.AuditEntryPointAdminAPI,
		EventType:  "organization.compliance_profile_updated",
		TargetType: "organization", TargetID: orgID,
		RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
		MetadataJSON: string(metaJSON),
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording compliance profile update", true, nil)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed committing compliance profile update", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(expectedVer+1))
	writeJSON(w, http.StatusOK, profileDTO(orgID, nextProfile, nextRetention, expectedVer+1))
}

// activeLegalHoldMatterIDs returns active dual-custody matters for
// orgID (LU-12 hold gate for org DEK shredding, AC-074-02).
func (s *Server) activeLegalHoldMatterIDs(ctx context.Context, orgID string) ([]string, error) {
	ids := []string{}
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(`
			SELECT id FROM legal_hold_matters
			WHERE org_id = ? AND state IN ('DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE', 'RELEASE_PENDING_SECOND_APPROVER')
			ORDER BY id ASC`), orgID)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if serr := rows.Scan(&id); serr != nil {
				return serr
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}

// handleGetErasureCertificate serves
// GET /admin/v1/ops/erasure-certificates/{orgId}: the signed JCS
// erasure certificate for a completed crypto-shred offboarding.
func (s *Server) handleGetErasureCertificate(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID := strings.TrimSpace(r.PathValue("orgId"))
	if orgID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "organization not found", false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	sign, keyID, pubKeyB64, signerOK := s.complianceSigner()
	if !signerOK {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "compliance_signer_unavailable", "upstream_error", "erasure certificate signer is not configured", true, nil)
		return
	}
	var seqNo, createdMs int64
	var entryHash, metaJSON string
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(`
			SELECT seq_no, entry_hash, created_at_ms, metadata_json
			FROM audit_events
			WHERE chain_key = ? AND event_type = 'organization.crypto_shredded' AND target_id = ?
			ORDER BY seq_no DESC LIMIT 1`), orgID, orgID).Scan(&seqNo, &entryHash, &createdMs, &metaJSON)
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "no completed erasure certificate exists for this organization", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading erasure receipt", true, nil)
		return
	}
	destroyedDEK := orgID + ":shredded"
	revokedKeys := 0
	if strings.TrimSpace(metaJSON) != "" {
		var meta struct {
			DestroyedDEKID string `json:"destroyed_dek_id"`
			RevokedKeys    int    `json:"revoked_keys"`
		}
		if jerr := json.Unmarshal([]byte(metaJSON), &meta); jerr == nil {
			if strings.TrimSpace(meta.DestroyedDEKID) != "" {
				destroyedDEK = strings.TrimSpace(meta.DestroyedDEKID)
			}
			revokedKeys = meta.RevokedKeys
		}
	}
	cert, err := compliance.SignErasureCertificate(keyID, pubKeyB64, sign, compliance.ErasureCertificate{
		OrgID:              orgID,
		DestroyedDEKID:     destroyedDEK,
		ShreddedAtMs:       createdMs,
		RevokedVirtualKeys: revokedKeys,
		AuditSeqNo:         seqNo,
		AuditEntryHash:     entryHash,
	})
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed signing erasure certificate", true, nil)
		return
	}
	encoded, err := compliance.EncodeErasureCertificateJSON(cert)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding erasure certificate", true, nil)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", FormatETag(seqNo))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(encoded)
}
