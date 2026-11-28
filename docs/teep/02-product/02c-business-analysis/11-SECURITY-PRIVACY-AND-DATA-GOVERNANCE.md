# 11 — Security, Privacy, Key Custody & Data-Lifecycle Governance Requirements

- **Document ID:** `TEEP-02C-DOC-11`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governed Features:** `FEAT-047`..`FEAT-059`, `FEAT-069`..`FEAT-074`, `FEAT-096`, `FEAT-134`..`FEAT-138`, `FEAT-142`
- **Approved Strategic Decisions Embedded:** `DEC-CAND-06 = OPTION A` (Stateless default), `DEC-CAND-07 = OPTION B` (Honest Realtime mode security boundaries), `DEC-CAND-13 = OPTION A` (Metadata-only observability default; bounded recipient-public-key debug capture primary), `DEC-CAND-14 = OPTION A` (`--admin-listen`), `DEC-CAND-17 = OPTION A` (`0` 3P JS / `0` custom iframe on Admin origin)
- **Deferred `TEEP-03` Technical Decisions:** `DEC-CAND-12` (PostgreSQL `FORCE RLS` & operator schema), `DEC-CAND-16` (PG backup verification & `FIPS 140-3` profile), plus `HPKE` suite & `WORM` dual-custody adapter details

---

## 1. Pre-Egress Confidentiality Gate & Guardrail Execution Model (`BRULE-026`, `BRULE-027`)

1. **Mandatory Pre-Transmission Ordering (`BRULE-026`):**
   - Any guardrail rule classified as **egress-blocking or confidentiality-preserving** — including `PII` redaction/blocking, credential/API-key/private-key leak detection, reversible `PII` tokenization (`FEAT-136`), source-code/IP DLP, indirect tool-output prompt-injection blocking (`FEAT-057`), or jurisdiction/residency egress blocking — **MUST complete evaluation (and transformation) in full before a single byte of the inspected request, file, tool output, or RAG query is transmitted upstream**.
   - Parallel speculative execution is permitted **only** for non-confidentiality policy scorers or when upstream socket transmission itself is held behind the guardrail commit barrier.
2. **Streaming Output & Reversible Tokenization Safety (`BRULE-027`, `FEAT-054`, `FEAT-136`):**
   - Streaming responses pass through a rune-boundary-safe UTF-8 holdback window so multi-chunk secrets, policy-violating completions, or ephemeral tokenization placeholders (`[PII_PERSON_1]`) are intercepted/rehydrated cleanly in memory without leaking partial secrets or invalid UTF-8 sequences; placeholder maps are zeroized immediately on stream close (`clear(buf)`).
3. **Security Rule Templates, Policy Dry-Run & Incident History (`FEAT-054`..`FEAT-057`, `FEAT-142`):**
   - Out-of-the-box localized templates cover Regulated Finance (`PCI`/`IBAN`/API secrets), Healthcare (`PHI` patterns), EU Privacy (`GDPR` identifiers), and Safe Coding Agents (credential/SSH-key/env-file leak block + hosted-MCP bypass block).
   - Administrators can test candidate rules against synthetic sample fixtures in the Console/CLI without persisting customer prompts, and inspect a redacted **Security Incident History** recording rule ID, action (`BLOCKED`, `REDACTED`, `TOKENIZED`, `QUARANTINED`), route/key/principal metadata, and forensic correlation IDs (`0` raw secret echo).

---

## 2. Privacy-First Observability & Bounded Debug Capture (`DEC-CAND-13 = OPTION A`, `BRULE-025`)

