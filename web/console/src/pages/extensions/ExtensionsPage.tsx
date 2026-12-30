import {useCallback, useEffect, useMemo, useRef, useState, type FormEvent} from 'react';
import {Download, Upload} from 'lucide-react';
import {
  approveExtension,
  disableExtension,
  getExtensionBlastRadius,
  getExtensionLockfile,
  inspectExtensionPermissions,
  listExtensionInstallations,
  listMarketplaceCatalog,
  promoteExtensionCanary,
  quarantineExtension,
  requestMarketplaceReview,
  rollbackExtension,
  stageExtensionInstall,
  uninstallExtension,
  unquarantineExtension,
  upgradeExtension,
  validatePublisherSubmission,
  yankMarketplaceVersion,
} from '../../api/catalogClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {
  DeclarativeSlotHost,
  fetchExtensionUiData,
  invokeExtensionUiAction,
  listDeclarativeUiDescriptors,
  type DeclarativeActionRequest,
  type DeclarativeDescriptor,
  type DeclarativeDescriptorEnvelope,
} from '../../ui/declarative';
import {useRouter} from '../../router/RouterContext';
import {DataTable} from '../../ui/primitives/DataTable';
import {ConfirmDialog, Drawer, Modal} from '../../ui/primitives/Overlays';
import {
  Banner,
  Button,
  CheckboxField,
  CodeBlock,
  KeyValueList,
  RowActionsMenu,
  SectionHeader,
  SelectField,
  StatusPill,
  Tabs,
  TextAreaField,
  TextField,
  formatOperationalState,
  stateTone,
} from '../../ui/primitives';

type Role = components['schemas']['RbacRole'];
type Installation = components['schemas']['ExtensionInstallation'];
type PermissionDiff = components['schemas']['ExtensionPermissionDiff'];
type NutritionLabel = components['schemas']['SecurityNutritionLabel'];
type PublisherReport = components['schemas']['PublisherValidationReport'];
type CatalogEntry = {
  id: string;
  name: string;
  package_id: string;
  version: string;
  origin_trust_tier: 'official' | 'verified' | 'unverified_external';
  enterprise_signed: boolean;
  signature_verified: boolean;
  signing_key_fingerprint?: string;
  execution_tier: PermissionDiff['execution_tier'];
  capabilities: string[];
  description: string;
  source_uri: string;
  sha256: string;
  nutrition?: NutritionLabel;
  contract_version?: string;
  channel?: string;
  yanked?: boolean;
};

const canOperate = (roles: Role[]) => roles.includes('OPERATOR');
const canApprove = (roles: Role[]) => roles.some(role => ['OPERATOR', 'ORG_OWNER', 'SECURITY_REVIEWER'].includes(role));

