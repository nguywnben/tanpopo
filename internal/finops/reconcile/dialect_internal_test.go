// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package reconcile

import (
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// C2 (CR): usage_settlements.is_leaf_execution is BOOLEAN on PostgreSQL
// and INTEGER on SQLite; the predicate must branch by dialect.
func TestLeafPredicateDialects(t *testing.T) {
	if got := leafPredicate(port.DialectPostgres); !strings.Contains(got, "TRUE") {
		t.Fatalf("postgres leaf predicate = %q, want boolean TRUE form", got)
	}
	if got := leafPredicate(port.DialectSQLite); !strings.Contains(got, "= 1") {
		t.Fatalf("sqlite leaf predicate = %q, want = 1 form", got)
	}
}
