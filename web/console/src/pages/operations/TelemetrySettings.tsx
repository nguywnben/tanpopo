import {useCallback, useEffect, useState} from 'react';
import {
  deleteTelemetryExporters,
  getRetentionSettings,
  getTelemetryExporters,
  getTelemetrySampling,
  runRetention,
  testTelemetryExporter,
  updateRetentionSettings,
  updateTelemetryExporters,
  updateTelemetrySampling,
  type TelemetryExporterPreset,
} from '../../api/managementClient';
import {PermissionBoundary, StackedResponsiveTable} from '../../ui/patterns';
import {Banner, Button, CodeBlock, EmptyState, SectionHeader, SelectField, StatusPill, TextField} from '../../ui/primitives';
import {Skeleton, Switch} from '../../ui/primitives/canonical';
import {useI18n} from '../../i18n/I18nProvider';

// TP-IMP-0076 (FEAT-050/051/052): telemetry retention, guarded OTLP
// collector presets (PG-008) and warehouse sampling settings for the
// Operations console surface. Errors surface through Banner with
// localized canonical codes; denied roles see PermissionBoundary chrome
// only (never EmptyState on 403).

type PresetDraft = TelemetryExporterPreset & {cidrsText: string};

function errText(cause: unknown, t: (key: string, params?: Record<string, string | number>) => string): string {
  const code = cause && typeof cause === 'object' && 'code' in cause ? String((cause as {code?: unknown}).code ?? '') : '';
  if (code.includes('ssrf_cidr_disallowed')) return t('operations.err.ssrfDenied');
  if (code.includes('high_risk_logging_requires_unsampled_sink')) return t('operations.err.highRiskSink');
  if (code.includes('invalid_sample_rate_bps')) return t('operations.err.invalidSampleRate');
  if (code.includes('optimistic_lock_conflict')) return t('operations.err.conflict');
  if (code.includes('retention_below_compliance_floor')) return t('operations.err.retentionFloor');
  return cause instanceof Error ? cause.message : t('common.requestFailed');
}

function numField(data: unknown, key: string, fallback: number): number {
  if (data && typeof data === 'object' && key in (data as Record<string, unknown>)) {
    const v = (data as Record<string, unknown>)[key];
    return typeof v === 'number' && Number.isFinite(v) ? v : fallback;
  }
  return fallback;
}

function boolField(data: unknown, key: string, fallback: boolean): boolean {
  if (data && typeof data === 'object' && key in (data as Record<string, unknown>)) {
    const v = (data as Record<string, unknown>)[key];
    return typeof v === 'boolean' ? v : fallback;
  }
  return fallback;
}

function presetEnvLines(presets: PresetDraft[]): string {
  return presets
    .map(p => {
      const lines = [`# ${p.name}`, `TANPOPO_OTLP_ENDPOINT=${p.endpoint}`];
      if (p.allow_private_ip) lines.push('TANPOPO_OTLP_ALLOW_PRIVATE_IP=true');
      const cidrs = p.cidrsText.split(',').map(s => s.trim()).filter(Boolean);
      if (cidrs.length > 0) lines.push(`TANPOPO_OTLP_ALLOWED_CIDRS=${cidrs.join(',')}`);
      return lines.join('\n');
    })
    .join('\n\n');
}

