#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""Deterministic End-to-End Validator for TEEP-04 Comprehensive Specification Package."""

from __future__ import annotations

import csv
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from decimal import Decimal, ROUND_CEILING, ROUND_HALF_EVEN, getcontext
from fractions import Fraction
from pathlib import Path

getcontext().prec = 80

REPO_ROOT = Path(__file__).resolve().parents[4]
SPEC_ROOT = REPO_ROOT / "docs/teep/04-specifications"
ARCH_ROOT = REPO_ROOT / "docs/teep/03-architecture"
PROD_ROOT = REPO_ROOT / "docs/teep/02-product"

REQUIRED_MD_FILES = [
    "00-SPECIFICATION-INDEX.md",
    "01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md",
    "02-SPEC-DOM-01-TO-03-GATEWAY-PROVIDERS-AND-MODEL-INTELLIGENCE.md",
    "03-SPEC-DOM-04-TO-07-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md",
    "04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md",
    "05-SPEC-DOM-12-TO-15-MCP-A2A-PROMPTS-AND-EVALUATIONS.md",
    "06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md",
    "07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md",
    "08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md",
    "09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md",
    "10-OPENAPI-CONTROL-AND-DATA-PLANE-SPECIFICATION.md",
    "11-PROTOBUF-EXTENSION-HOST-ABI-V1.1-AND-TPKG-SPECIFICATION.md",
    "12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md",
    "13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md",
    "14-STATE-MODELS-CONFORMANCE-VECTORS-AND-TRACEABILITY.md",
]

REQUIRED_CONTRACT_FILES = [
    "contracts/sql/sqlite_strict_v1_target.sql",
    "contracts/sql/postgres16_rls_v1_target.sql",
    "contracts/openapi/admin-v1-target.yaml",
    "contracts/openapi/dataplane-v1-target.yaml",
    "contracts/proto/runtime_v1_1_target.proto",
    "contracts/schemas/tpkg-merkle-manifest-v1.1.schema.json",
    "contracts/schemas/tanpopo-ui-v1.schema.json",
    "contracts/schemas/tds-semantic-tokens-v1.schema.json",
    "contracts/schemas/gitops-workspace-v1.schema.json",
    "contracts/schemas/rate-card-v3-and-courier-v1.schema.json",
]

REQUIRED_DATA_STEMS = [
    "specification-traceability-matrix",
    "lifecycle-state-machines",
    "canonical-error-catalog",
    "conformance-test-vectors",
    "residual-risks-and-assurance-ledger",
]

FORBIDDEN_MODIFIED_PREFIXES = (
    "cmd/",
    "internal/",
    "pkg/",
    "web/console/",
    "db/",
    "openapi/",
    "proto/",
    "sdk/",
    "deploy/",
)


