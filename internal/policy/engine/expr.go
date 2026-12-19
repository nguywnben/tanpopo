// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// tanpopo.expr.v1 — compiled, typed, monotonic policy-as-code predicate
// compiler/evaluator (ADR-CAND-09 Option E, FEAT-063). Restricted
// CEL-compatible subset over a statically known attribute dictionary:
// Turing-incomplete by construction (no loops, no regex, no I/O, no
// arithmetic), bounded at compile time (2048 source bytes, depth 16,
// 128 nodes, 64 list elements), and evaluated with zero reflection over
// a typed EvalContext.
package engine

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

// Compile-time safety bounds (ADR-CAND-09 §4.2.2).
const (
	ExprMaxSourceBytes    = 2048
	ExprMaxDepth          = 16
	ExprMaxNodes          = 128
	ExprMaxListElements   = 64
	ExprMaxQuantifierElem = 64
	ExprDialect           = "tanpopo.expr.v1"
)

// Canonical ABAC error codes (FEAT-063).
const (
	ErrCodeInvalidPolicyExpression = "invalid_policy_expression"
	ErrCodePolicyDenied            = "policy_denied"
	ErrCodePermissionDeniedABAC    = "permission_denied_rbac_or_abac"
)

// ParseError is a compile-time expression error with 1-based line/column.
type ParseError struct {
	Offset int
	Line   int
	Column int
	Msg    string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("%s at line %d column %d (offset %d)", e.Msg, e.Line, e.Column, e.Offset)
}

type exprKind int

const (
	kindString exprKind = iota
	kindInt
	kindBool
	kindStringSet
	kindStringMap
	kindIP
)

func (k exprKind) String() string {
	switch k {
	case kindString:
		return "string"
	case kindInt:
		return "int64"
	case kindBool:
		return "bool"
	case kindStringSet:
		return "string-set"
	case kindStringMap:
		return "string-map"
	case kindIP:
		return "ip"
	}
	return "unknown"
}

// xval is the typed evaluation value (no interface boxing on the hot path).
type xval struct {
	k    exprKind
	s    string
	i    int64
	b    bool
	set  []string
	ip   netip.Addr
	m    map[string]string
	mkey string
	mhas bool
}

// EvalContext carries the statically typed attribute namespaces.
type EvalContext struct {
	Principal PrincipalAttrs
	Auth      AuthAttrs
	Request   RequestAttrs
	Target    TargetAttrs
	Agent     AgentAttrs
	Time      TimeAttrs

	// poisoned is set when evaluation hits a fail-closed bound (e.g.
	// quantifier oversize). A poisoned evaluation is an error outcome,
	// never a plain false (which would be fail-open for FORBID all(...)).
	poisoned bool
}

type PrincipalAttrs struct {
	ID          string
	Kind        string
	Role        string
	Groups      []string
	MFAVerified bool
	Claims      map[string]string
}

type AuthAttrs struct {
	CredentialID   string
	CredentialKind string
	ClientIP       netip.Addr
	MTLSVerified   bool
	SPIFFEID       string
}

type RequestAttrs struct {
	Plane                string
	Modality             string
	LogicalModel         string
	EstimatedInputTokens int64
	MaxOutputTokens      int64
	Stream               bool
	HasTools             bool
	Stateful             bool
	DataResidency        string
	DataClassification   string
	Tags                 map[string]string
}

type TargetAttrs struct {
	ConnectionID  string
	Provider      string
	AdapterID     string
	Region        string
	ZDRVerified   bool
	BAACovered    bool
	TrustTier     string
	AssuranceTier string
}

type AgentAttrs struct {
	MCPServerID    string
	MCPToolName    string
	MCPToolRisk    string
	A2AAgentID     string
	CausalHopDepth int64
}

type TimeAttrs struct {
	UtcHour      int64
	UtcDayOfWeek int64
	EpochMs      int64
}

// fieldDef indexes one dictionary field. idx selects the eval switch arm.
type fieldDef struct {
	path string
	kind exprKind
	bit  uint64
	idx  int
	// NonPersisted marks fields absent from metadata-only traces (BRULE-052).
	nonPersisted bool
}

var exprFields []fieldDef
var exprFieldByPath map[string]int

func init() {
	add := func(path string, kind exprKind, nonPersisted bool) {
		exprFields = append(exprFields, fieldDef{path: path, kind: kind, bit: 1 << uint(len(exprFields)), idx: len(exprFields), nonPersisted: nonPersisted})
	}
	add("principal.id", kindString, false)
	add("principal.kind", kindString, false)
	add("principal.role", kindString, false)
	add("principal.groups", kindStringSet, true)
	add("principal.mfa_verified", kindBool, false)
	add("principal.claims", kindStringMap, true)
	add("auth.credential_id", kindString, false)
	add("auth.credential_kind", kindString, false)
	add("auth.client_ip", kindIP, true)
	add("auth.mtls_verified", kindBool, false)
	add("auth.spiffe_id", kindString, true)
	add("request.plane", kindString, false)
	add("request.modality", kindString, false)
	add("request.logical_model", kindString, false)
	add("request.estimated_input_tokens", kindInt, false)
	add("request.max_output_tokens", kindInt, false)
	add("request.stream", kindBool, false)
	add("request.has_tools", kindBool, false)
	add("request.stateful", kindBool, false)
	add("request.data_residency", kindString, false)
	add("request.data_classification", kindString, false)
	add("request.tags", kindStringMap, true)
	add("target.connection_id", kindString, false)
	add("target.provider", kindString, false)
	add("target.adapter_id", kindString, false)
	add("target.region", kindString, false)
	add("target.zdr_verified", kindBool, false)
	add("target.baa_covered", kindBool, false)
	add("target.trust_tier", kindString, false)
	add("target.assurance_tier", kindString, false)
	add("agent.mcp_server_id", kindString, true)
	add("agent.mcp_tool_name", kindString, true)
	add("agent.mcp_tool_risk", kindString, true)
	add("agent.a2a_agent_id", kindString, true)
	add("agent.causal_hop_depth", kindInt, true)
	add("time.utc_hour", kindInt, false)
	add("time.utc_day_of_week", kindInt, false)
	add("time.epoch_ms", kindInt, false)
	exprFieldByPath = make(map[string]int, len(exprFields))
	for i := range exprFields {
		exprFieldByPath[exprFields[i].path] = i
	}
}

