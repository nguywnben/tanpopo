# ADR-CAND-26B — Pull-Based & Signed-Courier Multi-Instance Fleet Governance Without Hub Possession of Spoke Root Secrets

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-26B` |
| **Upstream Decision ID** | `DEC-CAND-26` *(Parent Technical Decision ID, decomposed into `ADR-CAND-26A` & `ADR-CAND-26B` — implementing locked Strategic Decision `DEC-CAND-19=A`)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-11-29` *(ratified `2026-12-01` via `DEC-100`)* |
| **Mission / Branch** | `TEEP-03` (reconciled at `TEEP-04` intake on `develop` per `DEC-100`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-138`, `FEAT-151`, `FEAT-152`, `FEAT-153` *(plus offline courier parity with `FEAT-111`, `FEAT-149`, `FEAT-150`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-006`, `ARCH-008`, `ARCH-009`, `ARCH-012`, `ARCH-015` · `LC-20`, `LC-21`, `LC-22` |
| **Impacted NFRs** | `NFR-003` (Connected emergency directive speed), `NFR-008` (Regional cell distinction), `NFR-012` (`0` unsolicited air-gap egress), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `FND-018`, `COND-PO-05`, `REJ-003`, `REJ-004` |
| **Preserved Business Rules** | `BRULE-029`, `BRULE-031`, `BRULE-046`, `BRULE-054`, `BRULE-056`, `BRULE-057`, `BRULE-058` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]`)
In frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`), each Tanpopo installation operates strictly as an isolated island:
1. **No Multi-Instance Fleet Plane:** Spoke enrollment, cross-instance inventory/drift reporting (`FEAT-151`), staged `dev -> staging -> prod` promotion pipelines (`FEAT-152`), and fleet-wide emergency revocation/quarantine directives (`FEAT-153`) do not exist in RC9 (`[SOURCE_VERIFIED]`).
2. **SQLite-Only `.tpbundle` Air-Gap Courier:** `internal/cli/bundle/bundle.go:33-53` (`[SOURCE_VERIFIED]`) defines `tanpopo:airgap-bundle:v1\x00` `Ed25519`-signed `.tpbundle` extension archives, but `import.go` supports SQLite only (`NFR-012` baseline) and lacks spoke-targeted anti-replay sequence watermarks, declarative secret-free config promotion, and signed spoke acknowledgment receipts.

