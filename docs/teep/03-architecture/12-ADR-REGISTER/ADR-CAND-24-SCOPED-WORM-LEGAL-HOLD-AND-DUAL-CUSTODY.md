# ADR-CAND-24 — Five-Dimension Scoped `WORM` Legal-Hold Adapter, Dual-Custody Hold Tokens & Matter-HPKE Key Decoupling

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-24` |
| **Upstream Decision ID** | `DEC-CAND-24` *(Scoped `WORM` Legal-Hold Storage Adapter & Dual-Custody Cryptographic Hold-Token Design)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-051`, `FEAT-070`, `FEAT-074`, `FEAT-135`, `FEAT-137` *(plus cross-cutting interaction with `FEAT-134` HPKE debug capsules & `FEAT-142` forensic dossiers)* |
| **Architectural Enablers & Lifecycles** | `ARCH-010`, `ARCH-011`, `ARCH-012` · `LC-09`, `LC-10`, `LC-11`, `LC-12`, `LC-13` *(coupled with `ADR-CAND-27` Tombstone Witness)* |
| **Impacted NFRs** | `NFR-007` (`< 15 s` subject erasure without audit hash-chain corruption), `NFR-009` (`10,000`-org scale), `NFR-012` (Air-gap parity), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `FND-002` (`ARCH-OBS-01` `audit/logger.go:237`), `FND-004` (`ttl.NewCleaner` unwired), `FND-006` (`PUT /settings/retention` `404`), `FND-007` (`DEF-041`, `COND-PO-02`), `COND-PO-05` |
| **Preserved Business Rules** | `BRULE-025`, `BRULE-028`, `BRULE-031`, `BRULE-033`, `BRULE-035`, `BRULE-055` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]`)
Inspection of frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`) confirms four foundational gaps in data lifecycle, privacy erasure, and evidentiary preservation:
1. **Coarse Two-Tier Key Hierarchy Without Per-Subject Salts or Legal Holds:** `db/migrations/sqlite/0002_vault.sql:7-31` (`[SOURCE_VERIFIED]`) defines only `org_encryption_keys` (`Org DEK`) and `project_encryption_keys` (`Project DEK`). Per-subject privacy salts (`FEAT-135` `SubjectPrivacySalt`) and `WORM` Legal-Hold matters (`FEAT-137`) do not exist in RC9.
2. **Unwired Retention Cleaner & Missing Admin Route:** `internal/telemetry/ttl/cleaner.go` has zero callers in `cmd/tanpopo/serve.go` (`FND-004`, `[SOURCE_VERIFIED]`), and `PUT /admin/v1/orgs/{orgId}/settings/retention` returns `HTTP 404` (`FND-006`, `[SOURCE_VERIFIED]`).
3. **Partition Archival Blocked by Genesis Audit Verifier:** `internal/security/audit/logger.go:237` scans all monthly partitions under `pg_advisory_xact_lock`, and `verifier.go` hardcodes `expectedSeq := 1` (`ARCH-010`, `FND-002`, `[SOURCE_VERIFIED]`), preventing cold `WORM` archival of aged partitions without breaking `VerifyAuditChain`.
4. **The Blanket-Hold vs Crypto-Shredding Key-Coupling Paradox:** If legal-hold records remain encrypted under a tenant's operational `Org DEK` or `Project DEK`, then placing a narrow litigation hold on *one* custodian (`psu_custodian_1`) in *one* project (`proj_alpha`) creates an unacceptable dilemma:
   - Either the system blocks `ShredProjectDEK` / `ShredOrgDEK` and `SubjectPrivacySalt` erasure across the entire tenant — imposing a **blanket tenant-wide erasure freeze** that violates `BRULE-033` and `GDPR Art. 17` (`[REGULATORY_ASSUMPTION]`) for thousands of unrelated users and projects;
   - Or offboarding unrelated scopes destroys the shared `Org DEK`, rendering the held evidentiary records permanently undecipherable (`spoliation risk`).

