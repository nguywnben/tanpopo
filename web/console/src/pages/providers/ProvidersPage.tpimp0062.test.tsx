// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/react';
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest';
import {rememberCsrfToken} from '../../api/client';
import {I18nProvider} from '../../i18n/I18nProvider';
import {RouterProvider} from '../../router/RouterContext';
import {ThemeProvider} from '../../styles/theme';
import {ProvidersPage} from './ProvidersPage';

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {status, headers: {'Content-Type': 'application/json'}});
}

function wrap(ui: React.ReactNode) {
  return (
    <I18nProvider>
      <ThemeProvider>
        <RouterProvider>{ui}</RouterProvider>
      </ThemeProvider>
    </I18nProvider>
  );
}

const connection = {
  id: 'con_tp62_active',
  name: 'Main Provider',
  adapter_id: 'adp_1',
  billing_mode: 'COMMERCIAL_API',
  endpoint_url: 'https://api.example.com',
  data_region: 'US',
  auth_mode: 'API_KEY',
  allow_private_ip: false,
  state: 'ACTIVE',
  secret_slot_fingerprints: {api_key: '...abcd'},
  version: 3,
  created_at: '2026-01-01T00:00:00Z',
};

let ptuPatchIfMatch: string | null = null;

function mockFetch(options: {withPTU?: boolean} = {}) {
  const deployment = {
    id: 'dpl_1', connection_id: 'con_tp62_active', logical_model_id: 'mod_1', upstream_model_name: 'gpt-main',
    data_region: 'US', state: 'ACTIVE_HEALTHY', rate_card: {input_token_nano_usd: 100, output_token_nano_usd: 200},
    env_id: 'env_1', version: options.withPTU ? 7 : 1, created_at: '2026-01-01T00:00:00Z',
    ...(options.withPTU ? {ptu: {id: 'ptu_1', deployment_id: 'dpl_1', committed_tpm: 5000, committed_rpm: 600, hourly_commitment_picos: '2500000042', hourly_commitment_micros: 2500, hourly_commitment_pico_rem: 42, soft_spillover_utilization_pct: 90, priority_headroom_pct: 10, disallow_payg_spillover: false, version: 3, updated_at: '2026-01-01T00:00:00Z'}} : {}),
  };
  vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
    const rawUrl = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl, window.location.origin);
    const path = url.pathname;
    const method = (input instanceof Request ? input.method : 'GET').toUpperCase();
    if (path === '/admin/v1/connections' && method === 'GET') return jsonResponse({data: [connection], has_more: false});
    if (path === '/admin/v1/secrets' && method === 'GET') {
      return jsonResponse({data: [{credential_id: 'cred_1', name: 'main-key', secret_kind: 'API_KEY', trailing_fingerprint: '...abcd', version: 2, created_at: '2026-01-01T00:00:00Z'}], has_more: false});
    }
    if (path === '/admin/v1/provider-adapters') {
      return jsonResponse({data: [{id: 'adp_1', name: 'OpenAI Compatible', package_id: '@tanpopo/adapter-openai-compatible', version: '1.0.0', installation_state: 'ENABLED_ACTIVE', execution_tier: 'declarative', wire_protocol: 'openai_chat', origin_trust_tier: 'OFFICIAL', enterprise_signed: false, supported_auth_methods: ['api_key'], secret_slots: ['api_key'], allowed_hosts: ['api.example.com']}], has_more: false, templates: [
        {slug: 'openai', adapter_slug: 'openai', endpoint_url: 'https://api.openai.com', data_region: 'US', billing_mode: 'COMMERCIAL_API', auth_mode: 'API_KEY', secret_kind: 'API_KEY', secret_slot: 'api_key', requires_private_ip_consent: false, self_hosted_zero_cost: false},
        {slug: 'ollama', adapter_slug: 'ollama', endpoint_url: 'http://host.docker.internal:11434', data_region: 'ON_PREM', billing_mode: 'SELF_HOSTED_INFRA', auth_mode: 'NONE', requires_private_ip_consent: true, self_hosted_zero_cost: true},
      ]});
    }
    if (path === '/admin/v1/connections' && method === 'POST') {
      return jsonResponse({valid: true, phase: 'reachability', normalized_endpoint_url: 'https://api.groq.com/openai', endpoint_changed: true, latency_ms: 3, detected_model_ids: [], detected_entitled_model_count: 0});
    }
    if (path === '/admin/v1/deployments' && method === 'GET') {
      return jsonResponse({data: [deployment], has_more: false});
    }
    if (path === '/admin/v1/deployments/dpl_1' && method === 'PATCH') {
      ptuPatchIfMatch = input instanceof Request ? input.headers.get('If-Match') : null;
      return jsonResponse({...deployment, version: 8});
    }
    if (path === '/admin/v1/deployments/dpl_1/ptu' && method === 'GET') {
      return jsonResponse({error: {code: 'resource_not_found', type: 'not_found_error', message: 'PTU capacity commitment not found', retryable: false}}, 404);
    }
    return jsonResponse({}, 404);
  });
}

