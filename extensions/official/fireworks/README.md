# Fireworks AI Official Adapter

Official Tier-1 declarative adapter for Fireworks AI (`@tanpopo/fireworks`) speaking the OpenAI-compatible wire protocol at `https://api.fireworks.ai` with blind host-side credential injection. 

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/fireworks` scoped to the allowed native paths in `manifest.yaml`.
