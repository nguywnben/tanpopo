# 08 — Resource Lifecycle & State-Transition Models (`LC-01` .. `LC-22`)

- **Document ID:** `TEEP-02C-DOC-08`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Machine-Readable Companion:** [`data/resource-lifecycle-models.json`](./data/resource-lifecycle-models.json), [`data/resource-lifecycle-models.csv`](./data/resource-lifecycle-models.csv)
- **Purpose:** Formalizes explicit states, transition guards, authorized actors, side effects, and terminal **non-resurrection invariants** across all `22` governed domain resources (`FEAT-120` ordinary lifecycle parity + specialized financial, privacy, agentic, extension, and fleet state machines).

---

## 1. Canonical Ordinary Infrastructure Resource Lifecycle (`LC-01`, `LC-02`, `FEAT-120`)

```mermaid
stateDiagram-v2
    [*] --> DRAFT
    DRAFT --> ACTIVE: Probe / Validation Passed
    ACTIVE --> DEPRECATED: Mark Deprecated (Replacement Linked + Sunset Date)
    ACTIVE --> DRAINING: Drain Initiated (No New Routes; In-Flight Completes)
    DEPRECATED --> DRAINING: Sunset Reached or Manual Drain
    ACTIVE --> DISABLED: Graceful Non-Incident Disable
    DRAINING --> DISABLED: Active Streams == 0
    DISABLED --> ACTIVE: Re-Enable (Policy & Health Verified)
    DISABLED --> RETIRED: Retire (Zero Active Route/Consumer Refs or Forced Cutover)
    RETIRED --> DELETED: Delete (Tombstone + JCS Audit Event; Historical Ledgers Preserved)
    DELETED --> [*]
```

---

## 2. Specialized Financial, Key-Custody, Legal-Hold & Fleet State Machines

```mermaid
stateDiagram-v2
    state "LC-10 & LC-12: Privacy / Erasure vs WORM Legal Hold" as Priv {
        ACTIVE_ORG --> LEGAL_HOLD_FROZEN: Dual-Custody Legal Hold Placed (FEAT-137)
        LEGAL_HOLD_FROZEN --> ACTIVE_ORG: Dual-Custody Hold Released
        ACTIVE_ORG --> DELETING_FENCED: Four-Eyes Crypto-Shred Approved (No Active Hold)
        DELETING_FENCED --> CRYPTO_SHREDDED_TOMBSTONED: DEKs Destroyed + Tombstone Recorded
    }
```

---

## 3. Complete Specification of All `22` Lifecycle Models (`LC-01` .. `LC-22`)

