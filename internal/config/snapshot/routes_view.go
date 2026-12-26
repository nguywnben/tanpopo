// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package snapshot

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// RouteStrategy constants matching route_policies.strategy CHECK constraint.
const (
	RouteStrategyPriorityFailover = "PRIORITY_FAILOVER"
	RouteStrategyWeightedRR       = "WEIGHTED_ROUND_ROBIN"
	RouteStrategyWeighted         = "WEIGHTED"
	RouteStrategyLowestCost       = "LOWEST_COST"
	RouteStrategyLowestLatency    = "LOWEST_LATENCY_EWMA"
	// RouteStrategyPrefixAffinity is the DOM-04 Part 1 SipHash prefix
	// affinity strategy (TP-IMP-0068, FEAT-025). The value is admitted by
	// the DB CHECK since migrations 0031/0011.
	RouteStrategyPrefixAffinity = "PREFIX_AFFINITY_CONSISTENT_HASH"
	// RouteStrategyHybridBurst is the DOM-04 Part 1 hybrid on-prem GPU to
	// residency-compliant cloud bursting strategy (TP-IMP-0068, FEAT-030).
	RouteStrategyHybridBurst = "HYBRID_GPU_BURST"
)

// AffinityRoutingConfig tunes SipHash bounded-load consistent hashing
// (TP-IMP-0068, FEAT-025). Zero values resolve to resolver defaults.
type AffinityRoutingConfig struct {
	MaxLoadFactorMilli int `json:"max_load_factor_milli,omitempty"`
	VirtualNodes       int `json:"virtual_nodes,omitempty"`
}

// ScoringRoutingConfig tunes TTFT/TPOT SLO-aware multi-objective scoring
// (TP-IMP-0068, FEAT-026). Weights are basis points; zero weights mean the
// scoring stage is inactive for the route.
type ScoringRoutingConfig struct {
	TTFTWeightBPS           int   `json:"ttft_weight_bps,omitempty"`
	TPOTWeightBPS           int   `json:"tpot_weight_bps,omitempty"`
	CostWeightBPS           int   `json:"cost_weight_bps,omitempty"`
	MinExplorationWeightPct int   `json:"min_exploration_weight_pct,omitempty"`
	EWMAAlphaBPS            int   `json:"ewma_alpha_bps,omitempty"`
	TTFTSLOMs               int64 `json:"ttft_slo_ms,omitempty"`
	TPOTSLOMs               int64 `json:"tpot_slo_ms,omitempty"`
}

// BurstRoutingConfig tunes hybrid on-prem to cloud bursting (TP-IMP-0068,
// FEAT-030). ExitHysteresisMilli must stay below 1000 (ratio < 1.0).
type BurstRoutingConfig struct {
	MaxInflightRequests  int64 `json:"max_inflight_requests,omitempty"`
	MaxQueueDepth        int64 `json:"max_queue_depth,omitempty"`
	BurstTTFTThresholdMs int64 `json:"burst_ttft_threshold_ms,omitempty"`
	ExitHysteresisMilli  int   `json:"exit_hysteresis_milli,omitempty"`
	BudgetMicros         int64 `json:"budget_micros,omitempty"`
}

// ConditionalRuleRoutingConfig is one RouteRule.When predicate plus the
// deployment subset it selects (TP-IMP-0069, FEAT-027).
type ConditionalRuleRoutingConfig struct {
	When          string   `json:"when"`
	DeploymentIDs []string `json:"deployment_ids,omitempty"`
}

// CanaryRoutingConfig persisted in routing_config_json (TP-IMP-0069,
// FEAT-027): basis-point sticky split toward DeploymentIDs.
type CanaryRoutingConfig struct {
	WeightBPS     int      `json:"weight_bps,omitempty"`
	DeploymentIDs []string `json:"deployment_ids,omitempty"`
}

// ShadowRoutingConfig persisted in routing_config_json (TP-IMP-0069,
// FEAT-027): default-off shadow mirroring bounded by a positive
// micro-USD budget cap.
type ShadowRoutingConfig struct {
	DeploymentID    string `json:"deployment_id"`
	BudgetCapMicros int64  `json:"budget_cap_micros"`
}

// RoutingPluginRoutingConfig persisted in routing_config_json
// (TP-IMP-0069, FEAT-028): ROUTING_STRATEGY extension binding with
// FAIL_OPEN_TO_CORE_SCORER fallback to a built-in strategy.
type RoutingPluginRoutingConfig struct {
	ExtensionID      string `json:"extension_id"`
	FallbackStrategy string `json:"fallback_builtin_strategy,omitempty"`
	ConfigJSON       string `json:"strategy_config_json,omitempty"`
}

