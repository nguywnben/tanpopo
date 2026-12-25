// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 (FEAT-050/051/052, PG-008, FND-004/FND-006): telemetry
// retention lifecycle, guarded OTLP collector presets, and warehouse
// sampling settings.
//
// Routes (registered in server.go Group N):
//
//	GET  /admin/v1/settings/retention                    (FND-006 read side)
//	POST /admin/v1/ops/retention/run                     (ttl.Cleaner + partition lifecycle)
//	GET|PUT|DELETE /admin/v1/settings/telemetry-exporters
//	POST /admin/v1/settings/telemetry-exporters/test     (blind SSRF-guarded probe)
//	GET|PUT /admin/v1/settings/telemetry-sampling
//
// Writes are instance-operator gated with ActionRetentionWrite and an
// If-Match version fence, persisted into the operator config file under
// retentionMu with audit-or-restore semantics (TP-IMP-0056 pattern).
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	pgstore "github.com/nguywnben/tanpopo/internal/storage/postgres"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
	"github.com/nguywnben/tanpopo/internal/telemetry/ttl"
	"github.com/nguywnben/tanpopo/internal/telemetry/warehouse"
	"net/http"
)

// --- GET /admin/v1/settings/retention (FND-006) ---

func (s *Server) handleGetRetentionSettings(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	payload, version, err := s.readRetentionSettings()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention settings are unreadable", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(version))
	writeJSON(w, http.StatusOK, payload)
}

// --- POST /admin/v1/ops/retention/run (FEAT-051) ---

type retentionRunRequest struct {
	DryRun bool `json:"dry_run"`
}

// handleRunRetention executes one TTL reaping cycle (and, on PostgreSQL,
// one seal-gated audit partition lifecycle pass) with current retention
// settings. dry_run counts without deleting.
func (s *Server) handleRunRetention(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionRetentionWrite) {
		return
	}
	var req retentionRunRequest
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading retention run body", false, nil)
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "retention run body must be a JSON object", false, nil)
				return
			}
		}
	}
	_, settings, err := s.loadRetentionDocLockedRead()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention settings are unreadable", true, nil)
		return
	}
	days := int(settings.TraceMetadataTTLDays)
	if days < ttl.MinTraceRetentionDays || days > ttl.MaxTraceRetentionDays {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "retention_below_compliance_floor", "invalid_request_error",
			fmt.Sprintf("trace_metadata_ttl_days=%d is outside the TTL reaping bounds %d..%d", days, ttl.MinTraceRetentionDays, ttl.MaxTraceRetentionDays), false, nil)
		return
	}
	cleaner, err := ttl.NewCleaner(ttl.Config{DB: s.db, TraceRetentionDays: days})
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention cleaner unavailable", true, nil)
		return
	}
	// SA L2: record run intent BEFORE any destructive purge so a later
	// partition/audit failure never leaves unrecorded deletions.
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.retention_run_started", "retention_settings", map[string]any{
		"dry_run":              req.DryRun,
		"trace_retention_days": days,
	}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "retention run intent could not be recorded", true, nil)
		return
	}
	ctx := r.Context()
	var sum ttl.PurgeSummary
	if req.DryRun {
		sum, err = cleaner.PurgeDryRun(ctx)
	} else {
		sum, err = cleaner.PurgeOnce(ctx)
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "retention run failed", true, nil)
		return
	}
	payload := map[string]any{
		"dry_run":              req.DryRun,
		"deleted_debug_blobs":  sum.DeletedDebugBlobs,
		"deleted_traces_meta":  sum.DeletedTracesMeta,
		"held_debug_blobs":     sum.HeldDebugBlobs,
		"held_traces_meta":     sum.HeldTracesMeta,
		"trace_retention_days": days,
		"applied_at_ms":        s.nowMs(),
	}
	partitions, perr := s.runPartitionLifecycle(ctx, req.DryRun, int(settings.AuditLedgerTTLDays))
	if perr != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "retention partition lifecycle unavailable", true, nil)
		return
	}
	payload["partitions"] = partitions
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.retention_run", "retention_settings", map[string]any{
		"dry_run":             req.DryRun,
		"deleted_debug_blobs": sum.DeletedDebugBlobs,
		"deleted_traces_meta": sum.DeletedTracesMeta,
		"held_debug_blobs":    sum.HeldDebugBlobs,
		"held_traces_meta":    sum.HeldTracesMeta,
		"partitions":          partitions,
	}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "retention run could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) loadRetentionDocLockedRead() (map[string]any, retentionSettings, error) {
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()
	return s.loadRetentionDocLocked()
}

