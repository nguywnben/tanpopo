#!/usr/bin/env python3
"""Negative-mutation tests for validate_teep05.py (Stage 4, PAND-72).

Builds a synthetic COMPLETE 67-unit fixture tree from the frozen
TEEP-03/04 registers (independent of the real Stage 2-4 units), proves the
positive case green, then proves each validator rule fails closed under a
targeted mutation. Stdlib only.

Run from the repository root:
  PYTHONDONTWRITEBYTECODE=1 python3 -m unittest \
      docs/planning/teep-05/validation/test_validate_teep05.py
"""
import csv
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
REAL_ROOT = HERE.parents[3]  # HERE=validation; parents: teep-05, planning, docs, repo
_spec = importlib.util.spec_from_file_location("validate_teep05", HERE / "validate_teep05.py")
validator = importlib.util.module_from_spec(_spec)
sys.modules[_spec.name] = validator
_spec.loader.exec_module(validator)

QA_IDS = {"TP-IMP-0058", "TP-IMP-0074", "TP-IMP-0084", "TP-IMP-0094",
          "TP-IMP-0101", "TP-IMP-0107", "TP-IMP-0110", "TP-IMP-0111",
          "TP-IMP-0112"}
FE_IDS = {"TP-IMP-0055", "TP-IMP-0087", "TP-IMP-0092", "TP-IMP-0108",
          "TP-IMP-0109"}
PLATFORM_IDS = {"TP-IMP-0048", "TP-IMP-0057", "TP-IMP-0102", "TP-IMP-0105",
                "TP-IMP-0113", "TP-IMP-0114"}
ZERO_FEATURE_IDS = QA_IDS | {"TP-IMP-0048", "TP-IMP-0113", "TP-IMP-0114"}
HYBRID_IDS = ["TP-IMP-0056", "TP-IMP-0059", "TP-IMP-0068"]
UI_EXTRA_IDS = set(HYBRID_IDS) | {"TP-IMP-0055"}
EXIT_GATES = {"W0": "TP-IMP-0058", "W1": "TP-IMP-0074", "W2": "TP-IMP-0084",
              "W3": "TP-IMP-0094", "W4": "TP-IMP-0101", "W5": "TP-IMP-0107",
              "W5B": "TP-IMP-0110", "W6": "TP-IMP-0114"}
WAVE_FIRST = {"W0": "TP-IMP-0048", "W1": "TP-IMP-0059", "W2": "TP-IMP-0075",
              "W3": "TP-IMP-0085", "W4": "TP-IMP-0095", "W5": "TP-IMP-0102",
              "W5B": "TP-IMP-0108", "W6": "TP-IMP-0111"}
PREREQS = {"W0": [], "W1": ["W0"], "W2": ["W1"], "W3": ["W1"],
           "W4": ["W2", "W3"], "W5": ["W2", "W3", "W4"], "W5B": ["W5"],
           "W6": ["W5B"]}
SPINE = ("TP-IMP-0048 TP-IMP-0049 TP-IMP-0050 TP-IMP-0051 TP-IMP-0052 "
         "TP-IMP-0053 TP-IMP-0056 TP-IMP-0057 TP-IMP-0058 TP-IMP-0059 "
         "TP-IMP-0060 TP-IMP-0061 TP-IMP-0062 TP-IMP-0063 TP-IMP-0064 "
         "TP-IMP-0068 TP-IMP-0069 TP-IMP-0070 TP-IMP-0071 TP-IMP-0072 "
         "TP-IMP-0074 TP-IMP-0075 TP-IMP-0076 TP-IMP-0078 TP-IMP-0079 "
         "TP-IMP-0080 TP-IMP-0084 TP-IMP-0095 TP-IMP-0096 TP-IMP-0100 "
         "TP-IMP-0101 TP-IMP-0102 TP-IMP-0104 TP-IMP-0105 TP-IMP-0107 "
         "TP-IMP-0108 TP-IMP-0109 TP-IMP-0110 TP-IMP-0111 TP-IMP-0113 "
         "TP-IMP-0114").split()