| ID | Governed Resource | Canonical States | Key Transition Guards & Authorized Actors | Side Effects & Terminal Non-Resurrection Invariants |
|---|---|---|---|---|
| **`LC-01`** | **Provider Connection** (`FEAT-011`..`015`) | `DRAFT -> UNVERIFIED -> ACTIVE <-> DEGRADED -> DRAINING -> DISABLED -> RETIRED -> DELETED` | Create/Edit/Disable: `ORG_OWNER`/`TEAM_ADMIN`; `DELETED` blocked (`409 resource_in_use`) while referenced by active routes unless force-detached. | `DRAINING` stops new admissions while active streams finish; `DELETED` shreds bound non-shared Vault secret slots without erasing historical `usage_settlements`. |
| **`LC-02`** | **Logical Model & Deployment** (`FEAT-018`..`022`) | `DISCOVERED -> ACTIVE -> DEPRECATED -> DRAINING -> DISABLED -> RETIRED -> DELETED` | `DISCOVERED` distinguishes public catalog vs account entitlement (`BRULE-005`); `DEPRECATED` attaches Migration Advisor candidate (`FEAT-022`). | `PG-004` closed: full Console/CLI/API retire & delete with Blast-Radius SPOF check (`FEAT-140`); historical settlements retain immutable model IDs. |
| **`LC-03`** | **Routing Policy & Target Binding** (`FEAT-024`..`031`) | `DRAFT -> SIMULATED -> CANARY_ACTIVE -> ACTIVE <-> DISABLED -> SUPERSEDED -> DELETED` | `SIMULATED` records metadata-only What-If receipt (`FEAT-139`); `ACTIVE` guarded by `If-Match` and monotonic `ABAC` (`BRULE-013`). | Every edit emits a new forward revision (`LC-20`) and increments `config_epoch` for incremental `ConfigSnapshot` sync (`ARCH-006`). |
| **`LC-04`** | **Virtual Key, PAT & Service Account** (`FEAT-065`, `067`) | `ISSUED_ACTIVE -> ROTATING_GRACE -> SUSPENDED -> EXPIRED -> REVOKED` | Plane selection mandatory (`PG-012`); `expires_at_ms <= now` projects `EXPIRED` immediately (`PG-002`); Playground end-session triggers `REVOKED` (`PG-006`). | **`REVOKED` is permanently terminal:** severs active streams in `< 5s` (`[HYPOTHESIS]`) and can **never** be un-revoked by config rollback or backup restore (`BRULE-053`). |
| **`LC-05`** | **Budget Reservation, Escrow & Settlement** (`FEAT-037`..`043`) | `RESERVATION_HELD / ESCROW_ACTIVE -> SETTLED_ACTUAL / SETTLED_ESTIMATED / SETTLED_UNRECONCILED -> RECONCILED_FINAL` *(or `RELEASED_ABORTED`)* | Pre-request hold atomic across all ancestor scopes (`BRULE-019`); `RECONCILED_FINAL` requires cloud-bill variance check (`FEAT-043`) or period sign-off (`FEAT-042`). | Pre-egress rejection transitions to `RELEASED_ABORTED` (`0` spend); mid-stream abort settles incurred compute (`BRULE-018`); settled rows are append-only immutable. |
| **`LC-06`** | **Asynchronous Batch Job** (`FEAT-125`) | `VALIDATING -> QUEUED -> IN_PROGRESS -> FINALIZING -> COMPLETED / FAILED / CANCELLING -> CANCELLED / EXPIRED` | Requires `READY` DLP-scanned input file (`LC-07`) and sufficient `BATCH_ESCROW` headroom (`BRULE-010`). | `CANCELLED` halts unstarted items, settles completed items, and releases remaining `BATCH_ESCROW` balance. |
| **`LC-07`** | **Tenant Uploaded File (`/v1/files`)** (`FEAT-126`) | `UPLOADING -> DLP_SCANNING -> READY / QUARANTINED_DLP -> EXPIRING -> SHREDDED_DELETED` | File cannot be referenced by inference/batch/OCR until `DLP_SCANNING` passes (`BRULE-026`); strict `(org_id, project_id)` handle isolation. | `QUARANTINED_DLP` logs security incident; `SHREDDED_DELETED` destroys file DEK/ciphertext permanently at TTL or explicit delete. |
| **`LC-08`** | **Realtime Session & Multimodal Async Job** (`FEAT-127`, `128`) | `TOKEN_ISSUED_OR_CONNECTING -> ACTIVE_STREAMING_OR_RENDERING -> CLOSING_SETTLING -> COMPLETED / TERMINATED_POLICY / FAILED / EXPIRED` | Distinguishes `BROKERED_DIRECT` vs `PROXIED_GOVERNED` capabilities (`DEC-CAND-07=B`, `BRULE-008`). | `TERMINATED_POLICY` severs proxied WebSocket on guardrail/budget trip; expired async video outputs purge automatically per retention policy. |
| **`LC-09`** | **Vault `KEK` / `Org DEK` / `Project DEK`** (`FEAT-059`) | `STAGED -> ACTIVE_PRIMARY -> DECRYPT_ONLY_REWRAPPING -> RETIRED_SCRUBBED / CRYPTO_SHREDDED` | `RETIRED_SCRUBBED` requires Four-Eyes (`BRULE-031`) + RLS-safe verification that `0` `org_encryption_keys` reference the `KEK` (`BRULE-032`, `FND-001`). | Broadcasts `KEY_RETIRE` across all CP/DP nodes to zeroize retired key bytes in RAM; `CRYPTO_SHREDDED` is irreversible. |
| **`LC-10`** | **Organization, OrgUnit & Subject Privacy** (`FEAT-066`, `074`, `135`) | `PROVISIONING -> ACTIVE <-> SUSPENDED <-> LEGAL_HOLD_FROZEN -> DELETING_FENCED -> CRYPTO_SHREDDED_TOMBSTONED` | `DELETING_FENCED` blocked (`409`) while `LEGAL_HOLD_FROZEN` (`BRULE-033`); requires Four-Eyes for production org shredding. | `DELETING_FENCED` immediately blocks all auth/keys/streams (`FND-007`); `CRYPTO_SHREDDED_TOMBSTONED` blocks silent backup resurrection (`BRULE-055`). |
| **`LC-11`** | **Four-Eyes Approval Request** (`FEAT-068`) | `PENDING_APPROVAL -> APPROVED_EXECUTING -> EXECUTED / REJECTED / CANCELLED_BY_PROPOSER / EXPIRED_STALE_DIFF` | Enforces `approver_principal_id != proposer_principal_id` (`BRULE-031`) and exact `mutation_sha256` + target `ETag` match. | Concurrent target edit transitions request to `EXPIRED_STALE_DIFF` (`409`); approval/rejection updates Console rail badge immediately. |
| **`LC-12`** | **`WORM` Legal-Hold Matter** (`FEAT-137`) | `PROPOSED -> DUAL_CUSTODY_ACTIVE -> RELEASE_PENDING_SECOND_APPROVER -> RELEASED_RETENTION_RESUMED -> EXPIRED_PURGED` | Placement and release both require dual-custody sign-off (`SECURITY_REVIEWER` + `COMPLIANCE_AUDITOR`/`ORG_OWNER`). | Freezes covered records against TTL purge and `GDPR` salt-shredding during `DUAL_CUSTODY_ACTIVE`, resuming pending erasures on release (`BRULE-033`). |
| **`LC-13`** | **Failure Debug Capsule** (`FEAT-134`) | `POLICY_ARMED -> SEALED_STORED -> EXPORTED_AUDITED -> TTL_EXPIRED_PURGED / SHREDDED` | Disabled by default (`DEC-CAND-13=A`); recipient public key pinned in `JCS` audit chain; Vault session mode requires Four-Eyes. | Runs post-`BlindHostCredentialBroker` scrub; hard TTL (`<= 72h`) purges ciphertext deterministically. |
| **`LC-14`** | **MCP Server & Schema Pin** (`FEAT-075`..`078`) | `REGISTERED_UNPROBED -> ACTIVE_PINNED -> DRIFT_DETECTED_SHADOW / DRIFT_QUARANTINED -> DRAINING -> DISABLED -> RETIRED -> DELETED` | Upstream schema hash change transitions `ACTIVE_PINNED` to `DRIFT_DETECTED_SHADOW` or `DRIFT_QUARANTINED` until reviewed (`BRULE-038`). | `PG-004` closed: full retire/delete lifecycle; `SM-06` `HITL` decisions decrement rail badge immediately (`DEF-020`). |
| **`LC-15`** | **A2A Agent & Delegated Task** (`FEAT-083`..`087`) | `SUBMITTED -> WORKING -> INPUT_REQUIRED / AUTH_REQUIRED -> COMPLETED / CANCELED / FAILED / REJECTED` | Aligned to official `A2A` task states (`DEC-CAND-05=A`); enforces hop ceiling and tree budget (`BRULE-040`). | Swarm containment (`FEAT-087`) transitions active descendant tasks to `CANCELED` and settles partial leaf usage (`BRULE-018`). |
| **`LC-16`** | **Versioned Prompt & Alias** (`FEAT-088`..`090`) | `DRAFT -> PUBLISHED_IMMUTABLE -> ALIAS_BOUND_CANARY -> ALIAS_BOUND_ACTIVE -> DEPRECATED -> ARCHIVED` | `PUBLISHED_IMMUTABLE` freezes template text/schema hash; `prod` alias rebinding supports optional Eval receipt + Four-Eyes gate. | Alias rollback re-points pointer in `O(1)` without mutating historical prompt version blobs. |
| **`LC-17`** | **Evaluation Run** (`FEAT-091`..`094`) | `QUEUED -> RUNNING_BUDGET_CAPPED -> PASSED / FAILED_THRESHOLD / HALTED_BUDGET_CAP / ABORTED` | Requires bounded eval/shadow budget envelope (`DEC-CAND-10=A`, `BRULE-041`). | `HALTED_BUDGET_CAP` stops eval spend cleanly without impacting live production inference routes. |
| **`LC-18`** | **Extension Installation** (`FEAT-105`..`111`) | `DISCOVERED -> STAGED_PENDING_CONSENT -> CANARY_ACTIVE -> ENABLED_ACTIVE <-> INSTALLED_DISABLED -> QUARANTINED -> UNINSTALLED` | `Delta-P` capability expansion forces `STAGED_PENDING_CONSENT` (`BRULE-047`); clearing a kill-switch leaves package `QUARANTINED` until explicit unquarantine + re-enable (`DEF-082`). | `INSTALLED_DISABLED` provides clean non-incident disable (`DEF-044`); `UNINSTALLED` requires zero active route/connection bindings (`CT-04`). |
| **`LC-19`** | **Notification Outbox Delivery** (`FEAT-112`..`117`) | `ENQUEUED_TX -> DEDUPLICATED_OR_QUIET_HELD -> DISPATCHING -> DELIVERED_ACKED / RETRY_BACKOFF -> DEAD_LETTERED -> REPLAYED` | `CRITICAL` events bypass `QUIET_HELD` (`BRULE-048`); single deduplicated insert per domain event (`FND-009`). | `DEAD_LETTERED` deliveries retain redacted payloads for operator inspection and 1-click/CLI replay. |
| **`LC-20`** | **Config Revision, GitOps Plan & Pack** (`FEAT-143`..`148`) | `PLANNED_DIFFED -> SIMULATED_WHAT_IF -> APPROVAL_PENDING -> APPLIED_COMMITTED -> SUPERSEDED / ROLLED_BACK_FORWARD_REV` | `APPLIED_COMMITTED` and rollback enforce `If-Match` concurrency and non-resurrection rules (`BRULE-053`, `054`). | Rollback emits a new auditable forward revision rather than rewriting revision history. |
| **`LC-21`** | **Cluster Node, Backup & Chaos Drill** (`FEAT-095`, `096`, `141`) | `PREFLIGHT -> READY_SERVING <-> DEGRADED -> MAINTENANCE_DRAINING -> STOPPED_TOMBSTONED / STALE_LOST` | Stopped DP nodes retain `STOPPED_TOMBSTONED` rows (`FND-014`) so split clusters with `0` active DP nodes report `CRITICAL` rather than `Ready/OK`. | Valkey local-fallback transitions cluster health to `DEGRADED` with explicit banner (`PG-007`). |
| **`LC-22`** | **Fleet Spoke & Signed Directive** (`FEAT-149`..`153`) | `ENROLLED_HEALTHY <-> DRIFT_DETECTED / DELAYED_HEARTBEAT / OFFLINE_AIRGAPPED -> DIRECTIVE_PENDING_ACK -> DIRECTIVE_ACKED -> IDENTITY_REVOKED` | Directives verified locally by spoke against Hub Ed25519 key + monotonic replay counter (`DEC-CAND-19=A`, `BRULE-057`). | `IDENTITY_REVOKED` permanently fences spoke enrollment token without touching spoke's local Data-Plane serving or Vault secrets. |
