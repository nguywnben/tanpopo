# ADR-CAND-27 — Out-of-Band Cryptographic Erasure & Revocation Tombstone Witness Journal (`TombstoneWitnessPort`) & Anti-Rollback Freshness Anchor

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-27` |
| **Upstream Decision ID** | **Net-New `TEEP-03` Architectural Decision** *(Surfaced by the **PITR Tombstone Paradox** during `TEEP-03` evaluation of `DEC-CAND-16`, `DEC-CAND-24`, `BRULE-033`, `BRULE-055` & `COND-PO-02`)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-12-01` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-059`, `FEAT-065`, `FEAT-067`, `FEAT-074`, `FEAT-096`, `FEAT-135` *(plus restore-gate coupling with `FEAT-095` `/readyz`, `FEAT-073` Four-Eyes recovery & `ADR-CAND-21` rollback)* |
| **Architectural Enablers & Lifecycles** | `ARCH-006` (`CheckServingReady()`), `ARCH-010`, `ARCH-012` · `LC-04`, `LC-09`, `LC-10`, `LC-21` *(paired with [`ADR-CAND-16`](./ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-21`](./ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md), [`ADR-CAND-24`](./ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md))* |
| **Impacted NFRs** | `NFR-003` (Permanent revocation), `NFR-007` (Permanent subject erasure), `NFR-011` (Vault `KEK` retirement safety), `NFR-012` (Air-gap witness operation & honest enclave bounds), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `FND-007` (`DEF-041` post-shred cleanup & static-`KEK` cold-backup exposure), `RR-015` (PostgreSQL PITR drill), `COND-PO-02`, `COND-PO-05` *(all remain open pending post-gate implementation and runtime verification per `BRULE-060`)* |
| **Preserved Business Rules** | `BRULE-028`, `BRULE-033`, `BRULE-035`, `BRULE-049`, `BRULE-051`, `BRULE-053`, `BRULE-055`, `BRULE-060` |
| **Phase Boundary** | Formal JCS schema, `TombstoneWitnessPort` & `WitnessTipAnchorPort` interfaces, and restore state-machine specifications belong to **`TEEP-04`** (detailed specification engineering); implementation wave sequencing and `TP-IMP-*` work-unit decomposition belong exclusively to **`TEEP-05`**. |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline, the PITR Tombstone Paradox & Second-Order Witness Attack Vectors

Forensic inspection of frozen RC9 (`ac9ae87a`) across `internal/ops/backup/archive_restore.go:90-140`, `db/migrations/sqlite/0003_vault_shred_cleanups.sql`, `db/migrations/sqlite/0004_vault_key_fencing.sql`, and `internal/security/vault/store.go` (`[SOURCE_VERIFIED]`) exposed the **Point-in-Time Recovery (`PITR`) Tombstone Paradox**:

