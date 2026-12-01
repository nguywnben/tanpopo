# ADR-CAND-27 — Out-of-Band Cryptographic Erasure & Revocation Tombstone Witness Journal (`TombstoneWitnessPort`)

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-27` |
| **Upstream Decision ID** | **Net-New `TEEP-03` Architectural Decision** *(Surfaced by the **PITR Tombstone Paradox** during `TEEP-03` evaluation of `DEC-CAND-16`, `DEC-CAND-24`, `BRULE-033`, `BRULE-055` & `COND-PO-02`)* |
| **Status** | **`PROPOSED — Awaiting Founder & Coordinator Approval at TEEP-03 Architecture Review Gate`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-059`, `FEAT-065`, `FEAT-067`, `FEAT-074`, `FEAT-096`, `FEAT-135` *(plus restore-gate coupling with `FEAT-095` `/readyz` & `ADR-CAND-21` rollback)* |
| **Architectural Enablers & Lifecycles** | `ARCH-006` (`CheckServingReady()`), `ARCH-010`, `ARCH-012` · `LC-04`, `LC-09`, `LC-10`, `LC-21` *(paired with `ADR-CAND-16`, `ADR-CAND-21`, `ADR-CAND-24`)* |
| **Impacted NFRs** | `NFR-003` (Permanent revocation), `NFR-007` (Permanent subject erasure), `NFR-011` (Vault `KEK` retirement safety), `NFR-012` (Air-gap witness operation), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `FND-007` (`DEF-041` post-shred cleanup & static-`KEK` cold-backup exposure), `RR-015` (PostgreSQL PITR drill), `COND-PO-02`, `COND-PO-05` |
| **Preserved Business Rules** | `BRULE-028`, `BRULE-033`, `BRULE-035`, `BRULE-049`, `BRULE-053`, `BRULE-055` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline & Discovery of the PITR Tombstone Paradox (`[SOURCE_VERIFIED]`)
Forensic inspection of frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`) across `internal/ops/backup/archive_restore.go:90-140`, `db/migrations/sqlite/0003_vault_shred_cleanups.sql`, `db/migrations/sqlite/0004_vault_key_fencing.sql`, and `internal/security/vault/store.go` (`[SOURCE_VERIFIED]`) surfaced a fundamental distributed-systems and compliance flaw — the **Point-in-Time Recovery (`PITR`) Tombstone Paradox**:

1. **In-Band Tombstone Storage Only:** In RC9, every record of cryptographic destruction or credential revocation (`vault_pending_shred_cleanups`, `vault_shred_requests`, `vault_key_generations`, and `virtual_keys.status = 'REVOKED'`) is stored **exclusively inside the primary SQLite (`database.sqlite`) or PostgreSQL database**.
2. **Timeline Rewind Erases In-Band Tombstones:** Consider the canonical disaster-recovery sequence:
   - At `T - 24h`, scheduled backup job (`FEAT-096`) produces a verified SQLite `.tpop.enc` archive (or PostgreSQL WAL basebackup + archive checkpoint).
   - At `T - 1h`, three irreversible governance events execute:
     1. Organization `org_departed` completes Four-Eyes crypto-shredding (`FEAT-074`, `LC-10 -> CRYPTO_SHREDDED_TOMBSTONED`);
     2. Data subject `psu_alice` completes `GDPR Art. 17` (`[REGULATORY_ASSUMPTION]`) erasure (`FEAT-135`, shredding `subject_privacy_salts`); and
     3. Compromised production Virtual Key `vk_tp_breached` is emergency-`REVOKED` (`FEAT-067`, `LC-04`).
   - At `T = 0`, hardware corruption or operator error triggers restoration of the `T - 24h` `.tpop.enc` archive (`archive_restore.go:93`) or PostgreSQL PITR recovery to `T - 24h` (`RR-015`).
3. **Silent Resurrection Hazard:** Because the database state itself rewinds to `T - 24h`, **all tombstones written at `T - 1h` vanish**. If the Master `KEK` (`TANPOPO_MASTER_KEY` or cloud KMS `KEK`) is still active at `T = 0` (because other live tenants still use it), `RestoreWithOptions` (`archive_restore.go:138`) cleanly unwraps `org_departed`'s `T - 24h` `wrapped_org_dek`, restores `psu_alice`'s privacy salt, and re-activates `vk_tp_breached` (`CheckServingReady() == nil`) — **directly violating `BRULE-033`, `BRULE-049`, `BRULE-055` (`0` break-glass or restore resurrection), and `COND-PO-02`**.

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Retain RC9 In-DB `vault_shred_requests` Only | Option 2: Allocate `1` Cloud KMS Customer-Managed Key (`CMK`) Per Subject, Project & Credential | Option 3: Manual Operator DR Checklist & Post-Restore CLI Audit | **Option 4 (`PROPOSED`): Out-of-Band `Ed25519`-Chained `TombstoneWitnessPort` (`tombstone-witness.jcs.jsonl`) + Mandatory Pre-`CheckServingReady()` Restore-Gate Reconciler + `COND-PO-02` Key-Rotation Contract** |
|---|---|---|---|---|
| **Resurrection Prevention Across `T - 24h` PITR (`BRULE-055`)** | **Fails 100%:** Rewound DB loses all post-backup tombstones. | Partial: KMS key deletion blocks `Org DEK` unwrap, **but fails completely** for `10^7` `GDPR` subjects (KMS CMK quotas cap at `10^2–10^4` keys) and **fails completely** for `REVOKED` Virtual Keys (authenticated via SHA-256 hash, not KMS!). | **Fails `BRULE-055`:** Human error during P1 outage opens `/readyz` before tombstones are re-applied. | **100% Automated & Fail-Closed:** Out-of-band witness survives primary DB rewind and re-executes all `ORG`, `PROJECT`, `SUBJECT`, `CREDENTIAL`, and `KEK` tombstones **before `CheckServingReady()` can return `nil`**. |
| **Privacy of the Tombstone Log Itself (`GDPR` Paradox)** | N/A. | KMS metadata tags could leak tenant names if careless. | Runbooks risk recording raw emails/PII. | **Zero-PII Irreversible Digests Only:** Witness stores salted `HMAC-SHA256` / `SHA-256` digests and opaque key IDs (`0` emails, `0` names, `0` prompts, `0` secret values). |
| **Dual-Mode & Air-Gap Portability (`Mode A..F`, `NFR-012`)** | Portable, broken. | **Fails `Mode A` & `Mode D`** without cloud KMS (`REJ-004`). | Manual. | **100% Portable:** Separate witness directory/volume (`Mode A/D`), Object-Lock S3/GCS/Azure bucket prefix or KMS state (`Mode B/C`), plus optional Fleet Hub witness mirroring (`Mode F`). |
| **`CGO_ENABLED=0` & `Apache-2.0` (`NFR-017, 018`)** | Clean. | Vendor-specific API limits. | N/A. | **100% Pure Go (`CGO_ENABLED=0`) & `Apache-2.0`.** |
| **Adversarial Stolen Cold-Backup Honesty (`COND-PO-02`)** | Unaddressed. | Protects cloud-KMS DEKs only. | Unaddressed. | **Explicit Threat-Model Honesty (`BRULE-035`):** Pairs KMS `KEK` rotation (`Mode C`) with machine-enforced `COND-PO-02` static-`KEK` rotation + pre-rotation backup purge tracking in `Mode A`. |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **`TEEP-03` Architectural Synthesis Across `SPIKE-T03-06` & RC9 Backup Inspection ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md)):**
   - Source audit of `internal/ops/backup/archive_restore.go:69-140` (`[SOURCE_VERIFIED]`) confirmed that `Verify` and `RestoreWithOptions` authenticate the `.tpop.enc` manifest and unwrap `org_encryption_keys` / `project_encryption_keys` inside `database.sqlite`, with zero hook consulting post-backup tombstones.
   - `SPIKE-T03-06` (`backup_restore_tombstone_resurrection_cnt: 0`, `[RUNTIME_VERIFIED_SCOPED]`) verified non-resurrecting tombstone replay over rewound backup state (`blocking resurrection of erased subject salts`), combined with canonical `RFC 8785 JCS` + `Ed25519` signing (`SPIKE-T03-03`, `SPIKE-T03-06`).
2. **Regulatory & Cryptographic Guidance Referenced (`[REGULATORY_ASSUMPTION]` / Primary Standards):**
   - **CNIL / EDPB Practical Guidance on Backups & Right to Erasure (`GDPR Art. 17` `[REGULATORY_ASSUMPTION]`):** When immutable encrypted backups cannot be edited in place without destroying backup integrity, controllers must maintain a separate, PII-free **erasure suppression register** and automatically re-apply erasures inside an isolated staging boundary *before* any restored backup returns to active production service.
   - **NIST `SP 800-88 Rev. 1`** (*Guidelines for Media Sanitization — Cryptographic Erase*): Cryptographic erase requires destroying all copies of the target Data Encryption Key *or* rotating the wrapping Key Encryption Key (`KEK`) and purging/fencing pre-rotation key envelopes (`directly informing COND-PO-02`).

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We propose **Option 4**: a mandatory **Out-of-Band Tombstone Witness Port (`TombstoneWitnessPort`)**, a **Write-Ahead Witness Commit Barrier**, a **Pre-`CheckServingReady()` Restore-Gate Reconciler (`0` break-glass override)**, and **Explicit `COND-PO-02` Post-Shred `KEK` Rotation Enforcement**.

### 4.1 Zero-PII Append-Only `tombstone-witness.jcs.jsonl` Format
Each line in `tombstone-witness.jcs.jsonl` is a canonical `RFC 8785 JCS` object chained via `SHA-256` and signed under `"tanpopo:tombstone-witness:v1\x00"` by the instance's `Ed25519` Witness Key:

```json
{
  "witness_seq": 42,
  "prev_entry_sha256": "6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b",
  "occurred_at_ms": 1795916400000,
  "tombstone_kind": "SUBJECT_SALT_ERASED",
  "org_id_digest": "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
  "project_id_digest": "sha256:4e07408562bedb8b60ce05c1decfe3ad16b72230967de01f640b7e4729b49fce",
  "target_ref_digest": "psu_8a4c92e10f73b44d19c0a2e5f6789012",
  "max_fenced_generation": 3,
  "ed25519_key_id": "wit_01j8x9...",
  "ed25519_sig_b64": "base64..."
}
```

**Supported `tombstone_kind` Values (`100%` PII-Free):**
1. **`ORG_CRYPTO_SHREDDED`:** Irreversibly fences `org_id_digest` (`max_fenced_generation`); purges `org_encryption_keys`, `project_encryption_keys`, `secret_credentials`, `subject_privacy_salts`, `tenant_staged_files`, `response_cache_entries`, `debug_payload_blobs`, and revokes all org credentials while leaving aggregate `usage_settlements` and `audit_events` hash chains intact (`BRULE-033`).
2. **`PROJECT_CRYPTO_SHREDDED`:** Irreversibly fences `(org_id_digest, project_id_digest)` up to `max_fenced_generation`.
3. **`SUBJECT_SALT_ERASED`:** Irreversibly deletes `subject_privacy_salts` matching `target_ref_digest` (`psu_*`) across non-held `(org, project)` scopes and purges any un-expired subject threads/capsules.
4. **`CREDENTIAL_REVOKED`:** Irreversibly forces `REVOKED` terminal state (`LC-04`) on `virtual_keys` (`FEAT-067`), `personal_access_tokens`, `service_account_keys` (`FEAT-065`), or `scim_tokens` matching the domain-separated opaque ID digest `SHA256("tanpopo:witness:cred_id:v1\x00" || credential_id)` (`never exposing raw token verifier hashes in external witness storage while preventing PITR resurrection of compromised keys`).
5. **`MASTER_KEK_RETIRED`:** Irreversibly marks `kek_key_id` retired (`LC-09`) so an older backup cannot silently re-promote a retired `KEK`.

### 4.2 Out-of-Band Storage Separation, Concurrency Serialization & `tombstone_witness_entries` Schema
To survive a primary-database PITR rewind and prevent multi-pod sequence races in `Mode C`, the witness journal **must never reside solely inside the restored SQLite file or PostgreSQL cluster** and **never overwrites mutable single-file object keys**:
- **`Mode A` / `Mode D` (Standalone / Air-Gap):** Persisted under the single-writer lock via `os.OpenRoot` + `fsync` to a **separate witness directory** (`--tombstone-witness-dir`, required by `tanpopo doctor` to sit outside the `.tpop.enc` database restore overwrite path, and mirrored alongside `.tpop.enc` backup repositories as an append-only `tombstone-witness.jcs.jsonl` / `witness/{seq_zero_padded}.jcs.json` companion stream that **accumulates monotonically across backups** and is never overwritten by older `.tpop.enc` archives).
- **`Mode B` / `Mode C` (Multi-Pod Enterprise HA — Atomic Sequence & Conditional Put):**
  1. **Sequence Serialization:** Allocating `witness_seq` and linking `prev_entry_sha256` executes inside a PostgreSQL transaction holding `pg_advisory_xact_lock(hashtext('tanpopo:tombstone_witness_seq'))` alongside an append-only insert into `tombstone_witness_entries`, eliminating concurrent Control-Plane pod sequence races.
  2. **Per-Sequence Immutable Object Keys (`0` Overwrite Hazard):** Each witness entry is written synchronously to an **S3 / GCS / Azure `WORM` Object-Lock prefix** under a unique zero-padded key `s3://<dr-bucket>/tombstone-witness/witness/{seq_zero_padded}.jcs.json` (`20`-digit decimal, e.g., `witness/00000000000000000042.jcs.json`) using conditional create-only preconditions (**`If-None-Match: "*"`** on S3/Azure Blob; **`x-goog-if-generation-match: 0`** on GCS) so two pods can never overwrite or clobber an existing `witness_seq` object.
