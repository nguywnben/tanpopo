import {useEffect, useRef, useState} from 'react';
import {Send, Square, Trash2} from 'lucide-react';
import {getAdminSession, subscribeCrossTabLogout, subscribeOrgCachePurge} from '../../api/client';
import {
  createPlaygroundSession,
  dispatchPlaygroundTurn,
  getTraceWaterfall,
  listRoutesForEnvironment,
  revokePlaygroundSession,
  revokePlaygroundSessionKeepalive,
} from '../../api/managementClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {useRouter} from '../../router/RouterContext';
import {RouteTypeahead} from '../../ui/primitives/RouteTypeahead';
import {Banner, Button, CodeBlock, SectionHeader, SelectField, StatusPill, Tabs, TextAreaField, TextField, formatOperationalState, stateTone} from '../../ui/primitives';
import {TraceWaterfall, type TraceStage} from '../../ui/patterns';

type Role = components['schemas']['RbacRole'];
type Trace = components['schemas']['TraceSummary'];
type Turn = {role: 'user' | 'assistant'; content: string};

/** FEAT-124: Studio Playground dialects dispatched same-origin via the bridge. */
type Dialect = 'chat' | 'responses' | 'messages' | 'gemini' | 'embeddings' | 'rerank' | 'mcp';

const DIALECTS: Dialect[] = ['chat', 'responses', 'messages', 'gemini', 'embeddings', 'rerank', 'mcp'];

const DIALECT_LABEL_KEYS: Record<Dialect, string> = {
  chat: 'playground.dialectChat',
  responses: 'playground.dialectResponses',
  messages: 'playground.dialectMessages',
  gemini: 'playground.dialectGemini',
  embeddings: 'playground.dialectEmbeddings',
  rerank: 'playground.dialectRerank',
  mcp: 'playground.dialectMcp',
};

const STREAMING_DIALECTS: ReadonlySet<Dialect> = new Set(['chat', 'responses', 'messages', 'gemini']);

type DialectUsage = {promptTokens?: number; completionTokens?: number};

function toTraceStages(trace: Trace, t: (key: string) => string): TraceStage[] {
  return (trace.waterfall_stages ?? []).map((stage, index) => {
    const key = `traces.stage.${stage.stage}`;
    const translated = t(key);
    return {
      id: `${stage.stage}-${index}`,
      label: translated === key ? stage.stage : translated,
      durationMs: stage.duration_ms,
    };
  });
}

const allowedRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'DEVELOPER'];

