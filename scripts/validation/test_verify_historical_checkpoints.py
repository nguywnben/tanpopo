#!/usr/bin/env python3
"""Synthetic-history tests for verify_historical_checkpoints.py (S3-1).

Builds a tiny full-history git repository whose four commits play the
roles of 032e7d5d / 784a0c8e / 6d13799b / 57b20aaa (module anchors are
monkeypatched, mirroring TestGitChecks precedent in
test_validate_teep05.py), with stub replay scripts at the anchor
commits so replays run offline. Proves P-HIST-01/02 green and
N-HIST-01..06 fail closed with the design finding codes.

Run from the repository root:
  PYTHONDONTWRITEBYTECODE=1 python3 -m unittest \
      scripts/validation/test_verify_historical_checkpoints.py
"""
import importlib.util
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location(
    "verify_historical_checkpoints", HERE / "verify_historical_checkpoints.py")
verifier = importlib.util.module_from_spec(_spec)
sys.modules[_spec.name] = verifier
_spec.loader.exec_module(verifier)

ENV = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
CORE_DOCS = [
    "00-IMPLEMENTATION-PROGRAM-INDEX.md", "01-BASELINE-EVOLUTION-AND-RECONCILIATION.md",
    "02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md", "03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md",
    "04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md",
    "05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md", "06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md",
]
TEEP04_STUB_VALIDATOR = '''#!/usr/bin/env python3
import json, sys
from pathlib import Path
here = Path(__file__).resolve()
nm = here.parents[4] / "web/console/node_modules"
missing = [rel for rel in ("openapi-typescript/bin/cli.js", "js-yaml", "ajv", "ajv-formats")
           if not (nm / rel).exists()]
if missing:
    print(f"stub: node tooling missing {missing}", file=sys.stderr)
    sys.exit(1)
print(json.dumps({
    "status": "ALL_AUTOMATED_SPECIFICATION_CHECKS_PASSED",
    "traceability_conformance_and_risks": {
        "premature_closures": 0, "gate_rel_07_status": "BLOCKED"}}))
'''
TEEP05_STUB_VALIDATOR = '''#!/usr/bin/env python3
import json, sys
if "--format" in sys.argv:
    print(json.dumps({"finding_count": 0, "findings": [], "notes": []}))
else:
    print("validate_teep05 stub: 0 finding(s)")
'''
PREFLIGHT_STUB = '''#!/usr/bin/env python3
print("PREFLIGHT_OK L5-ready (stub)")
'''


def write(path: Path, text: str):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8", newline="\n")


def git(root: Path, *args):
    subprocess.run(["git", "-C", str(root), "-c", "user.name=Nguyễn Công Ben",
                    "-c", "user.email=nben940665@gmail.com", *args],
                   check=True, capture_output=True, timeout=120, env=ENV)


def head_sha(root: Path) -> str:
    proc = subprocess.run(["git", "-C", str(root), "rev-parse", "HEAD"],
                          capture_output=True, text=True, check=True, timeout=60)
    return proc.stdout.strip()


def commit_all(root: Path, message: str) -> str:
    git(root, "add", "-A")
    git(root, "commit", "-q", "-m", message)
    return head_sha(root)


def touch_prod(root: Path, marker: str):
    write(root / "cmd/tanpopo/main.go", f"package main // {marker}\n")


def make_node_modules(dst: Path, omit: str | None = None):
    if omit != "openapi-typescript/bin/cli.js":
        cli = dst / "openapi-typescript/bin/cli.js"
        cli.parent.mkdir(parents=True, exist_ok=True)
        cli.write_text("// stub cli\n", encoding="utf-8")
    for name in ("js-yaml", "ajv", "ajv-formats"):
        if name == omit:
            continue
        d = dst / name
        d.mkdir(parents=True, exist_ok=True)
        (d / "package.json").write_text('{"name":"stub"}\n', encoding="utf-8")
    return dst


def build_synthetic_repo(root: Path) -> dict[str, str]:
    git(root, "init", "-q")
    write(root / ".gitignore", "node_modules/\n__pycache__/\n")
    write(root / "docs/teep/04-specifications/00-SPECIFICATION-INDEX.md", "# stub index\n")
    vdir = root / "docs/teep/04-specifications/validation"
    write(vdir / "preflight_teep04_environment.py", PREFLIGHT_STUB)
    write(vdir / "validate_teep04.py", TEEP04_STUB_VALIDATOR)
    write(root / "docs/planning/units/TP-IMP-0047.md", "stub RC9 unit\n")
    for name in CORE_DOCS:
        write(root / "docs/planning/teep-05" / name, "# stub core doc\n")
    write(root / "docs/planning/teep-05/units/TP-IMP-0048.md",
          "---\nunit_id: \"TP-IMP-0048\"\nstatus: PLANNED_UNSTARTED\n---\n")
    write(root / "docs/planning/teep-05/data/validation-summary.json", "{}\n")
    write(root / "docs/planning/teep-05/validation/validate_teep05.py", TEEP05_STUB_VALIDATOR)
    touch_prod(root, "anchor-032e")
    write(root / "web/console/package.json", "{}\n")
    anchors = {"032e": commit_all(root, "anchor 032e role")}
    touch_prod(root, "anchor-784a")
    anchors["784a"] = commit_all(root, "anchor 784a role")
    touch_prod(root, "anchor-6d13")
    anchors["6d13"] = commit_all(root, "anchor 6d13 role")
    touch_prod(root, "anchor-57b2")
    anchors["57b2"] = commit_all(root, "anchor 57b2 role")
    return anchors


