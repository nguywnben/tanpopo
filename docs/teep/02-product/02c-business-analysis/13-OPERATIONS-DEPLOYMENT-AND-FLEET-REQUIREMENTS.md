# 13 — Infrastructure Operations, Resilience, GitOps & Multi-Instance Fleet Requirements

- **Document ID:** `TEEP-02C-DOC-13`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governed Features:** `FEAT-036`, `FEAT-095`..`FEAT-099`, `FEAT-119`, `FEAT-138`..`FEAT-153`
- **Approved Strategic Decisions Embedded:** `DEC-CAND-01 = OPTION A` (`Apache-2.0` Fleet & Multi-Region), `DEC-CAND-14 = OPTION A` (Optional `--admin-listen`), `DEC-CAND-19 = OPTION A` (Pull/courier Fleet governance without Hub possession of spoke root secrets), `DEC-CAND-20 = OPTION A` (Offline-by-default Update Center & Security Advisories with zero-telemetry opt-in)
- **Deferred `TEEP-03` Technical Decisions:** `DEC-CAND-04` (Release/provider archive signing target), `DEC-CAND-12` (`FORCE RLS` maintenance role checks), `DEC-CAND-16` (PG backup verification & `FIPS 140-3` build profile), `DEC-CAND-21` (Config revision storage schema), `DEC-CAND-22` (Regional cell budget leases), `DEC-CAND-23` (Rolling-drain grace windows), `DEC-CAND-24` (Scoped `WORM` hold preservation), `DEC-CAND-26` (`ADR-CAND-26B` Fleet spoke enrollment, courier & replay-watermark specification)

---

## 1. Explicit Architectural & Operational Topology Distinction (`BRULE-058`)

Coordinator Review Session `G6` mandated clear, non-overlapping operational semantics across Tanpopo's three multi-node constructs:

| Construct | Shared Trust & State Boundary | Primary Use Case | Failure & Partition Behavior | Governed Features |
|---|---|---|---|---|
| **1. Single Cluster (`Mode A` / `B` / `C`)** | One logical database (`SQLite` in `Mode A`; `PostgreSQL 16` + `Valkey` in `Mode B`/`C`) and one shared Vault `KEK` ring across unified (`--role all`) or split (`--role control-plane` + `--role data-plane`) processes. | Horizontal high-availability scaling within a single VPC/region and optional `--admin-listen` management port isolation (`DEC-CAND-14=A`). | Stopped/lost DP nodes transition to `STOPPED_TOMBSTONED` / `STALE_LOST` (`targeting FND-014`); `0` active DP nodes or Valkey fallback raises explicit `DEGRADED`/`CRITICAL` status (targeting `PG-007` remediation). | `FEAT-036`, `095`..`099` |
| **2. Sovereign Regional Cells (`DOM-23`)** | Enterprise-wide policy/identity authority paired with **jurisdiction-pinned regional Data-Plane cells**, regional DB/Valkey caches, and pre-allocated regional budget envelopes. | Strict data-sovereignty isolation (`EU`, `US`, `CH`, `SG`, `JP`) and regional survivability across trans-continental WAN outages. | During a `4h` Control-Plane WAN partition (`NFR-008`), regional cells continue serving regional traffic against cached signed snapshots and regional budget leases (`DEC-CAND-22`) with `0` cross-region payload egress. | `FEAT-138` |
| **3. Independently Managed Fleet Instances (`DOM-26`)** | Completely **separate, autonomous Tanpopo installations** (`dev`, `staging`, `prod-eu`, `prod-us`, air-gapped factory/defense enclaves), each owning its **own isolated database and Vault KEKs/DEKs**. | Environment promotion (`dev -> staging -> prod`), cross-environment drift detection, advisory rollup, and coordinated emergency quarantine without shared DB coupling. | Governed via **pull-based heartbeats / `.tppromote` couriers and Ed25519-signed directives (`DEC-CAND-19=A`, `ADR-CAND-26B`)**; Hub outage never interrupts spoke Data-Plane serving, and Hub compromise never exposes spoke Vault secrets. | `FEAT-151`, `152`, `153` |

