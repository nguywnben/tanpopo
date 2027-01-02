#!/usr/bin/env python3
"""TEEP-05 planning validator (Stage 4, PAND-72).

Stdlib-only and fail-closed. Oracles are the frozen TEEP-03/04 registers in
the repository plus docs 03/05 of this package; see
04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md section 6 for the contract.

Usage:
  python3 validate_teep05.py [--repo-root PATH] [--format text|json]
                             [--require-git | --allow-fixture-no-git]
Git enforcement is fail-closed by default (CFH-4): use --require-git in
CI, or --allow-fixture-no-git only for synthetic unit-test fixtures.
Exit code 0 iff no findings.
"""
from __future__ import annotations

import argparse
import csv
import json
import re
import subprocess
import sys
from collections import Counter, defaultdict, deque
from dataclasses import dataclass
from pathlib import Path

UNIT_FIRST, UNIT_LAST = 48, 114
RC9_EXTERNAL = "TP-IMP-0046"
ARCHIVED_OBLIGATION = "RR-T04-REV-01"
BASELINE_SHA = "784a0c8e6f98ce467b1d809bec3e9aad6a0d2207"
IDENTITY_RANGE_START = "032e7d5d742134833abd0eb85aa262da8ea39d69"
# CFH-4 fail-closed git anchors (Section 3 lifecycle transition).
ANCHOR_784A = BASELINE_SHA
ANCHOR_6D13 = "6d13799b74c9114ccf7dd3fe3fc97cfa1f2acce0"
ANCHOR_57B2 = "57b20aaa57233522eea63be796d2314323629c66"
GIT_HISTORY_ANCHORS = [IDENTITY_RANGE_START, ANCHOR_784A, ANCHOR_6D13, ANCHOR_57B2]
WAVE_EXIT_GATES = {
    "W0": "TP-IMP-0058", "W1": "TP-IMP-0074", "W2": "TP-IMP-0084",
    "W3": "TP-IMP-0094", "W4": "TP-IMP-0101", "W5": "TP-IMP-0107",
    "W5B": "TP-IMP-0110", "W6": "TP-IMP-0114",
}
EXPECTED_DATA_FILES = {
    "work-units-registry.json", "work-units-registry.csv",
    "wave-dependency-dag.json", "wave-dependency-dag.csv",
    "bidirectional-traceability.json", "bidirectional-traceability.csv",
    "assurance-obligation-closure-plan.json",
    "assurance-obligation-closure-plan.csv", "validation-summary.json",
}
EXTERNAL_EDGE_NOTE = "sole edge leaving the program; frozen RC9 DONE baseline"
EVIDENCE_REQUIRED_LIVE = ("live execution evidence at the mapped unit(s) in the "
                          "post-TEEP-05 implementation program, recorded at "
                          "execution time; planning/mapping alone changes nothing")
EVIDENCE_REQUIRED_ARCHIVED = ("none — archived historical record; preserved "
                              "verbatim, owned by no TEEP-05 unit")
DEC100_NAME = "Nguyễn Công Ben"
DEC100_EMAIL = "nben940665@gmail.com"
EXPECTED_OWNER_COUNTS = {
    "Software Engineer": 47,
    "Frontend Engineer": 5,
    "QA & Debugger": 9,
    "Platform & Release": 6,
}
EXPECTED_CRITICAL_PATH_LEN = 41
CORE_DOCS = [
    "00-IMPLEMENTATION-PROGRAM-INDEX.md",
    "01-BASELINE-EVOLUTION-AND-RECONCILIATION.md",
    "02-WAVE-EXECUTION-AND-MIGRATION-PLAN.md",
    "03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md",
    "04-VERIFICATION-ASSURANCE-AND-RELEASE-STRATEGY.md",
    "05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md",
    "06-OPERATIONS-CI-AND-RELEASE-READINESS-PLAN.md",
]
WAVE_RANGES = [
    ("W0", 48, 58), ("W1", 59, 74), ("W2", 75, 84), ("W3", 85, 94),
    ("W4", 95, 101), ("W5", 102, 107), ("W5B", 108, 110), ("W6", 111, 114),
]
LIST_KEYS = [
    "secondary_roles", "dependencies", "features", "domains", "br_ids",
    "brule_ids", "ac_ids", "lifecycle_ids", "adr_ids",
    "strategic_decision_ids", "arch_ids", "nfr_ids", "inn_ids",
    "direct_sql_tables", "migration_steps", "ctv_ids", "error_codes",
    "obligations", "target_paths",
]
REQUIRED_KEYS = ["unit_id", "wave", "title", "status", "owner_role", "size",
                 "review_tier", "production_runtime_verified"] + LIST_KEYS
SIZES = {"S", "M", "L"}
REVIEW_TIERS = {"STANDARD_REVIEW", "REQUIRES_STRONG_REVIEW",
                "MANDATORY_FOUNDER_GATE"}
SECTION_KEYWORDS = {1: "Objective", 2: "Normative", 3: "Repository Delta",
                    4: "Data", 5: "Security", 6: "Verification",
                    7: "Assurance", 8: "Entry"}
UI_PREFIXES = ("web/console/src/pages/", "web/console/src/shell/",
               "web/console/src/ui/primitives/",
               "web/console/src/ui/patterns/",
               "web/console/src/ui/declarative/",
               "web/console/src/declarative/")
I18N_PATH = "web/console/src/i18n/"
DIST_PATH = "internal/webui/dist/"
LOCK_UNIT = "TP-IMP-0108"
CERTIFYING_UNIT = "TP-IMP-0111"

TEEP05 = Path("docs/planning/teep-05")
TRACE_REL = "docs/teep/04-specifications/data/specification-traceability-matrix.json"
ERRORS_REL = "docs/teep/04-specifications/data/canonical-error-catalog.json"
CTV_REL = "docs/teep/04-specifications/data/conformance-test-vectors.json"
LEDGER_REL = "docs/teep/04-specifications/data/residual-risks-and-assurance-ledger.json"
MILESTONE_REL = "docs/teep/03-architecture/data/milestone-dependency-architecture.json"


@dataclass(frozen=True)
class Finding:
    code: str
    path: str
    message: str

    def line(self) -> str:
        return f"{self.code} {self.path}: {self.message}"


def wave_of_unit_number(n: int) -> str | None:
    for wave, lo, hi in WAVE_RANGES:
        if lo <= n <= hi:
            return wave
    return None


def parse_frontmatter(text: str, findings: list[Finding] | None = None,
                      rel: str = "") -> dict | None:
    """Parse the restricted frontmatter dialect used by Stages 2-4 units.

    CFH-2: duplicate top-level keys and malformed indented lines are
    rejected with explicit FRONTMATTER findings (when `findings` is
    given) instead of being silently overwritten or dropped. Indentation
    is permitted only for "  - " list items under an active list key.
    Without a findings list, any such defect makes the block unparseable.
    """
    if not text.startswith("---\n"):
        return None
    end = text.find("\n---", 4)
    if end < 0:
        return None
    data: dict = {}
    seen_keys: set[str] = set()
    current_key: str | None = None
    for raw in text[4:end].splitlines():
        if re.match(r"^[A-Za-z_]+:", raw):
            key, _, value = raw.partition(":")
            key, value = key.strip(), value.strip()
            current_key = None
            if key in seen_keys:
                if findings is not None:
                    findings.append(Finding(
                        "FRONTMATTER", rel,
                        f"duplicate frontmatter key: {key}"))
                    continue
                return None
            seen_keys.add(key)
            if value == "":
                data[key] = []
                current_key = key
            elif value == "[]":
                data[key] = []
            elif value == "true":
                data[key] = True
            elif value == "false":
                data[key] = False
            elif value.startswith("[") and value.endswith("]"):
                inner = value[1:-1].strip()
                if not inner:
                    data[key] = []
                else:
                    data[key] = [parse_scalar(tok) for tok in split_inline(inner)]
            else:
                data[key] = parse_scalar(value)
        elif raw.strip().startswith("- ") and current_key is not None:
            data[current_key].append(parse_scalar(raw.strip()[2:].strip()))
        elif raw.strip() == "":
            continue
        elif raw.startswith(" ") or raw.startswith("\t"):
            if findings is not None:
                findings.append(Finding(
                    "FRONTMATTER", rel,
                    f"malformed indented frontmatter line: {raw.strip()!r}"))
                continue
            return None
        else:
            if findings is not None:
                findings.append(Finding(
                    "FRONTMATTER", rel,
                    f"malformed frontmatter line: {raw.strip()!r}"))
            return None
    return data


