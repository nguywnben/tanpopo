// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 (FEAT-051, FND-004): LC-12 legal-hold preservation for TTL
// reaping. Active legal_hold_matters (DUAL_CUSTODY_ACTIVE,
// PERIODIC_REVIEW_DUE, RELEASE_PENDING_SECOND_APPROVER) preserve matching
// telemetry records: a trace is held when its org matches, its created_at_ms
// falls inside the matter window, and either its project is in the matter's
// scoped project list or a custodian row binds (project, subject
// pseudonym). Held records are never purged; non-held records purge on
// schedule. Hold loading fails closed: any load error aborts the purge.
package ttl

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type legalMatter struct {
	orgID        string
	windowFromMs int64
	windowToMs   int64
	projects     map[string]bool
	// custodians keys are projectID + "\x00" + custodianPseudonym.
	custodians map[string]bool
	// custodianProjects holds projects with any custodian row (used for
	// subject-less debug payload blobs: preservation-biased).
	custodianProjects map[string]bool
}

type legalHolds struct {
	matters []legalMatter
	byOrg   map[string][]int
}

func activeHoldStatesSQL() string {
	return "'DUAL_CUSTODY_ACTIVE','PERIODIC_REVIEW_DUE','RELEASE_PENDING_SECOND_APPROVER'"
}

type holdQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// loadLegalHolds reads active matters and their custodians. Errors abort
// the purge (fail closed) except when the hold tables do not exist yet
// (pre-0030 fixture databases), which is detected by dialect probe.
//
// SA H1: on PostgreSQL the hold tables are FORCE RLS with tenant policies
// only — a pooled query without org context sees zero rows and would purge
// held records. Holds therefore load per-org inside SetOrgRLSTx
// transactions, mirroring the purge batches.
func (c *Cleaner) loadLegalHolds(ctx context.Context) (*legalHolds, error) {
	out := &legalHolds{byOrg: map[string][]int{}}
	exists, err := c.holdTablesExist(ctx)
	if err != nil {
		return nil, err
	}
	if !exists {
		return out, nil
	}
	if c.dialect == port.DialectPostgres {
		return c.loadLegalHoldsPostgres(ctx, out)
	}
	return c.loadLegalHoldsFrom(ctx, c.db, out)
}

// setOrgHoldsRLSTx scopes a holds-read transaction to one org. Besides
// the tenant org context it also sets app.migration_tx='on': the frozen
// migrator_maintenance policy on the hold tables requires it, so a
// migrator-owned cleaner pool (single-binary deployments) can read holds
// instead of silently seeing zero rows. Tenant roles ignore the flag
// (their policies key on current_org_id only).
func setOrgHoldsRLSTx(ctx context.Context, tx *sql.Tx, orgID string) error {
	if err := port.SetOrgRLSTx(ctx, tx, port.DialectPostgres, orgID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.migration_tx', 'on', true)`); err != nil {
		return fmt.Errorf("ttl: set migration tx context for legal holds: %w", err)
	}
	return nil
}

func (c *Cleaner) loadLegalHoldsPostgres(ctx context.Context, out *legalHolds) (*legalHolds, error) {
	listTx, err := c.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("ttl: begin list orgs tx for legal holds: %w", err)
	}
	orgIDs, listErr := port.ListOrgIDsTx(ctx, listTx, c.dialect)
	_ = listTx.Rollback()
	if listErr != nil {
		return nil, listErr
	}
	for _, orgID := range orgIDs {
		tx, err := c.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, fmt.Errorf("ttl: begin legal holds tx org %s: %w", orgID, err)
		}
		if err := setOrgHoldsRLSTx(ctx, tx, orgID); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		_, lerr := c.loadLegalHoldsFrom(ctx, tx, out)
		_ = tx.Rollback()
		if lerr != nil {
			return nil, lerr
		}
	}
	return out, nil
}

