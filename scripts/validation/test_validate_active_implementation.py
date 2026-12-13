#!/usr/bin/env python3
"""Synthetic lifecycle tests for validate_active_implementation.py (S3-1).

Builds a minimal full-history git fixture whose single anchor commit
plays all baseline roles (module anchors monkeypatched), with real
frozen planning oracles copied in and generated proto/OpenAPI/CI
contracts. Exercises P-ACT-01..04 positives and N-ACT-01..12 negatives
from the Section 3 verification matrix (design section 6.3).

Run from the repository root:
  PYTHONDONTWRITEBYTECODE=1 python3 -m unittest \
      scripts/validation/test_validate_active_implementation.py
"""
import hashlib
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
REAL_ROOT = HERE.parents[1]
_spec = importlib.util.spec_from_file_location(
    "validate_active_implementation", HERE / "validate_active_implementation.py")
validator = importlib.util.module_from_spec(_spec)
sys.modules[_spec.name] = validator
_spec.loader.exec_module(validator)

ENV = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
SE_UUID = validator.CANONICAL_AGENT_IDS["Software Engineer"]
CR_UUID = validator.CANONICAL_AGENT_IDS["Code Reviewer"]
SA_UUID = validator.CANONICAL_AGENT_IDS["Security Auditor"]
PR_UUID = validator.CANONICAL_AGENT_IDS["Platform & Release"]
RPCS = [
    ("BuildValidationProbe", "BuildValidationProbeRequest", "BuildValidationProbeResponse"),
    ("VerifyValidationResult", "VerifyValidationResultRequest", "VerifyValidationResultResponse"),
    ("TransformRequest", "TransformRequestInput", "TransformResponse"),
    ("TransformResponse", "TransformResponseInput", "TransformResponseOutput"),
    ("TransformStreamChunk", "TransformStreamChunkInput", "TransformStreamChunkOutput"),
    ("NormalizeError", "NormalizeErrorInput", "NormalizeErrorOutput"),
    ("ExtractUsage", "ExtractUsageInput", "ExtractUsageOutput"),
    ("InspectNativeRequest", "InspectNativeRequestInput", "InspectNativeRequestOutput"),
    ("EvaluateGuardrail", "EvaluateGuardrailRequest", "EvaluateGuardrailResponse"),
    ("CancelExecution", "CancelExecutionRequest", "CancelExecutionResponse"),
]
A2A_OPS = [
    ("get", "/.well-known/agent.json"), ("get", "/a2a/agents"),
    ("post", "/a2a/tasks"), ("get", "/a2a/tasks/{taskId}"),
    ("post", "/a2a/tasks/{taskId}/cancel"), ("post", "/a2a/tasks/{taskId}/resume"),
]


def write(path: Path, text: str):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")


def git(root: Path, *args, name="Nguyễn Công Ben", email="nben940665@gmail.com"):
    subprocess.run(["git", "-C", str(root), "-c", f"user.name={name}",
                    "-c", f"user.email={email}", *args],
                   check=True, capture_output=True, timeout=120, env=ENV)


def head_sha(root: Path) -> str:
    proc = subprocess.run(["git", "-C", str(root), "rev-parse", "HEAD"],
                          capture_output=True, text=True, check=True, timeout=60)
    return proc.stdout.strip()


def commit_all(root: Path, message: str, name="Nguyễn Công Ben",
               email="nben940665@gmail.com") -> str:
    git(root, "add", "-A", name=name, email=email)
    git(root, "commit", "-q", "-m", message, name=name, email=email)
    return head_sha(root)


def proto_text(added: bool = False) -> str:
    lines = ['syntax = "proto3";', "", "service ExtensionRuntimeService {"]
    for name, req, resp in RPCS:
        lines.append(f"  rpc {name}({req}) returns ({resp});")
    if added:
        lines.append("  rpc AddedRpc(AddedRequest) returns (AddedResponse);")
    lines += ["}", "", "message Rc9Tags {"]
    for i in range(1, 127):
        lines.append(f"  int32 f{i:03d} = {i};")
    if added:
        lines.append("  int32 added_field = 200;")
    lines.append("}")
    return "\n".join(lines) + "\n"


def _op_block(method, path, stubbed=False):
    if stubbed:
        return (f"  {path}:\n    {method}:\n      deprecated: true\n"
                f"      x-tanpopo-lifecycle: RETIRED_PRE_STANDARD_410_GONE\n"
                f"      responses:\n        '200': {{description: ok}}\n"
                f"        '410': {{description: gone}}\n")
    return (f"  {path}:\n    {method}:\n      operationId: syntheticOp\n"
            f"      responses:\n        '200': {{description: ok}}\n")


def admin_yaml(cookie="__Host-tanpopo_admin_session", extra=False):
    text = ("openapi: 3.1.0\ninfo: {title: Admin, version: 1.0.0}\npaths:\n"
            + _op_block("get", "/rc9/ping"))
    if extra:
        text += _op_block("get", "/target/extra")
    text += ("components:\n  securitySchemes:\n    AdminSessionCookie:\n"
             "      type: apiKey\n      in: cookie\n"
             f"      name: {cookie}\n")
    return text


def dataplane_yaml(stubbed=False, extra=False, drop_wellknown=False):
    text = "openapi: 3.1.0\ninfo: {title: Dataplane, version: 1.0.0}\npaths:\n"
    text += _op_block("get", "/rc9/ping")
    for method, path in A2A_OPS:
        if drop_wellknown and path == "/.well-known/agent.json":
            continue
        text += _op_block(method, path, stubbed=stubbed)
    if extra:
        text += _op_block("get", "/target/extra")
    return text


