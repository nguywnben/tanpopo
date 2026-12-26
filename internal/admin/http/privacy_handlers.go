// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0078 (FEAT-134/135/137, FND-004): cryptographic custody and
// privacy engineering admin surface (DOM-23 core).
//
// Routes (registered in server.go Group P per Tech Lead ruling 01a2af86):
//
//	POST   /admin/v1/debug-capsules/recipient-key          register offline recipient HPKE key
//	POST   /admin/v1/debug-capsules                        seal one failure capsule (admin-triggered capture)
//	GET    /admin/v1/debug-capsules                        capsule metadata list (no ciphertext)
//	POST   /admin/v1/debug-capsules/{capsuleId}/export     ciphertext export (LC-13 EXPORTED_AUDITED)
//	DELETE /admin/v1/debug-capsules/{capsuleId}            shred capsule (410 thereafter)
//	POST   /admin/v1/privacy/subjects/{subjectRef}/erase   GDPR Art. 17 salt-shredding erasure
//	DELETE /admin/v1/privacy/subjects/{subjectRef}         same erasure (spec DELETE spelling)
//	POST   /admin/v1/legal-holds                           propose 5D scoped hold (proposer = actor)
//	GET    /admin/v1/legal-holds                           list matters
//	GET    /admin/v1/legal-holds/{matterId}                load matter
//	POST   /admin/v1/legal-holds/{matterId}/approve        second-principal activation
//	PATCH  /admin/v1/legal-holds/{matterId}                periodic-review renewal (If-Match: state)
//	POST   /admin/v1/legal-holds/{matterId}/release        initiate dual-custody release (202)
//	POST   /admin/v1/legal-holds/{matterId}/release/approve complete release (distinct principal)
//	POST   /admin/v1/legal-holds/{matterId}/archive        seal + WORM-archive one record
//
// Canonical errors owned by this unit: legal_hold_scoped_retention_active
// (409), legal_hold_single_actor_release_forbidden (403),
// debug_capsule_shredded (410). AC-mandated companions:
// capsule_ttl_exceeds_hard_cap (422), four_eyes_approval_required
// (422), compliance_archive_unavailable (503 archive surface).
//
// Recipient-key registration is an in-memory, per-org registry for
// this slice (guardrail-connector precedent in TP-IMP-0077); durable
// registry persistence follows in a sanctioned follow-up. The WORM
// sink resolves from TANPOPO_WORM_DIR (local hash-chain) until the
// serve-level port injection lands.
package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/worm"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
)

// --- service construction (from existing Server wiring) ---

var (
	capsuleRecipientMu sync.Mutex
	capsuleRecipients  = map[string]privacy.RecipientKey{}
	wormSinkOnce       sync.Once
	wormSinkCached     worm.Port
	wormSinkCachedErr  error
)

func (s *Server) wormPort() worm.Port {
	wormSinkOnce.Do(func() {
		dir := os.Getenv("TANPOPO_WORM_DIR")
		if strings.TrimSpace(dir) == "" {
			return
		}
		sink, err := worm.NewLocalHashChainSink(dir)
		if err != nil {
			wormSinkCachedErr = err
			return
		}
		wormSinkCached = sink
	})
	return wormSinkCached
}

func (s *Server) privacyHolds() *privacy.LegalHoldService {
	return &privacy.LegalHoldService{
		DB: s.db, Dialect: s.dialect, Signer: s.witnessSigner,
		Worm: s.wormPort(), NowMs: s.nowMsFn(),
	}
}

func (s *Server) privacySubjects(holds *privacy.LegalHoldService) *privacy.SubjectService {
	return &privacy.SubjectService{
		DB: s.db, Dialect: s.dialect, Vault: s.vault,
		Witness: s.witnessVerifier, WitnessSigner: s.witnessSigner,
		Holds: holds, NowMs: s.nowMsFn(),
	}
}

func (s *Server) privacyRecorder(holds *privacy.LegalHoldService) *privacy.CapsuleRecorder {
	return &privacy.CapsuleRecorder{
		DB: s.db, Dialect: s.dialect, Holds: holds, NowMs: s.nowMsFn(),
		// AC-136-03 ordering (DEV-0077-A): tokenize before scrub/seal.
		Tokenize: func(text string) string {
			tok := guardrail.NewTokenizer(&guardrail.Scanner{})
			defer tok.Close()
			return tok.Tokenize(text)
		},
	}
}