// runPartitionLifecycle executes one seal-gated audit partition pass.
// Returns nil (JSON null) on SQLite where monthly partitions do not exist.
func (s *Server) runPartitionLifecycle(ctx context.Context, dryRun bool, auditDays int) (any, error) {
	lc := s.retentionLifecycle
	if lc == nil {
		provider, ok := s.storage.(interface {
			Partitions() *pgstore.PartitionManager
		})
		if !ok {
			return nil, nil
		}
		pm := provider.Partitions()
		if pm == nil {
			return nil, nil
		}
		built, err := ttl.NewPartitionLifecycle(ttl.PartitionLifecycleConfig{
			DB: s.db, Partitions: pm, AuditRetentionDays: auditDays,
		})
		if err != nil {
			// CR optional (SA-adjacent): construction failure must surface
			// (handler maps to 503), not silently report partitions:null.
			return nil, err
		}
		lc = built
	}
	sum, err := lc.RunOnce(ctx, dryRun)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"sealed":           nonNilStrings(sum.Sealed),
		"dropped":          nonNilStrings(sum.Dropped),
		"would_drop":       nonNilStrings(sum.WouldDrop),
		"skipped_unsealed": nonNilStrings(sum.SkippedUnsealed),
	}, nil
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// --- Telemetry exporters settings (FEAT-050) ---

type telemetryExporterPresetInput struct {
	Name           string   `json:"name" yaml:"name"`
	Protocol       string   `json:"protocol" yaml:"protocol"`
	Endpoint       string   `json:"endpoint" yaml:"endpoint"`
	AllowPrivateIP bool     `json:"allow_private_ip" yaml:"allow_private_ip"`
	AllowedCIDRs   []string `json:"allowed_cidrs" yaml:"allowed_cidrs"`
}

type telemetryExportersSettings struct {
	Version     int64                          `json:"version" yaml:"version"`
	Presets     []telemetryExporterPresetInput `json:"presets" yaml:"presets"`
	UpdatedAtMs int64                          `json:"updated_at_ms" yaml:"updated_at_ms"`
}

func defaultExportersSettings() telemetryExportersSettings {
	return telemetryExportersSettings{Version: 1, Presets: []telemetryExporterPresetInput{}}
}

func (s *Server) loadExportersSettingsLocked() (telemetryExportersSettings, error) {
	settings := defaultExportersSettings()
	doc, _, err := s.loadRetentionDocLocked()
	if err != nil {
		return settings, err
	}
	sub, ok := doc["telemetry_exporters"].(map[string]any)
	if !ok {
		return settings, nil
	}
	if v, ok := sub["version"].(int64); ok && v >= 1 {
		settings.Version = v
	} else if v, ok := sub["version"].(int); ok && v >= 1 {
		settings.Version = int64(v)
	} else if v, ok := sub["version"].(float64); ok && v >= 1 {
		settings.Version = int64(v)
	}
	if v, ok := sub["updated_at_ms"].(int64); ok {
		settings.UpdatedAtMs = v
	}
	if rawList, ok := sub["presets"].([]any); ok {
		settings.Presets = []telemetryExporterPresetInput{}
		for _, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			p := telemetryExporterPresetInput{
				Name:           stringField(m, "name"),
				Protocol:       stringField(m, "protocol"),
				Endpoint:       stringField(m, "endpoint"),
				AllowPrivateIP: boolField(m, "allow_private_ip"),
			}
			if cidrs, ok := m["allowed_cidrs"].([]any); ok {
				for _, c := range cidrs {
					if cs, ok := c.(string); ok {
						p.AllowedCIDRs = append(p.AllowedCIDRs, cs)
					}
				}
			}
			settings.Presets = append(settings.Presets, p)
		}
	}
	if settings.Presets == nil {
		settings.Presets = []telemetryExporterPresetInput{}
	}
	return settings, nil
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func boolField(m map[string]any, key string) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