1. **In-Band Tombstone Storage Vanishes on Timeline Rewind:** RC9 stores `vault_pending_shred_cleanups`, `vault_shred_requests`, `vault_key_generations`, and `virtual_keys.status = 'REVOKED'` **exclusively inside the primary SQLite or PostgreSQL database**. Restoring a `T - 24h` `.tpop.enc` archive or PostgreSQL `PITR` checkpoint after `T - 1h` erasures/revocations (`FEAT-074`, `FEAT-135`, `FEAT-067`) silently erases the tombstones and resurrects shredded `Org DEK`s, `subject_privacy_salts`, and compromised `vk_tp_*` credentials (`violating BRULE-033, BRULE-049, BRULE-055, COND-PO-02`).
2. **Six Second-Order Failure & Rollback Vectors Against Naive External Witness Logs:**
   Simply writing a signed hash-chained JSONL file outside the database is **not sufficient** unless hardened against six subtle distributed-systems and adversarial failure modes:
   - **Vector A — Valid-but-Stale Witness Prefix Rollback:** Suppose a `T - 24h` DB backup has `db_witness_applied_seq = 10`, `32` erasures execute (`seq 11..42`), and an attacker or snapshot revert rolls the witness store back to `seq 1..15` (or `1..10`). Every signature and hash link in `1..15` is `100%` cryptographically valid **and** `15 >= 10` (`head_seq >= db_witness_applied_seq`)! Without an independent **Freshness Anchor (`WitnessTipAnchor`)**, the restore gate accepts the truncated prefix and resurrects erasures `16..42`!
   - **Vector B — Missing Freshness Anchor Downgrade:** Deleting the freshness anchor file/record so a naive verifier falls back to `min_required_seq = 0` and accepts an empty or stale journal.
   - **Vector C — Mid-Journal Object Deletion / Sequence Gaps:** Deleting `witness/000...002.jcs.json` in an object prefix when a verifier checks only `head_seq` instead of full contiguous chain continuity `1..head_seq`.
   - **Vector D — Split-History Forks:** Network partitions, misconfigured active-active DR clones, or uncoordinated manual recovery writing two divergent entries at `witness_seq = N` (`hash_A != hash_B`).
   - **Vector E — Unauthenticated Witness Key Rotation or Key Compromise:** Rotating `ed25519_key_id` from `wit_v1 -> wit_v2` without cryptographic continuity lets an attacker inject a forged `wit_evil` key; conversely, hard-pinning a single static key forever prevents cryptographic hygiene or emergency compromise recovery.
   - **Vector F — Crash Between External Witness Write & Database Commit (Plus Pool Starvation):** Holding a PostgreSQL transaction + `pg_advisory_xact_lock` open across external S3/GCS network I/O starves connection pools, AND if the pod crashes *after* S3 acknowledges `witness/{N}.jcs.json` *before* PostgreSQL commits, the DB rolls back `seq = N` — leaving un-shredded DEKs/salts in DB and causing the next erasure to re-allocate `seq = N` and fork!

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Retain RC9 In-DB Tombstones Only | Option 2: `1` Cloud KMS CMK Per Subject, Project & Credential | Option 3: Un-Anchored External JSONL Log + In-Tx Network Put | **Option 4 (`PROPOSED`): Out-of-Band `TombstoneWitnessPort` + Independent `WitnessTipAnchorPort` Freshness Quorum + Co-Signed Key Rotation + 3-Step Split-Transaction Crash-Safe Commit Protocol + Explicit Mode A/D Threat Disclosure** |
|---|---|---|---|---|
| **Resurrection Prevention Across `T - 24h` PITR (`BRULE-055`)** | **Fails 100%** | Fails for `10^7` subjects & `SHA-256` Virtual Keys | **Vulnerable** to valid-prefix rollback (`Vector A`) & missing-anchor downgrade (`Vector B`) | **Fail-Closed Across All 6 Vectors:** Verifies `WitnessTipAnchor` freshness, contiguous `1..head_seq` chain, fork freedom, & co-signed key lineage before `CheckServingReady()` |
| **Crash Between Witness Write & DB Commit (`Vector F`)** | N/A | N/A | **Fails:** DB rollback orphans external `seq = N` & causes sequence fork | **Deterministic 3-Step Split-Transaction Recovery:** Short local `PREPARED_PENDING_WITNESS` staging commit (terminal `pg_advisory_xact_lock` / SQLite `BEGIN IMMEDIATE`, `< 2 ms`, `0` network I/O) -> zero-DB-lock idempotent witness + tip anchor write -> row-scoped idempotent DB finalization & pre-`/readyz` replay |
| **Privacy of Witness Log (`GDPR` Paradox)** | N/A | Metadata tag leak risk | Zero-PII digests | **100% Zero-PII Salted/Domain-Separated Digests (`0` emails, names, prompts, or verifiers)** |
| **Standalone (`Mode A`) & Air-Gap (`Mode D`) Honesty (`BRULE-035`)** | Broken | Fails air-gap (`REJ-004`) | Overclaims Byzantine resistance on local disk | **Explicit Physical Boundary Honesty:** Protects accidental DB restore in `Mode A`; discloses VM-snapshot/root & `Mode D` enclave storage-admin bounds + `COND-PO-02` KEK rotation |
| **Verdict** | **Rejected** | **Rejected** | **Rejected (`Finding 3`)** | **Recommended (`PROPOSED`)** |

---

## 3. Empirical Spike Evidence & Explicit Evidence Boundaries (`SPIKE-T03-06`)

Executed in [`SPIKE-T03-06`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-06-FIPS140-HPKE-STREAM-DLP-LEGAL-HOLD.md) (`artifacts/spike06_security_fips_privacy_courier.json`, **`[SIMULATED_IN_PROCESS_PROTOTYPE]`** using real Go `crypto/ed25519` + `crypto/sha256` + canonical JCS state-machine harness; live multi-region cloud S3 Object-Lock & hardware HSM monotonic counters remain **`[UNVERIFIED]`** at runtime in `TEEP-03`):

