// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package snapshot

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// epochDelta is the classification of config_changelog rows in
// (prevEpoch, targetEpoch] driving incremental hydration (TP-IMP-0053,
// ARCH-006, FND-002): only organizations named by org-scoped rows are
// reloaded, catalog-neutral rows (emergency kill-switches, budgets,
// secret credentials) advance the epoch without touching catalog maps,
// provider-family rows force a provider catalog reload (that view joins
// global adapter/model tables), and anything unclassified falls back to
// the legacy full reload so correctness never depends on the classifier.
type epochDelta struct {
	orgIDs           map[string]bool
	reloadProviders  bool
	catalogNeutral   bool // every row is catalog-neutral: reuse previous catalogs verbatim
	fullReload       bool
	affectedRowCount int
}

var (
	// catalogNeutralKinds never appear in ConfigSnapshot catalogs.
	catalogNeutralKinds = map[string]bool{
		"emergency_kill_switch": true,
		"budget_ledger":         true,
		"secret_credential":     true,
	}
	// providerKinds feed ProviderCatalogView (adapters join installations,
	// packages, and versions; connections/models/deployments are scoped).
	providerKinds = map[string]bool{
		"provider_adapter":       true,
		"provider_connection":    true,
		"logical_model":          true,
		"model_deployment":       true,
		"extension_installation": true,
		"extension_package":      true,
		"extension_version":      true,
	}
	// orgScopedKinds reload exactly their org's effective/keys/policies/routes.
	orgScopedKinds = map[string]bool{
		"virtual_key": true,
		"organization": true,
		"project":      true,
		"environment":  true,
		"policy":       true,
		"route_policy": true,
	}
)

func classifyDelta(rows []deltaRow) epochDelta {
	d := epochDelta{orgIDs: make(map[string]bool), catalogNeutral: len(rows) > 0}
	d.affectedRowCount = len(rows)
	for _, r := range rows {
		kind := strings.TrimSpace(r.entityKind)
		orgID := strings.TrimSpace(r.orgID)
		switch {
		case catalogNeutralKinds[kind]:
			// Epoch advances; catalogs untouched.
		case providerKinds[kind]:
			d.catalogNeutral = false
			d.reloadProviders = true
			if orgID != "" {
				d.orgIDs[orgID] = true
			}
		case orgScopedKinds[kind]:
			d.catalogNeutral = false
			if orgID == "" {
				d.fullReload = true
			} else {
				d.orgIDs[orgID] = true
			}
		default:
			d.catalogNeutral = false
			d.fullReload = true
		}
	}
	if len(rows) == 0 {
		d.fullReload = true
		d.catalogNeutral = false
	}
	// Provider catalogs join deployment/connection/model rows that
	// config-apply style writers may mutate alongside an org-scoped
	// changelog row (legacy full-reload semantics refreshed them on any
	// epoch advance). Reloading providers on any org-affecting delta
	// preserves that contract; the eliminated cost is the O(N_orgs)
	// per-org catalog loop (effective/keys/policies/routes), which stays
	// scoped to affected organizations. Catalog-neutral deltas above
	// still reuse everything.
	if len(d.orgIDs) > 0 {
		d.reloadProviders = true
	}
	return d
}

type deltaRow struct {
	orgID      string
	entityKind string
}

