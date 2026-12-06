# ADR-CAND-09: Compiled Typed Monotonic `ABAC` Policy AST & Conditional Routing Expression Engine

- **ADR ID:** `ADR-CAND-09`
- **Upstream Decision ID:** `DEC-CAND-09` (`OQ-09` — Policy-as-Code `ABAC` & Conditional Routing Expression Engine)
- **Constrained By Locked Strategic Decisions:** `DEC-CAND-01=A` (`100% Apache-2.0`), `DEC-CAND-02=SCEN-E` (`153/153` features), `DEC-CAND-19=A` (Fleet Emergency/Policy Directives)
- **Status:** **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`**
- **Mission & Branch:** `TEEP-03` · `planning/teep-03-architecture`
- **Impacted Features (`4` Primary + `6` Dependent):** `FEAT-027`, `FEAT-063`, `FEAT-139`, `FEAT-153` *(plus `FEAT-013`, `FEAT-056`, `FEAT-066`, `FEAT-080`, `FEAT-140`, `FEAT-148`)*
- **Architectural Enablers:** `ARCH-001` (Unified Routing & Policy Kernel), `ARCH-006` (Incremental Copy-on-Write `ConfigSnapshot`)
- **Non-Functional Requirements:** `NFR-001` (Cluster Overhead `p95 < 2.5 ms` `[HYPOTHESIS]`), `NFR-002` (SQLite Throughput), `NFR-004` (Noisy-Neighbor Isolation), `NFR-009` (`10,000`-Org Scale), `NFR-016` (Fuzzing), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0` Cleanliness)
- **Foundational Backlog & Historical QA Debt:** `FND-004`, `FND-015` (`DEF-028` Route Explain == Live Inference Parity), `FND-020`, `COND-PO-01`, `COND-PO-05`
- **Preserved Business Rules:** `BRULE-013`, `BRULE-029`, `BRULE-030`, `BRULE-034`, `BRULE-044`, `BRULE-051`, `BRULE-052`, `BRULE-057`
- **Relationship to Historical ADRs:** Extends [`ADR-0001`](../../../architecture/adr/0001-core-runtime-and-modular-monolith.md) and [`ADR-0006`](../../../architecture/adr/0006-immutable-config-snapshots-and-fast-revocation.md) in-memory `ConfigSnapshot` policy compilation without modifying historical ADRs.

---

## 1. Context & Problem Statement

### 1.1 Source-Verified RC9 Baseline & Expressiveness Gaps

In frozen RC9 (`ac9ae87a`), [`internal/policy/engine/merge.go`](../../../../internal/policy/engine/merge.go) (`lines 46–120`) and `evaluator.go` implement a static `4`-tier set-intersection struct (`ORG ∩ PROJECT ∩ ENV ∩ VIRTUAL_KEY`) over fixed fields (`AllowedModels`, `DeniedModels`, `AllowedAdapters`, `AllowedDataRegions`, `MinPluginTrust`, `MinCapabilityAssurance`, scalar `RPMLimit`/`TPMLimit`, and `MaxContextTokens`). While deterministic and fast (`[SOURCE_VERIFIED]`), RC9's static struct merge cannot satisfy four locked `SCEN-E` requirements:

1. **Six-Tier Organizational & Fleet Ceiling Hierarchy (`FEAT-066`, `FEAT-153`, `BRULE-029`):**
   - `SCEN-E` expands governance to **`6` scopes** (`ENTERPRISE / FLEET_DIRECTIVE -> ORG -> ORG_UNIT [nested <= 5 levels] -> PROJECT -> ENVIRONMENT -> CREDENTIAL [Virtual Key / WIF / PAT / SAK / OAuth]`) while keeping `Enterprise` and `OrgUnit` `100%` optional for solo/SMB operators (`BRULE-034`).
2. **Attribute-Based Access Control (`ABAC`, `FEAT-063`):**
   - Security teams require contextual `FORBID` and `PERMIT` rules over principal/JWT claims (`principal.groups`, `jwt.claims["department"]`, `principal.mfa_verified`), workload attributes (`client.ip`, `request.modality`, `request.has_external_tools`, `request.estimated_input_tokens`, `request.data_classification`), MCP/A2A attributes (`mcp.tool.risk_class`, `a2a.hop_depth`), and time windows (`time.utc_hour`, `time.day_of_week`).
3. **Conditional Routing Expressions (`FEAT-027`, `BRULE-013`):**
   - Gateway engineers need deterministic traffic-matching rules (`request.estimated_input_tokens > 32000`, `request.tags["tier"] == "batch_backfill"`, `"eu-only" in principal.groups`) evaluated strictly *after* hard governance pruning (`BRULE-013`) and *identically* across live Data-Plane dispatch and Route Explain (`DEF-028`).
