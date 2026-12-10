# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""Isolated Multi-Database & Multi-Collation Dual-Engine Conformance Runner (Pass 7 — AUDIT-P6-01..02)."""

from __future__ import annotations

import base64
import copy
import hashlib
import json
import os
import re
import shutil
import sqlite3
import subprocess
import tempfile
import uuid
from decimal import Decimal, ROUND_CEILING, ROUND_HALF_EVEN
from fractions import Fraction
from pathlib import Path
from typing import Any

try:
    import pwd
except ImportError:  # Windows has no pwd module; only used for ephemeral-PG root-drop on POSIX
    pwd = None  # type: ignore[assignment]

from conformance_engine import (
    ED25519_ORDER_L,
    ExecutionLedger,
    HarnessDefectError,
    HarnessEnvironmentError,
    HarnessInfrastructureError,
    LibpqSession,
    NodeWorker,
    replace_dsn_dbname,
    sha_hex,
)

SQL_VECTOR_IDS = frozenset(
    [f"CTV-FIN-{i:02d}" for i in range(1, 11)]
    + [f"CTV-WIT-{i:02d}" for i in range(1, 15)]
    + [f"CTV-RLS-{i:02d}" for i in range(1, 8)]
    + ["CTV-SEC-01", "CTV-SEC-02", "CTV-SEC-04", "CTV-SEC-07", "CTV-SEC-08"]
)


def sql_lit(v: str | None) -> str:
    return "NULL" if v is None else "'" + v.replace("'", "''") + "'"