### 1.2 Locked `DEC-CAND-19=A`, `BRULE-057` & `BRULE-058` Security Boundaries
1. **Zero Hub Custody of Spoke Root Secrets (`DEC-CAND-19=A`, `BRULE-057`):** A Fleet Hub must **never** store unrestricted spoke `ORG_OWNER` credentials, spoke database passwords, or spoke Vault `KEK`/`DEK`/provider secrets. Compromise of the Fleet Hub must never expose spoke plaintext secrets or allow silent weakening of spoke residency/trust ceilings.
2. **Pull & Signed-Courier Parity (`NFR-012`):** Connected spokes initiate outbound HTTPS connections to the Hub (`0` inbound firewall ports opened into production or sovereign enclaves), while air-gapped `Mode D` spokes exchange identical cryptographically signed `.tpinventory`, `.tppromote`, and `.tprevoke` courier artifacts over physical media / data diodes.
3. **Strict Architectural Separation (`BRULE-058`):** Fleet Management (`Mode F`: independent `dev`, `staging`, `prod-us`, `airgap-gov` installations with separate databases and separate Vault `KEK`s) is never conflated with a **Single Cluster** (`Mode B/C`: shared DB + Valkey) or **Sovereign Regional Cells** (`Mode E` / `FEAT-138`: jurisdiction-pinned regional Data Planes under one enterprise Control Plane).

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Central Push Hub Holding Spoke `ORG_OWNER` API Keys | Option 2: Cross-Environment Database / Vault `KEK` Replication | Option 3: Unbound Git-Pull Sync Without Spoke Identity or Anti-Replay Watermarks | **Option 4 (`PROPOSED`): Spoke-Generated `Ed25519` Pull Enrollment + Audience- & Sequence-Bound `JCS` Envelopes (`.tpinventory`, `.tppromote`, `.tprevoke`) + Spoke Monotonic Ceiling Intersection** |
|---|---|---|---|---|
| **Blast-Radius & Secret Custody (`DEC-CAND-19=A`, `BRULE-057`)** | **Violates `DEC-CAND-19=A`:** Hub breach compromises root admin & Vault secrets across every production spoke. | **Violates `BRULE-058`:** `staging` or Hub breach compromises `prod` `KEK`s and tenant isolation. | No Hub secret custody, but vulnerable to replay, downgrade, and cross-spoke bundle substitution attacks. | **Zero Spoke Secret Exposure + Replay/Substitution Immunity:** Spoke private key and Vault `KEK`/`DEK`s never leave the spoke; Hub envelopes bind `(fleet_id, spoke_id, stream_kind, monotonic_seq, expires_at_ms)`. |
| **Air-Gap & Firewall Posture (`NFR-012`)** | Fails: requires inbound network reachability from Hub into classified/prod VPCs; `0` air-gap support. | Fails air-gap (`requires continuous DB network link`). | Requires Git mirror inside air-gap; lacks signed spoke ack receipts back to Hub. | **Identical Wire & Offline Courier Envelope:** Exact same signed `JCS` objects travel over outbound HTTPS pull (`connected`) or `.tpinventory`/`.tppromote`/`.tprevoke` files (`air-gapped`). |
| **Sovereign Policy Integrity (`BRULE-029`)** | Hub admin API key can overwrite any spoke policy arbitrarily. | Overwrites spoke rows directly. | Git commit can accidentally overwrite regional `EU-only` residency rules. | **Spoke Local Constitution Supremacy:** Spoke intersects incoming Hub promotions/directives against its local pinned `SpokeConstitution` (`FORBID > PERMIT`; Hub cannot widen residency/trust floors). |
| **Dual-DB & `CGO_ENABLED=0` (`NFR-017`)** | Portable. | Engine-coupled. | Portable. | **100% Portable (`SQLite WAL` <-> `PostgreSQL 16`):** Extends dual-engine import to `.tpbundle`, `.tppromote`, and `.tprevoke` (`remediating NFR-012 PG gap`). |
| **`Apache-2.0` Licensing (`NFR-018`)** | Clean. | Clean. | Clean. | **Clean (`100%` Go stdlib `crypto/ed25519`, `crypto/tls`, `klauspost/compress/zstd` `Apache-2.0`/`BSD`).** |
| **Operational Visibility (`LC-22`)** | Binary reachable/timeout only. | Replication lag only. | Hub cannot tell whether an air-gapped spoke actually applied an emergency revoke! | **Explicit `LC-22` State Machine:** Hub surfaces `ENROLLED_HEALTHY`, `DRIFT_DETECTED`, `DELAYED_HEARTBEAT`, `OFFLINE_AIRGAPPED`, `DIRECTIVE_PENDING_ACK`, `DIRECTIVE_ACKED`, and `IDENTITY_REVOKED`. |

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **`SPIKE-T03-06` — Fleet Courier Protocol, Anti-Replay Watermarks & Cross-Spoke Substitution Defense ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md)):**
   - Empirically verified in `SPIKE-T03-06` (`spike06_security_fips_privacy_courier.json`, `[RUNTIME_VERIFIED_IN_PROCESS_MODEL]`; live multi-instance Hub `<->` Spoke mTLS/courier network integration remains `[UNVERIFIED]` in `TEEP-03` until `Wave W5`/`W6`):
     1. **Replay Rejection (`fleet_courier_replay_error: "replay_sequence_rejected"`):** Persisting `(fleet_id, spoke_id, stream_kind, last_applied_seq)` in `fleet_directive_watermarks` rejected `100%` of replayed or out-of-order lower-sequence `.tppromote` and `.tprevoke` envelopes (`seq <= last_applied_seq`).
     2. **Cross-Spoke Substitution Rejection (`fleet_courier_cross_spoke_aud_error: "cross_spoke_audience_mismatch"`):** A cryptographically valid Hub-signed `.tppromote` envelope targeting one spoke was deterministically rejected when imported onto a different `spoke_id` (`spoke_id` mismatch in signed `RFC 8785 JCS` header).
     3. **`[DESIGN_PROPOSAL]` Local Ceiling & Secret-Free Conformance Invariants (`BRULE-029`, `054`, `057`):** Spoke `MonotonicConstitutionGate` rejects any Hub `.tppromote` widening local residency/policy ceilings (`ErrSpokeConstitutionViolation`, while accepting emergency `.tprevoke` `FORBID` narrowing), and `.tppromote` carries `ADR-CAND-21` `SecretSlotRef` descriptors + `tanpopo.lock` `@sha256` digests only (`0` Vault ciphertext or plaintext secrets).
