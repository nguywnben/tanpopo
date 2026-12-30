import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/react';
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest';
import {I18nProvider} from '../../i18n/I18nProvider';
import {RouterProvider} from '../../router/RouterContext';
import {ThemeProvider} from '../../styles/theme';
import {PlaygroundPage} from './PlaygroundPage';
import {
  createPlaygroundSession,
  dispatchPlaygroundTurn,
  revokePlaygroundSession,
} from '../../api/managementClient';

vi.mock('../../api/managementClient', () => ({
  createPlaygroundSession: vi.fn(async () => ({
    session_id: 'sess_1',
    ephemeral_virtual_key: 'vk_tp_test',
    env_id: 'env_1',
    expires_at: '2999-01-01T00:00:00Z',
    max_budget_micros: 500000,
  })),
  dispatchPlaygroundTurn: vi.fn(),
  getTraceWaterfall: vi.fn(async () => ({
    request_id: 'req_test_1',
    plane: 'PROVIDER',
    route_slug: 'support-router',
    status_code: 200,
    error_code: null,
    usage_accuracy: 'EXACT',
    total_cost_micros: 120,
    ttft_ms: 10,
    duration_ms: 50,
    has_debug_payload: false,
    waterfall_stages: [
      {stage: 'auth', duration_ms: 2, outcome: 'ok'},
      {stage: 'provider', duration_ms: 44, outcome: 'ok'},
    ],
    created_at: '2026-11-20T08:00:00Z',
  })),
  listRoutesForEnvironment: vi.fn(async () => [{slug: 'support-router'}]),
  revokePlaygroundSession: vi.fn(async () => ({session_id: 'sess_1', state: 'REVOKED'})),
  revokePlaygroundSessionKeepalive: vi.fn(),
}));

vi.mock('../../api/client', () => ({
  getAdminSession: vi.fn(async () => ({csrf_token: 'csrf-test'})),
  subscribeCrossTabLogout: vi.fn(() => () => undefined),
  subscribeOrgCachePurge: vi.fn(() => () => undefined),
}));

const dispatchMock = vi.mocked(dispatchPlaygroundTurn);
const createMock = vi.mocked(createPlaygroundSession);
const revokeMock = vi.mocked(revokePlaygroundSession);

function sseResponse(lines: string[], traceId = 'req_test_1'): Response {
  const stream = new ReadableStream({
    start(controller) {
      const encoder = new TextEncoder();
      for (const line of lines) controller.enqueue(encoder.encode(`data: ${line}\n\n`));
      controller.close();
    },
  });
  return new Response(stream, {status: 200, headers: {'X-Tanpopo-Trace-Id': traceId}});
}

function wrap(roles: string[] = ['DEVELOPER']) {
  return render(
    <ThemeProvider>
      <RouterProvider>
        <I18nProvider>
          <PlaygroundPage pathname="/devtools/playground" projectId="proj_1" environmentId="env_1" roles={roles as never} />
        </I18nProvider>
      </RouterProvider>
    </ThemeProvider>,
  );
}

