#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""TEEP-04 cross-artifact consistency & anti-drift gate (Pass 8; hardened Pass 9; evidence-model completion Pass 10; verification-integrity & environment-attestation remediation Pass 11).

Stdlib-only: verifies that prose documents, machine-readable registers,
JSON/CSV serializations, validation artifacts, and git checkpoints agree
with each other. Runs on any OS with Python >= 3.11; no PostgreSQL, Node,
or network required. This script never modifies the repository.

Evidence model (DOC-15 §8.1): this gate owns the structural-integrity,
serialization-parity, referential-integrity, and derived-metadata layers
(L1-L4). Semantic/executable verification (L5) belongs to
``validate_teep04.py``; production-runtime assurance (L6) is explicitly
zero at the TEEP-04 gate under RR-T04-CTV-01.

Pass 10 completion (P9-01..03): golden checkpoint count + uniqueness,
per-class provenance recomputation, CTV coverage_breakdown recomputation,
validation-summary ↔ conformance-execution-report cross-checks, and
P9 disposition derivation (numeric P9 ids only; P9-ENV-01 is an
environment blocker recorded outside the finding register).

Pass 11 completion (P10-01..05): golden ordered checkpoint identity set
(SHA + role) shared with the validator, DOC-15 §1 ordered
(SHA, role, description) triple equality, golden per-finding severities
with §4 severity-cell parsing, golden MAC statuses, required-presence
top-level count fields, strict CSV arity + duplicate-JSON-key rejection,
required execution-report five-way fields, and P10 disposition derivation
(numeric P10 ids only). Golden maps in this module are the single source
of truth; validate_teep04.py imports and independently asserts them.

Pass 15 completion (P14-01 + O-1): strict-int typing closed over every
nested count surface (provenance/method breakdown dicts, coverage
actual_execution type, forensic surviving count, per-vector report leaf
fields, summary findings-logged), mirrored by the validator; P14
finding ids derived across ledger, DOC-15 §11, and checkpoint
dispositions (numeric P14 ids only).

Pass 17 completion (P16-01..03): the declared-surface inventory is now
complete by construction — canonical_sql_table_count (rows-union +
golden + SQLite-contract static count), forensic generator-artifact
byte_size/sha256 golden pins (recorded values; original artifacts are
absent from the repository), and per-block checkpoint findings_logged
verified against each block's own historical ledger commit (never the
current ledger) close the read-at-neither-layer class; the five-way
dual golden lookup no longer degenerates to the actual value and no
golden lookup may fall back to actuals; remaining register/report-
derivable summary-trace and report-mirror surfaces join the gate
recomputation (live-execution values stay L5-owned); P16 finding ids
derived across ledger, DOC-15 §12, and checkpoint dispositions.

Pass 13 completion (P12-01..04): golden ordered checkpoint
(SHA, role, description) triples, per-finding/per-obligation SHA-256
text hashes and governance-controlled status maps, exact CSV header
schemas with BOM rejection, defensive identity indexing with clean
diagnostics, strict integer count typing, and DOC-15 section 4
structured-cell parity.

