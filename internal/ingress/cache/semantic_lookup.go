// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	extport "github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const semanticNamespaceColumns = `
	id, org_id, project_id, env_id, extension_installation_id, mode,
	similarity_floor_bps, ttl_ms, partition_salt_sha256, entry_count,
	version, created_at_ms, updated_at_ms`

func scanSemanticNamespace(row interface{ Scan(dest ...any) error }) (SemanticNamespace, error) {
	var ns SemanticNamespace
	var mode string
	err := row.Scan(&ns.ID, &ns.OrgID, &ns.ProjectID, &ns.EnvID, &ns.ExtensionInstallationID,
		&mode, &ns.SimilarityFloorBPS, &ns.TTLMs, &ns.PartitionSaltSHA256,
		&ns.EntryCount, &ns.Version, &ns.CreatedAtMs, &ns.UpdatedAtMs)
	ns.Mode = SemanticMode(mode)
	return ns, err
}

// ValidateSemanticNamespace checks one namespace document fail-closed.
func ValidateSemanticNamespace(ns SemanticNamespace) error {
	if strings.TrimSpace(ns.OrgID) == "" || strings.TrimSpace(ns.ProjectID) == "" ||
		strings.TrimSpace(ns.EnvID) == "" || strings.TrimSpace(ns.ExtensionInstallationID) == "" {
		return fmt.Errorf("%w: org_id, project_id, env_id, extension_installation_id are required", ErrSemanticNamespaceInvalid)
	}
	if ns.Mode != "" && !ns.Mode.Valid() {
		return fmt.Errorf("%w: mode %q is not OFF|SHADOW_LOG_ONLY|LIVE_SERVE", ErrSemanticNamespaceInvalid, ns.Mode)
	}
	if ns.SimilarityFloorBPS < extport.MinSemanticSimilarityFloorBPS || ns.SimilarityFloorBPS > 10000 {
		return fmt.Errorf("%w: similarity_floor_bps %d outside [9500, 10000]", ErrInvalidSimilarityFloor, ns.SimilarityFloorBPS)
	}
	if ns.TTLMs != 0 && ns.TTLMs < 1000 {
		return fmt.Errorf("%w: ttl_ms must be >= 1000", ErrSemanticNamespaceInvalid)
	}
	salt := strings.TrimSpace(ns.PartitionSaltSHA256)
	if salt != "" && len(salt) != 64 {
		return fmt.Errorf("%w: partition_salt_sha256 must be 64 hex chars", ErrSemanticNamespaceInvalid)
	}
	return nil
}

// UpsertNamespace persists one semantic namespace (unique per
// org/project/env) and returns the stored row. Defaults: mode OFF,
// floor 9500, ttl 3600000 ms, deterministic derived salt.
func (s *SemanticCache) UpsertNamespace(ctx context.Context, ns SemanticNamespace) (SemanticNamespace, error) {
	if err := ValidateSemanticNamespace(ns); err != nil {
		return SemanticNamespace{}, err
	}
	if ns.Mode == "" {
		ns.Mode = SemanticOff
	}
	if ns.TTLMs == 0 {
		ns.TTLMs = 3600000
	}
	salt := strings.TrimSpace(ns.PartitionSaltSHA256)
	if salt == "" {
		sum := sha256.Sum256([]byte(strings.Join([]string{ns.OrgID, ns.ProjectID, ns.EnvID, ns.ExtensionInstallationID}, "|")))
		salt = hex.EncodeToString(sum[:])
	}
	// The namespace row FK-references project_encryption_keys: ensure
	// the Project DEK row exists so first-time tenants can register a
	// namespace before their first sealed entry.
	if _, err := s.vault.EnsureProjectDEK(ctx, ns.OrgID, ns.ProjectID); err != nil {
		return SemanticNamespace{}, err
	}
	now := s.nowMs()
	id := strings.TrimSpace(ns.ID)
	if id == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d", ns.OrgID, ns.ProjectID, ns.EnvID, now)))
		id = "sem_" + hex.EncodeToString(sum[:])[:16]
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SemanticNamespace{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, ns.OrgID); err != nil {
		return SemanticNamespace{}, err
	}
	q := port.Rebind(s.dialect, `
		INSERT INTO semantic_cache_namespaces (
			id, org_id, project_id, env_id, extension_installation_id, mode,
			similarity_floor_bps, ttl_ms, partition_salt_sha256, entry_count,
			version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?)
		ON CONFLICT (org_id, project_id, env_id) DO UPDATE SET
			extension_installation_id = EXCLUDED.extension_installation_id,
			mode = EXCLUDED.mode,
			similarity_floor_bps = EXCLUDED.similarity_floor_bps,
			ttl_ms = EXCLUDED.ttl_ms,
			partition_salt_sha256 = EXCLUDED.partition_salt_sha256,
			version = semantic_cache_namespaces.version + 1,
			updated_at_ms = EXCLUDED.updated_at_ms`)
	if _, err := tx.ExecContext(ctx, q, id, ns.OrgID, ns.ProjectID, ns.EnvID,
		ns.ExtensionInstallationID, string(ns.Mode), ns.SimilarityFloorBPS, ns.TTLMs,
		salt, now, now); err != nil {
		return SemanticNamespace{}, err
	}
	stored, err := scanSemanticNamespace(tx.QueryRowContext(ctx,
		port.Rebind(s.dialect, `SELECT `+semanticNamespaceColumns+`
			FROM semantic_cache_namespaces WHERE org_id = ? AND project_id = ? AND env_id = ?`),
		ns.OrgID, ns.ProjectID, ns.EnvID))
	if err != nil {
		return SemanticNamespace{}, err
	}
	if err := tx.Commit(); err != nil {
		return SemanticNamespace{}, err
	}
	committed = true
	return stored, nil
}

// GetNamespace loads the namespace for one tenant env scope.
func (s *SemanticCache) GetNamespace(ctx context.Context, orgID, projectID, envID string) (SemanticNamespace, bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SemanticNamespace{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return SemanticNamespace{}, false, err
	}
	ns, err := scanSemanticNamespace(tx.QueryRowContext(ctx,
		port.Rebind(s.dialect, `SELECT `+semanticNamespaceColumns+`
			FROM semantic_cache_namespaces WHERE org_id = ? AND project_id = ? AND env_id = ?`),
		orgID, projectID, envID))
	if errors.Is(err, sql.ErrNoRows) {
		return SemanticNamespace{}, false, nil
	}
	if err != nil {
		return SemanticNamespace{}, false, err
	}
	return ns, true, nil
}

// ListNamespaces loads all namespaces for one tenant project.
func (s *SemanticCache) ListNamespaces(ctx context.Context, orgID, projectID string) ([]SemanticNamespace, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx,
		port.Rebind(s.dialect, `SELECT `+semanticNamespaceColumns+`
			FROM semantic_cache_namespaces WHERE org_id = ? AND project_id = ?
			ORDER BY env_id ASC`), orgID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SemanticNamespace
	for rows.Next() {
		ns, err := scanSemanticNamespace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ns)
	}
	return out, rows.Err()
}

// StoreSemantic seals a response under the Project DEK bound to the
// strict partition AAD and indexes its Host embedding. The plaintext
// prompt never leaves this Host call.
func (s *SemanticCache) StoreSemantic(ctx context.Context, ns SemanticNamespace, part SemanticPartition, prompt, aclFingerprintSHA256 string, responseBody []byte) (string, error) {
	if len(responseBody) == 0 {
		return "", fmt.Errorf("%w: response body is required", ErrSemanticNamespaceInvalid)
	}
	partitionKey, err := part.PartitionKeySHA256(ns.PartitionSaltSHA256)
	if err != nil {
		return "", err
	}
	promptSum := sha256.Sum256([]byte(prompt))
	entrySum := sha256.Sum256([]byte(partitionKey + "|" + hex.EncodeToString(promptSum[:])))
	entryID := hex.EncodeToString(entrySum[:])[:32]
	nonce, ciphertext, err := s.vault.SealProjectBlob(ctx, part.OrgID, part.ProjectID, vault.RecordKindCacheEntry, partitionKey+"|"+entryID, responseBody)
	if err != nil {
		return "", err
	}
	ttlMs := ns.TTLMs
	if ttlMs < 1000 {
		ttlMs = 3600000
	}
	entry := &semanticEntry{
		entryID:        entryID,
		namespaceID:    ns.ID,
		partitionKey:   partitionKey,
		aclFingerprint: strings.TrimSpace(aclFingerprintSHA256),
		embedding:      BuiltinEmbed(prompt),
		nonce:          nonce,
		ciphertext:     ciphertext,
		expiresAtMs:    s.nowMs() + ttlMs,
	}
	// Persist the incremented entry count before indexing in memory so
	// a namespace row never under-reports live entries after a flush.
	if err := s.incrementEntryCount(ctx, part.OrgID, part.ProjectID, part.EnvID); err != nil {
		return "", err
	}
	globalSemanticStore.Lock()
	if len(globalSemanticStore.m) > 16384 {
		globalSemanticStore.m = make(map[globalSemanticKey]*semanticEntry)
	}
	globalSemanticStore.m[s.semanticKeyFor(entryID)] = entry
	globalSemanticStore.Unlock()
	return entryID, nil
}

func (s *SemanticCache) incrementEntryCount(ctx context.Context, orgID, projectID, envID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return err
	}
	q := port.Rebind(s.dialect, `
		UPDATE semantic_cache_namespaces
		SET entry_count = entry_count + 1, updated_at_ms = ?
		WHERE org_id = ? AND project_id = ? AND env_id = ?`)
	if _, err := tx.ExecContext(ctx, q, s.nowMs(), orgID, projectID, envID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// SemanticLookupResult is one semantic lookup outcome. Outcome is
// HIT_SEMANTIC only for a LIVE_SERVE decrypt; every other path fails
// open to CACHE_MISS at the gateway (BR-045-03).
type SemanticLookupResult struct {
	Outcome        string `json:"outcome"`
	Reason         string `json:"reason,omitempty"`
	Body           []byte `json:"-"`
	EntryID        string `json:"entry_id,omitempty"`
	SimilarityBPS  int64  `json:"similarity_bps,omitempty"`
	ShadowWouldHit bool   `json:"shadow_would_hit,omitempty"`
}

// LookupSemantic resolves a prompt against LIVE_SERVE (or shadow)
// entries in exactly one tenant partition. It never returns an error
// for plugin faults, timeouts, or undecryptable entries: those fail
// open to CACHE_MISS (AC-045-03). DB/config errors are returned.
func (s *SemanticCache) LookupSemantic(ctx context.Context, part SemanticPartition, prompt, aclFingerprintSHA256 string, hasTools bool) (SemanticLookupResult, error) {
	ns, found, err := s.GetNamespace(ctx, part.OrgID, part.ProjectID, part.EnvID)
	if err != nil {
		return SemanticLookupResult{}, err
	}
	if !found || ns.Mode == SemanticOff {
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "namespace_off"}, nil
	}
	if hasTools {
		s.bypasses.Add(1)
		return SemanticLookupResult{Outcome: "BYPASS", Reason: "tools_present"}, nil
	}
	if HasNegation(prompt) {
		s.bypasses.Add(1)
		return SemanticLookupResult{Outcome: "BYPASS", Reason: "negation_guard"}, nil
	}
	partitionKey, err := part.PartitionKeySHA256(ns.PartitionSaltSHA256)
	if err != nil {
		return SemanticLookupResult{}, err
	}
	queryEmb := BuiltinEmbed(prompt)
	now := s.nowMs()
	globalSemanticStore.RLock()
	candidates := make([]*semanticEntry, 0)
	telemetry := make([]extport.CacheCandidateTelemetry, 0)
	dbID := fmt.Sprintf("%p", s.db)
	for k, e := range globalSemanticStore.m {
		if k.dbID != dbID {
			continue
		}
		if e.namespaceID != ns.ID || e.partitionKey != partitionKey {
			continue
		}
		if e.expiresAtMs <= now {
			continue
		}
		if e.aclFingerprint != strings.TrimSpace(aclFingerprintSHA256) {
			continue
		}
		candidates = append(candidates, e)
		telemetry = append(telemetry, extport.CacheCandidateTelemetry{
			EntryID:              e.entryID,
			EmbeddingQuantized:   e.embedding,
			ACLFingerprintSHA256: e.aclFingerprint,
		})
	}
	globalSemanticStore.RUnlock()
	if len(candidates) == 0 {
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "no_candidates"}, nil
	}

	bestID, bestBPS, failOpen := s.resolveBest(ctx, ns, queryEmb, telemetry)
	if failOpen {
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "plugin_fault_fail_open"}, nil
	}
	if bestID == "" || bestBPS < ns.SimilarityFloorBPS {
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "below_floor", SimilarityBPS: bestBPS}, nil
	}
	if ns.Mode == SemanticShadowLogOnly {
		s.shadowWouldHits.Add(1)
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "shadow_log_only", EntryID: bestID, SimilarityBPS: bestBPS, ShadowWouldHit: true}, nil
	}

	// LIVE_SERVE: decrypt under the partition AAD binding.
	var target *semanticEntry
	for _, e := range candidates {
		if e.entryID == bestID {
			target = e
			break
		}
	}
	if target == nil {
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "entry_evaporated"}, nil
	}
	plaintext, uerr := s.vault.UnsealProjectBlob(ctx, part.OrgID, part.ProjectID, vault.RecordKindCacheEntry, partitionKey+"|"+target.entryID, target.nonce, target.ciphertext)
	if uerr != nil {
		s.dropEntry(target.entryID)
		s.misses.Add(1)
		return SemanticLookupResult{Outcome: "CACHE_MISS", Reason: "undecryptable_fail_open"}, nil
	}
	s.hits.Add(1)
	return SemanticLookupResult{Outcome: "HIT_SEMANTIC", Body: plaintext, EntryID: target.entryID, SimilarityBPS: bestBPS}, nil
}

func (s *SemanticCache) resolveBest(ctx context.Context, ns SemanticNamespace, queryEmb []int32, telemetry []extport.CacheCandidateTelemetry) (string, int64, bool) {
	if s.resolver == nil {
		bestID := ""
		var bestBPS int64
		for _, c := range telemetry {
			bps, err := extport.CosineSimilarityBPS(queryEmb, c.EmbeddingQuantized)
			if err != nil {
				continue
			}
			if bestID == "" || bps > bestBPS {
				bestID, bestBPS = c.EntryID, bps
			}
		}
		return bestID, bestBPS, false
	}
	in := extport.CacheLookupInput{
		SimilarityFloorBPS:      ns.SimilarityFloorBPS,
		QueryEmbeddingQuantized: queryEmb,
		Candidates:              telemetry,
	}
	if err := in.Validate(); err != nil {
		return "", 0, true
	}
	rctx, cancel := context.WithTimeout(ctx, s.lookupTimeout)
	defer cancel()
	out, err := s.resolver.ResolveSemanticCandidates(rctx, in)
	if err != nil {
		return "", 0, true
	}
	if err := out.ValidateAgainst(in); err != nil {
		return "", 0, true
	}
	bestID := ""
	var bestBPS int64
	for _, rc := range out.RankedCandidates {
		if bestID == "" || rc.SimilarityBPS > bestBPS {
			bestID, bestBPS = rc.EntryID, rc.SimilarityBPS
		}
	}
	return bestID, bestBPS, false
}

func (s *SemanticCache) dropEntry(entryID string) {
	globalSemanticStore.Lock()
	defer globalSemanticStore.Unlock()
	delete(globalSemanticStore.m, s.semanticKeyFor(entryID))
}

// FlushNamespace drops every in-memory entry of one namespace and
// zeroes its persisted entry_count (BR-045-03 one-click flush).
// Returns the number of in-memory entries dropped.
func (s *SemanticCache) FlushNamespace(ctx context.Context, orgID, projectID, envID string) (int64, error) {
	ns, found, err := s.GetNamespace(ctx, orgID, projectID, envID)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, fmt.Errorf("%w: namespace not found", ErrSemanticNamespaceInvalid)
	}
	var dropped int64
	globalSemanticStore.Lock()
	for k, e := range globalSemanticStore.m {
		if k.dbID == fmt.Sprintf("%p", s.db) && e.namespaceID == ns.ID {
			delete(globalSemanticStore.m, k)
			dropped++
		}
	}
	globalSemanticStore.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return dropped, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return dropped, err
	}
	q := port.Rebind(s.dialect, `
		UPDATE semantic_cache_namespaces
		SET entry_count = 0, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND project_id = ? AND env_id = ?`)
	if _, err := tx.ExecContext(ctx, q, s.nowMs(), orgID, projectID, envID); err != nil {
		return dropped, err
	}
	if err := tx.Commit(); err != nil {
		return dropped, err
	}
	committed = true
	return dropped, nil
}