| Hardened Witness Verification Scenario (`SPIKE-T03-06`) | Observed Artifact Result (`spike06_security_fips_privacy_courier.json`) |
|---|---|
| **Baseline PITR Restore Replay (`T0` snapshot + `T1` erasures)** | **`backup_restore_tombstone_resurrection_cnt: 0`** |
| **Vector A — Valid-but-Stale Prefix Rollback (`journal 1..3` presented when `WitnessTipAnchor = 4`)** | **Rejected fail-closed: `ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR`** |
| **Vector B — Missing Freshness Anchor (`anchor == nil` on non-genesis instance)** | **Rejected fail-closed: `ERR_MISSING_WITNESS_FRESHNESS_ANCHOR`** |
| **Vector C — Mid-Journal Truncation / Sequence Gap (`seq 1, 3, 4` missing `seq 2`)** | **Rejected fail-closed: `ERR_WITNESS_SEQUENCE_GAP: want 2 got 3`** |
| **Vector D — Split-History Fork (`mirror A` vs `mirror B` diverge at `seq 2`)** | **Rejected fail-closed: `ERR_WITNESS_FORK_DETECTED at seq 2`** |
| **Vector E1 — Forged Un-Cosigned Witness Key Switch (`wit_v1 -> wit_attacker` at `seq 3`)** | **Rejected fail-closed: `ERR_INVALID_WITNESS_SIGNATURE at seq 3`** |
| **Vector E2 + F — Co-Signed `wit_v1 -> wit_v2` Rotation + Crash After External Witness Write Before DB Commit** | **`witness_cosigned_key_rotation_and_crash_replay_ok: true`** (`pre-readyz boot reconciler replayed un-applied seq = 4 idempotently with 0 resurrection`) |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Zero-PII Chained Witness Entry Schema & Key-Rotation Entry Types

Every entry is a canonical `RFC 8785 JCS` object chained via `SHA-256` from `seq = 1` (`prev_entry_sha256 = "0000...0000"` for `WITNESS_GENESIS_ANCHOR`) and signed under domain separator `"tanpopo:tombstone-witness:v1\x00"`:

```json
{
  "witness_seq": 42,
  "instance_id": "inst_01j8x8z0...",
  "prev_entry_sha256": "6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b",
  "occurred_at_ms": 1795916400000,
  "tombstone_kind": "SUBJECT_SALT_ERASED",
  "org_id_digest": "hmac-sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
  "project_id_digest": "hmac-sha256:4e07408562bedb8b60ce05c1decfe3ad16b72230967de01f640b7e4729b49fce",
  "target_ref_digest": "hmac-sha256:8a4c92e10f73b44d19c0a2e5f67890128a4c92e10f73b44d19c0a2e5f6789012",
  "max_fenced_generation": 3,
  "ed25519_key_id": "wit_v2_01j9...",
  "ed25519_sig_b64": "base64..."
}
```

**Canonical `tombstone_kind` Taxonomy (`8` Deterministic Types — `100%` PII-Free):**
1. **`WITNESS_GENESIS_ANCHOR` (`seq = 1`):** Binds immutable `instance_id`, initial `wit_v1` `Ed25519` public key (`canonical RFC 4648 §3.5 Base64`, non-torsion `[8]A != O`), mandatory `2..8` strictly ascending **`COLLATE "C"`** (ASCII/UTF-8 code-point sorted, disjoint from `wit_v1`) `root_recovery_quorum_pubkeys`, and `root_recovery_quorum_pubkey_set_sha256` (`SHA-256` of the compact `COLLATE "C"` JSON array).
2. **`ORG_CRYPTO_SHREDDED`:** Irreversibly fences `org_id_digest` (`max_fenced_generation`); purges `org_encryption_keys`, `project_encryption_keys`, `secret_credentials`, `subject_privacy_salts`, `tenant_staged_files`, `response_cache_entries`, `debug_payload_blobs`, and revokes all org credentials while preserving aggregate `usage_settlements` and `audit_events` hash chains (`BRULE-033`).
3. **`PROJECT_CRYPTO_SHREDDED`:** Irreversibly fences `(org_id_digest, project_id_digest)` up to `max_fenced_generation`.
4. **`SUBJECT_SALT_ERASED`:** Irreversibly deletes `subject_privacy_salts` matching `target_ref_digest` (`psu_*`) across all non-held `(org, project)` scopes (`respecting scoped Legal Hold exclusions per ADR-CAND-24`).
5. **`CREDENTIAL_REVOKED`:** Irreversibly forces `REVOKED` (`LC-04`) on `virtual_keys`, `admin_api_tokens` (`pat_tp_*`, `sak_tp_*`), or `scim_tokens` matching the tenant-salted digest `'hmac-sha256:' || encode(SHA256("tanpopo:witness:cred:v1:" || witness_org_digest || ":" || credential_id), 'hex')` (`0` raw token verifier hashes or unsalted cross-tenant credential IDs exposed).
6. **`MASTER_KEK_RETIRED`:** Irreversibly marks `kek_key_id` `RETIRED_SCRUBBED` (`LC-09`).
7. **`WITNESS_KEY_ROTATED` (Routine Planned Rotation):** Introduces `new_ed25519_key_id` + `new_ed25519_pubkey_b64` (`canonical non-torsion [8]A != O, disjoint from all historical active and Genesis quorum keys`) and **MUST carry two valid signatures**: `ed25519_sig_b64` from the currently active `wit_prev` key **AND** `new_key_pop_sig_b64` (proof-of-possession over the same JCS digest) from `wit_new`. From `witness_seq + 1` onward, `wit_prev` is permanently retired for signing new entries while remaining trusted exclusively for historical entries `<= witness_seq`!
8. **`WITNESS_KEY_EMERGENCY_RECOVERY` (Compromised / Lost Signing Key):** Requires an offline **Four-Eyes (`2-of-N`, `2..8` distinct `COLLATE "C"`-sorted cosignatures) Root Recovery Quorum signature (`FEAT-073`)** bound to `"tanpopo:tombstone-witness-quorum:v1\x00" || instance_id || ":" || witness_seq || ":" || prev_entry_sha256 || ":" || compromised_key_id || ":" || new_key_id || ":" || new_pubkey_b64` and verified against the `COLLATE "C"`-rehashed `root_recovery_quorum_pubkey_set_sha256` pinned in `WITNESS_GENESIS_ANCHOR`, plus `new_key_pop_sig_b64` and a live non-expired `SYSTEM` Four-Eyes `admin_change_requests` row.