- **`Mode F` (Optional Fleet Witness):** Enrolled spokes (`ADR-CAND-26B`) may optionally include their terminal `(witness_seq, head_entry_sha256)` anchor inside signed `.tpinventory` heartbeats so the Fleet Hub detects any spoke rollback/rewind immediately!

```sql
-- Local SQL Mirror & Sequence Anchor Table (SQLite WAL & PostgreSQL 16)
CREATE TABLE tombstone_witness_entries (
    witness_seq           BIGINT      PRIMARY KEY CHECK (witness_seq >= 1),
    prev_entry_sha256     CHAR(64)    NOT NULL,
    entry_jcs_sha256      CHAR(64)    NOT NULL UNIQUE,
    occurred_at_ms        BIGINT      NOT NULL,
    tombstone_kind        VARCHAR(32) NOT NULL
                          CHECK (tombstone_kind IN (
                              'ORG_CRYPTO_SHREDDED', 'PROJECT_CRYPTO_SHREDDED',
                              'SUBJECT_SALT_ERASED', 'CREDENTIAL_REVOKED', 'MASTER_KEK_RETIRED'
                          )),
    org_id_digest         VARCHAR(80) NOT NULL,
    project_id_digest     VARCHAR(80),
    target_ref_digest     VARCHAR(80) NOT NULL,
    max_fenced_generation BIGINT      NOT NULL DEFAULT 1,
    payload_jcs_json      TEXT        NOT NULL, -- Canonical RFC 8785 JCS; ZERO PII / ZERO raw secrets
    ed25519_key_id        VARCHAR(64) NOT NULL,
    ed25519_sig_b64       TEXT        NOT NULL,
    external_witness_uri  TEXT,                 -- e.g., s3://.../witness/00000000000000000042.jcs.json
    witness_synced_at_ms  BIGINT
);
```

