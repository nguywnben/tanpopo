#!/usr/bin/env python3
"""Active implementation lifecycle validator (Section 3, Layer 3).

Fail-closed guard evaluation of docs/execution/teep-05/ against the frozen
TEEP-04/TEEP-05 oracles and live HEAD contracts. Six pillars:
schema/oracle parity, W5B/W6 scope exclusion, the 10-state unit FSM
(single-writer cap, SHA-bound Multica reviews, git-derived
zero-code-drift), live contract compatibility (proto/OpenAPI/
migrations), assurance honesty (106 obligations), and
pre-transition freeze / per-unit path attribution / git+Multica
hygiene / CI zero-weakening. Stdlib-only Python; YAML is parsed by
Node's web/console `yaml` package through a tiny read-only helper.

Usage:
  python3 validate_active_implementation.py [--repo-root PATH]
      [--format text|json] [--require-git | --allow-fixture-no-git]
Exit code 0 iff no findings.
"""
from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from collections import Counter, defaultdict
from dataclasses import dataclass
from pathlib import Path

ANCHOR_032E = "032e7d5d742134833abd0eb85aa262da8ea39d69"
ANCHOR_784A = "784a0c8e6f98ce467b1d809bec3e9aad6a0d2207"
ANCHOR_6D13 = "6d13799b74c9114ccf7dd3fe3fc97cfa1f2acce0"
ANCHOR_57B2 = "57b20aaa57233522eea63be796d2314323629c66"
DEC100_NAME = "Nguyễn Công Ben"
DEC100_EMAIL = "nben940665@gmail.com"
EXEC_DIR = Path("docs/execution/teep-05")
CANONICAL_AGENT_IDS = {
    "Tech Lead": "60c0562b-31d3-4561-bf8a-44b626c9f97c",
    "Product Architect": "f0093515-ad32-4515-8624-4a6c8bc2df69",
    "Software Engineer": "4e5d6e08-6e28-4c49-b17a-c10a8b58fb96",
    "Frontend Engineer": "9ae32403-0ea6-46f1-862d-3f00c946a103",
    "QA & Debugger": "68a835d6-e39f-4869-8190-bf9146aea8a0",
    "Platform & Release": "ecebccba-4009-40ec-805d-e35bb8a89616",
    "Code Reviewer": "6f3e785d-e458-483e-a6e3-3bb3c77b56bd",
    "Security Auditor": "2ca8422c-913d-41f3-a2de-22262a1b5ff7",
}
LIFECYCLE_STATES = {
    "OUT_OF_SCOPE_UNSTARTED", "AUTHORIZED_BLOCKED_ON_DEPS",
    "READY_FOR_EXECUTION", "IMPLEMENTATION_IN_PROGRESS",
    "IMPLEMENTATION_COMPLETED", "VERIFICATION_PENDING",
    "INDEPENDENT_REVIEW_PENDING", "BLOCKED_OR_FAILED",
    "TECHNICALLY_ACCEPTED_DELEGATED", "FOUNDER_ACCEPTED",
}
IN_FLIGHT_STATES = {
    "IMPLEMENTATION_IN_PROGRESS", "IMPLEMENTATION_COMPLETED",
    "VERIFICATION_PENDING", "INDEPENDENT_REVIEW_PENDING",
    "BLOCKED_OR_FAILED",
}
DEP_CHECK_STATES = IN_FLIGHT_STATES | {
    "READY_FOR_EXECUTION", "TECHNICALLY_ACCEPTED_DELEGATED",
}
ADVANCED_STATES = IN_FLIGHT_STATES | {"TECHNICALLY_ACCEPTED_DELEGATED"}
COMPLETED_PLUS_STATES = {
    "IMPLEMENTATION_COMPLETED", "VERIFICATION_PENDING",
    "INDEPENDENT_REVIEW_PENDING", "TECHNICALLY_ACCEPTED_DELEGATED",
}
BLOCKER_TYPES = {
    "BLOCKED_DEPENDENCY_OR_ENV", "VERIFICATION_FAILED",
    "REVIEW_REQUEST_CHANGES", "CONTRACT_CONFLICT",
}
REVIEW_TIERS = {"STANDARD_REVIEW", "REQUIRES_STRONG_REVIEW",
                "MANDATORY_FOUNDER_GATE"}
TIER_ROLES = {
    "STANDARD_REVIEW": ["Code Reviewer"],
    "REQUIRES_STRONG_REVIEW": ["Code Reviewer", "Security Auditor"],
    "MANDATORY_FOUNDER_GATE": ["Code Reviewer", "Security Auditor", "Founder"],
}
WAVE_RANGES = [
    ("W0", 48, 58), ("W1", 59, 74), ("W2", 75, 84), ("W3", 85, 94),
    ("W4", 95, 101), ("W5", 102, 107), ("W5B", 108, 110), ("W6", 111, 114),
]
WAVE_EXIT_GATES = {
    "W0": "TP-IMP-0058", "W1": "TP-IMP-0074", "W2": "TP-IMP-0084",
    "W3": "TP-IMP-0094", "W4": "TP-IMP-0101", "W5": "TP-IMP-0107",
    "W5B": "TP-IMP-0110", "W6": "TP-IMP-0114",
}
AUTHORIZED_WAVES = {"W0", "W1", "W2", "W3", "W4", "W5"}
ARCHIVED_OBLIGATION = "RR-T04-REV-01"
PERMANENTLY_BLOCKED = {"GATE-REL-07", "RR-001", "RR-002", "RR-006"}
REMEDIABLE = {"RR-T04-SC-01", "RR-T04-SC-03"}
EXPECTED_RC9_RPCS = {
    "BuildValidationProbe", "VerifyValidationResult", "TransformRequest",
    "TransformResponse", "TransformStreamChunk", "NormalizeError",
    "ExtractUsage", "InspectNativeRequest", "EvaluateGuardrail",
    "CancelExecution",
}
OLD_COOKIE = "__Host-tanpopo_admin_session"
NEW_COOKIE = "__Host-tanpopo_session"
A2A_RETIREMENT = "RETIRED_PRE_STANDARD_410_GONE"
PRE_TRANSITION_ALLOWLIST_EXACT = {
    "docs/governance/decisions.md", "docs/governance/execution-baseline.md",
    "AGENTS.md", "docs/planning/implementation-index.md", "docs/README.md",
    ".github/workflows/ci.yml",
}
PRE_TRANSITION_ALLOWLIST_PREFIXES = (
    "docs/planning/teep-05/validation/", "docs/execution/teep-05/",
    "scripts/validation/",
)
VALIDATOR_LOCK_PREFIXES = ("scripts/validation/", "docs/planning/teep-05/validation/")
FROZEN_DELTA_PREFIXES = (
    "docs/teep/", "docs/planning/units/", "docs/planning/teep-05/units/",
    "docs/planning/teep-05/data/",
)
TEEP05_CORE_PATHS = {
    f"docs/planning/teep-05/{n}" for n in (
        "00-IMPLEMENTATION-PROGRAM-INDEX.md",
        "01-BASELINE-EVOLUTION-AND-RECONCILIATION.md",
        "02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md",
        "03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md",
        "04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md",
        "05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md",
        "06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md")
}
SENSITIVE_PREFIXES = (
    ".github/", "scripts/", "internal/security/", "internal/storage/",
    "db/migrations/",
)
SENSITIVE_EXACT = {"CONSTRAINTS.md", "go.mod", "go.sum"}
# Split literals (same technique as the check.go canary token): committed
# sources must not contain the runtime marker as contiguous text, or the
# C-03 pre-commit hook and this validator's own HEAD grep reject them.
RUNTIME_MARKER = "MULTICA" + "-RUNTIME"
RUNTIME_BEGIN = "<!-- BEGIN " + RUNTIME_MARKER
AGENTS_MARKERS = [
    "<!-- TANPOPO-CONSOLE:START -->", "<!-- TANPOPO-HANDOFF:START -->",
    "<!-- ASTRYX:START -->", 'git config --local user.name "Nguyễn Công Ben"',
    'git config --local user.email "nben940665@gmail.com"',
    "TEEP-04 — SPECIFICATION REVIEW GATE",
]
SIDECAR_RE = re.compile(
    r"^(\.multica/|\.agents/rules/multica-runtime-[^/]*\.md$"
    r"|\.agents/skills/multica-platform/"
    r"|\.agents/skills/[^/]*-multica/"
    r"|\.agents/skills/accessibility-engineering/"
    r"|reply\.md$)")
REQUIRED_CHECK_NAMES = [
    "Stage 0 — Contract, Floor Guard, Astryx & License Gate",
    "Stage 2 — Dual-DB PostgreSQL 16+ & CT-32 Parity",
    # The sixth required context (Cross-platform dry run) lives in
    # release-dry-run.yml and is checked there separately.
]
STAGE2_REQUIRED_SUBSTRINGS = [
    "verify_historical_checkpoints.py --require-git",
    "check_teep04_consistency.py --self-test",
    "consistency_e2e_tests.py",
    "validate_teep05.py --require-git",
    "test_validate_teep05.py",
    "validate_active_implementation.py --require-git",
    "test_validate_active_implementation.py",
    "test_verify_historical_checkpoints.py",
    "PYTHONDONTWRITEBYTECODE",
]


@dataclass(frozen=True)
class Finding:
    code: str
    path: str
    message: str

    def line(self) -> str:
        return f"{self.code} {self.path}: {self.message}"


def is_strict_int(v) -> bool:
    return type(v) is int


def strict_json_loads(text: str):
    """json.loads rejecting duplicate object keys (fail-closed pillars)."""
    def hook(pairs):
        obj = {}
        for k, v in pairs:
            if k in obj:
                raise ValueError(f"duplicate JSON key: {k}")
            obj[k] = v
        return obj
    return json.loads(text, object_pairs_hook=hook)


_SHA40_RE = re.compile(r"^[0-9a-f]{40}$")


def _sha40(v) -> bool:
    return isinstance(v, str) and bool(_SHA40_RE.match(v))


def _ledger_sha_ok(ctx, value, path, label) -> bool:
    """F2: every ledger SHA must be 40 lowercase hex before any git use.

    Execution is argv-list only, so the residual class is git option /
    revspec injection from a crafted value (e.g. beginning with '-').
    Fail closed with a SCHEMA finding; callers guard git use with
    _sha40 so an invalid value never reaches a git argv/range. None is
    permitted here; required-field presence is enforced separately."""
    if value is None:
        return True
    if _sha40(value):
        return True
    ctx.add("SCHEMA", path,
            f"{label}: invalid ledger SHA (must be 40 lowercase hex): {value!r}")
    return False


def parse_frontmatter(text: str):
    """Restricted unit-frontmatter dialect (frozen planning oracle)."""
    if not text.startswith("---\n"):
        return None
    end = text.find("\n---", 4)
    if end < 0:
        return None
    data, current = {}, None
    for raw in text[4:end].splitlines():
        if re.match(r"^[A-Za-z_]+:", raw):
            key, _, value = raw.partition(":")
            key, value = key.strip(), value.strip()
            current = None
            if value == "":
                data[key] = []
                current = key
            elif value == "[]":
                data[key] = []
            elif value == "true":
                data[key] = True
            elif value == "false":
                data[key] = False
            elif value.startswith("[") and value.endswith("]"):
                inner = value[1:-1].strip()
                data[key] = [] if not inner else [
                    _scalar(t) for t in _split_inline(inner)]
            else:
                data[key] = _scalar(value)
        elif raw.strip().startswith("- ") and current is not None:
            data[current].append(_scalar(raw.strip()[2:].strip()))
        elif raw.strip() == "" or raw.startswith((" ", "\t")):
            continue
        else:
            return None
    return data


def _split_inline(inner: str) -> list[str]:
    parts, buf, in_q = [], [], False
    for ch in inner:
        if ch == '"':
            in_q = not in_q
            buf.append(ch)
        elif ch == "," and not in_q:
            parts.append("".join(buf).strip())
            buf = []
        else:
            buf.append(ch)
    if buf:
        parts.append("".join(buf).strip())
    return parts


def _scalar(token: str):
    token = token.strip()
    if len(token) >= 2 and token[0] == '"' and token[-1] == '"':
        return token[1:-1].replace('\\"', '"').replace("\\\\", "\\")
    return token


