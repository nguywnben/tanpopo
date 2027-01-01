#!/usr/bin/env python3
"""Synthetic lifecycle tests for validate_active_implementation.py.

DEC-106 v2: builds a minimal full-history git fixture whose single
anchor commit plays all baseline roles (module anchors including
ANCHOR_PRE_DEC106 monkeypatched), with real frozen planning
oracles copied in, generated proto/OpenAPI/CI contracts, and the
sharded v2 execution layout (units/ + reviews/ + assurance/
shards, program-state v2, program-checkpoints). Preserves the
Section 3 matrix (P-ACT-01..04, N-ACT-01..14 with N-ACT-06 updated
to DAG-PROGRESSION) and adds the DEC-106 parallel-slice matrix
(P-DEC106-01..06, N-DEC106-01..12) from design section 6.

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
import uuid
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


def _ops_blocks_grouped(ops):
    """Render ops as path blocks, grouping methods per path.

    Emitting one block per op duplicates the path key when two methods
    share a path (e.g. GET+DELETE /conversations/{threadId}); the
    validator's YAML parser rejects duplicate map keys, so same-path
    methods must live under a single path key.
    """
    grouped = {}
    order = []
    for method, path in ops:
        if path not in grouped:
            grouped[path] = []
            order.append(path)
        grouped[path].append(method)
    out = []
    for path in order:
        out.append(f"  {path}:\n")
        for method in grouped[path]:
            out.append(f"    {method}:\n      operationId: syntheticOp\n"
                       f"      responses:\n        '200': {{description: ok}}\n")
    return "".join(out)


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
on:
  push:
    branches: [main, develop]
  pull_request:
    branches: [main, develop]
concurrency:
  group: ${{ github.workflow }}-${{ github.event_name == 'pull_request' && format('pr-{0}', github.event.pull_request.number) || github.ref }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}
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
          python3 scripts/validation/validate_active_implementation.py --require-git --strict-integration-branch
          python3 -m unittest scripts/validation/test_validate_active_implementation.py scripts/validation/test_verify_historical_checkpoints.py
          echo PYTHONDONTWRITEBYTECODE=1
          go test -timeout 30m -v -race ./tests/integration/...
          go test -count=1 -v -timeout 30m ./tests/perf/
"""
RELEASE_YML = """name: Release Artifact Dry Run
on:
  push:
    branches: [main, develop]
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review]
    branches: [main, develop]
  workflow_dispatch:
concurrency:
  group: ${{ github.workflow }}-${{ github.event_name == 'pull_request' && format('pr-{0}', github.event.pull_request.number) || github.ref }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}
jobs:
  release-dry-run:
    name: Cross-platform, OCI, SBOM & signing dry run
    runs-on: ubuntu-24.04
    steps:
      - uses: actions/checkout@v4
      - run: echo dry-run
      - name: Upload verified artifacts for trusted provenance
        if: github.event_name == 'push' && github.ref == 'refs/heads/main'
        uses: actions/upload-artifact@v4
  attest-trusted:
    name: Attest trusted main artifacts
    if: github.event_name == 'push' && github.ref == 'refs/heads/main'
    runs-on: ubuntu-24.04
    steps:
      - name: Attest packaged artifacts with GitHub OIDC provenance
        uses: actions/attest-build-provenance@v2
"""
AGENTS_TEXT = "\n".join([
    "# Fixture agents",
    "<!-- TANPOPO-CONSOLE:START -->",
    "<!-- TANPOPO-HANDOFF:START -->",
    "<!-- ASTRYX:START -->",
    'git config --local user.name "Nguyễn Công Ben"',
    'git config --local user.email "nben940665@gmail.com"',
    "TEEP-04 \u2014 SPECIFICATION REVIEW GATE",
    "DEC-104 DEC-105 DEC-106 recorded.",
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
    write(root / "scripts/validation/validate_active_implementation.py",
          '# fixture validator\nSANCTIONED = {\n    ("GET", "/base"),\n}\n# tail\n')
    write(root / "internal/admin/http/openapi_contract_test.go",
          "package http\n\n// base ops\nconst expectedRoutes = 265\nfunc f() {}\n")
    write(root / "internal/webui/dist/index.html", "base index\n")
    write(root / "internal/webui/dist/assets/chunk-shared.js", "base shared\n")
    write(root / "internal/webui/dist/assets/page-base.js", "base page\n")
    write(root / "scripts/release/pre_publish_check.go",
          "// GATE-REL-07 BLOCKED_PENDING_HUMAN_SIGN_OFF human_release_approval_required\n")
    write(root / "docs/releases/v1.0.0-readiness-dossier.md", "# dossier stub\n")
    src_exec = REAL_ROOT / "docs/execution/teep-05"
    dst_exec = root / "docs/execution/teep-05"
    shutil.copytree(src_exec, dst_exec)
    _normalize_seed(dst_exec)
    return commit_all(root, "fixture anchor baseline")


def _normalize_seed(exec_dir: Path):
    """Reset copied live v2 shards to the pristine PENDING baseline
    (fixture repos must stay self-contained regardless of live
    ledger evolution; live records are never touched)."""
    def load(rel):
        return json.loads((exec_dir / rel).read_text(encoding="utf-8"))

    def save(rel, payload):
        p = exec_dir / rel
        p.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n",
                     encoding="utf-8", newline="\n")

    ps = load("program-state.json")
    ps["program_phase"] = "SECTION_3_TRANSITION_PENDING_QUALIFICATION"
    ps["lifecycle_transition_gate"] = {
        "status": "PENDING_INDEPENDENT_REVIEW", "transition_sha": None,
        "code_reviewer_review_id": None, "security_auditor_review_id": None,
        "qualified_at_utc": None, "qualified_by": None}
    pr = ps.get("cumulative_integration_pr", {})
    pr.update({"number": None, "url": None, "merged": False, "auto_merge": False,
               "base_branch": "main", "head_branch": "develop"})
    for gone in ("last_verified_head_sha", "last_verified_ci_all_6_green"):
        pr.pop(gone, None)
    ps["cumulative_integration_pr"] = pr
    save("program-state.json", ps)

    for shard in sorted((exec_dir / "units").glob("*.json")):
        u = json.loads(shard.read_text(encoding="utf-8"))
        n = int(u["unit_id"].split("-")[-1])
        excluded = n >= 108
        u.update({
            "lifecycle_state": ("OUT_OF_SCOPE_UNSTARTED" if excluded
                                else "AUTHORIZED_BLOCKED_ON_DEPS"),
            "authorized_scope": not excluded,
            "authorized_by_dec": None if excluded else "DEC-105",
            "attempt": 0, "multica_issue_key": None, "multica_issue_id": None,
            "slice_branch": None, "slice_pr_number": None,
            "starting_checkpoint_sha": None, "implementation_sha": None,
            "qualified_sha": None, "implementer_agent_id": None,
            "writer_grant_id": None, "verification_status": "NOT_STARTED",
            "verification_evidence": [], "independent_review_ids": [],
            "effective_review_tier": u.get("review_tier"),
            "path_refinements": [], "migration_refinements": [],
            "blocker_or_failure": None, "acceptance_authority": None,
            "accepted_by_role": None, "accepted_comment_id": None,
            "founder_final_acceptance": False,
            "w6_production_runtime_certified": False,
        })
        save(f"units/{shard.name}", u)
    for shard in sorted((exec_dir / "reviews").glob("*.json")):
        r = json.loads(shard.read_text(encoding="utf-8"))
        r["transitions"] = []
        r["reviews"] = []
        r["findings"] = []
        r["wave_gate"] = None
        save(f"reviews/{shard.name}", r)
    for shard in sorted((exec_dir / "assurance").glob("*.json")):
        o = json.loads(shard.read_text(encoding="utf-8"))
        o["active_status"] = o.get("preserved_teep04_status")
        o["closed_in_w0_w5"] = False
        o["evidence_records"] = []
        save(f"assurance/{shard.name}", o)
    ck = load("program-checkpoints.json")
    ck["program_reviews"] = []
    ck["program_findings"] = []
    ck["validator_amendments"] = []
    save("program-checkpoints.json", ck)


def _fm_counts() -> dict:
    counts = {}
    for p in sorted((REAL_ROOT / "docs/planning/teep-05/units").glob("TP-IMP-*.md")):
        fm = validator.parse_frontmatter(p.read_text(encoding="utf-8"))
        counts[p.stem] = {
            "features": len(fm.get("features", [])), "ac_ids": len(fm.get("ac_ids", [])),
            "ctv_ids": len(fm.get("ctv_ids", [])),
            "dependencies": list(fm.get("dependencies", [])),
            "review_tier": fm.get("review_tier"),
            "target_paths": list(fm.get("target_paths", [])),
        }
    return counts


FM_COUNTS = _fm_counts()
EXEC_REL = "docs/execution/teep-05"


def _load(root: Path, rel: str):
    return json.loads((root / EXEC_REL / rel).read_text(encoding="utf-8"))


def _save(root: Path, rel: str, payload):
    p = root / EXEC_REL / rel
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n",
                 encoding="utf-8", newline="\n")


def _load_ps(root):
    return _load(root, "program-state.json")


def _save_ps(root, ps):
    _save(root, "program-state.json", ps)


def _load_unit(root, uid):
    return _load(root, f"units/{uid}.json")


def _save_unit(root, uid, row):
    _save(root, f"units/{uid}.json", row)


def _load_reviews(root, uid):
    return _load(root, f"reviews/{uid}.json")


def _save_reviews(root, uid, shard):
    _save(root, f"reviews/{uid}.json", shard)


def _load_ck(root):
    return _load(root, "program-checkpoints.json")


def _save_ck(root, ck):
    _save(root, "program-checkpoints.json", ck)


def _recompute(root: Path):
    """v2 counters/waves are derived live by the validator; nothing
    per-unit is persisted here. Kept for harness compatibility."""
    ps = _load_ps(root)
    units = {u: _load_unit(root, u) for u in FM_COUNTS}
    return ps, units


def _append_transition(root: Path, uid: str, frm: str, to: str, sha: str):
    shard = _load_reviews(root, uid)
    shard.setdefault("transitions", []).append(
        {"unit_id": uid, "from_state": frm, "to_state": to, "commit_sha": sha})
    _save_reviews(root, uid, shard)


def _slice_issue_id(uid: str) -> str:
    return str(uuid.UUID(bytes=hashlib.md5(uid.encode()).digest(), version=4))


def _slice_fields(uid: str):
    n = int(uid.split("-")[-1])
    return {
        "slice_branch": f"pand-{100 + n}-tp-imp-{n:04d}",
        "multica_issue_key": f"PAND-{900 + n}",
        "multica_issue_id": _slice_issue_id(uid),
    }


def qualify_transition(root: Path, extra_q_paths=()):
    """Q = metadata-only qualification directly on the anchor commit
    (transition_sha == anchor), so fixture histories stay inside the
    accounted-base set (DEC-106 §5.6)."""
    anchor = head_sha(root)
    ps = _load_ps(root)
    ps["program_phase"] = "ACTIVE_IMPLEMENTATION_W0_W5"
    ps["lifecycle_transition_gate"] = {
        "status": "QUALIFIED", "transition_sha": anchor,
        "code_reviewer_review_id": "REV-S3-CR", "security_auditor_review_id": "REV-S3-SA",
        "qualified_at_utc": "2026-12-13T12:00:00Z", "qualified_by": "Tech Lead"}
    _save_ps(root, ps)
    ck = _load_ck(root)
    ck["program_reviews"] = [
        _review_record("REV-S3-CR", None, "Code Reviewer", CR_UUID, anchor),
        _review_record("REV-S3-SA", None, "Security Auditor", SA_UUID, anchor),
    ]
    _save_ck(root, ck)
    u48 = _load_unit(root, "TP-IMP-0048")
    u48["lifecycle_state"] = "READY_FOR_EXECUTION"
    u48["starting_checkpoint_sha"] = anchor
    _save_unit(root, "TP-IMP-0048", u48)
    _append_transition(root, "TP-IMP-0048", "AUTHORIZED_BLOCKED_ON_DEPS",
                       "READY_FOR_EXECUTION", anchor)
    for rel in extra_q_paths:
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(p.read_text(encoding="utf-8") + "// tamper\n"
                     if p.is_file() else "// stub\n", encoding="utf-8", newline="\n")
    q = commit_all(root, "chore(execution): record lifecycle transition qualification")
    return anchor, q


