# 21 — Authoritative Handoff Brief to `TEEP-03` (System Architecture & ADR Evaluation)

- **Document ID:** `TEEP-02C-DOC-21`
- **From:** `TEEP-02B` Scope Lock & `TEEP-02C` Comprehensive Business Analysis (`planning/teep-02b-02c-product-requirements`)
- **To:** `TEEP-03` — System Architecture, Technical Prototyping & ADR Selection *(Awaiting Explicit Founder & Coordinator Approval at the `TEEP-02C` Review Gate)*
- **Gate Status:** **`STOPPED AT TEEP-02C BUSINESS ANALYSIS REVIEW GATE`** (`TEEP-03`, `TP-IMP-*` planning, production code/schema edits, and `GATE-REL-07` remain **`LOCKED / BLOCKED`**).

---

## 1. What `TEEP-03` Receives Upon Founder & Coordinator Approval of `TEEP-02C`

1. **Immutable `SCEN-E` Product Baseline ([`../02b-scope-lock/02-AUTHORITATIVE-PRODUCT-SCOPE.md`](../02b-scope-lock/02-AUTHORITATIVE-PRODUCT-SCOPE.md) — Accepted by Coordinator):**
   - `153 / 153` approved `v1.0.0` product features (`FEAT-001`..`FEAT-153`) across all `26` domains (`G1: 28`, `G2: 23`, `G3: 33`, `G4: 24`, `G5: 25`, `G6: 20`), superseding historical `TEEP-02A` scenarios (`SCEN-A: 150`, `SCEN-B: 112`, `SCEN-C: 72`, `SCEN-D: 103` per `REC-02B-05`) and sequenced across internal dependency waves `M1`..`M6` with zero post-GA deferrals.
   - `13 / 13` locked strategic product decisions (`DEC-CAND-01=A`, `02=SCEN-E`, `03=A`, `05=A`, `06=A`, `07=B`, `10=A`, `13=A`, `14=A`, `17=A`, `18=A`, `19=A`, `20=A`) and `6 / 6` catalog reconciliations (`REC-02B-01`..`06`, including **`12` backend/declarative extension categories + `ui_contributions` capability surface** per `REC-02B-04`).
2. **Complete, Epistemically Classified Business Requirements & Invariant Contracts (`docs/teep/02-product/02c-business-analysis/`):**
   - `419` decomposed `BR-*` requirements (`100%` classified across the `6` normative/epistemic classes in [`22-REMEDIATION-AND-REQUIREMENT-CLASSIFICATION-LEDGER.md`](./22-REMEDIATION-AND-REQUIREMENT-CLASSIFICATION-LEDGER.md)), `60` `BRULE-*` invariants (`05`), `24` `BWF-*` workflows (`06`), `36` `UJ-*` journeys (`07`), `22` `LC-*` state models (`08`), and `480` positive + negative `AC-*` acceptance criteria (`15`) — `100%` bi-directionally traced in `data/requirements-traceability-matrix.{json,csv}`.
   - Hard security, privacy, and financial contracts locked: **`0` prohibited payload bytes crossing unauthorized trust boundaries** (`upload-then-delete prohibited`, `BRULE-026`), **full incurred-usage settlement & zero failure-only escrow release** (`usage-derived gateway period sealing FEAT-042 separated from vendor invoice reconciliation FEAT-043`, `BRULE-017/018`), **capability-gated realtime admission** (`handshake TTL != session end`, `BRULE-008`), and **scoped `5`-dimension `WORM` legal holds** (`no blanket tenant-wide erasure denial, orthogonal SUSPEND, 0 break-glass resurrection`, `BRULE-033/055`).
3. **Preserved Assurance & Debt Obligations ([`17-FOUNDATIONAL-RISK-AND-ASSURANCE-TRACEABILITY.md`](./17-FOUNDATIONAL-RISK-AND-ASSURANCE-TRACEABILITY.md)):**
   - Every historical finding (`DEF-001`..`086`, `PG-001`..`014`, `RR-001`..`029`, `FND-001`..`020`, `ARCH-OBS-01`, `COND-PO-01`..`05` including `COND-PO-05` *Stop-and-CR on Disproof*) mapped to required architectural and verification closures, led by non-destructive ephemeral PG16 reproduction of `FND-001` (`org_encryption_keys` under `FORCE RLS`).

---

## 2. Mandatory Architecture Evaluation Agenda for `TEEP-03` (Once Authorized)