### 1.2 Locked `TEEP-02B` / `TEEP-02C` Governance Invariants (`BRULE-033`, `BRULE-035`)
1. **Mandatory `5`-Dimension Scoped Legal Holds (`LC-12`, `[REGULATORY_ASSUMPTION]`):** Every legal hold must specify (1) `matter_id` & legal citation/authority, (2) covered `custodian_subject_ids` (or explicit project-all scope), (3) covered `project_ids` / `org_unit_ids`, (4) covered `record_classes` (`AUDIT_EVENTS`, `USAGE_SETTLEMENTS`, `TRACE_METADATA`, `CONFIG_REVISIONS`, `DEBUG_CAPSULES`, `PROMPT_VERSIONS`), and (5) bounded `[window_from_ms, window_to_ms]` plus mandatory `periodic_review_due_at_ms` (`[REGULATORY_ASSUMPTION]` configured by customer legal counsel).
2. **Dual-Custody Placement & Release (`BRULE-031`):** Both activating and releasing a legal hold require two distinct authorized principals (`COMPLIANCE_OFFICER` / `SECURITY_ADMIN` + `ORG_OWNER` / second reviewer; `proposer_principal_id != approver_principal_id`) cryptographically bound to the canonical `RFC 8785 JCS` hold specification.
3. **Zero Blanket Tenant Erasure Block & `100%` Orthogonal Containment (`BRULE-033`):** Unrelated subjects in the same project and non-held projects in the same organization must erase/crypto-shred immediately (`< 15 s` `[HYPOTHESIS]`, `NFR-007`), and operational `SUSPEND`, credential revocation, SCIM offboarding, and emergency kill-switches must execute with **zero interference** from active legal holds.
4. **Cross-Mode Portability & Epistemic Honesty (`BRULE-035`, `NFR-012`):** Must support cloud `S3 Object Lock` / `GCS Bucket Lock` / `Azure Immutable Blob` (`Mode C`) and self-hosted/air-gapped (`Mode A`/`D`) deployments without proprietary hardware appliances, never claiming automatic statutory certification (`SOC 2` / `SEC 17a-4` / `HIPAA` "certified").

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Coarse `organizations.legal_hold = true` Boolean + Live `Org DEK` Custody | Option 2: Mutable Row-Level `is_held` Column in Operational SQL Tables Only | Option 3: Mandatory Cloud S3 Object-Lock Appliance Only | **Option 4 (`PROPOSED`): `5D` Scoped `WormArchivePort` + Dual-Custody `JCS+Ed25519` Hold Tokens + Matter-Specific `crypto/hpke` Archive Seal + Per-`(org, project, subject)` Salts** |
|---|---|---|---|---|
| **Scoped Privacy & `BRULE-033` Compliance** | **Fails:** `1` held custodian blocks `GDPR` erasure across the entire organization. | Partial: row-level flags still fail when offboarding a shared project/org because ciphertexts still depend on live `Org DEK` / `Project DEK`. | Fails `Mode A`/`D` self-hosted deployments. | **Exact `5D` Isolation:** Matter-specific `HPKE` re-sealing + per-`(org_id, project_id, subject_id)` salts allow immediate shredding of all unrelated subjects, projects, and even the operational `Org DEK` (`OFFBOARDING_SCOPED_HOLD_RETAINED`). |
| **Tamper-Evidence & Dual Custody (`BRULE-031, 035`)** | Weak: single DB column update can clear hold unless externally anchored. | Vulnerable to privileged DBA `UPDATE ... SET is_held = false` without external `WORM` lock. | Strong cloud immutability, zero local/air-gap story. | **Cryptographically Anchored:** Dual-signed `Ed25519` hold/release tokens chained into `JCS` audit log + `WORM` Object Lock (`Mode C`) or signed hash-chained sealed bundles (`Mode A/D`). |
| **Erasure Speed & Chain Integrity (`NFR-007`)** | N/A (blocks erasure). | Slow `UPDATE` scans across `10,000+` partitioned rows risk breaking `JCS` audit hashes if columns mutate. | N/A. | **`O(1)` Salt Destruction (`< 15 s`, `0` Audit Mutations):** Audit/settlement rows store `HMAC-SHA256(subject_salt, raw_subject_id)`; destroying `subject_privacy_salts` unlinks identity while keeping `VerifyAuditChain` `100%` valid! |
| **Dual-DB & `CGO_ENABLED=0` (`NFR-017`)** | Portable. | Portable. | Cloud-only. | **100% `CGO_ENABLED=0` Pure Go:** Uses Go 1.26 stdlib `crypto/hpke` (`RFC 9180`), `crypto/ed25519`, and portable SQL + `WormArchivePort`. |
| **`Apache-2.0` Licensing (`NFR-018`)** | Clean. | Clean. | Clean (`AWS/GCS/Azure` REST XML/JSON over `SSRFGuardDialer`). | **Clean (`100%` `Apache-2.0` / Go stdlib; `0` copyleft SDKs).** |
| **Operational Complexity (`Mode A` vs `Mode C`)** | Trivial, non-compliant. | Moderate. | Breaks `Mode A` (`REJ-004`). | **Progressive:** Local sealed `.tpworm` directory in `Mode A/D`; S3/GCS/Azure Object Lock (`GOVERNANCE` or `COMPLIANCE` mode) in `Mode C`. |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **`SPIKE-T03-06` — `5D` Scoped Legal Hold, Non-Blanket Erasure & `HPKE P-256` Verification ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md)):**
   - Empirically verified in `SPIKE-T03-06` (`spike06_security_fips_privacy_courier.json`, **`[SIMULATED_IN_PROCESS_PROTOTYPE]`** + **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`** for `GOFIPS140=v1.0.0`; live external S3 Object-Lock `WORM` integration remains **`[UNVERIFIED]`** in `TEEP-03`):
     1. **Non-Blanket Subject & Project Erasure:** With an active `5D` hold on `(org_1, proj_A, custodian = "alice", classes = [AUDIT_EVENTS], [T0, T1])`, covered custodian `"alice"` in `proj_A` was preserved (`scoped_hold_covered_custodian_preserved: true`), erasing unrelated subject `"bob"` in `(org_1, proj_A)` **succeeded immediately** (`scoped_hold_unrelated_subject_erased: true`), erasing `"alice"` in non-held `proj_B` **succeeded immediately** (`scoped_hold_non_held_project_erased: true`), and operational `SUSPEND` containment remained `100%` orthogonal (`scoped_hold_orthogonal_suspend_allowed: true`, `BRULE-033`).
     2. **Matter-`HPKE` Seal/Open:** Verified `RFC 9180` `DHKEM(P-256) + HKDF-SHA256 + AES-256-GCM` (`hpke_rfc9180_p256_aes256gcm_seal_open: "PASS"`) and post-quantum hybrid `ML-KEM-768 + P-256` (`"OK"`) under `GOFIPS140=v1.0.0` (`GODEBUG=fips140=on`).
     3. **`[DESIGN_PROPOSAL]` Specification & Verification Boundary:** Dual-custody `Ed25519` enforcement (`rejecting proposer_key_id == approver_key_id` over `"tanpopo:legal-hold:v1\x00" || JCS(HoldScopeSpec)`) and `OFFBOARDING_SCOPED_HOLD_RETAINED` (`LC-10`) org offboarding are specified formally in `TEEP-04` and verified in post-`TEEP-05` E2E suites.
2. **Dated Standards & `SPIKE-T03-06` FIPS 140-3 Verification (`Primary Sources`):**
   - **IETF `RFC 9180`** (*Hybrid Public Key Encryption — HPKE*, Feb 2022) & **Go `1.26` Standard Library `crypto/hpke`**: `SPIKE-T03-06` (`../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-06-FIPS140-HPKE-STREAM-DLP-LEGAL-HOLD.md`) empirically proved that `X25519` is **rejected** in FIPS builds (`crypto/ecdh: use of X25519 is not allowed in FIPS 140-only mode`), whereas **`DHKEM(P-256, HKDF-SHA256)` (`0x0010`)** and post-quantum hybrid **`MLKEM768-P256`** use NIST FIPS-approved curves/KEMs under `GOFIPS140=v1.0.0` (`GODEBUG=fips140=on`). Furthermore, because `RFC 9180` XORs sequence numbers into GCM nonces, if strict `GODEBUG=fips140=only` mode is enabled, sealing transparently uses a single-shot **`ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce`** FIPS-only envelope (`ADR-CAND-16`).
   - **AWS S3 Object Lock (`x-amz-object-lock-mode: COMPLIANCE | GOVERNANCE`, `x-amz-object-lock-legal-hold: ON`)**, **GCS Bucket Lock**, and **Azure Immutable Blob Storage** (`[REGULATORY_ASSUMPTION]` — customer counsel selects retention/compliance mode per `SEC Rule 17a-4(f)` / `GDPR Art. 17(3)(e)` / `EU AI Act Art. 19`).

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We select **Option 4**: a **Per-`(org_id, project_id, subject_id)` Pseudonymization Salt Hierarchy + `5`-Dimension Scoped Legal-Hold Engine + Matter-Specific `crypto/hpke` (`DHKEM(P-256, HKDF-SHA256)` / `MLKEM768-P256`) Sealed `WormArchivePort`**.

### 4.1 Per-Subject Privacy Salt & Partition-Sealed Audit Chain (`FEAT-070`, `FEAT-135`, `ARCH-010`)
1. **Zero Raw Subject PII in Immutable Ledgers/Audit Rows:** `audit_events`, `usage_settlements`, and `request_traces_meta` never record raw user emails or external subject strings; instead they record `subject_pseudonym = "psu_" + hex(HMAC_SHA256(subject_salt, canonical_subject_id))[0:32]` referencing `subject_privacy_salts(org_id, project_id, subject_pseudonym)`.
2. **Non-Held `GDPR` Subject Erasure (`NFR-007`):** When `DELETE /admin/v1/privacy/subjects/{subjectId}` executes:
   - For every `(org_id, project_id)` not covered by an active `DUAL_CUSTODY_ACTIVE` legal hold matching that subject, Tanpopo deletes the wrapped `subject_salt` from `subject_privacy_salts`, purges any opt-in debug capsules/threads, appends a tombstoned `subject_salt_id` digest to `TombstoneWitnessPort` (`ADR-CAND-27`), and issues a signed `JCS` Erasure Receipt — **mutating `0` bytes in `audit_events` or `usage_settlements`** so `VerifyAuditChain` and financial totals remain `100%` intact.
   - If `(org_id, project_id, subject)` *is* covered by an active `5D` legal hold (`[REGULATORY_ASSUMPTION]`, e.g., `GDPR Art. 17(3)(e)` establishment/exercise/defense of legal claims), only the held `(project_id, [from_ms, to_ms], record_classes)` slice is preserved inside the `HPKE`-sealed matter archive while non-held projects and live access tokens are erased/revoked immediately (`HTTP 207` / structured partial-hold receipt citing `matter_id`).
3. **`AuditChainHead` & `AuditPartitionSeal` (`ARCH-010`, `FND-002`):** Before detaching or archiving a monthly partition `audit_events_YYYY_MM` to cold `WORM` storage, Tanpopo writes its terminal `(first_seq, last_seq, first_prev_hash, terminal_entry_hash, ed25519_seal_sig)` into `audit_partition_seals`, allowing `VerifyAuditChain` to verify active online partitions in `O(1)` from `first_seq` without scanning detached cold history.

### 4.2 Dual-Engine Relational Schema (`SQLite WAL` & `PostgreSQL 16 FORCE RLS`)

```sql
-- 1. Per-(org, project, subject) pseudonymization salts (wrapped under Project DEK via cipher.NewGCMWithRandomNonce)
CREATE TABLE subject_privacy_salts (
    org_id               VARCHAR(40) NOT NULL,
    project_id           VARCHAR(40) NOT NULL,
    subject_pseudonym    VARCHAR(40) NOT NULL, -- 'psu_<32_hex>'
    subject_lookup_hmac  CHAR(64)    NOT NULL, -- Blind lookup key under rotating Project Locator Key
    aead_alg             VARCHAR(32) NOT NULL DEFAULT 'AES-256-GCM-RANDNONCE',
    wrapped_subject_salt BLOB        NOT NULL, -- [12B_module_nonce || 256b_salt_ciphertext || 16B_tag] via cipher.NewGCMWithRandomNonce
    created_at_ms        BIGINT      NOT NULL,
    PRIMARY KEY (org_id, project_id, subject_pseudonym),
    UNIQUE (org_id, project_id, subject_lookup_hmac),
    FOREIGN KEY (org_id, project_id) REFERENCES project_encryption_keys(org_id, project_id) ON DELETE CASCADE
);

-- 2. Five-Dimension Scoped Legal-Hold Matters (LC-12)
CREATE TABLE legal_hold_matters (
    id                         VARCHAR(40)  NOT NULL, -- 'lhm_<26_base32>'
    org_id                     VARCHAR(40)  NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    matter_external_ref        VARCHAR(128) NOT NULL, -- Case / subpoena / docket identifier
    legal_citation_note        TEXT         NOT NULL, -- Customer counsel authority ([REGULATORY_ASSUMPTION])
    -- Dimension 2 & 3: Explicit Custodian & Project/OrgUnit Scope (non-empty arrays required; blanket '*' forbidden without explicit org-wide attestation)
    scoped_project_ids_json    TEXT         NOT NULL,
    scoped_custodians_json     TEXT         NOT NULL, -- ["psu_..."] or ["ALL_CUSTODIANS_IN_SCOPED_PROJECTS"]
    -- Dimension 4: Explicit Record Classes
    scoped_record_classes_json TEXT         NOT NULL, -- Subset of AUDIT_EVENTS, USAGE_SETTLEMENTS, TRACE_METADATA, CONFIG_REVISIONS, DEBUG_CAPSULES, PROMPT_VERSIONS
    -- Dimension 5: Bounded Time Window & Mandatory Review Cadence
    window_from_ms             BIGINT       NOT NULL,
    window_to_ms               BIGINT       NOT NULL CHECK (window_to_ms >= window_from_ms),
    periodic_review_due_at_ms  BIGINT       NOT NULL,
    -- Dedicated Matter Public Key (FIPS-safe DHKEM(P-256, HKDF-SHA256) default + optional MLKEM768-P256 PQ-hybrid)
    hpke_kem_suite             VARCHAR(40)  NOT NULL DEFAULT 'DHKEM_P256_HKDF_SHA256'
                               CHECK (hpke_kem_suite IN ('DHKEM_P256_HKDF_SHA256', 'MLKEM768_P256_HKDF_SHA256', 'FIPS_ONLY_ECDH_P256_GCM')),
    matter_hpke_public_key_b64 TEXT         NOT NULL CHECK (length(matter_hpke_public_key_b64) <= 4096), -- Accommodates 65B P-256 & 1,249B ML-KEM-768+P-256 public keys
    matter_hpke_key_id         VARCHAR(64)  NOT NULL,
    -- Dual-Custody Cryptographic Hold Token (BRULE-031)
    scope_jcs_sha256           CHAR(64)     NOT NULL,
    proposer_principal_id      VARCHAR(40)  NOT NULL,
    proposer_ed25519_sig_b64   TEXT         NOT NULL,
    approver_principal_id      VARCHAR(40),
    approver_ed25519_sig_b64   TEXT,
    state                      VARCHAR(36)  NOT NULL
                               CHECK (state IN (
                                   'PROPOSED_SCOPED', 'DUAL_CUSTODY_ACTIVE', 'PERIODIC_REVIEW_DUE',
                                   'RELEASE_PENDING_SECOND_APPROVER', 'RELEASED_RETENTION_RESUMED', 'EXPIRED_PURGED'
                               )),
    release_proposer_id        VARCHAR(40),
    release_approver_id        VARCHAR(40),
    release_token_jcs_json     TEXT,
    created_at_ms              BIGINT       NOT NULL,
    activated_at_ms            BIGINT,
    released_at_ms             BIGINT,
    PRIMARY KEY (org_id, id),
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (release_approver_id IS NULL OR release_approver_id <> release_proposer_id)
);

-- 3. Sealed WORM Evidence Bundles exported to WormArchivePort
CREATE TABLE legal_hold_worm_bundles (
    bundle_id           VARCHAR(40)  NOT NULL, -- 'wrm_<26_base32>'
    org_id              VARCHAR(40)  NOT NULL,
    matter_id           VARCHAR(40)  NOT NULL,
    bundle_seq          BIGINT       NOT NULL CHECK (bundle_seq >= 1),
    prev_bundle_sha256  CHAR(64)     NOT NULL,
    ciphertext_sha256   CHAR(64)     NOT NULL,
    hpke_kem_suite      VARCHAR(40)  NOT NULL DEFAULT 'DHKEM_P256_HKDF_SHA256',
    hpke_enc_b64        TEXT         NOT NULL CHECK (length(hpke_enc_b64) <= 4096), -- Accommodates 65B P-256 & 1,153B ML-KEM-768+P-256 encapsulated keys
    storage_uri         TEXT         NOT NULL, -- s3://... (Object Lock) or file:///.../worm/
    worm_backend_mode   VARCHAR(32)  NOT NULL CHECK (worm_backend_mode IN ('CLOUD_OBJECT_LOCK_COMPLIANCE', 'CLOUD_OBJECT_LOCK_GOVERNANCE', 'LOCAL_SEALED_HASH_CHAIN')),
    ed25519_manifest_sig TEXT        NOT NULL,
    created_at_ms       BIGINT       NOT NULL,
    PRIMARY KEY (org_id, matter_id, bundle_seq),
    FOREIGN KEY (org_id, matter_id) REFERENCES legal_hold_matters(org_id, id) ON DELETE RESTRICT
);
```

### 4.3 `WormArchivePort` & Matter-HPKE Cryptographic Envelope

```mermaid
flowchart LR
    subgraph Live["Live Operational Storage (Project DEK)"]
        Rec["Covered Records Matching 5D Scope<br/>(org_id, project_id, custodian, class, [from,to])"]
    end

    subgraph HoldGate["Dual-Custody Matter Engine (LC-12)"]
        Token["Dual-Signed Hold Token<br/>tanpopo:legal-hold:v1 || JCS(Scope)<br/>(Proposer != Approver)"]
        HPKE["Go 1.26 crypto/hpke Seal (FIPS-Ready)<br/>Default: DHKEM(P-256, HKDF-SHA256)<br/>Optional PQ: MLKEM768-P256 + AES-256-GCM"]
    end

    subgraph Sinks["WormArchivePort Backends"]
        Cloud["Mode C: S3 / GCS / Azure Object Lock<br/>(HTTP Lock Headers + ETag/VersionId Pin)"]
        Local["Mode A / Air-Gap: Append-Only .tpworm<br/>(Ed25519 Hash-Chained Sealed Directory)"]
    end

    Rec --> Token --> HPKE --> Cloud & Local
```

- **Domain-Separated Dual-Custody Signatures:**
  - Placement signs `"tanpopo:legal-hold-place:v1\x00" || JCS(HoldScopeSpec)`.
  - Release signs `"tanpopo:legal-hold-release:v1\x00" || JCS(HoldReleaseSpec)`.
- **Decoupled Key Custody:** Once matching records are sealed into `legal_hold_worm_bundles` under `matter_hpke_public_key_b64` (`AAD = "tanpopo:worm:v1:" + org_id + ":" + matter_id + ":" + bundle_seq`), they have **zero cryptographic dependency on operational `Org DEK` or `Project DEK`**. Thus, offboarding the rest of the organization (`OFFBOARDING_SCOPED_HOLD_RETAINED`) safely crypto-shreds live operational keys and immediately blocks all runtime traffic (`SUSPENDED` / `DELETING_FENCED`), while upon dual-custody hold release (`RELEASED_RETENTION_RESUMED`), deleting the final `legal_hold_worm_bundles` transitions the org cleanly to `CRYPTO_SHREDDED_TOMBSTONED`.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Eliminates the false dichotomy between `GDPR` right-to-erasure (`FEAT-135`) and litigation preservation (`FEAT-137`) (`[REGULATORY_ASSUMPTION]`), satisfying `BRULE-033` and `NFR-007` with zero audit hash-chain rewrites.
  - Remediates `FND-004` (`ttl.NewCleaner` active runtime wiring, consulting `legal_hold_matters` before purging expired rows) and `FND-006` (`PUT /settings/retention`).
- **Explicit Trade-Offs & Epistemic Boundaries (`BRULE-035`):**
  - *`Mode A` Local Disk Root Threat Model:* In `Mode A` (`LOCAL_SEALED_HASH_CHAIN` without cloud `COMPLIANCE` Object Lock), `Ed25519` chained manifests guarantee **cryptographic tamper-detection** if a local root administrator deletes or edits a `.tpworm` file, whereas physical `WORM` deletion prevention against a rogue host `root` user requires `Mode C` cloud Object Lock (`COMPLIANCE` mode) or external network-mounted `WORM` storage. Console UI and compliance exports explicitly label `worm_backend_mode` (`BRULE-035`).
  - *Offline Matter Private-Key Custody:* Because `matter_hpke_public_key_b64` is held by customer legal/compliance counsel (or enterprise HSM), losing the offline Matter Private Key renders sealed `WORM` bundles unrecoverable by design (identical to recipient-key `HPKE` debug capsules under `DEC-CAND-13=A`).

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, implementation must **halt and escalate a formal Change Request** if any of the following occur:
1. **Unrelated Subject / Project Blockage (`BRULE-033`):** Placing a `DUAL_CUSTODY_ACTIVE` hold on Custodian A in Project 1 blocks `DELETE /admin/v1/privacy/subjects/{custodianB}` in Project 1 or blocks `ShredProjectDEK` on Project 2.
2. **Audit Hash-Chain Breakage (`NFR-007`):** Destroying `subject_privacy_salts` across a `10,000`-record seeded database either takes `>= 15 s` on reference CI hardware (`[HYPOTHESIS]`) or causes `VerifyAuditChain` to report `> 0` hash mismatches across active or `AuditPartitionSeal`-sealed partitions.
3. **Containment Interference (`BRULE-028`, `BRULE-033`):** An active legal hold delays or prevents `SUSPEND`, Virtual Key revocation, `SCIM active=false`, or emergency extension quarantine.
4. **Single-Actor Hold Bypass (`BRULE-031`):** Any API, CLI, or DB state transition activates or releases a `legal_hold_matters` record without two distinct principal approvals (`proposer != approver`).