### 4.3 Dual-Phase Write-Ahead Barrier & Pre-`CheckServingReady()` Restore Gate

```mermaid
sequenceDiagram
    autonumber
    participant Op as Erase / Shred / Revoke API
    participant DB as Primary DB (tombstone_witness_entries + pg_advisory_xact_lock)
    participant Wit as Out-of-Band TombstoneWitnessPort
    participant Boot as Restore / Boot Gate (Before CheckServingReady)

    Note over Op,Wit: Phase A — Runtime Erasure / Revocation ("Witness-Before-Receipt")
    Op->>DB: Acquire pg_advisory_xact_lock + INSERT tombstone_witness_entries (witness_seq = N) + fence traffic (DELETING_FENCED / REVOKED)
    Op->>Wit: Conditional PUT witness/{N_zero_padded}.jcs.json (If-None-Match: "*" / fsync)
    Wit-->>Op: Durable Witness Ack (200/201 Created ETag / fsync OK)
    Op->>DB: Commit destructive DEK/salt deletion + mark witness_synced_at_ms + advance db_witness_applied_seq = N
    Op-->>Op: Return HTTP 200 + Signed JCS Erasure Receipt

    Note over DB,Boot: Phase B — T=0 Disaster Recovery from T-24h Backup / PG PITR
    Boot->>DB: Inspect restored DB (db_witness_applied_seq = 10 at T-24h)
    Boot->>Wit: Read & verify Ed25519 hash-chain of Out-of-Band Witness (head_seq = 42 at T=0)
    alt Witness Missing, Corrupted, or Truncated (head_seq < db_witness_applied_seq)
        Boot-->>Boot: HARD LOCK: /readyz = 503 restore_tombstone_witness_invalid\nCheckServingReady() != nil (ZERO break-glass override — BRULE-055)
    else Witness Valid (Replay Entries 11 .. 42 in Staging Before Opening --listen)
        Boot->>DB: Re-apply entries 11..42 (Shred DEKs/salts, mark VKeys REVOKED, checkpoint/VACUUM)
        Boot->>DB: Record Audit Event 'DR_RESTORE_TOMBSTONES_RECONCILED' + set db_witness_applied_seq = 42
        Boot-->>Boot: Flip CheckServingReady() -> READY (0 resurrected tenants, subjects, or keys!)
    end
```