describe('TP-IMP-0092 Studio Playground (FEAT-124)', () => {
  beforeEach(() => {
    window.history.replaceState(null, '', '/devtools/playground');
    vi.clearAllMocks();
    createMock.mockResolvedValue({
      session_id: 'sess_1',
      ephemeral_virtual_key: 'vk_tp_test',
      env_id: 'env_1',
      expires_at: '2999-01-01T00:00:00Z',
      max_budget_micros: 500000,
    } as never);
    revokeMock.mockResolvedValue({session_id: 'sess_1', state: 'REVOKED'} as never);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('streams chat turns through the same-origin dispatch bridge and renders TTFT + waterfall', async () => {
    dispatchMock.mockResolvedValue(sseResponse([
      JSON.stringify({choices: [{delta: {content: 'Hel'}}]}),
      JSON.stringify({choices: [{delta: {content: 'lo'}}]}),
      JSON.stringify({choices: [], usage: {prompt_tokens: 3, completion_tokens: 2}}),
      '[DONE]',
    ]));
    wrap();
    fireEvent.change(await screen.findByPlaceholderText(/Enter a test prompt/i), {target: {value: 'Say hello'}});
    await waitFor(() => expect(screen.getByRole('button', {name: /^Send$/})).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', {name: /^Send$/}));
    expect(await screen.findByText('Hello')).toBeInTheDocument();
    expect(dispatchMock).toHaveBeenCalledWith(expect.objectContaining({targetPath: '/v1/chat/completions'}));
    expect(await screen.findByText(/TTFT: 10/)).toBeInTheDocument();
    expect(await screen.findByText(/Tokens out|Output tokens/)).toBeInTheDocument();
    // Inline execution waterfall (no navigation required).
    expect(await screen.findByText(/TPOT: 20/)).toBeInTheDocument();
  });

  it('runs non-streaming embeddings through /v1/embeddings and renders the vector preview', async () => {
    dispatchMock.mockResolvedValue(new Response(
      JSON.stringify({data: [{embedding: [0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7]}], usage: {prompt_tokens: 2}}),
      {status: 200, headers: {'X-Tanpopo-Trace-Id': 'req_emb_1', 'Content-Type': 'application/json'}},
    ));
    wrap();
    await screen.findByPlaceholderText(/Enter a test prompt/i);
    fireEvent.click(screen.getByRole('combobox', {name: 'Dialect'}));
    fireEvent.click(await screen.findByRole('option', {name: 'Embeddings'}));
    fireEvent.change(screen.getByPlaceholderText(/Text to embed/), {target: {value: 'hello vectors'}});
    await waitFor(() => expect(screen.getByRole('button', {name: /^Run$/})).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', {name: /^Run$/}));
    expect(await screen.findByText(/0\.1000/)).toBeInTheDocument();
    expect(screen.getByText(/\(7\)/)).toBeInTheDocument();
    expect(dispatchMock).toHaveBeenCalledWith(expect.objectContaining({targetPath: '/v1/embeddings'}));
  });

  it('revokes the ephemeral key server-side before clearing session state on End Session', async () => {
    dispatchMock.mockResolvedValue(sseResponse([JSON.stringify({choices: [{delta: {content: 'hi'}}]}), '[DONE]']));
    let resolveRevoke: (value: Awaited<ReturnType<typeof revokePlaygroundSession>>) => void = () => undefined;
    revokeMock.mockImplementation(() => new Promise(resolve => { resolveRevoke = resolve; }));
    wrap();
    fireEvent.change(await screen.findByPlaceholderText(/Enter a test prompt/i), {target: {value: 'hi'}});
    await waitFor(() => expect(screen.getByRole('button', {name: /^Send$/})).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', {name: /^Send$/}));
    const endButton = await screen.findByRole('button', {name: /End session/});
    fireEvent.click(endButton);
    // Revoke in flight: session UI must still be visible (PG-006 ordering).
    expect(revokeMock).toHaveBeenCalledWith('sess_1');
    expect(screen.getByRole('button', {name: /Ending session|End session/})).toBeInTheDocument();
    resolveRevoke({session_id: 'sess_1', state: 'REVOKED'});
    await waitFor(() => expect(screen.queryByRole('button', {name: /End session/})).toBeNull());
  });

  it('keeps the session visible and surfaces localized failure when revoke fails', async () => {
    dispatchMock.mockResolvedValue(sseResponse([JSON.stringify({choices: [{delta: {content: 'hi'}}]}), '[DONE]']));
    revokeMock.mockRejectedValue(new Error('boom'));
    wrap();
    fireEvent.change(await screen.findByPlaceholderText(/Enter a test prompt/i), {target: {value: 'hi'}});
    await waitFor(() => expect(screen.getByRole('button', {name: /^Send$/})).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', {name: /^Send$/}));
    fireEvent.click(await screen.findByRole('button', {name: /End session/}));
    expect(await screen.findByText(/Could not revoke the session key/)).toBeInTheDocument();
    expect(screen.getByRole('button', {name: /End session/})).toBeInTheDocument();
  });

  it('renders EXPIRED state and blocks sends once the ephemeral session lapses', async () => {
    createMock.mockResolvedValue({
      session_id: 'sess_old',
      ephemeral_virtual_key: 'vk_tp_old',
      env_id: 'env_1',
      expires_at: '2020-01-01T00:00:00Z',
      max_budget_micros: 500000,
    } as never);
    dispatchMock.mockResolvedValue(sseResponse([JSON.stringify({choices: [{delta: {content: 'hi'}}]}), '[DONE]']));
    wrap();
    fireEvent.change(await screen.findByPlaceholderText(/Enter a test prompt/i), {target: {value: 'hi'}});
    await waitFor(() => expect(screen.getByRole('button', {name: /^Send$/})).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', {name: /^Send$/}));
    expect(await screen.findByText(/Session expired/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('button', {name: /^Send$/})).toHaveAttribute('aria-disabled', 'true'));
  });

  it('runs the governed MCP two-step handshake (initialize -> tools/list with session header)', async () => {
    const initResponse = new Response(
      JSON.stringify({jsonrpc: '2.0', id: 1, result: {protocolVersion: '2025-03-26'}}),
      {status: 200, headers: {'Content-Type': 'application/json', 'Mcp-Session-Id': 'mcp-session-xyz'}},
    );
    const listResponse = new Response(
      JSON.stringify({jsonrpc: '2.0', id: 2, result: {tools: [{name: 'echo_tool', description: 'Echoes input'}]}}),
      {status: 200, headers: {'Content-Type': 'application/json'}},
    );
    dispatchMock.mockResolvedValueOnce(initResponse).mockResolvedValueOnce(listResponse);
    wrap();
    await screen.findByPlaceholderText(/Enter a test prompt/i);
    fireEvent.click(screen.getByRole('combobox', {name: 'Dialect'}));
    fireEvent.click(await screen.findByRole('option', {name: 'MCP tools'}));
    fireEvent.click(screen.getByRole('button', {name: /^Run$/}));
    expect(await screen.findByText(/echo_tool/)).toBeInTheDocument();
    expect(dispatchMock).toHaveBeenCalledTimes(2);
    expect(dispatchMock).toHaveBeenLastCalledWith(expect.objectContaining({
      targetPath: '/mcp',
      headers: {'Mcp-Session-Id': 'mcp-session-xyz'},
    }));
  });

  it('gates the playground behind PermissionBoundary for unauthorized roles', async () => {
    wrap([]);
    expect(await screen.findByText(/restricted|not available|access/i)).toBeInTheDocument();
    expect(screen.queryByRole('button', {name: /^Send$/})).toBeNull();
  });
});