2. **Supply-Chain & Update Framework Principles (`Primary Standards`):**
   - **The Update Framework (`TUF` Specification `v1.0.31`, Linux Foundation / CNCF) & `RFC 8785` (`JCS`):** Separate signing roles (`hub-promotion-signer` vs `hub-emergency-revoke-signer`), explicit `expires_at_ms` freeze-attack detection, target-audience binding, and monotonic sequence numbers prevent replay, freeze, and mix-and-match attacks across connected and air-gapped links.

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We select **Option 4**: a **Zero-Shared-Secret Fleet Governance Protocol** unifying outbound HTTPS pull synchronization and offline signed courier files (`.tpinventory`, `.tppromote`, `.tprevoke`).

### 4.1 Spoke Enrollment & Asymmetric Trust Bootstrap (`LC-22`)
1. **Hub Enrollment Token Minting:** A Fleet Administrator on the Hub creates a spoke registration slot (`spk_<26_base32>`, environment tier `DEV | STAGING | PROD | AIRGAP`, connectivity mode `CONNECTED_PULL | OFFLINE_COURIER`) and exports a short-lived single-use enrollment bundle containing the Hub's pinned `Ed25519` Trust Root Public Keys (`hub_root_pub`, `hub_promote_pub`, `hub_revoke_pub`) + a one-time `enroll_token` (`TTL <= 1h`).
2. **Spoke-Local Key Generation:** Running `tanpopo fleet enroll` on the spoke generates an **`Ed25519` Spoke Identity Keypair *inside* the spoke's own Vault** (private key sealed under the spoke's local `Master KEK`; **never transmitted to the Hub**).
3. **Registration Handshake:**
   - *Connected Mode:* Spoke dials Hub outbound via `SSRFGuardDialer` (+ optional mutual TLS client cert) presenting `(enroll_token, spoke_ed25519_pub, initial_inventory_jcs)` signed by the spoke private key.
   - *Air-Gap Courier Mode:* Spoke writes a signed `spoke-enroll-request.tpinventory` file carried to the Hub, and imports the Hub's counter-signed `spoke-enroll-ack.jcs` certificate.

### 4.2 Canonical Signed Courier & Pull Envelope Formats (`RFC 8785 JCS`)
All three fleet artifacts use domain-separated `Ed25519` signatures over `RFC 8785` canonical JSON (packaged as `.tar.zst` when carrying `.tpkg` extension artifacts alongside `.tppromote`, reusing the hardened archive bounds from `internal/cli/bundle/bundle.go:45-52`):

| Artifact / Pull Stream | Direction & Domain Prefix | Signed Envelope Fields | Security & Operational Semantics |
|---|---|---|---|
| **1. `.tpinventory`** *(Heartbeat, Drift & Ack Receipt)* | `Spoke -> Hub`<br/>`"tanpopo:fleet-inventory:v1\x00"` | `fleet_id`, `spoke_id`, `inventory_seq`, `captured_at_ms`, `tanpopo_version`, `config_manifest_merkle_root`, `lockfile_sha256`, `advisory_watermark`, `acked_promote_seq`, `acked_revoke_seq`, `health_summary` (`0` secrets, `0` prompts, `0` PII) | Authenticates spoke health, proves exact `DIRECTIVE_ACKED` watermark (`LC-22`), and enables Hub semantic drift comparison against expected stage baseline (`FEAT-151`). |
| **2. `.tppromote`** *(Staged Config & Lockfile Promotion)* | `Hub -> Spoke`<br/>`"tanpopo:fleet-promote:v1\x00"` | `fleet_id`, `target_spoke_id`, `source_stage` (`staging`), `target_stage` (`prod`), `monotonic_seq`, `issued_at_ms`, `expires_at_ms`, `four_eyes_approval_token` (for `PROD`, `BRULE-031`), `workspace_manifest_jcs` (`ADR-CAND-21` secret-slot-only), `tanpopo_lock_jcs`, optional embedded `.tpkg` `@sha256` blobs | Applied on spoke via `ADR-CAND-21` dry-run semantic diff + **Spoke Local Constitution Gate** + `7`-Gate Non-Resurrection Rollback/Apply engine (`FEAT-152`). Missing local Vault secret slots surface `REQUIRES_REBIND` cleanly. |
| **3. `.tprevoke`** *(Signed Emergency Directive)* | `Hub -> Spoke`<br/>`"tanpopo:fleet-revoke:v1\x00"` | `fleet_id`, `target_spoke_id` (`or explicit spoke_list_merkle_proof`), `monotonic_seq`, `issued_at_ms`, `expires_at_ms`, `directive_kind` (`QUARANTINE_EXTENSION`, `BLOCK_PROVIDER_HOST`, `APPLY_FORBID_POLICY`, `IMPORT_ADVISORY_SA`, `REVOKE_SPOKE_ENROLLMENT`), `payload_jcs` | **Strictly narrowing-only (`FORBID` / quarantine):** Cannot add permissive routes, read data, or touch Vault keys (`FEAT-153`, `BRULE-051`). Executes in `< 5 s` on connected poll/SSE spokes and immediately on CLI/Console courier import for air-gapped spokes. |

