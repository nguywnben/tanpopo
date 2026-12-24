import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/react';
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest';
import {clearCsrfToken, rememberCsrfToken} from '../../api/client';
import {I18nProvider} from '../../i18n/I18nProvider';
import {RouterProvider} from '../../router/RouterContext';
import {ThemeProvider} from '../../styles/theme';
import {TracesPage} from './TracesPage';

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: {'Content-Type': 'application/json'},
  });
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

const TRACE_ROW = {
  request_id: 'trc_0075_ui_1',
  plane: 'PROVIDER',
  route_slug: 'gpt-live',
  deployment_id: 'dep_1',
  data_region: 'US',
  status_code: 502,
  error_code: 'upstream_unavailable',
  usage_accuracy: 'UNSETTLED',
  cost_state: 'UNSETTLED',
  total_cost_micros: 0,
  ttft_ms: 9,
  duration_ms: 17,
  has_debug_payload: false,
  waterfall_stages: [
    {stage: 'auth', duration_ms: 1.5, outcome: 'ok'},
    {stage: 'upstream_ttft', duration_ms: 9, outcome: 'ok'},
    {stage: 'upstream_stream', duration_ms: 8, outcome: 'error'},
  ],
  created_at: '2026-11-26T00:00:00Z',
};

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readonly url: string;
  readyState = 1;
  onmessage: ((event: MessageEvent<string>) => void) | null = null;
  onerror: (() => void) | null = null;
  private listeners = new Map<string, Array<(event: MessageEvent<string>) => void>>();

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (event: MessageEvent<string>) => void) {
    const list = this.listeners.get(type) ?? [];
    list.push(listener);
    this.listeners.set(type, list);
  }

  emit(type: string, data: string) {
    const event = new MessageEvent<string>(type, {data});
    for (const listener of this.listeners.get(type) ?? []) listener(event);
  }

  close() {
    this.readyState = 2;
  }
}

// TP-IMP-0075 FEAT-048/053 console surfaces: URL-backed server filters,
// metadata export download, live SSE tail, and the TDS waterfall.
describe('TracesPage TP-0075 surfaces', () => {
  beforeEach(() => {
    clearCsrfToken();
    rememberCsrfToken('csrf-traces-0075');
    window.localStorage.setItem('tanpopo.locale', 'en');
    window.sessionStorage.clear();
    FakeEventSource.instances = [];
    vi.stubGlobal('EventSource', FakeEventSource);
    URL.createObjectURL = vi.fn(() => 'blob:traces-export');
    URL.revokeObjectURL = vi.fn();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    window.history.replaceState(null, '', '/');
  });

  it('forwards URL filters as server-side query params', async () => {
    window.history.replaceState(null, '', '/observability/traces?status=error&model=gpt-live&plane=PROVIDER');
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      urls.push(url);
      if (url.includes('/admin/v1/traces')) {
        return jsonResponse({data: [TRACE_ROW], has_more: false, facets: {status_counts: {'502': 1}, error_code_counts: {}, plane_counts: {PROVIDER: 1}}});
      }
      return jsonResponse({data: [], has_more: false});
    });

    render(wrap(<TracesPage environmentId="env_1" roles={['ORG_OWNER']} />));
    await screen.findAllByText('trc_0075_ui_1');
    const listUrl = urls.find(u => u.includes('/admin/v1/traces?') || u.includes('/admin/v1/traces&'));
    expect(listUrl).toBeDefined();
    expect(listUrl).toContain('status=error');
    expect(listUrl).toContain('model=gpt-live');
    expect(listUrl).toContain('plane=PROVIDER');
    // MetricStrip facet cell reflects the server facet count.
    expect(screen.getByText('Facet errors')).toBeTruthy();
  });

  it('exports CSV through the metadata export endpoint', async () => {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      urls.push(url);
      if (url.includes('/admin/v1/traces/export')) {
        return new Response('request_id,status_code\ntrc_0075_ui_1,502\n', {
          status: 200,
          headers: {'Content-Type': 'text/csv'},
        });
      }
      if (url.includes('/admin/v1/traces')) {
        return jsonResponse({data: [TRACE_ROW], has_more: false});
      }
      return jsonResponse({data: [], has_more: false});
    });

    render(wrap(<TracesPage environmentId="env_1" roles={['ORG_OWNER']} />));
    await screen.findAllByText('trc_0075_ui_1');
    fireEvent.click(screen.getByText('Export CSV'));
    await waitFor(() => {
      expect(urls.some(u => u.includes('/admin/v1/traces/export') && u.includes('format=csv'))).toBe(true);
    });
  });

  it('starts the SSE live tail and renders streamed rows', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({data: [], has_more: false}));
    render(wrap(<TracesPage environmentId="env_1" roles={['ORG_OWNER']} />));
    await waitFor(() => expect(screen.getByText('Live tail')).toBeTruthy());

    fireEvent.click(screen.getByText('Live tail'));
    expect(FakeEventSource.instances).toHaveLength(1);
    expect(FakeEventSource.instances[0].url).toContain('/admin/v1/traces/stream');

    const source = FakeEventSource.instances[0];
    source.emit('trace', JSON.stringify({
      request_id: 'trc_0075_live_ui',
      project_id: 'prj_1',
      env_id: 'env_1',
      plane: 'PROVIDER',
      route_slug: 'gpt-live',
      status_code: 502,
      error_code: 'upstream_unavailable',
      duration_ms: 21,
      created_at: '2026-11-26T00:01:00Z',
      waterfall_stages: [],
    }));
    await screen.findAllByText('trc_0075_live_ui');
  });

  it('renders the canonical stage labels in the waterfall drawer', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/admin/v1/traces/trc_0075_ui_1')) {
        return jsonResponse(TRACE_ROW);
      }
      if (url.includes('/admin/v1/traces')) {
        return jsonResponse({data: [TRACE_ROW], has_more: false});
      }
      return jsonResponse({data: [], has_more: false});
    });

    render(wrap(<TracesPage environmentId="env_1" roles={['ORG_OWNER']} />));
    const row = (await screen.findAllByText('trc_0075_ui_1'))[0];
    fireEvent.click(row);
    await waitFor(() => {
      expect(screen.getByText('Authentication')).toBeTruthy();
    });
    expect(screen.getByText('Upstream TTFT')).toBeTruthy();
    expect(screen.getByText('1.5 ms')).toBeTruthy();
  });
});
