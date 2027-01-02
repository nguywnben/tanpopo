// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Multi-level organizational hierarchy (FEAT-066 / BR-066-01..03, LC-10):
// optional Enterprise -> Org -> OrgUnit (<= 6 levels, materialized paths,
// cycle/depth fencing) plus full member lifecycle (suspend/delete with
// last-owner protection). Zero-ceremony single-org default preserved:
// enterprises/org-units are purely additive.

const maxOrgUnitDepth = 6

var (
	ErrHierarchyCycle        = errors.New("auth: hierarchy_cycle_detected")
	ErrMaxHierarchyDepth     = errors.New("auth: max_hierarchy_depth_exceeded")
	ErrLastOrgOwnerProtected = errors.New("auth: last_org_owner_protected")
	ErrOrgResourceInUse      = errors.New("auth: resource_in_use")
	ErrEnterpriseNotFound    = errors.New("auth: enterprise_not_found")
	ErrOrgUnitNotFound       = errors.New("auth: org_unit_not_found")
)

// EnterpriseRecord is one enterprises row.
type EnterpriseRecord struct {
	ID                   string `json:"id"`
	Slug                 string `json:"slug"`
	DisplayName          string `json:"display_name"`
	Status               string `json:"status"`
	DomicileJurisdiction string `json:"domicile_jurisdiction,omitempty"`
	Version              int64  `json:"version"`
	CreatedAtMs          int64  `json:"created_at_ms"`
	UpdatedAtMs          int64  `json:"updated_at_ms"`
}

// OrgUnitRecord is one org_units row.
type OrgUnitRecord struct {
	ID               string  `json:"id"`
	OrgID            string  `json:"org_id"`
	ParentOrgUnitID  *string `json:"parent_org_unit_id"`
	Slug             string  `json:"slug"`
	DisplayName      string  `json:"display_name"`
	MaterializedPath string  `json:"materialized_path"`
	Depth            int     `json:"depth"`
	Status           string  `json:"status"`
	Version          int64   `json:"version"`
	CreatedAtMs      int64   `json:"created_at_ms"`
	UpdatedAtMs      int64   `json:"updated_at_ms"`
}

const enterpriseColumns = `id, slug, display_name, status, COALESCE(domicile_jurisdiction,''), version, created_at_ms, updated_at_ms`
const orgUnitColumns = `id, org_id, parent_org_unit_id, slug, display_name, materialized_path, depth, status, version, created_at_ms, updated_at_ms`

func scanEnterprise(row interface{ Scan(...any) error }) (*EnterpriseRecord, error) {
	var r EnterpriseRecord
	if err := row.Scan(&r.ID, &r.Slug, &r.DisplayName, &r.Status, &r.DomicileJurisdiction, &r.Version, &r.CreatedAtMs, &r.UpdatedAtMs); err != nil {
		return nil, err
	}
	return &r, nil
}

func scanOrgUnit(row interface{ Scan(...any) error }) (*OrgUnitRecord, error) {
	var r OrgUnitRecord
	var parentNS sql.NullString
	if err := row.Scan(&r.ID, &r.OrgID, &parentNS, &r.Slug, &r.DisplayName, &r.MaterializedPath, &r.Depth, &r.Status, &r.Version, &r.CreatedAtMs, &r.UpdatedAtMs); err != nil {
		return nil, err
	}
	if parentNS.Valid {
		v := parentNS.String
		r.ParentOrgUnitID = &v
	}
	return &r, nil
}

// withOpsTx runs fn in a SYSTEM-plane write tx (enterprises, BR-066).
func (s *LocalService) withOpsTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("auth: begin ops tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("auth: commit ops tx: %w", err)
	}
	return nil
}

func (s *LocalService) withOrgHierarchyTx(ctx context.Context, orgID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("auth: begin org tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == port.DialectPostgres {
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("auth: commit org tx: %w", err)
	}
	return nil
}

func newPrefixedID(prefix string) (string, error) {
	raw, err := idgen.New(idgen.PrefixPrincipal)
	if err != nil {
		return "", err
	}
	return prefix + "_" + raw[len(idgen.PrefixPrincipal)+1:], nil
}