def split_inline(inner: str) -> list[str]:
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


def parse_scalar(token: str):
    token = token.strip()
    if len(token) >= 2 and token[0] == '"' and token[-1] == '"':
        return token[1:-1].replace('\\"', '"').replace("\\\\", "\\")
    return token


def load_json(root: Path, rel: str, findings: list[Finding]):
    p = root / rel
    if not p.is_file():
        findings.append(Finding("COVERAGE", rel, "frozen oracle register missing"))
        return None
    try:
        return json.loads(p.read_text(encoding="utf-8"))
    except (ValueError, UnicodeDecodeError) as exc:
        findings.append(Finding("COVERAGE", rel, f"frozen oracle register unreadable: {exc}"))
        return None


def load_frozen(root: Path, findings: list[Finding]) -> dict:
    frozen: dict = {"waves": {}, "cross_wave": set()}
    trace = load_json(root, TRACE_REL, findings)
    if trace:
        feats = trace.get("features", [])
        frozen["features"] = {r["feature_id"] for r in feats}
        frozen["domains"] = {r["domain_id"] for r in feats}
        for key in ("br_ids", "brule_ids", "ac_ids", "lifecycle_ids", "adr_ids",
                    "strategic_decision_ids", "arch_ids", "nfr_ids", "inn_ids"):
            s: set = set()
            for r in feats:
                s.update(r.get(key, []))
            frozen[key] = s
        tables: set = set()
        for r in feats:
            tables.update(r.get("sql_tables", []))
        frozen["direct_sql_tables"] = tables
        header_counts = {
            "features": trace.get("feature_count"),
            "domains": trace.get("domain_count"),
            "br_ids": trace.get("br_count"),
            "brule_ids": trace.get("brule_count"),
            "ac_ids": trace.get("ac_count"),
            "lifecycle_ids": trace.get("lifecycle_count"),
            "adr_ids": trace.get("adr_count"),
            "strategic_decision_ids": trace.get("strategic_decision_count"),
            "arch_ids": trace.get("arch_count"),
            "nfr_ids": trace.get("nfr_count"),
            "inn_ids": trace.get("inn_count"),
            "direct_sql_tables": trace.get("canonical_sql_table_count"),
        }
        for key, expected_count in header_counts.items():
            if expected_count is not None and len(frozen.get(key, set())) != expected_count:
                findings.append(Finding(
                    "COVERAGE", TRACE_REL,
                    f"oracle self-inconsistent: {key} union has {len(frozen.get(key, set()))} IDs, header says {expected_count}"))
    errors = load_json(root, ERRORS_REL, findings)
    if errors:
        frozen["error_codes"] = {e["error_code"] for e in errors.get("errors", [])}
    ctv = load_json(root, CTV_REL, findings)
    if ctv:
        frozen["ctv_ids"] = {v["vector_id"] for v in ctv.get("vectors", [])}
    ledger = load_json(root, LEDGER_REL, findings)
    if ledger:
        ids = {i["id"] for i in ledger.get("items", [])}
        frozen["obligations"] = ids - {ARCHIVED_OBLIGATION}
        archived = [i for i in ledger.get("items", []) if i["id"] == ARCHIVED_OBLIGATION]
        if len(archived) != 1 or archived[0].get("status") != "CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE":
            findings.append(Finding(
                "COVERAGE", LEDGER_REL,
                "oracle self-inconsistent: archived RR-T04-REV-01 missing or not CLOSED_BY_DEC_102_FORMAL_ACCEPTANCE"))
    milestone = load_json(root, MILESTONE_REL, findings)
    if milestone:
        for w in milestone.get("waves", []):
            frozen["waves"][w["wave_id"]] = {
                "depends_on": list(w.get("depends_on", [])),
                "feature_ids": set(w.get("feature_ids", [])),
                "title": w.get("title"),
            }
            for dep_wave in w.get("depends_on", []):
                frozen["cross_wave"].add((dep_wave, w["wave_id"]))
    return frozen


CLASS_TO_KEY = [
    ("features", "features"), ("domains", "domains"), ("br_ids", "br_ids"),
    ("brule_ids", "brule_ids"), ("ac_ids", "ac_ids"),
    ("lifecycle_ids", "lifecycle_ids"), ("adr_ids", "adr_ids"),
    ("strategic_decision_ids", "strategic_decision_ids"),
    ("arch_ids", "arch_ids"), ("nfr_ids", "nfr_ids"), ("inn_ids", "inn_ids"),
    ("direct_sql_tables", "direct_sql_tables"),
    ("error_codes", "error_codes"), ("ctv_ids", "ctv_ids"),
    ("obligations", "obligations"),
]


def sample(ids: set, limit: int = 5) -> str:
    ordered = sorted(ids)
    text = ", ".join(ordered[:limit])
    return text + (f" (+{len(ordered) - limit} more)" if len(ordered) > limit else "")


def unit_number(unit_id: str) -> int | None:
    m = re.fullmatch(r"TP-IMP-(\d{4})", unit_id or "")
    return int(m.group(1)) if m else None


def check_unit_set(root: Path, findings: list[Finding]) -> dict[str, dict]:
    units_dir = root / TEEP05 / "units"
    expected = {f"TP-IMP-{n:04d}" for n in range(UNIT_FIRST, UNIT_LAST + 1)}
    present_files: dict[str, Path] = {}
    if units_dir.is_dir():
        for p in sorted(units_dir.glob("TP-IMP-*.md")):
            present_files[p.stem] = p
    for uid in sorted(expected - set(present_files)):
        findings.append(Finding("UNIT-SET", str((TEEP05 / "units" / f"{uid}.md").as_posix()),
                                "required TEEP-05 unit spec missing (contiguous TP-IMP-0048..0114)"))
    for uid in sorted(set(present_files) - expected):
        findings.append(Finding("UNIT-SET", str(present_files[uid].relative_to(root).as_posix()),
                                "unit spec outside contiguous TP-IMP-0048..0114 range"))
    for doc in CORE_DOCS:
        if not (root / TEEP05 / doc).is_file():
            findings.append(Finding("UNIT-SET", str((TEEP05 / doc).as_posix()),
                                    "required TEEP-05 core doc missing"))
    units: dict[str, dict] = {}
    for uid, path in sorted(present_files.items()):
        rel = path.relative_to(root).as_posix()
        try:
            text = path.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError) as exc:
            findings.append(Finding("FRONTMATTER", rel, f"unit unreadable: {exc}"))
            continue
        fm = parse_frontmatter(text, findings, rel)
        if fm is None:
            findings.append(Finding("FRONTMATTER", rel, "YAML frontmatter block missing or unparseable"))
            continue
        units[uid] = fm
        if fm.get("unit_id") != uid:
            findings.append(Finding("FRONTMATTER", rel,
                                    f"frontmatter unit_id {fm.get('unit_id')!r} != filename {uid!r}"))
        for key in REQUIRED_KEYS:
            if key not in fm:
                findings.append(Finding("FRONTMATTER", rel, f"required frontmatter key missing: {key}"))
        for key in LIST_KEYS:
            if key in fm and (not isinstance(fm[key], list)
                              or not all(isinstance(v, str) for v in fm[key])):
                findings.append(Finding("FRONTMATTER", rel, f"frontmatter {key} must be a list of strings"))
        if fm.get("status") != "PLANNED_UNSTARTED":
            findings.append(Finding("FRONTMATTER", rel,
                                    f"status must be PLANNED_UNSTARTED, found {fm.get('status')!r}"))
        if fm.get("production_runtime_verified") is not False:
            findings.append(Finding("FRONTMATTER", rel,
                                    "production_runtime_verified must be false at planning exit"))
        if fm.get("size") not in SIZES:
            findings.append(Finding("FRONTMATTER", rel, f"size {fm.get('size')!r} not in closed enum S/M/L"))
        if fm.get("review_tier") not in REVIEW_TIERS:
            findings.append(Finding("FRONTMATTER", rel,
                                    f"review_tier {fm.get('review_tier')!r} not in closed enum"))
        n = unit_number(uid)
        expected_wave = wave_of_unit_number(n) if n is not None else None
        if expected_wave is not None and fm.get("wave") != expected_wave:
            findings.append(Finding("WAVE", rel,
                                    f"wave {fm.get('wave')!r} != range wave {expected_wave!r} for {uid}"))
    return units


