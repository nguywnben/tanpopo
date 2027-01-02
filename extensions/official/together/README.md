# Together AI Official Adapter

Official Tier-1 declarative adapter for Together AI (`@tanpopo/together`) speaking the OpenAI-compatible wire protocol at `https://api.together.xyz` with blind host-side credential injection. 

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/together` scoped to the allowed native paths in `manifest.yaml`.
