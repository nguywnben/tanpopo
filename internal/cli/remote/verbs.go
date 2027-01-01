// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"net/http"

	"github.com/spf13/cobra"

	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// TP-IMP-0093 remote verb table (DOC-12 §1.3). Every verb binds a real
// Admin API operation inventoried from openapi/admin-v1.yaml (285 ops).
// DOC-12 verbs without endpoints (org get, project get/update/retire,
// policy create/evaluate/what-if, route revisions/rollback, mcp server
// get/update/delete, a2a agent get/update, trees, regional-envelopes,
// finops/prompt/eval/fleet/chaos/pack/config-remote groups) are omitted
// rather than faked; owning units bind them when their APIs land.

func addVerbs(parent *cobra.Command, opts Options, specs []verbSpec) {
	for _, spec := range specs {
		parent.AddCommand(buildVerbCommand(opts, spec))
	}
}

func verbGroup(opts Options, use string, shortKey string, aliases []string) *cobra.Command {
	loc := resolveLocale(opts)
	g := group(use, i18n.T(loc, shortKey))
	if len(aliases) > 0 {
		g.Aliases = aliases
	}
	return g
}

func orgGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "org", "cli.remote.org.short", []string{"orgs"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.org.list.short", Method: http.MethodGet, Path: "/admin/v1/organizations", List: true},
		{Use: "create", ShortKey: "cli.remote.org.create.short", Method: http.MethodPost, Path: "/admin/v1/organizations", Body: bodyPayload},
		{Use: "update <orgId>", ShortKey: "cli.remote.org.update.short", Method: http.MethodPatch, Path: "/admin/v1/organizations/{orgId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <orgId>", ShortKey: "cli.remote.org.delete.short", Method: http.MethodDelete, Path: "/admin/v1/organizations/{orgId}"},
		{Use: "suspend <orgId>", ShortKey: "cli.remote.org.suspend.short", Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/suspend"},
		{Use: "resume <orgId>", ShortKey: "cli.remote.org.resume.short", Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/resume"},
	})
	trustPolicy := verbGroup(opts, "trust-policy", "cli.remote.org.trust_policy.short", nil)
	addVerbs(trustPolicy, opts, []verbSpec{
		{Use: "set <orgId>", ShortKey: "cli.remote.org.trust_policy.set.short", Method: http.MethodPut, Path: "/admin/v1/organizations/{orgId}/extension-policies", Body: bodyPayload},
	})
	g.AddCommand(trustPolicy)

	ou := verbGroup(opts, "ou", "cli.remote.org.ou.short", nil)
	addVerbs(ou, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.org.ou.list.short", Method: http.MethodGet, Path: "/admin/v1/org-units", List: true},
		{Use: "create", ShortKey: "cli.remote.org.ou.create.short", Method: http.MethodPost, Path: "/admin/v1/org-units", Body: bodyPayload},
		{Use: "get <ouId>", ShortKey: "cli.remote.org.ou.get.short", Method: http.MethodGet, Path: "/admin/v1/org-units/{orgUnitId}"},
		{Use: "update <ouId>", ShortKey: "cli.remote.org.ou.update.short", Method: http.MethodPatch, Path: "/admin/v1/org-units/{orgUnitId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <ouId>", ShortKey: "cli.remote.org.ou.delete.short", Method: http.MethodDelete, Path: "/admin/v1/org-units/{orgUnitId}"},
	})
	g.AddCommand(ou)

	idp := verbGroup(opts, "idp", "cli.remote.org.idp.short", nil)
	addVerbs(idp, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.org.idp.list.short", Method: http.MethodGet, Path: "/admin/v1/identity-providers", List: true},
		{Use: "create", ShortKey: "cli.remote.org.idp.create.short", Method: http.MethodPost, Path: "/admin/v1/identity-providers", Body: bodyPayload},
		{Use: "get <idpId>", ShortKey: "cli.remote.org.idp.get.short", Method: http.MethodGet, Path: "/admin/v1/identity-providers/{idpId}"},
		{Use: "update <idpId>", ShortKey: "cli.remote.org.idp.update.short", Method: http.MethodPatch, Path: "/admin/v1/identity-providers/{idpId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <idpId>", ShortKey: "cli.remote.org.idp.delete.short", Method: http.MethodDelete, Path: "/admin/v1/identity-providers/{idpId}"},
	})
	g.AddCommand(idp)

	scim := verbGroup(opts, "scim-token", "cli.remote.org.scim_token.short", nil)
	addVerbs(scim, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.org.scim_token.list.short", Method: http.MethodGet, Path: "/admin/v1/scim/tokens", List: true},
		{Use: "create", ShortKey: "cli.remote.org.scim_token.create.short", Method: http.MethodPost, Path: "/admin/v1/scim/tokens", Body: bodyPayload},
		{Use: "revoke <tokenId>", ShortKey: "cli.remote.org.scim_token.revoke.short", Method: http.MethodDelete, Path: "/admin/v1/scim/tokens/{tokenId}"},
	})
	g.AddCommand(scim)
	return g
}

func projectGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "project", "cli.remote.project.short", []string{"projects"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.project.list.short", Method: http.MethodGet, Path: "/admin/v1/projects", List: true},
		{Use: "create", ShortKey: "cli.remote.project.create.short", Method: http.MethodPost, Path: "/admin/v1/projects", Body: bodyPayload},
		{Use: "delete <prjId>", ShortKey: "cli.remote.project.delete.short", Method: http.MethodDelete, Path: "/admin/v1/projects/{projectId}"},
	})
	envGroup := verbGroup(opts, "env", "cli.remote.project.env.short", nil)
	addVerbs(envGroup, opts, []verbSpec{
		{Use: "list <prjId>", ShortKey: "cli.remote.project.env.list.short", Method: http.MethodGet, Path: "/admin/v1/projects/{projectId}/environments", List: true},
		{Use: "create <prjId>", ShortKey: "cli.remote.project.env.create.short", Method: http.MethodPost, Path: "/admin/v1/projects/{projectId}/environments", Body: bodyPayload},
	})
	g.AddCommand(envGroup)
	return g
}

func keyWriteSpecs() []verbSpec {
	return []verbSpec{
		{Use: "get <id>", ShortKey: "cli.remote.key.get.short", Method: http.MethodGet, Path: "/admin/v1/virtual-keys/{keyId}"},
		{Use: "create", ShortKey: "cli.remote.key.create.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.key.update.short", Method: http.MethodPatch, Path: "/admin/v1/virtual-keys/{keyId}", Body: bodyPayload, IfMatch: true},
		{Use: "rotate <id>", ShortKey: "cli.remote.key.rotate.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/rotate", Body: bodyPayload},
		{Use: "suspend <id>", ShortKey: "cli.remote.key.suspend.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/suspend"},
		{Use: "revoke <id>", ShortKey: "cli.remote.key.revoke.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/revoke"},
		{Use: "delete <id>", ShortKey: "cli.remote.key.delete.short", Method: http.MethodDelete, Path: "/admin/v1/virtual-keys/{keyId}"},
	}
}

