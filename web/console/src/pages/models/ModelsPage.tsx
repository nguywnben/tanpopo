import {useCallback, useEffect, useMemo, useRef, useState, type FormEvent} from 'react';
import {Plus} from 'lucide-react';
import {
  createAdminModel,
  createDeployment,
  deleteDeployment,
  listAdminModels,
  listConnections,
  listDeployments,
  listRoutes,
  updateDeployment,
} from '../../api/catalogClient';
import type {components} from '../../api/generated';
import {translateRuntime, useI18n} from '../../i18n/I18nProvider';
import {DataTable} from '../../ui/primitives/DataTable';
import {MultiSelectField} from '../../ui/primitives/MultiSelectField';
import {ConfirmDialog, Drawer} from '../../ui/primitives/Overlays';
import {PricingPanel} from './PricingPanels';
import {
  DiscoveryOnboardDrawer,
  LicenseGateNotice,
  ModelEditDrawer,
  MigrationAdvisorDialog,
  ModelLifecycleDialog,
  lifecycleActionsForState,
  type ModelLifecycleAction,
} from './CatalogOpsPanels';
import {StatusLabel} from '../../ui/primitives/canonical';
import {api} from '../../api/client';
import {
  Banner,
  Button,
  CheckboxField,
  RowActionsMenu,
  SectionHeader,
  SelectField,
  StatusPill,
  Tabs,
  TextField,
  formatOperationalState,
  stateTone,
} from '../../ui/primitives';

type Role = components['schemas']['RbacRole'];
type Project = components['schemas']['Project'];
type Environment = components['schemas']['Environment'];
type LogicalModel = components['schemas']['LogicalModel'];
type Deployment = components['schemas']['ModelDeployment'];
type Connection = components['schemas']['ProviderConnection'];
type RateCard = components['schemas']['RateCardNanoUsd'];

const rateFields = [
  'input_token_nano_usd',
  'output_token_nano_usd',
  'cache_read_token_nano_usd',
  'cache_write_token_nano_usd',
  'reasoning_token_nano_usd',
  'image_unit_nano_usd',
  'audio_sec_nano_usd',
  'document_page_nano_usd',
] as const;

type RateField = (typeof rateFields)[number];

const emptyRates = Object.fromEntries(rateFields.map(key => [key, '0'])) as Record<RateField, string>;

