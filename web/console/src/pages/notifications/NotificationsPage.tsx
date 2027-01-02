import {useCallback, useEffect, useMemo, useState, type FormEvent} from 'react';
import {api, apiError} from '../../api/client';
import {listWebhooks} from '../../api/managementClient';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {IntegrationsWizard} from './IntegrationsWizard';
import {PermissionBoundary, StackedResponsiveTable} from '../../ui/patterns';
import {Banner, Button, EmptyState, SectionHeader, type StatusTone} from '../../ui/primitives';
import {
  Badge,
  Dialog,
  Select,
  Skeleton,
  StatusLabel,
  Switch,
  TextInput,
} from '../../ui/primitives/canonical';

type Role = components['schemas']['RbacRole'];
type InboxItem = components['schemas']['NotificationInboxItem'];
type Preferences = components['schemas']['NotificationPreferencesResource'];
type ChannelResource = components['schemas']['NotificationChannelResource'];
type WebhookDelivery = components['schemas']['WebhookDeliveryResource'];
type WebhookSubscription = components['schemas']['WebhookSubscriptionResource'];
type DigestCadence = components['schemas']['NotificationDigestCadence'];

// TP-IMP-0090 (FEAT-112..114): in-app Notification Center with
// quiet-hours preferences (BRULE-048 CRITICAL floor), channel
// configurability, and the webhook delivery inspector with DLQ
// replay, test ping, and dual-secret rotation controls. All copy is
// localized via notifications.* keys; severity/state enums render
// through localized StatusLabel text.

const webhookWriteRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN'];
const webhookReadRoles: Role[] = ['OPERATOR', 'ORG_OWNER', 'TEAM_ADMIN', 'SECURITY_REVIEWER'];

function severityTone(severity: string): StatusTone {
  switch (severity) {
    case 'CRITICAL':
    case 'HIGH':
      return 'danger';
    case 'WARNING':
      return 'warn';
    default:
      return 'info';
  }
}

function stateTone(state: string): StatusTone {
  switch (state) {
    case 'UNREAD':
      return 'info';
    case 'ACKNOWLEDGED':
      return 'ok';
    case 'SNOOZED':
      return 'warn';
    default:
      return 'neutral';
  }
}

function deliveryTone(status: string): StatusTone {
  switch (status) {
    case 'DELIVERED':
    case 'DELIVERED_ACKED':
      return 'ok';
    case 'DEAD_LETTER':
    case 'DEAD_LETTERED':
      return 'danger';
    case 'REPLAYED':
      return 'warn';
    default:
      return 'neutral';
  }
}

function errorCodeOf(err: unknown): string | undefined {
  if (err && typeof err === 'object' && 'code' in err) {
    return String((err as {code?: unknown}).code ?? '');
  }
  return undefined;
}

function errorStatusOf(err: unknown): number | undefined {
  if (err && typeof err === 'object' && 'status' in err) {
    const status = (err as {status?: unknown}).status;
    return typeof status === 'number' ? status : undefined;
  }
  return undefined;
}

