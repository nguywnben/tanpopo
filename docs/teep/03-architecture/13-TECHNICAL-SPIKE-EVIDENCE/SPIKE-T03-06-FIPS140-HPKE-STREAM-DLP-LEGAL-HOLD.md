# `SPIKE-T03-06` — `GOFIPS140=v1.0.0`, `RFC 9180` `crypto/hpke`, Streaming Pre-Egress Holdback, `5D` Scoped Legal Hold & Tombstones

- **Spike ID:** `SPIKE-T03-06`
- **Evaluated Decisions & Rules:** [`ADR-CAND-16`](../12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md), [`ADR-CAND-21`](../12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md), [`ADR-CAND-24`](../12-ADR-REGISTER/ADR-CAND-24-SCOPED-WORM-LEGAL-HOLD-AND-DUAL-CUSTODY.md), [`ADR-CAND-25`](../12-ADR-REGISTER/ADR-CAND-25-IN-BOUNDARY-ENCRYPTED-STAGING-AND-STREAM-DLP.md), [`ADR-CAND-26B`](../12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md), [`ADR-CAND-27`](../12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md)
- **Raw Measured Output:** [`artifacts/spike06_security_fips_privacy_courier.json`](./artifacts/spike06_security_fips_privacy_courier.json)

---

## 1. Empirical `CGO_ENABLED=0 GOFIPS140=v1.0.0` Subprocess Matrix (`Go 1.26.0`, CMVP `#5247`)

We compiled a standalone `CGO_ENABLED=0 GOFIPS140=v1.0.0` binary and executed every Tanpopo cryptographic primitive under both **`GODEBUG=fips140=on`** (production FIPS mode) and **`GODEBUG=fips140=only`** (strict non-approved rejection mode):

| Primitive / Construction | `GOFIPS140=v1.0.0` + `GODEBUG=fips140=on` | `GOFIPS140=v1.0.0` + `GODEBUG=fips140=only` | Architectural Consequence (`ADR-CAND-16`) |
|---|---|---|---|
| `crypto/fips140.Enabled()` | `true` | `true` | Pure-Go CMVP `#5247` module active with `CGO_ENABLED=0` (`0` OpenSSL/CGO needed!). |
| `Ed25519` (`JCS` Audit / `.tpkg` / `.tppromote`) | **`OK`** | **`OK`** | `Ed25519` is approved under NIST `FIPS 186-5` in Go's FIPS module — zero need to abandon `Ed25519` signatures! |
| `ECDSA P-256 + SHA-256` | **`OK`** | **`OK`** | Fully approved across both modes. |
| `AES-256-GCM` (`cipher.NewGCM` + caller IV) | **`OK`** | **`ERR: use of GCM with arbitrary IVs is not allowed in FIPS 140-only mode, use NewGCMWithRandomNonce`** | **CRITICAL DISCOVERY:** Vault `KEK`/`DEK` wrapping MUST migrate to `cipher.NewGCMWithRandomNonce` for FIPS-only cleanliness! |
| `crypto/hpke` (`DHKEM P-256` & `ML-KEM-768+P-256`) | **`OK`** | **`ERR: use of GCM with arbitrary IVs is not allowed in FIPS 140-only mode`** *(because RFC 9180 XORs sequence counters into IVs!)* | Production FIPS builds run `GOFIPS140=v1.0.0` + `GODEBUG=fips140=on` with `DHKEM(P-256)` or `MLKEM768P256()` (`not X25519`). |
| `crypto/hpke` (`DHKEM X25519`) | **`OK`** | **`ERR: crypto/ecdh: use of X25519 is not allowed in FIPS 140-only mode`** | Default `FEAT-134` / `FEAT-137` HPKE suite standardized on `DHKEM(P-256, HKDF-SHA256)` + `MLKEM768P256` option so FIPS and standard builds interoperate! |

---

## 2. Pre-Egress Confidentiality, `5D` Scoped Legal Hold, Tombstone & Courier Verification

1. **UTF-8 Rune-Safe Streaming Holdback (`BRULE-026, 027`):**
   - Splitting `"Xin chao the gioi 🚀"` mid-emoji (`2` bytes into the `4`-byte `U+1F680` sequence) backtracked cleanly to the rune boundary (`utf8.Valid == true` on every emitted frame; `0` `U+FFFD` corruption).
   - Splitting `"sk-live-"` + `"secret-9988"` across two consecutive SSE chunks intercepted the secret inside the `24`-byte holdback window with **`0` secret bytes emitted across the trust boundary**, and exceeding `maxWindow` failed closed (`stream_guardrail_window_exceeded_fail_closed`).
2. **In-Boundary Encrypted `/v1/files` Staging (`ADR-CAND-25`):** Staged payload sealed under ephemeral `AES-256-GCM` (`AAD = org_1:proj_1:file_1:chunk_0`), scanned pre-egress, transitioned to `QUARANTINED_DLP`, and shredded ciphertext with **`externalProviderBytesReceived == 0`**.
3. **`5D` Scoped Legal Hold & Non-Resurrection (`ADR-CAND-24`, `ADR-CAND-27`):** Active hold on `(MATTER-2026-SEC-01, subj_alice, proj_trading, [FromMs, ToMs))` allowed immediate erasure of `subj_bob` in `proj_trading` (`true`) and `subj_alice` in `proj_hr` (`true` — **`0` blanket tenant-wide erasure block**), preserved `subj_alice:proj_trading` (`true`) while permitting orthogonal `SUSPEND` (`true`), and prevented resurrection of erased salts upon simulated backup snapshot restore (`resurrection_cnt == 0`).
4. **Fleet Courier Anti-Replay (`ADR-CAND-26B`):** Accepted sequence `42` signed by `hubPub` for `spoke-eu-airgap-1`, rejected replayed sequence `42` (`replay_sequence_rejected`), and rejected sequence `43` signed for `spoke-us-prod-1` (`cross_spoke_audience_mismatch`).
