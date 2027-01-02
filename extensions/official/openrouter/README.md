# OpenRouter Official Adapter

Official Tier-1 declarative adapter for OpenRouter (`@tanpopo/openrouter`) speaking the OpenAI-compatible wire protocol at `https://openrouter.ai/api` with blind host-side credential injection. 

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/openrouter` scoped to the allowed native paths in `manifest.yaml`.
