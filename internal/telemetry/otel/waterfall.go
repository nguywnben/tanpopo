// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package otel

import "strings"

// Canonical 12-stage request waterfall (FEAT-047, DOM-08 §2.1). Stage
// durations persist inside request_traces_meta.waterfall_stages_json as
// duration_us values; upstream_ttft originates from the ttft_ms trace
// column and is stored converted to microseconds.
const (
	StageAuth           = "auth"
	StageIdempotency    = "idempotency"
	StageDLPIn          = "dlp_in"
	StageCacheLookup    = "cache_lookup"
	StageRouteResolve   = "route_resolve"
	StageBudgetHold     = "budget_hold"
	StageBrokerDial     = "broker_dial"
	StageUpstreamTTFT   = "upstream_ttft"
	StageUpstreamStream = "upstream_stream"
	StageDLPOut         = "dlp_out"
	StageEvalScore      = "eval_score"
	StageSettleEnqueue  = "settle_enqueue"
)

// StageSkipped marks a canonical stage that was not entered (or not
// instrumented) for a request. Skipped stages render as zero-duration rows
// so the waterfall always carries the full canonical stage set.
const StageSkipped = "skipped"

// CanonicalStageNames returns the 12 canonical waterfall stage names in
// execution order.
func CanonicalStageNames() []string {
	return []string{
		StageAuth, StageIdempotency, StageDLPIn, StageCacheLookup,
		StageRouteResolve, StageBudgetHold, StageBrokerDial,
		StageUpstreamTTFT, StageUpstreamStream, StageDLPOut,
		StageEvalScore, StageSettleEnqueue,
	}
}

// stageAliases maps sanitized ingress stage names onto canonical slots.
// The ingress planes currently emit coarse spans (ExtensionHook, Egress);
// Egress is the upstream call, so it lands in upstream_stream.
var stageAliases = map[string]string{
	"egress": StageUpstreamStream,
}

var canonicalStageSet = func() map[string]bool {
	set := make(map[string]bool, 12)
	for _, name := range CanonicalStageNames() {
		set[name] = true
	}
	return set
}()

// CanonicalWaterfallStage maps a raw stage name to its canonical waterfall
// stage, accepting the spec duration-column spellings (auth_us,
// upstream_ttft_ms) and the recorded ingress alias (Egress). The second
// return value is false for non-canonical (extra) stages.
func CanonicalWaterfallStage(raw string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(raw))
	name = strings.TrimSuffix(name, "_us")
	name = strings.TrimSuffix(name, "_ms")
	if canonicalStageSet[name] {
		return name, true
	}
	if alias, ok := stageAliases[name]; ok {
		return alias, true
	}
	return "", false
}

// NormalizeWaterfallStages folds recorded stages into the canonical
// 12-stage waterfall: canonical stages appear exactly once in execution
// order (repeated spans sum durations, keep the earliest offset, and an
// error status wins), stages never recorded render zero-duration with
// status "skipped", and non-canonical extra stages are preserved after
// the canonical block in their original order. When ttftMs is set and no
// upstream_ttft stage was recorded, the TTFT column synthesizes that
// slot. Input stages must already be sanitized; durations/offsets are
// clamped non-negative here as a fail-safe.
func NormalizeWaterfallStages(stages []WaterfallStage, ttftMs *int64) []WaterfallStage {
	names := CanonicalStageNames()
	slots := make([]WaterfallStage, len(names))
	seen := make([]bool, len(names))
	for i, name := range names {
		slots[i] = WaterfallStage{Stage: name, Status: StageSkipped}
	}
	index := make(map[string]int, len(names))
	for i, name := range names {
		index[name] = i
	}
	var extras []WaterfallStage
	for _, st := range stages {
		canonical, ok := CanonicalWaterfallStage(st.Stage)
		if !ok {
			extras = append(extras, st)
			continue
		}
		slot := &slots[index[canonical]]
		dur := st.DurationUs
		if dur < 0 {
			dur = 0
		}
		off := st.OffsetUs
		if off < 0 {
			off = 0
		}
		if !seen[index[canonical]] {
			slot.OffsetUs = off
		}
		slot.DurationUs += dur
		switch {
		case strings.EqualFold(strings.TrimSpace(st.Status), "error"):
			slot.Status = "error"
		case slot.Status == StageSkipped && strings.TrimSpace(st.Status) != "":
			slot.Status = strings.TrimSpace(st.Status)
		}
		if slot.Detail == "" && strings.TrimSpace(st.Detail) != "" {
			slot.Detail = st.Detail
		}
		seen[index[canonical]] = true
	}
	if ttftMs != nil && *ttftMs >= 0 && !seen[index[StageUpstreamTTFT]] {
		slot := &slots[index[StageUpstreamTTFT]]
		slot.DurationUs = *ttftMs * 1000
		slot.OffsetUs = slots[index[StageUpstreamStream]].OffsetUs
		slot.Status = "ok"
		seen[index[StageUpstreamTTFT]] = true
	}
	out := make([]WaterfallStage, 0, len(slots)+len(extras))
	out = append(out, slots...)
	out = append(out, extras...)
	return out
}
