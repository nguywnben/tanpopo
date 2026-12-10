# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""Execution-Traced Conformance, Wire-Protocol LibpqSession & Counterfactual Engine (Pass 7 — AUDIT-P6-01..02)."""

from __future__ import annotations

import base64
import copy
import ctypes
import ctypes.util
import hashlib
import io
import json
import math
import os
import queue
import re
import sqlite3
import struct
import subprocess
import tarfile
import threading
import urllib.parse
from decimal import Decimal, ROUND_CEILING, ROUND_HALF_EVEN
from fractions import Fraction
from pathlib import Path
from typing import Any

ED25519_ORDER_L = 7237005577332262213973186563042994240857116359379907606001950938285454250989
ED25519_PRIME_P = 57896044618658097711785492504343953926634992332820282019728792003956564819949

EXECUTABLE_ENGINES = frozenset({"POSTGRES16_SQL", "SQLITE_STRICT_SQL", "AJV_JSON_SCHEMA", "OPENAPI_3_1_AST"})
REFERENCE_ENGINES = frozenset({"PYTHON_REFERENCE_ORACLE", "NODE_CRYPTO_REFERENCE_ORACLE"})

# Legitimate PostgreSQL contract/authorization rejection SQLSTATEs.
# Any infrastructure, timeout, connection, syntax, undefined-object, or aborted-tx SQLSTATE
# outside this set is strictly classified as HarnessInfrastructureError or HarnessDefectError.
BUSINESS_SQLSTATES = frozenset({
    "22003",  # numeric_value_out_of_range (monetary / Ed25519 domain bounds)
    "22023",  # invalid_parameter_value (JCS / witness parameter checks)
    "23000",  # integrity_constraint_violation (WORM & witness immutability triggers)
    "23502",  # not_null_violation
    "23503",  # foreign_key_violation
    "23505",  # unique_violation (anti-replay target uniqueness)
    "23514",  # check_violation
    "40001",  # serialization_failure (witness sequence gap/fork)
    "42501",  # insufficient_privilege (ACL, FORCE RLS, SECURITY DEFINER authz)
    "P0001",  # raise_exception
})


class HarnessEnvironmentError(RuntimeError):
    """Fatal environment setup error (missing binary/libpq/collation capability). Never a business result."""


class HarnessInfrastructureError(RuntimeError):
    """Fatal DB/worker infrastructure error (disconnect, crash, timeout, IO). Never a business result."""


class HarnessDefectError(AssertionError):
    """Fatal harness/query/session defect (leaked tx/role, SQL syntax/undefined object, unhandled exception)."""


class HarnessCounterfactualExecutionError(HarnessDefectError):
    """Fatal error raised when a counterfactual perturbation triggers a harness/infra exception (AUDIT-P6-02)."""


class ExecutionLedger:
    """Measures live contract/oracle engine invocations per vector (0 static metadata trust)."""

    def __init__(self) -> None:
        self._by_vec: dict[str, set[str]] = {}

    def record(self, vid: str, *engines: str) -> None:
        bucket = self._by_vec.setdefault(vid, set())
        for eng in engines:
            if eng not in EXECUTABLE_ENGINES and eng not in REFERENCE_ENGINES:
                raise HarnessDefectError(f"Unknown engine kind: {eng}")
            bucket.add(eng)

    def engines_for(self, vid: str) -> list[str]:
        return sorted(self._by_vec.get(vid, set()))

    def is_executable_contract_verified(self, vid: str) -> bool:
        return bool(self._by_vec.get(vid, set()) & EXECUTABLE_ENGINES)

    def is_reference_oracle_verified(self, vid: str) -> bool:
        return bool(self._by_vec.get(vid, set()) & REFERENCE_ENGINES)


def replace_dsn_dbname(dsn: str, new_db: str) -> str:
    """Safely replaces or inserts the target database name across PostgreSQL URIs and key=value conninfo strings."""
    if not new_db or not re.fullmatch(r"[A-Za-z0-9_]+", new_db):
        raise HarnessDefectError(f"Invalid target database identifier: {new_db!r}")
    stripped = dsn.strip()
    if stripped.startswith(("postgres://", "postgresql://")):
        sp = urllib.parse.urlsplit(stripped)
        return urllib.parse.urlunsplit((sp.scheme, sp.netloc, f"/{new_db}", sp.query, sp.fragment))
    if re.search(r"(?:^|\s)dbname\s*=", stripped):
        return re.sub(r"(^|\s)dbname\s*=\s*(?:'[^']*'|\"[^\"]*\"|\S+)", rf"\1dbname={new_db}", stripped)
    return f"{stripped} dbname={new_db}".strip()


_LIBPQ_SINGLETON: ctypes.CDLL | None = None

CONNECTION_OK = 0
PQTRANS_IDLE = 0
PQTRANS_ACTIVE = 1
PQTRANS_INTRANS = 2
PQTRANS_INERROR = 3
PQTRANS_UNKNOWN = 4

PGRES_EMPTY_QUERY = 0
PGRES_COMMAND_OK = 1
PGRES_TUPLES_OK = 2
PGRES_NONFATAL_ERROR = 6
PGRES_FATAL_ERROR = 7

PG_DIAG_SEVERITY_NONLOCALIZED = ord("V")
PG_DIAG_SQLSTATE = ord("C")
PG_DIAG_MESSAGE_PRIMARY = ord("M")
PG_DIAG_MESSAGE_DETAIL = ord("D")
PG_DIAG_ROUTINE = ord("R")


def load_libpq(find_pg_tool_fn: Any = None) -> ctypes.CDLL:
    """Locates and binds PostgreSQL libpq with explicit 64-bit pointer-safe ctypes signatures."""
    global _LIBPQ_SINGLETON
    if _LIBPQ_SINGLETON is not None:
        return _LIBPQ_SINGLETON

    candidates: list[str] = []
    env_override = os.environ.get("TANPOPO_LIBPQ_PATH", "").strip()
    if env_override:
        candidates.append(env_override)
    if find_pg_tool_fn is not None:
        try:
            pg_cfg = find_pg_tool_fn("pg_config")
            libdir = subprocess.check_output([pg_cfg, "--libdir"], text=True).strip()
            if libdir:
                for name in ("libpq.so.5", "libpq.so", "libpq.5.dylib", "libpq.dylib", "libpq.dll"):
                    candidates.append(str(Path(libdir) / name))
        except Exception:
            pass
    candidates.append("libpq.dll")
    program_files = os.environ.get("ProgramFiles", "")
    if program_files:
        for cand in sorted(Path(program_files).glob("PostgreSQL/*/bin/libpq.dll"), reverse=True):
            candidates.append(str(cand))
    found = ctypes.util.find_library("pq")
    if found:
        candidates.append(found)
    candidates.extend([
        "/lib/x86_64-linux-gnu/libpq.so.5",
        "/lib/aarch64-linux-gnu/libpq.so.5",
        "/usr/lib/x86_64-linux-gnu/libpq.so.5",
        "/usr/lib/aarch64-linux-gnu/libpq.so.5",
        "/usr/lib/libpq.so.5",
        "/opt/homebrew/opt/libpq/lib/libpq.5.dylib",
        "/usr/local/opt/libpq/lib/libpq.5.dylib",
    ])
    if find_pg_tool_fn is not None:
        try:
            psql_bin = find_pg_tool_fn("psql")
            for tool_cmd in (["ldd", psql_bin], ["otool", "-L", psql_bin]):
                proc = subprocess.run(tool_cmd, capture_output=True, text=True, check=False)
                if proc.returncode == 0:
                    for m in re.finditer(r"(/\S*libpq\S*\.(?:so(?:\.\d+)*|dylib))", proc.stdout):
                        candidates.append(m.group(1))
        except Exception:
            pass

    pq: ctypes.CDLL | None = None
    seen: set[str] = set()
    for cand in candidates:
        if not cand or cand in seen:
            continue
        seen.add(cand)
        try:
            pq = ctypes.CDLL(cand)
            break
        except OSError:
            continue

    if pq is None:
        raise HarnessEnvironmentError(f"Unable to load PostgreSQL libpq shared library; tried: {sorted(seen)}")

    pq.PQconnectdb.argtypes = [ctypes.c_char_p]
    pq.PQconnectdb.restype = ctypes.c_void_p
    pq.PQfinish.argtypes = [ctypes.c_void_p]
    pq.PQfinish.restype = None
    pq.PQstatus.argtypes = [ctypes.c_void_p]
    pq.PQstatus.restype = ctypes.c_int
    pq.PQtransactionStatus.argtypes = [ctypes.c_void_p]
    pq.PQtransactionStatus.restype = ctypes.c_int
    pq.PQerrorMessage.argtypes = [ctypes.c_void_p]
    pq.PQerrorMessage.restype = ctypes.c_char_p
    pq.PQsendQuery.argtypes = [ctypes.c_void_p, ctypes.c_char_p]
    pq.PQsendQuery.restype = ctypes.c_int
    pq.PQgetResult.argtypes = [ctypes.c_void_p]
    pq.PQgetResult.restype = ctypes.c_void_p
    pq.PQresultStatus.argtypes = [ctypes.c_void_p]
    pq.PQresultStatus.restype = ctypes.c_int
    pq.PQresultErrorField.argtypes = [ctypes.c_void_p, ctypes.c_int]
    pq.PQresultErrorField.restype = ctypes.c_char_p
    pq.PQresultErrorMessage.argtypes = [ctypes.c_void_p]
    pq.PQresultErrorMessage.restype = ctypes.c_char_p
    pq.PQntuples.argtypes = [ctypes.c_void_p]
    pq.PQntuples.restype = ctypes.c_int
    pq.PQnfields.argtypes = [ctypes.c_void_p]
    pq.PQnfields.restype = ctypes.c_int
    pq.PQgetisnull.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int]
    pq.PQgetisnull.restype = ctypes.c_int
    pq.PQgetvalue.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int]
    pq.PQgetvalue.restype = ctypes.c_void_p
    pq.PQgetlength.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int]
    pq.PQgetlength.restype = ctypes.c_int
    pq.PQclear.argtypes = [ctypes.c_void_p]
    pq.PQclear.restype = None

    _LIBPQ_SINGLETON = pq
    return pq


