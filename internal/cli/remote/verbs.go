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
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/organizations", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/organizations", Body: bodyPayload},
		{Use: "update <orgId>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/organizations/{orgId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <orgId>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/organizations/{orgId}"},
		{Use: "suspend <orgId>", ShortKey: "cli.remote.write.verb.suspend.short", Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/suspend"},
		{Use: "resume <orgId>", ShortKey: "cli.remote.write.verb.resume.short", Method: http.MethodPost, Path: "/admin/v1/organizations/{orgId}/resume"},
	})
	trustPolicy := verbGroup(opts, "trust-policy", "cli.remote.org.trust_policy.short", nil)
	addVerbs(trustPolicy, opts, []verbSpec{
		{Use: "set <orgId>", ShortKey: "cli.remote.write.verb.set.short", Method: http.MethodPut, Path: "/admin/v1/organizations/{orgId}/extension-policies", Body: bodyPayload},
	})
	g.AddCommand(trustPolicy)

	ou := verbGroup(opts, "ou", "cli.remote.org.ou.short", nil)
	addVerbs(ou, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/org-units", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/org-units", Body: bodyPayload},
		{Use: "get <ouId>", ShortKey: "cli.remote.write.verb.get.short", Method: http.MethodGet, Path: "/admin/v1/org-units/{orgUnitId}"},
		{Use: "update <ouId>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/org-units/{orgUnitId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <ouId>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/org-units/{orgUnitId}"},
	})
	g.AddCommand(ou)

	idp := verbGroup(opts, "idp", "cli.remote.org.idp.short", nil)
	addVerbs(idp, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/identity-providers", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/identity-providers", Body: bodyPayload},
		{Use: "get <idpId>", ShortKey: "cli.remote.write.verb.get.short", Method: http.MethodGet, Path: "/admin/v1/identity-providers/{idpId}"},
		{Use: "update <idpId>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/identity-providers/{idpId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <idpId>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/identity-providers/{idpId}"},
	})
	g.AddCommand(idp)

	scim := verbGroup(opts, "scim-token", "cli.remote.org.scim_token.short", nil)
	addVerbs(scim, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/scim/tokens", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/scim/tokens", Body: bodyPayload},
		{Use: "revoke <tokenId>", ShortKey: "cli.remote.write.verb.revoke.short", Method: http.MethodDelete, Path: "/admin/v1/scim/tokens/{tokenId}"},
	})
	g.AddCommand(scim)
	return g
}

func projectGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "project", "cli.remote.project.short", []string{"projects"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/projects", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/projects", Body: bodyPayload},
		{Use: "delete <prjId>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/projects/{projectId}"},
	})
	envGroup := verbGroup(opts, "env", "cli.remote.project.env.short", nil)
	addVerbs(envGroup, opts, []verbSpec{
		{Use: "list <prjId>", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/projects/{projectId}/environments", List: true},
		{Use: "create <prjId>", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/projects/{projectId}/environments", Body: bodyPayload},
	})
	g.AddCommand(envGroup)
	return g
}

func keyWriteSpecs() []verbSpec {
	return []verbSpec{
		{Use: "get <id>", ShortKey: "cli.remote.write.verb.get.short", Method: http.MethodGet, Path: "/admin/v1/virtual-keys/{keyId}"},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/virtual-keys/{keyId}", Body: bodyPayload, IfMatch: true},
		{Use: "rotate <id>", ShortKey: "cli.remote.write.verb.rotate.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/rotate", Body: bodyPayload},
		{Use: "suspend <id>", ShortKey: "cli.remote.write.verb.suspend.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/suspend"},
		{Use: "revoke <id>", ShortKey: "cli.remote.write.verb.revoke.short", Method: http.MethodPost, Path: "/admin/v1/virtual-keys/{keyId}/revoke"},
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/virtual-keys/{keyId}"},
	}
}

func connectionWriteSpecs() []verbSpec {
	lifecycle := func(verb, action string) verbSpec {
		return verbSpec{Use: verb + " <id>", ShortKey: "cli.remote.write.verb." + verb + ".short", Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/lifecycle", Body: bodyAction, ActionField: "action", ActionValue: action}
	}
	return []verbSpec{
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/connections", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/connections/{connectionId}", Body: bodyPayload, IfMatch: true},
		{Use: "probe <id>", ShortKey: "cli.remote.write.verb.probe.short", Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/test"},
		lifecycle("drain", "drain"),
		lifecycle("disable", "disable"),
		lifecycle("enable", "enable"),
		lifecycle("retire", "retire"),
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/connections/{connectionId}"},
	}
}

func modelWriteSpecs() []verbSpec {
	lifecycle := func(verb string) verbSpec {
		return verbSpec{Use: verb + " <id>", ShortKey: "cli.remote.write.verb." + verb + ".short", Method: http.MethodPost, Path: "/admin/v1/models/{modelId}/lifecycle", Body: bodyAction, ActionField: "action", ActionValue: verb}
	}
	return []verbSpec{
		{Use: "get <id>", ShortKey: "cli.remote.write.verb.get.short", Method: http.MethodGet, Path: "/admin/v1/models/{modelId}"},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/models", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/models/{modelId}", Body: bodyPayload, IfMatch: true},
		{Use: "discover <connectionId>", ShortKey: "cli.remote.write.verb.discover.short", Method: http.MethodPost, Path: "/admin/v1/connections/{connectionId}/discover-models", Body: bodyPayload},
		lifecycle("deprecate"),
		lifecycle("drain"),
		lifecycle("disable"),
		lifecycle("enable"),
		lifecycle("retire"),
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/models/{modelId}"},
	}
}

func deploymentsGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "deployments", "cli.remote.model.deployments.short", nil)
	lifecycle := func(verb string) verbSpec {
		return verbSpec{Use: verb + " <id>", ShortKey: "cli.remote.write.verb." + verb + ".short", Method: http.MethodPost, Path: "/admin/v1/deployments/{deploymentId}/lifecycle", Body: bodyAction, ActionField: "action", ActionValue: verb}
	}
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/deployments", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/deployments", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPatch, Path: "/admin/v1/deployments/{deploymentId}", Body: bodyPayload, IfMatch: true},
		lifecycle("drain"),
		lifecycle("disable"),
		lifecycle("enable"),
		lifecycle("retire"),
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/deployments/{deploymentId}"},
	})
	return g
}