def run_cmd(cmd: list[str], cwd: Path = REPO_ROOT, input_text: str | None = None) -> str:
    proc = subprocess.run(
        cmd,
        cwd=str(cwd),
        input=input_text,
        text=True,
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(
            f"Command failed (exit {proc.returncode}): {' '.join(cmd)}\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr}"
        )
    return proc.stdout


def load_canonical_129_tables() -> tuple[set[str], set[str]]:
    rc9_tables: set[str] = set()
    for p in sorted((REPO_ROOT / "db/migrations/sqlite").glob("*.sql")):
        txt = p.read_text(encoding="utf-8")
        for m in re.finditer(r"CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z0-9_]+)", txt, re.I):
            t = m.group(1).lower()
            if t != "schema_migrations":
                rc9_tables.add(t)
    assert len(rc9_tables) == 57, f"Expected 57 RC9 tables, got {len(rc9_tables)}"

    lde = json.loads((ARCH_ROOT / "data/logical-data-entities.json").read_text(encoding="utf-8"))
    canon: list[str] = []
    for g in lde["entity_groups"]:
        canon.extend([x.strip() for x in g["logical_tables"].split(",") if x.strip()])
    canon_set = set(canon)
    assert len(canon) == 129 and len(canon_set) == 129, f"Expected 129 unique canonical tables, got {len(canon)}/{len(canon_set)}"
    assert rc9_tables.issubset(canon_set), f"Missing RC9 tables: {sorted(rc9_tables - canon_set)}"
    return rc9_tables, canon_set


def check_files_and_governance() -> dict:
    checked_files = []
    for rel in REQUIRED_MD_FILES + REQUIRED_CONTRACT_FILES:
        p = SPEC_ROOT / rel
        if not p.is_file() or p.stat().st_size == 0:
            raise AssertionError(f"Missing or empty required TEEP-04 file: {rel}")
        raw = p.read_bytes()
        if b"\r\n" in raw:
            raise AssertionError(f"CRLF line endings detected in {rel}")
        checked_files.append(rel)

    for stem in REQUIRED_DATA_STEMS:
        for ext in (".json", ".csv"):
            rel = f"data/{stem}{ext}"
            p = SPEC_ROOT / rel
            if not p.is_file() or p.stat().st_size == 0:
                raise AssertionError(f"Missing or empty required TEEP-04 data file: {rel}")
            raw = p.read_bytes()
            if b"\r\n" in raw:
                raise AssertionError(f"CRLF line endings detected in {rel}")
            if ext == ".json":
                json.loads(raw.decode("utf-8"))
            else:
                rows = list(csv.reader(raw.decode("utf-8").splitlines()))
                if len(rows) < 2:
                    raise AssertionError(f"CSV file has no data rows: {rel}")
            checked_files.append(rel)

    # Check git identity & untouched RC9 production code
    author_ident = run_cmd(["git", "var", "GIT_AUTHOR_IDENT"]).strip()
    committer_ident = run_cmd(["git", "var", "GIT_COMMITTER_IDENT"]).strip()
    expected_prefix = "Nguyễn Công Ben <nben940665@gmail.com>"
    if not author_ident.startswith(expected_prefix) or not committer_ident.startswith(expected_prefix):
        raise AssertionError(f"Git identity mismatch: author={author_ident!r}, committer={committer_ident!r}")

    status_out = run_cmd(["git", "status", "--porcelain"])
    for line in status_out.splitlines():
        if not line.strip():
            continue
        path_part = line[3:].strip().split(" -> ")[-1]
        if path_part.startswith(FORBIDDEN_MODIFIED_PREFIXES):
            raise AssertionError(f"Forbidden production/baseline file modification detected: {path_part}")

    unit_files = sorted((REPO_ROOT / "docs/planning/units").glob("TP-IMP-*.md"))
    if len(unit_files) != 47:
        raise AssertionError(f"Expected exactly 47 frozen RC9 TP-IMP units, found {len(unit_files)}")

    agents_txt = (REPO_ROOT / "AGENTS.md").read_text(encoding="utf-8")
    for marker in (
        "<!-- TANPOPO-CONSOLE:START -->",
        "<!-- TANPOPO-HANDOFF:START -->",
        "<!-- ASTRYX:START -->",
        'git config --local user.name "Nguyễn Công Ben"',
        'git config --local user.email "nben940665@gmail.com"',
        "TEEP-04 — SPECIFICATION REVIEW GATE",
    ):
        if marker not in agents_txt:
            raise AssertionError(f"AGENTS.md missing required governance marker: {marker}")

    return {
        "checked_file_count": len(checked_files),
        "git_identity_verified": expected_prefix,
        "frozen_rc9_production_untouched": True,
        "tp_imp_unit_count_unchanged": len(unit_files),
    }


def check_markdown_links() -> dict:
    link_re = re.compile(r"\[[^\]]+\]\(([^)]+)\)")
    fence_re = re.compile(r"^```")
    total_links = 0
    md_files = sorted((REPO_ROOT / "docs/teep").rglob("*.md"))
    for md in md_files:
        in_fence = False
        for lineno, line in enumerate(md.read_text(encoding="utf-8").splitlines(), 1):
            if fence_re.match(line.strip()):
                in_fence = not in_fence
                continue
            if in_fence:
                continue
            for m in link_re.finditer(line):
                raw_target = m.group(1).strip()
                if (
                    not raw_target
                    or raw_target.startswith(("#", "http://", "https://", "mailto:", "conversation://", "file://", "blob_ref://"))
                ):
                    continue
                clean_target = raw_target.split("#", 1)[0].split("?", 1)[0]
                if not clean_target:
                    continue
                resolved = (md.parent / clean_target).resolve()
                if not resolved.exists():
                    raise AssertionError(f"Broken relative link in {md.relative_to(REPO_ROOT)}:{lineno} -> {raw_target}")
                total_links += 1
    return {"teep_markdown_files_scanned": len(md_files), "verified_relative_links": total_links}


def check_dual_engine_sql(canon_set: set[str]) -> dict:
    sqlite_bin = shutil.which("sqlite3") or "/opt/android-sdk/platform-tools/sqlite3"
    sqlite_sql_path = SPEC_ROOT / "contracts/sql/sqlite_strict_v1_target.sql"
    pg_sql_path = SPEC_ROOT / "contracts/sql/postgres16_rls_v1_target.sql"

    sqlite_sql = sqlite_sql_path.read_text(encoding="utf-8")
    # Verify zero non-STRICT column types inside CREATE TABLE blocks of sqlite_strict_v1_target.sql
    non_comment_sqlite = "\n".join(
        line.split("--", 1)[0] for line in sqlite_sql.splitlines()
    )
    forbidden_type_hits = re.findall(
        r"\b(VARCHAR\s*\(|CHAR\s*\(|BIGINT\b|BOOLEAN\b|NUMERIC\s*\(|DOUBLE\s+PRECISION\b|FLOAT\b)",
        non_comment_sqlite,
        flags=re.I,
    )
    if forbidden_type_hits:
        raise AssertionError(f"Forbidden non-STRICT SQLite datatype tokens detected: {forbidden_type_hits[:10]}")

    with tempfile.TemporaryDirectory(prefix="tanpopo_teep04_sqlite_") as tmpd:
        db_file = Path(tmpd) / "test.db"
        run_cmd([sqlite_bin, str(db_file)], input_text="PRAGMA foreign_keys = ON;\n.bail on\n" + sqlite_sql + "\n")
        pragma_out = run_cmd(
            [
                sqlite_bin,
                "-json",
                str(db_file),
                "SELECT name, strict FROM pragma_table_list WHERE schema='main' AND type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations' ORDER BY name;",
            ]
        )
        tlist = json.loads(pragma_out)
        sqlite_tables = {r["name"] for r in tlist}
        non_strict = [r["name"] for r in tlist if r["strict"] != 1]
        if non_strict:
            raise AssertionError(f"SQLite tables missing STRICT modifier: {non_strict}")
        if sqlite_tables != canon_set:
            missing = sorted(canon_set - sqlite_tables)
            extra = sorted(sqlite_tables - canon_set)
            raise AssertionError(f"SQLite 129-table mismatch: count={len(sqlite_tables)}, missing={missing}, extra={extra}")

        sqlite_cols: dict[str, list[str]] = {}
        for t in sorted(sqlite_tables):
            c_out = run_cmd([sqlite_bin, "-json", str(db_file), f"PRAGMA table_info('{t}');"])
            sqlite_cols[t] = [c["name"] for c in json.loads(c_out)]

        # Negative SQLite STRICT / CHECK tests on organizations + budget_lease_allocations
        neg_sql = """
        PRAGMA foreign_keys = OFF;
        INSERT INTO budget_lease_allocations (org_id, ledger_id, holder_kind, holder_id, fencing_epoch, granted_picos, lease_expires_at_ms, updated_at_ms, state)
        VALUES ('org_1', 'bdg_1', 'DP_POD', 'pod_1', 1, '7500000', 1000, 1000, 'ACTIVE');
        """
        neg_proc = subprocess.run([sqlite_bin, str(db_file)], input=neg_sql, text=True, capture_output=True)
        if neg_proc.returncode == 0:
            raise AssertionError("SQLite STRICT failed to reject unpadded 7-char granted_picos!")

        # OPT-01: SQLite printf('%032d%06d', micros, rem) tuple CHECK parity
        neg_tuple_sql = """
        PRAGMA foreign_keys = OFF;
        INSERT INTO budget_lease_allocations (org_id, ledger_id, holder_kind, holder_id, fencing_epoch, granted_picos, granted_floor_micros, granted_pico_rem, lease_expires_at_ms, updated_at_ms, state)
        VALUES ('org_1', 'bdg_1', 'DP_POD', 'pod_1', 1, '00000000000000000000000000000007500000', 999, 500000, 1000, 1000, 'ACTIVE');
        """
        neg_tuple_proc = subprocess.run([sqlite_bin, str(db_file)], input=neg_tuple_sql, text=True, capture_output=True)
        if neg_tuple_proc.returncode == 0:
            raise AssertionError("SQLite STRICT failed to reject mismatched (picos, floor_micros, pico_rem) tuple!")

    # Live Ephemeral PostgreSQL 16.15 verification
    pg_bin_dir = Path("/usr/lib/postgresql/16/bin")
    initdb = str(pg_bin_dir / "initdb")
    pg_ctl = str(pg_bin_dir / "pg_ctl")
    psql = shutil.which("psql") or "/usr/bin/psql"

    pg_tmp = Path(tempfile.mkdtemp(prefix="tanpopo_teep04_pg16_"))
    pg_port = "55441"
    pg_started = False
    try:
        run_cmd([initdb, "-D", str(pg_tmp), "-A", "trust", "--no-locale", "-E", "UTF8"])
        run_cmd(
            [
                pg_ctl,
                "-D",
                str(pg_tmp),
                "-l",
                str(pg_tmp / "pg.log"),
                "-o",
                f"-k {pg_tmp} -p {pg_port} -c listen_addresses=''",
                "start",
            ]
        )
        pg_started = True
        run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-f", str(pg_sql_path)])

        # Query base tables in schema tanpopo (excluding schema_migrations and child partitions)
        q_tables = """
        SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
        FROM pg_class c
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'tanpopo'
          AND c.relkind IN ('r', 'p')
          AND NOT c.relispartition
          AND c.relname <> 'schema_migrations'
        ORDER BY c.relname;
        """
        raw_pg_tables = run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-F", "|", "-c", q_tables])
        pg_table_rows = [line.split("|") for line in raw_pg_tables.strip().splitlines() if line.strip()]
        pg_tables = {r[0] for r in pg_table_rows}
        if pg_tables != canon_set:
            missing = sorted(canon_set - pg_tables)
            extra = sorted(pg_tables - canon_set)
            raise AssertionError(f"PG16 129-table mismatch: count={len(pg_tables)}, missing={missing}, extra={extra}")

        # Verify 1:1 column name set equality across all 129 tables!
        q_cols = """
        SELECT c.relname, a.attname
        FROM pg_attribute a
        JOIN pg_class c ON c.oid = a.attrelid
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'tanpopo'
          AND c.relkind IN ('r', 'p')
          AND NOT c.relispartition
          AND c.relname <> 'schema_migrations'
          AND a.attnum > 0
          AND NOT a.attisdropped
        ORDER BY c.relname, a.attnum;
        """
        raw_pg_cols = run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-F", "|", "-c", q_cols])
        pg_cols: dict[str, list[str]] = {t: [] for t in pg_tables}
        for line in raw_pg_cols.strip().splitlines():
            if line.strip():
                t, col = line.split("|")
                pg_cols[t].append(col)

        col_mismatches = []
        for t in sorted(canon_set):
            s_set = set(sqlite_cols[t])
            p_set = set(pg_cols[t])
            if s_set != p_set:
                col_mismatches.append((t, sorted(s_set - p_set), sorted(p_set - s_set)))
        if col_mismatches:
            raise AssertionError(f"SQLite <-> PG16 column parity mismatch on {len(col_mismatches)} tables: {col_mismatches[:5]}")

        # Verify 5 roles & 8 tanpopo_definer functions & FORCE RLS count & div/mod floor truncation
        q_roles = """
        SELECT rolname, rolcanlogin, rolbypassrls, rolinherit, rolsuper
        FROM pg_roles
        WHERE rolname IN ('tanpopo_migrator','tanpopo_definer','tanpopo_dp_app','tanpopo_cp_tenant_app','tanpopo_cp_ops_app')
        ORDER BY rolname;
        """
        roles_out = run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-F", "|", "-c", q_roles])
        roles = {r.split("|")[0]: r.split("|")[1:] for r in roles_out.strip().splitlines() if r.strip()}
        if len(roles) != 5:
            raise AssertionError(f"Expected 5 PostgreSQL roles, found {list(roles.keys())}")
        if roles["tanpopo_definer"] != ["f", "t", "f", "f"]:
            raise AssertionError(f"tanpopo_definer role flags wrong: {roles['tanpopo_definer']}")
        for app_role in ("tanpopo_dp_app", "tanpopo_cp_tenant_app", "tanpopo_cp_ops_app"):
            if roles[app_role] != ["t", "f", "f", "f"]:
                raise AssertionError(f"{app_role} role flags wrong: {roles[app_role]}")

        q_funcs = """
        SELECT p.proname
        FROM pg_proc p
        JOIN pg_namespace n ON n.oid = p.pronamespace
        JOIN pg_roles r ON r.oid = p.proowner
        WHERE n.nspname = 'tanpopo' AND r.rolname = 'tanpopo_definer' AND p.prosecdef = true
        ORDER BY p.proname;
        """
        definer_funcs = [x for x in run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-c", q_funcs]).splitlines() if x.strip()]
        if len(definer_funcs) != 14:
            raise AssertionError(f"Expected 14 SECURITY DEFINER functions owned by tanpopo_definer, got {len(definer_funcs)}: {definer_funcs}")

        force_rls_count = sum(1 for r in pg_table_rows if r[1] == "t" and r[2] == "t")
        if force_rls_count < 100:
            raise AssertionError(f"Expected >= 100 FORCE RLS tables, got {force_rls_count}")

        # Verify 100% of child partitions (relispartition = true) enforce FORCE RLS (F-SEC-07)
        q_parts = """
        SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
        FROM pg_class c
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'tanpopo' AND c.relispartition AND c.relkind IN ('r', 'p')
        ORDER BY c.relname;
        """
        part_rows = [line.split("|") for line in run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-F", "|", "-c", q_parts]).strip().splitlines() if line.strip()]
        if not part_rows or any(r[1] != "t" or r[2] != "t" for r in part_rows):
            raise AssertionError(f"Child partitions missing FORCE RLS (F-SEC-07): {part_rows}")

        # CTV-SEC-07 (CRITICAL-01 / SEC-T04-01): tanpopo_cp_tenant_app MUST hold 0 INSERT/UPDATE/DELETE grants on relrowsecurity=false tables
        q_non_rls_writes = """
        SELECT g.table_name, g.privilege_type
        FROM information_schema.role_table_grants g
        JOIN pg_class c ON c.relname = g.table_name
        JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = g.table_schema
        WHERE g.table_schema = 'tanpopo'
          AND g.grantee = 'tanpopo_cp_tenant_app'
          AND g.privilege_type IN ('INSERT', 'UPDATE', 'DELETE')
          AND NOT c.relrowsecurity;
        """
        non_rls_writes = [x for x in run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-c", q_non_rls_writes]).splitlines() if x.strip()]
        if non_rls_writes:
            raise AssertionError(f"SEC-T04-01 violation: tanpopo_cp_tenant_app holds write grants on non-RLS tables: {non_rls_writes}")

        # Verify SPEC-RECON-02 & SPEC-RECON-03 helper functions
        q_math = """
        SELECT
          tanpopo.pico_floor_micros_safe(7500000),
          tanpopo.pico_mod_rem(7500000),
          tanpopo.pico_floor_micros_safe(9223372036854775807999999::numeric),
          COALESCE(tanpopo.pico_floor_micros_safe(9223372036854775808000000::numeric)::text, 'NULL_OVERFLOW');
        """
        math_out = run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-F", "|", "-c", q_math]).strip()
        if math_out != "7|500000|9223372036854775807|NULL_OVERFLOW":
            raise AssertionError(f"PG16 div/mod & overflow helper oracle failed: {math_out}")

        # Seed org + tenant principal + SYSTEM principal + witness row, then prove F-SEC-01, F-SEC-02, F-SEC-04, F-SEC-08, SEC-T04-01..02, SEC-T04-08 live!
        seed_sql = """
        INSERT INTO tanpopo.organizations (id, slug, display_name, status, version, created_at_ms, updated_at_ms)
        VALUES ('org_test1', 'test-org', 'Test Org', 'ACTIVE', 1, 1000, 1000);
        INSERT INTO tanpopo.principals (id, scope_kind, org_id, org_key, kind, email_or_sub, display_name, status, version, created_at_ms, updated_at_ms)
        VALUES
          ('prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'ops@example.com', 'Sys Ops', 'ACTIVE', 1, 1000, 1000),
          ('prc_org1', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'owner@example.com', 'Org Owner', 'ACTIVE', 1, 1000, 1000);
        INSERT INTO tanpopo.tombstone_witness_entries (
          witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms,
          tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation,
          payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state
        ) VALUES (
          1, 'inst_1', repeat('0', 64), repeat('b', 64), 1000,
          'CREDENTIAL_REVOKED', 'hmac-sha256:' || repeat('a', 64), 'hmac-sha256:' || repeat('c', 64), 1,
          '{}'::jsonb, 'wit_k1', 'AA==', 'PREPARED_PENDING_WITNESS'
        );
        """
        run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", seed_sql])

        # Unscoped tanpopo_cp_tenant_app -> 0 rows
        rls_out = run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-c", "SET ROLE tanpopo_cp_tenant_app; SELECT count(*) FROM tanpopo.organizations;"]).strip().splitlines()[-1]
        if rls_out != "0":
            raise AssertionError(f"Expected 0 unscoped rows under tanpopo_cp_tenant_app FORCE RLS, got {rls_out}")

        # F-SEC-04: tanpopo_migrator without app.migration_tx = 'on' sees 0 rows on FORCE RLS table
        mig_out = run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-c", "SET ROLE tanpopo_migrator; SELECT count(*) FROM tanpopo.organizations;"]).strip().splitlines()[-1]
        if mig_out != "0":
            raise AssertionError(f"F-SEC-04 violation: tanpopo_migrator without app.migration_tx='on' saw {mig_out} tenant rows!")

        # F-SEC-01: tanpopo_cp_ops_app setting app.current_org_id = 'org_test1' CANNOT read TENANT tables (tanpopo.projects -> permission denied 42501) and sees 0 rows in ORG_ROOT (tanpopo.organizations without app.system_principal_tx='on') and 0 org rows in HYBRID_SYS (tanpopo.principals)
        ops_proj_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "BEGIN; SET LOCAL ROLE tanpopo_cp_ops_app; SET LOCAL app.current_org_id = 'org_test1'; SELECT * FROM tanpopo.projects; COMMIT;"],
            text=True, capture_output=True
        )
        if ops_proj_proc.returncode == 0 or "permission denied" not in ops_proj_proc.stderr.lower():
            raise AssertionError(f"F-SEC-01 violation: tanpopo_cp_ops_app read TENANT table tanpopo.projects! rc={ops_proj_proc.returncode} stderr={ops_proj_proc.stderr}")
        ops_org_out = run_cmd(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-c",
             "BEGIN; SET LOCAL ROLE tanpopo_cp_ops_app; SET LOCAL app.current_org_id = 'org_test1'; SELECT count(*) FROM tanpopo.organizations; COMMIT;"]
        ).strip().splitlines()
        if "0" not in ops_org_out:
            raise AssertionError(f"F-SEC-01 violation: tanpopo_cp_ops_app saw ORG_ROOT rows without system_principal_tx: {ops_org_out}")
        ops_prc_out = run_cmd(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-At", "-c",
             "BEGIN; SET LOCAL ROLE tanpopo_cp_ops_app; SET LOCAL app.current_org_id = 'org_test1'; SELECT count(*) FROM tanpopo.principals WHERE org_id IS NOT NULL; COMMIT;"]
        ).strip().splitlines()
        if "0" not in ops_prc_out:
            raise AssertionError(f"F-SEC-01 violation: tanpopo_cp_ops_app saw org principals: {ops_prc_out}")

        # F-SEC-02: cross-scope admin_api_tokens INSERT binding SYSTEM principal to TENANT scope fails composite FK
        fsec02_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "INSERT INTO tanpopo.admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, state, expires_at_ms, version, created_at_ms, updated_at_ms) "
             "VALUES ('tok_bad', 'org_test1', 'org_test1', 'prc_sys1', 'TENANT', 'PAT', 'bad', 'pat_tp_1', 'abcd', decode(repeat('aa', 32), 'hex'), 'ISSUED_ACTIVE', 999999, 1, 1000, 1000);"],
            text=True, capture_output=True
        )
        if fsec02_proc.returncode == 0:
            raise AssertionError("F-SEC-02 violation: cross-scope SYSTEM->TENANT admin_api_tokens INSERT succeeded!")

        # CTV-SEC-07 live check: tanpopo_cp_tenant_app INSERT into tanpopo.extension_packages fails 42501
        sec07_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "BEGIN; SET LOCAL ROLE tanpopo_cp_tenant_app; INSERT INTO tanpopo.extension_packages (id, canonical_name, extension_kind, publisher_id, origin_trust_tier, created_at_ms) "
             "VALUES ('pkg_bad', '@evil/pkg', 'PROVIDER_ADAPTER', 'evil', 'UNVERIFIED', 1000); COMMIT;"],
            text=True, capture_output=True
        )
        if sec07_proc.returncode == 0 or "permission denied" not in sec07_proc.stderr.lower():
            raise AssertionError(f"CTV-SEC-07 violation: tanpopo_cp_tenant_app wrote to global extension_packages! {sec07_proc.stderr}")

        # CTV-SEC-08 live checks:
        # (a) Non-HMAC org_id_digest rejected by CHECK
        sec08_digest_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) "
             "VALUES (2, 'inst_1', repeat('b', 64), repeat('d', 64), 1001, 'CREDENTIAL_REVOKED', 'org_plaintext', 'hmac-sha256:' || repeat('c', 64), 1, '{}'::jsonb, 'wit_k1', 'AA==', 'PREPARED_PENDING_WITNESS');"],
            text=True, capture_output=True
        )
        if sec08_digest_proc.returncode == 0:
            raise AssertionError("CTV-SEC-08 violation: raw non-HMAC org_id_digest accepted in tombstone_witness_entries!")

        # (b) Tampering max_fenced_generation during PREPARED_PENDING_WITNESS -> APPLIED_AND_SYNCED fails trigger
        sec08_tamper_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "UPDATE tanpopo.tombstone_witness_entries SET state = 'APPLIED_AND_SYNCED', max_fenced_generation = 99, external_witness_uri = 's3://wit/1', witness_synced_at_ms = 2000 WHERE witness_seq = 1;"],
            text=True, capture_output=True
        )
        if sec08_tamper_proc.returncode == 0:
            raise AssertionError("CTV-SEC-08 violation: tampering max_fenced_generation succeeded during witness sync!")

        # (c) Clean unmodified sync transition succeeds, and any subsequent UPDATE fails
        run_cmd([psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
                 "UPDATE tanpopo.tombstone_witness_entries SET state = 'APPLIED_AND_SYNCED', external_witness_uri = 's3://wit/1', witness_synced_at_ms = 2000 WHERE witness_seq = 1;"])
        sec08_resync_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "UPDATE tanpopo.tombstone_witness_entries SET external_witness_uri = 's3://wit/evil' WHERE witness_seq = 1;"],
            text=True, capture_output=True
        )
        if sec08_resync_proc.returncode == 0:
            raise AssertionError("CTV-SEC-08 violation: post-sync UPDATE on APPLIED_AND_SYNCED witness succeeded!")

        # F-SEC-08: DELETE FROM tombstone_witness_entries fails trg_tombstone_witness_immutable
        fsec08_proc = subprocess.run(
            [psql, "-h", str(pg_tmp), "-p", pg_port, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
             "DELETE FROM tanpopo.tombstone_witness_entries WHERE witness_seq = 1;"],
            text=True, capture_output=True
        )
        if fsec08_proc.returncode == 0:
            raise AssertionError("F-SEC-08 violation: DELETE FROM tombstone_witness_entries succeeded!")
    finally:
        if pg_started:
            subprocess.run([pg_ctl, "-D", str(pg_tmp), "stop", "-m", "immediate"], capture_output=True, check=False)
        shutil.rmtree(pg_tmp, ignore_errors=True)

    # Also verify 100% of inline CREATE TABLE blocks across DOC-02..DOC-08 match sqlite_strict_v1_target.sql verbatim
    canon_sq_blocks = {
        m.group(1): m.group(0)
        for m in re.finditer(r"CREATE TABLE (\w+) \(.*?\)\s*STRICT;", sqlite_sql, re.S)
    }
    inline_re = re.compile(r"(^[ \t]*)CREATE TABLE (\w+) \(.*?\n\1\)\s*STRICT;", re.M | re.S)
    inline_verified = 0
    for md_name in REQUIRED_MD_FILES[2:9]:
        md_txt = (SPEC_ROOT / md_name).read_text(encoding="utf-8")
        for m in inline_re.finditer(md_txt):
            indent, tbl = m.group(1), m.group(2)
            dedented = "\n".join(line[len(indent):] if line.startswith(indent) else line for line in m.group(0).splitlines())
            if dedented != canon_sq_blocks.get(tbl):
                raise AssertionError(f"Inline SQL DDL drift in {md_name} for table {tbl}!")
            inline_verified += 1

    return {
        "sqlite_strict_table_count": len(sqlite_tables),
        "postgres16_base_table_count": len(pg_tables),
        "postgres16_child_partitions_force_rls": len(part_rows),
        "column_parity_verified_tables": len(canon_set),
        "inline_markdown_ddl_blocks_verified": inline_verified,
        "postgres16_roles_verified": 5,
        "postgres16_security_definer_functions": len(definer_funcs),
        "postgres16_force_rls_tables": force_rls_count,
        "tanpopo_cp_tenant_app_non_rls_write_grants": len(non_rls_writes),
        "pg16_div_mod_7500000_oracle": "7_micros_500000_rem_verified",
        "pg16_f_sec_01_02_04_07_08_and_sec_t04_01_02_08_live_verified": True,
    }


