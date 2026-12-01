# `TEEP-03` Spike Reproducibility Guide & Epistemic Evidence Boundaries (`Finding 5`)

- **Document ID:** `TEEP-03-DOC-13-REPRO`
- **Mission & Branch:** `TEEP-03` — Targeted Architecture Remediation (`planning/teep-03-architecture`)
- **Governance Mandate:** `BRULE-035` (*Evidence & Regulatory Honesty*), `BRULE-060` (*No Premature Defect Closure*), `COND-PO-01` (*Hardware & Toolchain Provenance*), `COND-PO-05` (*Stop-and-CR on Disproof*)

---

## 1. Authoritative `TEEP-03` Epistemic Classification Taxonomy

To prevent architectural prototypes, single-node Linux benchmarks, or synthetic OS fixtures from being conflated with production multi-OS / multi-node runtime certification, every claim in `docs/teep/03-architecture/` is bound to one of seven explicit epistemic classes:

| Epistemic Tag | Exact Meaning & Verification Scope | What It Does **NOT** Prove |
|---|---|---|
| **`[SOURCE_VERIFIED]`** | Verified directly by inspecting frozen RC9 (`ac9ae87a`) source code, SQL migrations, Protobufs, OpenAPI specs, or `web/console` assets. | Does not prove runtime behavior under unexecuted inputs. |
| **`[HISTORICAL_QA005_OBSERVED]`** | Recorded in historical QA/signing evidence (`qa/qa-005-final-rc9` `5ee28dc0` or `signing/rc7-owner-manifest` `7503607c`; also cited as `[SOURCE_VERIFIED]` against those immutable Git commits). | Historical evidence only (`not re-certified as GA closure`). |
| **`[RUNTIME_VERIFIED_LINUX_*]`** | Executed at runtime on the `TEEP-03` `Ubuntu 24.04 x86_64` (`2 vCPU Xeon @ 2.30 GHz`, `7.8 GiB RAM`) VM against real local binaries/databases (`PostgreSQL 16.15`, `SQLite 3 STRICT`, `wazero v1.11.0`, `Go 1.26.0` `GOFIPS140=v1.0.0`, `rustc 1.100.0`, `Python 3.12.3`). | Does **not** prove native `macOS`/`Windows` OS behavior, multi-AZ WAN latency, or cloud-managed service IAM quirks. |
| **`[RUNTIME_VERIFIED_LINUX_SIMULATED_OS_FIXTURES]`** | Executed on Linux using synthetic inputs modeling Windows (`CRLF`, `\`, `OS=11` gzip header) and macOS (reverse directory order, `.DS_Store`, `OS=7`). | Does **not** replace native `macos-15` (`APFS` Unicode normalization) or `windows-2022` (`NTFS` path/locking) runner execution (`marked [UNVERIFIED]`). |
| **`[SIMULATED_IN_PROCESS_PROTOTYPE]`** *(alias `[RUNTIME_VERIFIED_IN_PROCESS_MODEL]`)* | Verified in an isolated single-process Go (`-race`, `CGO_ENABLED=0`) concurrency/state-machine prototype modeling multiple pods, Valkey `run_id` changes, AEAD chunk streams, fleet couriers, or witness journals. | Does **not** replace multi-container `SIGKILL`, `Toxiproxy` TCP partitions, live `valkey-server` failover, or live S3 Object-Lock integration (`marked [UNVERIFIED]`). |
| **`[PRIMARY_SOURCE_SPEC_VERIFIED]`** *(alias `[EXTERNAL_PRIMARY_VERIFIED]`)* / **`[VENDOR_CLAIM]`** | Verified against dated official IETF/NIST/LF/MCP standards or official cloud/model-provider documentation (`2026-11-28`). | Does **not** prove live upstream provider wire conformance without API credentials (`marked [UNVERIFIED]`). |
| **`[HYPOTHESIS]`** / **`[UNVERIFIED]`** | Engineering latency/throughput/memory targets, linear extrapolations (`e.g., ~10.03 s at 10k orgs from 1,003.28 ms at 1k orgs`), or validations unavailable in the `TEEP-03` Linux sandbox. | Must be empirically validated in post-`TEEP-05` CI/chaos gates or trigger a `COND-PO-05` Change Request. |

---

## 2. Explicit Matrix of `[UNVERIFIED]` Validations Deferred to Post-`TEEP-05` CI & Certification Gates

*(Note: Zero `.go` spike files are committed inside `docs/teep/03-architecture/` so `go test ./...` against the frozen RC9 repository remains `100%` unpolluted.)*

| Validation Area | Verified in `TEEP-03` (`Artifact`) | `[UNVERIFIED]` in `TEEP-03` (Unavailable in Isolated Linux Architecture VM) | Post-`TEEP-05` Gate & `COND-PO-05` Trigger |
|---|---|---|---|
| **Cross-OS `.tpkg` & `GOFIPS140` Parity (`ADR-CAND-04`, `11`, `16`)** | Linux `x86_64` `GOFIPS140=v1.0.0`, `wazero` `Rust`/`Go 1.26`, & simulated `LF`/`CRLF`/order fixtures (`spike03`, `spike05`, `spike06`). | Native `macos-15` (`arm64`, `APFS`) & `windows-2022` (`amd64`, `NTFS`) builds, `wazero` JIT, and `GOFIPS140` runtime suites. | GitHub Actions 3-OS matrix (`ubuntu-24.04`, `macos-15`, `windows-2022`). |
| **Distributed Multi-Node Lease & Valkey Chaos (`ADR-CAND-22`)** | `200`-goroutine `8`-pod race (`-race`) + `6`-step crash/stale-epoch/Valkey-`run_id`/provider-overrun state machine (`spike04`). | Multi-container `valkey-server` `DEBUG SEGFAULT` replica promotion, `Toxiproxy` asymmetric network partitions, & OS `SIGKILL` pod harnesses. | Wave `W2` / `W6` multi-container Docker/K8s chaos suite (`COND-PO-03`). |
| **Cloud-Managed PG16 & Cloud `WORM` Witness (`ADR-CAND-12`, `16`, `24`, `27`)** | Live local `PostgreSQL 16.15` `5`-role ACLs, `7/7` negative escalation checks, `10k`-org indexes (`spike01`, `spike02`), & in-process `6`-vector witness verifier (`spike06`). | Live AWS RDS (`rds_superuser`) / GCP CloudSQL / Azure PG bootstrap, multi-AZ RTT, AWS S3 Compliance Object-Lock, & PKCS#11/TPM2 monotonic counters. | Wave `W1` / `W4` / `W6` cloud integration & DR restore drill (`RR-015`). |
| **TypeScript `QuickJS-ng` / `AssemblyScript` Guest SDKs (`ADR-CAND-11`)** | `Rust` (`14 KB`, `20.18 us`) & `Go 1.26` (`1.83 MB`, `1.74 us`) compiled & run in `wazero` (`spike05`). | Live `AssemblyScript` (`Tier-TS-AOT`) & `QuickJS-ng` (`Tier-TS-JSSnapshot`) `.wasm` build size, heap arena (`<= 16 MiB`), and warm latency. | Wave `W3` polyglot SDK conformance & `>= 4h` ABI fuzz gate (`NFR-016`). |
| **Live Upstream Provider Wire Calls (`ADR-CAND-23`, `25`, `26A`)** | Dated primary-source specs (`2026-11-28`) + local SSE UTF-8/DLP holdback & `64 KiB` chunked staging prototypes (`spike06`, `spike07`). | Live authenticated wire calls against OpenAI Realtime/Batch, Gemini Live, AWS Bedrock EventStream, and Anthropic Files/Batches. | Wave `W3` / `W4` recorded cassette + staging provider conformance suite. |
| **Native First-Party `TDS` Visual Theme (`ADR-CAND-15`)** | RC9 bundle/i18n/CSS audit (`CONF-T03-01, 02`) + 5-layer `TDS` adapter contract. | Final Founder **Google Stitch** visual direction, palette, typography/font `.woff2` metrics, & `Wave W5B` Playwright `axe-core` / `320–1920 px` sweep. | Founder Stitch visual lock -> `Wave W5B` UI cutover & `check.go --ui-layout`. |

---

## 3. Exact Reproducible Inputs, Seeds & Commands (`SPIKE-T03-01` .. `SPIKE-T03-06`)

All spikes run inside an isolated scratch directory (`$SPIKE_DIR`, **outside** the Git working tree) using preinstalled `Go 1.26+`, `PostgreSQL 16`, `Python 3.12`, and `rustc`:

### 3.1 Ephemeral `PostgreSQL 16` Provisioning (`SPIKE-T03-01`, `SPIKE-T03-02`, `SPIKE-T03-04`)

```bash
SPIKE_DIR="$(mktemp -d)"
PGDATA="$SPIKE_DIR/pgdata"
trap '/usr/lib/postgresql/16/bin/pg_ctl -D "$PGDATA" -m immediate stop >/dev/null 2>&1 || true; rm -rf "$SPIKE_DIR"' EXIT

/usr/lib/postgresql/16/bin/initdb -D "$PGDATA" -A trust -U postgres --encoding=UTF8 --locale=C
/usr/lib/postgresql/16/bin/pg_ctl -D "$PGDATA" -o "-F -p 15433 -k $SPIKE_DIR" -l "$SPIKE_DIR/pg.log" start
psql -h 127.0.0.1 -p 15433 -U postgres -c "CREATE DATABASE tanpopo_rc9_repro;"
```

### 3.2 `SPIKE-T03-01` Exact SQL Inputs (`Hardened Role Topology & 7 Adversarial Checks`)

1. **Database & Schema Lockdown (`as superuser/migrator`):**
   - `REVOKE CREATE ON SCHEMA public FROM PUBLIC;`
   - `REVOKE TEMP ON DATABASE tanpopo_rc9_repro FROM PUBLIC;`
   - `CREATE SCHEMA tanpopo; REVOKE ALL ON SCHEMA tanpopo FROM PUBLIC;`
   - Create `tanpopo_definer` (`NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT BYPASSRLS`) and `tanpopo_dp_app`, `tanpopo_cp_tenant_app`, `tanpopo_cp_ops_app` (`all LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT NOBYPASSRLS`).
2. **Seeded Fixture:**
   - `tanpopo.vault_kek_registry`: `('kek_v1', 'ACTIVE_PRIMARY')`, `('kek_v2', 'ACTIVE_PRIMARY')`.
   - `tanpopo.org_encryption_keys` (`ENABLE` + `FORCE ROW LEVEL SECURITY` on `org_id OPERATOR(pg_catalog.=) pg_catalog.current_setting('app.current_org_id', true)`):
     - `('org_fnd1_a', 'kek_v2', '\x01')`
     - `('org_fnd1_b', 'kek_v1', '\x02')`
     - `('org_fnd1_c', 'kek_v1', '\x03')`
3. **Hardened Function Definition (`owned by tanpopo_definer`):**
   - `CREATE FUNCTION tanpopo.tanpopo_count_kek_dependents(p_kek_id TEXT) RETURNS BIGINT LANGUAGE plpgsql STABLE STRICT PARALLEL RESTRICTED SECURITY DEFINER SET search_path = pg_catalog, pg_temp`
   - Asserts `COALESCE(pg_catalog.current_setting('app.current_org_id', true), '') OPERATOR(pg_catalog.=) ''` (`else RAISE SQLSTATE '42501'`), queries `SELECT COUNT(*) FROM tanpopo.org_encryption_keys WHERE kek_key_id OPERATOR(pg_catalog.=) p_kek_id`, revokes `PUBLIC`, and grants `EXECUTE` **exclusively** to `tanpopo_cp_ops_app`.
4. **Expected Outputs:** `RC9` direct count = `0`; `tanpopo_cp_ops_app` function count = `2`; `tanpopo_definer` role members = `0`; all `7` adversarial escalation queries return `SQLSTATE 42501` (`and concurrent DECRYPT_ONLY_REWRAPPING insert returns SQLSTATE 23514`).

### 3.3 `SPIKE-T03-04` Exact Monetary & Dual-Engine Oracle Inputs (`Finding 1 & Finding 2`)

1. **Deterministic `10` Pricing Vectors (`units, rate_pico, denominator -> expected HalfEven picos, floor_micros, pico_rem, rational CeilMicros`):**
   - `(1, 7_500_000_000, 1_000_000)` -> **`7,500` picos**, `0` micros + `7,500` rem, `ceil = 1`
   - `(1_000, 7_500_000_000, 1_000_000)` -> **`7,500,000` picos**, **`7` micros + `500,000` rem**, **`ceil = 8`**
   - `(1_000_000, 7_500_000_000, 1_000_000)` -> **`7,500,000,000` picos**, `7,500` micros + `0` rem, `ceil = 7,500`
   - `(1, 500_000, 1_000_000)` -> `0` picos (`0.5` HalfEven tie-to-even), `0` micros + `0` rem, **`ceil = 1`**
   - `(3, 500_000, 1_000_000)` -> `2` picos (`1.5` HalfEven tie-to-even), `ceil = 1`
   - `(5, 500_000, 1_000_000)` -> `2` picos (`2.5` HalfEven tie-to-even), `ceil = 1`
   - `(7, 500_000, 1_000_000)` -> `4` picos (`3.5` HalfEven tie-to-even), `ceil = 1`
   - `(333_333, 15_000_000_000_000, 1_000_000)` -> `4,999,995,000,000` picos, `4,999,995` micros + `0` rem, `ceil = 4,999,995`
   - `(999_999, 999_999_999, 1_000)` -> `999,998,999,000` picos, `999,998` micros + `999,000` rem, `ceil = 999,999`
   - `(123_456_789, 3_750_000_000, 1_000_000)` -> `462,962,958,750` picos, `462,962` micros + `958,750` rem, `ceil = 462,963`
2. **Deterministic `500`-Row Dual-Engine (`SQLite STRICT` <-> `PostgreSQL 16.15`) Seed (`Python 3.12`):**
   - Fixed rows `1..5`: `[7_500, 7_500_000, 999_999, 1, 50_000_000_000_000_000_000]`.
   - Rows `6..500`: `rng = random.Random(20261130); [rng.randint(0, 250_000_000_000_000) for _ in range(495)]`.
   - Exact expected `500`-row sum across Python `Decimal(prec=80)`, `SQLite` carry-`SUM`, and `PG16 NUMERIC(38,0)` `SUM`: **`50059507463246879250` pico-USD**.
3. **Go Execution Commands:**
   ```bash
   CGO_ENABLED=0 go test -v -count=1 ./...
   go test -race -v -count=1 ./...
   python3 oracle_verify.py
   ```

### 3.4 `SPIKE-T03-03` Exact 3-File Canonical `.tpkg` Merkle Fixture Inputs (`RR-001`)

- **Package Metadata:** `package_id = "@tanpopo/anthropic"`, `version = "1.0.0"`, `schema = "tanpopo.tpkg.manifest.v1"`.
- **Three Seeded Archive Entries:**
  1. `manifest.json` (`text`, `mode 0644`): `"{\n  \"id\": \"@tanpopo/anthropic\",\n  \"version\": \"1.0.0\"\n}\n"`
  2. `dist/adapter.wasm` (`binary`, `mode 0644` normalized from `0755`, deliberately embedding `0x0d 0x0a` bytes to prove binary files are **not** corrupted by text `CRLF->LF` normalization): `[]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, 0x0d, 0x0a, 0xff}`
  3. `README.md` (`text`, `mode 0644`): `"# Anthropic Adapter\nOffline deterministic package.\n"`
- **Simulated Cross-OS `.tar.gz` Variants (`ModTime = Unix(0, 0).UTC()`):**
  - *Linux fixture:* `gzip.DefaultCompression`, `Header.OS = 3`, `LF`, `uid = 1000` -> raw `.tar.gz` SHA-256 `e55f9c6a3d1287f6d8b4e6b5e2eda5020519e61367a05266a68468eb9e8b5695`
  - *Windows simulated fixture:* `gzip.BestCompression`, `Header.OS = 11`, text `CRLF` (`\r\n`), `uid = 0` -> raw `.tar.gz` SHA-256 `4fd4fc76afeda4c140407202149389e877257d2cb6f15f70f684ee2fc2ac3915`
  - *macOS simulated fixture:* entry order `[README.md, manifest.json, dist/adapter.wasm]`, `gzip.BestSpeed`, `Header.OS = 7`, `LF`, `uid = 501` -> raw `.tar.gz` SHA-256 `d89e5977c95a7f2fb2769de354b0d28af7ce66e1f7dd640bb20bbc57e056a382`
- **Identical Canonical JCS Manifest SHA-256 Across All 3 Fixtures (`matching spike03_rr001_tpkg_signing.json`):** **`bfe71240c97ba5f166de603dced1b739e7b9555facb3a363e16d601c4de416a7`**.

### 3.5 `SPIKE-T03-05` `Rust` & `Go 1.26 wasip1` Wasm Guest Build Commands

```bash
rustc --edition 2021 --crate-type cdylib -C opt-level=z -C lto -C strip=symbols \
  --target wasm32-unknown-unknown guest_guardrail.rs -o "$SPIKE_DIR/rust_guardrail.wasm"

GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -ldflags="-s -w" \
  -o "$SPIKE_DIR/go_scorer.wasm" ./guest_scorer
```

### 3.6 `SPIKE-T03-06` `GOFIPS140=v1.0.0` Subprocess Verification Commands

```bash
CGO_ENABLED=0 GOFIPS140=v1.0.0 go build -o "$SPIKE_DIR/fips_probe" ./fips_probe.go
GODEBUG=fips140=on   "$SPIKE_DIR/fips_probe"
GODEBUG=fips140=only "$SPIKE_DIR/fips_probe"
```