ALL_IDS = [f"TP-IMP-{n:04d}" for n in range(48, 115)]


def owner_of(uid):
    if uid in QA_IDS:
        return "QA & Debugger"
    if uid in FE_IDS:
        return "Frontend Engineer"
    if uid in PLATFORM_IDS:
        return "Platform & Release"
    return "Software Engineer"


def wave_of(uid):
    return validator.wave_of_unit_number(int(uid.split("-")[-1]))


def deps_of(uid):
    if uid == "TP-IMP-0048":
        return ["TP-IMP-0046"]
    wave = wave_of(uid)
    if WAVE_FIRST[wave] == uid:
        return [EXIT_GATES[w] for w in PREREQS[wave]]
    if uid in SPINE:
        return [SPINE[SPINE.index(uid) - 1]]
    return [WAVE_FIRST[wave]]


def q(s):
    return '"' + str(s).replace("\\", "\\\\").replace('"', '\\"') + '"'


def fm_list(key, values):
    if not values:
        return [f"{key}: []"]
    return [f"{key}:"] + [f"  - {q(v)}" for v in values]


def build_assignment():
    trace = json.loads((REAL_ROOT / validator.TRACE_REL).read_text(encoding="utf-8"))
    milestone = json.loads((REAL_ROOT / validator.MILESTONE_REL).read_text(encoding="utf-8"))
    rows = {r["feature_id"]: r for r in trace["features"]}
    wave_feats = {w["wave_id"]: list(w["feature_ids"]) for w in milestone["waves"]}
    units = {uid: {"features": [], "ac_ids": [], "ctv_ids": [],
                   "error_codes": [], "obligations": []} for uid in ALL_IDS}
    load = {uid: [0, 0] for uid in ALL_IDS}  # [feat_count, ac_count]
    for wave, feat_ids in wave_feats.items():
        eligible = [u for u in ALL_IDS if wave_of(u) == wave and u not in ZERO_FEATURE_IDS]
        for fid in sorted(feat_ids):
            row = rows[fid]
            candidates = [u for u in eligible
                          if load[u][0] < 5 and load[u][1] + len(row["ac_ids"]) <= 16]
            assert candidates, f"fixture cannot place {fid} in {wave} under caps"
            chosen = min(candidates, key=lambda u: (load[u][1], load[u][0], u))
            units[chosen]["features"].append(fid)
            units[chosen]["ac_ids"].extend(row["ac_ids"])
            load[chosen][0] += 1
            load[chosen][1] += len(row["ac_ids"])
    for uid in ALL_IDS:
        bag = units[uid]
        for key in ("domains", "br_ids", "brule_ids", "lifecycle_ids", "adr_ids",
                    "strategic_decision_ids", "arch_ids", "nfr_ids", "inn_ids"):
            vals = []
            for fid in bag["features"]:
                vals.extend([rows[fid]["domain_id"]] if key == "domains" else rows[fid].get(key, []))
            bag[key] = sorted(set(vals))
        tables = []
        for fid in bag["features"]:
            tables.extend(rows[fid].get("sql_tables", []))
        bag["direct_sql_tables"] = sorted(set(tables))
    ctv_ids = sorted(v["vector_id"] for v in
                     json.loads((REAL_ROOT / validator.CTV_REL).read_text(encoding="utf-8"))["vectors"])
    err_ids = sorted(e["error_code"] for e in
                     json.loads((REAL_ROOT / validator.ERRORS_REL).read_text(encoding="utf-8"))["errors"])
    ledger = json.loads((REAL_ROOT / validator.LEDGER_REL).read_text(encoding="utf-8"))
    obligations = sorted(i["id"] for i in ledger["items"] if i["id"] != "RR-T04-REV-01")
    impl_eligible = [u for u in ALL_IDS if wave_of(u) in ("W0", "W1", "W2", "W3", "W4", "W5")
                     and u not in ZERO_FEATURE_IDS]
    for i, ctv in enumerate(ctv_ids):
        units[impl_eligible[i % len(impl_eligible)]]["ctv_ids"].append(ctv)
    units["TP-IMP-0111"]["ctv_ids"] = list(ctv_ids)
    for i, err in enumerate(err_ids):
        units[impl_eligible[i % len(impl_eligible)]]["error_codes"].append(err)
    for uid in ALL_IDS:
        for key in ("ctv_ids", "error_codes"):
            units[uid].setdefault(key, [])
    for i, ob in enumerate(obligations):
        units[ALL_IDS[i % len(ALL_IDS)]]["obligations"].append(ob)
    for uid in ALL_IDS:
        units[uid].setdefault("obligations", [])
    return units, ctv_ids