Pass 9 hardening (RA-01..05): unique-ID enforcement, golden row counts and
top-level count-field cross-checks, true git ancestry semantics
(merge-base --is-ancestor, fail-closed UNVERIFIED_SHALLOW on shallow
checkouts), strict type-aware serialization (bool schema, homogeneous field
types, unambiguous list encoding, generic JSON payload parity), strict
DOC-15 §4 row accounting, AF/RA disposition sets derived from the ledger
(no hardcoded finding sets), cross-register invariants, and clean
diagnostics for unreadable inputs.
"""

from __future__ import annotations

import argparse
import copy
import csv
import hashlib
import json
import tempfile
import re
import shutil
import subprocess
import sys
from collections import Counter
from pathlib import Path
from typing import Any

SPEC_ROOT = Path(__file__).resolve().parents[1]
REPO_ROOT = Path(__file__).resolve().parents[4]
DATA_ROOT = SPEC_ROOT / "data"

DOC00 = SPEC_ROOT / "00-SPECIFICATION-INDEX.md"
DOC15 = SPEC_ROOT / "15-REVIEW-EVIDENCE-ACCEPTANCE-CRITERIA-AND-AUDIT-LINEAGE.md"
SUMMARY_JSON = SPEC_ROOT / "validation" / "validation-summary.json"
REPORT_JSON = SPEC_ROOT / "validation" / "conformance-execution-report.json"
CHECKPOINT_JSON = SPEC_ROOT / "validation" / "remediation-progress-checkpoint.json"
ACCEPTANCE_JSON = SPEC_ROOT / "data" / "formal-acceptance-record.json"

# Register contract: stem -> (json list selector, id key, nested JSON-only fields)
REGISTERS: dict[str, tuple[str, str, frozenset[str]]] = {
    "review-findings-and-evidence-ledger": ("findings", "finding_id", frozenset()),
    "specification-acceptance-criteria": ("acceptance_criteria", "ac_id", frozenset()),
    "conformance-test-vectors": ("vectors", "vector_id", frozenset()),
    "historical-gap-reassessment-matrix": ("reassessment_matrix", "reassessment_id", frozenset()),
    "residual-risks-and-assurance-ledger": ("items", "id", frozenset()),
    "canonical-error-catalog": ("errors", "error_code", frozenset()),
    "lifecycle-state-machines": ("lifecycles", "lifecycle_id", frozenset({"transitions", "forbidden_transitions"})),
    "specification-traceability-matrix": ("features", "feature_id", frozenset()),
}

# Golden row counts (RA-02): dual-side deletion or addition in both
# serializations must fail even when JSON and CSV stay mutually consistent.
# Legitimate growth requires updating this map together with the registers
# and prose ledgers in the same change.
EXPECTED_ROW_COUNTS: dict[str, int] = {
    "review-findings-and-evidence-ledger": 77,
    "specification-acceptance-criteria": 480,
    "conformance-test-vectors": 61,
    "historical-gap-reassessment-matrix": 5,
    "residual-risks-and-assurance-ledger": 106,
    "canonical-error-catalog": 78,
    "lifecycle-state-machines": 22,
    "specification-traceability-matrix": 153,
}

# P12-03: exact CSV header schema per register (names and order). Any
# rename, reorder, or BOM-corrupted header is a clean load error.
EXPECTED_CSV_HEADERS: dict[str, tuple[str, ...]] = {
    'canonical-error-catalog': ('error_code', 'http_status', 'mcp_jsonrpc_code', 'a2a_code', 'cli_exit_code', 'retryable', 'category', 'governing_brule_or_adr', 'description'),
    'conformance-test-vectors': ('vector_id', 'suite', 'governing_spec', 'registered', 'structurally_validated', 'reference_oracle_verified', 'executable_contract_verified', 'verification_method', 'production_runtime_verified', 'production_verification_status', 'description', 'input', 'expected_output'),
    'historical-gap-reassessment-matrix': ('reassessment_id', 'dimension', 'inspected_surface', 'compensates_unrecovered_ids', 'verification_performed', 'findings_and_remediations', 'assurance_status'),
    'lifecycle-state-machines': ('lifecycle_id', 'resource_name', 'governed_features', 'states', 'initial_states', 'terminal_states', 'transition_count', 'forbidden_transition_count', 'owning_tables', 'fencing_mechanism'),
    'residual-risks-and-assurance-ledger': ('id', 'category', 'severity', 'status', 'epistemic_class', 'title', 'baseline_evidence', 'target_specification_coverage', 'required_verification_gate'),
    'review-findings-and-evidence-ledger': ('finding_id', 'review_pass', 'reviewer', 'severity', 'provenance_class', 'resolution_status', 'finding_summary', 'remediation_summary', 'evidence_locations'),
    'specification-acceptance-criteria': ('ac_id', 'feature_id', 'domain_id', 'review_group', 'scenario_type', 'title', 'verifies_br_ids', 'verifies_rule_ids', 'journey_ids', 'upstream_provenance_commit', 'teep04_spec_doc', 'sql_tables', 'openapi_operations', 'linked_conformance_vector_ids', 'specification_status', 'runtime_verification_status', 'given_when_then'),
    'specification-traceability-matrix': ('feature_id', 'domain_id', 'name', 'spec_doc', 'br_ids', 'brule_ids', 'ac_ids', 'lifecycle_ids', 'adr_ids', 'strategic_decision_ids', 'arch_ids', 'nfr_ids', 'fnd_ids', 'inn_ids', 'sql_tables', 'openapi_operations', 'cli_commands'),
}

# Fields whose JSON type is boolean in the authoritative schema (RA-05):
# a JSON string "true" must never masquerade as boolean true.
BOOL_FIELDS: dict[str, frozenset[str]] = {
    "canonical-error-catalog": frozenset({"retryable"}),
    "conformance-test-vectors": frozenset({
        "registered",
        "structurally_validated",
        "reference_oracle_verified",
        "executable_contract_verified",
        "production_runtime_verified",
    }),
}

# CTV five-way axes golden counts, recomputed from JSON booleans (RA-02).
EXPECTED_CTV_AXES: dict[str, int] = {
    "registered": 61,
    "structurally_validated": 61,
    "reference_oracle_verified": 38,
    "executable_contract_verified": 37,
    "production_runtime_verified": 0,
}
EXPECTED_CTV_DUAL: int = 14

# Pass 17 (P16-01): canonical SQL table count. The declared traceability
# field is recomputed hermetically at the gate from the rows' sql_tables
# union AND statically from the SQLite STRICT contract (distinct CREATE
# TABLE names — the engine-symmetric canonical set; the PostgreSQL
# contract additionally declares child partitions). Both derivations and
# the declared field must equal this golden; the validator mirrors the
# declared field against the live canonical set from both engines.
EXPECTED_CANONICAL_SQL_TABLE_COUNT: int = 129

# Pass 17 (P16-01): forensic surviving-artifact recorded values, ordered
# (filename, byte_size, sha256). Authority chain: the original pre-review
# generator files are absent from the repository, so automation verifies
# the RECORDED values (strict-int byte_size + exact sha256) against pins
# anchored to DOC-15 section 3.1 and first-seen git history; it never
# claims to re-verify bytes of files that do not exist in the tree.
EXPECTED_FORENSIC_ARTIFACTS: tuple[tuple[str, int, str], ...] = (
    ("gen_dual_ddl.py", 242675, "20a397944d5488a6c4acaaea97a9827198042ed30c4ea56b82773a9b061c02b9"),
    ("build_openapi.js", 130177, "f4f9a69f91ea2d3e3c992fd552af07493dac3ecc3a0ffbdf3bb6d0a61445d346"),
    ("build_registers.py", 123755, "e26b86196fa67ead0e966a23eeb03f2e04317821a404732db530c495c5837040"),
)

# Pass 17 (P16-01): per-pass-block findings_logged in
# remediation-progress-checkpoint.json, mapped block -> (anchor commit,
# expected count). The anchor is the remediation commit whose OWN ledger
# tree contains exactly that many findings (verified against immutable
# git history): historical counts are compared with the ledger at their
# own commit, never mechanically with the current ledger. The newest
# block anchors to HEAD because its remediation tree is the tree under
# test. The validator mirrors the golden counts (type + value).
EXPECTED_CHECKPOINT_FINDINGS_LOGGED: dict[str, tuple[str, int]] = {
    "pass_7_1_targeted_remediation": ("29ec0f79b8cb6a010b26e5483a6825152b40f7bb", 53),
    "pass_8_final_audit_remediation": ("6968212756219df9bcbe3402fedc1e12bd2dc786", 53),
    "pass_9_evidence_integrity_remediation": ("4f31fb05cc359a5600b65076a5ea62c6fb72a54e", 61),
    "pass_10_evidence_model_remediation": ("f2ec80834b691f7b751c943822a492dea20d58d5", 64),
    "pass_11_verification_integrity_remediation": ("a94ac43a2aca5a7205b20237ed65d78072fea7cd", 69),
    "pass_13_historical_evidence_authenticity": ("138feeec2a799b08c1c0ac1b01fac048e843ce3f", 73),
    "pass_15_nested_dict_strict_int_remediation": ("6c306b4de24558265600d2574bd605ea3fa4609f", 74),
    "pass_17_evidence_coverage_completion": ("HEAD", 77),
    # DEC-102 formal acceptance: no new findings are created; the block
    # anchors to the independently audited commit cc6bedb7, whose ledger
    # tree holds the same 77 findings (append-only; count unchanged).
    "pass_18_formal_acceptance_dec_102": ("cc6bedb7a0d2eeba61d57634fcb77a0e0081407c", 77),
}

# P16-02 same-class rule: every golden lookup in this module and the
# validator must resolve through an explicit expected value. A missing
# golden key is a checker defect that fails closed at that surface —
# never a fallback to the actual value (which would degenerate the
# comparison to a type check). Drift-listing comprehensions that read
# both maps with .get(k) are diagnostics only (the governing comparison
# is whole-map equality) and are not expected-value resolution.

# Golden checkpoint lineage (P9-01, identity-pinned Pass 11 / P10-01):
# legitimate growth requires updating these constants together with the
# ledger, DOC-15 §1, DOC-00, and prose counts in the same change.
# Dual-side duplicate/deletion/substitution tampering of checkpoint rows
# must fail even when every prose count is kept consistent. Historical
# identities are immutable; growth is append-only via authorized
# governance transitions (each audited commit appended by the next pass).
EXPECTED_CHECKPOINT_COUNT: int = 26

# Ordered golden checkpoint identities (commit SHA, role, description). Single source
# of truth: validate_teep04.py imports and independently asserts this set.
EXPECTED_CHECKPOINTS: tuple[tuple[str, str, str], ...] = (
    ('ac9ae87a68f095203de82968ac5d08729e33a531', 'FROZEN_RC9_IMPLEMENTATION_BASELINE', 'Unsigned RC9 — BASELINE_STABLE (57 SQLite / PG migrations; NOT release-certified; QA-005 incomplete)'),
    ('5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f', 'HISTORICAL_QA005_EVIDENCE', 'Historical QA-005 campaign evidence preserved reachable from consolidated main without importing obsolete code'),
    ('7503607c2188e7a314d355864e813960244f6c15', 'HISTORICAL_SIGNING_EVIDENCE', 'Historical signing dry-run evidence preserved reachable without activating release tags (GATE-REL-07 BLOCKED)'),
    ('a9f8467ddfd10f2a7962aae8f213e7f3277f2bdd', 'TEEP_01_INTELLIGENCE_BASELINE', 'TEEP-01 Market, Protocol & Forensic RC9 Codebase Intelligence Package'),
    ('164a2f751266257c1da7f2379dc90063fd1df2f2', 'TEEP_02A_MASTER_CATALOG', 'TEEP-02A Master Feature Catalog (153 features across 26 domains)'),
    ('1e64d87cc555c72ecf7d21412cadab9e07d78c3f', 'TEEP_02B_SCOPE_LOCK', 'TEEP-02B Authoritative SCEN-E v1.0.0 Scope Lock & 13 Strategic Decisions'),
    ('d29ddd4da579e5a43b91ead012811b692eff60c7', 'TEEP_02C_ACCEPTED_REMEDIATION', 'TEEP-02C Accepted Business Analysis Baseline (419 BRs, 60 BRULEs, 480 ACs, 22 LCs)'),
    ('7b35cdeab2914a55231e307b130f99900bc8e3d2', 'TEEP_03_INITIAL_DELIVERY', 'Initial TEEP-03 Architecture Package delivery prior to targeted arithmetic/lease/witness remediation'),
    ('9baa8ca6adb5e2a94a4d16a88bb872bd5aef8bdb', 'TEEP_03_RATIFIED_ARCHITECTURE', 'Remediated TEEP-03 Architecture Package & 15 ADR-CAND-* records ratified via DEC-100'),
    ('032e7d5d742134833abd0eb85aa262da8ea39d69', 'DEC_099_PROTECTED_WORKFLOW_MERGE', 'PR #52 --no-ff merge commit establishing protected main & develop two-branch workflow (DEC-099)'),
    ('680a57017b0985d5fe050181f46f97dede64f540', 'TEEP_04_PR53_INITIAL_DELIVERY', 'Initial TEEP-04 Specification Package on develop (PR #53) audited by independent GPT-6 Luna -> REQUEST_CHANGES'),
    ('3f79b3ac061b8d39aaf41a89f266209e51940336', 'TEEP_04_PASS_4A_REMEDIATION', 'Initial Pass-4 remediation commit on develop prior to CI git-var guard and Independent Luna Re-verification'),
    ('fb11ac041ae8205e8c3c220b292787ac43ba207e', 'TEEP_04_LUNA_REVERIFICATION_TARGET', 'Independent GPT-6 Luna Re-verification checkpoint (verdict REQUEST_CHANGES: T04-04 PASS, T04-01 FAIL, T04-02/03 PARTIAL, validator reproducibility)'),
    ('3ae1da3231ec59be51a57de6174a867393c035e0', 'TEEP_04_PASS_5_ARCHITECTURAL_REMEDIATION', 'Pass-5 architectural & specification remediation commit on develop (in-DB RFC 8032 Ed25519 + SHA-256 caller preimage, 4-axis input-driven conformance suite, forensic search + 5D surface reassessment)'),
    ('f5716db11928d72acc9daf305b7653de32653a3c', 'TEEP_04_PASS_5B_SHALLOW_AND_SHARED_PG_COMPAT', 'Shallow CI checkout & shared PostgreSQL cluster role-scoping compatibility commit on develop'),
    ('505de1bd5840678dd89188a9e931dc22b6a4923b', 'TEEP_04_PASS_5C_LUNA_REAUDIT_TARGET', 'Pass-5C checkpoint audited by Independent GPT-6 Luna Re-audit (verdict REQUEST_CHANGES: AUDIT-P5-01..03 HIGH, AUDIT-P5-04 MEDIUM, RR-T04-REV-01 OPEN)'),
    ('8ed585b08999a1348e1360625ddc39772f847c91', 'TEEP_04_PASS_6_SYSTEMIC_LUNA_REAUDIT_TARGET', 'Pass-6 systemic architecture & assurance remediation commit on develop audited by Independent GPT-6 Luna Re-audit (verdict REQUEST_CHANGES: AUDIT-P6-01 HIGH, AUDIT-P6-02 MEDIUM, RR-T04-REV-01 OPEN)'),
    ('bf7fe8c5563bf3ce905c4fc066063b4ee63f5ad2', 'TEEP_04_PASS_7_INDEPENDENT_PRELIMINARY_VERIFICATION_TARGET', 'Pass-7 verification-harness hardening commit on develop subject to Independent Preliminary Verification (verdict READY_FOR_FINAL_AUDIT with confirmed findings AUDIT-PV71-01 MEDIUM, AUDIT-PV71-02..03 LOW; RR-T04-REV-01 OPEN; GATE-REL-07 BLOCKED)'),
    ('29ec0f79b8cb6a010b26e5483a6825152b40f7bb', 'TEEP_04_PASS_7_1_FINAL_AUDIT_TARGET', 'Pass-7.1 targeted remediation commit on develop audited by the Final Independent Specification Audit (verdict REQUEST_CHANGES: AF-01 LOW, AF-02 LOW, AF-03 NIT; RR-T04-REV-01 OPEN; GATE-REL-07 BLOCKED)'),
    ('6968212756219df9bcbe3402fedc1e12bd2dc786', 'TEEP_04_PASS_8_REAUDIT_TARGET', 'Pass-8 final-audit remediation commit on develop audited by the Pass 8 Independent Specification Re-audit (verdict REQUEST_CHANGES: RA-01 HIGH, RA-02..04 LOW, RA-05 NIT; RR-T04-REV-01 OPEN; GATE-REL-07 BLOCKED)'),
    ('4f31fb05cc359a5600b65076a5ea62c6fb72a54e', 'TEEP_04_PASS_9_REAUDIT_TARGET', 'Pass-9 remediation commit on develop audited by the Pass 9 Comprehensive Independent Specification & Assurance Re-Audit (verdict REQUEST_CHANGES: P9-01 LOW, P9-02 LOW, P9-03 NIT; P9-ENV-01 environment blocker; RR-T04-REV-01 OPEN; GATE-REL-07 BLOCKED)'),
    ('f2ec80834b691f7b751c943822a492dea20d58d5', 'TEEP_04_PASS_10_REAUDIT_TARGET', 'Pass-10 evidence-model completion commit on develop audited by the Pass 10 Comprehensive Independent Specification & Assurance Re-Audit (verdict REQUEST_CHANGES: P10-01 LOW, P10-02 LOW, P10-03 LOW, P10-04 MEDIUM, P10-05 NIT; supply-chain SC-01..03 recorded as downstream obligations; zero specification/contract data defects; RR-T04-REV-01 OPEN)'),
    ('a94ac43a2aca5a7205b20237ed65d78072fea7cd', 'TEEP_04_PASS_12_REAUDIT_TARGET', 'Pass-11 verification-integrity and environment-attestation remediation commit on develop audited by the Pass 12 Comprehensive Independent Specification & Assurance Re-Audit (verdict REQUEST_CHANGES: P12-01 LOW, P12-02 NIT, P12-03 NIT, P12-04 NIT; P10-04 verified; RR-T04-REV-01 OPEN)'),
    ('138feeec2a799b08c1c0ac1b01fac048e843ce3f', 'TEEP_04_PASS_13_REAUDIT_TARGET', 'Pass-13 historical-evidence authenticity and validation-completeness commit on develop audited by the Pass 14 Comprehensive Independent Specification & Assurance Re-Audit (verdict REQUEST_CHANGES: P14-01 NIT nested-dict strict-int residual; P12-01..04 verified closed; zero specification/contract data defects; RR-T04-REV-01 OPEN)'),
    ('3ce0f195f90c9383ec274aa838451b6ee26fc610', 'TEEP_04_PASS_16_REAUDIT_TARGET', 'Pass-16 comprehensive independent specification & assurance re-audit target on develop (DEC-101 security-maintenance delta) audited by the Pass 16 Independent Re-Audit (verdict REQUEST_CHANGES: P16-01 LOW evidence surfaces verified at neither layer, P16-02 NIT degenerate five-way dual golden lookup, P16-03 NIT byte-exact wording vs line-exact DEC-101 mechanism; zero specification/contract data defects; RR-T04-REV-01 OPEN)'),
    ('cc6bedb7a0d2eeba61d57634fcb77a0e0081407c', 'TEEP_04_PASS_18_FORMAL_ACCEPTANCE_TARGET', 'Pass-17 remediation commit audited by the Pass 18 Comprehensive Independent Specification & Assurance Re-Audit (verdict APPROVE: zero gate-blocking defects; twelve MAC-T04 met under the DEC-101 MAC-T04-12 reading; RR-T04-REV-01 closed by DEC-102 formal acceptance; GATE-REL-07 BLOCKED)'),
)

# Golden per-finding severities (P10-02a). Historical severities are
# immutable audit facts; new findings are appended with their issued
# severity in the same change that registers them.
SEVERITY_ENUM: frozenset[str] = frozenset(
    {"CRITICAL", "HIGH", "MEDIUM", "LOW", "REQUIRED", "OPTIONAL", "NIT"}
)
EXPECTED_SEVERITIES: dict[str, str] = {
    "AF-01": "LOW",
    "AF-02": "LOW",
    "AF-03": "NIT",
    "AUDIT-P5-01": "HIGH",
    "AUDIT-P5-02": "HIGH",
    "AUDIT-P5-03": "HIGH",
    "AUDIT-P5-04": "MEDIUM",
    "AUDIT-P6-01": "HIGH",
    "AUDIT-P6-02": "MEDIUM",
    "AUDIT-PV71-01": "MEDIUM",
    "AUDIT-PV71-02": "LOW",
    "AUDIT-PV71-03": "LOW",
    "CARBON-REASSESS-T04-01": "HIGH",
    "CARBON-REASSESS-T04-02": "MEDIUM",
    "CRITICAL-01": "CRITICAL",
    "CRITICAL-02": "CRITICAL",
    "CRITICAL-03": "CRITICAL",
    "CRITICAL-04": "CRITICAL",
    "F-SEC-01": "HIGH",
    "F-SEC-02": "HIGH",
    "F-SEC-03": "HIGH",
    "F-SEC-04": "MEDIUM",
    "F-SEC-05": "MEDIUM",
    "F-SEC-06": "MEDIUM",
    "F-SEC-07": "HIGH",
    "F-SEC-08": "HIGH",
    "F-SEC-09": "MEDIUM",
    "F-SEC-10": "HIGH",
    "GPT6-LUNA-T04-01": "CRITICAL",
    "GPT6-LUNA-T04-01-REVERIFY": "CRITICAL",
    "GPT6-LUNA-T04-02": "HIGH",
    "GPT6-LUNA-T04-02-REVERIFY": "HIGH",
    "GPT6-LUNA-T04-03": "HIGH",
    "GPT6-LUNA-T04-03-REVERIFY": "HIGH",
    "GPT6-LUNA-T04-04": "MEDIUM",
    "GPT6-LUNA-T04-05-REPRO": "MEDIUM",
    "NIT-01": "NIT",
    "OPT-01": "OPTIONAL",
    "OPT-02": "OPTIONAL",
    "OPT-03": "OPTIONAL",
    "P10-01": "LOW",
    "P10-02": "LOW",
    "P10-03": "LOW",
    "P10-04": "MEDIUM",
    "P10-05": "NIT",
    "P12-01": "LOW",
    "P12-02": "NIT",
    "P12-03": "NIT",
    "P12-04": "NIT",
    "P12-01": "LOW",
    "P12-02": "NIT",
    "P12-03": "NIT",
    "P12-04": "NIT",
    "P14-01": "NIT",
    "P16-01": "LOW",
    "P16-02": "NIT",
    "P16-03": "NIT",
    "P9-01": "LOW",
    "P9-02": "LOW",
    "P9-03": "NIT",
    "RA-01": "HIGH",
    "RA-02": "LOW",
    "RA-03": "LOW",
    "RA-04": "LOW",
    "RA-05": "NIT",
    "REQ-01": "REQUIRED",
    "REQ-02": "REQUIRED",
    "REQ-03": "REQUIRED",
    "REQ-04": "REQUIRED",
    "REQ-05": "REQUIRED",
    "REQ-06": "REQUIRED",
    "SEC-T04-01": "HIGH",
    "SEC-T04-02": "HIGH",
    "SEC-T04-03": "HIGH",
    "SEC-T04-04": "MEDIUM",
    "SEC-T04-05": "MEDIUM",
    "SEC-T04-06": "MEDIUM",
    "SEC-T04-07": "MEDIUM",
    "SEC-T04-08": "LOW",
    "SEC-T04-09": "LOW",
    "SEC-T04-10": "MEDIUM",
}

# Golden MAC verification statuses (P10-02b). Statuses change only via
# authorized governance transitions recorded in DOC-15, never by drift.
EXPECTED_MAC_STATUSES: dict[str, str] = {
    "MAC-T04-01": "VERIFIED_BY_VALIDATE_TEEP04",
    "MAC-T04-02": "VERIFIED_BY_VALIDATE_TEEP04",
    "MAC-T04-03": "VERIFIED_LIVE_SQLITE_AND_PG16",
    "MAC-T04-04": "VERIFIED_LIVE_DUAL_LOCALE_PG16_AND_SQLITE_STRICT",
    "MAC-T04-05": "VERIFIED_OPENAPI_TYPESCRIPT",
    "MAC-T04-06": "VERIFIED_PROTO_AST_AND_AJV",
    "MAC-T04-07": "VERIFIED_SCHEMA_CONST_AND_DOC13",
    "MAC-T04-08": "VERIFIED_BY_VALIDATE_TEEP04",
    "MAC-T04-09": "VERIFIED_BY_VALIDATE_TEEP04",
    "MAC-T04-10": "VERIFIED_HERMETIC_LOCAL_AND_GITHUB_ACTIONS",
    "MAC-T04-11": "VERIFIED_GIT_AND_GH_CHECKS",
    "MAC-T04-12": "VERIFIED_GIT_DIFF_AND_GATE_CHECK",
}

# P12-01: governance-controlled resolution statuses and per-obligation
# statuses/hashes. Legitimate transitions update these maps in the same
# reviewed change with a DOC-15-recorded reason; silent drift fails.
EXPECTED_RESOLUTION_STATUSES: dict[str, str] = {
    'F-SEC-01': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-02': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-03': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-04': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-05': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-06': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-07': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-08': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-09': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'F-SEC-10': 'REMEDIATED_AND_EXECUTABLE_CONTRACT_VERIFIED',
    'CRITICAL-01': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'CRITICAL-02': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'CRITICAL-03': 'SURFACE_REASSESSED_IN_PASS_5_OPEN_PENDING_RR_T04_REV_01',
    'CRITICAL-04': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'REQ-01': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'REQ-02': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'REQ-03': 'SURFACE_REASSESSED_IN_PASS_5_OPEN_PENDING_RR_T04_REV_01',
    'REQ-04': 'SURFACE_REASSESSED_IN_PASS_5_OPEN_PENDING_RR_T04_REV_01',
    'REQ-05': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'REQ-06': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'OPT-01': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'OPT-02': 'SURFACE_REASSESSED_IN_PASS_5_OPEN_PENDING_RR_T04_REV_01',
    'OPT-03': 'SURFACE_REASSESSED_IN_PASS_5_OPEN_PENDING_RR_T04_REV_01',
    'NIT-01': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-01': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-02': 'FURTHER_HARDENED_IN_PASS_5_DB_CRYPTO_BOUNDARY',
    'SEC-T04-03': 'FURTHER_HARDENED_IN_PASS_5_PLANE_ISOLATION',
    'SEC-T04-04': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-05': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-06': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-07': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-08': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-09': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'SEC-T04-10': 'REMEDIATED_AT_680A5701_PENDING_INDEPENDENT_REAUDIT',
    'GPT6-LUNA-T04-01': 'SUPERSEDED_BY_PASS_5_DB_BOUNDARY_REMEDIATION',
    'GPT6-LUNA-T04-02': 'SUPERSEDED_BY_PASS_5_FOUR_AXIS_CONFORMANCE_OVERHAUL',
    'GPT6-LUNA-T04-03': 'SUPERSEDED_BY_PASS_5_FORENSIC_AND_5D_REASSESSMENT',
    'GPT6-LUNA-T04-04': 'VERIFIED_PASS_BY_GPT6_LUNA_PRESERVED_IN_PASS_5',
    'GPT6-LUNA-T04-01-REVERIFY': 'REMEDIATED_BY_CARBON_PASS_5_PENDING_INDEPENDENT_REAUDIT',
    'GPT6-LUNA-T04-02-REVERIFY': 'REMEDIATED_BY_CARBON_PASS_5_PENDING_INDEPENDENT_REAUDIT',
    'GPT6-LUNA-T04-03-REVERIFY': 'REMEDIATED_BY_CARBON_PASS_5_PENDING_INDEPENDENT_REAUDIT',
    'GPT6-LUNA-T04-05-REPRO': 'REMEDIATED_BY_CARBON_PASS_5_PENDING_INDEPENDENT_REAUDIT',
    'CARBON-REASSESS-T04-01': 'REMEDIATED_BY_CARBON_PASS_5_PENDING_INDEPENDENT_REAUDIT',
    'CARBON-REASSESS-T04-02': 'REMEDIATED_BY_CARBON_PASS_5_PENDING_INDEPENDENT_REAUDIT',
    'AUDIT-P5-01': 'REMEDIATED_BY_CARBON_PASS_6_PENDING_INDEPENDENT_LUNA_REAUDIT',
    'AUDIT-P5-02': 'REMEDIATED_BY_CARBON_PASS_6_PENDING_INDEPENDENT_LUNA_REAUDIT',
    'AUDIT-P5-03': 'REMEDIATED_BY_CARBON_PASS_6_PENDING_INDEPENDENT_LUNA_REAUDIT',
    'AUDIT-P5-04': 'REMEDIATED_BY_CARBON_PASS_6_PENDING_INDEPENDENT_LUNA_REAUDIT',
    'AUDIT-P6-01': 'REMEDIATED_BY_CARBON_PASS_7_PENDING_INDEPENDENT_LUNA_REAUDIT',
    'AUDIT-P6-02': 'REMEDIATED_BY_CARBON_PASS_7_PENDING_INDEPENDENT_LUNA_REAUDIT',
    'AUDIT-PV71-01': 'REMEDIATED_BY_CARBON_PASS_7_1_PENDING_INDEPENDENT_REAUDIT',
    'AUDIT-PV71-02': 'REMEDIATED_BY_CARBON_PASS_7_1_PENDING_INDEPENDENT_REAUDIT',
    'AUDIT-PV71-03': 'REMEDIATED_BY_CARBON_PASS_7_1_PENDING_INDEPENDENT_REAUDIT',
    'AF-01': 'REMEDIATED_BY_PASS_8_REGISTERED_IN_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'AF-02': 'REMEDIATED_BY_PASS_8_REGISTERED_IN_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'AF-03': 'REMEDIATED_BY_PASS_8_REGISTERED_IN_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'RA-01': 'REMEDIATED_BY_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'RA-02': 'REMEDIATED_BY_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'RA-03': 'REMEDIATED_BY_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'RA-04': 'REMEDIATED_BY_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'RA-05': 'REMEDIATED_BY_PASS_9_PENDING_INDEPENDENT_REAUDIT',
    'P9-01': 'REMEDIATED_BY_PASS_10_PENDING_INDEPENDENT_REAUDIT',
    'P9-02': 'REMEDIATED_BY_PASS_10_PENDING_INDEPENDENT_REAUDIT',
    'P9-03': 'REMEDIATED_BY_PASS_10_PENDING_INDEPENDENT_REAUDIT',
    'P10-01': 'REMEDIATED_BY_PASS_11_PENDING_INDEPENDENT_REAUDIT',
    'P10-02': 'REMEDIATED_BY_PASS_11_PENDING_INDEPENDENT_REAUDIT',
    'P10-03': 'REMEDIATED_BY_PASS_11_PENDING_INDEPENDENT_REAUDIT',
    'P10-04': 'REMEDIATED_BY_PASS_11_PENDING_INDEPENDENT_REAUDIT',
    'P10-05': 'REMEDIATED_BY_PASS_11_PENDING_INDEPENDENT_REAUDIT',
    'P12-01': 'REMEDIATED_BY_PASS_13_PENDING_INDEPENDENT_REAUDIT',
    'P12-02': 'REMEDIATED_BY_PASS_13_PENDING_INDEPENDENT_REAUDIT',
    'P12-03': 'REMEDIATED_BY_PASS_13_PENDING_INDEPENDENT_REAUDIT',
    'P12-04': 'REMEDIATED_BY_PASS_13_PENDING_INDEPENDENT_REAUDIT',
    'P14-01': 'REMEDIATED_BY_PASS_15_PENDING_INDEPENDENT_REAUDIT',
    'P16-01': 'REMEDIATED_BY_PASS_17_PENDING_INDEPENDENT_REAUDIT',
    'P16-02': 'REMEDIATED_BY_PASS_17_PENDING_INDEPENDENT_REAUDIT',
    'P16-03': 'REMEDIATED_BY_PASS_17_PENDING_INDEPENDENT_REAUDIT',
}

EXPECTED_OBLIGATION_STATUSES: dict[str, str] = {
    'FND-001': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-002': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-003': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-004': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-005': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-006': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-007': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-008': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-009': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-010': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-011': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-012': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-013': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-014': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-015': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-016': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-017': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-018': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-019': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'FND-020': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-001': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-002': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-003': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-004': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-005': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-006': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-007': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-008': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-009': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-010': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-011': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-012': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-013': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'PG-014': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-001': 'BLOCKED',
    'RR-002': 'BLOCKED',
    'RR-003': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-004': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-005': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-006': 'BLOCKED',
    'RR-007': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-008': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-009': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-010': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-011': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-012': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-013': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-014': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-015': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-016': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-017': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-018': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-019': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-020': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-021': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-022': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-023': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-024': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-025': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-026': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-027': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-028': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-029': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-004': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-020': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-027': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-028': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-036': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-041': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-043': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-044': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-048': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-049': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-050': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-060': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-072': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-077': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-078': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-080': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-081': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-082': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-083': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-085': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'DEF-086': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'COND-PO-01': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'COND-PO-02': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'COND-PO-03': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'COND-PO-04': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'COND-PO-05': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'QA-005': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'GATE-REL-07': 'BLOCKED',
    'RR-T04-REV-01': 'CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE',
    'RR-T04-CTV-01': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'HYP-NFR-001': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'HYP-NFR-002': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'HYP-NFR-003': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'HYP-NFR-009': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'HYP-W5B-TDS': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'TENS-T03-01': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'TENS-T03-02': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'TENS-T03-03': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'TENS-T03-04': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'TENS-T03-05': 'OPEN_UNVERIFIED_IN_PRODUCTION',
    'RR-T04-SC-01': 'OPEN',
    'RR-T04-SC-02': 'OPEN',
    'RR-T04-SC-03': 'OPEN',
}

EXPECTED_FINDING_HASHES: dict[str, str] = {
    'F-SEC-01': '915d998cca37ee6ba16b2b9c5a3005595386463fb2c29acdc66e290603a32a86',
    'F-SEC-02': 'cf8f98a4c941290de77dee8408104a1cc9cac0bc000e32dd7c76b0cbe8c1bacf',
    'F-SEC-03': '7d66a8c353cb902d070bd41a0d944eee1f5bb1277d613e83f65f2a33f7ae55be',
    'F-SEC-04': 'b0ac2d85417e9120d554169242649be38804c182b1238b43cefccc30cd748d64',
    'F-SEC-05': '42ce5479bb86c09e911834136d0a99bf14cbc301007d208088c00cd56c448736',
    'F-SEC-06': '542b46b44e30278cd0282848d83998a4b4a194e8ad30f72ae2e429b4b033a811',
    'F-SEC-07': '0f09bc618ce6f5aebe4992978e8a3a64c06ea0dab3600e320442419ae27701cc',
    'F-SEC-08': '82ab8d324b30d9f9bdd5a0e2a66aa48a2586239d8bcc209a7386fcfac8a44b52',
    'F-SEC-09': 'c8db931be6a8e95e9d453f9de8c304e63b046678302480079a80bb183c93ee7e',
    'F-SEC-10': '5f1f328d7809c646cfb72ac7c3b6890c92f174abdf05764308f8777d8228a096',
    'CRITICAL-01': 'de5bfc6258894acb69396a3d4e16162880dad879e7d55da60e53286304468d62',
    'CRITICAL-02': '14a54677f21e4f7df5694bbf29ebe676904d8900f777fdb7f063f9f09bf8367e',
    'CRITICAL-03': '027587f256b1c3f94b2416fe3a36ffcdfa0a28d793a6c27bf23bebff5a8809b8',
    'CRITICAL-04': '60eac148859ff1c5788979fd606c670d7f89fdbcfc939c0ac33d67ec9179eda7',
    'REQ-01': '4f7d43f6f265cd925766450079b91c1866dc108d9937b83711d7ebe7e7b40630',
    'REQ-02': 'f32f850ef6613daebd08594f707f7992e7ecb02b805522c560140d8aa5794b6b',
    'REQ-03': '357262de9c6d0c813bd48a9bd774b37a47610eef51bb7c1237fbb6bd8c928b5c',
    'REQ-04': 'b2aea603ee494bc94211e1477a7bfeff8b2b0dd9548e8323298fbef7c7e50cf8',
    'REQ-05': 'e4a3701c805673244b31b7c85b9a42682f3b49c1f4f47428caa2dc9b6d5f5847',
    'REQ-06': 'a8c63c1467db9ed2818b4b7ebcf3a699ab675459d50be4e021b701ca3fe0e682',
    'OPT-01': '3670744031a03d2adcd3b72334d7f5c862fc2e0a50ec3cb94151882a37433710',
    'OPT-02': '2becca2f5369e583db22aa39fec8f496b1bd91272148bb9e81179218d05e5a12',
    'OPT-03': '63fc912818c1481cd78961341ab6d426623dd72df22fbd8d40b71f7ef52ec8af',
    'NIT-01': '251ceae3877dc3b4741b77b1f867d1f222fb1e7acf98ac16ba206f2f7675994e',
    'SEC-T04-01': 'adc9f00e211b747303388d028acece961e2dc54664c379c7e82b3f1ca22a5b6f',
    'SEC-T04-02': 'd887cda3ebcec8def2e68670080b9bcb6b5779be7b76b96deec1d840a13393c0',
    'SEC-T04-03': '2c9a211e2caeb54d5cde08f109042fc906a9af59cd19698717192267f528d834',
    'SEC-T04-04': 'e30068245e8eceb7d3355e2df375c11ddd65664c95c14243d5cc936309c494e2',
    'SEC-T04-05': '50d937bf24b5a4af820ba00e49367ad51e9818ce159d0baee587a9bb824d5f1f',
    'SEC-T04-06': '89f72c492ea77a67e49f82e9a9ea39df04ec8ff9101e65323f986fd917cc3963',
    'SEC-T04-07': '6387a92b866553533d6b86133fb43b6c548f56cee2e3721f0202148374924954',
    'SEC-T04-08': 'eccdd0b62ee94f6b9b49d172fc8ffd45da7e4cef7c6f9a1915b9843da1198577',
    'SEC-T04-09': '89dba65211c20f96f1eec26298361eb9d2ca76c3386f106c5ca007dbeaa443c7',
    'SEC-T04-10': '8dd2e48be3db3c910ea870862b40eae16f3870d2eb572a943825b8885d213f79',
    'GPT6-LUNA-T04-01': '3cc9a0fbc7ef83e656560b5583b4851be6ed6977d92a5c8e58944781aa224c15',
    'GPT6-LUNA-T04-02': 'e49f88ec7aff5d84daff36b4a0848b931d6a9256718e3caac8833ac7c1b17396',
    'GPT6-LUNA-T04-03': '0d3b2de6c4a8e77c6b313369aa60282c70992a90c28bb7d04cce806e05f76b0e',
    'GPT6-LUNA-T04-04': '0afd6dbfc964e4d7033b16ab664c80ca6ee840ed66a6cd3c2ed08ad3084894ae',
    'GPT6-LUNA-T04-01-REVERIFY': 'bdc3756d5b2e476564acf05858d6436904fd3b7654846220a0a12efad0ebdf5f',
    'GPT6-LUNA-T04-02-REVERIFY': '11778fc641b6a114d158bf9a139e81df9b84833ad106049b30a3d375c0fe4036',
    'GPT6-LUNA-T04-03-REVERIFY': 'd323caff5e66af4e001703756231cd73a70d77448137c6e965f1b9d9b013b6bb',
    'GPT6-LUNA-T04-05-REPRO': '71eab24dd23a4f84257a95a2c189689a20b7dd796237b6806ba568693592ef26',
    'CARBON-REASSESS-T04-01': '9c6ede9bac070d206ed33515fbbccee59b8b39c4b8b9a4af52cb62a8f67e152d',
    'CARBON-REASSESS-T04-02': '90ae720928d43ce61d1330ff84c7a3e046676a2658fb25b2bce1a4d47c4caa49',
    'AUDIT-P5-01': 'a46aed9c13533e9830c5176bc5608f0a7e89c78607f9b9c67c91a5b5d205ed17',
    'AUDIT-P5-02': '7301f7fcad4d94efb2cfb963ba523b08c5e64b21acd6ba222e8dca7317e55c6e',
    'AUDIT-P5-03': '06da2dfd3d2dbfa8ddf989a2dcf5118280f7f975eb067b3cc7a3aa129c1e0ae1',
    'AUDIT-P5-04': '764ba2e33c0b7b0938368362d65899655aed9244e29d5b64cbdfcd028dbb67cd',
    'AUDIT-P6-01': '78b3e947d93d744e781fa5edfee288f38e4b899dca380c4a08e10232bfd88a53',
    'AUDIT-P6-02': 'fd0134fb7a8789c3fbb80d73e001bdfe133ca4fb8675b9cab4afa0c874813f92',
    'AUDIT-PV71-01': '5a0c220db5b8385ab790ec74d57ccff1b9677cdc36c3dbddbbc70461752a1f71',
    'AUDIT-PV71-02': 'e4b79d2957f948d04a21bd5573cc78020618388e0fa3faaf6395af1ae75e0bc8',
    'AUDIT-PV71-03': '3e12f68cea41a1a3bc9c846d2b5e75c1eb0815d5ba51874e0abb8617c201ddff',
    'AF-01': 'f23a540e4eb03c45d2f8ea17a006a1c7b34b81bc23971e4cbb7b8044d6d4bc70',
    'AF-02': '14c07b748bba8dd489ef850cc1dd984a6d1fc40c8c1434090f7d686a2aca3b78',
    'AF-03': '0e963c5eb9cf5f5811817a33a96a4804fc19abea55dbfc17bdffc5336f11bd22',
    'RA-01': '1c89d870da1ba039b7476cd22b643127a432bbec22dd240ead1b0e341e6991ea',
    'RA-02': '87e193e28e392ca5e6198edb56f5bc1350d14a93c94363b63547c119a4aff147',
    'RA-03': '1239d4d170d0cc4f9d85beebcf5d1e6435c827160284c8cf62e2bce99df8b751',
    'RA-04': 'ab6ea131ea370b7e805fcabf9ada1e196194030b5f412c6a8f842cf0a2177b44',
    'RA-05': 'c54a94cbe69182e03d426edb48381ea80c3d077c59e8c51ff649d583369f7e59',
    'P9-01': '6bd1c767ef7b49ca2892f5ac8a54f03bb442f7c34128ac2112a84a6a48aa9bff',
    'P9-02': 'c2b80b5424cb25a147bbbd52b9d44aad21acde59c8d5a2e58baf4f191b092d34',
    'P9-03': '93a8843ebc89e730bdc795b256416748c7901fcb27521aa2a4f407deeeb9ce99',
    'P10-01': '5c3c2cc9526213ebdd5ff4c495722c9d96a38650a7cad203dcebb709bda84cb1',
    'P10-02': '6318df8d3c5e4c40eb83380733e5579ff31272fc6e38626c6817aa4a6f079464',
    'P10-03': 'd147fb84fa779adaad49aae543acbc54b64131047634770f9e9ddfd667c35da7',
    'P10-04': 'c8a27744b5ecab3b04d1aa7f7aeaca5b02cf20d5899455ee6f90b3e5ac67f82a',
    'P10-05': '3387d421fdc16ea86741036d3b87aac869d29684815d3448e652232ff4b399ac',
    'P12-01': '2a4f0e9af6be1d4b4ca381bb1c850e90a048fb70396b821bf326471bf660ca80',
    'P12-02': '868d9b25074dcd40e3e6f81e1063f44877bc5e51d0489c21ebe1d944fcbcabd4',
    'P12-03': '6808eb9b2023f5a99a1a7fa1208a63e50ab5851ee45f719f07c67059b4e92829',
    'P12-04': '7903d377836d3eb0680141e532c08a56dbff77587887716ceb0023e5a5673e18',
    'P14-01': 'd3ae76f98aaed0f825e2e486d32d5e067c3ccd03bd4dc1d8a5c6987d4312f9a5',
    'P16-01': '4d065bc9411382cd36fce5e7c8f3fffe339c63003fade69b5418247b08b5f28e',
    'P16-02': 'c93a9fdd881e93ec2b5a08dbf4f3c178a33fc85b9bd198edcd6df77354acd08c',
    'P16-03': '733568712d621bb805fec6e3acf26c848af459ba9e0538723d87597bd7db6a58',
}

EXPECTED_OBLIGATION_HASHES: dict[str, str] = {
    'FND-001': '34aebe9cad61368a693c40530704bcfb6d866b9c1e1d3cbeeee4edc0ec79609c',
    'FND-002': '58420fa21bb7fd5534f049f1d828948f374e934fd7150a4cb959fcfcf69805a5',
    'FND-003': '1a78e7ca475f37fd74c78915e4f503d37d46ffc8d3d65196dd1d65ab774fc9de',
    'FND-004': '29239b800bf5170140e52fab512af9c3bba64e0e8beb6d870301a9f46dd9c491',
    'FND-005': '9eee1099f0d588b6c5470963ca706dc1534d6f0d598c970de3083277ffbecc09',
    'FND-006': '4d60ffdb6308d390161a0e4743cc19143bbbd3d7f8c211479eb064e688c7a8ea',
    'FND-007': 'd781d71d9fa475678b31c8660bae48c8e1e587678b464c1fba02609c844f97bc',
    'FND-008': 'b1bc755a02559c87cdf9e9b43345b1c4bb5d82ccacac26fb9735826fabefda19',
    'FND-009': 'b336e36b664e4c32c062be5cdc9e6fbe793e3aee1c44e019b600f452aec44e62',
    'FND-010': '68d8146a3ab1d2cb1a59f0eb6ae1b6938a485283de64a8bf8555842b2a68c120',
    'FND-011': 'b6a059a5bfaf09f9fb691cf943e40f73b79e9686f08f2e5780e5f046425aebb1',
    'FND-012': 'efbe7d64cf1f80edef0f59fa028ad20bc82a0c6b90407c1492be4e58eba593cf',
    'FND-013': 'eef624c3ed379815cb096edf6f70a43b35e710173891da43f41b5f19ccd485fe',
    'FND-014': 'b304515300641d6c69ae4f58aad3bbf7f394d4852e342b11aec1f6c7707aa35b',
    'FND-015': '2894db59602eca7fcd44f7c4b82eafe0d2a49be04107c8936ec2fedf36d54436',
    'FND-016': 'eac10973c5f4fd982bcd55ed67661626756dc362b886d360f56382f6da0c3ba8',
    'FND-017': '3e7eaddc8ebe97319fb175deaca2fa65a4ada2cf315c346e1968ff9c96bf1ddf',
    'FND-018': '0c819f3c739c4eeca2f33779abe2eca2ff2520a4b0c0a11d7a0ed798497dea9f',
    'FND-019': '3e42025f43e89d3461de1f7ecda729b9fbd03e289c785a3f589c3949c3fbae77',
    'FND-020': 'c1aafaff3e16fa6880c96229d843e442c4090e3ff8c5ae97d0392f22d6db6481',
    'PG-001': '100ea2a5f6475ba65ae6174929ea77bf30e91c1451680d10134b4a678decd9a0',
    'PG-002': '2fe059852a1d1db3342ae47f82f4a6c2b709c5ec37f501cc179da5216e2cc5cf',
    'PG-003': '7906b3eb0ec2836e2d8e53566c442d6f10dd02ecc2985d12c18c31b195e30351',
    'PG-004': '767bfc911de153c35632c8a6b2e7f5adf1ca269d586a2a0a360389bcebd17a98',
    'PG-005': '39184e28a250649f00223d6400a8fdc9f9b5ad3d7ded14df2ffd971055225ae6',
    'PG-006': 'c7fb58c4a50299ea19968c5d36f2219145f0760f408ec3dc9336da59a6a4186a',
    'PG-007': 'ab44c5c5ba8160bb9a47298b78d0fe48351a07a83defce2b352c30ab2cda90b8',
    'PG-008': '9c9ffbc662b4c800980c1eeaf86f3ca6f84a16cc65e5a9e6e2c6568b9544e328',
    'PG-009': 'b561c3bca0e3aed45abab25a5a74a72ac1203cb50d00e2f7c90cee3ea69ed16e',
    'PG-010': '58ab4250fdc212c48b52468fbb181d352f97240cc5e30b0ec75c1aed196af722',
    'PG-011': '491bbd6c46459f6ddc21a7dad64dac41c4263be8b17e5bfae7153c736fb72499',
    'PG-012': '8b2344e48ba3d82be111473c8563c0500414a66e534db22add7cad298493cc00',
    'PG-013': '9dc1b17939df459eda87e24c10d76263fec0ac480c6cd7993f181120c21ea062',
    'PG-014': '3a2c594dfacbdc64cf7a0c43649e85b2dfba1d5f2067d4c69b51c3e9ee10fc3e',
    'RR-001': 'be72ff4c4d3f7ad1f16b317c2370555b38f778f12de7f1fa27a6a73721383494',
    'RR-002': '10e0d3069a6be8d4d9b69c052270cfe989fe0fb775d648a74d4996a86cfa9d51',
    'RR-003': '7315e1ab606b0061ee196ab3761138bdfdbe0848263a8cbd466268f243388d27',
    'RR-004': '4abeb5664739cb5cc88cf34f97fb00c107960af055eb10457c7643665c4871e5',
    'RR-005': '6346af4397db74155063a7938ee381265d7ecb3d58022c31e80995a7d304a0ac',
    'RR-006': '1c3ef04209a5160c7996af43bc90fb62d7d51215d3edb8f99e6ff15c28aceff8',
    'RR-007': '2c44a59094442eed9ffa5e4249f4503b2543d0fa981b0e753ab8183039483871',
    'RR-008': 'ec1535cab37f16e4f414bed81f52fbf482b094778a1b127b6a303c924772fdd6',
    'RR-009': 'f61428d3d6af4225273a874d640643eaa0ceaaa512d0f98431b61f6f52581517',
    'RR-010': '88bc32edf3c1cc55dde6459d6ceca5ebd67f5616e1259030136e2b1e265a89c4',
    'RR-011': 'ce276bd7df3f2285881c07c6a8f74f43434a6484cade033d546924159ca8b56b',
    'RR-012': 'd7a766629ec9a37969981427318cf5213f503daf24cbde636f55fc76df7b4cdb',
    'RR-013': '5edf77e0d533c2953737c24ff1b19ebfb912ab037df1046c776c88a2ad5c36c7',
    'RR-014': 'd6d142f11391618b273a5ba82796fa2458b713908fa175c5bf521b165924d324',
    'RR-015': 'e042b46818c301c3f18be9a525ef9e32cdff6d2f9ab09107b1d03dee91801d77',
    'RR-016': '817b9f3467b355e1df30b45526baa77698d332f7be77c5f45b8bfddfbd609160',
    'RR-017': '2e4ab567f6d22f2a1d31615c12c41332a94240f6cc8f0c3e23e3bb6aff5a7319',
    'RR-018': 'aad671de6791fa14a5bb770a1269c0797d8a760ea1cc7f7bc5db9a8e7d29e003',
    'RR-019': 'c34c5513ea598dd3197e98a4a4751e67ef06360a098fb8a64fe417454e4dadbd',
    'RR-020': 'aced2d2076a8684f2dc17a1cd9e4a4c71e939ff1affe4448c68a686e814f7aea',
    'RR-021': '0971356e3e85e67303aed94cbbc25b6dc56a9b2818a5ff2a638e1d399050a49c',
    'RR-022': '6d25e7a7434a3af97712edbfcefbac50a9db6c37973e66981948b10cb53fe1c0',
    'RR-023': '9ffc777309d79d46b44d7c2848514e4fb7c6c47f692ee3a0ba019f07b1c43210',
    'RR-024': '220796b247f45b62cfa076b8f89a124e69aa4a6b067092d241245a27c9ec89c5',
    'RR-025': 'f7cff49a1464f8acdbb3153565cf58e7f5b04b5ddd5584aec350386404d045d1',
    'RR-026': '4f51926ead96959a58cc3dcecda8a722eb3a9d50f8d1af35a99937aeec72e27b',
    'RR-027': '2918efecdb54fbe028638cd9cdeda3028714a2b49a6679b53a8f5cfdb87a8286',
    'RR-028': '3ff3d0c728dadca74d0a1327466611f93721a1799ea6dfa353dcdf77145b7b99',
    'RR-029': '47a7f284d0445a507ef3e20ea262eca31caa8c802b78e3a913a2dd48eb99e4e9',
    'DEF-004': '1ec31f2c42de2e2c5dcb91b3113959db5cb9a4146993704adf62eaf1e9bb1874',
    'DEF-020': '8f4b05e79861c1c1bf6c4fb59950cb83c950ab057980216a4c88cd3f8d7d5232',
    'DEF-027': '9582c27711e56164d796889676259efb336115fc9d831f019c905977bf7f4509',
    'DEF-028': '361bcbdd0826e78030866aa795fbc6874623e2620d417e47ae4c805e7b1652a3',
    'DEF-036': '0efd79503e022e26983d29ae1291e6c24a71166076737333950934718312119a',
    'DEF-041': 'dbcd465182d83a6f96a6a387a75ff91e589af5df3f517566be1159b8b392ccb9',
    'DEF-043': '2c756a8c5ea40c2fdce106ee56ac00d4b03080cfc5ec557e15bbfa332b124299',
    'DEF-044': '0944b3de6a84da3034e7f14d667af5740bf0c1ffd5ab02b3ff74311420db1f6b',
    'DEF-048': 'a8a60b803154048d480542f2ed6b16ac7a42bb6549e2e0fb8df5c80417ec3a43',
    'DEF-049': '3bcdd3a1d10e6f48a91929f10458a50ef53d6b67a9af36041868bed09d421621',
    'DEF-050': 'af13d41038a752dbddf3387c56f9d44cf2376f862d2e1810b0f50f8bcc7726ad',
    'DEF-060': '563b5529092d5b7da23e8c2a44e89324af19feeee4b8abcda8b923dc55a5ebff',
    'DEF-072': '69583a10fbf079a1c118c5be9bc727447742808f4cf7e156800dbf004099b1e9',
    'DEF-077': '236c326ca5e1514db1531b405257b56d8317133f7a7fd8acf9dc172dab665b3d',
    'DEF-078': 'b43752cbeb5a4f98ad3b2c1189f9e85b202648788cd1d26032692ea3744981ed',
    'DEF-080': '7ea51cf49d966b53f7f602b0b498e50675017b7d86e2344b86b8b64c928b92fd',
    'DEF-081': 'e5ca64ff6acc9608ad523ecb3ccc5bb35bd207858a0d27d84068f384c0cddb66',
    'DEF-082': '624400f4cd324cb1c3fff9533294bbc4b6f894335127b9a2f66e91c56037834c',
    'DEF-083': 'ed940806b8ab0ea5f9537566e2370cec8eff92f1a35265ef06bd59b99b46ebe5',
    'DEF-085': '8a3fd6e9f6cf015942996dd7e2053f06ded7894274d3e789c977f3abc837ea4c',
    'DEF-086': 'ef9fe58277127b7c6e8de0ed48750fd1f137f7905dd2b4b9063df764063b43e6',
    'COND-PO-01': 'ca7f9d3f0d8edaef9e3207f8fba67e6ddbd658a75b16fc089fe96c5293c6308b',
    'COND-PO-02': 'bdc98ad4ac3cfba03d507160b5a90c0f6c4edaac5121d0f8e8fda8904c82dfac',
    'COND-PO-03': '9675dffd935dbc23f82f972a93d87833cdb75ab1b07bc6914eb38f6e226f55ac',
    'COND-PO-04': 'eba7076935736aa673e7c5894e02c605eac69843b5bfd370e71a81dbd45e9382',
    'COND-PO-05': '83c836b0cae036136aa2ddbf9d400187e3da364b4e0c1a17140cb06c28335a10',
    'QA-005': '22eba7ff964e1ddea8ed6d1e5d5481f93beadaa8da6b6b449b45bda414746528',
    'GATE-REL-07': 'a23062f5295428149eda0776ffec5de648e31da6c6ef9d8d38e05124b6ac176f',
    'RR-T04-REV-01': '25402ef4eec426b1bc54f5dca5df8a16c0233fc1ccd77f29d6e6d7aa6faa53b1',
    'RR-T04-CTV-01': '3be52100917932ea127dee33ef7cf3ee5951a47d73a9de73158275b55ce75977',
    'HYP-NFR-001': '5589fa9e5a447259c5da5b4e07fdf3c333aece29413e496fe18d24d4f5c6248e',
    'HYP-NFR-002': '71bb7af1e1d77f6f8d7669441b5e889cca85e5c24de48be15b7c3dd862c219b2',
    'HYP-NFR-003': '9199970723ea0648beb887b3f2bac95460179f36aa46a2262880b75f4625d92a',
    'HYP-NFR-009': 'cccdb7039275c486652b868b2770a49a51c96bbe10732b3aa66cc80f5ec7ecef',
    'HYP-W5B-TDS': 'cfce29ac66e6184cb9f5229493031ca6cffbebab891129e2b03b0057c549ae01',
    'TENS-T03-01': '5d382aa221a8ee28b9868462a37edcfabf95e61bd874ece8571ebe8a17efd84f',
    'TENS-T03-02': 'fbc3cceb04bd95d6cc902c2c04e1bb056d7706df26b0675a39f80de1bc4cd109',
    'TENS-T03-03': '2b4979b30e17caf9627e4f212eff3bc4c291233737e960fd442d6e13019d30d0',
    'TENS-T03-04': '8c3d75f65b3847eaa1509bdafcb592401681ffcc0d538f4bb7619fcf44425253',
    'TENS-T03-05': '6c51d36c63fdb73340d0da4f04735ee96f63ea79126b484801680c209d835697',
    'RR-T04-SC-01': '8c01ef81f9cdca0608fd3773c5b3e96449d6abfdb7fdc17821935c99774b438c',
    'RR-T04-SC-02': 'a7c03b6aa450516881e115678cac27ca11462652740ed143bccf87017abeb8eb',
    'RR-T04-SC-03': '2a133f1fa646bd8325e9cbdc1dc44bae77c8bd373f8f537d639297217653f95c',
}

EXTRA_CRLF_FILES: tuple[Path, ...] = (
    REPO_ROOT / ".github" / "workflows" / "ci.yml",
    REPO_ROOT / "AGENTS.md",
    # Pass 17 (P16-03): the two DEC-101 byte-exact pin files join the
    # CRLF scan at the hermetic layer (.gitattributes enforces eol=lf
    # on every platform, so pristine checkouts never trip this).
    REPO_ROOT / "deploy" / "docker" / "Dockerfile",
    REPO_ROOT / "web" / "console" / "e2e" / "console_e2e.py",
)

# DEC-102 formal acceptance goldens (single source of truth; the
# validator imports and independently asserts the same values at L5).
# RR-T04-REV-01 may carry ACCEPTANCE_CLOSED_STATUS only while the
# durable formal-acceptance record verifies against these pins; every
# other non-open obligation status is an unauthorized closure.
ACCEPTANCE_DECISION: str = "DEC-102"
ACCEPTANCE_OBLIGATION_ID: str = "RR-T04-REV-01"
ACCEPTANCE_CLOSED_STATUS: str = "CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE"
ACCEPTANCE_AUDITED_COMMIT: str = "cc6bedb7a0d2eeba61d57634fcb77a0e0081407c"
ACCEPTANCE_REPORT_SHA256: str = "06901213f610f0e3eb61b706df790d6ece928f16c32f2c69a4b4ae21164626d5"
ACCEPTANCE_OPEN_STATUSES: frozenset[str] = frozenset(
    {"OPEN", "OPEN_UNVERIFIED_IN_PRODUCTION", "BLOCKED"}
)


class ConsistencyLoadError(RuntimeError):
    """Raised when a register or document cannot be loaded; converted to a
    clean CONSISTENCY_ERROR diagnostic by run_checks (RA-05)."""


def norm(v: Any) -> str:
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, list):
        return ";".join(norm(x) for x in v)
    if v is None:
        return ""
    return str(v)


def _strict_object_pairs(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """object_pairs_hook rejecting duplicate JSON object keys (P10-03):
    silently collapsing duplicates would hide a tampered second value."""
    obj: dict[str, Any] = {}
    for key, value in pairs:
        if key in obj:
            raise ValueError(f"duplicate JSON object key {key!r}")
        obj[key] = value
    return obj


def strict_json_loads(text: str) -> Any:
    return json.loads(text, object_pairs_hook=_strict_object_pairs)


FINDING_HASH_FIELDS: tuple[str, ...] = (
    "review_pass", "reviewer", "provenance_class",
    "finding_summary", "remediation_summary", "evidence_locations",
)
OBLIGATION_HASH_FIELDS: tuple[str, ...] = (
    "category", "severity", "epistemic_class", "title",
    "baseline_evidence", "target_specification_coverage", "required_verification_gate",
)


def _row_text_hash(row: dict[str, Any], fields: tuple[str, ...]) -> str:
    """P12-01: SHA-256 over the canonical JSON of an immutable text record.
    Field values are taken verbatim (missing field hashes as null, which
    can never collide with a golden issued record)."""
    payload = {f: row.get(f) for f in fields}
    canonical = json.dumps(payload, sort_keys=True, ensure_ascii=False, separators=(",", ":"))
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


def finding_row_hash(row: dict[str, Any]) -> str:
    return _row_text_hash(row, FINDING_HASH_FIELDS)


def obligation_row_hash(row: dict[str, Any]) -> str:
    return _row_text_hash(row, OBLIGATION_HASH_FIELDS)


def strict_int_eq(value: Any, want: int) -> bool:
    """P12-04: exact-int equality. bool (subclass of int) and integral
    floats (69.0 == 69) are type drift, never acceptable counts."""
    return type(value) is int and value == want


# Backwards-compatible private alias (internal call sites predate Pass 15).
_strict_int_eq = strict_int_eq


def strict_int_dict_eq(declared: Any, expected: dict[str, int]) -> bool:
    """P14-01: dict-of-counts equality under strict-int typing. Plain
    dict equality accepts integral floats and bools (4.0 == 4, True == 1);
    every declared value must be an exact int with the recomputed value."""
    if not isinstance(declared, dict):
        return False
    if set(declared) != set(expected):
        return False
    return all(type(declared[k]) is int and declared[k] == expected[k] for k in expected)


def _strict_dict_drift_keys(declared: dict[str, Any], expected: dict[str, int]) -> list[str]:
    keys = set(declared) | set(expected)
    return sorted(
        k for k in keys
        if k not in declared or k not in expected
        or type(declared[k]) is not int or declared[k] != expected[k]
    )[:5]


REPORT_LEAF_FIELDS: tuple[str, ...] = (
    "input_leaf_count",
    "causally_sensitive_leaf_count",
    "unread_input_key_count",
)


def _report_leaf_sums(vectors: Any) -> tuple[dict[str, int], list[str]]:
    """P14-01/O-1: per-vector report leaf fields must be strict
    non-negative ints. The previous int() coercion silently truncated
    fractions (3.5 -> 3) and accepted numeric strings; invalid entries
    contribute 0 to the sums and are reported by name."""
    sums = {f: 0 for f in REPORT_LEAF_FIELDS}
    errors: list[str] = []
    if not isinstance(vectors, list):
        return sums, [f"conformance-execution-report: vectors is not a list (got {type(vectors).__name__})"]
    for idx, v in enumerate(vectors):
        if not isinstance(v, dict):
            errors.append(f"conformance-execution-report: vectors[{idx}] is not an object")
            continue
        vid = str(v.get("vector_id", "?"))
        for field in REPORT_LEAF_FIELDS:
            if field not in v:
                errors.append(f"conformance-execution-report: vector {vid} missing leaf field {field} (strict-int required, P14-01)")
                continue
            val = v[field]
            if type(val) is not int or val < 0:
                errors.append(f"conformance-execution-report: vector {vid} {field}={val!r} is not a strict non-negative int (P14-01)")
            else:
                sums[field] += val
    return sums, errors


def check_forensic_record(fsr: Any) -> list[str]:
    """P14-01: forensic-search record invariants (shared by run_checks
    and self-tests). The surviving-transcript count must be the strict
    int 0; an integral float or bool is type drift, never a pass.

    Pass 17 (P16-01): the surviving generator-artifact rows join the
    same record. Their byte_size/sha256 are RECORDED historical values
    for files absent from the repository: automation enforces strict-int
    typing and exact equality with the golden pins (anchored to DOC-15
    section 3.1 and first-seen git history). This verifies the recorded
    values' integrity; it does not and cannot re-verify the absent
    original artifacts' bytes, and never fabricates them."""
    errors: list[str] = []
    record = fsr if isinstance(fsr, dict) else {}
    if not strict_int_eq(record.get("surviving_subagent_transcript_files_found"), 0):
        errors.append(
            "historical-gap forensic_search_record.surviving_subagent_transcript_files_found="
            f"{record.get('surviving_subagent_transcript_files_found')!r} is not the strict int 0 (P14-01)"
        )
    if record.get("verbatim_recovery_possible") is not False:
        errors.append("historical-gap forensic_search_record.verbatim_recovery_possible is not false")
    artifacts = record.get("surviving_prereview_v1_generator_artifacts")
    if not isinstance(artifacts, list):
        errors.append(
            "historical-gap forensic_search_record.surviving_prereview_v1_generator_artifacts="
            f"{artifacts!r} is not a list (P16-01: golden artifact record required)"
        )
        return errors
    if len(artifacts) != len(EXPECTED_FORENSIC_ARTIFACTS):
        errors.append(
            f"historical-gap forensic artifacts count {len(artifacts)} != golden {len(EXPECTED_FORENSIC_ARTIFACTS)} (P16-01)"
        )
    for idx, (want_name, want_size, want_sha) in enumerate(EXPECTED_FORENSIC_ARTIFACTS):
        if idx >= len(artifacts):
            break
        art = artifacts[idx] if isinstance(artifacts[idx], dict) else {}
        label = f"historical-gap forensic artifact[{idx}] ({want_name})"
        if art.get("filename") != want_name:
            errors.append(f"{label}: filename={art.get('filename')!r} != golden {want_name!r} (P16-01)")
        if not strict_int_eq(art.get("byte_size"), want_size):
            errors.append(
                f"{label}: byte_size={art.get('byte_size')!r} is not the strict-int golden {want_size} (P16-01)"
            )
        sha = art.get("sha256")
        if not isinstance(sha, str) or not re.fullmatch(r"[0-9a-f]{64}", sha) or sha != want_sha:
            errors.append(f"{label}: sha256={sha!r} != golden recorded sha256 (P16-01)")
        # Descriptive companions are non-authoritative but must stay
        # present and non-blank (serialization parity still applies).
        if not art.get("artifact_role") or not art.get("post_remediation_counterpart"):
            errors.append(f"{label}: artifact_role/post_remediation_counterpart missing or blank (P16-01)")
    return errors


