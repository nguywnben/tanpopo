// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/ops/backup"
	"github.com/nguywnben/tanpopo/internal/ops/upgrade"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const clusterNodeStaleThresholdMs int64 = 15_000

type sqliteWALReporter interface {
	WALBytes() (int64, error)
}

type sqliteSnapshotter interface {
	DBPath() string
	BackupTo(ctx context.Context, destPath string) error
}

func (s *Server) requireInstanceOperator(w http.ResponseWriter, r *http.Request, sc *authSessionContext, action rbac.Action) bool {
	if !s.authorize(w, r, sc, action, rbac.TargetScope{}) {
		return false
	}
	if !sc.IsOperator {
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "instance OPERATOR role is required", false, nil)
		return false
	}
	return true
}

type clusterNodeRow struct {
	NodeID                string
	Role                  string
	State                 string
	ListenAddr            string
	AdminListenAddr       string
	ConfigEpoch           int64
	SnapshotAgeMs         int64
	Health                string
	ValkeyStatus          string
	ValkeyCheckpointLagMs int64
	OTLPDroppedSpans      int64
	ActiveStreams         int64
	LoadedKEKIDs          []string
	WALBytes              int64
	LastHeartbeatMs       int64
	StartedAtMs           int64
	StoppedAtMs           *int64
}

// loadClusterNodeRows reads the FND-014 inventory (LC-21 state, per-node
// Valkey posture, loaded KEK ring). Fixture schemas predating the state
// columns fall back to the legacy heartbeat-only projection; a missing
// table yields an empty inventory (never a fabricated row).
func (s *Server) loadClusterNodeRows(ctx context.Context) ([]clusterNodeRow, error) {
	var rows []clusterNodeRow
	err := s.withOperatorReadTx(ctx, func(q adminDBQuerier) error {
		rows = rows[:0]
		detailed, qerr := q.QueryContext(ctx, s.rebind(`
			SELECT node_id, role, state, listen_addr, admin_listen_addr, config_epoch, snapshot_age_ms, health,
			       valkey_status, valkey_checkpoint_lag_ms, otlp_dropped_spans, active_streams,
			       loaded_kek_ids_json, wal_bytes, last_heartbeat_ms, started_at_ms, stopped_at_ms
			FROM cluster_nodes
			ORDER BY last_heartbeat_ms DESC, node_id ASC`))
		if qerr != nil {
			lower := strings.ToLower(qerr.Error())
			if strings.Contains(lower, "no such column") || (strings.Contains(lower, "does not exist") && strings.Contains(lower, "column")) {
				return s.loadClusterNodeRowsLegacy(ctx, q, &rows)
			}
			if strings.Contains(lower, "no such table") || strings.Contains(lower, "does not exist") {
				return nil
			}
			return qerr
		}
		defer func() { _ = detailed.Close() }()
		for detailed.Next() {
			var (
				r           clusterNodeRow
				adminListen sql.NullString
				loadedRaw   []byte
				stoppedAt   sql.NullInt64
			)
			if serr := detailed.Scan(&r.NodeID, &r.Role, &r.State, &r.ListenAddr, &adminListen, &r.ConfigEpoch, &r.SnapshotAgeMs, &r.Health,
				&r.ValkeyStatus, &r.ValkeyCheckpointLagMs, &r.OTLPDroppedSpans, &r.ActiveStreams,
				&loadedRaw, &r.WALBytes, &r.LastHeartbeatMs, &r.StartedAtMs, &stoppedAt); serr != nil {
				return serr
			}
			if adminListen.Valid {
				r.AdminListenAddr = adminListen.String
			}
			r.LoadedKEKIDs = parseLoadedKEKIDsForStatus(loadedRaw)
			if stoppedAt.Valid {
				v := stoppedAt.Int64
				r.StoppedAtMs = &v
			}
			rows = append(rows, r)
		}
		return detailed.Err()
	})
	return rows, err
}

func (s *Server) loadClusterNodeRowsLegacy(ctx context.Context, q adminDBQuerier, rows *[]clusterNodeRow) error {
	legacy, qerr := q.QueryContext(ctx, s.rebind(`
		SELECT node_id, role, listen_addr, config_epoch, snapshot_age_ms, health, wal_bytes, last_heartbeat_ms
		FROM cluster_nodes
		ORDER BY last_heartbeat_ms DESC, node_id ASC`))
	if qerr != nil {
		lower := strings.ToLower(qerr.Error())
		if strings.Contains(lower, "no such table") || strings.Contains(lower, "does not exist") {
			return nil
		}
		return qerr
	}
	defer func() { _ = legacy.Close() }()
	for legacy.Next() {
		var r clusterNodeRow
		r.State = "READY_SERVING"
		r.ValkeyStatus = "DISABLED_STANDALONE"
		r.LoadedKEKIDs = []string{}
		if serr := legacy.Scan(&r.NodeID, &r.Role, &r.ListenAddr, &r.ConfigEpoch, &r.SnapshotAgeMs, &r.Health, &r.WALBytes, &r.LastHeartbeatMs); serr != nil {
			return serr
		}
		*rows = append(*rows, r)
	}
	return legacy.Err()
}

