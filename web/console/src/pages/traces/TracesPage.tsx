import {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {EyeOff, Search} from 'lucide-react';
import {api, apiError} from '../../api/client';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {useRouter} from '../../router/RouterContext';
import {DataTable} from '../../ui/primitives/DataTable';
import {Drawer} from '../../ui/primitives/Overlays';
import {Banner, Button, KeyValueList, MetricStrip, SectionHeader, SelectField, StatusPill, TextField, formatOperationalState, stateTone} from '../../ui/primitives';
import {PermissionBoundary, TraceWaterfall} from '../../ui/patterns';

type Trace = components['schemas']['TraceSummary'];
type Role = components['schemas']['RbacRole'];
type TraceFacets = {
  status_counts?: Record<string, number>;
  error_code_counts?: Record<string, number>;
  plane_counts?: Record<string, number>;
};

interface AppliedFilters {
  status: string;
  model: string;
  errorCode: string;
  plane: string;
}

const EMPTY_FILTERS: AppliedFilters = {status: '', model: '', errorCode: '', plane: ''};

interface LiveFrame {
  request_id?: string;
  project_id?: string;
  env_id?: string;
  plane?: string;
  route_slug?: string;
  status_code?: number;
  error_code?: string | null;
  ttft_ms?: number | null;
  duration_ms?: number;
  created_at?: string;
  waterfall_stages?: Array<{stage: string; duration_ms: number; outcome: string}>;
}

function liveFrameToTrace(frame: LiveFrame): Trace {
  return {
    request_id: frame.request_id ?? '',
    created_at: frame.created_at ?? new Date().toISOString(),
    env_id: frame.env_id ?? '',
    plane: frame.plane ?? 'PROVIDER',
    route_slug: frame.route_slug ?? '',
    virtual_key_id: '',
    status_code: frame.status_code ?? 0,
    error_code: frame.error_code ?? null,
    ttft_ms: frame.ttft_ms ?? null,
    duration_ms: frame.duration_ms ?? 0,
    usage_accuracy: 'UNSETTLED',
    total_cost_micros: 0,
    has_debug_payload: false,
    waterfall_stages: (frame.waterfall_stages ?? []).map(stage => ({
      stage: stage.stage,
      duration_ms: stage.duration_ms,
      outcome: stage.outcome,
    })),
  } as Trace;
}

function stageLabel(t: (key: string) => string, stage: string): string {
  const key = `traces.stage.${stage}`;
  const translated = t(key);
  return translated === key ? stage : translated;
}

export function TracesPage({environmentId, roles}: {environmentId: string; roles: Role[]}) {
  const {pathname, search, navigate} = useRouter();
  const {t, formatNumber, formatDateTime, formatTime, formatMicroUSD} = useI18n();
  const initialParams = useMemo(() => new URLSearchParams(search), []);
  const initialReqId = initialParams.get('request_id')?.trim() ?? '';
  const [traces, setTraces] = useState<Trace[]>([]);
  const [requestId, setRequestId] = useState(initialReqId);
  const [errorFilter, setErrorFilter] = useState(() => initialParams.get('error_code') ?? '');
  const [modelFilter, setModelFilter] = useState(() => initialParams.get('model') ?? '');
  const [statusFilter, setStatusFilter] = useState(() => initialParams.get('status') ?? '');
  const [planeFilter, setPlaneFilter] = useState(() => initialParams.get('plane') ?? '');
  const [applied, setApplied] = useState<AppliedFilters>(() => ({
    status: initialParams.get('status') ?? '',
    model: initialParams.get('model') ?? '',
    errorCode: initialParams.get('error_code') ?? '',
    plane: initialParams.get('plane') ?? '',
  }));
  const [facets, setFacets] = useState<TraceFacets | undefined>(undefined);
  const [exportBusy, setExportBusy] = useState(false);
  const [notice, setNotice] = useState('');
  const [live, setLive] = useState(false);
  const [livePaused, setLivePaused] = useState(false);
  const [liveErrorsOnly, setLiveErrorsOnly] = useState(false);
  const [pausedCount, setPausedCount] = useState(0);
  const [liveReceived, setLiveReceived] = useState(0);
  const [announcement, setAnnouncement] = useState('');
  const eventSourceRef = useRef<EventSource | null>(null);
  const pausedBufferRef = useRef<Trace[]>([]);
  const livePausedRef = useRef(false);
  const lastAnnounceRef = useRef(0);
  const [selected, setSelected] = useState<Trace | null>(null);
  const [nextCursor, setNextCursor] = useState<string | undefined>();
  const [visibleLimit, setVisibleLimit] = useState(25);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [message, setMessage] = useState('');
  const queryGen = useRef(0);
  const detailGen = useRef(0);

  const mayReadTraces = !roles.includes('FINOPS_VIEWER') || roles.some(role => role !== 'FINOPS_VIEWER');

  useEffect(() => {
    if (!mayReadTraces || !initialReqId) return;
    setRequestId(initialReqId);
    void inspectById(initialReqId);
  }, [initialReqId, mayReadTraces]);

  useEffect(() => {
    let active = true;
    queryGen.current += 1;
    setTraces([]);
    setNextCursor(undefined);
    setVisibleLimit(25);
    if (!mayReadTraces) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setMessage('');
    void (async () => {
      try {
        const result = await api.GET('/admin/v1/traces', {
          params: {query: {
            env_id: environmentId || undefined,
            status: applied.status || undefined,
            model: applied.model || undefined,
            error_code: applied.errorCode || undefined,
            plane: (applied.plane || undefined) as 'PROVIDER' | 'NATIVE' | 'MCP' | 'A2A' | undefined,
            limit: 50,
          }},
        });
        if (!active) return;
        if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
        setTraces(result.data.data ?? []);
        setFacets(result.data.facets);
        setNextCursor(result.data.next_cursor ?? undefined);
      } catch (cause) {
        if (active) setMessage(cause instanceof Error ? cause.message : t('traces.loadFailed'));
      } finally {
        if (active) setLoading(false);
      }
    })();
    return () => { active = false; };
  }, [environmentId, applied, mayReadTraces, t]);

  const loadMore = useCallback(async () => {
    if (!nextCursor || loadingMore) return;
    const gen = queryGen.current;
    setLoadingMore(true);
    setMessage('');
    try {
      const result = await api.GET('/admin/v1/traces', {
        params: {query: {
          env_id: environmentId || undefined,
          status: applied.status || undefined,
          model: applied.model || undefined,
          error_code: applied.errorCode || undefined,
          plane: (applied.plane || undefined) as 'PROVIDER' | 'NATIVE' | 'MCP' | 'A2A' | undefined,
          limit: 50,
          cursor: nextCursor,
        }},
      });
      if (gen !== queryGen.current) return;
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setTraces(current => [...current, ...(result.data.data ?? [])]);
      setFacets(result.data.facets);
      setNextCursor(result.data.next_cursor ?? undefined);
    } catch (cause) {
      if (gen === queryGen.current) setMessage(cause instanceof Error ? cause.message : t('traces.loadMoreFailed'));
    } finally {
      if (gen === queryGen.current) setLoadingMore(false);
    }
  }, [environmentId, loadingMore, applied, nextCursor, t]);

  async function inspectById(id: string) {
    const gen = ++detailGen.current;
    setMessage('');
    try {
      const result = await api.GET('/admin/v1/traces/{requestId}', {params: {path: {requestId: id}}});
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      if (gen === detailGen.current) setSelected(result.data);
    } catch (cause) {
      if (gen === detailGen.current) {
        setSelected(null);
        setMessage(cause instanceof Error ? cause.message : t('traces.lookupFailed'));
      }
    }
  }

  function syncUrl(f: AppliedFilters, reqID: string) {
    const params = new URLSearchParams();
    if (f.status) params.set('status', f.status);
    if (f.model) params.set('model', f.model);
    if (f.errorCode) params.set('error_code', f.errorCode);
    if (f.plane) params.set('plane', f.plane);
    if (reqID.trim()) params.set('request_id', reqID.trim());
    const qs = params.toString();
    navigate(qs ? `${pathname}?${qs}` : pathname, {replace: true});
  }

  function handleSearch() {
    const f: AppliedFilters = {
      status: statusFilter.trim(),
      model: modelFilter.trim(),
      errorCode: errorFilter.trim(),
      plane: planeFilter,
    };
    setApplied(f);
    syncUrl(f, requestId);
    if (requestId.trim()) {
      void inspectById(requestId.trim());
    }
  }

  async function handleExport(kind: 'csv' | 'jsonl') {
    setExportBusy(true);
    setMessage('');
    setNotice('');
    try {
      const result = await api.GET('/admin/v1/traces/export', {
        params: {query: {
          format: kind,
          env_id: environmentId || undefined,
          status: applied.status || undefined,
          model: applied.model || undefined,
          error_code: applied.errorCode || undefined,
          plane: (applied.plane || undefined) as 'PROVIDER' | 'NATIVE' | 'MCP' | 'A2A' | undefined,
        }},
        parseAs: 'text',
      });
      if (!result.response.ok || result.data === undefined) throw apiError(result.response, result.error);
      const blob = new Blob([String(result.data)], {type: kind === 'csv' ? 'text/csv;charset=utf-8' : 'application/x-ndjson'});
      const href = URL.createObjectURL(blob);
      const anchor = document.createElement('a');
      anchor.href = href;
      anchor.download = `tanpopo-traces-export.${kind}`;
      anchor.click();
      window.setTimeout(() => URL.revokeObjectURL(href), 1000);
      setNotice(t('traces.export.done', {format: kind.toUpperCase()}));
    } catch (cause) {
      setMessage(cause instanceof Error ? `${t('traces.export.failed')} ${cause.message}` : t('traces.export.failed'));
    } finally {
      setExportBusy(false);
    }
  }

  function stopLive() {
    eventSourceRef.current?.close();
    eventSourceRef.current = null;
    setLive(false);
    setLivePaused(false);
    livePausedRef.current = false;
    setPausedCount(0);
    pausedBufferRef.current = [];
  }

  function togglePause() {
    const next = !livePausedRef.current;
    livePausedRef.current = next;
    setLivePaused(next);
    if (!next && pausedBufferRef.current.length > 0) {
      const buffered = pausedBufferRef.current;
      pausedBufferRef.current = [];
      setPausedCount(0);
      setTraces(current => [...buffered, ...current].slice(0, 100));
    }
  }

  function startLive() {
    stopLive();
    setLiveReceived(0);
    const params = new URLSearchParams();
    if (liveErrorsOnly) params.set('errors_only', 'true');
    if (applied.model) params.set('model', applied.model);
    const qs = params.toString();
    const source = new EventSource(`/admin/v1/traces/stream${qs ? `?${qs}` : ''}`);
    eventSourceRef.current = source;
    setLive(true);
    source.addEventListener('trace', (event: MessageEvent<string>) => {
      let frame: LiveFrame;
      try { frame = JSON.parse(event.data) as LiveFrame; } catch { return; }
      const row = liveFrameToTrace(frame);
      setLiveReceived(count => count + 1);
      if (livePausedRef.current) {
        pausedBufferRef.current = [row, ...pausedBufferRef.current].slice(0, 100);
        setPausedCount(pausedBufferRef.current.length);
        return;
      }
      setTraces(current => [row, ...current].slice(0, 100));
    });
    source.addEventListener('spike', (event: MessageEvent<string>) => {
      let count = 0;
      try {
        const parsed = JSON.parse(event.data) as {errors_last_minute?: number};
        count = parsed.errors_last_minute ?? 0;
      } catch { /* fall through with 0 */ }
      const now = Date.now();
      if (now - lastAnnounceRef.current > 10000) {
        lastAnnounceRef.current = now;
        setAnnouncement(t('traces.live.spike', {count}));
      }
    });
    source.addEventListener('degraded', () => {
      setNotice(t('traces.live.degraded'));
    });
    source.onerror = () => {
      if (source.readyState === EventSource.CLOSED) {
        setLive(false);
        setMessage(t('traces.live.failed'));
      }
    };
  }

  useEffect(() => {
    return () => {
      eventSourceRef.current?.close();
      eventSourceRef.current = null;
    };
  }, [environmentId]);

  const visible = traces;

  const facetErrorTotal = useMemo(() => {
    if (!facets?.status_counts) return 0;
    return Object.entries(facets.status_counts)
      .filter(([status]) => Number(status) >= 400)
      .reduce((sum, [, count]) => sum + count, 0);
  }, [facets]);

  const loadedErrorTotal = useMemo(() => traces.filter(row => row.status_code >= 400).length, [traces]);
  void EMPTY_FILTERS;

  return (
    <PermissionBoundary hasPermission={mayReadTraces} restrictedLabel={t('traces.restrictedTitle')}>
    <div className="tp-stack">
      <span className="sr-only" role="status" aria-live="polite">{announcement}</span>
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('traces.title')}</h1>
          <p className="tp-page-subtitle">{t('traces.subtitle')}</p>
        </div>
        <div className="tp-page-actions">
          <span className="tp-meta-tag">
            <EyeOff size={13} aria-hidden="true" />
            <span>{t('traces.metadataOnly')}</span>
          </span>
        </div>
      </div>

      <p className="tp-muted">
        <strong>{t('traces.metricsTokenTitle')}.</strong> {t('traces.metricsTokenDesc')}
      </p>

      <MetricStrip
        items={[
          {label: t('traces.metric.visible'), value: formatNumber(visible.length)},
          {label: t('traces.metric.errors'), value: formatNumber(loadedErrorTotal)},
          {label: t('traces.metric.facetErrors'), value: formatNumber(facetErrorTotal)},
        ]}
      />

      <form
        className="tp-toolbar"
        onSubmit={event => {
          event.preventDefault();
          handleSearch();
        }}
      >
        <div className="tp-toolbar-field tp-toolbar-field-wide">
          <TextField label={t('traces.requestIdLookup')} fieldSize="sm" placeholder="req_…" value={requestId} onChange={event => setRequestId(event.target.value)} />
        </div>
        <div className="tp-toolbar-field">
          <TextField label={t('traces.modelFilter')} fieldSize="sm" placeholder={t('traces.modelPlaceholder')} value={modelFilter} onChange={event => setModelFilter(event.target.value)} />
        </div>
        <div className="tp-toolbar-field">
          <TextField label={t('traces.errorCodeFilter')} fieldSize="sm" placeholder={t('traces.errorCodePlaceholder')} value={errorFilter} onChange={event => setErrorFilter(event.target.value)} />
        </div>
        <div className="tp-toolbar-field">
          <SelectField
            label={t('traces.statusFilter')}
            value={statusFilter}
            onChange={setStatusFilter}
            options={[
              {value: '', label: t('traces.statusAny')},
              {value: 'ok', label: t('traces.statusOk')},
              {value: 'error', label: t('traces.statusError')},
            ]}
          />
        </div>
        <div className="tp-toolbar-field">
          <SelectField
            label={t('traces.planeFilter')}
            value={planeFilter}
            onChange={setPlaneFilter}
            options={[
              {value: '', label: t('traces.planeAny')},
              {value: 'PROVIDER', label: 'PROVIDER'},
              {value: 'NATIVE', label: 'NATIVE'},
              {value: 'MCP', label: 'MCP'},
              {value: 'A2A', label: 'A2A'},
            ]}
          />
        </div>
        <div className="tp-toolbar-actions">
          <Button type="submit" variant="primary" size="sm">
            <Search size={14} aria-hidden="true" />
            <span>{t('common.search')}</span>
          </Button>
          <Button type="button" variant="secondary" size="sm" loading={exportBusy} disabled={exportBusy} onClick={() => void handleExport('csv')}>
            <span>{t('traces.export.csv')}</span>
          </Button>
          <Button type="button" variant="secondary" size="sm" loading={exportBusy} disabled={exportBusy} onClick={() => void handleExport('jsonl')}>
            <span>{t('traces.export.jsonl')}</span>
          </Button>
        </div>
      </form>

      <div className="tp-row">
        {live ? (
          <>
            <Button type="button" variant="secondary" size="sm" onClick={stopLive}>
              <span>{t('traces.live.stop')}</span>
            </Button>
            <Button type="button" variant="secondary" size="sm" onClick={togglePause}>
              <span>{livePaused ? t('traces.live.resume') : t('traces.live.pause')}</span>
            </Button>
            {livePaused ? <span className="tp-muted">{t('traces.live.pausedCount', {count: pausedCount})}</span> : null}
            <span className="tp-muted num">{liveReceived}</span>
          </>
        ) : (
          <Button type="button" variant="secondary" size="sm" onClick={startLive}>
            <span>{t('traces.live.start')}</span>
          </Button>
        )}
        <label className="tp-row">
          <input
            type="checkbox"
            checked={liveErrorsOnly}
            onChange={event => setLiveErrorsOnly(event.target.checked)}
          />
          <span>{t('traces.live.errorsOnly')}</span>
        </label>
      </div>

      {notice ? <Banner tone="ok">{notice}</Banner> : null}

      {message ? <Banner tone="danger">{message}</Banner> : null}

      <section className="tp-section">
        <SectionHeader title={t('traces.recentRequests')} count={visible.length} />
        <DataTable
          ariaLabel={t('traces.tableAria')}
          loading={loading}
          rows={visible.slice(0, visibleLimit)}
          rowKey={row => row.request_id}
          onRowClick={row => {
            setRequestId(row.request_id);
            void inspectById(row.request_id);
          }}
          emptyTitle={t('traces.emptyTitle')}
          emptyDescription={t('traces.emptyDesc')}
          columns={[
            {
              id: 'request_id',
              header: t('traces.col.requestId'),
              primary: true,
              width: '23%',
              render: row => (
                <Button
                  variant="ghost"
                  size="sm"
                  className="tp-table-link-btn"
                  onClick={event => {
                    event.stopPropagation();
                    setRequestId(row.request_id);
                    void inspectById(row.request_id);
                  }}
                >
                  <span className="mono">{row.request_id}</span>
                </Button>
              ),
            },
            {id: 'route', header: t('traces.col.route'), width: '16%', render: row => <span className="mono">{row.route_slug}</span>},
            {
              id: 'status',
              header: t('traces.col.status'),
              width: '8%',
              render: row => (
                <StatusPill
                  tone={row.status_code >= 500 ? 'danger' : row.status_code >= 400 ? 'warn' : 'ok'}
                  label={String(row.status_code)}
                />
              ),
            },
            {id: 'error', header: t('traces.col.error'), width: '23%', render: row => <span className="mono">{row.error_code ?? '—'}</span>},
            {
              id: 'accuracy',
              header: t('traces.col.metering'),
              width: '10%',
              render: row => <StatusPill tone={stateTone(row.usage_accuracy)} label={formatOperationalState(row.usage_accuracy)} />,
            },
            {
              id: 'duration',
              header: t('traces.col.duration'),
              width: '9%',
              render: row => <span className="num">{t('common.ms', {value: formatNumber(row.duration_ms)})}</span>,
            },
            {
              id: 'created',
              header: t('traces.col.timestamp'),
              width: '11%',
              hideOnMobile: false,
              render: row => <span className="num tp-muted">{formatTime(row.created_at)}</span>,
            },
          ]}
        />

        <div className="tp-row">
          {visibleLimit < visible.length ? (
            <Button variant="secondary" size="sm" onClick={() => setVisibleLimit(count => count + 25)}>
              {t('traces.showMore', {count: formatNumber(visible.length - visibleLimit)})}
            </Button>
          ) : null}
          {!loading && nextCursor ? (
            <Button variant="secondary" size="sm" loading={loadingMore} onClick={() => void loadMore()}>
              {loadingMore ? t('traces.loadingNext') : t('traces.loadOlder')}
            </Button>
          ) : null}
        </div>
      </section>

      <Drawer
        open={selected !== null}
        onClose={() => setSelected(null)}
        size="lg"
        title={t('traces.waterfallTitle')}
        subtitle={selected?.request_id}
      >
        {selected ? (
          <>
            <KeyValueList
              items={[
                {label: t('traces.col.requestId'), value: selected.request_id, mono: true},
                {label: t('traces.col.route'), value: selected.route_slug, mono: true},
                {
                  label: t('traces.httpStatusError'),
                  value: (
                    <div className="tp-row">
                      <StatusPill
                        tone={selected.status_code >= 500 ? 'danger' : selected.status_code >= 400 ? 'warn' : 'ok'}
                        label={String(selected.status_code)}
                      />
                      {selected.error_code ? <span className="mono">{selected.error_code}</span> : null}
                    </div>
                  ),
                },
                {
                  label: t('traces.usageAccuracyCost'),
                  value: (
                    <div className="tp-row">
                      <StatusPill tone={stateTone(selected.usage_accuracy)} label={formatOperationalState(selected.usage_accuracy)} />
                      <span className="mono">{formatMicroUSD(selected.total_cost_micros)}</span>
                    </div>
                  ),
                },
                {label: t('traces.totalDuration'), value: t('common.ms', {value: formatNumber(selected.duration_ms)}), mono: true},
                {label: t('traces.recordedAt'), value: formatDateTime(selected.created_at)},
              ]}
            />

            <section className="tp-section">
              <h3>{t('traces.executionStages')}</h3>
              {(selected.waterfall_stages ?? []).length === 0 ? (
                <p className="tp-muted">{t('traces.noStages')}</p>
              ) : (
                <TraceWaterfall
                  label={t('traces.executionStages')}
                  stages={(selected.waterfall_stages ?? []).map((stage, index) => ({
                    id: `${stage.stage}-${index}`,
                    label: stageLabel(t, stage.stage),
                    durationMs: stage.duration_ms,
                    detail: formatOperationalState(stage.outcome),
                  }))}
                />
              )}
            </section>
          </>
        ) : null}
      </Drawer>
    </div>
    </PermissionBoundary>
  );
}