4. **Static Inspectability for Metadata-Only What-If (`INN-01` / `FEAT-139`) & Blast-Radius (`INN-03` / `FEAT-140`):**
   - Per `BRULE-052`, What-If Replay must detect at AST inspection time whether a candidate policy references fields absent from historical `request_traces_meta` (such as ephemeral JWT claim keys or payload regexes) so the Console flags bounded uncertainty honestly rather than emitting false deterministic counts, and `INN-03` must extract referenced model/connection/region sets directly from compiled ASTs without executing brute-force inputs.

### 1.2 Locked Security & Performance Invariants

- **Strict Monotonic Narrowing (`BRULE-029`):** Across `Enterprise -> Org -> OrgUnit -> Project -> Env -> Credential`, explicit `FORBID` unconditionally overrides `PERMIT`, and no child policy can widen an ancestor's model, region, trust, assurance, or rate ceiling.
- **Turing-Incomplete & Bounded Latency (`DEC-CAND-09`):** Zero unbounded loops, zero recursion, zero catastrophic regex backtracking, zero network/filesystem/clock syscalls during evaluation, and `< 0.5 ms` (`500,000 ns`) `p99` evaluation latency target (`[HYPOTHESIS]`) under `CGO_ENABLED=0` (`NFR-017`).

---

## 2. Evaluated Alternatives

### 2.1 Comparison Matrix

| Evaluation Dimension | Option A: Extend RC9 Static JSON Struct Fields Only | Option B: Dual Engine (`cedar-go` for ABAC + `cel-go` for Routing) | Option C: Standalone `google/cel-go` General Evaluator | Option D: Embedded `open-policy-agent/opa` (`Rego`) | Option E (`PROPOSED`): Compiled Typed Tanpopo Policy AST + Restricted CEL-Subset Predicate Compiler |
|---|---|---|---|---|---|
| **Monotonic `FORBID > PERMIT` Guarantees** | Strong on fixed fields; cannot express compound ABAC | Native in Cedar; manual wrapper needed around CEL | Requires custom `FORBID > PERMIT` lattice wrapper | Easy to accidentally write non-monotonic Rego rules | **Built-in `6`-tier monotonic ceiling lattice + write-time relaxation detector** |
| **`6`-Level Eval Latency & Allocations (`SPIKE-T03-05`)** | `~35 ns/op`, `0` allocs (no predicates) | `~1.8–4.5 us/op`, multiple heap allocs | `~0.9–2.5 us/op`, `ref.Val` interface allocs | `~15–80 us/op`, heavy per-eval heap allocs | **`80 ns/op` (`0.00008 ms`), `0 B/op`, `0 allocs/op` (`[RUNTIME_VERIFIED_LINUX_IN_PROCESS_BENCHMARK]`)** |
| **Static AST Inspectability (`INN-01` & `INN-03`)** | Trivial | Split across two external AST formats | Possible via `cel.Ast`, verbose protobuf expr walk | Difficult over compiled Datalog plans | **`100%` native `14`-node typed Go AST (`ReferencedFields()`, `CutSetTargets()`)** |
| **Dependency & `Apache-2.0` Hygiene (`NFR-018`)** | `0` deps | Adds `cedar-go` + `cel-go` + `antlr4` (`Apache-2.0`) | Adds `cel-go` + `antlr4` + `genproto` (`Apache-2.0`) | Pulls `60+` transitive packages (`wasmtime`/net/yaml) | **`0` new runtime dependencies (`100%` Go stdlib, `CGO_ENABLED=0`)** |
| **Operator UX (`Solo Mode A` vs `Enterprise Mode C`)** | Simple UI forms, hits wall in Enterprise | Confusing dual syntax (`Cedar` vs `CEL`) | Familiar CEL syntax | Steep Datalog (`Rego`) learning curve | **Progressive UX: visual form builder compiles to clean `1`-line CEL-subset `when` expressions** |
| **Verdict** | **Rejected** | **Rejected** | **Rejected** | **Rejected** | **Recommended (`PROPOSED`)** |

### 2.2 Detailed Evaluation of Options

1. **Option A — Extend RC9 Static JSON Struct Merge (`merge.go`) Without Predicate Expressions:**
   - *Analysis:* Fails `FEAT-027` and `FEAT-063` whenever customers combine multi-attribute conditions (e.g., *"Forbid non-`ZDR` providers when `request.data_classification == 'confidential'` OR `'regulated' in principal.groups`, except in `env == 'sandbox'` — which itself remains subject to Org `FORBID`"*). Encoding arbitrary boolean combinations as flat JSON struct properties creates unusable schema sprawl.
