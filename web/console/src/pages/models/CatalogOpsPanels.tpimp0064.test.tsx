// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

import {cleanup, fireEvent, render, screen} from '@testing-library/react';
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest';
import {I18nProvider} from '../../i18n/I18nProvider';
import {RouterProvider} from '../../router/RouterContext';
import {ThemeProvider} from '../../styles/theme';
import {
  LicenseGateNotice,
  buildMigrationDiff,
  discoveryRowBlocked,
  lifecycleActionsForState,
} from './CatalogOpsPanels';
import {ModelsPage} from './ModelsPage';
import type {components} from '../../api/generated';

type LogicalModel = components['schemas']['LogicalModel'];

const emptyCaps = {
  streaming: false,
  tool_calling: false,
  parallel_tool_calls: false,
  strict_json_schema: false,
  json_object: false,
  vision: false,
  audio_input: false,
  document_input: false,
  reasoning: false,
  prompt_caching: false,
  embeddings: false,
  rerank: false,
};

function model(overrides: Partial<LogicalModel> = {}): LogicalModel {
  return {
    id: 'lmd_1',
    slug: 'tp64-model',
    display_name: 'TP64 Model',
    context_window: 200000,
    max_output_tokens: 8192,
    assurance_tier: 'VERIFIED',
    capabilities: {...emptyCaps, streaming: true},
    state: 'ACTIVE',
    version: 3,
    ...overrides,
  } as LogicalModel;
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

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {status, headers: {'Content-Type': 'application/json'}});
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('TP-IMP-0064 catalog ops helpers', () => {
  it('maps LC-02 states to legal actions', () => {
    expect(lifecycleActionsForState('ACTIVE')).toEqual(['deprecate', 'drain', 'disable']);
    expect(lifecycleActionsForState('DEPRECATED')).toEqual(['drain', 'disable']);
    expect(lifecycleActionsForState('DISABLED')).toEqual(['enable', 'retire']);
    expect(lifecycleActionsForState('RETIRED')).toEqual(['delete']);
    expect(lifecycleActionsForState('DELETED')).toEqual([]);
    expect(lifecycleActionsForState(undefined)).toEqual([]);
  });

  it('blocks discovered rows on residency, license, or entitlement', () => {
    const base = {
      upstream_model_name: 'm',
      deployment_id: 'dpl_1',
      logical_model_id: 'lmd_1',
      match_confidence_pct: 100,
      entitled: true,
      residency_blocked: false,
      license_allowed: true,
      state: 'DISCOVERED',
      lifecycle_state: 'DISCOVERED',
    };
    expect(discoveryRowBlocked(base)).toBe(false);
    expect(discoveryRowBlocked({...base, residency_blocked: true})).toBe(true);
    expect(discoveryRowBlocked({...base, license_allowed: false})).toBe(true);
    expect(discoveryRowBlocked({...base, entitled: false})).toBe(true);
  });

  it('builds advisor diff text with cost delta', () => {
    const current = model({slug: 'old-model', context_window: 128000});
    const candidate = model({
      id: 'lmd_2',
      slug: 'new-model',
      context_window: 262144,
      capabilities: {...emptyCaps, streaming: true, strict_json_schema: true},
    });
    const diff = buildMigrationDiff(current, candidate, {
      current_model_id: current.id,
      candidate_model_id: candidate.id,
      blocking: false,
      flags: [],
      insufficient_history: false,
      capability_parity_pct: 100,
      missing_capabilities: [],
      context_regression_pct: 0,
      peak_input_tokens: 90000,
      trace_count_30d: 50000,
      current_cost_micros_30d: 5000000,
      candidate_cost_micros_30d: 4500000,
      cost_delta_micros_30d: -500000,
      uncertainty_notice: 'notice',
      horizon: '30d',
    } as components['schemas']['MigrationAdvice']);
    expect(diff.before).toContain('old-model');
    expect(diff.after).toContain('new-model');
    expect(diff.after).toContain('-500000');
  });

  it('renders the license gate notice for restricted models only', () => {
    const {rerender} = render(
      wrap(<LicenseGateNotice models={[model()]} />),
    );
    expect(screen.queryByText(/Weights-license restrictions|Gewichte-Lizenzbeschränkungen/)).toBeNull();
    rerender(wrap(
      <LicenseGateNotice
        models={[model({
          license_class: 'OPEN_RESTRICTED_JURISDICTION',
          restricted_jurisdictions: ['EU'],
          spdx_license_id: 'LicenseRef-Proprietary',
        })]}
      />,
    ));
    expect(screen.getByText(/tp64-model/)).toBeTruthy();
    expect(screen.getByText(/EU/)).toBeTruthy();
  });
});

describe('TP-IMP-0064 ModelsPage lifecycle surface', () => {
  beforeEach(() => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const rawUrl = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const url = new URL(rawUrl, window.location.origin);
      const path = url.pathname;
      if (path === '/admin/v1/models') {
        return jsonResponse({
          data: [model({
            state: 'DEPRECATED',
            sunset_at_ms: 1893456000000,
            license_class: 'OPEN_RESTRICTED_JURISDICTION',
            restricted_jurisdictions: ['EU'],
          })],
          has_more: false,
        });
      }
      if (path === '/admin/v1/deployments') return jsonResponse({data: [], has_more: false});
      if (path === '/admin/v1/connections') return jsonResponse({data: [], has_more: false});
      if (path === '/admin/v1/routes') return jsonResponse({data: [], has_more: false});
      return jsonResponse({}, 404);
    });
  });

  it('shows LC-02 state and license metadata in the models tab', async () => {
    render(wrap(<ModelsPage environmentId="env_1" roles={['ORG_OWNER']} />));
    // Switch to the models tab.
    const tabButton = await screen.findByRole('tab', {name: /Logical models/i}, {timeout: 15000});
    fireEvent.click(tabButton);
    expect((await screen.findAllByText('tp64-model', undefined, {timeout: 15000})).length).toBeGreaterThan(0);
    expect((await screen.findAllByText(/Deprecated/i, undefined, {timeout: 15000})).length).toBeGreaterThan(0);
  }, 30000);
});
