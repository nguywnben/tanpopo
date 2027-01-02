// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Command check runs Tanpopo's cross-platform CI and Floor Guard quality gates
// (`CONSTRAINTS.md`, `TP-IMP-0005`) with zero shell/bash dependencies.
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/nguywnben/tanpopo/internal/cli/envregistry"

	_ "modernc.org/sqlite"
)

const (
	canonicalModule = "github.com/nguywnben/tanpopo"
	spikesModule    = "github.com/nguywnben/tanpopo-spikes"
)

// Violation describes a single deterministic quality gate failure.
type Violation struct {
	Check   string
	Rule    string
	File    string
	Line    int
	Message string
}

func (v Violation) String() string {
	if v.Line > 0 {
		return fmt.Sprintf("[%s:%s] %s:%d: %s", v.Check, v.Rule, v.File, v.Line, v.Message)
	}
	if v.File != "" {
		return fmt.Sprintf("[%s:%s] %s: %s", v.Check, v.Rule, v.File, v.Message)
	}
	return fmt.Sprintf("[%s:%s] %s", v.Check, v.Rule, v.Message)
}

type checkOptions struct {
	rootDir       string
	runAll        bool
	pureGoBuild   bool
	dag           bool
	floorGuard    bool
	license       bool
	lockfiles     bool
	canary        bool
	uiLayout      bool
	finopsNoFloat bool
	openapiParity bool
	dbParity      bool
	tdsBoundaries bool
	cliEnvParity  bool
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	var opts checkOptions
	fsFlags := flag.NewFlagSet("check", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)
	fsFlags.StringVar(&opts.rootDir, "root", ".", "repository root directory")
	fsFlags.BoolVar(&opts.runAll, "all", false, "run all checks")
	fsFlags.BoolVar(&opts.pureGoBuild, "pure-go-build", false, "verify CGO_ENABLED=0 pure-Go build of ./cmd/tanpopo")
	fsFlags.BoolVar(&opts.dag, "dag", false, "verify one-way Go package DAG and banned imports")
	fsFlags.BoolVar(&opts.floorGuard, "floor-guard", false, "verify CONSTRAINTS.md floor rules")
	fsFlags.BoolVar(&opts.license, "license", false, "verify Apache-2.0 metadata and 0 copyleft deps")
	fsFlags.BoolVar(&opts.lockfiles, "lockfiles", false, "verify single-lockfile discipline across npm and Go")
	fsFlags.BoolVar(&opts.canary, "canary", false, "verify zero leaked secrets or canary tokens")
	fsFlags.BoolVar(&opts.uiLayout, "ui-layout", false, "verify Tanpopo Console v2 tokens, English strings, air-gap hygiene, and zero root overflow-x hacks")
	fsFlags.BoolVar(&opts.finopsNoFloat, "finops-no-float", false, "verify zero float32/float64 money types under internal/finops (TP-IMP-0048, active)")
	fsFlags.BoolVar(&opts.openapiParity, "openapi-router-parity", false, "verify every registered Go router route is documented in OpenAPI (TP-IMP-0048, progressive)")
	fsFlags.BoolVar(&opts.dbParity, "db-parity", false, "verify SQLite/PostgreSQL schema parity: live migration chain vs db/spec-check fixtures, 130 tables / 1,786 columns (TP-IMP-0051 + TP-IMP-0060/0068 DEC-106, active)")
	fsFlags.BoolVar(&opts.tdsBoundaries, "tds-boundaries", false, "verify zero raw Astryx imports outside adapters/astryx quarantine (TP-IMP-0055, active)")
	fsFlags.BoolVar(&opts.cliEnvParity, "cli-env-parity", false, "verify every TANPOPO_* read is registered in internal/cli/envregistry and documented (DOC-12 §2, TP-IMP-0093)")

	if err := fsFlags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if opts.runAll || (!opts.pureGoBuild && !opts.dag && !opts.floorGuard && !opts.license && !opts.lockfiles && !opts.canary && !opts.uiLayout && !opts.finopsNoFloat && !opts.openapiParity && !opts.dbParity && !opts.tdsBoundaries && !opts.cliEnvParity) {
		opts.pureGoBuild = true
		opts.dag = true
		opts.floorGuard = true
		opts.license = true
		opts.lockfiles = true
		opts.canary = true
		opts.uiLayout = true
		opts.finopsNoFloat = true
		opts.openapiParity = true
		opts.dbParity = true
		opts.tdsBoundaries = true
		opts.cliEnvParity = true
	}

	absRoot, err := filepath.Abs(opts.rootDir)
	if err != nil {
		fmt.Fprintf(stderr, "check: resolve root: %v\n", err)
		return 2
	}
	opts.rootDir = absRoot

	violations, execErr := runChecks(opts)
	if execErr != nil {
		fmt.Fprintf(stderr, "check: execution error: %v\n", execErr)
		return 2
	}
	if len(violations) > 0 {
		sort.Slice(violations, func(i, j int) bool {
			if violations[i].File != violations[j].File {
				return violations[i].File < violations[j].File
			}
			if violations[i].Line != violations[j].Line {
				return violations[i].Line < violations[j].Line
			}
			return violations[i].Rule < violations[j].Rule
		})
		for _, v := range violations {
			fmt.Fprintln(stderr, "FAIL:", v.String())
		}
		fmt.Fprintf(stderr, "check: %d violation(s) found\n", len(violations))
		return 1
	}

	fmt.Fprintln(stdout, "PASS: all selected Tanpopo quality gates succeeded")
	return 0
}

