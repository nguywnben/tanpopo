// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0077 (FEAT-054..057/136, FND-004): pre-egress guardrail admin
// surface.
//
// Routes (registration in server.go pending Tech Lead path ruling):
//
//	GET  /admin/v1/guardrails/templates
//	POST /admin/v1/guardrails/test                       (zero-persistence dry-run)
//	POST /admin/v1/guardrails/classification/validate    (stateless posture check)
//	GET|POST /admin/v1/guardrails/connectors
//	PATCH|DELETE /admin/v1/guardrails/connectors/{connectorId}
//	POST /admin/v1/guardrails/connectors/{connectorId}/probe
//	GET  /admin/v1/security/incidents                    (redacted metadata only)
//
// Reads are instance-operator gated with ActionOpsRead; writes with
// ActionPolicyInstanceWrite (guardrail configuration is policy).
// Connector declarations live in the in-memory registry below for
// this slice; durable configuration-file persistence follows the
// retention-settings pattern in a sanctioned follow-up.
package http

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/guardrail"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// provisionConnectorInstance registers a live SSRF-guarded HTTP
// connector instance for an enabled declaration (ruling item 3).
// Failures leave the declaration fail-closed at the pipeline.
func provisionConnectorInstance(cfg guardrail.ConnectorConfig) {
	if cfg.Kind.IsSidecar() || cfg.Endpoint == "" {
		return
	}
	guardrail.DefaultRegistry.ProvisionHTTPConnectors(func(c guardrail.ConnectorConfig) (guardrail.HTTPDoer, error) {
		if c.ID != cfg.ID {
			return nil, nil
		}
		endpoint, perr := url.Parse(c.Endpoint)
		if perr != nil || endpoint.Host == "" {
			return nil, perr
		}
		return egress.NewGuardedHTTPClient(egress.ClientConfig{
			Policy:                   egress.Policy{AllowedHosts: []string{endpoint.Hostname()}, RequireTLS: endpoint.Scheme == "https"},
			Timeout:                  20 * time.Second,
			MaxRedirects:             -1,
			DenyCrossOriginRedirects: true,
			Resolver:                 egress.NewStdHostResolver(),
		})
	})
}

// --- Templates (FEAT-055 presets) ---

var guardrailTemplates = []map[string]any{
	{"id": "secrets", "class": "SECRET_LEAK_PREVENTION", "categories": []string{"secret_pem_private_key", "secret_aws_access_key", "secret_github_token", "secret_slack_token", "secret_api_key"}, "default_mode": "FAIL_CLOSED"},
	{"id": "pii", "class": "PII_REDACTION", "categories": []string{"pii_payment_card_luhn", "pii_iban", "pii_ssn", "pii_email", "pii_phone"}, "default_mode": "FAIL_CLOSED"},
	{"id": "glassworm", "class": "CONFIDENTIALITY_BLOCKING", "categories": []string{"glassworm_unicode_tags", "unicode_bidi_controls"}, "default_mode": "FAIL_CLOSED"},
}

func (s *Server) handleListGuardrailTemplates(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": guardrailTemplates})
}

// --- Dry-run tester (BR-054-03: zero persistence, redacted findings) ---

type guardrailTestRequest struct {
	Text        string `json:"text"`
	Stage       string `json:"stage,omitempty"` // ""|input|mcp_tool_result
	Tokenize    bool   `json:"tokenize,omitempty"`
	CustomRules []struct {
		Name    string `json:"name"`
		Pattern string `json:"pattern"`
	} `json:"custom_rules,omitempty"`
}

