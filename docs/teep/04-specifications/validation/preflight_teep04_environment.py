#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""TEEP-04 auditor-environment preflight (Pass 10, P9-ENV-01; Pass 11 environment attestation, P10-04).

Verifies every prerequisite of the L5 executable-verification layer
(DOC-15 §8.1) before an auditor claims live-validator evidence:

- Python >= 3.11 (stdlib sqlite3/ctypes)
- git on PATH with a full (non-shallow) history checkout
- Node.js + installed web/console dependencies (openapi-typescript, Ajv)
- PostgreSQL 16 readiness, in either supported mode:
  * DSN mode  - TANPOPO_TEEP04_PG_ADMIN_DSN set, libpq loadable, AND a
    real connection probe attesting server_version_num major == 16
    plus ICU collation availability (a reachable non-16 server or an
    unreachable DSN is a BLOCKER, never a pass)
  * Ephemeral mode - PostgreSQL 16 initdb/pg_ctl/postgres binaries
    (version-checked via --version) on PATH, /usr/lib/postgresql/*/bin,
    or %ProgramFiles%/PostgreSQL/*/bin, plus loadable libpq

ICU collation divergence ('aA' < 'Ab') is additionally asserted
fail-closed at validator runtime.

Exit codes: 0 = L5-ready; 2 = explicit BLOCKER(s) listed with remediation
pointers. A BLOCKER is an honest environment outcome (e.g. a workstation
where PostgreSQL installation is policy-denied), never a PASS. This
script never modifies the repository and needs no network.
"""

from __future__ import annotations

import ctypes
import ctypes.util
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[4]


def find_pg_tool(name: str) -> str | None:
    found = shutil.which(name)
    if found:
        return found
    for candidate in sorted(Path("/usr/lib/postgresql").glob(f"*/bin/{name}"), reverse=True):
        if candidate.is_file():
            return str(candidate)
    program_files = os.environ.get("ProgramFiles", "")
    if program_files:
        for candidate in sorted(Path(program_files).glob(f"PostgreSQL/*/bin/{name}.exe"), reverse=True):
            if candidate.is_file():
                return str(candidate)
    return None


def libpq_loadable() -> tuple[bool, str]:
    override = os.environ.get("TANPOPO_LIBPQ_PATH", "")
    candidates: list[str] = []
    if override:
        candidates.append(override)
    found = ctypes.util.find_library("pq")
    if found:
        candidates.append(found)
    candidates += ["libpq.so.5", "libpq.5.dylib", "libpq.dll"]
    program_files = os.environ.get("ProgramFiles", "")
    if program_files:
        for cand in sorted(Path(program_files).glob("PostgreSQL/*/bin/libpq.dll"), reverse=True):
            candidates.append(str(cand))
    errors: list[str] = []
    for cand in candidates:
        try:
            ctypes.CDLL(cand)
            return True, cand
        except OSError as exc:
            errors.append(f"{cand}: {exc}")
    return False, "; ".join(errors[:2]) if errors else "no candidate"


def _load_libpq() -> ctypes.CDLL:
    """Load libpq with the minimal PQ* signatures the DSN probe needs."""
    override = os.environ.get("TANPOPO_LIBPQ_PATH", "")
    candidates: list[str] = []
    if override:
        candidates.append(override)
    found = ctypes.util.find_library("pq")
    if found:
        candidates.append(found)
    candidates += ["libpq.so.5", "libpq.5.dylib", "libpq.dll"]
    program_files = os.environ.get("ProgramFiles", "")
    if program_files:
        candidates += [str(c) for c in sorted(Path(program_files).glob("PostgreSQL/*/bin/libpq.dll"), reverse=True)]
    errors: list[str] = []
    for cand in candidates:
        try:
            lib = ctypes.CDLL(cand)
            break
        except OSError as exc:
            errors.append(f"{cand}: {exc}")
    else:
        raise OSError("; ".join(errors[:2]) if errors else "no libpq candidate")
    lib.PQconnectdb.restype = ctypes.c_void_p
    lib.PQconnectdb.argtypes = [ctypes.c_char_p]
    lib.PQstatus.restype = ctypes.c_int
    lib.PQstatus.argtypes = [ctypes.c_void_p]
    lib.PQexec.restype = ctypes.c_void_p
    lib.PQexec.argtypes = [ctypes.c_void_p, ctypes.c_char_p]
    lib.PQresultStatus.restype = ctypes.c_int
    lib.PQresultStatus.argtypes = [ctypes.c_void_p]
    lib.PQntuples.restype = ctypes.c_int
    lib.PQntuples.argtypes = [ctypes.c_void_p]
    lib.PQgetvalue.restype = ctypes.c_char_p
    lib.PQgetvalue.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int]
    lib.PQerrorMessage.restype = ctypes.c_char_p
    lib.PQerrorMessage.argtypes = [ctypes.c_void_p]
    lib.PQclear.argtypes = [ctypes.c_void_p]
    lib.PQfinish.argtypes = [ctypes.c_void_p]
    return lib


def with_default_connect_timeout(dsn: str, seconds: int = 5) -> str:
    """Pass 15 (Pass 12/14 observation O-6): bound connection attempts.

    A DSN without an explicit connect_timeout otherwise waits for the
    operating-system TCP timeout (potentially minutes) before the
    fail-closed BLOCKER surfaces. Only fills the parameter when absent;
    an explicit caller value always wins."""
    if "connect_timeout" in dsn:
        return dsn
    if dsn.startswith(("postgres://", "postgresql://")):
        sep = "&" if "?" in dsn else "?"
        return f"{dsn}{sep}connect_timeout={seconds}"
    return f"{dsn} connect_timeout={seconds}"


def probe_postgres_dsn(dsn: str) -> tuple[bool, str]:
    """P10-04: real DSN attestation — connect via libpq and require
    server_version_num major == 16 with ICU collations present."""
    try:
        lib = _load_libpq()
    except OSError as exc:
        return False, f"libpq not loadable ({exc}); install PostgreSQL 16 client/libpq or set TANPOPO_LIBPQ_PATH (DOC-15 §8.3)"
    conn = lib.PQconnectdb(with_default_connect_timeout(dsn).encode("utf-8"))
    if not conn:
        return False, "PQconnectdb returned NULL handle"
    try:
        if lib.PQstatus(conn) != 0:  # CONNECTION_OK
            err = (lib.PQerrorMessage(conn) or b"").decode("utf-8", "replace").strip()
            return False, f"DSN connection failed: {err or 'unknown libpq error'}"
        res = lib.PQexec(
            conn,
            b"SELECT current_setting('server_version_num') || '|' || "
            b"(SELECT count(*)::text FROM pg_catalog.pg_collation WHERE collprovider = 'i');",
        )
        if not res or lib.PQresultStatus(res) != 2 or lib.PQntuples(res) < 1:  # PGRES_TUPLES_OK == 2 (COMMAND_OK == 1)
            err = (lib.PQerrorMessage(conn) or b"").decode("utf-8", "replace").strip()
            return False, f"server identity probe query failed: {err or 'unexpected result status'}"
        try:
            raw = (lib.PQgetvalue(res, 0, 0) or b"").decode("utf-8", "replace").strip()
        finally:
            lib.PQclear(res)
    finally:
        lib.PQfinish(conn)
    parts = raw.split("|")
    if len(parts) != 2:
        return False, f"unparsable server identity probe result {raw!r}"
    try:
        ver_num, icu_count = int(parts[0]), int(parts[1])
    except ValueError:
        return False, f"unparsable server identity probe result {raw!r}"
    if ver_num // 10000 != 16:
        return False, (
            f"connected server is PostgreSQL major {ver_num // 10000} (server_version_num={ver_num}), "
            "not 16; postgres16_* evidence must not be minted here (P10-04) — point the DSN at a PG16 server"
        )
    if icu_count <= 0:
        return False, "connected PG16 server lacks ICU collations required for multi-collation verification"
    return True, f"libpq connected; server_version_num={ver_num} (major 16), ICU collations={icu_count}"


def pg_binary_major(path: str) -> int | None:
    try:
        proc = subprocess.run([path, "--version"], capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=10, check=False)
    except (OSError, subprocess.TimeoutExpired):
        return None
    m = re.search(r"\(PostgreSQL\)\s+(\d+)", proc.stdout or "") or re.search(r"PostgreSQL\s+(\d+)", proc.stdout or "")
    return int(m.group(1)) if m else None


def find_pg16_tool(name: str) -> tuple[str | None, list[tuple[str, int | None]]]:
    """P10-04 ephemeral discovery: first candidate whose actual
    --version major is 16 (PATH and versioned dirs all probed)."""
    candidates: list[str] = []
    found = shutil.which(name)
    if found:
        candidates.append(found)
    candidates += [str(c) for c in sorted(Path("/usr/lib/postgresql").glob(f"*/bin/{name}"), reverse=True) if c.is_file()]
    program_files = os.environ.get("ProgramFiles", "")
    if program_files:
        candidates += [str(c) for c in sorted(Path(program_files).glob(f"PostgreSQL/*/bin/{name}.exe"), reverse=True) if c.is_file()]
    probed: list[tuple[str, int | None]] = []
    for cand in candidates:
        major = pg_binary_major(cand)
        probed.append((cand, major))
        if major == 16:
            return cand, probed
    return None, probed


def git_is_shallow() -> bool | None:
    proc = subprocess.run(
        ["git", "rev-parse", "--is-shallow-repository"],
        cwd=str(REPO_ROOT), capture_output=True, text=True, encoding="utf-8", check=False,
    )
    if proc.returncode != 0:
        return None
    return proc.stdout.strip() == "true"


def main() -> int:
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8")  # type: ignore[attr-defined]
        except (AttributeError, ValueError, OSError):
            pass
    results: list[tuple[str, bool, str]] = []

    py_ok = sys.version_info >= (3, 11)
    results.append((
        "python>=3.11",
        py_ok,
        f"{sys.version_info.major}.{sys.version_info.minor}.{sys.version_info.micro}"
        if py_ok else "install Python >= 3.11 (DOC-15 §8.3 provisioning)",
    ))

    git_bin = shutil.which("git")
    shallow = git_is_shallow() if git_bin else None
    results.append((
        "git-full-history",
        bool(git_bin) and shallow is False,
        "git on PATH, full-history checkout (fetch-depth: 0 / git fetch --unshallow)"
        if git_bin and shallow is False else
        "install git and clone with full history (no --depth); shallow checkouts fail the consistency gate closed (UNVERIFIED_SHALLOW)",
    ))

    node_bin = shutil.which("node")
    oats_cli = REPO_ROOT / "web/console/node_modules/openapi-typescript/bin/cli.js"
    results.append((
        "node-and-console-deps",
        bool(node_bin) and oats_cli.is_file(),
        "node on PATH and web/console/node_modules present (npm ci --ignore-scripts)"
        if node_bin and oats_cli.is_file() else
        "install Node.js >= 22 and run 'npm ci --ignore-scripts' in web/console/",
    ))

    dsn = os.environ.get("TANPOPO_TEEP04_PG_ADMIN_DSN", "").strip()
    if dsn:
        ok, detail = probe_postgres_dsn(dsn)
        results.append((
            "postgres16-dsn-mode",
            ok,
            f"DSN attested: {detail}" if ok else
            f"DSN provided but attestation failed: {detail} (DOC-15 §8.3)",
        ))
    else:
        tools16 = {n: find_pg16_tool(n) for n in ("initdb", "pg_ctl", "postgres")}
        missing = [n for n, (p, _probed) in tools16.items() if not p]
        ok_libpq, libpq_detail = libpq_loadable()
        probed_summary = {n: probed for n, (_p, probed) in tools16.items()}
        results.append((
            "postgres16-ephemeral-mode",
            not missing and ok_libpq,
            "PostgreSQL 16 binaries (version-checked) + libpq discoverable" if not missing and ok_libpq else
            f"no PG16 binary for {missing or 'none'} (probed: {probed_summary}) libpq_loadable={ok_libpq} ({libpq_detail}); "
            "install PostgreSQL 16 (binaries+libpq+ICU) per DOC-15 §8.3 or set TANPOPO_TEEP04_PG_ADMIN_DSN",
        ))

    blockers = [name for name, ok, _ in results if not ok]
    for name, ok, detail in results:
        print(f"{name}: {'PASS' if ok else 'BLOCKER'} — {detail}")
    if blockers:
        print(f"PREFLIGHT_BLOCKED blockers={blockers} (L5 evidence must come from a provisioned host or CI; see DOC-15 §8.3)")
        return 2
    print("PREFLIGHT_OK L5-ready (PostgreSQL 16 ICU divergence remains fail-closed asserted at validator runtime)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
