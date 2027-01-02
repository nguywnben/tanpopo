// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0077 (Tech Lead ruling 01a2ad85 item 2a): read/load of
// data_classification_policies rows into the snapshot view only.
// No schema or migration change: rows are read when the table
// exists and tolerated as an empty catalog when it does not (the
// runtime schema is owned downstream).

package snapshot

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ClassificationPolicyView is one data_classification_policies row.
type ClassificationPolicyView struct {
	ID                  string
	OrgID               string
	ProjectID           *string
	JurisdictionProfile string
	PIIAction           string // BLOCK_422 | REDACT_IRREVERSIBLE | REVERSIBLE_TOKENIZE_RAM
	EntityDetectorsJCS  string
	FailClosedOnFault   bool
	UpdatedAtMs         int64
}

func (v *ClassificationPolicyView) clone() *ClassificationPolicyView {
	if v == nil {
		return nil
	}
	out := *v
	if v.ProjectID != nil {
		pid := *v.ProjectID
		out.ProjectID = &pid
	}
	return &out
}

type classificationCatalogView struct {
	byOrg      map[string][]*ClassificationPolicyView
	corruptErr error
}

func loadClassificationSQL(ctx context.Context, tx *sql.Tx, d port.Dialect) *classificationCatalogView {
	cat := &classificationCatalogView{byOrg: make(map[string][]*ClassificationPolicyView)}
	loadClassificationFilteredSQL(ctx, tx, d, cat, "", false)
	return cat
}

func loadClassificationForOrgSQL(ctx context.Context, tx *sql.Tx, d port.Dialect, orgID string, cat *classificationCatalogView) {
	loadClassificationFilteredSQL(ctx, tx, d, cat, orgID, true)
}

func classificationTableMissing(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "does not exist")
}

func loadClassificationFilteredSQL(ctx context.Context, tx *sql.Tx, d port.Dialect, cat *classificationCatalogView, orgID string, filterOrg bool) {
	if cat.corruptErr != nil {
		return
	}
	query := `
		SELECT id, org_id, project_id, jurisdiction_profile, pii_action,
		       entity_detectors_jcs, fail_closed_on_fault, updated_at_ms
		FROM data_classification_policies
	`
	if filterOrg {
		// pgx does not rewrite '?' placeholders (PostgreSQL parses
		// '?' as the JSON existence operator) — bind $1 on PG.
		ph := "?"
		if d == port.DialectPostgres {
			ph = "$1"
		}
		query += ` WHERE org_id = ` + ph
	}
	query += `
		ORDER BY project_id DESC, updated_at_ms DESC, id ASC
	`
	// On PostgreSQL a failed query aborts the surrounding
	// transaction even when the error is swallowed here, which
	// would poison the rest of the snapshot load (25P02 on the
	// next org). Run the speculative read under a
	// savepoint we roll back to on any query error.
	var rows *sql.Rows
	var err error
	if d == port.DialectPostgres {
		if _, serr := tx.ExecContext(ctx, `SAVEPOINT classification_load`); serr != nil {
			cat.corruptErr = fmt.Errorf("classification savepoint: %w", serr)
			return
		}
	}
	spOpen := d == port.DialectPostgres
	defer func() {
		if spOpen {
			_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT classification_load`)
		}
	}()
	if filterOrg {
		rows, err = tx.QueryContext(ctx, query, orgID)
	} else {
		rows, err = tx.QueryContext(ctx, query)
	}
	if err != nil {
		if spOpen {
			_, _ = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT classification_load`)
			spOpen = false
		}
		if classificationTableMissing(err) {
			return // empty catalog; table owned by downstream schema work
		}
		cat.corruptErr = fmt.Errorf("query data_classification_policies: %w", err)
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			v        ClassificationPolicyView
			project  sql.NullString
			failBool flexBool
		)
		if scanErr := rows.Scan(
			&v.ID, &v.OrgID, &project, &v.JurisdictionProfile, &v.PIIAction,
			&v.EntityDetectorsJCS, &failBool, &v.UpdatedAtMs,
		); scanErr != nil {
			cat.corruptErr = fmt.Errorf("scan classification row: %w", scanErr)
			return
		}
		if project.Valid && strings.TrimSpace(project.String) != "" {
			pid := project.String
			v.ProjectID = &pid
		}
		v.FailClosedOnFault = bool(failBool)
		row := v
		cat.byOrg[row.OrgID] = append(cat.byOrg[row.OrgID], &row)
	}
	if err := rows.Err(); err != nil {
		if classificationTableMissing(err) {
			cat.corruptErr = nil
			return
		}
		cat.corruptErr = fmt.Errorf("iterate classification rows: %w", err)
	}
}

// ClassificationPolicyFor resolves the most-specific classification
// policy for (orgID, projectID): project-scoped rows win over
// org-global rows; within a tier the freshest row (then lowest id)
// wins, matching the loader ordering.
func (s *ConfigSnapshot) ClassificationPolicyFor(orgID, projectID string) (ClassificationPolicyView, bool) {
	if s == nil || s.classifications == nil || s.classifications.corruptErr != nil {
		return ClassificationPolicyView{}, false
	}
	rows := s.classifications.byOrg[orgID]
	if len(rows) == 0 {
		return ClassificationPolicyView{}, false
	}
	if projectID != "" {
		for _, r := range rows {
			if r.ProjectID != nil && *r.ProjectID == projectID {
				return *r.clone(), true
			}
		}
	}
	for _, r := range rows {
		if r.ProjectID == nil {
			return *r.clone(), true
		}
	}
	return ClassificationPolicyView{}, false
}

// ClassificationPolicyFor resolves via the current snapshot.
func (m *Manager) ClassificationPolicyFor(orgID, projectID string) (ClassificationPolicyView, bool) {
	if m == nil {
		return ClassificationPolicyView{}, false
	}
	snap := m.snap.Load()
	if snap == nil {
		return ClassificationPolicyView{}, false
	}
	return snap.ClassificationPolicyFor(orgID, projectID)
}

// ClassificationHealthErr mirrors PoliciesHealthErr for the
// classification catalog (missing table is healthy-empty).
func (s *ConfigSnapshot) ClassificationHealthErr() error {
	if s == nil || s.classifications == nil {
		return nil
	}
	if s.classifications.corruptErr != nil {
		return fmt.Errorf("classification catalog corrupted: %v", s.classifications.corruptErr)
	}
	return nil
}
