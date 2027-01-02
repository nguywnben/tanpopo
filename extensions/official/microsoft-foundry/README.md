# Microsoft Foundry Official Adapter

Official Tier-1 declarative adapter for Microsoft Foundry (`@tanpopo/microsoft-foundry`) speaking the OpenAI-compatible wire protocol at `https://tanpopo-resource.services.ai.azure.com` with blind host-side credential injection. Entra ID access tokens are minted host-side (OAUTH2 / AZURE_ENTRA_ID workload identity) and injected blind; an `api-key` slot remains supported for key-based resources.

- Dialects: `openai_chat`, `openai_responses`
- Validation probe: `GET /openai/v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/microsoft-foundry` scoped to the allowed native paths in `manifest.yaml`.