1. **Resolve All `13` Registered Technical Architecture Decisions ([`18-OPEN-QUESTIONS-AND-ARCHITECTURE-EVALUATION-BRIEF.md`](./18-OPEN-QUESTIONS-AND-ARCHITECTURE-EVALUATION-BRIEF.md) & [`data/strategic-and-technical-decisions.json`](./data/strategic-and-technical-decisions.json)):**
   - **Original `9` Preserved Technical Decisions (`TEEP-02A`/`02B`):**
     - `DEC-CAND-04` — Canonical `.tpkg` Package Signature Target & Cross-OS Reproducibility (`RR-001`: `FEAT-009, 010, 018, 100, 103, 106, 108, 110, 111, 119, 147`; `ARCH-015, FND-003`)
     - `DEC-CAND-08` — High-Precision Monetary Representation, Multi-Unit Rate Cards & Sub-Micro Rounding (`FEAT-017, 018, 020, 037, 040, 125, 127, 128, 129, 132, 139`)
     - `DEC-CAND-09` — Policy-as-Code (`ABAC`) & Conditional Routing Expression Engine (`FEAT-027, 063, 139, 153`)
     - `DEC-CAND-11` — Polyglot Extension SDK Guest Runtime & ABI Architecture (`Go`, `Rust`, `TypeScript`: `FEAT-028, 045, 102, 133` + `FEAT-100, 103`; `ARCH-014`)
     - `DEC-CAND-12` — PostgreSQL `FORCE RLS` & Instance-Operator Identity Architecture (`ARCH-OBS-01` & `FND-001`: `FEAT-060, 074, 095` + `FEAT-059, 070`; `ARCH-011, FND-001, 002, 007`)
     - `DEC-CAND-15` — Astryx Neutral Console Layout, Token & Declarative UI Rendering Architecture (`FEAT-104, 112, 120, 121, 122, 124, 140, 143`; `FND-019, NFR-013..015`)
     - `DEC-CAND-16` — PostgreSQL Backup/Restore Envelope Verification & Optional `FIPS 140-3` Crypto Build Profile (`FEAT-059, 096, 097`)
     - `DEC-CAND-21` — Immutable Configuration Revision History, Semantic Diff & Rollback Storage Schema (`FEAT-015, 021, 120, 143, 144`)
     - `DEC-CAND-22` — Distributed Hot-Path Budget Admission & Lease Reconciliation Algorithm (`FEAT-037, 087, 138` + `FEAT-125, 127` escrows; `ARCH-002, NFR-001, NFR-006`)
   - **Newly Registered `4` `SCEN-E` Technical Decisions (`TEEP-02C`):**
     - `DEC-CAND-23` — Bidirectional Realtime Proxy Transport, Capability-Based Direct-Broker Admission & Rolling-Drain Architecture (`FEAT-036, 127`; `RR-020, NFR-001, NFR-010`)
     - `DEC-CAND-24` — Scoped `WORM` Legal-Hold Storage Adapter & Dual-Custody Cryptographic Hold-Token Design (`FEAT-051, 070, 074, 135, 137`; `ARCH-010, NFR-007`)
     - `DEC-CAND-25` — In-Boundary Tenant-Encrypted Staging & Streaming Inspection Abstraction for `/v1/files`, Batch & Multimodal Assets (`FEAT-125, 126, 128, 129`; `ARCH-017, NFR-001, NFR-017`)
     - `DEC-CAND-26` — Preserved ID decomposed into two orthogonal `TEEP-03` ADRs: **`ADR-CAND-26A`** (Official LF `A2A` Protocol Version Revalidation, Wire Bindings & Reversible RC9 Data Migration: `FEAT-083, 085`) and **`ADR-CAND-26B`** (Multi-Instance Fleet Spoke Enrollment, Signed Courier Envelopes & Replay Watermarks: `FEAT-138, 151, 152, 153`; `NFR-012`)
2. **Validate Candidate Enablers (`ARCH-001 .. ARCH-018`) & Core-vs-Extension Contracts:**
   - Produce formal ADRs, `SQLite <-> PostgreSQL 16` target schemas, OpenAPI 3.1 / Host-Extension ABI / Declarative Astryx UI schemas, and empirical spike benchmarks without dropping or diluting any of the `153` locked features or weakening [`CONSTRAINTS.md`](../../../../CONSTRAINTS.md).
