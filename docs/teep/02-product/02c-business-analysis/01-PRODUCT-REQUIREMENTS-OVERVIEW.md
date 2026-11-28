# 01 — Product Requirements Overview (`Tanpopo — The Open AI Infrastructure Platform`)

- **Document ID:** `TEEP-02C-DOC-01`
- **Product:** **Tanpopo** (*The Open AI Infrastructure Platform*, intended parent brand **Uchuusen**; corporate formation, commercial offerings, and repo ownership migration remain separate out-of-scope workstreams)
- **Locked Release Scope:** **`SCEN-E — Complete Enterprise Flagship`** (`153 / 153` features across `26` domains in **Tanpopo `v1.0.0`**, `100% Apache-2.0` self-hosted under `DEC-CAND-01 = OPTION A`)

---

## 1. Executive Summary of the `TEEP-02C` Business Requirements Baseline

`TEEP-02C` transforms the Founder-locked `SCEN-E` scope ([`../02b-scope-lock/02-AUTHORITATIVE-PRODUCT-SCOPE.md`](../02b-scope-lock/02-AUTHORITATIVE-PRODUCT-SCOPE.md)) and all Coordinator `G1`..`G6` review refinements into **`419` atomic Business Requirements (`BR-*`)**, **`60` enforceable Business Rules (`BRULE-*`)**, **`24` End-to-End Business Workflows (`BWF-*`)**, **`36` Persona User Journeys (`UJ-*`)**, **`22` Resource State Machines (`LC-*`)**, and **`470` Positive & Negative Acceptance Criteria (`AC-*`)**.

| Review Group | Domains | Locked `v1.0.0` Features | Decomposed `BR-*`s | Testable `AC-*`s | Core Product Outcome |
|---|---|---:|---:|---:|---|
| **`G1`** | `DOM-01`, `DOM-02`, `DOM-03`, `DOM-21` | **`28 / 28`** | `62` | `90` | Universal Gateway, Providers, Model Intelligence & Multimodal Media ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/01-G1-GATEWAY-PROVIDERS-MODELS-AND-MEDIA.md)) |
| **`G2`** | `DOM-04`, `DOM-05`, `DOM-06`, `DOM-07` | **`23 / 23`** | `66` | `71` | Routing, Reliability Engineering, AI FinOps & Performance Caching ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/02-G2-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md)) |
| **`G3`** | `DOM-08`, `DOM-09`, `DOM-10`, `DOM-11`, `DOM-23` | **`33 / 33`** | `99` | `99` | Observability, AI Security, Identity, Sovereign Privacy & Compliance ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/03-G3-OBSERVABILITY-SECURITY-IAM-PRIVACY-AND-COMPLIANCE.md)) |
| **`G4`** | `DOM-12`, `DOM-13`, `DOM-14`, `DOM-15`, `DOM-22` | **`24 / 24`** | `57` | `72` | Agentic Infrastructure (MCP & A2A), Prompt Management, Evaluation & Context Governance ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/04-G4-MCP-A2A-PROMPTS-EVALUATION-AND-CONTEXT.md)) |
| **`G5`** | `DOM-17`, `DOM-18`, `DOM-19`, `DOM-20` | **`25 / 25`** | `76` | `76` | Extension Platform, Curated Marketplace, Notifications & Developer Experience ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/05-G5-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md)) |
| **`G6`** | `DOM-16`, `DOM-24`, `DOM-25`, `DOM-26` | **`20 / 20`** | `59` | `62` | Infrastructure Operations, Pre-Flight Resilience, Declarative GitOps & Multi-Instance Fleet ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/06-G6-OPERATIONS-RESILIENCE-GITOPS-AND-FLEET.md)) |
| **TOTAL** | **`26` Domains** | **`153 / 153`** | **`419`** | **`470`** | **Complete `SCEN-E` `v1.0.0` Business Requirements Package** |

---

## 2. Progressive Self-Hosted Simplicity to Global Enterprise Governance

1. **Day-0 Solo & Startup Simplicity (`Mode A`, `PER-01` / `PER-02`):** Single `CGO_ENABLED=0` binary + embedded SQLite + offline-bundled Astryx Neutral Console (`15` locales), guided `/setup` with provider templates and live probes, optional zero-telemetry update/advisory toggle (`DEC-CAND-20=A` offline-by-default), default single Org/Project (`BRULE-034`), and `0` mandatory external daemons (`REJ-004`).
2. **Enterprise Scale, Security & Fleet Governance (`Mode C`, Sovereign Cells & Fleet, `PER-03`..`PER-10`):** Multi-level `Enterprise`/`OrgUnit` hierarchy, `OIDC`/`SAML`/`SCIM 2.0`, secretless `WIF`, monotonic `ABAC`, Four-Eyes approvals, 3-tier KMS Vault, pre-egress confidentiality guardrails, `FOCUS 1.1` FinOps + cloud bill reconciliation, dual-stack `MCP` + official `A2A`, `12`-category SDKs + `100%` host-rendered Astryx Declarative UI, curated signed Marketplace + Git/OCI/local/`.tpbundle` sources, metadata-only What-If, non-resurrecting rollback, `WORM` legal hold, Sovereign Regional Cells, and pull/courier Multi-Instance Fleet management (`DEC-CAND-19=A`).
