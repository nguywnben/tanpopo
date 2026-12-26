#!/usr/bin/env python3
"""Historical checkpoint reproducibility verifier (Section 3, Layer 1+2).

Fail-closed, stdlib-only, never mutates the repository checkout:

1. Full (non-shallow) git history with ancestry
   032e7d5d -> 784a0c8e -> 6d13799b -> 57b20aaa -> HEAD.
2. Frozen corpora are byte-identical to their accepted anchors on
   HEAD (committed diff), in the working tree, and untracked-free:
   docs/teep + docs/planning/units vs 784a0c8e (DEC-102), and
   docs/planning/teep-05/{00..06,units,data} vs 57b20aaa (DEC-104).
3. Hermetic replay in disposable --shared clones: the UNMODIFIED
   784a0c8e preflight + validate_teep04.py --check-summary-sync
   (isolated PG16 via TANPOPO_TEEP04_PG_ADMIN_DSN, pinned 784a0c8e
   node_modules symlinked per-child so .gitignore stays clean), and
   the UNMODIFIED 57b20aaa validate_teep05.py --format json.

Usage:
  python3 verify_historical_checkpoints.py [--repo-root PATH]
      [--format text|json] [--require-git | --allow-fixture-no-git]
      [--teep04-node-modules DIR]
Exit code 0 iff no findings.
"""
from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path

ANCHOR_032E = "032e7d5d742134833abd0eb85aa262da8ea39d69"
ANCHOR_784A = "784a0c8e6f98ce467b1d809bec3e9aad6a0d2207"
ANCHOR_6D13 = "6d13799b74c9114ccf7dd3fe3fc97cfa1f2acce0"
ANCHOR_57B2 = "57b20aaa57233522eea63be796d2314323629c66"
REQUIRED_NODE_MODULES = [
    "openapi-typescript/bin/cli.js", "js-yaml", "ajv", "ajv-formats",
]
TEEP04_FROZEN_PATHS = ["docs/teep", "docs/planning/units"]
TEEP05_CORE_DOCS = [
    "00-IMPLEMENTATION-PROGRAM-INDEX.md",
    "01-BASELINE-EVOLUTION-AND-RECONCILIATION.md",
    "02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md",
    "03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md",
    "04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md",
    "05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md",
    "06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md",
]
TEEP05_FROZEN_PATHS = (
    [f"docs/planning/teep-05/{d}" for d in TEEP05_CORE_DOCS]
    + ["docs/planning/teep-05/units", "docs/planning/teep-05/data"]
)
REPLAY_TIMEOUT = 1800


@dataclass(frozen=True)
class Finding:
    code: str
    path: str
    message: str

    def line(self) -> str:
        return f"{self.code} {self.path}: {self.message}"


def run_git(root: Path, args: list[str], timeout: int = 120) -> tuple[int, str, str]:
    try:
        proc = subprocess.run(["git", "-C", str(root), *args],
                              capture_output=True, text=True, timeout=timeout)
        return proc.returncode, proc.stdout, proc.stderr
    except (OSError, subprocess.TimeoutExpired) as exc:
        return 1, "", str(exc)


def _object_present(root: Path, sha: str) -> bool:
    rc, _, _ = run_git(root, ["cat-file", "-e", f"{sha}^{{commit}}"])
    return rc == 0


def _head_sha(root: Path) -> str:
    _, out, _ = run_git(root, ["rev-parse", "HEAD"])
    return out.strip()