// RoutingConfig is the parsed route_policies.routing_config_json document
// (TP-IMP-0068; DOM-04 Part 2 sections TP-IMP-0069). Absent sections keep
// pre-0069 legacy route behavior; old documents decode unchanged.
type RoutingConfig struct {
	AllowedDataRegions []string                       `json:"allowed_data_regions,omitempty"`
	Affinity           AffinityRoutingConfig          `json:"affinity,omitempty"`
	Scoring            ScoringRoutingConfig           `json:"scoring,omitempty"`
	Burst              BurstRoutingConfig             `json:"burst,omitempty"`
	Conditional        []ConditionalRuleRoutingConfig `json:"conditional,omitempty"`
	Canary             *CanaryRoutingConfig           `json:"canary,omitempty"`
	Shadow             *ShadowRoutingConfig           `json:"shadow,omitempty"`
	RoutingPlugin      *RoutingPluginRoutingConfig    `json:"routing_plugin,omitempty"`
	TranslationPolicy  string                         `json:"translation_policy,omitempty"`
	// Hedging is the FEAT-035 speculative-hedging policy
	// (TP-IMP-0070): nil/absent means hedging disabled (fail-closed).
	Hedging *HedgingRoutingConfig `json:"hedging_policy,omitempty"`
	// TTFTTimeoutMs is the FEAT-033 route TTFT bound (TP-IMP-0070
	// remedy, AC-033-01 ttft_timeout_ms): pre-first-token stall
	// threshold for executor stall classification. Nil/absent falls
	// back to the deployment first_byte_timeout_ms bound.
	TTFTTimeoutMs *int64 `json:"ttft_timeout_ms,omitempty"`
	// SemanticCache is the FEAT-045 tenant-isolated semantic-cache
	// policy (TP-IMP-0073): nil/absent means semantic caching OFF
	// (fail-closed default).
	SemanticCache *SemanticCacheRoutingConfig `json:"semantic_cache_policy,omitempty"`
	// UpstreamPromptCache is the FEAT-046 upstream prompt-cache
	// policy (TP-IMP-0073): nil/absent means no breakpoint injection
	// (canonicalization also skipped).
	UpstreamPromptCache *UpstreamPromptCacheRoutingConfig `json:"upstream_prompt_cache_policy,omitempty"`
}

// SemanticCacheRoutingConfig mirrors the semantic_cache_policy route
// key (TP-IMP-0073/FEAT-045). Mode is OFF|SHADOW_LOG_ONLY|LIVE_SERVE;
// SimilarityFloorBPS must be >= 9500 when set.
type SemanticCacheRoutingConfig struct {
	Mode                    string `json:"mode"`
	SimilarityFloorBPS      *int64 `json:"similarity_floor_bps,omitempty"`
	TTLMs                   *int64 `json:"ttl_ms,omitempty"`
	ExtensionInstallationID string `json:"extension_installation_id,omitempty"`
}

// UpstreamPromptCacheRoutingConfig mirrors the
// upstream_prompt_cache_policy route key (TP-IMP-0073/FEAT-046).
// Policy is AUTO_5M_DEFAULT|EXTENDED_1H_OPT_IN|OFF. CachingTarget,
// when set, overrides adapter-slug target detection at the gateway.
type UpstreamPromptCacheRoutingConfig struct {
	Policy        string `json:"policy"`
	CachingTarget *bool  `json:"caching_target,omitempty"`
}

// HedgingRoutingConfig mirrors the hedging_policy route key
// (TP-IMP-0070/FEAT-035). HedgeAfterMs is the pre-first-token stall
// threshold; MaxHedgeRatePct caps hedge dispatch share (0..100).
type HedgingRoutingConfig struct {
	Enabled         bool  `json:"enabled"`
	HedgeAfterMs    int64 `json:"hedge_after_ms,omitempty"`
	MaxHedgeRatePct int64 `json:"max_hedge_rate_pct,omitempty"`
}

// HasDynamic reports whether any DOM-04 Part 2 section is configured.
func (c RoutingConfig) HasDynamic() bool {
	return len(c.Conditional) > 0 || c.Canary != nil || c.Shadow != nil ||
		c.RoutingPlugin != nil || c.TranslationPolicy != "" || c.Hedging != nil || c.TTFTTimeoutMs != nil ||
		c.SemanticCache != nil || c.UpstreamPromptCache != nil
}

