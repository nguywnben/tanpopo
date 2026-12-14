import type {ReactNode} from 'react';
import {useI18n} from '../../i18n/I18nProvider';
import {Banner} from '../primitives/index';
import './patterns.css';

/**
 * PG-014 guard: on missing capability or HTTP 403 render only a concise
 * localized access-restricted notice — never "0 items" counters,
 * EmptyState, or ungated CTAs (DOC-13 §3.2).
 */
export function PermissionBoundary({
  hasPermission,
  children,
  restrictedLabel,
}: {
  hasPermission: boolean;
  children: ReactNode;
  restrictedLabel?: string;
}) {
  const {t} = useI18n();
  if (!hasPermission) {
    return (
      <Banner tone="warn" title={restrictedLabel ?? t('common.accessRestricted')} />
    );
  }
  return <>{children}</>;
}

/**
 * Four-Eyes pending change banner (FEAT-068, BRULE-031): shows the JCS
 * payload digest and base ETag, and disables self-approval outright when
 * the approver is the proposer.
 */
export function FourEyesDiffBanner({
  proposerPrincipalId,
  approverPrincipalId,
  payloadJcsSha256,
  baseEtag,
  pendingLabel,
  selfApprovalLabel,
}: {
  proposerPrincipalId: string;
  approverPrincipalId?: string | null;
  payloadJcsSha256: string;
  baseEtag: string;
  pendingLabel: string;
  selfApprovalLabel: string;
}) {
  const selfApproval = approverPrincipalId != null && approverPrincipalId === proposerPrincipalId;
  return (
    <div className="tp-stack-sm">
      <Banner tone={selfApproval ? 'danger' : 'warn'} title={pendingLabel}>
        <span className="tp-pico-amount">{payloadJcsSha256}</span>
        <span className="tp-pico-amount">{baseEtag}</span>
      </Banner>
      {selfApproval ? <Banner tone="danger" title={selfApprovalLabel} /> : null}
    </div>
  );
}
