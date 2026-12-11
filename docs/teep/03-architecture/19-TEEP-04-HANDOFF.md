# 19 — Downstream Specification Handoff to `TEEP-04` & Phase Boundary with `TEEP-05` (`GATED`)

- **Document ID:** `TEEP-03-DOC-19`
- **From:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs (`develop`, ratified via `DEC-100`)
- **To:** **`TEEP-04` — Detailed Specification Engineering & Formal Contract Lock** ([`../04-specifications/00-SPECIFICATION-INDEX.md`](../04-specifications/00-SPECIFICATION-INDEX.md) — *Authorized via `DEC-100` on `2026-12-01`*)
- **Subsequent Phase (`TEEP-05`):** **`TEEP-05` — Implementation Wave Planning & `TP-IMP-*` Work-Unit Decomposition** *(Strictly Downstream of `TEEP-04` Specification Review Gate)*
- **Current Authorization State:** **`TEEP-03 GATE APPROVED VIA DEC-100; EXECUTION STOPPED AT TEEP-04 — SPECIFICATION REVIEW GATE`**. Neither `TEEP-05` `TP-IMP-*` unit decomposition nor production code/DDL/contract modification is authorized until written `TEEP-04` gate sign-off is issued.

---

## 1. Authoritative Artifacts Delivered to `TEEP-04` Upon `TEEP-03` Gate Approval (`DEC-100`)

1. **End-to-End Target System Architecture (`DOC-01` .. `DOC-11`):**
   - Monotonic `8`-tier Go package DAG (`DOC-03`), `6` deployment topologies (`Mode A..F` preserving `BRULE-058`, `DOC-02`), dual-engine `SQLite WAL STRICT <-> PostgreSQL 16 5-Role FORCE RLS` logical schema & `N-1` expand-and-contract migration blueprint (`DOC-04`), security/IAM/crypto/privacy/witness architecture (`DOC-05`), `Uint128Pico` / `SubPicoAccumulator` FinOps & evidence-gated lease conservation kernel (`DOC-06`), multi-dialect/realtime/staged-media gateway (`DOC-07`), dual-stack MCP `2026-07-28` + LF `A2A v1.0.0` + native prompts/evals/RAG (`DOC-08`), `12`-category polyglot extension host + JCS Merkle `.tpkg` + Marketplace (`DOC-09`), observability/notifications/GitOps/backup/Fleet architecture (`DOC-10`), and OpenAPI 3.1 / CLI / First-Party `Tanpopo Design System` (`TDS`, `<= 250 KB` gzip, `15` offline locales, `WCAG 2.2 AA`, `tanpopo.ui.v1`) surface contracts (`DOC-11`).
2. **Fifteen Evidence-Backed Ratified ADRs (`12-ADR-REGISTER/ADR-CAND-04 .. 27`, `ACCEPTED_AT_TEEP_03_GATE`):**
   - Ratified by the Founder at the `TEEP-03` Gate (`DEC-100`, `2026-12-01`) alongside `SPEC-RECON-01..05`, governing `TEEP-04` formal specifications ([`../04-specifications/01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](../04-specifications/01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md)).
3. **Reproducible Empirical Spikes & Explicit Evidence Boundaries (`13-TECHNICAL-SPIKE-EVIDENCE/`):**
   - Live `PostgreSQL 16.15` `FND-001` reproduction, `7/7` `SECURITY DEFINER` negative escalation blocks, & `10,000`-org `EXPLAIN (ANALYZE, BUFFERS)` benchmarks; Linux-simulated `.tpkg` JCS Merkle parity; independent Python (`Fraction`/`Decimal`) + `SQLite STRICT` + `PG16 NUMERIC(38,0)` `Uint128Pico` oracle + `6`-step multi-fault lease conservation; `Rust` + `Go 1.26` `wazero` `16 MiB` benchmarks; `CGO_ENABLED=0 GOFIPS140=v1.0.0` subprocess matrix + `6`-vector hardened witness anti-rollback/fork/rotation/crash replay; dated `2026-11-28` MCP `2026-07-28` / LF `A2A v1.0.0` / provider capability matrices; and explicit `[UNVERIFIED]` validation boundaries (`REPRODUCIBILITY-AND-EVIDENCE-BOUNDARIES.md`).
4. **Validated Machine-Readable Architecture Registers (`data/*.{json,csv}`):**
   - `100%` programmatic traceability across `153` `FEAT`s, `419` `BR`s, `60` `BRULE`s, `480` `AC`s, `18` `ARCH`s, `18` `NFR`s, `20` `FND`s, `12` `INN`s, and `27` decision workstreams.

---

## 2. Strict Downstream Phase Boundaries (`TEEP-04` vs `TEEP-05`, `Finding 8`)

| Downstream Phase | Authorized Scope & Deliverables *(Once Gate-Approved)* | Explicitly Out-of-Scope for Phase |
|---|---|---|
| **`TEEP-04` — Detailed Specification Engineering** | Author exact machine-verifiable specifications across all `26` domains: (1) complete `SQLite STRICT` + `PostgreSQL 16` (`SCHEMA tanpopo`, `5`-role ACL) DDL & migration specifications; (2) full `openapi/admin-v1.yaml` & `openapi/dataplane-v1.yaml` `3.1` contracts; (3) additive `proto/tanpopo/extension/v1/runtime.proto` `v1.1` + `NormalizeMediaUsageAtHostBoundary` test vectors; (4) `tanpopo.ui.v1` JSON Schema + `TDS` semantic token/primitive/pattern interface contracts (`keeping visual identity & final font deferred to Google Stitch`); (5) formal state-machine tables, error codes, and `480` `AC-*` conformance vectors. | **`0` `TP-IMP-*` implementation units**, `0` production Go/React implementation, `0` premature locking of `TDS` visual palette/font, `0` release tags (`GATE-REL-07`). |
| **`TEEP-05` — Implementation Planning & Unit Decomposition** | Decompose locked `TEEP-04` specifications into dependency-ordered execution waves (`W0 -> W1..W5 -> W5B native TDS cutover -> W6 certification`) and atomic, TDD-verifiable **`TP-IMP-*` implementation units** (`sequencing Wave W0 foundational safety/RLS/fixed-point/witness/TDS-facade remediations ahead of feature expansion waves W1..W5`), complete with per-unit DoR/DoD, `[UNVERIFIED]` CI/chaos test harnesses, and Governance Amendments A (`W0`) & B (`W5B`). | `0` scope reduction from `SCEN-E` (`153/153` features), `0` weakening of `CONSTRAINTS.md`, `0` release tags (`GATE-REL-07`). |