func parseLoadedKEKIDsForStatus(raw []byte) []string {
	ids, _ := parseLoadedKEKIDsStrict(raw)
	return ids
}

// parseLoadedKEKIDsStrict reports whether the stored ring parsed at
// all; emptiness is only trustworthy when ok is true (SA Low-1).
func parseLoadedKEKIDsStrict(raw []byte) ([]string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || string(raw) == "null" {
		return []string{}, true
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, false
	}
	if ids == nil {
		return []string{}, true
	}
	return ids, true
}

// clusterNodeStatusMap projects one inventory row into its API shape:
// LC-21 effective state (stored state, with STALE_LOST derived from a
// missed heartbeat; STOPPED_TOMBSTONED is terminal and never derived
// away) plus the legacy health string for existing clients.
func clusterNodeStatusMap(r clusterNodeRow, nowMs, currentEpoch int64) map[string]any {
	stale := nowMs-r.LastHeartbeatMs > clusterNodeStaleThresholdMs
	effectiveState := r.State
	if effectiveState == "" {
		effectiveState = "READY_SERVING"
	}
	if effectiveState != "STOPPED_TOMBSTONED" && stale {
		effectiveState = "STALE_LOST"
	}
	health := r.Health
	switch {
	case effectiveState == "STOPPED_TOMBSTONED":
		health = "stopped"
	case stale:
		health = "stale"
	case currentEpoch > 0 && r.ConfigEpoch < currentEpoch && effectiveState == "READY_SERVING":
		health = "lagging"
	}
	var stoppedAt any
	if r.StoppedAtMs != nil {
		stoppedAt = *r.StoppedAtMs
	}
	return map[string]any{
		"id":                       r.NodeID,
		"role":                     r.Role,
		"state":                    effectiveState,
		"listen_addr":              r.ListenAddr,
		"admin_listen_addr":        r.AdminListenAddr,
		"config_epoch":             r.ConfigEpoch,
		"snapshot_age_ms":          r.SnapshotAgeMs,
		"health":                   health,
		"valkey_status":            r.ValkeyStatus,
		"valkey_checkpoint_lag_ms": r.ValkeyCheckpointLagMs,
		"otlp_dropped_spans":       r.OTLPDroppedSpans,
		"active_streams":           r.ActiveStreams,
		"loaded_kek_ids":           r.LoadedKEKIDs,
		"wal_bytes":                r.WALBytes,
		"last_heartbeat_ms":        r.LastHeartbeatMs,
		"started_at_ms":            r.StartedAtMs,
		"stopped_at_ms":            stoppedAt,
		"stale":                    stale,
	}
}

// clusterOverallRollup computes the truthful quorum verdict (FND-014):
// live Data Plane nodes are READY_SERVING rows in DP roles; zero live
// DP is CRITICAL_NO_DATAPLANE (no synthetic rows are ever fabricated),
// below-minimum quorum or Valkey/OTLP degradation is DEGRADED.
func valkeyStatusRank(status string) int {
	switch status {
	case "DISABLED_STANDALONE":
		return 0
	case "HEALTHY":
		return 1
	case "DISCONNECTED":
		return 2
	case "DEGRADED_SQL_FALLBACK":
		return 3
	case "DEGRADED_LOCAL_FALLBACK":
		return 4
	default:
		return 2
	}
}

func clusterOverallRollup(nodes []map[string]any, minDP int) (overall string, liveDP int, valkeyOverall string) {
	valkeyOverall = "DISABLED_STANDALONE"
	degraded := false
	for _, n := range nodes {
		role, _ := n["role"].(string)
		state, _ := n["state"].(string)
		if (role == "all" || role == "data-plane") && state == "READY_SERVING" {
			liveDP++
		}
		// Deterministic worst-of rollup (CR nit): never depend on
		// heartbeat row order for the reported Valkey posture.
		if vs, ok := n["valkey_status"].(string); ok && valkeyStatusRank(vs) > valkeyStatusRank(valkeyOverall) {
			valkeyOverall = vs
		}
		switch n["valkey_status"] {
		case "DEGRADED_LOCAL_FALLBACK", "DEGRADED_SQL_FALLBACK", "DISCONNECTED":
			degraded = true
		}
		if drops, ok := n["otlp_dropped_spans"].(int64); ok && drops > 0 {
			degraded = true
		}
	}
	if liveDP == 0 {
		return "CRITICAL_NO_DATAPLANE", liveDP, valkeyOverall
	}
	if liveDP < minDP || degraded {
		return "DEGRADED", liveDP, valkeyOverall
	}
	return "HEALTHY", liveDP, valkeyOverall
}

