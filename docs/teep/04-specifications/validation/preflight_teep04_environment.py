#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""TEEP-04 auditor-environment preflight (Pass 10, P9-ENV-01).

Verifies every prerequisite of the L5 executable-verification layer
(DOC-15 §8.1) before an auditor claims live-validator evidence:

- Python >= 3.11 (stdlib sqlite3/ctypes)
- git on PATH with a full (non-shallow) history checkout
- Node.js + installed web/console dependencies (openapi-typescript, Ajv)
- PostgreSQL 16 readiness, in either supported mode:
  * DSN mode  - TANPOPO_TEEP04_PG_ADMIN_DSN set and libpq loadable
  * Ephemeral mode - initdb/pg_ctl/postgres discoverable on PATH,
    /usr/lib/postgresql/*/bin, or %ProgramFiles%/PostgreSQL/*/bin

ICU collation support is asserted fail-closed at validator runtime
(runtime 'aA' < 'Ab' divergence), not probed here.

Exit codes: 0 = L5-ready; 2 = explicit BLOCKER(s) listed with remediation
pointers. A BLOCKER is an honest environment outcome (e.g. a workstation
where PostgreSQL installation is policy-denied), never a PASS. This
script never modifies the repository and needs no network.
"""

from __future__ import annotations

import ctypes
import ctypes.util
import os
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
        ok, detail = libpq_loadable()
        results.append((
            "postgres16-dsn-mode",
            ok,
            f"DSN provided; libpq loadable ({detail})" if ok else
            "DSN provided but no loadable libpq; install PostgreSQL 16 client/libpq or set TANPOPO_LIBPQ_PATH (DOC-15 §8.3)",
        ))
    else:
        tools = {n: find_pg_tool(n) for n in ("initdb", "pg_ctl", "postgres")}
        missing = [n for n, p in tools.items() if not p]
        ok_libpq, libpq_detail = libpq_loadable()
        results.append((
            "postgres16-ephemeral-mode",
            not missing and ok_libpq,
            "PG16 binaries + libpq discoverable" if not missing and ok_libpq else
            f"missing={missing or 'none'} libpq_loadable={ok_libpq} ({libpq_detail}); "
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