### 4.2 Anti-Rollback Freshness Anchor (`WitnessTipAnchorPort`) & Full-Chain Verification Rules

To defeat **valid-but-stale prefix rollback (`Vector A`)** and **missing-anchor downgrade (`Vector B`)**, Tanpopo separates the **append-only witness object log** (`TombstoneWitnessPort`) from an **independent monotonic freshness anchor** (`WitnessTipAnchorPort`):

1. **`WitnessTipAnchor` Payload:**
   - `{instance_id, min_required_seq, min_required_head_sha256, active_ed25519_key_id, active_ed25519_pubkey_sha256, updated_at_ms, ed25519_sig_b64}`.
   - Anchor backends enforce **monotonic sequence advancement (`new.min_required_seq >= current.min_required_seq`)**:
     - **`Mode C` (Enterprise HA — `2`-of-`2` Independent Channels Required for `REQUIRED` Posture):**
       1. Primary WORM Object-Lock witness bucket (`s3://<dr-bucket-a>/tombstone-witness/witness/{seq_20d}.jcs.json` with `If-None-Match: "*"` / `x-goog-if-generation-match: 0`); **AND**
       2. Independent `WitnessTipAnchor` stored in a **separate trust/failure domain** — Cloud KMS key metadata/alias or HashiCorp Vault Transit/KV monotonic versioned secret, secondary cross-account/cross-region DR bucket, or enrolled `Mode F` Fleet Hub witness-anchor registry (`ADR-CAND-26B`).
     - **`Mode B` (Single-Cluster PG + Valkey):** S3/GCS/Azure Object-Lock bucket + independent KMS/Vault or separate bucket `WitnessTipAnchor`.
2. **Six Mandatory Pre-`CheckServingReady()` Verification Invariants (`0` Break-Glass Override):**
   During startup and every restore/drill, `VerifyAndReplayWitness` **blocks `/readyz` (`503 restore_tombstone_witness_invalid`)** unless **all `6`** hold:
   - **Invariant 1 (Freshness Anchor Presence — No Silent `seq = 0` Fallback):** At least one independent `WitnessTipAnchor` MUST be readable and signature-valid (`ERR_MISSING_WITNESS_FRESHNESS_ANCHOR`). An instance may accept `seq = 0` **only** on brand-new initial `/setup` bootstrap when `organizations` is completely empty (`0` backups restored, `WITNESS_GENESIS_ANCHOR` immediately minted as `seq = 1`).
   - **Invariant 2 (Anti-Rollback High-Water Mark):** Let `HWM = max(db_witness_applied_seq, restored_backup_manifest.witness_seq_watermark, max_across_anchors(tip_anchor.min_required_seq))`. If `journal.head_seq < HWM`, fail closed with **`ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR`**.
   - **Invariant 3 (Anchor Hash Inclusion):** For every readable `tip_anchor` with `seq = k <= journal.head_seq`, `journal.entry[k].entry_jcs_sha256` MUST equal `tip_anchor.min_required_head_sha256` (`otherwise ERR_WITNESS_FORK_DETECTED`).
   - **Invariant 4 (Contiguous Gap-Free Chain):** Every sequence `1 .. journal.head_seq` MUST exist with `entry[i].witness_seq == i` (`ERR_WITNESS_SEQUENCE_GAP`) and `entry[i].prev_entry_sha256 == entry[i-1].entry_jcs_sha256`.
   - **Invariant 5 (Cross-Mirror & Local-DB Fork Freedom):** For every `seq <= min(db_max_seq, journal.head_seq)` and across any secondary witness mirror, `entry_jcs_sha256` MUST match `1:1` (`ERR_WITNESS_FORK_DETECTED`).
   - **Invariant 6 (Key-Lineage Signature Validity):** Every entry's `ed25519_sig_b64` MUST verify against the exact `Ed25519` public key active at `witness_seq` along the verified `WITNESS_GENESIS_ANCHOR -> WITNESS_KEY_ROTATED` chain (`ERR_INVALID_WITNESS_SIGNATURE`).