func (s *Server) handleGuardrailTest(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading guardrail test body", false, nil)
		return
	}
	var req guardrailTestRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "guardrail test body must be a JSON object", false, nil)
		return
	}
	scanner := &guardrail.Scanner{}
	for _, cr := range req.CustomRules {
		rule, berr := guardrail.CompileCustomRule(cr.Name, cr.Pattern)
		if berr != nil {
			writeErrorEnvelope(w, r, berr.Status, berr.Code, "invalid_request_error", "custom guardrail rule is not valid linear-time RE2", false, nil)
			return
		}
		scanner.Custom = append(scanner.Custom, rule)
	}
	var findings []guardrail.Finding
	if req.Stage == "mcp_tool_result" {
		findings = guardrail.ScanToolOutput(req.Text, scanner)
	} else {
		findings = scanner.Scan(req.Text)
	}
	block := guardrail.BlockForFindings(findings)
	resp := map[string]any{
		"blocked":  block != nil,
		"stage":    req.Stage,
		"findings": findingDTOs(findings),
	}
	if block != nil {
		resp["code"] = block.Code
		resp["status"] = block.Status
		resp["dlp_code"] = guardrail.DLPCode
	}
	if req.Tokenize {
		tok := guardrail.NewTokenizer(scanner)
		resp["tokenized_text"] = tok.Tokenize(req.Text)
		tok.Close()
	}
	writeJSON(w, http.StatusOK, resp)
}

func findingDTOs(findings []guardrail.Finding) []map[string]any {
	out := make([]map[string]any, 0, len(findings))
	for _, f := range findings {
		out = append(out, map[string]any{
			"category":      string(f.Category),
			"class":         string(f.Class),
			"byte_start":    f.ByteStart,
			"byte_end":      f.ByteEnd,
			"digest_sha256": f.DigestSHA256,
		})
	}
	return out
}

// --- Classification posture validation (stateless) ---