// --- Enterprises (SYSTEM plane: OPERATOR-managed) ---

// CreateEnterprise registers a new enterprise grouping.
// validHierarchySlug restricts hierarchy slugs to lowercase DNS-label
// shape. Slugs become materialized-path segments, so `/`, `%`, `_` or
// whitespace would corrupt path-prefix cycle checks and LIKE subtree
// queries.
func validHierarchySlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 64 {
		return false
	}
	for i := 0; i < len(slug); i++ {
		c := slug[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(slug)-1:
		default:
			return false
		}
	}
	return true
}

// escapeLikePrefix escapes a materialized-path prefix for use as a LIKE
// pattern with ESCAPE '\' (guards pre-existing rows with wildcards).
func escapeLikePrefix(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (s *LocalService) CreateEnterprise(ctx context.Context, slug, displayName, domicile string) (*EnterpriseRecord, error) {
	slug = strings.TrimSpace(slug)
	displayName = strings.TrimSpace(displayName)
	if slug == "" || displayName == "" {
		return nil, fmt.Errorf("%w: enterprise slug and display_name required", port.ErrInvalidInput)
	}
	if !validHierarchySlug(slug) {
		return nil, fmt.Errorf("%w: enterprise slug must be 1-64 chars of [a-z0-9-], starting and ending alphanumeric", port.ErrInvalidInput)
	}
	id, err := newPrefixedID("ent")
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	var domicileVal any
	if strings.TrimSpace(domicile) != "" {
		domicileVal = strings.TrimSpace(domicile)
	}
	err = s.withOpsTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO enterprises (id, slug, display_name, status, domicile_jurisdiction, governance_ceiling_jcs, version, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, 'ACTIVE', ?, '{}', 1, ?, ?)`), id, slug, displayName, domicileVal, now, now); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: enterprise slug already exists", port.ErrAlreadyExists)
			}
			return fmt.Errorf("auth: insert enterprise: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetEnterprise(ctx, id)
}

// GetEnterprise loads one enterprise (ops plane read).
func (s *LocalService) GetEnterprise(ctx context.Context, enterpriseID string) (*EnterpriseRecord, error) {
	q := port.Rebind(s.dialect, `SELECT `+enterpriseColumns+` FROM enterprises WHERE id = ?`)
	if s.dialect != port.DialectPostgres {
		rec, err := scanEnterprise(s.db.QueryRowContext(ctx, q, enterpriseID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrEnterpriseNotFound
		}
		return rec, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, err
	}
	rec, serr := scanEnterprise(tx.QueryRowContext(ctx, q, enterpriseID))
	if errors.Is(serr, sql.ErrNoRows) {
		return nil, ErrEnterpriseNotFound
	}
	return rec, serr
}

// ListEnterprises returns all enterprises (ops plane).
func (s *LocalService) ListEnterprises(ctx context.Context) ([]EnterpriseRecord, error) {
	q := port.Rebind(s.dialect, `SELECT `+enterpriseColumns+` FROM enterprises ORDER BY created_at_ms ASC, id ASC`)
	collect := func(rows *sql.Rows) ([]EnterpriseRecord, error) {
		defer func() { _ = rows.Close() }()
		out := []EnterpriseRecord{}
		for rows.Next() {
			rec, err := scanEnterprise(rows)
			if err != nil {
				return nil, fmt.Errorf("auth: scan enterprise: %w", err)
			}
			out = append(out, *rec)
		}
		return out, rows.Err()
	}
	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, q)
		if err != nil {
			return nil, err
		}
		return collect(rows)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// UpdateEnterprise patches display fields and/or status (ACTIVE/SUSPENDED).
func (s *LocalService) UpdateEnterprise(ctx context.Context, enterpriseID string, displayName *string, domicile *string, status *string) (*EnterpriseRecord, error) {
	enterpriseID = strings.TrimSpace(enterpriseID)
	if enterpriseID == "" {
		return nil, fmt.Errorf("%w: enterprise_id required", port.ErrInvalidInput)
	}
	if status != nil && *status != "ACTIVE" && *status != "SUSPENDED" {
		return nil, fmt.Errorf("%w: enterprise status must be ACTIVE or SUSPENDED", port.ErrInvalidInput)
	}
	now := s.nowMs()
	err := s.withOpsTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanEnterprise(tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT `+enterpriseColumns+` FROM enterprises WHERE id = ?`), enterpriseID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEnterpriseNotFound
		}
		if err != nil {
			return fmt.Errorf("auth: load enterprise: %w", err)
		}
		name := cur.DisplayName
		if displayName != nil && strings.TrimSpace(*displayName) != "" {
			name = strings.TrimSpace(*displayName)
		}
		nextStatus := cur.Status
		if status != nil {
			nextStatus = *status
		}
		var domicileVal any
		if domicile != nil {
			if strings.TrimSpace(*domicile) != "" {
				domicileVal = strings.TrimSpace(*domicile)
			}
		} else if cur.DomicileJurisdiction != "" {
			domicileVal = cur.DomicileJurisdiction
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE enterprises SET display_name = ?, status = ?, domicile_jurisdiction = ?, version = version + 1, updated_at_ms = ?
			WHERE id = ?`), name, nextStatus, domicileVal, now, enterpriseID); err != nil {
			return fmt.Errorf("auth: update enterprise: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetEnterprise(ctx, enterpriseID)
}

// DeleteEnterprise removes an enterprise with no linked organizations
// (409 resource_in_use otherwise). Suspension is preferred via UpdateEnterprise.
func (s *LocalService) DeleteEnterprise(ctx context.Context, enterpriseID string) error {
	enterpriseID = strings.TrimSpace(enterpriseID)
	// Linked-org check needs the tenant plane on PG (organizations RLS);
	// probe via tenant txs is O(orgs) — enterprises are few, organizations
	// per enterprise are bounded by the link column scan on SQLite directly.
	if s.dialect != port.DialectPostgres {
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations WHERE enterprise_id = ?`, enterpriseID).Scan(&n)
		if err != nil {
			return fmt.Errorf("auth: count enterprise organizations: %w", err)
		}
		if n > 0 {
			return ErrOrgResourceInUse
		}
	} else {
		orgIDs, err := s.listAllOrgIDs(ctx)
		if err != nil {
			return err
		}
		for _, oid := range orgIDs {
			linked, found, err := s.organizationEnterpriseID(ctx, oid)
			if err != nil {
				return err
			}
			if found && linked != nil && *linked == enterpriseID {
				return ErrOrgResourceInUse
			}
		}
	}
	return s.withOpsTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `DELETE FROM enterprises WHERE id = ?`), enterpriseID)
		if err != nil {
			return fmt.Errorf("auth: delete enterprise: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrEnterpriseNotFound
		}
		return nil
	})
}

