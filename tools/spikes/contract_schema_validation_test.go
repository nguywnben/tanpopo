package spikes_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"gopkg.in/yaml.v3"
	_ "modernc.org/sqlite"
)

func TestContractProtoCompilesCleanly(t *testing.T) {
	protoDir := filepath.Join("..", "..", "proto")
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			ImportPaths: []string{protoDir},
		}),
	}
	files, err := compiler.Compile(context.Background(), "tanpopo/extension/v1/runtime.proto")
	if err != nil {
		t.Fatalf("runtime.proto failed to compile via protocompile: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("expected compiled FileDescriptor for runtime.proto")
	}
	fd := files[0]
	services := fd.Services()
	if services.Len() == 0 {
		t.Fatalf("expected >= 1 gRPC/ConnectRPC service in runtime.proto")
	}

	foundMethods := make(map[string]bool)
	for i := 0; i < services.Len(); i++ {
		svc := services.Get(i)
		methods := svc.Methods()
		for j := 0; j < methods.Len(); j++ {
			foundMethods[string(methods.Get(j).Name())] = true
		}
	}
	requiredRPCs := []string{
		"TransformRequest",
		"TransformResponse",
		"TransformStreamChunk",
		"ExtractUsage",
		"NormalizeError",
		"InspectNativeRequest",
		"BuildValidationProbe",
		"VerifyValidationResult",
	}
	for _, rpcName := range requiredRPCs {
		if !foundMethods[rpcName] {
			t.Errorf("runtime.proto missing required RPC %q (found: %v)", rpcName, foundMethods)
		}
	}
	t.Logf("PROTO VERIFIED: runtime.proto compiled cleanly with %d services and %d RPC methods", services.Len(), len(foundMethods))
}

func collectInternalRefs(node any, out *[]string) {
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			if k == "$ref" {
				if s, ok := val.(string); ok && strings.HasPrefix(s, "#/") {
					*out = append(*out, s)
				}
			} else {
				collectInternalRefs(val, out)
			}
		}
	case []any:
		for _, item := range v {
			collectInternalRefs(item, out)
		}
	}
}

