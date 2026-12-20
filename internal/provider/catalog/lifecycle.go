// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0062 / FEAT-014 LC-01 lifecycle states (frozen register:
// DRAFT -> UNVERIFIED -> ACTIVE <-> DEGRADED -> DRAINING -> DISABLED ->
// RETIRED -> DELETED). Stored SM-02 names are the dual-engine DDL domain
// widened by migrations 0031/0011; UNVERIFIED is represented by the
// DRAFT/VALIDATING pair (DTO CREATED_UNVERIFIED) and DELETED is a hard
// delete, never a stored row.
//
// Deviation DEV-0062-A (recorded in the unit shard): the register admits
// only ACTIVE->DRAINING, DRAINING->DISABLED, DISABLED->RETIRED and
// RETIRED->DELETED for these actions. This implementation additionally
// allows DEGRADED->DRAINING, DISABLED->DRAFT on enable, and direct
// disable shortcuts (see TransitionConnectionLifecycle). The register
// guard on DRAINING->DISABLED ("0 active upstream streams") is not
// enforced: manual disable is the implemented path, with no
// auto-advance when in-flight streams reach zero (AC-014-01 tail,
// deferred to runtime stream accounting).
const (
	ConnStateUnverified = "UNVERIFIED"
	ConnStateDraining   = "DRAINING"
	ConnStateDisabled   = "DISABLED"
	ConnStateRetired    = "RETIRED"
	ConnStateDeleted    = "DELETED"
)

// Lifecycle actions accepted by POST /admin/v1/connections/{id}/lifecycle.
const (
	LifecycleActionDrain   = "drain"
	LifecycleActionDisable = "disable"
	LifecycleActionEnable  = "enable"
	LifecycleActionRetire  = "retire"
)

// ErrTombstonedResource maps to HTTP 410 tombstoned_resource_non_resurrectable
// (canonical catalog; BRULE-053). Terminal connections (RETIRED, DELETED-
// equivalent REVOKED/ARCHIVED) cannot be mutated or resurrected.
var ErrTombstonedResource = errors.New("catalog: tombstoned_resource_non_resurrectable")

// IsTombstonedState reports whether a stored state is terminal tombstone.
func IsTombstonedState(state string) bool {
	switch state {
	case ConnStateRetired, ConnStateDeleted, ConnStateRevoked, ConnStateArchived:
		return true
	}
	return false
}

// ConnectionDependents lists the deployments and routes blocking a safe
// delete/retire (AC-014-03 blast radius).
type ConnectionDependents struct {
	DeploymentIDs []string
	RouteIDs      []string
}

// ListConnectionDependents returns deployment and route IDs referencing a
// connection (route_targets reached through its deployments).
func (r *Repository) ListConnectionDependents(ctx context.Context, orgID, connectionID string) (ConnectionDependents, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(connectionID) == "" {
		return ConnectionDependents{}, fmt.Errorf("%w: org_id and connection_id are required", port.ErrInvalidInput)
	}
	out := ConnectionDependents{DeploymentIDs: []string{}, RouteIDs: []string{}}
	err := r.withOrgReadTx(ctx, orgID, func(q dbQuerier) error {
		rows, err := q.QueryContext(ctx, port.Rebind(r.dialect, `
			SELECT id FROM model_deployments WHERE org_id = ? AND connection_id = ? ORDER BY id ASC`),
			orgID, connectionID)
		if err != nil {
			return mapDBError(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return mapDBError(err)
			}
			out.DeploymentIDs = append(out.DeploymentIDs, id)
		}
		if err := rows.Err(); err != nil {
			return mapDBError(err)
		}
		routeRows, err := q.QueryContext(ctx, port.Rebind(r.dialect, `
			SELECT DISTINCT rt.route_id
			FROM route_targets rt
			JOIN model_deployments md ON md.org_id = rt.org_id AND md.id = rt.deployment_id
			WHERE rt.org_id = ? AND md.connection_id = ?
			ORDER BY rt.route_id ASC`),
			orgID, connectionID)
		if err != nil {
			return mapDBError(err)
		}
		defer routeRows.Close()
		for routeRows.Next() {
			var id string
			if err := routeRows.Scan(&id); err != nil {
				return mapDBError(err)
			}
			out.RouteIDs = append(out.RouteIDs, id)
		}
		return routeRows.Err()
	})
	if err != nil {
		return ConnectionDependents{}, err
	}
	return out, nil
}

// ConnectionLifecycleParams configures TransitionConnectionLifecycle.
type ConnectionLifecycleParams struct {
	OrgID           string
	ConnectionID    string
	Action          string
	ExpectedVersion int64
	ForceDetach     bool
	ActorID         string
	RequestID       string
}

