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

func activeHoldStatesSQL(dialect port.Dialect) string {
	states := "'DUAL_CUSTODY_ACTIVE','PERIODIC_REVIEW_DUE','RELEASE_PENDING_SECOND_APPROVER'"
	return states
}

// loadLegalHolds reads active matters and their custodians. Errors abort
// the purge (fail closed) except when the hold tables do not exist yet
// (pre-0030 fixture databases), which is detected by dialect probe.
func (c *Cleaner) loadLegalHolds(ctx context.Context) (*legalHolds, error) {
	out := &legalHolds{byOrg: map[string][]int{}}
	if !c.holdTablesExist(ctx) {
		return out, nil
	}
	q := port.Rebind(c.dialect, fmt.Sprintf(`
		SELECT org_id, id, scoped_project_ids_jcs, window_from_ms, window_to_ms
		FROM legal_hold_matters
		WHERE state IN (%s)`, activeHoldStatesSQL(c.dialect)))
	rows, err := c.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("ttl: load legal hold matters: %w", err)
	}
	defer rows.Close()
	index := map[string]int{} // org\x00matter -> matter index
	for rows.Next() {
		var orgID, matterID string
		var scopedRaw []byte
		var fromMs, toMs int64
		if err := rows.Scan(&orgID, &matterID, &scopedRaw, &fromMs, &toMs); err != nil {
			return nil, fmt.Errorf("ttl: scan legal hold matter: %w", err)
		}
		var projects []string
		if len(strings.TrimSpace(string(scopedRaw))) > 0 {
			if err := json.Unmarshal(scopedRaw, &projects); err != nil {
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
		for _, p := range projects {
			m.projects[p] = true
		}
		key := orgID + "\x00" + matterID
		index[key] = len(out.matters)
		out.matters = append(out.matters, m)
		out.byOrg[orgID] = append(out.byOrg[orgID], index[key])
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ttl: iterate legal hold matters: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(out.matters) == 0 {
		return out, nil
	}
	cq := port.Rebind(c.dialect, `SELECT org_id, matter_id, project_id, custodian_pseudonym FROM legal_hold_custodians`)
	crows, err := c.db.QueryContext(ctx, cq)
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

func (c *Cleaner) holdTablesExist(ctx context.Context) bool {
	if c.dialect == port.DialectPostgres {
		var n int
		err := c.db.QueryRowContext(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename = 'legal_hold_matters'`).Scan(&n)
		return err == nil && n > 0
	}
	var name string
	err := c.db.QueryRowContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name='legal_hold_matters'`).Scan(&name)
	return err == nil && name == "legal_hold_matters"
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

// --- partition seal helpers (used by partition_lifecycle.go) ---

var errNoSealSigner = fmt.Errorf("ttl: no audit partition seal signer configured")

// sealExists reports whether an audit_partition_seals row exists.
func (c *Cleaner) sealExists(ctx context.Context, partitionName string) (bool, error) {
	q := port.Rebind(c.dialect, `SELECT partition_name FROM audit_partition_seals WHERE partition_name = ? LIMIT 1`)
	var name string
	err := c.db.QueryRowContext(ctx, q, partitionName).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ttl: check audit partition seal %s: %w", partitionName, err)
	}
	return name == partitionName, nil
}