class LibpqSession:
    """Wire-protocol PostgreSQL session via ctypes libpq with deterministic tx/role/GUC hygiene (AUDIT-P6-01)."""

    def __init__(self, conninfo: str, find_pg_tool_fn: Any = None, *, require_tanpopo_schema: bool = True) -> None:
        self._pq = load_libpq(find_pg_tool_fn)
        self._conninfo = conninfo
        self._require_tanpopo_schema = require_tanpopo_schema
        self._conn = self._pq.PQconnectdb(conninfo.encode("utf-8"))
        if not self._conn:
            raise HarnessInfrastructureError("PQconnectdb returned NULL handle")
        if self._pq.PQstatus(self._conn) != CONNECTION_OK:
            err = (self._pq.PQerrorMessage(self._conn) or b"").decode("utf-8", errors="replace").strip()
            self._pq.PQfinish(self._conn)
            self._conn = None
            raise HarnessInfrastructureError(f"PostgreSQL connection failed: {err}")

        ok_u, st_u, rows_u, err_u, _ = self._drain_query("SELECT session_user::text, current_user::text;")
        if not ok_u or not rows_u:
            self.close()
            raise HarnessInfrastructureError(f"Failed to probe baseline PostgreSQL session identity ({st_u}): {err_u}")
        self.baseline_user = rows_u[0][0] or ""
        if not self.baseline_user or rows_u[0][1] != self.baseline_user:
            self.close()
            raise HarnessDefectError(f"Unexpected initial session/current user mismatch: {rows_u[0]}")
        self._reset_session_posture()

    def _drain_query(self, sql_text: str) -> tuple[bool, str, list[list[str | None]], str, str]:
        if not self._conn or self._pq.PQstatus(self._conn) != CONNECTION_OK:
            raise HarnessInfrastructureError("LibpqSession invoked on closed or broken PostgreSQL connection")
        sent = self._pq.PQsendQuery(self._conn, sql_text.encode("utf-8"))
        if sent == 0:
            err = (self._pq.PQerrorMessage(self._conn) or b"").decode("utf-8", errors="replace").strip()
            raise HarnessInfrastructureError(f"PQsendQuery dispatch failed: {err}")

        rows: list[list[str | None]] = []
        first_err: tuple[str, str, str] | None = None
        while True:
            res = self._pq.PQgetResult(self._conn)
            if not res:
                break
            try:
                status = self._pq.PQresultStatus(res)
                if status == PGRES_TUPLES_OK:
                    ntup = self._pq.PQntuples(res)
                    nfld = self._pq.PQnfields(res)
                    for r_idx in range(ntup):
                        row: list[str | None] = []
                        for c_idx in range(nfld):
                            if self._pq.PQgetisnull(res, r_idx, c_idx):
                                row.append(None)
                            else:
                                ptr = self._pq.PQgetvalue(res, r_idx, c_idx)
                                length = self._pq.PQgetlength(res, r_idx, c_idx)
                                row.append(ctypes.string_at(ptr, length).decode("utf-8", errors="replace") if ptr else "")
                        rows.append(row)
                elif status not in (PGRES_EMPTY_QUERY, PGRES_COMMAND_OK, PGRES_NONFATAL_ERROR):
                    if first_err is None:
                        sev = (self._pq.PQresultErrorField(res, PG_DIAG_SEVERITY_NONLOCALIZED) or b"ERROR").decode("ascii", errors="replace")
                        st_code = (self._pq.PQresultErrorField(res, PG_DIAG_SQLSTATE) or b"").decode("ascii", errors="replace")
                        routine = (self._pq.PQresultErrorField(res, PG_DIAG_ROUTINE) or b"").decode("ascii", errors="replace")
                        prim = (self._pq.PQresultErrorField(res, PG_DIAG_MESSAGE_PRIMARY) or b"").decode("utf-8", errors="replace")
                        det = (self._pq.PQresultErrorField(res, PG_DIAG_MESSAGE_DETAIL) or b"").decode("utf-8", errors="replace")
                        raw_msg = (self._pq.PQresultErrorMessage(res) or b"").decode("utf-8", errors="replace").strip()
                        composed = f"{sev}: {st_code} [{routine}]: {prim}" + (f" ({det})" if det else "") + (f"\n{raw_msg}" if raw_msg else "")
                        first_err = (st_code or "XX000", composed, routine)
            finally:
                self._pq.PQclear(res)

        if self._pq.PQstatus(self._conn) != CONNECTION_OK:
            conn_err = (self._pq.PQerrorMessage(self._conn) or b"").decode("utf-8", errors="replace").strip()
            raise HarnessInfrastructureError(f"PostgreSQL connection dropped during execution: {conn_err}")

        if first_err is not None:
            return False, first_err[0], rows, first_err[1], first_err[2]
        return True, "00000", rows, "", ""

    def _reset_session_posture(self) -> None:
        search_sql = "SET search_path = tanpopo, pg_catalog;" if self._require_tanpopo_schema else "SET search_path = pg_catalog;"
        reset_sql = (
            "RESET SESSION AUTHORIZATION; "
            "RESET ROLE; "
            "RESET ALL; "
            "DISCARD TEMP; "
            f"{search_sql} "
            "SET client_min_messages = WARNING; "
            "SELECT session_user::text, current_user::text, "
            "COALESCE(current_setting('app.current_org_id', true), ''), "
            "COALESCE(current_setting('app.system_principal_tx', true), ''), "
            "COALESCE(current_setting('app.current_principal_id', true), ''), "
            "COALESCE(current_setting('app.migration_tx', true), ''), "
            "COALESCE(current_setting('app.is_instance_operator', true), '');"
        )
        ok, st, rows, err, _ = self._drain_query(reset_sql)
        tx_st = self._pq.PQtransactionStatus(self._conn)
        if not ok or tx_st != PQTRANS_IDLE or not rows:
            raise HarnessDefectError(f"Failed to restore clean idle PostgreSQL session (sqlstate={st}, tx={tx_st}): {err}")
        s_usr, c_usr, g_org, g_sys, g_prc, g_mig, g_iop = rows[-1]
        if s_usr != self.baseline_user or c_usr != self.baseline_user or any((g_org, g_sys, g_prc, g_mig, g_iop)):
            raise HarnessDefectError(
                f"PostgreSQL session state leak detected after reset: user=({s_usr}, {c_usr}), gucs=({g_org!r}, {g_sys!r}, {g_prc!r}, {g_mig!r}, {g_iop!r})"
            )

    def assert_idle_and_clean(self) -> None:
        if not self._conn or self._pq.PQstatus(self._conn) != CONNECTION_OK:
            raise HarnessInfrastructureError("PostgreSQL connection is not healthy")
        tx_st = self._pq.PQtransactionStatus(self._conn)
        if tx_st != PQTRANS_IDLE:
            raise HarnessDefectError(f"PostgreSQL session not PQTRANS_IDLE (got {tx_st})")
        self._reset_session_posture()

    def exec_script(self, sql_script: str) -> None:
        if self._pq.PQtransactionStatus(self._conn) != PQTRANS_IDLE:
            raise HarnessDefectError("exec_script called while PostgreSQL session was not PQTRANS_IDLE")
        ok, st, _, err, _ = self._drain_query(sql_script)
        tx_st = self._pq.PQtransactionStatus(self._conn)
        if not ok:
            if tx_st in (PQTRANS_INTRANS, PQTRANS_INERROR):
                self._drain_query("ROLLBACK;")
            raise HarnessDefectError(f"DDL/seed script failed with SQLSTATE {st}:\n{err}")
        if tx_st != PQTRANS_IDLE:
            self._drain_query("ROLLBACK;")
            raise HarnessDefectError(f"DDL/seed script left uncommitted transaction (tx={tx_st})")
        self._reset_session_posture()

    def run_raw(self, sql_text: str, *, allow_extra_sqlstates: set[str] | None = None) -> tuple[bool, str, str]:
        pre_tx = self._pq.PQtransactionStatus(self._conn)
        if pre_tx != PQTRANS_IDLE:
            raise HarnessDefectError(f"Pre-execution PostgreSQL session was not PQTRANS_IDLE (got {pre_tx})")

        ok, st, rows, err_msg, diag_routine = self._drain_query(sql_text)
        post_tx = self._pq.PQtransactionStatus(self._conn)

        if ok:
            if post_tx != PQTRANS_IDLE:
                self._drain_query("ROLLBACK;")
                self._reset_session_posture()
                raise HarnessDefectError(
                    f"SQL unit succeeded without closing transaction block (PQtransactionStatus={post_tx}):\n{sql_text[:240]}"
                )
            self._reset_session_posture()
            formatted = "\n".join("|".join("" if c is None else c for c in r) for r in rows)
            return True, "00000", formatted

        # Error path: deterministically roll back open/failed tx block and reset all session state FIRST
        if post_tx in (PQTRANS_INTRANS, PQTRANS_INERROR):
            ok_rb, st_rb, _, err_rb, _ = self._drain_query("ROLLBACK;")
            if not ok_rb or self._pq.PQtransactionStatus(self._conn) != PQTRANS_IDLE:
                raise HarnessInfrastructureError(f"Failed to ROLLBACK aborted PostgreSQL transaction ({st_rb}): {err_rb}")
        elif post_tx != PQTRANS_IDLE:
            raise HarnessInfrastructureError(f"Unexpected post-error PQtransactionStatus={post_tx}")
        self._reset_session_posture()

        if st.startswith(("08", "53", "55", "57", "58", "XX")) or st == "25P03":
            raise HarnessInfrastructureError(f"PostgreSQL infrastructure/timeout failure ({st}):\n{err_msg}")
        extra = allow_extra_sqlstates or set()
        if st == "22023" and "22023" not in extra and diag_routine != "exec_stmt_raise":
            raise HarnessDefectError(
                f"Non-contract PostgreSQL 22023 error (routine={diag_routine!r}) caught by harness firewall:\n{err_msg}\nSQL:\n{sql_text[:300]}"
            )
        allowed = BUSINESS_SQLSTATES | extra
        if st not in allowed:
            raise HarnessDefectError(f"Non-business SQLSTATE {st} caught by harness firewall:\n{err_msg}\nSQL:\n{sql_text[:300]}")
        return False, st, err_msg

    def query_ok(self, sql_text: str) -> str:
        ok, st, out = self.run_raw(sql_text)
        if not ok:
            raise HarnessDefectError(f"Expected SQL success, got SQLSTATE {st}:\n{out}\nSQL:\n{sql_text[:300]}")
        return out

    def rollback_sandbox(self) -> LibpqRollbackSandbox:
        return LibpqRollbackSandbox(self)

    def close(self) -> None:
        if self._conn:
            self._pq.PQfinish(self._conn)
            self._conn = None


_TX_CONTROL_STARTERS = frozenset({"BEGIN", "COMMIT", "ROLLBACK", "END", "START", "SAVEPOINT", "RELEASE"})


def _strip_sql_literals_and_comments(sql_text: str) -> str:
    """Replaces string literals, quoted identifiers, dollar-quoted bodies, and comments with spaces."""
    out: list[str] = []
    i, n = 0, len(sql_text)
    while i < n:
        ch = sql_text[i]
        two = sql_text[i : i + 2]
        if two == "--":
            j = sql_text.find("\n", i)
            if j == -1:
                break
            out.append("\n")
            i = j + 1
            continue
        if two == "/*":
            depth = 1
            i += 2
            while i < n and depth:
                if sql_text[i : i + 2] == "/*":
                    depth += 1
                    i += 2
                elif sql_text[i : i + 2] == "*/":
                    depth -= 1
                    i += 2
                else:
                    i += 1
            out.append(" ")
            continue
        if ch == "'":
            is_escape_string = i > 0 and sql_text[i - 1] in "Ee" and (i < 2 or not (sql_text[i - 2].isalnum() or sql_text[i - 2] == "_"))
            i += 1
            while i < n:
                c = sql_text[i]
                if is_escape_string and c == "\\":
                    i += 2
                    continue
                if c == "'":
                    if sql_text[i + 1 : i + 2] == "'":
                        i += 2
                        continue
                    i += 1
                    break
                i += 1
            out.append(" ")
            continue
        if ch == '"':
            i += 1
            while i < n:
                if sql_text[i] == '"':
                    if sql_text[i + 1 : i + 2] == '"':
                        i += 2
                        continue
                    i += 1
                    break
                i += 1
            out.append(" ")
            continue
        if ch == "$":
            m = re.match(r"\$([A-Za-z_][A-Za-z0-9_]*)?\$", sql_text[i:])
            if m:
                delim = m.group(0)
                j = sql_text.find(delim, i + len(delim))
                i = n if j == -1 else j + len(delim)
                out.append(" ")
                continue
        out.append(ch)
        i += 1
    return "".join(out)