def wave_of(uid: str):
    m = re.fullmatch(r"TP-IMP-(\d{4})", uid or "")
    if not m:
        return None
    n = int(m.group(1))
    for wave, lo, hi in WAVE_RANGES:
        if lo <= n <= hi:
            return wave
    return None


def run_git(root: Path, args: list[str], timeout: int = 180) -> tuple[int, str, str]:
    try:
        proc = subprocess.run(["git", "-C", str(root), *args],
                              capture_output=True, text=True, timeout=timeout)
        return proc.returncode, proc.stdout, proc.stderr
    except (OSError, subprocess.TimeoutExpired) as exc:
        return 1, "", str(exc)


def git_show_bytes(root: Path, ref: str, rel: str):
    try:
        proc = subprocess.run(["git", "-C", str(root), "show", f"{ref}:{rel}"],
                              capture_output=True, timeout=120)
        return proc.stdout if proc.returncode == 0 else None
    except (OSError, subprocess.TimeoutExpired):
        return None


def git_ls_tree(root: Path, ref: str, rel: str) -> list[str]:
    rc, out, _ = run_git(root, ["ls-tree", "-r", "--name-only", ref, "--", rel])
    return [ln for ln in out.splitlines() if ln.strip()] if rc == 0 else []


def git_object_present(root: Path, sha: str) -> bool:
    rc, _, _ = run_git(root, ["cat-file", "-e", f"{sha}^{{commit}}"])
    return rc == 0


def git_is_ancestor(root: Path, a: str, b: str) -> bool:
    rc, _, _ = run_git(root, ["merge-base", "--is-ancestor", a, b])
    return rc == 0


def git_diff_paths(root: Path, a: str, b: str, exclude_exec: bool = False) -> list[str]:
    args = ["diff", "--name-only", a, b]
    if exclude_exec:
        args += ["--", ":!docs/execution/teep-05"]
    rc, out, _ = run_git(root, args)
    return [ln for ln in out.splitlines() if ln.strip()] if rc == 0 else []


def git_head_sha(root: Path) -> str:
    _, out, _ = run_git(root, ["rev-parse", "HEAD"])
    return out.strip()


def effective_tip_sha(root: Path) -> str:
    """HEAD^2 for a GitHub synthetic pull_request merge, else HEAD."""
    head = git_head_sha(root)
    if not head:
        return head
    env = os.environ.get("GITHUB_EVENT_NAME", "")
    _, parents_out, _ = run_git(root, ["rev-list", "--parents", "-n", "1", "HEAD"])
    parts = parents_out.split()
    if env == "pull_request" and len(parts) == 3:
        _, fmt, _ = run_git(root, ["log", "-1", "--format=%cn%x00%ce%x00%s", "HEAD"])
        bits = fmt.rstrip("\n").split("\x00")
        if len(bits) == 3 and bits[0] == "GitHub" and bits[1] == "noreply@github.com" \
                and re.match(r"^Merge [0-9a-f]{40} into [0-9a-f]{40}$", bits[2]):
            # rev-list --parents: parts[0]=merge, parts[1]=HEAD^1 (base),
            # parts[2]=HEAD^2 (PR head) - the effective tip in PR context.
            return parts[2]
    return head


def _ancestry_ok(root: Path) -> bool:
    head = git_head_sha(root)
    if not head:
        return False
    chain = [ANCHOR_032E, ANCHOR_784A, ANCHOR_6D13, ANCHOR_57B2, head]
    if any(not git_object_present(root, a) for a in chain[:-1]):
        return False
    return all(git_is_ancestor(root, a, b) for a, b in zip(chain, chain[1:]))


YAML_HELPER_JS = """
const fs = require('fs');
const yaml = require(process.argv[2]);
const out = {};
for (const p of process.argv.slice(3)) {
  try { out[p] = yaml.parse(fs.readFileSync(p, 'utf8')); }
  catch (e) { out[p] = { __yaml_error__: String((e && e.message) || e) }; }
}
process.stdout.write(JSON.stringify(out));
"""


class Ctx:
    def __init__(self, root: Path, git_mode: str):
        self.root = root
        self.git_mode = git_mode
        self.findings: list[Finding] = []
        self.notes: list[str] = []
        self.git_ok = False
        self.tip = ""
        self.ps: dict = {}
        self.units: dict[str, dict] = {}
        self.fm: dict[str, dict] = {}
        self.obligations: list = []
        self.review_ledger: dict = {}
        self.yamls: dict = {}
        self._yaml_cache = None
        self._tmpdir = None

    def add(self, code: str, path: str, message: str):
        self.findings.append(Finding(code, path, message))

    def cleanup(self):
        if self._tmpdir is not None:
            self._tmpdir.cleanup()
            self._tmpdir = None

    def tmp_path(self, name: str, text: str) -> Path:
        if self._tmpdir is None:
            self._tmpdir = tempfile.TemporaryDirectory(prefix="tanpopo-active-")
        p = Path(self._tmpdir.name) / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text, encoding="utf-8", newline="\n")
        return p

    def yaml_docs(self, files: dict[str, Path]):
        """Parse YAML files via Node web/console `yaml` (one batch call).

        Returns {label: parsed} or None when node/tooling is unavailable
        (a TOOLING-MISSING finding is recorded exactly once)."""
        if self._yaml_cache is not None:
            return self._yaml_cache
        module_dir = self.root / "web/console/node_modules/yaml"
        node = shutil.which("node")
        if not node or not (module_dir / "package.json").is_file():
            self.add("TOOLING-MISSING", "web/console/node_modules/yaml",
                     "Node `yaml` package unavailable; OpenAPI/CI structural checks fail closed")
            self._yaml_cache = {}
            return self._yaml_cache
        labels = list(files)
        paths = [str(files[k].resolve()) for k in labels]
        helper = self.tmp_path("yaml_helper.cjs", YAML_HELPER_JS)
        try:
            proc = subprocess.run([node, str(helper), str(module_dir.resolve()), *paths],
                                  capture_output=True, text=True, timeout=180)
            parsed = json.loads(proc.stdout) if proc.returncode == 0 else {}
        except (OSError, subprocess.TimeoutExpired, ValueError):
            parsed = {}
        result = {}
        for label, p in zip(labels, paths):
            result[label] = parsed.get(p)
        self._yaml_cache = result
        return result


def _load_exec_json(ctx: Ctx, name: str):
    rel = f"{EXEC_DIR}/{name}"
    p = ctx.root / rel
    if not p.is_file():
        ctx.add("SCHEMA", rel, "execution ledger file missing")
        return None
    try:
        return strict_json_loads(p.read_text(encoding="utf-8"))
    except (ValueError, UnicodeDecodeError) as exc:
        ctx.add("SCHEMA", rel, f"execution ledger unreadable or duplicate keys: {exc}")
        return None


def _load_json_file(ctx: Ctx, rel: str, code: str = "SCHEMA"):
    p = ctx.root / rel
    if not p.is_file():
        ctx.add(code, rel, "frozen oracle register missing")
        return None
    try:
        return strict_json_loads(p.read_text(encoding="utf-8"))
    except (ValueError, UnicodeDecodeError) as exc:
        ctx.add(code, rel, f"frozen oracle register unreadable: {exc}")
        return None


def _load_frontmatter_units(ctx: Ctx) -> None:
    units_dir = ctx.root / "docs/planning/teep-05/units"
    if units_dir.is_dir():
        for p in sorted(units_dir.glob("TP-IMP-*.md")):
            try:
                fm = parse_frontmatter(p.read_text(encoding="utf-8"))
            except (OSError, UnicodeDecodeError):
                fm = None
            if fm:
                ctx.fm[p.stem] = fm
    if len(ctx.fm) != 67:
        ctx.add("ORACLE-PARITY", "docs/planning/teep-05/units",
                f"frozen planning oracle has {len(ctx.fm)} parseable unit specs, expected 67")


def _load_state(ctx: Ctx) -> None:
    ps = _load_exec_json(ctx, "program-state.json")
    ctx.ps = ps if isinstance(ps, dict) else {}
    ledger = _load_exec_json(ctx, "unit-lifecycle-ledger.json")
    raw_units = ledger.get("units", []) if isinstance(ledger, dict) else []
    for u in raw_units if isinstance(raw_units, list) else []:
        if isinstance(u, dict) and isinstance(u.get("unit_id"), str):
            if u["unit_id"] in ctx.units:
                ctx.add("SCHEMA", f"{EXEC_DIR}/unit-lifecycle-ledger.json",
                        f"duplicate unit row {u['unit_id']}")
            ctx.units[u["unit_id"]] = u
    if isinstance(ledger, dict):
        ctx.review_ledger = {k: ledger.get(k) for k in ledger}
    obl = _load_exec_json(ctx, "assurance-disposition-ledger.json")
    ctx.obligations = obl.get("obligations", []) if isinstance(obl, dict) else []
    if not isinstance(ctx.obligations, list):
        ctx.obligations = []
    rev = _load_exec_json(ctx, "review-and-checkpoint-ledger.json")
    if isinstance(rev, dict):
        for k, v in rev.items():
            ctx.review_ledger[k] = v
    _load_frontmatter_units(ctx)


def _gate_qualified(ctx: Ctx) -> bool:
    gate = ctx.ps.get("lifecycle_transition_gate", {})
    return isinstance(gate, dict) and gate.get("status") == "QUALIFIED"


def _expected_wave_status(ctx: Ctx, wave: str, milestone_waves: dict) -> str:
    if wave not in AUTHORIZED_WAVES:
        return "OUT_OF_SCOPE_UNSTARTED"
    exit_unit = ctx.units.get(WAVE_EXIT_GATES[wave], {})
    if exit_unit.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
        return "EXIT_GATE_ACCEPTED"
    if not _gate_qualified(ctx):
        return ("AUTHORIZED_AWAITING_TRANSITION_GATE" if wave == "W0"
                else "AUTHORIZED_BLOCKED_ON_WAVE_DEPS")
    deps = milestone_waves.get(wave, {}).get("depends_on", [])
    def _accepted(w):
        return ctx.units.get(WAVE_EXIT_GATES[w], {}).get("lifecycle_state") == \
            "TECHNICALLY_ACCEPTED_DELEGATED"
    if all(_accepted(d) for d in deps):
        return "AUTHORIZED_READY"
    return "AUTHORIZED_BLOCKED_ON_WAVE_DEPS"