func (s *Server) handleValidateGuardrailClassification(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading classification body", false, nil)
		return
	}
	var req struct {
		Class                   string `json:"class"`
		Mode                    string `json:"mode"`
		Tokenization            string `json:"tokenization,omitempty"`
		AllowVendorHostedMCP    bool   `json:"allow_vendor_hosted_mcp_domains,omitempty"`
		RequireHipaaBAA         bool   `json:"require_hipaa_baa,omitempty"`
		RequireUpstreamZDR      bool   `json:"require_upstream_zdr,omitempty"`
		BlockUnmanagedRemoteMCP bool   `json:"block_unmanaged_remote_mcp,omitempty"`
		AllowlistExemption      bool   `json:"allowlist_exemption,omitempty"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "classification body must be a JSON object", false, nil)
		return
	}
	policy := guardrail.ClassificationPolicy{
		Class:                   guardrail.Classification(req.Class),
		Mode:                    guardrail.Mode(req.Mode),
		Tokenization:            guardrail.TokenizationMode(req.Tokenization),
		AllowVendorHostedMCP:    req.AllowVendorHostedMCP,
		RequireHipaaBAA:         req.RequireHipaaBAA,
		RequireUpstreamZDR:      req.RequireUpstreamZDR,
		BlockUnmanagedRemoteMCP: req.BlockUnmanagedRemoteMCP,
		AllowlistExemption:      req.AllowlistExemption,
	}
	if berr := policy.Validate(); berr != nil {
		writeErrorEnvelope(w, r, berr.Status, berr.Code, "invalid_request_error", "guardrail classification posture rejected", false, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true})
}

// --- Connectors (FEAT-056) ---

// guardrailConnectorMu serializes composite registry operations in
// the handlers below (create check-then-put, update preserve).
var guardrailConnectorMu sync.Mutex

// validateNewConnector enforces AC-056-02 at the API boundary: the
// license flag is org-independent, and jurisdiction bars are
// evaluated against the connector's declared region (the instance
// API has no tenant org region; full org parity runs in
// guardrail.ConnectorConfig.ValidateForOrg).
func validateNewConnector(cfg guardrail.ConnectorConfig) *guardrail.BlockError {
	return cfg.ValidateForOrg(guardrail.OrgRequirements{Region: cfg.Region})
}

type guardrailConnectorDTO struct {
	ID                      string   `json:"id"`
	Kind                    string   `json:"kind"`
	Model                   string   `json:"model,omitempty"`
	Endpoint                string   `json:"endpoint,omitempty"`
	Region                  string   `json:"region,omitempty"`
	MultiRegion             bool     `json:"multi_region,omitempty"`
	BAACovered              bool     `json:"baa_covered,omitempty"`
	UpstreamZDRVerified     bool     `json:"upstream_zdr_verified,omitempty"`
	RestrictedJurisdictions []string `json:"restricted_jurisdictions,omitempty"`
	BarredJurisdictions     []string `json:"barred_jurisdictions,omitempty"`
	LicenseAllowsUse        bool     `json:"license_allows_use"`
	Enabled                 bool     `json:"enabled"`
	References              int      `json:"references,omitempty"`
}

func (d guardrailConnectorDTO) toConfig() guardrail.ConnectorConfig {
	return guardrail.ConnectorConfig{
		ID: d.ID, Kind: guardrail.ConnectorKind(d.Kind), Model: d.Model, Endpoint: d.Endpoint,
		Region: d.Region, MultiRegion: d.MultiRegion, BAACovered: d.BAACovered,
		UpstreamZDRVerified: d.UpstreamZDRVerified, RestrictedJurisdictions: d.RestrictedJurisdictions,
		BarredJurisdictions: d.BarredJurisdictions, LicenseAllowsUse: d.LicenseAllowsUse,
		Enabled: d.Enabled, References: d.References,
	}
}

func connectorDTO(c guardrail.ConnectorConfig) guardrailConnectorDTO {
	return guardrailConnectorDTO{
		ID: c.ID, Kind: string(c.Kind), Model: c.Model, Endpoint: c.Endpoint, Region: c.Region,
		MultiRegion: c.MultiRegion, BAACovered: c.BAACovered, UpstreamZDRVerified: c.UpstreamZDRVerified,
		RestrictedJurisdictions: c.RestrictedJurisdictions, BarredJurisdictions: c.BarredJurisdictions,
		LicenseAllowsUse: c.LicenseAllowsUse, Enabled: c.Enabled, References: c.References,
	}
}

func decodeConnectorDTO(r *http.Request) (guardrailConnectorDTO, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return guardrailConnectorDTO{}, false
	}
	var dto guardrailConnectorDTO
	if json.Unmarshal(raw, &dto) != nil {
		return guardrailConnectorDTO{}, false
	}
	return dto, true
}

func (s *Server) handleListGuardrailConnectors(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	guardrailConnectorMu.Lock()
	items := guardrail.DefaultRegistry.List()
	guardrailConnectorMu.Unlock()
	out := make([]guardrailConnectorDTO, 0, len(items))
	for _, c := range items {
		out = append(out, connectorDTO(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": out})
}

func (s *Server) handleCreateGuardrailConnector(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	dto, decOK := decodeConnectorDTO(r)
	if !decOK || strings.TrimSpace(dto.ID) == "" || strings.TrimSpace(dto.Kind) == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "connector id and kind are required", false, nil)
		return
	}
	guardrailConnectorMu.Lock()
	if _, exists := guardrail.DefaultRegistry.Get(dto.ID); exists {
		guardrailConnectorMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "guardrail connector already exists", false, nil)
		return
	}
	cfg := dto.toConfig()
	cfg.References = 0 // server-derived; never client-controlled (AC-056-03 delete guard)
	if berr := validateNewConnector(cfg); berr != nil {
		guardrailConnectorMu.Unlock()
		writeErrorEnvelope(w, r, berr.Status, berr.Code, "invalid_request_error", "guardrail connector rejected", false, nil)
		return
	}
	guardrail.DefaultRegistry.Put(cfg)
	guardrailConnectorMu.Unlock()
	provisionConnectorInstance(cfg)
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "guardrail.connector_created", dto.ID, map[string]any{"kind": dto.Kind}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "connector creation could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusCreated, connectorDTO(cfg))
}

func (s *Server) handleUpdateGuardrailConnector(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	id := strings.TrimSpace(r.PathValue("connectorId"))
	dto, decOK := decodeConnectorDTO(r)
	if !decOK {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "connector body must be a JSON object", false, nil)
		return
	}
	guardrailConnectorMu.Lock()
	existing, exists := guardrail.DefaultRegistry.Get(id)
	if !exists {
		guardrailConnectorMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "guardrail connector not found", false, nil)
		return
	}
	cfg := dto.toConfig()
	cfg.ID = id
	cfg.References = existing.References // server-derived; never client-controlled
	if cfg.Kind == "" {
		cfg.Kind = existing.Kind
	}
	if berr := validateNewConnector(cfg); berr != nil {
		guardrailConnectorMu.Unlock()
		writeErrorEnvelope(w, r, berr.Status, berr.Code, "invalid_request_error", "guardrail connector rejected", false, nil)
		return
	}
	guardrail.DefaultRegistry.Put(cfg)
	guardrailConnectorMu.Unlock()
	provisionConnectorInstance(cfg)
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "guardrail.connector_updated", id, map[string]any{"kind": string(cfg.Kind)}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "connector update could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, connectorDTO(cfg))
}

func (s *Server) handleDeleteGuardrailConnector(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	id := strings.TrimSpace(r.PathValue("connectorId"))
	guardrailConnectorMu.Lock()
	berr := guardrail.DefaultRegistry.Delete(id)
	guardrailConnectorMu.Unlock()
	if berr != nil {
		writeErrorEnvelope(w, r, berr.Status, berr.Code, "conflict_error", "guardrail connector is still referenced", false, nil)
		return
	}
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "guardrail.connector_deleted", id, map[string]any{}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "connector deletion could not be recorded", true, nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProbeGuardrailConnector runs a blind SSRF-guarded probe. No
// payload or credential is sent; sidecars report offline-reachable.
func (s *Server) handleProbeGuardrailConnector(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionPolicyInstanceWrite) {
		return
	}
	id := strings.TrimSpace(r.PathValue("connectorId"))
	guardrailConnectorMu.Lock()
	cfg, exists := guardrail.DefaultRegistry.Get(id)
	guardrailConnectorMu.Unlock()
	if !exists {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "guardrail connector not found", false, nil)
		return
	}
	resp := map[string]any{"id": id, "kind": string(cfg.Kind)}
	if cfg.Kind.IsSidecar() {
		resp["reachable"] = true
		resp["detail"] = "offline sidecar: no network egress"
	} else {
		if strings.TrimSpace(cfg.Endpoint) == "" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "connector endpoint is required for probe", false, nil)
			return
		}
		res := otel.ProbeCollector(r.Context(), cfg.Endpoint, false, nil, egress.NewStdHostResolver(), 0)
		resp["reachable"] = res.Reachable
		resp["detail"] = res.Detail
		resp["endpoint"] = res.Endpoint
	}
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "guardrail.connector_probed", id, map[string]any{"reachable": resp["reachable"]}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "connector probe could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Security incidents (FEAT-054: redacted metadata only) ---

func (s *Server) handleListSecurityIncidents(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	type incident struct {
		ID          string  `json:"id"`
		OrgID       *string `json:"org_id,omitempty"`
		ActorID     string  `json:"actor_id"`
		EventType   string  `json:"event_type"`
		Code        string  `json:"code"`
		CreatedAtMs int64   `json:"created_at_ms"`
	}
	var rows []incident
	err := s.withOperatorReadTx(r.Context(), func(q adminDBQuerier) error {
		qr, qerr := q.QueryContext(r.Context(), s.rebind(`
			SELECT id, org_id, actor_id, event_type, target_id, created_at_ms
			FROM audit_events
			WHERE event_type IN (?, ?)
			ORDER BY created_at_ms DESC, id DESC
			LIMIT 100`), guardrail.DLPCode, guardrail.CodeRemoteMCPBypass)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = qr.Close() }()
		for qr.Next() {
			var inc incident
			if serr := qr.Scan(&inc.ID, &inc.OrgID, &inc.ActorID, &inc.EventType, &inc.Code, &inc.CreatedAtMs); serr != nil {
				return serr
			}
			rows = append(rows, inc)
		}
		return qr.Err()
	})
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "security incidents are unreadable", true, nil)
		return
	}
	if rows == nil {
		rows = []incident{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"incidents": rows})
}