// validateExporterPresets enforces PG-008: each preset endpoint must pass
// the SSRF collector guard (fail-closed ssrf_cidr_disallowed).
func validateExporterPresets(ctx context.Context, presets []telemetryExporterPresetInput) (code, msg string) {
	if len(presets) > 16 {
		return "invalid_request_payload", "at most 16 telemetry exporter presets"
	}
	seen := map[string]bool{}
	for _, p := range presets {
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 64 {
			return "invalid_request_payload", "preset name must be 1..64 characters"
		}
		if seen[p.Name] {
			return "invalid_request_payload", "duplicate preset name " + p.Name
		}
		seen[p.Name] = true
		if p.Protocol != string(otel.CollectorProtocolHTTP) && p.Protocol != string(otel.CollectorProtocolGRPC) {
			return "invalid_request_payload", "preset " + p.Name + " protocol must be otlp-http or otlp-grpc"
		}
		if _, err := otel.ParseAllowedCIDRs(strings.Join(p.AllowedCIDRs, ",")); err != nil {
			return "ssrf_cidr_disallowed", err.Error()
		}
		if err := otel.ValidateCollectorEndpoint(ctx, p.Endpoint, p.AllowPrivateIP, p.AllowedCIDRs, egress.NewStdHostResolver()); err != nil {
			return "ssrf_cidr_disallowed", fmt.Sprintf("preset %s: %v", p.Name, err)
		}
	}
	return "", ""
}

func exportersPayload(s telemetryExportersSettings) map[string]any {
	if s.Presets == nil {
		s.Presets = []telemetryExporterPresetInput{}
	}
	return map[string]any{
		"version":       s.Version,
		"presets":       s.Presets,
		"updated_at_ms": s.UpdatedAtMs,
	}
}

func (s *Server) handleGetTelemetryExporters(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	s.retentionMu.Lock()
	settings, err := s.loadExportersSettingsLocked()
	s.retentionMu.Unlock()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry exporters settings are unreadable", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(settings.Version))
	writeJSON(w, http.StatusOK, exportersPayload(settings))
}

func (s *Server) handleUpdateTelemetryExporters(w http.ResponseWriter, r *http.Request) {
	s.writeTelemetryExporters(w, r, false)
}

func (s *Server) handleDeleteTelemetryExporters(w http.ResponseWriter, r *http.Request) {
	s.writeTelemetryExporters(w, r, true)
}

