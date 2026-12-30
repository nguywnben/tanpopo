import {useCallback, useEffect, useMemo, useRef, useState, type FormEvent} from 'react';
import {KeyRound, Plus, Trash2} from 'lucide-react';
import {
  connectionLifecycle,
  createConnection,
  createSecret,
  deleteConnection,
  deletePTUCommitment,
  deleteSecret,
  getProviderAdapter,
  listAllDeployments,
  listAllRoutes,
  listConnections,
  listProviderAdapters,
  listProviderTemplates,
  listSecretMetadata,
  onboardConnection,
  previewConnectionProbe,
  rotateSecret,
  testConnection,
  updateConnection,
  upsertPTUCommitment,
} from '../../api/catalogClient';
import {startConnectionOAuth} from '../../api/managementClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {useRouter} from '../../router/RouterContext';
import {DataTable} from '../../ui/primitives/DataTable';
import {StatusLabel, Stepper} from '../../ui/primitives/canonical';
import {ConfirmDialog, Drawer, Modal} from '../../ui/primitives/Overlays';
import {
  Banner,
  Button,
  CheckboxField,
  KeyValueList,
  MetricStrip,
  RowActionsMenu,
  SectionHeader,
  SelectField,
  StatusPill,
  Tabs,
  TextField,
  formatOperationalState,
  stateTone,
  type StatusTone,
} from '../../ui/primitives';

type Role = components['schemas']['RbacRole'];
type Connection = components['schemas']['ProviderConnection'];
type SecretMetadata = components['schemas']['SecretMetadata'];
type Adapter = components['schemas']['ProviderAdapterSummary'];
type ProviderTemplate = components['schemas']['ProviderTemplate'];
type SecretConsumer = components['schemas']['SecretConsumer'];
type PTUCommitment = components['schemas']['PTUCommitment'];
type DeploymentRow = components['schemas']['ModelDeployment'];

const manageRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN'];