CI_YML = """name: CI
jobs:
  stage0-contract-floor-supply-chain:
    name: Stage 0 \u2014 Contract, Floor Guard, Astryx & License Gate
    runs-on: ubuntu-24.04
    steps:
      - uses: actions/checkout@v4
  stage1-pure-go:
    name: Stage 1 \u2014 Pure-Go Build & Small Tests (${{ matrix.os }})
    runs-on: ubuntu-24.04
    steps:
      - run: echo vault coverage must be >= 90.0 threshold check "< 90.0"
      - run: echo storage coverage threshold check "< 85.0"
  stage2-dual-db-postgres:
    name: Stage 2 \u2014 Dual-DB PostgreSQL 16+ & CT-32 Parity
    runs-on: ubuntu-24.04
    timeout-minutes: 20
    services:
      postgres:
        image: postgres:16-alpine
      postgres-teep04:
        image: postgres:16-alpine
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - run: |
          python3 scripts/validation/verify_historical_checkpoints.py --require-git
          python3 docs/teep/04-specifications/validation/check_teep04_consistency.py --self-test
          python3 docs/teep/04-specifications/validation/consistency_e2e_tests.py
          python3 docs/planning/teep-05/validation/validate_teep05.py --require-git
          python3 -m unittest docs/planning/teep-05/validation/test_validate_teep05.py
          python3 scripts/validation/validate_active_implementation.py --require-git
          python3 -m unittest scripts/validation/test_validate_active_implementation.py scripts/validation/test_verify_historical_checkpoints.py
          echo PYTHONDONTWRITEBYTECODE=1
"""
RELEASE_YML = """name: Release Artifact Dry Run
jobs:
  release-dry-run:
    name: Cross-platform, OCI, SBOM & signing dry run
    runs-on: ubuntu-24.04
    steps:
      - run: echo dry-run
"""
AGENTS_TEXT = "\n".join([
    "# Fixture agents",
    "<!-- TANPOPO-CONSOLE:START -->",
    "<!-- TANPOPO-HANDOFF:START -->",
    "<!-- ASTRYX:START -->",
    'git config --local user.name "Nguyễn Công Ben"',
    'git config --local user.email "nben940665@gmail.com"',
    "TEEP-04 \u2014 SPECIFICATION REVIEW GATE",
    "DEC-104 DEC-105 recorded.",
    "",
])


def build_pristine(root: Path) -> str:
    subprocess.run(["git", "init", "-q", "-b", "main", str(root)], check=True,
                   capture_output=True, timeout=60, env=ENV)
    write(root / ".gitignore", "node_modules/\n__pycache__/\n")
    write(root / "AGENTS.md", AGENTS_TEXT)
    src_units = REAL_ROOT / "docs/planning/teep-05/units"
    dst_units = root / "docs/planning/teep-05/units"
    dst_units.mkdir(parents=True, exist_ok=True)
    for p in sorted(src_units.glob("TP-IMP-*.md")):
        shutil.copyfile(p, dst_units / p.name)
    for rel in ("docs/planning/teep-05/data/assurance-obligation-closure-plan.json",
                "docs/teep/04-specifications/data/residual-risks-and-assurance-ledger.json",
                "docs/teep/03-architecture/data/milestone-dependency-architecture.json"):
        dest = root / rel
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(REAL_ROOT / rel, dest)
    write(root / "docs/teep/04-specifications/contracts/proto/runtime_v1_1_target.proto",
          proto_text(added=True))
    write(root / "proto/tanpopo/extension/v1/runtime.proto", proto_text())
    write(root / "openapi/admin-v1.yaml", admin_yaml())
    write(root / "openapi/dataplane-v1.yaml", dataplane_yaml())
    write(root / "docs/teep/04-specifications/contracts/openapi/admin-v1-target.yaml",
          admin_yaml(extra=True))
    write(root / "docs/teep/04-specifications/contracts/openapi/dataplane-v1-target.yaml",
          dataplane_yaml(stubbed=True, extra=True))
    write(root / "db/migrations/sqlite/0001_foundation.sql", "-- baseline 0001\n")
    write(root / "db/migrations/sqlite/0002_extra.sql", "-- baseline 0002\n")
    write(root / "db/migrations/postgres/0001_full.sql", "-- baseline pg 0001\n")
    write(root / ".github/workflows/ci.yml", CI_YML)
    write(root / ".github/workflows/release-dry-run.yml", RELEASE_YML)
    write(root / "web/console/package.json", json.dumps({
        "dependencies": {"@astryxdesign/core": "0.0.0",
                         "@astryxdesign/theme-neutral": "0.0.0"},
        "devDependencies": {"@astryxdesign/cli": "0.0.0"}}) + "\n")
    write(root / "web/console/src/astryx-themes.ts", "// stub themes\n")
    nm = root / "web/console/node_modules"
    nm.mkdir(parents=True, exist_ok=True)
    os.symlink(REAL_ROOT / "web/console/node_modules/yaml", nm / "yaml")
    write(root / "scripts/release/pre_publish_check.go",
          "// GATE-REL-07 BLOCKED_PENDING_HUMAN_SIGN_OFF human_release_approval_required\n")
    write(root / "docs/releases/v1.0.0-readiness-dossier.md", "# dossier stub\n")
    src_exec = REAL_ROOT / "docs/execution/teep-05"
    dst_exec = root / "docs/execution/teep-05"
    dst_exec.mkdir(parents=True, exist_ok=True)
    for p in sorted(src_exec.iterdir()):
        if p.is_file():
            shutil.copyfile(p, dst_exec / p.name)
    _normalize_seed(dst_exec)
    return commit_all(root, "fixture anchor baseline")


