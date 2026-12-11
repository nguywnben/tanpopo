# 05 — Security, Privacy, Enterprise IAM, Cryptographic Custody & Containment Architecture

- **Document ID:** `TEEP-03-DOC-05`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture`
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** (All target ADRs carry status **`PROPOSED`** pending Founder & Coordinator review at `TEEP-03 — ARCHITECTURE REVIEW GATE`; `QA-005` remains incomplete; `GATE-REL-07` remains **`BLOCKED`**; `0` `FND-*`, `DEF-*`, `PG-*`, or `RR-*` historical defects are claimed closed).
- **Related Architecture Documents & Proposed ADRs:** [`00-ARCHITECTURE-INDEX`](./00-ARCHITECTURE-INDEX.md), [`02-SYSTEM-CONTEXT`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md), [`04-DATA-ARCHITECTURE`](./04-DATA-ARCHITECTURE-DUAL-ENGINE-STORAGE-AND-MIGRATIONS.md), [`06-FINOPS-ARITHMETIC`](./06-FINOPS-ARITHMETIC-ADMISSION-SETTLEMENT-AND-RECONCILIATION.md), [`09-EXTENSION-HOST`](./09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md), [`10-OBSERVABILITY-RESILIENCE-GITOPS-FLEET`](./10-OBSERVABILITY-RESILIENCE-GITOPS-BACKUP-AND-FLEET-ARCHITECTURE.md), [`00-ADR-INDEX`](./12-ADR-REGISTER/00-ADR-INDEX.md) ([`ADR-CAND-04`](./12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md), [`ADR-CAND-09`](./12-ADR-REGISTER/ADR-CAND-09-MONOTONIC-ABAC-AND-ROUTING-EXPRESSION-ENGINE.md), [`ADR-CAND-12`](./12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md), [`ADR-CAND-16`](./12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-21`](./12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md), [`ADR-CAND-23`](./12-ADR-REGISTER/ADR-CAND-23-REALTIME-TRANSPORT-ADMISSION-AND-DRAIN.md), [`ADR-CAND-24`](./12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md), [`ADR-CAND-25`](./12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26B`](./12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md), [`ADR-CAND-27`](./12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md)), and [`00-SPIKE-INDEX`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md).
- **Governed Domains, Enablers, Rules & Risks:** `DOM-08..11`, `DOM-21` (`FEAT-125..129` Async/Batch/Realtime/Media), `DOM-22` (`FEAT-130..133` Context/Memory/RAG/Vector), `DOM-23` (`FEAT-134..138` Privacy/HPKE/GDPR/PII/WORM/Sovereign Cells), `DOM-24` (`FEAT-139..142` Resilience/Chaos/What-If), `DOM-25` (`FEAT-143..148` Revisions/GitOps/Terraform/Operator/Packs), `DOM-26` (`FEAT-149..153` Fleet & Release Lifecycle) · `ARCH-004`, `ARCH-008..011`, `ARCH-014`, `ARCH-018` · `BRULE-003`, `008`, `010`, `025..039`, `043..047`, `051`, `053..057`, `060` · `DEC-CAND-01=A`, `13=A`, `14=A`, `17=A`, `19=A`, `20=A` · `NFR-003..005`, `007`, `011`, `012` · `FND-001`, `002`, `004`, `007..009`, `012..014`, `016`, `COND-PO-02`, `COND-PO-04`.

---

## 1. End-to-End Threat Model, Trust Boundaries & Seven Core Host Invariants (`BRULE-044`)

### 1.1 Adversary Classes & Architectural Defense-in-Depth

Tanpopo `v1.0.0` (`100%` `Apache-2.0`, `DEC-CAND-01=A`) assumes an adversarial enterprise environment where callers, third-party extensions, upstream MCP/A2A peers, and network resolvers are untrusted, and where even privileged Control-Plane `OPERATOR`s (`ACT-01`) or database backup readers must be cryptographically prevented from accessing tenant secrets or resurrecting erased subjects:

```mermaid
flowchart LR
    subgraph UntrustedIn["Untrusted Ingress (TB-01)"]
        Caller["SDKs, Browsers, SCIM, WIF JWTs"]
    end

    subgraph TrustedKernel["Tanpopo CGO_ENABLED=0 Go 1.26 Host Kernel"]
        AuthN["Plane-Isolated AuthN + Session/MFA/TokenVerifier + Monotonic ABAC (80ns AST)"]
        InDLP["Pre-Egress Confidentiality Gate (StagingStore + UTF-8 Holdback + Ephemeral PII Map)"]
        Guest["Untrusted Guest Sandboxes (TB-03: Tier-1 Decl | Tier-2 wazero <=16MiB | Tier-3 Sidecar)"]
        Broker["BlindHostCredentialBroker (Pooled Keep-Alive + SigV4/mTLS/WIF/OBO + Stream Scrub)"]
        SSRF["SSRFGuardDialer (Connect-Time IP Pinning + 169.254.0.0/16 IMDS Block + Metrics)"]
    end

    subgraph Custody["Cryptographic Custody & Immutable Witness Stores (TB-02 / TB-05)"]
        Vault["3-Tier Envelope Vault (KMS/HSM KEK -> Org DEK -> Project DEK + HPKE P-256)"]
        PG[("SQLite WAL / PG16 FORCE RLS (NOBYPASSRLS + tanpopo_definer)")]
        Witness[("Out-of-Band Tombstone Witness + 5D Matter-HPKE WORM Sink")]
    end

    Caller --> AuthN --> InDLP
    InDLP <--> Guest
    InDLP --> Broker --> SSRF
    AuthN & InDLP & Broker <--> Vault & PG & Witness
```

### 1.2 Seven Non-Overridable Core Host Invariants (`BRULE-044`)

Across all `12` backend/declarative extension capability categories (`PROVIDER_ADAPTER #1` .. `SOLUTION_PACK #12`, `REC-02B-04`) and host-rendered `ui_contributions`, no extension, tenant policy, or API flag can weaken these seven host-enforced kernel invariants:

| # | Core Host Invariant (`BRULE-044`) | Enforcing Go Kernel Package | Structural Enforcement Mechanism |
|---|---|---|---|
| **1** | **Zero Guest Access to Raw Vault Secrets** | `internal/security/broker` (`Tier 3`) | Guest modules receive opaque `secret_slot` handles only (`runtime.proto:160`); decryption, HTTP header injection, `AWS_SIGV4` signing, `mTLS` handshakes, and `RFC 8693` OBO exchange execute exclusively in host memory (`ARCH-008`). |
| **2** | **Zero Unguarded Outbound Sockets or Ambient Authority** | `internal/security/egress`, `internal/extension/wasm` | `wazero` exposes `0` WASI socket, filesystem, env, or wall-clock capabilities (`ARCH-014`); `100%` of host egress dials traverse `SSRFGuardDialer` (`ARCH-009`). |
| **3** | **Monotonic Hierarchical Policy & Residency Supremacy** | `internal/policy/engine`, `internal/routing/resolver` | `Enterprise -> Org -> OrgUnit -> Project -> Env -> Credential` evaluates `FORBID > PERMIT` (`BRULE-029`) and prunes non-compliant residency/ZDR/BAA targets *before* any custom `ROUTING_STRATEGY` scorer runs (`BRULE-013`). |
| **4** | **Immutable Zero-Float Financial Conservation** | `internal/pkg/fixedpoint`, `internal/finops/ledger` | Pre-request `Uint128Pico` holds, incurred-usage settlements (`BRULE-018`), and `trg_usage_settlements_immutable` execute strictly in host code (`0` extension write access to ledgers). |
| **5** | **Non-Bypassable `FORCE RLS` & `JCS` Audit Chains** | `internal/storage/postgres`, `internal/security/audit` | Runtime pools enforce `NOBYPASSRLS` + `SET LOCAL app.current_org_id` (`ADR-CAND-12`) and append `RFC 8785 JCS` SHA-256 hash links via `audit_chain_heads` (`ARCH-010`). |
| **6** | **Zero 3P JavaScript or Custom `<iframe>` on Console Origin** | `web/console`, `internal/extension/ui` | `DEC-CAND-17=A` / `REJ-002`: extension UI renders `100%` via host-owned First-Party **Tanpopo Design System (`TDS`, `src/ui/*`)** primitives and framework-independent `tanpopo.ui.v1` descriptors (`0` Astryx lock-in; `ADR-CAND-15`) under strict `Content-Security-Policy: script-src 'self'; frame-src 'none'` (`ARCH-018`). |
| **7** | **Mandatory `Delta-P` Consent & Instant Containment** | `internal/extension/installer`, `internal/security/killswitch` | Expanded permissions block auto-activation (`STAGED_PENDING_CONSENT`, `BRULE-047`); 4-tier emergency kill-switches & global quarantines preempt guest execution immediately (`BRULE-051`). |

---

## 2. Outbound Secret & Network Kernels (`BlindHostCredentialBroker` & `SSRFGuardDialer`)

### 2.1 `BlindHostCredentialBroker` & Pooled Epoch-Fenced Transports (`ARCH-004`, `ARCH-008`, `FND-013`)

Frozen RC9 (`[SOURCE_VERIFIED]`) preserves explicit `Config.PolicyResolver` wiring and `DEC-004` (`BRULE-003`) commercial-auth enforcement in `internal/security/broker/blind_broker.go`, **but** line `876` constructs a fresh `http.Transport{DisableKeepAlives: true}` on **every outbound request**, forcing repeated TCP + TLS handshakes under load, and leaves non-API-key auth modes incomplete (`FND-004`, `FND-013`). The proposed `v1.0.0` broker architecture (`[DESIGN_PROPOSAL]`) resolves both while strengthening isolation:

1. **Origin / Policy / Epoch-Keyed Keep-Alive & HTTP/2 Pool (`ARCH-004`):**
   - Connection pools are strictly partitioned by composite cache key `PoolKey = SHA256(org_id || ":" || connection_id || ":" || credential_version || ":" || tls_client_cert_fp || ":" || egress_policy_digest || ":" || canonical_origin)` (`MaxIdleConnsPerHost: 32`, `IdleConnTimeout: 90s`, HTTP/2 enabled).
   - **Zero Cross-Tenant / Cross-Connection Socket Sharing:** Two connections belonging to different organizations — or even two connections in the same organization with different credentials or CIDR policies — **never** share an `http.Transport` or underlying TCP/TLS socket.
   - **Immediate Eviction on Mutation:** Any `config_epoch` delta (`credential rotation`, `CIDR edit`, `connection disable/revoke`, `kill-switch`, `org DEK shred`) immediately evicts matching `PoolKey` entries and invokes `transport.CloseIdleConnections()` (`plus active stream context cancellation on emergency revoke`).
2. **Multi-Mode Host-Side Outbound Authentication (`FEAT-013`, `FEAT-079`, `FND-013`):**
   - **`HOST_BLIND_INJECT`:** Injects `Authorization` / `x-api-key` / vendor headers after verifying `RFC 8707` `bound_audience` origin match; strips all outbound `Cookie` headers (`DEC-004`) and scrubs raw secret substrings + canary tokens from upstream HTTP error bodies and SSE frames before guest or caller visibility.
   - **`HOST_CRYPTO_SIGN` (`AWS_SIGV4` Fix for `FND-013`):** Normalizes double-slash URI paths (`/model/...` on Bedrock), hashes streaming/multimodal payload chunks (`X-Amz-Content-Sha256`) over host `blob.Store` spliced bytes (`ARCH-017`), and computes `AWS4-HMAC-SHA256` signatures entirely inside Go host memory (`0` secret access key exposure to Wasm).
   - **Wired Outbound `WORKLOAD_IDENTITY` (`WIF`, `FND-004`):** Wires `WorkloadIdentityExchanger` in `cmd/tanpopo/serve.go` to exchange projected pod/instance tokens for short-lived AWS STS (`AssumeRoleWithWebIdentity`), GCP Vertex STS, and Azure Entra ID (`ClientAssertion`) bearer tokens cached with jittered pre-expiry refresh.
   - **`MTLS_HANDSHAKE`:** Unwraps `MTLS_CLIENT_CERT` (`secret_credentials`) exclusively inside the host `tls.Config.GetClientCertificate` callback pinned to the connection's `PoolKey`.
   - **Enterprise `OAUTH2` & `RFC 8693` On-Behalf-Of (`OBO`, `FEAT-079`, `BRULE-039`):** Singleflight token refresh coordinated via `oauth_token_leases`; for delegated MCP/RAG calls, exchanges the caller's verified identity token via `urn:ietf:params:oauth:grant-type:token-exchange` into a downstream-audience-restricted token cached per `(org_id, principal_id, mcp_server_id, scopes_hash)` rather than sharing an over-privileged service account across users.

### 2.2 `SSRFGuardDialer` Connect-Time IP Pinning, IMDS Fence & Telemetry (`ARCH-009`, `FND-016`)

Every outbound socket dial across Provider Connections, Model Discovery, OAuth/OIDC/SAML/JWKS, Webhooks, Notification Channels, OTLP Exporters (`--otlp-allowed-cidrs`, `PG-008`), Git/OCI Extension Sources, MCP HTTP Servers, and A2A Peers passes through `SSRFGuardDialer`:

1. **DNS-Rebinding-Immune Connect-Time Pinning:** Resolves hostname once via `net.Resolver`, validates **every** returned IPv4/IPv6 address against the target's policy, and dials the validated IP literal (`tcp4`/`tcp6`) directly with `tls.Config.ServerName` preserved (`0` second DNS lookup in `net.Dialer`).
2. **Unconditional Cloud IMDS & Loopback Fence:** Link-local and cloud metadata blocks (`169.254.0.0/16`, `169.254.169.254`, `fe80::/10`, `fd00:ec2::254`, `100.100.100.200`, multicast, and unspecified `0.0.0.0`/`::`) remain **unconditionally blocked (`100%` non-overridable)** even when an administrator enables `allow_private_ip = true` + explicit `allowed_cidrs` (`RFC 1918` / `fc00::/7`) for on-prem `vLLM`/`Ollama` GPUs or internal collectors. HTTP redirects (`301/302/307/308`) re-run full URL + `SSRFGuardDialer` validation per hop (or are disabled on POST inference calls).
3. **Structured Rejection Telemetry & Actionable Probe Diagnostics (`targeting FND-016` / `PG-013` / `RR-022`):** Every socket rejection increments bounded Prometheus counter `tanpopo_egress_ssrf_blocked_total{surface, reason}` (`reason IN ("imds_blocked", "private_ip_denied", "cidr_mismatch", "dns_lookup_failed", "redirect_denied")`), emits a rate-limited redacted `security_incidents` / `audit_events` record, and returns a structured, localized diagnostic error code in `/admin/v1/connections/{id}:probe` so `ProvidersPage` renders an explicit semantic `TDS` error `Banner` (`ADR-CAND-15`) instead of silent `HTTP 200 {"valid": false}` (`BRULE-004`).

---

## 3. Enterprise IAM, Workforce Federation, Secretless WIF & Monotonic Governance (`DOM-10`, `DOM-11`)

### 3.1 Decoupled `SYSTEM` Operators, Role-Separated Pools & Mandatory MFA (`FEAT-060`, `FND-002`, `FND-007`)

1. **`SYSTEM` Operator Decoupling, `tanpopo_cp_ops_app` Pool Isolation & Blind Login Locator ([`ADR-CAND-12`](./12-ADR-REGISTER/ADR-CAND-12-POSTGRES-FORCE-RLS-AND-OPERATOR-IDENTITY.md) `PROPOSED`):** Instance `OPERATOR` and `SECURITY_REVIEWER` principals persist with `scope_kind = 'SYSTEM', org_id IS NULL` (`eliminating the FND-007 org_1 FK deadlock reproduced in SPIKE-T03-02`), and execute database operations on a dedicated least-privilege `NOBYPASSRLS NOINHERIT` pool (`tanpopo_cp_ops_app`, strictly separated from `tanpopo_cp_tenant_app` and `tanpopo_dp_app` so tenant handlers can never spoof `app.*` GUCs to invoke operator `SECURITY DEFINER` counters). Unscoped `/login` email submission calls `tanpopo.tanpopo_lookup_login_candidates(email_hmac)` (`0.72 ms` at `10,000` orgs vs `2.41 s` in RC9 `[RUNTIME_VERIFIED_LINUX_EPHEMERAL_PG16]`), rendering a semantic `TDS` organization picker when one human belongs to multiple organizations while maintaining constant-time dummy Argon2id verification on unknown emails (`BRULE-030`).
2. **Cluster-Persistent Admin Sessions & Mandatory `SYSTEM` Operator MFA (`FEAT-060`):**
   - Browser sessions persist in `admin_sessions` (SQLite/PG16 authority + Valkey L1 read-through cache) protected by `__Host-tanpopo_session` (`Secure; HttpOnly; SameSite=Lax; Path=/`) and per-session `X-CSRF-Token`.
   - **Mandatory `SYSTEM` MFA & Step-Up:** `SYSTEM`-scope `OPERATOR` / `SECURITY_REVIEWER` accounts **unconditionally require** `Argon2id` (`m=64MiB, t=3, p=4`) + phishing-resistant **`W3C WebAuthn Level 2` Passkeys / `RFC 6238 TOTP`** MFA (`plus fresh <= 15m MFA step-up before KEK retirement, backup restore/drill, or Four-Eyes approvals`), while tenant organizations can enforce `require_local_mfa = true` (`BR-060-02`).

### 3.2 Wired Multi-Tenant `OIDC`, XML-DSig-Hardened `SAML 2.0` & `< 5s` `SCIM 2.0` (`FEAT-061`, `062`)

1. **Wired `OIDC` (`FND-004`):** Wires `internal/iam/oidc` into `cmd/tanpopo/serve.go` with per-org issuer discovery, `Authorization Code + PKCE S256`, sealed `state`/`nonce` session binding, and deterministic IdP `groups` claim mapping onto `(Scope, Role)` bindings (`never preselecting DEVELOPER`, `PG-001`).
2. **XML-DSig-Hardened `SAML 2.0` (`FEAT-061`):**
   - **XML Parser & Wrapping Hardening:** Pre-validates raw XML via Go `encoding/xml` token-stream scanner that unconditionally rejects `<!DOCTYPE>`, `<!ENTITY>`, processing instructions, and external DTDs (`0` XXE surface).
   - **Signature-Wrapping Immunity:** Enforces Strict Exclusive Canonicalization (`http://www.w3.org/2001/10/xml-exc-c14n#`), verifies `RSA-SHA256` / `ECDSA-SHA256` against pinned IdP X.509 certificates, requires the `<ds:Reference URI="#<AssertionID>">` to resolve to the **sole** `<saml:Assertion>` child of `<samlp:Response>` (rejecting duplicate IDs, XPath transforms, or unsigned sibling assertions), validates `Recipient == acs_url`, `Audience == sp_entity_id`, `[NotBefore - 60s, NotOnOrAfter + 60s]`, and records `AssertionID` in `saml_assertion_jti_seen` until `NotOnOrAfter` to block replay.
3. **`SCIM 2.0` Provisioning & `< 5.0 s` Cascading Offboarding (`FEAT-062`, `NFR-003`, `BRULE-028`):**
   - Exposes `/scim/v2/Users` and `/scim/v2/Groups` (`RFC 7643`/`7644`) authenticated via dedicated org-scoped `scim_tp_*` bearer tokens (`isolated onto --admin-listen when configured`).
   - **Immediate Cascading Revocation:** `PATCH /scim/v2/Users/{id}` with `active=false` (or `DELETE`) commits a single atomic transaction revoking the principal's `admin_sessions`, `pat_tp_*` tokens, personal `oauth_token_states`, and user-owned `vk_tp_*` keys, writes a JCS audit event, and publishes a high-priority Valkey `PRINCIPAL_REVOKE` event that evicts L1 caches and cancels active SSE, WebSocket, and MCP streams across all pods in `p99 < 5.0 s` (`[HYPOTHESIS]`, `NFR-003`) — `100%` orthogonal to active Legal Holds (`BRULE-033`).

### 3.3 Monotonic `6`-Level `ABAC` AST (`DEC-CAND-09`), Inbound `/v1/sts/token` `WIF`, Wired `TokenVerifier` & JCS Four-Eyes

| Subsystem | Target `v1.0.0` Design (`PROPOSED` ADRs & Verified Spikes) | Key Security Guarantees |
|---|---|---|
| **Monotonic `ABAC` Engine ([`ADR-CAND-09`](./12-ADR-REGISTER/ADR-CAND-09-MONOTONIC-ABAC-AND-ROUTING-EXPRESSION-ENGINE.md) `PROPOSED`)** | Pure-Go (`CGO_ENABLED=0`) compiled, Turing-incomplete typed AST evaluated across `Enterprise -> Org -> OrgUnit -> Project -> Env -> Credential`. Benchmarked in [`SPIKE-T03-05`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-05-POLICY-ENGINE-AND-POLYGLOT-WASM.md) at **`80 ns/op` (`0` heap allocs)** across all `6` hierarchy levels (`far below < 0.5 ms p99 [HYPOTHESIS]`). | Strict `FORBID > PERMIT` (`BRULE-029`); child reset reverts to parent ceiling; AST is statically inspectable for `What-If` (`FEAT-139`) and `Blast-Radius` (`FEAT-140`). |
| **Inbound `WIF` STS (`POST /v1/sts/token`, `FEAT-064`, `NFR-005`)** | Validates K8s ServiceAccount JWTs, `SPIFFE` JWT/X.509-SVIDs, and AWS/GCP/Azure/GitHub/GitLab OIDC tokens against `wif_trust_policies` (`issuer`, `aud`, `sub` pattern, compiled `ABAC` claim predicates) and issues short-lived (`<= 15m`) `st_tp_*` tokens (`0` static secrets in repos/pods). | Stale-while-revalidate JWKS cache (`max_stale = 24h` for existing valid `kid`s; `< 0.15 ms p95` `[HYPOTHESIS]` during `10m` IdP `503` outage; unknown `kid`s fail closed). |
| **Wired `sak_tp_*` / `pat_tp_*` `TokenVerifier` (`FEAT-065`, `FND-012`)** | Wires `ServerConfig.TokenVerifier` in `cmd/tanpopo/serve.go` (`fixing FND-004 / DEF-004 401 failures`) to verify `SHA-256` token digests against `admin_api_tokens`, enforcing mandatory `expires_at_ms`, CIDR allowlists, role-subset ceilings, and immediate `tombstone_witness_entries` fencing on revoke. | Restores `100%` authenticated Remote CLI (`tanpopo`), Terraform (`FEAT-145`), and GitOps (`FEAT-144`) parity (`BRULE-049`). |
| **JCS-Digest-Bound Four-Eyes (`FEAT-068`, `BRULE-031`, `LC-11`)** | Canonicalizes proposed before/after resource state via `RFC 8785 JCS` (`mutation_jcs_sha256`) + target `ETag`. Enforces `approver_principal_id != proposer_principal_id` across direct sessions, PATs (`owner_principal_id`), and SSO identities. | Blocks self-approval via secondary tokens (`403 four_eyes_self_approval_forbidden`); concurrent target edits fail safely into `EXPIRED_STALE_DIFF` (`409`). |

---

## 4. Cryptographic Custody, `GOFIPS140=v1.0.0`, `HPKE`, Streaming DLP, `5D` Legal Holds & Tombstone Witness (`DOM-09`, `DOM-21`, `DOM-22`, `DOM-23`)

### 4.1 Three-Tier Envelope Vault, Cloud KMS Wiring & Cluster `KEK` Retirement (`FEAT-059`, `FND-001`)

1. **Wired External KMS / HSM Root Providers (`FND-004`):** Wires `internal/security/vault/kms` in `cmd/tanpopo/serve.go` supporting `LOCAL_ENV`, `AWS_KMS`, `GCP_KMS`, `AZURE_KEY_VAULT`, `HASHICORP_VAULT_TRANSIT`, and `PKCS11` HSMs, plus per-organization BYOK KMS ARN/URI overrides (`wrapped_org_dek` bound to `AAD = "tanpopo:v1:org_dek:" + org_id + ":" + kek_key_id`).
2. **Exact `<kek_id>=<key_material>` Previous-Key Parsing (`fixing FND-001`):** Replaces RC9's hardcoded `"kek_prev_0"` label in `cmd/tanpopo/serve.go:359` with structured comma-separated `<kek_id>=<base64_or_hex>` parsing (e.g., `TANPOPO_MASTER_KEY_PREVIOUS="kek_v1=<b64>,kek_v0=<b64>"`), preserving exact `kek_key_id` AAD unwrap fidelity across multi-generation rotations.
3. **RLS-Safe `KEK` Retirement & Cluster-Wide RAM Scrub (`SPIKE-T03-01`, `NFR-011`, `BRULE-032`):**
   - `RetireMasterKEK` transitions `vault_kek_registry.state` to `DECRYPT_ONLY_REWRAPPING` (blocking concurrent `org_encryption_keys` inserts via `trg_org_dek_kek_active` -> `SQLSTATE 23514`), invokes `tanpopo_count_kek_dependents(kek_id)` (`owned by tanpopo_definer`), and deterministically returns `HTTP 409 org_deks_not_rewrapped` whenever `count >= 1` (`count == 2` verified in `SPIKE-T03-01`).
   - Once `count == 0` and Four-Eyes approval is verified (`BRULE-031`), it commits `RETIRED_SCRUBBED`, publishes Valkey `KEY_RETIRE`, zeroes retired `KEK` byte slices via `clear(kekBytes)` across all CP/DP nodes, and verifies removal in `cluster_nodes.loaded_kek_ids_json` within `p99 < 5.0 s` (`[HYPOTHESIS]`).

### 4.2 Go 1.26 `GOFIPS140=v1.0.0` Cryptographic Build & Runtime Profile ([`ADR-CAND-16`](./12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md) `PROPOSED`, `SPIKE-T03-06`)

Empirical testing in [`SPIKE-T03-06`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-06-FIPS140-HPKE-STREAM-DLP-LEGAL-HOLD.md) (`Go 1.26.0`, `CGO_ENABLED=0 GOFIPS140=v1.0.0` `[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`; native macOS/Windows `GOFIPS140` execution `[UNVERIFIED]` in `TEEP-03`) revealed a critical distinction between `GODEBUG=fips140=on` and strict `GODEBUG=fips140=only`:

| Primitive / Subsystem | `GODEBUG=fips140=on` (FIPS Module Active) | `GODEBUG=fips140=only` (Strict Non-Approved Rejection) | Target `v1.0.0` Cryptographic Design (`ADR-CAND-16` `PROPOSED`) |
|---|---|---|---|
| **Vault `AES-256-GCM` Envelopes** | `PASS` (both caller IV & random IV) | **Caller-IV `GCM.Seal` REJECTED**; **`cipher.NewGCMWithRandomNonce` PASS** | Migrate all new `AES-256-GCM` encryption calls (`Vault`, `StagingStore`, `Cache`, `conversation_threads`) to **`cipher.NewGCMWithRandomNonce`** (`12`-byte module-generated random nonce prepended to ciphertext; backward-compatible `Open` retained for legacy rows). |
| **Manifest, Audit Seal & Courier Signatures** | `Ed25519` (`FIPS 186-5`) & `ECDSA P-256` **`PASS`** | `Ed25519` (`FIPS 186-5`) & `ECDSA P-256` **`PASS`** | Standardize on **`Ed25519`** (`FIPS 186-5` approved in Go 1.26 `GOFIPS140=v1.0.0`) and `ECDSA P-256` with zero C/OpenSSL dependencies (`CGO_ENABLED=0`). |
| **`HPKE` Capsules (`FEAT-134`, `137`)** | `DHKEM(P-256)` & `ML-KEM-768+P-256` & `X25519` **`PASS`** | `X25519` rejected; stdlib `crypto/hpke` internal sequence-nonce `GCM.Seal` rejected | Default to stdlib `crypto/hpke` **`DHKEM(P-256, HKDF-SHA256) + HKDF-SHA256 + AES-256-GCM`** (with optional PQ hybrid **`ML-KEM-768+P-256`**) under standard & `fips140=on` builds; provide direct **`ECDH(P-256) + HKDF-SHA256 + NewGCMWithRandomNonce`** envelope mode when `fips140=only` is enforced. |
| **Local Password Hashing** | `Argon2id` (`OIDC/SAML/WebAuthn` recommended in FIPS) | `Argon2id` non-FIPS (`PBKDF2-HMAC-SHA256` FIPS-approved) | Support `PBKDF2-HMAC-SHA256` (`>= 600,000` iterations) + mandatory `OIDC`/`SAML`/`WebAuthn` policy under strict `fips140=only`, keeping `Argon2id` default otherwise. |

### 4.3 `crypto/hpke` Failure Flight Recorder (`DOM-23`, `FEAT-134`, `DEC-CAND-13=A`, `LC-13`)

- **Metadata-Only Default (`BRULE-025`):** Debug capture is **disabled by default** (`0` prompt/completion bytes persisted).
- **Primary Recipient-Key Mode (`HPKE`):** Project owners register an offline public key (`DHKEM P-256` or `ML-KEM-768+P-256`, pinned in the `JCS` audit chain; private key never touches Tanpopo). On matching failure predicates (e.g., `http_status >= 500` or adapter normalization error) within configured sampling `%` and `<= 256 KiB` cap: **(1)** `BlindHostCredentialBroker` scrubs all header/body secrets, **(2)** host seals payload in RAM via `hpke.Seal` (`AAD = "tanpopo:hpke:debug:v1:" + org_id + ":" + project_id + ":" + request_id`), **(3)** zeroes plaintext buffers (`clear(buf)`), and **(4)** stores `hpke_debug_capsules` until TTL (`default 24h, max 72h`). *(Optional Vault Project-DEK session mode requires Four-Eyes `FEAT-068`, `<= 1h` TTL, and persistent Console warning banner.)*
- **Explicit Threat-Model Boundary:** UI and docs state clearly that `HPKE` capsules protect against post-capture DB, backup, or `OPERATOR` inspection at rest, **not** against live root/RAM compromise of an active Data-Plane host during request flight (`BRULE-025`).

### 4.4 Pre-Egress Confidentiality Gate, UTF-8 Rune-Safe Streaming Holdback & Reversible PII (`DOM-09`, `DOM-21`, `DOM-22`, `DOM-23`, `BRULE-026`, `027`)

```mermaid
sequenceDiagram
    participant Client as "Caller SDK"
    participant Gate as "In-Boundary Confidentiality Gate (internal/guardrail)"
    participant Map as "Ephemeral Request RAM PII Map (<PERSON_01>)"
    participant Broker as "BlindHostCredentialBroker + SSRFGuardDialer"
    participant Up as "External Provider / MCP / RAG / Eval Sink"

    Client->>Gate: Request / Staged File / Stream Frame
    Gate->>Gate: Complete MIME + Secret + PII + GlassWorm + Residency Check IN-BOUNDARY
    alt Policy Violation or Uninspectable Binary/Direct Mode
        Gate-->>Client: HTTP 403 / 422 Blocked (0 Outbound Bytes Sent to Up!)
    else Clean or Reversible PII Tokenization Enabled (FEAT-136)
        Gate->>Map: Replace PII with <PERSON_01> in RAM (0 DB/Valkey/Log Writes)
        Gate->>Broker: Sanitized Payload
        Broker->>Up: Guarded Outbound Stream
        Up-->>Gate: SSE Chunks (may split 4-byte UTF-8 runes or secrets/tokens)
        Gate->>Gate: Buffer UTF-8 Rune-Safe Sliding Holdback Window (SPIKE-T03-06: 0-byte leak)
        Gate->>Map: Rehydrate <PERSON_01> -> Original Value Inline
        Gate-->>Client: Valid UTF-8 Flushed Chunk
        Gate->>Map: Stream EOF -> clear(map) & clear(holdbackBuf)
    end
```

- **Verified Streaming Holdback (`SPIKE-T03-06`):** `RuneSafeHoldbackScanner` holds back `W = max_detector_lookbehind + utf8.UTFMax` bytes aligned backward to the nearest complete UTF-8 rune starter byte (`!utf8.RuneStart` continuation bytes stay buffered), guaranteeing **`0` corrupted multi-byte characters** and **`0` leaked bytes** even when an API key or `<ENTITY_01>` tag splits mid-chunk across arbitrary network packet boundaries.
- **Universal Surface Coverage (`BRULE-026`, [`ADR-CAND-25`](./12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md) `PROPOSED`):** Enforced before `1` byte exits to external LLMs, `/v1/files` (`UPLOADING_STAGED -> DLP_SCANNING -> READY` in `tenant_staged_files` + `64 KiB` chunked `AES-256-GCM` `StagingStore`; `upload-then-delete` strictly prohibited), `/v1/batches`, `/v1/ocr`, external 3P guardrail SaaS (`FEAT-056`), semantic-cache/RAG embedding & vector stores (`FEAT-045, 133`), MCP tools (`FEAT-080..082`), and A2A peers (`FEAT-083..087`). Uninspectable modalities or `DIRECT_EPHEMERAL_BROKER` sessions under inline DLP policies fail closed (`422`/`403`) with `0` outbound bytes.

### 4.5 `5D` Scoped `WORM` Legal-Hold Adapter, `psu_*` Salt-Shredding & Out-of-Band Tombstone Witness (`DOM-23`, `ADR-CAND-24`, `ADR-CAND-27`)

To satisfy `BRULE-033`, `BRULE-055`, `NFR-007`, and `COND-PO-02` without blanket erasure denial or PITR backup resurrection (`TENS-T03-02`, empirically validated in [`SPIKE-T03-06`](./13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-06-FIPS140-HPKE-STREAM-DLP-LEGAL-HOLD.md)):

1. **`5D` Scoped `WORM` Legal Hold Decoupled from Operational `Org DEK`s ([`ADR-CAND-24`](./12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md) `PROPOSED`, `FEAT-137`, `LC-12`):**
   - Placement and release both require **Four-Eyes dual custody (`proposer != approver`)** and `5` mandatory scope dimensions: `(1) matter_id & legal citation, (2) custodian psu_* IDs, (3) project_ids / org_unit_ids, (4) record_classes, and (5) [window_from_ms, window_to_ms] + periodic review deadline` (`[REGULATORY_ASSUMPTION]`).
   - **Matter-HPKE Key Independence:** Covered records are sealed under the **Matter Compliance Public Key (`HPKE DHKEM P-256`)** and written to an append-only `WORM` sink (`S3/GCS Object Lock` in `Mode C`; `Ed25519`-chained immutable local witness archive in `Mode A`/`D`). Because the `WORM` archive does **not** depend on the mutable operational `Org DEK`, non-held projects and unrelated subjects in the same organization can be deleted/shredded freely, and tenant offboarding enters `OFFBOARDING_SCOPED_HOLD_RETAINED` (`fencing 100% of live access immediately while preserving only scoped Matter-HPKE objects`).
2. **Per-`(Org, Project, Subject)` `psu_*` Pseudonymization & Salt-Shredding (`FEAT-135`, `NFR-007`):**
   - Data-plane requests carrying an end-user identifier resolve `psu_token = "psu_" + Hex(HMAC-SHA256(subject_salt, raw_subject_id))[0:32]` via `subject_privacy_salts` (`Project-DEK` wrapped via `cipher.NewGCMWithRandomNonce`). Only `psu_token` is ever written to `audit_events`, `usage_settlements`, or `request_traces_meta`.
   - `DELETE /admin/v1/privacy/subjects/{id}` checks active `LC-12` holds for **that specific custodian only** (`returning 409 subject_under_legal_hold naming matter_id ONLY when matched`). Otherwise, it deletes the subject's `subject_privacy_salts` row and appends a `SUBJECT_SALT` tombstone — rendering historical `psu_*` tokens cryptographically un-linkable in `< 15 s` (`[HYPOTHESIS]`) with **`0` bytes mutated in `audit_events` (`100%` `VerifyAuditChain` pass) and `0` change to financial totals**.
3. **Hardened Out-of-Band Tombstone Witness & Independent `WitnessTipAnchor` ([`ADR-CAND-27`](./12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) `PROPOSED`, `BRULE-055`, `COND-PO-02`):**
   - **Why In-DB Tombstones & Un-Anchored Logs Fail (`TENS-T03-02`, `Finding 3`):** Restoring a `T - 24h` backup erases in-DB tombstones, and a naive external log without an independent freshness anchor can be rolled back to a cryptographically valid-but-stale prefix (`e.g., seq 1..15` when `42` erasures occurred).
   - **3-Step Split-Transaction Crash-Safe Commit & Co-Signed Key Lineage:** (1) Short local staging TX (`< 2 ms`, `0` network I/O) validates tenant/RBAC/Four-Eyes/Legal-Hold/fence preconditions (`0` sequence consumed on failure), acquires Terminal Leaf Lock Level `7` (`pg_advisory_xact_lock(7482910455182901)` / SQLite `BEGIN IMMEDIATE`), signs & verifies `RFC 8785 JCS`, allocates `witness_seq = N`, and commits `PREPARED_PENDING_WITNESS` (releasing the DB lock); (2) Zero-DB-lock conditional `PUT` (`If-None-Match: "*"`) writes PII-free `witness/{N}.jcs.json` and advances an **independent monotonic `WitnessTipAnchorPort`** (`KMS/Vault/DR-bucket/Fleet anchor`); (3) Row-scoped idempotent local finalization marks `APPLIED_AND_SYNCED` (`key rotations require co-signed WITNESS_KEY_ROTATED entries`).
   - **Fail-Closed Pre-Readiness Verification & Explicit `Mode A/D` Physical Boundaries (`BRULE-035`):** Before `CheckServingReady()` opens `/readyz`, `VerifyAndReplayWitness` rejects missing freshness anchors (`ERR_MISSING_WITNESS_FRESHNESS_ANCHOR`), stale-prefix rollbacks (`ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR`), sequence gaps, split forks, and un-cosigned keys (`verified in SPIKE-T03-06`), and replays any crash-interrupted or post-backup tombstones idempotently (`0` break-glass flags). Standalone `Mode A` local-only witness (`MODE_A_LOCAL_NON_BYZANTINE_WITNESS`) explicitly discloses that single-disk paths protect accidental DB restores but cannot defeat full-VM disk-snapshot reverts or root tampering without an off-host witness/anchor, `Mode D` air-gap requires separate internal `WORM`/HSM admin fault domains, and static-`KEK` cold archives track `pending_kek_rotation_obligation` (`COND-PO-02`).

---

## 5. Single-TX Atomic 4-Tier Emergency Containment (`FEAT-058`, `FND-008`, `NFR-003`)

To remediate `FND-008` (`extensions.go:817-864` two-transaction split and missing Valkey broadcast `[SOURCE_VERIFIED]`) and `FND-009` (`duplicate outbox rows`):

```mermaid
sequenceDiagram
    participant Sec as "OPERATOR / SECURITY_REVIEWER"
    participant CP as "Control Plane (Single ACID TX)"
    participant DB as "SQLite WAL / PG16 (Canonical Lock Order)"
    participant VK as "Valkey Pub/Sub (Layer-1 Broadcast)"
    participant DP as "All Data-Plane Pods (Active Stream Registry)"

    Sec->>CP: Trigger Kill-Switch / Global Extension Quarantine (Reason >= 5 chars)
    CP->>DB: BEGIN TX (0 Blast-Radius Traversal Wait per BRULE-051)
    CP->>DB: 1. Lock & Update extension_installations (QUARANTINED) / emergency_kill_switches (ACTIVE)
    CP->>DB: 2. Insert config_changelog (emergency=TRUE) -> new config_epoch
    CP->>DB: 3. Lock audit_chain_heads & Append JCS audit_events
    CP->>DB: 4. Insert SINGLE deduplicated webhook_event_outbox row (FND-009)
    CP->>DB: COMMIT
    CP->>VK: PUBLISH tanpopo:emergency:v1 (epoch, level, target_id, abort_streams=true)
    VK-->>DP: Sub-millisecond Push (< 5.0s p99 End-to-End Stream Severance, NFR-003)
    DP->>DP: Atomic Snapshot Fence + CloseIdleConnections() + Cancel Active SSE/WS/MCP Contexts
    DP->>DP: Emit Deterministic Error Frame & Settle Incurred Pre-Abort Usage (BRULE-018)
```

1. **Four Containment Tiers:** `VIRTUAL_KEY`, `PROVIDER_CONNECTION`, `EXTENSION_INSTALLATION` (global across all orgs), and `PROJECT_OR_ORG_FREEZE` (`100%` available even when scoped `LC-12` Legal Holds are active, `BRULE-033`).
2. **Quarantine Stickiness (`DEF-082` Preserved):** Clearing an `EXTENSION_INSTALLATION` kill-switch transitions `emergency_kill_switches.active = FALSE` while keeping `extension_installations.state = 'QUARANTINED'` until an authorized administrator performs an explicit unquarantine + re-enable review (`LC-18`).