export function TelemetrySettings({authorized}: {authorized: boolean}) {
  const {t} = useI18n();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);

  // Retention (FND-006)
  const [traceDays, setTraceDays] = useState('30');
  const [auditDays, setAuditDays] = useState('365');
  const [debugEnabled, setDebugEnabled] = useState(false);
  const [debugHours, setDebugHours] = useState('24');
  const [retentionVersion, setRetentionVersion] = useState(1);
  const [runSummary, setRunSummary] = useState<Record<string, unknown> | null>(null);
  const [runDry, setRunDry] = useState(false);

  // Exporters (FEAT-050)
  const [presets, setPresets] = useState<PresetDraft[]>([]);
  const [exportersVersion, setExportersVersion] = useState(1);
  const [probeResults, setProbeResults] = useState<Record<number, boolean>>({});

  // Sampling (FEAT-052)
  const [sampleBps, setSampleBps] = useState('10000');
  const [archiveSink, setArchiveSink] = useState(false);
  const [highRisk, setHighRisk] = useState(false);
  const [samplingVersion, setSamplingVersion] = useState(1);
  const [warehouseStats, setWarehouseStats] = useState<{sent: number; dropped: number; failed: number} | null>(null);

  const load = useCallback(async () => {
    if (!authorized) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError('');
    try {
      const [ret, exp, sam] = await Promise.all([getRetentionSettings(), getTelemetryExporters(), getTelemetrySampling()]);
      setTraceDays(String(numField(ret, 'trace_metadata_ttl_days', 30)));
      setAuditDays(String(numField(ret, 'audit_ledger_ttl_days', 365)));
      setDebugEnabled(boolField(ret, 'debug_payload_capture_enabled', false));
      setDebugHours(String(numField(ret, 'debug_payload_ttl_hours', 24)));
      setRetentionVersion(numField(ret, 'version', 1));
      const rawPresets = (exp && typeof exp === 'object' && Array.isArray((exp as Record<string, unknown>).presets)
        ? ((exp as Record<string, unknown>).presets as Array<Record<string, unknown>>)
        : []) as Array<Record<string, unknown>>;
      setPresets(rawPresets.map(p => ({
        name: String(p.name ?? ''),
        protocol: p.protocol === 'otlp-grpc' ? 'otlp-grpc' : 'otlp-http',
        endpoint: String(p.endpoint ?? ''),
        allow_private_ip: p.allow_private_ip === true,
        allowed_cidrs: Array.isArray(p.allowed_cidrs) ? (p.allowed_cidrs as unknown[]).map(String) : [],
        cidrsText: Array.isArray(p.allowed_cidrs) ? (p.allowed_cidrs as unknown[]).map(String).join(',') : '',
      })));
      setExportersVersion(numField(exp, 'version', 1));
      setSampleBps(String(numField(sam, 'healthy_sample_rate_bps', 10000)));
      setArchiveSink(boolField(sam, 'archive_sink_configured', false));
      setHighRisk(boolField(sam, 'eu_ai_act_high_risk_mode', false));
      setSamplingVersion(numField(sam, 'version', 1));
      const stats = sam && typeof sam === 'object' ? (sam as Record<string, unknown>).warehouse_stats : undefined;
      if (stats && typeof stats === 'object') {
        setWarehouseStats({
          sent: numField(stats, 'sent', 0),
          dropped: numField(stats, 'dropped', 0),
          failed: numField(stats, 'failed_batches', 0),
        });
      } else {
        setWarehouseStats(null);
      }
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setLoading(false);
    }
  }, [authorized, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const saveRetention = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const data = await updateRetentionSettings({
        trace_metadata_ttl_days: Number(traceDays),
        audit_ledger_ttl_days: Number(auditDays),
        debug_payload_capture_enabled: debugEnabled,
        debug_payload_ttl_hours: Number(debugHours),
      }, retentionVersion);
      setRetentionVersion(numField(data, 'version', retentionVersion + 1));
      setNotice(t('operations.retention.saved'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  const executeRun = async (dryRun: boolean) => {
    setBusy(true);
    setError('');
    setNotice('');
    setRunDry(dryRun);
    try {
      const data = await runRetention(dryRun);
      setRunSummary(data as Record<string, unknown>);
      if (!dryRun) {
        setNotice(t('operations.retention.runResult', {
          traces: numField(data, 'deleted_traces_meta', 0),
          blobs: numField(data, 'deleted_debug_blobs', 0),
        }));
      }
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  const heldCount = runSummary
    ? numField(runSummary, 'held_traces_meta', 0) + numField(runSummary, 'held_debug_blobs', 0)
    : 0;

  const updatePreset = (index: number, patch: Partial<PresetDraft>) => {
    setPresets(prev => prev.map((p, i) => (i === index ? {...p, ...patch} : p)));
  };

  const saveExporters = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const payload: TelemetryExporterPreset[] = presets.map(p => ({
        name: p.name,
        protocol: p.protocol,
        endpoint: p.endpoint,
        allow_private_ip: p.allow_private_ip === true,
        allowed_cidrs: p.cidrsText.split(',').map(s => s.trim()).filter(Boolean),
      }));
      const data = await updateTelemetryExporters(payload, exportersVersion);
      setExportersVersion(numField(data, 'version', exportersVersion + 1));
      setNotice(t('operations.exporters.saved'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  const deleteAllExporters = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const data = await deleteTelemetryExporters(exportersVersion);
      setExportersVersion(numField(data, 'version', exportersVersion + 1));
      setPresets([]);
      setNotice(t('operations.exporters.saved'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  const probePreset = async (index: number) => {
    const p = presets[index];
    if (!p) return;
    setError('');
    try {
      const data = await testTelemetryExporter({
        endpoint: p.endpoint,
        allow_private_ip: p.allow_private_ip === true,
        allowed_cidrs: p.cidrsText.split(',').map(s => s.trim()).filter(Boolean),
      });
      setProbeResults(prev => ({...prev, [index]: boolField(data, 'reachable', false)}));
    } catch (cause) {
      setProbeResults(prev => ({...prev, [index]: false}));
      setError(errText(cause, t));
    }
  };

  const saveSampling = async () => {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const data = await updateTelemetrySampling({
        healthy_sample_rate_bps: Number(sampleBps),
        archive_sink_configured: archiveSink,
        eu_ai_act_high_risk_mode: highRisk,
      }, samplingVersion);
      setSamplingVersion(numField(data, 'version', samplingVersion + 1));
      setNotice(t('operations.sampling.saved'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  };

  if (!authorized) {
    return (
      <div className="tp-stack">
        <section className="tp-section">
          <SectionHeader title={t('operations.retention.title')} />
          <PermissionBoundary hasPermission={false}>{null}</PermissionBoundary>
        </section>
        <section className="tp-section">
          <SectionHeader title={t('operations.exporters.title')} />
          <PermissionBoundary hasPermission={false}>{null}</PermissionBoundary>
        </section>
        <section className="tp-section">
          <SectionHeader title={t('operations.sampling.title')} />
          <PermissionBoundary hasPermission={false}>{null}</PermissionBoundary>
        </section>
      </div>
    );
  }

  return (
    <div className="tp-stack">
      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}
      {loading ? <Skeleton lines={6} /> : null}

      <section className="tp-section">
        <SectionHeader title={t('operations.retention.title')} />
        <p className="tp-muted">{t('operations.retention.desc')}</p>
        <PermissionBoundary hasPermission={authorized}>
          <div className="tp-stack" style={{marginTop: 12}}>
            <TextField label={t('operations.retention.traceDays')} type="number" min={1} max={90} value={traceDays} onChange={e => setTraceDays(e.target.value)} disabled={busy} />
            <TextField label={t('operations.retention.auditDays')} type="number" min={365} value={auditDays} onChange={e => setAuditDays(e.target.value)} disabled={busy} />
            <Switch label={t('operations.retention.debugEnabled')} checked={debugEnabled} onChange={setDebugEnabled} disabled={busy} />
            <TextField label={t('operations.retention.debugHours')} type="number" min={1} max={72} value={debugHours} onChange={e => setDebugHours(e.target.value)} disabled={busy} />
            <div className="tp-cluster-actions">
              <Button type="button" onClick={() => void saveRetention()} disabled={busy} loading={busy}>
                {t('operations.retention.save')}
              </Button>
              <Button type="button" variant="secondary" onClick={() => void executeRun(true)} disabled={busy}>
                {t('operations.retention.runDry')}
              </Button>
              <Button type="button" variant="secondary" onClick={() => void executeRun(false)} disabled={busy}>
                {t('operations.retention.runNow')}
              </Button>
            </div>
            {heldCount > 0 ? (
              <Banner tone="warn" title={t('operations.retention.heldNote', {held: heldCount})} />
            ) : null}
            {runSummary ? (
              <CodeBlock title={t('operations.retention.title')} code={JSON.stringify(runSummary, null, 2)} />
            ) : null}
            {runDry && runSummary ? <p className="tp-muted">{t('operations.retention.runDry')}</p> : null}
          </div>
        </PermissionBoundary>
      </section>

      <section className="tp-section">
        <SectionHeader title={t('operations.exporters.title')} count={presets.length} />
        <p className="tp-muted">{t('operations.exporters.desc')}</p>
        <PermissionBoundary hasPermission={authorized}>
          <div style={{marginTop: 12}}>
            <StackedResponsiveTable<PresetDraft>
              ariaLabel={t('operations.exporters.title')}
              rows={presets}
              rowKey={row => `${row.name}-${row.endpoint}`}
              loading={loading}
              emptyTitle={t('operations.exporters.empty')}
              columns={[
                {
                  id: 'name', header: t('operations.exporters.name'), primary: true,
                  render: (row) => { const index = presets.indexOf(row); return (
                    <TextField label={t('operations.exporters.name')} fieldSize="sm" value={row.name} onChange={e => updatePreset(index, {name: e.target.value})} disabled={busy} />
                  ); },
                },
                {
                  id: 'protocol', header: t('operations.exporters.protocol'),
                  render: (row) => { const index = presets.indexOf(row); return (
                    <SelectField
                      label={t('operations.exporters.protocol')}
                      value={row.protocol}
                      onChange={value => updatePreset(index, {protocol: value === 'otlp-grpc' ? 'otlp-grpc' : 'otlp-http'})}
                      disabled={busy}
                      options={[
                        {value: 'otlp-http', label: 'otlp-http'},
                        {value: 'otlp-grpc', label: 'otlp-grpc'},
                      ]}
                    />
                  ); },
                },
                {
                  id: 'endpoint', header: t('operations.exporters.endpoint'),
                  render: (row) => { const index = presets.indexOf(row); return (
                    <TextField label={t('operations.exporters.endpoint')} fieldSize="sm" type="url" value={row.endpoint} onChange={e => updatePreset(index, {endpoint: e.target.value})} disabled={busy} />
                  ); },
                },
                {
                  id: 'allowPrivate', header: t('operations.exporters.allowPrivate'),
                  render: (row) => { const index = presets.indexOf(row); return (
                    <Switch label={t('operations.exporters.allowPrivate')} checked={row.allow_private_ip === true} onChange={checked => updatePreset(index, {allow_private_ip: checked})} disabled={busy} />
                  ); },
                },
                {
                  id: 'cidrs', header: t('operations.exporters.cidrs'),
                  render: (row) => { const index = presets.indexOf(row); return (
                    <TextField label={t('operations.exporters.cidrs')} fieldSize="sm" value={row.cidrsText} onChange={e => updatePreset(index, {cidrsText: e.target.value})} disabled={busy} />
                  ); },
                },
                {
                  id: 'probe', header: t('operations.exporters.test'),
                  render: (row) => { const index = presets.indexOf(row); return (
                    <span style={{display: 'inline-flex', gap: 8, alignItems: 'center'}}>
                      <Button type="button" size="sm" variant="secondary" onClick={() => void probePreset(index)} disabled={busy || !row.endpoint}>
                        {t('operations.exporters.test')}
                      </Button>
                      {index in probeResults ? (
                        <StatusPill
                          tone={probeResults[index] ? 'ok' : 'danger'}
                          label={probeResults[index] ? t('operations.exporters.reachable') : t('operations.exporters.unreachable')}
                        />
                      ) : null}
                      <Button type="button" size="sm" variant="danger-outline" onClick={() => setPresets(prev => prev.filter((_, i) => i !== index))} disabled={busy}>
                        {t('operations.exporters.remove')}
                      </Button>
                    </span>
                  ); },
                },
              ]}
            />
            {presets.length === 0 && !loading ? <EmptyState title={t('operations.exporters.empty')} /> : null}
            <div className="tp-cluster-actions" style={{marginTop: 12}}>
              <Button
                type="button" variant="secondary"
                onClick={() => setPresets(prev => [...prev, {name: `preset-${prev.length + 1}`, protocol: 'otlp-http', endpoint: '', allow_private_ip: false, allowed_cidrs: [], cidrsText: ''}])}
                disabled={busy}
              >
                {t('operations.exporters.add')}
              </Button>
              <Button type="button" onClick={() => void saveExporters()} disabled={busy} loading={busy}>
                {t('operations.exporters.save')}
              </Button>
              <Button type="button" variant="danger-outline" onClick={() => void deleteAllExporters()} disabled={busy || presets.length === 0}>
                {t('operations.exporters.deleteAll')}
              </Button>
            </div>
            {presets.length > 0 ? (
              <div style={{marginTop: 12}}>
                <CodeBlock title={t('operations.exporters.presetsEnv')} code={presetEnvLines(presets)} />
              </div>
            ) : null}
          </div>
        </PermissionBoundary>
      </section>

      <section className="tp-section">
        <SectionHeader title={t('operations.sampling.title')} />
        <PermissionBoundary hasPermission={authorized}>
          <div className="tp-stack" style={{marginTop: 12}}>
            <TextField label={t('operations.sampling.rate')} type="number" min={0} max={10000} value={sampleBps} onChange={e => setSampleBps(e.target.value)} disabled={busy} />
            <Switch label={t('operations.sampling.archiveSink')} checked={archiveSink} onChange={setArchiveSink} disabled={busy} />
            <Switch label={t('operations.sampling.highRisk')} checked={highRisk} onChange={setHighRisk} disabled={busy} />
            <div className="tp-cluster-actions">
              <Button type="button" onClick={() => void saveSampling()} disabled={busy} loading={busy}>
                {t('operations.sampling.save')}
              </Button>
            </div>
            {warehouseStats ? (
              <p className="tp-muted">
                {t('operations.sampling.stats', {sent: warehouseStats.sent, dropped: warehouseStats.dropped, failed: warehouseStats.failed})}
              </p>
            ) : null}
          </div>
        </PermissionBoundary>
      </section>
    </div>
  );
}