export function PlaygroundPage({
  pathname,
  projectId,
  environmentId,
  roles,
}: {
  pathname: string;
  projectId: string;
  environmentId: string;
  roles: Role[];
}) {
  const {navigate} = useRouter();
  const {t, tEnum, tErrorCode, formatNumber, formatTime, formatMicroUSD} = useI18n();
  const activeTab = pathname.startsWith('/devtools/sdk-snippets') ? 'snippets' : 'chat';

  const [availableRoutes, setAvailableRoutes] = useState<string[]>([]);
  const [model, setModel] = useState('');
  const [compareModel, setCompareModel] = useState('');
  const [budget, setBudget] = useState(500000);
  const [prompt, setPrompt] = useState('');
  const [messages, setMessages] = useState<Turn[]>([]);
  const [comparison, setComparison] = useState<{primary: string; secondary: string} | null>(null);
  const [primaryReqId, setPrimaryReqId] = useState('');
  const [compareReqId, setCompareReqId] = useState('');
  const [primaryTrace, setPrimaryTrace] = useState<Trace | null>(null);
  const [compareTrace, setCompareTrace] = useState<Trace | null>(null);
  const [primaryTraceDone, setPrimaryTraceDone] = useState(false);
  const [compareTraceDone, setCompareTraceDone] = useState(false);
  const [budgetExceededHit, setBudgetExceededHit] = useState(false);
  const [session, setSession] = useState<components['schemas']['PlaygroundSessionResponse'] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const abortRef = useRef<AbortController | null>(null);
  const sendSeqRef = useRef(0);
  const sessionRef = useRef<components['schemas']['PlaygroundSessionResponse'] | null>(null);
  const [dialect, setDialect] = useState<Dialect>('chat');
  const [embedInput, setEmbedInput] = useState('');
  const [rerankQuery, setRerankQuery] = useState('');
  const [rerankDocsText, setRerankDocsText] = useState('');
  const [revoking, setRevoking] = useState(false);
  const [primaryUsage, setPrimaryUsage] = useState<DialectUsage | null>(null);
  const [compareUsage, setCompareUsage] = useState<DialectUsage | null>(null);
  const [snippetTab, setSnippetTab] = useState<'curl' | 'python' | 'ts' | 'go' | 'claude' | 'cursor'>('curl');

  useEffect(() => {
    sessionRef.current = session;
  }, [session]);

  // PG-006: pagehide revokes the ephemeral key server-side (keepalive
  // fetch) so a pg-* key never outlives its Studio session.
  useEffect(() => {
    const onPageHide = () => {
      const current = sessionRef.current;
      if (current) revokePlaygroundSessionKeepalive(current.session_id);
    };
    window.addEventListener('pagehide', onPageHide);
    return () => window.removeEventListener('pagehide', onPageHide);
  }, []);

  const authorized = roles.some(role => allowedRoles.includes(role));

  async function clearPlaygroundWorkspace() {
    // PG-006: revoke the ephemeral key server-side BEFORE clearing
    // client state (scope change, org purge, cross-tab logout).
    const current = sessionRef.current;
    if (current) {
      try {
        await revokePlaygroundSession(current.session_id);
      } catch {
        // Best-effort on teardown paths (server logout may have
        // revoked the key already; revoke endpoint is idempotent).
      }
    }
    sendSeqRef.current += 1;
    abortRef.current?.abort();
    abortRef.current = null;
    setBusy(false);
    setSession(null);
    setModel('');
    setCompareModel('');
    setMessages([]);
    setComparison(null);
    setPrimaryReqId('');
    setCompareReqId('');
    setPrimaryTrace(null);
    setCompareTrace(null);
    setPrimaryTraceDone(false);
    setCompareTraceDone(false);
    setPrimaryUsage(null);
    setCompareUsage(null);
    setBudgetExceededHit(false);
    setError('');
    setNotice('');
  }

  useEffect(() => {
    let active = true;
    setAvailableRoutes([]);
    if (!environmentId) return;
    listRoutesForEnvironment(environmentId)
      .then(rows => {
        if (!active) return;
        const slugs = rows.map(r => r.slug);
        setAvailableRoutes(slugs);
        setModel(curr => curr || slugs[0] || '');
      })
      .catch(() => {
        // Manual model entry remains available.
      });
    return () => { active = false; };
  }, [environmentId]);

  useEffect(() => {
    void clearPlaygroundWorkspace();
  }, [projectId, environmentId]);

  useEffect(() => {
    const unsubPurge = subscribeOrgCachePurge(() => {
      void clearPlaygroundWorkspace();
    });
    const unsubLogout = subscribeCrossTabLogout(() => {
      void clearPlaygroundWorkspace();
    });
    return () => {
      unsubPurge();
      unsubLogout();
    };
  }, []);

  async function streamDialectTurn(args: {
    dialect: Dialect;
    ephemeralKey: string;
    targetModel: string;
    history: Turn[];
    embedText: string;
    rerankQuery: string;
    rerankDocs: string[];
    signal: AbortSignal;
    onDelta: (fullText: string) => void;
  }): Promise<{text: string; requestId: string; usage: DialectUsage}> {
    const d = args.dialect;
    const model = args.targetModel.trim();
    let targetPath = '/v1/chat/completions';
    let body: unknown = {model, messages: args.history, stream: true};
    if (d === 'responses') {
      targetPath = '/v1/responses';
      body = {model, input: args.history.map(turn => ({role: turn.role, content: turn.content})), stream: true};
    } else if (d === 'messages') {
      targetPath = '/v1/messages';
      body = {model, max_tokens: 1024, messages: args.history, stream: true};
    } else if (d === 'gemini') {
      targetPath = `/v1beta/models/${encodeURIComponent(model)}:streamGenerateContent?alt=sse`;
      body = {
        contents: args.history.map(turn => ({
          role: turn.role === 'assistant' ? 'model' : 'user',
          parts: [{text: turn.content}],
        })),
        generationConfig: {},
      };
    } else if (d === 'embeddings') {
      targetPath = '/v1/embeddings';
      body = {model, input: args.embedText};
    } else if (d === 'rerank') {
      targetPath = '/v1/rerank';
      body = {model, query: args.rerankQuery, documents: args.rerankDocs};
    } else if (d === 'mcp') {
      targetPath = '/mcp';
      body = {jsonrpc: '2.0', id: 1, method: 'tools/list', params: {}};
    }
    const requestIdOf = (res: Response): string =>
      res.headers.get('X-Tanpopo-Trace-Id')?.trim() || res.headers.get('X-Tanpopo-Request-Id')?.trim() || '';
    const throwIfNotOk = async (res: Response) => {
      if (res.ok) return;
      let errCode = '';
      let errMsg = '';
      try {
        const parsed = await res.json() as {error?: {code?: string; message?: string}};
        errCode = parsed.error?.code?.trim() ?? '';
        errMsg = parsed.error?.message?.trim() ?? '';
      } catch {
        // Ignore unparseable error payloads.
      }
      const errObj = new Error(formatPlaygroundError(res.status, errCode, errMsg, t, tErrorCode));
      Object.assign(errObj, {code: errCode, status: res.status, requestId: requestIdOf(res)});
      throw errObj;
    };
    if (d === 'mcp') {
      // Governed attachment is a two-step MCP handshake through the
      // bridge: initialize, then tools/list carrying Mcp-Session-Id
      // (the hub rejects post-initialize calls without it).
      const initResponse = await dispatchPlaygroundTurn({
        ephemeralKey: args.ephemeralKey,
        targetPath: '/mcp',
        body: {
          jsonrpc: '2.0',
          id: 1,
          method: 'initialize',
          params: {protocolVersion: '2025-03-26', capabilities: {}, clientInfo: {name: 'tanpopo-studio', version: '1.0.0'}},
        },
        accept: 'application/json',
        signal: args.signal,
      });
      await throwIfNotOk(initResponse);
      const mcpSessionId = initResponse.headers.get('Mcp-Session-Id')?.trim() ?? '';
      const listResponse = await dispatchPlaygroundTurn({
        ephemeralKey: args.ephemeralKey,
        targetPath: '/mcp',
        body: {jsonrpc: '2.0', id: 2, method: 'tools/list', params: {}},
        accept: 'application/json',
        headers: mcpSessionId ? {'Mcp-Session-Id': mcpSessionId} : undefined,
        signal: args.signal,
      });
      await throwIfNotOk(listResponse);
      const json = (await listResponse.json().catch(() => ({}))) as Record<string, unknown>;
      const rpcError = (json as {error?: {code?: number; message?: string}}).error;
      if (rpcError) {
        const errObj = new Error(rpcError.message ?? '');
        Object.assign(errObj, {code: 'mcp_error', status: listResponse.status, requestId: requestIdOf(listResponse)});
        throw errObj;
      }
      const text = renderSingleShotResult('mcp', json, []);
      args.onDelta(text);
      return {text, requestId: requestIdOf(listResponse), usage: {}};
    }
    const response = await dispatchPlaygroundTurn({
      ephemeralKey: args.ephemeralKey,
      targetPath,
      body,
      accept: STREAMING_DIALECTS.has(d) ? 'text/event-stream' : 'application/json',
      signal: args.signal,
    });
    const traceHeader = response.headers.get('X-Tanpopo-Trace-Id')?.trim() ?? '';
    const requestHeader = response.headers.get('X-Tanpopo-Request-Id')?.trim() ?? '';
    const requestId = traceHeader || requestHeader;
    if (!response.ok) {
      let errCode = '';
      let errMsg = '';
      try {
        const parsed = await response.json() as {error?: {code?: string; message?: string}};
        errCode = parsed.error?.code?.trim() ?? '';
        errMsg = parsed.error?.message?.trim() ?? '';
      } catch {
        // Ignore unparseable error payloads.
      }
      const errObj = new Error(formatPlaygroundError(response.status, errCode, errMsg, t, tErrorCode));
      Object.assign(errObj, {code: errCode, status: response.status, requestId});
      throw errObj;
    }
    const usage: DialectUsage = {};
    if (!STREAMING_DIALECTS.has(d)) {
      const json = (await response.json().catch(() => ({}))) as Record<string, unknown>;
      captureJsonUsage(json, usage);
      const text = renderSingleShotResult(d, json, args.rerankDocs);
      args.onDelta(text);
      return {text, requestId, usage};
    }
    if (!response.body) {
      throw new Error(formatPlaygroundError(response.status, '', '', t, tErrorCode));
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    let text = '';
    while (true) {
      const chunk = await reader.read();
      if (chunk.done) break;
      buffer += decoder.decode(chunk.value, {stream: true});
      const lines = buffer.split('\n');
      buffer = lines.pop() ?? '';
      for (const line of lines) {
        if (!line.startsWith('data:')) continue;
        const payload = line.slice(5).trim();
        if (!payload || payload === '[DONE]') continue;
        let parsed: Record<string, unknown>;
        try {
          parsed = JSON.parse(payload) as Record<string, unknown>;
        } catch {
          continue;
        }
        const delta = extractStreamDelta(d, parsed, usage);
        if (delta) {
          text += delta;
          args.onDelta(text);
        }
      }
    }
    return {text, requestId, usage};
  }

  async function handleSend() {
    if (!projectId || !environmentId || busy) return;
    if (session !== null && new Date(session.expires_at).getTime() <= Date.now()) {
      setNotice(t('playground.sessionExpired'));
      return;
    }
    if (dialect !== 'mcp' && !model.trim()) return;
    if (STREAMING_DIALECTS.has(dialect) && !prompt.trim()) return;
    if (dialect === 'embeddings' && !embedInput.trim()) return;
    if (dialect === 'rerank' && (!rerankQuery.trim() || rerankDocsText.trim() === '')) return;
    const seq = ++sendSeqRef.current;
    setBusy(true);
    setError('');
    setNotice('');
    setBudgetExceededHit(false);
    setComparison(null);
    setPrimaryReqId('');
    setCompareReqId('');
    setPrimaryTrace(null);
    setCompareTrace(null);
    setPrimaryTraceDone(false);
    setCompareTraceDone(false);
    setPrimaryUsage(null);
    setCompareUsage(null);

    const controller = new AbortController();
    abortRef.current = controller;
    const conversational = STREAMING_DIALECTS.has(dialect);
    const nextHistory: Turn[] = conversational ? [...messages, {role: 'user', content: prompt.trim()}] : messages;
    if (conversational && dialect === 'chat') setMessages([...nextHistory, {role: 'assistant', content: ''}]);
    if (conversational) setPrompt('');
    const rerankDocs = rerankDocsText.split('\n').map(line => line.trim()).filter(line => line.length > 0);

    try {
      const activeSession =
        session ??
        (await createPlaygroundSession({
          project_id: projectId,
          env_id: environmentId,
          ttl_seconds: 900,
          max_budget_micros: budget,
        }));
      if (sendSeqRef.current !== seq) return;
      setSession(activeSession);

      const primary = await streamDialectTurn({
        dialect,
        ephemeralKey: activeSession.ephemeral_virtual_key,
        targetModel: model,
        history: nextHistory,
        embedText: embedInput,
        rerankQuery,
        rerankDocs,
        signal: controller.signal,
        onDelta: text => {
          if (sendSeqRef.current !== seq) return;
          if (dialect === 'chat') setMessages([...nextHistory, {role: 'assistant', content: text}]);
          else setComparison({primary: text, secondary: ''});
        },
      });
      if (sendSeqRef.current !== seq) return;
      setPrimaryUsage(primary.usage);
      if (conversational) setMessages([...nextHistory, {role: 'assistant', content: primary.text}]);
      else setComparison({primary: primary.text, secondary: ''});
      setPrimaryReqId(primary.requestId);
      if (primary.requestId) {
        const fetched = await pollTrace(primary.requestId);
        if (sendSeqRef.current !== seq) return;
        setPrimaryTrace(fetched);
        setPrimaryTraceDone(true);
      } else {
        setPrimaryTraceDone(true);
      }

      if (dialect !== 'mcp' && compareModel.trim() && compareModel.trim() !== model.trim()) {
        setComparison({primary: primary.text, secondary: ''});
        const secondary = await streamDialectTurn({
          dialect,
          ephemeralKey: activeSession.ephemeral_virtual_key,
          targetModel: compareModel,
          history: nextHistory,
          embedText: embedInput,
          rerankQuery,
          rerankDocs,
          signal: controller.signal,
          onDelta: text => {
            if (sendSeqRef.current !== seq) return;
            setComparison({primary: primary.text, secondary: text});
          },
        });
        if (sendSeqRef.current !== seq) return;
        setCompareUsage(secondary.usage);
        setComparison({primary: primary.text, secondary: secondary.text});
        setCompareReqId(secondary.requestId);
        if (secondary.requestId) {
          const fetchedCompare = await pollTrace(secondary.requestId);
          if (sendSeqRef.current !== seq) return;
          setCompareTrace(fetchedCompare);
          setCompareTraceDone(true);
        } else {
          setCompareTraceDone(true);
        }
      }
    } catch (cause) {
      if (sendSeqRef.current !== seq) return;
      if (!(cause instanceof DOMException && cause.name === 'AbortError')) {
        const code = cause && typeof cause === 'object' && 'code' in cause ? String(cause.code) : '';
        const status = cause && typeof cause === 'object' && 'status' in cause ? Number(cause.status) : 0;
        const reqId = cause && typeof cause === 'object' && 'requestId' in cause ? String(cause.requestId) : '';
        if (code.includes('budget') || status === 402) setBudgetExceededHit(true);
        if (status === 401) {
          sessionRef.current = null;
          setSession(null);
          void getAdminSession().catch(() => {});
        }
        setError(cause instanceof Error ? cause.message : t('playground.requestFailed'));
        if (reqId) {
          setPrimaryReqId(prev => prev || reqId);
          setPrimaryTraceDone(false);
          const fetchedErrTrace = await pollTrace(reqId);
          if (sendSeqRef.current !== seq) return;
          setPrimaryTrace(fetchedErrTrace);
          setPrimaryTraceDone(true);
        }
      }
    } finally {
      if (sendSeqRef.current === seq) {
        abortRef.current = null;
        setBusy(false);
      }
    }
  }

  async function handleEndSession() {
    const current = session;
    if (!current || revoking) return;
    setRevoking(true);
    try {
      await revokePlaygroundSession(current.session_id);
    } catch {
      // PG-006: never clear client state before the server-side
      // revoke succeeds — the pg-* key must not outlive the session
      // silently. Surface the failure and keep the session visible.
      setNotice(t('playground.sessionRevokeFailed'));
      setRevoking(false);
      return;
    }
    sessionRef.current = null;
    setRevoking(false);
    await clearPlaygroundWorkspace();
    setNotice(t('playground.sessionCleared'));
  }

  if (!authorized) {
    return <Banner tone="danger" title={t('common.accessRestricted')}>{t('playground.restrictedDesc')}</Banner>;
  }

  const origin = typeof window === 'undefined' ? 'http://localhost:8080' : window.location.origin;
  const snippetModel = model.trim() || 'gpt-4o-mini';
  const sessionExpired = session !== null && new Date(session.expires_at).getTime() <= Date.now();
  const conversationalDialect = STREAMING_DIALECTS.has(dialect);
  const compareActive = dialect !== 'mcp' && compareModel.trim() !== '' && compareModel.trim() !== model.trim();

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('playground.title')}</h1>
          <p className="tp-page-subtitle">{t('playground.subtitle')}</p>
        </div>
        <div className="tp-page-actions">
          <SelectField
            label={t('playground.dialectLabel')}
            value={dialect}
            disabled={busy}
            onChange={next => setDialect(next as Dialect)}
            options={DIALECTS.map(d => ({value: d, label: t(DIALECT_LABEL_KEYS[d])}))}
          />
        </div>
        {session ? (
          <div className="tp-page-actions">
            <span className="tp-muted mono">
              {t('playground.sessionCap', {cap: formatMicroUSD(session.max_budget_micros), time: formatTime(session.expires_at)})}
            </span>
            {sessionExpired ? <StatusPill tone="danger" label={tEnum('state', 'EXPIRED')} /> : null}
            <Button
              variant="secondary"
              size="sm"
              disabled={busy || revoking}
              onClick={() => void handleEndSession()}
            >
              <Trash2 size={14} aria-hidden="true" />
              <span>{revoking ? t('playground.sessionRevoking') : t('playground.endSession')}</span>
            </Button>
          </div>
        ) : null}
      </div>

      <Tabs
        label={t('playground.tabsLabel')}
        activeId={activeTab}
        onSelect={id => navigate(id === 'snippets' ? '/devtools/sdk-snippets' : '/devtools/playground')}
        items={[
          {id: 'chat', label: t('playground.tabChat')},
          {id: 'snippets', label: t('playground.tabSnippets')},
        ]}
      />

      {!environmentId ? <Banner tone="info">{t('playground.selectEnvBanner')}</Banner> : null}
      {sessionExpired ? <Banner tone="warn">{t('playground.sessionExpired')}</Banner> : null}
      {error ? (
        <Banner
          tone="danger"
          action={
            budgetExceededHit ? (
              <Button variant="secondary" size="sm" onClick={() => navigate('/finops/budgets')}>
                {t('playground.viewBudgets')}
              </Button>
            ) : undefined
          }
        >
          {error}
        </Banner>
      ) : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}

      {activeTab === 'chat' ? (
        <div className="tp-stack">
          <div className="tp-playground-workspace">
            <div className="tp-playground-config">
              <div className="tp-grid-3">
                <RouteTypeahead
                  label={t('playground.modelLabel')}
                  size="sm"
                  suggestions={availableRoutes}
                  placeholder={t('playground.modelPlaceholder')}
                  value={model}
                  disabled={busy}
                  onChange={setModel}
                />
                <RouteTypeahead
                  label={t('playground.compareLabel')}
                  size="sm"
                  suggestions={availableRoutes}
                  placeholder={t('playground.comparePlaceholder')}
                  value={compareModel}
                  disabled={busy}
                  onChange={setCompareModel}
                />
                {!session ? (
                  <TextField
                    label={t('playground.budgetCapLabel')}
                    fieldSize="sm"
                    type="number"
                    min={1000}
                    max={5000000}
                    value={budget}
                    disabled={busy}
                    error={budget < 1000 || budget > 5000000 ? t('playground.budgetCapError') : undefined}
                    onChange={event => setBudget(Number(event.target.value) || 0)}
                  />
                ) : null}
              </div>
            </div>

            {conversationalDialect ? (
            <section className="tp-playground-transcript" aria-label={t('playground.transcriptAria')}>
              {messages.length === 0 ? (
                <div className="tp-playground-empty">
                  <p className="tp-muted">{t('playground.noTurns')}</p>
                </div>
              ) : (
                <ol className="tp-playground-turns">
                  {messages.map((turn, index) => (
                    <li key={`${turn.role}-${index}`} className="tp-playground-turn" data-role={turn.role}>
                      <span className="tp-label">{turn.role === 'user' ? t('playground.you') : model || t('playground.assistant')}</span>
                      <div className="tp-playground-turn-body">
                        {turn.content || (busy && turn.role === 'assistant' ? t('playground.streaming') : '')}
                      </div>
                    </li>
                  ))}
                </ol>
              )}
            </section>
            ) : null}

            {comparison ? (
              <div className="tp-playground-compare">
                <div className="tp-grid-2">
                  <div className="tp-surface tp-surface-pad tp-stack-sm">
                    <h3>{model}</h3>
                    <div className="tp-playground-turn-body">{comparison.primary}</div>
                  </div>
                  {compareActive || comparison.secondary ? (
                    <div className="tp-surface tp-surface-pad tp-stack-sm">
                      <h3>{compareModel}</h3>
                      <div className="tp-playground-turn-body">{comparison.secondary || t('playground.streamingComparison')}</div>
                    </div>
                  ) : null}
                </div>
              </div>
            ) : null}

            <div className="tp-playground-composer">
              {conversationalDialect ? (
                <TextAreaField
                  id="playground-prompt"
                  label={t('playground.promptLabel')}
                  rows={3}
                  placeholder={t('playground.promptPlaceholder')}
                  value={prompt}
                  disabled={busy}
                  onChange={event => setPrompt(event.target.value)}
                  onKeyDown={event => {
                    if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
                      event.preventDefault();
                      void handleSend();
                    }
                  }}
                />
              ) : dialect === 'embeddings' ? (
                <TextField
                  label={t('playground.inputLabel')}
                  placeholder={t('playground.inputPlaceholder')}
                  value={embedInput}
                  disabled={busy}
                  onChange={event => setEmbedInput(event.target.value)}
                />
              ) : dialect === 'rerank' ? (
                <div className="tp-stack-sm">
                  <TextField
                    label={t('playground.queryLabel')}
                    placeholder={t('playground.queryPlaceholder')}
                    value={rerankQuery}
                    disabled={busy}
                    onChange={event => setRerankQuery(event.target.value)}
                  />
                  <TextAreaField
                    id="playground-rerank-docs"
                    label={t('playground.documentsLabel')}
                    rows={3}
                    value={rerankDocsText}
                    disabled={busy}
                    onChange={event => setRerankDocsText(event.target.value)}
                  />
                </div>
              ) : (
                <div className="tp-stack-sm">
                  <span className="tp-label">{t('playground.mcpToolLabel')}</span>
                  <span className="mono">{'tools/list'}</span>
                </div>
              )}

              <div className="tp-playground-composer-bar">
                {busy ? (
                  <Button variant="secondary" size="sm" onClick={() => abortRef.current?.abort()}>
                    <Square size={14} aria-hidden="true" />
                    <span>{t('playground.cancelStream')}</span>
                  </Button>
                ) : null}
                <Button
                  variant="primary"
                  size="sm"
                  loading={busy}
                  disabled={
                    !environmentId ||
                    busy ||
                    sessionExpired ||
                    (dialect !== 'mcp' && !model.trim()) ||
                    (conversationalDialect && !prompt.trim()) ||
                    (dialect === 'embeddings' && !embedInput.trim()) ||
                    (dialect === 'rerank' && (!rerankQuery.trim() || !rerankDocsText.trim())) ||
                    (!session && (budget < 1000 || budget > 5000000))
                  }
                  onClick={() => void handleSend()}
                >
                  <Send size={14} aria-hidden="true" />
                  <span>{busy ? t('playground.streaming') : conversationalDialect ? t('playground.send') : t('playground.generate')}</span>
                </Button>
              </div>
            </div>
          </div>

          {primaryReqId || compareReqId ? (
            <section className="tp-section">
              <SectionHeader title={t('playground.executionTraces')} />
              <ul className="tp-list">
                {primaryReqId ? (
                  <TraceRow
                    label={t('playground.primary')}
                    requestId={primaryReqId}
                    trace={primaryTrace}
                    traceDone={primaryTraceDone}
                    formatMicroUSD={formatMicroUSD}
                    formatNumber={formatNumber}
                    onInspect={() => navigate(`/observability/traces?request_id=${encodeURIComponent(primaryReqId)}`)}
                    t={t}
                    tEnum={tEnum}
                    usage={primaryUsage}
                  />
                ) : null}
                {compareReqId ? (
                  <TraceRow
                    label={t('playground.comparison')}
                    requestId={compareReqId}
                    trace={compareTrace}
                    traceDone={compareTraceDone}
                    formatMicroUSD={formatMicroUSD}
                    formatNumber={formatNumber}
                    onInspect={() => navigate(`/observability/traces?request_id=${encodeURIComponent(compareReqId)}`)}
                    t={t}
                    tEnum={tEnum}
                    usage={compareUsage}
                  />
                ) : null}
              </ul>
            </section>
          ) : null}
          {primaryTrace?.waterfall_stages?.length ? (
            <section className="tp-surface tp-surface-pad">
              <h3>{t('playground.waterfallLabel')}</h3>
              <TraceWaterfall stages={toTraceStages(primaryTrace, t)} label={t('playground.waterfallLabel')} />
            </section>
          ) : null}
          {compareTrace?.waterfall_stages?.length ? (
            <section className="tp-surface tp-surface-pad">
              <h3>{t('playground.waterfallLabel')} · {compareModel}</h3>
              <TraceWaterfall stages={toTraceStages(compareTrace, t)} label={t('playground.waterfallLabel')} />
            </section>
          ) : null}
        </div>
      ) : (
        <div className="tp-stack">
          <Tabs
            label={t('playground.tabsLabel')}
            activeId={snippetTab}
            onSelect={id => setSnippetTab(id as SnippetTab)}
            items={[
              {id: 'curl', label: t('playground.snippetCurl')},
              {id: 'python', label: t('playground.snippetPython')},
              {id: 'ts', label: t('playground.snippetTs')},
              {id: 'go', label: t('playground.snippetGo')},
              {id: 'claude', label: t('playground.snippetClaudeCode')},
              {id: 'cursor', label: t('playground.snippetCursor')},
            ]}
          />
          <CodeBlock
            title={t(DIALECT_LABEL_KEYS[dialect])}
            code={buildPlaygroundSnippet({dialect, tab: snippetTab, origin, model: snippetModel})}
          />
        </div>
      )}
    </div>
  );
}

