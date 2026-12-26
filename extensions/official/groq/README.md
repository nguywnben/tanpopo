# Groq Official Adapter

Official Tier-1 declarative adapter for Groq (`@tanpopo/groq`) speaking the OpenAI-compatible wire protocol at `https://api.groq.com/openai` with blind host-side credential injection. 

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/groq` scoped to the allowed native paths in `manifest.yaml`.
