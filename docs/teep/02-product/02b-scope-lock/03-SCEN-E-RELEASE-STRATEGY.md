# 03 — `SCEN-E` Authoritative Release Strategy & Internal Milestone Model

- **Document ID:** `TEEP-02B-DOC-03`
- **Approved Scenario:** **`SCEN-E — Complete Enterprise Flagship`** (`DEC-CAND-02 = SCEN-E`)
- **Supersession Rule:** `SCEN-E` supersedes `SCEN-A`, `SCEN-B`, `SCEN-C`, and `SCEN-D` as Tanpopo's sole authoritative release strategy. `SCEN-A`..`SCEN-D` remain preserved in [`../02a-feature-catalog/09-RELEASE-SCOPE-SCENARIOS.md`](../02a-feature-catalog/09-RELEASE-SCOPE-SCENARIOS.md) and [`data/authoritative-product-scope.json`](./data/authoritative-product-scope.json) strictly as historical decision alternatives.

---

## 1. Strategic Definition of `SCEN-E` vs Historical Scenarios `SCEN-A` .. `SCEN-D`

| Scenario | Governance Status | `v1.0.0` Feature Coverage | Key Distinction |
|---|---|---:|---|
| **`SCEN-E` (Authoritative)** | **`APPROVED & LOCKED`** | **`153 / 153` (`100%`)** | Ships all `P0`, `P1`, `P2`, and `P3` capabilities (`FEAT-001`..`FEAT-153`, explicitly including `FEAT-094`, `FEAT-133`, `FEAT-137`) as a complete, certified `v1.0.0` Enterprise AI Infrastructure Platform via internally gated milestones. |
| `SCEN-A` (Historical) | Superseded by `SCEN-E` | `150 / 153` | Deferred `FEAT-094`, `FEAT-133`, and `FEAT-137` to `v1.x Post-1.0`. |
| `SCEN-B` (Historical) | Superseded by `SCEN-E` | `112 / 153` | Deferred `38` `P2` and `3` `P3` capabilities to `v1.1` / `v1.2+`. |
| `SCEN-C` (Historical) | Superseded by `SCEN-E` | `72 / 153` | Deferred `40` `P1`, `38` `P2`, and `3` `P3` capabilities across `v1.1` / `v1.2+`. |
| `SCEN-D` (Historical) | Superseded by `SCEN-E` | `103 / 153` Core | Deferred `23` extension/tooling items to post-GA waves and `27` `P2`/`P3` items to `v1.1+`. |

---

## 2. Binding Redefinition of Priority Labels Under `SCEN-E`

Under `SCEN-E`, priority classifications **no longer authorize deferral beyond `v1.0.0` GA**. Instead, they govern **dependency sequencing, internal milestone order, and verification/assurance intensity**:

- **`P0-Foundational` (`42` features):** Core protocol, security, Vault/KMS, multi-tenant RLS, two-phase FinOps, Day-0 setup, and Console/CLI lifecycle parity foundations that upper layers depend upon directly; subject to maximum adversarial security, fuzzing, and dual-DB (`SQLite` + `PG16`) gate enforcement first.
- **`P1-Enterprise-Core` (`70` features):** Core enterprise IAM (`SCIM`, `ABAC`, `WIF`, `OrgUnits`), `FOCUS 1.1` chargeback, prefix affinity, multi-tier caching, MCP/A2A governance, `12`-category SDK + Declarative UI + Marketplace + private sources, notifications, What-If, Blast-Radius, config revisions, GitOps, Terraform, Solution Packs, and Update/Advisories — sequenced immediately atop stabilized `P0` contracts.
- **`P2-Differentiator` (`38` features):** Realtime voice/audio (`DEC-CAND-07=B`), multimodal media/OCR planes, semantic cache, hedging, signed FinOps invoices & cloud billing reconciliation, warehouse/SIEM sinks, prompt/eval suites, `HPKE` failure capsules, reversible PII tokenization, sovereign regional cells, Chaos Studio, K8s Operator, PR gates, and Multi-Instance Fleet — delivered in full prior to `v1.0.0` certification.
- **`P3-Expansion` (`3` features — `FEAT-094`, `FEAT-133`, `FEAT-137`):** Specialized capabilities (External CI/Red-Team Eval integration, caller-scoped RAG Context Enrichment Connectors, and Dual-Custody WORM Legal-Hold Archiver) sequenced in the final pre-GA milestone once their prerequisite Eval (`DOM-15`), `CONTEXT_TRANSFORMER` + `BlindHostCredentialBroker` (`DOM-17`/`DOM-09`), and Audit/Retention (`DOM-11`/`DOM-23`) foundations are verified — **required and certified for `v1.0.0` GA**.

