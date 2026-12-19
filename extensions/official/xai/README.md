# xAI Official Adapter

Official Tier-1 declarative adapter for xAI (`@tanpopo/xai`) speaking the OpenAI-compatible wire protocol at `https://api.x.ai` with blind host-side credential injection. 

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/xai` scoped to the allowed native paths in `manifest.yaml`.
