// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0080 (FEAT-070/072, PG-010): tamper-evident ORG+SYSTEM
// audit explorer export/seals surface and the signed compliance
// evidence-bundle exporter endpoints. Chain partitioning and RBAC
// reuse the existing audit-read resolution (OPERATOR/SECURITY_REVIEWER
// SYSTEM switch; tenant roles ORG-only with 403 on SYSTEM).

package http

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/ops/compliance"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/audit"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// auditPartitionSealDTO is one audit_partition_seals row (PG-010
// explorer witness metadata).
type auditPartitionSealDTO struct {
	PartitionName             string  `json:"partition_name"`
	ChainKey                  string  `json:"chain_key"`
	OrgID                     *string `json:"org_id,omitempty"`
	WindowFromMs              int64   `json:"window_from_ms"`
	WindowToMs                int64   `json:"window_to_ms"`
	FirstSeqNo                int64   `json:"first_seq_no"`
	TerminalSeqNo             int64   `json:"terminal_seq_no"`
	PrevPartitionTerminalHash string  `json:"prev_partition_terminal_hash"`
	TerminalEntryHash         string  `json:"terminal_entry_hash"`
	EventCount                int64   `json:"event_count"`
	Ed25519KeyID              string  `json:"ed25519_key_id"`
	Ed25519SealSigB64         string  `json:"ed25519_seal_sig_b64"`
	SealedAtMs                int64   `json:"sealed_at_ms"`
	SealedAt                  string  `json:"sealed_at"`
}

type auditSealsResponseDTO struct {
	Data   []auditPartitionSealDTO `json:"data"`
	Anchor audit.ChainAnchor       `json:"anchor"`
}

type compliancePackRequestDTO struct {
	Frameworks []string `json:"frameworks,omitempty"`
}

type compliancePackVerifyResponseDTO struct {
	OrgID                  string                 `json:"org_id"`
	OverallTechnicalStatus string                 `json:"overall_technical_status"`
	AuditValid             bool                   `json:"audit_valid"`
	AuditVerifiedCount     int                    `json:"audit_verified_count"`
	AuditFindingCount      int                    `json:"audit_finding_count"`
	SignerKeyID            string                 `json:"signer_key_id"`
	Frameworks             []compliance.Framework `json:"frameworks"`
	Anchor                 audit.ChainAnchor      `json:"anchor"`
	GeneratedAtMs          int64                  `json:"generated_at_ms"`
	NonCertificationNotice string                 `json:"non_certification_notice"`
}

// complianceSigner adapts the server witness signer to the
// compliance package. Absent signer fails closed (503 at callers).
func (s *Server) complianceSigner() (sign compliance.SignFunc, keyID string, pubKeyB64 string, ok bool) {
	sg := s.witnessSigner
	if sg == nil || len(sg.PrivateKey) != ed25519.PrivateKeySize || strings.TrimSpace(sg.KeyID) == "" {
		return nil, "", "", false
	}
	priv := sg.PrivateKey
	pub := priv.Public().(ed25519.PublicKey)
	return func(domain string, payload []byte) (string, error) {
		msg := make([]byte, 0, len(domain)+len(payload))
		msg = append(msg, domain...)
		msg = append(msg, payload...)
		return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)), nil
	}, sg.KeyID, base64.StdEncoding.EncodeToString([]byte(pub)), true
}

func (s *Server) appendChainAuditEvent(r *http.Request, chainOrgID, actorID, eventType, targetType, targetID string, metadata map[string]any) error {
	if s.audit == nil {
		return errors.New("audit sink is unavailable")
	}
	auditID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return err
	}
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	ev := port.AuditEvent{
		ID: auditID, CreatedAtMs: s.nowMs(), ActorKind: "PRINCIPAL",
		ActorID: actorID, EntryPoint: port.AuditEntryPointAdminAPI,
		RequestID: ptrOrNil(requestIDFromContext(r.Context())),
		EventType: eventType, TargetType: targetType, TargetID: targetID,
		MetadataJSON: string(metadataJSON),
	}
	if strings.TrimSpace(chainOrgID) != "" {
		ev.OrgID = &chainOrgID
	}
	return s.audit.Append(r.Context(), ev)
}

