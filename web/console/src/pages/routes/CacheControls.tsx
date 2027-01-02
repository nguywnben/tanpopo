import {useCallback, useEffect, useState} from 'react';
import {api, apiError} from '../../api/client';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {PermissionBoundary} from '../../ui/patterns/boundaries';
import {Banner, Button, EmptyState, KeyValueList, MetricStrip, SectionHeader, SelectField, TextField} from '../../ui/primitives';
import {Skeleton, Switch} from '../../ui/primitives/canonical';

type Analytics = components['schemas']['CacheAnalyticsResponse'];
type SemanticNamespace = components['schemas']['SemanticNamespace'];
type SemanticMode = 'OFF' | 'SHADOW_LOG_ONLY' | 'LIVE_SERVE';

function errStatus(error: unknown): number {
  return error && typeof error === 'object' && 'status' in error ? Number((error as {status?: unknown}).status) : 0;
}

function errText(cause: unknown, t: (key: string) => string): string {
  return cause instanceof Error ? cause.message : t('common.requestFailed');
}

/**
 * DOM-07 cache controls (TP-IMP-0073, FEAT-044..046): tenant-scoped
 * exact/semantic cache analytics (counts only), scoped invalidation,
 * the X-Tanpopo-No-Cache labelled switch, and semantic namespace
 * configuration. Project-DEK encryption at rest is non-optional
 * chrome copy, never a toggle. Denied (403) renders PermissionBoundary
 * chrome only — never counters or EmptyState (PG-014).
 */