### 4.4 Honest `COND-PO-02` Static-`KEK` Cold-Backup Key-Custody Contract (`BRULE-035`)
Per `COND-PO-02`, Tanpopo enforces transparent architectural honesty regarding **offline stolen backup media**:
1. **Production Service & DR Drills (`100%` Protected Across All Modes):** `TombstoneWitnessPort` + Pre-`CheckServingReady()` Restore Gate unconditionally guarantees that no restored Tanpopo instance can ever boot and serve resurrected tenants, subjects, or credentials (`0` break-glass CLI flag exists).
2. **Offline Stolen Ciphertext Under Static `TANPOPO_MASTER_KEY` (`Mode A`):** If an external attacker exfiltrates *both* a cold `T - 24h` `.tpop.enc` file *and* an un-rotated static `TANPOPO_MASTER_KEY` env secret, an offline Python/Go script outside Tanpopo could still decrypt the stolen `T - 24h` file unless the `KEK` was rotated and pre-rotation backups aged out! Therefore:
   - Whenever `ORG_CRYPTO_SHREDDED` or `SUBJECT_SALT_ERASED` executes on an instance using a **static env `KEK`** (rather than KMS-deletable per-scope keys), Tanpopo records a persistent `pending_kek_rotation_obligation` row, surfaces an explicit `Astryx Neutral` warning `Banner` in Operations/Backup Center + `tanpopo doctor` (`WARN_STATIC_KEK_POST_SHRED_ROTATION_REQUIRED`), and tracks which historical `.tpop.enc` backup IDs predate the latest `tanpopo vault rotate-kek` + `RetireKEK` (`FEAT-059`) ceremony so operators can purge pre-rotation cold archives deterministically.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Closes the **PITR Tombstone Paradox** across both `Mode A` SQLite `.tpop.enc` restores and `Mode C` PostgreSQL 16 `PITR` (`RR-015`, `FEAT-096`), making `BRULE-033`, `BRULE-053`, and `BRULE-055` cryptographically enforceable rather than aspirational prose.
  - Because `tombstone-witness.jcs.jsonl` contains zero PII (` ~280 bytes/entry`, `< 28 MiB` per `100,000` erasures/revocations), it is trivial to replicate to `WORM` storage and never triggers recursive `GDPR` deletion conflicts.