func routeWriteSpecs() []verbSpec {
	return []verbSpec{
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/routes", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPut, Path: "/admin/v1/routes/{routeId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/routes/{routeId}"},
	}
}

func policyGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "policy", "cli.remote.policy.short", []string{"policies"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/policies", List: true},
		{Use: "get <id>", ShortKey: "cli.remote.write.verb.get.short", Method: http.MethodGet, Path: "/admin/v1/policies/{policyId}"},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPut, Path: "/admin/v1/policies/{policyId}", Body: bodyPayload, IfMatch: true},
		{Use: "validate", ShortKey: "cli.remote.write.verb.validate.short", Method: http.MethodPost, Path: "/admin/v1/policies/validate", Body: bodyPayload},
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/policies/{policyId}"},
	})
	return g
}

func budgetWriteSpecs() []verbSpec {
	return []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/budgets", List: true},
		{Use: "get <id>", ShortKey: "cli.remote.write.verb.get.short", Method: http.MethodGet, Path: "/admin/v1/budgets/{budgetId}"},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/budgets", Body: bodyPayload},
		{Use: "update <id>", ShortKey: "cli.remote.write.verb.update.short", Method: http.MethodPut, Path: "/admin/v1/budgets/{budgetId}", Body: bodyPayload, IfMatch: true},
		{Use: "delete <id>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/budgets/{budgetId}"},
	}
}

func budgetLeasesGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "leases", "cli.remote.budget.leases.short", nil)
	addVerbs(g, opts, []verbSpec{
		{Use: "inspect <id>", ShortKey: "cli.remote.write.verb.inspect.short", Method: http.MethodGet, Path: "/admin/v1/budgets/{budgetId}/leases"},
	})
	return g
}

func makeKillswitchGroup(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	g := group("killswitch", i18n.T(loc, "cli.remote.killswitch.short"))
	g.AddCommand(getCommand(opts, endpoint{"list", i18n.T(loc, "cli.remote.killswitch.list.short"), "/admin/v1/kill-switches"}))
	addVerbs(g, opts, []verbSpec{
		{Use: "trigger", ShortKey: "cli.remote.write.verb.trigger.short", Method: http.MethodPost, Path: "/admin/v1/kill-switches", Body: bodyPayload},
		{Use: "clear <id>", ShortKey: "cli.remote.write.verb.clear.short", Method: http.MethodDelete, Path: "/admin/v1/kill-switches/{switchId}"},
	})
	return g
}

func makeAuditGroup(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	g := group("audit", i18n.T(loc, "cli.remote.audit.short"))
	g.AddCommand(getCommand(opts, endpoint{"list", i18n.T(loc, "cli.remote.audit.list.short"), "/admin/v1/audit-events"}))
	g.AddCommand(apiCommand(opts, endpoint{"verify", i18n.T(loc, "cli.remote.audit.verify.short"), "/admin/v1/audit-events/verify"}, http.MethodPost))
	addVerbs(g, opts, []verbSpec{
		{Use: "export", ShortKey: "cli.remote.write.verb.export.short", Method: http.MethodGet, Path: "/admin/v1/audit-events/export", List: true},
	})
	return g
}

func mcpGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "mcp", "cli.remote.mcp.short", nil)
	servers := verbGroup(opts, "servers", "cli.remote.mcp.servers.short", nil)
	addVerbs(servers, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/mcp/servers", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/mcp/servers", Body: bodyPayload},
		{Use: "sync <serverId>", ShortKey: "cli.remote.write.verb.sync.short", Method: http.MethodPost, Path: "/admin/v1/mcp/servers/{serverId}/sync-tools", Body: bodyPayload},
	})
	g.AddCommand(servers)
	grants := verbGroup(opts, "grants", "cli.remote.mcp.grants.short", nil)
	addVerbs(grants, opts, []verbSpec{
		{Use: "list <toolId>", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/mcp/tools/{toolId}/grants"},
		{Use: "create <toolId>", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/mcp/tools/{toolId}/grants", Body: bodyPayload},
		{Use: "delete <grantId>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/mcp/grants/{grantId}"},
	})
	g.AddCommand(grants)
	pins := verbGroup(opts, "pins", "cli.remote.mcp.pins.short", nil)
	addVerbs(pins, opts, []verbSpec{
		{Use: "approve-drift <toolId>", ShortKey: "cli.remote.write.verb.approve_drift.short", Method: http.MethodPost, Path: "/admin/v1/mcp/tools/{toolId}/approve-schema", Body: bodyPayload, IfMatch: true},
	})
	g.AddCommand(pins)
	return g
}

func a2aGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "a2a", "cli.remote.a2a.short", nil)
	agents := verbGroup(opts, "agents", "cli.remote.a2a.agents.short", nil)
	addVerbs(agents, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/a2a/agents", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/a2a/agents", Body: bodyPayload},
	})
	g.AddCommand(agents)
	tasks := verbGroup(opts, "tasks", "cli.remote.a2a.tasks.short", nil)
	addVerbs(tasks, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/a2a/tasks", List: true},
		{Use: "resume <taskId>", ShortKey: "cli.remote.write.verb.resume.short", Method: http.MethodPost, Path: "/admin/v1/a2a/tasks/{taskId}/resume", Body: bodyPayload},
		{Use: "cancel <taskId>", ShortKey: "cli.remote.write.verb.cancel.short", Method: http.MethodPost, Path: "/admin/v1/a2a/tasks/{taskId}/cancel", Body: bodyPayload},
	})
	g.AddCommand(tasks)
	return g
}

func secretGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "secret", "cli.remote.secret.short", []string{"secrets"})
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/secrets", List: true},
		{Use: "create", ShortKey: "cli.remote.write.verb.create.short", Method: http.MethodPost, Path: "/admin/v1/secrets", Body: bodySecret, Secret: true, SecretField: "secret_value"},
		{Use: "rotate <credentialId>", ShortKey: "cli.remote.write.verb.rotate.short", Method: http.MethodPut, Path: "/admin/v1/secrets/{credentialId}", Body: bodySecret, Secret: true, SecretField: "secret_value"},
		{Use: "delete <credentialId>", ShortKey: "cli.remote.write.verb.delete.short", Method: http.MethodDelete, Path: "/admin/v1/secrets/{credentialId}"},
	})
	return g
}

func vaultGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "vault", "cli.remote.vault.short", nil)
	keks := verbGroup(opts, "keks", "cli.remote.vault.keks.short", nil)
	addVerbs(keks, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/vault/keks", List: true},
		{Use: "retire <kekId>", ShortKey: "cli.remote.write.verb.retire.short", Method: http.MethodPost, Path: "/admin/v1/vault/keks/{kekId}/retire", Body: bodyPayload},
	})
	g.AddCommand(keks)
	return g
}

func approvalsGroup(opts Options) *cobra.Command {
	g := verbGroup(opts, "approvals", "cli.remote.approvals.short", nil)
	addVerbs(g, opts, []verbSpec{
		{Use: "list", ShortKey: "cli.remote.write.verb.list.short", Method: http.MethodGet, Path: "/admin/v1/approvals", List: true},
		{Use: "approve <id>", ShortKey: "cli.remote.write.verb.approve.short", Method: http.MethodPost, Path: "/admin/v1/approvals/{approvalId}/decide", Body: bodyAction, ActionField: "decision", ActionValue: "APPROVE"},
		{Use: "reject <id>", ShortKey: "cli.remote.write.verb.reject.short", Method: http.MethodPost, Path: "/admin/v1/approvals/{approvalId}/decide", Body: bodyAction, ActionField: "decision", ActionValue: "REJECT"},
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