def check_dag(units: dict[str, dict], frozen: dict, findings: list[Finding]) -> None:
    waves = {uid: fm.get("wave") for uid, fm in units.items()}
    for uid, fm in sorted(units.items()):
        rel = f"docs/planning/teep-05/units/{uid}.md"
        deps = fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []
        if len(deps) != len(set(deps)):
            findings.append(Finding("DAG-MONOTONIC", rel, "duplicate dependencies"))
        own = unit_number(uid)
        for dep in deps:
            dn = unit_number(dep)
            if dep == RC9_EXTERNAL:
                if uid != "TP-IMP-0048":
                    findings.append(Finding("DAG-MONOTONIC", rel,
                                            f"external RC9 dependency {dep} allowed only from TP-IMP-0048"))
            elif dep not in units and dn is None:
                findings.append(Finding("DAG-MONOTONIC", rel, f"unknown dependency {dep}"))
            elif dep not in units:
                findings.append(Finding("DAG-MONOTONIC", rel,
                                        f"dependency {dep} has no unit spec (missing or out of range)"))
            if dn is not None and own is not None and dn >= own:
                findings.append(Finding("DAG-MONOTONIC", rel,
                                        f"non-monotonic dependency {dep} for {uid} (dep must be < unit)"))
    # Kahn acyclicity over present in-program edges.
    indeg = {uid: 0 for uid in units}
    adj: dict[str, list[str]] = defaultdict(list)
    for uid, fm in units.items():
        for dep in fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []:
            if dep in units:
                adj[dep].append(uid)
                indeg[uid] += 1
    queue = deque(sorted(u for u, d in indeg.items() if d == 0))
    seen = 0
    while queue:
        node = queue.popleft()
        seen += 1
        for nxt in adj.get(node, []):
            indeg[nxt] -= 1
            if indeg[nxt] == 0:
                queue.append(nxt)
    if seen != len(units):
        findings.append(Finding("DAG-CYCLE", "docs/planning/teep-05/units",
                                f"dependency cycle: Kahn visited {seen} of {len(units)} present units"))
    if "cross_wave" in frozen and frozen["cross_wave"]:
        derived = set()
        for uid, fm in units.items():
            for dep in fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []:
                if dep in units and waves.get(dep) != waves.get(uid):
                    derived.add((waves.get(dep), waves.get(uid)))
        if derived != frozen["cross_wave"]:
            findings.append(Finding(
                "DAG-CROSSWAVE", "docs/planning/teep-05/units",
                f"cross-wave edges differ from TEEP-03 milestone DAG: "
                f"missing {sorted(frozen['cross_wave'] - derived)}, extra {sorted(derived - frozen['cross_wave'])}"))


def check_coverage(units: dict[str, dict], frozen: dict, findings: list[Finding]) -> None:
    unions: dict[str, set] = {key: set() for _, key in CLASS_TO_KEY}
    owners: dict[str, Counter] = {key: Counter() for _, key in CLASS_TO_KEY}
    for uid, fm in sorted(units.items()):
        for _, key in CLASS_TO_KEY:
            values = fm.get(key, [])
            if not isinstance(values, list):
                continue
            unions[key].update(values)
            owners[key].update(values)
    for label, key in CLASS_TO_KEY:
        expected = frozen.get(key)
        if expected is None:
            continue
        got = unions[key]
        if got - expected:
            findings.append(Finding("COVERAGE", "docs/planning/teep-05/units",
                                    f"{label}: {len(got - expected)} unknown ID(s) outside frozen register: {sample(got - expected)}"))
        if expected - got:
            findings.append(Finding("COVERAGE", "docs/planning/teep-05/units",
                                    f"{label}: {len(expected - got)} frozen ID(s) uncovered: {sample(expected - got)}"))
    for key in ("features", "br_ids", "ac_ids", "error_codes"):
        dup = {i for i, c in owners[key].items() if c > 1}
        if dup:
            findings.append(Finding("DISJOINT", "docs/planning/teep-05/units",
                                    f"{key}: {len(dup)} ID(s) owned by multiple units: {sample(dup)}"))
    # CTV: disjoint implementing ownership in W0..W5, full certifying set in TP-IMP-0111 only.
    impl_owners = Counter()
    for uid, fm in units.items():
        wave = fm.get("wave")
        ctvs = fm.get("ctv_ids", []) if isinstance(fm.get("ctv_ids"), list) else []
        if wave in ("W0", "W1", "W2", "W3", "W4", "W5"):
            impl_owners.update(ctvs)
        elif uid != CERTIFYING_UNIT and ctvs:
            findings.append(Finding("CTV-CERT", f"docs/planning/teep-05/units/{uid}.md",
                                    f"{uid} owns CTV IDs outside W0..W5 implementing set and {CERTIFYING_UNIT} certifying set"))
    dup_ctv = {i for i, c in impl_owners.items() if c > 1}
    if dup_ctv:
        findings.append(Finding("DISJOINT", "docs/planning/teep-05/units",
                                f"ctv_ids implementing ownership duplicated: {sample(dup_ctv)}"))
    if frozen.get("ctv_ids") is not None:
        cert = units.get(CERTIFYING_UNIT, {}).get("ctv_ids")
        if CERTIFYING_UNIT in units and set(cert or []) != frozen["ctv_ids"]:
            findings.append(Finding("CTV-CERT", f"docs/planning/teep-05/units/{CERTIFYING_UNIT}.md",
                                    "certifying unit must own the full frozen CTV set for live certification"))
    for uid, fm in sorted(units.items()):
        rel = f"docs/planning/teep-05/units/{uid}.md"
        feats = fm.get("features", []) if isinstance(fm.get("features"), list) else []
        acs = fm.get("ac_ids", []) if isinstance(fm.get("ac_ids"), list) else []
        if len(feats) > 5:
            findings.append(Finding("CAPS", rel, f"{len(feats)} features exceeds cap of 5 per unit"))
        if len(acs) > 16:
            findings.append(Finding("CAPS", rel, f"{len(acs)} ACs exceeds cap of 16 per unit"))
        wave_feats = frozen.get("waves", {}).get(fm.get("wave"), {}).get("feature_ids")
        if wave_feats is not None:
            wrong = set(feats) - wave_feats
            if wrong:
                findings.append(Finding("FEAT-WAVE", rel,
                                        f"features not in wave {fm.get('wave')} milestone set: {sample(wrong)}"))