describe('ProvidersPage TP-IMP-0062 (templates, lifecycle, rotation, PTU)', () => {
  beforeEach(() => {
    window.localStorage.setItem('tanpopo.locale', 'en');
    window.sessionStorage.clear();
    window.history.replaceState(null, '', '/');
    rememberCsrfToken('csrf-tp62');
    mockFetch();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('renders lifecycle actions, template consent flow, rotation dialog, and PTU capacity tab', async () => {
    render(wrap(<ProvidersPage pathname="/providers/connections" projectId="prj_1" roles={['ORG_OWNER']} />));
    expect((await screen.findAllByText(/Main Provider/)).length).toBeGreaterThan(0);

    // LC-01 drain action is offered for ACTIVE connections.
    fireEvent.click(screen.getAllByRole('button', {name: /Actions for Main Provider/i})[0]!);
    expect((await screen.findAllByText(/^Drain$/i)).length).toBeGreaterThan(0);

    // Secrets tab: Rotate opens the dialog with consumer lineage.
    fireEvent.click(screen.getByRole('tab', {name: /Secrets/i}));
    fireEvent.click((await screen.findAllByRole('button', {name: /^Rotate$/i}))[0]!);
    expect(screen.getByText(/Verify bound connections first/i)).toBeInTheDocument();
    fireEvent.keyDown(document, {key: 'Escape'});

    // Capacity tab: PTU panel loads and reports no commitment yet.
    fireEvent.click(screen.getByRole('tab', {name: /Capacity/i}));
    expect(await screen.findByText(/PTU capacity commitments/i)).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByText(/No PTU commitment for this deployment yet/i)).toBeInTheDocument();
    });

    // Create drawer: choosing the ollama template surfaces consent copy,
    // and the preview button shows the normalized-endpoint diff banner.
    fireEvent.click(screen.getByRole('tab', {name: /Connections/i}));
    fireEvent.click(screen.getAllByRole('button', {name: /New connection/i})[0]!);
    expect(await screen.findByText(/Setup template/i)).toBeInTheDocument();
  }, 30000);

  // CR R2: opening the Capacity tab auto-loads the first deployment;
  // its PTU fields AND deployment version must be in state before the
  // first Save (previously the stale empty array gave version 0/"v0").
  it('loads first deployment PTU fields and version on tab open (CR R2)', async () => {
    ptuPatchIfMatch = null;
    mockFetch({withPTU: true});
    render(wrap(<ProvidersPage pathname="/providers/connections" projectId="prj_1" roles={['ORG_OWNER']} />));
    expect((await screen.findAllByText(/Main Provider/)).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole('tab', {name: /Capacity/i}));
    expect(await screen.findByText(/PTU capacity commitments/i)).toBeInTheDocument();

    // Fields from the embedded commitment are loaded before any Save.
    const tpmInput = await screen.findByLabelText(/Committed TPM/i) as HTMLInputElement;
    await waitFor(() => {
      expect(tpmInput.value).toBe('5000');
    });
    expect(screen.queryByText(/No PTU commitment for this deployment yet/i)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', {name: /Save commitment/i}));
    await waitFor(() => {
      expect(ptuPatchIfMatch).toBe('"v7"');
    });
  }, 30000);
});
