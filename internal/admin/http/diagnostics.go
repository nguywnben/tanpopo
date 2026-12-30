// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/canary"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
	"gopkg.in/yaml.v3"
)

// TP-IMP-0056 diagnostics surface (FEAT-099/FND-006, FEAT-095/FND-014):
// embedded OpenAPI bundle, hermetic smoke probe, redacted support bundle,
// retention settings, cluster-node maintenance, and the same-origin
// Playground dispatch bridge (FEAT-098). Every failure path uses the
// CanonicalError envelope; owned canonical codes for this unit are
// invalid_request_payload, optimistic_lock_conflict, resource_not_found.

// embeddedOpenAPIJSON is openapi/admin-v1.yaml converted to JSON at slice
// build time and committed beside this file so the binary serves the
// contract with zero external requests (air-gapped SCR-15). A drift test
// (TestEmbeddedOpenAPIJSONMatchesYAML) fails the build if the YAML moves
// without regenerating this bundle.
//
//go:embed openapi-v1.json
var embeddedOpenAPIJSON []byte

var embeddedOpenAPIETag = func() string {
	sum := sha256.Sum256(embeddedOpenAPIJSON)
	return `"sha256:` + hex.EncodeToString(sum[:]) + `"`
}()

// handleGetOpenAPIJSON serves the embedded canonical OpenAPI 3.1 document
// for the offline API Explorer (SCR-15). Authenticated OpsRead only.
func (s *Server) handleGetOpenAPIJSON(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionOpsRead, rbac.TargetScope{}) {
		return
	}
	w.Header().Set("ETag", embeddedOpenAPIETag)
	w.Header().Set("Cache-Control", "no-store")
	if ifNoneMatch := strings.TrimSpace(r.Header.Get("If-None-Match")); ifNoneMatch == embeddedOpenAPIETag || ifNoneMatch == "*" {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(embeddedOpenAPIJSON)
}

type smokeTestRequest struct {
	CheckKind string `json:"check_kind"`
	TargetID  string `json:"target_id"`
}

type smokeCheckResult struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // PASS | FAIL | SKIPPED
	DurationMs int64  `json:"duration_ms"`
	Detail     string `json:"detail,omitempty"`
}

const (
	smokeStatusPass    = "PASS"
	smokeStatusFail    = "FAIL"
	smokeStatusSkipped = "SKIPPED"
)

// handleRunSmokeTest executes hermetic zero-egress subsystem probes
// (DB/RLS ping, snapshot readiness, Vault serving readiness, optional
// Valkey ping, loopback resolver dry-run) plus an optional targeted
// existence check (VIRTUAL_KEY | CONNECTION | ROUTE). The body may be
// empty for a pure subsystem probe; a targeted check requires both
// fields. Overall pass requires every executed check to pass.
func (s *Server) handleRunSmokeTest(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	// Operators run the instance-scoped probe; tenant callers are
	// pinned to their resolved organization (resolveTargetOrgID
	// rejects scope-less tenant requests fail-closed).
	orgID := ""
	if sc.IsOperator {
		if !s.authorize(w, r, sc, rbac.ActionOpsRead, rbac.TargetScope{}) {
			return
		}
	} else {
		resolved, ok := s.resolveTargetOrgID(w, r, sc)
		if !ok {
			return
		}
		orgID = resolved
		if !s.authorize(w, r, sc, rbac.ActionOpsRead, rbac.TargetScope{OrgID: orgID}) {
			return
		}
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading smoke-test request body", false, nil)
		return
	}
	var req smokeTestRequest
	if len(bytes.TrimSpace(rawBody)) > 0 {
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "smoke-test body must be a JSON object", false, nil)
			return
		}
	}
	req.CheckKind = strings.TrimSpace(req.CheckKind)
	req.TargetID = strings.TrimSpace(req.TargetID)
	switch req.CheckKind {
	case "", "VIRTUAL_KEY", "CONNECTION", "ROUTE":
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "check_kind must be one of VIRTUAL_KEY, CONNECTION, ROUTE", false, nil)
		return
	}
	if req.CheckKind != "" && req.TargetID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "target_id is required when check_kind is set", false, nil)
		return
	}
	started := time.Now()
	ctx := r.Context()
	checks := make([]smokeCheckResult, 0, 6)
	// db_rls_ping: operator pool for instance operators, org-scoped RLS
	// transaction for tenant callers. Zero external egress.
	checks = append(checks, s.smokeDBPing(ctx, sc, orgID))
	// snapshot_ready
	checks = append(checks, s.smokeSnapshotReady())
	// vault_ready: serving readiness covers KEK ring load + DEK cache.
	checks = append(checks, s.smokeVaultReady(ctx))
	// valkey_ping: SKIPPED when Valkey is not configured on this node.
	checks = append(checks, s.smokeValkeyPing(ctx))
	// loopback_resolver_dryrun: localhost resolution only, no egress.
	checks = append(checks, s.smokeLoopbackResolver(ctx))
	if req.CheckKind != "" {
		checks = append(checks, s.smokeTargetCheck(ctx, sc, orgID, req.CheckKind, req.TargetID))
	}
	passed := true
	for _, c := range checks {
		if c.Status == smokeStatusFail {
			passed = false
			break
		}
	}
	overall := "PASS"
	if !passed {
		overall = "FAIL"
	}
	result := map[string]any{
		"passed":      passed,
		"overall":     overall,
		"duration_ms": time.Since(started).Milliseconds(),
		"checks":      checks,
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "diagnostics.smoke_test_ran", "smoke_test",
		map[string]any{"passed": passed, "check_kind": req.CheckKind, "check_count": len(checks)}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "smoke-test result could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func timedSmokeCheck(name string, fn func() (string, string)) smokeCheckResult {
	started := time.Now()
	status, detail := fn()
	return smokeCheckResult{Name: name, Status: status, DurationMs: time.Since(started).Milliseconds(), Detail: detail}
}

