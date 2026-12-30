import {useCallback, useEffect, useMemo, useRef, useState, type FormEvent} from 'react';
import {Plus, UserPlus} from 'lucide-react';
import {listAdminModels, listDeployments} from '../../api/catalogClient';
import {api, apiError} from '../../api/client';
import {MfaStepUpDialog, isStepUpError} from '../auth/MfaStepUp';
import {
  enrollRecoveryCodes,
  enrollTotp,
  listMfaEnrollments,
  registerPasskey,
  revokeMfaEnrollment,
  verifyMfaCode,
  type MfaEnrollment,
} from '../auth/mfaClient';
import {
  createMember,
  createVirtualKey,
  issueMemberEnrollmentToken,
  listMembers,
  listRecentTraces,
  listVirtualKeys,
  revokeVirtualKey,
  rotateVirtualKey,
  updateMemberRoles,
  updateVirtualKey,
} from '../../api/managementClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {FederationSection} from './FederationSection';
import {useRouter} from '../../router/RouterContext';
import {DataTable} from '../../ui/primitives/DataTable';
import {MultiSelectField} from '../../ui/primitives/MultiSelectField';
import {ConfirmDialog, Drawer, Modal} from '../../ui/primitives/Overlays';
import {
  Banner,
  Button,
  CheckboxField,
  CodeBlock,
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
type VirtualKey = components['schemas']['VirtualKeySummary'];
type Member = components['schemas']['MemberSummary'];
type CreatedKey = components['schemas']['VirtualKeyCreatedResponse'];

const orgMemberRoles: Role[] = ['ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER', 'DEVELOPER'];
const orgAdminRoles: Role[] = ['OPERATOR', 'ORG_OWNER'];
const teamAdminGrantableRoles: Role[] = ['TEAM_ADMIN', 'DEVELOPER'];
const manageRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN'];
const memberReadRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER'];

export function AccessPage({
  pathname,
  projectId,
  projects = [],
  environmentId,
  currentPrincipalId,
  roles,
}: {
  pathname: string;
  projectId: string;
  projects?: Project[];
  environmentId: string;
  currentPrincipalId: string;
  roles: Role[];
}) {
  const {navigate} = useRouter();
  const {t, tEnum, formatNumber, formatDateTime} = useI18n();
  const activeTab = pathname.startsWith('/access/federation') ? 'federation' : pathname.startsWith('/access/members') || pathname.startsWith('/access/roles') ? 'members' : 'keys';

  const [keys, setKeys] = useState<VirtualKey[]>([]);
  const [members, setMembers] = useState<Member[]>([]);
  const [traces, setTraces] = useState<components['schemas']['TraceSummary'][]>([]);
  const [availableModels, setAvailableModels] = useState<components['schemas']['LogicalModel'][]>([]);
  const [loading, setLoading] = useState(true);
  const [keysRestricted, setKeysRestricted] = useState(false);
  const [keysLoadError, setKeysLoadError] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [issueOpen, setIssueOpen] = useState(false);
  const [keyName, setKeyName] = useState('');
  const [allowedPlanes, setAllowedPlanes] = useState<('PROVIDER' | 'MCP' | 'A2A')[]>([]);
  const [allowedModels, setAllowedModels] = useState<string[]>(['*']);
  const [allowedRoutesText, setAllowedRoutesText] = useState('*');
  const [allowedMcpToolsText, setAllowedMcpToolsText] = useState('');
  const [keyCidrText, setKeyCidrText] = useState('');
  const [keyTagsText, setKeyTagsText] = useState('');
  const [draftCidrText, setDraftCidrText] = useState('');
  const [draftTagsText, setDraftTagsText] = useState('');
  const [editingKey, setEditingKey] = useState<VirtualKey | null>(null);
  const [draftPlanes, setDraftPlanes] = useState<('PROVIDER' | 'MCP' | 'A2A')[]>([]);
  const [draftRoutesText, setDraftRoutesText] = useState('*');
  const [createdKey, setCreatedKey] = useState<CreatedKey | null>(null);

  const [rotateTarget, setRotateTarget] = useState<VirtualKey | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<VirtualKey | null>(null);
  const [revokeMode, setRevokeMode] = useState<'GRACEFUL_DRAIN' | 'EMERGENCY_ABORT_STREAMS'>('GRACEFUL_DRAIN');
  const [revokeConfirmName, setRevokeConfirmName] = useState('');
  const [revokeReason, setRevokeReason] = useState('');

  const [addMemberOpen, setAddMemberOpen] = useState(false);
  const [memberEmail, setMemberEmail] = useState('');
  const [memberRoles, setMemberRoles] = useState<Role[]>([]);
  const [memberProjectIds, setMemberProjectIds] = useState<string[]>(projectId ? [projectId] : []);
  const [memberError, setMemberError] = useState('');
  const [issuedEnrollment, setIssuedEnrollment] = useState<{email: string; token: string} | null>(null);
  const [editingMember, setEditingMember] = useState<Member | null>(null);
  const [draftRoles, setDraftRoles] = useState<Role[]>([]);
  const [draftProjectIds, setDraftProjectIds] = useState<string[]>([]);
  const refreshSeqRef = useRef(0);

  // TP-IMP-0059: scoped tokens, service accounts, MFA factors.
  type AdminToken = components['schemas']['AdminApiTokenView'];
  const [tokens, setTokens] = useState<AdminToken[]>([]);
  const [tokenName, setTokenName] = useState('');
  const [tokenKind, setTokenKind] = useState<'PAT' | 'SAK'>('PAT');
  const [tokenRoles, setTokenRoles] = useState<Role[]>([]);
  const [tokenCidrText, setTokenCidrText] = useState('');
  const [tokenTtlDays, setTokenTtlDays] = useState('90');
  const [tokenPlaintext, setTokenPlaintext] = useState<{name: string; plaintext: string} | null>(null);
  const [serviceAccounts, setServiceAccounts] = useState<components['schemas']['ServiceAccountView'][]>([]);
  const [saName, setSaName] = useState('');
  const [saRoles, setSaRoles] = useState<Role[]>([]);
  const [mfaEnrollments, setMfaEnrollments] = useState<MfaEnrollment[]>([]);
  const [mfaTotpStart, setMfaTotpStart] = useState<{secret_base32: string; otpauth_uri?: string} | null>(null);
  const [mfaCode, setMfaCode] = useState('');
  const [mfaRecoveryCodes, setMfaRecoveryCodes] = useState<string[] | null>(null);
  const [stepUpOpen, setStepUpOpen] = useState(false);
  const stepUpRetryRef = useRef<(() => Promise<void>) | null>(null);

  const loadSecurityPanels = useCallback(async () => {
    // Tokens/service-accounts panels render only on the keys tab; skip
    // their fetches (and the extra mount commits) elsewhere. The MFA
    // panel is profile-level and loads on every tab.
    const mfaJob = listMfaEnrollments();
    if (activeTab !== 'keys') {
      const [mfaRes] = await Promise.allSettled([mfaJob]);
      if (mfaRes.status === 'fulfilled') setMfaEnrollments(mfaRes.value);
      return;
    }
    const [mfaRes, tokRes, saRes] = await Promise.allSettled([
      mfaJob,
      api.GET('/admin/v1/tokens'),
      api.GET('/admin/v1/service-accounts'),
    ]);
    if (mfaRes.status === 'fulfilled') setMfaEnrollments(mfaRes.value);
    if (tokRes.status === 'fulfilled' && tokRes.value.response.ok && tokRes.value.data) {
      setTokens(((tokRes.value.data as {tokens?: AdminToken[]}).tokens ?? []) as AdminToken[]);
    }
    if (saRes.status === 'fulfilled' && saRes.value.response.ok && saRes.value.data) {
      setServiceAccounts(((saRes.value.data as {service_accounts?: components['schemas']['ServiceAccountView'][]}).service_accounts ?? []) as components['schemas']['ServiceAccountView'][]);
    }
  }, [activeTab]);

  useEffect(() => { void loadSecurityPanels(); }, [loadSecurityPanels]);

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

  async function handleMintToken(event: FormEvent) {
    event.preventDefault();
    if (!tokenName.trim() || tokenRoles.length === 0) return;
    setBusy(true);
    setError('');
    try {
      const ttlDays = Number.parseInt(tokenTtlDays, 10);
      await withStepUp(async () => {
        const result = await api.POST('/admin/v1/tokens', {
          body: {
            token_kind: tokenKind,
            name: tokenName.trim(),
            scoped_roles: tokenRoles,
            ...(parseCidrList(tokenCidrText).length > 0 ? {cidr_allowlist: parseCidrList(tokenCidrText)} : {}),
            ...(Number.isFinite(ttlDays) && ttlDays > 0 ? {ttl_seconds: ttlDays * 86400} : {}),
          },
        });
        if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
        const created = result.data as unknown as {record?: {name?: string}; plaintext_token_once?: string};
        if (created.plaintext_token_once) {
          setTokenPlaintext({name: created.record?.name ?? tokenName.trim(), plaintext: created.plaintext_token_once});
        }
      });
      setTokenName('');
      setNotice(t('access.tokenCreated'));
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleRotateToken(row: AdminToken) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        const result = await api.POST('/admin/v1/tokens/{tokenId}/rotate', {params: {path: {tokenId: row.id}}, body: {}});
        if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
        const created = result.data as unknown as {plaintext_token_once?: string};
        if (created.plaintext_token_once) setTokenPlaintext({name: row.name, plaintext: created.plaintext_token_once});
      });
      setNotice(t('access.tokenRotated'));
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleRevokeToken(row: AdminToken) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        const result = await api.DELETE('/admin/v1/tokens/{tokenId}', {params: {path: {tokenId: row.id}}});
        if (!result.response.ok) throw apiError(result.response, result.error);
      });
      setNotice(t('access.tokenRevoked'));
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateServiceAccount(event: FormEvent) {
    event.preventDefault();
    if (!saName.trim() || saRoles.length === 0) return;
    setBusy(true);
    setError('');
    try {
      const result = await api.POST('/admin/v1/service-accounts', {
        body: {name: saName.trim(), scoped_roles: saRoles},
      });
      if (!result.response.ok) throw apiError(result.response, result.error);
      setSaName('');
      setNotice(t('access.saCreated'));
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleMintSaKey(row: components['schemas']['ServiceAccountView']) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        const result = await api.POST('/admin/v1/service-accounts/{accountId}/keys', {
          params: {path: {accountId: row.id}},
          body: {name: `${row.name}-key`, scoped_roles: (row.roles ?? []) as Role[]},
        });
        if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
        const created = result.data as unknown as {plaintext_token_once?: string};
        if (created.plaintext_token_once) setTokenPlaintext({name: `${row.name}-key`, plaintext: created.plaintext_token_once});
      });
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleDisableServiceAccount(row: components['schemas']['ServiceAccountView']) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        const result = await api.DELETE('/admin/v1/service-accounts/{accountId}', {params: {path: {accountId: row.id}}});
        if (!result.response.ok) throw apiError(result.response, result.error);
      });
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleMfaEnrollTotpAccess() {
    setBusy(true);
    setError('');
    try {
      setMfaTotpStart(await enrollTotp());
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleMfaVerifyAccess() {
    if (!mfaCode.trim()) return;
    setBusy(true);
    setError('');
    try {
      try {
        await verifyMfaCode('TOTP_SHA1', mfaCode.trim());
      } catch {
        await verifyMfaCode('RECOVERY_CODE_SET', mfaCode.trim());
      }
      setMfaCode('');
      setMfaTotpStart(null);
      await loadSecurityPanels();
    } catch {
      setError(t('login.errMfaInvalid'));
    } finally {
      setBusy(false);
    }
  }

  async function handleMfaRevoke(row: MfaEnrollment) {
    setBusy(true);
    setError('');
    try {
      await withStepUp(async () => {
        await revokeMfaEnrollment(row.id);
      });
      await loadSecurityPanels();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  const isOrgAdmin = roles.some(r => orgAdminRoles.includes(r));
  const isSecurityReviewer = roles.includes('SECURITY_REVIEWER');
  const grantableMemberRoles = isOrgAdmin ? orgMemberRoles : teamAdminGrantableRoles;
  const canManage = roles.some(r => manageRoles.includes(r));
  const canReadMembers = roles.some(r => memberReadRoles.includes(r));
  const canEmergencyRevoke = canManage || isSecurityReviewer;
  const fallbackProjectId = projects[0]?.id ?? '';

  const refresh = useCallback(async () => {
    const seq = ++refreshSeqRef.current;
    const hasEnvScope = Boolean(projectId && environmentId);
    const scopedMemberProject = projectId || fallbackProjectId;
    const memberQueryProject = isOrgAdmin || isSecurityReviewer ? undefined : (scopedMemberProject || undefined);
    const shouldFetchMembers = canReadMembers && (isOrgAdmin || isSecurityReviewer || Boolean(scopedMemberProject));

    if (!hasEnvScope) {
      setKeys([]);
      setTraces([]);
      setAvailableModels([]);
    }
    setLoading(true);
    setError('');
    setKeysRestricted(false);
    setKeysLoadError('');
    const [keysRes, membersRes, tracesRes, modelsRes, depsRes] = await Promise.allSettled([
      hasEnvScope ? listVirtualKeys(projectId, environmentId) : Promise.resolve([] as VirtualKey[]),
      shouldFetchMembers ? listMembers(memberQueryProject) : Promise.resolve([] as Member[]),
      hasEnvScope ? listRecentTraces(environmentId) : Promise.resolve([] as components['schemas']['TraceSummary'][]),
      hasEnvScope ? listAdminModels() : Promise.resolve([] as components['schemas']['LogicalModel'][]),
      hasEnvScope ? listDeployments(environmentId) : Promise.resolve([]),
    ]);
    if (refreshSeqRef.current !== seq) return;
    const failures: string[] = [];
    if (hasEnvScope) {
      if (keysRes.status === 'fulfilled') {
        setKeys(keysRes.value);
      } else if (isForbiddenError(keysRes.reason)) {
        setKeys([]);
        setKeysRestricted(true);
      } else {
        const keyMsg = t('access.loadKeysFailed', {error: errText(keysRes.reason, t)});
        setKeys([]);
        setKeysLoadError(keyMsg);
        failures.push(keyMsg);
      }
    }
    if (shouldFetchMembers) {
      if (membersRes.status === 'fulfilled') setMembers(membersRes.value);
      else failures.push(t('access.loadMembersFailed', {error: errText(membersRes.reason, t)}));
    } else {
      setMembers([]);
    }
    if (hasEnvScope && tracesRes.status === 'fulfilled') setTraces(tracesRes.value);
    if (hasEnvScope && modelsRes.status === 'fulfilled' && depsRes.status === 'fulfilled') {
      const deployedIds = new Set(depsRes.value.map(d => d.logical_model_id));
      setAvailableModels(modelsRes.value.filter(m => deployedIds.has(m.id)));
    }
    setError(failures.join(' '));
    setLoading(false);
  }, [projectId, fallbackProjectId, environmentId, canReadMembers, isOrgAdmin, isSecurityReviewer, t]);

  useEffect(() => { void refresh(); }, [refresh]);

  const requestsByKey = useMemo(() => {
    const counts = new Map<string, number>();
    for (const trace of traces) {
      if (trace.virtual_key_id) counts.set(trace.virtual_key_id, (counts.get(trace.virtual_key_id) ?? 0) + 1);
    }
    return counts;
  }, [traces]);

  async function handleIssueKey(event: FormEvent) {
    event.preventDefault();
    if (!canManage || !projectId || !environmentId || !keyName.trim() || allowedPlanes.length === 0 || allowedModels.length === 0) return;
    const parsedRoutes = [...new Set(allowedRoutesText.split(',').map(v => v.trim()).filter(Boolean))];
    if (parsedRoutes.length === 0) {
      setError(t('access.errAllowedRoutesRequired'));
      return;
    }
    const parsedCidrs = parseCidrList(keyCidrText);
    const parsedTags = parseTagLines(keyTagsText);
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const created = await createVirtualKey({
        name: keyName.trim(),
        project_id: projectId,
        env_id: environmentId,
        allowed_planes: allowedPlanes,
        allowed_models: allowedModels,
        allowed_routes: parsedRoutes,
        allowed_mcp_tools: [...new Set(allowedMcpToolsText.split(',').map(v => v.trim()).filter(Boolean))],
        ...(parsedCidrs.length > 0 ? {cidr_allowlist: parsedCidrs} : {}),
        ...(Object.keys(parsedTags).length > 0 ? {attribution_tags: parsedTags} : {}),
      });
      setIssueOpen(false);
      setKeyName('');
      setAllowedPlanes([]);
      setAllowedModels(['*']);
      setAllowedRoutesText('*');
      setAllowedMcpToolsText('');
      setKeyCidrText('');
      setKeyTagsText('');
      setCreatedKey(created);
      await refresh();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleRotate() {
    if (!rotateTarget) return;
    setBusy(true);
    setError('');
    try {
      const created = await rotateVirtualKey(rotateTarget, 86400);
      setRotateTarget(null);
      setCreatedKey(created);
      await refresh();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleSuspendKey(row: VirtualKey) {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const result = await api.POST('/admin/v1/virtual-keys/{keyId}/suspend', {
        params: {path: {keyId: row.id}, header: {'If-Match': `"v${row.version}"`}},
      });
      if (!result.response.ok) throw apiError(result.response, result.error);
      setNotice(t('access.keySuspended'));
      await refresh();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleRevoke() {
    if (!revokeTarget) return;
    if (revokeMode === 'EMERGENCY_ABORT_STREAMS' && (revokeConfirmName !== revokeTarget.name || revokeReason.trim().length < 5)) return;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const result = await revokeVirtualKey(revokeTarget, revokeMode, revokeReason.trim() || 'Graceful drain revocation');
      setRevokeTarget(null);
      setRevokeConfirmName('');
      setRevokeReason('');
      await refresh();
      setNotice(t('access.keyRevoked', {count: formatNumber(result.severed_streams_count)}));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveKeyGrants(event: FormEvent) {
    event.preventDefault();
    if (!editingKey || draftPlanes.length === 0) return;
    const parsedRoutes = [...new Set(draftRoutesText.split(',').map(v => v.trim()).filter(Boolean))];
    if (parsedRoutes.length === 0) {
      setError(t('access.errAllowedRoutesRequired'));
      return;
    }
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await updateVirtualKey(editingKey, {
        allowed_planes: draftPlanes,
        allowed_routes: parsedRoutes,
        cidr_allowlist: parseCidrList(draftCidrText),
        attribution_tags: parseTagLines(draftTagsText),
      });
      setEditingKey(null);
      await refresh();
      setNotice(t('access.keyUpdated'));
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleAddMember(event: FormEvent) {
    event.preventDefault();
    const effectiveProjects = isOrgAdmin
      ? (memberRoles.some(r => teamAdminGrantableRoles.includes(r)) ? memberProjectIds : [])
      : (memberProjectIds.length > 0 ? memberProjectIds : projectId ? [projectId] : []);
    if (!canManage || !memberEmail.includes('@') || memberRoles.length === 0) return;
    if (!isOrgAdmin && effectiveProjects.length === 0) {
      setMemberError(t('access.errProjectScopeRequired'));
      return;
    }
    setBusy(true);
    setMemberError('');
    setError('');
    setNotice('');
    try {
      const created = await createMember(memberEmail.trim(), memberRoles, effectiveProjects);
      setAddMemberOpen(false);
      setMemberEmail('');
      setMemberRoles([]);
      setMemberProjectIds(projectId ? [projectId] : []);
      if (created.enrollment_token) {
        setIssuedEnrollment({email: created.email, token: created.enrollment_token});
      }
      await refresh();
      setNotice(t('access.memberAdded'));
    } catch (cause) {
      setMemberError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleIssueEnrollment(member: Member) {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const issued = await issueMemberEnrollmentToken(member.id);
      setIssuedEnrollment({email: member.email, token: issued.enrollment_token});
      await refresh();
    } catch (cause) {
      setError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveMemberRoles() {
    if (!editingMember || draftRoles.length === 0) return;
    if (editingMember.id === currentPrincipalId && draftRoles.some(r => !editingMember.roles.includes(r))) {
      setMemberError(t('access.errSelfEscalation'));
      return;
    }
    const effectiveProjects = isOrgAdmin
      ? (draftRoles.some(r => teamAdminGrantableRoles.includes(r)) ? draftProjectIds : [])
      : (draftProjectIds.length > 0 ? draftProjectIds : projectId ? [projectId] : []);
    if (!isOrgAdmin && effectiveProjects.length === 0) {
      setMemberError(t('access.errProjectScopeRequired'));
      return;
    }
    setBusy(true);
    setMemberError('');
    setError('');
    setNotice('');
    try {
      await updateMemberRoles(editingMember, draftRoles, effectiveProjects.length > 0 ? effectiveProjects : undefined);
      setEditingMember(null);
      await refresh();
      setNotice(t('access.rolesUpdated'));
    } catch (cause) {
      setMemberError(errText(cause, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('access.title')}</h1>
          <p className="tp-page-subtitle">{t('access.subtitle')}</p>
        </div>
        {canManage ? (
          <div className={activeTab === 'keys' && !loading && keys.length === 0 && environmentId ? 'tp-page-actions tp-header-cta-desktop' : 'tp-page-actions'}>
            {activeTab === 'federation' ? null : activeTab === 'keys' ? (
              <Button
                variant={!loading && keys.length === 0 && environmentId ? 'secondary' : 'primary'}
                size="sm"
                disabled={!environmentId}
                onClick={() => setIssueOpen(true)}
              >
                <Plus size={14} aria-hidden="true" />
                <span>{t('access.issueKey')}</span>
              </Button>
            ) : (
              <Button
                variant="primary"
                size="sm"
                onClick={() => {
                  setMemberError('');
                  setMemberProjectIds(projectId ? [projectId] : []);
                  setAddMemberOpen(true);
                }}
              >
                <UserPlus size={14} aria-hidden="true" />
                <span>{t('access.addMember')}</span>
              </Button>
            )}
          </div>
        ) : null}
      </div>

      <Tabs
        label={t('access.tabsLabel')}
        activeId={activeTab}
        onSelect={id => navigate(id === 'members' ? '/access/members' : id === 'federation' ? '/access/federation' : '/access/virtual-keys')}
        items={[
          {id: 'keys', label: t('access.tabKeys'), ...(keysRestricted || Boolean(keysLoadError) ? {} : {count: keys.length})},
          {id: 'members', label: t('access.tabMembers'), ...(canReadMembers ? {count: members.length} : {})},
          {id: 'federation', label: t('access.tabFederation')},
        ]}
      />

      {!environmentId && activeTab === 'keys' ? <Banner tone="info">{t('access.selectScopeBanner')}</Banner> : null}
      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}

      {activeTab === 'federation' ? (
        <FederationSection projectId={projectId} environmentId={environmentId} roles={roles} />
      ) : activeTab === 'keys' ? (
        <section className="tp-section">
          <SectionHeader
            title={t('access.envKeysTitle')}
            {...(keysRestricted || Boolean(keysLoadError) ? {} : {count: keys.length})}
          />
          {keysRestricted ? (
            <Banner tone="info" title={t('access.keysRestrictedTitle')}>
              {t('access.keysRestrictedDesc')}
            </Banner>
          ) : (
            <DataTable
              ariaLabel={t('access.keysAria')}
              loading={loading}
              rows={keys}
              rowKey={row => row.id}
              emptyTitle={keysLoadError ? t('common.requestFailed') : t('access.emptyKeysTitle')}
              emptyDescription={keysLoadError || t('access.emptyKeysDesc')}
              emptyAction={
                !keysLoadError && canManage && environmentId ? (
                  <Button variant="primary" size="md" onClick={() => setIssueOpen(true)}>
                    <Plus size={14} aria-hidden="true" />
                    <span>{t('access.issueKey')}</span>
                  </Button>
                ) : undefined
              }
            columns={[
              {id: 'name', header: t('common.name'), primary: true, width: '24%', render: row => <span style={{fontWeight: 600}}>{row.name}</span>},
              {id: 'key', header: t('access.col.prefixLast4'), width: '16%', render: row => <span className="mono">{row.key_prefix}…{row.last_four}</span>},
              {
                id: 'grants',
                header: t('access.col.grants'),
                width: '22%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span className="mono">{row.allowed_planes && row.allowed_planes.length > 0 ? row.allowed_planes.join(', ') : '—'}</span>
                    <span className="mono tp-muted">{(row.allowed_routes && row.allowed_routes.length > 0 ? row.allowed_routes : ['*']).join(', ')}</span>
                  </div>
                ),
              },
              {id: 'state', header: t('common.state'), width: '12%', render: row => <StatusPill tone={stateTone(row.state)} label={formatOperationalState(row.state)} />},
              {id: 'created', header: t('common.created'), width: '16%', render: row => <span className="num tp-muted">{formatDateTime(row.created_at)}</span>},
              {
                id: 'actions',
                header: t('common.actions'),
                width: '10%',
                render: row =>
                  row.state !== 'REVOKED' && (canManage || canEmergencyRevoke) ? (
                    <RowActionsMenu
                      label={t('common.actionsFor', {name: row.name})}
                      items={[
                        ...(canManage
                          ? [
                              {
                                id: 'editGrants',
                                label: t('access.action.editGrants'),
                                onClick: () => {
                                  setEditingKey(row);
                                  setDraftPlanes((row.allowed_planes && row.allowed_planes.length > 0 ? row.allowed_planes : []) as ('PROVIDER' | 'MCP' | 'A2A')[]);
                                  setDraftRoutesText((row.allowed_routes && row.allowed_routes.length > 0 ? row.allowed_routes : ['*']).join(', '));
                                  setDraftCidrText((row.cidr_allowlist ?? []).join(', '));
                                  setDraftTagsText(Object.entries(row.attribution_tags ?? {}).map(([k, v]) => `${k}=${v}`).join('\n'));
                                },
                              },
                              ...(row.state === 'CREATED_ACTIVE' || row.state === 'QUOTA_PAUSED'
                                ? [{id: 'suspend', label: t('access.action.suspendKey'), onClick: () => void handleSuspendKey(row)}]
                                : []),
                              {id: 'rotate', label: t('access.action.rotate'), onClick: () => setRotateTarget(row)},
                            ]
                          : []),
                        ...(canManage ? [{type: 'divider' as const}] : []),
                        {
                          id: 'revoke',
                          label: t('access.action.revoke'),
                          variant: 'destructive' as const,
                          onClick: () => {
                            setRevokeTarget(row);
                            setRevokeMode(canManage ? 'GRACEFUL_DRAIN' : 'EMERGENCY_ABORT_STREAMS');
                            setRevokeConfirmName('');
                            setRevokeReason('');
                          },
                        },
                      ]}
                    />
                  ) : null,
              },
            ]}
            />
          )}
        </section>
      ) : !canReadMembers ? (
        <Banner tone="info">{t('access.membersNoRead')}</Banner>
      ) : (
        <section className="tp-section">
          <SectionHeader title={t('access.orgMembersTitle')} count={members.length} />
          <DataTable
            ariaLabel={t('access.membersAria')}
            loading={loading}
            rows={members}
            rowKey={row => row.id}
            emptyTitle={t('access.emptyMembersTitle')}
            columns={[
              {
                id: 'email',
                header: t('access.col.principal'),
                primary: true,
                width: '32%',
                render: row => (
                  <div className="tp-stack-sm">
                    <span style={{fontWeight: 600}}>{row.email}</span>
                    {row.enrollment_pending ? (
                      <StatusPill tone="warn" label={t('access.enrollmentPending')} />
                    ) : row.has_password ? (
                      <StatusPill tone="ok" label={t('access.passwordActive')} />
                    ) : null}
                  </div>
                ),
              },
              {id: 'kind', header: t('common.kind'), width: '14%', render: row => <span className="mono">{tEnum('memberKind', row.kind)}</span>},
              {
                id: 'roles',
                header: t('access.col.assignedRoles'),
                width: '36%',
                render: row => (
                  <div className="tp-row">
                    {row.roles.map(role => <span key={role} className="tp-meta-tag">{t(`common.role.${role}`)}</span>)}
                  </div>
                ),
              },
              {
                id: 'actions',
                header: t('common.actions'),
                width: '18%',
                render: row =>
                  canManage ? (
                    <RowActionsMenu
                      label={t('access.memberActionsAria', {email: row.email})}
                      items={[
                        {
                          id: 'roles',
                          label: t('access.editRoles'),
                          onClick: () => {
                            setMemberError('');
                            setEditingMember(row);
                            setDraftRoles([...row.roles]);
                            setDraftProjectIds(row.project_ids && row.project_ids.length > 0 ? [...row.project_ids] : projectId ? [projectId] : []);
                          },
                        },
                        ...(row.kind === 'HUMAN'
                          ? [{
                              id: 'invite',
                              label: t('access.issueInviteToken'),
                              onClick: () => {
                                void handleIssueEnrollment(row);
                              },
                            }]
                          : []),
                      ]}
                    />
                  ) : null,
              },
            ]}
          />
        </section>
      )}

      {activeTab === 'keys' ? (
      <>
      <section className="tp-section" aria-label={t('access.tokensTitle')}>
        <SectionHeader title={t('access.tokensTitle')} count={tokens.length} />
        <p className="tp-muted">{t('access.tokensSubtitle')}</p>
        <DataTable
          ariaLabel={t('access.tokensTitle')}
          rows={tokens}
          rowKey={row => row.id}
          emptyTitle={t('access.tokensTitle')}
          columns={[
            {id: 'name', header: t('common.name'), primary: true, width: '26%', render: row => <span style={{fontWeight: 600}}>{row.name}</span>},
            {id: 'kind', header: t('common.kind'), width: '10%', render: row => <span className="mono">{tEnum('tokenKind', row.token_kind)}</span>},
            {id: 'prefix', header: t('access.col.prefixLast4'), width: '18%', render: row => <span className="mono">{row.prefix}…{row.last_four}</span>},
            {id: 'state', header: t('common.state'), width: '16%', render: row => <StatusPill tone={stateTone(row.state)} label={formatOperationalState(row.state)} />},
            {
              id: 'actions',
              header: t('common.actions'),
              width: '30%',
              render: row => row.state === 'REVOKED' ? null : (
                <span className="tp-row">
                  <Button variant="secondary" size="sm" disabled={busy} onClick={() => void handleRotateToken(row)}>{t('access.tokenRotate')}</Button>
                  <Button variant="danger" size="sm" disabled={busy} onClick={() => void handleRevokeToken(row)}>{t('access.tokenRevoke')}</Button>
                </span>
              ),
            },
          ]}
        />
        {canManage ? (
          <form className="tp-stack-sm" onSubmit={handleMintToken}>
            <TextField label={t('access.tokenName')} required value={tokenName} onChange={event => setTokenName(event.target.value)} />
            <SelectField
              label={t('common.kind')}
              value={tokenKind}
              onChange={next => setTokenKind(next as 'PAT' | 'SAK')}
              options={[
                {value: 'PAT', label: t('access.tokenKindPat')},
                {value: 'SAK', label: t('access.tokenKindSak')},
              ]}
            />
            <MultiSelectField
              label={t('access.tokenRoles')}
              value={tokenRoles}
              options={(['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER', 'DEVELOPER'] as Role[]).map(role => ({value: role, label: t(`common.role.${role}`)}))}
              onChange={next => setTokenRoles(next as Role[])}
            />
            {tokenRoles.length === 0 ? <p className="tp-muted" role="note">{t('access.rolesRequired')}</p> : null}
            <TextField label={t('access.cidrLabel')} hint={t('access.cidrHint')} value={tokenCidrText} onChange={event => setTokenCidrText(event.target.value)} />
            <TextField label={t('access.tokenTtlDays')} value={tokenTtlDays} onChange={event => setTokenTtlDays(event.target.value)} />
            <Button type="submit" variant="primary" loading={busy} disabled={!tokenName.trim() || tokenRoles.length === 0}>{t('access.mintToken')}</Button>
          </form>
        ) : null}
      </section>

      <section className="tp-section" aria-label={t('access.saTitle')}>
        <SectionHeader title={t('access.saTitle')} count={serviceAccounts.length} />
        <p className="tp-muted">{t('access.saSubtitle')}</p>
        <DataTable
          ariaLabel={t('access.saTitle')}
          rows={serviceAccounts}
          rowKey={row => row.id}
          emptyTitle={t('access.saTitle')}
          columns={[
            {id: 'name', header: t('common.name'), primary: true, width: '34%', render: row => <span style={{fontWeight: 600}}>{row.name}</span>},
            {id: 'status', header: t('common.state'), width: '18%', render: row => <StatusPill tone={stateTone(row.status)} label={formatOperationalState(row.status)} />},
            {id: 'roles', header: t('access.col.assignedRoles'), width: '24%', render: row => <span className="mono">{(row.roles ?? []).join(', ')}</span>},
            {
              id: 'actions',
              header: t('common.actions'),
              width: '24%',
              render: row => canManage ? (
                <span className="tp-row">
                  <Button variant="secondary" size="sm" disabled={busy} onClick={() => void handleMintSaKey(row)}>{t('access.saMintKey')}</Button>
                  <Button variant="danger" size="sm" disabled={busy} onClick={() => void handleDisableServiceAccount(row)}>{t('access.saDisable')}</Button>
                </span>
              ) : null,
            },
          ]}
        />
        {canManage ? (
          <form className="tp-stack-sm" onSubmit={handleCreateServiceAccount}>
            <TextField label={t('access.saName')} required value={saName} onChange={event => setSaName(event.target.value)} />
            <MultiSelectField
              label={t('access.tokenRoles')}
              value={saRoles}
              options={orgMemberRoles.map(role => ({value: role, label: t(`common.role.${role}`)}))}
              onChange={next => setSaRoles(next as Role[])}
            />
            {saRoles.length === 0 ? <p className="tp-muted" role="note">{t('access.rolesRequired')}</p> : null}
            <Button type="submit" variant="primary" loading={busy} disabled={!saName.trim() || saRoles.length === 0}>{t('access.saCreate')}</Button>
          </form>
        ) : null}
      </section>
      </>
      ) : null}

      <section className="tp-section" aria-label={t('access.mfaTitle')}>
        <SectionHeader title={t('access.mfaTitle')} count={mfaEnrollments.length} />
        <p className="tp-muted">{t('access.mfaSubtitle')}</p>
        {mfaEnrollments.length === 0 ? <p className="tp-muted">{t('access.mfaNone')}</p> : null}
        <DataTable
          ariaLabel={t('access.mfaTitle')}
          rows={mfaEnrollments}
          rowKey={row => row.id}
          emptyTitle={t('access.mfaTitle')}
          columns={[
            {id: 'factor', header: t('common.kind'), primary: true, width: '40%', render: row => <span className="mono">{row.factor_kind}{row.label ? ` — ${row.label}` : ''}</span>},
            {
              id: 'verified',
              header: t('common.state'),
              width: '30%',
              render: row => row.verified
                ? <StatusPill tone="ok" label={t('access.mfaVerified')} />
                : <StatusPill tone="warn" label={t('access.mfaPending')} />,
            },
            {
              id: 'actions',
              header: t('common.actions'),
              width: '30%',
              render: row => (
                <Button variant="danger" size="sm" disabled={busy} onClick={() => void handleMfaRevoke(row)}>{t('access.mfaRevoke')}</Button>
              ),
            },
          ]}
        />
        <div className="tp-stack-sm">
          <span className="tp-row">
            <Button variant="secondary" size="sm" loading={busy} onClick={() => void handleMfaEnrollTotpAccess()}>{t('login.mfaTotpEnroll')}</Button>
            <Button
              variant="secondary"
              size="sm"
              loading={busy}
              onClick={() => {
                setBusy(true);
                setError('');
                registerPasskey()
                  .then(async () => { await loadSecurityPanels(); })
                  .catch(cause => setError(errText(cause, t)))
                  .finally(() => setBusy(false));
              }}
            >
              {t('login.mfaPasskeyEnroll')}
            </Button>
            <Button
              variant="secondary"
              size="sm"
              loading={busy}
              onClick={() => {
                setBusy(true);
                setError('');
                enrollRecoveryCodes()
                  .then(issue => setMfaRecoveryCodes(issue.codes))
                  .catch(cause => setError(errText(cause, t)))
                  .finally(() => setBusy(false));
              }}
            >
              {t('login.mfaRecoveryGenerate')}
            </Button>
          </span>
          {mfaTotpStart ? (
            <>
              <p className="tp-muted">{t('login.mfaSecretLabel')}</p>
              <p className="mono">{mfaTotpStart.secret_base32}</p>
              {mfaTotpStart.otpauth_uri ? <p className="mono tp-muted">{mfaTotpStart.otpauth_uri}</p> : null}
              <TextField label={t('login.mfaCodeLabel')} value={mfaCode} disabled={busy} autoComplete="one-time-code" onChange={event => setMfaCode(event.target.value)} />
              <Button variant="primary" size="sm" loading={busy} disabled={!mfaCode.trim()} onClick={() => void handleMfaVerifyAccess()}>{t('login.mfaVerify')}</Button>
            </>
          ) : null}
          {mfaRecoveryCodes ? (
            <>
              <Banner tone="warn">{t('login.mfaRecoveryOnce')}</Banner>
              <div className="mono">
                {mfaRecoveryCodes.map(code => <div key={code}>{code}</div>)}
              </div>
            </>
          ) : null}
        </div>
      </section>

      <MfaStepUpDialog
        open={stepUpOpen}
        onClose={() => { setStepUpOpen(false); stepUpRetryRef.current = null; }}
        onVerified={() => {
          setStepUpOpen(false);
          const retry = stepUpRetryRef.current;
          stepUpRetryRef.current = null;
          if (retry) void retry().catch(cause => setError(errText(cause, t)));
        }}
      />

      <Modal
        open={tokenPlaintext !== null}
        dismissible={false}
        onClose={() => setTokenPlaintext(null)}
        title={t('access.tokenPlaintextOnce')}
        footer={<Button variant="primary" onClick={() => setTokenPlaintext(null)}>{t('common.done')}</Button>}
      >
        {tokenPlaintext ? <CodeBlock title={tokenPlaintext.name} code={tokenPlaintext.plaintext} /> : null}
      </Modal>

      <Drawer
        open={issueOpen}
        onClose={() => setIssueOpen(false)}
        title={t('access.issueTitle')}
        subtitle={t('access.issueSubtitle', {env: environmentId || t('common.none')})}
        footer={
          <>
            <Button variant="secondary" onClick={() => setIssueOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-issue-key-form" variant="primary" loading={busy} disabled={!keyName.trim() || allowedPlanes.length === 0 || allowedModels.length === 0}>
              {t('access.createKey')}
            </Button>
          </>
        }
      >
        <form id="tp-issue-key-form" className="tp-stack" onSubmit={handleIssueKey}>
          <TextField label={t('access.keyName')} required value={keyName} onChange={event => setKeyName(event.target.value)} />
          <MultiSelectField
            label={t('access.allowedPlanes')}
            placeholder={t('access.selectPlanes')}
            value={allowedPlanes}
            options={[
              {value: 'PROVIDER', label: 'PROVIDER (/v1/*)'},
              {value: 'MCP', label: 'MCP (/mcp/*)'},
              {value: 'A2A', label: 'A2A (/a2a/*)'},
            ]}
            onChange={next => setAllowedPlanes(next as ('PROVIDER' | 'MCP' | 'A2A')[])}
          />
          <TextField
            label={t('access.allowedRoutes')}
            hint={t('access.allowedRoutesHint')}
            placeholder="*, /a2a/*"
            value={allowedRoutesText}
            onChange={event => setAllowedRoutesText(event.target.value)}
          />
          <div className="tp-stack-sm">
            <CheckboxField label={t('access.allowAllModels')} checked={allowedModels.includes('*')} onChange={checked => setAllowedModels(checked ? ['*'] : [])} />
            {!allowedModels.includes('*') ? (
              <MultiSelectField
                label={t('access.allowedModels')}
                placeholder={t('access.chooseAllowedModels')}
                hasSearch
                hasClear
                value={allowedModels}
                options={availableModels.map(model => ({value: model.slug, label: model.slug}))}
                onChange={setAllowedModels}
              />
            ) : null}
          </div>
          <TextField
            label={t('access.allowedMcpTools')}
            hint={t('access.allowedMcpToolsHint')}
            value={allowedMcpToolsText}
            onChange={event => setAllowedMcpToolsText(event.target.value)}
          />
          <TextField
            label={t('access.cidrLabel')}
            hint={t('access.cidrHint')}
            placeholder="203.0.113.0/24"
            value={keyCidrText}
            onChange={event => setKeyCidrText(event.target.value)}
          />
          <TextField
            label={t('access.tagsLabel')}
            hint={t('access.tagsHint')}
            placeholder={'team=payments'}
            value={keyTagsText}
            onChange={event => setKeyTagsText(event.target.value)}
          />
          {allowedPlanes.length === 0 ? <p className="tp-muted" role="note">{t('access.planesRequired')}</p> : null}
        </form>
      </Drawer>

      <Modal
        open={editingKey !== null}
        onClose={() => setEditingKey(null)}
        title={t('access.editGrantsTitle', {name: editingKey?.name ?? ''})}
        footer={
          <>
            <Button variant="secondary" disabled={busy} onClick={() => setEditingKey(null)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-edit-key-grants-form" variant="primary" loading={busy} disabled={draftPlanes.length === 0}>
              {t('common.saveChanges')}
            </Button>
          </>
        }
      >
        <form id="tp-edit-key-grants-form" className="tp-stack" onSubmit={handleSaveKeyGrants}>
          <MultiSelectField
            label={t('access.allowedPlanes')}
            placeholder={t('access.selectPlanes')}
            value={draftPlanes}
            options={[
              {value: 'PROVIDER', label: 'PROVIDER (/v1/*)'},
              {value: 'MCP', label: 'MCP (/mcp/*)'},
              {value: 'A2A', label: 'A2A (/a2a/*)'},
            ]}
            onChange={next => setDraftPlanes(next as ('PROVIDER' | 'MCP' | 'A2A')[])}
          />
          <TextField
            label={t('access.allowedRoutes')}
            hint={t('access.allowedRoutesHint')}
            placeholder="*, /a2a/*"
            value={draftRoutesText}
            onChange={event => setDraftRoutesText(event.target.value)}
          />
          <TextField
            label={t('access.cidrLabel')}
            hint={t('access.cidrHint')}
            placeholder="203.0.113.0/24"
            value={draftCidrText}
            onChange={event => setDraftCidrText(event.target.value)}
          />
          <TextField
            label={t('access.tagsLabel')}
            hint={t('access.tagsHint')}
            placeholder={'team=payments'}
            value={draftTagsText}
            onChange={event => setDraftTagsText(event.target.value)}
          />
        </form>
      </Modal>

      <Modal
        open={createdKey !== null}
        dismissible={false}
        onClose={() => setCreatedKey(null)}
        title={t('access.storeKeyTitle')}
        subtitle={t('access.storeKeySubtitle')}
        footer={<Button variant="primary" onClick={() => setCreatedKey(null)}>{t('access.storeKeyConfirm')}</Button>}
      >
        {createdKey ? (
          <CodeBlock title={`${createdKey.name} (${createdKey.key_prefix}…${createdKey.last_four})`} code={createdKey.secret_key} />
        ) : null}
      </Modal>

      <ConfirmDialog
        open={rotateTarget !== null}
        onClose={() => setRotateTarget(null)}
        title={t('access.rotateTitle', {name: rotateTarget?.name ?? ''})}
        description={t('access.rotateDesc')}
        confirmLabel={t('access.action.rotate')}
        confirmVariant="primary"
        busy={busy}
        onConfirm={() => void handleRotate()}
      />

      <Modal
        open={revokeTarget !== null}
        onClose={() => !busy && setRevokeTarget(null)}
        title={t('access.revokeTitle', {name: revokeTarget?.name ?? ''})}
        subtitle={t('access.revokeSubtitle', {count: formatNumber(revokeTarget ? requestsByKey.get(revokeTarget.id) ?? 0 : 0)})}
        footer={
          <>
            <Button variant="secondary" disabled={busy} onClick={() => setRevokeTarget(null)}>{t('common.cancel')}</Button>
            <Button
              variant="danger"
              loading={busy}
              disabled={
                !revokeTarget ||
                (revokeMode === 'EMERGENCY_ABORT_STREAMS' && (revokeConfirmName !== revokeTarget.name || revokeReason.trim().length < 5))
              }
              onClick={() => void handleRevoke()}
            >
              {revokeMode === 'GRACEFUL_DRAIN' ? t('access.revokeGracefulBtn') : t('access.revokeEmergencyBtn')}
            </Button>
          </>
        }
      >
        <SelectField
          label={t('access.revocationMode')}
          value={revokeMode}
          onChange={next => setRevokeMode(next as typeof revokeMode)}
          options={[
            {
              value: 'GRACEFUL_DRAIN',
              label: t('access.modeGraceful'),
              disabled: !canManage,
            },
            {
              value: 'EMERGENCY_ABORT_STREAMS',
              label: t('access.modeEmergency'),
              disabled: !canEmergencyRevoke,
            },
          ]}
        />
        {revokeMode === 'EMERGENCY_ABORT_STREAMS' ? (
          <>
            <Banner tone="danger">{t('access.emergencyBanner')}</Banner>
            <TextField
              label={t('common.typeToConfirm', {value: revokeTarget?.name ?? ''})}
              value={revokeConfirmName}
              onChange={event => setRevokeConfirmName(event.target.value)}
            />
            <TextField
              label={t('access.auditReason')}
              value={revokeReason}
              onChange={event => setRevokeReason(event.target.value)}
            />
          </>
        ) : (
          <p className="tp-muted">{t('access.gracefulHint')}</p>
        )}
      </Modal>

      <Drawer
        open={addMemberOpen}
        onClose={() => {
          setAddMemberOpen(false);
          setMemberError('');
        }}
        title={t('access.addMemberTitle')}
        footer={
          <>
            <Button variant="secondary" onClick={() => setAddMemberOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit" form="tp-add-member-form" variant="primary" loading={busy} disabled={!memberEmail.includes('@') || memberRoles.length === 0}>
              {t('access.addMember')}
            </Button>
          </>
        }
      >
        <form id="tp-add-member-form" className="tp-stack" onSubmit={handleAddMember}>
          {memberError ? <Banner tone="danger">{memberError}</Banner> : null}
          <TextField label={t('access.memberEmail')} type="email" required value={memberEmail} onChange={event => setMemberEmail(event.target.value)} />
          <MultiSelectField
            label={t('access.assignRoles')}
            placeholder={t('access.selectRoles')}
            hasClear
            value={memberRoles}
            options={grantableMemberRoles.map(role => ({value: role, label: t(`common.role.${role}`)}))}
            onChange={next => setMemberRoles(next as Role[])}
          />
          {memberRoles.length === 0 ? <p className="tp-muted" role="note">{t('access.rolesRequired')}</p> : null}
          {projects.length > 0 && (!isOrgAdmin || memberRoles.some(r => teamAdminGrantableRoles.includes(r))) ? (
            <MultiSelectField
              label={t('access.memberProjects')}
              placeholder={t('access.selectMemberProjects')}
              value={memberProjectIds}
              options={projects.map(p => ({value: p.id, label: `${p.name} (${p.slug})`}))}
              onChange={setMemberProjectIds}
            />
          ) : null}
        </form>
      </Drawer>

      <Modal
        open={editingMember !== null}
        onClose={() => {
          setEditingMember(null);
          setMemberError('');
        }}
        title={t('access.editRolesTitle', {email: editingMember?.email ?? ''})}
        footer={
          <>
            <Button variant="secondary" disabled={busy} onClick={() => setEditingMember(null)}>{t('common.cancel')}</Button>
            <Button variant="primary" loading={busy} disabled={draftRoles.length === 0} onClick={() => void handleSaveMemberRoles()}>
              {t('access.saveRoles')}
            </Button>
          </>
        }
      >
        {editingMember ? (
          <div className="tp-stack-sm">
            {memberError ? <Banner tone="danger">{memberError}</Banner> : null}
            {editingMember.id === currentPrincipalId ? (
              <Banner tone="info">{t('access.selfServiceDisabled')}</Banner>
            ) : null}
            <MultiSelectField
              label={t('access.col.assignedRoles')}
              placeholder={t('access.selectRoles')}
              disabled={busy}
              value={draftRoles}
              options={grantableMemberRoles.map(role => ({
                value: role,
                label: t(`common.role.${role}`),
                disabled: editingMember.id === currentPrincipalId && !editingMember.roles.includes(role),
              }))}
              onChange={next => setDraftRoles(next as Role[])}
            />
            {projects.length > 0 && (!isOrgAdmin || draftRoles.some(r => teamAdminGrantableRoles.includes(r))) ? (
              <MultiSelectField
                label={t('access.memberProjects')}
                placeholder={t('access.selectMemberProjects')}
                disabled={busy}
                value={draftProjectIds}
                options={projects.map(p => ({value: p.id, label: `${p.name} (${p.slug})`}))}
                onChange={setDraftProjectIds}
              />
            ) : null}
          </div>
        ) : null}
      </Modal>

      <Modal
        open={issuedEnrollment !== null}
        onClose={() => setIssuedEnrollment(null)}
        title={t('access.enrollmentIssuedTitle', {email: issuedEnrollment?.email ?? ''})}
        footer={<Button variant="primary" onClick={() => setIssuedEnrollment(null)}>{t('common.done')}</Button>}
      >
        {issuedEnrollment ? (
          <div className="tp-stack-sm">
            <Banner tone="warn">{t('access.enrollmentOnceWarning')}</Banner>
            <CodeBlock
              title={t('access.enrollmentTokenLabel')}
              code={issuedEnrollment.token}
            />
            <CodeBlock
              title={t('access.enrollmentUrlLabel')}
              code={`${typeof window !== 'undefined' ? window.location.origin : ''}/login#enroll=${encodeURIComponent(issuedEnrollment.token)}`}
            />
          </div>
        ) : null}
      </Modal>
    </div>
  );
}

function parseCidrList(text: string): string[] {
  return [...new Set(text.split(/[\s,]+/).map(v => v.trim()).filter(Boolean))];
}

function parseTagLines(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const eq = trimmed.indexOf('=');
    if (eq <= 0) continue;
    out[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1).trim();
  }
  return out;
}

function errText(cause: unknown, t: (key: string) => string): string { return cause instanceof Error ? cause.message : t('common.requestFailed'); }
function isForbiddenError(cause: unknown): boolean {
  return Boolean(cause && typeof cause === 'object' && 'status' in cause && (cause as {status?: unknown}).status === 403);
}
