#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""TEEP-04 cross-artifact consistency & anti-drift gate (Pass 8; hardened Pass 9).

Stdlib-only: verifies that prose documents, machine-readable registers,
JSON/CSV serializations, validation artifacts, and git checkpoints agree
with each other. Runs on any OS with Python >= 3.11; no PostgreSQL, Node,
or network required. This script never modifies the repository.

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
import csv
import json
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
CHECKPOINT_JSON = SPEC_ROOT / "validation" / "remediation-progress-checkpoint.json"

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
    "review-findings-and-evidence-ledger": 61,
    "specification-acceptance-criteria": 480,
    "conformance-test-vectors": 61,
    "historical-gap-reassessment-matrix": 5,
    "residual-risks-and-assurance-ledger": 103,
    "canonical-error-catalog": 78,
    "lifecycle-state-machines": 22,
    "specification-traceability-matrix": 153,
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

EXTRA_CRLF_FILES: tuple[Path, ...] = (
    REPO_ROOT / ".github" / "workflows" / "ci.yml",
    REPO_ROOT / "AGENTS.md",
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


def load_register(stem: str) -> tuple[Any, list[dict[str, Any]], list[dict[str, Any]]]:
    """Return (document, json_rows, csv_rows); raise ConsistencyLoadError
    with a clean diagnostic when any input is unreadable or malformed."""
    selector, _id_key, _nested = REGISTERS[stem]
    json_path = DATA_ROOT / f"{stem}.json"
    csv_path = DATA_ROOT / f"{stem}.csv"
    try:
        doc = json.loads(json_path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ConsistencyLoadError(f"{stem}: cannot load JSON register {json_path.name}: {exc}") from exc
    try:
        json_rows = doc if isinstance(doc, list) else doc[selector]
    except (KeyError, TypeError) as exc:
        raise ConsistencyLoadError(f"{stem}: JSON register has no list selector {selector!r}: {exc}") from exc
    try:
        with csv_path.open(encoding="utf-8", newline="") as fh:
            csv_rows = list(csv.DictReader(fh))
    except (OSError, UnicodeDecodeError, csv.Error) as exc:
        raise ConsistencyLoadError(f"{stem}: cannot load CSV register {csv_path.name}: {exc}") from exc
    return doc, json_rows, csv_rows


def check_golden_counts(stem: str, n_json: int, n_csv: int) -> list[str]:
    expected = EXPECTED_ROW_COUNTS.get(stem)
    if expected is None:
        return []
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
    json_by_id: dict[str, dict[str, Any]] = {}
    for r in json_rows:
        json_by_id.setdefault(str(r[id_key]), r)
    csv_by_id: dict[str, dict[str, Any]] = {}
    for r in csv_rows:
        csv_by_id.setdefault(str(r[id_key]), r)
    if set(json_by_id) != set(csv_by_id):
        errors.append(
            f"{stem}: id set drift json-only={sorted(set(json_by_id) - set(csv_by_id))[:3]} "
            f"csv-only={sorted(set(csv_by_id) - set(json_by_id))[:3]}"
        )
        return errors
    json_keys = set().union(*(set(r) for r in json_rows)) if json_rows else set()
    csv_keys = set(csv_rows[0]) if csv_rows else set()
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
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        errors.append(f"UNREADABLE {label} {path}: {exc}")
        return {}


def check_top_level_counts(stem: str, doc: Any, json_rows: list[dict[str, Any]]) -> list[str]:
    """RA-02: top-level count fields must equal recomputed row/distinct
    counts, so editing rows without updating the declared counts (or vice
    versa) fails closed."""
    errors: list[str] = []
    if not isinstance(doc, dict):
        return errors

    def want(field: str, computed: int) -> None:
        declared = doc.get(field)
        if declared is not None and declared != computed:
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
    prov_sum = sum((findings_doc.get("provenance_breakdown") or {}).values())
    if prov_sum != len(findings):
        errors.append(f"findings ledger: provenance_breakdown sum {prov_sum} != {len(findings)}")
    distinct_passes = len({r["review_pass"] for r in findings if r.get("review_pass")})
    checks["review_passes"] = distinct_passes
    checks["git_checkpoints"] = len(checkpoints)
    for r in findings:
        if not r.get("resolution_status"):
            errors.append(f"findings ledger: {r.get('finding_id')} has empty resolution_status")

    doc15_text = _read_text_guarded(DOC15, "DOC-15", errors)
    header = parse_doc15_header_counts(doc15_text)
    if header != (len(findings), distinct_passes, len(checkpoints)):
        errors.append(f"DOC-15 header counts {header} != ledger {(len(findings), distinct_passes, len(checkpoints))}")
    table_shas = parse_doc15_checkpoint_shas(doc15_text)
    ledger_shas = {r["commit_sha"] for r in checkpoints if r.get("commit_sha")}
    if table_shas != ledger_shas:
        errors.append(f"DOC-15 §1 checkpoint set drift: table-only={sorted(table_shas - ledger_shas)[:3]} ledger-only={sorted(ledger_shas - table_shas)[:3]}")
    doc15_ids, doc15_rows = parse_doc15_finding_rows(doc15_text)
    ledger_ids = {r["finding_id"] for r in findings if r.get("finding_id")}
    if doc15_ids != ledger_ids:
        errors.append(f"DOC-15 §4 finding IDs drift: doc-only={sorted(doc15_ids - ledger_ids)[:3]} ledger-only={sorted(ledger_ids - doc15_ids)[:3]}")
    if doc15_rows != len(ledger_ids):
        errors.append(f"DOC-15 §4 data rows {doc15_rows} != ledger findings {len(ledger_ids)} (injected/dropped row)")

    doc00_text = _read_text_guarded(DOC00, "DOC-00", errors)
    m00 = re.search(r"`(\d+)` verified immutable git baseline SHAs", doc00_text)
    if not m00 or int(m00.group(1)) != len(checkpoints):
        errors.append(f"DOC-00 checkpoint count {m00.group(1) if m00 else None} != ledger {len(checkpoints)}")

    ac_doc = docs.get("specification-acceptance-criteria") or {}
    mac_json = {r["gate_criterion_id"]: r["verification_status"] for r in (ac_doc.get("mission_gate_criteria") or [])}
    mac_doc = parse_doc15_mac_statuses(doc15_text)
    if mac_doc != mac_json:
        errors.append(f"DOC-15 §2 MAC statuses drift: doc-only={sorted(set(mac_doc) - set(mac_json))} json-only={sorted(set(mac_json) - set(mac_doc))} value-drift={[k for k in mac_doc.keys() & mac_json.keys() if mac_doc[k] != mac_json[k]][:3]}")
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

    residual_rows = register_rows.get("residual-risks-and-assurance-ledger", [])
    obligations = {str(o.get("id")): o.get("status") for o in residual_rows}
    summary = _read_json_guarded(SUMMARY_JSON, "validation-summary", errors)
    trace = summary.get("traceability_conformance_and_risks", {}) if isinstance(summary, dict) else {}
    expected_statuses = {
        "RR-T04-REV-01": "OPEN",
        "RR-T04-CTV-01": "OPEN_UNVERIFIED_IN_PRODUCTION",
        "GATE-REL-07": "BLOCKED",
    }
    for oid, want_status in expected_statuses.items():
        if obligations.get(oid) != want_status:
            errors.append(f"residual ledger {oid}={obligations.get(oid)} != {want_status}")
    if findings_doc.get("rr_t04_rev_01_status") != "OPEN":
        errors.append("findings ledger rr_t04_rev_01_status != OPEN")
    if trace.get("rr_t04_rev_01_status") != "OPEN" or trace.get("rr_t04_ctv_01_status") != "OPEN_UNVERIFIED_IN_PRODUCTION" or trace.get("gate_rel_07_status") != "BLOCKED":
        errors.append("validation-summary assurance statuses drifted from ledgers")
    if trace.get("audited_review_findings_logged") != len(findings):
        errors.append("validation-summary audited_review_findings_logged drifted from ledger")
    checks["assurance_obligations"] = len(obligations)

    # RA-04: AF/RA disposition sets are DERIVED from the ledger prefixes and
    # must agree across ledger, DOC-15 §6/§7, and checkpoint dispositions.
    # No finding set is hardcoded in this gate.
    checkpoint_doc = _read_json_guarded(CHECKPOINT_JSON, "checkpoint", errors)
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
    for block_name in ("pass_8_final_audit_remediation", "pass_9_evidence_integrity_remediation"):
        gov = (checkpoint_doc.get(block_name, {}) or {}).get("governance_invariants", {}) or {}
        if gov.get("rr_t04_rev_01_status") not in (None, "OPEN"):
            errors.append(f"checkpoint {block_name} governance: rr_t04_rev_01_status must remain OPEN")
    checks["af_findings"] = len(ledger_af)
    checks["ra_findings"] = len(ledger_ra)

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
    results["stale_header_count_rejected"] = parse_doc15_header_counts(tampered_header) != (61, 12, 20)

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