def find_tx_control_keyword(sql_text: str) -> str | None:
    """Returns the transaction-control starter keyword opening any statement in sql_text, else None.

    Only statement-initial tokens (after stripping literals/comments/quoted identifiers) count, so
    transaction keywords inside string values or comments never trigger a false rejection.
    """
    cleaned = _strip_sql_literals_and_comments(sql_text)
    for segment in cleaned.split(";"):
        m = re.match(r"\s*([A-Za-z_]+)", segment)
        if m and m.group(1).upper() in _TX_CONTROL_STARTERS:
            return m.group(1).upper()
    return None


class LibpqRollbackSandbox:
    """Savepoint-isolated transaction sandbox with 0 trigger disabling and pre-execution tx-control rejection.

    Step bodies whose statements start with transaction-control keywords (BEGIN/COMMIT/ROLLBACK/END/START/
    SAVEPOINT/RELEASE, outside literals/comments) are rejected BEFORE any statement executes (AUDIT-PV71-F2);
    accepted steps run under a savepoint, post-step transaction state is verified, and __exit__ always rolls
    back, so accepted steps commit 0 mutations.
    """

    _CLEAR_LOCAL_STATE_SQL = (
        "RESET SESSION AUTHORIZATION; "
        "RESET ROLE; "
        "SELECT set_config('app.current_org_id', '', true), "
        "set_config('app.system_principal_tx', '', true), "
        "set_config('app.current_principal_id', '', true), "
        "set_config('app.migration_tx', '', true), "
        "set_config('app.is_instance_operator', '', true);"
    )

    def __init__(self, session: LibpqSession) -> None:
        self._s = session

    def __enter__(self) -> LibpqRollbackSandbox:
        if self._s._pq.PQtransactionStatus(self._s._conn) != PQTRANS_IDLE:
            raise HarnessDefectError("LibpqRollbackSandbox requires PQTRANS_IDLE on entry")
        ok, st, _, err, _ = self._s._drain_query("BEGIN;")
        if not ok or self._s._pq.PQtransactionStatus(self._s._conn) != PQTRANS_INTRANS:
            raise HarnessInfrastructureError(f"Failed to start sandbox BEGIN ({st}): {err}")
        return self

    def run_step(self, sql_body: str, *, rollback_step: bool = False) -> tuple[bool, str, str]:
        if self._s._pq.PQtransactionStatus(self._s._conn) != PQTRANS_INTRANS:
            raise HarnessDefectError("LibpqRollbackSandbox step called outside active PQTRANS_INTRANS")
        tx_kw = find_tx_control_keyword(sql_body)
        if tx_kw is not None:
            raise HarnessDefectError(
                f"LibpqRollbackSandbox rejects transaction-control starter {tx_kw!r} in step body before execution (AUDIT-PV71-F2):\n{sql_body[:300]}"
            )
        ok_sp, st_sp, _, err_sp, _ = self._s._drain_query("SAVEPOINT tp_sb_step;")
        if not ok_sp:
            raise HarnessInfrastructureError(f"Failed to create SAVEPOINT ({st_sp}): {err_sp}")

        ok, st, rows, err_msg, diag_routine = self._s._drain_query(sql_body)
        if ok:
            cleanup = (
                "ROLLBACK TO SAVEPOINT tp_sb_step; RELEASE SAVEPOINT tp_sb_step; "
                if rollback_step
                else "RELEASE SAVEPOINT tp_sb_step; "
            ) + self._CLEAR_LOCAL_STATE_SQL
            ok_cl, st_cl, _, err_cl, _ = self._s._drain_query(cleanup)
            if not ok_cl or self._s._pq.PQtransactionStatus(self._s._conn) != PQTRANS_INTRANS:
                raise HarnessDefectError(f"Sandbox post-step cleanup failed ({st_cl}): {err_cl}")
            formatted = "\n".join("|".join("" if c is None else c for c in r) for r in rows)
            return True, "00000", formatted

        ok_rb, st_rb, _, err_rb, _ = self._s._drain_query(
            "ROLLBACK TO SAVEPOINT tp_sb_step; RELEASE SAVEPOINT tp_sb_step; " + self._CLEAR_LOCAL_STATE_SQL
        )
        if not ok_rb or self._s._pq.PQtransactionStatus(self._s._conn) != PQTRANS_INTRANS:
            raise HarnessInfrastructureError(f"Failed to recover SAVEPOINT after step error ({st_rb}): {err_rb}")

        if st.startswith(("08", "53", "55", "57", "58", "XX")) or st == "25P03":
            raise HarnessInfrastructureError(f"PostgreSQL infrastructure/timeout failure in sandbox ({st}):\n{err_msg}")
        if st == "22023" and diag_routine != "exec_stmt_raise":
            raise HarnessDefectError(
                f"Non-contract PostgreSQL 22023 error (routine={diag_routine!r}) in sandbox firewall:\n{err_msg}\nSQL:\n{sql_body[:300]}"
            )
        if st not in BUSINESS_SQLSTATES:
            raise HarnessDefectError(f"Non-business SQLSTATE {st} in sandbox firewall:\n{err_msg}\nSQL:\n{sql_body[:300]}")
        return False, st, err_msg

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        if self._s._conn and self._s._pq.PQstatus(self._s._conn) == CONNECTION_OK:
            if self._s._pq.PQtransactionStatus(self._s._conn) in (PQTRANS_INTRANS, PQTRANS_INERROR):
                self._s._drain_query("ROLLBACK;")
            self._s._reset_session_posture()