def _review_record(rid, uid, role, uuid_, sha, verdict="APPROVE", **overrides):
    rec = {
        "review_id": rid, "unit_id": uid, "reviewer_role": role,
        "reviewer_agent_id": uuid_, "verdict": verdict, "reviewed_sha": sha,
        "review_channel": "MULTICA_SPECIALIST_ISSUE",
        "multica_issue_key": "PAND-84", "multica_comment_id": f"comment-{rid}",
        "verdict_sha256": hashlib.sha256(f"{verdict} {uid} {role} {sha}".encode()).hexdigest(),
        "read_only_attestation": True, "blocking_findings_remaining": 0,
    }
    rec.update(overrides)
    return rec


def _start_unit(root: Path, uid: str) -> str:
    """Own-shard BLOCKED -> READY commit (slice start, step 1)."""
    row = _load_unit(root, uid)
    if row["lifecycle_state"] == "READY_FOR_EXECUTION":
        return head_sha(root)
    assert row["lifecycle_state"] == "AUTHORIZED_BLOCKED_ON_DEPS", (uid, row["lifecycle_state"])
    row["lifecycle_state"] = "READY_FOR_EXECUTION"
    _save_unit(root, uid, row)
    _append_transition(root, uid, "AUTHORIZED_BLOCKED_ON_DEPS",
                       "READY_FOR_EXECUTION", head_sha(root))
    return commit_all(root, f"chore(execution): mark {uid} ready (fixture slice start)")


def _impl_payload(root: Path, uid: str, extra_impl: dict, impl_hook):
    # NOTE: impl commits must not touch docs/execution/teep-05/README.md:
    # post-DEC-106 slice isolation allows only the unit's own shards
    # plus owned assurance shards inside docs/execution/teep-05/.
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
    if impl_hook:
        impl_hook(uid, root)


def _slice_impl(root: Path, uid: str, extra_impl=None, impl_hook=None,
                bundle_accept=False) -> str:
    """Impl commit: payloads + own-shard IN_PROGRESS edit."""
    extra_impl = extra_impl or {}
    row = _load_unit(root, uid)
    # Preserve an already-accounted starting checkpoint (e.g. the
    # qualification anchor for TP-IMP-0048); otherwise fork from HEAD.
    starting = row.get("starting_checkpoint_sha") if validator._sha40(
        row.get("starting_checkpoint_sha")) else head_sha(root)
    _impl_payload(root, uid, extra_impl, impl_hook)
    row = _load_unit(root, uid)
    n = int(uid.split("-")[-1])
    was_blocked = row["lifecycle_state"] == "AUTHORIZED_BLOCKED_ON_DEPS"
    row["lifecycle_state"] = "IMPLEMENTATION_IN_PROGRESS"
    row["starting_checkpoint_sha"] = starting
    row["implementer_agent_id"] = SE_UUID
    row["attempt"] = max(1, row.get("attempt") or 0)
    if n < 50:
        row["writer_grant_id"] = f"grant-{uid}-W0"
        row["slice_branch"] = None
        row["slice_pr_number"] = None
    else:
        row["writer_grant_id"] = None
        row.update(_slice_fields(uid))
    if bundle_accept:
        row["lifecycle_state"] = "TECHNICALLY_ACCEPTED_DELEGATED"
        row["implementation_sha"] = starting
        row["qualified_sha"] = starting
        row["acceptance_authority"] = "DELEGATED_ENGINEERING_TEAM_DEC_105"
        row["accepted_by_role"] = "Tech Lead"
        row["accepted_comment_id"] = f"comment-accept-{uid}"
        if n >= 50:
            row["slice_pr_number"] = 56
    _save_unit(root, uid, row)
    if was_blocked:
        _append_transition(root, uid, "AUTHORIZED_BLOCKED_ON_DEPS",
                           "READY_FOR_EXECUTION", starting)
    _append_transition(root, uid, "READY_FOR_EXECUTION",
                       "IMPLEMENTATION_IN_PROGRESS", starting)
    return commit_all(root, f"feat: implement {uid} (fixture)")


def _slice_accept(root: Path, uid: str, impl_sha: str, review_mutator=None,
                  assurance_advance=(), pr_counter=None) -> str:
    """Standalone acceptance commit for one unit (own shards only)."""
    n = int(uid.split("-")[-1])
    tier = FM_COUNTS[uid]["review_tier"]
    roles = validator.TIER_ROLES[tier]
    shard = _load_reviews(root, uid)
    review_ids = []
    for role in roles:
        uuid_ = CR_UUID if role == "Code Reviewer" else SA_UUID
        rid = f"REV-{uid}-{role.split()[0]}"
        rec = _review_record(rid, uid, role, uuid_, impl_sha)
        if review_mutator:
            rec = review_mutator(uid, rec) or rec
        shard.setdefault("reviews", []).append(rec)
        review_ids.append(rid)
    _save_reviews(root, uid, shard)
    row = _load_unit(root, uid)
    row.update({
        "lifecycle_state": "TECHNICALLY_ACCEPTED_DELEGATED",
        "implementation_sha": impl_sha, "qualified_sha": impl_sha,
        "acceptance_authority": "DELEGATED_ENGINEERING_TEAM_DEC_105",
        "accepted_by_role": "Tech Lead",
        "accepted_comment_id": f"comment-accept-{uid}",
        "independent_review_ids": review_ids,
        "verification_status": "PASS",
    })
    if n >= 50:
        row["slice_pr_number"] = pr_counter() if pr_counter else 56
    _save_unit(root, uid, row)
    for frm, to in (("IMPLEMENTATION_IN_PROGRESS", "IMPLEMENTATION_COMPLETED"),
                    ("IMPLEMENTATION_COMPLETED", "VERIFICATION_PENDING"),
                    ("VERIFICATION_PENDING", "INDEPENDENT_REVIEW_PENDING"),
                    ("INDEPENDENT_REVIEW_PENDING", "TECHNICALLY_ACCEPTED_DELEGATED")):
        _append_transition(root, uid, frm, to, impl_sha)
    if uid in validator.WAVE_EXIT_GATES.values():
        shard = _load_reviews(root, uid)
        wave = next(w for w, g in validator.WAVE_EXIT_GATES.items() if g == uid)
        shard["wave_gate"] = {
            "wave_id": wave, "exit_gate_qualified_sha": impl_sha,
            "qualified_at_utc": "2026-12-13T13:00:00Z",
            "qa_comment_id": f"comment-qa-{uid}",
            "qa_verdict_sha256": hashlib.sha256(f"qa {uid} {impl_sha}".encode()).hexdigest(),
        }
        _save_reviews(root, uid, shard)
    for oid in assurance_advance:
        item = _load(root, f"assurance/{oid}.json")
        item["active_status"] = item["max_allowed_w0_w5_status"]
        item["evidence_records"] = [{"sha": impl_sha, "ref": f"qa-{uid}"}]
        _save(root, f"assurance/{oid}.json", item)
    return commit_all(root, f"chore(execution): record delegated acceptance for {uid}")


def accept_chain(root: Path, targets, extra_impl=None, review_mutator=None,
                 impl_hook=None, bundle_for=(), assurance_advance=None):
    """Accept targets + ancestors in numeric order; per unit:
    READY commit (own shard) -> impl commit -> acceptance commit."""
    extra_impl = dict(extra_impl or {})
    assurance_advance = assurance_advance or {}
    bundle_for = set(bundle_for)
    needed = set()

    def visit(u):
        if u in needed or u == "TP-IMP-0046":
            return
        needed.add(u)
        for d in FM_COUNTS[u]["dependencies"]:
            visit(d)
    for t in targets:
        visit(t)
    refine = extra_impl.pop("__refine__", {})
    impl_shas = {}
    pr_next = [56]

    def next_pr():
        v = pr_next[0]
        pr_next[0] += 1
        return v

    for uid in sorted(needed, key=lambda u: int(u.split("-")[-1])):
        row = _load_unit(root, uid)
        if row.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
            impl_shas[uid] = row["qualified_sha"]
            continue
        if uid in refine:
            row["path_refinements"] = list(row.get("path_refinements") or []) + [refine[uid]]
            _save_unit(root, uid, row)
            commit_all(root, f"chore(execution): record path refinement for {uid}")
            row = _load_unit(root, uid)
        row = _load_unit(root, uid)
        assert row["lifecycle_state"] in ("READY_FOR_EXECUTION",
                                          "AUTHORIZED_BLOCKED_ON_DEPS"), (uid, row["lifecycle_state"])
        impl_sha = _slice_impl(root, uid, extra_impl, impl_hook,
                               bundle_accept=uid in bundle_for)
        impl_shas[uid] = impl_sha
        _slice_accept(root, uid, impl_sha, review_mutator,
                      assurance_advance.get(uid, ()), pr_counter=next_pr)
    return impl_shas


