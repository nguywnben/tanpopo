# Google Vertex AI Official Adapter

Official Tier-1 declarative adapter for Google Vertex AI (`@tanpopo/google-vertex-ai`) speaking the OpenAI-compatible wire protocol at `https://europe-west4-aiplatform.googleapis.com/v1/projects/example-project/locations/europe-west4/endpoints/openai` with blind host-side credential injection. The connection endpoint_base_url carries the regional Vertex project/location prefix; credentials arrive as short-lived OAuth2 access tokens minted by the host workload-identity exchanger (0 tokens at rest).

- Dialects: `openai_chat`
- Validation probe: `GET /v1/models` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/google-vertex-ai` scoped to the allowed native paths in `manifest.yaml`.