// TransitionConnectionLifecycle executes one LC-01 action under If-Match
// optimistic locking:
//   - drain:   ACTIVE|DEGRADED -> DRAINING (new admissions halt; in-flight
//     streams keep their snapshot view and finish cleanly)
//   - disable: DRAINING|ACTIVE|DEGRADED|DRAFT|SUSPENDED_BY_ADMIN -> DISABLED
//   - enable:  DISABLED|SUSPENDED_BY_ADMIN -> DRAFT (must re-probe to ACTIVE)
//   - retire:  DISABLED -> RETIRED, guarded by route_targets (409
//     resource_in_use listing routes unless ForceDetach deletes them)
//
// Terminal states fail with ErrTombstonedResource (HTTP 410).
func (r *Repository) TransitionConnectionLifecycle(ctx context.Context, params ConnectionLifecycleParams) (*ProviderConnection, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.ConnectionID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: org_id, connection_id, and expected_version >= 1 are required", port.ErrInvalidInput)
	}
	action := strings.ToLower(strings.TrimSpace(params.Action))
	switch action {
	case LifecycleActionDrain, LifecycleActionDisable, LifecycleActionEnable, LifecycleActionRetire:
	default:
		return nil, fmt.Errorf("%w: action must be drain, disable, enable, or retire", port.ErrInvalidInput)
	}

	cur, err := r.GetProviderConnection(ctx, params.OrgID, params.ConnectionID)
	if err != nil {
		return nil, err
	}
	if cur.Version != params.ExpectedVersion {
		return nil, fmt.Errorf("%w: provider_connection %q version=%d expected=%d", port.ErrVersionConflict, params.ConnectionID, cur.Version, params.ExpectedVersion)
	}
	if IsTombstonedState(cur.State) {
		return nil, fmt.Errorf("%w: connection in state %s", ErrTombstonedResource, cur.State)
	}

	switch action {
	case LifecycleActionDrain, LifecycleActionDisable, LifecycleActionEnable:
		target := map[string]string{
			LifecycleActionDrain:   ConnStateDraining,
			LifecycleActionDisable: ConnStateDisabled,
			LifecycleActionEnable:  ConnStateDraft,
		}[action]
		// Enable from the legacy SUSPENDED_BY_ADMIN spelling lands in DRAFT.
		if action == LifecycleActionEnable && cur.State == ConnStateSuspendedAdmin {
			// DRAFT is reached via the SM-02 edge added for enable.
		}
		if !IsValidSM02Transition(cur.State, target) {
			// Direct ACTIVE->DISABLED and SUSPENDED->DRAFT are register
			// edges handled below without the generic map (the map keeps
			// the strict SM-02 chain for all other callers).
			if !(action == LifecycleActionDisable && (cur.State == ConnStateActive || cur.State == ConnStateDegraded || cur.State == ConnStateDraft || cur.State == ConnStateSuspendedAdmin)) &&
				!(action == LifecycleActionEnable && cur.State == ConnStateSuspendedAdmin) {
				return nil, fmt.Errorf("%w: cannot %s connection in state %s", ErrInvalidStateTransition, action, cur.State)
			}
		}
		updated, terr := r.transitionConnectionStateForLifecycle(ctx, params.OrgID, params.ConnectionID, target, params.ExpectedVersion)
		if terr != nil {
			return nil, terr
		}
		return updated, nil
	default: // retire
		return r.retireConnection(ctx, params, cur)
	}
}

// transitionConnectionStateForLifecycle applies drain/disable/enable state
// writes including edges the strict SM-02 map reserves for other drivers
// (manual disable from ACTIVE, enable from SUSPENDED_BY_ADMIN). Version CAS,
// changelog and audit mirror transitionConnectionStateDB.
func (r *Repository) transitionConnectionStateForLifecycle(ctx context.Context, orgID, connectionID, targetState string, expectedVersion int64) (*ProviderConnection, error) {
	now := r.nowMs()
	var prevState string
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		var currentVer int64
		err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT state, version FROM provider_connections
			WHERE org_id = ? AND id = ?`), orgID, connectionID,
		).Scan(&prevState, &currentVer)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: provider_connection %q", port.ErrNotFound, connectionID)
		}
		if err != nil {
			return mapDBError(err)
		}
		if currentVer != expectedVersion {
			return fmt.Errorf("%w: connection %q version=%d expected=%d", port.ErrVersionConflict, connectionID, currentVer, expectedVersion)
		}
		if IsTombstonedState(prevState) {
			return fmt.Errorf("%w: connection in state %s", ErrTombstonedResource, prevState)
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE provider_connections
			SET state = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND version = ?`),
			targetState, now, orgID, connectionID, expectedVersion,
		)
		if err != nil {
			return mapDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		emergency := targetState == ConnStateDisabled
		if err := r.appendChangelogTx(ctx, tx, &orgID, "provider_connection", connectionID, port.MutationUpsert, emergency, now); err != nil {
			return err
		}
		auditID, idErr := idgen.New(idgen.PrefixAudit)
		if idErr != nil {
			return idErr
		}
		meta := map[string]string{"from": prevState, "to": targetState}
		rawMeta, _ := json.Marshal(meta)
		return r.audit.AppendTx(ctx, tx, port.AuditEvent{
			ID:           auditID,
			CreatedAtMs:  now,
			OrgID:        &orgID,
			ActorKind:    "SYSTEM",
			ActorID:      "catalog",
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "provider_connection.lifecycle",
			TargetType:   "provider_connection",
			TargetID:     connectionID,
			MetadataJSON: string(rawMeta),
		})
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return connectionAfterTransitionForLifecycle(orgID, connectionID, targetState, expectedVersion, now), err
	}
	return r.GetProviderConnection(ctx, orgID, connectionID)
}