func (s *Server) nowMsFn() func() int64 {
	if s.nowMs != nil {
		return s.nowMs
	}
	return func() int64 { return time.Now().UTC().UnixMilli() }
}

func (s *Server) privacyReady(w http.ResponseWriter, r *http.Request) bool {
	if s.db == nil || s.vault == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "privacy_service_unavailable", "upstream_error", "privacy services are not configured", true, nil)
		return false
	}
	return true
}

func (s *Server) appendPrivacyAudit(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID, eventType, targetType, targetID string, meta map[string]any) bool {
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed minting audit id", true, nil)
		return false
	}
	rawMeta, _ := json.Marshal(meta)
	if err := s.audit.Append(r.Context(), port.AuditEvent{
		ID: audID, CreatedAtMs: s.nowMs(), OrgID: &orgID,
		ActorKind: "PRINCIPAL", ActorID: sc.Actor.PrincipalID,
		EntryPoint: port.AuditEntryPointAdminAPI, EventType: eventType,
		TargetType: targetType, TargetID: targetID,
		MetadataJSON: string(rawMeta),
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording immutable privacy audit", true, nil)
		return false
	}
	return true
}

func writePrivacyError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case privacy.IsLegalHoldScoped(err):
		var scoped *privacy.LegalHoldScopedError
		_ = errors.As(err, &scoped)
		writeErrorEnvelope(w, r, http.StatusConflict, "legal_hold_scoped_retention_active", "legal_hold_error", "record slice is preserved by an active dual-custody legal hold", false, map[string]any{"matter_id": scoped.MatterID})
	case errors.Is(err, privacy.ErrLegalHoldSingleActorForbidden):
		writeErrorEnvelope(w, r, http.StatusForbidden, "legal_hold_single_actor_release_forbidden", "permission_error", "dual-custody transition requires two distinct principals", false, nil)
	case errors.Is(err, privacy.ErrCapsuleShredded):
		writeErrorEnvelope(w, r, http.StatusGone, "debug_capsule_shredded", "privacy_error", "debug capsule ciphertext is permanently destroyed", false, nil)
	case errors.Is(err, privacy.ErrCapsuleTTLExceedsHardCap):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "capsule_ttl_exceeds_hard_cap", "validation_error", err.Error(), false, nil)
	case errors.Is(err, privacy.ErrCapsuleFourEyesRequired):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "four_eyes_approval_required", "validation_error", "four-eyes vault session requires proposer != approver within the session cap", false, nil)
	case errors.Is(err, privacy.ErrSubjectNotFound), errors.Is(err, privacy.ErrCapsuleNotFound), errors.Is(err, privacy.ErrLegalHoldNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "privacy resource not found", false, nil)
	case errors.Is(err, privacy.ErrLegalHoldInvalidInput), errors.Is(err, privacy.ErrCapsuleInvalidInput):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_privacy_request", "validation_error", err.Error(), false, nil)
	case errors.Is(err, privacy.ErrLegalHoldInvalidTransition), errors.Is(err, privacy.ErrCapsuleInvalidTransition):
		writeErrorEnvelope(w, r, http.StatusConflict, "invalid_privacy_transition", "state_error", err.Error(), false, nil)
	case errors.Is(err, worm.ErrComplianceArchiveUnavailable), errors.Is(err, worm.ErrWormSinkUnavailable):
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "compliance_archive_unavailable", "upstream_error", "WORM archive sink unavailable; delivery blocked fail-closed", true, nil)
	case errors.Is(err, privacy.ErrWitnessNotConfigured), errors.Is(err, privacy.ErrHoldsNotConfigured),
		errors.Is(err, privacy.ErrCapsuleRecipientNotConfigured), errors.Is(err, privacy.ErrLegalHoldSignerNotConfigured):
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "privacy_service_unavailable", "upstream_error", "required privacy dependency is not configured", true, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "privacy operation failed", true, nil)
	}
}

func decodePrivacyBody(r *http.Request, out any) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

// --- HPKE capsule recipient registry + capture (FEAT-134) ---

type capsuleRecipientRequest struct {
	KeyID        string `json:"key_id"`
	KEMSuite     string `json:"kem_suite"`
	PublicKeyB64 string `json:"public_key_b64"`
}