---

## 2. Deployment Preflight, Maintenance Drain, Verified Backups & Restore Drills (`BRULE-055`)

1. **Preflight, Listener Isolation & Maintenance Mode (`FEAT-036`, `095`, `097`..`099`):**
   - `tanpopo preflight` / `tanpopo doctor` validates DB connectivity, `N-1` migration compatibility (`ARCH-012`), `NOBYPASSRLS` role flags on PostgreSQL, KMS unwrap reachability, clock skew, TLS/port bindings (`--admin-listen` vs Data-Plane port), and disk/memory headroom before binary startup or Helm/Operator rollout.
   - Operators can place individual nodes or an instance into **Maintenance / Drain Mode**: `/readyz` fences new load-balancer traffic immediately while in-flight SSE, WebSocket, and MCP streams drain up to a bounded grace deadline (`RR-020`, `NFR-010`, `DEC-CAND-23`).
2. **Backup Scheduling, Retention, Verification & Isolated Restore Drills (`FEAT-096`, `BRULE-055`):**
   - Supports scheduled encrypted SQLite snapshots and coordinated PostgreSQL `PITR` + Vault envelope verification (`DEC-CAND-16`), configurable retention/pruning policies respecting scoped `LC-12` Legal Holds (`BRULE-033`), cryptographic integrity verification (`KEK`->`DEK` unwrap check, `JCS` audit chain + `AuditPartitionSeal` check, ledger checksum), and **non-destructive isolated restore drills** that verify backups exclusively against isolated non-production targets and record signed `RPO`/`RTO` drill evidence without touching production state.
   - Restored instances must unconditionally enforce the **Revocation & Erasure Tombstone Registry** before `CheckServingReady()` opens Data-Plane serving so pre-shred backups — and local break-glass CLI workflows — can **never** resurrect erased tenants, erased subjects, or revoked credentials (`0` override permitted, `BRULE-033`, `BRULE-055`).

---

## 3. Pre-Flight Simulation, Blast-Radius Previews, Emergency Containment & Chaos Studio

1. **Metadata-Only What-If Engine With Explicit Uncertainty (`FEAT-139`, `148`, `BRULE-052`):**
   - Replays historical `request_traces_meta` rows through candidate routing, policy, model-swap, and rate-card changes using the exact Data-Plane `Resolver`/`Policy`/`Pricer` logic (`DEF-028` parity).
   - **Mandatory Epistemic Honesty:** Simulation reports clearly separate **deterministic metadata outcomes** (residency/model/ABAC allow-vs-deny, historical token-count re-pricing) from **bounded uncertainty / non-simulatable dimensions** (regex/neural guardrail triggers requiring unseen prompt text, semantic cache hit shifts, and model-swap output verbosity changes).
2. **Contextual Blast-Radius Previews vs Non-Blocking Emergency Containment (`FEAT-058`, `140`, `BRULE-051`):**
   - Routine destructive/mutating dialogs (retiring a model, disabling a connection, rotating a secret, deleting a route) display an inline 8-layer cut-set preview warning if `>= 1` active routes/keys would lose their last healthy target (`SPOF`).
   - **Emergency Override Invariant (`BRULE-051`):** Security kill-switches, emergency credential revocations, and malicious-extension quarantines execute **immediately in one atomic transaction + Valkey broadcast (`FND-008`)** and **never** wait for dependency-graph computation or confirmation previews.
3. **Hermetic Loopback Chaos Studio & Forensic Timelines (`FEAT-141`, `142`, `BRULE-059`):**
   - Runs scripted fault drills (upstream `429`/`503`, mid-SSE stall, Valkey latency, Wasm OOM/timeout trap, MCP schema drift) strictly against hermetic loopback fixtures or drill-scoped routes (`0` synthetic faults injected into unflagged external customer traffic), producing reproducible resilience scorecards and exportable JCS-signed security/incident timelines.

