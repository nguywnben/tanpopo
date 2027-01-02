// Typed client for the three frozen-target operations backing the
// declarative engine: list descriptors, fetch ui-data, invoke ui-actions.
// Requests flow through the shared api client (same-origin credentials,
// CSRF double-submit, org scoping, If-Match where required). Secret slot
// values travel only in `secret_slots` and are never logged or retained.

import {api, apiError} from '../../api/client';
import type {DeclarativeActionRequest} from './types';

export interface DeclarativeDescriptorEnvelope {
  installation_id: string;
  package_id: string;
  schema_version: string;
  descriptor: Record<string, unknown>;
}

export async function listDeclarativeUiDescriptors(): Promise<DeclarativeDescriptorEnvelope[]> {
  const result = await api.GET('/admin/v1/ui-descriptors');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.items as DeclarativeDescriptorEnvelope[];
}

export async function fetchExtensionUiData(
  installationId: string,
  sourceId: string,
): Promise<Record<string, unknown>> {
  const result = await api.GET('/admin/v1/extensions/{installationId}/ui-data/{sourceId}', {
    params: {path: {installationId, sourceId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data as Record<string, unknown>;
}

export async function invokeExtensionUiAction(
  installationId: string,
  request: DeclarativeActionRequest,
  expectedVersion: number,
): Promise<unknown> {
  const result = await api.POST('/admin/v1/extensions/{installationId}/ui-actions/{actionId}', {
    params: {
      path: {installationId, actionId: request.actionId},
      header: {'If-Match': `"v${expectedVersion}"`},
    },
    body: {values: request.values, secret_slots: request.secrets},
  });
  if (!result.response.ok && result.response.status !== 202) {
    throw apiError(result.response, result.error);
  }
  return result.data ?? result.error ?? null;
}
