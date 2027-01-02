// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// Row is one extension_ui_descriptors record: one validated descriptor
// document mounted at one slot of one extension version.
type Row struct {
	ID                 string
	ExtensionVersionID string
	SlotName           string
	SchemaVersion      string
	DescriptorJSON     []byte
	DescriptorSHA256   string
	RequiredPermission string
	CreatedMs          int64
}

// ListEntry joins a descriptor row back to its installation/package.
type ListEntry struct {
	InstallationID string
	PackageID      string
	Row            Row
}

// Store is the persistence port for extension_ui_descriptors. The table
// is created by migrations 0034 (SQLite) / 0014 (PostgreSQL); this unit
// owns only the gateway (creation owned by TP-IMP-0050/0051).
type Store interface {
	UpsertDescriptor(ctx context.Context, row Row) error
	ListByVersion(ctx context.Context, extensionVersionID string) ([]Row, error)
	ListByInstallation(ctx context.Context, installationID string) ([]ListEntry, error)
	// ListByOrg returns descriptor rows for installations enabled under
	// the given organization extension policy (orgID empty = instance-wide
	// operator view, still RBAC-gated by the caller).
	ListByOrg(ctx context.Context, orgID string) ([]ListEntry, error)
}

// SQLStore is the dual-engine SQLStore implementation.
type SQLStore struct {
	db      *sql.DB
	dialect port.Dialect
	nowMs   func() int64
}

var _ Store = (*SQLStore)(nil)

// NewSQLStore constructs the gateway fail-closed on a nil DB.
func NewSQLStore(db *sql.DB) (*SQLStore, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: ui store requires a database", port.ErrInvalidInput)
	}
	return &SQLStore{
		db:      db,
		dialect: port.DetectDialect(context.Background(), db),
		nowMs:   func() int64 { return time.Now().UTC().UnixMilli() },
	}, nil
}

// RowIDFor derives the deterministic row id for (version, slot): stable
// across re-persistence of the same version/slot (upsert semantics).
func RowIDFor(extensionVersionID, slot string) string {
	sum := sha256.Sum256([]byte(extensionVersionID + "|" + slot))
	return "eui_" + hex.EncodeToString(sum[:13])
}

func (s *SQLStore) UpsertDescriptor(ctx context.Context, row Row) error {
	if row.ExtensionVersionID == "" || row.SlotName == "" || len(row.DescriptorJSON) == 0 || len(row.DescriptorSHA256) != 64 {
		return fmt.Errorf("%w: descriptor row is incomplete", port.ErrInvalidInput)
	}
	if row.ID == "" {
		row.ID = RowIDFor(row.ExtensionVersionID, row.SlotName)
	}
	if row.CreatedMs == 0 {
		row.CreatedMs = s.nowMs()
	}
	if row.SchemaVersion == "" {
		row.SchemaVersion = SchemaVersion
	}
	if row.RequiredPermission == "" {
		row.RequiredPermission = "extensions:ui:read"
	}
	q := port.Rebind(s.dialect, `
		INSERT INTO extension_ui_descriptors
			(id, extension_version_id, slot_name, schema_version, descriptor_jcs_json, descriptor_sha256, i18n_catalogs_jcs, required_permission, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, '{}', ?, ?)
		ON CONFLICT (extension_version_id, slot_name) DO UPDATE SET
			schema_version = excluded.schema_version,
			descriptor_jcs_json = excluded.descriptor_jcs_json,
			descriptor_sha256 = excluded.descriptor_sha256,
			required_permission = excluded.required_permission`)
	_, err := s.db.ExecContext(ctx, q,
		row.ID, row.ExtensionVersionID, row.SlotName, row.SchemaVersion,
		string(row.DescriptorJSON), row.DescriptorSHA256, row.RequiredPermission, row.CreatedMs)
	if err != nil {
		return fmt.Errorf("ui store: upsert descriptor: %w", err)
	}
	return nil
}

const descriptorRowColumns = `d.id, d.extension_version_id, d.slot_name, d.schema_version, d.descriptor_jcs_json, d.descriptor_sha256, d.required_permission, d.created_at_ms`

func scanRow(scanner func(dest ...any) error) (Row, error) {
	var row Row
	var descriptorJSON, schemaVersion string
	if err := scanner(&row.ID, &row.ExtensionVersionID, &row.SlotName, &schemaVersion, &descriptorJSON, &row.DescriptorSHA256, &row.RequiredPermission, &row.CreatedMs); err != nil {
		return Row{}, err
	}
	row.SchemaVersion = schemaVersion
	row.DescriptorJSON = []byte(descriptorJSON)
	return row, nil
}

func (s *SQLStore) ListByVersion(ctx context.Context, extensionVersionID string) ([]Row, error) {
	q := port.Rebind(s.dialect, `SELECT `+descriptorRowColumns+`
		FROM extension_ui_descriptors d
		WHERE d.extension_version_id = ?
		ORDER BY d.slot_name`)
	rows, err := s.db.QueryContext(ctx, q, extensionVersionID)
	if err != nil {
		return nil, fmt.Errorf("ui store: list by version: %w", err)
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		row, err := scanRow(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("ui store: scan descriptor row: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *SQLStore) ListByInstallation(ctx context.Context, installationID string) ([]ListEntry, error) {
	q := port.Rebind(s.dialect, `SELECT i.id, v.package_id, `+descriptorRowColumns+`
		FROM extension_installations i
		JOIN extension_versions v ON v.id = i.active_version_id
		JOIN extension_ui_descriptors d ON d.extension_version_id = v.id
		WHERE i.id = ?
		ORDER BY d.slot_name`)
	return s.scanEntries(ctx, q, installationID)
}

func (s *SQLStore) ListByOrg(ctx context.Context, orgID string) ([]ListEntry, error) {
	base := `SELECT i.id, v.package_id, ` + descriptorRowColumns + `
		FROM extension_installations i
		JOIN extension_versions v ON v.id = i.active_version_id
		JOIN extension_ui_descriptors d ON d.extension_version_id = v.id`
	var q string
	var args []any
	if orgID != "" {
		q = port.Rebind(s.dialect, base+`
			JOIN org_extension_policies p ON p.package_id = v.package_id AND p.org_id = ?
			WHERE p.enabled = `+port.BoolExpr(s.dialect, true)+`
			ORDER BY i.created_at_ms DESC, d.slot_name`)
		args = append(args, orgID)
	} else {
		q = port.Rebind(s.dialect, base+` ORDER BY i.created_at_ms DESC, d.slot_name`)
	}
	return s.scanEntries(ctx, q, args...)
}

func (s *SQLStore) scanEntries(ctx context.Context, query string, args ...any) ([]ListEntry, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ui store: list entries: %w", err)
	}
	defer rows.Close()
	var out []ListEntry
	for rows.Next() {
		var entry ListEntry
		var descriptorJSON, schemaVersion string
		if err := rows.Scan(
			&entry.InstallationID, &entry.PackageID,
			&entry.Row.ID, &entry.Row.ExtensionVersionID, &entry.Row.SlotName, &schemaVersion,
			&descriptorJSON, &entry.Row.DescriptorSHA256, &entry.Row.RequiredPermission, &entry.Row.CreatedMs,
		); err != nil {
			return nil, fmt.Errorf("ui store: scan entry: %w", err)
		}
		entry.Row.SchemaVersion = schemaVersion
		entry.Row.DescriptorJSON = []byte(descriptorJSON)
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ErrDescriptorNotFound reports that no active descriptor exists for an
// installation (distinct from a validation failure of stored bytes).
var ErrDescriptorNotFound = errors.New("ui: no active descriptor for installation")
