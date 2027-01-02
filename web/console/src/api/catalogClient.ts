import type {components} from './generated';
import {api, apiError} from './client';
import {notifySecurityStateChanged} from './managementClient';

export async function listProviderAdapters() {
  const rows: components['schemas']['ProviderAdapterSummary'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/provider-adapters', {params: {query: {limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function getProviderAdapter(id: string) {
  const result = await api.GET('/admin/v1/provider-adapters/{adapterId}', {params: {path: {adapterId: id}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listConnections() {
  const rows: components['schemas']['ProviderConnection'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/connections', {params: {query: {limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function listSecretMetadata(projectId?: string) {
  const rows: components['schemas']['SecretMetadata'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/secrets', {
      params: {query: {project_id: projectId || undefined, limit: 100, cursor}},
    });
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function createSecret(payload: components['schemas']['SecretCreateRequest']) {
  const result = await api.POST('/admin/v1/secrets', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteSecret(credentialId: string, etag: string) {
  const result = await api.DELETE('/admin/v1/secrets/{credentialId}', {
    params: {path: {credentialId}, header: {'If-Match': etag}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function createConnection(payload: components['schemas']['ProviderConnectionCreateRequest']) {
  const result = await api.POST('/admin/v1/connections', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateConnection(id: string, etag: string, payload: {state?: 'ACTIVE' | 'DISABLED'; name?: string; endpoint_url?: string; secret_bindings?: Record<string, string>}) {
  const result = await api.PATCH('/admin/v1/connections/{connectionId}', {params: {path: {connectionId: id}, header: {'If-Match': etag}}, body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteConnection(id: string, etag: string) {
  const result = await api.DELETE('/admin/v1/connections/{connectionId}', {params: {path: {connectionId: id}, header: {'If-Match': etag}}});
  if (!result.response.ok) throw apiError(result.response, result.error);
}

// TP-IMP-0062 (DOM-02 Part 2): setup templates ride the adapters catalogue;
// preview/atomic onboarding ride connection creation; PTU rides PATCH
// deployment — all frozen-contract operations.

export async function listProviderTemplates() {
  const result = await api.GET('/admin/v1/provider-adapters');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.templates ?? [];
}

export async function previewConnectionProbe(payload: {
  template_slug?: string;
  endpoint_url: string;
  allow_private_ip?: boolean;
  allowed_cidrs?: string[];
}) {
  const result = await api.POST('/admin/v1/connections', {
    body: {
      name: 'preview',
      adapter_id: '',
      billing_mode: 'COMMERCIAL_API',
      endpoint_url: payload.endpoint_url,
      data_region: 'US',
      template_slug: payload.template_slug,
      allow_private_ip: payload.allow_private_ip ?? false,
      allowed_cidrs: payload.allowed_cidrs,
      preview_only: true,
    },
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as components['schemas']['PreviewProbeResponse'];
}

export async function onboardConnection(payload: components['schemas']['ProviderConnectionCreateRequest']) {
  const result = await api.POST('/admin/v1/connections', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as components['schemas']['ProviderConnection'];
}

export async function connectionLifecycle(id: string, etag: string, payload: components['schemas']['ConnectionLifecycleRequest']) {
  const result = await api.POST('/admin/v1/connections/{connectionId}/lifecycle', {
    params: {path: {connectionId: id}, header: {'If-Match': etag}}, body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function rotateSecret(credentialId: string, etag: string, payload: components['schemas']['RotateSecretRequest']) {
  const result = await api.PUT('/admin/v1/secrets/{credentialId}', {
    params: {path: {credentialId}, header: {'If-Match': etag}}, body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// PTU commitments ride PATCH /deployments/{id} ({ptu} upsert, ptu:null
// delete) under the deployment If-Match CAS; reads embed on the deployment.
export type PTUUpsertPayload = components['schemas']['PTUCommitmentUpsertRequest'];

export async function upsertPTUCommitment(deploymentId: string, etag: string, payload: PTUUpsertPayload) {
  const result = await api.PATCH('/admin/v1/deployments/{deploymentId}', {
    params: {path: {deploymentId}, header: {'If-Match': etag}}, body: {ptu: payload},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deletePTUCommitment(deploymentId: string, etag: string) {
  const result = await api.PATCH('/admin/v1/deployments/{deploymentId}', {
    params: {path: {deploymentId}, header: {'If-Match': etag}}, body: {ptu: null},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listRoutes() {
  const rows: components['schemas']['RouteResource'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/routes', {params: {query: {limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function listAllRoutes() {
  return listRoutes();
}

export async function testConnection(id: string, phase?: 'reachability' | 'complete') {
  const result = await api.POST('/admin/v1/connections/{connectionId}/test', {
    params: {path: {connectionId: id}},
    body: phase ? {phase} : undefined,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listAdminModels() {
  const rows: components['schemas']['LogicalModel'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/models', {params: {query: {limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function createAdminModel(payload: components['schemas']['LogicalModel']) {
  const result = await api.POST('/admin/v1/models', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listDeployments(envId?: string, projectId?: string) {
  const rows: components['schemas']['ModelDeployment'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/deployments', {
      params: {query: {env_id: envId || undefined, project_id: projectId || undefined, limit: 100, cursor}},
    });
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function listAllDeployments() {
  return listDeployments();
}

export async function createDeployment(payload: {env_id: string; logical_model_id: string; connection_id: string; upstream_model_name: string; data_region: components['schemas']['DataRegion']; activate_immediately: boolean; rate_card: components['schemas']['RateCardNanoUsd']}) {
  const result = await api.POST('/admin/v1/deployments', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateDeployment(id: string, etag: string, payload: {state?: 'ACTIVE_HEALTHY' | 'DRAINING_MAINTENANCE' | 'DISABLED'}) {
  const result = await api.PATCH('/admin/v1/deployments/{deploymentId}', {params: {path: {deploymentId: id}, header: {'If-Match': etag}}, body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteDeployment(id: string, etag: string) {
  const result = await api.DELETE('/admin/v1/deployments/{deploymentId}', {params: {path: {deploymentId: id}, header: {'If-Match': etag}}});
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function listMarketplaceCatalog() {
  const rows: components['schemas']['MarketplaceCatalogEntry'][] = [];
  let cursor: string | undefined;
  let offlineCached = false;
  do {
    const result = await api.GET('/admin/v1/marketplace/catalog', {params: {query: {limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    offlineCached ||= result.data.offline_cached;
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return {data: rows, offline_cached: offlineCached, has_more: false};
}

export async function listExtensionInstallations() {
  const rows: components['schemas']['ExtensionInstallation'][] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/extensions/installations', {params: {query: {limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function inspectExtensionPermissions(id: string) {
  const result = await api.GET('/admin/v1/extensions/{installationId}/permission-diff', {params: {path: {installationId: id}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return {data: result.data, etag: result.response.headers.get('ETag') ?? ''};
}

export async function stageExtensionInstall(sourceUri: string, sha256: string) {
  const result = await api.POST('/admin/v1/extensions/install', {body: {source_uri: sourceUri, expected_sha256: sha256}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function upgradeExtension(id: string, etag: string, sourceUri: string, sha256: string) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/upgrade', {
    params: {path: {installationId: id}, header: {'If-Match': etag}}, body: {source_uri: sourceUri, expected_sha256: sha256},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return {data: result.data, etag: result.response.headers.get('ETag') ?? ''};
}

export async function uninstallExtension(id: string, etag: string) {
  const result = await api.DELETE('/admin/v1/extensions/{installationId}', {params: {path: {installationId: id}, header: {'If-Match': etag}}});
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function getExtensionLockfile() {
  const result = await api.GET('/admin/v1/extensions/lockfile', {headers: {Accept: 'application/json'}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getExtensionBlastRadius(id: string) {
  const result = await api.GET('/admin/v1/blast-radius', {params: {query: {target_type: 'EXTENSION', target_id: id}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function approveExtension(id: string, etag: string, enableImmediately: boolean, acknowledgeUnverified: boolean, canaryWeightBps?: number) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/approve-permissions', {
    params: {path: {installationId: id}, header: {'If-Match': etag}},
    body: {enable_immediately: enableImmediately, acknowledge_unverified_external: acknowledgeUnverified, ...(canaryWeightBps !== undefined ? {canary_weight_bps: canaryWeightBps} : {})},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function rollbackExtension(id: string, etag: string, reason: string) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/rollback', {
    params: {path: {installationId: id}, header: {'If-Match': etag}}, body: {reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function quarantineExtension(id: string, etag: string, reason: string) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/quarantine', {
    params: {path: {installationId: id}, header: {'If-Match': etag}}, body: {reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  notifySecurityStateChanged();
  return result.data;
}

export async function unquarantineExtension(id: string, etag: string, reason: string) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/unquarantine', {
    params: {path: {installationId: id}, header: {'If-Match': etag}}, body: {reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  notifySecurityStateChanged();
  return result.data;
}

// TP-IMP-0088 marketplace lifecycle wrappers (calm disable, canary
// promotion, publisher validation, review requests, yank).
export async function disableExtension(id: string, etag: string, reason?: string) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/disable', {
    params: {path: {installationId: id}, header: {'If-Match': etag}}, body: {reason: reason ?? ''},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function promoteExtensionCanary(id: string, etag: string, reason?: string) {
  const result = await api.POST('/admin/v1/extensions/{installationId}/canary/promote', {
    params: {path: {installationId: id}, header: {'If-Match': etag}}, body: {reason: reason ?? ''},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function validatePublisherSubmission(body: components['schemas']['PublisherValidateRequest']) {
  const result = await api.POST('/admin/v1/marketplace/publisher/validate', {body});
  // 422 carries a full BLOCKED report (not an error envelope).
  if (result.response.status === 422) {
    const payload = (result.data ?? result.error) as components['schemas']['PublisherValidationReport'] | undefined;
    if (payload && Array.isArray(payload.stages)) return payload;
  }
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function requestMarketplaceReview(packageId: string, canonicalName: string, version: string) {
  const result = await api.POST('/admin/v1/marketplace/review-requests', {body: {package_id: packageId, canonical_name: canonicalName, version}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function yankMarketplaceVersion(packageId: string, version: string) {
  const result = await api.POST('/admin/v1/marketplace/catalog/{packageId}/versions/{version}/yank', {
    params: {path: {packageId, version}}, body: {},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function triggerExtensionKillSwitch(id: string, reason: string, confirmSlug: string) {
  const result = await api.POST('/admin/v1/kill-switches', {body: {target_level: 'EXTENSION', target_id: id, confirm_slug: confirmSlug, abort_active_streams: true, reason}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  notifySecurityStateChanged();
  return result.data;
}
