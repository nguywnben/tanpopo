#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""TEEP-04 consistency-gate end-to-end adversarial mutation suite (Pass 9/10/11).

Clones this repository into temporary scratch directories (full history via
``git clone --shared`` and a depth-1 shallow clone via ``file://``), runs
``validation/check_teep04_consistency.py`` against the pristine scratch
trees, then applies one tamper class at a time and requires the gate to
reject it. The repository under test is never modified; all mutations
happen on scratch clones that are deleted on exit.

Usage (from a full-history checkout, Python >= 3.11, git on PATH):

    python3 docs/teep/04-specifications/validation/consistency_e2e_tests.py

Exit code 0 iff every scenario behaves as expected.
"""

from __future__ import annotations

import csv
import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[4]
SPEC_REL = "docs/teep/04-specifications"
GATE_REL = f"{SPEC_REL}/validation/check_teep04_consistency.py"
ERR_REL = f"{SPEC_REL}/data/canonical-error-catalog"
ACC_REL = f"{SPEC_REL}/data/specification-acceptance-criteria"
CTV_REL = f"{SPEC_REL}/data/conformance-test-vectors"
LEDGER_REL = f"{SPEC_REL}/data/review-findings-and-evidence-ledger"
HIST_REL = f"{SPEC_REL}/data/historical-gap-reassessment-matrix"
REPORT_REL = f"{SPEC_REL}/validation/conformance-execution-report"
TRACE_REL = f"{SPEC_REL}/data/specification-traceability-matrix"
CKPT_REL = f"{SPEC_REL}/validation/remediation-progress-checkpoint"
SUMM_REL = f"{SPEC_REL}/validation/validation-summary"
DOC15_REL = f"{SPEC_REL}/15-REVIEW-EVIDENCE-ACCEPTANCE-CRITERIA-AND-AUDIT-LINEAGE.md"
RES_REL = f"{SPEC_REL}/data/residual-risks-and-assurance-ledger"
ACCEPT_REL = f"{SPEC_REL}/data/formal-acceptance-record"

RESULTS: list[tuple[str, bool, str]] = []


def record(name: str, ok: bool, detail: str = "") -> None:
    RESULTS.append((name, ok, detail))
    print(f"{name}: {'PASS' if ok else 'FAIL'} {detail}", flush=True)


def run_gate(clone: Path) -> subprocess.CompletedProcess[str]:
    env = dict(os.environ)
    env["PYTHONUTF8"] = "1"
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    return subprocess.run(
        [sys.executable, str(clone / GATE_REL), "--self-test"],
        cwd=str(clone), capture_output=True, text=True, encoding="utf-8", errors="replace",
        env=env, timeout=600, check=False,
    )


def restore(clone: Path) -> None:
    subprocess.run(["git", "-C", str(clone), "checkout", "--", "."], capture_output=True, check=False)
    subprocess.run(["git", "-C", str(clone), "clean", "-fd"], capture_output=True, check=False)


def read_json(p: Path) -> dict:
    return json.loads(p.read_text(encoding="utf-8"))


def write_json(p: Path, doc: dict) -> None:
    p.write_text(json.dumps(doc, indent=2, ensure_ascii=False) + "\n", encoding="utf-8", newline="\n")


def edit_csv(p: Path, fn) -> None:
    with p.open(encoding="utf-8", newline="") as fh:
        rows = list(csv.DictReader(fh))
        fields = list(rows[0].keys())
    fn(rows)
    with p.open("w", encoding="utf-8", newline="") as fh:
        w = csv.DictWriter(fh, fieldnames=fields, lineterminator="\n")
        w.writeheader()
        w.writerows(rows)


def expect_reject(clone: Path, name: str, needle: str | None = None) -> None:
    proc = run_gate(clone)
    ok = proc.returncode != 0
    if needle is not None:
        ok = ok and needle in (proc.stdout + proc.stderr)
    record(name, ok, f"(rc={proc.returncode})")
    restore(clone)


def main() -> int:
    if subprocess.run(["git", "--version"], capture_output=True).returncode != 0:
        print("git is required for the e2e suite", file=sys.stderr)
        return 2
    with tempfile.TemporaryDirectory(prefix="teep04-e2e-") as tmp:
        tmp_p = Path(tmp)
        full = tmp_p / "full"
        shallow = tmp_p / "shallow"
        subprocess.run(["git", "clone", "--shared", str(REPO_ROOT), str(full)], capture_output=True, check=True)
        subprocess.run(
            ["git", "clone", "--depth", "1", REPO_ROOT.as_uri(), str(shallow)],
            capture_output=True, check=True,
        )

        # S0/S1: pristine clones. Full history must pass; shallow must fail
        # closed with UNVERIFIED_SHALLOW (RA-01) and never PASS.
        proc = run_gate(full)
        record("S0_pristine_full_clone_passes", proc.returncode == 0, f"(rc={proc.returncode})")
        proc = run_gate(shallow)
        record(
            "S1_shallow_clone_fails_closed_unverified",
            proc.returncode != 0 and "UNVERIFIED_SHALLOW" in (proc.stdout + proc.stderr),
            f"(rc={proc.returncode})",
        )

        # S2: duplicate id appended to BOTH serializations (RA-02).
        jp, cp = full / f"{ERR_REL}.json", full / f"{ERR_REL}.csv"
        doc = read_json(jp)
        doc["errors"].append(dict(doc["errors"][0]))
        write_json(jp, doc)
        edit_csv(cp, lambda rows: rows.append(dict(rows[0])))
        expect_reject(full, "S2_duplicate_id_both_serializations")

        # S3: one row deleted from BOTH serializations (RA-02 dual-side deletion).
        doc = read_json(jp)
        removed = doc["errors"].pop(0)
        write_json(jp, doc)
        def delete_row(rows) -> None:
            rows[:] = [r for r in rows if r["error_code"] != removed["error_code"]]

        edit_csv(cp, delete_row)
        expect_reject(full, "S3_dual_side_row_deletion")

        # S4: bool swapped to string "true" in JSON only (RA-05 type collision).
        doc = read_json(jp)
        doc["errors"][0]["retryable"] = "true"
        write_json(jp, doc)
        expect_reject(full, "S4_bool_to_string_type_swap")

        # S5: ambiguous semicolon list element (RA-05).
        ap = full / f"{ACC_REL}.json"
        doc = read_json(ap)

        def poison(rows):
            for r in rows:
                for f, v in r.items():
                    if isinstance(v, list) and v and isinstance(v[0], str):
                        v.append("probe;semicolon")
                        return
            raise AssertionError("no string-list field found")

        poison(doc["acceptance_criteria"])
        write_json(ap, doc)
        expect_reject(full, "S5_semicolon_list_element")

        # S6: DOC-15 header count tamper (AF-02 class).
        dp = full / DOC15_REL
        orig = dp.read_text(encoding="utf-8")
        _fc6 = read_json(full / f"{LEDGER_REL}.json")["finding_count"]
        _tampered6 = orig.replace(f"`{_fc6}` audited findings", f"`{_fc6 - 1}` audited findings", 1)
        assert _tampered6 != orig, "S6 header tamper anchor not found in DOC-15"
        dp.write_text(_tampered6, encoding="utf-8", newline="\n")
        expect_reject(full, "S6_doc15_header_count_tamper")

        # S7: injected non-backticked SS4 row (RA-05).
        dp.write_text(orig.replace("## 5. Hermetic", "| FAKE-99 | PASS_X | LOW | X | Y | fake row | z | w |\n\n## 5. Hermetic", 1), encoding="utf-8", newline="\n")
        expect_reject(full, "S7_s4_extra_row_no_backticks")

        # S8: dropped backticks on a genuine SS4 row (RA-05).
        dp.write_text(orig.replace("| `AF-01` | `PASS_7_1_FINAL_INDEPENDENT_AUDIT`", "| AF-01 | `PASS_7_1_FINAL_INDEPENDENT_AUDIT`", 1), encoding="utf-8", newline="\n")
        expect_reject(full, "S8_s4_row_dropped_backticks")

        # S9: dangling non-ancestor checkpoint present in BOTH ledger and
        # DOC-15 SS1 (set equality holds; only ancestry can reject) (RA-03).
        dangling_proc = subprocess.run(
            ["git", "-C", str(full), "-c", "user.name=E2E Probe", "-c", "user.email=e2e@example.invalid",
             "commit", "--allow-empty", "-m", "e2e-dangling-probe"],
            capture_output=True, text=True, encoding="utf-8", check=False,
        )
        dangling = subprocess.run(
            ["git", "-C", str(full), "rev-parse", "HEAD"], capture_output=True, text=True, encoding="utf-8"
        ).stdout.strip()
        subprocess.run(["git", "-C", str(full), "reset", "--hard", "HEAD~1"], capture_output=True, check=False)
        old_sha = "bf7fe8c5563bf3ce905c4fc066063b4ee63f5ad2"
        lp = full / f"{LEDGER_REL}.json"
        doc = read_json(lp)
        for row in doc["verified_git_checkpoints"]:
            if row["commit_sha"] == old_sha:
                row["commit_sha"] = dangling
        write_json(lp, doc)
        dp.write_text(orig.replace(old_sha, dangling, 1), encoding="utf-8", newline="\n")
        expect_reject(full, "S9_dangling_nonancestor_checkpoint", needle="NOT an ancestor")
        del dangling_proc

        # S10: MAC status tamper in DOC-15 SS2.
        dp.write_text(
            orig.replace("`VERIFIED_BY_VALIDATE_TEEP04` | `data/specification-traceability-matrix.json",
                         "`PENDING_REAUDIT` | `data/specification-traceability-matrix.json", 1),
            encoding="utf-8", newline="\n")
        expect_reject(full, "S10_mac_status_tamper")

        # S11: missing register file must fail with a clean diagnostic (no traceback) (RA-05).
        (full / f"{ERR_REL}.csv").unlink()
        proc = run_gate(full)
        combined = proc.stdout + proc.stderr
        record(
            "S11_missing_file_clean_diagnostic",
            proc.returncode != 0 and "CONSISTENCY_ERROR" in combined and "Traceback" not in combined,
            f"(rc={proc.returncode})",
        )
        restore(full)

        # S12: CTV axis flipped in BOTH serializations (golden-axis drift, RA-02).
        vp = full / f"{CTV_REL}.json"
        doc = read_json(vp)
        target = None
        for v in doc["vectors"]:
            if v.get("executable_contract_verified") is False:
                v["executable_contract_verified"] = True
                target = v["vector_id"]
                break
        assert target is not None
        write_json(vp, doc)

        def flip(rows):
            for r in rows:
                if r["vector_id"] == target:
                    r["executable_contract_verified"] = "true"

        edit_csv(full / f"{CTV_REL}.csv", flip)
        expect_reject(full, "S12_ctv_axis_golden_drift")

        # S13: ragged CSV extra cell at data row 6 (P10-03). The first
        # data row is untouched, so row-0-derived column sets cannot see
        # it; strict per-row arity at load must reject with a ragged
        # diagnostic. (Label S13 assigned to this case in Pass 11; the
        # full label set is documented in DOC-15 section 10.3, S18 retired.)
        cp13 = full / f"{ERR_REL}.csv"
        raw13 = cp13.read_text(encoding="utf-8").splitlines(True)
        raw13[6] = raw13[6].rstrip("\n") + ",EXTRA_RAGGED_CELL\n"
        cp13.write_text("".join(raw13), encoding="utf-8", newline="\n")
        expect_reject(full, "S13_csv_ragged_row_beyond_first", needle="ragged")

        # S14: duplicate checkpoint row on BOTH sides (P9-01). Set equality
        # alone would pass; the golden lineage count + unique-SHA rule and
        # the DOC-15 SS1 row accounting must reject it.
        lp = full / f"{LEDGER_REL}.json"
        doc = read_json(lp)
        doc["verified_git_checkpoints"].append(dict(doc["verified_git_checkpoints"][-1]))
        dup_sha = doc["verified_git_checkpoints"][-1]["commit_sha"]
        write_json(lp, doc)
        dup_row = next(line for line in orig.splitlines() if dup_sha in line)
        dp.write_text(orig.replace(dup_row, dup_row + "\n" + dup_row, 1), encoding="utf-8", newline="\n")
        expect_reject(full, "S14_duplicate_checkpoint_dual_side")

        # S15: provenance per-class swap preserving the total (P9-02).
        # The breakdown sum is unchanged; only per-class recomputation rejects.
        doc = read_json(lp)
        prov = doc["provenance_breakdown"]
        donor = next(k for k, v in prov.items() if isinstance(v, int) and v >= 2)
        receiver = next(k for k in prov if k != donor)
        prov[donor] -= 1
        prov[receiver] += 1
        write_json(lp, doc)
        expect_reject(full, "S15_provenance_per_class_swap_sum_preserved")

        # S16: CTV coverage_breakdown derived-object tamper (P9-02). The
        # vector rows are untouched; only recomputing the breakdown from
        # the rows rejects the drifted declared count.
        vp = full / f"{CTV_REL}.json"
        doc = read_json(vp)
        doc["coverage_breakdown"]["executable_contract_verification_count"] += 1
        write_json(vp, doc)
        expect_reject(full, "S16_ctv_coverage_breakdown_tamper")

        # S17: checkpoint deleted on BOTH sides (P9-01). Ledger, DOC-15 SS1
        # row, and prose all shrink together; the golden lineage count must
        # still reject the shortened chain.
        doc = read_json(lp)
        removed_sha = doc["verified_git_checkpoints"].pop()["commit_sha"]
        write_json(lp, doc)
        removed_row = next(line for line in orig.splitlines() if removed_sha in line)
        dp.write_text(orig.replace(removed_row, "", 1), encoding="utf-8", newline="\n")
        expect_reject(full, "S17_checkpoint_deletion_dual_side")

        # S19: checkpoint substitution with a genuine non-listed ancestor
        # in the ledger JSON checkpoints + DOC-15 (P10-01; checkpoints
        # live only in the JSON serialization — the findings CSV carries
        # no checkpoint rows). Count, uniqueness, ancestry, and set
        # equality all still hold; only the golden (SHA, role) identity
        # set rejects it.
        lp19 = full / f"{LEDGER_REL}.json"
        doc19 = read_json(lp19)
        sub_old = "bf7fe8c5563bf3ce905c4fc066063b4ee63f5ad2"
        sub_new = "a555283627e603516946e021bc0ea1a720569ca0"
        for row19 in doc19["verified_git_checkpoints"]:
            if row19["commit_sha"] == sub_old:
                row19["commit_sha"] = sub_new
        write_json(lp19, doc19)

        def sub19(rows) -> None:
            for r in rows:
                for k, v in list(r.items()):
                    if v == sub_old:
                        r[k] = sub_new

        edit_csv(full / f"{LEDGER_REL}.csv", sub19)
        dp.write_text(orig.replace(sub_old, sub_new), encoding="utf-8", newline="\n")
        expect_reject(full, "S19_checkpoint_substitution_genuine_ancestor", needle="golden")

        # S20: severity swap AF-01 LOW<->RA-01 HIGH on BOTH serializations
        # + DOC-15 section 4 (P10-02a). Only golden severities reject it.
        doc20 = read_json(lp19)
        for r20 in doc20["findings"]:
            if r20["finding_id"] == "AF-01":
                r20["severity"] = "HIGH"
            if r20["finding_id"] == "RA-01":
                r20["severity"] = "LOW"
        write_json(lp19, doc20)

        def sev20(rows) -> None:
            for r in rows:
                if r.get("finding_id") == "AF-01":
                    r["severity"] = "HIGH"
                if r.get("finding_id") == "RA-01":
                    r["severity"] = "LOW"

        edit_csv(full / f"{LEDGER_REL}.csv", sev20)
        lines20 = orig.splitlines(True)
        for i20, ln20 in enumerate(lines20):
            if ln20.startswith("| `AF-01` |"):
                lines20[i20] = ln20.replace("`LOW`", "`HIGH`", 1)
            if ln20.startswith("| `RA-01` |"):
                lines20[i20] = ln20.replace("`HIGH`", "`LOW`", 1)
        dp.write_text("".join(lines20), encoding="utf-8", newline="\n")
        expect_reject(full, "S20_severity_swap_dual_side", needle="severity")

        # S21: MAC status dual-side tamper (P10-02b): acceptance JSON +
        # DOC-15 section 2 both downgraded consistently.
        ap21 = full / f"{ACC_REL}.json"
        doc21 = read_json(ap21)
        for r21 in doc21["mission_gate_criteria"]:
            if r21["gate_criterion_id"] == "MAC-T04-03":
                r21["verification_status"] = "PENDING_REAUDIT"
        write_json(ap21, doc21)
        dp.write_text(
            orig.replace("`VERIFIED_LIVE_SQLITE_AND_PG16`", "`PENDING_REAUDIT`", 1),
            encoding="utf-8", newline="\n")
        expect_reject(full, "S21_mac_status_dual_side_tamper", needle="golden map")

        # S22: checkpoint role swap in JSON only, DOC-15 stale (P10-01).
        # The SHA set is untouched; golden roles + section-1 triple
        # equality reject it.
        doc22 = read_json(lp19)
        cks22 = doc22["verified_git_checkpoints"]
        cks22[0]["role"], cks22[1]["role"] = cks22[1]["role"], cks22[0]["role"]
        write_json(lp19, doc22)
        expect_reject(full, "S22_checkpoint_role_swap_json_only", needle="golden")

        # S23: required top-level count fields deleted (P10-02c):
        # finding_count + error_count removed from JSON registers.
        doc23 = read_json(lp19)
        doc23.pop("finding_count", None)
        write_json(lp19, doc23)
        ep23 = full / f"{ERR_REL}.json"
        edoc23 = read_json(ep23)
        edoc23.pop("error_count", None)
        write_json(ep23, edoc23)
        expect_reject(full, "S23_missing_top_level_count_fields", needle="missing required top-level")

        # S25: checkpoint description dual-side tamper (P12-01): ledger
        # JSON + DOC-15 section 1 description edited consistently. Only
        # the golden (SHA, role, description) triples reject it.
        doc25 = read_json(lp19)
        sha25 = doc25["verified_git_checkpoints"][10]["commit_sha"]
        doc25["verified_git_checkpoints"][10]["description"] = "PASS13 TAMPERED DESCRIPTION"
        write_json(lp19, doc25)
        lines25 = dp.read_text(encoding="utf-8").splitlines()
        for i25, ln25 in enumerate(lines25):
            if ln25.startswith(f"| `{sha25}` |"):
                parts25 = ln25.split("|")
                parts25[-2] = " PASS13 TAMPERED DESCRIPTION "
                lines25[i25] = "|".join(parts25)
                break
        dp.write_text("\n".join(lines25) + "\n", encoding="utf-8", newline="\n")
        expect_reject(full, "S25_checkpoint_description_dual_side", needle="golden")

        # S26: provenance swap AF-01<->RA-01 on BOTH serializations
        # (P12-01 class counts preserved). Only per-finding text hashes
        # (provenance_class is hash-covered) reject it.
        doc26 = read_json(lp19)
        by26 = {r["finding_id"]: r for r in doc26["findings"]}
        prov26a, prov26b = by26["AF-01"]["provenance_class"], by26["RA-01"]["provenance_class"]
        by26["AF-01"]["provenance_class"], by26["RA-01"]["provenance_class"] = prov26b, prov26a
        write_json(lp19, doc26)

        def prov26(rows) -> None:
            for r in rows:
                if r.get("finding_id") == "AF-01":
                    r["provenance_class"] = prov26b
                if r.get("finding_id") == "RA-01":
                    r["provenance_class"] = prov26a

        edit_csv(full / f"{LEDGER_REL}.csv", prov26)
        expect_reject(full, "S26_provenance_swap_dual_side", needle="hash")

        # S27: finding_summary tamper on BOTH serializations + DOC-15
        # section 4 summary cell (P12-01). Only the golden text hash
        # over the ledger row rejects it.
        doc27 = read_json(lp19)
        for r27 in doc27["findings"]:
            if r27["finding_id"] == "AF-01":
                r27["finding_summary"] = r27["finding_summary"] + " PASS13 TAMPER."
        write_json(lp19, doc27)

        def summ27(rows) -> None:
            for r in rows:
                if r.get("finding_id") == "AF-01":
                    r["finding_summary"] = r["finding_summary"] + " PASS13 TAMPER."

        edit_csv(full / f"{LEDGER_REL}.csv", summ27)
        lines27 = dp.read_text(encoding="utf-8").splitlines()
        for i27, ln27 in enumerate(lines27):
            if ln27.startswith("| `AF-01` |"):
                parts27 = ln27.split("|")
                parts27[6] = parts27[6].rstrip() + " PASS13 TAMPER. "
                lines27[i27] = "|".join(parts27)
                break
        dp.write_text("\n".join(lines27) + "\n", encoding="utf-8", newline="\n")
        expect_reject(full, "S27_finding_summary_tamper_dual_side", needle="hash")

        # S28: CSV header rename (P12-03). Must reject with a clean
        # CONSISTENCY_ERROR diagnostic, never a traceback.
        cp28 = full / f"{LEDGER_REL}.csv"
        cp28.write_bytes(cp28.read_bytes().replace(b"finding_id,", b"finding_idx,", 1))
        proc28 = run_gate(full)
        out28 = proc28.stdout + proc28.stderr
        record("S28_csv_header_rename_clean_reject",
               proc28.returncode != 0 and "CONSISTENCY_ERROR" in out28 and "Traceback" not in out28,
               f"(rc={proc28.returncode})")
        restore(full)

        # S29: CSV UTF-8 BOM (P12-03). Same clean-diagnostic contract.
        cp29 = full / f"{LEDGER_REL}.csv"
        cp29.write_bytes(b"\xef\xbb\xbf" + cp29.read_bytes())
        proc29 = run_gate(full)
        out29 = proc29.stdout + proc29.stderr
        record("S29_csv_bom_clean_reject",
               proc29.returncode != 0 and "CONSISTENCY_ERROR" in out29 and "Traceback" not in out29,
               f"(rc={proc29.returncode})")
        restore(full)

        # S30: float top-level count (P12-04): finding_count as integral float.
        doc30 = read_json(lp19)
        doc30["finding_count"] = float(doc30["finding_count"])
        write_json(lp19, doc30)
        expect_reject(full, "S30_float_top_level_count", needle="strict int")

        # S31: resolution_status dual-side tamper (P12-01) on both
        # serializations + DOC-15 section 4 structured cell.
        doc31 = read_json(lp19)
        for r31 in doc31["findings"]:
            if r31["finding_id"] == "AF-01":
                r31["resolution_status"] = "PASS13_TAMPERED_STATUS"
        write_json(lp19, doc31)

        def status31(rows) -> None:
            for r in rows:
                if r.get("finding_id") == "AF-01":
                    r["resolution_status"] = "PASS13_TAMPERED_STATUS"

        edit_csv(full / f"{LEDGER_REL}.csv", status31)
        lines31 = dp.read_text(encoding="utf-8").splitlines()
        for i31, ln31 in enumerate(lines31):
            if ln31.startswith("| `AF-01` |"):
                parts31 = ln31.split("|")
                parts31[5] = " `PASS13_TAMPERED_STATUS` "
                lines31[i31] = "|".join(parts31)
                break
        dp.write_text("\n".join(lines31) + "\n", encoding="utf-8", newline="\n")
        expect_reject(full, "S31_resolution_status_dual_side", needle="resolution_status")

        # S32: obligation status downgrade dual-side (P12-01 sweep):
        # first OPEN_UNVERIFIED_IN_PRODUCTION item flipped to OPEN in
        # ledger JSON + CSV. Only the golden obligation status map
        # rejects it.
        op32 = full / f"{SPEC_REL}/data/residual-risks-and-assurance-ledger.json"
        doc32 = read_json(op32)
        target32 = next(o["id"] for o in doc32["items"] if o["status"] == "OPEN_UNVERIFIED_IN_PRODUCTION")
        for o32 in doc32["items"]:
            if o32["id"] == target32:
                o32["status"] = "OPEN"
        write_json(op32, doc32)

        def obstat32(rows) -> None:
            for r in rows:
                if r.get("id") == target32:
                    r["status"] = "OPEN"

        edit_csv(full / f"{SPEC_REL}/data/residual-risks-and-assurance-ledger.csv", obstat32)
        expect_reject(full, "S32_obligation_status_downgrade_dual_side", needle="obligation status")

        # S33: provenance_breakdown value as integral float (P14-01).
        # Numerically equal (4.0 == 4); only strict-int dict equality
        # rejects it.
        lp33 = full / f"{LEDGER_REL}.json"
        doc33 = read_json(lp33)
        _pk33 = next(iter(doc33["provenance_breakdown"]))
        doc33["provenance_breakdown"][_pk33] = float(doc33["provenance_breakdown"][_pk33])
        write_json(lp33, doc33)
        expect_reject(full, "S33_provenance_breakdown_float_value", needle="provenance_breakdown")

        # S34: verification_method_breakdown value as integral float
        # (P14-01).
        vp34 = full / f"{CTV_REL}.json"
        doc34 = read_json(vp34)
        _mk34 = next(iter(doc34["coverage_breakdown"]["verification_method_breakdown"]))
        doc34["coverage_breakdown"]["verification_method_breakdown"][_mk34] = float(
            doc34["coverage_breakdown"]["verification_method_breakdown"][_mk34]
        )
        write_json(vp34, doc34)
        expect_reject(full, "S34_method_breakdown_float_value", needle="verification_method_breakdown")

        # S35: forensic surviving-transcript count as float 0.0 (P14-01).
        hp35 = full / f"{HIST_REL}.json"
        doc35 = read_json(hp35)
        doc35["forensic_search_record"]["surviving_subagent_transcript_files_found"] = 0.0
        write_json(hp35, doc35)
        expect_reject(full, "S35_forensic_surviving_count_float", needle="forensic_search_record")

        # S36: coverage actual_execution_coverage_count as float (P14-01;
        # gate enforces L1 type, validator enforces the value at L5).
        doc36 = read_json(vp34)
        doc36["coverage_breakdown"]["actual_execution_coverage_count"] = float(
            doc36["coverage_breakdown"]["actual_execution_coverage_count"]
        )
        write_json(vp34, doc36)
        expect_reject(full, "S36_actual_execution_count_float", needle="actual_execution_coverage_count")

        # S37: execution-report per-vector leaf as fraction (P14-01/O-1).
        # int() coercion previously truncated 3.5 to 3 and passed.
        rp37 = full / f"{REPORT_REL}.json"
        doc37 = read_json(rp37)
        doc37["vectors"][0]["input_leaf_count"] = doc37["vectors"][0]["input_leaf_count"] + 0.5
        write_json(rp37, doc37)
        expect_reject(full, "S37_report_leaf_fractional_value", needle="strict non-negative int")

        # S38: provenance_breakdown bool value for a count-1 class
        # (P14-01; True == 1 numerically, rejected on type).
        doc38 = read_json(lp33)
        _bk38 = next(k for k, v in doc38["provenance_breakdown"].items() if type(v) is int and v == 1)
        doc38["provenance_breakdown"][_bk38] = True
        write_json(lp33, doc38)
        expect_reject(full, "S38_provenance_breakdown_bool_value", needle="provenance_breakdown")

        # S39: canonical_sql_table_count wrong value (P16-01). The
        # declared traceability count joins want() recomputation plus
        # golden/contract anchors; 999 must reject by name.
        tp39 = full / f"{TRACE_REL}.json"
        doc39 = read_json(tp39)
        doc39["canonical_sql_table_count"] = 999
        write_json(tp39, doc39)
        expect_reject(full, "S39_canonical_table_count_wrong_value", needle="canonical_sql_table_count")

        # S40: canonical_sql_table_count missing (P16-01). Absence is a
        # required-presence defect, never a skip.
        doc40 = read_json(tp39)
        doc40.pop("canonical_sql_table_count", None)
        write_json(tp39, doc40)
        expect_reject(full, "S40_canonical_table_count_missing", needle="canonical_sql_table_count")

        # S41: forensic artifact byte_size as integral float (P16-01).
        # Recorded historical values are strict-int golden-pinned.
        hp41 = full / f"{HIST_REL}.json"
        doc41 = read_json(hp41)
        doc41["forensic_search_record"]["surviving_prereview_v1_generator_artifacts"][0]["byte_size"] = float(
            doc41["forensic_search_record"]["surviving_prereview_v1_generator_artifacts"][0]["byte_size"]
        )
        write_json(hp41, doc41)
        expect_reject(full, "S41_forensic_byte_size_float", needle="byte_size")

        # S42: checkpoint findings_logged as float (P16-01), historical block.
        kp42 = full / f"{CKPT_REL}.json"
        doc42 = read_json(kp42)
        doc42["pass_9_evidence_integrity_remediation"]["findings_logged"] = float(
            doc42["pass_9_evidence_integrity_remediation"]["findings_logged"]
        )
        write_json(kp42, doc42)
        expect_reject(full, "S42_checkpoint_findings_logged_float", needle="findings_logged")

        # S43: historical findings_logged replaced by the CURRENT count
        # (P16-01). Pass 9 logged 61 at its own commit; writing today's
        # total must reject because the anchor is the historical ledger
        # tree, not the current ledger.
        doc43 = read_json(kp42)
        doc43["pass_9_evidence_integrity_remediation"]["findings_logged"] = read_json(
            full / f"{LEDGER_REL}.json"
        )["finding_count"]
        write_json(kp42, doc43)
        expect_reject(full, "S43_checkpoint_findings_logged_current_count_confusion", needle="findings_logged")

        # S44: five-way dual count wrong value in execution report
        # (P16-02). The degenerate .get("dual", val) fallback accepted
        # 999 at the gate; explicit EXPECTED_CTV_DUAL must reject it.
        rp44 = full / f"{REPORT_REL}.json"
        doc44 = read_json(rp44)
        doc44["five_way_verification_distinction"]["dual_contract_and_oracle_verification_count"] = 999
        write_json(rp44, doc44)
        expect_reject(full, "S44_report_dual_wrong_value", needle="dual_contract_and_oracle_verification_count")

        # S45: top-level dual mirror wrong value (P16-02 same-class).
        # Generated top-level mirrors are golden-checked independently.
        doc45 = read_json(rp44)
        doc45["dual_contract_and_oracle_verification_count"] = 999
        write_json(rp44, doc45)
        expect_reject(full, "S45_report_top_dual_mirror_wrong_value", needle="top-level dual_contract_and_oracle_verification_count")

        # S46: summary trace extended field as float (P16-02/O-1).
        # br_mapped joins the full numeric trace recomputation.
        sp46 = full / f"{SUMM_REL}.json"
        doc46 = read_json(sp46)
        doc46["traceability_conformance_and_risks"]["br_mapped"] = float(
            doc46["traceability_conformance_and_risks"]["br_mapped"]
        )
        write_json(sp46, doc46)
        expect_reject(full, "S46_summary_trace_extended_float", needle="br_mapped")

        # S47: P16 disposition dropped from checkpoint only (P16-01..03
        # derivation). Ledger and DOC-15 section 12 still carry P16-02;
        # the derived three-way disposition equality must reject.
        doc47 = read_json(kp42)
        doc47["pass_17_evidence_coverage_completion"]["dispositions"].pop("P16-02", None)
        write_json(kp42, doc47)
        expect_reject(full, "S47_p16_disposition_drift_checkpoint", needle="P16 disposition drift")

        # S48: DEC-102 formal-acceptance record removed (DEC-102 guard).
        # The RR-T04-REV-01 closure is unauthorized without the durable
        # record and must fail closed by name.
        ap48 = full / f"{ACCEPT_REL}.json"
        ap48.unlink()
        expect_reject(full, "S48_acceptance_record_missing", needle="formal acceptance")

        # S49: acceptance verdict tampered to REQUEST_CHANGES (DEC-102).
        doc49 = read_json(ap48)
        doc49["independent_audit"]["verdict"] = "REQUEST_CHANGES"
        write_json(ap48, doc49)
        expect_reject(full, "S49_acceptance_verdict_tampered", needle="verdict")

        # S50: acceptance audit-report SHA-256 tampered (DEC-102).
        doc50 = read_json(ap48)
        doc50["independent_audit"]["report_sha256"] = "0" * 64
        write_json(ap48, doc50)
        expect_reject(full, "S50_acceptance_sha256_tampered", needle="SHA-256")

        # S51: unauthorized closure of RR-T04-CTV-01 in BOTH
        # serializations (DEC-102 guard). Only RR-T04-REV-01 may carry
        # the closed status, and only with a verifying record; any
        # other closure is premature and must reject by name.
        rp51 = full / f"{RES_REL}.json"
        doc51 = read_json(rp51)
        _row51 = next(o for o in doc51["items"] if o["id"] == "RR-T04-CTV-01")
        _row51["status"] = "CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE"
        write_json(rp51, doc51)
        def _close51(rows):
            for _r in rows:
                if _r["id"] == "RR-T04-CTV-01":
                    _r["status"] = "CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE"
        edit_csv(full / f"{RES_REL}.csv", _close51)
        expect_reject(full, "S51_unauthorized_ctv_closure", needle="premature")

        # S52: RR-T04-REV-01 silently reopened to OPEN in BOTH
        # serializations (DEC-102 guard). The golden status map and
        # the verifying acceptance record must reject the drift.
        doc52 = read_json(rp51)
        _row52 = next(o for o in doc52["items"] if o["id"] == "RR-T04-REV-01")
        _row52["status"] = "OPEN"
        write_json(rp51, doc52)
        def _reopen52(rows):
            for _r in rows:
                if _r["id"] == "RR-T04-REV-01":
                    _r["status"] = "OPEN"
        edit_csv(full / f"{RES_REL}.csv", _reopen52)
        expect_reject(full, "S52_rev01_reopened_drift", needle="RR-T04-REV-01")

        # S24: final pristine state passes again after all restores
        # (renumbered from S18 in Pass 11; label S18 retired. Pass 13 appends
        # S25-S32, Pass 15 appends S33-S38, Pass 17 appends S39-S47,
        # and DEC-102 formal acceptance appends S48-S52
        # above, keeping this final pristine check last under S24; labels
        # are identities, not execution positions — DOC-15 §10.3/§11/§12.)
        proc = run_gate(full)
        record("S24_pristine_after_restores_passes", proc.returncode == 0, f"(rc={proc.returncode})")

    failed = [n for n, ok, _ in RESULTS if not ok]
    print(f"E2E_SUMMARY total={len(RESULTS)} failed={failed}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
