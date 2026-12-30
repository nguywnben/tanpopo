import {useMemo, useState, type FormEvent} from 'react';
import {api} from '../../api/client';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {PermissionBoundary} from '../../ui/patterns/boundaries';
import {StackedResponsiveTable, WhatIfDiffViewer} from '../../ui/patterns/data';
import {AlertDialog, Combobox, Dialog, StatusLabel, Stepper} from '../../ui/primitives/canonical';
import {Banner, Button, CheckboxField, SelectField, TextField} from '../../ui/primitives';
import {Drawer} from '../../ui/primitives/Overlays';
import {LifecycleConflictDialog} from '../../shell/LifecycleConflictDialog';

// TP-IMP-0064 (DOM-03 Part 2) console surfaces: BlindBroker account
// discovery + atomic bulk onboarding (FEAT-019), complete LC-02
// logical-model lifecycle editing (FEAT-021 / PG-004), the
// capability-verified migration advisor (FEAT-022 / INN-02), and the
// weights-license gate notice + legal waivers (FEAT-023).

type LogicalModel = components['schemas']['LogicalModel'];
type Deployment = components['schemas']['ModelDeployment'];
type Connection = components['schemas']['ProviderConnection'];
type DiscoveredModel = components['schemas']['DiscoveredModel'];
type MigrationAdvice = components['schemas']['MigrationAdvice'];
type Route = components['schemas']['RouteResource'];

export const capabilityFlagNames = [
  'streaming',
  'tool_calling',
  'parallel_tool_calls',
  'strict_json_schema',
  'json_object',
  'vision',
  'audio_input',
  'document_input',
  'reasoning',
  'prompt_caching',
  'embeddings',
  'rerank',
] as const;

export type ModelLifecycleAction = 'deprecate' | 'drain' | 'disable' | 'enable' | 'retire' | 'delete';

const licenseClasses = [
  'PROPRIETARY_COMMERCIAL',
  'OPEN_PERMISSIVE',
  'OPEN_RESTRICTED_JURISDICTION',
  'NON_COMMERCIAL_RESEARCH',
] as const;

const assuranceTiers = ['DECLARED', 'TESTED', 'VERIFIED'] as const;

function errorCodeOf(error: unknown): string {
  const candidate = (error as {error?: {code?: string}} | undefined)?.error?.code;
  return typeof candidate === 'string' ? candidate : '';
}

type DependentsPayload = {
  dependent_deployment_ids?: string[];
  dependent_route_ids?: string[];
  dependent_route_slugs?: string[];
};

function dependentsOf(error: unknown): DependentsPayload | null {
  const current = (error as {error?: {current_resource?: unknown}} | undefined)?.error?.current_resource;
  if (current && typeof current === 'object') {
    return current as DependentsPayload;
  }
  return null;
}

function errorMessageOf(error: unknown, fallback: string): string {
  const message = (error as {error?: {message?: string}} | undefined)?.error?.message;
  return typeof message === 'string' && message !== '' ? message : fallback;
}

/** Verdict chips for one discovered row (FEAT-019 / AC-019-02/03). */
export function discoveryRowBlocked(row: DiscoveredModel): boolean {
  return row.residency_blocked || !row.license_allowed || !row.entitled;
}

export function lifecycleActionsForState(state: string | undefined): ModelLifecycleAction[] {
  switch (state) {
    case 'ACTIVE':
    case 'DISCOVERED':
      return ['deprecate', 'drain', 'disable'];
    case 'DEPRECATED':
      return ['drain', 'disable'];
    case 'DRAINING':
      return ['disable'];
    case 'DISABLED':
      return ['enable', 'retire'];
    case 'RETIRED':
      return ['delete'];
    default:
      return [];
  }
}

export function migrationDiffText(label: string, lines: string[]): string {
  return [`${label}:`, ...lines.map(line => `  ${line}`)].join('\n');
}

