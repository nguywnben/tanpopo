// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package rollup

import (
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// C1 (CR): two-argument MAX() is SQLite-only; PostgreSQL needs GREATEST.
func TestWatermarkUpsertSQLDialects(t *testing.T) {
	pg := watermarkUpsertSQL(port.DialectPostgres)
	if !strings.Contains(pg, "GREATEST(") || strings.Contains(pg, "MAX(") {
		t.Fatalf("postgres watermark upsert must use GREATEST, got: %s", pg)
	}
	lite := watermarkUpsertSQL(port.DialectSQLite)
	if !strings.Contains(lite, "MAX(") {
		t.Fatalf("sqlite watermark upsert must use MAX, got: %s", lite)
	}
}