---

## 3. Internally Phased, Dependency-Driven `v1.0.0` Milestone Architecture (`M1` .. `M6`)

Rather than executing `153` features as an unstructured monolith, `SCEN-E` mandates **six internally gated pre-GA engineering milestones** (final unit boundaries to be planned in `TEEP-04` after `TEEP-03` architecture selection):

| Internal Milestone | Primary Dependency Focus | Feature Count | Entry / Exit Gate Principle |
|---|---|---:|---|
| **`M1`** | **Foundational Trust, Core Gateway & Day-0 Parity** | `42` | Closes `FND-001`..`020` blockers, reproduces/fixes PG `org_encryption_keys` `FORCE RLS` count, stabilizes dual-DB + `ARCH-002`..`015`, and proves Day-0 `< 90s` `[HYPOTHESIS]` quickstart. |
| **`M2`** | **Universal Multimodal Ingress, Model Intel, Routing & Caching** | `18` | Proves zero-silent-downgrade multi-dialect ingress, Batch/Files lifecycles, 4-layer Model Intel, Migration Advisor, Prefix Affinity, and isolated Multi-Tier Exact Cache. |
| **`M3`** | **Enterprise IAM, Guardrails, FinOps, Privacy & Compliance** | `15` | Proves `SCIM` cluster-wide `< 5s` `[HYPOTHESIS]` revocation, monotonic `ABAC`, `WIF`, Four-Eyes, pre-egress guardrails, `FOCUS 1.1`, and `GDPR` salt-shredding. |
| **`M4`** | **Agentic MCP/A2A, Prompts, Evaluation & Context Governance** | `8` | Proves MCP setup/drift/shadow/HITL/OBO, clean official `A2A` cutover, cross-plane causal lineage without double-counted spend, and vector/context fences. |
| **`M5`** | **Extensions, Declarative UI, Marketplace, Notifications, Ops & GitOps** | `29` | Proves `12`-category SDKs, `100%` host-rendered Astryx Declarative UI, curated signed Marketplace + Git/OCI/local/air-gap, Email/Telegram/In-App alerts, What-If, Blast-Radius, safe Rollback, GitOps, Terraform, Solution Packs, and offline-default Update/Advisories. |
| **`M6`** | **Complete Flagship Differentiation, Realtime/Media, Sovereign Cells, Legal-Hold & Fleet** | `41` | Delivers and certifies Realtime Token Broker + BiDi Proxy, Image/Video/TTS/Transcription/OCR, Semantic Cache, Prompts/Evals + `FEAT-094`, `FEAT-133` RAG Connectors, `FEAT-137` WORM Legal-Hold, Sovereign Cells, Chaos Studio, K8s Operator, and Multi-Instance Fleet before final GA QA/pentest & human `GATE-REL-07`. |

---

## 4. Independent Ecosystem Versioning With Mandatory `v1.0.0` GA Ecosystem Certification

1. **Decoupled Artifact Lifecycles Encouraged:** First-party provider adapters (`@tanpopo/*`), guardrail/telemetry/RAG/MCP `.tpkg` extensions, guest authoring SDKs (`Go`, `Rust`, `TypeScript`), `terraform-provider-tanpopo`, `tanpopo-operator`, CI actions, and signed `SOLUTION_PACK` blueprints should remain independently versioned and upgradable without forcing a Tanpopo Core binary rebuild (`DEC-002`).
2. **Mandatory `v1.0.0` GA Availability & Certification Bar:** Independent versioning **never** excuses shipping an incomplete capability at GA. Every capability among `FEAT-001`..`FEAT-153` — whether delivered in the Core binary, bundled `.tpkg` catalog, official Marketplace packages, guest SDKs, or official IaC tooling — **must be built, compatibility-tested against `v1.0.0` Core, documented across supported surfaces, signed under the canonical `DEC-CAND-04` pipeline, and certified together** before `v1.0.0` can be presented at `GATE-REL-07`.