def unit_text(uid, bag):
    lines = ["---", f"unit_id: {q(uid)}", f"wave: {q(wave_of(uid))}",
             f"title: {q('Fixture unit ' + uid)}", "status: PLANNED_UNSTARTED",
             f"owner_role: {q(owner_of(uid))}"]
    lines += fm_list("secondary_roles", [])
    lines += [f"size: {q('M')}", f"review_tier: {q('REQUIRES_STRONG_REVIEW')}"]
    lines += fm_list("dependencies", deps_of(uid))
    for key in ("features", "domains", "br_ids", "brule_ids", "ac_ids",
                "lifecycle_ids", "adr_ids", "strategic_decision_ids", "arch_ids",
                "nfr_ids", "inn_ids", "direct_sql_tables"):
        lines += fm_list(key, bag[key])
    lines += fm_list("migration_steps", [])
    lines += fm_list("ctv_ids", sorted(bag["ctv_ids"]))
    lines += fm_list("error_codes", sorted(bag["error_codes"]))
    lines += fm_list("obligations", bag["obligations"])
    if uid in UI_EXTRA_IDS:
        targets = ["web/console/src/pages/fixture/", validator.I18N_PATH, validator.DIST_PATH]
    else:
        targets = [f"tests/integration/test_{uid.split('-')[-1]}_gate_test.go"]
    lines += fm_list("target_paths", targets)
    lines += ["production_runtime_verified: false", "---", "",
              f"# `{uid}` — Fixture unit {uid}", "",
              "> **Epistemic state:** `production_runtime_verified: false` — planning verifies nothing. "
              "`GATE-REL-07` remains `BLOCKED`; `visual_identity_locked: false` holds.", "",
              "## 1. Objective, Scope & Non-Goals", "", "Fixture objective.", "",
              "## 2. Normative Contract & Architecture Bindings", "", "Fixture bindings.", ""]
    if uid in HYBRID_IDS:
        lines += ["**Stage 3 UI enrichment (fixture):** hybrid enrichment block.", ""]
    lines += ["## 3. Exact Repository Delta & File Ownership", "", "Fixture delta.", "",
              "## 4. Data, State Machine & Invariant Rules", "", "Fixture invariants."]
    if uid == "TP-IMP-0108":
        lines += ["", "The future v2 schema requires visual_identity_locked: true only after Founder approval."]
    lines += ["", "## 5. Security, Trust Boundary & Failure Modes", "", "Fixture security.", "",
              "## 6. Verification Matrix & Prove-It Test Plan", "", "Fixture verification.", "",
              "## 7. Assurance Obligation & Defect Closure Mapping", "",
              "| Obligation | Mapping (never closure) |", "|---|---|"]
    for ob in bag["obligations"]:
        lines.append(f"| `{ob}` | preserved status unchanged until live evidence |")
    lines += ["", "## 8. Entry Criteria, Exit Criteria, Rollback Plan & Review Gate", "",
              "Fixture entry and exit.", ""]
    return "\n".join(lines)


def write(path: Path, text: str):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")


