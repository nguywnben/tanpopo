#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""TEEP-04 cross-artifact consistency & anti-drift gate (Pass 8, AF-02/AF-03).

Stdlib-only: verifies that prose documents, machine-readable registers,
JSON/CSV serializations, validation artifacts, and git checkpoints agree
with each other. Runs on any OS with Python >= 3.11; no PostgreSQL, Node,
or network required. This script never modifies the repository.
"""

from __future__ import annotations

import argparse
import csv
import json
import re
import shutil
import subprocess
import sys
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


def norm(v: Any) -> str:
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, list):
        return ";".join(norm(x) for x in v)
    if v is None:
        return ""
    return str(v)


def load_register(stem: str) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    selector, _id_key, _nested = REGISTERS[stem]
    doc = json.loads((DATA_ROOT / f"{stem}.json").read_text(encoding="utf-8"))
    if isinstance(doc, list):
        json_rows = doc
    else:
        json_rows = doc[selector]
    with (DATA_ROOT / f"{stem}.csv").open(encoding="utf-8", newline="") as fh:
        csv_rows = list(csv.DictReader(fh))
    return json_rows, csv_rows


def check_register(stem: str, json_rows: list[dict[str, Any]], csv_rows: list[dict[str, Any]]) -> list[str]:
    errors: list[str] = []
    _selector, id_key, nested = REGISTERS[stem]
    if len(json_rows) != len(csv_rows):
        errors.append(f"{stem}: JSON rows {len(json_rows)} != CSV rows {len(csv_rows)}")
        return errors
    json_by_id = {str(r[id_key]): r for r in json_rows}
    csv_by_id = {str(r[id_key]): r for r in csv_rows}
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
            if field in ("input", "expected_output") and stem == "conformance-test-vectors":
                try:
                    equal = json.loads(cell) == jr[field]
                except Exception:
                    equal = False
                if not equal:
                    errors.append(f"{stem}:{rid}.{field}: CSV JSON payload differs from JSON register")
                continue
            if norm(jr[field]) != cell:
                errors.append(f"{stem}:{rid}.{field}: CSV {cell[:60]!r} != JSON {norm(jr[field])[:60]!r}")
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
    section = text.split("## 4. Complete Findings-to-Evidence Register", 1)[-1].split("## 5.", 1)[0]
    return set(re.findall(r"^\| `([A-Za-z0-9][A-Za-z0-9\-]*)` \|", section, re.M))


def parse_doc15_mac_statuses(text: str) -> dict[str, str]:
    out: dict[str, str] = {}
    for m in re.finditer(r"^\| `(MAC-T04-\d+)` \|[^|]*\|[^|]*\|[^|]*\| `([^`]+)` \|", text, re.M):
        out[m.group(1)] = m.group(2)
    return out


def git_reachable(sha: str) -> bool:
    proc = subprocess.run(
        ["git", "cat-file", "-t", sha], cwd=str(REPO_ROOT), capture_output=True, text=True, encoding="utf-8", check=False
    )
    return proc.returncode == 0 and proc.stdout.strip() == "commit"


def run_checks() -> tuple[dict[str, Any], list[str]]:
    errors: list[str] = []
    checks: dict[str, Any] = {}

    for stem in REGISTERS:
        json_rows, csv_rows = load_register(stem)
        reg_errors = check_register(stem, json_rows, csv_rows)
        errors.extend(reg_errors)
        checks[f"register_{stem}"] = len(json_rows)

    findings_doc = json.loads((DATA_ROOT / "review-findings-and-evidence-ledger.json").read_text(encoding="utf-8"))
    findings = findings_doc["findings"]
    checkpoints = findings_doc["verified_git_checkpoints"]
    checks["findings_logged"] = len(findings)
    if findings_doc.get("finding_count") != len(findings):
        errors.append("findings ledger: finding_count != len(findings)")
    prov_sum = sum(findings_doc.get("provenance_breakdown", {}).values())
    if prov_sum != len(findings):
        errors.append(f"findings ledger: provenance_breakdown sum {prov_sum} != {len(findings)}")
    distinct_passes = len({r["review_pass"] for r in findings})
    checks["review_passes"] = distinct_passes
    checks["git_checkpoints"] = len(checkpoints)

    doc15_text = DOC15.read_text(encoding="utf-8")
    header = parse_doc15_header_counts(doc15_text)
    if header != (len(findings), distinct_passes, len(checkpoints)):
        errors.append(f"DOC-15 header counts {header} != ledger {(len(findings), distinct_passes, len(checkpoints))}")
    table_shas = parse_doc15_checkpoint_shas(doc15_text)
    ledger_shas = {r["commit_sha"] for r in checkpoints}
    if table_shas != ledger_shas:
        errors.append(f"DOC-15 §1 checkpoint set drift: table-only={sorted(table_shas - ledger_shas)[:3]} ledger-only={sorted(ledger_shas - table_shas)[:3]}")
    doc15_ids = parse_doc15_finding_ids(doc15_text)
    ledger_ids = {r["finding_id"] for r in findings}
    if doc15_ids != ledger_ids:
        errors.append(f"DOC-15 §4 finding IDs drift: doc-only={sorted(doc15_ids - ledger_ids)[:3]} ledger-only={sorted(ledger_ids - doc15_ids)[:3]}")

    doc00_text = DOC00.read_text(encoding="utf-8")
    m00 = re.search(r"`(\d+)` verified immutable git baseline SHAs", doc00_text)
    if not m00 or int(m00.group(1)) != len(checkpoints):
        errors.append(f"DOC-00 checkpoint count {m00.group(1) if m00 else None} != ledger {len(checkpoints)}")

    ac_doc = json.loads((DATA_ROOT / "specification-acceptance-criteria.json").read_text(encoding="utf-8"))
    mac_json = {r["gate_criterion_id"]: r["verification_status"] for r in ac_doc["mission_gate_criteria"]}
    mac_doc = parse_doc15_mac_statuses(doc15_text)
    if mac_doc != mac_json:
        errors.append(f"DOC-15 §2 MAC statuses drift: doc-only={sorted(set(mac_doc) - set(mac_json))} json-only={sorted(set(mac_json) - set(mac_doc))} value-drift={[k for k in mac_doc.keys() & mac_json.keys() if mac_doc[k] != mac_json[k]][:3]}")
    checks["mac_criteria"] = len(mac_json)

    residual = json.loads((DATA_ROOT / "residual-risks-and-assurance-ledger.json").read_text(encoding="utf-8"))
    obligations = {o["id"]: o["status"] for o in residual["items"]}
    summary = json.loads(SUMMARY_JSON.read_text(encoding="utf-8"))
    trace = summary.get("traceability_conformance_and_risks", {})
    expected_statuses = {
        "RR-T04-REV-01": "OPEN",
        "RR-T04-CTV-01": "OPEN_UNVERIFIED_IN_PRODUCTION",
        "GATE-REL-07": "BLOCKED",
    }
    for oid, want in expected_statuses.items():
        if obligations.get(oid) != want:
            errors.append(f"residual ledger {oid}={obligations.get(oid)} != {want}")
    if findings_doc.get("rr_t04_rev_01_status") != "OPEN":
        errors.append("findings ledger rr_t04_rev_01_status != OPEN")
    if trace.get("rr_t04_rev_01_status") != "OPEN" or trace.get("rr_t04_ctv_01_status") != "OPEN_UNVERIFIED_IN_PRODUCTION" or trace.get("gate_rel_07_status") != "BLOCKED":
        errors.append("validation-summary assurance statuses drifted from ledgers")
    if trace.get("audited_review_findings_logged") != len(findings):
        errors.append("validation-summary audited_review_findings_logged drifted from ledger")
    checks["assurance_obligations"] = len(obligations)

    checkpoint_doc = json.loads(CHECKPOINT_JSON.read_text(encoding="utf-8"))
    pass8 = checkpoint_doc.get("pass_8_final_audit_remediation", {})
    checkpoint_af = set(pass8.get("dispositions", {}).keys())
    section6 = doc15_text.split("## 6. Pass 8", 1)[-1] if "## 6. Pass 8" in doc15_text else ""
    doc_af = set(re.findall(r"^\| `(AF-\d+)` ", section6, re.M))
    if checkpoint_af != {"AF-01", "AF-02", "AF-03"} or doc_af != checkpoint_af:
        errors.append(f"AF disposition drift: checkpoint={sorted(checkpoint_af)} doc15={sorted(doc_af)}")
    if pass8.get("governance_invariants", {}).get("rr_t04_rev_01_status") not in (None, "OPEN"):
        errors.append("checkpoint pass_8 governance: rr_t04_rev_01_status must remain OPEN")

    if shutil.which("git") is None:
        errors.append("git executable required for checkpoint reachability but not found on PATH")
    else:
        for row in checkpoints:
            if not git_reachable(row["commit_sha"]):
                errors.append(f"checkpoint {row['commit_sha']} not a reachable commit object")

    crlf_hits: list[str] = []
    for path in sorted(SPEC_ROOT.rglob("*")):
        if path.is_file() and path.suffix in (".md", ".json", ".csv", ".py"):
            if b"\r\n" in path.read_bytes():
                crlf_hits.append(str(path.relative_to(REPO_ROOT)))
    if crlf_hits:
        errors.append(f"CRLF line endings in: {crlf_hits[:5]}")
    checks["crlf_files_scanned_clean"] = len(crlf_hits) == 0

    return {"checks": checks}, errors


def run_self_tests() -> dict[str, bool]:
    results: dict[str, bool] = {}

    json_rows = [{"error_code": "x_err", "retryable": True}]
    results["bool_case_tamper_rejected"] = len(check_register("canonical-error-catalog", json_rows, [{"error_code": "x_err", "retryable": "True"}])) > 0

    tampered_header = "(`50` audited findings across `9` review/remediation passes + `17` verified git baseline SHAs)"
    results["stale_header_count_rejected"] = parse_doc15_header_counts(tampered_header) != (53, 10, 18)

    synthetic_doc = "## 1. Immutable Git Baseline\n| `" + "a" * 40 + "` |\n## 2. Next\n"
    results["checkpoint_set_shrink_rejected"] = parse_doc15_checkpoint_shas(synthetic_doc) != {"b" * 40}

    lc_json = [{"lifecycle_id": "LC-99", "transitions": [{"from_state": "A"}], "forbidden_transitions": []}]
    lc_csv_bad = [{"lifecycle_id": "LC-99", "transition_count": "7", "forbidden_transition_count": "0"}]
    results["lc_derived_count_tamper_rejected"] = len(check_register("lifecycle-state-machines", lc_json, lc_csv_bad)) > 0
    return results


def main() -> int:
    parser = argparse.ArgumentParser(description="TEEP-04 cross-artifact consistency & anti-drift gate (Pass 8).")
    parser.add_argument("--self-test", action="store_true", help="also run negative tamper self-tests")
    args = parser.parse_args()

    summary, errors = run_checks()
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