func runChecks(opts checkOptions) ([]Violation, error) {
	var all []Violation

	if opts.dag {
		v, err := checkDAG(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.floorGuard {
		v, err := checkFloorGuard(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.license {
		v, err := checkLicense(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.lockfiles {
		v, err := checkLockfiles(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.canary {
		v, err := checkCanaryAndSecrets(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.tdsBoundaries {
		v, err := checkTdsBoundaries(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.cliEnvParity {
		v, err := checkCLIEnvParity(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.uiLayout {
		v, err := checkUILayout(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.pureGoBuild {
		v, err := checkPureGoBuild(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.finopsNoFloat {
		v, err := checkFinopsNoFloat(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.openapiParity {
		v, err := checkOpenapiRouterParity(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	if opts.dbParity {
		v, err := checkDBParity(opts.rootDir)
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}

	return all, nil
}

// checkFinopsNoFloat denies float32/float64 types anywhere under
// internal/finops (TP-IMP-0048 staged gate, active immediately). Money paths
// must use integer picounits (Uint128Pico kernel lands in TP-IMP-0049);
// non-money packages are out of scope and unaffected.
// checkCLIEnvParity is the DOC-12 §2 registry gate (TP-IMP-0093, R3):
// every TANPOPO_* read in cmd/+internal/ must be registered in
// internal/cli/envregistry and documented in docs/reference/cli-and-env.md.
func checkCLIEnvParity(rootDir string) ([]Violation, error) {
	findings := envregistry.CheckParity(rootDir)
	findings = append(findings, envregistry.CheckDocs(rootDir, "docs/reference/cli-and-env.md")...)
	sort.Strings(findings)
	violations := make([]Violation, 0, len(findings))
	for _, finding := range findings {
		violations = append(violations, Violation{Check: "cli-env-parity", Rule: "env-registry", Message: finding})
	}
	return violations, nil
}

func checkFinopsNoFloat(rootDir string) ([]Violation, error) {
	var violations []Violation
	scope := filepath.Join(rootDir, "internal", "finops")
	if _, err := os.Stat(scope); os.IsNotExist(err) {
		return violations, nil
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(scope, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		relFile, relErr := filepath.Rel(rootDir, path)
		if relErr != nil {
			return relErr
		}
		relFile = filepath.ToSlash(relFile)
		fileAST, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			violations = append(violations, Violation{
				Check: "finops-no-float", Rule: "go-parse", File: relFile,
				Message: fmt.Sprintf("failed parsing Go source: %v", parseErr),
			})
			return nil
		}
		ast.Inspect(fileAST, func(node ast.Node) bool {
			ident, ok := node.(*ast.Ident)
			if ok && (ident.Name == "float32" || ident.Name == "float64") {
				pos := fset.Position(ident.Pos())
				violations = append(violations, Violation{
					Check: "finops-no-float", Rule: "finops-float-type", File: relFile, Line: pos.Line,
					Message: fmt.Sprintf("float money type %q forbidden under internal/finops; use integer picounits", ident.Name),
				})
			}
			return true
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return violations, nil
}

var (
	// Path capture is greedy (\S+) so colon-action keys such as
	// /v1beta/models/{model}:{action}: parse correctly (TP-IMP-0066);
	// backtracking leaves the final mapping colon outside the capture.
	openapiPathLineRe   = regexp.MustCompile(`^  (/\S+):\s*(#.*)?$`)
	openapiMethodLineRe = regexp.MustCompile(`^    (get|put|post|delete|options|head|patch|trace):\s*(#.*)?$`)
	parityParamRe       = regexp.MustCompile(`\{[^}]+\}`)
	adminRouteRe        = regexp.MustCompile(`Method:\s*http\.Method(\w+),\s*Path:\s*"([^"]+)"`)
	dataplaneRouteRe    = regexp.MustCompile(`\.(?:HandleFunc|Handle)\(\s*"([^"]+)"`)
)

func normalizeParityPath(p string) string {
	return parityParamRe.ReplaceAllString(p, "{}")
}

// openapiOps extracts "METHOD /normalized/path" keys plus the bare path set
// from an OpenAPI YAML document via a structure-aware line scan (paths:
// section at 2-space indent, operations at 4-space indent).
func openapiOps(specPath string) (map[string]bool, error) {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return nil, err
	}
	ops := make(map[string]bool)
	inPaths := false
	currentPath := ""
	for _, ln := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(ln, "paths:") {
			inPaths = true
			continue
		}
		if inPaths && ln != "" && ln[0] != ' ' && ln[0] != '#' {
			break
		}
		if !inPaths {
			continue
		}
		if m := openapiPathLineRe.FindStringSubmatch(ln); m != nil {
			currentPath = normalizeParityPath(m[1])
			continue
		}
		if m := openapiMethodLineRe.FindStringSubmatch(ln); m != nil && currentPath != "" {
			ops[strings.ToUpper(m[1])+" "+currentPath] = true
		}
	}
	return ops, nil
}

// checkOpenapiRouterParity (TP-IMP-0048, progressive per wave) denies any
// registered Go router route that is not documented in OpenAPI: admin route
// table (method+path) against admin-v1.yaml, dataplane mux patterns against
// dataplane-v1.yaml paths (subtree mounts allowed as path prefixes). OpenAPI
// operations not yet promoted to the router are the progressive backlog and
// do not fail until exact parity at TP-IMP-0106.
func checkOpenapiRouterParity(rootDir string) ([]Violation, error) {
	var violations []Violation
	adminOps, err := openapiOps(filepath.Join(rootDir, "openapi", "admin-v1.yaml"))
	if err != nil {
		return []Violation{{Check: "openapi-router-parity", Rule: "openapi-spec-missing", File: "openapi/admin-v1.yaml", Message: fmt.Sprintf("unable to read admin OpenAPI spec: %v", err)}}, nil
	}
	dataplaneOps, err := openapiOps(filepath.Join(rootDir, "openapi", "dataplane-v1.yaml"))
	if err != nil {
		return []Violation{{Check: "openapi-router-parity", Rule: "openapi-spec-missing", File: "openapi/dataplane-v1.yaml", Message: fmt.Sprintf("unable to read dataplane OpenAPI spec: %v", err)}}, nil
	}
	dataplanePaths := make(map[string]bool)
	for key := range dataplaneOps {
		if _, p, ok := strings.Cut(key, " "); ok {
			dataplanePaths[p] = true
		}
	}

	scan := func(relDir string, onMatch func(key string, file string)) error {
		dir := filepath.Join(rootDir, filepath.FromSlash(relDir))
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return nil
		}
		return filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			relFile, _ := filepath.Rel(rootDir, path)
			relFile = filepath.ToSlash(relFile)
			text := string(raw)
			if relDir == "internal/admin/http" {
				for _, m := range adminRouteRe.FindAllStringSubmatch(text, -1) {
					onMatch(strings.ToUpper(m[1])+" "+normalizeParityPath(m[2]), relFile)
				}
			} else {
				for _, m := range dataplaneRouteRe.FindAllStringSubmatch(text, -1) {
					onMatch(normalizeParityPath(m[1]), relFile)
				}
			}
			return nil
		})
	}

	if err := scan("internal/admin/http", func(key, file string) {
		if !adminOps[key] {
			violations = append(violations, Violation{
				Check: "openapi-router-parity", Rule: "router-route-undocumented", File: file,
				Message: fmt.Sprintf("registered admin route %s is not documented in openapi/admin-v1.yaml", key),
			})
		}
	}); err != nil {
		return nil, err
	}
	if err := scan("internal/ingress/http", func(pat, file string) {
		if pat != "/" {
			pat = strings.TrimSuffix(pat, "/")
		}
		if pat == "/" {
			return // catch-all 404 handler, not an API operation
		}
		if dataplanePaths[pat] {
			return
		}
		for ypath := range dataplanePaths {
			if strings.HasPrefix(ypath, pat+"/") {
				return // subtree mount (e.g. /native over /native/{dialect}/{upstreamPath})
			}
		}
		violations = append(violations, Violation{
			Check: "openapi-router-parity", Rule: "router-route-undocumented", File: file,
			Message: fmt.Sprintf("registered dataplane pattern %s is not documented in openapi/dataplane-v1.yaml", pat),
		})
	}); err != nil {
		return nil, err
	}
	return violations, nil
}

func checkPureGoBuild(rootDir string) ([]Violation, error) {
	tmpDir, err := os.MkdirTemp("", "tanpopo-ci-build-*")
	if err != nil {
		return nil, fmt.Errorf("create temp build dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	binName := "tanpopo"
	if runtime.GOOS == "windows" {
		binName = "tanpopo.exe"
	}
	outBin := filepath.Join(tmpDir, binName)
	cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-o", outBin, "./cmd/tanpopo")
	cmd.Dir = rootDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		return []Violation{{
			Check:   "pure-go-build",
			Rule:    "cgo-disabled-build",
			File:    "cmd/tanpopo/main.go",
			Message: fmt.Sprintf("CGO_ENABLED=0 go build failed: %v\n%s", err, strings.TrimSpace(string(output))),
		}}, nil
	}
	return nil, nil
}

// packageTier maps canonical internal/cmd package paths into monotonic DAG layers.
// Returns (tier, recognized). Tier -1 marks internal/testkit.
func packageTier(relPkg string) (int, bool) {
	p := filepath.ToSlash(strings.TrimSuffix(relPkg, "/"))
	switch {
	case p == "internal/pkg" || strings.HasPrefix(p, "internal/pkg/"):
		return 0, true
	case p == "internal/storage/port" || strings.HasPrefix(p, "internal/storage/port/"):
		return 1, true
	case p == "internal/storage" || strings.HasPrefix(p, "internal/storage/"):
		return 2, true
	case p == "internal/security" || strings.HasPrefix(p, "internal/security/"):
		return 3, true
	case p == "internal/config" || strings.HasPrefix(p, "internal/config/"):
		return 4, true
	case p == "internal/testkit" || strings.HasPrefix(p, "internal/testkit/"):
		return -1, true
	// Tier 5 registrations include the TP-IMP-0048 pre-registered net-new
	// expansion packages (conversation, guardrail, notification, prompt,
	// eval) so their first creating commits pass --dag floor guard.
	case hasAnyPrefix(p,
		"internal/iam", "internal/extension", "internal/provider", "internal/policy",
		"internal/ratelimit", "internal/routing", "internal/finops", "internal/telemetry", "internal/webhook",
		"internal/conversation", "internal/guardrail", "internal/notification", "internal/prompt", "internal/eval"):
		return 5, true
	case hasAnyPrefix(p, "internal/ingress", "internal/admin", "internal/webui", "internal/ops", "internal/cluster"):
		return 6, true
	case p == "internal/cli" || strings.HasPrefix(p, "internal/cli/"):
		return 7, true
	case p == "cmd/tanpopo" || strings.HasPrefix(p, "cmd/tanpopo/"):
		return 8, true
	default:
		return 0, false
	}
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if s == p || strings.HasPrefix(s, p+"/") {
			return true
		}
	}
	return false
}

var canonicalModuleLineRe = regexp.MustCompile(`(?m)^module\s+` + regexp.QuoteMeta(canonicalModule) + `\s*$`)

func checkDAG(rootDir string) ([]Violation, error) {
	var violations []Violation

	goModPath := filepath.Join(rootDir, "go.mod")
	modRaw, err := os.ReadFile(goModPath)
	if err != nil {
		violations = append(violations, Violation{
			Check:   "dag",
			Rule:    "go-mod-missing",
			File:    "go.mod",
			Message: fmt.Sprintf("unable to read root go.mod: %v", err),
		})
		return violations, nil
	}
	modText := strings.ReplaceAll(string(modRaw), "\r\n", "\n")
	if !canonicalModuleLineRe.MatchString(modText) {
		violations = append(violations, Violation{
			Check:   "dag",
			Rule:    "canonical-module-path",
			File:    "go.mod",
			Message: fmt.Sprintf("root go.mod must declare exact line `module %s`", canonicalModule),
		})
	}
	if strings.Contains(modText, "tools/spikes") || strings.Contains(modText, spikesModule) {
		violations = append(violations, Violation{
			Check:   "dag",
			Rule:    "ban-tools-spikes-import",
			File:    "go.mod",
			Message: "root go.mod must never require or replace tools/spikes or tanpopo-spikes",
		})
	}

	graph := make(map[string]map[string]bool)
	fset := token.NewFileSet()

	err = filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".worktrees" || name == "testdata" {
				return filepath.SkipDir
			}
			relDir, relErr := filepath.Rel(rootDir, path)
			if relErr != nil {
				return relErr
			}
			relDir = filepath.ToSlash(relDir)
			if relDir == "tools" || relDir == "scripts" || relDir == "web" || strings.HasPrefix(relDir, "tools/") || strings.HasPrefix(relDir, "scripts/") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}

		relFile, relErr := filepath.Rel(rootDir, path)
		if relErr != nil {
			return relErr
		}
		relFile = filepath.ToSlash(relFile)
		relPkg := filepath.ToSlash(filepath.Dir(relFile))
		isTestFile := strings.HasSuffix(d.Name(), "_test.go")

		fileAST, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			violations = append(violations, Violation{
				Check:   "dag",
				Rule:    "go-parse",
				File:    relFile,
				Message: fmt.Sprintf("failed parsing Go imports: %v", parseErr),
			})
			return nil
		}

		srcTier, srcKnown := packageTier(relPkg)
		if strings.HasPrefix(relPkg, "internal/") && !srcKnown {
			violations = append(violations, Violation{
				Check:   "dag",
				Rule:    "unregistered-internal-package",
				File:    relFile,
				Message: fmt.Sprintf("unregistered internal package %q must be assigned a canonical DAG tier in scripts/ci/check.go", relPkg),
			})
		}

		if !isTestFile && graph[relPkg] == nil {
			graph[relPkg] = make(map[string]bool)
		}

		for _, imp := range fileAST.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			line := fset.Position(imp.Pos()).Line

			if impPath == canonicalModule+"/tools/spikes" ||
				strings.HasPrefix(impPath, canonicalModule+"/tools/spikes/") ||
				impPath == spikesModule ||
				strings.HasPrefix(impPath, spikesModule+"/") {
				violations = append(violations, Violation{
					Check:   "dag",
					Rule:    "ban-tools-spikes-import",
					File:    relFile,
					Line:    line,
					Message: "importing tools/spikes or tanpopo-spikes from root module code is strictly forbidden",
				})
				continue
			}

			if !strings.HasPrefix(impPath, canonicalModule+"/") {
				continue
			}
			dstRel := strings.TrimPrefix(impPath, canonicalModule+"/")
			dstTier, dstKnown := packageTier(dstRel)

			if dstKnown && dstTier == -1 && !isTestFile && !(srcKnown && srcTier == -1) {
				violations = append(violations, Violation{
					Check:   "dag",
					Rule:    "ban-prod-testkit-import",
					File:    relFile,
					Line:    line,
					Message: "production Go files must never import internal/testkit",
				})
				continue
			}

			if !isTestFile {
				if relPkg != dstRel {
					graph[relPkg][dstRel] = true
				}
				if srcKnown && dstKnown && srcTier >= 0 && dstTier >= 0 && srcTier < dstTier {
					violations = append(violations, Violation{
						Check:   "dag",
						Rule:    "dag-layer-violation",
						File:    relFile,
						Line:    line,
						Message: fmt.Sprintf("package %s (tier %d) cannot import higher-layer package %s (tier %d)", relPkg, srcTier, dstRel, dstTier),
					})
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Cycle detection using 3-color DFS across all non-test imports in root module.
	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := make(map[string]int, len(graph))
	nodes := make([]string, 0, len(graph))
	for k := range graph {
		nodes = append(nodes, k)
	}
	sort.Strings(nodes)

	var dfs func(node string, trail []string)
	dfs = func(node string, trail []string) {
		state[node] = visiting
		edges := make([]string, 0, len(graph[node]))
		for dst := range graph[node] {
			edges = append(edges, dst)
		}
		sort.Strings(edges)
		for _, dst := range edges {
			switch state[dst] {
			case visiting:
				violations = append(violations, Violation{
					Check:   "dag",
					Rule:    "import-cycle",
					File:    node,
					Message: fmt.Sprintf("import cycle detected: %s -> %s", strings.Join(trail, " -> "), dst),
				})
			case unvisited:
				nextTrail := make([]string, len(trail)+1)
				copy(nextTrail, trail)
				nextTrail[len(trail)] = dst
				dfs(dst, nextTrail)
			}
		}
		state[node] = done
	}
	for _, n := range nodes {
		if state[n] == unvisited {
			dfs(n, []string{n})
		}
	}

	return violations, nil
}

type floorRule struct {
	name    string
	pattern *regexp.Regexp
	message string
}

// floorRules constructs banned patterns dynamically so check.go never trips its own scanner.
var (
	floorRules = []floorRule{
		{
			name:    "no-ts-ignore",
			pattern: regexp.MustCompile(`@ts-` + `ignore|@ts-` + `expect-error|@ts-` + `nocheck`),
			message: "TypeScript suppression directive is forbidden by CONSTRAINTS.md",
		},
		{
			name:    "no-eslint-biome-disable",
			pattern: regexp.MustCompile(`eslint-` + `disable|biome-` + `ignore`),
			message: "JS/TS linter suppression directive is forbidden by CONSTRAINTS.md",
		},
		{
			name:    "no-gosec-nolint",
			pattern: regexp.MustCompile(`(?://|/\*)\s*` + `nolint(?:\s*(?:\n|$|\*/|:[^\n*]*\b(?:gosec|all)\b))`),
			message: "Go nolint directive (bare, all, or gosec) is forbidden by CONSTRAINTS.md",
		},
		{
			name:    "no-sec-allow",
			pattern: regexp.MustCompile(`gitleaks:` + `allow|\bnosemgrep\b|Stryker ` + `disable|istanbul ` + `ignore`),
			message: "Security/coverage scanner suppression directive is forbidden by CONSTRAINTS.md",
		},
		{
			name:    "no-test-skip",
			pattern: regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*\.` + `Skip(?:Now|f)?\s*\(|\.(?:skip|only)(?:\.each)?\s*\(|\b(?:xit|xdescribe|xtest|test\.fixme)\s*\(|@pytest\.mark\.` + `skip\b`),
			message: "Unticketed test skip/isolation is forbidden by CONSTRAINTS.md",
		},
		{
			name:    "no-stubs-or-empty-catch",
			pattern: regexp.MustCompile(`throw\s+new\s+Error\(\s*["']not implemented["']\s*\)|panic\(\s*["']not implemented["']\s*\)|catch\s*(?:\([^)]*\))?\s*\{\s*\}`),
			message: "Unimplemented stub or empty catch block is forbidden by CONSTRAINTS.md",
		},
		{
			name:    "no-go-linkname",
			pattern: regexp.MustCompile(`(?m)^//go:` + `linkname\b`),
			message: "go:linkname directive bypasses package encapsulation and Floor Guard verification",
		},
	}
)

func lineNumberAt(text string, offset int) int {
	if offset <= 0 {
		return 1
	}
	if offset > len(text) {
		offset = len(text)
	}
	return 1 + strings.Count(text[:offset], "\n")
}

func checkFloorGuard(rootDir string) ([]Violation, error) {
	var violations []Violation
	var cmdCapabilityMints []Violation

	// Scan all root Go packages as well as cmd/, internal/, scripts/, tests/, and web/console/src
	// so top-level packages (e.g., pkg/...) cannot evade Floor Guard or MintUnsealCapabilityForBroker rules.
	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".worktrees" || name == "testdata" || name == "dist" || name == "tools" {
				return filepath.SkipDir
			}
			relDir, relErr := filepath.Rel(rootDir, path)
			if relErr != nil {
				return relErr
			}
			relDir = filepath.ToSlash(relDir)
			if relDir == "web/console" {
				// Only walk web/console/src for UI Floor Guard rules below.
				return nil
			}
			return nil
		}

		ext := strings.ToLower(filepath.Ext(d.Name()))
		relFile, relErr := filepath.Rel(rootDir, path)
		if relErr != nil {
			return relErr
		}
		relFile = filepath.ToSlash(relFile)

		inCodeTree := strings.HasPrefix(relFile, "cmd/") ||
			strings.HasPrefix(relFile, "internal/") ||
			strings.HasPrefix(relFile, "scripts/") ||
			strings.HasPrefix(relFile, "tests/") ||
			strings.HasPrefix(relFile, "web/console/src/")
		if !inCodeTree && ext != ".go" {
			return nil
		}
		if strings.HasPrefix(relFile, "web/") && !strings.HasPrefix(relFile, "web/console/src/") {
			return nil
		}

		switch ext {
		case ".go", ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".yml", ".yaml":
		default:
			return nil
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		norm := strings.ReplaceAll(string(raw), "\r\n", "\n")

		for _, rule := range floorRules {
			if rule.name == "no-go-linkname" && ext != ".go" {
				continue
			}
			for _, loc := range rule.pattern.FindAllStringIndex(norm, -1) {
				violations = append(violations, Violation{
					Check:   "floor-guard",
					Rule:    rule.name,
					File:    relFile,
					Line:    lineNumberAt(norm, loc[0]),
					Message: rule.message,
				})
			}
		}

		if ext == ".go" && !strings.HasPrefix(relFile, "scripts/") {
			v, astErr := checkBannedGoStdlibHTTP(relFile, raw)
			if astErr != nil {
				return astErr
			}
			violations = append(violations, v...)

			if !strings.HasSuffix(relFile, "_test.go") {
				outsideV, cmdSites, capErr := checkUnsealCapabilityMintAST(relFile, raw)
				if capErr != nil {
					return capErr
				}
				violations = append(violations, outsideV...)
				cmdCapabilityMints = append(cmdCapabilityMints, cmdSites...)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// TP-IMP-0008 enforces at-most-one (<= 1) production MintUnsealCapabilityForBroker call/reference
	// strictly inside cmd/tanpopo/ (0 allowed in any other production package). Tightening to
	// exactly-one (== 1) is deferred to TP-IMP-0010/0015 when BlindHostCredentialBroker is wired.
	if len(cmdCapabilityMints) > 1 {
		for _, site := range cmdCapabilityMints[1:] {
			violations = append(violations, site)
		}
	}

	return violations, nil
}

const mintCapabilityIdent = "MintUnsealCapability" + "ForBroker"

func checkUnsealCapabilityMintAST(relFile string, src []byte) (outsideViolations, cmdSites []Violation, err error) {
	fset := token.NewFileSet()
	fileAST, parseErr := parser.ParseFile(fset, relFile, src, 0)
	if parseErr != nil {
		return nil, nil, nil
	}

	isVaultDefPkg := strings.HasPrefix(relFile, "internal/security/vault/")
	isCmdTanpopo := strings.HasPrefix(relFile, "cmd/tanpopo/")

	// Track Sel nodes owned by SelectorExpr so vault.MintUnsealCapabilityForBroker is reported once.
	selectorIdents := make(map[*ast.Ident]bool)
	recordSite := func(pos token.Pos) {
		line := fset.Position(pos).Line
		if isCmdTanpopo {
			cmdSites = append(cmdSites, Violation{
				Check:   "floor-guard",
				Rule:    "multiple-unseal-capability-mints",
				File:    relFile,
				Line:    line,
				Message: "vault.MintUnsealCapabilityForBroker() may be invoked or referenced at most once inside cmd/tanpopo (TP-IMP-0008)",
			})
		} else {
			outsideViolations = append(outsideViolations, Violation{
				Check:   "floor-guard",
				Rule:    "ban-unseal-capability-mint-outside-cmd",
				File:    relFile,
				Line:    line,
				Message: "vault.MintUnsealCapabilityForBroker() may only be referenced inside cmd/tanpopo (TP-IMP-0008)",
			})
		}
	}

	ast.Inspect(fileAST, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncDecl:
			if isVaultDefPkg && node.Recv == nil && node.Name != nil && node.Name.Name == mintCapabilityIdent {
				selectorIdents[node.Name] = true
			}
		case *ast.SelectorExpr:
			if node.Sel != nil && node.Sel.Name == mintCapabilityIdent {
				selectorIdents[node.Sel] = true
				recordSite(node.Pos())
			}
		case *ast.Ident:
			if node.Name == mintCapabilityIdent && !selectorIdents[node] {
				recordSite(node.Pos())
			}
		}
		return true
	})

	return outsideViolations, cmdSites, nil
}

func checkBannedGoStdlibHTTP(relFile string, src []byte) ([]Violation, error) {
	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, relFile, src, 0)
	if err != nil {
		return []Violation{{
			Check:   "floor-guard",
			Rule:    "go-parse",
			File:    relFile,
			Message: fmt.Sprintf("invalid Go syntax: %v", err),
		}}, nil
	}

	isNetguardImpl := relFile == "internal/testkit/netguard/netguard.go"                  // CONSTRAINTS.md E3
	isNetguardDefTests := relFile == "internal/testkit/netguard/netguard_default_test.go" // CONSTRAINTS.md E4

	var violations []Violation
	var netHTTPLocalNames []string
	var netLocalNames []string
	var tlsLocalNames []string
	for _, imp := range fileAST.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		switch impPath {
		case "net/http":
			if imp.Name != nil && imp.Name.Name == "." {
				violations = append(violations, Violation{
					Check:   "floor-guard",
					Rule:    "ban-http-dot-import",
					File:    relFile,
					Line:    fset.Position(imp.Pos()).Line,
					Message: "dot-import of net/http is forbidden in cmd/, internal/, and tests/",
				})
				continue
			}
			name := "http"
			if imp.Name != nil && imp.Name.Name != "_" {
				name = imp.Name.Name
			}
			if imp.Name == nil || imp.Name.Name != "_" {
				netHTTPLocalNames = append(netHTTPLocalNames, name)
			}
		case "net":
			if imp.Name != nil && imp.Name.Name == "." {
				violations = append(violations, Violation{
					Check:   "floor-guard",
					Rule:    "ban-net-dot-import",
					File:    relFile,
					Line:    fset.Position(imp.Pos()).Line,
					Message: "dot-import of net is forbidden in cmd/, internal/, and tests/",
				})
				continue
			}
			name := "net"
			if imp.Name != nil && imp.Name.Name != "_" {
				name = imp.Name.Name
			}
			if imp.Name == nil || imp.Name.Name != "_" {
				netLocalNames = append(netLocalNames, name)
			}
		case "crypto/tls":
			if imp.Name != nil && imp.Name.Name == "." {
				violations = append(violations, Violation{
					Check:   "floor-guard",
					Rule:    "ban-tls-dot-import",
					File:    relFile,
					Line:    fset.Position(imp.Pos()).Line,
					Message: "dot-import of crypto/tls is forbidden in cmd/, internal/, and tests/",
				})
				continue
			}
			name := "tls"
			if imp.Name != nil && imp.Name.Name != "_" {
				name = imp.Name.Name
			}
			if imp.Name == nil || imp.Name.Name != "_" {
				tlsLocalNames = append(tlsLocalNames, name)
			}
		}
	}
	if len(netHTTPLocalNames) == 0 && len(netLocalNames) == 0 && len(tlsLocalNames) == 0 {
		return violations, nil
	}

	containsName := func(list []string, name string) bool {
		for _, n := range list {
			if n == name {
				return true
			}
		}
		return false
	}

	isNilExpr := func(expr ast.Expr) bool {
		if id, ok := expr.(*ast.Ident); ok && id.Name == "nil" {
			return true
		}
		// Catch typed nil conversions such as (*http.Transport)(nil).
		if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
			if argID, ok := call.Args[0].(*ast.Ident); ok && argID.Name == "nil" {
				return true
			}
		}
		return false
	}

	hasCompositeKey := func(lit *ast.CompositeLit, keyName string) bool {
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if keyIdent, ok := kv.Key.(*ast.Ident); ok && keyIdent.Name == keyName {
				return !isNilExpr(kv.Value)
			}
		}
		return false
	}

	unwrapSelector := func(expr ast.Expr) (pkgName, symName string, ok bool) {
		for {
			if se, isStar := expr.(*ast.StarExpr); isStar {
				expr = se.X
				continue
			}
			break
		}
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok {
			return "", "", false
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok {
			return "", "", false
		}
		return ident.Name, sel.Sel.Name, true
	}

	checkTypedCompositeLit := func(typeExpr ast.Expr, lit *ast.CompositeLit) {
		pkg, sym, ok := unwrapSelector(typeExpr)
		if !ok {
			return
		}
		line := fset.Position(lit.Pos()).Line
		if containsName(netHTTPLocalNames, pkg) {
			switch sym {
			case "Client":
				if !isNetguardDefTests && !hasCompositeKey(lit, "Transport") {
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-http-client-nil-transport",
						File:    relFile,
						Line:    line,
						Message: "http.Client composite literals must set a non-nil SSRF-guarded or netguard Transport",
					})
				}
			case "Transport":
				if !hasCompositeKey(lit, "DialContext") {
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-http-transport-nil-dial",
						File:    relFile,
						Line:    line,
						Message: "http.Transport composite literals must set a non-nil DialContext (SSRFGuard / netguard)",
					})
				}
			}
		}
		if containsName(netLocalNames, pkg) && sym == "Dialer" {
			if !hasCompositeKey(lit, "Control") {
				violations = append(violations, Violation{
					Check:   "floor-guard",
					Rule:    "ban-net-dialer-nil-control",
					File:    relFile,
					Line:    line,
					Message: "net.Dialer composite literals must set a non-nil Control hook (SSRFGuard / netguard.Control)",
				})
			}
		}
		if containsName(tlsLocalNames, pkg) && sym == "Dialer" {
			if !hasCompositeKey(lit, "NetDialer") {
				violations = append(violations, Violation{
					Check:   "floor-guard",
					Rule:    "ban-tls-dialer-nil-netdialer",
					File:    relFile,
					Line:    line,
					Message: "tls.Dialer composite literals must set a non-nil NetDialer (SSRFGuard / netguard.NewDialer)",
				})
			}
		}
	}

	isGuardedValueType := func(expr ast.Expr) (string, bool) {
		// Pointer variable declaration (`var tr *http.Transport`) initializes to nil until assigned;
		// value struct declarations (`var d net.Dialer`) allocate unguarded zero-value instances.
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		if containsName(netHTTPLocalNames, ident.Name) && (sel.Sel.Name == "Client" || sel.Sel.Name == "Transport") {
			return "net/http." + sel.Sel.Name, true
		}
		if containsName(netLocalNames, ident.Name) && sel.Sel.Name == "Dialer" {
			return "net.Dialer", true
		}
		if containsName(tlsLocalNames, ident.Name) && sel.Sel.Name == "Dialer" {
			return "crypto/tls.Dialer", true
		}
		return "", false
	}

	ast.Inspect(fileAST, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			ident, ok := node.X.(*ast.Ident)
			if !ok {
				return true
			}
			if containsName(netHTTPLocalNames, ident.Name) {
				switch node.Sel.Name {
				case "DefaultClient", "DefaultTransport":
					if isNetguardImpl || isNetguardDefTests {
						return true
					}
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-http-default-client",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: fmt.Sprintf("net/http.%s is forbidden outside scoped netguard E3/E4 allowlist (use injected SSRFGuard HTTP client)", node.Sel.Name),
					})
				case "Get", "Post", "PostForm", "Head":
					if isNetguardDefTests {
						return true
					}
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-http-default-client",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: fmt.Sprintf("net/http.%s is forbidden in cmd/, internal/, and tests/ outside E4 negative test (use injected SSRFGuard HTTP client)", node.Sel.Name),
					})
				}
			}
			if containsName(netLocalNames, ident.Name) {
				switch node.Sel.Name {
				case "Dial", "DialTimeout", "DialTCP", "DialUDP", "DialIP":
					if isNetguardDefTests {
						return true
					}
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-unguarded-net-dial",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: fmt.Sprintf("net.%s is forbidden outside scoped netguard E4 negative test (use net.Dialer with Control / SSRFGuard)", node.Sel.Name),
					})
				case "DefaultResolver":
					if isNetguardImpl {
						return true
					}
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-net-default-resolver",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: "net.DefaultResolver mutation/bypass is forbidden outside internal/testkit/netguard/netguard.go (E3)",
					})
				}
			}
			if containsName(tlsLocalNames, ident.Name) {
				switch node.Sel.Name {
				case "Dial", "DialWithDialer":
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-tls-unguarded-dial",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: fmt.Sprintf("crypto/tls.%s is forbidden (use tls.Dialer with SSRFGuard / netguard NetDialer)", node.Sel.Name),
					})
				}
			}
		case *ast.ValueSpec:
			if len(node.Values) == 0 && node.Type != nil {
				if desc, bad := isGuardedValueType(node.Type); bad {
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-unguarded-var-decl",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: fmt.Sprintf("zero-value var declaration of %s bypasses Transport/Control/DialContext floor guard", desc),
					})
				}
			}
		case *ast.CallExpr:
			if fnIdent, ok := node.Fun.(*ast.Ident); ok && fnIdent.Name == "new" && len(node.Args) == 1 {
				if desc, bad := isGuardedValueType(node.Args[0]); bad {
					violations = append(violations, Violation{
						Check:   "floor-guard",
						Rule:    "ban-unguarded-new-alloc",
						File:    relFile,
						Line:    fset.Position(node.Pos()).Line,
						Message: fmt.Sprintf("new(%s) bypasses Transport/Control/DialContext floor guard", desc),
					})
				}
			}
		case *ast.CompositeLit:
			if node.Type != nil {
				checkTypedCompositeLit(node.Type, node)
				var elemType ast.Expr
				switch t := node.Type.(type) {
				case *ast.ArrayType:
					elemType = t.Elt
				case *ast.MapType:
					elemType = t.Value
				}
				if elemType != nil {
					for _, elt := range node.Elts {
						val := elt
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							val = kv.Value
						}
						if innerLit, ok := val.(*ast.CompositeLit); ok && innerLit.Type == nil {
							checkTypedCompositeLit(elemType, innerLit)
						}
					}
				}
			}
		}
		return true
	})

	return violations, nil
}

var copyleftLicenseRe = regexp.MustCompile(`(?i)\b(A?GPL(?:-[0-9.]+)?|SSPL(?:-[0-9.]+)?)\b`)

func checkLicense(rootDir string) ([]Violation, error) {
	var violations []Violation

	licRaw, err := os.ReadFile(filepath.Join(rootDir, "LICENSE"))
	if err != nil {
		violations = append(violations, Violation{
			Check:   "license",
			Rule:    "root-license-missing",
			File:    "LICENSE",
			Message: fmt.Sprintf("missing root LICENSE file: %v", err),
		})
	} else if !strings.Contains(string(licRaw), "Apache License") || !strings.Contains(string(licRaw), "Version 2.0") {
		violations = append(violations, Violation{
			Check:   "license",
			Rule:    "root-license-apache2",
			File:    "LICENSE",
			Message: "root LICENSE must be Apache License, Version 2.0",
		})
	}

	pkgPath := filepath.Join(rootDir, "web", "console", "package.json")
	pkgRaw, err := os.ReadFile(pkgPath)
	if err != nil {
		violations = append(violations, Violation{
			Check:   "license",
			Rule:    "console-package-json-missing",
			File:    "web/console/package.json",
			Message: fmt.Sprintf("missing web/console/package.json: %v", err),
		})
	} else {
		var pkg struct {
			License         string            `json:"license"`
			Type            string            `json:"type"`
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if err := json.Unmarshal(pkgRaw, &pkg); err != nil {
			violations = append(violations, Violation{
				Check:   "license",
				Rule:    "console-package-json-parse",
				File:    "web/console/package.json",
				Message: fmt.Sprintf("invalid JSON in web/console/package.json: %v", err),
			})
		} else {
			if pkg.License != "Apache-2.0" {
				violations = append(violations, Violation{
					Check:   "license",
					Rule:    "console-license-apache2",
					File:    "web/console/package.json",
					Message: fmt.Sprintf("expected license \"Apache-2.0\", got %q (ISS-002)", pkg.License),
				})
			}
			if pkg.Type != "module" {
				violations = append(violations, Violation{
					Check:   "license",
					Rule:    "console-type-module",
					File:    "web/console/package.json",
					Message: fmt.Sprintf("expected type \"module\", got %q (ISS-004)", pkg.Type),
				})
			}
			if pkg.Dependencies["react"] == "" || pkg.Dependencies["react-dom"] == "" {
				violations = append(violations, Violation{
					Check:   "license",
					Rule:    "console-explicit-react-deps",
					File:    "web/console/package.json",
					Message: "dependencies must explicitly declare both \"react\" and \"react-dom\" (ISS-003)",
				})
			}
		}
	}

	lockPath := filepath.Join(rootDir, "web", "console", "package-lock.json")
	lockRaw, lockErr := os.ReadFile(lockPath)
	if lockErr != nil {
		violations = append(violations, Violation{
			Check:   "license",
			Rule:    "missing-console-lockfile",
			File:    "web/console/package-lock.json",
			Message: fmt.Sprintf("missing web/console/package-lock.json: %v", lockErr),
		})
	} else {
		var lockDoc struct {
			Packages map[string]struct {
				License string `json:"license"`
			} `json:"packages"`
		}
		if jsonErr := json.Unmarshal(lockRaw, &lockDoc); jsonErr != nil {
			violations = append(violations, Violation{
				Check:   "license",
				Rule:    "package-lock-parse",
				File:    "web/console/package-lock.json",
				Message: fmt.Sprintf("invalid JSON: %v", jsonErr),
			})
		} else {
			for pkgName, meta := range lockDoc.Packages {
				if pkgName == "" && meta.License != "" && meta.License != "Apache-2.0" {
					violations = append(violations, Violation{
						Check:   "license",
						Rule:    "package-lock-root-license",
						File:    "web/console/package-lock.json",
						Message: fmt.Sprintf("root package-lock entry license must be Apache-2.0, got %q", meta.License),
					})
				}
				if copyleftLicenseRe.MatchString(meta.License) {
					violations = append(violations, Violation{
						Check:   "license",
						Rule:    "no-copyleft-dependency",
						File:    "web/console/package-lock.json",
						Message: fmt.Sprintf("forbidden copyleft license %q on %s", meta.License, pkgName),
					})
				}
			}
		}
	}

	// Explicitly validate .agents/plugin.json as documented allowlist (upstream MIT).
	agentPlugin := filepath.Join(rootDir, ".agents", "plugin.json")
	if raw, err := os.ReadFile(agentPlugin); err == nil {
		var meta struct {
			License string `json:"license"`
		}
		if jsonErr := json.Unmarshal(raw, &meta); jsonErr == nil && copyleftLicenseRe.MatchString(meta.License) {
			violations = append(violations, Violation{
				Check:   "license",
				Rule:    "no-copyleft-tooling",
				File:    ".agents/plugin.json",
				Message: fmt.Sprintf("forbidden copyleft license %q in .agents/plugin.json", meta.License),
			})
		}
	}

	return violations, nil
}

func checkLockfiles(rootDir string) ([]Violation, error) {
	var violations []Violation

	for _, rootLegacy := range []string{"package.json", "package-lock.json", "astryx-themes.js"} {
		if _, err := os.Stat(filepath.Join(rootDir, rootLegacy)); err == nil {
			violations = append(violations, Violation{
				Check:   "lockfiles",
				Rule:    "relocated-root-ui-cleanup",
				File:    rootLegacy,
				Message: fmt.Sprintf("legacy root file %s must be relocated under web/console/", rootLegacy),
			})
		}
	}

	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == ".worktrees" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(rootDir, path)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		switch d.Name() {
		case "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "npm-shrinkwrap.json":
			violations = append(violations, Violation{
				Check:   "lockfiles",
				Rule:    "single-npm-lockfile",
				File:    relSlash,
				Message: "competing JS package-manager lockfile is forbidden (use web/console/package-lock.json only)",
			})
		case "package-lock.json":
			// E5 (TP-IMP-0086): the TypeScript guest SDK is the single
			// scoped secondary-lockfile exception. It must sit beside
			// sdk/ts/package.json and is installed only via
			// `npm ci --ignore-scripts`; yarn/pnpm/bun stay banned.
			if relSlash == "sdk/ts/package-lock.json" {
				// SEC-0086-L1: the E5 path must be a non-symlink regular
				// file (WalkDir entries are Lstat-based) so CI never
				// installs through an opaque symlink target.
				if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
					violations = append(violations, Violation{
						Check:   "lockfiles",
						Rule:    "single-npm-lockfile",
						File:    relSlash,
						Message: "scoped sdk/ts/package-lock.json must be a regular file, not a symlink (E5)",
					})
				}
				if _, serr := os.Stat(filepath.Join(rootDir, "sdk", "ts", "package.json")); serr != nil {
					violations = append(violations, Violation{
						Check:   "lockfiles",
						Rule:    "single-npm-lockfile",
						File:    relSlash,
						Message: "scoped sdk/ts/package-lock.json requires sibling sdk/ts/package.json (E5)",
					})
				}
			} else if relSlash != "web/console/package-lock.json" {
				violations = append(violations, Violation{
					Check:   "lockfiles",
					Rule:    "single-npm-lockfile",
					File:    relSlash,
					Message: "secondary package-lock.json outside web/console/package-lock.json is forbidden (sole exception: sdk/ts/package-lock.json, E5)",
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(filepath.Join(rootDir, "web", "console", "package-lock.json")); err != nil {
		violations = append(violations, Violation{
			Check:   "lockfiles",
			Rule:    "missing-console-lockfile",
			File:    "web/console/package-lock.json",
			Message: "web/console/package-lock.json is required for reproducible npm ci --ignore-scripts",
		})
	}

	return violations, nil
}

var (
	canaryForbiddenToken = "CANARY_FORBIDDEN_" + "CI_KEY"
	pemPrivateKeyRe      = regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |ENCRYPTED |OPENSSH )?PRIVATE KEY-----`)
	liveOrCanaryKeyRe    = regexp.MustCompile(`sk-tp-` + `(?:live|prod|canary)-[A-Za-z0-9_-]{4,}`)
)

func checkCanaryAndSecrets(rootDir string) ([]Violation, error) {
	var violations []Violation

	for _, relRoot := range []string{"cmd", "internal", "scripts", filepath.Join("web", "console")} {
		fullRoot := filepath.Join(rootDir, relRoot)
		if _, err := os.Stat(fullRoot); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(fullRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "dist" || d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Name() == "package-lock.json" {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			relFile, relErr := filepath.Rel(rootDir, path)
			if relErr != nil {
				return relErr
			}
			relFile = filepath.ToSlash(relFile)

			lines := strings.Split(string(raw), "\n")
			for i, line := range lines {
				if strings.Contains(line, canaryForbiddenToken) {
					violations = append(violations, Violation{
						Check:   "canary",
						Rule:    "canary-token-leak",
						File:    relFile,
						Line:    i + 1,
						Message: "forbidden CI canary key literal detected (value redacted)",
					})
				}
				if pemPrivateKeyRe.MatchString(line) || liveOrCanaryKeyRe.MatchString(line) {
					violations = append(violations, Violation{
						Check:   "canary",
						Rule:    "secret-material-detected",
						File:    relFile,
						Line:    i + 1,
						Message: "hardcoded private key, canary secret, or live API key detected (value redacted)",
					})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return violations, nil
}

var (
	vnDiacriticRe      = regexp.MustCompile("[\u00e0-\u00e3\u00e8-\u00ea\u00ec-\u00ed\u00f2-\u00f5\u00f9-\u00fa\u00fd\u0103\u0111\u0129\u0169\u01a1\u01b0\u1ea0-\u1ef9\u00c0-\u00c3\u00c8-\u00ca\u00cc-\u00cd\u00d2-\u00d5\u00d9-\u00da\u00dd\u0102\u0110\u0128\u0168\u01a0\u01af]")
	externalAssetURLRe = regexp.MustCompile(`(?i)https?://(?:fonts\.googleapis\.com|fonts\.gstatic\.com|cdn\.jsdelivr\.net|unpkg\.com|cdnjs\.cloudflare\.com)`)
	legacyOchreHexRe   = regexp.MustCompile(`(?i)#(?:f7f6f2|f3f1eb|f1efe9|b26508|d48312|f0ab35|ebb03d)\b`)
	rootOverflowHackRe = regexp.MustCompile(`(?is)(?:^|[}\s,])(?:html|body)(?:\s*,\s*(?:html|body))*\s*\{[^}]*overflow-x\s*:\s*(?:hidden|clip)`)
)

// checkTdsBoundaries enforces the TP-IMP-0055 TDS quarantine (DOC-13
// §4.1): @astryxdesign/* and astryx-themes imports only inside
// web/console/src/ui/adapters/astryx/**, no raw colors or Astryx
// --color-* variables under pages/shell/patterns/declarative, and the
// Layer-1 token contract stays unlocked with null locked values.
func checkTdsBoundaries(rootDir string) ([]Violation, error) {
	var violations []Violation
	srcRoot := filepath.Join(rootDir, "web", "console", "src")
	adapterDir := filepath.Join(srcRoot, "ui", "adapters", "astryx")
	importSpecRe := regexp.MustCompile("(?:from|import|require|@import)[^'\"`]*['\"`]([^'\"`]+)['\"`]")
	rawColorRe := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(?:rgb|hsl|oklch)\(|--color-[a-z0-9-]+`)
	gatedDirs := []string{
		filepath.Join(srcRoot, "pages"),
		filepath.Join(srcRoot, "shell"),
		filepath.Join(srcRoot, "ui", "patterns"),
		filepath.Join(srcRoot, "ui", "declarative"),
	}
	if _, err := os.Stat(srcRoot); err != nil {
		return []Violation{{
			Check:   "tds-boundaries",
			Rule:    "console-src-missing",
			File:    "web/console/src",
			Message: fmt.Sprintf("console src missing: %v", err),
		}}, nil
	}
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if ext != ".ts" && ext != ".tsx" && ext != ".js" && ext != ".jsx" && ext != ".mts" && ext != ".mjs" && ext != ".cts" && ext != ".cjs" && ext != ".css" && ext != ".json" {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		text := string(raw)
		rel, relErr := filepath.Rel(rootDir, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		inAdapter := strings.HasPrefix(path, adapterDir+string(filepath.Separator))
		if ext == ".json" {
			if !inAdapter && strings.Contains(text, "@astryxdesign/") {
				violations = append(violations, Violation{
					Check:   "tds-boundaries",
					Rule:    "astryx-json-descriptor-leakage",
					File:    rel,
					Message: "Astryx package reference in JSON descriptor (tanpopo.ui.v1 leakage)",
				})
			}
			return nil
		}
		gated := false
		for _, dir := range gatedDirs {
			if strings.HasPrefix(path, dir+string(filepath.Separator)) {
				gated = true
				break
			}
		}
		// The historical src/astryx-themes.ts shim re-exports the adapter
		// module for the locked W5B-BOUNDARY validator rule. It is exempt
		// only from the `astryx-themes` specifier check; an
		// `@astryxdesign/*` specifier inside it still fails closed.
		isThemeShim := rel == "web/console/src/astryx-themes.ts"
		if !inAdapter {
			for _, m := range importSpecRe.FindAllStringSubmatch(text, -1) {
				spec := m[1]
				if strings.HasPrefix(spec, "@astryxdesign/") || (!isThemeShim && strings.Contains(spec, "astryx-themes")) {
					violations = append(violations, Violation{
						Check:   "tds-boundaries",
						Rule:    "astryx-import-outside-quarantine",
						File:    rel,
						Message: fmt.Sprintf("quarantined import %q outside ui/adapters/astryx/", spec),
					})
					continue
				}
				if gated && tdsResolvesIntoAdapter(spec, path, adapterDir) {
					violations = append(violations, Violation{
						Check:   "tds-boundaries",
						Rule:    "direct-adapter-import",
						File:    rel,
						Message: fmt.Sprintf("direct adapter import %q from gated dir; consume Layers 1-3 instead", spec),
					})
				}
			}
		}
		if gated {
			for i, line := range strings.Split(text, "\n") {
				if rawColorRe.MatchString(line) {
					violations = append(violations, Violation{
						Check:   "tds-boundaries",
						Rule:    "raw-color-in-gated-dir",
						File:    rel,
						Line:    i + 1,
						Message: "raw color or Astryx --color-* variable; use --tp-* tokens",
					})
				}
			}
		}
		return nil
	})
	if err != nil {
		return violations, err
	}
	contractRel := "web/console/src/ui/tokens/tds-tokens.contract.json"
	contractRaw, contractErr := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(contractRel)))
	if contractErr != nil {
		violations = append(violations, Violation{
			Check:   "tds-boundaries",
			Rule:    "token-contract-missing",
			File:    contractRel,
			Message: fmt.Sprintf("missing Layer-1 token contract: %v", contractErr),
		})
	} else {
		contractText := string(contractRaw)
		if !regexp.MustCompile(`"visual_identity_locked"\s*:\s*false`).MatchString(contractText) {
			violations = append(violations, Violation{
				Check:   "tds-boundaries",
				Rule:    "visual-identity-locked",
				File:    contractRel,
				Message: "visual_identity_locked must be false until W5B",
			})
		}
		lockedNonNull := false
		for _, key := range []string{`"locked_visual_value"`, `"locked_font_family"`} {
			for _, loc := range regexp.MustCompile(regexp.QuoteMeta(key)+`\s*:\s*`).FindAllStringIndex(contractText, -1) {
				if !strings.HasPrefix(contractText[loc[1]:], "null") {
					lockedNonNull = true
				}
			}
		}
		if lockedNonNull {
			violations = append(violations, Violation{
				Check:   "tds-boundaries",
				Rule:    "locked-visual-value",
				File:    contractRel,
				Message: "every locked_visual_value/locked_font_family must be null until W5B",
			})
		}
	}
	return violations, nil
}

// tdsResolvesIntoAdapter reports whether a module specifier resolves into
// the Astryx adapter quarantine directory (relative specifiers resolved
// against the importing file; any specifier containing the adapter path
// segment counts, covering alias-style imports).
func tdsResolvesIntoAdapter(spec, fromPath, adapterDir string) bool {
	if strings.Contains(filepath.ToSlash(spec), "ui/adapters/astryx") {
		return true
	}
	if !strings.HasPrefix(spec, ".") {
		return false
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(fromPath), spec))
	return resolved == adapterDir || strings.HasPrefix(resolved, adapterDir+string(filepath.Separator))
}

func checkUILayout(rootDir string) ([]Violation, error) {
	var violations []Violation

	tokensPath := filepath.Join(rootDir, "web", "console", "src", "styles", "tokens.css")
	tokensRaw, err := os.ReadFile(tokensPath)
	if err != nil {
		violations = append(violations, Violation{
			Check:   "ui-layout",
			Rule:    "design-tokens-missing",
			File:    "web/console/src/styles/tokens.css",
			Message: fmt.Sprintf("missing Tanpopo Console design tokens stylesheet: %v", err),
		})
	} else {
		s := string(tokensRaw)
		if !strings.Contains(s, "--tp-bg-canvas") || !strings.Contains(s, "--tp-ink-primary") {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "design-tokens-incomplete",
				File:    "web/console/src/styles/tokens.css",
				Message: "web/console/src/styles/tokens.css must define Astryx Neutral bridge tokens (--tp-bg-canvas, --tp-ink-primary)",
			})
		}
		if strings.Contains(s, "\r\n") {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "tokens-must-be-lf",
				File:    "web/console/src/styles/tokens.css",
				Message: "web/console/src/styles/tokens.css must use LF line endings",
			})
		}
	}

	themesPath := filepath.Join(rootDir, "web", "console", "src", "ui", "adapters", "astryx", "astryx-themes.ts")
	themesRaw, themesErr := os.ReadFile(themesPath)
	if themesErr != nil {
		violations = append(violations, Violation{
			Check:   "ui-layout",
			Rule:    "astryx-neutral-theme-record",
			File:    "web/console/src/ui/adapters/astryx/astryx-themes.ts",
			Message: fmt.Sprintf("missing CLI-generated Astryx Neutral theme module: %v (DEC-087)", themesErr),
		})
	} else {
		ts := string(themesRaw)
		if strings.Contains(ts, "\r\n") {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "astryx-themes-must-be-lf",
				File:    "web/console/src/ui/adapters/astryx/astryx-themes.ts",
				Message: "web/console/src/ui/adapters/astryx/astryx-themes.ts must use LF line endings",
			})
		}
		if !strings.Contains(ts, "@astryxdesign/theme-neutral") || !strings.Contains(ts, "defaultThemeSlug") || (!strings.Contains(ts, `"neutral"`) && !strings.Contains(ts, `'neutral'`)) {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "astryx-neutral-theme-record",
				File:    "web/console/src/ui/adapters/astryx/astryx-themes.ts",
				Message: "web/console/src/ui/adapters/astryx/astryx-themes.ts must register @astryxdesign/theme-neutral with defaultThemeSlug = \"neutral\" (DEC-087)",
			})
		}
	}

	pkgPath := filepath.Join(rootDir, "web", "console", "package.json")
	if pkgRaw, pkgErr := os.ReadFile(pkgPath); pkgErr == nil {
		pkgStr := string(pkgRaw)
		if !strings.Contains(pkgStr, `"@astryxdesign/core"`) || !strings.Contains(pkgStr, `"@astryxdesign/theme-neutral"`) {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "astryx-neutral-deps",
				File:    "web/console/package.json",
				Message: "web/console/package.json must declare @astryxdesign/core and @astryxdesign/theme-neutral (ADR-0007 / DEC-087)",
			})
		}
	}

	indexPath := filepath.Join(rootDir, "web", "console", "index.html")
	if indexRaw, idxErr := os.ReadFile(indexPath); idxErr == nil {
		if externalAssetURLRe.Match(indexRaw) {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "air-gap-no-external-assets",
				File:    "web/console/index.html",
				Message: "external CDN or font URLs are forbidden in web/console/index.html (air-gap / CR-10)",
			})
		}
	}

	srcDir := filepath.Join(rootDir, "web", "console", "src")
	if _, err := os.Stat(srcDir); os.IsNotExist(err) {
		violations = append(violations, Violation{
			Check:   "ui-layout",
			Rule:    "console-src-missing",
			File:    "web/console/src",
			Message: "web/console/src directory must exist",
		})
		return violations, nil
	}

	err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(rootDir, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)

		if strings.HasSuffix(strings.ToLower(d.Name()), ".css") && rootOverflowHackRe.MatchString(text) {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "no-root-overflow-x-hidden",
				File:    rel,
				Message: "overflow-x: hidden/clip on html or body is forbidden; fix horizontal overflow at the layout source (DEC-086)",
			})
		}

		lines := strings.Split(text, "\n")
		allowLocalizedText := strings.HasPrefix(rel, "web/console/src/i18n/locales/") ||
			rel == "web/console/src/i18n/locales.ts" ||
			rel == "web/console/src/i18n/i18n.test.tsx"
		for i, line := range lines {
			if !allowLocalizedText && vnDiacriticRe.MatchString(line) {
				violations = append(violations, Violation{
					Check:   "ui-layout",
					Rule:    "english-ui-copy",
					File:    rel,
					Line:    i + 1,
					Message: "hardcoded Vietnamese text found outside i18n locale catalogs in web/console/src (ISS-008)",
				})
			}
			if externalAssetURLRe.MatchString(line) {
				violations = append(violations, Violation{
					Check:   "ui-layout",
					Rule:    "air-gap-no-external-assets",
					File:    rel,
					Line:    i + 1,
					Message: "external CDN or font URLs are forbidden in web/console/src (air-gap / CR-10)",
				})
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".css") && legacyOchreHexRe.MatchString(line) {
				violations = append(violations, Violation{
					Check:   "ui-layout",
					Rule:    "no-legacy-ochre-palette",
					File:    rel,
					Line:    i + 1,
					Message: "retired warm beige/ochre hex color found in CSS; use Astryx Neutral tokens (DEC-087)",
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	i18nViolations := checkI18nCatalogIntegrity(rootDir)
	violations = append(violations, i18nViolations...)

	return violations, nil
}

var i18nPlaceholderRe = regexp.MustCompile(`\{\{[a-zA-Z0-9_]+\}\}`)

func checkI18nCatalogIntegrity(rootDir string) []Violation {
	locales := []string{
		"zh-Hans", "zh-Hant", "de", "en", "es", "fr", "id", "it",
		"ja", "ko", "pt", "ru", "th", "tr", "vi",
	}
	var violations []Violation

	validateDir := func(relDir string) {
		enPath := filepath.Join(rootDir, filepath.FromSlash(relDir), "en.json")
		enRaw, err := os.ReadFile(enPath)
		if err != nil {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "i18n-catalog-parity",
				File:    relDir + "/en.json",
				Message: fmt.Sprintf("missing English source catalog: %v", err),
			})
			return
		}
		var enMap map[string]string
		if err := json.Unmarshal(enRaw, &enMap); err != nil {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "i18n-catalog-parity",
				File:    relDir + "/en.json",
				Message: fmt.Sprintf("invalid JSON in English source catalog: %v", err),
			})
			return
		}

		for _, loc := range locales {
			relFile := relDir + "/" + loc + ".json"
			raw, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(relFile)))
			if err != nil {
				violations = append(violations, Violation{
					Check:   "ui-layout",
					Rule:    "i18n-catalog-parity",
					File:    relFile,
					Message: fmt.Sprintf("missing locale catalog: %v", err),
				})
				continue
			}
			var locMap map[string]string
			if err := json.Unmarshal(raw, &locMap); err != nil {
				violations = append(violations, Violation{
					Check:   "ui-layout",
					Rule:    "i18n-catalog-parity",
					File:    relFile,
					Message: fmt.Sprintf("invalid JSON in locale catalog: %v", err),
				})
				continue
			}
			for key, enVal := range enMap {
				val, ok := locMap[key]
				if !ok || strings.TrimSpace(val) == "" {
					violations = append(violations, Violation{
						Check:   "ui-layout",
						Rule:    "i18n-catalog-parity",
						File:    relFile,
						Message: fmt.Sprintf("missing or empty translation key %q", key),
					})
					continue
				}
				enPH := i18nPlaceholderRe.FindAllString(enVal, -1)
				locPH := i18nPlaceholderRe.FindAllString(val, -1)
				sort.Strings(enPH)
				sort.Strings(locPH)
				if strings.Join(enPH, ",") != strings.Join(locPH, ",") {
					violations = append(violations, Violation{
						Check:   "ui-layout",
						Rule:    "i18n-catalog-parity",
						File:    relFile,
						Message: fmt.Sprintf("placeholder mismatch for key %q: got %v want %v", key, locPH, enPH),
					})
				}
			}
			for key := range locMap {
				if _, ok := enMap[key]; !ok {
					violations = append(violations, Violation{
						Check:   "ui-layout",
						Rule:    "i18n-catalog-parity",
						File:    relFile,
						Message: fmt.Sprintf("extra translation key %q not in en.json", key),
					})
				}
			}
		}
	}

	validateDir("web/console/src/i18n/locales")
	validateDir("internal/pkg/i18n/locales")

	for _, loc := range locales {
		relGuide := "docs/guides/" + loc + "/user-guide.md"
		raw, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(relGuide)))
		if err != nil || len(strings.TrimSpace(string(raw))) < 200 {
			violations = append(violations, Violation{
				Check:   "ui-layout",
				Rule:    "i18n-user-guide",
				File:    relGuide,
				Message: "missing or incomplete localized user guide",
			})
		}
	}

	return violations
}

// --- TP-IMP-0051: --db-parity activation (FND-011) ---
//
// The gate is LIVE on the SQLite engine: the full db/migrations/sqlite chain
// executes on in-memory modernc.org/sqlite and its ordered table/column
// inventory must equal (a) the executed db/spec-check/sqlite_schema.sql
// fixture inventory and (b) the parsed db/spec-check/postgres_schema.sql
// fixture inventory, exactly 130 tables / 1,786 columns on both sides
// (TP-IMP-0068 adds route_policies.routing_config_json).
// PostgreSQL execution of the PG chain is proven live in CI Stage 2
// (internal/storage/postgres tp0051 tests); Stage 0 has no PG service, so
// the PG side is verified by ordered parsing of the canonical fixture,
// which the PG live tests in turn pin against information_schema.

const (
	dbParityWantTables = 130
	dbParityWantCols   = 1786
)

func checkDBParity(rootDir string) ([]Violation, error) {
	violations := []Violation{}
	add := func(file, format string, args ...any) {
		violations = append(violations, Violation{
			Check:   "db-parity",
			Rule:    "schema-parity",
			File:    file,
			Message: fmt.Sprintf(format, args...),
		})
	}

	pgPath := filepath.Join(rootDir, "db", "spec-check", "postgres_schema.sql")
	pgRaw, err := os.ReadFile(pgPath)
	if err != nil {
		return nil, fmt.Errorf("db-parity: read postgres_schema.sql: %w", err)
	}
	pgInv := parseDBParityPGColumns(string(pgRaw))
	if len(pgInv) != dbParityWantTables {
		add("db/spec-check/postgres_schema.sql", "parsed %d base tables, want %d", len(pgInv), dbParityWantTables)
	}

	chainInv, err := dbParitySQLiteChainInventory(rootDir)
	if err != nil {
		return nil, fmt.Errorf("db-parity: live sqlite migration chain: %w", err)
	}
	fixtureInv, err := dbParitySQLiteFixtureInventory(rootDir)
	if err != nil {
		return nil, fmt.Errorf("db-parity: live sqlite spec-check fixture: %w", err)
	}

	if msg := dbParityDiff(chainInv, fixtureInv); msg != "" {
		add("db/spec-check/sqlite_schema.sql", "fixture inventory differs from live migration chain: %s", msg)
	}
	if len(chainInv) != dbParityWantTables {
		add("db/migrations/sqlite", "migration chain produced %d tables, want %d", len(chainInv), dbParityWantTables)
	}
	total := 0
	for _, cols := range chainInv {
		total += len(cols)
	}
	if total != dbParityWantCols {
		add("db/migrations/sqlite", "migration chain produced %d columns, want %d", total, dbParityWantCols)
	}
	if msg := dbParityDiff(chainInv, pgInv); msg != "" {
		add("db/spec-check/postgres_schema.sql", "postgres fixture inventory differs from live migration chain: %s", msg)
	}
	return violations, nil
}

func dbParityDiff(a, b map[string][]string) string {
	if len(a) != len(b) {
		return fmt.Sprintf("table counts %d vs %d", len(a), len(b))
	}
	names := make([]string, 0, len(a))
	for n := range a {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		bc, ok := b[n]
		if !ok {
			return fmt.Sprintf("table %s missing on other side", n)
		}
		ac := a[n]
		if len(ac) != len(bc) {
			return fmt.Sprintf("table %s has %d columns vs %d", n, len(ac), len(bc))
		}
		for i := range ac {
			if ac[i] != bc[i] {
				return fmt.Sprintf("table %s column %d: %q vs %q (ordered)", n, i, ac[i], bc[i])
			}
		}
	}
	return ""
}

func dbParityOpenSQLite() (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func dbParitySQLiteChainInventory(rootDir string) (map[string][]string, error) {
	dir := filepath.Join(rootDir, "db", "migrations", "sqlite")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations dir: %w", err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) > 4 && name[:1] >= "0" && name[:1] <= "9" && strings.HasSuffix(name, ".sql") {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no numbered migrations found in %s", dir)
	}
	db, err := dbParityOpenSQLite()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF;`); err != nil {
		return nil, err
	}
	for _, name := range files {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if _, err := db.Exec(string(raw)); err != nil {
			return nil, fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return dbParityInventory(db)
}

func dbParitySQLiteFixtureInventory(rootDir string) (map[string][]string, error) {
	raw, err := os.ReadFile(filepath.Join(rootDir, "db", "spec-check", "sqlite_schema.sql"))
	if err != nil {
		return nil, fmt.Errorf("read sqlite_schema.sql: %w", err)
	}
	db, err := dbParityOpenSQLite()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err := db.Exec(string(raw)); err != nil {
		return nil, fmt.Errorf("execute sqlite_schema.sql: %w", err)
	}
	return dbParityInventory(db)
}

func dbParityInventory(db *sql.DB) (map[string][]string, error) {
	out := map[string][]string{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, tbl := range tables {
		crows, err := db.Query(`PRAGMA table_info("` + tbl + `")`)
		if err != nil {
			return nil, err
		}
		var cols []string
		for crows.Next() {
			var cid, notNull, pk int
			var name, typ string
			var dflt sql.NullString
			if err := crows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				crows.Close()
				return nil, err
			}
			cols = append(cols, name)
		}
		crows.Close()
		if err := crows.Err(); err != nil {
			return nil, err
		}
		out[tbl] = cols
	}
	return out, nil
}

func dbParityIsPartitionChild(name string) bool {
	if strings.HasSuffix(name, "_default") {
		return true
	}
	if len(name) > 8 {
		suffix := name[len(name)-8:]
		if suffix[0] == '_' && suffix[5] == '_' {
			isDigits := func(s string) bool {
				for _, c := range s {
					if c < '0' || c > '9' {
						return false
					}
				}
				return true
			}
			return isDigits(suffix[1:5]) && isDigits(suffix[6:8])
		}
	}
	return false
}

// parseDBParityPGColumns extracts ordered column names per base table from
// CREATE TABLE tanpopo.<name> blocks in the PostgreSQL spec-check fixture.
func parseDBParityPGColumns(pgSQL string) map[string][]string {
	out := map[string][]string{}
	const marker = "CREATE TABLE tanpopo."
	for idx := 0; idx < len(pgSQL); {
		m := strings.Index(pgSQL[idx:], marker)
		if m < 0 {
			break
		}
		start := idx + m
		rest := pgSQL[start:]
		after := rest[len(marker):]
		nameEnd := len(after)
		for i, c := range after {
			if c == ' ' || c == '(' || c == '\n' || c == '\t' {
				nameEnd = i
				break
			}
		}
		name := after[:nameEnd]
		open := strings.Index(rest, "(")
		if dbParityIsPartitionChild(name) || open < 0 {
			idx = start + len(marker) + len(name)
			continue
		}
		body, consumed := dbParityBalancedBody(rest[open:])
		if consumed < 0 {
			break
		}
		var cols []string
		for _, part := range dbParitySplitTopLevelCommas(body) {
			fields := strings.Fields(strings.TrimSpace(part))
			if len(fields) == 0 {
				continue
			}
			head := strings.Trim(fields[0], `"`)
			switch strings.ToUpper(head) {
			case "PRIMARY", "UNIQUE", "CHECK", "CONSTRAINT", "FOREIGN", "EXCLUDE", "LIKE":
				continue
			}
			cols = append(cols, head)
		}
		out[name] = cols
		idx = start + open + consumed
	}
	return out
}

func dbParityBalancedBody(s string) (string, int) {
	depth := 0
	inString := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if c == '\'' {
				inString = false
			}
			continue
		}
		switch c {
		case '\'':
			inString = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[1:i], i + 1
			}
		}
	}
	return "", -1
}

func dbParitySplitTopLevelCommas(body string) []string {
	var parts []string
	depth := 0
	inString := false
	start := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inString {
			if c == '\'' {
				inString = false
			}
			continue
		}
		switch c {
		case '\'':
			inString = true
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, body[start:i])
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(body[start:]) != "" {
		parts = append(parts, body[start:])
	}
	return parts
}