export function NotificationsPage({projectId, roles}: {projectId: string; roles: Role[]}) {
  const {t, tEnum, formatDateTime} = useI18n();
  const [items, setItems] = useState<InboxItem[]>([]);
  const [unread, setUnread] = useState(0);
  const [loading, setLoading] = useState(true);
  const [denied, setDenied] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');

  const [prefs, setPrefs] = useState<Preferences | null>(null);
  const [quietEnabled, setQuietEnabled] = useState(false);
  const [quietStart, setQuietStart] = useState('');
  const [quietEnd, setQuietEnd] = useState('');
  const [timezone, setTimezone] = useState('UTC');
  const [cadence, setCadence] = useState<DigestCadence>('IMMEDIATE');
  const [savingPrefs, setSavingPrefs] = useState(false);
  const [prefsNotice, setPrefsNotice] = useState('');
  const [prefsError, setPrefsError] = useState('');

  const [channels, setChannels] = useState<ChannelResource[]>([]);
  const [subscriptions, setSubscriptions] = useState<WebhookSubscription[]>([]);
  const [selectedSubscriptionId, setSelectedSubscriptionId] = useState('');
  const [deliveries, setDeliveries] = useState<WebhookDelivery[]>([]);
  const [deliveriesLoading, setDeliveriesLoading] = useState(false);
  const [pingNotice, setPingNotice] = useState('');
  const [pingError, setPingError] = useState('');
  const [replayTarget, setReplayTarget] = useState<WebhookDelivery | null>(null);
  const [rotateCredentialId, setRotateCredentialId] = useState('');
  const [rotateNotice, setRotateNotice] = useState('');
  const [rotateError, setRotateError] = useState('');
  const [busy, setBusy] = useState(false);

  const canReadWebhooks = roles.some(role => webhookReadRoles.includes(role));
  const canWriteWebhooks = roles.some(role => webhookWriteRoles.includes(role));
  const selectedSubscription = useMemo(
    () => subscriptions.find(sub => sub.id === selectedSubscriptionId) ?? null,
    [subscriptions, selectedSubscriptionId],
  );

  const applyPreferences = useCallback((value: Preferences) => {
    setPrefs(value);
    setQuietEnabled(value.quiet_hours_start != null && value.quiet_hours_end != null);
    setQuietStart(value.quiet_hours_start ?? '');
    setQuietEnd(value.quiet_hours_end ?? '');
    setTimezone(value.timezone_iana || 'UTC');
    setCadence(value.digest_cadence);
  }, []);

  const refreshInbox = useCallback(async () => {
    const result = await api.GET('/admin/v1/notifications/inbox', {
      params: {query: {limit: 50, ...(projectId ? {project_id: projectId} : {})}},
    });
    if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
    setItems(result.data.data);
    setUnread(result.data.unread_count ?? 0);
  }, [projectId]);

  const refreshDeliveries = useCallback(async (subscriptionId: string) => {
    if (!subscriptionId) {
      setDeliveries([]);
      return;
    }
    setDeliveriesLoading(true);
    try {
      const result = await api.GET('/admin/v1/webhooks/{subscriptionId}/deliveries', {
        params: {path: {subscriptionId}, query: {limit: 50}},
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setDeliveries(result.data.data);
    } catch {
      setDeliveries([]);
    } finally {
      setDeliveriesLoading(false);
    }
  }, []);

  const loadAll = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    const [inboxRes, prefsRes, channelsRes, subsRes] = await Promise.allSettled([
      refreshInbox(),
      api.GET('/admin/v1/notifications/preferences'),
      api.GET('/admin/v1/notification-channels'),
      canReadWebhooks ? listWebhooks() : Promise.resolve([]),
    ]);
    if (inboxRes.status === 'rejected') {
      if (errorStatusOf(inboxRes.reason) === 403) {
        setDenied(true);
      } else {
        setLoadError(t('notifications.loadError'));
      }
    } else {
      setDenied(false);
    }
    if (prefsRes.status === 'fulfilled' && prefsRes.value.response.ok && prefsRes.value.data) {
      applyPreferences(prefsRes.value.data);
    }
    if (channelsRes.status === 'fulfilled' && channelsRes.value.response.ok && channelsRes.value.data) {
      setChannels(channelsRes.value.data.channels);
    }
    if (subsRes.status === 'fulfilled') {
      setSubscriptions(subsRes.value);
      setSelectedSubscriptionId(current => current || subsRes.value[0]?.id || '');
    }
    setLoading(false);
  }, [applyPreferences, canReadWebhooks, refreshInbox, t]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  useEffect(() => {
    void refreshDeliveries(selectedSubscriptionId);
  }, [refreshDeliveries, selectedSubscriptionId]);

  const mutateItemState = async (item: InboxItem, state: 'READ' | 'ACKNOWLEDGED' | 'SNOOZED') => {
    setActionError('');
    setBusy(true);
    try {
      const result = await api.PATCH('/admin/v1/notifications/inbox/{notificationId}', {
        params: {path: {notificationId: item.id}},
        body: {
          state,
          ...(state === 'SNOOZED' ? {snoozed_until_ms: Date.now() + 60 * 60 * 1000} : {}),
        },
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setItems(current => current.map(row => (row.id === item.id ? result.data : row)));
      if (item.state === 'UNREAD') setUnread(count => Math.max(0, count - 1));
    } catch (err) {
      setActionError(
        errorCodeOf(err) === 'critical_alert_quiet_hold_forbidden'
          ? t('notifications.criticalFloorError')
          : t('notifications.actionError'),
      );
    } finally {
      setBusy(false);
    }
  };

  const savePreferences = async (event: FormEvent) => {
    event.preventDefault();
    setPrefsNotice('');
    setPrefsError('');
    setSavingPrefs(true);
    try {
      const result = await api.PUT('/admin/v1/notifications/preferences', {
        body: {
          channels_matrix: prefs?.channels_matrix ?? {},
          quiet_hours_start: quietEnabled ? quietStart || null : null,
          quiet_hours_end: quietEnabled ? quietEnd || null : null,
          timezone_iana: timezone,
          digest_cadence: cadence,
        },
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      applyPreferences(result.data);
      setPrefsNotice(t('notifications.preferencesSaved'));
    } catch (err) {
      setPrefsError(
        errorCodeOf(err) === 'critical_alert_quiet_hold_forbidden'
          ? t('notifications.criticalFloorError')
          : t('notifications.preferencesError'),
      );
    } finally {
      setSavingPrefs(false);
    }
  };

  const sendTestPing = async () => {
    if (!selectedSubscription) return;
    setPingNotice('');
    setPingError('');
    setBusy(true);
    try {
      const result = await api.POST('/admin/v1/webhooks/{subscriptionId}/test-ping', {
        params: {path: {subscriptionId: selectedSubscription.id}},
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setPingNotice(t('notifications.pingSent'));
      await refreshDeliveries(selectedSubscription.id);
    } catch {
      setPingError(t('notifications.pingError'));
    } finally {
      setBusy(false);
    }
  };

  const confirmReplay = async () => {
    if (!replayTarget || !selectedSubscription) return;
    setBusy(true);
    try {
      const result = await api.POST('/admin/v1/webhooks/{subscriptionId}/deliveries/{deliveryId}/replay', {
        params: {path: {subscriptionId: selectedSubscription.id, deliveryId: replayTarget.id}},
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setReplayTarget(null);
      await refreshDeliveries(selectedSubscription.id);
    } catch {
      setReplayTarget(null);
      setPingError(t('notifications.pingError'));
    } finally {
      setBusy(false);
    }
  };

  const etagOf = (sub: WebhookSubscription) => `"v${sub.version}"`;

  const refreshSubscriptions = async () => {
    if (!canReadWebhooks) return;
    try {
      setSubscriptions(await listWebhooks());
    } catch {
      // Keep the last known subscription list; rotation errors surface below.
    }
  };

  const stageRotation = async () => {
    if (!selectedSubscription || !rotateCredentialId.trim()) return;
    setRotateNotice('');
    setRotateError('');
    setBusy(true);
    try {
      const result = await api.POST('/admin/v1/webhooks/{subscriptionId}/signing-secret/rotate', {
        params: {
          path: {subscriptionId: selectedSubscription.id},
          header: {'If-Match': etagOf(selectedSubscription)},
        },
        body: {signing_credential_id: rotateCredentialId.trim()},
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setRotateNotice(t('notifications.rotateDone'));
      setRotateCredentialId('');
      await refreshSubscriptions();
    } catch {
      setRotateError(t('notifications.rotateError'));
    } finally {
      setBusy(false);
    }
  };

  const promoteRotation = async () => {
    if (!selectedSubscription) return;
    setRotateNotice('');
    setRotateError('');
    setBusy(true);
    try {
      const result = await api.POST('/admin/v1/webhooks/{subscriptionId}/signing-secret/promote', {
        params: {
          path: {subscriptionId: selectedSubscription.id},
          header: {'If-Match': etagOf(selectedSubscription)},
        },
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      setRotateNotice(t('notifications.rotateDone'));
      await refreshSubscriptions();
    } catch {
      setRotateError(t('notifications.rotateError'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="tp-stack">
      <div className="tp-page-head">
        <div className="tp-page-head-text">
          <h1>{t('notifications.title')}</h1>
          <p className="tp-page-subtitle">{t('notifications.subtitle')}</p>
        </div>
        {unread > 0 ? (
          <div className="tp-page-actions">
            <Badge count={unread} />
          </div>
        ) : null}
      </div>
      {unread > 0 ? <p className="tp-muted">{t('notifications.unread', {count: unread})}</p> : null}
      <PermissionBoundary hasPermission={!denied}>
        {loadError ? <Banner tone="danger" title={loadError} /> : null}
        {actionError ? <Banner tone="danger" title={actionError} /> : null}

        <section aria-label={t('notifications.title')}>
          {loading ? (
            <Skeleton lines={4} />
          ) : items.length === 0 ? (
            <EmptyState title={t('notifications.empty')} headingLevel={2} />
          ) : (
            <StackedResponsiveTable<InboxItem>
              ariaLabel={t('notifications.title')}
              rows={items}
              rowKey={item => item.id}
              columns={[
                {
                  id: 'notification',
                  header: t('notifications.colNotification'),
                  primary: true,
                  render: item => (
                    <span>
                      <span>{t(item.i18n_title_key)}</span>{' '}
                      <a href={item.deep_link_path}>{t('notifications.open')}</a>
                      <span className="tp-muted"> {item.category}</span>
                    </span>
                  ),
                },
                {
                  id: 'severity',
                  header: t('notifications.colSeverity'),
                  render: item => (
                    <StatusLabel
                      tone={severityTone(item.severity)}
                      label={t(`notifications.severity.${item.severity.toLowerCase()}`)}
                    />
                  ),
                },
                {
                  id: 'state',
                  header: t('notifications.colState'),
                  render: item => (
                    <StatusLabel
                      tone={stateTone(item.state)}
                      label={t(`notifications.state.${item.state.toLowerCase()}`)}
                    />
                  ),
                },
                {
                  id: 'occurrences',
                  header: t('notifications.colOccurrences'),
                  render: item => (
                    <span className="tabular-nums">
                      {t('notifications.occurrences', {count: item.occurrence_count})}
                    </span>
                  ),
                },
                {
                  id: 'seen',
                  header: t('notifications.colLastSeen'),
                  hideOnMobile: true,
                  render: item => <span className="tabular-nums">{formatDateTime(item.last_seen_at_ms)}</span>,
                },
                {
                  id: 'actions',
                  header: t('notifications.colActions'),
                  render: item => (
                    <span>
                      {item.state === 'UNREAD' ? (
                        <Button size="sm" disabled={busy} onClick={() => void mutateItemState(item, 'READ')}>
                          {t('notifications.markRead')}
                        </Button>
                      ) : null}{' '}
                      {item.state !== 'ACKNOWLEDGED' ? (
                        <Button size="sm" disabled={busy} onClick={() => void mutateItemState(item, 'ACKNOWLEDGED')}>
                          {t('notifications.acknowledge')}
                        </Button>
                      ) : null}{' '}
                      {item.state !== 'ACKNOWLEDGED' && item.state !== 'SNOOZED' ? (
                        <Button
                          size="sm"
                          disabled={busy || item.severity === 'CRITICAL'}
                          title={item.severity === 'CRITICAL' ? t('notifications.criticalFloorNote') : undefined}
                          onClick={() => void mutateItemState(item, 'SNOOZED')}
                        >
                          {t('notifications.snooze')}
                        </Button>
                      ) : null}
                    </span>
                  ),
                },
              ]}
            />
          )}
        </section>

        <form onSubmit={savePreferences}>
          <SectionHeader title={t('notifications.preferencesTitle')} />
          <Banner tone="info" title={t('notifications.criticalFloorNote')} />
          {prefsNotice ? <Banner tone="ok" title={prefsNotice} /> : null}
          {prefsError ? <Banner tone="danger" title={prefsError} /> : null}
          <Switch
            id="notifications-quiet-hours"
            label={t('notifications.quietHours')}
            checked={quietEnabled}
            onChange={setQuietEnabled}
          />
          <TextInput
            id="notifications-quiet-start"
            label={t('notifications.quietStart')}
            value={quietStart}
            onChange={event => setQuietStart(event.target.value)}
            placeholder="22:00"
            disabled={!quietEnabled}
          />
          <TextInput
            id="notifications-quiet-end"
            label={t('notifications.quietEnd')}
            value={quietEnd}
            onChange={event => setQuietEnd(event.target.value)}
            placeholder="07:00"
            disabled={!quietEnabled}
          />
          <TextInput
            id="notifications-timezone"
            label={t('notifications.timezone')}
            value={timezone}
            onChange={event => setTimezone(event.target.value)}
            placeholder="UTC"
          />
          <Select
            id="notifications-cadence"
            label={t('notifications.digestCadence')}
            value={cadence}
            onChange={value => setCadence(value as DigestCadence)}
            options={(['IMMEDIATE', 'HOURLY', 'DAILY'] as DigestCadence[]).map(value => ({
              value,
              label: t(`notifications.cadence.${value}`),
            }))}
          />
          <Button type="submit" loading={savingPrefs}>
            {t('notifications.savePreferences')}
          </Button>
        </form>

        <section aria-label={t('notifications.channelsTitle')}>
          <SectionHeader title={t('notifications.channelsTitle')} />
          {channels.map(channel => (
            <p key={channel.channel}>
              {tEnum('notificationChannel', channel.channel)}:{' '}
              <StatusLabel
                tone={channel.configured ? 'ok' : 'neutral'}
                label={t(channel.configured ? 'notifications.configured' : 'notifications.notConfigured')}
              />
            </p>
          ))}
        </section>

        <IntegrationsWizard subscriptions={subscriptions} canWrite={canWriteWebhooks} />

        {canReadWebhooks ? (
          <section aria-label={t('notifications.deliveriesTitle')}>
            <SectionHeader title={t('notifications.deliveriesTitle')} />
            <Select
              id="notifications-subscription"
              label={t('notifications.subscription')}
              value={selectedSubscriptionId || null}
              onChange={setSelectedSubscriptionId}
              placeholder={t('notifications.noSubscription')}
              options={subscriptions.map(sub => ({value: sub.id, label: `${sub.target_origin} (${sub.id})`}))}
            />
            {pingNotice ? <Banner tone="ok" title={pingNotice} /> : null}
            {pingError ? <Banner tone="danger" title={pingError} /> : null}
            {canWriteWebhooks && selectedSubscription ? (
              <p>
                <Button size="sm" disabled={busy} onClick={() => void sendTestPing()}>
                  {t('notifications.testPing')}
                </Button>
              </p>
            ) : null}
            {deliveriesLoading ? (
              <Skeleton lines={3} />
            ) : (
              <StackedResponsiveTable<WebhookDelivery>
                ariaLabel={t('notifications.deliveriesTitle')}
                rows={deliveries}
                rowKey={delivery => delivery.id}
                emptyTitle={t('notifications.empty')}
                columns={[
                  {
                    id: 'event',
                    header: t('notifications.deliveriesTitle'),
                    primary: true,
                    render: delivery => (
                      <span>
                        {delivery.event_type} <span className="tabular-nums">{delivery.event_id}</span>
                      </span>
                    ),
                  },
                  {
                    id: 'status',
                    header: t('notifications.colState'),
                    render: delivery => (
                      <StatusLabel tone={deliveryTone(delivery.status)} label={delivery.status} />
                    ),
                  },
                  {
                    id: 'attempts',
                    header: t('notifications.colOccurrences'),
                    hideOnMobile: true,
                    render: delivery => <span className="tabular-nums">{delivery.attempt_count}</span>,
                  },
                  {
                    id: 'http',
                    header: 'HTTP',
                    hideOnMobile: true,
                    render: delivery => (
                      <span className="tabular-nums">{delivery.last_http_status ?? '—'}</span>
                    ),
                  },
                  {
                    id: 'snippet',
                    header: t('notifications.colNotification'),
                    hideOnMobile: true,
                    render: delivery => <span>{delivery.response_snippet_redacted ?? delivery.last_error ?? '—'}</span>,
                  },
                  {
                    id: 'actions',
                    header: t('notifications.colActions'),
                    render: delivery => (
                      <span>
                        {canWriteWebhooks && delivery.status === 'DEAD_LETTER' ? (
                          <Button size="sm" disabled={busy} onClick={() => setReplayTarget(delivery)}>
                            {t('notifications.replay')}
                          </Button>
                        ) : null}
                      </span>
                    ),
                  },
                ]}
              />
            )}

            {canWriteWebhooks && selectedSubscription ? (
              <section aria-label={t('notifications.rotateTitle')}>
                <SectionHeader title={t('notifications.rotateTitle')} />
                {rotateNotice ? <Banner tone="ok" title={rotateNotice} /> : null}
                {rotateError ? <Banner tone="danger" title={rotateError} /> : null}
                <TextInput
                  id="notifications-rotate-credential"
                  label={t('notifications.rotateCredential')}
                  value={rotateCredentialId}
                  onChange={event => setRotateCredentialId(event.target.value)}
                />
                <Button size="sm" disabled={busy || !rotateCredentialId.trim()} onClick={() => void stageRotation()}>
                  {t('notifications.rotateStage')}
                </Button>{' '}
                <Button size="sm" disabled={busy} onClick={() => void promoteRotation()}>
                  {t('notifications.rotatePromote')}
                </Button>
              </section>
            ) : null}
          </section>
        ) : null}

        <Dialog
          open={replayTarget !== null}
          onClose={() => setReplayTarget(null)}
          title={t('notifications.replayConfirmTitle')}
          description={t('notifications.replayConfirmBody')}
          footer={
            <>
              <Button disabled={busy} onClick={() => setReplayTarget(null)}>
                {t('common.cancel')}
              </Button>{' '}
              <Button disabled={busy} loading={busy} onClick={() => void confirmReplay()}>
                {t('notifications.replay')}
              </Button>
            </>
          }
        >
          <p className="tabular-nums">{replayTarget?.event_id}</p>
        </Dialog>
      </PermissionBoundary>
    </div>
  );
}