def check_git_history(root: Path, findings: list[Finding], notes: list[str],
                      git_mode: str) -> bool:
    """Returns True when history is usable for frozen/replay checks."""
    require = git_mode == "require"
    if not (root / ".git").exists():
        if require:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    "not a git checkout; historical verification fails closed "
                                    "(use --allow-fixture-no-git only for synthetic fixtures)"))
        else:
            notes.append("git history checks skipped: not a git checkout (test fixture mode)")
        return False
    _, shallow, _ = run_git(root, ["rev-parse", "--is-shallow-repository"])
    if shallow.strip() == "true":
        if require:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    "shallow repository; full history required "
                                    "(fetch-depth: 0 / git fetch --unshallow)"))
        else:
            notes.append("git history checks skipped: shallow repository (test fixture mode)")
        return False
    anchors = [ANCHOR_032E, ANCHOR_784A, ANCHOR_6D13, ANCHOR_57B2]
    missing = [a for a in anchors if not _object_present(root, a)]
    head = _head_sha(root)
    if missing or not head:
        if require:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    f"missing baseline object(s) {[a[:8] for a in missing]}; "
                                    f"required ancestry 032e7d5d -> 784a0c8e -> 6d13799b -> 57b20aaa -> HEAD"))
        else:
            notes.append("git history checks skipped: baseline object(s) absent (test fixture mode)")
        return False
    chain = anchors + [head]
    for a, b in zip(chain, chain[1:]):
        rc, _, _ = run_git(root, ["merge-base", "--is-ancestor", a, b])
        if rc != 0:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    f"anchor ancestry broken: {a[:8]} is not an ancestor of {b[:8]} "
                                    "(expected 032e7d5d -> 784a0c8e -> 6d13799b -> 57b20aaa -> HEAD)"))
            return False
    return True


def _committed_diff(root: Path, anchor: str, paths: list[str]) -> list[str]:
    _, out, _ = run_git(root, ["diff", "--name-only", anchor, "HEAD", "--", *paths])
    return [ln for ln in out.splitlines() if ln.strip()]


def _untracked(root: Path, paths: list[str]) -> list[str]:
    _, out, _ = run_git(root, ["ls-files", "--others", "--exclude-standard", "--", *paths])
    return [ln for ln in out.splitlines() if ln.strip()]


def _working_tree_dirty(root: Path, paths: list[str]) -> list[str]:
    _, out, _ = run_git(root, ["status", "--porcelain", "--", *paths])
    dirty = []
    for ln in out.splitlines():
        if ln.strip() and not ln.startswith("??"):
            dirty.append(ln[3:] if len(ln) > 3 else ln)
    return dirty


def check_frozen_corpora(root: Path, findings: list[Finding]) -> None:
    changed = _committed_diff(root, ANCHOR_784A, TEEP04_FROZEN_PATHS)
    if changed:
        findings.append(Finding("FROZEN-TEEP04", "docs/teep",
                                f"TEEP-04/RC9 corpus mutated vs {ANCHOR_784A[:8]}: {changed[:5]}"))
    dirty = _working_tree_dirty(root, TEEP04_FROZEN_PATHS)
    if dirty:
        findings.append(Finding("FROZEN-TEEP04", "docs/teep",
                                f"TEEP-04/RC9 corpus dirty in working tree: {dirty[:5]}"))
    for path in _untracked(root, TEEP04_FROZEN_PATHS):
        if path.startswith("docs/planning/units/"):
            findings.append(Finding("FROZEN-RC9-UNTRACKED", path,
                                    "untracked file in frozen RC9 planning units"))
        else:
            findings.append(Finding("FROZEN-TEEP04-UNTRACKED", path,
                                    "untracked file in frozen TEEP-04 corpus"))
    changed = _committed_diff(root, ANCHOR_57B2, TEEP05_FROZEN_PATHS)
    if changed:
        findings.append(Finding("FROZEN-TEEP05-PLAN", "docs/planning/teep-05",
                                f"TEEP-05 planning baseline mutated vs {ANCHOR_57B2[:8]}: {changed[:5]}"))
    dirty = _working_tree_dirty(root, TEEP05_FROZEN_PATHS)
    if dirty:
        findings.append(Finding("FROZEN-TEEP05-PLAN", "docs/planning/teep-05",
                                f"TEEP-05 planning baseline dirty in working tree: {dirty[:5]}"))
    for path in _untracked(root, TEEP05_FROZEN_PATHS):
        findings.append(Finding("FROZEN-TEEP05-UNTRACKED", path,
                                "untracked file in frozen TEEP-05 planning baseline"))


def check_node_tooling(src: Path) -> list[str]:
    return [rel for rel in REQUIRED_NODE_MODULES if not (src / rel).exists()]


