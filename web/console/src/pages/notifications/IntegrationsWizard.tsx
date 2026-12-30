import {useMemo, useState} from 'react';
import {api, apiError} from '../../api/client';
import type {components} from '../../api/generated';
import {useI18n} from '../../i18n/I18nProvider';
import {Banner, Button, CodeBlock, SectionHeader} from '../../ui/primitives';
import {Select, StatusLabel, Stepper, Switch, TextInput} from '../../ui/primitives/canonical';

type WebhookSubscription = components['schemas']['WebhookSubscriptionResource'];

// TP-IMP-0091 (FEAT-116): offline preset wizard. Preset ids,
// endpoints, and secret slot names mirror the Go catalog SSOT
// (internal/notification.DefaultIntegrationTemplates); raw secret
// values live only in password inputs, are cleared after every
// verify attempt, and never appear in exports (vault:// slot refs
// only, BRULE-054). Verification classifies BRULE-004 outcomes
// locally and probes via the existing webhook test-ping when the
// endpoint matches a live subscription (D-0091-E: no target REST
// endpoints exist for templates/sinks in this slice).

interface Preset {
  id: string;
  family: string;
  endpoint: string;
  slots: string[];
  events: string[];
  allowPrivateIp?: boolean;
}

export const PRESETS: Preset[] = [
  {id: 'gmail-smtp', family: 'email', endpoint: 'smtp.gmail.com:587', slots: ['smtp_username', 'smtp_app_password'], events: ['notification.created']},
  {id: 'office365-smtp', family: 'email', endpoint: 'smtp.office365.com:587', slots: ['smtp_username', 'smtp_password'], events: ['notification.created']},
  {id: 'amazon-ses-smtp', family: 'email', endpoint: 'email-smtp.us-east-1.amazonaws.com:587', slots: ['aws_access_key_id', 'aws_secret_access_key'], events: ['notification.created']},
  {id: 'resend-api', family: 'email', endpoint: 'https://api.resend.com', slots: ['resend_api_key'], events: ['notification.created']},
  {id: 'postmark-api', family: 'email', endpoint: 'https://api.postmarkapp.com', slots: ['postmark_server_token'], events: ['notification.created']},
  {id: 'telegram-bot', family: 'email', endpoint: 'https://api.telegram.org', slots: ['telegram_bot_token'], events: ['notification.created', 'notification.escalated']},
  {id: 'slack-webhook', family: 'chatops', endpoint: 'https://hooks.slack.com/services', slots: ['slack_webhook_url'], events: ['notification.created', 'mcp.approval.pending']},
  {id: 'slack-hitl-app', family: 'chatops', endpoint: 'https://hooks.slack.com/services', slots: ['slack_signing_secret', 'slack_bot_token'], events: ['mcp.approval.pending']},
  {id: 'teams-workflows', family: 'chatops', endpoint: 'https://teams-workflows.example.invalid', slots: ['teams_workflow_url'], events: ['notification.created', 'mcp.approval.pending']},
  {id: 'discord-webhook', family: 'chatops', endpoint: 'https://discord.com/api/webhooks', slots: ['discord_webhook_url'], events: ['notification.created']},
  {id: 'pagerduty-events-us', family: 'chatops', endpoint: 'https://events.pagerduty.com/v2/enqueue', slots: ['pagerduty_routing_key'], events: ['gateway.route_degraded', 'kill_switch.triggered']},
  {id: 'pagerduty-events-eu', family: 'chatops', endpoint: 'https://events.eu.pagerduty.com/v2/enqueue', slots: ['pagerduty_routing_key'], events: ['gateway.route_degraded', 'kill_switch.triggered']},
  {id: 'opsgenie', family: 'chatops', endpoint: 'https://api.opsgenie.com/v2/alerts', slots: ['opsgenie_api_key'], events: ['gateway.route_degraded']},
  {id: 'jira-cloud', family: 'chatops', endpoint: 'https://acme.atlassian.net', slots: ['jira_email', 'jira_api_token'], events: ['policy.violation', 'security.quarantine_lifted']},
  {id: 'servicenow', family: 'chatops', endpoint: 'https://acme.service-now.com', slots: ['servicenow_username', 'servicenow_password'], events: ['policy.violation']},
  {id: 'langfuse-eu', family: 'observability', endpoint: 'https://cloud.langfuse.com/api/public/otel', slots: ['langfuse_public_key', 'langfuse_secret_key'], events: ['gen_ai.trace']},
  {id: 'langfuse-us', family: 'observability', endpoint: 'https://us.cloud.langfuse.com/api/public/otel', slots: ['langfuse_public_key', 'langfuse_secret_key'], events: ['gen_ai.trace']},
  {id: 'phoenix-local', family: 'observability', endpoint: 'http://172.17.0.2:6006', slots: ['phoenix_api_key'], events: ['gen_ai.trace'], allowPrivateIp: true},
  {id: 'grafana-cloud-otlp', family: 'observability', endpoint: 'https://otlp-gateway.example.grafana.net/otlp', slots: ['grafana_instance_id', 'grafana_api_token'], events: ['gen_ai.trace']},
  {id: 'splunk-hec', family: 'siem', endpoint: 'https://splunk.example.com:8088/services/collector/event', slots: ['splunk_hec_token'], events: ['audit.chain_seal_created', 'policy.violation']},
  {id: 'microsoft-sentinel', family: 'siem', endpoint: 'https://acme.ods.opinsights.azure.com', slots: ['sentinel_dcr_id', 'sentinel_stream_name'], events: ['audit.chain_seal_created']},
  {id: 'datadog-us', family: 'siem', endpoint: 'https://http-intake.logs.datadoghq.com', slots: ['datadog_api_key'], events: ['audit.chain_seal_created', 'budget.exhausted']},
  {id: 'datadog-eu', family: 'siem', endpoint: 'https://http-intake.logs.datadoghq.eu', slots: ['datadog_api_key'], events: ['audit.chain_seal_created', 'budget.exhausted']},
  {id: 'crowdstrike-falcon', family: 'siem', endpoint: 'https://falcon-ingest.example.invalid', slots: ['crowdstrike_api_key'], events: ['policy.violation']},
  {id: 'snowflake', family: 'warehouse', endpoint: 'https://acme.snowflakecomputing.com', slots: ['snowflake_token'], events: ['budget.threshold']},
  {id: 's3-parquet', family: 'warehouse', endpoint: 'https://s3.amazonaws.com', slots: ['aws_access_key_id', 'aws_secret_access_key', 's3_bucket'], events: ['budget.threshold']},
  {id: 'clickhouse', family: 'warehouse', endpoint: 'https://clickhouse.example.com:8443', slots: ['clickhouse_username', 'clickhouse_password'], events: ['budget.threshold']},
];