### 4.3 Dual-Engine Fleet Schema (`Hub` & `Spoke` Tables — `SPEC-RECON-01`, `SPEC-RECON-05`)

*(Note per `SPEC-RECON-01` & `SPEC-RECON-05`: All five Fleet tables (`fleet_spoke_binding`, `fleet_spokes`, `fleet_promotions`, `fleet_directives`, `fleet_directive_watermarks`) are canonical physical tables in `G8` (`contracts/sql/*_v1_target.sql`); on `SQLite STRICT`, `VARCHAR`/`CHAR`/`BIGINT` map to `TEXT`/`INTEGER` with `CHECK` constraints.)*

```sql
-- SPOKE-SIDE TABLE: Persistent Anti-Replay Watermarks & Local Constitution Fence
CREATE TABLE fleet_spoke_binding (
    fleet_id                    VARCHAR(40)  PRIMARY KEY,
    spoke_id                    VARCHAR(40)  NOT NULL,
    connectivity_mode           VARCHAR(24)  NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    hub_base_url                TEXT,        -- NULL when OFFLINE_COURIER (0 outbound network packets — NFR-012)
    hub_trust_roots_jcs_json    TEXT         NOT NULL,
    spoke_identity_secret_id    VARCHAR(40)  NOT NULL, -- Vault-sealed Ed25519 private key
    local_constitution_jcs_json TEXT         NOT NULL, -- Pinned residency, trust-tier & ZDR ceilings Hub CANNOT weaken
    last_promote_seq            BIGINT       NOT NULL DEFAULT 0 CHECK (last_promote_seq >= 0),
    last_revoke_seq             BIGINT       NOT NULL DEFAULT 0 CHECK (last_revoke_seq >= 0),
    last_inventory_seq          BIGINT       NOT NULL DEFAULT 0 CHECK (last_inventory_seq >= 0),
    enrollment_state            VARCHAR(24)  NOT NULL CHECK (enrollment_state IN ('ACTIVE', 'IDENTITY_REVOKED')),
    updated_at_ms               BIGINT       NOT NULL
);

-- HUB-SIDE TABLES: Enrolled Spokes, Drift Digests & Directive Acknowledgment Tracking (LC-22, matching DOC-04/10)
CREATE TABLE fleet_spokes (
    spoke_id                   VARCHAR(40)  NOT NULL, -- 'spk_<26_base32>'
    org_id                     VARCHAR(40)  NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    display_name               VARCHAR(128) NOT NULL,
    environment_stage          VARCHAR(24)  NOT NULL CHECK (environment_stage IN ('DEV', 'STAGING', 'PROD', 'AIRGAP')),
    connectivity_mode          VARCHAR(24)  NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    spoke_ed25519_pub_b64      VARCHAR(128) NOT NULL,
    expected_manifest_sha256   CHAR(64),
    reported_manifest_sha256   CHAR(64),
    last_heartbeat_at_ms       BIGINT,
    heartbeat_sla_ms           BIGINT       NOT NULL DEFAULT 300000, -- 5m connected default
    issued_promote_seq         BIGINT       NOT NULL DEFAULT 0,
    acked_promote_seq          BIGINT       NOT NULL DEFAULT 0,
    issued_revoke_seq          BIGINT       NOT NULL DEFAULT 0,
    acked_revoke_seq           BIGINT       NOT NULL DEFAULT 0,
    state                      VARCHAR(32)  NOT NULL
                               CHECK (state IN (
                                   'ENROLLED_HEALTHY', 'DRIFT_DETECTED', 'DELAYED_HEARTBEAT',
                                   'OFFLINE_AIRGAPPED', 'DIRECTIVE_PENDING_ACK', 'DIRECTIVE_ACKED', 'IDENTITY_REVOKED'
                               )),
    created_at_ms              BIGINT       NOT NULL,
    updated_at_ms              BIGINT       NOT NULL,
    PRIMARY KEY (org_id, spoke_id)
);
```

