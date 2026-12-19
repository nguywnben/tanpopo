// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0061 blind two-phase connection probing (DOM-02 Part 1).
//
// Phase 1 ("reachability") validates endpoint structure, SSRF/DNS safety and
// credential-binding presence with zero secret material: no broker unsealing
// and no runtime probe execution occur, so nothing can echo a secret.
// Phase 2 (the default full probe in connections.go) binds credentials
// through the BlindHostCredentialBroker and transitions DRAFT connections to
// ACTIVE on success. Both phases return HTTP 200 verdicts; a failed verdict
// carries a canonical failure_code the console renders as a localized danger
// Banner (PG-013) — never a silent success.

const (
	probePhaseReachability = "reachability"
	probePhaseComplete     = "complete"
)

// connectionTestRequest is the optional POST /connections/{id}/test body.
type connectionTestRequest struct {
	Phase string `json:"phase,omitempty"`
}

// decodeConnectionTestPhase reads the optional probe phase. An absent body,
// empty object, or phase="complete" selects the full two-phase probe;
// phase="reachability" selects phase 1 only.
func decodeConnectionTestPhase(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Body == nil {
		return probePhaseComplete, true
	}
	defer func() { _ = r.Body.Close() }()
	var req connectionTestRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	if err := dec.Decode(&req); err != nil {
		if err == io.EOF {
			return probePhaseComplete, true
		}
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "probe request body must be a JSON object", false, nil)
		return "", false
	}
	phase := strings.TrimSpace(strings.ToLower(req.Phase))
	switch phase {
	case "", probePhaseComplete:
		return probePhaseComplete, true
	case probePhaseReachability:
		return probePhaseReachability, true
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "phase must be reachability or complete", false, nil)
		return "", false
	}
}

// probeFailureCodeCharset is the allowlist every raw upstream failure code
// must satisfy before mapping (M-3): bounded length and a closed character
// set, so arbitrary tenant-controlled code strings can never reach the
// console verdict or audit metadata raw.
const probeFailureCodeMaxLen = 64

func probeFailureCodeWellFormed(code string) bool {
	if code == "" || len(code) > probeFailureCodeMaxLen {
		return false
	}
	for _, r := range code {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == ':' || r == '-':
		default:
			return false
		}
	}
	return true
}

// canonicalProbeFailureCode maps adapter/broker failure codes onto the
// closed canonical probe vocabulary the console localizes via
// providers.probeError.* keys. Unknown or malformed codes collapse to the
// constant UPSTREAM_ERROR (M-3); raw upstream payloads never pass through.
func canonicalProbeFailureCode(raw string) string {
	code := strings.TrimSpace(raw)
	if code == "" {
		return "UPSTREAM_UNREACHABLE"
	}
	if !probeFailureCodeWellFormed(code) {
		return "UPSTREAM_ERROR"
	}
	lower := strings.ToLower(code)
	switch {
	case lower == "mtls_injection_mismatch":
		// Exact-match first (QA note): the tls substring branch below must
		// not collapse the explicit mTLS mismatch reason.
		return "MTLS_CLIENT_CERT_MISMATCH"
	case strings.Contains(lower, "auth") || strings.Contains(lower, "401") || strings.Contains(lower, "403"):
		return "AUTH_INVALID_401"
	case strings.Contains(lower, "rate") || strings.Contains(lower, "429"):
		return "RATE_LIMITED_429"
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline"):
		return "UPSTREAM_TIMEOUT"
	case strings.Contains(lower, "tls") || strings.Contains(lower, "certificate") || strings.Contains(lower, "x509"):
		return "UPSTREAM_TLS_ERROR"
	case strings.Contains(lower, "credential") || strings.Contains(lower, "binding"):
		return "CREDENTIAL_BINDING_MISSING"
	case strings.Contains(lower, "residency"):
		return "RESIDENCY_VIOLATION"
	case strings.Contains(lower, "unreachable") || strings.Contains(lower, "dial") || strings.Contains(lower, "connect"):
		return "UPSTREAM_UNREACHABLE"
	default:
		return "UPSTREAM_ERROR"
	}
}

// boundSanitizedMessage applies the same bound to adapter-supplied verdict
// messages (M-3): control characters are stripped and length is capped so
// upstream text reaching the console verdict or audit trails stays bounded.
const probeSanitizedMessageMaxRunes = 256

func boundSanitizedMessage(msg string) string {
	var b strings.Builder
	runes := 0
	for _, r := range msg {
		if runes >= probeSanitizedMessageMaxRunes {
			break
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}

// handleConnectionProbeReachability executes phase 1 of the blind probe. The
// caller has already authenticated, authorized ActionConnectionWrite, loaded
// the connection, and passed endpoint SSRF validation (which performs the
// DNS resolution reachability check). No credential is unsealed here.
func (s *Server) handleConnectionProbeReachability(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID string, cur *catalog.ProviderConnection) {
	switch cur.State {
	case catalog.ConnStateDraft, catalog.ConnStateActive, catalog.ConnStateDegraded, catalog.ConnStateAuthExpired, catalog.ConnStateSuspendedAdmin:
	default:
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_state_transition", "invalid_request_error", "cannot probe connection in state "+cur.State, false, nil)
		return
	}

	resp := connectionTestResponseDTO{
		Valid:            true,
		Phase:            probePhaseReachability,
		DetectedModelIDs: []string{},
	}
	if cur.AuthMode != catalog.AuthModeNone && len(cur.SecretBindings) == 0 && (cur.CredentialID == nil || strings.TrimSpace(*cur.CredentialID) == "") {
		resp.Valid = false
		code := canonicalProbeFailureCode("credential_binding_missing")
		resp.FailureCode = &code
		msg := "connection has no bound credential for its auth_mode"
		resp.SanitizedMessage = &msg
	}

	if audID, aerr := idgen.New(idgen.PrefixAudit); aerr == nil && s.audit != nil {
		rawMeta, _ := json.Marshal(map[string]any{
			"valid":        resp.Valid,
			"phase":        probePhaseReachability,
			"failure_code": resp.FailureCode,
		})
		_ = s.audit.Append(r.Context(), port.AuditEvent{
			ID:           audID,
			CreatedAtMs:  s.nowMs(),
			OrgID:        &orgID,
			ActorKind:    "PRINCIPAL",
			ActorID:      sc.Actor.PrincipalID,
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "provider_connection.tested",
			TargetType:   "provider_connection",
			TargetID:     cur.ID,
			RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
			MetadataJSON: string(rawMeta),
		})
	}

	writeJSON(w, http.StatusOK, resp)
}