export function buildMigrationDiff(
  current: LogicalModel,
  candidate: LogicalModel,
  advice: MigrationAdvice,
): {before: string; after: string} {
  const capList = (m: LogicalModel) =>
    capabilityFlagNames.filter(cap => m.capabilities[cap]).join(', ') || 'none';
  const before = migrationDiffText(current.slug, [
    `context_window: ${current.context_window}`,
    `capabilities: ${capList(current)}`,
    `trace_count_30d: ${advice.trace_count_30d}`,
    `cost_30d_micros: ${advice.current_cost_micros_30d}`,
    `horizon: ${advice.horizon || 'none'}`,
  ]);
  const after = migrationDiffText(candidate.slug, [
    `context_window: ${candidate.context_window}`,
    `capabilities: ${capList(candidate)}`,
    `capability_parity_pct: ${advice.capability_parity_pct}`,
    `candidate_cost_30d_micros: ${advice.candidate_cost_micros_30d ?? 'n/a'}`,
    `cost_delta_30d_micros: ${advice.cost_delta_micros_30d ?? 'n/a'}`,
    `flags: ${advice.flags.join(', ') || 'none'}`,
  ]);
  return {before, after};
}

/** Weights-license gate notice listing restricted catalog models. */
export function LicenseGateNotice({models}: {models: LogicalModel[]}) {
  const {t} = useI18n();
  const restricted = models.filter(
    m => (m.license_class && m.license_class !== 'PROPRIETARY_COMMERCIAL') || (m.restricted_jurisdictions?.length ?? 0) > 0,
  );
  if (restricted.length === 0) return null;
  return (
    <Banner tone="warn" title={t('models.license.gateTitle')}>
      {restricted.map(m => (
        <span key={m.id} className="mono">
          {m.slug} ({m.license_class || 'PROPRIETARY_COMMERCIAL'}
          {(m.restricted_jurisdictions?.length ?? 0) > 0 ? ` · ${(m.restricted_jurisdictions ?? []).join(', ')}` : ''})
        </span>
      ))}
      <span>{t('models.license.gateHint')}</span>
    </Banner>
  );
}

/**
 * BlindBroker discovery + bulk onboarding wizard (FEAT-019):
 * connection -> discover (broker probe persists entitlements) ->
 * per-row verdicts (entitled / confidence / residency / license) ->
 * atomic bulk onboard with blast list.
 */