type VerifyCategory = 'ok' | 'auth_failed' | 'quota' | 'path_mismatch' | 'transport' | 'config';

const verifyDetailKey: Record<VerifyCategory, string> = {
  ok: 'notifications.integrations.verifyOk',
  auth_failed: 'notifications.integrations.verifyAuthFailed',
  quota: 'notifications.integrations.verifyQuota',
  path_mismatch: 'notifications.integrations.verifyPath',
  transport: 'notifications.integrations.verifyTransport',
  config: 'notifications.integrations.verifyConfig',
};

function isPrivateLiteralHost(endpoint: string): boolean {
  const match = endpoint.match(/^\w+:\/\/([^/:]+)/) ?? endpoint.match(/^([^/:]+)/);
  const host = match?.[1] ?? '';
  return /^(10\.|172\.(1[6-9]|2\d|3[01])\.|192\.168\.|127\.|localhost$)/.test(host);
}

function originOf(endpoint: string): string {
  try {
    const withScheme = endpoint.includes('://') ? endpoint : `https://${endpoint}`;
    return new URL(withScheme).origin;
  } catch {
    return '';
  }
}

export function IntegrationsWizard({
  subscriptions,
  canWrite,
}: {
  subscriptions: WebhookSubscription[];
  canWrite: boolean;
}) {
  const {t} = useI18n();
  const [step, setStep] = useState(0);
  const [presetId, setPresetId] = useState('slack-webhook');
  const [endpoint, setEndpoint] = useState(PRESETS[0].endpoint);
  const [secrets, setSecrets] = useState<Record<string, string>>({});
  const [events, setEvents] = useState<string[]>(PRESETS[0].events);
  const [allowPrivate, setAllowPrivate] = useState(false);
  const [cidrConsent, setCidrConsent] = useState('');
  const [verifyState, setVerifyState] = useState<'idle' | 'running' | VerifyCategory>('idle');

  const preset = useMemo(() => PRESETS.find(item => item.id === presetId) ?? PRESETS[0], [presetId]);
  const privateLiteral = isPrivateLiteralHost(endpoint);

  const selectPreset = (id: string) => {
    const next = PRESETS.find(item => item.id === id) ?? PRESETS[0];
    setPresetId(next.id);
    setEndpoint(next.endpoint);
    setEvents(next.events);
    setSecrets({});
    setVerifyState('idle');
  };

  const toggleEvent = (event: string, checked: boolean) => {
    setEvents(current => (checked ? [...current, event] : current.filter(item => item !== event)));
  };

  const runVerify = async () => {
    setVerifyState('running');
    try {
      const category = await classifyVerify();
      setVerifyState(category);
    } finally {
      // Write-only secret handling: values never persist in page
      // state beyond the attempt and are never rendered back.
      setSecrets({});
    }
  };

  const classifyVerify = async (): Promise<VerifyCategory> => {
    if (!endpoint.trim()) return 'config';
    if (preset.slots.some(slot => !secrets[slot]?.trim())) return 'auth_failed';
    if (privateLiteral && !cidrConsent.trim()) return 'config';
    if (privateLiteral && !(allowPrivate || preset.allowPrivateIp)) return 'transport';
    const origin = originOf(endpoint);
    const match = subscriptions.find(sub => sub.target_origin === origin);
    if (!match) return 'config';
    try {
      const result = await api.POST('/admin/v1/webhooks/{subscriptionId}/test-ping', {
        params: {path: {subscriptionId: match.id}},
      });
      if (!result.response.ok || !result.data) throw apiError(result.response, result.error);
      return 'ok';
    } catch (err) {
      const status = (err as {status?: unknown})?.status;
      if (status === 401 || status === 403) return 'auth_failed';
      if (status === 429) return 'quota';
      if (status === 404) return 'path_mismatch';
      return 'transport';
    }
  };

  const exportYaml = [
    `# tanpopo integration: ${preset.id} (secret-free export)`,
    'integration:',
    `  template: ${preset.id}`,
    `  family: ${preset.family}`,
    `  endpoint: ${endpoint}`,
    '  secret_slots:',
    ...preset.slots.map(slot => `    - vault://${preset.id}/${slot}`),
    '  events:',
    ...events.map(event => `    - ${event}`),
  ].join('\n');

  const exportTerraform = [
    `# tanpopo integration ${preset.id} (secret-free)`,
    'resource "tanpopo_integration" "this" {',
    `  template = "${preset.id}"`,
    `  endpoint = "${endpoint}"`,
    ...preset.slots.map(slot => `  # secret_slot ${slot} = "vault://${preset.id}/${slot}"`),
    '}',
  ].join('\n');

  const stepDefs = [
    {id: 'preset', label: t('notifications.integrations.stepPreset')},
    {id: 'credentials', label: t('notifications.integrations.stepCredentials')},
    {id: 'routing', label: t('notifications.integrations.stepRouting')},
    {id: 'verify', label: t('notifications.integrations.stepVerify')},
  ];

  return (
    <section aria-label={t('notifications.integrations.title')}>
      <SectionHeader title={t('notifications.integrations.title')} />
      <p className="tp-muted">{t('notifications.integrations.subtitle')}</p>
      <Stepper
        ariaLabel={t('notifications.integrations.title')}
        steps={stepDefs.map((def, index) => ({
          ...def,
          status: index < step ? ('complete' as const) : index === step ? ('current' as const) : ('upcoming' as const),
        }))}
        onStepClick={index => { if (index < step) setStep(index); }}
      />

      {step === 0 ? (
        <div>
          <Select
            id="integrations-preset"
            label={t('notifications.integrations.presetLabel')}
            value={presetId}
            onChange={value => selectPreset(value)}
            options={PRESETS.map(item => ({
              value: item.id,
              label: `${t(`notifications.integrations.preset.${item.id}`)} · ${t(`notifications.integrations.family.${item.family}`)}`,
            }))}
          />
          <p className="tp-muted">
            {t('notifications.integrations.familyEndpoint')}: <span className="mono">{preset.endpoint}</span>
          </p>
          {(preset.family === 'siem' || preset.family === 'warehouse') ? (
            <p>
              {t('notifications.integrations.sinkHealth')}:{' '}
              <StatusLabel tone="neutral" label={t('notifications.integrations.notConfigured')} />{' '}
              <span className="tp-muted">
                {t('notifications.integrations.lastDelivery')}: {t('notifications.integrations.lastDeliveryNever')}
              </span>
            </p>
          ) : null}
        </div>
      ) : null}

      {step === 1 ? (
        <div>
          <TextInput
            id="integrations-endpoint"
            label={t('notifications.integrations.endpointLabel')}
            value={endpoint}
            onChange={event => setEndpoint(event.target.value)}
            hint={t('notifications.integrations.customUrlHint')}
          />
          <Banner tone="info" title={t('notifications.integrations.secretNeverShown')} />
          {preset.slots.map(slot => (
            <TextInput
              key={slot}
              id={`integrations-secret-${slot}`}
              label={`${t('notifications.integrations.credentialLabel')}: ${slot}`}
              type="password"
              autoComplete="off"
              value={secrets[slot] ?? ''}
              onChange={event => setSecrets(current => ({...current, [slot]: event.target.value}))}
            />
          ))}
          {preset.allowPrivateIp || privateLiteral ? (
            <>
              <Switch
                id="integrations-allow-private"
                label={t('notifications.integrations.allowPrivateIp')}
                checked={allowPrivate}
                onChange={setAllowPrivate}
              />
              <TextInput
                id="integrations-cidr"
                label={t('notifications.integrations.cidrConsent')}
                value={cidrConsent}
                onChange={event => setCidrConsent(event.target.value)}
                hint={t('notifications.integrations.cidrConsentHint')}
                placeholder="172.17.0.2/32"
              />
            </>
          ) : null}
        </div>
      ) : null}

      {step === 2 ? (
        <div>
          <p>{t('notifications.integrations.eventsTitle')}</p>
          {preset.events.map(event => (
            <label key={event} className="tp-row" style={{gap: 8}}>
              <input
                type="checkbox"
                checked={events.includes(event)}
                onChange={change => toggleEvent(event, change.target.checked)}
              />
              <span className="mono">{event}</span>
            </label>
          ))}
          <p className="tp-muted">{t('notifications.integrations.credentialsHint')}</p>
        </div>
      ) : null}

      {step === 3 ? (
        <div>
          <p>
            <Button size="sm" disabled={!canWrite || verifyState === 'running'} loading={verifyState === 'running'} onClick={() => void runVerify()}>
              {t('notifications.integrations.verifyButton')}
            </Button>{' '}
            {verifyState !== 'idle' && verifyState !== 'running' ? (
              <StatusLabel
                tone={verifyState === 'ok' ? 'ok' : 'danger'}
                label={t(verifyDetailKey[verifyState])}
              />
            ) : null}
            {verifyState === 'ok' ? (
              <p className="tp-muted">{t('notifications.integrations.verifyViaSubscription')}</p>
            ) : null}
          </p>
          <CodeBlock title={t('notifications.integrations.exportYaml')} code={exportYaml} language="yaml" copyable />
          <CodeBlock title={t('notifications.integrations.exportTerraform')} code={exportTerraform} language="text" copyable />
        </div>
      ) : null}

      <p style={{marginTop: 16}}>
        <Button size="sm" disabled={step === 0} onClick={() => setStep(current => Math.max(0, current - 1))}>
          {t('common.back')}
        </Button>{' '}
        <Button size="sm" disabled={step >= 3} onClick={() => setStep(current => Math.min(3, current + 1))}>
          {t('notifications.integrations.next')}
        </Button>
      </p>
    </section>
  );
}