def symlink_node_modules(src: Path, dst: Path) -> None:
    """Create a REAL dst directory of per-child symlinks into src, so the
    clone's .gitignore `node_modules/` pattern ignores it cleanly and
    `git status --porcelain` stays empty (design R-2 fix)."""
    dst.mkdir(parents=True, exist_ok=True)
    for child in sorted(src.iterdir()):
        target = dst / child.name
        if target.exists() or target.is_symlink():
            continue
        os.symlink(child.resolve(), target)


def clone_at(root: Path, anchor: str, dest: Path) -> tuple[int, str]:
    rc, _, err = run_git(root, ["clone", "--shared", "--no-checkout", str(root), str(dest)],
                         timeout=600)
    if rc != 0:
        return rc, f"git clone --shared failed: {err.strip()[:300]}"
    rc, _, err = run_git(dest, ["checkout", "--detach", "--quiet", anchor], timeout=600)
    if rc != 0:
        return rc, f"git checkout {anchor[:8]} failed: {err.strip()[:300]}"
    return 0, ""


def _run_script(script: Path, args: list[str], env: dict) -> tuple[int, str, str]:
    try:
        proc = subprocess.run([sys.executable, str(script), *args],
                              capture_output=True, text=True, timeout=REPLAY_TIMEOUT, env=env)
        return proc.returncode, proc.stdout, proc.stderr
    except (OSError, subprocess.TimeoutExpired) as exc:
        return 1, "", str(exc)


def _find_key(payload, key):
    if isinstance(payload, dict):
        if key in payload:
            return payload[key]
        for value in payload.values():
            found = _find_key(value, key)
            if found is not None:
                return found
    elif isinstance(payload, list):
        for value in payload:
            found = _find_key(value, key)
            if found is not None:
                return found
    return None


def _tail(text: str, limit: int = 400) -> str:
    text = (text or "").strip()
    return text[-limit:] if text else "(no output)"


def replay_teep04(root: Path, node_modules_src: Path,
                   findings: list[Finding]) -> None:
    with tempfile.TemporaryDirectory(prefix="tanpopo-hist-t04-") as td:
        clone = Path(td) / "repo"
        rc, err = clone_at(root, ANCHOR_784A, clone)
        if rc != 0:
            findings.append(Finding("REPLAY-TEEP04", "docs/teep/04-specifications/validation",
                                    err))
            return
        symlink_node_modules(node_modules_src, clone / "web/console/node_modules")
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
        preflight = (clone / "docs/teep/04-specifications/validation/"
                     "preflight_teep04_environment.py")
        rc, out, errtxt = _run_script(preflight, [], env)
        if rc != 0:
            findings.append(Finding("REPLAY-TEEP04", str(preflight.relative_to(clone)),
                                    f"unmodified {ANCHOR_784A[:8]} preflight exited {rc}: "
                                    f"{_tail(out + errtxt)}"))
            return
        validator = (clone / "docs/teep/04-specifications/validation/validate_teep04.py")
        rc, out, errtxt = _run_script(validator, ["--check-summary-sync"], env)
        if rc != 0:
            findings.append(Finding("REPLAY-TEEP04", str(validator.relative_to(clone)),
                                    f"unmodified {ANCHOR_784A[:8]} validate_teep04 --check-summary-sync "
                                    f"exited {rc}: {_tail(out + errtxt)}"))
            return
        try:
            payload = json.loads(out)
        except ValueError:
            findings.append(Finding("REPLAY-TEEP04", str(validator.relative_to(clone)),
                                    "validate_teep04 stdout is not a JSON summary"))
            return
        if payload.get("status") != "ALL_AUTOMATED_SPECIFICATION_CHECKS_PASSED":
            findings.append(Finding("REPLAY-TEEP04", str(validator.relative_to(clone)),
                                    f"summary status {payload.get('status')!r} != "
                                    "ALL_AUTOMATED_SPECIFICATION_CHECKS_PASSED"))
        if _find_key(payload, "premature_closures") != 0:
            findings.append(Finding("REPLAY-TEEP04", str(validator.relative_to(clone)),
                                    f"premature_closures {_find_key(payload, 'premature_closures')!r} != 0"))
        if _find_key(payload, "gate_rel_07_status") != "BLOCKED":
            findings.append(Finding("REPLAY-TEEP04", str(validator.relative_to(clone)),
                                    f"gate_rel_07_status {_find_key(payload, 'gate_rel_07_status')!r} != BLOCKED"))