- **Default Posture:** `100%` metadata-only tracing (`request_traces_meta`), metrics, and audit logs; prompt/response/tool bodies are **never** written to disk, SQLite, PostgreSQL, Valkey, or `OTLP` spans by default (`FEAT-047`, `FEAT-050`).
- **Explicit, Bounded Failure Debug Capture (`FEAT-134`, `LC-13`):**
  1. **Primary Mode — Recipient-Public-Key Encrypted Capsules:** A project owner registers an offline public encryption key (pinned in the `JCS` audit chain; private key never uploaded to Tanpopo). Under explicit trigger predicates (e.g., `5xx` adapter faults or schema rejections), strict sampling %, max byte ceiling, and hard TTL (`<= 72h`), Tanpopo first runs `BlindHostCredentialBroker` secret scrubbing, seals the sanitized payload to the recipient public key, zeroes plaintext buffers, and stores the ciphertext capsule until TTL purge or owner export.
  2. **Optional Mode — Governed Vault Debug Sessions:** Time-boxed (`<= 1h`), sample-capped Project-DEK debug sessions requiring **Four-Eyes independent approval (`FEAT-068`)** and emitting persistent Console banner warnings while active.
  3. **Explicit Threat-Model Honesty:** Documentation and UI explicitly state that while recipient-public-key capsules prevent post-capture decryption by DBAs, backup thieves, or Control-Plane operators at rest, **no gateway-encrypted capture can protect in-flight plaintext against a live root/memory compromise of the active Data-Plane host during request processing** (`TEEP-03` evaluates the full `RFC 9180 HPKE` and runtime threat model).

---

## 3. Vault Key Custody & `FND-001` PostgreSQL `FORCE RLS` Safety (`FEAT-059`, `BRULE-032`)

- **3-Tier Envelope Hierarchy (`LC-09`):** `External Cloud KMS / HSM / Local Master KEK -> Organization DEK (org_encryption_keys) -> Project DEK (project_encryption_keys) -> Secret / Cache / Thread / Prompt Ciphertexts` with strict `AAD` binding `(org_id, project_id, resource_type, resource_id, key_generation)`.
- **Mandatory `FND-001` / `DEF-072` Reproduction & Remediation Gate:**
  - Source inspection of `internal/admin/http/ops_lifecycle.go:196` identified `SELECT COUNT(*) FROM org_encryption_keys WHERE kek_key_id = ?` executing under `withOperatorReadTx` (`current_org_id = ''`) against `org_encryption_keys` (`FORCE ROW LEVEL SECURITY` in `0001_full_schema_rls_partitions.sql:1363-1367`).
  - Before production PostgreSQL `KEK` retirement workflows are certified, engineering **must** (a) non-destructively reproduce this behavior in an isolated ephemeral PostgreSQL 16 test container with populated multi-org `org_encryption_keys` rows (`0` destructive tests on existing data), (b) enforce an RLS-safe cross-tenant active-KEK reference count that deterministically returns `HTTP 409 org_deks_not_rewrapped` whenever `>= 1` `org_encryption_keys` row references the retiring `KEK`, (c) support `<kek_id>=<key_material>` parsing for `TANPOPO_MASTER_KEY_PREVIOUS`, and (d) broadcast cluster-wide `KEY_RETIRE` memory scrubbing across all CP and DP nodes (`NFR-011`).

---

## 4. Explicit Five-Way Data Lifecycle Interaction Matrix (`BRULE-033`)

Coordinator Review Session `G3` mandated explicit, conflict-free business rules governing the interaction of **Erasure**, **Retention**, **Backup Restoration**, **Pseudonymization**, and **Legal Hold**:

