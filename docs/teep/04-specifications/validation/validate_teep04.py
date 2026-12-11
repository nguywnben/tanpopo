#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""Hermetic, Wire-Protocol Isolated & Counterfactually Verified Validator for TEEP-04 (Pass 7 — AUDIT-P6-01..02; Pass 11 — PG16 environment attestation P10-04, golden identity/severity/MAC asserts P10-01/02, structured diagnostics P10-05; Pass 15 — nested-dict strict-int mirrors P14-01; DEC-101 — scoped Go 1.26.12 / x/net v0.64.0 security-maintenance exception for exactly two frozen-prefix files; Pass 17 — P16-01 mirrors (canonical count vs live canonical set, forensic recorded-value pins, checkpoint findings_logged goldens) and P16-03 byte-exact DEC-101 delta)."""

from __future__ import annotations

import argparse
import csv
import hashlib
import json
import os
import re
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import unicodedata
from collections import Counter
from collections.abc import Callable
from decimal import getcontext
from pathlib import Path
from typing import Any

from conformance_engine import (
    EXECUTABLE_ENGINES,
    ExecutionLedger,
    HarnessCounterfactualExecutionError,
    HarnessDefectError,
    HarnessEnvironmentError,
    HarnessInfrastructureError,
    LibpqSession,
    NodeWorker,
    clone_with_mutated_leaf,
    eval_non_sql_vector,
    find_tx_control_keyword,
    format_leaf_path,
    iter_leaf_paths,
    make_counterfactual_value,
    replace_dsn_dbname,
)
from sql_conformance_runner import SQL_VECTOR_IDS, SqlConformanceHarness

# Pass 11 (P10-01/P10-02): golden identity/severity/MAC maps live in the
# hermetic gate module (single source of truth) and are independently
# asserted here at the L5 layer. The gate module is stdlib-only with no
# import-time side effects beyond constants.
from check_teep04_consistency import (
    ACCEPTANCE_CLOSED_STATUS,
    ACCEPTANCE_JSON,
    EXPECTED_CHECKPOINTS,
    EXPECTED_CHECKPOINT_FINDINGS_LOGGED,
    EXPECTED_FINDING_HASHES,
    EXPECTED_FORENSIC_ARTIFACTS,
    EXPECTED_MAC_STATUSES,
    EXPECTED_OBLIGATION_HASHES,
    EXPECTED_OBLIGATION_STATUSES,
    EXPECTED_RESOLUTION_STATUSES,
    EXPECTED_SEVERITIES,
    check_formal_acceptance,
    finding_row_hash,
    obligation_row_hash,
    strict_int_dict_eq,
    strict_int_eq,
    unauthorized_closures,
)

getcontext().prec = 80

REPO_ROOT = Path(__file__).resolve().parents[4]
SPEC_ROOT = REPO_ROOT / "docs/teep/04-specifications"
ARCH_ROOT = REPO_ROOT / "docs/teep/03-architecture"
PROD_ROOT = REPO_ROOT / "docs/teep/02-product"
UPSTREAM_MAIN_ANCHOR = "032e7d5d742134833abd0eb85aa262da8ea39d69"
EXPECTED_GIT_IDENTITY = "Nguyễn Công Ben <nben940665@gmail.com>"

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
    "15-REVIEW-EVIDENCE-ACCEPTANCE-CRITERIA-AND-AUDIT-LINEAGE.md",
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

REQUIRED_VALIDATOR_FILES = [
    "validation/validate_teep04.py",
    "validation/conformance_engine.py",
    "validation/sql_conformance_runner.py",
]

REQUIRED_DATA_STEMS = [
    "specification-traceability-matrix",
    "specification-acceptance-criteria",
    "lifecycle-state-machines",
    "canonical-error-catalog",
    "conformance-test-vectors",
    "review-findings-and-evidence-ledger",
    "historical-gap-reassessment-matrix",
    "residual-risks-and-assurance-ledger",
]

FORBIDDEN_MODIFIED_PREFIXES = (
    "cmd/", "internal/", "pkg/", "web/console/", "db/", "openapi/", "proto/", "sdk/", "deploy/",
)

# DEC-101 scoped security-maintenance exception (Founder-authorized,
# 2026-12-11): exactly two frozen-prefix files may carry the single-line
# Go 1.26.12 toolchain-pin delta against UPSTREAM_MAIN_ANCHOR, and only
# when go.mod pins the patched golang.org/x/net release. Every other
# frozen-prefix deviation — any other path, any other moved line, any
# other image tag/digest — fails closed exactly as before. The frozen
# prefixes themselves are NOT removed or narrowed. Pass 17 (P16-03)
# precision: the delta is verified BYTE-exact (whole-file bytes with
# the single authorized pin-line bytes replaced), exactly as DEC-101's
# "byte-exact old/new strings" authorizes — no line-ending or
# final-newline normalization is applied before comparison.
SEC_MAINTENANCE_EXCEPTION_ID = "DEC-101-GO-1.26.12-XNET-v0.64.0"
SEC_MAINTENANCE_GO_TOOLCHAIN = "go1.26.12"
SEC_MAINTENANCE_GOLANG_IMAGE = (
    "golang:1.26.12-alpine@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674"
)
SEC_MAINTENANCE_GOLANG_IMAGE_ANCHOR = (
    "golang:1.26.11-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab"
)
SEC_MAINTENANCE_XNET_VERSION = "v0.64.0"
SEC_MAINTENANCE_EXCEPTION_FILES = frozenset({
    "deploy/docker/Dockerfile",
    "web/console/e2e/console_e2e.py",
})