def load_register(stem: str) -> tuple[Any, list[dict[str, Any]], list[dict[str, Any]]]:
    """Return (document, json_rows, csv_rows); raise ConsistencyLoadError
    with a clean diagnostic when any input is unreadable or malformed.

    Pass 11 (P10-03): CSV loading enforces strict per-row arity (every
    data row must have exactly as many cells as the header) so a ragged
    row beyond the first data row can never slip past parity checks, and
    JSON loading rejects duplicate object keys."""
    selector, _id_key, _nested = REGISTERS[stem]
    json_path = DATA_ROOT / f"{stem}.json"
    csv_path = DATA_ROOT / f"{stem}.csv"
    try:
        raw_json = json_path.read_bytes()
    except OSError as exc:
        raise ConsistencyLoadError(f"{stem}: cannot load JSON register {json_path.name}: {exc}") from exc
    if raw_json.startswith(b"\xef\xbb\xbf"):
        raise ConsistencyLoadError(f"{stem}: JSON register {json_path.name} starts with a UTF-8 BOM; re-save as plain UTF-8 (P12-03)")
    try:
        doc = strict_json_loads(raw_json.decode("utf-8"))
    except (UnicodeDecodeError, ValueError) as exc:
        raise ConsistencyLoadError(f"{stem}: cannot load JSON register {json_path.name}: {exc}") from exc
    try:
        json_rows = doc if isinstance(doc, list) else doc[selector]
    except (KeyError, TypeError) as exc:
        raise ConsistencyLoadError(f"{stem}: JSON register has no list selector {selector!r}: {exc}") from exc
    if not isinstance(json_rows, list) or not all(isinstance(r, dict) for r in json_rows):
        raise ConsistencyLoadError(f"{stem}: JSON register selector {selector!r} is not a list of objects")
    try:
        with csv_path.open("rb") as bh:
            if bh.read(3) == b"\xef\xbb\xbf":
                raise ConsistencyLoadError(f"{stem}: CSV register {csv_path.name} starts with a UTF-8 BOM; re-save as plain UTF-8 (P12-03)")
    except ConsistencyLoadError:
        raise
    except OSError as exc:
        raise ConsistencyLoadError(f"{stem}: cannot load CSV register {csv_path.name}: {exc}") from exc
    try:
        with csv_path.open(encoding="utf-8", newline="") as fh:
            reader = csv.reader(fh, strict=True)
            try:
                header = next(reader)
            except StopIteration as exc:
                raise ConsistencyLoadError(f"{stem}: CSV register {csv_path.name} is empty (no header)") from exc
            if not header or any(h == "" for h in header):
                raise ConsistencyLoadError(f"{stem}: CSV register {csv_path.name} has a blank header cell")
            if len(set(header)) != len(header):
                raise ConsistencyLoadError(f"{stem}: CSV register {csv_path.name} has duplicate header cells")
            # P16-02 same-class hardening: every registered stem must
            # carry an exact header pin; an unpinned stem fails closed
            # at load instead of silently skipping the schema check.
            if stem not in EXPECTED_CSV_HEADERS:
                raise ConsistencyLoadError(f"{stem}: no golden CSV header pin registered (P16-02: unpinned registers fail closed, never skip)")
            expected_header = EXPECTED_CSV_HEADERS[stem]
            if list(header) != list(expected_header):
                raise ConsistencyLoadError(
                    f"{stem}: CSV register {csv_path.name} header mismatch: expected {list(expected_header)}, "
                    f"got {list(header)}; header schema drift rejected (P12-03)"
                )
            raw_rows: list[list[str]] = []
            for lineno, row in enumerate(reader, start=2):
                if len(row) != len(header):
                    raise ConsistencyLoadError(
                        f"{stem}: CSV register {csv_path.name} line {lineno} is ragged "
                        f"({len(row)} cells, header has {len(header)})"
                    )
                raw_rows.append(row)
    except ConsistencyLoadError:
        raise
    except (OSError, UnicodeDecodeError, csv.Error) as exc:
        raise ConsistencyLoadError(f"{stem}: cannot load CSV register {csv_path.name}: {exc}") from exc
    csv_rows = [dict(zip(header, row)) for row in raw_rows]
    return doc, json_rows, csv_rows


