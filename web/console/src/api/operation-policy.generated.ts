// Generated from ../../openapi/admin-v1.yaml; do not edit.
export const operationPolicy = {
  "GET /admin/v1/bootstrap/status": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/bootstrap/complete": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/login": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/enroll": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/auth/oidc/start": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/auth/oidc/callback": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/oidc/refresh": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/auth/session": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/logout": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/mfa/enroll": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/auth/mfa/enrollments": {
    "csrf": false,
    "ifMatch": false
  },
  "DELETE /admin/v1/auth/mfa/enrollments/{enrollmentId}": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/mfa/verify": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/mfa/webauthn/register/options": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/mfa/webauthn/register/verify": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/mfa/webauthn/assert/options": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/mfa/webauthn/assert/verify": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/organizations": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/organizations": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/organizations/{orgId}": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/organizations/{orgId}": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/organizations/{orgId}/finalize-erasure": {
    "csrf": true,
    "ifMatch": false
  },
  "PUT /admin/v1/organizations/{orgId}/extension-policies": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/projects": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/projects": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/projects/{projectId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/projects/{projectId}/environments": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/projects/{projectId}/environments": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/projects/{projectId}/virtual-keys": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/virtual-keys": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/virtual-keys": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/virtual-keys/{keyId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/virtual-keys/{keyId}": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/virtual-keys/{keyId}/rotate": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/virtual-keys/{keyId}/revoke": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/virtual-keys/{keyId}/suspend": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/tokens": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/tokens": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/tokens/{tokenId}/rotate": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/tokens/{tokenId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/service-accounts": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/service-accounts": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/service-accounts/{accountId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/service-accounts/{accountId}": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/service-accounts/{accountId}": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/service-accounts/{accountId}/keys": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/service-accounts/{accountId}/keys/{keyId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/enterprises": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/enterprises": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/enterprises/{enterpriseId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/enterprises/{enterpriseId}": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/enterprises/{enterpriseId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/org-units": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/org-units": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/org-units/{orgUnitId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/org-units/{orgUnitId}": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/org-units/{orgUnitId}": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/organizations/{orgId}/suspend": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/organizations/{orgId}/resume": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/members": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/members": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/members/{memberId}/roles": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/members/{memberId}/enrollment-token": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/overview/summary": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/alerts/active": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/provider-adapters": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/provider-adapters": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/provider-adapters/{adapterId}": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/secrets": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/secrets": {
    "csrf": true,
    "ifMatch": false
  },
  "PUT /admin/v1/secrets/{credentialId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/secrets/{credentialId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/connections": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/connections": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/connections/{connectionId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/connections/{connectionId}": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/connections/{connectionId}/test": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/connections/{connectionId}/lifecycle": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/connections/{connectionId}/oauth/start": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/oauth/callback": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/oauth/device/poll": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/models": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/models": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/deployments": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/deployments": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/deployments/{deploymentId}": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/deployments/{deploymentId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/deployments/{deploymentId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/models/deprecations": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/models/{modelId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/models/{modelId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/models/{modelId}": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/models/{modelId}/lifecycle": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/models/{modelId}/advise-migration": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/models/{modelId}/license-waivers": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/deployments/bulk-onboard": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/deployments/{deploymentId}/lifecycle": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/deployments/{deploymentId}/breaker-status": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/connections/{connectionId}/discover-models": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/connections/{connectionId}/discovered-models": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/rate-cards": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/rate-cards": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/rate-cards/{rateCardId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/rate-cards/{rateCardId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/rate-cards/{rateCardId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/model-packs": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/model-packs": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/model-packs/{packId}": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/price-quarantines": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/price-quarantines/{quarantineId}/decide": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/marketplace/catalog": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/extensions/install": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/extensions/installations": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/extensions/{installationId}/permission-diff": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/ui-descriptors": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/extensions/{installationId}/ui-data/{sourceId}": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/extensions/{installationId}/ui-actions/{actionId}": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/approve-permissions": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/upgrade": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/quarantine": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/unquarantine": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/rollback": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/disable": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/extensions/{installationId}/canary/promote": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/marketplace/publisher/validate": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/extension-sources": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/extensions/bundles/import": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/marketplace/review-requests": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/marketplace/catalog/{packageId}/versions/{version}/yank": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/extensions/{installationId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/extensions/lockfile": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/routes": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/routes": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/routes/explain": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/routes/{routeId}": {
    "csrf": true,
    "ifMatch": true
  },
  "PUT /admin/v1/routes/{routeId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/routes/{routeId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/policies/effective": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/policies/{policyId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PUT /admin/v1/policies/{policyId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/policies/{policyId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/mcp/servers": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/mcp/servers": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/mcp/servers/{serverId}/sync-tools": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/mcp/tools/{toolId}/approve-schema": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/mcp/tools/{toolId}/grants": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/mcp/tools/{toolId}/grants": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/mcp/grants/{grantId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/a2a/agents": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/a2a/agents": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/a2a/tasks": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/a2a/tasks/{taskId}/resume": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/a2a/tasks/{taskId}/cancel": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/traces": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/traces/{requestId}": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/traces/{requestId}/debug-payload": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/traces/export": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/traces/stream": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/budgets": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/budgets": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/budgets/{budgetId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PUT /admin/v1/budgets/{budgetId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/budgets/{budgetId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/budgets/{budgetId}/leases": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/finops:calc-preview": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/cache:invalidate": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/cache/analytics": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/cache/semantic/namespaces": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/cache/semantic/namespaces": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/usage/summary": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/usage/export": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/usage/rollups": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/usage/rollups:aggregate": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/usage/receipts": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/usage/receipts:generate": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/usage/receipts:verify": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/usage/reconcile": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/usage/variances": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/webhooks": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/webhooks": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/webhooks/{subscriptionId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/webhooks/{subscriptionId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/notifications/inbox": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/notifications/inbox/{notificationId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/notifications/preferences": {
    "csrf": false,
    "ifMatch": false
  },
  "PUT /admin/v1/notifications/preferences": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/notification-channels": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/callbacks/notifications/{orgSlug}/{provider}": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/users/me/ide-keys": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/auth/device/authorize": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/device/token": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/device/approve": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/webhooks/{subscriptionId}/deliveries": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/webhooks/{subscriptionId}/deliveries/{deliveryId}/replay": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/webhooks/{subscriptionId}/test-ping": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/webhooks/{subscriptionId}/signing-secret/rotate": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/webhooks/{subscriptionId}/signing-secret/promote": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/approvals": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/approvals/{approvalId}/decide": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/change-requests": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/change-requests": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/change-requests/{requestId}/decide": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/change-requests/{requestId}": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/change-requests/{requestId}/diff-preview": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/change-requests/{requestId}/cancel": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/governance/status": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/governance/fence-evaluate": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/connections/{connectionId}/compliance-attestation": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/audit-events": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/audit-events/verify": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/audit-events/export": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/audit-events/seals": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/compliance/evidence-packs": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/compliance/evidence-packs/verify": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/organizations/{orgId}/compliance-profile": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/organizations/{orgId}/compliance-profile": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/ops/erasure-certificates/{orgId}": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/conversations": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/conversations/{threadId}": {
    "csrf": false,
    "ifMatch": false
  },
  "DELETE /admin/v1/conversations/{threadId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/kill-switches": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/kill-switches": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/kill-switches/{switchId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/blast-radius": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/playground/sessions": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/playground/sessions/{sessionId}/revoke": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/openapi.json": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/diagnostics/smoke-test": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/diagnostics/support-bundle": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/ops/cluster-status": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/ops/cluster-nodes/{nodeId}/maintenance": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/ops/backups": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/ops/keys/retire": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/vault/keks": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/vault/keks/{kekId}/rewrap": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/vault/keks/{kekId}/retire": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/ops/upgrades/preflight": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/settings/retention": {
    "csrf": false,
    "ifMatch": false
  },
  "PUT /admin/v1/settings/retention": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/ops/retention/run": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/settings/telemetry-exporters": {
    "csrf": false,
    "ifMatch": false
  },
  "PUT /admin/v1/settings/telemetry-exporters": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/settings/telemetry-exporters": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/settings/telemetry-exporters/test": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/settings/telemetry-sampling": {
    "csrf": false,
    "ifMatch": false
  },
  "PUT /admin/v1/settings/telemetry-sampling": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/guardrails/templates": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/guardrails/test": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/guardrails/classification/validate": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/guardrails/connectors": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/guardrails/connectors": {
    "csrf": true,
    "ifMatch": false
  },
  "PATCH /admin/v1/guardrails/connectors/{connectorId}": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/guardrails/connectors/{connectorId}": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/guardrails/connectors/{connectorId}/probe": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/security/incidents": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/debug-capsules/recipient-key": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/debug-capsules": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/debug-capsules": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/debug-capsules/{capsuleId}": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/debug-capsules/{capsuleId}/export": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/privacy/subjects/{subjectRef}": {
    "csrf": true,
    "ifMatch": false
  },
  "POST /admin/v1/privacy/subjects/{subjectRef}/erase": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/legal-holds": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/legal-holds": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/legal-holds/{matterId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/legal-holds/{matterId}": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/legal-holds/{matterId}/approve": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/legal-holds/{matterId}/release": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/legal-holds/{matterId}/release/approve": {
    "csrf": true,
    "ifMatch": true
  },
  "POST /admin/v1/legal-holds/{matterId}/archive": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/identity-providers": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/identity-providers": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/identity-providers/{idpId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/identity-providers/{idpId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/identity-providers/{idpId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/auth/saml/{orgSlug}/{idpSlug}/login": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/auth/saml/{orgSlug}/{idpSlug}/acs": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/auth/saml/{orgSlug}/{idpSlug}/metadata": {
    "csrf": false,
    "ifMatch": false
  },
  "GET /admin/v1/scim/tokens": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/scim/tokens": {
    "csrf": true,
    "ifMatch": false
  },
  "DELETE /admin/v1/scim/tokens/{tokenId}": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/wif/trust-policies": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/wif/trust-policies": {
    "csrf": true,
    "ifMatch": false
  },
  "GET /admin/v1/wif/trust-policies/{policyId}": {
    "csrf": false,
    "ifMatch": false
  },
  "PATCH /admin/v1/wif/trust-policies/{policyId}": {
    "csrf": true,
    "ifMatch": true
  },
  "DELETE /admin/v1/wif/trust-policies/{policyId}": {
    "csrf": true,
    "ifMatch": true
  },
  "GET /admin/v1/policies": {
    "csrf": false,
    "ifMatch": false
  },
  "POST /admin/v1/policies/validate": {
    "csrf": true,
    "ifMatch": false
  }
} as const;