def build_fixture(root: Path):
    assignment, _ = build_assignment()
    teep05 = root / "docs/planning/teep-05"
    for uid in ALL_IDS:
        write(teep05 / "units" / f"{uid}.md", unit_text(uid, assignment[uid]))
    stub_doc = ("# Fixture\n\n> **Epistemic state:** `production_runtime_verified: false` · "
                "`GATE-REL-07: BLOCKED` · `visual_identity_locked: false`\n")
    for name in ("01-BASELINE-EVOLUTION-AND-RECONCILIATION.md",
                 "02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md",
                 "04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md"):
        write(teep05 / name, stub_doc)
    doc03 = ["# Fixture doc 03", "", stub_doc.rstrip(), "", "## 3. Full adjacency list (67 units)", "",
             "| Unit | Wave | Owner | Dependencies | Downstream | Stage |", "|---|---|---|---|---|---|"]
    for uid in ALL_IDS:
        deps = ", ".join(f"`{d}`" for d in deps_of(uid))
        doc03.append(f"| [`{uid}`](./units/{uid}.md) | `{wave_of(uid)}` | {owner_of(uid)} | {deps} | — | S |")
    doc03 += ["", "## 4. Critical path (41 units)", "", "```text",
              " -> ".join(SPINE), "```", "", "## 5. Validation contract", "", "Fixture."]
    write(teep05 / "03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md", "\n".join(doc03) + "\n")
    doc05 = ["# Fixture doc 05", "", stub_doc.rstrip(), "", "## 7. Hybrid enrichment contract", "",
             "| Unit (link) | Wave | Console surface | Patterns | Obligations |", "|---|---|---|---|---|"]
    for uid in HYBRID_IDS:
        doc05.append(f"| [`{uid}`](./units/{uid}.md) | `{wave_of(uid)}` | `fixture/` | `Banner` | — |")
    doc05 += ["", "## 8. Verification summary", "", "Fixture."]
    write(teep05 / "05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md", "\n".join(doc05) + "\n")
    # Frozen registers copied from the real repository (independent oracle).
    for rel in (validator.TRACE_REL, validator.ERRORS_REL, validator.CTV_REL,
                validator.LEDGER_REL, validator.MILESTONE_REL):
        dest = root / rel
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(REAL_ROOT / rel, dest)
    for n in range(1, 48):
        write(root / "docs/planning/units" / f"TP-IMP-{n:04d}.md", "stub\n")
    for sub in ("01-intelligence", "02-product", "03-architecture", "04-specifications"):
        for i in range(35):
            write(root / "docs/teep" / sub / f"stub-{i:02d}.md", "stub\n")
    entries = []
    for uid in ALL_IDS:
        text = (teep05 / "units" / f"{uid}.md").read_text(encoding="utf-8")
        fm = validator.parse_frontmatter(text)
        entries.append({"unit_id": uid, "wave": fm["wave"], "title": fm["title"],
                        "owner_role": fm["owner_role"], "status": fm["status"],
                        "production_runtime_verified": fm["production_runtime_verified"],
                        "dependencies": fm["dependencies"]})
    data_dir = teep05 / "data"
    data_dir.mkdir(parents=True, exist_ok=True)
    (data_dir / "work-units-registry.json").write_text(
        json.dumps({"units": entries}, indent=2), encoding="utf-8", newline="\n")
    with (data_dir / "work-units-registry.csv").open("w", newline="\n", encoding="utf-8") as fh:
        w = csv.writer(fh, lineterminator="\n")
        w.writerow(["unit_id", "wave", "owner_role"])
        for e in entries:
            w.writerow([e["unit_id"], e["wave"], e["owner_role"]])
    return assignment


