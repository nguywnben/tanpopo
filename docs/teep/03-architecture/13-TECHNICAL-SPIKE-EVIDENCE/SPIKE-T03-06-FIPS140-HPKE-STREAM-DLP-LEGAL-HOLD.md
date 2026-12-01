# `SPIKE-T03-06` — `GOFIPS140=v1.0.0`, `RFC 9180` `crypto/hpke`, Multi-Chunk AEAD Staging DLP, `5D` Legal Hold & Hardened Tombstone Witness (`ADR-CAND-16, 24, 25, 26B, 27`)

- **Spike ID:** `SPIKE-T03-06`
- **Evaluated Decisions & Rules:** [`ADR-CAND-16`](../12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-21`](../12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md), [`ADR-CAND-24`](../12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md), [`ADR-CAND-25`](../12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26B`](../12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md), [`ADR-CAND-27`](../12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md)
- **Raw Measured Output:** [`artifacts/spike06_security_fips_privacy_courier.json`](./artifacts/spike06_security_fips_privacy_courier.json)
- **Epistemic Classification:**
  - **`[RUNTIME_VERIFIED_LINUX_SUBPROCESS]`:** Standalone `CGO_ENABLED=0 GOFIPS140=v1.0.0` binary compiled and executed on Linux (`Ubuntu 24.04 x86_64`, `Go 1.26.0`) under `GODEBUG=fips140=on` and `GODEBUG=fips140=only`.
  - **`[SIMULATED_IN_PROCESS_PROTOTYPE]`:** Multi-chunk `64 KiB` AEAD staging + `4 KiB` overlap DLP, `5D` legal hold, hardened `6`-vector Tombstone Witness & `WitnessTipAnchor` verifier, and Fleet courier anti-replay.
  - **`[UNVERIFIED]` in `TEEP-03`:** Native `macos-15` / `windows-2022` `GOFIPS140` execution, live cloud S3/GCS Object-Lock `WORM` buckets, and hardware HSM/TPM2 monotonic counters.

---

## 1. Empirical `CGO_ENABLED=0 GOFIPS140=v1.0.0` Subprocess Matrix (`Go 1.26.0`, CMVP `#5247`)

| Primitive / Construction | `GOFIPS140=v1.0.0` + `GODEBUG=fips140=on` | `GOFIPS140=v1.0.0` + `GODEBUG=fips140=only` | Architectural Consequence (`ADR-CAND-16`) |
|---|---|---|---|
| `crypto/fips140.Enabled()` | `true` | `true` | Pure-Go CMVP `#5247` `[VENDOR_CLAIM]` module active under `CGO_ENABLED=0`. |
| `AES-256-GCM` (`cipher.NewGCMWithRandomNonce`) | **`OK`** | **`OK`** | **Adopted for all Vault `v2`, Backup `.tpop.enc`/`.tpop-pg.enc`, & Staging AEAD seals.** |
| `AES-256-GCM` (`cipher.NewGCM` + caller IV) | **`OK`** | **`ERR: use of GCM with arbitrary IVs is not allowed in FIPS 140-only mode, use NewGCMWithRandomNonce`** | Legacy RC9 `v1` reader supported under `fips140=on`; `tanpopo vault rewrap` migrates to `v2`. |
| `Ed25519` (`FIPS 186-5` Audit / `.tpkg` / Witness / Courier) | **`OK`** | **`OK`** | `Ed25519` signatures pass in both `fips140=on` and `fips140=only`. |
| `crypto/hpke` (`DHKEM P-256` & `ML-KEM-768+P-256`) | **`OK`** | **`ERR: arbitrary IVs not allowed`** *(RFC 9180 XORs sequence counters into IVs)* | Standard `tanpopo-fips` uses `fips140=on` + `HPKE(P-256 / MLKEM768-P256)`; strict `fips140=only` switches to one-shot `ECDH(P-256) + HKDF-SHA256 + NewGCMWithRandomNonce`. |
| `crypto/hpke` (`DHKEM X25519`) | `OK` *(non-FIPS fallback)* | **`ERR: crypto/ecdh: use of X25519 is not allowed in FIPS 140-only mode`** | `X25519` disabled in FIPS profiles. |

---

## 2. Multi-Chunk Staging DLP, `5D` Legal Hold, Courier & Hardened Tombstone Witness (`Finding 3`)

1. **UTF-8 Rune-Safe Streaming Holdback & Multi-Chunk `64 KiB` AEAD Staging (`ADR-CAND-25`, `BRULE-026, 027`):**
   - `24`-byte rune-safe SSE holdback preserved split `4`-byte emoji runes (`streaming_utf8_multibyte_split_preserved: true`) and blocked split secrets (`streaming_split_secret_outbound_bytes: 0`).
   - Multi-chunk `150 KiB` (`3 × 64 KiB` ceiling) `NewGCMWithRandomNonce` staging with `4 KiB` overlap caught a canary split across byte `65,536` (`chunked_64kib_random_nonce_4kib_overlap_dlp_block: true`, `in_boundary_staging_dlp_external_bytes: 0`), rejected swapped chunks `0 <-> 1` (`chunked_64kib_swap_aad_rejected: "cipher: message authentication failed"`), and rejected missing `:final` truncation (`chunked_64kib_truncation_aad_rejected: "cipher: message authentication failed"`).
2. **`5D` Scoped Legal Hold (`ADR-CAND-24`):** Preserved covered custodian (`true`), erased unrelated subject in same project (`true`) and same subject in non-held project (`true`), and kept `SUSPEND` orthogonal (`true`).
3. **Hardened Tombstone Witness Anti-Rollback, Fork, Key-Rotation & Crash Replay Suite (`Finding 3`, `ADR-CAND-27`, `ADR-CAND-16`):**
   - **Baseline PITR Non-Resurrection:** `backup_restore_tombstone_resurrection_cnt: 0`.
   - **Missing Freshness Anchor Rejected:** `ERR_MISSING_WITNESS_FRESHNESS_ANCHOR` (`never defaults silently to seq = 0`).
   - **Valid-but-Stale Prefix Rollback (`1..3` vs `WitnessTipAnchor = 4`) Rejected:** `ERR_WITNESS_TRUNCATED_BELOW_FRESHNESS_ANCHOR`.
   - **Mid-Journal Sequence Gap (`1, 3, 4`) Rejected:** `ERR_WITNESS_SEQUENCE_GAP: want 2 got 3`.
   - **Split-History Fork (`seq 2` divergence) Rejected:** `ERR_WITNESS_FORK_DETECTED at seq 2`.
   - **Forged Key Switch (`un-cosigned wit_attacker`) Rejected:** `ERR_INVALID_WITNESS_SIGNATURE at seq 3`.
   - **Co-Signed `wit_v1 -> wit_v2` Rotation + Crash After External Witness Write Before DB Commit:** `witness_cosigned_key_rotation_and_crash_replay_ok: true` (`pre-readyz reconciler replayed un-applied seq = 4 idempotently with 0 resurrection`).
4. **Fleet Courier Anti-Replay (`ADR-CAND-26B`):** Rejected replayed sequence (`replay_sequence_rejected`) and cross-spoke substitution (`cross_spoke_audience_mismatch`).
