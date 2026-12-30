import {useI18n} from '../i18n/I18nProvider';
import {Banner, Button, CodeBlock} from '../ui/primitives';
import {Modal} from '../ui/primitives/Overlays';

/**
 * PG-004 console side (FEAT-120): shared optimistic-concurrency
 * conflict surface for lifecycle mutations (Deprecate / Drain /
 * Disable / Retire / Delete). On HTTP 409 `optimistic_lock_conflict`
 * the caller passes the attempted draft plus the server's latest
 * resource (`error.current_resource`) for a side-by-side diff; on
 * blocked deletions (`resource_in_use` / holds remaining) the caller
 * passes `blockedMessage` (or `inUseIds` for the blast-radius list).
 */
export function LifecycleConflictDialog({
  open,
  onClose,
  onReload,
  draft,
  current,
  blockedMessage,
  inUseIds,
}: {
  open: boolean;
  onClose: () => void;
  /** Reload the latest server state and retry from fresh data. */
  onReload?: () => void;
  draft?: unknown;
  current?: unknown;
  blockedMessage?: string | null;
  inUseIds?: ReadonlyArray<string> | null;
}) {
  const {t} = useI18n();
  const showDiff = draft !== undefined && current !== undefined && current !== null;
  return (
    <Modal
      open={open}
      onClose={onClose}
      size="lg"
      title={t('lifecycle.conflictTitle')}
      subtitle={t('lifecycle.conflictDesc')}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>{t('common.close')}</Button>
          {onReload ? (
            <Button variant="primary" onClick={onReload}>{t('common.refresh')}</Button>
          ) : null}
        </>
      }
    >
      <div className="tp-stack">
        {inUseIds && inUseIds.length > 0 ? (
          <Banner tone="warn" title={t('lifecycle.inUseTitle')}>
            {t('lifecycle.inUseDesc', {ids: inUseIds.join(', ')})}
          </Banner>
        ) : null}
        {blockedMessage ? <Banner tone="danger">{blockedMessage}</Banner> : null}
        {showDiff ? (
          <div className="tp-grid-2">
            <CodeBlock title={t('routing.yourDraft')} code={JSON.stringify(draft ?? {}, null, 2)} />
            <CodeBlock title={t('routing.latestServer')} code={JSON.stringify(current ?? {}, null, 2)} />
          </div>
        ) : null}
      </div>
    </Modal>
  );
}