def section_text(text: str, start: str, end: str | None) -> str:
    i = text.find(start)
    if i < 0:
        return ""
    j = text.find(end, i + len(start)) if end else -1
    return text[i:] if j < 0 else text[i:j]


def parse_doc03(root: Path, findings: list[Finding]) -> tuple[dict, list]:
    p = root / TEEP05 / "03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md"
    rows: dict[str, dict] = {}
    chain: list[str] = []
    if not p.is_file():
        findings.append(Finding("DOC03-ADJACENCY", str((TEEP05 / p.name).as_posix()),
                                "doc 03 missing; adjacency cannot be verified"))
        return rows, chain
    text = p.read_text(encoding="utf-8")
    sec3 = section_text(text, "## 3.", "## 4.")
    for line in sec3.splitlines():
        if not line.startswith("|"):
            continue
        cells = [c.strip() for c in line.strip().strip("|").split("|")]
        if len(cells) < 4:
            continue
        m = re.search(r"TP-IMP-\d{4}", cells[0])
        if not m or cells[1].strip("` ") not in {w for w, _, _ in WAVE_RANGES}:
            continue
        rows[m.group(0)] = {
            "wave": cells[1].strip("` "),
            "owner": cells[2].strip("` "),
            "deps": re.findall(r"TP-IMP-\d{4}", cells[3]),
        }
    sec4 = section_text(text, "## 4.", "## 5.")
    for line in sec4.splitlines():
        if " -> " in line and "TP-IMP-" in line:
            chain = re.findall(r"TP-IMP-\d{4}", line)
            break
    return rows, chain


def check_doc03(root: Path, units: dict[str, dict], findings: list[Finding]) -> None:
    rows, chain = parse_doc03(root, findings)
    doc_rel = "docs/planning/teep-05/03-DEPENDENCY-GRAPH-AND-CRITICAL-PATH.md"
    expected_ids = {f"TP-IMP-{n:04d}" for n in range(UNIT_FIRST, UNIT_LAST + 1)}
    if expected_ids - set(rows):
        findings.append(Finding("DOC03-ADJACENCY", doc_rel,
                                f"doc 03 section 3 missing rows for: {sample(expected_ids - set(rows))}"))
    if set(rows) - expected_ids:
        findings.append(Finding("DOC03-ADJACENCY", doc_rel,
                                f"doc 03 section 3 rows outside program range: {sample(set(rows) - expected_ids)}"))
    owner_counts = Counter(r["owner"] for r in rows.values())
    if rows and dict(owner_counts) != EXPECTED_OWNER_COUNTS:
        findings.append(Finding("DOC03-ADJACENCY", doc_rel,
                                f"doc 03 owner counts {dict(owner_counts)} != blueprint distribution {EXPECTED_OWNER_COUNTS}"))
    for uid, row in sorted(rows.items()):
        fm = units.get(uid)
        if fm is None:
            continue
        rel = f"docs/planning/teep-05/units/{uid}.md"
        if fm.get("wave") != row["wave"]:
            findings.append(Finding("DOC03-ADJACENCY", rel,
                                    f"wave {fm.get('wave')!r} != doc 03 row wave {row['wave']!r}"))
        if fm.get("owner_role") != row["owner"]:
            findings.append(Finding("DOC03-ADJACENCY", rel,
                                    f"owner {fm.get('owner_role')!r} != doc 03 row owner {row['owner']!r}"))
        fm_deps = fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []
        if sorted(fm_deps) != sorted(row["deps"]):
            findings.append(Finding("DOC03-ADJACENCY", rel,
                                    f"dependencies {sorted(fm_deps)} != doc 03 adjacency {sorted(row['deps'])}"))
    # Critical path: documented chain valid + length is the DAG longest path.
    if chain:
        deps_of = {uid: (fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else [])
                   for uid, fm in units.items()}
        for a, b in zip(chain, chain[1:]):
            if a not in deps_of.get(b, []):
                findings.append(Finding("CRITICAL-PATH", doc_rel,
                                        f"documented critical-path edge {a} -> {b} is not a frontmatter dependency"))
                break
        if len(chain) != EXPECTED_CRITICAL_PATH_LEN:
            findings.append(Finding("CRITICAL-PATH", doc_rel,
                                    f"documented chain has {len(chain)} units, expected {EXPECTED_CRITICAL_PATH_LEN}"))
        dist: dict[str, int] = {}
        for uid in sorted(units, key=lambda u: unit_number(u) or 0):
            best = 1
            for dep in deps_of.get(uid, []):
                if dep in dist:
                    best = max(best, dist[dep] + 1)
            dist[uid] = best
        longest = max(dist.values(), default=0)
        if units and longest != EXPECTED_CRITICAL_PATH_LEN:
            findings.append(Finding("CRITICAL-PATH", doc_rel,
                                    f"computed longest dependency path is {longest} units, expected {EXPECTED_CRITICAL_PATH_LEN}"))
    else:
        findings.append(Finding("CRITICAL-PATH", doc_rel, "doc 03 section 4 critical-path chain not found"))


def check_text_rules(root: Path, units: dict[str, dict], findings: list[Finding]) -> None:
    teep05 = root / TEEP05
    md_files = sorted(teep05.glob("*.md")) + sorted((teep05 / "units").glob("*.md"))
    texts: dict[str, str] = {}
    for p in md_files:
        rel = p.relative_to(root).as_posix()
        try:
            texts[rel] = p.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError) as exc:
            findings.append(Finding("LINKS", rel, f"markdown unreadable: {exc}"))
    core_rels = {f"docs/planning/teep-05/{d}" for d in CORE_DOCS}
    for rel, text in sorted(texts.items()):
        if "visual_identity_locked: true" in text and not rel.endswith(f"units/{LOCK_UNIT}.md"):
            findings.append(Finding("LOCKS", rel,
                                    "visual identity asserted locked outside the TP-IMP-0108 Founder lock record"))
        if "production_runtime_verified: true" in text:
            findings.append(Finding("LOCKS", rel,
                                    "runtime-verified claim found; planning exit keeps every count unverified"))
        if re.search(r"GATE-REL-07:(?!\s*BLOCKED)", text):
            findings.append(Finding("LOCKS", rel, "GATE-REL-07 asserted with a value other than BLOCKED"))
        if re.search(r"\bUNBLOCKED\b", text):
            findings.append(Finding("LOCKS", rel, "GATE-REL-07 described as UNBLOCKED"))
        needs_locks = rel in core_rels or "/units/" in rel
        if needs_locks and "visual_identity_locked: false" not in text:
            findings.append(Finding("LOCKS", rel, "visual_identity_locked: false assertion missing"))
        if needs_locks and not any("GATE-REL-07" in ln and "BLOCKED" in ln for ln in text.splitlines()):
            findings.append(Finding("LOCKS", rel, "GATE-REL-07 BLOCKED assertion missing"))
    for uid, fm in sorted(units.items()):
        rel = f"docs/planning/teep-05/units/{uid}.md"
        text = texts.get(rel)
        if text is None:
            continue
        headings = {}
        for m in re.finditer(r"^## (\d)\.\s+(.+)$", text, re.M):
            headings[int(m.group(1))] = m.group(2)
        for num, keyword in SECTION_KEYWORDS.items():
            if keyword not in headings.get(num, ""):
                findings.append(Finding("STRUCTURE", rel,
                                        f"section {num} heading containing {keyword!r} missing"))
                break
        targets = fm.get("target_paths", []) if isinstance(fm.get("target_paths"), list) else []
        if any(t.startswith(UI_PREFIXES) for t in targets):
            missing = [p for p in (I18N_PATH, DIST_PATH) if p not in targets]
            if missing:
                findings.append(Finding("UI-OWNERSHIP", rel,
                                        f"production-UI unit does not own required path(s): {missing}"))
        sec7 = section_text(text, "## 7.", "## 8.")
        for m in re.finditer(r"^\|\s+`([^`]+)`\s+\|\s+(.+?)\s+\|\s*$", sec7, re.M):
            ob_id, cell = m.group(1), m.group(2)
            if ob_id != ARCHIVED_OBLIGATION and re.search(r"\bclosed\b", cell, re.IGNORECASE):
                findings.append(Finding("CLOSURE-CLAIMS", rel,
                                        f"section 7 row for {ob_id} asserts a closed status"))
    # Enrichment: doc 05 section 7 unit list must carry the Stage 3 marker.
    doc05 = texts.get("docs/planning/teep-05/05-FRONTEND-TDS-AND-WAVE-W5B-PLAN.md")
    if doc05 is not None:
        sec7 = section_text(doc05, "## 7.", "## 8.")
        row_ids = re.findall(r"^\|\s+\[`(TP-IMP-\d{4})`\]", sec7, re.M)
        for uid in sorted(set(row_ids)):
            body = texts.get(f"docs/planning/teep-05/units/{uid}.md")
            if body is not None and "Stage 3 UI enrichment" not in body:
                findings.append(Finding("ENRICHMENT", f"docs/planning/teep-05/units/{uid}.md",
                                        "doc 05 section 7 lists this unit but its Stage 3 UI enrichment block is missing"))
    # LF endings.
    lf_targets = list(teep05.rglob("*.md")) + list((teep05 / "validation").glob("*.py"))
    for p in sorted(lf_targets):
        if "__pycache__" in p.parts:
            continue
        try:
            raw = p.read_bytes()
        except OSError:
            continue
        if b"\r" in raw:
            findings.append(Finding("LF", p.relative_to(root).as_posix(),
                                    "non-LF (CR) line ending found; LF-only required"))
    # Relative links.
    link_re = re.compile(r"\[[^\]]*\]\(([^)]+)\)")
    for rel, text in sorted(texts.items()):
        base = (root / rel).parent
        for m in link_re.finditer(text):
            target = m.group(1).strip().split("#")[0]
            if not target or target.startswith(("http://", "https://", "mailto:")):
                continue
            if not (base / target).exists():
                findings.append(Finding("LINKS", rel, f"broken relative link: {target}"))


