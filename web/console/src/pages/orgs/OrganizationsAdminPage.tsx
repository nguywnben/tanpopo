import {useCallback, useEffect, useRef, useState, type FormEvent} from 'react';
import {ArrowRightLeft, Building2, Plus, RefreshCw, Trash2} from 'lucide-react';
import {api, listOrganizations} from '../../api/client';
import {MfaStepUpDialog, isStepUpError} from '../auth/MfaStepUp';
import {createOrganization, deleteOrganization, finalizeOrganizationErasure} from '../../api/managementClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {useRouter} from '../../router/RouterContext';
import {DataTable} from '../../ui/primitives/DataTable';
import {ConfirmDialog, Modal} from '../../ui/primitives/Overlays';
import {
  Banner,
  Button,
  SectionHeader,
  SelectField,
  StatusPill,
  Tabs,
  TextField,
  formatOperationalState,
  stateTone,
} from '../../ui/primitives';

type Role = components['schemas']['RbacRole'];
type Organization = components['schemas']['Organization'];
type ShredReceipt = components['schemas']['CryptoShredReceipt'];

function toSlug(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48);
}

export function OrganizationsAdminPage({
  roles,
  activeOrgId,
  multiOrgEnabled,
  onSelectOrg,
  onOrganizationsChanged,
  receipt: controlledReceipt,
  onReceiptChange,
}: {
  roles: Role[];
  activeOrgId: string;
  multiOrgEnabled: boolean;
  onSelectOrg: (orgId: string) => void;
  onOrganizationsChanged: () => void | Promise<void>;
  receipt?: ShredReceipt | null;
  onReceiptChange?: (receipt: ShredReceipt | null) => void;
}) {
  const {navigate} = useRouter();
  const {t, formatDateTime} = useI18n();
  const isOperator = roles.includes('OPERATOR');

  const [orgs, setOrgs] = useState<Organization[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [localReceipt, setLocalReceipt] = useState<ShredReceipt | null>(null);
  const receipt = controlledReceipt !== undefined ? controlledReceipt : localReceipt;
  const updateReceipt = useCallback(
    (next: ShredReceipt | null) => {
      setLocalReceipt(next);
      onReceiptChange?.(next);
    },
    [onReceiptChange],
  );

  const [createOpen, setCreateOpen] = useState(false);
  const [newName, setNewName] = useState('');
  const [newSlug, setNewSlug] = useState('');
  const [slugTouched, setSlugTouched] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<Organization | null>(null);
  const [enterprises, setEnterprises] = useState<components['schemas']['EnterpriseView'][]>([]);
  const [hierarchyLoaded, setHierarchyLoaded] = useState(false);
  const [entSlug, setEntSlug] = useState('');
  const [entName, setEntName] = useState('');
  const [orgUnits, setOrgUnits] = useState<components['schemas']['OrgUnitView'][]>([]);
  const [ouSlug, setOuSlug] = useState('');
  const [ouName, setOuName] = useState('');
  const [ouParentId, setOuParentId] = useState('');
  const [entLink, setEntLink] = useState('');
  const [stepUpOpen, setStepUpOpen] = useState(false);
  const stepUpRetryRef = useRef<(() => Promise<void>) | null>(null);
  const [shredReason, setShredReason] = useState('');

  const refresh = useCallback(async (clearError = true): Promise<Organization[]> => {
    setLoading(true);
    if (clearError) setError('');
    try {
      const items = await listOrganizations();
      setOrgs(items);
      return items;
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('common.requestFailed'));
      return [];
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    if (!isOperator) {
      setLoading(false);
      return;
    }
    void refresh();
  }, [isOperator, refresh]);

  async function handleCreate(event: FormEvent) {
    event.preventDefault();
    const name = newName.trim();
    const slug = (newSlug.trim() || toSlug(name));
    if (!name || !slug || busy) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const created = await createOrganization(name, slug);
      setCreateOpen(false);
      setNewName('');
      setNewSlug('');
      setSlugTouched(false);
      setNotice(t('orgs.createdNotice', {name: created.name, slug: created.slug}));
      await refresh();
      await onOrganizationsChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('common.requestFailed'));
    } finally {
      setBusy(false);
    }
  }

  const loadHierarchy = useCallback(async () => {
    const [entRes, ouRes] = await Promise.allSettled([
      api.GET('/admin/v1/enterprises'),
      activeOrgId ? api.GET('/admin/v1/org-units', {params: {query: {org_id: activeOrgId}}}) : Promise.reject(new Error('no active org')),
    ]);
    if (entRes.status === 'fulfilled' && entRes.value.response.ok && entRes.value.data) {
      setEnterprises(((entRes.value.data as {enterprises?: components['schemas']['EnterpriseView'][]}).enterprises ?? []) as components['schemas']['EnterpriseView'][]);
    }
    if (ouRes.status === 'fulfilled' && ouRes.value.response.ok && ouRes.value.data) {
      setOrgUnits(((ouRes.value.data as {org_units?: components['schemas']['OrgUnitView'][]}).org_units ?? []) as components['schemas']['OrgUnitView'][]);
    }
    setHierarchyLoaded(true);
  }, [activeOrgId]);

  useEffect(() => {
    if (isOperator) void loadHierarchy();
  }, [isOperator, loadHierarchy]);

  async function withStepUp(action: () => Promise<void>) {
    try {
      await action();
    } catch (cause) {
      if (isStepUpError(cause)) {
        stepUpRetryRef.current = action;
        setStepUpOpen(true);
        return;
      }
      throw cause;
    }
  }

  function hierarchyError(cause: unknown) {
    setError(cause instanceof Error ? cause.message : t('common.requestFailed'));
  }

  async function handleCreateEnterprise(event: FormEvent) {
    event.preventDefault();
    if (!entSlug.trim() || !entName.trim() || busy) return;
    setBusy(true);
    setError('');
    try {
      const result = await api.POST('/admin/v1/enterprises', {body: {slug: entSlug.trim(), display_name: entName.trim()}});
      if (!result.response.ok) throw new Error(t('common.requestFailed'));
      setEntSlug('');
      setEntName('');
      await loadHierarchy();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateOrgUnit(event: FormEvent) {
    event.preventDefault();
    if (!ouSlug.trim() || !ouName.trim() || busy) return;
    setBusy(true);
    setError('');
    try {
      const result = await api.POST('/admin/v1/org-units', {
        params: {query: {org_id: activeOrgId}},
        body: {
          slug: ouSlug.trim(),
          display_name: ouName.trim(),
          ...(ouParentId ? {parent_org_unit_id: ouParentId} : {}),
        },
      });
      if (!result.response.ok) throw new Error(t('common.requestFailed'));
      setOuSlug('');
      setOuName('');
      setOuParentId('');
      await loadHierarchy();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handlePatchOrgUnit(row: components['schemas']['OrgUnitView'], patch: {status?: 'ACTIVE' | 'SUSPENDED'}) {
    setBusy(true);
    setError('');
    try {
      const result = await api.PATCH('/admin/v1/org-units/{orgUnitId}', {
        params: {path: {orgUnitId: row.id}, query: {org_id: activeOrgId}},
        body: patch,
      });
      if (!result.response.ok) throw new Error(t('common.requestFailed'));
      await loadHierarchy();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteOrgUnit(row: components['schemas']['OrgUnitView']) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        const result = await api.DELETE('/admin/v1/org-units/{orgUnitId}', {
          params: {path: {orgUnitId: row.id}, query: {org_id: activeOrgId}},
        });
        if (!result.response.ok) throw new Error(t('common.requestFailed'));
      });
      await loadHierarchy();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handleSuspendOrg(org: Organization) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        const result = await api.POST('/admin/v1/organizations/{orgId}/suspend', {params: {path: {orgId: org.id}}});
        if (!result.response.ok) throw new Error(t('common.requestFailed'));
      });
      setNotice(t('orgs.orgSuspended'));
      await refresh();
      await onOrganizationsChanged();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handleResumeOrg(org: Organization) {
    setBusy(true);
    setError('');
    try {
      const result = await api.POST('/admin/v1/organizations/{orgId}/resume', {params: {path: {orgId: org.id}}});
      if (!result.response.ok) throw new Error(t('common.requestFailed'));
      setNotice(t('orgs.orgResumed'));
      await refresh();
      await onOrganizationsChanged();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handleLinkEnterprise() {
    if (!activeOrgId || busy) return;
    setBusy(true);
    setError('');
    try {
      const result = await api.PATCH('/admin/v1/organizations/{orgId}', {
        params: {path: {orgId: activeOrgId}},
        body: {enterprise_id: entLink || null},
      });
      if (!result.response.ok) throw new Error(t('common.requestFailed'));
      await refresh();
    } catch (cause) {
      hierarchyError(cause);
    } finally {
      setBusy(false);
    }
  }

  async function handleShredConfirm() {
    if (!deleteTarget || busy) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const res = await deleteOrganization(deleteTarget, deleteTarget.slug, shredReason.trim() || 'operator console erasure');
      const removedId = deleteTarget.id;
      setDeleteTarget(null);
      setShredReason('');
      const hasImmediateReceipt = 'destroyed_dek_id' in res && typeof res.destroyed_dek_id === 'string' && res.destroyed_dek_id.length > 0;
      if (hasImmediateReceipt) {
        updateReceipt(res);
      } else {
        updateReceipt(null);
        setNotice(t('state.PENDING_APPROVAL'));
      }
      const remaining = await refresh();
      await onOrganizationsChanged();
      const nextHealthy = remaining.find(item => item.status !== 'DELETING' && item.status !== 'PENDING_ERASURE') ?? remaining[0];
      if (hasImmediateReceipt && removedId === activeOrgId && nextHealthy) {
        onSelectOrg(nextHealthy.id);
      }
    } catch (cause) {
      setDeleteTarget(null);
      updateReceipt(null);
      setError(cause instanceof Error ? cause.message : t('common.requestFailed'));
      await refresh(false);
    } finally {
      setBusy(false);
    }
  }

  async function handleRetryFinalize(org: Organization) {
    if (busy) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const res = await finalizeOrganizationErasure(org.id);
      const hasImmediateReceipt = 'destroyed_dek_id' in res && typeof res.destroyed_dek_id === 'string' && res.destroyed_dek_id.length > 0;
      updateReceipt(hasImmediateReceipt ? res : null);
      const remaining = await refresh();
      await onOrganizationsChanged();
      const nextHealthy = remaining.find(item => item.status !== 'DELETING' && item.status !== 'PENDING_ERASURE') ?? remaining[0];
      if (hasImmediateReceipt && org.id === activeOrgId && nextHealthy) {
        onSelectOrg(nextHealthy.id);
      }
    } catch (cause) {
      updateReceipt(null);
      setError(cause instanceof Error ? cause.message : t('common.requestFailed'));
      await refresh(false);
    } finally {
      setBusy(false);
    }
  }

  if (!isOperator) {
    return (
      <Banner tone="danger" title={t('operations.restrictedTitle')}>
        {t('orgs.operatorRequired')}
      </Banner>
    );
  }

  const pendingErasureOrgs = orgs.filter(item => item.status === 'DELETING' || item.status === 'PENDING_ERASURE');

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('operations.title')}</h1>
          <p className="tp-page-subtitle">{t('orgs.subtitle')}</p>
        </div>
        <div className="tp-page-actions">
          <Button variant="secondary" size="sm" onClick={() => void refresh()}>
            <RefreshCw size={14} aria-hidden="true" />
            <span>{t('common.refresh')}</span>
          </Button>
          <Button
            variant="primary"
            size="sm"
            disabled={!multiOrgEnabled}
            onClick={() => {
              setNewName('');
              setNewSlug('');
              setSlugTouched(false);
              setError('');
              setCreateOpen(true);
            }}
          >
            <Plus size={14} aria-hidden="true" />
            <span>{t('orgs.createOrg')}</span>
          </Button>
        </div>
      </div>

      <Tabs
        label={t('operations.tabsLabel')}
        activeId="organizations"
        onSelect={id => {
          if (id === 'backups') navigate('/ops/backups');
          else if (id === 'upgrades') navigate('/ops/upgrades');
          else if (id === 'webhooks') navigate('/settings/residency-retention');
          else if (id === 'health') navigate('/ops/health');
          else navigate('/ops/organizations');
        }}
        items={[
          {id: 'health', label: t('operations.tabHealth')},
          {id: 'backups', label: t('operations.tabBackups')},
          {id: 'upgrades', label: t('operations.tabUpgrades')},
          {id: 'organizations', label: t('orgs.tabTitle'), count: orgs.length},
          {id: 'webhooks', label: t('operations.tabWebhooks')},
        ]}
      />

      {!multiOrgEnabled ? (
        <Banner tone="warn" title={t('orgs.disabledTitle')}>
          {t('orgs.disabledDesc')}
        </Banner>
      ) : null}

      {pendingErasureOrgs.length > 0 ? (
        <Banner tone="warn" title={t('orgs.deletingBannerTitle')}>
          {t('orgs.deletingBannerDesc', {count: String(pendingErasureOrgs.length)})}
        </Banner>
      ) : null}

      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}
      {receipt ? (
        <Banner tone="ok" title={t('orgs.shredReceiptTitle')}>
          {t('orgs.shredReceiptDesc', {
            dek: receipt.destroyed_dek_id,
            keys: String(receipt.revoked_virtual_keys_count),
          })}
        </Banner>
      ) : null}

      <section className="tp-stack" aria-label={t('orgs.directoryTitle')}>
        <SectionHeader title={t('orgs.directoryTitle')} count={orgs.length} />

        <DataTable
          ariaLabel={t('orgs.tableAria')}
          rows={orgs}
          loading={loading}
          rowKey={org => org.id}
          emptyTitle={t('orgs.emptyTitle')}
          emptyDescription={t('orgs.emptyDesc')}
          columns={[
            {
              id: 'name',
              header: t('orgs.colName'),
              primary: true,
              render: org => {
                const deleting = org.status === 'DELETING' || org.status === 'PENDING_ERASURE';
                return (
                  <div className="tp-stack-sm">
                    <div className="tp-row">
                      <Building2 size={14} aria-hidden="true" />
                      <span style={{fontWeight: 600}}>{org.name}</span>
                      {deleting ? (
                        <StatusPill tone="danger" label={t('orgs.statusDeleting')} />
                      ) : org.id === activeOrgId ? (
                        <StatusPill tone="ok" label={t('orgs.activeLabel')} />
                      ) : null}
                    </div>
                    <span className="mono tp-muted">{org.slug} · {org.id}</span>
                  </div>
                );
              },
            },
            {
              id: 'lifecycle',
              header: t('common.state'),
              render: org => {
                const orgStatus = org.status ?? 'ACTIVE';
                const deleting = orgStatus === 'DELETING' || orgStatus === 'PENDING_ERASURE';
                return (
                  <StatusPill
                    tone={deleting ? 'danger' : stateTone(orgStatus)}
                    label={deleting ? t('orgs.statusDeleting') : formatOperationalState(orgStatus)}
                  />
                );
              },
            },
            {
              id: 'trust',
              header: t('orgs.colTrust'),
              render: org => <StatusPill tone="neutral" label={formatOperationalState(org.min_plugin_trust)} />,
            },
            {
              id: 'status',
              header: t('orgs.colFourEyes'),
              render: org => (
                <StatusPill
                  tone={stateTone(org.four_eyes_enabled ? 'ENABLED' : 'DISABLED')}
                  label={formatOperationalState(org.four_eyes_enabled ? 'ENABLED' : 'DISABLED')}
                />
              ),
            },
            {
              id: 'created',
              header: t('common.created'),
              hideOnMobile: true,
              render: org => <span className="mono tp-muted">{formatDateTime(org.created_at)}</span>,
            },
            {
              id: 'actions',
              header: t('common.actions'),
              render: org => {
                const deleting = org.status === 'DELETING' || org.status === 'PENDING_ERASURE';
                return (
                  <div className="tp-row">
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={deleting || org.id === activeOrgId || !multiOrgEnabled}
                      onClick={() => onSelectOrg(org.id)}
                    >
                      <ArrowRightLeft size={14} aria-hidden="true" />
                      <span>{t('orgs.switchAction')}</span>
                    </Button>
                    {deleting ? (
                      <Button
                        variant="danger"
                        size="sm"
                        disabled={busy}
                        onClick={() => void handleRetryFinalize(org)}
                      >
                        <RefreshCw size={14} aria-hidden="true" />
                        <span>{t('orgs.retryFinalizeAction')}</span>
                      </Button>
                    ) : org.status === 'SUSPENDED' ? (
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={busy}
                        onClick={() => void handleResumeOrg(org)}
                      >
                        <span>{t('orgs.resumeOrg')}</span>
                      </Button>
                    ) : (
                      <>
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy}
                          onClick={() => void handleSuspendOrg(org)}
                        >
                          <span>{t('orgs.suspendOrg')}</span>
                        </Button>
                        <Button
                          variant="danger"
                          size="sm"
                          disabled={orgs.length <= 1 || busy}
                        onClick={() => {
                          setShredReason('');
                          setDeleteTarget(org);
                        }}
                      >
                        <Trash2 size={14} aria-hidden="true" />
                          <span>{t('orgs.shredAction')}</span>
                        </Button>
                      </>
                    )}
                  </div>
                );
              },
            },
          ]}
        />
      </section>

      {hierarchyLoaded ? (
      <>
      <section className="tp-section" aria-label={t('orgs.enterprisesTitle')}>
        <SectionHeader title={t('orgs.enterprisesTitle')} count={enterprises.length} />
        {enterprises.length === 0 ? <p className="tp-muted">{t('orgs.noEnterprises')}</p> : null}
        <DataTable
          ariaLabel={t('orgs.enterprisesTitle')}
          rows={enterprises}
          rowKey={row => row.id}
          emptyTitle={t('orgs.enterprisesTitle')}
          columns={[
            {id: 'name', header: t('common.name'), primary: true, width: '40%', render: row => <span style={{fontWeight: 600}}>{row.display_name}</span>},
            {id: 'slug', header: t('orgs.enterpriseSlug'), width: '30%', render: row => <span className="mono">{row.slug}</span>},
            {id: 'status', header: t('common.state'), width: '30%', render: row => <StatusPill tone={stateTone(row.status)} label={formatOperationalState(row.status)} />},
          ]}
        />
        <form className="tp-stack-sm" onSubmit={handleCreateEnterprise}>
          <TextField label={t('orgs.enterpriseSlug')} required value={entSlug} disabled={busy} onChange={event => setEntSlug(event.target.value)} />
          <TextField label={t('orgs.enterpriseName')} required value={entName} disabled={busy} onChange={event => setEntName(event.target.value)} />
          <Button type="submit" variant="primary" size="sm" loading={busy} disabled={!entSlug.trim() || !entName.trim()}>{t('orgs.createEnterprise')}</Button>
        </form>
      </section>

      <section className="tp-section" aria-label={t('orgs.orgUnitsTitle')}>
        <SectionHeader title={t('orgs.orgUnitsTitle')} count={orgUnits.length} />
        <p className="tp-muted">{t('orgs.orgUnitsSubtitle')}</p>
        <DataTable
          ariaLabel={t('orgs.orgUnitsTitle')}
          rows={orgUnits}
          rowKey={row => row.id}
          emptyTitle={t('orgs.orgUnitsTitle')}
          columns={[
            {id: 'path', header: t('orgs.unitName'), primary: true, width: '42%', render: row => <span className="mono">{row.materialized_path}</span>},
            {id: 'name', header: t('common.name'), width: '24%', render: row => row.display_name},
            {id: 'status', header: t('common.state'), width: '14%', render: row => <StatusPill tone={stateTone(row.status)} label={formatOperationalState(row.status)} />},
            {
              id: 'actions',
              header: t('common.actions'),
              width: '20%',
              render: row => (
                <span className="tp-row">
                  {row.status === 'SUSPENDED' ? (
                    <Button variant="secondary" size="sm" disabled={busy} onClick={() => void handlePatchOrgUnit(row, {status: 'ACTIVE'})}>{t('orgs.resumeOrg')}</Button>
                  ) : (
                    <Button variant="secondary" size="sm" disabled={busy} onClick={() => void handlePatchOrgUnit(row, {status: 'SUSPENDED'})}>{t('orgs.suspendOrg')}</Button>
                  )}
                  <Button variant="danger" size="sm" disabled={busy} onClick={() => void handleDeleteOrgUnit(row)}>{t('orgs.shredAction')}</Button>
                </span>
              ),
            },
          ]}
        />
        <form className="tp-stack-sm" onSubmit={handleCreateOrgUnit}>
          <TextField label={t('orgs.unitSlug')} required value={ouSlug} disabled={busy} onChange={event => setOuSlug(event.target.value)} />
          <TextField label={t('orgs.unitName')} required value={ouName} disabled={busy} onChange={event => setOuName(event.target.value)} />
          <SelectField
            label={t('orgs.parentUnit')}
            value={ouParentId}
            disabled={busy}
            onChange={next => setOuParentId(next)}
            options={[
              {value: '', label: t('orgs.rootUnit')},
              ...orgUnits.map(unit => ({value: unit.id, label: unit.materialized_path})),
            ]}
          />
          <Button type="submit" variant="primary" size="sm" loading={busy} disabled={!ouSlug.trim() || !ouName.trim()}>{t('orgs.createOrgUnit')}</Button>
        </form>
        <form className="tp-stack-sm" onSubmit={event => { event.preventDefault(); void handleLinkEnterprise(); }}>
          <SelectField
            label={t('orgs.linkEnterprise')}
            value={entLink}
            disabled={busy}
            onChange={next => setEntLink(next)}
            options={[
              {value: '', label: t('orgs.noEnterprise')},
              ...enterprises.map(ent => ({value: ent.id, label: ent.display_name})),
            ]}
          />
          <Button type="submit" variant="secondary" size="sm" loading={busy}>{t('orgs.linkEnterprise')}</Button>
        </form>
      </section>
      </>
      ) : null}

      <MfaStepUpDialog
        open={stepUpOpen}
        onClose={() => { setStepUpOpen(false); stepUpRetryRef.current = null; }}
        onVerified={() => {
          setStepUpOpen(false);
          const retry = stepUpRetryRef.current;
          stepUpRetryRef.current = null;
          if (retry) void retry().catch(hierarchyError);
        }}
      />

      <Modal
        open={createOpen}
        onClose={() => !busy && setCreateOpen(false)}
        title={t('orgs.createOrg')}
        subtitle={t('orgs.createSubtitle')}
        footer={
          <>
            <Button variant="secondary" disabled={busy} onClick={() => setCreateOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="create-org-form"
              loading={busy}
              disabled={!newName.trim()}
            >
              {t('orgs.createOrg')}
            </Button>
          </>
        }
      >
        <form id="create-org-form" className="tp-stack" onSubmit={e => void handleCreate(e)}>
          <TextField
            label={t('orgs.nameLabel')}
            value={newName}
            disabled={busy}
            required
            onChange={event => {
              const val = event.target.value;
              setNewName(val);
              if (!slugTouched) setNewSlug(toSlug(val));
            }}
          />
          <TextField
            label={t('orgs.slugLabel')}
            value={newSlug}
            disabled={busy}
            required
            onChange={event => {
              setSlugTouched(true);
              setNewSlug(event.target.value);
            }}
          />
        </form>
      </Modal>

      <ConfirmDialog
        open={deleteTarget !== null}
        onClose={() => !busy && setDeleteTarget(null)}
        title={t('orgs.shredTitle')}
        description={t('orgs.shredDesc', {name: deleteTarget?.name ?? ''})}
        confirmLabel={t('orgs.shredAction')}
        confirmVariant="danger"
        requireMatch={deleteTarget?.slug}
        busy={busy}
        onConfirm={() => void handleShredConfirm()}
      >
        <TextField
          label={t('orgs.shredReasonLabel')}
          value={shredReason}
          disabled={busy}
          onChange={event => setShredReason(event.target.value)}
        />
      </ConfirmDialog>
    </div>
  );
}
