import {useCallback, useEffect, useRef, useState} from 'react';
import {CheckCircle2, ShieldAlert, ShieldCheck} from 'lucide-react';
import {
  clearKillSwitch,
  createGuardrailConnector,
  decideApproval,
  deleteGuardrailConnector,
  getKillSwitchBlastRadius,
  listAuditEvents,
  listGuardrailConnectors,
  listGuardrailTemplates,
  listKillSwitches,
  listPendingApprovals,
  listSecurityIncidents,
  probeGuardrailConnector,
  testGuardrail,
  triggerKillSwitch,
  updateGuardrailConnector,
  verifyAuditHashChain,
  approveLegalHold,
  approveLegalHoldRelease,
  archiveLegalHoldRecord,
  createLegalHold,
  erasePrivacySubject,
  exportDebugCapsule,
  initiateLegalHoldRelease,
  listDebugCapsules,
  listLegalHolds,
  registerCapsuleRecipientKey,
  renewLegalHoldReview,
  shredDebugCapsule,
  type CapsuleKEMSuite,
  type GuardrailConnector,
  type HpkeDebugCapsule,
  type LegalHold,
  type LegalHoldCreateBody,
} from '../../api/managementClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {useRouter} from '../../router/RouterContext';
import {PermissionBoundary} from '../../ui/patterns';
import {Switch} from '../../ui/primitives/canonical';
import {DataTable} from '../../ui/primitives/DataTable';
import {ConfirmDialog, Drawer} from '../../ui/primitives/Overlays';
import {
  Banner,
  Button,
  CheckboxField,
  CodeBlock,
  EmptyState,
  KeyValueList,
  SectionHeader,
  SelectField,
  StatusPill,
  Tabs,
  TextField,
  formatLabel,
} from '../../ui/primitives';

type Role = components['schemas']['RbacRole'];
type TargetLevel = components['schemas']['KillSwitchTriggerRequest']['target_level'];
type AuditEvent = components['schemas']['AuditEventResource'];
type KillSwitch = components['schemas']['KillSwitchResource'];
type Approval = components['schemas']['ApprovalRequestResource'];
type CapsuleExport = components['schemas']['HpkeDebugCapsuleExportView'];

const securityRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER'];
const approvalRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER'];

