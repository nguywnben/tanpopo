// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package engine

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
)

func policyRulesViewWithRegions(regions []string) snapshot.PolicyRulesView {
	return snapshot.PolicyRulesView{HasAllowedDataRegions: true, AllowedDataRegions: regions}
}

func testCtx() *EvalContext {
	return &EvalContext{
		Principal: PrincipalAttrs{
			ID: "prn_1", Kind: "HUMAN_OIDC", Role: "DEVELOPER",
			Groups: []string{"bu-eu-fraud", "eng"}, MFAVerified: true,
			Claims: map[string]string{"dept": "fraud"},
		},
		Auth: AuthAttrs{
			CredentialID: "vk_1", CredentialKind: "VIRTUAL_KEY",
			ClientIP: netip.MustParseAddr("10.1.2.3"),
		},
		Request: RequestAttrs{
			Plane: "OPENAI", Modality: "chat", LogicalModel: "gpt-x",
			EstimatedInputTokens: 40000, DataClassification: "confidential",
			Tags: map[string]string{"tier": "batch_backfill"},
		},
		Target: TargetAttrs{
			ConnectionID: "conn_1", Provider: "prov-eu", AdapterID: "ad_1",
			Region: "US", ZDRVerified: true, TrustTier: "VERIFIED",
		},
		Time: TimeAttrs{UtcHour: 9, UtcDayOfWeek: 2, EpochMs: 1700000000000},
	}
}

func mustCompile(t *testing.T, src string) *Program {
	t.Helper()
	p, err := CompileExpr(src)
	if err != nil {
		t.Fatalf("CompileExpr(%q): %v", src, err)
	}
	return p
}

func TestExprEvaluationMatrix(t *testing.T) {
	ctx := testCtx()
	cases := []struct {
		src  string
		want bool
	}{
		{`principal.mfa_verified`, true},
		{`!principal.mfa_verified`, false},
		{`principal.role == "DEVELOPER"`, true},
		{`principal.role == "OPERATOR"`, false},
		{`'eng' in principal.groups`, true},
		{`'ops' in principal.groups`, false},
		{`request.estimated_input_tokens > 32000`, true},
		{`request.estimated_input_tokens <= 32000`, false},
		{`request.tags["tier"] == "batch_backfill"`, true},
		{`request.tags["missing"] == "x"`, false},
		{`has(request.tags["tier"])`, true},
		{`has(request.tags["nope"])`, false},
		{`principal.claims["dept"] == "fraud"`, true},
		{`cidrMatch(auth.client_ip, "10.0.0.0/8")`, true},
		{`cidrMatch(auth.client_ip, "192.168.0.0/16")`, false},
		{`principal.groups.exists(g, g.startsWith("bu-"))`, true},
		{`principal.groups.exists(g, g == "ops")`, false},
		{`principal.groups.all(g, g != "")`, true},
		{`target.region == "EU" || target.region == "US"`, true},
		{`target.region != "EU"`, true},
		{`request.logical_model in ["gpt-x", "gpt-y"]`, true},
		{`request.data_classification == "confidential" && principal.mfa_verified`, true},
		{`time.utc_hour >= 9 && time.utc_hour < 17`, true},
		{`!("eu-only" in principal.groups)`, true},
		{`target.zdr_verified == true`, true},
		{`request.estimated_input_tokens > -1`, true},
	}
	for _, c := range cases {
		p := mustCompile(t, c.src)
		if got := p.Eval(ctx); got != c.want {
			t.Errorf("Eval(%q) = %v, want %v", c.src, got, c.want)
		}
	}
}

func TestExprCompileErrors(t *testing.T) {
	cases := []struct {
		src     string
		wantSub string
	}{
		{`request.nonexistent_field == "x"`, "unknown field"},
		{`principal.role = "x"`, "=="},
		{`request.estimated_input_tokens == "big"`, "type mismatch"},
		{`principal.mfa_verified == 1`, "type mismatch"},
		{`principal.groups == "x"`, "type mismatch"},
		{`request.plane`, "boolean"},
		{`unknown.thing == true`, "unknown field"},
		{`request.plane == "x" extra`, "trailing"},
		{`principal.groups.matches("x")`, "unknown field"},
		{`cidrMatch(auth.client_ip, "not-a-cidr")`, "invalid CIDR"},
		{`cidrMatch(request.plane, "10.0.0.0/8")`, "IP field"},
		{`has(request.plane)`, "map index"},
		{`principal.role startsWith "DEV"`, "trailing"},
		{``, "empty"},
		{`principal.claims["dept" == "x"`, "']'"},
		{`request.estimated_input_tokens > 99999999999999999999999`, "overflows"},
	}
	for _, c := range cases {
		_, err := CompileExpr(c.src)
		if err == nil {
			t.Errorf("CompileExpr(%q) succeeded, want error containing %q", c.src, c.wantSub)
			continue
		}
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Errorf("CompileExpr(%q) error %T not *ParseError", c.src, err)
			continue
		}
		if !strings.Contains(pe.Msg, c.wantSub) && !strings.Contains(err.Error(), c.wantSub) {
			t.Errorf("CompileExpr(%q) = %q, want substring %q", c.src, err.Error(), c.wantSub)
		}
		if pe.Line < 1 || pe.Column < 1 {
			t.Errorf("CompileExpr(%q) line/col = %d/%d, want >=1", c.src, pe.Line, pe.Column)
		}
	}
}