- **Explicit Trade-Offs & Residual Risks:**
  - *Write-Path Dependency on Witness Availability for Destructive/Revoke Ops:* During an erasure (`FEAT-074`, `135`) or credential revocation (`FEAT-067`), if the external `WORM` witness bucket is temporarily unreachable, **runtime access fencing (`DELETING_FENCED` / `REVOKED` in DB + Valkey stream severing `BRULE-028`) still executes immediately (`0` containment delay per `BRULE-051`)**, while final signed `ErasureReceipt` issuance remains `PENDING_WITNESS_FLUSH` until the out-of-band witness acknowledges durability!
  - *Catastrophic Loss of Both Primary DB and Out-of-Band Witness Without Fleet Anchor:* If an operator destroys *both* their primary database and their separate witness bucket/directory simultaneously, `require_external_tombstone_witness = true` (`Mode C` production default) intentionally blocks unattended restore readiness (`503`) until witness continuity is verified against backup-repository / Fleet witness anchors.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, implementation must **halt and escalate a formal Change Request** if any of the following occur during `TEEP-04+` verification:
1. **PITR Resurrection Leak (`BRULE-055`, `RR-015`):** Restoring a `T0` SQLite `.tpop.enc` archive or a `T0` PostgreSQL 16 `pg_basebackup` + WAL PITR checkpoint after executing `T1 > T0` (`ShredOrgDEK`, `EraseSubject`, `RevokeVirtualKey`) opens `/readyz == 200` with **`>= 1` resurrected DEK, resurrected `subject_privacy_salts` row, or accepted `vk_tp_*` request**.
2. **Break-Glass Bypass Existence (`BRULE-049`, `055`):** Source/CLI audit finds any `--ignore-tombstones`, `--force-resurrect`, or environment variable capable of bypassing the Pre-`CheckServingReady()` Restore-Gate Reconciler.
3. **PII Leak Inside Witness Journal:** Automated `CanaryScanner` / PII test suite detects raw email addresses, subject strings, organization names, or secret material inside `tombstone-witness.jcs.jsonl`.
4. **Containment Blocking Regression (`BRULE-051`):** Injecting `503` faults onto the external S3 `TombstoneWitnessPort` delays live `RevokeVirtualKey` or `DELETING_FENCED` stream termination beyond `p99 < 5.0 s` (`NFR-003` `[HYPOTHESIS]`).