export function DiscoveryOnboardDrawer({
  open,
  onClose,
  connections,
  models,
  environmentId,
  canManage,
  onDone,
}: {
  open: boolean;
  onClose: () => void;
  connections: Connection[];
  models: LogicalModel[];
  environmentId: string;
  canManage: boolean;
  onDone: () => void;
}) {
  const {t} = useI18n();
  const [step, setStep] = useState(0);
  const [connectionId, setConnectionId] = useState('');
  const [rows, setRows] = useState<DiscoveredModel[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState('');
  const [confirmOpen, setConfirmOpen] = useState(false);

  const discoveredNames = useMemo(() => new Set(rows.map(r => r.upstream_model_name)), [rows]);
  const referenceOnly = useMemo(
    () => models.filter(m => !discoveredNames.has(m.slug)),
    [models, discoveredNames],
  );
  const selectedRows = useMemo(
    () => rows.filter(r => selected.has(r.upstream_model_name) && !discoveryRowBlocked(r)),
    [rows, selected],
  );

  function reset() {
    setStep(0);
    setRows([]);
    setSelected(new Set());
    setFormError('');
  }

  async function runDiscovery() {
    setBusy(true);
    setFormError('');
    try {
      const {error, data} = await api.POST('/admin/v1/connections/{connectionId}/discover-models', {
        params: {path: {connectionId}},
      });
      if (error) throw error;
      const discovered = data?.data ?? [];
      setRows(discovered);
      setSelected(new Set(discovered.filter(r => !discoveryRowBlocked(r)).map(r => r.upstream_model_name)));
      setStep(1);
    } catch (cause) {
      setFormError(errorMessageOf(cause, t('models.discover.failed')));
    } finally {
      setBusy(false);
    }
  }

  async function confirmOnboard() {
    setBusy(true);
    setFormError('');
    try {
      const {error} = await api.POST('/admin/v1/deployments/bulk-onboard', {
        body: {
          connection_id: connectionId,
          env_id: environmentId || undefined,
          items: selectedRows.map(r => ({
            deployment_id: r.deployment_id,
            upstream_model_name: r.upstream_model_name,
            confirm_rate: r.match_confidence_pct < 100,
          })),
        },
      });
      if (error) throw error;
      setConfirmOpen(false);
      reset();
      onClose();
      onDone();
    } catch (cause) {
      setConfirmOpen(false);
      setFormError(errorMessageOf(cause, t('models.discover.onboardFailed')));
    } finally {
      setBusy(false);
    }
  }

  const steps = [
    {id: 'connection', label: t('models.discover.stepConnection'), status: step === 0 ? ('current' as const) : ('complete' as const)},
    {id: 'discover', label: t('models.discover.stepDiscover'), status: step === 1 ? ('current' as const) : step > 1 ? ('complete' as const) : ('upcoming' as const)},
    {id: 'onboard', label: t('models.discover.stepOnboard'), status: step === 2 ? ('current' as const) : ('upcoming' as const)},
  ];

  return (
    <>
      <Drawer
        open={open}
        onClose={() => {
          reset();
          onClose();
        }}
        title={t('models.discover.title')}
        subtitle={t('models.discover.subtitle')}
        footer={
          <>
            <Button
              variant="secondary"
              onClick={() => {
                reset();
                onClose();
              }}
            >
              {t('common.cancel')}
            </Button>
            {step === 0 ? (
              <Button variant="primary" loading={busy} disabled={!connectionId} onClick={() => void runDiscovery()}>
                {t('models.discover.run')}
              </Button>
            ) : step === 1 ? (
              <Button variant="primary" disabled={selectedRows.length === 0} onClick={() => setStep(2)}>
                {t('models.discover.review', {count: selectedRows.length})}
              </Button>
            ) : (
              <Button variant="primary" loading={busy} disabled={selectedRows.length === 0} onClick={() => setConfirmOpen(true)}>
                {t('models.discover.onboard', {count: selectedRows.length})}
              </Button>
            )}
          </>
        }
      >
        <div className="tp-stack">
          {formError ? <Banner tone="danger">{formError}</Banner> : null}
          <Stepper steps={steps} ariaLabel={t('models.discover.title')} />
          {step === 0 ? (
            <PermissionBoundary hasPermission={canManage} restrictedLabel={t('models.discover.manageOnly')}>
              <SelectField
                label={t('models.providerConnection')}
                value={connectionId}
                placeholder={t('models.selectConnection')}
                onChange={setConnectionId}
                options={connections.map(c => ({value: c.id, label: `${c.name} (${c.data_region} · ${c.billing_mode})`}))}
              />
              <p className="tp-muted">{t('models.discover.hint')}</p>
            </PermissionBoundary>
          ) : null}
          {step >= 1 ? (
            <StackedResponsiveTable
              ariaLabel={t('models.discover.resultsAria')}
              rows={rows}
              rowKey={row => row.deployment_id}
              columns={[
                {id: 'upstream', header: t('models.col.upstreamModel'), primary: true, render: row => <span className="mono">{row.upstream_model_name}</span>},
                {id: 'entitled', header: t('models.discover.colEntitled'), render: row => <StatusLabel label={row.entitled ? t('models.discover.entitledYes') : t('models.discover.entitledNo')} tone={row.entitled ? 'success' : 'warning'} />},
                {id: 'confidence', header: t('models.discover.colConfidence'), render: row => `${row.match_confidence_pct}%`},
                {
                  id: 'verdict',
                  header: t('models.discover.colVerdict'),
                  render: row => {
                    if (row.residency_blocked) return <StatusLabel label={t('models.discover.residencyBlocked')} tone="danger" />;
                    if (!row.license_allowed) return <StatusLabel label={t('models.discover.licenseDenied')} tone="danger" />;
                    return <StatusLabel label={t('models.discover.ready')} tone="success" />;
                  },
                },
                {
                  id: 'select',
                  header: t('common.select'),
                  render: row => (
                    <CheckboxField
                      label={row.upstream_model_name}
                      checked={selected.has(row.upstream_model_name)}
                      disabled={discoveryRowBlocked(row)}
                      onChange={checked =>
                        setSelected(curr => {
                          const next = new Set(curr);
                          if (checked) next.add(row.upstream_model_name);
                          else next.delete(row.upstream_model_name);
                          return next;
                        })
                      }
                    />
                  ),
                },
              ]}
              emptyTitle={t('models.discover.emptyTitle')}
              emptyDescription={t('models.discover.emptyDesc')}
            />
          ) : null}
          {step >= 1 && referenceOnly.length > 0 ? (
            <Banner tone="info" title={t('models.discover.referenceTitle')}>
              {referenceOnly.map(m => (
                <span key={m.id} className="mono">
                  {m.slug} — {t('models.discover.notEntitled')}
                </span>
              ))}
            </Banner>
          ) : null}
          {step === 2 ? (
            <div className="tp-stack-sm">
              <p className="tp-muted">{t('models.discover.blastHint', {count: selectedRows.length})}</p>
              {selectedRows.map(r => (
                <span key={r.deployment_id} className="mono">
                  {r.upstream_model_name}
                  {r.match_confidence_pct < 100 ? ` (${t('models.discover.confirmRateNote')})` : ''}
                </span>
              ))}
            </div>
          ) : null}
        </div>
      </Drawer>
      <AlertDialog
        open={confirmOpen}
        onCancel={() => setConfirmOpen(false)}
        onConfirm={() => void confirmOnboard()}
        title={t('models.discover.confirmTitle')}
        description={t('models.discover.confirmDesc', {count: selectedRows.length})}
        confirmLabel={t('models.discover.confirmLabel')}
        tone="warning"
      />
    </>
  );
}

/**
 * In-place LogicalModel edit (FEAT-021 / AC-021-01): display name,
 * context/output limits, per-capability assurance tiers, and the
 * weights-license metadata. Identity is preserved under If-Match.
 */
export function ModelEditDrawer({
  model,
  onClose,
  onSaved,
}: {
  model: LogicalModel | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const {t} = useI18n();
  const [displayName, setDisplayName] = useState('');
  const [contextWindow, setContextWindow] = useState('');
  const [maxOutput, setMaxOutput] = useState('');
  const [tiers, setTiers] = useState<Record<string, string>>({});
  const [spdx, setSpdx] = useState('');
  const [licenseClass, setLicenseClass] = useState<string>('PROPRIETARY_COMMERCIAL');
  const [jurisdictions, setJurisdictions] = useState('');
  const [distillationBlocked, setDistillationBlocked] = useState(false);
  const [replacement, setReplacement] = useState('');
  const [waiverRef, setWaiverRef] = useState('');
  const [waiverExpiry, setWaiverExpiry] = useState('');
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState('');
  const [seededFor, setSeededFor] = useState('');

  if (model && seededFor !== model.id) {
    setSeededFor(model.id);
    setDisplayName(model.display_name);
    setContextWindow(String(model.context_window));
    setMaxOutput(String(model.max_output_tokens));
    const initialTiers: Record<string, string> = {};
    for (const cap of capabilityFlagNames) {
      if (model.capabilities[cap]) {
        initialTiers[cap] = model.assurance_tier || 'DECLARED';
      }
    }
    setTiers(initialTiers);
    setSpdx(model.spdx_license_id ?? '');
    setLicenseClass(model.license_class || 'PROPRIETARY_COMMERCIAL');
    setJurisdictions((model.restricted_jurisdictions ?? []).join(', '));
    setDistillationBlocked(model.output_distillation_prohibited ?? false);
    setReplacement(model.replacement_model_slug ?? '');
    setFormError('');
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!model) return;
    setBusy(true);
    setFormError('');
    try {
      const {error, data} = await api.PATCH('/admin/v1/models/{modelId}', {
        params: {path: {modelId: model.id}, header: {'If-Match': `"v${model.version ?? 1}"`}},
        body: {
          display_name: displayName.trim() || undefined,
          context_window: Number(contextWindow) || undefined,
          max_output_tokens: Number(maxOutput) || undefined,
          capability_tiers: Object.fromEntries(
            Object.entries(tiers).filter(([, v]) => v !== ''),
          ) as Record<string, 'DECLARED' | 'TESTED' | 'VERIFIED'>,
          spdx_license_id: spdx.trim() === '' ? null : spdx.trim(),
          license_class: licenseClass as (typeof licenseClasses)[number],
          restricted_jurisdictions: jurisdictions
            .split(',')
            .map(s => s.trim())
            .filter(s => s !== ''),
          output_distillation_prohibited: distillationBlocked,
          replacement_model_slug: replacement.trim() === '' ? null : replacement.trim(),
        },
      });
      if (error) throw error;
      void data;
      onSaved();
    } catch (cause) {
      setFormError(errorMessageOf(cause, t('models.edit.failed')));
    } finally {
      setBusy(false);
    }
  }

  async function grantWaiver() {
    if (!model || !waiverRef.trim() || !waiverExpiry) return;
    setBusy(true);
    setFormError('');
    try {
      const {error} = await api.POST('/admin/v1/models/{modelId}/license-waivers', {
        params: {path: {modelId: model.id}},
        body: {
          license_waiver_ref: waiverRef.trim(),
          expires_at_ms: new Date(waiverExpiry).getTime(),
        },
      });
      if (error) throw error;
      setWaiverRef('');
      setWaiverExpiry('');
      onSaved();
    } catch (cause) {
      const code = errorCodeOf(cause);
      if (code === 'permission_denied') {
        setFormError(t('models.license.waiverForbidden'));
      } else if (code === 'invalid_license_waiver') {
        setFormError(t('models.license.waiverInvalid'));
      } else {
        setFormError(errorMessageOf(cause, t('models.license.waiverFailed')));
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer
      open={model !== null}
      onClose={onClose}
      title={t('models.edit.title')}
      subtitle={model ? model.slug : ''}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>{t('common.cancel')}</Button>
          <Button type="submit" form="tp-edit-model-form" variant="primary" loading={busy}>
            {t('models.edit.save')}
          </Button>
        </>
      }
    >
      <form id="tp-edit-model-form" className="tp-stack" onSubmit={event => void submit(event)}>
        {formError ? <Banner tone="danger">{formError}</Banner> : null}
        <TextField label={t('models.displayName')} value={displayName} onChange={event => setDisplayName(event.target.value)} />
        <div className="tp-grid-2">
          <TextField label={t('models.contextTokens')} inputMode="numeric" value={contextWindow} onChange={event => setContextWindow(event.target.value)} />
          <TextField label={t('models.maxOutputTokens')} inputMode="numeric" value={maxOutput} onChange={event => setMaxOutput(event.target.value)} />
        </div>
        {capabilityFlagNames.map(cap => (
          <SelectField
            key={cap}
            label={cap.replaceAll('_', ' ')}
            size="sm"
            value={tiers[cap] ?? ''}
            placeholder={t('models.edit.capabilityAbsent')}
            onChange={value => setTiers(curr => ({...curr, [cap]: value}))}
            options={[
              {value: '', label: t('models.edit.capabilityAbsent')},
              ...assuranceTiers.map(tier => ({value: tier, label: tier})),
            ]}
          />
        ))}
        <TextField label={t('models.license.spdx')} value={spdx} onChange={event => setSpdx(event.target.value)} />
        <SelectField
          label={t('models.license.class')}
          value={licenseClass}
          onChange={setLicenseClass}
          options={licenseClasses.map(c => ({value: c, label: c.replaceAll('_', ' ')}))}
        />
        <TextField label={t('models.license.jurisdictions')} value={jurisdictions} onChange={event => setJurisdictions(event.target.value)} />
        <CheckboxField
          label={t('models.license.distillationBlocked')}
          checked={distillationBlocked}
          onChange={setDistillationBlocked}
        />
        <TextField label={t('models.lifecycle.replacement')} value={replacement} onChange={event => setReplacement(event.target.value)} />
        <div className="tp-stack-sm">
          <p className="tp-muted">{t('models.license.waiverHint')}</p>
          <div className="tp-grid-2">
            <TextField label={t('models.license.waiverRef')} value={waiverRef} onChange={event => setWaiverRef(event.target.value)} />
            <TextField label={t('models.license.waiverExpiry')} type="date" value={waiverExpiry} onChange={event => setWaiverExpiry(event.target.value)} />
          </div>
          <Button type="button" variant="secondary" size="sm" loading={busy} disabled={!waiverRef.trim() || !waiverExpiry} onClick={() => void grantWaiver()}>
            {t('models.license.grantWaiver')}
          </Button>
        </div>
      </form>
    </Drawer>
  );
}

/**
 * LC-02 lifecycle confirmation (FEAT-021 / PG-004): deprecate with
 * optional sunset + replacement, drain, disable, enable, retire, or
 * soft-delete. 409 model_in_use renders the dependent blast radius.
 */
export function ModelLifecycleDialog({
  model,
  action,
  onClose,
  onDone,
}: {
  model: LogicalModel | null;
  action: ModelLifecycleAction | null;
  onClose: () => void;
  onDone: () => void;
}) {
  const {t} = useI18n();
  const [sunset, setSunset] = useState('');
  const [replacement, setReplacement] = useState('');
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState('');
  const [dependents, setDependents] = useState<DependentsPayload | null>(null);
  const [conflict, setConflict] = useState<{draft: unknown; current: unknown} | null>(null);

  async function confirm() {
    if (!model || !action) return;
    setBusy(true);
    setFormError('');
    setDependents(null);
    setConflict(null);
    const attempted =
      action === 'delete'
        ? {action, model_id: model.id}
        : {
            action,
            sunset_at_ms: sunset ? new Date(sunset).getTime() : undefined,
            replacement_slug: replacement.trim() === '' ? undefined : replacement.trim(),
          };
    try {
      const headers = {'If-Match': `"v${model.version ?? 1}"`};
      if (action === 'delete') {
        const {error} = await api.DELETE('/admin/v1/models/{modelId}', {params: {path: {modelId: model.id}, header: headers}});
        if (error) throw error;
      } else {
        const {error} = await api.POST('/admin/v1/models/{modelId}/lifecycle', {
          params: {path: {modelId: model.id}, header: headers},
          body: {
            action,
            sunset_at_ms: sunset ? new Date(sunset).getTime() : undefined,
            replacement_slug: replacement.trim() === '' ? undefined : replacement.trim(),
          },
        });
        if (error) throw error;
      }
      onDone();
    } catch (cause) {
      const deps = dependentsOf(cause);
      const hasDependents = Boolean(
        deps &&
          ((deps.dependent_route_slugs?.length ?? 0) > 0 ||
            (deps.dependent_deployment_ids?.length ?? 0) > 0 ||
            (deps.dependent_route_ids?.length ?? 0) > 0),
      );
      if (hasDependents) {
        setDependents(deps);
      } else if (deps || errorCodeOf(cause) === 'optimistic_lock_conflict') {
        // PG-004: 409 optimistic-lock conflict renders the latest
        // server resource against the attempted draft for review.
        setConflict({draft: attempted, current: deps});
      }
      setFormError(errorMessageOf(cause, t('models.lifecycle.failed')));
    } finally {
      setBusy(false);
    }
  }

  const titleKey = action ? `models.lifecycle.${action}Title` : 'models.lifecycle.title';
  return (
    <>
    <Dialog
      open={model !== null && action !== null}
      onClose={onClose}
      title={t(titleKey)}
      description={model ? t(`models.lifecycle.${action}Desc`, {slug: model.slug}) : ''}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>{t('common.cancel')}</Button>
          <Button
            variant={action === 'delete' || action === 'retire' ? 'danger' : 'primary'}
            loading={busy}
            onClick={() => void confirm()}
          >
            {t(`models.lifecycle.${action}Confirm`)}
          </Button>
        </>
      }
    >
      <div className="tp-stack">
        {formError ? <Banner tone="danger">{formError}</Banner> : null}
        {dependents ? (
          <Banner tone="danger" title={t('models.lifecycle.blockedTitle')}>
            {(dependents.dependent_route_slugs ?? []).map(slug => (
              <span key={slug} className="mono">{slug}</span>
            ))}
            {(dependents.dependent_deployment_ids ?? []).map(id => (
              <span key={id} className="mono">{id}</span>
            ))}
          </Banner>
        ) : null}
        {action === 'deprecate' ? (
          <>
            <TextField label={t('models.lifecycle.sunset')} type="date" value={sunset} onChange={event => setSunset(event.target.value)} />
            <TextField label={t('models.lifecycle.replacement')} value={replacement} onChange={event => setReplacement(event.target.value)} />
          </>
        ) : null}
      </div>
    </Dialog>
    <LifecycleConflictDialog
      open={conflict !== null}
      onClose={() => setConflict(null)}
      onReload={() => { setConflict(null); onDone(); onClose(); }}
      draft={conflict?.draft}
      current={conflict?.current ?? undefined}
    />
    </>
  );
}

/**
 * Deprecation migration advisor (FEAT-022 / INN-02): successor pick,
 * capability-verified evaluation over 30d settlement metadata, exact
 * micro-USD delta with the BRULE-052 uncertainty notice, optional
 * shadow plan, and the guarded If-Match route cutover.
 */
export function MigrationAdvisorDialog({
  model,
  models,
  deployments,
  routes,
  environmentId,
  canManage,
  onClose,
  onDone,
}: {
  model: LogicalModel | null;
  models: LogicalModel[];
  deployments: Deployment[];
  routes: Route[];
  environmentId: string;
  canManage: boolean;
  onClose: () => void;
  onDone: () => void;
}) {
  const {t} = useI18n();
  const [candidateSlug, setCandidateSlug] = useState('');
  const [routeId, setRouteId] = useState('');
  const [shadowBudget, setShadowBudget] = useState('');
  const [advice, setAdvice] = useState<MigrationAdvice | null>(null);
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState('');
  const [cutoverConfirm, setCutoverConfirm] = useState(false);

  const candidate = useMemo(
    () => models.find(m => m.slug === candidateSlug) ?? null,
    [models, candidateSlug],
  );
  const route = useMemo(() => routes.find(r => r.id === routeId) ?? null, [routes, routeId]);
  const fromDeployment = useMemo(() => {
    if (!model || !route) return null;
    return deployments.find(d => d.logical_model_id === model.id && route.targets.some(tg => tg.deployment_id === d.id)) ?? null;
  }, [model, route, deployments]);
  const toDeployment = useMemo(() => {
    if (!candidate) return null;
    return deployments.find(d => d.logical_model_id === candidate.id && d.state === 'ACTIVE_HEALTHY') ?? null;
  }, [candidate, deployments]);

  async function evaluate(apply: boolean) {
    if (!model || !candidate) return;
    setBusy(true);
    setFormError('');
    try {
      const shadowMicros = shadowBudget.trim() === '' ? undefined : Number(shadowBudget);
      const {error, data} = await api.POST('/admin/v1/models/{modelId}/advise-migration', {
        params: {
          path: {modelId: model.id},
          header: {'If-Match': apply && route ? `"v${route.version}"` : '"v0"'},
        },
        body: {
          candidate_model_id: candidate.id,
          env_id: environmentId || undefined,
          connection_id: toDeployment?.connection_id,
          shadow_budget_micros: shadowMicros && Number.isFinite(shadowMicros) ? shadowMicros : undefined,
          shadow_traffic_pct: 1,
          apply_cutover: apply,
          route_id: apply ? routeId : undefined,
          from_deployment_id: apply ? fromDeployment?.id : undefined,
          to_deployment_id: apply ? toDeployment?.id : undefined,
        },
      });
      if (error) throw error;
      if (data) setAdvice(data);
      if (apply) {
        setCutoverConfirm(false);
        onDone();
      }
    } catch (cause) {
      if (errorCodeOf(cause) === 'migration_advisor_blocked') {
        const blocked = (cause as {error?: {current_resource?: MigrationAdvice}} | undefined)?.error?.current_resource;
        if (blocked) setAdvice(blocked);
        setFormError(t('models.advisor.blocked'));
      } else {
        setFormError(errorMessageOf(cause, t('models.advisor.failed')));
      }
      setCutoverConfirm(false);
    } finally {
      setBusy(false);
    }
  }

  const diff = model && candidate && advice ? buildMigrationDiff(model, candidate, advice) : null;

  return (
    <>
      <Dialog
        open={model !== null}
        onClose={onClose}
        title={t('models.advisor.title')}
        description={model ? t('models.advisor.desc', {slug: model.slug}) : ''}
        footer={
          <>
            <Button variant="secondary" onClick={onClose}>{t('common.cancel')}</Button>
            <Button variant="secondary" loading={busy} disabled={!candidate} onClick={() => void evaluate(false)}>
              {t('models.advisor.evaluate')}
            </Button>
            <Button
              variant="primary"
              loading={busy}
              disabled={!canManage || !candidate || !route || !fromDeployment || !toDeployment || (advice?.blocking ?? false)}
              onClick={() => setCutoverConfirm(true)}
            >
              {t('models.advisor.applyCutover')}
            </Button>
          </>
        }
      >
        <div className="tp-stack">
          {formError ? <Banner tone="danger">{formError}</Banner> : null}
          <PermissionBoundary hasPermission={canManage} restrictedLabel={t('models.advisor.manageOnly')}>
            <div className="tp-stack-sm">
              <Combobox
                label={t('models.advisor.successor')}
                items={models.filter(m => m.id !== model?.id).map(m => m.slug)}
                value={candidateSlug}
                onSelect={setCandidateSlug}
                placeholder={t('models.advisor.successorPlaceholder')}
              />
              <SelectField
                label={t('models.advisor.route')}
                value={routeId}
                placeholder={t('models.advisor.routePlaceholder')}
                onChange={setRouteId}
                options={routes.map(r => ({value: r.id, label: r.slug}))}
              />
              <TextField
                label={t('models.advisor.shadowBudget')}
                inputMode="numeric"
                value={shadowBudget}
                onChange={event => setShadowBudget(event.target.value)}
              />
              {advice ? (
                <>
                  <Banner tone={advice.blocking ? 'danger' : 'ok'} title={t('models.advisor.resultTitle')}>
                    <span>{t('models.advisor.parity', {pct: advice.capability_parity_pct})}</span>
                    {advice.insufficient_history ? <span>{t('models.advisor.insufficientHistory')}</span> : null}
                    {advice.flags.map(flag => (
                      <span key={flag} className="mono">{flag}</span>
                    ))}
                  </Banner>
                  <Banner tone="warn">{advice.uncertainty_notice}</Banner>
                  {diff ? (
                    <WhatIfDiffViewer
                      before={diff.before}
                      after={diff.after}
                      beforeLabel={t('models.advisor.beforeLabel')}
                      afterLabel={t('models.advisor.afterLabel')}
                    />
                  ) : null}
                </>
              ) : null}
            </div>
          </PermissionBoundary>
        </div>
      </Dialog>
      <AlertDialog
        open={cutoverConfirm}
        onCancel={() => setCutoverConfirm(false)}
        onConfirm={() => void evaluate(true)}
        title={t('models.advisor.cutoverTitle')}
        description={t('models.advisor.cutoverDesc', {
          route: route?.slug ?? '',
          from: model?.slug ?? '',
          to: candidate?.slug ?? '',
        })}
        confirmLabel={t('models.advisor.cutoverConfirm')}
        tone="warning"
      />
    </>
  );
}
