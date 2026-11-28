# 05 — Product Identity, Six Pillars, Business Boundaries & UX Principles

- **Document ID:** `TEEP-02B-DOC-05`

---

## 1. Authoritative Product Identity & Brand Governance

- **Product Name:** **Tanpopo**
- **Product Positioning:** **The Open AI Infrastructure Platform**
- **Intended Parent Brand:** **Uchuusen**
- **License:** **`Apache-2.0`** across all first-party self-hosted capabilities (`DEC-CAND-01 = OPTION A`).
- **Strict Legal & Organizational Governance Boundary:**
  1. **Tanpopo** is an extensible, self-hosted, open-source AI infrastructure platform supporting individual developers on a single machine (`Mode A`) through global regulated enterprises (`Mode B`/`C` and Sovereign Cells).
  2. **Uchuusen** company formation, legal incorporation, commercial managed hosting, professional services, support/SLA offerings, startup funding, and repository ownership migration are **strictly separate workstreams outside TEEP product/engineering scope**.
  3. Engineering and documentation **must not** transfer `https://github.com/nguywnben/tanpopo`, modify GitHub organizational ownership, introduce mandatory Uchuusen cloud calls, or imply that Uchuusen is currently an incorporated legal entity.

---

## 2. The Six Authoritative Product Pillars

| Pillar # | Pillar Name | Core Domain Footprint | End-User & Enterprise Outcome |
|---:|---|---|---|
| **1** | **Universal AI Gateway** | `DOM-01`, `DOM-02`, `DOM-03`, `DOM-21` | Drop-in native SDK compatibility (`OpenAI`, `Anthropic`, `Gemini`, `Batch`, `Files`, `Realtime`, `Image`, `Video`, `TTS`, `Transcription`, `OCR`) with zero silent downgrade, authenticated model discovery, and accurate capability/price provenance. |
| **2** | **Intelligent Routing and Resource Governance** | `DOM-04`, `DOM-05`, `DOM-06`, `DOM-07` | Simple routing presets to SLO/KV-cache affinity routing, retry-storm & noisy-neighbor bulkheads, bounded shadow/hedging, deterministic FinOps budgets/attribution/reconciliation, and tenant-isolated exact & semantic caching. |
| **3** | **Enterprise Security, Identity, and Governance** | `DOM-08`, `DOM-09`, `DOM-10`, `DOM-11`, `DOM-23` | Metadata-only tracing, pre-egress confidentiality/DLP gates, `OIDC`/`SAML`/`SCIM`/`WIF`, monotonic `ABAC`, Four-Eyes approvals, 3-tier KMS Vault, `GDPR` salt-shredding, `HPKE` debug capsules, sovereign cells, and `WORM` legal-hold archival. |
| **4** | **Agent Infrastructure** | `DOM-12`, `DOM-13`, `DOM-14`, `DOM-15`, `DOM-22` | Governed dual-stack `MCP` (`drift`, `shadow twin`, `HITL`, `OBO`, progressive tool search, `OpenAPI`/`stdio` bridges), official `A2A` interoperability, cross-plane causal lineage without double-counted spend, native prompts/evals, and caller-scoped RAG connectors. |
| **5** | **Extension and Marketplace Ecosystem** | `DOM-17`, `DOM-18`, `DOM-19`, `DOM-20` | `12` backend/declarative extension categories + `100%` host-rendered Astryx Declarative UI, `Go`/`Rust`/`TS` SDKs, curated signed Marketplace + Git/local/OCI/air-gap sources, In-App/Email/Telegram/ChatOps notifications, `< 90s` `[HYPOTHESIS]` onboarding, and `15` locales. |
| **6** | **Infrastructure Operations and Fleet Management** | `DOM-16`, `DOM-24`, `DOM-25`, `DOM-26` | Preflight, scheduled verified backups & isolated restore drills, metadata-only What-If, Blast-Radius previews, hermetic Chaos Studio, safe config rollback, secret-free GitOps & Solution Packs, offline-default Update/Advisories, and pull/courier Multi-Instance Fleet management. |