var errClusterStatusBackendUnavailable = errors.New("cluster status backend unavailable")

// fetchClusterStatusDoc builds the full cluster-status document shared
// by GET /admin/v1/ops/cluster-status and the support-bundle exporter.
func (s *Server) fetchClusterStatusDoc(ctx context.Context) (map[string]any, error) {
	storageEngine := "sqlite_wal"
	if s.dialect == port.DialectPostgres {
		storageEngine = "postgres"
	} else {
		reporter, ok := s.storage.(sqliteWALReporter)
		if !ok {
			return nil, fmt.Errorf("%w: WAL status is unavailable for this storage backend", errClusterStatusBackendUnavailable)
		}
		if _, werr := reporter.WALBytes(); werr != nil {
			return nil, fmt.Errorf("%w: failed reading SQLite WAL status", errClusterStatusBackendUnavailable)
		}
	}
	var dbEpoch int64
	if err := s.withOperatorReadTx(ctx, func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, `SELECT COALESCE(MAX(config_epoch), 0) FROM config_changelog`).Scan(&dbEpoch)
	}); err != nil {
		return nil, err
	}
	epoch := dbEpoch
	if s.snapshots != nil {
		if current := s.snapshots.Current(); current != nil {
			epoch = current.Epoch
		}
	}
	backupSupported, backupReason := s.backupAvailability()
	rows, err := s.loadClusterNodeRows(ctx)
	if err != nil {
		return nil, err
	}
	nowMs := s.nowMs()
	nodes := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		nodes = append(nodes, clusterNodeStatusMap(r, nowMs, dbEpoch))
	}
	overall, liveDP, valkeyOverall := clusterOverallRollup(nodes, s.minDataPlaneNodes)
	return map[string]any{
		"current_epoch":             epoch,
		"overall_status":            overall,
		"live_dp_count":             liveDP,
		"min_dataplane_nodes":       s.minDataPlaneNodes,
		"valkey_status":             valkeyOverall,
		"storage_engine":            storageEngine,
		"backup_supported":          backupSupported,
		"backup_unavailable_reason": backupReason,
		"nodes":                     nodes,
	}, nil
}

func (s *Server) handleGetClusterOpsStatus(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsRead) {
		return
	}
	doc, err := s.fetchClusterStatusDoc(r.Context())
	if errors.Is(err, errClusterStatusBackendUnavailable) {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "WAL status is unavailable for this storage backend", true, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading cluster node inventory", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// handleRetireMasterKEK is the retired legacy alias (SA High-1): the
// single-operator retirement path is permanently closed. The route and
// its RC9 OpenAPI operation remain as a 410 Gone stub (operations are
// never deleted) directing callers to the Four-Eyes canonical endpoint
// POST /admin/v1/vault/keks/{kekId}/retire.
func (s *Server) handleRetireMasterKEK(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsWrite) {
		return
	}
	writeErrorEnvelope(w, r, http.StatusGone, "legacy_endpoint_retired", "conflict_error", "legacy single-operator KEK retirement is retired; use POST /admin/v1/vault/keks/{kekId}/retire with Four-Eyes approval", false, nil)
}

func (s *Server) backupAvailability() (bool, string) {
	if !backup.PlatformSupported() {
		return false, backup.PlatformSupportUnavailableReason()
	}
	if _, ok := s.storage.(sqliteSnapshotter); !ok {
		return false, "Console snapshot backups currently support SQLite storage only; use PostgreSQL backup tooling for PostgreSQL deployments"
	}
	if s.vault == nil {
		return false, "Encrypted backup requires an initialized KMS/vault"
	}
	if strings.TrimSpace(s.lockfilePath) == "" || strings.TrimSpace(s.configPath) == "" || s.installer == nil || strings.TrimSpace(s.installer.ArtifactRoot()) == "" {
		return false, "backup requires configured tanpopo.lock, tanpopo.yaml, and extension artifact store"
	}
	for _, filePath := range []string{s.lockfilePath, s.configPath} {
		info, err := os.Lstat(filePath)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false, "backup requires regular non-symlink tanpopo.lock and tanpopo.yaml files on disk"
		}
	}
	artInfo, err := os.Lstat(s.installer.ArtifactRoot())
	if err != nil || artInfo.Mode()&os.ModeSymlink != 0 || !artInfo.IsDir() {
		return false, "backup requires a real non-symlink extension plugins directory on disk"
	}
	return true, ""
}