function TraceRow({
  label,
  requestId,
  trace,
  traceDone,
  formatMicroUSD,
  formatNumber,
  onInspect,
  t,
  tEnum,
  usage,
}: {
  label: string;
  requestId: string;
  trace: Trace | null;
  traceDone: boolean;
  formatMicroUSD: (v: number) => string;
  formatNumber: (v: number) => string;
  onInspect: () => void;
  t: (key: string, vars?: Record<string, string | number>) => string;
  tEnum: (category: 'state', value: string) => string;
  usage: DialectUsage | null;
}) {
  const ttftMs = trace?.ttft_ms ?? null;
  const tpotMs =
    trace && ttftMs !== null && usage?.completionTokens && usage.completionTokens > 0
      ? Math.max(0, (trace.duration_ms - ttftMs) / usage.completionTokens)
      : null;
  return (
    <li className="tp-list-item">
      <div className="tp-stack-sm" style={{minWidth: 0, flex: '1 1 220px'}}>
        <span style={{fontWeight: 600}}>{label} · <span className="mono">{requestId}</span></span>
        <span className="tp-muted mono">
          {trace
            ? t('playground.traceMeta', {
                route: trace.route_slug,
                status: trace.status_code,
                cost: formatMicroUSD(trace.total_cost_micros),
                ms: formatNumber(trace.duration_ms),
              })
            : traceDone
              ? t('playground.traceUnavailable')
              : t('playground.tracePending')}
        </span>
        {trace ? (
          <span className="tp-muted mono">
            {`${t('playground.accuracy')}: ${tEnum('state', trace.usage_accuracy)}`}
            {ttftMs !== null ? ` · ${t('playground.ttft')}: ${formatNumber(ttftMs)} ${t('common.msUnit')}` : ''}
            {tpotMs !== null ? ` · ${t('playground.tpot')}: ${formatNumber(Math.round(tpotMs * 10) / 10)} ${t('common.msUnit')}` : ''}
            {usage?.promptTokens !== undefined ? ` · ${t('playground.tokensIn')}: ${formatNumber(usage.promptTokens)}` : ''}
            {usage?.completionTokens !== undefined ? ` · ${t('playground.tokensOut')}: ${formatNumber(usage.completionTokens)}` : ''}
          </span>
        ) : null}
      </div>
      <div className="tp-toolbar">
        {trace ? <StatusPill tone={stateTone(trace.usage_accuracy)} label={formatOperationalState(trace.usage_accuracy)} /> : null}
        <Button variant="ghost" size="sm" onClick={onInspect}>{t('playground.inspectTrace')}</Button>
      </div>
    </li>
  );
}