// NonPersistedTraceFieldsMask covers fields unavailable to metadata-only
// What-If replay (claims/tags, live client identity, ephemeral agent hops).
var NonPersistedTraceFieldsMask uint64

func init() {
	for _, f := range exprFields {
		if f.nonPersisted {
			NonPersistedTraceFieldsMask |= f.bit
		}
	}
}

// --- Lexer -----------------------------------------------------------------

type tokKind int

const (
	tEOF tokKind = iota
	tIdent
	tString
	tInt
	tOp // && || ! == != < <= > >=
	tLParen
	tRParen
	tLBracket
	tRBracket
	tComma
	tDot
	tMinus
)

type token struct {
	kind   tokKind
	text   string // ident text / raw operator / string contents / int text
	offset int
}

type lexer struct {
	src  string
	pos  int
	err  *ParseError
	toks []token
}

func (l *lexer) errAt(off int, msg string) {
	line, col := 1, 1
	for i := 0; i < off && i < len(l.src); i++ {
		if l.src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	l.err = &ParseError{Offset: off, Line: line, Column: col, Msg: msg}
}

func lexExpr(src string) ([]token, *ParseError) {
	l := &lexer{src: src}
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			l.pos++
		case isIdentStart(c):
			start := l.pos
			for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
				l.pos++
			}
			l.toks = append(l.toks, token{tIdent, l.src[start:l.pos], start})
		case c >= '0' && c <= '9':
			start := l.pos
			for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.pos++
			}
			l.toks = append(l.toks, token{tInt, l.src[start:l.pos], start})
		case c == '\'' || c == '"':
			start := l.pos
			quote := c
			l.pos++
			var sb strings.Builder
			closed := false
			for l.pos < len(l.src) {
				ch := l.src[l.pos]
				if ch == '\\' && l.pos+1 < len(l.src) {
					next := l.src[l.pos+1]
					switch next {
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					default:
						sb.WriteByte(next)
					}
					l.pos += 2
					continue
				}
				if ch == quote {
					closed = true
					l.pos++
					break
				}
				if ch == '\n' {
					break
				}
				sb.WriteByte(ch)
				l.pos++
			}
			if !closed {
				l.errAt(start, "unterminated string literal")
				return nil, l.err
			}
			l.toks = append(l.toks, token{tString, sb.String(), start})
		case c == '(':
			l.toks = append(l.toks, token{tLParen, "(", l.pos})
			l.pos++
		case c == ')':
			l.toks = append(l.toks, token{tRParen, ")", l.pos})
			l.pos++
		case c == '[':
			l.toks = append(l.toks, token{tLBracket, "[", l.pos})
			l.pos++
		case c == ']':
			l.toks = append(l.toks, token{tRBracket, "]", l.pos})
			l.pos++
		case c == ',':
			l.toks = append(l.toks, token{tComma, ",", l.pos})
			l.pos++
		case c == '.':
			l.toks = append(l.toks, token{tDot, ".", l.pos})
			l.pos++
		case c == '-':
			l.toks = append(l.toks, token{tMinus, "-", l.pos})
			l.pos++
		case c == '&' || c == '|':
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == c {
				l.toks = append(l.toks, token{tOp, l.src[l.pos : l.pos+2], l.pos})
				l.pos += 2
			} else {
				l.errAt(l.pos, "single '"+string(c)+"' is not a valid operator (use '"+string([]byte{c, c})+"')")
				return nil, l.err
			}
		case c == '!':
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
				l.toks = append(l.toks, token{tOp, "!=", l.pos})
				l.pos += 2
			} else {
				l.toks = append(l.toks, token{tOp, "!", l.pos})
				l.pos++
			}
		case c == '=':
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
				l.toks = append(l.toks, token{tOp, "==", l.pos})
				l.pos += 2
			} else {
				l.errAt(l.pos, "single '=' is not a valid operator (use '==')")
				return nil, l.err
			}
		case c == '<' || c == '>':
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
				l.toks = append(l.toks, token{tOp, l.src[l.pos : l.pos+2], l.pos})
				l.pos += 2
			} else {
				l.toks = append(l.toks, token{tOp, string(c), l.pos})
				l.pos++
			}
		default:
			l.errAt(l.pos, fmt.Sprintf("unexpected character %q", rune(c)))
			return nil, l.err
		}
	}
	l.toks = append(l.toks, token{tEOF, "", len(l.src)})
	return l.toks, nil
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// normalizedExpr renders the token stream deterministically for identical-
// expression relaxation detection.
func normalizedExpr(toks []token) string {
	parts := make([]string, 0, len(toks))
	for _, t := range toks {
		if t.kind == tEOF {
			continue
		}
		if t.kind == tString {
			parts = append(parts, fmt.Sprintf("%q", t.text))
		} else {
			parts = append(parts, t.text)
		}
	}
	return strings.Join(parts, " ")
}

