// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0060 workforce federation console (FEAT-061..064): identity
// providers with handshake test, group-to-role mappings, SCIM tokens,
// inbound WIF trust policies, and ABAC expression preview (read-only
// server verdict, no client-side evaluation).
import {useCallback, useEffect, useState} from 'react';
import {useI18n} from '../../i18n/I18nProvider';
import {
  Banner,
  Button,
  CheckboxField,
  CodeBlock,
  RowActionsMenu,
  SectionHeader,
  SelectField,
  TextField,
} from '../../ui/primitives';
import {
  createIdentityProvider,
  createScimToken,
  createWifTrustPolicy,
  deleteIdentityProvider,
  listIdentityProviders,
  listScimTokens,
  listWifTrustPolicies,
  revokeScimToken,
  rotateScimToken,
  testIdentityProvider,
  updateWifTrustPolicy,
  validatePolicyExpression,
  type GroupRoleMapping,
  type IdentityProvider,
  type ScimToken,
  type WifTrustPolicy,
} from './federationClient';

type Role = string;

const grantableRoles = ['DEVELOPER', 'TEAM_ADMIN', 'SECURITY_REVIEWER', 'FINOPS_VIEWER', 'ORG_OWNER'];

export function FederationSection({projectId, environmentId, roles}: {projectId: string; environmentId: string; roles: Role[]}) {
  const {t} = useI18n();
  const canWrite = roles.includes('OPERATOR') || roles.includes('ORG_OWNER');
  const [idps, setIdps] = useState<IdentityProvider[]>([]);
  const [tokens, setTokens] = useState<ScimToken[]>([]);
  const [policies, setPolicies] = useState<WifTrustPolicy[]>([]);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const [freshScimToken, setFreshScimToken] = useState<string | null>(null);
  const [freshScimLabel, setFreshScimLabel] = useState('');

  // IdP create form
  const [idpProtocol, setIdpProtocol] = useState('OIDC_PKCE');
  const [idpSlug, setIdpSlug] = useState('');
  const [idpName, setIdpName] = useState('');
  const [idpIssuer, setIdpIssuer] = useState('');
  const [idpSso, setIdpSso] = useState('');
  const [idpAcs, setIdpAcs] = useState('');
  const [idpMeta, setIdpMeta] = useState('');
  const [idpClient, setIdpClient] = useState('');
  const [idpEnforce, setIdpEnforce] = useState(false);
  const [mapGroup, setMapGroup] = useState('');
  const [mapRole, setMapRole] = useState('DEVELOPER');
  const [mappings, setMappings] = useState<GroupRoleMapping[]>([]);

  // SCIM form
  const [scimName, setScimName] = useState('');

  // WIF form
  const [wifName, setWifName] = useState('');
  const [wifIssuer, setWifIssuer] = useState('');
  const [wifAudience, setWifAudience] = useState('');
  const [wifPin, setWifPin] = useState('');
  const [wifPlanes, setWifPlanes] = useState('PROVIDER');

  // ABAC preview
  const [expression, setExpression] = useState('target.region == "EU" && principal.mfa_verified');
  const [verdict, setVerdict] = useState<string | null>(null);

  const refresh = useCallback(async () => {
    try {
      const [a, b, c] = await Promise.all([listIdentityProviders(), listScimTokens(), listWifTrustPolicies()]);
      setIdps(a);
      setTokens(b);
      setPolicies(c);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const run = async (fn: () => Promise<void>, ok?: string) => {
    setBusy(true);
    setError('');
    try {
      await fn();
      if (ok) setNotice(ok);
      await refresh();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const handleCreateIdp = () => void run(async () => {
    await createIdentityProvider({
      protocol_kind: idpProtocol as 'OIDC_PKCE' | 'SAML_2_0',
      slug: idpSlug.trim(),
      display_name: idpName.trim(),
      issuer_url: idpIssuer.trim(),
      sso_url: idpSso.trim(),
      acs_url: idpAcs.trim(),
      metadata_url: idpMeta.trim() || undefined,
      client_id: idpClient.trim() || undefined,
      group_role_mappings: mappings,
      enforce_sso_only: idpEnforce,
      handshake_verified: false,
    });
    setIdpSlug('');
    setIdpName('');
    setMappings([]);
  }, t('access.federation.idpCreated'));

  const handleValidate = () => void run(async () => {
    const result = await validatePolicyExpression(expression);
    const fields = (result.referenced_fields as string[] | undefined) ?? [];
    setVerdict(fields.length > 0 ? fields.join(', ') : '—');
  });

  return (
    <>
      {error ? <Banner tone="danger">{error}</Banner> : null}
      {notice ? <Banner tone="ok">{notice}</Banner> : null}

      <section className="tp-section" aria-label={t('access.federation.idpTitle')}>
        <SectionHeader title={t('access.federation.idpTitle')} count={idps.length} />
        <p className="tp-muted">{t('access.federation.idpSubtitle')}</p>
        <ul className="tp-stack">
          {idps.map(idp => (
            <li key={idp.id} className="tp-row">
              <span>
                <strong>{idp.display_name}</strong>{' '}
                <span className="mono">{idp.protocol_kind} · {idp.slug}</span>{' '}
                {idp.handshake_verified ? t('access.federation.handshakeVerified') : t('access.federation.handshakePending')}
                {idp.enforce_sso_only ? ` · ${t('access.federation.ssoOnly')}` : ''}
              </span>
              {canWrite ? (
                <RowActionsMenu
                  label={t('common.actions')}
                  items={[
                    {
                      id: 'test',
                      label: t('access.federation.testHandshake'),
                      onClick: () => void run(async () => { await testIdentityProvider(idp.id ?? ''); }, t('access.federation.handshakeOk')),
                    },
                    {
                      id: 'delete',
                      label: t('common.delete'),
                      variant: 'destructive' as const,
                      onClick: () => void run(async () => { await deleteIdentityProvider(idp.id ?? '', idp.version ?? 1); }),
                    },
                  ]}
                />
              ) : null}
            </li>
          ))}
        </ul>
        {canWrite ? (
          <form className="tp-stack" onSubmit={event => { event.preventDefault(); handleCreateIdp(); }}>
            <SelectField
              label={t('access.federation.protocol')}
              value={idpProtocol}
              options={[
                {value: 'OIDC_PKCE', label: 'OIDC (PKCE)'},
                {value: 'SAML_2_0', label: 'SAML 2.0'},
              ]}
              onChange={value => setIdpProtocol(value)}
            />
            <TextField label={t('access.federation.slug')} required value={idpSlug} onChange={event => setIdpSlug(event.target.value)} />
            <TextField label={t('access.federation.displayName')} required value={idpName} onChange={event => setIdpName(event.target.value)} />
            <TextField label={t('access.federation.issuerUrl')} value={idpIssuer} onChange={event => setIdpIssuer(event.target.value)} />
            <TextField label={t('access.federation.ssoUrl')} value={idpSso} onChange={event => setIdpSso(event.target.value)} />
            <TextField label={t('access.federation.acsUrl')} value={idpAcs} onChange={event => setIdpAcs(event.target.value)} />
            <TextField label={t('access.federation.metadataUrl')} value={idpMeta} onChange={event => setIdpMeta(event.target.value)} />
            {idpProtocol === 'OIDC_PKCE' ? (
              <TextField label={t('access.federation.clientId')} value={idpClient} onChange={event => setIdpClient(event.target.value)} />
            ) : null}
            <div className="tp-row">
              <TextField label={t('access.federation.mapGroup')} value={mapGroup} onChange={event => setMapGroup(event.target.value)} />
              <SelectField
                label={t('access.federation.mapRole')}
                value={mapRole}
                options={grantableRoles.map(role => ({value: role, label: role}))}
                onChange={value => setMapRole(value)}
              />
              <Button
                variant="secondary"
                size="md"
                disabled={!mapGroup.trim()}
                onClick={() => {
                  setMappings(prev => [...prev, {group: mapGroup.trim(), scope_type: 'ORG', scope_id: '', role_name: mapRole}]);
                  setMapGroup('');
                }}
              >
                {t('access.federation.addMapping')}
              </Button>
            </div>
            {mappings.length > 0 ? (
              <p className="tp-muted">{mappings.map(m => `${m.group} → ${m.role_name}`).join(', ')}</p>
            ) : null}
            <CheckboxField label={t('access.federation.enforceSso')} checked={idpEnforce} onChange={checked => setIdpEnforce(checked)} />
            <Button variant="primary" size="md" type="submit" loading={busy} disabled={!idpSlug.trim() || !idpName.trim()}>
              {t('access.federation.createIdp')}
            </Button>
          </form>
        ) : null}
      </section>

      <section className="tp-section" aria-label={t('access.federation.scimTitle')}>
        <SectionHeader title={t('access.federation.scimTitle')} count={tokens.length} />
        <p className="tp-muted">{t('access.federation.scimSubtitle')}</p>
        {freshScimToken ? <CodeBlock title={freshScimLabel} code={freshScimToken} /> : null}
        <ul className="tp-stack">
          {tokens.map(tok => (
            <li key={tok.id} className="tp-row">
              <span>
                <strong>{tok.name}</strong> <span className="mono">{tok.token_prefix}…</span> · {tok.state}
              </span>
              {canWrite && tok.state !== 'REVOKED' ? (
                <RowActionsMenu
                  label={t('common.actions')}
                  items={[
                    {
                      id: 'rotate',
                      label: t('access.federation.rotateToken'),
                      onClick: () => void run(async () => {
                        const rotated = await rotateScimToken(tok.id ?? '');
                        const raw = rotated.token as string | undefined;
                        if (raw) {
                          setFreshScimToken(raw);
                          setFreshScimLabel(tok.name ?? '');
                        }
                      }),
                    },
                    {
                      id: 'revoke',
                      label: t('access.federation.revokeToken'),
                      variant: 'destructive' as const,
                      onClick: () => void run(async () => { await revokeScimToken(tok.id ?? ''); }),
                    },
                  ]}
                />
              ) : null}
            </li>
          ))}
        </ul>
        {canWrite ? (
          <form className="tp-stack" onSubmit={event => {
            event.preventDefault();
            void run(async () => {
              const created = await createScimToken(scimName.trim());
              if (created.token) {
                setFreshScimToken(created.token);
                setFreshScimLabel(created.name ?? scimName.trim());
              }
              setScimName('');
            });
          }}>
            <TextField label={t('access.federation.scimName')} required value={scimName} onChange={event => setScimName(event.target.value)} />
            <Button variant="primary" size="md" type="submit" loading={busy} disabled={!scimName.trim()}>
              {t('access.federation.createScimToken')}
            </Button>
          </form>
        ) : null}
      </section>

      <section className="tp-section" aria-label={t('access.federation.wifTitle')}>
        <SectionHeader title={t('access.federation.wifTitle')} count={policies.length} />
        <p className="tp-muted">{t('access.federation.wifSubtitle')}</p>
        <ul className="tp-stack">
          {policies.map(policy => (
            <li key={policy.id} className="tp-row">
              <span>
                <strong>{policy.name}</strong> <span className="mono">{policy.issuer_url}</span> · {policy.allowed_planes} ·{' '}
                {policy.enabled ? t('access.federation.policyEnabled') : t('access.federation.policyDisabled')}
              </span>
              {canWrite ? (
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => void run(async () => {
                    await updateWifTrustPolicy(policy.id ?? '', policy.version ?? 1, {enabled: !policy.enabled});
                  })}
                >
                  {policy.enabled ? t('access.federation.suspendPolicy') : t('access.federation.resumePolicy')}
                </Button>
              ) : null}
            </li>
          ))}
        </ul>
        {canWrite ? (
          <form className="tp-stack" onSubmit={event => {
            event.preventDefault();
            void run(async () => {
              await createWifTrustPolicy({
                name: wifName.trim(),
                project_id: projectId,
                env_id: environmentId,
                issuer_url: wifIssuer.trim(),
                audience: wifAudience.trim(),
                subject_pin_expr: wifPin.trim(),
                allowed_planes: wifPlanes.trim(),
                max_ttl_ms: 900000,
                enabled: true,
              });
              setWifName('');
            }, t('access.federation.wifCreated'));
          }}>
            <TextField label={t('access.federation.wifName')} required value={wifName} onChange={event => setWifName(event.target.value)} />
            <TextField label={t('access.federation.wifIssuer')} required value={wifIssuer} onChange={event => setWifIssuer(event.target.value)} />
            <TextField label={t('access.federation.wifAudience')} required value={wifAudience} onChange={event => setWifAudience(event.target.value)} />
            <TextField label={t('access.federation.wifPin')} required value={wifPin} onChange={event => setWifPin(event.target.value)} />
            <TextField label={t('access.federation.wifPlanes')} value={wifPlanes} onChange={event => setWifPlanes(event.target.value)} />
            <Button variant="primary" size="md" type="submit" loading={busy} disabled={!projectId || !environmentId || !wifName.trim() || !wifIssuer.trim() || !wifAudience.trim() || !wifPin.trim()}>
              {t('access.federation.createWifPolicy')}
            </Button>
          </form>
        ) : null}
      </section>

      <section className="tp-section" aria-label={t('access.federation.abacTitle')}>
        <SectionHeader title={t('access.federation.abacTitle')} />
        <p className="tp-muted">{t('access.federation.abacSubtitle')}</p>
        <TextField label={t('access.federation.expression')} value={expression} onChange={event => setExpression(event.target.value)} />
        <Button variant="secondary" size="md" loading={busy} disabled={!expression.trim()} onClick={handleValidate}>
          {t('access.federation.validateExpression')}
        </Button>
        {verdict ? <p className="tp-muted">{t('access.federation.referencedFields')}: <span className="mono">{verdict}</span></p> : null}
      </section>
    </>
  );
}