func (s *Server) handleRegisterCapsuleRecipientKey(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	var req capsuleRecipientRequest
	if !decodePrivacyBody(r, &req) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "recipient-key body must be a JSON object", false, nil)
		return
	}
	if strings.TrimSpace(req.KeyID) == "" {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_privacy_request", "validation_error", "key_id is required", false, nil)
		return
	}
	if _, err := vault.ParseRecipientPublicKey(req.KEMSuite, req.PublicKeyB64); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_privacy_request", "validation_error", "recipient public key rejected for suite", false, nil)
		return
	}
	capsuleRecipientMu.Lock()
	prevKeyID := ""
	if prev, ok := capsuleRecipients[orgID]; ok {
		prevKeyID = prev.KeyID
	}
	capsuleRecipients[orgID] = privacy.RecipientKey{KeyID: req.KeyID, KEMSuite: req.KEMSuite, PubKeyB64: req.PublicKeyB64}
	capsuleRecipientMu.Unlock()
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.capsule_recipient_key_registered", "hpke_recipient_key", req.KeyID, map[string]any{"kem_suite": req.KEMSuite, "superseded_key_id": prevKeyID}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"key_id": req.KeyID, "kem_suite": req.KEMSuite, "org_id": orgID})
}

func capsuleRecipientFor(orgID string) (privacy.RecipientKey, bool) {
	capsuleRecipientMu.Lock()
	defer capsuleRecipientMu.Unlock()
	key, ok := capsuleRecipients[orgID]
	return key, ok
}

type capsuleCaptureRequest struct {
	ProjectID        string `json:"project_id"`
	RequestID        string `json:"request_id"`
	SubjectPseudonym string `json:"subject_pseudonym,omitempty"`
	PayloadJSON      string `json:"payload_json"`
	CapsuleTTLHours  int    `json:"capsule_ttl_hours"`
	CustodyMode      string `json:"custody_mode,omitempty"`
	ProposerID       string `json:"proposer_principal_id,omitempty"`
	ApproverID       string `json:"approver_principal_id,omitempty"`
}

func capsuleDTO(c privacy.Capsule) map[string]any {
	return map[string]any{
		"id": c.ID, "org_id": c.OrgID, "project_id": c.ProjectID,
		"request_id": c.RequestID, "subject_pseudonym": c.SubjectPseudonym,
		"custody_mode": c.CustodyMode, "kem_suite": c.KEMSuite,
		"recipient_key_id": c.RecipientKeyID, "state": c.State,
		"created_at_ms": c.CreatedAtMs, "expires_at_ms": c.ExpiresAtMs,
		// BRULE-035 honest threat-model disclosure.
		"threat_model_note": "capsules protect data at rest against DB/backup/KEK compromise, never against active host-RAM compromise at capture time",
	}
}

func (s *Server) handleCaptureDebugCapsule(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	var req capsuleCaptureRequest
	if !decodePrivacyBody(r, &req) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "capture body must be a JSON object", false, nil)
		return
	}
	recipient, registered := capsuleRecipientFor(orgID)
	if !registered {
		writePrivacyError(w, r, privacy.ErrCapsuleRecipientNotConfigured)
		return
	}
	holds := s.privacyHolds()
	recorder := s.privacyRecorder(holds)
	cap, err := recorder.Capture(r.Context(), recipient, privacy.CaptureInput{
		OrgID: orgID, ProjectID: req.ProjectID, RequestID: req.RequestID,
		SubjectPseudonym: req.SubjectPseudonym, Payload: []byte(req.PayloadJSON),
		TTLHours: req.CapsuleTTLHours, CustodyMode: req.CustodyMode,
		ProposerID: req.ProposerID, ApproverID: req.ApproverID,
	})
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.capsule_sealed", "hpke_debug_capsule", cap.ID, map[string]any{
		"project_id": cap.ProjectID, "request_id": cap.RequestID, "kem_suite": cap.KEMSuite, "state": cap.State,
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, capsuleDTO(cap))
}

func (s *Server) handleListDebugCapsules(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	recorder := s.privacyRecorder(s.privacyHolds())
	caps, err := recorder.List(r.Context(), orgID, r.URL.Query().Get("project_id"), 50)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	// DEV-0078-C condition: capsule read/export audit logging.
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.capsule_list_read", "hpke_debug_capsule", "", map[string]any{
		"project_id": r.URL.Query().Get("project_id"), "count": len(caps),
	}) {
		return
	}
	out := make([]map[string]any, 0, len(caps))
	for _, c := range caps {
		out = append(out, capsuleDTO(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"capsules": out})
}