// --- AST -------------------------------------------------------------------

type node interface {
	eval(ctx *EvalContext, quant *quantFrame) xval
	kind() exprKind
}

type quantFrame struct {
	name string
	val  string
}

type litNode struct {
	v  xval
	sv string
	iv int64
	bv bool
}

func (n *litNode) kind() exprKind                          { return n.v.k }
func (n *litNode) eval(_ *EvalContext, _ *quantFrame) xval { return n.v }

type fieldNode struct {
	defIdx int
}

func (n *fieldNode) kind() exprKind { return exprFields[n.defIdx].kind }
func (n *fieldNode) eval(ctx *EvalContext, _ *quantFrame) xval {
	return evalField(ctx, n.defIdx)
}

type indexNode struct {
	defIdx int
	key    string
}

func (n *indexNode) kind() exprKind { return kindString }
func (n *indexNode) eval(ctx *EvalContext, _ *quantFrame) xval {
	fv := evalField(ctx, n.defIdx)
	v, ok := fv.m[n.key]
	return xval{k: kindString, s: v, mhas: ok}
}

type varNode struct{}

func (n *varNode) kind() exprKind { return kindString }
func (n *varNode) eval(_ *EvalContext, q *quantFrame) xval {
	return xval{k: kindString, s: q.val}
}

type listNode struct {
	elems []string
}

func (n *listNode) kind() exprKind { return kindStringSet }
func (n *listNode) eval(_ *EvalContext, _ *quantFrame) xval {
	return xval{k: kindStringSet, set: n.elems}
}

type andNode struct{ l, r node }
type orNode struct{ l, r node }
type notNode struct{ c node }

func (n *andNode) kind() exprKind { return kindBool }
func (n *andNode) eval(ctx *EvalContext, q *quantFrame) xval {
	if !n.l.eval(ctx, q).b {
		return xval{k: kindBool}
	}
	return xval{k: kindBool, b: n.r.eval(ctx, q).b}
}
func (n *orNode) kind() exprKind { return kindBool }
func (n *orNode) eval(ctx *EvalContext, q *quantFrame) xval {
	if n.l.eval(ctx, q).b {
		return xval{k: kindBool, b: true}
	}
	return xval{k: kindBool, b: n.r.eval(ctx, q).b}
}
func (n *notNode) kind() exprKind { return kindBool }
func (n *notNode) eval(ctx *EvalContext, q *quantFrame) xval {
	return xval{k: kindBool, b: !n.c.eval(ctx, q).b}
}

type cmpNode struct {
	op   string
	l, r node
}

func (n *cmpNode) kind() exprKind { return kindBool }
func (n *cmpNode) eval(ctx *EvalContext, q *quantFrame) xval {
	if n.op == "in" {
		lv := n.l.eval(ctx, q)
		rv := n.r.eval(ctx, q)
		found := false
		for _, s := range rv.set {
			if s == lv.s {
				found = true
				break
			}
		}
		return xval{k: kindBool, b: found}
	}
	lv := n.l.eval(ctx, q)
	rv := n.r.eval(ctx, q)
	var res bool
	switch lv.k {
	case kindInt:
		res = cmpInt(n.op, lv.i, rv.i)
	case kindBool:
		res = cmpBool(n.op, lv.b, rv.b)
	case kindIP:
		res = (n.op == "==" && lv.ip == rv.ip) || (n.op == "!=" && lv.ip != rv.ip)
	default:
		res = cmpString(n.op, lv.s, rv.s)
	}
	return xval{k: kindBool, b: res}
}

func cmpInt(op string, a, b int64) bool {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return false
}
func cmpBool(op string, a, b bool) bool {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	}
	return false
}
func cmpString(op string, a, b string) bool {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return false
}

type methodNode struct {
	method string // startsWith | endsWith
	recv   node
	arg    node
}

func (n *methodNode) kind() exprKind { return kindBool }
func (n *methodNode) eval(ctx *EvalContext, q *quantFrame) xval {
	recv := n.recv.eval(ctx, q).s
	arg := n.arg.eval(ctx, q).s
	if n.method == "startsWith" {
		return xval{k: kindBool, b: strings.HasPrefix(recv, arg)}
	}
	return xval{k: kindBool, b: strings.HasSuffix(recv, arg)}
}

type cidrNode struct {
	ipBody node
	prefix netip.Prefix
}

func (n *cidrNode) kind() exprKind { return kindBool }
func (n *cidrNode) eval(ctx *EvalContext, q *quantFrame) xval {
	ip := n.ipBody.eval(ctx, q).ip
	return xval{k: kindBool, b: ip.IsValid() && n.prefix.Masked().Contains(ip)}
}

type hasNode struct {
	index *indexNode
}

func (n *hasNode) kind() exprKind { return kindBool }
func (n *hasNode) eval(ctx *EvalContext, q *quantFrame) xval {
	return xval{k: kindBool, b: n.index.eval(ctx, q).mhas}
}