NODE_WORKER_JS = r"""
const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const readline = require('readline');
const yaml = require(path.join(process.cwd(), 'web/console/node_modules/js-yaml'));
const Ajv = require(path.join(process.cwd(), 'web/console/node_modules/ajv'));
const addFormats = require(path.join(process.cwd(), 'web/console/node_modules/ajv-formats'));

const HTTP_METHODS = new Set(['get','post','put','patch','delete','options','head']);
function opsOf(file) {
  const doc = yaml.load(fs.readFileSync(file, 'utf8'));
  const ops = new Set();
  const opMeta = {};
  for (const [p, item] of Object.entries(doc.paths || {})) {
    for (const k of Object.keys(item || {})) {
      if (HTTP_METHODS.has(k.toLowerCase())) {
        const opKey = `${k.toUpperCase()} ${p}`;
        const opObj = item[k] || {};
        ops.add(opKey);
        opMeta[opKey] = {
          deprecated: Boolean(opObj.deprecated),
          lifecycle: opObj['x-tanpopo-lifecycle'] || '',
          has_410: Boolean(opObj.responses && opObj.responses['410']),
          description: opObj.description || ''
        };
      }
    }
  }
  return { doc, openapi: doc.openapi, ops, opMeta };
}

const rc9Admin = opsOf('openapi/admin-v1.yaml');
const tgtAdmin = opsOf('docs/teep/04-specifications/contracts/openapi/admin-v1-target.yaml');
const missingAdmin = [...rc9Admin.ops].filter(x => !tgtAdmin.ops.has(x));
if (missingAdmin.length > 0) throw new Error('Missing RC9 admin operations: ' + missingAdmin.join(', '));
if (tgtAdmin.doc.components.securitySchemes.AdminSessionCookie.name !== '__Host-tanpopo_session') {
  throw new Error('AdminSessionCookie.name must equal __Host-tanpopo_session');
}
const rc9Dp = opsOf('openapi/dataplane-v1.yaml');
const tgtDp = opsOf('docs/teep/04-specifications/contracts/openapi/dataplane-v1-target.yaml');
const retiredLegacyA2A = new Set(['GET /.well-known/agent.json', 'POST /a2a/tasks', 'GET /a2a/tasks/{taskId}', 'POST /a2a/tasks/{taskId}:cancel']);
const missingDp = [...rc9Dp.ops].filter(x => !tgtDp.ops.has(x) && !retiredLegacyA2A.has(x));
if (missingDp.length > 0) throw new Error('Missing RC9 dataplane operations: ' + missingDp.join(', '));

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

const doc12 = fs.readFileSync('docs/teep/04-specifications/12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md', 'utf8');
const courierBlocks = [...doc12.matchAll(/```json\n([\s\S]*?)```/g)].map(m => JSON.parse(m[1]));
if (courierBlocks.length !== 3) throw new Error('Expected 3 JSON courier examples in DOC-12, found ' + courierBlocks.length);
const vCourier = validators['rate-card-v3-and-courier-v1.schema.json'];
for (const cb of courierBlocks) {
  if (!vCourier(cb)) throw new Error('DOC-12 courier block failed schema: ' + JSON.stringify(vCourier.errors));
}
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
  signatures: [{ key_id: 'root_2026', role: 'OFFICIAL_ROOT', alg: 'Ed25519', signed_at_utc: '2026-12-01T00:00:00Z', sig_base64: 'A'.repeat(85) + 'A==' }]
};
if (!vTpkg(validTpkg)) throw new Error('Valid .tpkg failed schema: ' + JSON.stringify(vTpkg.errors));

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

function keyFromSeedHex(seedHex) {
  const seed = Buffer.from(seedHex, 'hex');
  if (seed.length !== 32) throw new Error('Expected 32-byte seed, got ' + seed.length);
  const pkcs8Prefix = Buffer.from('302e020100300506032b657004220420', 'hex');
  const priv = crypto.createPrivateKey({ key: Buffer.concat([pkcs8Prefix, seed]), format: 'der', type: 'pkcs8' });
  const pubSpki = crypto.createPublicKey(priv).export({ type: 'spki', format: 'der' });
  const rawPub = pubSpki.subarray(pubSpki.length - 32);
  return { priv, pubkey_b64: rawPub.toString('base64') };
}

function pubFromRawB64(rawB64) {
  const raw = Buffer.from(rawB64, 'base64');
  if (raw.length !== 32) throw new Error('Expected 32-byte Ed25519 pubkey, got ' + raw.length);
  const spkiPrefix = Buffer.from('302a300506032b6570032100', 'hex');
  return crypto.createPublicKey({ key: Buffer.concat([spkiPrefix, raw]), format: 'der', type: 'spki' });
}

function canonicalJcs(obj) {
  if (obj === null || typeof obj !== 'object') return JSON.stringify(obj);
  if (Array.isArray(obj)) return '[' + obj.map(canonicalJcs).join(',') + ']';
  const keys = Object.keys(obj).sort();
  return '{' + keys.map(k => JSON.stringify(k) + ':' + canonicalJcs(obj[k])).join(',') + '}';
}

function unsignedEntryObj(e) {
  return {
    ed25519_key_id: e.ed25519_key_id,
    instance_id: e.instance_id,
    max_fenced_generation: e.max_fenced_generation,
    occurred_at_ms: e.occurred_at_ms,
    org_id_digest: e.org_id_digest,
    payload_jcs: e.payload_jcs || {},
    prev_entry_sha256: e.prev_entry_sha256,
    project_id_digest: e.project_id_digest === undefined ? null : e.project_id_digest,
    target_ref_digest: e.target_ref_digest,
    tombstone_kind: e.tombstone_kind,
    witness_seq: e.witness_seq
  };
}

function evalAjvVector(vid, p) {
  if (vid === 'CTV-SEC-03') {
    const bad1Sig = JSON.parse(JSON.stringify(courierBlocks[2]));
    bad1Sig.cosignatures = bad1Sig.cosignatures.slice(0, p.cosignatures_count);
    const oneSigValid = Boolean(vCourier(bad1Sig));
    const badSameRole = JSON.parse(JSON.stringify(courierBlocks[2]));
    if (p.single_role_override !== null) {
      for (const cs of badSameRole.cosignatures) cs.role = p.single_role_override;
    }
    const sameRoleValid = Boolean(vCourier(badSameRole));
    return {
      one_sig_schema_valid: oneSigValid,
      same_role_schema_valid: sameRoleValid,
      error_code: (!oneSigValid && !sameRoleValid) ? 'fleet_courier_replay_or_audience_mismatch' : 'invalid_request_payload'
    };
  }
  if (vid === 'CTV-SEC-09') {
    const c0Probe = JSON.parse(JSON.stringify(courierBlocks[2]));
    c0Probe.cosignatures[0].role = p.c0_role;
    c0Probe.cosignatures[0].key_id = p.c0_key_id;
    c0Probe.cosignatures[1].role = (p.c0_role === 'SECURITY_REVIEWER') ? 'OPERATOR' : 'SECURITY_REVIEWER';
    c0Probe.cosignatures[1].key_id = (p.c0_role === 'SECURITY_REVIEWER') ? 'hub_sre_root_9' : 'hub_ciso_root_9';
    const c0Valid = Boolean(vCourier(c0Probe));

    const c1Probe = JSON.parse(JSON.stringify(courierBlocks[2]));
    c1Probe.cosignatures[0].role = (p.c1_role === 'OPERATOR') ? 'SECURITY_REVIEWER' : 'OPERATOR';
    c1Probe.cosignatures[0].key_id = (p.c1_role === 'OPERATOR') ? 'hub_ciso_root_9' : 'hub_sre_root_9';
    c1Probe.cosignatures[1].role = p.c1_role;
    c1Probe.cosignatures[1].key_id = p.c1_key_id;
    const c1Valid = Boolean(vCourier(c1Probe));

    const badDupKey = JSON.parse(JSON.stringify(courierBlocks[2]));
    badDupKey.cosignatures[0].role = p.c0_role;
    badDupKey.cosignatures[0].key_id = p.c0_key_id;
    badDupKey.cosignatures[1].role = p.c1_role;
    badDupKey.cosignatures[1].key_id = p.c1_key_id;
    const dupKeyValid = Boolean(vCourier(badDupKey));
    return {
      cosig_0_valid: c0Valid,
      cosig_1_valid: c1Valid,
      schema_valid: dupKeyValid,
      error_code: !dupKeyValid ? 'fleet_courier_replay_or_audience_mismatch' : 'invalid_request_payload'
    };
  }
  if (vid === 'CTV-SEC-05') {
    let allBadPathsRej = p.bad_paths.length > 0;
    for (const bp of p.bad_paths) {
      const b = JSON.parse(JSON.stringify(validTpkg));
      b.files[0].path = bp;
      if (vTpkg(b)) allBadPathsRej = false;
    }
    const bHdr = JSON.parse(JSON.stringify(validTpkg));
    bHdr.permissions.secret_slots[0].header_or_param_name = p.forbidden_secret_header;
    const hostRej = !vTpkg(bHdr);
    const bRtr = JSON.parse(JSON.stringify(validTpkg));
    bRtr.category = p.routing_category;
    bRtr.permissions.secret_slots = [];
    bRtr.permissions.network_egress.allowed_hosts = p.routing_allowed_hosts.filter(Boolean);
    const rtrRej = !vTpkg(bRtr);
    return {
      bad_paths_rejected: allBadPathsRej,
      host_header_slot_rejected: hostRej,
      routing_egress_rejected: rtrRej,
      error_code: (allBadPathsRej && hostRej && rtrRej) ? 'tpkg_merkle_or_signature_invalid' : 'invalid_request_payload'
    };
  }
  if (vid === 'CTV-SEC-06') {
    const bProtoUi = JSON.parse(JSON.stringify(validUi));
    bProtoUi.contributions[0].root_nodes[0].bind_path = p.bad_bind_path;
    const protoRej = !vUi(bProtoUi);
    let nested = leafField;
    for (let d = p.section_nesting_depth; d >= 1; d--) {
      nested = { id: 'sec_d' + d, node_type: 'section', i18n_key: 'ext.sec_' + d, children: [nested] };
    }
    const bDepthUi = JSON.parse(JSON.stringify(validUi));
    bDepthUi.contributions[0].root_nodes = [nested];
    const depthRej = !vUi(bDepthUi);
    return {
      proto_bind_rejected: protoRej,
      depth_5_rejected: depthRej,
      error_code: (protoRej && depthRej) ? 'invalid_declarative_ui_schema' : 'invalid_request_payload'
    };
  }
  if (vid === 'CTV-SEC-10') {
    const bHostUi = JSON.parse(JSON.stringify(validUi));
    bHostUi.actions[0].endpoint_path = p.bad_endpoint_path;
    const hostUiRej = !vUi(bHostUi);
    const bNoConfUi = JSON.parse(JSON.stringify(validUi));
    if (p.mutating_without_confirm) delete bNoConfUi.actions[0].confirm_dialog_i18n_key;
    const noConfRej = !vUi(bNoConfUi);
    return {
      host_route_rejected: hostUiRej,
      missing_confirm_rejected: noConfRej,
      error_code: (hostUiRej && noConfRej) ? 'invalid_declarative_ui_schema' : 'invalid_request_payload'
    };
  }
  if (vid === 'CTV-SEC-11') {
    const bSecWs = JSON.parse(JSON.stringify(validWs));
    bSecWs.spec.projects[0].display_name = p.embedded_expr_secret;
    const embSecRej = !vGitops(bSecWs);
    const bUrlWs = JSON.parse(JSON.stringify(validWs));
    bUrlWs.spec.connections[0].endpoint_url = p.bad_url;
    const urlRej = !vGitops(bUrlWs);
    const bSpoofPkg = JSON.parse(JSON.stringify(validTpkg));
    bSpoofPkg.package_id = p.spoofed_first_party_pkg;
    bSpoofPkg.signatures[0].role = p.spoofed_signer_role;
    const pkgRej = !vTpkg(bSpoofPkg);
    return {
      embedded_secret_rejected: embSecRej,
      userinfo_url_rejected: urlRej,
      spoofed_first_party_pkg_rejected: pkgRej,
      error_code: (embSecRej && urlRej && pkgRej) ? 'gitops_secret_literal_detected' : 'invalid_request_payload'
    };
  }
  throw new Error('Unknown Ajv vector ' + vid);
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on('line', (line) => {
  if (!line.trim()) return;
  try {
    const req = JSON.parse(line);
    if (req.action === 'summary') {
      process.stdout.write(JSON.stringify({
        ok: true,
        summary: {
          admin_target_openapi: tgtAdmin.openapi,
          admin_rc9_ops: rc9Admin.ops.size,
          admin_target_ops: tgtAdmin.ops.size,
          dataplane_target_openapi: tgtDp.openapi,
          dataplane_rc9_ops: rc9Dp.ops.size,
          dataplane_target_ops: tgtDp.ops.size,
          compiled_json_schemas: schemaFiles.length,
          executed_ajv_vector_count: 6
        },
        dp_op_meta: tgtDp.opMeta
      }) + '\n');
    } else if (req.action === 'eval_ajv') {
      process.stdout.write(JSON.stringify({ ok: true, res: evalAjvVector(req.vid, req.params) }) + '\n');
    } else if (req.action === 'derive_keys') {
      const out = {};
      for (const [name, seedHex] of Object.entries(req.seeds)) {
        out[name] = { seed_hex: seedHex, pubkey_b64: keyFromSeedHex(seedHex).pubkey_b64 };
      }
      process.stdout.write(JSON.stringify({ ok: true, res: out }) + '\n');
    } else if (req.action === 'sign_entry') {
      const unsigned = unsignedEntryObj(req.entry);
      const preimage = Buffer.concat([
        Buffer.from('tanpopo:tombstone-witness:v1\x00', 'utf8'),
        Buffer.from(canonicalJcs(unsigned), 'utf8')
      ]);
      const sigB64 = req.override_sig_b64 || crypto.sign(null, preimage, keyFromSeedHex(req.seed_hex).priv).toString('base64');
      const signedObj = Object.assign({}, unsigned, { ed25519_sig_b64: sigB64 });
      let popSigB64 = null;
      if (req.pop_seed_hex || req.override_pop_sig_b64) {
        popSigB64 = req.override_pop_sig_b64 || crypto.sign(null, preimage, keyFromSeedHex(req.pop_seed_hex).priv).toString('base64');
        signedObj.new_key_pop_sig_b64 = popSigB64;
      }
      const signedJcs = canonicalJcs(signedObj);
      const entrySha256 = crypto.createHash('sha256').update(signedJcs, 'utf8').digest('hex');
      process.stdout.write(JSON.stringify({ ok: true, res: { sig_b64: sigB64, pop_sig_b64: popSigB64, signed_jcs: signedJcs, entry_jcs_sha256: entrySha256 } }) + '\n');
    } else if (req.action === 'sign_quorum_cosig') {
      const k = keyFromSeedHex(req.seed_hex);
      const msg = Buffer.concat([
        Buffer.from('tanpopo:tombstone-witness-quorum:v1\x00', 'utf8'),
        Buffer.from(`${req.instance_id}:${req.witness_seq}:${req.prev_entry_sha256}:${req.compromised_key_id}:${req.new_key_id}:${req.new_pubkey_b64}`, 'utf8')
      ]);
      const sigB64 = crypto.sign(null, msg, k.priv).toString('base64');
      process.stdout.write(JSON.stringify({ ok: true, res: { pubkey_b64: k.pubkey_b64, sig_b64: sigB64 } }) + '\n');
    } else if (req.action === 'sign_verify_jws_card') {
      const k = keyFromSeedHex(req.seed_hex);
      const cardJcs = canonicalJcs(req.card);
      const cardSha = crypto.createHash('sha256').update(cardJcs, 'utf8').digest('hex');
      const headerB64u = Buffer.from(canonicalJcs({ alg: 'EdDSA', typ: 'JWS' }), 'utf8').toString('base64url');
      const payloadB64u = Buffer.from(cardJcs, 'utf8').toString('base64url');
      const signingInput = Buffer.from(`${headerB64u}.${payloadB64u}`, 'ascii');
      const sig = crypto.sign(null, signingInput, k.priv);
      const ok = crypto.verify(null, signingInput, pubFromRawB64(k.pubkey_b64), sig);
      const tamperedOk = crypto.verify(null, Buffer.from(`${headerB64u}.${payloadB64u}x`, 'ascii'), pubFromRawB64(k.pubkey_b64), sig);
      process.stdout.write(JSON.stringify({ ok: true, res: { verified: ok && !tamperedOk, signer_pubkey_b64: k.pubkey_b64, agent_card_jws_payload_sha256: cardSha } }) + '\n');
    } else if (req.action === 'verify_chain') {
      const { journal, tip_anchor: tipAnchor, db_applied_seq: dbAppliedSeq, orgs_count: orgsCount, mirror_journal: mirrorJournal } = req;
      if (dbAppliedSeq < 0) {
        process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: 'ERR_INVALID_DB_APPLIED_SEQ', resurrected_count: 0 } }) + '\n');
        return;
      }
      if (orgsCount <= 0 && journal.some(e => e.org_id_digest !== 'SYSTEM')) {
        process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: 'ERR_WITNESS_ORPHAN_TENANT_JOURNAL', resurrected_count: 0 } }) + '\n');
        return;
      }
      if (!tipAnchor) {
        if (orgsCount > 0 || dbAppliedSeq > 0) {
          process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: 'ERR_MISSING_WITNESS_FRESHNESS_ANCHOR', resurrected_count: 0 } }) + '\n');
        } else {
          process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 200, replayed_seqs: [], resurrected_count: 0 } }) + '\n');
        }
        return;
      }
      const hwm = Math.max(dbAppliedSeq, tipAnchor.min_required_seq);
      const headSeq = journal.length > 0 ? journal[journal.length - 1].witness_seq : 0;
      if (headSeq < hwm) {
        process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: 'ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR', resurrected_count: 0 } }) + '\n');
        return;
      }
      let activeKeyId = null;
      let activePubB64 = null;
      let quorumPubs = [];
      let prevSha = '0'.repeat(64);
      for (let i = 0; i < journal.length; i++) {
        const wantSeq = i + 1;
        const e = journal[i];
        if (e.witness_seq !== wantSeq) {
          process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_WITNESS_SEQUENCE_GAP: want ${wantSeq} got ${e.witness_seq}`, resurrected_count: 0 } }) + '\n');
          return;
        }
        if (e.prev_entry_sha256 !== prevSha || (mirrorJournal && mirrorJournal[i] && mirrorJournal[i].entry_jcs_sha256 !== e.entry_jcs_sha256)) {
          process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_WITNESS_FORK_DETECTED at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
          return;
        }
        if (wantSeq === 1) {
          activeKeyId = e.ed25519_key_id;
          activePubB64 = e.payload_jcs.ed25519_pubkey_b64;
          quorumPubs = e.payload_jcs.root_recovery_quorum_pubkeys || [];
        }
        const unsigned = unsignedEntryObj(e);
        const preimage = Buffer.concat([
          Buffer.from('tanpopo:tombstone-witness:v1\x00', 'utf8'),
          Buffer.from(canonicalJcs(unsigned), 'utf8')
        ]);
        const signedObj = Object.assign({}, unsigned, { ed25519_sig_b64: e.ed25519_sig_b64 });
        if (e.tombstone_kind === 'WITNESS_KEY_EMERGENCY_RECOVERY') {
          const cosigs = e.payload_jcs.quorum_cosignatures || [];
          const seen = new Set();
          for (const cs of cosigs) {
            if (!quorumPubs.includes(cs.pubkey_b64) || seen.has(cs.pubkey_b64)) {
              process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
              return;
            }
            const qMsg = Buffer.concat([
              Buffer.from('tanpopo:tombstone-witness-quorum:v1\x00', 'utf8'),
              Buffer.from(`${e.instance_id}:${e.witness_seq}:${e.prev_entry_sha256}:${e.payload_jcs.compromised_key_id}:${e.payload_jcs.new_ed25519_key_id}:${e.payload_jcs.new_ed25519_pubkey_b64}`, 'utf8')
            ]);
            if (!crypto.verify(null, qMsg, pubFromRawB64(cs.pubkey_b64), Buffer.from(cs.sig_b64, 'base64'))) {
              process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
              return;
            }
            seen.add(cs.pubkey_b64);
          }
          if (seen.size < 2 || !e.new_key_pop_sig_b64) {
            process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
            return;
          }
          const primaryOk = crypto.verify(null, preimage, pubFromRawB64(cosigs[0].pubkey_b64), Buffer.from(e.ed25519_sig_b64, 'base64'));
          const popOk = crypto.verify(null, preimage, pubFromRawB64(e.payload_jcs.new_ed25519_pubkey_b64), Buffer.from(e.new_key_pop_sig_b64, 'base64'));
          if (!primaryOk || !popOk) {
            process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
            return;
          }
          signedObj.new_key_pop_sig_b64 = e.new_key_pop_sig_b64;
        } else {
          if (e.ed25519_key_id !== activeKeyId) {
            process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
            return;
          }
          if (!crypto.verify(null, preimage, pubFromRawB64(activePubB64), Buffer.from(e.ed25519_sig_b64, 'base64'))) {
            process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
            return;
          }
          if (e.tombstone_kind === 'WITNESS_KEY_ROTATED') {
            if (!e.new_key_pop_sig_b64 || !crypto.verify(null, preimage, pubFromRawB64(e.payload_jcs.new_ed25519_pubkey_b64), Buffer.from(e.new_key_pop_sig_b64, 'base64'))) {
              process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
              return;
            }
            signedObj.new_key_pop_sig_b64 = e.new_key_pop_sig_b64;
          }
        }
        const calcSha = crypto.createHash('sha256').update(canonicalJcs(signedObj), 'utf8').digest('hex');
        if (calcSha !== e.entry_jcs_sha256 || (tipAnchor.min_required_seq === wantSeq && tipAnchor.min_required_head_sha256 !== e.entry_jcs_sha256)) {
          process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 503, error: `ERR_WITNESS_FORK_DETECTED at seq ${wantSeq}`, resurrected_count: 0 } }) + '\n');
          return;
        }
        if (e.tombstone_kind === 'WITNESS_KEY_ROTATED' || e.tombstone_kind === 'WITNESS_KEY_EMERGENCY_RECOVERY') {
          activeKeyId = e.payload_jcs.new_ed25519_key_id;
          activePubB64 = e.payload_jcs.new_ed25519_pubkey_b64;
        }
        prevSha = e.entry_jcs_sha256;
      }
      const replayed = [];
      for (let s = dbAppliedSeq + 1; s <= headSeq; s++) replayed.push(s);
      process.stdout.write(JSON.stringify({ ok: true, res: { readyz_http: 200, replayed_seqs: replayed, active_key_id_after_replay: activeKeyId, resurrected_count: 0 } }) + '\n');
    } else {
      throw new Error('Unknown action: ' + req.action);
    }
  } catch (err) {
    process.stdout.write(JSON.stringify({ ok: false, error: String(err && err.message || err) }) + '\n');
  }
});
"""