// loadLegalHoldsFrom loads matters+custodians visible to q (pooled SQLite
// connection or an org-scoped PG transaction) into out.
func (c *Cleaner) loadLegalHoldsFrom(ctx context.Context, q holdQuerier, out *legalHolds) (*legalHolds, error) {
	index := map[string]int{} // org\x00matter -> matter index (this load only)
	qText := port.Rebind(c.dialect, fmt.Sprintf(`
		SELECT org_id, id, scoped_project_ids_jcs, window_from_ms, window_to_ms
		FROM legal_hold_matters
		WHERE state IN (%s)`, activeHoldStatesSQL()))
	rows, err := q.QueryContext(ctx, qText)
	if err != nil {
		return nil, fmt.Errorf("ttl: load legal hold matters: %w", err)
	}
	for rows.Next() {
		var orgID, matterID string
		var scopedRaw []byte
		var fromMs, toMs int64
		if err := rows.Scan(&orgID, &matterID, &scopedRaw, &fromMs, &toMs); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("ttl: scan legal hold matter: %w", err)
		}
		var projects []string
		if len(strings.TrimSpace(string(scopedRaw))) > 0 {
			if err := json.Unmarshal(scopedRaw, &projects); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("ttl: parse scoped_project_ids_jcs for matter %s: %w", matterID, err)
			}
		}
		m := legalMatter{
			orgID:             orgID,
			windowFromMs:      fromMs,
			windowToMs:        toMs,
			projects:          map[string]bool{},
			custodians:        map[string]bool{},
			custodianProjects: map[string]bool{},
		}
		for _, proj := range projects {
			m.projects[proj] = true
		}
		key := orgID + "\x00" + matterID
		index[key] = len(out.matters)
		out.matters = append(out.matters, m)
		out.byOrg[orgID] = append(out.byOrg[orgID], index[key])
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("ttl: iterate legal hold matters: %w", err)
	}
	_ = rows.Close()
	if len(index) == 0 {
		return out, nil
	}
	cq := port.Rebind(c.dialect, `SELECT org_id, matter_id, project_id, custodian_pseudonym FROM legal_hold_custodians`)
	crows, err := q.QueryContext(ctx, cq)
	if err != nil {
		return nil, fmt.Errorf("ttl: load legal hold custodians: %w", err)
	}
	defer crows.Close()
	for crows.Next() {
		var orgID, matterID, projectID, pseudonym string
		if err := crows.Scan(&orgID, &matterID, &projectID, &pseudonym); err != nil {
			return nil, fmt.Errorf("ttl: scan legal hold custodian: %w", err)
		}
		idx, ok := index[orgID+"\x00"+matterID]
		if !ok {
			continue
		}
		out.matters[idx].custodians[projectID+"\x00"+pseudonym] = true
		out.matters[idx].custodianProjects[projectID] = true
	}
	if err := crows.Err(); err != nil {
		return nil, fmt.Errorf("ttl: iterate legal hold custodians: %w", err)
	}
	return out, nil
}

// holdTablesExist distinguishes a genuinely absent hold schema (pre-0030
// fixtures, ErrNoRows / zero catalog rows) from probe errors, which abort
// the purge fail-closed (SA L1).
func (c *Cleaner) holdTablesExist(ctx context.Context) (bool, error) {
	if c.dialect == port.DialectPostgres {
		var n int
		err := c.db.QueryRowContext(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename = 'legal_hold_matters'`).Scan(&n)
		if err != nil {
			return false, fmt.Errorf("ttl: probe legal hold tables: %w", err)
		}
		return n > 0, nil
	}
	var name string
	err := c.db.QueryRowContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name='legal_hold_matters'`).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ttl: probe legal hold tables: %w", err)
	}
	return name == "legal_hold_matters", nil
}

// traceHeld reports whether a trace record is preserved by an active hold.
func (h *legalHolds) traceHeld(orgID, projectID, subjectPseudonym string, createdAtMs int64) bool {
	if h == nil {
		return false
	}
	for _, idx := range h.byOrg[orgID] {
		m := &h.matters[idx]
		if createdAtMs < m.windowFromMs || createdAtMs > m.windowToMs {
			continue
		}
		if m.projects[projectID] {
			return true
		}
		if subjectPseudonym != "" && m.custodians[projectID+"\x00"+subjectPseudonym] {
			return true
		}
	}
	return false
}

// blobHeld reports whether a debug payload blob (no subject pseudonym) is
// preserved: project-scoped matters and custodian-bound projects hold it.
func (h *legalHolds) blobHeld(orgID, projectID string, createdAtMs int64) bool {
	if h == nil {
		return false
	}
	for _, idx := range h.byOrg[orgID] {
		m := &h.matters[idx]
		if createdAtMs < m.windowFromMs || createdAtMs > m.windowToMs {
			continue
		}
		if m.projects[projectID] || m.custodianProjects[projectID] {
			return true
		}
	}
	return false
}