type quantNode struct {
	setField int
	varName  string
	pred     node
	all      bool
}

func (n *quantNode) kind() exprKind { return kindBool }
func (n *quantNode) eval(ctx *EvalContext, _ *quantFrame) xval {
	set := evalField(ctx, n.setField).set
	if len(set) > ExprMaxQuantifierElem {
		// Oversize is an evaluation ERROR, not false: false would be
		// fail-open for a FORBID all(...) rule. Poison the context so
		// callers (EvalE/EvaluateABAC) deny fail-closed either way.
		if ctx != nil {
			ctx.poisoned = true
		}
		return xval{k: kindBool}
	}
	fr := &quantFrame{name: n.varName}
	if n.all {
		for _, s := range set {
			fr.val = s
			if !n.pred.eval(ctx, fr).b {
				return xval{k: kindBool}
			}
		}
		return xval{k: kindBool, b: true}
	}
	for _, s := range set {
		fr.val = s
		if n.pred.eval(ctx, fr).b {
			return xval{k: kindBool, b: true}
		}
	}
	return xval{k: kindBool}
}

func evalField(ctx *EvalContext, idx int) xval {
	switch exprFields[idx].path {
	case "principal.id":
		return xval{k: kindString, s: ctx.Principal.ID}
	case "principal.kind":
		return xval{k: kindString, s: ctx.Principal.Kind}
	case "principal.role":
		return xval{k: kindString, s: ctx.Principal.Role}
	case "principal.groups":
		return xval{k: kindStringSet, set: ctx.Principal.Groups}
	case "principal.mfa_verified":
		return xval{k: kindBool, b: ctx.Principal.MFAVerified}
	case "principal.claims":
		return xval{k: kindStringMap, m: ctx.Principal.Claims}
	case "auth.credential_id":
		return xval{k: kindString, s: ctx.Auth.CredentialID}
	case "auth.credential_kind":
		return xval{k: kindString, s: ctx.Auth.CredentialKind}
	case "auth.client_ip":
		return xval{k: kindIP, ip: ctx.Auth.ClientIP}
	case "auth.mtls_verified":
		return xval{k: kindBool, b: ctx.Auth.MTLSVerified}
	case "auth.spiffe_id":
		return xval{k: kindString, s: ctx.Auth.SPIFFEID}
	case "request.plane":
		return xval{k: kindString, s: ctx.Request.Plane}
	case "request.modality":
		return xval{k: kindString, s: ctx.Request.Modality}
	case "request.logical_model":
		return xval{k: kindString, s: ctx.Request.LogicalModel}
	case "request.estimated_input_tokens":
		return xval{k: kindInt, i: ctx.Request.EstimatedInputTokens}
	case "request.max_output_tokens":
		return xval{k: kindInt, i: ctx.Request.MaxOutputTokens}
	case "request.stream":
		return xval{k: kindBool, b: ctx.Request.Stream}
	case "request.has_tools":
		return xval{k: kindBool, b: ctx.Request.HasTools}
	case "request.stateful":
		return xval{k: kindBool, b: ctx.Request.Stateful}
	case "request.data_residency":
		return xval{k: kindString, s: ctx.Request.DataResidency}
	case "request.data_classification":
		return xval{k: kindString, s: ctx.Request.DataClassification}
	case "request.tags":
		return xval{k: kindStringMap, m: ctx.Request.Tags}
	case "target.connection_id":
		return xval{k: kindString, s: ctx.Target.ConnectionID}
	case "target.provider":
		return xval{k: kindString, s: ctx.Target.Provider}
	case "target.adapter_id":
		return xval{k: kindString, s: ctx.Target.AdapterID}
	case "target.region":
		return xval{k: kindString, s: ctx.Target.Region}
	case "target.zdr_verified":
		return xval{k: kindBool, b: ctx.Target.ZDRVerified}
	case "target.baa_covered":
		return xval{k: kindBool, b: ctx.Target.BAACovered}
	case "target.trust_tier":
		return xval{k: kindString, s: ctx.Target.TrustTier}
	case "target.assurance_tier":
		return xval{k: kindString, s: ctx.Target.AssuranceTier}
	case "agent.mcp_server_id":
		return xval{k: kindString, s: ctx.Agent.MCPServerID}
	case "agent.mcp_tool_name":
		return xval{k: kindString, s: ctx.Agent.MCPToolName}
	case "agent.mcp_tool_risk":
		return xval{k: kindString, s: ctx.Agent.MCPToolRisk}
	case "agent.a2a_agent_id":
		return xval{k: kindString, s: ctx.Agent.A2AAgentID}
	case "agent.causal_hop_depth":
		return xval{k: kindInt, i: ctx.Agent.CausalHopDepth}
	case "time.utc_hour":
		return xval{k: kindInt, i: ctx.Time.UtcHour}
	case "time.utc_day_of_week":
		return xval{k: kindInt, i: ctx.Time.UtcDayOfWeek}
	case "time.epoch_ms":
		return xval{k: kindInt, i: ctx.Time.EpochMs}
	}
	return xval{k: kindString}
}

// --- Parser / compiler -----------------------------------------------------

type parser struct {
	src      string
	toks     []token
	pos      int
	nodes    int
	err      *ParseError
	quantVar string
}