def check_golden_counts(stem: str, n_json: int, n_csv: int) -> list[str]:
    # P16-02 same-class hardening: a stem without a golden pin is a
    # checker defect and fails closed — never a silent skip (which would
    # leave a whole register outside golden-count protection).
    if stem not in EXPECTED_ROW_COUNTS:
        return [f"{stem}: no golden row-count pin registered (P16-02: unpinned registers fail closed, never skip)"]
    expected = EXPECTED_ROW_COUNTS[stem]
    errors: list[str] = []
    if n_json != expected:
        errors.append(f"{stem}: JSON rows {n_json} != golden {expected} (dual-side deletion/addition drift)")
    if n_csv != expected:
        errors.append(f"{stem}: CSV rows {n_csv} != golden {expected} (dual-side deletion/addition drift)")
    return errors


def _is_json_payload(value: Any) -> bool:
    if isinstance(value, dict):
        return True
    return isinstance(value, list) and any(isinstance(x, dict) for x in value)


def check_register(stem: str, json_rows: list[dict[str, Any]], csv_rows: list[dict[str, Any]]) -> list[str]:
    errors: list[str] = []
    _selector, id_key, nested = REGISTERS[stem]
    bool_fields = BOOL_FIELDS.get(stem, frozenset())

    # P10-03 (defense in depth for in-memory/self-test rows): a DictReader
    # restkey (None key) or restval (None cell) on ANY row is a ragged-row
    # defect, never silently ignored. Non-dict rows are malformed input.
    if not all(isinstance(r, dict) for r in json_rows):
        return [f"{stem}: JSON rows must all be objects"]
    if not all(isinstance(r, dict) for r in csv_rows):
        return [f"{stem}: CSV rows must all be objects"]
    for idx, r in enumerate(csv_rows):
        if None in r:
            errors.append(f"{stem}: CSV data row {idx + 1} has surplus cells (None restkey); ragged row rejected")
        elif any(v is None for v in r.values()):
            errors.append(f"{stem}: CSV data row {idx + 1} has missing cells (None value); ragged row rejected")

    # RA-02: unique identities on both sides. Dict collapse must never hide
    # a duplicated id appended to both serializations.
    json_ids = [str(r.get(id_key, "")) for r in json_rows]
    csv_ids = [str(r.get(id_key, "")) for r in csv_rows]
    for label, ids in (("JSON", json_ids), ("CSV", csv_ids)):
        dups = sorted(k for k, c in Counter(ids).items() if c > 1)
        if dups:
            errors.append(f"{stem}: duplicate {label} ids {dups[:3]} (unique-identity invariant violated)")
    if "" in json_ids or "" in csv_ids:
        errors.append(f"{stem}: blank {id_key} present")

    # RA-05: homogeneous key sets and field types across JSON rows.
    keysets = {frozenset(r) for r in json_rows}
    if len(keysets) > 1:
        errors.append(f"{stem}: heterogeneous JSON key sets across rows ({len(keysets)} distinct)")
    field_types: dict[str, set[str]] = {}
    for r in json_rows:
        for field, value in r.items():
            if value is not None:
                field_types.setdefault(field, set()).add(type(value).__name__)
    for field, types in sorted(field_types.items()):
        if len(types) > 1:
            errors.append(f"{stem}: field {field} has heterogeneous JSON types {sorted(types)}")
    for field in sorted(bool_fields):
        bad = [str(r.get(id_key, "?")) for r in json_rows if not isinstance(r.get(field), bool)]
        if bad:
            errors.append(f"{stem}: boolean-schema field {field} is not JSON bool in rows {bad[:3]}")

    if len(json_rows) != len(csv_rows):
        errors.append(f"{stem}: JSON rows {len(json_rows)} != CSV rows {len(csv_rows)}")
        return errors
    # P12-03: index defensively. A row missing its identity field is a
    # named malformed-input error, never an uncaught KeyError traceback.
    json_by_id: dict[str, dict[str, Any]] = {}
    for r in json_rows:
        rid = r.get(id_key)
        if rid is None:
            errors.append(f"{stem}: JSON row missing identity field {id_key} (malformed row rejected, P12-03)")
            continue
        if isinstance(rid, str) and rid == "":
            continue
        json_by_id.setdefault(str(rid), r)
    csv_by_id: dict[str, dict[str, Any]] = {}
    for r in csv_rows:
        rid = r.get(id_key)
        if rid is None:
            errors.append(f"{stem}: CSV row missing identity field {id_key} (malformed row rejected, P12-03)")
            continue
        if isinstance(rid, str) and rid == "":
            continue
        csv_by_id.setdefault(str(rid), r)
    if set(json_by_id) != set(csv_by_id):
        errors.append(
            f"{stem}: id set drift json-only={sorted(set(json_by_id) - set(csv_by_id))[:3]} "
            f"csv-only={sorted(set(csv_by_id) - set(json_by_id))[:3]}"
        )
        return errors
    json_keys = set().union(*(set(r) for r in json_rows)) if json_rows else set()
    # P10-03: the CSV column set is the union over ALL rows (None restkey
    # excluded; it was already reported above), never row 0 alone.
    csv_keys = set().union(*({k for k in r if k is not None} for r in csv_rows)) if csv_rows else set()
    allowed_csv_extra = {"transition_count", "forbidden_transition_count"} if stem == "lifecycle-state-machines" else set()
    unexpected_csv = csv_keys - json_keys - allowed_csv_extra
    unexpected_json = json_keys - csv_keys - set(nested)
    if unexpected_csv:
        errors.append(f"{stem}: unexpected CSV columns {sorted(unexpected_csv)}")
    if unexpected_json:
        errors.append(f"{stem}: JSON fields missing from CSV without contract allowance {sorted(unexpected_json)}")
    for rid, jr in json_by_id.items():
        cr = csv_by_id[rid]
        for field in sorted(set(jr) & set(cr)):
            cell = cr[field] if cr[field] is not None else ""
            jv = jr[field]
            if _is_json_payload(jv):
                try:
                    equal = json.loads(cell) == jv
                except Exception:
                    equal = False
                if not equal:
                    errors.append(f"{stem}:{rid}.{field}: CSV JSON payload differs from JSON register")
                continue
            if isinstance(jv, list):
                # RA-05: the semicolon join is unambiguous only if no scalar
                # element can itself contain the separator, an escape
                # character, or significant surrounding whitespace.
                ambiguous = False
                for el in jv:
                    rendered = norm(el)
                    if ";" in rendered or "\\" in rendered or (isinstance(el, str) and el != el.strip()):
                        ambiguous = True
                        break
                if ambiguous:
                    errors.append(f"{stem}:{rid}.{field}: list element violates unambiguous serialization invariant")
                    continue
            if norm(jv) != cell:
                errors.append(f"{stem}:{rid}.{field}: CSV {cell[:60]!r} != JSON {norm(jv)[:60]!r}")
        if stem == "lifecycle-state-machines":
            if cr.get("transition_count") != str(len(jr.get("transitions") or [])):
                errors.append(f"{stem}:{rid}.transition_count: CSV derived count drift")
            if cr.get("forbidden_transition_count") != str(len(jr.get("forbidden_transitions") or [])):
                errors.append(f"{stem}:{rid}.forbidden_transition_count: CSV derived count drift")
    return errors


def parse_doc15_header_counts(text: str) -> tuple[int, int, int] | None:
    m = re.search(r"`(\d+)` audited findings across `(\d+)` review/remediation passes \+ `(\d+)` verified git baseline SHAs", text)
    if not m:
        return None
    return int(m.group(1)), int(m.group(2)), int(m.group(3))


def parse_doc15_checkpoint_shas(text: str) -> set[str]:
    section = text.split("## 1. Immutable Git Baseline", 1)[-1].split("## 2.", 1)[0]
    return set(re.findall(r"\b[0-9a-f]{40}\b", section))


def parse_doc15_checkpoint_rows(text: str) -> tuple[set[str], int]:
    """Return (unique §1 SHAs, §1 data-row count). Row count includes
    duplicated rows, so a duplicated §1 row makes rows != len(unique)
    and fails closed (P9-01)."""
    section = text.split("## 1. Immutable Git Baseline", 1)[-1].split("## 2.", 1)[0]
    rows = 0
    for line in section.splitlines():
        if re.match(r"^\| `[0-9a-f]{40}` \|", line):
            rows += 1
    return set(re.findall(r"\b[0-9a-f]{40}\b", section)), rows


def parse_doc15_finding_ids(text: str) -> set[str]:
    ids, _rows = parse_doc15_finding_rows(text)
    return ids


def parse_doc15_finding_rows(text: str) -> tuple[set[str], int]:
    """Return (backticked finding ids, total §4 data-row count). The row
    count includes rows without backticked ids, so an injected fake row or
    a dropped-backtick row makes rows != len(ids) and fails closed (RA-05)."""
    section = text.split("## 4. Complete Findings-to-Evidence Register", 1)[-1].split("## 5.", 1)[0]
    ids: set[str] = set()
    rows = 0
    for line in section.splitlines():
        if not line.startswith("|"):
            continue
        if "Finding ID" in line:
            continue
        if re.match(r"^\|[\s\-:|]+\|$", line.strip()):
            continue
        rows += 1
        m = re.match(r"^\| `([A-Za-z0-9][A-Za-z0-9\-]*)` \|", line)
        if m:
            ids.add(m.group(1))
    return ids, rows


def parse_doc15_mac_statuses(text: str) -> dict[str, str]:
    out: dict[str, str] = {}
    for m in re.finditer(r"^\| `(MAC-T04-\d+)` \|[^|]*\|[^|]*\|[^|]*\| `([^`]+)` \|", text, re.M):
        out[m.group(1)] = m.group(2)
    return out


def parse_doc15_checkpoint_tuples(text: str) -> list[tuple[str, str, str]]:
    """P10-01: ordered (SHA, role, description) triples from DOC-15 §1
    data rows. Unlike the SHA-set parse, order and every cell must match
    the ledger exactly, so role/description drift cannot hide."""
    section = text.split("## 1. Immutable Git Baseline", 1)[-1].split("## 2.", 1)[0]
    out: list[tuple[str, str, str]] = []
    for line in section.splitlines():
        m = re.match(r"^\| `([0-9a-f]{40})` \| `([^`]+)` \| `(?:true|false)` \| (.*) \|$", line)
        if m:
            out.append((m.group(1), m.group(2), m.group(3)))
    return out


def parse_doc15_finding_severities(text: str) -> dict[str, str]:
    """P10-02a: finding_id -> severity cell from DOC-15 §4 rows."""
    section = text.split("## 4. Complete Findings-to-Evidence Register", 1)[-1].split("## 5.", 1)[0]
    out: dict[str, str] = {}
    for line in section.splitlines():
        m = re.match(r"^\| `([A-Za-z0-9][A-Za-z0-9\-]*)` \| `[^`]+` \| `([^`]+)` \|", line)
        if m:
            out[m.group(1)] = m.group(2)
    return out


def parse_doc15_finding_structured(text: str) -> dict[str, tuple[str, str, str]]:
    """P12-01: finding_id -> (review_pass, provenance_class, resolution_status)
    structured cells from DOC-15 section 4 rows. Free-text cells remain
    non-authoritative paraphrase; structured cells must equal the ledger."""
    section = text.split("## 4. Complete Findings-to-Evidence Register", 1)[-1].split("## 5.", 1)[0]
    out: dict[str, tuple[str, str, str]] = {}
    for line in section.splitlines():
        m = re.match(r"^\| `([A-Za-z0-9][A-Za-z0-9\-]*)` \| `([^`]+)` \| `[^`]+` \| `([^`]+)` \| `([^`]+)` \|", line)
        if m:
            out[m.group(1)] = (m.group(2), m.group(3), m.group(4))
    return out


def _git(*args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", *args], cwd=str(REPO_ROOT), capture_output=True, text=True, encoding="utf-8", check=False
    )


def git_is_shallow() -> bool:
    proc = _git("rev-parse", "--is-shallow-repository")
    return proc.returncode == 0 and proc.stdout.strip() == "true"


def git_checkpoint_error(sha: str) -> str | None:
    """RA-01/RA-03: true ancestry semantics. A checkpoint passes only when
    the object exists, is a commit, and is an ancestor of HEAD. Missing
    objects in a shallow checkout are UNVERIFIED (fail-closed), never PASS;
    present-but-non-ancestor commits (dangling/smuggled) are rejected."""
    proc = _git("cat-file", "-t", sha)
    if proc.returncode != 0:
        if git_is_shallow():
            return (
                f"checkpoint {sha} UNVERIFIED_SHALLOW: object absent in shallow checkout; "
                "re-run from a full-history checkout (CI fetch-depth: 0)"
            )
        return f"checkpoint {sha} unreachable: commit object missing from repository"
    obj_type = proc.stdout.strip()
    if obj_type != "commit":
        return f"checkpoint {sha} is object type {obj_type!r}, not a commit"
    anc = _git("merge-base", "--is-ancestor", sha, "HEAD")
    if anc.returncode != 0:
        return f"checkpoint {sha} is a commit object but NOT an ancestor of HEAD (provenance rejected)"
    return None


def _read_text_guarded(path: Path, label: str, errors: list[str]) -> str:
    try:
        return path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as exc:
        errors.append(f"UNREADABLE {label} {path}: {exc}")
        return ""


def _read_json_guarded(path: Path, label: str, errors: list[str]) -> Any:
    try:
        return strict_json_loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, ValueError) as exc:
        errors.append(f"UNREADABLE {label} {path}: {exc}")
        return {}


def _sqlite_contract_table_names() -> set[str] | None:
    """Pass 17 (P16-01): hermetic static derivation of the canonical
    table set from the SQLite STRICT contract — distinct CREATE TABLE
    names (the engine-symmetric canonical set; the PostgreSQL contract
    additionally declares child partitions, so it is not the static
    source). Returns None when the contract cannot be read/parsed."""
    path = SPEC_ROOT / "contracts" / "sql" / "sqlite_strict_v1_target.sql"
    try:
        txt = path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return None
    names = {
        m.group(1).lower()
        for m in re.finditer(r"CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:[a-z0-9_]+\.)?([a-z0-9_]+)", txt, re.I)
    }
    names.discard("schema_migrations")
    return names


def check_top_level_counts(stem: str, doc: Any, json_rows: list[dict[str, Any]]) -> list[str]:
    """RA-02: top-level count fields must equal recomputed row/distinct
    counts, so editing rows without updating the declared counts (or vice
    versa) fails closed."""
    errors: list[str] = []
    if not isinstance(doc, dict):
        return errors

    def want(field: str, computed: int) -> None:
        # P10-02c: absence is a defect, never a skip. Every declared
        # count field in the register contract is required-present.
        if field not in doc:
            errors.append(f"{stem}: missing required top-level field {field} (recomputed {computed})")
            return
        declared = doc.get(field)
        if type(declared) is not int:
            errors.append(f"{stem}: top-level {field}={declared!r} is not a strict int (recomputed {computed}; P12-04)")
        elif declared != computed:
            errors.append(f"{stem}: top-level {field}={declared} != recomputed {computed}")

    def distinct(field: str, id_field: str) -> int:
        seen: set[str] = set()
        for r in json_rows:
            for v in r.get(id_field) or []:
                seen.add(str(v))
        return len(seen)

    if stem == "review-findings-and-evidence-ledger":
        want("finding_count", len(json_rows))
    elif stem == "specification-acceptance-criteria":
        want("product_acceptance_criteria_count", len(json_rows))
        want("positive_scenario_count", sum(1 for r in json_rows if r.get("scenario_type") == "POSITIVE"))
        want("negative_scenario_count", sum(1 for r in json_rows if r.get("scenario_type") == "NEGATIVE"))
        unverified = sum(
            1 for r in json_rows
            if r.get("runtime_verification_status") == "UNVERIFIED_IN_PRODUCTION_RUNTIME_PENDING_TEEP05"
        )
        want("production_runtime_verified_count", len(json_rows) - unverified)
        want("mission_gate_criteria_count", len(doc.get("mission_gate_criteria") or []))
    elif stem == "conformance-test-vectors":
        want("vector_count", len(json_rows))
    elif stem == "historical-gap-reassessment-matrix":
        want("reassessment_dimension_count", len(json_rows))
    elif stem == "residual-risks-and-assurance-ledger":
        want("obligation_count", len(json_rows))
    elif stem == "canonical-error-catalog":
        want("error_count", len(json_rows))
    elif stem == "lifecycle-state-machines":
        want("lifecycle_count", len(json_rows))
    elif stem == "specification-traceability-matrix":
        # Pass 17 (P16-01): canonical_sql_table_count joins want() with a
        # rows-derived computed value, plus two independent anchors: the
        # golden count and the SQLite contract's static table set. A
        # wrong value, float/bool, missing field, or dual-side rows+
        # declared tamper (union drifting from the golden/contract set)
        # all fail here at the hermetic layer; the validator mirrors the
        # declared field against the live dual-engine canonical set.
        _canon_union: set[str] = set()
        for _r in json_rows:
            for _t in _r.get("sql_tables") or []:
                _canon_union.add(str(_t))
        want("canonical_sql_table_count", len(_canon_union))
        if len(_canon_union) != EXPECTED_CANONICAL_SQL_TABLE_COUNT:
            errors.append(
                f"{stem}: traceability sql_tables union {len(_canon_union)} != golden "
                f"{EXPECTED_CANONICAL_SQL_TABLE_COUNT} (canonical_sql_table_count dual-side drift guard, P16-01)"
            )
        _static_tables = _sqlite_contract_table_names()
        if _static_tables is None:
            errors.append(f"{stem}: cannot statically derive canonical tables from contracts/sql/sqlite_strict_v1_target.sql (P16-01)")
        elif _static_tables != _canon_union or len(_static_tables) != EXPECTED_CANONICAL_SQL_TABLE_COUNT:
            errors.append(
                f"{stem}: SQLite contract static table set ({len(_static_tables)}) != traceability union/golden "
                f"({EXPECTED_CANONICAL_SQL_TABLE_COUNT}) (canonical_sql_table_count contract anchor, P16-01)"
            )
        want("feature_count", len(json_rows))
        want("domain_count", len({str(r.get("domain_id")) for r in json_rows}))
        for field, id_field in (
            ("br_count", "br_ids"),
            ("brule_count", "brule_ids"),
            ("ac_count", "ac_ids"),
            ("lifecycle_count", "lifecycle_ids"),
            ("adr_count", "adr_ids"),
            ("strategic_decision_count", "strategic_decision_ids"),
            ("arch_count", "arch_ids"),
            ("nfr_count", "nfr_ids"),
            ("fnd_count", "fnd_ids"),
            ("inn_count", "inn_ids"),
        ):
            want(field, distinct(field, id_field))
    return errors