def check_frozen_corpus(root: Path, findings: list[Finding]) -> None:
    rc9_dir = root / "docs/planning/units"
    expected_rc9 = {f"TP-IMP-{n:04d}.md" for n in range(1, 48)}
    actual_rc9 = {p.name for p in rc9_dir.glob("TP-IMP-*.md")} if rc9_dir.is_dir() else set()
    if actual_rc9 != expected_rc9:
        findings.append(Finding("FROZEN-CORPUS", "docs/planning/units",
                                f"RC9 unit set drift: missing {sorted(expected_rc9 - actual_rc9)}, extra {sorted(actual_rc9 - expected_rc9)}"))
    teep_dir = root / "docs/teep"
    count = sum(1 for _ in teep_dir.rglob("*.md")) if teep_dir.is_dir() else 0
    if count != 140:
        findings.append(Finding("FROZEN-CORPUS", "docs/teep",
                                f"frozen TEEP-01..04 markdown count is {count}, expected exactly 140"))


REGISTRY_FIELDS = [
    "unit_id", "wave", "title", "status", "owner_role", "secondary_roles",
    "size", "review_tier", "dependencies", "features", "domains", "br_ids",
    "brule_ids", "ac_ids", "lifecycle_ids", "adr_ids",
    "strategic_decision_ids", "arch_ids", "nfr_ids", "inn_ids",
    "direct_sql_tables", "migration_steps", "ctv_ids", "error_codes",
    "obligations", "target_paths", "production_runtime_verified",
]
DAG_CSV_HEADER = ["from_unit", "to_unit", "from_wave", "to_wave", "cross_wave"]
TRACE_CSV_HEADER = ["class", "id", "unit_id", "role"]
ASSURANCE_CSV_HEADER = ["obligation_id", "category", "preserved_status",
                        "historical_archive_preserved", "mapped_units"]


def _csv_cell(value) -> str:
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, list):
        return ";".join(str(v) for v in value)
    return "" if value is None else str(value)


def _expected_registry_entry(uid: str, fm: dict) -> dict:
    entry = {}
    for field in REGISTRY_FIELDS:
        if field == "unit_id":
            entry[field] = uid
        elif field in LIST_KEYS:
            v = fm.get(field, [])
            entry[field] = v if isinstance(v, list) else []
        else:
            entry[field] = fm.get(field)
    return entry


def _expected_dag(units: dict[str, dict], frozen: dict):
    waves = []
    for wave, lo, hi in WAVE_RANGES:
        info = frozen.get("waves", {}).get(wave, {})
        unit_ids = sorted(u for u, fm in units.items() if fm.get("wave") == wave)
        waves.append({
            "wave_id": wave,
            "title": info.get("title"),
            "depends_on": list(info.get("depends_on", [])),
            "unit_ids": unit_ids,
            "unit_count": len(unit_ids),
            "feature_count": len(info.get("feature_ids", set())),
            "exit_gate_unit": WAVE_EXIT_GATES[wave],
        })
    edges, external = [], []
    for uid in sorted(units):
        fm = units[uid]
        deps = fm.get("dependencies", []) if isinstance(fm.get("dependencies"), list) else []
        for dep in deps:
            if dep == RC9_EXTERNAL:
                external.append({"from_unit": uid, "to_unit": dep,
                                 "note": EXTERNAL_EDGE_NOTE})
            elif dep in units:
                edges.append({
                    "from_unit": dep, "to_unit": uid,
                    "from_wave": units[dep].get("wave"), "to_wave": fm.get("wave"),
                    "cross_wave": units[dep].get("wave") != fm.get("wave"),
                })
    cross = sorted({(e["from_wave"], e["to_wave"]) for e in edges if e["cross_wave"]})
    return waves, edges, external, [list(p) for p in cross]


def _read_csv(path: Path, rel: str, findings: list[Finding]):
    try:
        with path.open(newline="", encoding="utf-8") as fh:
            reader = csv.DictReader(fh)
            header = reader.fieldnames or []
            rows = list(reader)
        return header, rows
    except (OSError, csv.Error, UnicodeDecodeError) as exc:
        findings.append(Finding("REGISTRY", rel, f"CSV register unreadable: {exc}"))
        return None, []