// loadChainAnchor resolves the O(1) witness anchor for chainKey in a
// short read transaction under the chain RLS scope.
func (s *Server) loadChainAnchor(ctx context.Context, chainKey string) (audit.ChainAnchor, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return audit.ChainAnchor{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		var serr error
		if chainKey == audit.SystemChainKey {
			serr = port.SetOperatorRLSTx(ctx, tx, s.dialect)
		} else {
			serr = port.SetOrgRLSTx(ctx, tx, s.dialect, chainKey)
		}
		if serr != nil {
			return audit.ChainAnchor{}, serr
		}
	}
	anchor, err := audit.LoadChainAnchorTx(ctx, tx, s.dialect, chainKey)
	if err != nil {
		return audit.ChainAnchor{}, err
	}
	_ = tx.Commit()
	return anchor, nil
}

// handleExportAuditEvents serves GET /admin/v1/audit-events/export:
// the full chain as JSONL (ascending seq_no) for offline
// `audit verify-file` verification. Terminal anchor coordinates
// travel in response headers so a truncated download fails closed.
func (s *Server) handleExportAuditEvents(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, chainKey, ok := s.resolveAuditReadPartition(w, r, sc, false)
	if !ok {
		return
	}
	events, err := audit.ListExportEvents(r.Context(), s.db, chainKey)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading audit chain for export", true, nil)
		return
	}
	anchor, err := s.loadChainAnchor(r.Context(), chainKey)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading audit chain anchor", true, nil)
		return
	}
	chainOrgID := orgID
	if chainKey == audit.SystemChainKey {
		chainOrgID = ""
	}
	if aerr := s.appendChainAuditEvent(r, chainOrgID, sc.Actor.PrincipalID, "audit.exported", "audit_chain", chainKey, map[string]any{
		"chain_key":           chainKey,
		"exported_events":     len(events),
		"terminal_seq_no":     anchor.TerminalSeqNo,
		"terminal_entry_hash": anchor.TerminalHash,
	}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "audit export could not be recorded", true, nil)
		return
	}
	var buf bytes.Buffer
	if err := audit.WriteExportJSONL(&buf, events); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding audit export", true, nil)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"audit-%s.jsonl\"", chainKey))
	w.Header().Set("X-Tanpopo-Audit-Chain", chainKey)
	w.Header().Set("X-Tanpopo-Audit-Terminal-Seq", fmt.Sprintf("%d", anchor.TerminalSeqNo))
	w.Header().Set("X-Tanpopo-Audit-Terminal-Hash", anchor.TerminalHash)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// handleListAuditPartitionSeals serves GET /admin/v1/audit-events/seals:
// Ed25519 partition-seal witness metadata plus the O(1) chain anchor.
func (s *Server) handleListAuditPartitionSeals(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, chainKey, ok := s.resolveAuditReadPartition(w, r, sc, false)
	if !ok {
		return
	}
	var seals []auditPartitionSealDTO
	queryFn := func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(r.Context(), s.rebind(`
			SELECT partition_name, org_id, window_from_ms, window_to_ms,
			       first_seq_no, terminal_seq_no, prev_partition_terminal_hash,
			       terminal_entry_hash, event_count, ed25519_key_id,
			       ed25519_seal_sig_b64, sealed_at_ms
			FROM audit_partition_seals
			WHERE chain_key = ?
			ORDER BY window_from_ms ASC, partition_name ASC`), chainKey)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var dto auditPartitionSealDTO
			var orgNS sql.NullString
			if serr := rows.Scan(&dto.PartitionName, &orgNS, &dto.WindowFromMs, &dto.WindowToMs,
				&dto.FirstSeqNo, &dto.TerminalSeqNo, &dto.PrevPartitionTerminalHash,
				&dto.TerminalEntryHash, &dto.EventCount, &dto.Ed25519KeyID,
				&dto.Ed25519SealSigB64, &dto.SealedAtMs); serr != nil {
				return serr
			}
			dto.ChainKey = chainKey
			dto.OrgID = sqlNullStrPtr(orgNS)
			dto.SealedAt = formatTimeRFC3339Ms(dto.SealedAtMs)
			seals = append(seals, dto)
		}
		return rows.Err()
	}
	var err error
	if chainKey == audit.SystemChainKey || orgID == "" {
		err = s.withOperatorReadTx(r.Context(), queryFn)
	} else {
		err = s.withOrgReadTx(r.Context(), orgID, queryFn)
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed querying audit partition seals", true, nil)
		return
	}
	anchor, aerr := s.loadChainAnchor(r.Context(), chainKey)
	if aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading audit chain anchor", true, nil)
		return
	}
	if seals == nil {
		seals = []auditPartitionSealDTO{}
	}
	writeJSON(w, http.StatusOK, auditSealsResponseDTO{Data: seals, Anchor: anchor})
}

