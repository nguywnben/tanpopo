# 10 — Observability, Notifications, Operational Resilience, GitOps, Backup/DR & Fleet Architecture

- **Document ID:** `TEEP-03-DOC-10`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture` *(based on accepted `TEEP-02C` head `d29ddd4da579e5a43b91ead012811b692eff60c7`)*
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** *(All target `ADR-CAND-*` records have status **`PROPOSED`**; `QA-005` remains incomplete; `FND-*`, `DEF-*`, `PG-*`, and `RR-*` remain open; `GATE-REL-07` remains **`BLOCKED`**).*
- **Governed Domains & Features (`SCEN-E`):** `DOM-08` (`FEAT-047..053`), `DOM-16` (`FEAT-095..099`), `DOM-19` (`FEAT-112..118`), `DOM-20` (`FEAT-119`), `DOM-23` (`FEAT-134, 138`), `DOM-24` (`FEAT-139..142`), `DOM-25` (`FEAT-143..148`), `DOM-26` (`FEAT-149..153`)
- **Cross-References:** [`00-ARCHITECTURE-INDEX.md`](./00-ARCHITECTURE-INDEX.md) · [`02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md) · [`05-SECURITY-PRIVACY-IAM-CRYPTO-AND-CONTAINMENT-ARCHITECTURE.md`](./05-SECURITY-PRIVACY-IAM-CRYPTO-AND-CONTAINMENT-ARCHITECTURE.md) · [`09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md`](./09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md) · [`11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md`](./11-API-CLI-GITOPS-UI-LOCALIZATION-AND-ACCESSIBILITY-CONTRACTS.md) · [`12-ADR-REGISTER/00-ADR-INDEX.md`](./12-ADR-REGISTER/00-ADR-INDEX.md) (`ADR-CAND-04`, `ADR-CAND-12`, `ADR-CAND-16`, `ADR-CAND-21`, `ADR-CAND-22`, `ADR-CAND-24`, `ADR-CAND-26B`, `ADR-CAND-27` — **`PROPOSED`**) · [`13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md) (`SPIKE-T03-02`, `SPIKE-T03-06`)

---

## 1. Metadata-Only Observability & `RFC 9180 HPKE` Flight Recorder (`DOM-08, 23`, `BRULE-025`, `DEC-CAND-13=A`)

1. **Decoupled OpenTelemetry `gen_ai.*` Outward Mapping (`FEAT-047..050`):**
   - Internal `request_traces_meta` stores canonical versioned metadata columns (`0` prompt, completion, tool-argument, or secret bytes by default per `BRULE-025`), while `internal/telemetry/otel` maps spans/histograms outward onto `open-telemetry/semantic-conventions-genai` (`gen_ai.provider.name`, `gen_ai.usage.cache_write.input_tokens`, `invoke_agent`, `execute_tool`, `NO_CONTENT` default) so upstream `development`-stability attribute renames never force breaking SQL migrations.
   - Exposes faceted trace search & streaming export (`/admin/v1/traces`, `/admin/v1/traces/export` `BR-048-03`), causal `causal_root_id` multi-plane waterfalls (`LLM + MCP + A2A`), socket-level `SSRFGuard` block counters/audit events (`targeting FND-016 / RR-022`), and first-class `--otlp-allowed-cidrs` / `--metrics-scrape-token` CLI flags (`targeting PG-008, PG-009`).
2. **Live SSE Trace Tailing, Wired `ttl.Cleaner` & Warehouse Sinks (`FEAT-051..053, 134`):**
   - **Live Trace Tail (`FEAT-053`):** `GET /admin/v1/traces/tail` fans out redacted metadata spans over Valkey Pub/Sub (`setting degraded_local_node_only: true when Valkey is unreachable so Console displays an explicit banner, targeting PG-007`).
   - **Wired Retention Cleaner (`FEAT-051`, `PUT /admin/v1/settings/retention`):** Schedules `ttl.NewCleaner` + `PartitionManager.DetachAndDropExpired` in `cmd/tanpopo/serve.go` (`targeting FND-004 #3` & `FND-006`), consulting active `5D` scoped `WORM` Legal Holds (`ADR-CAND-24` `PROPOSED`, `LC-12`) + `audit_partition_seals` so held records are preserved and dropped expired partitions never trigger false `ALT-AUDIT-TAMPER` alarms (`FND-002`).
   - **Async Warehouse Sinks (`FEAT-052`, `TELEMETRY_EXPORTER` `#7`):** Micro-batches trace/settlement metadata (`pseudonymizing principals via psu_* HMAC tokens`) to ClickHouse, S3 Parquet/Iceberg, or Snowflake completely off the inference hot path.
   - **Recipient-Key Failure Flight Recorder (`INN-08`, `FEAT-134`, `LC-13`, `SPIKE-T03-06`):** Wires opt-in debug capture (`targeting FND-004 #4`) using Go 1.26 stdlib `RFC 9180` `crypto/hpke` (`DHKEM(P-256, HKDF-SHA256)` & hybrid PQ `ML-KEM-768+P-256` + `AES-256-GCM`), which **passes `GOFIPS140=v1.0.0` (`GODEBUG=fips140=on`, CMVP `#5247` `[VENDOR_CLAIM]` production mode)** and **fails `GODEBUG=fips140=only`** (`because RFC 9180 XORs sequence counters into GCM IVs`); strict `fips140=only` test/audit profiles therefore fall back to **`ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce`** (`matching DOC-05`, verified in `SPIKE-T03-06` `[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`). Seals post-`BlindHostCredentialBroker`-scrubbed capsules in RAM to an offline Project Triage Public Key (`default TTL 24h, ceiling <= 72h`) and explicitly documents that stored capsules protect against DB/DBA/KEK compromise at rest, **never** against active host-RAM compromise (`DEC-CAND-13=A`).

---

## 2. Deduplicated Transactional Notification Outbox (`DOM-19`, `ARCH-016`, `FEAT-112..118`, `BRULE-048`)

```mermaid
flowchart LR
    DomainTx["Domain Mutation TX (Single Deduplicated Insert — Fixes FND-009)"]
    Outbox[("webhook_event_outbox + notifications_inbox (Partial Index WHERE dispatched_at_ms IS NULL)")]
    Gate["Storm Deduplicator (correlation_key + occurrence_count), Routing Rules (FEAT-118) & Privacy Redactor"]
    Quiet{"Severity == CRITICAL?"}
    Hold["Quiet-Hours & Scheduled Digest Buffer"]
    Fan["SSRFGuard + BlindBroker Channel Dispatchers"]
    Sinks["In-App Center (notifications_inbox) | SMTP | Telegram | Slack/Teams/PD (+ SM-06 HITL Callback) | SIEM | Webhook"]
    DLQ["DEAD_LETTERED Inspection & 1-Click/CLI Replay (LC-19)"]

    DomainTx --> Outbox --> Gate --> Quiet
    Quiet -- "Yes (Bypass Quiet Hours)" --> Fan
    Quiet -- "No (Routine/Warning)" --> Hold --> Fan
    Fan --> Sinks
    Fan -- "Max Retries Exhausted" --> DLQ
    DLQ -. "Operator Replay" .-> Fan
```

- **Targeted Remediation of `FND-009`:** Eliminates the duplicate double-call in `cmd/tanpopo/serve.go:1046` (`which wrote 6x2 webhook_event_outbox rows in historical QA-005` `[SOURCE_VERIFIED]`) via unique `(org_id, domain_event_id, subscription_id)` constraint across `webhook_event_outbox` and `notifications_inbox`, adds the missing PostgreSQL partial pending index (`WHERE dispatched_at_ms IS NULL`), fixes `ORG_OWNER` `403` RBAC on webhook endpoints, and verifies ChatOps `SM-06` `HITL` interactive callbacks via `HMAC-SHA256` + replay nonce + parameter-bound digest (`BRULE-038`).

---

## 3. Operational Intelligence, Non-Blocking Containment & Chaos Studio (`DOM-16, 24`)

| Capability | Architectural Design (`[DESIGN_PROPOSAL]`) | Mandatory Safety & Epistemic Invariants |
|---|---|---|
| **Metadata-Only `What-If` Replay (`INN-01`, `FEAT-139, 148`)** | Streams `request_traces_meta` + `usage_settlements` vectors through a candidate `ConfigSnapshot` using the exact Data-Plane `Resolver.Resolve` and `Uint128Pico` `pricing.Calculate` functions (`target >= 50,000 traces/s` `[HYPOTHESIS]`). | **`BRULE-052` Epistemic Separation:** Reports separate **Deterministic Metadata Outcomes** (residency/ABAC/capability blocks, exact token-count repricing) from **Payload-Dependent Uncertainty Bounds** (unseen prompt-regex/neural guardrails, semantic cache shifts, model-swap verbosity variance), offering 1-click handoff to `FEAT-092` Shadow Canary. |
| **8-Layer Blast-Radius Graph vs Containment (`INN-03`, `FEAT-058, 140`)** | Traverses `Extension -> Adapter -> Secret/DEK -> Connection/MCP -> Deployment/Pin -> Route -> Policy/VKey/WIF -> Active Streams & 24h Volume` to surface `Degraded-Redundant` vs **`Hard SPOF`** cut-sets inside routine edit/delete modals. | **`BRULE-051` + `FND-008` Non-Blocking Override:** Emergency kill-switches, credential revocations, and global quarantines execute in **one atomic TX** (`canonical lock order`) + **direct Valkey Pub/Sub broadcast** (`p99 < 5.0 s` `[HYPOTHESIS]`, `NFR-003`) — **never** waiting on graph traversal. |
| **Hermetic Loopback Chaos Studio (`INN-05`, `FEAT-141`)** | Spins up in-process `fakellm`/`fakemcp` fault injectors (`429`, `503`, `FMEA-01` mid-SSE stall, Valkey latency, Wasm OOM trap, MCP rug-pull) bound strictly to isolated `drill_*` ledger/audit partitions, exporting `JCS + Ed25519` drill receipts (`EU DORA` `[REGULATORY_ASSUMPTION]`). | **`BRULE-059`:** Hard router guard blocks synthetic fault injection from ever targeting unflagged live external provider endpoints (`0` external egress, `USD 0` vendor spend). |
| **Forensic Incident Dossiers (`FEAT-142`, `LC-22`)** | Correlates `audit_events`, kill-switches, `FaultGuard` trips, budget anomalies, and trace metadata into a signed `dossier.jcs.json` export. | **`BRULE-035`:** Stamps explicit **`PARTIAL_COLD_BOUNDARY`** notices whenever the requested forensic window predates online SQL retention. |
| **`Infrastructure Doctor` & Node Quorum (`INN-09`, `FEAT-095, 119`)** | Expands `internal/ops/doctor` to `30+` offline `15`-locale checks (`Docker loopback SSRF`, PG `NOBYPASSRLS`, `FND-001` `KEK` readiness, `--admin-listen` parity, unsigned `.tpkg` policy) and retains `STOPPED_TOMBSTONED` rows in `cluster_nodes` + `min_dataplane_nodes` quorum checks. | Targets `FND-014` (`0`-DP false-green), `FND-019` (`doctor.go:154` ghost env check), and `PG-007` (Valkey local-fallback degradation banner). |

---

## 4. Immutable Config Revisions, Secret-Free GitOps & Verified Backup/DR (`DOM-16, 25`)

### 4.1 Canonical `JCS` Revisions, Safe Forward Rollback & Database-Reconciling GitOps (`ADR-CAND-21` `PROPOSED`, `FEAT-143..146`)

1. **Secret-Free Immutable Revisions & Non-Resurrecting Rollback (`BRULE-053, 054`, `LC-20`):**
   - Every Control-Plane mutation deduplicates content-addressed canonical JSON into **`config_jcs_blobs`** (`blob_sha256, canonical_jcs_json`) and appends immutable lineage rows to **`config_entity_revisions`** (`entity_type, entity_id, revision_seq, blob_sha256, author_principal_id, foureyes_request_id`) and workspace checkpoints (**`config_workspace_revisions`**), stripping `100%` of secret material (`storing logical secret_slot names only`).
   - Rolling back to revision `R_k` creates a **new forward revision `R_{n+1}`** (`guarded by If-Match`) and enforces **four unconditional non-resurrection blocks (`BRULE-053`)**:
     1. **Shredded Secrets:** Missing/shredded Vault slots mark dependent connections `REQUIRES_REBIND` (`never restoring ciphertext`).
     2. **Revoked Credentials:** `REVOKED` `vk_tp_*`, `pat_tp_*`, `sak_tp_*`, `scim_tp_*`, or spoke certs remain permanently `REVOKED`.
     3. **Erased Scopes:** Crypto-shredded organizations (`FEAT-074`) and `GDPR` salt-shredded subjects (`FEAT-135`) cannot be undeleted.
     4. **Settled Ledgers & Audit Chains:** `usage_settlements`, `WORM` archives, and `audit_events` are never rewound.
2. **Real Database-Reconciling GitOps, Terraform & K8s Operator (`FEAT-144..146`):**
   - Replaces RC9's local file-copy stub (`internal/ops/gitops/reconciler.go` `[SOURCE_VERIFIED]`) with transactional Control-Plane/DB reconciliation (`tanpopo config export | diff | plan [--what-if 7d] | apply`), supporting explicit drift modes (`FAIL_ON_DRIFT`, `TARGETED_RECONCILE`, `PRUNE_MANAGED_ONLY`).
   - `terraform-provider-tanpopo` (`FEAT-145`, OpenAPI-generated state resources using `sak_tp_*` + `If-Match`) and `tanpopo-operator` (`FEAT-146`, K8s CRDs `TanpopoGateway`, `TanpopoRoute`, `TanpopoMCPServer`, `TanpopoPolicy` reconciling via Plane-4 Admin API) contain `0` raw secrets in Terraform state or etcd (`referencing K8s Secrets / Vault slots only`).

### 4.2 Dual-Engine Verified Backups, Tombstone Witness & `GOFIPS140` (`ADR-CAND-16` `PROPOSED`, `FEAT-096, 097`, `BRULE-055`)

```mermaid
sequenceDiagram
    participant Cron as "Backup / Drill Scheduler"
    participant Store as "SQLite (.tpop.enc) or PG16 PITR Archive"
    participant Drill as "Isolated Ephemeral Restore Sandbox"
    participant Witness as "Out-of-Band TombstoneWitnessPort + WitnessTipAnchorPort"
    participant Ready as "CheckServingReady() (/readyz)"

    Cron->>Store: "Create Encrypted Snapshot / Coordinate PG16 WAL Checkpoint (+ Witness Watermark)"
    Cron->>Drill: "Boot Non-Production Drill Instance (--restore-drill)"
    Drill->>Drill: "Verify KEK->OrgDEK->ProjectDEK Unwrap + AuditPartitionSeals + 128-Bit Ledger/Lease Conservation"
    Witness->>Drill: "Verify WitnessTipAnchor Freshness/Gap/Fork/Key-Lineage & Replay Tombstones (0 Override)"
    Drill->>Ready: "Open /readyz ONLY after All 5 Gates & Tombstone Replay = 100% Applied"
    Drill-->>Cron: "Emit Signed Restore-Drill Receipt (Observed RPO & Observed RTO)"
```

- **Hardened Post-Erasure & Anti-Rollback Non-Resurrection (`ADR-CAND-27` `PROPOSED`, `BRULE-033, 035, 055`):** Restoring a pre-erasure backup into an isolated drill or DR recovery instance verifies an **independent monotonic `WitnessTipAnchorPort`** (`blocking missing anchors, valid-but-stale prefix rollbacks, gaps, split forks, and un-cosigned key switches`) and replays all un-applied or crash-interrupted entries from `TombstoneWitnessPort` *before* `CheckServingReady()` transitions `/readyz` to `200 OK` (`0` break-glass override; `Mode A` local-only single-disk witness bounds `MODE_A_LOCAL_NON_BYZANTINE_WITNESS`, `Mode D` separate `WORM`/HSM fault-domain requirements, and `COND-PO-02` `KEK` rotation obligations are disclosed transparently).
- **Optional `FIPS 140-3` Pure-Go Build Profile (`FEAT-097`, `ADR-CAND-16` `PROPOSED`, `SPIKE-T03-06`):** Supports `CGO_ENABLED=0 GOFIPS140=v1.0.0` static builds using Go 1.26's native cryptographic module (`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]` in `SPIKE-T03-06`, with native macOS/Windows `GOFIPS140` execution marked `[UNVERIFIED]` until 3-OS CI: `GODEBUG=fips140=on` [CMVP `#5247` `[VENDOR_CLAIM]`] passes `AES-256-GCM`, `Ed25519` [`FIPS 186-5`], and stdlib `crypto/hpke` [`P-256` & `ML-KEM-768+P-256`], whereas strict `GODEBUG=fips140=only` requires `cipher.NewGCMWithRandomNonce` for AEAD and `ECDH(P-256) + HKDF-SHA256 + cipher.NewGCMWithRandomNonce` for debug capsules).

---

## 5. Update Center, `TANPOPO-SA-*` Advisories & Multi-Instance Fleet Governance (`DOM-23, 26`, `DEC-CAND-19=A, 20=A`, `ADR-CAND-26B` `PROPOSED`)

### 5.1 Offline-by-Default Updates & OSV-Compatible Advisories (`FEAT-149, 150`, `BRULE-056`, `NFR-012`)

- **Zero Unsolicited Boot Egress:** Network update/advisory polling is **OFF by default**. Operators may toggle **Zero-Telemetry Signed Static Feed Fetch** (`GET` static CDN JSON sending `0` instance IDs, `0` usage counts, `0` prompts) or import offline `advisories.jcs.json` bundles (`tanpopo ops advisories import`).
- **OSV-Compatible `TANPOPO-SA-*` Matching:** Evaluates Ed25519-signed advisories (with anti-freeze `expires_at` watermarks; surfacing `ADVISORY_FEED_STALE` when `age > max_advisory_staleness_days`) against Core SemVer, Model Pack revision, and `tanpopo.lock` `@sha256` digests. **Never** auto-replaces binaries or restarts nodes; auto-quarantines vulnerable `.tpkg` extensions **only** when `org_extension_policies.auto_quarantine_critical_sa = true`.

### 5.2 Strict Topology Separation & Pull/Courier Fleet Protocol (`FEAT-138, 151..153`, `ADR-CAND-26B` `PROPOSED`, `BRULE-057, 058`)

| Dimension | 1. Single Cluster (`Mode A/B/C`) | 2. Sovereign Regional Cells (`Mode E`, `DOM-23`, `FEAT-138`) | 3. Multi-Instance Fleet (`Mode F`, `DOM-26`, `FEAT-151..153`) |
|---|---|---|---|
| **DB & Vault `KEK` Boundary** | Shared single DB + shared `KEK` ring. | Shared Enterprise policy authority; **per-region isolated DB/Valkey/Staging + regional KMS `DEK`s**. | **100% independent DB and Vault `KEK`/`DEK` per spoke** (`Hub holds 0 spoke secrets`). |
| **Control & Data Sync** | In-cluster `ConfigSnapshot` + Valkey Pub/Sub. | Signed regional snapshot + conserved **Regional Budget Lease** (`survives >= 4h WAN outage`, `NFR-008`). | **Spoke outbound mTLS/`Ed25519` pull** or offline signed **`.tpinventory` / `.tppromote` / `.tprevoke`** courier files. |
| **Compromise Blast Radius** | Cluster-wide. | Contained to single jurisdiction (`0` cross-region PII/prompt replication). | Hub compromise **cannot** decrypt spoke Vaults or bypass spoke monotonic policy/trust verification. |

**Fleet Spoke Enrollment, Courier Envelopes & Replay Watermarks (`ADR-CAND-26B` `PROPOSED`, `LC-22`):**
1. **Enrollment (`fleet_spokes`):** Spoke generates a local `Ed25519` keypair inside its own Vault and exchanges a one-time enrollment token (`or offline CSR`) with the Fleet Hub, registering `spoke_id` and public key in **`fleet_spokes`** without ever exporting private keys or admin tokens (`revocable via IDENTITY_REVOKED`).
2. **Three Signed JCS Envelope Types:**
   - **`.tpinventory`** *(Spoke -> Hub)*: Signed health, Core/Model-Pack version, `tanpopo.lock` Merkle digest, active `config_workspace_revisions` digest, and directive acknowledgment receipts (`0` secrets, `0` prompts).
   - **`.tppromote`** *(Hub -> Spoke)*: Staged `dev -> staging -> prod` promotion bundle containing secret-free declarative config deltas + `@sha256`-locked `.tpkg` references, validated locally by the spoke's `What-If` / `Delta-P` / `Four-Eyes` policy before apply.
   - **`.tprevoke`** *(Hub -> Spoke)*: High-priority signed emergency directive (`extension quarantine`, `TANPOPO-SA-*` block, `spoke identity revocation`).
3. **Monotonic Anti-Replay & Honest State Visibility (`BRULE-057`):** Each spoke persists `last_applied_hub_epoch` and `last_applied_directive_seq`, deterministically rejecting replayed, out-of-order, or expired envelopes (`409 replay_watermark_rejected`). The Fleet Console tracks `DIRECTIVE_PENDING_ACK -> DIRECTIVE_ACKED` per `fleet_spokes` row and prominently badges `OFFLINE_AIRGAPPED`, `DELAYED_HEARTBEAT`, and `UNACKNOWLEDGED` spokes without falsely claiming synchronous global enforcement.
