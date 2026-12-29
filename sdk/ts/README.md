# Tanpopo TypeScript SDK (`@tanpopo/sdk-ts`)

Official TypeScript guest SDK for Tanpopo extensions (FEAT-102,
TP-IMP-0086). Zero dependencies, zero ambient authority (no imports in
`src/`), Apache-2.0. This directory is the sole scoped secondary-lockfile
exception (`CONSTRAINTS.md` E5): install only with
`npm ci --ignore-scripts`.

## Dual tier

| Entrypoint | Tier | Use for |
|---|---|---|
| `@tanpopo/sdk-ts` | Tier-TS-JSSnapshot (QuickJS-ng snapshot, ≤16 MiB arena, 0 `eval`) | Categories #1 (non-chunk), #2, #4 (turn-level), #5–#8, #10, #11 |
| `@tanpopo/sdk-ts/aot` | Tier-TS-AOT (AssemblyScript-compiled in your CI) | #3 `ROUTING_STRATEGY` and per-chunk `TransformStreamChunk` |

`tanpopo plugin validate` hard-rejects JS-snapshot manifests binding
`ROUTING_STRATEGY` or `TransformStreamChunk`
(`ts_snapshot_disallowed_on_hot_chunk_hook`); use the `/aot` entrypoint there.

## Quick start

```ts
import { handleEnvelope, secretRef, headerInjection } from "@tanpopo/sdk-ts";

const handlers = {
  transform_request: (input: unknown) => {
    const ref = secretRef("api_key");
    return {
      method: "POST",
      target_url: "https://api.example.com/v1/chat/completions",
      credential_injections: [headerInjection(ref, "Authorization", "Bearer ")],
    };
  },
};
// Host glue (QuickJS snapshot or AOT runtime) calls:
// handleEnvelope(handlers, op, payloadJson)
```

## Contract

- `secretRef(slot)` returns a frozen `{slot_name}` — no value field exists,
  so raw secret extraction is unrepresentable (BRULE-044/054).
- `headerInjection`/`cryptoSignInjection` enforce the DEC-004 cookie ban.
- `handleEnvelope` dispatches bare input JSON and the shared
  `{"op","input"}` envelope; unknown ops throw (fail closed).
- ABI 1.1: `MediaUsage` uses integer millis fields only.

## Tests

```sh
npm ci --ignore-scripts
npm test   # node >= 22.18 with TypeScript type-stripping
```

Sources use erasable syntax only (no enums/namespaces), so Node's
type-stripping and `tsc --strict` both accept them. The `aot` helpers
(`rankByLatency`, `echoStreamChunk`) are worked examples — replace the
scoring policy with your own; the host still enforces
governance-approved candidates.