def _pillar1_schema_oracle(ctx: Ctx) -> None:
    ps_rel = f"{EXEC_DIR}/program-state.json"
    ps = ctx.ps
    want_decisions = {
        "repository_workflow": "DEC-099", "teep_01_03_ratification": "DEC-100",
        "scoped_security_maintenance": "DEC-101",
        "teep_04_formal_acceptance": "DEC-102",
        "teep_05_planning_authorization": "DEC-103",
        "teep_05_formal_acceptance": "DEC-104",
        "active_w0_w5_implementation_authorization": "DEC-105",
    }
    if ps.get("governing_decisions") != want_decisions:
        ctx.add("SCHEMA", ps_rel, "governing_decisions != DEC-099..DEC-105 pinned mapping")
    anchors = ps.get("immutable_anchors", {})
    # Historical anchors in program-state are frozen facts, pinned as
    # literals here (independent of the patchable ANCHOR_* git roles).
    want_anchors = {
        "dec_099_main_anchor_sha": "032e7d5d742134833abd0eb85aa262da8ea39d69",
        "rc9_baseline_sha": "ac9ae87a68f095203de82968ac5d08729e33a531",
        "teep_04_audited_sha": "cc6bedb7a0d2eeba61d57634fcb77a0e0081407c",
        "teep_04_accepted_merge_sha": "784a0c8e6f98ce467b1d809bec3e9aad6a0d2207",
        "teep_05_accepted_planning_sha": "6d13799b74c9114ccf7dd3fe3fc97cfa1f2acce0",
        "teep_05_accepted_merge_sha": "57b20aaa57233522eea63be796d2314323629c66",
        "teep_05_integration_pr": 54,
    }
    if anchors != want_anchors:
        ctx.add("SCHEMA", ps_rel, f"immutable_anchors drift: {anchors!r}")
    if ps.get("canonical_agent_ids") != CANONICAL_AGENT_IDS:
        ctx.add("SCHEMA", ps_rel, "canonical_agent_ids != pinned Multica agent UUIDs")
    if ps.get("authorizing_issue", {}).get("identifier") != "PAND-84":
        ctx.add("SCHEMA", ps_rel, "authorizing_issue.identifier != PAND-84")
    if ps.get("program_phase") not in (
            "SECTION_3_TRANSITION_PENDING_QUALIFICATION",
            "ACTIVE_IMPLEMENTATION_W0_W5"):
        ctx.add("SCHEMA", ps_rel, f"program_phase {ps.get('program_phase')!r} not in closed enum")
    # --- unit inventory + frozen-frontmatter parity
    ledger_rel = f"{EXEC_DIR}/unit-lifecycle-ledger.json"
    expected_ids = [f"TP-IMP-{n:04d}" for n in range(48, 115)]
    if sorted(ctx.units) != expected_ids:
        ctx.add("SCHEMA", ledger_rel,
                f"unit inventory drift: {len(ctx.units)} rows, expected TP-IMP-0048..0114 (67)")
    for uid in expected_ids:
        u = ctx.units.get(uid)
        fm = ctx.fm.get(uid)
        if u is None or fm is None:
            continue
        checks = {
            "wave": fm.get("wave"), "title": fm.get("title"),
            "owner_role": fm.get("owner_role"),
            "owner_agent_id": CANONICAL_AGENT_IDS.get(fm.get("owner_role", "")),
            "review_tier": fm.get("review_tier"),
            "dependencies": fm.get("dependencies", []),
            "feature_count": len(fm.get("features", [])),
            "ac_count": len(fm.get("ac_ids", [])),
            "ctv_count": len(fm.get("ctv_ids", [])),
            "obligation_count": len(fm.get("obligations", [])),
            "secondary_roles": fm.get("secondary_roles", []),
            "size": fm.get("size"),
            "is_wave_exit_gate": uid in WAVE_EXIT_GATES.values(),
            "required_review_roles": TIER_ROLES.get(fm.get("review_tier", "")),
        }
        for field, want in checks.items():
            if u.get(field) != want:
                ctx.add("ORACLE-PARITY", ledger_rel,
                        f"{uid} field {field!r} drift: ledger {u.get(field)!r} != frozen frontmatter {want!r}")
                break
        for field in ("feature_count", "ac_count", "ctv_count",
                      "obligation_count", "attempt"):
            if field in u and not is_strict_int(u.get(field)):
                ctx.add("SCHEMA", ledger_rel,
                        f"{uid} field {field!r} is not a strict int: {u.get(field)!r}")
        if u.get("lifecycle_state") not in LIFECYCLE_STATES:
            ctx.add("SCHEMA", ledger_rel,
                    f"{uid} lifecycle_state {u.get('lifecycle_state')!r} not in closed 10-state enum")
        if u.get("review_tier") not in REVIEW_TIERS:
            ctx.add("SCHEMA", ledger_rel,
                    f"{uid} review_tier {u.get('review_tier')!r} not in closed enum")
    # --- waves parity vs milestone oracle + recomputed status
    milestone = _load_json_file(
        ctx, "docs/teep/03-architecture/data/milestone-dependency-architecture.json")
    ms_waves = {}
    if isinstance(milestone, dict):
        ms_waves = {w.get("wave_id"): w for w in milestone.get("waves", [])}
    for wave, ps_wave in (ps.get("waves", {}) or {}).items():
        ms = ms_waves.get(wave, {})
        want_deps = list(ms.get("depends_on", []))
        checks = {
            "title": ms.get("title"), "depends_on_waves": want_deps,
            "exit_gate_unit": WAVE_EXIT_GATES.get(wave),
            "unit_count": sum(1 for f in ctx.fm.values() if f.get("wave") == wave),
            "feature_count": len(ms.get("feature_ids", [])),
            "authorized_scope": wave in AUTHORIZED_WAVES,
            "authorized_by_dec": "DEC-105" if wave in AUTHORIZED_WAVES else None,
        }
        for field, want in checks.items():
            if ps_wave.get(field) != want:
                ctx.add("ORACLE-PARITY", ps_rel,
                        f"wave {wave} field {field!r} drift: program-state {ps_wave.get(field)!r} != recomputed {want!r}")
                break
        want_status = _expected_wave_status(ctx, wave, ms_waves)
        if ps_wave.get("status") != want_status:
            ctx.add("COUNTERS", ps_rel,
                    f"wave {wave} status {ps_wave.get('status')!r} != recomputed {want_status!r}")
        exit_unit = ctx.units.get(WAVE_EXIT_GATES.get(wave, ""), {})
        if exit_unit.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
            if ps_wave.get("exit_gate_qualified_sha") != exit_unit.get("qualified_sha"):
                ctx.add("COUNTERS", ps_rel,
                        f"wave {wave} exit_gate_qualified_sha != exit unit qualified_sha")
    for ckpt in ctx.review_ledger.get("historical_checkpoints", []) or []:
        if isinstance(ckpt, dict):
            _ledger_sha_ok(
                ctx, ckpt.get("commit_sha"),
                f"{EXEC_DIR}/review-and-checkpoint-ledger.json",
                f"historical_checkpoints[{ckpt.get('checkpoint_id')!r}].commit_sha")
            if ckpt.get("audited_sha") is not None:
                _ledger_sha_ok(
                    ctx, ckpt.get("audited_sha"),
                    f"{EXEC_DIR}/review-and-checkpoint-ledger.json",
                    f"historical_checkpoints[{ckpt.get('checkpoint_id')!r}].audited_sha")
    _pillar1_counters(ctx)


def _pillar1_counters(ctx: Ctx) -> None:
    ps = ctx.ps
    cov = ps.get("verification_coverage", {})
    if not isinstance(cov, dict):
        ctx.add("SCHEMA", f"{EXEC_DIR}/program-state.json",
                "verification_coverage missing")
        return
    def fm_count(uid, key):
        return len(ctx.fm.get(uid, {}).get(key, []))
    auth_ids = [u for u in ctx.fm if wave_of(u) in AUTHORIZED_WAVES]
    totals = {
        "authorized_features_total": sum(fm_count(u, "features") for u in auth_ids),
        "authorized_ac_total": sum(fm_count(u, "ac_ids") for u in auth_ids),
        "authorized_ctv_implementing_total":
            sum(fm_count(u, "ctv_ids") for u in auth_ids),
    }
    def state_sum(states, key, waves=None):
        total = 0
        for uid, u in ctx.units.items():
            if u.get("lifecycle_state") in states and (
                    waves is None or wave_of(uid) in waves):
                total += fm_count(uid, key)
        return total
    wave_qualified_feats = wave_qualified_acs = wave_qualified_ctvs = 0
    for wave in AUTHORIZED_WAVES:
        gate = ctx.units.get(WAVE_EXIT_GATES[wave], {})
        if gate.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
            members = [u for u in auth_ids if wave_of(u) == wave]
            wave_qualified_feats += sum(fm_count(u, "features") for u in members)
            wave_qualified_acs += sum(fm_count(u, "ac_ids") for u in members)
            wave_qualified_ctvs += sum(fm_count(u, "ctv_ids") for u in members)
    want = dict(totals)
    want.update({
        "features_unit_verified": state_sum(COMPLETED_PLUS_STATES, "features"),
        "features_integration_verified":
            state_sum({"TECHNICALLY_ACCEPTED_DELEGATED"}, "features"),
        "features_wave_gate_qualified": wave_qualified_feats,
        "ac_unit_verified": state_sum(COMPLETED_PLUS_STATES, "ac_ids"),
        "ac_integration_verified":
            state_sum({"TECHNICALLY_ACCEPTED_DELEGATED"}, "ac_ids"),
        "ac_wave_gate_qualified": wave_qualified_acs,
        "ctv_unit_verified": state_sum(COMPLETED_PLUS_STATES, "ctv_ids",
                                       AUTHORIZED_WAVES),
        "ctv_integration_verified":
            state_sum({"TECHNICALLY_ACCEPTED_DELEGATED"}, "ctv_ids",
                      AUTHORIZED_WAVES),
        "ctv_wave_gate_qualified": wave_qualified_ctvs,
    })
    for field, exp in want.items():
        got = cov.get(field)
        if not is_strict_int(got) or got != exp:
            ctx.add("COUNTERS", f"{EXEC_DIR}/program-state.json",
                    f"verification_coverage.{field} {got!r} != recomputed {exp!r} "
                    "(strict-int recomputation from unit ledger + frozen frontmatter)")


def _pillar2_scope_boundaries(ctx: Ctx) -> None:
    ledger_rel = f"{EXEC_DIR}/unit-lifecycle-ledger.json"
    for n in range(108, 115):
        uid = f"TP-IMP-{n:04d}"
        u = ctx.units.get(uid, {})
        bad = []
        if u.get("lifecycle_state") != "OUT_OF_SCOPE_UNSTARTED":
            bad.append(f"lifecycle_state={u.get('lifecycle_state')!r}")
        if u.get("authorized_scope") is not False:
            bad.append("authorized_scope not false")
        if u.get("authorized_by_dec") is not None:
            bad.append("authorized_by_dec not null")
        for field in ("starting_checkpoint_sha", "implementation_sha", "qualified_sha"):
            if u.get(field) is not None:
                bad.append(f"{field} not null")
        if u.get("w6_production_runtime_certified") is not False:
            bad.append("w6_production_runtime_certified not false")
        if bad:
            ctx.add("SCOPE-EXCLUSION", ledger_rel,
                    f"{uid} (W5B/W6) must stay OUT_OF_SCOPE_UNSTARTED: {bad}")
    b = ctx.ps.get("boundaries", {})
    b_rel = f"{EXEC_DIR}/program-state.json"
    if b.get("visual_identity_locked") is not False:
        ctx.add("W5B-BOUNDARY", b_rel, "boundaries.visual_identity_locked must be false")
    if b.get("gate_rel_07") != "BLOCKED":
        ctx.add("W5B-BOUNDARY", b_rel, "boundaries.gate_rel_07 must be BLOCKED")
    if b.get("w5b_started") is not False or b.get("w6_started") is not False:
        ctx.add("W5B-BOUNDARY", b_rel, "boundaries w5b_started/w6_started must be false during W0-W5")
    if not is_strict_int(b.get("tags_count")) or b.get("tags_count") != 0:
        ctx.add("W5B-BOUNDARY", b_rel, "boundaries.tags_count must be strict int 0")
    if b.get("founder_final_acceptance_granted") is not False:
        ctx.add("EPISTEMIC-INTEGRITY", b_rel,
                "boundaries.founder_final_acceptance_granted must be false during PAND-84")
    cov = ctx.ps.get("verification_coverage", {})
    if cov.get("ac_w6_enterprise_certified") != 0 or cov.get("ctv_w6_enterprise_certified") != 0:
        ctx.add("EPISTEMIC-INTEGRITY", b_rel,
                "ac_w6_enterprise_certified and ctv_w6_enterprise_certified must remain 0 throughout W0-W5")
    root = ctx.root
    locked_schema = root / "schemas/tds-semantic-tokens-v2-locked.schema.json"
    if locked_schema.exists():
        ctx.add("W5B-BOUNDARY", str(locked_schema.relative_to(root)),
                "locked v2 TDS schema must not exist before Founder W5B approval")
    native_adapter = root / "web/console/src/ui/adapters/tanpopo-native"
    if native_adapter.exists():
        ctx.add("W5B-BOUNDARY", str(native_adapter.relative_to(root)),
                "native TDS adapter must not exist before W5B cutover")
    if not (root / "web/console/src/astryx-themes.ts").is_file():
        ctx.add("W5B-BOUNDARY", "web/console/src/astryx-themes.ts",
                "transitional Astryx theme entry must exist until W5B")
    pkg_path = root / "web/console/package.json"
    pkg = _load_json_file(ctx, "web/console/package.json", "W5B-BOUNDARY")
    deps = {}
    if isinstance(pkg, dict):
        deps = {**(pkg.get("dependencies") or {}), **(pkg.get("devDependencies") or {})}
    for dep in ("@astryxdesign/core", "@astryxdesign/theme-neutral", "@astryxdesign/cli"):
        if dep not in deps:
            ctx.add("W5B-BOUNDARY", "web/console/package.json",
                    f"required transitional dependency {dep} missing")
    v1_schema = root / "schemas/tds-semantic-tokens-v1.schema.json"
    if v1_schema.is_file():
        doc = _load_json_file(ctx, "schemas/tds-semantic-tokens-v1.schema.json", "W5B-BOUNDARY")
        const = None
        if isinstance(doc, dict):
            const = (((doc.get("properties") or {}).get("visual_identity_locked") or {}).get("const"))
        if const is not False:
            ctx.add("W5B-BOUNDARY", "schemas/tds-semantic-tokens-v1.schema.json",
                    "visual_identity_locked.const must be false")
    contract = root / "web/console/src/ui/tokens/tds-tokens.contract.json"
    if contract.is_file():
        doc = _load_json_file(ctx, "web/console/src/ui/tokens/tds-tokens.contract.json",
                              "W5B-BOUNDARY")
        if isinstance(doc, dict):
            if doc.get("visual_identity_locked") is not False:
                ctx.add("W5B-BOUNDARY", "web/console/src/ui/tokens/tds-tokens.contract.json",
                        "visual_identity_locked must be false")
            def _walk(o):
                if isinstance(o, dict):
                    for k, v in o.items():
                        if k == "locked_visual_value" and v is not None:
                            ctx.add("W5B-BOUNDARY",
                                    "web/console/src/ui/tokens/tds-tokens.contract.json",
                                    "every locked_visual_value must be null while unlocked")
                        _walk(v)
                elif isinstance(o, list):
                    for v in o:
                        _walk(v)
            _walk(doc)
    for rel in ("tests/conformance", "tests/fuzz"):
        if (root / rel).exists():
            ctx.add("W5B-BOUNDARY", rel, "W6-only tree must not exist during W0-W5")
    for pat in ("docs/reviews/v1.0.0-certification*", "docs/releases/v1.0.0-ga*"):
        if list(root.glob(pat)):
            ctx.add("W5B-BOUNDARY", pat, "W6 certification/release tree must not exist during W0-W5")
    if ctx.git_ok:
        dossier = "docs/releases/v1.0.0-readiness-dossier.md"
        changed = git_diff_paths(root, ANCHOR_57B2, ctx.tip)
        if dossier in changed:
            ctx.add("W5B-BOUNDARY", dossier,
                    f"historical readiness dossier mutated since {ANCHOR_57B2[:8]}")
    pre = root / "scripts/release/pre_publish_check.go"
    try:
        text = pre.read_text(encoding="utf-8") if pre.is_file() else ""
    except (OSError, UnicodeDecodeError):
        text = ""
    for needle in ("GATE-REL-07", "BLOCKED_PENDING_HUMAN_SIGN_OFF",
                   "human_release_approval_required"):
        if needle not in text:
            ctx.add("W5B-BOUNDARY", "scripts/release/pre_publish_check.go",
                    f"release gate marker missing: {needle}")