def _normalize_seed(exec_dir: Path):
    """Reset copied live ledgers to the pristine PENDING baseline.

    The fixture must stay self-contained at the Section 3 landing
    state (S3-1 initial bundle semantics) regardless of how far the
    real program-state has since advanced (e.g. the S3-4 QUALIFIED
    records reference real-repo SHAs that fixture repos cannot
    resolve, and seeded transitions/reviews break pre-transition
    cases). Live qualification records in the real tree are never
    touched; only the copied fixture seed is normalized. No
    validator assertion depends on this helper - it only restores
    the seed the cases were written against (gate/phase/PR nulls,
    TP-IMP-0048 blocked, zero verified counters, empty review
    history beyond the four DEC checkpoints)."""
    def load(name):
        return json.loads((exec_dir / name).read_text(encoding="utf-8"))

    def save(name, payload):
        (exec_dir / name).write_text(
            json.dumps(payload, indent=2, ensure_ascii=False) + "\n",
            encoding="utf-8", newline="\n")

    ps = load("program-state.json")
    ps["program_phase"] = "SECTION_3_TRANSITION_PENDING_QUALIFICATION"
    ps["lifecycle_transition_gate"] = {
        "status": "PENDING_INDEPENDENT_REVIEW", "transition_sha": None,
        "code_reviewer_review_id": None, "security_auditor_review_id": None,
        "qualified_at_utc": None, "qualified_by": None}
    pr = ps.get("cumulative_integration_pr", {})
    pr.update({"number": None, "url": None, "last_verified_head_sha": None,
               "last_verified_ci_all_6_green": False, "merged": False,
               "auto_merge": False, "base_branch": "main",
               "head_branch": "develop"})
    ps["cumulative_integration_pr"] = pr
    ps["active_writer_grant"] = None
    ps["path_refinements"] = []
    ps["migration_refinements"] = []
    ps["boundaries"] = {
        "visual_identity_locked": False, "gate_rel_07": "BLOCKED",
        "w5b_started": False, "w6_started": False, "tags_count": 0,
        "founder_final_acceptance_granted": False}
    cov = ps.get("verification_coverage", {})
    for field in ("features_unit_verified", "features_integration_verified",
                  "features_wave_gate_qualified", "ac_unit_verified",
                  "ac_integration_verified", "ac_wave_gate_qualified",
                  "ac_w6_enterprise_certified", "ctv_unit_verified",
                  "ctv_integration_verified", "ctv_wave_gate_qualified",
                  "ctv_w6_enterprise_certified"):
        cov[field] = 0
    ps["verification_coverage"] = cov
    for wave, row in (ps.get("waves") or {}).items():
        row["status"] = (
            "OUT_OF_SCOPE_UNSTARTED" if wave in ("W5B", "W6")
            else "AUTHORIZED_AWAITING_TRANSITION_GATE" if wave == "W0"
            else "AUTHORIZED_BLOCKED_ON_WAVE_DEPS")
        row["exit_gate_qualified_sha"] = None
        row["exit_gate_qualified_at_utc"] = None
    save("program-state.json", ps)

    ledger = load("unit-lifecycle-ledger.json")
    for u in ledger.get("units", []):
        n = int(str(u.get("unit_id", "")).split("-")[-1])
        excluded = n >= 108
        u.update({
            "lifecycle_state": ("OUT_OF_SCOPE_UNSTARTED" if excluded
                                else "AUTHORIZED_BLOCKED_ON_DEPS"),
            "authorized_scope": not excluded,
            "authorized_by_dec": None if excluded else "DEC-105",
            "attempt": 0, "multica_issue_key": None, "multica_issue_id": None,
            "starting_checkpoint_sha": None, "implementation_sha": None,
            "qualified_sha": None, "implementer_agent_id": None,
            "writer_grant_id": None, "verification_status": "NOT_STARTED",
            "verification_evidence": [], "independent_review_ids": [],
            "blocker_or_failure": None, "acceptance_authority": None,
            "accepted_by_role": None, "accepted_comment_id": None,
            "founder_final_acceptance": False,
            "w6_production_runtime_certified": False,
        })
    save("unit-lifecycle-ledger.json", ledger)

    assurance = load("assurance-disposition-ledger.json")
    for o in assurance.get("obligations", []):
        o["active_status"] = o.get("preserved_teep04_status")
        o["closed_in_w0_w5"] = False
        o["evidence_records"] = []
    assurance["premature_closures"] = 0
    save("assurance-disposition-ledger.json", assurance)

    rl = load("review-and-checkpoint-ledger.json")
    keep = {"CKPT-DEC-099", "CKPT-DEC-102", "CKPT-DEC-104-PLAN",
            "CKPT-DEC-104-MERGE"}
    rl["historical_checkpoints"] = [
        c for c in rl.get("historical_checkpoints", [])
        if isinstance(c, dict) and c.get("checkpoint_id") in keep]
    rl["transitions"] = []
    rl["reviews"] = []
    rl["findings"] = []
    rl["wave_gates"] = []
    rl["validator_amendments"] = []
    save("review-and-checkpoint-ledger.json", rl)


def _fm_counts() -> dict:
    counts = {}
    for p in sorted((REAL_ROOT / "docs/planning/teep-05/units").glob("TP-IMP-*.md")):
        fm = validator.parse_frontmatter(p.read_text(encoding="utf-8"))
        counts[p.stem] = {
            "features": len(fm.get("features", [])), "ac_ids": len(fm.get("ac_ids", [])),
            "ctv_ids": len(fm.get("ctv_ids", [])),
            "dependencies": list(fm.get("dependencies", [])),
            "review_tier": fm.get("review_tier"),
        }
    return counts


FM_COUNTS = _fm_counts()
COMPLETED_PLUS = validator.COMPLETED_PLUS_STATES
AUTH_WAVES = validator.AUTHORIZED_WAVES


def _load(root: Path, name: str):
    return json.loads((root / "docs/execution/teep-05" / name).read_text(encoding="utf-8"))


def _save(root: Path, name: str, payload):
    p = root / "docs/execution/teep-05" / name
    p.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n",
                 encoding="utf-8", newline="\n")


def _recompute(root: Path):
    """Mirror validator counter/wave rules over current ledger contents."""
    ps = _load(root, "program-state.json")
    units = {u["unit_id"]: u for u in _load(root, "unit-lifecycle-ledger.json")["units"]}
    cov = ps["verification_coverage"]
    auth = [u for u in FM_COUNTS if validator.wave_of(u) in AUTH_WAVES]
    def total(ids, key):
        return sum(FM_COUNTS[u][key] for u in ids)
    def state_sum(states, key, waves=None):
        return sum(FM_COUNTS[u][key] for u, row in units.items()
                   if row.get("lifecycle_state") in states
                   and (waves is None or validator.wave_of(u) in waves))
    cov["authorized_features_total"] = total(auth, "features")
    cov["authorized_ac_total"] = total(auth, "ac_ids")
    cov["authorized_ctv_implementing_total"] = total(auth, "ctv_ids")
    cov["features_unit_verified"] = state_sum(COMPLETED_PLUS, "features")
    cov["features_integration_verified"] = state_sum(
        {"TECHNICALLY_ACCEPTED_DELEGATED"}, "features")
    cov["ac_unit_verified"] = state_sum(COMPLETED_PLUS, "ac_ids")
    cov["ac_integration_verified"] = state_sum(
        {"TECHNICALLY_ACCEPTED_DELEGATED"}, "ac_ids")
    cov["ctv_unit_verified"] = state_sum(COMPLETED_PLUS, "ctv_ids", AUTH_WAVES)
    cov["ctv_integration_verified"] = state_sum(
        {"TECHNICALLY_ACCEPTED_DELEGATED"}, "ctv_ids", AUTH_WAVES)
    for suffix, key in (("features", "features"), ("ac", "ac_ids"), ("ctv", "ctv_ids")):
        total_q = 0
        for wave in AUTH_WAVES:
            gate = units.get(validator.WAVE_EXIT_GATES[wave], {})
            if gate.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
                total_q += total([u for u in auth if validator.wave_of(u) == wave], key)
        cov[f"{suffix}_wave_gate_qualified"] = total_q
    milestone = json.loads((root / "docs/teep/03-architecture/data/"
                            "milestone-dependency-architecture.json").read_text(encoding="utf-8"))
    ms = {w["wave_id"]: w for w in milestone["waves"]}
    qualified = (ps.get("lifecycle_transition_gate") or {}).get("status") == "QUALIFIED"
    def accepted(uid):
        return units.get(uid, {}).get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED"
    for wave, row in ps["waves"].items():
        if wave not in AUTH_WAVES:
            row["status"] = "OUT_OF_SCOPE_UNSTARTED"
            continue
        if accepted(validator.WAVE_EXIT_GATES[wave]):
            row["status"] = "EXIT_GATE_ACCEPTED"
            row["exit_gate_qualified_sha"] = units[validator.WAVE_EXIT_GATES[wave]]["qualified_sha"]
        elif not qualified:
            row["status"] = ("AUTHORIZED_AWAITING_TRANSITION_GATE" if wave == "W0"
                             else "AUTHORIZED_BLOCKED_ON_WAVE_DEPS")
        elif all(accepted(validator.WAVE_EXIT_GATES[d]) for d in ms[wave]["depends_on"]):
            row["status"] = "AUTHORIZED_READY"
        else:
            row["status"] = "AUTHORIZED_BLOCKED_ON_WAVE_DEPS"
    _save(root, "program-state.json", ps)
    return ps, units