func (s *Server) handleExportDebugCapsule(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	capsuleID := strings.TrimSpace(r.PathValue("capsuleId"))
	if projectID == "" || capsuleID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "project_id query and capsuleId path are required", false, nil)
		return
	}
	recorder := s.privacyRecorder(s.privacyHolds())
	exported, err := recorder.Export(r.Context(), orgID, projectID, capsuleID)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	// LC-13: every fetch is audit-logged (AC-134-01).
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.capsule_exported", "hpke_debug_capsule", capsuleID, map[string]any{
		"project_id": projectID, "kem_suite": exported.KEMSuite, "state": exported.State,
	}) {
		return
	}
	resp := capsuleDTO(exported.Capsule)
	resp["hpke_enc_b64"] = exported.EncBlobB64
	resp["sealed_payload_b64"] = exported.SealedB64
	resp["recovery"] = "offline recipient private key only (tanpopo debug decrypt-capsule parity); gateway holds no private key"
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleShredDebugCapsule(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	capsuleID := strings.TrimSpace(r.PathValue("capsuleId"))
	if projectID == "" || capsuleID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "project_id query and capsuleId path are required", false, nil)
		return
	}
	recorder := s.privacyRecorder(s.privacyHolds())
	if err := recorder.Shred(r.Context(), orgID, projectID, capsuleID); err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.capsule_shredded", "hpke_debug_capsule", capsuleID, map[string]any{"project_id": projectID}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": capsuleID, "state": privacy.CapsuleStateShredded})
}

// --- GDPR subject erasure (FEAT-135) ---

func (s *Server) handleErasePrivacySubject(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	subjectRef := strings.TrimSpace(r.PathValue("subjectRef"))
	if subjectRef == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "subjectRef path is required", false, nil)
		return
	}
	subjects := s.privacySubjects(s.privacyHolds())
	result, err := subjects.EraseSubject(r.Context(), orgID, subjectRef)
	if err != nil && !privacy.IsLegalHoldScoped(err) {
		writePrivacyError(w, r, err)
		return
	}
	erased := make([]map[string]any, 0, len(result.Erased))
	for _, e := range result.Erased {
		erased = append(erased, map[string]any{
			"org_id": e.OrgID, "project_id": e.ProjectID, "subject_pseudonym": e.Pseudonym,
			"receipt": e.Receipt,
		})
	}
	deferred := make([]map[string]any, 0, len(result.Deferred))
	for _, d := range result.Deferred {
		deferred = append(deferred, map[string]any{
			"org_id": d.OrgID, "project_id": d.ProjectID,
			"subject_pseudonym": d.Pseudonym, "matter_id": d.MatterID,
		})
	}
	body := map[string]any{
		"erased": erased, "deferred": deferred, "elapsed_ms": result.ElapsedMs,
	}
	// SA M1: never persist the caller-supplied (possibly canonical/raw)
	// subjectRef in immutable audit; audit resolved pseudonyms only.
	resolvedPseudonyms := make([]string, 0, len(result.Erased)+len(result.Deferred))
	for _, e := range result.Erased {
		resolvedPseudonyms = append(resolvedPseudonyms, e.Pseudonym)
	}
	for _, d := range result.Deferred {
		resolvedPseudonyms = append(resolvedPseudonyms, d.Pseudonym)
	}
	auditTarget := ""
	if len(resolvedPseudonyms) > 0 {
		auditTarget = resolvedPseudonyms[0]
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.subject_erasure", "subject_pseudonym", auditTarget, map[string]any{
		"erased_projects": len(result.Erased), "deferred_projects": len(result.Deferred),
		"subject_pseudonyms": resolvedPseudonyms,
	}) {
		return
	}
	if err != nil {
		// All slices held: canonical 409 citing the blocking matter.
		body["matter_id"] = result.AllDeferredMatterID
		writeErrorEnvelope(w, r, http.StatusConflict, "legal_hold_scoped_retention_active", "legal_hold_error", "subject erasure deferred: record slices are preserved by an active dual-custody legal hold", false, body)
		return
	}
	status := http.StatusOK
	if len(result.Deferred) > 0 {
		status = http.StatusMultiStatus
	}
	writeJSON(w, status, body)
}

// --- Legal holds (FEAT-137) ---