func connectionWriteSpecs() []verbSpec {
	lifecycle := func(verb, action string) verbSpec {
		return verbSpec{Use: verb + " <id>", ShortKey: "cli.remote.provider.connections." + verb + ".short", Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/lifecycle", Body: bodyAction, ActionField: "action", ActionValue: action}
	}
	return []verbSpec{
		{Use: "create", ShortKey: "cli.remote.provider.connections.create.short", Method: http.MethodPost, Path: "/admin/v1/connections", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.provider.connections.update.short", Method: http.MethodPatch, Path: "/admin/v1/connections/{connectionId}", Body: bodyPayload, IfMatch: true},
		{Use: "probe <id>", ShortKey: "cli.remote.provider.connections.probe.short", Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/test"},
		lifecycle("drain", "drain"),
		lifecycle("disable", "disable"),
		lifecycle("enable", "enable"),
		lifecycle("retire", "retire"),
		{Use: "delete <id>", ShortKey: "cli.remote.provider.connections.delete.short", Method: http.MethodDelete, Path: "/admin/v1/connections/{connectionId}"},
	}
}

func modelWriteSpecs() []verbSpec {
	lifecycle := func(verb string) verbSpec {
		return verbSpec{Use: verb + " <id>", ShortKey: "cli.remote.model." + verb + ".short", Method: http.MethodPost, Path: "/admin/v1/models/{modelId}/lifecycle", Body: bodyAction, ActionField: "action", ActionValue: verb}
	}
	return []verbSpec{
		{Use: "get <id>", ShortKey: "cli.remote.model.get.short", Method: http.MethodGet, Path: "/admin/v1/models/{modelId}"},
		{Use: "create", ShortKey: "cli.remote.model.create.short", Method: http.MethodPost, Path: "/admin/v1/models", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.model.update.short", Method: http.MethodPatch, Path: "/admin/v1/models/{modelId}", Body: bodyPayload, IfMatch: true},
		{Use: "discover <connectionId>", ShortKey: "cli.remote.model.discover.short", Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/discover-models", Body: bodyPayload},
		lifecycle("deprecate"),
		lifecycle("drain"),
		lifecycle("disable"),
		lifecycle("enable"),
		lifecycle("retire"),
		{Use: "delete <id>", ShortKey: "cli.remote.model.delete.short", Method: http.MethodDelete, Path: "/admin/v1/models/{modelId}"},
	}
}

func deploymentsGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "deployments", "cli.remote.model.deployments.short", nil)
	lifecycle := func(verb string) verbSpec {
		return verbSpec{Use: verb + " <id>", ShortKey: "cli.remote.model.deployments." + verb + ".short", Method: http.MethodPost, Path: "/admin/v1/deployments/{deploymentId}/lifecycle", Body: bodyAction, ActionField: "action", ActionValue: verb}
	}
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.model.deployments.list.short", Method: http.MethodGet, Path: "/admin/v1/deployments", List: true},
		{Use: "create", ShortKey: "cli.remote.model.deployments.create.short", Method: http.MethodPost, Path: "/admin/v1/deployments", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.model.deployments.update.short", Method: http.MethodPatch, Path: "/admin/v1/deployments/{deploymentId}", Body: bodyPayload, IfMatch: true},
		lifecycle("drain"),
		lifecycle("disable"),
		lifecycle("enable"),
		lifecycle("retire"),
		{Use: "delete <id>", ShortKey: "cli.remote.model.deployments.delete.short", Method: http.MethodDelete, Path: "/admin/v1/deployments/{deploymentId}"},
	})
	return g
}

func routeWriteSpecs() []verbSpec {
	return []verbSpec{
		{Use: "create", ShortKey: "cli.remote.route.create.short", Method: http.MethodPost, Path: "/admin/v1/routes", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.route.update.short", Method: http.MethodPut, Path: "/admin/v1/routes/{routeId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <id>", ShortKey: "cli.remote.route.delete.short", Method: http.MethodDelete, Path: "/admin/v1/routes/{routeId}"},
	}
}

func policyGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "policy", "cli.remote.policy.short", []string{"policies"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.policy.list.short", Method: http.MethodGet, Path: "/admin/v1/policies", List: true},
		{Use: "get <id>", ShortKey: "cli.remote.policy.get.short", Method: http.MethodGet, Path: "/admin/v1/policies/{policyId}"},
		{Use: "update <id>", ShortKey: "cli.remote.policy.update.short", Method: http.MethodPut, Path: "/admin/v1/policies/{policyId}", Body: bodyPayload, IfMatch: true},
		{Use: "validate", ShortKey: "cli.remote.policy.validate.short", Method: http.MethodPost, Path: "/admin/v1/policies/validate", Body: bodyPayload},
		{Use: "delete <id>", ShortKey: "cli.remote.policy.delete.short", Method: http.MethodDelete, Path: "/admin/v1/policies/{policyId}"},
	})
	return g
}

func budgetWriteSpecs() []verbSpec {
	return []verbSpec{
		{Use: "list", ShortKey: "cli.remote.budget.list.short", Method: http.MethodGet, Path: "/admin/v1/budgets", List: true},
		{Use: "get <id>", ShortKey: "cli.remote.budget.get.short", Method: http.MethodGet, Path: "/admin/v1/budgets/{budgetId}"},
		{Use: "create", ShortKey: "cli.remote.budget.create.short", Method: http.MethodPost, Path: "/admin/v1/budgets", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.budget.update.short", Method: http.MethodPut, Path: "/admin/v1/budgets/{budgetId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <id>", ShortKey: "cli.remote.budget.delete.short", Method: http.MethodDelete, Path: "/admin/v1/budgets/{budgetId}"},
	}
}

func budgetLeasesGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "leases", "cli.remote.budget.leases.short", nil)
	addVerbs(g, opts, []verbSpec{
		{Use: "inspect <id>", ShortKey: "cli.remote.budget.leases.inspect.short", Method: http.MethodGet, Path: "/admin/v1/budgets/{budgetId}/leases"},
	})
	return g
}

func makeKillswitchGroup(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	g := group("killswitch", i18n.T(loc, "cli.remote.killswitch.short"))
	g.AddCommand(getCommand(opts, endpoint{"list", i18n.T(loc, "cli.remote.killswitch.list.short"), "/admin/v1/kill-switches"}))
	addVerbs(g, opts, []verbSpec{
		{Use: "trigger", ShortKey: "cli.remote.killswitch.trigger.short", Method: http.MethodPost, Path: "/admin/v1/kill-switches", Body: bodyPayload},
		{Use: "clear <id>", ShortKey: "cli.remote.killswitch.clear.short", Method: http.MethodDelete, Path: "/admin/v1/kill-switches/{switchId}"},
	})
	return g
}

func makeAuditGroup(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	g := group("audit", i18n.T(loc, "cli.remote.audit.short"))
	g.AddCommand(getCommand(opts, endpoint{"list", i18n.T(loc, "cli.remote.audit.list.short"), "/admin/v1/audit-events"}))
	g.AddCommand(apiCommand(opts, endpoint{"verify", i18n.T(loc, "cli.remote.audit.verify.short"), "/admin/v1/audit-events/verify"}, http.MethodPost))
	addVerbs(g, opts, []verbSpec{
		{Use: "export", ShortKey: "cli.remote.audit.export.short", Method: http.MethodGet, Path: "/admin/v1/audit-events/export", List: true},
	})
	return g
}

func mcpGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "mcp", "cli.remote.mcp.short", nil)
	servers := verbGroup(opts, "servers", "cli.remote.mcp.servers.short", nil)
	addVerbs(servers, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.mcp.servers.list.short", Method: http.MethodGet, Path: "/admin/v1/mcp/servers", List: true},
		{Use: "create", ShortKey: "cli.remote.mcp.servers.create.short", Method: http.MethodPost, Path: "/admin/v1/mcp/servers", Body: bodyPayload},
		{Use: "sync <serverId>", ShortKey: "cli.remote.mcp.servers.sync.short", Method: http.MethodPost, Path: "/admin/v1/mcp/servers/{serverId}/sync-tools", Body: bodyPayload},
	})
	g.AddCommand(servers)
	grants := verbGroup(opts, "grants", "cli.remote.mcp.grants.short", nil)
	addVerbs(grants, opts, []verbSpec{
		{Use: "list <toolId>", ShortKey: "cli.remote.mcp.grants.list.short", Method: http.MethodGet, Path: "/admin/v1/mcp/tools/{toolId}/grants"},
		{Use: "create <toolId>", ShortKey: "cli.remote.mcp.grants.create.short", Method: http.MethodPost, Path: "/admin/v1/mcp/tools/{toolId}/grants", Body: bodyPayload},
		{Use: "delete <grantId>", ShortKey: "cli.remote.mcp.grants.delete.short", Method: http.MethodDelete, Path: "/admin/v1/mcp/grants/{grantId}"},
	})
	g.AddCommand(grants)
	pins := verbGroup(opts, "pins", "cli.remote.mcp.pins.short", nil)
	addVerbs(pins, opts, []verbSpec{
		{Use: "approve-drift <toolId>", ShortKey: "cli.remote.mcp.pins.approve_drift.short", Method: http.MethodPost, Path: "/admin/v1/mcp/tools/{toolId}/approve-schema", Body: bodyPayload, IfMatch: true},
	})
	g.AddCommand(pins)
	return g
}