func TestExprUnknownFieldLineColumn(t *testing.T) {
	// AC-063-03: request.nonexistent_field -> 422-class error with line/column.
	_, err := CompileExpr("principal.mfa_verified &&\n  request.nonexistent_field == \"x\"")
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("want *ParseError, got %v", err)
	}
	if pe.Line != 2 {
		t.Errorf("line = %d, want 2 (err=%v)", pe.Line, err)
	}
	if pe.Column < 1 {
		t.Errorf("column = %d, want >= 1", pe.Column)
	}
}

func TestExprBounds(t *testing.T) {
	// Source length bound.
	long := `principal.mfa_verified && ` + strings.Repeat(`principal.mfa_verified && `, 90) + `true`
	if _, err := CompileExpr(long); err == nil {
		t.Error("oversized source compiled, want error")
	}
	// Depth bound via nested parens.
	deep := strings.Repeat("(", 20) + "true" + strings.Repeat(")", 20)
	if _, err := CompileExpr(deep); err == nil {
		t.Error("deep nesting compiled, want error")
	}
	// Node bound.
	many := `principal.mfa_verified` + strings.Repeat(` && principal.mfa_verified`, 70)
	if _, err := CompileExpr(many); err == nil {
		t.Error("node-overflow expression compiled, want error")
	}
	// List bound.
	big := `request.plane in [` + strings.Repeat(`"x",`, 65) + `"x"]`
	if _, err := CompileExpr(big); err == nil {
		t.Error("oversized list compiled, want error")
	}
}

func TestExprIntrospection(t *testing.T) {
	p := mustCompile(t, `target.region == "EU" && principal.claims["dept"] == "fraud" && request.estimated_input_tokens > 32000`)
	fields := p.ReferencedFields()
	want := map[string]bool{"target.region": true, "principal.claims": true, "request.estimated_input_tokens": true}
	for _, f := range fields {
		if !want[f] {
			t.Errorf("unexpected referenced field %q", f)
		}
	}
	if len(fields) != 3 {
		t.Errorf("referenced fields = %v, want 3", fields)
	}
	if !p.HasNonPersistedFields() {
		t.Error("program referencing principal.claims must report non-persisted fields")
	}
	c := p.ExtractTargetConstraints()
	if len(c.Regions) != 1 || c.Regions[0] != "EU" {
		t.Errorf("constraints regions = %v, want [EU]", c.Regions)
	}
	p2 := mustCompile(t, `target.region == "EU"`)
	if p2.HasNonPersistedFields() {
		t.Error("region-only program must not report non-persisted fields")
	}
	if p2.FieldDependencyBitmask() == 0 {
		t.Error("bitmask must be non-zero")
	}
	// Normalized form is deterministic for relaxation detection.
	q := mustCompile(t, `target.region=="EU"`)
	r := mustCompile(t, `target.region == "EU"`)
	if q.Normalized != r.Normalized {
		t.Errorf("normalized mismatch: %q vs %q", q.Normalized, r.Normalized)
	}
}