type legalHoldCreateRequest struct {
	MatterExternalRef      string   `json:"matter_external_ref"`
	LegalCitationNote      string   `json:"legal_citation_note"`
	CustodianPseudonyms    []string `json:"custodian_pseudonyms"`
	ScopedProjectIDs       []string `json:"scoped_project_ids"`
	ScopedRecordClasses    []string `json:"scoped_record_classes"`
	WindowFromMs           int64    `json:"window_from_ms"`
	WindowToMs             int64    `json:"window_to_ms"`
	PeriodicReviewDueAtMs  int64    `json:"periodic_review_due_at_ms"`
	EnforcementMode        string   `json:"enforcement_mode"`
	WormBackendMode        string   `json:"worm_backend_mode"`
	KEMSuite               string   `json:"hpke_kem_suite"`
	MatterHPKEPublicKeyB64 string   `json:"matter_hpke_public_key_b64"`
	MatterHPKEKeyID        string   `json:"matter_hpke_key_id"`
}

func legalHoldDTO(m privacy.Matter) map[string]any {
	custodians := make([]map[string]any, 0, len(m.Custodians))
	for _, c := range m.Custodians {
		custodians = append(custodians, map[string]any{"project_id": c.ProjectID, "custodian_pseudonym": c.Pseudonym})
	}
	return map[string]any{
		"id": m.ID, "org_id": m.OrgID,
		"matter_external_ref":   m.Scope.MatterExternalRef,
		"legal_citation_note":   m.Scope.LegalCitationNote,
		"custodian_pseudonyms":  m.Scope.CustodianPseudonyms,
		"scoped_project_ids":    m.Scope.ScopedProjectIDs,
		"scoped_record_classes": m.Scope.ScopedRecordClasses,
		"window_from_ms":        m.Scope.WindowFromMs, "window_to_ms": m.Scope.WindowToMs,
		"periodic_review_due_at_ms": m.Scope.PeriodicReviewDueAtMs,
		"enforcement_mode":          m.Scope.EnforcementMode,
		"worm_backend_mode":         m.Scope.WormBackendMode,
		"hpke_kem_suite":            m.Scope.KEMSuite,
		"matter_hpke_key_id":        m.Scope.MatterHPKEKeyID,
		"scope_jcs_sha256":          m.ScopeJCSSHA256,
		"proposer_principal_id":     m.ProposerID,
		"approver_principal_id":     m.ApproverID,
		"release_proposer_id":       m.ReleaseProposerID,
		"release_approver_id":       m.ReleaseApproverID,
		"state":                     m.State,
		"created_at_ms":             m.CreatedAtMs, "activated_at_ms": m.ActivatedAtMs, "released_at_ms": m.ReleasedAtMs,
		"custodians":        custodians,
		"dual_custody_note": "placement and release require two distinct principals; single-actor release is forbidden",
	}
}

func (s *Server) handleCreateLegalHold(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	var req legalHoldCreateRequest
	if !decodePrivacyBody(r, &req) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "legal hold body must be a JSON object", false, nil)
		return
	}
	holds := s.privacyHolds()
	matter, err := holds.Create(r.Context(), orgID, sc.Actor.PrincipalID, privacy.HoldScope{
		MatterExternalRef: req.MatterExternalRef, LegalCitationNote: req.LegalCitationNote,
		CustodianPseudonyms: req.CustodianPseudonyms, ScopedProjectIDs: req.ScopedProjectIDs,
		ScopedRecordClasses: req.ScopedRecordClasses, WindowFromMs: req.WindowFromMs,
		WindowToMs: req.WindowToMs, PeriodicReviewDueAtMs: req.PeriodicReviewDueAtMs,
		EnforcementMode: req.EnforcementMode, WormBackendMode: req.WormBackendMode,
		KEMSuite: req.KEMSuite, MatterHPKEPublicKeyB64: req.MatterHPKEPublicKeyB64,
		MatterHPKEKeyID: req.MatterHPKEKeyID,
	})
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.legal_hold_proposed", "legal_hold_matter", matter.ID, map[string]any{
		"matter_external_ref": matter.Scope.MatterExternalRef, "state": matter.State,
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, legalHoldDTO(matter))
}

func (s *Server) handleListLegalHolds(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	matters, err := s.privacyHolds().List(r.Context(), orgID, 50)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(matters))
	for _, m := range matters {
		out = append(out, legalHoldDTO(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"legal_holds": out})
}

func (s *Server) handleGetLegalHold(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	matter, err := s.privacyHolds().Load(r.Context(), orgID, strings.TrimSpace(r.PathValue("matterId")))
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, legalHoldDTO(matter))
}