func readDeltaSinceSQL(ctx context.Context, tx *sql.Tx, d port.Dialect, afterEpoch, uptoEpoch int64) ([]deltaRow, error) {
	rows, err := tx.QueryContext(ctx, port.Rebind(d, `
		SELECT COALESCE(org_id, ''), entity_kind
		FROM config_changelog
		WHERE config_epoch > ? AND config_epoch <= ?
		ORDER BY config_epoch ASC`), afterEpoch, uptoEpoch)
	if err != nil {
		return nil, fmt.Errorf("snapshot: read epoch delta: %w", err)
	}
	defer rows.Close()
	var out []deltaRow
	for rows.Next() {
		var r deltaRow
		if err := rows.Scan(&r.orgID, &r.entityKind); err != nil {
			return nil, fmt.Errorf("snapshot: scan epoch delta: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("snapshot: iterate epoch delta: %w", err)
	}
	return out, nil
}

func cloneKeyMaps(cur *ConfigSnapshot, affected map[string]bool) (byActiveH, byPrevH map[[32]byte]*VirtualKeyView, byID map[string]*VirtualKeyView) {
	byActiveH = make(map[[32]byte]*VirtualKeyView, len(cur.byActiveHash))
	for k, v := range cur.byActiveHash {
		byActiveH[k] = v
	}
	byPrevH = make(map[[32]byte]*VirtualKeyView, len(cur.byPrevHash))
	for k, v := range cur.byPrevHash {
		byPrevH[k] = v
	}
	byID = make(map[string]*VirtualKeyView, len(cur.byKeyID))
	for k, v := range cur.byKeyID {
		byID[k] = v
	}
	for id, v := range cur.byKeyID {
		if !affected[v.OrgID] {
			continue
		}
		delete(byID, id)
		delete(byActiveH, v.ActiveKeyHash)
		if v.HasPreviousKeyHash {
			delete(byPrevH, v.PreviousKeyHash)
		}
	}
	return byActiveH, byPrevH, byID
}

func cloneEffectiveForDelta(cur *ConfigSnapshot, affected map[string]bool) map[ScopeKey]*EffectiveConfig {
	out := make(map[ScopeKey]*EffectiveConfig, len(cur.effectiveConfigs))
	for k, v := range cur.effectiveConfigs {
		if !affected[k.OrgID] {
			out[k] = v
		}
	}
	return out
}

func clonePoliciesForDelta(cur *ConfigSnapshot, affected map[string]bool) *PolicyCatalogView {
	cat := &PolicyCatalogView{byScope: make(map[PolicyScopeKey][]*PolicyRecordView, len(cur.policies.byScope))}
	for k, v := range cur.policies.byScope {
		if !affected[k.OrgID] {
			cat.byScope[k] = v
		}
	}
	return cat
}

func cloneRoutesForDelta(cur *ConfigSnapshot, affected map[string]bool) *RouteCatalogView {
	cat := &RouteCatalogView{
		byID:  make(map[string]*RoutePolicyView, len(cur.routes.byID)),
		byKey: make(map[RouteLookupKey]*RoutePolicyView, len(cur.routes.byKey)),
	}
	for id, v := range cur.routes.byID {
		if !affected[v.OrgID] {
			cat.byID[id] = v
		}
	}
	for k, v := range cur.routes.byKey {
		if !affected[v.OrgID] {
			cat.byKey[k] = v
		}
	}
	return cat
}

// loadDeltaCatalogs hydrates only the delta's affected organizations into
// cloned catalog maps, reusing untouched slices/views from cur. Providers
// reload fully when the delta names a provider-family kind, and are reused
// verbatim otherwise.
func (m *Manager) loadDeltaCatalogs(ctx context.Context, tx *sql.Tx, cur *ConfigSnapshot, d epochDelta) (
	effective map[ScopeKey]*EffectiveConfig,
	byActive map[[32]byte]*VirtualKeyView,
	byPrev map[[32]byte]*VirtualKeyView,
	byID map[string]*VirtualKeyView,
	providers *ProviderCatalogView,
	policies *PolicyCatalogView,
	routes *RouteCatalogView,
	err error,
) {
	if d.catalogNeutral && len(d.orgIDs) == 0 && !d.reloadProviders {
		return cur.effectiveConfigs, cur.byActiveHash, cur.byPrevHash, cur.byKeyID, cur.providers, cur.policies, cur.routes, nil
	}
	byActive, byPrev, byID = cloneKeyMaps(cur, d.orgIDs)
	effective = cloneEffectiveForDelta(cur, d.orgIDs)
	policies = clonePoliciesForDelta(cur, d.orgIDs)
	routes = cloneRoutesForDelta(cur, d.orgIDs)

	if m.dialect == port.DialectPostgres {
		providers = cur.providers
		if d.reloadProviders {
			// C1 fix (TP-IMP-0053 CR): RLS-scoped provider loaders only
			// return the GUC org's rows, so a fresh provider view must be
			// hydrated for ALL organizations (mirroring the legacy full
			// reload), not just the delta's affected orgs. Global-only
			// deltas (orgIDs empty) must still reload every org.
			providers = newProviderCatalogView()
			if err := loadAdaptersSQL(ctx, tx, providers); err != nil {
				return nil, nil, nil, nil, nil, nil, nil, err
			}
			if err := loadLogicalModelsSQL(ctx, tx, providers); err != nil {
				return nil, nil, nil, nil, nil, nil, nil, err
			}
			allOrgIDs, lerr := listOrgIDsTx(ctx, tx)
			if lerr != nil {
				return nil, nil, nil, nil, nil, nil, nil, lerr
			}
			for _, oid := range allOrgIDs {
				if serr := setOrgRLSTx(ctx, tx, m.dialect, oid); serr != nil {
					return nil, nil, nil, nil, nil, nil, nil, serr
				}
				if perr := loadProviderCatalogScopedSQL(ctx, tx, m.dialect, providers, m.keyring); perr != nil {
					return nil, nil, nil, nil, nil, nil, nil, perr
				}
			}
		}
		orgIDs := make([]string, 0, len(d.orgIDs))
		for oid := range d.orgIDs {
			orgIDs = append(orgIDs, oid)
		}
		slices.Sort(orgIDs)
		for _, oid := range orgIDs {
			if serr := setOrgRLSTx(ctx, tx, m.dialect, oid); serr != nil {
				return nil, nil, nil, nil, nil, nil, nil, serr
			}
			if eerr := loadEffectiveConfigsIntoSQL(ctx, tx, effective); eerr != nil {
				return nil, nil, nil, nil, nil, nil, nil, eerr
			}
			if verr := loadVirtualKeysIntoSQL(ctx, tx, byActive, byPrev, byID); verr != nil {
				return nil, nil, nil, nil, nil, nil, nil, verr
			}
			loadPoliciesIntoSQL(ctx, tx, m.dialect, policies)
			loadRoutesIntoSQL(ctx, tx, routes)
		}
		return effective, byActive, byPrev, byID, providers, policies, routes, nil
	}

	// SQLite: explicit org filters (no RLS GUC scoping).
	for oid := range d.orgIDs {
		if eerr := loadEffectiveConfigsForOrgSQL(ctx, tx, oid, effective); eerr != nil {
			return nil, nil, nil, nil, nil, nil, nil, eerr
		}
		if verr := loadVirtualKeysForOrgSQL(ctx, tx, oid, byActive, byPrev, byID); verr != nil {
			return nil, nil, nil, nil, nil, nil, nil, verr
		}
		loadPoliciesForOrgIntoSQL(ctx, tx, port.DialectSQLite, oid, policies)
		loadRoutesForOrgIntoSQL(ctx, tx, oid, routes)
	}
	providers = cur.providers
	if d.reloadProviders {
		providers, err = loadProviderCatalogSQL(ctx, tx, m.keyring)
		if err != nil {
			return nil, nil, nil, nil, nil, nil, nil, err
		}
	}
	return effective, byActive, byPrev, byID, providers, policies, routes, nil
}