func TestABACChainForbidOverridesPermit(t *testing.T) {
	// AC-063-01: Org FORBID destructive UNLESS mfa_verified overrides child
	// Project PERMIT. Encoded: ancestor FORBID (destructive && !mfa),
	// descendant PERMIT (destructive). Without MFA the FORBID must win.
	ancestor := ABACLayer{ScopeType: "ORG", ScopeID: "org_1", Rules: []ABACRule{
		{Effect: ABACEffectForbid, When: `request.modality == "destructive" && !principal.mfa_verified`},
	}}
	child := ABACLayer{ScopeType: "PROJECT", ScopeID: "proj_1", Rules: []ABACRule{
		{Effect: ABACEffectPermit, When: `request.modality == "destructive"`},
	}}
	ancC, err := CompileABACLayer(ancestor)
	if err != nil {
		t.Fatal(err)
	}
	childC, err := CompileABACLayer(child)
	if err != nil {
		t.Fatal(err)
	}
	ctx := testCtx()
	ctx.Request.Modality = "destructive"
	ctx.Principal.MFAVerified = false
	d := EvaluateABAC([]*CompiledABACLayer{ancC, childC}, ctx)
	if d.Allowed || d.Code != ErrCodePolicyDenied {
		t.Fatalf("decision = %+v, want FORBID deny policy_denied", d)
	}
	ctx.Principal.MFAVerified = true
	d = EvaluateABAC([]*CompiledABACLayer{ancC, childC}, ctx)
	if !d.Allowed {
		t.Fatalf("decision = %+v, want allowed with MFA", d)
	}
	// Child PERMIT identical to ancestor FORBID -> relaxation forbidden.
	child2 := ABACLayer{ScopeType: "PROJECT", ScopeID: "proj_1", Rules: []ABACRule{
		{Effect: ABACEffectPermit, When: `request.modality=="destructive" && !principal.mfa_verified`},
	}}
	if err := ValidateABACChildWithinAncestors([]ABACLayer{ancestor}, child2); !errors.Is(err, ErrPolicyRelaxationForbidden) {
		t.Fatalf("identical permit-under-forbid err = %v, want ErrPolicyRelaxationForbidden", err)
	}
	// Non-identical child PERMIT is admitted (runtime FORBID still wins).
	if err := ValidateABACChildWithinAncestors([]ABACLayer{ancestor}, child); err != nil {
		t.Fatalf("narrow child err = %v, want nil", err)
	}
}

// TestCTVABAC01 encodes CTV-ABAC-01 exactly: parent_allowed_regions=["EU"],
// child_candidate_regions=["EU","US"], eval region "US" ->
// compile_accepted=false, widened_regions=["US"], runtime DENY,
// policy_relaxation_forbidden 422.
func TestCTVABAC01(t *testing.T) {
	ancestor := ScopedLayer{ScopeType: "ORG", ScopeID: "org_1", Rules: policyRulesViewWithRegions([]string{"EU"})}
	child := CandidatePolicy{
		ScopeType: "PROJECT", ScopeID: "proj_1", PolicyType: "DATA_RESIDENCY", FailureMode: "FAIL_CLOSED",
		Rules: policyRulesViewWithRegions([]string{"EU", "US"}),
	}
	err := ValidateChildPolicyWithinAncestors([]ScopedLayer{ancestor}, true, child)
	if !errors.Is(err, ErrPolicyRelaxationForbidden) {
		t.Fatalf("CTV-ABAC-01 compile err = %v, want ErrPolicyRelaxationForbidden (policy_relaxation_forbidden 422)", err)
	}
	// Runtime: ancestor FORBID region != 'EU' overrides child PERMIT 'US'.
	ancLayer := ABACLayer{ScopeType: "ORG", ScopeID: "org_1", Rules: []ABACRule{
		{Effect: ABACEffectForbid, When: `target.region != "EU"`},
	}}
	childLayer := ABACLayer{ScopeType: "PROJECT", ScopeID: "proj_1", Rules: []ABACRule{
		{Effect: ABACEffectPermit, When: `target.region == "US"`},
	}}
	ancC, _ := CompileABACLayer(ancLayer)
	childC, _ := CompileABACLayer(childLayer)
	ctx := testCtx() // Region US
	d := EvaluateABAC([]*CompiledABACLayer{ancC, childC}, ctx)
	if d.Allowed || d.Code != ErrCodePolicyDenied {
		t.Fatalf("CTV-ABAC-01 runtime decision = %+v, want DENY policy_denied", d)
	}
}

func BenchmarkExprEval(b *testing.B) {
	p, err := CompileExpr(`principal.mfa_verified && target.region == "EU" && request.estimated_input_tokens > 32000 && "eng" in principal.groups`)
	if err != nil {
		b.Fatal(err)
	}
	ctx := testCtx()
	ctx.Target.Region = "EU"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !p.Eval(ctx) {
			b.Fatal("expected true")
		}
	}
}