def check_openapi_proto_and_schemas() -> dict:
    # 1. OpenAPI 3.1 compilation + RC9 superset check
    oats_bin = REPO_ROOT / "web/console/node_modules/.bin/openapi-typescript"
    with tempfile.TemporaryDirectory(prefix="tanpopo_oats_") as tmpd:
        admin_ts = Path(tmpd) / "admin.d.ts"
        dp_ts = Path(tmpd) / "dp.d.ts"
        run_cmd([str(oats_bin), str(SPEC_ROOT / "contracts/openapi/admin-v1-target.yaml"), "-o", str(admin_ts)])
        run_cmd([str(oats_bin), str(SPEC_ROOT / "contracts/openapi/dataplane-v1-target.yaml"), "-o", str(dp_ts)])
        if admin_ts.stat().st_size < 1000 or dp_ts.stat().st_size < 1000:
            raise AssertionError("openapi-typescript generated unexpectedly small output")

    node_script = r"""
const fs = require('fs');
const path = require('path');
const yaml = require(path.join(process.cwd(), 'web/console/node_modules/js-yaml'));
const Ajv = require(path.join(process.cwd(), 'web/console/node_modules/ajv'));
const addFormats = require(path.join(process.cwd(), 'web/console/node_modules/ajv-formats'));

const HTTP_METHODS = new Set(['get','post','put','patch','delete','options','head']);
function opsOf(file) {
  const doc = yaml.load(fs.readFileSync(file, 'utf8'));
  const ops = new Set();
  for (const [p, item] of Object.entries(doc.paths || {})) {
    for (const k of Object.keys(item || {})) {
      if (HTTP_METHODS.has(k.toLowerCase())) ops.add(`${k.toUpperCase()} ${p}`);
    }
  }
  return { doc, openapi: doc.openapi, pathCount: Object.keys(doc.paths || {}).length, ops };
}

const rc9Admin = opsOf('openapi/admin-v1.yaml');
const tgtAdmin = opsOf('docs/teep/04-specifications/contracts/openapi/admin-v1-target.yaml');
const missingAdmin = [...rc9Admin.ops].filter(x => !tgtAdmin.ops.has(x));
if (missingAdmin.length > 0) {
  throw new Error('Missing RC9 admin operations in admin-v1-target.yaml: ' + missingAdmin.join(', '));
}
if (tgtAdmin.doc.components.securitySchemes.AdminSessionCookie.name !== '__Host-tanpopo_session') {
  throw new Error('F-SEC-09.1: AdminSessionCookie.name must equal __Host-tanpopo_session');
}

const rc9Dp = opsOf('openapi/dataplane-v1.yaml');
const tgtDp = opsOf('docs/teep/04-specifications/contracts/openapi/dataplane-v1-target.yaml');
const retiredLegacyA2A = new Set(['GET /.well-known/agent.json', 'POST /a2a/tasks', 'GET /a2a/tasks/{taskId}', 'POST /a2a/tasks/{taskId}:cancel']);
const missingDp = [...rc9Dp.ops].filter(x => !tgtDp.ops.has(x) && !retiredLegacyA2A.has(x));
if (missingDp.length > 0) {
  throw new Error('Missing RC9 dataplane operations in dataplane-v1-target.yaml: ' + missingDp.join(', '));
}

const ajv = new Ajv({ allErrors: true, strict: false });
addFormats(ajv);
const schemaDir = 'docs/teep/04-specifications/contracts/schemas';
const schemaFiles = fs.readdirSync(schemaDir).filter(f => f.endsWith('.schema.json')).sort();
const validators = {};
for (const sf of schemaFiles) {
  const s = JSON.parse(fs.readFileSync(path.join(schemaDir, sf), 'utf8'));
  validators[sf] = ajv.compile(s);
  if (sf === 'tds-semantic-tokens-v1.schema.json') {
    if (!s.properties || !s.properties.visual_identity_locked || s.properties.visual_identity_locked.const !== false) {
      throw new Error('tds-semantic-tokens-v1.schema.json MUST lock visual_identity_locked.const === false for Wave W5B');
    }
  }
}

// Positive & Negative Schema Conformance Proofs (F-SEC-03, F-SEC-05, F-SEC-06, SEC-T04-04, SEC-T04-05, SEC-T04-07, SEC-T04-09)
// 1. Validate all 3 DOC-12 §7.2 courier JSON blocks against rate-card-v3-and-courier-v1.schema.json
const doc12 = fs.readFileSync('docs/teep/04-specifications/12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md', 'utf8');
const courierBlocks = [...doc12.matchAll(/```json\n([\s\S]*?)```/g)].map(m => JSON.parse(m[1]));
if (courierBlocks.length !== 3) throw new Error('Expected 3 JSON courier examples in DOC-12, found ' + courierBlocks.length);
const vCourier = validators['rate-card-v3-and-courier-v1.schema.json'];
for (const cb of courierBlocks) {
  if (!vCourier(cb)) throw new Error('DOC-12 courier block failed schema: ' + JSON.stringify(vCourier.errors));
}
// Negative F-SEC-03 & SEC-T04-04 (CTV-SEC-09): single-sig, same-role, or wrong-role-prefix key_id .tprevoke MUST fail
const badRevoke1Sig = JSON.parse(JSON.stringify(courierBlocks[2]));
badRevoke1Sig.cosignatures = [badRevoke1Sig.cosignatures[0]];
if (vCourier(badRevoke1Sig)) throw new Error('F-SEC-03: 1-sig .tprevoke must be rejected!');
const badRevokeSameRole = JSON.parse(JSON.stringify(courierBlocks[2]));
badRevokeSameRole.cosignatures[0].role = 'OPERATOR';
if (vCourier(badRevokeSameRole)) throw new Error('F-SEC-03: single-role .tprevoke must be rejected!');
const badRevokeDupKeyPrefix = JSON.parse(JSON.stringify(courierBlocks[2]));
badRevokeDupKeyPrefix.cosignatures[1].key_id = 'hub_ciso_root_1';
if (vCourier(badRevokeDupKeyPrefix)) throw new Error('SEC-T04-04: .tprevoke reusing SECURITY_REVIEWER key_id for OPERATOR must be rejected!');

// 2. .tpkg positive + F-SEC-05 dot-segment, ROUTING_STRATEGY & SEC-T04-09 @tanpopo/* namespace negative tests
const vTpkg = validators['tpkg-merkle-manifest-v1.1.schema.json'];
const validTpkg = {
  envelope_version: 'tanpopo.tpkg.manifest.v1.1',
  package_id: '@tanpopo/provider-openai',
  version: '1.0.0',
  category: 'PROVIDER_ADAPTER',
  execution_tier: 'TIER_2_WASM',
  sdk_profile: 'RUST_WASM',
  abi_version: '1.1',
  min_gateway_version: '1.0.0',
  license: 'Apache-2.0',
  files: [{ path: 'dist/adapter.wasm', mode: 'BINARY_VERBATIM', size_bytes: 1024, sha256: 'a'.repeat(64) }],
  total_uncompressed_bytes: 1024,
  permissions: {
    network_egress: { allowed_hosts: ['api.openai.com'] },
    secret_slots: [{ slot_name: 'api_key', target_location: 'HEADER', header_or_param_name: 'Authorization' }],
    allow_authoritative_upstream_cost_override: false,
    max_memory_pages: 256,
    max_call_timeout_ms: 5000
  },
  tree_merkle_sha256: 'b'.repeat(64),
  signatures: [{ key_id: 'root_2026', role: 'OFFICIAL_ROOT', alg: 'Ed25519', signed_at_utc: '2026-12-01T00:00:00Z', sig_base64: 'A'.repeat(86) + '==' }]
};
if (!vTpkg(validTpkg)) throw new Error('Valid .tpkg failed schema: ' + JSON.stringify(vTpkg.errors));
for (const badPath of ['./plugin.wasm', 'dist/./adapter.wasm', '../escape.wasm']) {
  const bad = JSON.parse(JSON.stringify(validTpkg));
  bad.files[0].path = badPath;
  if (vTpkg(bad)) throw new Error('F-SEC-05: bad .tpkg path accepted: ' + badPath);
}
const badCookieSlot = JSON.parse(JSON.stringify(validTpkg));
badCookieSlot.permissions.secret_slots[0].header_or_param_name = 'Host';
if (vTpkg(badCookieSlot)) throw new Error('F-SEC-10: Host smuggling header accepted in secret_slots!');
const badRouter = JSON.parse(JSON.stringify(validTpkg));
badRouter.category = 'ROUTING_STRATEGY';
if (vTpkg(badRouter)) throw new Error('ROUTING_STRATEGY with allowed_hosts/secret_slots must be rejected!');
const badSpoofFirstParty = JSON.parse(JSON.stringify(validTpkg));
badSpoofFirstParty.package_id = '@tanpopo/fake-plugin';
badSpoofFirstParty.signatures[0].role = 'VERIFIED_PUBLISHER';
if (vTpkg(badSpoofFirstParty)) throw new Error('SEC-T04-09: @tanpopo/* package without OFFICIAL_ROOT signature must be rejected!');

// 3. GitOps WorkspaceConfig positive + SEC-T04-07 embedded substring secret & URL userinfo negative tests
const vGitops = validators['gitops-workspace-v1.schema.json'];
const validWs = {
  apiVersion: 'config.tanpopo.io/v1',
  kind: 'WorkspaceConfig',
  metadata: { org_slug: 'acme-corp' },
  reconcilePolicy: { drift_mode: 'FAIL_ON_DRIFT', allow_credential_resurrection: false },
  spec: {
    projects: [{ slug: 'core-ai', display_name: 'Core AI' }],
    connections: [{
      slug: 'openai-prod',
      adapter_package_id: '@tanpopo/provider-openai',
      billing_mode: 'COMMERCIAL_API',
      endpoint_url: 'https://api.openai.com/v1',
      data_region: 'US',
      credential_bindings: [{ logical_slot_name: 'api_key', expected_secret_kind: 'API_KEY', slot_id: 'sec_01jc8x9p2m4n6q8r0s2t4v6w8y' }]
    }],
    budgets: [{ slug: 'monthly-cap', scope_level: 'PROJECT', period_kind: 'MONTHLY', hard_limit_micros: 100000000, hard_limit_pico_str: '100000000000000' }]
  }
};
if (!vGitops(validWs)) throw new Error('Valid WorkspaceConfig failed schema: ' + JSON.stringify(vGitops.errors));
const badSecretWs = JSON.parse(JSON.stringify(validWs));
badSecretWs.spec.projects[0].display_name = 'Project using Bearer sk-live1234567890abcdef inline';
if (vGitops(badSecretWs)) throw new Error('SEC-T04-07: Embedded substring secret literal accepted in GitOps manifest!');
const badUrlWs = JSON.parse(JSON.stringify(validWs));
badUrlWs.spec.connections[0].endpoint_url = 'https://user:secretpass@api.openai.com/v1';
if (vGitops(badUrlWs)) throw new Error('SEC-T04-07: URL userinfo credential accepted in GitOps endpoint_url!');

// 4. tanpopo.ui.v1 positive + F-SEC-06 __proto__, depth-5 SectionNode & SEC-T04-05 ActionDescriptor endpoint/confirm negative tests
const vUi = validators['tanpopo-ui-v1.schema.json'];
const leafField = { id: 'endpoint_field', node_type: 'field.text', i18n_key: 'ext.endpoint_label', bind_path: '$.config.endpoint' };
const validUi = {
  schema_version: 'tanpopo.ui.v1',
  package_id: '@tanpopo/provider-openai',
  actions: [{
    action_id: 'sync_models',
    endpoint_path: '/admin/v1/extensions/{installationId}/ui-actions/sync_models',
    risk_class: 'MUTATING',
    required_permission: 'providers:connection:write',
    requires_if_match: true,
    requires_csrf: true,
    confirm_dialog_i18n_key: 'ext.confirm_sync'
  }],
  contributions: [{
    contribution_id: 'conn_form',
    slot: 'settings_form',
    title_i18n_key: 'ext.form_title',
    required_permission: 'providers:connection:write',
    root_nodes: [leafField]
  }]
};
if (!vUi(validUi)) throw new Error('Valid tanpopo.ui.v1 failed schema: ' + JSON.stringify(vUi.errors));
const badProtoUi = JSON.parse(JSON.stringify(validUi));
badProtoUi.contributions[0].root_nodes[0].bind_path = '$.__proto__.polluted';
if (vUi(badProtoUi)) throw new Error('F-SEC-06: __proto__ bind_path accepted in tanpopo.ui.v1!');
const mkSec = (d, child) => ({ id: 'sec_d' + d, node_type: 'section', i18n_key: 'ext.sec_' + d, children: [child] });
const depth5Ui = JSON.parse(JSON.stringify(validUi));
depth5Ui.contributions[0].root_nodes = [mkSec(1, mkSec(2, mkSec(3, mkSec(4, mkSec(5, leafField)))))];
if (vUi(depth5Ui)) throw new Error('F-SEC-06: depth-5 SectionNode accepted in tanpopo.ui.v1!');
const badHostRouteUi = JSON.parse(JSON.stringify(validUi));
badHostRouteUi.actions[0].endpoint_path = '/admin/v1/virtual-keys';
if (vUi(badHostRouteUi)) throw new Error('SEC-T04-05: host control-plane endpoint_path accepted in tanpopo.ui.v1 ActionDescriptor!');
const badNoConfirmUi = JSON.parse(JSON.stringify(validUi));
delete badNoConfirmUi.actions[0].confirm_dialog_i18n_key;
if (vUi(badNoConfirmUi)) throw new Error('SEC-T04-05: MUTATING ActionDescriptor without confirm_dialog_i18n_key accepted!');

console.log(JSON.stringify({
  admin_target_openapi: tgtAdmin.openapi,
  admin_rc9_ops: rc9Admin.ops.size,
  admin_target_ops: tgtAdmin.ops.size,
  dataplane_target_openapi: tgtDp.openapi,
  dataplane_rc9_ops: rc9Dp.ops.size,
  dataplane_target_ops: tgtDp.ops.size,
  compiled_json_schemas: schemaFiles.length,
  positive_and_negative_schema_assertions: 19
}));
"""
    oa_info = json.loads(run_cmd(["node", "-e", node_script]).strip())

    # 2. Protobuf v1.1 backward tag check against frozen RC9 runtime.proto
    def parse_proto_tags(p: Path) -> tuple[set[str], dict[tuple[str, str], int]]:
        txt = p.read_text(encoding="utf-8")
        rpcs = set(re.findall(r"rpc\s+([A-Za-z0-9_]+)\s*\(", txt))
        tags: dict[tuple[str, str], int] = {}
        cur_block = None
        for raw_line in txt.splitlines():
            line = raw_line.split("//", 1)[0].strip()
            m_blk = re.match(r"^(?:message|enum)\s+([A-Za-z0-9_]+)\s*\{", line)
            if m_blk:
                cur_block = m_blk.group(1)
                continue
            if line == "}":
                cur_block = None
                continue
            if cur_block:
                m_fld = re.search(r"([A-Za-z0-9_]+)\s*=\s*([0-9]+)", line)
                if m_fld:
                    tags[(cur_block, m_fld.group(1))] = int(m_fld.group(2))
        return rpcs, tags

    rc9_rpcs, rc9_tags = parse_proto_tags(REPO_ROOT / "proto/tanpopo/extension/v1/runtime.proto")
    tgt_proto_path = SPEC_ROOT / "contracts/proto/runtime_v1_1_target.proto"
    tgt_rpcs, tgt_tags = parse_proto_tags(tgt_proto_path)
    if not rc9_rpcs.issubset(tgt_rpcs):
        raise AssertionError(f"Missing RC9 RPCs in runtime_v1_1_target.proto: {sorted(rc9_rpcs - tgt_rpcs)}")
    for k, v in rc9_tags.items():
        if tgt_tags.get(k) != v:
            raise AssertionError(f"Protobuf tag mismatch for {k}: RC9={v}, target={tgt_tags.get(k)}")
    expected_media_tags = {
        ("MediaUsage", "audio_input_millis"): 7,
        ("MediaUsage", "audio_output_millis"): 8,
        ("MediaUsage", "video_duration_millis"): 9,
        ("MediaUsage", "tts_utf8_chars"): 10,
        ("MediaUsage", "search_grounding_queries"): 11,
        ("MediaUsage", "raw_cost_override_pico_str"): 12,
    }
    for k, v in expected_media_tags.items():
        if tgt_tags.get(k) != v:
            raise AssertionError(f"Missing MediaUsage v1.1 field tag {k}={v} (got {tgt_tags.get(k)})")
    tgt_proto_txt = tgt_proto_path.read_text(encoding="utf-8")
    for dep_field in ("audio_input_seconds", "audio_output_seconds"):
        m = re.search(rf"{dep_field}\s*=\s*[34]\s*\[([^\]]+)\]", tgt_proto_txt)
        if not m or "deprecated = true" not in m.group(1):
            raise AssertionError(f"MediaUsage.{dep_field} must carry [deprecated = true]")

    oa_info["proto_rc9_rpcs_preserved"] = len(rc9_rpcs)
    oa_info["proto_target_rpcs"] = len(tgt_rpcs)
    oa_info["proto_rc9_tags_preserved"] = len(rc9_tags)
    oa_info["proto_target_tags"] = len(tgt_tags)
    return oa_info