func (s *Server) smokeDBPing(ctx context.Context, sc *authSessionContext, orgID string) smokeCheckResult {
	return timedSmokeCheck("db_rls_ping", func() (string, string) {
		ping := func(q adminDBQuerier) error {
			var one int
			return q.QueryRowContext(ctx, s.rebind(`SELECT 1`)).Scan(&one)
		}
		var err error
		if sc.IsOperator || orgID == "" {
			err = s.withOperatorReadTx(ctx, ping)
		} else {
			err = s.withOrgReadTx(ctx, orgID, ping)
		}
		if err != nil {
			return smokeStatusFail, "database ping failed"
		}
		return smokeStatusPass, ""
	})
}

func (s *Server) smokeSnapshotReady() smokeCheckResult {
	return timedSmokeCheck("snapshot_ready", func() (string, string) {
		if s.snapshots == nil {
			return smokeStatusSkipped, "snapshot manager unavailable"
		}
		if err := s.snapshots.CheckServingReady(); err != nil {
			return smokeStatusFail, "config snapshot not serving-ready"
		}
		return smokeStatusPass, ""
	})
}

func (s *Server) smokeVaultReady(ctx context.Context) smokeCheckResult {
	return timedSmokeCheck("vault_ready", func() (string, string) {
		if s.vault == nil {
			return smokeStatusSkipped, "vault unavailable"
		}
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := s.vault.CheckServingReady(checkCtx); err != nil {
			return smokeStatusFail, "vault serving readiness failed"
		}
		return smokeStatusPass, "kek ring serving-ready"
	})
}

func (s *Server) smokeValkeyPing(ctx context.Context) smokeCheckResult {
	return timedSmokeCheck("valkey_ping", func() (string, string) {
		if s.valkeyPinger == nil {
			return smokeStatusSkipped, "valkey not configured"
		}
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := s.valkeyPinger(checkCtx); err != nil {
			return smokeStatusFail, "valkey unreachable; local fallback engaged"
		}
		return smokeStatusPass, ""
	})
}

func (s *Server) smokeLoopbackResolver(ctx context.Context) smokeCheckResult {
	return timedSmokeCheck("loopback_resolver_dryrun", func() (string, string) {
		if s.hostResolver == nil {
			return smokeStatusSkipped, "host resolver unavailable"
		}
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		addrs, err := s.hostResolver.LookupNetIP(checkCtx, "ip", "localhost")
		if err != nil || len(addrs) == 0 {
			return smokeStatusFail, "loopback resolution failed"
		}
		return smokeStatusPass, ""
	})
}

func (s *Server) smokeTargetCheck(ctx context.Context, sc *authSessionContext, orgID, kind, targetID string) smokeCheckResult {
	name := "target_" + strings.ToLower(kind)
	return timedSmokeCheck(name, func() (string, string) {
		var table string
		switch kind {
		case "VIRTUAL_KEY":
			table = "virtual_keys"
		case "CONNECTION":
			table = "provider_connections"
		case "ROUTE":
			table = "route_policies"
		}
		found := false
		query := func(q adminDBQuerier) error {
			var one int
			err := q.QueryRowContext(ctx, s.rebind(`SELECT 1 FROM `+table+` WHERE id = ?`), targetID).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err == nil {
				found = true
			}
			return err
		}
		var err error
		if sc.IsOperator && orgID == "" {
			// Operator-wide existence probe without org scoping; the
			// withOperatorReadTx pool carries no tenant predicate, so
			// the id lookup itself is the only signal returned.
			err = s.withOperatorReadTx(ctx, query)
		} else {
			// Tenant-scoped probe: force the org predicate so a foreign
			// or SYSTEM-scoped target reports not-found (AC-099-03).
			scoped := func(q adminDBQuerier) error {
				var one int
				qerr := q.QueryRowContext(ctx, s.rebind(`SELECT 1 FROM `+table+` WHERE id = ? AND org_id = ?`), targetID, orgID).Scan(&one)
				if errors.Is(qerr, sql.ErrNoRows) {
					return nil
				}
				if qerr == nil {
					found = true
				}
				return qerr
			}
			err = s.withOrgReadTx(ctx, orgID, scoped)
		}
		if err != nil {
			return smokeStatusFail, "target lookup failed"
		}
		if !found {
			return smokeStatusFail, "target not found"
		}
		return smokeStatusPass, ""
	})
}

// MaxSupportBundleBytes caps the streamed diagnostic archive (BR-099-02).
const MaxSupportBundleBytes = 25 << 20

type supportBundleMember struct {
	name    string
	payload map[string]any
	body    []byte
}