class FixtureTestCase(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls._pristine_tmp = tempfile.TemporaryDirectory()
        cls.pristine = Path(cls._pristine_tmp.name) / "repo"
        cls.assignment = build_fixture(cls.pristine)

    @classmethod
    def tearDownClass(cls):
        cls._pristine_tmp.cleanup()

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name) / "repo"
        shutil.copytree(self.pristine, self.root)

    def tearDown(self):
        self._tmp.cleanup()

    def codes(self, root=None):
        findings, _notes = validator.validate(root or self.root)
        return [f.code for f in findings], findings

    def unit_path(self, uid):
        return self.root / "docs/planning/teep-05/units" / f"{uid}.md"

    def read_unit(self, uid):
        return self.unit_path(uid).read_text(encoding="utf-8")

    def write_unit(self, uid, text):
        self.unit_path(uid).write_text(text, encoding="utf-8", newline="\n")

    def fm_of(self, uid):
        return validator.parse_frontmatter(self.read_unit(uid))

    def remove_list_item(self, uid, key, value):
        text = self.read_unit(uid)
        line = f'  - "{value}"\n'
        self.assertIn(line, text, f"{value} not found under {key} in {uid}")
        anchor = text.index(f"{key}:")
        at = text.index(line, anchor)
        self.write_unit(uid, text[:at] + text[at + len(line):])

    def add_list_item(self, uid, key, value):
        lines = self.read_unit(uid).splitlines(keepends=True)
        for i, ln in enumerate(lines):
            if ln.startswith(f"{key}:"):
                if ln.rstrip().endswith(": []"):
                    lines[i] = f"{key}:\n"
                    lines.insert(i + 1, f'  - "{value}"\n')
                else:
                    j = i + 1
                    while j < len(lines) and (lines[j].startswith("  - ") or lines[j].strip() == ""):
                        j += 1
                    lines.insert(j, f'  - "{value}"\n')
                break
        else:
            self.fail(f"key {key} not found in {uid}")
        self.write_unit(uid, "".join(lines))

    def set_fm_value(self, uid, key, raw):
        text = self.read_unit(uid)
        new, n = re.subn(rf"^{re.escape(key)}:.*$", f"{key}: {raw}", text, count=1, flags=re.M)
        self.assertEqual(1, n, f"{key} line not found in {uid}")
        self.write_unit(uid, new)


class TestPositiveFixture(FixtureTestCase):
    def test_complete_fixture_is_green(self):
        codes, findings = self.codes()
        self.assertEqual([], findings, [f.line() for f in findings])

    def test_cli_green_on_fixture(self):
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
        proc = subprocess.run([sys.executable, str(HERE / "validate_teep05.py"),
                               "--repo-root", str(self.root)],
                              capture_output=True, text=True, env=env, timeout=120)
        self.assertEqual(0, proc.returncode, proc.stdout + proc.stderr)
        self.assertIn("0 finding(s)", proc.stdout)