def _git_show_bytes_at(rev: str, rel: str) -> bytes | None:
    """Pass 17 (P16-03): raw blob bytes at rev (no decoding, no newline
    normalization). None on any git failure — callers fail closed."""
    proc = subprocess.run(
        ["git", "show", f"{rev}:{rel}"],
        cwd=str(REPO_ROOT),
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        return None
    return proc.stdout


# Byte-exact authorized pin replacements (DEC-101): the complete old
# pin-line bytes must occur exactly once in the anchor blob and be the
# ONLY byte difference in the current content.
_SEC_MAINTENANCE_PIN_BYTES: dict[str, tuple[bytes, bytes]] = {
    "deploy/docker/Dockerfile": (
        f"FROM {SEC_MAINTENANCE_GOLANG_IMAGE_ANCHOR} AS build".encode("utf-8"),
        f"FROM {SEC_MAINTENANCE_GOLANG_IMAGE} AS build".encode("utf-8"),
    ),
    "web/console/e2e/console_e2e.py": (
        b'        env_build.setdefault("GOTOOLCHAIN", "go1.26.11")',
        b'        env_build.setdefault("GOTOOLCHAIN", "go1.26.12")',
    ),
}


def _sec_maintenance_delta_ok(rel: str, anchor_bytes: bytes, current_bytes: bytes) -> bool:
    """DEC-101, Pass 17 precision (P16-03): True iff current_bytes equal
    anchor_bytes with exactly the single authorized pin-line bytes
    replaced — byte for byte over the whole file. CRLF conversion,
    final-newline changes, blank-line insertions, trailing-space edits,
    or any second moved line therefore fail closed, matching the
    byte-exact old/new strings authorized in DEC-101. Cross-platform
    semantics: committed checks compare git blob bytes (platform-
    independent; .gitattributes enforces eol=lf so blobs and checkouts
    coincide on every OS); the working-tree check compares raw file
    bytes under the same eol=lf invariant."""
    pins = _SEC_MAINTENANCE_PIN_BYTES.get(rel)
    if pins is None:
        return False
    old_bytes, new_bytes = pins
    if anchor_bytes.count(old_bytes) != 1:
        return False
    return current_bytes == anchor_bytes.replace(old_bytes, new_bytes, 1)


class UnreadInputKeyError(AssertionError):
    pass


class ExpectedOutputMismatchError(AssertionError):
    pass


class InsensitiveInputLeafError(AssertionError):
    pass


class TrackedList:
    """Wraps a vector input list recursively and proves every element index is read."""

    def __init__(self, items: list[Any], prefix: str) -> None:
        self._prefix = prefix
        self._read_indices: set[int] = set()
        self._wrapped: list[Any] = []
        for idx, elem in enumerate(items):
            sub_p = f"{prefix}[{idx}]"
            if isinstance(elem, dict):
                self._wrapped.append(TrackedInput(elem, sub_p))
            elif isinstance(elem, list):
                self._wrapped.append(TrackedList(elem, sub_p))
            else:
                self._wrapped.append(elem)

    def __len__(self) -> int:
        return len(self._wrapped)

    def __getitem__(self, idx: int) -> Any:
        norm_i = idx if idx >= 0 else len(self._wrapped) + idx
        if 0 <= norm_i < len(self._wrapped):
            self._read_indices.add(norm_i)
        return self._wrapped[idx]

    def __iter__(self):
        for idx in range(len(self._wrapped)):
            self._read_indices.add(idx)
            yield self._wrapped[idx]

    def unread_paths(self) -> list[str]:
        missing: list[str] = []
        for idx, item in enumerate(self._wrapped):
            sub_p = f"{self._prefix}[{idx}]"
            if idx not in self._read_indices:
                missing.append(sub_p)
            elif isinstance(item, (TrackedInput, TrackedList)):
                missing.extend(item.unread_paths())
        return missing


class TrackedInput:
    """Wraps a vector input dict recursively and proves 100% of recorded input keys/elements are read."""

    def __init__(self, data: dict[str, Any], prefix: str = "") -> None:
        self._raw = data
        self._prefix = prefix
        self._read: set[str] = set()
        self._children: dict[str, Any] = {}
        for k, v in data.items():
            sub_p = f"{prefix}.{k}" if prefix else k
            if isinstance(v, dict):
                self._children[k] = TrackedInput(v, sub_p)
            elif isinstance(v, list):
                self._children[k] = TrackedList(v, sub_p)

    def __getitem__(self, key: str) -> Any:
        if key not in self._raw:
            raise KeyError(key)
        self._read.add(key)
        return self._children.get(key, self._raw[key])

    def get(self, key: str, default: Any = None) -> Any:
        if key in self._raw:
            return self[key]
        return default

    def __contains__(self, key: object) -> bool:
        if isinstance(key, str) and key in self._raw:
            self._read.add(key)
            return True
        return False

    def items(self):
        for k in self._raw:
            yield k, self[k]

    def keys(self):
        for k in self._raw:
            self._read.add(k)
            yield k

    def unread_paths(self) -> list[str]:
        missing: list[str] = []
        for k in self._raw:
            sub_p = f"{self._prefix}.{k}" if self._prefix else k
            if k not in self._read:
                missing.append(sub_p)
            elif k in self._children:
                missing.extend(self._children[k].unread_paths())
        return missing


def verify_vector_result(vid: str, tracked: TrackedInput, actual: dict[str, Any], expected: dict[str, Any]) -> None:
    unread = tracked.unread_paths()
    if unread:
        raise UnreadInputKeyError(f"Vector {vid} ignored recorded input path(s): {unread}")
    if set(actual.keys()) != set(expected.keys()) or actual != expected:
        raise ExpectedOutputMismatchError(
            f"Vector {vid} output mismatch!\n  Expected: {json.dumps(expected, sort_keys=True)}\n  Actual  : {json.dumps(actual, sort_keys=True)}"
        )


def derive_method_from_engines(engines: list[str]) -> str:
    eset = set(engines)
    has_sql = bool(eset & {"POSTGRES16_SQL", "SQLITE_STRICT_SQL"})
    has_ajv = "AJV_JSON_SCHEMA" in eset
    has_oa = "OPENAPI_3_1_AST" in eset
    has_ref = bool(eset & {"PYTHON_REFERENCE_ORACLE", "NODE_CRYPTO_REFERENCE_ORACLE"})
    if has_sql and has_ref:
        return "EXECUTABLE_SQL_AND_REFERENCE_ORACLE"
    if has_sql:
        return "EXECUTABLE_SQL_CONTRACT"
    if has_oa and has_ref:
        return "EXECUTABLE_OPENAPI_AND_REFERENCE_ORACLE"
    if has_ajv:
        return "EXECUTABLE_JSON_SCHEMA_CONTRACT"
    if has_ref:
        return "REFERENCE_SPEC_MODEL_ORACLE"
    raise AssertionError(f"No recognized engine invocations recorded: {engines}")


def run_cmd(cmd: list[str], cwd: Path = REPO_ROOT, input_text: str | None = None, encoding: str | None = None) -> str:
    proc = subprocess.run(cmd, cwd=str(cwd), input=input_text, text=True, encoding=encoding, capture_output=True, check=False)
    if proc.returncode != 0:
        raise RuntimeError(
            f"Command failed (exit {proc.returncode}): {' '.join(cmd)}\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr}"
        )
    return proc.stdout


def pick_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def _pg_tool_major(path: str) -> int | None:
    """Major version of a PostgreSQL binary via ``--version`` (None when
    unparsable). Used only for environment attestation (P10-04)."""
    try:
        proc = subprocess.run([path, "--version"], capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=10, check=False)
    except (OSError, subprocess.TimeoutExpired):
        return None
    m = re.search(r"\(PostgreSQL\)\s+(\d+)", proc.stdout or "")
    if m:
        return int(m.group(1))
    m = re.search(r"PostgreSQL\s+(\d+)", proc.stdout or "")
    return int(m.group(1)) if m else None


def find_pg_tool(name: str, require_major16: bool = False) -> str:
    """Locate a PostgreSQL binary. With require_major16 (ephemeral server
    binaries initdb/pg_ctl/postgres), only a PostgreSQL 16 binary is
    acceptable: PATH and versioned directories are all probed by actual
    ``--version`` major, and absence of any 16 binary fails closed with
    the majors that were found (P10-04 — never silently newest-wins).
    Client tools (psql/pg_config) keep the any-major discovery."""
    candidates: list[str] = []
    found = shutil.which(name)
    if found:
        candidates.append(found)
    for candidate in sorted(Path("/usr/lib/postgresql").glob(f"*/bin/{name}"), reverse=True):
        if candidate.is_file() and os.access(candidate, os.X_OK):
            candidates.append(str(candidate))
    program_files = os.environ.get("ProgramFiles", "")
    if program_files:
        for candidate in sorted(Path(program_files).glob(f"PostgreSQL/*/bin/{name}.exe"), reverse=True):
            if candidate.is_file():
                candidates.append(str(candidate))
    if not require_major16:
        if candidates:
            return candidates[0]
        raise FileNotFoundError(f"PostgreSQL binary {name!r} not found on PATH, /usr/lib/postgresql/*/bin, or %ProgramFiles%/PostgreSQL/*/bin")
    seen: list[tuple[str, int | None]] = []
    for cand in candidates:
        major = _pg_tool_major(cand)
        seen.append((cand, major))
        if major == 16:
            return cand
    raise FileNotFoundError(
        f"PostgreSQL 16 server binary {name!r} required for ephemeral-mode evidence but none found; "
        f"candidates probed (path, major): {seen}. Install PostgreSQL 16 or use TANPOPO_TEEP04_PG_ADMIN_DSN (P10-04)"
    )


def wrap_pg_daemon_cmd(cmd: list[str]) -> list[str]:
    if hasattr(os, "geteuid") and os.geteuid() == 0:
        if shutil.which("runuser"):
            return ["runuser", "-u", "postgres", "--", *cmd]
        return ["su", "-s", "/bin/sh", "postgres", "-c", " ".join(shlex.quote(c) for c in cmd)]
    return cmd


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
    assert len(canon) == 129 and len(canon_set) == 129
    assert rc9_tables.issubset(canon_set)
    return rc9_tables, canon_set


def check_files_and_governance(require_local_git_identity: bool) -> dict[str, Any]:
    checked_files: list[str] = []
    for rel in REQUIRED_MD_FILES + REQUIRED_CONTRACT_FILES + REQUIRED_VALIDATOR_FILES:
        p = SPEC_ROOT / rel
        if not p.is_file() or p.stat().st_size == 0:
            raise AssertionError(f"Missing or empty required TEEP-04 file: {rel}")
        raw_b = p.read_bytes()
        if b"\r\n" in raw_b:
            raise AssertionError(f"CRLF line endings detected in {rel}")
        if rel in REQUIRED_VALIDATOR_FILES:
            txt_v = raw_b.decode("utf-8")
            if ("." + "to_plain(") in txt_v:
                raise AssertionError(f"Bulk to_plain input bypass prohibited in {rel}")
            if re.search(r"^\s*_\s*=\s*.*inp\[", txt_v, re.M):
                raise AssertionError(f"Decorative unread-input discard (_ = inp[...]) prohibited in {rel}")
            if re.search(r"ALTER\s+TABLE\s+" + r"[^\n;#]+\s+DISABLE\s+TRIGGER", txt_v, re.I):
                raise AssertionError(f"AUDIT-P6-01 violation: trigger-disabling ALTER statement prohibited in {rel}")
            if re.search(r"DROP\s+TRIGGER\s+" + r"(?:(?:IF\s+EXISTS\s+)?(?:tanpopo\.)?trg_[a-z0-9_]*|[^\n;#]+\s+ON\s+[a-z_])", txt_v, re.I):
                raise AssertionError(f"AUDIT-P6-01 violation: trigger-dropping state reset prohibited in {rel}")
            if ("__" + "exception__") in txt_v:
                raise AssertionError(f"AUDIT-P6-02 violation: synthetic counterfactual exception sentinel prohibited in {rel}")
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

    has_upstream_anchor = (
        subprocess.run(
            ["git", "cat-file", "-e", f"{UPSTREAM_MAIN_ANCHOR}^{{commit}}"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            check=False,
        ).returncode
        == 0
    )
    rev_spec = f"{UPSTREAM_MAIN_ANCHOR}..HEAD" if has_upstream_anchor else "-1"
    commit_lines = [
        ln
        for ln in run_cmd(["git", "log", "--no-merges", rev_spec, "--format=%H|%an <%ae>|%cn <%ce>|%s"], encoding="utf-8").splitlines()
        if ln.strip()
    ]
    expected_identity_nfc = unicodedata.normalize("NFC", EXPECTED_GIT_IDENTITY)
    for ln in commit_lines:
        sha, auth_id, comm_id, subj = ln.split("|", 3)
        is_shallow_gh_pr_merge = (
            not has_upstream_anchor
            and comm_id == "GitHub <noreply@github.com>"
            and bool(re.fullmatch(r"Merge [0-9a-f]{40} into [0-9a-f]{40}", subj))
        )
        if unicodedata.normalize("NFC", auth_id) != expected_identity_nfc or (
            not is_shallow_gh_pr_merge and unicodedata.normalize("NFC", comm_id) != expected_identity_nfc
        ):
            raise AssertionError(f"Commit {sha} violated DEC-100 git identity: author={auth_id!r}, committer={comm_id!r}")

    if require_local_git_identity or os.environ.get("TANPOPO_ENFORCE_LOCAL_GIT_IDENTITY") == "1":
        author_ident = unicodedata.normalize("NFC", run_cmd(["git", "var", "GIT_AUTHOR_IDENT"], encoding="utf-8").strip())
        committer_ident = unicodedata.normalize("NFC", run_cmd(["git", "var", "GIT_COMMITTER_IDENT"], encoding="utf-8").strip())
        if not author_ident.startswith(expected_identity_nfc) or not committer_ident.startswith(expected_identity_nfc):
            raise AssertionError(f"Local git var mismatch: author={author_ident!r}, committer={committer_ident!r}")

    sec_maintenance_files_seen: set[str] = set()
    for line in run_cmd(["git", "status", "--porcelain"]).splitlines():
        if not line.strip():
            continue
        path_part = line[3:].strip().split(" -> ")[-1]
        if path_part.startswith(FORBIDDEN_MODIFIED_PREFIXES):
            if path_part in SEC_MAINTENANCE_EXCEPTION_FILES and has_upstream_anchor:
                anchor_bytes = _git_show_bytes_at(UPSTREAM_MAIN_ANCHOR, path_part)
                wt_path = REPO_ROOT / path_part
                current_bytes = wt_path.read_bytes() if wt_path.is_file() else None
                if (
                    anchor_bytes is not None
                    and current_bytes is not None
                    and _sec_maintenance_delta_ok(path_part, anchor_bytes, current_bytes)
                ):
                    sec_maintenance_files_seen.add(path_part)
                    continue
            raise AssertionError(f"Forbidden production/baseline file modification detected: {path_part}")

    if has_upstream_anchor:
        for line in run_cmd(["git", "diff", "--name-only", f"{UPSTREAM_MAIN_ANCHOR}..HEAD"]).splitlines():
            if line.strip().startswith(FORBIDDEN_MODIFIED_PREFIXES):
                rel = line.strip()
                if rel in SEC_MAINTENANCE_EXCEPTION_FILES:
                    anchor_bytes = _git_show_bytes_at(UPSTREAM_MAIN_ANCHOR, rel)
                    head_bytes = _git_show_bytes_at("HEAD", rel)
                    if (
                        anchor_bytes is not None
                        and head_bytes is not None
                        and _sec_maintenance_delta_ok(rel, anchor_bytes, head_bytes)
                    ):
                        sec_maintenance_files_seen.add(rel)
                        continue
                raise AssertionError(f"Forbidden committed production modification since {UPSTREAM_MAIN_ANCHOR}: {line}")

    if sec_maintenance_files_seen:
        gomod_text = (REPO_ROOT / "go.mod").read_text(encoding="utf-8")
        if not re.search(r"(?m)^\s*golang\.org/x/net\s+v0\.64\.0\s", gomod_text):
            raise AssertionError(
                "DEC-101 security-maintenance exception claimed but go.mod does not pin "
                f"golang.org/x/net {SEC_MAINTENANCE_XNET_VERSION}"
            )

    unit_files = sorted((REPO_ROOT / "docs/planning/units").glob("TP-IMP-*.md"))
    if len(unit_files) != 47:
        raise AssertionError(f"Expected 47 frozen RC9 TP-IMP units, found {len(unit_files)}")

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

    for md_path in sorted((REPO_ROOT / "docs/teep/03-architecture").rglob("*.md")) + sorted(SPEC_ROOT.rglob("*.md")):
        if md_path.name == "15-REVIEW-EVIDENCE-ACCEPTANCE-CRITERIA-AND-AUDIT-LINEAGE.md":
            continue
        for lineno, line in enumerate(md_path.read_text(encoding="utf-8").splitlines(), 1):
            low = line.lower()
            if "lock-free" in low and ("witness" in low or "3-step" in low or "tombstone" in low):
                raise AssertionError(
                    f"GPT6-LUNA-T04-04 regression: witness 'lock-free' claim in {md_path.relative_to(REPO_ROOT)}:{lineno}"
                )

    return {
        "checked_file_count": len(checked_files),
        "branch_commit_identities_verified": True,
        "git_identity_requirement": EXPECTED_GIT_IDENTITY,
        "hermetic_auditor_git_config_independent": True,
        "production_tree_delta_vs_anchor": (
            "SCOPED_SECURITY_MAINTENANCE_EXCEPTION_APPLIED"
            if sec_maintenance_files_seen
            else "NONE_BYTE_IDENTICAL_TO_ANCHOR"
        ),
        "security_maintenance_exception": (
            {
                "id": SEC_MAINTENANCE_EXCEPTION_ID,
                "anchor_commit": UPSTREAM_MAIN_ANCHOR,
                "files": sorted(sec_maintenance_files_seen),
                "go_toolchain": SEC_MAINTENANCE_GO_TOOLCHAIN,
                "golang_image": SEC_MAINTENANCE_GOLANG_IMAGE,
                "golang_x_net_version": SEC_MAINTENANCE_XNET_VERSION,
            }
            if sec_maintenance_files_seen
            else None
        ),
        "tp_imp_unit_count_unchanged": len(unit_files),
        "witness_lock_terminology_reconciled": True,
        "zero_decorative_input_reads_enforced": True,
        "zero_trigger_disable_bypass_enforced": True,
        "zero_counterfactual_exception_swallow_enforced": True,
    }


def check_markdown_links() -> dict[str, Any]:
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
                if not raw_target or raw_target.startswith(
                    ("#", "http://", "https://", "mailto:", "conversation://", "file://", "blob_ref://")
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


def check_openapi_and_proto_contracts(node_worker: NodeWorker) -> tuple[dict[str, Any], dict[str, dict[str, Any]]]:
    # Invoke the package entrypoint via node directly: node_modules/.bin/openapi-typescript
    # is a POSIX shell shim that cannot be exec'd on Windows (WinError 193).
    oats_cli = REPO_ROOT / "web/console/node_modules/openapi-typescript/bin/cli.js"
    if not oats_cli.is_file():
        raise AssertionError(f"openapi-typescript CLI missing at {oats_cli}; run 'npm ci --ignore-scripts' in web/console first")
    with tempfile.TemporaryDirectory(prefix="tanpopo_oats_") as tmpd:
        admin_ts = Path(tmpd) / "admin.d.ts"
        dp_ts = Path(tmpd) / "dp.d.ts"
        run_cmd(["node", str(oats_cli), str(SPEC_ROOT / "contracts/openapi/admin-v1-target.yaml"), "-o", str(admin_ts)])
        run_cmd(["node", str(oats_cli), str(SPEC_ROOT / "contracts/openapi/dataplane-v1-target.yaml"), "-o", str(dp_ts)])
        if admin_ts.stat().st_size < 1000 or dp_ts.stat().st_size < 1000:
            raise AssertionError("openapi-typescript generated unexpectedly small output")

    oa_out = node_worker.call("summary")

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
    tgt_rpcs, tgt_tags = parse_proto_tags(SPEC_ROOT / "contracts/proto/runtime_v1_1_target.proto")
    if not rc9_rpcs.issubset(tgt_rpcs):
        raise AssertionError(f"Missing RC9 RPCs in runtime_v1_1_target.proto: {sorted(rc9_rpcs - tgt_rpcs)}")
    for k, v in rc9_tags.items():
        if tgt_tags.get(k) != v:
            raise AssertionError(f"Protobuf tag mismatch for {k}: RC9={v}, target={tgt_tags.get(k)}")
    for k, v in {
        ("MediaUsage", "audio_input_millis"): 7,
        ("MediaUsage", "audio_output_millis"): 8,
        ("MediaUsage", "video_duration_millis"): 9,
        ("MediaUsage", "tts_utf8_chars"): 10,
        ("MediaUsage", "search_grounding_queries"): 11,
        ("MediaUsage", "raw_cost_override_pico_str"): 12,
    }.items():
        if tgt_tags.get(k) != v:
            raise AssertionError(f"Missing expected v1.1 MediaUsage tag {k}={v} (got {tgt_tags.get(k)})")

    summary = dict(oa_out["summary"])
    summary.update({
        "openapi_typescript_compiled": True,
        "protobuf_rc9_tags_preserved": len(rc9_tags),
        "protobuf_target_tags_total": len(tgt_tags),
        "tds_visual_identity_locked": False,
    })
    return summary, oa_out["dp_op_meta"]


def run_single_counterfactual_eval(
    vid: str,
    p_str: str,
    eval_fn: Callable[[], dict[str, Any]],
    allowed_err_codes: set[str],
) -> dict[str, Any]:
    """Executes one counterfactual perturbation under strict 4-class error separation (AUDIT-P6-02).

    Environment, infrastructure, and harness exceptions NEVER count as causal leaf sensitivity.
    """
    try:
        mut_out = eval_fn()
    except (HarnessEnvironmentError, HarnessInfrastructureError):
        raise
    except Exception as exc:
        raise HarnessCounterfactualExecutionError(
            f"AUDIT-P6-02 violation: counterfactual execution of {vid}.{p_str} raised {type(exc).__name__}: {exc}"
        ) from exc

    if not isinstance(mut_out, dict) or not mut_out:
        raise HarnessCounterfactualExecutionError(
            f"AUDIT-P6-02 violation: counterfactual execution of {vid}.{p_str} returned non-dict/empty output: {mut_out!r}"
        )
    for k, val in mut_out.items():
        if not isinstance(k, str) or k.startswith("__"):
            raise HarnessCounterfactualExecutionError(
                f"AUDIT-P6-02 violation: synthetic sentinel key {k!r} returned by {vid}.{p_str}"
            )
        if k.endswith("error_code") and isinstance(val, str) and val and val not in allowed_err_codes:
            raise HarnessCounterfactualExecutionError(
                f"AUDIT-P6-02 violation: uncataloged error_code {val!r} returned by {vid}.{p_str}"
            )
        if k == "error_codes" and isinstance(val, list):
            for code_item in val:
                if not isinstance(code_item, str) or code_item not in allowed_err_codes:
                    raise HarnessCounterfactualExecutionError(
                        f"AUDIT-P6-02 violation: uncataloged error_code {code_item!r} returned by {vid}.{p_str}"
                    )
    return mut_out


def run_negative_mutation_self_check(pg_sess: LibpqSession, allowed_err_codes: set[str]) -> dict[str, bool]:
    """Actively verifies input tracking, output matching, AUDIT-P6-01 libpq isolation, and AUDIT-P6-02 exception rejection."""
    t1 = TrackedInput({"used_key": 42, "ignored_key": 99})
    _ = t1["used_key"]
    caught_unread_dict = False
    try:
        verify_vector_result("SELF-CHECK-UNREAD-DICT", t1, {"ok": True}, {"ok": True})
    except UnreadInputKeyError:
        caught_unread_dict = True
    if not caught_unread_dict:
        raise AssertionError("Harness self-check FAILED: UnreadInputKeyError not raised for dict key!")

    t2 = TrackedInput({"arr": [10, 20]})
    _ = t2["arr"][0]
    caught_unread_list = False
    try:
        verify_vector_result("SELF-CHECK-UNREAD-LIST", t2, {"ok": True}, {"ok": True})
    except UnreadInputKeyError:
        caught_unread_list = True
    if not caught_unread_list:
        raise AssertionError("Harness self-check FAILED: UnreadInputKeyError not raised for list index!")

    t3 = TrackedInput({"used_key": 42})
    _ = t3["used_key"]
    caught_mismatch = False
    try:
        verify_vector_result("SELF-CHECK-MISMATCH", t3, {"ok": True, "count": 1}, {"ok": True, "count": 2})
    except ExpectedOutputMismatchError:
        caught_mismatch = True
    if not caught_mismatch:
        raise AssertionError("Harness self-check FAILED: ExpectedOutputMismatchError not raised!")

    def fake_decorative_eval(d: dict[str, Any]) -> dict[str, Any]:
        _read_but_discard = d["decorative_leaf"]
        return {"doubled": d["causal_leaf"] * 2}

    raw_sample = {"causal_leaf": 5, "decorative_leaf": "ignored"}
    base_out = fake_decorative_eval(raw_sample)
    caught_decorative = False
    for path_tup, orig_val in iter_leaf_paths(raw_sample):
        p_str = format_leaf_path(path_tup)
        mut = clone_with_mutated_leaf(raw_sample, path_tup, make_counterfactual_value("SELF", p_str, orig_val, {}))
        if fake_decorative_eval(mut) == base_out:
            caught_decorative = True
    if not caught_decorative:
        raise AssertionError("Harness self-check FAILED: counterfactual leaf perturbation missed decorative read!")

    # AUDIT-P6-02 regression self-check: exceptions, 4-class error preservation, and synthetic sentinels
    for bad_exc in (ValueError("bad hex"), RuntimeError("worker crash"), HarnessDefectError("sql 42P01")):
        caught_cf_exc = False
        try:
            def _raise_bad(exc_to_raise: Exception = bad_exc) -> dict[str, Any]:
                raise exc_to_raise

            run_single_counterfactual_eval("SELF-CF", "leaf", _raise_bad, allowed_err_codes)
        except HarnessCounterfactualExecutionError:
            caught_cf_exc = True
        if not caught_cf_exc:
            raise AssertionError(f"AUDIT-P6-02 self-check FAILED: {type(bad_exc).__name__} was not rejected!")

    for passthrough_cls in (HarnessEnvironmentError, HarnessInfrastructureError):
        preserved = False
        try:
            def _raise_infra(cls_to_raise: type[Exception] = passthrough_cls) -> dict[str, Any]:
                raise cls_to_raise("simulated infra/env fault")

            run_single_counterfactual_eval("SELF-CF", "leaf", _raise_infra, allowed_err_codes)
        except passthrough_cls:
            preserved = True
        if not preserved:
            raise AssertionError(f"4-class separation FAILED for {passthrough_cls.__name__}!")

    for bad_payload in ({"__" + "sentinel": "bad"}, {"error_code": "nonexistent_catalog_code_p7"}):
        caught_bad_payload = False
        try:
            run_single_counterfactual_eval("SELF-CF", "leaf", lambda p=bad_payload: p, allowed_err_codes)
        except HarnessCounterfactualExecutionError:
            caught_bad_payload = True
        if not caught_bad_payload:
            raise AssertionError(f"AUDIT-P6-02 self-check FAILED on invalid payload: {bad_payload!r}")

    # AUDIT-P6-01 regression self-check 1: literal "ERROR:" / "FATAL:" payloads must NOT falsely fail
    ok_lit, st_lit, out_lit = pg_sess.run_raw("SELECT 'User note: ERROR: benign payload\nFATAL: still data';")
    if not ok_lit or st_lit != "00000" or "ERROR: benign payload" not in out_lit:
        raise AssertionError(f"AUDIT-P6-01 self-check FAILED: literal ERROR payload misclassified: {(ok_lit, st_lit, out_lit)}")

    # AUDIT-P6-01 regression self-check 2: leaked open transaction block is rejected & auto-rolled back
    caught_open_tx = False
    try:
        pg_sess.run_raw("BEGIN; SELECT 1;")
    except HarnessDefectError:
        caught_open_tx = True
    if not caught_open_tx:
        raise AssertionError("AUDIT-P6-01 self-check FAILED: uncommitted BEGIN block was not rejected!")
    pg_sess.assert_idle_and_clean()

    # AUDIT-P6-01 regression self-check 3: failed tx with non-local SET SESSION AUTHORIZATION & GUC resets cleanly
    ok_div, st_div, _ = pg_sess.run_raw(
        "BEGIN; SET SESSION AUTHORIZATION tanpopo_dp_app; SELECT set_config('app.current_org_id', 'org_leak_probe', false); SELECT 1/0;",
        allow_extra_sqlstates={"22012"},
    )
    if ok_div or st_div != "22012":
        raise AssertionError(f"AUDIT-P6-01 self-check FAILED: expected SQLSTATE 22012, got {(ok_div, st_div)}")
    post_ident = pg_sess.query_ok(
        "SELECT session_user::text, current_user::text, COALESCE(current_setting('app.current_org_id', true), '');"
    ).strip()
    if post_ident != f"{pg_sess.baseline_user}|{pg_sess.baseline_user}|":
        raise AssertionError(f"AUDIT-P6-01 self-check FAILED: post-error session state leaked: {post_ident!r}")

    # AUDIT-P6-01/02 regression self-check 4: SQLSTATE firewall rejects non-business 42P01 / 42704 / GUC-22023 errors
    for bad_sql in (
        "SELECT * FROM tanpopo.nonexistent_table_p7;",
        "BEGIN; GRANT SELECT ON tanpopo.organizations TO nonexistent_role_p7; ROLLBACK;",
        "BEGIN; SET LOCAL SESSION AUTHORIZATION nonexistent_role_p7; ROLLBACK;",
    ):
        caught_firewall = False
        try:
            pg_sess.run_raw(bad_sql)
        except HarnessDefectError:
            caught_firewall = True
        if not caught_firewall:
            raise AssertionError(f"SQLSTATE firewall self-check FAILED on: {bad_sql}")
        pg_sess.assert_idle_and_clean()

    # AUDIT-P6-01 regression self-check 5: DSN replacement across bare URI, path+query URI, and key=value conninfo
    dsn_cases = [
        ("postgres://postgres:pw@127.0.0.1:55432", "postgres://postgres:pw@127.0.0.1:55432/verify_db"),
        ("postgresql://u:p@localhost:5432/postgres?sslmode=disable", "postgresql://u:p@localhost:5432/verify_db?sslmode=disable"),
        ("host=/tmp port=5432 dbname=postgres", "host=/tmp port=5432 dbname=verify_db"),
        ("host=/tmp port=5432 user=postgres", "host=/tmp port=5432 user=postgres dbname=verify_db"),
    ]
    for raw_dsn, exp_dsn in dsn_cases:
        got_dsn = replace_dsn_dbname(raw_dsn, "verify_db")
        if got_dsn != exp_dsn:
            raise AssertionError(f"replace_dsn_dbname self-check FAILED: {raw_dsn!r} -> {got_dsn!r} != {exp_dsn!r}")

    # AUDIT-PV71-F2 regression: transaction-control starters in sandbox steps are rejected BEFORE execution
    tx_control_cases = [
        ("COMMIT;", "COMMIT"),
        ("begin; SELECT 1;", "BEGIN"),
        ("SELECT 1; /*x*/ ROLLBACK;", "ROLLBACK"),
        ("START TRANSACTION; SELECT 1;", "START"),
        (
            "INSERT INTO tanpopo.organizations (id, slug, display_name, status, witness_org_digest, version, created_at_ms, updated_at_ms) "
            "VALUES ('org_pv71_probe', 'pv71-probe', 'PV71 Probe', 'ACTIVE', 'hmac-sha256:' || repeat('88', 32), 1, 1700000000000, 1700000000000); COMMIT;",
            "COMMIT",
        ),
    ]
    for bad_body, expect_kw in tx_control_cases:
        if find_tx_control_keyword(bad_body) != expect_kw:
            raise AssertionError(f"AUDIT-PV71-F2 self-check FAILED: keyword detection for {bad_body[:60]!r} != {expect_kw}")
        caught_tx_ctrl = False
        try:
            with pg_sess.rollback_sandbox() as sb_rej:
                sb_rej.run_step(bad_body)
        except HarnessDefectError:
            caught_tx_ctrl = True
        if not caught_tx_ctrl:
            raise AssertionError(f"AUDIT-PV71-F2 self-check FAILED: sandbox accepted transaction-control body {bad_body[:60]!r}")
        pg_sess.assert_idle_and_clean()
    for benign_body in (
        "SELECT 'COMMIT; ROLLBACK; BEGIN;';",
        "SELECT $$COMMIT$$, 'END'; -- ROLLBACK;\nSELECT 1;",
        "SELECT CASE WHEN true THEN 'RELEASE SAVEPOINT x' END;",
    ):
        if find_tx_control_keyword(benign_body) is not None:
            raise AssertionError(f"AUDIT-PV71-F2 self-check FAILED: literal/comment transaction keyword falsely detected in {benign_body[:60]!r}")
    with pg_sess.rollback_sandbox() as sb_ok:
        ok_benign, _, _ = sb_ok.run_step("SELECT 'COMMIT; ROLLBACK; BEGIN; RELEASE SAVEPOINT x;';")
        if not ok_benign:
            raise AssertionError("AUDIT-PV71-F2 self-check FAILED: benign literal transaction keywords inside sandbox step were rejected")
    pg_sess.assert_idle_and_clean()
    probe_cnt = pg_sess.query_ok("SELECT count(*)::text FROM tanpopo.organizations WHERE id='org_pv71_probe';").strip()
    if probe_cnt != "0":
        raise AssertionError("AUDIT-PV71-F2 self-check FAILED: rejected sandbox INSERT+COMMIT step persisted org_pv71_probe!")

    return {
        "unread_dict_key_detection_verified": True,
        "unread_list_index_detection_verified": True,
        "expected_output_mutation_detection_verified": True,
        "decorative_read_counterfactual_detection_verified": True,
        "counterfactual_harness_exception_rejection_verified": True,
        "libpq_literal_error_payload_immunity_verified": True,
        "libpq_open_tx_leak_detection_verified": True,
        "libpq_failed_tx_and_role_reset_verified": True,
        "sqlstate_firewall_non_business_error_rejection_verified": True,
        "dsn_dbname_replacement_shapes_verified": True,
        "libpq_sandbox_tx_control_rejection_verified": True,
        "libpq_sandbox_literal_tx_keyword_immunity_verified": True,
    }


def check_traceability_and_vectors(
    canon_set: set[str],
    ctv_doc: dict[str, Any],
    tracked_inputs: dict[str, TrackedInput],
    executed_results: dict[str, dict[str, Any]],
    ledger: ExecutionLedger,
    leaf_sensitivity: dict[str, tuple[int, int]],
    self_check_res: dict[str, bool],
) -> tuple[dict[str, Any], dict[str, Any]]:
    stm = json.loads((SPEC_ROOT / "data/specification-traceability-matrix.json").read_text(encoding="utf-8"))
    sac = json.loads((SPEC_ROOT / "data/specification-acceptance-criteria.json").read_text(encoding="utf-8"))
    lsm = json.loads((SPEC_ROOT / "data/lifecycle-state-machines.json").read_text(encoding="utf-8"))
    cec = json.loads((SPEC_ROOT / "data/canonical-error-catalog.json").read_text(encoding="utf-8"))
    rfel = json.loads((SPEC_ROOT / "data/review-findings-and-evidence-ledger.json").read_text(encoding="utf-8"))
    hgrm = json.loads((SPEC_ROOT / "data/historical-gap-reassessment-matrix.json").read_text(encoding="utf-8"))
    rral = json.loads((SPEC_ROOT / "data/residual-risks-and-assurance-ledger.json").read_text(encoding="utf-8"))

    # Verify CSV parity on conformance-test-vectors.csv
    with (SPEC_ROOT / "data/conformance-test-vectors.csv").open(encoding="utf-8") as cf:
        csv_rows = list(csv.DictReader(cf))
    if len(csv_rows) != len(ctv_doc["vectors"]):
        raise AssertionError(f"conformance-test-vectors.csv row count {len(csv_rows)} != JSON {len(ctv_doc['vectors'])}")
    for cr, jv in zip(csv_rows, ctv_doc["vectors"]):
        if cr["vector_id"] != jv["vector_id"] or cr["verification_method"] != jv["verification_method"]:
            raise AssertionError(f"CSV/JSON drift on vector {jv['vector_id']}")
        if json.loads(cr["input"]) != jv["input"] or json.loads(cr["expected_output"]) != jv["expected_output"]:
            raise AssertionError(f"CSV/JSON payload drift on vector {jv['vector_id']}")

    afs = {f["feature_id"] for f in json.loads((PROD_ROOT / "02c-business-analysis/data/authoritative-feature-scope.json").read_text())["features"]}
    brs = {b["br_id"] for b in json.loads((PROD_ROOT / "02c-business-analysis/data/business-requirements.json").read_text())["business_requirements"]}
    brules = {r["id"] for r in json.loads((PROD_ROOT / "02c-business-analysis/data/business-rules.json").read_text())["business_rules"]}
    upstream_ac_raw = (PROD_ROOT / "02c-business-analysis/data/acceptance-criteria.json").read_bytes()
    upstream_acs = json.loads(upstream_ac_raw.decode("utf-8"))["acceptance_criteria"]
    acs = {a["ac_id"] for a in upstream_acs}
    lcs = {l["id"] for l in json.loads((PROD_ROOT / "02c-business-analysis/data/resource-lifecycle-models.json").read_text())["lifecycle_models"]}
    adrs_doc = json.loads((ARCH_ROOT / "data/adr-register.json").read_text())
    adrs = {a["adr_id"] for a in adrs_doc["proposed_adrs"]}
    strats = {s["id"] for s in adrs_doc["upstream_strategic_decisions_preserved"]}
    penr = json.loads((PROD_ROOT / "02b-scope-lock/data/preserved-enablers-nfrs-risks.json").read_text())
    archs = {x["id"] for x in penr["architectural_enablers"]}
    nfrs = {x["id"] for x in penr["non_functional_requirements"]}
    fnds = {x["id"] for x in penr["foundational_backlog"]}
    inns = {x["id"] for x in penr["innovations"]}

    rows = stm["features"]
    assert {r["feature_id"] for r in rows} == afs and len(rows) == 153
    assert set().union(*(r["br_ids"] for r in rows)) == brs
    assert set().union(*(r["brule_ids"] for r in rows)) == brules
    assert set().union(*(r["ac_ids"] for r in rows)) == acs
    assert set().union(*(r["lifecycle_ids"] for r in rows)) == lcs
    assert set().union(*(r["adr_ids"] for r in rows)) == adrs
    assert set().union(*(r["strategic_decision_ids"] for r in rows)) == strats
    assert set().union(*(r["arch_ids"] for r in rows)) == archs
    assert set().union(*(r["nfr_ids"] for r in rows)) == nfrs
    assert set().union(*(r["fnd_ids"] for r in rows)) == fnds
    assert set().union(*(r["inn_ids"] for r in rows)) == inns
    assert set().union(*(r["sql_tables"] for r in rows)) == canon_set
    # Pass 17 (P16-01): the traceability register's declared canonical
    # count must strict-int equal the live canonical set size (the gate
    # anchors it hermetically to the rows union, the golden, and the
    # SQLite contract; this mirror anchors it to executed reality).
    if not strict_int_eq(stm.get("canonical_sql_table_count"), len(canon_set)):
        raise AssertionError(
            f"specification-traceability-matrix.json canonical_sql_table_count={stm.get('canonical_sql_table_count')!r} "
            f"is not a strict int equal to the live canonical set {len(canon_set)} (P16-01)"
        )
    assert {m["lifecycle_id"] for m in lsm["lifecycles"]} == lcs

    err_codes = {e["error_code"] for e in cec["errors"]}
    allowed_exits = {0, 2, 10, 14, 22, 30, 31}
    for e in cec["errors"]:
        if e["cli_exit_code"] not in allowed_exits:
            raise AssertionError(f"Forbidden CLI exit code in {e['error_code']}: {e['cli_exit_code']}")
    for m in lsm["lifecycles"]:
        for ft in m["forbidden_transitions"]:
            if ft["canonical_error_code"] not in err_codes:
                raise AssertionError(f"Unknown error code {ft['canonical_error_code']} in {m['lifecycle_id']}")

    vectors = ctv_doc["vectors"]
    if len(vectors) != 61:
        raise AssertionError(f"Expected 61 conformance vectors, got {len(vectors)}")
    if set(executed_results.keys()) != {v["vector_id"] for v in vectors}:
        raise AssertionError(f"Unexecuted or extra vectors: {set(executed_results.keys()) ^ {v['vector_id'] for v in vectors}}")

    per_vector_report: list[dict[str, Any]] = []
    axis_drift_cnt = 0
    for v in vectors:
        vid = v["vector_id"]
        if v.get("production_runtime_verified") is not False or v.get("production_verification_status") != "UNVERIFIED_IN_PRODUCTION_RUNTIME":
            raise AssertionError(f"Vector {vid} falsely claims production runtime verification at TEEP-04 gate")
        tr_in = tracked_inputs[vid]
        actual_out = executed_results[vid]
        verify_vector_result(vid, tr_in, actual_out, v["expected_output"])

        engines = ledger.engines_for(vid)
        if not engines:
            raise AssertionError(f"Vector {vid} recorded 0 live engine/oracle invocations!")
        measured_exec = ledger.is_executable_contract_verified(vid)
        measured_ref = ledger.is_reference_oracle_verified(vid)
        measured_method = derive_method_from_engines(engines)
        if (
            measured_exec != bool(v["executable_contract_verified"])
            or measured_ref != bool(v["reference_oracle_verified"])
            or measured_method != v["verification_method"]
        ):
            axis_drift_cnt += 1
            raise AssertionError(
                f"AUDIT-P5-04 axis drift on {vid}: intended=({v['executable_contract_verified']}, {v['reference_oracle_verified']}, {v['verification_method']}) vs measured=({measured_exec}, {measured_ref}, {measured_method}, engines={engines})"
            )

        for k, val in actual_out.items():
            if k.endswith("error_code") and isinstance(val, str) and val not in err_codes:
                raise AssertionError(f"Vector {vid} returned uncataloged error_code: {val}")
            if k == "error_codes" and isinstance(val, list):
                for code_item in val:
                    if code_item not in err_codes:
                        raise AssertionError(f"Vector {vid} returned uncataloged error_code: {code_item}")

        leaf_tot, leaf_sens = leaf_sensitivity[vid]
        per_vector_report.append({
            "vector_id": vid,
            "suite": v["suite"],
            "engines_invoked": engines,
            "verification_method": measured_method,
            "structurally_validated": True,
            "reference_oracle_verified": measured_ref,
            "executable_contract_verified": measured_exec,
            "production_runtime_verified": False,
            "unread_input_key_count": len(tr_in.unread_paths()),
            "input_leaf_count": leaf_tot,
            "causally_sensitive_leaf_count": leaf_sens,
            "expected_output_key_count": len(v["expected_output"]),
            "verified_output_key_count": len(actual_out),
            "exact_deep_equality_verified": actual_out == v["expected_output"],
        })

    dyn_intended_cnt = len(vectors)
    dyn_actual_exec_cov = sum(1 for r in per_vector_report if r["engines_invoked"] and r["exact_deep_equality_verified"])
    dyn_struct_cnt = sum(1 for r in per_vector_report if r["structurally_validated"])
    dyn_ref_cnt = sum(1 for r in per_vector_report if r["reference_oracle_verified"])
    dyn_exec_cnt = sum(1 for r in per_vector_report if r["executable_contract_verified"])
    dyn_dual_cnt = sum(1 for r in per_vector_report if r["executable_contract_verified"] and r["reference_oracle_verified"])
    dyn_prod_cnt = sum(1 for r in per_vector_report if r["production_runtime_verified"])
    dyn_unread_cnt = sum(r["unread_input_key_count"] for r in per_vector_report)
    dyn_leaves_tot = sum(r["input_leaf_count"] for r in per_vector_report)
    dyn_leaves_sens = sum(r["causally_sensitive_leaf_count"] for r in per_vector_report)
    dyn_leaves_unver = dyn_leaves_tot - dyn_leaves_sens
    dyn_partial_cnt = sum(1 for r in per_vector_report if not r["exact_deep_equality_verified"] or r["verified_output_key_count"] != r["expected_output_key_count"])
    dyn_methods: dict[str, int] = {}
    for r in per_vector_report:
        dyn_methods[r["verification_method"]] = dyn_methods.get(r["verification_method"], 0) + 1

    if dyn_leaves_unver != 0:
        raise AssertionError(f"Found {dyn_leaves_unver} input leaves without causal perturbation proof!")

    cov = ctv_doc["coverage_breakdown"]
    # P14-01: strict-int equality for every declared coverage count
    # (integral floats/bools are type drift, never acceptable), including
    # actual_execution_coverage_count and the method-breakdown dict.
    for _field, _dyn in (
        ("intended_coverage_count", dyn_intended_cnt),
        ("actual_execution_coverage_count", dyn_actual_exec_cov),
        ("structural_validation_count", dyn_struct_cnt),
        ("reference_oracle_verification_count", dyn_ref_cnt),
        ("reference_model_verification_count", dyn_ref_cnt),
        ("executable_contract_verification_count", dyn_exec_cnt),
        ("dual_contract_and_oracle_verification_count", dyn_dual_cnt),
        ("production_runtime_verification_count", dyn_prod_cnt),
    ):
        if not strict_int_eq(cov.get(_field), _dyn):
            raise AssertionError(
                f"conformance-test-vectors.json coverage_breakdown.{_field}={cov.get(_field)!r} "
                f"is not strict-int equal to live execution {_dyn} (P14-01)"
            )
    if not strict_int_dict_eq(cov.get("verification_method_breakdown"), dyn_methods):
        raise AssertionError(
            "conformance-test-vectors.json coverage_breakdown.verification_method_breakdown "
            f"is not strict-int equal to live execution {dyn_methods} (P14-01)"
        )
    if not strict_int_eq(ctv_doc.get("vector_count"), len(vectors)):
        raise AssertionError(
            f"conformance-test-vectors.json vector_count={ctv_doc.get('vector_count')!r} "
            f"is not a strict int equal to its rows {len(vectors)} (P14-01)"
        )

    exec_report = {
        "mission": "TEEP-04",
        "remediation_ref": "AUDIT-P6-01..02, AUDIT-P5-01..04 & GPT6-LUNA-T04-02 (Wire-Protocol Isolated 5-Way Conformance & Zero-Exception Counterfactual Sensitivity Report)",
        "harness_self_check": self_check_res,
        "five_way_verification_distinction": {
            "intended_coverage_count": dyn_intended_cnt,
            "actual_execution_coverage_count": dyn_actual_exec_cov,
            "reference_model_verification_count": dyn_ref_cnt,
            "executable_contract_verification_count": dyn_exec_cnt,
            "dual_contract_and_oracle_verification_count": dyn_dual_cnt,
            "production_runtime_verification_count": dyn_prod_cnt,
        },
        "total_vectors": len(per_vector_report),
        "structural_validation_count": dyn_struct_cnt,
        "executable_contract_verification_count": dyn_exec_cnt,
        "reference_oracle_verification_count": dyn_ref_cnt,
        "dual_contract_and_oracle_verification_count": dyn_dual_cnt,
        "production_runtime_verification_count": dyn_prod_cnt,
        "intended_vs_actual_axis_drift_count": axis_drift_cnt,
        "verification_method_breakdown": dyn_methods,
        "unread_input_keys_total": dyn_unread_cnt,
        "total_input_leaves_perturbed": dyn_leaves_tot,
        "causally_sensitive_input_leaves_verified": dyn_leaves_sens,
        "counterfactual_harness_or_infra_exceptions": 0,
        "perturbation_unverified_leaf_count": dyn_leaves_unver,
        "partial_expected_output_matches": dyn_partial_cnt,
        "shuffled_execution_order_determinism_verified": bool(
            self_check_res.get("shuffled_order_determinism_and_state_invariance_verified")
        ),
        "vectors": per_vector_report,
    }

    is_shallow_repo = run_cmd(["git", "rev-parse", "--is-shallow-repository"]).strip() == "true"
    if hashlib.sha256(upstream_ac_raw).hexdigest() != sac["upstream_acceptance_criteria_sha256"]:
        raise AssertionError("Upstream TEEP-02C acceptance-criteria.json SHA-256 mismatch against persisted register!")
    if (
        subprocess.run(
            ["git", "cat-file", "-e", "d29ddd4da579e5a43b91ead012811b692eff60c7^{commit}"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            check=False,
        ).returncode
        == 0
    ):
        d29_ac_raw = subprocess.check_output(
            ["git", "show", "d29ddd4da579e5a43b91ead012811b692eff60c7:docs/teep/02-product/02c-business-analysis/data/acceptance-criteria.json"],
            cwd=str(REPO_ROOT),
        )
        if hashlib.sha256(d29_ac_raw).hexdigest() != hashlib.sha256(upstream_ac_raw).hexdigest():
            raise AssertionError("Upstream TEEP-02C acceptance-criteria.json diverged from d29ddd4da579e5a43b91ead012811b692eff60c7!")
    sac_by_id = {a["ac_id"]: a for a in sac["acceptance_criteria"]}
    if set(sac_by_id.keys()) != acs or len(sac["acceptance_criteria"]) != 480 or not strict_int_eq(sac.get("production_runtime_verified_count"), 0):
        raise AssertionError("specification-acceptance-criteria.json count or runtime status mismatch (strict-int production_runtime_verified_count required, P14-01)!")
    for up_ac in upstream_acs:
        persisted = sac_by_id[up_ac["ac_id"]]
        if persisted["given_when_then"] != up_ac["given_when_then"] or persisted["title"] != up_ac["title"]:
            raise AssertionError(f"AC text drift in {up_ac['ac_id']}")

    if hgrm["rr_t04_rev_01_status"] != EXPECTED_OBLIGATION_STATUSES["RR-T04-REV-01"] or not strict_int_eq(hgrm.get("reassessment_dimension_count"), 5) or not strict_int_eq(hgrm.get("reassessment_dimension_count"), len(hgrm.get("reassessment_matrix") or [])):
        raise AssertionError("historical-gap-reassessment-matrix.json invalid status or dimension count (strict-int required, P14-01); RR-T04-REV-01 mirror must equal the DEC-102 golden status")
    fsr = hgrm["forensic_search_record"]
    if not strict_int_eq(fsr.get("surviving_subagent_transcript_files_found"), 0) or fsr["verbatim_recovery_possible"] is not False:
        raise AssertionError("Forensic search record inconsistent with post-compaction disk state (strict-int surviving count required, P14-01)")
    # Pass 17 (P16-01): surviving generator-artifact RECORDED values
    # (filename, byte_size, sha256) must strict-int/exact equal the
    # golden pins anchored to DOC-15 section 3.1 and git history. The
    # original files are absent from the repository; this verifies the
    # recorded values, never the absent artifacts' bytes.
    _actual_artifacts = fsr.get("surviving_prereview_v1_generator_artifacts")
    _actual_artifact_tuples = (
        [
            (a.get("filename"), a.get("byte_size"), a.get("sha256"))
            if isinstance(a, dict) else (None, None, None)
            for a in _actual_artifacts
        ]
        if isinstance(_actual_artifacts, list) else None
    )
    _artifacts_ok = (
        _actual_artifact_tuples is not None
        and len(_actual_artifact_tuples) == len(EXPECTED_FORENSIC_ARTIFACTS)
        and all(
            _fn == _wfn and strict_int_eq(_sz, _wsz) and _sha == _wsha
            for (_fn, _sz, _sha), (_wfn, _wsz, _wsha) in zip(_actual_artifact_tuples, EXPECTED_FORENSIC_ARTIFACTS)
        )
    )
    if not _artifacts_ok:
        raise AssertionError(
            "historical-gap forensic surviving artifact recorded values drift from golden pins "
            f"(actual={_actual_artifact_tuples!r}, P16-01)"
        )

    if rfel.get("rr_t04_rev_01_status") != EXPECTED_OBLIGATION_STATUSES["RR-T04-REV-01"] or type(rfel.get("finding_count")) is not int or rfel.get("finding_count") != len(rfel["findings"]):
        raise AssertionError("review-findings-and-evidence-ledger.json must mirror the DEC-102 golden RR-T04-REV-01 status and carry a strict-int finding_count equal to its rows (P12-04, DEC-102)")
    # P14-01: the validator previously never recomputed
    # provenance_breakdown; mirror the gate's strict-int per-class
    # recomputation so both layers reject float/bool dict drift.
    _actual_prov = Counter(str(f.get("provenance_class", "")) for f in rfel["findings"])
    if not strict_int_dict_eq(rfel.get("provenance_breakdown"), dict(_actual_prov)):
        raise AssertionError("review-findings-and-evidence-ledger.json provenance_breakdown is not strict-int equal to per-class recomputation from finding rows (P14-01)")
    # Pass 17 (P16-01): checkpoint findings_logged goldens mirrored at
    # L5 (strict-int + value). The gate additionally anchors each block
    # to the ledger at its own historical commit; this mirror ensures
    # the validator layer alone also rejects float/wrong/missing drift.
    _ckpt_doc = json.loads((SPEC_ROOT / "validation/remediation-progress-checkpoint.json").read_text(encoding="utf-8"))
    for _block, (_anchor, _golden_logged) in sorted(EXPECTED_CHECKPOINT_FINDINGS_LOGGED.items()):
        _blk = _ckpt_doc.get(_block) if isinstance(_ckpt_doc, dict) else None
        _declared_logged = _blk.get("findings_logged") if isinstance(_blk, dict) else None
        if not strict_int_eq(_declared_logged, _golden_logged):
            raise AssertionError(
                f"remediation-progress-checkpoint.json {_block}.findings_logged={_declared_logged!r} "
                f"is not a strict int equal to golden {_golden_logged} (P16-01)"
            )
    # P10-01/P12-01 (L5 defense in depth; goldens owned by the gate module):
    # checkpoint (SHA, role, description) triples, issued severities,
    # per-finding text hashes and resolution statuses, per-obligation
    # hashes and statuses, and MAC statuses must match the golden maps
    # even when every artifact was tampered consistently. Missing fields
    # fail here with a named diagnostic.
    actual_checkpoints = [(c.get("commit_sha"), c.get("role"), c.get("description")) for c in rfel["verified_git_checkpoints"]]
    if actual_checkpoints != list(EXPECTED_CHECKPOINTS):
        raise AssertionError(f"Checkpoint (SHA, role, description) identities drift from golden set (P12-01): {actual_checkpoints} != {list(EXPECTED_CHECKPOINTS)}")
    for c_row in rfel["verified_git_checkpoints"]:
        if c_row.get("reachable_from_head") is not True:
            raise AssertionError(f"Checkpoint {c_row.get('commit_sha')} reachable_from_head is not true (derived claim drift)")
    actual_severities = {f["finding_id"]: f.get("severity") for f in rfel["findings"]}
    if actual_severities != EXPECTED_SEVERITIES:
        raise AssertionError(f"Finding severities drift from golden issued severities (P10-02a): {actual_severities}")
    actual_mac = {m["gate_criterion_id"]: m.get("verification_status") for m in sac["mission_gate_criteria"]}
    if actual_mac != EXPECTED_MAC_STATUSES:
        raise AssertionError(f"MAC verification statuses drift from golden map (P10-02b): {actual_mac}")
    # P12-01 (L5): immutable-text hashes and governance-controlled
    # resolution statuses for every finding, mirrored at the gate.
    actual_finding_hashes = {f["finding_id"]: finding_row_hash(f) for f in rfel["findings"]}
    if actual_finding_hashes != EXPECTED_FINDING_HASHES:
        drift = sorted(k for k in set(actual_finding_hashes) | set(EXPECTED_FINDING_HASHES) if actual_finding_hashes.get(k) != EXPECTED_FINDING_HASHES.get(k))[:5]
        raise AssertionError(f"Finding immutable-text hashes drift from golden pinning in {drift} (P12-01)")
    actual_resolutions = {f["finding_id"]: f.get("resolution_status") for f in rfel["findings"]}
    if actual_resolutions != EXPECTED_RESOLUTION_STATUSES:
        drift = sorted(k for k in set(actual_resolutions) | set(EXPECTED_RESOLUTION_STATUSES) if actual_resolutions.get(k) != EXPECTED_RESOLUTION_STATUSES.get(k))[:5]
        raise AssertionError(f"Finding resolution_statuses drift from governance golden map in {drift} (P12-01)")
    for c_row in rfel["verified_git_checkpoints"]:
        sha = c_row["commit_sha"]
        if not re.fullmatch(r"[0-9a-f]{40}", sha):
            raise AssertionError(f"Malformed git checkpoint SHA: {sha}")
        if not is_shallow_repo:
            if run_cmd(["git", "cat-file", "-t", sha]).strip() != "commit":
                raise AssertionError(f"Missing historical git commit {sha}")

    # P14-01: DOC-15 §10.1 already claimed a validator obligation_count
    # assert; DOC-15 §11 corrects the record and this mirror makes it true.
    if not strict_int_eq(rral.get("obligation_count"), len(rral["items"])):
        raise AssertionError(
            f"residual-risks-and-assurance-ledger.json obligation_count={rral.get('obligation_count')!r} "
            f"is not a strict int equal to its rows {len(rral['items'])} (P14-01)"
        )
    obligations_by_id = {o["id"]: o for o in rral["items"]}
    # P12-01 same-class sweep (L5): every obligation text/status golden-pinned.
    actual_obligation_hashes = {o["id"]: obligation_row_hash(o) for o in rral["items"]}
    if actual_obligation_hashes != EXPECTED_OBLIGATION_HASHES:
        drift = sorted(k for k in set(actual_obligation_hashes) | set(EXPECTED_OBLIGATION_HASHES) if actual_obligation_hashes.get(k) != EXPECTED_OBLIGATION_HASHES.get(k))[:5]
        raise AssertionError(f"Obligation text hashes drift from golden pinning in {drift} (P12-01)")
    actual_obligation_statuses = {o["id"]: o.get("status") for o in rral["items"]}
    if actual_obligation_statuses != EXPECTED_OBLIGATION_STATUSES:
        drift = sorted(k for k in set(actual_obligation_statuses) | set(EXPECTED_OBLIGATION_STATUSES) if actual_obligation_statuses.get(k) != EXPECTED_OBLIGATION_STATUSES.get(k))[:5]
        raise AssertionError(f"Obligation statuses drift from governance golden map in {drift} (P12-01)")
    # DEC-102 (L5 mirror of the hermetic guard): the single authorized
    # closure is RR-T04-REV-01 carrying ACCEPTANCE_CLOSED_STATUS while
    # the durable formal-acceptance record verifies against its golden
    # identity. Any other non-open status is a premature closure.
    try:
        _acceptance_doc = json.loads(ACCEPTANCE_JSON.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, ValueError):
        _acceptance_doc = None
    _acceptance_errors = check_formal_acceptance(_acceptance_doc)
    if _acceptance_errors:
        raise AssertionError(f"Formal acceptance record invalid (DEC-102 fail-closed): {_acceptance_errors[:3]}")
    # P10-05: premature_closures is computed from primary rows (never a
    # literal); the fail-closed assert below guards it.
    premature_closures = unauthorized_closures(rral["items"], True)
    if premature_closures:
        _offenders = [o["id"] for o in rral["items"] if o.get("status") not in {"OPEN", "OPEN_UNVERIFIED_IN_PRODUCTION", "BLOCKED"} and not (o.get("id") == "RR-T04-REV-01" and o.get("status") == ACCEPTANCE_CLOSED_STATUS)]
        raise AssertionError(f"Prematurely closed assurance item(s) {_offenders[:5]}: closure requires DEC-102 formal acceptance record")
    if obligations_by_id["GATE-REL-07"]["status"] != "BLOCKED" or obligations_by_id["RR-T04-REV-01"]["status"] != ACCEPTANCE_CLOSED_STATUS or obligations_by_id["RR-T04-CTV-01"]["status"] != "OPEN_UNVERIFIED_IN_PRODUCTION":
        raise AssertionError("Mandatory governance/review/runtime obligations altered!")

    trace_summary = {
        "features_mapped": len(rows),
        # P10-05: computed from primary traceability rows, never a literal.
        "domains_mapped": len({str(r.get("domain_id")) for r in rows}),
        "br_mapped": len(brs),
        "brule_mapped": len(brules),
        "ac_mapped_and_persisted": len(sac_by_id),
        "mission_gate_criteria_persisted": len(sac["mission_gate_criteria"]),
        "lifecycle_models_verified": len(lcs),
        "adrs_mapped": len(adrs),
        "strategic_decisions_mapped": len(strats),
        "canonical_errors_verified": len(err_codes),
        "conformance_vectors_intended_coverage": dyn_intended_cnt,
        "conformance_vectors_actual_execution_coverage": dyn_actual_exec_cov,
        "conformance_vectors_registered": len(per_vector_report),
        "conformance_vectors_structurally_validated": dyn_struct_cnt,
        "conformance_vectors_executable_contract_verified": dyn_exec_cnt,
        "conformance_vectors_reference_oracle_verified": dyn_ref_cnt,
        "conformance_vectors_dual_contract_and_oracle_verified": dyn_dual_cnt,
        "conformance_vectors_production_runtime_verified": dyn_prod_cnt,
        "conformance_intended_vs_actual_axis_drift": axis_drift_cnt,
        "conformance_unread_input_keys": dyn_unread_cnt,
        "conformance_input_leaves_perturbed": dyn_leaves_tot,
        "conformance_causally_sensitive_leaves_verified": dyn_leaves_sens,
        "conformance_counterfactual_exceptions": 0,
        "conformance_perturbation_unverified_leaves": dyn_leaves_unver,
        "conformance_partial_output_matches": dyn_partial_cnt,
        "conformance_shuffled_order_determinism_verified": bool(
            self_check_res.get("shuffled_order_determinism_and_state_invariance_verified")
        ),
        "historical_reassessment_dimensions_verified": len(hgrm["reassessment_matrix"]),
        "audited_review_findings_logged": len(rfel["findings"]),
        "open_assurance_obligations_preserved": len(rral["items"]),
        "premature_closures": premature_closures,
        "rr_t04_rev_01_status": obligations_by_id["RR-T04-REV-01"]["status"],
        "rr_t04_ctv_01_status": obligations_by_id["RR-T04-CTV-01"]["status"],
        "gate_rel_07_status": obligations_by_id["GATE-REL-07"]["status"],
    }
    return trace_summary, exec_report


def main() -> int:
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8")  # type: ignore[attr-defined]
        except (AttributeError, ValueError, OSError):
            pass
    parser = argparse.ArgumentParser(description="Validate TEEP-04 specification & contract package.")
    parser.add_argument("--pg-admin-dsn", default=os.environ.get("TANPOPO_TEEP04_PG_ADMIN_DSN", ""))
    parser.add_argument("--check-summary-sync", action="store_true")
    parser.add_argument("--require-local-git-identity", action="store_true")
    args = parser.parse_args()

    rc9_tables, canon_set = load_canonical_129_tables()
    ctv_doc = json.loads((SPEC_ROOT / "data/conformance-test-vectors.json").read_text(encoding="utf-8"))
    cec_doc = json.loads((SPEC_ROOT / "data/canonical-error-catalog.json").read_text(encoding="utf-8"))
    allowed_err_codes = {e["error_code"] for e in cec_doc["errors"]}
    vectors = ctv_doc["vectors"]
    by_id = {v["vector_id"]: v for v in vectors}
    tracked_inputs = {v["vector_id"]: TrackedInput(v["input"]) for v in vectors}
    executed_results: dict[str, dict[str, Any]] = {}
    ledger = ExecutionLedger()
    leaf_sensitivity: dict[str, tuple[int, int]] = {}
    self_check_res: dict[str, bool] = {}

    gov = check_files_and_governance(require_local_git_identity=args.require_local_git_identity)

    node_worker = NodeWorker(REPO_ROOT)
    sql_harness = SqlConformanceHarness(
        SPEC_ROOT, canon_set, node_worker, run_cmd, find_pg_tool, pick_free_port, wrap_pg_daemon_cmd, args.pg_admin_dsn
    )
    try:
        oa_proto, dp_ops = check_openapi_and_proto_contracts(node_worker)
        sql_res = sql_harness.setup(by_id["CTV-WIT-07"]["input"], by_id["CTV-WIT-11"]["input"])
        assert sql_harness.pg_empty_c is not None
        self_check_res = run_negative_mutation_self_check(sql_harness.pg_empty_c, allowed_err_codes)
        sql_harness.assert_all_sessions_and_state_clean("harness_self_check")
        self_check_res.update(sql_harness.verify_fingerprint_sensitivity())
        sql_harness.assert_all_sessions_and_state_clean("fingerprint_sensitivity_probe")

        # 1. Primary execution pass in natural registered vector order (0 special-case ordering hacks)
        for v in vectors:
            vid = v["vector_id"]
            if vid in SQL_VECTOR_IDS:
                executed_results[vid] = sql_harness.eval_sql_vector(vid, tracked_inputs[vid], ledger, perturb_mode=False)
            else:
                executed_results[vid] = eval_non_sql_vector(vid, v["suite"], tracked_inputs[vid], ledger, node_worker, dp_ops)

        # 2. 100% live counterfactual single-leaf perturbation pass (0 exceptions counted as sensitivity)
        pert_ledger = ExecutionLedger()
        for v in vectors:
            vid = v["vector_id"]
            leaves = iter_leaf_paths(v["input"])
            if not leaves:
                raise AssertionError(f"Vector {vid} has 0 input leaves!")
            sens_cnt = 0
            for path_tup, orig_val in leaves:
                p_str = format_leaf_path(path_tup)
                cf_val = make_counterfactual_value(vid, p_str, orig_val, sql_harness.ctx_tokens)
                if cf_val == orig_val:
                    raise AssertionError(f"Counterfactual value identical to original for {vid}.{p_str}: {orig_val!r}")
                mut_inp = clone_with_mutated_leaf(v["input"], path_tup, cf_val)
                if vid in SQL_VECTOR_IDS:
                    mut_out = run_single_counterfactual_eval(
                        vid,
                        p_str,
                        lambda m_in=mut_inp, v_id=vid: sql_harness.eval_sql_vector(v_id, m_in, pert_ledger, perturb_mode=True),
                        allowed_err_codes,
                    )
                else:
                    mut_out = run_single_counterfactual_eval(
                        vid,
                        p_str,
                        lambda m_in=mut_inp, v_id=vid, v_suite=v["suite"]: eval_non_sql_vector(
                            v_id, v_suite, m_in, pert_ledger, node_worker, dp_ops
                        ),
                        allowed_err_codes,
                    )
                if mut_out == v["expected_output"]:
                    raise InsensitiveInputLeafError(
                        f"AUDIT-P5-04 violation: mutating {vid}.{p_str} ({orig_val!r} -> {cf_val!r}) did NOT alter output {mut_out}"
                    )
                sens_cnt += 1
            leaf_sensitivity[vid] = (len(leaves), sens_cnt)

        # 3. Shuffled-order determinism & database state-fingerprint invariance pass across all 61 vectors
        shuffled_vecs = sorted(
            vectors,
            key=lambda item: hashlib.sha256(f"teep04-pass7-shuffle:{item['vector_id']}".encode("utf-8")).hexdigest(),
        )
        shuffled_ledger = ExecutionLedger()
        for v in shuffled_vecs:
            vid = v["vector_id"]
            shuf_tr = TrackedInput(v["input"])
            if vid in SQL_VECTOR_IDS:
                shuf_out = sql_harness.eval_sql_vector(vid, shuf_tr, shuffled_ledger, perturb_mode=False)
            else:
                shuf_out = eval_non_sql_vector(vid, v["suite"], shuf_tr, shuffled_ledger, node_worker, dp_ops)
            verify_vector_result(vid, shuf_tr, shuf_out, executed_results[vid])
            if shuffled_ledger.engines_for(vid) != ledger.engines_for(vid):
                raise HarnessDefectError(
                    f"Engine invocation drift under shuffled execution order for {vid}: {shuffled_ledger.engines_for(vid)} != {ledger.engines_for(vid)}"
                )
        sql_harness.assert_all_sessions_and_state_clean("shuffled_order_determinism_pass")
        self_check_res["shuffled_order_determinism_and_state_invariance_verified"] = True
    finally:
        sql_harness.close()
        node_worker.close()

    trace_res, exec_report = check_traceability_and_vectors(
        canon_set, ctv_doc, tracked_inputs, executed_results, ledger, leaf_sensitivity, self_check_res
    )

    report_path = SPEC_ROOT / "validation/conformance-execution-report.json"
    summary_path = SPEC_ROOT / "validation/validation-summary.json"
    rendered_report = json.dumps(exec_report, indent=2) + "\n"
    if not args.check_summary_sync:
        report_path.write_text(rendered_report, encoding="utf-8", newline="\n")

    links = check_markdown_links()

    summary = {
        "mission": "TEEP-04",
        "status": "ALL_AUTOMATED_SPECIFICATION_CHECKS_PASSED",
        "gate_state": "TEEP_04_SPECIFICATION_APPROVED_DEC_102_TEEP_05_NOT_STARTED",
        "rc9_baseline_tables_preserved": len(rc9_tables),
        "canonical_v1_tables_verified": len(canon_set),
        "governance_and_files": gov,
        "markdown_links": links,
        "dual_engine_sql_and_rls": sql_res,
        "openapi_proto_and_schemas": oa_proto,
        "traceability_conformance_and_risks": trace_res,
    }
    rendered_summary = json.dumps(summary, indent=2) + "\n"

    if args.check_summary_sync:
        for p, expected_txt in ((report_path, rendered_report), (summary_path, rendered_summary)):
            if not p.is_file():
                raise AssertionError(f"Missing committed validation artifact: {p.relative_to(REPO_ROOT)}")
            if p.read_text(encoding="utf-8") != expected_txt:
                raise AssertionError(f"{p.name} is out of sync with live validator output; re-run validate_teep04.py")
    else:
        summary_path.write_text(rendered_summary, encoding="utf-8", newline="\n")

    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    # P10-05: known data/environment failures surface as one structured
    # diagnostic with a nonzero exit — never a raw traceback (which
    # conflates auditor-fixable input defects with harness bugs).
    # Unexpected programming errors still propagate as tracebacks.
    try:
        sys.exit(main())
    except (AssertionError, RuntimeError, OSError, KeyError, ValueError) as exc:
        print(f"VALIDATION_ERROR: {type(exc).__name__}: {exc}", file=sys.stderr)
        sys.exit(1)