func (s *LocalService) organizationEnterpriseID(ctx context.Context, orgID string) (*string, bool, error) {
	q := port.Rebind(s.dialect, `SELECT enterprise_id FROM organizations WHERE id = ?`)
	var entNS sql.NullString
	if s.dialect != port.DialectPostgres {
		err := s.db.QueryRowContext(ctx, q, orgID).Scan(&entNS)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
	} else {
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, false, err
		}
		defer func() { _ = tx.Rollback() }()
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
			return nil, false, err
		}
		err = tx.QueryRowContext(ctx, q, orgID).Scan(&entNS)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	if !entNS.Valid {
		return nil, true, nil
	}
	v := entNS.String
	return &v, true, nil
}

// LinkOrganizationEnterprise sets (or clears, nil) organizations.enterprise_id.
func (s *LocalService) LinkOrganizationEnterprise(ctx context.Context, orgID string, enterpriseID *string) error {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return fmt.Errorf("%w: org_id required", port.ErrInvalidInput)
	}
	if enterpriseID != nil {
		if _, err := s.GetEnterprise(ctx, *enterpriseID); err != nil {
			return err
		}
	}
	now := s.nowMs()
	var entVal any
	if enterpriseID != nil {
		entVal = *enterpriseID
	}
	return s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE organizations SET enterprise_id = ?, version = version + 1, updated_at_ms = ? WHERE id = ?`),
			entVal, now, orgID)
		if err != nil {
			return fmt.Errorf("auth: link organization enterprise: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return port.ErrNotFound
		}
		return nil
	})
}

// --- OrgUnits (tenant plane, <= 6 levels) ---

func loadOrgUnitTx(ctx context.Context, tx *sql.Tx, dialect port.Dialect, orgID, unitID string) (*OrgUnitRecord, error) {
	rec, err := scanOrgUnit(tx.QueryRowContext(ctx, port.Rebind(dialect, `SELECT `+orgUnitColumns+` FROM org_units WHERE org_id = ? AND id = ?`), orgID, unitID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrgUnitNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load org unit: %w", err)
	}
	return rec, nil
}

// CreateOrgUnit adds a nested organizational unit (depth <= 6).
func (s *LocalService) CreateOrgUnit(ctx context.Context, orgID string, parentID *string, slug, displayName string) (*OrgUnitRecord, error) {
	orgID = strings.TrimSpace(orgID)
	slug = strings.TrimSpace(slug)
	displayName = strings.TrimSpace(displayName)
	if orgID == "" || slug == "" || displayName == "" {
		return nil, fmt.Errorf("%w: org_id, slug and display_name required", port.ErrInvalidInput)
	}
	if !validHierarchySlug(slug) {
		return nil, fmt.Errorf("%w: org unit slug must be 1-64 chars of [a-z0-9-], starting and ending alphanumeric", port.ErrInvalidInput)
	}
	id, err := newPrefixedID("ogu")
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	var created *OrgUnitRecord
	err = s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		depth := 1
		path := slug
		var parentVal any
		if parentID != nil && strings.TrimSpace(*parentID) != "" {
			parent, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, strings.TrimSpace(*parentID))
			if err != nil {
				return err
			}
			depth = parent.Depth + 1
			if depth > maxOrgUnitDepth {
				return ErrMaxHierarchyDepth
			}
			path = parent.MaterializedPath + "/" + slug
			parentVal = parent.ID
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			INSERT INTO org_units (id, org_id, parent_org_unit_id, slug, display_name, materialized_path, depth, status, version, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'ACTIVE', 1, ?, ?)`),
			id, orgID, parentVal, slug, displayName, path, depth, now, now); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: org unit slug already exists in org", port.ErrAlreadyExists)
			}
			return fmt.Errorf("auth: insert org unit: %w", err)
		}
		created = &OrgUnitRecord{
			ID: id, OrgID: orgID, ParentOrgUnitID: parentID, Slug: slug, DisplayName: displayName,
			MaterializedPath: path, Depth: depth, Status: "ACTIVE", Version: 1, CreatedAtMs: now, UpdatedAtMs: now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// GetOrgUnit loads one org unit.
func (s *LocalService) GetOrgUnit(ctx context.Context, orgID, unitID string) (*OrgUnitRecord, error) {
	if s.dialect != port.DialectPostgres {
		rec, err := scanOrgUnit(s.db.QueryRowContext(ctx, `SELECT `+orgUnitColumns+` FROM org_units WHERE org_id = ? AND id = ?`, orgID, unitID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrOrgUnitNotFound
		}
		return rec, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	return loadOrgUnitTx(ctx, tx, s.dialect, orgID, unitID)
}

// ListOrgUnits returns all units of an org ordered by materialized path.
func (s *LocalService) ListOrgUnits(ctx context.Context, orgID string) ([]OrgUnitRecord, error) {
	q := port.Rebind(s.dialect, `SELECT `+orgUnitColumns+` FROM org_units WHERE org_id = ? ORDER BY materialized_path ASC, id ASC`)
	collect := func(rows *sql.Rows) ([]OrgUnitRecord, error) {
		defer func() { _ = rows.Close() }()
		out := []OrgUnitRecord{}
		for rows.Next() {
			rec, err := scanOrgUnit(rows)
			if err != nil {
				return nil, fmt.Errorf("auth: scan org unit: %w", err)
			}
			out = append(out, *rec)
		}
		return out, rows.Err()
	}
	if s.dialect != port.DialectPostgres {
		rows, err := s.db.QueryContext(ctx, q, orgID)
		if err != nil {
			return nil, err
		}
		return collect(rows)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, q, orgID)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// UpdateOrgUnit patches name/slug/status and optionally reparents with
// cycle + depth fencing across the whole subtree.
func (s *LocalService) UpdateOrgUnit(ctx context.Context, orgID, unitID string, displayName *string, slug *string, parentID **string, status *string) (*OrgUnitRecord, error) {
	orgID = strings.TrimSpace(orgID)
	unitID = strings.TrimSpace(unitID)
	now := s.nowMs()
	var updated *OrgUnitRecord
	err := s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		cur, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, unitID)
		if err != nil {
			return err
		}
		nextName := cur.DisplayName
		if displayName != nil && strings.TrimSpace(*displayName) != "" {
			nextName = strings.TrimSpace(*displayName)
		}
		nextSlug := cur.Slug
		if slug != nil && strings.TrimSpace(*slug) != "" {
			nextSlug = strings.TrimSpace(*slug)
			if !validHierarchySlug(nextSlug) {
				return fmt.Errorf("%w: org unit slug must be 1-64 chars of [a-z0-9-], starting and ending alphanumeric", port.ErrInvalidInput)
			}
		}
		nextStatus := cur.Status
		if status != nil {
			if *status != "ACTIVE" && *status != "SUSPENDED" {
				return fmt.Errorf("%w: org unit status must be ACTIVE or SUSPENDED", port.ErrInvalidInput)
			}
			nextStatus = *status
		}
		nextParentID := cur.ParentOrgUnitID
		nextDepth := cur.Depth
		nextPath := cur.MaterializedPath
		reparent := parentID != nil
		if reparent {
			if *parentID == nil {
				nextParentID = nil
				nextDepth = 1
			} else {
				newParentID := strings.TrimSpace(**parentID)
				if newParentID == "" {
					return fmt.Errorf("%w: parent_org_unit_id empty", port.ErrInvalidInput)
				}
				if newParentID == unitID {
					return ErrHierarchyCycle
				}
				parent, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, newParentID)
				if err != nil {
					return err
				}
				// Cycle: new parent inside own subtree?
				if parent.MaterializedPath == cur.MaterializedPath || strings.HasPrefix(parent.MaterializedPath, cur.MaterializedPath+"/") {
					return ErrHierarchyCycle
				}
				nextParentID = &newParentID
				nextDepth = parent.Depth + 1
			}
			// Subtree depth budget: nextDepth + (maxDescendantDepth - cur.Depth) <= 6.
			var maxDescDepth int
			q := port.Rebind(s.dialect, `SELECT COALESCE(MAX(depth), ?) FROM org_units WHERE org_id = ? AND (materialized_path = ? OR materialized_path LIKE ? ESCAPE '\')`)
			if err := tx.QueryRowContext(ctx, q, cur.Depth, orgID, cur.MaterializedPath, escapeLikePrefix(cur.MaterializedPath)+"/%").Scan(&maxDescDepth); err != nil {
				return fmt.Errorf("auth: measure org unit subtree: %w", err)
			}
			if nextDepth+(maxDescDepth-cur.Depth) > maxOrgUnitDepth {
				return ErrMaxHierarchyDepth
			}
			base := nextSlug
			if nextParentID != nil {
				parent, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, *nextParentID)
				if err != nil {
					return err
				}
				base = parent.MaterializedPath + "/" + nextSlug
			} else if !reparent {
				base = nextSlug
			}
			nextPath = base
		} else if nextSlug != cur.Slug {
			// Slug rename without reparent: rebuild own path prefix.
			if cur.ParentOrgUnitID != nil {
				parent, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, *cur.ParentOrgUnitID)
				if err != nil {
					return err
				}
				nextPath = parent.MaterializedPath + "/" + nextSlug
			} else {
				nextPath = nextSlug
			}
		}
		pathChanged := nextPath != cur.MaterializedPath
		depthDelta := nextDepth - cur.Depth
		var parentVal any
		if nextParentID != nil {
			parentVal = *nextParentID
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE org_units SET slug = ?, display_name = ?, status = ?, parent_org_unit_id = ?, materialized_path = ?, depth = ?,
				version = version + 1, updated_at_ms = ? WHERE org_id = ? AND id = ?`),
			nextSlug, nextName, nextStatus, parentVal, nextPath, nextDepth, now, orgID, unitID); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: org unit slug already exists in org", port.ErrAlreadyExists)
			}
			return fmt.Errorf("auth: update org unit: %w", err)
		}
		if pathChanged || depthDelta != 0 {
			// Rewrite descendant prefixes/depths (materialized-path subtree).
			oldPrefix := cur.MaterializedPath + "/"
			newPrefix := nextPath + "/"
			rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
				SELECT id, materialized_path, depth FROM org_units WHERE org_id = ? AND materialized_path LIKE ? ESCAPE '\'`), orgID, escapeLikePrefix(oldPrefix)+"%")
			if err != nil {
				return fmt.Errorf("auth: load org unit descendants: %w", err)
			}
			type desc struct {
				id    string
				path  string
				depth int
			}
			var descs []desc
			for rows.Next() {
				var d desc
				if err := rows.Scan(&d.id, &d.path, &d.depth); err != nil {
					_ = rows.Close()
					return err
				}
				descs = append(descs, d)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			for _, d := range descs {
				newDescPath := newPrefix + strings.TrimPrefix(d.path, oldPrefix)
				if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
					UPDATE org_units SET materialized_path = ?, depth = depth + ?, version = version + 1, updated_at_ms = ?
					WHERE org_id = ? AND id = ?`), newDescPath, depthDelta, now, orgID, d.id); err != nil {
					return fmt.Errorf("auth: rewrite descendant org unit: %w", err)
				}
			}
		}
		rec, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, unitID)
		if err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteOrgUnit removes a leaf org unit (409 resource_in_use with children).
func (s *LocalService) DeleteOrgUnit(ctx context.Context, orgID, unitID string) error {
	orgID = strings.TrimSpace(orgID)
	unitID = strings.TrimSpace(unitID)
	return s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		if _, err := loadOrgUnitTx(ctx, tx, s.dialect, orgID, unitID); err != nil {
			return err
		}
		var children int
		q := port.Rebind(s.dialect, `SELECT COUNT(*) FROM org_units WHERE org_id = ? AND parent_org_unit_id = ?`)
		if err := tx.QueryRowContext(ctx, q, orgID, unitID).Scan(&children); err != nil {
			return fmt.Errorf("auth: count org unit children: %w", err)
		}
		if children > 0 {
			return ErrOrgResourceInUse
		}
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `DELETE FROM org_units WHERE org_id = ? AND id = ?`), orgID, unitID)
		if err != nil {
			return fmt.Errorf("auth: delete org unit: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrOrgUnitNotFound
		}
		return nil
	})
}

// --- Organization status + member lifecycle ---

// SetOrganizationStatus suspends/resumes an organization and revokes its
// sessions on suspend (BR-066-01 independent SUSPEND/RESUME).
// PatchOrganization applies a presence-aware organization patch
// atomically in one transaction: display_name, enterprise link, and
// status change together or not at all. enterpriseID is a tri-state
// (**string): nil = unchanged, non-nil pointing to nil = unlink,
// otherwise link the given enterprise.
func (s *LocalService) PatchOrganization(ctx context.Context, orgID string, displayName *string, enterpriseID **string, status *string) error {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return fmt.Errorf("%w: org_id required", port.ErrInvalidInput)
	}
	if status != nil && *status != "ACTIVE" && *status != "SUSPENDED" {
		return fmt.Errorf("%w: organization status must be ACTIVE or SUSPENDED", port.ErrInvalidInput)
	}
	if displayName != nil && strings.TrimSpace(*displayName) == "" {
		return fmt.Errorf("%w: display_name must not be empty", port.ErrInvalidInput)
	}
	if enterpriseID != nil && *enterpriseID != nil {
		if _, err := s.GetEnterprise(ctx, **enterpriseID); err != nil {
			return err
		}
	}
	now := s.nowMs()
	err := s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		if displayName == nil && enterpriseID == nil && status == nil {
			// Empty patch: existence check only, no version bump.
			var probe string
			err := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `SELECT id FROM organizations WHERE id = ?`), orgID).Scan(&probe)
			if errors.Is(err, sql.ErrNoRows) {
				return port.ErrNotFound
			}
			return err
		}
		sets := []string{"version = version + 1", "updated_at_ms = ?"}
		args := []any{now}
		if displayName != nil {
			sets = append(sets, "display_name = ?")
			args = append(args, strings.TrimSpace(*displayName))
		}
		if enterpriseID != nil {
			sets = append(sets, "enterprise_id = ?")
			if *enterpriseID == nil {
				args = append(args, nil)
			} else {
				args = append(args, **enterpriseID)
			}
		}
		if status != nil {
			sets = append(sets, "status = ?")
			args = append(args, *status)
		}
		args = append(args, orgID)
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE organizations SET `+strings.Join(sets, ", ")+` WHERE id = ?`), args...)
		if err != nil {
			return fmt.Errorf("auth: patch organization: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return port.ErrNotFound
		}
		if status != nil && *status == "SUSPENDED" {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
				UPDATE admin_sessions SET revoked_at_ms = ? WHERE org_id = ? AND revoked_at_ms IS NULL`), now, orgID); err != nil {
				return fmt.Errorf("auth: revoke organization sessions on suspend: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if status != nil {
		s.emitAudit(ctx, &orgID, "SYSTEM", "auth_local", "organization.status_changed", "organization", orgID, fmt.Sprintf(`{"status":%q}`, *status))
	}
	return nil
}

func (s *LocalService) SetOrganizationStatus(ctx context.Context, orgID, status string) error {
	orgID = strings.TrimSpace(orgID)
	if status != "ACTIVE" && status != "SUSPENDED" {
		return fmt.Errorf("%w: organization status must be ACTIVE or SUSPENDED", port.ErrInvalidInput)
	}
	now := s.nowMs()
	err := s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE organizations SET status = ?, version = version + 1, updated_at_ms = ? WHERE id = ?`), status, now, orgID)
		if err != nil {
			return fmt.Errorf("auth: set organization status: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return port.ErrNotFound
		}
		if status == "SUSPENDED" {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
				UPDATE admin_sessions SET revoked_at_ms = ? WHERE org_id = ? AND revoked_at_ms IS NULL`), now, orgID); err != nil {
				return fmt.Errorf("auth: revoke organization sessions on suspend: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, &orgID, "SYSTEM", "auth_local", "organization.status_changed", "organization", orgID, fmt.Sprintf(`{"status":%q}`, status))
	return nil
}

// loadOrgMemberTx loads a tenant principal row guard (any kind).
func (s *LocalService) loadOrgPrincipalTx(ctx context.Context, tx *sql.Tx, orgID, principalID string) (status, kind string, err error) {
	q := port.Rebind(s.dialect, `SELECT status, kind FROM principals WHERE id = ? AND org_id = ?`)
	err = tx.QueryRowContext(ctx, q, principalID, orgID).Scan(&status, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", port.ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("auth: load org principal: %w", err)
	}
	return status, kind, nil
}

// SuspendMember disables sign-in for a member and revokes live sessions +
// owned PATs (BR-066-02 member lifecycle). The last ORG_OWNER cannot be
// suspended (in-transaction fence in transitionMember).
func (s *LocalService) SuspendMember(ctx context.Context, orgID, memberID string) error {
	return s.transitionMember(ctx, orgID, memberID, PrincipalStatusSuspended, "member.suspended")
}

// DeleteMember deprovisions a member (status DISABLED + full credential
// revocation). The last ORG_OWNER is protected by an in-transaction fence
// in transitionMember (409 last_org_owner_protected).
func (s *LocalService) DeleteMember(ctx context.Context, orgID, memberID string) error {
	return s.transitionMember(ctx, orgID, memberID, PrincipalStatusDisabled, "member.deleted")
}

func (s *LocalService) transitionMember(ctx context.Context, orgID, memberID, nextStatus, auditEvent string) error {
	orgID = strings.TrimSpace(orgID)
	memberID = strings.TrimSpace(memberID)
	if orgID == "" || memberID == "" {
		return fmt.Errorf("%w: org_id and member_id required", port.ErrInvalidInput)
	}
	now := s.nowMs()
	var ownedTokenIDs []string
	err := s.withOrgHierarchyTx(ctx, orgID, func(tx *sql.Tx) error {
		status, kind, err := s.loadOrgPrincipalTx(ctx, tx, orgID, memberID)
		if err != nil {
			return err
		}
		_ = status
		if kind == PrincipalKindAdminServiceToken {
			return port.ErrNotFound // service principals use service-account lifecycle
		}
		// Serialize the owner-count fence per org: under PG
		// read-committed, two concurrent transitions of two owners could
		// both read "another owner exists" before either commits.
		if s.dialect == port.DialectPostgres {
			if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('tanpopo-owner-fence:' || $1)::bigint)`, orgID); err != nil {
				return fmt.Errorf("auth: lock org owner fence: %w", err)
			}
		}
		// Last-owner fence inside the transition transaction: suspending
		// or deleting the final ORG_OWNER would orphan the org.
		var isOwner int
		q := port.Rebind(s.dialect, `SELECT COUNT(*) FROM role_bindings WHERE org_id = ? AND principal_id = ? AND scope_type = 'ORG' AND role_name = 'ORG_OWNER'`)
		if err := tx.QueryRowContext(ctx, q, orgID, memberID).Scan(&isOwner); err != nil {
			return fmt.Errorf("auth: probe member owner roles: %w", err)
		}
		if isOwner > 0 {
			var others int
			q2 := port.Rebind(s.dialect, `SELECT COUNT(*) FROM role_bindings WHERE org_id = ? AND scope_type = 'ORG' AND role_name = 'ORG_OWNER' AND principal_id <> ?`)
			if err := tx.QueryRowContext(ctx, q2, orgID, memberID).Scan(&others); err != nil {
				return fmt.Errorf("auth: count remaining org owners: %w", err)
			}
			if others == 0 {
				return ErrLastOrgOwnerProtected
			}
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE principals SET status = ?, version = version + 1, updated_at_ms = ? WHERE id = ? AND org_id = ?`),
			nextStatus, now, memberID, orgID); err != nil {
			return fmt.Errorf("auth: transition member status: %w", err)
		}
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_sessions SET revoked_at_ms = ? WHERE principal_id = ? AND org_id = ? AND revoked_at_ms IS NULL`),
			now, memberID, orgID); err != nil {
			return fmt.Errorf("auth: revoke member sessions: %w", err)
		}
		rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
			SELECT id FROM admin_api_tokens WHERE principal_id = ? AND org_id = ? AND token_kind = 'PAT' AND state <> 'REVOKED'`),
			memberID, orgID)
		if err != nil {
			return fmt.Errorf("auth: load member PATs: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			ownedTokenIDs = append(ownedTokenIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE admin_api_tokens SET state = ?, revoked_at_ms = ?, version = version + 1, updated_at_ms = ?
			WHERE principal_id = ? AND org_id = ? AND token_kind = 'PAT' AND state <> 'REVOKED'`),
			TokenStateRevoked, now, now, memberID, orgID); err != nil {
			return fmt.Errorf("auth: revoke member PATs: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, tid := range ownedTokenIDs {
		if err := s.recordCredentialRevoked(ctx, TokenKindPAT, tid, memberID, &orgID, now); err != nil {
			return err
		}
	}
	s.emitAudit(ctx, &orgID, "SYSTEM", "auth_local", auditEvent, "principal", memberID, `{}`)
	return nil
}
