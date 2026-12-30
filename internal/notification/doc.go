// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package notification implements the DOM-19 notification core:
// (TP-IMP-0090, FEAT-112..114, LC-19) the RBAC-scoped in-app inbox,
// per-principal quiet-hours/digest preferences with the immutable
// CRITICAL floor (BRULE-048), storm coalescing, and the native
// SMTP/STARTTLS email and Telegram bot sinks; (TP-IMP-0091,
// FEAT-115..118) ChatOps Block Kit/Adaptive Card/Teams/Discord
// HITL formatters + verified callbacks, 27-preset integration
// templates with CIDR consent, OCSF/CEF + FOCUS 1.1 SIEM/FinOps
// sink exporters with durable watermarks, and verified coding-
// agent IDE profiles with the DEC-004 consumer-auth guard.
//
// DAG Boundary (Tier 5): May import tiers <= 4; must never import
// ingress, admin, webui, ops, cli, or tools/spikes.
package notification