func (p *parser) cur() token { return p.toks[p.pos] }
func (p *parser) next() token {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}
func (p *parser) fail(t token, msg string) {
	line, col := 1, 1
	for i := 0; i < t.offset && i < len(p.src); i++ {
		if p.src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	p.err = &ParseError{Offset: t.offset, Line: line, Column: col, Msg: msg}
}
func (p *parser) countNode(t token) bool {
	p.nodes++
	if p.nodes > ExprMaxNodes {
		p.fail(t, fmt.Sprintf("expression exceeds maximum %d AST nodes", ExprMaxNodes))
		return false
	}
	return true
}

func (p *parser) parseExpr(depth int) node {
	if depth > ExprMaxDepth {
		p.fail(p.cur(), fmt.Sprintf("expression exceeds maximum nesting depth %d", ExprMaxDepth))
		return nil
	}
	return p.parseOr(depth)
}

func (p *parser) parseOr(depth int) node {
	left := p.parseAnd(depth)
	for p.err == nil && p.cur().kind == tOp && p.cur().text == "||" {
		op := p.next()
		if !p.countNode(op) {
			return nil
		}
		right := p.parseAnd(depth + 1)
		if p.err != nil {
			return nil
		}
		if left.kind() != kindBool || right.kind() != kindBool {
			p.fail(op, "operator || requires boolean operands")
			return nil
		}
		left = &orNode{l: left, r: right}
	}
	return left
}

func (p *parser) parseAnd(depth int) node {
	left := p.parseUnary(depth)
	for p.err == nil && p.cur().kind == tOp && p.cur().text == "&&" {
		op := p.next()
		if !p.countNode(op) {
			return nil
		}
		right := p.parseUnary(depth + 1)
		if p.err != nil {
			return nil
		}
		if left.kind() != kindBool || right.kind() != kindBool {
			p.fail(op, "operator && requires boolean operands")
			return nil
		}
		left = &andNode{l: left, r: right}
	}
	return left
}

func (p *parser) parseUnary(depth int) node {
	if depth > ExprMaxDepth {
		p.fail(p.cur(), fmt.Sprintf("expression exceeds maximum nesting depth %d", ExprMaxDepth))
		return nil
	}
	if p.cur().kind == tOp && p.cur().text == "!" {
		op := p.next()
		if !p.countNode(op) {
			return nil
		}
		c := p.parseUnary(depth + 1)
		if p.err != nil {
			return nil
		}
		if c.kind() != kindBool {
			p.fail(op, "operator ! requires a boolean operand")
			return nil
		}
		return &notNode{c: c}
	}
	return p.parseComparison(depth)
}

func (p *parser) parseComparison(depth int) node {
	left := p.parseOperand(depth)
	if p.err != nil {
		return nil
	}
	t := p.cur()
	if t.kind == tIdent && t.text == "in" {
		p.next()
		if !p.countNode(t) {
			return nil
		}
		right := p.parseOperand(depth + 1)
		if p.err != nil {
			return nil
		}
		if left.kind() != kindString || (right.kind() != kindStringSet) {
			p.fail(t, "operator 'in' requires a string left operand and a string-set/list right operand")
			return nil
		}
		return &cmpNode{op: "in", l: left, r: right}
	}
	if t.kind == tOp && t.text != "&&" && t.text != "||" && t.text != "!" {
		p.next()
		if !p.countNode(t) {
			return nil
		}
		right := p.parseOperand(depth + 1)
		if p.err != nil {
			return nil
		}
		if err := checkCmpTypes(t, t.text, left.kind(), right.kind()); err != nil {
			p.fail(t, err.Error())
			return nil
		}
		return &cmpNode{op: t.text, l: left, r: right}
	}
	return left
}

func checkCmpTypes(t token, op string, lk, rk exprKind) error {
	if lk != rk {
		return fmt.Errorf("type mismatch for operator %s: %s vs %s", op, lk, rk)
	}
	switch lk {
	case kindBool, kindIP:
		if op != "==" && op != "!=" {
			return fmt.Errorf("operator %s is not permitted for %s operands", op, lk)
		}
	case kindStringSet, kindStringMap:
		return fmt.Errorf("operator %s is not permitted for collection operands", op)
	}
	return nil
}

func (p *parser) parseOperand(depth int) node {
	n := p.parsePrimary(depth)
	if p.err != nil || n == nil {
		return nil
	}
	// Postfix: .startsWith(x) / .endsWith(x) / .exists(v, pred) / .all(v, pred)
	for p.err == nil && p.cur().kind == tDot {
		dot := p.cur()
		p.next()
		if p.cur().kind != tIdent {
			p.fail(p.cur(), "expected method name after '.'")
			return nil
		}
		m := p.next()
		switch m.text {
		case "startsWith", "endsWith":
			if n.kind() != kindString {
				p.fail(m, "method "+m.text+" requires a string receiver")
				return nil
			}
			if p.cur().kind != tLParen {
				p.fail(p.cur(), "expected '(' after "+m.text)
				return nil
			}
			p.next()
			arg := p.parseExpr(depth + 1)
			if p.err != nil {
				return nil
			}
			if p.cur().kind != tRParen {
				p.fail(p.cur(), "expected ')' after "+m.text+" argument")
				return nil
			}
			p.next()
			if arg.kind() != kindString {
				p.fail(m, "method "+m.text+" requires a string argument")
				return nil
			}
			if !p.countNode(m) {
				return nil
			}
			n = &methodNode{method: m.text, recv: n, arg: arg}
		case "exists", "all":
			if p.quantVar != "" {
				p.fail(m, "nested quantifiers are not permitted in "+ExprDialect)
				return nil
			}
			fn, ok := n.(*fieldNode)
			if !ok || exprFields[fn.defIdx].kind != kindStringSet {
				p.fail(m, "quantifier "+m.text+" requires a string-set field receiver (e.g. principal.groups)")
				return nil
			}
			if p.cur().kind != tLParen {
				p.fail(p.cur(), "expected '(' after "+m.text)
				return nil
			}
			p.next()
			if p.cur().kind != tIdent {
				p.fail(p.cur(), "quantifier "+m.text+" requires a variable name")
				return nil
			}
			vTok := p.next()
			if p.cur().kind != tComma {
				p.fail(p.cur(), "expected ',' after quantifier variable")
				return nil
			}
			p.next()
			saved := p.quantVar
			p.quantVar = vTok.text
			pred := p.parseExpr(depth + 1)
			p.quantVar = saved
			if p.err != nil {
				return nil
			}
			if p.cur().kind != tRParen {
				p.fail(p.cur(), "expected ')' after quantifier predicate")
				return nil
			}
			p.next()
			if pred.kind() != kindBool {
				p.fail(m, "quantifier "+m.text+" predicate must be boolean")
				return nil
			}
			if !p.countNode(m) {
				return nil
			}
			n = &quantNode{setField: fn.defIdx, varName: vTok.text, pred: pred, all: m.text == "all"}
			_ = dot
		default:
			p.fail(m, "unsupported method "+m.text+" (permitted: startsWith, endsWith, exists, all)")
			return nil
		}
	}
	return n
}

func (p *parser) parsePrimary(depth int) node {
	t := p.cur()
	switch t.kind {
	case tLParen:
		p.next()
		inner := p.parseExpr(depth + 1)
		if p.err != nil {
			return nil
		}
		if p.cur().kind != tRParen {
			p.fail(p.cur(), "expected ')'")
			return nil
		}
		p.next()
		return inner
	case tMinus:
		p.next()
		if p.cur().kind != tInt {
			p.fail(p.cur(), "unary '-' is only permitted before an integer literal")
			return nil
		}
		it := p.next()
		if !p.countNode(it) {
			return nil
		}
		v, err := parseIntLiteral("-" + it.text)
		if err != nil {
			p.fail(it, err.Error())
			return nil
		}
		return &litNode{v: xval{k: kindInt, i: v}, iv: v}
	case tInt:
		p.next()
		if !p.countNode(t) {
			return nil
		}
		v, err := parseIntLiteral(t.text)
		if err != nil {
			p.fail(t, err.Error())
			return nil
		}
		return &litNode{v: xval{k: kindInt, i: v}, iv: v}
	case tString:
		p.next()
		if !p.countNode(t) {
			return nil
		}
		return &litNode{v: xval{k: kindString, s: t.text}, sv: t.text}
	case tLBracket:
		return p.parseList(depth)
	case tIdent:
		return p.parseIdentPrimary(depth)
	default:
		p.fail(t, "expected an operand (field, literal, '(' or '[')")
		return nil
	}
}

func parseIntLiteral(s string) (int64, error) {
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	var v int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid integer literal %q", s)
		}
		v = v*10 + int64(c-'0')
		if v > 1<<62 {
			return 0, fmt.Errorf("integer literal %q overflows int64 bounds", s)
		}
	}
	if neg {
		v = -v
	}
	return v, nil
}

