import {useState} from 'react';
import {useI18n} from '../../i18n/I18nProvider';
import {Banner, Button, TextField} from '../../ui/primitives';
import {Modal} from '../../ui/primitives/Overlays';
import {assertPasskey, verifyMfaCode} from './mfaClient';

// Reusable step-up dialog: destructive actions rejected with
// mfa_step_up_required re-prompt here, then the caller retries the action.
export function MfaStepUpDialog({
  open,
  onClose,
  onVerified,
}: {
  open: boolean;
  onClose: () => void;
  onVerified: () => void;
}) {
  const {t} = useI18n();
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  async function handleCode() {
    if (!code.trim() || busy) return;
    setBusy(true);
    setError('');
    try {
      try {
        await verifyMfaCode('TOTP_SHA1', code.trim());
      } catch {
        await verifyMfaCode('RECOVERY_CODE_SET', code.trim());
      }
      setCode('');
      onVerified();
    } catch (cause) {
      setError(cause instanceof Error && 'code' in cause && (cause as {code?: string}).code === 'mfa_not_configured'
        ? t('login.errMfaNotConfigured')
        : t('login.errMfaInvalid'));
    } finally {
      setBusy(false);
    }
  }

  async function handlePasskey() {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      await assertPasskey();
      onVerified();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('login.errMfaInvalid'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t('common.stepUpTitle')}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>{t('common.cancel')}</Button>
          <Button variant="primary" loading={busy} disabled={!code.trim()} onClick={() => void handleCode()}>
            {t('common.stepUpVerify')}
          </Button>
        </>
      }
    >
      <div className="tp-stack" role="form" aria-label={t('common.stepUpTitle')}>
        <p className="tp-muted">{t('common.stepUpDesc')}</p>
        {error ? <Banner tone="danger">{error}</Banner> : null}
        <TextField
          label={t('common.stepUpCode')}
          value={code}
          disabled={busy}
          autoComplete="one-time-code"
          onChange={event => setCode(event.target.value)}
        />
        <Button variant="secondary" loading={busy} onClick={() => void handlePasskey()}>
          {t('common.stepUpPasskey')}
        </Button>
      </div>
    </Modal>
  );
}

// Helper for pages: true when an apiError carries the step-up code.
export function isStepUpError(cause: unknown): boolean {
  return cause instanceof Error && 'code' in cause && (cause as {code?: string}).code === 'mfa_step_up_required';
}

