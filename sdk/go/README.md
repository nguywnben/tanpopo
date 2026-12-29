# Tanpopo Go SDK (`sdk/go`)

Official Go guest SDK for Tanpopo extensions (FEAT-102, TP-IMP-0086).
Standalone module (`github.com/nguywnben/tanpopo/sdk/go`, zero requirements)
so guests build offline without Core internals.

## Quick start

```sh
# from a scaffolded project (tanpopo plugin init <name> --lang=go --category=<cat>)
# 1. set your handler once:
#      func init() { tanpopo.GuestHandler = MyHandler{} }
# 2. build the guest:
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o dist/adapter.wasm .
# 3. verify + pack with the offline toolchain:
tanpopo plugin validate .
tanpopo plugin test .
tanpopo plugin pack .
```

## Contract

- Message types mirror `internal/extension/port` JSON 1:1 (ProviderRuntime
  8 operations plus categories #1–#11; #12 SOLUTION_PACK is declarative-only).
- `Handle(ctx, handler, op, payload)` dispatches bare input JSON and the
  shared `{"op","input"}` envelope; unimplemented ops fail closed.
- Secrets never enter guest memory: `HostSecretRef` carries slot names only,
  and `HeaderInjection`/`CryptoSignInjection` validate the host DEC-004
  cookie ban before anything reaches the wire format.
- ABI 1.1 guests use integer `MediaUsage` millis fields; deprecated float
  seconds are absent from this SDK's types and rejected by the host bridge.

## Wasm guest entrypoint

`guest_wasip1.go` exports the canonical slice ABI
(`(ptr, len) -> i64` packed slices, plus `tanpopo_alloc`) via
`//go:wasmexport`. The host calls `tanpopo_alloc` once per invocation to
place the input, so arena offsets are monotonic per instance; pooled
instances are snapshot-restored by the host between calls.

Verified: `GOOS=wasip1 GOARCH=wasm go build ./...` and host `go test ./...`.
