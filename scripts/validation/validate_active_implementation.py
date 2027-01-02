#!/usr/bin/env python3
"""Active implementation lifecycle validator — v2 sharded layout (DEC-106).

Fail-closed guard evaluation of docs/execution/teep-05/ (v2 sharded
state: program-state.json + program-checkpoints.json + per-unit
units/ and reviews/ shards + per-obligation assurance/ shards)
against the frozen TEEP-04/TEEP-05 oracles and live HEAD contracts,
under the DEC-106 native-Multica parallel-slice model: many
independent units may be in flight simultaneously on separate
pand-* slice branches, integrating into develop via --no-ff PR
merges. Pillars: schema/oracle parity over shards, W5B/W6 scope
exclusion, multi-slice lifecycle (DAG progression, SHA-bound
reviews, git-derived zero-code-drift via unique-transition search,
slice isolation), 3-way blob-OID evil-merge auditing, global
commit accountability, live contract compatibility (proto/OpenAPI/
migrations), assurance honesty (106 obligations), and portable
C-03 hygiene + CI zero-weakening. Stdlib-only Python; YAML is
parsed by Node's web/console `yaml` package via a read-only helper.

Usage:
  python3 validate_active_implementation.py [--repo-root PATH]
      [--format text|json] [--require-git | --allow-fixture-no-git]
      [--strict-integration-branch | --allow-in-flight]
Exit code 0 iff no findings. --strict-integration-branch fails any
in-flight unit with UNACCEPTED-SLICE (CI Stage 2 mode);
--allow-in-flight permits in-flight slices (local WIP checks).
Without an explicit flag, strict mode auto-activates on pushes to
develop/main and on pull_requests targeting main.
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
ANCHOR_PRE_DEC106 = "26dfadab2edca19ee65af97b38da2e613202bad8"
DEC100_NAME = "Nguyễn Công Ben"
DEC100_EMAIL = "nben940665@gmail.com"
EXEC_DIR = Path("docs/execution/teep-05")
PS_REL = "docs/execution/teep-05/program-state.json"
CKPT_REL = "docs/execution/teep-05/program-checkpoints.json"
LEGACY_REVIEW_REL = "docs/execution/teep-05/review-and-checkpoint-ledger.json"
LEGACY_UNIT_REL = "docs/execution/teep-05/unit-lifecycle-ledger.json"
MONOLITHS = ("unit-lifecycle-ledger.json", "review-and-checkpoint-ledger.json",
             "assurance-disposition-ledger.json")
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
# TP-IMP-0064 sanctioned admin operations (Tech Lead ruling, PAND-102):
# DOC-02 (02-SPEC-DOM-01-TO-03) normatively requires these three
# operations (BR-019-02 bulk onboarding, BR-022-02 migration advice,
# BR-023-01/02 license waivers), but they are absent from the frozen
# target admin-v1-target.yaml. _pillar4_openapi subtracts exactly this
# set from the invented-beyond-target set when label == "admin"; any
# other beyond-target operation still fails CONTRACT-COMPAT. The set
# is a known frozen-target gap: it does not satisfy the TP-IMP-0106
# HEAD == frozen-target equality limb, whose reconciliation inherits
# this sanctioned set through the same pillar.
SANCTIONED_ADMIN_OPS = {
    ("POST", "/admin/v1/deployments/bulk-onboard"),
    ("POST", "/admin/v1/models/{modelId}/advise-migration"),
    ("POST", "/admin/v1/models/{modelId}/license-waivers"),
    # TP-IMP-0067 conversation ops (Tech Lead ruling, PAND-105): admin
    # thread list/get/shred required by FEAT-130 crypto-shred surface,
    # absent from the frozen admin target. Exact registered ops only.
    ("GET", "/admin/v1/conversations"),
    ("GET", "/admin/v1/conversations/{threadId}"),
    ("DELETE", "/admin/v1/conversations/{threadId}"),
    # TP-IMP-0069 canary actions (Tech Lead ruling 01a29eac-5422-72a1-
    # afb6-478d7eec2e2d on PAND-107): POST /admin/v1/routes/{routeId}
    # with :promote-canary / :abort-canary colon actions required by
    # FEAT-027 (BR-027-02), absent from the frozen admin target.
    # Exact registered op only.
    ("POST", "/admin/v1/routes/{routeId}"),
    # TP-IMP-0070 breaker ops (Tech Lead ruling 01a2a06c-85cd-765d-
    # a6a6-865b3883af4a on PAND-108): POST /admin/v1/deployments/
    # {deploymentId} with :breaker-trip / :breaker-reset colon actions
    # plus GET breaker-status, required by FEAT-032 (BR-032-03),
    # absent from the frozen admin target. Exact registered ops only.
    ("POST", "/admin/v1/deployments/{deploymentId}"),
    ("GET", "/admin/v1/deployments/{deploymentId}/breaker-status"),
    # TP-IMP-0071 lease + calc-preview ops (Tech Lead ruling
    # 01a2a205-211e-7171-973a-f12a9e6b81de on PAND-109): GET
    # /admin/v1/budgets/{budgetId}/leases required by FEAT-037 and
    # POST /admin/v1/finops:calc-preview required by FEAT-040, both
    # absent from the frozen admin target (which carries only the
    # slash form /admin/v1/finops/calc-preview, a different op).
    # Exact registered ops only.
    ("GET", "/admin/v1/budgets/{budgetId}/leases"),
    ("POST", "/admin/v1/finops:calc-preview"),
    # TP-IMP-0072 DOM-06 Part 2 ops (PAND-110): GET usage rollups /
    # receipts / variances plus POST receipts:generate / receipts:verify
    # required by FEAT-039 (watermarked hourly rollups), FEAT-042
    # (signed period seals), and FEAT-043 (invoice variance), absent
    # from the frozen admin target. Exact registered ops only.
    ("GET", "/admin/v1/usage/rollups"),
    ("GET", "/admin/v1/usage/receipts"),
    ("GET", "/admin/v1/usage/variances"),
    ("POST", "/admin/v1/usage/receipts:generate"),
    ("POST", "/admin/v1/usage/receipts:verify"),
    ("POST", "/admin/v1/usage/reconcile"),
    ("POST", "/admin/v1/usage/rollups:aggregate"),
    # TP-IMP-0073 DOM-07 cache ops (Tech Lead ruling
    # 01a2a58a-5fef-7c92-8a97-52ac74841d63 on PAND-111): POST
    # /admin/v1/cache:invalidate plus GET/POST
    # /admin/v1/cache/semantic/namespaces required by FEAT-044/045,
    # absent from the frozen admin target (GET
    # /admin/v1/cache/analytics is present there and needs no entry).
    # Exact registered ops only.
    ("POST", "/admin/v1/cache:invalidate"),
    ("GET", "/admin/v1/cache/semantic/namespaces"),
    ("POST", "/admin/v1/cache/semantic/namespaces"),
    # TP-IMP-0076 DOM-08 Part 2 ops (Tech Lead ruling
    # 01a2abbc-b208-7c46-8a13-81fc2650626d on PAND-114): GET
    # /admin/v1/settings/retention, POST /admin/v1/ops/retention/run,
    # and PUT|DELETE /admin/v1/settings/telemetry-exporters plus
    # POST /admin/v1/settings/telemetry-exporters/test required by
    # FEAT-050/051 (guarded collector presets, wired TTL reaping),
    # absent from the frozen admin target. Exact registered ops only.
    ("GET", "/admin/v1/settings/retention"),
    ("POST", "/admin/v1/ops/retention/run"),
    ("PUT", "/admin/v1/settings/telemetry-exporters"),
    ("DELETE", "/admin/v1/settings/telemetry-exporters"),
    ("POST", "/admin/v1/settings/telemetry-exporters/test"),
    # TP-IMP-0077 DOM-09 Part 2 ops (Tech Lead ruling
    # 01a2ad4f-aecd-774f-8df3-053670033b6c on PAND-115): GET|POST
    # /admin/v1/guardrails/connectors, PATCH|DELETE
    # /admin/v1/guardrails/connectors/{connectorId}, POST
    # /admin/v1/guardrails/connectors/{connectorId}/probe, POST
    # /admin/v1/guardrails/classification/validate, and GET
    # /admin/v1/security/incidents required by FEAT-054/056/057,
    # absent from the frozen admin target (templates/test are
    # present there and need no entry). Exact ops only.
    ("GET", "/admin/v1/guardrails/connectors"),
    ("POST", "/admin/v1/guardrails/connectors"),
    ("PATCH", "/admin/v1/guardrails/connectors/{connectorId}"),
    ("DELETE", "/admin/v1/guardrails/connectors/{connectorId}"),
    ("POST", "/admin/v1/guardrails/connectors/{connectorId}/probe"),
    ("POST", "/admin/v1/guardrails/classification/validate"),
    ("GET", "/admin/v1/security/incidents"),
    # TP-IMP-0078 DOM-23 ops (Tech Lead ruling
    # 01a2af86-1244-7807-b46f-556e1ea3ead1 on PAND-116): POST
    # /admin/v1/debug-capsules/recipient-key, POST|DELETE
    # /admin/v1/privacy/subjects/{subjectRef} (+/erase), POST
    # /admin/v1/legal-holds/{matterId}/release/approve, and POST
    # /admin/v1/legal-holds/{matterId}/archive required by
    # FEAT-134/135/137, absent from the frozen admin target (the
    # remaining capsule/hold ops are present there). Exact ops only.
    ("POST", "/admin/v1/debug-capsules/recipient-key"),
    ("DELETE", "/admin/v1/privacy/subjects/{subjectRef}"),
    ("POST", "/admin/v1/privacy/subjects/{subjectRef}/erase"),
    ("POST", "/admin/v1/legal-holds/{matterId}/release/approve"),
    ("POST", "/admin/v1/legal-holds/{matterId}/archive"),
    # TP-IMP-0079 DOM-11 Part 1 governance ops (Tech Lead ruling
    # 01a2b0fa-781f-7e5f-8e77-d20dd7b78124 on PAND-117): GET single
    # change-request, POST diff-preview / cancel, GET governance
    # status, POST fence-evaluate, and POST compliance-attestation
    # required by the LC-11 four-eyes queue and residency/BAA/ZDR
    # fence surface, absent from the frozen admin target. Exact ops
    # only.
    ("GET", "/admin/v1/change-requests/{requestId}"),
    ("POST", "/admin/v1/change-requests/{requestId}/diff-preview"),
    ("POST", "/admin/v1/change-requests/{requestId}/cancel"),
    ("GET", "/admin/v1/governance/status"),
    ("POST", "/admin/v1/governance/fence-evaluate"),
    ("POST", "/admin/v1/connections/{connectionId}/compliance-attestation"),
    # TP-IMP-0080 DOM-11 Part 2 ops (Tech Lead ruling
    # 01a2b457-fcda-7755-90ac-ecb1842096e6 on PAND-118): GET audit
    # partition seals, GET|PATCH organization compliance-profile,
    # and POST compliance evidence-pack verify required by
    # FEAT-070 (PG-010 seals explorer + O(1) anchor), FEAT-071
    # (EU AI Act ceiling/floor admin surface), and FEAT-072
    # (offline-verify parity), absent from the frozen admin target
    # (audit export, evidence-packs POST, and erasure-certificates
    # GET are present there and need no entry). Exact ops only.
    # This sanction is inherited by the TP-IMP-0106 HEAD == frozen-
    # target equality limb and does not satisfy it.
    # Amendment accounting: TPIMP0080-SANCTIONED-AUDIT-EVIDENCE-OPS
    # (program-checkpoints record; tuple delta at 0fd5528e).
    ("GET", "/admin/v1/audit-events/seals"),
    ("GET", "/admin/v1/organizations/{orgId}/compliance-profile"),
    ("PATCH", "/admin/v1/organizations/{orgId}/compliance-profile"),
    ("POST", "/admin/v1/compliance/evidence-packs/verify"),
    # TP-IMP-0090 notification ops (Tech Lead ruling
    # 01a2bf67-6ced-71cf-a2c8-55c62ab04256 on PAND-128): DOM-19 /
    # FEAT-112..114 normatively require these five operations
    # (AC-113-03 notification-channels inspection, AC-112-01..03
    # inbox state transitions beyond the frozen target's read-only
    # sub-action, AC-114-01/02 test ping, AC-114-01 dual-secret
    # rotation stage/promote), absent from the frozen admin-v1
    # target. Exact registered pairs only. This sanction is
    # inherited by the TP-IMP-0106 HEAD == frozen-target equality
    # limb and does not satisfy it.
    ("GET", "/admin/v1/notification-channels"),
    ("PATCH", "/admin/v1/notifications/inbox/{notificationId}"),
    ("POST", "/admin/v1/webhooks/{subscriptionId}/test-ping"),
    ("POST", "/admin/v1/webhooks/{subscriptionId}/signing-secret/rotate"),
    ("POST", "/admin/v1/webhooks/{subscriptionId}/signing-secret/promote"),
    # TP-IMP-0088 marketplace ops (Tech Lead ruling
    # 01a2bf71-cdcd-7772-ac77-8676f87901eb on PAND-126): FEAT-105/106/107
    # (LC-18) require calm disable, canary promotion, publisher
    # validation, org-owner review requests, and catalog yank, all
    # absent from the frozen admin-v1-target.yaml. Exact registered
    # ops only.
    ("POST", "/admin/v1/extensions/{installationId}/disable"),
    ("POST", "/admin/v1/extensions/{installationId}/canary/promote"),
    ("POST", "/admin/v1/marketplace/publisher/validate"),
    ("POST", "/admin/v1/marketplace/review-requests"),
    ("POST", "/admin/v1/marketplace/catalog/{packageId}/versions/{version}/yank"),
    # TP-IMP-0092 playground session revoke (Tech Lead addendum
    # ruling 01a2c3e6-99fb-793d-bc5d-f3556b3fb747 on PAND-130):
    # FEAT-124/PG-006 normatively requires server-side ephemeral-key
    # revocation (End Session / scope change / pagehide), absent
    # from the frozen admin-v1-target.yaml (which carries only the
    # session-create operation). Exact registered pair only. This
    # sanction is a known frozen-target gap: it does not satisfy
    # the TP-IMP-0106 HEAD == frozen-target equality limb, which
    # inherits the sanctioned set through the same pillar.
    ("POST", "/admin/v1/playground/sessions/{sessionId}/revoke"),
    # PAND-179 device-flow approve (Tech Lead ruling
    # 01a2d112-8c80-7634-8eb1-ad81607d50a3 on PAND-179): FEAT-118
    # RFC 8628 completion requires a user-decision recording
    # operation; the frozen target carries only authorize/token.
    # Cookie-session + step-up + token:write fences identical to
    # PAT mint. Exact registered pair only.
    ("POST", "/admin/v1/auth/device/approve"),
}
# TP-IMP-0066 sanctioned dataplane operations (Tech Lead ruling, PAND-104):
# the ratified TP-IMP-0066 spec normatively requires these three
# operations (FEAT-002 top-level vendor SDK endpoints: POST
# /v1beta/models/{model}:{action} and POST /v1beta/interactions;
# FEAT-008 specialized endpoint: POST /v1/decisions), but they are
# absent from the frozen target dataplane-v1-target.yaml, which carries
# only per-action /v1beta/models/{model}:<action> paths.
# _pillar4_openapi subtracts exactly this set from the
# invented-beyond-target set when label == "dataplane"; any other
# beyond-target operation still fails CONTRACT-COMPAT. The set is a
# known frozen-target gap: it does not satisfy the TP-IMP-0106
# HEAD == frozen-target equality limb, whose reconciliation inherits
# this sanctioned set through the same pillar.
SANCTIONED_DATAPLANE_OPS = {
    ("POST", "/v1/decisions"),
    ("POST", "/v1beta/interactions"),
    ("POST", "/v1beta/models/{model}:{action}"),
    # TP-IMP-0081 resumable upload ops (Tech Lead ruling
    # 01a2b0ff-8ad1-72d5-992f-3ecfa2d5113f on PAND-119): DOM-21 §2.1
    # normatively requires the resumable /v1/uploads session surface
    # (create/append-chunk/complete), but those three operations are
    # absent from the frozen target dataplane-v1-target.yaml. Exact
    # registered triples only; _pillar4_openapi subtracts exactly this
    # set when label == "dataplane" (same pillar as above).
    ("POST", "/v1/uploads"),
    ("PUT", "/v1/uploads/{fileId}/chunks"),
    ("POST", "/v1/uploads/{fileId}/complete"),
    # TP-IMP-0083 async video cancel/content ops (Tech Lead ruling
    # 01a2ba50-86d9-7333-b28f-427965662955 on PAND-121): DOM-21 §2.4
    # normatively requires POST /v1/videos/{videoId}/cancel and
    # GET /v1/videos/{videoId}/content (LC-08 video lifecycle,
    # AC-128-02/06), but those two operations are absent from the
    # frozen target dataplane-v1-target.yaml (which carries only
    # POST /v1/videos, GET /v1/videos/{videoId}, and
    # DELETE /v1/videos/{videoId}). Exact registered pairs only;
    # _pillar4_openapi subtracts exactly this set when
    # label == "dataplane" (same pillar as above).
    ("POST", "/v1/videos/{videoId}/cancel"),
    ("GET", "/v1/videos/{videoId}/content"),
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
BROAD_REFINEMENT_PREFIXES = {
    "internal/", "db/", "docs/", "web/", "scripts/", "cmd/", "proto/",
    "openapi/",
}
# Split literals (canary-style): committed sources must not contain
# the runtime marker as contiguous text, or the C-03 hook and this
# validator's own history grep reject them.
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
SLICE_BRANCH_RE = re.compile(r"^pand-[a-z0-9][a-z0-9._/-]*$")
ISSUE_KEY_RE = re.compile(r"^PAND-\d+$")
UUID_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")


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
    """json.loads rejecting duplicate object keys (fail-closed)."""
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
    """Every ledger SHA must be 40 lowercase hex before any git use
    (argv-list execution bounds the class to git option/revspec
    injection). None is permitted here; required-field presence is
    enforced separately by lifecycle rules."""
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


def unit_num(uid: str) -> int:
    m = re.fullmatch(r"TP-IMP-(\d{4})", uid or "")
    return int(m.group(1)) if m else -1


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
    if not _sha40(sha):
        return False
    rc, _, _ = run_git(root, ["cat-file", "-e", f"{sha}^{{commit}}"])
    return rc == 0


def git_is_ancestor(root: Path, a: str, b: str) -> bool:
    if not (_sha40(a) and _sha40(b)):
        return False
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


def git_parents(root: Path, commit: str) -> list[str]:
    _, out, _ = run_git(root, ["rev-list", "--parents", "-n", "1", commit])
    parts = out.split()
    return parts[1:] if len(parts) >= 1 else []


def git_commit_files(root: Path, commit: str) -> list[str]:
    """Files changed by a non-merge commit (vs its first parent)."""
    rc, out, _ = run_git(root, ["diff-tree", "--no-commit-id", "-r", "--name-only", commit])
    return [ln for ln in out.splitlines() if ln.strip()] if rc == 0 else []


def git_tree_of(root: Path, commit: str) -> str:
    _, out, _ = run_git(root, ["rev-parse", f"{commit}^{{tree}}"])
    return out.strip()


def git_merge_tree(root: Path, p1: str, p2: str) -> tuple[int, str]:
    rc, out, _ = run_git(root, ["merge-tree", "--write-tree", p1, p2], timeout=300)
    first = out.splitlines()[0].strip() if out.splitlines() else ""
    return rc, first


def _merge_tree_full(root: Path, p1: str, p2: str):
    rc, out, _ = run_git(root, ["merge-tree", "--write-tree", p1, p2], timeout=300)
    lines = out.splitlines()
    tree_oid = lines[0].strip() if lines else ""
    conflicted: list[str] = []
    for ln in lines[1:]:
        mo = re.match(r"^\d{6} [0-9a-f]{40} [123]\t(.+)$", ln)
        if mo and mo.group(1) not in conflicted:
            conflicted.append(mo.group(1))
    return rc, tree_oid, conflicted


def _tree_entries(root: Path, treeish: str):
    rc, out, _ = run_git(root, ["ls-tree", "-r", treeish])
    if rc != 0:
        return None
    entries = {}
    for ln in out.splitlines():
        meta, _, path = ln.partition("\t")
        parts = meta.split()
        if len(parts) == 3 and path:
            entries[path] = (parts[0], parts[2])
    return entries


def _json_doc_at(root: Path, ref: str, rel: str):
    raw = git_show_bytes(root, ref, rel)
    if raw is None:
        return None
    try:
        doc = strict_json_loads(raw.decode("utf-8"))
    except (ValueError, UnicodeDecodeError):
        return None
    return doc if isinstance(doc, dict) else None


CKPT_UNION_ARRAYS = (("program_reviews", "review_id"),
                     ("validator_amendments", "amendment_id"),
                     ("program_findings", "finding_id"))


SYNC_UNION_EXCUSED_EXACT = frozenset({
    CKPT_REL,
    "scripts/validation/validate_active_implementation.py",
    "scripts/validation/test_validate_active_implementation.py",
    "internal/admin/http/openapi_contract_test.go",
})
SYNC_UNION_DIST_PREFIX = "internal/webui/dist/"
SYNC_UNION_VALIDATOR_PATHS = (
    "scripts/validation/validate_active_implementation.py",
    "scripts/validation/test_validate_active_implementation.py",
)
SYNC_UNION_CONTRACT_PATH = "internal/admin/http/openapi_contract_test.go"
SYNC_UNION_LOCALE_PREFIX = "web/console/src/i18n/locales/"
SYNC_UNION_LOCALE_SUFFIX = ".json"
_ROUTE_CONST_RE = re.compile(r"^\s*const\s+expectedRoutes\s*=\s*(\d+)\s*$")


def _sync_union_locale_path(path: str) -> bool:
    return (path.startswith(SYNC_UNION_LOCALE_PREFIX)
            and path.endswith(SYNC_UNION_LOCALE_SUFFIX))


def _sync_union_excused(path: str) -> bool:
    return (path in SYNC_UNION_EXCUSED_EXACT
            or path.startswith(SYNC_UNION_DIST_PREFIX)
            or _sync_union_locale_path(path))


def _lines_at(root: Path, ref: str, rel: str):
    raw = git_show_bytes(root, ref, rel)
    if raw is None:
        return None
    try:
        return raw.decode("utf-8").splitlines()
    except UnicodeDecodeError:
        return None


def _three_way_line_union(base_lines, p1_lines, p2_lines):
    """Mechanical line-multiset union against base: base lines minus
    each side's removals plus each side's additions (counts floored
    at zero). A line dropped or invented by the resolution fails."""
    from collections import Counter
    cb, c1, c2 = Counter(base_lines), Counter(p1_lines), Counter(p2_lines)
    expected = {}
    for line in set(cb) | set(c1) | set(c2):
        n = (cb[line] - max(cb[line] - c1[line], 0)
             - max(cb[line] - c2[line], 0)
             + max(c1[line] - cb[line], 0) + max(c2[line] - cb[line], 0))
        if n > 0:
            expected[line] = n
    return expected


def _line_multiset(lines) -> dict:
    from collections import Counter
    return {line: n for line, n in Counter(lines).items() if n > 0}


def _ckpt_union_resolution_ok(root: Path, m: str, p1: str, p2: str,
                              base: str, mt_tree: str, conflict_paths) -> bool:
    """Narrow post-acceptance sync exception: merge-tree conflicts
    only on the excused sync paths (program-checkpoints.json, the two
    validator files, the OpenAPI contract test, generated
    internal/webui/dist/**), every non-excused path byte-equals the
    merge-tree result, each append-only checkpoints array in the
    resolved tree is the exact union of both parents' entries (deep
    equality per ID, no duplicates/gaps/inventions), every other
    top-level key follows the per-key 3-way result against base, and
    each excused class resolves mechanically against both parents
    with no novel content: dist blobs equal a parent's blob (or
    absence), validator lines equal the 3-way line-multiset union,
    the contract test stripped of comments/expectedRoutes equals
    the 3-way union with N_m == N_p1 + N_p2 - N_base, and console
    locale JSONs equal the per-key 3-way union (a key changed on
    exactly one side takes that side's value, a key changed on both
    sides must equal a parent value, no invented or dropped keys).
    VALIDATOR-LOCK is not discharged by this exception."""
    conflicts = set(conflict_paths)
    if not conflicts or not all(_sync_union_excused(p) for p in conflicts):
        return False
    want = _tree_entries(root, mt_tree)
    got = _tree_entries(root, m)
    if want is None or got is None:
        return False
    for path in set(want) | set(got):
        if path in conflicts:
            continue
        if got.get(path) != want.get(path):
            return False
    # Generated dist: every path's merged state must be a parent's state.
    p1_entries = _tree_entries(root, p1)
    p2_entries = _tree_entries(root, p2)
    if p1_entries is None or p2_entries is None:
        return False
    if any(p.startswith(SYNC_UNION_DIST_PREFIX) for p in conflicts):
        dist_paths = {p for p in set(got) | set(p1_entries) | set(p2_entries)
                      if p.startswith(SYNC_UNION_DIST_PREFIX)}
        for path in dist_paths:
            if got.get(path) not in (p1_entries.get(path), p2_entries.get(path)):
                return False
    # Locked validator files: exact 3-way line-multiset union.
    for rel in SYNC_UNION_VALIDATOR_PATHS:
        if rel not in conflicts:
            continue
        bl = _lines_at(root, base, rel)
        l1 = _lines_at(root, p1, rel)
        l2 = _lines_at(root, p2, rel)
        lm = _lines_at(root, m, rel)
        if bl is None or l1 is None or l2 is None or lm is None:
            return False
        if _line_multiset(lm) != _three_way_line_union(bl, l1, l2):
            return False
    # Contract test: stripped 3-way union + additive route const.
    if SYNC_UNION_CONTRACT_PATH in conflicts:
        sides = {}
        counts = {}
        for label, ref in (("base", base), ("p1", p1), ("p2", p2), ("m", m)):
            lines = _lines_at(root, ref, SYNC_UNION_CONTRACT_PATH)
            if lines is None:
                return False
            consts = [int(mo.group(1)) for ln in lines
                      if (mo := _ROUTE_CONST_RE.match(ln))]
            if len(consts) != 1:
                return False
            counts[label] = consts[0]
            sides[label] = [ln for ln in lines
                            if not ln.lstrip().startswith("//")
                            and not _ROUTE_CONST_RE.match(ln)]
        if counts["m"] != counts["p1"] + counts["p2"] - counts["base"]:
            return False
        if _line_multiset(sides["m"]) != _three_way_line_union(
                sides["base"], sides["p1"], sides["p2"]):
            return False
    # Console locales: per-key 3-way JSON union, no novel content.
    # A file absent at base is the empty catalog; absent elsewhere
    # fails. Every key of any side must survive in the merge with
    # the value its changing side(s) dictate (see docstring).
    for rel in sorted(p for p in conflicts if _sync_union_locale_path(p)):
        ldocs = {}
        for label, ref in (("base", base), ("p1", p1), ("p2", p2),
                           ("m", m)):
            doc = _json_doc_at(root, ref, rel)
            if doc is None:
                if label == "base":
                    doc = {}
                else:
                    return False
            ldocs[label] = doc
        lb, l1, l2, lm = (ldocs["base"], ldocs["p1"], ldocs["p2"],
                          ldocs["m"])
        miss = object()
        for key in set(lb) | set(l1) | set(l2) | set(lm):
            vb = lb.get(key, miss)
            v1 = l1.get(key, miss)
            v2 = l2.get(key, miss)
            vm = lm.get(key, miss)
            if vm is miss:
                return False
            if v1 is miss and v2 is miss:
                return False
            if v1 == v2:
                if vm != v1:
                    return False
            elif v1 == vb:
                if vm != v2:
                    return False
            elif v2 == vb:
                if vm != v1:
                    return False
            elif vm != v1 and vm != v2:
                return False
    docs = {k: _json_doc_at(root, ref, CKPT_REL)
            for k, ref in (("base", base), ("p1", p1), ("p2", p2), ("m", m))}
    if any(v is None for v in docs.values()):
        return False
    for key, idf in CKPT_UNION_ARRAYS:
        maps = []
        for side in ("p1", "p2"):
            arr = docs[side].get(key, [])
            if not isinstance(arr, list):
                return False
            mp = {}
            for e in arr:
                if not isinstance(e, dict) or not isinstance(e.get(idf), str):
                    return False
                if e[idf] in mp:
                    return False
                mp[e[idf]] = e
            maps.append(mp)
        for rid in set(maps[0]) & set(maps[1]):
            if maps[0][rid] != maps[1][rid]:
                return False
        union = {**maps[0], **maps[1]}
        arr_m = docs["m"].get(key, [])
        if not isinstance(arr_m, list):
            return False
        seen: set[str] = set()
        for e in arr_m:
            if not isinstance(e, dict) or not isinstance(e.get(idf), str):
                return False
            if e[idf] in seen or e[idf] not in union:
                return False
            if e != union[e[idf]]:
                return False
            seen.add(e[idf])
        if seen != set(union):
            return False
    missing = object()
    keys: set[str] = set()
    for d in docs.values():
        keys.update(d.keys())
    for key in keys - {k for k, _ in CKPT_UNION_ARRAYS}:
        b = docs["base"].get(key, missing)
        x1 = docs["p1"].get(key, missing)
        x2 = docs["p2"].get(key, missing)
        xm = docs["m"].get(key, missing)
        if x1 == x2:
            if xm != x1:
                return False
        elif x1 == b:
            if xm != x2:
                return False
        elif x2 == b:
            if xm != x1:
                return False
        else:
            return False
    return True


def effective_tips(root: Path) -> tuple[str, str]:
    """(tree_tip, pr_head): tree_tip is the checked-out HEAD;
    pr_head is HEAD^2 for a verified GitHub synthetic pull_request
    merge, else tree_tip (DEC-106 §5.1)."""
    head = git_head_sha(root)
    if not head:
        return head, head
    env = os.environ.get("GITHUB_EVENT_NAME", "")
    _, parents_out, _ = run_git(root, ["rev-list", "--parents", "-n", "1", "HEAD"])
    parts = parents_out.split()
    if env == "pull_request" and len(parts) == 3:
        _, fmt, _ = run_git(root, ["log", "-1", "--format=%cn%x00%ce%x00%s", "HEAD"])
        bits = fmt.rstrip("\n").split("\x00")
        if len(bits) == 3 and bits[0] == "GitHub" and bits[1] == "noreply@github.com" \
                and re.match(r"^Merge [0-9a-f]{40} into [0-9a-f]{40}$", bits[2]):
            # parts[0]=merge, parts[1]=HEAD^1 (base), parts[2]=HEAD^2 (PR head)
            return head, parts[2]
    return head, head


def _ancestry_ok(root: Path) -> bool:
    head = git_head_sha(root)
    if not head:
        return False
    chain = [ANCHOR_032E, ANCHOR_784A, ANCHOR_6D13, ANCHOR_57B2,
             ANCHOR_PRE_DEC106, head]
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
    def __init__(self, root: Path, git_mode: str, strict_integration=None):
        self.root = root
        self.git_mode = git_mode
        self.strict_integration = self._resolve_strict(strict_integration)
        self.findings: list[Finding] = []
        self.notes: list[str] = []
        self.git_ok = False
        self.tree_tip = ""
        self.pr_head = ""
        self.ps: dict = {}
        self.checkpoints: dict = {}
        self.units: dict[str, dict] = {}
        self.unit_reviews: dict[str, dict] = {}
        self.program_reviews: list = []
        self.program_findings: list = []
        self.amendments: list = []
        self.historical_checkpoints: list = []
        self.obligations: dict[str, dict] = {}
        self.fm: dict[str, dict] = {}
        self.yamls: dict = {}
        self.derived_coverage: dict = {}
        self.derived_waves: dict = {}
        self.acceptance_commit: dict[str, str] = {}
        self.amendment_records_r: dict[str, str] = {}
        self.exclusive_by_unit: dict[str, set] = {}
        self.merge_conflicts: dict[str, list] = {}
        self._yaml_cache = None
        self._tmpdir = None

    @staticmethod
    def _resolve_strict(explicit):
        if explicit is not None:
            return bool(explicit)
        event = os.environ.get("GITHUB_EVENT_NAME", "")
        if event == "push":
            ref = os.environ.get("GITHUB_REF", "")
            ref_name = os.environ.get("GITHUB_REF_NAME", "")
            return ref in ("refs/heads/develop", "refs/heads/main") \
                or ref_name in ("develop", "main")
        if event == "pull_request":
            return os.environ.get("GITHUB_BASE_REF", "") == "main"
        return False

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
        self._yaml_cache = {label: parsed.get(p) for label, p in zip(labels, paths)}
        return self._yaml_cache


def _load_json_at(ctx: Ctx, path: Path, rel: str, code: str = "SCHEMA"):
    if not path.is_file():
        ctx.add(code, rel, "execution state file missing")
        return None
    try:
        return strict_json_loads(path.read_text(encoding="utf-8"))
    except (ValueError, UnicodeDecodeError) as exc:
        ctx.add(code, rel, f"execution state unreadable or duplicate keys: {exc}")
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
    root = ctx.root
    # Retired monoliths must not exist in v2 layout (M-2).
    for name in MONOLITHS:
        if (root / EXEC_DIR / name).exists():
            ctx.add("SCHEMA", f"{EXEC_DIR}/{name}",
                    "retired monolithic v1 ledger must not exist in DEC-106 v2 layout")
    ps = _load_json_at(ctx, root / PS_REL, PS_REL)
    ctx.ps = ps if isinstance(ps, dict) else {}
    ck = _load_json_at(ctx, root / CKPT_REL, CKPT_REL)
    ctx.checkpoints = ck if isinstance(ck, dict) else {}
    ctx.program_reviews = ctx.checkpoints.get("program_reviews") or []
    ctx.program_findings = ctx.checkpoints.get("program_findings") or []
    ctx.amendments = ctx.checkpoints.get("validator_amendments") or []
    ctx.historical_checkpoints = ctx.checkpoints.get("historical_checkpoints") or []
    if not isinstance(ctx.program_reviews, list):
        ctx.program_reviews = []
    if not isinstance(ctx.program_findings, list):
        ctx.program_findings = []
    if not isinstance(ctx.amendments, list):
        ctx.amendments = []
    expected_units = [f"TP-IMP-{n:04d}" for n in range(48, 115)]
    for subdir, want_ids in (("units", expected_units), ("reviews", expected_units)):
        d = root / EXEC_DIR / subdir
        present = sorted(p.name for p in d.iterdir() if p.is_file()) if d.is_dir() else []
        want_names = sorted(f"{u}.json" for u in want_ids)
        if present != want_names:
            ctx.add("SCHEMA", f"{EXEC_DIR}/{subdir}",
                    f"shard inventory drift: {len(present)} files, expected exact 67 "
                    f"(missing={sorted(set(want_names)-set(present))[:4]}, "
                    f"stray={sorted(set(present)-set(want_names))[:4]})")
    for uid in expected_units:
        rel = f"{EXEC_DIR}/units/{uid}.json"
        doc = _load_json_at(ctx, root / rel, rel)
        if isinstance(doc, dict):
            if doc.get("unit_id") != uid:
                ctx.add("SCHEMA", rel,
                        f"filename stem != unit_id {doc.get('unit_id')!r}")
            ctx.units[uid] = doc
        rrel = f"{EXEC_DIR}/reviews/{uid}.json"
        rdoc = _load_json_at(ctx, root / rrel, rrel)
        if isinstance(rdoc, dict):
            if rdoc.get("unit_id") != uid:
                ctx.add("SCHEMA", rrel,
                        f"filename stem != unit_id {rdoc.get('unit_id')!r}")
            ctx.unit_reviews[uid] = rdoc
        else:
            ctx.unit_reviews[uid] = {}
    # assurance shards: exact 106 matching the TEEP-04 oracle.
    oracle = _oracle_obligation_ids(ctx)
    adir = root / EXEC_DIR / "assurance"
    apresent = sorted(p.name for p in adir.iterdir() if p.is_file()) if adir.is_dir() else []
    if oracle is not None:
        want_names = sorted(f"{o}.json" for o in oracle)
        if apresent != want_names:
            ctx.add("SCHEMA", f"{EXEC_DIR}/assurance",
                    f"assurance shard inventory drift: {len(apresent)} files, expected exact "
                    f"{len(oracle)} oracle obligations "
                    f"(missing={sorted(set(want_names)-set(apresent))[:4]}, "
                    f"stray={sorted(set(apresent)-set(want_names))[:4]})")
    for name in apresent:
        stem = name[:-5] if name.endswith(".json") else name
        rel = f"{EXEC_DIR}/assurance/{name}"
        doc = _load_json_at(ctx, adir / name, rel)
        if isinstance(doc, dict):
            if doc.get("obligation_id") != stem:
                ctx.add("SCHEMA", rel,
                        f"filename stem != obligation_id {doc.get('obligation_id')!r}")
            ctx.obligations[stem] = doc
    _load_frontmatter_units(ctx)


def _oracle_obligation_ids(ctx: Ctx):
    p = ctx.root / "docs/teep/04-specifications/data/residual-risks-and-assurance-ledger.json"
    try:
        doc = strict_json_loads(p.read_text(encoding="utf-8"))
        return sorted(i["id"] for i in doc.get("items", []))
    except (OSError, ValueError, UnicodeDecodeError, KeyError, AttributeError):
        return None


def _gate_qualified(ctx: Ctx) -> bool:
    gate = ctx.ps.get("lifecycle_transition_gate", {})
    return isinstance(gate, dict) and gate.get("status") == "QUALIFIED"


def _compute_derived(ctx: Ctx, milestone_waves: dict) -> None:
    """Live counters + wave statuses derived from unit shards (§4.2A)."""
    def fm_count(uid, key):
        return len(ctx.fm.get(uid, {}).get(key, []))
    auth_ids = [u for u in ctx.fm if wave_of(u) in AUTHORIZED_WAVES]
    def state_sum(states, key, waves=None):
        total = 0
        for uid, u in ctx.units.items():
            if u.get("lifecycle_state") in states and (
                    waves is None or wave_of(uid) in waves):
                total += fm_count(uid, key)
        return total
    cov = {
        "authorized_features_total": sum(fm_count(u, "features") for u in auth_ids),
        "features_unit_verified": state_sum(COMPLETED_PLUS_STATES, "features"),
        "features_integration_verified":
            state_sum({"TECHNICALLY_ACCEPTED_DELEGATED"}, "features"),
        "authorized_ac_total": sum(fm_count(u, "ac_ids") for u in auth_ids),
        "ac_unit_verified": state_sum(COMPLETED_PLUS_STATES, "ac_ids"),
        "ac_integration_verified":
            state_sum({"TECHNICALLY_ACCEPTED_DELEGATED"}, "ac_ids"),
        "ac_w6_enterprise_certified": 0,
        "authorized_ctv_implementing_total":
            sum(fm_count(u, "ctv_ids") for u in auth_ids),
        "ctv_unit_verified": state_sum(COMPLETED_PLUS_STATES, "ctv_ids", AUTHORIZED_WAVES),
        "ctv_integration_verified":
            state_sum({"TECHNICALLY_ACCEPTED_DELEGATED"}, "ctv_ids", AUTHORIZED_WAVES),
        "ctv_w6_enterprise_certified": 0,
    }
    for suffix, key in (("features", "features"), ("ac", "ac_ids"), ("ctv", "ctv_ids")):
        total_q = 0
        for wave in AUTHORIZED_WAVES:
            gate = ctx.units.get(WAVE_EXIT_GATES[wave], {})
            if gate.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
                total_q += sum(fm_count(u, key) for u in auth_ids if wave_of(u) == wave)
        cov[f"{suffix}_wave_gate_qualified"] = total_q
    ctx.derived_coverage = cov
    waves = {}
    for wave in [w for w, _, _ in WAVE_RANGES]:
        row = {"wave_id": wave}
        if wave not in AUTHORIZED_WAVES:
            row["status"] = "OUT_OF_SCOPE_UNSTARTED"
            row["exit_gate_qualified_sha"] = None
        else:
            gate_unit = ctx.units.get(WAVE_EXIT_GATES[wave], {})
            if gate_unit.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
                row["status"] = "EXIT_GATE_ACCEPTED"
                row["exit_gate_qualified_sha"] = gate_unit.get("qualified_sha")
            elif not _gate_qualified(ctx):
                row["status"] = ("AUTHORIZED_AWAITING_TRANSITION_GATE" if wave == "W0"
                                 else "AUTHORIZED_BLOCKED_ON_WAVE_DEPS")
                row["exit_gate_qualified_sha"] = None
            else:
                deps = milestone_waves.get(wave, {}).get("depends_on", [])
                def _acc(w, _g=WAVE_EXIT_GATES):
                    return ctx.units.get(_g[w], {}).get("lifecycle_state") == \
                        "TECHNICALLY_ACCEPTED_DELEGATED"
                row["status"] = ("AUTHORIZED_READY" if all(_acc(d) for d in deps)
                                 else "AUTHORIZED_BLOCKED_ON_WAVE_DEPS")
                row["exit_gate_qualified_sha"] = None
        waves[wave] = row
    ctx.derived_waves = waves


def _pillar1_schema_oracle(ctx: Ctx) -> None:
    ps_rel = PS_REL
    ps = ctx.ps
    if ps.get("schema") != "tanpopo/teep05-program-state-v2":
        ctx.add("SCHEMA", ps_rel,
                f"program-state schema {ps.get('schema')!r} != tanpopo/teep05-program-state-v2")
    if ps.get("workflow_mode") != "NATIVE_MULTICA_PARALLEL_SLICES_DEC_106":
        ctx.add("SCHEMA", ps_rel, "workflow_mode != NATIVE_MULTICA_PARALLEL_SLICES_DEC_106")
    # Forbidden legacy mutable keys (M-2).
    for key in ("active_writer_grant", "path_refinements",
                "migration_refinements", "verification_coverage"):
        if key in ps:
            ctx.add("SCHEMA", ps_rel, f"legacy v1 key {key!r} must not exist in program-state v2")
    pr = ps.get("cumulative_integration_pr", {}) or {}
    for key in ("last_verified_head_sha", "last_verified_ci_all_6_green"):
        if key in pr:
            ctx.add("SCHEMA", ps_rel,
                    f"legacy cumulative_integration_pr key {key!r} must not exist in v2")
    for wave, wrow in (ps.get("waves") or {}).items():
        for key in ("status", "exit_gate_qualified_sha", "exit_gate_qualified_at_utc"):
            if isinstance(wrow, dict) and key in wrow:
                ctx.add("SCHEMA", ps_rel,
                        f"legacy waves.{wave}.{key} must not exist in v2 (derived live)")
    want_decisions = {
        "repository_workflow": "DEC-099", "teep_01_03_ratification": "DEC-100",
        "scoped_security_maintenance": "DEC-101",
        "teep_04_formal_acceptance": "DEC-102",
        "teep_05_planning_authorization": "DEC-103",
        "teep_05_formal_acceptance": "DEC-104",
        "active_w0_w5_implementation_authorization": "DEC-105",
        "native_multica_parallel_workflow": "DEC-106",
    }
    if ps.get("governing_decisions") != want_decisions:
        ctx.add("SCHEMA", ps_rel, "governing_decisions != DEC-099..DEC-106 pinned mapping")
    want_anchors = {
        "dec_099_main_anchor_sha": "032e7d5d742134833abd0eb85aa262da8ea39d69",
        "rc9_baseline_sha": "ac9ae87a68f095203de82968ac5d08729e33a531",
        "teep_04_audited_sha": "cc6bedb7a0d2eeba61d57634fcb77a0e0081407c",
        "teep_04_accepted_merge_sha": "784a0c8e6f98ce467b1d809bec3e9aad6a0d2207",
        "teep_05_accepted_planning_sha": "6d13799b74c9114ccf7dd3fe3fc97cfa1f2acce0",
        "teep_05_accepted_merge_sha": "57b20aaa57233522eea63be796d2314323629c66",
        "teep_05_integration_pr": 54,
        "pre_dec_106_anchor_sha": "26dfadab2edca19ee65af97b38da2e613202bad8",
    }
    if ps.get("immutable_anchors") != want_anchors:
        ctx.add("SCHEMA", ps_rel, f"immutable_anchors drift: {ps.get('immutable_anchors')!r}")
    if ps.get("canonical_agent_ids") != CANONICAL_AGENT_IDS:
        ctx.add("SCHEMA", ps_rel, "canonical_agent_ids != pinned Multica agent UUIDs")
    if ps.get("authorizing_issue", {}).get("identifier") != "PAND-84":
        ctx.add("SCHEMA", ps_rel, "authorizing_issue.identifier != PAND-84")
    if ps.get("program_phase") not in (
            "SECTION_3_TRANSITION_PENDING_QUALIFICATION",
            "ACTIVE_IMPLEMENTATION_W0_W5"):
        ctx.add("SCHEMA", ps_rel, f"program_phase {ps.get('program_phase')!r} not in closed enum")
    # coverage invariants (strict-int totals + w6 zeros, M-2 fix).
    inv = ps.get("verification_coverage_invariants", {}) or {}
    _compute_derived(ctx, {})
    want_inv = {
        "authorized_features_total": ctx.derived_coverage.get("authorized_features_total"),
        "authorized_ac_total": ctx.derived_coverage.get("authorized_ac_total"),
        "authorized_ctv_implementing_total":
            ctx.derived_coverage.get("authorized_ctv_implementing_total"),
    }
    for field, exp in want_inv.items():
        got = inv.get(field)
        if not is_strict_int(got) or got != exp:
            ctx.add("COUNTERS", ps_rel,
                    f"verification_coverage_invariants.{field} {got!r} != recomputed {exp!r}")
    for field in ("ac_w6_enterprise_certified", "ctv_w6_enterprise_certified"):
        v = inv.get(field)
        if not is_strict_int(v) or v != 0:
            ctx.add("EPISTEMIC-INTEGRITY", ps_rel,
                    f"verification_coverage_invariants.{field} must be strict int 0 (got {v!r})")
    # checkpoints file shape + historical SHA validation.
    if ctx.checkpoints.get("schema") != "tanpopo/teep05-program-checkpoints-v1":
        ctx.add("SCHEMA", CKPT_REL,
                f"program-checkpoints schema {ctx.checkpoints.get('schema')!r} != tanpopo/teep05-program-checkpoints-v1")
    for ckpt in ctx.historical_checkpoints:
        if isinstance(ckpt, dict):
            _ledger_sha_ok(ctx, ckpt.get("commit_sha"), CKPT_REL,
                           f"historical_checkpoints[{ckpt.get('checkpoint_id')!r}].commit_sha")
            if ckpt.get("audited_sha") is not None:
                _ledger_sha_ok(ctx, ckpt.get("audited_sha"), CKPT_REL,
                               f"historical_checkpoints[{ckpt.get('checkpoint_id')!r}].audited_sha")
    _ledger_sha_ok(ctx, (ps.get("lifecycle_transition_gate") or {}).get("transition_sha"),
                   ps_rel, "lifecycle_transition_gate.transition_sha")
    # --- unit shard parity vs frozen frontmatter
    expected_ids = [f"TP-IMP-{n:04d}" for n in range(48, 115)]
    if sorted(ctx.units) != expected_ids:
        ctx.add("SCHEMA", f"{EXEC_DIR}/units",
                f"unit shard inventory drift: {len(ctx.units)} rows, expected TP-IMP-0048..0114 (67)")
    for uid in expected_ids:
        u = ctx.units.get(uid)
        fm = ctx.fm.get(uid)
        if u is None or fm is None:
            continue
        rel = f"{EXEC_DIR}/units/{uid}.json"
        if u.get("schema") != "tanpopo/teep05-unit-state-v2":
            ctx.add("SCHEMA", rel, f"{uid} schema != tanpopo/teep05-unit-state-v2")
        if u.get("oracle_planning_sha") != "57b20aaa57233522eea63be796d2314323629c66":
            ctx.add("SCHEMA", rel, f"{uid} oracle_planning_sha drift")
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
                ctx.add("ORACLE-PARITY", rel,
                        f"{uid} field {field!r} drift: shard {u.get(field)!r} != frozen frontmatter {want!r}")
                break
        for field in ("feature_count", "ac_count", "ctv_count",
                      "obligation_count", "attempt"):
            if field in u and not is_strict_int(u.get(field)):
                ctx.add("SCHEMA", rel, f"{uid} field {field!r} is not a strict int: {u.get(field)!r}")
        if u.get("lifecycle_state") not in LIFECYCLE_STATES:
            ctx.add("SCHEMA", rel,
                    f"{uid} lifecycle_state {u.get('lifecycle_state')!r} not in closed 10-state enum")
        if u.get("review_tier") not in REVIEW_TIERS:
            ctx.add("SCHEMA", rel, f"{uid} review_tier {u.get('review_tier')!r} not in closed enum")
    # --- static waves parity vs milestone oracle
    milestone = _load_json_at(
        ctx, ctx.root / "docs/teep/03-architecture/data/milestone-dependency-architecture.json",
        "docs/teep/03-architecture/data/milestone-dependency-architecture.json")
    ms_waves = {}
    if isinstance(milestone, dict):
        ms_waves = {w.get("wave_id"): w for w in milestone.get("waves", [])}
    for wave, ps_wave in (ps.get("waves", {}) or {}).items():
        if not isinstance(ps_wave, dict):
            continue
        ms = ms_waves.get(wave, {})
        checks = {
            "title": ms.get("title"),
            "depends_on_waves": list(ms.get("depends_on", [])),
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
    _compute_derived(ctx, ms_waves)


def _pillar2_scope_boundaries(ctx: Ctx) -> None:
    for n in range(108, 115):
        uid = f"TP-IMP-{n:04d}"
        rel = f"{EXEC_DIR}/units/{uid}.json"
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
            ctx.add("SCOPE-EXCLUSION", rel,
                    f"{uid} (W5B/W6) must stay OUT_OF_SCOPE_UNSTARTED: {bad}")
    b = ctx.ps.get("boundaries", {})
    if b.get("visual_identity_locked") is not False:
        ctx.add("W5B-BOUNDARY", PS_REL, "boundaries.visual_identity_locked must be false")
    if b.get("gate_rel_07") != "BLOCKED":
        ctx.add("W5B-BOUNDARY", PS_REL, "boundaries.gate_rel_07 must be BLOCKED")
    if b.get("w5b_started") is not False or b.get("w6_started") is not False:
        ctx.add("W5B-BOUNDARY", PS_REL, "boundaries w5b_started/w6_started must be false during W0-W5")
    if not is_strict_int(b.get("tags_count")) or b.get("tags_count") != 0:
        ctx.add("W5B-BOUNDARY", PS_REL, "boundaries.tags_count must be strict int 0")
    if b.get("founder_final_acceptance_granted") is not False:
        ctx.add("EPISTEMIC-INTEGRITY", PS_REL,
                "boundaries.founder_final_acceptance_granted must be false during PAND-84")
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
    pkg = _load_json_at(ctx, root / "web/console/package.json",
                        "web/console/package.json", "W5B-BOUNDARY")
    deps = {}
    if isinstance(pkg, dict):
        deps = {**(pkg.get("dependencies") or {}), **(pkg.get("devDependencies") or {})}
    for dep in ("@astryxdesign/core", "@astryxdesign/theme-neutral", "@astryxdesign/cli"):
        if dep not in deps:
            ctx.add("W5B-BOUNDARY", "web/console/package.json",
                    f"required transitional dependency {dep} missing")
    v1_schema = root / "schemas/tds-semantic-tokens-v1.schema.json"
    if v1_schema.is_file():
        doc = _load_json_at(ctx, v1_schema,
                            "schemas/tds-semantic-tokens-v1.schema.json", "W5B-BOUNDARY")
        const = None
        if isinstance(doc, dict):
            const = (((doc.get("properties") or {}).get("visual_identity_locked") or {}).get("const"))
        if const is not False:
            ctx.add("W5B-BOUNDARY", "schemas/tds-semantic-tokens-v1.schema.json",
                    "visual_identity_locked.const must be false")
    contract = root / "web/console/src/ui/tokens/tds-tokens.contract.json"
    if contract.is_file():
        doc = _load_json_at(ctx, contract,
                            "web/console/src/ui/tokens/tds-tokens.contract.json", "W5B-BOUNDARY")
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
        if dossier in git_diff_paths(root, ANCHOR_57B2, ctx.tree_tip):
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
    return [e for e in (ctx.units.get(uid, {}).get("path_refinements") or [])
            if isinstance(e, dict)]


def _sensitive_overlap(path: str) -> bool:
    if path in SENSITIVE_EXACT:
        return True
    for s in SENSITIVE_PREFIXES:
        if path.startswith(s) or (path.endswith("/") and s.startswith(path)):
            return True
    return False


def _effective_tier(ctx: Ctx, uid: str, actual_files=()) -> str:
    u = ctx.units.get(uid, {})
    base = u.get("review_tier", "")
    if base != "STANDARD_REVIEW":
        return base
    for e in _refinements_for(ctx, uid):
        for p in e.get("paths", []) or []:
            if _sensitive_overlap(str(p)):
                return "REQUIRES_STRONG_REVIEW"
    for m in ctx.units.get(uid, {}).get("migration_refinements") or []:
        fn = str(m.get("filename", "")) if isinstance(m, dict) else ""
        if fn and _sensitive_overlap(f"db/migrations/sqlite/{fn}"):
            return "REQUIRES_STRONG_REVIEW"
    if any(_sensitive_overlap(str(p)) for p in actual_files):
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


def _find_unique_transition(ctx: Ctx, start_sha: str, paths: list[str], predicate):
    """H-3 unique-transition search: exacty one commit in
    start..tree_tip touching `paths` (full-history) whose predicate
    holds while every real parent's predicate fails. Returns the
    match list (caller asserts len == 1)."""
    if not _sha40(start_sha):
        return []
    rc, out, _ = run_git(ctx.root, ["log", "--full-history", "--format=%H",
                                    f"{start_sha}..{ctx.tree_tip}", "--", *paths])
    if rc != 0:
        return []
    matches = []
    for commit in [ln.strip() for ln in out.splitlines() if ln.strip()]:
        if not predicate(commit):
            continue
        parents = git_parents(ctx.root, commit)
        if all(not predicate(p) for p in parents):
            matches.append(commit)
    return matches


def _gate_pred(ctx: Ctx):
    def pred(commit):
        ps = _state_at_commit(ctx, commit, PS_REL)
        return isinstance(ps, dict) and \
            (ps.get("lifecycle_transition_gate") or {}).get("status") == "QUALIFIED"
    return pred


def _amendment_pred(ctx: Ctx, amendment_id: str):
    def _has(doc):
        return isinstance(doc, dict) and any(
            isinstance(a, dict) and a.get("amendment_id") == amendment_id
            for a in (doc.get("validator_amendments") or []))
    def pred(commit):
        return _has(_state_at_commit(ctx, commit, CKPT_REL)) or \
            _has(_state_at_commit(ctx, commit, LEGACY_REVIEW_REL))
    return pred


def _unit_accepted_pred(ctx: Ctx, uid: str):
    def pred(commit):
        doc = _state_at_commit(ctx, commit, f"{EXEC_DIR}/units/{uid}.json")
        if isinstance(doc, dict):
            return doc.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED"
        legacy = _state_at_commit(ctx, commit, LEGACY_UNIT_REL)
        if isinstance(legacy, dict):
            for row in legacy.get("units", []) or []:
                if isinstance(row, dict) and row.get("unit_id") == uid:
                    return row.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED"
        return False
    return pred


def _validate_review_record(ctx: Ctx, r, rel: str, implementer, by_id: dict):
    if not isinstance(r, dict):
        ctx.add("SCHEMA", rel, "review record is not an object")
        return
    by_id[r.get("review_id")] = r
    _ledger_sha_ok(ctx, r.get("reviewed_sha"), rel,
                   f"review {r.get('review_id')}.reviewed_sha")
    role = r.get("reviewer_role")
    if r.get("review_channel") != "MULTICA_SPECIALIST_ISSUE":
        ctx.add("REVIEW-INDEPENDENCE", rel,
                f"review {r.get('review_id')} channel {r.get('review_channel')!r} != "
                "MULTICA_SPECIALIST_ISSUE (native subagents are not independent gates)")
    if role not in ("Code Reviewer", "Security Auditor") or \
            r.get("reviewer_agent_id") != CANONICAL_AGENT_IDS.get(role or ""):
        ctx.add("REVIEW-INDEPENDENCE", rel,
                f"review {r.get('review_id')} reviewer_agent_id "
                f"{r.get('reviewer_agent_id')!r} is not the canonical {role} UUID")
    if implementer and r.get("reviewer_agent_id") == implementer:
        ctx.add("REVIEW-INDEPENDENCE", rel,
                f"review {r.get('review_id')} is a self-review (reviewer == implementer)")
    if r.get("read_only_attestation") is not True:
        ctx.add("REVIEW-INDEPENDENCE", rel,
                f"review {r.get('review_id')} lacks read_only_attestation=true")
    if not re.fullmatch(r"[0-9a-f]{64}", str(r.get("verdict_sha256") or "")):
        ctx.add("REVIEW-SHA-BINDING", rel,
                f"review {r.get('review_id')} verdict_sha256 is not a 64-hex digest")
    if not r.get("multica_issue_key") or not r.get("multica_comment_id"):
        ctx.add("REVIEW-SHA-BINDING", rel,
                f"review {r.get('review_id')} lacks multica_issue_key/multica_comment_id")
    if not is_strict_int(r.get("blocking_findings_remaining")):
        ctx.add("SCHEMA", rel,
                f"review {r.get('review_id')} blocking_findings_remaining is not a strict int")
    elif r.get("verdict") == "APPROVE" and r.get("blocking_findings_remaining") != 0:
        ctx.add("REVIEW-SHA-BINDING", rel,
                f"review {r.get('review_id')} APPROVE with blocking_findings_remaining="
                f"{r.get('blocking_findings_remaining')!r}")
    if r.get("verdict") not in ("APPROVE", "REQUEST_CHANGES"):
        ctx.add("SCHEMA", rel,
                f"review {r.get('review_id')} verdict {r.get('verdict')!r} not in closed enum")


def _pillar3_lifecycle(ctx: Ctx) -> None:
    units = ctx.units
    # --- per-state field requirements (adapted multi-slice)
    for uid, u in sorted(units.items()):
        rel = f"{EXEC_DIR}/units/{uid}.json"
        st = u.get("lifecycle_state")
        n = unit_num(uid)
        for sf in ("starting_checkpoint_sha", "implementation_sha", "qualified_sha"):
            _ledger_sha_ok(ctx, u.get(sf), rel, f"{uid}.{sf}")
        if st == "FOUNDER_ACCEPTED":
            ctx.add("EPISTEMIC-INTEGRITY", rel,
                    f"{uid} carries FOUNDER_ACCEPTED while founder_final_acceptance_granted "
                    "is false (autonomous FOUNDER_ACCEPTED is forbidden during PAND-84)")
        if u.get("founder_final_acceptance") is not False and st != "FOUNDER_ACCEPTED":
            ctx.add("SCHEMA", rel, f"{uid} founder_final_acceptance must be false")
        if u.get("w6_production_runtime_certified") is not False:
            ctx.add("EPISTEMIC-INTEGRITY", rel,
                    f"{uid} w6_production_runtime_certified must be false during W0-W5")
        if st in ADVANCED_STATES:
            if not _sha40(u.get("starting_checkpoint_sha")):
                ctx.add("LIFECYCLE", rel,
                        f"{uid} {st} requires a valid 40-hex starting_checkpoint_sha")
            if not u.get("implementer_agent_id"):
                ctx.add("LIFECYCLE", rel, f"{uid} {st} requires implementer_agent_id")
            if not is_strict_int(u.get("attempt")) or (u.get("attempt") or 0) < 1:
                ctx.add("LIFECYCLE", rel, f"{uid} {st} requires strict-int attempt >= 1")
        if n >= 50 and st in ADVANCED_STATES:
            if u.get("writer_grant_id") is not None:
                ctx.add("LIFECYCLE", rel,
                        f"{uid} post-DEC-106 advanced units must retire writer_grant_id (null)")
            sb = u.get("slice_branch")
            if not (isinstance(sb, str) and SLICE_BRANCH_RE.match(sb)):
                ctx.add("LIFECYCLE", rel,
                        f"{uid} requires slice_branch matching ^pand-[a-z0-9][a-z0-9._/-]*$ (got {sb!r})")
            ik = u.get("multica_issue_key")
            if not (isinstance(ik, str) and ISSUE_KEY_RE.match(ik)):
                ctx.add("LIFECYCLE", rel,
                        f"{uid} requires multica_issue_key matching ^PAND-\\d+$ (got {ik!r})")
            iid = u.get("multica_issue_id")
            if not (isinstance(iid, str) and UUID_RE.match(iid)):
                ctx.add("LIFECYCLE", rel,
                        f"{uid} requires UUID multica_issue_id (got {iid!r})")
            if st == "TECHNICALLY_ACCEPTED_DELEGATED":
                sp = u.get("slice_pr_number")
                if not is_strict_int(sp) or sp < 56:
                    ctx.add("LIFECYCLE", rel,
                            f"{uid} accepted slice requires strict-int slice_pr_number >= 56 (got {sp!r})")
        if n < 50:
            # Historical pre-DEC-106 units keep writer_grant verbatim
            # and slice fields null.
            if u.get("slice_branch") is not None or u.get("slice_pr_number") is not None:
                ctx.add("LIFECYCLE", rel,
                        f"{uid} pre-DEC-106 unit must preserve slice_branch/slice_pr_number null")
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
    # --- strict integration gate (C-1)
    if ctx.strict_integration:
        for uid, u in sorted(units.items()):
            if u.get("lifecycle_state") in IN_FLIGHT_STATES:
                ctx.add("UNACCEPTED-SLICE", f"{EXEC_DIR}/units/{uid}.json",
                        f"{uid} is {u.get('lifecycle_state')} on the integration branch; "
                        "standalone acceptance must land before strict integration validation passes")
    # --- transitions + reviews per unit shard
    all_reviews_by_id: dict = {}
    for uid, shard in sorted(ctx.unit_reviews.items()):
        rel = f"{EXEC_DIR}/reviews/{uid}.json"
        u = units.get(uid, {})
        prev_to = None
        seen_accepted_to = False
        for t in shard.get("transitions") or []:
            if not isinstance(t, dict):
                ctx.add("SCHEMA", rel, f"{uid} transition record is not an object")
                continue
            if t.get("unit_id") != uid:
                ctx.add("SCHEMA", rel,
                        f"transition unit_id {t.get('unit_id')!r} != shard {uid}")
            _ledger_sha_ok(ctx, t.get("commit_sha"), rel,
                           f"{uid} transition commit_sha")
            if prev_to is not None and t.get("from_state") != prev_to:
                ctx.add("LIFECYCLE", rel,
                        f"{uid} transition chain broken: {t.get('from_state')!r} != previous {prev_to!r}")
            if t.get("from_state") not in LIFECYCLE_STATES or \
                    t.get("to_state") not in LIFECYCLE_STATES:
                ctx.add("LIFECYCLE", rel, f"{uid} transition uses unknown lifecycle state")
            if prev_to == "TECHNICALLY_ACCEPTED_DELEGATED" \
                    and t.get("to_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
                ctx.add("ZERO-CODE-DRIFT", rel,
                        f"{uid} un-accept transition recorded "
                        f"({prev_to} -> {t.get('to_state')}); accepted units are terminal")
            if t.get("to_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
                if seen_accepted_to:
                    ctx.add("ZERO-CODE-DRIFT", rel,
                            f"{uid} has multiple acceptance transitions (re-accept cycle)")
                seen_accepted_to = True
            prev_to = t.get("to_state")
        if prev_to is not None and u.get("lifecycle_state") != prev_to:
            ctx.add("LIFECYCLE", rel,
                    f"{uid} transition chain ends at {prev_to!r} but shard state is "
                    f"{u.get('lifecycle_state')!r}")
        for r in shard.get("reviews") or []:
            if isinstance(r, dict) and r.get("unit_id") != uid:
                ctx.add("SCHEMA", rel,
                        f"review unit_id {r.get('unit_id')!r} != shard {uid}")
            _validate_review_record(ctx, r, rel, u.get("implementer_agent_id"),
                                    all_reviews_by_id)
        for f in shard.get("findings") or []:
            if isinstance(f, dict) and f.get("unit_id") != uid:
                ctx.add("SCHEMA", rel,
                        f"finding unit_id {f.get('unit_id')!r} != shard {uid}")
    # wave_gate shape: null for non-exit units; exit gates checked in reviews pass.
    for uid, shard in sorted(ctx.unit_reviews.items()):
        wg = shard.get("wave_gate")
        if uid not in WAVE_EXIT_GATES.values() and wg is not None:
            ctx.add("SCHEMA", f"{EXEC_DIR}/reviews/{uid}.json",
                    f"{uid} is not a wave exit gate; wave_gate must be null")
    # --- program reviews/findings (H-4)
    program_by_id: dict = {}
    for r in ctx.program_reviews:
        _validate_review_record(ctx, r, CKPT_REL, None, program_by_id)
    all_reviews_by_id.update(program_by_id)
    gate = ctx.ps.get("lifecycle_transition_gate", {}) or {}
    transition_sha = gate.get("transition_sha")
    if _gate_qualified(ctx):
        for label, rid in (("code_reviewer", gate.get("code_reviewer_review_id")),
                           ("security_auditor", gate.get("security_auditor_review_id"))):
            rec = program_by_id.get(rid) or all_reviews_by_id.get(rid)
            if not rec or rec.get("verdict") != "APPROVE" \
                    or rec.get("reviewed_sha") != transition_sha:
                ctx.add("REVIEW-SHA-BINDING", CKPT_REL,
                        f"gate {label} review {rid!r} is not an APPROVE bound to "
                        f"transition_sha {str(transition_sha)[:8]}")
        for f in ctx.program_findings:
            if isinstance(f, dict) and str(f.get("finding_id", "")).startswith("S3-"):
                _ledger_sha_ok(ctx, f.get("remediation_sha"), CKPT_REL,
                               f"program finding {f.get('finding_id')}.remediation_sha")
                ok = f.get("status") == "RESOLVED" and _sha40(f.get("remediation_sha")) \
                    and _sha40(transition_sha) and \
                    git_is_ancestor(ctx.root, f["remediation_sha"], transition_sha) \
                    if ctx.git_ok else f.get("status") == "RESOLVED"
                if not ok:
                    ctx.add("SCHEMA", CKPT_REL,
                            f"program finding {f.get('finding_id')} must be RESOLVED "
                            "at/before transition_sha")
    for amend in ctx.amendments:
        if isinstance(amend, dict):
            _ledger_sha_ok(ctx, amend.get("commit_sha"), CKPT_REL,
                           f"validator_amendment {amend.get('amendment_id')!r}.commit_sha")
            for cov_sha in amend.get("covered_commits") or []:
                _ledger_sha_ok(ctx, cov_sha, CKPT_REL,
                               f"validator_amendment {amend.get('amendment_id')!r}.covered_commits")
    # --- accepted-unit review binding
    for uid, u in sorted(units.items()):
        if u.get("lifecycle_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
            continue
        rel = f"{EXEC_DIR}/reviews/{uid}.json"
        qualified = u.get("qualified_sha")
        eff_tier = _effective_tier(ctx, uid)
        required_roles = TIER_ROLES.get(eff_tier, [])
        mine = [all_reviews_by_id.get(i) for i in (u.get("independent_review_ids") or [])]
        mine = [r for r in mine if isinstance(r, dict)]
        for role in required_roles:
            approves = [r for r in mine if r.get("reviewer_role") == role
                        and r.get("verdict") == "APPROVE" and r.get("reviewed_sha") == qualified]
            if not approves:
                ctx.add("REVIEW-SHA-BINDING", rel,
                        f"{uid} ({eff_tier}) lacks {role} APPROVE bound to exact qualified_sha "
                        f"{str(qualified)[:8]} (stale/partial reviews are invalid)")
            else:
                if ctx.git_ok and _sha40(qualified) and ctx.tree_tip and \
                        not git_is_ancestor(ctx.root, qualified, ctx.tree_tip):
                    ctx.add("REVIEW-SHA-BINDING", rel,
                            f"{uid} qualified_sha {str(qualified)[:8]} is not an ancestor "
                            "of the tree tip")
        for f in (ctx.unit_reviews.get(uid, {}).get("findings") or []):
            if not isinstance(f, dict) or f.get("severity") != "BLOCKING":
                continue
            _ledger_sha_ok(ctx, f.get("found_at_sha"), rel,
                           f"finding {f.get('finding_id')}.found_at_sha")
            _ledger_sha_ok(ctx, f.get("remediation_sha"), rel,
                           f"finding {f.get('finding_id')}.remediation_sha")
            if f.get("status") != "RESOLVED" or not f.get("remediation_sha"):
                ctx.add("REVIEW-SHA-BINDING", rel,
                        f"{uid} BLOCKING finding {f.get('finding_id')} is not RESOLVED "
                        "with remediation_sha")
                continue
            if ctx.git_ok and _sha40(f.get("found_at_sha")) and _sha40(f.get("remediation_sha")):
                if not git_is_ancestor(ctx.root, f["found_at_sha"], f["remediation_sha"]):
                    ctx.add("REVIEW-SHA-BINDING", rel,
                            f"{uid} finding {f.get('finding_id')} remediation_sha precedes found_at_sha")
                if _sha40(qualified) and not git_is_ancestor(ctx.root, f["remediation_sha"], qualified):
                    ctx.add("REVIEW-SHA-BINDING", rel,
                            f"{uid} finding {f.get('finding_id')} remediation is not "
                            "covered by the final qualified_sha approvals")
    # --- DAG progression (preserved)
    for uid, u in sorted(units.items()):
        if u.get("lifecycle_state") not in DEP_CHECK_STATES:
            continue
        fm = ctx.fm.get(uid, {})
        for dep in fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []:
            if dep == "TP-IMP-0046":
                continue
            dep_state = units.get(dep, {}).get("lifecycle_state")
            if dep_state != "TECHNICALLY_ACCEPTED_DELEGATED":
                ctx.add("DAG-PROGRESSION", f"{EXEC_DIR}/units/{uid}.json",
                        f"{uid} is {u.get('lifecycle_state')} but dependency {dep} is "
                        f"{dep_state!r}, not TECHNICALLY_ACCEPTED_DELEGATED")
                break
    _pillar3_zero_drift(ctx)
    # Tier escalation against actual changed files runs inside
    # _accountability_and_attribution (exclusive sets computed there).


def _dual_approved(ctx: Ctx, amend: dict, reviews_by_id: dict) -> bool:
    if not isinstance(amend, dict):
        return False
    sha = amend.get("commit_sha")
    cr = reviews_by_id.get(amend.get("code_reviewer_review_id"), {})
    sa = reviews_by_id.get(amend.get("security_auditor_review_id"), {})
    return (cr.get("verdict") == "APPROVE" and cr.get("reviewed_sha") == sha
            and cr.get("reviewer_role") == "Code Reviewer"
            and sa.get("verdict") == "APPROVE" and sa.get("reviewed_sha") == sha
            and sa.get("reviewer_role") == "Security Auditor")


def _pillar3_zero_drift(ctx: Ctx) -> None:
    if not ctx.git_ok or not ctx.tree_tip:
        return
    gate = ctx.ps.get("lifecycle_transition_gate", {})
    transition_sha = gate.get("transition_sha") if isinstance(gate, dict) else None
    if _gate_qualified(ctx):
        if transition_sha is not None:
            _ledger_sha_ok(ctx, transition_sha, PS_REL, "lifecycle_transition_gate.transition_sha")
        if not transition_sha or not _sha40(transition_sha) \
                or not git_object_present(ctx.root, str(transition_sha)):
            ctx.add("ZERO-CODE-DRIFT", PS_REL,
                    "gate QUALIFIED requires a resolvable transition_sha")
        else:
            matches = _find_unique_transition(
                ctx, str(transition_sha), [PS_REL], _gate_pred(ctx))
            if len(matches) != 1:
                ctx.add("ZERO-CODE-DRIFT", PS_REL,
                        f"qualification transition must have exactly 1 unique commit "
                        f"(found {len(matches)}) in {str(transition_sha)[:8]}..tree_tip")
            else:
                q = matches[0]
                drift = git_diff_paths(ctx.root, str(transition_sha), q, exclude_exec=True)
                if drift:
                    ctx.add("ZERO-CODE-DRIFT", PS_REL,
                            f"qualification commit range {str(transition_sha)[:8]}..{q[:8]} "
                            f"modifies non-execution paths: {drift[:5]}")
        _validator_lock(ctx, str(transition_sha) if _sha40(transition_sha) else "")
    # amendment recording commits R (dual-format, H-3 uniqueness)
    for amend in ctx.amendments:
        if not isinstance(amend, dict) or not _sha40(amend.get("commit_sha")):
            continue
        aid = amend.get("amendment_id")
        matches = _find_unique_transition(
            ctx, amend["commit_sha"], [CKPT_REL, LEGACY_REVIEW_REL],
            _amendment_pred(ctx, aid))
        if len(matches) != 1:
            ctx.add("ZERO-CODE-DRIFT", CKPT_REL,
                    f"validator_amendment {aid!r} recording commit must be unique "
                    f"(found {len(matches)}) after {str(amend['commit_sha'])[:8]}")
            continue
        r_commit = matches[0]
        ctx.amendment_records_r[aid] = r_commit
        drift = git_diff_paths(ctx.root, amend["commit_sha"], r_commit, exclude_exec=True)
        if drift:
            ctx.add("ZERO-CODE-DRIFT", CKPT_REL,
                    f"amendment {aid!r} recording range modifies non-execution paths: {drift[:5]}")
        post_dec106 = not git_is_ancestor(ctx.root, amend["commit_sha"], ANCHOR_PRE_DEC106) \
            if git_object_present(ctx.root, ANCHOR_PRE_DEC106) else False
        if post_dec106:
            touched = git_diff_paths(ctx.root, amend["commit_sha"], r_commit)
            if any(p != CKPT_REL for p in touched):
                ctx.add("ZERO-CODE-DRIFT", CKPT_REL,
                        f"post-DEC-106 amendment {aid!r} recording commit must touch ONLY "
                        f"{CKPT_REL}: {[p for p in touched if p != CKPT_REL][:5]}")
    # accepted units: unique A + slice isolation
    for uid, u in sorted(ctx.units.items()):
        if u.get("lifecycle_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
            continue
        qualified = u.get("qualified_sha")
        if not _sha40(qualified) or not git_object_present(ctx.root, str(qualified)):
            continue
        rel = f"{EXEC_DIR}/units/{uid}.json"
        pred = _unit_accepted_pred(ctx, uid)
        paths = [f"{EXEC_DIR}/units/{uid}.json"]
        if unit_num(uid) < 50:
            paths.append(LEGACY_UNIT_REL)
        if unit_num(uid) >= 50 and pred(str(qualified)):
            ctx.add("ZERO-CODE-DRIFT", rel,
                    f"{uid} self-bundled acceptance inside qualified_sha "
                    f"{str(qualified)[:8]} is forbidden post-DEC-106")
            continue
        matches = _find_unique_transition(ctx, str(qualified), paths, pred)
        if len(matches) != 1:
            ctx.add("ZERO-CODE-DRIFT", rel,
                    f"{uid} acceptance transition must be unique (found {len(matches)}) "
                    f"after qualified {str(qualified)[:8]}")
            continue
        a_commit = matches[0]
        ctx.acceptance_commit[uid] = a_commit
        drift = git_diff_paths(ctx.root, str(qualified), a_commit, exclude_exec=True)
        if drift:
            ctx.add("ZERO-CODE-DRIFT", rel,
                    f"{uid} post-review drift {str(qualified)[:8]}..{a_commit[:8]} modifies "
                    f"non-execution paths: {drift[:5]}")
        if unit_num(uid) >= 50:
            touched = git_diff_paths(ctx.root, str(qualified), a_commit)
            allowed = _allowed_exec_paths(ctx, uid)
            bad = [p for p in touched if p not in allowed]
            if bad:
                ctx.add("SLICE-ISOLATION", rel,
                        f"{uid} acceptance range touches paths outside its slice "
                        f"ownership: {bad[:5]}")


def _validator_lock(ctx: Ctx, transition_sha: str) -> None:
    if not _sha40(transition_sha):
        return
    reviews_by_id: dict = {}
    for r in ctx.program_reviews:
        if isinstance(r, dict):
            reviews_by_id[r.get("review_id")] = r
    for shard in ctx.unit_reviews.values():
        for r in shard.get("reviews") or []:
            if isinstance(r, dict):
                reviews_by_id[r.get("review_id")] = r
    # validate covered_commits ancestry once
    covered_ok: set[str] = set()
    for amend in ctx.amendments:
        if not isinstance(amend, dict):
            continue
        for cov in amend.get("covered_commits") or []:
            if _sha40(cov) and _sha40(amend.get("commit_sha")) and \
                    git_is_ancestor(ctx.root, cov, amend["commit_sha"]) and \
                    cov != amend["commit_sha"]:
                covered_ok.add(cov)
            else:
                ctx.add("VALIDATOR-LOCK", CKPT_REL,
                        f"amendment {amend.get('amendment_id')!r} covered_commits entry "
                        f"{cov!r} is not a valid ancestor of the amendment commit")
    amend_shas = {a.get("commit_sha") for a in ctx.amendments if isinstance(a, dict)}
    dual_shas = {a.get("commit_sha") for a in ctx.amendments
                 if isinstance(a, dict) and _dual_approved(ctx, a, reviews_by_id)}
    covered_dual: set[str] = set()
    for amend in ctx.amendments:
        if isinstance(amend, dict) and amend.get("commit_sha") in dual_shas:
            covered_dual.update(c for c in (amend.get("covered_commits") or [])
                                if c in covered_ok)
    rc, out, _ = run_git(ctx.root, ["log", "--format=%H", "--name-only",
                                    f"{transition_sha}..{ctx.tree_tip}"])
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
    for commit, paths in touches.items():
        locked = [p for p in paths if p.startswith(VALIDATOR_LOCK_PREFIXES)]
        if not locked:
            continue
        if commit in dual_shas or commit in covered_dual:
            continue
        ctx.add("VALIDATOR-LOCK", CKPT_REL,
                f"commit {commit[:8]} modifies validator paths {locked[:3]} after "
                "transition without a dual-approved validator_amendments record "
                f"(amendment commits={sorted(s[:8] for s in amend_shas if s)})")


def _blob_state(root: Path, treeish: str, path: str):
    """(mode, blob_oid) for path in treeish, or None when absent."""
    rc, out, _ = run_git(root, ["ls-tree", treeish, "--", path])
    if rc != 0 or not out.strip():
        return None
    parts = out.split()
    if len(parts) < 3:
        return None
    return (parts[0], parts[2])


def _changed_paths(root: Path, base: str, head: str) -> set:
    rc, out, _ = run_git(root, ["diff-tree", "-r", "--raw", "--no-commit-id", base, head])
    paths = set()
    if rc != 0:
        return paths
    for ln in out.splitlines():
        if "\t" in ln:
            paths.add(ln.rsplit("\t", 1)[1])
    return paths


def _audit_merge_commit(ctx: Ctx, m: str, p1: str, p2: str) -> None:
    root = ctx.root
    rc, out, _ = run_git(root, ["merge-base", "--all", p1, p2])
    bases = [ln.strip() for ln in out.splitlines() if ln.strip()] if rc == 0 else []
    if rc != 0 or len(bases) != 1:
        ctx.add("EVIL-MERGE", m,
                f"merge {m[:8]} has {len(bases)} merge bases (criss-cross or unrelated)")
        return
    base = bases[0]
    c1 = _changed_paths(root, base, p1)
    c2 = _changed_paths(root, base, p2)
    cm = _changed_paths(root, base, m)
    reviews_by_id: dict = {}
    for r in ctx.program_reviews:
        if isinstance(r, dict):
            reviews_by_id[r.get("review_id")] = r
    for shard in ctx.unit_reviews.values():
        for r in shard.get("reviews") or []:
            if isinstance(r, dict):
                reviews_by_id[r.get("review_id")] = r
    dual_cov = set()
    for amend in ctx.amendments:
        if isinstance(amend, dict) and _dual_approved(ctx, amend, reviews_by_id):
            dual_cov.add(amend.get("commit_sha"))
            dual_cov.update(amend.get("covered_commits") or [])
    conflicts = []
    for p in sorted(c1 | c2 | cm):
        in1, in2, inm = p in c1, p in c2, p in cm
        b_state = _blob_state(root, base, p)
        if not in1 and not in2:
            if inm:
                ctx.add("EVIL-MERGE", m,
                        f"path {p} changed by merge {m[:8]} though neither parent changed it")
                if p.startswith(VALIDATOR_LOCK_PREFIXES):
                    ctx.add("VALIDATOR-LOCK", m,
                            f"evil-merge touched locked validator path {p}")
            continue
        if in1 and in2:
            conflicts.append(p)
            if p.startswith(VALIDATOR_LOCK_PREFIXES) and m not in dual_cov:
                ctx.add("VALIDATOR-LOCK", m,
                        f"merge conflict on locked validator path {p} without a "
                        "dual-approved amendment covering this merge")
            continue
        parent_state = _blob_state(root, p1 if in1 else p2, p)
        merge_state = _blob_state(root, m, p)
        if merge_state != parent_state:
            ctx.add("EVIL-MERGE", m,
                    f"path {p} silently reverted/clobbered by merge {m[:8]} "
                    f"(merge blob {merge_state} != changed-parent blob {parent_state})")
    ctx.merge_conflicts[m] = conflicts
    # Post-acceptance clean-sync rule (C-6): if the merge brings in an
    # acceptance commit A that the base did not have, the merge tree
    # must equal the pure 3-way merge tree (no manual edits).
    brought_acceptance = False
    for uid, a_commit in ctx.acceptance_commit.items():
        if _sha40(a_commit) and git_is_ancestor(root, a_commit, m) \
                and not git_is_ancestor(root, a_commit, base):
            brought_acceptance = True
            break
    if brought_acceptance:
        rc2, tree_oid, conflict_paths = _merge_tree_full(root, p1, p2)
        if rc2 == 0:
            if tree_oid != git_tree_of(root, m):
                ctx.add("EVIL-MERGE", m,
                        f"post-acceptance merge {m[:8]} tree != pure merge-tree(P1,P2) "
                        "(manual conflict edits after review are forbidden)")
        elif not _ckpt_union_resolution_ok(root, m, p1, p2, base, tree_oid,
                                           conflict_paths):
            ctx.add("EVIL-MERGE", m,
                    f"post-acceptance merge {m[:8]} tree != pure merge-tree(P1,P2) "
                    "(manual conflict edits after review are forbidden)")


def _audit_merges(ctx: Ctx) -> None:
    """Merge-commit policy + 3-way blob-OID auditor (C-2/C-6/C-7)."""
    if not ctx.git_ok:
        return
    rc, out, _ = run_git(ctx.root, ["log", "--merges",
                                    "--format=%H%x00%P%x00%an%x00%ae%x00%cn%x00%ce",
                                    f"{ANCHOR_032E}..{ctx.tree_tip}"])
    if rc != 0:
        return
    for ln in out.splitlines():
        bits = ln.split("\x00")
        if len(bits) != 6:
            continue
        m, parents_s, an, ae, cn, ce = bits
        parents = parents_s.split()
        is_synthetic_head = (m == ctx.tree_tip and ctx.pr_head != ctx.tree_tip
                             and len(parents) == 2 and parents[1] == ctx.pr_head)
        if git_is_ancestor(ctx.root, m, ANCHOR_PRE_DEC106):
            if m not in (ANCHOR_784A, ANCHOR_57B2):
                ctx.add("GIT-IDENTITY", m,
                        "pre-DEC-106 merge commit outside {784a0c8e, 57b20aaa}")
            continue
        if is_synthetic_head:
            rc2, tree_oid = git_merge_tree(ctx.root, parents[0], parents[1])
            if rc2 != 0 or tree_oid != git_tree_of(ctx.root, m):
                ctx.add("EVIL-MERGE", m,
                        "synthetic PR merge tree != git merge-tree HEAD^1 HEAD^2")
            continue
        if len(parents) != 2:
            ctx.add("GIT-IDENTITY", m,
                    f"post-DEC-106 merge {m[:8]} must have exactly 2 parents "
                    f"(octopus merges forbidden), got {len(parents)}")
            continue
        if an != DEC100_NAME or ae != DEC100_EMAIL:
            ctx.add("GIT-IDENTITY", m,
                    f"merge {m[:8]} author {an} <{ae}> is not DEC-100 identity")
        if not ((cn == DEC100_NAME and ce == DEC100_EMAIL)
                or (cn == "GitHub" and ce == "noreply@github.com")):
            ctx.add("GIT-IDENTITY", m,
                    f"merge {m[:8]} committer {cn} <{ce}> is neither DEC-100 nor GitHub")
        _audit_merge_commit(ctx, m, parents[0], parents[1])
    # Non-merge DEC-100 identity over the full range (v1 preserved).
    rc, log, _ = run_git(ctx.root, ["log", "--no-merges",
                                    "--format=%an%x00%ae%x00%cn%x00%ce",
                                    f"{ANCHOR_032E}..{ctx.tree_tip}"])
    if rc == 0:
        bad = 0
        first = ""
        for line in log.splitlines():
            parts = line.split("\x00")
            if len(parts) != 4:
                continue
            an, ae, cn, ce = parts
            if an != DEC100_NAME or cn != DEC100_NAME or ae != DEC100_EMAIL or ce != DEC100_EMAIL:
                bad += 1
                first = first or f"author {an} <{ae}> committer {cn} <{ce}>"
        if bad:
            ctx.add("GIT-IDENTITY", "HEAD",
                    f"{bad} non-merge commit(s) lack DEC-100 identity (first: {first})")


def _allowed_exec_paths(ctx: Ctx, uid: str) -> set:
    allowed = {f"{EXEC_DIR}/units/{uid}.json", f"{EXEC_DIR}/reviews/{uid}.json"}
    if uid in WAVE_EXIT_GATES.values():
        for oid, o in ctx.obligations.items():
            if o.get("required_w0_w5_wave_exit_gate") == uid and \
                    o.get("w0_w5_eligibility_class") in (
                        "W0_W5_INTERMEDIATE_EVIDENCE_PENDING_W5B_W6_CERT",
                        "W0_W5_REMEDIABLE_PENDING_FOUNDER_ACCEPTANCE"):
                allowed.add(f"{EXEC_DIR}/assurance/{oid}.json")
    return allowed


def _is_denied_refinement_path(path: str, uid: str) -> bool:
    if path in ("", ".", "/", "..") or path.startswith("/"):
        return True
    if path in BROAD_REFINEMENT_PREFIXES:
        return True
    if path.startswith(FROZEN_DELTA_PREFIXES) or path in TEEP05_CORE_PATHS:
        return True
    if path.startswith(VALIDATOR_LOCK_PREFIXES):
        return True
    if path.startswith(("schemas/tds-semantic-tokens-v2",
                        "web/console/src/ui/adapters/tanpopo-native")):
        return True
    if uid == "TP-IMP-0105" and path in ("go.mod", "go.sum"):
        return True
    return False


def _refinement_overlap_denied(ctx: Ctx, uid: str, path: str) -> bool:
    """Bidirectional prefix overlap against denied zones (H-1)."""
    zones = list(FROZEN_DELTA_PREFIXES) + list(VALIDATOR_LOCK_PREFIXES) + \
        ["schemas/tds-semantic-tokens-v2", "web/console/src/ui/adapters/tanpopo-native"]
    if path in TEEP05_CORE_PATHS:
        return True
    if uid == "TP-IMP-0105" and path in ("go.mod", "go.sum"):
        return True
    for z in zones:
        if path.startswith(z) or (path.endswith("/") and z.startswith(path)):
            return True
    return False


def _attributed(ctx: Ctx, uid: str, path: str) -> bool:
    if path.startswith("docs/execution/teep-05/"):
        if unit_num(uid) >= 50:
            return path in _allowed_exec_paths(ctx, uid)
        return True  # legacy units: v1 exec rule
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
            rp = str(rp)
            if rp.endswith("/") and path.startswith(rp):
                return True
            if path == rp:
                return True
    return False


def _validate_refinement_entries(ctx: Ctx) -> None:
    seen_migrations: dict[str, str] = {}
    for uid in sorted(ctx.units):
        rel = f"{EXEC_DIR}/units/{uid}.json"
        for e in _refinements_for(ctx, uid):
            if e.get("unit_id") != uid:
                ctx.add("SCHEMA", rel,
                        f"{uid} path_refinements entry unit_id {e.get('unit_id')!r} != owner")
            if e.get("approved_by") != "Tech Lead":
                ctx.add("SCHEMA", rel,
                        f"{uid} path_refinements entry approved_by must be 'Tech Lead'")
            if not str(e.get("reason") or "").strip():
                ctx.add("SCHEMA", rel, f"{uid} path_refinements entry requires a reason")
            for p in e.get("paths", []) or []:
                p = str(p)
                if _is_denied_refinement_path(p, uid) or _refinement_overlap_denied(ctx, uid, p):
                    ctx.add("PATH-ATTRIBUTION", rel,
                            f"{uid} path_refinements illegally covers {p!r} (frozen corpora / "
                            "validators / W5B-W6 / broad prefixes are never refinable)")
        for m in ctx.units.get(uid, {}).get("migration_refinements") or []:
            if not isinstance(m, dict):
                ctx.add("SCHEMA", rel, f"{uid} migration_refinements entry is not an object")
                continue
            if m.get("unit_id") != uid or m.get("approved_by") != "Tech Lead" \
                    or not str(m.get("reason") or "").strip():
                ctx.add("SCHEMA", rel,
                        f"{uid} migration_refinements entry requires unit_id match, "
                        "approved_by 'Tech Lead', and a reason")
            fn = m.get("filename")
            if fn in seen_migrations and seen_migrations.get(fn) != uid:
                ctx.add("SCHEMA", rel,
                        f"migration_refinements filename {fn!r} claimed by both "
                        f"{seen_migrations[fn]} and {uid}")
            if fn:
                seen_migrations[fn] = uid


def _accountability_and_attribution(ctx: Ctx) -> None:
    """Exclusive-commit attribution + global commit accountability
    (C-3/H-1/H-2) + tier escalation on actual files."""
    _validate_refinement_entries(ctx)
    ctx._actual_files_by_unit = {}
    if not _gate_qualified(ctx):
        # Pre-qualification landing phase: the Section 3 allowlist in
        # pillar 6 governs; slice accountability activates at QUALIFIED.
        for uid, u in sorted(ctx.units.items()):
            want = _effective_tier(ctx, uid)
            if u.get("effective_review_tier") != want:
                ctx.add("TIER-ESCALATION", f"{EXEC_DIR}/units/{uid}.json",
                        f"{uid} effective_review_tier {u.get('effective_review_tier')!r} != {want!r}")
        return
    if not ctx.git_ok:
        for uid, u in sorted(ctx.units.items()):
            want = _effective_tier(ctx, uid)
            if u.get("effective_review_tier") != want:
                ctx.add("TIER-ESCALATION", f"{EXEC_DIR}/units/{uid}.json",
                        f"{uid} effective_review_tier {u.get('effective_review_tier')!r} != {want!r}")
        return
    root = ctx.root
    r_commits = set(ctx.amendment_records_r.values())
    accounted: set[str] = set()
    # amendment commits + covered commits are accounted by definition
    for amend in ctx.amendments:
        if isinstance(amend, dict):
            if _sha40(amend.get("commit_sha")):
                accounted.add(amend["commit_sha"])
            for cov in amend.get("covered_commits") or []:
                if _sha40(cov):
                    accounted.add(cov)
    accounted.update(r for r in r_commits if _sha40(r))
    advanced = {uid: u for uid, u in ctx.units.items()
                if u.get("lifecycle_state") in ADVANCED_STATES}
    # Exclusive sets are computed iteratively in oldest-first topo
    # order: a peer's exclusive commits (already computed) are
    # subtracted, never reachable-from-A_v (which would erase
    # predecessor commits in sequential history). R commits are
    # subtracted as singletons (accounted via clause 3).
    rc_topo, out_topo, _ = run_git(root, ["rev-list", "--topo-order",
                                          f"{ANCHOR_PRE_DEC106}..{ctx.tree_tip}"])
    topo_pos = {c: i for i, c in enumerate(
        [ln.strip() for ln in out_topo.splitlines() if ln.strip()])} \
        if rc_topo == 0 else {}

    def _end_sha(u):
        end = u.get("qualified_sha") if u.get("lifecycle_state") == \
            "TECHNICALLY_ACCEPTED_DELEGATED" else ctx.tree_tip
        return end if _sha40(end) else ctx.tree_tip

    def _range_commits(u):
        start = u.get("starting_checkpoint_sha")
        if not _sha40(start):
            return []
        rc2, out2, _ = run_git(root, ["rev-list", "--no-merges", f"{start}..{_end_sha(u)}"])
        return [ln.strip() for ln in out2.splitlines() if ln.strip()] if rc2 == 0 else []

    ranges = {uid: _range_commits(u) for uid, u in advanced.items()}

    def _order_key(item):
        # Ancestry order (PAND-178): process the unit whose end is
        # topo-oldest first (largest rev-list --topo-order position;
        # children always precede parents there, so an ancestor end
        # always carries a larger position). Peer commits enter a
        # sync-merged unit's range only when the peer's qualified end
        # is an ancestor of the sync unit's end, so the peer claims
        # its commits first regardless of uid. The previous key (max
        # position over range commits, ascending) tied exactly when
        # the sync range's oldest commit was the peer's oldest commit,
        # and the stable uid order then let the sync unit (smaller
        # uid, e.g. TP-IMP-0084 over TP-IMP-0085) claim the peer's
        # commits. Ends missing from the topo list sort last
        # (position 0), keeping foreign ranges fail-closed.
        _uid, u = item
        return -topo_pos.get(_end_sha(u), 0)

    # Peer acceptance commits A_v and recording commits R are
    # subtracted as singletons (accounted via clauses 2/3), so a
    # sync-merged peer acceptance never lands in a later slice's
    # exclusive set.
    processed_exclusive: set[str] = set(ctx.acceptance_commit.values()) | set(r_commits)
    for amend in ctx.amendments:
        if isinstance(amend, dict):
            if _sha40(amend.get("commit_sha")):
                processed_exclusive.add(amend["commit_sha"])
            for cov in amend.get("covered_commits") or []:
                if _sha40(cov):
                    processed_exclusive.add(cov)
    for uid, u in sorted(advanced.items(), key=_order_key):
        commits = [c for c in ranges.get(uid, [])
                   if c not in processed_exclusive and c not in r_commits]
        excl = set(commits)
        ctx.exclusive_by_unit[uid] = excl
        processed_exclusive.update(excl)
        files_all: set[str] = set()
        in_flight_uids = [x for x, xu in advanced.items()
                         if xu.get("lifecycle_state") in IN_FLIGHT_STATES]
        for c in commits:
            files = git_commit_files(root, c)
            files_all.update(files)
            if u.get("lifecycle_state") == "TECHNICALLY_ACCEPTED_DELEGATED":
                bad = [p for p in files if not _attributed(ctx, uid, p)]
            else:
                # In-flight slices share one checkout/history: a path
                # is attributed when ANY in-flight unit owns it (§5.6).
                bad = [p for p in files if not any(
                    _attributed(ctx, other, p) for other in in_flight_uids)]
            for p in bad:
                code = "SLICE-ISOLATION" if (unit_num(uid) >= 50
                        and p.startswith("docs/execution/teep-05/")) else "PATH-ATTRIBUTION"
                ctx.add(code, p,
                        f"{uid} exclusive commit {c[:8]} modifies unattributed path {p}")
            if not bad:
                accounted.add(c)
        # merge conflict paths inside this unit's range count as its files
        end = _end_sha(u)
        # TP-IMP-0063 amendment (Tech Lead ruling, PAND-101): scope
        # merge-conflict attribution to the slice range (start, end],
        # matching the _range_commits model. A conflict merge at or
        # before a valid starting_checkpoint_sha belongs to an
        # earlier slice's history and is not charged again here;
        # _audit_merges still audits it globally. Units without a
        # valid start keep the previous behavior.
        start = u.get("starting_checkpoint_sha")
        for m, cpaths in ctx.merge_conflicts.items():
            if _sha40(start) and git_is_ancestor(root, m, start):
                continue
            if m in excl or git_is_ancestor(root, m, end):
                for p in cpaths:
                    files_all.add(p)
                    if not _attributed(ctx, uid, p):
                        code = "SLICE-ISOLATION" if (unit_num(uid) >= 50
                                and p.startswith("docs/execution/teep-05/")) else "PATH-ATTRIBUTION"
                        ctx.add(code, p,
                                f"{uid} merge {m[:8]} conflict path unattributed")
        ctx._actual_files_by_unit[uid] = files_all
    # Clause 2: exec-only commits touching only one advanced unit's
    # allowed exec paths.
    rc, out, _ = run_git(root, ["rev-list", "--no-merges",
                                f"{ANCHOR_PRE_DEC106}..{ctx.tree_tip}"])
    all_post = [ln.strip() for ln in out.splitlines() if ln.strip()] if rc == 0 else []
    for c in all_post:
        if c in accounted:
            continue
        files = git_commit_files(root, c)
        if files and any(set(files) <= _allowed_exec_paths(ctx, uid)
                         for uid in advanced):
            accounted.add(c)
    for c in all_post:
        if c not in accounted:
            ctx.add("UNATTRIBUTED-COMMIT", c,
                    f"commit {c[:8]} in ANCHOR_PRE_DEC106..tree_tip is not accounted to "
                    "any unit slice, exec-only commit, or dual-approved amendment")
    # Tier escalation now that actual files are known.
    for uid, u in sorted(ctx.units.items()):
        want = _effective_tier(ctx, uid, ctx._actual_files_by_unit.get(uid, set()))
        if u.get("effective_review_tier") != want:
            ctx.add("TIER-ESCALATION", f"{EXEC_DIR}/units/{uid}.json",
                    f"{uid} effective_review_tier {u.get('effective_review_tier')!r} != recomputed "
                    f"{want!r} (refinement or actual sensitive-path change escalates)")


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
            if label == "admin":
                # TP-IMP-0064 sanctioned set (see SANCTIONED_ADMIN_OPS):
                # DOC-02-required operations omitted from the frozen
                # admin target; subtraction applies to admin only.
                invented = [op for op in invented if op not in SANCTIONED_ADMIN_OPS]
            if label == "dataplane":
                # TP-IMP-0066 sanctioned set (see SANCTIONED_DATAPLANE_OPS):
                # ratified-spec operations omitted from the frozen
                # dataplane target; subtraction applies to dataplane only.
                invented = [op for op in invented if op not in SANCTIONED_DATAPLANE_OPS]
            if invented:
                ctx.add("CONTRACT-COMPAT", f"openapi/{label}-v1.yaml",
                        f"operations beyond RC9 absent from frozen target: {invented[:5]}")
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
    st97 = ctx.units.get("TP-IMP-0097", {}).get("lifecycle_state")
    if st97 == "TECHNICALLY_ACCEPTED_DELEGATED":
        for key, op in sorted(dp_tgt.items()):
            if op.get("x-tanpopo-lifecycle") != A2A_RETIREMENT:
                continue
            head_op = dp_head.get(key)
            if head_op is None:
                continue
            responses = {str(k) for k in (head_op.get("responses") or {})}
            if head_op.get("deprecated") is not True \
                    or head_op.get("x-tanpopo-lifecycle") != A2A_RETIREMENT \
                    or "410" not in responses:
                ctx.add("CONTRACT-COMPAT", "openapi/dataplane-v1.yaml",
                        f"legacy A2A operation {key[0]} {key[1]} must be a deprecated "
                        f"{A2A_RETIREMENT} 410 Gone stub after TP-IMP-0097")
                break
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
    refined: dict[str, str] = {}
    for uid, u in ctx.units.items():
        for m in u.get("migration_refinements") or []:
            if isinstance(m, dict) and m.get("filename"):
                refined[m["filename"]] = uid
    refined_names = set(refined)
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
                        "per-unit migration_refinements[] entry (never renumber)")
        freeze_owners = {contract_owner, *owners.values()}
        # refined migrations freeze under their owning unit too (H-1)
        for fn, owner in refined.items():
            if (root / rel_dir / fn).is_file():
                freeze_owners.add(owner)
        for owner in freeze_owners:
            u = ctx.units.get(owner, {})
            if u.get("lifecycle_state") != "TECHNICALLY_ACCEPTED_DELEGATED":
                continue
            qualified = u.get("qualified_sha")
            if not _sha40(qualified) or not ctx.git_ok:
                continue
            owned = [n for n, o in owners.items() if o == owner]
            if owner == contract_owner:
                owned.append(contract_num)
            owned += [n for n, p in disk.items() if refined.get(p.name) == owner]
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
        return "W5B_W6_ONLY_FROZEN_IN_W0_W5", None
    return ("W0_W5_INTERMEDIATE_EVIDENCE_PENDING_W5B_W6_CERT",
            "IMPLEMENTED_AND_WAVE_VERIFIED_PENDING_W5B_W6_CERTIFICATION")


def _pillar5_assurance(ctx: Ctx) -> None:
    rel_base = f"{EXEC_DIR}/assurance"
    ledger = _load_json_at(
        ctx, ctx.root / "docs/teep/04-specifications/data/residual-risks-and-assurance-ledger.json",
        "docs/teep/04-specifications/data/residual-risks-and-assurance-ledger.json")
    oracle = {}
    if isinstance(ledger, dict):
        oracle = {i.get("id"): i for i in ledger.get("items", [])}
    plan = _load_json_at(
        ctx, ctx.root / "docs/planning/teep-05/data/assurance-obligation-closure-plan.json",
        "docs/planning/teep-05/data/assurance-obligation-closure-plan.json")
    plan_by_id = {}
    if isinstance(plan, dict):
        plan_by_id = {o.get("obligation_id"): o for o in plan.get("obligations", [])}
    by_id = ctx.obligations
    if oracle and sorted(by_id) != sorted(oracle):
        ctx.add("ORACLE-PARITY", rel_base,
                f"obligation shard inventory drift vs TEEP-04 oracle ({len(by_id)} vs {len(oracle)} rows)")
    for oid, o in sorted(by_id.items()):
        rel = f"{rel_base}/{oid}.json"
        item = oracle.get(oid, {})
        planned = plan_by_id.get(oid, {})
        mapped_all = planned.get("mapped_units", []) if isinstance(planned, dict) else []
        def _num(u):
            tail = str(u).rsplit("-", 1)[-1]
            return int(tail) if tail.isdigit() else -1
        split05 = [u for u in mapped_all if 48 <= _num(u) <= 107]
        splitb6 = [u for u in mapped_all if _num(u) >= 108]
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
                        f"{oid} field {field!r} drift: shard {o.get(field)!r} != oracle {want!r}")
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
        else:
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


def _pillar6_hygiene_ci(ctx: Ctx) -> None:
    root = ctx.root
    if not ctx.git_ok:
        return
    # Pre-transition allowlist (only while gate not QUALIFIED; the
    # synthetic fixture seed exercises this path).
    if not _gate_qualified(ctx):
        changed = git_diff_paths(root, ANCHOR_57B2, ctx.tree_tip)
        bad = [p for p in changed
               if p not in PRE_TRANSITION_ALLOWLIST_EXACT
               and not p.startswith(PRE_TRANSITION_ALLOWLIST_PREFIXES)]
        if bad:
            ctx.add("PRE-TRANSITION-FREEZE", bad[0],
                    f"pre-qualification changes outside the Section 3 allowlist: {bad[:5]}")
    _hygiene_checks(ctx)
    _agents_checks(ctx)
    _ci_checks(ctx)


def _hygiene_checks(ctx: Ctx) -> None:
    root = ctx.root
    # 1. tracked/staged sidecar paths (tree_tip + index).
    tracked = git_ls_tree(root, ctx.tree_tip, ".")
    for p in tracked:
        if SIDECAR_RE.match(p):
            ctx.add("HYGIENE", p, "tracked Multica runtime sidecar must never be committed")
            break
    rc, staged, _ = run_git(root, ["diff", "--cached", "--name-only"])
    staged_list = [ln.strip() for ln in staged.splitlines() if ln.strip()] if rc == 0 else []
    bad = [p for p in staged_list if SIDECAR_RE.match(p)]
    if bad:
        ctx.add("HYGIENE", bad[0], "staged Multica runtime sidecar")
    # 2. newly added .agents/skills|rules paths vs ANCHOR_57B2 (R-1/S-1
    # bundle guard ported from the local pre-commit hook).
    def _agents_paths(ref):
        out = set()
        for sub in (".agents/skills", ".agents/rules"):
            out.update(git_ls_tree(root, ref, sub))
        return out
    new_agents = _agents_paths(ctx.tree_tip) - _agents_paths(ANCHOR_57B2)
    if new_agents:
        ctx.add("HYGIENE", sorted(new_agents)[0],
                "newly added .agents/skills|rules path(s) vs 57b20aaa: "
                f"{sorted(new_agents)[:3]} (bundle-materialized skills arrive via "
                "governance-controlled updates only)")
    staged_new_agents = [p for p in staged_list
                         if p.startswith((".agents/skills/", ".agents/rules/"))]
    if staged_new_agents:
        ctx.add("HYGIENE", staged_new_agents[0],
                "staged new .agents/skills|rules path")
    # 3. runtime marker: committed tree, staged diff, full history.
    rc, grep_out, _ = run_git(root, ["grep", "-l", RUNTIME_MARKER, ctx.tree_tip, "--", "."])
    if rc == 0 and grep_out.strip():
        ctx.add("HYGIENE", grep_out.splitlines()[0].strip(),
                f"committed {RUNTIME_MARKER} block found in tree tip")
    rc, staged_marker, _ = run_git(root, ["diff", "--cached", "--name-only",
                                          f"-S{RUNTIME_MARKER}"])
    if rc == 0 and staged_marker.strip():
        ctx.add("HYGIENE", staged_marker.splitlines()[0].strip(),
                f"staged {RUNTIME_MARKER} occurrence in index")
    rc, hist, _ = run_git(root, ["log", "-m", "-S", RUNTIME_MARKER,
                                 "--format=%H", f"{ANCHOR_57B2}..{ctx.tree_tip}"])
    if rc == 0 and hist.strip():
        ctx.add("HYGIENE", hist.splitlines()[0].strip(),
                f"{RUNTIME_MARKER} occurrence changed in history since 57b20aaa "
                f"(commit {hist.splitlines()[0][:12]})")
    rc, added, _ = run_git(root, ["log", "--diff-filter=A", "--name-only",
                                  "--format=", f"{ANCHOR_57B2}..{ctx.tree_tip}"])
    if rc == 0:
        for p in [ln.strip() for ln in added.splitlines() if ln.strip()]:
            if SIDECAR_RE.match(p):
                ctx.add("HYGIENE", p,
                        "sidecar path added in history since 57b20aaa (even if later deleted)")
                break
    rc, tags, _ = run_git(root, ["tag", "--list"])
    if rc == 0 and tags.strip():
        ctx.add("HYGIENE", "git tag",
                f"release tags are forbidden during PAND-84: {tags.splitlines()[:3]}")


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
        for dec in ("DEC-104", "DEC-105"):
            if transition_recorded and dec not in text:
                ctx.add("HYGIENE", rel,
                        f"{where} AGENTS.md missing {dec} (required once transition_sha is recorded)")
        if "DEC-106" not in text:
            ctx.add("HYGIENE", rel,
                    f"{where} AGENTS.md missing DEC-106 (required by DEC-106 §5.7)")
        if "\r" in text:
            ctx.add("HYGIENE", rel, f"{where} AGENTS.md has non-LF line endings")
    raw_head = git_show_bytes(root, ctx.tree_tip, rel) if ctx.git_ok else None
    if raw_head is not None:
        head_text = raw_head.decode("utf-8", errors="replace")
        if RUNTIME_MARKER in head_text:
            ctx.add("HYGIENE", rel,
                    f"committed tree-tip AGENTS.md contains a {RUNTIME_MARKER} block")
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
        _check_text(text, "working-tree (trailing runtime block stripped)")


def _ci_checks(ctx: Ctx) -> None:
    root = ctx.root
    ci_rel = ".github/workflows/ci.yml"
    rel_rel = ".github/workflows/release-dry-run.yml"
    texts = {}
    for rel in (ci_rel, rel_rel):
        try:
            texts[rel] = (root / rel).read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError):
            texts[rel] = ""
    for rel, text in texts.items():
        for needle in ("continue-on-error: true", "if: false", "--allow-fixture-no-git"):
            if needle in text:
                ctx.add("CI-INTEGRITY", rel, f"CI weakening marker present: {needle}")
        # baseline-relative || true per workflow file (v1 refinement kept)
        head_lines = Counter(ln.strip() for ln in text.splitlines() if "|| true" in ln)
        if ctx.git_ok:
            raw = git_show_bytes(root, ANCHOR_57B2, rel)
            base_text = raw.decode("utf-8", errors="replace") if raw else ""
            base_lines = Counter(ln.strip() for ln in base_text.splitlines() if "|| true" in ln)
            novel = head_lines - base_lines
            if novel:
                ctx.add("CI-INTEGRITY", rel,
                        f"new failure-masking `|| true` vs frozen baseline: {list(novel)[:2]}")
    ci_text = texts[ci_rel]
    if "fetch-depth: 0" not in ci_text or "fetch-depth: 1" in ci_text:
        ctx.add("CI-INTEGRITY", ci_rel, "Stage 2 checkout must retain fetch-depth: 0 (full history)")
    thresholds = set()
    for ln in ci_text.splitlines():
        if "coverage" in ln:
            for m in re.finditer(r"<\s*(\d+\.\d+)", ln):
                thresholds.add(float(m.group(1)))
    if 90.0 not in thresholds or 85.0 not in thresholds:
        ctx.add("CI-INTEGRITY", ci_rel,
                f"coverage floors must retain 90.0/85.0 thresholds (found {sorted(thresholds)})")
    # Structural trigger + job-name checks on both workflows (M-3).
    def _branches(doc, event):
        on = doc.get("on") if isinstance(doc, dict) else None
        if on is None and isinstance(doc, dict):
            on = doc.get(True)  # YAML 1.1 `on` -> boolean True key fallback
        if not isinstance(on, dict):
            return []
        ev = on.get(event) or {}
        if isinstance(ev, dict):
            return list(ev.get("branches") or [])
        return []
    for label, rel in (("ci_head", ci_rel), ("release_head", rel_rel)):
        doc = ctx.yamls.get(label) if isinstance(ctx.yamls.get(label), dict) else {}
        for event in ("push", "pull_request"):
            branches = _branches(doc, event)
            if "main" not in branches or "develop" not in branches:
                ctx.add("CI-INTEGRITY", rel,
                        f"{event} branches must contain both main and develop (got {branches})")
    ci_doc = ctx.yamls.get("ci_head") if isinstance(ctx.yamls.get("ci_head"), dict) else {}
    jobs = ci_doc.get("jobs") or {}
    names = [str(j.get("name", "")) for j in jobs.values() if isinstance(j, dict)]
    for want in REQUIRED_CHECK_NAMES:
        if want not in names:
            ctx.add("CI-INTEGRITY", ci_rel, f"required check name missing from ci.yml jobs: {want!r}")
    if not any(n.startswith("Stage 1 — Pure-Go Build & Small Tests") for n in names):
        ctx.add("CI-INTEGRITY", ci_rel,
                "required Stage 1 check name missing (matrix.os template must be preserved)")
    release_doc = ctx.yamls.get("release_head") if isinstance(ctx.yamls.get("release_head"), dict) else {}
    release_names = [str(j.get("name", "")) for j in (release_doc.get("jobs") or {}).values()
                     if isinstance(j, dict)]
    if "Cross-platform, OCI, SBOM & signing dry run" not in release_names:
        ctx.add("CI-INTEGRITY", rel_rel, "required release-dry-run check name missing")
    # provenance guard on both trusted steps (M-3)
    guard = "github.event_name == 'push' && github.ref == 'refs/heads/main'"
    seen_upload = seen_attest = False
    for job in (release_doc.get("jobs") or {}).values():
        if not isinstance(job, dict):
            continue
        job_guard = str(job.get("if", "")).strip() == guard
        for step in job.get("steps") or []:
            if not isinstance(step, dict):
                continue
            nm = str(step.get("name", ""))
            uses = str(step.get("uses", ""))
            step_guard = str(step.get("if", "")).strip() == guard or job_guard
            if "Upload verified artifacts" in nm or "upload-artifact" in uses:
                seen_upload = True
                if not step_guard:
                    ctx.add("CI-INTEGRITY", rel_rel,
                            "artifact upload step must keep refs/heads/main provenance guard")
            if "attest-build-provenance" in uses or "attest-provenance" in nm.lower():
                seen_attest = True
                if not step_guard:
                    ctx.add("CI-INTEGRITY", rel_rel,
                            "attest-provenance step must keep refs/heads/main provenance guard")
    if not seen_upload or not seen_attest:
        ctx.add("CI-INTEGRITY", rel_rel,
                "trusted provenance upload/attest steps must both exist with main-only guard")
    # Stage 2 wiring (conditional substrings once transition recorded, kept from v1)
    gate = ctx.ps.get("lifecycle_transition_gate", {})
    if isinstance(gate, dict) and gate.get("transition_sha") is not None:
        if "validate_active_implementation.py --require-git --strict-integration-branch" not in ci_text:
            ctx.add("CI-INTEGRITY", ci_rel,
                    "Stage 2 Step D must run validate_active_implementation.py "
                    "--require-git --strict-integration-branch")
        stage2 = jobs.get("stage2-dual-db-postgres") or {}
        services = stage2.get("services") or {}
        if "postgres-teep04" not in services:
            ctx.add("CI-INTEGRITY", ci_rel,
                    "Stage 2 must define the isolated postgres-teep04 service (S3-2 wiring)")
        run_text = "\n".join(str(s.get("run", "")) for s in (stage2.get("steps") or [])
                             if isinstance(s, dict))
        for sub in STAGE2_REQUIRED_SUBSTRINGS:
            if sub not in run_text and sub not in ci_text:
                ctx.add("CI-INTEGRITY", ci_rel,
                        f"Stage 2 required step substring missing after transition: {sub}")
        # DEC-106 amendment (PAND-169): the W0 live suites must execute in
        # Stage 2 step run text itself (a comment or another job's step does
        # not satisfy the pin), so the exit gate regress-detects in CI.
        for sub in ("./tests/integration/...", "./tests/perf/"):
            if sub not in run_text:
                ctx.add("CI-INTEGRITY", ci_rel,
                        f"Stage 2 must execute {sub} in a step run line "
                        "(PAND-169 live-suite wiring)")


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
        for label, ref, rel in (
                ("base_admin", ANCHOR_784A, "openapi/admin-v1.yaml"),
                ("base_dp", ANCHOR_784A, "openapi/dataplane-v1.yaml"),
                ("ci_anchor", ANCHOR_57B2, ".github/workflows/ci.yml"),
                ("release_anchor", ANCHOR_57B2, ".github/workflows/release-dry-run.yml")):
            raw = git_show_bytes(root, ref, rel)
            if raw is not None:
                files[label] = ctx.tmp_path(f"{label}.yaml", raw.decode("utf-8", errors="replace"))
    present = {k: v for k, v in files.items() if v.is_file()}
    docs = ctx.yaml_docs(present)
    ctx.yamls = docs or {}
    for label, doc in list(ctx.yamls.items()):
        if isinstance(doc, dict) and "__yaml_error__" in doc:
            ctx.add("CONTRACT-COMPAT", str(files.get(label, label)),
                    f"YAML parse error: {doc['__yaml_error__']}")


def validate(root: Path, git_mode: str = "require",
             strict_integration=None) -> tuple[list[Finding], list[str]]:
    ctx = Ctx(root.resolve(), git_mode, strict_integration)
    try:
        _load_state(ctx)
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
                ctx.tree_tip, ctx.pr_head = effective_tips(ctx.root)
            else:
                if git_mode == "require":
                    ctx.add("GIT-HISTORY", ".git",
                            "missing baseline ancestry 032e7d5d -> 784a0c8e -> 6d13799b -> "
                            "57b20aaa -> 26dfadab -> HEAD")
                else:
                    ctx.notes.append("git checks skipped: baseline ancestry absent (test fixture mode)")
        _prepare_yamls(ctx)
        _pillar1_schema_oracle(ctx)
        _pillar2_scope_boundaries(ctx)
        _pillar3_lifecycle(ctx)
        _audit_merges(ctx)
        _accountability_and_attribution(ctx)
        _pillar4_contracts(ctx)
        _pillar5_assurance(ctx)
        _pillar6_hygiene_ci(ctx)
        ctx.findings.sort(key=lambda f: (f.code, f.path, f.message))
        return ctx.findings, ctx.notes
    finally:
        ctx.cleanup()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Validate active W0-W5 implementation lifecycle state v2 (fail-closed).")
    parser.add_argument("--repo-root", default=None,
                        help="repository root (default: derived from this script's location)")
    parser.add_argument("--format", choices=("text", "json"), default="text")
    git_group = parser.add_mutually_exclusive_group()
    git_group.add_argument("--require-git", action="store_true",
                           help="fail closed on missing/shallow git history or baseline objects (CI; default)")
    git_group.add_argument("--allow-fixture-no-git", action="store_true",
                           help="synthetic unit-test fixtures only: degrade git checks to notes")
    mode_group = parser.add_mutually_exclusive_group()
    mode_group.add_argument("--strict-integration-branch", action="store_true",
                            help="fail any in-flight unit with UNACCEPTED-SLICE (CI Stage 2)")
    mode_group.add_argument("--allow-in-flight", action="store_true",
                            help="permit in-flight slices (local WIP verification)")
    args = parser.parse_args(argv)
    git_mode = "allow_fixture" if args.allow_fixture_no_git else "require"
    strict = True if args.strict_integration_branch else \
        False if args.allow_in_flight else None
    root = Path(args.repo_root) if args.repo_root else Path(__file__).resolve().parents[2]
    findings, notes = validate(root, git_mode, strict)
    if args.format == "json":
        # Recompute derived view for output (cheap; state already loaded
        # inside validate, recompute light-weight from files via a
        # throwaway Ctx-free derivation is avoided by re-running the
        # pure derivation on a fresh load).
        probe = Ctx(root.resolve(), git_mode, strict)
        try:
            _load_state(probe)
            _compute_derived(probe, {})
            derived_cov, derived_waves = probe.derived_coverage, probe.derived_waves
            strict_resolved = probe.strict_integration
        finally:
            probe.cleanup()
        print(json.dumps({
            "repo_root": str(root),
            "finding_count": len(findings),
            "findings": [{"code": f.code, "path": f.path, "message": f.message} for f in findings],
            "notes": notes,
            "strict_integration": strict_resolved,
            "derived_verification_coverage": derived_cov,
            "derived_waves": derived_waves,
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