def _check_work_units_registry(data_dir: Path, units: dict[str, dict],
                               findings: list[Finding]) -> None:
    rel = "docs/planning/teep-05/data/work-units-registry.json"
    path = data_dir / "work-units-registry.json"
    if path.is_file():
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
            entries = payload.get("units", []) if isinstance(payload, dict) else payload
            if isinstance(payload, dict) and payload.get("unit_count") != len(entries):
                findings.append(Finding("REGISTRY", rel,
                                        f"unit_count {payload.get('unit_count')!r} != {len(entries)} entries"))
            by_id: dict = {}
            for e in entries:
                if isinstance(e, dict) and e.get("unit_id") in by_id:
                    findings.append(Finding("REGISTRY", rel,
                                            f"duplicate registry entry for {e.get('unit_id')}"))
                if isinstance(e, dict):
                    by_id[e.get("unit_id")] = e
            if set(by_id) != set(units):
                findings.append(Finding("REGISTRY", rel,
                                        f"registry unit set differs from frontmatter set: "
                                        f"missing {sorted(set(units) - set(by_id))}, extra {sorted(set(by_id) - set(units))}"))
            for uid, fm in sorted(units.items()):
                entry = by_id.get(uid)
                if entry is None:
                    continue
                expected = _expected_registry_entry(uid, fm)
                if entry != expected:
                    bad = [k for k in REGISTRY_FIELDS if entry.get(k) != expected[k]]
                    extra = sorted(set(entry) - set(REGISTRY_FIELDS))
                    findings.append(Finding("REGISTRY", rel,
                                            f"{uid} field drift in {bad or extra}: registry != frontmatter (all 27 fields checked)"))
        except (ValueError, UnicodeDecodeError, AttributeError, TypeError) as exc:
            findings.append(Finding("REGISTRY", rel, f"registry unreadable: {exc}"))
    csv_rel = "docs/planning/teep-05/data/work-units-registry.csv"
    csv_path = data_dir / "work-units-registry.csv"
    if csv_path.is_file():
        header, rows = _read_csv(csv_path, csv_rel, findings)
        if header is not None:
            if header != REGISTRY_FIELDS:
                findings.append(Finding("REGISTRY", csv_rel,
                                        f"CSV header differs from the 27-field registry schema: {header}"))
            by_id = {}
            for r in rows:
                uid = r.get("unit_id")
                if uid in by_id:
                    findings.append(Finding("REGISTRY", csv_rel, f"duplicate CSV row for {uid}"))
                by_id[uid] = r
            if set(by_id) != set(units):
                findings.append(Finding("REGISTRY", csv_rel,
                                        f"CSV unit set differs from frontmatter set: "
                                        f"missing {sorted(set(units) - set(by_id))}, extra {sorted(set(by_id) - set(units))}"))
            for uid, fm in sorted(units.items()):
                row = by_id.get(uid)
                if row is None:
                    continue
                expected = _expected_registry_entry(uid, fm)
                bad = [f for f in REGISTRY_FIELDS if row.get(f) != _csv_cell(expected[f])]
                if bad:
                    findings.append(Finding("REGISTRY", csv_rel,
                                            f"{uid} CSV field drift in {bad} (all 27 fields checked)"))


def _check_wave_dag(data_dir: Path, units: dict[str, dict], frozen: dict,
                    findings: list[Finding]) -> tuple[int, int]:
    waves, edges, external, cross = _expected_dag(units, frozen)
    rel = "docs/planning/teep-05/data/wave-dependency-dag.json"
    path = data_dir / "wave-dependency-dag.json"
    if path.is_file():
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
            got_waves = {w.get("wave_id"): w for w in payload.get("waves", [])}
            for want in waves:
                if got_waves.get(want["wave_id"]) != want:
                    findings.append(Finding("REGISTRY", rel,
                                            f"wave {want['wave_id']} entry drift vs recomputed DAG"))
            def ekey(e):
                return (e.get("from_unit"), e.get("to_unit"), e.get("from_wave"),
                        e.get("to_wave"), e.get("cross_wave"))
            if Counter(map(ekey, payload.get("edges", []))) != Counter(map(ekey, edges)):
                findings.append(Finding("REGISTRY", rel,
                                        f"edge set drift: {len(payload.get('edges', []))} rows vs {len(edges)} recomputed in-program edges"))
            def xkey(e):
                return (e.get("from_unit"), e.get("to_unit"), e.get("note"))
            if Counter(map(xkey, payload.get("external_edges", []))) != Counter(map(xkey, external)):
                findings.append(Finding("REGISTRY", rel, "external edge drift vs recomputed DAG"))
            if [list(p) for p in payload.get("cross_wave_edges", [])] != cross:
                findings.append(Finding("REGISTRY", rel,
                                        f"cross_wave_edges {payload.get('cross_wave_edges')} != recomputed {cross}"))
            if payload.get("edge_count") != len(edges) + len(external):
                findings.append(Finding("REGISTRY", rel,
                                        f"edge_count {payload.get('edge_count')!r} != {len(edges) + len(external)} recomputed"))
            if payload.get("in_program_edge_count") != len(edges):
                findings.append(Finding("REGISTRY", rel,
                                        f"in_program_edge_count {payload.get('in_program_edge_count')!r} != {len(edges)} recomputed"))
        except (ValueError, UnicodeDecodeError, AttributeError, TypeError) as exc:
            findings.append(Finding("REGISTRY", rel, f"DAG register unreadable: {exc}"))
    csv_rel = "docs/planning/teep-05/data/wave-dependency-dag.csv"
    csv_path = data_dir / "wave-dependency-dag.csv"
    if csv_path.is_file():
        header, rows = _read_csv(csv_path, csv_rel, findings)
        if header is not None:
            if header != DAG_CSV_HEADER:
                findings.append(Finding("REGISTRY", csv_rel, f"CSV header drift: {header}"))
            got = Counter((r.get("from_unit"), r.get("to_unit"), r.get("from_wave"),
                           r.get("to_wave"), r.get("cross_wave")) for r in rows)
            want = Counter((e["from_unit"], e["to_unit"], e["from_wave"], e["to_wave"],
                            "true" if e["cross_wave"] else "false") for e in edges)
            if got != want:
                findings.append(Finding("REGISTRY", csv_rel,
                                        f"CSV edge rows drift vs recomputed DAG ({sum(got.values())} rows vs {sum(want.values())} expected)"))
    return len(edges), len(external)


def check_registry(root: Path, units: dict[str, dict], frozen: dict,
                   findings: list[Finding]) -> None:
    """CFH-1: recompute EVERY generated register field from frontmatter
    plus frozen oracles and compare JSON and CSV cell-for-cell."""
    data_dir = root / TEEP05 / "data"
    rel_dir = "docs/planning/teep-05/data"
    if not data_dir.is_dir():
        findings.append(Finding("REGISTRY", rel_dir, "data directory missing (Stage 5 registers)"))
        return
    actual = {p.name for p in data_dir.iterdir() if p.is_file()}
    if actual != EXPECTED_DATA_FILES:
        findings.append(Finding("REGISTRY", rel_dir,
                                f"data file set drift: missing {sorted(EXPECTED_DATA_FILES - actual)}, "
                                f"extra {sorted(actual - EXPECTED_DATA_FILES)}"))
    _check_work_units_registry(data_dir, units, findings)
    n_edges, _n_ext = _check_wave_dag(data_dir, units, frozen, findings)
    _check_traceability(data_dir, units, findings)
    _check_assurance_plan(root, data_dir, units, findings)
    _check_validation_summary(data_dir, n_edges, findings)


def _expected_trace(units: dict[str, dict]):
    classes: dict[str, dict] = {}
    rows: Counter = Counter()
    for label, key in CLASS_TO_KEY:
        mapping: dict[str, set] = defaultdict(set)
        for uid, fm in units.items():
            vals = fm.get(key, []) if isinstance(fm.get(key), list) else []
            for v in vals:
                mapping[v].add(uid)
        if key == "ctv_ids" and CERTIFYING_UNIT in units:
            cert = units[CERTIFYING_UNIT].get("ctv_ids", [])
            if isinstance(cert, list):
                for v in cert:
                    mapping[v].add(CERTIFYING_UNIT)
        classes[label] = {
            "total": len(mapping),
            "map": {k: sorted(v) for k, v in sorted(mapping.items())},
        }
        for uid, fm in sorted(units.items()):
            vals = fm.get(key, []) if isinstance(fm.get(key), list) else []
            for v in vals:
                if key == "ctv_ids":
                    role = ("certifying" if uid == CERTIFYING_UNIT
                            else "implementing" if fm.get("wave") in
                            ("W0", "W1", "W2", "W3", "W4", "W5") else "")
                else:
                    role = ""
                rows[(label, v, uid, role)] += 1
    return classes, rows