// handleCreateSupportBundle streams a canary-scanned, secret-redacted
// tar.gz diagnostic archive (OPERATOR only, SCR-15). Every member is
// privacy-redacted and canary-scanned before archiving; a single finding
// aborts the export before any byte reaches the client. The export is
// recorded in audit_events as diagnostics.support_bundle_exported.
func (s *Server) handleCreateSupportBundle(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionSupportBundleExport) {
		return
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading support-bundle request body", false, nil)
		return
	}
	var req struct {
		Since                  string `json:"since"`
		IncludeSystemInternals bool   `json:"include_system_internals"`
	}
	if len(bytes.TrimSpace(rawBody)) > 0 {
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "support-bundle body must be a JSON object", false, nil)
			return
		}
	}
	// include_system_internals is honored only implicitly: this route is
	// OPERATOR-only, so a tenant caller requesting system internals is
	// already denied above with 403 (AC-099-03). No tenant payloads are
	// ever included in the archive.
	ctx := r.Context()
	statusDoc, err := s.fetchClusterStatusDoc(ctx)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading cluster status for support bundle", true, nil)
		return
	}
	retention, _, rerr := s.readRetentionSettings()
	if rerr != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention settings are unreadable", true, nil)
		return
	}
	bundleID, idErr := idgen.New(idgen.PrefixAudit)
	if idErr != nil {
		bundleID = "bundle"
	}
	createdAtMs := s.nowMs()
	buildInfo := map[string]any{
		"version":             s.version,
		"storage_engine":      map[bool]string{true: "postgres", false: "sqlite_wal"}[s.dialect == port.DialectPostgres],
		"offline_mode":        s.offlineMode,
		"multi_org_disabled":  s.multiOrgDisabled,
		"min_dataplane_nodes": s.minDataPlaneNodes,
		"generated_at_ms":     createdAtMs,
		"requested_since":     req.Since,
	}
	redactor := privacy.NewDefaultRedactor()
	scanner := canary.NewScanner()
	rawMembers := []supportBundleMember{
		{name: "cluster-status.json", payload: statusDoc},
		{name: "retention.json", payload: retention},
		{name: "build-info.json", payload: buildInfo},
	}
	members := make([]supportBundleMember, 0, len(rawMembers))
	manifestFiles := make([]map[string]any, 0, len(rawMembers))
	totalBytes := 0
	for _, m := range rawMembers {
		sanitized := redactor.SanitizeMap(m.payload)
		body, merr := json.MarshalIndent(sanitized, "", "  ")
		if merr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding support bundle member", true, nil)
			return
		}
		body = append(body, '\n')
		if cerr := scanner.Check(m.name, body); cerr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "support bundle aborted: canary secret pattern detected", false, nil)
			return
		}
		totalBytes += len(body)
		if totalBytes > MaxSupportBundleBytes {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "support bundle exceeds the 25 MiB size cap", true, nil)
			return
		}
		members = append(members, supportBundleMember{name: m.name, body: body})
		manifestFiles = append(manifestFiles, map[string]any{
			"name":       m.name,
			"bytes":      len(body),
			"redactions": strings.Count(string(body), privacy.RedactedMarker),
		})
	}
	manifest := map[string]any{
		"bundle_id":          bundleID,
		"created_at_ms":      createdAtMs,
		"actor_principal_id": sc.Actor.PrincipalID,
		"files":              manifestFiles,
		"redaction":          "privacy.Redactor default profile; every member canary-scanned pre-archive",
	}
	manifestBody, merr := json.MarshalIndent(manifest, "", "  ")
	if merr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding support bundle manifest", true, nil)
		return
	}
	members = append(members, supportBundleMember{name: "redaction-manifest.jcs.json", body: append(manifestBody, '\n')})

	var archive bytes.Buffer
	gw := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gw)
	for _, m := range members {
		hdr := &tar.Header{Name: m.name, Mode: 0o600, Size: int64(len(m.body)), ModTime: time.UnixMilli(createdAtMs).UTC()}
		if werr := tw.WriteHeader(hdr); werr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed writing support bundle archive", true, nil)
			return
		}
		if _, werr := tw.Write(m.body); werr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed writing support bundle archive", true, nil)
			return
		}
	}
	if cerr := tw.Close(); cerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed finalizing support bundle archive", true, nil)
		return
	}
	if cerr := gw.Close(); cerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed finalizing support bundle archive", true, nil)
		return
	}
	if archive.Len() > MaxSupportBundleBytes {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "support bundle exceeds the 25 MiB size cap", true, nil)
		return
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "diagnostics.support_bundle_exported", bundleID, map[string]any{
		"archive_bytes": archive.Len(),
		"file_count":    len(members),
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "support bundle export could not be recorded", true, nil)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", "attachment; filename=\"tanpopo-support-"+bundleID+".tar.gz\"")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(archive.Bytes())
}

// --- Retention settings (PUT /admin/v1/settings/retention, FND-006) ---

type retentionSettings struct {
	TraceMetadataTTLDays       int64 `json:"trace_metadata_ttl_days" yaml:"trace_metadata_ttl_days"`
	AuditLedgerTTLDays         int64 `json:"audit_ledger_ttl_days" yaml:"audit_ledger_ttl_days"`
	DebugPayloadCaptureEnabled bool  `json:"debug_payload_capture_enabled" yaml:"debug_payload_capture_enabled"`
	DebugPayloadTTLHours       int64 `json:"debug_payload_ttl_hours" yaml:"debug_payload_ttl_hours"`
	Version                    int64 `json:"version" yaml:"version"`
	UpdatedAtMs                int64 `json:"updated_at_ms" yaml:"updated_at_ms"`
}

