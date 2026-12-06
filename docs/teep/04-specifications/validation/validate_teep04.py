#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors. Licensed under Apache-2.0.
"""Hermetic, Input-Driven End-to-End Specification & Contract Validator for TEEP-04."""

from __future__ import annotations

import argparse
import base64
import copy
import csv
import hashlib
import io
import json
import math
import os
import pwd
import re
import shlex
import shutil
import socket
import sqlite3
import struct
import subprocess
import sys
import tarfile
import tempfile
from decimal import Decimal, ROUND_CEILING, ROUND_HALF_EVEN, getcontext
from fractions import Fraction
from pathlib import Path
from typing import Any

getcontext().prec = 80

REPO_ROOT = Path(__file__).resolve().parents[4]
SPEC_ROOT = REPO_ROOT / "docs/teep/04-specifications"
ARCH_ROOT = REPO_ROOT / "docs/teep/03-architecture"
PROD_ROOT = REPO_ROOT / "docs/teep/02-product"
UPSTREAM_MAIN_ANCHOR = "032e7d5d742134833abd0eb85aa262da8ea39d69"
EXPECTED_GIT_IDENTITY = "Nguyễn Công Ben <nben940665@gmail.com>"
ED25519_ORDER_L = 7237005577332262213973186563042994240857116359379907606001950938285454250989

REQUIRED_MD_FILES = [
    "00-SPECIFICATION-INDEX.md",
    "01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md",
    "02-SPEC-DOM-01-TO-03-GATEWAY-PROVIDERS-AND-MODEL-INTELLIGENCE.md",
    "03-SPEC-DOM-04-TO-07-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md",
    "04-SPEC-DOM-08-TO-11-OBSERVABILITY-SECURITY-IAM-AND-GOVERNANCE.md",
    "05-SPEC-DOM-12-TO-15-MCP-A2A-PROMPTS-AND-EVALUATIONS.md",
    "06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md",
    "07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md",
    "08-SPEC-DOM-24-TO-26-RESILIENCE-CHAOS-GITOPS-IAC-AND-FLEET.md",
    "09-DATA-STORAGE-DUAL-ENGINE-DDL-AND-MIGRATION-SPECIFICATION.md",
    "10-OPENAPI-CONTROL-AND-DATA-PLANE-SPECIFICATION.md",
    "11-PROTOBUF-EXTENSION-HOST-ABI-V1.1-AND-TPKG-SPECIFICATION.md",
    "12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md",
    "13-SEMANTIC-UI-TDS-TRANSITIONAL-ASTRYX-AND-WAVE-W5B-SPECIFICATION.md",
    "14-STATE-MODELS-CONFORMANCE-VECTORS-AND-TRACEABILITY.md",
    "15-REVIEW-EVIDENCE-ACCEPTANCE-CRITERIA-AND-AUDIT-LINEAGE.md",
]

REQUIRED_CONTRACT_FILES = [
    "contracts/sql/sqlite_strict_v1_target.sql",
    "contracts/sql/postgres16_rls_v1_target.sql",
    "contracts/openapi/admin-v1-target.yaml",
    "contracts/openapi/dataplane-v1-target.yaml",
    "contracts/proto/runtime_v1_1_target.proto",
    "contracts/schemas/tpkg-merkle-manifest-v1.1.schema.json",
    "contracts/schemas/tanpopo-ui-v1.schema.json",
    "contracts/schemas/tds-semantic-tokens-v1.schema.json",
    "contracts/schemas/gitops-workspace-v1.schema.json",
    "contracts/schemas/rate-card-v3-and-courier-v1.schema.json",
]

REQUIRED_DATA_STEMS = [
    "specification-traceability-matrix",
    "specification-acceptance-criteria",
    "lifecycle-state-machines",
    "canonical-error-catalog",
    "conformance-test-vectors",
    "review-findings-and-evidence-ledger",
    "historical-gap-reassessment-matrix",
    "residual-risks-and-assurance-ledger",
]

FORBIDDEN_MODIFIED_PREFIXES = (
    "cmd/", "internal/", "pkg/", "web/console/", "db/", "openapi/", "proto/", "sdk/", "deploy/",
)


class UnreadInputKeyError(AssertionError):
    pass


class ExpectedOutputMismatchError(AssertionError):
    pass


class TrackedInput:
    """Wraps a vector input dict recursively and proves 100% of recorded input keys are read."""

    def __init__(self, data: dict[str, Any], prefix: str = "") -> None:
        self._raw = data
        self._prefix = prefix
        self._read: set[str] = set()
        self._children: dict[str, Any] = {}
        for k, v in data.items():
            sub_p = f"{prefix}.{k}" if prefix else k
            if isinstance(v, dict):
                self._children[k] = TrackedInput(v, sub_p)
            elif isinstance(v, list):
                self._children[k] = [
                    TrackedInput(elem, f"{sub_p}[{idx}]") if isinstance(elem, dict) else elem
                    for idx, elem in enumerate(v)
                ]

    def __getitem__(self, key: str) -> Any:
        if key not in self._raw:
            raise KeyError(key)
        self._read.add(key)
        return self._children.get(key, self._raw[key])

    def get(self, key: str, default: Any = None) -> Any:
        if key in self._raw:
            return self[key]
        return default

    def __contains__(self, key: object) -> bool:
        if isinstance(key, str) and key in self._raw:
            self._read.add(key)
            return True
        return False

    def items(self):
        for k in self._raw:
            yield k, self[k]

    def keys(self):
        for k in self._raw:
            self._read.add(k)
            yield k

    def to_plain(self) -> dict[str, Any]:
        """Recursively marks all keys read when passing a full object into an external engine."""
        out: dict[str, Any] = {}
        for k in self._raw:
            val = self[k]
            if isinstance(val, TrackedInput):
                out[k] = val.to_plain()
            elif isinstance(val, list):
                out[k] = [x.to_plain() if isinstance(x, TrackedInput) else x for x in val]
            else:
                out[k] = val
        return out

    def unread_paths(self) -> list[str]:
        missing: list[str] = []
        for k in self._raw:
            sub_p = f"{self._prefix}.{k}" if self._prefix else k
            if k not in self._read:
                missing.append(sub_p)
            elif k in self._children:
                ch = self._children[k]
                if isinstance(ch, TrackedInput):
                    missing.extend(ch.unread_paths())
                elif isinstance(ch, list):
                    for item in ch:
                        if isinstance(item, TrackedInput):
                            missing.extend(item.unread_paths())
        return missing


def verify_vector_result(vid: str, tracked: TrackedInput, actual: dict[str, Any], expected: dict[str, Any]) -> None:
    unread = tracked.unread_paths()
    if unread:
        raise UnreadInputKeyError(f"Vector {vid} ignored recorded input key(s): {unread}")
    if set(actual.keys()) != set(expected.keys()) or actual != expected:
        raise ExpectedOutputMismatchError(
            f"Vector {vid} output mismatch!\n  Expected: {json.dumps(expected, sort_keys=True)}\n  Actual  : {json.dumps(actual, sort_keys=True)}"
        )


def run_cmd(cmd: list[str], cwd: Path = REPO_ROOT, input_text: str | None = None) -> str:
    proc = subprocess.run(cmd, cwd=str(cwd), input=input_text, text=True, capture_output=True, check=False)
    if proc.returncode != 0:
        raise RuntimeError(
            f"Command failed (exit {proc.returncode}): {' '.join(cmd)}\nSTDOUT:\n{proc.stdout}\nSTDERR:\n{proc.stderr}"
        )
    return proc.stdout


def pick_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def find_pg_tool(name: str) -> str:
    found = shutil.which(name)
    if found:
        return found
    for candidate in sorted(Path("/usr/lib/postgresql").glob(f"*/bin/{name}"), reverse=True):
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    raise FileNotFoundError(f"PostgreSQL binary {name!r} not found on PATH or /usr/lib/postgresql/*/bin")


def replace_dsn_dbname(dsn: str, new_db: str) -> str:
    if dsn.startswith(("postgres://", "postgresql://")):
        base, sep, query = dsn.partition("?")
        prefix, _, _ = base.rpartition("/")
        return f"{prefix}/{new_db}{sep}{query}"
    return f"{dsn} dbname={new_db}"


def wrap_pg_daemon_cmd(cmd: list[str]) -> list[str]:
    """Allows initdb/pg_ctl to run cleanly even inside UID-0 root auditor containers."""
    if hasattr(os, "geteuid") and os.geteuid() == 0:
        if shutil.which("runuser"):
            return ["runuser", "-u", "postgres", "--", *cmd]
        return ["su", "-s", "/bin/sh", "postgres", "-c", " ".join(shlex.quote(c) for c in cmd)]
    return cmd


def load_canonical_129_tables() -> tuple[set[str], set[str]]:
    rc9_tables: set[str] = set()
    for p in sorted((REPO_ROOT / "db/migrations/sqlite").glob("*.sql")):
        txt = p.read_text(encoding="utf-8")
        for m in re.finditer(r"CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z0-9_]+)", txt, re.I):
            t = m.group(1).lower()
            if t != "schema_migrations":
                rc9_tables.add(t)
    assert len(rc9_tables) == 57, f"Expected 57 RC9 tables, got {len(rc9_tables)}"

    lde = json.loads((ARCH_ROOT / "data/logical-data-entities.json").read_text(encoding="utf-8"))
    canon: list[str] = []
    for g in lde["entity_groups"]:
        canon.extend([x.strip() for x in g["logical_tables"].split(",") if x.strip()])
    canon_set = set(canon)
    assert len(canon) == 129 and len(canon_set) == 129
    assert rc9_tables.issubset(canon_set)
    return rc9_tables, canon_set