function formatPlaygroundError(
  status: number,
  code: string,
  message: string,
  t: (key: string, vars?: Record<string, string | number>) => string,
  tErrorCode?: (code: string) => string | null,
): string {
  if (code.includes('budget') || status === 402) {
    return message ? t('playground.errBudgetExceededDetail', {detail: message}) : t('playground.errBudgetExceeded');
  }
  const localized = code ? tErrorCode?.(code) : null;
  if (localized) return localized;
  if (message) return message;
  return t('playground.streamError', {status});
}

/** Per-dialect SSE delta extraction (chat/responses/messages/gemini). */
function extractStreamDelta(dialect: Dialect, parsed: Record<string, unknown>, usage: DialectUsage): string {
  const record = (value: unknown): Record<string, unknown> =>
    value && typeof value === 'object' ? (value as Record<string, unknown>) : {};
  const number = (value: unknown): number | undefined => (typeof value === 'number' && Number.isFinite(value) ? value : undefined);
  if (dialect === 'chat') {
    const u = record(parsed.usage);
    usage.promptTokens = number(u.prompt_tokens) ?? usage.promptTokens;
    usage.completionTokens = number(u.completion_tokens) ?? usage.completionTokens;
    const choices = Array.isArray(parsed.choices) ? parsed.choices : [];
    return String(record(record(choices[0]).delta).content ?? '');
  }
  if (dialect === 'responses') {
    if (parsed.type === 'response.output_text.delta') return String(parsed.delta ?? '');
    if (parsed.type === 'response.completed') {
      const u = record(record(parsed.response).usage);
      usage.promptTokens = number(u.input_tokens) ?? usage.promptTokens;
      usage.completionTokens = number(u.output_tokens) ?? usage.completionTokens;
    }
    return '';
  }
  if (dialect === 'messages') {
    if (parsed.type === 'content_block_delta') return String(record(parsed.delta).text ?? '');
    if (parsed.type === 'message_start') {
      usage.promptTokens = number(record(record(parsed.message).usage).input_tokens) ?? usage.promptTokens;
    }
    if (parsed.type === 'message_delta') {
      usage.completionTokens = number(record(parsed.usage).output_tokens) ?? usage.completionTokens;
    }
    return '';
  }
  // gemini streamGenerateContent
  const metadata = record(parsed.usageMetadata);
  usage.promptTokens = number(metadata.promptTokenCount) ?? usage.promptTokens;
  usage.completionTokens = number(metadata.candidatesTokenCount) ?? usage.completionTokens;
  const candidates = Array.isArray(parsed.candidates) ? parsed.candidates : [];
  const firstContent = record(record(candidates[0]).content);
  const parts = Array.isArray(firstContent.parts) ? firstContent.parts : [];
  return parts.map(part => String(record(part).text ?? '')).join('');
}