func defaultRetentionSettings() retentionSettings {
	return retentionSettings{
		TraceMetadataTTLDays:       30,
		AuditLedgerTTLDays:         365,
		DebugPayloadCaptureEnabled: false,
		DebugPayloadTTLHours:       24,
		Version:                    1,
	}
}

func validateRetentionSettings(s retentionSettings) string {
	if s.TraceMetadataTTLDays < 1 || s.TraceMetadataTTLDays > 90 {
		return "trace_metadata_ttl_days must be between 1 and 90"
	}
	if s.AuditLedgerTTLDays < 365 {
		return "audit_ledger_ttl_days must be at least 365 (audit floor)"
	}
	if s.DebugPayloadTTLHours < 1 || s.DebugPayloadTTLHours > 72 {
		return "debug_payload_ttl_hours must be between 1 and 72"
	}
	return ""
}

// retentionConfigPathLocked must be called with s.retentionMu held (read
// or write); the lock serializes file read-modify-write cycles so the
// optimistic-concurrency version cannot be raced within one process.
func (s *Server) loadRetentionDocLocked() (map[string]any, retentionSettings, error) {
	settings := defaultRetentionSettings()
	doc := map[string]any{}
	if strings.TrimSpace(s.configPath) == "" {
		return doc, settings, nil
	}
	raw, err := os.ReadFile(s.configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doc, settings, nil
		}
		return nil, settings, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return doc, settings, nil
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, settings, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	if sub, ok := doc["retention"].(map[string]any); ok {
		parsed, perr := decodeRetentionMap(sub)
		if perr != nil {
			return nil, settings, perr
		}
		settings = parsed
	}
	return doc, settings, nil
}

func decodeRetentionMap(sub map[string]any) (retentionSettings, error) {
	settings := defaultRetentionSettings()
	intField := func(key string, dst *int64) error {
		v, ok := sub[key]
		if !ok || v == nil {
			return nil
		}
		switch n := v.(type) {
		case int:
			*dst = int64(n)
		case int64:
			*dst = n
		case float64:
			*dst = int64(n)
		default:
			return errors.New("retention field " + key + " must be an integer")
		}
		return nil
	}
	if err := intField("trace_metadata_ttl_days", &settings.TraceMetadataTTLDays); err != nil {
		return settings, err
	}
	if err := intField("audit_ledger_ttl_days", &settings.AuditLedgerTTLDays); err != nil {
		return settings, err
	}
	if err := intField("debug_payload_ttl_hours", &settings.DebugPayloadTTLHours); err != nil {
		return settings, err
	}
	if err := intField("version", &settings.Version); err != nil {
		return settings, err
	}
	if err := intField("updated_at_ms", &settings.UpdatedAtMs); err != nil {
		return settings, err
	}
	if v, ok := sub["debug_payload_capture_enabled"].(bool); ok {
		settings.DebugPayloadCaptureEnabled = v
	}
	if settings.Version < 1 {
		settings.Version = 1
	}
	return settings, nil
}

func (s *Server) readRetentionSettings() (map[string]any, int64, error) {
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()
	_, settings, err := s.loadRetentionDocLocked()
	if err != nil {
		return nil, 0, err
	}
	payload := map[string]any{
		"trace_metadata_ttl_days":       settings.TraceMetadataTTLDays,
		"audit_ledger_ttl_days":         settings.AuditLedgerTTLDays,
		"debug_payload_capture_enabled": settings.DebugPayloadCaptureEnabled,
		"debug_payload_ttl_hours":       settings.DebugPayloadTTLHours,
		"version":                       settings.Version,
		"updated_at_ms":                 settings.UpdatedAtMs,
	}
	return payload, settings.Version, nil
}

