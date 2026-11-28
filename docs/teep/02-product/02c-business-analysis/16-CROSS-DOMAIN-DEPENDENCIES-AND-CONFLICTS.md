# 16 — Cross-Domain Dependencies, Precedence Rules & Conflict Resolution

- **Document ID:** `TEEP-02C-DOC-16`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Machine-Readable Companion:** [`data/cross-feature-dependencies.json`](./data/cross-feature-dependencies.json), [`data/cross-feature-dependencies.csv`](./data/cross-feature-dependencies.csv)

---

## 1. Six-Wave Acyclic Domain Dependency Architecture (`SCEN-E` `v1.0.0`)

```mermaid
flowchart LR
    M1["M1: Foundation, Vault/RLS, Core Ingress, Two-Phase FinOps & Day-0 UX"]
    M2["M2: Multimodal/Batch/Files, 4-Layer Model Intel, Affinity Routing & Exact Cache"]
    M3["M3: Enterprise IAM/SCIM/ABAC/WIF, Pre-Egress Guardrails, FOCUS 1.1 & GDPR Erasure"]
    M4["M4: Dual-Stack MCP (Drift/Shadow/HITL/OBO), Official A2A & Causal Lineage"]
    M5["M5: 12-Category SDKs, Declarative Astryx UI, Marketplace, Notifications, What-If, Rollback & GitOps"]
    M6["M6: Realtime Broker+BiDi Proxy, Media/OCR, Prompts/Evals+CI Red-Team, RAG, WORM Legal-Hold, Cells & Fleet"]

    M1 --> M2
    M1 --> M3
    M2 --> M4
    M3 --> M4
    M3 --> M5
    M4 --> M6
    M5 --> M6
```

- **Zero Circular Domain Dependencies:** Lower layers (`DOM-09`/`10` Security & Vault/IAM, `DOM-06` FinOps Hold Kernel, `DOM-16` Storage/Snapshot) never depend on upper agentic (`DOM-12`/`13`), evaluation (`DOM-15`), marketplace (`DOM-18`), or fleet (`DOM-26`) layers.

---

## 2. Explicit Resolution of Ten Cross-Domain Business Rule Tensions

Where legitimate enterprise requirements pull in opposite directions, `TEEP-02C` locks deterministic precedence rules so downstream architects (`TEEP-03`) and implementers (`TEEP-04+`) never guess:

| # | Cross-Domain Tension | Competing Features | Authoritative Precedence & Resolution Rule |
|---:|---|---|---|
| **1** | **`GDPR` Right-to-Erasure vs Statutory `WORM` Legal Hold** | `FEAT-135`, `FEAT-074` vs `FEAT-137`, `FEAT-070` | **`BRULE-033`:** Active dual-custody `WORM` Legal Hold (`GDPR Art. 17(3)(e)` legal-claim/statutory exemption) freezes covered audit/archive records and subject salts until dual-custody hold release; non-held subjects erase immediately via `HMAC` salt-shredding while preserving `JCS` hash chains and aggregate financial totals. |
| **2** | **Direct-Provider Realtime Latency vs Inline Audio/Transcript Guardrails** | `FEAT-127` (Token Broker) vs `FEAT-054`, `136` (Guardrails/Tokenization) | **`DEC-CAND-07=B` & `BRULE-008`:** Both modes ship in `v1.0.0`, but policies requiring inline audio/transcript DLP, reversible tokenization, or instant gateway socket termination **must** route through **Governed BiDi Proxy mode** and deterministically reject Direct Token-Broker bindings (`400 policy_requires_proxied_realtime`). |
| **3** | **Pre-Mutation Blast-Radius Safety vs Sub-5s Emergency Containment** | `FEAT-140`, `139` vs `FEAT-058`, `062` | **`BRULE-051`:** Routine config edits/retirements run inline Blast-Radius SPOF previews and optional What-If replay; emergency kill-switches, `SCIM` offboarding revocations, and malicious-extension quarantines bypass preview calculation completely and commit atomically + broadcast immediately. |
| **4** | **1-Click Configuration Rollback vs Revoked Credentials, Shredded Secrets & Ledgers** | `FEAT-143`, `144` vs `FEAT-059`, `067`, `074`, `037` | **`BRULE-053`:** Config rollback restores declarative routing/policy/prompt definitions via a new forward revision, while unconditionally preserving credential revocations (`LC-04`), shredded secret tombstones (`REQUIRES_REBIND`), erased tenants (`LC-10`), and settled financial ledgers (`LC-05`). |
| **5** | **Speculative Latency Optimization vs Pre-Egress Confidentiality & Hard Budgets** | `FEAT-035` (Hedging), `FEAT-054` (Parallel Guardrails) vs `FEAT-037`, `FEAT-136` | **`BRULE-015` & `BRULE-026`:** Confidentiality/PII/residency guardrails **always** complete before upstream socket transmission; hedging is off by default and reserves full multi-leg worst-case budget holds upfront when enabled. |
| **6** | **Cross-Plane Causal Cost Visibility vs Financial Invoice Accuracy** | `FEAT-087` (Swarm Waterfall) vs `FEAT-041`, `042` (`FOCUS 1.1` / Invoices) | **`BRULE-020`:** Every LLM, metered MCP tool, and A2A hop records `Direct Execution Spend` separately from rolled-up `Causal Tree Spend`; tenant/project billing and `FOCUS 1.1` sum `Direct Execution Spend` only (`0` double counting). |
| **7** | **Rich Extension Console Customization vs Admin Origin Security & Accessibility** | `FEAT-104`, `105` vs `FEAT-060`, `121`, `122` | **`DEC-CAND-17=A` & `BRULE-045`:** `100%` host-rendered Astryx Neutral declarative UI descriptors (`0` third-party JS, `0` custom iframes in `v1.0.0`), inheriting Light/Dark, `WCAG 2.2 AA`, `X-CSRF-Token`, and `15`-locale formatting automatically. |
| **8** | **Direct Git Extension Convenience vs Production Node Supply-Chain Safety** | `FEAT-110` vs `FEAT-058`, `108` | **`DEC-CAND-18=A` & `BRULE-046`:** Direct Git sources require immutable commit-SHA or verified signed-tag pins and accept only pre-built verifiable `.tpkg`/`.wasm` artifacts or declarative packs (`0` server-side compilers or build scripts). |
| **9** | **Central Multi-Instance Fleet Control vs Spoke Vault Secret Blast-Radius** | `FEAT-151`..`153` vs `FEAT-059`, `111` | **`DEC-CAND-19=A` & `BRULE-057`:** Spokes pull/import Ed25519-signed promotions (`.tppromote`) and replay-protected directives and report signed drift/ack receipts; the Fleet Hub never holds spoke admin root credentials or spoke Vault `KEK`s/`DEK`s. |
| **10** | **Proactive Security Advisory Awareness vs Zero-Egress Air-Gap Guarantee** | `FEAT-149`, `150` vs `NFR-012` | **`DEC-CAND-20=A` & `BRULE-056`:** Update Center and `TANPOPO-SA-*` feeds are **offline-by-default** (`0` packets on boot), with explicit zero-telemetry onboarding opt-in for connected users and signed file import for air-gapped enclaves (`0` unattended binary swaps/restarts). |

---

## 3. Confirmation of Zero Unresolved Material Scope Conflicts

- **Audit Result:** Across all `153` approved features (`FEAT-001`..`FEAT-153`), `13` approved strategic decisions, and `G1`..`G6` Coordinator review refinements, **zero material product-scope infeasibilities or contradictions** require altering Founder-approved `SCEN-E` scope. All `13` remaining architectural trade-offs (`DEC-CAND-04, 08, 09, 11, 12, 15, 16, 21, 22` + newly registered `DEC-CAND-23..26`) are pure technical design selections cleanly scoped for **`TEEP-03`**.