// loadOrgChangeRequestHistory returns redacted Four-Eyes history for
// the bundle (no payload bodies, digests only).
func (s *Server) loadOrgChangeRequestHistory(ctx context.Context, orgID string) ([]map[string]any, error) {
	rowsOut := []map[string]any{}
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		rows, qerr := q.QueryContext(ctx, s.rebind(`
			SELECT id, action_type, target_type, target_id, payload_sha256,
			       initiator_principal_id, approver_principal_id, state,
			       created_at_ms, decided_at_ms
			FROM admin_change_requests
			WHERE org_id = ?
			ORDER BY created_at_ms ASC, id ASC`), orgID)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, actionType, targetType, targetID, payloadSHA, initiator, state string
			var approver, decided sql.NullString
			var createdMs int64
			var decidedMs sql.NullInt64
			if serr := rows.Scan(&id, &actionType, &targetType, &targetID, &payloadSHA, &initiator, &approver, &state, &createdMs, &decidedMs); serr != nil {
				return serr
			}
			row := map[string]any{
				"id":                     id,
				"org_id":                 orgID,
				"action_type":            actionType,
				"target_type":            targetType,
				"target_id":              targetID,
				"payload_sha256":         payloadSHA,
				"initiator_principal_id": initiator,
				"state":                  state,
				"created_at_ms":          createdMs,
			}
			if decided.Valid {
				row["decided_at_ms"] = decidedMs.Int64
			}
			if approver.Valid {
				row["approver_principal_id"] = approver.String
			}
			rowsOut = append(rowsOut, row)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return rowsOut, nil
}

func (s *Server) loadOrganizationSnapshot(ctx context.Context, orgID string) (map[string]any, error) {
	snap := map[string]any{}
	err := s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		var slug, displayName, status, profile string
		var region sql.NullString
		err := q.QueryRowContext(ctx, s.rebind(`
			SELECT slug, display_name, status, compliance_profile, default_data_region
			FROM organizations WHERE id = ?`), orgID).Scan(&slug, &displayName, &status, &profile, &region)
		if err != nil {
			return err
		}
		snap["id"] = orgID
		snap["slug"] = slug
		snap["display_name"] = displayName
		snap["status"] = status
		snap["compliance_profile"] = profile
		if region.Valid {
			snap["default_data_region"] = region.String
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

// handleCreateComplianceEvidencePack serves
// POST /admin/v1/compliance/evidence-packs: builds and returns the
// signed evidence bundle zip, recording compliance.pack.exported.
func (s *Server) handleCreateComplianceEvidencePack(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	sign, keyID, pubKeyB64, signerOK := s.complianceSigner()
	if !signerOK {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "compliance_signer_unavailable", "upstream_error", "compliance bundle signer is not configured", true, nil)
		return
	}
	var req compliancePackRequestDTO
	if r.ContentLength != 0 {
		if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
			return
		}
	}
	events, err := audit.ListExportEvents(r.Context(), s.db, orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading audit chain for compliance bundle", true, nil)
		return
	}
	if len(events) == 0 {
		writeErrorEnvelope(w, r, http.StatusConflict, "audit_chain_empty", "conflict_error", "organization audit chain is empty; evidence bundle requires audit events", false, nil)
		return
	}
	anchor, err := s.loadChainAnchor(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading audit chain anchor", true, nil)
		return
	}
	var exportBuf bytes.Buffer
	if err := audit.WriteExportJSONL(&exportBuf, events); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding audit export for compliance bundle", true, nil)
		return
	}
	crRows, err := s.loadOrgChangeRequestHistory(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading change-request history for compliance bundle", true, nil)
		return
	}
	crJSON, _ := json.Marshal(crRows)
	snapshot, err := s.loadOrganizationSnapshot(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading organization snapshot for compliance bundle", true, nil)
		return
	}
	snapshotJSON, _ := json.Marshal(snapshot)

	zipBytes, manifest, err := compliance.BuildBundle(compliance.BundleInput{
		OrgID:                    orgID,
		GeneratedAtMs:            s.nowMs(),
		Frameworks:               req.Frameworks,
		AuditEventsJSONL:         exportBuf.Bytes(),
		Anchor:                   anchor,
		ChangeRequestHistoryJSON: crJSON,
		OrganizationSnapshotJSON: snapshotJSON,
		SignerKeyID:              keyID,
		SignerPublicKeyB64:       pubKeyB64,
		Signer:                   sign,
	})
	if err != nil {
		if errors.Is(err, compliance.ErrSecretLeakGuard) {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "secret_leak_guard_triggered", "upstream_error", "compliance bundle blocked by zero-secret guard", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "evidence_bundle_invalid", "invalid_request_error", "failed building compliance evidence bundle", false, nil)
		return
	}
	bundleSHA := sha256.Sum256(zipBytes)
	if aerr := s.appendChainAuditEvent(r, orgID, sc.Actor.PrincipalID, "compliance.pack.exported", "compliance_bundle", manifest.OrgID, map[string]any{
		"org_id":                     manifest.OrgID,
		"frameworks":                 req.Frameworks,
		"overall_technical_status":   manifest.OverallTechnicalStatus,
		"bundle_sha256":              "sha256:" + hex.EncodeToString(bundleSHA[:]),
		"audit_verified_count":       manifest.AuditVerifiedCount,
		"anchor_terminal_seq_no":     manifest.Anchor.TerminalSeqNo,
		"anchor_terminal_entry_hash": manifest.Anchor.TerminalHash,
	}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "compliance bundle export could not be recorded", true, nil)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"compliance-bundle-%s.zip\"", orgID))
	w.Header().Set("X-Tanpopo-Bundle-SHA256", "sha256:"+hex.EncodeToString(bundleSHA[:]))
	w.Header().Set("X-Tanpopo-Overall-Technical-Status", manifest.OverallTechnicalStatus)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