---

## 3. Eight Non-Negotiable Product & Business Boundaries

1. **AI Infrastructure, NOT a Foundation-Model Developer:** Tanpopo routes, secures, meters, evaluates, and governs foundation and open-weight models; it does not train or sell proprietary frontier weights.
2. **Agent Infrastructure, NOT a General-Purpose Agent Builder:** Tanpopo governs MCP tools, A2A agent communication, identity delegation, budgets, prompts, and lineage; it is not a low-code workflow canvas or autonomous consumer agent app.
3. **Governed RAG Connectors (`FEAT-133`), NOT a Native Vector Database or Document Ingestion Platform:** Tanpopo brokers caller-scoped, credential-isolated retrieval against external vector stores with provenance citations without embedding a document ETL pipeline or vector database engine inside Core (`REJ-004`).
4. **Gateway-Native Evaluation (`DEC-CAND-10=A`), NOT a Full Human-Annotation & Analytical SaaS Suite:** Tanpopo runs deterministic regression cassettes, structural checks, budget-capped shadow evaluations, and CI red-team hooks while exporting `OTel gen_ai.*` telemetry to optional external OLAP/annotation suites.
5. **Extensible Integrations, NOT Monolithic Core SDK Bloat:** Long-tail providers, neural guardrails, enterprise ticketing/SIEM sinks, and REST-to-MCP bridges ship as sandboxed `.tpkg` extensions rather than bloating the `CGO_ENABLED=0` Core binary.
6. **100% Self-Hosted Operation Without Mandatory Uchuusen Cloud Dependencies:** Every core and enterprise governance workflow works completely self-hosted, including air-gapped networks (`NFR-012`, `DEC-CAND-20=A`).
7. **Provider-Sanctioned Authentication & Interoperability Only:** Official adapters use commercial API keys, enterprise cloud IAM (`SigV4`, `Entra ID`, `Vertex WIF`), `mTLS`, and sanctioned `OAuth 2.1` flows.
8. **Zero Consumer-Subscription Pooling, Scraping, or Unauthorized Credential Reuse (`DEC-004`, `REJ-001`):** Tanpopo permanently prohibits pooling personal consumer chat subscriptions, browser cookies, or ToS-violating reverse proxies.

---

## 4. Established Design System, Localization & UX Invariants

- **Astryx Neutral Only (`ADR-0007`, `DEC-007`, `DEC-087`):** Built on `@astryxdesign/core` + `@astryxdesign/theme-neutral` with synchronized Light and Dark modes across `/setup`, `/login`, core workspaces, and host-rendered extension UIs (`DEC-CAND-17=A`).
- **Strict Visual Restraint:** Vertical sidebar navigation rail (never a horizontal browser-style top navigation bar), neutral active sidebar states (**zero orange active sidebar indicator**), **zero dotted badges or decorative dotted frames**, `Badge` reserved strictly for numeric counts, unframed semantic typographic status labels, neutral notification indicators, single `<h1>` per page, zero nested cards, and zero generic AI-generated dashboard clutter.
- **Responsive & Accessible:** `WCAG 2.2 AA` (`0` critical/serious `axe-core` violations), full keyboard and screen-reader operability, and `0` horizontal page overflow across `320`, `375`, `768`, `1024`, `1440`, and `1920` CSS px without `html`/`body` `overflow-x` clipping.
- **15-Language Offline Localization (`NFR-014`):** English (`en`) canonical default, automatic detection of supported browser/OS locales (`en`, `vi`, `ja`, `ko`, `zh-Hans`, `zh-Hant`, `de`, `fr`, `es`, `pt-BR`, `it`, `nl`, `pl`, `tr`, `id`), persistent manual override, and `100%` localized rendering across Console screens, declarative extension UIs, notifications, diagnostic codes, and regional date/number formatting (`PG-003` resolved).