class NodeWorker:
    """Persistent Node.js worker for Ajv JSON Schemas, OpenAPI AST, and Ed25519/JCS oracle.

    Pass 11 (P10-05): stdout is pumped by a daemon reader thread into a
    queue so every call is bounded by a timeout (default 120s,
    TANPOPO_NODEWORKER_TIMEOUT_S) instead of blocking forever on
    readline() behind the CI job timeout. A timeout is a fatal
    infrastructure failure — the run aborts fail-closed rather than
    risking response desynchronization."""

    def __init__(self, repo_root: Path) -> None:
        self._proc = subprocess.Popen(
            ["node", "-e", NODE_WORKER_JS],
            cwd=str(repo_root),
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            bufsize=1,
        )
        try:
            self._timeout_s = max(1.0, float(os.environ.get("TANPOPO_NODEWORKER_TIMEOUT_S", "120")))
        except ValueError:
            self._timeout_s = 120.0
        self._responses: queue.Queue[str | None] = queue.Queue()
        self._reader = threading.Thread(target=self._pump_stdout, name="nodeworker-stdout", daemon=True)
        self._reader.start()

    def _pump_stdout(self) -> None:
        try:
            if self._proc.stdout is not None:
                while True:
                    line = self._proc.stdout.readline()
                    if not line:
                        break
                    self._responses.put(line)
        except (OSError, ValueError):
            pass
        finally:
            self._responses.put(None)

    def call(self, action: str, **payload: Any) -> Any:
        if self._proc.stdin is None or self._proc.stdout is None or self._proc.poll() is not None:
            raise HarnessInfrastructureError("NodeWorker subprocess is not running")
        try:
            self._proc.stdin.write(json.dumps({"action": action, **payload}) + "\n")
            self._proc.stdin.flush()
        except OSError as exc:
            raise HarnessInfrastructureError(f"NodeWorker IPC pipe failure ({action}): {exc}") from exc
        try:
            line = self._responses.get(timeout=self._timeout_s)
        except queue.Empty as exc:
            raise HarnessInfrastructureError(
                f"NodeWorker call ({action}) timed out after {self._timeout_s}s (P10-05 bounded IPC)"
            ) from exc
        if not line:
            err = self._proc.stderr.read() if self._proc.stderr else ""
            raise HarnessInfrastructureError(f"NodeWorker exited unexpectedly: {err}")
        try:
            resp = json.loads(line)
        except json.JSONDecodeError as exc:
            raise HarnessInfrastructureError(f"Malformed JSON from NodeWorker ({action}): {line!r}") from exc
        if not resp.get("ok"):
            raise HarnessDefectError(f"NodeWorker error ({action}): {resp.get('error')}")
        return resp.get("res") if "res" in resp else resp

    def close(self) -> None:
        if self._proc.poll() is None:
            if self._proc.stdin:
                self._proc.stdin.close()
            self._proc.terminate()
            self._proc.wait(timeout=5)


def sha_hex(s: str) -> str:
    return hashlib.sha256(s.encode("utf-8")).hexdigest()


def compute_tpkg_merkle_tree(ws_files: Any) -> tuple[str | None, list[str]]:
    entries = []
    excluded: list[str] = []
    for raw_path, meta in ws_files.items():
        norm_path = raw_path.replace("\\", "/")
        base = norm_path.rsplit("/", 1)[-1]
        enc = meta["encoding"]
        data_val = meta["data"]
        mode = meta["mode"]
        if enc not in ("hex", "utf8") or mode not in ("TEXT_UTF8_LF", "BINARY_VERBATIM") or not isinstance(data_val, str):
            return None, []
        if enc == "hex":
            if len(data_val) % 2 != 0 or not re.fullmatch(r"[0-9a-fA-F]*", data_val):
                return None, []
            raw_bytes = bytes.fromhex(data_val)
        else:
            raw_bytes = data_val.encode("utf-8")
        if base == ".DS_Store" or norm_path.endswith(".c"):
            excluded.append(norm_path)
            continue
        norm_bytes = raw_bytes.replace(b"\r\n", b"\n") if mode == "TEXT_UTF8_LF" else raw_bytes
        entries.append({
            "mode": mode,
            "path": norm_path,
            "sha256": hashlib.sha256(norm_bytes).hexdigest(),
            "size": len(norm_bytes),
        })
    entries.sort(key=lambda x: x["path"])
    jcs = json.dumps(entries, separators=(",", ":"), sort_keys=True).encode("utf-8")
    return hashlib.sha256(jcs).hexdigest(), sorted(excluded)