func (s *Server) writeTelemetryExporters(w http.ResponseWriter, r *http.Request, deleteAll bool) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionRetentionWrite) {
		return
	}
	expectedVersion, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(s.configPath) == "" {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry exporters settings require a configured tanpopo.yaml", true, nil)
		return
	}
	var presets []telemetryExporterPresetInput
	if !deleteAll {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading telemetry exporters body", false, nil)
			return
		}
		var parsed struct {
			Presets []telemetryExporterPresetInput `json:"presets"`
		}
		if err := json.Unmarshal(rawBody, &parsed); err != nil || parsed.Presets == nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "telemetry exporters body must carry a presets array", false, nil)
			return
		}
		presets = parsed.Presets
		if code, msg := validateExporterPresets(r.Context(), presets); code != "" {
			status := http.StatusBadRequest
			if code == "ssrf_cidr_disallowed" {
				status = http.StatusUnprocessableEntity
			}
			writeErrorEnvelope(w, r, status, code, "invalid_request_error", msg, false, nil)
			return
		}
	}

	s.retentionMu.Lock()
	current, lerr := s.loadExportersSettingsLocked()
	if lerr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry exporters settings are unreadable", true, nil)
		return
	}
	if expectedVersion != current.Version {
		s.retentionMu.Unlock()
		writeOptimisticConflict(w, r, current.Version, exportersPayload(current))
		return
	}
	next := telemetryExportersSettings{
		Version: current.Version + 1, Presets: presets, UpdatedAtMs: s.nowMs(),
	}
	if next.Presets == nil {
		next.Presets = []telemetryExporterPresetInput{}
	}
	priorBytes, priorErr := os.ReadFile(s.configPath)
	priorExisted := priorErr == nil
	if priorErr != nil && !errors.Is(priorErr, os.ErrNotExist) {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry exporters settings are unreadable", true, nil)
		return
	}
	encoded, merr := upsertTelemetrySectionInYAML(priorBytes, "telemetry_exporters", map[string]any{
		"version": next.Version, "presets": next.Presets, "updated_at_ms": next.UpdatedAtMs,
	})
	if merr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding telemetry exporters settings", true, nil)
		return
	}
	if werr := writeConfigFileAtomic(s.configPath, encoded); werr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting telemetry exporters settings", true, nil)
		return
	}
	auditAction := "settings.telemetry_exporters_updated"
	if deleteAll {
		auditAction = "settings.telemetry_exporters_deleted"
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, auditAction, "telemetry_exporters_settings", map[string]any{"version": next.Version}); err != nil {
		if priorExisted {
			_ = writeConfigFileAtomic(s.configPath, priorBytes)
		} else {
			_ = os.Remove(s.configPath)
		}
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "telemetry exporters update could not be recorded", true, nil)
		return
	}
	s.retentionMu.Unlock()
	w.Header().Set("ETag", FormatETag(next.Version))
	writeJSON(w, http.StatusOK, exportersPayload(next))
}