### 4.3 Crash-Safe 3-Step Split-Transaction Witness Commit Protocol (`Bounded Sub-Millisecond Local Advisory-Lock Staging -> Zero-DB-Lock External I/O Flush -> Row-Scoped Local Finalization`)

To eliminate **Vector F** (crashes between external witness writes and DB commits, plus connection-pool starvation under slow object storage) and close **direct SQL / locale / temporal / CPU-amplification boundary attacks (`AUDIT-P5-01..03`)**, runtime erasures/revocations execute in **three short, split-transaction steps across a defense-in-depth two-layer trust boundary** *(Layer 1: PostgreSQL RDBMS boundary enforcing authoritative `clock_timestamp()` session/MFA/Four-Eyes freshness, caller `SHA-256` token preimage, byte-exact `COLLATE "C"` `RFC 8785 JCS` `TEXT`, and private `tanpopo_definer` `RFC 8032 Ed25519` curve verification against Genesis-pinned key lineage; Layer 2: external KMS/HSM Witness Signer + independent WORM `TombstoneWitnessPort` / `WitnessTipAnchorPort` + offline `2-of-N` Root Recovery Quorum isolating private signing keys from SQL and pod memory)*:

- **Step 1 (Local Staging Transaction — Pre-Lock Authoritative-Clock DB Authz, Byte-Exact `COLLATE "C"` JCS & Private `RFC 8032 Ed25519` Verification, `< 2 ms` Advisory Lock Hold, `0` External Network I/O):** Inside a local SQL transaction (`tanpopo_stage_tenant_tombstone_witness` / `tanpopo_stage_system_tombstone_witness` on PostgreSQL with kernel `proconfig` `lock_timeout=2000ms, statement_timeout=5000ms`, where `dp_app`, `cp_tenant_app`, and `cp_ops_app` hold **`0` direct `INSERT`/`UPDATE`/`DELETE` privileges** on `tombstone_witness_entries` and **`0` `EXECUTE` grants** on internal `ed25519_*` / `db_unix_now_ms()`; `BEGIN IMMEDIATE` on SQLite), Tanpopo **first** evaluates authoritative RDBMS `v_db_now_ms := tanpopo.db_unix_now_ms()` (`clock_timestamp()`), enforces `p_occurred_at_ms IN [v_db_now_ms - 300000, v_db_now_ms + 60000]`, validates `SHA-256` caller session/token preimage (`expires_at_ms > v_db_now_ms AND idle_expires_at_ms > v_db_now_ms`), `0 <= (v_db_now_ms - mfa_verified_at_ms) <= 900000` Step-Up MFA + `mfa_enrollments`, 3-way `(org_id, principal_id)` GUC/actor binding, immutable `witness_org_digest` / `witness_project_digest`, RBAC / live non-expired Four-Eyes `admin_change_requests` (`expires_at_ms > v_db_now_ms`), exact `max_fenced_generation`, target `DELETING_FENCED` / `REVOKED` state, `5D` Legal-Hold exclusions, **byte-exact UTF-8 `p_payload_jcs_text TEXT` canonical reconstruction** (`rejecting whitespace, reordered keys, and duplicate JSON keys prior to ::jsonb storage`), **canonical `RFC 4648 §3.5` zero-trailing-bit Base64 bijection**, **and in-database private `tanpopo.ed25519_verify_rfc8032` cryptographic signature verification** (`strict 0 <= S < L`, cofactor `[8]A != O`, `<= 256`/`253`-step bounded loops, dual active + PoP signatures on rotation, `2..8` `COLLATE "C"` `prev_entry_sha256`-bound quorum cosignatures on emergency recovery) **before** acquiring any sequence lock (`0` sequence numbers consumed on any validation or signature failure). Only after all pre-lock gates pass does Step 1 acquire **Terminal Leaf Lock Level `7`** (`pg_catalog.pg_advisory_xact_lock(7482910455182901)` on PostgreSQL; `BEGIN IMMEDIATE` write lock on SQLite), re-verify active key ID + `head_seq + 1`, `prev_entry_sha256 == head_sha256`, & `p_occurred_at_ms >= head.occurred_at_ms - 60000` (`trg_tombstone_witness_chain_insert`), insert `PREPARED_PENDING_WITNESS`, and `COMMIT` — **immediately releasing the transaction-scoped advisory/write lock**.
- **Step 2 (External Witness & Freshness Anchor Commit Point — Zero Database Transactions or Locks Held):** Outside any database transaction or lock, Tanpopo issues a conditional `PUT witness/{N_20d}.jcs.json` (`If-None-Match: "*"`) to `TombstoneWitnessPort` and advances `WitnessTipAnchorPort` monotonically (`min_required_seq = N`).
- **Step 3 (Idempotent Local Finalization — Short Row-Scoped Local Transaction via `tanpopo_finalize_tombstone_witness_sync`, `0` Global Witness Lock Needed):** Verifies caller credential preimage against authoritative `tanpopo.db_unix_now_ms()`, enforces `p_witness_synced_at_ms IN [v_db_now_ms - 300000, v_db_now_ms + 60000]` & `>= occurred_at_ms`, isolates tenant callers to `org_id_digest == witness_org_digest`, purges DEKs/salts/blobs idempotently, and transitions `tombstone_witness_entries` from `PREPARED_PENDING_WITNESS` to `APPLIED_AND_SYNCED` (`trg_tombstone_witness_immutable`).

