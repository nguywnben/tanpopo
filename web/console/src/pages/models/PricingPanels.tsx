import {useCallback, useEffect, useMemo, useState, type FormEvent} from 'react';
import {api} from '../../api/client';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {PicoAmountDisplay} from '../../ui/patterns/PicoAmountDisplay';
import {PermissionBoundary} from '../../ui/patterns/boundaries';
import {StackedResponsiveTable} from '../../ui/patterns/data';
import {
  Banner,
  Button,
  RowActionsMenu,
  SectionHeader,
  SelectField,
  StatusPill,
  TextAreaField,
  TextField,
  formatOperationalState,
  stateTone,
} from '../../ui/primitives';
import {ConfirmDialog} from '../../ui/primitives/Overlays';
import {
  CREATE_LAYERS,
  DENOMINATORS,
  POSTURES,
  SERVICE_TIERS,
  SOURCE_KINDS,
  UNIT_KINDS,
  picoStrForDenominator,
  usdPer1MFromPico,
} from './pricingMoney';

// TP-IMP-0063 pricing surface (FEAT-017/018/020): Rate Card v3
// overrides with dual-unit USD/1M editing, signed .tpmpack import
// with provenance, and the >25% price-swing quarantine queue.

type RateCardVersion = components['schemas']['RateCardVersionResource'];
type RateCardTier = components['schemas']['RateCardTierV3'];
type ModelPack = components['schemas']['ModelIntelligencePackResource'];
type PackImportResult = components['schemas']['ModelPackImportResult'];
type PriceQuarantine = components['schemas']['PriceQuarantineResource'];
type Deployment = components['schemas']['ModelDeployment'];
type LogicalModel = components['schemas']['LogicalModel'];

type TierRow = {
  dimension: string;
  modality_tier: string;
  usdPer1M: string;
  denominator: string;
  minContext: string;
  maxContext: string;
};

const emptyTierRow = (): TierRow => ({
  dimension: 'INPUT_TOKEN',
  modality_tier: 'STANDARD',
  usdPer1M: '',
  denominator: '1000000',
  minContext: '0',
  maxContext: '',
});

const KNOWN_ERROR_CODES = new Set([
  'invalid_rate_card',
  'invalid_tpmpack_signature',
  'scientific_notation_forbidden',
  'invalid_tpmpack',
  'tpmpack_expired',
  'pack_version_conflict',
  'quarantine_already_resolved',
  'optimistic_lock_conflict',
  'resource_not_found',
  'model_pricing_unconfigured',
  'modality_rate_missing',
]);

function errorCodeOf(error: unknown): string {
  const candidate = (error as {error?: {code?: string}} | undefined)?.error?.code;
  return typeof candidate === 'string' ? candidate : '';
}

type ConfirmTarget =
  | {kind: 'end'; version: RateCardVersion}
  | {kind: 'approve'; quarantine: PriceQuarantine}
  | {kind: 'reject'; quarantine: PriceQuarantine}
  | null;