// handleVerifyComplianceEvidencePack serves
// POST /admin/v1/compliance/evidence-packs/verify with a raw bundle
// zip body. Verification is pure computation over the uploaded
// bytes; authorization then binds to the manifest organization.
func (s *Server) handleVerifyComplianceEvidencePack(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil || len(body) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "bundle zip body required", false, nil)
		return
	}
	// Pin the configured witness signer (Security Auditor Medium,
	// PR #97): the embedded-key fallback would let any caller forge
	// a self-signed bundle that verifies PASS. Fail closed when no
	// signer is configured, mirroring the create path.
	_, _, pubKeyB64, signerOK := s.complianceSigner()
	if !signerOK {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "compliance_signer_unavailable", "upstream_error", "compliance bundle signer is not configured", true, nil)
		return
	}
	manifest, report, verr := compliance.VerifyBundle(body, compliance.VerifyOptions{ExpectedPublicKeyB64: pubKeyB64})
	if verr != nil {
		code := "evidence_bundle_invalid"
		msg := "evidence bundle verification failed"
		if strings.Contains(verr.Error(), "signature") || strings.Contains(verr.Error(), "digest mismatch") {
			code = "invalid_evidence_signature"
			msg = "evidence bundle signature or digest verification failed"
		}
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, code, "invalid_request_error", msg, false, nil)
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionAuditReadVerify, rbac.TargetScope{OrgID: manifest.OrgID}) {
		return
	}
	resp := compliancePackVerifyResponseDTO{
		OrgID:                  manifest.OrgID,
		OverallTechnicalStatus: manifest.OverallTechnicalStatus,
		AuditValid:             manifest.AuditValid,
		AuditVerifiedCount:     manifest.AuditVerifiedCount,
		AuditFindingCount:      manifest.AuditFindingCount,
		SignerKeyID:            manifest.SignerKeyID,
		Frameworks:             manifest.Frameworks,
		Anchor:                 manifest.Anchor,
		GeneratedAtMs:          manifest.GeneratedAtMs,
		NonCertificationNotice: manifest.NonCertificationNotice,
	}
	if report != nil {
		resp.AuditVerifiedCount = report.VerifiedCount
		resp.AuditFindingCount = len(report.Findings)
		resp.AuditValid = report.Valid
	}
	writeJSON(w, http.StatusOK, resp)
}