def check_checkpoint_integrity(checkpoints: list[dict[str, Any]]) -> list[str]:
    """P9-01 + P10-01 + P12-01: golden lineage count + unique SHAs + non-blank
    fields + ordered golden (SHA, role, description) identity set. Substituting a
    listed checkpoint with any other commit — even a genuine ancestor —
    fails here regardless of prose-count consistency."""
    errors: list[str] = []
    shas = [str(r.get("commit_sha", "")) for r in checkpoints]
    if len(shas) != EXPECTED_CHECKPOINT_COUNT:
        errors.append(
            f"findings ledger: checkpoints {len(shas)} != golden {EXPECTED_CHECKPOINT_COUNT} (duplicate/deletion drift)"
        )
    dups = sorted(k for k, c in Counter(shas).items() if c > 1)
    if dups:
        errors.append(f"findings ledger: duplicate checkpoint SHAs {dups[:3]} (unique-identity invariant violated)")
    if "" in shas:
        errors.append("findings ledger: blank checkpoint commit_sha present")
    for r in checkpoints:
        if not r.get("role") or not r.get("description"):
            errors.append(f"findings ledger: checkpoint {r.get('commit_sha', '?')} missing role/description")
            break
    for r in checkpoints:
        if r.get("reachable_from_head") is not True:
            errors.append(f"findings ledger: checkpoint {r.get('commit_sha', '?')} reachable_from_head is not true (derived claim drift)")
            break
    actual_triples = [(str(r.get("commit_sha", "")), str(r.get("role", "")), str(r.get("description", ""))) for r in checkpoints]
    if actual_triples != list(EXPECTED_CHECKPOINTS):
        drift = [
            f"index {i}: ledger={actual_triples[i] if i < len(actual_triples) else None} "
            f"golden={EXPECTED_CHECKPOINTS[i] if i < len(EXPECTED_CHECKPOINTS) else None}"
            for i in range(max(len(actual_triples), len(EXPECTED_CHECKPOINTS)))
            if (actual_triples[i] if i < len(actual_triples) else None)
            != (EXPECTED_CHECKPOINTS[i] if i < len(EXPECTED_CHECKPOINTS) else None)
        ][:3]
        errors.append(
            "findings ledger: checkpoint (SHA, role, description) identities drift from the golden ordered set "
            f"(P12-01 substitution guard): {drift}"
        )
    return errors


def check_severity_goldens(findings: list[dict[str, Any]]) -> list[str]:
    """P10-02a: every finding severity must match the golden issued
    severity for its id and belong to the typed severity enum. A
    dual-side severity swap (ledger + DOC-15 kept consistent) fails."""
    errors: list[str] = []
    actual: dict[str, str] = {}
    for r in findings:
        fid = str(r.get("finding_id", ""))
        sev = str(r.get("severity", ""))
        actual[fid] = sev
        if sev not in SEVERITY_ENUM:
            errors.append(f"findings ledger: {fid} severity {sev!r} outside the typed severity enum")
    if actual != EXPECTED_SEVERITIES:
        drift = sorted(
            k for k in set(actual) | set(EXPECTED_SEVERITIES)
            if actual.get(k) != EXPECTED_SEVERITIES.get(k)
        )[:5]
        errors.append(
            f"findings ledger: severity drift vs golden issued severities in {drift} "
            f"(ledger={{k: actual.get(k) for k in drift}}, golden={{k: EXPECTED_SEVERITIES.get(k) for k in drift}})"
        )
    return errors


def check_mac_goldens(mac_statuses: dict[str, str]) -> list[str]:
    """P10-02b: MAC verification statuses must equal the golden map.
    A dual-side status downgrade (JSON + DOC-15 kept consistent) fails."""
    if mac_statuses != EXPECTED_MAC_STATUSES:
        drift = sorted(
            k for k in set(mac_statuses) | set(EXPECTED_MAC_STATUSES)
            if mac_statuses.get(k) != EXPECTED_MAC_STATUSES.get(k)
        )[:5]
        return [
            f"MAC statuses drift from golden map in {drift} "
            f"(register={{k: mac_statuses.get(k) for k in drift}}, golden={{k: EXPECTED_MAC_STATUSES.get(k) for k in drift}})"
        ]
    return []


def check_finding_goldens(
    findings: list[dict[str, Any]],
    expected_hashes: dict[str, str] | None = None,
    expected_statuses: dict[str, str] | None = None,
) -> list[str]:
    """P12-01: per-finding immutable-text hashes and governance-controlled
    resolution statuses must equal the golden maps. Dual-side tampering
    of provenance, reviewer, summaries, evidence locations, or resolution
    status (ledger JSON+CSV kept consistent) fails here."""
    if expected_hashes is None:
        expected_hashes = EXPECTED_FINDING_HASHES
    if expected_statuses is None:
        expected_statuses = EXPECTED_RESOLUTION_STATUSES
    errors: list[str] = []
    actual_hashes: dict[str, str] = {}
    actual_statuses: dict[str, str] = {}
    for r in findings:
        fid = str(r.get("finding_id") or "")
        actual_hashes[fid] = finding_row_hash(r)
        actual_statuses[fid] = str(r.get("resolution_status", ""))
    if actual_hashes != expected_hashes:
        drift = sorted(k for k in set(actual_hashes) | set(expected_hashes) if actual_hashes.get(k) != expected_hashes.get(k))[:5]
        errors.append(f"findings ledger: immutable-text hash drift vs golden pinning in {drift} (P12-01)")
    if actual_statuses != expected_statuses:
        drift = sorted(k for k in set(actual_statuses) | set(expected_statuses) if actual_statuses.get(k) != expected_statuses.get(k))[:5]
        errors.append(f"findings ledger: resolution_status drift vs governance golden map in {drift} (P12-01)")
    return errors


def check_obligation_goldens(
    items: list[dict[str, Any]],
    expected_hashes: dict[str, str] | None = None,
    expected_statuses: dict[str, str] | None = None,
) -> list[str]:
    """P12-01 same-class sweep: every assurance obligation text record and
    status must equal its golden pin. A dual-side status downgrade of any
    obligation (not only REV/CTV/REL/SC) fails here."""
    if expected_hashes is None:
        expected_hashes = EXPECTED_OBLIGATION_HASHES
    if expected_statuses is None:
        expected_statuses = EXPECTED_OBLIGATION_STATUSES
    errors: list[str] = []
    actual_hashes: dict[str, str] = {}
    actual_statuses: dict[str, str] = {}
    for o in items:
        oid = str(o.get("id") or "")
        actual_hashes[oid] = obligation_row_hash(o)
        actual_statuses[oid] = str(o.get("status", ""))
    if actual_hashes != expected_hashes:
        drift = sorted(k for k in set(actual_hashes) | set(expected_hashes) if actual_hashes.get(k) != expected_hashes.get(k))[:5]
        errors.append(f"residual ledger: obligation text-hash drift vs golden pinning in {drift} (P12-01)")
    if actual_statuses != expected_statuses:
        drift = sorted(k for k in set(actual_statuses) | set(expected_statuses) if actual_statuses.get(k) != expected_statuses.get(k))[:5]
        errors.append(f"residual ledger: obligation status drift vs governance golden map in {drift} (P12-01)")
    return errors


def check_provenance_breakdown(findings: list[dict[str, Any]], declared: Any) -> list[str]:
    """P9-02: provenance_breakdown must equal per-class recomputation,
    not merely sum to the finding count."""
    if not isinstance(declared, dict):
        return ["findings ledger: provenance_breakdown is not an object"]
    actual = Counter(str(r.get("provenance_class", "")) for r in findings)
    # P14-01: strict-int dict equality (floats/bools are type drift even
    # when numerically equal, e.g. 4.0 == 4 or True == 1).
    if not strict_int_dict_eq(declared, dict(actual)):
        drift = _strict_dict_drift_keys(declared, dict(actual))
        return [f"findings ledger: provenance_breakdown per-class drift in {drift} (recomputed from finding rows; strict-int required, P14-01)"]
    return []


def check_ctv_coverage_breakdown(rows: list[dict[str, Any]], coverage: Any) -> list[str]:
    """P9-02: row-derivable CTV coverage_breakdown fields must equal
    recomputation from vector rows. actual_execution_coverage_count is
    execution-derived (validator layer L5): its value is intentionally
    not recomcomputed here, but P14-01 requires it to be present as a
    strict int (L1 typing is the gate's, value equality is L5's).
    The gate verifies its row-derivable neighbours, the golden axes,
    and the method breakdown (strict-int dict, P14-01)."""
    if not isinstance(coverage, dict):
        return ["conformance-test-vectors: coverage_breakdown is not an object"]
    errors: list[str] = []
    structural = sum(1 for v in rows if v.get("structurally_validated") is True)
    ref = sum(1 for v in rows if v.get("reference_oracle_verified") is True)
    exe = sum(1 for v in rows if v.get("executable_contract_verified") is True)
    dual = sum(1 for v in rows if v.get("reference_oracle_verified") and v.get("executable_contract_verified"))
    prod = sum(1 for v in rows if v.get("production_runtime_verified") is True)
    unverified = sum(1 for v in rows if v.get("production_verification_status") == "UNVERIFIED_IN_PRODUCTION_RUNTIME")
    expected = {
        "registered_count": len(rows),
        "intended_coverage_count": len(rows),
        "structural_validation_count": structural,
        "reference_oracle_verification_count": ref,
        "reference_model_verification_count": ref,
        "executable_contract_verification_count": exe,
        "dual_contract_and_oracle_verification_count": dual,
        "production_runtime_verification_count": prod,
        "unverified_in_production_runtime_count": unverified,
    }
    for field, want in sorted(expected.items()):
        if not _strict_int_eq(coverage.get(field), want):
            errors.append(f"conformance-test-vectors: coverage_breakdown.{field}={coverage.get(field)} != recomputed {want}")
    methods = Counter(str(v.get("verification_method", "")) for v in rows)
    # P14-01: strict-int dict equality for the method breakdown.
    if not strict_int_dict_eq(coverage.get("verification_method_breakdown"), dict(methods)):
        errors.append("conformance-test-vectors: coverage_breakdown.verification_method_breakdown != recomputed method counts (strict-int required, P14-01)")
    # P14-01: actual_execution_coverage_count is L5-owned for value, but
    # its presence and strict-int type are L1 and enforced here.
    if "actual_execution_coverage_count" not in coverage:
        errors.append("conformance-test-vectors: coverage_breakdown.actual_execution_coverage_count missing (strict int required, P14-01)")
    elif type(coverage.get("actual_execution_coverage_count")) is not int:
        errors.append(
            f"conformance-test-vectors: coverage_breakdown.actual_execution_coverage_count="
            f"{coverage.get('actual_execution_coverage_count')!r} is not a strict int (P14-01)"
        )
    return errors


def check_execution_report_totals(report: Any) -> list[str]:
    """P9-02 (L4): conformance-execution-report internal totals must
    equal recomputation from its per-vector rows."""
    if not isinstance(report, dict):
        return ["conformance-execution-report: not an object"]
    errors: list[str] = []
    vectors = report.get("vectors") or []
    if not _strict_int_eq(report.get("total_vectors"), len(vectors)):
        errors.append(f"conformance-execution-report: total_vectors={report.get('total_vectors')} != rows {len(vectors)}")
    # P14-01/O-1: strict non-negative int leaf fields (no int() coercion).
    leaf_sums, leaf_errors = _report_leaf_sums(vectors)
    errors.extend(leaf_errors)
    leaf_tot = leaf_sums["input_leaf_count"]
    leaf_sens = leaf_sums["causally_sensitive_leaf_count"]
    unread = leaf_sums["unread_input_key_count"]
    if not _strict_int_eq(report.get("total_input_leaves_perturbed"), leaf_tot):
        errors.append(f"conformance-execution-report: total_input_leaves_perturbed={report.get('total_input_leaves_perturbed')} != sum {leaf_tot}")
    if not _strict_int_eq(report.get("causally_sensitive_input_leaves_verified"), leaf_sens):
        errors.append(f"conformance-execution-report: causally_sensitive={report.get('causally_sensitive_input_leaves_verified')} != sum {leaf_sens}")
    if not _strict_int_eq(report.get("unread_input_keys_total"), unread):
        errors.append(f"conformance-execution-report: unread_input_keys_total={report.get('unread_input_keys_total')} != sum {unread}")
    five = report.get("five_way_verification_distinction") or {}
    if not isinstance(five, dict):
        errors.append("conformance-execution-report: five_way_verification_distinction is not an object (P16-02)")
        five = {}
    # Pass 17 (P16-02): every golden resolution below is an explicit
    # expected constant. The previous EXPECTED_CTV_AXES.get("dual", val)
    # fallback degenerated dual verification to a type check because the
    # axes map has no "dual" key — expected defaulted to the actual
    # value. Missing fields resolve to None here and fail strict-int
    # equality against the explicit golden (never a skip). Top-level
    # mirrors and the remaining five-way mirrors join the map so no
    # declared count surface in the report escapes golden comparison
    # at this layer (live values remain L5-generated; see DOC-15 §12).
    golden_map: dict[str, int] = {
        "structural_validation_count": EXPECTED_CTV_AXES["structurally_validated"],
        "reference_oracle_verification_count": EXPECTED_CTV_AXES["reference_oracle_verified"],
        "executable_contract_verification_count": EXPECTED_CTV_AXES["executable_contract_verified"],
        "dual_contract_and_oracle_verification_count": EXPECTED_CTV_DUAL,
        "production_runtime_verification_count": EXPECTED_CTV_AXES["production_runtime_verified"],
        "intended_coverage_count": EXPECTED_CTV_AXES["registered"],
        "reference_model_verification_count": EXPECTED_CTV_AXES["reference_oracle_verified"],
    }
    declared_map: dict[str, Any] = {
        "structural_validation_count": report.get("structural_validation_count"),
        "reference_oracle_verification_count": report.get("reference_oracle_verification_count"),
        "executable_contract_verification_count": five.get("executable_contract_verification_count"),
        "dual_contract_and_oracle_verification_count": five.get("dual_contract_and_oracle_verification_count"),
        "production_runtime_verification_count": five.get("production_runtime_verification_count"),
        "intended_coverage_count": five.get("intended_coverage_count"),
        "reference_model_verification_count": five.get("reference_model_verification_count"),
    }
    # Top-level mirrors of the same axes (generated duplicates): each
    # must independently equal the same explicit golden.
    mirror_map: dict[str, Any] = {
        "executable_contract_verification_count": report.get("executable_contract_verification_count"),
        "dual_contract_and_oracle_verification_count": report.get("dual_contract_and_oracle_verification_count"),
        "production_runtime_verification_count": report.get("production_runtime_verification_count"),
    }
    for field, golden in sorted(golden_map.items()):
        val = declared_map[field]
        if not _strict_int_eq(val, golden):
            errors.append(f"conformance-execution-report: {field}={val!r} drifts from golden {golden} (P16-02)")
    for field, val in sorted(mirror_map.items()):
        golden = golden_map[field]
        if not _strict_int_eq(val, golden):
            errors.append(f"conformance-execution-report: top-level {field}={val!r} drifts from golden {golden} (P16-02 mirror)")
    # actual_execution_coverage_count is execution-derived (L5-owned
    # value): the gate recomputes it from the report's own per-vector
    # rows under the validator's definition (engines invoked and exact
    # deep equality verified) and enforces strict-int typing.
    _actual_exec = sum(
        1 for _v in vectors
        if isinstance(_v, dict) and _v.get("engines_invoked") and _v.get("exact_deep_equality_verified")
    ) if isinstance(vectors, list) else 0
    if not _strict_int_eq(five.get("actual_execution_coverage_count"), _actual_exec):
        errors.append(
            f"conformance-execution-report: actual_execution_coverage_count={five.get('actual_execution_coverage_count')!r} "
            f"!= recomputed { _actual_exec} from per-vector rows (P16-02; value remains L5-owned)"
        )
    # Remaining declared report surfaces derivable from the report rows
    # themselves (same-class completion): method breakdown, unverified
    # leaf remainder, and the zero-exception invariant.
    _methods = Counter(str(_v.get("verification_method", "")) for _v in vectors if isinstance(_v, dict)) if isinstance(vectors, list) else Counter()
    if not strict_int_dict_eq(report.get("verification_method_breakdown"), dict(_methods)):
        errors.append("conformance-execution-report: verification_method_breakdown != recomputed per-vector method counts (strict-int required, P16-02)")
    if not _strict_int_eq(report.get("perturbation_unverified_leaf_count"), leaf_tot - leaf_sens):
        errors.append(
            f"conformance-execution-report: perturbation_unverified_leaf_count={report.get('perturbation_unverified_leaf_count')!r} "
            f"!= input-sensitized remainder {leaf_tot - leaf_sens} (P16-02)"
        )
    if not _strict_int_eq(report.get("counterfactual_harness_or_infra_exceptions"), 0):
        errors.append(
            f"conformance-execution-report: counterfactual_harness_or_infra_exceptions={report.get('counterfactual_harness_or_infra_exceptions')!r} "
            "is not the strict-int zero-exception invariant (P16-02)"
        )
    # Execution-invariant booleans: the gate enforces the declared
    # invariant values (True); live regeneration/sampling remains L5.
    if report.get("shuffled_execution_order_determinism_verified") is not True:
        errors.append("conformance-execution-report: shuffled_execution_order_determinism_verified is not true (P16-02 invariant)")
    _harness = report.get("harness_self_check")
    if not isinstance(_harness, dict) or not _harness or any(_v is not True for _v in _harness.values()):
        errors.append("conformance-execution-report: harness_self_check must be a non-empty object with every value true (P16-02 invariant)")
    return errors


def check_report_register_consistency(report: Any, register_vectors: Any) -> tuple[int, list[str]]:
    """Pass 17 (P16-02 same-class completion): per-vector report rows
    must agree with the conformance register (intended axes) vector by
    vector. Returns (drift, errors) where drift counts vectors whose
    measured (report) executable/reference/method axes differ from the
    intended (register) axes — the hermetic counterpart of the
    validator's live AUDIT-P5-04 drift assert. The validator owns the
    live measurement; this gate proves the persisted report rows match
    the register so a tampered report cannot silently re-axis a vector."""
    errors: list[str] = []
    if not isinstance(report, dict) or not isinstance(register_vectors, list):
        return 0, ["conformance-execution-report/register: cannot cross-check (bad shapes) (P16-02)"]
    reg_by_id: dict[str, dict[str, Any]] = {}
    for _v in register_vectors:
        if isinstance(_v, dict) and _v.get("vector_id"):
            reg_by_id[str(_v["vector_id"])] = _v
    rows = report.get("vectors")
    if not isinstance(rows, list):
        return 0, ["conformance-execution-report: vectors is not a list (P16-02)"]
    seen: set[str] = set()
    for _r in rows:
        if not isinstance(_r, dict):
            errors.append("conformance-execution-report: vector row is not an object (P16-02)")
            continue
        vid = str(_r.get("vector_id", "?"))
        seen.add(vid)
        reg = reg_by_id.get(vid)
        if reg is None:
            errors.append(f"conformance-execution-report: vector {vid} has no register row (P16-02)")
            continue
        if _r.get("structurally_validated") is not True:
            errors.append(f"conformance-execution-report: vector {vid} structurally_validated is not true (P16-02 invariant)")
        if _r.get("production_runtime_verified") is not False:
            errors.append(f"conformance-execution-report: vector {vid} production_runtime_verified is not false (P16-02 invariant; L6 remains 0)")
        _exp = reg.get("expected_output")
        _want_keys = len(_exp) if isinstance(_exp, dict) else -1
        if type(_r.get("expected_output_key_count")) is not int or _r.get("expected_output_key_count") != _want_keys:
            errors.append(
                f"conformance-execution-report: vector {vid} expected_output_key_count={_r.get('expected_output_key_count')!r} "
                f"!= register expected_output keys {_want_keys} (strict int required, P16-02)"
            )
        if type(_r.get("verified_output_key_count")) is not int or _r.get("verified_output_key_count") < 0:  # type: ignore[operator]
            errors.append(f"conformance-execution-report: vector {vid} verified_output_key_count={_r.get('verified_output_key_count')!r} is not a strict non-negative int (P16-02)")
        if _r.get("suite") != reg.get("suite"):
            errors.append(f"conformance-execution-report: vector {vid} suite drift vs register (P16-02)")
    missing = sorted(set(reg_by_id) - seen)
    if missing:
        errors.append(f"conformance-execution-report: register vectors missing from report {missing[:3]} (P16-02)")
    # Declared-counter semantics (mirroring the validator): one drift
    # increment per vector whose measured axes differ from intended,
    # per unknown report vector, and per register vector absent from
    # the report.
    drift = len(missing)
    for _r in rows:
        if not isinstance(_r, dict):
            continue
        _reg = reg_by_id.get(str(_r.get("vector_id", "")))
        if _reg is None:
            drift += 1
            continue
        if (
            _r.get("executable_contract_verified") != bool(_reg.get("executable_contract_verified"))
            or _r.get("reference_oracle_verified") != bool(_reg.get("reference_oracle_verified"))
            or _r.get("verification_method") != _reg.get("verification_method")
        ):
            drift += 1
    return drift, errors