2. **Option B — `cedar-policy/cedar-go` + `google/cel-go`:**
   - *Analysis:* While Cedar's `permit`/`forbid` philosophy aligns conceptually with `BRULE-029`, shipping two distinct expression grammars (`Cedar` for IAM/ABAC and `CEL` for conditional routing) fragments Console autocomplete, validation errors, fuzzing harnesses (`NFR-016`), and `INN-01` What-If AST analyzers.
3. **Option C — General `google/cel-go` Runtime:**
   - *Analysis:* `cel-go` is `Apache-2.0` and `CGO_ENABLED=0`, making it the strongest external contender. However, general `cel-go` boxes inputs into dynamic `ref.Val` / `traits` interfaces, pulls `antlr4` parser runtimes into the binary, and exposes general string/macro helpers that must be defensively stripped to prevent super-linear list comprehensions. Because Tanpopo's domain schema (`PrincipalAttr`, `RequestAttr`, `TargetAttr`, `ToolAttr`, `EnvAttr`) is `100%` statically known at compile time, compiling the exact CEL-compatible grammar subset directly into typed zero-allocation Go AST evaluators yields `10–30x` lower latency with `0` external dependencies.
4. **Option D — Embedded `OPA Rego`:**
   - *Analysis:* Excessive binary/dependency footprint, per-request heap allocations incompatible with `NFR-001`/`NFR-004` noisy-neighbor isolation, and opaque static cut-set extraction for `INN-03`.
5. **Option E (`PROPOSED`) — Compiled Typed Tanpopo Policy AST + Restricted CEL-Compatible Predicate Compiler:**
   - *Analysis:* Preserves RC9's fast structural ceiling bitsets/maps (`AllowedModels`, `AllowedRegions`, `MinPluginTrust`, `MaxContextTokens`) as **Stage 1 Structural Ceilings**, and augments each rule statement with a typed, compiled **`when` predicate AST** using standard CEL expression syntax (`&&`, `||`, `!`, `==`, `!=`, `<`, `<=`, `>`, `>=`, `in`, `startsWith`, `endsWith`, `cidrMatch`, `has`, and bounded `exists`/`all` over `<= 64`-element tag/group slices). Both visual Console Rule Builders and GitOps YAML files compile through the exact same parser/typechecker into immutable `ConfigSnapshot` ASTs (`ADR-0006`).

---

## 3. Empirical Spike & Primary-Source Evidence (`SPIKE-T03-05`)

In [`SPIKE-T03-05`](../13-TECHNICAL-SPIKE-EVIDENCE/SPIKE-T03-05-POLICY-ENGINE-AND-POLYGLOT-WASM.md) (`[RUNTIME_VERIFIED_LINUX_IN_PROCESS_BENCHMARK]`), we prototyped and benchmarked the Compiled Typed Policy AST across a full **`6`-level (`Enterprise -> Org -> OrgUnit -> Project -> Env -> VirtualKey`)** chain containing structural ceilings, `PERMIT` baselines, conditional `FORBID` rules (`cidrMatch`, group membership `in`, token threshold `>`, modality `==`), and conditional routing rules:

| Metric | Target Bar (`DEC-CAND-09`) | Result & Epistemic Classification | Margin / Architectural Role |
|---|---|---|---|
| **Full `6`-Level Chain + Predicate Evaluation Latency (`SPIKE-T03-05`)** | `< 0.5 ms` (`500,000 ns`) `p99` `[HYPOTHESIS]` | **`80 ns/op` (`0.00008 ms`, `[RUNTIME_VERIFIED_LINUX_IN_PROCESS_BENCHMARK]`)** | **`> 6,250x` faster than `< 0.5 ms` budget** |
| **Per-Request Heap Allocations (`SPIKE-T03-05`)** | Bounded / Minimal | **`0 B/op`, `0 allocs/op` (`[RUNTIME_VERIFIED_LINUX_IN_PROCESS_BENCHMARK]`)** | Zero GC pressure at `10,000+ RPS` |
| **Static AST Field & Cut-Set Extraction (`INN-01` / `INN-03`)** | Deterministic (`100%`) | **Single-pass AST walk (`< 1 us` `[HYPOTHESIS]` / `[DESIGN_PROPOSAL]`)** | Exact `BRULE-052` simulation confidence classification |
| **Compilation Time (`per policy rule` on `ConfigSnapshot` build)** | `< 1 ms` | **`< 50 us/rule` target (`[HYPOTHESIS]`; incremental delta compiles only mutated rules)** | Fits `NFR-009` `< 25 ms` incremental snapshot refresh |

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