const capabilityNames = [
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

const emptyCapabilities: components['schemas']['CapabilityProfile'] = {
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

const manageRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN'];

export function ModelsPage({
  projectId = '',
  projects: _projects = [],
  environments = [],
  environmentId,
  roles,
}: {
  projectId?: string;
  projects?: Project[];
  environments?: Environment[];
  environmentId: string;
  roles: Role[];
}) {
  const {t, tEnum, formatNumber} = useI18n();
  const [tab, setTab] = useState<'deployments' | 'models' | 'pricing'>('deployments');
  const [models, setModels] = useState<LogicalModel[]>([]);
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [connections, setConnections] = useState<Connection[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [regionFilter, setRegionFilter] = useState('ALL');
  const [healthFilter, setHealthFilter] = useState('ALL');
  const [modelQuery, setModelQuery] = useState('');
  const [assuranceFilter, setAssuranceFilter] = useState('ALL');
  const [capFilter, setCapFilter] = useState('ALL');

  const [modelDrawerOpen, setModelDrawerOpen] = useState(false);
  const [modelFormError, setModelFormError] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [slug, setSlug] = useState('');
  const [contextWindow, setContextWindow] = useState('128000');
  const [maxOutput, setMaxOutput] = useState('8192');
  const [capabilities, setCapabilities] = useState<components['schemas']['CapabilityProfile']>(emptyCapabilities);

  const [depDrawerOpen, setDepDrawerOpen] = useState(false);
  const [depFormError, setDepFormError] = useState('');
  const [deployEnvId, setDeployEnvId] = useState(environmentId || environments[0]?.id || '');
  const [selectedModel, setSelectedModel] = useState('');
  const [selectedConnection, setSelectedConnection] = useState('');
  const [upstreamName, setUpstreamName] = useState('');
  const [rates, setRates] = useState<Record<RateField, string>>(emptyRates);
  const [selfHostedZero, setSelfHostedZero] = useState(false);

  const [pendingAction, setPendingAction] = useState<{deployment: Deployment; action: 'disable' | 'delete'; lastHealthyRoutes: string[]} | null>(null);
  const [discoveryOpen, setDiscoveryOpen] = useState(false);
  const [editModel, setEditModel] = useState<LogicalModel | null>(null);
  const [lifecycleTarget, setLifecycleTarget] = useState<{model: LogicalModel; action: ModelLifecycleAction} | null>(null);
  const [advisorModel, setAdvisorModel] = useState<LogicalModel | null>(null);
  const [advisorRoutes, setAdvisorRoutes] = useState<components['schemas']['RouteResource'][]>([]);
  const [showRetired, setShowRetired] = useState(false);
  const reloadSeqRef = useRef(0);

  const canManage = roles.some(role => manageRoles.includes(role));
  const canReadConnections = roles.some(role => ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER'].includes(role));
  const fallbackEnvId = environments[0]?.id ?? '';

  useEffect(() => {
    setDeployEnvId(environmentId || fallbackEnvId);
  }, [environmentId, fallbackEnvId]);

  const reload = useCallback(async () => {
    const seq = ++reloadSeqRef.current;
    setLoading(true);
    setError('');
    try {
      const [modelsRes, depsRes, connsRes] = await Promise.allSettled([
        listAdminModels(),
        environmentId || (projectId && environments.length > 0)
          ? listDeployments(environmentId || undefined, projectId || undefined)
          : Promise.resolve([] as Deployment[]),
        canReadConnections ? listConnections() : Promise.resolve([] as Connection[]),
      ]);
      if (reloadSeqRef.current !== seq) return;
      const modelRows = modelsRes.status === 'fulfilled' ? modelsRes.value : [];
      const depRows = depsRes.status === 'fulfilled' ? depsRes.value : [];
      const connRows = connsRes.status === 'fulfilled' ? connsRes.value : [];
      const primaryFail = modelsRes.status === 'rejected' ? modelsRes : depsRes.status === 'rejected' ? depsRes : null;
      if (primaryFail && primaryFail.status === 'rejected') {
        setError(errText(primaryFail.reason, t));
      }
      setModels(modelRows);
      setDeployments(depRows);
      setConnections(connRows);
      setSelectedModel(curr => (curr && modelRows.some(m => m.id === curr) ? curr : modelRows[0]?.id || ''));
      setSelectedConnection(curr => (curr && connRows.some(c => c.id === curr) ? curr : connRows[0]?.id || ''));
    } catch (cause) {
      if (reloadSeqRef.current !== seq) return;
      setError(errText(cause, t));
    } finally {
      if (reloadSeqRef.current === seq) setLoading(false);
    }
  }, [projectId, environmentId, environments.length, canReadConnections, t]);

  useEffect(() => { void reload(); }, [reload]);

  const effectiveDeploymentState = useCallback(
    (dep: Deployment) => {
      const connState = dep.connection_state ?? connections.find(c => c.id === dep.connection_id)?.state;
      return dep.state === 'ACTIVE_HEALTHY' && connState && connState !== 'ACTIVE' ? connState : dep.state;
    },
    [connections],
  );

  const visibleDeployments = useMemo(
    () =>
      deployments.filter(
        item => (regionFilter === 'ALL' || item.data_region === regionFilter) && (healthFilter === 'ALL' || effectiveDeploymentState(item) === healthFilter),
      ),
    [deployments, effectiveDeploymentState, regionFilter, healthFilter],
  );

  const visibleModels = useMemo(
    () =>
      models.filter(
        item =>
          (showRetired || (item.state !== 'RETIRED' && item.state !== 'DELETED')) &&
          (assuranceFilter === 'ALL' || item.assurance_tier === assuranceFilter) &&
          (capFilter === 'ALL' || item.capabilities[capFilter as keyof typeof item.capabilities]) &&
          `${item.slug} ${item.display_name}`.toLowerCase().includes(modelQuery.toLowerCase()),
      ),
    [models, assuranceFilter, capFilter, modelQuery, showRetired],
  );

  async function openAdvisor(model: LogicalModel) {
    setError('');
    try {
      setAdvisorRoutes(await listRoutes());
      setAdvisorModel(model);
    } catch (cause) {
      setError(errText(cause, t));
    }
  }

  async function handleDeploymentLifecycle(deployment: Deployment, action: 'drain' | 'disable') {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const {error} = await api.POST('/admin/v1/deployments/{deploymentId}/lifecycle', {
        params: {path: {deploymentId: deployment.id}, header: {'If-Match': `"v${deployment.version}"`}},
        body: {action},
      });
      if (error) throw error;
      await reload();
      setNotice(t('models.deploymentLifecycleApplied', {upstream: deployment.upstream_model_name}));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateModel(event: FormEvent) {
    event.preventDefault();
    setModelFormError('');
    setError('');
    setNotice('');
    if (!Number.isInteger(Number(contextWindow)) || Number(contextWindow) < 1 || !Number.isInteger(Number(maxOutput)) || Number(maxOutput) < 1) {
      setModelFormError(t('models.errPositiveInts'));
      return;
    }
    setBusy(true);
    try {
      const saved = await createAdminModel({
        id: slug.trim(),
        slug: slug.trim(),
        display_name: displayName.trim(),
        project_id: projectId || undefined,
        context_window: Number(contextWindow),
        max_output_tokens: Number(maxOutput),
        assurance_tier: 'DECLARED',
        capabilities,
        output_distillation_prohibited: false,
      });
      setModels(rows => [...rows, saved]);
      setModelDrawerOpen(false);
      setDisplayName('');
      setSlug('');
      setCapabilities(emptyCapabilities);
      setNotice(t('models.modelRegistered', {slug: saved.slug}));
    } catch (cause) {
      setModelFormError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateDeployment(event: FormEvent) {
    event.preventDefault();
    setDepFormError('');
    setError('');
    setNotice('');
    const targetEnvId = (deployEnvId || environmentId).trim();
    const connection = connections.find(c => c.id === selectedConnection);
    if (!targetEnvId || !selectedModel || !connection) {
      setDepFormError(t('models.errSelectRequired'));
      return;
    }
    const card = buildRateCard(rates, connection.billing_mode, selfHostedZero);
    if (card.error || !card.rateCard) {
      setDepFormError(card.error ?? t('models.errInvalidRateCard'));
      return;
    }
    setBusy(true);
    try {
      const shouldActivate = connection.state === 'ACTIVE';
      await createDeployment({
        env_id: targetEnvId,
        logical_model_id: selectedModel,
        connection_id: selectedConnection,
        upstream_model_name: upstreamName.trim(),
        data_region: connection.data_region,
        activate_immediately: shouldActivate,
        rate_card: card.rateCard,
      });
      setDepDrawerOpen(false);
      setUpstreamName('');
      setRates(emptyRates);
      setSelfHostedZero(false);
      await reload();
      setNotice(shouldActivate ? t('models.deploymentActivated') : t('models.deploymentRegistered'));
    } catch (cause) {
      setDepFormError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleActivateDeployment(deployment: Deployment) {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await updateDeployment(deployment.id, `"v${deployment.version}"`, {state: 'ACTIVE_HEALTHY'});
      await reload();
      setNotice(t('models.deploymentActivated'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function openDeploymentAction(deployment: Deployment, action: 'disable' | 'delete') {
    setError('');
    try {
      const [routeRows, depRows] = await Promise.all([
        listRoutes(),
        environmentId || (projectId && environments.length > 0)
          ? listDeployments(environmentId || undefined, projectId || undefined)
          : Promise.resolve([] as Deployment[]),
      ]);
      const healthyIds = new Set(depRows.filter(d => d.state === 'ACTIVE_HEALTHY').map(d => d.id));
      const lastHealthyRoutes =
        deployment.state === 'ACTIVE_HEALTHY'
          ? routeRows
              .filter(
                route =>
                  route.targets.some(tg => tg.deployment_id === deployment.id) &&
                  !route.targets.some(tg => tg.deployment_id !== deployment.id && healthyIds.has(tg.deployment_id)),
              )
              .map(route => route.slug)
          : [];
      setPendingAction({deployment, action, lastHealthyRoutes});
    } catch (cause) {
      setError(errText(cause, t));
    }
  }

  async function confirmAction() {
    if (!pendingAction) return;
    setBusy(true);
    setError('');
    try {
      if (pendingAction.action === 'disable') {
        await updateDeployment(pendingAction.deployment.id, `"v${pendingAction.deployment.version}"`, {state: 'DISABLED'});
      } else {
        await deleteDeployment(pendingAction.deployment.id, `"v${pendingAction.deployment.version}"`);
      }
      const noticeKey = pendingAction.action === 'disable' ? 'models.deploymentDisabled' : 'models.deploymentDeleted';
      setPendingAction(null);
      await reload();
      setNotice(t(noticeKey));
    } catch (cause) {
      setPendingAction(null);
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('models.title')}</h1>
          <p className="tp-page-subtitle">{t('models.subtitle')}</p>
        </div>
        {canManage ? (
          <div className="tp-page-actions">
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                setModelFormError('');
                setModelDrawerOpen(true);
              }}
            >
              <Plus size={14} aria-hidden="true" />
              <span>{t('models.registerModel')}</span>
            </Button>
            <Button
              variant="primary"
              size="sm"
              onClick={() => {
                setDepFormError('');
                setDeployEnvId(environmentId || fallbackEnvId);
                setDepDrawerOpen(true);
              }}
            >
              <Plus size={14} aria-hidden="true" />
              <span>{t('models.addDeployment')}</span>
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setDiscoveryOpen(true)}>
              <span>{t('models.discover.open')}</span>
            </Button>
          </div>
        ) : null}
      </div>

      <Tabs
        label={t('models.tabsLabel')}
        activeId={tab}
        onSelect={id => setTab(id as 'deployments' | 'models' | 'pricing')}
        items={[
          {id: 'deployments', label: t('models.tabDeployments'), count: deployments.length},
          {id: 'models', label: t('models.tabModels'), count: models.length},
          {id: 'pricing', label: t('models.pricing.tab')},
        ]}
      />

      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}

      {tab === 'deployments' ? (
        <section className="tp-section">
          <div className="tp-toolbar">
            <div className="tp-toolbar-field">
              <SelectField
                label={t('models.dataRegion')}
                size="sm"
                value={regionFilter}
                onChange={setRegionFilter}
                options={[
                  {value: 'ALL', label: t('models.allRegions')},
                  {value: 'US', label: t('common.region.US')},
                  {value: 'EU', label: t('common.region.EU')},
                  {value: 'APAC', label: t('common.region.APAC')},
                  {value: 'ON_PREM', label: t('common.region.ON_PREM')},
                ]}
              />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('models.healthState')}
                size="sm"
                value={healthFilter}
                onChange={setHealthFilter}
                options={[
                  {value: 'ALL', label: t('models.allStates')},
                  ...[...new Set(deployments.map(d => effectiveDeploymentState(d)))].sort().map(s => ({
                    value: s,
                    label: formatOperationalState(s),
                  })),
                ]}
              />
            </div>
          </div>

          <SectionHeader title={environmentId ? t('models.envDeployments') : t('models.allEnvsDeployments')} count={visibleDeployments.length} />
          {visibleDeployments.some(d => (d.connection_state ?? connections.find(c => c.id === d.connection_id)?.state) === 'DISABLED') ? (
            <Banner tone="warn">{t('models.disabledConnectionBanner')}</Banner>
          ) : null}
          <DataTable
            ariaLabel={t('models.deploymentsAria')}
            loading={loading}
            rows={visibleDeployments}
            rowKey={row => row.id}
            emptyTitle={t('models.emptyDeploymentsTitle')}
            emptyDescription={t('models.emptyDeploymentsDesc')}
            columns={[
              {
                id: 'upstream',
                header: t('models.col.upstreamModel'),
                primary: true,
                width: '25%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span className="mono" style={{fontWeight: 600}}>{row.upstream_model_name}</span>
                    <span className="mono tp-muted">{row.logical_model_id}</span>
                  </div>
                ),
              },
              ...(!environmentId
                ? [{
                    id: 'env',
                    header: t('common.environment'),
                    width: '14%',
                    render: (row: Deployment) => (
                      <span className="mono">{environments.find(e => e.id === row.env_id)?.name ?? row.env_id}</span>
                    ),
                  }]
                : []),
              {
                id: 'conn',
                header: t('models.col.connection'),
                width: '21%',
                render: row => {
                  const connName = connections.find(c => c.id === row.connection_id)?.name;
                  return <span className="mono">{connName ?? row.connection_id}</span>;
                },
              },
              {id: 'region', header: t('models.col.region'), width: '9%', render: row => <span>{tEnum('dataRegion', row.data_region)}</span>},
              {
                id: 'state',
                header: t('models.col.health'),
                width: '13%',
                render: row => {
                  const connState = row.connection_state ?? connections.find(c => c.id === row.connection_id)?.state;
                  const effectiveState =
                    row.state === 'ACTIVE_HEALTHY' && connState && connState !== 'ACTIVE' ? connState : row.state;
                  return (
                    <div className="tp-stack-sm">
                      <StatusPill tone={stateTone(effectiveState)} label={formatOperationalState(effectiveState)} />
                      {row.lifecycle_state && row.lifecycle_state !== 'ACTIVE' ? (
                        <StatusLabel label={formatOperationalState(row.lifecycle_state)} tone="warning" />
                      ) : null}
                      {connState && connState !== 'ACTIVE' && effectiveState !== connState ? (
                        <span className="tp-muted">{t('models.connectionStateNote', {state: formatOperationalState(connState)})}</span>
                      ) : null}
                    </div>
                  );
                },
              },
              {
                id: 'rates',
                header: t('models.col.rates'),
                width: '17%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span className="mono">
                      {formatNumber(row.rate_card.input_token_nano_usd)} / {formatNumber(row.rate_card.output_token_nano_usd)}
                    </span>
                    {row.rate_card.token_rate_unit === 'LEGACY_NANO_USD_PER_1M' ? (
                      <span className="tp-muted">{t('models.legacyRateUnitNote')}</span>
                    ) : null}
                    {row.rate_card_v3?.active_version_id ? (
                      <span className="tp-muted">
                        {t('models.pricing.embed.versionLine', {
                          layer: t(`models.pricing.layer.${row.rate_card_v3.precedence_layer}`),
                          version: row.rate_card_v3.version_num ?? '',
                        })}
                      </span>
                    ) : null}
                    {row.rate_card_v3?.drift_advisory ? (
                      <span className="tp-muted">
                        {t('models.pricing.embed.driftLine', {bps: row.rate_card_v3.drift_advisory.max_delta_bps})}
                      </span>
                    ) : null}
                  </div>
                ),
              },
              {
                id: 'actions',
                header: t('common.actions'),
                width: '11%',
                render: row => {
                  const connState = row.connection_state ?? connections.find(c => c.id === row.connection_id)?.state;
                  const connActive = !connState || connState === 'ACTIVE';
                  return canManage ? (
                    <RowActionsMenu
                      label={t('common.actionsFor', {name: row.upstream_model_name})}
                      disabled={busy}
                      items={[
                        ...((row.state === 'PROVISIONED' || row.state === 'DRAINING_MAINTENANCE' || row.state === 'DISABLED') && connActive
                          ? [{id: 'activate', label: t('models.action.activate'), onClick: () => void handleActivateDeployment(row)}]
                          : []),
                        ...(row.state !== 'DISABLED' && row.lifecycle_state !== 'DRAINING'
                          ? [{id: 'drain', label: t('models.lifecycle.drainConfirm'), onClick: () => void handleDeploymentLifecycle(row, 'drain')}]
                          : []),
                        ...(row.state !== 'DISABLED'
                          ? [{id: 'disable', label: t('models.action.disable'), onClick: () => void openDeploymentAction(row, 'disable')}]
                          : []),
                        {type: 'divider' as const},
                        {
                          id: 'delete',
                          label: t('models.action.delete'),
                          variant: 'destructive' as const,
                          onClick: () => void openDeploymentAction(row, 'delete'),
                        },
                      ]}
                    />
                  ) : null;
                },
              },
            ]}
          />
        </section>
      ) : tab === 'pricing' ? (
        <PricingPanel deployments={deployments} models={models} canManage={canManage} />
      ) : (
        <section className="tp-section">
          <div className="tp-toolbar">
            <div className="tp-toolbar-field tp-toolbar-field-wide">
              <TextField label={t('models.searchModels')} fieldSize="sm" type="search" value={modelQuery} onChange={event => setModelQuery(event.target.value)} />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('models.assuranceTier')}
                size="sm"
                value={assuranceFilter}
                onChange={setAssuranceFilter}
                options={[
                  {value: 'ALL', label: t('models.allTiers')},
                  {value: 'DECLARED', label: formatOperationalState('DECLARED')},
                  {value: 'TESTED', label: formatOperationalState('TESTED')},
                  {value: 'VERIFIED', label: formatOperationalState('VERIFIED')},
                ]}
              />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('models.capability')}
                size="sm"
                value={capFilter}
                onChange={setCapFilter}
                options={[
                  {value: 'ALL', label: t('models.allCapabilities')},
                  ...capabilityNames.map(cap => ({value: cap, label: cap.replaceAll('_', ' ')})),
                ]}
              />
            </div>
          </div>

          <SectionHeader title={t('models.registryTitle')} count={visibleModels.length} />
          <LicenseGateNotice models={models} />
          <CheckboxField
            label={t('models.showRetired')}
            checked={showRetired}
            onChange={setShowRetired}
          />
          <DataTable
            ariaLabel={t('models.modelsAria')}
            loading={loading}
            rows={visibleModels}
            rowKey={row => row.id}
            emptyTitle={t('models.emptyModelsTitle')}
            columns={[
              {
                id: 'slug',
                header: t('models.col.model'),
                primary: true,
                width: '24%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span className="mono" style={{fontWeight: 600}}>{row.slug}</span>
                    <span className="tp-muted">{row.display_name}</span>
                  </div>
                ),
              },
              {id: 'assurance', header: t('models.col.assurance'), width: '14%', render: row => <StatusPill tone={stateTone(row.assurance_tier)} label={formatOperationalState(row.assurance_tier)} />},
              {
                id: 'limits',
                header: t('models.col.contextOutput'),
                width: '18%',
                render: row => (
                  <span className="mono">
                    {formatNumber(row.context_window)} / {formatNumber(row.max_output_tokens)}
                  </span>
                ),
              },
              {
                id: 'caps',
                header: t('models.col.capabilities'),
                width: '30%',
                render: row => (
                  <span className="tp-muted">
                    {capabilityNames.filter(key => row.capabilities[key]).map(key => key.replaceAll('_', ' ')).join(', ') || t('common.noneDeclared')}
                  </span>
                ),
              },
              {
                id: 'lifecycle',
                header: t('models.col.lifecycle'),
                width: '14%',
                render: row => (
                  <div className="tp-stack-sm">
                    <StatusLabel
                      label={formatOperationalState(row.state ?? 'ACTIVE')}
                      tone={row.state === 'DEPRECATED' ? 'warning' : row.state === 'RETIRED' || row.state === 'DELETED' ? 'danger' : 'success'}
                    />
                    {row.sunset_at_ms ? (
                      <span className="tp-muted">
                        {t('models.lifecycle.sunsetLine', {date: new Date(row.sunset_at_ms).toLocaleDateString()})}
                      </span>
                    ) : null}
                    {row.license_class && row.license_class !== 'PROPRIETARY_COMMERCIAL' ? (
                      <span className="tp-muted mono">{row.license_class.replaceAll('_', ' ')}</span>
                    ) : null}
                  </div>
                ),
              },
              ...(canManage
                ? [{
                    id: 'actions',
                    header: t('common.actions'),
                    width: '12%',
                    render: (row: LogicalModel) => (
                      <RowActionsMenu
                        label={t('common.actionsFor', {name: row.slug})}
                        disabled={busy}
                        items={[
                          {id: 'edit', label: t('models.edit.title'), onClick: () => setEditModel(row)},
                          ...lifecycleActionsForState(row.state).map(action => ({
                            id: action,
                            label: t(`models.lifecycle.${action}Confirm`),
                            variant: action === 'delete' || action === 'retire' ? ('destructive' as const) : undefined,
                            onClick: () => setLifecycleTarget({model: row, action}),
                          })),
                          {id: 'advise', label: t('models.advisor.title'), onClick: () => void openAdvisor(row)},
                        ]}
                      />
                    ),
                  }]
                : []),
            ]}
          />
        </section>
      )}

      <Drawer
        open={modelDrawerOpen}
        onClose={() => {
          setModelDrawerOpen(false);
          setModelFormError('');
        }}
        title={t('models.drawerModelTitle')}
        subtitle={t('models.drawerModelSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setModelDrawerOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-register-model-form" variant="primary" loading={busy}>{t('models.registerModel')}</Button>
          </>
        }
      >
        <form id="tp-register-model-form" className="tp-stack" onSubmit={handleCreateModel}>
          {modelFormError ? <Banner tone="danger">{modelFormError}</Banner> : null}
          <TextField label={t('models.displayName')} required value={displayName} onChange={event => setDisplayName(event.target.value)} />
          <TextField label={t('models.canonicalSlug')} required value={slug} onChange={event => setSlug(event.target.value)} />
          <div className="tp-grid-2">
            <TextField label={t('models.contextTokens')} inputMode="numeric" required value={contextWindow} onChange={event => setContextWindow(event.target.value)} />
            <TextField label={t('models.maxOutputTokens')} inputMode="numeric" required value={maxOutput} onChange={event => setMaxOutput(event.target.value)} />
          </div>
          <MultiSelectField
            label={t('models.col.capabilities')}
            placeholder={t('models.selectCapabilities')}
            hasSelectAll
            hasClear
            hasSearch
            value={capabilityNames.filter(cap => capabilities[cap])}
            options={capabilityNames.map(cap => ({value: cap, label: cap.replaceAll('_', ' ')}))}
            onChange={selected => {
              const selectedSet = new Set(selected);
              setCapabilities(
                Object.fromEntries(capabilityNames.map(cap => [cap, selectedSet.has(cap)])) as Record<
                  (typeof capabilityNames)[number],
                  boolean
                >,
              );
            }}
          />
        </form>
      </Drawer>

      <Drawer
        open={depDrawerOpen}
        onClose={() => {
          setDepDrawerOpen(false);
          setDepFormError('');
        }}
        title={t('models.drawerDepTitle')}
        subtitle={t('models.drawerDepSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setDepDrawerOpen(false)}>{t('common.cancel')}</Button>
            <Button
              type="submit"
              form="tp-add-deployment-form"
              variant="primary"
              loading={busy}
              disabled={!(deployEnvId || environmentId).trim()}
            >
              {t('models.saveDeployment')}
            </Button>
          </>
        }
      >
        <form id="tp-add-deployment-form" className="tp-stack" onSubmit={handleCreateDeployment}>
          {depFormError ? <Banner tone="danger">{depFormError}</Banner> : null}
          {!environmentId && environments.length > 0 ? (
            <SelectField
              label={t('common.environment')}
              value={deployEnvId}
              placeholder={t('models.selectEnvironment')}
              onChange={setDeployEnvId}
              options={environments.map(env => ({value: env.id, label: `${env.name} (${env.slug})`}))}
            />
          ) : !environmentId ? (
            <Banner tone="warn">{t('models.noEnvironmentsHint')}</Banner>
          ) : null}
          <SelectField
            label={t('models.logicalModel')}
            value={selectedModel}
            placeholder={t('models.selectLogicalModel')}
            onChange={setSelectedModel}
            options={models.map(item => ({value: item.id, label: item.slug}))}
          />
          <SelectField
            label={t('models.providerConnection')}
            value={selectedConnection}
            placeholder={t('models.selectConnection')}
            onChange={setSelectedConnection}
            options={connections.map(item => ({value: item.id, label: `${item.name} (${item.billing_mode} · ${item.id.slice(-8)})`}))}
          />
          <TextField label={t('models.upstreamModelName')} required value={upstreamName} onChange={event => setUpstreamName(event.target.value)} />
          <div className="tp-grid-2">
            {rateFields.map(key => (
              <TextField
                key={key}
                label={t(`models.rate.${key}`)}
                inputMode="numeric"
                required
                value={rates[key]}
                onChange={event => setRates(curr => ({...curr, [key]: event.target.value}))}
              />
            ))}
          </div>
          <p className="tp-muted">
            {t('models.rateExample', {
              inPer1M: `$${((Number(rates.input_token_nano_usd) || 0) / 1000).toFixed(3)}`,
              outPer1M: `$${((Number(rates.output_token_nano_usd) || 0) / 1000).toFixed(3)}`,
              sampleMicros: formatNumber(
                Math.ceil(((Number(rates.input_token_nano_usd) || 0) * 1000 + (Number(rates.output_token_nano_usd) || 0) * 500 + (Number(rates.image_unit_nano_usd) || 0)) / 1000),
              ),
            })}
          </p>
          <CheckboxField
            label={t('models.selfHostedZero')}
            description={t('models.selfHostedZeroDesc')}
            checked={selfHostedZero}
            onChange={setSelfHostedZero}
          />
        </form>
      </Drawer>

      <ConfirmDialog
        open={pendingAction !== null}
        onClose={() => setPendingAction(null)}
        title={pendingAction?.action === 'delete' ? t('models.confirmDeleteTitle') : t('models.confirmDisableTitle')}
        description={t(
          pendingAction?.action === 'delete' ? 'models.confirmDeleteDesc' : 'models.confirmDisableDesc',
          {
            name: pendingAction?.deployment.upstream_model_name ?? '',
            routes: pendingAction?.lastHealthyRoutes.join(', ') || t('common.none'),
          },
        )}
        confirmLabel={pendingAction?.action === 'delete' ? t('models.action.delete') : t('models.action.disable')}
        busy={busy}
        onConfirm={() => void confirmAction()}
      />

      <DiscoveryOnboardDrawer
        open={discoveryOpen}
        onClose={() => setDiscoveryOpen(false)}
        connections={connections}
        models={models}
        environmentId={environmentId || fallbackEnvId}
        canManage={canManage}
        onDone={() => void reload()}
      />
      <ModelEditDrawer
        model={editModel}
        onClose={() => setEditModel(null)}
        onSaved={() => {
          setEditModel(null);
          void reload();
        }}
      />
      <ModelLifecycleDialog
        model={lifecycleTarget?.model ?? null}
        action={lifecycleTarget?.action ?? null}
        onClose={() => setLifecycleTarget(null)}
        onDone={() => {
          setLifecycleTarget(null);
          void reload();
        }}
      />
      <MigrationAdvisorDialog
        model={advisorModel}
        models={models}
        deployments={deployments}
        routes={advisorRoutes}
        environmentId={environmentId || fallbackEnvId}
        canManage={canManage}
        onClose={() => setAdvisorModel(null)}
        onDone={() => {
          setAdvisorModel(null);
          void reload();
        }}
      />
    </div>
  );
}

export function buildRateCard(
  rates: Record<RateField, string>,
  billingMode: Connection['billing_mode'],
  confirmZeroRate: boolean,
): {rateCard?: RateCard; error?: string} {
  const numericRates = Object.fromEntries(rateFields.map(key => [key, Number(rates[key])])) as Record<RateField, number>;
  if (rateFields.some(key => !Number.isSafeInteger(numericRates[key]) || numericRates[key] < 0)) {
    return {error: translateRuntime('models.errRateIntegers')};
  }
  const zeroRate = Object.values(numericRates).every(rate => rate === 0);
  if (zeroRate && billingMode !== 'SELF_HOSTED_INFRA') {
    return {error: translateRuntime('models.errZeroRateSelfHosted')};
  }
  if (zeroRate && !confirmZeroRate) {
    return {error: translateRuntime('models.errZeroRateConfirm')};
  }
  return {rateCard: {...numericRates, self_hosted_zero_rate: zeroRate && confirmZeroRate}};
}

function errText(cause: unknown, t: (key: string) => string): string {
  return cause instanceof Error ? cause.message : t('common.requestFailed');
}