def _historical_findings_count(rev: str) -> int | None:
    """Pass 17 (P16-01): findings count in the ledger tree at `rev`
    (immutable git history). Returns None when the tree/object cannot
    be read (shallow checkout, unknown rev) — callers fail closed."""
    proc = subprocess.run(
        ["git", "show", f"{rev}:docs/teep/04-specifications/data/review-findings-and-evidence-ledger.json"],
        cwd=str(REPO_ROOT), capture_output=True, check=False,
    )
    if proc.returncode != 0:
        return None
    try:
        doc = strict_json_loads(proc.stdout.decode("utf-8"))
    except (UnicodeDecodeError, ValueError):
        return None
    findings = doc.get("findings") if isinstance(doc, dict) else None
    return len(findings) if isinstance(findings, list) else None


def check_checkpoint_findings_logged(
    checkpoint_doc: Any,
    historical_counter: Any = None,
) -> list[str]:
    """Pass 17 (P16-01): every pass block's findings_logged must be a
    strict int equal to BOTH its golden pin and the findings count in
    the ledger at that block's own anchor commit (historical trees for
    historical blocks; HEAD for the newest block). Historical counts
    are never compared with the current ledger. `historical_counter`
    maps rev -> count|None and is injectable for self-tests; the
    default resolves through immutable git history."""
    if historical_counter is None:
        historical_counter = _historical_findings_count
    errors: list[str] = []
    doc = checkpoint_doc if isinstance(checkpoint_doc, dict) else {}
    for block, (anchor, golden) in sorted(EXPECTED_CHECKPOINT_FINDINGS_LOGGED.items()):
        blk = doc.get(block)
        if not isinstance(blk, dict):
            errors.append(f"checkpoint {block}: pass block missing (findings_logged unverifiable, P16-01)")
            continue
        if "findings_logged" not in blk:
            errors.append(f"checkpoint {block}: findings_logged missing (strict int required, P16-01)")
            continue
        declared = blk.get("findings_logged")
        if not strict_int_eq(declared, golden):
            errors.append(
                f"checkpoint {block}: findings_logged={declared!r} is not the strict-int golden {golden} (P16-01)"
            )
            continue
        hist = historical_counter(anchor)
        if hist is None:
            errors.append(
                f"checkpoint {block}: cannot read historical ledger at anchor {anchor} "
                f"for findings_logged={golden} verification (P16-01; full-history checkout required)"
            )
        elif hist != golden:
            errors.append(
                f"checkpoint {block}: findings_logged={golden} != historical ledger count {hist} at anchor {anchor} (P16-01)"
            )
    # Any other block carrying findings_logged is an unverified surface
    # by definition: new blocks must join the golden map in the same change.
    for key, val in sorted(doc.items()):
        if key not in EXPECTED_CHECKPOINT_FINDINGS_LOGGED and isinstance(val, dict) and "findings_logged" in val:
            errors.append(f"checkpoint {key}: findings_logged present but block has no golden anchor (P16-01: unpinned blocks fail closed)")
    return errors


def check_formal_acceptance(record: Any) -> list[str]:
    """DEC-102: the durable formal-acceptance record must verify against
    the golden identity (decision, independent APPROVE verdict, exact
    audited commit, audit-report SHA-256, MAC-T04-12-under-DEC-101
    confirmation, mandatory dispositions). Any drift fails closed, which
    also invalidates the one authorized RR-T04-REV-01 closure."""
    errors: list[str] = []
    doc = record if isinstance(record, dict) else {}
    if not isinstance(record, dict):
        errors.append("formal acceptance record missing or not an object (DEC-102 fail-closed)")
        return errors
    if doc.get("decision") != ACCEPTANCE_DECISION:
        errors.append(f"formal acceptance decision={doc.get('decision')!r} != golden {ACCEPTANCE_DECISION}")
    audit = doc.get("independent_audit") if isinstance(doc.get("independent_audit"), dict) else {}
    if audit.get("verdict") != "APPROVE":
        errors.append(f"formal acceptance independent-audit verdict={audit.get('verdict')!r} != APPROVE (DEC-102)")
    if audit.get("audited_commit") != ACCEPTANCE_AUDITED_COMMIT:
        errors.append(f"formal acceptance audited_commit={audit.get('audited_commit')!r} != golden {ACCEPTANCE_AUDITED_COMMIT}")
    if audit.get("report_sha256") != ACCEPTANCE_REPORT_SHA256:
        errors.append("formal acceptance audit-report SHA-256 != golden pin (DEC-102)")
    auth = doc.get("authorization") if isinstance(doc.get("authorization"), dict) else {}
    if auth.get("mac_t04_12_dec101_reading_confirmed") is not True:
        errors.append("formal acceptance lacks Founder & Coordinator confirmation of the MAC-T04-12 reading under DEC-101")
    conds = doc.get("mandatory_criterion_dispositions")
    met_conds = {
        str(c.get("id")) for c in conds if isinstance(c, dict) and c.get("disposition") == "MET"
    } if isinstance(conds, list) else set()
    want_conds = {f"COND-{i}" for i in range(1, 7)}
    if not want_conds.issubset(met_conds):
        errors.append(f"formal acceptance mandatory dispositions incomplete: met={sorted(met_conds)} (DEC-102)")
    macs = doc.get("mac_dispositions")
    met_macs = {
        str(m.get("id")) for m in macs
        if isinstance(m, dict) and str(m.get("disposition", "")).startswith("MET")
    } if isinstance(macs, list) else set()
    want_macs = {f"MAC-T04-{i:02d}" for i in range(1, 13)}
    if not want_macs.issubset(met_macs):
        errors.append(f"formal acceptance MAC dispositions incomplete: met={sorted(met_macs)} (DEC-102)")
    closure = doc.get("closure") if isinstance(doc.get("closure"), dict) else {}
    if closure.get("obligation_id") != ACCEPTANCE_OBLIGATION_ID:
        errors.append(f"formal acceptance closure obligation_id={closure.get('obligation_id')!r} != {ACCEPTANCE_OBLIGATION_ID}")
    if closure.get("to_status") != ACCEPTANCE_CLOSED_STATUS:
        errors.append(f"formal acceptance closure to_status={closure.get('to_status')!r} != golden {ACCEPTANCE_CLOSED_STATUS}")
    invariants = doc.get("preserved_invariants") if isinstance(doc.get("preserved_invariants"), dict) else {}
    if not strict_int_eq(invariants.get("findings_logged"), 77):
        errors.append("formal acceptance preserved findings_logged != strict-int 77 (DEC-102)")
    if not strict_int_eq(invariants.get("assurance_obligations_total"), 106):
        errors.append("formal acceptance preserved assurance obligations != strict-int 106 (DEC-102)")
    return errors


def unauthorized_closures(rows: Any, acceptance_valid: bool) -> int:
    """Count obligation rows whose status is neither an open status nor
    the single authorized DEC-102 closure (RR-T04-REV-01 carrying the
    closed status while the formal-acceptance record verifies). This is
    the computed premature_closures quantity at both layers."""
    count = 0
    for row in rows or []:
        if not isinstance(row, dict):
            count += 1
            continue
        status = row.get("status")
        if status in ACCEPTANCE_OPEN_STATUSES:
            continue
        if (
            acceptance_valid
            and row.get("id") == ACCEPTANCE_OBLIGATION_ID
            and status == ACCEPTANCE_CLOSED_STATUS
        ):
            continue
        count += 1
    return count


def check_summary_trace_counts(trace: Any, expected: dict[str, int]) -> list[str]:
    """P9-02 (L4): selected validation-summary traceability counts must
    equal values recomputed from the registers / execution report."""
    if not isinstance(trace, dict):
        return ["validation-summary: traceability_conformance_and_risks is not an object"]
    errors: list[str] = []
    for field, want in sorted(expected.items()):
        if not _strict_int_eq(trace.get(field), want):
            errors.append(f"validation-summary: traceability.{field}={trace.get(field)} != recomputed {want}")
    return errors


def run_checks() -> tuple[dict[str, Any], list[str]]:
    errors: list[str] = []
    checks: dict[str, Any] = {}
    docs: dict[str, Any] = {}
    register_rows: dict[str, list[dict[str, Any]]] = {}

    for stem in REGISTERS:
        try:
            doc, json_rows, csv_rows = load_register(stem)
        except ConsistencyLoadError as exc:
            errors.append(f"UNREADABLE register: {exc}")
            checks[f"register_{stem}"] = -1
            continue
        docs[stem] = doc
        register_rows[stem] = json_rows
        errors.extend(check_register(stem, json_rows, csv_rows))
        errors.extend(check_golden_counts(stem, len(json_rows), len(csv_rows)))
        errors.extend(check_top_level_counts(stem, doc, json_rows))
        checks[f"register_{stem}"] = len(json_rows)

    findings_doc = docs.get("review-findings-and-evidence-ledger") or {}
    findings = findings_doc.get("findings") or []
    checkpoints = findings_doc.get("verified_git_checkpoints") or []
    checks["findings_logged"] = len(findings)
    # P9-02: per-class provenance recomputation (sum-only was insufficient).
    errors.extend(check_provenance_breakdown(findings, findings_doc.get("provenance_breakdown")))
    distinct_passes = len({r["review_pass"] for r in findings if r.get("review_pass")})
    checks["review_passes"] = distinct_passes
    checks["git_checkpoints"] = len(checkpoints)
    # P9-01: golden checkpoint lineage + unique SHAs.
    errors.extend(check_checkpoint_integrity(checkpoints))
    # P10-02a: golden issued severities (dual-side swap guard).
    errors.extend(check_severity_goldens(findings))
    # P12-01: golden immutable-text hashes + resolution statuses.
    errors.extend(check_finding_goldens(findings))
    for r in findings:
        if not r.get("resolution_status"):
            errors.append(f"findings ledger: {r.get('finding_id')} has empty resolution_status")
        if not r.get("severity"):
            errors.append(f"findings ledger: {r.get('finding_id')} has empty severity")
        if not r.get("reviewer"):
            errors.append(f"findings ledger: {r.get('finding_id')} has empty reviewer")

    doc15_text = _read_text_guarded(DOC15, "DOC-15", errors)
    header = parse_doc15_header_counts(doc15_text)
    if header != (len(findings), distinct_passes, len(checkpoints)):
        errors.append(f"DOC-15 header counts {header} != ledger {(len(findings), distinct_passes, len(checkpoints))}")
    table_shas = parse_doc15_checkpoint_shas(doc15_text)
    ledger_shas = {r["commit_sha"] for r in checkpoints if r.get("commit_sha")}
    if table_shas != ledger_shas:
        errors.append(f"DOC-15 §1 checkpoint set drift: table-only={sorted(table_shas - ledger_shas)[:3]} ledger-only={sorted(ledger_shas - table_shas)[:3]}")
    # P9-01: §1 row count must equal ledger checkpoint count (a duplicated
    # §1 row collapses in the set comparison above but not in row count).
    _s1_shas, s1_rows = parse_doc15_checkpoint_rows(doc15_text)
    if s1_rows != len(checkpoints):
        errors.append(f"DOC-15 §1 checkpoint rows {s1_rows} != ledger checkpoints {len(checkpoints)} (duplicate/missing row)")
    # P10-01: ordered (SHA, role, description) triple equality between
    # DOC-15 §1 and the ledger. Role/description drift that preserves
    # the SHA set (e.g. a JSON-only role swap) fails here.
    doc15_triples = parse_doc15_checkpoint_tuples(doc15_text)
    ledger_triples = [
        (str(r.get("commit_sha", "")), str(r.get("role", "")), str(r.get("description", "")))
        for r in checkpoints
    ]
    if doc15_triples != ledger_triples:
        drift = [
            f"index {i}: doc15={doc15_triples[i] if i < len(doc15_triples) else None} "
            f"ledger={ledger_triples[i] if i < len(ledger_triples) else None}"
            for i in range(max(len(doc15_triples), len(ledger_triples)))
            if (doc15_triples[i] if i < len(doc15_triples) else None)
            != (ledger_triples[i] if i < len(ledger_triples) else None)
        ][:3]
        errors.append(f"DOC-15 §1 ordered (SHA, role, description) triples drift from ledger (P10-01): {drift}")
    doc15_ids, doc15_rows = parse_doc15_finding_rows(doc15_text)
    ledger_ids = {r["finding_id"] for r in findings if r.get("finding_id")}
    if doc15_ids != ledger_ids:
        errors.append(f"DOC-15 §4 finding IDs drift: doc-only={sorted(doc15_ids - ledger_ids)[:3]} ledger-only={sorted(ledger_ids - doc15_ids)[:3]}")
    if doc15_rows != len(ledger_ids):
        errors.append(f"DOC-15 §4 data rows {doc15_rows} != ledger findings {len(ledger_ids)} (injected/dropped row)")
    # P10-02a: DOC-15 §4 severity cells must equal ledger severities
    # (which are themselves golden-pinned by check_severity_goldens).
    doc15_severities = parse_doc15_finding_severities(doc15_text)
    ledger_severities = {str(r.get("finding_id")): str(r.get("severity", "")) for r in findings if r.get("finding_id")}
    if doc15_severities != ledger_severities:
        sev_drift = sorted(
            k for k in set(doc15_severities) | set(ledger_severities)
            if doc15_severities.get(k) != ledger_severities.get(k)
        )[:5]
        errors.append(f"DOC-15 §4 severity cells drift from ledger in {sev_drift} (P10-02a)")
    # P12-01: DOC-15 section 4 structured cells must equal the ledger
    # (which is itself hash/status golden-pinned above).
    doc15_struct = parse_doc15_finding_structured(doc15_text)
    ledger_struct = {
        str(r.get("finding_id")): (str(r.get("review_pass", "")), str(r.get("provenance_class", "")), str(r.get("resolution_status", "")))
        for r in findings if r.get("finding_id")
    }
    if doc15_struct != ledger_struct:
        struct_drift = sorted(
            k for k in set(doc15_struct) | set(ledger_struct)
            if doc15_struct.get(k) != ledger_struct.get(k)
        )[:5]
        errors.append(f"DOC-15 §4 structured cells (review_pass/provenance_class/resolution_status) drift from ledger in {struct_drift} (P12-01)")

    doc00_text = _read_text_guarded(DOC00, "DOC-00", errors)
    m00 = re.search(r"`(\d+)` verified immutable git baseline SHAs", doc00_text)
    if not m00 or int(m00.group(1)) != len(checkpoints):
        errors.append(f"DOC-00 checkpoint count {m00.group(1) if m00 else None} != ledger {len(checkpoints)}")

    ac_doc = docs.get("specification-acceptance-criteria") or {}
    mac_json = {
        str(r.get("gate_criterion_id")): str(r.get("verification_status", ""))
        for r in (ac_doc.get("mission_gate_criteria") or [])
        if isinstance(r, dict) and r.get("gate_criterion_id")
    }
    mac_doc = parse_doc15_mac_statuses(doc15_text)
    if mac_doc != mac_json:
        errors.append(f"DOC-15 §2 MAC statuses drift: doc-only={sorted(set(mac_doc) - set(mac_json))} json-only={sorted(set(mac_json) - set(mac_doc))} value-drift={[k for k in mac_doc.keys() & mac_json.keys() if mac_doc[k] != mac_json[k]][:3]}")
    # P10-02b: golden MAC status map (dual-side downgrade guard). DOC-15
    # is pinned transitively through the doc==register equality above.
    errors.extend(check_mac_goldens(mac_json))
    checks["mac_criteria"] = len(mac_json)

    # Cross-register invariants (RA-02 same-class sweep).
    error_codes = {str(r.get("error_code")) for r in register_rows.get("canonical-error-catalog", [])}
    lc_rows = register_rows.get("lifecycle-state-machines", [])
    lc_codes: set[str] = set()
    for m in lc_rows:
        for t in m.get("forbidden_transitions") or []:
            if isinstance(t, dict) and t.get("canonical_error_code"):
                lc_codes.add(str(t["canonical_error_code"]))
    if not lc_codes <= error_codes:
        errors.append(f"lifecycle forbidden codes missing from error catalog: {sorted(lc_codes - error_codes)[:5]}")
    ac_ids = {str(r.get("ac_id")) for r in register_rows.get("specification-acceptance-criteria", [])}
    trace_rows = register_rows.get("specification-traceability-matrix", [])
    trace_ac: set[str] = set()
    trace_lc: set[str] = set()
    for r in trace_rows:
        trace_ac.update(str(x) for x in (r.get("ac_ids") or []))
        trace_lc.update(str(x) for x in (r.get("lifecycle_ids") or []))
    if trace_ac != ac_ids:
        errors.append(f"traceability ac_ids union != acceptance ac_id set (trace-only={len(trace_ac - ac_ids)} ac-only={len(ac_ids - trace_ac)})")
    lc_ids = {str(r.get("lifecycle_id")) for r in lc_rows}
    if trace_lc != lc_ids:
        errors.append(f"traceability lifecycle_ids union != lifecycle register (trace-only={len(trace_lc - lc_ids)} lc-only={len(lc_ids - trace_lc)})")
    vec_rows = register_rows.get("conformance-test-vectors", [])
    for axis, expected in EXPECTED_CTV_AXES.items():
        actual = sum(1 for v in vec_rows if v.get(axis) is True)
        if actual != expected:
            errors.append(f"CTV axis {axis}={actual} != golden {expected}")
    dual = sum(1 for v in vec_rows if v.get("reference_oracle_verified") and v.get("executable_contract_verified"))
    if dual != EXPECTED_CTV_DUAL:
        errors.append(f"CTV dual-verified={dual} != golden {EXPECTED_CTV_DUAL}")
    checks["ctv_dual_verified"] = dual
    # P9-02: coverage_breakdown object recomputed from rows (row-derivable fields).
    ctv_doc_obj = docs.get("conformance-test-vectors") or {}
    errors.extend(check_ctv_coverage_breakdown(vec_rows, ctv_doc_obj.get("coverage_breakdown")))

    residual_rows = register_rows.get("residual-risks-and-assurance-ledger", [])
    obligations = {str(o.get("id")): o.get("status") for o in residual_rows}
    # P12-01 same-class sweep: every obligation hash/status golden-pinned.
    errors.extend(check_obligation_goldens(residual_rows))
    summary = _read_json_guarded(SUMMARY_JSON, "validation-summary", errors)
    trace = summary.get("traceability_conformance_and_risks", {}) if isinstance(summary, dict) else {}
    # DEC-102: the RR-T04-REV-01 closure is authorized only while the
    # durable formal-acceptance record verifies against its golden
    # identity; a missing/tampered record fails closed here and makes
    # the closure an unauthorized (premature) closure below.
    acceptance_doc = _read_json_guarded(ACCEPTANCE_JSON, "formal-acceptance-record", errors)
    acceptance_errors = check_formal_acceptance(acceptance_doc)
    errors.extend(acceptance_errors)
    acceptance_valid = not acceptance_errors
    checks["formal_acceptance_dec_102"] = acceptance_valid
    expected_statuses = {
        "RR-T04-REV-01": EXPECTED_OBLIGATION_STATUSES[ACCEPTANCE_OBLIGATION_ID],
        "RR-T04-CTV-01": "OPEN_UNVERIFIED_IN_PRODUCTION",
        "GATE-REL-07": "BLOCKED",
        # P10 supply-chain downstream obligations (SC-01..03): recorded
        # OPEN at the TEEP-04 gate; closure requires a Founder-authorized
        # lockfile remediation, never silent drift.
        "RR-T04-SC-01": "OPEN",
        "RR-T04-SC-02": "OPEN",
        "RR-T04-SC-03": "OPEN",
    }
    for oid, want_status in expected_statuses.items():
        if obligations.get(oid) != want_status:
            errors.append(f"residual ledger {oid}={obligations.get(oid)} != {want_status}")
    if findings_doc.get("rr_t04_rev_01_status") != obligations.get(ACCEPTANCE_OBLIGATION_ID):
        errors.append("findings ledger rr_t04_rev_01_status != residual ledger RR-T04-REV-01 status (DEC-102)")
    if trace.get("rr_t04_rev_01_status") != obligations.get(ACCEPTANCE_OBLIGATION_ID) or trace.get("rr_t04_ctv_01_status") != "OPEN_UNVERIFIED_IN_PRODUCTION" or trace.get("gate_rel_07_status") != "BLOCKED":
        errors.append("validation-summary assurance statuses drifted from ledgers")
    # P14-01: audited_review_findings_logged is strict-int checked via
    # check_summary_trace_counts below (added to expected_trace); the
    # previous plain != comparison accepted integral floats (73.0).
    checks["assurance_obligations"] = len(obligations)

    # P9-02 (L4): execution-report internal totals + summary↔report↔register
    # cross-checks. actual_execution coverage remains validator-layer (L5);
    # here we verify every count that is derivable from registers/report rows.
    report = _read_json_guarded(REPORT_JSON, "conformance-execution-report", errors)
    errors.extend(check_execution_report_totals(report))
    # Pass 17 (P16-02 same-class completion): report rows cross-checked
    # against the register axes; the declared drift counter must equal
    # the recomputed per-vector drift (validator semantics: once per
    # drifted vector). Live measurement remains L5-owned.
    _drift, _drift_errors = check_report_register_consistency(report, vec_rows)
    errors.extend(_drift_errors)
    if not strict_int_eq(report.get("intended_vs_actual_axis_drift_count") if isinstance(report, dict) else None, _drift):
        errors.append(
            f"conformance-execution-report: intended_vs_actual_axis_drift_count={report.get('intended_vs_actual_axis_drift_count') if isinstance(report, dict) else None!r} "
            f"!= recomputed drift {_drift} (P16-02)"
        )
    _partial_matches = sum(
        1 for _r in (report.get("vectors") or [])
        if isinstance(_r, dict) and (not _r.get("exact_deep_equality_verified") or _r.get("verified_output_key_count") != _r.get("expected_output_key_count"))
    ) if isinstance(report, dict) else 0
    _actual_exec_cov = sum(
        1 for _r in (report.get("vectors") or [])
        if isinstance(_r, dict) and _r.get("engines_invoked") and _r.get("exact_deep_equality_verified")
    ) if isinstance(report, dict) else 0
    def _trace_distinct(id_field: str) -> int:
        _seen: set[str] = set()
        for _r in trace_rows:
            for _x in _r.get(id_field) or []:
                _seen.add(str(_x))
        return len(_seen)
    _premature = unauthorized_closures(residual_rows, acceptance_valid)
    if _premature != 0:
        errors.append(f"unauthorized (premature) obligation closures detected: {_premature} (DEC-102 guard)")
    report_rows = report.get("vectors") or [] if isinstance(report, dict) else []
    # P14-01/O-1: trace leaf expectations reuse the strict sums (invalid
    # leaf entries contribute 0 here and are already reported above).
    trace_leaf_sums, _trace_leaf_errors = _report_leaf_sums(report_rows)
    if not isinstance(report_rows, list):
        trace_leaf_sums = {f: 0 for f in REPORT_LEAF_FIELDS}
    expected_trace: dict[str, int] = {
        "features_mapped": len(trace_rows),
        "domains_mapped": len({str(r.get("domain_id")) for r in trace_rows}),
        "ac_mapped_and_persisted": len(ac_ids),
        "mission_gate_criteria_persisted": len(mac_json),
        "canonical_errors_verified": len(error_codes),
        "conformance_vectors_intended_coverage": len(vec_rows),
        "conformance_vectors_registered": len(vec_rows),
        "conformance_vectors_structurally_validated": EXPECTED_CTV_AXES["structurally_validated"],
        "conformance_vectors_executable_contract_verified": EXPECTED_CTV_AXES["executable_contract_verified"],
        "conformance_vectors_reference_oracle_verified": EXPECTED_CTV_AXES["reference_oracle_verified"],
        "conformance_vectors_dual_contract_and_oracle_verified": EXPECTED_CTV_DUAL,
        "conformance_vectors_production_runtime_verified": EXPECTED_CTV_AXES["production_runtime_verified"],
        "conformance_unread_input_keys": trace_leaf_sums["unread_input_key_count"],
        "conformance_input_leaves_perturbed": trace_leaf_sums["input_leaf_count"],
        "conformance_causally_sensitive_leaves_verified": trace_leaf_sums["causally_sensitive_leaf_count"],
        "historical_reassessment_dimensions_verified": len(register_rows.get("historical-gap-reassessment-matrix", [])),
        "open_assurance_obligations_preserved": len(obligations),
        # P14-01: strict-int via check_summary_trace_counts (was plain !=).
        "audited_review_findings_logged": len(findings),
        # Pass 17 (P16-02 same-class completion; auditor observation
        # O-1 closed): the remaining numeric trace fields are all
        # register/report-row derivable hermetically, so the full
        # numeric trace block is now gate-recomputed — no trace count
        # relies on L5 byte-sync alone. Execution-derived trace values
        # (actual coverage, drift, partials, unverified leaves) are
        # recomputed from the persisted report rows whose live
        # generation remains L5-owned and byte-synced.
        "br_mapped": _trace_distinct("br_ids"),
        "brule_mapped": _trace_distinct("brule_ids"),
        "lifecycle_models_verified": _trace_distinct("lifecycle_ids"),
        "adrs_mapped": _trace_distinct("adr_ids"),
        "strategic_decisions_mapped": _trace_distinct("strategic_decision_ids"),
        "conformance_vectors_actual_execution_coverage": _actual_exec_cov,
        "conformance_intended_vs_actual_axis_drift": _drift,
        "conformance_counterfactual_exceptions": 0,
        "conformance_perturbation_unverified_leaves": trace_leaf_sums["input_leaf_count"] - trace_leaf_sums["causally_sensitive_leaf_count"],
        "conformance_partial_output_matches": _partial_matches,
        "premature_closures": _premature,
    }
    errors.extend(check_summary_trace_counts(trace, expected_trace))
    if trace.get("conformance_shuffled_order_determinism_verified") is not True:
        errors.append("validation-summary: traceability.conformance_shuffled_order_determinism_verified is not true (P16-02 invariant)")
    checks["ctv_report_vectors"] = len(report_rows)

    # Forensic-search record invariants (mirror validator; L3/L4).
    # P14-01: strict-int surviving count via the shared helper.
    hgrm_doc = docs.get("historical-gap-reassessment-matrix") or {}
    errors.extend(check_forensic_record(hgrm_doc.get("forensic_search_record")))
    if hgrm_doc.get("rr_t04_rev_01_status") != obligations.get(ACCEPTANCE_OBLIGATION_ID):
        errors.append("reassessment matrix rr_t04_rev_01_status != residual ledger RR-T04-REV-01 status (DEC-102)")

    # RA-04: AF/RA disposition sets are DERIVED from the ledger prefixes and
    # must agree across ledger, DOC-15 §6/§7, and checkpoint dispositions.
    # No finding set is hardcoded in this gate.
    checkpoint_doc = _read_json_guarded(CHECKPOINT_JSON, "checkpoint", errors)
    # Pass 17 (P16-01): per-block findings_logged verified against the
    # ledger at each block's own anchor commit (git history), plus
    # golden pins. Blocks without golden anchors fail closed.
    errors.extend(check_checkpoint_findings_logged(checkpoint_doc))
    ledger_af = {i for i in ledger_ids if i.startswith("AF-")}
    ledger_ra = {i for i in ledger_ids if i.startswith("RA-")}
    section6 = doc15_text.split("## 6. Pass 8", 1)[-1].split("## 7. Pass 9", 1)[0] if "## 6. Pass 8" in doc15_text else ""
    section7 = doc15_text.split("## 7. Pass 9", 1)[-1] if "## 7. Pass 9" in doc15_text else ""
    doc_af = set(re.findall(r"^\| `(AF-\d+)` ", section6, re.M))
    doc_ra = set(re.findall(r"^\| `(RA-\d+)` ", section7, re.M))
    ckpt_af = set((checkpoint_doc.get("pass_8_final_audit_remediation", {}) or {}).get("dispositions", {}) or {})
    ckpt_ra = set((checkpoint_doc.get("pass_9_evidence_integrity_remediation", {}) or {}).get("dispositions", {}) or {})
    if not (ledger_af == doc_af == ckpt_af):
        errors.append(f"AF disposition drift: ledger={sorted(ledger_af)} doc15={sorted(doc_af)} checkpoint={sorted(ckpt_af)}")
    if not (ledger_ra == doc_ra == ckpt_ra):
        errors.append(f"RA disposition drift: ledger={sorted(ledger_ra)} doc15={sorted(doc_ra)} checkpoint={sorted(ckpt_ra)}")
    for block_name in ("pass_8_final_audit_remediation", "pass_9_evidence_integrity_remediation", "pass_10_evidence_model_remediation", "pass_11_verification_integrity_remediation", "pass_13_historical_evidence_authenticity", "pass_15_nested_dict_strict_int_remediation", "pass_17_evidence_coverage_completion"):
        gov = (checkpoint_doc.get(block_name, {}) or {}).get("governance_invariants", {}) or {}
        if gov.get("rr_t04_rev_01_status") not in (None, "OPEN"):
            errors.append(f"checkpoint {block_name} governance: rr_t04_rev_01_status must remain OPEN")
    # DEC-102: historical blocks above keep their at-the-time OPEN
    # snapshots (immutable history). Only the acceptance block may
    # record the closed status, and only with TEEP-05 still not started.
    _acc_gov = (checkpoint_doc.get("pass_18_formal_acceptance_dec_102", {}) or {}).get("governance_invariants", {}) or {}
    if _acc_gov.get("rr_t04_rev_01_status") != ACCEPTANCE_CLOSED_STATUS:
        errors.append("checkpoint pass_18_formal_acceptance_dec_102 governance: rr_t04_rev_01_status != DEC-102 closed status")
    if _acc_gov.get("teep05_started") is not False:
        errors.append("checkpoint pass_18_formal_acceptance_dec_102 governance: teep05_started must be false (DEC-102 does not start TEEP-05)")
    checks["af_findings"] = len(ledger_af)
    checks["ra_findings"] = len(ledger_ra)

    # P9-01..03 (Pass 10): numeric P9 finding ids derived from the ledger,
    # DOC-15 §8 rows, and checkpoint dispositions. P9-ENV-01 is deliberately
    # excluded by the numeric pattern: it is an environment blocker, not a
    # specification finding, and is recorded separately (checkpoint
    # pass_10 block + DOC-15 §8.4), never in the authoritative register.
    ledger_p9 = {i for i in ledger_ids if re.fullmatch(r"P9-\d+", i)}
    section8 = doc15_text.split("## 8. Pass 10", 1)[-1] if "## 8. Pass 10" in doc15_text else ""
    doc_p9 = set(re.findall(r"^\| `(P9-\d+)` ", section8, re.M))
    ckpt_p9 = {
        k for k in ((checkpoint_doc.get("pass_10_evidence_model_remediation", {}) or {}).get("dispositions", {}) or {})
        if re.fullmatch(r"P9-\d+", str(k))
    }
    if not (ledger_p9 == doc_p9 == ckpt_p9):
        errors.append(f"P9 disposition drift: ledger={sorted(ledger_p9)} doc15={sorted(doc_p9)} checkpoint={sorted(ckpt_p9)}")
    checks["p9_findings"] = len(ledger_p9)

    # P10-01..05 (Pass 11): numeric P10 finding ids derived from the
    # ledger, DOC-15 §9 rows, and checkpoint dispositions, mirroring the
    # P9 derivation. Supply-chain SC-01..03 are residual-ledger
    # obligations (RR-T04-SC-01..03), never register findings.
    ledger_p10 = {i for i in ledger_ids if re.fullmatch(r"P10-\d+", i)}
    section9 = doc15_text.split("## 9. Pass 11", 1)[-1] if "## 9. Pass 11" in doc15_text else ""
    doc_p10 = set(re.findall(r"^\| `(P10-\d+)`", section9, re.M))
    ckpt_p10 = {
        k for k in ((checkpoint_doc.get("pass_11_verification_integrity_remediation", {}) or {}).get("dispositions", {}) or {})
        if re.fullmatch(r"P10-\d+", str(k))
    }
    if not (ledger_p10 == doc_p10 == ckpt_p10):
        errors.append(f"P10 disposition drift: ledger={sorted(ledger_p10)} doc15={sorted(doc_p10)} checkpoint={sorted(ckpt_p10)}")
    checks["p10_findings"] = len(ledger_p10)

    # P14-01 (Pass 15): numeric P14 finding ids derived from the ledger,
    # DOC-15 §11 rows, and checkpoint dispositions, mirroring the P9/P10
    # derivations above. Pass 14 is the independent re-audit of the
    # Pass 13 remediation commit 138feeec.
    ledger_p14 = {i for i in ledger_ids if re.fullmatch(r"P14-\d+", i)}
    section11 = doc15_text.split("## 11. Pass 15", 1)[-1] if "## 11. Pass 15" in doc15_text else ""
    doc_p14 = set(re.findall(r"^\| `(P14-\d+)`", section11, re.M))
    ckpt_p14 = {
        k for k in ((checkpoint_doc.get("pass_15_nested_dict_strict_int_remediation", {}) or {}).get("dispositions", {}) or {})
        if re.fullmatch(r"P14-\d+", str(k))
    }
    if not (ledger_p14 == doc_p14 == ckpt_p14):
        errors.append(f"P14 disposition drift: ledger={sorted(ledger_p14)} doc15={sorted(doc_p14)} checkpoint={sorted(ckpt_p14)}")
    checks["p14_findings"] = len(ledger_p14)

    # P16-01..03 (Pass 17): numeric P16 finding ids derived from the
    # ledger, DOC-15 §12 rows, and checkpoint dispositions, mirroring
    # the P9/P10/P14 derivations above. Pass 16 is the independent
    # re-audit of the DEC-101 maintenance commit 3ce0f195.
    ledger_p16 = {i for i in ledger_ids if re.fullmatch(r"P16-\d+", i)}
    section12 = doc15_text.split("## 12. Pass 17", 1)[-1] if "## 12. Pass 17" in doc15_text else ""
    doc_p16 = set(re.findall(r"^\| `(P16-\d+)`", section12, re.M))
    ckpt_p16 = {
        k for k in ((checkpoint_doc.get("pass_17_evidence_coverage_completion", {}) or {}).get("dispositions", {}) or {})
        if re.fullmatch(r"P16-\d+", str(k))
    }
    if not (ledger_p16 == doc_p16 == ckpt_p16):
        errors.append(f"P16 disposition drift: ledger={sorted(ledger_p16)} doc15={sorted(doc_p16)} checkpoint={sorted(ckpt_p16)}")
    checks["p16_findings"] = len(ledger_p16)

    if shutil.which("git") is None:
        errors.append("git executable required for checkpoint ancestry verification but not found on PATH")
    else:
        for row in checkpoints:
            sha = row.get("commit_sha", "")
            err = git_checkpoint_error(sha)
            if err:
                errors.append(err)

    crlf_hits: list[str] = []
    scan_paths = [p for p in sorted(SPEC_ROOT.rglob("*")) if p.is_file() and p.suffix in (".md", ".json", ".csv", ".py")]
    for extra in EXTRA_CRLF_FILES:
        if extra.is_file():
            scan_paths.append(extra)
    for path in scan_paths:
        if b"\r\n" in path.read_bytes():
            try:
                crlf_hits.append(str(path.relative_to(REPO_ROOT)))
            except ValueError:
                crlf_hits.append(str(path))
    if crlf_hits:
        errors.append(f"CRLF line endings in: {crlf_hits[:5]}")
    checks["crlf_files_scanned_clean"] = len(crlf_hits) == 0

    return {"checks": checks}, errors


