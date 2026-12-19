// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0060 federation API client (FEAT-061..064). Typed calls use the
// generated OpenAPI client; frozen-target intercept operations (IdP
// handshake test, SCIM token rotation) use same-origin fetch with a
// CSRF token read from the admin session endpoint.
import {api, apiError, getActiveOrgId, getAdminSession} from '../../api/client';
import type {components} from '../../api/generated';

export type IdentityProvider = components['schemas']['IdentityProviderView'];
export type WifTrustPolicy = components['schemas']['WifTrustPolicyView'];
export type ScimToken = components['schemas']['ScimTokenView'];
export type GroupRoleMapping = NonNullable<IdentityProvider['group_role_mappings']>[number];

export async function listIdentityProviders(orgId?: string) {
  const result = await api.GET('/admin/v1/identity-providers', {params: {query: orgId ? {org_id: orgId} : {}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.identity_providers ?? [];
}

export async function createIdentityProvider(payload: IdentityProvider) {
  const result = await api.POST('/admin/v1/identity-providers', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateIdentityProvider(id: string, version: number, payload: Partial<IdentityProvider>) {
  const result = await api.PATCH('/admin/v1/identity-providers/{idpId}', {
    params: {path: {idpId: id}, header: {'If-Match': `"v${version}"`}},
    body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function deleteIdentityProvider(id: string, version: number) {
  const result = await api.DELETE('/admin/v1/identity-providers/{idpId}', {
    params: {path: {idpId: id}, header: {'If-Match': `"v${version}"`}},
  });
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function listScimTokens(orgId?: string) {
  const result = await api.GET('/admin/v1/scim/tokens', {params: {query: orgId ? {org_id: orgId} : {}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.tokens ?? [];
}

export async function createScimToken(name: string) {
  const result = await api.POST('/admin/v1/scim/tokens', {body: {name}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function revokeScimToken(id: string) {
  const result = await api.DELETE('/admin/v1/scim/tokens/{tokenId}', {params: {path: {tokenId: id}}});
  if (!result.response.ok) throw apiError(result.response, result.error);
}

export async function listWifTrustPolicies(orgId?: string) {
  const result = await api.GET('/admin/v1/wif/trust-policies', {params: {query: orgId ? {org_id: orgId} : {}}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data.trust_policies ?? [];
}

export async function createWifTrustPolicy(payload: WifTrustPolicy) {
  const result = await api.POST('/admin/v1/wif/trust-policies', {body: payload});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function updateWifTrustPolicy(id: string, version: number, payload: Partial<WifTrustPolicy>) {
  const result = await api.PATCH('/admin/v1/wif/trust-policies/{policyId}', {
    params: {path: {policyId: id}, header: {'If-Match': `"v${version}"`}},
    body: payload,
  });
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

export async function validatePolicyExpression(expression: string) {
  const result = await api.POST('/admin/v1/policies/validate', {body: {expression}});
  if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
  return result.data;
}

// federationInterceptPost calls a frozen-target intercept operation
// (not present in generated OpenAPI types) with session CSRF.
export async function federationInterceptPost(path: string): Promise<Record<string, unknown>> {
  const session = await getAdminSession();
  const headers: Record<string, string> = {'X-CSRF-Token': session.csrf_token};
  const orgId = getActiveOrgId();
  if (orgId) headers['X-Tanpopo-Org-ID'] = orgId;
  const response = await fetch(path, {method: 'POST', credentials: 'same-origin', headers});
  if (!response.ok) {
    let detail = `HTTP ${response.status}`;
    try {
      const body = await response.json() as {error?: {message?: string}};
      if (body.error?.message) detail = body.error.message;
    } catch {
      // keep status detail
    }
    throw new Error(detail);
  }
  return await response.json() as Record<string, unknown>;
}

export async function testIdentityProvider(id: string) {
  return federationInterceptPost(`/admin/v1/identity-providers/${encodeURIComponent(id)}/test`);
}

export async function rotateScimToken(id: string) {
  return federationInterceptPost(`/admin/v1/scim/tokens/${encodeURIComponent(id)}/rotate`);
}