```mermaid
sequenceDiagram
    autonumber
    participant API as Erase / Shred / Revoke Handler
    participant DB as Primary DB (tanpopo.tombstone_witness_entries)
    participant Wit as External TombstoneWitnessPort (WORM Object / File)
    participant Tip as Independent WitnessTipAnchorPort
    participant Rec as Background Outbox Flusher & Pre-Readyz Boot Reconciler

    Note over API,DB: Step 1 — Short Local Staging Tx (< 2 ms Lock Hold, DB clock_timestamp() + Pre-Lock Private Ed25519 + Byte-Exact JCS, ZERO External I/O)
    API->>DB: BEGIN -> Authoritative db_unix_now_ms() + SHA-256 Caller Preimage + <=900s MFA + RBAC/Four-Eyes/Legal-Hold/Fence\n+ Byte-Exact COLLATE "C" JCS TEXT + Private tanpopo.ed25519_verify_rfc8032 (0 seq consumed on error)\n-> pg_advisory_xact_lock(7482910455182901) [Level 7 Terminal Leaf Lock]\n-> INSERT(seq=N, state='PREPARED_PENDING_WITNESS') -> COMMIT (releases lock)
    API->>API: Broadcast immediate Valkey revocation / stream sever (BRULE-028, < 5s NFR-003)

    Note over API,Tip: Step 2 — External Witness & Freshness Anchor Commit Point (ZERO DB Transactions or Locks Held)
    API->>Wit: Conditional PUT witness/{N_20d}.jcs.json (If-None-Match: "*")
    Note right of Wit: On 412 retry: GET & verify entry_jcs_sha256 == local;\nif mismatch -> HALT ERR_WITNESS_FORK_DETECTED
    Wit-->>API: 200/201 Durable Object Ack
    API->>Tip: Advance monotonic WitnessTipAnchor(min_required_seq = N, head_sha256)
    Tip-->>API: Durable Anchor Ack (IRREVERSIBLE COMMIT POINT REACHED)

    Note over API,DB: Step 3 — Idempotent Destructive Purge & Receipt Issuance (Row-Scoped Local Tx, ZERO Global Witness Lock)
    API->>DB: BEGIN -> Idempotent DELETE DEKs/salts/blobs, mark VKey REVOKED,\ntanpopo_finalize_tombstone_witness_sync(seq=N, state='APPLIED_AND_SYNCED') -> COMMIT
    API-->>API: Return HTTP 200 + Signed JCS ErasureReceipt

    Note over DB,Rec: Deterministic Crash & PITR Recovery Across Every Fault Window (Including Wit.Put -> Tip.Advance Sub-Window)
    Rec->>DB: Crash after Step 1? Outbox Flusher drives PREPARED_PENDING_WITNESS -> Step 2 -> Step 3
    Rec->>Wit: Crash after Wit.Put(N) or Step 2 (or T-24h PITR Restore)? Pre-Readyz Boot Gate verifies journal.head_seq >= HWM,\nreplays ALL valid entries (db_witness_applied_seq + 1 .. journal.head_seq) idempotently, AND advances Tip to journal.head_seq BEFORE CheckServingReady()!
```