// HasScoring reports whether multi-objective scoring is configured.
func (c RoutingConfig) HasScoring() bool {
	return c.Scoring.TTFTWeightBPS > 0 || c.Scoring.TPOTWeightBPS > 0 || c.Scoring.CostWeightBPS > 0
}

// Clone returns a deep copy of the routing configuration.
func (c RoutingConfig) Clone() RoutingConfig {
	cp := c
	if len(c.AllowedDataRegions) > 0 {
		cp.AllowedDataRegions = append([]string(nil), c.AllowedDataRegions...)
	}
	if len(c.Conditional) > 0 {
		cp.Conditional = make([]ConditionalRuleRoutingConfig, len(c.Conditional))
		for i, rule := range c.Conditional {
			cp.Conditional[i] = ConditionalRuleRoutingConfig{
				When:          rule.When,
				DeploymentIDs: append([]string(nil), rule.DeploymentIDs...),
			}
		}
	}
	if c.Canary != nil {
		canary := *c.Canary
		canary.DeploymentIDs = append([]string(nil), c.Canary.DeploymentIDs...)
		cp.Canary = &canary
	}
	if c.Shadow != nil {
		shadow := *c.Shadow
		cp.Shadow = &shadow
	}
	if c.RoutingPlugin != nil {
		plugin := *c.RoutingPlugin
		cp.RoutingPlugin = &plugin
	}
	if c.Hedging != nil {
		hedging := *c.Hedging
		cp.Hedging = &hedging
	}
	if c.TTFTTimeoutMs != nil {
		ttft := *c.TTFTTimeoutMs
		cp.TTFTTimeoutMs = &ttft
	}
	if c.SemanticCache != nil {
		sem := *c.SemanticCache
		if sem.SimilarityFloorBPS != nil {
			floor := *sem.SimilarityFloorBPS
			sem.SimilarityFloorBPS = &floor
		}
		if sem.TTLMs != nil {
			ttl := *sem.TTLMs
			sem.TTLMs = &ttl
		}
		cp.SemanticCache = &sem
	}
	if c.UpstreamPromptCache != nil {
		up := *c.UpstreamPromptCache
		if up.CachingTarget != nil {
			ct := *up.CachingTarget
			up.CachingTarget = &ct
		}
		cp.UpstreamPromptCache = &up
	}
	return cp
}