def run_self_tests() -> dict[str, bool]:
    results: dict[str, bool] = {}

    json_rows = [{"error_code": "x_err", "retryable": True}]
    results["bool_case_tamper_rejected"] = len(check_register("canonical-error-catalog", json_rows, [{"error_code": "x_err", "retryable": "True"}])) > 0
    results["bool_string_swap_rejected"] = len(check_register("canonical-error-catalog", [{"error_code": "x_err", "retryable": "true"}], [{"error_code": "x_err", "retryable": "true"}])) > 0
    results["positive_control_accepted"] = len(check_register("canonical-error-catalog", json_rows, [{"error_code": "x_err", "retryable": "true"}])) == 0

    dup_j = [{"error_code": "a_err", "retryable": True}, {"error_code": "a_err", "retryable": False}]
    dup_c = [{"error_code": "a_err", "retryable": "true"}, {"error_code": "a_err", "retryable": "false"}]
    results["duplicate_ids_rejected"] = len(check_register("canonical-error-catalog", dup_j, dup_c)) > 0
    results["golden_count_tamper_rejected"] = len(check_golden_counts("canonical-error-catalog", 79, 79)) > 0
    results["golden_count_exact_accepted"] = len(check_golden_counts("canonical-error-catalog", 78, 78)) == 0

    results["semicolon_element_rejected"] = len(check_register("specification-acceptance-criteria", [{"ac_id": "X", "journey_ids": ["a;b"]}], [{"ac_id": "X", "journey_ids": "a;b"}])) > 0
    results["list_order_swap_rejected"] = len(check_register("specification-acceptance-criteria", [{"ac_id": "X", "journey_ids": ["a", "b"]}], [{"ac_id": "X", "journey_ids": "b;a"}])) > 0
    results["generic_payload_tamper_rejected"] = len(check_register("specification-acceptance-criteria", [{"ac_id": "X", "detail": {"x": 1}}], [{"ac_id": "X", "detail": "{\"x\": 9}"}])) > 0
    results["heterogeneous_type_rejected"] = len(check_register("canonical-error-catalog", [{"error_code": "a", "retryable": True}, {"error_code": "b", "retryable": "true"}], [{"error_code": "a", "retryable": "true"}, {"error_code": "b", "retryable": "true"}])) > 0

    tampered_header = "(`50` audited findings across `9` review/remediation passes + `17` verified git baseline SHAs)"
    results["stale_header_count_rejected"] = parse_doc15_header_counts(tampered_header) != (69, 14, 22)

    synthetic_doc = "## 1. Immutable Git Baseline\n| `" + "a" * 40 + "` |\n## 2. Next\n"
    results["checkpoint_set_shrink_rejected"] = parse_doc15_checkpoint_shas(synthetic_doc) != {"b" * 40}

    synthetic_s4 = (
        "## 4. Complete Findings-to-Evidence Register\n"
        "| Finding ID | x |\n|---|---|\n"
        "| `A-1` | y |\n| FAKE-99 | y |\n"
        "## 5. Next\n"
    )
    s4_ids, s4_rows = parse_doc15_finding_rows(synthetic_s4)
    results["s4_extra_row_rejected"] = s4_rows != len(s4_ids)

    lc_json = [{"lifecycle_id": "LC-99", "transitions": [{"from_state": "A"}], "forbidden_transitions": []}]
    lc_csv_bad = [{"lifecycle_id": "LC-99", "transition_count": "7", "forbidden_transition_count": "0"}]
    results["lc_derived_count_tamper_rejected"] = len(check_register("lifecycle-state-machines", lc_json, lc_csv_bad)) > 0

    results["missing_checkpoint_rejected"] = (shutil.which("git") is None) or (git_checkpoint_error("0" * 40) is not None)

    # Pass 10 (P9-01/P9-02) self-tests.
    dup_ckpts = [{"commit_sha": "a" * 40, "role": "X", "description": "x"}] * 2
    results["duplicate_checkpoint_rejected"] = len(check_checkpoint_integrity(dup_ckpts)) > 0
    short_ckpts = [{"commit_sha": str(i) * 40, "role": "X", "description": "x"} for i in range(EXPECTED_CHECKPOINT_COUNT - 1)]
    results["checkpoint_golden_deletion_rejected"] = len(check_checkpoint_integrity(short_ckpts)) > 0
    prov_rows = [{"provenance_class": "A"}, {"provenance_class": "B"}]
    results["provenance_swap_rejected"] = len(check_provenance_breakdown(prov_rows, {"A": 2, "B": 0})) > 0
    results["provenance_exact_accepted"] = len(check_provenance_breakdown(prov_rows, {"A": 1, "B": 1})) == 0
    cov_rows = [{
        "structurally_validated": True, "reference_oracle_verified": True,
        "executable_contract_verified": False, "production_runtime_verified": False,
        "production_verification_status": "UNVERIFIED_IN_PRODUCTION_RUNTIME",
        "verification_method": "REFERENCE_SPEC_MODEL_ORACLE",
    }]
    good_cov = {
        "registered_count": 1, "intended_coverage_count": 1, "structural_validation_count": 1,
        "reference_oracle_verification_count": 1, "reference_model_verification_count": 1,
        "executable_contract_verification_count": 0, "dual_contract_and_oracle_verification_count": 0,
        "production_runtime_verification_count": 0, "unverified_in_production_runtime_count": 1,
        "actual_execution_coverage_count": 1,
        "verification_method_breakdown": {"REFERENCE_SPEC_MODEL_ORACLE": 1},
    }
    results["coverage_breakdown_tamper_rejected"] = len(check_ctv_coverage_breakdown(cov_rows, {**good_cov, "executable_contract_verification_count": 1})) > 0
    results["coverage_breakdown_exact_accepted"] = len(check_ctv_coverage_breakdown(cov_rows, good_cov)) == 0
    fake_report = {
        "total_vectors": 99,
        "vectors": [{"input_leaf_count": 3, "causally_sensitive_leaf_count": 3, "unread_input_key_count": 0}],
        "total_input_leaves_perturbed": 3, "causally_sensitive_input_leaves_verified": 3,
        "unread_input_keys_total": 0,
    }
    results["execution_report_total_tamper_rejected"] = len(check_execution_report_totals(fake_report)) > 0
    results["summary_trace_tamper_rejected"] = len(check_summary_trace_counts({"features_mapped": 152}, {"features_mapped": 153})) > 0
    results["summary_trace_exact_accepted"] = len(check_summary_trace_counts({"features_mapped": 153}, {"features_mapped": 153})) == 0

    # Pass 11 (P10-01..03) self-tests.
    results["ragged_row_rejected"] = len(check_register(
        "canonical-error-catalog",
        [{"error_code": "x_err", "retryable": True}],
        [{"error_code": "x_err", "retryable": "true", None: ["EXTRA_RAGGED_CELL"]}],
    )) > 0
    results["missing_csv_cell_rejected"] = len(check_register(
        "canonical-error-catalog",
        [{"error_code": "x_err", "retryable": True}],
        [{"error_code": "x_err", "retryable": None}],
    )) > 0
    results["missing_count_field_rejected"] = len(check_top_level_counts("canonical-error-catalog", {}, [{"error_code": "x_err"}])) > 0
    results["present_count_field_accepted"] = len(check_top_level_counts(
        "canonical-error-catalog", {"error_count": 1}, [{"error_code": "x_err"}]
    )) == 0
    golden_ckpts = [{"commit_sha": s, "role": r, "description": d, "reachable_from_head": True} for s, r, d in EXPECTED_CHECKPOINTS]
    results["checkpoint_golden_exact_accepted"] = len(check_checkpoint_integrity(golden_ckpts)) == 0
    substituted_ckpts = [dict(c) for c in golden_ckpts]
    substituted_ckpts[-2]["commit_sha"] = "a555283627e603516946e021bc0ea1a720569ca0"
    results["checkpoint_substitution_rejected"] = len(check_checkpoint_integrity(substituted_ckpts)) > 0
    role_swapped_ckpts = [dict(c) for c in golden_ckpts]
    role_swapped_ckpts[0]["role"], role_swapped_ckpts[1]["role"] = role_swapped_ckpts[1]["role"], role_swapped_ckpts[0]["role"]
    results["checkpoint_role_swap_rejected"] = len(check_checkpoint_integrity(role_swapped_ckpts)) > 0
    good_sevs = [{"finding_id": k, "severity": v} for k, v in EXPECTED_SEVERITIES.items()]
    results["severity_golden_exact_accepted"] = len(check_severity_goldens(good_sevs)) == 0
    swapped_sevs = [dict(r) for r in good_sevs]
    for r in swapped_sevs:
        if r["finding_id"] == "AF-01":
            r["severity"] = "HIGH"
        if r["finding_id"] == "RA-01":
            r["severity"] = "LOW"
    results["severity_swap_rejected"] = len(check_severity_goldens(swapped_sevs)) > 0
    results["mac_golden_exact_accepted"] = len(check_mac_goldens(dict(EXPECTED_MAC_STATUSES))) == 0
    results["mac_golden_tamper_rejected"] = len(check_mac_goldens({**EXPECTED_MAC_STATUSES, "MAC-T04-03": "PENDING_REAUDIT"})) > 0
    try:
        strict_json_loads('{"a": 1, "a": 2}')
        results["duplicate_json_key_rejected"] = False
    except ValueError:
        results["duplicate_json_key_rejected"] = True

    # Pass 13 (P12-01/P12-03/P12-04) self-tests.
    desc_tampered_ckpts = [dict(c) for c in golden_ckpts]
    desc_tampered_ckpts[3]["description"] = "tampered description"
    results["checkpoint_description_tamper_rejected"] = len(check_checkpoint_integrity(desc_tampered_ckpts)) > 0
    results["float_count_rejected"] = len(check_top_level_counts("canonical-error-catalog", {"error_count": 1.0}, [{"error_code": "x_err"}])) > 0
    results["bool_count_rejected"] = len(check_top_level_counts("canonical-error-catalog", {"error_count": True}, [{"error_code": "x_err"}])) > 0
    results["strict_int_count_accepted"] = len(check_top_level_counts("canonical-error-catalog", {"error_count": 1}, [{"error_code": "x_err"}])) == 0
    results["missing_identity_clean_error"] = len(check_register("canonical-error-catalog", [{"retryable": True}], [{"retryable": "true"}])) > 0
    _fh_row = {"finding_id": "T-01", "review_pass": "P", "reviewer": "R", "provenance_class": "C", "finding_summary": "s", "remediation_summary": "r", "evidence_locations": "e", "resolution_status": "OPENISH", "severity": "LOW"}
    _fh_map = {"T-01": finding_row_hash(_fh_row)}
    _fs_map = {"T-01": "OPENISH"}
    results["finding_golden_exact_accepted"] = len(check_finding_goldens([_fh_row], _fh_map, _fs_map)) == 0
    results["finding_hash_tamper_rejected"] = len(check_finding_goldens([{**_fh_row, "finding_summary": "tampered"}], _fh_map, _fs_map)) > 0
    results["resolution_status_tamper_rejected"] = len(check_finding_goldens([{**_fh_row, "resolution_status": "CLOSED"}], _fh_map, _fs_map)) > 0
    _oh_row = {"id": "O-01", "category": "C", "severity": "LOW", "epistemic_class": "E", "title": "t", "baseline_evidence": "b", "target_specification_coverage": "g", "required_verification_gate": "v", "status": "OPEN"}
    _oh_map = {"O-01": obligation_row_hash(_oh_row)}
    _os_map = {"O-01": "OPEN"}
    results["obligation_golden_exact_accepted"] = len(check_obligation_goldens([_oh_row], _oh_map, _os_map)) == 0
    results["obligation_status_tamper_rejected"] = len(check_obligation_goldens([{**_oh_row, "status": "BLOCKED"}], _oh_map, _os_map)) > 0
    results["obligation_hash_tamper_rejected"] = len(check_obligation_goldens([{**_oh_row, "title": "tampered"}], _oh_map, _os_map)) > 0

    # Pass 15 (P14-01 + O-1) self-tests: nested-dict strict-int closure.
    results["provenance_float_rejected"] = len(check_provenance_breakdown(prov_rows, {"A": 1.0, "B": 1})) > 0
    results["provenance_bool_rejected"] = len(check_provenance_breakdown(prov_rows, {"A": True, "B": 1})) > 0
    results["method_breakdown_float_rejected"] = len(check_ctv_coverage_breakdown(cov_rows, {**good_cov, "verification_method_breakdown": {"REFERENCE_SPEC_MODEL_ORACLE": 1.0}})) > 0
    results["method_breakdown_bool_rejected"] = len(check_ctv_coverage_breakdown(cov_rows, {**good_cov, "verification_method_breakdown": {"REFERENCE_SPEC_MODEL_ORACLE": True}})) > 0
    results["actual_execution_float_rejected"] = len(check_ctv_coverage_breakdown(cov_rows, {**good_cov, "actual_execution_coverage_count": 1.0})) > 0
    results["actual_execution_bool_rejected"] = len(check_ctv_coverage_breakdown(cov_rows, {**good_cov, "actual_execution_coverage_count": True})) > 0
    _cov_no_actual = dict(good_cov); _cov_no_actual.pop("actual_execution_coverage_count")
    results["actual_execution_missing_rejected"] = len(check_ctv_coverage_breakdown(cov_rows, _cov_no_actual)) > 0
    _good_fsr = {
        "surviving_subagent_transcript_files_found": 0, "verbatim_recovery_possible": False,
        "surviving_prereview_v1_generator_artifacts": [
            {"filename": _fn, "byte_size": _sz, "sha256": _sha, "artifact_role": "r", "post_remediation_counterpart": "c"}
            for _fn, _sz, _sha in EXPECTED_FORENSIC_ARTIFACTS
        ],
    }
    results["forensic_exact_accepted"] = len(check_forensic_record(_good_fsr)) == 0
    results["forensic_float_rejected"] = len(check_forensic_record({**_good_fsr, "surviving_subagent_transcript_files_found": 0.0})) > 0
    results["forensic_bool_rejected"] = len(check_forensic_record({**_good_fsr, "surviving_subagent_transcript_files_found": False})) > 0
    # Exact-accepted report fixture must also satisfy the golden five-way
    # axes, so it carries 61 zero-leaf vectors with golden totals.
    _leaf_vecs = [{"vector_id": f"V{i}", "input_leaf_count": 0, "causally_sensitive_leaf_count": 0, "unread_input_key_count": 0, "verification_method": "M", "engines_invoked": ["sql"], "exact_deep_equality_verified": True} for i in range(61)]
    _leaf_base = {
        "total_vectors": 61, "vectors": _leaf_vecs,
        "total_input_leaves_perturbed": 0, "causally_sensitive_input_leaves_verified": 0,
        "unread_input_keys_total": 0,
        "structural_validation_count": EXPECTED_CTV_AXES["structurally_validated"],
        "reference_oracle_verification_count": EXPECTED_CTV_AXES["reference_oracle_verified"],
        "executable_contract_verification_count": EXPECTED_CTV_AXES["executable_contract_verified"],
        "dual_contract_and_oracle_verification_count": EXPECTED_CTV_DUAL,
        "production_runtime_verification_count": EXPECTED_CTV_AXES["production_runtime_verified"],
        "verification_method_breakdown": {"M": 61},
        "perturbation_unverified_leaf_count": 0,
        "counterfactual_harness_or_infra_exceptions": 0,
        "shuffled_execution_order_determinism_verified": True,
        "harness_self_check": {"self_check": True},
        "five_way_verification_distinction": {
            "intended_coverage_count": EXPECTED_CTV_AXES["registered"],
            "actual_execution_coverage_count": 61,
            "reference_model_verification_count": EXPECTED_CTV_AXES["reference_oracle_verified"],
            "executable_contract_verification_count": EXPECTED_CTV_AXES["executable_contract_verified"],
            "dual_contract_and_oracle_verification_count": EXPECTED_CTV_DUAL,
            "production_runtime_verification_count": EXPECTED_CTV_AXES["production_runtime_verified"],
        },
    }
    results["report_leaf_exact_accepted"] = len(check_execution_report_totals(_leaf_base)) == 0
    def _with_leaf0(mutated):
        vecs = [dict(v) for v in _leaf_vecs]
        vecs[0] = mutated
        return {**_leaf_base, "vectors": vecs}
    results["report_leaf_fraction_rejected"] = len(check_execution_report_totals(_with_leaf0({"vector_id": "V0", "input_leaf_count": 0.5, "causally_sensitive_leaf_count": 0, "unread_input_key_count": 0}))) > 0
    results["report_leaf_string_rejected"] = len(check_execution_report_totals(_with_leaf0({"vector_id": "V0", "input_leaf_count": "0", "causally_sensitive_leaf_count": 0, "unread_input_key_count": 0}))) > 0
    results["report_leaf_missing_rejected"] = len(check_execution_report_totals(_with_leaf0({"vector_id": "V0", "causally_sensitive_leaf_count": 0, "unread_input_key_count": 0}))) > 0
    results["report_leaf_bool_rejected"] = len(check_execution_report_totals(_with_leaf0({"vector_id": "V0", "input_leaf_count": True, "causally_sensitive_leaf_count": 0, "unread_input_key_count": 0}))) > 0
    results["summary_trace_float_rejected"] = len(check_summary_trace_counts({"audited_review_findings_logged": 73.0}, {"audited_review_findings_logged": 73})) > 0
    results["summary_trace_bool_rejected"] = len(check_summary_trace_counts({"audited_review_findings_logged": True}, {"audited_review_findings_logged": 1})) > 0

    # Pass 17 (P16-01) self-tests: canonical_sql_table_count, forensic
    # artifact recorded values, historical checkpoint findings_logged.
    # Each tamper asserts the P16-01 diagnostic by name so the rejection
    # is proven to come from the new mechanism, not an unrelated error.
    _real_tables = sorted(_sqlite_contract_table_names() or [])
    def _canon_doc(declared, union_tables):
        _row = {"feature_id": "F1", "domain_id": "D1", "sql_tables": list(union_tables),
                "br_ids": [], "brule_ids": [], "ac_ids": [], "lifecycle_ids": [], "adr_ids": [],
                "strategic_decision_ids": [], "arch_ids": [], "nfr_ids": [], "fnd_ids": [], "inn_ids": []}
        _doc = {"feature_count": 1, "domain_count": 1, "br_count": 0, "brule_count": 0, "ac_count": 0,
                "lifecycle_count": 0, "adr_count": 0, "strategic_decision_count": 0, "arch_count": 0,
                "nfr_count": 0, "fnd_count": 0, "inn_count": 0}
        if declared != "MISSING":
            _doc["canonical_sql_table_count"] = declared
        return _doc, [_row]
    _cdoc, _crows = _canon_doc(129, _real_tables)
    results["canonical_exact_accepted"] = len(_real_tables) == 129 and len(check_top_level_counts("specification-traceability-matrix", _cdoc, _crows)) == 0
    _cdoc, _crows = _canon_doc(999, _real_tables)
    results["canonical_value_rejected"] = any("canonical_sql_table_count" in _e for _e in check_top_level_counts("specification-traceability-matrix", _cdoc, _crows))
    _cdoc, _crows = _canon_doc(129.0, _real_tables)
    results["canonical_float_rejected"] = any("canonical_sql_table_count" in _e and "strict int" in _e for _e in check_top_level_counts("specification-traceability-matrix", _cdoc, _crows))
    _cdoc, _crows = _canon_doc("MISSING", _real_tables)
    results["canonical_missing_rejected"] = any("canonical_sql_table_count" in _e and "missing" in _e for _e in check_top_level_counts("specification-traceability-matrix", _cdoc, _crows))
    _cdoc, _crows = _canon_doc(128, _real_tables[:128])
    results["canonical_dual_side_union_rejected"] = any("canonical_sql_table_count" in _e and "golden" in _e for _e in check_top_level_counts("specification-traceability-matrix", _cdoc, _crows))
    _fart = _good_fsr["surviving_prereview_v1_generator_artifacts"]
    results["forensic_artifact_exact_accepted"] = len(check_forensic_record(_good_fsr)) == 0
    _fbad = copy.deepcopy(_good_fsr); _fbad["surviving_prereview_v1_generator_artifacts"][1]["byte_size"] = 130177.0
    results["forensic_artifact_float_rejected"] = any("byte_size" in _e for _e in check_forensic_record(_fbad))
    _fbad = copy.deepcopy(_good_fsr); _fbad["surviving_prereview_v1_generator_artifacts"][0]["byte_size"] = 999999
    results["forensic_artifact_value_rejected"] = any("byte_size" in _e for _e in check_forensic_record(_fbad))
    _fbad = copy.deepcopy(_good_fsr); del _fbad["surviving_prereview_v1_generator_artifacts"]
    results["forensic_artifact_missing_rejected"] = any("surviving_prereview_v1_generator_artifacts" in _e for _e in check_forensic_record(_fbad))
    _hist_counts = {rev: cnt for rev, cnt in EXPECTED_CHECKPOINT_FINDINGS_LOGGED.values()}
    def _ckpt_counter(rev):
        return _hist_counts.get(rev)
    _good_ckpt = {b: {"findings_logged": c} for b, (_r, c) in EXPECTED_CHECKPOINT_FINDINGS_LOGGED.items()}
    results["checkpoint_logged_exact_accepted"] = len(check_checkpoint_findings_logged(_good_ckpt, _ckpt_counter)) == 0
    _cbad = copy.deepcopy(_good_ckpt); _cbad["pass_9_evidence_integrity_remediation"]["findings_logged"] = 61.0
    results["checkpoint_logged_float_rejected"] = any("findings_logged" in _e and "strict-int golden" in _e for _e in check_checkpoint_findings_logged(_cbad, _ckpt_counter))
    _cbad = copy.deepcopy(_good_ckpt); _cbad["pass_9_evidence_integrity_remediation"]["findings_logged"] = 77
    results["checkpoint_logged_historical_value_rejected"] = any("pass_9_evidence_integrity_remediation" in _e and "findings_logged" in _e for _e in check_checkpoint_findings_logged(_cbad, _ckpt_counter))
    _cbad = copy.deepcopy(_good_ckpt); _cbad["pass_99_unpinned_block"] = {"findings_logged": 1}
    results["checkpoint_logged_unpinned_block_rejected"] = any("no golden anchor" in _e for _e in check_checkpoint_findings_logged(_cbad, _ckpt_counter))
    results["checkpoint_logged_unreadable_history_rejected"] = any("cannot read historical ledger" in _e for _e in check_checkpoint_findings_logged(_good_ckpt, lambda _rev: None))

    # Pass 17 (P16-02) self-tests: degenerate golden lookup closure.
    def _report_mut(mut):
        _r = copy.deepcopy(_leaf_base); mut(_r); return _r
    results["report_dual_value_rejected"] = any("dual_contract_and_oracle_verification_count" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r["five_way_verification_distinction"].__setitem__("dual_contract_and_oracle_verification_count", 999))))
    results["report_dual_exact_accepted"] = len(check_execution_report_totals(copy.deepcopy(_leaf_base))) == 0
    results["report_top_mirror_rejected"] = any("top-level dual_contract_and_oracle_verification_count" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r.__setitem__("dual_contract_and_oracle_verification_count", 999))))
    results["report_intended_value_rejected"] = any("intended_coverage_count" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r["five_way_verification_distinction"].__setitem__("intended_coverage_count", 999))))
    results["report_actual_value_rejected"] = any("actual_execution_coverage_count" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r["five_way_verification_distinction"].__setitem__("actual_execution_coverage_count", 60))))
    results["report_method_breakdown_rejected"] = any("verification_method_breakdown" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r.__setitem__("verification_method_breakdown", {"M": 60}))))
    results["report_unverified_leaves_rejected"] = any("perturbation_unverified_leaf_count" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r.__setitem__("perturbation_unverified_leaf_count", 5))))
    results["report_exceptions_rejected"] = any("counterfactual_harness_or_infra_exceptions" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r.__setitem__("counterfactual_harness_or_infra_exceptions", 1))))
    results["report_shuffled_false_rejected"] = any("shuffled_execution_order_determinism_verified" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r.__setitem__("shuffled_execution_order_determinism_verified", False))))
    results["report_harness_false_rejected"] = any("harness_self_check" in _e for _e in check_execution_report_totals(_report_mut(lambda _r: _r.__setitem__("harness_self_check", {"self_check": False}))))
    results["summary_trace_extended_float_rejected"] = any("br_mapped" in _e for _e in check_summary_trace_counts({"br_mapped": 419.0}, {"br_mapped": 419}))
    results["golden_unpinned_stem_rejected"] = any("no golden row-count pin" in _e for _e in check_golden_counts("no-such-stem", 1, 1))
    _reg1 = [{"vector_id": "V1", "suite": "S", "executable_contract_verified": True, "reference_oracle_verified": True, "verification_method": "M", "expected_output": {"a": 1}}]
    _rep1 = {"vectors": [{"vector_id": "V1", "suite": "S", "executable_contract_verified": True, "reference_oracle_verified": True, "verification_method": "M", "structurally_validated": True, "production_runtime_verified": False, "expected_output_key_count": 1, "verified_output_key_count": 1}]}
    _d1, _e1 = check_report_register_consistency(_rep1, _reg1)
    results["register_consistency_exact_accepted"] = _d1 == 0 and len(_e1) == 0
    _rep2 = copy.deepcopy(_rep1); _rep2["vectors"][0]["executable_contract_verified"] = False
    _d2, _e2 = check_report_register_consistency(_rep2, _reg1)
    results["register_consistency_drift_rejected"] = _d2 == 1
    _rep3 = copy.deepcopy(_rep1); _rep3["vectors"][0]["expected_output_key_count"] = 9
    _d3, _e3 = check_report_register_consistency(_rep3, _reg1)
    results["register_consistency_keycount_rejected"] = any("expected_output_key_count" in _e for _e in _e3)

    # DEC-102 self-tests: formal-acceptance record guard + closure counter.
    _good_acceptance = {
        "decision": ACCEPTANCE_DECISION,
        "independent_audit": {
            "verdict": "APPROVE",
            "audited_commit": ACCEPTANCE_AUDITED_COMMIT,
            "report_sha256": ACCEPTANCE_REPORT_SHA256,
        },
        "authorization": {"mac_t04_12_dec101_reading_confirmed": True},
        "mandatory_criterion_dispositions": [
            {"id": f"COND-{i}", "disposition": "MET"} for i in range(1, 7)
        ],
        "mac_dispositions": [
            {"id": f"MAC-T04-{i:02d}", "disposition": "MET"} for i in range(1, 13)
        ],
        "closure": {
            "obligation_id": ACCEPTANCE_OBLIGATION_ID,
            "to_status": ACCEPTANCE_CLOSED_STATUS,
        },
        "preserved_invariants": {
            "findings_logged": 77,
            "assurance_obligations_total": 106,
        },
    }
    results["acceptance_record_valid_accepted"] = len(check_formal_acceptance(_good_acceptance)) == 0
    _abad = copy.deepcopy(_good_acceptance); _abad["independent_audit"]["verdict"] = "REQUEST_CHANGES"
    results["acceptance_wrong_verdict_rejected"] = any("verdict" in _e for _e in check_formal_acceptance(_abad))
    _abad = copy.deepcopy(_good_acceptance); _abad["independent_audit"]["report_sha256"] = "0" * 64
    results["acceptance_wrong_sha256_rejected"] = any("SHA-256" in _e for _e in check_formal_acceptance(_abad))
    _abad = copy.deepcopy(_good_acceptance); _abad["independent_audit"]["audited_commit"] = "0" * 40
    results["acceptance_wrong_commit_rejected"] = any("audited_commit" in _e for _e in check_formal_acceptance(_abad))
    results["acceptance_missing_record_rejected"] = len(check_formal_acceptance(None)) > 0
    _abad = copy.deepcopy(_good_acceptance); _abad["authorization"]["mac_t04_12_dec101_reading_confirmed"] = False
    results["acceptance_mac12_reading_missing_rejected"] = any("MAC-T04-12" in _e for _e in check_formal_acceptance(_abad))
    results["authorized_closure_not_premature"] = unauthorized_closures(
        [{"id": ACCEPTANCE_OBLIGATION_ID, "status": ACCEPTANCE_CLOSED_STATUS},
         {"id": "RR-T04-CTV-01", "status": "OPEN_UNVERIFIED_IN_PRODUCTION"}], True) == 0
    results["closed_without_acceptance_is_premature"] = unauthorized_closures(
        [{"id": ACCEPTANCE_OBLIGATION_ID, "status": ACCEPTANCE_CLOSED_STATUS}], False) == 1
    results["other_obligation_closure_is_premature"] = unauthorized_closures(
        [{"id": "RR-T04-CTV-01", "status": ACCEPTANCE_CLOSED_STATUS}], True) == 1

    global DATA_ROOT
    saved_root = DATA_ROOT
    DATA_ROOT = SPEC_ROOT / "data-does-not-exist-probe"
    try:
        load_register("canonical-error-catalog")
        results["missing_file_clean_error"] = False
    except ConsistencyLoadError:
        results["missing_file_clean_error"] = True
    finally:
        DATA_ROOT = saved_root
    with tempfile.TemporaryDirectory(prefix="teep04-gate-bom-") as _td:
        _p = Path(_td)
        _bom_ready = True
        try:
            for _ext in ("json", "csv"):
                shutil.copy(DATA_ROOT / f"canonical-error-catalog.{_ext}", _p / f"canonical-error-catalog.{_ext}")
        except OSError:
            _bom_ready = False
        if not _bom_ready:
            results["csv_bom_clean_error"] = False
            results["csv_header_mismatch_clean_error"] = False
        else:
            _csv_path = _p / "canonical-error-catalog.csv"
            _raw_csv = _csv_path.read_bytes()
            _saved_root2 = DATA_ROOT
            DATA_ROOT = _p
            try:
                _csv_path.write_bytes(b"\xef\xbb\xbf" + _raw_csv)
                try:
                    load_register("canonical-error-catalog")
                    results["csv_bom_clean_error"] = False
                except ConsistencyLoadError:
                    results["csv_bom_clean_error"] = True
                _csv_path.write_bytes(_raw_csv.replace(b"error_code,", b"error_idx,", 1))
                try:
                    load_register("canonical-error-catalog")
                    results["csv_header_mismatch_clean_error"] = False
                except ConsistencyLoadError:
                    results["csv_header_mismatch_clean_error"] = True
            finally:
                DATA_ROOT = _saved_root2
    return results