export function ExtensionsPage({pathname, roles}: {pathname: string; roles: Role[]}) {
  const {navigate} = useRouter();
  const {t, tEnum} = useI18n();
  const activeTab = pathname.startsWith('/extensions/marketplace')
    ? 'marketplace'
    : pathname.startsWith('/extensions/lockfile')
      ? 'lockfile'
      : 'installed';
  const [installations, setInstallations] = useState<Installation[]>([]);
  // TP-IMP-0087: host-rendered declarative slots (settings_form/dashboard_widget).
  const [uiSlots, setUiSlots] = useState<DeclarativeDescriptorEnvelope[]>([]);
  const [uiSlotData, setUiSlotData] = useState<Record<string, Record<string, unknown>>>({});
  const [catalog, setCatalog] = useState<CatalogEntry[]>([]);
  const [offlineCatalog, setOfflineCatalog] = useState(false);
  const [lockfile, setLockfile] = useState('');
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [activatedNoticePkg, setActivatedNoticePkg] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [trustFilter, setTrustFilter] = useState('ALL');
  const [capFilter, setCapFilter] = useState('ALL');
  const [sigFilter, setSigFilter] = useState('ALL');
  const [abiFilter, setAbiFilter] = useState('ALL');
  const [canaryWeight, setCanaryWeight] = useState('');
  // TP-IMP-0088 publisher validation portal (FEAT-106).
  const [pubSlug, setPubSlug] = useState('');
  const [pubVersion, setPubVersion] = useState('');
  const [pubChannel, setPubChannel] = useState('stable');
  const [pubIssuer, setPubIssuer] = useState('');
  const [pubSubject, setPubSubject] = useState('');
  const [pubFulcio, setPubFulcio] = useState('');
  const [pubRekor, setPubRekor] = useState('');
  const [pubSpdx, setPubSpdx] = useState('Apache-2.0');
  const [pubMerkleBuilt, setPubMerkleBuilt] = useState('');
  const [pubMerkleExpected, setPubMerkleExpected] = useState('');
  const [pubFuzz, setPubFuzz] = useState('30');
  const [pubSbom, setPubSbom] = useState('CycloneDX-1.6');
  const [pubCritical, setPubCritical] = useState('0');
  const [pubHigh, setPubHigh] = useState('0');
  const [pubWaived, setPubWaived] = useState('0');
  const [pubManifest, setPubManifest] = useState('');
  const [pubPatch, setPubPatch] = useState(true);
  const [pubDeltaEmpty, setPubDeltaEmpty] = useState(true);
  const [pubCassettes, setPubCassettes] = useState('');
  const [pubReport, setPubReport] = useState<PublisherReport | null>(null);

  const [stageOpen, setStageOpen] = useState(false);
  const [stageUri, setStageUri] = useState('');
  const [stageSha, setStageSha] = useState('');

  const [upgradeTarget, setUpgradeTarget] = useState<Installation | null>(null);
  const [upgradeUri, setUpgradeUri] = useState('');
  const [upgradeSha, setUpgradeSha] = useState('');

  const [reviewDiff, setReviewDiff] = useState<PermissionDiff | null>(null);
  const [reviewEtag, setReviewEtag] = useState('');
  const [reviewMode, setReviewMode] = useState<'install' | 'upgrade'>('install');
  const [ackUnverified, setAckUnverified] = useState(false);
  const [ackDelta, setAckDelta] = useState(false);

  const [actionTarget, setActionTarget] = useState<{row: Installation; kind: 'rollback' | 'quarantine' | 'unquarantine' | 'uninstall' | 'discardCandidate' | 'disable' | 'promoteCanary'; impact: {projects: string[]; connections: string[]}} | null>(null);
  const [actionReason, setActionReason] = useState('');
  const reloadSeqRef = useRef(0);

  const operator = canOperate(roles);
  const approver = canApprove(roles);
  const installedByPkg = useMemo(() => {
    const map = new Map<string, Installation>();
    for (const item of installations) {
      map.set(item.package_id, item);
      if (item.canonical_name) map.set(item.canonical_name, item);
    }
    return map;
  }, [installations]);

  const reload = useCallback(async () => {
    const seq = ++reloadSeqRef.current;
    setLoading(true);
    setError('');
    try {
      const [instRows, catRes] = await Promise.all([listExtensionInstallations(), listMarketplaceCatalog()]);
      if (reloadSeqRef.current !== seq) return;
      setInstallations(instRows);
      setCatalog(catRes.data.map(toCatalogEntry).filter((item): item is CatalogEntry => item !== null));
      setOfflineCatalog(catRes.offline_cached);
    } catch (cause) {
      if (reloadSeqRef.current !== seq) return;
      setError(errText(cause, t));
    } finally {
      if (reloadSeqRef.current === seq) setLoading(false);
    }
  }, [t]);

  useEffect(() => { void reload(); }, [reload]);

  const loadUiSlots = useCallback(async () => {
    try {
      const envelopes = await listDeclarativeUiDescriptors();
      setUiSlots(envelopes);
      const dataMap: Record<string, Record<string, unknown>> = {};
      await Promise.all(
        envelopes.flatMap(envelope => {
          const descriptor = envelope.descriptor as unknown as DeclarativeDescriptor;
          const contributions = Array.isArray(descriptor?.contributions) ? descriptor.contributions : [];
          return contributions
            .filter(contribution => contribution.data_source_id)
            .map(async contribution => {
              try {
                dataMap[`${envelope.installation_id}:${contribution.data_source_id}`] = await fetchExtensionUiData(
                  envelope.installation_id,
                  contribution.data_source_id as string,
                );
              } catch {
                // Unbound slot: the host renders empty values; render faults
                // are isolated by ExtensionErrorBoundary.
              }
            });
        }),
      );
      setUiSlotData(dataMap);
    } catch {
      setUiSlots([]);
      setUiSlotData({});
    }
  }, []);

  useEffect(() => { void loadUiSlots(); }, [loadUiSlots]);

  const handleDeclarativeAction = useCallback(
    async (installationId: string, request: DeclarativeActionRequest) => {
      const installation = installations.find(item => item.id === installationId);
      if (!installation) return;
      try {
        await invokeExtensionUiAction(installationId, request, installation.version);
        await loadUiSlots();
      } catch (cause) {
        setError(errText(cause, t));
      }
    },
    [installations, loadUiSlots, t],
  );

  useEffect(() => {
    if (activeTab === 'lockfile' && !lockfile) {
      getExtensionLockfile()
        .then(value => setLockfile(typeof value === 'string' ? value : JSON.stringify(value, null, 2)))
        .catch(cause => setError(errText(cause, t)));
    }
  }, [activeTab, lockfile, t]);

  const visibleCatalog = useMemo(
    () =>
      catalog.filter(
        item =>
          (trustFilter === 'ALL' || item.origin_trust_tier === trustFilter) &&
          (capFilter === 'ALL' || item.capabilities.includes(capFilter)) &&
          (sigFilter === 'ALL' || (sigFilter === 'SIGNED' ? item.signature_verified : !item.signature_verified)) &&
          (abiFilter === 'ALL' || item.contract_version === abiFilter) &&
          `${item.name} ${item.package_id} ${item.description} ${item.capabilities.join(' ')}`
            .toLowerCase()
            .includes(query.toLowerCase()),
      ),
    [catalog, trustFilter, capFilter, sigFilter, abiFilter, query],
  );

  const abiOptions = useMemo(
    () => [...new Set(catalog.map(item => item.contract_version).filter((v): v is string => Boolean(v)))].sort(),
    [catalog],
  );

  async function openReview(installationId: string, mode: 'install' | 'upgrade') {
    setError('');
    try {
      const res = await inspectExtensionPermissions(installationId);
      setReviewDiff(res.data);
      setReviewEtag(res.etag);
      setReviewMode(mode);
      setAckUnverified(false);
      setAckDelta(false);
    } catch (cause) {
      setError(errText(cause, t));
    }
  }

  async function handleStageCustom(event: FormEvent) {
    event.preventDefault();
    setError('');
    setNotice('');
    setActivatedNoticePkg(null);
    if (!/^[a-f0-9]{64}$/.test(stageSha.trim())) {
      setError(t('extensions.errSha256'));
      return;
    }
    setBusy(true);
    try {
      const staged = await stageExtensionInstall(stageUri.trim(), stageSha.trim());
      setStageOpen(false);
      setStageUri('');
      setStageSha('');
      await reload();
      await openReview(staged.installation_id, 'install');
    } catch (cause) {
      const status = cause && typeof cause === 'object' && 'status' in cause ? Number(cause.status) : 0;
      if (status === 409) void reload();
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleStageCatalog(entry: CatalogEntry) {
    setError('');
    setNotice('');
    setActivatedNoticePkg(null);
    const existing = installedByPkg.get(entry.package_id);
    if (existing) {
      if (existing.active_version && existing.active_version !== entry.version && entry.source_uri && /^[a-f0-9]{64}$/.test(entry.sha256)) {
        setUpgradeTarget(existing);
        setUpgradeUri(entry.source_uri);
        setUpgradeSha(entry.sha256);
        return;
      }
      await openReview(existing.id, existing.active_version && existing.candidate_version ? 'upgrade' : 'install');
      return;
    }
    if (!entry.source_uri || !/^[a-f0-9]{64}$/.test(entry.sha256)) {
      setError(t('extensions.errMissingDigest', {name: entry.name}));
      return;
    }
    setBusy(true);
    try {
      const staged = await stageExtensionInstall(entry.source_uri, entry.sha256);
      await reload();
      await openReview(staged.installation_id, 'install');
    } catch (cause) {
      const status = cause && typeof cause === 'object' && 'status' in cause ? Number(cause.status) : 0;
      if (status === 409) void reload();
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleUpgrade(event: FormEvent) {
    event.preventDefault();
    if (!upgradeTarget) return;
    setError('');
    setNotice('');
    setActivatedNoticePkg(null);
    if (!/^[a-f0-9]{64}$/.test(upgradeSha.trim())) {
      setError(t('extensions.errSha256'));
      return;
    }
    setBusy(true);
    try {
      const result = await upgradeExtension(upgradeTarget.id, `"v${upgradeTarget.version}"`, upgradeUri.trim(), upgradeSha.trim());
      setUpgradeTarget(null);
      setUpgradeUri('');
      setUpgradeSha('');
      await reload();
      if ('installation_id' in result.data) {
        setReviewDiff(result.data);
        setReviewEtag(result.etag);
        setReviewMode('upgrade');
        setAckUnverified(false);
        setAckDelta(false);
        setNotice(t('extensions.upgradeNeedsConsent'));
      } else {
        setNotice(t('extensions.upgradeStaged', {state: formatOperationalState(result.data.state)}));
      }
    } catch (cause) {
      setError(errText(cause, t, 'upgrade'));
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveReview(enableImmediately: boolean) {
    if (!reviewDiff || !reviewEtag) return;
    if (reviewDiff.origin_trust_tier === 'unverified_external' && !ackUnverified) return;
    if (reviewDiff.has_escalation && !ackDelta) return;
    setBusy(true);
    setError('');
    setActivatedNoticePkg(null);
    const pkgId = reviewDiff.package_id;
    const canaryBps = canaryWeight.trim() === '' ? undefined : Number(canaryWeight);
    if (canaryBps !== undefined && (!Number.isInteger(canaryBps) || canaryBps < 0 || canaryBps > 10000)) {
      setError(t('extensions.marketplace.canaryWeightInvalid'));
      setBusy(false);
      return;
    }
    try {
      const updated = await approveExtension(reviewDiff.installation_id, reviewEtag, enableImmediately, ackUnverified, canaryBps);
      setReviewDiff(null);
      await reload();
      if (updated.state === 'CANARY_ACTIVE') {
        setNotice(t('extensions.marketplace.canaryActiveNotice', {bps: updated.canary_weight_bps ?? canaryBps ?? 0}));
      } else if (enableImmediately && updated.state === 'ENABLED_ACTIVE') {
        setActivatedNoticePkg(pkgId);
        setNotice(t('extensions.activatedGoProviders', {pkg: pkgId}));
      } else {
        setNotice(t('extensions.permissionsApproved', {state: formatOperationalState(updated.state)}));
      }
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function prepareLifecycleAction(row: Installation, kind: 'rollback' | 'quarantine' | 'unquarantine' | 'uninstall' | 'discardCandidate' | 'disable' | 'promoteCanary') {
    setError('');
    setActionReason('');
    let impact = {projects: [] as string[], connections: [] as string[]};
    if (kind === 'rollback' || kind === 'quarantine' || kind === 'unquarantine') {
      try {
        const blast = await getExtensionBlastRadius(row.id);
        impact = {projects: blast.projects, connections: blast.connections};
      } catch (cause) {
        setError(errText(cause, t));
        return;
      }
    }
    setActionTarget({row, kind, impact});
  }

  async function confirmLifecycleAction() {
    if (!actionTarget) return;
    if (actionTarget.kind !== 'discardCandidate' && actionReason.trim().length < 5) return;
    setBusy(true);
    setError('');
    setActivatedNoticePkg(null);
    try {
      const {row, kind} = actionTarget;
      if (kind === 'rollback') await rollbackExtension(row.id, `"v${row.version}"`, actionReason.trim());
      if (kind === 'quarantine') await quarantineExtension(row.id, `"v${row.version}"`, actionReason.trim());
      if (kind === 'unquarantine') await unquarantineExtension(row.id, `"v${row.version}"`, actionReason.trim());
      if (kind === 'uninstall' || kind === 'discardCandidate') await uninstallExtension(row.id, `"v${row.version}"`);
      if (kind === 'disable') await disableExtension(row.id, `"v${row.version}"`, actionReason.trim());
      if (kind === 'promoteCanary') await promoteExtensionCanary(row.id, `"v${row.version}"`, actionReason.trim());
      setActionTarget(null);
      await reload();
      if (kind === 'quarantine') setNotice(t('extensions.quarantinedNotice', {pkg: row.package_id}));
      else if (kind === 'unquarantine') setNotice(t('extensions.unquarantinedNotice', {pkg: row.package_id}));
      else if (kind === 'rollback') setNotice(t('extensions.rollbackCompleted', {pkg: row.package_id}));
      else if (kind === 'discardCandidate') setNotice(t('extensions.candidateDiscardedNotice', {pkg: row.package_id}));
      else if (kind === 'disable') setNotice(t('extensions.marketplace.disableDone'));
      else if (kind === 'promoteCanary') setNotice(t('extensions.marketplace.canaryPromoted'));
      else setNotice(t('extensions.uninstallCompleted', {pkg: row.package_id}));
    } catch (cause) {
      setActionTarget(null);
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleRequestReview(entry: CatalogEntry) {
    setError('');
    setNotice('');
    setBusy(true);
    try {
      await requestMarketplaceReview(entry.package_id, entry.name, entry.version);
      setNotice(t('extensions.marketplace.reviewRequested'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleYank(entry: CatalogEntry) {
    setError('');
    setNotice('');
    setBusy(true);
    try {
      await yankMarketplaceVersion(entry.package_id, entry.version);
      await reload();
      setNotice(t('extensions.marketplace.yankDone'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handlePublisherValidate(event: FormEvent) {
    event.preventDefault();
    setError('');
    setBusy(true);
    setPubReport(null);
    try {
      const report = await validatePublisherSubmission({
        submission: {
          package_slug: pubSlug.trim(),
          version: pubVersion.trim(),
          channel: pubChannel as 'alpha' | 'rc' | 'stable',
          is_patch_release: pubPatch,
          delta_p_empty: pubDeltaEmpty,
          oidc_issuer: pubIssuer.trim(),
          oidc_subject: pubSubject.trim(),
          fulcio_cert_ref: pubFulcio.trim(),
          rekor_log_index: Number(pubRekor || '0'),
          manifest_valid: false,
          spdx_license: pubSpdx.trim(),
          built_tree_merkle_sha256: pubMerkleBuilt.trim(),
          expected_tree_merkle_sha256: pubMerkleExpected.trim(),
          cassette_categories: pubCassettes.split(',').map(v => v.trim()).filter(Boolean),
          fuzz_seconds: Number(pubFuzz || '0'),
          sbom_format: pubSbom.trim(),
          critical_cves: Number(pubCritical || '0'),
          high_cves: Number(pubHigh || '0'),
          waived_cves: Number(pubWaived || '0'),
        },
        ...(pubManifest.trim() ? {manifest_yaml: pubManifest} : {}),
      });
      setPubReport(report);
      if (report.verdict === 'BLOCKED') {
        const blocked = report.stages?.find(stage => stage.status === 'BLOCKED');
        setError(t('extensions.marketplace.publisherBlockedAt', {stage: blocked?.stage ?? 0}));
      }
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function refreshLockfile() {
    setBusy(true);
    setError('');
    try {
      const value = await getExtensionLockfile();
      setLockfile(typeof value === 'string' ? value : JSON.stringify(value, null, 2));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  const reviewBlocked =
    !reviewDiff ||
    !reviewEtag ||
    (reviewDiff.origin_trust_tier === 'unverified_external' && !ackUnverified) ||
    (reviewDiff.has_escalation && !ackDelta);

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('extensions.title')}</h1>
          <p className="tp-page-subtitle">{t('extensions.subtitle')}</p>
        </div>
        {operator ? (
          <div className="tp-page-actions">
            <Button variant="primary" size="sm" onClick={() => setStageOpen(true)}>
              <Upload size={14} aria-hidden="true" />
              <span>{t('extensions.stagePackage')}</span>
            </Button>
          </div>
        ) : null}
      </div>

      <Tabs
        label={t('extensions.tabsLabel')}
        activeId={activeTab}
        onSelect={id => {
          if (id === 'marketplace') navigate('/extensions/marketplace');
          else if (id === 'lockfile') navigate('/extensions/lockfile');
          else navigate('/extensions/installed');
        }}
        items={[
          {id: 'installed', label: t('extensions.tabInstalled'), count: installations.length},
          {id: 'marketplace', label: t('extensions.tabMarketplace'), count: catalog.length},
          {id: 'lockfile', label: t('extensions.tabLockfile')},
        ]}
      />

      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? (
        <Banner
          tone="ok"
          action={
            activatedNoticePkg ? (
              <Button variant="secondary" size="sm" onClick={() => navigate('/providers/adapters')}>
                {t('extensions.openAdapters')}
              </Button>
            ) : undefined
          }
        >
          {notice}
        </Banner>
      ) : null}

      {activeTab === 'installed' ? (
        <section className="tp-section">
          <SectionHeader title={t('extensions.installedPackages')} count={installations.length} />
          <DataTable
            ariaLabel={t('extensions.installedAria')}
            loading={loading}
            rows={installations}
            rowKey={row => row.id}
            emptyTitle={t('extensions.emptyInstalledTitle')}
            emptyDescription={t('extensions.emptyInstalledDesc')}
            columns={[
              {
                id: 'pkg',
                header: t('extensions.col.package'),
                primary: true,
                width: '22%',
                render: row => {
                  const displayName = row.canonical_name || row.package_id;
                  return (
                    <div className="tp-stack-sm">
                      <span className="mono" style={{fontWeight: 600}}>{displayName}</span>
                      {row.canonical_name && row.canonical_name !== row.package_id ? (
                        <span className="mono tp-muted">{row.package_id}</span>
                      ) : null}
                      <span className="mono tp-muted">
                        {t('extensions.activeVersion', {version: row.active_version ?? '—'})}
                        {row.candidate_version ? t('extensions.candidateVersion', {version: row.candidate_version}) : ''}
                      </span>
                    </div>
                  );
                },
              },
              {id: 'state', header: t('extensions.col.lifecycle'), width: '16%', render: row => <StatusPill tone={stateTone(row.state)} label={formatOperationalState(row.state)} />},
              {id: 'origin', header: t('extensions.col.origin'), width: '16%', render: row => <StatusPill tone={stateTone(row.origin_trust_tier)} label={formatOperationalState(row.origin_trust_tier)} />},
              {
                id: 'sig',
                header: t('extensions.col.publisher'),
                width: '15%',
                render: row => <span>{formatSignatureProvenance(row.signature_verified === true, row.signing_key_fingerprint, t, row.enterprise_signed)}</span>,
              },
              {id: 'tier', header: t('extensions.col.executionTier'), width: '19%', render: row => <span className="mono">{tEnum('executionTier', row.execution_tier)}</span>},
              {
                id: 'actions',
                header: t('common.actions'),
                width: '12%',
                render: row => {
                  const displayName = row.canonical_name || row.package_id;
                  const canUninstall =
                    row.state === 'INSTALLED_DISABLED' ||
                    row.state === 'QUARANTINED' ||
                    row.state === 'PENDING_PERMISSION_APPROVAL';
                  return (
                    <RowActionsMenu
                      label={t('common.actionsFor', {name: displayName})}
                      items={[
                        {id: 'permissions', label: t('extensions.action.reviewPermissions'), onClick: () => void openReview(row.id, row.active_version && row.candidate_version ? 'upgrade' : 'install')},
                        ...(operator
                          ? [
                              {id: 'upgrade', label: t('extensions.action.upgrade'), onClick: () => { setUpgradeTarget(row); setUpgradeUri(''); setUpgradeSha(''); }},
                              row.previous_rollback_version
                                ? {id: 'rollback', label: t('extensions.action.rollback'), onClick: () => void prepareLifecycleAction(row, 'rollback')}
                                : {id: 'rollback', label: t('extensions.action.rollback'), isDisabled: true, description: t('extensions.rollbackUnavailableHint')},
                              {type: 'divider' as const},
                              ...(row.state === 'QUARANTINED'
                                ? [{id: 'unquarantine', label: t('extensions.action.unquarantine'), onClick: () => void prepareLifecycleAction(row, 'unquarantine')}]
                                : [{id: 'quarantine', label: t('extensions.action.quarantine'), variant: 'destructive' as const, onClick: () => void prepareLifecycleAction(row, 'quarantine')}]),
                              ...(row.state === 'ENABLED_ACTIVE' || row.state === 'CANARY_ACTIVE'
                                ? [{id: 'disable', label: t('extensions.marketplace.disable'), onClick: () => void prepareLifecycleAction(row, 'disable')}]
                                : []),
                              ...(row.state === 'CANARY_ACTIVE'
                                ? [{id: 'promoteCanary', label: t('extensions.marketplace.promoteCanary'), onClick: () => void prepareLifecycleAction(row, 'promoteCanary')}]
                                : []),
                              ...(row.state === 'UPDATING_PENDING_RECONSENT'
                                ? [{id: 'discardCandidate', label: t('extensions.action.discardCandidate'), variant: 'destructive' as const, onClick: () => void prepareLifecycleAction(row, 'discardCandidate')}]
                                : []),
                              ...(canUninstall
                                ? [{id: 'uninstall', label: t('extensions.action.uninstall'), variant: 'destructive' as const, onClick: () => void prepareLifecycleAction(row, 'uninstall')}]
                                : []),
                            ]
                          : []),
                      ]}
                    />
                  );
                },
              },
            ]}
          />
        </section>
      ) : null}

      {activeTab === 'marketplace' ? (
        <section className="tp-section">
          {offlineCatalog ? <Banner tone="info">{t('extensions.offlineCatalog')}</Banner> : null}
          <div className="tp-toolbar">
            <div className="tp-toolbar-field tp-toolbar-field-wide">
              <TextField label={t('extensions.searchCatalog')} fieldSize="sm" type="search" value={query} onChange={event => setQuery(event.target.value)} />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('extensions.originTrust')}
                size="sm"
                value={trustFilter}
                onChange={setTrustFilter}
                options={[
                  {value: 'ALL', label: t('extensions.allOrigins')},
                  {value: 'official', label: t('extensions.origin.official')},
                  {value: 'verified', label: t('extensions.origin.verified')},
                  {value: 'unverified_external', label: t('extensions.origin.unverified_external')},
                ]}
              />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('extensions.capability')}
                size="sm"
                value={capFilter}
                onChange={setCapFilter}
                options={[
                  {value: 'ALL', label: t('extensions.allCapabilities')},
                  ...[...new Set(catalog.flatMap(item => item.capabilities))].sort().map(v => ({value: v, label: v})),
                ]}
              />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('extensions.marketplace.abiFilter')}
                size="sm"
                value={abiFilter}
                onChange={setAbiFilter}
                options={[
                  {value: 'ALL', label: t('extensions.marketplace.allAbi')},
                  ...abiOptions.map(v => ({value: v, label: v})),
                ]}
              />
            </div>
            <div className="tp-toolbar-field">
              <SelectField
                label={t('extensions.publisherSignature')}
                size="sm"
                value={sigFilter}
                onChange={setSigFilter}
                options={[
                  {value: 'ALL', label: t('extensions.allPublishers')},
                  {value: 'SIGNED', label: t('extensions.enterpriseSigned')},
                  {value: 'UNSIGNED', label: t('extensions.unsigned')},
                ]}
              />
            </div>
          </div>

          <DataTable
            ariaLabel={t('extensions.catalogAria')}
            loading={loading}
            rows={visibleCatalog}
            rowKey={row => row.id}
            emptyTitle={t('extensions.emptyCatalogTitle')}
            columns={[
              {
                id: 'name',
                header: t('extensions.col.package'),
                primary: true,
                width: '26%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span style={{fontWeight: 600}}>{row.name}</span>
                    <span className="mono tp-muted">{row.package_id} · v{row.version}</span>
                    <span className="tp-muted">{row.description}</span>
                    {row.yanked ? <StatusPill tone="warn" label={t('extensions.marketplace.yankedLabel')} /> : null}
                    {row.nutrition ? (
                      <span className="tp-muted">
                        {t('extensions.marketplace.nutritionEgress', {count: row.nutrition.allowed_egress_hosts?.length ?? 0})}
                        {' · '}
                        {t('extensions.marketplace.nutritionSecrets', {count: row.nutrition.secret_slots?.length ?? 0})}
                        {' · '}
                        {t('extensions.marketplace.nutritionMemory', {mib: row.nutrition.max_memory_mib ?? 0})}
                        {row.nutrition.inspect_request_body || row.nutrition.inspect_response_body ? ` · ${t('extensions.marketplace.nutritionInspect')}` : ''}
                      </span>
                    ) : null}
                  </div>
                ),
              },
              {id: 'origin', header: t('extensions.col.origin'), width: '15%', render: row => <StatusPill tone={stateTone(row.origin_trust_tier)} label={formatOperationalState(row.origin_trust_tier)} />},
              {
                id: 'sig',
                header: t('extensions.col.signature'),
                width: '14%',
                render: row => <span>{formatSignatureProvenance(row.signature_verified, row.signing_key_fingerprint, t, row.enterprise_signed)}</span>,
              },
              {id: 'tier', header: t('extensions.col.tier'), width: '15%', render: row => <span className="mono">{tEnum('executionTier', row.execution_tier)}</span>},
              {id: 'caps', header: t('extensions.col.capabilities'), width: '14%', render: row => <span className="tp-muted">{row.capabilities.join(', ') || '—'}</span>},
              {
                id: 'actions',
                header: t('common.actions'),
                width: '16%',
                render: row => {
                  const existing = installedByPkg.get(row.package_id);
                  if (existing) {
                    if (!existing.active_version) {
                      return approver ? (
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy}
                          onClick={() => void handleStageCatalog(row)}
                        >
                          {t('extensions.reviewPermissions')}
                        </Button>
                      ) : (
                        <StatusPill tone={stateTone(existing.state)} label={formatOperationalState(existing.state)} />
                      );
                    }
                    if (existing.active_version !== row.version && operator) {
                      return (
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy || !row.source_uri || !/^[a-f0-9]{64}$/.test(row.sha256)}
                          onClick={() => void handleStageCatalog(row)}
                        >
                          {t('extensions.stageUpgrade')}
                        </Button>
                      );
                    }
                    return <StatusPill tone="ok" label={t('extensions.installedLabel')} />;
                  }
                  if (row.yanked) {
                    return <StatusPill tone="warn" label={t('extensions.marketplace.yankedCannotInstall')} />;
                  }
                  if (!operator) {
                    return (
                      <div className="tp-stack-sm">
                        <Button variant="secondary" size="sm" disabled={busy} onClick={() => void handleRequestReview(row)}>
                          {t('extensions.marketplace.requestReview')}
                        </Button>
                        {row.origin_trust_tier === 'unverified_external' ? (
                          <span className="tp-muted">{t('extensions.marketplace.trustBlocked')}</span>
                        ) : null}
                      </div>
                    );
                  }
                  return (
                    <div className="tp-stack-sm">
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={busy || !row.source_uri || !/^[a-f0-9]{64}$/.test(row.sha256)}
                        onClick={() => void handleStageCatalog(row)}
                      >
                        {t('extensions.stageForReview')}
                      </Button>
                      <Button variant="ghost" size="sm" disabled={busy} onClick={() => void handleYank(row)}>
                        {t('extensions.marketplace.yank')}
                      </Button>
                    </div>
                  );
                },
              },
            ]}
          />
          {(operator || approver) ? (
            <section className="tp-section">
              <SectionHeader title={t('extensions.marketplace.publisherTitle')} />
              <form className="tp-stack" onSubmit={handlePublisherValidate}>
                <div className="tp-toolbar">
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherSlug')} fieldSize="sm" required value={pubSlug} onChange={event => setPubSlug(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherVersion')} fieldSize="sm" required value={pubVersion} onChange={event => setPubVersion(event.target.value)} /></div>
                  <div className="tp-toolbar-field">
                    <SelectField label={t('extensions.marketplace.publisherChannel')} size="sm" value={pubChannel} onChange={setPubChannel} options={[{value: 'alpha', label: 'alpha'}, {value: 'rc', label: 'rc'}, {value: 'stable', label: 'stable'}]} />
                  </div>
                </div>
                <TextField label={t('extensions.marketplace.publisherOidcIssuer')} fieldSize="sm" value={pubIssuer} onChange={event => setPubIssuer(event.target.value)} />
                <TextField label={t('extensions.marketplace.publisherOidcSubject')} fieldSize="sm" value={pubSubject} onChange={event => setPubSubject(event.target.value)} />
                <div className="tp-toolbar">
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherFulcioRef')} fieldSize="sm" value={pubFulcio} onChange={event => setPubFulcio(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherRekorIndex')} fieldSize="sm" inputMode="numeric" value={pubRekor} onChange={event => setPubRekor(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherSpdx')} fieldSize="sm" value={pubSpdx} onChange={event => setPubSpdx(event.target.value)} /></div>
                </div>
                <TextField label={t('extensions.marketplace.publisherMerkleBuilt')} fieldSize="sm" value={pubMerkleBuilt} onChange={event => setPubMerkleBuilt(event.target.value)} />
                <TextField label={t('extensions.marketplace.publisherMerkleExpected')} fieldSize="sm" value={pubMerkleExpected} onChange={event => setPubMerkleExpected(event.target.value)} />
                <div className="tp-toolbar">
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherFuzzSeconds')} fieldSize="sm" inputMode="numeric" value={pubFuzz} onChange={event => setPubFuzz(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherSbomFormat')} fieldSize="sm" value={pubSbom} onChange={event => setPubSbom(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherCritical')} fieldSize="sm" inputMode="numeric" value={pubCritical} onChange={event => setPubCritical(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherHigh')} fieldSize="sm" inputMode="numeric" value={pubHigh} onChange={event => setPubHigh(event.target.value)} /></div>
                  <div className="tp-toolbar-field"><TextField label={t('extensions.marketplace.publisherWaived')} fieldSize="sm" inputMode="numeric" value={pubWaived} onChange={event => setPubWaived(event.target.value)} /></div>
                </div>
                <TextField label={t('extensions.marketplace.publisherCassettes')} fieldSize="sm" hint={t('extensions.marketplace.publisherCassettesHint')} value={pubCassettes} onChange={event => setPubCassettes(event.target.value)} />
                <CheckboxField label={t('extensions.marketplace.publisherPatch')} checked={pubPatch} onChange={setPubPatch} />
                <CheckboxField label={t('extensions.marketplace.publisherDeltaEmpty')} checked={pubDeltaEmpty} onChange={setPubDeltaEmpty} />
                <TextAreaField label={t('extensions.marketplace.publisherManifestYaml')} rows={6} value={pubManifest} onChange={event => setPubManifest(event.target.value)} />
                <div><Button type="submit" variant="primary" size="sm" loading={busy}>{t('extensions.marketplace.publisherValidate')}</Button></div>
              </form>
              {pubReport ? (
                <div className="tp-stack-sm">
                  <Banner tone={pubReport.verdict === 'APPROVED' ? 'ok' : pubReport.verdict === 'APPROVED_PENDING_REVIEW' ? 'warn' : 'danger'}>
                    {pubReport.verdict === 'APPROVED'
                      ? t('extensions.marketplace.publisherAutoPromote')
                      : pubReport.verdict === 'APPROVED_PENDING_REVIEW'
                        ? t('extensions.marketplace.publisherNeedsReview')
                        : t('extensions.marketplace.publisherBlockedAt', {stage: pubReport.stages?.find(stage => stage.status === 'BLOCKED')?.stage ?? 0})}
                  </Banner>
                  <ol className="tp-stack-sm">
                    {(pubReport.stages ?? []).map(stage => (
                      <li key={stage.stage} className="tp-row">
                        <StatusPill tone={stage.status === 'PASS' ? 'ok' : 'danger'} label={`${stage.stage}. ${stage.name}: ${stage.status}`} />
                        <span className="tp-muted">{stage.detail}</span>
                      </li>
                    ))}
                  </ol>
                </div>
              ) : null}
            </section>
          ) : null}
        </section>
      ) : null}

      {activeTab === 'installed' && uiSlots.length > 0 ? (
        <section className="tp-section">
          <SectionHeader title={t('extensions.declarative.sectionTitle')} count={uiSlots.length} />
          {uiSlots.flatMap(envelope => {
            const descriptor = envelope.descriptor as unknown as DeclarativeDescriptor;
            const contributions = Array.isArray(descriptor?.contributions) ? descriptor.contributions : [];
            return contributions
              .filter(contribution => contribution.slot === 'settings_form' || contribution.slot === 'dashboard_widget')
              .map(contribution => (
                <DeclarativeSlotHost
                  key={`${envelope.installation_id}:${contribution.contribution_id}`}
                  contribution={contribution}
                  actions={descriptor.actions ?? []}
                  data={contribution.data_source_id ? uiSlotData[`${envelope.installation_id}:${contribution.data_source_id}`] : undefined}
                  resetKey={`${envelope.installation_id}:${contribution.contribution_id}`}
                  hasPermission={() => approver}
                  onAction={request => handleDeclarativeAction(envelope.installation_id, request)}
                />
              ));
          })}
        </section>
      ) : null}

      {activeTab === 'lockfile' ? (
        <section className="tp-section">
          <SectionHeader
            title="tanpopo.lock"
            actions={
              <Button variant="secondary" size="sm" loading={busy} onClick={() => void refreshLockfile()}>
                <Download size={14} aria-hidden="true" />
                <span>{t('extensions.refreshLockfile')}</span>
              </Button>
            }
          />
          <CodeBlock title="tanpopo.lock" code={lockfile || t('extensions.noLockfile')} />
        </section>
      ) : null}

      <Drawer
        open={stageOpen}
        onClose={() => setStageOpen(false)}
        title={t('extensions.stageDrawerTitle')}
        subtitle={t('extensions.stageDrawerSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setStageOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-stage-extension-form" variant="primary" loading={busy}>{t('extensions.stagePackage')}</Button>
          </>
        }
      >
        <form id="tp-stage-extension-form" className="tp-stack" onSubmit={handleStageCustom}>
          <TextField label={t('extensions.sourceUri')} required value={stageUri} onChange={event => setStageUri(event.target.value)} />
          <TextField label={t('extensions.expectedSha256')} required value={stageSha} onChange={event => setStageSha(event.target.value)} />
        </form>
      </Drawer>

      <Drawer
        open={upgradeTarget !== null}
        onClose={() => setUpgradeTarget(null)}
        title={t('extensions.upgradeDrawerTitle', {pkg: upgradeTarget?.package_id ?? ''})}
        subtitle={t('extensions.upgradeDrawerSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setUpgradeTarget(null)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-upgrade-extension-form" variant="primary" loading={busy}>{t('extensions.stageUpgrade')}</Button>
          </>
        }
      >
        <form id="tp-upgrade-extension-form" className="tp-stack" onSubmit={handleUpgrade}>
          <TextField label={t('extensions.upgradeSourceUri')} required value={upgradeUri} onChange={event => setUpgradeUri(event.target.value)} />
          <TextField label={t('extensions.expectedSha256')} required value={upgradeSha} onChange={event => setUpgradeSha(event.target.value)} />
        </form>
      </Drawer>

      <Modal
        open={reviewDiff !== null}
        onClose={() => setReviewDiff(null)}
        size="lg"
        title={t('extensions.reviewModalTitle')}
        subtitle={reviewDiff ? `${reviewDiff.package_id} · ${reviewDiff.active_version ?? t('extensions.versionNew')} → ${reviewDiff.candidate_version}` : undefined}
        footer={
          approver ? (
            <>
              <Button variant="secondary" onClick={() => setReviewDiff(null)}>
                {reviewMode === 'upgrade' ? t('extensions.closeKeepPending') : t('common.cancel')}
              </Button>
              {reviewMode === 'install' ? (
                <Button variant="secondary" disabled={busy || reviewBlocked} onClick={() => void handleApproveReview(false)}>
                  {t('extensions.approveKeepDisabled')}
                </Button>
              ) : null}
              <Button variant="primary" loading={busy} disabled={reviewBlocked} onClick={() => void handleApproveReview(true)}>
                {t('extensions.approveAndActivate')}
              </Button>
            </>
          ) : (
            <Button variant="secondary" onClick={() => setReviewDiff(null)}>{t('common.close')}</Button>
          )
        }
      >
        {reviewDiff ? (
          <>
            <KeyValueList
              items={[
                {label: t('extensions.originTrust'), value: <StatusPill tone={stateTone(reviewDiff.origin_trust_tier)} label={formatOperationalState(reviewDiff.origin_trust_tier)} />},
                {
                  label: t('extensions.publisherSignature'),
                  value: formatSignatureProvenance(reviewDiff.signature_verified === true, reviewDiff.signing_key_fingerprint, t),
                },
                {
                  label: t('extensions.enterpriseSignature'),
                  value: reviewDiff.enterprise_signed ? t('extensions.enterpriseSigned') : t('common.none'),
                },
                {label: t('extensions.col.executionTier'), value: reviewDiff.execution_tier, mono: true},
              ]}
            />
            {reviewDiff.origin_trust_tier === 'unverified_external' && reviewDiff.signature_verified !== true ? (
              <Banner tone="warn">{t('extensions.unsignedDevNote')}</Banner>
            ) : null}

            <PermissionDiffView diff={reviewDiff} />

            {reviewDiff.has_escalation ? (
              <CheckboxField
                label={t('extensions.consentEscalation')}
                checked={ackDelta}
                onChange={setAckDelta}
              />
            ) : null}
            {reviewDiff.origin_trust_tier === 'unverified_external' ? (
              <CheckboxField
                label={t('extensions.consentUnverified')}
                description={t('extensions.consentUnverifiedDesc')}
                checked={ackUnverified}
                onChange={setAckUnverified}
              />
            ) : null}
            <TextField
              label={t('extensions.marketplace.canaryWeight')}
              fieldSize="sm"
              inputMode="numeric"
              value={canaryWeight}
              onChange={event => setCanaryWeight(event.target.value)}
            />
            {!approver ? <Banner tone="warn">{t('extensions.cannotApprove')}</Banner> : null}
          </>
        ) : null}
      </Modal>

      <ConfirmDialog
        open={actionTarget !== null}
        onClose={() => setActionTarget(null)}
        title={actionTarget ? t(`extensions.confirmTitle.${actionTarget.kind}`, {pkg: actionTarget.row.canonical_name || actionTarget.row.package_id}) : ''}
        description={
          actionTarget?.kind === 'quarantine'
            ? t('extensions.confirmDesc.quarantine', {
                projects: actionTarget.impact.projects.join(', ') || t('common.none'),
                connections: actionTarget.impact.connections.join(', ') || t('common.none'),
              })
            : actionTarget?.kind === 'unquarantine'
              ? t('extensions.confirmDesc.unquarantine', {
                  pkg: actionTarget.row.canonical_name || actionTarget.row.package_id,
                  connections: actionTarget.impact.connections.join(', ') || t('common.none'),
                })
              : actionTarget?.kind === 'rollback'
                ? t('extensions.confirmDesc.rollback', {
                    version: actionTarget.row.previous_rollback_version ?? '',
                    projects: actionTarget.impact.projects.join(', ') || t('common.none'),
                  })
                : actionTarget?.kind === 'discardCandidate'
                  ? t('extensions.confirmDesc.discardCandidate', {
                      pkg: actionTarget.row.canonical_name || actionTarget.row.package_id,
                      candidate: actionTarget.row.candidate_version ?? '',
                      active: actionTarget.row.active_version ?? '',
                    })
                  : actionTarget?.kind === 'disable'
                    ? t('extensions.confirmDesc.disable')
                    : actionTarget?.kind === 'promoteCanary'
                      ? t('extensions.confirmDesc.promoteCanary')
                      : t('extensions.confirmDesc.uninstall')
        }
        confirmLabel={actionTarget ? t(`extensions.confirmBtn.${actionTarget.kind}`) : t('common.action')}
        requireMatch={actionTarget?.kind === 'quarantine' ? (actionTarget.row.canonical_name || actionTarget.row.package_id) : undefined}
        matchLabel={t('extensions.matchPackageId')}
        busy={busy}
        confirmDisabled={actionTarget?.kind !== 'discardCandidate' && actionReason.trim().length < 5}
        onConfirm={() => void confirmLifecycleAction()}
      >
        {actionTarget?.kind !== 'discardCandidate' ? (
          <TextField
            label={t('extensions.auditReason')}
            required
            value={actionReason}
            onChange={event => setActionReason(event.target.value)}
          />
        ) : null}
      </ConfirmDialog>
    </div>
  );
}

function PermissionDiffView({diff}: {diff: PermissionDiff}) {
  const {t} = useI18n();
  const active = diff.active_permissions;
  const candidate = diff.candidate_permissions;
  const delta = diff.permission_delta;
  const rows: Array<{id: string; permission: string; activeVal: string; candidateVal: string; changeKey?: string}> = [
    ...setDiffRows('host', t('extensions.diff.host'), active?.allowed_hosts ?? [], candidate.allowed_hosts ?? [], delta.added_hosts ?? []),
    ...setDiffRows('slot', t('extensions.diff.secretSlot'), active?.secret_slots ?? [], candidate.secret_slots ?? [], delta.added_secret_slots ?? []),
    ...setDiffRows('hook', t('extensions.diff.hook'), active?.hooks ?? [], candidate.hooks ?? [], delta.added_hooks ?? []),
    {
      id: 'tier',
      permission: t('extensions.col.executionTier'),
      activeVal: active?.execution_tier ?? t('common.none'),
      candidateVal: candidate.execution_tier,
      changeKey: delta.tier_escalated ? 'extensions.diff.expanded' : active && active.execution_tier !== candidate.execution_tier ? 'extensions.diff.changed' : undefined,
    },
    boolDiffRow('private-ip', t('extensions.diff.privateIp'), active?.allow_private_ip, candidate.allow_private_ip, delta.private_ip_escalated === true, false, t),
    boolDiffRow('tls', t('extensions.diff.requireTls'), active?.require_tls, candidate.require_tls, delta.tls_downgraded === true, true, t),
    boolDiffRow('req-body', t('extensions.diff.inspectReqBody'), active?.inspect_request_body, candidate.inspect_request_body, delta.payload_access_escalated === true && candidate.inspect_request_body === true, false, t),
    boolDiffRow('res-body', t('extensions.diff.inspectResBody'), active?.inspect_response_body, candidate.inspect_response_body, delta.payload_access_escalated === true && candidate.inspect_response_body === true, false, t),
    {
      id: 'quotas',
      permission: t('extensions.diff.resourceLimits'),
      activeVal: active ? formatQuotas(active, t) : t('common.none'),
      candidateVal: formatQuotas(candidate, t),
      changeKey: delta.memory_increased || delta.cpu_quota_increased ? 'extensions.diff.expanded' : undefined,
    },
  ];

  const deltaP = diff.delta_p;
  const deltaPSummary =
    deltaP && ((deltaP.added_categories?.length ?? 0) > 0 || (deltaP.added_ui_slots?.length ?? 0) > 0)
      ? [
          ...(deltaP.added_categories?.length ? [{label: t('extensions.marketplace.deltaCategories'), value: deltaP.added_categories.join(', ')}] : []),
          ...(deltaP.added_ui_slots?.length ? [{label: t('extensions.marketplace.deltaUiSlots'), value: deltaP.added_ui_slots.join(', ')}] : []),
        ]
      : [];

  return (
    <div className="tp-stack-sm">
    <DataTable
      ariaLabel={t('extensions.diffAria')}
      rows={rows}
      rowKey={row => row.id}
      columns={[
        {id: 'perm', header: t('extensions.diff.permission'), primary: true, width: '34%', render: row => <span className="mono">{row.permission}</span>},
        {id: 'active', header: t('extensions.diff.active'), width: '28%', render: row => <span className="mono tp-muted">{row.activeVal}</span>},
        {
          id: 'candidate',
          header: t('extensions.diff.candidate'),
          width: '38%',
          render: row => (
            <div className="tp-row">
              <span className="mono">{row.candidateVal}</span>
              {row.changeKey ? <StatusPill tone={row.changeKey === 'extensions.diff.removed' ? 'ok' : 'warn'} label={t(row.changeKey)} /> : null}
            </div>
          ),
        },
      ]}
    />
    {deltaPSummary.length > 0 ? <KeyValueList items={deltaPSummary} /> : null}
    </div>
  );
}

function setDiffRows(prefix: string, label: string, active: string[], candidate: string[], added: string[]) {
  const cur = new Set(active);
  const next = new Set(candidate);
  const add = new Set(added);
  return [...new Set([...active, ...candidate])].sort().map(item => ({
    id: `${prefix}-${item}`,
    permission: `${label}: ${item}`,
    activeVal: cur.has(item) ? item : '—',
    candidateVal: next.has(item) ? item : '—',
    changeKey: add.has(item) || (!cur.has(item) && next.has(item)) ? 'extensions.diff.added' : cur.has(item) && !next.has(item) ? 'extensions.diff.removed' : undefined,
  }));
}

function boolDiffRow(
  id: string,
  permission: string,
  active: boolean | undefined,
  candidate: boolean | undefined,
  escalated: boolean,
  reverse: boolean,
  t: (key: string) => string,
) {
  const activeVal = active === undefined ? t('common.none') : active ? formatOperationalState('ENABLED') : formatOperationalState('DISABLED');
  const candidateVal = candidate ? formatOperationalState('ENABLED') : formatOperationalState('DISABLED');
  const changed = active !== undefined && active !== candidate;
  const expanded = active === undefined ? !reverse && candidate === true : reverse ? active === true && candidate === false : active === false && candidate === true;
  return {
    id,
    permission,
    activeVal,
    candidateVal,
    changeKey: escalated && expanded ? 'extensions.diff.expanded' : changed ? (expanded ? 'extensions.diff.expanded' : 'extensions.diff.reduced') : undefined,
  };
}

function formatQuotas(p: components['schemas']['ExtensionPermissionSet'], t: (key: string, vars?: Record<string, string | number>) => string) {
  const fmt = (val: number | undefined, unit: string) => (!val ? t('common.default') : `${val} ${unit}`);
  return t('extensions.diff.quotas', {
    mem: fmt(p.max_memory_mib, 'MiB'),
    call: fmt(p.max_cpu_ms_per_call, 'ms'),
    chunk: fmt(p.max_stream_chunk_cpu_ms, 'ms'),
  });
}

function formatSignatureProvenance(
  signatureVerified: boolean,
  fingerprint: string | undefined,
  t: (key: string, vars?: Record<string, string | number>) => string,
  enterpriseSigned = false,
): string {
  const shortFp = fingerprint ? ` (${fingerprint.slice(0, 12)})` : '';
  const pubStatus = signatureVerified ? `${t('extensions.signatureVerified')}${shortFp}` : t('extensions.unsigned');
  if (enterpriseSigned) {
    return `${pubStatus} · ${t('extensions.enterpriseSigned')}`;
  }
  return pubStatus;
}

function toCatalogEntry(value: unknown): CatalogEntry | null {
  if (!value || typeof value !== 'object') return null;
  const row = value as Record<string, unknown>;
  const name = typeof row.canonical_name === 'string' ? row.canonical_name : row.name;
  if (typeof name !== 'string' || typeof row.package_id !== 'string') return null;
  const trust = row.origin_trust_tier;
  if (trust !== 'official' && trust !== 'verified' && trust !== 'unverified_external') return null;
  const tier = row.execution_tier;
  if (tier !== 'declarative' && tier !== 'sandboxed_wasm' && tier !== 'isolated_sidecar') return null;
  const rawCaps = row.capability_types ?? row.capabilities ?? row.capability_type;
  const caps = Array.isArray(rawCaps)
    ? rawCaps.filter((v): v is string => typeof v === 'string')
    : typeof rawCaps === 'string'
      ? [rawCaps]
      : [];
  const rawFp = typeof row.signing_key_fingerprint === 'string' ? row.signing_key_fingerprint.trim() : '';
  return {
    id: String(row.id ?? row.package_id),
    name,
    package_id: row.package_id,
    version: String(row.version ?? '0.0.0'),
    origin_trust_tier: trust,
    enterprise_signed: row.enterprise_signed === true,
    signature_verified: row.signature_verified === true,
    ...(rawFp ? {signing_key_fingerprint: rawFp} : {}),
    execution_tier: tier,
    capabilities: caps,
    description: typeof row.summary === 'string' ? row.summary : typeof row.description === 'string' ? row.description : '',
    source_uri: typeof row.source_uri === 'string' ? row.source_uri : '',
    sha256: typeof row.expected_sha256 === 'string' ? row.expected_sha256 : typeof row.sha256 === 'string' ? row.sha256 : '',
    ...(row.nutrition && typeof row.nutrition === 'object' ? {nutrition: row.nutrition as NutritionLabel} : {}),
    ...(typeof row.contract_version === 'string' && row.contract_version ? {contract_version: row.contract_version} : {}),
    ...(typeof row.channel === 'string' && row.channel ? {channel: row.channel} : {}),
    ...(row.yanked === true ? {yanked: true} : {}),
  };
}

function errText(cause: unknown, t: (key: string, vars?: Record<string, string | number>) => string, context?: 'upgrade'): string {
  const code = cause && typeof cause === 'object' && 'code' in cause ? String(cause.code) : '';
  const msg = cause instanceof Error ? cause.message : '';
  if (code.includes('delta_p_consent_required')) {
    return t('extensions.marketplace.errDeltaConsent');
  }
  if (code.includes('extension_in_use_by_active_resources')) {
    const current = cause && typeof cause === 'object' && 'currentResource' in cause ? (cause as {currentResource?: {blocking_ids?: string[]}}).currentResource : undefined;
    return t('extensions.marketplace.disableBlocked', {ids: current?.blocking_ids?.join(', ') ?? ''});
  }
  if (code.includes('hash_mismatch')) {
    return t('extensions.errDigestMismatch');
  }
  if (code.includes('already_exists') && (context === 'upgrade' || msg.toLowerCase().includes('candidate'))) {
    return t('extensions.errDuplicateCandidate');
  }
  if (code.includes('already_installed') || code.includes('already_exists')) {
    return t('extensions.errAlreadyInstalled');
  }
  return msg || t('common.requestFailed');
}