// requireIfMatchState enforces optimistic-concurrency on state
// transitions: If-Match must equal the expected current state.
func requireIfMatchState(w http.ResponseWriter, r *http.Request, expected string) bool {
	got := strings.TrimSpace(r.Header.Get("If-Match"))
	if got == "" {
		writeErrorEnvelope(w, r, http.StatusPreconditionRequired, "if_match_required", "validation_error", "If-Match header is required", false, nil)
		return false
	}
	if got != expected {
		writeErrorEnvelope(w, r, http.StatusConflict, "version_conflict", "state_error", "If-Match does not match current state "+expected, false, map[string]any{"state": expected})
		return false
	}
	return true
}

func (s *Server) handleApproveLegalHold(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !requireIfMatchState(w, r, privacy.HoldStateProposed) {
		return
	}
	matter, err := s.privacyHolds().Approve(r.Context(), orgID, strings.TrimSpace(r.PathValue("matterId")), sc.Actor.PrincipalID)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.legal_hold_approved", "legal_hold_matter", matter.ID, map[string]any{"state": matter.State}) {
		return
	}
	writeJSON(w, http.StatusOK, legalHoldDTO(matter))
}

func (s *Server) handleInitiateLegalHoldRelease(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	holds := s.privacyHolds()
	current, err := holds.Load(r.Context(), orgID, strings.TrimSpace(r.PathValue("matterId")))
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !requireIfMatchState(w, r, current.State) {
		return
	}
	matter, err := holds.InitiateRelease(r.Context(), orgID, matterIDPath(r), sc.Actor.PrincipalID)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.legal_hold_release_initiated", "legal_hold_matter", matter.ID, map[string]any{"state": matter.State}) {
		return
	}
	// 202 per LC-12: first custodian initiated; hold remains enforced.
	writeJSON(w, http.StatusAccepted, legalHoldDTO(matter))
}

func matterIDPath(r *http.Request) string { return strings.TrimSpace(r.PathValue("matterId")) }

func (s *Server) handleApproveLegalHoldRelease(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !requireIfMatchState(w, r, privacy.HoldStateReleasePend) {
		return
	}
	matter, err := s.privacyHolds().ApproveRelease(r.Context(), orgID, matterIDPath(r), sc.Actor.PrincipalID)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.legal_hold_released", "legal_hold_matter", matter.ID, map[string]any{"state": matter.State}) {
		return
	}
	writeJSON(w, http.StatusOK, legalHoldDTO(matter))
}

func (s *Server) handleRenewLegalHoldReview(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !requireIfMatchState(w, r, privacy.HoldStateReviewDue) {
		return
	}
	var req struct {
		PeriodicReviewDueAtMs int64 `json:"periodic_review_due_at_ms"`
	}
	if !decodePrivacyBody(r, &req) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "renew body must be a JSON object", false, nil)
		return
	}
	matter, err := s.privacyHolds().RenewReview(r.Context(), orgID, matterIDPath(r), sc.Actor.PrincipalID, req.PeriodicReviewDueAtMs)
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.legal_hold_review_renewed", "legal_hold_matter", matter.ID, map[string]any{"state": matter.State}) {
		return
	}
	writeJSON(w, http.StatusOK, legalHoldDTO(matter))
}

func (s *Server) handleArchiveLegalHoldRecord(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	if !s.privacyReady(w, r) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	var req struct {
		Record string `json:"record"`
	}
	if !decodePrivacyBody(r, &req) || strings.TrimSpace(req.Record) == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "archive body requires a non-empty record", false, nil)
		return
	}
	holds := s.privacyHolds()
	if holds.Worm == nil {
		writePrivacyError(w, r, worm.ErrWormSinkUnavailable)
		return
	}
	receipt, err := holds.ArchiveRecord(r.Context(), orgID, matterIDPath(r), []byte(req.Record))
	if err != nil {
		writePrivacyError(w, r, err)
		return
	}
	if !s.appendPrivacyAudit(w, r, sc, orgID, "privacy.legal_hold_record_archived", "legal_hold_matter", matterIDPath(r), map[string]any{
		"seq": receipt.Seq, "manifest_sha256": receipt.ManifestSHA256, "storage_uri": receipt.StorageURI,
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"org_id": receipt.OrgID, "matter_id": receipt.MatterID, "seq": receipt.Seq,
		"manifest_sha256": receipt.ManifestSHA256, "prev_manifest_sha256": receipt.PrevManifestSHA,
		"storage_uri": receipt.StorageURI, "etag": receipt.ETag, "kem_suite": receipt.KEMSuite,
	})
}
