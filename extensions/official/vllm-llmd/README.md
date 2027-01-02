# vLLM llm-d Official Adapter

Official Tier-1 declarative adapter for vLLM llm-d (`@tanpopo/vllm-llmd`) speaking the OpenAI-compatible wire protocol at `http://vllm.internal:8000` with blind host-side credential injection. The adapter declares the `X-Tanpopo-Prefix-Hash: tenant-hash-v1` static header; the BlindHostCredentialBroker replaces it with a tenant-keyed SHA-256 of the prompt prefix before dialing, so the upstream affinity header contains 0 plaintext prompt substrings.

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/vllm-llmd` scoped to the allowed native paths in `manifest.yaml`.