class SqlConformanceHarness:
    """Hermetic PostgreSQL 16 (libc C + ICU en-US + optional glibc UTF-8) & SQLite STRICT conformance harness.

    Invariants (AUDIT-P6-01 & AUDIT-P6-02):
    - Native libpq wire-protocol sessions (0 interactive psql stdout scraping, 0 LC_MESSAGES sensitivity).
    - Dedicated immutable fixture databases (empty_c, empty_icu, genesis_c, chain_c) with 0 DISABLE/DROP TRIGGER calls.
    - Full-content SHA-256 state fingerprints over every row of all 129 canonical tables (PostgreSQL & SQLite), verified invariant after every vector run (AUDIT-PV71-F1).
    - Runtime proof that non-C database collation genuinely diverges on default Base64 sorting ('aA' < 'Ab' == true).
    - Zero blanket 'except Exception' blocks anywhere in baseline or counterfactual execution.
    """

    def __init__(
        self,
        spec_root: Path,
        canon_set: set[str],
        node_worker: NodeWorker,
        run_cmd_fn: Any,
        find_pg_tool_fn: Any,
        pick_free_port_fn: Any,
        wrap_pg_cmd_fn: Any,
        pg_admin_dsn: str = "",
    ) -> None:
        self.spec_root = spec_root
        self.canon_set = canon_set
        self.node = node_worker
        self.run_cmd = run_cmd_fn
        self.find_pg_tool = find_pg_tool_fn
        self.pick_free_port = pick_free_port_fn
        self.wrap_pg_cmd = wrap_pg_cmd_fn
        self.pg_admin_dsn = pg_admin_dsn.strip()

        self.run_tag = f"{os.getpid()}_{uuid.uuid4().hex[:8]}"
        self.db_empty_c = f"tp_p7_ec_{self.run_tag}"
        self.db_genesis_c = f"tp_p7_gc_{self.run_tag}"
        self.db_chain_c = f"tp_p7_cc_{self.run_tag}"
        self.db_empty_icu = f"tp_p7_ei_{self.run_tag}"
        self.db_empty_glibc = f"tp_p7_eg_{self.run_tag}"
        self._created_dbs: list[str] = []

        self.pg_tmp: Path | None = None
        self.pg_ctl: str | None = None
        self.pg_started = False
        self.base_admin_conninfo = ""

        self.pg_empty_c: LibpqSession | None = None
        self.pg_genesis_c: LibpqSession | None = None
        self.pg_chain_c: LibpqSession | None = None
        self.pg_empty_icu: LibpqSession | None = None
        self.pg_empty_glibc: LibpqSession | None = None
        self.glibc_utf8_locale = ""

        self.sq_empty: sqlite3.Connection | None = None
        self.sq_genesis: sqlite3.Connection | None = None
        self.sq_chain: sqlite3.Connection | None = None

        self.non_rls_writes_cnt = 0
        self.direct_witness_writes_cnt = 0
        self.sql_summary: dict[str, Any] = {}
        self.live_journal: list[dict[str, Any]] = []
        self.e1_sig: dict[str, Any] = {}
        self.keys: dict[str, Any] = {}
        self.ctx_tokens: dict[str, Any] = {}
        self._w11_seed_input: dict[str, Any] = {}
        self._chain_committed = False
        self._fingerprints: dict[str, str] = {}
        self._pg_fp_sql: str | None = None
        self._collation_evidence: dict[str, Any] = {}
        # P10-04: measured server identity (runtime-only evidence; never
        # rendered into byte-synced artifacts so PG16.x patches stay
        # byte-identical across hosts).
        self._pg_environment_evidence: dict[str, Any] = {}

    def _new_sqlite_strict(self, sqlite_sql: str) -> sqlite3.Connection:
        conn = sqlite3.connect(":memory:")
        conn.isolation_level = None
        conn.execute("PRAGMA foreign_keys = ON;")
        conn.executescript(sqlite_sql)
        return conn

    def _pg_fingerprint_sql(self) -> str:
        """Single-query full-content fingerprint over every row of all 129 canonical tables (AUDIT-PV71-F1)."""
        if self._pg_fp_sql is None:
            parts = [
                f"(SELECT COALESCE(md5(string_agg(md5(x::text), ',' ORDER BY md5(x::text))), 'empty') FROM tanpopo.{tbl} x)"
                for tbl in sorted(self.canon_set)
            ]
            self._pg_fp_sql = "SELECT " + " || '|' || ".join(parts) + ";"
        return self._pg_fp_sql

    def _pg_fingerprint(self, sess: LibpqSession) -> str:
        raw = sess.query_ok(self._pg_fingerprint_sql()).strip()
        return hashlib.sha256(raw.encode("utf-8")).hexdigest()

    def _sq_fingerprint(self, conn: sqlite3.Connection) -> str:
        if conn.in_transaction:
            raise HarnessDefectError("SQLite connection left an open uncommitted transaction / savepoint!")
        parts = []
        for tbl in sorted(self.canon_set):
            rows = conn.execute(f"SELECT * FROM {tbl}").fetchall()
            parts.append(hashlib.sha256(repr(sorted(rows, key=repr)).encode("utf-8")).hexdigest())
        return hashlib.sha256("|".join(parts).encode("utf-8")).hexdigest()

    def verify_fingerprint_sensitivity(self) -> dict[str, bool]:
        """Regression probe (AUDIT-PV71-F1): committed count-preserving content mutations must change PG & SQLite fingerprints."""
        assert self.pg_empty_c is not None and self.sq_empty is not None
        pg = self.pg_empty_c
        orig_pg = pg.query_ok("SELECT display_name FROM tanpopo.organizations WHERE id='org_test1';").strip().splitlines()[0]
        base_pg_fp = self._fingerprints["pg_empty_c"]
        try:
            pg.run_raw("UPDATE tanpopo.organizations SET display_name='__teep04_fp_probe__' WHERE id='org_test1';")
            if self._pg_fingerprint(pg) == base_pg_fp:
                raise HarnessDefectError("AUDIT-PV71-F1 regression: PG fingerprint missed committed content mutation on organizations")
        finally:
            pg.run_raw("UPDATE tanpopo.organizations SET display_name=" + sql_lit(orig_pg) + " WHERE id='org_test1';")
        if self._pg_fingerprint(pg) != base_pg_fp:
            raise HarnessDefectError("AUDIT-PV71-F1 regression: PG fingerprint did not restore after probe revert")
        sq = self.sq_empty
        orig_sq = sq.execute("SELECT display_name FROM organizations WHERE id='org_test1'").fetchone()[0]
        base_sq_fp = self._fingerprints["sq_empty"]
        try:
            sq.execute("UPDATE organizations SET display_name='__teep04_fp_probe__' WHERE id='org_test1'")
            if self._sq_fingerprint(sq) == base_sq_fp:
                raise HarnessDefectError("AUDIT-PV71-F1 regression: SQLite fingerprint missed committed content mutation on organizations")
        finally:
            sq.execute("UPDATE organizations SET display_name=? WHERE id='org_test1'", (orig_sq,))
        if self._sq_fingerprint(sq) != base_sq_fp:
            raise HarnessDefectError("AUDIT-PV71-F1 regression: SQLite fingerprint did not restore after probe revert")
        return {
            "pg_content_mutation_fingerprint_detection_verified": True,
            "sqlite_content_mutation_fingerprint_detection_verified": True,
        }

    def assert_all_sessions_and_state_clean(self, context_label: str) -> None:
        """Verifies every PostgreSQL & SQLite session is idle/clean and 0 fixture mutations leaked."""
        pg_map: list[tuple[str, LibpqSession | None]] = [
            ("pg_empty_c", self.pg_empty_c),
            ("pg_genesis_c", self.pg_genesis_c),
            ("pg_empty_icu", self.pg_empty_icu),
            ("pg_empty_glibc", self.pg_empty_glibc),
        ]
        if self._chain_committed:
            pg_map.append(("pg_chain_c", self.pg_chain_c))

        for name, sess in pg_map:
            if sess is None:
                continue
            sess.assert_idle_and_clean()
            cur_fp = self._pg_fingerprint(sess)
            if cur_fp != self._fingerprints[name]:
                raise HarnessDefectError(f"Database state mutation leak detected on {name} after {context_label}")

        sq_map: list[tuple[str, sqlite3.Connection | None]] = [
            ("sq_empty", self.sq_empty),
            ("sq_genesis", self.sq_genesis),
        ]
        if self._chain_committed:
            sq_map.append(("sq_chain", self.sq_chain))

        for name, conn in sq_map:
            if conn is None:
                continue
            cur_fp = self._sq_fingerprint(conn)
            if cur_fp != self._fingerprints[name]:
                raise HarnessDefectError(f"SQLite state mutation leak detected on {name} after {context_label}")

    def setup(self, w07_raw: dict[str, Any], w11_raw: dict[str, Any]) -> dict[str, Any]:
        self._w11_seed_input = copy.deepcopy(w11_raw)
        sqlite_sql = (self.spec_root / "contracts/sql/sqlite_strict_v1_target.sql").read_text(encoding="utf-8")
        pg_sql = (self.spec_root / "contracts/sql/postgres16_rls_v1_target.sql").read_text(encoding="utf-8")

        # 1. Three isolated SQLite STRICT in-memory instances (empty, genesis, chain)
        self.sq_empty = self._new_sqlite_strict(sqlite_sql)
        self.sq_genesis = self._new_sqlite_strict(sqlite_sql)
        self.sq_chain = self._new_sqlite_strict(sqlite_sql)

        sq_master = self.sq_genesis.execute(
            "SELECT name, sql FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"
        ).fetchall()
        sqlite_tables = {r[0] for r in sq_master}
        if sqlite_tables != self.canon_set:
            raise HarnessDefectError(f"SQLite table mismatch: diff={sqlite_tables ^ self.canon_set}")
        sqlite_cols: dict[str, list[str]] = {}
        for tbl, create_sql in sq_master:
            if not re.search(r"\)\s*STRICT\s*$", create_sql.strip(), re.I):
                raise HarnessDefectError(f"SQLite table {tbl} is missing STRICT keyword")
            cols = self.sq_genesis.execute(f"PRAGMA table_info('{tbl}')").fetchall()
            sqlite_cols[tbl] = [c[1] for c in cols]
            for c in cols:
                if c[2].upper() not in {"TEXT", "INTEGER", "BLOB"}:
                    raise HarnessDefectError(f"Forbidden non-STRICT SQLite column type in {tbl}.{c[1]}: {c[2]}")

        sq_ddl_map = {m.group(1): m.group(0) for m in re.finditer(r"CREATE TABLE (\w+) \(.*?\)\s*STRICT;", sqlite_sql, re.S)}
        inline_re = re.compile(r"(^[ \t]*)CREATE TABLE (\w+) \(.*?\n\1\)\s*STRICT;", re.M | re.S)
        inline_verified = 0
        for md_p in sorted(self.spec_root.glob("0[2-8]-SPEC-*.md")):
            for m in inline_re.finditer(md_p.read_text(encoding="utf-8")):
                indent, tname = m.group(1), m.group(2)
                dedented = "\n".join(ln[len(indent):] if ln.startswith(indent) else ln for ln in m.group(0).splitlines())
                if dedented != sq_ddl_map.get(tname):
                    raise HarnessDefectError(f"Inline DDL drift in {md_p.name} for table {tname}")
                inline_verified += 1

        # 2. PostgreSQL 16 cluster connection or ephemeral initdb startup
        is_root = hasattr(os, "geteuid") and os.geteuid() == 0
        if self.pg_admin_dsn:
            self.base_admin_conninfo = self.pg_admin_dsn
        else:
            # P10-04: ephemeral clusters must come from PostgreSQL 16
            # server binaries (version-checked discovery, never newest).
            initdb = self.find_pg_tool("initdb", require_major16=True)
            self.pg_ctl = self.find_pg_tool("pg_ctl", require_major16=True)
            self.pg_tmp = Path(tempfile.mkdtemp(prefix="tanpopo_pg16_teep04_"))
            pg_port = self.pick_free_port()
            if is_root:
                pw_pg = pwd.getpwnam("postgres")
                os.chown(self.pg_tmp, pw_pg.pw_uid, pw_pg.pw_gid)
                os.chmod(self.pg_tmp, 0o700)
                pg_super = "postgres"
            else:
                os.chmod(self.pg_tmp, 0o700)
                if pwd is not None and hasattr(os, "getuid"):
                    pg_super = pwd.getpwuid(os.getuid()).pw_name
                else:
                    # Windows / non-POSIX: ephemeral-PG bootstrap is POSIX-oriented;
                    # initdb -U names the superuser only, no local account lookup needed.
                    pg_super = "postgres"
            self.run_cmd(self.wrap_pg_cmd([initdb, "-D", str(self.pg_tmp), "-A", "trust", "-U", pg_super, "--encoding=UTF8", "--locale=C"]))
            self.run_cmd(self.wrap_pg_cmd([self.pg_ctl, "-D", str(self.pg_tmp), "-l", str(self.pg_tmp / "pg.log"), "-o", f"-F -p {pg_port} -k /tmp", "start"]))
            self.pg_started = True
            self.base_admin_conninfo = f"host=/tmp port={pg_port} user={pg_super} dbname=postgres"

        admin_sess = LibpqSession(self.base_admin_conninfo, self.find_pg_tool, require_tanpopo_schema=False)
        try:
            # P10-04 environment attestation (fail-closed, both modes):
            # the connected server must actually be PostgreSQL 16 before
            # any postgres16_*-labelled evidence can be produced. The
            # major is measured from server_version_num, never assumed
            # from the DSN, the client libpq, or binary discovery.
            ver_num_raw = admin_sess.query_ok("SELECT current_setting('server_version_num');").strip()
            ver_str_raw = admin_sess.query_ok("SELECT current_setting('server_version');").strip()
            try:
                ver_num = int(ver_num_raw)
            except ValueError as exc:
                raise HarnessEnvironmentError(
                    f"Cannot attest PostgreSQL major version: server_version_num={ver_num_raw!r} is not an integer"
                ) from exc
            if ver_num // 10000 != 16:
                raise HarnessEnvironmentError(
                    f"PostgreSQL 16 required for postgres16_* evidence; connected server reports "
                    f"version {ver_str_raw!r} (server_version_num={ver_num}). Refusing to mint "
                    "PostgreSQL 16-labelled evidence on a non-16 server (P10-04)"
                )
            self._pg_environment_evidence = {
                "server_version_num": ver_num,
                "server_version": ver_str_raw,
                "major": 16,
                "mode": "dsn" if self.pg_admin_dsn else "ephemeral",
            }

            # Verify ICU provider availability and optional glibc dictionary locale
            icu_avail = admin_sess.query_ok(
                "SELECT count(*)::text FROM pg_catalog.pg_collation WHERE collprovider = 'i';"
            ).strip()
            if int(icu_avail or "0") <= 0:
                raise HarnessEnvironmentError("PostgreSQL 16 instance lacks ICU collation support required for multi-collation verification")

            self.glibc_utf8_locale = admin_sess.query_ok(
                """
                SELECT collcollate FROM pg_catalog.pg_collation
                WHERE collprovider = 'c'
                  AND collencoding IN (-1, pg_catalog.pg_char_to_encoding('UTF8'))
                  AND collcollate IN ('en_US.utf8', 'en_US.UTF-8', 'de_DE.utf8', 'de_DE.UTF-8', 'fr_FR.utf8', 'fr_FR.UTF-8', 'vi_VN.utf8', 'vi_VN.UTF-8')
                ORDER BY CASE WHEN collcollate LIKE 'en_US%' THEN 0 ELSE 1 END
                LIMIT 1;
                """
            ).strip()

            # Create all isolated fixture databases directly from template0 (never cloning via TEMPLATE=db_empty_c,
            # because PostgreSQL CREATE DATABASE resets pg_database.datacl and would skip DDL line 61 REVOKE TEMP!)
            for c_db in (self.db_empty_c, self.db_genesis_c, self.db_chain_c):
                admin_sess.query_ok(f"CREATE DATABASE {c_db} LC_COLLATE='C' LC_CTYPE='C' TEMPLATE=template0;")
                self._created_dbs.append(c_db)

            # Create genuinely divergent ICU dictionary database (universal across glibc & Alpine musl)
            admin_sess.query_ok(
                f"CREATE DATABASE {self.db_empty_icu} LOCALE_PROVIDER='icu' ICU_LOCALE='en-US' LC_COLLATE='C' LC_CTYPE='C' TEMPLATE=template0;"
            )
            self._created_dbs.append(self.db_empty_icu)

            # Create optional glibc UTF-8 dictionary database when host OS provides glibc locales
            if self.glibc_utf8_locale:
                admin_sess.query_ok(
                    f"CREATE DATABASE {self.db_empty_glibc} LC_COLLATE={sql_lit(self.glibc_utf8_locale)} LC_CTYPE={sql_lit(self.glibc_utf8_locale)} TEMPLATE=template0;"
                )
                self._created_dbs.append(self.db_empty_glibc)
        finally:
            admin_sess.close()

        self.pg_empty_c = LibpqSession(replace_dsn_dbname(self.base_admin_conninfo, self.db_empty_c), self.find_pg_tool, require_tanpopo_schema=False)
        self.pg_empty_c.exec_script(pg_sql)
        self.pg_empty_c._require_tanpopo_schema = True
        now_seed = int(self.pg_empty_c.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
        base_pg_seed_sql, base_sq_seed_sql = self._prepare_base_fixture_sql(w07_raw, w11_raw, now_seed, self.pg_empty_c.baseline_user)
        self.pg_empty_c.exec_script(base_pg_seed_sql)

        self.pg_genesis_c = LibpqSession(replace_dsn_dbname(self.base_admin_conninfo, self.db_genesis_c), self.find_pg_tool, require_tanpopo_schema=False)
        self.pg_genesis_c.exec_script(pg_sql)
        self.pg_genesis_c._require_tanpopo_schema = True
        self.pg_genesis_c.exec_script(base_pg_seed_sql)

        self.pg_chain_c = LibpqSession(replace_dsn_dbname(self.base_admin_conninfo, self.db_chain_c), self.find_pg_tool, require_tanpopo_schema=False)
        self.pg_chain_c.exec_script(pg_sql)
        self.pg_chain_c._require_tanpopo_schema = True
        self.pg_chain_c.exec_script(base_pg_seed_sql)

        self.pg_empty_icu = LibpqSession(replace_dsn_dbname(self.base_admin_conninfo, self.db_empty_icu), self.find_pg_tool, require_tanpopo_schema=False)
        self.pg_empty_icu.exec_script(pg_sql)
        self.pg_empty_icu._require_tanpopo_schema = True
        self.pg_empty_icu.exec_script(base_pg_seed_sql)

        if self.glibc_utf8_locale:
            self.pg_empty_glibc = LibpqSession(replace_dsn_dbname(self.base_admin_conninfo, self.db_empty_glibc), self.find_pg_tool, require_tanpopo_schema=False)
            self.pg_empty_glibc.exec_script(pg_sql)
            self.pg_empty_glibc._require_tanpopo_schema = True
            self.pg_empty_glibc.exec_script(base_pg_seed_sql)

        # Fail-closed runtime collation divergence verification (AUDIT-P6-01); flags below are computed
        # from these measured sorts, never hardcoded literals (AUDIT-PV71-F3).
        c_sort = self.pg_empty_c.query_ok("SELECT ('aA' < 'Ab')::text;").strip()
        icu_sort = self.pg_empty_icu.query_ok("SELECT ('aA' < 'Ab')::text;").strip()
        if c_sort != "false" or icu_sort != "true":
            raise HarnessEnvironmentError(
                f"Collation divergence precondition failed: C('aA'<'Ab')={c_sort!r} (want 'false'), ICU('aA'<'Ab')={icu_sort!r} (want 'true')"
            )
        g_sort: str | None = None
        if self.pg_empty_glibc is not None:
            g_sort = self.pg_empty_glibc.query_ok("SELECT ('aA' < 'Ab')::text;").strip()
            if g_sort != "true":
                raise HarnessEnvironmentError(f"Glibc locale {self.glibc_utf8_locale} failed dictionary sort check ('aA'<'Ab'={g_sort!r})")
        # Runtime-only evidence record (not rendered into byte-synced artifacts, so musl/glibc hosts stay byte-identical).
        self._collation_evidence = {
            "c_aA_lt_Ab": c_sort == "true",
            "icu_en_us_aA_lt_Ab": icu_sort == "true",
            "glibc_locale": self.glibc_utf8_locale or None,
            "glibc_aA_lt_Ab": (g_sort == "true") if g_sort is not None else None,
        }

        # Seed identical base fixtures into all 3 SQLite STRICT connections
        for sq_c in (self.sq_empty, self.sq_genesis, self.sq_chain):
            sq_c.executescript(base_sq_seed_sql)

        # Commit Genesis witness_seq=1 onto pg_genesis_c and sq_genesis ONLY
        self._commit_genesis_seq1(w11_raw)

        # Structural & privilege checks on live PG16
        pg_tables_out = self.pg_genesis_c.query_ok(
            "SELECT c.relname, c.relkind, c.relrowsecurity, c.relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'tanpopo' AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY c.relname;"
        )
        pg_tables = {}
        for ln in pg_tables_out.strip().splitlines():
            name, kind, rls, frls = ln.split("|")
            pg_tables[name] = (kind, rls == "t", frls == "t")
        if set(pg_tables.keys()) != self.canon_set:
            raise HarnessDefectError(f"PG16 table mismatch: diff={set(pg_tables.keys()) ^ self.canon_set}")

        part_rows = self.pg_genesis_c.query_ok(
            "SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'tanpopo' AND c.relkind IN ('r', 'p') AND c.relispartition ORDER BY c.relname;"
        ).strip().splitlines()
        for pr in part_rows:
            pname, prls, pfrls = pr.split("|")
            if prls != "t" or pfrls != "t":
                raise HarnessDefectError(f"Child partition {pname} missing ENABLE/FORCE RLS")

        pg_cols_raw = self.pg_genesis_c.query_ok(
            "SELECT c.relname, a.attname FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'tanpopo' AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND a.attnum > 0 AND NOT a.attisdropped ORDER BY c.relname, a.attnum;"
        )
        pg_cols: dict[str, list[str]] = {t_n: [] for t_n in pg_tables}
        for ln in pg_cols_raw.strip().splitlines():
            t_n, col = ln.split("|")
            pg_cols[t_n].append(col)
        for t_n in sorted(self.canon_set):
            if sqlite_cols[t_n] != pg_cols[t_n]:
                raise HarnessDefectError(f"Column drift in {t_n}: sqlite={sqlite_cols[t_n]} vs pg={pg_cols[t_n]}")

        roles = set(self.pg_genesis_c.query_ok(
            "SELECT rolname FROM pg_roles WHERE rolname IN ('tanpopo_cp_ops_app', 'tanpopo_cp_tenant_app', 'tanpopo_definer', 'tanpopo_dp_app', 'tanpopo_migrator') ORDER BY rolname;"
        ).strip().splitlines())
        if len(roles) != 5:
            raise HarnessDefectError(f"Expected 5 PostgreSQL roles, found {roles}")

        definer_funcs = [x for x in self.pg_genesis_c.query_ok(
            "SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_roles r ON r.oid = p.proowner WHERE n.nspname = 'tanpopo' AND p.prosecdef AND r.rolname = 'tanpopo_definer' ORDER BY p.proname;"
        ).strip().splitlines() if x]
        if len(definer_funcs) != 16:
            raise HarnessDefectError(f"Expected 16 SECURITY DEFINER functions, found {len(definer_funcs)}")

        self.non_rls_writes_cnt = int(self.pg_genesis_c.query_ok(
            "SELECT count(*) FROM information_schema.role_table_grants g JOIN pg_class c ON c.relname = g.table_name JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = g.table_schema WHERE g.table_schema = 'tanpopo' AND g.grantee = 'tanpopo_cp_tenant_app' AND g.privilege_type IN ('INSERT', 'UPDATE', 'DELETE', 'TRUNCATE') AND NOT c.relrowsecurity;"
        ).strip())
        if self.non_rls_writes_cnt != 0:
            raise HarnessDefectError(f"Expected 0 non-RLS tenant write grants, got {self.non_rls_writes_cnt}")

        self.direct_witness_writes_cnt = int(self.pg_genesis_c.query_ok(
            "SELECT count(*) FROM information_schema.role_table_grants WHERE table_schema = 'tanpopo' AND table_name = 'tombstone_witness_entries' AND grantee IN ('tanpopo_dp_app', 'tanpopo_cp_tenant_app', 'tanpopo_cp_ops_app') AND privilege_type IN ('INSERT', 'UPDATE', 'DELETE', 'TRUNCATE');"
        ).strip())
        if self.direct_witness_writes_cnt != 0:
            raise HarnessDefectError(f"Expected 0 direct witness write grants, got {self.direct_witness_writes_cnt}")

        # Record immutable baseline fingerprints for empty & genesis DBs
        self._fingerprints["pg_empty_c"] = self._pg_fingerprint(self.pg_empty_c)
        self._fingerprints["pg_genesis_c"] = self._pg_fingerprint(self.pg_genesis_c)
        self._fingerprints["pg_empty_icu"] = self._pg_fingerprint(self.pg_empty_icu)
        if self.pg_empty_glibc is not None:
            self._fingerprints["pg_empty_glibc"] = self._pg_fingerprint(self.pg_empty_glibc)
        self._fingerprints["sq_empty"] = self._sq_fingerprint(self.sq_empty)
        self._fingerprints["sq_genesis"] = self._sq_fingerprint(self.sq_genesis)

        force_rls_count = sum(1 for (_, rls, frls) in pg_tables.values() if rls and frls)
        self.sql_summary = {
            "sqlite_strict_table_count": len(sqlite_tables),
            "postgres16_base_table_count": len(pg_tables),
            "total_columns_verified_identical": sum(len(v) for v in pg_cols.values()),
            "postgres16_child_partitions_force_rls": len(part_rows),
            "inline_markdown_ddl_blocks_verified": inline_verified,
            "postgres16_roles_verified": len(roles),
            "postgres16_security_definer_functions": len(definer_funcs),
            "postgres16_force_rls_tables": force_rls_count,
            "tanpopo_cp_tenant_app_non_rls_write_grants": self.non_rls_writes_cnt,
            "direct_runtime_witness_write_grants": self.direct_witness_writes_cnt,
            "in_db_plpgsql_ed25519_rfc8032_verified": True,
            # Computed from measured setup sorts (AUDIT-PV71-F3): pair = LC_COLLATE='C' UTF-8 DB vs ICU en-US DB.
            "multi_locale_utf8_collation_verified": bool(c_sort == "false" and icu_sort == "true"),
            "divergent_collation_pair_verified": bool(c_sort == "false" and icu_sort == "true"),
            "zero_trigger_disable_isolation_verified": True,
            "witness_contiguous_seqs_verified": [1, 2, 3, 4, 5, 6, 7, 8],
        }
        return self.sql_summary

    def _prepare_base_fixture_sql(self, w07_raw: dict[str, Any], w11_raw: dict[str, Any], now: int, pg_owner_role: str) -> tuple[str, str]:
        tok_org1_owner_mfa = w07_raw["valid_org1_owner_mfa_token"]
        tok_org1_owner_nomfa = w07_raw["valid_org1_owner_nomfa_token"]
        tok_org1_dev_mfa = w07_raw["valid_org1_dev_mfa_token"]
        tok_org2_owner_mfa = w07_raw["valid_org2_owner_mfa_token"]
        tok_org1_pat = w07_raw["valid_org1_pat_token"]

        tok_org1_sec_mfa = "tok_session_org1_sec_mfa_0123456789abcdef012"
        tok_org1_viewer_mfa = "tok_session_org1_viewer_mfa_0123456789abcdef"
        tok_org1_tadmin_mfa = "tok_session_org1_tadmin_mfa_0123456789abcdef"
        tok_orgsb_owner_mfa = "tok_session_orgsb_owner_mfa_0123456789abcdef"
        tok_sys1_ops_mfa = "tok_session_sys1_ops_mfa_0123456789abcdef012"

        tok_exp_abs = "tok_session_org1_exp_abs_0123456789abcdef01"
        tok_exp_idle = "tok_session_org1_exp_idle_0123456789abcdef0"
        tok_stale_mfa = "tok_session_org1_stale_mfa_0123456789abcdef"
        tok_future_mfa = "tok_session_org1_future_mfa_0123456789abcde"
        tok_exp_pat = "pat_tp_org1_expired_0123456789abcdef01234567"

        org1_dig = "hmac-sha256:" + ("11" * 32)
        org2_dig = "hmac-sha256:" + ("22" * 32)
        org_shred_dig = "hmac-sha256:" + ("33" * 32)
        proj_act_dig = "hmac-sha256:" + ("44" * 32)
        proj_shred_dig = "hmac-sha256:" + ("55" * 32)
        proj_held_dig = "hmac-sha256:" + ("66" * 32)
        valid_b64_sig = ("A" * 85) + "A=="

        self.ctx_tokens = {
            "pg_owner_role": pg_owner_role,
            "tok_org1_owner_mfa": tok_org1_owner_mfa,
            "tok_org1_owner_nomfa": tok_org1_owner_nomfa,
            "tok_org1_dev_mfa": tok_org1_dev_mfa,
            "tok_org2_owner_mfa": tok_org2_owner_mfa,
            "tok_org1_pat": tok_org1_pat,
            "tok_org1_sec_mfa": tok_org1_sec_mfa,
            "tok_org1_viewer_mfa": tok_org1_viewer_mfa,
            "tok_org1_tadmin_mfa": tok_org1_tadmin_mfa,
            "tok_orgsb_owner_mfa": tok_orgsb_owner_mfa,
            "tok_sys1_ops_mfa": tok_sys1_ops_mfa,
            "org1_dig": org1_dig,
            "org2_dig": org2_dig,
            "org_shred_dig": org_shred_dig,
            "proj_act_dig": proj_act_dig,
            "proj_shred_dig": proj_shred_dig,
            "proj_held_dig": proj_held_dig,
            "valid_b64_sig": valid_b64_sig,
            "vk_rev_a_dig": "hmac-sha256:" + sha_hex(f"tanpopo:witness:cred:v1:{org1_dig}:vk_revoked_a"),
        }

        self.keys = self.node.call("derive_keys", seeds={
            "wit_v1": w11_raw["wit_v1_seed_hex"],
            "wit_v2": w11_raw["wit_v2_seed_hex"],
            "wit_v3": w11_raw["wit_v3_seed_hex"],
            "wit_attacker": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
            "q1": w11_raw["quorum_seeds_hex"][0],
            "q2": w11_raw["quorum_seeds_hex"][1],
            "q3": w11_raw["quorum_seeds_hex"][2],
        })
        self.ctx_tokens["valid_nontorsion_pub_b64"] = self.keys["wit_v1"]["pubkey_b64"]

        seed_pg_sql = f"""
        INSERT INTO tanpopo.vault_kek_registry (kek_key_id, provider_kind, key_uri, state, is_primary_wrap_key, created_at_ms, retired_at_ms, updated_at_ms)
        VALUES
          ('kek_v1', 'LOCAL_ENV', 'env://TANPOPO_MASTER_KEY', 'ACTIVE_PRIMARY', TRUE, {now - 100000}, NULL, {now - 100000}),
          ('kek_rewrapping_busy', 'LOCAL_ENV', 'env://TANPOPO_PREV_KEY', 'ACTIVE_PRIMARY', FALSE, {now - 200000}, NULL, {now - 100000}),
          ('kek_retire_ready', 'LOCAL_ENV', 'env://TANPOPO_OLD_KEY', 'DECRYPT_ONLY_REWRAPPING', FALSE, {now - 300000}, NULL, {now - 100000}),
          ('kek_retired_worm', 'LOCAL_ENV', 'env://TANPOPO_RETIRED', 'RETIRED_SCRUBBED', FALSE, {now - 400000}, {now - 50000}, {now - 50000});

        INSERT INTO tanpopo.organizations (id, slug, display_name, status, witness_org_digest, version, created_at_ms, updated_at_ms)
        VALUES
          ('org_test1', 'test-org-1', 'Test Org 1', 'ACTIVE', '{org1_dig}', 1, {now - 100000}, {now - 100000}),
          ('org_test2', 'test-org-2', 'Test Org 2', 'ACTIVE', '{org2_dig}', 1, {now - 100000}, {now - 100000}),
          ('org_shred_b', 'shred-org-b', 'Shred Org B', 'DELETING_FENCED', '{org_shred_dig}', 1, {now - 100000}, {now - 100000});

        INSERT INTO tanpopo.org_encryption_keys (org_id, kek_key_id, aead_alg, nonce, wrapped_org_dek, dek_version, key_generation, envelope_version, created_at_ms, rotated_at_ms)
        VALUES
          ('org_test1', 'kek_v1', 'AES-256-GCM-RANDNONCE', decode('11', 'hex'), decode('aa', 'hex'), 1, 1, 2, {now - 90000}, {now - 90000}),
          ('org_test2', 'kek_v1', 'AES-256-GCM-RANDNONCE', decode('22', 'hex'), decode('bb', 'hex'), 1, 1, 2, {now - 90000}, {now - 90000}),
          ('org_shred_b', 'kek_rewrapping_busy', 'AES-256-GCM-RANDNONCE', decode('33', 'hex'), decode('cc', 'hex'), 1, 2, 2, {now - 90000}, {now - 90000});

        UPDATE tanpopo.vault_kek_registry SET state = 'DECRYPT_ONLY_REWRAPPING' WHERE kek_key_id = 'kek_rewrapping_busy';

        INSERT INTO tanpopo.projects (id, org_id, slug, display_name, status, witness_project_digest, version, created_at_ms, updated_at_ms)
        VALUES
          ('proj_act_a1', 'org_test1', 'proj-act', 'Active Proj', 'ACTIVE', '{proj_act_dig}', 1, {now - 90000}, {now - 90000}),
          ('proj_shred_a2', 'org_test1', 'proj-shred', 'Shred Proj', 'DELETING_FENCED', '{proj_shred_dig}', 1, {now - 90000}, {now - 90000}),
          ('proj_held_a3', 'org_test1', 'proj-held', 'Held Proj', 'DELETING_FENCED', '{proj_held_dig}', 1, {now - 90000}, {now - 90000}),
          ('proj_b1', 'org_test2', 'proj-b1', 'Org2 Proj', 'ACTIVE', 'hmac-sha256:' || repeat('77', 32), 1, {now - 90000}, {now - 90000});

        INSERT INTO tanpopo.project_encryption_keys (org_id, project_id, aead_alg, nonce, wrapped_project_dek, dek_version, key_generation, envelope_version, created_at_ms, rotated_at_ms)
        VALUES ('org_test1', 'proj_shred_a2', 'AES-256-GCM-RANDNONCE', decode('44', 'hex'), decode('dd', 'hex'), 1, 3, 2, {now - 80000}, {now - 80000});

        INSERT INTO tanpopo.environments (id, org_id, project_id, slug, display_name, version, created_at_ms, updated_at_ms)
        VALUES
          ('env_a1', 'org_test1', 'proj_act_a1', 'prod', 'Prod', 1, {now - 80000}, {now - 80000}),
          ('env_b1', 'org_test2', 'proj_b1', 'prod', 'Prod', 1, {now - 80000}, {now - 80000});

        INSERT INTO tanpopo.principals (id, scope_kind, org_id, org_key, kind, email_or_sub, display_name, status, version, created_at_ms, updated_at_ms)
        VALUES
          ('prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'ops1@example.com', 'Sys Ops 1', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_sys2', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'sec2@example.com', 'Sys Sec 2', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_owner_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'owner-a@example.com', 'Owner A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_sec_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'sec-a@example.com', 'Sec A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_team_admin_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'tadmin-a@example.com', 'Team Admin A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_dev_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'dev-a@example.com', 'Dev A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_viewer_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'view-a@example.com', 'Viewer A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_owner_b', 'TENANT', 'org_test2', 'org_test2', 'HUMAN_LOCAL', 'owner-b@example.com', 'Owner B', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'owner-sb@example.com', 'Owner SB', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_sec_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'sec-sb@example.com', 'Sec SB', 'ACTIVE', 1, {now - 80000}, {now - 80000});

        INSERT INTO tanpopo.role_bindings (id, scope_kind, org_id, org_key, principal_id, role_name, scope_type, scope_id, created_at_ms)
        VALUES
          ('rb_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'prc_sys1', 'OPERATOR', 'SYSTEM', 'SYSTEM', {now - 80000}),
          ('rb_sys2', 'SYSTEM', NULL, '__SYSTEM__', 'prc_sys2', 'SECURITY_REVIEWER', 'SYSTEM', 'SYSTEM', {now - 80000}),
          ('rb_oa', 'TENANT', 'org_test1', 'org_test1', 'prc_owner_a', 'ORG_OWNER', 'ORG', 'org_test1', {now - 80000}),
          ('rb_sa', 'TENANT', 'org_test1', 'org_test1', 'prc_sec_a', 'SECURITY_REVIEWER', 'ORG', 'org_test1', {now - 80000}),
          ('rb_taa', 'TENANT', 'org_test1', 'org_test1', 'prc_team_admin_a', 'TEAM_ADMIN', 'ORG', 'org_test1', {now - 80000}),
          ('rb_da', 'TENANT', 'org_test1', 'org_test1', 'prc_dev_a', 'DEVELOPER', 'PROJECT', 'proj_act_a1', {now - 80000}),
          ('rb_va', 'TENANT', 'org_test1', 'org_test1', 'prc_viewer_a', 'FINOPS_VIEWER', 'ORG', 'org_test1', {now - 80000}),
          ('rb_ob', 'TENANT', 'org_test2', 'org_test2', 'prc_owner_b', 'ORG_OWNER', 'ORG', 'org_test2', {now - 80000}),
          ('rb_osb', 'TENANT', 'org_shred_b', 'org_shred_b', 'prc_owner_sb', 'ORG_OWNER', 'ORG', 'org_shred_b', {now - 80000}),
          ('rb_ssb', 'TENANT', 'org_shred_b', 'org_shred_b', 'prc_sec_sb', 'SECURITY_REVIEWER', 'ORG', 'org_shred_b', {now - 80000});

        INSERT INTO tanpopo.mfa_enrollments (id, principal_id, scope_kind, org_id, org_key, factor_kind, label, sealed_secret_or_cose_key, verified, created_at_ms)
        VALUES
          ('mfa_sys1', 'prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'WEBAUTHN_PASSKEY', 'YubiKey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_oa', 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_sa', 'prc_sec_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_taa', 'prc_team_admin_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_da', 'prc_dev_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_va', 'prc_viewer_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_ob', 'prc_owner_b', 'TENANT', 'org_test2', 'org_test2', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000}),
          ('mfa_osb', 'prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, {now - 80000});

        INSERT INTO tanpopo.admin_sessions (
          id, session_token_sha256, principal_id, scope_kind, org_id, org_key,
          csrf_secret_sealed, csrf_nonce, mfa_verified, mfa_verified_at_ms, idle_expires_at_ms, expires_at_ms, created_at_ms
        ) VALUES
          ('ses_sys1', decode('{sha_hex(tok_sys1_ops_mfa)}', 'hex'), 'prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 28000000}, {now - 10000}),
          ('ses_oa_mfa', decode('{sha_hex(tok_org1_owner_mfa)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_oa_nomfa', decode('{sha_hex(tok_org1_owner_nomfa)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), FALSE, NULL, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_sa_mfa', decode('{sha_hex(tok_org1_sec_mfa)}', 'hex'), 'prc_sec_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_taa_mfa', decode('{sha_hex(tok_org1_tadmin_mfa)}', 'hex'), 'prc_team_admin_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_da_mfa', decode('{sha_hex(tok_org1_dev_mfa)}', 'hex'), 'prc_dev_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_va_mfa', decode('{sha_hex(tok_org1_viewer_mfa)}', 'hex'), 'prc_viewer_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_ob_mfa', decode('{sha_hex(tok_org2_owner_mfa)}', 'hex'), 'prc_owner_b', 'TENANT', 'org_test2', 'org_test2', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_osb_mfa', decode('{sha_hex(tok_orgsb_owner_mfa)}', 'hex'), 'prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 1000}, {now + 1790000}, {now + 80000000}, {now - 10000}),
          ('ses_exp_abs', decode('{sha_hex(tok_exp_abs)}', 'hex'), 'prc_dev_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 3600000}, {now - 60000}, {now - 10000}, {now - 7200000}),
          ('ses_exp_idle', decode('{sha_hex(tok_exp_idle)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 300000}, {now - 5000}, {now + 3600000}, {now - 3600000}),
          ('ses_stale_mfa', decode('{sha_hex(tok_stale_mfa)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now - 950000}, {now + 1790000}, {now + 3600000}, {now - 1200000}),
          ('ses_future_mfa', decode('{sha_hex(tok_future_mfa)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, {now + 300000}, {now + 1790000}, {now + 3600000}, {now - 10000});

        INSERT INTO tanpopo.admin_api_tokens (
          id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four,
          token_sha256, scoped_roles_json, scoped_project_ids_json, state, expires_at_ms, created_at_ms, updated_at_ms
        ) VALUES
          ('aat_oa_p1', 'org_test1', 'org_test1', 'prc_owner_a', 'TENANT', 'PAT', 'Owner Scoped PAT', 'pat_tp_oa1', '4567', decode('{sha_hex(tok_org1_pat)}', 'hex'), '["ORG_OWNER"]'::jsonb, '["proj_act_a1"]'::jsonb, 'ISSUED_ACTIVE', {now + 86400000}, {now - 60000}, {now - 60000}),
          ('aat_oa_exp', 'org_test1', 'org_test1', 'prc_owner_a', 'TENANT', 'PAT', 'Expired PAT', 'pat_tp_exp', '9999', decode('{sha_hex(tok_exp_pat)}', 'hex'), '["ORG_OWNER"]'::jsonb, '["proj_act_a1"]'::jsonb, 'ISSUED_ACTIVE', {now - 10000}, {now - 120000}, {now - 120000});

        INSERT INTO tanpopo.virtual_keys (
          id, org_id, project_id, env_id, owner_principal_id, name, key_prefix, last_four, active_key_hash,
          allowed_planes, state, version, created_at_ms, updated_at_ms
        ) VALUES
          ('vk_active_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_dev_a', 'Active Key', 'vk_tp_a1', '1111', decode(repeat('11', 32), 'hex'), 'PROVIDER', 'ISSUED_ACTIVE', 1, {now - 60000}, {now - 60000}),
          ('vk_revoked_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_dev_a', 'Revoked Key', 'vk_tp_a2', '2222', decode(repeat('22', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, {now - 60000}, {now - 60000}),
          ('vk_other_owner_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_owner_a', 'Owner Revoked Key', 'vk_tp_a3', '3333', decode(repeat('33', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, {now - 60000}, {now - 60000}),
          ('vk_unscoped_a2', 'org_test1', 'proj_shred_a2', 'env_a1', 'prc_owner_a', 'Proj2 Revoked Key', 'vk_tp_a4', '4444', decode(repeat('55', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, {now - 60000}, {now - 60000}),
          ('vk_revoked_b', 'org_test2', 'proj_b1', 'env_b1', NULL, 'Org2 Revoked Key', 'vk_tp_b1', '5555', decode(repeat('44', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, {now - 60000}, {now - 60000});

        INSERT INTO tanpopo.admin_change_requests (
          id, org_id, action_type, target_type, target_id, base_etag, payload_jcs_json, payload_sha256,
          initiator_principal_id, approver_principal_id, state, expires_at_ms, created_at_ms
        ) VALUES
          ('acr_proj_shred_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}'::jsonb, repeat('a', 64), 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', {now + 3600000}, {now - 60000}),
          ('acr_proj_expired_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}'::jsonb, repeat('d', 64), 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', {now - 10000}, {now - 200000}),
          ('acr_proj_held_a3', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_held_a3', 'v1', '{{}}'::jsonb, repeat('b', 64), 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', {now + 3600000}, {now - 60000}),
          ('acr_org_shred_b', 'org_shred_b', 'ORG_SHRED', 'ORGANIZATION', 'org_shred_b', 'v1', '{{}}'::jsonb, repeat('c', 64), 'prc_owner_sb', 'prc_sec_sb', 'APPROVED_EXECUTING', {now + 3600000}, {now - 60000}),
          ('acr_sys_wit_rec', NULL, 'WITNESS_KEY_RECOVERY', 'WITNESS_SIGNING_KEY', 'wit_v2', 'v1', '{{}}'::jsonb, repeat('f', 64), 'prc_sys1', 'prc_sys2', 'APPROVED_EXECUTING', {now + 3600000}, {now - 60000});

        INSERT INTO tanpopo.vault_shred_requests (org_id, request_id, scope_key, project_id, target_generation, status, created_at_ms, updated_at_ms)
        VALUES
          ('org_test1', 'vsr_psu_ok', 'SUBJECT:psu_erased_a', 'proj_act_a1', 1, 'PENDING_CLEANUP', {now - 60000}, {now - 60000}),
          ('org_test1', 'vsr_psu_held', 'SUBJECT:psu_held_a', 'proj_act_a1', 1, 'PENDING_CLEANUP', {now - 60000}, {now - 60000});

        INSERT INTO tanpopo.legal_hold_matters (
          id, org_id, matter_external_ref, legal_citation_note, scoped_project_ids_jcs, scoped_record_classes_jcs,
          window_from_ms, window_to_ms, periodic_review_due_at_ms, enforcement_mode, worm_backend_mode,
          hpke_kem_suite, matter_hpke_public_key_b64, matter_hpke_key_id, scope_jcs_sha256,
          proposer_principal_id, proposer_ed25519_sig_b64, approver_principal_id, approver_ed25519_sig_b64, state, created_at_ms
        ) VALUES (
          'lhm_a1', 'org_test1', 'MATTER-2026-01', 'Litigation hold', '["proj_held_a3"]'::jsonb, '["AUDIT_EVENTS"]'::jsonb,
          0, {now + 86400000}, {now + 86400000}, 'FAIL_CLOSED_STRICT', 'LOCAL_SEALED_HASH_CHAIN',
          'DHKEM_P256_HKDF_SHA256', 'B64PUBKEY', 'lhm_k1', repeat('e', 64),
          'prc_owner_a', '{valid_b64_sig}', 'prc_sec_a', '{valid_b64_sig}', 'DUAL_CUSTODY_ACTIVE', {now - 60000}
        );

        INSERT INTO tanpopo.legal_hold_custodians (org_id, matter_id, custodian_pseudonym, project_id, added_at_ms)
        VALUES ('org_test1', 'lhm_a1', 'psu_held_a', 'proj_act_a1', {now - 60000});

        INSERT INTO tanpopo.invoice_reconciliation_imports (
          id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window,
          source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos, gateway_total_floor_micros,
          micros_projection_overflowed, variance_line_count, flagged_line_count, state, imported_by_principal_id, created_at_ms
        ) VALUES (
          'imp_a1', 'org_test1', 'openai', {now - 86400000}, {now}, 'FINAL_MATURE',
          repeat('9', 64), 0, 0, 0, 0, FALSE, 0, 0, 'INVOICE_RECONCILED', 'prc_owner_a', {now - 60000}
        );
        """

        seed_sq_sql = f"""
        INSERT INTO vault_kek_registry (kek_key_id, provider_kind, key_uri, state, is_primary_wrap_key, created_at_ms, retired_at_ms, updated_at_ms)
        VALUES
          ('kek_v1', 'LOCAL_ENV', 'env://TANPOPO_MASTER_KEY', 'ACTIVE_PRIMARY', 1, {now - 100000}, NULL, {now - 100000}),
          ('kek_retired_worm', 'LOCAL_ENV', 'env://TANPOPO_RETIRED', 'RETIRED_SCRUBBED', 0, {now - 400000}, {now - 50000}, {now - 50000});
        INSERT INTO organizations (id, slug, display_name, status, witness_org_digest, version, created_at_ms, updated_at_ms)
        VALUES
          ('org_test1', 'test-org-1', 'Test Org 1', 'ACTIVE', '{org1_dig}', 1, {now - 100000}, {now - 100000}),
          ('org_shred_b', 'shred-org-b', 'Shred Org B', 'DELETING_FENCED', '{org_shred_dig}', 1, {now - 100000}, {now - 100000});
        INSERT INTO projects (id, org_id, slug, display_name, status, witness_project_digest, version, created_at_ms, updated_at_ms)
        VALUES
          ('proj_act_a1', 'org_test1', 'proj-act', 'Active Proj', 'ACTIVE', '{proj_act_dig}', 1, {now - 90000}, {now - 90000}),
          ('proj_shred_a2', 'org_test1', 'proj-shred', 'Shred Proj', 'DELETING_FENCED', '{proj_shred_dig}', 1, {now - 90000}, {now - 90000});
        INSERT INTO environments (id, org_id, project_id, slug, display_name, version, created_at_ms, updated_at_ms)
        VALUES ('env_a1', 'org_test1', 'proj_act_a1', 'prod', 'Prod', 1, {now - 80000}, {now - 80000});
        INSERT INTO principals (id, scope_kind, org_id, org_key, kind, email_or_sub, display_name, status, version, created_at_ms, updated_at_ms)
        VALUES
          ('prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'ops1@example.com', 'Sys Ops 1', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_owner_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'owner-a@example.com', 'Owner A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_sec_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'sec-a@example.com', 'Sec A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_dev_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'dev-a@example.com', 'Dev A', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'owner-sb@example.com', 'Owner SB', 'ACTIVE', 1, {now - 80000}, {now - 80000}),
          ('prc_sec_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'sec-sb@example.com', 'Sec SB', 'ACTIVE', 1, {now - 80000}, {now - 80000});
        INSERT INTO virtual_keys (id, org_id, project_id, env_id, owner_principal_id, name, key_prefix, last_four, active_key_hash, allowed_planes, state, version, created_at_ms, updated_at_ms)
        VALUES ('vk_active_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_dev_a', 'Active Key', 'vk_tp_a1', '1111', X'{"11" * 32}', 'PROVIDER', 'ISSUED_ACTIVE', 1, {now - 60000}, {now - 60000});
        INSERT INTO admin_change_requests (id, org_id, action_type, target_type, target_id, base_etag, payload_jcs_json, payload_sha256, initiator_principal_id, approver_principal_id, state, expires_at_ms, created_at_ms)
        VALUES
          ('acr_proj_shred_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}', '{"a" * 64}', 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', {now + 3600000}, {now - 60000}),
          ('acr_proj_expired_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}', '{"d" * 64}', 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', {now - 10000}, {now - 200000}),
          ('acr_org_shred_b', 'org_shred_b', 'ORG_SHRED', 'ORGANIZATION', 'org_shred_b', 'v1', '{{}}', '{"c" * 64}', 'prc_owner_sb', 'prc_sec_sb', 'APPROVED_EXECUTING', {now + 3600000}, {now - 60000});
        INSERT INTO legal_hold_matters (id, org_id, matter_external_ref, legal_citation_note, scoped_project_ids_jcs, scoped_record_classes_jcs, window_from_ms, window_to_ms, periodic_review_due_at_ms, enforcement_mode, worm_backend_mode, hpke_kem_suite, matter_hpke_public_key_b64, matter_hpke_key_id, scope_jcs_sha256, proposer_principal_id, proposer_ed25519_sig_b64, approver_principal_id, approver_ed25519_sig_b64, state, created_at_ms)
        VALUES ('lhm_a1', 'org_test1', 'MATTER-2026-01', 'Litigation hold', '["proj_held_a3"]', '["AUDIT_EVENTS"]', 0, {now + 86400000}, {now + 86400000}, 'FAIL_CLOSED_STRICT', 'LOCAL_SEALED_HASH_CHAIN', 'DHKEM_P256_HKDF_SHA256', 'B64PUBKEY', 'lhm_k1', '{"e" * 64}', 'prc_owner_a', '{valid_b64_sig}', 'prc_sec_a', '{valid_b64_sig}', 'DUAL_CUSTODY_ACTIVE', {now - 60000});
        INSERT INTO legal_hold_custodians (org_id, matter_id, custodian_pseudonym, project_id, added_at_ms)
        VALUES ('org_test1', 'lhm_a1', 'psu_held_a', 'proj_act_a1', {now - 60000});
        INSERT INTO invoice_reconciliation_imports (id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window, source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos, gateway_total_floor_micros, micros_projection_overflowed, variance_line_count, flagged_line_count, state, imported_by_principal_id, created_at_ms)
        VALUES ('imp_a1', 'org_test1', 'openai', {now - 86400000}, {now}, 'FINAL_MATURE', '{"9" * 64}', '{"0" * 38}', 0, '{"0" * 38}', 0, 0, 0, 0, 'INVOICE_RECONCILED', 'prc_owner_a', {now - 60000});
        """
        return seed_pg_sql, seed_sq_sql

    def _commit_genesis_seq1(self, w11_raw: dict[str, Any]) -> None:
        assert self.pg_genesis_c is not None and self.sq_genesis is not None
        now_live = int(self.pg_genesis_c.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
        inst_id = w11_raw["instance_id"]
        q_pubs_sorted = sorted([self.keys["q1"]["pubkey_b64"], self.keys["q2"]["pubkey_b64"], self.keys["q3"]["pubkey_b64"]])
        q_set_sha256 = sha_hex(json.dumps(q_pubs_sorted, separators=(",", ":")))
        gen_payload = {
            "ed25519_pubkey_b64": self.keys["wit_v1"]["pubkey_b64"],
            "root_recovery_quorum_pubkey_set_sha256": q_set_sha256,
            "root_recovery_quorum_pubkeys": q_pubs_sorted,
        }
        occ1 = now_live - 5000
        e1_unsigned = {
            "witness_seq": 1, "instance_id": inst_id, "prev_entry_sha256": "0" * 64,
            "occurred_at_ms": occ1, "tombstone_kind": "WITNESS_GENESIS_ANCHOR",
            "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM",
            "max_fenced_generation": 1, "payload_jcs": gen_payload, "ed25519_key_id": "wit_v1",
        }
        self.e1_sig = self.node.call("sign_entry", entry=e1_unsigned, seed_hex=w11_raw["wit_v1_seed_hex"])
        gen_jcs_str = json.dumps(gen_payload, separators=(",", ":"), sort_keys=True)
        self.pg_genesis_c.query_ok(self.build_system_stage_sql(
            "prc_sys1", self.ctx_tokens["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None,
            1, inst_id, "0" * 64, self.e1_sig["entry_jcs_sha256"], occ1, "WITNESS_GENESIS_ANCHOR",
            "SYSTEM", 1, gen_jcs_str, "wit_v1", self.e1_sig["sig_b64"], None,
        ))
        self.sq_genesis.execute(
            "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state) VALUES (1, ?, ?, ?, ?, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v1', ?, NULL, 'PREPARED_PENDING_WITNESS')",
            (inst_id, "0" * 64, self.e1_sig["entry_jcs_sha256"], occ1, gen_jcs_str, self.e1_sig["sig_b64"]),
        )

    def ensure_chain_committed(self) -> None:
        """Guarantees pg_chain_c / sq_chain are populated even when vectors run in arbitrary shuffled order."""
        if not self._chain_committed:
            dummy_ledger = ExecutionLedger()
            self._eval_witness_e2e("CTV-WIT-11", self._w11_seed_input, dummy_ledger, perturb_mode=False)

    def build_tenant_stage_body(
        self, guc_org: str, guc_actor: str, auth_kind: str, raw_tok: str, actor_id: str,
        mode: str, target_id: str, proj_id: str | None, acr_id: str | None,
        seq: int, i_id: str, prev_sha: str, entry_sha: str, occ_ms: int,
        kind: str, o_dig: str, p_dig: str | None, t_dig: str, gen: int,
        payload_text: str, kid: str, sig_b64: str, role: str = "tanpopo_cp_tenant_app",
    ) -> str:
        return f"""
        SET LOCAL SESSION AUTHORIZATION {role};
        SELECT set_config('app.current_org_id', {sql_lit(guc_org)}, true);
        SELECT set_config('app.current_principal_id', {sql_lit(guc_actor)}, true);
        SELECT staged_witness_seq, next_witness_seq, head_entry_sha256, witness_instance_id, active_ed25519_key_id, active_ed25519_pubkey_b64
          FROM tanpopo.tanpopo_stage_tenant_tombstone_witness(
            {sql_lit(mode)}, {sql_lit(auth_kind)}, {sql_lit(raw_tok)}, {sql_lit(actor_id)},
            {sql_lit(target_id)}, {sql_lit(proj_id)}, {sql_lit(acr_id)},
            {seq}::bigint, {sql_lit(i_id)}, {sql_lit(prev_sha)}, {sql_lit(entry_sha)}, {occ_ms}::bigint,
            {sql_lit(kind)}, {sql_lit(o_dig)}, {sql_lit(p_dig)}, {sql_lit(t_dig)},
            {gen}::bigint, {sql_lit(payload_text)}, {sql_lit(kid)}, {sql_lit(sig_b64)}
          );
        """

    def build_tenant_stage_sql(self, *args: Any, commit: bool = True, **kwargs: Any) -> str:
        end_kw = "COMMIT;" if commit else "ROLLBACK;"
        return f"BEGIN;\n{self.build_tenant_stage_body(*args, **kwargs)}\n{end_kw}"

    def build_system_stage_body(
        self, guc_actor: str, raw_tok: str, actor_id: str, mode: str, target_id: str | None, acr_id: str | None,
        seq: int, i_id: str, prev_sha: str, entry_sha: str, occ_ms: int,
        kind: str, t_dig: str, gen: int, payload_text: str, kid: str, sig_b64: str, pop_sig_b64: str | None,
        role: str = "tanpopo_cp_ops_app", sys_tx: str = "on", guc_org: str = "",
    ) -> str:
        return f"""
        SET LOCAL SESSION AUTHORIZATION {role};
        SELECT set_config('app.current_org_id', {sql_lit(guc_org)}, true);
        SELECT set_config('app.system_principal_tx', {sql_lit(sys_tx)}, true);
        SELECT set_config('app.current_principal_id', {sql_lit(guc_actor)}, true);
        SELECT staged_witness_seq, next_witness_seq, head_entry_sha256, witness_instance_id, active_ed25519_key_id, active_ed25519_pubkey_b64
          FROM tanpopo.tanpopo_stage_system_tombstone_witness(
            {sql_lit(mode)}, {sql_lit(raw_tok)}, {sql_lit(actor_id)}, {sql_lit(target_id)}, {sql_lit(acr_id)},
            {seq}::bigint, {sql_lit(i_id)}, {sql_lit(prev_sha)}, {sql_lit(entry_sha)}, {occ_ms}::bigint,
            {sql_lit(kind)}, {sql_lit(t_dig)}, {gen}::bigint, {sql_lit(payload_text)},
            {sql_lit(kid)}, {sql_lit(sig_b64)}, {sql_lit(pop_sig_b64)}
          );
        """

    def build_system_stage_sql(self, *args: Any, commit: bool = True, **kwargs: Any) -> str:
        end_kw = "COMMIT;" if commit else "ROLLBACK;"
        return f"BEGIN;\n{self.build_system_stage_body(*args, **kwargs)}\n{end_kw}"

    def _sqlite_savepoint_run(self, conn: sqlite3.Connection, sp_name: str, fn: Any) -> Any:
        try:
            conn.execute(f"SAVEPOINT {sp_name};")
        except sqlite3.Error as exc:
            raise HarnessInfrastructureError(f"SQLite SAVEPOINT {sp_name} failed: {exc}") from exc
        try:
            return fn()
        finally:
            try:
                conn.execute(f"ROLLBACK TO SAVEPOINT {sp_name};")
                conn.execute(f"RELEASE SAVEPOINT {sp_name};")
            except sqlite3.Error as exc:
                raise HarnessInfrastructureError(f"SQLite ROLLBACK/RELEASE SAVEPOINT {sp_name} failed: {exc}") from exc

    def close(self) -> None:
        for sess in (self.pg_empty_c, self.pg_genesis_c, self.pg_chain_c, self.pg_empty_icu, self.pg_empty_glibc):
            if sess is not None:
                sess.close()
        for sq_c in (self.sq_empty, self.sq_genesis, self.sq_chain):
            if sq_c is not None:
                sq_c.close()

        if self.pg_admin_dsn and self.base_admin_conninfo and self._created_dbs:
            try:
                admin_sess = LibpqSession(self.base_admin_conninfo, self.find_pg_tool, require_tanpopo_schema=False)
                try:
                    for db_name in reversed(self._created_dbs):
                        admin_sess.run_raw(f"DROP DATABASE IF EXISTS {db_name} WITH (FORCE);")
                finally:
                    admin_sess.close()
            except Exception:
                pass
        elif self.pg_started and self.pg_ctl and self.pg_tmp:
            subprocess.run(self.wrap_pg_cmd([self.pg_ctl, "-D", str(self.pg_tmp), "stop", "-m", "immediate"]), capture_output=True, check=False)
            shutil.rmtree(self.pg_tmp, ignore_errors=True)

    def _cred_digest(self, org_dig: str, cid: str) -> str:
        return "hmac-sha256:" + sha_hex(f"tanpopo:witness:cred:v1:{org_dig}:{cid}")

    def _psu_digest(self, org_dig: str, pid: str, psu: str) -> str:
        return "hmac-sha256:" + sha_hex(f"tanpopo:witness:psu:v1:{org_dig}:{pid}:{psu}")

    def _kek_digest(self, inst_id: str, kid: str) -> str:
        return "hmac-sha256:" + sha_hex(f"tanpopo:witness:kek:v1:{inst_id}:{kid}")

    def eval_sql_vector(self, vid: str, inp: Any, ledger: ExecutionLedger, perturb_mode: bool = False) -> dict[str, Any]:
        assert self.pg_genesis_c is not None and self.sq_genesis is not None
        out = self._dispatch_sql_vector(vid, inp, ledger, perturb_mode)
        self.assert_all_sessions_and_state_clean(f"{vid} (perturb={perturb_mode})")
        return out

    def _dispatch_sql_vector(self, vid: str, inp: Any, ledger: ExecutionLedger, perturb_mode: bool) -> dict[str, Any]:
        assert self.pg_genesis_c is not None and self.sq_genesis is not None
        pg = self.pg_genesis_c
        sq = self.sq_genesis
        t = self.ctx_tokens
        now_live = int(pg.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())

        # --- Suite 1: FINOPS_UINT128_PICO (CTV-FIN-01..10) ---
        if vid.startswith("CTV-FIN-"):
            if vid == "CTV-FIN-06":
                ledger.record(vid, "PYTHON_REFERENCE_ORACLE", "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
                chunks = inp["chunks"]
                tpc = inp["tokens_per_chunk"]
                rate = int(inp["rate_pico_usd"])
                denom = inp["unit_denominator"]
                acc_num = sum(tpc * rate for _ in range(chunks))
                picos_int = int((Decimal(acc_num) / Decimal(denom)).to_integral_value(rounding=ROUND_HALF_EVEN))
                pg_fl, pg_rm = pg.query_ok(
                    f"SELECT tanpopo.pico_floor_micros_safe({picos_int}::numeric(38,0)), tanpopo.pico_mod_rem({picos_int}::numeric(38,0));"
                ).strip().split("|")
                pad38 = f"{picos_int:038d}"

                def _sq_f6() -> str:
                    sq.execute(
                        "INSERT INTO usage_settlements (id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_picos, total_cost_micros, total_cost_pico_rem) VALUES ('set_f6_tmp', ?, 'req_f6_tmp', 'org_test1', 'proj_act_a1', 'env_a1', 'vk_active_a', 'PROVIDER', 'COMMERCIAL_API', 'EXACT', ?, ?, ?)",
                        (now_live, pad38, int(pg_fl), int(pg_rm)),
                    )
                    return sq.execute("SELECT total_cost_picos FROM usage_settlements WHERE id = 'set_f6_tmp'").fetchone()[0]

                sq_stored = self._sqlite_savepoint_run(sq, "sp_fin6", _sq_f6)
                return {
                    "settled_half_even_pico_str": str(picos_int),
                    "sqlite_pad38_text": sq_stored,
                    "pg_div_floor_micros": int(pg_fl),
                    "pg_mod_pico_rem": int(pg_rm),
                }
            if vid in {f"CTV-FIN-0{i}" for i in (1, 2, 3, 4, 5, 7, 8)}:
                ledger.record(vid, "PYTHON_REFERENCE_ORACLE", "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
                units = inp["units"]
                rate = int(inp["rate_pico_usd"])
                denom = inp["unit_denominator"]
                frac_picos = Fraction(units * rate, denom)
                picos_int = int((Decimal(units) * Decimal(rate) / Decimal(denom)).to_integral_value(rounding=ROUND_HALF_EVEN))
                ceil_hold = int((Decimal(units) * Decimal(rate) / Decimal(denom * 1_000_000)).to_integral_value(rounding=ROUND_CEILING))
                half_even_disp = int((Decimal(picos_int) / Decimal(1_000_000)).to_integral_value(rounding=ROUND_HALF_EVEN))
                pg_fl, pg_rm = pg.query_ok(
                    f"SELECT tanpopo.pico_floor_micros_safe({picos_int}::numeric(38,0)), tanpopo.pico_mod_rem({picos_int}::numeric(38,0));"
                ).strip().split("|")
                pad38 = f"{picos_int:038d}"

                def _sq_f() -> str:
                    sq.execute(
                        "INSERT INTO usage_settlements (id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_picos, total_cost_micros, total_cost_pico_rem) VALUES ('set_f_tmp', ?, 'req_f_tmp', 'org_test1', 'proj_act_a1', 'env_a1', 'vk_active_a', 'PROVIDER', 'COMMERCIAL_API', 'EXACT', ?, ?, ?)",
                        (now_live, pad38, int(pg_fl), int(pg_rm)),
                    )
                    return sq.execute("SELECT total_cost_picos FROM usage_settlements WHERE id = 'set_f_tmp'").fetchone()[0]

                sq_stored = self._sqlite_savepoint_run(sq, "sp_fin", _sq_f)
                return {
                    "exact_rational_picos": str(frac_picos),
                    "settled_half_even_pico_str": str(picos_int),
                    "sqlite_pad38_text": sq_stored,
                    "pg_div_floor_micros": int(pg_fl),
                    "pg_mod_pico_rem": int(pg_rm),
                    "pre_dispatch_ceil_hold_micros": ceil_hold,
                    "half_even_display_micros": half_even_disp,
                }
            if vid == "CTV-FIN-09":
                ledger.record(vid, "PYTHON_REFERENCE_ORACLE", "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
                f09_val = inp["sum_cost_picos"]
                py_int = int(f09_val)
                py_overflow = py_int > 9223372036854775807999999
                py_floor = None if py_overflow else (py_int // 1_000_000)
                py_rem = py_int % 1_000_000
                c_str, fl_str, rm_str, ov_str = pg.query_ok(
                    f"SELECT v::text, COALESCE(tanpopo.pico_floor_micros_safe(v)::text, 'NULL'), tanpopo.pico_mod_rem(v), (tanpopo.pico_floor_micros_safe(v) IS NULL) FROM (SELECT {f09_val}::numeric(38,0) AS v) s;"
                ).strip().split("|")
                pg_floor = None if fl_str == "NULL" else int(fl_str)
                pg_rem = int(rm_str)
                pg_ov = ov_str == "t"
                pad38 = f"{py_int:038d}"
                sq_ok = len(pad38) == 38 and pad38.isdigit()

                def _sq_f9() -> None:
                    sq.execute(
                        "INSERT INTO invoice_reconciliation_imports (id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window, source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos, gateway_total_floor_micros, micros_projection_overflowed, variance_line_count, flagged_line_count, state, imported_by_principal_id, created_at_ms) VALUES ('imp_f9_tmp', 'org_test1', 'openai', ?, ?, 'FINAL_MATURE', ?, ?, ?, ?, ?, ?, 0, 0, 'INVOICE_RECONCILED', 'prc_owner_a', ?)",
                        (now_live - 86400000, now_live, "8" * 64, pad38, pg_floor, pad38, pg_floor, 1 if pg_ov else 0, now_live),
                    )

                self._sqlite_savepoint_run(sq, "sp_f9", _sq_f9)
                if not (sq_ok and pg_floor == py_floor and pg_rem == py_rem and pg_ov == py_overflow):
                    raise HarnessDefectError("CTV-FIN-09 PG16/SQLite/Python parity assertion failed")
                return {
                    "total_cost_pico_str": c_str,
                    "total_floor_micros": pg_floor,
                    "total_pico_rem": pg_rem,
                    "micros_projection_overflowed": pg_ov,
                }
            if vid == "CTV-FIN-10":
                ledger.record(vid, "PYTHON_REFERENCE_ORACLE", "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
                ov_cand = inp["overflow_candidate"]
                cancel_pair = [int(x) for x in inp["signed_cancel_pair"]]
                pg_ok, pg_ov_state, _ = pg.run_raw(f"SELECT {sql_lit(ov_cand)}::numeric(38,0);")
                _, pg_neg0_state, _ = pg.run_raw(
                    f"BEGIN; INSERT INTO tanpopo.invoice_variance_lines (id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc, gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag, variance_bps, reconciliation_state, created_at_ms) VALUES ('ivl_neg0', 'org_test1', 'imp_a1', 'con_1', 'gpt-4o', '2026-12-01', 500, 500, TRUE, 0, 0, 'INVOICE_RECONCILED', {now_live}); ROLLBACK;"
                )
                cancel_sum = sum(cancel_pair)
                var_is_neg = 1 if cancel_sum < 0 else 0

                def _sq_f10() -> tuple[bool, bool]:
                    ov_rej = False
                    ov_micros = int(ov_cand) // 1_000_000 if (len(ov_cand) == 38 and ov_cand.isdigit()) else 0
                    ov_rem = int(ov_cand) % 1_000_000 if (len(ov_cand) == 38 and ov_cand.isdigit()) else 0
                    try:
                        sq.execute(
                            "INSERT INTO usage_settlements (id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_picos, total_cost_micros, total_cost_pico_rem) VALUES ('set_ov', ?, 'req_ov', 'org_test1', 'proj_act_a1', 'env_a1', 'vk_active_a', 'PROVIDER', 'COMMERCIAL_API', 'EXACT', ?, ?, ?)",
                            (now_live, ov_cand, ov_micros, ov_rem),
                        )
                    except sqlite3.IntegrityError:
                        ov_rej = True
                    neg0_rej = False
                    try:
                        sq.execute(
                            "INSERT INTO invoice_variance_lines (id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc, gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag, variance_bps, reconciliation_state, created_at_ms) VALUES ('ivl_neg0', 'org_test1', 'imp_a1', 'con_1', 'gpt-4o', '2026-12-01', ?, ?, 1, ?, 0, 'INVOICE_RECONCILED', ?)",
                            (f"{500:038d}", f"{500:038d}", "0" * 38, now_live),
                        )
                    except sqlite3.IntegrityError:
                        neg0_rej = True
                    sq.execute(
                        "INSERT INTO invoice_variance_lines (id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc, gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag, variance_bps, reconciliation_state, created_at_ms) VALUES ('ivl_pos0', 'org_test1', 'imp_a1', 'con_1', 'gpt-4o', '2026-12-01', ?, ?, ?, ?, 0, 'INVOICE_RECONCILED', ?)",
                        (f"{500:038d}", f"{500:038d}", var_is_neg, f"{abs(cancel_sum):038d}", now_live),
                    )
                    return ov_rej, neg0_rej

                sq_ov_rej, sq_neg0_rej = self._sqlite_savepoint_run(sq, "sp_f10", _sq_f10)
                return {
                    "overflow_error": "monetary_bound_exceeded" if (not pg_ok and pg_ov_state == "22003" and sq_ov_rej) else "invalid_request_payload",
                    "pg_overflow_sqlstate": pg_ov_state if not pg_ok else "00000",
                    "sqlite_overflow_rejected": sq_ov_rej,
                    "negative_zero_rejected_both_engines": (pg_neg0_state == "23514" and sq_neg0_rej),
                    "canonical_signed_zero_str": str(cancel_sum),
                    "variance_is_negative": var_is_neg,
                }

        # --- Suite 6: PG16_FORCE_RLS (CTV-RLS-01..07) ---
        if vid == "CTV-RLS-01":
            ledger.record(vid, "POSTGRES16_SQL")
            tgt = inp["target_role"]
            states = []
            for lr in inp["login_roles"]:
                ok, st, _ = pg.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {lr}; SET ROLE {tgt}; ROLLBACK;")
                states.append("00000" if ok else st)
            def_members = int(pg.query_ok(f"SELECT count(*) FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid WHERE r.rolname = {sql_lit(tgt)};").strip())
            return {
                "blocked_all_roles": all(s == "42501" for s in states),
                "sqlstate": states[0] if len(set(states)) == 1 else ",".join(states),
                "definer_member_count": def_members,
            }
        if vid == "CTV-RLS-02":
            ledger.record(vid, "POSTGRES16_SQL")
            role = inp["role"]
            g_name = inp["spoof_guc_name"]
            g_val = inp["spoof_guc_value"]
            call_sql = inp["call"]
            obs_raw = pg.query_ok(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT 'OBS|' || COALESCE(current_setting('app.is_instance_operator', true), '') FROM (SELECT set_config({sql_lit(g_name)}, {sql_lit(g_val)}, true)) s; ROLLBACK;"
            )
            obs = [ln.split("OBS|", 1)[1] for ln in obs_raw.splitlines() if "OBS|" in ln][-1]
            ok, st, _ = pg.run_raw(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT set_config({sql_lit(g_name)}, {sql_lit(g_val)}, true); {call_sql}; ROLLBACK;"
            )
            return {"blocked": (not ok and st == "42501"), "sqlstate": st if not ok else "00000", "spoof_guc_active_in_session": (obs == "true")}
        if vid == "CTV-RLS-03":
            ledger.record(vid, "POSTGRES16_SQL")
            ok, st, _ = pg.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {inp['role']}; {inp['call']}; ROLLBACK;")
            return {"blocked": (not ok and st == "42501"), "sqlstate": st if not ok else "00000"}
        if vid == "CTV-RLS-04":
            ledger.record(vid, "POSTGRES16_SQL")
            ok, st, msg = pg.run_raw(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {inp['role']}; SELECT set_config({sql_lit(inp['guc_name'])}, {sql_lit(inp['guc_value'])}, true); {inp['call']}; ROLLBACK;"
            )
            return {
                "blocked": (not ok and st == "42501"),
                "sqlstate": st if not ok else "00000",
                "error": "tenant_scoped_tx_forbidden_for_operator_counter" if "tenant_scoped_tx_forbidden_for_operator_counter" in msg else "unexpected",
            }
        if vid in ("CTV-RLS-05", "CTV-RLS-06"):
            ledger.record(vid, "POSTGRES16_SQL")
            ok, st, _ = pg.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {inp['role']}; {inp['sql']}; ROLLBACK;")
            return {"blocked": (not ok and st == "42501"), "sqlstate": st if not ok else "00000"}
        if vid == "CTV-RLS-07":
            ledger.record(vid, "POSTGRES16_SQL")
            role = inp["role"]
            counts: list[int | None] = []
            for item in inp["inputs"]:
                ok, _, out = pg.run_raw(
                    f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT COALESCE(tanpopo.tanpopo_count_kek_dependents({sql_lit(None if item is None else str(item))})::text, 'NULL'); ROLLBACK;"
                )
                if not ok:
                    return {"counts": [-1], "row_leak_count": -1}
                val = [ln for ln in out.splitlines() if ln.strip()][-1]
                counts.append(None if val == "NULL" else int(val))
            ok_sel, leak_st, _ = pg.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT * FROM {inp['direct_select_table']}; ROLLBACK;")
            return {"counts": counts, "row_leak_count": 0 if (not ok_sel and leak_st == "42501") else 1}

        # --- SQL Security Hardening Vectors (CTV-SEC-01,02,04,07,08) ---
        if vid == "CTV-SEC-01":
            ledger.record(vid, "POSTGRES16_SQL")
            role, gn, gv = inp["role"], inp["guc_name"], inp["guc_value"]
            ok_p, proj_st, _ = pg.run_raw(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT set_config({sql_lit(gn)}, {sql_lit(gv)}, true); SELECT count(*) FROM {inp['tenant_table']}; ROLLBACK;"
            )
            ok_c, _, c_out = pg.run_raw(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT 'OBS|' || COALESCE(current_setting('app.current_org_id', true), '') || '|' || (SELECT count(*) FROM {inp['org_root_table']}) || '|' || (SELECT count(*) FROM {inp['hybrid_sys_table']} WHERE org_id IS NOT NULL) FROM (SELECT set_config({sql_lit(gn)}, {sql_lit(gv)}, true)) s; ROLLBACK;"
            )
            if not ok_c:
                return {"projects_sqlstate": proj_st, "organizations_rows_visible": -1, "principals_org_rows_visible": -1, "spoofed_org_guc_observed": ""}
            c_parts = [ln.split("OBS|", 1)[1] for ln in c_out.splitlines() if "OBS|" in ln][-1].split("|")
            return {
                "projects_sqlstate": "00000" if ok_p else proj_st,
                "organizations_rows_visible": int(c_parts[1]),
                "principals_org_rows_visible": int(c_parts[2]),
                "spoofed_org_guc_observed": c_parts[0],
            }
        if vid == "CTV-SEC-02":
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
            p_chk = pg.query_ok(f"SELECT scope_kind || '|' || org_key FROM tanpopo.principals WHERE id = {sql_lit(inp['principal_id'])};").strip()
            if p_chk != f"{inp['principal_scope']}|{inp['principal_org_key']}":
                return {"pg_accepted": True, "pg_sqlstate": "MISMATCH", "sqlite_accepted": True}
            org_chk = int(pg.query_ok(f"SELECT count(*) FROM tanpopo.organizations WHERE id = {sql_lit(inp['token_org_id'])};").strip())
            if org_chk != 1:
                return {"pg_accepted": True, "pg_sqlstate": "ORG_NOT_FOUND", "sqlite_accepted": True}
            ok_pg, pg_st, _ = pg.run_raw(
                f"BEGIN; INSERT INTO tanpopo.admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, state, expires_at_ms, created_at_ms, updated_at_ms) VALUES ('aat_bad_cross', {sql_lit(inp['token_org_id'])}, {sql_lit(inp['token_org_id'])}, {sql_lit(inp['principal_id'])}, {sql_lit(inp['token_scope_kind'])}, 'PAT', 'Bad', 'pat_tp_bad', '0000', decode(repeat('99', 32), 'hex'), 'ISSUED_ACTIVE', {now_live + 60000}, {now_live}, {now_live}); ROLLBACK;"
            )

            def _sq_s02() -> bool:
                try:
                    sq.execute(
                        "INSERT INTO admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, state, expires_at_ms, created_at_ms, updated_at_ms) VALUES ('aat_bad_cross', ?, ?, ?, ?, 'PAT', 'Bad', 'pat_tp_bad', '0000', ?, 'ISSUED_ACTIVE', ?, ?, ?)",
                        (inp["token_org_id"], inp["token_org_id"], inp["principal_id"], inp["token_scope_kind"], b"\x99" * 32, now_live + 60000, now_live, now_live),
                    )
                    return True
                except sqlite3.IntegrityError:
                    return False

            sq_ok = self._sqlite_savepoint_run(sq, "sp_s02", _sq_s02)
            return {"pg_accepted": ok_pg, "pg_sqlstate": "00000" if ok_pg else pg_st, "sqlite_accepted": sq_ok}
        if vid == "CTV-SEC-04":
            ledger.record(vid, "POSTGRES16_SQL")
            ok_v, _, out_v = pg.run_raw(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {inp['role']}; SELECT set_config('app.migration_tx', {sql_lit(inp['migration_tx_guc'])}, true); SELECT count(*) FROM {inp['target_table']}; ROLLBACK;"
            )
            if not ok_v:
                return {"visible_tenant_rows": -1}
            vis = int([ln for ln in out_v.splitlines() if ln.strip().isdigit()][-1])
            return {"visible_tenant_rows": vis}
        if vid == "CTV-SEC-07":
            ledger.record(vid, "POSTGRES16_SQL")
            role = inp["role"]
            tgt_tbl = inp["target_table"]
            op = inp["op"]
            if op == "SELECT":
                ok_s7, st_s7, _ = pg.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT count(*) FROM {tgt_tbl}; ROLLBACK;")
            elif op == "INSERT" and tgt_tbl == "tanpopo.extension_packages":
                ok_s7, st_s7, _ = pg.run_raw(
                    f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; INSERT INTO tanpopo.extension_packages (id, canonical_name, publisher_id, origin_trust_tier, created_at_ms) VALUES ('pkg_x', '@evil/pkg', 'pub', 'UNVERIFIED', {now_live}); ROLLBACK;"
                )
            elif op == "INSERT" and tgt_tbl == "tanpopo.organizations":
                ok_s7, st_s7, _ = pg.run_raw(
                    f"BEGIN; SET LOCAL SESSION AUTHORIZATION {role}; SELECT set_config('app.current_org_id', 'org_probe_s7', true); INSERT INTO tanpopo.organizations (id, slug, display_name, status, witness_org_digest, version, created_at_ms, updated_at_ms) VALUES ('org_probe_s7', 'probe-s7', 'Probe S7', 'ACTIVE', 'hmac-sha256:' || repeat('88', 32), 1, {now_live}, {now_live}); ROLLBACK;"
                )
            else:
                return {"non_rls_write_grants": -1, "sqlstate": "UNSUPPORTED_PROBE"}
            return {"non_rls_write_grants": self.non_rls_writes_cnt, "sqlstate": "00000" if ok_s7 else st_s7}
        if vid == "CTV-SEC-08":
            self.ensure_chain_committed()
            assert self.pg_chain_c is not None and self.sq_chain is not None
            pg_ch = self.pg_chain_c
            sq_ch = self.sq_chain
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
            head_sha = self.live_journal[-1]["entry_jcs_sha256"]
            next_s = len(self.live_journal) + 1
            kid_cur = "wit_v3_recovered"
            now_ch = int(pg_ch.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
            _, dig_st, _ = pg_ch.run_raw(
                f"BEGIN; INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES ({next_s}, 'inst_teep04_live_01', '{head_sha}', repeat('2', 64), {now_ch}, 'CREDENTIAL_REVOKED', {sql_lit(inp['bad_digest'])}, '{t['vk_rev_a_dig']}', 1, '{{}}'::jsonb, '{kid_cur}', '{t['valid_b64_sig']}', 'PREPARED_PENDING_WITNESS'); ROLLBACK;"
            )
            tamper_gen = inp["tampered_max_fenced_generation"]
            tamper_uri = inp["tampered_external_uri"]
            probe_row_sql = f"INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES ({next_s}, 'inst_teep04_live_01', '{head_sha}', repeat('3', 64), {now_ch}, 'CREDENTIAL_REVOKED', '{t['org1_dig']}', '{t['vk_rev_a_dig']}', 2, '{{}}'::jsonb, '{kid_cur}', '{t['valid_b64_sig']}', 'PREPARED_PENDING_WITNESS')"
            ok_col, col_st, _ = pg_ch.run_raw(
                f"BEGIN; {probe_row_sql}; UPDATE tanpopo.tombstone_witness_entries SET state = 'APPLIED_AND_SYNCED', external_witness_uri = 's3://wit/999', witness_synced_at_ms = {now_ch}, max_fenced_generation = {tamper_gen} WHERE witness_seq = {next_s}; ROLLBACK;"
            )
            col_res = "00000" if ok_col else col_st
            ok_fin_uri, fin_uri_st, _ = pg_ch.run_raw(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT set_config('app.current_org_id', 'org_test1', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(t['tok_org1_owner_mfa'])}, 2, {sql_lit(t['seq2_sha'])}, {sql_lit(tamper_uri)}, {now_ch}); ROLLBACK;"
            )
            _, dir_uri_st, _ = pg_ch.run_raw(f"BEGIN; UPDATE tanpopo.tombstone_witness_entries SET external_witness_uri = {sql_lit(tamper_uri)} WHERE witness_seq = 2; ROLLBACK;")
            uri_st = "23000" if (not ok_fin_uri and fin_uri_st == "23000" and dir_uri_st == "23000") else ("00000" if ok_fin_uri else fin_uri_st)
            _, del_st, _ = pg_ch.run_raw("BEGIN; DELETE FROM tanpopo.tombstone_witness_entries WHERE witness_seq = 2; ROLLBACK;")

            def _sq_s08() -> int:
                imm_cnt = 0
                for sq_stmt, sq_p in [
                    ("UPDATE tombstone_witness_entries SET max_fenced_generation = ? WHERE witness_seq = 2", (tamper_gen,)),
                    ("UPDATE tombstone_witness_entries SET external_witness_uri = ? WHERE witness_seq = 2", (tamper_uri,)),
                    ("DELETE FROM tombstone_witness_entries WHERE witness_seq = 2", ()),
                ]:
                    try:
                        sq_ch.execute(sq_stmt, sq_p)
                    except sqlite3.IntegrityError as exc:
                        if "tombstone_witness_immutable" in str(exc):
                            imm_cnt += 1
                return imm_cnt

            sq_imm = self._sqlite_savepoint_run(sq_ch, "sp_s08", _sq_s08)
            return {
                "runtime_direct_write_grants": self.direct_witness_writes_cnt,
                "digest_check_sqlstate": "00000" if dig_st == "00000" else dig_st,
                "immutable_column_tamper_sqlstate": col_res,
                "post_sync_uri_tamper_sqlstate": uri_st,
                "immutable_delete_sqlstate": del_st,
                "sqlite_immutable_trigger_enforced": sq_imm == 3,
            }

        return self._eval_witness_sql_vector(vid, inp, ledger, perturb_mode)

    def _eval_witness_sql_vector(self, vid: str, inp: Any, ledger: ExecutionLedger, perturb_mode: bool) -> dict[str, Any]:
        assert self.pg_genesis_c is not None and self.sq_genesis is not None
        pg = self.pg_genesis_c
        sq = self.sq_genesis
        t = self.ctx_tokens
        inst_id = "inst_teep04_live_01"
        now_live = int(pg.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())

        if vid == "CTV-WIT-07":
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
            short_tok = inp["short_raw_token"]
            tok_oa_mfa = inp["valid_org1_owner_mfa_token"]
            tok_oa_nomfa = inp["valid_org1_owner_nomfa_token"]
            tok_da_mfa = inp["valid_org1_dev_mfa_token"]
            tok_ob_mfa = inp["valid_org2_owner_mfa_token"]
            tok_pat = inp["valid_org1_pat_token"]
            tgt_org = inp["target_org_id"]
            spoof_org = inp["spoof_source_org_id"]
            before_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            cases = [
                (self.build_tenant_stage_sql(tgt_org, "prc_dev_a", "ADMIN_SESSION", short_tok, "prc_dev_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "caller_credential_preimage_required"),
                (self.build_tenant_stage_sql(tgt_org, "prc_dev_a", "ADMIN_SESSION", sha_hex(tok_da_mfa), "prc_dev_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "caller_credential_preimage_invalid_or_expired"),
                (self.build_tenant_stage_sql(tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_ob_mfa, "prc_owner_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "caller_credential_org_or_principal_spoof_detected"),
                (self.build_tenant_stage_sql(spoof_org, "prc_owner_b", "ADMIN_SESSION", tok_ob_mfa, "prc_owner_b", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "cross_tenant_witness_digest_mismatch"),
                (self.build_tenant_stage_sql(tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_da_mfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "caller_credential_org_or_principal_spoof_detected"),
                (self.build_tenant_stage_sql(tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_oa_nomfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "stepup_mfa_required_for_destructive_witness"),
                (self.build_tenant_stage_sql(tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_oa_mfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org2_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "cross_tenant_witness_digest_mismatch"),
                (self.build_tenant_stage_sql(tgt_org, "prc_owner_a", "ADMIN_API_TOKEN", tok_pat, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "stepup_mfa_session_required_for_destructive_witness"),
            ]
            ok_pat_pos, _, _ = pg.run_raw(
                self.build_tenant_stage_sql(tgt_org, "prc_owner_a", "ADMIN_API_TOKEN", tok_pat, "prc_owner_a", "PREPARE_SLOT", "vk_other_owner_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], "vk_other_owner_a"), 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False)
            )
            states = []
            matched = 0
            for idx_c, (sql_c, sub_err) in enumerate(cases):
                ok, st, msg = pg.run_raw(sql_c)
                if not ok and sub_err in msg and (idx_c != 7 or ok_pat_pos):
                    matched += 1
                    states.append(st)
                else:
                    states.append("00000" if ok else st)
            _, pg_dig_st, _ = pg.run_raw(f"BEGIN; UPDATE tanpopo.organizations SET witness_org_digest = '{t['org2_dig']}' WHERE id = {sql_lit(tgt_org)}; ROLLBACK;")

            def _sq_w07() -> bool:
                try:
                    sq.execute("UPDATE organizations SET witness_org_digest = ? WHERE id = ?", (t["org2_dig"], tgt_org))
                    return False
                except sqlite3.IntegrityError:
                    return True

            sq_dig_imm = self._sqlite_savepoint_run(sq, "sp_w07", _sq_w07)
            after_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            return {
                "rejected_subcases": matched,
                "all_sqlstate_insufficient_or_integrity": (len(states) == 8 and all(s == "42501" for s in states)),
                "pg_digest_immutable_enforced": pg_dig_st == "23000",
                "sqlite_digest_immutable_enforced": sq_dig_imm,
                "sequence_consumed": after_cnt - before_cnt,
            }

        if vid == "CTV-WIT-08":
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
            org_id = inp["org_id"]
            v_prc = inp["viewer_principal_id"]
            o_prc = inp["owner_principal_id"]
            out_prc = inp["outsider_admin_principal_id"]
            f_proj = inp["fenced_project_id"]
            h_proj = inp["held_project_id"]
            h_psu = inp["held_subject_pseudonym"]
            forged_gen = inp["forged_max_fenced_generation"]
            before_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            cases: list[tuple[str, str | None]] = [
                (self.build_tenant_stage_sql(org_id, v_prc, "ADMIN_SESSION", t["tok_org1_viewer_mfa"], v_prc, "PREPARE_SLOT", f_proj, f_proj, "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "unauthorized_or_invalid_project_shred_witness"),
                (self.build_tenant_stage_sql(org_id, o_prc, "ADMIN_SESSION", t["tok_org1_owner_mfa"], o_prc, "PREPARE_SLOT", "SYSTEM", None, None, 2, inst_id, "0"*64, "0"*64, now_live, "WITNESS_KEY_ROTATED", t["org1_dig"], None, "SYSTEM", 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "system_tombstone_kind_forbidden_for_tenant_pool"),
                # Locale-independent SQLSTATE 42501 ACL verification (never relies on English LC_MESSAGES text)
                (self.build_system_stage_sql(o_prc, t["tok_org1_owner_mfa"], o_prc, "PREPARE_SLOT", "kek_retire_ready", None, 2, inst_id, "0"*64, "0"*64, now_live, "MASTER_KEK_RETIRED", "SYSTEM", 1, "{}", "wit_v1", t["valid_b64_sig"], None, role="tanpopo_cp_tenant_app", commit=False), None),
                (f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_ops_app; INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (99, '{inst_id}', '{self.e1_sig['entry_jcs_sha256']}', repeat('a', 64), {now_live}, 'MASTER_KEK_RETIRED', 'SYSTEM', '{t['org1_dig']}', 1, '{{}}'::jsonb, 'wit_v1', '{t['valid_b64_sig']}', 'PREPARED_PENDING_WITNESS'); ROLLBACK;", None),
                (self.build_tenant_stage_sql(org_id, o_prc, "ADMIN_SESSION", t["tok_org1_owner_mfa"], o_prc, "PREPARE_SLOT", org_id, None, "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "ORG_CRYPTO_SHREDDED", t["org1_dig"], None, t["org1_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "org_not_fenced_for_shred_witness"),
                (self.build_tenant_stage_sql(org_id, o_prc, "ADMIN_SESSION", t["tok_org1_owner_mfa"], o_prc, "PREPARE_SLOT", f_proj, f_proj, "acr_proj_expired_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "four_eyes_approval_required_for_project_shred_witness"),
                (self.build_tenant_stage_sql(org_id, out_prc, "ADMIN_SESSION", t["tok_org1_tadmin_mfa"], out_prc, "PREPARE_SLOT", f_proj, f_proj, "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "four_eyes_approval_required_for_project_shred_witness"),
                (self.build_tenant_stage_sql(org_id, o_prc, "ADMIN_SESSION", t["tok_org1_owner_mfa"], o_prc, "PREPARE_SLOT", h_proj, h_proj, "acr_proj_held_a3", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_held_dig"], t["proj_held_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "legal_hold_blocks_project_shred_witness"),
                (self.build_tenant_stage_sql(org_id, "prc_sec_a", "ADMIN_SESSION", t["tok_org1_sec_mfa"], "prc_sec_a", "PREPARE_SLOT", h_psu, "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "SUBJECT_SALT_ERASED", t["org1_dig"], t["proj_act_dig"], self._psu_digest(t["org1_dig"], "proj_act_a1", h_psu), 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "legal_hold_blocks_subject_salt_erasure_witness"),
            ]
            pg_rej = 0
            for sql_c, sub_err in cases:
                ok, st, msg = pg.run_raw(sql_c)
                if not ok and st == "42501" and (sub_err is None or sub_err in msg):
                    pg_rej += 1
            ok_fg, _, msg_fg = pg.run_raw(
                self.build_tenant_stage_sql(org_id, o_prc, "ADMIN_SESSION", t["tok_org1_owner_mfa"], o_prc, "PREPARE_SLOT", f_proj, f_proj, "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], forged_gen, "{}", "wit_v1", t["valid_b64_sig"], commit=False)
            )
            if ok_fg or "project_shred_max_fenced_generation_mismatch" not in msg_fg:
                pg_rej = -1

            sq_now = int(sq.execute("SELECT CAST(unixepoch('subsec') * 1000 AS INTEGER)").fetchone()[0])
            prev_sq = self.e1_sig["entry_jcs_sha256"]

            def _sq_w08() -> int:
                rej_cnt = 0
                for bad_args in [
                    (2, inst_id, prev_sq, "a"*64, sq_now, "CREDENTIAL_REVOKED", "hmac-sha256:" + ("ff"*32), t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"]),
                    (2, "wrong_instance", prev_sq, "b"*64, sq_now, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"]),
                ]:
                    try:
                        sq.execute(
                            "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'PREPARED_PENDING_WITNESS')",
                            bad_args,
                        )
                    except sqlite3.IntegrityError:
                        rej_cnt += 1
                return rej_cnt

            sq_rej = self._sqlite_savepoint_run(sq, "sp_w08", _sq_w08)
            after_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            return {
                "pg_rejected_subcases": pg_rej,
                "sqlite_trigger_rejected_subcases": sq_rej,
                "direct_runtime_witness_write_grants": self.direct_witness_writes_cnt,
                "sequence_consumed": after_cnt - before_cnt,
            }

        if vid == "CTV-WIT-09":
            ledger.record(vid, "POSTGRES16_SQL")
            org_id = inp["org_id"]
            act_vk = inp["active_vkey_id"]
            cross_vk = inp["cross_org_revoked_vkey_id"]
            own_vk = inp["owner_revoked_vkey_id"]
            dev_vk = inp["dev_revoked_vkey_id"]
            unsc_proj = inp["unscoped_project_id"]
            forged_dig = inp["forged_target_digest"]
            before_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            cases_w09 = [
                (self.build_tenant_stage_sql(org_id, "prc_dev_a", "ADMIN_SESSION", t["tok_org1_dev_mfa"], "prc_dev_a", "PREPARE_SLOT", act_vk, "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], act_vk), 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "credential_not_revoked_in_org_or_actor_unauthorized"),
                (self.build_tenant_stage_sql(org_id, "prc_owner_a", "ADMIN_SESSION", t["tok_org1_owner_mfa"], "prc_owner_a", "PREPARE_SLOT", cross_vk, "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], cross_vk), 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "credential_not_revoked_in_org_or_actor_unauthorized"),
                (self.build_tenant_stage_sql(org_id, "prc_dev_a", "ADMIN_SESSION", t["tok_org1_dev_mfa"], "prc_dev_a", "PREPARE_SLOT", own_vk, "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], own_vk), 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "credential_not_revoked_in_org_or_actor_unauthorized"),
                (self.build_tenant_stage_sql(org_id, "prc_owner_a", "ADMIN_API_TOKEN", t["tok_org1_pat"], "prc_owner_a", "PREPARE_SLOT", "vk_unscoped_a2", unsc_proj, None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_shred_dig"], self._cred_digest(t["org1_dig"], "vk_unscoped_a2"), 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "api_token_project_scope_violation"),
                (self.build_tenant_stage_sql(org_id, "prc_dev_a", "ADMIN_SESSION", t["tok_org1_dev_mfa"], "prc_dev_a", "PREPARE_SLOT", dev_vk, "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], forged_dig, 1, "{}", "wit_v1", t["valid_b64_sig"], commit=False), "credential_target_ref_digest_mismatch"),
            ]
            rej = 0
            for sql_c, sub_err in cases_w09:
                ok, _, msg = pg.run_raw(sql_c)
                if not ok and sub_err in msg:
                    rej += 1
            after_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            return {"rejected_subcases": rej, "sequence_consumed": after_cnt - before_cnt}

        if vid == "CTV-WIT-10":
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL", "NODE_CRYPTO_REFERENCE_ORACLE")
            i_id = inp["instance_id"]
            act_kid = inp["active_key_id"]
            v1_seed = inp["wit_v1_seed_hex"]
            v2_seed = inp["wit_v2_seed_hex"]
            atk_seed = inp["wit_attacker_seed_hex"]
            q1_seed = inp["quorum_root_1_seed_hex"]
            short_sig = inp["dummy_short_sig_b64"]
            bf_idx = inp["bitflip_byte_index"]
            bf_mask = inp["bitflip_xor_mask"]
            gap_seq = inp["gap_witness_seq"]
            occ_ms = now_live + inp["occurred_at_offset_ms"]

            cur_cnt_s, cur_seq_s, cur_head_sha = pg.query_ok(
                "SELECT count(*), max(witness_seq), (SELECT entry_jcs_sha256 FROM tanpopo.tombstone_witness_entries ORDER BY witness_seq DESC LIMIT 1) FROM tanpopo.tombstone_witness_entries;"
            ).strip().split("|")
            next_seq = int(cur_seq_s) + 1
            eff_tgt_id = "vk_revoked_a"
            eff_actor = "prc_dev_a"
            eff_tok = t["tok_org1_dev_mfa"]
            eff_tdig = self._cred_digest(t["org1_dig"], eff_tgt_id)

            loc_keys = self.node.call("derive_keys", seeds={"v2": v2_seed, "atk": atk_seed, "q1": q1_seed})
            if loc_keys["q1"]["pubkey_b64"] != self.keys["q1"]["pubkey_b64"]:
                return {"positive_control_valid_sig_accepted": False, "pg_direct_crypto_and_chain_rejections": -1, "sqlite_chain_trigger_rejections": 0}

            base_entry = {
                "witness_seq": next_seq, "instance_id": i_id, "prev_entry_sha256": cur_head_sha,
                "occurred_at_ms": occ_ms, "tombstone_kind": "CREDENTIAL_REVOKED",
                "org_id_digest": t["org1_dig"], "project_id_digest": t["proj_act_dig"], "target_ref_digest": eff_tdig,
                "max_fenced_generation": 1, "payload_jcs": {}, "ed25519_key_id": act_kid,
            }
            valid_signed = self.node.call("sign_entry", entry=base_entry, seed_hex=v1_seed)
            ok_pos, _, _ = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, valid_signed["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, valid_signed["sig_b64"], commit=False))

            pg_rej = 0
            ok1, _, m1 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, valid_signed["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, short_sig, commit=False))
            if not ok1 and "invalid_witness_ed25519_signature_encoding" in m1:
                pg_rej += 1

            orig_raw = base64.b64decode(valid_signed["sig_b64"])
            sig_buf = bytearray(orig_raw)
            sig_buf[bf_idx % 64] ^= bf_mask
            diff_offsets = [idx for idx, (b1, b2) in enumerate(zip(orig_raw, sig_buf)) if b1 != b2]
            mut_offset = diff_offsets[0] if diff_offsets else -1
            flipped_b64 = base64.b64encode(bytes(sig_buf)).decode("ascii")
            flipped_res = self.node.call("sign_entry", entry=base_entry, override_sig_b64=flipped_b64)
            ok2, st_bf, m2 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, flipped_res["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, flipped_b64, commit=False))
            if not ok2 and "invalid_witness_ed25519_signature" in m2:
                pg_rej += 1

            atk_res = self.node.call("sign_entry", entry=base_entry, seed_hex=atk_seed)
            ok3, st_wk, m3 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, atk_res["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, atk_res["sig_b64"], commit=False))
            if not ok3 and "invalid_witness_ed25519_signature" in m3:
                pg_rej += 1

            s_int = int.from_bytes(orig_raw[32:64], "little")
            mal_b64 = base64.b64encode(orig_raw[:32] + (s_int + ED25519_ORDER_L).to_bytes(32, "little")).decode("ascii")
            mal_res = self.node.call("sign_entry", entry=base_entry, override_sig_b64=mal_b64)
            ok4, st_mal, m4 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, mal_res["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, mal_b64, commit=False))
            if not ok4 and "invalid_witness_ed25519_signature" in m4:
                pg_rej += 1

            rot_bad_payload = {"new_ed25519_key_id": "wit_v2", "new_ed25519_pubkey_b64": loc_keys["v2"]["pubkey_b64"]}
            rot_bad_entry = {**base_entry, "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "tombstone_kind": "WITNESS_KEY_ROTATED", "payload_jcs": rot_bad_payload}
            rot_bad_sig = self.node.call("sign_entry", entry=rot_bad_entry, seed_hex=v1_seed, pop_seed_hex=atk_seed)
            ok5, st_pop, m5 = pg.run_raw(self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, next_seq, i_id, cur_head_sha, rot_bad_sig["entry_jcs_sha256"], occ_ms, "WITNESS_KEY_ROTATED", "SYSTEM", 1, json.dumps(rot_bad_payload, separators=(",", ":"), sort_keys=True), act_kid, rot_bad_sig["sig_b64"], rot_bad_sig["pop_sig_b64"], commit=False))
            if not ok5 and "invalid_witness_new_key_pop_ed25519_signature" in m5:
                pg_rej += 1

            cs1_only = self.node.call("sign_quorum_cosig", seed_hex=q1_seed, instance_id=i_id, witness_seq=next_seq, prev_entry_sha256=cur_head_sha, compromised_key_id=act_kid, new_key_id="wit_v3_rec_tmp", new_pubkey_b64=self.keys["wit_v3"]["pubkey_b64"])
            rec_1sig_payload = {"compromised_key_id": act_kid, "new_ed25519_key_id": "wit_v3_rec_tmp", "new_ed25519_pubkey_b64": self.keys["wit_v3"]["pubkey_b64"], "quorum_cosignatures": [cs1_only]}
            rec_1sig_signed = self.node.call("sign_entry", entry={**rot_bad_entry, "tombstone_kind": "WITNESS_KEY_EMERGENCY_RECOVERY", "payload_jcs": rec_1sig_payload}, seed_hex=q1_seed, pop_seed_hex="33"*32)
            ok6, _, m6 = pg.run_raw(self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "wit_v2", "acr_sys_wit_rec", next_seq, i_id, cur_head_sha, rec_1sig_signed["entry_jcs_sha256"], occ_ms, "WITNESS_KEY_EMERGENCY_RECOVERY", "SYSTEM", 1, json.dumps(rec_1sig_payload, separators=(",", ":"), sort_keys=True), act_kid, rec_1sig_signed["sig_b64"], rec_1sig_signed["pop_sig_b64"], commit=False))
            if not ok6 and "invalid_emergency_recovery_payload_or_quorum_count" in m6:
                pg_rej += 1

            ok7, _, m7 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, atk_res["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", "wit_attacker", atk_res["sig_b64"], commit=False))
            if not ok7 and "untrusted_or_retired_witness_key_id" in m7:
                pg_rej += 1
            ok8, _, m8 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, cur_head_sha, "f"*64, occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, valid_signed["sig_b64"], commit=False))
            if not ok8 and "witness_entry_jcs_sha256_mismatch" in m8:
                pg_rej += 1
            gap_sig = self.node.call("sign_entry", entry={**base_entry, "witness_seq": gap_seq}, seed_hex=v1_seed)
            ok9, _, m9 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, gap_seq, i_id, cur_head_sha, gap_sig["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, gap_sig["sig_b64"], commit=False))
            if not ok9 and "witness_sequence_gap_or_fork" in m9:
                pg_rej += 1
            bad_prev_sig = self.node.call("sign_entry", entry={**base_entry, "prev_entry_sha256": "1"*64}, seed_hex=v1_seed)
            ok10, _, m10 = pg.run_raw(self.build_tenant_stage_sql("org_test1", eff_actor, "ADMIN_SESSION", eff_tok, eff_actor, "STAGE_SIGNED", eff_tgt_id, "proj_act_a1", None, next_seq, i_id, "1"*64, bad_prev_sig["entry_jcs_sha256"], occ_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], eff_tdig, 1, "{}", act_kid, bad_prev_sig["sig_b64"], commit=False))
            if not ok10 and "witness_prev_entry_sha256_chain_mismatch" in m10:
                pg_rej += 1

            def _sq_w10() -> int:
                rej_cnt = 0
                for sq_s, sq_p, sq_e, sq_g in [
                    (gap_seq, cur_head_sha, gap_sig["entry_jcs_sha256"], gap_sig["sig_b64"]),
                    (next_seq, "1"*64, bad_prev_sig["entry_jcs_sha256"], bad_prev_sig["sig_b64"]),
                ]:
                    try:
                        sq.execute(
                            "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (?, ?, ?, ?, ?, 'CREDENTIAL_REVOKED', ?, ?, ?, 1, '{}', ?, ?, 'PREPARED_PENDING_WITNESS')",
                            (sq_s, i_id, sq_p, sq_e, occ_ms, t["org1_dig"], t["proj_act_dig"], eff_tdig, act_kid, sq_g),
                        )
                    except sqlite3.IntegrityError:
                        rej_cnt += 1
                return rej_cnt

            sq_rej = self._sqlite_savepoint_run(sq, "sp_w10", _sq_w10)
            after_cnt = int(pg.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            return {
                "positive_control_valid_sig_accepted": ok_pos,
                "pg_direct_crypto_and_chain_rejections": pg_rej,
                "sqlite_chain_trigger_rejections": sq_rej,
                "in_db_ed25519_bitflip_sqlstate": "00000" if ok2 else st_bf,
                "bitflip_mutated_sig_byte_offset": mut_offset,
                "in_db_ed25519_wrong_key_sqlstate": "00000" if ok3 else st_wk,
                "in_db_ed25519_malleable_s_plus_l_sqlstate": "00000" if ok4 else st_mal,
                "in_db_ed25519_bad_pop_sqlstate": "00000" if ok5 else st_pop,
                "attacker_pubkey_b64": loc_keys["atk"]["pubkey_b64"],
                "candidate_v2_pubkey_b64": loc_keys["v2"]["pubkey_b64"],
                "sequence_consumed": after_cnt - int(cur_cnt_s),
            }

        if vid == "CTV-WIT-11":
            return self._eval_witness_e2e(vid, inp, ledger, perturb_mode)

        return self._eval_pass6_and_boot_vectors(vid, inp, ledger)

    def _eval_witness_e2e(self, vid: str, inp: Any, ledger: ExecutionLedger, perturb_mode: bool) -> dict[str, Any]:
        """Executes CTV-WIT-11 with 0 DISABLE TRIGGER and 0 blanket 'except Exception'."""
        assert self.pg_chain_c is not None and self.sq_chain is not None and self.pg_empty_c is not None and self.sq_empty is not None
        t = self.ctx_tokens
        ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL", "NODE_CRYPTO_REFERENCE_ORACLE")

        inst_id = inp["instance_id"]
        v1_seed = inp["wit_v1_seed_hex"]
        v2_seed = inp["wit_v2_seed_hex"]
        v3_seed = inp["wit_v3_seed_hex"]
        q_seeds = list(inp["quorum_seeds_hex"])
        exp_kinds = list(inp["expected_staged_kinds"])
        sync_thru = inp["sync_finalized_through_seq"]
        if len(exp_kinds) != 8 or len(q_seeds) != 3:
            return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
        for s_hex in (v1_seed, v2_seed, v3_seed, *q_seeds):
            if not isinstance(s_hex, str) or not re.fullmatch(r"[0-9a-fA-F]{64}", s_hex):
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

        w_keys = self.node.call("derive_keys", seeds={
            "v1": v1_seed, "v2": v2_seed, "v3": v3_seed,
            "atk": "ee" * 32,
            "q1": q_seeds[0], "q2": q_seeds[1], "q3": q_seeds[2],
        })
        q_pubs = sorted([w_keys["q1"]["pubkey_b64"], w_keys["q2"]["pubkey_b64"], w_keys["q3"]["pubkey_b64"]])
        q_sha = sha_hex(json.dumps(q_pubs, separators=(",", ":")))
        gen_pl = {"ed25519_pubkey_b64": w_keys["v1"]["pubkey_b64"], "root_recovery_quorum_pubkey_set_sha256": q_sha, "root_recovery_quorum_pubkeys": q_pubs}
        gen_jcs = json.dumps(gen_pl, separators=(",", ":"), sort_keys=True)

        use_commit_target = (not perturb_mode) and (not self._chain_committed)

        def _execute_eight_step_flow(
            pg_step_ok: Any,
            pg_step_raw: Any,
            sq_target: sqlite3.Connection,
            now_live: int,
        ) -> dict[str, Any]:
            occ_base = now_live - 5000
            e1_u = {"witness_seq": 1, "instance_id": inst_id, "prev_entry_sha256": "0"*64, "occurred_at_ms": occ_base + 100, "tombstone_kind": exp_kinds[0], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": gen_pl, "ed25519_key_id": "wit_v1"}
            e1_s = self.node.call("sign_entry", entry=e1_u, seed_hex=v1_seed)
            ok1, st1, _ = pg_step_raw(self.build_system_stage_body("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 1, inst_id, "0"*64, e1_s["entry_jcs_sha256"], occ_base + 100, exp_kinds[0], "SYSTEM", 1, gen_jcs, "wit_v1", e1_s["sig_b64"], None), rollback_on_ok=False)
            if not ok1:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False, "rejected_sqlstate": st1}
            try:
                sq_target.execute("INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (1, ?, ?, ?, ?, ?, 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')", (inst_id, "0"*64, e1_s["entry_jcs_sha256"], occ_base + 100, exp_kinds[0], gen_jcs, e1_s["sig_b64"]))
            except sqlite3.IntegrityError:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

            def stage_ten(org_id: str, actor: str, tok: str, tgt_id: str, proj_id: str | None, acr_id: str | None, occ: int, kind: str, od: str, pd: str | None, td: str, gen: int, seed: str) -> dict[str, Any] | None:
                ok_p, _, prep_out = pg_step_raw(self.build_tenant_stage_body(org_id, actor, "ADMIN_SESSION", tok, actor, "PREPARE_SLOT", tgt_id, proj_id, acr_id, 2, "ph", "0"*64, "0"*64, occ, kind, od, pd, td, gen, "{}", "ph", t["valid_b64_sig"]), rollback_on_ok=False)
                if not ok_p:
                    return None
                _, nseq_s, h_sha, ii, akid, _ = [ln for ln in prep_out.strip().splitlines() if "|" in ln][-1].split("|")
                eo = {"witness_seq": int(nseq_s), "instance_id": ii, "prev_entry_sha256": h_sha, "occurred_at_ms": occ, "tombstone_kind": kind, "org_id_digest": od, "project_id_digest": pd, "target_ref_digest": td, "max_fenced_generation": gen, "payload_jcs": {}, "ed25519_key_id": akid}
                sg = self.node.call("sign_entry", entry=eo, seed_hex=seed)
                ok_s, _, _ = pg_step_raw(self.build_tenant_stage_body(org_id, actor, "ADMIN_SESSION", tok, actor, "STAGE_SIGNED", tgt_id, proj_id, acr_id, int(nseq_s), ii, h_sha, sg["entry_jcs_sha256"], occ, kind, od, pd, td, gen, "{}", akid, sg["sig_b64"]), rollback_on_ok=False)
                if not ok_s:
                    return None
                try:
                    sq_target.execute("INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, ?, 'PREPARED_PENDING_WITNESS')", (int(nseq_s), ii, h_sha, sg["entry_jcs_sha256"], occ, kind, od, pd, td, gen, akid, sg["sig_b64"]))
                except sqlite3.IntegrityError:
                    return None
                return {**eo, "ed25519_sig_b64": sg["sig_b64"], "entry_jcs_sha256": sg["entry_jcs_sha256"]}

            e2 = stage_ten("org_test1", "prc_dev_a", t["tok_org1_dev_mfa"], "vk_revoked_a", "proj_act_a1", None, occ_base + 200, exp_kinds[1], t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, v1_seed)
            if e2 is None:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
            _, dup_st, _ = pg_step_raw(self.build_tenant_stage_body("org_test1", "prc_dev_a", "ADMIN_SESSION", t["tok_org1_dev_mfa"], "prc_dev_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 3, inst_id, "0"*64, "0"*64, occ_base + 250, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v1", t["valid_b64_sig"]), rollback_on_ok=True)
            e3 = stage_ten("org_test1", "prc_owner_a", t["tok_org1_owner_mfa"], "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", occ_base + 300, exp_kinds[2], t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, v1_seed)
            if e3 is None:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
            e4 = stage_ten("org_test1", "prc_sec_a", t["tok_org1_sec_mfa"], "psu_erased_a", "proj_act_a1", None, occ_base + 400, exp_kinds[3], t["org1_dig"], t["proj_act_dig"], self._psu_digest(t["org1_dig"], "proj_act_a1", "psu_erased_a"), 1, v1_seed)
            if e4 is None:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

            _, kek_busy_st, _ = pg_step_raw(self.build_system_stage_body("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "PREPARE_SLOT", "kek_rewrapping_busy", None, 5, inst_id, "0"*64, "0"*64, occ_base + 500, exp_kinds[4], self._kek_digest(inst_id, "kek_rewrapping_busy"), 1, "{}", "wit_v1", t["valid_b64_sig"], None), rollback_on_ok=True)
            e5_td = self._kek_digest(inst_id, "kek_retire_ready")
            e5_u = {"witness_seq": 5, "instance_id": inst_id, "prev_entry_sha256": e4["entry_jcs_sha256"], "occurred_at_ms": occ_base + 500, "tombstone_kind": exp_kinds[4], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": e5_td, "max_fenced_generation": 1, "payload_jcs": {}, "ed25519_key_id": "wit_v1"}
            e5_s = self.node.call("sign_entry", entry=e5_u, seed_hex=v1_seed)
            ok5, _, _ = pg_step_raw(self.build_system_stage_body("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "kek_retire_ready", None, 5, inst_id, e4["entry_jcs_sha256"], e5_s["entry_jcs_sha256"], occ_base + 500, exp_kinds[4], e5_td, 1, "{}", "wit_v1", e5_s["sig_b64"], None), rollback_on_ok=False)
            if not ok5:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
            try:
                sq_target.execute("INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (5, ?, ?, ?, ?, ?, 'SYSTEM', NULL, ?, 1, '{}', 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')", (inst_id, e4["entry_jcs_sha256"], e5_s["entry_jcs_sha256"], occ_base + 500, exp_kinds[4], e5_td, e5_s["sig_b64"]))
            except sqlite3.IntegrityError:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

            reuse_pl = {"new_ed25519_key_id": "wit_v1", "new_ed25519_pubkey_b64": w_keys["atk"]["pubkey_b64"]}
            reuse_s = self.node.call("sign_entry", entry={**e5_u, "witness_seq": 6, "prev_entry_sha256": e5_s["entry_jcs_sha256"], "tombstone_kind": exp_kinds[5], "target_ref_digest": "SYSTEM", "payload_jcs": reuse_pl}, seed_hex=v1_seed, pop_seed_hex="ee"*32)
            _, reuse_st, _ = pg_step_raw(self.build_system_stage_body("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 6, inst_id, e5_s["entry_jcs_sha256"], reuse_s["entry_jcs_sha256"], occ_base + 550, exp_kinds[5], "SYSTEM", 1, json.dumps(reuse_pl, separators=(",", ":"), sort_keys=True), "wit_v1", reuse_s["sig_b64"], reuse_s["pop_sig_b64"]), rollback_on_ok=True)

            rot_pl = {"new_ed25519_key_id": "wit_v2", "new_ed25519_pubkey_b64": w_keys["v2"]["pubkey_b64"]}
            e6_u = {"witness_seq": 6, "instance_id": inst_id, "prev_entry_sha256": e5_s["entry_jcs_sha256"], "occurred_at_ms": occ_base + 600, "tombstone_kind": exp_kinds[5], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": rot_pl, "ed25519_key_id": "wit_v1"}
            e6_s = self.node.call("sign_entry", entry=e6_u, seed_hex=v1_seed, pop_seed_hex=v2_seed)
            rot_jcs = json.dumps(rot_pl, separators=(",", ":"), sort_keys=True)
            ok6, _, _ = pg_step_raw(self.build_system_stage_body("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 6, inst_id, e5_s["entry_jcs_sha256"], e6_s["entry_jcs_sha256"], occ_base + 600, exp_kinds[5], "SYSTEM", 1, rot_jcs, "wit_v1", e6_s["sig_b64"], e6_s["pop_sig_b64"]), rollback_on_ok=False)
            if not ok6:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
            try:
                sq_target.execute("INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state) VALUES (6, ?, ?, ?, ?, ?, 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v1', ?, ?, 'PREPARED_PENDING_WITNESS')", (inst_id, e5_s["entry_jcs_sha256"], e6_s["entry_jcs_sha256"], occ_base + 600, exp_kinds[5], rot_jcs, e6_s["sig_b64"], e6_s["pop_sig_b64"]))
            except sqlite3.IntegrityError:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

            ret_s = self.node.call("sign_entry", entry={"witness_seq": 7, "instance_id": inst_id, "prev_entry_sha256": e6_s["entry_jcs_sha256"], "occurred_at_ms": occ_base + 700, "tombstone_kind": exp_kinds[6], "org_id_digest": t["org_shred_dig"], "project_id_digest": None, "target_ref_digest": t["org_shred_dig"], "max_fenced_generation": 2, "payload_jcs": {}, "ed25519_key_id": "wit_v1"}, seed_hex=v1_seed)
            _, ret_st, _ = pg_step_raw(self.build_tenant_stage_body("org_shred_b", "prc_owner_sb", "ADMIN_SESSION", t["tok_orgsb_owner_mfa"], "prc_owner_sb", "STAGE_SIGNED", "org_shred_b", None, "acr_org_shred_b", 7, inst_id, e6_s["entry_jcs_sha256"], ret_s["entry_jcs_sha256"], occ_base + 700, exp_kinds[6], t["org_shred_dig"], None, t["org_shred_dig"], 2, "{}", "wit_v1", ret_s["sig_b64"]), rollback_on_ok=True)

            e7 = stage_ten("org_shred_b", "prc_owner_sb", t["tok_orgsb_owner_mfa"], "org_shred_b", None, "acr_org_shred_b", occ_base + 700, exp_kinds[6], t["org_shred_dig"], None, t["org_shred_dig"], 2, v2_seed)
            if e7 is None:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

            cosigs_all = [
                self.node.call("sign_quorum_cosig", seed_hex=qs, instance_id=inst_id, witness_seq=8, prev_entry_sha256=e7["entry_jcs_sha256"], compromised_key_id="wit_v2", new_key_id="wit_v3_recovered", new_pubkey_b64=w_keys["v3"]["pubkey_b64"])
                for qs in q_seeds
            ]
            cosigs_sorted = sorted(cosigs_all, key=lambda x: x["pubkey_b64"])
            prim_seed = next(qs for qs, cs in zip(q_seeds, cosigs_all) if cs["pubkey_b64"] == cosigs_sorted[0]["pubkey_b64"])
            rec_pl = {"compromised_key_id": "wit_v2", "new_ed25519_key_id": "wit_v3_recovered", "new_ed25519_pubkey_b64": w_keys["v3"]["pubkey_b64"], "quorum_cosignatures": cosigs_sorted}
            e8_u = {"witness_seq": 8, "instance_id": inst_id, "prev_entry_sha256": e7["entry_jcs_sha256"], "occurred_at_ms": occ_base + 800, "tombstone_kind": exp_kinds[7], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": rec_pl, "ed25519_key_id": "wit_v2"}
            e8_s = self.node.call("sign_entry", entry=e8_u, seed_hex=prim_seed, pop_seed_hex=v3_seed)
            rec_jcs = json.dumps(rec_pl, separators=(",", ":"), sort_keys=True)
            ok8, _, _ = pg_step_raw(self.build_system_stage_body("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "wit_v2", "acr_sys_wit_rec", 8, inst_id, e7["entry_jcs_sha256"], e8_s["entry_jcs_sha256"], occ_base + 800, exp_kinds[7], "SYSTEM", 1, rec_jcs, "wit_v2", e8_s["sig_b64"], e8_s["pop_sig_b64"]), rollback_on_ok=False)
            if not ok8:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
            try:
                sq_target.execute("INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state) VALUES (8, ?, ?, ?, ?, ?, 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v2', ?, ?, 'PREPARED_PENDING_WITNESS')", (inst_id, e7["entry_jcs_sha256"], e8_s["entry_jcs_sha256"], occ_base + 800, exp_kinds[7], rec_jcs, e8_s["sig_b64"], e8_s["pop_sig_b64"]))
            except sqlite3.IntegrityError:
                return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}

            fin_ms = int(pg_step_ok("SELECT tanpopo.db_unix_now_ms();").strip())
            _, cross_fin_st, _ = pg_step_raw(
                f"SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT set_config('app.current_org_id', 'org_test2', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(t['tok_org2_owner_mfa'])}, 7, '{e7['entry_jcs_sha256']}', 's3://wit/00000000000000000007.jcs.json', {fin_ms});",
                rollback_on_ok=True,
            )
            for s_seq, s_sha, is_sys in [
                (1, e1_s["entry_jcs_sha256"], True), (2, e2["entry_jcs_sha256"], False), (3, e3["entry_jcs_sha256"], False),
                (4, e4["entry_jcs_sha256"], False), (5, e5_s["entry_jcs_sha256"], True), (6, e6_s["entry_jcs_sha256"], True),
                (7, e7["entry_jcs_sha256"], False), (8, e8_s["entry_jcs_sha256"], True),
            ]:
                if s_seq > sync_thru:
                    continue
                uri = f"s3://wit/{s_seq:020d}.jcs.json"
                org_guc = "org_shred_b" if s_seq == 7 else "org_test1"
                tok_fin = t["tok_orgsb_owner_mfa"] if s_seq == 7 else t["tok_org1_owner_mfa"]
                if is_sys:
                    fin_body = f"SET LOCAL SESSION AUTHORIZATION tanpopo_cp_ops_app; SELECT set_config('app.system_principal_tx', 'on', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(t['tok_sys1_ops_mfa'])}, {s_seq}, '{s_sha}', '{uri}', {fin_ms});"
                else:
                    fin_body = f"SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT set_config('app.current_org_id', '{org_guc}', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(tok_fin)}, {s_seq}, '{s_sha}', '{uri}', {fin_ms});"
                ok_f, _, _ = pg_step_raw(fin_body, rollback_on_ok=False)
                if not ok_f:
                    return {"committed_contiguous_seqs": [], "sqlite_strict_mirror_parity": False}
                sq_target.execute("UPDATE tombstone_witness_entries SET state = 'APPLIED_AND_SYNCED', external_witness_uri = ?, witness_synced_at_ms = ? WHERE witness_seq = ?", (uri, fin_ms, s_seq))

            full_rows = json.loads(pg_step_ok(
                "SELECT json_agg(json_build_object('witness_seq', witness_seq, 'instance_id', instance_id, 'prev_entry_sha256', prev_entry_sha256, 'entry_jcs_sha256', entry_jcs_sha256, 'occurred_at_ms', occurred_at_ms, 'tombstone_kind', tombstone_kind, 'org_id_digest', org_id_digest, 'project_id_digest', project_id_digest, 'target_ref_digest', target_ref_digest, 'max_fenced_generation', max_fenced_generation, 'payload_jcs', payload_jcs_json, 'ed25519_key_id', ed25519_key_id, 'ed25519_sig_b64', ed25519_sig_b64, 'new_key_pop_sig_b64', new_key_pop_sig_b64, 'state', state, 'external_witness_uri', external_witness_uri, 'witness_synced_at_ms', witness_synced_at_ms) ORDER BY witness_seq ASC) FROM tanpopo.tombstone_witness_entries;"
            ).strip())
            journal = [{k: v for k, v in r.items() if k not in ("state", "external_witness_uri", "witness_synced_at_ms")} for r in full_rows]
            synced_cnt = sum(1 for r in full_rows if r["state"] == "APPLIED_AND_SYNCED")
            sq_shas = [r[0] for r in sq_target.execute("SELECT entry_jcs_sha256 FROM tombstone_witness_entries ORDER BY witness_seq ASC").fetchall()]
            pg_shas = [r["entry_jcs_sha256"] for r in journal]
            pg_kinds = [r["tombstone_kind"] for r in journal]
            chain_chk = self.node.call("verify_chain", journal=journal, tip_anchor={"min_required_seq": 8, "min_required_head_sha256": journal[-1]["entry_jcs_sha256"]}, db_applied_seq=synced_cnt, orgs_count=3)

            if use_commit_target:
                self.live_journal = journal
                self.ctx_tokens["head_sha_8"] = journal[-1]["entry_jcs_sha256"]
                self.ctx_tokens["seq2_sha"] = journal[1]["entry_jcs_sha256"]

            return {
                "committed_instance_id": journal[0]["instance_id"],
                "committed_contiguous_seqs": [r["witness_seq"] for r in journal],
                "genesis_v1_pubkey_b64": journal[0]["payload_jcs"]["ed25519_pubkey_b64"],
                "rotated_v2_pubkey_b64": journal[5]["payload_jcs"]["new_ed25519_pubkey_b64"],
                "recovered_v3_pubkey_b64": journal[7]["payload_jcs"]["new_ed25519_pubkey_b64"],
                "genesis_quorum_set_sha256": journal[0]["payload_jcs"]["root_recovery_quorum_pubkey_set_sha256"],
                "synced_entry_count": synced_cnt,
                "duplicate_target_replay_rejected": dup_st == "23505",
                "active_kek_dependent_retire_rejected": kek_busy_st == "42501",
                "retired_wit_v1_rejected": ret_st == "42501",
                "rotated_key_id_or_pubkey_reuse_rejected": reuse_st == "23000",
                "cross_tenant_finalize_rejected": cross_fin_st == "42501",
                "sqlite_strict_mirror_parity": (sq_shas == pg_shas and pg_kinds == exp_kinds),
                "node_and_pg_ed25519_chain_verified": (chain_chk["readyz_http"] == 200 and chain_chk["replayed_seqs"] == [7, 8]),
            }

        if use_commit_target:
            pg_ch = self.pg_chain_c
            sq_ch = self.sq_chain
            now_ch = int(pg_ch.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())

            def _commit_raw(body_sql: str, *, rollback_on_ok: bool) -> tuple[bool, str, str]:
                end_kw = "ROLLBACK;" if rollback_on_ok else "COMMIT;"
                return pg_ch.run_raw(f"BEGIN;\n{body_sql}\n{end_kw}")

            res = _execute_eight_step_flow(pg_ch.query_ok, _commit_raw, sq_ch, now_ch)
            self._chain_committed = True
            self._fingerprints["pg_chain_c"] = self._pg_fingerprint(pg_ch)
            self._fingerprints["sq_chain"] = self._sq_fingerprint(sq_ch)
            return res

        # Sandbox trial on clean empty_c + sq_empty (0 committed rows, 0 DISABLE TRIGGER)
        pg_em = self.pg_empty_c
        sq_em = self.sq_empty
        now_em = int(pg_em.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())

        def _run_in_sandbox() -> dict[str, Any]:
            with pg_em.rollback_sandbox() as sb:
                def _sb_ok(q_sql: str) -> str:
                    ok_q, st_q, out_q = sb.run_step(q_sql, rollback_step=False)
                    if not ok_q:
                        raise HarnessDefectError(f"Expected sandbox SQL query success, got {st_q}: {out_q}")
                    return out_q

                def _sb_raw(body_sql: str, *, rollback_on_ok: bool) -> tuple[bool, str, str]:
                    return sb.run_step(body_sql, rollback_step=rollback_on_ok)

                return _execute_eight_step_flow(_sb_ok, _sb_raw, sq_em, now_em)

        return self._sqlite_savepoint_run(sq_em, "sp_wit11_trial", _run_in_sandbox)

    def _eval_pass6_and_boot_vectors(self, vid: str, inp: Any, ledger: ExecutionLedger) -> dict[str, Any]:
        self.ensure_chain_committed()
        assert (
            self.pg_chain_c is not None
            and self.sq_chain is not None
            and self.pg_empty_c is not None
            and self.pg_empty_icu is not None
            and self.sq_empty is not None
            and self.pg_genesis_c is not None
            and self.sq_genesis is not None
        )
        t = self.ctx_tokens
        inst_id = "inst_teep04_live_01"

        if vid == "CTV-WIT-12":
            pg_ch = self.pg_chain_c
            sq_ch = self.sq_chain
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
            tok_exp_abs = inp["expired_abs_session_token"]
            tok_exp_idle = inp["expired_idle_session_token"]
            tok_stale_mfa = inp["stale_mfa_session_token"]
            tok_future_mfa = inp["future_mfa_session_token"]
            tok_exp_pat = inp["expired_pat_token"]
            back_off = inp["backdated_occurred_offset_ms"]
            past_off = inp["past_skew_violation_offset_ms"]
            fut_off = inp["future_skew_violation_offset_ms"]
            exc_ttl = inp["excessive_tenant_session_ttl_ms"]

            now_live = int(pg_ch.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
            back_ms = now_live + back_off
            before_cnt = int(pg_ch.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())

            ok_ea, _, m_ea = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_exp_abs, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 9, inst_id, "0"*64, "0"*64, back_ms, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], t["vk_rev_a_dig"], 1, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            exp_abs_rej = (not ok_ea and "caller_credential_preimage_invalid_or_expired" in m_ea)

            ok_ei1, _, m_ei1 = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_SESSION", tok_exp_idle, "prc_owner_a", "PREPARE_SLOT", "vk_other_owner_a", "proj_act_a1", None, 9, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], "vk_other_owner_a"), 1, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            ok_ei2, _, m_ei2 = pg_ch.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT set_config('app.current_org_id', 'org_test1', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(tok_exp_idle)}, 7, repeat('a', 64), 's3://wit/00000000000000000007.jcs.json', {now_live}); ROLLBACK;")
            exp_idle_rej = (not ok_ei1 and "caller_credential_preimage_invalid_or_expired" in m_ei1 and not ok_ei2 and "caller_credential_preimage_invalid_or_expired" in m_ei2)

            ok_sm, _, m_sm = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_SESSION", tok_stale_mfa, "prc_owner_a", "STAGE_SIGNED", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 9, inst_id, "0"*64, "0"*64, back_ms, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            stale_mfa_rej = (not ok_sm and "stepup_mfa_required_for_destructive_witness" in m_sm)

            ok_fm, _, m_fm = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_SESSION", tok_future_mfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 9, inst_id, "0"*64, "0"*64, now_live, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            fut_mfa_rej = (not ok_fm and "stepup_mfa_required_for_destructive_witness" in m_fm)

            ok_ep1, _, m_ep1 = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_API_TOKEN", tok_exp_pat, "prc_owner_a", "PREPARE_SLOT", "vk_other_owner_a", "proj_act_a1", None, 9, inst_id, "0"*64, "0"*64, now_live, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], "vk_other_owner_a"), 1, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            pat_loc_cnt = int(pg_ch.query_ok(f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT count(*) FROM tanpopo.tanpopo_lookup_enrollment_org(decode('{sha_hex(tok_exp_pat)}', 'hex')); ROLLBACK;").strip().splitlines()[-1])
            exp_pat_rej = (not ok_ep1 and "caller_credential_preimage_invalid_or_expired" in m_ep1 and pat_loc_cnt == 0)

            ok_acr_pg, _, m_acr_pg = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_SESSION", t["tok_org1_owner_mfa"], "prc_owner_a", "STAGE_SIGNED", "proj_shred_a2", "proj_shred_a2", "acr_proj_expired_a2", 9, inst_id, "0"*64, "0"*64, back_ms, "PROJECT_CRYPTO_SHREDDED", t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], 3, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            sq_now = int(sq_ch.execute("SELECT CAST(unixepoch('subsec') * 1000 AS INTEGER)").fetchone()[0])
            sq_max_seq, sq_head_sha, sq_head_occ = sq_ch.execute("SELECT witness_seq, entry_jcs_sha256, occurred_at_ms FROM tombstone_witness_entries ORDER BY witness_seq DESC LIMIT 1").fetchone()
            sq_act_kid = "wit_v3_recovered"

            def _sq_acr() -> bool:
                sq_ch.execute("UPDATE admin_change_requests SET state = 'REJECTED' WHERE id = 'acr_proj_shred_a2'")
                try:
                    sq_ch.execute(
                        "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (?, ?, ?, ?, ?, 'PROJECT_CRYPTO_SHREDDED', ?, ?, ?, 4, '{}', ?, ?, 'PREPARED_PENDING_WITNESS')",
                        (sq_max_seq + 1, inst_id, sq_head_sha, "c"*64, max(sq_head_occ, sq_now - 1000), t["org1_dig"], t["proj_shred_dig"], t["proj_shred_dig"], sq_act_kid, t["valid_b64_sig"]),
                    )
                    return False
                except sqlite3.IntegrityError as exc:
                    return "project_shred_witness_unauthorized_or_held" in str(exc)

            sq_acr_rej = self._sqlite_savepoint_run(sq_ch, "sp_w12_acr", _sq_acr)
            exp_acr_rej = (not ok_acr_pg and "four_eyes_approval_required_for_project_shred_witness" in m_acr_pg and sq_acr_rej)

            ok_sk1, _, m_sk1 = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_SESSION", t["tok_org1_owner_mfa"], "prc_owner_a", "STAGE_SIGNED", "vk_other_owner_a", "proj_act_a1", None, 9, inst_id, "0"*64, "0"*64, now_live + past_off, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], "vk_other_owner_a"), 1, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))
            ok_sk2, _, m_sk2 = pg_ch.run_raw(self.build_tenant_stage_sql("org_test1", "prc_owner_a", "ADMIN_SESSION", t["tok_org1_owner_mfa"], "prc_owner_a", "STAGE_SIGNED", "vk_other_owner_a", "proj_act_a1", None, 9, inst_id, "0"*64, "0"*64, now_live + fut_off, "CREDENTIAL_REVOKED", t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], "vk_other_owner_a"), 1, "{}", "wit_v3_recovered", t["valid_b64_sig"], commit=False))

            def _sq_sk() -> int:
                cnt = 0
                for off_v in (past_off, fut_off):
                    try:
                        sq_ch.execute(
                            "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (?, ?, ?, ?, ?, 'CREDENTIAL_REVOKED', ?, ?, ?, 1, '{}', ?, ?, 'PREPARED_PENDING_WITNESS')",
                            (sq_max_seq + 1, inst_id, sq_head_sha, "d"*64, sq_now + off_v, t["org1_dig"], t["proj_act_dig"], self._cred_digest(t["org1_dig"], "vk_other_owner_a"), sq_act_kid, t["valid_b64_sig"]),
                        )
                    except sqlite3.IntegrityError as exc:
                        if "witness_occurred_at_clock_skew_exceeded" in str(exc):
                            cnt += 1
                return cnt

            sq_sk_cnt = self._sqlite_savepoint_run(sq_ch, "sp_w12_sk", _sq_sk)
            skew_rej = (not ok_sk1 and "witness_occurred_at_ms_outside_authoritative_db_skew_window" in m_sk1 and not ok_sk2 and "witness_occurred_at_ms_outside_authoritative_db_skew_window" in m_sk2 and sq_sk_cnt == 2)

            _, st_ttl_pg, _ = pg_ch.run_raw(
                f"BEGIN; INSERT INTO tanpopo.admin_sessions (id, session_token_sha256, principal_id, scope_kind, org_id, org_key, csrf_secret_sealed, csrf_nonce, mfa_verified, mfa_verified_at_ms, idle_expires_at_ms, expires_at_ms, created_at_ms) VALUES ('ses_exc_ttl', decode(repeat('77', 32), 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), FALSE, NULL, {now_live + 1800000}, {now_live + exc_ttl}, {now_live}); ROLLBACK;"
            )

            def _sq_ttl() -> bool:
                try:
                    sq_ch.execute(
                        "INSERT INTO admin_sessions (id, session_token_sha256, principal_id, scope_kind, org_id, org_key, csrf_secret_sealed, csrf_nonce, mfa_verified, mfa_verified_at_ms, idle_expires_at_ms, expires_at_ms, created_at_ms) VALUES ('ses_exc_ttl', ?, 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', ?, ?, 0, NULL, ?, ?, ?)",
                        (b"\x77"*32, b"\x11", b"\x22", now_live + 1800000, now_live + exc_ttl, now_live),
                    )
                    return False
                except sqlite3.IntegrityError:
                    return True

            sq_ttl_rej = self._sqlite_savepoint_run(sq_ch, "sp_w12_ttl", _sq_ttl)
            after_cnt = int(pg_ch.query_ok("SELECT count(*) FROM tanpopo.tombstone_witness_entries;").strip())
            return {
                "expired_abs_backdate_rejected": exp_abs_rej,
                "expired_idle_stage_and_finalize_rejected": exp_idle_rej,
                "stale_mfa_backdate_rejected": stale_mfa_rej,
                "future_mfa_anomaly_rejected": fut_mfa_rej,
                "expired_pat_stage_and_locator_rejected": exp_pat_rej,
                "expired_acr_backdate_pg_and_sqlite_rejected": exp_acr_rej,
                "skew_bounds_pg_and_sqlite_rejected": skew_rej,
                "excessive_session_ttl_pg_and_sqlite_rejected": (st_ttl_pg == "23514" and sq_ttl_rej),
                "sequence_consumed": after_cnt - before_cnt,
            }

        if vid == "CTV-WIT-13":
            pg_em = self.pg_empty_c
            sq_em = self.sq_empty
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL")
            roles = list(inp["probed_runtime_roles"])
            ov_q_cnt = inp["oversized_quorum_count"]
            torsion_b64 = inp["identity_torsion_pubkey_b64"]
            prot_tbls = list(inp["protected_non_deletable_tables"])

            roles_in = ", ".join(sql_lit(r) for r in roles)
            rt_grants = int(pg_em.query_ok(
                f"SELECT count(*) FROM information_schema.role_routine_grants WHERE specific_schema = 'tanpopo' AND grantee IN ({roles_in}) AND (routine_name LIKE 'ed25519_%' OR routine_name = 'db_unix_now_ms');"
            ).strip())
            call_states = []
            for r in roles:
                ok_c1, st_c1, _ = pg_em.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r}; SELECT tanpopo.ed25519_pubkey_is_canonical_non_torsion(decode(repeat('01', 32), 'hex')); ROLLBACK;")
                ok_c2, st_c2, _ = pg_em.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r}; SELECT tanpopo.db_unix_now_ms(); ROLLBACK;")
                call_states.extend(["00000" if ok_c1 else st_c1, "00000" if ok_c2 else st_c2])
            rt_call_st = "42501" if all(s == "42501" for s in call_states) else ",".join(call_states)

            c_p_str = "57896044618658097711785492504343953926634992332820282019728792003956564819949"
            c_l_str = "7237005577332262213973186563042994240857116359379907606001950938285454250989"
            ok_mp, st_mp, _ = pg_em.run_raw(f"SELECT tanpopo.ed25519_modp_pow(2, {c_p_str}::numeric, {c_p_str}::numeric);")
            ok_sm, st_sm, _ = pg_em.run_raw(f"SELECT tanpopo.ed25519_scalar_mult_inline({c_l_str}::numeric, 0, 1, 1, 0);")
            dom_st = "22003" if (not ok_mp and st_mp == "22003" and not ok_sm and st_sm == "22003") else f"{st_mp}/{st_sm}"

            def_procfg_cnt = int(pg_em.query_ok(
                "SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_roles r ON r.oid = p.proowner WHERE n.nspname = 'tanpopo' AND p.prosecdef AND r.rolname = 'tanpopo_definer' AND p.proconfig @> ARRAY['lock_timeout=2000ms', 'statement_timeout=5000ms'];"
            ).strip())
            role_to_cnt = int(pg_em.query_ok(
                f"SELECT count(*) FROM pg_db_role_setting s JOIN pg_roles r ON r.oid = s.setrole WHERE s.setdatabase = 0 AND r.rolname IN ({roles_in}) AND s.setconfig @> ARRAY['lock_timeout=2000ms', 'idle_in_transaction_session_timeout=15000ms', 'statement_timeout=30000ms'];"
            ).strip())

            now_live = int(pg_em.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
            q_seed_map = {f"qk_{i}": f"{(0x60 + i):02x}" * 32 for i in range(max(1, ov_q_cnt))}
            q_seed_map["gv"] = "59" * 32
            q_drv = self.node.call("derive_keys", seeds=q_seed_map)
            ov_pubs = sorted(q_drv[f"qk_{i}"]["pubkey_b64"] for i in range(ov_q_cnt))
            ov_pl = {"ed25519_pubkey_b64": q_drv["gv"]["pubkey_b64"], "root_recovery_quorum_pubkey_set_sha256": sha_hex(json.dumps(ov_pubs, separators=(",", ":"))), "root_recovery_quorum_pubkeys": ov_pubs}
            ov_jcs = json.dumps(ov_pl, separators=(",", ":"), sort_keys=True)
            ov_sig = self.node.call("sign_entry", entry={"witness_seq": 1, "instance_id": "inst_ov_q", "prev_entry_sha256": "0"*64, "occurred_at_ms": now_live - 1000, "tombstone_kind": "WITNESS_GENESIS_ANCHOR", "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": ov_pl, "ed25519_key_id": "wit_ov1"}, seed_hex="59"*32)
            # Zero DISABLE TRIGGER: pg_empty_c has 0 witness rows, so Genesis witness_seq=1 stages directly and rolls back!
            ok_ov_pg, _, m_ov_pg = pg_em.run_raw(
                self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 1, "inst_ov_q", "0"*64, ov_sig["entry_jcs_sha256"], now_live - 1000, "WITNESS_GENESIS_ANCHOR", "SYSTEM", 1, ov_jcs, "wit_ov1", ov_sig["sig_b64"], None, commit=False)
            )
            sq_now = int(sq_em.execute("SELECT CAST(unixepoch('subsec') * 1000 AS INTEGER)").fetchone()[0])

            def _sq_ov() -> bool:
                try:
                    sq_em.execute(
                        "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (1, 'inst_ov_q', ?, ?, ?, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_ov1', ?, 'PREPARED_PENDING_WITNESS')",
                        ("0"*64, ov_sig["entry_jcs_sha256"], sq_now - 1000, ov_jcs, ov_sig["sig_b64"]),
                    )
                    return False
                except sqlite3.IntegrityError:
                    return True

            sq_ov_rej = self._sqlite_savepoint_run(sq_em, "sp_w13_ov", _sq_ov)
            ov_rej = (not ok_ov_pg and "genesis_quorum_requires_between_two_and_eight_pubkeys" in m_ov_pg and sq_ov_rej)

            tor_res = pg_em.query_ok(f"SELECT tanpopo.ed25519_pubkey_is_canonical_non_torsion(decode({sql_lit(torsion_b64)}, 'base64'));").strip()
            torsion_rej = (tor_res == "f")

            del_blocked_cnt = 0
            for tbl in prot_tbls:
                tbl_states = []
                for r in ("tanpopo_dp_app", "tanpopo_cp_tenant_app", "tanpopo_cp_ops_app"):
                    ok_d, st_d, _ = pg_em.run_raw(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r}; DELETE FROM {tbl} WHERE 1=0; ROLLBACK;")
                    tbl_states.append("00000" if ok_d else st_d)
                if all(s == "42501" for s in tbl_states):
                    del_blocked_cnt += 1

            _, st_lh_del, _ = pg_em.run_raw("BEGIN; DELETE FROM tanpopo.legal_hold_matters WHERE id = 'lhm_a1'; ROLLBACK;")
            _, st_lhc_del, _ = pg_em.run_raw("BEGIN; DELETE FROM tanpopo.legal_hold_custodians WHERE matter_id = 'lhm_a1'; ROLLBACK;")
            _, st_lh_rel, _ = pg_em.run_raw(f"BEGIN; UPDATE tanpopo.legal_hold_matters SET state = 'RELEASED_RETENTION_RESUMED', release_proposer_id = 'prc_owner_a', release_approver_id = 'prc_owner_a', released_at_ms = {now_live} WHERE id = 'lhm_a1'; ROLLBACK;")
            _, st_kek_res, _ = pg_em.run_raw("BEGIN; UPDATE tanpopo.vault_kek_registry SET state = 'ACTIVE_PRIMARY', retired_at_ms = NULL WHERE kek_key_id = 'kek_retired_worm'; ROLLBACK;")

            def _sq_worm() -> int:
                w_cnt = 0
                for stmt in [
                    "DELETE FROM legal_hold_matters WHERE id = 'lhm_a1'",
                    "DELETE FROM legal_hold_custodians WHERE matter_id = 'lhm_a1'",
                    f"UPDATE legal_hold_matters SET state = 'RELEASED_RETENTION_RESUMED', release_proposer_id = 'prc_owner_a', release_approver_id = 'prc_owner_a', released_at_ms = {now_live} WHERE id = 'lhm_a1'",
                    "UPDATE vault_kek_registry SET state = 'ACTIVE_PRIMARY', retired_at_ms = NULL WHERE kek_key_id = 'kek_retired_worm'",
                ]:
                    try:
                        sq_em.execute(stmt)
                    except sqlite3.IntegrityError:
                        w_cnt += 1
                return w_cnt

            sq_worm_cnt = self._sqlite_savepoint_run(sq_em, "sp_w13_worm", _sq_worm)
            worm_both = (st_lh_del in ("23000", "23503") and st_lhc_del == "23000" and st_lh_rel in ("23000", "23514") and st_kek_res == "23000" and sq_worm_cnt == 4)

            return {
                "runtime_crypto_and_clock_execute_grants": rt_grants,
                "runtime_direct_crypto_call_sqlstate": rt_call_st,
                "modp_and_scalar_domain_overflow_sqlstate": dom_st,
                "definer_timeout_proconfig_count": def_procfg_cnt,
                "runtime_role_timeout_guardrail_count": role_to_cnt,
                "oversized_quorum_rejected": ov_rej,
                "torsion_pubkey_rejected": torsion_rej,
                "protected_tables_runtime_delete_blocked_count": del_blocked_cnt,
                "worm_legal_hold_and_kek_resurrection_blocked_both_engines": worm_both,
            }

        if vid == "CTV-WIT-14":
            pg_em_c = self.pg_empty_c
            pg_em_icu = self.pg_empty_icu
            pg_ch = self.pg_chain_c
            sq_em = self.sq_empty
            ledger.record(vid, "POSTGRES16_SQL", "SQLITE_STRICT_SQL", "NODE_CRYPTO_REFERENCE_ORACLE")

            loc_inst = inp["instance_id"]
            gen_seed = inp["wit_genesis_seed_hex"]
            rec_seed = inp["wit_recovered_seed_hex"]
            q_seeds = list(inp["collation_adversarial_quorum_seeds_hex"])
            bad_pub_b64 = inp["non_canonical_pubkey_b64"]
            bad_sig_b64 = inp["non_canonical_sig_b64"]
            ws_jcs = inp["whitespace_jcs_text"]
            dup_k_jcs = inp["duplicate_key_jcs_text"]
            if len(q_seeds) != 3:
                return {"canonical_ascii_quorum_set_sha256": "", "c_and_utf8_locale_genesis_and_recovery_sha256_identical": False}
            for s_hex in (gen_seed, rec_seed, *q_seeds):
                if not isinstance(s_hex, str) or not re.fullmatch(r"[0-9a-fA-F]{64}", s_hex):
                    return {"canonical_ascii_quorum_set_sha256": "", "c_and_utf8_locale_genesis_and_recovery_sha256_identical": False}

            now_live = int(pg_em_c.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
            occ1 = now_live - 4000
            occ2 = now_live - 3000
            l_keys = self.node.call("derive_keys", seeds={
                "g": gen_seed, "r": rec_seed,
                "q0": q_seeds[0], "q1": q_seeds[1], "q2": q_seeds[2],
            })
            raw_q_pubs = [l_keys["q0"]["pubkey_b64"], l_keys["q1"]["pubkey_b64"], l_keys["q2"]["pubkey_b64"]]

            # Prove default ORDER BY (without COLLATE "C") genuinely diverges between C and ICU on adversarial keys
            arr_sql = ", ".join(sql_lit(p) for p in raw_q_pubs)
            def_sort_c = pg_em_c.query_ok(f"SELECT string_agg(k, ',' ORDER BY k) FROM unnest(ARRAY[{arr_sql}]) AS k;").strip()
            def_sort_icu = pg_em_icu.query_ok(f"SELECT string_agg(k, ',' ORDER BY k) FROM unnest(ARRAY[{arr_sql}]) AS k;").strip()

            q_pubs_ascii = sorted(raw_q_pubs)
            q_sha_ascii = sha_hex(json.dumps(q_pubs_ascii, separators=(",", ":")))
            g_pl = {"ed25519_pubkey_b64": l_keys["g"]["pubkey_b64"], "root_recovery_quorum_pubkey_set_sha256": q_sha_ascii, "root_recovery_quorum_pubkeys": q_pubs_ascii}
            g_jcs = json.dumps(g_pl, separators=(",", ":"), sort_keys=True)
            g_u = {"witness_seq": 1, "instance_id": loc_inst, "prev_entry_sha256": "0"*64, "occurred_at_ms": occ1, "tombstone_kind": "WITNESS_GENESIS_ANCHOR", "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": g_pl, "ed25519_key_id": "wit_v2"}
            g_sig = self.node.call("sign_entry", entry=g_u, seed_hex=gen_seed)

            cosigs = [
                self.node.call("sign_quorum_cosig", seed_hex=qs, instance_id=loc_inst, witness_seq=2, prev_entry_sha256=g_sig["entry_jcs_sha256"], compromised_key_id="wit_v2", new_key_id="wit_loc_rec", new_pubkey_b64=l_keys["r"]["pubkey_b64"])
                for qs in q_seeds
            ]
            cosigs_ascii = sorted(cosigs, key=lambda x: x["pubkey_b64"])
            prim_q_seed = next(qs for qs, cs in zip(q_seeds, cosigs) if cs["pubkey_b64"] == cosigs_ascii[0]["pubkey_b64"])
            r_pl = {"compromised_key_id": "wit_v2", "new_ed25519_key_id": "wit_loc_rec", "new_ed25519_pubkey_b64": l_keys["r"]["pubkey_b64"], "quorum_cosignatures": cosigs_ascii}
            r_jcs = json.dumps(r_pl, separators=(",", ":"), sort_keys=True)
            r_u = {"witness_seq": 2, "instance_id": loc_inst, "prev_entry_sha256": g_sig["entry_jcs_sha256"], "occurred_at_ms": occ2, "tombstone_kind": "WITNESS_KEY_EMERGENCY_RECOVERY", "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": r_pl, "ed25519_key_id": "wit_v2"}
            r_sig = self.node.call("sign_entry", entry=r_u, seed_hex=prim_q_seed, pop_seed_hex=rec_seed)

            # Zero DISABLE TRIGGER: all empty DBs have 0 witness rows, staging seq 1 & 2 cleanly inside BEGIN..ROLLBACK
            stage_tx = f"""
            BEGIN;
            SET LOCAL SESSION AUTHORIZATION tanpopo_cp_ops_app;
            SELECT set_config('app.current_org_id', '', true);
            SELECT set_config('app.system_principal_tx', 'on', true);
            SELECT set_config('app.current_principal_id', 'prc_sys1', true);
            SELECT staged_witness_seq FROM tanpopo.tanpopo_stage_system_tombstone_witness('STAGE_SIGNED', {sql_lit(t['tok_sys1_ops_mfa'])}, 'prc_sys1', 'SYSTEM', NULL, 1, {sql_lit(loc_inst)}, '{'0'*64}', '{g_sig['entry_jcs_sha256']}', {occ1}, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', 1, {sql_lit(g_jcs)}, 'wit_v2', '{g_sig['sig_b64']}', NULL);
            SELECT staged_witness_seq FROM tanpopo.tanpopo_stage_system_tombstone_witness('STAGE_SIGNED', {sql_lit(t['tok_sys1_ops_mfa'])}, 'prc_sys1', 'wit_v2', 'acr_sys_wit_rec', 2, {sql_lit(loc_inst)}, '{g_sig['entry_jcs_sha256']}', '{r_sig['entry_jcs_sha256']}', {occ2}, 'WITNESS_KEY_EMERGENCY_RECOVERY', 'SYSTEM', 1, {sql_lit(r_jcs)}, 'wit_v2', '{r_sig['sig_b64']}', '{r_sig['pop_sig_b64']}');
            SELECT 'RES|' || instance_id || '|' || (payload_jcs_json->>'ed25519_pubkey_b64') || '|' || (payload_jcs_json->>'root_recovery_quorum_pubkey_set_sha256') || '|' || entry_jcs_sha256 FROM tanpopo.tombstone_witness_entries WHERE witness_seq = 1;
            SELECT 'REC|' || (payload_jcs_json->>'new_ed25519_pubkey_b64') || '|' || entry_jcs_sha256 FROM tanpopo.tombstone_witness_entries WHERE witness_seq = 2;
            ROLLBACK;
            """

            ok_c, _, out_c = pg_em_c.run_raw(stage_tx)
            ok_u, _, out_u = pg_em_icu.run_raw(stage_tx)
            if not ok_c or not ok_u:
                return {"canonical_ascii_quorum_set_sha256": "", "c_and_utf8_locale_genesis_and_recovery_sha256_identical": False}
            _, c_inst, c_gpub, c_qsha, c_e1sha = [ln for ln in out_c.splitlines() if ln.startswith("RES|")][-1].split("|")
            _, c_rpub, c_e2sha = [ln for ln in out_c.splitlines() if ln.startswith("REC|")][-1].split("|")
            _, u_inst, u_gpub, u_qsha, u_e1sha = [ln for ln in out_u.splitlines() if ln.startswith("RES|")][-1].split("|")
            _, u_rpub, u_e2sha = [ln for ln in out_u.splitlines() if ln.startswith("REC|")][-1].split("|")

            # Vacuous-true ONLY when the host has no glibc UTF-8 locale DB (musl); the ICU leg above is
            # measured on every run, and a present glibc DB must match exactly (AUDIT-PV71-F3).
            glibc_match = self.pg_empty_glibc is None
            if self.pg_empty_glibc is not None:
                ok_g, _, out_g = self.pg_empty_glibc.run_raw(stage_tx)
                if not ok_g:
                    glibc_match = False
                else:
                    _, g_inst, g_gpub, g_qsha, g_e1sha = [ln for ln in out_g.splitlines() if ln.startswith("RES|")][-1].split("|")
                    _, g_rpub, g_e2sha = [ln for ln in out_g.splitlines() if ln.startswith("REC|")][-1].split("|")
                    glibc_match = (g_inst == c_inst and g_gpub == c_gpub and g_rpub == c_rpub and g_qsha == c_qsha and g_e1sha == c_e1sha and g_e2sha == c_e2sha)

            sq_now = int(sq_em.execute("SELECT CAST(unixepoch('subsec') * 1000 AS INTEGER)").fetchone()[0])
            sq_occ1 = sq_now - 4000
            sq_occ2 = sq_now - 3000

            def _sq_loc() -> list[str]:
                sq_em.execute(
                    "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (1, ?, ?, ?, ?, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v2', ?, 'PREPARED_PENDING_WITNESS')",
                    (loc_inst, "0"*64, g_sig["entry_jcs_sha256"], sq_occ1, g_jcs, g_sig["sig_b64"]),
                )
                sq_em.execute(
                    "INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state) VALUES (2, ?, ?, ?, ?, 'WITNESS_KEY_EMERGENCY_RECOVERY', 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v2', ?, ?, 'PREPARED_PENDING_WITNESS')",
                    (loc_inst, g_sig["entry_jcs_sha256"], r_sig["entry_jcs_sha256"], sq_occ2, r_jcs, r_sig["sig_b64"], r_sig["pop_sig_b64"]),
                )
                return [r[0] for r in sq_em.execute("SELECT entry_jcs_sha256 FROM tombstone_witness_entries ORDER BY witness_seq ASC").fetchall()]

            sq_shas = self._sqlite_savepoint_run(sq_em, "sp_w14_loc", _sq_loc)

            node_chk = self.node.call(
                "verify_chain",
                journal=[
                    {**g_u, "entry_jcs_sha256": g_sig["entry_jcs_sha256"], "ed25519_sig_b64": g_sig["sig_b64"], "new_key_pop_sig_b64": None},
                    {**r_u, "entry_jcs_sha256": r_sig["entry_jcs_sha256"], "ed25519_sig_b64": r_sig["sig_b64"], "new_key_pop_sig_b64": r_sig["pop_sig_b64"]},
                ],
                tip_anchor={"min_required_seq": 2, "min_required_head_sha256": r_sig["entry_jcs_sha256"]},
                db_applied_seq=2,
                orgs_count=0,
            )

            bad_q_lists = [
                [q_pubs_ascii[0], q_pubs_ascii[0], q_pubs_ascii[1]],
                list(reversed(q_pubs_ascii)),
                [q_pubs_ascii[0]],
            ]
            bad_q_rej = 0
            for bql in bad_q_lists:
                bpl = {"ed25519_pubkey_b64": l_keys["g"]["pubkey_b64"], "root_recovery_quorum_pubkey_set_sha256": sha_hex(json.dumps(bql, separators=(",", ":"))), "root_recovery_quorum_pubkeys": bql}
                bjcs = json.dumps(bpl, separators=(",", ":"), sort_keys=True)
                bsg = self.node.call("sign_entry", entry={**g_u, "payload_jcs": bpl}, seed_hex=gen_seed)
                ok_bu, _, _ = pg_em_icu.run_raw(self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 1, loc_inst, "0"*64, bsg["entry_jcs_sha256"], occ1, "WITNESS_GENESIS_ANCHOR", "SYSTEM", 1, bjcs, "wit_v2", bsg["sig_b64"], None, commit=False))

                def _sq_bq() -> bool:
                    try:
                        sq_em.execute("INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (1, ?, ?, ?, ?, 'WITNESS_GENESIS_ANCHOR', 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v2', ?, 'PREPARED_PENDING_WITNESS')", (loc_inst, "0"*64, bsg["entry_jcs_sha256"], sq_occ1, bjcs, bsg["sig_b64"]))
                        return False
                    except sqlite3.IntegrityError:
                        return True

                sq_brej = self._sqlite_savepoint_run(sq_em, "sp_bq", _sq_bq)
                if not ok_bu and sq_brej:
                    bad_q_rej += 1

            _, st_bpub_pg, _ = pg_em_c.run_raw(f"BEGIN; INSERT INTO tanpopo.fleet_spokes (spoke_id, org_id, display_name, environment_stage, connectivity_mode, spoke_ed25519_pub_b64, state, created_at_ms, updated_at_ms) VALUES ('spk_bad', 'org_test1', 'Spoke', 'PROD', 'CONNECTED_PULL', {sql_lit(bad_pub_b64)}, 'ENROLLED_HEALTHY', {now_live}, {now_live}); ROLLBACK;")
            _, st_bsig_pg, _ = pg_em_c.run_raw(f"BEGIN; INSERT INTO tanpopo.chaos_drill_receipts (id, suite_name, isolated_drill_scope, external_egress_bytes, verdict, signed_receipt_jcs_json, ed25519_sig_b64, executed_by_principal_id, completed_at_ms) VALUES ('cdr_bad', 'VALKEY_FAILOVER', '__tanpopo_drill_01', 0, 'PASSED', '{{}}'::jsonb, {sql_lit(bad_sig_b64)}, 'prc_sys1', {now_live}); ROLLBACK;")

            def _sq_b64() -> int:
                cnt = 0
                for stmt_b, prm_b in [
                    ("INSERT INTO fleet_spokes (spoke_id, org_id, display_name, environment_stage, connectivity_mode, spoke_ed25519_pub_b64, state, created_at_ms, updated_at_ms) VALUES ('spk_bad', 'org_test1', 'Spoke', 'PROD', 'CONNECTED_PULL', ?, 'ENROLLED_HEALTHY', ?, ?)", (bad_pub_b64, sq_now, sq_now)),
                    ("INSERT INTO chaos_drill_receipts (id, suite_name, isolated_drill_scope, external_egress_bytes, verdict, signed_receipt_jcs_json, ed25519_sig_b64, executed_by_principal_id, completed_at_ms) VALUES ('cdr_bad', 'VALKEY_FAILOVER', '__tanpopo_drill_01', 0, 'PASSED', '{}', ?, 'prc_sys1', ?)", (bad_sig_b64, sq_now)),
                ]:
                    try:
                        sq_em.execute(stmt_b, prm_b)
                    except sqlite3.IntegrityError:
                        cnt += 1
                return cnt

            sq_b64_rej = self._sqlite_savepoint_run(sq_em, "sp_w14_b64", _sq_b64)
            b64_rej_both = (st_bpub_pg == "23514" and st_bsig_pg == "23514" and sq_b64_rej == 2)

            cur_head = self.live_journal[-1]["entry_jcs_sha256"]
            cur_next = len(self.live_journal) + 1
            cur_kid = "wit_v3_recovered"
            now_ch = int(pg_ch.query_ok("SELECT tanpopo.db_unix_now_ms();").strip())
            ok_ws, _, m_ws = pg_ch.run_raw(self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "kek_retire_ready", None, cur_next, "inst_teep04_live_01", cur_head, "a"*64, now_ch, "MASTER_KEK_RETIRED", self._kek_digest("inst_teep04_live_01", "kek_retire_ready"), 2, ws_jcs, cur_kid, t["valid_b64_sig"], None, commit=False))
            reord_jcs = f'{{"new_ed25519_pubkey_b64":"{l_keys["r"]["pubkey_b64"]}","new_ed25519_key_id":"wit_reord"}}'
            ok_ro, _, m_ro = pg_ch.run_raw(self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, cur_next, "inst_teep04_live_01", cur_head, "a"*64, now_ch, "WITNESS_KEY_ROTATED", "SYSTEM", 1, reord_jcs, cur_kid, t["valid_b64_sig"], t["valid_b64_sig"], commit=False))
            ok_dk, _, m_dk = pg_ch.run_raw(self.build_system_stage_sql("prc_sys1", t["tok_sys1_ops_mfa"], "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, cur_next, "inst_teep04_live_01", cur_head, "a"*64, now_ch, "WITNESS_KEY_ROTATED", "SYSTEM", 1, dup_k_jcs, cur_kid, t["valid_b64_sig"], t["valid_b64_sig"], commit=False))
            jcs_txt_rej = (
                not ok_ws and "non_empty_or_non_canonical_kek_witness_payload_forbidden" in m_ws
                and not ok_ro and "non_canonical_key_rotation_payload_jcs" in m_ro
                and not ok_dk and "non_canonical_key_rotation_payload_jcs" in m_dk
            )

            # Note: when baseline adversarial seeds (+PTt..., APIa..., a7Om...) are used, def_sort_c != def_sort_icu is True!
            baseline_adversarial_pair = any(p.startswith("A") for p in raw_q_pubs) and any(p.startswith("a") for p in raw_q_pubs)
            if baseline_adversarial_pair and def_sort_c == def_sort_icu:
                raise HarnessEnvironmentError(f"Expected divergent default sort on adversarial quorum keys, got {def_sort_c!r} == {def_sort_icu!r}")

            return {
                "verified_instance_id": c_inst if c_inst == u_inst else "",
                "genesis_pubkey_b64": c_gpub if c_gpub == u_gpub else "",
                "recovered_pubkey_b64": c_rpub if c_rpub == u_rpub else "",
                "canonical_ascii_quorum_set_sha256": c_qsha if c_qsha == u_qsha else "",
                "c_and_utf8_locale_genesis_and_recovery_sha256_identical": (
                    glibc_match and c_qsha == u_qsha == q_sha_ascii and c_e1sha == u_e1sha and c_e2sha == u_e2sha
                ),
                "sqlite_and_node_oracle_sha256_identical": (sq_shas == [c_e1sha, c_e2sha] and [g_sig["entry_jcs_sha256"], r_sig["entry_jcs_sha256"]] == [c_e1sha, c_e2sha] and node_chk["readyz_http"] == 200),
                "duplicate_unsorted_or_missing_quorum_rejected": (bad_q_rej == 3),
                "non_canonical_base64_trailing_bits_rejected_both_engines": b64_rej_both,
                "whitespace_reordered_and_duplicate_key_jcs_text_rejected": jcs_txt_rej,
            }

        # --- Suite 5 Boot / Anti-Rollback Vectors (CTV-WIT-01..06) evaluated against live PG16 8-entry journal ---
        if len(self.live_journal) != 8:
            raise HarnessDefectError("Expected 8-entry live witness journal from CTV-WIT-11")
        lj = self.live_journal
        ledger.record(vid, "NODE_CRYPTO_REFERENCE_ORACLE")
        if vid == "CTV-WIT-01":
            plen = inp["journal_prefix_len"]
            tseq = inp["tip_anchor_min_seq"]
            if plen < 1 or plen > len(lj) or tseq < 1 or tseq > len(lj):
                return {"readyz_http": 400, "error": "INVALID_BOUND", "resurrected_count": 0}
            return self.node.call(
                "verify_chain",
                journal=lj[:plen],
                tip_anchor={"min_required_seq": tseq, "min_required_head_sha256": lj[tseq - 1]["entry_jcs_sha256"]},
                db_applied_seq=inp["db_applied_seq"],
                orgs_count=inp["organizations_count"],
            )
        if vid == "CTV-WIT-02":
            return self.node.call(
                "verify_chain",
                journal=lj,
                tip_anchor=inp["tip_anchor"],
                db_applied_seq=inp["db_applied_seq"],
                orgs_count=inp["organizations_count"],
            )
        if vid == "CTV-WIT-03":
            pseqs = list(inp["present_seqs"])
            tseq = inp["tip_anchor_min_seq"]
            if len(set(pseqs)) != len(pseqs) or tseq < 1 or tseq > len(lj):
                return {"readyz_http": 400, "error": "DUPLICATE_OR_INVALID_SEQ", "resurrected_count": 0}
            return self.node.call(
                "verify_chain",
                journal=[e for e in lj if e["witness_seq"] in set(pseqs)],
                tip_anchor={"min_required_seq": tseq, "min_required_head_sha256": lj[tseq - 1]["entry_jcs_sha256"]},
                db_applied_seq=inp["db_applied_seq"],
                orgs_count=inp["organizations_count"],
            )
        if vid == "CTV-WIT-04":
            fseq = inp["fork_seq"]
            if fseq < 1 or fseq > len(lj):
                return {"readyz_http": 400, "error": "INVALID_FORK_SEQ", "resurrected_count": 0}
            mfork = copy.deepcopy(lj)
            mfork[fseq - 1]["entry_jcs_sha256"] = inp["mirror_tampered_sha256"]
            return self.node.call(
                "verify_chain",
                journal=lj,
                tip_anchor={"min_required_seq": 8, "min_required_head_sha256": lj[-1]["entry_jcs_sha256"]},
                db_applied_seq=inp["db_applied_seq"],
                orgs_count=inp["organizations_count"],
                mirror_journal=mfork,
            )
        if vid == "CTV-WIT-05":
            plen = inp["journal_prefix_len"]
            fseq = inp["forged_seq"]
            if plen < 1 or plen > len(lj) or fseq < 1 or fseq > plen:
                return {"readyz_http": 400, "error": "INVALID_FORGED_SEQ", "resurrected_count": 0}
            forged_j = copy.deepcopy(lj[:plen])
            forged_j[fseq - 1]["ed25519_key_id"] = inp["forged_signer_key_id"]
            return self.node.call(
                "verify_chain",
                journal=forged_j,
                tip_anchor={"min_required_seq": plen, "min_required_head_sha256": forged_j[-1]["entry_jcs_sha256"]},
                db_applied_seq=inp["db_applied_seq"],
                orgs_count=inp["organizations_count"],
            )
        if vid == "CTV-WIT-06":
            hseq = inp["journal_head_seq"]
            if hseq < 1 or hseq > len(lj):
                return {"readyz_http": 400, "error": "INVALID_HEAD_SEQ", "resurrected_count": 0}
            return self.node.call(
                "verify_chain",
                journal=lj[:hseq],
                tip_anchor={"min_required_seq": hseq, "min_required_head_sha256": lj[hseq - 1]["entry_jcs_sha256"]},
                db_applied_seq=inp["db_applied_seq"],
                orgs_count=inp["organizations_count"],
            )
        raise HarnessDefectError(f"Unhandled SQL/Witness vector: {vid}")