func (p *parser) parseList(depth int) node {
	start := p.next() // [
	if !p.countNode(start) {
		return nil
	}
	elems := []string{}
	if p.cur().kind == tRBracket {
		p.next()
		return &listNode{elems: elems}
	}
	for {
		if p.cur().kind != tString {
			p.fail(p.cur(), "list literals may contain only string elements")
			return nil
		}
		elems = append(elems, p.next().text)
		if !p.countNode(start) {
			return nil
		}
		if len(elems) > ExprMaxListElements {
			p.fail(start, fmt.Sprintf("list literal exceeds maximum %d elements", ExprMaxListElements))
			return nil
		}
		if p.cur().kind == tComma {
			p.next()
			continue
		}
		break
	}
	if p.cur().kind != tRBracket {
		p.fail(p.cur(), "expected ']' to close list literal")
		return nil
	}
	p.next()
	return &listNode{elems: elems}
}

func (p *parser) parseIdentPrimary(depth int) node {
	t := p.cur()
	name := t.text
	// Quantifier variable.
	if p.quantVar != "" && name == p.quantVar {
		// Bare variable; postfix methods handled by parseOperand loop.
		if p.toks[p.pos+1].kind != tDot {
			p.next()
			if !p.countNode(t) {
				return nil
			}
			return &varNode{}
		}
		// e.g. g.startsWith(..): fall through with single-ident path below by
		// consuming ident and letting postfix loop attach the method. Convert:
		p.next()
		if !p.countNode(t) {
			return nil
		}
		return &varNode{}
	}
	switch name {
	case "true", "false":
		p.next()
		if !p.countNode(t) {
			return nil
		}
		b := name == "true"
		return &litNode{v: xval{k: kindBool, b: b}, bv: b}
	case "cidrMatch":
		return p.parseCIDRMatch(depth)
	case "has":
		return p.parseHas(depth)
	}
	// Field reference: ident ('.' ident)* with optional [string] index.
	parts := []string{p.next().text}
	for p.cur().kind == tDot {
		// Stop before postfix methods: exists/all/startsWith/endsWith are not fields.
		if p.pos+1 < len(p.toks) {
			nextIdent := p.toks[p.pos+1]
			if nextIdent.kind == tIdent && (nextIdent.text == "exists" || nextIdent.text == "all" || nextIdent.text == "startsWith" || nextIdent.text == "endsWith") {
				break
			}
		}
		p.next() // dot
		if p.cur().kind != tIdent {
			p.fail(p.cur(), "expected field name after '.'")
			return nil
		}
		parts = append(parts, p.next().text)
	}
	path := strings.Join(parts, ".")
	idx, ok := exprFieldByPath[path]
	if !ok {
		if len(parts) == 1 && p.quantVar == "" {
			p.fail(t, fmt.Sprintf("unknown identifier %q (expected a %s field, true/false, cidrMatch(...) or has(...))", name, ExprDialect))
			return nil
		}
		p.fail(t, fmt.Sprintf("unknown field %q in %s dictionary", path, ExprDialect))
		return nil
	}
	if !p.countNode(t) {
		return nil
	}
	def := exprFields[idx]
	if p.cur().kind == tLBracket {
		if def.kind != kindStringMap {
			p.fail(p.cur(), fmt.Sprintf("field %s is not a map and cannot be indexed", path))
			return nil
		}
		p.next()
		if p.cur().kind != tString {
			p.fail(p.cur(), "map index must be a string literal")
			return nil
		}
		key := p.next().text
		if p.cur().kind != tRBracket {
			p.fail(p.cur(), "expected ']' after map index")
			return nil
		}
		p.next()
		return &indexNode{defIdx: idx, key: key}
	}
	return &fieldNode{defIdx: idx}
}