func a2aGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "a2a", "cli.remote.a2a.short", nil)
	agents := verbGroup(opts, "agents", "cli.remote.a2a.agents.short", nil)
	addVerbs(agents, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.a2a.agents.list.short", Method: http.MethodGet, Path: "/admin/v1/a2a/agents", List: true},
		{Use: "create", ShortKey: "cli.remote.a2a.agents.create.short", Method: http.MethodPost, Path: "/admin/v1/a2a/agents", Body: bodyPayload},
	})
	g.AddCommand(agents)
	tasks := verbGroup(opts, "tasks", "cli.remote.a2a.tasks.short", nil)
	addVerbs(tasks, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.a2a.tasks.list.short", Method: http.MethodGet, Path: "/admin/v1/a2a/tasks", List: true},
		{Use: "resume <taskId>", ShortKey: "cli.remote.a2a.tasks.resume.short", Method: http.MethodPost, Path: "/admin/v1/a2a/tasks/{taskId}/resume", Body: bodyPayload},
		{Use: "cancel <taskId>", ShortKey: "cli.remote.a2a.tasks.cancel.short", Method: http.MethodPost, Path: "/admin/v1/a2a/tasks/{taskId}/cancel", Body: bodyPayload},
	})
	g.AddCommand(tasks)
	return g
}

func secretGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "secret", "cli.remote.secret.short", []string{"secrets"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.secret.list.short", Method: http.MethodGet, Path: "/admin/v1/secrets", List: true},
		{Use: "create", ShortKey: "cli.remote.secret.create.short", Method: http.MethodPost, Path: "/admin/v1/secrets", Body: bodySecret, Secret: true, SecretField: "secret_value"},
		{Use: "rotate <credentialId>", ShortKey: "cli.remote.secret.rotate.short", Method: http.MethodPut, Path: "/admin/v1/secrets/{credentialId}", Body: bodySecret, Secret: true, SecretField: "secret_value"},
		{Use: "delete <credentialId>", ShortKey: "cli.remote.secret.delete.short", Method: http.MethodDelete, Path: "/admin/v1/secrets/{credentialId}"},
	})
	return g
}

func vaultGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "vault", "cli.remote.vault.short", nil)
	keks := verbGroup(opts, "keks", "cli.remote.vault.keks.short", nil)
	addVerbs(keks, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.vault.keks.list.short", Method: http.MethodGet, Path: "/admin/v1/vault/keks", List: true},
		{Use: "retire <kekId>", ShortKey: "cli.remote.vault.keks.retire.short", Method: http.MethodPost, Path: "/admin/v1/vault/keks/{kekId}/retire", Body: bodyPayload},
	})
	g.AddCommand(keks)
	return g
}

func approvalsGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "approvals", "cli.remote.approvals.short", nil)
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.approvals.list.short", Method: http.MethodGet, Path: "/admin/v1/approvals", List: true},
		{Use: "approve <id>", ShortKey: "cli.remote.approvals.approve.short", Method: http.MethodPost, Path: "/admin/v1/approvals/{approvalId}/decide", Body: bodyAction, ActionField: "decision", ActionValue: "APPROVE"},
		{Use: "reject <id>", ShortKey: "cli.remote.approvals.reject.short", Method: http.MethodPost, Path: "/admin/v1/approvals/{approvalId}/decide", Body: bodyAction, ActionField: "decision", ActionValue: "REJECT"},
	})
	return g
}

func adminRemoteGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "admin", "cli.remote.admin.short", nil)
	g.AddCommand(approvalsGroup(opts))
	g.AddCommand(makeKillswitchGroup(opts))
	g.AddCommand(makeAuditGroup(opts))
	return g
}

func securityGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "security", "cli.remote.security.short", nil)
	g.AddCommand(makeKillswitchGroup(opts))
	return g
}
