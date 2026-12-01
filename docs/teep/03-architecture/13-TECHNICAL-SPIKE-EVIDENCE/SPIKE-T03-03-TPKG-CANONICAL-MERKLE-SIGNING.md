# `SPIKE-T03-03` — Canonical `RFC 8785 JCS` File-Tree Merkle `.tpkg` Signing vs Raw `.tar.gz` Drift (`RR-001` / `DEC-CAND-04`)

- **Spike ID:** `SPIKE-T03-03`
- **Evaluated Decisions & Risks:** [`ADR-CAND-04`](../12-ADR-REGISTER/ADR-CAND-04-CANONICAL-TPKG-MERKLE-SIGNING.md), `RR-001` (`FND-003`, `DEF-043`), `ARCH-015`, `NFR-017`, `GATE-REL-07`
- **Raw Measured Output:** [`artifacts/spike03_rr001_tpkg_signing.json`](./artifacts/spike03_rr001_tpkg_signing.json)
- **Safety:** Used throwaway ephemeral `Ed25519` keypairs generated in memory via `crypto/rand` (`0` Founder/release signing keys touched; `GATE-REL-07` remains `BLOCKED`).

---

## 1. Source Forensics & Spike Setup

1. **Source-Verified Dual-Packer Divergence in RC9 (`[SOURCE_VERIFIED]`):**
   - `internal/extension/builtin/catalog.go:165-277` (`buildOfficialPackage`) packs only `2–3` files (`README.md`, `manifest.yaml`, `dist/adapter.wasm`), whereas `internal/extension/testharness/pack.go:119-212` (`tanpopo plugin pack`) walks the full directory (`10–14` files including `cassettes/*.yaml`, `src/adapter.c`, `adapter_test.go`).
   - Neither packer normalizes `\r\n` (`CRLF`) on Windows checkouts, and signing `SHA-256(archive.tar.gz)` binds verification to Go's internal `compress/gzip` bitstream and tar header formatting.
   - Historical commit `7503607c` (`signing/rc7-owner-manifest`) mismatches `5ee28dc0` (`CP04`) across **`8 / 8` official packages** even though `0` adapter files changed between `7503607c` and `ac9ae87a` (exact historical environmental mix on the owner's workstation remains `[UNVERIFIED_ASSUMPTION]`).
2. **Spike Variations Tested:** Built three `.tar.gz` archives from identical logical content (`manifest.json`, `dist/adapter.wasm` containing deliberate embedded `0x0d 0x0a` bytes, `README.md`) simulating:
   - **Linux:** `LF` text, `uid=1000`, `mode=0644/0755`, `gzip.DefaultCompression`, `OS=3`
   - **Windows:** `CRLF` text, `uid=0`, `gzip.BestCompression`, `OS=11`
   - **macOS:** Reordered directory walk, `uid=501`, `gzip.BestSpeed`, `OS=7`

---

## 2. Measured Digest & Verification Results

| Verification Method | Linux Archive | Windows (`CRLF`) Archive | macOS (Reordered) Archive | Cross-OS Parity |
|---|---|---|---|---|
| **Raw `.tar.gz` Byte SHA-256 (`RC9` Model)** | `e55f9c6a3d1287f6...` | `4fd4fc76afeda4c1...` | `d89e5977c95a7f2f...` | **FAIL (`3` distinct hashes)** |
| **Canonical `JCS` Merkle Manifest (`tanpopo.tpkg.manifest.v1`)** | `bfe71240c97ba5f1...` | `bfe71240c97ba5f1...` | `bfe71240c97ba5f1...` | **PASS (`100%` bit-identical + `Ed25519` verified)** |

### Security & Integrity Negative Checks
- **Binary `.wasm` `0x0d 0x0a` Byte Preservation:** `PASS` — LF normalization applies strictly to declared UTF-8 text files (`.json`, `.yaml`, `.md`), never corrupting `.wasm` bytecode.
- **1-Bit `.wasm` Tamper (`0xff -> 0xfe`):** `PASS` — Merkle root changed and `Ed25519` verification deterministically rejected the tampered package.
- **Archive Decompression Bomb (`2 MiB` uncompressed against `512 KiB` test cap) & Path Traversal (`../`, symlinks):** `PASS` — Rejected with `archive_quota_exceeded: > 524288 bytes` prior to extraction.