class TestNegativeMutations(FixtureTestCase):
    def assert_code(self, expected):
        codes, findings = self.codes()
        self.assertIn(expected, codes, [f.line() for f in findings])

    def test_missing_unit_fails_unit_set(self):
        self.unit_path("TP-IMP-0114").unlink()
        self.assert_code("UNIT-SET")

    def test_cycle_fails_dag(self):
        self.add_list_item("TP-IMP-0060", "dependencies", "TP-IMP-0062")
        self.assert_code("DAG-CYCLE")

    def test_nonmonotonic_dep_fails(self):
        self.add_list_item("TP-IMP-0059", "dependencies", "TP-IMP-0114")
        self.assert_code("DAG-MONOTONIC")

    def test_crosswave_deviation_fails(self):
        self.remove_list_item("TP-IMP-0085", "dependencies", "TP-IMP-0074")
        self.add_list_item("TP-IMP-0085", "dependencies", "TP-IMP-0084")
        self.assert_code("DAG-CROSSWAVE")

    def test_coverage_gap_fails(self):
        feat = self.fm_of("TP-IMP-0059")["features"][0]
        self.remove_list_item("TP-IMP-0059", "features", feat)
        self.assert_code("COVERAGE")

    def test_unknown_id_fails_coverage(self):
        self.add_list_item("TP-IMP-0059", "features", "FEAT-999")
        self.assert_code("COVERAGE")

    def test_disjoint_violation_fails(self):
        feat = self.fm_of("TP-IMP-0059")["features"][0]
        self.add_list_item("TP-IMP-0060", "features", feat)
        self.assert_code("DISJOINT")

    def test_feature_cap_fails(self):
        donor = self.fm_of("TP-IMP-0059")["features"]
        target = self.fm_of("TP-IMP-0060")["features"]
        for feat in donor:
            self.remove_list_item("TP-IMP-0059", "features", feat)
            self.add_list_item("TP-IMP-0060", "features", feat)
        self.assertGreater(len(self.fm_of("TP-IMP-0060")["features"]), 5)
        self.assert_code("CAPS")

    def test_runtime_verified_flip_fails(self):
        self.set_fm_value("TP-IMP-0059", "production_runtime_verified", "true")
        self.assert_code("FRONTMATTER")

    def test_status_flip_fails(self):
        self.set_fm_value("TP-IMP-0059", "status", "DONE")
        self.assert_code("FRONTMATTER")

    def test_missing_frontmatter_key_fails(self):
        text = re.sub(r"^size:.*\n", "", self.read_unit("TP-IMP-0059"), count=1, flags=re.M)
        self.write_unit("TP-IMP-0059", text)
        self.assert_code("FRONTMATTER")

    def test_wave_mismatch_fails(self):
        self.set_fm_value("TP-IMP-0059", "wave", '"W2"')
        self.assert_code("WAVE")

    def test_early_visual_lock_fails(self):
        text = self.read_unit("TP-IMP-0059") + "\nvisual_identity_locked: true\n"
        self.write_unit("TP-IMP-0059", text)
        self.assert_code("LOCKS")

    def test_gate_unblocked_fails(self):
        text = self.read_unit("TP-IMP-0059") + "\nGATE-REL-07: UNBLOCKED\n"
        self.write_unit("TP-IMP-0059", text)
        self.assert_code("LOCKS")

    def test_closure_claim_fails(self):
        text = self.read_unit("TP-IMP-0059")
        self.assertIn("preserved status unchanged", text)
        self.write_unit("TP-IMP-0059", text.replace(
            "preserved status unchanged until live evidence",
            "Closed by this unit", 1))
        self.assert_code("CLOSURE-CLAIMS")

    def test_archived_obligation_owned_fails(self):
        self.add_list_item("TP-IMP-0059", "obligations", "RR-T04-REV-01")
        self.assert_code("COVERAGE")

    def test_ctv_cert_shrink_fails(self):
        ctv = self.fm_of("TP-IMP-0111")["ctv_ids"][0]
        self.remove_list_item("TP-IMP-0111", "ctv_ids", ctv)
        self.assert_code("CTV-CERT")

    def test_structure_heading_fails(self):
        text = self.read_unit("TP-IMP-0059").replace(
            "## 6. Verification Matrix", "## 6. Misc", 1)
        self.write_unit("TP-IMP-0059", text)
        self.assert_code("STRUCTURE")

    def test_ui_i18n_drop_fails(self):
        self.remove_list_item("TP-IMP-0056", "target_paths", validator.I18N_PATH)
        self.assert_code("UI-OWNERSHIP")

    def test_enrichment_drop_fails(self):
        text = self.read_unit("TP-IMP-0056").replace(
            "Stage 3 UI enrichment", "Removed enrichment", 1)
        self.write_unit("TP-IMP-0056", text)
        self.assert_code("ENRICHMENT")

    def test_crlf_fails_lf(self):
        path = self.unit_path("TP-IMP-0059")
        path.write_bytes(path.read_bytes() + b"crlf line\r\n")
        self.assert_code("LF")

    def test_broken_link_fails(self):
        text = self.read_unit("TP-IMP-0059") + "\n[missing](./no-such-file.md)\n"
        self.write_unit("TP-IMP-0059", text)
        self.assert_code("LINKS")

    def test_rc9_extra_file_fails_frozen_corpus(self):
        write(self.root / "docs/planning/units/TP-IMP-0048.md", "stub\n")
        self.assert_code("FROZEN-CORPUS")

    def test_teep_extra_file_fails_frozen_corpus(self):
        write(self.root / "docs/teep/extra-doc.md", "stub\n")
        self.assert_code("FROZEN-CORPUS")

    def test_registry_drift_fails(self):
        reg = self.root / "docs/planning/teep-05/data/work-units-registry.json"
        payload = json.loads(reg.read_text(encoding="utf-8"))
        for entry in payload["units"]:
            if entry["unit_id"] == "TP-IMP-0059":
                entry["owner_role"] = "Software Engineer (drifted)"
        reg.write_text(json.dumps(payload, indent=2), encoding="utf-8", newline="\n")
        self.assert_code("REGISTRY")

    def test_registry_missing_fails(self):
        (self.root / "docs/planning/teep-05/data/work-units-registry.json").unlink()
        self.assert_code("REGISTRY")

    def test_doc03_adjacency_drift_fails(self):
        doc03 = self.root / "docs/planning/teep-05/03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md"
        text = doc03.read_text(encoding="utf-8")
        row = next(ln for ln in text.splitlines() if "TP-IMP-0060" in ln and ln.startswith("|"))
        self.assertIn("TP-IMP-0059", row)
        doc03.write_text(text.replace(row, row.replace("`TP-IMP-0059`", "`TP-IMP-0048`"), 1),
                         encoding="utf-8", newline="\n")
        self.assert_code("DOC03-ADJACENCY")

    def test_critical_path_break_fails(self):
        self.remove_list_item("TP-IMP-0053", "dependencies", "TP-IMP-0052")
        self.add_list_item("TP-IMP-0053", "dependencies", "TP-IMP-0048")
        self.assert_code("CRITICAL-PATH")

    def test_cli_red_on_mutation(self):
        self.unit_path("TP-IMP-0114").unlink()
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
        proc = subprocess.run([sys.executable, str(HERE / "validate_teep05.py"),
                               "--repo-root", str(self.root)],
                              capture_output=True, text=True, env=env, timeout=120)
        self.assertEqual(1, proc.returncode, proc.stdout + proc.stderr)
        self.assertIn("UNIT-SET", proc.stdout)