```sql
-- Authoritative physical DDL, private PL/pgSQL tanpopo.ed25519_verify_rfc8032, & Definers 14..16 defined in:
-- docs/teep/04-specifications/contracts/sql/{postgres16_rls_v1_target,sqlite_strict_v1_target}.sql
CREATE TABLE tanpopo.tombstone_witness_entries (
    witness_seq           BIGINT      PRIMARY KEY CHECK (witness_seq >= 1),
    instance_id           VARCHAR(64) NOT NULL,
    prev_entry_sha256     CHAR(64)    NOT NULL,
    entry_jcs_sha256      CHAR(64)    NOT NULL UNIQUE,
    occurred_at_ms        BIGINT      NOT NULL,
    tombstone_kind        VARCHAR(40) NOT NULL
                          CHECK (tombstone_kind IN (
                              'WITNESS_GENESIS_ANCHOR', 'ORG_CRYPTO_SHREDDED',
                              'PROJECT_CRYPTO_SHREDDED', 'SUBJECT_SALT_ERASED',
                              'CREDENTIAL_REVOKED', 'MASTER_KEK_RETIRED',
                              'WITNESS_KEY_ROTATED', 'WITNESS_KEY_EMERGENCY_RECOVERY'
                          )),
    org_id_digest         VARCHAR(80) NOT NULL,
    project_id_digest     VARCHAR(80),
    target_ref_digest     VARCHAR(80) NOT NULL,
    max_fenced_generation BIGINT      NOT NULL DEFAULT 1,
    payload_jcs_json      JSONB       NOT NULL, -- Verified from byte-exact UTF-8 p_payload_jcs_text TEXT; ZERO PII / ZERO raw secrets
    ed25519_key_id        VARCHAR(64) NOT NULL,
    ed25519_sig_b64       TEXT        NOT NULL CHECK (ed25519_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(ed25519_sig_b64, 'base64')) = 64),
    new_key_pop_sig_b64   TEXT        CHECK (new_key_pop_sig_b64 IS NULL OR (new_key_pop_sig_b64 ~ '^[A-Za-z0-9+/]{85}[AQgw]==$' AND pg_catalog.octet_length(pg_catalog.decode(new_key_pop_sig_b64, 'base64')) = 64)),
    state                 VARCHAR(32) NOT NULL
                          CHECK (state IN ('PREPARED_PENDING_WITNESS', 'APPLIED_AND_SYNCED')),
    external_witness_uri  TEXT,
    witness_synced_at_ms  BIGINT
);
```

### 4.4 Explicit Standalone (`Mode A`), Air-Gapped (`Mode D`) & Cold-Backup (`COND-PO-02`) Limitations (`BRULE-035`)

Per `BRULE-035` and `COND-PO-02`, Tanpopo documents — and surfaces in `tanpopo doctor`, Compliance Evidence Packs (`FEAT-072`), and Console Operations warnings — the **exact physical security boundaries** of each deployment topology rather than overclaiming impossible local-disk guarantees:

