import type {components, operations} from './generated';
import {api, apiError, getCsrfToken} from './client';

type RouteRequest = components['schemas']['RouteUpsertRequest'];
type Route = components['schemas']['RouteResource'];
type Policy = components['schemas']['PolicyDocument'];
type Key = components['schemas']['VirtualKeySummary'];
type Member = components['schemas']['MemberSummary'];

function versionTag(version: number) {
  return `"v${version}"`;
}

export async function listRoutesForEnvironment(environmentId: string) {
  const rows: Route[] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/routes', {params: {query: {env_id: environmentId, limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function createRoute(payload: RouteRequest) {
  const result = await api.POST('/admin/v1/routes', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateRoute(route: Route, payload: RouteRequest) {
  const result = await api.PUT('/admin/v1/routes/{routeId}', {
    params: {path: {routeId: route.id}, header: {'If-Match': versionTag(route.version)}}, body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteRoute(route: Route) {
  const result = await api.DELETE('/admin/v1/routes/{routeId}', {
    params: {path: {routeId: route.id}, header: {'If-Match': versionTag(route.version)}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function explainRouteDecision(payload: components['schemas']['RouteExplainRequest']) {
  const result = await api.POST('/admin/v1/routes/explain', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function createPlaygroundSession(payload: components['schemas']['PlaygroundSessionCreateRequest']) {
  const result = await api.POST('/admin/v1/playground/sessions', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listMcpServers() {
  const result = await api.GET('/admin/v1/mcp/servers', {params: {query: {limit: 100}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function registerMcpServer(payload: {
  project_id: string;
  slug: string;
  name: string;
  transport: 'streamable_http';
  endpoint_url: string;
  allow_private_ip?: boolean;
  allowed_cidrs?: string[];
}) {
  const result = await api.POST('/admin/v1/mcp/servers', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function syncMcpServerTools(serverId: string) {
  const result = await api.POST('/admin/v1/mcp/servers/{serverId}/sync-tools', {params: {path: {serverId}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function createMcpToolGrant(toolId: string, envId: string, virtualKeyId: string) {
  const result = await api.POST('/admin/v1/mcp/tools/{toolId}/grants', {
    params: {path: {toolId}}, body: {env_id: envId, virtual_key_id: virtualKeyId},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function approveMcpToolSchema(
  toolId: string,
  version: number,
  payload: {expected_schema_hash: string; risk_tier: 'read_only' | 'mutating' | 'destructive'; justification?: string},
) {
  const result = await api.POST('/admin/v1/mcp/tools/{toolId}/approve-schema', {
    params: {path: {toolId}, header: {'If-Match': versionTag(version)}},
    body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listMcpToolGrants(toolId: string) {
  const result = await api.GET('/admin/v1/mcp/tools/{toolId}/grants', {params: {path: {toolId}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function revokeMcpToolGrant(grantId: string) {
  const result = await api.DELETE('/admin/v1/mcp/grants/{grantId}', {params: {path: {grantId}}});
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function listA2aAgents() {
  const result = await api.GET('/admin/v1/a2a/agents', {params: {query: {limit: 100}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function registerA2aAgent(payload: components['schemas']['A2aAgentCreateRequest']) {
  const result = await api.POST('/admin/v1/a2a/agents', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listA2aTasks() {
  const result = await api.GET('/admin/v1/a2a/tasks', {params: {query: {limit: 50}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function resumeA2aTask(taskId: string, inputParts: Record<string, unknown>[]) {
  const result = await api.POST('/admin/v1/a2a/tasks/{taskId}/resume', {
    params: {path: {taskId}},
    body: {input_parts: inputParts},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function cancelA2aTask(taskId: string) {
  const result = await api.POST('/admin/v1/a2a/tasks/{taskId}/cancel', {
    params: {path: {taskId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listWebhooks() {
  const result = await api.GET('/admin/v1/webhooks', {params: {query: {limit: 100}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function createWebhook(payload: {
  project_id?: string;
  target_url: string;
  events: components['schemas']['WebhookEvents'];
  signing_credential_id: string;
}) {
  const result = await api.POST('/admin/v1/webhooks', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateWebhook(
  subscription: components['schemas']['WebhookSubscriptionResource'],
  payload: {enabled?: boolean; events?: components['schemas']['WebhookEvents']},
) {
  const result = await api.PATCH('/admin/v1/webhooks/{subscriptionId}', {
    params: {path: {subscriptionId: subscription.id}, header: {'If-Match': versionTag(subscription.version)}},
    body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteWebhook(subscription: components['schemas']['WebhookSubscriptionResource']) {
  const result = await api.DELETE('/admin/v1/webhooks/{subscriptionId}', {
    params: {path: {subscriptionId: subscription.id}, header: {'If-Match': versionTag(subscription.version)}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
}

const securityStateListeners = new Set<() => void>();

export function subscribeSecurityStateChanged(listener: () => void): () => void {
  securityStateListeners.add(listener);
  return () => { securityStateListeners.delete(listener); };
}

export function notifySecurityStateChanged() {
  for (const listener of securityStateListeners) {
    try {
      listener();
    } catch {
      // Ignore individual subscriber errors during badge sync.
    }
  }
}

export async function listPendingApprovals() {
  const result = await api.GET('/admin/v1/approvals', {params: {query: {status: 'PENDING', limit: 100}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function decideApproval(item: components['schemas']['ApprovalRequestResource'], decision: 'APPROVE' | 'REJECT', reason: string) {
  const result = await api.POST('/admin/v1/approvals/{approvalId}/decide', {
    params: {path: {approvalId: item.id}, header: {'If-Match': `"v${item.version}"`}},
    body: {decision, expected_binding_hash: item.approval_binding_hash, reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  notifySecurityStateChanged();
  return result.data;
}

export async function startConnectionOAuth(connectionId: string, payload: {flow: 'authorization_code_pkce' | 'device_code' | 'client_credentials'; authorization_endpoint?: string; token_endpoint: string; device_authorization_endpoint?: string; client_id: string; scopes?: string[]; resource: string}) {
  const result = await api.POST('/admin/v1/connections/{connectionId}/oauth/start', {params: {path: {connectionId}}, body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getEffectivePolicy(projectId?: string, environmentId?: string) {
  const result = await api.GET('/admin/v1/policies/effective', {params: {query: {project_id: projectId || undefined, env_id: environmentId || undefined}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return {policy: result.data, etag: result.response.headers.get('ETag') ?? versionTag(result.data.version)};
}

export async function updatePolicy(policy: Policy, etag: string, payload: Policy) {
  const result = await api.PUT('/admin/v1/policies/{policyId}', {
    params: {path: {policyId: policy.id}, header: {'If-Match': etag}}, body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return {policy: result.data, etag: result.response.headers.get('ETag') ?? versionTag(result.data.version)};
}

export async function listVirtualKeys(projectId: string, environmentId: string) {
  const rows: Key[] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/virtual-keys', {params: {query: {project_id: projectId, env_id: environmentId, limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function createVirtualKey(payload: components['schemas']['VirtualKeyCreateRequest']) {
  const result = await api.POST('/admin/v1/virtual-keys', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateVirtualKey(
  key: Key,
  payload: NonNullable<operations['updateVirtualKey']['requestBody']>['content']['application/json'],
) {
  const result = await api.PATCH('/admin/v1/virtual-keys/{keyId}', {
    params: {path: {keyId: key.id}, header: {'If-Match': versionTag(key.version)}},
    body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function rotateVirtualKey(key: Key, graceWindowSeconds: number) {
  const result = await api.POST('/admin/v1/virtual-keys/{keyId}/rotate', {
    params: {path: {keyId: key.id}, header: {'If-Match': versionTag(key.version)}}, body: {grace_window_seconds: graceWindowSeconds},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function revokeVirtualKey(key: Key, mode: 'GRACEFUL_DRAIN' | 'EMERGENCY_ABORT_STREAMS', reason: string) {
  const result = await api.POST('/admin/v1/virtual-keys/{keyId}/revoke', {
    params: {path: {keyId: key.id}, header: {'If-Match': versionTag(key.version)}}, body: {mode, reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listMembers(projectId?: string) {
  const rows: Member[] = [];
  let cursor: string | undefined;
  do {
    const result = await api.GET('/admin/v1/members', {params: {query: {project_id: projectId || undefined, limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    cursor = result.data.next_cursor ?? undefined;
  } while (cursor);
  return rows;
}

export async function createMember(
  email: string,
  memberRoles: components['schemas']['RbacRole'][],
  projectIds?: string[],
) {
  const result = await api.POST('/admin/v1/members', {
    body: {
      email,
      kind: 'HUMAN',
      roles: memberRoles,
      ...(projectIds && projectIds.length > 0 ? {project_ids: projectIds} : {}),
    },
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function issueMemberEnrollmentToken(memberId: string) {
  const result = await api.POST('/admin/v1/members/{memberId}/enrollment-token', {
    params: {path: {memberId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateMemberRoles(
  member: Member,
  roles: components['schemas']['RbacRole'][],
  projectIds?: string[],
) {
  const result = await api.PATCH('/admin/v1/members/{memberId}/roles', {
    params: {path: {memberId: member.id}, header: {'If-Match': versionTag(member.version)}},
    body: {
      roles,
      ...(projectIds !== undefined ? {project_ids: projectIds} : {}),
    },
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listRecentTraces(environmentId: string) {
  const oneHourAgo = Date.now() - 60 * 60 * 1000;
  const rows: components['schemas']['TraceSummary'][] = [];
  let cursor: string | undefined;
  for (let page = 0; page < 5; page += 1) {
    const result = await api.GET('/admin/v1/traces', {params: {query: {env_id: environmentId, limit: 100, cursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    let reachedCutoff = false;
    for (const row of result.data.data) {
      if (Date.parse(row.created_at) >= oneHourAgo) {
        rows.push(row);
      } else {
        reachedCutoff = true;
      }
    }
    cursor = result.data.next_cursor ?? undefined;
    if (!cursor || reachedCutoff) break;
  }
  return rows;
}

export async function listTracePage(environmentId: string, model?: string, cursor?: string) {
  const rows: components['schemas']['TraceSummary'][] = [];
  let nextCursor = cursor;
  for (let page = 0; page < 2; page += 1) {
    const result = await api.GET('/admin/v1/traces', {params: {query: {env_id: environmentId || undefined, model: model || undefined, limit: 100, cursor: nextCursor}}});
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    rows.push(...result.data.data);
    nextCursor = result.data.next_cursor ?? undefined;
    if (!nextCursor) break;
  }
  return {data: rows, nextCursor};
}

export async function getTraceWaterfall(requestId: string) {
  const result = await api.GET('/admin/v1/traces/{requestId}', {params: {path: {requestId}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listBudgets(projectId?: string, includeAncestors?: boolean) {
  const result = await api.GET('/admin/v1/budgets', {
    params: {
      query: {
        project_id: projectId || undefined,
        include_ancestors: projectId && includeAncestors ? true : undefined,
        limit: 100,
      },
    },
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function createBudget(
  budgetId: string,
  payload: {
    scope_tier: components['schemas']['BudgetResource']['scope_tier'];
    scope_id: string;
    hard_limit_micros: number;
    period: components['schemas']['BudgetResource']['period'];
    soft_warning_percents?: number[];
  },
) {
  const result = await api.PUT('/admin/v1/budgets/{budgetId}', {
    params: {path: {budgetId}, header: {'If-Match': '"v1"'}},
    body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateBudget(budget: components['schemas']['BudgetResource'], hardLimitMicros: number) {
  const result = await api.PUT('/admin/v1/budgets/{budgetId}', {
    params: {path: {budgetId: budget.id}, header: {'If-Match': `"v${budget.version}"`}},
    body: {scope_tier: budget.scope_tier, scope_id: budget.scope_id, hard_limit_micros: hardLimitMicros, period: budget.period, soft_warning_percents: budget.soft_warning_percents},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteBudget(budget: components['schemas']['BudgetResource']) {
  const result = await api.DELETE('/admin/v1/budgets/{budgetId}', {
    params: {path: {budgetId: budget.id}, header: {'If-Match': versionTag(budget.version)}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
}

/**
 * TP-IMP-0092 (FEAT-124/PG-006): same-origin playground dispatch
 * through the admin-listen bridge (`POST /admin/v1/playground/dispatch`,
 * deliberately outside the frozen OpenAPI surface). The ephemeral
 * pg-* key travels in `X-Playground-VKey`; the bridge binds it to a
 * governed Data Plane handler and streams the raw response back, so
 * SSE dialects keep live chunk delivery with zero CORS relaxation.
 */
export async function dispatchPlaygroundTurn(args: {
  ephemeralKey: string;
  targetPath: string;
  method?: 'GET' | 'POST';
  body?: unknown;
  accept?: string;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}): Promise<Response> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    'X-Playground-VKey': args.ephemeralKey,
    'X-CSRF-Token': getCsrfToken() ?? '',
  };
  if (args.accept) headers.Accept = args.accept;
  if (args.headers) {
    for (const [name, value] of Object.entries(args.headers)) headers[name] = value;
  }
  return fetch('/admin/v1/playground/dispatch', {
    method: 'POST',
    credentials: 'same-origin',
    headers,
    signal: args.signal,
    body: JSON.stringify({target_path: args.targetPath, method: args.method ?? 'POST', body: args.body ?? {}}),
  });
}

/** Awaited server-side revocation (End Session / scope change). */
export async function revokePlaygroundSession(sessionId: string) {
  const result = await api.POST('/admin/v1/playground/sessions/{sessionId}/revoke', {
    params: {path: {sessionId}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
  return result.data;
}

/** Fire-and-forget revocation for `pagehide` (keepalive fetch). */
export function revokePlaygroundSessionKeepalive(sessionId: string): void {
  try {
    void fetch(`/admin/v1/playground/sessions/${encodeURIComponent(sessionId)}/revoke`, {
      method: 'POST',
      credentials: 'same-origin',
      keepalive: true,
      headers: {'Content-Type': 'application/json', 'X-CSRF-Token': getCsrfToken() ?? ''},
      body: '{}',
    }).catch(() => undefined);
  } catch {
    // Page is unloading; nothing else can be done.
  }
}

export async function getUsageChargebackSummary(groupBy: 'project' | 'env' | 'key' | 'model') {
  const result = await api.GET('/admin/v1/usage/summary', {params: {query: {group_by: groupBy}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function exportUsageChargeback(
  format: 'csv' | 'json',
  groupBy: 'project' | 'env' | 'key' | 'model' = 'project',
) {
  const result = await api.GET('/admin/v1/usage/export', {
    params: {query: {format, group_by: groupBy}},
    parseAs: format === 'csv' ? 'text' : 'json',
  });
  if (!result.response.ok || result.data === undefined) throw apiError(result.response, result.error);
  const content = typeof result.data === 'string' ? result.data : JSON.stringify(result.data, null, 2);
  return new Blob([content], {type: format === 'csv' ? 'text/csv;charset=utf-8' : 'application/json'});
}

export async function listAuditEvents(action?: string, cursor?: string, chainPartition?: string) {
  const result = await api.GET('/admin/v1/audit-events', {params: {query: {action: action || undefined, chain_partition: chainPartition || undefined, limit: 100, cursor}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return {data: result.data.data, nextCursor: result.data.next_cursor ?? undefined};
}

export async function verifyAuditHashChain() {
  const result = await api.POST('/admin/v1/audit-events/verify');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// TP-IMP-0080 additive audit evidence / compliance clients (PG-010,
// FEAT-070/071/072/074). Existing signatures above are unchanged.

export async function verifyAuditChainPartition(chainPartition?: string) {
  const result = await api.POST('/admin/v1/audit-events/verify', {
    params: {query: {chain_partition: chainPartition || undefined}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function exportAuditChain(chainPartition?: string): Promise<Blob> {
  const result = await api.GET('/admin/v1/audit-events/export', {
    params: {query: {chain_partition: chainPartition || undefined}},
    parseAs: 'text',
  });
  if (!result.response.ok || result.data === undefined) throw apiError(result.response, result.error);
  return new Blob([result.data as string], {type: 'application/x-ndjson;charset=utf-8'});
}

export async function listAuditPartitionSeals(chainPartition?: string) {
  const result = await api.GET('/admin/v1/audit-events/seals', {
    params: {query: {chain_partition: chainPartition || undefined}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function createComplianceEvidencePack(frameworks?: Array<'eu-ai-act' | 'iso42001' | 'soc2' | 'hipaa'>): Promise<Blob> {
  const result = await api.POST('/admin/v1/compliance/evidence-packs', {
    body: {frameworks},
    parseAs: 'blob',
  });
  if (!result.response.ok || result.data === undefined) throw apiError(result.response, result.error);
  return result.data as unknown as Blob;
}

export async function verifyComplianceEvidencePack(zip: Blob) {
  const result = await api.POST('/admin/v1/compliance/evidence-packs/verify', {
    body: zip as unknown as string,
    headers: {'Content-Type': 'application/zip'},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getComplianceProfile(orgId: string) {
  const result = await api.GET('/admin/v1/organizations/{orgId}/compliance-profile', {
    params: {path: {orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function patchComplianceProfile(
  orgId: string,
  version: number,
  body: components['schemas']['ComplianceProfilePatchRequest'],
) {
  const result = await api.PATCH('/admin/v1/organizations/{orgId}/compliance-profile', {
    params: {path: {orgId}, header: {'If-Match': versionTag(version)}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getErasureCertificate(orgId: string) {
  const result = await api.GET('/admin/v1/ops/erasure-certificates/{orgId}', {
    params: {path: {orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function triggerKillSwitch(payload: components['schemas']['KillSwitchTriggerRequest']) {
  const result = await api.POST('/admin/v1/kill-switches', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  notifySecurityStateChanged();
  return result.data;
}

export async function listKillSwitches() {
  const result = await api.GET('/admin/v1/kill-switches', {params: {query: {active_only: true}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function clearKillSwitch(item: components['schemas']['KillSwitchResource'], clear_reason: string) {
  const result = await api.DELETE('/admin/v1/kill-switches/{switchId}', {
    params: {path: {switchId: item.id}, query: {org_id: item.org_id ?? undefined}},
    body: {expected_version: item.version, clear_reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  notifySecurityStateChanged();
  return result.data;
}

export async function getKillSwitchBlastRadius(target_type: 'PROJECT' | 'VIRTUAL_KEY' | 'EXTENSION' | 'PROVIDER_CONNECTION', target_id: string) {
  const result = await api.GET('/admin/v1/blast-radius', {params: {query: {target_type, target_id}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getClusterOpsStatus() {
  const result = await api.GET('/admin/v1/ops/cluster-status');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function createEncryptedBackup() {
  const result = await api.POST('/admin/v1/ops/backups');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function runUpgradePreflight(targetCoreVersion: string) {
  const result = await api.POST('/admin/v1/ops/upgrades/preflight', {body: {target_core_version: targetCoreVersion}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getReadinessProbe() {
  const response = await fetch(new URL('/readyz', window.location.origin), {credentials: 'same-origin', headers: {Accept: 'application/json'}});
  const data = await response.json() as {status?: string; config_epoch?: number; snapshot_age_ms?: number};
  return {ready: response.ok && (data.status === 'ok' || data.status === 'ready'), status: data.status ?? (response.ok ? 'unknown' : `HTTP ${response.status}`), configEpoch: data.config_epoch, snapshotAgeMs: data.snapshot_age_ms};
}

export async function createOrganization(name: string, slug: string) {
  const result = await api.POST('/admin/v1/organizations', {body: {name, slug}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteOrganization(org: components['schemas']['Organization'], confirmSlug: string, reason: string) {
  const result = await api.DELETE('/admin/v1/organizations/{orgId}', {
    params: {path: {orgId: org.id}, header: {'If-Match': versionTag(org.version)}},
    body: {confirm_slug: confirmSlug, reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function finalizeOrganizationErasure(orgId: string) {
  const result = await api.POST('/admin/v1/organizations/{orgId}/finalize-erasure', {
    params: {path: {orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// TP-IMP-0076 telemetry retention/exporters/sampling (FEAT-050/051/052).
export async function getRetentionSettings() {
  const result = await api.GET('/admin/v1/settings/retention');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateRetentionSettings(
  body: {trace_metadata_ttl_days: number; audit_ledger_ttl_days: number; debug_payload_capture_enabled: boolean; debug_payload_ttl_hours: number},
  version: number,
) {
  const result = await api.PUT('/admin/v1/settings/retention', {
    params: {header: {'If-Match': versionTag(version)}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function runRetention(dryRun: boolean) {
  const result = await api.POST('/admin/v1/ops/retention/run', {body: {dry_run: dryRun}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getTelemetryExporters() {
  const result = await api.GET('/admin/v1/settings/telemetry-exporters');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export type TelemetryExporterPreset = {
  name: string;
  protocol: 'otlp-http' | 'otlp-grpc';
  endpoint: string;
  allow_private_ip?: boolean;
  allowed_cidrs?: string[];
};

export async function updateTelemetryExporters(presets: TelemetryExporterPreset[], version: number) {
  const result = await api.PUT('/admin/v1/settings/telemetry-exporters', {
    params: {header: {'If-Match': versionTag(version)}},
    body: {presets},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteTelemetryExporters(version: number) {
  const result = await api.DELETE('/admin/v1/settings/telemetry-exporters', {
    params: {header: {'If-Match': versionTag(version)}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function testTelemetryExporter(body: {
  preset_name?: string;
  endpoint?: string;
  allow_private_ip?: boolean;
  allowed_cidrs?: string[];
}) {
  const result = await api.POST('/admin/v1/settings/telemetry-exporters/test', {body});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getTelemetrySampling() {
  const result = await api.GET('/admin/v1/settings/telemetry-sampling');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateTelemetrySampling(
  body: {healthy_sample_rate_bps: number; archive_sink_configured?: boolean; eu_ai_act_high_risk_mode?: boolean},
  version: number,
) {
  const result = await api.PUT('/admin/v1/settings/telemetry-sampling', {
    params: {header: {'If-Match': versionTag(version)}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// TP-IMP-0077 pre-egress guardrails (FEAT-054..057/136).
export type GuardrailConnectorKind =
  | 'ONNX_GLINER_SIDECAR'
  | 'NEMO_SIDECAR'
  | 'BEDROCK'
  | 'AZURE_AI_SHIELD'
  | 'MODEL_ARMOR'
  | 'LAKERA';

export type GuardrailConnector = {
  id: string;
  kind: GuardrailConnectorKind;
  model?: string;
  endpoint?: string;
  region?: string;
  multi_region: boolean;
  baa_covered: boolean;
  upstream_zdr_verified: boolean;
  restricted_jurisdictions?: string[];
  barred_jurisdictions?: string[];
  license_allows_use: boolean;
  enabled: boolean;
  references?: number;
};

export async function listGuardrailTemplates() {
  const result = await api.GET('/admin/v1/guardrails/templates');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function testGuardrail(body: {
  text: string;
  stage?: '' | 'input' | 'mcp_tool_result';
  tokenize?: boolean;
  custom_rules?: {name: string; pattern: string}[];
}) {
  const result = await api.POST('/admin/v1/guardrails/test', {body});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function validateGuardrailClassification(body: {
  class: 'CONFIDENTIALITY_BLOCKING' | 'SECRET_LEAK_PREVENTION' | 'PII_REDACTION' | 'CONTENT_MODERATION';
  mode: 'FAIL_CLOSED' | 'SPECULATIVE_PARALLEL' | 'FAIL_OPEN';
  tokenization?: 'BLOCK' | 'REVERSIBLE_TOKENIZE_RAM' | 'REDACT';
  allow_vendor_hosted_mcp_domains?: boolean;
  require_hipaa_baa?: boolean;
  require_upstream_zdr?: boolean;
  block_unmanaged_remote_mcp?: boolean;
}) {
  const result = await api.POST('/admin/v1/guardrails/classification/validate', {body});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listGuardrailConnectors() {
  const result = await api.GET('/admin/v1/guardrails/connectors');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function createGuardrailConnector(body: GuardrailConnector) {
  const result = await api.POST('/admin/v1/guardrails/connectors', {body});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateGuardrailConnector(connectorId: string, body: GuardrailConnector) {
  const result = await api.PATCH('/admin/v1/guardrails/connectors/{connectorId}', {
    params: {path: {connectorId}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteGuardrailConnector(connectorId: string) {
  const result = await api.DELETE('/admin/v1/guardrails/connectors/{connectorId}', {
    params: {path: {connectorId}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
  return result.data;
}

export async function probeGuardrailConnector(connectorId: string) {
  const result = await api.POST('/admin/v1/guardrails/connectors/{connectorId}/probe', {
    params: {path: {connectorId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listSecurityIncidents() {
  const result = await api.GET('/admin/v1/security/incidents');
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// TP-IMP-0078 cryptographic custody & privacy (FEAT-134/135/137).
export type HpkeDebugCapsule = components['schemas']['HpkeDebugCapsuleView'];
export type LegalHold = components['schemas']['LegalHoldView'];
export type LegalHoldCreateBody = components['schemas']['LegalHoldCreateRequest'];
export type CapsuleKEMSuite = 'DHKEM_P256_HKDF_SHA256' | 'MLKEM768_P256_HKDF_SHA256' | 'FIPS_ONLY_ECDH_P256_GCM';
export type CapsuleCustodyMode = 'RECIPIENT_HPKE_PRIMARY' | 'FOUR_EYES_VAULT_SESSION';

export async function registerCapsuleRecipientKey(orgId: string | undefined, body: {
  key_id: string;
  kem_suite: CapsuleKEMSuite;
  public_key_b64: string;
}) {
  const result = await api.POST('/admin/v1/debug-capsules/recipient-key', {
    params: {query: {org_id: orgId}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function captureDebugCapsule(orgId: string | undefined, body: {
  project_id: string;
  request_id: string;
  subject_pseudonym?: string;
  payload_json: string;
  capsule_ttl_hours: number;
  custody_mode?: CapsuleCustodyMode;
  proposer_principal_id?: string;
  approver_principal_id?: string;
}) {
  const result = await api.POST('/admin/v1/debug-capsules', {
    params: {query: {org_id: orgId}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listDebugCapsules(orgId: string | undefined, projectId?: string) {
  const result = await api.GET('/admin/v1/debug-capsules', {
    params: {query: {org_id: orgId, project_id: projectId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function exportDebugCapsule(orgId: string | undefined, projectId: string, capsuleId: string) {
  const result = await api.POST('/admin/v1/debug-capsules/{capsuleId}/export', {
    params: {path: {capsuleId}, query: {org_id: orgId, project_id: projectId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function shredDebugCapsule(orgId: string | undefined, projectId: string, capsuleId: string) {
  const result = await api.DELETE('/admin/v1/debug-capsules/{capsuleId}', {
    params: {path: {capsuleId}, query: {org_id: orgId, project_id: projectId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function erasePrivacySubject(orgId: string | undefined, subjectRef: string) {
  const result = await api.POST('/admin/v1/privacy/subjects/{subjectRef}/erase', {
    params: {path: {subjectRef}, query: {org_id: orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function createLegalHold(orgId: string | undefined, body: LegalHoldCreateBody) {
  const result = await api.POST('/admin/v1/legal-holds', {
    params: {query: {org_id: orgId}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function listLegalHolds(orgId: string | undefined) {
  const result = await api.GET('/admin/v1/legal-holds', {
    params: {query: {org_id: orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getLegalHold(orgId: string | undefined, matterId: string) {
  const result = await api.GET('/admin/v1/legal-holds/{matterId}', {
    params: {path: {matterId}, query: {org_id: orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function approveLegalHold(orgId: string | undefined, matterId: string, ifMatch: string) {
  const result = await api.POST('/admin/v1/legal-holds/{matterId}/approve', {
    params: {path: {matterId}, query: {org_id: orgId}, header: {'If-Match': ifMatch}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function renewLegalHoldReview(orgId: string | undefined, matterId: string, ifMatch: string, periodicReviewDueAtMs: number) {
  const result = await api.PATCH('/admin/v1/legal-holds/{matterId}', {
    params: {path: {matterId}, query: {org_id: orgId}, header: {'If-Match': ifMatch}},
    body: {periodic_review_due_at_ms: periodicReviewDueAtMs},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function initiateLegalHoldRelease(orgId: string | undefined, matterId: string, ifMatch: string) {
  const result = await api.POST('/admin/v1/legal-holds/{matterId}/release', {
    params: {path: {matterId}, query: {org_id: orgId}, header: {'If-Match': ifMatch}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function approveLegalHoldRelease(orgId: string | undefined, matterId: string, ifMatch: string) {
  const result = await api.POST('/admin/v1/legal-holds/{matterId}/release/approve', {
    params: {path: {matterId}, query: {org_id: orgId}, header: {'If-Match': ifMatch}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function archiveLegalHoldRecord(orgId: string | undefined, matterId: string, record: string) {
  const result = await api.POST('/admin/v1/legal-holds/{matterId}/archive', {
    params: {path: {matterId}, query: {org_id: orgId}},
    body: {record},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// TP-IMP-0079 DOM-11 governance queue + fence client (FEAT-068/069/073).
export type AdminChangeRequest = components['schemas']['AdminChangeRequestResource'];
export type GovernanceStatus = components['schemas']['GovernanceStatusResource'];
export type GovernanceFenceDecision = components['schemas']['GovernanceFenceDecisionResource'];

export async function listChangeRequests(orgId: string | undefined, state?: AdminChangeRequest['state']) {
  const result = await api.GET('/admin/v1/change-requests', {
    params: {query: {org_id: orgId, state, limit: 100}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.data;
}

export async function getChangeRequest(orgId: string | undefined, requestId: string) {
  const result = await api.GET('/admin/v1/change-requests/{requestId}', {
    params: {path: {requestId}, query: {org_id: orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function diffPreviewChangeRequest(
  orgId: string | undefined,
  requestId: string,
  currentState: {[key: string]: unknown},
) {
  const result = await api.POST('/admin/v1/change-requests/{requestId}/diff-preview', {
    params: {path: {requestId}, query: {org_id: orgId}},
    body: {current_state: currentState},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function cancelChangeRequest(orgId: string | undefined, request: AdminChangeRequest, reason?: string) {
  const result = await api.POST('/admin/v1/change-requests/{requestId}/cancel', {
    params: {path: {requestId: request.id}, query: {org_id: orgId}, header: {'If-Match': versionTag(request.version)}},
    body: {reason},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function decideChangeRequest(
  orgId: string | undefined,
  request: AdminChangeRequest,
  decision: 'APPROVE' | 'REJECT',
  reason: string,
  currentBaseEtag?: string,
) {
  const result = await api.POST('/admin/v1/change-requests/{requestId}/decide', {
    params: {path: {requestId: request.id}, query: {org_id: orgId}, header: {'If-Match': versionTag(request.version)}},
    body: {decision, reason, current_base_etag: currentBaseEtag},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function getGovernanceStatus(orgId: string | undefined) {
  const result = await api.GET('/admin/v1/governance/status', {
    params: {query: {org_id: orgId}},
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function evaluateGovernanceFence(
  orgId: string | undefined,
  body: components['schemas']['GovernanceFenceEvaluateRequest'],
) {
  const result = await api.POST('/admin/v1/governance/fence-evaluate', {
    params: {query: {org_id: orgId}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function attestConnectionCompliance(
  orgId: string | undefined,
  connectionId: string,
  body: {baa_covered?: boolean; upstream_zdr_verified?: boolean},
) {
  const result = await api.POST('/admin/v1/connections/{connectionId}/compliance-attestation', {
    params: {path: {connectionId}, query: {org_id: orgId}},
    body,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}
