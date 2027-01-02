// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package webhook

import "sort"

// SupportedEventTypes returns the CloudEvents-aligned outbound event
// taxonomy for webhook subscriptions and notification fan-out
// (FEAT-114, AC-114-03: 30+ event types). The legacy RC9 four
// (budget.threshold, mcp.approval.pending, extension.quarantined,
// kill_switch.triggered) remain members so existing subscriptions
// keep matching.
func SupportedEventTypes() []string {
	return []string{
		"audit.chain_seal_created",
		"budget.exhausted",
		"budget.threshold",
		"catalog.price_quarantined",
		"connection.degraded",
		"connection.recovered",
		"deployment.rolled_out",
		"extension.installed",
		"extension.quarantined",
		"extension.revoked",
		"extension.updated",
		"gateway.route_degraded",
		"kill_switch.resolved",
		"kill_switch.triggered",
		"mcp.approval.decided",
		"mcp.approval.pending",
		"mcp.server_degraded",
		"mcp.server_recovered",
		"model.catalog_updated",
		"notification.created",
		"notification.escalated",
		"policy.violation",
		"provider.rate_limited",
		"quota.lease_expiring",
		"route.canary_aborted",
		"route.canary_promoted",
		"security.quarantine_lifted",
		"usage.spike_detected",
		"virtual_key.expiring",
		"virtual_key.revoked",
		"webhook.delivery_dead_lettered",
		"webhook.delivery_replayed",
		"webhook.disabled",
		"webhook.enabled",
		"webhook.signing_secret_rotated",
		"webhook.subscription_created",
		"webhook.subscription_deleted",
		"webhook.subscription_updated",
		"webhook.test_ping",
	}
}

// IsSupportedEventType reports whether eventType is in the catalog.
func IsSupportedEventType(eventType string) bool {
	types := SupportedEventTypes()
	i := sort.SearchStrings(types, eventType)
	return i < len(types) && types[i] == eventType
}

// TestPingEventType is the synthetic event type recorded for
// operator-triggered test pings (rate-limited per subscription).
const TestPingEventType = "webhook.test_ping"

// TestPingCooldown is the minimum interval between test pings for
// one subscription (AC-114-02 rate-limited test ping).
const TestPingCooldownMs int64 = 60_000