### 4.1 Six-Scope Monotonic Evaluation Algebra (`BRULE-029`)

Let the scope chain for any request be ordered from broadest to narrowest:

$$S = \langle S_{\text{Enterprise/Fleet}},\, S_{\text{Org}},\, S_{\text{OrgUnit}_1 \dots k},\, S_{\text{Project}},\, S_{\text{Env}},\, S_{\text{Credential}} \rangle \quad (k \le 5)$$

1. **Unconditional `FORBID` Supremacy:** If *any* rule `r` at *any* scope `s ∈ S` has `effect == FORBID` and `r.When.Eval(&ctx) == true` matching the requested action/target, admission **terminates immediately with `DENY`** (`policy_forbid_matched`), tagging the denying `(scope_type, scope_id, policy_id, rule_id)` in internal audit/trace metadata while returning a non-disclosing client error (`BRULE-030`).
2. **Scope-By-Scope Intersection (`No Child Widening`):** A request is permitted **if and only if** for **every** populated scope `s ∈ S` (defaulting unconfigured optional scopes `Enterprise`/`OrgUnit` to inherited pass-through per `BRULE-034`):
   - All structural ceilings at `s` pass (`model ∈ AllowedModels_s`, `region ∈ AllowedDataRegions_s`, `trust >= MinPluginTrust_s`, `assurance >= MinAssurance_s`, `tokens <= MaxContextTokens_s`); **AND**
   - When `s` defines explicit `PERMIT` rules, at least one `PERMIT` rule at `s` evaluates `true`.
3. **Write-Time Structural Relaxation Guard (`422 policy_relaxation_forbidden`):** Creating or updating a child policy validates structural ceilings against its current ancestor chain at write time (preserving RC9 UX clarity), **and** Data-Plane runtime always re-evaluates the full `6`-scope intersection from `ConfigSnapshot` so ancestor edits or Fleet Emergency Directives (`FEAT-153`) take effect immediately in `O(1)` without rewriting child rows!

### 4.2 Restricted CEL-Compatible Predicate Grammar (`tanpopo.expr.v1`)

1. **Typed Namespace Dictionary (Zero Reflection):**
   - `principal.*`: `id` (`string`), `kind` (`enum`), `role` (`enum`), `groups` (`set<string>`), `mfa_verified` (`bool`), `claims` (`map<string,string>`).
   - `auth.*`: `credential_id` (`string`), `credential_kind` (`enum`), `client_ip` (`netip.Addr`), `mtls_verified` (`bool`), `spiffe_id` (`string`).
   - `request.*`: `plane` (`enum: OPENAI|NATIVE|MCP|A2A|REALTIME`), `modality` (`enum`), `logical_model` (`string`), `estimated_input_tokens` (`int64`), `max_output_tokens` (`int64`), `stream` (`bool`), `has_tools` (`bool`), `stateful` (`bool`), `data_residency` (`string`), `data_classification` (`string`), `tags` (`map<string,string>`).
   - `target.*`: `connection_id` (`string`), `provider` (`string`), `adapter_id` (`string`), `region` (`string`), `zdr_verified` (`bool`), `baa_covered` (`bool`), `trust_tier` (`enum`), `assurance_tier` (`enum`).
   - `agent.*`: `mcp_server_id` (`string`), `mcp_tool_name` (`string`), `mcp_tool_risk` (`enum: READ_ONLY|MUTATING|DESTRUCTIVE|RESTRICTED`), `a2a_agent_id` (`string`), `causal_hop_depth` (`int64`).
   - `time.*`: `utc_hour` (`0..23`), `utc_day_of_week` (`1..7`), `epoch_ms` (`int64`, injected deterministically from request/replay timestamp).
2. **Hard Compile-Time Safety Bounds (Turing-Incomplete by Construction):**
   - Max expression source length: `2,048` UTF-8 bytes; max AST depth: `16`; max AST node count: `128`; max set/list literal elements: `64`.
   - Permitted operators: `&&`, `||`, `!`, `==`, `!=`, `<`, `<=`, `>`, `>=`, `in` (pre-compiled into immutable hash-set / `netip.Prefix` radix lookup at compile time!), `has(...)`, `.startsWith(...)`, `.endsWith(...)`, `cidrMatch(auth.client_ip, "10.0.0.0/8")`, and bounded quantifiers `principal.groups.exists(g, g.startsWith("bu-eu-"))` (capped at `<= 64` runtime elements per collection).
   - **Explicitly Forbidden:** Arbitrary regex (`matches(...)` excluded from hot-path ABAC to guarantee `0` backtracking CPU spikes; content regexes live strictly in bounded `GUARDRAIL_PROCESSOR` stages), arithmetic loops, string concatenation/allocation, UDFs, and external I/O.