func (s *Server) handleCreateEncryptedBackup(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsWrite) {
		return
	}
	backupSupported, backupReason := s.backupAvailability()
	if !backupSupported {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", backupReason, true, nil)
		return
	}
	store, ok := s.storage.(sqliteSnapshotter)
	if !ok || s.vault == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "encrypted SQLite backup dependencies are unavailable", true, nil)
		return
	}
	dataDir, err := filepath.EvalSymlinks(filepath.Dir(store.DBPath()))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "backup_failed", "upstream_error", "failed resolving the SQLite data directory", true, nil)
		return
	}
	backupDir := filepath.Join(dataDir, "backups")
	if info, err := os.Lstat(backupDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "backup destination must be a real directory under the SQLite data directory", true, nil)
			return
		}
	} else if !os.IsNotExist(err) {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "backup_failed", "upstream_error", "failed inspecting protected backup directory", true, nil)
		return
	}
	lockfilePath := s.lockfilePath
	configPath := s.configPath
	if strings.TrimSpace(lockfilePath) == "" || strings.TrimSpace(configPath) == "" || s.installer == nil || strings.TrimSpace(s.installer.ArtifactRoot()) == "" {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "ops_backend_unavailable", "upstream_error", "backup requires configured tanpopo.lock, tanpopo.yaml, and extension artifact store", true, nil)
		return
	}
	receipt, err := backup.CreateSQLite(r.Context(), store, s.vault, backupDir, lockfilePath, configPath, s.installer.ArtifactRoot(), s.nowMs())
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "backup_failed", "upstream_error", "encrypted backup creation failed", true, nil)
		return
	}
	resolvedBackupDir, err := filepath.EvalSymlinks(backupDir)
	if err != nil || filepath.Clean(resolvedBackupDir) != filepath.Clean(backupDir) {
		removePinnedBackupArchive(dataDir, receipt.ArchiveFilename)
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "backup_failed", "upstream_error", "backup destination changed during the operation", true, nil)
		return
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.backup_created", receipt.BackupID, map[string]any{
		"archive_filename": receipt.ArchiveFilename,
		"sha256_hex":       receipt.SHA256Hex,
		"size_bytes":       receipt.SizeBytes,
	}); err != nil {
		removePinnedBackupArchive(dataDir, receipt.ArchiveFilename)
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "backup was rolled back because its audit record could not be written", true, nil)
		return
	}
	writeJSON(w, http.StatusCreated, receipt)
}

func removePinnedBackupArchive(dataDir, filename string) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return
	}
	defer root.Close()
	bRoot, err := root.OpenRoot("backups")
	if err != nil {
		return
	}
	defer bRoot.Close()
	_ = bRoot.Remove(filename)
}

func (s *Server) handleRunUpgradePreflight(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok || !s.requireInstanceOperator(w, r, sc, rbac.ActionOpsWrite) {
		return
	}
	var req struct {
		TargetCoreVersion string `json:"target_core_version"`
	}
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if strings.TrimSpace(req.TargetCoreVersion) == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "target_core_version is required", false, nil)
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT ei.id, ei.package_id, COALESCE(ev.semver, ''), COALESCE(ev.core_version_range, '')
		FROM extension_installations ei
		LEFT JOIN extension_versions ev ON ev.id = ei.active_version_id
		WHERE ei.state = 'ENABLED_ACTIVE'
		ORDER BY ei.package_id, ei.id`)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading active extension compatibility", true, nil)
		return
	}
	installed := make([]upgrade.InstalledExtension, 0)
	for rows.Next() {
		var extension upgrade.InstalledExtension
		if err := rows.Scan(&extension.InstallationID, &extension.PackageID, &extension.Version, &extension.CoreRange); err != nil {
			_ = rows.Close()
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reading active extension compatibility", true, nil)
			return
		}
		installed = append(installed, extension)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed iterating active extension compatibility", true, nil)
		return
	}
	_ = rows.Close()
	result, err := upgrade.Evaluate(req.TargetCoreVersion, installed)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
		return
	}
	if err := s.appendOpsAudit(r, sc.Actor.PrincipalID, "ops.upgrade_preflight_ran", req.TargetCoreVersion, map[string]any{
		"compatible":               result.Compatible,
		"state":                    result.State,
		"blocking_extension_count": len(result.BlockingExtensions),
	}); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "audit_failed", "upstream_error", "preflight result could not be recorded", true, nil)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) appendOpsAudit(r *http.Request, actorID, eventType, targetID string, metadata map[string]any) error {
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
	return s.audit.Append(r.Context(), port.AuditEvent{
		ID: auditID, CreatedAtMs: s.nowMs(), ActorKind: "PRINCIPAL",
		ActorID: actorID, EntryPoint: port.AuditEntryPointAdminAPI,
		RequestID: ptrOrNil(requestIDFromContext(r.Context())),
		EventType: eventType, TargetType: "instance_ops", TargetID: targetID,
		MetadataJSON: string(metadataJSON),
	})
}