export function ProvidersPage({pathname, projectId, roles}: {pathname: string; projectId: string; roles: Role[]}) {
  const {navigate, search} = useRouter();
  const {t, tEnum, formatNumber} = useI18n();
  const initialTab = pathname.startsWith('/providers/adapters') || pathname.startsWith('/catalog/providers') ? 'adapters' : 'connections';
  const [tab, setTab] = useState<'connections' | 'secrets' | 'adapters' | 'capacity'>(initialTab);

  useEffect(() => {
    if (pathname.startsWith('/providers/adapters') || pathname.startsWith('/catalog/providers')) setTab('adapters');
    else if (tab === 'adapters') setTab('connections');
  }, [pathname]);

  const [connections, setConnections] = useState<Connection[]>([]);
  const [secrets, setSecrets] = useState<SecretMetadata[]>([]);
  const [adapters, setAdapters] = useState<Adapter[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [adapterQuery, setAdapterQuery] = useState('');
  const [protocolFilter, setProtocolFilter] = useState('ALL');
  const [tierFilter, setTierFilter] = useState('ALL');
  const [inspectedAdapter, setInspectedAdapter] = useState<Adapter | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [createFormError, setCreateFormError] = useState('');
  const [connName, setConnName] = useState('');
  const [adapterId, setAdapterId] = useState('');
  const [endpoint, setEndpoint] = useState('');
  const [billingMode, setBillingMode] = useState<'COMMERCIAL_API' | 'SELF_HOSTED_INFRA'>('COMMERCIAL_API');
  const [region, setRegion] = useState<components['schemas']['DataRegion']>('US');
  const [bindings, setBindings] = useState<Record<string, string>>({});
  const [allowPrivateIp, setAllowPrivateIp] = useState(false);
  const [cidrs, setCidrs] = useState('');
  const [touchedCreateFields, setTouchedCreateFields] = useState<{
    billingMode?: boolean;
    region?: boolean;
    allowPrivateIp?: boolean;
    cidrs?: boolean;
  }>({});
  const touchedCreateRef = useRef(touchedCreateFields);
  touchedCreateRef.current = touchedCreateFields;

  const applyAdapterDefaults = useCallback(
    (nextAdapter: Adapter | undefined, touched: typeof touchedCreateFields) => {
      const isLocalOllama =
        Boolean(nextAdapter) &&
        (nextAdapter!.id.toLowerCase().includes('ollama') ||
          nextAdapter!.name.toLowerCase().includes('ollama'));
      if (isLocalOllama) {
        if (!touched.billingMode) setBillingMode('SELF_HOSTED_INFRA');
        if (!touched.region) setRegion('ON_PREM');
        if (!touched.allowPrivateIp) setAllowPrivateIp(true);
        if (!touched.cidrs) setCidrs('127.0.0.1/32');
      } else {
        if (!touched.billingMode) setBillingMode('COMMERCIAL_API');
        if (!touched.region) setRegion('US');
        if (!touched.allowPrivateIp) setAllowPrivateIp(false);
        if (!touched.cidrs) setCidrs('');
      }
    },
    [],
  );

  const adapterIdRef = useRef(adapterId);
  adapterIdRef.current = adapterId;

  const openCreateConnectionDrawer = useCallback(
    (targetAdapterId?: string) => {
      const nextId = targetAdapterId ?? adapterIdRef.current;
      const chosen = adapters.find(item => item.id === nextId);
      setCreateFormError('');
      setTemplateSlug('');
      setPreviewNormalized('');
      setNewCredentialValue('');
      setTouchedCreateFields({});
      touchedCreateRef.current = {};
      setBindings({});
      if (targetAdapterId !== undefined) {
        setAdapterId(targetAdapterId);
        adapterIdRef.current = targetAdapterId;
      }
      applyAdapterDefaults(chosen, {});
      setCreateOpen(true);
    },
    [adapters, applyAdapterDefaults],
  );

  const [editing, setEditing] = useState<Connection | null>(null);
  const [probeView, setProbeView] = useState<{
    name: string;
    step: number;
    valid: boolean;
    failureCode?: string | null;
    message?: string | null;
  } | null>(null);
  const [editFormError, setEditFormError] = useState('');
  const [draftName, setDraftName] = useState('');
  const [draftEndpoint, setDraftEndpoint] = useState('');
  const [draftBindings, setDraftBindings] = useState<Record<string, string>>({});
  const [conflictServer, setConflictServer] = useState<Record<string, unknown> | null>(null);

  const [oauthTarget, setOauthTarget] = useState<Connection | null>(null);
  const [oauthAuthUrl, setOauthAuthUrl] = useState('');
  const [oauthTokenUrl, setOauthTokenUrl] = useState('');
  const [oauthClientId, setOauthClientId] = useState('');
  const [oauthScopes, setOauthScopes] = useState('');
  const [oauthResource, setOauthResource] = useState('');

  const [deleteTarget, setDeleteTarget] = useState<Connection | null>(null);
  const [deleteImpactRoutes, setDeleteImpactRoutes] = useState<string[]>([]);

  const [sealOpen, setSealOpen] = useState(false);
  const [secretName, setSecretName] = useState('');
  const [secretKind, setSecretKind] = useState<components['schemas']['SecretCreateRequest']['secret_kind']>('API_KEY');
  const [secretValue, setSecretValue] = useState('');
  const [deleteSecretTarget, setDeleteSecretTarget] = useState<SecretMetadata | null>(null);

  // TP-IMP-0062: templates, lifecycle, rotation, PTU capacity.
  const [templates, setTemplates] = useState<ProviderTemplate[]>([]);
  const [templateSlug, setTemplateSlug] = useState('');
  const [previewNormalized, setPreviewNormalized] = useState('');
  const [newCredentialValue, setNewCredentialValue] = useState('');
  const [lifecycleTarget, setLifecycleTarget] = useState<{connection: Connection; action: 'drain' | 'disable' | 'enable' | 'retire'} | null>(null);
  const [lifecycleConflict, setLifecycleConflict] = useState<{name: string; ids: string[]} | null>(null);
  const [rotateTarget, setRotateTarget] = useState<SecretMetadata | null>(null);
  const [rotateValue, setRotateValue] = useState('');
  const [rotateVerify, setRotateVerify] = useState(false);
  const [rotateConsumers, setRotateConsumers] = useState<SecretConsumer[]>([]);
  const [rotateError, setRotateError] = useState('');
  const [ptuDeployments, setPtuDeployments] = useState<DeploymentRow[]>([]);
  const [ptuDeploymentId, setPtuDeploymentId] = useState('');
  const [ptuDeploymentVersion, setPtuDeploymentVersion] = useState(0);
  const [ptuCurrent, setPtuCurrent] = useState<PTUCommitment | null>(null);
  const [ptuTpm, setPtuTpm] = useState('');
  const [ptuRpm, setPtuRpm] = useState('');
  const [ptuMicros, setPtuMicros] = useState('');
  const [ptuRem, setPtuRem] = useState('');
  const [ptuSoft, setPtuSoft] = useState('90');
  const [ptuHeadroom, setPtuHeadroom] = useState('10');
  const [ptuDisallow, setPtuDisallow] = useState(false);
  const [ptuDeleteOpen, setPtuDeleteOpen] = useState(false);
  const reloadSeqRef = useRef(0);

  const canManage = roles.some(role => manageRoles.includes(role));
  const canReadConnections = roles.some(role => ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER'].includes(role));
  const canReadSecrets = roles.some(role => ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER'].includes(role));
  const hasOrgWideSecretRead = roles.some(role => ['OPERATOR', 'ORG_OWNER', 'SECURITY_REVIEWER'].includes(role));

  const reload = useCallback(async () => {
    const seq = ++reloadSeqRef.current;
    setLoading(true);
    setError('');
    try {
      const [connRes, secretRes, adapterRes, templateRes] = await Promise.allSettled([
        canReadConnections ? listConnections() : Promise.resolve([] as Connection[]),
        canReadSecrets && (hasOrgWideSecretRead || Boolean(projectId))
          ? listSecretMetadata(projectId || undefined)
          : Promise.resolve([] as SecretMetadata[]),
        canReadConnections ? listProviderAdapters() : Promise.resolve([] as Adapter[]),
        canReadConnections ? listProviderTemplates() : Promise.resolve([] as ProviderTemplate[]),
      ]);
      if (reloadSeqRef.current !== seq) return;
      const connRows = connRes.status === 'fulfilled' ? connRes.value : [];
      const secretRows = secretRes.status === 'fulfilled' ? secretRes.value : [];
      const adapterRows = adapterRes.status === 'fulfilled' ? adapterRes.value : [];
      if (canReadConnections) {
        const primaryFail = connRes.status === 'rejected' ? connRes : adapterRes.status === 'rejected' ? adapterRes : null;
        if (primaryFail && primaryFail.status === 'rejected') {
          setError(errText(primaryFail.reason, t));
        }
      }
      setConnections(connRows);
      setSecrets(secretRows);
      setAdapters(adapterRows);
      if (templateRes.status === 'fulfilled') setTemplates(templateRes.value);
      const enabledAdapters = adapterRows.filter(item => item.installation_state === 'ENABLED_ACTIVE');
      const currentId = adapterIdRef.current;
      const nextId = enabledAdapters.some(item => item.id === currentId) ? currentId : enabledAdapters[0]?.id ?? '';
      if (nextId !== currentId) {
        setAdapterId(nextId);
        adapterIdRef.current = nextId;
        applyAdapterDefaults(enabledAdapters.find(item => item.id === nextId), {});
      }
    } catch (cause) {
      if (reloadSeqRef.current !== seq) return;
      setError(errText(cause, t));
    } finally {
      if (reloadSeqRef.current === seq) setLoading(false);
    }
  }, [applyAdapterDefaults, projectId, canReadConnections, canReadSecrets, hasOrgWideSecretRead, t]);

  useEffect(() => { void reload(); }, [reload]);

  useEffect(() => {
    if (new URLSearchParams(search).get('oauth') === 'connected') {
      setNotice(t('providers.oauthConnected'));
    }
  }, [search, t]);

  const visibleAdapters = useMemo(
    () =>
      adapters.filter(
        item =>
          (protocolFilter === 'ALL' || item.wire_protocol === protocolFilter) &&
          (tierFilter === 'ALL' || item.execution_tier === tierFilter) &&
          `${item.name} ${item.package_id} ${item.wire_protocol ?? ''} ${item.execution_tier}`
            .toLowerCase()
            .includes(adapterQuery.toLowerCase()),
      ),
    [adapters, protocolFilter, tierFilter, adapterQuery],
  );

  async function handleInspectAdapter(adapter: Adapter) {
    setError('');
    setInspectedAdapter(adapter);
    try {
      setInspectedAdapter(await getProviderAdapter(adapter.id));
    } catch (cause) {
      setError(errText(cause, t));
    }
  }

  async function handleCreateConnection(event: FormEvent) {
    event.preventDefault();
    setCreateFormError('');
    setError('');
    setNotice('');
    const allowedCidrs = cidrs.split(',').map(v => v.trim()).filter(Boolean);
    if (allowPrivateIp && (allowedCidrs.length === 0 || allowedCidrs.some(v => !isValidCidr(v)))) {
      setCreateFormError(t('providers.errPrivateCidr'));
      return;
    }
    setBusy(true);
    try {
      if (templateSlug && newCredentialValue) {
        // Template onboarding is atomic: seal + create + blind probe, or
        // 422 with zero orphan rows (FEAT-011 / AC-011-03).
        await onboardConnection({
          name: connName.trim(),
          template_slug: templateSlug,
          project_id: projectId || undefined,
          adapter_id: adapterId ?? '',
          billing_mode: billingMode,
          endpoint_url: endpoint.trim(),
          data_region: region,
          allow_private_ip: allowPrivateIp,
          ...(allowPrivateIp ? {allowed_cidrs: allowedCidrs} : {}),
          auth_mode: selectedTemplate?.auth_mode as components['schemas']['ProviderConnectionCreateRequest']['auth_mode'],
          secret_value: newCredentialValue,
          preview_only: false,
        });
        setNewCredentialValue('');
      } else {
        await createConnection({
          name: connName.trim(),
          // Carry the template slug on the non-atomic path too, so
          // server-side canonicalization and private-IP consent
          // semantics apply exactly as on the onboard path.
          ...(templateSlug ? {template_slug: templateSlug} : {}),
          project_id: projectId || undefined,
          adapter_id: adapterId,
          billing_mode: billingMode,
          endpoint_url: endpoint.trim(),
          data_region: region,
          allow_private_ip: allowPrivateIp,
          ...(allowPrivateIp ? {allowed_cidrs: allowedCidrs} : {}),
          preview_only: false,
          ...selectedBindings(bindings),
        });
      }
      setCreateOpen(false);
      setConnName('');
      setEndpoint('');
      setBindings({});
      setTouchedCreateFields({});
      touchedCreateRef.current = {};
      applyAdapterDefaults(adapters.find(item => item.id === adapterId), {});
      await reload();
      setNotice(t('providers.connectionCreated'));
    } catch (cause) {
      setCreateFormError(codeAwareErrText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleProbe(connection: Connection) {
    setBusy(true);
    setError('');
    setNotice('');
    setProbeView({name: connection.name, step: 0, valid: false, failureCode: null, message: null});
    try {
      const phase1 = await testConnection(connection.id, 'reachability');
      if (!phase1.valid) {
        setProbeView({name: connection.name, step: 0, valid: false, failureCode: phase1.failure_code ?? null, message: phase1.sanitized_message ?? null});
        await reload();
        return;
      }
      setProbeView({name: connection.name, step: 1, valid: false, failureCode: null, message: null});
      const result = await testConnection(connection.id, 'complete');
      if (result.valid) {
        setProbeView({name: connection.name, step: 2, valid: true, failureCode: null, message: null});
        setNotice(t('providers.probeSucceeded', {name: connection.name, ms: formatNumber(result.latency_ms)}));
      } else {
        setProbeView({name: connection.name, step: 1, valid: false, failureCode: result.failure_code ?? null, message: result.sanitized_message ?? null});
      }
      await reload();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveEdit(event: FormEvent) {
    event.preventDefault();
    if (!editing) return;
    setBusy(true);
    setEditFormError('');
    setError('');
    setConflictServer(null);
    try {
      await updateConnection(editing.id, `"v${editing.version}"`, {
        name: draftName.trim(),
        endpoint_url: draftEndpoint.trim(),
        ...selectedBindings(draftBindings),
      });
      setEditing(null);
      await reload();
      setNotice(t('providers.connectionUpdated'));
    } catch (cause) {
      const err = cause as Error & {status?: number; currentResource?: Record<string, unknown>};
      if (err.status === 409) {
        setConflictServer(err.currentResource ?? {});
        setEditFormError(t('providers.conflictMessage'));
      } else {
        setEditFormError(errText(cause, t));
      }
    } finally {
      setBusy(false);
    }
  }

  const selectedTemplate = templates.find(item => item.slug === templateSlug);

  function applyTemplate(slug: string) {
    setTemplateSlug(slug);
    setPreviewNormalized('');
    const tmpl = templates.find(item => item.slug === slug);
    if (!tmpl) return;
    setEndpoint(tmpl.endpoint_url);
    setBillingMode(tmpl.billing_mode as typeof billingMode);
    setRegion(tmpl.data_region);
    if (tmpl.requires_private_ip_consent) {
      setAllowPrivateIp(true);
      setTouchedCreateFields(prev => ({...prev, allowPrivateIp: true}));
    }
    const needle = tmpl.adapter_slug.toLowerCase();
    // Exact adapter-slug match wins over the substring heuristic, so
    // e.g. slug "openai" cannot match an Azure OpenAI package first.
    const enabledAdapters = adapters.filter(item => item.installation_state === 'ENABLED_ACTIVE');
    const match = enabledAdapters.find(item => item.slug.toLowerCase() === needle)
      ?? enabledAdapters.find(item =>
        (`${item.id} ${item.name} ${item.package_id}`.toLowerCase().includes(needle)),
      );
    if (match) {
      setAdapterId(match.id);
      adapterIdRef.current = match.id;
      setBindings({});
    }
  }

  async function handlePreviewEndpoint() {
    setCreateFormError('');
    setPreviewNormalized('');
    const allowedCidrs = cidrs.split(',').map(v => v.trim()).filter(Boolean);
    try {
      const verdict = await previewConnectionProbe({
        template_slug: templateSlug || undefined,
        endpoint_url: endpoint.trim(),
        allow_private_ip: allowPrivateIp,
        ...(allowPrivateIp ? {allowed_cidrs: allowedCidrs} : {}),
      });
      if (verdict.endpoint_changed && verdict.normalized_endpoint_url) {
        setPreviewNormalized(verdict.normalized_endpoint_url);
      }
    } catch (cause) {
      setCreateFormError(errText(cause, t));
    }
  }

  async function confirmLifecycle() {
    if (!lifecycleTarget) return;
    const {connection, action, } = lifecycleTarget;
    setBusy(true);
    setError('');
    setNotice('');
    setLifecycleConflict(null);
    try {
      const updated = await connectionLifecycle(connection.id, `"v${connection.version}"`, {action, force_detach: false});
      setLifecycleTarget(null);
      await reload();
      setNotice(t(`providers.lifecycle.${action}Done`, {name: updated.name}));
    } catch (cause) {
      setLifecycleTarget(null);
      const err = cause as Error & {status?: number; code?: string; currentResource?: Record<string, unknown>};
      if (err.status === 409 && err.code === 'resource_in_use') {
        const deps = (err.currentResource?.dependent_route_ids as string[] | undefined) ?? [];
        const depDepls = (err.currentResource?.dependent_deployment_ids as string[] | undefined) ?? [];
        setLifecycleConflict({name: connection.name, ids: [...deps, ...depDepls]});
      } else if (err.status === 410) {
        setError(t('providers.tombstonedBanner'));
      } else {
        setError(errText(cause, t));
      }
    } finally {
      setBusy(false);
    }
  }

  function openRotate(secret: SecretMetadata) {
    setRotateTarget(secret);
    setRotateValue('');
    setRotateVerify(false);
    setRotateError('');
    setRotateConsumers([]);
  }

  async function handleRotate(event: FormEvent) {
    event.preventDefault();
    if (!rotateTarget) return;
    setBusy(true);
    setRotateError('');
    try {
      const rotated = await rotateSecret(rotateTarget.credential_id, `"v${rotateTarget.version}"`, {
        secret_value: rotateValue,
        verify_bound_connections: rotateVerify,
        clear_bound_audience: false,
      });
      setSecrets(current => current.map(item => item.credential_id === rotated.credential_id
        ? {...item, version: rotated.version, trailing_fingerprint: rotated.trailing_fingerprint ?? item.trailing_fingerprint}
        : item));
      setRotateConsumers(rotated.consumers ?? []);
      setRotateTarget(null);
      setRotateValue('');
      setNotice(`${t('providers.secretRotated', {name: rotated.name, version: rotated.version})} ${t('providers.rotateConsumers', {count: rotated.consumer_count})}.`);
    } catch (cause) {
      setRotateError(codeAwareErrText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  // CR R2: callers that just fetched rows pass them explicitly — the
  // state array still holds the previous render's value at that point,
  // which previously loaded version 0 on first tab open.
  function loadPTUDeployment(deploymentId: string, rows: DeploymentRow[] = ptuDeployments) {
    setPtuDeploymentId(deploymentId);
    setPtuCurrent(null);
    if (!deploymentId) return;
    const row = rows.find(item => item.id === deploymentId);
    setPtuDeploymentVersion(row?.version ?? 0);
    const current = row?.ptu ?? null;
    if (!current) return;
    setPtuCurrent(current);
    setPtuTpm(String(current.committed_tpm));
    setPtuRpm(String(current.committed_rpm));
    setPtuMicros(String(current.hourly_commitment_micros));
    setPtuRem(String(current.hourly_commitment_pico_rem));
    setPtuSoft(String(current.soft_spillover_utilization_pct));
    setPtuHeadroom(String(current.priority_headroom_pct));
    setPtuDisallow(current.disallow_payg_spillover);
  }

  useEffect(() => {
    if (tab !== 'capacity' || ptuDeployments.length > 0) return;
    let cancelled = false;
    void listAllDeployments().then(rows => {
      if (cancelled) return;
      setPtuDeployments(rows);
      if (rows[0]) loadPTUDeployment(rows[0].id, rows);
    }).catch(cause => { if (!cancelled) setError(errText(cause, t)); });
    return () => { cancelled = true; };
  }, [tab]);

  async function handleSavePTU(event: FormEvent) {
    event.preventDefault();
    if (!ptuDeploymentId) return;
    setBusy(true);
    setError('');
    try {
      const savedDeployment = await upsertPTUCommitment(ptuDeploymentId, `"v${ptuDeploymentVersion}"`, {
        committed_tpm: Number.parseInt(ptuTpm || '0', 10),
        committed_rpm: Number.parseInt(ptuRpm || '0', 10),
        hourly_commitment_micros: Number.parseInt(ptuMicros || '0', 10),
        hourly_commitment_pico_rem: Number.parseInt(ptuRem || '0', 10),
        soft_spillover_utilization_pct: Number.parseInt(ptuSoft || '0', 10),
        priority_headroom_pct: Number.parseInt(ptuHeadroom || '0', 10),
        disallow_payg_spillover: ptuDisallow,
      });
      setPtuCurrent(savedDeployment.ptu ?? null);
      setPtuDeploymentVersion(savedDeployment.version);
      setPtuDeployments(current => current.map(item => item.id === savedDeployment.id ? savedDeployment : item));
      setNotice(t('providers.ptuSaved'));
    } catch (cause) {
      setError(codeAwareErrText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function confirmDeletePTU() {
    if (!ptuDeploymentId || !ptuCurrent) return;
    setBusy(true);
    setError('');
    try {
      const savedDeployment = await deletePTUCommitment(ptuDeploymentId, `"v${ptuDeploymentVersion}"`);
      setPtuDeleteOpen(false);
      setPtuDeploymentVersion(savedDeployment.version);
      setPtuDeployments(current => current.map(item => item.id === savedDeployment.id ? savedDeployment : item));
      setPtuCurrent(null);
      setNotice(t('providers.ptuDeleted'));
    } catch (cause) {
      setPtuDeleteOpen(false);
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleDisable(connection: Connection) {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await updateConnection(connection.id, `"v${connection.version}"`, {state: 'DISABLED'});
      await reload();
      setNotice(t('providers.connectionDisabled', {name: connection.name}));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function openDeleteConnection(connection: Connection) {
    setError('');
    try {
      const [depRows, routeRows] = await Promise.all([listAllDeployments(), listAllRoutes()]);
      const depIds = new Set(depRows.filter(d => d.connection_id === connection.id).map(d => d.id));
      setDeleteImpactRoutes(routeRows.filter(r => r.targets.some(tg => depIds.has(tg.deployment_id))).map(r => r.slug));
      setDeleteTarget(connection);
    } catch (cause) {
      setError(errText(cause, t));
    }
  }

  async function confirmDeleteConnection() {
    if (!deleteTarget) return;
    setBusy(true);
    setError('');
    try {
      await deleteConnection(deleteTarget.id, `"v${deleteTarget.version}"`);
      setDeleteTarget(null);
      await reload();
      setNotice(t('providers.connectionDeleted'));
    } catch (cause) {
      setDeleteTarget(null);
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleStartOAuth(event: FormEvent) {
    event.preventDefault();
    if (!oauthTarget) return;
    setBusy(true);
    setError('');
    try {
      const started = await startConnectionOAuth(oauthTarget.id, {
        flow: 'authorization_code_pkce',
        authorization_endpoint: oauthAuthUrl.trim(),
        token_endpoint: oauthTokenUrl.trim(),
        client_id: oauthClientId.trim(),
        scopes: oauthScopes.split(/[,\s]+/).map(s => s.trim()).filter(Boolean),
        resource: oauthResource.trim(),
      });
      if (!started.authorization_url) throw new Error(t('providers.oauthNoUrl'));
      window.location.assign(started.authorization_url);
    } catch (cause) {
      setError(errText(cause, t));
      setBusy(false);
    }
  }

  async function handleSealSecret(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError('');
    setNotice('');
    const raw = secretValue;
    try {
      const saved = await createSecret({
        name: secretName.trim(),
        project_id: projectId || undefined,
        secret_kind: secretKind,
        secret_value: raw,
      });
      setSecrets(current => [saved, ...current]);
      setSecretName('');
      setSealOpen(false);
      setNotice(t('providers.secretSealed', {name: saved.name, fingerprint: saved.trailing_fingerprint}));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setSecretValue('');
      setBusy(false);
    }
  }

  async function confirmDeleteSecret() {
    if (!deleteSecretTarget) return;
    setBusy(true);
    setError('');
    try {
      await deleteSecret(deleteSecretTarget.credential_id, `"v${deleteSecretTarget.version}"`);
      setDeleteSecretTarget(null);
      await reload();
      setNotice(t('providers.secretDeleted'));
    } catch (cause) {
      setDeleteSecretTarget(null);
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  const activeAdapterSlots = adapters.find(item => item.id === adapterId)?.secret_slots ?? [];
  const editingAdapterSlots = editing ? (adapters.find(item => item.id === editing.adapter_id)?.secret_slots ?? []) : [];

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('providers.title')}</h1>
          <p className="tp-page-subtitle">{t('providers.subtitle')}</p>
        </div>
        {canManage ? (
          <div className="tp-page-actions">
            <Button variant="secondary" size="sm" onClick={() => setSealOpen(true)}>
              <KeyRound size={14} aria-hidden="true" />
              <span>{t('providers.sealSecret')}</span>
            </Button>
            <Button
              variant={tab === 'connections' && !loading && connections.length === 0 ? 'secondary' : 'primary'}
              size="sm"
              className={tab === 'connections' && !loading && connections.length === 0 ? 'tp-header-cta-desktop' : undefined}
              onClick={() => openCreateConnectionDrawer()}
            >
              <Plus size={14} aria-hidden="true" />
              <span>{t('providers.newConnection')}</span>
            </Button>
          </div>
        ) : null}
      </div>

      <Tabs
        label={t('providers.tabsLabel')}
        activeId={tab}
        onSelect={id => {
          const next = id as 'connections' | 'secrets' | 'adapters' | 'capacity';
          setTab(next);
          if (next === 'adapters') navigate('/providers/adapters');
          else if (next !== 'capacity' && (pathname.startsWith('/providers/adapters') || pathname.startsWith('/catalog/providers'))) navigate('/providers/connections');
        }}
        items={[
          {id: 'connections', label: t('providers.tabConnections'), count: connections.length},
          {id: 'secrets', label: t('providers.tabSecrets'), count: secrets.length},
          {id: 'adapters', label: t('providers.tabAdapters'), count: adapters.length},
          {id: 'capacity', label: t('providers.tabCapacity'), count: ptuDeployments.length},
        ]}
      />

      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}
      {lifecycleConflict ? (
        <Banner tone="warn" title={t('providers.lifecycleBlockedTitle', {name: lifecycleConflict.name})}>
          <span>{t('providers.lifecycleBlocked', {ids: lifecycleConflict.ids.join(', ') || t('common.none')})}</span>
        </Banner>
      ) : null}
      {probeView ? (
        <div className="tp-stack-sm">
          <Stepper
            ariaLabel={t('providers.probeStepsLabel')}
            steps={[
              {id: 'reachability', label: t('providers.probeStepReachability'), status: probeView.step > 0 ? 'complete' : 'current'},
              {id: 'credentials', label: t('providers.probeStepCredentials'), status: probeView.step > 1 ? 'complete' : probeView.step === 1 ? 'current' : 'upcoming'},
            ]}
          />
          {!probeView.valid && probeView.failureCode ? (
            <>
              <Banner tone="danger" title={`${probeView.name}: ${t('providers.probeStatusFailed')}`}>
                <span>{probeErrorText(probeView.failureCode, t)}{probeView.message ? ` ${probeView.message}` : ''}</span>{' '}
                <span className="tp-muted">{t('providers.probeDoctorHint')}</span>
              </Banner>
              <StatusLabel tone="danger" label={t('providers.probeStatusFailed')} />
            </>
          ) : null}
        </div>
      ) : null}

      {tab === 'connections' ? (
        <section className="tp-section">
          <SectionHeader title={t('providers.configuredConnections')} count={connections.length} />
          {connections.some(c => c.state === 'DISABLED') ? (
            <Banner tone="warn">{t('providers.disabledHint')}</Banner>
          ) : null}
          <DataTable
            ariaLabel={t('providers.connectionsAria')}
            loading={loading}
            rows={connections}
            rowKey={row => row.id}
            emptyTitle={t('providers.emptyConnectionsTitle')}
            emptyDescription={t('providers.emptyConnectionsDesc')}
            emptyAction={
              canManage ? (
                <Button
                  variant="primary"
                  size="md"
                  onClick={() => openCreateConnectionDrawer()}
                >
                  <Plus size={14} aria-hidden="true" />
                  <span>{t('providers.newConnection')}</span>
                </Button>
              ) : undefined
            }
            columns={[
              {
                id: 'name',
                header: t('providers.col.connection'),
                primary: true,
                width: '26%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span style={{fontWeight: 600}} title={row.id}>
                      {row.name} <span className="mono tp-muted">({row.id.slice(-8)})</span>
                    </span>
                    <span className="mono tp-muted">{row.endpoint_url}</span>
                  </div>
                ),
              },
              {id: 'adapter', header: t('providers.col.adapter'), width: '17%', render: row => <span className="mono">{row.adapter_id}</span>},
              {id: 'region', header: t('providers.col.regionBilling'), width: '15%', render: row => <span>{tEnum('dataRegion', row.data_region)} · {t(`common.billingShort.${row.billing_mode}`)}</span>},
              {id: 'state', header: t('common.state'), width: '13%', render: row => <StatusPill tone={connectionStateTone(row.state)} label={formatOperationalState(row.state)} />},
              {
                id: 'creds',
                header: t('providers.col.vaultFingerprints'),
                width: '18%',
                render: row => (
                  <span className="mono tp-muted">
                    {Object.entries(row.secret_slot_fingerprints).map(([slot, fp]) => `${slot}: ${fp}`).join(', ') || t('common.noneBound')}
                  </span>
                ),
              },
              {
                id: 'actions',
                header: t('common.actions'),
                width: '11%',
                render: row => {
                  const supportsOAuth = adapters.find(a => a.id === row.adapter_id)?.supported_auth_methods?.includes('oauth2_pkce');
                  if (!canManage) return <span className="tp-muted">{t('common.readOnly')}</span>;
                  return (
                    <RowActionsMenu
                      label={t('common.actionsFor', {name: `${row.name} (${row.id.slice(-8)})`})}
                      disabled={busy}
                      items={[
                        {
                          id: 'probe',
                          label: row.state === 'DISABLED' ? t('providers.action.reactivateAndTest') : t('providers.action.probe'),
                          onClick: () => void handleProbe(row),
                        },
                        ...(supportsOAuth ? [{id: 'oauth', label: t('providers.action.oauth'), onClick: () => setOauthTarget(row)}] : []),
                        ...(row.state === 'ACTIVE' || row.state === 'DEGRADED' ? [{id: 'drain', label: t('providers.action.drain'), onClick: () => setLifecycleTarget({connection: row, action: 'drain'})}] : []),
                        ...(row.state === 'DISABLED' ? [
                          {id: 'enable', label: t('providers.action.enable'), onClick: () => setLifecycleTarget({connection: row, action: 'enable'})},
                          {id: 'retire', label: t('providers.action.retire'), variant: 'destructive' as const, onClick: () => setLifecycleTarget({connection: row, action: 'retire'})},
                        ] : []),
                        {
                          id: 'edit',
                          label: t('providers.action.edit'),
                          onClick: () => {
                            setEditFormError('');
                            setEditing(row);
                            setDraftName(row.name);
                            setDraftEndpoint(row.endpoint_url);
                            setDraftBindings({});
                            setConflictServer(null);
                          },
                        },
                        ...(row.state === 'DRAINING' ? [{id: 'disable-lifecycle', label: t('providers.action.disable'), onClick: () => setLifecycleTarget({connection: row, action: 'disable'})}] : []),
                        ...(row.state !== 'DISABLED' && row.state !== 'DRAINING' && row.state !== 'RETIRED' ? [{id: 'disable', label: t('providers.action.disable'), onClick: () => void handleDisable(row)}] : []),
                        {type: 'divider' as const},
                        {
                          id: 'delete',
                          label: t('providers.action.delete'),
                          variant: 'destructive' as const,
                          onClick: () => void openDeleteConnection(row),
                        },
                      ]}
                    />
                  );
                },
              },
            ]}
          />
        </section>
      ) : null}

      {tab === 'secrets' ? (
        <section className="tp-section">
          <SectionHeader
            title={t('providers.vaultTitle')}
            count={secrets.length}
            actions={canManage ? <Button variant="primary" size="sm" onClick={() => setSealOpen(true)}>{t('providers.sealSecret')}</Button> : undefined}
          />
          <DataTable
            ariaLabel={t('providers.vaultAria')}
            loading={loading}
            rows={secrets}
            rowKey={row => row.credential_id}
            emptyTitle={t('providers.emptySecretsTitle')}
            emptyDescription={t('providers.emptySecretsDesc')}
            columns={[
              {id: 'name', header: t('common.name'), primary: true, width: '28%', render: row => <span style={{fontWeight: 600}}>{row.name}</span>},
              {id: 'kind', header: t('common.kind'), width: '18%', render: row => <span className="mono">{row.secret_kind}</span>},
              {id: 'fp', header: t('providers.col.fingerprint'), width: '22%', render: row => <span className="mono">{row.trailing_fingerprint}</span>},
              {id: 'id', header: t('providers.col.credentialId'), width: '20%', render: row => <span className="mono tp-muted">{row.credential_id}</span>},
              {
                id: 'actions',
                header: t('common.actions'),
                width: '12%',
                render: row =>
                  canManage ? (
                    <span className="tp-row-actions">
                      <Button variant="secondary" size="sm" disabled={busy} onClick={() => openRotate(row)}>
                        <KeyRound size={13} aria-hidden="true" />
                        <span>{t('providers.rotateAction')}</span>
                      </Button>
                      <Button variant="danger-outline" size="sm" disabled={busy} onClick={() => setDeleteSecretTarget(row)}>
                        <Trash2 size={13} aria-hidden="true" />
                        <span>{t('common.delete')}</span>
                      </Button>
                    </span>
                  ) : null,
              },
            ]}
          />
        </section>
      ) : null}

      {tab === 'adapters' ? (
        <section className="tp-section">
          <div className="tp-toolbar">
            <div className="tp-toolbar-field tp-toolbar-field-wide">
              <TextField label={t('providers.searchAdapters')} fieldSize="sm" type="search" value={adapterQuery} onChange={event => setAdapterQuery(event.target.value)} />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('providers.wireProtocol')}
                size="sm"
                value={protocolFilter}
                onChange={setProtocolFilter}
                options={[
                  {value: 'ALL', label: t('providers.allProtocols')},
                  ...[...new Set(adapters.map(a => a.wire_protocol).filter((v): v is string => Boolean(v)))].sort().map(v => ({
                    value: v,
                    label: v,
                  })),
                ]}
              />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('providers.executionTier')}
                size="sm"
                value={tierFilter}
                onChange={setTierFilter}
                options={[
                  {value: 'ALL', label: t('providers.allTiers')},
                  ...[...new Set(adapters.map(a => a.execution_tier))].sort().map(v => ({
                    value: v,
                    label: v,
                  })),
                ]}
              />
            </div>
          </div>

          <DataTable
            ariaLabel={t('providers.adaptersAria')}
            loading={loading}
            rows={visibleAdapters}
            rowKey={row => row.id}
            onRowClick={row => void handleInspectAdapter(row)}
            emptyTitle={t('providers.emptyAdaptersTitle')}
            emptyDescription={t('providers.emptyAdaptersDesc')}
            emptyAction={
              <Button variant="primary" size="md" onClick={() => navigate('/extensions/marketplace')}>
                {t('providers.openMarketplace')}
              </Button>
            }
            columns={[
              {
                id: 'name',
                header: t('providers.col.adapter'),
                primary: true,
                width: '28%',
                render: row => (
                  <Button variant="ghost" size="sm" onClick={event => { event.stopPropagation(); void handleInspectAdapter(row); }}>
                    {row.name}
                  </Button>
                ),
              },
              {id: 'protocol', header: t('providers.col.protocol'), width: '18%', render: row => <span className="mono">{row.wire_protocol ?? '—'}</span>},
              {id: 'tier', header: t('providers.executionTier'), width: '18%', render: row => <span className="mono">{tEnum('executionTier', row.execution_tier)}</span>},
              {id: 'trust', header: t('providers.col.originTrust'), width: '18%', render: row => <StatusPill tone={stateTone(row.origin_trust_tier)} label={formatOperationalState(row.origin_trust_tier)} />},
              {id: 'state', header: t('common.state'), width: '18%', render: row => <StatusPill tone={stateTone(row.installation_state)} label={formatOperationalState(row.installation_state)} />},
            ]}
          />
        </section>
      ) : null}

      {tab === 'capacity' ? (
        <section className="tp-section">
          <SectionHeader title={t('providers.ptuTitle')} count={ptuDeployments.length} />
          <Banner tone="info">{t('providers.ptuSpilloverNote')}</Banner>
          <div className="tp-stack">
            <SelectField
              label={t('providers.ptuDeployment')}
              value={ptuDeploymentId}
              placeholder={t('providers.ptuDeployment')}
              onChange={next => void loadPTUDeployment(next)}
              options={ptuDeployments.map(item => ({value: item.id, label: `${item.upstream_model_name} (${item.id.slice(-8)})`}))}
            />
            {ptuCurrent ? (
              <MetricStrip
                items={[
                  {label: t('providers.ptuCommittedTpm'), value: formatNumber(ptuCurrent.committed_tpm)},
                  {label: t('providers.ptuCommittedRpm'), value: formatNumber(ptuCurrent.committed_rpm)},
                  {label: t('providers.ptuPicosLabel'), value: ptuCurrent.hourly_commitment_picos, detail: `${ptuCurrent.hourly_commitment_micros} µ$`},
                  {label: t('providers.ptuSoftPct'), value: `${ptuCurrent.soft_spillover_utilization_pct}%`, detail: ptuCurrent.disallow_payg_spillover ? t('providers.ptuDisallow') : undefined},
                ]}
              />
            ) : (
              <p className="tp-muted">{t('providers.ptuNone')}</p>
            )}
            {canManage ? (
              <form className="tp-stack" onSubmit={handleSavePTU}>
                <div className="tp-grid-2">
                  <TextField label={t('providers.ptuCommittedTpm')} type="number" required value={ptuTpm} onChange={event => setPtuTpm(event.target.value)} />
                  <TextField label={t('providers.ptuCommittedRpm')} type="number" required value={ptuRpm} onChange={event => setPtuRpm(event.target.value)} />
                </div>
                <div className="tp-grid-2">
                  <TextField label={t('providers.ptuHourlyMicros')} type="number" value={ptuMicros} onChange={event => setPtuMicros(event.target.value)} />
                  <TextField label={t('providers.ptuHourlyRem')} type="number" value={ptuRem} onChange={event => setPtuRem(event.target.value)} />
                </div>
                <div className="tp-grid-2">
                  <TextField label={t('providers.ptuSoftPct')} type="number" required value={ptuSoft} onChange={event => setPtuSoft(event.target.value)} />
                  <TextField label={t('providers.ptuHeadroomPct')} type="number" value={ptuHeadroom} onChange={event => setPtuHeadroom(event.target.value)} />
                </div>
                <CheckboxField label={t('providers.ptuDisallow')} checked={ptuDisallow} onChange={setPtuDisallow} />
                <div className="tp-page-actions">
                  <Button type="submit" variant="primary" size="sm" loading={busy} disabled={!ptuDeploymentId}>{t('providers.ptuSave')}</Button>
                  {ptuCurrent ? (
                    <Button variant="danger-outline" size="sm" disabled={busy} onClick={() => setPtuDeleteOpen(true)}>
                      <Trash2 size={13} aria-hidden="true" />
                      <span>{t('providers.ptuDelete')}</span>
                    </Button>
                  ) : null}
                </div>
              </form>
            ) : null}
          </div>
        </section>
      ) : null}

      <Drawer
        open={inspectedAdapter !== null}
        onClose={() => setInspectedAdapter(null)}
        title={inspectedAdapter?.name ?? t('providers.col.adapter')}
        subtitle={inspectedAdapter ? `${inspectedAdapter.package_id} · v${inspectedAdapter.version}` : undefined}
        footer={
          inspectedAdapter?.installation_state === 'ENABLED_ACTIVE' && canManage ? (
            <Button
              variant="primary"
              onClick={() => {
                const chosenId = inspectedAdapter.id;
                setInspectedAdapter(null);
                setTab('connections');
                openCreateConnectionDrawer(chosenId);
              }}
            >
              {t('providers.newWithAdapter')}
            </Button>
          ) : undefined
        }
      >
        {inspectedAdapter ? (
          <KeyValueList
            items={[
              {label: t('providers.packageId'), value: inspectedAdapter.package_id, mono: true},
              {label: t('common.version'), value: inspectedAdapter.version, mono: true},
              {label: t('providers.col.originTrust'), value: <StatusPill tone={stateTone(inspectedAdapter.origin_trust_tier)} label={formatOperationalState(inspectedAdapter.origin_trust_tier)} />},
              {label: t('providers.enterpriseSigned'), value: inspectedAdapter.enterprise_signed ? t('common.yes') : t('common.no')},
              {label: t('providers.executionTier'), value: inspectedAdapter.execution_tier, mono: true},
              {label: t('providers.supportedAuth'), value: (inspectedAdapter.supported_auth_methods ?? []).join(', ') || t('common.noneDeclared'), mono: true},
              {label: t('providers.secretSlots'), value: (inspectedAdapter.secret_slots ?? []).join(', ') || t('common.none'), mono: true},
              {label: t('providers.allowedHosts'), value: (inspectedAdapter.allowed_hosts ?? []).join(', ') || t('common.noneDeclared'), mono: true},
            ]}
          />
        ) : null}
      </Drawer>

      <Drawer
        open={createOpen}
        onClose={() => {
          setCreateOpen(false);
          setCreateFormError('');
        }}
        title={t('providers.createTitle')}
        subtitle={t('providers.createSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setCreateOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-create-connection-form" variant="primary" loading={busy} disabled={!adapterId}>{t('providers.createConnection')}</Button>
          </>
        }
      >
        <form id="tp-create-connection-form" className="tp-stack" onSubmit={handleCreateConnection}>
          {createFormError ? <Banner tone="danger">{createFormError}</Banner> : null}
          {adapters.filter(a => a.installation_state === 'ENABLED_ACTIVE').length === 0 ? (
            <Banner
              tone="warn"
              action={
                <Button variant="secondary" size="sm" onClick={() => { setCreateOpen(false); navigate('/extensions/marketplace'); }}>
                  {t('providers.openMarketplace')}
                </Button>
              }
            >
              {t('providers.noEnabledAdaptersBanner')}
            </Banner>
          ) : null}
          <TextField label={t('providers.connectionName')} required value={connName} onChange={event => setConnName(event.target.value)} />
          <SelectField
            label={t('providers.templateLabel')}
            value={templateSlug}
            placeholder={t('providers.templateNone')}
            onChange={applyTemplate}
            options={[
              {value: '', label: t('providers.templateNone')},
              ...templates.map(item => ({value: item.slug, label: `${item.slug} — ${item.endpoint_url}`})),
            ]}
          />
          {selectedTemplate?.requires_private_ip_consent ? (
            <Banner tone="warn">{t('providers.consentRequired')}</Banner>
          ) : null}
          <SelectField
            label={t('providers.providerAdapter')}
            value={adapterId}
            placeholder={t('providers.selectAdapter')}
            onChange={next => {
              setAdapterId(next);
              setBindings({});
              const chosen = adapters.find(item => item.id === next);
              applyAdapterDefaults(chosen, touchedCreateRef.current);
            }}
            options={adapters
              .filter(a => a.installation_state === 'ENABLED_ACTIVE')
              .map(item => ({value: item.id, label: `${item.name} (${item.id})`}))}
          />
          <TextField label={t('providers.endpointUrl')} type="url" required value={endpoint} onChange={event => setEndpoint(event.target.value)} />
          {previewNormalized ? (
            <Banner tone="warn">{t('providers.endpointNormalized', {from: endpoint.trim(), to: previewNormalized})}</Banner>
          ) : null}
          <div>
            <Button variant="secondary" size="sm" disabled={!endpoint.trim()} onClick={() => void handlePreviewEndpoint()}>
              {t('providers.previewEndpoint')}
            </Button>
          </div>
          <div className="tp-grid-2">
            <SelectField
              label={t('providers.billingMode')}
              value={billingMode}
              onChange={next => {
                setTouchedCreateFields(prev => ({...prev, billingMode: true}));
                setBillingMode(next as typeof billingMode);
              }}
              options={[
                {value: 'COMMERCIAL_API', label: t('common.billing.COMMERCIAL_API')},
                {value: 'SELF_HOSTED_INFRA', label: t('common.billing.SELF_HOSTED_INFRA')},
              ]}
            />
            <SelectField
              label={t('providers.dataRegion')}
              value={region}
              onChange={next => {
                setTouchedCreateFields(prev => ({...prev, region: true}));
                setRegion(next as typeof region);
              }}
              options={[
                {value: 'US', label: t('common.region.US')},
                {value: 'EU', label: t('common.region.EU')},
                {value: 'APAC', label: t('common.region.APAC')},
                {value: 'ON_PREM', label: t('common.region.ON_PREM')},
              ]}
            />
          </div>
          {activeAdapterSlots.map(slot => (
            <SelectField
              key={slot}
              label={t('providers.credentialFor', {slot})}
              value={bindings[slot] ?? ''}
              onChange={next => setBindings(curr => ({...curr, [slot]: next}))}
              options={[
                {value: '', label: t('providers.noCredential')},
                ...secrets.map(secret => ({
                  value: secret.credential_id,
                  label: `${secret.name} · ${secret.trailing_fingerprint}`,
                })),
              ]}
            />
          ))}
          {templateSlug ? (
            <TextField
              label={t('providers.newCredentialValue')}
              type="password"
              autoComplete="new-password"
              value={newCredentialValue}
              onChange={event => setNewCredentialValue(event.target.value)}
            />
          ) : null}
          <CheckboxField
            label={t('providers.allowPrivate')}
            description={t('providers.allowPrivateDesc')}
            checked={allowPrivateIp}
            onChange={checked => {
              setTouchedCreateFields(prev => ({...prev, allowPrivateIp: true}));
              setAllowPrivateIp(checked);
            }}
          />
          {allowPrivateIp ? (
            <TextField
              label={t('providers.allowedCidrs')}
              required
              placeholder="127.0.0.1/32, 10.20.0.0/24"
              value={cidrs}
              onChange={event => {
                setTouchedCreateFields(prev => ({...prev, cidrs: true}));
                setCidrs(event.target.value);
              }}
            />
          ) : null}
        </form>
      </Drawer>

      <Drawer
        open={editing !== null}
        onClose={() => {
          setEditing(null);
          setEditFormError('');
          setConflictServer(null);
        }}
        title={t('providers.editTitle', {name: editing ? `${editing.name} (${editing.id.slice(-8)})` : ''})}
        subtitle={t('providers.editSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setEditing(null)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-edit-connection-form" variant="primary" loading={busy}>{t('common.saveChanges')}</Button>
          </>
        }
      >
        {editFormError ? <Banner tone="danger">{editFormError}</Banner> : null}
        {conflictServer ? (
          <Banner tone="warn" title={t('providers.conflictTitle')}>
            <div className="tp-stack-sm">
              <span>{t('providers.serverValues', {name: String(conflictServer.name ?? '—'), endpoint: String(conflictServer.endpoint_url ?? '—')})}</span>
              <Button variant="secondary" size="sm" onClick={() => void reload().then(() => { setConflictServer(null); setEditing(null); })}>
                {t('providers.reloadLatest')}
              </Button>
            </div>
          </Banner>
        ) : null}
        <form id="tp-edit-connection-form" className="tp-stack" onSubmit={handleSaveEdit}>
          <TextField label={t('providers.connectionName')} required value={draftName} onChange={event => setDraftName(event.target.value)} />
          <TextField label={t('providers.endpointUrl')} type="url" required value={draftEndpoint} onChange={event => setDraftEndpoint(event.target.value)} />
          {editingAdapterSlots.map(slot => (
            <SelectField
              key={slot}
              label={t('providers.rotateSlot', {slot})}
              value={draftBindings[slot] ?? ''}
              onChange={next => setDraftBindings(curr => ({...curr, [slot]: next}))}
              options={[
                {value: '', label: t('providers.keepBinding')},
                ...secrets.map(secret => ({
                  value: secret.credential_id,
                  label: `${secret.name} · ${secret.trailing_fingerprint}`,
                })),
              ]}
            />
          ))}
        </form>
      </Drawer>

      <Modal
        open={sealOpen}
        onClose={() => { setSealOpen(false); setSecretValue(''); }}
        title={t('providers.sealModalTitle')}
        subtitle={t('providers.sealModalSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => { setSealOpen(false); setSecretValue(''); }}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-seal-secret-form" variant="primary" loading={busy}>{t('providers.sealCredential')}</Button>
          </>
        }
      >
        <form id="tp-seal-secret-form" className="tp-stack" onSubmit={handleSealSecret}>
          <TextField label={t('providers.credentialName')} required value={secretName} onChange={event => setSecretName(event.target.value)} />
          <SelectField
            label={t('providers.secretKind')}
            value={secretKind}
            onChange={next => setSecretKind(next as typeof secretKind)}
            options={[
              {value: 'API_KEY', label: t('providers.secretKind.API_KEY')},
              {value: 'AWS_SIGV4_KEY', label: t('providers.secretKind.AWS_IAM_CREDENTIALS')},
              {value: 'WEBHOOK_SECRET', label: t('providers.secretKind.WEBHOOK_HMAC_SECRET')},
              {value: 'MTLS_CLIENT_CERT', label: t('providers.secretKind.TLS_CLIENT_CERT')},
            ]}
          />
          <TextField
            label={t('providers.secretValue')}
            type="password"
            autoComplete="new-password"
            required
            value={secretValue}
            onChange={event => setSecretValue(event.target.value)}
          />
        </form>
      </Modal>

      <Modal
        open={oauthTarget !== null}
        onClose={() => setOauthTarget(null)}
        title={t('providers.oauthTitle', {name: oauthTarget?.name ?? ''})}
        subtitle={t('providers.oauthSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setOauthTarget(null)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-oauth-connection-form" variant="primary" loading={busy}>{t('providers.oauthSubmit')}</Button>
          </>
        }
      >
        <form id="tp-oauth-connection-form" className="tp-stack" onSubmit={handleStartOAuth}>
          <TextField label={t('providers.oauthAuthEndpoint')} type="url" required value={oauthAuthUrl} onChange={event => setOauthAuthUrl(event.target.value)} />
          <TextField label={t('providers.oauthTokenEndpoint')} type="url" required value={oauthTokenUrl} onChange={event => setOauthTokenUrl(event.target.value)} />
          <TextField label={t('providers.oauthClientId')} required value={oauthClientId} onChange={event => setOauthClientId(event.target.value)} />
          <TextField label={t('providers.oauthScopes')} required placeholder="openid profile api.read" value={oauthScopes} onChange={event => setOauthScopes(event.target.value)} />
          <TextField label={t('providers.oauthResource')} type="url" required value={oauthResource} onChange={event => setOauthResource(event.target.value)} />
        </form>
      </Modal>

      <Modal
        open={rotateTarget !== null}
        onClose={() => { setRotateTarget(null); setRotateValue(''); }}
        title={t('providers.rotateTitle', {name: rotateTarget?.name ?? ''})}
        subtitle={t('providers.rotateSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => { setRotateTarget(null); setRotateValue(''); }}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-rotate-secret-form" variant="primary" loading={busy}>{t('providers.rotateSubmit')}</Button>
          </>
        }
      >
        <form id="tp-rotate-secret-form" className="tp-stack" onSubmit={handleRotate}>
          {rotateError ? <Banner tone="danger">{rotateError}</Banner> : null}
          {rotateConsumers.length > 0 ? (
            <p className="tp-muted">
              {t('providers.rotateConsumers', {count: rotateConsumers.length})}
              {` — ${rotateConsumers.map(c => `${c.kind}:${c.id.slice(-8)}`).join(', ')}`}
            </p>
          ) : null}
          <TextField
            label={t('providers.rotateValueLabel')}
            type="password"
            autoComplete="new-password"
            required
            value={rotateValue}
            onChange={event => setRotateValue(event.target.value)}
          />
          <CheckboxField
            label={t('providers.rotateVerify')}
            description={t('providers.rotateVerifyDesc')}
            checked={rotateVerify}
            onChange={setRotateVerify}
          />
        </form>
      </Modal>

      <ConfirmDialog
        open={lifecycleTarget !== null}
        onClose={() => setLifecycleTarget(null)}
        title={lifecycleTarget ? t(`providers.lifecycle.${lifecycleTarget.action}Title`, {name: lifecycleTarget.connection.name}) : ''}
        description={lifecycleTarget ? t(`providers.lifecycle.${lifecycleTarget.action}Desc`) : ''}
        confirmLabel={lifecycleTarget ? t(`providers.action.${lifecycleTarget.action}`) : ''}
        busy={busy}
        onConfirm={() => void confirmLifecycle()}
      />

      <ConfirmDialog
        open={ptuDeleteOpen}
        onClose={() => setPtuDeleteOpen(false)}
        title={t('providers.ptuDeleteTitle')}
        description={t('providers.ptuDeleteDesc')}
        confirmLabel={t('providers.ptuDelete')}
        busy={busy}
        onConfirm={() => void confirmDeletePTU()}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        title={t('providers.deleteConnTitle')}
        description={t('providers.deleteConnDesc', {name: deleteTarget ? `${deleteTarget.name} (${deleteTarget.id.slice(-8)})` : '', routes: deleteImpactRoutes.join(', ') || t('common.none')})}
        confirmLabel={t('providers.action.delete')}
        busy={busy}
        onConfirm={() => void confirmDeleteConnection()}
      />

      <ConfirmDialog
        open={deleteSecretTarget !== null}
        onClose={() => setDeleteSecretTarget(null)}
        title={t('providers.deleteSecretTitle')}
        description={t('providers.deleteSecretDesc', {name: deleteSecretTarget?.name ?? '', fingerprint: deleteSecretTarget?.trailing_fingerprint ?? ''})}
        confirmLabel={t('providers.deleteCredential')}
        busy={busy}
        onConfirm={() => void confirmDeleteSecret()}
      />
    </div>
  );
}

function isValidCidr(raw: string): boolean {
  const trimmed = raw.trim();
  const slashIdx = trimmed.indexOf('/');
  if (slashIdx <= 0 || slashIdx !== trimmed.lastIndexOf('/')) return false;
  const addr = trimmed.slice(0, slashIdx);
  const prefixStr = trimmed.slice(slashIdx + 1);
  if (!/^\d+$/.test(prefixStr)) return false;
  const prefix = Number(prefixStr);
  if (addr.includes('.')) {
    const octets = addr.split('.');
    if (octets.length !== 4 || octets.some(o => !/^\d{1,3}$/.test(o) || Number(o) > 255)) return false;
    return prefix >= 1 && prefix <= 32;
  }
  if (addr.includes(':')) {
    if (prefix < 1 || prefix > 128) return false;
    try {
      const parsed = new URL(`http://[${addr}]/`);
      return parsed.hostname.startsWith('[');
    } catch {
      return false;
    }
  }
  return false;
}

function selectedBindings(raw: Record<string, string>) {
  const entries = Object.entries(raw).filter(([, value]) => Boolean(value));
  return entries.length > 0 ? {secret_bindings: Object.fromEntries(entries)} : {};
}

function probeErrorText(code: string | null | undefined, t: (key: string) => string): string {
  if (code) {
    const key = `providers.probeError.${code}`;
    const translated = t(key);
    if (translated !== key) return translated;
  }
  return t('providers.probeFailed');
}

function errText(cause: unknown, t: (key: string) => string): string {
  return cause instanceof Error ? cause.message : t('common.requestFailed');
}

// codeAwareErrText prefixes the localized canonical failure text (e.g.
// AUTH_INVALID_401) when the API error carries a code, so verification and
// onboarding failures render the spec Banner instead of a raw envelope.
function codeAwareErrText(cause: unknown, t: (key: string, params?: Record<string, string | number>) => string): string {
  const base = errText(cause, t);
  const code = (cause as Error & {code?: string} | null)?.code;
  if (!code) return base;
  const probeText = probeErrorText(code.toUpperCase(), t);
  if (probeText === t('providers.probeFailed')) return base;
  return `${probeText} ${base}`;
}

function connectionStateTone(state: string): StatusTone {
  if (state === 'DRAINING') return 'warn';
  if (state === 'RETIRED' || state === 'DELETED') return 'neutral';
  return stateTone(state);
}