func (p *parser) parseCIDRMatch(depth int) node {
	t := p.next() // cidrMatch
	if !p.countNode(t) {
		return nil
	}
	if p.cur().kind != tLParen {
		p.fail(p.cur(), "expected '(' after cidrMatch")
		return nil
	}
	p.next()
	ipNode := p.parseOperand(depth + 1)
	if p.err != nil {
		return nil
	}
	if ipNode.kind() != kindIP {
		p.fail(t, "cidrMatch first argument must be an IP field (auth.client_ip)")
		return nil
	}
	if p.cur().kind != tComma {
		p.fail(p.cur(), "expected ',' in cidrMatch arguments")
		return nil
	}
	p.next()
	if p.cur().kind != tString {
		p.fail(p.cur(), "cidrMatch second argument must be a CIDR string literal")
		return nil
	}
	cidrText := p.next().text
	prefix, err := netip.ParsePrefix(cidrText)
	if err != nil {
		p.fail(t, fmt.Sprintf("invalid CIDR literal %q", cidrText))
		return nil
	}
	if p.cur().kind != tRParen {
		p.fail(p.cur(), "expected ')' after cidrMatch arguments")
		return nil
	}
	p.next()
	return &cidrNode{ipBody: ipNode, prefix: prefix}
}

func (p *parser) parseHas(depth int) node {
	t := p.next() // has
	if !p.countNode(t) {
		return nil
	}
	if p.cur().kind != tLParen {
		p.fail(p.cur(), "expected '(' after has")
		return nil
	}
	p.next()
	inner := p.parseOperand(depth + 1)
	if p.err != nil {
		return nil
	}
	idxNode, ok := inner.(*indexNode)
	if !ok {
		p.fail(t, "has(...) requires a map index operand such as has(principal.claims[\"dept\"])")
		return nil
	}
	if p.cur().kind != tRParen {
		p.fail(p.cur(), "expected ')' after has argument")
		return nil
	}
	p.next()
	return &hasNode{index: idxNode}
}

// --- Program ---------------------------------------------------------------

// TargetConstraints holds literal target values extracted statically from a
// compiled program (INN-03 blast-radius cut sets, ADR-CAND-09 §4.4).
type TargetConstraints struct {
	ConnectionIDs []string `json:"connection_ids,omitempty"`
	Providers     []string `json:"providers,omitempty"`
	AdapterIDs    []string `json:"adapter_ids,omitempty"`
	Regions       []string `json:"regions,omitempty"`
	Models        []string `json:"models,omitempty"`
}

// Program is a compiled tanpopo.expr.v1 predicate.
type Program struct {
	Source           string
	Normalized       string
	root             node
	referencedFields []string
	fieldMask        uint64
	constraints      TargetConstraints
}