def _append_transition(root: Path, uid: str, frm: str, to: str, sha: str):
    rl = _load(root, "review-and-checkpoint-ledger.json")
    rl.setdefault("transitions", []).append(
        {"unit_id": uid, "from_state": frm, "to_state": to, "commit_sha": sha})
    _save(root, "review-and-checkpoint-ledger.json", rl)


def _promote_ready(root: Path, starting_sha: str):
    """Promote every blocked unit whose in-program deps are all accepted."""
    ledger = _load(root, "unit-lifecycle-ledger.json")
    units = {u["unit_id"]: u for u in ledger["units"]}
    def accepted(uid):
        return units.get(uid, {}).get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED"
    changed = False
    for uid in sorted(units):
        row = units[uid]
        if row.get("lifecycle_state") != "AUTHORIZED_BLOCKED_ON_DEPS":
            continue
        deps = [d for d in FM_COUNTS[uid]["dependencies"] if d != "TP-IMP-0046"]
        if deps and all(accepted(d) for d in deps):
            row["lifecycle_state"] = "READY_FOR_EXECUTION"
            row["starting_checkpoint_sha"] = starting_sha
            changed = True
            _append_transition(root, uid, "AUTHORIZED_BLOCKED_ON_DEPS",
                               "READY_FOR_EXECUTION", starting_sha)
    if changed:
        _save(root, "unit-lifecycle-ledger.json", ledger)
    return changed


def qualify_transition(root: Path, extra_q_paths=()):
    """T (transition candidate) -> Q (metadata-only qualification)."""
    write(root / "docs/README.md", "# fixture docs\n")
    transition_sha = commit_all(root, "chore: transition candidate (docs touch)")
    ps = _load(root, "program-state.json")
    ps["program_phase"] = "ACTIVE_IMPLEMENTATION_W0_W5"
    ps["lifecycle_transition_gate"] = {
        "status": "QUALIFIED", "transition_sha": transition_sha,
        "code_reviewer_review_id": "REV-S3-CR", "security_auditor_review_id": "REV-S3-SA",
        "qualified_at_utc": "2026-12-13T12:00:00Z", "qualified_by": "Tech Lead"}
    _save(root, "program-state.json", ps)
    ledger = _load(root, "unit-lifecycle-ledger.json")
    u48 = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
    u48["lifecycle_state"] = "READY_FOR_EXECUTION"
    u48["starting_checkpoint_sha"] = transition_sha
    _save(root, "unit-lifecycle-ledger.json", ledger)
    _append_transition(root, "TP-IMP-0048", "AUTHORIZED_BLOCKED_ON_DEPS",
                       "READY_FOR_EXECUTION", transition_sha)
    for rel in extra_q_paths:
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(p.read_text(encoding="utf-8") + "// tamper\n"
                     if p.is_file() else "// stub\n", encoding="utf-8", newline="\n")
    _recompute(root)
    q = commit_all(root, "chore(execution): record lifecycle transition qualification")
    return transition_sha, q


def _review_record(rid, uid, role, uuid, sha, verdict="APPROVE", **overrides):
    rec = {
        "review_id": rid, "unit_id": uid, "reviewer_role": role,
        "reviewer_agent_id": uuid, "verdict": verdict, "reviewed_sha": sha,
        "review_channel": "MULTICA_SPECIALIST_ISSUE",
        "multica_issue_key": "PAND-84", "multica_comment_id": f"comment-{rid}",
        "verdict_sha256": hashlib.sha256(f"{verdict} {uid} {role} {sha}".encode()).hexdigest(),
        "read_only_attestation": True, "blocking_findings_remaining": 0,
    }
    rec.update(overrides)
    return rec