def _refinements_for(ctx: Ctx, uid: str) -> list:
    out = []
    for e in ctx.ps.get("path_refinements", []) or []:
        if isinstance(e, dict) and e.get("unit_id") == uid:
            out.append(e)
    return out


def _effective_tier(ctx: Ctx, uid: str) -> str:
    u = ctx.units.get(uid, {})
    base = u.get("review_tier", "")
    if base != "STANDARD_REVIEW":
        return base
    for e in _refinements_for(ctx, uid):
        for p in e.get("paths", []) or []:
            if p in SENSITIVE_EXACT or any(p.startswith(s) for s in SENSITIVE_PREFIXES):
                return "REQUIRES_STRONG_REVIEW"
    return base


def _state_at_commit(ctx: Ctx, commit: str, rel: str):
    raw = git_show_bytes(ctx.root, commit, rel)
    if raw is None:
        return None
    try:
        return strict_json_loads(raw.decode("utf-8"))
    except (ValueError, UnicodeDecodeError):
        return None


def _earliest_commit_with(ctx: Ctx, rng: str, rel: str, predicate):
    rc, out, _ = run_git(ctx.root, ["rev-list", "--reverse", rng])
    if rc != 0:
        return None
    for commit in [ln.strip() for ln in out.splitlines() if ln.strip()]:
        payload = _state_at_commit(ctx, commit, rel)
        if payload is not None and predicate(payload):
            return commit
    return None


def _pillar3_lifecycle(ctx: Ctx) -> None:
    ledger_rel = f"{EXEC_DIR}/unit-lifecycle-ledger.json"
    rev_rel = f"{EXEC_DIR}/review-and-checkpoint-ledger.json"
    units = ctx.units
    # --- per-state field requirements
    for uid, u in sorted(units.items()):
        st = u.get("lifecycle_state")
        rel = ledger_rel
        if st == "FOUNDER_ACCEPTED":
            ctx.add("EPISTEMIC-INTEGRITY", rel,
                    f"{uid} carries FOUNDER_ACCEPTED while founder_final_acceptance_granted is false "
                    "(autonomous FOUNDER_ACCEPTED is forbidden during PAND-84)")
        for _sf in ("starting_checkpoint_sha", "implementation_sha", "qualified_sha"):
            _ledger_sha_ok(ctx, u.get(_sf), rel, f"{uid}.{_sf}")
        if u.get("founder_final_acceptance") is not False and st != "FOUNDER_ACCEPTED":
            ctx.add("SCHEMA", rel, f"{uid} founder_final_acceptance must be false")
        if u.get("w6_production_runtime_certified") is not False:
            ctx.add("EPISTEMIC-INTEGRITY", rel,
                    f"{uid} w6_production_runtime_certified must be false during W0-W5")
        if st == "IMPLEMENTATION_IN_PROGRESS":
            if not u.get("starting_checkpoint_sha"):
                ctx.add("LIFECYCLE", rel, f"{uid} IMPLEMENTATION_IN_PROGRESS requires starting_checkpoint_sha")
            if not u.get("implementer_agent_id"):
                ctx.add("LIFECYCLE", rel, f"{uid} IMPLEMENTATION_IN_PROGRESS requires implementer_agent_id")
            if not u.get("writer_grant_id"):
                ctx.add("LIFECYCLE", rel, f"{uid} IMPLEMENTATION_IN_PROGRESS requires writer_grant_id")
            if not is_strict_int(u.get("attempt")) or u.get("attempt", 0) < 1:
                ctx.add("LIFECYCLE", rel, f"{uid} IMPLEMENTATION_IN_PROGRESS requires attempt >= 1")
        if st in COMPLETED_PLUS_STATES or st == "BLOCKED_OR_FAILED":
            if st in COMPLETED_PLUS_STATES and not u.get("implementation_sha"):
                ctx.add("LIFECYCLE", rel, f"{uid} {st} requires implementation_sha")
        if st == "TECHNICALLY_ACCEPTED_DELEGATED":
            if not u.get("qualified_sha") or u.get("qualified_sha") != u.get("implementation_sha"):
                ctx.add("LIFECYCLE", rel,
                        f"{uid} TECHNICALLY_ACCEPTED_DELEGATED requires qualified_sha == implementation_sha")
            if u.get("acceptance_authority") != "DELEGATED_ENGINEERING_TEAM_DEC_105":
                ctx.add("LIFECYCLE", rel,
                        f"{uid} acceptance_authority must be DELEGATED_ENGINEERING_TEAM_DEC_105")
            if u.get("accepted_by_role") != "Tech Lead" or not u.get("accepted_comment_id"):
                ctx.add("LIFECYCLE", rel,
                        f"{uid} TECHNICALLY_ACCEPTED_DELEGATED requires accepted_by_role Tech Lead + accepted_comment_id")
            if ctx.git_ok and _sha40(u.get("starting_checkpoint_sha")) \
                    and _sha40(u.get("implementation_sha")):
                if not git_is_ancestor(ctx.root, u["starting_checkpoint_sha"],
                                       u["implementation_sha"]):
                    ctx.add("LIFECYCLE", rel,
                            f"{uid} implementation_sha is not a descendant of starting_checkpoint_sha")
        if st == "BLOCKED_OR_FAILED":
            blk = u.get("blocker_or_failure")
            if not isinstance(blk, dict) or blk.get("type") not in BLOCKER_TYPES:
                ctx.add("LIFECYCLE", rel,
                        f"{uid} BLOCKED_OR_FAILED requires typed blocker_or_failure {sorted(BLOCKER_TYPES)}")
        if st == "READY_FOR_EXECUTION" and uid == "TP-IMP-0048" and not _gate_qualified(ctx):
            ctx.add("DAG-PROGRESSION", rel,
                    "TP-IMP-0048 READY_FOR_EXECUTION requires lifecycle_transition_gate QUALIFIED")
        # effective tier recomputation
        want_tier = _effective_tier(ctx, uid)
        if u.get("effective_review_tier") != want_tier:
            ctx.add("TIER-ESCALATION", ledger_rel,
                    f"{uid} effective_review_tier {u.get('effective_review_tier')!r} != recomputed "
                    f"{want_tier!r} (sensitive path refinement escalates STANDARD_REVIEW)")
    # --- transitions chain continuity
    by_unit: dict[str, list] = defaultdict(list)
    for t in ctx.review_ledger.get("transitions", []) or []:
        if isinstance(t, dict) and t.get("unit_id"):
            by_unit[t["unit_id"]].append(t)
    for uid, chain in by_unit.items():
        prev_to = None
        for t in chain:
            if prev_to is not None and t.get("from_state") != prev_to:
                ctx.add("LIFECYCLE", rev_rel,
                        f"{uid} transition chain broken: {t.get('from_state')!r} != previous {prev_to!r}")
            if t.get("from_state") not in LIFECYCLE_STATES or t.get("to_state") not in LIFECYCLE_STATES:
                ctx.add("LIFECYCLE", rev_rel, f"{uid} transition uses unknown lifecycle state")
            prev_to = t.get("to_state")
        current = units.get(uid, {}).get("lifecycle_state")
        if prev_to is not None and current != prev_to:
            ctx.add("LIFECYCLE", rev_rel,
                    f"{uid} transition chain ends at {prev_to!r} but ledger state is {current!r}")
    # --- single-writer cap + active grant match
    in_flight = [uid for uid, u in units.items()
                 if u.get("lifecycle_state") in IN_FLIGHT_STATES]
    if len(in_flight) > 1:
        ctx.add("SINGLE-WRITER", ledger_rel,
                f"{len(in_flight)} units in flight {sorted(in_flight)}; at most 1 repo-wide")
    grant = ctx.ps.get("active_writer_grant")
    in_progress = [uid for uid, u in units.items()
                   if u.get("lifecycle_state") == "IMPLEMENTATION_IN_PROGRESS"]
    if in_progress:
        uid = in_progress[0]
        u = units[uid]
        if not isinstance(grant, dict) or grant.get("unit_id") != uid \
                or grant.get("writer_agent_id") != u.get("implementer_agent_id") \
                or grant.get("grant_id") != u.get("writer_grant_id"):
            ctx.add("SINGLE-WRITER", f"{EXEC_DIR}/program-state.json",
                    f"active_writer_grant must match {uid} (unit_id/writer_agent_id/grant_id)")
    elif grant is not None:
        ctx.add("SINGLE-WRITER", f"{EXEC_DIR}/program-state.json",
                "active_writer_grant must be null when no unit is IMPLEMENTATION_IN_PROGRESS")
    # --- dependency progression
    for uid, u in sorted(units.items()):
        if u.get("lifecycle_state") not in DEP_CHECK_STATES:
            continue
        fm = ctx.fm.get(uid, {})
        for dep in fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []:
            if dep == "TP-IMP-0046":
                continue
            dep_state = units.get(dep, {}).get("lifecycle_state")
            if dep_state != "TECHNICALLY_ACCEPTED_DELEGATED":
                ctx.add("DAG-PROGRESSION", ledger_rel,
                        f"{uid} is {u.get('lifecycle_state')} but dependency {dep} is "
                        f"{dep_state!r}, not TECHNICALLY_ACCEPTED_DELEGATED")
                break
    _pillar3_reviews(ctx)
    _pillar3_zero_drift(ctx)


