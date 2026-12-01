# 02 — System Context, Wire Planes, Trust Boundaries & Deployment Topologies

- **Document ID:** `TEEP-03-DOC-02`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Related ADRs & Rules:** [`ADR-CAND-12`](./12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), [`ADR-CAND-16`](./12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-22`](./12-ADR-REGISTER/ADR-CAND-22-DISTRIBUTED-BUDGET-LEASES-AND-RECONCILIATION.md), [`ADR-CAND-23`](./12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md), [`ADR-CAND-26B`](./12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md) · `DEC-CAND-14=A`, `19=A`, `20=A`, `BRULE-026`, `056`, `057`, `058`

---

## 1. Enterprise System Context & Four-Plane Wire Architecture

Tanpopo `v1.0.0` (`SCEN-E`) evolves the single `CGO_ENABLED=0` Go binary (`ADR-0001`) into a multi-plane Enterprise AI Infrastructure Platform while preserving strict authentication, authorization, and listener separation across **four logical wire planes** (`DEC-003`, `DEC-CAND-14=A`):

```mermaid
flowchart TB
    subgraph Callers["External & Internal Callers (Untrusted / Authenticated)"]
        SDK["App & Agent SDKs<br/>(OpenAI / Anthropic / Gemini / Native)"]
        MCPCli["IDE & Agentic Clients<br/>(MCP 2025 + 2026-07-28 / LF A2A v1.0)"]
        AdminUI["Human Operators & Reviewers<br/>(Tanpopo Design System Web Console / Browser)"]
        Automation["DevOps, CI/CD & IAM Sync<br/>(tanpopo CLI / Terraform / K8s Operator / SCIM)"]
    end

    subgraph Boundary["Tanpopo Trusted Host Boundary (CGO_ENABLED=0 Go 1.26 Binary)"]
        subgraph DPListeners["Data-Plane Listener (--listen :8080)"]
            P1["Plane 1: Unified & Multimodal AI Ingress<br/>(/v1/chat, responses, messages, files, batches, realtime, media, ocr, sts)"]
            P2["Plane 2: Provider-Native Passthrough<br/>(/native/{dialect}/* with method & query fidelity)"]
            P3["Plane 3: Agentic Mesh Ingress<br/>(/mcp + /.well-known/agent-card.json + LF A2A /message:send)"]
        end

        subgraph CPListeners["Control-Plane Listener (Shared :8080 or Isolated --admin-listen :8443)"]
            P4["Plane 4: Admin API, SCIM 2.0 & Embedded Console<br/>(/admin/v1/*, /scim/v2/*, TDS SPA)"]
        end

        Kernel["Core Security, Routing & FinOps Kernel<br/>(ConfigSnapshot + Monotonic ABAC + Uint128Pico Leases + Pre-Egress DLP)"]
        Sandbox["Extension Host Sandboxes<br/>(Tier-1 Declarative | Tier-2 wazero <=16MiB | Tier-3 OS-Isolated Sidecar)"]
        Egress["Mandatory Egress Mediation<br/>(BlindHostCredentialBroker + Pooled Keep-Alive + SSRFGuardDialer)"]
    end

    subgraph State["Persistence & Coordination Stores"]
        DB[("SQLite WAL (Mode A)<br/>or PostgreSQL 16 5-Role FORCE RLS (Mode B/C)")]
        VK[("Optional Valkey 8+<br/>(Pod Leases, Rate Bulkheads, Pub/Sub, Cache)")]
        Stage[("Encrypted Staging & WORM Sink<br/>(Local Quota Dir or S3/GCS/OCI Object Lock)")]
        KMS["Root Key Custody<br/>(Env KEK / Cloud KMS / Vault Transit / HSM)"]
    end

    subgraph Upstreams["External & Internal Upstream Targets (Zero Implicit Trust)"]
        LLMs["Commercial, Sovereign & On-Prem GPU Providers<br/>(OpenAI, Anthropic, Gemini, Bedrock, vLLM)"]
        Tools["Upstream MCP Servers, RAG Stores & A2A Peers"]
        FleetHub["Optional Enterprise Fleet Hub & Signed Feeds<br/>(.tpinventory / .tppromote / .tprevoke / TANPOPO-SA-*)"]
    end

    SDK --> P1 & P2
    MCPCli --> P3
    AdminUI & Automation --> P4
    P1 & P2 & P3 --> Kernel
    P4 --> Kernel
    Kernel <--> Sandbox
    Kernel --> Egress
    Kernel <--> DB & VK & Stage & KMS
    Egress --> LLMs & Tools
    P4 <--> FleetHub
```

### 1.1 Strict Plane & Network Listener Isolation Rules (`DEC-CAND-14=A`, `FND-019`)

| Wire Plane | Canonical Routes | Accepted Credentials (`AUTH-07`) | Listener Binding (`--listen` vs `--admin-listen`) | Security & Non-Disclosure Invariants |
|---|---|---|---|---|
| **Plane 1: Unified & Multimodal AI** | `/v1/chat/completions`, `/v1/responses`, `/v1/conversations`, `/v1/messages`, `/v1beta/models/*`, `/v1/embeddings`, `/v1/rerank`, `/v1/fim/completions`, `/v1/moderations`, `/v1/files`, `/v1/batches`, `/v1/realtime`, `/v1/images/*`, `/v1/audio/*`, `/v1/videos/*`, `/v1/ocr`, `/v1/models`, `/v1/sts/token` | `vk_tp_*` (`PROVIDER` plane Virtual Keys) or exchanged short-lived WIF JWTs (`/v1/sts/token`); Admin cookies/PATs/SAKs **rejected (`401`)**. | Bound on `--listen` (`data-plane` & `all` roles). | Enforces `CheckServingReady()`, `BRULE-026` pre-egress inspection, monotonic `ABAC`, and two-phase `Uint128Pico` budget admission before `1` upstream byte leaves host memory. |
| **Plane 2: Provider-Native Passthrough** | `/native/{dialect}/{upstreamPath}` (`GET`, `POST`, `DELETE` + allowlisted vendor query params such as Azure `?api-version=`) | `vk_tp_*` (`PROVIDER` plane); personal cookies/session tokens unconditionally stripped & rejected (`DEC-004`). | Bound on `--listen` (`data-plane` & `all` roles). | Remediates `FND-013` (`GET /v1/models`, `?api-version=`, Bedrock `/` prefix); runs identical governance, `BRULE-026` DLP, and `Uint128Pico` settlement as Plane 1. |
| **Plane 3: Agentic Mesh (`MCP` + `LF A2A`)** | `POST/GET/DELETE /mcp` (`2025-*` + `2026-07-28`), `/.well-known/agent-card.json`, `/message:send`, `/message:stream`, `/tasks/{id}`, `/tasks/{id}:cancel`, `/extendedAgentCard` | `vk_tp_*` (`MCP` or `A2A` plane explicitly required — `PG-012`) or `RFC 8693` OBO delegated tokens. | Bound on `--listen` (`data-plane` & `all` roles). | Enforces `MCP-Protocol-Version` / `-32020 HeaderMismatch`, `Origin` `403`, `SM-06` `HITL` parameter digests, `X-Tanpopo-Trace-Root` hop/tree-budget fences (`FEAT-087`), and clean LF `A2A v1.0.0` cutover (`ADR-CAND-26A`). |
| **Plane 4: Control Plane, SCIM & Console** | `/admin/v1/*`, `/scim/v2/*`, `/setup`, `/login`, embedded `Tanpopo Design System` (`TDS`) SPA | `__Host-tanpopo_session` + `X-CSRF-Token`, `pat_tp_*`, `sak_tp_*` (`TokenVerifier` wired, `FND-012`), or `scim_tp_*` (solely on `/scim/v2/*`); `vk_tp_*` **rejected (`401`)**. | Shared `--listen` by default in `Mode A`; physically isolated on `--admin-listen` (`TANPOPO_ADMIN_LISTEN_ADDR`) when configured (`FEAT-098`). | When `--admin-listen` is set, `--listen` returns a uniform non-disclosing `404` on `/admin/*`, `/scim/*`, `/setup`, and `/login`, has independent TLS cert/mTLS config, drains *after* `--listen` during shutdown, and `tanpopo doctor` verifies listener state `1:1` (`targeting FND-019`). |
| **Telemetry / Probe Plane** | `/healthz`, `/readyz`, `/metrics` | Loopback / bearer `--metrics-scrape-token` (`PG-009`) on `--metrics-listen` (`:9090`). | Dedicated `--metrics-listen` (`127.0.0.1:9090` default). | `/readyz` fails closed (`503`) if `CheckServingReady()` fails, `ADR-CAND-27` `WitnessTipAnchor` + tombstone replay is incomplete, or `0` Data-Plane nodes are alive in split clusters (`FND-014`). |

---

## 2. Trust Boundaries & Non-Bypassable Host Security Perimeters

Every byte traversing Tanpopo crosses **five explicit trust boundaries (`TB-01` .. `TB-05`)**:

1. **`TB-01` Caller Ingress Boundary:** All HTTP/1.1, HTTP/2, SSE, and WebSocket inputs are untrusted. Request body caps, header size limits, JSON depth limits, `Origin`/`X-CSRF-Token` validation, and plane-scoped credential authentication execute before tenant routing or payload parsing.
2. **`TB-02` Tenant Isolation Boundary (`Memory + Storage + Cache`):** Every transaction, cache key (`BRULE-021`), `StagingStore` chunk (`ADR-CAND-25`), `blob.Store` handle, rate-limit bucket, and audit chain is cryptographically or relationally bound to `(org_id, project_id)`. On PostgreSQL 16, all `3` runtime pools (`tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app`) run with `NOBYPASSRLS NOINHERIT` + `FORCE ROW LEVEL SECURITY` (`ADR-CAND-12`).
3. **`TB-03` Host-to-Extension Sandbox Boundary (`BRULE-044`):** Guest Tier-2 Wasm modules (`wazero`, `<= 16 MiB` default linear memory, `0` ambient filesystem/env/sockets) and Tier-3 OS-isolated sidecars (`FEAT-101`) are **mutually untrusted** with respect to host secrets and sibling tenants. Guests receive sanitized metadata/payload slices and logical `secret_slot` names only; raw credentials never enter guest memory.
4. **`TB-04` Pre-Egress Confidentiality & Network Perimeter (`BRULE-026`, `ARCH-008`, `ARCH-009`):** Outbound connections to LLM providers, `/v1/files` & batch sinks, external guardrail/eval APIs, vector stores, MCP servers, A2A peers, Git/OCI registries, and webhooks must pass: (a) complete in-boundary `BRULE-026` confidentiality/DLP inspection, (b) `SSRFGuardDialer` connect-time DNS resolution + IP pinning + `169.254.0.0/16` IMDS blocking, and (c) `BlindHostCredentialBroker` edge credential injection and response-error secret scrubbing.
5. **`TB-05` Multi-Instance Fleet & Offline Supply-Chain Boundary (`BRULE-046, 056, 057`):** Public Marketplace indexes, `.tpkg`/`.tpbundle` packages, Model Intelligence Packs, `TANPOPO-SA-*` advisories, and Fleet Hub `.tppromote`/`.tprevoke` envelopes are verified locally against pinned `Ed25519` trust roots and monotonic replay watermarks (`ADR-CAND-04`, `ADR-CAND-26B`). Compromise of an external registry or Fleet Hub never exposes spoke Vault `KEK`/`DEK` secrets.

---

## 3. Six Supported Deployment Topologies & Strict `BRULE-058` Separation

To serve solo developers (`PER-01`) and regulated global enterprises (`PER-03..10`) from a **single `Apache-2.0` codebase** (`DEC-CAND-01=A`), Tanpopo supports six explicit topologies without conflating **Single Clusters**, **Sovereign Regional Cells**, and **Multi-Instance Fleets** (`BRULE-058`):

| Topology | Target Scale & Persona | Binary Roles & Listener Layout | Storage, Coordination & KMS | Air-Gap / Partition / Failure Behavior |
|---|---|---|---|---|
| **1. `Mode A` — Zero-Daemon Standalone** | Solo self-hoster (`PER-01`), small team (`PER-02`), edge box (`<= 1,500 RPS` `[HYPOTHESIS]`, `NFR-002`) | `1` process: `tanpopo serve --role=all` (`0` Docker/K8s/Valkey/ClickHouse required; `REJ-003, 004`). | Embedded pure-Go `modernc.org/sqlite` (`WAL`, split reader pool + single writer + `5-10ms` batcher `ARCH-005`), local bounded `StagingStore` (`ADR-CAND-25`), env `KEK` or Vault Transit. | Guided `/setup` -> live stream in `< 90s` `[HYPOTHESIS]` (`FEAT-119`); `.tpop.enc` encrypted backups + local Tombstone Witness file (`ADR-CAND-27`). |
| **2. `Mode B` — Compact HA Compose** | Mid-market engineering org (`2–4` nodes, single region) | `2+` unified `--role=all` containers behind L4/L7 LB (`optional --admin-listen`). | Shared **PostgreSQL 16+** (`FORCE RLS`) + **Valkey 8+** (`primary + replica`), Cloud KMS or Vault Transit. | Survives single-node restart with `preStop` readiness fencing (`FEAT-036`) and `valkey_hold_checkpoints` recovery (`ARCH-013`). |
| **3. `Mode C` — Enterprise Split CP/DP HA** | High-throughput enterprise (`>= 10,000 RPS` across `4+` DP pods `[HYPOTHESIS]`, `NFR-001`, `10,000` orgs `NFR-009`) | Horizontally autoscaled `--role=data-plane` pods (public/VPC ingress; `0` `/admin` routes compiled onto router) + private `--role=control-plane` pods (`--admin-listen`). | HA **PostgreSQL 16+** (monthly range partitions + `tanpopo_definer` locators `ADR-CAND-12`) + **Valkey 8+ Sentinel/Cluster** + S3/GCS encrypted `StagingStore` & `WORM` Object Lock + Cloud KMS/HSM (`optional GOFIPS140=v1.0.0`). | DP pods serve hot path from lock-free `atomic.Pointer[ConfigSnapshot]` + conserved pod-slice budget leases (`ADR-CAND-22`); if CP pods restart, DP continues serving within freshness policy. |
| **4. `Mode D` — Zero-Egress Air-Gapped Enclave** | Defense, financial, healthcare, sovereign classified VPC (`NFR-012`, `DEC-CAND-20=A`) | Either `Mode A` (SQLite) or `Mode C` (internal PG16 + Valkey + private vLLM/NIM GPUs) with `--offline` (`Update/Advisory external feeds OFF by default`). | Internal SQLite or PG16 (`dual-engine .tpbundle import FEAT-111`), internal PKCS#11/Vault KMS, local/internal S3 `WORM` sink. | **`0` outbound DNS/TCP/HTTPS packets** to public internet: fonts, icons, `15` locales, Model Packs (`FEAT-018`), `.tpbundle` extensions, `TANPOPO-SA-*` advisories, and `.tppromote` couriers verify offline via `Ed25519`. |
| **5. `Mode E` — Sovereign Regional Cells (`FEAT-138`)** | Single global Enterprise with strict EU/US/APAC data-residency & `4h` WAN-partition survivability (`NFR-008`) | **Shared Enterprise Control Plane** publishing signed regional `ConfigSnapshot`s + **Autonomous Regional Data-Plane Cells** (`cell-eu-frankfurt`, `cell-us-east`, `cell-ap-tokyo`). | Each Regional Cell holds its **own jurisdiction-pinned local PG16/SQLite audit/settlement/staging store + regional Valkey + regional KMS `DEK`s** and a conserved **Regional Budget Lease Envelope** (`ADR-CAND-22`). | **`0` cross-region prompt, file, debug-capsule, or subject-PII replication.** During a `>= 4h` WAN partition from central CP, the cell transitions to `WAN_PARTITIONED_AUTONOMOUS` (`LC-21`), serving local traffic against its signed regional snapshot and pre-allocated regional budget slice (`failing closed 429 only if that cell's conserved slice exhausts`), then reconciles metadata deltas upon WAN recovery. |
| **6. `Mode F` — Multi-Instance Fleet (`FEAT-151..153`)** | Organizations operating independent `dev`, `staging`, `prod-us`, `prod-eu`, and `airgap-gov` Tanpopo installations (`DEC-CAND-19=A`, `ADR-CAND-26B`) | **1 Fleet Hub** (`Control-Plane governance coordinator`) + **`N` Autonomous Spoke Instances** (each spoke is a full `Mode A/B/C/D` installation with its own independent DB and Vault). | Hub stores spoke public keys, signed `.tpinventory` drift digests, promotion pipelines, and directive ack watermarks; **each spoke retains exclusive custody of its own Vault `KEK`/`DEK`s and secrets**. | Connected spokes poll Hub via outbound mTLS/`Ed25519` pull (`0` inbound firewall holes to spokes); air-gapped spokes exchange signed `.tpinventory`, `.tppromote`, and `.tprevoke` courier files with strict monotonic sequence replay protection (`BRULE-057`). |

### 3.1 Architectural Boundary Diagram: Cluster vs Sovereign Regional Cell vs Fleet Spoke (`BRULE-058`)

```mermaid
flowchart LR
    subgraph Cluster["1. Single Cluster (Mode B/C)"]
        CP1["CP Pods"] --- PG1[("Shared PG16 + Valkey + Vault KEK")]
        DP1["DP Pods"] --- PG1
    end

    subgraph Cells["2. Sovereign Regional Cells (Mode E / FEAT-138)"]
        ECP["Central Enterprise CP<br/>(Signed Policy & Budget Slices Only)"]
        CellEU["EU Cell (Frankfurt)<br/>Local DP + Local EU PG/Valkey + EU KMS<br/>(Survives 4h WAN Partition)"]
        CellUS["US Cell (Virginia)<br/>Local DP + Local US PG/Valkey + US KMS<br/>(Survives 4h WAN Partition)"]
        ECP -. "Signed Snapshot + Budget Lease<br/>(0 Prompt/PII Egress)" .-> CellEU & CellUS
    end

    subgraph Fleet["3. Multi-Instance Fleet (Mode F / FEAT-151..153)"]
        Hub["Fleet Hub<br/>(0 Spoke KEKs/DEKs)"]
        SpokeStg["Staging Instance<br/>(Independent DB + Vault)"]
        SpokeAir["Air-Gap Prod Instance<br/>(Independent DB + Vault)"]
        Hub -. "HTTPS Pull (.tppromote / .tprevoke)" .-> SpokeStg
        Hub -. "Signed Offline Courier USB/Diode" .-> SpokeAir
    end
```

---

## 4. Zero-Drop Rolling Lifecycle & Graceful Shutdown Choreography (`FEAT-036`, `RR-020`, `ADR-CAND-23`)

To eliminate RC9's observed `1 / 575` (`0.17%`) load-balancer race drop during rolling restarts (`RR-020`, `NFR-010`) and prevent false-green `0`-DP health (`FND-014`):
1. **SIGTERM / `preStop` Readiness Fencing Phase (`--prestop-wait`, default `5s`):** Immediately upon `SIGTERM`, `/readyz` flips atomically to `503 draining` and updates `cluster_nodes.state = 'MAINTENANCE_DRAINING'` while `--listen` **continues accepting new TCP/HTTP requests** throughout the load-balancer endpoint-propagation window (`fixing RR-020`).
2. **Bounded Turn & Stream Drain Phase (`--drain-timeout`, default `90s`, max `300s`):** In-flight HTTP, SSE, and batch turns `<= drain_timeout` run to `100%` completion and settle their `Uint128Pico` reservations cleanly before `--listen` closes; `--admin-listen` remains open until Data-Plane drain finishes (`DEC-CAND-14=A`).
3. **Long-Lived Session Drain Notice & Resumption (`> drain_timeout`):** Because `15–60m` `GOVERNED_BIDI_PROXY` voice sessions, stateful `/mcp` SSE streams, and `/traces/tail` connections can exceed any finite pod drain window, Tanpopo emits a structured protocol drain frame (`server.draining` / SSE `retry:` + `Last-Event-ID` / Valkey-persisted `Mcp-Session-Id` state) prior to deadline expiry so compliant clients reconnect seamlessly to sibling pods, while recording final `STOPPED_TOMBSTONED` rows in `cluster_nodes` (`resolving FND-014`).