func resolveJSONPointer(root map[string]any, ref string) bool {
	parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
	var cur any = root
	for _, rawPart := range parts {
		part := strings.ReplaceAll(strings.ReplaceAll(rawPart, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		next, exists := m[part]
		if !exists {
			return false
		}
		cur = next
	}
	return true
}

func TestOpenAPISpecsParseAndResolveAllInternalRefs(t *testing.T) {
	specs := []struct {
		relPath       string
		requiredPaths []string
	}{
		{
			relPath: filepath.Join("..", "..", "openapi", "dataplane-v1.yaml"),
			requiredPaths: []string{
				"/v1/chat/completions",
				"/v1/responses",
				"/v1/embeddings",
				"/v1/models",
				"/v1/rerank",
				"/mcp",
			},
		},
		{
			relPath: filepath.Join("..", "..", "openapi", "admin-v1.yaml"),
			requiredPaths: []string{
				"/admin/v1/bootstrap/status",
				"/admin/v1/bootstrap/complete",
				"/admin/v1/organizations",
				"/admin/v1/playground/sessions",
				"/admin/v1/routes/explain",
			},
		},
	}

	for _, sp := range specs {
		raw, err := os.ReadFile(sp.relPath)
		if err != nil {
			t.Fatalf("read %s: %v", sp.relPath, err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("YAML parse error in %s: %v", sp.relPath, err)
		}
		ver, _ := doc["openapi"].(string)
		if !strings.HasPrefix(ver, "3.1") {
			t.Fatalf("%s expected openapi 3.1.x, got %q", sp.relPath, ver)
		}
		pathsMap, ok := doc["paths"].(map[string]any)
		if !ok || len(pathsMap) == 0 {
			t.Fatalf("%s missing non-empty paths object", sp.relPath)
		}
		for _, reqP := range sp.requiredPaths {
			if _, exists := pathsMap[reqP]; !exists {
				t.Errorf("%s missing required path %q", sp.relPath, reqP)
			}
		}
		var refs []string
		collectInternalRefs(doc, &refs)
		for _, r := range refs {
			if !resolveJSONPointer(doc, r) {
				t.Errorf("%s has unresolved internal $ref %q", sp.relPath, r)
			}
		}
		t.Logf("OPENAPI VERIFIED: %s (%s) parsed cleanly with %d paths and %d resolved internal $refs",
			filepath.Base(sp.relPath), ver, len(pathsMap), len(refs))
	}
}

// parsePGSpecCheckColumns extracts ordered column names per base table from
// the PostgreSQL spec-check fixture (CREATE TABLE tanpopo.<name> blocks).
// Monthly child partitions and _default partitions are skipped: they are not
// part of the 129-table parity catalog.
func parsePGSpecCheckColumns(pgSQL string) map[string][]string {
	out := map[string][]string{}
	for idx := 0; idx < len(pgSQL); {
		m := indexCreateTableTanpopo(pgSQL[idx:])
		if m < 0 {
			break
		}
		start := idx + m
		rest := pgSQL[start:]
		open := strings.Index(rest, "(")
		afterPrefix := rest[len("CREATE TABLE tanpopo."):]
		nameEnd := len(afterPrefix)
		for i, c := range afterPrefix {
			if c == ' ' || c == '(' || c == '\n' || c == '\t' {
				nameEnd = i
				break
			}
		}
		name := afterPrefix[:nameEnd]
		if isPartitionChildName(name) || open < 0 {
			idx = start + len("CREATE TABLE tanpopo.") + len(name)
			continue
		}
		body, consumed := splitBalancedParens(rest[open:])
		if consumed < 0 {
			break
		}
		var cols []string
		for _, part := range splitTopLevelCommas(body) {
			fields := strings.Fields(strings.TrimSpace(part))
			if len(fields) == 0 {
				continue
			}
			head := strings.Trim(fields[0], `"`)
			switch strings.ToUpper(head) {
			case "PRIMARY", "UNIQUE", "CHECK", "CONSTRAINT", "FOREIGN", "EXCLUDE", "LIKE":
				continue
			}
			cols = append(cols, head)
		}
		out[name] = cols
		idx = start + open + consumed
	}
	return out
}

func indexCreateTableTanpopo(s string) int {
	return strings.Index(s, "CREATE TABLE tanpopo.")
}

func isPartitionChildName(name string) bool {
	if strings.HasSuffix(name, "_default") {
		return true
	}
	if len(name) > 8 {
		suffix := name[len(name)-8:]
		if suffix[0] == '_' && suffix[5] == '_' {
			year, month := suffix[1:5], suffix[6:8]
			isDigits := func(s string) bool {
				for _, c := range s {
					if c < '0' || c > '9' {
						return false
					}
				}
				return true
			}
			if isDigits(year) && isDigits(month) {
				return true
			}
		}
	}
	return false
}

// splitBalancedParens returns the inside of the parenthesized group starting
// at s[0]=='(' and the consumed byte count including the closing paren.
func splitBalancedParens(s string) (string, int) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[1:i], i + 1
			}
		}
	}
	return "", -1
}

func splitTopLevelCommas(body string) []string {
	var parts []string
	depth := 0
	start := 0
	inString := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inString {
			if c == '\'' {
				inString = false
			}
			continue
		}
		switch c {
		case '\'':
			inString = true
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, body[start:i])
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(body[start:]) != "" {
		parts = append(parts, body[start:])
	}
	return parts
}