def accept_chain(root: Path, targets, extra_impl=None, review_mutator=None):
    """Accept targets + in-program ancestors in numeric order.

    Per unit: implementation commit touching only docs/execution
    (plus payload hooks), then a standalone metadata acceptance
    commit. Returns {uid: impl_sha}."""
    extra_impl = extra_impl or {}
    needed = set()

    def visit(uid):
        if uid in needed or uid == "TP-IMP-0046":
            return
        needed.add(uid)
        for d in FM_COUNTS[uid]["dependencies"]:
            visit(d)
    for t in targets:
        visit(t)
    impl_shas = {}
    implementer = SE_UUID
    for uid in sorted(needed, key=lambda u: int(u.split("-")[-1])):
        ledger = _load(root, "unit-lifecycle-ledger.json")
        row = next(u for u in ledger["units"] if u["unit_id"] == uid)
        if row.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
            impl_shas[uid] = row["qualified_sha"]
            continue
        if row.get("lifecycle_state") != "READY_FOR_EXECUTION":
            raise AssertionError(f"{uid} not READY before implementation: {row.get('lifecycle_state')}")
        readme = root / "docs/execution/teep-05/README.md"
        readme.write_text(readme.read_text(encoding="utf-8") + f"impl {uid}\n",
                          encoding="utf-8", newline="\n")
        if uid == "TP-IMP-0048":
            write(root / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        if uid == "TP-IMP-0059":
            write(root / "openapi/admin-v1.yaml", admin_yaml(cookie="__Host-tanpopo_session"))
        if uid == "TP-IMP-0097":
            write(root / "openapi/dataplane-v1.yaml", dataplane_yaml(stubbed=True))
            write(root / "db/migrations/sqlite/0036_a2a_lf_v1_state_contract.sql", "-- contraction\n")
            write(root / "db/migrations/postgres/0016_a2a_lf_v1_state_contract.sql", "-- contraction\n")
        for rel in extra_impl.get(uid, []):
            p = root / rel
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text((p.read_text(encoding="utf-8") if p.is_file() else "")
                         + f"// impl-extra {uid}\n", encoding="utf-8", newline="\n")
        impl_sha = commit_all(root, f"feat: implement {uid} (fixture)")
        impl_shas[uid] = impl_sha
        # standalone metadata acceptance commit
        ledger = _load(root, "unit-lifecycle-ledger.json")
        row = next(u for u in ledger["units"] if u["unit_id"] == uid)
        tier = FM_COUNTS[uid]["review_tier"]
        roles = validator.TIER_ROLES[tier]
        rl = _load(root, "review-and-checkpoint-ledger.json")
        review_ids = []
        for role in roles:
            uuid = CR_UUID if role == "Code Reviewer" else SA_UUID
            rid = f"REV-{uid}-{role.split()[0]}"
            rec = _review_record(rid, uid, role, uuid, impl_sha)
            if review_mutator:
                rec = review_mutator(uid, rec) or rec
            rl.setdefault("reviews", []).append(rec)
            review_ids.append(rid)
        _save(root, "review-and-checkpoint-ledger.json", rl)
        row.update({
            "lifecycle_state": "TECHNICALLY_ACCEPTED_DELEGATED",
            "implementation_sha": impl_sha, "qualified_sha": impl_sha,
            "implementer_agent_id": row.get("implementer_agent_id") or implementer,
            "attempt": max(1, row.get("attempt") or 0),
            "acceptance_authority": "DELEGATED_ENGINEERING_TEAM_DEC_105",
            "accepted_by_role": "Tech Lead",
            "accepted_comment_id": f"comment-accept-{uid}",
            "independent_review_ids": review_ids,
            "verification_status": "PASS",
        })
        if uid in extra_impl.get("__refine__", {}):
            ps0 = _load(root, "program-state.json")
            ps0.setdefault("path_refinements", []).append(extra_impl["__refine__"][uid])
            _save(root, "program-state.json", ps0)
        _save(root, "unit-lifecycle-ledger.json", ledger)
        for frm, to in (("READY_FOR_EXECUTION", "IMPLEMENTATION_IN_PROGRESS"),
                        ("IMPLEMENTATION_IN_PROGRESS", "IMPLEMENTATION_COMPLETED"),
                        ("IMPLEMENTATION_COMPLETED", "VERIFICATION_PENDING"),
                        ("VERIFICATION_PENDING", "INDEPENDENT_REVIEW_PENDING"),
                        ("INDEPENDENT_REVIEW_PENDING", "TECHNICALLY_ACCEPTED_DELEGATED")):
            _append_transition(root, uid, frm, to, impl_sha)
        _promote_ready(root, impl_sha)
        _recompute(root)
        commit_all(root, f"chore(execution): record delegated acceptance for {uid}")
    return impl_shas


@unittest.skipUnless(shutil.which("git") and shutil.which("node"),
                     "git and node are required for the synthetic lifecycle fixture")
class TestActiveImplementation(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls._tmp = tempfile.TemporaryDirectory()
        cls.pristine = Path(cls._tmp.name) / "pristine"
        cls.pristine.mkdir()
        cls.anchor = build_pristine(cls.pristine)

    @classmethod
    def tearDownClass(cls):
        cls._tmp.cleanup()

    def setUp(self):
        self._patched = []
        for name in ("ANCHOR_032E", "ANCHOR_784A", "ANCHOR_6D13", "ANCHOR_57B2"):
            self._patched.append((name, getattr(validator, name)))
            setattr(validator, name, self.anchor)
        self.addCleanup(self._restore)
        self._case_tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._case_tmp.cleanup)
        self.root = Path(self._case_tmp.name) / "repo"
        shutil.copytree(self.pristine, self.root, symlinks=True)

    def _restore(self):
        for name, value in self._patched:
            setattr(validator, name, value)

    def _codes(self, root=None):
        findings, _notes = validator.validate(root or self.root, "require")
        return {f.code for f in findings}, findings

    def _assert_code(self, expected, root=None):
        codes, findings = self._codes(root)
        self.assertIn(expected, codes, [f.line() for f in findings])

    def _ledger_edit(self, fn, message="chore(execution): fixture ledger edit"):
        fn()
        return commit_all(self.root, message)

    def _unit_row(self, uid):
        ledger = _load(self.root, "unit-lifecycle-ledger.json")
        return next(u for u in ledger["units"] if u["unit_id"] == uid)

    # ---- P-ACT-01
    def test_p_act_01_prequalification_allowlist_state_green(self):
        write(self.root / "docs/README.md", "# fixture docs\n")
        commit_all(self.root, "docs: allowlisted navigation touch")
        codes, findings = self._codes()
        self.assertEqual([], [f.line() for f in findings])
        self.assertEqual(set(), codes)

    # ---- P-ACT-02
    def test_p_act_02_qualified_transition_and_first_acceptance_green(self):
        qualify_transition(self.root)
        shas = accept_chain(self.root, ["TP-IMP-0048"])
        self.assertIn("TP-IMP-0048", shas)
        self.assertEqual("READY_FOR_EXECUTION",
                         self._unit_row("TP-IMP-0049")["lifecycle_state"])
        codes, findings = self._codes()
        self.assertEqual([], [f.line() for f in findings])

    def _synthetic_pr_merge(self, branch="pr-branch"):
        """Merge `branch` (already checked out history) into main with a
        GitHub-style synthetic merge commit; returns the branch tip SHA.
        HEAD^1 is the base (main), HEAD^2 is the branch tip."""
        branch_sha = head_sha(self.root)
        git(self.root, "checkout", "-q", "main")
        main_sha = head_sha(self.root)
        git(self.root, "merge", "-q", "--no-ff", branch,
            "-m", f"Merge {branch_sha} into {main_sha}",
            name="GitHub", email="noreply@github.com")
        return branch_sha

    def _pr_mode_validate(self):
        """Validate under GITHUB_EVENT_NAME=pull_request; returns
        (effective_tip_sha, findings) without leaking the env var."""
        old = os.environ.get("GITHUB_EVENT_NAME")
        os.environ["GITHUB_EVENT_NAME"] = "pull_request"
        try:
            tip = validator.effective_tip_sha(self.root)
            findings, _notes = validator.validate(self.root, "require")
            return tip, findings
        finally:
            if old is None:
                os.environ.pop("GITHUB_EVENT_NAME", None)
            else:
                os.environ["GITHUB_EVENT_NAME"] = old

    # ---- P-ACT-03 (strengthened S3-3B F1: tip==branch_sha + QUALIFIED
    # simulated entirely on the PR branch, merged into a base that does
    # not contain transition_sha, so a HEAD^1 tip fails zero-drift)
    def test_p_act_03_cookie_a2a_contraction_and_synthetic_pr_merge_green(self):
        git(self.root, "checkout", "-q", "-b", "pr-branch")
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0059", "TP-IMP-0097"])
        branch_sha = self._synthetic_pr_merge("pr-branch")
        tip, findings = self._pr_mode_validate()
        self.assertEqual(branch_sha, tip)
        self.assertEqual([], [f.line() for f in findings])

    # ---- P-ACT-04
    def test_p_act_04_untracked_multica_sidecars_tolerated(self):
        write(self.root / ".multica/sidecar.json", "{}\n")
        write(self.root / "reply.md", "draft\n")
        agents = self.root / "AGENTS.md"
        agents.write_text(agents.read_text(encoding="utf-8")
                          + "\n<!-- BEGIN " + "MULTICA" + "-RUNTIME -->\njunk\n"
                            "<!-- END " + "MULTICA" + "-RUNTIME -->\n",
                          encoding="utf-8", newline="\n")
        codes, findings = self._codes()
        self.assertEqual([], [f.line() for f in findings])

    # ---- N-ACT-01
    def test_n_act_01_pretransition_production_edit_freezes(self):
        write(self.root / "go.mod", "module example.com/fixture\n")
        commit_all(self.root, "feat: premature production edit")
        self._assert_code("PRE-TRANSITION-FREEZE")

    # ---- N-ACT-02
    def test_n_act_02_qualification_hijack_fails_drift_and_lock(self):
        qualify_transition(
            self.root,
            extra_q_paths=["scripts/validation/validate_active_implementation.py"])
        codes, findings = self._codes()
        self.assertIn("ZERO-CODE-DRIFT", codes, [f.line() for f in findings])
        self.assertIn("VALIDATOR-LOCK", codes, [f.line() for f in findings])

    # ---- N-ACT-03
    def test_n_act_03_post_review_tampering_and_bundling_fail(self):
        # (a) tamper commit between implementation and acceptance
        qualify_transition(self.root)
        write(self.root / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        v1 = commit_all(self.root, "feat: implement TP-IMP-0048 (fixture)")
        write(self.root / "internal/security/tamper.go", "package security\n")
        commit_all(self.root, "feat: unreviewed tamper")
        self._accept_0048_at(v1)
        self._assert_code("ZERO-CODE-DRIFT")
        # (b) bundled acceptance (code + acceptance in one commit)
        root2 = self._fresh_copy()
        qualify_transition(root2)
        write(root2 / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        v1b = commit_all(root2, "feat: implement TP-IMP-0048 (fixture)")
        write(root2 / "internal/security/tamper.go", "package security\n")
        self._accept_0048_at(v1b, root=root2, commit=False)
        commit_all(root2, "feat: bundled implementation + acceptance")
        self._assert_code("ZERO-CODE-DRIFT", root=root2)

    def _fresh_copy(self):
        dest = Path(self._case_tmp.name) / f"copy-{len(list(Path(self._case_tmp.name).glob('copy-*'))) + 1}"
        shutil.copytree(self.pristine, dest, symlinks=True)
        return dest

    def _accept_0048_at(self, impl_sha, root=None, commit=True):
        root = root or self.root
        ledger = _load(root, "unit-lifecycle-ledger.json")
        row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
        rl = _load(root, "review-and-checkpoint-ledger.json")
        review_ids = []
        for role, uuid in (("Code Reviewer", CR_UUID), ("Security Auditor", SA_UUID)):
            rid = f"REV-TP-IMP-0048-{role.split()[0]}"
            rl.setdefault("reviews", []).append(
                _review_record(rid, "TP-IMP-0048", role, uuid, impl_sha))
            review_ids.append(rid)
        _save(root, "review-and-checkpoint-ledger.json", rl)
        row.update({
            "lifecycle_state": "TECHNICALLY_ACCEPTED_DELEGATED",
            "implementation_sha": impl_sha, "qualified_sha": impl_sha,
            "implementer_agent_id": PR_UUID, "attempt": 1,
            "acceptance_authority": "DELEGATED_ENGINEERING_TEAM_DEC_105",
            "accepted_by_role": "Tech Lead", "accepted_comment_id": "comment-x",
            "independent_review_ids": review_ids, "verification_status": "PASS",
        })
        _save(root, "unit-lifecycle-ledger.json", ledger)
        _recompute(root)
        if commit:
            commit_all(root, "chore(execution): record delegated acceptance for TP-IMP-0048")

    # ---- N-ACT-04
    def test_n_act_04_stale_partial_review_fails_binding(self):
        qualify_transition(self.root)
        write(self.root / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        v1 = commit_all(self.root, "feat: implement TP-IMP-0048 v1 (fixture)")
        readme = self.root / "docs/execution/teep-05/README.md"
        readme.write_text(readme.read_text(encoding="utf-8") + "remediation\n",
                          encoding="utf-8", newline="\n")
        v2 = commit_all(self.root, "fix: remediate TP-IMP-0048 (fixture)")
        ledger = _load(self.root, "unit-lifecycle-ledger.json")
        row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
        rl = _load(self.root, "review-and-checkpoint-ledger.json")
        rl.setdefault("reviews", []).extend([
            _review_record("REV-48-CR-v1", "TP-IMP-0048", "Code Reviewer", CR_UUID, v1),
            _review_record("REV-48-SA-v1", "TP-IMP-0048", "Security Auditor", SA_UUID, v1,
                           verdict="REQUEST_CHANGES"),
            _review_record("REV-48-SA-v2", "TP-IMP-0048", "Security Auditor", SA_UUID, v2),
        ])
        rl.setdefault("findings", []).append({
            "finding_id": "FIND-48-1", "unit_id": "TP-IMP-0048", "severity": "BLOCKING",
            "status": "RESOLVED", "found_at_sha": v1, "remediation_sha": v2})
        _save(self.root, "review-and-checkpoint-ledger.json", rl)
        row.update({
            "lifecycle_state": "TECHNICALLY_ACCEPTED_DELEGATED",
            "implementation_sha": v2, "qualified_sha": v2,
            "implementer_agent_id": PR_UUID, "attempt": 2,
            "acceptance_authority": "DELEGATED_ENGINEERING_TEAM_DEC_105",
            "accepted_by_role": "Tech Lead", "accepted_comment_id": "comment-x",
            "independent_review_ids": ["REV-48-CR-v1", "REV-48-SA-v2"],
            "verification_status": "PASS",
        })
        _save(self.root, "unit-lifecycle-ledger.json", ledger)
        _recompute(self.root)
        commit_all(self.root, "chore(execution): record delegated acceptance for TP-IMP-0048")
        self._assert_code("REVIEW-SHA-BINDING")

    # ---- N-ACT-05
    def test_n_act_05_review_independence_violations_fail(self):
        variants = [
            lambda rec: rec.update(
                {"reviewer_agent_id": "00000000-0000-0000-0000-000000000000"}) or rec,
            lambda rec: rec.update({"review_channel": "NATIVE_SUBAGENT"}) or rec,
        ]
        for mut in variants:
            root = self._fresh_copy()
            qualify_transition(root)
            accept_chain(root, ["TP-IMP-0048"],
                         review_mutator=lambda uid, rec, m=mut: m(rec) if uid == "TP-IMP-0048" else rec)
            self._assert_code("REVIEW-INDEPENDENCE", root=root)
        # self-review: implementer == Code Reviewer
        root3 = self._fresh_copy()
        qualify_transition(root3)
        accept_chain(root3, ["TP-IMP-0048"])
        ledger = _load(root3, "unit-lifecycle-ledger.json")
        row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
        row["implementer_agent_id"] = CR_UUID
        _save(root3, "unit-lifecycle-ledger.json", ledger)
        commit_all(root3, "chore(execution): fixture implementer rewrite")
        self._assert_code("REVIEW-INDEPENDENCE", root=root3)

    # ---- N-ACT-06
    def test_n_act_06_two_units_in_flight_fails_single_writer(self):
        def edit():
            ledger = _load(self.root, "unit-lifecycle-ledger.json")
            u48 = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
            u48.update({"lifecycle_state": "IMPLEMENTATION_IN_PROGRESS",
                        "starting_checkpoint_sha": self.anchor,
                        "implementer_agent_id": SE_UUID, "writer_grant_id": "grant-48",
                        "attempt": 1})
            u49 = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0049")
            u49.update({"lifecycle_state": "INDEPENDENT_REVIEW_PENDING",
                        "starting_checkpoint_sha": self.anchor,
                        "implementation_sha": self.anchor,
                        "implementer_agent_id": SE_UUID, "attempt": 1})
            _save(self.root, "unit-lifecycle-ledger.json", ledger)
            ps = _load(self.root, "program-state.json")
            ps["active_writer_grant"] = {"unit_id": "TP-IMP-0048",
                                         "writer_agent_id": SE_UUID,
                                         "grant_id": "grant-48"}
            _save(self.root, "program-state.json", ps)
        self._ledger_edit(edit)
        self._assert_code("SINGLE-WRITER")

    # ---- N-ACT-07
    def test_n_act_07_dependency_skip_and_scope_escape_fail(self):
        def edit_ready():
            ledger = _load(self.root, "unit-lifecycle-ledger.json")
            row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0059")
            row["lifecycle_state"] = "READY_FOR_EXECUTION"
            _save(self.root, "unit-lifecycle-ledger.json", ledger)
        self._ledger_edit(edit_ready)
        self._assert_code("DAG-PROGRESSION")
        root2 = self._fresh_copy()

        def edit_scope():
            ledger = _load(root2, "unit-lifecycle-ledger.json")
            row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0108")
            row["lifecycle_state"] = "READY_FOR_EXECUTION"
            _save(root2, "unit-lifecycle-ledger.json", ledger)
        edit_scope()
        commit_all(root2, "chore(execution): fixture scope escape")
        self._assert_code("SCOPE-EXCLUSION", root=root2)

    # ---- N-ACT-08
    def test_n_act_08_epistemic_and_assurance_cap_violations_fail(self):
        def founder():
            ledger = _load(self.root, "unit-lifecycle-ledger.json")
            row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
            row["lifecycle_state"] = "FOUNDER_ACCEPTED"
            _save(self.root, "unit-lifecycle-ledger.json", ledger)
        self._ledger_edit(founder)
        self._assert_code("EPISTEMIC-INTEGRITY")
        root2 = self._fresh_copy()

        def w6count():
            ps = _load(root2, "program-state.json")
            ps["verification_coverage"]["ac_w6_enterprise_certified"] = 3
            _save(root2, "program-state.json", ps)
        w6count()
        commit_all(root2, "chore(execution): fixture w6 counter drift")
        self._assert_code("EPISTEMIC-INTEGRITY", root=root2)
        root3 = self._fresh_copy()

        def rr001():
            doc = _load(root3, "assurance-disposition-ledger.json")
            row = next(o for o in doc["obligations"] if o["obligation_id"] == "RR-001")
            row["active_status"] = "IMPLEMENTED_AND_WAVE_VERIFIED_PENDING_W5B_W6_CERTIFICATION"
            _save(root3, "assurance-disposition-ledger.json", doc)
        rr001()
        commit_all(root3, "chore(execution): fixture RR-001 unblock attempt")
        self._assert_code("ASSURANCE-CAP", root=root3)
        root4 = self._fresh_copy()

        def premature():
            doc = _load(root4, "assurance-disposition-ledger.json")
            row = next(o for o in doc["obligations"] if o["obligation_id"] == "COND-PO-02")
            row["closed_in_w0_w5"] = True
            _save(root4, "assurance-disposition-ledger.json", doc)
        premature()
        commit_all(root4, "chore(execution): fixture premature closure")
        self._assert_code("ASSURANCE-CAP", root=root4)

    # ---- N-ACT-09
    def test_n_act_09_w5b_boundary_breaches_fail(self):
        write(self.root / "schemas/tds-semantic-tokens-v2-locked.schema.json", "{}\n")
        self._assert_code("W5B-BOUNDARY")
        root2 = self._fresh_copy()
        (root2 / "web/console/src/astryx-themes.ts").unlink()
        self._assert_code("W5B-BOUNDARY", root=root2)
        root3 = self._fresh_copy()
        pkg = json.loads((root3 / "web/console/package.json").read_text(encoding="utf-8"))
        del pkg["devDependencies"]["@astryxdesign/cli"]
        write(root3 / "web/console/package.json", json.dumps(pkg) + "\n")
        self._assert_code("W5B-BOUNDARY", root=root3)
        root4 = self._fresh_copy()
        write(root4 / "web/console/src/ui/tokens/tds-tokens.contract.json",
              json.dumps({"visual_identity_locked": True,
                          "tokens": {"x": {"locked_visual_value": "#fff"}}}) + "\n")
        self._assert_code("W5B-BOUNDARY", root=root4)

    # ---- N-ACT-10
    def test_n_act_10_contract_breaks_fail(self):
        proto = self.root / "proto/tanpopo/extension/v1/runtime.proto"
        proto.write_text(proto.read_text(encoding="utf-8").replace(
            "  rpc EvaluateGuardrail(EvaluateGuardrailRequest) returns (EvaluateGuardrailResponse);\n", ""),
            encoding="utf-8", newline="\n")
        self._assert_code("CONTRACT-COMPAT")
        root2 = self._fresh_copy()
        p2 = root2 / "proto/tanpopo/extension/v1/runtime.proto"
        p2.write_text(p2.read_text(encoding="utf-8").replace("int32 f001 = 1;", "int32 f001 = 999;"),
                      encoding="utf-8", newline="\n")
        self._assert_code("CONTRACT-COMPAT", root=root2)
        root3 = self._fresh_copy()
        write(root3 / "openapi/dataplane-v1.yaml", dataplane_yaml(drop_wellknown=True))
        self._assert_code("CONTRACT-COMPAT", root=root3)
        root4 = self._fresh_copy()
        write(root4 / "openapi/admin-v1.yaml", admin_yaml(cookie="__Host-tanpopo_session"))
        self._assert_code("CONTRACT-COMPAT", root=root4)
        root5 = self._fresh_copy()
        mig = root5 / "db/migrations/sqlite/0001_foundation.sql"
        mig.write_text(mig.read_text(encoding="utf-8") + "-- mutated\n",
                       encoding="utf-8", newline="\n")
        self._assert_code("CONTRACT-COMPAT", root=root5)
        root6 = self._fresh_copy()
        write(root6 / "db/migrations/sqlite/0036_a2a_lf_v1_state_contract.sql", "-- early\n")
        self._assert_code("CONTRACT-COMPAT", root=root6)

    # ---- N-ACT-11
    def test_n_act_11_standard_unit_sensitive_path_fails(self):
        # (a) unattributed sensitive-path edit inside the impl commit
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0062"],
                     extra_impl={"TP-IMP-0062": [".github/workflows/ci.yml"]})
        self._assert_code("PATH-ATTRIBUTION")
        # (b) refined sensitive path without tier escalation
        root2 = self._fresh_copy()
        qualify_transition(root2)
        accept_chain(root2, ["TP-IMP-0062"],
                     extra_impl={
                         "TP-IMP-0062": [".github/workflows/ci.yml"],
                         "__refine__": {"TP-IMP-0062": {
                             "unit_id": "TP-IMP-0062",
                             "paths": [".github/workflows/ci.yml"],
                             "reason": "fixture staged-gate touch",
                             "approved_by": "Tech Lead"}},
                     })
        self._assert_code("TIER-ESCALATION", root=root2)

    # ---- N-ACT-12
    def test_n_act_12_ci_weakening_hygiene_and_identity_fail(self):
        ci = self.root / ".github/workflows/ci.yml"
        ci.write_text(ci.read_text(encoding="utf-8") + "  continue-on-error: true\n",
                      encoding="utf-8", newline="\n")
        self._assert_code("CI-INTEGRITY")
        root2 = self._fresh_copy()
        ci2 = root2 / ".github/workflows/ci.yml"
        ci2.write_text(ci2.read_text(encoding="utf-8").replace("fetch-depth: 0", "fetch-depth: 1"),
                       encoding="utf-8", newline="\n")
        self._assert_code("CI-INTEGRITY", root=root2)
        root3 = self._fresh_copy()
        ci3 = root3 / ".github/workflows/ci.yml"
        ci3.write_text(ci3.read_text(encoding="utf-8").replace(
            "Stage 2 \u2014 Dual-DB PostgreSQL 16+ & CT-32 Parity", "Stage 2 Renamed Check"),
            encoding="utf-8", newline="\n")
        self._assert_code("CI-INTEGRITY", root=root3)
        root4 = self._fresh_copy()
        write(root4 / ".multica/evil.json", "{}\n")
        commit_all(root4, "chore: tracked sidecar")
        self._assert_code("HYGIENE", root=root4)
        root5 = self._fresh_copy()
        git(root5, "tag", "v1.0.0")
        self._assert_code("HYGIENE", root=root5)
        root6 = self._fresh_copy()
        write(root6 / "docs/README.md", "# fixture docs\n")
        commit_all(root6, "docs: wrong identity fixture",
                   name="Wrong Person", email="wrong@example.com")
        self._assert_code("GIT-IDENTITY", root=root6)

    # ---- N-ACT-13 (S3-3B F1 negative: out-of-allowlist PR-branch commit
    # must fail in PR mode; with a HEAD^1 tip the diff is vacuous)
    def test_n_act_13_pr_mode_out_of_allowlist_branch_commit_fails(self):
        git(self.root, "checkout", "-q", "-b", "pr-branch")
        write(self.root / "go.mod", "module example.com/fixture\n")
        commit_all(self.root, "feat: out-of-allowlist branch commit")
        branch_sha = self._synthetic_pr_merge("pr-branch")
        tip, findings = self._pr_mode_validate()
        self.assertEqual(branch_sha, tip)
        codes = {f.code for f in findings}
        self.assertIn("PRE-TRANSITION-FREEZE", codes, [f.line() for f in findings])

    # ---- N-ACT-14 (S3-3B F2 negative: crafted ledger SHA rejected
    # before any git use)
    def test_n_act_14_invalid_ledger_sha_rejected_before_git_use(self):
        canary = self.root / "pwned-canary"
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0048"])
        # (a) git-option-like transition_sha
        ps = _load(self.root, "program-state.json")
        ps["lifecycle_transition_gate"]["transition_sha"] = \
            f"--upload-pack=touch {canary}"
        _save(self.root, "program-state.json", ps)
        commit_all(self.root, "chore(execution): fixture crafted transition sha")
        codes, findings = self._codes()
        self.assertIn("SCHEMA", codes, [f.line() for f in findings])
        self.assertTrue(any("transition_sha" in f.message and "40 lowercase hex" in f.message
                            for f in findings), [f.line() for f in findings])
        self.assertFalse(canary.exists())
        # (b) malformed qualified_sha on an accepted unit
        root2 = self._fresh_copy()
        qualify_transition(root2)
        accept_chain(root2, ["TP-IMP-0048"])
        ledger = _load(root2, "unit-lifecycle-ledger.json")
        row = next(u for u in ledger["units"] if u["unit_id"] == "TP-IMP-0048")
        row["qualified_sha"] = "not-a-40-hex-sha"
        _save(root2, "unit-lifecycle-ledger.json", ledger)
        commit_all(root2, "chore(execution): fixture crafted qualified sha")
        codes, findings = self._codes(root=root2)
        self.assertIn("SCHEMA", codes, [f.line() for f in findings])
        self.assertTrue(any("TP-IMP-0048.qualified_sha" in f.message
                            for f in findings), [f.line() for f in findings])


if __name__ == "__main__":
    unittest.main()