// MarshalRoutingConfigJSON encodes a routing configuration for persistence.
// The zero configuration encodes as "{}" so legacy rows stay byte-stable.
func MarshalRoutingConfigJSON(c RoutingConfig) (string, error) {
	if len(c.AllowedDataRegions) == 0 && c.Affinity == (AffinityRoutingConfig{}) &&
		c.Scoring == (ScoringRoutingConfig{}) && c.Burst == (BurstRoutingConfig{}) &&
		!c.HasDynamic() {
		return "{}", nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ParseRoutingConfigJSONStrict decodes a routing_config_json document
// fail-closed: the document must be a single JSON object.
func ParseRoutingConfigJSONStrict(raw string) (RoutingConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return RoutingConfig{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	var cfg RoutingConfig
	if err := dec.Decode(&cfg); err != nil {
		return RoutingConfig{}, fmt.Errorf("decode routing_config_json: %w", err)
	}
	if dec.More() {
		return RoutingConfig{}, fmt.Errorf("routing_config_json contains trailing data")
	}
	if cfg.TTFTTimeoutMs != nil && *cfg.TTFTTimeoutMs < 0 {
		return RoutingConfig{}, fmt.Errorf("routing_config_json ttft_timeout_ms must be >= 0")
	}
	if cfg.SemanticCache != nil {
		switch strings.ToUpper(strings.TrimSpace(cfg.SemanticCache.Mode)) {
		case "OFF", "SHADOW_LOG_ONLY", "LIVE_SERVE":
			cfg.SemanticCache.Mode = strings.ToUpper(strings.TrimSpace(cfg.SemanticCache.Mode))
		default:
			return RoutingConfig{}, fmt.Errorf("routing_config_json semantic_cache_policy.mode %q invalid", cfg.SemanticCache.Mode)
		}
		if cfg.SemanticCache.SimilarityFloorBPS != nil &&
			(*cfg.SemanticCache.SimilarityFloorBPS < 9500 || *cfg.SemanticCache.SimilarityFloorBPS > 10000) {
			return RoutingConfig{}, fmt.Errorf("routing_config_json semantic_cache_policy.similarity_floor_bps must be within [9500, 10000]")
		}
		if cfg.SemanticCache.TTLMs != nil && *cfg.SemanticCache.TTLMs < 1000 {
			return RoutingConfig{}, fmt.Errorf("routing_config_json semantic_cache_policy.ttl_ms must be >= 1000")
		}
	}
	if cfg.UpstreamPromptCache != nil {
		switch strings.ToUpper(strings.TrimSpace(cfg.UpstreamPromptCache.Policy)) {
		case "OFF", "AUTO_5M_DEFAULT", "EXTENDED_1H_OPT_IN":
			cfg.UpstreamPromptCache.Policy = strings.ToUpper(strings.TrimSpace(cfg.UpstreamPromptCache.Policy))
		default:
			return RoutingConfig{}, fmt.Errorf("routing_config_json upstream_prompt_cache_policy.policy %q invalid", cfg.UpstreamPromptCache.Policy)
		}
	}
	cfg.AllowedDataRegions = normalizeRegionList(cfg.AllowedDataRegions)
	return cfg, nil
}

func normalizeRegionList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, r := range in {
		norm := strings.ToUpper(strings.TrimSpace(r))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DefaultMaxFailoverHops defines SPEC-CORE-01 default bounded retries (1 + 3 = 4 max attempts).
const DefaultMaxFailoverHops = 3

// ErrRouteConfigCorrupted indicates a route snapshot load failure requiring Fail-Closed rejection.
var ErrRouteConfigCorrupted = errors.New("snapshot: route configuration corrupted or unavailable")

// RouteLookupKey indexes route_policies by (org_id, env_id, route_slug).
type RouteLookupKey struct {
	OrgID     string
	EnvID     string
	RouteSlug string
}

// RouteTargetView is an immutable snapshot record of a route_targets row.
type RouteTargetView struct {
	OrgID         string
	RouteID       string
	DeploymentID  string
	PriorityOrder int
	Weight        int
}

// RoutePolicyView is an immutable snapshot record of a route_policies row with ordered targets.
type RoutePolicyView struct {
	ID              string
	OrgID           string
	ProjectID       string
	EnvID           string
	RouteSlug       string
	Strategy        string
	MaxFailoverHops int
	RequiredRegion  *string
	// RequestTimeoutMs is the route end-to-end deadline ceiling
	// (TP-IMP-0070/FEAT-033); nil means no route-level bound beyond
	// the client clamp default.
	RequestTimeoutMs *int64
	RoutingConfig    RoutingConfig
	Version          int64
	CreatedAtMs      int64
	UpdatedAtMs      int64
	Targets          []RouteTargetView
}

// AllowedRegions returns the route-level monotonic residency fence: the
// configured allowed_data_regions list when present, otherwise the legacy
// single required_region, otherwise nil (no route-level fence).
func (r *RoutePolicyView) AllowedRegions() []string {
	if r == nil {
		return nil
	}
	if len(r.RoutingConfig.AllowedDataRegions) > 0 {
		return r.RoutingConfig.AllowedDataRegions
	}
	if r.RequiredRegion != nil && *r.RequiredRegion != "" {
		return []string{*r.RequiredRegion}
	}
	return nil
}

// Clone returns a deep copy of RoutePolicyView.
func (r *RoutePolicyView) Clone() *RoutePolicyView {
	if r == nil {
		return nil
	}
	cp := *r
	cp.RequiredRegion = cloneStrPtr(r.RequiredRegion)
	if r.RequestTimeoutMs != nil {
		v := *r.RequestTimeoutMs
		cp.RequestTimeoutMs = &v
	}
	cp.RoutingConfig = r.RoutingConfig.Clone()
	if len(r.Targets) > 0 {
		cp.Targets = append([]RouteTargetView(nil), r.Targets...)
	}
	return &cp
}

// RouteCatalogView bundles O(1) indexes over route_policies and route_targets.
type RouteCatalogView struct {
	byID       map[string]*RoutePolicyView
	byKey      map[RouteLookupKey]*RoutePolicyView
	corruptErr error
}

// RoutesHealthy returns nil if route metadata loaded cleanly without SQL or schema errors.
func (s *ConfigSnapshot) RoutesHealthy() error {
	if s == nil || s.routes == nil {
		return fmt.Errorf("%w: snapshot route catalog missing", ErrRouteConfigCorrupted)
	}
	if s.routes.corruptErr != nil {
		return fmt.Errorf("%w: %v", ErrRouteConfigCorrupted, s.routes.corruptErr)
	}
	return nil
}

// LookupRoutePolicy performs an O(1), tenant-isolated snapshot lookup of a RoutePolicy
// matching (orgID, envID, routeSlug).
func (s *ConfigSnapshot) LookupRoutePolicy(orgID, envID, routeSlug string) (*RoutePolicyView, bool, error) {
	if err := s.RoutesHealthy(); err != nil {
		return nil, false, err
	}
	if orgID == "" || envID == "" || routeSlug == "" {
		return nil, false, nil
	}
	r, ok := s.routes.byKey[RouteLookupKey{
		OrgID:     orgID,
		EnvID:     envID,
		RouteSlug: routeSlug,
	}]
	if !ok {
		return nil, false, nil
	}
	return r.Clone(), true, nil
}

// ListRoutePolicies returns cloned route policies for worker
// enumeration (TP-IMP-0070 stall-probe worker). Order is by ID for
// determinism; callers must not mutate the returned views.
func (s *ConfigSnapshot) ListRoutePolicies() []*RoutePolicyView {
	if s == nil || s.routes == nil || s.routes.corruptErr != nil {
		return nil
	}
	out := make([]*RoutePolicyView, 0, len(s.routes.byID))
	for _, r := range s.routes.byID {
		out = append(out, r.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LookupRoutePolicyByID performs an O(1) tenant-isolated lookup of a RoutePolicy by route ID.
func (s *ConfigSnapshot) LookupRoutePolicyByID(orgID, routeID string) (*RoutePolicyView, bool, error) {
	if err := s.RoutesHealthy(); err != nil {
		return nil, false, err
	}
	if orgID == "" || routeID == "" {
		return nil, false, nil
	}
	r, ok := s.routes.byID[routeID]
	if !ok || r.OrgID != orgID {
		return nil, false, nil
	}
	return r.Clone(), true, nil
}

func loadRoutesSQL(ctx context.Context, tx *sql.Tx) *RouteCatalogView {
	cat := &RouteCatalogView{
		byID:  make(map[string]*RoutePolicyView),
		byKey: make(map[RouteLookupKey]*RoutePolicyView),
	}
	loadRoutesIntoSQL(ctx, tx, cat)
	return cat
}

func loadRoutesIntoSQL(ctx context.Context, tx *sql.Tx, cat *RouteCatalogView) {
	loadRoutesFilteredSQL(ctx, tx, cat, "", false)
}

func loadRoutesForOrgIntoSQL(ctx context.Context, tx *sql.Tx, orgID string, cat *RouteCatalogView) {
	loadRoutesFilteredSQL(ctx, tx, cat, orgID, true)
}

func loadRoutesFilteredSQL(ctx context.Context, tx *sql.Tx, cat *RouteCatalogView, orgID string, filterOrg bool) {
	if cat.corruptErr != nil {
		return
	}
	routesQuery := `
		SELECT id, org_id, project_id, env_id, route_slug, strategy,
		       max_failover_hops, required_region, request_timeout_ms, routing_config_json, version, created_at_ms, updated_at_ms
		FROM route_policies
	`
	if filterOrg {
		routesQuery += ` WHERE org_id = ?`
	}
	routesQuery += `
		ORDER BY created_at_ms ASC, id ASC
	`
	var rows *sql.Rows
	var err error
	if filterOrg {
		rows, err = tx.QueryContext(ctx, routesQuery, orgID)
	} else {
		rows, err = tx.QueryContext(ctx, routesQuery)
	}
	if err != nil {
		cat.corruptErr = fmt.Errorf("query route_policies: %w", err)
		return
	}

	var added []*RoutePolicyView
	for rows.Next() {
		var (
			r      RoutePolicyView
			reqReg sql.NullString
			reqMs  sql.NullInt64
			cfgRaw string
		)
		if scanErr := rows.Scan(
			&r.ID, &r.OrgID, &r.ProjectID, &r.EnvID, &r.RouteSlug, &r.Strategy,
			&r.MaxFailoverHops, &reqReg, &reqMs, &cfgRaw, &r.Version, &r.CreatedAtMs, &r.UpdatedAtMs,
		); scanErr != nil {
			rows.Close()
			cat.corruptErr = fmt.Errorf("scan route_policy row: %w", scanErr)
			return
		}
		parsedCfg, cfgErr := ParseRoutingConfigJSONStrict(cfgRaw)
		if cfgErr != nil {
			rows.Close()
			cat.corruptErr = fmt.Errorf("route_policy %q routing_config_json: %w", r.ID, cfgErr)
			return
		}
		r.RoutingConfig = parsedCfg
		if reqReg.Valid {
			norm := strings.ToUpper(strings.TrimSpace(reqReg.String))
			if norm != "" {
				r.RequiredRegion = &norm
			}
		}
		if reqMs.Valid {
			if reqMs.Int64 < 500 || reqMs.Int64 > 300000 {
				rows.Close()
				cat.corruptErr = fmt.Errorf("route_policy %q invalid request_timeout_ms %d", r.ID, reqMs.Int64)
				return
			}
			v := reqMs.Int64
			r.RequestTimeoutMs = &v
		}
		if r.MaxFailoverHops < 0 || r.MaxFailoverHops > 5 {
			rows.Close()
			cat.corruptErr = fmt.Errorf("route_policy %q invalid max_failover_hops %d", r.ID, r.MaxFailoverHops)
			return
		}
		r.Strategy = strings.ToUpper(strings.TrimSpace(r.Strategy))
		switch r.Strategy {
		case RouteStrategyPriorityFailover,
			RouteStrategyWeightedRR,
			RouteStrategyWeighted,
			RouteStrategyLowestCost,
			RouteStrategyLowestLatency,
			RouteStrategyPrefixAffinity,
			RouteStrategyHybridBurst:
		default:
			rows.Close()
			cat.corruptErr = fmt.Errorf("route_policy %q unsupported strategy %q", r.ID, r.Strategy)
			return
		}

		cat.byID[r.ID] = &r
		cat.byKey[RouteLookupKey{
			OrgID:     r.OrgID,
			EnvID:     r.EnvID,
			RouteSlug: r.RouteSlug,
		}] = &r
		added = append(added, &r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		cat.corruptErr = fmt.Errorf("iterate route_policies: %w", err)
		return
	}
	rows.Close()

	targetsQuery := `
		SELECT org_id, route_id, deployment_id, priority_order, weight
		FROM route_targets
	`
	if filterOrg {
		targetsQuery += ` WHERE org_id = ?`
	}
	targetsQuery += `
		ORDER BY route_id ASC, priority_order ASC, deployment_id ASC
	`
	var tRows *sql.Rows
	if filterOrg {
		tRows, err = tx.QueryContext(ctx, targetsQuery, orgID)
	} else {
		tRows, err = tx.QueryContext(ctx, targetsQuery)
	}
	if err != nil {
		cat.corruptErr = fmt.Errorf("query route_targets: %w", err)
		return
	}
	defer tRows.Close()

	for tRows.Next() {
		var tgt RouteTargetView
		if scanErr := tRows.Scan(
			&tgt.OrgID, &tgt.RouteID, &tgt.DeploymentID, &tgt.PriorityOrder, &tgt.Weight,
		); scanErr != nil {
			cat.corruptErr = fmt.Errorf("scan route_target row: %w", scanErr)
			return
		}
		if tgt.Weight < 0 {
			cat.corruptErr = fmt.Errorf("route_target (%s,%s) negative weight %d", tgt.RouteID, tgt.DeploymentID, tgt.Weight)
			return
		}
		parent, ok := cat.byID[tgt.RouteID]
		if !ok || parent.OrgID != tgt.OrgID {
			cat.corruptErr = fmt.Errorf("route_target (%s,%s) references unknown or cross-org route %q", tgt.OrgID, tgt.DeploymentID, tgt.RouteID)
			return
		}
		parent.Targets = append(parent.Targets, tgt)
	}
	if err := tRows.Err(); err != nil {
		cat.corruptErr = fmt.Errorf("iterate route_targets: %w", err)
		return
	}

	for _, r := range added {
		if len(r.Targets) > 1 {
			sort.Slice(r.Targets, func(i, j int) bool {
				if r.Targets[i].PriorityOrder != r.Targets[j].PriorityOrder {
					return r.Targets[i].PriorityOrder < r.Targets[j].PriorityOrder
				}
				return r.Targets[i].DeploymentID < r.Targets[j].DeploymentID
			})
		}
	}
}