function captureJsonUsage(json: Record<string, unknown>, usage: DialectUsage): void {
  const u = json.usage && typeof json.usage === 'object' ? (json.usage as Record<string, unknown>) : {};
  if (typeof u.prompt_tokens === 'number') usage.promptTokens = u.prompt_tokens;
  if (typeof u.total_tokens === 'number' && usage.promptTokens === undefined) usage.promptTokens = u.total_tokens;
}

/** Render non-streaming dialect payloads (embeddings / rerank / MCP tools/list). */
function renderSingleShotResult(dialect: Dialect, json: Record<string, unknown>, documents: string[]): string {
  if (dialect === 'embeddings') {
    const data = Array.isArray(json.data) ? json.data : [];
    const embedding = Array.isArray((data[0] as {embedding?: unknown})?.embedding) ? ((data[0] as {embedding: unknown[]}).embedding) : [];
    const preview = embedding.slice(0, 6).map(value => (typeof value === 'number' ? value.toFixed(4) : String(value))).join(', ');
    return `[${preview}] (${embedding.length})`;
  }
  if (dialect === 'rerank') {
    const results = (Array.isArray(json.results) ? json.results : []) as Array<{index?: number; relevance_score?: number}>;
    return [...results]
      .sort((a, b) => (b.relevance_score ?? 0) - (a.relevance_score ?? 0))
      .map((row, rank) => `${rank + 1}. ${(row.relevance_score ?? 0).toFixed(3)} ${documents[row.index ?? -1]?.slice(0, 120) ?? ''}`)
      .join('\n');
  }
  if (dialect === 'mcp') {
    const result = json.result && typeof json.result === 'object' ? (json.result as Record<string, unknown>) : {};
    const tools = (Array.isArray(result.tools) ? result.tools : []) as Array<{name?: string; description?: string}>;
    return tools.map(tool => `${tool.name ?? ''}${tool.description ? ` — ${tool.description}` : ''}`).join('\n');
  }
  return '';
}

