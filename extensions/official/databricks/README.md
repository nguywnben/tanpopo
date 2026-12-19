# Databricks Official Adapter

Official Tier-1 declarative adapter for Databricks (`@tanpopo/databricks`) speaking the OpenAI-compatible wire protocol at `https://dbc-example.cloud.databricks.com` with blind host-side credential injection. Chat and embeddings route to /serving-endpoints/{model}/... on the workspace host; the connection endpoint carries the tenant workspace origin (host suffix .cloud.databricks.com).

- Dialects: `openai_chat`
- Validation probe: `GET /serving-endpoints` through the BlindHostCredentialBroker with SSRF-guarded egress.
- Native passthrough: `/native/databricks` scoped to the allowed native paths in `manifest.yaml`.