export function CacheControls({
  projectId,
  environmentId = '',
  environments = [],
  canWrite = false,
}: {
  projectId: string;
  environmentId?: string;
  environments?: Array<{id: string; slug?: string}>;
  canWrite?: boolean;
}) {
  const {t, formatNumber} = useI18n();
  const [analytics, setAnalytics] = useState<Analytics | null>(null);
  const [loading, setLoading] = useState(true);
  const [denied, setDenied] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const [tier, setTier] = useState<'exact' | 'semantic'>('exact');
  const [envId, setEnvId] = useState(environmentId);
  const [noCache, setNoCache] = useState(false);
  const [nsMode, setNsMode] = useState<SemanticMode>('OFF');
  const [nsFloor, setNsFloor] = useState('9500');
  const [nsExtId, setNsExtId] = useState('');

  useEffect(() => {
    setEnvId(environmentId);
  }, [environmentId]);

  const load = useCallback(async () => {
    if (!projectId) {
      setAnalytics(null);
      setLoading(false);
      return;
    }
    setLoading(true);
    setError('');
    try {
      const query: {project_id: string; env_id?: string} = {project_id: projectId};
      if (envId) query.env_id = envId;
      const result = await api.GET('/admin/v1/cache/analytics', {params: {query}});
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setAnalytics(result.data);
      setDenied(false);
    } catch (cause) {
      if (errStatus(cause) === 403) {
        setDenied(true);
        setAnalytics(null);
      } else {
        setError(errText(cause, t));
      }
    } finally {
      setLoading(false);
    }
  }, [projectId, envId, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const invalidate = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const result = await api.POST('/admin/v1/cache:invalidate', {
        params: {query: {tier}},
        body: {project_id: projectId, env_id: envId || undefined, tier},
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      const count = result.data.deleted_entries ?? result.data.flushed_entries ?? 0;
      setNotice(t('routes.cache.invalidatedNotice', {count: formatNumber(count)}));
      await load();
    } catch (cause) {
      if (errStatus(cause) === 403) setDenied(true);
      else setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  const saveNamespace = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const floor = Number.parseInt(nsFloor, 10);
      const result = await api.POST('/admin/v1/cache/semantic/namespaces', {
        body: {
          project_id: projectId,
          env_id: envId,
          extension_installation_id: nsExtId.trim(),
          mode: nsMode,
          similarity_floor_bps: Number.isFinite(floor) ? floor : 9500,
          ttl_ms: 3600000,
        },
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setNotice(t('routes.cache.namespaceSavedNotice'));
      await load();
    } catch (cause) {
      if (errStatus(cause) === 403) setDenied(true);
      else setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  const envOptions = environments.length > 0
    ? environments.map(e => ({value: e.id, label: e.slug ?? e.id}))
    : environmentId
      ? [{value: environmentId, label: environmentId}]
      : [];

  const namespaces: SemanticNamespace[] = analytics?.semantic?.namespaces ?? [];
  const modeLabel = (mode: string) =>
    mode === 'LIVE_SERVE'
      ? t('routes.cache.modeLive')
      : mode === 'SHADOW_LOG_ONLY'
        ? t('routes.cache.modeShadow')
        : t('routes.cache.modeOff');

  return (
    <div className="tp-stack-sm" data-testid="cache-controls">
      <SectionHeader title={t('routes.cache.title')} />
      <p className="tp-hint">{t('routes.cache.description')}</p>
      <Banner tone="info">{t('routes.cache.encryptionChrome')}</Banner>
      <PermissionBoundary hasPermission={!denied}>
        {loading ? (
          <Skeleton lines={3} />
        ) : (
          <>
            {error ? <Banner tone="danger">{error}</Banner> : null}
            {notice ? <Banner tone="ok">{notice}</Banner> : null}
            {analytics?.exact ? (
              <MetricStrip
                items={[
                  {label: t('routes.cache.statEntries'), value: formatNumber(analytics.exact.entries ?? 0)},
                  {label: t('routes.cache.statLiveEntries'), value: formatNumber(analytics.exact.live_entries ?? 0)},
                  {label: t('routes.cache.statHitsL1'), value: formatNumber(analytics.exact.counters?.hits_l1 ?? 0)},
                  {label: t('routes.cache.statHitsL2'), value: formatNumber(analytics.exact.counters?.hits_l2 ?? 0)},
                  {label: t('routes.cache.statMisses'), value: formatNumber(analytics.exact.counters?.misses ?? 0)},
                  {label: t('routes.cache.statBypasses'), value: formatNumber(analytics.exact.counters?.bypasses ?? 0)},
                  {label: t('routes.cache.statAvoidedCost'), value: formatNumber(analytics.exact.counters?.avoided_cost_micros ?? 0)},
                  {label: t('routes.cache.statSemanticHits'), value: formatNumber(analytics.semantic?.counters?.hits_semantic ?? 0)},
                  {label: t('routes.cache.statShadowWouldHits'), value: formatNumber(analytics.semantic?.counters?.shadow_would_hits ?? 0)},
                ]}
              />
            ) : null}
            <div className="tp-grid-2">
              <SelectField
                label={t('routes.cache.tierLabel')}
                value={tier}
                onChange={v => setTier(v as 'exact' | 'semantic')}
                options={[
                  {value: 'exact', label: t('routes.cache.tierExact')},
                  {value: 'semantic', label: t('routes.cache.tierSemantic')},
                ]}
              />
              <SelectField
                label={t('common.environment')}
                value={envId}
                onChange={setEnvId}
                options={envOptions}
                disabled={envOptions.length === 0}
              />
            </div>
            <Switch
              id="tp-cache-no-cache"
              label={t('routes.cache.noCacheLabel')}
              checked={noCache}
              onChange={setNoCache}
            />
            {noCache ? <p className="tp-hint">{t('routes.cache.noCacheEffect')}</p> : null}
            <div>
              <Button variant="secondary" size="sm" disabled={!canWrite || busy || !projectId} onClick={() => void invalidate()}>
                {t('routes.cache.invalidateButton')}
              </Button>
            </div>
            <SectionHeader title={t('routes.cache.namespaceTitle')} />
            {namespaces.length === 0 ? (
              <EmptyState title={t('routes.cache.emptyNamespaces')} />
            ) : (
              namespaces.map(ns => (
                <KeyValueList
                  key={ns.id}
                  items={[
                    {label: t('common.environment'), value: ns.env_id, mono: true},
                    {label: t('routes.cache.modeLabel'), value: modeLabel(ns.mode)},
                    {label: t('routes.cache.floorLabel'), value: formatNumber(ns.similarity_floor_bps)},
                    {label: t('routes.cache.statEntries'), value: formatNumber(ns.entry_count)},
                  ]}
                />
              ))
            )}
            <div className="tp-grid-2">
              <SelectField
                label={t('routes.cache.modeLabel')}
                value={nsMode}
                onChange={v => setNsMode(v as SemanticMode)}
                options={[
                  {value: 'OFF', label: t('routes.cache.modeOff')},
                  {value: 'SHADOW_LOG_ONLY', label: t('routes.cache.modeShadow')},
                  {value: 'LIVE_SERVE', label: t('routes.cache.modeLive')},
                ]}
              />
              <TextField
                label={t('routes.cache.floorLabel')}
                value={nsFloor}
                onChange={e => setNsFloor(e.target.value)}
                inputMode="numeric"
              />
              <TextField
                label={t('routes.cache.extensionLabel')}
                value={nsExtId}
                onChange={e => setNsExtId(e.target.value)}
              />
            </div>
            <div>
              <Button variant="primary" size="sm" disabled={!canWrite || busy || !projectId || !envId || !nsExtId.trim()} onClick={() => void saveNamespace()}>
                {t('routes.cache.saveNamespaceButton')}
              </Button>
            </div>
          </>
        )}
      </PermissionBoundary>
    </div>
  );
}
