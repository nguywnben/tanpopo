// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// LC-09 vault KEK lifecycle states (vault_kek_registry.state CHECK domain).
const (
	KEKStateStaged                = "STAGED"
	KEKStateActivePrimary         = "ACTIVE_PRIMARY"
	KEKStateDecryptOnlyRewrapping = "DECRYPT_ONLY_REWRAPPING"
	KEKStateRetiredScrubbed       = "RETIRED_SCRUBBED"
	KEKStateCryptoShredded        = "CRYPTO_SHREDDED"
)

// Canonical registry failure classes (TP-IMP-0052). HTTP mapping lives in
// the admin handlers: ErrKEKHasActiveDependents -> 409
// kek_has_active_dependents (canonical error catalog, BRULE-032/FND-001),
// ErrClusterNodesNotConverged -> 409 cluster_nodes_not_converged (BR-059-03),
// ErrCryptoShreddedIrreversible -> 410 crypto_shredded_irreversible
// (BRULE-033/LC-09 terminal states).
var (
	ErrKEKHasActiveDependents     = errors.New("vault: master kek has active dependents")
	ErrClusterNodesNotConverged   = errors.New("vault: cluster nodes not converged")
	ErrCryptoShreddedIrreversible = errors.New("vault: crypto-shredded or retired-scrubbed key material is irreversible")
	ErrKEKInvalidState            = errors.New("vault: kek registry state does not allow this operation")
	ErrKEKRegistryNotFound        = errors.New("vault: kek registry entry not found")
	// ErrKEKAlreadyRetired marks a RETIRED_SCRUBBED key distinctly from
	// CRYPTO_SHREDDDED so a Four-Eyes retry of the SAME partially-applied
	// request can succeed idempotently instead of stranding at 410
	// (SA Medium-5). Handlers map it to 410 unless the retry carries the
	// original change_request_id with its audit record.
	ErrKEKAlreadyRetired = errors.New("vault: kek already retired-scrubbed")
)

// Convergence has no staleness exemption (DEF-072): a partitioned node
// whose last heartbeat still lists the retiring KEK may be alive holding
// the key, so it blocks until its heartbeat proves scrubbed (or the node
// row is drained by cluster membership tooling).

// KEKRegistryEntry is one vault_kek_registry row.
type KEKRegistryEntry struct {
	KeyID                     string
	ProviderKind              string
	KeyURI                    string
	State                     string
	EnvelopeFormatVersion     int64
	IsPrimary                 bool
	PendingRotationObligation bool
	Version                   int64
	CreatedAtMs               int64
	ActivatedAtMs             *int64
	RetiredAtMs               *int64
	UpdatedAtMs               int64
}

func (s *Store) registryWriteTx(ctx context.Context) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("vault: begin registry tx: %w", err)
	}
	if err := s.setOperatorRLSTx(ctx, tx); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func (s *Store) registryForUpdateSuffix() string {
	if s.effectiveDialect(context.Background()) == port.DialectPostgres {
		return " FOR UPDATE"
	}
	return ""
}