// TestPhysicalSQLiteAndPostgresSchemaParityAndConstraints is the TP-IMP-0051
// FND-011 contract proof over db/spec-check/: the SQLite fixture executes
// live (STRICT, FK + immutability triggers enforced) and its ordered
// 130-table / 1,785-column inventory must equal the PostgreSQL fixture's
// parsed inventory exactly. Live PostgreSQL 16 execution of the migration
// chain is proven separately in internal/storage/postgres (tp0051 live
// tests, CI Stage 2); scripts/ci/check.go --db-parity compares the live
// SQLite migration chain against these fixtures.
func TestPhysicalSQLiteAndPostgresSchemaParityAndConstraints(t *testing.T) {
	sqlitePath := filepath.Join("..", "..", "db", "spec-check", "sqlite_schema.sql")
	pgPath := filepath.Join("..", "..", "db", "spec-check", "postgres_schema.sql")

	sqliteSQL, err := os.ReadFile(sqlitePath)
	if err != nil {
		t.Fatalf("read sqlite_schema.sql: %v", err)
	}
	pgSQL, err := os.ReadFile(pgPath)
	if err != nil {
		t.Fatalf("read postgres_schema.sql: %v", err)
	}

	pgInv := parsePGSpecCheckColumns(string(pgSQL))
	if len(pgInv) != 130 {
		t.Fatalf("postgres_schema.sql: parsed %d base tables, want 130", len(pgInv))
	}
	pgCols := 0
	forceBase := map[string]bool{}
	for _, line := range strings.Split(string(pgSQL), "\n") {
		if strings.Contains(line, "FORCE ROW LEVEL SECURITY") && strings.Contains(line, "ALTER TABLE tanpopo.") {
			name := line[strings.Index(line, "tanpopo.")+len("tanpopo."):]
			name = strings.Fields(name)[0]
			if !isPartitionChildName(name) {
				forceBase[name] = true
			}
		}
	}
	if len(forceBase) != 110 {
		t.Fatalf("postgres_schema.sql: %d FORCE RLS base tables, want 110 (DOC-09 section 2 + TP-IMP-0060 scim_groups)", len(forceBase))
	}
	for _, line := range strings.Split(string(pgSQL), "\n") {
		if strings.HasPrefix(line, "GRANT") && strings.Contains(line, "DELETE") &&
			strings.Contains(line, "ON TABLE tanpopo.usage_settlements") &&
			strings.Contains(line, "TO tanpopo_dp_app") {
			t.Fatalf("postgres_schema.sql grants DELETE on usage_settlements to tanpopo_dp_app (zero-DELETE invariant): %s", line)
		}
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("enable foreign_keys: %v", err)
	}
	if _, err := db.Exec(string(sqliteSQL)); err != nil {
		t.Fatalf("sqlite_schema.sql failed live execution on modernc.org/sqlite: %v", err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("re-enable foreign_keys: %v", err)
	}

	// Ordered inventory parity: live SQLite fixture vs parsed PG fixture.
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatalf("list sqlite tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	if len(tables) != 130 {
		t.Fatalf("sqlite_schema.sql: %d tables, want 130", len(tables))
	}
	totalCols := 0
	for _, tbl := range tables {
		crows, err := db.Query(`PRAGMA table_info(` + tbl + `)`)
		if err != nil {
			t.Fatalf("table_info %s: %v", tbl, err)
		}
		var cols []string
		for crows.Next() {
			var cid, notNull, pk int
			var name, typ, dflt sql.NullString
			if err := crows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				t.Fatalf("scan table_info %s: %v", tbl, err)
			}
			cols = append(cols, name.String)
		}
		crows.Close()
		if err := crows.Err(); err != nil {
			t.Fatalf("table_info %s: %v", tbl, err)
		}
		totalCols += len(cols)
		pgColsForTable, ok := pgInv[tbl]
		if !ok {
			t.Fatalf("postgres_schema.sql missing table %q present in sqlite_schema.sql", tbl)
		}
		if len(cols) != len(pgColsForTable) {
			t.Fatalf("table %s: sqlite %d columns vs postgres %d columns", tbl, len(cols), len(pgColsForTable))
		}
		for i := range cols {
			if cols[i] != pgColsForTable[i] {
				t.Fatalf("table %s column %d: sqlite %q vs postgres %q (ordered parity)", tbl, i, cols[i], pgColsForTable[i])
			}
		}
	}
	if totalCols != 1785 {
		t.Fatalf("sqlite_schema.sql: %d columns, want 1785", totalCols)
	}
	for _, c := range pgInv {
		pgCols += len(c)
	}
	if pgCols != 1785 {
		t.Fatalf("postgres_schema.sql: %d columns, want 1785", pgCols)
	}

	// Seed with witness digests (Step 3 columns are NOT NULL in the target
	// dictionary) and verify composite (org_id, id) cross-tenant FK blocks
	// cross-org environment injection.
	digestA := "hmac-sha256:" + strings.Repeat("a", 63) + "1"
	digestB := "hmac-sha256:" + strings.Repeat("b", 63) + "2"
	if _, err := db.Exec(`INSERT INTO organizations (id, slug, display_name, witness_org_digest, created_at_ms, updated_at_ms) VALUES
		('org_a', 'acme', 'Acme', ?, 1000, 1000),
		('org_b', 'beta', 'Beta', ?, 1000, 1000)`, digestA, digestB); err != nil {
		t.Fatalf("seed organizations: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, org_id, slug, display_name, witness_project_digest, created_at_ms, updated_at_ms) VALUES
		('prj_a1', 'org_a', 'core', 'Core A', ?, 1000, 1000),
		('prj_b1', 'org_b', 'core', 'Core B', ?, 1000, 1000)`,
		"hmac-sha256:"+strings.Repeat("c", 63)+"3",
		"hmac-sha256:"+strings.Repeat("d", 63)+"4"); err != nil {
		t.Fatalf("seed projects: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO environments (id, org_id, project_id, slug, created_at_ms, updated_at_ms) VALUES
		('env_cross_tenant_bad', 'org_a', 'prj_b1', 'prod', 1000, 1000);`); err == nil {
		t.Fatalf("CRITICAL TENANT ISOLATION BUG: cross-org composite FK allowed org_a environment to bind to org_b project!")
	}

	// KEK chain seeds required by prompt_versions' composite FK to
	// project_encryption_keys (org_id, project_id).
	if _, err := db.Exec(`INSERT INTO vault_kek_registry (kek_key_id, provider_kind, key_uri, state, is_primary_wrap_key, created_at_ms, updated_at_ms) VALUES
		('kek_test_1', 'LOCAL_ENV', 'env://TP_TEST_KEK', 'ACTIVE_PRIMARY', 1, 1000, 1000)`); err != nil {
		t.Fatalf("seed vault_kek_registry: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO org_encryption_keys (org_id, kek_key_id, nonce, wrapped_org_dek, created_at_ms, rotated_at_ms) VALUES
		('org_a', 'kek_test_1', ?, ?, 1000, 1000)`, []byte("nonce0123456789ab"), []byte("wrapped-dek")); err != nil {
		t.Fatalf("seed org_encryption_keys: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO project_encryption_keys (org_id, project_id, nonce, wrapped_project_dek, created_at_ms, rotated_at_ms) VALUES
		('org_a', 'prj_a1', ?, ?, 1000, 1000)`, []byte("nonce0123456789ab"), []byte("wrapped-dek")); err != nil {
		t.Fatalf("seed project_encryption_keys: %v", err)
	}

	// Live immutability trigger proof on a Step-6 table: prompt_versions
	// rows are append-only (trg_prompt_versions_immutable).
	if _, err := db.Exec(`INSERT INTO prompt_templates (id, org_id, project_id, slug, display_name, created_at_ms, updated_at_ms) VALUES
		('ptpl_a', 'org_a', 'prj_a1', 'support-reply', 'Support Reply', 1000, 1000)`); err != nil {
		t.Fatalf("seed prompt_templates: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO prompt_versions (id, org_id, project_id, template_id, version_num, content_jcs_sha256, nonce, encrypted_template_aead, created_at_ms) VALUES
		('pver_a', 'org_a', 'prj_a1', 'ptpl_a', 1, ?, ?, ?, 1000)`,
		strings.Repeat("e", 64), []byte("nonce0123456789ab"), []byte("ciphertext")); err != nil {
		t.Fatalf("seed prompt_versions: %v", err)
	}
	if _, err := db.Exec(`UPDATE prompt_versions SET version_num = 2 WHERE id = 'pver_a'`); err == nil ||
		!strings.Contains(err.Error(), "prompt_versions_immutable") {
		t.Fatalf("expected prompt_versions_immutable abort on UPDATE, got %v", err)
	}

	t.Logf("SQL SCHEMA CHECK (TP-IMP-0051): sqlite_schema.sql executed live on modernc.org/sqlite with ordered 130-table/1,785-column parity vs postgres_schema.sql (110 FORCE RLS base tables, zero-DELETE dp_app grant on usage_settlements verified statically, cross-org composite FK + witness digests + prompt_versions immutability verified live)")
}