// handleUpdateRetentionSettings persists instance retention TTL windows
// to the operator config file (ConfigPath) under an optimistic
// If-Match version fence. Absent settings are version 1 (defaults);
// each successful PUT increments the version. Boundaries follow the
// frozen operation: traces 1-90d, audit floor >= 365d, debug TTL <= 72h.
func (s *Server) handleUpdateRetentionSettings(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionRetentionWrite) {
		return
	}
	expectedVersion, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(s.configPath) == "" {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention settings require a configured tanpopo.yaml", true, nil)
		return
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading retention request body", false, nil)
		return
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "retention body must be a JSON object", false, nil)
		return
	}
	for _, field := range []string{"trace_metadata_ttl_days", "audit_ledger_ttl_days", "debug_payload_capture_enabled", "debug_payload_ttl_hours"} {
		if _, present := req[field]; !present {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", field+" is required", false, nil)
			return
		}
	}
	var parsed struct {
		TraceMetadataTTLDays       int64 `json:"trace_metadata_ttl_days"`
		AuditLedgerTTLDays         int64 `json:"audit_ledger_ttl_days"`
		DebugPayloadCaptureEnabled bool  `json:"debug_payload_capture_enabled"`
		DebugPayloadTTLHours       int64 `json:"debug_payload_ttl_hours"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "retention fields have invalid types", false, nil)
		return
	}
	next := retentionSettings{
		TraceMetadataTTLDays:       parsed.TraceMetadataTTLDays,
		AuditLedgerTTLDays:         parsed.AuditLedgerTTLDays,
		DebugPayloadCaptureEnabled: parsed.DebugPayloadCaptureEnabled,
		DebugPayloadTTLHours:       parsed.DebugPayloadTTLHours,
	}
	if msg := validateRetentionSettings(next); msg != "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", msg, false, nil)
		return
	}

	s.retentionMu.Lock()
	_, current, lerr := s.loadRetentionDocLocked()
	if lerr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention settings are unreadable", true, nil)
		return
	}
	if expectedVersion != current.Version {
		payload := map[string]any{
			"trace_metadata_ttl_days":       current.TraceMetadataTTLDays,
			"audit_ledger_ttl_days":         current.AuditLedgerTTLDays,
			"debug_payload_capture_enabled": current.DebugPayloadCaptureEnabled,
			"debug_payload_ttl_hours":       current.DebugPayloadTTLHours,
			"version":                       current.Version,
		}
		s.retentionMu.Unlock()
		writeOptimisticConflict(w, r, current.Version, payload)
		return
	}
	next.Version = current.Version + 1
	next.UpdatedAtMs = s.nowMs()
	// CR Required: edit the YAML node tree in place so unrelated keys,
	// comments, order, and anchors survive the PUT (a map round-trip
	// silently destroys them). Snapshot prior bytes first so an audit
	// failure can restore the exact previous file (SA Medium-2): the
	// response and the persisted state must always agree.
	priorBytes, priorErr := os.ReadFile(s.configPath)
	priorExisted := priorErr == nil
	if priorErr != nil && !errors.Is(priorErr, os.ErrNotExist) {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention settings are unreadable", true, nil)
		return
	}
	encoded, merr := upsertRetentionInYAML(priorBytes, next)
	if merr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding retention settings", true, nil)
		return
	}
	// Hold retentionMu across persist, audit, and any restore (SA Low
	// residual on 117ee0f1): releasing it before the audit lets a
	// concurrent PUT land in between and then lose its update to the
	// restore write.
	werr := writeConfigFileAtomic(s.configPath, encoded)
	if werr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting retention settings", true, nil)
		return
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "settings.retention_updated", "retention_settings", map[string]any{
		"version": next.Version,
	}); err != nil {
		// Restore prior bytes so a reported failure never leaves a
		// committed-but-unrecorded change live.
		if priorExisted {
			_ = writeConfigFileAtomic(s.configPath, priorBytes)
		} else {
			_ = os.Remove(s.configPath)
		}
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "retention update could not be recorded", true, nil)
		return
	}
	s.retentionMu.Unlock()
	w.Header().Set("ETag", FormatETag(next.Version))
	writeJSON(w, http.StatusOK, map[string]any{
		"trace_metadata_ttl_days":       next.TraceMetadataTTLDays,
		"audit_ledger_ttl_days":         next.AuditLedgerTTLDays,
		"debug_payload_capture_enabled": next.DebugPayloadCaptureEnabled,
		"debug_payload_ttl_hours":       next.DebugPayloadTTLHours,
		"version":                       next.Version,
		"updated_at_ms":                 next.UpdatedAtMs,
	})
}

// upsertRetentionInYAML edits only the retention mapping inside the
// existing YAML document node tree, preserving comments, key order,
// anchors, and every unrelated key byte-for-byte at the node level.
func upsertRetentionInYAML(prior []byte, next retentionSettings) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(prior)) > 0 {
		if err := yaml.Unmarshal(prior, &doc); err != nil {
			return nil, err
		}
	}
	var root *yaml.Node
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		root = doc.Content[0]
	}
	if root == nil {
		doc = yaml.Node{Kind: yaml.DocumentNode}
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc.Content = []*yaml.Node{root}
	}
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("config root is not a mapping")
	}
	retention := findYAMLMappingValue(root, "retention")
	if retention == nil {
		retention = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "retention"},
			retention)
	}
	if retention.Kind != yaml.MappingNode {
		retention.Kind = yaml.MappingNode
		retention.Tag = "!!map"
		retention.Value = ""
		retention.Content = nil
	}
	setYAMLMappingValue(retention, "trace_metadata_ttl_days", next.TraceMetadataTTLDays)
	setYAMLMappingValue(retention, "audit_ledger_ttl_days", next.AuditLedgerTTLDays)
	setYAMLMappingValue(retention, "debug_payload_capture_enabled", next.DebugPayloadCaptureEnabled)
	setYAMLMappingValue(retention, "debug_payload_ttl_hours", next.DebugPayloadTTLHours)
	setYAMLMappingValue(retention, "version", next.Version)
	setYAMLMappingValue(retention, "updated_at_ms", next.UpdatedAtMs)
	return yaml.Marshal(&doc)
}

func findYAMLMappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setYAMLMappingValue(m *yaml.Node, key string, value any) {
	var valueNode yaml.Node
	_ = valueNode.Encode(value)
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			valueNode.HeadComment = m.Content[i+1].HeadComment
			valueNode.LineComment = m.Content[i+1].LineComment
			m.Content[i+1] = &valueNode
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&valueNode)
}

func writeConfigFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tanpopo-config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	// Sync the directory so the rename itself is durable. Directory
	// fsync is unsupported on Windows (Sync errors there); the rename
	// itself is still atomic on that platform.
	if runtime.GOOS == "windows" {
		return nil
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = dirFile.Close() }()
	return dirFile.Sync()
}

// --- Cluster-node maintenance (POST /admin/v1/ops/cluster-nodes/{nodeId}/maintenance) ---

var errMaintenanceAudit = errors.New("maintenance audit append failed")

type clusterNodeMaintenanceRequest struct {
	Draining               *bool `json:"draining"`
	ForceMaintenanceOutage bool  `json:"force_maintenance_outage"`
}

// handleSetClusterNodeMaintenance toggles LC-21 MAINTENANCE_DRAINING for
// one cluster node. Draining the last live Data Plane node requires the
// explicit force flag (409 quorum_would_drop_to_zero otherwise);
// STOPPED_TOMBSTONED is terminal and can never be resurrected here.
func (s *Server) handleSetClusterNodeMaintenance(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsWrite) {
		return
	}
	nodeID := strings.TrimSpace(r.PathValue("nodeId"))
	if nodeID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "nodeId path parameter is required", false, nil)
		return
	}
	var req clusterNodeMaintenanceRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if req.Draining == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "draining is required", false, nil)
		return
	}
	ctx := r.Context()
	nowMs := s.nowMs()
	// SA Medium-2 / CR Required: the maintenance audit row joins the
	// mutation transaction, so response and persisted state can never
	// disagree (a committed change is always recorded, a failed audit
	// rolls the change back).
	txAudit, txAuditOK := s.audit.(port.TxAuditSink)
	if !txAuditOK {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "maintenance change could not be recorded", true, nil)
		return
	}
	var (
		newState    string
		updated     bool
		auditedInTx bool
		nodeErr     error
		conflict    string
		conflictR   any
	)
	appendMaintenanceAuditTx := func(tx *sql.Tx, state string) error {
		metadataJSON, merr := json.Marshal(map[string]any{
			"draining": *req.Draining,
			"state":    state,
			"forced":   req.ForceMaintenanceOutage,
		})
		if merr != nil {
			return merr
		}
		return txAudit.AppendTx(ctx, tx, port.AuditEvent{
			CreatedAtMs: s.nowMs(), ActorKind: "PRINCIPAL",
			ActorID: sc.Actor.PrincipalID, EntryPoint: port.AuditEntryPointAdminAPI,
			RequestID: ptrOrNil(requestIDFromContext(r.Context())),
			EventType: "ops.cluster_node_maintenance", TargetType: "instance_ops", TargetID: nodeID,
			MetadataJSON: string(metadataJSON),
		})
	}
	nodeErr = s.withOperatorTx(ctx, func(tx *sql.Tx) error {
		var role, state string
		var lastHeartbeatMs int64
		err := tx.QueryRowContext(ctx, s.rebind(`SELECT role, state, last_heartbeat_ms FROM cluster_nodes WHERE node_id = ?`), nodeID).Scan(&role, &state, &lastHeartbeatMs)
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		if err != nil {
			return err
		}
		stale := nowMs-lastHeartbeatMs > clusterNodeStaleThresholdMs
		effective := state
		if effective != "STOPPED_TOMBSTONED" && stale {
			effective = "STALE_LOST"
		}
		isDP := role == "all" || role == "data-plane"
		if *req.Draining {
			if effective == "STOPPED_TOMBSTONED" {
				conflict = "cluster_node_tombstoned"
				conflictR = map[string]any{"node_id": nodeID, "state": effective}
				return nil
			}
			if isDP && effective == "READY_SERVING" {
				var count int64
				if s.dialect == port.DialectPostgres {
					// Lock the live DP rows so two concurrent drains of
					// the last two nodes cannot both pass the quorum
					// guard (CR optional race). SQLite serializes writers.
					lockRows, lerr := tx.QueryContext(ctx, s.rebind(`SELECT node_id FROM cluster_nodes WHERE role IN ('all', 'data-plane') AND state = 'READY_SERVING' AND last_heartbeat_ms >= ? ORDER BY node_id FOR UPDATE`), nowMs-clusterNodeStaleThresholdMs)
					if lerr != nil {
						return lerr
					}
					for lockRows.Next() {
						count++
					}
					if cerr := lockRows.Close(); cerr != nil {
						return cerr
					}
					if cerr := lockRows.Err(); cerr != nil {
						return cerr
					}
				} else {
					cerr := tx.QueryRowContext(ctx, s.rebind(`SELECT COUNT(*) FROM cluster_nodes WHERE role IN ('all', 'data-plane') AND state = 'READY_SERVING' AND last_heartbeat_ms >= ?`), nowMs-clusterNodeStaleThresholdMs).Scan(&count)
					if cerr != nil {
						return cerr
					}
				}
				if count-1 == 0 && !req.ForceMaintenanceOutage {
					conflict = "quorum_would_drop_to_zero"
					conflictR = map[string]any{"node_id": nodeID, "live_dp_count": count}
					return nil
				}
			}
			if _, uerr := tx.ExecContext(ctx, s.rebind(`UPDATE cluster_nodes SET state = 'MAINTENANCE_DRAINING' WHERE node_id = ?`), nodeID); uerr != nil {
				return uerr
			}
			if aerr := appendMaintenanceAuditTx(tx, "MAINTENANCE_DRAINING"); aerr != nil {
				return fmt.Errorf("%w: %w", errMaintenanceAudit, aerr)
			}
			auditedInTx = true
			newState = "MAINTENANCE_DRAINING"
			updated = true
			return nil
		}
		// Clearing maintenance: only MAINTENANCE_DRAINING returns to
		// READY_SERVING; tombstoned/stale nodes stay terminal/dead.
		switch effective {
		case "MAINTENANCE_DRAINING":
			if _, uerr := tx.ExecContext(ctx, s.rebind(`UPDATE cluster_nodes SET state = 'READY_SERVING' WHERE node_id = ?`), nodeID); uerr != nil {
				return uerr
			}
			if aerr := appendMaintenanceAuditTx(tx, "READY_SERVING"); aerr != nil {
				return fmt.Errorf("%w: %w", errMaintenanceAudit, aerr)
			}
			auditedInTx = true
			newState = "READY_SERVING"
			updated = true
		case "READY_SERVING", "DEGRADED", "PREFLIGHT", "RECONCILING", "WAN_PARTITIONED_AUTONOMOUS":
			newState = effective
			updated = true
		default:
			conflict = "cluster_node_terminal"
			conflictR = map[string]any{"node_id": nodeID, "state": effective}
		}
		return nil
	})
	if errors.Is(nodeErr, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "cluster node not found", false, nil)
		return
	}
	if errors.Is(nodeErr, errMaintenanceAudit) {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "maintenance change could not be recorded", true, nil)
		return
	}
	if nodeErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating cluster node maintenance state", true, nil)
		return
	}
	if conflict != "" {
		msg := "cluster node state conflict"
		if conflict == "quorum_would_drop_to_zero" {
			msg = "draining this node would drop the Data Plane quorum to zero; pass force_maintenance_outage to override"
		} else if conflict == "cluster_node_tombstoned" {
			msg = "STOPPED_TOMBSTONED nodes are terminal and cannot enter maintenance"
		} else {
			msg = "cluster node in terminal state cannot clear maintenance"
		}
		writeErrorEnvelope(w, r, http.StatusConflict, conflict, "conflict_error", msg, false, conflictR)
		return
	}
	if updated && !auditedInTx {
		// Idempotent clear with no mutation: nothing to roll back, so
		// the standalone audit append is coherent here.
		if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.cluster_node_maintenance", nodeID, map[string]any{
			"draining": *req.Draining,
			"state":    newState,
			"forced":   req.ForceMaintenanceOutage,
		}); err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "maintenance change could not be recorded", true, nil)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "node_id": nodeID, "state": newState})
}

// --- Playground same-origin dispatch bridge (FEAT-098, AC-098-02) ---

type playgroundDispatchRequest struct {
	TargetPath string          `json:"target_path"`
	Method     string          `json:"method"`
	Body       json.RawMessage `json:"body"`
}

// dispatchResponseRecorder streams the Data Plane response through the
// Admin connection: headers and status forward on first write, body
// chunks flush immediately so SSE/streaming prompts stay live.
type dispatchResponseRecorder struct {
	w           http.ResponseWriter
	status      int
	wroteHeader bool
}

func (d *dispatchResponseRecorder) Header() http.Header { return d.w.Header() }

func (d *dispatchResponseRecorder) WriteHeader(status int) {
	if d.wroteHeader {
		return
	}
	d.wroteHeader = true
	d.status = status
	d.w.WriteHeader(status)
}

func (d *dispatchResponseRecorder) Write(p []byte) (int, error) {
	if !d.wroteHeader {
		d.WriteHeader(http.StatusOK)
	}
	n, err := d.w.Write(p)
	d.Flush()
	return n, err
}

// Flush forwards to the underlying writer so Data Plane handlers that
// assert http.Flusher (SSE streaming) behave correctly through the bridge.
func (d *dispatchResponseRecorder) Flush() {
	if f, ok := d.w.(http.Flusher); ok {
		f.Flush()
	}
}

type boundPlaygroundKey struct {
	KeyID string
	OrgID string
	Owner string
}

// resolvePlaygroundDispatchKey binds a presented playground key to the
// caller (SA High-1): the SHA-256 digest must resolve to an ephemeral
// playground row that is active, unrevoked, and unexpired. Tenant
// callers additionally require key org == authorized org and key owner
// == caller principal; operators derive the org from the key.
// ok=false means reject with canonical 403 (no oracle detail leaked).
func (s *Server) resolvePlaygroundDispatchKey(ctx context.Context, secret, principalID string, isOperator bool, authorizedOrg string) (boundPlaygroundKey, bool, error) {
	digest := sha256.Sum256([]byte(secret))
	defer clear(digest[:])
	var bound boundPlaygroundKey
	var state string
	var owner sql.NullString
	var expiresAtMs, revokedAtMs sql.NullInt64
	found := false
	err := s.withOperatorReadTx(ctx, func(q adminDBQuerier) error {
		qerr := q.QueryRowContext(ctx, s.rebind(`
			SELECT id, org_id, owner_principal_id, state, expires_at_ms, revoked_at_ms
			FROM virtual_keys
			WHERE active_key_hash = ? AND is_ephemeral_playground = `+port.BoolExpr(s.dialect, true)), digest[:]).Scan(
			&bound.KeyID, &bound.OrgID, &owner, &state, &expiresAtMs, &revokedAtMs)
		if errors.Is(qerr, sql.ErrNoRows) {
			return nil
		}
		if qerr != nil {
			return qerr
		}
		found = true
		return nil
	})
	if err != nil {
		return boundPlaygroundKey{}, false, err
	}
	if !found {
		return boundPlaygroundKey{}, false, nil
	}
	if owner.Valid {
		bound.Owner = owner.String
	}
	if state != "CREATED_ACTIVE" || revokedAtMs.Valid || !expiresAtMs.Valid || expiresAtMs.Int64 <= s.nowMs() {
		return boundPlaygroundKey{}, false, nil
	}
	if !isOperator {
		if bound.OrgID != authorizedOrg {
			return boundPlaygroundKey{}, false, nil
		}
		// Ownerless keys never bind for tenant callers: session minting
		// always sets an owner, so an empty owner means the key did not
		// come through the product path (SA Low residual on 117ee0f1).
		if bound.Owner != principalID {
			return boundPlaygroundKey{}, false, nil
		}
	}
	return bound, true, nil
}

// handlePlaygroundDispatch invokes the in-process Data Plane handler
// under the authenticated Admin session so Studio Playground on
// --admin-listen needs zero browser CORS (AC-098-02). The ephemeral
// Playground Virtual Key travels in X-Playground-VKey and is presented
// to the Data Plane as its Authorization bearer; only /v1/* targets are
// dispatchable. Cookie-authenticated calls carry full X-CSRF-Token and
// Origin enforcement from the Admin auth layer.
func (s *Server) handlePlaygroundDispatch(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	authorizedOrg := ""
	if sc.IsOperator {
		if !s.authorize(w, r, sc, rbac.ActionPlaygroundCreate, rbac.TargetScope{}) {
			return
		}
	} else {
		resolved, ok := s.resolveTargetOrgID(w, r, sc)
		if !ok {
			return
		}
		authorizedOrg = resolved
		if !s.authorize(w, r, sc, rbac.ActionPlaygroundCreate, rbac.TargetScope{OrgID: resolved}) {
			return
		}
	}
	if s.dataPlaneHandler == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "playground_unavailable", "upstream_error", "Data Plane dispatch is not wired on this node", true, nil)
		return
	}
	vkey := strings.TrimSpace(r.Header.Get("X-Playground-VKey"))
	if vkey == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "X-Playground-VKey header is required", false, nil)
		return
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading dispatch request body", false, nil)
		return
	}
	var req playgroundDispatchRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "dispatch body must be a JSON object with target_path and body", false, nil)
		return
	}
	target := strings.TrimSpace(req.TargetPath)
	parsed, perr := url.Parse(target)
	// TP-IMP-0092 (FEAT-124): multi-dialect Studio Playground targets —
	// /v1/* (chat/responses/messages/embeddings/rerank), /v1beta/*
	// (Gemini top-level), and governed /mcp tool attachment. The
	// ephemeral key + plane/route allowlists still gate every target
	// inside the Data Plane handlers.
	targetAllowed := strings.HasPrefix(parsed.Path, "/v1/") || strings.HasPrefix(parsed.Path, "/v1beta/") || parsed.Path == "/mcp"
	if perr != nil || parsed.Scheme != "" || parsed.Host != "" || !targetAllowed || strings.Contains(parsed.Path, "..") {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "target_path must be a /v1/*, /v1beta/*, or /mcp Data Plane path", false, nil)
		return
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodPost
	}
	if method != http.MethodGet && method != http.MethodPost {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "dispatch method must be GET or POST", false, nil)
		return
	}
	if len(req.Body) == 0 {
		req.Body = json.RawMessage(`{}`)
	}
	if !json.Valid(req.Body) {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "dispatch body must be valid JSON", false, nil)
		return
	}
	// SA High-1: bind the presented key to this caller before any
	// Data Plane invocation. Production, foreign-org, expired, or
	// revoked keys never reach the handler.
	boundKey, keyBound, bindErr := s.resolvePlaygroundDispatchKey(r.Context(), vkey, sc.Actor.PrincipalID, sc.IsOperator, authorizedOrg)
	if bindErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resolving playground key", true, nil)
		return
	}
	if !keyBound {
		writeErrorEnvelope(w, r, http.StatusForbidden, "playground_key_not_bound", "permission_error", "playground key is not an active ephemeral key bound to this caller", false, nil)
		return
	}
	if sc.IsOperator {
		authorizedOrg = boundKey.OrgID
	}
	// SA Low-2: audit every dispatch on the Admin plane (actor, org,
	// target path — never the key secret).
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "playground.dispatch", boundKey.KeyID, map[string]any{
		"org_id":      authorizedOrg,
		"target_path": parsed.Path,
		"method":      method,
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "playground dispatch could not be recorded", true, nil)
		return
	}
	dispatchURL := "http://tanpopo.internal" + parsed.Path
	if parsed.RawQuery != "" {
		dispatchURL += "?" + parsed.RawQuery
	}
	inner, ierr := http.NewRequestWithContext(r.Context(), method, dispatchURL, bytes.NewReader(req.Body))
	if ierr != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed constructing Data Plane dispatch request", false, nil)
		return
	}
	inner.Header.Set("Authorization", "Bearer "+vkey)
	inner.Header.Set("Content-Type", "application/json")
	if accept := strings.TrimSpace(r.Header.Get("Accept")); accept != "" {
		inner.Header.Set("Accept", accept)
	}
	// TP-IMP-0092 ruling (PAND-130): MCP session continuity headers
	// must reach the hub (post-initialize calls are rejected without
	// Mcp-Session-Id).
	for _, header := range []string{"Mcp-Session-Id", "MCP-Protocol-Version"} {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			inner.Header.Set(header, v)
		}
	}
	if reqID := strings.TrimSpace(r.Header.Get(RequestIDHeader)); reqID != "" {
		inner.Header.Set(RequestIDHeader, reqID)
	}
	rec := &dispatchResponseRecorder{w: w}
	defer func() {
		if recovers := recover(); recovers != nil && !rec.wroteHeader {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "Data Plane dispatch failed", true, nil)
		}
	}()
	s.dataPlaneHandler.ServeHTTP(rec, inner)
	if !rec.wroteHeader {
		rec.WriteHeader(http.StatusOK)
	}
}