def _pillar3_reviews(ctx: Ctx) -> None:
    rev_rel = f"{EXEC_DIR}/review-and-checkpoint-ledger.json"
    reviews = ctx.review_ledger.get("reviews", []) or []
    findings_list = ctx.review_ledger.get("findings", []) or []
    by_id = {}
    for r in reviews:
        if not isinstance(r, dict):
            ctx.add("SCHEMA", rev_rel, "review record is not an object")
            continue
        by_id[r.get("review_id")] = r
        _ledger_sha_ok(ctx, r.get("reviewed_sha"), rev_rel,
                       f"review {r.get('review_id')}.reviewed_sha")
        uid = r.get("unit_id")
        implementer = ctx.units.get(uid, {}).get("implementer_agent_id")
        role = r.get("reviewer_role")
        if r.get("review_channel") != "MULTICA_SPECIALIST_ISSUE":
            ctx.add("REVIEW-INDEPENDENCE", rev_rel,
                    f"review {r.get('review_id')} channel {r.get('review_channel')!r} != MULTICA_SPECIALIST_ISSUE "
                    "(native subagent reviews are not independent gates)")
        if role not in ("Code Reviewer", "Security Auditor") or \
                r.get("reviewer_agent_id") != CANONICAL_AGENT_IDS.get(role or ""):
            ctx.add("REVIEW-INDEPENDENCE", rev_rel,
                    f"review {r.get('review_id')} reviewer_agent_id {r.get('reviewer_agent_id')!r} "
                    f"is not the canonical {role} UUID")
        if implementer and r.get("reviewer_agent_id") == implementer:
            ctx.add("REVIEW-INDEPENDENCE", rev_rel,
                    f"review {r.get('review_id')} is a self-review (reviewer == implementer of {uid})")
        if r.get("read_only_attestation") is not True:
            ctx.add("REVIEW-INDEPENDENCE", rev_rel,
                    f"review {r.get('review_id')} lacks read_only_attestation=true")
        if not re.fullmatch(r"[0-9a-f]{64}", str(r.get("verdict_sha256") or "")):
            ctx.add("REVIEW-SHA-BINDING", rev_rel,
                    f"review {r.get('review_id')} verdict_sha256 is not a 64-hex digest")
        if not r.get("multica_issue_key") or not r.get("multica_comment_id"):
            ctx.add("REVIEW-SHA-BINDING", rev_rel,
                    f"review {r.get('review_id')} lacks multica_issue_key/multica_comment_id")
        if not is_strict_int(r.get("blocking_findings_remaining")):
            ctx.add("SCHEMA", rev_rel,
                    f"review {r.get('review_id')} blocking_findings_remaining is not a strict int")
        elif r.get("verdict") == "APPROVE" and r.get("blocking_findings_remaining") != 0:
            ctx.add("REVIEW-SHA-BINDING", rev_rel,
                    f"review {r.get('review_id')} APPROVE with blocking_findings_remaining="
                    f"{r.get('blocking_findings_remaining')!r}")
        if r.get("verdict") not in ("APPROVE", "REQUEST_CHANGES"):
            ctx.add("SCHEMA", rev_rel,
                    f"review {r.get('review_id')} verdict {r.get('verdict')!r} not in closed enum")
    for uid, u in sorted(ctx.units.items()):
        if u.get("lifecycle_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
            continue
        qualified = u.get("qualified_sha")
        eff_tier = _effective_tier(ctx, uid)
        required_roles = TIER_ROLES.get(eff_tier, [])
        mine = [by_id[i] for i in (u.get("independent_review_ids") or []) if i in by_id]
        for role in required_roles:
            approves = [r for r in mine if r.get("reviewer_role") == role
                        and r.get("verdict") == "APPROVE" and r.get("reviewed_sha") == qualified]
            if not approves:
                ctx.add("REVIEW-SHA-BINDING", rev_rel,
                        f"{uid} ({eff_tier}) lacks {role} APPROVE bound to exact qualified_sha "
                        f"{str(qualified)[:8]} (stale/partial reviews are invalid)")
            else:
                r = approves[0]
                if ctx.git_ok and _sha40(r.get("reviewed_sha")) and ctx.tip and \
                        not git_is_ancestor(ctx.root, r["reviewed_sha"], ctx.tip):
                    ctx.add("REVIEW-SHA-BINDING", rev_rel,
                            f"{uid} {role} reviewed_sha {str(r.get('reviewed_sha'))[:8]} "
                            "is not an ancestor of the effective tip")
        for f in findings_list:
            if not isinstance(f, dict) or f.get("unit_id") != uid:
                continue
            _ledger_sha_ok(ctx, f.get("found_at_sha"), rev_rel,
                           f"finding {f.get('finding_id')}.found_at_sha")
            _ledger_sha_ok(ctx, f.get("remediation_sha"), rev_rel,
                           f"finding {f.get('finding_id')}.remediation_sha")
            if f.get("severity") != "BLOCKING":
                continue
            if f.get("status") != "RESOLVED" or not f.get("remediation_sha"):
                ctx.add("REVIEW-SHA-BINDING", rev_rel,
                        f"{uid} BLOCKING finding {f.get('finding_id')} is not RESOLVED with remediation_sha")
                continue
            if ctx.git_ok and _sha40(f.get("found_at_sha")) and _sha40(f.get("remediation_sha")):
                if not git_is_ancestor(ctx.root, f["found_at_sha"], f["remediation_sha"]):
                    ctx.add("REVIEW-SHA-BINDING", rev_rel,
                            f"{uid} finding {f.get('finding_id')} remediation_sha precedes found_at_sha")
                if _sha40(qualified) and not git_is_ancestor(ctx.root, f["remediation_sha"], qualified):
                    ctx.add("REVIEW-SHA-BINDING", rev_rel,
                            f"{uid} finding {f.get('finding_id')} remediation is not "
                            "covered by the final qualified_sha approvals")


    for amend in ctx.review_ledger.get("validator_amendments", []) or []:
        if isinstance(amend, dict):
            _ledger_sha_ok(ctx, amend.get("commit_sha"), rev_rel,
                           f"validator_amendment {amend.get('amendment_id')!r}.commit_sha")


def _pillar3_zero_drift(ctx: Ctx) -> None:
    if not ctx.git_ok or not ctx.tip:
        return
    gate = ctx.ps.get("lifecycle_transition_gate", {})
    transition_sha = gate.get("transition_sha") if isinstance(gate, dict) else None
    if _gate_qualified(ctx):
        if transition_sha is not None:
            _ledger_sha_ok(ctx, transition_sha, f"{EXEC_DIR}/program-state.json",
                           "lifecycle_transition_gate.transition_sha")
        if not transition_sha or not _sha40(transition_sha) \
                or not git_object_present(ctx.root, str(transition_sha)):
            ctx.add("ZERO-CODE-DRIFT", f"{EXEC_DIR}/program-state.json",
                    "gate QUALIFIED requires a resolvable transition_sha")
        else:
            q = _earliest_commit_with(
                ctx, f"{transition_sha}..{ctx.tip}", f"{EXEC_DIR}/program-state.json",
                lambda p: isinstance(p.get("lifecycle_transition_gate"), dict)
                and p["lifecycle_transition_gate"].get("status") == "QUALIFIED")
            if q is None:
                ctx.add("ZERO-CODE-DRIFT", f"{EXEC_DIR}/program-state.json",
                        "no commit at/after transition_sha first records gate QUALIFIED")
            else:
                drift = git_diff_paths(ctx.root, str(transition_sha), q, exclude_exec=True)
                if drift:
                    ctx.add("ZERO-CODE-DRIFT", f"{EXEC_DIR}/program-state.json",
                            f"qualification commit range {str(transition_sha)[:8]}..{q[:8]} "
                            f"modifies non-execution paths: {drift[:5]}")
            _validator_lock(ctx, str(transition_sha))
    for uid, u in sorted(ctx.units.items()):
        if u.get("lifecycle_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
            continue
        qualified = u.get("qualified_sha")
        if not _sha40(qualified) or not git_object_present(ctx.root, str(qualified)):
            continue
        rel = f"{EXEC_DIR}/unit-lifecycle-ledger.json"
        def _accepted(payload, uid=uid):
            for row in payload.get("units", []) if isinstance(payload, dict) else []:
                if isinstance(row, dict) and row.get("unit_id") == uid:
                    return row.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED"
            return False
        at_qualified = _state_at_commit(ctx, str(qualified), rel)
        if at_qualified is not None and _accepted(at_qualified):
            a = str(qualified)
            _, parent_out, _ = run_git(ctx.root, ["rev-parse", f"{qualified}^"])
            parent = parent_out.strip()
            if parent:
                drift = git_diff_paths(ctx.root, parent, a, exclude_exec=True)
                if drift:
                    ctx.add("ZERO-CODE-DRIFT", rel,
                            f"{uid} bundled acceptance into implementation commit {a[:8]} "
                            f"modifies non-execution paths: {drift[:5]} (acceptance must be standalone)")
            continue
        a = _earliest_commit_with(ctx, f"{qualified}..{ctx.tip}", rel, _accepted)
        if a is None:
            ctx.add("ZERO-CODE-DRIFT", rel,
                    f"{uid} qualified at {str(qualified)[:8]} but no later commit first "
                    "records TECHNICALLY_ACCEPTED_DELEGATED")
            continue
        drift = git_diff_paths(ctx.root, str(qualified), a, exclude_exec=True)
        if drift:
            ctx.add("ZERO-CODE-DRIFT", rel,
                    f"{uid} post-review drift {str(qualified)[:8]}..{a[:8]} modifies "
                    f"non-execution paths: {drift[:5]} (unreviewed edits invalidate approvals)")


def _validator_lock(ctx: Ctx, transition_sha: str) -> None:
    rev_rel = f"{EXEC_DIR}/review-and-checkpoint-ledger.json"
    rc, out, _ = run_git(ctx.root, ["log", "--format=%H", "--name-only",
                                   f"{transition_sha}..{ctx.tip}"])
    if rc != 0:
        return
    touches: dict[str, list[str]] = defaultdict(list)
    current = None
    for ln in out.splitlines():
        s = ln.strip()
        if re.fullmatch(r"[0-9a-f]{40}", s):
            current = s
        elif s and current:
            touches[current].append(s)
    amendments = {a.get("commit_sha"): a
                  for a in (ctx.review_ledger.get("validator_amendments", []) or [])
                  if isinstance(a, dict)}
    reviews = {r.get("review_id"): r
               for r in (ctx.review_ledger.get("reviews", []) or [])
               if isinstance(r, dict)}
    for commit, paths in touches.items():
        locked = [p for p in paths if p.startswith(VALIDATOR_LOCK_PREFIXES)]
        if not locked:
            continue
        amend = amendments.get(commit)
        ok = False
        if amend:
            cr = reviews.get(amend.get("code_reviewer_review_id"), {})
            sa = reviews.get(amend.get("security_auditor_review_id"), {})
            ok = (cr.get("verdict") == "APPROVE" and cr.get("reviewed_sha") == commit
                  and cr.get("reviewer_role") == "Code Reviewer"
                  and sa.get("verdict") == "APPROVE" and sa.get("reviewed_sha") == commit
                  and sa.get("reviewer_role") == "Security Auditor")
        if not ok:
            ctx.add("VALIDATOR-LOCK", rev_rel,
                    f"commit {commit[:8]} modifies validator paths {locked[:3]} after "
                    f"transition without a dual-approved validator_amendments record")


def _strip_proto_comment(line: str) -> str:
    out, in_q = [], False
    i = 0
    while i < len(line):
        ch = line[i]
        if ch == '"' and (i == 0 or line[i - 1] != "\\"):
            in_q = not in_q
        if ch == "/" and not in_q and i + 1 < len(line) and line[i + 1] == "/":
            break
        out.append(ch)
        i += 1
    return "".join(out)


def parse_proto(text: str):
    """Brace-depth-aware proto extraction: RPC signatures plus
    (qualified_scope, field) -> tag for message fields, oneof fields
    (scoped to the enclosing message), and enum values."""
    rpcs: dict[str, tuple[str, str]] = {}
    tags: dict[tuple[str, str], int] = {}
    stack: list[tuple[str, str]] = []
    rpc_re = re.compile(r"rpc\s+(\w+)\s*\(\s*(?:stream\s+)?([\w.]+)\s*\)\s*returns\s*"
                        r"\(\s*(?:stream\s+)?([\w.]+)\s*\)")
    block_re = re.compile(r"^(message|enum|oneof|service)\s+(\w+)[^{;]*\{")
    field_re = re.compile(r"([A-Za-z_]\w*)\s*=\s*(\d+)\s*(?:;|\[)")
    for raw in text.splitlines():
        line = _strip_proto_comment(raw).strip()
        if not line:
            continue
        m = rpc_re.search(line)
        if m:
            rpcs[m.group(1)] = (m.group(2), m.group(3))
            opens, closes = line.count("{"), line.count("}")
            for _ in range(max(0, opens - closes)):
                stack.append(("other", ""))
            for _ in range(max(0, closes - opens)):
                if stack:
                    stack.pop()
            continue
        bm = block_re.match(line)
        if bm:
            stack.append((bm.group(1), bm.group(2)))
            continue
        kinds = [k for k, _ in stack]
        if any(k in ("message", "enum") for k in kinds):
            scope_parts = [name for kind, name in stack
                           if kind in ("message", "enum")]
            fm = field_re.search(line)
            if fm and scope_parts:
                tags[(".".join(scope_parts), fm.group(1))] = int(fm.group(2))
        opens, closes = line.count("{"), line.count("}")
        for _ in range(max(0, opens - closes)):
            stack.append(("other", ""))
        for _ in range(max(0, closes - opens)):
            if stack:
                stack.pop()
    return rpcs, tags


def _openapi_ops(doc) -> dict:
    ops = {}
    if not isinstance(doc, dict):
        return ops
    for path, item in (doc.get("paths") or {}).items():
        if not isinstance(item, dict):
            continue
        for method, op in item.items():
            if method.lower() in ("get", "post", "put", "patch", "delete") \
                    and isinstance(op, dict):
                ops[(method.upper(), path)] = op
    return ops


def _cookie_name(doc):
    if not isinstance(doc, dict):
        return None
    direct = (((doc.get("components") or {}).get("securitySchemes") or {})
              .get("AdminSessionCookie") or {}).get("name")
    if direct:
        return direct

    def walk(o):
        if isinstance(o, dict):
            if isinstance(o.get("AdminSessionCookie"), dict):
                v = o["AdminSessionCookie"].get("name")
                if v:
                    return v
            for v in o.values():
                found = walk(v)
                if found:
                    return found
        elif isinstance(o, list):
            for v in o:
                found = walk(v)
                if found:
                    return found
        return None
    return walk(doc)


def _pillar4_contracts(ctx: Ctx) -> None:
    root = ctx.root
    proto_rel = "proto/tanpopo/extension/v1/runtime.proto"
    target_proto_rel = "docs/teep/04-specifications/contracts/proto/runtime_v1_1_target.proto"
    try:
        head_proto = (root / proto_rel).read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        head_proto = ""
    try:
        target_proto = (root / target_proto_rel).read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        target_proto = ""
    head_rpcs, head_tags = parse_proto(head_proto)
    tgt_rpcs, tgt_tags = parse_proto(target_proto)
    if ctx.git_ok:
        raw = git_show_bytes(root, ANCHOR_784A, proto_rel)
        base_rpcs, base_tags = parse_proto(raw.decode("utf-8")) if raw else ({}, {})
        if not EXPECTED_RC9_RPCS.issubset(base_rpcs):
            ctx.add("CONTRACT-COMPAT", proto_rel,
                    f"RC9 baseline at {ANCHOR_784A[:8]} lacks expected RPCs "
                    f"{sorted(EXPECTED_RC9_RPCS - set(base_rpcs))}")
        for name, sig in base_rpcs.items():
            if head_rpcs.get(name) != sig:
                ctx.add("CONTRACT-COMPAT", proto_rel,
                        f"RC9 RPC {name} missing or signature changed: {head_rpcs.get(name)!r} != {sig!r}")
                break
        for name, sig in head_rpcs.items():
            if name not in base_rpcs and tgt_rpcs.get(name) != sig:
                ctx.add("CONTRACT-COMPAT", proto_rel,
                        f"added RPC {name} does not match frozen v1.1 target signature")
                break
        for key, tag in base_tags.items():
            if head_tags.get(key) != tag:
                ctx.add("CONTRACT-COMPAT", proto_rel,
                        f"RC9 proto tag {key}={tag} missing/renumbered at HEAD ({head_tags.get(key)!r})")
                break
        for key, tag in head_tags.items():
            if key not in base_tags and tgt_tags.get(key) != tag:
                ctx.add("CONTRACT-COMPAT", proto_rel,
                        f"added proto tag {key}={tag} absent from frozen v1.1 target")
                break
    _pillar4_openapi(ctx)
    _pillar4_migrations(ctx)


def _pillar4_openapi(ctx: Ctx) -> None:
    yamls = ctx.yamls
    admin_head = _openapi_ops(yamls.get("head_admin"))
    dp_head = _openapi_ops(yamls.get("head_dp"))
    admin_tgt = _openapi_ops(yamls.get("tgt_admin"))
    dp_tgt = _openapi_ops(yamls.get("tgt_dp"))
    if ctx.git_ok and yamls.get("base_admin") is not None and yamls.get("base_dp") is not None:
        for label, head, base, tgt in (
                ("admin", admin_head, _openapi_ops(yamls.get("base_admin")), admin_tgt),
                ("dataplane", dp_head, _openapi_ops(yamls.get("base_dp")), dp_tgt)):
            missing = sorted(set(base) - set(head))
            if missing:
                ctx.add("CONTRACT-COMPAT", f"openapi/{label}-v1.yaml",
                        f"RC9 operations deleted/renamed: {missing[:5]} (operations are never deleted; "
                        "legacy A2A transitions to 410 Gone stubs in place)")
            added = sorted(set(head) - set(base))
            invented = [op for op in added if op not in tgt]
            if invented:
                ctx.add("CONTRACT-COMPAT", f"openapi/{label}-v1.yaml",
                        f"operations beyond RC9 absent from frozen target: {invented[:5]}")
    # AdminSessionCookie lifecycle gate (TP-IMP-0059)
    cookie = _cookie_name(yamls.get("head_admin"))
    st59 = ctx.units.get("TP-IMP-0059", {}).get("lifecycle_state")
    if cookie is None:
        ctx.add("CONTRACT-COMPAT", "openapi/admin-v1.yaml",
                "AdminSessionCookie.name missing")
    elif st59 in ("AUTHORIZED_BLOCKED_ON_DEPS", "READY_FOR_EXECUTION"):
        if cookie != OLD_COOKIE:
            ctx.add("CONTRACT-COMPAT", "openapi/admin-v1.yaml",
                    f"AdminSessionCookie.name {cookie!r} != {OLD_COOKIE!r} before TP-IMP-0059 implementation")
    elif st59 == "TECHNICALLY_ACCEPTED_DELEGATED":
        if cookie != NEW_COOKIE:
            ctx.add("CONTRACT-COMPAT", "openapi/admin-v1.yaml",
                    f"AdminSessionCookie.name {cookie!r} != {NEW_COOKIE!r} after TP-IMP-0059 acceptance")
    elif st59 in ADVANCED_STATES:
        if cookie not in (OLD_COOKIE, NEW_COOKIE):
            ctx.add("CONTRACT-COMPAT", "openapi/admin-v1.yaml",
                    f"AdminSessionCookie.name {cookie!r} outside the TP-IMP-0059 transition set")
    # Legacy A2A 410 retirement (ops stubbed in the frozen target)
    st97 = ctx.units.get("TP-IMP-0097", {}).get("lifecycle_state")
    if st97 == "TECHNICALLY_ACCEPTED_DELEGATED":
        for key, op in sorted(dp_tgt.items()):
            if op.get("x-tanpopo-lifecycle") != A2A_RETIREMENT:
                continue
            head_op = dp_head.get(key)
            if head_op is None:
                continue  # deletion already reported vs RC9 baseline
            responses = {str(k) for k in (head_op.get("responses") or {})}
            if head_op.get("deprecated") is not True \
                    or head_op.get("x-tanpopo-lifecycle") != A2A_RETIREMENT \
                    or "410" not in responses:
                ctx.add("CONTRACT-COMPAT", "openapi/dataplane-v1.yaml",
                        f"legacy A2A operation {key[0]} {key[1]} must be a deprecated "
                        f"{A2A_RETIREMENT} 410 Gone stub after TP-IMP-0097")
                break
    # 496/496 target parity once TP-IMP-0106 is accepted
    st106 = ctx.units.get("TP-IMP-0106", {}).get("lifecycle_state")
    if st106 == "TECHNICALLY_ACCEPTED_DELEGATED":
        if set(admin_head) != set(admin_tgt) or set(dp_head) != set(dp_tgt):
            ctx.add("CONTRACT-COMPAT", "openapi/",
                    "HEAD operation sets must equal frozen targets exactly (496/496) "
                    "once TP-IMP-0106 is TECHNICALLY_ACCEPTED_DELEGATED")


def _pillar4_migrations(ctx: Ctx) -> None:
    root = ctx.root
    plans = [
        ("sqlite", 27, {28: "TP-IMP-0050", 29: "TP-IMP-0050", 30: "TP-IMP-0050",
                        31: "TP-IMP-0051", 32: "TP-IMP-0051", 33: "TP-IMP-0051",
                        34: "TP-IMP-0051", 35: "TP-IMP-0051"}, (36, "TP-IMP-0097")),
        ("postgres", 7, {8: "TP-IMP-0050", 9: "TP-IMP-0050", 10: "TP-IMP-0050",
                         11: "TP-IMP-0051", 12: "TP-IMP-0051", 13: "TP-IMP-0051",
                         14: "TP-IMP-0051", 15: "TP-IMP-0051"}, (16, "TP-IMP-0097")),
    ]
    refinements = ctx.ps.get("migration_refinements", []) or []
    refined_names = {e.get("filename") for e in refinements if isinstance(e, dict)}
    for sub, base_max, owners, (contract_num, contract_owner) in plans:
        rel_dir = f"db/migrations/{sub}"
        disk = {}
        if (root / rel_dir).is_dir():
            for p in sorted((root / rel_dir).glob("*.sql")):
                m = re.match(r"(\d+)_.*\.sql$", p.name)
                if m:
                    disk[int(m.group(1))] = p
        if ctx.git_ok:
            for rel in git_ls_tree(root, ANCHOR_784A, rel_dir):
                if not rel.endswith(".sql"):
                    continue
                m = re.match(r"(\d+)_.*\.sql$", Path(rel).name)
                if not m or int(m.group(1)) > base_max:
                    continue
                want = git_show_bytes(root, ANCHOR_784A, rel)
                have = disk.get(int(m.group(1)))
                if have is None or want is None or have.read_bytes() != want:
                    ctx.add("CONTRACT-COMPAT", rel,
                            f"RC9 baseline migration mutated or missing vs {ANCHOR_784A[:8]}")
        for num, owner in owners.items():
            if num in disk:
                st = ctx.units.get(owner, {}).get("lifecycle_state")
                if st not in ADVANCED_STATES:
                    ctx.add("CONTRACT-COMPAT", str(disk[num].relative_to(root)),
                            f"expansion migration {num:04d} present before owner {owner} "
                            f"is in flight (state {st!r})")
        if contract_num in disk:
            st = ctx.units.get(contract_owner, {}).get("lifecycle_state")
            if st not in ADVANCED_STATES:
                ctx.add("CONTRACT-COMPAT", str(disk[contract_num].relative_to(root)),
                        f"contraction migration {contract_num:04d} barred before "
                        f"{contract_owner} is in flight (state {st!r})")
        for num, p in disk.items():
            if num > contract_num and p.name not in refined_names:
                ctx.add("CONTRACT-COMPAT", str(p.relative_to(root)),
                        f"migration beyond {contract_num:04d} requires a reviewed "
                        "program-state migration_refinements[] entry (never renumber)")
        # shipped-migration freeze after owner acceptance
        for owner in {contract_owner, *owners.values()}:
            u = ctx.units.get(owner, {})
            if u.get("lifecycle_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
                continue
            qualified = u.get("qualified_sha")
            if not _sha40(qualified) or not ctx.git_ok:
                continue
            owned = [n for n, o in owners.items() if o == owner]
            if owner == contract_owner:
                owned.append(contract_num)
            for num in owned:
                p = disk.get(num)
                if p is None:
                    continue
                rel = str(p.relative_to(root))
                want = git_show_bytes(root, str(qualified), rel)
                if want is not None and p.read_bytes() != want:
                    ctx.add("CONTRACT-COMPAT", rel,
                            f"shipped migration mutated after {owner} acceptance "
                            f"(frozen at qualified {str(qualified)[:8]})")


def _obligation_class(oid: str, mapped_w0w5: list) -> tuple[str, str]:
    if oid == ARCHIVED_OBLIGATION:
        return "HISTORICAL_ARCHIVED_CLOSED_DEC_102", "CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE"
    if oid in PERMANENTLY_BLOCKED:
        return "PERMANENTLY_BLOCKED_IN_W0_W5", "BLOCKED"
    if oid in REMEDIABLE:
        return ("W0_W5_REMEDIABLE_PENDING_FOUNDER_ACCEPTANCE",
                "REMEDIATED_AND_VERIFIED_W0_W5_PENDING_FOUNDER_ACCEPTANCE")
    if not mapped_w0w5:
        return "W5B_W6_ONLY_FROZEN_IN_W0_W5", None  # max = preserved status
    return ("W0_W5_INTERMEDIATE_EVIDENCE_PENDING_W5B_W6_CERT",
            "IMPLEMENTED_AND_WAVE_VERIFIED_PENDING_W5B_W6_CERTIFICATION")


def _pillar5_assurance(ctx: Ctx) -> None:
    rel = f"{EXEC_DIR}/assurance-disposition-ledger.json"
    ledger = _load_json_file(
        ctx, "docs/teep/04-specifications/data/residual-risks-and-assurance-ledger.json")
    oracle = {}
    if isinstance(ledger, dict):
        oracle = {i.get("id"): i for i in ledger.get("items", [])}
    plan = _load_json_file(
        ctx, "docs/planning/teep-05/data/assurance-obligation-closure-plan.json")
    plan_by_id = {}
    if isinstance(plan, dict):
        plan_by_id = {o.get("obligation_id"): o for o in plan.get("obligations", [])}
    by_id = {}
    for o in ctx.obligations:
        if isinstance(o, dict) and o.get("obligation_id"):
            by_id[o["obligation_id"]] = o
    if sorted(by_id) != sorted(oracle):
        ctx.add("ORACLE-PARITY", rel,
                f"obligation inventory drift vs TEEP-04 ledger oracle ({len(by_id)} vs {len(oracle)} rows)")
    for oid, o in sorted(by_id.items()):
        item = oracle.get(oid, {})
        planned = plan_by_id.get(oid, {})
        mapped_all = planned.get("mapped_units", []) if isinstance(planned, dict) else []
        split05 = [u for u in mapped_all if 48 <= int(str(u).split("-")[-1] or 0) <= 107] \
            if all(str(u).split("-")[-1].isdigit() for u in mapped_all) else []
        splitb6 = [u for u in mapped_all if str(u).split("-")[-1].isdigit()
                   and int(str(u).split("-")[-1]) >= 108]
        parity = {
            "category": item.get("category"),
            "severity": item.get("severity"),
            "preserved_teep04_status": item.get("status"),
            "required_verification_gate": item.get("required_verification_gate"),
            "mapped_units_all": mapped_all,
            "mapped_units_w0_w5": split05,
            "mapped_units_w5b_w6": splitb6,
        }
        for field, want in parity.items():
            if want is not None and o.get(field) != want:
                ctx.add("ORACLE-PARITY", rel,
                        f"{oid} field {field!r} drift: ledger {o.get(field)!r} != oracle {want!r}")
                break
        cls, mx = _obligation_class(oid, split05)
        if o.get("w0_w5_eligibility_class") != cls:
            ctx.add("ASSURANCE-CAP", rel,
                    f"{oid} eligibility class {o.get('w0_w5_eligibility_class')!r} != recomputed {cls!r}")
        want_max = o.get("preserved_teep04_status") if mx is None else mx
        if o.get("max_allowed_w0_w5_status") != want_max:
            ctx.add("ASSURANCE-CAP", rel,
                    f"{oid} max_allowed_w0_w5_status {o.get('max_allowed_w0_w5_status')!r} != {want_max!r}")
        waves = [wave_of(u) for u in split05]
        want_gate = None
        if waves:
            order = ["W0", "W1", "W2", "W3", "W4", "W5"]
            hi = max((w for w in waves if w in order), key=order.index, default=None)
            want_gate = WAVE_EXIT_GATES.get(hi) if hi else None
        if o.get("required_w0_w5_wave_exit_gate") != want_gate:
            ctx.add("ORACLE-PARITY", rel,
                    f"{oid} required_w0_w5_wave_exit_gate {o.get('required_w0_w5_wave_exit_gate')!r} != {want_gate!r}")
        active = o.get("active_status")
        preserved = o.get("preserved_teep04_status")
        evidence = o.get("evidence_records") or []
        def _accepted(uid):
            return ctx.units.get(uid, {}).get("lifecycle_state") == \
                "TECHNICALLY_ACCEPTED_DELEGATED"
        def _has_evidence():
            return isinstance(evidence, list) and len(evidence) > 0 and all(
                isinstance(e, dict) and (e.get("sha") or e.get("ref")) for e in evidence)
        if cls == "HISTORICAL_ARCHIVED_CLOSED_DEC_102":
            if active != "CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE":
                ctx.add("ASSURANCE-CAP", rel, f"{oid} archived status mutated: {active!r}")
        elif cls == "PERMANENTLY_BLOCKED_IN_W0_W5":
            if active != "BLOCKED":
                ctx.add("ASSURANCE-CAP", rel,
                        f"{oid} must remain BLOCKED throughout W0-W5 (got {active!r})")
        elif cls == "W5B_W6_ONLY_FROZEN_IN_W0_W5":
            if active != preserved or evidence:
                ctx.add("ASSURANCE-CAP", rel,
                        f"{oid} is W5B/W6-only frozen: active_status must equal preserved "
                        f"status with zero evidence records (got {active!r})")
        elif cls == "W0_W5_REMEDIABLE_PENDING_FOUNDER_ACCEPTANCE":
            if active == preserved:
                pass
            elif active == "REMEDIATED_AND_VERIFIED_W0_W5_PENDING_FOUNDER_ACCEPTANCE":
                if not (_accepted("TP-IMP-0048") and _accepted("TP-IMP-0058") and _has_evidence()):
                    ctx.add("ASSURANCE-CAP", rel,
                            f"{oid} remediated status requires TP-IMP-0048 + TP-IMP-0058 accepted "
                            "with live evidence records")
            else:
                ctx.add("ASSURANCE-CAP", rel, f"{oid} active_status {active!r} exceeds W0-W5 cap")
        else:  # intermediate GA-gated
            if active == preserved:
                pass
            elif active == "IMPLEMENTED_AND_WAVE_VERIFIED_PENDING_W5B_W6_CERTIFICATION":
                gate_ok = want_gate is None or _accepted(want_gate)
                if not (all(_accepted(u) for u in split05) and gate_ok and _has_evidence()):
                    ctx.add("ASSURANCE-CAP", rel,
                            f"{oid} intermediate status requires all mapped W0-W5 units + wave exit "
                            "gate accepted with evidence records")
            else:
                ctx.add("ASSURANCE-CAP", rel, f"{oid} active_status {active!r} exceeds W0-W5 cap")
        if o.get("closed_in_w0_w5") is not False:
            ctx.add("ASSURANCE-CAP", rel,
                    f"{oid} closed_in_w0_w5 must be false (premature closure)")
    counts = Counter(o.get("w0_w5_eligibility_class") for o in by_id.values())
    premature = sum(1 for o in by_id.values() if o.get("closed_in_w0_w5") is True)
    # header parity is checked against the assurance ledger file header
    obl_doc = _load_exec_json_cached(ctx)
    if isinstance(obl_doc, dict):
        if obl_doc.get("obligation_count") != len(by_id):
            ctx.add("SCHEMA", rel,
                    f"obligation_count {obl_doc.get('obligation_count')!r} != {len(by_id)} rows")
        if obl_doc.get("premature_closures") != premature:
            ctx.add("SCHEMA", rel,
                    f"premature_closures {obl_doc.get('premature_closures')!r} != recomputed {premature}")
        if obl_doc.get("eligibility_class_counts") != dict(counts):
            ctx.add("SCHEMA", rel,
                    f"eligibility_class_counts {obl_doc.get('eligibility_class_counts')!r} != recomputed {dict(counts)!r}")


def _load_exec_json_cached(ctx: Ctx):
    p = ctx.root / EXEC_DIR / "assurance-disposition-ledger.json"
    try:
        return strict_json_loads(p.read_text(encoding="utf-8"))
    except (OSError, ValueError, UnicodeDecodeError):
        return None


def _is_denied_refinement_path(path: str, uid: str) -> bool:
    if path.startswith(FROZEN_DELTA_PREFIXES) or path in TEEP05_CORE_PATHS:
        return True
    if path.startswith(VALIDATOR_LOCK_PREFIXES):
        return True
    if path.startswith(("schemas/tds-semantic-tokens-v2", "web/console/src/ui/adapters/tanpopo-native")):
        return True
    if uid == "TP-IMP-0105" and path in ("go.mod", "go.sum"):
        return True
    return False


def _attributed(ctx: Ctx, uid: str, path: str) -> bool:
    if path.startswith("docs/execution/teep-05/"):
        return True
    if _is_denied_refinement_path(path, uid):
        return False
    targets = ctx.fm.get(uid, {}).get("target_paths", [])
    if not isinstance(targets, list):
        targets = []
    for t in targets:
        if t.endswith("/") and path.startswith(t):
            return True
        if path == t:
            return True
    if path.endswith("_test.go"):
        for t in targets:
            if t.endswith("/") and path.startswith(t):
                return True
    if path in ("web/console/src/api/generated.ts",
                "web/console/src/api/operation-policy.generated.ts") \
            or path.startswith("internal/webui/dist/"):
        if any(t == "openapi/admin-v1.yaml" or t.startswith("web/console/")
               for t in targets):
            return True
    for e in _refinements_for(ctx, uid):
        for rp in e.get("paths", []) or []:
            if rp.endswith("/") and path.startswith(rp):
                return True
            if path == rp:
                return True
    return False


def _pillar6_hygiene_ci(ctx: Ctx) -> None:
    root = ctx.root
    # refinement denylist (all units)
    for e in ctx.ps.get("path_refinements", []) or []:
        if not isinstance(e, dict):
            continue
        for p in e.get("paths", []) or []:
            if _is_denied_refinement_path(str(p), str(e.get("unit_id", ""))):
                ctx.add("PATH-ATTRIBUTION", f"{EXEC_DIR}/program-state.json",
                        f"path_refinements entry for {e.get('unit_id')} illegally covers {p} "
                        "(frozen corpora / validators / W5B-W6 / TP-IMP-0105 go.mod are never refinable)")
    if not ctx.git_ok:
        return
    tip = ctx.tip
    # pre-transition allowlist
    if not _gate_qualified(ctx):
        changed = git_diff_paths(root, ANCHOR_57B2, tip)
        bad = [p for p in changed
               if p not in PRE_TRANSITION_ALLOWLIST_EXACT
               and not p.startswith(PRE_TRANSITION_ALLOWLIST_PREFIXES)]
        if bad:
            ctx.add("PRE-TRANSITION-FREEZE", bad[0],
                    f"pre-qualification changes outside the Section 3 allowlist: {bad[:5]}")
    else:
        # per-unit path attribution
        for uid, u in sorted(ctx.units.items()):
            st = u.get("lifecycle_state")
            start = u.get("starting_checkpoint_sha")
            if not _sha40(start):
                continue
            paths = []
            if st == "TECHNICALLY_ACCEPTED_DELEGATED" and _sha40(u.get("qualified_sha")):
                paths = git_diff_paths(root, str(start), str(u["qualified_sha"]))
            elif st == "IMPLEMENTATION_IN_PROGRESS":
                paths = git_diff_paths(root, str(start), tip)
            for p in paths:
                if not _attributed(ctx, uid, p):
                    ctx.add("PATH-ATTRIBUTION", p,
                            f"{uid} delta path not attributable to frozen target_paths, "
                            "generated/dist rules, docs/execution, or a reviewed path_refinements entry")
    # git identity + merge allowlist
    rc, log, _ = run_git(root, ["log", "--no-merges",
                                f"--format=%an%x00%ae%x00%cn%x00%ce",
                                f"{ANCHOR_032E}..{tip}"])
    if rc == 0:
        bad = 0
        first = ""
        for line in log.splitlines():
            bits = line.split("\x00")
            if len(bits) != 4:
                continue
            an, ae, cn, ce = bits
            if an != DEC100_NAME or cn != DEC100_NAME or ae != DEC100_EMAIL or ce != DEC100_EMAIL:
                bad += 1
                first = first or f"author {an} <{ae}> committer {cn} <{ce}>"
        if bad:
            ctx.add("GIT-IDENTITY", "HEAD",
                    f"{bad} non-merge commit(s) lack DEC-100 identity (first: {first})")
    rc, merges, _ = run_git(root, ["log", "--merges", "--format=%H",
                                   f"{ANCHOR_032E}..{git_head_sha(root)}"])
    if rc == 0:
        allowed = {ANCHOR_784A, ANCHOR_57B2}
        head = git_head_sha(root)
        if tip != head:
            allowed.add(head)  # synthetic pull_request merge at HEAD
        for m in [ln.strip() for ln in merges.splitlines() if ln.strip()]:
            if m not in allowed:
                ctx.add("GIT-IDENTITY", m,
                        "merge commit outside {784a0c8e, 57b20aaa, synthetic pull_request HEAD}")
                break
    # Multica sidecar hygiene
    rc, tracked, _ = run_git(root, ["ls-files"])
    if rc == 0:
        for p in tracked.splitlines():
            if SIDECAR_RE.match(p.strip()):
                ctx.add("HYGIENE", p.strip(), "tracked Multica runtime sidecar must never be committed")
                break
    rc, staged, _ = run_git(root, ["diff", "--cached", "--name-only"])
    if rc == 0:
        bad = [p for p in staged.splitlines() if SIDECAR_RE.match(p.strip())]
        if bad:
            ctx.add("HYGIENE", bad[0], "staged Multica runtime sidecar")
    rc, grep_out, _ = run_git(root, ["grep", "-l", RUNTIME_MARKER, "HEAD", "--", "."])
    if rc == 0 and grep_out.strip():
        ctx.add("HYGIENE", grep_out.splitlines()[0].strip(),
                f"committed {RUNTIME_MARKER} block found in HEAD tree")
    rc, tags, _ = run_git(root, ["tag", "--list"])
    if rc == 0 and tags.strip():
        ctx.add("HYGIENE", "git tag",
                f"release tags are forbidden during PAND-84: {tags.splitlines()[:3]}")
    _agents_checks(ctx)
    _ci_checks(ctx)


def _agents_checks(ctx: Ctx) -> None:
    root = ctx.root
    rel = "AGENTS.md"
    transition_recorded = isinstance(
        ctx.ps.get("lifecycle_transition_gate"), dict) and \
        ctx.ps["lifecycle_transition_gate"].get("transition_sha") is not None
    def _check_text(text: str, where: str):
        for marker in AGENTS_MARKERS:
            if marker not in text:
                ctx.add("HYGIENE", rel, f"{where} AGENTS.md missing governance marker: {marker!r}")
        if transition_recorded:
            for dec in ("DEC-104", "DEC-105"):
                if dec not in text:
                    ctx.add("HYGIENE", rel,
                            f"{where} AGENTS.md missing {dec} (required once transition_sha is recorded; "
                            "S3 landing state precedes the S3-2 governance sync)")
        if "\r" in text:
            ctx.add("HYGIENE", rel, f"{where} AGENTS.md has non-LF line endings")
    raw_head = git_show_bytes(root, ctx.tip, rel) if ctx.git_ok else None
    if raw_head is not None:
        head_text = raw_head.decode("utf-8", errors="replace")
        if RUNTIME_MARKER in head_text:
            ctx.add("HYGIENE", rel, f"committed HEAD:AGENTS.md contains a {RUNTIME_MARKER} block")
        _check_text(head_text, "committed")
    work = root / rel
    if work.is_file():
        try:
            text = work.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError):
            text = ""
        idx = text.find(RUNTIME_BEGIN)
        if idx > 0:
            text = text[:idx]
        _check_text(text, "working-tree (trailing Multica block stripped)")


def _ci_checks(ctx: Ctx) -> None:
    root = ctx.root
    rel = ".github/workflows/ci.yml"
    try:
        ci_text = (root / rel).read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        ci_text = ""
    for needle in ("continue-on-error: true", "if: false", "--allow-fixture-no-git"):
        if needle in ci_text:
            ctx.add("CI-INTEGRITY", rel, f"CI weakening marker present: {needle}")
    # `|| true` is baseline-relative: the one benign netns grep idiom at
    # 57b20aaa (Stage 1 `grep -vx "lo" || true`) is grandfathered; any NEW
    # failure-masking occurrence vs the frozen baseline fails closed.
    head_lines = Counter(ln.strip() for ln in ci_text.splitlines() if "|| true" in ln)
    if ctx.git_ok:
        raw = git_show_bytes(root, ANCHOR_57B2, rel)
        base_text = raw.decode("utf-8", errors="replace") if raw else ""
        base_lines = Counter(ln.strip() for ln in base_text.splitlines() if "|| true" in ln)
        novel = head_lines - base_lines
        if novel:
            ctx.add("CI-INTEGRITY", rel,
                    f"new failure-masking `|| true` vs frozen baseline: {list(novel)[:2]}")
    if "fetch-depth: 0" not in ci_text or "fetch-depth: 1" in ci_text:
        ctx.add("CI-INTEGRITY", rel, "Stage 2 checkout must retain fetch-depth: 0 (full history)")
    thresholds = set()
    for ln in ci_text.splitlines():
        if "coverage" in ln:
            for m in re.finditer(r"<\s*(\d+\.\d+)", ln):
                thresholds.add(float(m.group(1)))
    if 90.0 not in thresholds or 85.0 not in thresholds:
        ctx.add("CI-INTEGRITY", rel,
                f"coverage floors must retain 90.0/85.0 thresholds (found {sorted(thresholds)})")
    # structural job-name checks via parsed YAML
    ci_doc = ctx.yamls.get("ci_head") if isinstance(ctx.yamls.get("ci_head"), dict) else {}
    jobs = ci_doc.get("jobs") or {}
    names = [str(j.get("name", "")) for j in jobs.values() if isinstance(j, dict)]
    for want in REQUIRED_CHECK_NAMES:
        if want not in names:
            ctx.add("CI-INTEGRITY", rel, f"required check name missing from ci.yml jobs: {want!r}")
    if not any(n.startswith("Stage 1 — Pure-Go Build & Small Tests") for n in names):
        ctx.add("CI-INTEGRITY", rel,
                "required Stage 1 check name missing (matrix.os template must be preserved)")
    release_doc = ctx.yamls.get("release_head") if isinstance(ctx.yamls.get("release_head"), dict) else {}
    release_names = [str(j.get("name", "")) for j in (release_doc.get("jobs") or {}).values()
                     if isinstance(j, dict)]
    if "Cross-platform, OCI, SBOM & signing dry run" not in release_names:
        ctx.add("CI-INTEGRITY", ".github/workflows/release-dry-run.yml",
                "required release-dry-run check name missing")
    # S3-2 wiring substrings activate once transition_sha is recorded.
    gate = ctx.ps.get("lifecycle_transition_gate", {})
    if isinstance(gate, dict) and gate.get("transition_sha") is not None:
        stage2 = jobs.get("stage2-dual-db-postgres") or {}
        services = stage2.get("services") or {}
        if "postgres-teep04" not in services:
            ctx.add("CI-INTEGRITY", rel,
                    "Stage 2 must define the isolated postgres-teep04 service (S3-2 wiring)")
        run_text = "\n".join(str(s.get("run", "")) for s in (stage2.get("steps") or [])
                             if isinstance(s, dict))
        for sub in STAGE2_REQUIRED_SUBSTRINGS:
            if sub not in run_text and sub not in ci_text:
                ctx.add("CI-INTEGRITY", rel,
                        f"Stage 2 required step substring missing after transition: {sub}")
        if "verify_historical_checkpoints.py --require-git" not in run_text:
            ctx.add("CI-INTEGRITY", rel,
                    "Stage 2 must run verify_historical_checkpoints.py --require-git")


def _prepare_yamls(ctx: Ctx) -> None:
    root = ctx.root
    files: dict[str, Path] = {
        "head_admin": root / "openapi/admin-v1.yaml",
        "head_dp": root / "openapi/dataplane-v1.yaml",
        "tgt_admin": root / "docs/teep/04-specifications/contracts/openapi/admin-v1-target.yaml",
        "tgt_dp": root / "docs/teep/04-specifications/contracts/openapi/dataplane-v1-target.yaml",
        "ci_head": root / ".github/workflows/ci.yml",
        "release_head": root / ".github/workflows/release-dry-run.yml",
    }
    if ctx.git_ok:
        for label, rel in (("base_admin", "openapi/admin-v1.yaml"),
                           ("base_dp", "openapi/dataplane-v1.yaml"),
                           ("ci_anchor", ".github/workflows/ci.yml")):
            raw = git_show_bytes(root, ANCHOR_784A if label.startswith("base") else ANCHOR_57B2, rel)
            if raw is not None:
                files[label] = ctx.tmp_path(f"{label}.yaml", raw.decode("utf-8", errors="replace"))
    present = {k: v for k, v in files.items() if v.is_file()}
    docs = ctx.yaml_docs(present)
    ctx.yamls = docs or {}
    for label, doc in list(ctx.yamls.items()):
        if isinstance(doc, dict) and "__yaml_error__" in doc:
            ctx.add("CONTRACT-COMPAT", str(files.get(label, label)),
                    f"YAML parse error: {doc['__yaml_error__']}")


def validate(root: Path, git_mode: str = "require") -> tuple[list[Finding], list[str]]:
    ctx = Ctx(root.resolve(), git_mode)
    try:
        _load_state(ctx)
        # git history posture (fail-closed in require mode)
        if not (ctx.root / ".git").exists():
            if git_mode == "require":
                ctx.add("GIT-HISTORY", ".git",
                        "not a git checkout; active-implementation validation fails closed")
            else:
                ctx.notes.append("git checks skipped: not a git checkout (test fixture mode)")
        else:
            _, shallow, _ = run_git(ctx.root, ["rev-parse", "--is-shallow-repository"])
            if shallow.strip() == "true":
                if git_mode == "require":
                    ctx.add("GIT-HISTORY", ".git", "shallow repository; full history required")
                else:
                    ctx.notes.append("git checks skipped: shallow repository (test fixture mode)")
            elif _ancestry_ok(ctx.root):
                ctx.git_ok = True
                ctx.tip = effective_tip_sha(ctx.root)
            else:
                if git_mode == "require":
                    ctx.add("GIT-HISTORY", ".git",
                            "missing baseline ancestry 032e7d5d -> 784a0c8e -> 6d13799b -> 57b20aaa -> HEAD")
                else:
                    ctx.notes.append("git checks skipped: baseline ancestry absent (test fixture mode)")
        _prepare_yamls(ctx)
        _pillar1_schema_oracle(ctx)
        _pillar2_scope_boundaries(ctx)
        _pillar3_lifecycle(ctx)
        _pillar4_contracts(ctx)
        _pillar5_assurance(ctx)
        _pillar6_hygiene_ci(ctx)
        ctx.findings.sort(key=lambda f: (f.code, f.path, f.message))
        return ctx.findings, ctx.notes
    finally:
        ctx.cleanup()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Validate active W0-W5 implementation lifecycle state (fail-closed).")
    parser.add_argument("--repo-root", default=None,
                        help="repository root (default: derived from this script's location)")
    parser.add_argument("--format", choices=("text", "json"), default="text")
    git_group = parser.add_mutually_exclusive_group()
    git_group.add_argument("--require-git", action="store_true",
                           help="fail closed on missing/shallow git history or baseline objects (CI; default)")
    git_group.add_argument("--allow-fixture-no-git", action="store_true",
                           help="synthetic unit-test fixtures only: degrade git checks to notes")
    args = parser.parse_args(argv)
    git_mode = "allow_fixture" if args.allow_fixture_no_git else "require"
    root = Path(args.repo_root) if args.repo_root else Path(__file__).resolve().parents[2]
    findings, notes = validate(root, git_mode)
    if args.format == "json":
        print(json.dumps({
            "repo_root": str(root),
            "finding_count": len(findings),
            "findings": [{"code": f.code, "path": f.path, "message": f.message} for f in findings],
            "notes": notes,
        }, indent=2, ensure_ascii=False))
    else:
        for f in findings:
            print(f.line())
        for note in notes:
            print(f"NOTE {note}", file=sys.stderr)
        print(f"validate_active_implementation: {len(findings)} finding(s)")
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main())
