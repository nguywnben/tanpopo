# 19 — Downstream Contract & Planning Handoff to `TEEP-04` (`GATED`)

- **Document ID:** `TEEP-03-DOC-19`
- **From:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs (`planning/teep-03-architecture`)
- **To:** `TEEP-04` — Detailed Technical Specifications, Contract Lock & Phased Implementation Planning *(Strictly Gated Behind Explicit Founder & Coordinator Approval at `TEEP-03 — ARCHITECTURE REVIEW GATE`)*
- **Current Authorization State:** **`STOPPED AT TEEP-03 — ARCHITECTURE REVIEW GATE`**. Neither `TEEP-04` unit creation (`TP-IMP-*`) nor production code/DDL/contract modification is authorized until written gate sign-off is issued.

---

## 1. Authoritative Artifacts Delivered to `TEEP-04` Upon `TEEP-03` Gate Approval

1. **End-to-End Target System Architecture (`DOC-01` .. `DOC-11`):**
   - Monotonic `8`-tier Go package DAG (`DOC-03`), `6` deployment topologies (`Mode A..F` preserving `BRULE-058`, `DOC-02`), dual-engine `SQLite WAL <-> PostgreSQL 16 FORCE RLS` logical schema & `N-1` expand-and-contract migration blueprint (`DOC-04`), security/IAM/crypto/privacy architecture (`DOC-05`), `Uint128Pico` FinOps & conserved lease kernel (`DOC-06`), multi-dialect/realtime/staged-media gateway (`DOC-07`), dual-stack MCP `2026-07-28` + LF `A2A v1.0.0` + native prompts/evals/RAG (`DOC-08`), `12`-category polyglot extension host + JCS Merkle `.tpkg` + Marketplace (`DOC-09`), observability/notifications/GitOps/backup/Fleet architecture (`DOC-10`), and OpenAPI 3.1 / CLI / Astryx Neutral `<= 250 KB` gzip / `15`-locale / `WCAG 2.2 AA` surface contracts (`DOC-11`).
2. **Fifteen Evidence-Backed ADRs (`12-ADR-REGISTER/ADR-CAND-04 .. 27`):**
   - Upon Founder ratification, the `15` `PROPOSED` ADRs transition to accepted architectural contracts governing `TEEP-04` DDL migrations, `openapi/{admin-v1,dataplane-v1}.yaml`, `proto/tanpopo/extension/v1/runtime.proto`, `scripts/ci/check.go`, and `AGENTS.md` updates.
3. **Empirical Spike & Dated Protocol Baselines (`13-TECHNICAL-SPIKE-EVIDENCE/`):**
   - Live `PostgreSQL 16.15` `FND-001` reproduction & `10,000`-org `EXPLAIN (ANALYZE, BUFFERS)` benchmarks, `3`-OS canonical JCS Merkle `.tpkg` verification, `Uint128Pico` + `8`-pod `-race` lease conservation, `Rust` + `Go 1.26` `wazero` `16 MiB` benchmarks, `CGO_ENABLED=0 GOFIPS140=v1.0.0` primitive compatibility matrix, and dated `2026-11-28` MCP `2026-07-28` / LF `A2A v1.0.0` / provider capability matrices.
4. **Validated Machine-Readable Architecture Registers (`data/*.{json,csv}`):**
   - `100%` programmatic traceability across `153` `FEAT`s, `419` `BR`s, `60` `BRULE`s, `480` `AC`s, `18` `ARCH`s, `18` `NFR`s, `20` `FND`s, `12` `INN`s, and `27` decision workstreams.

---

## 2. Mandatory Scope & Guardrails for `TEEP-04` (Once Authorized)

1. **Wave `W0` First — Never Build Feature Waves Atop Unremediated Foundation Debt:**
   - `TEEP-04` must sequence Wave `W0` (`FND-001` PG `KEK` count + `vault_kek_registry`, `FND-002` `tanpopo_definer` + `SYSTEM` operator + incremental `ConfigSnapshot` + `audit_chain_heads` + `1+7+12` (`20`) PG indexes, `FND-003` unified JCS Merkle `.tpkg` packer, `FND-006/011/012/014/019` contract/CI parity gates, `Uint128Pico` `fixedpoint` kernel, pooled keep-alive `BlindBroker`, split SQLite WAL + micro-batcher, and `TombstoneWitnessPort`) ahead of feature expansion waves `W1..W5`.
2. **Contract-First Specification Before Implementation Units:**
   - Author exact SQLite + PostgreSQL 16 DDL migrations (with automated AST parity verification), OpenAPI 3.1 specs (`bidirectional spec == router`), additive `runtime.proto` `v1.1` (replacing `double audio_*_seconds` with integer `audio_*_millis`), Declarative Extension UI JSON Schema, and `scripts/ci/check.go` DAG updates (`registering new Tier 0/2/3/5/6 packages`) before decomposing thin, TDD-verifiable implementation units.
3. **Non-Negotiable Standing Constraints (`CONSTRAINTS.md` & `BRULE-060`):**
   - `0` weakening of `CONSTRAINTS.md`; `100%` `Apache-2.0` permissive dependency tree; `CGO_ENABLED=0` across Linux/macOS/Windows; `CheckServingReady()` and explicit `BlindHostCredentialBroker` `Config.PolicyResolver` preserved; `COND-PO-05` (*Stop-and-CR on Disproof*) active at every milestone gate; and **`GATE-REL-07` remains strictly human-gated**.