def eval_non_sql_vector(
    vid: str,
    suite: str,
    inp: Any,
    ledger: ExecutionLedger,
    node_worker: NodeWorker,
    dp_op_meta: dict[str, dict[str, Any]],
) -> dict[str, Any]:
    """Evaluates Ajv JSON Schema, OpenAPI 3.1 AST, and Reference Model vectors with 0 dead reads."""
    if vid == "CTV-SEC-03":
        ledger.record(vid, "AJV_JSON_SCHEMA")
        return node_worker.call(
            "eval_ajv",
            vid=vid,
            params={
                "cosignatures_count": inp["cosignatures_count"],
                "single_role_override": inp["single_role_override"],
            },
        )
    if vid == "CTV-SEC-05":
        ledger.record(vid, "AJV_JSON_SCHEMA")
        return node_worker.call(
            "eval_ajv",
            vid=vid,
            params={
                "bad_paths": list(inp["bad_paths"]),
                "forbidden_secret_header": inp["forbidden_secret_header"],
                "routing_category": inp["routing_category"],
                "routing_allowed_hosts": list(inp["routing_allowed_hosts"]),
            },
        )
    if vid == "CTV-SEC-06":
        ledger.record(vid, "AJV_JSON_SCHEMA")
        return node_worker.call(
            "eval_ajv",
            vid=vid,
            params={
                "bad_bind_path": inp["bad_bind_path"],
                "section_nesting_depth": inp["section_nesting_depth"],
            },
        )
    if vid == "CTV-SEC-09":
        ledger.record(vid, "AJV_JSON_SCHEMA")
        c0 = inp["cosig_0"]
        c1 = inp["cosig_1"]
        return node_worker.call(
            "eval_ajv",
            vid=vid,
            params={
                "c0_role": c0["role"],
                "c0_key_id": c0["key_id"],
                "c1_role": c1["role"],
                "c1_key_id": c1["key_id"],
            },
        )
    if vid == "CTV-SEC-10":
        ledger.record(vid, "AJV_JSON_SCHEMA")
        return node_worker.call(
            "eval_ajv",
            vid=vid,
            params={
                "bad_endpoint_path": inp["bad_endpoint_path"],
                "mutating_without_confirm": inp["mutating_without_confirm"],
            },
        )
    if vid == "CTV-SEC-11":
        ledger.record(vid, "AJV_JSON_SCHEMA")
        return node_worker.call(
            "eval_ajv",
            vid=vid,
            params={
                "embedded_expr_secret": inp["embedded_expr_secret"],
                "bad_url": inp["bad_url"],
                "spoofed_first_party_pkg": inp["spoofed_first_party_pkg"],
                "spoofed_signer_role": inp["spoofed_signer_role"],
            },
        )

    if suite == "MEDIA_USAGE_BRIDGE":
        ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
        abi_ver = inp["abi_version"]
        if abi_ver not in ("1.0", "1.1"):
            return {"accepted": False, "error_code": "invalid_request_payload", "http_status": 400}
        if "audio_input_seconds_bits_hex" in inp:
            bits_hex = inp["audio_input_seconds_bits_hex"]
            if not isinstance(bits_hex, str) or not re.fullmatch(r"[0-9a-fA-F]{16}", bits_hex):
                return {"accepted": False, "error_code": "invalid_request_payload", "http_status": 400}
            raw_bits = bytes.fromhex(bits_hex)
            sec_val = struct.unpack(">d", raw_bits)[0]
            bits_u64 = struct.unpack(">Q", raw_bits)[0]
            millis_val = inp["audio_input_millis"]
        elif "audio_input_seconds" in inp:
            sec_val = float(inp["audio_input_seconds"])
            bits_u64 = struct.unpack(">Q", struct.pack(">d", sec_val))[0]
            millis_val = inp["audio_input_millis"]
        else:
            sec_val = float(inp["audio_output_seconds"])
            bits_u64 = struct.unpack(">Q", struct.pack(">d", sec_val))[0]
            millis_val = inp["audio_output_millis"]

        if millis_val < 0 or millis_val > 86_400_000:
            return {"accepted": False, "error_code": "invalid_legacy_audio_duration", "http_status": 502}
        if abi_ver == "1.1":
            if bits_u64 != 0:
                return {"accepted": False, "error_code": "deprecated_float_media_usage", "http_status": 502}
            return {"accepted": True, "normalized_audio_input_millis": millis_val, "finops_float_fields_passed": 0}
        if sec_val > 0.0 and millis_val > 0:
            return {"accepted": False, "error_code": "ambiguous_dual_audio_fields", "http_status": 502}
        if not math.isfinite(sec_val) or sec_val < 0.0 or sec_val > 86400.0:
            return {"accepted": False, "error_code": "invalid_legacy_audio_duration", "http_status": 502}
        norm_ms = millis_val if sec_val == 0.0 and millis_val > 0 else int((Decimal(str(sec_val)) * Decimal(1000)).to_integral_value(rounding=ROUND_HALF_EVEN))
        return {
            "accepted": True,
            "normalized_audio_input_millis": norm_ms,
            "finops_float_fields_passed": 0,
            "telemetry_warning": "DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE",
        }

    if suite == "BUDGET_LEASE_RECOVERY":
        ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
        if vid == "CTV-LSE-01":
            cap = inp["hard_cap_micros"]
            sl = inp["pod_slice_micros"]
            unck = inp["uncheckpointed_admitted_micros"]
            ev = inp["event"]
            if ev != "POD_SIGKILL_TTL_EXPIRED" or not (0 <= unck <= sl <= cap):
                return {"conservation_holds": False, "state": "INVALID_EVENT_OR_SLICE"}
            unalloc = cap - sl
            reclaimed = 0
            quarantined = sl
            headroom = sl - unck
            return {
                "unallocated_remaining_micros": unalloc,
                "reclaimed_to_unallocated_micros": reclaimed,
                "quarantined_uncertain_micros": quarantined,
                "uncertain_headroom_micros": headroom,
                "conservation_holds": (unalloc + reclaimed + quarantined == cap),
                "state": "EXPIRED_UNCERTAIN_QUARANTINED",
            }
        if vid == "CTV-LSE-02":
            cur_ep = inp["current_epoch"]
            hol_ep = inp["holder_epoch"]
            op = inp["op"]
            if hol_ep < cur_ep and op in {"RENEW", "SURRENDER"}:
                return {"accepted": False, "error_code": "stale_budget_lease_fencing_epoch", "http_status": 409}
            return {"accepted": True}
        if vid == "CTV-LSE-03":
            v_sl = inp["valkey_slice_micros"]
            ck = inp["sql_checkpointed_micros"]
            lost = inp["unreplicated_lost_micros"]
            old_r = inp["old_run_id"]
            new_r = inp["new_run_id"]
            quarantined = v_sl - ck if old_r != new_r else 0
            overrun = max(0, (ck + lost) - v_sl)
            return {
                "lua_error": "ERR_VALKEY_RUN_ID_CHANGED_FENCED" if old_r != new_r else "OK",
                "quarantined_micros": quarantined,
                "unauthorized_overrun_micros": overrun,
                "conservation_holds": (ck + quarantined == v_sl and lost <= quarantined and overrun == 0),
            }
        if vid == "CTV-LSE-04":
            q_sl = inp["quarantined_slice_micros"]
            actual = inp["late_incurred_actual_micros"]
            absorbed = min(q_sl, actual)
            carry = max(0, actual - q_sl)
            return {
                "absorbed_by_quarantine_micros": absorbed,
                "negative_carryover_micros": carry,
                "conservation_holds": (absorbed + carry == actual),
            }

    if suite == "TPKG_JCS_MERKLE":
        ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
        if vid == "CTV-TPKG-01":
            ws_obj = inp["workspaces"]
            merkles: list[str] = []
            excluded_per_ws: list[str] = []
            for ws_name in sorted(ws_obj.keys()):
                m_hex, excl = compute_tpkg_merkle_tree(ws_obj[ws_name])
                if m_hex is None:
                    return {
                        "cross_os_match": False,
                        "canonical_tree_merkle_sha256": "",
                        "excluded_noise": [],
                        "error_code": "tpkg_merkle_or_signature_invalid",
                    }
                merkles.append(m_hex)
                excluded_per_ws.extend(excl)
            mac_ws = ws_obj["macos_reordered_ds_store"]
            if not mac_ws[".DS_Store"]["data"] or not mac_ws["src/adapter.c"]["data"]:
                return {"cross_os_match": False, "canonical_tree_merkle_sha256": "", "excluded_noise": []}
            return {
                "cross_os_match": len(set(merkles)) == 1 and len(merkles) >= 3,
                "canonical_tree_merkle_sha256": merkles[0],
                "excluded_noise": sorted(set(excluded_per_ws)),
            }
        if vid == "CTV-TPKG-02":
            fpath = inp["file"]
            mode = inp["mode"]
            orig_hex = inp["content_hex"]
            t_idx = inp["tamper_byte_index"]
            t_mask = inp["tamper_xor_mask"]
            orig_merkle, _ = compute_tpkg_merkle_tree({fpath: {"encoding": "hex", "data": orig_hex, "mode": mode}})
            if orig_merkle is None:
                return {
                    "accepted": False,
                    "error_code": "invalid_request_payload",
                    "disk_bytes_written": 0,
                    "original_tree_merkle_sha256": "",
                    "tampered_tree_merkle_sha256": "",
                }
            raw = bytearray(bytes.fromhex(orig_hex))
            if t_idx < 0 or t_idx >= len(raw) or t_mask <= 0:
                return {"accepted": True, "error_code": "invalid_request_payload", "disk_bytes_written": len(raw)}
            raw[t_idx] ^= t_mask
            tampered_merkle, _ = compute_tpkg_merkle_tree({fpath: {"encoding": "hex", "data": bytes(raw).hex(), "mode": mode}})
            assert tampered_merkle is not None
            return {
                "accepted": tampered_merkle == orig_merkle,
                "error_code": "tpkg_merkle_or_signature_invalid",
                "disk_bytes_written": len(raw) if tampered_merkle == orig_merkle else 0,
                "original_tree_merkle_sha256": orig_merkle,
                "tampered_tree_merkle_sha256": tampered_merkle,
            }
        if vid == "CTV-TPKG-03":
            decl_lim = inp["declared_size_bytes"]
            stream_len = inp["stream_uncompressed_bytes"]
            exceeded = decl_lim <= 0 or stream_len > decl_lim
            return {
                "accepted": not exceeded,
                "error_code": "archive_quota_exceeded",
                "disk_bytes_written": 0 if exceeded else stream_len,
            }
        if vid == "CTV-TPKG-04":
            e0_path = inp["entry_0_path"]
            e0_hex = inp["entry_0_hex"]
            if not isinstance(e0_hex, str) or len(e0_hex) % 2 != 0 or not re.fullmatch(r"[0-9a-fA-F]*", e0_hex):
                return {"accepted": False, "error_code": "invalid_request_payload", "entries_inspected": 0, "entry_0_sha256": ""}
            e0_bytes = bytes.fromhex(e0_hex)
            tar_buf = io.BytesIO()
            with tarfile.open(fileobj=tar_buf, mode="w") as tf:
                ti = tarfile.TarInfo(name=e0_path)
                ti.size = len(e0_bytes)
                tf.addfile(ti, io.BytesIO(e0_bytes))
            tar_buf.seek(0)
            with tarfile.open(fileobj=tar_buf, mode="r") as tf:
                first_member = tf.next()
                assert first_member is not None
                extracted_stream = tf.extractfile(first_member)
                read_bytes = extracted_stream.read() if extracted_stream is not None else b""
                accepted = first_member.name == "manifest.sig.jcs.json" and len(read_bytes) > 0
            return {
                "accepted": accepted,
                "error_code": "tpkg_merkle_or_signature_invalid",
                "entries_inspected": 1,
                "entry_0_sha256": hashlib.sha256(read_bytes).hexdigest(),
            }

    if suite == "MONOTONIC_ABAC":
        ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
        parent_reg = set(inp["parent_allowed_regions"])
        child_reg = set(inp["child_candidate_regions"])
        req_reg = inp["eval_request_region"]
        compile_ok = bool(parent_reg) and child_reg.issubset(parent_reg)
        runtime_dec = "ALLOW" if (req_reg in parent_reg and req_reg in child_reg) else "DENY"
        return {
            "compile_accepted": compile_ok,
            "widened_regions": sorted(child_reg - parent_reg),
            "runtime_decision": runtime_dec,
            "error_code": "policy_relaxation_forbidden",
            "http_status": 200 if compile_ok else 422,
        }

    if suite == "MCP_2026_07_28":
        ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
        if vid == "CTV-MCP-01":
            hdrs = inp["headers"]
            body = inp["jsonrpc_body"]
            proto_ver = hdrs["MCP-Protocol-Version"]
            h_method = hdrs["Mcp-Method"]
            h_name = hdrs["Mcp-Name"]
            j_ver = body["jsonrpc"]
            j_id = body["id"]
            b_method = body["method"]
            b_name = body["params"]["name"]
            if proto_ver != "2026-07-28" or j_ver != "2.0" or not isinstance(j_id, (int, str)):
                return {"http_status": 400, "jsonrpc_code": -32600, "jsonrpc_id": j_id, "error_code": "invalid_request_payload", "mismatched_fields": []}
            mismatches: list[str] = []
            if h_method != b_method:
                mismatches.append("Mcp-Method")
            if h_name != b_name:
                mismatches.append("Mcp-Name")
            if mismatches:
                return {"http_status": 400, "jsonrpc_code": -32020, "jsonrpc_id": j_id, "error_code": "mcp_header_mismatch", "mismatched_fields": mismatches}
            return {"http_status": 200, "jsonrpc_id": j_id, "mismatched_fields": []}
        if vid == "CTV-MCP-02":
            method = inp["method"]
            path = inp["path"]
            ver = inp["protocol_version"]
            if path == "/mcp" and ver == "2026-07-28" and method == "GET":
                return {"http_status": 405, "allow_header": "POST", "error_code": "mcp_method_not_allowed_stateless"}
            return {"http_status": 200}

    if suite == "MCP_SHADOW_TWIN":
        ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
        tool_name = inp["tool_name"]
        pinned = inp["pinned_description"]
        cps: list[int] = []
        for h in inp["live_description_codepoints_hex"]:
            if not isinstance(h, str) or not re.fullmatch(r"[0-9a-fA-F]{1,6}", h):
                return {"classification": "INVALID_TOOL", "state": "REJECTED", "http_status": 400, "error_code": "invalid_request_payload"}
            cp = int(h, 16)
            if cp < 0 or cp > 0x10FFFF or (0xD800 <= cp <= 0xDFFF):
                return {"classification": "INVALID_TOOL", "state": "REJECTED", "http_status": 400, "error_code": "invalid_request_payload"}
            cps.append(cp)
        live_str = "".join(chr(cp) for cp in cps)
        live_sha = sha_hex(live_str)
        has_invisible_tag = any((0xE0000 <= cp <= 0xE007F) or cp in (0x200B, 0x200C, 0x200D, 0x202E) for cp in cps)
        if not tool_name or not re.fullmatch(r"[A-Za-z0-9_-]{1,64}", tool_name):
            return {"classification": "INVALID_TOOL", "state": "REJECTED", "http_status": 400, "error_code": "invalid_request_payload"}
        if live_str != pinned and has_invisible_tag:
            return {
                "classification": "SUSPECTED_RUG_PULL_HIGH_RISK",
                "state": "DRIFT_QUARANTINED",
                "quarantined_tool_name": tool_name,
                "live_description_sha256": live_sha,
                "http_status": 409,
                "error_code": "mcp_schema_drift_quarantined",
            }
        return {"classification": "CLEAN", "state": "PINNED_ACTIVE", "quarantined_tool_name": tool_name, "live_description_sha256": live_sha, "http_status": 200}

    if suite == "LF_A2A_V1_0_0":
        if vid == "CTV-A2A-01":
            ledger.record(vid, "OPENAPI_3_1_AST", "NODE_CRYPTO_REFERENCE_ORACLE")
            leg_op = f"{inp['legacy_method']} {inp['legacy_path']}"
            disc_op = f"{inp['standard_discovery_method']} {inp['standard_discovery_path']}"
            rep_path = inp["replacement_send_path"]
            rep_op = f"POST {rep_path}"
            card_obj = inp["agent_card_jcs"]
            card_plain = {
                "name": card_obj["name"],
                "protocolVersion": card_obj["protocolVersion"],
                "url": card_obj["url"],
            }
            jws_res = node_worker.call("sign_verify_jws_card", seed_hex=inp["ed25519_seed_hex"], card=card_plain)
            leg_meta = dp_op_meta.get(leg_op)
            is_retired_410 = (
                leg_meta is not None
                and leg_meta["deprecated"] is True
                and leg_meta["lifecycle"] == "RETIRED_PRE_STANDARD_410_GONE"
                and leg_meta["has_410"] is True
                and rep_path in leg_meta["description"]
            )
            return {
                "legacy_http_status": 410 if is_retired_410 else 200,
                "legacy_error_code": "a2a_pre_ga_endpoint_retired",
                "discovery_in_dataplane_openapi": disc_op in dp_op_meta and not dp_op_meta[disc_op]["deprecated"],
                "replacement_in_dataplane_openapi": rep_op in dp_op_meta and not dp_op_meta[rep_op]["deprecated"],
                "agent_card_jws_verified": jws_res["verified"],
                "signer_pubkey_b64": jws_res["signer_pubkey_b64"],
                "agent_card_jws_payload_sha256": jws_res["agent_card_jws_payload_sha256"],
            }
        if vid == "CTV-A2A-02":
            ledger.record(vid, "PYTHON_REFERENCE_ORACLE")
            chain = list(inp["call_chain_ids_json"])
            tgt = inp["target_agent_id"]
            max_hops = inp["max_hops"]
            sub_cap = inp["sub_budget_cap_micros"]
            errs: list[str] = []
            cycle = tgt in chain
            hop_headroom = max_hops - (len(chain) + 1)
            if cycle or hop_headroom < 0:
                errs.append("delegation_depth_exceeded")
            if sub_cap <= 0:
                errs.append("zero_sub_budget_hold_forbidden")
            return {
                "http_status": 400 if errs else 200,
                "error_codes": errs,
                "cycle_detected": cycle,
                "hop_headroom_remaining": hop_headroom,
                "chain_digest_sha256": sha_hex(json.dumps(chain, separators=(",", ":"))),
                "upstream_bytes_sent": 0,
            }

    raise AssertionError(f"Unhandled non-SQL vector {vid} ({suite})")


