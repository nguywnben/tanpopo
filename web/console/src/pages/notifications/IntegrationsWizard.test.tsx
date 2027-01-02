import {describe, expect, it} from 'vitest';
import {PRESETS} from './IntegrationsWizard';

// CR remediation: the TS preset mirror must not drift from the Go
// catalog SSOT (internal/notification.DefaultIntegrationTemplates).
// Canonical id set kept in lockstep with the Go catalog.
const CANONICAL_IDS = [
  'gmail-smtp', 'office365-smtp', 'amazon-ses-smtp', 'resend-api', 'postmark-api',
  'telegram-bot', 'slack-webhook', 'slack-hitl-app', 'teams-workflows', 'discord-webhook',
  'pagerduty-events-us', 'pagerduty-events-eu', 'opsgenie', 'jira-cloud', 'servicenow',
  'langfuse-eu', 'langfuse-us', 'phoenix-local', 'grafana-cloud-otlp', 'splunk-hec',
  'microsoft-sentinel', 'datadog-us', 'datadog-eu', 'crowdstrike-falcon', 'snowflake',
  's3-parquet', 'clickhouse',
];

describe('IntegrationsWizard PRESETS parity', () => {
  it('mirrors the 27-preset Go catalog ids', () => {
    expect(PRESETS.map(preset => preset.id).sort()).toEqual([...CANONICAL_IDS].sort());
  });

  it('every preset carries endpoint, slots, and aknown family', () => {
    const families = new Set(['email', 'chatops', 'observability', 'siem', 'warehouse']);
    for (const preset of PRESETS) {
      expect(preset.endpoint, preset.id).toBeTruthy();
      expect(preset.slots.length, preset.id).toBeGreaterThan(0);
      expect(families.has(preset.family), preset.id).toBe(true);
    }
  });
});
