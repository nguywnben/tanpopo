# ADR-CAND-04: Unified Canonical `.tpkg` Packer & `RFC 8785 JCS` File-Tree Merkle Manifest Signing

- **ADR ID:** `ADR-CAND-04`
- **Upstream Decision ID:** `DEC-CAND-04` (`OQ-04` — Canonical `.tpkg` Package Signature Target & Cross-OS Reproducibility Format)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-03=A` (Signed Static/OCI Marketplace), `DEC-CAND-18=A` (Immutable Git/OCI/Local Sources Without Server-Side Build), `DEC-CAND-20=A` (Offline-by-Default Updates & Advisories)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`11`):** `FEAT-009`, `FEAT-010`, `FEAT-018`, `FEAT-100`, `FEAT-103`, `FEAT-106`, `FEAT-108`, `FEAT-110`, `FEAT-111`, `FEAT-119`, `FEAT-147`
- **Architectural Enablers:** `ARCH-015` (Canonical `.tpkg` Supply-Chain & Provenance Pipeline)
- **Non-Functional Requirements:** `NFR-012` (Zero-Egress Air-Gap), `NFR-016` (Unsigned Day-0 & Parity CI), `NFR-017` (`CGO_ENABLED=0` & Cross-OS Digest Parity), `NFR-018` (`Apache-2.0` License Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-003`, `FND-010`, `FND-013`, `FND-020`, `DEF-043`, `DEF-049`, `RR-001`, `RR-003`, `GATE-REL-07` (`BLOCKED`), `COND-PO-05`
- **Preserved Business Rules:** `BRULE-012`, `BRULE-044`, `BRULE-046`, `BRULE-047`, `BRULE-054`, `BRULE-056`, `BRULE-060`
- **Relationship to Historical ADRs:** Extends and hardens [`ADR-0002`](../../../architecture/adr/0002-three-tier-extension-sandbox-and-blind-broker.md) supply-chain provenance without deleting or rewriting `ADR-0002`.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & `RR-001` Provenance Divergence

In frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`), Tanpopo verifies official and third-party `.tpkg` extension archives by signing and checking the SHA-256 digest of the **outer compressed `.tar.gz` byte stream** (`pkg.ArchiveSHA256`). Forensic inspection and runtime verification surfaced four compounding structural defects (`FND-003`, `RR-001`):

1. **Dual Divergent Packers (`[SOURCE_VERIFIED]`):**
   - [`internal/extension/builtin/catalog.go`](../../../../internal/extension/builtin/catalog.go) (`buildOfficialPackage`, lines `165–245`) walks `embed.FS` for bundled `@tanpopo/*` extensions, packing only `2–3` embedded runtime files (`manifest.yaml`, `plugin.wasm`, or declarative YAML) into a `gzip.BestCompression` `.tar.gz` stream.
   - [`internal/extension/testharness/pack.go`](../../../../internal/extension/testharness/pack.go) (`collectDeterministicEntries`, lines `119–173`) walks the full extension directory on disk for `tanpopo plugin pack`, packing `10–14` files (including `README.md`, `src/*.c`, `Makefile`, and test fixtures) without filtering build-only artifacts or normalizing text line endings.
2. **Observed `8 / 8` Official Package Digest Mismatch (`[SOURCE_VERIFIED]`, `[RUNTIME_VERIFIED_LINUX_SINGLE_HOST]` & `[UNVERIFIED]`):**
   - All `8 / 8` official `@tanpopo/*` package digests recorded in historical `signing/rc7-owner-manifest` (`7503607c2188e7a314d355864e813960244f6c15`) diverge from both `qa/qa-005-final-rc9` (`5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f`, `[SOURCE_VERIFIED]`) and local Linux single-host `builtin.NewCatalog` / `testharness.Pack` outputs (`[RUNTIME_VERIFIED_LINUX_SINGLE_HOST]`), while `main` (`ac9ae87a`) carries an empty `release-signatures.json` (`FND-003`, `FND-010`). While dual packers, `CRLF` vs `LF` line endings, Go `compress/gzip` bitstream sensitivity, and unpinned `clang` versions are `[SOURCE_VERIFIED]`, the exact historical environmental combination that produced `7503607c` remains classified as `[UNVERIFIED]`.
3. **Unpinned Wasm Build Toolchain & Missing `aws-bedrock` Rebuild (`[SOURCE_VERIFIED]`):**
   - `scripts/build-wasm.sh` invokes host-installed `clang` without container digest pinning and omits `extensions/official/aws-bedrock` from its rebuild loop (`FND-003`, `FND-013`).
4. **Multi-Transport Expansion in `SCEN-E` (`TEEP-02B` / `TEEP-02C`):**
   - Under `SCEN-E`, extensions (`FEAT-100..111`), Model Intelligence Packs (`FEAT-018`), and Solution Packs (`FEAT-147`) are distributed across five transport representations: (a) embedded built-in catalog, (b) local `.tpkg` archives, (c) OCI `1.1` registry artifacts (`DEC-CAND-03=A`), (d) commit-SHA / signed-tag Git repositories (`DEC-CAND-18=A`), and (e) air-gapped `.tpbundle` / `.tppromote` couriers (`NFR-012`). Signing outer `.tar.gz` bytes breaks whenever an artifact traverses Git tree checkouts, OCI layer storage, Windows `core.autocrlf=true` workspaces, or future Go standard-library `compress/gzip` encoder optimizations.

### 1.2 Locked Business & Security Invariants

Per `DEC-CAND-04`, `BRULE-046`, `BRULE-047`, `BRULE-056`, and `BRULE-060`, the target architecture must guarantee:
- `100%` identical cryptographic verification across `linux/{amd64,arm64}`, `darwin/{amd64,arm64}`, and `windows/amd64` (`CGO_ENABLED=0`, `NFR-017`);
- Offline Ed25519 root/publisher verification requiring `0` outbound network calls (`NFR-012`, `DEC-CAND-20=A`);
- Zero server-side source compilation or build script execution on Gateway nodes (`BRULE-046`);
- Pre-extraction protection against path traversal (`..`, absolute paths, symlinks), decompression zip-bombs, and unverified file injection; and
- Strict preservation of human-gated release signing (`GATE-REL-07` remains `BLOCKED` until explicit Founder/Product-Owner authorization).

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Patch RC9 Packer + Sign Raw `.tar.gz` Bytes | Option B: Deterministic Uncompressed POSIX `USTAR` `.tar` Byte Signing | Option C (`PROPOSED`): Unified Packer + `RFC 8785 JCS` File-Tree Merkle Manifest (`tanpopo.tpkg.manifest.v1`) | Option D: Online Keyless Sigstore / Fulcio / Rekor Transparency Signing |
|---|---|---|---|---|
| **Security & Tamper Guarantees** | Strong on exact archive bytes; fragile if unpacked | Strong on `.tar` stream; couples sig to tar header padding | **Strongest:** signs exact file inventory, normalized text + verbatim `.wasm` SHA-256s, sizes, and permissions | Strong online provenance, but requires external OIDC/Rekor trust roots |
| **Cross-OS (`LF`/`CRLF`) & Go-Upgrade Stability** | **Fails:** `compress/gzip` bitstream & `CRLF` checkout drift | **Partial:** avoids `gzip` drift, still breaks on Windows `CRLF` Git checkouts | **Pass (`100%`):** deterministic UTF-8 text `LF` canonicalization + verbatim binary hashing; immune to `gzip`/`zstd` | Fails on `CRLF` unless paired with a tree manifest anyway |
| **Multi-Transport Parity (`Embedded`, `.tpkg`, `OCI`, `Git`, `.tpbundle`)** | **Fails** on Git commit trees (`DEC-CAND-18=A`) & unpacked embedded FS | **Fails** on direct Git commit trees without re-tarring | **Pass:** identical `tree_merkle_sha256` across `.tpkg`, `embed.FS`, Git commit tree, OCI `1.1`, and `.tpbundle` | **Fails** air-gapped & local developer workflows |
| **Performance & Memory Overhead** | `1x` streaming SHA-256 before untar | Larger uncompressed `.tpkg` or two-pass decompress | Bounded streaming verify (`<= 64 MiB` cap, `< 2 ms` JCS + Ed25519 verify) | High latency + network round-trips unless offline bundle staged |
| **`Apache-2.0` & `CGO_ENABLED=0` Hygiene** | Stdlib `crypto/ed25519`, `archive/tar`, `compress/gzip` | Stdlib only | **Stdlib + existing internal `RFC 8785 JCS` canonicalizer (`0` new deps)** | Pulls `sigstore-go` / `protobuf` / `tuf` heavy dependency tree |
| **Solo `Mode A` vs Air-Gap `Mode C` Ops** | Simple until cross-OS mismatch hits `403` | Simple | **Zero-egress offline verify; `tanpopo plugin pack` == `builtin` `1:1`** | Violates `NFR-012` air-gap default unless complex local mirror run |
| **Verdict** | **Rejected** | **Rejected** | **Recommended (`PROPOSED`)** | **Rejected as primary** *(optional OCI annotation only)* |

### 2.2 Detailed Evaluation of Options

1. **Option A — Unify RC9 File Filter & Continue Signing Raw `.tar.gz` Bytes:**
   - *Analysis:* Merging `builtin/catalog.go` and `testharness/pack.go` fixes the `2–3` vs `10–14` file-list bug, but Go's `compress/gzip` explicitly does **not** guarantee bit-identical DEFLATE output across Go compiler versions or compression-level internals, and developers cloning a Git extension repository on Windows (`core.autocrlf=true`) obtain `CRLF` bytes in `manifest.yaml` and `README.md`, invalidating raw byte signatures (`SPIKE-T03-03`). Furthermore, `DEC-CAND-18=A` permits installing directly from commit-pinned Git repositories where no canonical `.tar.gz` byte stream exists.
2. **Option B — Sign Deterministic Uncompressed POSIX `USTAR` `.tar` Stream (Outer Transport Compression Unsigned):**
   - *Analysis:* Removes `gzip`/`zstd` encoder sensitivity, but still binds Ed25519 verification to `512`-byte tar header serialization (UID/GID zeroing, PAX extended headers for paths `> 100` bytes, mtime epoch formatting) and still fails when verifying a Windows `CRLF` Git checkout against a Linux publisher signature unless content normalization rules are defined at the file level.
3. **Option C (`PROPOSED`) — Unified Canonical Packer + `RFC 8785 JCS` File-Tree Merkle Manifest (`manifest.sig.jcs.json`, Schema `tanpopo.tpkg.manifest.v1`) + Container-Pinned Wasm Build:**
   - *Analysis:* Elevates the cryptographic signature target from an incidental archive container encoding to a canonical, domain-separated **`RFC 8785` JSON Canonicalization Scheme (`JCS`) File-Tree Merkle Manifest**. Every distributable file in the package allowlist is inventoried in strict bytewise lexicographic UTF-8 path order (`/`-separated), recording its media class (`TEXT_UTF8_LF` vs `BINARY_VERBATIM`), canonical byte length, and SHA-256 digest. `.wasm` modules (`plugin.wasm` or `dist/*.wasm`) and binary fixtures are hashed **verbatim (`0` byte transformation)** so a `1`-bit binary tamper is caught unconditionally, while text manifests/schemas/docs normalize `\r\n -> \n` deterministically before hashing so a Windows `CRLF` checkout and a Linux `LF` checkout verify to the exact same `tree_merkle_sha256` root! Because Tanpopo already implements and fuzz-tests `RFC 8785 JCS` + `crypto/ed25519` for tamper-evident audit chains, Option C adds **zero third-party dependencies**, works offline (`NFR-012`), and verifies identically across `embed.FS` (`0` runtime `gzip` CPU wasted on boot!), `.tpkg` archives, OCI `1.1` layers, commit-pinned Git trees, and `.tpbundle` couriers.
4. **Option D — Keyless Online Sigstore (`Fulcio` + `Rekor` Transparency Log) as Mandatory Primary Format:**
   - *Analysis:* Introduces online OIDC identity issuance and transparency-log dependencies incompatible with `DEC-CAND-20=A` / `NFR-012` air-gapped enclaves and `Mode A` offline self-hosters, while adding dozens of transitive dependencies. Enterprises wishing to attach external Cosign/SLSA provenance to OCI registry tags can still do so as optional outer OCI `1.1` referrers without replacing Tanpopo's self-contained offline `.tpkg` Merkle signature.

---

## 3. Empirical Spike & Primary-Source Evidence (`SPIKE-T03-03`)

In [`SPIKE-T03-03`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-03-TPKG-CANONICAL-MERKLE-SIGNING.md) (**`[RUNTIME_VERIFIED_LINUX_SIMULATED_OS_FIXTURES]`**), a hermetic Go harness running on Linux (`ubuntu-24.04 x86_64`) simulated packing and verifying an extension package (`manifest.yaml`, `README.md`, `ui/schema.json`, and `plugin.wasm` / `dist/adapter.wasm`) across three synthetic OS workspace representations (`Linux POSIX LF`, `simulated Windows git autocrlf CRLF + backslash path inputs`, and `simulated macOS non-lexicographic filesystem traversal + .DS_Store/xattr noise`). **Explicit Boundary (`[UNVERIFIED]` in `TEEP-03`):** Native execution on physical/CI `macos-15` (`APFS` NFD/NFC unicode normalization) and `windows-2022` (`NTFS` volume semantics) runners was not executed in `TEEP-03` and remains **`[UNVERIFIED]`** until post-`TEEP-05` 3-OS CI certification:

| Verification Target (`Simulated on Linux Host`) | Linux (`LF`, sorted) | Simulated Windows (`CRLF` text, `\` paths) | Simulated macOS (reverse order + `.DS_Store` noise) | `1`-Bit `.wasm` Flip Detection | Zip-Bomb (`2 MiB` zero stream vs `512 KiB` cap) |
|---|---|---|---|---|---|
| **RC9 Raw `.tar.gz` SHA-256** | `e55f9c6a...` | `4fd4fc76...` (**MISMATCH**) | `d89e5977...` (**MISMATCH**) | Detected | Vulnerable if unpacked before size check |
| **`PROPOSED` `tanpopo.tpkg.manifest.v1` JCS Tree Root** | **`bfe71240...`** | **`bfe71240...` (`100%` MATCH)** | **`bfe71240...` (`100%` MATCH)** | **Detected (`100%` REJECT)** | **Rejected pre-allocation (`exceeds max 524288 bytes`) via `io.LimitReader` + manifest byte-sum fence** |

Additional `[SOURCE_VERIFIED]` spike confirmations:
- Eliminating runtime `gzip.BestCompression` re-packing inside `builtin.NewCatalog` (`catalog.go:189`) removes unnecessary boot-time DEFLATE CPU/heap churn while allowing `embed.FS` entries to verify directly against `manifest.sig.jcs.json`.

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Single Unified Package File Selection Contract (`internal/extension/tpkg`)

Both `builtin.NewCatalog` (embedded official packages) and `tanpopo plugin pack` / `tanpopo pack build` MUST call a single shared **`internal/extension/tpkg`** canonical tree collector (`tpkg.CollectCanonicalTree(fsys)`, `0` duplicate directory walkers):

1. **Explicit Distributable Allowlist (Excluding Source/Build Artifacts by Default):**
   - Included paths: `manifest.yaml` (required), **`plugin.wasm` and `dist/*.wasm`** (Tier-2 entrypoints, preserving bundled official `dist/adapter.wasm`), `declarative/*.{yaml,json}` (Tier-1 / Solution Pack), `ui/*.json` (`DEC-CAND-17=A` declarative UI schemas), `locales/*.json` (`15`-locale bundles), `schemas/*.json`, `README.md`, `CHANGELOG.md`, `LICENSE`, and `NOTICE`.
   - Excluded unconditionally: `.git/**`, `.DS_Store`, `Thumbs.db`, `*.tpkg`, `src/**`, `*.c`, `*.rs`, `*.go`, `*.ts`, `node_modules/**`, `target/**`, `Makefile`, `Cargo.*`, `package*.json`, and `manifest.sig.jcs.json` itself (computed over the payload tree).
2. **Path & File-Type Safety Rules:**
   - Relative `/`-delimited UTF-8 NFC paths only; max path length `240` bytes; max file count `256` entries; `0` symlinks, hardlinks, FIFOs, or device nodes; `0` `..` segments, leading `/`, drive letters, or case-colliding sibling paths (`strings.ToLower` uniqueness enforced for Windows/macOS filesystem safety).
3. **Deterministic Content Canonicalization Class:**
   - **`BINARY_VERBATIM` (`plugin.wasm`, `dist/*.wasm`, `*.bin`):** Exact raw byte slice hashed with `SHA-256`; `0` newline or encoding modification.
   - **`TEXT_UTF8_LF` (`*.yaml`, `*.yml`, `*.json`, `*.md`, `LICENSE`, `NOTICE`):** Validated as strict UTF-8 (rejecting invalid UTF-8 sequences and stripping optional leading UTF-8 BOM `0xEF 0xBB 0xBF` if present on Windows editors), converting `\r\n -> \n` (and rejecting bare `\r`), and ensuring a single trailing `\n` when Packing (`tanpopo plugin pack` writes normalized `LF` bytes into the `.tpkg` archive; Verifier applies the identical `TEXT_UTF8_LF` canonicalizer when verifying unpacked Git working trees).

### 4.2 `manifest.sig.jcs.json` Schema (`tanpopo.tpkg.manifest.v1`) & Domain-Separated Ed25519 Signing

Every signed package carries `manifest.sig.jcs.json` at the package root:

```json
{
  "envelope_version": "tanpopo.tpkg.manifest.v1",
  "package_id": "@tanpopo/provider-openai",
  "version": "1.0.0",
  "kind": "PROVIDER_ADAPTER",
  "min_gateway_version": "1.0.0",
  "abi_version": "1.1",
  "files": [
    {
      "mode": "TEXT_UTF8_LF",
      "path": "LICENSE",
      "sha256": "cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30",
      "size_bytes": 11358
    },
    {
      "mode": "BINARY_VERBATIM",
      "path": "dist/adapter.wasm",
      "sha256": "3f9a812c44d1902b...",
      "size_bytes": 18432
    },
    {
      "mode": "TEXT_UTF8_LF",
      "path": "manifest.yaml",
      "sha256": "8a41e2f90c3d11b8...",
      "size_bytes": 1420
    }
  ],
  "total_uncompressed_bytes": 31210,
  "tree_merkle_sha256": "bfe71240...",
  "signatures": [
    {
      "key_id": "tanpopo-root-2026-01",
      "role": "OFFICIAL_ROOT",
      "alg": "Ed25519",
      "signed_at_utc": "2026-12-01T00:00:00Z",
      "sig_base64": "..."
    }
  ]
}
```

- **Canonical Tree Digest (`tree_merkle_sha256`):** `SHA-256("tanpopo:tpkg-tree:v1\x00" || JCS(unsigned_manifest_payload))` where `unsigned_manifest_payload` omits `tree_merkle_sha256` and `signatures`.
- **Ed25519 Signing Input:** `"tanpopo:tpkg-sig:v1\x00" || hex(tree_merkle_sha256) || "\x00" || role || "\x00" || key_id || "\x00" || signed_at_utc`.
- **Lockfile Pinning (`tanpopo.lock`, `BRULE-046`):** Records both **`tree_merkle_sha256`** (authoritative cross-transport cryptographic identity) and optional **`artifact_sha256`** (outer OCI manifest or `.tpkg` archive digest for HTTP/OCI transport cache validation).

### 4.3 Two-Stage Bounded Pre-Extraction Archive Verifier (Anti-Zip-Bomb & Anti-Tar-Slip)

When reading an untrusted `.tpkg` (`.tar.gz` or `.tar.zst`), `.tpbundle`, or Git archive stream:
1. Wrap the outer compressed stream in `io.LimitReader(r, MaxCompressedArchiveBytes /* 32 MiB */)` and the inner tar stream in a cumulative `MaxTotalUncompressedBytes` (`64 MiB` default, max compression ratio `<= 25:1`) budget counter **before** allocating buffers.
2. Require `manifest.sig.jcs.json` (max `128 KiB`) as the **first** tar entry (`tanpopo plugin pack` always writes `manifest.sig.jcs.json` at index `0`).
3. Verify the Ed25519 signature(s) and `org_extension_policies` trust tier (`OFFICIAL_ONLY`, `VERIFIED_ONLY`, `VERIFIED_OR_ENTERPRISE_SIGNED`, `ANY_APPROVED`, or explicit `allow_unsigned_local_dev` toggle per `FND-010`) **before reading subsequent entries**.
4. Stream each remaining tar entry through `io.LimitReader(tr, declaredEntry.SizeBytes + 1)`:
   - Reject immediately if an undeclared path appears, if a declared path is missing at EOF, if byte count `!= declaredEntry.SizeBytes`, or if `SHA-256` `!= declaredEntry.SHA256`.
   - Zero files touch the staging filesystem until `100%` of entries match the verified `tree_merkle_sha256`.

### 4.4 Container-Pinned Reproducible Wasm Build (`including aws-bedrock`) & `GATE-REL-07`

- Replace host-dependent `scripts/build-wasm.sh` with a digest-pinned hermetic build target (`scripts/wasm-builder.Dockerfile` pinned by `@sha256` image digest with deterministic `-ffile-prefix-map=/workspace=.`, `-Wl,--build-id=none`, stripped custom `.producers`/path sections, and explicit inclusion of all bundled Tier-2 adapters including `extensions/official/aws-bedrock`).
- **Human Signing Ceremony Preserved (`BRULE-060`):** Automated CI verifies `3`-OS `tree_merkle_sha256` parity (`Linux`, `macOS`, `Windows`) using ephemeral test keys isolated to test binaries, while official `release-signatures.json` / `OFFICIAL_ROOT` signatures remain strictly human-executed offline by the Founder/Product Owner at `GATE-REL-07`.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Architecturally addresses `RR-001` / `FND-003` across `Linux`, `macOS`, `Windows`, Go compiler upgrades, `embed.FS`, `.tpkg`, OCI `1.1`, Git commit trees (`DEC-CAND-18=A`), and air-gap `.tpbundle` couriers (`NFR-012`), while keeping `FND-003`, `RR-001`, and `GATE-REL-07` explicitly open pending post-`TEEP-05` native 3-OS CI certification and human release signing (`BRULE-060`).
- Removes boot-time `gzip.BestCompression` re-archiving overhead in `builtin.NewCatalog`.
- Hardens pre-extraction security against zip-bombs, tar-slip, and unverified file smuggling with `0` third-party Go dependencies.

### 5.2 Trade-Offs & Residual Risks
- **One-Time Re-Sign Requirement for RC7/RC9 Artifacts:** Because the signature target moves from outer `.tar.gz` bytes to `tanpopo.tpkg.manifest.v1` `tree_merkle_sha256`, historical pre-GA `signing/rc7-owner-manifest` (`7503607c`) signatures do not validate `v1.0.0` packages; a fresh Founder offline signing ceremony is required at `GATE-REL-07` (`already required because RC9 main release-signatures.json is empty`).
- **Strict Index-0 Ordering for Streaming `.tpkg` Archives:** Third-party tooling creating `.tpkg` files must use `tanpopo plugin pack` (or place `manifest.sig.jcs.json` first in the tar stream); non-compliant hand-rolled tarballs fail fast with an actionable `tpkg_signature_header_missing_at_entry_0` remediation hint (`tanpopo plugin pack <dir>`).
- **Unsigned Source Builds (`FND-010`, `FND-020`):** Developers building `tanpopo` from unsigned Git checkouts without official `release-signatures.json` must have deterministic Day-0 UX: embedded built-in `@tanpopo/*` adapters carry verified content-hash pins compiled into the binary (`TrustedBuiltinTreeSHA256`) while third-party unsigned `.tpkg` files remain blocked unless the Org Owner explicitly enables `allow_unsigned_extensions` in `org_extension_policies` (`FEAT-108`).

---

## 6. Phase Boundaries, Falsification Criteria & `COND-PO-05` Change-Request Trigger

- **Phase Boundaries:** `TEEP-04` specifies the formal `tanpopo.tpkg.manifest.v1` JSON Schema, `TEXT_UTF8_LF` canonicalization test vectors, and CLI verification exit codes; `TEEP-05` plans implementation waves and `TP-IMP-*` work-unit decomposition.

Per `COND-PO-05` (*Mandatory Spike & Gate Accountability — Stop-and-CR on Disproof*), engineering MUST halt implementation and escalate a formal Change Request if any of the following conditions occur during post-`TEEP-05` verification:

1. **Native Cross-OS Digest Divergence (`> 0` mismatches):** Running `tanpopo plugin pack` and `tanpopo plugin verify` across native `ubuntu-24.04`, `macos-15` (`APFS`), and `windows-2022` (`NTFS`) CI runners (including both `core.autocrlf=true` and `core.autocrlf=false` Git checkouts) produces any divergence in `tree_merkle_sha256` across any official or fixture `.tpkg` / Solution Pack (`NFR-017`).
2. **Containerized Wasm Non-Determinism:** Two independent runs of the `@sha256`-pinned Wasm builder container on `x86_64` vs `arm64` hosts produce non-identical `plugin.wasm` / `dist/*.wasm` SHA-256 digests for any bundled `@tanpopo/*` adapter (including `aws-bedrock`).
3. **Pre-Extraction Memory Breach:** Fuzzing the `.tpkg` / `.tpbundle` reader (`>= 4h` soak, `NFR-016`) triggers `> 64 MiB` heap allocation or writes any byte to disk on an invalid, tampered, or unsigned archive.