### 4.4 End-to-End Verification & Honest State Reporting (`LC-22`)

```mermaid
sequenceDiagram
    autonumber
    participant Hub as Fleet Hub (0 Spoke KEKs/DEKs)
    participant Courier as HTTPS Pull OR Offline USB/Diode
    participant Spoke as Autonomous Spoke Instance (Independent DB + Vault)

    Hub->>Courier: Sign .tppromote (fleet_id, target_spoke_id, monotonic_seq=12, expires_at_ms, SecretSlotRefs)
    Note over Hub: Spoke state -> DIRECTIVE_PENDING_ACK (issued_promote_seq=12, acked=11)
    Courier->>Spoke: Pull or `tanpopo fleet import-courier prod-12.tppromote`
    Spoke->>Spoke: 1. Verify Hub Ed25519 sig & expires_at_ms > now<br/>2. Verify fleet_id & target_spoke_id == self<br/>3. Verify monotonic_seq (12) > last_promote_seq (11)<br/>4. Verify Local Constitution intersection (BRULE-029)<br/>5. Apply via ADR-CAND-21 + Update last_promote_seq = 12
    Spoke->>Courier: Sign .tpinventory (acked_promote_seq=12, reported_manifest_sha256)
    Courier->>Hub: Deliver .tpinventory receipt
    Note over Hub: Verify Spoke Ed25519 sig -> state = ENROLLED_HEALTHY / DIRECTIVE_ACKED
```

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Satisfies `DEC-CAND-19=A` and `BRULE-057` unconditionally: even a total root compromise of the Fleet Hub exposes **`0` spoke Vault `KEK`/`DEK`s, `0` provider API keys, and `0` customer prompts**, and cannot weaken any spoke's locally pinned residency or trust constitution.
  - Unifies connected (`Mode B/C`) and air-gapped (`Mode D`) fleet operations under one cryptographic envelope grammar while adding full PostgreSQL support to offline `.tpbundle` / `.tppromote` imports (`NFR-012`).
- **Explicit Trade-Offs & Residual Risks:**
  - *Physical Courier Propagation Latency in Air-Gapped Enclaves:* Unlike connected spokes (`which receive Hub directives over outbound long-poll/pull within seconds`), `OFFLINE_AIRGAPPED` spokes cannot physically receive a `.tprevoke` bundle until an operator transports and imports the signed courier file; the Hub UI (`TDS` semantic Fleet Matrix via `src/ui/patterns`, [`ADR-CAND-15`](./ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md)) explicitly displays `DIRECTIVE_PENDING_ACK` and `OFFLINE_AIRGAPPED` timestamps without claiming instantaneous air-gap revocation (`BRULE-057`).
  - *Spoke Clock Skew on `expires_at_ms`:* Severe clock drift on an air-gapped spoke could reject valid `.tppromote` envelopes; `tanpopo doctor` checks NTP/RTC sanity, and `.tprevoke` emergency quarantines carry configurable wider validity windows (`default 30d` vs `72h` for promotions) while still enforcing strict `monotonic_seq > last_revoke_seq`.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Per `COND-PO-05`, engineering must **halt and file a formal Change Request** if any of the following occur:
1. **Hub Secret Leakage (`DEC-CAND-19=A`, `BRULE-054`, `057`):** Any enrollment, `.tpinventory`, or `.tppromote` payload transmits or stores a spoke Vault `KEK`, `DEK`, admin session token, `ORG_OWNER` API key, or provider credential on the Fleet Hub.
2. **Replay or Cross-Spoke Substitution Bypass:** Fuzzing or adversarial courier tests succeed in re-applying an older `monotonic_seq` envelope, applying a bundle signed for `spoke_A` onto `spoke_B`, or bypassing `SpokeConstitution` residency/trust ceilings.
3. **Unsolicited Air-Gap Egress (`NFR-012`):** A spoke configured in `OFFLINE_COURIER` / `--offline` mode emits `>= 1` outbound DNS, TCP, or HTTPS packet during boot, `.tppromote` apply, `.tprevoke` import, or `.tpinventory` export inside an `unshare --net` / `--network=none` test harness.