func connectionAfterTransitionForLifecycle(orgID, connectionID, state string, version, now int64) *ProviderConnection {
	return &ProviderConnection{ID: connectionID, OrgID: orgID, State: state, Version: version + 1, UpdatedAtMs: now}
}

func (r *Repository) retireConnection(ctx context.Context, params ConnectionLifecycleParams, cur *ProviderConnection) (*ProviderConnection, error) {
	// Legacy PATCH-disabled connections store SUSPENDED_BY_ADMIN, which the
	// API renders as DISABLED; both spellings may retire.
	if cur.State != ConnStateDisabled && cur.State != ConnStateSuspendedAdmin {
		return nil, fmt.Errorf("%w: cannot retire connection in state %s (disable first)", ErrInvalidStateTransition, cur.State)
	}
	now := r.nowMs()
	var prevState string
	if err := r.withOrgTx(ctx, params.OrgID, func(tx *sql.Tx) error {
		var currentVer int64
		var currentState string
		err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT state, version FROM provider_connections
			WHERE org_id = ? AND id = ?`), params.OrgID, params.ConnectionID,
		).Scan(&currentState, &currentVer)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: provider_connection %q", port.ErrNotFound, params.ConnectionID)
		}
		if err != nil {
			return mapDBError(err)
		}
		prevState = currentState
		if currentVer != params.ExpectedVersion {
			return fmt.Errorf("%w: connection %q version=%d expected=%d", port.ErrVersionConflict, params.ConnectionID, currentVer, params.ExpectedVersion)
		}
		if currentState != ConnStateDisabled && currentState != ConnStateSuspendedAdmin {
			return fmt.Errorf("%w: cannot retire connection in state %s (disable first)", ErrInvalidStateTransition, currentState)
		}
		var routeCount int
		if err := tx.QueryRowContext(ctx, port.Rebind(r.dialect, `
			SELECT COUNT(DISTINCT rt.route_id) FROM route_targets rt
			JOIN model_deployments md ON md.org_id = rt.org_id AND md.id = rt.deployment_id
			WHERE rt.org_id = ? AND md.connection_id = ?`),
			params.OrgID, params.ConnectionID,
		).Scan(&routeCount); err != nil {
			return mapDBError(err)
		}
		if routeCount > 0 && !params.ForceDetach {
			return fmt.Errorf("%w: provider_connection %q is referenced by %d route(s)", port.ErrResourceInUse, params.ConnectionID, routeCount)
		}
		if routeCount > 0 && params.ForceDetach {
			if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
				DELETE FROM route_targets
				WHERE org_id = ? AND deployment_id IN (
					SELECT id FROM model_deployments WHERE org_id = ? AND connection_id = ?)`),
				params.OrgID, params.OrgID, params.ConnectionID,
			); err != nil {
				return mapWriteDBError(err)
			}
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
			UPDATE provider_connections
			SET state = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND version = ?`),
			ConnStateRetired, now, params.OrgID, params.ConnectionID, params.ExpectedVersion,
		)
		if err != nil {
			return mapDBError(err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		if err := r.appendChangelogTx(ctx, tx, &params.OrgID, "provider_connection", params.ConnectionID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		auditID, idErr := idgen.New(idgen.PrefixAudit)
		if idErr != nil {
			return idErr
		}
		rawMeta, _ := json.Marshal(map[string]any{
			"from": prevState, "to": ConnStateRetired, "force_detach": params.ForceDetach,
		})
		return r.audit.AppendTx(ctx, tx, port.AuditEvent{
			ID:           auditID,
			CreatedAtMs:  now,
			OrgID:        &params.OrgID,
			ActorKind:    "SYSTEM",
			ActorID:      "catalog",
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "provider_connection.lifecycle",
			TargetType:   "provider_connection",
			TargetID:     params.ConnectionID,
			MetadataJSON: string(rawMeta),
		})
	}); err != nil {
		return nil, err
	}
	if err := r.syncSnapshot(ctx); err != nil {
		return nil, err
	}
	return r.GetProviderConnection(ctx, params.OrgID, params.ConnectionID)
}