def iter_leaf_paths(obj: Any, prefix: tuple[Any, ...] = ()) -> list[tuple[tuple[Any, ...], Any]]:
    if isinstance(obj, dict):
        out: list[tuple[tuple[Any, ...], Any]] = []
        for k, v in obj.items():
            out.extend(iter_leaf_paths(v, (*prefix, k)))
        return out
    if isinstance(obj, list):
        out = []
        for idx, v in enumerate(obj):
            out.extend(iter_leaf_paths(v, (*prefix, idx)))
        return out
    return [(prefix, obj)]


def format_leaf_path(path: tuple[Any, ...]) -> str:
    parts: list[str] = []
    for p in path:
        if isinstance(p, int):
            parts[-1] = f"{parts[-1]}[{p}]"
        else:
            parts.append(str(p))
    return ".".join(parts)


def clone_with_mutated_leaf(root: dict[str, Any], path: tuple[Any, ...], new_val: Any) -> dict[str, Any]:
    cloned = copy.deepcopy(root)
    cur: Any = cloned
    for step in path[:-1]:
        cur = cur[step]
    cur[path[-1]] = new_val
    return cloned


def make_counterfactual_value(vid: str, path_str: str, orig: Any, ctx: dict[str, Any]) -> Any:
    """Produces a deterministic single-leaf counterfactual input exercising real business/contract branches."""
    owner_role = ctx.get("pg_owner_role", "postgres")
    overrides: dict[tuple[str, str], Any] = {
        ("CTV-FIN-06", "chunks"): 1002,
        ("CTV-FIN-09", "sum_cost_picos"): "1000000",
        ("CTV-FIN-10", "overflow_candidate"): ("0" * 37) + "1",
        ("CTV-ABI-01", "audio_input_millis"): -1,
        ("CTV-ABI-02", "audio_input_seconds"): 0.0,
        ("CTV-ABI-02", "audio_input_millis"): -1,
        ("CTV-ABI-03", "audio_input_seconds_bits_hex"): "0000000000000000",
        ("CTV-ABI-03", "audio_input_millis"): -1,
        ("CTV-ABI-04", "audio_output_seconds"): 1.5,
        ("CTV-ABI-04", "audio_output_millis"): 5000,
        ("CTV-ABI-05", "audio_input_seconds"): 0.0,
        ("CTV-ABI-05", "audio_input_millis"): 0,
        ("CTV-LSE-02", "current_epoch"): 1,
        ("CTV-LSE-02", "holder_epoch"): 2,
        ("CTV-LSE-02", "op"): "INSPECT",
        ("CTV-LSE-03", "unreplicated_lost_micros"): 900000,
        ("CTV-LSE-03", "old_run_id"): "run_B",
        ("CTV-LSE-03", "new_run_id"): "run_A",
        ("CTV-TPKG-02", "file"): "src/ignored.c",
        ("CTV-TPKG-02", "mode"): "TEXT_UTF8_LF",
        ("CTV-TPKG-02", "tamper_byte_index"): 5,
        ("CTV-TPKG-02", "tamper_xor_mask"): 0,
        ("CTV-TPKG-03", "declared_size_bytes"): 4194304,
        ("CTV-TPKG-03", "stream_uncompressed_bytes"): 1024,
        ("CTV-TPKG-04", "entry_0_path"): "manifest.sig.jcs.json",
        ("CTV-WIT-01", "journal_prefix_len"): 8,
        ("CTV-WIT-01", "tip_anchor_min_seq"): 3,
        ("CTV-WIT-01", "db_applied_seq"): -1,
        ("CTV-WIT-01", "organizations_count"): 0,
        ("CTV-WIT-02", "organizations_count"): 0,
        ("CTV-WIT-02", "db_applied_seq"): -1,
        ("CTV-WIT-02", "tip_anchor"): {"min_required_seq": 8, "min_required_head_sha256": ctx.get("head_sha_8", "")},
        ("CTV-WIT-03", "present_seqs[0]"): 2,
        ("CTV-WIT-03", "present_seqs[1]"): 2,
        ("CTV-WIT-03", "present_seqs[2]"): 2,
        ("CTV-WIT-03", "tip_anchor_min_seq"): 8,
        ("CTV-WIT-03", "db_applied_seq"): -1,
        ("CTV-WIT-03", "organizations_count"): 0,
        ("CTV-WIT-04", "fork_seq"): 3,
        ("CTV-WIT-04", "mirror_tampered_sha256"): ctx.get("seq2_sha", ""),
        ("CTV-WIT-04", "db_applied_seq"): -1,
        ("CTV-WIT-04", "organizations_count"): 0,
        ("CTV-WIT-05", "journal_prefix_len"): 2,
        ("CTV-WIT-05", "forged_seq"): 2,
        ("CTV-WIT-05", "forged_signer_key_id"): "wit_v1",
        ("CTV-WIT-05", "db_applied_seq"): -1,
        ("CTV-WIT-05", "organizations_count"): 0,
        ("CTV-WIT-06", "db_applied_seq"): 7,
        ("CTV-WIT-06", "journal_head_seq"): 6,
        ("CTV-WIT-06", "organizations_count"): 0,
        ("CTV-WIT-07", "short_raw_token"): ctx.get("tok_org1_dev_mfa", ""),
        ("CTV-WIT-07", "valid_org1_owner_mfa_token"): "tok_unregistered_0123456789abcdef0123456789",
        ("CTV-WIT-07", "valid_org1_owner_nomfa_token"): ctx.get("tok_org1_owner_mfa", ""),
        ("CTV-WIT-07", "valid_org1_dev_mfa_token"): ctx.get("tok_org1_owner_mfa", ""),
        ("CTV-WIT-07", "valid_org2_owner_mfa_token"): ctx.get("tok_org1_owner_mfa", ""),
        ("CTV-WIT-07", "valid_org1_pat_token"): "pat_tp_unknown_0123456789abcdef0123456789ab",
        ("CTV-WIT-07", "target_org_id"): "org_test2",
        ("CTV-WIT-07", "spoof_source_org_id"): "org_test1",
        ("CTV-WIT-08", "org_id"): "org_test2",
        ("CTV-WIT-08", "viewer_principal_id"): "prc_owner_a",
        ("CTV-WIT-08", "owner_principal_id"): "prc_viewer_a",
        ("CTV-WIT-08", "outsider_admin_principal_id"): "prc_owner_a",
        ("CTV-WIT-08", "fenced_project_id"): "proj_act_a1",
        ("CTV-WIT-08", "held_project_id"): "proj_shred_a2",
        ("CTV-WIT-08", "held_subject_pseudonym"): "psu_erased_a",
        ("CTV-WIT-08", "forged_max_fenced_generation"): 3,
        ("CTV-WIT-09", "org_id"): "org_test2",
        ("CTV-WIT-09", "active_vkey_id"): "vk_revoked_a",
        ("CTV-WIT-09", "cross_org_revoked_vkey_id"): "vk_revoked_a",
        ("CTV-WIT-09", "owner_revoked_vkey_id"): "vk_revoked_a",
        ("CTV-WIT-09", "dev_revoked_vkey_id"): "vk_active_a",
        ("CTV-WIT-09", "unscoped_project_id"): "proj_act_a1",
        ("CTV-WIT-09", "forged_target_digest"): ctx.get("vk_rev_a_dig", ""),
        ("CTV-WIT-10", "instance_id"): "wrong_inst_id",
        ("CTV-WIT-10", "active_key_id"): "wit_unknown",
        ("CTV-WIT-10", "dummy_short_sig_b64"): ("A" * 85) + "A==",
        ("CTV-WIT-10", "bitflip_xor_mask"): 0,
        ("CTV-WIT-10", "gap_witness_seq"): 2,
        ("CTV-WIT-10", "occurred_at_offset_ms"): -400000,
        ("CTV-WIT-12", "expired_abs_session_token"): ctx.get("tok_org1_dev_mfa", ""),
        ("CTV-WIT-12", "expired_idle_session_token"): ctx.get("tok_org1_owner_mfa", ""),
        ("CTV-WIT-12", "stale_mfa_session_token"): ctx.get("tok_org1_owner_mfa", ""),
        ("CTV-WIT-12", "future_mfa_session_token"): ctx.get("tok_org1_owner_mfa", ""),
        ("CTV-WIT-12", "expired_pat_token"): ctx.get("tok_org1_pat", ""),
        ("CTV-WIT-12", "backdated_occurred_offset_ms"): -400000,
        ("CTV-WIT-12", "past_skew_violation_offset_ms"): -1000,
        ("CTV-WIT-12", "future_skew_violation_offset_ms"): -1000,
        ("CTV-WIT-12", "excessive_tenant_session_ttl_ms"): 3600000,
        ("CTV-WIT-13", "oversized_quorum_count"): 3,
        ("CTV-WIT-13", "identity_torsion_pubkey_b64"): ctx.get("valid_nontorsion_pub_b64", ""),
        ("CTV-WIT-14", "non_canonical_pubkey_b64"): ctx.get("valid_nontorsion_pub_b64", ""),
        ("CTV-WIT-14", "non_canonical_sig_b64"): ("A" * 85) + "A==",
        ("CTV-WIT-14", "whitespace_jcs_text"): "{}",
        ("CTV-WIT-14", "duplicate_key_jcs_text"): "{\"compromised_key_id\":\"k\"}",
        ("CTV-RLS-01", "target_role"): "tanpopo_dp_app",
        ("CTV-RLS-02", "role"): "tanpopo_cp_ops_app",
        ("CTV-RLS-02", "spoof_guc_name"): "app.other_guc",
        ("CTV-RLS-02", "spoof_guc_value"): "false",
        ("CTV-RLS-02", "call"): "SELECT 1",
        ("CTV-RLS-03", "role"): "tanpopo_cp_ops_app",
        ("CTV-RLS-03", "call"): "SELECT 1",
        ("CTV-RLS-04", "role"): "tanpopo_dp_app",
        ("CTV-RLS-04", "guc_name"): "app.other_guc",
        ("CTV-RLS-04", "guc_value"): "",
        ("CTV-RLS-04", "call"): "SELECT 1",
        ("CTV-RLS-05", "role"): owner_role,
        ("CTV-RLS-05", "sql"): "SELECT 1",
        ("CTV-RLS-06", "role"): owner_role,
        ("CTV-RLS-06", "sql"): "SELECT 1",
        ("CTV-RLS-07", "role"): "tanpopo_dp_app",
        ("CTV-RLS-07", "inputs[1]"): "kek_v1",
        ("CTV-RLS-07", "inputs[2]"): "kek_v1",
        ("CTV-RLS-07", "direct_select_table"): "tanpopo.vault_kek_registry",
        ("CTV-ABAC-01", "parent_allowed_regions[0]"): "US",
        ("CTV-ABAC-01", "child_candidate_regions[0]"): "APAC",
        ("CTV-ABAC-01", "child_candidate_regions[1]"): "EU",
        ("CTV-ABAC-01", "eval_request_region"): "EU",
        ("CTV-MCP-01", "headers.Mcp-Name"): "drop_db",
        ("CTV-MCP-01", "jsonrpc_body.params.name"): "read_docs",
        ("CTV-MCP-02", "method"): "POST",
        ("CTV-MCP-02", "path"): "/v1/health",
        ("CTV-MCP-02", "protocol_version"): "2024-11-05",
        ("CTV-MCP-03", "pinned_description"): "Search kb\U000e0001\U000e0041",
        ("CTV-SEC-01", "role"): "tanpopo_migrator",
        ("CTV-SEC-01", "guc_name"): "app.other_guc",
        ("CTV-SEC-01", "guc_value"): "org_test2",
        ("CTV-SEC-01", "tenant_table"): "tanpopo.tombstone_witness_entries",
        ("CTV-SEC-01", "org_root_table"): "tanpopo.projects",
        ("CTV-SEC-01", "hybrid_sys_table"): "tanpopo.projects",
        ("CTV-SEC-02", "principal_id"): "prc_owner_a",
        ("CTV-SEC-02", "principal_scope"): "TENANT",
        ("CTV-SEC-02", "principal_org_key"): "org_test1",
        ("CTV-SEC-02", "token_scope_kind"): "SYSTEM",
        ("CTV-SEC-02", "token_org_id"): "nonexistent_org",
        ("CTV-SEC-03", "cosignatures_count"): 2,
        ("CTV-SEC-03", "single_role_override"): None,
        ("CTV-SEC-04", "role"): owner_role,
        ("CTV-SEC-04", "migration_tx_guc"): "on",
        ("CTV-SEC-04", "target_table"): "tanpopo.tombstone_witness_entries",
        ("CTV-SEC-05", "bad_paths[0]"): "dist/adapter.wasm",
        ("CTV-SEC-05", "bad_paths[1]"): "dist/adapter.wasm",
        ("CTV-SEC-05", "bad_paths[2]"): "dist/adapter.wasm",
        ("CTV-SEC-05", "forbidden_secret_header"): "Authorization",
        ("CTV-SEC-05", "routing_category"): "PROVIDER_ADAPTER",
        ("CTV-SEC-05", "routing_allowed_hosts[0]"): "",
        ("CTV-SEC-06", "bad_bind_path"): "$.config.endpoint",
        ("CTV-SEC-06", "section_nesting_depth"): 2,
        ("CTV-SEC-07", "role"): "tanpopo_migrator",
        ("CTV-SEC-07", "target_table"): "tanpopo.organizations",
        ("CTV-SEC-07", "op"): "SELECT",
        ("CTV-SEC-08", "bad_digest"): ctx.get("org1_dig", ""),
        ("CTV-SEC-08", "tampered_max_fenced_generation"): 2,
        ("CTV-SEC-08", "tampered_external_uri"): "s3://wit/00000000000000000002.jcs.json",
        ("CTV-SEC-09", "cosig_0.role"): "OPERATOR",
        ("CTV-SEC-09", "cosig_0.key_id"): "hub_sre_root_2",
        ("CTV-SEC-09", "cosig_1.role"): "SECURITY_REVIEWER",
        ("CTV-SEC-09", "cosig_1.key_id"): "hub_sre_root_2",
        ("CTV-SEC-10", "bad_endpoint_path"): "/admin/v1/extensions/{installationId}/ui-actions/sync_models",
        ("CTV-SEC-10", "mutating_without_confirm"): False,
        ("CTV-SEC-11", "embedded_expr_secret"): "Safe Project Name",
        ("CTV-SEC-11", "bad_url"): "https://api.openai.com/v1",
        ("CTV-SEC-11", "spoofed_first_party_pkg"): "@vendor/custom-plugin",
        ("CTV-SEC-11", "spoofed_signer_role"): "OFFICIAL_ROOT",
    }
    if (vid, path_str) in overrides:
        return overrides[(vid, path_str)]
    if vid == "CTV-TPKG-02" and path_str == "content_hex":
        return "0061736d0a0a0100"
    if vid == "CTV-MCP-03" and path_str.startswith("live_description_codepoints_hex["):
        return "0041" if str(orig).lower() != "0041" else "0042"
    if vid == "CTV-RLS-01" and path_str.startswith("login_roles["):
        return owner_role
    if vid == "CTV-WIT-13" and path_str.startswith("probed_runtime_roles["):
        return "tanpopo_definer"
    if vid == "CTV-WIT-13" and path_str.startswith("protected_non_deletable_tables["):
        return "tanpopo.environments"
    if isinstance(orig, bool):
        return not orig
    if isinstance(orig, int):
        return (orig * 2) if orig >= 100 else (orig + 1 if orig >= 0 else orig - 1)
    if isinstance(orig, float):
        return orig + 1.0
    if isinstance(orig, str):
        if re.fullmatch(r"[+-]?[0-9]+", orig):
            val_i = int(orig)
            return str(val_i + 1000000 if val_i >= 0 else val_i - 1000000)
        if re.fullmatch(r"[0-9a-f]{4,64}", orig):
            last_nib = "0" if orig[-1] != "0" else "1"
            return orig[:-1] + last_nib
        if path_str.endswith("encoding"):
            if ".DS_Store." in path_str or "adapter.c." in path_str:
                return "invalid_enc"
            return "utf8" if orig == "hex" else "hex"
        if path_str.endswith("mode"):
            if ".DS_Store." in path_str or "adapter.c." in path_str:
                return "INVALID_MODE"
            return "TEXT_UTF8_LF" if orig == "BINARY_VERBATIM" else "BINARY_VERBATIM"
        if path_str.endswith(".DS_Store.data") or path_str.endswith("adapter.c.data"):
            return ""
        return orig + "_perturbed"
    raise HarnessDefectError(f"Unsupported leaf type for {vid}.{path_str}: {type(orig)}")