// handleTestTelemetryExporter runs a blind SSRF-guarded TCP probe against
// a stored preset (preset_name) or an inline endpoint. No payload or
// credential is sent.
func (s *Server) handleTestTelemetryExporter(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionRetentionWrite) {
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading telemetry exporter test body", false, nil)
		return
	}
	var parsed struct {
		PresetName     string   `json:"preset_name"`
		Endpoint       string   `json:"endpoint"`
		AllowPrivateIP bool     `json:"allow_private_ip"`
		AllowedCIDRs   []string `json:"allowed_cidrs"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "telemetry exporter test body must be a JSON object", false, nil)
		return
	}
	endpoint, allowPrivate, cidrs := parsed.Endpoint, parsed.AllowPrivateIP, parsed.AllowedCIDRs
	if strings.TrimSpace(parsed.PresetName) != "" {
		s.retentionMu.Lock()
		settings, lerr := s.loadExportersSettingsLocked()
		s.retentionMu.Unlock()
		if lerr != nil {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry exporters settings are unreadable", true, nil)
			return
		}
		found := false
		for _, p := range settings.Presets {
			if p.Name == parsed.PresetName {
				endpoint, allowPrivate, cidrs = p.Endpoint, p.AllowPrivateIP, p.AllowedCIDRs
				found = true
				break
			}
		}
		if !found {
			writeErrorEnvelope(w, r, http.StatusNotFound, "invalid_request_payload", "invalid_request_error", "telemetry exporter preset not found", false, nil)
			return
		}
	}
	if strings.TrimSpace(endpoint) == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "endpoint or preset_name is required", false, nil)
		return
	}
	if _, err := otel.ParseAllowedCIDRs(strings.Join(cidrs, ",")); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "ssrf_cidr_disallowed", "invalid_request_error", err.Error(), false, nil)
		return
	}
	res := otel.ProbeCollector(r.Context(), endpoint, allowPrivate, cidrs, egress.NewStdHostResolver(), 0)
	if aerr := s.appendOpsAudit(r, sc.Actor.PrincipalID, "settings.telemetry_exporters_tested", "telemetry_exporters_settings", map[string]any{
		"reachable": res.Reachable,
	}); aerr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "telemetry exporter probe could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"endpoint":  res.Endpoint,
		"reachable": res.Reachable,
		"detail":    res.Detail,
	})
}

// --- Telemetry sampling settings (FEAT-052) ---

type telemetrySamplingSettings struct {
	Version               int64 `json:"version" yaml:"version"`
	HealthySampleRateBps  int64 `json:"healthy_sample_rate_bps" yaml:"healthy_sample_rate_bps"`
	ArchiveSinkConfigured bool  `json:"archive_sink_configured" yaml:"archive_sink_configured"`
	EUAIACTHighRiskMode   bool  `json:"eu_ai_act_high_risk_mode" yaml:"eu_ai_act_high_risk_mode"`
	UpdatedAtMs           int64 `json:"updated_at_ms" yaml:"updated_at_ms"`
}

func defaultSamplingSettings() telemetrySamplingSettings {
	return telemetrySamplingSettings{Version: 1, HealthySampleRateBps: 10000}
}

func (s *Server) loadSamplingSettingsLocked() (telemetrySamplingSettings, error) {
	settings := defaultSamplingSettings()
	doc, _, err := s.loadRetentionDocLocked()
	if err != nil {
		return settings, err
	}
	sub, ok := doc["telemetry_sampling"].(map[string]any)
	if !ok {
		return settings, nil
	}
	intOf := func(key string) (int64, bool) {
		switch v := sub[key].(type) {
		case int64:
			return v, true
		case int:
			return int64(v), true
		case float64:
			return int64(v), true
		}
		return 0, false
	}
	if v, ok := intOf("version"); ok && v >= 1 {
		settings.Version = v
	}
	if v, ok := intOf("healthy_sample_rate_bps"); ok {
		settings.HealthySampleRateBps = v
	}
	if v, ok := intOf("updated_at_ms"); ok {
		settings.UpdatedAtMs = v
	}
	settings.ArchiveSinkConfigured = boolField(sub, "archive_sink_configured")
	settings.EUAIACTHighRiskMode = boolField(sub, "eu_ai_act_high_risk_mode")
	return settings, nil
}

func samplingPayload(s telemetrySamplingSettings, stats *warehouse.Stats) map[string]any {
	payload := map[string]any{
		"version":                  s.Version,
		"healthy_sample_rate_bps":  s.HealthySampleRateBps,
		"archive_sink_configured":  s.ArchiveSinkConfigured,
		"eu_ai_act_high_risk_mode": s.EUAIACTHighRiskMode,
		"updated_at_ms":            s.UpdatedAtMs,
	}
	if stats != nil {
		payload["warehouse_stats"] = map[string]any{
			"enqueued":       stats.Enqueued,
			"dropped":        stats.Dropped,
			"sent":           stats.Sent,
			"failed_batches": stats.FailedBatches,
			"last_error":     stats.LastError,
		}
	}
	return payload
}

func (s *Server) handleGetTelemetrySampling(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	s.retentionMu.Lock()
	settings, err := s.loadSamplingSettingsLocked()
	s.retentionMu.Unlock()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry sampling settings are unreadable", true, nil)
		return
	}
	var stats *warehouse.Stats
	if s.warehouseStats != nil {
		st := s.warehouseStats()
		stats = &st
	}
	w.Header().Set("ETag", FormatETag(settings.Version))
	writeJSON(w, http.StatusOK, samplingPayload(settings, stats))
}

func (s *Server) handleUpdateTelemetrySampling(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionRetentionWrite) {
		return
	}
	expectedVersion, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(s.configPath) == "" {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry sampling settings require a configured tanpopo.yaml", true, nil)
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "failed reading telemetry sampling body", false, nil)
		return
	}
	var parsed struct {
		HealthySampleRateBps  *int64 `json:"healthy_sample_rate_bps"`
		ArchiveSinkConfigured bool   `json:"archive_sink_configured"`
		EUAIACTHighRiskMode   bool   `json:"eu_ai_act_high_risk_mode"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil || parsed.HealthySampleRateBps == nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request_payload", "invalid_request_error", "telemetry sampling body must carry healthy_sample_rate_bps", false, nil)
		return
	}
	cfg := warehouse.SamplingConfig{
		HealthySampleRateBps:  int(*parsed.HealthySampleRateBps),
		ArchiveSinkConfigured: parsed.ArchiveSinkConfigured,
		EUAIACTHighRiskMode:   parsed.EUAIACTHighRiskMode,
	}
	if verr := warehouse.ValidateSamplingConfig(cfg); verr != nil {
		code := "invalid_sample_rate_bps"
		if errors.Is(verr, warehouse.ErrHighRiskUnsampledSink) {
			code = "high_risk_logging_requires_unsampled_sink"
		}
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, code, "invalid_request_error", verr.Error(), false, nil)
		return
	}

	s.retentionMu.Lock()
	current, lerr := s.loadSamplingSettingsLocked()
	if lerr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry sampling settings are unreadable", true, nil)
		return
	}
	if expectedVersion != current.Version {
		s.retentionMu.Unlock()
		writeOptimisticConflict(w, r, current.Version, samplingPayload(current, nil))
		return
	}
	next := telemetrySamplingSettings{
		Version: current.Version + 1, HealthySampleRateBps: *parsed.HealthySampleRateBps,
		ArchiveSinkConfigured: parsed.ArchiveSinkConfigured, EUAIACTHighRiskMode: parsed.EUAIACTHighRiskMode,
		UpdatedAtMs: s.nowMs(),
	}
	priorBytes, priorErr := os.ReadFile(s.configPath)
	priorExisted := priorErr == nil
	if priorErr != nil && !errors.Is(priorErr, os.ErrNotExist) {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "telemetry sampling settings are unreadable", true, nil)
		return
	}
	encoded, merr := upsertTelemetrySectionInYAML(priorBytes, "telemetry_sampling", map[string]any{
		"version": next.Version, "healthy_sample_rate_bps": next.HealthySampleRateBps,
		"archive_sink_configured": next.ArchiveSinkConfigured, "eu_ai_act_high_risk_mode": next.EUAIACTHighRiskMode,
		"updated_at_ms": next.UpdatedAtMs,
	})
	if merr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed encoding telemetry sampling settings", true, nil)
		return
	}
	if werr := writeConfigFileAtomic(s.configPath, encoded); werr != nil {
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting telemetry sampling settings", true, nil)
		return
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "settings.telemetry_sampling_updated", "telemetry_sampling_settings", map[string]any{
		"version": next.Version, "healthy_sample_rate_bps": next.HealthySampleRateBps,
	}); err != nil {
		if priorExisted {
			_ = writeConfigFileAtomic(s.configPath, priorBytes)
		} else {
			_ = os.Remove(s.configPath)
		}
		s.retentionMu.Unlock()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "telemetry sampling update could not be recorded", true, nil)
		return
	}
	if s.warehouseSamplingApply != nil {
		// Only validated configs reach this point (ValidateSamplingConfig
		// ran before persist); apply after audit succeeds (SA M4 ruling
		// conditions). Invalid configs never reach the dispatcher.
		s.warehouseSamplingApply(cfg)
	}
	s.retentionMu.Unlock()
	w.Header().Set("ETag", FormatETag(next.Version))
	writeJSON(w, http.StatusOK, samplingPayload(next, nil))
}

// upsertTelemetrySectionInYAML edits one top-level mapping section of the
// operator config in place (node-tree, preserving unrelated keys).
func upsertTelemetrySectionInYAML(prior []byte, section string, values map[string]any) ([]byte, error) {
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
	sec := findYAMLMappingValue(root, section)
	if sec == nil {
		sec = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: section}, sec)
	}
	if sec.Kind != yaml.MappingNode {
		sec.Kind = yaml.MappingNode
		sec.Tag = "!!map"
		sec.Value = ""
		sec.Content = nil
	}
	// Deterministic key order: sorted keys (version-first sections still
	// round-trip through the typed loaders regardless of order).
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		setYAMLMappingValue(sec, k, values[k])
	}
	return yaml.Marshal(&doc)
}
