import {useEffect, useState, type FormEvent} from 'react';
import {Moon, Sun} from 'lucide-react';
import {api, enrollLocalMember, rememberCsrfToken} from '../../api/client';
import {enrollRecoveryCodes, enrollTotp, listMfaEnrollments, registerPasskey, verifyMfaCode, type RecoveryIssue, type TotpStart} from './mfaClient';
import {useI18n} from '../../i18n/I18nProvider';
import {LanguageSelector} from '../../i18n/LanguageSelector';
import {Link, useRouter} from '../../router/RouterContext';
import {useThemeMode} from '../../ui/theme';
import {Banner, Button, IconButton, Tabs, TextField} from '../../ui/primitives';
import {TanpopoBrand} from '../../ui/primitives/TanpopoBrand';

function readLoginQueryParams(): {enrollToken: string; sessionExpired: boolean; hasUrlEnroll: boolean} {
  if (typeof window === 'undefined') return {enrollToken: '', sessionExpired: false, hasUrlEnroll: false};
  try {
    const sp = new URLSearchParams(window.location.search);
    const hp = new URLSearchParams(window.location.hash.replace(/^#/, ''));
    const hashToken = (hp.get('enroll') ?? '').trim();
    const queryToken = (sp.get('enroll') ?? '').trim();
    const enrollToken = hashToken || queryToken;
    return {
      enrollToken,
      sessionExpired: sp.get('reason') === 'session_expired',
      hasUrlEnroll: Boolean(hashToken || queryToken),
    };
  } catch {
    return {enrollToken: '', sessionExpired: false, hasUrlEnroll: false};
  }
}

export function LoginPage() {
  const {navigate} = useRouter();
  const {theme, toggleTheme} = useThemeMode();
  const {t} = useI18n();
  const [initialQuery] = useState(() => readLoginQueryParams());
  const [mode, setMode] = useState<'login' | 'enroll'>(initialQuery.enrollToken ? 'enroll' : 'login');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [enrollToken, setEnrollToken] = useState(initialQuery.enrollToken);
  const [enrollPassword, setEnrollPassword] = useState('');
  const [enrollConfirm, setEnrollConfirm] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [mfaGate, setMfaGate] = useState<'enroll' | 'stepup' | null>(null);
  const [totpStart, setTotpStart] = useState<TotpStart | null>(null);
  const [recoveryIssue, setRecoveryIssue] = useState<RecoveryIssue | null>(null);
  const [mfaCode, setMfaCode] = useState('');
  const [mfaBusy, setMfaBusy] = useState(false);
  const [mfaError, setMfaError] = useState('');

  useEffect(() => {
    if (!initialQuery.hasUrlEnroll || typeof window === 'undefined') return;
    try {
      const sp = new URLSearchParams(window.location.search);
      sp.delete('enroll');
      const hp = new URLSearchParams(window.location.hash.replace(/^#/, ''));
      hp.delete('enroll');
      const nextSearch = sp.toString();
      const nextHash = hp.toString();
      const cleaned = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ''}${nextHash ? `#${nextHash}` : ''}`;
      window.history.replaceState(window.history.state, '', cleaned);
    } catch {
      // Ignore history errors in non-standard environments.
    }
  }, [initialQuery.hasUrlEnroll]);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !email.trim() || !password) return;
    setBusy(true);
    setError('');
    setMfaError('');
    try {
      const result = await api.POST('/admin/v1/auth/login', {body: {email: email.trim(), password}});
      const body = (result.data ?? result.error) as unknown as {
        csrf_token?: string;
        mfa_verified?: boolean;
        mfa_enrollment_required?: boolean;
        password_rotation_required?: boolean;
      } | undefined;
      if (body?.csrf_token) rememberCsrfToken(body.csrf_token);
      setPassword('');
      if (!result.response.ok) {
        // FEAT-060 interstitial gates: cookie issued, login incomplete.
        if (body?.password_rotation_required) {
          setError(t('login.errPasswordRotation'));
          return;
        }
        if (body?.mfa_enrollment_required) {
          setMfaGate('enroll');
          return;
        }
        throw new Error(t('login.errInvalidCredentials'));
      }
      // Enrolled operators must assert step-up before general API use.
      if (body && body.mfa_verified === false) {
        try {
          const enrollments = await listMfaEnrollments();
          if (enrollments.length > 0) {
            setMfaGate('stepup');
            return;
          }
        } catch {
          // Non-fatal: server-side gates still enforce on protected calls.
        }
      }
      navigate('/overview', {replace: true});
    } catch (cause) {
      setPassword('');
      setError(formatLoginError(cause, t));
    } finally {
      setBusy(false);
    }
  }

  async function handleMfaVerifyCode() {
    if (mfaBusy || !mfaCode.trim()) return;
    setMfaBusy(true);
    setMfaError('');
    try {
      try {
        await verifyMfaCode('TOTP_SHA1', mfaCode.trim());
      } catch {
        await verifyMfaCode('RECOVERY_CODE_SET', mfaCode.trim());
      }
      setMfaCode('');
      navigate('/overview', {replace: true});
    } catch {
      setMfaError(t('login.errMfaInvalid'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleMfaEnrollTotp() {
    if (mfaBusy) return;
    setMfaBusy(true);
    setMfaError('');
    try {
      setTotpStart(await enrollTotp());
    } catch (cause) {
      setMfaError(cause instanceof Error ? cause.message : t('login.errMfaInvalid'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleMfaEnrollPasskey() {
    if (mfaBusy) return;
    setMfaBusy(true);
    setMfaError('');
    try {
      await registerPasskey();
      navigate('/overview', {replace: true});
    } catch (cause) {
      setMfaError(cause instanceof Error ? cause.message : t('login.errMfaInvalid'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleMfaRecovery() {
    if (mfaBusy) return;
    setMfaBusy(true);
    setMfaError('');
    try {
      setRecoveryIssue(await enrollRecoveryCodes());
    } catch (cause) {
      setMfaError(cause instanceof Error ? cause.message : t('login.errMfaInvalid'));
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleEnrollSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !enrollToken.trim() || !enrollPassword) return;
    if (enrollPassword.length < 12) {
      setError(t('login.errWeakPassword'));
      return;
    }
    if (enrollPassword !== enrollConfirm) {
      setError(t('login.errPasswordMismatch'));
      return;
    }
    setBusy(true);
    setError('');
    try {
      await enrollLocalMember(enrollToken.trim(), enrollPassword);
      setEnrollToken('');
      setEnrollPassword('');
      setEnrollConfirm('');
      navigate('/overview', {replace: true});
    } catch (cause) {
      setEnrollPassword('');
      setEnrollConfirm('');
      setError(formatLoginError(cause, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="tp-auth-page">
      <div className="tp-auth-panel">
        <div className="tp-auth-head">
          <TanpopoBrand className="tp-auth-brand" />
          <div className="tp-auth-controls">
            <LanguageSelector id="login-language-selector" />
            <IconButton variant="secondary" label={theme === 'dark' ? t('common.switchToLightTheme') : t('common.switchToDarkTheme')} onClick={toggleTheme}>
              {theme === 'dark' ? <Sun size={15} aria-hidden="true" /> : <Moon size={15} aria-hidden="true" />}
            </IconButton>
          </div>
        </div>

        <div className="tp-stack-sm">
          <h1>{mode === 'enroll' ? t('login.enrollTitle') : t('login.title')}</h1>
          <p className="tp-muted">{mode === 'enroll' ? t('login.enrollSubtitle') : t('login.subtitle')}</p>
        </div>

        {mfaGate ? (
          <section className="tp-stack" aria-label={t('login.mfaTitle')}>
            <h2>{mfaGate === 'enroll' ? t('login.mfaEnrollTitle') : t('login.mfaTitle')}</h2>
            <p className="tp-muted">{mfaGate === 'enroll' ? t('login.mfaEnrollSubtitle') : t('login.mfaSubtitle')}</p>
            {mfaError ? <Banner tone="danger">{mfaError}</Banner> : null}
            <div aria-live="polite" className="tp-stack-sm">
              {mfaGate === 'enroll' && !totpStart ? (
                <>
                  <Button type="button" variant="primary" loading={mfaBusy} onClick={() => void handleMfaEnrollTotp()}>
                    {t('login.mfaTotpEnroll')}
                  </Button>
                  <Button type="button" variant="secondary" loading={mfaBusy} onClick={() => void handleMfaEnrollPasskey()}>
                    {t('login.mfaPasskeyEnroll')}
                  </Button>
                  <Button type="button" variant="secondary" loading={mfaBusy} onClick={() => void handleMfaRecovery()}>
                    {t('login.mfaRecoveryGenerate')}
                  </Button>
                </>
              ) : null}
              {totpStart ? (
                <>
                  <p className="tp-muted">{t('login.mfaSecretLabel')}</p>
                  <p className="mono">{totpStart.secret_base32}</p>
                  {totpStart.otpauth_uri ? <p className="mono tp-muted">{totpStart.otpauth_uri}</p> : null}
                </>
              ) : null}
              {recoveryIssue ? (
                <>
                  <Banner tone="warn">{t('login.mfaRecoveryOnce')}</Banner>
                  <div className="mono">
                    {recoveryIssue.codes.map(code => <div key={code}>{code}</div>)}
                  </div>
                  <Button type="button" variant="primary" onClick={() => navigate('/overview', {replace: true})}>
                    {t('login.mfaContinue')}
                  </Button>
                </>
              ) : null}
              {!recoveryIssue ? (
                <>
                  <TextField
                    label={t('login.mfaCodeLabel')}
                    value={mfaCode}
                    disabled={mfaBusy}
                    autoComplete="one-time-code"
                    onChange={event => setMfaCode(event.target.value)}
                  />
                  <Button type="button" variant="primary" loading={mfaBusy} disabled={!mfaCode.trim()} onClick={() => void handleMfaVerifyCode()}>
                    {t('login.mfaVerify')}
                  </Button>
                  {mfaGate === 'stepup' ? (
                    <>
                      <Button type="button" variant="secondary" loading={mfaBusy} onClick={() => void handleMfaEnrollPasskey()}>
                        {t('login.mfaPasskeyEnroll')}
                      </Button>
                      <Button type="button" variant="secondary" onClick={() => navigate('/overview', {replace: true})}>
                        {t('login.mfaSkip')}
                      </Button>
                    </>
                  ) : null}
                </>
              ) : null}
            </div>
          </section>
        ) : null}

        {!mfaGate ? (<>
        <Tabs
          label={t('login.modeTabsLabel')}
          activeId={mode}
          onSelect={next => {
            setMode(next as 'login' | 'enroll');
            setError('');
          }}
          items={[
            {id: 'login', label: t('login.tabSignIn')},
            {id: 'enroll', label: t('login.tabEnroll')},
          ]}
        />

        {initialQuery.sessionExpired && !error ? (
          <Banner tone="warn" title={t('login.sessionExpiredTitle')}>{t('login.sessionExpiredDesc')}</Banner>
        ) : null}

        {error ? <Banner tone="danger" title={mode === 'enroll' ? t('login.enrollFailedTitle') : t('login.failedTitle')}>{error}</Banner> : null}

        {mode === 'login' ? (
          <form className="tp-stack" onSubmit={handleSubmit}>
            <TextField
              label={t('login.emailLabel')}
              type="email"
              autoComplete="username"
              required
              value={email}
              disabled={busy}
              onChange={event => setEmail(event.target.value)}
            />
            <TextField
              label={t('login.passwordLabel')}
              type="password"
              autoComplete="current-password"
              required
              value={password}
              disabled={busy}
              onChange={event => setPassword(event.target.value)}
            />
            <Button type="submit" variant="primary" loading={busy} disabled={!email.trim() || !password}>
              {busy ? t('login.submitting') : t('login.submit')}
            </Button>
          </form>
        ) : (
          <form className="tp-stack" onSubmit={handleEnrollSubmit}>
            <TextField
              label={t('login.enrollTokenLabel')}
              type="text"
              autoComplete="one-time-code"
              required
              placeholder="tpen_..."
              value={enrollToken}
              disabled={busy}
              onChange={event => setEnrollToken(event.target.value)}
            />
            <TextField
              label={t('login.newPasswordLabel')}
              type="password"
              autoComplete="new-password"
              required
              hint={t('login.passwordMinLengthHint')}
              value={enrollPassword}
              disabled={busy}
              onChange={event => setEnrollPassword(event.target.value)}
            />
            <TextField
              label={t('login.confirmPasswordLabel')}
              type="password"
              autoComplete="new-password"
              required
              value={enrollConfirm}
              disabled={busy}
              onChange={event => setEnrollConfirm(event.target.value)}
            />
            <Button type="submit" variant="primary" loading={busy} disabled={!enrollToken.trim() || !enrollPassword || !enrollConfirm}>
              {busy ? t('login.enrolling') : t('login.enrollSubmit')}
            </Button>
          </form>
        )}
        </>) : null}

        <hr className="tp-divider" />
        <p className="tp-muted">
          {t('login.newInstance')} <Link href="/setup" className="tp-link">{t('login.runSetup')}</Link>
        </p>
      </div>
    </main>
  );
}

function formatLoginError(cause: unknown, t: (key: string) => string): string {
  if (cause instanceof Error) {
    const code = 'code' in cause && typeof cause.code === 'string' ? cause.code : '';
    if (code === 'auth_rate_limited') return t('login.errRateLimited');
    if (code === 'invalid_credentials') return t('login.errInvalidCredentials');
    if (code === 'invalid_enrollment_token') return t('login.errInvalidEnrollToken');
    if (code === 'weak_password') return t('login.errWeakPassword');
    return cause.message;
  }
  return t('login.errUnreachable');
}