@unittest.skipUnless(shutil.which("git"), "git not available")
class TestGitChecks(FixtureTestCase):
    def _git(self, *args, name="Nguyễn Công Ben", email="nben940665@gmail.com"):
        subprocess.run(["git", "-C", str(self.root), "-c", f"user.name={name}",
                        "-c", f"user.email={email}", *args],
                       check=True, capture_output=True, timeout=120,
                       env=dict(os.environ, PYTHONDONTWRITEBYTECODE="1"))

    def _head_sha(self):
        proc = subprocess.run(["git", "-C", str(self.root), "rev-parse", "HEAD"],
                              capture_output=True, text=True, check=True, timeout=60)
        return proc.stdout.strip()

    def test_wrong_identity_and_frozen_mutation_fail(self):
        self._git("init", "-q")
        self._git("add", "-A")
        self._git("commit", "-q", "-m", "fixture baseline")
        root_sha = self._head_sha()
        stub = self.root / "docs/teep/01-intelligence/stub-00.md"
        stub.write_text("mutated\n", encoding="utf-8", newline="\n")
        self._git("add", "-A")
        self._git("commit", "-q", "-m", "bad commit", name="Wrong Person",
                  email="wrong@example.com")
        old_base, old_range = validator.BASELINE_SHA, validator.IDENTITY_RANGE_START
        try:
            validator.BASELINE_SHA = root_sha
            validator.IDENTITY_RANGE_START = root_sha
            codes, findings = self.codes()
        finally:
            validator.BASELINE_SHA, validator.IDENTITY_RANGE_START = old_base, old_range
        lines = [f.line() for f in findings]
        self.assertIn("GIT-FROZEN", codes, lines)
        self.assertIn("GIT-IDENTITY", codes, lines)


if __name__ == "__main__":
    unittest.main()