def main() -> int:
    # Diagnostics contain non-ASCII (e.g. section signs); pin UTF-8 streams
    # so output is decodable on Windows cp1252 consoles exactly as on POSIX.
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8")  # type: ignore[attr-defined]
        except (AttributeError, ValueError, OSError):
            pass
    parser = argparse.ArgumentParser(description="TEEP-04 cross-artifact consistency & anti-drift gate (Pass 8, hardened Pass 9).")
    parser.add_argument("--self-test", action="store_true", help="also run negative tamper self-tests")
    args = parser.parse_args()

    try:
        summary, errors = run_checks()
    except ConsistencyLoadError as exc:
        summary, errors = {"checks": {}}, [f"UNREADABLE: {exc}"]
    except (KeyError, TypeError, AttributeError) as exc:
        # P12-03 defense in depth: malformed evidence shapes surface as a
        # clean diagnostic, never an uncaught traceback/crash.
        summary, errors = {"checks": {}}, [f"UNREADABLE malformed evidence shape: {type(exc).__name__}: {exc} (P12-03)"]
    self_test: dict[str, bool] = {}
    if args.self_test:
        self_test = run_self_tests()
        failed_self = [k for k, v in self_test.items() if not v]
        if failed_self:
            errors.append(f"self-test failures (checker failed to reject tampering): {failed_self}")
    summary["self_test"] = self_test
    if errors:
        for err in errors:
            print(f"CONSISTENCY_ERROR: {err}", file=sys.stderr)
        print(json.dumps({"status": "TEEP04_CONSISTENCY_FAILED", "errors": errors[:10]}, indent=2))
        return 1
    print(json.dumps({"status": "TEEP04_CONSISTENCY_OK", **summary}, indent=2, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