export function SecurityPage({pathname, roles}: {pathname: string; roles: Role[]}) {
  const {navigate} = useRouter();
  const {t, formatNumber, formatDateTime, formatTime} = useI18n();
  // TP-IMP-0077: guardrails has no dedicated shell route alias yet, so
  // the tab is client-state selected over the audit-log alias.
  const [tabOverride, setTabOverride] = useState<string | null>(null);
  const activeTab =
    tabOverride ??
    (pathname.startsWith('/security/audit-log')
      ? 'audit'
      : pathname.startsWith('/security/kill-switches')
        ? 'kill-switches'
        : 'approvals');

  const [approvals, setApprovals] = useState<Approval[]>([]);
  const [killSwitches, setKillSwitches] = useState<KillSwitch[]>([]);
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [nextAuditCursor, setNextAuditCursor] = useState<string | undefined>();
  const [actionFilter, setActionFilter] = useState('');
  const [verifyBanner, setVerifyBanner] = useState<{ok: boolean; text: string} | null>(null);
  const [inspectedEvent, setInspectedEvent] = useState<AuditEvent | null>(null);

  const [triggerOpen, setTriggerOpen] = useState(false);
  const [level, setLevel] = useState<TargetLevel>('PROJECT');
  const [targetId, setTargetId] = useState('');
  const [reason, setReason] = useState('');
  const [confirmSlug, setConfirmSlug] = useState('');
  const [abortStreams, setAbortStreams] = useState(true);
  const [blastRadius, setBlastRadius] = useState<{organizations: string[]; projects: string[]; virtual_keys: string[]; connections: string[]} | null>(null);
  const [confirmTriggerOpen, setConfirmTriggerOpen] = useState(false);

  const [clearTarget, setClearTarget] = useState<KillSwitch | null>(null);
  const [clearReason, setClearReason] = useState('');

  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const genRef = useRef(0);

  // TP-IMP-0077 guardrails tab state (FEAT-054..057/136).
  const [guardrailTemplates, setGuardrailTemplates] = useState<{id: string; class: string; categories: string[]}[]>([]);
  const [guardrailConnectors, setGuardrailConnectors] = useState<GuardrailConnector[]>([]);
  const [guardrailIncidents, setGuardrailIncidents] = useState<{id: string; actor_id: string; event_type: string; code: string; created_at_ms: number}[]>([]);
  const [guardrailDenied, setGuardrailDenied] = useState(false);
  const [guardrailError, setGuardrailError] = useState('');
  const [guardrailLoading, setGuardrailLoading] = useState(false);
  const [testText, setTestText] = useState('');
  const [testStage, setTestStage] = useState('');
  const [testTokenize, setTestTokenize] = useState(false);
  const [testBusy, setTestBusy] = useState(false);
  const [testResult, setTestResult] = useState<{blocked: boolean; code?: string; tokenized_text?: string; findings: {category: string; class: string; byte_start: number; byte_end: number; digest_sha256: string}[]} | null>(null);
  const [connectorBusyId, setConnectorBusyId] = useState('');

  // TP-IMP-0078 privacy + legal-holds tab state (FEAT-134/135/137).
  const [capsules, setCapsules] = useState<HpkeDebugCapsule[]>([]);
  const [legalHolds, setLegalHolds] = useState<LegalHold[]>([]);
  const [privacyDenied, setPrivacyDenied] = useState(false);
  const [privacyError, setPrivacyError] = useState('');
  const [privacyLoading, setPrivacyLoading] = useState(false);
  const [privacyBusy, setPrivacyBusy] = useState(false);
  const [recipientKeyId, setRecipientKeyId] = useState('');
  const [recipientSuite, setRecipientSuite] = useState<CapsuleKEMSuite>('DHKEM_P256_HKDF_SHA256');
  const [recipientPubKey, setRecipientPubKey] = useState('');
  const [exportText, setExportText] = useState<CapsuleExport | null>(null);
  const [subjectRef, setSubjectRef] = useState('');
  const [eraseConfirmSlug, setEraseConfirmSlug] = useState('');
  const [eraseOpen, setEraseOpen] = useState(false);
  const [holdExternalRef, setHoldExternalRef] = useState('');
  const [holdCitation, setHoldCitation] = useState('');
  const [holdCustodians, setHoldCustodians] = useState('');
  const [holdProjects, setHoldProjects] = useState('');
  const [holdClasses, setHoldClasses] = useState('DEBUG_CAPSULES,TRACE_METADATA');
  const [holdWindowFrom, setHoldWindowFrom] = useState('');
  const [holdWindowTo, setHoldWindowTo] = useState('');
  const [holdReviewDue, setHoldReviewDue] = useState('');
  const [holdEnforcement, setHoldEnforcement] = useState<'ASYNC_VERIFIED' | 'FAIL_CLOSED_STRICT'>('FAIL_CLOSED_STRICT');
  const [holdBackend, setHoldBackend] = useState<'CLOUD_OBJECT_LOCK_COMPLIANCE' | 'CLOUD_OBJECT_LOCK_GOVERNANCE' | 'LOCAL_SEALED_HASH_CHAIN'>('LOCAL_SEALED_HASH_CHAIN');
  const [holdSuite, setHoldSuite] = useState<CapsuleKEMSuite>('DHKEM_P256_HKDF_SHA256');
  const [holdMatterPubKey, setHoldMatterPubKey] = useState('');
  const [holdMatterKeyId, setHoldMatterKeyId] = useState('');
  const [holdBusyId, setHoldBusyId] = useState('');
  const [renewDueMs, setRenewDueMs] = useState('');
  const [archiveMatterId, setArchiveMatterId] = useState('');
  const [archiveRecord, setArchiveRecord] = useState('');

  const authorized = roles.some(r => securityRoles.includes(r));
  const canReviewApprovals = roles.some(r => approvalRoles.includes(r));
  const requiresSlug = level === 'PROJECT';

  const levelLabel = (lvl: string) => {
    const key = `security.level.${lvl}`;
    const val = t(key);
    return val === key ? formatLabel(lvl) : val;
  };

  const refresh = useCallback(async () => {
    const gen = ++genRef.current;
    if (!authorized) {
      setEvents([]);
      setNextAuditCursor(undefined);
      setKillSwitches([]);
      setApprovals([]);
      setError('');
      setLoading(false);
      return;
    }
    setLoading(true);
    setError('');
    try {
      const [auditPage, switches, pending] = await Promise.all([
        listAuditEvents(actionFilter),
        listKillSwitches(),
        canReviewApprovals ? listPendingApprovals() : Promise.resolve([]),
      ]);
      if (gen !== genRef.current) return;
      setEvents(auditPage.data);
      setNextAuditCursor(auditPage.nextCursor);
      setKillSwitches(switches);
      setApprovals(pending);
    } catch (cause) {
      if (gen === genRef.current) {
        if (isForbiddenError(cause)) {
          setEvents([]);
          setNextAuditCursor(undefined);
          setKillSwitches([]);
          setApprovals([]);
        }
        setError(errText(cause, t));
      }
    } finally {
      if (gen === genRef.current) setLoading(false);
    }
  }, [authorized, activeTab, actionFilter, canReviewApprovals, t]);

  useEffect(() => { void refresh(); }, [refresh]);

  const loadGuardrails = useCallback(async () => {
    setGuardrailLoading(true);
    setGuardrailError('');
    setGuardrailDenied(false);
    try {
      const [tpl, conns, incs] = await Promise.all([
        listGuardrailTemplates(),
        listGuardrailConnectors(),
        listSecurityIncidents(),
      ]);
      setGuardrailTemplates((tpl.templates ?? []) as typeof guardrailTemplates);
      setGuardrailConnectors((conns.connectors ?? []) as GuardrailConnector[]);
      setGuardrailIncidents((incs.incidents ?? []) as typeof guardrailIncidents);
    } catch (cause) {
      if (isForbiddenError(cause)) setGuardrailDenied(true);
      else setGuardrailError(errText(cause, t));
    } finally {
      setGuardrailLoading(false);
    }
  }, [t]);

  useEffect(() => {
    if (activeTab === 'guardrails' && authorized) void loadGuardrails();
  }, [activeTab, authorized, loadGuardrails]);

  async function handleGuardrailTestRun() {
    setTestBusy(true);
    setGuardrailError('');
    try {
      const res = await testGuardrail({text: testText, stage: testStage as '' | 'mcp_tool_result', tokenize: testTokenize});
      setTestResult(res as typeof testResult);
    } catch (cause) {
      if (isForbiddenError(cause)) setGuardrailDenied(true);
      else setGuardrailError(errText(cause, t));
    } finally {
      setTestBusy(false);
    }
  }

  async function handleConnectorToggle(conn: GuardrailConnector, enabled: boolean) {
    setConnectorBusyId(conn.id);
    setGuardrailError('');
    try {
      await updateGuardrailConnector(conn.id, {...conn, enabled});
      setGuardrailConnectors(rows => rows.map(r => (r.id === conn.id ? {...r, enabled} : r)));
    } catch (cause) {
      if (isForbiddenError(cause)) setGuardrailDenied(true);
      else setGuardrailError(errText(cause, t));
    } finally {
      setConnectorBusyId('');
    }
  }

  async function handleConnectorProbe(conn: GuardrailConnector) {
    setConnectorBusyId(conn.id);
    setGuardrailError('');
    try {
      const res = await probeGuardrailConnector(conn.id);
      setNotice(`${conn.id}: ${res.reachable ? t('security.guardrails.reachable') : t('security.guardrails.unreachable')}`);
    } catch (cause) {
      if (isForbiddenError(cause)) setGuardrailDenied(true);
      else setGuardrailError(errText(cause, t));
    } finally {
      setConnectorBusyId('');
    }
  }

  async function handleConnectorAdd() {
    const id = `sidecar-${Date.now()}`;
    setConnectorBusyId(id);
    setGuardrailError('');
    try {
      await createGuardrailConnector({id, kind: 'ONNX_GLINER_SIDECAR', license_allows_use: true, enabled: true, multi_region: false, baa_covered: false, upstream_zdr_verified: false});
      await loadGuardrails();
    } catch (cause) {
      if (isForbiddenError(cause)) setGuardrailDenied(true);
      else setGuardrailError(errText(cause, t));
    } finally {
      setConnectorBusyId('');
    }
  }

  async function handleConnectorDelete(conn: GuardrailConnector) {
    setConnectorBusyId(conn.id);
    setGuardrailError('');
    try {
      await deleteGuardrailConnector(conn.id);
      setGuardrailConnectors(rows => rows.filter(r => r.id !== conn.id));
    } catch (cause) {
      if (isForbiddenError(cause)) setGuardrailDenied(true);
      else setGuardrailError(errText(cause, t));
    } finally {
      setConnectorBusyId('');
    }
  }

  // TP-IMP-0078 privacy/legal-holds loaders and actions.
  const loadPrivacy = useCallback(async () => {
    setPrivacyLoading(true);
    setPrivacyError('');
    setPrivacyDenied(false);
    try {
      const [caps, holds] = await Promise.all([listDebugCapsules(undefined), listLegalHolds(undefined)]);
      setCapsules(caps.capsules ?? []);
      setLegalHolds(holds.legal_holds ?? []);
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    } finally {
      setPrivacyLoading(false);
    }
  }, [t]);

  useEffect(() => {
    if ((activeTab === 'privacy' || activeTab === 'legal-holds') && authorized) void loadPrivacy();
  }, [activeTab, authorized, loadPrivacy]);

  async function handleRegisterRecipient() {
    setPrivacyBusy(true);
    setPrivacyError('');
    try {
      await registerCapsuleRecipientKey(undefined, {key_id: recipientKeyId, kem_suite: recipientSuite, public_key_b64: recipientPubKey});
      setNotice(t('security.privacy.recipientRegistered'));
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    } finally {
      setPrivacyBusy(false);
    }
  }

  async function handleCapsuleExport(cap: HpkeDebugCapsule) {
    setPrivacyError('');
    try {
      const exported = await exportDebugCapsule(undefined, cap.project_id ?? '', cap.id ?? '');
      setExportText(exported);
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    }
  }

  async function handleCapsuleShred(cap: HpkeDebugCapsule) {
    setPrivacyError('');
    try {
      await shredDebugCapsule(undefined, cap.project_id ?? '', cap.id ?? '');
      setCapsules(rows => rows.filter(r => r.id !== cap.id));
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    }
  }

  async function handleEraseSubject() {
    setPrivacyBusy(true);
    setPrivacyError('');
    try {
      const result = await erasePrivacySubject(undefined, subjectRef);
      const deferred = (result.deferred ?? []).length;
      setNotice(deferred > 0 ? t('security.privacy.deferredNotice') : t('security.privacy.erasedNotice'));
      setEraseOpen(false);
      setEraseConfirmSlug('');
      await loadPrivacy();
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    } finally {
      setPrivacyBusy(false);
    }
  }

  function csvList(value: string): string[] {
    return value.split(',').map(v => v.trim()).filter(Boolean);
  }

  async function handleHoldCreate() {
    setPrivacyBusy(true);
    setPrivacyError('');
    try {
      await createLegalHold(undefined, {
        matter_external_ref: holdExternalRef,
        legal_citation_note: holdCitation,
        custodian_pseudonyms: csvList(holdCustodians),
        scoped_project_ids: csvList(holdProjects),
        scoped_record_classes: csvList(holdClasses) as LegalHoldCreateBody['scoped_record_classes'],
        window_from_ms: Number(holdWindowFrom),
        window_to_ms: Number(holdWindowTo),
        periodic_review_due_at_ms: Number(holdReviewDue),
        enforcement_mode: holdEnforcement,
        worm_backend_mode: holdBackend,
        hpke_kem_suite: holdSuite,
        matter_hpke_public_key_b64: holdMatterPubKey,
        matter_hpke_key_id: holdMatterKeyId,
      });
      setNotice(t('security.legalholds.createdNotice'));
      await loadPrivacy();
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    } finally {
      setPrivacyBusy(false);
    }
  }

  async function handleHoldAction(hold: LegalHold, action: 'approve' | 'initiate' | 'approveRelease' | 'renew') {
    setHoldBusyId(hold.id ?? '');
    setPrivacyError('');
    try {
      if (action === 'approve') await approveLegalHold(undefined, hold.id ?? '', 'PROPOSED_SCOPED');
      else if (action === 'initiate') await initiateLegalHoldRelease(undefined, hold.id ?? '', hold.state ?? '');
      else if (action === 'approveRelease') await approveLegalHoldRelease(undefined, hold.id ?? '', 'RELEASE_PENDING_SECOND_APPROVER');
      else await renewLegalHoldReview(undefined, hold.id ?? '', 'PERIODIC_REVIEW_DUE', Number(renewDueMs));
      await loadPrivacy();
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    } finally {
      setHoldBusyId('');
    }
  }

  async function handleHoldArchive() {
    setPrivacyBusy(true);
    setPrivacyError('');
    try {
      const receipt = await archiveLegalHoldRecord(undefined, archiveMatterId, archiveRecord);
      setNotice(t('security.legalholds.archivedNotice', {seq: receipt.seq}));
      setArchiveRecord('');
    } catch (cause) {
      if (isForbiddenError(cause)) setPrivacyDenied(true);
      else setPrivacyError(errText(cause, t));
    } finally {
      setPrivacyBusy(false);
    }
  }

  async function loadMoreAudit() {
    if (!nextAuditCursor || loadingMore) return;
    const gen = genRef.current;
    setLoadingMore(true);
    try {
      const page = await listAuditEvents(actionFilter, nextAuditCursor);
      if (gen !== genRef.current) return;
      setEvents(curr => [...curr, ...page.data]);
      setNextAuditCursor(page.nextCursor);
    } catch (cause) {
      if (gen === genRef.current) setError(errText(cause, t));
    } finally {
      if (gen === genRef.current) setLoadingMore(false);
    }
  }

  async function handleApprovalDecision(item: Approval, decision: 'APPROVE' | 'REJECT') {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await decideApproval(item, decision, `Reviewed (${decision.toLowerCase()}) in Tanpopo Console.`);
      await refresh();
      setNotice(decision === 'APPROVE' ? t('security.approvalApproved') : t('security.approvalRejected'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handlePreviewBlast() {
    if (!targetId.trim()) { setBlastRadius(null); return; }
    setError('');
    try {
      setBlastRadius(await getKillSwitchBlastRadius(level as 'PROJECT' | 'VIRTUAL_KEY' | 'EXTENSION' | 'PROVIDER_CONNECTION', targetId.trim()));
    } catch (cause) {
      setBlastRadius(null);
      setError(t('security.blastUnavailable', {error: errText(cause, t)}));
    }
  }

  async function handleConfirmTrigger() {
    setConfirmTriggerOpen(false);
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const result = await triggerKillSwitch({
        target_level: level,
        target_id: targetId.trim(),
        confirm_slug: confirmSlug.trim(),
        abort_active_streams: abortStreams,
        reason: reason.trim(),
      });
      setTriggerOpen(false);
      setTargetId('');
      setReason('');
      setConfirmSlug('');
      setBlastRadius(null);
      await refresh();
      setNotice(
        t('security.killSwitchActivated', {
          epoch: formatNumber(result.config_epoch),
          entities: formatNumber(result.affected_entities_count),
          streams: formatNumber(result.severed_streams_count),
        }),
      );
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleConfirmClear() {
    if (!clearTarget || clearReason.trim().length < 5) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await clearKillSwitch(clearTarget, clearReason.trim());
      setClearTarget(null);
      setClearReason('');
      await refresh();
      setNotice(t('security.killSwitchCleared'));
    } catch (cause) {
      setClearTarget(null);
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleVerifyChain() {
    setBusy(true);
    setError('');
    try {
      const res = await verifyAuditHashChain();
      setVerifyBanner({
        ok: res.intact,
        text: res.intact
          ? t('security.chainIntact', {count: formatNumber(res.checked_events_count)})
          : t('security.chainBroken', {seq: res.first_broken_seq_no ?? t('common.unknown')}),
      });
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  if (!authorized) {
    return <Banner tone="danger" title={t('common.accessRestricted')}>{t('security.restrictedDesc')}</Banner>;
  }

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('security.title')}</h1>
          <p className="tp-page-subtitle">{t('security.subtitle')}</p>
        </div>
        <div className="tp-page-actions">
          <Button variant="danger" size="sm" onClick={() => setTriggerOpen(true)}>
            <ShieldAlert size={14} aria-hidden="true" />
            <span>{t('security.triggerKillSwitch')}</span>
          </Button>
        </div>
      </div>

      <Tabs
        label={t('security.tabsLabel')}
        activeId={activeTab}
        onSelect={id => {
          if (id === 'guardrails' || id === 'privacy' || id === 'legal-holds') {
            setTabOverride(id);
            navigate('/security/audit-log');
          } else {
            setTabOverride(null);
            if (id === 'kill-switches') navigate('/security/kill-switches');
            else if (id === 'audit') navigate('/security/audit-log');
            else navigate('/security/approvals');
          }
        }}
        items={[
          {id: 'approvals', label: t('security.tabApprovals'), count: approvals.length},
          {id: 'kill-switches', label: t('security.tabKillSwitches'), count: killSwitches.length},
          {id: 'audit', label: t('security.tabAudit')},
          {id: 'guardrails', label: t('security.tabGuardrails'), count: guardrailIncidents.length || undefined},
          {id: 'privacy', label: t('security.tabPrivacy'), count: capsules.length || undefined},
          {id: 'legal-holds', label: t('security.tabLegalHolds'), count: legalHolds.length || undefined},
        ]}
      />

      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}

      {activeTab === 'approvals' ? (
        <section className="tp-section">
          <SectionHeader title={t('security.pendingApprovals')} count={approvals.length} />
          {!canReviewApprovals ? (
            <Banner tone="info">{t('security.approvalsRoleHint')}</Banner>
          ) : loading && approvals.length === 0 ? (
            <p className="tp-muted" role="status">{t('security.loadingApprovals')}</p>
          ) : approvals.length === 0 ? (
            <EmptyState
              title={t('security.queueClearTitle')}
              description={t('security.queueClearDesc')}
            />
          ) : (
            <ul className="tp-list">
              {approvals.map(item => (
                <li key={item.id} className="tp-list-item" style={{flexDirection: 'column', alignItems: 'stretch'}}>
                  <div className="tp-row" style={{justifyContent: 'space-between'}}>
                    <div className="tp-row">
                      <StatusPill
                        tone={item.schema_drift_locked ? 'danger' : 'warn'}
                        label={item.schema_drift_locked ? t('security.schemaDriftLocked') : formatLabel(item.action_kind)}
                      />
                      <span className="mono" style={{fontWeight: 600}}>{item.requested_by}</span>
                    </div>
                    <span className="tp-muted num">{t('security.expiresAt', {time: formatDateTime(item.expires_at)})}</span>
                  </div>

                  {item.schema_drift_locked ? (
                    <Banner tone="danger">{t('security.schemaDriftBanner')}</Banner>
                  ) : null}

                  <CodeBlock
                    title={t('security.argPreviewTitle')}
                    code={item.payload_preview_json ?? t('security.noArgPreview')}
                  />

                  <div className="tp-row" style={{justifyContent: 'space-between'}}>
                    <span className="mono tp-muted">{t('security.bindingHash', {hash: item.approval_binding_hash})}</span>
                    <div className="tp-row">
                      <Button variant="danger-outline" size="sm" disabled={busy} onClick={() => void handleApprovalDecision(item, 'REJECT')}>
                        {t('security.reject')}
                      </Button>
                      <Button variant="primary" size="sm" disabled={busy || item.schema_drift_locked} onClick={() => void handleApprovalDecision(item, 'APPROVE')}>
                        {t('security.approve')}
                      </Button>
                    </div>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>
      ) : null}

      {activeTab === 'kill-switches' ? (
        <section className="tp-section">
          <SectionHeader title={t('security.activeSwitches')} count={killSwitches.length} />
          <DataTable
            ariaLabel={t('security.activeSwitches')}
            loading={loading}
            rows={killSwitches}
            rowKey={row => row.id}
            emptyTitle={t('security.emptySwitchesTitle')}
            emptyDescription={t('security.emptySwitchesDesc')}
            columns={[
              {id: 'level', header: t('security.col.level'), primary: true, width: '18%', render: row => <StatusPill tone="danger" label={levelLabel(row.level)} />},
              {id: 'target', header: t('security.col.targetId'), width: '24%', render: row => <span className="mono">{row.target_id}</span>},
              {id: 'reason', header: t('security.col.triggerReason'), width: '32%', render: row => <span>{row.reason}</span>},
              {id: 'ver', header: t('security.col.rev'), width: '10%', render: row => <span className="mono">v{row.version}</span>},
              {
                id: 'actions',
                header: t('common.actions'),
                width: '16%',
                render: row => (
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => {
                      setClearTarget(row);
                      setClearReason('');
                    }}
                  >
                    {t('security.clearSwitch')}
                  </Button>
                ),
              },
            ]}
          />
        </section>
      ) : null}

      {activeTab === 'audit' ? (
        <section className="tp-section">
          <div className="tp-toolbar">
            <div className="tp-toolbar-field tp-toolbar-field-wide">
              <TextField
                label={t('security.filterAction')}
                fieldSize="sm"
                placeholder={t('security.filterActionPlaceholder')}
                value={actionFilter}
                onChange={event => setActionFilter(event.target.value)}
              />
            </div>
            <div className="tp-toolbar-actions">
              <Button variant="secondary" size="sm" loading={busy} onClick={() => void handleVerifyChain()}>
                <ShieldCheck size={14} aria-hidden="true" />
                <span>{t('security.verifyHashChain')}</span>
              </Button>
            </div>
          </div>

          {verifyBanner ? (
            <Banner tone={verifyBanner.ok ? 'ok' : 'danger'} title={verifyBanner.ok ? t('security.chainVerifiedTitle') : t('security.chainFailedTitle')}>
              {verifyBanner.text}
            </Banner>
          ) : null}

          <SectionHeader title={t('security.immutableAuditEvents')} count={events.length} />
          <DataTable
            ariaLabel={t('security.auditAria')}
            loading={loading}
            rows={events}
            rowKey={row => `${row.seq_no}-${row.event_hash}`}
            onRowClick={row => setInspectedEvent(row)}
            emptyTitle={t('security.emptyAuditTitle')}
            columns={[
              {id: 'seq', header: t('security.col.seq'), primary: true, width: '7%', render: row => <span className="mono" style={{fontWeight: 600}}>#{row.seq_no}</span>},
              {id: 'action', header: t('security.col.action'), width: '21%', render: row => <span className="mono">{row.action}</span>},
              {id: 'actor', header: t('security.col.actor'), width: '22%', render: row => <span className="mono tp-muted">{row.actor_id}</span>},
              {
                id: 'target',
                header: t('security.col.target'),
                width: '28%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span className="tp-muted" style={{fontSize: '0.75rem'}}>{row.target_type}</span>
                    <span className="mono">{row.target_id}</span>
                  </div>
                ),
              },
              {id: 'time', header: t('security.col.time'), width: '12%', render: row => <span className="num tp-muted">{formatTime(row.created_at)}</span>},
              {
                id: 'inspect',
                header: t('common.detail'),
                width: '10%',
                render: row => (
                  <Button variant="ghost" size="sm" className="tp-table-link-btn" onClick={event => { event.stopPropagation(); setInspectedEvent(row); }}>
                    {t('common.inspect')}
                  </Button>
                ),
              },
            ]}
          />

          {!loading && nextAuditCursor ? (
            <div>
              <Button variant="secondary" size="sm" loading={loadingMore} onClick={() => void loadMoreAudit()}>
                {loadingMore ? t('security.loadingMore') : t('security.loadOlderAudit')}
              </Button>
            </div>
          ) : null}
        </section>
      ) : null}

      {activeTab === 'guardrails' ? (
        <PermissionBoundary hasPermission={!guardrailDenied}>
          <div className="tp-stack">
            {guardrailError ? <Banner tone="danger">{guardrailError}</Banner> : null}
            <section className="tp-section">
              <SectionHeader title={t('security.guardrails.templatesTitle')} count={guardrailTemplates.length} />
              <DataTable
                ariaLabel={t('security.guardrails.templatesTitle')}
                loading={guardrailLoading}
                rows={guardrailTemplates}
                rowKey={row => row.id}
                emptyTitle={t('security.guardrails.templatesEmpty')}
                columns={[
                  {id: 'id', header: t('security.guardrails.colPreset'), primary: true, width: '22%', render: row => <span className="mono">{row.id}</span>},
                  {id: 'class', header: t('security.guardrails.colClass'), width: '28%', render: row => <span className="mono">{row.class}</span>},
                  {id: 'categories', header: t('security.guardrails.colCategories'), width: '50%', render: row => <span>{row.categories.join(', ')}</span>},
                ]}
              />
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.guardrails.testerTitle')} />
              <p className="tp-muted">{t('security.guardrails.testerDesc')}</p>
              <Banner tone="warn">{t('security.guardrails.tokenizeDisclosure')}</Banner>
              <div className="tp-toolbar">
                <div className="tp-toolbar-field tp-toolbar-field-wide">
                  <TextField label={t('security.guardrails.testText')} value={testText} onChange={e => setTestText(e.target.value)} />
                </div>
                <div className="tp-toolbar-field">
                  <SelectField
                    label={t('security.guardrails.testStage')}
                    value={testStage}
                    onChange={setTestStage}
                    options={[
                      {value: '', label: t('security.guardrails.stageInput')},
                      {value: 'mcp_tool_result', label: t('security.guardrails.stageToolResult')},
                    ]}
                  />
                </div>
                <Switch label={t('security.guardrails.testTokenize')} checked={testTokenize} onChange={setTestTokenize} disabled={testBusy} />
                <Button variant="secondary" size="sm" loading={testBusy} disabled={!testText} onClick={() => void handleGuardrailTestRun()}>
                  {t('security.guardrails.runTest')}
                </Button>
              </div>
              {testResult ? (
                <>
                  {testResult.blocked ? (
                    <Banner tone="danger">{`${t('security.guardrails.blocked')}: ${testResult.code ?? ''}`}</Banner>
                  ) : (
                    <Banner tone="ok">{t('security.guardrails.allowed')}</Banner>
                  )}
                  {testResult.tokenized_text ? (
                    <CodeBlock title={t('security.guardrails.tokenizedText')} code={testResult.tokenized_text} />
                  ) : null}
                  <DataTable
                    ariaLabel={t('security.guardrails.findings')}
                    rows={testResult.findings}
                    rowKey={row => `${row.category}-${row.byte_start}-${row.digest_sha256}`}
                    emptyTitle={t('security.guardrails.noFindings')}
                    columns={[
                      {id: 'category', header: t('security.guardrails.colCategory'), primary: true, width: '30%', render: row => <span className="mono">{row.category}</span>},
                      {id: 'class', header: t('security.guardrails.colClass'), width: '24%', render: row => <span className="mono">{row.class}</span>},
                      {id: 'span', header: t('security.guardrails.colSpan'), width: '16%', render: row => <span className="mono">{row.byte_start}–{row.byte_end}</span>},
                      {id: 'digest', header: t('security.guardrails.colDigest'), width: '30%', render: row => <span className="mono">{row.digest_sha256.slice(0, 16)}…</span>},
                    ]}
                  />
                </>
              ) : null}
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.guardrails.connectorsTitle')} count={guardrailConnectors.length} />
              <div className="tp-toolbar">
                <Button variant="secondary" size="sm" loading={connectorBusyId.startsWith('sidecar-')} onClick={() => void handleConnectorAdd()}>
                  {t('security.guardrails.addSidecar')}
                </Button>
              </div>
              <DataTable
                ariaLabel={t('security.guardrails.connectorsTitle')}
                loading={guardrailLoading}
                rows={guardrailConnectors}
                rowKey={row => row.id}
                emptyTitle={t('security.guardrails.connectorsEmpty')}
                columns={[
                  {id: 'id', header: t('security.guardrails.colConnector'), primary: true, width: '24%', render: row => <span className="mono">{row.id}</span>},
                  {id: 'kind', header: t('security.guardrails.colKind'), width: '22%', render: row => <span className="mono">{row.kind}</span>},
                  {id: 'enabled', header: t('security.guardrails.colEnabled'), width: '14%', render: row => (
                    <Switch label={row.id} checked={row.enabled} onChange={next => void handleConnectorToggle(row, next)} disabled={connectorBusyId === row.id} />
                  )},
                  {id: 'actions', header: t('common.actions'), width: '40%', render: row => (
                    <span className="tp-row">
                      <Button variant="secondary" size="sm" loading={connectorBusyId === row.id} onClick={() => void handleConnectorProbe(row)}>{t('security.guardrails.probe')}</Button>
                      <Button variant="danger" size="sm" disabled={connectorBusyId === row.id} onClick={() => void handleConnectorDelete(row)}>{t('common.delete')}</Button>
                    </span>
                  )},
                ]}
              />
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.guardrails.incidentsTitle')} count={guardrailIncidents.length} />
              <DataTable
                ariaLabel={t('security.guardrails.incidentsTitle')}
                loading={guardrailLoading}
                rows={guardrailIncidents}
                rowKey={row => row.id}
                emptyTitle={t('security.guardrails.incidentsEmpty')}
                emptyDescription={t('security.guardrails.incidentsDesc')}
                columns={[
                  {id: 'code', header: t('security.guardrails.colCode'), primary: true, width: '30%', render: row => <span className="mono">{row.code}</span>},
                  {id: 'event', header: t('security.guardrails.colEvent'), width: '26%', render: row => <span className="mono">{row.event_type}</span>},
                  {id: 'actor', header: t('security.guardrails.colActor'), width: '22%', render: row => <span className="mono">{row.actor_id}</span>},
                  {id: 'time', header: t('security.guardrails.colTime'), width: '22%', render: row => <span>{formatDateTime(row.created_at_ms)}</span>},
                ]}
              />
            </section>
          </div>
        </PermissionBoundary>
      ) : null}

      {activeTab === 'privacy' ? (
        <PermissionBoundary hasPermission={!privacyDenied}>
          <div className="tp-stack">
            {privacyError ? <Banner tone="danger">{privacyError}</Banner> : null}
            <Banner tone="warn">{t('security.privacy.threatNote')}</Banner>

            <section className="tp-section">
              <SectionHeader title={t('security.privacy.recipientTitle')} />
              <p className="tp-muted">{t('security.privacy.recipientDesc')}</p>
              <div className="tp-toolbar">
                <TextField label={t('security.privacy.recipientKeyId')} value={recipientKeyId} onChange={e => setRecipientKeyId(e.target.value)} />
                <SelectField
                  label={t('security.privacy.recipientSuite')}
                  value={recipientSuite}
                  onChange={v => setRecipientSuite(v as CapsuleKEMSuite)}
                  options={[
                    {value: 'DHKEM_P256_HKDF_SHA256', label: 'DHKEM(P-256)'},
                    {value: 'MLKEM768_P256_HKDF_SHA256', label: 'MLKEM768-P256'},
                    {value: 'FIPS_ONLY_ECDH_P256_GCM', label: 'FIPS-only ECDH'},
                  ]}
                />
                <div className="tp-toolbar-field tp-toolbar-field-wide">
                  <TextField label={t('security.privacy.recipientPubKey')} value={recipientPubKey} onChange={e => setRecipientPubKey(e.target.value)} />
                </div>
                <Button variant="secondary" size="sm" loading={privacyBusy} disabled={!recipientKeyId || !recipientPubKey} onClick={() => void handleRegisterRecipient()}>
                  {t('security.privacy.registerRecipient')}
                </Button>
              </div>
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.privacy.capsulesTitle')} count={capsules.length} />
              <p className="tp-muted">{t('security.privacy.capsulesDesc')}</p>
              <DataTable
                ariaLabel={t('security.privacy.capsulesTitle')}
                loading={privacyLoading}
                rows={capsules}
                rowKey={row => row.id ?? ''}
                emptyTitle={t('security.privacy.capsulesEmpty')}
                columns={[
                  {id: 'id', header: t('security.privacy.colCapsule'), primary: true, width: '20%', render: row => <span className="mono">{row.id}</span>},
                  {id: 'project', header: t('security.privacy.colProject'), width: '16%', render: row => <span className="mono">{row.project_id}</span>},
                  {id: 'request', header: t('security.privacy.colRequest'), width: '16%', render: row => <span className="mono">{row.request_id}</span>},
                  {id: 'suite', header: t('security.privacy.colSuite'), width: '18%', render: row => <span className="mono">{row.kem_suite}</span>},
                  {id: 'state', header: t('security.privacy.colState'), width: '14%', render: row => <StatusPill tone={row.state === 'SHREDDED' ? 'danger' : 'warn'} label={row.state ?? ''} />},
                  {id: 'expires', header: t('security.privacy.colExpires'), width: '16%', render: row => <span>{row.expires_at_ms ? formatDateTime(row.expires_at_ms) : ''}</span>},
                  {
                    id: 'actions',
                    header: t('common.actions'),
                    width: '20%',
                    render: row => (
                      <span className="tp-row">
                        <Button variant="secondary" size="sm" disabled={row.state === 'SHREDDED'} onClick={() => void handleCapsuleExport(row)}>{t('security.privacy.exportAction')}</Button>
                        <Button variant="danger" size="sm" disabled={row.state === 'SHREDDED'} onClick={() => void handleCapsuleShred(row)}>{t('security.privacy.shredAction')}</Button>
                      </span>
                    ),
                  },
                ]}
              />
              {exportText ? (
                <CodeBlock
                  title={t('security.privacy.exportTitle')}
                  code={`enc: ${exportText.hpke_enc_b64 ?? ''}\nsealed: ${exportText.sealed_payload_b64 ?? ''}`}
                />
              ) : null}
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.privacy.eraseTitle')} />
              <p className="tp-muted">{t('security.privacy.eraseDesc')}</p>
              <div className="tp-toolbar">
                <div className="tp-toolbar-field tp-toolbar-field-wide">
                  <TextField label={t('security.privacy.subjectRef')} value={subjectRef} onChange={e => setSubjectRef(e.target.value)} />
                </div>
                <Button variant="danger" size="sm" disabled={!subjectRef} onClick={() => { setEraseConfirmSlug(''); setEraseOpen(true); }}>
                  {t('security.privacy.eraseAction')}
                </Button>
              </div>
            </section>
          </div>
        </PermissionBoundary>
      ) : null}

      {activeTab === 'legal-holds' ? (
        <PermissionBoundary hasPermission={!privacyDenied}>
          <div className="tp-stack">
            {privacyError ? <Banner tone="danger">{privacyError}</Banner> : null}
            <Banner tone="warn">{t('security.legalholds.dualCustodyNote')}</Banner>

            <section className="tp-section">
              <SectionHeader title={t('security.legalholds.title')} count={legalHolds.length} />
              <DataTable
                ariaLabel={t('security.legalholds.title')}
                loading={privacyLoading}
                rows={legalHolds}
                rowKey={row => row.id ?? ''}
                emptyTitle={t('security.legalholds.empty')}
                columns={[
                  {id: 'ref', header: t('security.legalholds.colRef'), primary: true, width: '18%', render: row => <span className="mono">{row.matter_external_ref}</span>},
                  {id: 'state', header: t('security.legalholds.colState'), width: '20%', render: row => <StatusPill tone={row.state === 'DUAL_CUSTODY_ACTIVE' ? 'ok' : row.state === 'RELEASED_RETENTION_RESUMED' ? 'info' : 'warn'} label={row.state ?? ''} />},
                  {id: 'proposer', header: t('security.legalholds.colProposer'), width: '16%', render: row => <span className="mono">{row.proposer_principal_id}</span>},
                  {id: 'approver', header: t('security.legalholds.colApprover'), width: '16%', render: row => <span className="mono">{row.approver_principal_id ?? ''}</span>},
                  {id: 'review', header: t('security.legalholds.colReviewDue'), width: '14%', render: row => <span>{row.periodic_review_due_at_ms ? formatDateTime(row.periodic_review_due_at_ms) : ''}</span>},
                  {
                    id: 'actions',
                    header: t('common.actions'),
                    width: '16%',
                    render: row => (
                      <span className="tp-row">
                        {row.state === 'PROPOSED_SCOPED' ? <Button variant="primary" size="sm" loading={holdBusyId === row.id} onClick={() => void handleHoldAction(row, 'approve')}>{t('security.legalholds.approveAction')}</Button> : null}
                        {row.state === 'DUAL_CUSTODY_ACTIVE' ? <Button variant="secondary" size="sm" loading={holdBusyId === row.id} onClick={() => void handleHoldAction(row, 'initiate')}>{t('security.legalholds.releaseInitiateAction')}</Button> : null}
                        {row.state === 'PERIODIC_REVIEW_DUE' ? <Button variant="secondary" size="sm" loading={holdBusyId === row.id} onClick={() => void handleHoldAction(row, 'initiate')}>{t('security.legalholds.releaseInitiateAction')}</Button> : null}
                        {row.state === 'PERIODIC_REVIEW_DUE' ? <Button variant="primary" size="sm" loading={holdBusyId === row.id} onClick={() => void handleHoldAction(row, 'renew')}>{t('security.legalholds.renewAction')}</Button> : null}
                        {row.state === 'RELEASE_PENDING_SECOND_APPROVER' ? <Button variant="primary" size="sm" loading={holdBusyId === row.id} onClick={() => void handleHoldAction(row, 'approveRelease')}>{t('security.legalholds.releaseApproveAction')}</Button> : null}
                      </span>
                    ),
                  },
                ]}
              />
              <div className="tp-toolbar">
                <TextField label={t('security.legalholds.renewDueMs')} value={renewDueMs} onChange={e => setRenewDueMs(e.target.value)} />
              </div>
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.legalholds.archiveTitle')} />
              <div className="tp-toolbar">
                <SelectField
                  label={t('security.legalholds.colRef')}
                  value={archiveMatterId}
                  onChange={setArchiveMatterId}
                  options={legalHolds.map(h => ({value: h.id ?? '', label: h.matter_external_ref ?? h.id ?? ''}))}
                />
                <div className="tp-toolbar-field tp-toolbar-field-wide">
                  <TextField label={t('security.legalholds.archiveRecord')} value={archiveRecord} onChange={e => setArchiveRecord(e.target.value)} />
                </div>
                <Button variant="secondary" size="sm" loading={privacyBusy} disabled={!archiveMatterId || !archiveRecord} onClick={() => void handleHoldArchive()}>
                  {t('security.legalholds.archiveAction')}
                </Button>
              </div>
            </section>

            <section className="tp-section">
              <SectionHeader title={t('security.legalholds.createTitle')} />
              <div className="tp-toolbar">
                <TextField label={t('security.legalholds.externalRef')} value={holdExternalRef} onChange={e => setHoldExternalRef(e.target.value)} />
                <TextField label={t('security.legalholds.citation')} value={holdCitation} onChange={e => setHoldCitation(e.target.value)} />
                <TextField label={t('security.legalholds.custodians')} value={holdCustodians} onChange={e => setHoldCustodians(e.target.value)} />
                <TextField label={t('security.legalholds.projects')} value={holdProjects} onChange={e => setHoldProjects(e.target.value)} />
                <TextField label={t('security.legalholds.classes')} value={holdClasses} onChange={e => setHoldClasses(e.target.value)} />
                <TextField label={t('security.legalholds.windowFrom')} value={holdWindowFrom} onChange={e => setHoldWindowFrom(e.target.value)} />
                <TextField label={t('security.legalholds.windowTo')} value={holdWindowTo} onChange={e => setHoldWindowTo(e.target.value)} />
                <TextField label={t('security.legalholds.reviewDue')} value={holdReviewDue} onChange={e => setHoldReviewDue(e.target.value)} />
                <SelectField
                  label={t('security.legalholds.enforcement')}
                  value={holdEnforcement}
                  onChange={v => setHoldEnforcement(v as typeof holdEnforcement)}
                  options={[
                    {value: 'FAIL_CLOSED_STRICT', label: 'FAIL_CLOSED_STRICT'},
                    {value: 'ASYNC_VERIFIED', label: 'ASYNC_VERIFIED'},
                  ]}
                />
                <SelectField
                  label={t('security.legalholds.backend')}
                  value={holdBackend}
                  onChange={v => setHoldBackend(v as typeof holdBackend)}
                  options={[
                    {value: 'LOCAL_SEALED_HASH_CHAIN', label: 'LOCAL_SEALED_HASH_CHAIN'},
                    {value: 'CLOUD_OBJECT_LOCK_COMPLIANCE', label: 'CLOUD_OBJECT_LOCK_COMPLIANCE'},
                    {value: 'CLOUD_OBJECT_LOCK_GOVERNANCE', label: 'CLOUD_OBJECT_LOCK_GOVERNANCE'},
                  ]}
                />
                <SelectField
                  label={t('security.legalholds.kemSuite')}
                  value={holdSuite}
                  onChange={v => setHoldSuite(v as CapsuleKEMSuite)}
                  options={[
                    {value: 'DHKEM_P256_HKDF_SHA256', label: 'DHKEM(P-256)'},
                    {value: 'MLKEM768_P256_HKDF_SHA256', label: 'MLKEM768-P256'},
                    {value: 'FIPS_ONLY_ECDH_P256_GCM', label: 'FIPS-only ECDH'},
                  ]}
                />
                <TextField label={t('security.legalholds.matterPubKey')} value={holdMatterPubKey} onChange={e => setHoldMatterPubKey(e.target.value)} />
                <TextField label={t('security.legalholds.matterKeyId')} value={holdMatterKeyId} onChange={e => setHoldMatterKeyId(e.target.value)} />
                <Button variant="primary" size="sm" loading={privacyBusy} onClick={() => void handleHoldCreate()}>
                  {t('security.legalholds.createAction')}
                </Button>
              </div>
            </section>
          </div>
        </PermissionBoundary>
      ) : null}

      <ConfirmDialog
        open={eraseOpen}
        onClose={() => setEraseOpen(false)}
        title={t('security.privacy.eraseTitle')}
        description={t('security.privacy.eraseDesc')}
        confirmLabel={t('security.privacy.eraseAction')}
        busy={privacyBusy}
        confirmDisabled={eraseConfirmSlug !== subjectRef || !subjectRef}
        onConfirm={() => void handleEraseSubject()}
      >
        <TextField
          label={t('security.privacy.eraseConfirmLabel')}
          required
          value={eraseConfirmSlug}
          onChange={event => setEraseConfirmSlug(event.target.value)}
        />
      </ConfirmDialog>

      <Drawer
        open={triggerOpen}
        onClose={() => setTriggerOpen(false)}
        title={t('security.triggerDrawerTitle')}
        subtitle={t('security.triggerDrawerSubtitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setTriggerOpen(false)}>{t('common.cancel')}</Button>
            <Button
              variant="danger"
              disabled={!targetId.trim() || reason.trim().length < 5 || (requiresSlug && !confirmSlug.trim())}
              onClick={() => setConfirmTriggerOpen(true)}
            >
              {t('security.reviewAndTrigger')}
            </Button>
          </>
        }
      >
        <SelectField
          label={t('security.targetLevel')}
          value={level}
          onChange={next => {
            setLevel(next as TargetLevel);
            setBlastRadius(null);
          }}
          options={[
            {value: 'VIRTUAL_KEY', label: t('security.level.VIRTUAL_KEY')},
            {value: 'PROJECT', label: t('security.level.PROJECT')},
            {value: 'PROVIDER_CONNECTION', label: t('security.level.PROVIDER_CONNECTION')},
            {value: 'EXTENSION', label: t('security.level.EXTENSION')},
          ]}
        />
        <div className="tp-inline-form">
          <div className="tp-inline-form-field">
            <TextField
              label={t('security.col.targetId')}
              required
              value={targetId}
              onChange={event => {
                setTargetId(event.target.value);
                setBlastRadius(null);
              }}
            />
          </div>
          <Button variant="secondary" disabled={!targetId.trim()} onClick={() => void handlePreviewBlast()}>
            {t('security.previewBlast')}
          </Button>
        </div>

        {blastRadius ? (
          <Banner tone="warn" title={t('security.blastTitle')}>
            {t('security.blastSummary', {
              orgs: formatNumber(blastRadius.organizations.length),
              projects: formatNumber(blastRadius.projects.length),
              keys: formatNumber(blastRadius.virtual_keys.length),
              connections: formatNumber(blastRadius.connections.length),
            })}
          </Banner>
        ) : null}

        <TextField label={t('security.reasonLabel')} required value={reason} onChange={event => setReason(event.target.value)} />
        {requiresSlug ? (
          <TextField label={t('security.confirmSlugLabel')} required value={confirmSlug} onChange={event => setConfirmSlug(event.target.value)} />
        ) : null}
        <CheckboxField
          label={t('security.abortStreams')}
          description={t('security.abortStreamsDesc')}
          checked={abortStreams}
          onChange={setAbortStreams}
        />
      </Drawer>

      <ConfirmDialog
        open={confirmTriggerOpen}
        onClose={() => setConfirmTriggerOpen(false)}
        title={t('security.confirmTriggerTitle')}
        description={t(
          abortStreams ? 'security.confirmTriggerAbortDesc' : 'security.confirmTriggerDrainDesc',
          {level: levelLabel(level), target: targetId},
        )}
        confirmLabel={t('security.triggerKillSwitch')}
        busy={busy}
        onConfirm={() => void handleConfirmTrigger()}
      />

      <ConfirmDialog
        open={clearTarget !== null}
        onClose={() => setClearTarget(null)}
        title={t('security.clearTitle')}
        description={t('security.clearDesc', {level: clearTarget ? levelLabel(clearTarget.level) : '', target: clearTarget?.target_id ?? ''})}
        confirmLabel={t('security.clearBtn')}
        busy={busy}
        confirmDisabled={clearReason.trim().length < 5}
        onConfirm={() => void handleConfirmClear()}
      >
        <TextField
          label={t('security.clearReasonLabel')}
          required
          value={clearReason}
          onChange={event => setClearReason(event.target.value)}
        />
      </ConfirmDialog>

      <Drawer
        open={inspectedEvent !== null}
        onClose={() => setInspectedEvent(null)}
        size="lg"
        title={inspectedEvent ? t('security.auditEventTitle', {seq: inspectedEvent.seq_no}) : t('security.auditEventDefaultTitle')}
        subtitle={inspectedEvent?.action}
      >
        {inspectedEvent ? (
          <>
            <KeyValueList
              items={[
                {label: t('security.sequence'), value: `#${inspectedEvent.seq_no}`, mono: true},
                {label: t('security.timestamp'), value: formatDateTime(inspectedEvent.created_at)},
                {label: t('security.actorId'), value: inspectedEvent.actor_id, mono: true},
                {label: t('security.col.action'), value: inspectedEvent.action, mono: true},
                {label: t('security.col.target'), value: `${inspectedEvent.target_type} / ${inspectedEvent.target_id}`, mono: true},
                {
                  label: t('security.eventHash'),
                  value: (
                    <span className="tp-row">
                      <CheckCircle2 size={14} style={{color: 'var(--tp-status-success-fg)', flexShrink: 0}} aria-hidden="true" />
                      <span className="mono">{inspectedEvent.event_hash}</span>
                    </span>
                  ),
                },
              ]}
            />
            <CodeBlock title={t('security.eventMetadata')} code={JSON.stringify(inspectedEvent.metadata ?? {}, null, 2)} />
          </>
        ) : null}
      </Drawer>
    </div>
  );
}

function errText(cause: unknown, t: (key: string) => string): string { return cause instanceof Error ? cause.message : t('common.requestFailed'); }
function isForbiddenError(cause: unknown): boolean {
  return Boolean(cause && typeof cause === 'object' && 'status' in cause && (cause as {status?: unknown}).status === 403);
}
