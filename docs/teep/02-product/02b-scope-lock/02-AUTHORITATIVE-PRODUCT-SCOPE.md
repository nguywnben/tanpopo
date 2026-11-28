# 02 — Authoritative Product Scope (`FEAT-001` .. `FEAT-153` Locked for `v1.0.0`)

- **Document ID:** `TEEP-02B-DOC-02`
- **Machine-Readable Companions:** [`data/authoritative-product-scope.json`](./data/authoritative-product-scope.json), [`data/authoritative-product-scope.csv`](./data/authoritative-product-scope.csv), [`data/preserved-enablers-nfrs-risks.json`](./data/preserved-enablers-nfrs-risks.json)

---

## 1. Separation of Locked Product Outcomes vs Candidate Technical Implementations

To ensure `TEEP-02B` locks **what** Tanpopo `v1.0.0` must deliver for users, administrators, developers, and auditors without prematurely pre-judging `TEEP-03` system architecture:
1. **Locked Product Scope (`IMMUTABLE WITHOUT FOUNDER CHANGE APPROVAL`):** All `153` feature IDs (`FEAT-001`..`FEAT-153`), their `v1.0.0` GA delivery commitment under `SCEN-E`, their Coordinator `G1`..`G6` functional refinements, the `13` approved strategic product decisions, the `7` non-overridable host security/financial invariants, the `18` `NFR-*` quality scenarios, and the `20` `FND-*` foundational assurance obligations.
2. **Candidate Technical Mechanisms (`SUBJECT TO TEEP-03 EVALUATION & JUSTIFIED EQUIVALENTS`):** Specific internal algorithms, wire schemas, storage tables, Wasm guest compilation targets, policy-engine libraries, and Core-vs-Extension packaging placements (`candidate_placement_subject_to_teep_03` and `ARCH-001`..`018`). `TEEP-03` may refine or substitute an internal mechanism with an equivalent or superior justified design **only if** it preserves 100% of the locked user-observable capabilities, `Apache-2.0` licensing, `CGO_ENABLED=0` Mode A operability, and security/financial invariants.

---

## 2. Domain-by-Domain Locked Scope Summary (`26` Domains)

| Domain | Review Group | Domain Name | Locked `v1.0.0` Features | Feature ID Range / List |
|---|---|---|---:|---|
| `DOM-01` | `G1` | **Universal AI Gateway** | **`8 / 8`** | `FEAT-001` .. `FEAT-008` |
| `DOM-02` | `G1` | **Provider Management** | **`8 / 8`** | `FEAT-009` .. `FEAT-016` |
| `DOM-03` | `G1` | **Model Intelligence** | **`7 / 7`** | `FEAT-017` .. `FEAT-023` |
| `DOM-04` | `G2` | **Routing and Orchestration** | **`8 / 8`** | `FEAT-024` .. `FEAT-031` |
| `DOM-05` | `G2` | **Reliability Engineering** | **`5 / 5`** | `FEAT-032` .. `FEAT-036` |
| `DOM-06` | `G2` | **AI FinOps** | **`7 / 7`** | `FEAT-037` .. `FEAT-043` |
| `DOM-07` | `G2` | **Caching and Performance** | **`3 / 3`** | `FEAT-044` .. `FEAT-046` |
| `DOM-08` | `G3` | **Observability** | **`7 / 7`** | `FEAT-047` .. `FEAT-053` |
| `DOM-09` | `G3` | **AI Security and Guardrails** | **`6 / 6`** | `FEAT-054` .. `FEAT-059` |
| `DOM-10` | `G3` | **Identity and Access Management** | **`8 / 8`** | `FEAT-060` .. `FEAT-067` |
| `DOM-11` | `G3` | **Governance and Compliance** | **`7 / 7`** | `FEAT-068` .. `FEAT-074` |
| `DOM-12` | `G4` | **MCP Infrastructure** | **`8 / 8`** | `FEAT-075` .. `FEAT-082` |
| `DOM-13` | `G4` | **Agent and A2A Infrastructure** | **`5 / 5`** | `FEAT-083` .. `FEAT-087` |
| `DOM-14` | `G4` | **Prompt Management** | **`3 / 3`** | `FEAT-088` .. `FEAT-090` |
| `DOM-15` | `G4` | **AI Evaluation** | **`4 / 4`** | `FEAT-091` .. `FEAT-094` |
| `DOM-16` | `G6` | **Infrastructure Operations** | **`5 / 5`** | `FEAT-095` .. `FEAT-099` |
| `DOM-17` | `G5` | **Extension Platform and SDK** | **`5 / 5`** | `FEAT-100` .. `FEAT-104` |
| `DOM-18` | `G5` | **Marketplace and Community Ecosystem** | **`7 / 7`** | `FEAT-105` .. `FEAT-111` |
| `DOM-19` | `G5` | **Notifications and Integrations** | **`7 / 7`** | `FEAT-112` .. `FEAT-118` |
| `DOM-20` | `G5` | **Product and Developer Experience** | **`6 / 6`** | `FEAT-119` .. `FEAT-124` |
| `DOM-21` | `G1` | **Async, Batch, Realtime & Multimodal Media Workloads** | **`5 / 5`** | `FEAT-125` .. `FEAT-129` |
| `DOM-22` | `G4` | **Context, Memory, RAG & Vector Governance** | **`4 / 4`** | `FEAT-130` .. `FEAT-133` |
| `DOM-23` | `G3` | **Privacy Engineering, Data Sovereignty & Cryptographic Custody** | **`5 / 5`** | `FEAT-134` .. `FEAT-138` |
| `DOM-24` | `G6` | **Resilience, Chaos Engineering & Pre-Flight Policy Simulation** | **`4 / 4`** | `FEAT-139` .. `FEAT-142` |
| `DOM-25` | `G6` | **GitOps, Terraform/IaC & Portable Declarative Solution Packs** | **`6 / 6`** | `FEAT-143` .. `FEAT-148` |
| `DOM-26` | `G6` | **Multi-Instance Fleet & Release Lifecycle Management** | **`5 / 5`** | `FEAT-149` .. `FEAT-153` |