def _check_traceability(data_dir: Path, units: dict[str, dict],
                        findings: list[Finding]) -> None:
    classes, want_rows = _expected_trace(units)
    rel = "docs/planning/teep-05/data/bidirectional-traceability.json"
    path = data_dir / "bidirectional-traceability.json"
    if path.is_file():
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
            got = payload.get("classes", {}) if isinstance(payload, dict) else {}
            if set(got) != set(classes):
                findings.append(Finding("REGISTRY", rel,
                                        f"traceability class set drift: missing {sorted(set(classes) - set(got))}, "
                                        f"extra {sorted(set(got) - set(classes))}"))
            for label, want in classes.items():
                if got.get(label) != want:
                    findings.append(Finding("REGISTRY", rel,
                                            f"class {label} total/map drift vs recomputed frontmatter unions"))
            if isinstance(payload, dict) and payload.get("ctv_certifying_unit") != CERTIFYING_UNIT:
                findings.append(Finding("REGISTRY", rel,
                                        f"ctv_certifying_unit {payload.get('ctv_certifying_unit')!r} != {CERTIFYING_UNIT}"))
        except (ValueError, UnicodeDecodeError, AttributeError, TypeError) as exc:
            findings.append(Finding("REGISTRY", rel, f"traceability register unreadable: {exc}"))
    csv_rel = "docs/planning/teep-05/data/bidirectional-traceability.csv"
    csv_path = data_dir / "bidirectional-traceability.csv"
    if csv_path.is_file():
        header, rows = _read_csv(csv_path, csv_rel, findings)
        if header is not None:
            if header != TRACE_CSV_HEADER:
                findings.append(Finding("REGISTRY", csv_rel, f"CSV header drift: {header}"))
            got_rows = Counter((r.get("class"), r.get("id"), r.get("unit_id"), r.get("role")) for r in rows)
            if got_rows != want_rows:
                findings.append(Finding("REGISTRY", csv_rel,
                                        f"CSV traceability rows drift vs recomputed maps "
                                        f"({sum(got_rows.values())} rows vs {sum(want_rows.values())} expected; "
                                        f"roles implementing/certifying checked)"))


def _expected_assurance(root: Path, units: dict[str, dict], findings: list[Finding]):
    rel = "docs/planning/teep-05/data/assurance-obligation-closure-plan.json"
    ledger_path = root / LEDGER_REL
    try:
        ledger = json.loads(ledger_path.read_text(encoding="utf-8"))
        items = ledger.get("items", [])
    except (OSError, ValueError, UnicodeDecodeError, AttributeError) as exc:
        findings.append(Finding("REGISTRY", rel, f"TEEP-04 assurance ledger oracle unreadable: {exc}"))
        return None
    expected: dict[str, dict] = {}
    for item in items:
        oid = item.get("id")
        archived = oid == ARCHIVED_OBLIGATION
        mapped = sorted(uid for uid, fm in units.items()
                        if isinstance(fm.get("obligations"), list) and oid in fm["obligations"])
        expected[oid] = {
            "obligation_id": oid,
            "category": item.get("category"),
            "preserved_status": item.get("status"),
            "historical_archive_preserved": archived,
            "mapped_units": mapped,
            "evidence_required_before_status_change": (
                EVIDENCE_REQUIRED_ARCHIVED if archived else EVIDENCE_REQUIRED_LIVE),
        }
    return expected


def _check_assurance_plan(root: Path, data_dir: Path, units: dict[str, dict],
                          findings: list[Finding]) -> None:
    rel = "docs/planning/teep-05/data/assurance-obligation-closure-plan.json"
    expected = _expected_assurance(root, units, findings)
    if expected is None:
        return
    path = data_dir / "assurance-obligation-closure-plan.json"
    if path.is_file():
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
            got = {o.get("obligation_id"): o for o in payload.get("obligations", [])}
            if set(got) != set(expected):
                findings.append(Finding("REGISTRY", rel,
                                        f"obligation set drift: missing {sorted(set(expected) - set(got))}, "
                                        f"extra {sorted(set(got) - set(expected))}"))
            for oid, want in sorted(expected.items()):
                if oid in got and got[oid] != want:
                    bad = [k for k in want if got[oid].get(k) != want[k]]
                    findings.append(Finding("REGISTRY", rel,
                                            f"{oid} assurance-plan field drift in {bad} (category/preserved_status/"
                                            f"historical_archive_preserved/mapped_units checked)"))
            if payload.get("obligation_count") != len(expected):
                findings.append(Finding("REGISTRY", rel,
                                        f"obligation_count {payload.get('obligation_count')!r} != {len(expected)} oracle rows"))
            if payload.get("premature_closures") != 0:
                findings.append(Finding("REGISTRY", rel,
                                        f"premature_closures {payload.get('premature_closures')!r} != 0"))
        except (ValueError, UnicodeDecodeError, AttributeError, TypeError) as exc:
            findings.append(Finding("REGISTRY", rel, f"assurance plan unreadable: {exc}"))
    csv_rel = "docs/planning/teep-05/data/assurance-obligation-closure-plan.csv"
    csv_path = data_dir / "assurance-obligation-closure-plan.csv"
    if csv_path.is_file():
        header, rows = _read_csv(csv_path, csv_rel, findings)
        if header is not None:
            if header != ASSURANCE_CSV_HEADER:
                findings.append(Finding("REGISTRY", csv_rel, f"CSV header drift: {header}"))
            got = Counter((_csv_cell(r.get("obligation_id")), _csv_cell(r.get("category")),
                           _csv_cell(r.get("preserved_status")),
                           _csv_cell(r.get("historical_archive_preserved")),
                           _csv_cell(r.get("mapped_units"))) for r in rows)
            want = Counter((oid, e["category"], e["preserved_status"],
                            "true" if e["historical_archive_preserved"] else "false",
                            ";".join(e["mapped_units"])) for oid, e in expected.items())
            if got != want:
                findings.append(Finding("REGISTRY", csv_rel,
                                        f"CSV assurance rows drift vs oracle+frontmatter recomputation "
                                        f"({sum(got.values())} rows vs {sum(want.values())} expected)"))


def _check_validation_summary(data_dir: Path, n_edges: int,
                              findings: list[Finding]) -> None:
    rel = "docs/planning/teep-05/data/validation-summary.json"
    path = data_dir / "validation-summary.json"
    if not path.is_file():
        return
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except (ValueError, UnicodeDecodeError) as exc:
        findings.append(Finding("REGISTRY", rel, f"validation summary unreadable: {exc}"))
        return
    locks = payload.get("locks", {})
    want_locks = {"visual_identity_locked": False, "gate_rel_07": "BLOCKED",
                  "production_runtime_verified_anywhere": False}
    if locks != want_locks:
        findings.append(Finding("REGISTRY", rel, f"locks invariant drift: {locks!r} != {want_locks!r}"))
    frozen = payload.get("frozen_corpora", {})
    if frozen.get("docs_teep_markdown_files") != 140 or frozen.get("rc9_units") != 47:
        findings.append(Finding("REGISTRY", rel,
                                f"frozen_corpora invariant drift: {frozen!r} (expected 140 TEEP markdown files, 47 RC9 units)"))
    coverage = payload.get("coverage", {})
    if coverage.get("units") != "67/67 (TP-IMP-0048..0114 contiguous)":
        findings.append(Finding("REGISTRY", rel, f"coverage.units invariant drift: {coverage.get('units')!r}"))
    if coverage.get("waves") != "8 (W0,W1,W2,W3,W4,W5,W5B,W6)":
        findings.append(Finding("REGISTRY", rel, f"coverage.waves invariant drift: {coverage.get('waves')!r}"))
    if coverage.get("dag_edges_in_program") != n_edges:
        findings.append(Finding("REGISTRY", rel,
                                f"coverage.dag_edges_in_program {coverage.get('dag_edges_in_program')!r} != {n_edges} recomputed"))
    if coverage.get("dag_edges_total") != n_edges + 1:
        findings.append(Finding("REGISTRY", rel,
                                f"coverage.dag_edges_total {coverage.get('dag_edges_total')!r} != {n_edges + 1} recomputed (incl. external edge)"))
    if coverage.get("critical_path_length") != EXPECTED_CRITICAL_PATH_LEN:
        findings.append(Finding("REGISTRY", rel,
                                f"coverage.critical_path_length {coverage.get('critical_path_length')!r} != {EXPECTED_CRITICAL_PATH_LEN}"))
    parent = payload.get("parent_chain", {})
    if parent.get("accepted_baseline") != BASELINE_SHA:
        findings.append(Finding("REGISTRY", rel,
                                f"parent_chain.accepted_baseline {parent.get('accepted_baseline')!r} != {BASELINE_SHA}"))