export function PricingPanel({
  deployments,
  models,
  canManage,
}: {
  deployments: Deployment[];
  models: LogicalModel[];
  canManage: boolean;
}) {
  const {t} = useI18n();
  const [rateCards, setRateCards] = useState<RateCardVersion[]>([]);
  const [packs, setPacks] = useState<ModelPack[]>([]);
  const [quarantines, setQuarantines] = useState<PriceQuarantine[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [deploymentFilter, setDeploymentFilter] = useState('');
  const [confirmTarget, setConfirmTarget] = useState<ConfirmTarget>(null);
  const [highlightQuarantineId, setHighlightQuarantineId] = useState('');

  // Override form state (create and supersede share the editor).
  const [editingVersion, setEditingVersion] = useState<RateCardVersion | null>(null);
  const [formDeploymentId, setFormDeploymentId] = useState('');
  const [formLayer, setFormLayer] = useState<string>('STICKY_ENTERPRISE_OVERRIDE');
  const [formPosture, setFormPosture] = useState<string>('NONE');
  const [formMemo, setFormMemo] = useState('');
  const [formEffectiveFromMs, setFormEffectiveFromMs] = useState('');
  const [tierRows, setTierRows] = useState<TierRow[]>([emptyTierRow()]);
  const [formError, setFormError] = useState('');

  // Pack import state.
  const [packJson, setPackJson] = useState('');
  const [packSourceKind, setPackSourceKind] = useState<string>('SIGNED_COURIER_IMPORT');
  const [packError, setPackError] = useState('');
  const [importSummary, setImportSummary] = useState<PackImportResult | null>(null);

  const slugById = useMemo(() => new Map(models.map(m => [m.id, m.slug])), [models]);
  const deploymentLabel = useCallback(
    (dep: Deployment) => {
      const slug = slugById.get(dep.logical_model_id) ?? dep.logical_model_id;
      return `${dep.upstream_model_name} (${slug} · ${dep.id.slice(-8)})`;
    },
    [slugById],
  );

  const localizeError = useCallback(
    (cause: unknown): string => {
      const code = errorCodeOf(cause);
      if (code && KNOWN_ERROR_CODES.has(code)) {
        return t(`models.pricing.error.${code}`);
      }
      return t('models.pricing.error.generic');
    },
    [t],
  );

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [cardsRes, packsRes, quarRes] = await Promise.all([
        api.GET('/admin/v1/rate-cards', {
          params: {query: deploymentFilter ? {deployment_id: deploymentFilter, limit: 200} : {limit: 200}},
        }),
        api.GET('/admin/v1/model-packs', {params: {query: {limit: 50}}}),
        api.GET('/admin/v1/price-quarantines', {params: {query: {state: 'PENDING_FINOPS_REVIEW', limit: 50}}}),
      ]);
      if (cardsRes.error) throw cardsRes.error;
      if (packsRes.error) throw packsRes.error;
      if (quarRes.error) throw quarRes.error;
      setRateCards(cardsRes.data?.data ?? []);
      setPacks(packsRes.data?.data ?? []);
      setQuarantines(quarRes.data?.data ?? []);
      setError('');
    } catch (cause) {
      setError(localizeError(cause));
    } finally {
      setLoading(false);
    }
  }, [deploymentFilter, localizeError]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  useEffect(() => {
    const param = new URLSearchParams(window.location.search).get('quarantine');
    if (param) setHighlightQuarantineId(param);
  }, []);

  const resetForm = useCallback(() => {
    setEditingVersion(null);
    setFormDeploymentId('');
    setFormLayer('STICKY_ENTERPRISE_OVERRIDE');
    setFormPosture('NONE');
    setFormMemo('');
    setFormEffectiveFromMs('');
    setTierRows([emptyTierRow()]);
    setFormError('');
  }, []);

  const startEdit = useCallback((version: RateCardVersion) => {
    setEditingVersion(version);
    setFormDeploymentId(version.deployment_id ?? '');
    setFormLayer(version.precedence_layer);
    setFormPosture(version.zero_cost_posture ?? 'NONE');
    setFormMemo(version.contract_ref_memo ?? '');
    setFormEffectiveFromMs('');
    setTierRows(
      version.tiers.map(tier => ({
        dimension: tier.dimension,
        modality_tier: tier.modality_tier,
        usdPer1M: usdPer1MFromPico(tier.rate_pico_str, tier.unit_denominator) ?? '',
        denominator: String(tier.unit_denominator),
        minContext: String(tier.context_bracket_min_tokens ?? 0),
        maxContext: tier.context_bracket_max_tokens == null ? '' : String(tier.context_bracket_max_tokens),
      })),
    );
    setFormError('');
  }, []);

  const buildTiers = useCallback((): {tiers?: RateCardTier[]; errorKey?: string} => {
    const tiers: RateCardTier[] = [];
    for (const row of tierRows) {
      const pico = picoStrForDenominator(row.usdPer1M, Number(row.denominator));
      if (pico === null) {
        return {errorKey: 'models.pricing.error.invalidUsd'};
      }
      const minContext = Number(row.minContext || '0');
      if (!Number.isInteger(minContext) || minContext < 0) {
        return {errorKey: 'models.pricing.error.invalidUsd'};
      }
      let maxContext: number | null = null;
      if (row.maxContext.trim() !== '') {
        maxContext = Number(row.maxContext);
        if (!Number.isInteger(maxContext) || maxContext < 1) {
          return {errorKey: 'models.pricing.error.invalidUsd'};
        }
      }
      tiers.push({
        dimension: row.dimension as RateCardTier['dimension'],
        modality_tier: row.modality_tier as RateCardTier['modality_tier'],
        rate_pico_str: pico,
        unit_denominator: Number(row.denominator) as RateCardTier['unit_denominator'],
        context_bracket_min_tokens: minContext,
        context_bracket_max_tokens: maxContext,
      });
    }
    if (tiers.length === 0) {
      return {errorKey: 'models.pricing.error.invalidUsd'};
    }
    return {tiers};
  }, [tierRows]);

  async function handleSubmitOverride(event: FormEvent) {
    event.preventDefault();
    setFormError('');
    setError('');
    setNotice('');
    const built = buildTiers();
    if (!built.tiers) {
      setFormError(t(built.errorKey ?? 'models.pricing.error.invalidUsd'));
      return;
    }
    if (!editingVersion && formLayer === 'STICKY_ENTERPRISE_OVERRIDE' && formMemo.trim() === '') {
      setFormError(t('models.pricing.error.memoRequired'));
      return;
    }
    setBusy(true);
    try {
      if (editingVersion) {
        const {error: apiError, data} = await api.PATCH('/admin/v1/rate-cards/{rateCardId}', {
          params: {
            path: {rateCardId: editingVersion.id},
            header: {'If-Match': `"v${editingVersion.version}"`},
          },
          body: {
            tiers: built.tiers,
            zero_cost_posture: formPosture as RateCardVersion['zero_cost_posture'],
            contract_ref_memo: formMemo.trim() === '' ? undefined : formMemo.trim(),
            effective_from_ms: formEffectiveFromMs.trim() === '' ? undefined : Number(formEffectiveFromMs),
          },
        });
        if (apiError) throw apiError;
        if (!data) throw new Error('empty response');
        setNotice(t('models.pricing.notice.superseded', {version: data.version}));
      } else {
        const {error: apiError, data} = await api.POST('/admin/v1/rate-cards', {
          body: {
            deployment_id: formDeploymentId || undefined,
            precedence_layer: formLayer as 'STICKY_ENTERPRISE_OVERRIDE' | 'LIVE_PROVIDER_DISCOVERY' | 'CUSTOM_ADMIN_BASELINE',
            zero_cost_posture: formPosture as RateCardVersion['zero_cost_posture'],
            contract_ref_memo: formMemo.trim() === '' ? undefined : formMemo.trim(),
            effective_from_ms: formEffectiveFromMs.trim() === '' ? undefined : Number(formEffectiveFromMs),
            tiers: built.tiers,
          },
        });
        if (apiError) throw apiError;
        if (!data) throw new Error('empty response');
        setNotice(t('models.pricing.notice.created', {version: data.version}));
      }
      resetForm();
      await loadAll();
    } catch (cause) {
      setFormError(localizeError(cause));
    } finally {
      setBusy(false);
    }
  }

  async function handleImportPack(event: FormEvent) {
    event.preventDefault();
    setPackError('');
    setImportSummary(null);
    setNotice('');
    let parsed: unknown;
    try {
      parsed = JSON.parse(packJson);
    } catch {
      setPackError(t('models.pricing.error.jsonParse'));
      return;
    }
    setBusy(true);
    try {
      const {error: apiError, data} = await api.POST('/admin/v1/model-packs', {
        params: {query: {source_kind: packSourceKind as 'SIGNED_COURIER_IMPORT'}},
        // The signed envelope is passed through verbatim; server-side
        // JCS + Ed25519 verification is authoritative.
        body: parsed as never,
      });
      if (apiError) throw apiError;
      if (!data) throw new Error('empty response');
      setImportSummary(data);
      setPackJson('');
      setNotice(
        t('models.pricing.notice.packImported', {
          version: data.pack.pack_version,
          activated: data.activated_models.length,
          quarantined: data.quarantined_ids.length,
          unresolved: data.unresolved_models.length,
        }),
      );
      await loadAll();
    } catch (cause) {
      setPackError(localizeError(cause));
    } finally {
      setBusy(false);
    }
  }

  async function handleConfirm() {
    if (!confirmTarget) return;
    setBusy(true);
    setError('');
    try {
      if (confirmTarget.kind === 'end') {
        const version = confirmTarget.version;
        const {error: apiError} = await api.DELETE('/admin/v1/rate-cards/{rateCardId}', {
          params: {
            path: {rateCardId: version.id},
            header: {'If-Match': `"v${version.version}"`},
          },
        });
        if (apiError) throw apiError;
        setNotice(t('models.pricing.notice.ended'));
      } else {
        const quarantine = confirmTarget.quarantine;
        const {error: apiError, data} = await api.POST('/admin/v1/price-quarantines/{quarantineId}/decide', {
          params: {
            path: {quarantineId: quarantine.id},
            header: {'If-Match': `"v${quarantine.version}"`},
          },
          body: {decision: confirmTarget.kind},
        });
        if (apiError) throw apiError;
        if (data) {
          setNotice(
            t(
              confirmTarget.kind === 'approve'
                ? 'models.pricing.notice.quarantineApproved'
                : 'models.pricing.notice.quarantineRejected',
            ),
          );
        }
      }
      setConfirmTarget(null);
      await loadAll();
    } catch (cause) {
      setError(localizeError(cause));
      setConfirmTarget(null);
    } finally {
      setBusy(false);
    }
  }

  const layerLabel = (layer: string) => t(`models.pricing.layer.${layer}`);
  const postureLabel = (posture: string) => t(`models.pricing.posture.${posture}`);
  const quarantineStateLabel = (state: string) => t(`models.pricing.state.${state}`);

  const tierRateCell = (tier: RateCardTier) => {
    const per1M = usdPer1MFromPico(tier.rate_pico_str, tier.unit_denominator);
    return (
      <div className="tp-stack-sm">
        <PicoAmountDisplay value={tier.rate_pico_str} />
        {per1M !== null ? <span className="tp-muted">{`$${per1M} ${t('models.pricing.per1M')}`}</span> : null}
      </div>
    );
  };

  return (
    <div className="tp-stack">
      <div className="tp-page-head-text">
        <h2>{t('models.pricing.title')}</h2>
        <p className="tp-page-subtitle">{t('models.pricing.subtitle')}</p>
      </div>
      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}
      {highlightQuarantineId ? (
        <Banner tone="warn">{t('models.pricing.quarantine.deepLink', {id: highlightQuarantineId})}</Banner>
      ) : null}

      <section className="tp-section">
        <SectionHeader title={t('models.pricing.rateCards.title')} count={rateCards.length} />
        <div className="tp-toolbar">
          <div className="tp-toolbar-field">
            <SelectField
              label={t('models.pricing.field.deployment')}
              size="sm"
              value={deploymentFilter}
              onChange={setDeploymentFilter}
              options={[
                {value: '', label: t('models.pricing.field.allDeployments')},
                ...deployments.map(dep => ({value: dep.id, label: deploymentLabel(dep)})),
              ]}
            />
          </div>
        </div>
        <StackedResponsiveTable
          ariaLabel={t('models.pricing.rateCards.title')}
          loading={loading}
          rows={rateCards}
          rowKey={row => row.id}
          emptyTitle={t('models.pricing.rateCards.empty')}
          columns={[
            {
              id: 'model',
              header: t('models.pricing.field.logicalModel'),
              primary: true,
              width: '20%',
              render: row => (
                <div className="tp-stack-sm">
                  <span className="mono" style={{fontWeight: 600}}>{row.canonical_model_id}</span>
                  {row.deployment_id ? <span className="mono tp-muted">{row.deployment_id}</span> : null}
                </div>
              ),
            },
            {
              id: 'layer',
              header: t('models.pricing.col.layer'),
              width: '18%',
              render: row => (
                <div className="tp-stack-sm">
                  <span>{layerLabel(row.precedence_layer)}</span>
                  <span className="tp-muted">{t('models.pricing.col.version', {version: row.version})}</span>
                  {row.zero_cost_posture && row.zero_cost_posture !== 'NONE' ? (
                    <span className="tp-muted">{postureLabel(row.zero_cost_posture)}</span>
                  ) : null}
                </div>
              ),
            },
            {
              id: 'effective',
              header: t('models.pricing.col.effective'),
              width: '16%',
              render: row => (
                <div className="tp-stack-sm">
                  <span className="mono">{row.effective_from}</span>
                  <span className="tp-muted">{row.effective_until ?? t('models.pricing.col.current')}</span>
                </div>
              ),
            },
            {
              id: 'rates',
              header: t('models.pricing.col.rates'),
              width: '30%',
              render: row => (
                <div className="tp-stack-sm">
                  {row.tiers.slice(0, 3).map(tier => (
                    <div key={`${tier.dimension}-${tier.modality_tier}-${tier.context_bracket_min_tokens ?? 0}`} className="tp-stack-sm">
                      <span className="mono tp-muted">{`${tier.dimension} · ${tier.modality_tier}`}</span>
                      {tierRateCell(tier)}
                    </div>
                  ))}
                  {row.tiers.length > 3 ? (
                    <span className="tp-muted">{t('models.pricing.col.moreTiers', {count: row.tiers.length - 3})}</span>
                  ) : null}
                </div>
              ),
            },
            {
              id: 'actions',
              header: t('common.actions'),
              width: '16%',
              render: row =>
                canManage && row.effective_until == null && row.precedence_layer !== 'SIGNED_MODEL_PACK' ? (
                  <RowActionsMenu
                    label={t('common.actionsFor', {name: row.canonical_model_id})}
                    disabled={busy}
                    items={[
                      {id: 'edit', label: t('models.pricing.action.editTiers'), onClick: () => startEdit(row)},
                      {type: 'divider' as const},
                      {
                        id: 'end',
                        label: t('models.pricing.action.endOverride'),
                        variant: 'destructive' as const,
                        onClick: () => setConfirmTarget({kind: 'end', version: row}),
                      },
                    ]}
                  />
                ) : null,
            },
          ]}
        />
      </section>

      <PermissionBoundary hasPermission={canManage}>
        <section className="tp-section">
          <SectionHeader title={editingVersion ? t('models.pricing.rateCards.editTitle') : t('models.pricing.rateCards.createTitle')} />
          <form className="tp-stack" onSubmit={handleSubmitOverride}>
            {formError ? <Banner tone="danger">{formError}</Banner> : null}
            <div className="tp-grid-2">
              <SelectField
                label={t('models.pricing.field.deployment')}
                value={formDeploymentId}
                onChange={setFormDeploymentId}
                disabled={editingVersion !== null}
                options={[
                  {value: '', label: t('models.pricing.field.noDeployment')},
                  ...deployments.map(dep => ({value: dep.id, label: deploymentLabel(dep)})),
                ]}
              />
              <SelectField
                label={t('models.pricing.field.precedence')}
                value={formLayer}
                onChange={setFormLayer}
                disabled={editingVersion !== null}
                options={CREATE_LAYERS.map(layer => ({value: layer, label: layerLabel(layer)}))}
              />
            </div>
            <div className="tp-grid-2">
              <SelectField
                label={t('models.pricing.field.posture')}
                value={formPosture}
                onChange={setFormPosture}
                options={POSTURES.map(posture => ({value: posture, label: postureLabel(posture)}))}
              />
              <TextField
                label={t('models.pricing.field.memo')}
                hint={t('models.pricing.field.memoHint')}
                value={formMemo}
                onChange={event => setFormMemo(event.target.value)}
              />
            </div>
            <TextField
              label={t('models.pricing.field.effectiveFromMs')}
              hint={t('models.pricing.field.effectiveFromHint')}
              inputMode="numeric"
              value={formEffectiveFromMs}
              onChange={event => setFormEffectiveFromMs(event.target.value)}
            />
            {tierRows.map((row, index) => (
              <div key={index} className="tp-grid-2">
                <SelectField
                  label={t('models.pricing.tier.dimension')}
                  value={row.dimension}
                  onChange={value => setTierRows(rows => rows.map((r, i) => (i === index ? {...r, dimension: value} : r)))}
                  options={UNIT_KINDS.map(unit => ({value: unit, label: t(`models.pricing.unitKind.${unit}`)}))}
                />
                <SelectField
                  label={t('models.pricing.tier.serviceTier')}
                  value={row.modality_tier}
                  onChange={value => setTierRows(rows => rows.map((r, i) => (i === index ? {...r, modality_tier: value} : r)))}
                  options={SERVICE_TIERS.map(tier => ({value: tier, label: t(`models.pricing.serviceTier.${tier}`)}))}
                />
                <TextField
                  label={t('models.pricing.tier.usdPer1M')}
                  hint={t('models.pricing.tier.usdPer1MHint')}
                  inputMode="decimal"
                  required
                  value={row.usdPer1M}
                  onChange={event => setTierRows(rows => rows.map((r, i) => (i === index ? {...r, usdPer1M: event.target.value} : r)))}
                />
                <SelectField
                  label={t('models.pricing.tier.denominator')}
                  value={row.denominator}
                  onChange={value => setTierRows(rows => rows.map((r, i) => (i === index ? {...r, denominator: value} : r)))}
                  options={DENOMINATORS.map(denom => ({
                    value: String(denom),
                    label: t(`models.pricing.denominator.${denom}`),
                  }))}
                />
                <TextField
                  label={t('models.pricing.tier.minContext')}
                  inputMode="numeric"
                  value={row.minContext}
                  onChange={event => setTierRows(rows => rows.map((r, i) => (i === index ? {...r, minContext: event.target.value} : r)))}
                />
                <TextField
                  label={t('models.pricing.tier.maxContext')}
                  hint={t('models.pricing.tier.maxContextHint')}
                  inputMode="numeric"
                  value={row.maxContext}
                  onChange={event => setTierRows(rows => rows.map((r, i) => (i === index ? {...r, maxContext: event.target.value} : r)))}
                />
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={tierRows.length <= 1}
                  onClick={() => setTierRows(rows => rows.filter((_, i) => i !== index))}
                >
                  <span>{t('models.pricing.tier.remove')}</span>
                </Button>
              </div>
            ))}
            <div className="tp-toolbar">
              <Button variant="secondary" size="sm" onClick={() => setTierRows(rows => [...rows, emptyTierRow()])}>
                <span>{t('models.pricing.tier.add')}</span>
              </Button>
              {editingVersion ? (
                <Button variant="secondary" size="sm" onClick={resetForm}>
                  <span>{t('common.cancel')}</span>
                </Button>
              ) : null}
              <Button type="submit" variant="primary" size="sm" loading={busy}>
                <span>
                  {editingVersion ? t('models.pricing.action.editTiers') : t('models.pricing.action.createOverride')}
                </span>
              </Button>
            </div>
          </form>
        </section>
      </PermissionBoundary>

      <section className="tp-section">
        <SectionHeader title={t('models.pricing.packs.title')} count={packs.length} />
        <StackedResponsiveTable
          ariaLabel={t('models.pricing.packs.title')}
          loading={loading}
          rows={packs}
          rowKey={row => row.id}
          emptyTitle={t('models.pricing.packs.empty')}
          columns={[
            {
              id: 'version',
              header: t('models.pricing.col.packVersion'),
              primary: true,
              width: '18%',
              render: row => <span className="mono" style={{fontWeight: 600}}>{row.pack_version}</span>,
            },
            {
              id: 'source',
              header: t('models.pricing.col.sourceKind'),
              width: '20%',
              render: row => <span>{t(`models.pricing.source.${row.source_kind}`)}</span>,
            },
            {
              id: 'key',
              header: t('models.pricing.col.keyId'),
              width: '18%',
              render: row => <span className="mono">{row.ed25519_key_id}</span>,
            },
            {
              id: 'models',
              header: t('models.pricing.col.models'),
              width: '12%',
              render: row => <span className="mono">{row.model_count}</span>,
            },
            {
              id: 'imported',
              header: t('models.pricing.col.importedAt'),
              width: '20%',
              render: row => <span className="mono">{row.imported_at}</span>,
            },
            {
              id: 'sha',
              header: t('models.pricing.col.manifestSha'),
              width: '12%',
              render: row => <span className="mono tp-muted">{row.manifest_sha256.slice(0, 12)}</span>,
            },
          ]}
        />
        <PermissionBoundary hasPermission={canManage}>
          <form className="tp-stack" onSubmit={handleImportPack}>
            {packError ? <Banner tone="danger">{packError}</Banner> : null}
            {importSummary ? (
              <Banner tone="ok">
                {t('models.pricing.packs.summary', {
                  activated: importSummary.activated_models.length,
                  quarantined: importSummary.quarantined_ids.length,
                  unresolved: importSummary.unresolved_models.length,
                  drift: importSummary.drift_deployments,
                })}
              </Banner>
            ) : null}
            <SelectField
              label={t('models.pricing.packs.sourceKind')}
              value={packSourceKind}
              onChange={setPackSourceKind}
              options={SOURCE_KINDS.map(kind => ({value: kind, label: t(`models.pricing.source.${kind}`)}))}
            />
            <TextAreaField
              label={t('models.pricing.packs.jsonLabel')}
              hint={t('models.pricing.packs.jsonHint')}
              required
              rows={8}
              value={packJson}
              onChange={event => setPackJson(event.target.value)}
            />
            <div className="tp-toolbar">
              <Button type="submit" variant="primary" size="sm" loading={busy}>
                <span>{t('models.pricing.action.importPack')}</span>
              </Button>
            </div>
          </form>
        </PermissionBoundary>
      </section>

      <section className="tp-section">
        <SectionHeader title={t('models.pricing.quarantine.title')} count={quarantines.length} />
        <p className="tp-muted">{t('models.pricing.quarantine.pendingNote')}</p>
        <StackedResponsiveTable
          ariaLabel={t('models.pricing.quarantine.title')}
          loading={loading}
          rows={quarantines}
          rowKey={row => row.id}
          emptyTitle={t('models.pricing.quarantine.empty')}
          columns={[
            {
              id: 'model',
              header: t('models.pricing.field.logicalModel'),
              primary: true,
              width: '20%',
              render: row => (
                <div className="tp-stack-sm">
                  <span className="mono" style={{fontWeight: 600}}>{row.canonical_model_id}</span>
                  {row.id === highlightQuarantineId ? <StatusPill tone={stateTone('WARNING')} label={formatOperationalState('WARNING')} /> : null}
                </div>
              ),
            },
            {
              id: 'swing',
              header: t('models.pricing.col.swing'),
              width: '18%',
              render: row => (
                <div className="tp-stack-sm">
                  <span className="mono">{t('models.pricing.col.swingBps', {bps: row.swing_bps})}</span>
                  <span className="tp-muted">{row.reason}</span>
                </div>
              ),
            },
            {
              id: 'previous',
              header: t('models.pricing.col.previous'),
              width: '20%',
              render: row => <PicoAmountDisplay value={row.previous_rate_pico_str} />,
            },
            {
              id: 'candidate',
              header: t('models.pricing.col.candidate'),
              width: '20%',
              render: row => <PicoAmountDisplay value={row.candidate_rate_pico_str} />,
            },
            {
              id: 'state',
              header: t('models.pricing.col.state'),
              width: '10%',
              render: row => <StatusPill tone={stateTone(row.state)} label={quarantineStateLabel(row.state)} />,
            },
            {
              id: 'actions',
              header: t('common.actions'),
              width: '12%',
              render: row =>
                canManage ? (
                  <RowActionsMenu
                    label={t('common.actionsFor', {name: row.canonical_model_id})}
                    disabled={busy}
                    items={[
                      {
                        id: 'approve',
                        label: t('models.pricing.action.approve'),
                        onClick: () => setConfirmTarget({kind: 'approve', quarantine: row}),
                      },
                      {type: 'divider' as const},
                      {
                        id: 'reject',
                        label: t('models.pricing.action.reject'),
                        variant: 'destructive' as const,
                        onClick: () => setConfirmTarget({kind: 'reject', quarantine: row}),
                      },
                    ]}
                  />
                ) : null,
            },
          ]}
        />
      </section>

      <ConfirmDialog
        open={confirmTarget !== null}
        onClose={() => setConfirmTarget(null)}
        title={t(
          confirmTarget?.kind === 'approve'
            ? 'models.pricing.confirm.approveTitle'
            : confirmTarget?.kind === 'reject'
              ? 'models.pricing.confirm.rejectTitle'
              : 'models.pricing.confirm.endTitle',
        )}
        description={t(
          confirmTarget?.kind === 'approve'
            ? 'models.pricing.confirm.approveDesc'
            : confirmTarget?.kind === 'reject'
              ? 'models.pricing.confirm.rejectDesc'
              : 'models.pricing.confirm.endDesc',
          {
            model:
              confirmTarget?.kind === 'end'
                ? confirmTarget.version.canonical_model_id
                : (confirmTarget?.quarantine.canonical_model_id ?? ''),
          },
        )}
        confirmLabel={t(
          confirmTarget?.kind === 'approve'
            ? 'models.pricing.action.approve'
            : confirmTarget?.kind === 'reject'
              ? 'models.pricing.action.reject'
              : 'models.pricing.action.endOverride',
        )}
        busy={busy}
        onConfirm={() => void handleConfirm()}
      />
    </div>
  );
}