type SnippetTab = 'curl' | 'python' | 'ts' | 'go' | 'claude' | 'cursor';

/** Per-dialect SDK snippets (FEAT-124): same target the Studio dispatch exercises. */
function buildPlaygroundSnippet(args: {dialect: Dialect; tab: SnippetTab; origin: string; model: string}): string {
  const {dialect: d, tab, origin, model} = args;
  if (tab === 'claude' || tab === 'cursor') {
    return [
      '{',
      '  "mcpServers": {',
      '    "tanpopo": {',
      `      "url": "${origin}/mcp",`,
      '      "headers": { "Authorization": "Bearer $TANPOPO_VIRTUAL_KEY" }',
      '    }',
      '  }',
      '}',
    ].join('\n');
  }
  const path =
    d === 'responses' ? '/v1/responses'
    : d === 'messages' ? '/v1/messages'
    : d === 'gemini' ? `/v1beta/models/${model}:generateContent`
    : d === 'embeddings' ? '/v1/embeddings'
    : d === 'rerank' ? '/v1/rerank'
    : d === 'mcp' ? '/mcp'
    : '/v1/chat/completions';
  const body =
    d === 'responses' ? `{"model":"${model}","input":[{"role":"user","content":"Hello"}],"stream":true}`
    : d === 'messages' ? `{"model":"${model}","max_tokens":1024,"messages":[{"role":"user","content":"Hello"}],"stream":true}`
    : d === 'gemini' ? '{"contents":[{"role":"user","parts":[{"text":"Hello"}]}]}'
    : d === 'embeddings' ? `{"model":"${model}","input":"Hello"}`
    : d === 'rerank' ? `{"model":"${model}","query":"Hello","documents":["Hello world","Tanpopo gateway"]}`
    : d === 'mcp' ? '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'
    : `{"model":"${model}","messages":[{"role":"user","content":"Hello"}],"stream":true}`;
  const authHeader =
    d === 'gemini' ? '-H "x-goog-api-key: $TANPOPO_VIRTUAL_KEY"'
    : d === 'messages' ? '-H "x-api-key: $TANPOPO_VIRTUAL_KEY" -H "anthropic-version: 2023-06-01"'
    : '-H "Authorization: Bearer $TANPOPO_VIRTUAL_KEY"';
  if (tab === 'curl') {
    return `curl ${origin}${path} \\\n  ${authHeader} \\\n  -H "Content-Type: application/json" \\\n  -d '${body}'`;
  }
  if (tab === 'python') {
    if (d === 'messages') {
      return `import anthropic\n\nclient = anthropic.Anthropic(base_url="${origin}", api_key=os.environ["TANPOPO_VIRTUAL_KEY"])\nwith client.messages.stream(model="${model}", max_tokens=1024, messages=[{"role": "user", "content": "Hello"}]) as stream:\n    for text in stream.text_stream:\n        print(text, end="")`;
    }
    if (d === 'responses') {
      return `from openai import OpenAI\n\nclient = OpenAI(base_url="${origin}/v1", api_key=os.environ["TANPOPO_VIRTUAL_KEY"])\nstream = client.responses.create(model="${model}", input=[{"role": "user", "content": "Hello"}], stream=True)\nfor event in stream:\n    print(event.delta or "", end="")`;
    }
    if (d === 'embeddings') {
      return `from openai import OpenAI\n\nclient = OpenAI(base_url="${origin}/v1", api_key=os.environ["TANPOPO_VIRTUAL_KEY"])\nres = client.embeddings.create(model="${model}", input="Hello")\nprint(res.data[0].embedding[:3])`;
    }
    if (d === 'chat') {
      return `from openai import OpenAI\n\nclient = OpenAI(base_url="${origin}/v1", api_key=os.environ["TANPOPO_VIRTUAL_KEY"])\nstream = client.chat.completions.create(\n    model="${model}",\n    messages=[{"role": "user", "content": "Hello"}],\n    stream=True,\n)\nfor chunk in stream:\n    print(chunk.choices[0].delta.content or "", end="")`;
    }
    const keyHeader = d === 'gemini' ? '"x-goog-api-key": os.environ["TANPOPO_VIRTUAL_KEY"]' : '"Authorization": f"Bearer {os.environ[\'TANPOPO_VIRTUAL_KEY\']}"';
    return `import requests\n\nres = requests.post("${origin}${path}", headers={${keyHeader}, "Content-Type": "application/json"}, json=${body.replaceAll(model, model)})\nprint(res.status_code)`;
  }
  if (tab === 'ts') {
    if (d === 'messages') {
      return `import Anthropic from "@anthropic-ai/sdk";\n\nconst client = new Anthropic({ baseURL: "${origin}", apiKey: process.env.TANPOPO_VIRTUAL_KEY });\nconst stream = await client.messages.create({ model: "${model}", max_tokens: 1024, messages: [{ role: "user", content: "Hello" }], stream: true });\nfor await (const event of stream) { /* handle delta events */ }`;
    }
    if (d === 'responses') {
      return `import OpenAI from "openai";\n\nconst client = new OpenAI({ baseURL: "${origin}/v1", apiKey: process.env.TANPOPO_VIRTUAL_KEY });\nconst stream = await client.responses.create({ model: "${model}", input: [{ role: "user", content: "Hello" }], stream: true });\nfor await (const event of stream) { /* handle delta events */ }`;
    }
    if (d === 'embeddings') {
      return `import OpenAI from "openai";\n\nconst client = new OpenAI({ baseURL: "${origin}/v1", apiKey: process.env.TANPOPO_VIRTUAL_KEY });\nconst res = await client.embeddings.create({ model: "${model}", input: "Hello" });\nconsole.log(res.data[0].embedding.slice(0, 3));`;
    }
    if (d === 'chat') {
      return `import OpenAI from "openai";\n\nconst client = new OpenAI({ baseURL: "${origin}/v1", apiKey: process.env.TANPOPO_VIRTUAL_KEY });\nconst res = await client.chat.completions.create({\n  model: "${model}",\n  messages: [{ role: "user", content: "Hello" }],\n  stream: true,\n});`;
    }
    const keyHeader = d === 'gemini' ? '"x-goog-api-key": process.env.TANPOPO_VIRTUAL_KEY' : 'Authorization: `Bearer ${process.env.TANPOPO_VIRTUAL_KEY}`';
    return `const res = await fetch("${origin}${path}", {\n  method: "POST",\n  headers: { ${keyHeader}, "Content-Type": "application/json" },\n  body: '${body}',\n});\nconsole.log(res.status);`;
  }
  // go
  const goKey = d === 'gemini'
    ? 'req.Header.Set("x-goog-api-key", os.Getenv("TANPOPO_VIRTUAL_KEY"))'
    : d === 'messages'
      ? 'req.Header.Set("x-api-key", os.Getenv("TANPOPO_VIRTUAL_KEY"))\n\treq.Header.Set("anthropic-version", "2023-06-01")'
      : 'req.Header.Set("Authorization", "Bearer "+os.Getenv("TANPOPO_VIRTUAL_KEY"))';
  const goBody = body.replaceAll('"', '\\"');
  return `package main\n\nimport (\n\t"bytes"\n\t"net/http"\n\t"os"\n)\n\nfunc main() {\n\tbody := []byte("${goBody}")\n\treq, _ := http.NewRequest(http.MethodPost, "${origin}${path}", bytes.NewReader(body))\n\t${goKey}\n\treq.Header.Set("Content-Type", "application/json")\n\tresp, _ := http.DefaultClient.Do(req)\n\tdefer resp.Body.Close()\n}`;
}

async function pollTrace(requestId: string): Promise<Trace | null> {
  for (let attempt = 0; attempt < 5; attempt += 1) {
    try {
      return await getTraceWaterfall(requestId);
    } catch (cause) {
      const status = cause && typeof cause === 'object' && 'status' in cause ? Number(cause.status) : 0;
      if (status !== 404 || attempt === 4) return null;
      await new Promise(resolve => window.setTimeout(resolve, 150));
    }
  }
  return null;
}
