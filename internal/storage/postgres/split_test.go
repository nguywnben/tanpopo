// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package postgres

import (
	"strings"
	"testing"
)

func TestSplitSQLStatements(t *testing.T) {
	t.Parallel()
	script := `-- leading comment; with semicolon
CREATE TABLE t1 (id int); -- trailing; comment
DO $do$
BEGIN
    PERFORM 1; -- inner; semicolon in comment
    RAISE NOTICE 'semi;colon in string';
END $do$;
CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS $$
BEGIN
    RETURN 1; -- body; comment
END;
$$;
SELECT E'esc\';ap string; still one statement';
SELECT $1, $$dollar;body$$, $tag$tagged;body$tag$;
SELECT 'nest' /* outer /* inner; */ still comment */ , 2;
CREATE INDEX CONCURRENTLY idx_x ON t1 (id);
`
	got := splitSQLStatements(script)
	if len(got) != 7 {
		t.Fatalf("want 7 statements, got %d:\n%s", len(got), strings.Join(got, "\n---\n"))
	}
	// Spot-check boundaries: DO block intact, function intact, E-string intact.
	if !strings.Contains(got[1], "END $do$;") {
		t.Fatalf("DO block split wrongly: %q", got[1])
	}
	if !strings.Contains(got[2], "RETURN 1;") || !strings.HasSuffix(strings.TrimSpace(got[2]), "$$;") {
		t.Fatalf("function body split wrongly: %q", got[2])
	}
	if !strings.Contains(got[3], "still one statement") {
		t.Fatalf("E-string split wrongly: %q", got[3])
	}
	if !strings.Contains(got[4], "$tag$tagged;body$tag$;") {
		t.Fatalf("tagged dollar quote split wrongly: %q", got[4])
	}
	if !strings.Contains(got[5], "still comment") {
		t.Fatalf("nested block comment split wrongly: %q", got[5])
	}
	if !strings.HasPrefix(got[6], "CREATE INDEX CONCURRENTLY") {
		t.Fatalf("last statement wrong: %q", got[6])
	}

	// Trailing partial statement (no semicolon) is kept as one fragment.
	partial := splitSQLStatements("  \n-- only a comment\nSELECT 1")
	if len(partial) != 1 || !strings.Contains(partial[0], "SELECT 1") {
		t.Fatalf("partial tail: got %d: %q", len(partial), partial)
	}
	// Comment-only input yields no executable statements beyond the fragment.
	empty := splitSQLStatements("-- nothing here;\n")
	if len(empty) != 1 {
		t.Fatalf("comment-only: got %d %q", len(empty), empty)
	}
}
