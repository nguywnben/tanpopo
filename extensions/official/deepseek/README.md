# DeepSeek Official Adapter

Official Tier-1 declarative adapter for DeepSeek (`@tanpopo/deepseek`) speaking the OpenAI-compatible wire protocol at `https://api.deepseek.com` with blind host-side credential injection. 

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/deepseek` scoped to the allowed native paths in `manifest.yaml`.