// CompileExpr compiles a tanpopo.expr.v1 boolean predicate. The root
// expression must be boolean. Errors are *ParseError with line/column.
func CompileExpr(src string) (*Program, error) {
	if len(src) > ExprMaxSourceBytes {
		return nil, &ParseError{Offset: ExprMaxSourceBytes, Line: 1, Column: ExprMaxSourceBytes + 1, Msg: fmt.Sprintf("expression source exceeds maximum %d bytes", ExprMaxSourceBytes)}
	}
	if strings.TrimSpace(src) == "" {
		return nil, &ParseError{Offset: 0, Line: 1, Column: 1, Msg: "expression is empty"}
	}
	toks, lerr := lexExpr(src)
	if lerr != nil {
		return nil, lerr
	}
	p := &parser{src: src, toks: toks}
	root := p.parseExpr(0)
	if p.err != nil {
		return nil, p.err
	}
	if root == nil {
		return nil, &ParseError{Offset: 0, Line: 1, Column: 1, Msg: "expression is empty"}
	}
	if p.cur().kind != tEOF {
		p.fail(p.cur(), fmt.Sprintf("unexpected trailing token %q", p.cur().text))
		return nil, p.err
	}
	if root.kind() != kindBool {
		return nil, &ParseError{Offset: 0, Line: 1, Column: 1, Msg: "policy expression root must be boolean"}
	}
	prog := &Program{Source: src, Normalized: normalizedExpr(toks), root: root}
	prog.collect(root)
	return prog, nil
}

func (p *Program) collect(n node) {
	switch t := n.(type) {
	case *fieldNode:
		p.addField(t.defIdx)
	case *indexNode:
		p.addField(t.defIdx)
	case *andNode:
		p.collect(t.l)
		p.collect(t.r)
	case *orNode:
		p.collect(t.l)
		p.collect(t.r)
	case *notNode:
		p.collect(t.c)
	case *cmpNode:
		p.collect(t.l)
		p.collect(t.r)
		p.collectConstraints(t)
	case *methodNode:
		p.collect(t.recv)
		p.collect(t.arg)
	case *cidrNode:
		p.collect(t.ipBody)
	case *hasNode:
		p.collect(t.index)
	case *quantNode:
		p.addField(t.setField)
		p.collect(t.pred)
	}
}

func (p *Program) addField(defIdx int) {
	f := exprFields[defIdx]
	if p.fieldMask&f.bit == 0 {
		p.fieldMask |= f.bit
		p.referencedFields = append(p.referencedFields, f.path)
	}
}

func (p *Program) collectConstraints(c *cmpNode) {
	add := func(fieldPath string, vals ...string) {
		switch fieldPath {
		case "target.connection_id":
			p.constraints.ConnectionIDs = appendUniqueStr(p.constraints.ConnectionIDs, vals...)
		case "target.provider":
			p.constraints.Providers = appendUniqueStr(p.constraints.Providers, vals...)
		case "target.adapter_id":
			p.constraints.AdapterIDs = appendUniqueStr(p.constraints.AdapterIDs, vals...)
		case "target.region":
			p.constraints.Regions = appendUniqueStr(p.constraints.Regions, vals...)
		case "request.logical_model":
			p.constraints.Models = appendUniqueStr(p.constraints.Models, vals...)
		}
	}
	fieldPathOf := func(n node) string {
		if fn, ok := n.(*fieldNode); ok {
			return exprFields[fn.defIdx].path
		}
		return ""
	}
	litVals := func(n node) []string {
		switch v := n.(type) {
		case *litNode:
			if v.v.k == kindString {
				return []string{v.sv}
			}
		case *listNode:
			return v.elems
		}
		return nil
	}
	if c.op == "==" || c.op == "in" {
		if fp := fieldPathOf(c.l); fp != "" {
			add(fp, litVals(c.r)...)
		}
		if c.op == "==" {
			if fp := fieldPathOf(c.r); fp != "" {
				add(fp, litVals(c.l)...)
			}
		}
	}
}

func appendUniqueStr(s []string, vals ...string) []string {
	for _, v := range vals {
		found := false
		for _, e := range s {
			if e == v {
				found = true
				break
			}
		}
		if !found {
			s = append(s, v)
		}
	}
	return s
}

// Eval evaluates the compiled predicate.
func (p *Program) Eval(ctx *EvalContext) bool {
	v, _ := p.EvalE(ctx)
	return v
}

// EvalE evaluates like Eval but also reports whether evaluation hit a
// fail-closed bound (poisoned). On poison the value is false and bad is
// true; ABAC enforcement treats bad as deny regardless of polarity.
func (p *Program) EvalE(ctx *EvalContext) (value bool, bad bool) {
	if p == nil || p.root == nil || ctx == nil {
		return false, true
	}
	ctx.poisoned = false
	v := p.root.eval(ctx, nil).b
	if ctx.poisoned {
		return false, true
	}
	return v, false
}

// ReferencedFields returns the sorted static field dependency list.
func (p *Program) ReferencedFields() []string {
	out := make([]string, len(p.referencedFields))
	copy(out, p.referencedFields)
	sort.Strings(out)
	return out
}

// FieldDependencyBitmask returns the static field bitmask.
func (p *Program) FieldDependencyBitmask() uint64 { return p.fieldMask }

// HasNonPersistedFields reports whether the program depends on fields absent
// from metadata-only traces (BRULE-052 bounded-uncertainty classification).
func (p *Program) HasNonPersistedFields() bool {
	return p.fieldMask&NonPersistedTraceFieldsMask != 0
}

// ExtractTargetConstraints returns statically extracted target literals.
func (p *Program) ExtractTargetConstraints() TargetConstraints {
	c := p.constraints
	c.ConnectionIDs = sortedUnique(c.ConnectionIDs)
	c.Providers = sortedUnique(c.Providers)
	c.AdapterIDs = sortedUnique(c.AdapterIDs)
	c.Regions = sortedUnique(c.Regions)
	c.Models = sortedUnique(c.Models)
	return c
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	sort.Strings(out)
	return out
}
