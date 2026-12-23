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

// rollup_watermarks has no PUBLIC policy (unlike usage_rollups_hourly):
// tenant roles pass via org setting, migrator role via migration_tx.
func TestWatermarkRLSContextSQLDialects(t *testing.T) {
	if got := watermarkRLSContextSQL(port.DialectPostgres); !strings.Contains(got, "app.migration_tx") {
		t.Fatalf("postgres watermark RLS context = %q, want migration_tx set_config", got)
	}
	if got := watermarkRLSContextSQL(port.DialectSQLite); got != "" {
		t.Fatalf("sqlite watermark RLS context = %q, want empty", got)
	}
}