def _accept_0048_at(root: Path, impl_sha: str, commit: bool = True):
    """Legacy-style acceptance for TP-IMP-0048 (writer grant kept,
    slice fields null) used by drift/review negative cases."""
    shard = _load_reviews(root, "TP-IMP-0048")
    review_ids = []
    for role, uuid_ in (("Code Reviewer", CR_UUID), ("Security Auditor", SA_UUID)):
        rid = f"REV-TP-IMP-0048-{role.split()[0]}"
        shard.setdefault("reviews", []).append(
            _review_record(rid, "TP-IMP-0048", role, uuid_, impl_sha))
        review_ids.append(rid)
    _save_reviews(root, "TP-IMP-0048", shard)
    row = _load_unit(root, "TP-IMP-0048")
    row.update({
        "lifecycle_state": "TECHNICALLY_ACCEPTED_DELEGATED",
        "implementation_sha": impl_sha, "qualified_sha": impl_sha,
        "implementer_agent_id": PR_UUID, "attempt": 1,
        "writer_grant_id": "grant-TP-IMP-0048-W0",
        "slice_branch": None, "slice_pr_number": None,
        "acceptance_authority": "DELEGATED_ENGINEERING_TEAM_DEC_105",
        "accepted_by_role": "Tech Lead", "accepted_comment_id": "comment-x",
        "independent_review_ids": review_ids, "verification_status": "PASS",
    })
    _save_unit(root, "TP-IMP-0048", row)
    if commit:
        commit_all(root, "chore(execution): record delegated acceptance for TP-IMP-0048")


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
        for name in ("ANCHOR_032E", "ANCHOR_784A", "ANCHOR_6D13", "ANCHOR_57B2",
                     "ANCHOR_PRE_DEC106"):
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

    def _codes(self, root=None, strict=None):
        findings, _notes = validator.validate(root or self.root, "require", strict)
        return {f.code for f in findings}, findings

    def _assert_code(self, expected, root=None, strict=None):
        codes, findings = self._codes(root, strict)
        self.assertIn(expected, codes, [f.line() for f in findings])

    def _fresh_copy(self):
        dest = Path(self._case_tmp.name) / \
            f"copy-{len(list(Path(self._case_tmp.name).glob('copy-*'))) + 1}"
        shutil.copytree(self.pristine, dest, symlinks=True)
        return dest

    def _unit_row(self, uid, root=None):
        return _load_unit(root or self.root, uid)

    def _synthetic_pr_merge(self, root, branch="pr-branch"):
        branch_sha = head_sha(root)
        git(root, "checkout", "-q", "main")
        main_sha = head_sha(root)
        git(root, "merge", "-q", "--no-ff", branch,
            "-m", f"Merge {branch_sha} into {main_sha}",
            name="GitHub", email="noreply@github.com")
        return branch_sha

    def _pr_mode_validate(self, root=None, strict=True):
        root = root or self.root
        old = os.environ.get("GITHUB_EVENT_NAME")
        os.environ["GITHUB_EVENT_NAME"] = "pull_request"
        try:
            _tree, tip = validator.effective_tips(root)
            findings, _notes = validator.validate(root, "require", strict)
            return tip, findings
        finally:
            if old is None:
                os.environ.pop("GITHUB_EVENT_NAME", None)
            else:
                os.environ["GITHUB_EVENT_NAME"] = old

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
        # DEC-106 §6.1: no cross-file promotion; 0049's own shard
        # stays untouched until its slice starts.
        self.assertEqual("AUTHORIZED_BLOCKED_ON_DEPS",
                         self._unit_row("TP-IMP-0049")["lifecycle_state"])
        self.assertIsNone(self._unit_row("TP-IMP-0049")["starting_checkpoint_sha"])
        codes, findings = self._codes()
        self.assertEqual([], [f.line() for f in findings])

    # ---- P-ACT-03 (strengthened S3-3B F1 + DEC-106: QUALIFIED chain
    # simulated entirely on the PR branch, merged into a base that
    # does not contain transition_sha; tip must be the branch head)
    def test_p_act_03_cookie_a2a_contraction_and_synthetic_pr_merge_green(self):
        git(self.root, "checkout", "-q", "-b", "pr-branch")
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0059", "TP-IMP-0097"])
        branch_sha = self._synthetic_pr_merge(self.root, "pr-branch")
        tip, findings = self._pr_mode_validate(strict=True)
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
        qualify_transition(self.root)
        write(self.root / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        v1 = commit_all(self.root, "feat: implement TP-IMP-0048 (fixture)")
        write(self.root / "internal/security/tamper.go", "package security\n")
        commit_all(self.root, "feat: unreviewed tamper")
        _accept_0048_at(self.root, v1)
        self._assert_code("ZERO-CODE-DRIFT")
        root2 = self._fresh_copy()
        qualify_transition(root2)
        write(root2 / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        v1b = commit_all(root2, "feat: implement TP-IMP-0048 (fixture)")
        write(root2 / "internal/security/tamper.go", "package security\n")
        _accept_0048_at(root2, v1b, commit=False)
        commit_all(root2, "feat: bundled implementation + acceptance")
        self._assert_code("ZERO-CODE-DRIFT", root=root2)

    # ---- N-ACT-04
    def test_n_act_04_stale_partial_review_fails_binding(self):
        qualify_transition(self.root)
        write(self.root / "proto/tanpopo/extension/v1/runtime.proto", proto_text(added=True))
        v1 = commit_all(self.root, "feat: implement TP-IMP-0048 v1 (fixture)")
        proto_p = self.root / "proto/tanpopo/extension/v1/runtime.proto"
        proto_p.write_text(proto_p.read_text(encoding="utf-8") + "// remediation\n",
                           encoding="utf-8", newline="\n")
        v2 = commit_all(self.root, "fix: remediate TP-IMP-0048 (fixture)")
        shard = _load_reviews(self.root, "TP-IMP-0048")
        shard.setdefault("reviews", []).extend([
            _review_record("REV-48-CR-v1", "TP-IMP-0048", "Code Reviewer", CR_UUID, v1),
            _review_record("REV-48-SA-v1", "TP-IMP-0048", "Security Auditor", SA_UUID, v1,
                           verdict="REQUEST_CHANGES"),
            _review_record("REV-48-SA-v2", "TP-IMP-0048", "Security Auditor", SA_UUID, v2),
        ])
        shard.setdefault("findings", []).append({
            "finding_id": "FIND-48-1", "unit_id": "TP-IMP-0048", "severity": "BLOCKING",
            "status": "RESOLVED", "found_at_sha": v1, "remediation_sha": v2})
        _save_reviews(self.root, "TP-IMP-0048", shard)
        row = _load_unit(self.root, "TP-IMP-0048")
        row.update({
            "lifecycle_state": "TECHNICALLY_ACCEPTED_DELEGATED",
            "implementation_sha": v2, "qualified_sha": v2,
            "implementer_agent_id": PR_UUID, "attempt": 2,
            "writer_grant_id": "grant-TP-IMP-0048-W0",
            "acceptance_authority": "DELEGATED_ENGINEERING_TEAM_DEC_105",
            "accepted_by_role": "Tech Lead", "accepted_comment_id": "comment-x",
            "independent_review_ids": ["REV-48-CR-v1", "REV-48-SA-v2"],
            "verification_status": "PASS",
        })
        _save_unit(self.root, "TP-IMP-0048", row)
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
        root3 = self._fresh_copy()
        qualify_transition(root3)
        accept_chain(root3, ["TP-IMP-0048"])
        row = _load_unit(root3, "TP-IMP-0048")
        row["implementer_agent_id"] = CR_UUID
        _save_unit(root3, "TP-IMP-0048", row)
        commit_all(root3, "chore(execution): fixture implementer rewrite")
        self._assert_code("REVIEW-INDEPENDENCE", root=root3)

    # ---- N-ACT-06 (updated DEC-106: dependent pair in flight -> DAG)
    def test_n_act_06_dependent_pair_in_flight_fails_dag(self):
        for uid, grant in (("TP-IMP-0048", "grant-TP-IMP-0048-W0"),
                           ("TP-IMP-0049", "grant-TP-IMP-0049-W0")):
            row = _load_unit(self.root, uid)
            row.update({"lifecycle_state": "IMPLEMENTATION_IN_PROGRESS",
                        "starting_checkpoint_sha": self.anchor,
                        "implementer_agent_id": SE_UUID, "writer_grant_id": grant,
                        "attempt": 1})
            _save_unit(self.root, uid, row)
            _append_transition(self.root, uid, "AUTHORIZED_BLOCKED_ON_DEPS",
                               "IMPLEMENTATION_IN_PROGRESS", self.anchor)
        commit_all(self.root, "chore(execution): fixture dependent pair in flight")
        self._assert_code("DAG-PROGRESSION")

    # ---- N-ACT-07
    def test_n_act_07_dependency_skip_and_scope_escape_fail(self):
        row = _load_unit(self.root, "TP-IMP-0059")
        row["lifecycle_state"] = "READY_FOR_EXECUTION"
        _save_unit(self.root, "TP-IMP-0059", row)
        commit_all(self.root, "chore(execution): fixture dependency skip")
        self._assert_code("DAG-PROGRESSION")
        root2 = self._fresh_copy()
        row2 = _load_unit(root2, "TP-IMP-0108")
        row2["lifecycle_state"] = "READY_FOR_EXECUTION"
        _save_unit(root2, "TP-IMP-0108", row2)
        commit_all(root2, "chore(execution): fixture scope escape")
        self._assert_code("SCOPE-EXCLUSION", root=root2)

    # ---- N-ACT-08
    def test_n_act_08_epistemic_and_assurance_cap_violations_fail(self):
        row = _load_unit(self.root, "TP-IMP-0048")
        row["lifecycle_state"] = "FOUNDER_ACCEPTED"
        _save_unit(self.root, "TP-IMP-0048", row)
        commit_all(self.root, "chore(execution): fixture founder accepted")
        self._assert_code("EPISTEMIC-INTEGRITY")
        root2 = self._fresh_copy()
        ps = _load_ps(root2)
        ps["verification_coverage_invariants"]["ac_w6_enterprise_certified"] = 3
        _save_ps(root2, ps)
        commit_all(root2, "chore(execution): fixture w6 counter drift")
        self._assert_code("EPISTEMIC-INTEGRITY", root=root2)
        root3 = self._fresh_copy()
        item = _load(root3, "assurance/RR-001.json")
        item["active_status"] = "IMPLEMENTED_AND_WAVE_VERIFIED_PENDING_W5B_W6_CERTIFICATION"
        _save(root3, "assurance/RR-001.json", item)
        commit_all(root3, "chore(execution): fixture RR-001 unblock attempt")
        self._assert_code("ASSURANCE-CAP", root=root3)
        root4 = self._fresh_copy()
        item4 = _load(root4, "assurance/COND-PO-02.json")
        item4["closed_in_w0_w5"] = True
        _save(root4, "assurance/COND-PO-02.json", item4)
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

    # ---- TP-IMP-0064 sanctioned admin ops (Tech Lead ruling PAND-102)
    def _add_ops_to_head_yaml(self, root, rel, ops):
        path = root / rel
        text = path.read_text(encoding="utf-8")
        blocks = _ops_blocks_grouped(ops)
        marker = "\ncomponents:"
        if marker in text:
            text = text.replace(marker, "\n" + blocks + "components:", 1)
        else:
            text += blocks
        path.write_text(text, encoding="utf-8", newline="\n")

    def test_p_contract_sanctioned_admin_ops_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/deployments/bulk-onboard"),
            ("post", "/admin/v1/models/{modelId}/advise-migration"),
            ("post", "/admin/v1/models/{modelId}/license-waivers"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/deployments/bulk-onboard"),
            ("post", "/admin/v1/models/{modelId}/bogus-op"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/admin/v1/deployments/bulk-onboard"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0067 sanctioned admin ops (Tech Lead ruling PAND-105)
    def test_p_contract_sanctioned_admin_ops_0067_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/conversations"),
            ("get", "/admin/v1/conversations/{threadId}"),
            ("delete", "/admin/v1/conversations/{threadId}"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0067_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/conversations"),
            ("post", "/admin/v1/conversations/{threadId}/items"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0067_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("get", "/admin/v1/conversations"),
            ("get", "/admin/v1/conversations/{threadId}"),
            ("delete", "/admin/v1/conversations/{threadId}"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0066 sanctioned dataplane ops (Tech Lead ruling PAND-104)
    def test_p_contract_sanctioned_dataplane_ops_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/v1/decisions"),
            ("post", "/v1beta/interactions"),
            ("post", "/v1beta/models/{model}:{action}"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_dataplane_op_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/v1/decisions"),
            ("post", "/v1/bogus-op"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_triple_admin_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/v1/decisions"),
            ("post", "/v1beta/interactions"),
            ("post", "/v1beta/models/{model}:{action}"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- N-ACT-11
    # ---- TP-IMP-0069 sanctioned admin ops (Tech Lead ruling 01a29eac on PAND-107)
    def test_p_contract_sanctioned_admin_ops_0069_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/routes/{routeId}"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0069_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/routes/{routeId}"),
            ("post", "/admin/v1/routes/{routeId}/items"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0069_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/admin/v1/routes/{routeId}"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0070 sanctioned admin ops (Tech Lead ruling 01a2a06c on PAND-108)
    def test_p_contract_sanctioned_admin_ops_0070_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/deployments/{deploymentId}"),
            ("get", "/admin/v1/deployments/{deploymentId}/breaker-status"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0070_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/deployments/{deploymentId}"),
            ("get", "/admin/v1/deployments/{deploymentId}/breaker-status"),
            ("post", "/admin/v1/deployments/{deploymentId}/items"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0070_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/admin/v1/deployments/{deploymentId}"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0090 sanctioned admin ops (Tech Lead ruling
    # 01a2bf67-6ced-71cf-a2c8-55c62ab04256 on PAND-128)
    def test_p_contract_sanctioned_admin_ops_0090_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/notification-channels"),
            ("patch", "/admin/v1/notifications/inbox/{notificationId}"),
            ("post", "/admin/v1/webhooks/{subscriptionId}/test-ping"),
            ("post", "/admin/v1/webhooks/{subscriptionId}/signing-secret/rotate"),
            ("post", "/admin/v1/webhooks/{subscriptionId}/signing-secret/promote"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0090_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/notification-channels"),
            ("patch", "/admin/v1/notifications/inbox/{notificationId}/bogus"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0090_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("get", "/admin/v1/notification-channels"),
            ("patch", "/admin/v1/notifications/inbox/{notificationId}"),
            ("post", "/admin/v1/webhooks/{subscriptionId}/test-ping"),
            ("post", "/admin/v1/webhooks/{subscriptionId}/signing-secret/rotate"),
            ("post", "/admin/v1/webhooks/{subscriptionId}/signing-secret/promote"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0092 sanctioned admin op (Tech Lead addendum ruling
    # 01a2c3e6-99fb-793d-bc5d-f3556b3fb747 on PAND-130)
    def test_p_contract_sanctioned_admin_op_0092_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/playground/sessions/{sessionId}/revoke"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0092_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/playground/sessions/{sessionId}/bogus"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0092_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/admin/v1/playground/sessions/{sessionId}/revoke"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- PAND-179 sanctioned admin op (Tech Lead ruling
    # 01a2d112-8c80-7634-8eb1-ad81607d50a3 on PAND-179)
    def test_p_contract_sanctioned_admin_op_pand179_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/auth/device/approve"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_pand179_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/auth/device/bogus"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_pand179_wrong_method_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/auth/device/approve"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0081 sanctioned dataplane ops (Tech Lead ruling
    # 01a2b0ff-8ad1-72d5-992f-3ecfa2d5113f on PAND-119)
    def test_p_contract_sanctioned_dataplane_ops_0081_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/v1/uploads"),
            ("put", "/v1/uploads/{fileId}/chunks"),
            ("post", "/v1/uploads/{fileId}/complete"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_dataplane_op_0081_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/v1/uploads"),
            ("post", "/v1/uploads/{fileId}/bogus"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0081_triple_admin_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/v1/uploads"),
            ("put", "/v1/uploads/{fileId}/chunks"),
            ("post", "/v1/uploads/{fileId}/complete"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0083 sanctioned dataplane ops (Tech Lead ruling
    # 01a2ba50-86d9-7333-b28f-427965662955 on PAND-121)
    def test_p_contract_sanctioned_dataplane_ops_0083_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/v1/videos/{videoId}/cancel"),
            ("get", "/v1/videos/{videoId}/content"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_dataplane_op_0083_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/v1/videos/{videoId}/cancel"),
            ("post", "/v1/videos/{videoId}/bogus"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0083_triple_admin_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/v1/videos/{videoId}/cancel"),
            ("get", "/v1/videos/{videoId}/content"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0071 sanctioned admin ops (Tech Lead rulings
    # 01a2a205-211e-7171-973a-f12a9e6b81de + 01a2a205-339e on PAND-109)
    def test_p_contract_sanctioned_admin_ops_0071_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/budgets/{budgetId}/leases"),
            ("post", "/admin/v1/finops:calc-preview"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0071_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/budgets/{budgetId}/leases"),
            ("post", "/admin/v1/finops:calc-preview"),
            ("post", "/admin/v1/finops/items"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0071_wildcard_still_fails(self):
        # No wildcards in the sanctioned set: a wildcard triple over the
        # sanctioned prefix still fails CONTRACT-COMPAT (Ruling A exact ops).
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/budgets/{budgetId}/*"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0071_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("get", "/admin/v1/budgets/{budgetId}/leases"),
            ("post", "/admin/v1/finops:calc-preview"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0072 sanctioned admin ops (PAND-110): DOM-06 Part 2
    # rollups / receipts / variances required by FEAT-039/042/043,
    # absent from the frozen admin target.
    def test_p_contract_sanctioned_admin_ops_0072_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/usage/rollups"),
            ("get", "/admin/v1/usage/receipts"),
            ("get", "/admin/v1/usage/variances"),
            ("post", "/admin/v1/usage/receipts:generate"),
            ("post", "/admin/v1/usage/receipts:verify"),
            ("post", "/admin/v1/usage/reconcile"),
            ("post", "/admin/v1/usage/rollups:aggregate"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0072_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/usage/rollups"),
            ("post", "/admin/v1/usage/finops-items"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0072_wildcard_still_fails(self):
        # No wildcards in the sanctioned set: a wildcard triple over the
        # sanctioned prefix still fails CONTRACT-COMPAT (exact ops only).
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/usage/*"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0072_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("get", "/admin/v1/usage/rollups"),
            ("post", "/admin/v1/usage/receipts:verify"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0073 sanctioned admin ops (PAND-111): DOM-07 cache
    # invalidate + semantic namespaces required by FEAT-044/045,
    # absent from the frozen admin target.
    def test_p_contract_sanctioned_admin_ops_0073_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/cache:invalidate"),
            ("get", "/admin/v1/cache/semantic/namespaces"),
            ("post", "/admin/v1/cache/semantic/namespaces"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0073_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("post", "/admin/v1/cache:invalidate"),
            ("post", "/admin/v1/cache/flush-all"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0073_wildcard_still_fails(self):
        # No wildcards in the sanctioned set: a wildcard triple over the
        # sanctioned prefix still fails CONTRACT-COMPAT (exact ops only).
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/cache/*"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0073_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("post", "/admin/v1/cache:invalidate"),
            ("get", "/admin/v1/cache/semantic/namespaces"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0076 sanctioned admin ops (PAND-114): DOM-08 Part 2
    # retention GET/run + telemetry-exporters write ops required by
    # FEAT-050/051, absent from the frozen admin target.
    def test_p_contract_sanctioned_admin_ops_0076_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/settings/retention"),
            ("post", "/admin/v1/ops/retention/run"),
            ("put", "/admin/v1/settings/telemetry-exporters"),
            ("delete", "/admin/v1/settings/telemetry-exporters"),
            ("post", "/admin/v1/settings/telemetry-exporters/test"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0076_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/settings/retention"),
            ("post", "/admin/v1/settings/telemetry-exporters/flush"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0076_wildcard_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/settings/*"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0076_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("get", "/admin/v1/settings/retention"),
            ("post", "/admin/v1/ops/retention/run"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    # ---- TP-IMP-0077 sanctioned admin ops (PAND-115): DOM-09 Part 2
    # guardrail connector/incident ops required by FEAT-054/056/057,
    # absent from the frozen admin target.
    def test_p_contract_sanctioned_admin_ops_0077_pass(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/guardrails/connectors"),
            ("post", "/admin/v1/guardrails/connectors"),
            ("patch", "/admin/v1/guardrails/connectors/{connectorId}"),
            ("delete", "/admin/v1/guardrails/connectors/{connectorId}"),
            ("post", "/admin/v1/guardrails/connectors/{connectorId}/probe"),
            ("post", "/admin/v1/guardrails/classification/validate"),
            ("get", "/admin/v1/security/incidents"),
        ])
        codes, findings = self._codes()
        self.assertNotIn("CONTRACT-COMPAT", codes, [f.line() for f in findings])

    def test_n_contract_unsanctioned_op_0077_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/guardrails/connectors"),
            ("post", "/admin/v1/guardrails/connectors/{connectorId}/reset"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0077_wildcard_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/admin-v1.yaml", [
            ("get", "/admin/v1/guardrails/*"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_contract_sanctioned_0077_triple_dataplane_still_fails(self):
        self._add_ops_to_head_yaml(self.root, "openapi/dataplane-v1.yaml", [
            ("get", "/admin/v1/security/incidents"),
            ("post", "/admin/v1/guardrails/classification/validate"),
        ])
        self._assert_code("CONTRACT-COMPAT")

    def test_n_act_11_standard_unit_sensitive_path_fails(self):
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0062"],
                     extra_impl={"TP-IMP-0062": [".github/workflows/ci.yml"]})
        self._assert_code("PATH-ATTRIBUTION")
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

    # ---- N-ACT-13 (S3-3B F1 negative, preserved)
    def test_n_act_13_pr_mode_out_of_allowlist_branch_commit_fails(self):
        git(self.root, "checkout", "-q", "-b", "pr-branch")
        write(self.root / "go.mod", "module example.com/fixture\n")
        commit_all(self.root, "feat: out-of-allowlist branch commit")
        branch_sha = self._synthetic_pr_merge(self.root, "pr-branch")
        tip, findings = self._pr_mode_validate(strict=False)
        self.assertEqual(branch_sha, tip)
        codes = {f.code for f in findings}
        self.assertIn("PRE-TRANSITION-FREEZE", codes, [f.line() for f in findings])

    # ---- N-ACT-14 (S3-3B F2 negative, preserved)
    def test_n_act_14_invalid_ledger_sha_rejected_before_git_use(self):
        canary = self.root / "pwned-canary"
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0048"])
        ps = _load_ps(self.root)
        ps["lifecycle_transition_gate"]["transition_sha"] = \
            f"--upload-pack=touch {canary}"
        _save_ps(self.root, ps)
        commit_all(self.root, "chore(execution): fixture crafted transition sha")
        codes, findings = self._codes()
        self.assertIn("SCHEMA", codes, [f.line() for f in findings])
        self.assertTrue(any("transition_sha" in f.message and "40 lowercase hex" in f.message
                            for f in findings), [f.line() for f in findings])
        self.assertFalse(canary.exists())
        root2 = self._fresh_copy()
        qualify_transition(root2)
        accept_chain(root2, ["TP-IMP-0048"])
        row = _load_unit(root2, "TP-IMP-0048")
        row["qualified_sha"] = "not-a-40-hex-sha"
        _save_unit(root2, "TP-IMP-0048", row)
        commit_all(root2, "chore(execution): fixture crafted qualified sha")
        codes, findings = self._codes(root=root2)
        self.assertIn("SCHEMA", codes, [f.line() for f in findings])
        self.assertTrue(any("TP-IMP-0048.qualified_sha" in f.message
                            for f in findings), [f.line() for f in findings])

    # ================= DEC-106 parallel-slice matrix =================

    def _base_accepted_0049(self, root):
        qualify_transition(root)
        accept_chain(root, ["TP-IMP-0049"])

    def _git_merge_github(self, root, branch, message):
        env = dict(ENV, GIT_AUTHOR_NAME="Nguyễn Công Ben",
                   GIT_AUTHOR_EMAIL="nben940665@gmail.com",
                   GIT_COMMITTER_NAME="GitHub",
                   GIT_COMMITTER_EMAIL="noreply@github.com")
        subprocess.run(["git", "-C", str(root),
                        "-c", "user.name=Nguyễn Công Ben",
                        "-c", "user.email=nben940665@gmail.com",
                        "merge", "-q", "--no-ff", branch, "-m", message],
                       check=True, capture_output=True, timeout=120, env=env)

    def _merge_into_main(self, root, branch, msg_sha_hint=""):
        branch_sha = head_sha(root)
        git(root, "checkout", "-q", "main")
        main_sha = head_sha(root)
        self._git_merge_github(root, branch, f"Merge {branch_sha} into {main_sha}")
        return head_sha(root)

    # ---- P-DEC106-01
    def test_p_dec106_01_parallel_independent_slices_in_flight(self):
        self._base_accepted_0049(self.root)
        for uid, payload in (("TP-IMP-0050", "internal/storage/port/fixture0050.go"),
                             ("TP-IMP-0055", "web/console/src/ui/tokens/fixture0055.ts")):
            _slice_impl(self.root, uid, extra_impl={uid: [payload]})
        codes, findings = self._codes(strict=False)
        self.assertEqual([], [f.line() for f in findings])

    # ---- P-DEC106-02
    def test_p_dec106_02_parallel_pr_merge_synthetic_ancestry(self):
        self._base_accepted_0049(self.root)
        base_sha = head_sha(self.root)
        git(self.root, "checkout", "-q", "-b", "slice-a")
        accept_chain(self.root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        m_a = self._merge_into_main(self.root, "slice-a")
        git(self.root, "checkout", "-q", "-b", "slice-b", base_sha)
        accept_chain(self.root, ["TP-IMP-0055"],
                     extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        b2 = head_sha(self.root)
        # Simulate GitHub PR synthetic merge: parents (M_A, B2).
        git(self.root, "checkout", "-q", "-b", "pr-sim", m_a)
        self._git_merge_github(self.root, b2, f"Merge {b2} into {m_a}")
        tip, findings = self._pr_mode_validate(strict=True)
        self.assertEqual(b2, tip)
        self.assertEqual([], [f.line() for f in findings])

    # ---- P-DEC106-03
    def test_p_dec106_03_sync_merge_peer_and_amendment_mid_slice(self):
        self._base_accepted_0049(self.root)
        base_sha = head_sha(self.root)
        # Branch B: 0055 impl in flight.
        git(self.root, "checkout", "-q", "-b", "slice-b")
        b_impl = _slice_impl(self.root, "TP-IMP-0055",
                             extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        # Peer slice A (0050) accepts and merges into main.
        git(self.root, "checkout", "-q", "main")
        git(self.root, "checkout", "-q", "-b", "slice-a", base_sha)
        accept_chain(self.root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        self._merge_into_main(self.root, "slice-a")
        # Validator amendment + recording commit R on main.
        vfile = self.root / "scripts/validation/validate_active_implementation.py"
        vfile.write_text(vfile.read_text(encoding="utf-8") + "# fixture amendment\n",
                         encoding="utf-8", newline="\n")
        amend_sha = commit_all(self.root, "fix(validation): fixture amendment")
        ck = _load_ck(self.root)
        ck["validator_amendments"] = list(ck.get("validator_amendments") or []) + [{
            "amendment_id": "FIXTURE-AMEND-1", "commit_sha": amend_sha,
            "code_reviewer_review_id": "REV-AMD-CR",
            "security_auditor_review_id": "REV-AMD-SA",
            "reason": "fixture amendment for P-DEC106-03"}]
        ck["program_reviews"] = list(ck.get("program_reviews") or []) + [
            _review_record("REV-AMD-CR", None, "Code Reviewer", CR_UUID, amend_sha),
            _review_record("REV-AMD-SA", None, "Security Auditor", SA_UUID, amend_sha),
        ]
        # program reviews carry unit_id null by schema; _review_record
        # puts the passed uid (None) verbatim.
        _save_ck(self.root, ck)
        r_sha = commit_all(self.root, "chore(execution): record fixture amendment (simulated R)")
        # B sync-merges develop BEFORE qualified_sha is minted: the
        # post-sync merge commit becomes the reviewed implementation
        # head (qualified_sha), then standalone acceptance follows.
        git(self.root, "checkout", "-q", "slice-b")
        git(self.root, "merge", "-q", "--no-ff", "main",
            "-m", "sync: merge develop into slice-b")
        b_impl = head_sha(self.root)
        _slice_accept(self.root, "TP-IMP-0055", b_impl, pr_counter=lambda: 57)
        self._merge_into_main(self.root, "slice-b")
        codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])

    # ---- P-DEC106-04
    def test_p_dec106_04_clean_post_acceptance_sync_merge(self):
        self._base_accepted_0049(self.root)
        base_sha = head_sha(self.root)
        git(self.root, "checkout", "-q", "-b", "slice-b")
        accept_chain(self.root, ["TP-IMP-0055"],
                     extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        git(self.root, "checkout", "-q", "main")
        git(self.root, "checkout", "-q", "-b", "slice-a", base_sha)
        accept_chain(self.root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        self._merge_into_main(self.root, "slice-a")
        git(self.root, "checkout", "-q", "slice-b")
        git(self.root, "merge", "-q", "--no-ff", "main",
            "-m", "sync: post-acceptance clean merge")
        codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])

    def _append_ck_amendment(self, root, amend_id, cr_id, sa_id, touch_rel):
        """Dual-approved fixture amendment + record commit pair (the
        P-DEC106-03 shape), so both commits stay accounted."""
        write(root / touch_rel, "fixture amendment touch\n")
        amend_sha = commit_all(root, f"fix(validation): fixture amendment {amend_id}")
        ck = _load_ck(root)
        ck["validator_amendments"] = list(ck.get("validator_amendments") or []) + [{
            "amendment_id": amend_id, "commit_sha": amend_sha,
            "code_reviewer_review_id": cr_id,
            "security_auditor_review_id": sa_id,
            "reason": "fixture amendment for sync union scenario"}]
        ck["program_reviews"] = list(ck.get("program_reviews") or []) + [
            _review_record(cr_id, None, "Code Reviewer", CR_UUID, amend_sha),
            _review_record(sa_id, None, "Security Auditor", SA_UUID, amend_sha),
        ]
        _save_ck(root, ck)
        return commit_all(root, f"chore(execution): record {amend_id} (fixture)")

    def _sync_ckpt_union_merge(self, root, mutate=None, other_conflict=False):
        """Post-acceptance sync merge where both sides appended
        amendment entries to program-checkpoints.json after the
        shared base. Merges slice-b <- main, resolves the checkpoints
        conflict by array union (then applies mutate(doc) if given),
        optionally with a second conflicted path resolved manually."""
        readme = root / "AGENTS.md"
        agents_base = readme.read_text(encoding="utf-8")
        self._base_accepted_0049(root)
        base_sha = head_sha(root)
        # Slice B (P1 side): accept 0055, append its checkpoints entries.
        git(root, "checkout", "-q", "-b", "slice-b")
        accept_chain(root, ["TP-IMP-0055"],
                     extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        self._append_ck_amendment(root, "SYNC-AMEND-B", "REV-SYNC-B-CR",
                                  "REV-SYNC-B-SA", "fixture-amend-b.txt")
        if other_conflict:
            write(readme, agents_base + "B\n")
            commit_all(root, "docs: slice-b agents line (fixture)")
        b_sha = head_sha(root)
        # Main side: accept 0050, append its checkpoints entries, merge in.
        git(root, "checkout", "-q", "main")
        git(root, "checkout", "-q", "-b", "slice-a", base_sha)
        accept_chain(root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        self._append_ck_amendment(root, "SYNC-AMEND-A", "REV-SYNC-A-CR",
                                  "REV-SYNC-A-SA", "fixture-amend-a.txt")
        if other_conflict:
            write(readme, agents_base + "A\n")
            commit_all(root, "docs: slice-a agents line (fixture)")
        self._merge_into_main(root, "slice-a")
        a_sha = head_sha(root)
        # Sync merge main into slice-b: checkpoints conflict expected.
        git(root, "checkout", "-q", "slice-b")
        proc = subprocess.run(
            ["git", "-C", str(root), "-c", "user.name=Nguyễn Công Ben",
             "-c", "user.email=nben940665@gmail.com",
             "merge", "--no-ff", "main", "-m",
             "sync: post-acceptance ckpt union merge (fixture)"],
            capture_output=True, text=True, timeout=120, env=ENV)
        self.assertNotEqual(0, proc.returncode, proc.stdout + proc.stderr)
        docs = {}
        for label, ref in (("p1", b_sha), ("p2", a_sha)):
            raw = subprocess.check_output(
                ["git", "-C", str(root), "show", f"{ref}:{EXEC_REL}/program-checkpoints.json"],
                timeout=60)
            docs[label] = json.loads(raw.decode("utf-8"))
        merged = docs["p1"]
        for key, idf in (("program_reviews", "review_id"),
                         ("validator_amendments", "amendment_id")):
            have = {r[idf] for r in merged[key]}
            merged[key] = list(merged[key]) + [
                r for r in docs["p2"][key] if r[idf] not in have]
        if mutate is not None:
            mutate(merged)
        _save_ck(root, merged)
        if other_conflict:
            write(readme, agents_base + "B\n")
        commit_all(root, "sync: post-acceptance ckpt union merge (fixture)")

    # ---- P-DEC106-04B
    def test_p_dec106_04b_post_acceptance_sync_merge_ckpt_union_green(self):
        self._sync_ckpt_union_merge(self.root)
        codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])

    # ---- N-DEC106-09
    def _assert_evil_merge(self):
        codes, _findings = self._codes(strict=True)
        self.assertIn("EVIL-MERGE", codes)

    def test_n_dec106_09a_sync_merge_ckpt_union_dropped_entry_fails(self):
        def mutate(doc):
            doc["program_reviews"] = [
                r for r in doc["program_reviews"]
                if r["review_id"] != "REV-SYNC-A-CR"]
        self._sync_ckpt_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_09b_sync_merge_ckpt_union_invented_entry_fails(self):
        def mutate(doc):
            fake = dict(doc["program_reviews"][-1])
            fake["review_id"] = "REV-SYNC-X-INVENTED"
            doc["program_reviews"] = list(doc["program_reviews"]) + [fake]
        self._sync_ckpt_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_09c_sync_merge_ckpt_union_modified_entry_fails(self):
        def mutate(doc):
            for r in doc["program_reviews"]:
                if r["review_id"] == "REV-SYNC-A-CR":
                    r["verdict"] = "REQUEST_CHANGES"
        self._sync_ckpt_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_09d_sync_merge_ckpt_union_duplicate_id_fails(self):
        def mutate(doc):
            doc["program_reviews"] = list(doc["program_reviews"]) + [
                dict(r) for r in doc["program_reviews"]
                if r["review_id"] == "REV-SYNC-A-CR"]
        self._sync_ckpt_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_09e_sync_merge_other_path_conflict_fails(self):
        self._sync_ckpt_union_merge(self.root, other_conflict=True)
        self._assert_evil_merge()

    # ---- sync3-shaped post-acceptance union merge (excused classes) ----
    def _sync3_side_edits(self, root, side, const_n):
        vfile = root / "scripts/validation/validate_active_implementation.py"
        txt = vfile.read_text(encoding="utf-8")
        block = f'# {side} sanction\n    ("GET", "/{side.lower()}"),\n'
        write(vfile, txt.replace("# tail\n", block + "# tail\n", 1))
        write(root / "internal/admin/http/openapi_contract_test.go",
              f"package http\n\n// {side} ops\n"
              f"const expectedRoutes = {const_n}\nfunc f() {{}}\n")
        write(root / "internal/webui/dist/index.html", f"{side} index\n")
        write(root / "internal/webui/dist/assets/chunk-shared.js",
              f"{side} shared\n")
        write(root / "internal/webui/dist/assets/page.js", f"{side} page\n")
        write(root / f"internal/webui/dist/assets/page-{side.lower()}.js",
              f"{side} only page\n")
        write(root / "web/console/src/i18n/locales/en.json",
              json.dumps({"app.title": "T", f"side.{side.lower()}": side},
                         indent=2, sort_keys=True) + "\n")

    def _append_sync3_amendment(self, root, amend_id, cr_id, sa_id, side,
                                const_n):
        write(root / f"fixture-amend-{side.lower()}.txt",
              "fixture amendment touch\n")
        self._sync3_side_edits(root, side, const_n)
        amend_sha = commit_all(root, f"fix(validation): fixture amendment {amend_id}")
        ck = _load_ck(root)
        ck["validator_amendments"] = list(ck.get("validator_amendments") or []) + [{
            "amendment_id": amend_id, "commit_sha": amend_sha,
            "code_reviewer_review_id": cr_id,
            "security_auditor_review_id": sa_id,
            "reason": "fixture sync3 amendment"}]
        ck["program_reviews"] = list(ck.get("program_reviews") or []) + [
            _review_record(cr_id, None, "Code Reviewer", CR_UUID, amend_sha),
            _review_record(sa_id, None, "Security Auditor", SA_UUID, amend_sha),
        ]
        _save_ck(root, ck)
        return commit_all(root, f"chore(execution): record {amend_id} (fixture)")

    def _sync3_union_merge(self, root, mutate=None, coverage=True,
                           other_conflict=False):
        """Post-acceptance sync merge conflicting on checkpoints, the
        validator, the contract test, and generated dist; resolved by
        mechanical union per excused class. Optionally records
        SYNC3 coverage for the merge commit."""
        readme = root / "AGENTS.md"
        agents_base = readme.read_text(encoding="utf-8")
        self._base_accepted_0049(root)
        base_sha = head_sha(root)
        git(root, "checkout", "-q", "-b", "slice-b")
        accept_chain(root, ["TP-IMP-0055"],
                     extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        self._append_sync3_amendment(root, "SYNC3-AMEND-B", "REV-SYNC3-B-CR",
                                     "REV-SYNC3-B-SA", "B", 275)
        if other_conflict:
            write(readme, agents_base + "B\n")
            commit_all(root, "docs: slice-b agents line (fixture)")
        b_sha = head_sha(root)
        git(root, "checkout", "-q", "main")
        git(root, "checkout", "-q", "-b", "slice-a", base_sha)
        accept_chain(root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        self._append_sync3_amendment(root, "SYNC3-AMEND-A", "REV-SYNC3-A-CR",
                                     "REV-SYNC3-A-SA", "A", 270)
        if other_conflict:
            write(readme, agents_base + "A\n")
            commit_all(root, "docs: slice-a agents line (fixture)")
        self._merge_into_main(root, "slice-a")
        a_sha = head_sha(root)
        git(root, "checkout", "-q", "slice-b")
        proc = subprocess.run(
            ["git", "-C", str(root), "-c", "user.name=Nguyễn Công Ben",
             "-c", "user.email=nben940665@gmail.com",
             "merge", "--no-ff", "main", "-m",
             "sync: post-acceptance sync3 union merge (fixture)"],
            capture_output=True, text=True, timeout=120, env=ENV)
        self.assertNotEqual(0, proc.returncode, proc.stdout + proc.stderr)
        docs = {}
        for label, ref in (("p1", b_sha), ("p2", a_sha)):
            raw = subprocess.check_output(
                ["git", "-C", str(root), "show",
                 f"{ref}:{EXEC_REL}/program-checkpoints.json"], timeout=60)
            docs[label] = json.loads(raw.decode("utf-8"))
        merged = docs["p1"]
        for key, idf in (("program_reviews", "review_id"),
                         ("validator_amendments", "amendment_id")):
            have = {r[idf] for r in merged[key]}
            merged[key] = list(merged[key]) + [
                r for r in docs["p2"][key] if r[idf] not in have]
        vfile = root / "scripts/validation/validate_active_implementation.py"
        kept = [ln for ln in vfile.read_text(encoding="utf-8").splitlines()
                if not ln.startswith(("<<<<<<<", "=======", ">>>>>>>"))]
        write(vfile, "\n".join(kept) + "\n")
        write(root / "internal/admin/http/openapi_contract_test.go",
              "package http\n\n// B ops\n// A ops\n"
              "const expectedRoutes = 280\nfunc f() {}\n")
        for rel in ("internal/webui/dist/index.html",
                    "internal/webui/dist/assets/chunk-shared.js",
                    "internal/webui/dist/assets/page.js"):
            raw = subprocess.check_output(
                ["git", "-C", str(root), "show", f"{b_sha}:{rel}"], timeout=60)
            (root / rel).write_bytes(raw)
        loc_rel = "web/console/src/i18n/locales/en.json"
        loc_docs = {}
        for label, ref in (("p1", b_sha), ("p2", a_sha)):
            raw = subprocess.check_output(
                ["git", "-C", str(root), "show", f"{ref}:{loc_rel}"],
                timeout=60)
            loc_docs[label] = json.loads(raw.decode("utf-8"))
        loc_merged = dict(loc_docs["p1"])
        loc_merged.update(loc_docs["p2"])
        write(root / loc_rel,
              json.dumps(loc_merged, indent=2, sort_keys=True) + "\n")
        if other_conflict:
            write(readme, agents_base + "B\n")
        if mutate is not None:
            mutate(root, merged)
        _save_ck(root, merged)
        merge_sha = commit_all(root, "sync: post-acceptance sync3 union merge (fixture)")
        if coverage:
            ck = _load_ck(root)
            ck["validator_amendments"] = list(ck.get("validator_amendments") or []) + [{
                "amendment_id": "SYNC3-COVERAGE", "commit_sha": merge_sha,
                "covered_commits": [],
                "code_reviewer_review_id": "REV-SYNC3-CR",
                "security_auditor_review_id": "REV-SYNC3-SA",
                "reason": "fixture sync3 coverage"}]
            ck["program_reviews"] = list(ck.get("program_reviews") or []) + [
                _review_record("REV-SYNC3-CR", None, "Code Reviewer", CR_UUID, merge_sha),
                _review_record("REV-SYNC3-SA", None, "Security Auditor", SA_UUID, merge_sha),
            ]
            _save_ck(root, ck)
            commit_all(root, "chore(execution): record SYNC3-COVERAGE (fixture)")
        return merge_sha

    def test_p_dec106_10_sync3_union_merge_green(self):
        self._sync3_union_merge(self.root)
        codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])

    def test_p_dec106_10b_sync3_without_coverage_lock_fires(self):
        self._sync3_union_merge(self.root, coverage=False)
        codes, _f = self._codes(strict=True)
        self.assertIn("VALIDATOR-LOCK", codes)
        self.assertNotIn("EVIL-MERGE", codes)

    def test_n_dec106_10a_sync3_novel_dist_blob_fails(self):
        def mutate(root, _doc):
            write(root / "internal/webui/dist/assets/chunk-shared.js", "novel\n")
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10b_sync3_validator_dropped_line_fails(self):
        def mutate(root, _doc):
            p = root / "scripts/validation/validate_active_implementation.py"
            txt = p.read_text(encoding="utf-8").replace('    ("GET", "/b"),\n', "")
            write(p, txt)
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10c_sync3_validator_novel_line_fails(self):
        def mutate(root, _doc):
            p = root / "scripts/validation/validate_active_implementation.py"
            write(p, p.read_text(encoding="utf-8") + "NOVEL = 1\n")
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10d_sync3_wrong_contract_const_fails(self):
        def mutate(root, _doc):
            p = root / "internal/admin/http/openapi_contract_test.go"
            write(p, p.read_text(encoding="utf-8").replace("= 280", "= 279"))
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10e_sync3_novel_contract_line_fails(self):
        def mutate(root, _doc):
            p = root / "internal/admin/http/openapi_contract_test.go"
            write(p, p.read_text(encoding="utf-8") + "func novel() {}\n")
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10f_sync3_non_allowlisted_conflict_fails(self):
        self._sync3_union_merge(self.root, other_conflict=True)
        self._assert_evil_merge()

    def test_n_dec106_10g_sync3_nonunion_checkpoints_fails(self):
        def mutate(_root, doc):
            doc["program_reviews"] = [
                r for r in doc["program_reviews"]
                if r["review_id"] != "REV-SYNC3-A-CR"]
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def _mutate_locale(self, root, fn):
        p = root / "web/console/src/i18n/locales/en.json"
        doc = json.loads(p.read_text(encoding="utf-8"))
        fn(doc)
        write(p, json.dumps(doc, indent=2, sort_keys=True) + "\n")

    def test_n_dec106_10h_sync3_locale_novel_value_fails(self):
        def mutate(root, _doc):
            self._mutate_locale(root, lambda d: d.update({"side.b": "NOVEL"}))
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10i_sync3_locale_dropped_key_fails(self):
        def mutate(root, _doc):
            self._mutate_locale(root, lambda d: d.pop("side.a"))
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def test_n_dec106_10j_sync3_locale_altered_shared_key_fails(self):
        def mutate(root, _doc):
            self._mutate_locale(root, lambda d: d.update({"app.title": "X"}))
        self._sync3_union_merge(self.root, mutate=mutate)
        self._assert_evil_merge()

    def _conflict_merge_history(self, root):
        """History with a checkpoints-conflict sync merge M: 0050 is
        accepted via slice-a (amendment A) and merged to main;
        slice-b holds 0055 IN_PROGRESS from the shared base plus
        amendment B; sync-merging main into slice-b conflicts on
        program-checkpoints.json and resolves by exact union.
        Returns (base_sha, m_sha)."""
        self._base_accepted_0049(root)
        base_sha = head_sha(root)
        git(root, "checkout", "-q", "-b", "slice-a")
        accept_chain(root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        self._append_ck_amendment(root, "ATTR-AMEND-A", "REV-ATTR-A-CR",
                                  "REV-ATTR-A-SA", "fixture-attr-a.txt")
        self._merge_into_main(root, "slice-a")
        a_sha = head_sha(root)
        git(root, "checkout", "-q", "-b", "slice-b", base_sha)
        _slice_impl(root, "TP-IMP-0055",
                    extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        self._append_ck_amendment(root, "ATTR-AMEND-B", "REV-ATTR-B-CR",
                                  "REV-ATTR-B-SA", "fixture-attr-b.txt")
        b_sha = head_sha(root)
        proc = subprocess.run(
            ["git", "-C", str(root), "-c", "user.name=Nguyễn Công Ben",
             "-c", "user.email=nben940665@gmail.com",
             "merge", "--no-ff", "main", "-m",
             "sync: ckpt union merge (attribution fixture)"],
            capture_output=True, text=True, timeout=120, env=ENV)
        self.assertNotEqual(0, proc.returncode, proc.stdout + proc.stderr)
        docs = {}
        for label, ref in (("p1", b_sha), ("p2", a_sha)):
            raw = subprocess.check_output(
                ["git", "-C", str(root), "show",
                 f"{ref}:{EXEC_REL}/program-checkpoints.json"], timeout=60)
            docs[label] = json.loads(raw.decode("utf-8"))
        merged = docs["p1"]
        for key, idf in (("program_reviews", "review_id"),
                         ("validator_amendments", "amendment_id")):
            have = {r[idf] for r in merged[key]}
            merged[key] = list(merged[key]) + [
                r for r in docs["p2"][key] if r[idf] not in have]
        _save_ck(root, merged)
        commit_all(root, "sync: ckpt union merge (attribution fixture)")
        return base_sha, head_sha(root)

    def _conflict_hits(self, findings, uid):
        return [f.line() for f in findings
                if "conflict path unattributed" in f.line() and uid in f.line()]

    # ---- N-DEC106-10B (TP-IMP-0063 amendment, Tech Lead ruling PAND-101)
    def test_n_dec106_10b_post_start_conflict_merge_attributed(self):
        _base, _m_sha = self._conflict_merge_history(self.root)
        _codes, findings = self._codes(strict=False)
        self.assertTrue(self._conflict_hits(findings, "TP-IMP-0055"),
                        [f.line() for f in findings])

    # ---- P-DEC106-10A
    def test_p_dec106_10a_pre_start_conflict_merge_not_attributed(self):
        _base, m_sha = self._conflict_merge_history(self.root)
        git(self.root, "checkout", "-q", "-b", "slice-c")
        _start_unit(self.root, "TP-IMP-0051")
        _slice_impl(self.root, "TP-IMP-0051")
        self.assertTrue(validator.git_is_ancestor(
            self.root, m_sha,
            self._unit_row("TP-IMP-0051")["starting_checkpoint_sha"]))
        _codes, findings = self._codes(strict=False)
        # The pre-start merge is not charged to 0051; it remains
        # correctly charged to 0055, whose start precedes it.
        self.assertEqual([], self._conflict_hits(findings, "TP-IMP-0051"))
        self.assertTrue(self._conflict_hits(findings, "TP-IMP-0055"),
                        [f.line() for f in findings])

    # ---- P-DEC106-10C (boundary: conflict merge == starting checkpoint)
    def test_p_dec106_10c_conflict_merge_at_start_not_attributed(self):
        _base, m_sha = self._conflict_merge_history(self.root)
        git(self.root, "checkout", "-q", "-b", "slice-c")
        _slice_impl(self.root, "TP-IMP-0051")
        self.assertEqual(
            m_sha, self._unit_row("TP-IMP-0051")["starting_checkpoint_sha"])
        _codes, findings = self._codes(strict=False)
        self.assertEqual([], self._conflict_hits(findings, "TP-IMP-0051"))
        self.assertTrue(self._conflict_hits(findings, "TP-IMP-0055"),
                        [f.line() for f in findings])

    def _sync_attribution_history(self, root, peer_bad_path=False):
        """Sync-merge attribution mirror of TP-IMP-0084/0085 (PAND-178):
        peer 0055 impls first; sync unit 0050 (smaller uid) forks from
        the peer impl commit with starting_checkpoint_sha pinned to the
        shared base (the TP-IMP-0084 shape: forked at the develop tip
        of its day, qualified_sha minted at a later sync merge), then
        sync-merges main BEFORE acceptance so the sync merge becomes
        qualified_sha and 0050's range start..qualified contains every
        0055 slice commit, with the peer impl commit as the topo-oldest
        commit of BOTH ranges (exact order-key tie, guaranteed by
        ancestry). Returns the peer impl sha."""
        self._base_accepted_0049(root)
        base_sha = head_sha(root)
        git(root, "checkout", "-q", "-b", "slice-peer")
        peer_paths = ["web/console/src/ui/tokens/b.ts"]
        if peer_bad_path:
            peer_paths.append("internal/storage/port/evil0055.go")
        peer_impl = _slice_impl(root, "TP-IMP-0055",
                                extra_impl={"TP-IMP-0055": peer_paths})
        git(root, "checkout", "-q", "-b", "slice-sync", peer_impl)
        row = _load_unit(root, "TP-IMP-0050")
        row["starting_checkpoint_sha"] = base_sha
        _save_unit(root, "TP-IMP-0050", row)
        _slice_impl(root, "TP-IMP-0050",
                    extra_impl={"TP-IMP-0050": ["internal/storage/port/sync0050.go"]})
        git(root, "checkout", "-q", "slice-peer")
        _slice_accept(root, "TP-IMP-0055", peer_impl, pr_counter=lambda: 57)
        self._merge_into_main(root, "slice-peer")
        git(root, "checkout", "-q", "slice-sync")
        git(root, "merge", "-q", "--no-ff", "main",
            "-m", "sync: merge develop into slice-sync (fixture)")
        sync_qualified = head_sha(root)
        _slice_accept(root, "TP-IMP-0050", sync_qualified, pr_counter=lambda: 58)
        self._merge_into_main(root, "slice-sync")
        return peer_impl

    # ---- P-DEC106-11 (PAND-178 attribution ordering)
    def test_p_dec106_11_sync_merge_peer_commits_attributed_to_peer(self):
        self._sync_attribution_history(self.root)
        _codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])

    # ---- N-DEC106-14 (PAND-178 attribution ordering, negative)
    def test_n_dec106_14_sync_merge_peer_bad_path_fails_under_peer(self):
        peer_impl = self._sync_attribution_history(self.root, peer_bad_path=True)
        _codes, findings = self._codes(strict=True)
        hits = [f.line() for f in findings
                if "internal/storage/port/evil0055.go" in f.line()
                and "exclusive commit" in f.line()]
        self.assertTrue(
            any(f"TP-IMP-0055 exclusive commit {peer_impl[:8]}" in h for h in hits),
            [f.line() for f in findings])
        self.assertFalse(
            any("TP-IMP-0050 exclusive" in h for h in hits),
            [f.line() for f in findings])

    # ---- P-DEC106-05
    def test_p_dec106_05_legacy_acceptance_history_compatible(self):
        # Legacy-style accepted 0048/0049 (writer grants kept, slice
        # fields null) plus a legacy-recorded amendment survive under
        # the v2 validator via dual-format transition lookup.
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0049"])
        for uid in ("TP-IMP-0048", "TP-IMP-0049"):
            row = self._unit_row(uid)
            self.assertEqual("TECHNICALLY_ACCEPTED_DELEGATED", row["lifecycle_state"])
            self.assertTrue(row["writer_grant_id"])
            self.assertIsNone(row["slice_branch"])
        vfile = self.root / "scripts/validation/validate_active_implementation.py"
        vfile.write_text(vfile.read_text(encoding="utf-8") + "# legacy amendment\n",
                         encoding="utf-8", newline="\n")
        amend_sha = commit_all(self.root, "fix(validation): legacy-recorded amendment")
        ck = _load_ck(self.root)
        ck["validator_amendments"] = list(ck.get("validator_amendments") or []) + [{
            "amendment_id": "LEGACY-AMD-1", "commit_sha": amend_sha,
            "code_reviewer_review_id": "REV-LEGACY-CR",
            "security_auditor_review_id": "REV-LEGACY-SA",
            "reason": "fixture legacy amendment"}]
        ck["program_reviews"] = list(ck.get("program_reviews") or []) + [
            _review_record("REV-LEGACY-CR", None, "Code Reviewer", CR_UUID, amend_sha),
            _review_record("REV-LEGACY-SA", None, "Security Auditor", SA_UUID, amend_sha),
        ]
        _save_ck(self.root, ck)
        commit_all(self.root, "chore(execution): record legacy amendment")
        codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])

    # ---- P-DEC106-06
    def test_p_dec106_06_wave_exit_gate_assurance_advancement(self):
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0058"],
                     assurance_advance={"TP-IMP-0058": ["RR-T04-SC-01"]})
        item = _load(self.root, "assurance/RR-T04-SC-01.json")
        self.assertEqual("REMEDIATED_AND_VERIFIED_W0_W5_PENDING_FOUNDER_ACCEPTANCE",
                         item["active_status"])
        rr001 = _load(self.root, "assurance/RR-001.json")
        self.assertEqual("BLOCKED", rr001["active_status"])
        self.assertEqual([], rr001["evidence_records"])
        codes, findings = self._codes(strict=True)
        self.assertEqual([], [f.line() for f in findings])
        # Derived view (in-process; CLI subprocess cannot use the
        # monkeypatched fixture anchors, by design).
        probe = validator.Ctx(self.root, "require", True)
        try:
            validator._load_state(probe)
            validator._compute_derived(probe, {})
            self.assertEqual("EXIT_GATE_ACCEPTED",
                             probe.derived_waves["W0"]["status"])
            self.assertIn("features_wave_gate_qualified",
                          probe.derived_coverage)
        finally:
            probe.cleanup()

    # ---- N-DEC106-01
    def test_n_dec106_01_unaccepted_slice_fails_strict(self):
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0049"])
        _slice_impl(self.root, "TP-IMP-0050")
        self._assert_code("UNACCEPTED-SLICE", strict=True)
        old = os.environ.get("GITHUB_EVENT_NAME")
        os.environ["GITHUB_EVENT_NAME"] = "push"
        os.environ["GITHUB_REF"] = "refs/heads/develop"
        try:
            self._assert_code("UNACCEPTED-SLICE")
        finally:
            if old is None:
                os.environ.pop("GITHUB_EVENT_NAME", None)
                os.environ.pop("GITHUB_REF", None)

    # ---- N-DEC106-02 (evil merge: validator silent reversion)
    def test_n_dec106_02_evil_merge_validator_reversion(self):
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0048"])
        git(self.root, "checkout", "-q", "-b", "slice-b")
        _slice_impl(self.root, "TP-IMP-0055",
                    extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        git(self.root, "checkout", "-q", "main")
        vfile = self.root / "scripts/validation/validate_active_implementation.py"
        vfile.write_text(vfile.read_text(encoding="utf-8") + "# develop validator advance\n",
                         encoding="utf-8", newline="\n")
        commit_all(self.root, "fix(validation): develop-side validator advance")
        git(self.root, "checkout", "-q", "slice-b")
        git(self.root, "merge", "-q", "--no-ff", "main",
            "-m", "sync: merge develop (evil ours resolution)")
        # Amend the merge commit tree: revert validator to B-side blob.
        vfile.write_text(vfile.read_text(encoding="utf-8").replace(
            "# develop validator advance\n", ""), encoding="utf-8", newline="\n")
        git(self.root, "add", "scripts/validation/validate_active_implementation.py")
        git(self.root, "commit", "-q", "--amend", "--no-edit")
        self._assert_code("EVIL-MERGE")

    # ---- N-DEC106-03 (evil merge: peer code clobber via -s ours)
    def test_n_dec106_03_evil_merge_peer_clobber(self):
        self._base_accepted_0049(self.root)
        base_sha = head_sha(self.root)
        git(self.root, "checkout", "-q", "-b", "slice-a")
        accept_chain(self.root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/security/peer.go"]})
        self._merge_into_main(self.root, "slice-a")
        git(self.root, "checkout", "-q", "-b", "slice-b", base_sha)
        _slice_impl(self.root, "TP-IMP-0055",
                    extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        git(self.root, "merge", "-q", "-s", "ours", "main",
            "-m", "sync: ours-strategy clobber merge")
        self._assert_code("EVIL-MERGE")

    # ---- N-DEC106-04 (evil merge: post-acceptance manual edit)
    def test_n_dec106_04_evil_merge_post_acceptance_edit(self):
        self._base_accepted_0049(self.root)
        base_sha = head_sha(self.root)
        git(self.root, "checkout", "-q", "-b", "slice-b")
        b_shas = accept_chain(self.root, ["TP-IMP-0055"],
                              extra_impl={"TP-IMP-0055": ["web/console/src/ui/tokens/b.ts"]})
        git(self.root, "checkout", "-q", "main")
        git(self.root, "checkout", "-q", "-b", "slice-a", base_sha)
        accept_chain(self.root, ["TP-IMP-0050"],
                     extra_impl={"TP-IMP-0050": ["internal/storage/port/a.go"]})
        self._merge_into_main(self.root, "slice-a")
        git(self.root, "checkout", "-q", "slice-b")
        git(self.root, "merge", "-q", "--no-ff", "main",
            "-m", "sync: post-acceptance merge with manual edit")
        bfile = self.root / "web/console/src/ui/tokens/b.ts"
        bfile.write_text(bfile.read_text(encoding="utf-8") + "// manual post-acceptance edit\n",
                         encoding="utf-8", newline="\n")
        git(self.root, "add", "web/console/src/ui/tokens/b.ts")
        git(self.root, "commit", "-q", "--amend", "--no-edit")
        self.assertIn("TP-IMP-0055", b_shas)
        self._assert_code("EVIL-MERGE")

    # ---- N-DEC106-05
    def test_n_dec106_05_post_acceptance_backdoor_unattributed(self):
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0048"])
        write(self.root / "internal/security/backdoor.go", "package security\n")
        commit_all(self.root, "feat: post-acceptance backdoor")
        self._assert_code("UNATTRIBUTED-COMMIT")

    # ---- N-DEC106-06
    def test_n_dec106_06_nonunit_pr_and_start_equality_evasions(self):
        # (a) standalone non-unit commit after qualification
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0048"])
        write(self.root / "internal/rogue.go", "package internal\n")
        commit_all(self.root, "feat: standalone non-unit commit")
        self._assert_code("UNATTRIBUTED-COMMIT")
        # (b) starting_checkpoint_sha == implementation_sha with a
        # non-execution payload in the impl commit
        root2 = self._fresh_copy()
        qualify_transition(root2)
        shas = accept_chain(root2, ["TP-IMP-0050"],
                            extra_impl={"TP-IMP-0050": ["internal/storage/port/x.go"]})
        row = _load_unit(root2, "TP-IMP-0050")
        row["starting_checkpoint_sha"] = shas["TP-IMP-0050"]
        _save_unit(root2, "TP-IMP-0050", row)
        commit_all(root2, "chore(execution): fixture start==impl evasion")
        self._assert_code("UNATTRIBUTED-COMMIT", root=root2)
        # (c) INDEPENDENT_REVIEW_PENDING with starting null
        root3 = self._fresh_copy()
        qualify_transition(root3)
        row3 = _load_unit(root3, "TP-IMP-0050")
        row3.update({"lifecycle_state": "INDEPENDENT_REVIEW_PENDING",
                     "starting_checkpoint_sha": None,
                     "implementer_agent_id": SE_UUID, "attempt": 1,
                     "writer_grant_id": None})
        row3.update(_slice_fields("TP-IMP-0050"))
        _save_unit(root3, "TP-IMP-0050", row3)
        commit_all(root3, "chore(execution): fixture null-start evasion")
        self._assert_code("LIFECYCLE", root=root3)

    # ---- N-DEC106-07
    def test_n_dec106_07_cross_slice_tampering_fails(self):
        # (a) 0055 slice edits 0050's shard and program-state
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0049"])
        git(self.root, "checkout", "-q", "-b", "slice-0055")

        def tamper(_uid, r):
            other = _load_unit(r, "TP-IMP-0050")
            other["title"] = other["title"] + " TAMPERED"
            _save_unit(r, "TP-IMP-0050", other)
            ps = _load_ps(r)
            ps["program_phase"] = "ACTIVE_IMPLEMENTATION_W0_W5"
            _save_ps(r, ps)
        _slice_impl(self.root, "TP-IMP-0055", impl_hook=tamper)
        self._assert_code("SLICE-ISOLATION")
        # (b) 0058 (gate) edits RR-001 (PERMANENTLY_BLOCKED)
        root2 = self._fresh_copy()
        qualify_transition(root2)

        def tamper_rr1(_uid, r, uid_holder={}):
            if _uid == "TP-IMP-0058":
                item = _load(r, "assurance/RR-001.json")
                item["active_status"] = "OPEN_UNVERIFIED_IN_PRODUCTION"
                _save(r, "assurance/RR-001.json", item)
        accept_chain(root2, ["TP-IMP-0058"], impl_hook=tamper_rr1)
        self._assert_code("SLICE-ISOLATION", root=root2)
        # (c) 0050 (non-gate) edits a gate-owned assurance shard
        root3 = self._fresh_copy()
        qualify_transition(root3)

        def tamper_cond(_uid, r):
            if _uid == "TP-IMP-0050":
                item = _load(r, "assurance/COND-PO-02.json")
                item["evidence_records"] = [{"sha": "x", "ref": "y"}]
                _save(r, "assurance/COND-PO-02.json", item)
        accept_chain(root3, ["TP-IMP-0050"], impl_hook=tamper_cond)
        self._assert_code("SLICE-ISOLATION", root=root3)

    # ---- N-DEC106-08
    def test_n_dec106_08_broad_refinement_and_tier_bypass(self):
        # (a) broad-prefix refinement
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0062"], extra_impl={
            "__refine__": {"TP-IMP-0062": {
                "unit_id": "TP-IMP-0062", "paths": ["internal/"],
                "reason": "fixture broad refinement", "approved_by": "Tech Lead"}}})
        self._assert_code("PATH-ATTRIBUTION")
        # (b) refinement without approved_by (SCHEMA)
        root2 = self._fresh_copy()
        qualify_transition(root2)
        accept_chain(root2, ["TP-IMP-0062"], extra_impl={
            "__refine__": {"TP-IMP-0062": {
                "unit_id": "TP-IMP-0062", "paths": ["internal/provider/catalog/"],
                "reason": "fixture refinement"}}})
        self._assert_code("SCHEMA", root=root2)
        # (c) sensitive actual-path change without tier escalation
        root3 = self._fresh_copy()
        qualify_transition(root3)
        accept_chain(root3, ["TP-IMP-0062"],
                     extra_impl={"TP-IMP-0062": ["internal/security/x.go"]})
        self._assert_code("TIER-ESCALATION", root=root3)

    # ---- N-DEC106-09
    def test_n_dec106_09_unaccept_reaccept_and_self_bundled(self):
        # (a) un-accept + tamper + re-accept cycle
        qualify_transition(self.root)
        shas = accept_chain(self.root, ["TP-IMP-0050"])
        row = _load_unit(self.root, "TP-IMP-0050")
        row["lifecycle_state"] = "IMPLEMENTATION_IN_PROGRESS"
        _save_unit(self.root, "TP-IMP-0050", row)
        _append_transition(self.root, "TP-IMP-0050",
                           "TECHNICALLY_ACCEPTED_DELEGATED",
                           "IMPLEMENTATION_IN_PROGRESS", shas["TP-IMP-0050"])
        commit_all(self.root, "chore(execution): fixture un-accept")
        write(self.root / "internal/storage/port/tamper.go", "package port\n")
        v2 = commit_all(self.root, "feat: tamper after un-accept (fixture)")
        _slice_accept(self.root, "TP-IMP-0050", v2, pr_counter=lambda: 59)
        self._assert_code("ZERO-CODE-DRIFT")
        # (b) self-bundled acceptance for >=0050
        root2 = self._fresh_copy()
        qualify_transition(root2)
        accept_chain(root2, ["TP-IMP-0050"], bundle_for=())
        # Rebuild bundle scenario manually on a second chain:
        root3 = self._fresh_copy()
        qualify_transition(root3)
        accept_chain(root3, ["TP-IMP-0049"])
        _start_unit(root3, "TP-IMP-0050")
        _slice_impl(root3, "TP-IMP-0050", bundle_accept=True)
        # Fix qualified/impl to the impl commit is impossible inside
        # it; the bundled shard already reads ACCEPTED at impl, which
        # is exactly the predicate(qualified) self-bundle shape once
        # the follow-up acceptance commit points qualified at impl.
        impl_sha = head_sha(root3)
        row3 = _load_unit(root3, "TP-IMP-0050")
        row3["implementation_sha"] = impl_sha
        row3["qualified_sha"] = impl_sha
        _save_unit(root3, "TP-IMP-0050", row3)
        commit_all(root3, "chore(execution): fixture post-bundle pointer fix")
        self._assert_code("ZERO-CODE-DRIFT", root=root3)

    # ---- N-DEC106-10
    def test_n_dec106_10_octopus_and_wrong_author_merges_fail(self):
        qualify_transition(self.root)
        accept_chain(self.root, ["TP-IMP-0048"])
        for br in ("side-1", "side-2"):
            git(self.root, "checkout", "-q", "-b", br, "main")
            write(self.root / f"internal/{br}.go", "package internal\n")
            commit_all(self.root, f"feat: {br} commit")
            git(self.root, "checkout", "-q", "main")
        git(self.root, "merge", "-q", "--no-ff", "side-1", "side-2",
            "-m", "Merge side-1 and side-2 (octopus)")
        self._assert_code("GIT-IDENTITY")
        root2 = self._fresh_copy()
        qualify_transition(root2)
        accept_chain(root2, ["TP-IMP-0048"])
        git(root2, "checkout", "-q", "-b", "side-x")
        write(root2 / "internal/x.go", "package internal\n")
        commit_all(root2, "feat: side commit")
        git(root2, "checkout", "-q", "main")
        git(root2, "merge", "-q", "--no-ff", "side-x",
            "-m", "Merge side-x (wrong author)", name="Wrong Person",
            email="wrong@example.com")
        self._assert_code("GIT-IDENTITY", root=root2)

    # ---- N-DEC106-11
    def test_n_dec106_11_sidecar_regressions_without_hooks(self):
        # (a) newly added .agents/skills bundle path
        write(self.root / ".agents/skills/new-bundle-skill/SKILL.md", "# skill\n")
        commit_all(self.root, "feat: new bundle skill (fixture)")
        self._assert_code("HYGIENE")
        # (b) staged runtime marker in index
        root2 = self._fresh_copy()
        marker = "<!-- BEGIN " + "MULTICA" + "-RUNTIME -->"
        write(root2 / "staged.txt", marker + "\n")
        git(root2, "add", "staged.txt")
        self._assert_code("HYGIENE", root=root2)
        # (c) transient sidecar added then deleted within the range
        root3 = self._fresh_copy()
        write(root3 / ".multica/tmp.json", "{}\n")
        commit_all(root3, "chore: transient sidecar (fixture)")
        (root3 / ".multica/tmp.json").unlink()
        commit_all(root3, "chore: remove transient sidecar (fixture)")
        self._assert_code("HYGIENE", root=root3)

    # ---- N-DEC106-12
    def test_n_dec106_12_ci_and_legacy_schema_regressions(self):
        # (a1) release workflow loses develop trigger
        rel = self.root / ".github/workflows/release-dry-run.yml"
        rel.write_text(rel.read_text(encoding="utf-8").replace(
            "branches: [main, develop]", "branches: [main]"), encoding="utf-8", newline="\n")
        self._assert_code("CI-INTEGRITY")
        # (a2) provenance guard dropped from attest job
        root2 = self._fresh_copy()
        rel2 = root2 / ".github/workflows/release-dry-run.yml"
        rel2.write_text(rel2.read_text(encoding="utf-8").replace(
            "    if: github.event_name == 'push' && github.ref == 'refs/heads/main'\n"
            "    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n"),
            encoding="utf-8", newline="\n")
        self._assert_code("CI-INTEGRITY", root=root2)
        # (b1) legacy active_writer_grant key reappears
        root3 = self._fresh_copy()
        ps = _load_ps(root3)
        ps["active_writer_grant"] = None
        _save_ps(root3, ps)
        commit_all(root3, "chore(execution): fixture legacy key")
        self._assert_code("SCHEMA", root=root3)
        # (b2) strict-int w6 zero violated by boolean false
        root4 = self._fresh_copy()
        ps4 = _load_ps(root4)
        ps4["verification_coverage_invariants"]["ac_w6_enterprise_certified"] = False
        _save_ps(root4, ps4)
        commit_all(root4, "chore(execution): fixture bool w6 counter")
        self._assert_code("EPISTEMIC-INTEGRITY", root=root4)
        # (c) retired monolith reintroduced
        root5 = self._fresh_copy()
        write(root5 / "docs/execution/teep-05/unit-lifecycle-ledger.json", "{}\n")
        self._assert_code("SCHEMA", root=root5)


if __name__ == "__main__":
    unittest.main()