// TestABACQuantifierOversizeFailClosed pins the review remediation: a
// quantifier over an oversize set is an evaluation error (deny), never a
// plain false that a FORBID all(...) rule would fail open on.
func TestABACQuantifierOversizeFailClosed(t *testing.T) {
	groups := make([]string, ExprMaxQuantifierElem+1)
	for i := range groups {
		groups[i] = "g"
	}
	ctx := &EvalContext{Principal: PrincipalAttrs{ID: "u1", Groups: groups}}
	forbidLayer, err := CompileABACLayer(ABACLayer{ScopeType: "ORG", ScopeID: "o1", Rules: []ABACRule{
		{Effect: ABACEffectForbid, When: `principal.groups.all(g, g == "g")`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if dec := EvaluateABAC([]*CompiledABACLayer{forbidLayer}, ctx); dec.Allowed {
		t.Fatal("oversize FORBID all(...) allowed, want fail-closed deny")
	}
	prog, err := CompileExpr(`principal.groups.exists(g, g == "g")`)
	if err != nil {
		t.Fatal(err)
	}
	if _, bad := prog.EvalE(ctx); !bad {
		t.Fatal("oversize exists EvalE bad=false, want true")
	}
	// Within bounds the same rules evaluate normally.
	small := &EvalContext{Principal: PrincipalAttrs{ID: "u1", Groups: []string{"g"}}}
	if dec := EvaluateABAC([]*CompiledABACLayer{forbidLayer}, small); dec.Allowed || dec.Reason != "forbid_rule_matched" {
		t.Fatalf("in-bounds FORBID all(...) match decision = %+v, want forbid_rule_matched deny", dec)
	}
}

// TestEvaluatorABACEnforcement proves the request-path wiring: a stored
// FORBID denies an otherwise-allowed request, and a loader failure is
// fail-closed (503).
func TestEvaluatorABACEnforcement(t *testing.T) {
	forbid, err := CompileABACLayer(ABACLayer{ScopeType: "ORG", ScopeID: "o1", Rules: []ABACRule{
		{Effect: ABACEffectForbid, When: `principal.id == "u-bad"`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ev := NewEvaluatorWithABAC(func(_ context.Context, _ string) ([]*CompiledABACLayer, error) {
		return []*CompiledABACLayer{forbid}, nil
	})
	dec := ev.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u-bad"})
	if dec.Allowed || dec.HTTPStatus != http.StatusForbidden {
		t.Fatalf("FORBID request decision = %+v, want 403 deny", dec)
	}
	dec = ev.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u-good"})
	if !dec.Allowed {
		t.Fatalf("non-matching request decision = %+v, want allow", dec)
	}
	broken := NewEvaluatorWithABAC(func(_ context.Context, _ string) ([]*CompiledABACLayer, error) {
		return nil, errors.New("store unavailable")
	})
	dec = broken.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u-good"})
	if dec.Allowed || dec.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("loader-error decision = %+v, want fail-closed 503", dec)
	}
}

// TestEvaluatorABACFieldGate pins CR Required 1: chains referencing
// fields the request path cannot populate fail closed loudly (503),
// target.* requires a resolved target, and populated fields (client IP)
// evaluate for real.
func TestEvaluatorABACFieldGate(t *testing.T) {
	mk := func(when string) *Evaluator {
		layer, err := CompileABACLayer(ABACLayer{ScopeType: "ORG", ScopeID: "o1", Rules: []ABACRule{
			{Effect: ABACEffectForbid, When: when},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return NewEvaluatorWithABAC(func(_ context.Context, _ string) ([]*CompiledABACLayer, error) {
			return []*CompiledABACLayer{layer}, nil
		})
	}
	// Unsupported field (principal.role is never populated at ingress).
	dec := mk(`principal.role == "OPERATOR"`).EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u1"})
	if dec.Allowed || dec.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("unsupported-field decision = %+v, want 503 fail-closed", dec)
	}
	// target.region without a resolved target: loud 503, not zero-value deny/allow.
	ev := mk(`target.region != "EU"`)
	dec = ev.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u1"})
	if dec.Allowed || dec.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("target-without-resolution decision = %+v, want 503", dec)
	}
	// With target resolution the same rule evaluates against the real region.
	dec = ev.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u1", HasTarget: true, DataRegion: "EU"})
	if !dec.Allowed {
		t.Fatalf("EU target decision = %+v, want allow", dec)
	}
	dec = ev.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u1", HasTarget: true, DataRegion: "US"})
	if dec.Allowed || dec.HTTPStatus != http.StatusForbidden {
		t.Fatalf("US target decision = %+v, want 403 FORBID", dec)
	}
	// Client IP is populated end-to-end (cidrMatch over auth.client_ip).
	evIP := mk(`cidrMatch(auth.client_ip, "10.0.0.0/8")`)
	dec = evIP.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u1", ClientIP: "10.1.2.3"})
	if dec.Allowed || dec.HTTPStatus != http.StatusForbidden {
		t.Fatalf("client-ip FORBID decision = %+v, want 403", dec)
	}
	dec = evIP.EvaluateEffectiveWithABAC(EffectivePolicy{}, EvalRequest{OrgID: "o1", PrincipalID: "u1", ClientIP: "192.168.1.1"})
	if !dec.Allowed {
		t.Fatalf("non-matching client-ip decision = %+v, want allow", dec)
	}
}
