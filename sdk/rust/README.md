# Tanpopo Rust SDK (`sdk/rust`, crate `tanpopo-sdk`)

Official Rust guest SDK for Tanpopo extensions (FEAT-102, TP-IMP-0086).
Zero dependencies: no crates.io supply chain in the guest.

## Quick start

```rust
use tanpopo_sdk::{guest, GuestHandler};

struct MyHandler;
impl GuestHandler for MyHandler {
    fn transform_request(&self, payload: &str) -> Result<String, String> {
        // parse fields with extract_string_field / extract_int_field,
        // or bring your own JSON stack locally.
        Ok(payload.to_string())
    }
}

fn init() {
    guest::register(&MyHandler);
}
```

```sh
cargo build --release --target wasm32-unknown-unknown   # or wasm32-wasip1
cargo test                                              # host-side unit tests
tanpopo plugin validate . && tanpopo plugin test . && tanpopo plugin pack .
```

## Contract

- Typed builders mirror the host contracts: `HostSecretRef` (slot name only —
  no value field exists), `CredentialInjectInstruction::validate` (DEC-004
  cookie ban, case-insensitive), `UpstreamHttpSpec::validate`, and integer-
  millis `MediaUsage` (deprecated float-second fields are absent).
- `GuestHandler` defaults every operation to a fail-closed unsupported error;
  `dispatch`/`handle_envelope` route the 20 canonical operations.
- `guest` exports the slice ABI (`(ptr, len) -> i64` packed slices plus
  `tanpopo_alloc`). The input arena reserves the full 16 MiB guest ceiling
  once so its base never moves under host-held pointers.

Verified: `cargo test` (host), plus release builds for both
`wasm32-unknown-unknown` and `wasm32-wasip1` with exports checked
(`transform_request`, `tanpopo_alloc`, `memory`, …).