| Deployment Topology | What `ADR-CAND-27` + `ADR-CAND-16` Cryptographically Guarantee | Explicit Physical / Adversarial Limitation (`Disclosed per BRULE-035`) | Required Operational Mitigation |
|---|---|---|---|
| **`Mode A` (Single-Host Standalone SQLite)** | Prevents accidental `tanpopo backup restore` of an older `.tpop.enc` from resurrecting erased orgs/subjects/keys via separate `--tombstone-witness-dir` + `--witness-anchor-path` (`os.OpenRoot` + `fsync`) and SQLite `STRICT` `trg_tombstone_witness_chain_insert` / `trg_tombstone_witness_immutable`. | **Cannot defeat full-VM / hypervisor disk-snapshot revert**, **root OS compromise**, or **direct local SQLite file tampering with forged `64`-byte signatures** (`SQLite runs in-process without pure-SQL Ed25519 curve arithmetic; curve verification executes in the single Go host process — MODE_A_IN_PROCESS_SQLITE_TRUST_BOUNDARY`). Classified in `tanpopo doctor` as `MODE_A_LOCAL_NON_BYZANTINE_WITNESS`. | Configure optional off-host S3 Object-Lock witness/anchor (`even in Mode A`), or enroll spoke into `Mode F` Fleet Hub anchor; rotate static `TANPOPO_MASTER_KEY` + purge pre-rotation `.tpop.enc` archives (`COND-PO-02`). |
| **`Mode D` (Zero-Egress Air-Gapped Enclave)** | Full gap/fork/freshness verification with `0` internet or cloud KMS traffic (`NFR-012`) using internal on-prem S3 Object-Lock (`MinIO`/`Ceph`/`NetApp` Compliance WORM) + separate internal Vault/HSM anchor. | Without **separate administrative fault domains** inside the air-gap (e.g., if the same enclave root admin controls both the DB hypervisor and non-Compliance storage array), a privileged insider can roll back both domains simultaneously. Hardware TPM2/HSM NVRAM monotonic counter integration is `[UNVERIFIED]` at runtime in `TEEP-03`. | Deploy witness on a separate internal Compliance-mode `WORM` storage appliance (`distinct admin RBAC domain`) + hardware HSM `KEK` rotation (`PKCS#11`, `FEAT-059`). |
| **`Mode B / C` (Enterprise Cloud / Multi-Region HA)** | Defeats DB PITR rewind, stale witness prefix rollback (`Vector A`), mid-log truncation (`Vector C`), split forks (`Vector D`), forged key rotation (`Vector E`), and mid-commit pod crashes (`Vector F`). | Does **not** prevent an attacker who **already exfiltrated** an offline `T - 24h` ciphertext backup *and* compromised an un-rotated static `KEK` from decrypting the stolen file outside Tanpopo (`COND-PO-02`). | Destroy/rotate Cloud KMS / Vault Transit `KEK` versions (`Mode C`) or execute `tanpopo vault rotate-kek` + `RetireKEK` and purge pre-rotation backup objects (`tracked via pending_kek_rotation_obligation` and surfaced as a semantic `TDS` warning `Banner`: `WARN_STATIC_KEK_POST_SHRED_ROTATION_REQUIRED`). |

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Closes the **PITR Tombstone Paradox** and all **six** second-order witness rollback/truncation/fork/rotation/crash vectors (`verified in SPIKE-T03-06` in-process harness), preserving strict fail-closed restoration (`0` break-glass flags) and `100%` PII-free witness storage (`~320 bytes/entry`).
  - Strictly isolates Step 1's sub-millisecond local transaction-scoped advisory/write lock (`pg_advisory_xact_lock(7482910455182901)` / SQLite `BEGIN IMMEDIATE`) from Step 2's zero-DB-lock external object-storage I/O via the 3-step `PREPARED_PENDING_WITNESS` split-transaction commit protocol while keeping live containment `< 5 s` (`NFR-003` `[HYPOTHESIS]`).
- **Explicit Trade-Offs & Residual Risks:**
  - **Fail-Closed Availability Hold Under Missing Anchor/Witness (`BRULE-055`):** If an operator loses both their primary DB and their `WitnessTipAnchor` / witness bucket simultaneously during DR, `CheckServingReady()` intentionally refuses to open (`503 restore_tombstone_witness_invalid`) until a signed Four-Eyes DR Witness Attestation (`FEAT-073`) reconciles the minimum sequence watermark against backup-repository manifests (`never silently defaulting to seq = 0`).
  - **Live Cloud Object-Lock & Hardware Counter Verification Boundary:** While cryptographic state transitions are `[SIMULATED_IN_PROCESS_PROTOTYPE]` verified in `SPIKE-T03-06`, live AWS S3 Governance/Compliance Object-Lock, GCS Retention Lock, and PKCS#11/TPM2 monotonic counter adapters remain `[UNVERIFIED]` until post-gate infrastructure integration tests.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, engineering MUST **halt and escalate a formal Change Request** if any of the following occur during post-gate verification:
1. **Stale-Prefix, Gap, Fork, or Crash Resurrection (`BRULE-055`, `RR-015`):** Any chaos/DR test — including `T0` SQLite/PG16 PITR restore, valid-but-stale witness prefix truncation, deleted `WitnessTipAnchor`, mid-sequence gap, split-history fork, un-cosigned key switch, or `SIGKILL` immediately after external witness `PUT` — allows `CheckServingReady() == nil` with `>= 1` resurrected DEK, `subject_privacy_salts` row, or revoked credential.
2. **Break-Glass Bypass Existence (`BRULE-049`, `055`):** Source/CLI audit finds any `--ignore-tombstones`, `--skip-witness`, or env flag bypassing `VerifyAndReplayWitness`.
3. **PII Leak Inside Witness or Anchor Payloads:** Automated `CanaryScanner` suite detects raw emails, names, prompts, or secret verifiers in `TombstoneWitnessPort` or `WitnessTipAnchorPort` payloads.
4. **DB Lock Contention or Containment Regression (`BRULE-051`):** Injecting `2,000 ms` latency or `503` errors onto external object storage holds PostgreSQL locks for `> 10 ms` or delays live `DELETING_FENCED` / `REVOKED` traffic containment beyond `p99 < 5.0 s` (`NFR-003` `[HYPOTHESIS]`).