---

## 3. Authoritative `153`-Feature Register (`SCEN-E` Locked `v1.0.0`)

| Feature ID | Group & Domain | Feature Name | Class | Disp. | Sequencing Priority | Internal `SCEN-E` Wave | Candidate Placement (`TEEP-03` Subject) | Historical `CAP`s |
|---|---|---|---|---|---|---|---|---|
| **`FEAT-001`** | `G1` · `DOM-01` | **Unified OpenAI /v1/chat/completions & Streaming Inference Plane** | `CAT-PROD` | `KEEP` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-001` |
| **`FEAT-002`** | `G1` · `DOM-01` | **Native Top-Level Vendor SDK Endpoints (/v1/messages, /v1beta/models/*)** | `CAT-PROD` | `ADD` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-002` |
| **`FEAT-003`** | `G1` · `DOM-01` | **Full Agentic /v1/responses Plane & Upward Reasoning+Tools Adaptation** | `CAT-PROD` | `IMPROVE` | `P0-Foundational` | `M1` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-003` |
| **`FEAT-004`** | `G1` · `DOM-01` | **Full-Method & Query-Aware /native/{dialect}/* Passthrough** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-004` |
| **`FEAT-005`** | `G1` · `DOM-01` | **Multi-Turn Reasoning Signature & Encrypted State Continuity** | `CAT-PROD` | `ADD` | `P0-Foundational` | `M1` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-005` |
| **`FEAT-006`** | `G1` · `DOM-01` | **Payload-Fingerprinted Request Idempotency (Idempotency-Key)** | `CAT-PROD` | `KEEP` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-006` |
| **`FEAT-007`** | `G1` · `DOM-01` | **Deterministic SSE Mid-Stream Error Framing & Usage Accuracy Trailers** | `CAT-PROD` | `KEEP` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-007` |
| **`FEAT-008`** | `G1` · `DOM-01` | **Specialized /v1/fim/completions, /v1/decisions & /v1/moderations Endpoints** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-008` |
| **`FEAT-009`** | `G1` · `DOM-02` | **Hardened Official First-Party Provider Adapters** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `OFFICIAL_BUNDLED_EXTENSION` | `CAP-009` |
| **`FEAT-010`** | `G1` · `DOM-02` | **Expanded Cloud, Sovereign & Self-Hosted GPU Adapter Suite** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M2` | `OFFICIAL_BUNDLED_EXTENSION` | `CAP-010` |
| **`FEAT-011`** | `G1` · `DOM-02` | **Curated Provider & Self-Hosted Inference Setup Templates** | `CAT-ADMIN` | `ADD` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-012`** | `G1` · `DOM-02` | **Blind Two-Phase Connection Probing & Actionable Failure Diagnostics** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-011` |
| **`FEAT-013`** | `G1` · `DOM-02` | **Multi-Mode Outbound Provider Authentication (SigV4, Entra ID, mTLS, OAuth 2.1, Outbound WIF)** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-012` |
| **`FEAT-014`** | `G1` · `DOM-02` | **Complete Provider Connection Lifecycle, Org/Project Sharing & Endpoint Drain/Retirement** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_CONTROL_PLANE` | `CAP-013` |
| **`FEAT-015`** | `G1` · `DOM-02` | **In-Place Vault Secret Rotation, OCI_REGISTRY_AUTH & Consumer Dependency Tracking** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_CONTROL_PLANE` | `CAP-014` |
| **`FEAT-016`** | `G1` · `DOM-02` | **Provisioned Throughput (PTU / Reserved Tier) Capacity Modeling & PAYG Spillover** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-015` |
| **`FEAT-017`** | `G1` · `DOM-03` | **High-Precision Multimodal & Tiered Rate-Card Modeling (USD/1M Dual-Unit UX)** | `CAT-ADMIN` | `REPLACE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-016` |
| **`FEAT-018`** | `G1` · `DOM-03` | **Signed Offline Model Intelligence Packs & Opt-In Sanitized Catalog Sync** | `CAT-ADMIN` | `ADD` | `P0-Foundational` | `M1` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-017` |
| **`FEAT-019`** | `G1` · `DOM-03` | **BlindBroker Account-Authenticated Model Discovery & 1-Click Bulk Onboarding** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-018` |
| **`FEAT-020`** | `G1` · `DOM-03` | **4-Layer Catalog Precedence, Sticky Enterprise Rate Overrides & Price Provenance** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_CONTROL_PLANE` | `CAP-019` |
| **`FEAT-021`** | `G1` · `DOM-03` | **Complete Logical Model & Deployment Lifecycle (Edit, Versioned Rates, Deprecate & Retire)** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-020` |
| **`FEAT-022`** | `G1` · `DOM-03` | **Automated Model Deprecation Monitoring & Capability-Verified Migration Advisor** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_CONTROL_PLANE` | `CAP-021` |
| **`FEAT-023`** | `G1` · `DOM-03` | **Model Weights License & Jurisdictional Compliance Gate** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-022` |
| **`FEAT-024`** | `G2` · `DOM-04` | **Deterministic 6-Step Route Resolution, Weighted Balancing & Monotonic Residency Narrowing** | `CAT-PROD` | `KEEP` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-023` |
| **`FEAT-025`** | `G2` · `DOM-04` | **Dual-Mode Prefix & GPU KV-Cache Affinity Routing** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-024` |
| **`FEAT-026`** | `G2` · `DOM-04` | **TTFT / TPOT SLO-Aware & Multi-Objective Dynamic Route Scoring** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-025` |
| **`FEAT-027`** | `G2` · `DOM-04` | **Conditional Attribute/Header Routing, Progressive Canary Splits & Shadow Mirroring** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-026` |
| **`FEAT-028`** | `G2` · `DOM-04` | **Sandboxed Custom ROUTING_STRATEGY Extension Plugins** | `CAT-ECO` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-027` |
| **`FEAT-029`** | `G2` · `DOM-04` | **Live Route Explain == Select Equivalence, Per-Route Residency UI & Tiered Capability Warnings** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-028` |
| **`FEAT-030`** | `G2` · `DOM-04` | **Hybrid On-Prem GPU (vLLM / llm-d / SGLang) to Residency-Compliant Cloud Bursting** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-029` |
| **`FEAT-031`** | `G2` · `DOM-04` | **Automatic Cross-Dialect Failover Adaptation Under Zero-Silent-Downgrade (CT-08)** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-030` |
| **`FEAT-032`** | `G2` · `DOM-05` | **Cluster-Coordinated Circuit Breakers (SM-04), Retry-After Cooldowns & Semantic Stall Probing** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-031` |
| **`FEAT-033`** | `G2` · `DOM-05` | **End-to-End Request, First-Token (TTFT), Idle-Chunk & X-Tanpopo-Timeout-Ms Deadlines** | `CAT-PROD` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-032` |
| **`FEAT-034`** | `G2` · `DOM-05` | **Hierarchical Tenant Rate/Token/Byte Bulkheads & Priority Concurrency Load Shedding** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-033` |
| **`FEAT-035`** | `G2` · `DOM-05` | **Budget-Safe Pre-First-Token Speculative Request Hedging** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-034` |
| **`FEAT-036`** | `G2` · `DOM-05` | **Zero-Drop Rolling Upgrade Readiness Fencing & Active Stream Drain** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-036` |
| **`FEAT-037`** | `G2` · `DOM-06` | **Two-Phase Pre-Request Budget Reservation, Streaming Delta Holds & Exact Settlement** | `CAT-PROD` | `KEEP` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-037` |
| **`FEAT-038`** | `G2` · `DOM-06` | **Hierarchical Multi-Scope Budgets, Burn-Rate Forecasting & Budget Lifecycle Delete** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-039` |
| **`FEAT-039`** | `G2` · `DOM-06` | **Automated Budget Period Rollover, Timezone-Safe Attribution & Custom Date-Range Explorer** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-040` |
| **`FEAT-040`** | `G2` · `DOM-06` | **Conditional Multi-Tier Pricing Evaluation (Cache TTLs, Context Cliffs, Service Tiers & GPU Amortization)** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-041` |
| **`FEAT-041`** | `G2` · `DOM-06` | **Cost-Center Attribution, Internal Platform Markups & FOCUS 1.1 Chargeback Export** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-043` |
| **`FEAT-042`** | `G2` · `DOM-06` | **Tamper-Evident Signed FinOps Settlement & Monthly Chargeback Receipts** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-044` |
| **`FEAT-043`** | `G2` · `DOM-06` | **Out-of-Band Cloud Provider Invoice & Usage Variance Reconciliation** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-045` |
| **`FEAT-044`** | `G2` · `DOM-07` | **Multi-Tier Encrypted Exact Response Cache, X-Tanpopo-No-Cache & Console Policy Controls** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-049` |
| **`FEAT-045`** | `G2` · `DOM-07` | **Tenant-Isolated Pluggable Semantic Response Cache (CACHE_STRATEGY)** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-050` |
| **`FEAT-046`** | `G2` · `DOM-07` | **Automated Upstream Prompt-Cache Breakpoint Injection & Prefix Canonicalization** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M2` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-051` |
| **`FEAT-047`** | `G3` · `DOM-08` | **Privacy-First 12-Stage Request Waterfall Metadata Tracing** | `CAT-ADMIN` | `KEEP` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-053` |
| **`FEAT-048`** | `G3` · `DOM-08` | **Server-Side Multi-Dimensional Trace Search, Faceted Filtering & Metadata Export** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-054` |
| **`FEAT-049`** | `G3` · `DOM-08` | **Authenticated Bounded-Cardinality Prometheus /metrics & Scrape CLI Controls** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-055` |
| **`FEAT-050`** | `G3` · `DOM-08` | **OpenTelemetry gen_ai.* Semantic Exporter & Guarded Collector Presets** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-056` |
| **`FEAT-051`** | `G3` · `DOM-08` | **Configurable Telemetry Retention Policies, Automated TTL Reaping & Partition Lifecycle UI/API** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-057` |
| **`FEAT-052`** | `G3` · `DOM-08` | **Asynchronous Analytical Warehouse Offload (ClickHouse, S3 Parquet / Iceberg, Splunk)** | `CAT-ECO` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-058` |
| **`FEAT-053`** | `G3` · `DOM-08` | **Authenticated Real-Time Trace Tailing (tanpopo traces tail) & Live Error-Spike Stream** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-059` |
| **`FEAT-054`** | `G3` · `DOM-09` | **Multi-Stage Runtime Guardrail Pipeline & Speculative Parallel Input Checks** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-060` |
| **`FEAT-055`** | `G3` · `DOM-09` | **Built-In Deterministic PII, Secret & Invisible-Unicode (GlassWorm) Guardrails** | `CAT-ADMIN` | `ADD` | `P0-Foundational` | `M1` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-061` |
| **`FEAT-056`** | `G3` · `DOM-09` | **External & Sidecar Neural Guardrail Connectors (ONNX GLiNER, NeMo, Bedrock, Azure, ModelArmor, Lakera)** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M3` | `OFFICIAL_BUNDLED_EXTENSION` | `CAP-062` |
| **`FEAT-057`** | `G3` · `DOM-09` | **Indirect Tool-Output Injection Scanner & Hosted Remote-MCP Bypass Firewall** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-063` |
| **`FEAT-058`** | `G3` · `DOM-09` | **Atomic 4-Tier Emergency Kill-Switch, Global Extension Quarantine & Instant Stream Termination** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-066` |
| **`FEAT-059`** | `G3` · `DOM-09` | **3-Tier Envelope Vault, Cloud KMS BYOK Integration & Safe Multi-Node KEK Rotation/Retirement** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-067` |
| **`FEAT-060`** | `G3` · `DOM-10` | **Cluster-Persistent Admin Sessions, Local MFA (WebAuthn/Passkeys & TOTP), Self-Service & Org-Disambiguated Login** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-068` |
| **`FEAT-061`** | `G3` · `DOM-10` | **Multi-Tenant OIDC & Hardened SAML 2.0 Workforce Single Sign-On + Group-to-Role Mapping** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-069` |
| **`FEAT-062`** | `G3` · `DOM-10` | **SCIM 2.0 Automated User/Group Provisioning & Cascading Offboarding Revocation** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-070` |
| **`FEAT-063`** | `G3` · `DOM-10` | **Hierarchical Policy-as-Code (ABAC + Monotonic Parent Ceilings) & Policy Reset-to-Parent Lifecycle** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-071` |
| **`FEAT-064`** | `G3` · `DOM-10` | **Secretless Inbound Workload Identity Federation (Kubernetes SA, SPIFFE/SPIRE, Cloud/CI OIDC) & /v1/sts/token** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-072` |
| **`FEAT-065`** | `G3` · `DOM-10` | **Scoped Admin Service Accounts (sak_tp_*) & Personal Access Tokens (pat_tp_*)** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-073` |
| **`FEAT-066`** | `G3` · `DOM-10` | **Multi-Level Organizational Hierarchy (Enterprise & OrgUnits), Delegated RBAC & Full Member Lifecycle** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-074` |
| **`FEAT-067`** | `G3` · `DOM-10` | **Complete Virtual Key Lifecycle, CIDR Allowlists, Attribution Tags & Explicit Plane Scoping** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-075` |
| **`FEAT-068`** | `G3` · `DOM-11` | **End-to-End Four-Eyes Dual-Approval Workflow, Diff Preview & Console Approval Queue** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-076` |
| **`FEAT-069`** | `G3` · `DOM-11` | **Sovereign Data-Residency, HIPAA BAA & Upstream Zero-Data-Retention (ZDR) Routing Fences** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-077` |
| **`FEAT-070`** | `G3` · `DOM-11` | **Tamper-Evident ORG & SYSTEM Audit Log Explorer, Chain Verification & External WORM Witness** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-078` |
| **`FEAT-071`** | `G3` · `DOM-11` | **EU AI Act Provenance Response Headers & High-Risk Governance Logging Profile** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-079` |
| **`FEAT-072`** | `G3` · `DOM-11` | **Automated Signed Compliance Evidence Bundle Exporter (EU AI Act, ISO/IEC 42001, SOC 2, HIPAA)** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-080` |
| **`FEAT-073`** | `G3` · `DOM-11` | **Upstream Commercial ToS (DEC-004) & Model License Policy Gate** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_DATA_PLANE` | `CAP-081` |
| **`FEAT-074`** | `G3` · `DOM-11` | **Immediate-Fence Tenant Offboarding, Crypto-Shredding & Verifiable Erasure Certificates** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-082` |
| **`FEAT-075`** | `G4` · `DOM-12` | **Dual-Stack MCP Gateway (2025-03-26 Stateful & 2026-07-28 Stateless HTTP), Resources/Prompts & Cached Discovery** | `CAT-PROD` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-083` |
| **`FEAT-076`** | `G4` · `DOM-12` | **MCP Tool Schema Pinning, Contract-Drift Classifier (Rug-Pull Detection) & Shadow Twin Canary Gate** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M4` | `CORE_CONTROL_PLANE` | `CAP-084` |
| **`FEAT-077`** | `G4` · `DOM-12` | **Complete MCP Server & Tool-Grant Lifecycle, Persistent Inventory & Official Registry Browser** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-085` |
| **`FEAT-078`** | `G4` · `DOM-12` | **Synchronous & Asynchronous Human-in-the-Loop (SM-06) MCP Tool Approvals & Long-Running Tasks** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M4` | `CORE_DATA_PLANE` | `CAP-086` |
| **`FEAT-079`** | `G4` · `DOM-12` | **Per-User Delegated MCP Tool OAuth & RFC 8693 On-Behalf-Of (OBO) Token Broker** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M4` | `CORE_DATA_PLANE` | `CAP-087` |
| **`FEAT-080`** | `G4` · `DOM-12` | **Host-Governed Progressive MCP Tool Search & Schema Token Compaction** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M4` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-088` |
| **`FEAT-081`** | `G4` · `DOM-12` | **Declarative OpenAPI / GraphQL-to-MCP Virtualization Connectors (TOOL_CONNECTOR)** | `CAT-ECO` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-089` |
| **`FEAT-082`** | `G4` · `DOM-12` | **Supervised Container/Sidecar stdio MCP Bridge & Per-Tool FinOps Metering** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-090` |
| **`FEAT-083`** | `G4` · `DOM-13` | **Standard Linux Foundation A2A v1.0.1 Interoperability, Signed Agent Cards & True Streaming Relay** | `CAT-PROD` | `REPLACE` | `P1-Enterprise-Core` | `M4` | `CORE_DATA_PLANE` | `CAP-091`, `CAP-092` |
| **`FEAT-084`** | `G4` · `DOM-13` | **Complete A2A Agent Registry Lifecycle, Runtime Activation Controls & Console Status Visibility** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M4` | `CORE_CONTROL_PLANE` | `CAP-093` |
| **`FEAT-085`** | `G4` · `DOM-13` | **Monotonic SM-09 Agent Sub-Budget Carving, Delegation Depth Guards & Cancel Propagation** | `CAT-PROD` | `KEEP` | `P0-Foundational` | `M1` | `CORE_DATA_PLANE` | `CAP-094` |
| **`FEAT-086`** | `G4` · `DOM-13` | **SSRF-Guarded Asynchronous A2A Task Push Notifications** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-095` |
| **`FEAT-087`** | `G4` · `DOM-13` | **Cross-Plane (LLM + MCP + A2A) Causal Lineage Waterfall, Tree Budgets & 1-Click Swarm Containment** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-096` |
| **`FEAT-088`** | `G4` · `DOM-14` | **Versioned Encrypted Prompt Registry, Variables, Schema Binding & Environment Aliases** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-097` |
| **`FEAT-089`** | `G4` · `DOM-14` | **Hierarchical Mandatory System Preambles & Guardrail Prompt Controls** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-098` |
| **`FEAT-090`** | `G4` · `DOM-14` | **GitOps Prompt Synchronization & Side-by-Side Playground Version Diffing** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-099` |
| **`FEAT-091`** | `G4` · `DOM-15` | **Gateway-Native Deterministic Regression & Contract Cassette Runner (tanpopo eval run)** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-100` |
| **`FEAT-092`** | `G4` · `DOM-15` | **Budget-Capped Asynchronous Shadow Canary Evaluation** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-101` |
| **`FEAT-093`** | `G4` · `DOM-15` | **Online Structural Output Quality Scoring & OTel gen_ai.evaluation.result Telemetry** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-102` |
| **`FEAT-094`** | `G4` · `DOM-15` | **Ephemeral CI OIDC Gate for External Evaluation & Red-Team Suites** | `CAT-ECO` | `ADD` | `P3-Expansion` | `M6` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-103` |
| **`FEAT-095`** | `G6` · `DOM-16` | **Cluster Topology Health, Node Tombstones, KEK Inventory, Valkey/OTLP Degradation & Quorum Alerts** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-104` |
| **`FEAT-096`** | `G6` · `DOM-16` | **Dual-Engine (SQLite & PostgreSQL) Operational Break-Glass CLI & Verified Backup/PITR Workflows** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-105` |
| **`FEAT-097`** | `G6` · `DOM-16` | **Production Kubernetes Helm Chart, Multi-Arch Container Artifacts & Optional FIPS 140-3 Build Profile** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-107` |
| **`FEAT-098`** | `G6` · `DOM-16` | **Dedicated Admin Plane Network Listener & Management Port Isolation (--admin-listen)** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-099`** | `G6` · `DOM-16` | **Built-In Live Smoke-Test Runner, Redacted Support-Bundle Generator & Interactive OpenAPI Spec Endpoint** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-109` |
| **`FEAT-100`** | `G5` · `DOM-17` | **Multi-Category Extension Host Contracts (12 Backend/Declarative Categories Without Core Releases)** | `CAT-ECO` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-112` |
| **`FEAT-101`** | `G5` · `DOM-17` | **Supervised Tier-3 Sidecar Extension Runtime (UDS / mTLS Isolation & Resource Quotas)** | `CAT-ECO` | `IMPROVE` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-113` |
| **`FEAT-102`** | `G5` · `DOM-17` | **Official Polyglot Extension Authoring SDKs (Go, Rust, TypeScript)** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M5` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-114` |
| **`FEAT-103`** | `G5` · `DOM-17` | **Local Extension Developer CLI, Conformance Suite, Sandbox Profiler & Fuzz Harness** | `CAT-ECO` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-116` |
| **`FEAT-104`** | `G5` · `DOM-17` | **Safe Declarative Extension-Contributed Console UI (Pages, Dashboard Widgets, Reports, Localized Settings & Contextual Actions)** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M5` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-115` |
| **`FEAT-105`** | `G5` · `DOM-18` | **Public & Embedded Console Marketplace Discovery, Compatibility Filtering & Security Nutrition Labels** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M5` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `NEW-02A` |
| **`FEAT-106`** | `G5` · `DOM-18` | **Marketplace Publisher Onboarding, Domain Verification, Automated 7-Stage Validation & Package Lifecycle Portal** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M5` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-118`, `CAP-121` |
| **`FEAT-107`** | `G5` · `DOM-18` | **Complete Extension Installation Lifecycle (Delta-P Consent, Canary Rings, Non-Incident Disable & Lockfile Rollback)** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-119` |
| **`FEAT-108`** | `G5` · `DOM-18` | **5-Tier Extension Trust Policy Governance & Console/CLI Allowlist Controls** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-120` |
| **`FEAT-109`** | `G5` · `DOM-18` | **Tamper-Evident Update Metadata & Automated Extension Revocation / Quarantine Feed** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-122` |
| **`FEAT-110`** | `G5` · `DOM-18` | **Direct Private Extension Sources (Git Repositories, Local .tpkg Archives, Private OCI Registries & Enterprise Mirrors)** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-123` |
| **`FEAT-111`** | `G5` · `DOM-18` | **Dual-Engine (SQLite & PostgreSQL) Offline Air-Gap .tpbundle Courier Export, Verification & Import** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-124` |
| **`FEAT-112`** | `G5` · `DOM-19` | **In-App Console Notification Center, Actionable Inbox & Per-User / Role Routing Preferences** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-113`** | `G5` · `DOM-19` | **Native Email (SMTP / Transactional API) & Telegram Bot Notification Integrations** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `NEW-02A` |
| **`FEAT-114`** | `G5` · `DOM-19` | **Signed Outbound Event Webhooks, Delivery History Inspector & Dead-Letter Replay** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-125`, `CAP-126` |
| **`FEAT-115`** | `G5` · `DOM-19` | **ChatOps & Incident-Response Connectors (Slack, Teams, Discord, PagerDuty, Opsgenie, Jira, ServiceNow) with HITL Callbacks** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `OFFICIAL_BUNDLED_EXTENSION` | `CAP-127` |
| **`FEAT-116`** | `G5` · `DOM-19` | **Turnkey Notification, Observability & Enterprise Integration Setup Templates** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-117`** | `G5` · `DOM-19` | **Enterprise SIEM / SOAR & FinOps Warehouse Sinks (Splunk HEC, Sentinel, Datadog, Snowflake)** | `CAT-ECO` | `ADD` | `P2-Differentiator` | `M6` | `OFFICIAL_BUNDLED_EXTENSION` | `CAP-128` |
| **`FEAT-118`** | `G5` · `DOM-19` | **Verified Developer IDE & Coding-Agent Onboarding Profiles (Claude Code, Cursor, Cline, Zed, GitHub Actions)** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-129` |
| **`FEAT-119`** | `G5` · `DOM-20` | **Guided First-Time Quickstart (/setup & tanpopo init) & Deterministic Self-Healing Infrastructure Doctor** | `CAT-PROD` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-130` |
| **`FEAT-120`** | `G5` · `DOM-20` | **Unified Console/API/CLI Lifecycle Parity, Safe Deprecation, Drain & Resource Retirement Workflows** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-131` |
| **`FEAT-121`** | `G5` · `DOM-20` | **Progressive Astryx Neutral Enterprise Workspace Shell, Cmd+K Command Palette, Scope Persistence & 403-Safe UX** | `CAT-PROD` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-132` |
| **`FEAT-122`** | `G5` · `DOM-20` | **15-Language Offline Localization, Localized Enum/Diagnostic Copy & Regional Formatting** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-133` |
| **`FEAT-123`** | `G5` · `DOM-20` | **Complete Authenticated Remote CLI (tanpopo login, Full Read/Write Parity & 100% Flag/Env Documentation)** | `CAT-ADMIN` | `IMPROVE` | `P0-Foundational` | `M1` | `CORE_CONTROL_PLANE` | `CAP-134` |
| **`FEAT-124`** | `G5` · `DOM-20` | **Multi-Dialect Interactive Studio Playground, Side-by-Side Comparison, Live SDK Snippets & Instant Session Key Revocation** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-135` |
| **`FEAT-125`** | `G1` · `DOM-21` | **Asynchronous Batch Inference (/v1/batches, /v1/messages/batches), Background Responses & BATCH_ESCROW Accounting** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-137` |
| **`FEAT-126`** | `G1` · `DOM-21` | **Tenant-Isolated, DLP-Scanned /v1/files & Resumable Upload Broker** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M2` | `CORE_DATA_PLANE` | `CAP-138` |
| **`FEAT-127`** | `G1` · `DOM-21` | **Realtime Bidirectional Voice/Audio Gateway (/v1/realtime, BidiGenerateContent) & Constrained Ephemeral Session Tokens** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-139` |
| **`FEAT-128`** | `G1` · `DOM-21` | **Unified & Native Image, Video, Speech Synthesis & Audio Transcription Endpoints with Multimodal Metering** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-140` |
| **`FEAT-129`** | `G1` · `DOM-21` | **Per-Page Metered Document OCR & Structured Layout Extraction Plane (/v1/ocr)** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-141` |
| **`FEAT-130`** | `G4` · `DOM-22` | **Opt-In Encrypted Gateway Thread Hydration (previous_response_id, /v1/conversations) & Explicit Stateless Validation** | `CAT-PROD` | `ADD` | `P1-Enterprise-Core` | `M4` | `CORE_DATA_PLANE` | `CAP-143` |
| **`FEAT-131`** | `G4` · `DOM-22` | **Pre-Flight Token Counting (/count_tokens, /input_tokens) & Deterministic Context Compaction (/compact)** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-144` |
| **`FEAT-132`** | `G4` · `DOM-22` | **Vector-Space-Locked Embedding & Rerank Governance (Dimension/Model Compatibility Fence & Unified Provider Coverage)** | `CAT-PROD` | `IMPROVE` | `P1-Enterprise-Core` | `M4` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-145` |
| **`FEAT-133`** | `G4` · `DOM-22` | **BlindBroker-Mediated Vector & RAG Context Enrichment Connectors (CONTEXT_TRANSFORMER)** | `CAT-ECO` | `ADD` | `P3-Expansion` | `M6` | `MARKETPLACE_OR_PRIVATE_EXTENSION` | `CAP-146` |
| **`FEAT-134`** | `G3` · `DOM-23` | **Recipient-Key-Encrypted (HPKE) Failure Flight Recorder & Scoped Debug Capture Sessions** | `CAT-ADMIN` | `REPLACE` | `P2-Differentiator` | `M6` | `CORE_DATA_PLANE` | `CAP-147` |
| **`FEAT-135`** | `G3` · `DOM-23` | **GDPR Art. 17 Subject Pseudonymization & Per-Subject HMAC Salt-Shredding Erasure** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M3` | `CORE_CONTROL_PLANE` | `CAP-148` |
| **`FEAT-136`** | `G3` · `DOM-23` | **Ephemeral In-Memory Reversible PII Tokenization & Streaming Rehydration** | `CAT-PROD` | `ADD` | `P2-Differentiator` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-149` |
| **`FEAT-137`** | `G3` · `DOM-23` | **Dual-Custody Public-Key-Encrypted WORM Legal-Hold Archiver** | `CAT-ADMIN` | `ADD` | `P3-Expansion` | `M6` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-150` |
| **`FEAT-138`** | `G3` · `DOM-23` | **Sovereign Cell-Based Multi-Region Data Planes & Regional Budget Envelopes** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-151` |
| **`FEAT-139`** | `G6` · `DOM-24` | **Metadata-Only Historical Traffic Replay ("What-If" Policy, Routing & Cost Simulator)** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-152` |
| **`FEAT-140`** | `G6` · `DOM-24` | **Live 8-Layer Dependency Topology & Pre-Mutation Blast-Radius Cut-Set Preview** | `CAT-ADMIN` | `IMPROVE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-153` |
| **`FEAT-141`** | `G6` · `DOM-24` | **Hermetic Loopback Chaos & Resilience Drill Studio** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-154` |
| **`FEAT-142`** | `G6` · `DOM-24` | **Automated Security Incident & Quarantine Forensic Timeline Exporter** | `CAT-ADMIN` | `IMPROVE` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `CAP-156` |
| **`FEAT-143`** | `G6` · `DOM-25` | **Configuration Revision History, Side-by-Side Semantic Diff & 1-Click Resource/Workspace Rollback** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-144`** | `G6` · `DOM-25` | **Database-Reconciling Declarative GitOps Engine (tanpopo config export \| diff \| plan \| apply)** | `CAT-ADMIN` | `REPLACE` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `CAP-157` |
| **`FEAT-145`** | `G6` · `DOM-25` | **Official OpenTofu & Terraform Provider (terraform-provider-tanpopo)** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M5` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-158` |
| **`FEAT-146`** | `G6` · `DOM-25` | **Optional Kubernetes Operator & Custom Resource Controller (tanpopo-operator)** | `CAT-ECO` | `ADD` | `P2-Differentiator` | `M6` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-159` |
| **`FEAT-147`** | `G6` · `DOM-25` | **Signed Portable SOLUTION_PACK Blueprints (tanpopo pack plan \| apply & Console Blueprint Wizard)** | `CAT-ECO` | `ADD` | `P1-Enterprise-Core` | `M5` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` | `CAP-160` |
| **`FEAT-148`** | `G6` · `DOM-25` | **CI/CD Pull-Request Policy, Routing & FinOps Impact Gate** | `CAT-ECO` | `ADD` | `P2-Differentiator` | `M6` | `EXTERNAL_TOOLING_AND_INTEGRATION` | `CAP-161` |
| **`FEAT-149`** | `G6` · `DOM-26` | **Tanpopo Product Update Center, Release Channel Subscription & Offline Upgrade Readiness Advisor** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-150`** | `G6` · `DOM-26` | **Security Advisory Feed (TANPOPO-SA-*), Installed Extension Vulnerability Matching & Remediation Alerts** | `CAT-ADMIN` | `ADD` | `P1-Enterprise-Core` | `M5` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-151`** | `G6` · `DOM-26` | **Multi-Instance Fleet Registry, Federated Health Inventory & Cross-Instance Configuration Drift Detection** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-152`** | `G6` · `DOM-26` | **Staged Environment Promotion Pipelines (dev -> staging -> prod & Air-Gap Courier Promotion Packs)** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `NEW-02A` |
| **`FEAT-153`** | `G6` · `DOM-26` | **Fleet-Wide Emergency Broadcast (Global Advisory Pinning, Coordinated Extension Quarantine & Policy Baselines)** | `CAT-ADMIN` | `ADD` | `P2-Differentiator` | `M6` | `CORE_CONTROL_PLANE` | `NEW-02A` |