def run_git(root: Path, args: list[str]) -> tuple[int, str]:
    try:
        proc = subprocess.run(["git", "-C", str(root), *args],
                              capture_output=True, text=True, timeout=60)
        return proc.returncode, proc.stdout
    except (OSError, subprocess.TimeoutExpired):
        return 1, ""


TEEP05_FROZEN_PATHS = (
    [f"docs/planning/teep-05/{d}" for d in CORE_DOCS]
    + ["docs/planning/teep-05/units", "docs/planning/teep-05/data"]
)


def _git_object_present(root: Path, sha: str) -> bool:
    rc, _ = run_git(root, ["cat-file", "-e", f"{sha}^{{commit}}"])
    return rc == 0


def _frozen_diff_finding(root: Path, anchor: str, paths: list[str], label: str,
                         findings: list[Finding]) -> None:
    _, diff = run_git(root, ["diff", "--name-only", anchor, "--", *paths])
    changed = [ln for ln in diff.splitlines() if ln.strip()]
    if changed:
        findings.append(Finding("GIT-FROZEN", paths[0],
                                f"{label} mutated vs baseline {anchor[:8]}: {changed[:5]}"))
    _, untracked = run_git(root, ["ls-files", "--others", "--exclude-standard", "--", *paths])
    extra = [ln for ln in untracked.splitlines() if ln.strip()]
    if extra:
        findings.append(Finding("GIT-FROZEN", paths[0],
                                f"untracked files in frozen corpus {label}: {extra[:5]}"))


def check_git(root: Path, findings: list[Finding], notes: list[str],
              git_mode: str = "require") -> None:
    """CFH-4: fail-closed git history enforcement.

    git_mode="require" (default, CI): missing .git, shallow history, or
    missing anchor objects are GIT-HISTORY findings. git_mode=
    "allow_fixture" (synthetic unit tests only): git checks degrade to
    notes exactly as before hardening.
    """
    require = git_mode == "require"
    if not (root / ".git").exists():
        if require:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    "not a git checkout; --require-git fails closed (use --allow-fixture-no-git only for synthetic fixtures)"))
        else:
            notes.append("git checks skipped: not a git checkout (test fixture mode)")
        return
    _, shallow = run_git(root, ["rev-parse", "--is-shallow-repository"])
    if shallow.strip() == "true":
        if require:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    "shallow repository; full history required (fetch-depth: 0 / git fetch --unshallow)"))
        else:
            notes.append("git checks skipped: shallow repository (test fixture mode)")
        return
    missing = [a for a in GIT_HISTORY_ANCHORS if not _git_object_present(root, a)]
    if require and missing:
        findings.append(Finding("GIT-HISTORY", ".git",
                                f"missing baseline object(s): {[a[:8] for a in missing]} "
                                f"(required anchors {[a[:8] for a in GIT_HISTORY_ANCHORS]})"))
    if _git_object_present(root, BASELINE_SHA):
        _frozen_diff_finding(root, BASELINE_SHA,
                             ["docs/teep", "docs/planning/units"],
                             "frozen TEEP/RC9 corpora", findings)
    elif not require:
        notes.append(f"git frozen-diff skipped: baseline {BASELINE_SHA[:8]} not present in this checkout")
    if _git_object_present(root, ANCHOR_57B2):
        _frozen_diff_finding(root, ANCHOR_57B2, TEEP05_FROZEN_PATHS,
                             "frozen TEEP-05 planning baseline", findings)
    elif not require:
        notes.append(f"git TEEP-05 frozen-diff skipped: baseline {ANCHOR_57B2[:8]} not present in this checkout")
    rc, _ = run_git(root, ["cat-file", "-e", f"{IDENTITY_RANGE_START}^{{commit}}"])
    if rc == 0:
        _, log = run_git(root, ["log", "--no-merges",
                                f"--format=%an%x00%ae%x00%cn%x00%ce",
                                f"{IDENTITY_RANGE_START}..HEAD"])
        bad = 0
        first_bad = ""
        for line in log.splitlines():
            parts = line.split("\x00")
            if len(parts) != 4:
                continue
            an, ae, cn, ce = parts
            if an != DEC100_NAME or cn != DEC100_NAME or ae != DEC100_EMAIL or ce != DEC100_EMAIL:
                bad += 1
                if not first_bad:
                    first_bad = f"author {an} <{ae}> committer {cn} <{ce}>"
        if bad:
            findings.append(Finding("GIT-IDENTITY", "HEAD",
                                    f"{bad} non-merges commit(s) in {IDENTITY_RANGE_START[:8]}..HEAD lack DEC-100 identity (first: {first_bad})"))
    elif not require:
        notes.append(f"git identity audit skipped: range start {IDENTITY_RANGE_START[:8]} not present in this checkout")


def validate(root: Path, git_mode: str = "require") -> tuple[list[Finding], list[str]]:
    findings: list[Finding] = []
    notes: list[str] = []
    root = root.resolve()
    frozen = load_frozen(root, findings)
    units = check_unit_set(root, findings)
    check_dag(units, frozen, findings)
    check_coverage(units, frozen, findings)
    check_doc03(root, units, findings)
    check_text_rules(root, units, findings)
    check_frozen_corpus(root, findings)
    check_registry(root, units, frozen, findings)
    check_git(root, findings, notes, git_mode)
    findings.sort(key=lambda f: (f.code, f.path, f.message))
    return findings, notes


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Validate the TEEP-05 planning package (fail-closed).")
    parser.add_argument("--repo-root", default=None,
                        help="repository root (default: derived from this script's location)")
    parser.add_argument("--format", choices=("text", "json"), default="text")
    git_group = parser.add_mutually_exclusive_group()
    git_group.add_argument("--require-git", action="store_true",
                           help="fail closed on missing/shallow git history or baseline objects (CI; default)")
    git_group.add_argument("--allow-fixture-no-git", action="store_true",
                           help="synthetic unit-test fixtures only: degrade git checks to notes")
    args = parser.parse_args(argv)
    git_mode = "allow_fixture" if args.allow_fixture_no_git else "require"
    root = Path(args.repo_root) if args.repo_root else Path(__file__).resolve().parents[4]
    findings, notes = validate(root, git_mode)
    if git_mode == "require" and notes:
        for note in notes:
            findings.append(Finding("GIT-HISTORY", ".git",
                                    f"--require-git asserted zero skipped git checks: {note}"))
        findings.sort(key=lambda f: (f.code, f.path, f.message))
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
        counts = Counter(f.code for f in findings)
        summary = ", ".join(f"{code}={counts[code]}" for code in sorted(counts)) or "none"
        print(f"validate_teep05: {len(findings)} finding(s) [{summary}]")
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main())