def replay_teep05(root: Path, findings: list[Finding]) -> None:
    with tempfile.TemporaryDirectory(prefix="tanpopo-hist-t05-") as td:
        clone = Path(td) / "repo"
        rc, err = clone_at(root, ANCHOR_57B2, clone)
        if rc != 0:
            findings.append(Finding("REPLAY-TEEP05", "docs/planning/teep-05/validation", err))
            return
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
        validator = clone / "docs/planning/teep-05/validation/validate_teep05.py"
        rc, out, errtxt = _run_script(validator, ["--format", "json"], env)
        if rc != 0:
            findings.append(Finding("REPLAY-TEEP05", str(validator.relative_to(clone)),
                                    f"unmodified {ANCHOR_57B2[:8]} validate_teep05 exited {rc}: "
                                    f"{_tail(out + errtxt)}"))
            return
        try:
            payload = json.loads(out)
        except ValueError:
            findings.append(Finding("REPLAY-TEEP05", str(validator.relative_to(clone)),
                                    "validate_teep05 stdout is not JSON"))
            return
        if payload.get("finding_count") != 0:
            findings.append(Finding("REPLAY-TEEP05", str(validator.relative_to(clone)),
                                    f"finding_count {payload.get('finding_count')!r} != 0 at {ANCHOR_57B2[:8]}"))
        if payload.get("notes") != []:
            findings.append(Finding("REPLAY-TEEP05", str(validator.relative_to(clone)),
                                    f"notes {payload.get('notes')!r} != [] (skipped git checks at {ANCHOR_57B2[:8]})"))


def validate(root: Path, git_mode: str = "require",
             node_modules_src: Path | None = None,
             replay: bool = True) -> tuple[list[Finding], list[str]]:
    findings: list[Finding] = []
    notes: list[str] = []
    root = root.resolve()
    if not check_git_history(root, findings, notes, git_mode):
        findings.sort(key=lambda f: (f.code, f.path, f.message))
        return findings, notes
    check_frozen_corpora(root, findings)
    if replay:
        src = (Path(node_modules_src) if node_modules_src is not None
               else root / "web/console/node_modules")
        missing = check_node_tooling(src)
        if missing:
            findings.append(Finding("REPLAY-TOOLING-MISSING", str(src),
                                    f"required TEEP-04 node tooling missing: {missing} "
                                    "(populate the pinned 784a0c8e node_modules via --teep04-node-modules)"))
        else:
            replay_teep04(root, src, findings)
        replay_teep05(root, findings)
    findings.sort(key=lambda f: (f.code, f.path, f.message))
    return findings, notes


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Verify historical TEEP-04/TEEP-05 checkpoints reproduce from frozen anchors (fail-closed).")
    parser.add_argument("--repo-root", default=None,
                        help="repository root (default: derived from this script's location)")
    parser.add_argument("--format", choices=("text", "json"), default="text")
    parser.add_argument("--teep04-node-modules", default=None,
                        help="directory holding the pinned 784a0c8e web/console/node_modules "
                             "(default: <repo-root>/web/console/node_modules)")
    git_group = parser.add_mutually_exclusive_group()
    git_group.add_argument("--require-git", action="store_true",
                           help="fail closed on missing/shallow git history or baseline objects (CI; default)")
    git_group.add_argument("--allow-fixture-no-git", action="store_true",
                           help="synthetic unit-test fixtures only: degrade git checks to notes")
    args = parser.parse_args(argv)
    git_mode = "allow_fixture" if args.allow_fixture_no_git else "require"
    root = Path(args.repo_root) if args.repo_root else Path(__file__).resolve().parents[2]
    node_modules = Path(args.teep04_node_modules) if args.teep04_node_modules else None
    findings, notes = validate(root, git_mode, node_modules)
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
        print(f"verify_historical_checkpoints: {len(findings)} finding(s)")
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main())