---

## 4. Preserved Architectural Enablers (`18`), Foundational Backlog (`20`), NFRs (`18`), Innovations (`12`) & Rejected Anti-Patterns (`6`)

- **Internal Architectural Enablers (`ARCH-001` .. `ARCH-018`):** All `18` enablers are carried forward into `TEEP-02C` and `TEEP-03` ([`data/preserved-enablers-nfrs-risks.json`](./data/preserved-enablers-nfrs-risks.json)) as candidate architectural mechanisms supporting the `153` locked product features and `18` NFRs.
- **Foundational Remediation & Assurance Groups (`FND-001` .. `FND-020`):** All `20` groups (preserving `DEF-001`..`086`, `PG-001`..`014`, `RR-001`..`029`, `ARCH-OBS-01`, and `COND-PO-01`..`05`) remain mandatory pre-GA release-readiness obligations.
- **Non-Functional Requirements (`NFR-001` .. `NFR-018`):** Carried forward in full; numerical latency, RPS, scale, availability, and `< 90s` onboarding targets remain explicitly labeled `[HYPOTHESIS]` until empirically verified.
- **Product Innovations (`INN-01` .. `INN-12`):** All `12` innovations are locked into `v1.0.0` via their mapped `FEAT-*` capabilities (`FEAT-022`, `025`, `035`, `037`, `042`, `076`, `079`, `080`, `087`, `119`/`012`, `134`, `139`/`148`, `140`, `141`, `147`).
- **Permanently Rejected Anti-Patterns (`REJ-001` .. `REJ-006`):** Consumer subscription credential pooling (`REJ-001`), arbitrary 3P Console JS / custom iframes in `v1.0.0` (`REJ-002` + `DEC-CAND-17=A`), in-process `.so`/`eval` plugins (`REJ-003`), mandatory ClickHouse/OLAP boot dependencies (`REJ-004`), gateway-executed LLM glue scripts (`REJ-005`), and cloud-LLM-dependent Console troubleshooting chatbots (`REJ-006`).