| Lifecycle Mechanism | Primary Scope | Interaction With Retention & Audit Chains (`FEAT-051`, `070`) | Interaction With Subject Erasure (`FEAT-135`) & Tenant Shredding (`FEAT-074`) | Interaction With Backups & Restore Drills (`FEAT-096`) | Interaction With Active `WORM` Legal Hold (`FEAT-137`) |
|---|---|---|---|---|---|
| **1. Configurable TTL Retention (`FEAT-051`)** | `request_traces_meta`, debug capsules, uploaded `/v1/files`, ephemeral threads, webhook history. | Purges expired operational rows on schedule; sealed `AuditPartitionSeal` records (`ARCH-010`) preserve gapless `JCS` hash verification after old partition drop. | Erasure accelerates immediate destruction ahead of scheduled TTL expiry. | Expired artifacts age out of future backups naturally according to backup retention policy. | **Suspended for Held Scope:** Active `WORM` Legal Hold pauses TTL deletion on covered audit/compliance records until dual-custody hold release. |
| **2. Per-Subject `HMAC` Pseudonymization (`FEAT-135`)** | End-user `user` / `subject_id` fields in traces, settlements, and audit metadata. | Audit and settlement rows store `HMAC(subject_salt, raw_subject_id)` from inception rather than cleartext PII, keeping `JCS` hashes over pseudonymous digests intact. | Destroying `SubjectPrivacySalt` (`salt-shredding`) renders historical pseudonyms irreversible without mutating a single byte of `audit_events` or `usage_settlements` (`NFR-007`). | External KMS / rotated KEK ensures shredded subject salt rows cannot be unwrapped if old DEKs/KEKs are retired. | **Subject-Scoped Hold Check:** If a specific subject/org is under active Legal Hold (`GDPR Art. 17(3)(e)` legal-defense exemption), salt destruction for covered records returns `409 legal_hold_active` and logs an audited hold-deferral receipt; once released, queued salt-shredding completes. |
| **3. Tenant Crypto-Shredding (`FEAT-059`, `074`)** | Entire `Organization` (`org_id`) offboarding. | Immediately fences all org Virtual Keys, sessions, WIF policies, and streams (`DELETING_FENCED`), destroys `Org DEK` / external KMS key, and records a `SYSTEM` audit tombstone. | Supersedes per-subject erasure for the entire tenant while preserving non-PII `SYSTEM` chain continuity. | Restore engine checks an external/signed **Erasure Tombstone Registry** before opening Data-Plane readiness so restoring a pre-shred backup never silently resurrects an erased tenant (`BRULE-055`). | **Blocked Pre-Mutation While Active Hold Exists:** Initiating org deletion (`DELETE`) on an org in `LEGAL_HOLD_FROZEN` rejects pre-mutation with `409 legal_hold_active` (`0` live-traffic mutation; explicit `SUSPEND` available separately) until dual-custody hold release. |
| **4. Encrypted Backups & Restore (`FEAT-096`)** | `.tpop.enc` (SQLite) & PG `PITR` + Vault envelope verification. | Verifies `JCS` audit chains and ledger checksums inside isolated restore sandboxes without touching live clusters. | Pre-shred cold backups under static local env KEKs carry explicit warning (`COND-PO-02`); external Cloud KMS key destruction or Master KEK rotation + retirement (`DR-03`) permanently prevents cold-backup DEK unwrap. | Enforces revocation and erasure tombstones prior to traffic admission on restore. | WORM archive stores reside in an independent immutable sink (`Object Lock` / append-only store) separate from mutable operational DB backups. |
| **5. `WORM` Legal-Hold Archiver (`FEAT-137`, `LC-12`)** | Tamper-evident compliance/audit/metadata archive for regulated matters. | Streams signed `JCS` records to immutable `WORM` storage (`RETENTION_GOVERNANCE` / `COMPLIANCE` semantics). | Takes statutory precedence (`Art. 17(3)(e)`) **only** over covered matter scope & time window; requires **dual-custody (`SECURITY_REVIEWER` + `COMPLIANCE_AUDITOR` / `ORG_OWNER`)** both to place and to release a hold. | Survives operational DB loss independently; verified via detached Ed25519 manifest chains. | Terminal expiry occurs only after both hold release AND base statutory retention window elapse. |

---

## 5. Evidence Integrity vs Certification & Input-Truth Boundaries (`BRULE-035`)

- **No False Certification Claims:** Tanpopo provides technical controls and automated evidence exporters (`FEAT-071`, `FEAT-072`) mapped to `EU AI Act`, `ISO/IEC 42001`, `SOC 2`, and `HIPAA` control families, but **never** claims that deploying Tanpopo makes an organization "certified" or "compliant."
- **Cryptographic Tamper-Evidence != Upstream Input Accuracy:** `RFC 8785 JCS` hash chains and `Ed25519` signatures prove that recorded events, configuration revisions, and settlement rows **have not been altered since Tanpopo recorded them**; they do not prove that an upstream model provider's reported token count or an administrator's manually entered custom rate card was free of upstream/human entry error (hence `FEAT-043` cloud-invoice variance reconciliation and `BRULE-007` price-swing quarantine).