---

## 4. Safe Configuration Rollback, Secret-Free GitOps & Solution Packs (`BRULE-053`, `BRULE-054`)

1. **Non-Resurrecting Revision Rollback (`FEAT-143`, `BRULE-053`):**
   - Every configuration mutation records a secret-free immutable revision snapshot with author, timestamp, Four-Eyes approval ref, and semantic field diff.
   - Rolling back creates a **new forward revision** (`If-Match` protected) and enforces four hard safety blocks:
     1. **Destroyed Secrets:** Deleted/shredded Vault secret slots are never resurrected; dependent connections enter `REQUIRES_REBIND` until fresh credentials are supplied.
     2. **Revoked Credentials:** Compromised/revoked `vk_tp_*`, `pat_tp_*`, `sak_tp_*`, or Fleet spoke certificates remain permanently `REVOKED`.
     3. **Erased Tenants / Subjects:** `GDPR` salt-shredded subjects and crypto-shredded organizations cannot be undeleted by config rollback.
     4. **Immutable Ledgers & Audit Logs:** Settled financial records (`usage_settlements`), `WORM` archives, and `audit_events` hash chains are never rewound or truncated.
2. **Secret-Free GitOps & Portable `SOLUTION_PACK`s (`FEAT-144`..`148`, `BRULE-054`):**
   - `tanpopo config export | diff | plan | apply`, `terraform-provider-tanpopo`, and `tanpopo-operator` emit zero secret values, detect out-of-band Console drift with explicit conflict-resolution strategies (`FAIL_ON_DRIFT`, `TARGETED_RECONCILE`, `PRUNE_MANAGED_ONLY`), and support dry-run What-If gates in CI/CD PRs.
   - Signed `SOLUTION_PACK`s declare typed input variables (regions, budget caps, secret-slot bindings), pinned `@sha256` `.tpkg` dependencies, versioned upgrade diffs, and clean uninstallation rules.

---

## 5. Update Center, Security Advisories & Pull/Courier Fleet Governance (`DEC-CAND-19=A`, `DEC-CAND-20=A`)

1. **Offline-by-Default Updates & `TANPOPO-SA-*` Advisories (`FEAT-149`, `150`, `BRULE-056`):**
   - Default boot makes **zero** outbound update/advisory requests (`NFR-012`). Onboarding `/setup` and Operations settings offer a prominent opt-in toggle to fetch signed static release/advisory feeds with **zero telemetry, zero instance IDs, and zero prompt/usage disclosure**, alongside offline manifest file upload (`tanpopo ops advisories import`).
   - Matches advisories against Core version, Model Intelligence Pack version, and installed `tanpopo.lock` extension digests; **never** auto-replaces binaries or restarts nodes; auto-quarantines vulnerable `.tpkg` extensions **only** when explicitly configured by admin trust policy.
2. **Pull/Courier Fleet Management (`FEAT-151`..`153`, `BRULE-057`, `LC-22`):**
   - Spoke enrollment uses dedicated mTLS / Ed25519 spoke identities that can be rotated or revoked independently (`IDENTITY_REVOKED`).
   - Spokes push signed health/version/drift digests (or operators transfer signed `.tppromote` / heartbeat bundles across air-gaps) and verify Ed25519-signed Hub promotion packages and scoped emergency directives locally against monotonic replay watermarks.
   - Every directive tracks per-spoke `DIRECTIVE_PENDING_ACK -> DIRECTIVE_ACKED` state and surfaces `OFFLINE_AIRGAPPED`, `DELAYED_HEARTBEAT`, and `UNACKNOWLEDGED` spokes prominently in the Fleet Console without ever granting the Fleet Hub read/write access to spoke Vault KEKs/DEKs.
