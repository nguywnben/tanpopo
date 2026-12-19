# Cohere Official Adapter

Official Tier-1 declarative adapter for Cohere (`@tanpopo/cohere`) speaking the OpenAI-compatible wire protocol at `https://api.cohere.com/compatibility` with blind host-side credential injection. Chat and embeddings use Cohere's OpenAI-compatibility endpoint; reranking uses the sibling `@tanpopo/cohere-rerank` v2 adapter.

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/cohere` scoped to the allowed native paths in `manifest.yaml`.