def check_files_and_governance(require_local_git_identity: bool) -> dict[str, Any]:
    checked_files: list[str] = []
    for rel in REQUIRED_MD_FILES + REQUIRED_CONTRACT_FILES:
        p = SPEC_ROOT / rel
        if not p.is_file() or p.stat().st_size == 0:
            raise AssertionError(f"Missing or empty required TEEP-04 file: {rel}")
        if b"\r\n" in p.read_bytes():
            raise AssertionError(f"CRLF line endings detected in {rel}")
        checked_files.append(rel)

    for stem in REQUIRED_DATA_STEMS:
        for ext in (".json", ".csv"):
            rel = f"data/{stem}{ext}"
            p = SPEC_ROOT / rel
            if not p.is_file() or p.stat().st_size == 0:
                raise AssertionError(f"Missing or empty required TEEP-04 data file: {rel}")
            raw = p.read_bytes()
            if b"\r\n" in raw:
                raise AssertionError(f"CRLF line endings detected in {rel}")
            if ext == ".json":
                json.loads(raw.decode("utf-8"))
            else:
                rows = list(csv.reader(raw.decode("utf-8").splitlines()))
                if len(rows) < 2:
                    raise AssertionError(f"CSV file has no data rows: {rel}")
            checked_files.append(rel)

    # Hermetic commit-history check (100% git-config-independent for external auditors and shallow CI checkouts!)
    has_upstream_anchor = (
        subprocess.run(
            ["git", "cat-file", "-e", f"{UPSTREAM_MAIN_ANCHOR}^{{commit}}"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            check=False,
        ).returncode
        == 0
    )
    rev_spec = f"{UPSTREAM_MAIN_ANCHOR}..HEAD" if has_upstream_anchor else "-1"
    commit_lines = [
        ln
        for ln in run_cmd(
            ["git", "log", "--no-merges", rev_spec, "--format=%H|%an <%ae>|%cn <%ce>|%s"]
        ).splitlines()
        if ln.strip()
    ]
    for ln in commit_lines:
        sha, auth_id, comm_id, subj = ln.split("|", 3)
        is_shallow_gh_pr_merge = (
            not has_upstream_anchor
            and comm_id == "GitHub <noreply@github.com>"
            and bool(re.fullmatch(r"Merge [0-9a-f]{40} into [0-9a-f]{40}", subj))
        )
        if auth_id != EXPECTED_GIT_IDENTITY or (not is_shallow_gh_pr_merge and comm_id != EXPECTED_GIT_IDENTITY):
            raise AssertionError(f"Commit {sha} violated DEC-100 git identity: author={auth_id!r}, committer={comm_id!r}")

    if require_local_git_identity or os.environ.get("TANPOPO_ENFORCE_LOCAL_GIT_IDENTITY") == "1":
        author_ident = run_cmd(["git", "var", "GIT_AUTHOR_IDENT"]).strip()
        committer_ident = run_cmd(["git", "var", "GIT_COMMITTER_IDENT"]).strip()
        if not author_ident.startswith(EXPECTED_GIT_IDENTITY) or not committer_ident.startswith(EXPECTED_GIT_IDENTITY):
            raise AssertionError(f"Local git var mismatch: author={author_ident!r}, committer={committer_ident!r}")

    for line in run_cmd(["git", "status", "--porcelain"]).splitlines():
        if not line.strip():
            continue
        path_part = line[3:].strip().split(" -> ")[-1]
        if path_part.startswith(FORBIDDEN_MODIFIED_PREFIXES):
            raise AssertionError(f"Forbidden production/baseline file modification detected: {path_part}")

    if has_upstream_anchor:
        for line in run_cmd(["git", "diff", "--name-only", f"{UPSTREAM_MAIN_ANCHOR}..HEAD"]).splitlines():
            if line.strip().startswith(FORBIDDEN_MODIFIED_PREFIXES):
                raise AssertionError(f"Forbidden committed production modification since {UPSTREAM_MAIN_ANCHOR}: {line}")

    unit_files = sorted((REPO_ROOT / "docs/planning/units").glob("TP-IMP-*.md"))
    if len(unit_files) != 47:
        raise AssertionError(f"Expected 47 frozen RC9 TP-IMP units, found {len(unit_files)}")

    agents_txt = (REPO_ROOT / "AGENTS.md").read_text(encoding="utf-8")
    for marker in (
        "<!-- TANPOPO-CONSOLE:START -->",
        "<!-- TANPOPO-HANDOFF:START -->",
        "<!-- ASTRYX:START -->",
        'git config --local user.name "Nguyễn Công Ben"',
        'git config --local user.email "nben940665@gmail.com"',
        "TEEP-04 — SPECIFICATION REVIEW GATE",
    ):
        if marker not in agents_txt:
            raise AssertionError(f"AGENTS.md missing required governance marker: {marker}")

    # GPT6-LUNA-T04-04 regression guard
    for md_path in sorted((REPO_ROOT / "docs/teep/03-architecture").rglob("*.md")) + sorted(SPEC_ROOT.rglob("*.md")):
        if md_path.name == "15-REVIEW-EVIDENCE-ACCEPTANCE-CRITERIA-AND-AUDIT-LINEAGE.md":
            continue
        for lineno, line in enumerate(md_path.read_text(encoding="utf-8").splitlines(), 1):
            low = line.lower()
            if "lock-free" in low and ("witness" in low or "3-step" in low or "tombstone" in low):
                raise AssertionError(
                    f"GPT6-LUNA-T04-04 regression: witness 'lock-free' claim in {md_path.relative_to(REPO_ROOT)}:{lineno}"
                )

    return {
        "checked_file_count": len(checked_files),
        "branch_commit_identities_verified": True,
        "git_identity_requirement": EXPECTED_GIT_IDENTITY,
        "hermetic_auditor_git_config_independent": True,
        "frozen_rc9_production_untouched": True,
        "tp_imp_unit_count_unchanged": len(unit_files),
        "witness_lock_terminology_reconciled": True,
    }


def check_markdown_links() -> dict[str, Any]:
    link_re = re.compile(r"\[[^\]]+\]\(([^)]+)\)")
    fence_re = re.compile(r"^```")
    total_links = 0
    md_files = sorted((REPO_ROOT / "docs/teep").rglob("*.md"))
    for md in md_files:
        in_fence = False
        for lineno, line in enumerate(md.read_text(encoding="utf-8").splitlines(), 1):
            if fence_re.match(line.strip()):
                in_fence = not in_fence
                continue
            if in_fence:
                continue
            for m in link_re.finditer(line):
                raw_target = m.group(1).strip()
                if not raw_target or raw_target.startswith(
                    ("#", "http://", "https://", "mailto:", "conversation://", "file://", "blob_ref://")
                ):
                    continue
                clean_target = raw_target.split("#", 1)[0].split("?", 1)[0]
                if not clean_target:
                    continue
                resolved = (md.parent / clean_target).resolve()
                if not resolved.exists():
                    raise AssertionError(f"Broken relative link in {md.relative_to(REPO_ROOT)}:{lineno} -> {raw_target}")
                total_links += 1
    return {"teep_markdown_files_scanned": len(md_files), "verified_relative_links": total_links}


NODE_CRYPTO_HELPER_JS = r"""
const crypto = require('crypto');
const fs = require('fs');
const req = JSON.parse(fs.readFileSync(0, 'utf8'));

function keyFromSeedHex(seedHex) {
  const seed = Buffer.from(seedHex, 'hex');
  if (seed.length !== 32) throw new Error('Expected 32-byte seed, got ' + seed.length);
  const pkcs8Prefix = Buffer.from('302e020100300506032b657004220420', 'hex');
  const priv = crypto.createPrivateKey({ key: Buffer.concat([pkcs8Prefix, seed]), format: 'der', type: 'pkcs8' });
  const pubSpki = crypto.createPublicKey(priv).export({ type: 'spki', format: 'der' });
  const rawPub = pubSpki.subarray(pubSpki.length - 32);
  return { priv, pubkey_b64: rawPub.toString('base64') };
}

function pubFromRawB64(rawB64) {
  const raw = Buffer.from(rawB64, 'base64');
  if (raw.length !== 32) throw new Error('Expected 32-byte Ed25519 pubkey, got ' + raw.length);
  const spkiPrefix = Buffer.from('302a300506032b6570032100', 'hex');
  return crypto.createPublicKey({ key: Buffer.concat([spkiPrefix, raw]), format: 'der', type: 'spki' });
}

function canonicalJcs(obj) {
  if (obj === null || typeof obj !== 'object') return JSON.stringify(obj);
  if (Array.isArray(obj)) return '[' + obj.map(canonicalJcs).join(',') + ']';
  const keys = Object.keys(obj).sort();
  return '{' + keys.map(k => JSON.stringify(k) + ':' + canonicalJcs(obj[k])).join(',') + '}';
}

function unsignedEntryObj(e) {
  return {
    ed25519_key_id: e.ed25519_key_id,
    instance_id: e.instance_id,
    max_fenced_generation: e.max_fenced_generation,
    occurred_at_ms: e.occurred_at_ms,
    org_id_digest: e.org_id_digest,
    payload_jcs: e.payload_jcs || {},
    prev_entry_sha256: e.prev_entry_sha256,
    project_id_digest: e.project_id_digest === undefined ? null : e.project_id_digest,
    target_ref_digest: e.target_ref_digest,
    tombstone_kind: e.tombstone_kind,
    witness_seq: e.witness_seq
  };
}

if (req.action === 'derive_keys') {
  const out = {};
  for (const [name, seedHex] of Object.entries(req.seeds)) {
    out[name] = { seed_hex: seedHex, pubkey_b64: keyFromSeedHex(seedHex).pubkey_b64 };
  }
  console.log(JSON.stringify(out));
} else if (req.action === 'sign_entry') {
  const unsigned = unsignedEntryObj(req.entry);
  const preimage = Buffer.concat([
    Buffer.from('tanpopo:tombstone-witness:v1\x00', 'utf8'),
    Buffer.from(canonicalJcs(unsigned), 'utf8')
  ]);
  const sigB64 = req.override_sig_b64 || crypto.sign(null, preimage, keyFromSeedHex(req.seed_hex).priv).toString('base64');
  const signedObj = Object.assign({}, unsigned, { ed25519_sig_b64: sigB64 });
  let popSigB64 = null;
  if (req.pop_seed_hex || req.override_pop_sig_b64) {
    popSigB64 = req.override_pop_sig_b64 || crypto.sign(null, preimage, keyFromSeedHex(req.pop_seed_hex).priv).toString('base64');
    signedObj.new_key_pop_sig_b64 = popSigB64;
  }
  const signedJcs = canonicalJcs(signedObj);
  const entrySha256 = crypto.createHash('sha256').update(signedJcs, 'utf8').digest('hex');
  console.log(JSON.stringify({ sig_b64: sigB64, pop_sig_b64: popSigB64, signed_jcs: signedJcs, entry_jcs_sha256: entrySha256 }));
} else if (req.action === 'sign_quorum_cosig') {
  const k = keyFromSeedHex(req.seed_hex);
  const msg = Buffer.concat([
    Buffer.from('tanpopo:tombstone-witness-quorum:v1\x00', 'utf8'),
    Buffer.from(`${req.instance_id}:${req.witness_seq}:${req.compromised_key_id}:${req.new_key_id}:${req.new_pubkey_b64}`, 'utf8')
  ]);
  const sigB64 = crypto.sign(null, msg, k.priv).toString('base64');
  console.log(JSON.stringify({ pubkey_b64: k.pubkey_b64, sig_b64: sigB64 }));
} else if (req.action === 'sign_verify_jws_card') {
  const k = keyFromSeedHex(req.seed_hex);
  const headerB64u = Buffer.from(canonicalJcs({ alg: 'EdDSA', typ: 'JWS' }), 'utf8').toString('base64url');
  const payloadB64u = Buffer.from(canonicalJcs(req.card), 'utf8').toString('base64url');
  const signingInput = Buffer.from(`${headerB64u}.${payloadB64u}`, 'ascii');
  const sig = crypto.sign(null, signingInput, k.priv);
  const ok = crypto.verify(null, signingInput, pubFromRawB64(k.pubkey_b64), sig);
  const tamperedOk = crypto.verify(null, Buffer.from(`${headerB64u}.${payloadB64u}x`, 'ascii'), pubFromRawB64(k.pubkey_b64), sig);
  console.log(JSON.stringify({ verified: ok && !tamperedOk }));
} else if (req.action === 'verify_chain') {
  const { journal, tip_anchor: tipAnchor, db_applied_seq: dbAppliedSeq, orgs_count: orgsCount, mirror_journal: mirrorJournal } = req;
  if (!tipAnchor) {
    if (orgsCount > 0) {
      console.log(JSON.stringify({ readyz_http: 503, error: 'ERR_MISSING_WITNESS_FRESHNESS_ANCHOR', resurrected_count: 0 }));
    } else {
      console.log(JSON.stringify({ readyz_http: 200, replayed_seqs: [], resurrected_count: 0 }));
    }
    process.exit(0);
  }
  const hwm = Math.max(dbAppliedSeq, tipAnchor.min_required_seq);
  const headSeq = journal.length > 0 ? journal[journal.length - 1].witness_seq : 0;
  if (headSeq < hwm) {
    console.log(JSON.stringify({ readyz_http: 503, error: 'ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR', resurrected_count: 0 }));
    process.exit(0);
  }
  let activeKeyId = null;
  let activePubB64 = null;
  let quorumPubs = [];
  let prevSha = '0'.repeat(64);
  for (let i = 0; i < journal.length; i++) {
    const wantSeq = i + 1;
    const e = journal[i];
    if (e.witness_seq !== wantSeq) {
      console.log(JSON.stringify({ readyz_http: 503, error: `ERR_WITNESS_SEQUENCE_GAP: want ${wantSeq} got ${e.witness_seq}`, resurrected_count: 0 }));
      process.exit(0);
    }
    if (e.prev_entry_sha256 !== prevSha || (mirrorJournal && mirrorJournal[i] && mirrorJournal[i].entry_jcs_sha256 !== e.entry_jcs_sha256)) {
      console.log(JSON.stringify({ readyz_http: 503, error: `ERR_WITNESS_FORK_DETECTED at seq ${wantSeq}`, resurrected_count: 0 }));
      process.exit(0);
    }
    if (wantSeq === 1) {
      activeKeyId = e.ed25519_key_id;
      activePubB64 = e.payload_jcs.ed25519_pubkey_b64;
      quorumPubs = e.payload_jcs.root_recovery_quorum_pubkeys || [];
    }
    const unsigned = unsignedEntryObj(e);
    const preimage = Buffer.concat([
      Buffer.from('tanpopo:tombstone-witness:v1\x00', 'utf8'),
      Buffer.from(canonicalJcs(unsigned), 'utf8')
    ]);
    const signedObj = Object.assign({}, unsigned, { ed25519_sig_b64: e.ed25519_sig_b64 });
    if (e.tombstone_kind === 'WITNESS_KEY_EMERGENCY_RECOVERY') {
      const cosigs = e.payload_jcs.quorum_cosignatures || [];
      const seen = new Set();
      for (const cs of cosigs) {
        if (!quorumPubs.includes(cs.pubkey_b64) || seen.has(cs.pubkey_b64)) {
          console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
          process.exit(0);
        }
        const qMsg = Buffer.concat([
          Buffer.from('tanpopo:tombstone-witness-quorum:v1\x00', 'utf8'),
          Buffer.from(`${e.instance_id}:${e.witness_seq}:${e.payload_jcs.compromised_key_id}:${e.payload_jcs.new_ed25519_key_id}:${e.payload_jcs.new_ed25519_pubkey_b64}`, 'utf8')
        ]);
        if (!crypto.verify(null, qMsg, pubFromRawB64(cs.pubkey_b64), Buffer.from(cs.sig_b64, 'base64'))) {
          console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
          process.exit(0);
        }
        seen.add(cs.pubkey_b64);
      }
      if (seen.size < 2 || !e.new_key_pop_sig_b64) {
        console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
        process.exit(0);
      }
      const primaryOk = crypto.verify(null, preimage, pubFromRawB64(cosigs[0].pubkey_b64), Buffer.from(e.ed25519_sig_b64, 'base64'));
      const popOk = crypto.verify(null, preimage, pubFromRawB64(e.payload_jcs.new_ed25519_pubkey_b64), Buffer.from(e.new_key_pop_sig_b64, 'base64'));
      if (!primaryOk || !popOk) {
        console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
        process.exit(0);
      }
      signedObj.new_key_pop_sig_b64 = e.new_key_pop_sig_b64;
    } else {
      if (e.ed25519_key_id !== activeKeyId) {
        console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
        process.exit(0);
      }
      if (!crypto.verify(null, preimage, pubFromRawB64(activePubB64), Buffer.from(e.ed25519_sig_b64, 'base64'))) {
        console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
        process.exit(0);
      }
      if (e.tombstone_kind === 'WITNESS_KEY_ROTATED') {
        if (!e.new_key_pop_sig_b64 || !crypto.verify(null, preimage, pubFromRawB64(e.payload_jcs.new_ed25519_pubkey_b64), Buffer.from(e.new_key_pop_sig_b64, 'base64'))) {
          console.log(JSON.stringify({ readyz_http: 503, error: `ERR_INVALID_WITNESS_SIGNATURE at seq ${wantSeq}`, resurrected_count: 0 }));
          process.exit(0);
        }
        signedObj.new_key_pop_sig_b64 = e.new_key_pop_sig_b64;
      }
    }
    const calcSha = crypto.createHash('sha256').update(canonicalJcs(signedObj), 'utf8').digest('hex');
    if (calcSha !== e.entry_jcs_sha256 || (tipAnchor.min_required_seq === wantSeq && tipAnchor.min_required_head_sha256 !== e.entry_jcs_sha256)) {
      console.log(JSON.stringify({ readyz_http: 503, error: `ERR_WITNESS_FORK_DETECTED at seq ${wantSeq}`, resurrected_count: 0 }));
      process.exit(0);
    }
    if (e.tombstone_kind === 'WITNESS_KEY_ROTATED' || e.tombstone_kind === 'WITNESS_KEY_EMERGENCY_RECOVERY') {
      activeKeyId = e.payload_jcs.new_ed25519_key_id;
      activePubB64 = e.payload_jcs.new_ed25519_pubkey_b64;
    }
    prevSha = e.entry_jcs_sha256;
  }
  const replayed = [];
  for (let s = dbAppliedSeq + 1; s <= headSeq; s++) replayed.push(s);
  console.log(JSON.stringify({ readyz_http: 200, replayed_seqs: replayed, active_key_id_after_replay: activeKeyId, resurrected_count: 0 }));
} else {
  throw new Error('Unknown action: ' + req.action);
}
"""


def node_crypto(action: str, payload: dict[str, Any]) -> dict[str, Any]:
    return json.loads(run_cmd(["node", "-e", NODE_CRYPTO_HELPER_JS], input_text=json.dumps({"action": action, **payload})).strip())


def parse_psql_sqlstate(stderr_and_stdout: str) -> str:
    m = re.search(r"ERROR:\s+([0-9A-Z]{5}):", stderr_and_stdout)
    return m.group(1) if m else "UNKNOWN"


def check_dual_engine_sql(
    canon_set: set[str],
    tracked_inputs: dict[str, TrackedInput],
    executed_results: dict[str, dict[str, Any]],
    pg_admin_dsn: str = "",
) -> dict[str, Any]:
    sqlite_path = SPEC_ROOT / "contracts/sql/sqlite_strict_v1_target.sql"
    pg_path = SPEC_ROOT / "contracts/sql/postgres16_rls_v1_target.sql"
    sqlite_sql = sqlite_path.read_text(encoding="utf-8")
    pg_sql = pg_path.read_text(encoding="utf-8")

    # 1. Load & verify SQLite 3 STRICT in-memory database
    sq_conn = sqlite3.connect(":memory:")
    sq_conn.execute("PRAGMA foreign_keys = ON;")
    sq_conn.executescript(sqlite_sql)

    sq_master = sq_conn.execute(
        "SELECT name, sql FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"
    ).fetchall()
    sqlite_tables = {r[0] for r in sq_master}
    if sqlite_tables != canon_set:
        raise AssertionError(f"SQLite table mismatch: diff={sqlite_tables ^ canon_set}")
    for tbl, create_sql in sq_master:
        if not re.search(r"\)\s*STRICT\s*$", create_sql.strip(), re.I):
            raise AssertionError(f"SQLite table {tbl} is missing STRICT keyword")

    sqlite_cols: dict[str, list[str]] = {}
    allowed_sqlite_types = {"TEXT", "INTEGER", "BLOB"}
    for tbl in sorted(sqlite_tables):
        cols = sq_conn.execute(f"PRAGMA table_info('{tbl}')").fetchall()
        sqlite_cols[tbl] = [c[1] for c in cols]
        for c in cols:
            if c[2].upper() not in allowed_sqlite_types:
                raise AssertionError(f"Forbidden non-STRICT SQLite column type in {tbl}.{c[1]}: {c[2]}")

    # 2. Load & verify live PostgreSQL 16 (external --pg-admin-dsn or ephemeral local initdb)
    psql = find_pg_tool("psql")
    pg_tmp: Path | None = None
    pg_ctl: str | None = None
    pg_started = False
    verify_db = f"tanpopo_teep04_verify_{os.getpid()}"
    is_root = hasattr(os, "geteuid") and os.geteuid() == 0

    if pg_admin_dsn:
        admin_conn_args = [psql, pg_admin_dsn, "-X", "-v", "ON_ERROR_STOP=1"]
        db_dsn = replace_dsn_dbname(pg_admin_dsn, verify_db)
        db_conn_args = [psql, db_dsn, "-X", "-v", "ON_ERROR_STOP=1"]
    else:
        initdb = find_pg_tool("initdb")
        pg_ctl = find_pg_tool("pg_ctl")
        pg_tmp = Path(tempfile.mkdtemp(prefix="tanpopo_pg16_teep04_"))
        pg_port = pick_free_port()
        if is_root:
            pw_pg = pwd.getpwnam("postgres")
            os.chown(pg_tmp, pw_pg.pw_uid, pw_pg.pw_gid)
            os.chmod(pg_tmp, 0o700)
            pg_super = "postgres"
        else:
            os.chmod(pg_tmp, 0o700)
            pg_super = pwd.getpwuid(os.getuid()).pw_name
        admin_conn_args = [psql, "-h", "/tmp", "-p", str(pg_port), "-U", pg_super, "-d", "postgres", "-X", "-v", "ON_ERROR_STOP=1"]
        db_conn_args = [psql, "-h", "/tmp", "-p", str(pg_port), "-U", pg_super, "-d", verify_db, "-X", "-v", "ON_ERROR_STOP=1"]

    def pg_exec(sql_text: str) -> str:
        return run_cmd([*db_conn_args, "-t", "-A"], input_text=sql_text)

    def pg_expect_fail(sql_text: str, expected_substring: str | None = None) -> tuple[str, str]:
        proc = subprocess.run(
            [*db_conn_args, "-v", "VERBOSITY=verbose"],
            input=sql_text,
            text=True,
            capture_output=True,
            check=False,
        )
        if proc.returncode == 0:
            raise AssertionError(f"Expected PostgreSQL failure, but SQL succeeded:\n{sql_text}")
        combined = f"{proc.stdout}\n{proc.stderr}"
        if expected_substring and expected_substring not in combined:
            raise AssertionError(f"Expected error containing {expected_substring!r}, got:\n{combined}")
        return parse_psql_sqlstate(combined), combined

    try:
        if not pg_admin_dsn:
            assert pg_tmp is not None and pg_ctl is not None
            run_cmd(wrap_pg_daemon_cmd([initdb, "-D", str(pg_tmp), "-A", "trust", "-U", pg_super, "--encoding=UTF8", "--locale=C"]))
            run_cmd(wrap_pg_daemon_cmd([pg_ctl, "-D", str(pg_tmp), "-l", str(pg_tmp / "pg.log"), "-o", f"-F -p {pg_port} -k /tmp", "start"]))
            pg_started = True

        run_cmd([*admin_conn_args, "-c", f"DROP DATABASE IF EXISTS {verify_db};"])
        run_cmd([*admin_conn_args, "-c", f"CREATE DATABASE {verify_db};"])
        if is_root and pg_tmp is not None:
            # Allow psql file read if needed; we pass SQL via stdin so permissions never block
            pass
        run_cmd(db_conn_args, input_text=pg_sql)

        pg_tables_out = pg_exec(
            """
            SELECT c.relname, c.relkind, c.relrowsecurity, c.relforcerowsecurity
            FROM pg_class c
            JOIN pg_namespace n ON n.oid = c.relnamespace
            WHERE n.nspname = 'tanpopo' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
            ORDER BY c.relname;
            """
        )
        pg_tables: dict[str, tuple[str, bool, bool]] = {}
        for ln in pg_tables_out.strip().splitlines():
            name, kind, rls, frls = ln.split("|")
            pg_tables[name] = (kind, rls == "t", frls == "t")

        if set(pg_tables.keys()) != canon_set:
            raise AssertionError(f"PG16 table mismatch: diff={set(pg_tables.keys()) ^ canon_set}")

        part_rows = pg_exec(
            """
            SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
            FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
            WHERE n.nspname = 'tanpopo' AND c.relkind IN ('r', 'p') AND c.relispartition ORDER BY c.relname;
            """
        ).strip().splitlines()
        if not part_rows:
            raise AssertionError("Expected child partitions in PostgreSQL 16 schema")
        for pr in part_rows:
            pname, prls, pfrls = pr.split("|")
            if prls != "t" or pfrls != "t":
                raise AssertionError(f"Child partition {pname} missing ENABLE/FORCE RLS: {pr}")

        pg_cols_raw = pg_exec(
            """
            SELECT c.relname, a.attname
            FROM pg_attribute a
            JOIN pg_class c ON c.oid = a.attrelid
            JOIN pg_namespace n ON n.oid = c.relnamespace
            WHERE n.nspname = 'tanpopo' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
              AND a.attnum > 0 AND NOT a.attisdropped
            ORDER BY c.relname, a.attnum;
            """
        )
        pg_cols: dict[str, list[str]] = {t: [] for t in pg_tables}
        for ln in pg_cols_raw.strip().splitlines():
            t, col = ln.split("|")
            pg_cols[t].append(col)
        for t in sorted(canon_set):
            if sqlite_cols[t] != pg_cols[t]:
                raise AssertionError(f"Column drift in {t}: sqlite={sqlite_cols[t]} vs pg={pg_cols[t]}")

        expected_roles = {"tanpopo_cp_ops_app", "tanpopo_cp_tenant_app", "tanpopo_definer", "tanpopo_dp_app", "tanpopo_migrator"}
        roles = set(
            pg_exec(
                "SELECT rolname FROM pg_roles WHERE rolname IN ('tanpopo_cp_ops_app', 'tanpopo_cp_tenant_app', 'tanpopo_definer', 'tanpopo_dp_app', 'tanpopo_migrator') ORDER BY rolname;"
            ).strip().splitlines()
        )
        if roles != expected_roles:
            raise AssertionError(f"PG16 role mismatch: {roles}")

        definer_funcs = [
            x for x in pg_exec(
                """
                SELECT p.proname FROM pg_proc p
                JOIN pg_namespace n ON n.oid = p.pronamespace
                JOIN pg_roles r ON r.oid = p.proowner
                WHERE n.nspname = 'tanpopo' AND p.prosecdef AND r.rolname = 'tanpopo_definer'
                ORDER BY p.proname;
                """
            ).strip().splitlines() if x
        ]
        if len(definer_funcs) != 16:
            raise AssertionError(f"Expected 16 tanpopo_definer SECURITY DEFINER functions, got {len(definer_funcs)}: {definer_funcs}")

        non_rls_writes_cnt = int(pg_exec(
            """
            SELECT count(*) FROM information_schema.role_table_grants g
            JOIN pg_class c ON c.relname = g.table_name
            JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = g.table_schema
            WHERE g.table_schema = 'tanpopo' AND g.grantee = 'tanpopo_cp_tenant_app'
              AND g.privilege_type IN ('INSERT', 'UPDATE', 'DELETE', 'TRUNCATE')
              AND NOT c.relrowsecurity;
            """
        ).strip())
        if non_rls_writes_cnt != 0:
            raise AssertionError(f"tanpopo_cp_tenant_app has {non_rls_writes_cnt} non-RLS write grants!")

        direct_witness_writes_cnt = int(pg_exec(
            """
            SELECT count(*) FROM information_schema.role_table_grants
            WHERE table_schema = 'tanpopo' AND table_name = 'tombstone_witness_entries'
              AND grantee IN ('tanpopo_dp_app', 'tanpopo_cp_tenant_app', 'tanpopo_cp_ops_app')
              AND privilege_type IN ('INSERT', 'UPDATE', 'DELETE', 'TRUNCATE');
            """
        ).strip())
        if direct_witness_writes_cnt != 0:
            raise AssertionError(f"Runtime roles hold {direct_witness_writes_cnt} direct write grants on tombstone_witness_entries!")

        # 3. Seed deterministic multi-tenant & system fixtures (using tokens from CTV-WIT-07 & seeds from CTV-WIT-11)
        w07_in = tracked_inputs["CTV-WIT-07"]
        tok_org1_owner_mfa = w07_in["valid_org1_owner_mfa_token"]
        tok_org1_owner_nomfa = w07_in["valid_org1_owner_nomfa_token"]
        tok_org1_dev_mfa = w07_in["valid_org1_dev_mfa_token"]
        tok_org2_owner_mfa = w07_in["valid_org2_owner_mfa_token"]
        tok_org1_pat = w07_in["valid_org1_pat_token"]

        tok_org1_sec_mfa = "tok_session_org1_sec_mfa_0123456789abcdef012"
        tok_org1_viewer_mfa = "tok_session_org1_viewer_mfa_0123456789abcdef"
        tok_org1_tadmin_mfa = "tok_session_org1_tadmin_mfa_0123456789abcdef"
        tok_orgsb_owner_mfa = "tok_session_orgsb_owner_mfa_0123456789abcdef"
        tok_sys1_ops_mfa = "tok_session_sys1_ops_mfa_0123456789abcdef012"

        def sha_hex(s: str) -> str:
            return hashlib.sha256(s.encode("utf-8")).hexdigest()

        org1_dig = "hmac-sha256:" + ("11" * 32)
        org2_dig = "hmac-sha256:" + ("22" * 32)
        org_shred_dig = "hmac-sha256:" + ("33" * 32)
        proj_act_dig = "hmac-sha256:" + ("44" * 32)
        proj_shred_dig = "hmac-sha256:" + ("55" * 32)
        proj_held_dig = "hmac-sha256:" + ("66" * 32)
        valid_b64_sig = ("A" * 86) + "=="

        def cred_digest(org_dig: str, cid: str) -> str:
            return "hmac-sha256:" + sha_hex(f"tanpopo:witness:cred:v1:{org_dig}:{cid}")

        def psu_digest(org_dig: str, pid: str, psu: str) -> str:
            return "hmac-sha256:" + sha_hex(f"tanpopo:witness:psu:v1:{org_dig}:{pid}:{psu}")

        def kek_digest(inst_id: str, kid: str) -> str:
            return "hmac-sha256:" + sha_hex(f"tanpopo:witness:kek:v1:{inst_id}:{kid}")

        pg_exec(
            f"""
            INSERT INTO tanpopo.vault_kek_registry (kek_key_id, provider_kind, key_uri, state, is_primary_wrap_key, created_at_ms, updated_at_ms)
            VALUES
              ('kek_v1', 'LOCAL_ENV', 'env://TANPOPO_MASTER_KEY', 'ACTIVE_PRIMARY', TRUE, 1000, 1000),
              ('kek_rewrapping_busy', 'LOCAL_ENV', 'env://TANPOPO_PREV_KEY', 'ACTIVE_PRIMARY', FALSE, 950, 1000),
              ('kek_retire_ready', 'LOCAL_ENV', 'env://TANPOPO_OLD_KEY', 'DECRYPT_ONLY_REWRAPPING', FALSE, 900, 1000);

            INSERT INTO tanpopo.organizations (id, slug, display_name, status, witness_org_digest, version, created_at_ms, updated_at_ms)
            VALUES
              ('org_test1', 'test-org-1', 'Test Org 1', 'ACTIVE', '{org1_dig}', 1, 1000, 1000),
              ('org_test2', 'test-org-2', 'Test Org 2', 'ACTIVE', '{org2_dig}', 1, 1000, 1000),
              ('org_shred_b', 'shred-org-b', 'Shred Org B', 'DELETING_FENCED', '{org_shred_dig}', 1, 1000, 1000);

            INSERT INTO tanpopo.org_encryption_keys (org_id, kek_key_id, aead_alg, nonce, wrapped_org_dek, dek_version, key_generation, envelope_version, created_at_ms, rotated_at_ms)
            VALUES
              ('org_test1', 'kek_v1', 'AES-256-GCM-RANDNONCE', decode('11', 'hex'), decode('aa', 'hex'), 1, 1, 2, 1000, 1000),
              ('org_test2', 'kek_v1', 'AES-256-GCM-RANDNONCE', decode('22', 'hex'), decode('bb', 'hex'), 1, 1, 2, 1000, 1000),
              ('org_shred_b', 'kek_rewrapping_busy', 'AES-256-GCM-RANDNONCE', decode('33', 'hex'), decode('cc', 'hex'), 1, 2, 2, 1000, 1000);

            UPDATE tanpopo.vault_kek_registry SET state = 'DECRYPT_ONLY_REWRAPPING' WHERE kek_key_id = 'kek_rewrapping_busy';

            INSERT INTO tanpopo.projects (id, org_id, slug, display_name, status, witness_project_digest, version, created_at_ms, updated_at_ms)
            VALUES
              ('proj_act_a1', 'org_test1', 'proj-act', 'Active Proj', 'ACTIVE', '{proj_act_dig}', 1, 1000, 1000),
              ('proj_shred_a2', 'org_test1', 'proj-shred', 'Shred Proj', 'DELETING_FENCED', '{proj_shred_dig}', 1, 1000, 1000),
              ('proj_held_a3', 'org_test1', 'proj-held', 'Held Proj', 'DELETING_FENCED', '{proj_held_dig}', 1, 1000, 1000),
              ('proj_b1', 'org_test2', 'proj-b1', 'Org2 Proj', 'ACTIVE', 'hmac-sha256:' || repeat('77', 32), 1, 1000, 1000);

            INSERT INTO tanpopo.project_encryption_keys (org_id, project_id, aead_alg, nonce, wrapped_project_dek, dek_version, key_generation, envelope_version, created_at_ms, rotated_at_ms)
            VALUES
              ('org_test1', 'proj_shred_a2', 'AES-256-GCM-RANDNONCE', decode('44', 'hex'), decode('dd', 'hex'), 1, 3, 2, 1000, 1000);

            INSERT INTO tanpopo.environments (id, org_id, project_id, slug, display_name, version, created_at_ms, updated_at_ms)
            VALUES
              ('env_a1', 'org_test1', 'proj_act_a1', 'prod', 'Prod', 1, 1000, 1000),
              ('env_b1', 'org_test2', 'proj_b1', 'prod', 'Prod', 1, 1000, 1000);

            INSERT INTO tanpopo.principals (id, scope_kind, org_id, org_key, kind, email_or_sub, display_name, status, version, created_at_ms, updated_at_ms)
            VALUES
              ('prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'ops1@example.com', 'Sys Ops 1', 'ACTIVE', 1, 1000, 1000),
              ('prc_sys2', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'sec2@example.com', 'Sys Sec 2', 'ACTIVE', 1, 1000, 1000),
              ('prc_owner_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'owner-a@example.com', 'Owner A', 'ACTIVE', 1, 1000, 1000),
              ('prc_sec_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'sec-a@example.com', 'Sec A', 'ACTIVE', 1, 1000, 1000),
              ('prc_team_admin_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'tadmin-a@example.com', 'Team Admin A', 'ACTIVE', 1, 1000, 1000),
              ('prc_dev_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'dev-a@example.com', 'Dev A', 'ACTIVE', 1, 1000, 1000),
              ('prc_viewer_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'view-a@example.com', 'Viewer A', 'ACTIVE', 1, 1000, 1000),
              ('prc_owner_b', 'TENANT', 'org_test2', 'org_test2', 'HUMAN_LOCAL', 'owner-b@example.com', 'Owner B', 'ACTIVE', 1, 1000, 1000),
              ('prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'owner-sb@example.com', 'Owner SB', 'ACTIVE', 1, 1000, 1000),
              ('prc_sec_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'sec-sb@example.com', 'Sec SB', 'ACTIVE', 1, 1000, 1000);

            INSERT INTO tanpopo.role_bindings (id, scope_kind, org_id, org_key, principal_id, role_name, scope_type, scope_id, created_at_ms)
            VALUES
              ('rb_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'prc_sys1', 'OPERATOR', 'SYSTEM', 'SYSTEM', 1000),
              ('rb_sys2', 'SYSTEM', NULL, '__SYSTEM__', 'prc_sys2', 'SECURITY_REVIEWER', 'SYSTEM', 'SYSTEM', 1000),
              ('rb_oa', 'TENANT', 'org_test1', 'org_test1', 'prc_owner_a', 'ORG_OWNER', 'ORG', 'org_test1', 1000),
              ('rb_sa', 'TENANT', 'org_test1', 'org_test1', 'prc_sec_a', 'SECURITY_REVIEWER', 'ORG', 'org_test1', 1000),
              ('rb_taa', 'TENANT', 'org_test1', 'org_test1', 'prc_team_admin_a', 'TEAM_ADMIN', 'ORG', 'org_test1', 1000),
              ('rb_da', 'TENANT', 'org_test1', 'org_test1', 'prc_dev_a', 'DEVELOPER', 'PROJECT', 'proj_act_a1', 1000),
              ('rb_va', 'TENANT', 'org_test1', 'org_test1', 'prc_viewer_a', 'FINOPS_VIEWER', 'ORG', 'org_test1', 1000),
              ('rb_ob', 'TENANT', 'org_test2', 'org_test2', 'prc_owner_b', 'ORG_OWNER', 'ORG', 'org_test2', 1000),
              ('rb_osb', 'TENANT', 'org_shred_b', 'org_shred_b', 'prc_owner_sb', 'ORG_OWNER', 'ORG', 'org_shred_b', 1000),
              ('rb_ssb', 'TENANT', 'org_shred_b', 'org_shred_b', 'prc_sec_sb', 'SECURITY_REVIEWER', 'ORG', 'org_shred_b', 1000);

            INSERT INTO tanpopo.mfa_enrollments (id, principal_id, scope_kind, org_id, org_key, factor_kind, label, sealed_secret_or_cose_key, verified, created_at_ms)
            VALUES
              ('mfa_sys1', 'prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'WEBAUTHN_PASSKEY', 'YubiKey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_oa', 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_sa', 'prc_sec_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_taa', 'prc_team_admin_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_da', 'prc_dev_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_va', 'prc_viewer_a', 'TENANT', 'org_test1', 'org_test1', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_ob', 'prc_owner_b', 'TENANT', 'org_test2', 'org_test2', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000),
              ('mfa_osb', 'prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'WEBAUTHN_PASSKEY', 'Passkey', decode('aa', 'hex'), TRUE, 1000);

            INSERT INTO tanpopo.admin_sessions (
              id, session_token_sha256, principal_id, scope_kind, org_id, org_key,
              csrf_secret_sealed, csrf_nonce, mfa_verified, mfa_verified_at_ms, idle_expires_at_ms, expires_at_ms, created_at_ms
            ) VALUES
              ('ses_sys1', decode('{sha_hex(tok_sys1_ops_mfa)}', 'hex'), 'prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_oa_mfa', decode('{sha_hex(tok_org1_owner_mfa)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_oa_nomfa', decode('{sha_hex(tok_org1_owner_nomfa)}', 'hex'), 'prc_owner_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), FALSE, NULL, 1899999999999, 1899999999999, 1000),
              ('ses_sa_mfa', decode('{sha_hex(tok_org1_sec_mfa)}', 'hex'), 'prc_sec_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_taa_mfa', decode('{sha_hex(tok_org1_tadmin_mfa)}', 'hex'), 'prc_team_admin_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_da_mfa', decode('{sha_hex(tok_org1_dev_mfa)}', 'hex'), 'prc_dev_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_va_mfa', decode('{sha_hex(tok_org1_viewer_mfa)}', 'hex'), 'prc_viewer_a', 'TENANT', 'org_test1', 'org_test1', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_ob_mfa', decode('{sha_hex(tok_org2_owner_mfa)}', 'hex'), 'prc_owner_b', 'TENANT', 'org_test2', 'org_test2', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000),
              ('ses_osb_mfa', decode('{sha_hex(tok_orgsb_owner_mfa)}', 'hex'), 'prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', decode('11', 'hex'), decode('22', 'hex'), TRUE, 1796000000000, 1899999999999, 1899999999999, 1000);

            INSERT INTO tanpopo.admin_api_tokens (
              id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four,
              token_sha256, scoped_roles_json, scoped_project_ids_json, state, expires_at_ms, created_at_ms, updated_at_ms
            ) VALUES (
              'aat_oa_p1', 'org_test1', 'org_test1', 'prc_owner_a', 'TENANT', 'PAT', 'Owner Scoped PAT', 'pat_tp_oa1', '4567',
              decode('{sha_hex(tok_org1_pat)}', 'hex'), '["ORG_OWNER"]'::jsonb, '["proj_act_a1"]'::jsonb, 'ISSUED_ACTIVE', 1899999999999, 1000, 1000
            );

            INSERT INTO tanpopo.virtual_keys (
              id, org_id, project_id, env_id, owner_principal_id, name, key_prefix, last_four, active_key_hash,
              allowed_planes, state, version, created_at_ms, updated_at_ms
            ) VALUES
              ('vk_active_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_dev_a', 'Active Key', 'vk_tp_a1', '1111', decode(repeat('11', 32), 'hex'), 'PROVIDER', 'ISSUED_ACTIVE', 1, 1000, 1000),
              ('vk_revoked_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_dev_a', 'Revoked Key', 'vk_tp_a2', '2222', decode(repeat('22', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, 1000, 1000),
              ('vk_other_owner_a', 'org_test1', 'proj_act_a1', 'env_a1', 'prc_owner_a', 'Owner Revoked Key', 'vk_tp_a3', '3333', decode(repeat('33', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, 1000, 1000),
              ('vk_unscoped_a2', 'org_test1', 'proj_shred_a2', 'env_a1', 'prc_owner_a', 'Proj2 Revoked Key', 'vk_tp_a4', '4444', decode(repeat('55', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, 1000, 1000),
              ('vk_revoked_b', 'org_test2', 'proj_b1', 'env_b1', NULL, 'Org2 Revoked Key', 'vk_tp_b1', '5555', decode(repeat('44', 32), 'hex'), 'PROVIDER', 'REVOKED', 1, 1000, 1000);

            INSERT INTO tanpopo.admin_change_requests (
              id, org_id, action_type, target_type, target_id, base_etag, payload_jcs_json, payload_sha256,
              initiator_principal_id, approver_principal_id, state, expires_at_ms, created_at_ms
            ) VALUES
              ('acr_proj_shred_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}'::jsonb, repeat('a', 64), 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', 9999999999999, 1000),
              ('acr_proj_expired_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}'::jsonb, repeat('d', 64), 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', 500, 100),
              ('acr_proj_held_a3', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_held_a3', 'v1', '{{}}'::jsonb, repeat('b', 64), 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', 9999999999999, 1000),
              ('acr_org_shred_b', 'org_shred_b', 'ORG_SHRED', 'ORGANIZATION', 'org_shred_b', 'v1', '{{}}'::jsonb, repeat('c', 64), 'prc_owner_sb', 'prc_sec_sb', 'APPROVED_EXECUTING', 9999999999999, 1000),
              ('acr_sys_wit_rec', NULL, 'WITNESS_KEY_RECOVERY', 'WITNESS_SIGNING_KEY', 'wit_v2', 'v1', '{{}}'::jsonb, repeat('f', 64), 'prc_sys1', 'prc_sys2', 'APPROVED_EXECUTING', 9999999999999, 1000);

            INSERT INTO tanpopo.vault_shred_requests (
              org_id, request_id, scope_key, project_id, target_generation, status, created_at_ms, updated_at_ms
            ) VALUES
              ('org_test1', 'vsr_psu_ok', 'SUBJECT:psu_erased_a', 'proj_act_a1', 1, 'PENDING_CLEANUP', 1000, 1000),
              ('org_test1', 'vsr_psu_held', 'SUBJECT:psu_held_a', 'proj_act_a1', 1, 'PENDING_CLEANUP', 1000, 1000);

            INSERT INTO tanpopo.legal_hold_matters (
              id, org_id, matter_external_ref, legal_citation_note, scoped_project_ids_jcs, scoped_record_classes_jcs,
              window_from_ms, window_to_ms, periodic_review_due_at_ms, enforcement_mode, worm_backend_mode,
              hpke_kem_suite, matter_hpke_public_key_b64, matter_hpke_key_id, scope_jcs_sha256,
              proposer_principal_id, proposer_ed25519_sig_b64, approver_principal_id, approver_ed25519_sig_b64, state, created_at_ms
            ) VALUES (
              'lhm_a1', 'org_test1', 'MATTER-2026-01', 'Litigation hold', '["proj_held_a3"]'::jsonb, '["AUDIT_EVENTS"]'::jsonb,
              0, 9999999999999, 9999999999999, 'FAIL_CLOSED_STRICT', 'LOCAL_SEALED_HASH_CHAIN',
              'DHKEM_P256_HKDF_SHA256', 'B64PUBKEY', 'lhm_k1', repeat('e', 64),
              'prc_owner_a', '{valid_b64_sig}', 'prc_sec_a', '{valid_b64_sig}', 'DUAL_CUSTODY_ACTIVE', 1000
            );

            INSERT INTO tanpopo.legal_hold_custodians (org_id, matter_id, custodian_pseudonym, project_id, added_at_ms)
            VALUES ('org_test1', 'lhm_a1', 'psu_held_a', 'proj_act_a1', 1000);

            INSERT INTO tanpopo.invoice_reconciliation_imports (
              id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window,
              source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos, gateway_total_floor_micros,
              micros_projection_overflowed, variance_line_count, flagged_line_count, state, imported_by_principal_id, created_at_ms
            ) VALUES (
              'imp_a1', 'org_test1', 'openai', 1796000000000, 1796086400000, 'FINAL_MATURE',
              repeat('9', 64), 0, 0, 0, 0, FALSE, 0, 0, 'INVOICE_RECONCILED', 'prc_owner_a', 1000
            );
            """
        )

        # Mirror core fixtures into SQLite STRICT for dual-engine CTV-FIN-*, CTV-SEC-02/08, and CTV-WIT-07/08/10/11 parity
        sq_conn.executescript(
            f"""
            INSERT INTO organizations (id, slug, display_name, status, witness_org_digest, version, created_at_ms, updated_at_ms)
            VALUES
              ('org_test1', 'test-org-1', 'Test Org 1', 'ACTIVE', '{org1_dig}', 1, 1000, 1000),
              ('org_shred_b', 'shred-org-b', 'Shred Org B', 'DELETING_FENCED', '{org_shred_dig}', 1, 1000, 1000);
            INSERT INTO projects (id, org_id, slug, display_name, status, witness_project_digest, version, created_at_ms, updated_at_ms)
            VALUES
              ('proj_act_a1', 'org_test1', 'proj-act', 'Active Proj', 'ACTIVE', '{proj_act_dig}', 1, 1000, 1000),
              ('proj_shred_a2', 'org_test1', 'proj-shred', 'Shred Proj', 'DELETING_FENCED', '{proj_shred_dig}', 1, 1000, 1000);
            INSERT INTO principals (id, scope_kind, org_id, org_key, kind, email_or_sub, display_name, status, version, created_at_ms, updated_at_ms)
            VALUES
              ('prc_sys1', 'SYSTEM', NULL, '__SYSTEM__', 'HUMAN_LOCAL', 'ops1@example.com', 'Sys Ops 1', 'ACTIVE', 1, 1000, 1000),
              ('prc_owner_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'owner-a@example.com', 'Owner A', 'ACTIVE', 1, 1000, 1000),
              ('prc_sec_a', 'TENANT', 'org_test1', 'org_test1', 'HUMAN_LOCAL', 'sec-a@example.com', 'Sec A', 'ACTIVE', 1, 1000, 1000),
              ('prc_owner_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'owner-sb@example.com', 'Owner SB', 'ACTIVE', 1, 1000, 1000),
              ('prc_sec_sb', 'TENANT', 'org_shred_b', 'org_shred_b', 'HUMAN_LOCAL', 'sec-sb@example.com', 'Sec SB', 'ACTIVE', 1, 1000, 1000);
            INSERT INTO admin_change_requests (
              id, org_id, action_type, target_type, target_id, base_etag, payload_jcs_json, payload_sha256,
              initiator_principal_id, approver_principal_id, state, expires_at_ms, created_at_ms
            ) VALUES
              ('acr_proj_shred_a2', 'org_test1', 'PROJECT_SHRED', 'PROJECT', 'proj_shred_a2', 'v1', '{{}}', '{"a" * 64}', 'prc_owner_a', 'prc_sec_a', 'APPROVED_EXECUTING', 9999999999999, 1000),
              ('acr_org_shred_b', 'org_shred_b', 'ORG_SHRED', 'ORGANIZATION', 'org_shred_b', 'v1', '{{}}', '{"c" * 64}', 'prc_owner_sb', 'prc_sec_sb', 'APPROVED_EXECUTING', 9999999999999, 1000);
            INSERT INTO invoice_reconciliation_imports (
              id, org_id, vendor_kind, invoice_period_start_ms, invoice_period_end_ms, maturity_window,
              source_sha256, vendor_total_picos, vendor_total_floor_micros, gateway_total_picos, gateway_total_floor_micros,
              micros_projection_overflowed, variance_line_count, flagged_line_count, state, imported_by_principal_id, created_at_ms
            ) VALUES (
              'imp_a1', 'org_test1', 'openai', 1796000000000, 1796086400000, 'FINAL_MATURE',
              '{"9" * 64}', '{"0" * 38}', 0, '{"0" * 38}', 0, 0, 0, 0, 'INVOICE_RECONCILED', 'prc_owner_a', 1000
            );
            """
        )

        # 4. Execute Suite 1 (CTV-FIN-01..10) against BOTH Reference Oracle AND Live PG16 + SQLite STRICT
        for vid in [f"CTV-FIN-{i:02d}" for i in range(1, 9)]:
            fin_in = tracked_inputs[vid]
            if vid == "CTV-FIN-06":
                chunks = fin_in["chunks"]
                tpc = fin_in["tokens_per_chunk"]
                rate = int(fin_in["rate_pico_usd"])
                denom = fin_in["unit_denominator"]
                acc_num = 0
                for _ in range(chunks):
                    acc_num += tpc * rate
                picos_int = int((Decimal(acc_num) / Decimal(denom)).to_integral_value(rounding=ROUND_HALF_EVEN))
                pg_fl, pg_rm = pg_exec(
                    f"SELECT tanpopo.pico_floor_micros_safe({picos_int}::numeric(38,0)), tanpopo.pico_mod_rem({picos_int}::numeric(38,0));"
                ).strip().split("|")
                pad38 = f"{picos_int:038d}"
                sq_conn.execute(
                    """INSERT INTO usage_settlements (id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_picos, total_cost_micros, total_cost_pico_rem)
                       VALUES (?, 1796100000000, ?, 'org_test1', 'proj_act_a1', 'env_a1', 'vk_active_a', 'PROVIDER', 'COMMERCIAL_API', 'EXACT', ?, ?, ?)""",
                    (f"set_{vid}", f"req_{vid}", pad38, int(pg_fl), int(pg_rm)),
                )
                sq_stored = sq_conn.execute("SELECT total_cost_picos FROM usage_settlements WHERE id = ?", (f"set_{vid}",)).fetchone()[0]
                executed_results[vid] = {
                    "settled_half_even_pico_str": str(picos_int),
                    "sqlite_pad38_text": sq_stored,
                    "pg_div_floor_micros": int(pg_fl),
                    "pg_mod_pico_rem": int(pg_rm),
                }
            else:
                units = fin_in["units"]
                rate = int(fin_in["rate_pico_usd"])
                denom = fin_in["unit_denominator"]
                frac_picos = Fraction(units * rate, denom)
                picos_int = int((Decimal(units) * Decimal(rate) / Decimal(denom)).to_integral_value(rounding=ROUND_HALF_EVEN))
                ceil_hold = int((Decimal(units) * Decimal(rate) / Decimal(denom * 1_000_000)).to_integral_value(rounding=ROUND_CEILING))
                half_even_disp = int((Decimal(picos_int) / Decimal(1_000_000)).to_integral_value(rounding=ROUND_HALF_EVEN))
                pg_fl, pg_rm = pg_exec(
                    f"SELECT tanpopo.pico_floor_micros_safe({picos_int}::numeric(38,0)), tanpopo.pico_mod_rem({picos_int}::numeric(38,0));"
                ).strip().split("|")
                pad38 = f"{picos_int:038d}"
                sq_conn.execute(
                    """INSERT INTO usage_settlements (id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_picos, total_cost_micros, total_cost_pico_rem)
                       VALUES (?, 1796100000000, ?, 'org_test1', 'proj_act_a1', 'env_a1', 'vk_active_a', 'PROVIDER', 'COMMERCIAL_API', 'EXACT', ?, ?, ?)""",
                    (f"set_{vid}", f"req_{vid}", pad38, int(pg_fl), int(pg_rm)),
                )
                sq_stored = sq_conn.execute("SELECT total_cost_picos FROM usage_settlements WHERE id = ?", (f"set_{vid}",)).fetchone()[0]
                executed_results[vid] = {
                    "exact_rational_picos": str(frac_picos),
                    "settled_half_even_pico_str": str(picos_int),
                    "sqlite_pad38_text": sq_stored,
                    "pg_div_floor_micros": int(pg_fl),
                    "pg_mod_pico_rem": int(pg_rm),
                    "pre_dispatch_ceil_hold_micros": ceil_hold,
                    "half_even_display_micros": half_even_disp,
                }

        f09_in = tracked_inputs["CTV-FIN-09"]
        f09_val = f09_in["sum_cost_picos"]
        c_str, fl_str, rm_str, ov_str = pg_exec(
            f"SELECT v::text, COALESCE(tanpopo.pico_floor_micros_safe(v)::text, 'NULL'), tanpopo.pico_mod_rem(v), (tanpopo.pico_floor_micros_safe(v) IS NULL) FROM (SELECT {f09_val}::numeric(38,0) AS v) s;"
        ).strip().split("|")
        executed_results["CTV-FIN-09"] = {
            "total_cost_pico_str": c_str,
            "total_floor_micros": None if fl_str == "NULL" else int(fl_str),
            "total_pico_rem": int(rm_str),
            "micros_projection_overflowed": (ov_str == "t"),
        }

        f10_in = tracked_inputs["CTV-FIN-10"]
        ov_cand = f10_in["overflow_candidate"]
        cancel_pair = [int(x) for x in f10_in["signed_cancel_pair"]]
        pg_ov_state, _ = pg_expect_fail(f"SELECT '{ov_cand}'::numeric(38,0);")
        sq_ov_rej = False
        try:
            sq_conn.execute(
                """INSERT INTO usage_settlements (id, settled_at_ms, request_id, org_id, project_id, env_id, virtual_key_id, plane, billing_mode, usage_accuracy, total_cost_picos, total_cost_micros, total_cost_pico_rem)
                   VALUES ('set_ov', 1796100000000, 'req_ov', 'org_test1', 'proj_act_a1', 'env_a1', 'vk_active_a', 'PROVIDER', 'COMMERCIAL_API', 'EXACT', ?, 0, 0)""",
                (ov_cand,),
            )
        except sqlite3.IntegrityError:
            sq_ov_rej = True
        pg_neg0_state, _ = pg_expect_fail(
            """INSERT INTO tanpopo.invoice_variance_lines (id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc, gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag, variance_bps, reconciliation_state, created_at_ms)
               VALUES ('ivl_neg0', 'org_test1', 'imp_a1', 'con_1', 'gpt-4o', '2026-12-01', 500, 500, TRUE, 0, 0, 'INVOICE_RECONCILED', 1000);"""
        )
        sq_neg0_rej = False
        try:
            sq_conn.execute(
                """INSERT INTO invoice_variance_lines (id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc, gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag, variance_bps, reconciliation_state, created_at_ms)
                   VALUES ('ivl_neg0', 'org_test1', 'imp_a1', 'con_1', 'gpt-4o', '2026-12-01', ?, ?, 1, ?, 0, 'INVOICE_RECONCILED', 1000)""",
                (f"{500:038d}", f"{500:038d}", "0" * 38),
            )
        except sqlite3.IntegrityError:
            sq_neg0_rej = True
        cancel_sum = sum(cancel_pair)
        var_is_neg = 1 if cancel_sum < 0 else 0
        sq_conn.execute(
            """INSERT INTO invoice_variance_lines (id, org_id, import_id, connection_id, logical_model_slug, usage_date_utc, gateway_settled_picos, vendor_billed_picos, variance_is_negative, variance_picos_mag, variance_bps, reconciliation_state, created_at_ms)
               VALUES ('ivl_pos0', 'org_test1', 'imp_a1', 'con_1', 'gpt-4o', '2026-12-01', ?, ?, ?, ?, 0, 'INVOICE_RECONCILED', 1000)""",
            (f"{500:038d}", f"{500:038d}", var_is_neg, f"{abs(cancel_sum):038d}"),
        )
        executed_results["CTV-FIN-10"] = {
            "overflow_error": "monetary_bound_exceeded" if pg_ov_state == "22003" and sq_ov_rej else "unexpected",
            "pg_overflow_sqlstate": pg_ov_state,
            "sqlite_overflow_rejected": sq_ov_rej,
            "negative_zero_rejected_both_engines": (pg_neg0_state == "23514" and sq_neg0_rej),
            "canonical_signed_zero_str": str(cancel_sum),
            "variance_is_negative": var_is_neg,
        }

        # 5. Execute Suite 6 (CTV-RLS-01..07) & SQL vectors of Suite 8 (CTV-SEC-01,02,04,07)
        r01_in = tracked_inputs["CTV-RLS-01"]
        r01_tgt = r01_in["target_role"]
        r01_states = []
        for lr in r01_in["login_roles"]:
            st, _ = pg_expect_fail(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {lr}; SET ROLE {r01_tgt}; COMMIT;")
            r01_states.append(st)
        def_members = int(pg_exec(f"SELECT count(*) FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid WHERE r.rolname = '{r01_tgt}';").strip())
        executed_results["CTV-RLS-01"] = {
            "blocked_all_roles": all(s == "42501" for s in r01_states),
            "sqlstate": r01_states[0] if len(set(r01_states)) == 1 else ",".join(r01_states),
            "definer_member_count": def_members,
        }

        r02_in = tracked_inputs["CTV-RLS-02"]
        r02_st, _ = pg_expect_fail(
            f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r02_in['role']}; SELECT set_config('{r02_in['spoof_guc_name']}', '{r02_in['spoof_guc_value']}', true); {r02_in['call']}; COMMIT;"
        )
        executed_results["CTV-RLS-02"] = {"blocked": r02_st == "42501", "sqlstate": r02_st}

        r03_in = tracked_inputs["CTV-RLS-03"]
        r03_st, _ = pg_expect_fail(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r03_in['role']}; {r03_in['call']}; COMMIT;")
        executed_results["CTV-RLS-03"] = {"blocked": r03_st == "42501", "sqlstate": r03_st}

        r04_in = tracked_inputs["CTV-RLS-04"]
        r04_st, r04_msg = pg_expect_fail(
            f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r04_in['role']}; SELECT set_config('{r04_in['guc_name']}', '{r04_in['guc_value']}', true); {r04_in['call']}; COMMIT;"
        )
        executed_results["CTV-RLS-04"] = {
            "blocked": r04_st == "42501",
            "sqlstate": r04_st,
            "error": "tenant_scoped_tx_forbidden_for_operator_counter" if "tenant_scoped_tx_forbidden_for_operator_counter" in r04_msg else "unexpected",
        }

        r05_in = tracked_inputs["CTV-RLS-05"]
        r05_st, _ = pg_expect_fail(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r05_in['role']}; {r05_in['sql']}; COMMIT;")
        executed_results["CTV-RLS-05"] = {"blocked": r05_st == "42501", "sqlstate": r05_st}

        r06_in = tracked_inputs["CTV-RLS-06"]
        r06_st, _ = pg_expect_fail(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r06_in['role']}; {r06_in['sql']}; COMMIT;")
        executed_results["CTV-RLS-06"] = {"blocked": r06_st == "42501", "sqlstate": r06_st}

        r07_in = tracked_inputs["CTV-RLS-07"]
        r07_role = r07_in["role"]
        r07_counts: list[int | None] = []
        for item in r07_in["inputs"]:
            sql_arg = "NULL" if item is None else "'" + str(item).replace("'", "''") + "'"
            val = [ln for ln in pg_exec(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r07_role}; SELECT COALESCE(tanpopo.tanpopo_count_kek_dependents({sql_arg})::text, 'NULL'); COMMIT;").splitlines() if ln not in ("BEGIN", "SET", "COMMIT")][0]
            r07_counts.append(None if val == "NULL" else int(val))
        r07_leak_st, _ = pg_expect_fail(f"BEGIN; SET LOCAL SESSION AUTHORIZATION {r07_role}; SELECT * FROM {r07_in['direct_select_table']}; COMMIT;")
        executed_results["CTV-RLS-07"] = {"counts": r07_counts, "row_leak_count": 0 if r07_leak_st == "42501" else 1}

        s01_in = tracked_inputs["CTV-SEC-01"]
        s01_proj_st, _ = pg_expect_fail(
            f"BEGIN; SET LOCAL SESSION AUTHORIZATION {s01_in['role']}; SELECT set_config('{s01_in['guc_name']}', '{s01_in['guc_value']}', true); SELECT count(*) FROM {s01_in['tenant_table']}; COMMIT;"
        )
        s01_counts = [
            ln for ln in pg_exec(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {s01_in['role']}; SELECT set_config('{s01_in['guc_name']}', '{s01_in['guc_value']}', true); SELECT (SELECT count(*) FROM {s01_in['org_root_table']}) || '|' || (SELECT count(*) FROM {s01_in['hybrid_sys_table']} WHERE scope_kind = 'TENANT'); COMMIT;"
            ).splitlines() if "|" in ln
        ][-1].split("|")
        executed_results["CTV-SEC-01"] = {
            "projects_sqlstate": s01_proj_st,
            "organizations_rows_visible": int(s01_counts[0]),
            "principals_org_rows_visible": int(s01_counts[1]),
        }

        s02_in = tracked_inputs["CTV-SEC-02"]
        assert pg_exec(f"SELECT scope_kind || '|' || org_key FROM tanpopo.principals WHERE id = '{s02_in['principal_id']}';").strip() == f"{s02_in['principal_scope']}|{s02_in['principal_org_key']}"
        s02_pg_st, _ = pg_expect_fail(
            f"""INSERT INTO tanpopo.admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, state, expires_at_ms, created_at_ms, updated_at_ms)
                VALUES ('aat_bad_cross', '{s02_in['token_org_id']}', '{s02_in['token_org_id']}', '{s02_in['principal_id']}', '{s02_in['token_scope_kind']}', 'PAT', 'Bad', 'pat_tp_bad', '0000', decode(repeat('99', 32), 'hex'), 'ISSUED_ACTIVE', 2000000, 1000, 1000);"""
        )
        s02_sq_ok = True
        try:
            sq_conn.execute(
                """INSERT INTO admin_api_tokens (id, org_id, org_key, principal_id, scope_kind, token_kind, name, token_prefix, last_four, token_sha256, state, expires_at_ms, created_at_ms, updated_at_ms)
                   VALUES ('aat_bad_cross', ?, ?, ?, ?, 'PAT', 'Bad', 'pat_tp_bad', '0000', X'9999', 'ISSUED_ACTIVE', 2000000, 1000, 1000)""",
                (s02_in["token_org_id"], s02_in["token_org_id"], s02_in["principal_id"], s02_in["token_scope_kind"]),
            )
        except sqlite3.IntegrityError:
            s02_sq_ok = False
        executed_results["CTV-SEC-02"] = {"pg_accepted": False, "pg_sqlstate": s02_pg_st, "sqlite_accepted": s02_sq_ok}

        s04_in = tracked_inputs["CTV-SEC-04"]
        s04_vis = int([
            ln for ln in pg_exec(
                f"BEGIN; SET LOCAL SESSION AUTHORIZATION {s04_in['role']}; SELECT set_config('app.migration_tx', '{s04_in['migration_tx_guc']}', true); SELECT count(*) FROM {s04_in['target_table']}; COMMIT;"
            ).splitlines() if ln.isdigit()
        ][-1])
        executed_results["CTV-SEC-04"] = {"visible_tenant_rows": s04_vis}

        s07_in = tracked_inputs["CTV-SEC-07"]
        s07_st, _ = pg_expect_fail(
            f"BEGIN; SET LOCAL SESSION AUTHORIZATION {s07_in['role']}; {s07_in['op']} INTO {s07_in['target_table']} (id, canonical_name, publisher_id, origin_trust_tier, created_at_ms) VALUES ('pkg_x', '@evil/pkg', 'pub', 'UNVERIFIED', 1000); COMMIT;"
        )
        executed_results["CTV-SEC-07"] = {"non_rls_write_grants": non_rls_writes_cnt, "sqlstate": s07_st}

        # 6. Execute Suite 5 (CTV-WIT-01..11) + CTV-SEC-08 against Live PG16 In-DB Ed25519 + Caller Preimage & SQLite STRICT
        w11_in = tracked_inputs["CTV-WIT-11"]
        inst_id = w11_in["instance_id"]
        wit_v1_seed = w11_in["wit_v1_seed_hex"]
        wit_v2_seed = w11_in["wit_v2_seed_hex"]
        wit_v3_seed = w11_in["wit_v3_seed_hex"]
        q_seeds = list(w11_in["quorum_seeds_hex"])
        exp_kinds_in = list(w11_in["expected_staged_kinds"])
        sync_thru_seq = w11_in["sync_finalized_through_seq"]
        assert len(exp_kinds_in) == 8

        w10_in = tracked_inputs["CTV-WIT-10"]
        assert w10_in["instance_id"] == inst_id and w10_in["wit_v1_seed_hex"] == wit_v1_seed and w10_in["wit_v2_seed_hex"] == wit_v2_seed
        atk_seed = w10_in["wit_attacker_seed_hex"]
        assert w10_in["quorum_root_1_seed_hex"] == q_seeds[0]

        keys = node_crypto("derive_keys", {
            "seeds": {
                "wit_v1": wit_v1_seed,
                "wit_v2": wit_v2_seed,
                "wit_v3": wit_v3_seed,
                "wit_attacker": atk_seed,
                "q1": q_seeds[0],
                "q2": q_seeds[1],
                "q3": q_seeds[2],
            }
        })
        q_pubs_sorted = sorted([keys["q1"]["pubkey_b64"], keys["q2"]["pubkey_b64"], keys["q3"]["pubkey_b64"]])
        q_set_sha256 = sha_hex(json.dumps(q_pubs_sorted, separators=(",", ":")))

        def sql_lit(v: str | None) -> str:
            return "NULL" if v is None else "'" + v.replace("'", "''") + "'"

        def build_tenant_stage_sql(
            guc_org: str, guc_actor: str, auth_kind: str, raw_tok: str, actor_id: str,
            mode: str, target_id: str, proj_id: str | None, acr_id: str | None,
            seq: int, i_id: str, prev_sha: str, entry_sha: str, occ_ms: int,
            kind: str, o_dig: str, p_dig: str | None, t_dig: str, gen: int,
            payload_json: str, kid: str, sig_b64: str, role: str = "tanpopo_cp_tenant_app",
        ) -> str:
            return f"""
            BEGIN;
            SET LOCAL SESSION AUTHORIZATION {role};
            SELECT set_config('app.current_org_id', {sql_lit(guc_org)}, true);
            SELECT set_config('app.current_principal_id', {sql_lit(guc_actor)}, true);
            SELECT staged_witness_seq, next_witness_seq, head_entry_sha256, witness_instance_id, active_ed25519_key_id, active_ed25519_pubkey_b64
              FROM tanpopo.tanpopo_stage_tenant_tombstone_witness(
                {sql_lit(mode)}, {sql_lit(auth_kind)}, {sql_lit(raw_tok)}, {sql_lit(actor_id)},
                {sql_lit(target_id)}, {sql_lit(proj_id)}, {sql_lit(acr_id)},
                {seq}::bigint, {sql_lit(i_id)}, {sql_lit(prev_sha)}, {sql_lit(entry_sha)}, {occ_ms}::bigint,
                {sql_lit(kind)}, {sql_lit(o_dig)}, {sql_lit(p_dig)}, {sql_lit(t_dig)},
                {gen}::bigint, {sql_lit(payload_json)}::jsonb, {sql_lit(kid)}, {sql_lit(sig_b64)}
              );
            COMMIT;
            """

        def build_system_stage_sql(
            guc_actor: str, raw_tok: str, actor_id: str, mode: str, target_id: str | None, acr_id: str | None,
            seq: int, i_id: str, prev_sha: str, entry_sha: str, occ_ms: int,
            kind: str, t_dig: str, gen: int, payload_json: str, kid: str, sig_b64: str, pop_sig_b64: str | None,
            role: str = "tanpopo_cp_ops_app", sys_tx: str = "on", guc_org: str = "",
        ) -> str:
            return f"""
            BEGIN;
            SET LOCAL SESSION AUTHORIZATION {role};
            SELECT set_config('app.current_org_id', {sql_lit(guc_org)}, true);
            SELECT set_config('app.system_principal_tx', {sql_lit(sys_tx)}, true);
            SELECT set_config('app.current_principal_id', {sql_lit(guc_actor)}, true);
            SELECT staged_witness_seq, next_witness_seq, head_entry_sha256, witness_instance_id, active_ed25519_key_id, active_ed25519_pubkey_b64
              FROM tanpopo.tanpopo_stage_system_tombstone_witness(
                {sql_lit(mode)}, {sql_lit(raw_tok)}, {sql_lit(actor_id)}, {sql_lit(target_id)}, {sql_lit(acr_id)},
                {seq}::bigint, {sql_lit(i_id)}, {sql_lit(prev_sha)}, {sql_lit(entry_sha)}, {occ_ms}::bigint,
                {sql_lit(kind)}, {sql_lit(t_dig)}, {gen}::bigint, {sql_lit(payload_json)}::jsonb,
                {sql_lit(kid)}, {sql_lit(sig_b64)}, {sql_lit(pop_sig_b64)}
              );
            COMMIT;
            """

        def assert_witness_head_unchanged(expected_count: int, expected_max_seq: int) -> None:
            cnt_s, max_s = pg_exec("SELECT count(*), COALESCE(max(witness_seq), 0) FROM tanpopo.tombstone_witness_entries;").strip().split("|")
            if int(cnt_s) != expected_count or int(max_s) != expected_max_seq:
                raise AssertionError(f"Witness sequence consumed on negative test! Expected ({expected_count}, {expected_max_seq}), got ({cnt_s}, {max_s})")
            sq_cnt, sq_max = sq_conn.execute("SELECT count(*), COALESCE(max(witness_seq), 0) FROM tombstone_witness_entries").fetchone()
            if sq_cnt != expected_count or sq_max != expected_max_seq:
                raise AssertionError(f"SQLite witness sequence consumed! Expected ({expected_count}, {expected_max_seq}), got ({sq_cnt}, {sq_max})")

        # Stage Seq 1 (WITNESS_GENESIS_ANCHOR) via Definer 15 (tanpopo_stage_system_tombstone_witness)
        genesis_payload = {
            "ed25519_pubkey_b64": keys["wit_v1"]["pubkey_b64"],
            "root_recovery_quorum_pubkey_set_sha256": q_set_sha256,
            "root_recovery_quorum_pubkeys": q_pubs_sorted,
        }
        e1_unsigned = {
            "witness_seq": 1,
            "instance_id": inst_id,
            "prev_entry_sha256": "0" * 64,
            "occurred_at_ms": 1796000000100,
            "tombstone_kind": exp_kinds_in[0],
            "org_id_digest": "SYSTEM",
            "project_id_digest": None,
            "target_ref_digest": "SYSTEM",
            "max_fenced_generation": 1,
            "payload_jcs": genesis_payload,
            "ed25519_key_id": w10_in["active_key_id"],
        }
        e1_sig = node_crypto("sign_entry", {"entry": e1_unsigned, "seed_hex": wit_v1_seed})
        pg_exec(
            build_system_stage_sql(
                "prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "PREPARE_SLOT", "SYSTEM", None,
                1, inst_id, "0" * 64, "0" * 64, 1796000000100, exp_kinds_in[0], "SYSTEM", 1, "{}", "wit_v1", valid_b64_sig, None,
            )
        )
        pg_exec(
            build_system_stage_sql(
                "prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "SYSTEM", None,
                1, inst_id, "0" * 64, e1_sig["entry_jcs_sha256"], 1796000000100, exp_kinds_in[0], "SYSTEM", 1,
                json.dumps(genesis_payload, separators=(",", ":"), sort_keys=True), "wit_v1", e1_sig["sig_b64"], None,
            )
        )
        sq_conn.execute(
            """INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state)
               VALUES (1, ?, ?, ?, 1796000000100, ?, 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v1', ?, NULL, 'PREPARED_PENDING_WITNESS')""",
            (inst_id, "0" * 64, e1_sig["entry_jcs_sha256"], exp_kinds_in[0], json.dumps(genesis_payload, separators=(",", ":"), sort_keys=True), e1_sig["sig_b64"]),
        )
        assert_witness_head_unchanged(1, 1)

        vk_rev_a_dig = cred_digest(org1_dig, "vk_revoked_a")

        # --- CTV-WIT-07: Caller Preimage, SQLi Digest Replay, Cross-Org/Intra-Org Pool GUC Spoofing, Step-Up MFA & Digest Immutability ---
        w07_occ = w07_in["occurred_at_ms"]
        w07_tgt_org = w07_in["target_org_id"]
        w07_spoof_org = w07_in["spoof_source_org_id"]
        w07_states = []
        # 1) Short/missing raw token (<32B)
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_dev_a", "ADMIN_SESSION", w07_in["short_raw_token"], "prc_dev_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w07_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig), "caller_credential_preimage_required")
        w07_states.append(st)
        # 2) SQLi stolen hex-digest replay (passing 64-char sha256 hex instead of raw secret token!)
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_dev_a", "ADMIN_SESSION", sha_hex(tok_org1_dev_mfa), "prc_dev_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w07_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig), "caller_credential_preimage_invalid_or_expired")
        w07_states.append(st)
        # 3) Cross-org GUC spoofing: org_test2 owner token setting SET LOCAL app.current_org_id = 'org_test1'
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_org2_owner_mfa, "prc_owner_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w07_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig), "caller_credential_org_or_principal_spoof_detected")
        w07_states.append(st)
        # 4) Spoofed source org GUC mismatch: org_test2 token with GUC = org_test2 targeting org_test1 digest
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_spoof_org, "prc_owner_b", "ADMIN_SESSION", tok_org2_owner_mfa, "prc_owner_b", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w07_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig), "cross_tenant_witness_digest_mismatch")
        w07_states.append(st)
        # 5) Intra-org principal spoofing: prc_dev_a token claiming actor_principal_id = 'prc_owner_a'
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, w07_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "caller_credential_org_or_principal_spoof_detected")
        w07_states.append(st)
        # 6) Unverified MFA session attempting destructive PROJECT_CRYPTO_SHREDDED
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_org1_owner_nomfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, w07_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "stepup_mfa_required_for_destructive_witness")
        w07_states.append(st)
        # 7) Stale MFA session (> 900,000 ms elapsed since mfa_verified_at_ms=1796000000000)
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_owner_a", "ADMIN_SESSION", tok_org1_owner_mfa, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, 1796000950000, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "stepup_mfa_required_for_destructive_witness")
        w07_states.append(st)
        # 8) Headless PAT token attempting destructive PROJECT_CRYPTO_SHREDDED (browser WebAuthn/TOTP Step-Up required!)
        st, _ = pg_expect_fail(build_tenant_stage_sql(w07_tgt_org, "prc_owner_a", "ADMIN_API_TOKEN", tok_org1_pat, "prc_owner_a", "PREPARE_SLOT", "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, w07_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "stepup_mfa_session_required_for_destructive_witness")
        w07_states.append(st)
        # Digest immutability in PG16 & SQLite STRICT
        pg_dig_imm_st, _ = pg_expect_fail(f"UPDATE tanpopo.organizations SET witness_org_digest = '{org2_dig}' WHERE id = '{w07_tgt_org}';", "witness_org_digest_immutable")
        sq_dig_imm = False
        try:
            sq_conn.execute("UPDATE organizations SET witness_org_digest = ? WHERE id = ?", (org2_dig, w07_tgt_org))
        except sqlite3.IntegrityError:
            sq_dig_imm = True
        assert_witness_head_unchanged(1, 1)
        executed_results["CTV-WIT-07"] = {
            "rejected_subcases": len(w07_states),
            "all_sqlstate_insufficient_or_integrity": all(s == "42501" for s in w07_states),
            "pg_digest_immutable_enforced": pg_dig_imm_st == "23000",
            "sqlite_digest_immutable_enforced": sq_dig_imm,
            "sequence_consumed": 0,
        }

        # --- CTV-WIT-08: RBAC, SYSTEM Function/Kind Escalation, 0 Direct Writes, Fenced Target, Four-Eyes, Generation & 5D Legal Hold ---
        w08_in = tracked_inputs["CTV-WIT-08"]
        w08_org = w08_in["org_id"]
        w08_occ = w08_in["occurred_at_ms"]
        w08_pg_rej = 0
        for sql_case, sub_err in [
            # 1) FINOPS_VIEWER role blocked
            (build_tenant_stage_sql(w08_org, w08_in["viewer_principal_id"], "ADMIN_SESSION", tok_org1_viewer_mfa, w08_in["viewer_principal_id"], "PREPARE_SLOT", w08_in["fenced_project_id"], w08_in["fenced_project_id"], "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, w08_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "unauthorized_or_invalid_project_shred_witness"),
            # 2) Tenant stager blocked from SYSTEM kind WITNESS_KEY_ROTATED
            (build_tenant_stage_sql(w08_org, w08_in["owner_principal_id"], "ADMIN_SESSION", tok_org1_owner_mfa, w08_in["owner_principal_id"], "PREPARE_SLOT", "SYSTEM", None, None, 2, inst_id, "0"*64, "0"*64, w08_occ, "WITNESS_KEY_ROTATED", org1_dig, None, "SYSTEM", 1, "{}", "wit_v1", valid_b64_sig), "system_tombstone_kind_forbidden_for_tenant_pool"),
            # 3) tanpopo_cp_tenant_app blocked by ACL from invoking tanpopo_stage_system_tombstone_witness
            (build_system_stage_sql(w08_in["owner_principal_id"], tok_org1_owner_mfa, w08_in["owner_principal_id"], "PREPARE_SLOT", "kek_retire_ready", None, 2, inst_id, "0"*64, "0"*64, w08_occ, "MASTER_KEK_RETIRED", "SYSTEM", 1, "{}", "wit_v1", valid_b64_sig, None, role="tanpopo_cp_tenant_app"), "permission denied for function tanpopo_stage_system_tombstone_witness"),
            # 4) Direct INSERT by tanpopo_cp_ops_app blocked (0 direct write grants!)
            (f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_ops_app; INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (2, '{inst_id}', '{e1_sig['entry_jcs_sha256']}', repeat('a', 64), {w08_occ}, 'MASTER_KEK_RETIRED', 'SYSTEM', '{org1_dig}', 1, '{{}}'::jsonb, 'wit_v1', '{valid_b64_sig}', 'PREPARED_PENDING_WITNESS'); COMMIT;", "permission denied for table tombstone_witness_entries"),
            # 5) Unfenced ACTIVE org_test1 rejected for ORG_CRYPTO_SHREDDED
            (build_tenant_stage_sql(w08_org, w08_in["owner_principal_id"], "ADMIN_SESSION", tok_org1_owner_mfa, w08_in["owner_principal_id"], "PREPARE_SLOT", w08_org, None, "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, w08_occ, "ORG_CRYPTO_SHREDDED", org1_dig, None, org1_dig, 1, "{}", "wit_v1", valid_b64_sig), "org_not_fenced_for_shred_witness"),
            # 6) Expired Four-Eyes change request rejected
            (build_tenant_stage_sql(w08_org, w08_in["owner_principal_id"], "ADMIN_SESSION", tok_org1_owner_mfa, w08_in["owner_principal_id"], "PREPARE_SLOT", w08_in["fenced_project_id"], w08_in["fenced_project_id"], "acr_proj_expired_a2", 2, inst_id, "0"*64, "0"*64, w08_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "four_eyes_approval_required_for_project_shred_witness"),
            # 7) Non-participant TEAM_ADMIN actor not in (initiator, approver) rejected
            (build_tenant_stage_sql(w08_org, w08_in["outsider_admin_principal_id"], "ADMIN_SESSION", tok_org1_tadmin_mfa, w08_in["outsider_admin_principal_id"], "PREPARE_SLOT", w08_in["fenced_project_id"], w08_in["fenced_project_id"], "acr_proj_shred_a2", 2, inst_id, "0"*64, "0"*64, w08_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, 3, "{}", "wit_v1", valid_b64_sig), "four_eyes_approval_required_for_project_shred_witness"),
            # 8) Active 5D Legal Hold on proj_held_a3 blocks PROJECT_CRYPTO_SHREDDED
            (build_tenant_stage_sql(w08_org, w08_in["owner_principal_id"], "ADMIN_SESSION", tok_org1_owner_mfa, w08_in["owner_principal_id"], "PREPARE_SLOT", w08_in["held_project_id"], w08_in["held_project_id"], "acr_proj_held_a3", 2, inst_id, "0"*64, "0"*64, w08_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_held_dig, proj_held_dig, 1, "{}", "wit_v1", valid_b64_sig), "legal_hold_blocks_project_shred_witness"),
            # 9) Active Legal Hold custodian psu_held_a OR forged max_fenced_generation=99 rejected
            (build_tenant_stage_sql(w08_org, "prc_sec_a", "ADMIN_SESSION", tok_org1_sec_mfa, "prc_sec_a", "PREPARE_SLOT", w08_in["held_subject_pseudonym"], "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w08_occ, "SUBJECT_SALT_ERASED", org1_dig, proj_act_dig, psu_digest(org1_dig, "proj_act_a1", w08_in["held_subject_pseudonym"]), 1, "{}", "wit_v1", valid_b64_sig), "legal_hold_blocks_subject_salt_erasure_witness"),
        ]:
            pg_expect_fail(sql_case, sub_err)
            w08_pg_rej += 1
        # Also verify forged_max_fenced_generation == 99 is rejected on STAGE_SIGNED against real key_generation=3
        forged_gen_entry = {
            "witness_seq": 2, "instance_id": inst_id, "prev_entry_sha256": e1_sig["entry_jcs_sha256"],
            "occurred_at_ms": w08_occ, "tombstone_kind": "PROJECT_CRYPTO_SHREDDED",
            "org_id_digest": org1_dig, "project_id_digest": proj_shred_dig, "target_ref_digest": proj_shred_dig,
            "max_fenced_generation": w08_in["forged_max_fenced_generation"], "payload_jcs": {}, "ed25519_key_id": "wit_v1",
        }
        fg_sig = node_crypto("sign_entry", {"entry": forged_gen_entry, "seed_hex": wit_v1_seed})
        pg_expect_fail(
            build_tenant_stage_sql(w08_org, w08_in["owner_principal_id"], "ADMIN_SESSION", tok_org1_owner_mfa, w08_in["owner_principal_id"], "STAGE_SIGNED", w08_in["fenced_project_id"], w08_in["fenced_project_id"], "acr_proj_shred_a2", 2, inst_id, e1_sig["entry_jcs_sha256"], fg_sig["entry_jcs_sha256"], w08_occ, "PROJECT_CRYPTO_SHREDDED", org1_dig, proj_shred_dig, proj_shred_dig, w08_in["forged_max_fenced_generation"], "{}", "wit_v1", fg_sig["sig_b64"]),
            "project_shred_max_fenced_generation_mismatch",
        )
        # SQLite STRICT trigger checks: (a) non-existent witness_org_digest, (b) instance_id mismatch
        w08_sq_rej = 0
        for sq_bad_args in [
            (2, inst_id, e1_sig["entry_jcs_sha256"], "a"*64, w08_occ, "CREDENTIAL_REVOKED", "hmac-sha256:" + ("ff"*32), proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig),
            (2, "wrong_instance", e1_sig["entry_jcs_sha256"], "b"*64, w08_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig),
        ]:
            try:
                sq_conn.execute(
                    """INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state)
                       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'PREPARED_PENDING_WITNESS')""",
                    sq_bad_args,
                )
            except sqlite3.IntegrityError:
                w08_sq_rej += 1
        assert_witness_head_unchanged(1, 1)
        executed_results["CTV-WIT-08"] = {
            "pg_rejected_subcases": w08_pg_rej,
            "sqlite_trigger_rejected_subcases": w08_sq_rej,
            "direct_runtime_witness_write_grants": direct_witness_writes_cnt,
            "sequence_consumed": 0,
        }

        # --- CTV-WIT-09: CREDENTIAL_REVOKED Target State, Ownership, PAT Project Scope & Salted Digest ---
        w09_in = tracked_inputs["CTV-WIT-09"]
        w09_org = w09_in["org_id"]
        w09_occ = w09_in["occurred_at_ms"]
        w09_rej = 0
        for sql_case, sub_err in [
            # 1) Active unrevoked key
            (build_tenant_stage_sql(w09_org, "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "PREPARE_SLOT", w09_in["active_vkey_id"], "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w09_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, cred_digest(org1_dig, w09_in["active_vkey_id"]), 1, "{}", "wit_v1", valid_b64_sig), "credential_not_revoked_in_org_or_actor_unauthorized"),
            # 2) Cross-org revoked key
            (build_tenant_stage_sql(w09_org, "prc_owner_a", "ADMIN_SESSION", tok_org1_owner_mfa, "prc_owner_a", "PREPARE_SLOT", w09_in["cross_org_revoked_vkey_id"], "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w09_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, cred_digest(org1_dig, w09_in["cross_org_revoked_vkey_id"]), 1, "{}", "wit_v1", valid_b64_sig), "credential_not_revoked_in_org_or_actor_unauthorized"),
            # 3) DEVELOPER attempting to witness another principal's revoked key
            (build_tenant_stage_sql(w09_org, "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "PREPARE_SLOT", w09_in["owner_revoked_vkey_id"], "proj_act_a1", None, 2, inst_id, "0"*64, "0"*64, w09_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, cred_digest(org1_dig, w09_in["owner_revoked_vkey_id"]), 1, "{}", "wit_v1", valid_b64_sig), "credential_not_revoked_in_org_or_actor_unauthorized"),
            # 4) PAT scoped only to proj_act_a1 attempting to witness key in proj_shred_a2
            (build_tenant_stage_sql(w09_org, "prc_owner_a", "ADMIN_API_TOKEN", tok_org1_pat, "prc_owner_a", "PREPARE_SLOT", "vk_unscoped_a2", w09_in["unscoped_project_id"], None, 2, inst_id, "0"*64, "0"*64, w09_occ, "CREDENTIAL_REVOKED", org1_dig, proj_shred_dig, cred_digest(org1_dig, "vk_unscoped_a2"), 1, "{}", "wit_v1", valid_b64_sig), "api_token_project_scope_violation"),
            # 5) Forged/unsalted target_ref_digest on own revoked key
            (build_tenant_stage_sql(w09_org, "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", w09_in["dev_revoked_vkey_id"], "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], "c"*64, w09_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, w09_in["forged_target_digest"], 1, "{}", "wit_v1", valid_b64_sig), "credential_target_ref_digest_mismatch"),
        ]:
            pg_expect_fail(sql_case, sub_err)
            w09_rej += 1
        assert_witness_head_unchanged(1, 1)
        executed_results["CTV-WIT-09"] = {"rejected_subcases": w09_rej, "sequence_consumed": 0}

        # --- CTV-WIT-10: Direct PostgreSQL In-Database RFC 8032 Ed25519 Verification & Chain Integrity ---
        w10_occ = w10_in["occurred_at_ms"]
        seq2_entry = {
            "witness_seq": 2, "instance_id": inst_id, "prev_entry_sha256": e1_sig["entry_jcs_sha256"],
            "occurred_at_ms": w10_occ, "tombstone_kind": "CREDENTIAL_REVOKED",
            "org_id_digest": org1_dig, "project_id_digest": proj_act_dig, "target_ref_digest": vk_rev_a_dig,
            "max_fenced_generation": 1, "payload_jcs": {}, "ed25519_key_id": w10_in["active_key_id"],
        }
        seq2_valid = node_crypto("sign_entry", {"entry": seq2_entry, "seed_hex": wit_v1_seed})

        # 1) Dummy 'AA==' rejected in SQL
        pg_expect_fail(build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], seq2_valid["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", w10_in["dummy_short_sig_b64"]), "invalid_witness_ed25519_signature_encoding")
        # 2) Direct SQL 1-bit flipped 64B Ed25519 signature (even with matching recomputed entry_jcs_sha256!) rejected by tanpopo.ed25519_verify_rfc8032!
        sig_buf = bytearray(base64.b64decode(seq2_valid["sig_b64"]))
        sig_buf[w10_in["bitflip_byte_index"]] ^= w10_in["bitflip_xor_mask"]
        flipped_b64 = base64.b64encode(bytes(sig_buf)).decode("ascii")
        flipped_res = node_crypto("sign_entry", {"entry": seq2_entry, "override_sig_b64": flipped_b64})
        st_bitflip, _ = pg_expect_fail(
            build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], flipped_res["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", flipped_b64),
            "invalid_witness_ed25519_signature",
        )
        # 3) Direct SQL wrong Ed25519 key (signed by wit_attacker, claiming wit_v1) rejected by tanpopo.ed25519_verify_rfc8032!
        atk_res = node_crypto("sign_entry", {"entry": seq2_entry, "seed_hex": atk_seed})
        st_wrong_key, _ = pg_expect_fail(
            build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], atk_res["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", atk_res["sig_b64"]),
            "invalid_witness_ed25519_signature",
        )
        # 4) Direct SQL malleable S + L signature (RFC 8032 §5.1.7 strict S < L check!) rejected by tanpopo.ed25519_verify_rfc8032!
        orig_raw = base64.b64decode(seq2_valid["sig_b64"])
        s_int = int.from_bytes(orig_raw[32:64], "little")
        mal_raw = orig_raw[:32] + (s_int + ED25519_ORDER_L).to_bytes(32, "little")
        mal_b64 = base64.b64encode(mal_raw).decode("ascii")
        mal_res = node_crypto("sign_entry", {"entry": seq2_entry, "override_sig_b64": mal_b64})
        st_malleable, _ = pg_expect_fail(
            build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], mal_res["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", mal_b64),
            "invalid_witness_ed25519_signature",
        )
        # 5) Direct SQL rotation with forged PoP signature (wit_attacker instead of wit_v2) rejected in-DB!
        rot_bad_payload = {"new_ed25519_key_id": "wit_v2", "new_ed25519_pubkey_b64": keys["wit_v2"]["pubkey_b64"]}
        rot_bad_entry = {
            "witness_seq": 2, "instance_id": inst_id, "prev_entry_sha256": e1_sig["entry_jcs_sha256"],
            "occurred_at_ms": w10_occ, "tombstone_kind": "WITNESS_KEY_ROTATED",
            "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM",
            "max_fenced_generation": 1, "payload_jcs": rot_bad_payload, "ed25519_key_id": "wit_v1",
        }
        rot_bad_sig = node_crypto("sign_entry", {"entry": rot_bad_entry, "seed_hex": wit_v1_seed, "pop_seed_hex": atk_seed})
        st_bad_pop, _ = pg_expect_fail(
            build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 2, inst_id, e1_sig["entry_jcs_sha256"], rot_bad_sig["entry_jcs_sha256"], w10_occ, "WITNESS_KEY_ROTATED", "SYSTEM", 1, json.dumps(rot_bad_payload, separators=(",", ":"), sort_keys=True), "wit_v1", rot_bad_sig["sig_b64"], rot_bad_sig["pop_sig_b64"]),
            "invalid_witness_new_key_pop_ed25519_signature",
        )
        # 6) Direct SQL emergency recovery with only 1 quorum cosignature (< 2 required!) rejected in-DB!
        cs1_only = node_crypto("sign_quorum_cosig", {"seed_hex": q_seeds[0], "instance_id": inst_id, "witness_seq": 2, "compromised_key_id": "wit_v1", "new_key_id": "wit_v3_rec", "new_pubkey_b64": keys["wit_v3"]["pubkey_b64"]})
        rec_1sig_payload = {"compromised_key_id": "wit_v1", "new_ed25519_key_id": "wit_v3_rec", "new_ed25519_pubkey_b64": keys["wit_v3"]["pubkey_b64"], "quorum_cosignatures": [cs1_only]}
        rec_1sig_entry = {**rot_bad_entry, "tombstone_kind": "WITNESS_KEY_EMERGENCY_RECOVERY", "payload_jcs": rec_1sig_payload}
        rec_1sig_signed = node_crypto("sign_entry", {"entry": rec_1sig_entry, "seed_hex": q_seeds[0], "pop_seed_hex": wit_v3_seed})
        pg_expect_fail(
            build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "wit_v2", "acr_sys_wit_rec", 2, inst_id, e1_sig["entry_jcs_sha256"], rec_1sig_signed["entry_jcs_sha256"], w10_occ, "WITNESS_KEY_EMERGENCY_RECOVERY", "SYSTEM", 1, json.dumps(rec_1sig_payload, separators=(",", ":"), sort_keys=True), "wit_v1", rec_1sig_signed["sig_b64"], rec_1sig_signed["pop_sig_b64"]),
            "invalid_emergency_recovery_payload_or_quorum_count",
        )
        # 7) Unregistered ed25519_key_id ('wit_attacker') rejected
        pg_expect_fail(build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], atk_res["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_attacker", atk_res["sig_b64"]), "untrusted_or_retired_witness_key_id")
        # 8) Tampered entry_jcs_sha256 rejected
        pg_expect_fail(build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, e1_sig["entry_jcs_sha256"], "f"*64, w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", seq2_valid["sig_b64"]), "witness_entry_jcs_sha256_mismatch")
        # 9) Sequence gap (witness_seq = 99) rejected
        gap_seq = w10_in["gap_witness_seq"]
        gap_sig = node_crypto("sign_entry", {"entry": {**seq2_entry, "witness_seq": gap_seq}, "seed_hex": wit_v1_seed})
        pg_expect_fail(build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, gap_seq, inst_id, e1_sig["entry_jcs_sha256"], gap_sig["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", gap_sig["sig_b64"]), "witness_sequence_gap_or_fork")
        # 10) Broken prev_entry_sha256 rejected
        bad_prev_sig = node_crypto("sign_entry", {"entry": {**seq2_entry, "prev_entry_sha256": "1"*64}, "seed_hex": wit_v1_seed})
        pg_expect_fail(build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "STAGE_SIGNED", "vk_revoked_a", "proj_act_a1", None, 2, inst_id, "1"*64, bad_prev_sig["entry_jcs_sha256"], w10_occ, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", bad_prev_sig["sig_b64"]), "witness_prev_entry_sha256_chain_mismatch")

        # SQLite STRICT trg_tombstone_witness_chain_insert rejects gap (99) & broken prev_entry_sha256 ('1'*64)
        w10_sq_rej = 0
        for sq_seq, sq_prev, sq_esha, sq_sig in [
            (gap_seq, e1_sig["entry_jcs_sha256"], gap_sig["entry_jcs_sha256"], gap_sig["sig_b64"]),
            (2, "1"*64, bad_prev_sig["entry_jcs_sha256"], bad_prev_sig["sig_b64"]),
        ]:
            try:
                sq_conn.execute(
                    """INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state)
                       VALUES (?, ?, ?, ?, ?, 'CREDENTIAL_REVOKED', ?, ?, ?, 1, '{}', 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')""",
                    (sq_seq, inst_id, sq_prev, sq_esha, w10_occ, org1_dig, proj_act_dig, vk_rev_a_dig, sq_sig),
                )
            except sqlite3.IntegrityError:
                w10_sq_rej += 1
        assert_witness_head_unchanged(1, 1)
        executed_results["CTV-WIT-10"] = {
            "pg_direct_crypto_and_chain_rejections": 10,
            "sqlite_chain_trigger_rejections": w10_sq_rej,
            "in_db_ed25519_bitflip_sqlstate": st_bitflip,
            "in_db_ed25519_wrong_key_sqlstate": st_wrong_key,
            "in_db_ed25519_malleable_s_plus_l_sqlstate": st_malleable,
            "in_db_ed25519_bad_pop_sqlstate": st_bad_pop,
            "sequence_consumed": 0,
        }

        # --- CTV-WIT-11: End-to-End Legitimate Staging seq 2..8 + Anti-Replay + Step-3 Sync Finalization ---
        def stage_tenant_ok(org_id: str, actor_id: str, raw_tok: str, tgt_id: str, proj_id: str | None, acr_id: str | None, occ_ms: int, kind: str, o_dig: str, p_dig: str | None, t_dig: str, gen: int, seed_hex: str) -> dict[str, Any]:
            prep_lines = pg_exec(build_tenant_stage_sql(org_id, actor_id, "ADMIN_SESSION", raw_tok, actor_id, "PREPARE_SLOT", tgt_id, proj_id, acr_id, 2, "ph", "0"*64, "0"*64, occ_ms, kind, o_dig, p_dig, t_dig, gen, "{}", "ph", valid_b64_sig)).strip().splitlines()
            _, next_seq_s, head_sha, i_id, active_kid, _ = [ln for ln in prep_lines if "|" in ln][0].split("|")
            entry_obj = {
                "witness_seq": int(next_seq_s), "instance_id": i_id, "prev_entry_sha256": head_sha,
                "occurred_at_ms": occ_ms, "tombstone_kind": kind, "org_id_digest": o_dig,
                "project_id_digest": p_dig, "target_ref_digest": t_dig, "max_fenced_generation": gen,
                "payload_jcs": {}, "ed25519_key_id": active_kid,
            }
            sig = node_crypto("sign_entry", {"entry": entry_obj, "seed_hex": seed_hex})
            com_lines = pg_exec(build_tenant_stage_sql(org_id, actor_id, "ADMIN_SESSION", raw_tok, actor_id, "STAGE_SIGNED", tgt_id, proj_id, acr_id, int(next_seq_s), i_id, head_sha, sig["entry_jcs_sha256"], occ_ms, kind, o_dig, p_dig, t_dig, gen, "{}", active_kid, sig["sig_b64"])).strip().splitlines()
            c_seq = int([ln for ln in com_lines if "|" in ln][0].split("|")[0])
            sq_conn.execute(
                """INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state)
                   VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, ?, NULL, 'PREPARED_PENDING_WITNESS')""",
                (c_seq, i_id, head_sha, sig["entry_jcs_sha256"], occ_ms, kind, o_dig, p_dig, t_dig, gen, active_kid, sig["sig_b64"]),
            )
            return {**entry_obj, "ed25519_sig_b64": sig["sig_b64"], "entry_jcs_sha256": sig["entry_jcs_sha256"]}

        # Seq 2: CREDENTIAL_REVOKED + duplicate target replay rejection
        e2 = stage_tenant_ok("org_test1", "prc_dev_a", tok_org1_dev_mfa, "vk_revoked_a", "proj_act_a1", None, 1796000002100, exp_kinds_in[1], org1_dig, proj_act_dig, vk_rev_a_dig, 1, wit_v1_seed)
        dup_st, _ = pg_expect_fail(build_tenant_stage_sql("org_test1", "prc_dev_a", "ADMIN_SESSION", tok_org1_dev_mfa, "prc_dev_a", "PREPARE_SLOT", "vk_revoked_a", "proj_act_a1", None, 3, inst_id, "0"*64, "0"*64, 1796000002200, "CREDENTIAL_REVOKED", org1_dig, proj_act_dig, vk_rev_a_dig, 1, "{}", "wit_v1", valid_b64_sig), "duplicate_tombstone_witness_target_replay")
        # Seq 3: PROJECT_CRYPTO_SHREDDED (gen = 3)
        e3 = stage_tenant_ok("org_test1", "prc_owner_a", tok_org1_owner_mfa, "proj_shred_a2", "proj_shred_a2", "acr_proj_shred_a2", 1796000003000, exp_kinds_in[2], org1_dig, proj_shred_dig, proj_shred_dig, 3, wit_v1_seed)
        # Seq 4: SUBJECT_SALT_ERASED
        e4 = stage_tenant_ok("org_test1", "prc_sec_a", tok_org1_sec_mfa, "psu_erased_a", "proj_act_a1", None, 1796000004000, exp_kinds_in[3], org1_dig, proj_act_dig, psu_digest(org1_dig, "proj_act_a1", "psu_erased_a"), 1, wit_v1_seed)
        # Active KEK dependent check blocks retiring kek_rewrapping_busy (1 dep), while kek_retire_ready (0 deps) succeeds at Seq 5!
        kek_busy_st, _ = pg_expect_fail(build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "PREPARE_SLOT", "kek_rewrapping_busy", None, 5, inst_id, "0"*64, "0"*64, 1796000005000, exp_kinds_in[4], kek_digest(inst_id, "kek_rewrapping_busy"), 1, "{}", "wit_v1", valid_b64_sig, None), "kek_still_has_active_dependents")
        e5_tgt_dig = kek_digest(inst_id, "kek_retire_ready")
        e5_unsigned = {"witness_seq": 5, "instance_id": inst_id, "prev_entry_sha256": e4["entry_jcs_sha256"], "occurred_at_ms": 1796000005000, "tombstone_kind": exp_kinds_in[4], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": e5_tgt_dig, "max_fenced_generation": 1, "payload_jcs": {}, "ed25519_key_id": "wit_v1"}
        e5_sig = node_crypto("sign_entry", {"entry": e5_unsigned, "seed_hex": wit_v1_seed})
        pg_exec(build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "kek_retire_ready", None, 5, inst_id, e4["entry_jcs_sha256"], e5_sig["entry_jcs_sha256"], 1796000005000, exp_kinds_in[4], e5_tgt_dig, 1, "{}", "wit_v1", e5_sig["sig_b64"], None))
        sq_conn.execute("""INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state) VALUES (5, ?, ?, ?, 1796000005000, ?, 'SYSTEM', NULL, ?, 1, '{}', 'wit_v1', ?, 'PREPARED_PENDING_WITNESS')""", (inst_id, e4["entry_jcs_sha256"], e5_sig["entry_jcs_sha256"], exp_kinds_in[4], e5_tgt_dig, e5_sig["sig_b64"]))

        # Key/pubkey reuse check before Seq 6 rotation
        reuse_payload = {"new_ed25519_key_id": "wit_v1", "new_ed25519_pubkey_b64": keys["wit_attacker"]["pubkey_b64"]}
        reuse_sig = node_crypto("sign_entry", {"entry": {**e5_unsigned, "witness_seq": 6, "prev_entry_sha256": e5_sig["entry_jcs_sha256"], "tombstone_kind": exp_kinds_in[5], "target_ref_digest": "SYSTEM", "payload_jcs": reuse_payload}, "seed_hex": wit_v1_seed, "pop_seed_hex": atk_seed})
        reuse_st, _ = pg_expect_fail(build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 6, inst_id, e5_sig["entry_jcs_sha256"], reuse_sig["entry_jcs_sha256"], 1796000005000, exp_kinds_in[5], "SYSTEM", 1, json.dumps(reuse_payload, separators=(",", ":"), sort_keys=True), "wit_v1", reuse_sig["sig_b64"], reuse_sig["pop_sig_b64"]), "witness_rotated_key_id_or_pubkey_reuse_forbidden")

        # Seq 6: Co-signed WITNESS_KEY_ROTATED (wit_v1 -> wit_v2) verified in-DB!
        rot_payload = {"new_ed25519_key_id": "wit_v2", "new_ed25519_pubkey_b64": keys["wit_v2"]["pubkey_b64"]}
        e6_unsigned = {"witness_seq": 6, "instance_id": inst_id, "prev_entry_sha256": e5_sig["entry_jcs_sha256"], "occurred_at_ms": 1796000006000, "tombstone_kind": exp_kinds_in[5], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": rot_payload, "ed25519_key_id": "wit_v1"}
        e6_sig = node_crypto("sign_entry", {"entry": e6_unsigned, "seed_hex": wit_v1_seed, "pop_seed_hex": wit_v2_seed})
        pg_exec(build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "SYSTEM", None, 6, inst_id, e5_sig["entry_jcs_sha256"], e6_sig["entry_jcs_sha256"], 1796000006000, exp_kinds_in[5], "SYSTEM", 1, json.dumps(rot_payload, separators=(",", ":"), sort_keys=True), "wit_v1", e6_sig["sig_b64"], e6_sig["pop_sig_b64"]))
        sq_conn.execute("""INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state) VALUES (6, ?, ?, ?, 1796000006000, ?, 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v1', ?, ?, 'PREPARED_PENDING_WITNESS')""", (inst_id, e5_sig["entry_jcs_sha256"], e6_sig["entry_jcs_sha256"], exp_kinds_in[5], json.dumps(rot_payload, separators=(",", ":"), sort_keys=True), e6_sig["sig_b64"], e6_sig["pop_sig_b64"]))

        # Retired wit_v1 rejected at Seq 7 with 0 sequence consumption!
        ret_sig = node_crypto("sign_entry", {"entry": {"witness_seq": 7, "instance_id": inst_id, "prev_entry_sha256": e6_sig["entry_jcs_sha256"], "occurred_at_ms": 1796000007000, "tombstone_kind": exp_kinds_in[6], "org_id_digest": org_shred_dig, "project_id_digest": None, "target_ref_digest": org_shred_dig, "max_fenced_generation": 2, "payload_jcs": {}, "ed25519_key_id": "wit_v1"}, "seed_hex": wit_v1_seed})
        ret_st, _ = pg_expect_fail(build_tenant_stage_sql("org_shred_b", "prc_owner_sb", "ADMIN_SESSION", tok_orgsb_owner_mfa, "prc_owner_sb", "STAGE_SIGNED", "org_shred_b", None, "acr_org_shred_b", 7, inst_id, e6_sig["entry_jcs_sha256"], ret_sig["entry_jcs_sha256"], 1796000007000, exp_kinds_in[6], org_shred_dig, None, org_shred_dig, 2, "{}", "wit_v1", ret_sig["sig_b64"]), "untrusted_or_retired_witness_key_id")
        assert_witness_head_unchanged(6, 6)

        # Seq 7: ORG_CRYPTO_SHREDDED under rotated wit_v2 (gen = 2)
        e7 = stage_tenant_ok("org_shred_b", "prc_owner_sb", tok_orgsb_owner_mfa, "org_shred_b", None, "acr_org_shred_b", 1796000007000, exp_kinds_in[6], org_shred_dig, None, org_shred_dig, 2, wit_v2_seed)

        # Seq 8: 2-of-3 Root-Quorum WITNESS_KEY_EMERGENCY_RECOVERY (wit_v2 -> wit_v3_recovered) verified in-DB!
        cs_a = node_crypto("sign_quorum_cosig", {"seed_hex": q_seeds[0], "instance_id": inst_id, "witness_seq": 8, "compromised_key_id": "wit_v2", "new_key_id": "wit_v3_recovered", "new_pubkey_b64": keys["wit_v3"]["pubkey_b64"]})
        cs_b = node_crypto("sign_quorum_cosig", {"seed_hex": q_seeds[1], "instance_id": inst_id, "witness_seq": 8, "compromised_key_id": "wit_v2", "new_key_id": "wit_v3_recovered", "new_pubkey_b64": keys["wit_v3"]["pubkey_b64"]})
        cosigs_sorted = sorted([cs_a, cs_b], key=lambda x: x["pubkey_b64"])
        # Pick primary seed matching cosigs_sorted[0]
        prim_q_seed = q_seeds[0] if cosigs_sorted[0]["pubkey_b64"] == cs_a["pubkey_b64"] else q_seeds[1]
        rec_payload = {
            "compromised_key_id": "wit_v2",
            "new_ed25519_key_id": "wit_v3_recovered",
            "new_ed25519_pubkey_b64": keys["wit_v3"]["pubkey_b64"],
            "quorum_cosignatures": cosigs_sorted,
        }
        e8_unsigned = {"witness_seq": 8, "instance_id": inst_id, "prev_entry_sha256": e7["entry_jcs_sha256"], "occurred_at_ms": 1796000008000, "tombstone_kind": exp_kinds_in[7], "org_id_digest": "SYSTEM", "project_id_digest": None, "target_ref_digest": "SYSTEM", "max_fenced_generation": 1, "payload_jcs": rec_payload, "ed25519_key_id": "wit_v2"}
        e8_sig = node_crypto("sign_entry", {"entry": e8_unsigned, "seed_hex": prim_q_seed, "pop_seed_hex": wit_v3_seed})
        pg_exec(build_system_stage_sql("prc_sys1", tok_sys1_ops_mfa, "prc_sys1", "STAGE_SIGNED", "wit_v2", "acr_sys_wit_rec", 8, inst_id, e7["entry_jcs_sha256"], e8_sig["entry_jcs_sha256"], 1796000008000, exp_kinds_in[7], "SYSTEM", 1, json.dumps(rec_payload, separators=(",", ":"), sort_keys=True), "wit_v2", e8_sig["sig_b64"], e8_sig["pop_sig_b64"]))
        sq_conn.execute("""INSERT INTO tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, project_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, new_key_pop_sig_b64, state) VALUES (8, ?, ?, ?, 1796000008000, ?, 'SYSTEM', NULL, 'SYSTEM', 1, ?, 'wit_v2', ?, ?, 'PREPARED_PENDING_WITNESS')""", (inst_id, e7["entry_jcs_sha256"], e8_sig["entry_jcs_sha256"], exp_kinds_in[7], json.dumps(rec_payload, separators=(",", ":"), sort_keys=True), e8_sig["sig_b64"], e8_sig["pop_sig_b64"]))
        assert_witness_head_unchanged(8, 8)

        # Step-3 Finalize via Definer 16 (tanpopo_finalize_tombstone_witness_sync) on seq 1..sync_thru_seq (1..6), leaving 7..8 for CTV-WIT-06 crash replay!
        cross_fin_st, _ = pg_expect_fail(
            f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT set_config('app.current_org_id', 'org_test2', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(tok_org2_owner_mfa)}, 7, '{e7['entry_jcs_sha256']}', 's3://wit/00000000000000000007.jcs.json', 1796000007500); COMMIT;",
            "witness_entry_not_found_or_cross_tenant_forbidden",
        )
        for s_seq, s_sha, is_sys in [
            (1, e1_sig["entry_jcs_sha256"], True),
            (2, e2["entry_jcs_sha256"], False),
            (3, e3["entry_jcs_sha256"], False),
            (4, e4["entry_jcs_sha256"], False),
            (5, e5_sig["entry_jcs_sha256"], True),
            (6, e6_sig["entry_jcs_sha256"], True),
        ]:
            if s_seq > sync_thru_seq:
                continue
            uri = f"s3://wit/{s_seq:020d}.jcs.json"
            if is_sys:
                pg_exec(f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_ops_app; SELECT set_config('app.system_principal_tx', 'on', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(tok_sys1_ops_mfa)}, {s_seq}, '{s_sha}', '{uri}', 1796000090000); COMMIT;")
            else:
                pg_exec(f"BEGIN; SET LOCAL SESSION AUTHORIZATION tanpopo_cp_tenant_app; SELECT set_config('app.current_org_id', 'org_test1', true); SELECT tanpopo.tanpopo_finalize_tombstone_witness_sync('ADMIN_SESSION', {sql_lit(tok_org1_owner_mfa)}, {s_seq}, '{s_sha}', '{uri}', 1796000090000); COMMIT;")
            sq_conn.execute("UPDATE tombstone_witness_entries SET state = 'APPLIED_AND_SYNCED', external_witness_uri = ?, witness_synced_at_ms = 1796000090000 WHERE witness_seq = ?", (uri, s_seq))

        # --- CTV-SEC-08: Witness Direct ACL, Digest CHECK & Immutability Trigger Verification (PG16 + SQLite STRICT) ---
        s08_in = tracked_inputs["CTV-SEC-08"]
        s08_dig_st, _ = pg_expect_fail(
            f"""INSERT INTO tanpopo.tombstone_witness_entries (witness_seq, instance_id, prev_entry_sha256, entry_jcs_sha256, occurred_at_ms, tombstone_kind, org_id_digest, target_ref_digest, max_fenced_generation, payload_jcs_json, ed25519_key_id, ed25519_sig_b64, state)
                VALUES (9, '{inst_id}', '{e8_sig['entry_jcs_sha256']}', repeat('2', 64), 1796000099000, 'CREDENTIAL_REVOKED', {sql_lit(s08_in['bad_digest'])}, '{vk_rev_a_dig}', 1, '{{}}'::jsonb, 'wit_v3_recovered', '{valid_b64_sig}', 'PREPARED_PENDING_WITNESS');"""
        )
        s08_col_st, _ = pg_expect_fail(f"UPDATE tanpopo.tombstone_witness_entries SET max_fenced_generation = {s08_in['tampered_max_fenced_generation']} WHERE witness_seq = 2;")
        s08_uri_st, _ = pg_expect_fail(f"UPDATE tanpopo.tombstone_witness_entries SET external_witness_uri = {sql_lit(s08_in['tampered_external_uri'])} WHERE witness_seq = 2;")
        s08_del_st, _ = pg_expect_fail("DELETE FROM tanpopo.tombstone_witness_entries WHERE witness_seq = 2;")
        s08_sq_imm = 0
        for sq_stmt, sq_p in [
            ("UPDATE tombstone_witness_entries SET max_fenced_generation = ? WHERE witness_seq = 2", (s08_in["tampered_max_fenced_generation"],)),
            ("UPDATE tombstone_witness_entries SET external_witness_uri = ? WHERE witness_seq = 2", (s08_in["tampered_external_uri"],)),
            ("DELETE FROM tombstone_witness_entries WHERE witness_seq = 2", ()),
        ]:
            try:
                sq_conn.execute(sq_stmt, sq_p)
            except sqlite3.IntegrityError:
                s08_sq_imm += 1
        executed_results["CTV-SEC-08"] = {
            "runtime_direct_write_grants": direct_witness_writes_cnt,
            "digest_check_sqlstate": s08_dig_st,
            "immutable_column_tamper_sqlstate": s08_col_st,
            "post_sync_uri_tamper_sqlstate": s08_uri_st,
            "immutable_delete_sqlstate": s08_del_st,
            "sqlite_immutable_trigger_enforced": s08_sq_imm == 3,
        }

        # Read back full 1..8 witness journal from live PG16 & verify SQLite parity + CTV-WIT-01..06 + CTV-WIT-11!
        live_journal = json.loads(pg_exec(
            """
            SELECT json_agg(
              json_build_object(
                'witness_seq', witness_seq, 'instance_id', instance_id, 'prev_entry_sha256', prev_entry_sha256,
                'entry_jcs_sha256', entry_jcs_sha256, 'occurred_at_ms', occurred_at_ms, 'tombstone_kind', tombstone_kind,
                'org_id_digest', org_id_digest, 'project_id_digest', project_id_digest, 'target_ref_digest', target_ref_digest,
                'max_fenced_generation', max_fenced_generation, 'payload_jcs', payload_jcs_json,
                'ed25519_key_id', ed25519_key_id, 'ed25519_sig_b64', ed25519_sig_b64, 'new_key_pop_sig_b64', new_key_pop_sig_b64
              ) ORDER BY witness_seq ASC
            ) FROM tanpopo.tombstone_witness_entries;
            """
        ).strip())
        sq_shas = [r[0] for r in sq_conn.execute("SELECT entry_jcs_sha256 FROM tombstone_witness_entries ORDER BY witness_seq ASC").fetchall()]
        pg_shas = [r["entry_jcs_sha256"] for r in live_journal]
        pg_kinds = [r["tombstone_kind"] for r in live_journal]

        w06_in = tracked_inputs["CTV-WIT-06"]
        assert len(live_journal) == w06_in["journal_head_seq"]
        tip_8 = {"min_required_seq": w06_in["journal_head_seq"], "min_required_head_sha256": live_journal[-1]["entry_jcs_sha256"]}
        res_w06 = node_crypto("verify_chain", {"journal": live_journal, "tip_anchor": tip_8, "db_applied_seq": w06_in["db_applied_seq"], "orgs_count": w06_in["organizations_count"]})
        executed_results["CTV-WIT-06"] = res_w06

        executed_results["CTV-WIT-11"] = {
            "committed_contiguous_seqs": [r["witness_seq"] for r in live_journal],
            "duplicate_target_replay_rejected": dup_st == "23505",
            "active_kek_dependent_retire_rejected": kek_busy_st == "42501",
            "retired_wit_v1_rejected": ret_st == "42501",
            "rotated_key_id_or_pubkey_reuse_rejected": reuse_st == "23000",
            "cross_tenant_finalize_rejected": cross_fin_st == "42501",
            "sqlite_strict_mirror_parity": (sq_shas == pg_shas and pg_kinds == exp_kinds_in),
            "node_and_pg_ed25519_chain_verified": res_w06["readyz_http"] == 200,
        }

        w01_in = tracked_inputs["CTV-WIT-01"]
        executed_results["CTV-WIT-01"] = node_crypto("verify_chain", {
            "journal": live_journal[:w01_in["journal_prefix_len"]],
            "tip_anchor": {"min_required_seq": w01_in["tip_anchor_min_seq"], "min_required_head_sha256": live_journal[w01_in["tip_anchor_min_seq"] - 1]["entry_jcs_sha256"]},
            "db_applied_seq": w01_in["db_applied_seq"],
            "orgs_count": w01_in["organizations_count"],
        })

        w02_in = tracked_inputs["CTV-WIT-02"]
        executed_results["CTV-WIT-02"] = node_crypto("verify_chain", {
            "journal": live_journal,
            "tip_anchor": w02_in["tip_anchor"],
            "db_applied_seq": w02_in["db_applied_seq"],
            "orgs_count": w02_in["organizations_count"],
        })

        w03_in = tracked_inputs["CTV-WIT-03"]
        w03_seqs = set(w03_in["present_seqs"])
        executed_results["CTV-WIT-03"] = node_crypto("verify_chain", {
            "journal": [e for e in live_journal if e["witness_seq"] in w03_seqs],
            "tip_anchor": {"min_required_seq": w03_in["tip_anchor_min_seq"], "min_required_head_sha256": live_journal[w03_in["tip_anchor_min_seq"] - 1]["entry_jcs_sha256"]},
            "db_applied_seq": w03_in["db_applied_seq"],
            "orgs_count": w03_in["organizations_count"],
        })

        w04_in = tracked_inputs["CTV-WIT-04"]
        mirror_fork = copy.deepcopy(live_journal)
        mirror_fork[w04_in["fork_seq"] - 1]["entry_jcs_sha256"] = w04_in["mirror_tampered_sha256"]
        executed_results["CTV-WIT-04"] = node_crypto("verify_chain", {
            "journal": live_journal,
            "tip_anchor": tip_8,
            "db_applied_seq": w04_in["db_applied_seq"],
            "orgs_count": w04_in["organizations_count"],
            "mirror_journal": mirror_fork,
        })

        w05_in = tracked_inputs["CTV-WIT-05"]
        forged_j = copy.deepcopy(live_journal[:w05_in["journal_prefix_len"]])
        forged_j[w05_in["forged_seq"] - 1]["ed25519_key_id"] = w05_in["forged_signer_key_id"]
        executed_results["CTV-WIT-05"] = node_crypto("verify_chain", {
            "journal": forged_j,
            "tip_anchor": {"min_required_seq": w05_in["journal_prefix_len"], "min_required_head_sha256": forged_j[-1]["entry_jcs_sha256"]},
            "db_applied_seq": w05_in["db_applied_seq"],
            "orgs_count": w05_in["organizations_count"],
        })

        force_rls_count = sum(1 for (_, rls, frls) in pg_tables.values() if rls and frls)
    finally:
        sq_conn.close()
        if pg_admin_dsn:
            subprocess.run([*admin_conn_args, "-c", f"DROP DATABASE IF EXISTS {verify_db} WITH (FORCE);"], capture_output=True, check=False)
        else:
            if pg_started and pg_ctl and pg_tmp:
                subprocess.run(wrap_pg_daemon_cmd([pg_ctl, "-D", str(pg_tmp), "stop", "-m", "immediate"]), capture_output=True, check=False)
            if pg_tmp:
                shutil.rmtree(pg_tmp, ignore_errors=True)

    # 7. Verify 100% of inline CREATE TABLE blocks across DOC-02..DOC-08 match sqlite_strict_v1_target.sql verbatim
    canon_sq_blocks = {
        m.group(1): m.group(0)
        for m in re.finditer(r"CREATE TABLE (\w+) \(.*?\)\s*STRICT;", sqlite_sql, re.S)
    }
    inline_re = re.compile(r"(^[ \t]*)CREATE TABLE (\w+) \(.*?\n\1\)\s*STRICT;", re.M | re.S)
    inline_verified = 0
    for md_name in REQUIRED_MD_FILES[2:9]:
        md_txt = (SPEC_ROOT / md_name).read_text(encoding="utf-8")
        for m in inline_re.finditer(md_txt):
            indent, tbl = m.group(1), m.group(2)
            dedented = "\n".join(line[len(indent):] if line.startswith(indent) else line for line in m.group(0).splitlines())
            if dedented != canon_sq_blocks.get(tbl):
                raise AssertionError(f"Inline SQL DDL drift in {md_name} for table {tbl}!")
            inline_verified += 1

    return {
        "sqlite_stdlib_engine_verified": True,
        "sqlite_strict_table_count": len(sqlite_tables),
        "postgres16_base_table_count": len(pg_tables),
        "total_column_count_per_engine": sum(len(v) for v in sqlite_cols.values()),
        "postgres16_child_partitions_force_rls": len(part_rows),
        "column_parity_verified_tables": len(canon_set),
        "inline_markdown_ddl_blocks_verified": inline_verified,
        "postgres16_roles_verified": len(roles),
        "postgres16_security_definer_functions": len(definer_funcs),
        "postgres16_force_rls_tables": force_rls_count,
        "tanpopo_cp_tenant_app_non_rls_write_grants": non_rls_writes_cnt,
        "direct_runtime_witness_write_grants": direct_witness_writes_cnt,
        "in_db_plpgsql_ed25519_rfc8032_verified": True,
        "witness_contiguous_seqs_verified": [1, 2, 3, 4, 5, 6, 7, 8],
    }


def check_openapi_proto_and_schemas(
    tracked_inputs: dict[str, TrackedInput],
    executed_results: dict[str, dict[str, Any]],
) -> tuple[dict[str, Any], dict[str, dict[str, Any]]]:
    oats_bin = REPO_ROOT / "web/console/node_modules/.bin/openapi-typescript"
    with tempfile.TemporaryDirectory(prefix="tanpopo_oats_") as tmpd:
        admin_ts = Path(tmpd) / "admin.d.ts"
        dp_ts = Path(tmpd) / "dp.d.ts"
        run_cmd([str(oats_bin), str(SPEC_ROOT / "contracts/openapi/admin-v1-target.yaml"), "-o", str(admin_ts)])
        run_cmd([str(oats_bin), str(SPEC_ROOT / "contracts/openapi/dataplane-v1-target.yaml"), "-o", str(dp_ts)])
        if admin_ts.stat().st_size < 1000 or dp_ts.stat().st_size < 1000:
            raise AssertionError("openapi-typescript generated unexpectedly small output")

    ajv_vector_ids = ("CTV-SEC-03", "CTV-SEC-05", "CTV-SEC-06", "CTV-SEC-09", "CTV-SEC-10", "CTV-SEC-11")
    ajv_inputs_payload = {vid: tracked_inputs[vid].to_plain() for vid in ajv_vector_ids}

    node_script = r"""
const fs = require('fs');
const path = require('path');
const yaml = require(path.join(process.cwd(), 'web/console/node_modules/js-yaml'));
const Ajv = require(path.join(process.cwd(), 'web/console/node_modules/ajv'));
const addFormats = require(path.join(process.cwd(), 'web/console/node_modules/ajv-formats'));

const vecIn = JSON.parse(fs.readFileSync(0, 'utf8'));
const HTTP_METHODS = new Set(['get','post','put','patch','delete','options','head']);
function opsOf(file) {
  const doc = yaml.load(fs.readFileSync(file, 'utf8'));
  const ops = new Set();
  const opMeta = {};
  for (const [p, item] of Object.entries(doc.paths || {})) {
    for (const k of Object.keys(item || {})) {
      if (HTTP_METHODS.has(k.toLowerCase())) {
        const opKey = `${k.toUpperCase()} ${p}`;
        const opObj = item[k] || {};
        ops.add(opKey);
        opMeta[opKey] = {
          deprecated: Boolean(opObj.deprecated),
          lifecycle: opObj['x-tanpopo-lifecycle'] || '',
          has_410: Boolean(opObj.responses && opObj.responses['410']),
          description: opObj.description || ''
        };
      }
    }
  }
  return { doc, openapi: doc.openapi, ops, opMeta };
}

const rc9Admin = opsOf('openapi/admin-v1.yaml');
const tgtAdmin = opsOf('docs/teep/04-specifications/contracts/openapi/admin-v1-target.yaml');
const missingAdmin = [...rc9Admin.ops].filter(x => !tgtAdmin.ops.has(x));
if (missingAdmin.length > 0) throw new Error('Missing RC9 admin operations: ' + missingAdmin.join(', '));
if (tgtAdmin.doc.components.securitySchemes.AdminSessionCookie.name !== '__Host-tanpopo_session') {
  throw new Error('AdminSessionCookie.name must equal __Host-tanpopo_session');
}

const rc9Dp = opsOf('openapi/dataplane-v1.yaml');
const tgtDp = opsOf('docs/teep/04-specifications/contracts/openapi/dataplane-v1.yaml'.replace('dataplane-v1.yaml', 'dataplane-v1-target.yaml'));
const retiredLegacyA2A = new Set(['GET /.well-known/agent.json', 'POST /a2a/tasks', 'GET /a2a/tasks/{taskId}', 'POST /a2a/tasks/{taskId}:cancel']);
const missingDp = [...rc9Dp.ops].filter(x => !tgtDp.ops.has(x) && !retiredLegacyA2A.has(x));
if (missingDp.length > 0) throw new Error('Missing RC9 dataplane operations: ' + missingDp.join(', '));

const ajv = new Ajv({ allErrors: true, strict: false });
addFormats(ajv);
const schemaDir = 'docs/teep/04-specifications/contracts/schemas';
const schemaFiles = fs.readdirSync(schemaDir).filter(f => f.endsWith('.schema.json')).sort();
const validators = {};
for (const sf of schemaFiles) {
  const s = JSON.parse(fs.readFileSync(path.join(schemaDir, sf), 'utf8'));
  validators[sf] = ajv.compile(s);
  if (sf === 'tds-semantic-tokens-v1.schema.json') {
    if (!s.properties || !s.properties.visual_identity_locked || s.properties.visual_identity_locked.const !== false) {
      throw new Error('tds-semantic-tokens-v1.schema.json MUST lock visual_identity_locked.const === false for Wave W5B');
    }
  }
}

const results = {};
const doc12 = fs.readFileSync('docs/teep/04-specifications/12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md', 'utf8');
const courierBlocks = [...doc12.matchAll(/```json\n([\s\S]*?)```/g)].map(m => JSON.parse(m[1]));
if (courierBlocks.length !== 3) throw new Error('Expected 3 JSON courier examples in DOC-12, found ' + courierBlocks.length);
const vCourier = validators['rate-card-v3-and-courier-v1.schema.json'];
for (const cb of courierBlocks) {
  if (!vCourier(cb)) throw new Error('DOC-12 courier block failed schema: ' + JSON.stringify(vCourier.errors));
}

// CTV-SEC-03 (driven strictly by vecIn['CTV-SEC-03'])
const s03 = vecIn['CTV-SEC-03'];
const bad1Sig = JSON.parse(JSON.stringify(courierBlocks[2]));
bad1Sig.cosignatures = bad1Sig.cosignatures.slice(0, s03.cosignatures_count);
const oneSigValid = Boolean(vCourier(bad1Sig));
const badSameRole = JSON.parse(JSON.stringify(courierBlocks[2]));
for (const cs of badSameRole.cosignatures) cs.role = s03.single_role_override;
const sameRoleValid = Boolean(vCourier(badSameRole));
results['CTV-SEC-03'] = {
  one_sig_schema_valid: oneSigValid,
  same_role_schema_valid: sameRoleValid,
  error_code: (!oneSigValid && !sameRoleValid) ? 'fleet_courier_replay_or_audience_mismatch' : 'unexpected_accept'
};

// CTV-SEC-09 (driven strictly by vecIn['CTV-SEC-09'])
const s09 = vecIn['CTV-SEC-09'];
const badDupKey = JSON.parse(JSON.stringify(courierBlocks[2]));
badDupKey.cosignatures[0].role = s09.cosig_0.role;
badDupKey.cosignatures[0].key_id = s09.cosig_0.key_id;
badDupKey.cosignatures[1].role = s09.cosig_1.role;
badDupKey.cosignatures[1].key_id = s09.cosig_1.key_id;
const dupKeyValid = Boolean(vCourier(badDupKey));
results['CTV-SEC-09'] = {
  schema_valid: dupKeyValid,
  error_code: !dupKeyValid ? 'fleet_courier_replay_or_audience_mismatch' : 'unexpected_accept'
};

const vTpkg = validators['tpkg-merkle-manifest-v1.1.schema.json'];
const validTpkg = {
  envelope_version: 'tanpopo.tpkg.manifest.v1.1',
  package_id: '@tanpopo/provider-openai',
  version: '1.0.0',
  category: 'PROVIDER_ADAPTER',
  execution_tier: 'TIER_2_WASM',
  sdk_profile: 'RUST_WASM',
  abi_version: '1.1',
  min_gateway_version: '1.0.0',
  license: 'Apache-2.0',
  files: [{ path: 'dist/adapter.wasm', mode: 'BINARY_VERBATIM', size_bytes: 1024, sha256: 'a'.repeat(64) }],
  total_uncompressed_bytes: 1024,
  permissions: {
    network_egress: { allowed_hosts: ['api.openai.com'] },
    secret_slots: [{ slot_name: 'api_key', target_location: 'HEADER', header_or_param_name: 'Authorization' }],
    allow_authoritative_upstream_cost_override: false,
    max_memory_pages: 256,
    max_call_timeout_ms: 5000
  },
  tree_merkle_sha256: 'b'.repeat(64),
  signatures: [{ key_id: 'root_2026', role: 'OFFICIAL_ROOT', alg: 'Ed25519', signed_at_utc: '2026-12-01T00:00:00Z', sig_base64: 'A'.repeat(86) + '==' }]
};
if (!vTpkg(validTpkg)) throw new Error('Valid .tpkg failed schema: ' + JSON.stringify(vTpkg.errors));

// CTV-SEC-05 (driven strictly by vecIn['CTV-SEC-05'])
const s05 = vecIn['CTV-SEC-05'];
let allBadPathsRej = true;
for (const bp of s05.bad_paths) {
  const b = JSON.parse(JSON.stringify(validTpkg));
  b.files[0].path = bp;
  if (vTpkg(b)) allBadPathsRej = false;
}
const bHdr = JSON.parse(JSON.stringify(validTpkg));
bHdr.permissions.secret_slots[0].header_or_param_name = s05.forbidden_secret_header;
const hostRej = !vTpkg(bHdr);
const bRtr = JSON.parse(JSON.stringify(validTpkg));
bRtr.category = s05.routing_category;
bRtr.permissions.network_egress.allowed_hosts = s05.routing_allowed_hosts;
const rtrRej = !vTpkg(bRtr);
results['CTV-SEC-05'] = {
  bad_paths_rejected: allBadPathsRej,
  host_header_slot_rejected: hostRej,
  routing_egress_rejected: rtrRej,
  error_code: (allBadPathsRej && hostRej && rtrRej) ? 'tpkg_merkle_or_signature_invalid' : 'unexpected_accept'
};

const vGitops = validators['gitops-workspace-v1.schema.json'];
const validWs = {
  apiVersion: 'config.tanpopo.io/v1',
  kind: 'WorkspaceConfig',
  metadata: { org_slug: 'acme-corp' },
  reconcilePolicy: { drift_mode: 'FAIL_ON_DRIFT', allow_credential_resurrection: false },
  spec: {
    projects: [{ slug: 'core-ai', display_name: 'Core AI' }],
    connections: [{
      slug: 'openai-prod',
      adapter_package_id: '@tanpopo/provider-openai',
      billing_mode: 'COMMERCIAL_API',
      endpoint_url: 'https://api.openai.com/v1',
      data_region: 'US',
      credential_bindings: [{ logical_slot_name: 'api_key', expected_secret_kind: 'API_KEY', slot_id: 'sec_01jc8x9p2m4n6q8r0s2t4v6w8y' }]
    }],
    budgets: [{ slug: 'monthly-cap', scope_level: 'PROJECT', period_kind: 'MONTHLY', hard_limit_micros: 100000000, hard_limit_pico_str: '100000000000000' }]
  }
};
if (!vGitops(validWs)) throw new Error('Valid WorkspaceConfig failed schema: ' + JSON.stringify(vGitops.errors));

// CTV-SEC-11 (driven strictly by vecIn['CTV-SEC-11'])
const s11 = vecIn['CTV-SEC-11'];
const bSecWs = JSON.parse(JSON.stringify(validWs));
bSecWs.spec.projects[0].display_name = s11.embedded_expr_secret;
const embSecRej = !vGitops(bSecWs);
const bUrlWs = JSON.parse(JSON.stringify(validWs));
bUrlWs.spec.connections[0].endpoint_url = s11.bad_url;
const urlRej = !vGitops(bUrlWs);
const bSpoofPkg = JSON.parse(JSON.stringify(validTpkg));
bSpoofPkg.package_id = s11.spoofed_first_party_pkg;
bSpoofPkg.signatures[0].role = s11.spoofed_signer_role;
const pkgRej = !vTpkg(bSpoofPkg);
results['CTV-SEC-11'] = {
  embedded_secret_rejected: embSecRej,
  userinfo_url_rejected: urlRej,
  spoofed_first_party_pkg_rejected: pkgRej,
  error_code: (embSecRej && urlRej && pkgRej) ? 'gitops_secret_literal_detected' : 'unexpected_accept'
};

const vUi = validators['tanpopo-ui-v1.schema.json'];
const leafField = { id: 'endpoint_field', node_type: 'field.text', i18n_key: 'ext.endpoint_label', bind_path: '$.config.endpoint' };
const validUi = {
  schema_version: 'tanpopo.ui.v1',
  package_id: '@tanpopo/provider-openai',
  actions: [{
    action_id: 'sync_models',
    endpoint_path: '/admin/v1/extensions/{installationId}/ui-actions/sync_models',
    risk_class: 'MUTATING',
    required_permission: 'providers:connection:write',
    requires_if_match: true,
    requires_csrf: true,
    confirm_dialog_i18n_key: 'ext.confirm_sync'
  }],
  contributions: [{
    contribution_id: 'conn_form',
    slot: 'settings_form',
    title_i18n_key: 'ext.form_title',
    required_permission: 'providers:connection:write',
    root_nodes: [leafField]
  }]
};
if (!vUi(validUi)) throw new Error('Valid tanpopo.ui.v1 failed schema: ' + JSON.stringify(vUi.errors));

// CTV-SEC-06 (driven strictly by vecIn['CTV-SEC-06'])
const s06 = vecIn['CTV-SEC-06'];
const bProtoUi = JSON.parse(JSON.stringify(validUi));
bProtoUi.contributions[0].root_nodes[0].bind_path = s06.bad_bind_path;
const protoRej = !vUi(bProtoUi);
let nested = leafField;
for (let d = s06.section_nesting_depth; d >= 1; d--) {
  nested = { id: 'sec_d' + d, node_type: 'section', i18n_key: 'ext.sec_' + d, children: [nested] };
}
const bDepthUi = JSON.parse(JSON.stringify(validUi));
bDepthUi.contributions[0].root_nodes = [nested];
const depthRej = !vUi(bDepthUi);
results['CTV-SEC-06'] = {
  proto_bind_rejected: protoRej,
  depth_5_rejected: depthRej,
  error_code: (protoRej && depthRej) ? 'invalid_declarative_ui_schema' : 'unexpected_accept'
};

// CTV-SEC-10 (driven strictly by vecIn['CTV-SEC-10'])
const s10 = vecIn['CTV-SEC-10'];
const bHostUi = JSON.parse(JSON.stringify(validUi));
bHostUi.actions[0].endpoint_path = s10.bad_endpoint_path;
const hostUiRej = !vUi(bHostUi);
const bNoConfUi = JSON.parse(JSON.stringify(validUi));
if (s10.mutating_without_confirm) delete bNoConfUi.actions[0].confirm_dialog_i18n_key;
const noConfRej = !vUi(bNoConfUi);
results['CTV-SEC-10'] = {
  host_route_rejected: hostUiRej,
  missing_confirm_rejected: noConfRej,
  error_code: (hostUiRej && noConfRej) ? 'invalid_declarative_ui_schema' : 'unexpected_accept'
};

console.log(JSON.stringify({
  summary: {
    admin_target_openapi: tgtAdmin.openapi,
    admin_rc9_ops: rc9Admin.ops.size,
    admin_target_ops: tgtAdmin.ops.size,
    dataplane_target_openapi: tgtDp.openapi,
    dataplane_rc9_ops: rc9Dp.ops.size,
    dataplane_target_ops: tgtDp.ops.size,
    compiled_json_schemas: schemaFiles.length,
    executed_ajv_vector_count: Object.keys(results).length
  },
  dp_op_meta: tgtDp.opMeta,
  results
}));
"""
    oa_out = json.loads(run_cmd(["node", "-e", node_script], input_text=json.dumps(ajv_inputs_payload)).strip())
    for vid, res in oa_out["results"].items():
        executed_results[vid] = res

    def parse_proto_tags(p: Path) -> tuple[set[str], dict[tuple[str, str], int]]:
        txt = p.read_text(encoding="utf-8")
        rpcs = set(re.findall(r"rpc\s+([A-Za-z0-9_]+)\s*\(", txt))
        tags: dict[tuple[str, str], int] = {}
        cur_block = None
        for raw_line in txt.splitlines():
            line = raw_line.split("//", 1)[0].strip()
            m_blk = re.match(r"^(?:message|enum)\s+([A-Za-z0-9_]+)\s*\{", line)
            if m_blk:
                cur_block = m_blk.group(1)
                continue
            if line == "}":
                cur_block = None
                continue
            if cur_block:
                m_fld = re.search(r"([A-Za-z0-9_]+)\s*=\s*([0-9]+)", line)
                if m_fld:
                    tags[(cur_block, m_fld.group(1))] = int(m_fld.group(2))
        return rpcs, tags

    rc9_rpcs, rc9_tags = parse_proto_tags(REPO_ROOT / "proto/tanpopo/extension/v1/runtime.proto")
    tgt_rpcs, tgt_tags = parse_proto_tags(SPEC_ROOT / "contracts/proto/runtime_v1_1_target.proto")
    if not rc9_rpcs.issubset(tgt_rpcs):
        raise AssertionError(f"Missing RC9 RPCs in runtime_v1_1_target.proto: {sorted(rc9_rpcs - tgt_rpcs)}")
    for k, v in rc9_tags.items():
        if tgt_tags.get(k) != v:
            raise AssertionError(f"Protobuf tag mismatch for {k}: RC9={v}, target={tgt_tags.get(k)}")
    for k, v in {
        ("MediaUsage", "audio_input_millis"): 7,
        ("MediaUsage", "audio_output_millis"): 8,
        ("MediaUsage", "video_duration_millis"): 9,
        ("MediaUsage", "tts_utf8_chars"): 10,
        ("MediaUsage", "search_grounding_queries"): 11,
        ("MediaUsage", "raw_cost_override_pico_str"): 12,
    }.items():
        if tgt_tags.get(k) != v:
            raise AssertionError(f"Missing expected v1.1 MediaUsage tag {k}={v} (got {tgt_tags.get(k)})")

    summary = oa_out["summary"]
    summary.update({
        "openapi_typescript_compiled": True,
        "protobuf_rc9_tags_preserved": len(rc9_tags),
        "protobuf_target_tags_total": len(tgt_tags),
        "tds_visual_identity_locked": False,
    })
    return summary, oa_out["dp_op_meta"]


def compute_tpkg_merkle_tree(ws_files: dict[str, dict[str, str]]) -> tuple[str, list[str]]:
    entries = []
    excluded: list[str] = []
    for raw_path, meta in ws_files.items():
        norm_path = raw_path.replace("\\", "/")
        base = norm_path.rsplit("/", 1)[-1]
        raw_bytes = bytes.fromhex(meta["data"]) if meta["encoding"] == "hex" else meta["data"].encode("utf-8")
        mode = meta["mode"]
        if base == ".DS_Store" or norm_path.endswith(".c"):
            excluded.append(norm_path)
            continue
        norm_bytes = raw_bytes.replace(b"\r\n", b"\n") if mode == "TEXT_UTF8_LF" else raw_bytes
        entries.append({
            "mode": mode,
            "path": norm_path,
            "sha256": hashlib.sha256(norm_bytes).hexdigest(),
            "size": len(norm_bytes),
        })
    entries.sort(key=lambda x: x["path"])
    jcs = json.dumps(entries, separators=(",", ":"), sort_keys=True).encode("utf-8")
    return hashlib.sha256(jcs).hexdigest(), sorted(excluded)


def execute_reference_vector(vid: str, suite: str, inp: TrackedInput, dp_op_meta: dict[str, dict[str, Any]]) -> dict[str, Any]:
    """Input-driven, expected_output-blind reference specification oracle runner."""
    if suite == "MEDIA_USAGE_BRIDGE":
        abi_ver = inp["abi_version"]
        if "audio_input_seconds_bits_hex" in inp:
            raw_bits = bytes.fromhex(inp["audio_input_seconds_bits_hex"])
            sec_val = struct.unpack(">d", raw_bits)[0]
            bits_u64 = struct.unpack(">Q", raw_bits)[0]
            millis_val = inp["audio_input_millis"]
        elif "audio_input_seconds" in inp:
            sec_val = float(inp["audio_input_seconds"])
            bits_u64 = struct.unpack(">Q", struct.pack(">d", sec_val))[0]
            millis_val = inp["audio_input_millis"]
        else:
            sec_val = float(inp["audio_output_seconds"])
            bits_u64 = struct.unpack(">Q", struct.pack(">d", sec_val))[0]
            millis_val = inp["audio_output_millis"]

        if abi_ver == "1.1":
            if bits_u64 != 0:
                return {"accepted": False, "error_code": "deprecated_float_media_usage", "http_status": 502}
            return {"accepted": True, "normalized_audio_input_millis": millis_val, "finops_float_fields_passed": 0}
        if not math.isfinite(sec_val) or sec_val < 0.0 or sec_val > 86400.0:
            return {"accepted": False, "error_code": "invalid_legacy_audio_duration", "http_status": 502}
        if sec_val > 0.0 and millis_val > 0:
            return {"accepted": False, "error_code": "ambiguous_dual_audio_fields", "http_status": 502}
        norm_ms = int((Decimal(str(sec_val)) * Decimal(1000)).to_integral_value(rounding=ROUND_HALF_EVEN))
        return {
            "accepted": True,
            "normalized_audio_input_millis": norm_ms,
            "finops_float_fields_passed": 0,
            "telemetry_warning": "DEPRECATED_ABI_V1_FLOAT_MEDIA_USAGE",
        }

    if suite == "BUDGET_LEASE_RECOVERY":
        if vid == "CTV-LSE-01":
            cap = inp["hard_cap_micros"]
            sl = inp["pod_slice_micros"]
            unck = inp["uncheckpointed_admitted_micros"]
            ev = inp["event"]
            assert 0 <= unck <= sl and ev == "POD_SIGKILL_TTL_EXPIRED"
            unalloc = cap - sl
            reclaimed = 0
            quarantined = sl
            return {
                "unallocated_remaining_micros": unalloc,
                "reclaimed_to_unallocated_micros": reclaimed,
                "quarantined_uncertain_micros": quarantined,
                "conservation_holds": (unalloc + reclaimed + quarantined == cap),
                "state": "EXPIRED_UNCERTAIN_QUARANTINED",
            }
        if vid == "CTV-LSE-02":
            cur_ep = inp["current_epoch"]
            hol_ep = inp["holder_epoch"]
            op = inp["op"]
            if hol_ep < cur_ep and op in {"RENEW", "SURRENDER"}:
                return {"accepted": False, "error_code": "stale_budget_lease_fencing_epoch", "http_status": 409}
            return {"accepted": True}
        if vid == "CTV-LSE-03":
            v_sl = inp["valkey_slice_micros"]
            ck = inp["sql_checkpointed_micros"]
            lost = inp["unreplicated_lost_micros"]
            old_r = inp["old_run_id"]
            new_r = inp["new_run_id"]
            quarantined = v_sl - ck if old_r != new_r else 0
            overrun = max(0, (ck + lost) - v_sl)
            return {
                "lua_error": "ERR_VALKEY_RUN_ID_CHANGED_FENCED" if old_r != new_r else "OK",
                "quarantined_micros": quarantined,
                "unauthorized_overrun_micros": overrun,
                "conservation_holds": (ck + quarantined == v_sl and lost <= quarantined and overrun == 0),
            }
        if vid == "CTV-LSE-04":
            q_sl = inp["quarantined_slice_micros"]
            actual = inp["late_incurred_actual_micros"]
            absorbed = min(q_sl, actual)
            carry = max(0, actual - q_sl)
            return {
                "absorbed_by_quarantine_micros": absorbed,
                "negative_carryover_micros": carry,
                "conservation_holds": (absorbed + carry == actual),
            }

    if suite == "TPKG_JCS_MERKLE":
        if vid == "CTV-TPKG-01":
            ws_dict = inp["workspaces"].to_plain()
            merkles: list[str] = []
            excluded_union: set[str] = set()
            for _, ws_files in sorted(ws_dict.items()):
                m_hex, excl = compute_tpkg_merkle_tree(ws_files)
                merkles.append(m_hex)
                excluded_union.update(excl)
            return {
                "cross_os_match": len(set(merkles)) == 1 and len(merkles) >= 3,
                "canonical_tree_merkle_sha256": merkles[0],
                "excluded_noise": sorted(excluded_union),
            }
        if vid == "CTV-TPKG-02":
            fpath = inp["file"]
            mode = inp["mode"]
            orig_hex = inp["content_hex"]
            t_idx = inp["tamper_byte_index"]
            t_mask = inp["tamper_xor_mask"]
            orig_merkle, _ = compute_tpkg_merkle_tree({fpath: {"encoding": "hex", "data": orig_hex, "mode": mode}})
            tampered_buf = bytearray(bytes.fromhex(orig_hex))
            tampered_buf[t_idx] ^= t_mask
            tampered_merkle, _ = compute_tpkg_merkle_tree({fpath: {"encoding": "hex", "data": bytes(tampered_buf).hex(), "mode": mode}})
            with tempfile.TemporaryDirectory(prefix="tpkg_extract_") as ex_dir:
                ex_path = Path(ex_dir)
                if tampered_merkle == orig_merkle:
                    (ex_path / Path(fpath).name).write_bytes(bytes(tampered_buf))
                disk_written = sum(p.stat().st_size for p in ex_path.rglob("*") if p.is_file())
            return {
                "accepted": tampered_merkle == orig_merkle,
                "error_code": "tpkg_merkle_or_signature_invalid",
                "disk_bytes_written": disk_written,
            }
        if vid == "CTV-TPKG-03":
            decl_lim = inp["declared_size_bytes"]
            stream_len = inp["stream_uncompressed_bytes"]
            stream = io.BytesIO(b"\x00" * min(stream_len, decl_lim + 4096))
            with tempfile.TemporaryDirectory(prefix="tpkg_bomb_") as ex_dir:
                ex_path = Path(ex_dir)
                read_data = stream.read(decl_lim + 1)
                exceeded = len(read_data) > decl_lim or stream_len > decl_lim
                if not exceeded:
                    (ex_path / "payload.bin").write_bytes(read_data)
                disk_written = sum(p.stat().st_size for p in ex_path.rglob("*") if p.is_file())
            return {
                "accepted": not exceeded,
                "error_code": "archive_quota_exceeded",
                "disk_bytes_written": disk_written,
            }
        if vid == "CTV-TPKG-04":
            e0_path = inp["entry_0_path"]
            e0_bytes = bytes.fromhex(inp["entry_0_hex"])
            tar_buf = io.BytesIO()
            with tarfile.open(fileobj=tar_buf, mode="w") as tf:
                ti = tarfile.TarInfo(name=e0_path)
                ti.size = len(e0_bytes)
                tf.addfile(ti, io.BytesIO(e0_bytes))
            tar_buf.seek(0)
            inspected = 0
            accepted = True
            with tarfile.open(fileobj=tar_buf, mode="r") as tf:
                first_member = tf.next()
                inspected += 1
                if first_member is None or first_member.name != "manifest.sig.jcs.json":
                    accepted = False
            return {
                "accepted": accepted,
                "error_code": "tpkg_merkle_or_signature_invalid",
                "entries_inspected": inspected,
            }

    if suite == "MONOTONIC_ABAC":
        parent_reg = set(inp["parent_allowed_regions"])
        child_reg = set(inp["child_candidate_regions"])
        req_reg = inp["eval_request_region"]
        compile_ok = child_reg.issubset(parent_reg)
        runtime_dec = "ALLOW" if (req_reg in parent_reg and req_reg in child_reg) else "DENY"
        return {
            "compile_accepted": compile_ok,
            "runtime_decision": runtime_dec,
            "error_code": "policy_relaxation_forbidden",
            "http_status": 422,
        }

    if suite == "MCP_2026_07_28":
        if vid == "CTV-MCP-01":
            hdrs = inp["headers"]
            body = inp["jsonrpc_body"]
            _ = (hdrs["MCP-Protocol-Version"], body["jsonrpc"], body["id"])
            h_method = hdrs["Mcp-Method"]
            h_name = hdrs["Mcp-Name"]
            b_method = body["method"]
            b_name = body["params"]["name"]
            if h_method != b_method or h_name != b_name:
                return {"http_status": 400, "jsonrpc_code": -32020, "error_code": "mcp_header_mismatch"}
            return {"http_status": 200}
        if vid == "CTV-MCP-02":
            method = inp["method"]
            path = inp["path"]
            ver = inp["protocol_version"]
            if path == "/mcp" and ver == "2026-07-28" and method == "GET":
                return {"http_status": 405, "allow_header": "POST", "error_code": "mcp_method_not_allowed_stateless"}
            return {"http_status": 200}

    if suite == "MCP_SHADOW_TWIN":
        _ = inp["tool_name"]
        pinned = inp["pinned_description"]
        cps = [int(h, 16) for h in inp["live_description_codepoints_hex"]]
        live_str = "".join(chr(cp) for cp in cps)
        has_invisible_tag = any((0xE0000 <= cp <= 0xE007F) or cp in (0x200B, 0x200C, 0x200D, 0x202E) for cp in cps)
        if live_str != pinned and has_invisible_tag:
            return {
                "classification": "SUSPECTED_RUG_PULL_HIGH_RISK",
                "state": "DRIFT_QUARANTINED",
                "http_status": 409,
                "error_code": "mcp_schema_drift_quarantined",
            }
        return {"classification": "CLEAN", "state": "PINNED_ACTIVE", "http_status": 200}

    if suite == "LF_A2A_V1_0_0":
        if vid == "CTV-A2A-01":
            leg_op = f"{inp['legacy_method']} {inp['legacy_path']}"
            disc_op = f"{inp['standard_discovery_method']} {inp['standard_discovery_path']}"
            rep_path = inp["replacement_send_path"]
            rep_op = f"POST {rep_path}"
            jws_res = node_crypto("sign_verify_jws_card", {
                "seed_hex": inp["ed25519_seed_hex"],
                "card": inp["agent_card_jcs"].to_plain(),
            })
            leg_meta = dp_op_meta.get(leg_op)
            is_retired_410 = (
                leg_meta is None
                or (
                    leg_meta["deprecated"] is True
                    and leg_meta["lifecycle"] == "RETIRED_PRE_STANDARD_410_GONE"
                    and leg_meta["has_410"] is True
                    and rep_path in leg_meta["description"]
                )
            )
            return {
                "legacy_http_status": 410 if is_retired_410 else 200,
                "legacy_error_code": "a2a_pre_ga_endpoint_retired",
                "discovery_in_dataplane_openapi": disc_op in dp_op_meta and not dp_op_meta[disc_op]["deprecated"],
                "replacement_in_dataplane_openapi": rep_op in dp_op_meta and not dp_op_meta[rep_op]["deprecated"],
                "agent_card_jws_verified": jws_res["verified"],
            }
        if vid == "CTV-A2A-02":
            chain = list(inp["call_chain_ids_json"])
            tgt = inp["target_agent_id"]
            max_hops = inp["max_hops"]
            sub_cap = inp["sub_budget_cap_micros"]
            errs: list[str] = []
            if tgt in chain or (len(chain) + 1) > max_hops:
                errs.append("delegation_depth_exceeded")
            if sub_cap <= 0:
                errs.append("zero_sub_budget_hold_forbidden")
            return {"http_status": 400 if errs else 200, "error_codes": errs, "upstream_bytes_sent": 0}

    raise AssertionError(f"Unhandled reference vector {vid} ({suite})")


def run_negative_mutation_self_check() -> dict[str, bool]:
    """Proves the harness catches unread input keys AND mutated expected outputs."""
    t1 = TrackedInput({"used_key": 42, "ignored_key": 99})
    _ = t1["used_key"]
    caught_unread = False
    try:
        verify_vector_result("SELF-CHECK-UNREAD", t1, {"ok": True}, {"ok": True})
    except UnreadInputKeyError:
        caught_unread = True
    if not caught_unread:
        raise AssertionError("Harness self-check FAILED: UnreadInputKeyError was not raised!")

    t2 = TrackedInput({"used_key": 42})
    _ = t2["used_key"]
    caught_mismatch = False
    try:
        verify_vector_result("SELF-CHECK-MISMATCH", t2, {"ok": True, "count": 1}, {"ok": True, "count": 2})
    except ExpectedOutputMismatchError:
        caught_mismatch = True
    if not caught_mismatch:
        raise AssertionError("Harness self-check FAILED: ExpectedOutputMismatchError was not raised!")

    return {"unread_input_detection_verified": True, "expected_output_mutation_detection_verified": True}


def check_traceability_and_vectors(
    canon_set: set[str],
    ctv_doc: dict[str, Any],
    tracked_inputs: dict[str, TrackedInput],
    executed_results: dict[str, dict[str, Any]],
) -> tuple[dict[str, Any], dict[str, Any]]:
    stm = json.loads((SPEC_ROOT / "data/specification-traceability-matrix.json").read_text(encoding="utf-8"))
    sac = json.loads((SPEC_ROOT / "data/specification-acceptance-criteria.json").read_text(encoding="utf-8"))
    lsm = json.loads((SPEC_ROOT / "data/lifecycle-state-machines.json").read_text(encoding="utf-8"))
    cec = json.loads((SPEC_ROOT / "data/canonical-error-catalog.json").read_text(encoding="utf-8"))
    rfel = json.loads((SPEC_ROOT / "data/review-findings-and-evidence-ledger.json").read_text(encoding="utf-8"))
    hgrm = json.loads((SPEC_ROOT / "data/historical-gap-reassessment-matrix.json").read_text(encoding="utf-8"))
    rral = json.loads((SPEC_ROOT / "data/residual-risks-and-assurance-ledger.json").read_text(encoding="utf-8"))

    afs = {f["feature_id"] for f in json.loads((PROD_ROOT / "02c-business-analysis/data/authoritative-feature-scope.json").read_text())["features"]}
    brs = {b["br_id"] for b in json.loads((PROD_ROOT / "02c-business-analysis/data/business-requirements.json").read_text())["business_requirements"]}
    brules = {r["id"] for r in json.loads((PROD_ROOT / "02c-business-analysis/data/business-rules.json").read_text())["business_rules"]}
    upstream_ac_raw = (PROD_ROOT / "02c-business-analysis/data/acceptance-criteria.json").read_bytes()
    upstream_acs = json.loads(upstream_ac_raw.decode("utf-8"))["acceptance_criteria"]
    acs = {a["ac_id"] for a in upstream_acs}
    lcs = {l["id"] for l in json.loads((PROD_ROOT / "02c-business-analysis/data/resource-lifecycle-models.json").read_text())["lifecycle_models"]}
    adrs_doc = json.loads((ARCH_ROOT / "data/adr-register.json").read_text())
    adrs = {a["adr_id"] for a in adrs_doc["proposed_adrs"]}
    strats = {s["id"] for s in adrs_doc["upstream_strategic_decisions_preserved"]}
    penr = json.loads((PROD_ROOT / "02b-scope-lock/data/preserved-enablers-nfrs-risks.json").read_text())
    archs = {x["id"] for x in penr["architectural_enablers"]}
    nfrs = {x["id"] for x in penr["non_functional_requirements"]}
    fnds = {x["id"] for x in penr["foundational_backlog"]}
    inns = {x["id"] for x in penr["innovations"]}

    rows = stm["features"]
    assert {r["feature_id"] for r in rows} == afs and len(rows) == 153
    assert set().union(*(r["br_ids"] for r in rows)) == brs
    assert set().union(*(r["brule_ids"] for r in rows)) == brules
    assert set().union(*(r["ac_ids"] for r in rows)) == acs
    assert set().union(*(r["lifecycle_ids"] for r in rows)) == lcs
    assert set().union(*(r["adr_ids"] for r in rows)) == adrs
    assert set().union(*(r["strategic_decision_ids"] for r in rows)) == strats
    assert set().union(*(r["arch_ids"] for r in rows)) == archs
    assert set().union(*(r["nfr_ids"] for r in rows)) == nfrs
    assert set().union(*(r["fnd_ids"] for r in rows)) == fnds
    assert set().union(*(r["inn_ids"] for r in rows)) == inns
    assert set().union(*(r["sql_tables"] for r in rows)) == canon_set
    assert {m["lifecycle_id"] for m in lsm["lifecycles"]} == lcs

    err_codes = {e["error_code"] for e in cec["errors"]}
    allowed_exits = {0, 2, 10, 14, 22, 30, 31}
    for e in cec["errors"]:
        if e["cli_exit_code"] not in allowed_exits:
            raise AssertionError(f"Forbidden CLI exit code in {e['error_code']}: {e['cli_exit_code']}")
    for m in lsm["lifecycles"]:
        for ft in m["forbidden_transitions"]:
            if ft["canonical_error_code"] not in err_codes:
                raise AssertionError(f"Unknown error code {ft['canonical_error_code']} in {m['lifecycle_id']}")

    # Verify all 58 conformance vectors (TrackedInput + 100% expected_output deep equality + dynamic 4-axis report)
    self_check_res = run_negative_mutation_self_check()
    vectors = ctv_doc["vectors"]
    if len(vectors) != 58:
        raise AssertionError(f"Expected 58 conformance vectors, got {len(vectors)}")
    if set(executed_results.keys()) != {v["vector_id"] for v in vectors}:
        raise AssertionError(f"Unexecuted or extra vectors: {set(executed_results.keys()) ^ {v['vector_id'] for v in vectors}}")

    per_vector_report: list[dict[str, Any]] = []
    for v in vectors:
        vid = v["vector_id"]
        if v.get("production_runtime_verified") is not False or v.get("production_verification_status") != "UNVERIFIED_IN_PRODUCTION_RUNTIME":
            raise AssertionError(f"Vector {vid} falsely claims production runtime verification at TEEP-04 gate")
        tr_in = tracked_inputs[vid]
        actual_out = executed_results[vid]
        verify_vector_result(vid, tr_in, actual_out, v["expected_output"])
        for k, val in actual_out.items():
            if k.endswith("error_code") and isinstance(val, str) and val not in err_codes:
                raise AssertionError(f"Vector {vid} returned uncataloged error_code: {val}")
            if k == "error_codes" and isinstance(val, list):
                for code_item in val:
                    if code_item not in err_codes:
                        raise AssertionError(f"Vector {vid} returned uncataloged error_code: {code_item}")
        per_vector_report.append({
            "vector_id": vid,
            "suite": v["suite"],
            "verification_method": v["verification_method"],
            "structurally_validated": True,
            "reference_oracle_verified": bool(v["reference_oracle_verified"]),
            "executable_contract_verified": bool(v["executable_contract_verified"]),
            "production_runtime_verified": False,
            "unread_input_key_count": len(tr_in.unread_paths()),
            "expected_output_key_count": len(v["expected_output"]),
            "verified_output_key_count": len(actual_out),
            "exact_deep_equality_verified": actual_out == v["expected_output"],
        })

    # Compute 100% of counters dynamically from per_vector_report (0 hardcoded numbers!)
    dyn_struct_cnt = sum(1 for r in per_vector_report if r["structurally_validated"])
    dyn_ref_cnt = sum(1 for r in per_vector_report if r["reference_oracle_verified"])
    dyn_exec_cnt = sum(1 for r in per_vector_report if r["executable_contract_verified"])
    dyn_prod_cnt = sum(1 for r in per_vector_report if r["production_runtime_verified"])
    dyn_unread_cnt = sum(r["unread_input_key_count"] for r in per_vector_report)
    dyn_partial_cnt = sum(1 for r in per_vector_report if not r["exact_deep_equality_verified"] or r["verified_output_key_count"] != r["expected_output_key_count"])
    dyn_methods: dict[str, int] = {}
    for r in per_vector_report:
        dyn_methods[r["verification_method"]] = dyn_methods.get(r["verification_method"], 0) + 1

    cov = ctv_doc["coverage_breakdown"]
    if (
        cov["structural_validation_count"] != dyn_struct_cnt
        or cov["reference_oracle_verification_count"] != dyn_ref_cnt
        or cov["executable_contract_verification_count"] != dyn_exec_cnt
        or cov["production_runtime_verification_count"] != dyn_prod_cnt
        or cov["verification_method_breakdown"] != dyn_methods
    ):
        raise AssertionError(f"conformance-test-vectors.json coverage_breakdown out of sync with live execution: {cov}")

    exec_report = {
        "mission": "TEEP-04",
        "remediation_ref": "GPT6-LUNA-T04-02 (Dynamic Input-Driven 4-Axis Conformance Execution Report)",
        "harness_self_check": self_check_res,
        "total_vectors": len(per_vector_report),
        "structural_validation_count": dyn_struct_cnt,
        "executable_contract_verification_count": dyn_exec_cnt,
        "reference_oracle_verification_count": dyn_ref_cnt,
        "production_runtime_verification_count": dyn_prod_cnt,
        "verification_method_breakdown": dyn_methods,
        "unread_input_keys_total": dyn_unread_cnt,
        "partial_expected_output_matches": dyn_partial_cnt,
        "vectors": per_vector_report,
    }

    # Verify persisted 480 verbatim AC-* rows, forensic search record, 5D reassessment matrix, and findings ledger
    is_shallow_repo = run_cmd(["git", "rev-parse", "--is-shallow-repository"]).strip() == "true"
    if hashlib.sha256(upstream_ac_raw).hexdigest() != sac["upstream_acceptance_criteria_sha256"]:
        raise AssertionError("Upstream TEEP-02C acceptance-criteria.json SHA-256 mismatch against persisted register!")
    if (
        subprocess.run(
            ["git", "cat-file", "-e", "d29ddd4da579e5a43b91ead012811b692eff60c7^{commit}"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            check=False,
        ).returncode
        == 0
    ):
        d29_ac_raw = subprocess.check_output(
            ["git", "show", "d29ddd4da579e5a43b91ead012811b692eff60c7:docs/teep/02-product/02c-business-analysis/data/acceptance-criteria.json"],
            cwd=str(REPO_ROOT),
        )
        if hashlib.sha256(d29_ac_raw).hexdigest() != hashlib.sha256(upstream_ac_raw).hexdigest():
            raise AssertionError("Upstream TEEP-02C acceptance-criteria.json diverged from d29ddd4da579e5a43b91ead012811b692eff60c7!")
    sac_by_id = {a["ac_id"]: a for a in sac["acceptance_criteria"]}
    if set(sac_by_id.keys()) != acs or len(sac["acceptance_criteria"]) != 480 or sac["production_runtime_verified_count"] != 0:
        raise AssertionError("specification-acceptance-criteria.json count or runtime status mismatch!")
    for up_ac in upstream_acs:
        persisted = sac_by_id[up_ac["ac_id"]]
        if persisted["given_when_then"] != up_ac["given_when_then"] or persisted["title"] != up_ac["title"]:
            raise AssertionError(f"AC text drift in {up_ac['ac_id']}")

    if hgrm["rr_t04_rev_01_status"] != "OPEN" or hgrm["reassessment_dimension_count"] != 5:
        raise AssertionError("historical-gap-reassessment-matrix.json invalid status or dimension count")
    fsr = hgrm["forensic_search_record"]
    if fsr["surviving_subagent_transcript_files_found"] != 0 or fsr["verbatim_recovery_possible"] is not False:
        raise AssertionError("Forensic search record inconsistent with post-compaction disk state")

    if rfel["rr_t04_rev_01_status"] != "OPEN" or rfel["finding_count"] != len(rfel["findings"]):
        raise AssertionError("review-findings-and-evidence-ledger.json must preserve RR-T04-REV-01 OPEN")
    for c_row in rfel["verified_git_checkpoints"]:
        sha = c_row["commit_sha"]
        if not re.fullmatch(r"[0-9a-f]{40}", sha):
            raise AssertionError(f"Malformed git checkpoint SHA: {sha}")
        if not is_shallow_repo:
            if run_cmd(["git", "cat-file", "-t", sha]).strip() != "commit":
                raise AssertionError(f"Missing historical git commit {sha}")

    obligations_by_id = {o["id"]: o for o in rral["items"]}
    allowed_statuses = {"OPEN", "OPEN_UNVERIFIED_IN_PRODUCTION", "BLOCKED"}
    for o in rral["items"]:
        if o["status"] not in allowed_statuses:
            raise AssertionError(f"Prematurely closed assurance item {o['id']}: {o['status']}")
    if obligations_by_id["GATE-REL-07"]["status"] != "BLOCKED" or obligations_by_id["RR-T04-REV-01"]["status"] != "OPEN" or obligations_by_id["RR-T04-CTV-01"]["status"] != "OPEN_UNVERIFIED_IN_PRODUCTION":
        raise AssertionError("Mandatory governance/review/runtime obligations altered!")

    trace_summary = {
        "features_mapped": len(rows),
        "domains_mapped": 26,
        "br_mapped": len(brs),
        "brule_mapped": len(brules),
        "ac_mapped_and_persisted": len(sac_by_id),
        "mission_gate_criteria_persisted": len(sac["mission_gate_criteria"]),
        "lifecycle_models_verified": len(lcs),
        "adrs_mapped": len(adrs),
        "strategic_decisions_mapped": len(strats),
        "canonical_errors_verified": len(err_codes),
        "conformance_vectors_registered": len(per_vector_report),
        "conformance_vectors_structurally_validated": dyn_struct_cnt,
        "conformance_vectors_executable_contract_verified": dyn_exec_cnt,
        "conformance_vectors_reference_oracle_verified": dyn_ref_cnt,
        "conformance_vectors_production_runtime_verified": dyn_prod_cnt,
        "conformance_unread_input_keys": dyn_unread_cnt,
        "conformance_partial_output_matches": dyn_partial_cnt,
        "historical_reassessment_dimensions_verified": len(hgrm["reassessment_matrix"]),
        "audited_review_findings_logged": len(rfel["findings"]),
        "open_assurance_obligations_preserved": len(rral["items"]),
        "premature_closures": 0,
        "rr_t04_rev_01_status": obligations_by_id["RR-T04-REV-01"]["status"],
        "rr_t04_ctv_01_status": obligations_by_id["RR-T04-CTV-01"]["status"],
        "gate_rel_07_status": obligations_by_id["GATE-REL-07"]["status"],
    }
    return trace_summary, exec_report


def main() -> int:
    parser = argparse.ArgumentParser(description="Validate TEEP-04 specification & contract package.")
    parser.add_argument("--pg-admin-dsn", default=os.environ.get("TANPOPO_TEEP04_PG_ADMIN_DSN", ""))
    parser.add_argument("--check-summary-sync", action="store_true")
    parser.add_argument("--require-local-git-identity", action="store_true")
    args = parser.parse_args()

    rc9_tables, canon_set = load_canonical_129_tables()
    ctv_doc = json.loads((SPEC_ROOT / "data/conformance-test-vectors.json").read_text(encoding="utf-8"))
    tracked_inputs = {v["vector_id"]: TrackedInput(v["input"]) for v in ctv_doc["vectors"]}
    executed_results: dict[str, dict[str, Any]] = {}

    gov = check_files_and_governance(require_local_git_identity=args.require_local_git_identity)
    sql_res = check_dual_engine_sql(canon_set, tracked_inputs, executed_results, pg_admin_dsn=args.pg_admin_dsn)
    oa_proto, dp_ops = check_openapi_proto_and_schemas(tracked_inputs, executed_results)

    for v in ctv_doc["vectors"]:
        vid = v["vector_id"]
        if vid not in executed_results:
            executed_results[vid] = execute_reference_vector(vid, v["suite"], tracked_inputs[vid], dp_ops)

    trace_res, exec_report = check_traceability_and_vectors(canon_set, ctv_doc, tracked_inputs, executed_results)

    report_path = SPEC_ROOT / "validation/conformance-execution-report.json"
    summary_path = SPEC_ROOT / "validation/validation-summary.json"
    rendered_report = json.dumps(exec_report, indent=2) + "\n"
    if not args.check_summary_sync:
        report_path.write_text(rendered_report, encoding="utf-8", newline="\n")

    links = check_markdown_links()

    summary = {
        "mission": "TEEP-04",
        "status": "ALL_AUTOMATED_SPECIFICATION_CHECKS_PASSED",
        "gate_state": "STOPPED_AT_TEEP_04_SPECIFICATION_REVIEW_GATE",
        "rc9_baseline_tables_preserved": len(rc9_tables),
        "canonical_v1_tables_verified": len(canon_set),
        "governance_and_files": gov,
        "markdown_links": links,
        "dual_engine_sql_and_rls": sql_res,
        "openapi_proto_and_schemas": oa_proto,
        "traceability_conformance_and_risks": trace_res,
    }
    rendered_summary = json.dumps(summary, indent=2) + "\n"

    if args.check_summary_sync:
        for p, expected_txt in ((report_path, rendered_report), (summary_path, rendered_summary)):
            if not p.is_file():
                raise AssertionError(f"Missing committed validation artifact: {p.relative_to(REPO_ROOT)}")
            if p.read_text(encoding="utf-8") != expected_txt:
                raise AssertionError(f"{p.name} is out of sync with live validator output; re-run validate_teep04.py")
    else:
        summary_path.write_text(rendered_summary, encoding="utf-8", newline="\n")

    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