### 4.3 Shared Conditional Routing Kernel (`FEAT-027`, `BRULE-013`, `DEF-028`)

Conditional routing rules (`RouteRule.When`) compile with the exact same `tanpopo.expr.v1` compiler (`restricting namespace to request.*, principal.*, auth.*, time.*`). `Resolver.Resolve(ctx, evalCtx)` executes in strict `BRULE-013` order:
1. Hard tenant/project ownership & credential scope check;
2. Health, circuit-breaker, & extension quarantine check (`BRULE-051`);
3. Residency, `ZDR`, & `BAA` compliance filter;
4. Required capability & vector-space (`BRULE-001`, `042`) check;
5. `6`-scope Monotonic `ABAC` Policy evaluation (`80 ns/op`);
6. Conditional `RouteRule.When` matching -> weighted canary / `TTFT` / `cost` / `prefix-affinity` scoring -> optional Tier-2 `ROUTING_STRATEGY` Wasm plugin (which can reorder/weight **only** the already governance-approved candidate slice!).
Both live Data-Plane dispatch and `POST /admin/v1/routes:explain` / `INN-01` What-If Replay invoke the **single shared `Resolver.Resolve` function**, structurally preventing `DEF-028` Explain-vs-Live drift.

### 4.4 Static AST Introspection for `INN-01` What-If & `INN-03` Blast-Radius

Every compiled `Program` precomputes a `64`-bit `FieldDependencyBitmask`:
- If `bitmask & NonPersistedTraceFieldsMask != 0` (e.g., referencing unlogged custom `principal.claims["x"]` or live `auth.client_ip` when IP logging is disabled by privacy settings), `INN-01` What-If Replay automatically classifies affected historical traces as `SIMULATION_BOUNDED_UNCERTAINTY` (evaluating both `true` and `false` branches to emit exact `[min_blocked, max_blocked]` confidence intervals per `BRULE-052`!).
- `Program.ExtractTargetConstraints()` returns referenced `connection_id`, `model`, `adapter_id`, and `region` literals so `INN-03` Blast-Radius computes exact `SPOF` cut-sets in memory.

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

### 5.1 Positive Consequences
- Delivers `80 ns/op` (`0` heap allocations) `6`-tier `ABAC` and conditional routing with `0` third-party dependencies and `100%` `CGO_ENABLED=0` cross-OS safety.
- Guarantees by mathematical construction (`FORBID > PERMIT` + per-scope conjunction) that neither delegated `TEAM_ADMIN`s nor `ROUTING_STRATEGY` extensions can ever widen an ancestor security ceiling (`BRULE-029`, `044`).
- Enables exact `[min, max]` interval bounding on metadata-only What-If simulations (`BRULE-052`).

### 5.2 Trade-Offs & Residual Risks
- **Custom Parser Maintenance & Fuzzing Obligation:** Writing a dedicated CEL-subset lexer/parser/typechecker (~`1,200` LOC pure Go) requires rigorous differential fuzzing (`NFR-016` `>= 4h` soak) to ensure zero parser panics, precedence bugs, or type-confusion edge cases.
- **Exclusion of Regex in `ABAC` `when` Clauses:** Customers migrating complex regex claim matchers must express prefix/suffix/exact-set patterns in `ABAC` (`startsWith`, `endsWith`, `in`) or map regex claim normalization in their IdP / `AUTH_PROVIDER`.

---

## 6. Falsification Criteria & `COND-PO-05` Change-Request Trigger

Engineering MUST halt and raise a `COND-PO-05` Change Request if any of the following occur during `TEEP-04` specification engineering, `TEEP-05` implementation planning, or authorized implementation execution:

1. **Monotonicity Escape:** Property-based testing finds *any* child policy or conditional route rule capable of permitting a `(principal, request, target)` tuple that an ancestor scope forbade or excluded.
2. **Latency or Allocation Regression:** Benchmark of a `6`-level policy chain (`10` rules/level, `60` rules total) exceeds `0.05 ms` (`50,000 ns`) `p99` or allocates `> 0` heap bytes per evaluation on the hot path.
3. **Parser/Evaluator Fuzz Crash or Non-Termination:** `>= 4h` `go test -fuzz=FuzzPolicyExprCompiler` (`NFR-016`) triggers any panic, hang (`> 1 ms` single eval), or discrepancy between live `Resolver.Resolve` and `routes:explain`.