def check_traceability_and_vectors(canon_set: set[str]) -> dict:
    # Authoritative upstream ID sets
    scope_json = json.loads((PROD_ROOT / "02c-business-analysis/data/authoritative-feature-scope.json").read_text(encoding="utf-8"))
    auth_feats = {f["feature_id"] for f in scope_json["features"]}
    auth_doms = {f["domain_id"] for f in scope_json["features"]}
    br_json = json.loads((PROD_ROOT / "02c-business-analysis/data/business-requirements.json").read_text(encoding="utf-8"))
    auth_brs = {r["br_id"] for r in br_json["business_requirements"]}
    brule_json = json.loads((PROD_ROOT / "02c-business-analysis/data/business-rules.json").read_text(encoding="utf-8"))
    auth_brules = {r["id"] for r in brule_json["business_rules"]}
    ac_json = json.loads((PROD_ROOT / "02c-business-analysis/data/acceptance-criteria.json").read_text(encoding="utf-8"))
    auth_acs = {r["ac_id"] for r in ac_json["acceptance_criteria"]}
    lc_json = json.loads((PROD_ROOT / "02c-business-analysis/data/resource-lifecycle-models.json").read_text(encoding="utf-8"))
    auth_lcs = {r["id"] for r in lc_json["lifecycle_models"]}
    adr_json = json.loads((ARCH_ROOT / "data/adr-register.json").read_text(encoding="utf-8"))
    auth_adrs = {r["adr_id"] for r in adr_json["proposed_adrs"]}
    auth_arch = {f"ARCH-{i:03d}" for i in range(1, 19)}
    auth_nfr = {f"NFR-{i:03d}" for i in range(1, 19)}
    auth_fnd = {f"FND-{i:03d}" for i in range(1, 21)}
    auth_inn = {f"INN-{i:02d}" for i in range(1, 13)}
    auth_strat = {
        "DEC-CAND-01", "DEC-CAND-02", "DEC-CAND-03", "DEC-CAND-05", "DEC-CAND-06",
        "DEC-CAND-07", "DEC-CAND-10", "DEC-CAND-13", "DEC-CAND-14", "DEC-CAND-17",
        "DEC-CAND-18", "DEC-CAND-19", "DEC-CAND-20",
    }

    assert len(auth_feats) == 153 and len(auth_doms) == 26
    assert len(auth_brs) == 419 and len(auth_brules) == 60 and len(auth_acs) == 480 and len(auth_lcs) == 22

    # 1. Check domain Markdown specs 02..08 contain 100% of FEAT-001..153, BR-*, and AC-*
    domain_md_text = "\n".join(
        (SPEC_ROOT / f).read_text(encoding="utf-8") for f in REQUIRED_MD_FILES[2:9]
    )
    all_md_text = "\n".join(
        (SPEC_ROOT / f).read_text(encoding="utf-8") for f in REQUIRED_MD_FILES
    )
    for label, id_set, corpus in [
        ("FEAT in DOC-02..08", auth_feats, domain_md_text),
        ("BR in DOC-02..08", auth_brs, domain_md_text),
        ("AC in DOC-02..08", auth_acs, domain_md_text),
        ("BRULE in DOC-00..14", auth_brules, all_md_text),
        ("LC in DOC-00..14", auth_lcs, all_md_text),
        ("ADR-CAND in DOC-00..14", auth_adrs, all_md_text),
    ]:
        missing = sorted(x for x in id_set if x not in corpus)
        if missing:
            raise AssertionError(f"Missing {label} ({len(missing)}): {missing[:15]}")

    # 2. Check specification-traceability-matrix.json
    stm = json.loads((SPEC_ROOT / "data/specification-traceability-matrix.json").read_text(encoding="utf-8"))
    rows = stm.get("features") or stm.get("rows") or stm.get("items")
    if not isinstance(rows, list) or len(rows) != 153:
        raise AssertionError(f"Expected 153 rows in specification-traceability-matrix.json, got {type(rows)} {len(rows) if isinstance(rows, list) else 0}")

    seen_feats, seen_doms, seen_brs, seen_brules, seen_acs, seen_lcs = set(), set(), set(), set(), set(), set()
    seen_adrs, seen_strat, seen_arch, seen_nfr, seen_fnd, seen_inn = set(), set(), set(), set(), set(), set()
    unknown_tables = set()
    for r in rows:
        seen_feats.add(r["feature_id"])
        seen_doms.add(r["domain_id"])
        seen_brs.update(r.get("br_ids", []))
        seen_brules.update(r.get("brule_ids", []))
        seen_acs.update(r.get("ac_ids", []))
        seen_lcs.update(r.get("lifecycle_ids", []))
        seen_adrs.update(r.get("adr_ids", []))
        seen_strat.update([x.split("=")[0].strip() for x in r.get("strategic_decision_ids", [])])
        seen_arch.update(r.get("arch_ids", []))
        seen_nfr.update(r.get("nfr_ids", []))
        seen_fnd.update(r.get("fnd_ids", []))
        seen_inn.update(r.get("inn_ids", []))
        for t in r.get("sql_tables", []):
            if t not in canon_set:
                unknown_tables.add(t)

    if unknown_tables:
        raise AssertionError(f"Non-canonical SQL table names in traceability matrix: {sorted(unknown_tables)}")

    for name, got, exp in [
        ("FEAT", seen_feats, auth_feats),
        ("DOM", seen_doms, auth_doms),
        ("BR", seen_brs, auth_brs),
        ("BRULE", seen_brules, auth_brules),
        ("AC", seen_acs, auth_acs),
        ("LC", seen_lcs, auth_lcs),
        ("ADR-CAND", seen_adrs, auth_adrs),
        ("Strategic DEC-CAND", seen_strat, auth_strat),
        ("ARCH", seen_arch, auth_arch),
        ("NFR", seen_nfr, auth_nfr),
        ("FND", seen_fnd, auth_fnd),
        ("INN", seen_inn, auth_inn),
    ]:
        if exp - got:
            raise AssertionError(f"Traceability matrix missing {name}: {sorted(exp - got)}")

    # 3. Check lifecycle-state-machines.json covers LC-01..22
    lsm = json.loads((SPEC_ROOT / "data/lifecycle-state-machines.json").read_text(encoding="utf-8"))
    lsm_items = lsm.get("lifecycles") or lsm.get("items") or []
    lsm_ids = {x["lifecycle_id"] for x in lsm_items}
    if lsm_ids != auth_lcs:
        raise AssertionError(f"lifecycle-state-machines.json mismatch: missing={sorted(auth_lcs - lsm_ids)}")

    # 4. Check residual-risks-and-assurance-ledger.json keeps all obligations OPEN / BLOCKED
    rral = json.loads((SPEC_ROOT / "data/residual-risks-and-assurance-ledger.json").read_text(encoding="utf-8"))
    rral_items = rral.get("items") or rral.get("obligations") or rral.get("risks") or []
    rral_ids = {x.get("id") or x.get("item_id") or x.get("risk_id") for x in rral_items}
    for req_set_name, req_set in [
        ("FND-001..020", auth_fnd),
        ("PG-001..014", {f"PG-{i:03d}" for i in range(1, 15)}),
        ("COND-PO-01..05", {f"COND-PO-0{i}" for i in range(1, 6)}),
        ("GATE-REL-07", {"GATE-REL-07"}),
        ("RR-T04-REV-01", {"RR-T04-REV-01"}),
    ]:
        if req_set - rral_ids:
            raise AssertionError(f"Assurance ledger missing {req_set_name}: {sorted(req_set - rral_ids)}")
    closed_hits = [
        x for x in rral_items
        if str(x.get("status", "")).upper() in {"CLOSED", "RESOLVED", "CERTIFIED", "APPROVED_FOR_RELEASE"}
    ]
    if closed_hits:
        raise AssertionError(f"SPEC-RECON-04 violation — premature closure in assurance ledger: {closed_hits[:3]}")

    # 5. Independent Python Fraction/Decimal FinOps oracle verification
    # Verify canonical 1,000 tokens @ $0.0075/1M == 7,500,000 picos (floor 7, rem 500,000, ceil 8)
    exact_1000 = Fraction(1000 * 7_500_000_000, 1_000_000)
    assert exact_1000 == 7_500_000
    assert int(Decimal(int(exact_1000)) // Decimal(1_000_000)) == 7
    assert int(Decimal(int(exact_1000)) % Decimal(1_000_000)) == 500_000
    ceil_hold_half_pico = int((Decimal(1) * Decimal(500_000) / Decimal(1_000_000 * 1_000_000)).to_integral_value(rounding=ROUND_CEILING))
    assert ceil_hold_half_pico == 1

    err_cat = json.loads((SPEC_ROOT / "data/canonical-error-catalog.json").read_text(encoding="utf-8"))
    valid_error_codes = {e["error_code"] for e in err_cat["errors"]}
    for e in err_cat["errors"]:
        if e["cli_exit_code"] not in {0, 2, 10, 14, 22, 30, 31}:
            raise AssertionError(f"Non-canonical CLI exit code in error catalog: {e}")

    ctv = json.loads((SPEC_ROOT / "data/conformance-test-vectors.json").read_text(encoding="utf-8"))
    ctv_items = ctv.get("vectors") or ctv.get("items") or []
    if len(ctv_items) < 45:
        raise AssertionError(f"Expected >= 45 conformance test vectors, got {len(ctv_items)}")

    executed_oracle_vectors = 0
    for vec in ctv_items:
        inp = vec["input"]
        exp = vec["expected_output"]
        if "error_code" in exp and exp["error_code"] not in valid_error_codes:
            raise AssertionError(f"Vector {vec['vector_id']} references unregistered error_code: {exp['error_code']}")
        if "legacy_error_code" in exp and exp["legacy_error_code"] not in valid_error_codes:
            raise AssertionError(f"Vector {vec['vector_id']} references unregistered legacy_error_code: {exp['legacy_error_code']}")
        for ec in exp.get("error_codes", []):
            if ec not in valid_error_codes:
                raise AssertionError(f"Vector {vec['vector_id']} references unregistered error_codes entry: {ec}")

        if vec["suite"] == "FINOPS_UINT128_PICO" and "units" in inp:
            u = int(inp["units"])
            rp = int(inp["rate_pico_usd"])
            dn = int(inp["unit_denominator"])
            frac = Fraction(u * rp, dn)
            settled = int((Decimal(u) * Decimal(rp) / Decimal(dn)).to_integral_value(rounding=ROUND_HALF_EVEN))
            ceil_hold = int((Decimal(u) * Decimal(rp) / Decimal(dn * 1_000_000)).to_integral_value(rounding=ROUND_CEILING))
            assert exp["exact_rational_picos"] == str(frac), f"Oracle mismatch on {vec['vector_id']}"
            assert exp["settled_half_even_pico_str"] == str(settled), f"Settled mismatch on {vec['vector_id']}"
            assert exp["sqlite_pad38_text"] == f"{settled:038d}", f"Pad38 mismatch on {vec['vector_id']}"
            assert exp["pg_div_floor_micros"] == settled // 1_000_000, f"Floor micros mismatch on {vec['vector_id']}"
            assert exp["pg_mod_pico_rem"] == settled % 1_000_000, f"Pico rem mismatch on {vec['vector_id']}"
            assert exp["pre_dispatch_ceil_hold_micros"] == ceil_hold, f"Ceil hold mismatch on {vec['vector_id']}"
            executed_oracle_vectors += 1
        elif vec["suite"] == "MEDIA_USAGE_BRIDGE":
            abi = inp["abi_version"]
            if abi != "1.0":
                assert exp["accepted"] is False and exp["error_code"] == "deprecated_float_media_usage"
            else:
                sec = inp.get("audio_input_seconds", inp.get("audio_output_seconds", 0.0))
                mil = inp.get("audio_input_millis", 0)
                if sec < 0 or sec > 86400.0:
                    assert exp["accepted"] is False and exp["error_code"] == "invalid_legacy_audio_duration"
                elif sec > 0 and mil > 0:
                    assert exp["accepted"] is False and exp["error_code"] == "ambiguous_dual_audio_fields"
                else:
                    us = int((Decimal(f"{sec:.6f}") * Decimal(1_000_000)).to_integral_value())
                    norm_ms = int((Decimal(us) / Decimal(1000)).to_integral_value(rounding=ROUND_HALF_EVEN))
                    assert exp["accepted"] is True and exp["normalized_audio_input_millis"] == norm_ms
            executed_oracle_vectors += 1

    return {
        "features_verified": len(seen_feats),
        "domains_verified": len(seen_doms),
        "business_requirements_verified": len(seen_brs),
        "business_rules_verified": len(seen_brules),
        "acceptance_criteria_verified": len(seen_acs),
        "lifecycles_verified": len(seen_lcs),
        "ratified_adrs_verified": len(seen_adrs),
        "strategic_decisions_verified": len(seen_strat),
        "arch_enablers_verified": len(seen_arch),
        "nfrs_verified": len(seen_nfr),
        "fnds_verified": len(seen_fnd),
        "innovations_verified": len(seen_inn),
        "assurance_obligations_preserved_open": len(rral_items),
        "conformance_vectors_verified": len(ctv_items),
    }


def main() -> int:
    rc9_tables, canon_set = load_canonical_129_tables()
    summary = {
        "mission": "TEEP-04",
        "gate_status": "STOPPED_AT_TEEP_04_SPECIFICATION_REVIEW_GATE",
        "architecture_gate_authorization": "DEC-100 (APPROVED_AT_TEEP_03_GATE)",
        "tds_wave_w5b_visual_identity_locked": False,
        "rc9_preserved_table_count": len(rc9_tables),
        "canonical_physical_table_count": len(canon_set),
        "checks": {},
    }
    out_path = SPEC_ROOT / "validation/validation-summary.json"
    summary["checks"]["files_and_governance"] = check_files_and_governance()
    summary["checks"]["dual_engine_sql"] = check_dual_engine_sql(canon_set)
    summary["checks"]["contracts_openapi_proto_schemas"] = check_openapi_proto_and_schemas()
    summary["checks"]["traceability_and_conformance"] = check_traceability_and_vectors(canon_set)
    out_path.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8", newline="\n")
    summary["checks"]["markdown_links"] = check_markdown_links()
    summary["overall_pass"] = True
    out_path.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8", newline="\n")
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