// SyncKEKRegistry bootstraps vault_kek_registry rows for every ring key
// loaded at boot (TP-IMP-0052): new keys land ACTIVE_PRIMARY (the active
// ID) or DECRYPT_ONLY_REWRAPPING (previous ring keys), existing rows keep
// their lifecycle state (retired/shredded rows loaded again fail closed —
// a scrubbed key must never resurrect through a restart).
func (s *Store) SyncKEKRegistry(ctx context.Context, infos []KEKProviderInfo, activeKeyID string) error {
	if err := validateValidKeyID(activeKeyID); err != nil {
		return err
	}
	seenActive := false
	for _, info := range infos {
		if info.KeyID == activeKeyID {
			seenActive = true
		}
	}
	if !seenActive {
		return fmt.Errorf("%w: active kek_id %q is not in the loaded ring", ErrInvalidInput, activeKeyID)
	}
	tx, err := s.registryWriteTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.nowMs()
	for _, info := range infos {
		var state string
		err := tx.QueryRowContext(ctx, s.q(ctx, `SELECT state FROM vault_kek_registry WHERE kek_key_id = ?`), info.KeyID).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			newState := KEKStateDecryptOnlyRewrapping
			var activatedAt any
			if info.KeyID == activeKeyID {
				newState = KEKStateActivePrimary
				activatedAt = now
			}
			if _, err := tx.ExecContext(ctx, s.q(ctx, `
				INSERT INTO vault_kek_registry (kek_key_id, provider_kind, key_uri, state, envelope_format_version, is_primary_wrap_key, pending_rotation_obligation, version, created_at_ms, activated_at_ms, retired_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, 2, ?, ?, 1, ?, ?, NULL, ?)`),
				info.KeyID, info.ProviderKind, info.KeyURI, newState, info.KeyID == activeKeyID, false, now, activatedAt, now); err != nil {
				return fmt.Errorf("vault: insert kek registry %q: %w", info.KeyID, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("vault: read kek registry %q: %w", info.KeyID, err)
		}
		if state == KEKStateRetiredScrubbed || state == KEKStateCryptoShredded {
			return fmt.Errorf("%w: kek_id %q is %s but was loaded at boot", ErrCryptoShreddedIrreversible, info.KeyID, state)
		}
		if _, err := tx.ExecContext(ctx, s.q(ctx, `
			UPDATE vault_kek_registry SET provider_kind = ?, key_uri = ?, is_primary_wrap_key = ?, updated_at_ms = ?, version = version + 1 WHERE kek_key_id = ?`),
			info.ProviderKind, info.KeyURI, info.KeyID == activeKeyID, now, info.KeyID); err != nil {
			return fmt.Errorf("vault: update kek registry %q: %w", info.KeyID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("vault: commit kek registry sync: %w", err)
	}
	return nil
}

// SyncLoadedKEKRegistry bootstraps registry rows from whatever provider
// is currently loaded (rich ring infos when available, otherwise every
// loaded key ID as LOCAL_ENV — the static provider shape) and marks the
// provider's active key primary. Admin handlers call it before lifecycle
// operations so pre-TP-IMP-0052 deployments with an empty registry
// converge without a restart; it is idempotent and preserves existing
// lifecycle states.
func (s *Store) SyncLoadedKEKRegistry(ctx context.Context) error {
	activeKeyID, err := s.kek.ActiveKeyID(ctx)
	if err != nil {
		return err
	}
	var infos []KEKProviderInfo
	if ring, ok := s.kek.(interface{ LoadedInfos() []KEKProviderInfo }); ok {
		infos = ring.LoadedInfos()
	} else if loader, ok := s.kek.(interface{ LoadedKeyIDs() []string }); ok {
		for _, id := range loader.LoadedKeyIDs() {
			infos = append(infos, KEKProviderInfo{KeyID: id, ProviderKind: "LOCAL_ENV", KeyURI: id})
		}
	} else {
		infos = []KEKProviderInfo{{KeyID: activeKeyID, ProviderKind: "LOCAL_ENV", KeyURI: activeKeyID}}
	}
	return s.SyncKEKRegistry(ctx, infos, activeKeyID)
}

// ListKEKRegistry returns every registry row ordered by kek_key_id.
func (s *Store) ListKEKRegistry(ctx context.Context) ([]KEKRegistryEntry, error) {
	var out []KEKRegistryEntry
	err := s.withOperatorReadTx(ctx, func(q sqlQueryRowExecutor, _ port.Dialect) error {
		rows, err := q.QueryContext(ctx, s.q(ctx, `
			SELECT kek_key_id, provider_kind, key_uri, state, envelope_format_version, is_primary_wrap_key, pending_rotation_obligation, version, created_at_ms, activated_at_ms, retired_at_ms, updated_at_ms
			FROM vault_kek_registry ORDER BY kek_key_id ASC`))
		if err != nil {
			return fmt.Errorf("vault: list kek registry: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var e KEKRegistryEntry
			var isPrimary, pending port.FlexBool
			var activatedAt, retiredAt sql.NullInt64
			if err := rows.Scan(&e.KeyID, &e.ProviderKind, &e.KeyURI, &e.State, &e.EnvelopeFormatVersion, &isPrimary, &pending, &e.Version, &e.CreatedAtMs, &activatedAt, &retiredAt, &e.UpdatedAtMs); err != nil {
				return fmt.Errorf("vault: scan kek registry row: %w", err)
			}
			e.IsPrimary = bool(isPrimary)
			e.PendingRotationObligation = bool(pending)
			if activatedAt.Valid {
				v := activatedAt.Int64
				e.ActivatedAtMs = &v
			}
			if retiredAt.Valid {
				v := retiredAt.Int64
				e.RetiredAtMs = &v
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []KEKRegistryEntry{}
	}
	return out, nil
}

// CountKEKDependents counts live references to a KEK: org DEK rows still
// wrapped under it plus PASSED backup verification runs whose manifest
// references it. PostgreSQL delegates to the SECURITY DEFINER
// tanpopo_count_kek_dependents function under an operator transaction
// (FND-001: a tenant-scoped COUNT under FORCE RLS silently returns 0);
// SQLite mirrors the same two-table semantics in Go-side SQL.
func (s *Store) CountKEKDependents(ctx context.Context, kekKeyID string) (int64, error) {
	if err := validateValidKeyID(kekKeyID); err != nil {
		return 0, err
	}
	var total int64
	err := s.withOperatorReadTx(ctx, func(q sqlQueryRowExecutor, d port.Dialect) error {
		if d == port.DialectPostgres {
			// Requires EXECUTE for the serving pool role (migration 0008
			// grants tanpopo_cp_ops_app; the definer runs BYPASSRLS).
			var n int64
			if err := q.QueryRowContext(ctx, s.q(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents(?)`), kekKeyID).Scan(&n); err != nil {
				return fmt.Errorf("vault: count kek dependents: %w", err)
			}
			total = n
			return nil
		}
		var orgCount, backupCount int64
		if err := q.QueryRowContext(ctx, s.q(ctx, `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = ?`), kekKeyID).Scan(&orgCount); err != nil {
			return fmt.Errorf("vault: count org kek dependents: %w", err)
		}
		if err := q.QueryRowContext(ctx, s.q(ctx, `
			SELECT COUNT(*) FROM backup_verification_runs
			WHERE verdict = 'PASSED' AND EXISTS (SELECT 1 FROM json_each(referenced_kek_ids_jcs) WHERE value = ?)`), kekKeyID).Scan(&backupCount); err != nil {
			return fmt.Errorf("vault: count backup kek dependents: %w", err)
		}
		total = orgCount + backupCount
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Store) countKEKDependentsTx(ctx context.Context, tx *sql.Tx, kekKeyID string) (int64, error) {
	if s.effectiveDialect(ctx) == port.DialectPostgres {
		var n int64
		if err := tx.QueryRowContext(ctx, s.q(ctx, `SELECT tanpopo.tanpopo_count_kek_dependents(?)`), kekKeyID).Scan(&n); err != nil {
			return 0, fmt.Errorf("vault: count kek dependents: %w", err)
		}
		return n, nil
	}
	var orgCount, backupCount int64
	if err := tx.QueryRowContext(ctx, s.q(ctx, `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = ?`), kekKeyID).Scan(&orgCount); err != nil {
		return 0, fmt.Errorf("vault: count org kek dependents: %w", err)
	}
	if err := tx.QueryRowContext(ctx, s.q(ctx, `
		SELECT COUNT(*) FROM backup_verification_runs
		WHERE verdict = 'PASSED' AND EXISTS (SELECT 1 FROM json_each(referenced_kek_ids_jcs) WHERE value = ?)`), kekKeyID).Scan(&backupCount); err != nil {
		return 0, fmt.Errorf("vault: count backup kek dependents: %w", err)
	}
	return orgCount + backupCount, nil
}

// PromoteKEK transitions a STAGED or DECRYPT_ONLY_REWRAPPING registry key
// to ACTIVE_PRIMARY (LC-09 successor promotion): the previous primary
// drops to DECRYPT_ONLY_REWRAPPING in the same transaction, then the
// in-memory ring follows. Already-primary promotion is idempotent;
// retired/shredded keys fail closed irreversible.
func (s *Store) PromoteKEK(ctx context.Context, newKeyID string) error {
	if err := validateValidKeyID(newKeyID); err != nil {
		return err
	}
	tx, err := s.registryWriteTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var state string
	err = tx.QueryRowContext(ctx, s.q(ctx, `SELECT state FROM vault_kek_registry WHERE kek_key_id = ?`+s.registryForUpdateSuffix()), newKeyID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %q", ErrKEKRegistryNotFound, newKeyID)
	}
	if err != nil {
		return fmt.Errorf("vault: read kek registry %q: %w", newKeyID, err)
	}
	switch state {
	case KEKStateRetiredScrubbed, KEKStateCryptoShredded:
		return fmt.Errorf("%w: kek_id %q is %s", ErrCryptoShreddedIrreversible, newKeyID, state)
	case KEKStateActivePrimary:
		return tx.Commit()
	case KEKStateStaged, KEKStateDecryptOnlyRewrapping:
	default:
		return fmt.Errorf("%w: kek_id %q state %q", ErrKEKInvalidState, newKeyID, state)
	}
	// SA Medium-6: fail BEFORE commit when the provider cannot make the
	// target active — registry/provider divergence must never commit.
	if err := s.checkPromoteProvider(ctx, newKeyID); err != nil {
		return err
	}
	now := s.nowMs()
	if _, err := tx.ExecContext(ctx, s.q(ctx, `
		UPDATE vault_kek_registry SET state = 'DECRYPT_ONLY_REWRAPPING', is_primary_wrap_key = ?, updated_at_ms = ?, version = version + 1
		WHERE state = 'ACTIVE_PRIMARY' AND kek_key_id <> ?`), false, now, newKeyID); err != nil {
		return fmt.Errorf("vault: demote previous primary kek: %w", err)
	}
	if _, err := tx.ExecContext(ctx, s.q(ctx, `
		UPDATE vault_kek_registry SET state = 'ACTIVE_PRIMARY', is_primary_wrap_key = ?, activated_at_ms = COALESCE(activated_at_ms, ?), updated_at_ms = ?, version = version + 1 WHERE kek_key_id = ?`),
		true, now, now, newKeyID); err != nil {
		return fmt.Errorf("vault: promote kek %q: %w", newKeyID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("vault: commit kek promotion: %w", err)
	}
	// In-memory ring follows the committed registry state. A provider
	// without SetActive (single static key) needs no switch.
	if switcher, ok := s.kek.(interface{ SetActive(string) error }); ok {
		if err := switcher.SetActive(newKeyID); err != nil {
			return fmt.Errorf("vault: activate kek %q in provider: %w", newKeyID, err)
		}
	}
	return nil
}

// checkPromoteProvider verifies, before any registry mutation commits,
// that the loaded provider can actually make newKeyID active: either it
// already is active, or the provider supports SetActive switching and has
// the key loaded.
func (s *Store) checkPromoteProvider(ctx context.Context, newKeyID string) error {
	activeID, err := s.kek.ActiveKeyID(ctx)
	if err != nil {
		return fmt.Errorf("%w: cannot read provider active kek: %w", ErrKEKInvalidState, err)
	}
	if activeID == newKeyID {
		return nil
	}
	if _, canSwitch := s.kek.(interface{ SetActive(string) error }); !canSwitch {
		return fmt.Errorf("%w: provider cannot switch active kek to %q", ErrKEKInvalidState, newKeyID)
	}
	if loader, ok := s.kek.(interface{ LoadedKeyIDs() []string }); ok {
		for _, id := range loader.LoadedKeyIDs() {
			if id == newKeyID {
				return nil
			}
		}
		return fmt.Errorf("%w: provider has not loaded kek %q", ErrKEKInvalidState, newKeyID)
	}
	return nil
}

// RetireMasterKEK executes the LC-09 retirement sequence for a
// DECRYPT_ONLY_REWRAPPING key: registry lock + state gate, dependent
// count == 0 (tanpopo_count_kek_dependents), local RAM scrub
// (KEY_RETIRE), cluster convergence over every heartbeat row's
// loaded_kek_ids_json (no staleness exemption), then the terminal
// RETIRED_SCRUBBED transition.
// The local scrub deliberately precedes the convergence read: this node's
// own heartbeat row still lists the key until the next heartbeat tick, so
// a first attempt may return ErrClusterNodesNotConverged after scrubbing;
// retries are idempotent and succeed once heartbeats converge. Returns
// the live node IDs whose heartbeats were verified.
func (s *Store) RetireMasterKEK(ctx context.Context, kekKeyID string) ([]string, error) {
	if err := validateValidKeyID(kekKeyID); err != nil {
		return nil, err
	}
	tx, err := s.registryWriteTx(ctx)
	if err != nil {
		return nil, err
	}
	var state string
	err = tx.QueryRowContext(ctx, s.q(ctx, `SELECT state FROM vault_kek_registry WHERE kek_key_id = ?`+s.registryForUpdateSuffix()), kekKeyID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: %q", ErrKEKRegistryNotFound, kekKeyID)
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("vault: read kek registry %q: %w", kekKeyID, err)
	}
	switch state {
	case KEKStateRetiredScrubbed:
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: kek_id %q", ErrKEKAlreadyRetired, kekKeyID)
	case KEKStateCryptoShredded:
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: kek_id %q is %s", ErrCryptoShreddedIrreversible, kekKeyID, state)
	case KEKStateDecryptOnlyRewrapping:
	default:
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: kek_id %q state %q (retire requires DECRYPT_ONLY_REWRAPPING)", ErrKEKInvalidState, kekKeyID, state)
	}
	dependents, err := s.countKEKDependentsTx(ctx, tx, kekKeyID)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if dependents > 0 {
		_ = tx.Rollback()
		return nil, fmt.Errorf("%w: kek_id %q still wraps %d dependent(s)", ErrKEKHasActiveDependents, kekKeyID, dependents)
	}
	if err := tx.Rollback(); err != nil {
		return nil, fmt.Errorf("vault: release kek registry lock: %w", err)
	}

	// Local KEY_RETIRE scrub (cache eviction + provider removal).
	if err := s.RetireKEK(ctx, kekKeyID); err != nil {
		if errors.Is(err, ErrInvalidMasterKey) {
			return nil, fmt.Errorf("%w: kek_id %q is still active in the local provider: %w", ErrKEKInvalidState, kekKeyID, err)
		}
		return nil, fmt.Errorf("vault: scrub kek %q locally: %w", kekKeyID, err)
	}

	verified, err := s.clusterKEKConvergence(ctx, kekKeyID)
	if err != nil {
		return nil, err
	}

	tx2, err := s.registryWriteTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx2.Rollback() }()
	if err := s.finalizeKEKRetirementTx(ctx, tx2, kekKeyID); err != nil {
		return nil, err
	}
	if err := tx2.Commit(); err != nil {
		return nil, fmt.Errorf("vault: commit kek retirement: %w", err)
	}
	return verified, nil
}

// finalizeKEKRetirementTx recounts dependents inside the committing
// transaction (SA Low-1: a dependent created between the pre-check and
// the final transition must still abort with kek_has_active_dependents),
// then applies the terminal RETIRED_SCRUBBED transition.
func (s *Store) finalizeKEKRetirementTx(ctx context.Context, tx *sql.Tx, kekKeyID string) error {
	dependents, err := s.countKEKDependentsTx(ctx, tx, kekKeyID)
	if err != nil {
		return err
	}
	if dependents > 0 {
		return fmt.Errorf("%w: kek_id %q still wraps %d dependent(s)", ErrKEKHasActiveDependents, kekKeyID, dependents)
	}
	now := s.nowMs()
	res, err := tx.ExecContext(ctx, s.q(ctx, `
		UPDATE vault_kek_registry SET state = 'RETIRED_SCRUBBED', is_primary_wrap_key = ?, retired_at_ms = ?, updated_at_ms = ?, version = version + 1
		WHERE kek_key_id = ? AND state = 'DECRYPT_ONLY_REWRAPPING'`), false, now, now, kekKeyID)
	if err != nil {
		return fmt.Errorf("vault: retire kek %q: %w", kekKeyID, err)
	}
	if affected, err := res.RowsAffected(); err != nil || affected != 1 {
		var current string
		qerr := tx.QueryRowContext(ctx, s.q(ctx, `SELECT state FROM vault_kek_registry WHERE kek_key_id = ?`), kekKeyID).Scan(&current)
		if qerr == nil && current == KEKStateRetiredScrubbed {
			return fmt.Errorf("%w: kek_id %q", ErrKEKAlreadyRetired, kekKeyID)
		}
		if qerr == nil && current == KEKStateCryptoShredded {
			return fmt.Errorf("%w: kek_id %q is %s", ErrCryptoShreddedIrreversible, kekKeyID, current)
		}
		return fmt.Errorf("%w: kek_id %q changed state concurrently", ErrKEKInvalidState, kekKeyID)
	}
	return nil
}

// clusterKEKConvergence verifies that no active cluster heartbeat row
// still loads kekKeyID (TP-IMP-0056/BR-095-02 scope refinement: only
// READY_SERVING, DEGRADED, and MAINTENANCE_DRAINING nodes fence
// retirement; STOPPED_TOMBSTONED rows are retained history (FND-014)
// and must not block retirement forever). There is no staleness
// exemption among active rows: a stale row listing the KEK blocks (it
// may be a partitioned holder), and an unparseable loaded set fails
// closed. Returns every active node ID whose heartbeat was verified
// clean.
func (s *Store) clusterKEKConvergence(ctx context.Context, kekKeyID string) ([]string, error) {
	verified := []string{}
	err := s.withOperatorReadTx(ctx, func(q sqlQueryRowExecutor, _ port.Dialect) error {
		rows, err := q.QueryContext(ctx, s.q(ctx, `
			SELECT node_id, loaded_kek_ids_json, last_heartbeat_ms FROM cluster_nodes
			WHERE state IN ('READY_SERVING', 'DEGRADED', 'MAINTENANCE_DRAINING')
			ORDER BY node_id ASC`))
		if err != nil {
			return fmt.Errorf("vault: read cluster nodes for kek convergence: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var nodeID string
			var loadedRaw any
			var heartbeatMs int64
			if err := rows.Scan(&nodeID, &loadedRaw, &heartbeatMs); err != nil {
				return fmt.Errorf("vault: scan cluster node: %w", err)
			}
			verified = append(verified, nodeID)
			loaded, perr := parseLoadedKEKIDs(loadedRaw)
			if perr != nil {
				return fmt.Errorf("%w: node %q loaded_kek_ids_json unparseable", ErrClusterNodesNotConverged, nodeID)
			}
			for _, id := range loaded {
				if id == kekKeyID {
					return fmt.Errorf("%w: node %q still loads kek_id %q", ErrClusterNodesNotConverged, nodeID, kekKeyID)
				}
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return verified, nil
}

func parseLoadedKEKIDs(raw any) ([]string, error) {
	var text string
	switch v := raw.(type) {
	case []byte:
		text = string(v)
	case string:
		text = v
	case nil:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported loaded_kek_ids type %T", raw)
	}
	text = strings.TrimSpace(text)
	if text == "" || text == "null" {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(text), &ids); err != nil {
		return nil, err
	}
	return ids, nil
}