@unittest.skipUnless(shutil.which("git"), "git not available")
class TestHistoricalCheckpoints(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.base = Path(self._tmp.name)
        self.root = self.base / "repo"
        self.root.mkdir()
        self.anchors = build_synthetic_repo(self.root)
        self._patched = []
        for name, role in (("ANCHOR_032E", "032e"), ("ANCHOR_784A", "784a"),
                           ("ANCHOR_6D13", "6d13"), ("ANCHOR_57B2", "57b2")):
            self._patched.append((name, getattr(verifier, name)))
            setattr(verifier, name, self.anchors[role])
        self.addCleanup(self._restore)
        self.nm = make_node_modules(self.base / "node_modules")
        self.pristine = self.base / "pristine"
        shutil.copytree(self.root, self.pristine)

    def _restore(self):
        for name, value in self._patched:
            setattr(verifier, name, value)

    def _fresh_copy(self):
        dest = self.base / f"case-{len(list(self.base.glob('case-*'))) + 1}"
        shutil.copytree(self.pristine, dest)
        return dest

    def _validate(self, root):
        findings, notes = verifier.validate(root, "require", self.nm)
        return {f.code for f in findings}, findings

    def test_p_hist_01_clean_history_and_production_edit_replay_green(self):
        root = self._fresh_copy()
        touch_prod(root, "production edit after anchors")
        commit_all(root, "feat: production-path edit (not frozen corpus)")
        codes, findings = self._validate(root)
        self.assertEqual([], [f.line() for f in findings])
        self.assertEqual(set(), codes)

    def test_p_hist_02_symlinked_node_modules_keep_status_clean(self):
        root = self._fresh_copy()
        dest = self.base / "clone-784a"
        rc, err = verifier.clone_at(root, self.anchors["784a"], dest)
        self.assertEqual(0, rc, err)
        verifier.symlink_node_modules(self.nm, dest / "web/console/node_modules")
        self.assertTrue((dest / "web/console/node_modules/ajv").is_symlink())
        proc = subprocess.run(["git", "-C", str(dest), "status", "--porcelain"],
                              capture_output=True, text=True, check=True, timeout=60)
        self.assertEqual("", proc.stdout)

    def test_n_hist_01_shallow_clone_fails_closed(self):
        root = self._fresh_copy()
        shallow = self.base / "shallow"
        subprocess.run(["git", "clone", "-q", "--depth", "1",
                        f"file://{root}", str(shallow)],
                       check=True, capture_output=True, timeout=120, env=ENV)
        codes, findings = self._validate(shallow)
        self.assertIn("GIT-HISTORY", codes, [f.line() for f in findings])

    def test_n_hist_02_committed_teep04_mutation_fails(self):
        root = self._fresh_copy()
        index = root / "docs/teep/04-specifications/00-SPECIFICATION-INDEX.md"
        index.write_text(index.read_text(encoding="utf-8") + "x", encoding="utf-8", newline="\n")
        commit_all(root, "mutate frozen teep04")
        codes, findings = self._validate(root)
        self.assertIn("FROZEN-TEEP04", codes, [f.line() for f in findings])

    def test_n_hist_03_untracked_rc9_file_fails(self):
        root = self._fresh_copy()
        write(root / "docs/planning/units/TP-IMP-0048.md", "untracked intruder\n")
        codes, findings = self._validate(root)
        self.assertIn("FROZEN-RC9-UNTRACKED", codes, [f.line() for f in findings])

    def test_n_hist_04_committed_teep05_plan_mutation_fails(self):
        root = self._fresh_copy()
        unit = root / "docs/planning/teep-05/units/TP-IMP-0048.md"
        unit.write_text(unit.read_text(encoding="utf-8").replace("PLANNED_UNSTARTED", "DONE"),
                        encoding="utf-8", newline="\n")
        commit_all(root, "mutate frozen teep05 plan")
        codes, findings = self._validate(root)
        self.assertIn("FROZEN-TEEP05-PLAN", codes, [f.line() for f in findings])

    def test_n_hist_05_untracked_teep05_data_file_fails(self):
        root = self._fresh_copy()
        write(root / "docs/planning/teep-05/data/extra.json", "{}\n")
        codes, findings = self._validate(root)
        self.assertIn("FROZEN-TEEP05-UNTRACKED", codes, [f.line() for f in findings])

    def test_n_hist_06_missing_node_tooling_fails(self):
        root = self._fresh_copy()
        broken = make_node_modules(self.base / "node_modules-broken", omit="ajv")
        findings, _notes = verifier.validate(root, "require", broken)
        codes = {f.code for f in findings}
        self.assertIn("REPLAY-TOOLING-MISSING", codes, [f.line() for f in findings])


if __name__ == "__main__":
    unittest.main()
