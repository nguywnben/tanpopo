// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedCleanRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	writeTestFile(t, root, "go.mod", "module github.com/nguywnben/tanpopo\n\ngo 1.24.0\n")
	writeTestFile(t, root, "LICENSE", "                                 Apache License\n                           Version 2.0, January 2004\n")
	writeTestFile(t, root, "cmd/tanpopo/main.go", "package main\nfunc main() {}\n")
	writeTestFile(t, root, "internal/pkg/id.go", "package pkg\n")
	writeTestFile(t, root, "internal/storage/port/store.go", "package port\n")
	writeTestFile(t, root, "internal/storage/sqlite/db.go", "package sqlite\nimport _ \"github.com/nguywnben/tanpopo/internal/storage/port\"\n")
	writeTestFile(t, root, "internal/security/vault/vault.go", "package vault\nimport _ \"github.com/nguywnben/tanpopo/internal/storage/port\"\n")
	writeTestFile(t, root, "web/console/package.json", `{
  "name": "tanpopo-console",
  "version": "0.3.0",
  "license": "Apache-2.0",
  "type": "module",
  "dependencies": {
    "@astryxdesign/core": "0.7.16",
    "@astryxdesign/theme-neutral": "0.7.16",
    "lucide-react": "^0.544.0",
    "react": "^19.3.1",
    "react-dom": "^19.3.1"
  }
}`)
	writeTestFile(t, root, "web/console/package-lock.json", `{"name":"tanpopo-console","lockfileVersion":3,"packages":{"":{"license":"Apache-2.0"},"node_modules/react":{"license":"MIT"}}}`)
	writeTestFile(t, root, "web/console/src/astryx-themes.ts", "import neutral from \"@astryxdesign/theme-neutral/built\";\nexport const themes = { neutral } as const;\nexport type ThemeSlug = keyof typeof themes;\nexport const defaultThemeSlug: ThemeSlug = \"neutral\";\n")
	writeTestFile(t, root, "web/console/src/styles/tokens.css", ":root {\n  --tp-bg-canvas: var(--color-background-body);\n  --tp-ink-primary: var(--color-text-primary);\n}\n")
	writeTestFile(t, root, "web/console/src/App.tsx", "export function App() { return null; }\n")
	return root
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func assertViolationsContainRule(t *testing.T, root string, opts checkOptions, wantRule string) {
	t.Helper()
	opts.rootDir = root
	violations, err := runChecks(opts)
	if err != nil {
		t.Fatalf("unexpected execution error: %v", err)
	}
	for _, v := range violations {
		if v.Rule == wantRule {
			return
		}
	}
	t.Fatalf("expected violation rule %q, got %v", wantRule, violations)
}

func TestFloorGuardRejectsAllNegativeFixtures(t *testing.T) {
	cases := []struct {
		name     string
		relPath  string
		content  string
		wantRule string
	}{
		{
			name:     "ts-ignore directive",
			relPath:  "web/console/src/bad.ts",
			content:  "// @" + "ts-ignore\nconst x: number = 'bad' as unknown as number;\n",
			wantRule: "no-ts-ignore",
		},
		{
			name:     "eslint disable directive",
			relPath:  "web/console/src/bad.tsx",
			content:  "/* eslint-" + "disable */\nexport const x = 1;\n",
			wantRule: "no-eslint-biome-disable",
		},
		{
			name:     "nolint gosec directive",
			relPath:  "internal/pkg/unsafe.go",
			content:  "package pkg\nfunc f() {} // " + "nolint:errcheck,gosec\n",
			wantRule: "no-gosec-nolint",
		},
		{
			name:     "bare nolint directive",
			relPath:  "internal/pkg/unsafe2.go",
			content:  "package pkg\nfunc f() {} // " + "nolint\n",
			wantRule: "no-gosec-nolint",
		},
		{
			name:     "gitleaks allow directive",
			relPath:  "internal/pkg/leak.go",
			content:  "package pkg\nvar k = \"x\" // gitleaks:" + "allow\n",
			wantRule: "no-sec-allow",
		},
		{
			name:     "unticketed t.Skip call",
			relPath:  "internal/pkg/flaky_test.go",
			content:  "package pkg\nimport \"testing\"\nfunc TestX(t *testing.T) { t." + "Skip(\"later\") }\n",
			wantRule: "no-test-skip",
		},
		{
			name:     "benchmark b.SkipNow call",
			relPath:  "internal/pkg/bench_test.go",
			content:  "package pkg\nimport \"testing\"\nfunc BenchmarkX(b *testing.B) { b." + "SkipNow() }\n",
			wantRule: "no-test-skip",
		},
		{
			name:     "http.DefaultClient usage",
			relPath:  "internal/security/vault/client.go",
			content:  "package vault\nimport \"net/http\"\nfunc f() any { return http.Default" + "Client }\n",
			wantRule: "ban-http-default-client",
		},
		{
			name:     "aliased net/http Get call",
			relPath:  "cmd/tanpopo/net.go",
			content:  "package main\nimport h \"net/http\"\nfunc g() { _, _ = h.Ge" + "t(\"http://example.com\") }\n",
			wantRule: "ban-http-default-client",
		},
		{
			name:     "dot import net/http",
			relPath:  "internal/security/vault/dothttp.go",
			content:  "package vault\nimport . \"net/http\"\nfunc g() { _, _ = Get(\"http://169.254.169.254\") }\n",
			wantRule: "ban-http-dot-import",
		},
		{
			name:     "http.Client literal without Transport",
			relPath:  "internal/security/vault/emptyclient.go",
			content:  "package vault\nimport \"net/http\"\nfunc c() *http.Client { return &http.Client{} }\n",
			wantRule: "ban-http-client-nil-transport",
		},
		{
			name:     "http.Transport literal without DialContext",
			relPath:  "internal/provider/tr.go",
			content:  "package provider\nimport \"net/http\"\nfunc tr() *http.Transport { return &http.Transport{} }\n",
			wantRule: "ban-http-transport-nil-dial",
		},
		{
			name:     "bare net.Dial call in internal",
			relPath:  "internal/provider/rawdial.go",
			content:  "package provider\nimport \"net\"\nfunc d() { _, _ = net.Dial(\"udp\", \"8.8.8.8:53\") }\n",
			wantRule: "ban-unguarded-net-dial",
		},
		{
			name:     "dot import net",
			relPath:  "internal/provider/dotnet.go",
			content:  "package provider\nimport . \"net\"\nfunc d() { _, _ = Dial(\"tcp\", \"1.1.1.1:443\") }\n",
			wantRule: "ban-net-dot-import",
		},
		{
			name:     "net.Dialer literal without Control",
			relPath:  "internal/extension/dialer.go",
			content:  "package extension\nimport \"net\"\nfunc d() *net.Dialer { return &net.Dialer{} }\n",
			wantRule: "ban-net-dialer-nil-control",
		},
		{
			name:     "net.DefaultResolver mutation outside netguard.go",
			relPath:  "internal/testkit/fakellm/bad.go",
			content:  "package fakellm\nimport \"net\"\nfunc r() { net.DefaultResolver = &net.Resolver{} }\n",
			wantRule: "ban-net-default-resolver",
		},
		{
			name:     "http.Get forbidden inside netguard.go",
			relPath:  "internal/testkit/netguard/netguard.go",
			content:  "package netguard\nimport \"net/http\"\nfunc bad() { _, _ = http.Ge" + "t(\"https://example.com\") }\n",
			wantRule: "ban-http-default-client",
		},
		{
			name:     "http.DefaultTransport forbidden in tests/ package",
			relPath:  "tests/hermetic/leak_test.go",
			content:  "package hermetic_test\nimport \"net/http\"\nvar _ = http.Default" + "Transport\n",
			wantRule: "ban-http-default-client",
		},
		{
			name:     "explicit nil Transport in http.Client",
			relPath:  "internal/provider/niltr.go",
			content:  "package provider\nimport \"net/http\"\nfunc c() *http.Client { return &http.Client{Transport: nil} }\n",
			wantRule: "ban-http-client-nil-transport",
		},
		{
			name:     "explicit typed nil Control in net.Dialer",
			relPath:  "internal/provider/nildial.go",
			content:  "package provider\nimport \"net\"\nfunc d() *net.Dialer { return &net.Dialer{Control: (func(string, string, any) error)(nil)} }\n",
			wantRule: "ban-net-dialer-nil-control",
		},
		{
			name:     "zero-value var net.Dialer declaration",
			relPath:  "internal/provider/vardial.go",
			content:  "package provider\nimport \"net\"\nfunc d() { var x net.Dialer; _ = x }\n",
			wantRule: "ban-unguarded-var-decl",
		},
		{
			name:     "new(http.Client) allocation",
			relPath:  "internal/provider/newcli.go",
			content:  "package provider\nimport \"net/http\"\nfunc c() *http.Client { return new(http.Client) }\n",
			wantRule: "ban-unguarded-new-alloc",
		},
		{
			name:     "elided slice element literal []net.Dialer{{}}",
			relPath:  "internal/provider/slicedial.go",
			content:  "package provider\nimport \"net\"\nvar ds = []net.Dialer{{}}\n",
			wantRule: "ban-net-dialer-nil-control",
		},
		{
			name:     "elided map element literal map[string]*http.Transport",
			relPath:  "internal/provider/maptr.go",
			content:  "package provider\nimport \"net/http\"\nvar ts = map[string]*http.Transport{\"a\": {}}\n",
			wantRule: "ban-http-transport-nil-dial",
		},
		{
			name:     "crypto/tls.Dial call forbidden",
			relPath:  "internal/provider/tlsdial.go",
			content:  "package provider\nimport \"crypto/tls\"\nfunc d() { _, _ = tls.Dial(\"tcp\", \"1.1.1.1:443\", nil) }\n",
			wantRule: "ban-tls-unguarded-dial",
		},
		{
			name:     "crypto/tls.Dialer without NetDialer",
			relPath:  "internal/provider/tlsdialer.go",
			content:  "package provider\nimport \"crypto/tls\"\nvar d = &tls.Dialer{}\n",
			wantRule: "ban-tls-dialer-nil-netdialer",
		},
		{
			name:     "multiline empty catch block",
			relPath:  "web/console/src/err.mts",
			content:  "export function f() {\n  try {\n    return 1;\n  } ca" + "tch (e) {\n  }\n}\n",
			wantRule: "no-stubs-or-empty-catch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := seedCleanRepo(t)
			writeTestFile(t, root, tc.relPath, tc.content)
			assertViolationsContainRule(t, root, checkOptions{floorGuard: true}, tc.wantRule)
		})
	}

	t.Run("allows strictly scoped netguard E3/E4 exceptions only", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/testkit/netguard/netguard.go",
			"package netguard\nimport (\n\t\"net\"\n\t\"net/http\"\n)\nfunc initGuard() {\n\t_ = http.Default"+"Transport\n\t_ = http.Default"+"Client\n\t_ = net.DefaultResolver\n}\n")
		writeTestFile(t, root, "internal/testkit/netguard/netguard_default_test.go",
			"package netguard\nimport (\n\t\"net\"\n\t\"net/http\"\n\t\"testing\"\n)\nfunc TestNeg(t *testing.T) {\n\t_, _ = http.Ge"+"t(\"https://api.openai.com/v1/models\")\n\t_, _ = (&http.Client{}).Do(nil)\n\t_, _ = net.Dial(\"udp\", \"8.8.8.8:53\")\n}\n")
		violations, err := runChecks(checkOptions{rootDir: root, floorGuard: true})
		if err != nil {
			t.Fatalf("unexpected check error: %v", err)
		}
		if len(violations) != 0 {
			t.Fatalf("expected 0 floor-guard violations on scoped E3/E4 files, got %v", violations)
		}
	})
}

func TestDAGRejectsCyclesLayerInversionsAndBannedImports(t *testing.T) {
	t.Run("rejects layer inversion storage importing security", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/storage/sqlite/bad.go",
			"package sqlite\nimport _ \"github.com/nguywnben/tanpopo/internal/security/vault\"\n")
		assertViolationsContainRule(t, root, checkOptions{dag: true}, "dag-layer-violation")
	})

	t.Run("rejects import cycle", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/iam/iam.go",
			"package iam\nimport _ \"github.com/nguywnben/tanpopo/internal/policy\"\n")
		writeTestFile(t, root, "internal/policy/policy.go",
			"package policy\nimport _ \"github.com/nguywnben/tanpopo/internal/iam\"\n")
		assertViolationsContainRule(t, root, checkOptions{dag: true}, "import-cycle")
	})

	t.Run("rejects unregistered internal package", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/rogue/x.go", "package rogue\n")
		assertViolationsContainRule(t, root, checkOptions{dag: true}, "unregistered-internal-package")
	})

	t.Run("rejects importing tools/spikes module", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/ingress/bad.go",
			"package ingress\nimport _ \"github.com/nguywnben/tanpopo-spikes\"\n")
		assertViolationsContainRule(t, root, checkOptions{dag: true}, "ban-tools-spikes-import")
	})

	t.Run("rejects non-test production import of internal/testkit", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/testkit/fake.go", "package testkit\n")
		writeTestFile(t, root, "internal/admin/bad.go",
			"package admin\nimport _ \"github.com/nguywnben/tanpopo/internal/testkit\"\n")
		assertViolationsContainRule(t, root, checkOptions{dag: true}, "ban-prod-testkit-import")
	})

	t.Run("allows test files to import internal/testkit", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "internal/testkit/fake.go", "package testkit\n")
		writeTestFile(t, root, "internal/admin/ok_test.go",
			"package admin\nimport _ \"github.com/nguywnben/tanpopo/internal/testkit\"\n")
		v, err := runChecks(checkOptions{rootDir: root, dag: true})
		if err != nil || len(v) != 0 {
			t.Fatalf("expected 0 DAG violations for _test.go importing testkit, got err=%v v=%v", err, v)
		}
	})
}

func TestLicenseLockfilesUILayoutAndCanary(t *testing.T) {
	t.Run("rejects GPL dependency in package-lock", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "web/console/package-lock.json",
			`{"packages":{"":{"license":"Apache-2.0"},"node_modules/evil":{"license":"GPL-3.0"}}}`)
		assertViolationsContainRule(t, root, checkOptions{license: true}, "no-copyleft-dependency")
	})

	t.Run("rejects competing yarn.lock", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "web/console/yarn.lock", "# yarn lockfile\n")
		assertViolationsContainRule(t, root, checkOptions{lockfiles: true}, "single-npm-lockfile")
	})

	t.Run("allows scoped sdk/ts lockfile (E5) but still rejects other secondary lockfiles", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "sdk/ts/package.json", `{"name":"@tanpopo/sdk-ts","license":"Apache-2.0"}`)
		writeTestFile(t, root, "sdk/ts/package-lock.json", `{"name":"@tanpopo/sdk-ts","lockfileVersion":3,"packages":{"":{"license":"Apache-2.0"}}}`)
		violations, err := runChecks(checkOptions{lockfiles: true, rootDir: root})
		if err != nil {
			t.Fatalf("unexpected execution error: %v", err)
		}
		for _, v := range violations {
			if v.Rule == "single-npm-lockfile" {
				t.Fatalf("scoped sdk/ts lockfile must be allowed (E5), got %v", violations)
			}
		}
		if err := os.Remove(filepath.Join(root, "sdk", "ts", "package-lock.json")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, "web", "console", "package-lock.json")
		if err := os.Symlink(target, filepath.Join(root, "sdk", "ts", "package-lock.json")); err != nil {
			t.Fatal(err)
		}
		assertViolationsContainRule(t, root, checkOptions{lockfiles: true}, "single-npm-lockfile")
		if err := os.Remove(filepath.Join(root, "sdk", "ts", "package-lock.json")); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, root, "sdk/ts/package-lock.json", `{"name":"@tanpopo/sdk-ts","lockfileVersion":3,"packages":{"":{"license":"Apache-2.0"}}}`)
		writeTestFile(t, root, "sdk/other/package-lock.json", `{}`)
		assertViolationsContainRule(t, root, checkOptions{lockfiles: true}, "single-npm-lockfile")
		writeTestFile(t, root, "sdk/ts/yarn.lock", "# yarn lockfile\n")
		assertViolationsContainRule(t, root, checkOptions{lockfiles: true}, "single-npm-lockfile")
	})

	t.Run("rejects root overflow-x hidden, CRLF tokens, retired beige/ochre palette, missing Astryx neutral theme, external CDN URLs, and Vietnamese UI copy", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "web/console/src/styles/tokens.css", ":root {\r\n  --tp-bg-canvas: var(--color-background-body);\r\n  --tp-ink-primary: var(--color-text-primary);\r\n}\r\n")
		assertViolationsContainRule(t, root, checkOptions{uiLayout: true}, "tokens-must-be-lf")

		writeTestFile(t, root, "web/console/src/styles/tokens.css", ":root {\n  --tp-bg-canvas: var(--color-background-body);\n  --tp-ink-primary: var(--color-text-primary);\n}\n")
		writeTestFile(t, root, "web/console/src/styles/bad.css", "html, body {\n  overflow-x: hidden;\n}\n")
		assertViolationsContainRule(t, root, checkOptions{uiLayout: true}, "no-root-overflow-x-hidden")

		writeTestFile(t, root, "web/console/src/styles/bad.css", ".accent { border-left: 2px solid #d48312; }\n")
		assertViolationsContainRule(t, root, checkOptions{uiLayout: true}, "no-legacy-ochre-palette")

		writeTestFile(t, root, "web/console/src/styles/bad.css", "body { margin: 0; }\n")
		writeTestFile(t, root, "web/console/src/astryx-themes.ts", "export const themes = {} as const;\n")
		assertViolationsContainRule(t, root, checkOptions{uiLayout: true}, "astryx-neutral-theme-record")

		writeTestFile(t, root, "web/console/src/astryx-themes.ts", "import neutral from \"@astryxdesign/theme-neutral/built\";\nexport const themes = { neutral } as const;\nexport type ThemeSlug = keyof typeof themes;\nexport const defaultThemeSlug: ThemeSlug = \"neutral\";\n")
		writeTestFile(t, root, "web/console/src/legacy.tsx", "export const fontUrl = 'https://fonts.googleapis.com/css2?family=Inter';\n")
		assertViolationsContainRule(t, root, checkOptions{uiLayout: true}, "air-gap-no-external-assets")

		writeTestFile(t, root, "web/console/src/legacy.tsx", "export const ok = true;\n")
		writeTestFile(t, root, "web/console/src/App.tsx", "export const title = 'Xin ch"+"\u00e0"+"o';\n")
		assertViolationsContainRule(t, root, checkOptions{uiLayout: true}, "english-ui-copy")
	})

	t.Run("redacts canary secret without printing raw value", func(t *testing.T) {
		root := seedCleanRepo(t)
		secretVal := "CANARY_FORBIDDEN_" + "CI_KEY"
		writeTestFile(t, root, "cmd/tanpopo/leak.go", "package main\nvar s = \""+secretVal+"\"\n")

		var out, errBuf bytes.Buffer
		code := runCLI([]string{"--root", root, "--canary"}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("expected exit code 1 on canary leak, got %d", code)
		}
		if strings.Contains(errBuf.String(), secretVal) {
			t.Fatalf("stderr leaked unredacted canary value: %q", errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "canary-token-leak") {
			t.Fatalf("expected canary-token-leak rule in stderr, got: %q", errBuf.String())
		}

		// Also reject sk-tp-canary-* prefix mandated by CONSTRAINTS.md without echoing value!
		skCanary := "sk-tp-" + "canary-DO-NOT-LEAK-1234"
		writeTestFile(t, root, "web/console/vite.config.ts", "export const key = \""+skCanary+"\";\n")
		out.Reset()
		errBuf.Reset()
		code = runCLI([]string{"--root", root, "--canary"}, &out, &errBuf)
		if code != 1 || strings.Contains(errBuf.String(), skCanary) || !strings.Contains(errBuf.String(), "secret-material-detected") {
			t.Fatalf("expected redacted secret-material-detected on sk canary leak, got code=%d stderr=%q", code, errBuf.String())
		}
	})
}

func TestUnsealCapabilityMintASTGuard(t *testing.T) {
	t.Run("allows one call in cmd/tanpopo and rejects outside or multiple calls", func(t *testing.T) {
		root := seedCleanRepo(t)
		writeTestFile(t, root, "cmd/tanpopo/wire.go", "package main\nimport \"github.com/nguywnben/tanpopo/internal/security/vault\"\nfunc wire() any { return vault.MintUnsealCapabilityFor"+"Broker() }\n")
		violations, err := runChecks(checkOptions{rootDir: root, floorGuard: true})
		if err != nil || len(violations) != 0 {
			t.Fatalf("expected 0 violations for single call in cmd/tanpopo, got err=%v violations=%v", err, violations)
		}

		// Second call in cmd/tanpopo triggers multiple-unseal-capability-mints.
		writeTestFile(t, root, "cmd/tanpopo/wire2.go", "package main\nimport \"github.com/nguywnben/tanpopo/internal/security/vault\"\nfunc wire2() any { return vault.MintUnsealCapabilityFor"+"Broker() }\n")
		assertViolationsContainRule(t, root, checkOptions{floorGuard: true}, "multiple-unseal-capability-mints")

		// Any production call outside cmd/tanpopo triggers ban-unseal-capability-mint-outside-cmd.
		root2 := seedCleanRepo(t)
		writeTestFile(t, root2, "internal/iam/steal.go", "package iam\nimport \"github.com/nguywnben/tanpopo/internal/security/vault\"\nfunc steal() any { return vault.MintUnsealCapabilityFor"+"Broker() }\n")
		assertViolationsContainRule(t, root2, checkOptions{floorGuard: true}, "ban-unseal-capability-mint-outside-cmd")

		// Function-value aliasing and parenthesized calls outside cmd/tanpopo are also rejected.
		root3 := seedCleanRepo(t)
		writeTestFile(t, root3, "internal/iam/alias.go", "package iam\nimport \"github.com/nguywnben/tanpopo/internal/security/vault\"\nvar fn = vault.MintUnsealCapabilityFor"+"Broker\n")
		assertViolationsContainRule(t, root3, checkOptions{floorGuard: true}, "ban-unseal-capability-mint-outside-cmd")

		root4 := seedCleanRepo(t)
		writeTestFile(t, root4, "internal/iam/paren.go", "package iam\nimport \"github.com/nguywnben/tanpopo/internal/security/vault\"\nfunc steal() any { return (vault.MintUnsealCapabilityFor"+"Broker)() }\n")
		assertViolationsContainRule(t, root4, checkOptions{floorGuard: true}, "ban-unseal-capability-mint-outside-cmd")

		// go:linkname bypass and root package bypass (pkg/...) are rejected.
		root5 := seedCleanRepo(t)
		writeTestFile(t, root5, "internal/iam/link.go", "package iam\n//go:"+"linkname bad runtime.nanotime\nfunc bad() int64\n")
		assertViolationsContainRule(t, root5, checkOptions{floorGuard: true}, "no-go-linkname")

		root6 := seedCleanRepo(t)
		writeTestFile(t, root6, "pkg/sneaky/sneaky.go", "package sneaky\nimport \"github.com/nguywnben/tanpopo/internal/security/vault\"\nfunc cap() any { return vault.MintUnsealCapabilityFor"+"Broker() }\n")
		assertViolationsContainRule(t, root6, checkOptions{floorGuard: true}, "ban-unseal-capability-mint-outside-cmd")
	})
}

// TP-IMP-0048: net-new expansion packages are pre-registered at tier 5 so
// their first creating commits pass the DAG floor guard.
func TestPackageTierRegistersFutureExpansionPackages(t *testing.T) {
	for _, pkg := range []string{
		"internal/conversation", "internal/conversation/threads",
		"internal/guardrail", "internal/notification",
		"internal/prompt", "internal/eval",
	} {
		tier, known := packageTier(pkg)
		if !known || tier != 5 {
			t.Fatalf("packageTier(%q) = (%d, %v), want (5, true)", pkg, tier, known)
		}
	}
	if _, known := packageTier("internal/bogusnew"); known {
		t.Fatalf("packageTier(internal/bogusnew) unexpectedly known")
	}
}

func TestDAGRejectsUnregisteredInternalPackage(t *testing.T) {
	root := seedCleanRepo(t)
	writeTestFile(t, root, "internal/bogusnew/x.go", "package bogusnew\n")
	assertViolationsContainRule(t, root, checkOptions{dag: true}, "unregistered-internal-package")
}

func TestFinopsNoFloatGate(t *testing.T) {
	clean := seedCleanRepo(t)
	writeTestFile(t, clean, "internal/finops/pricing/calc.go", "package pricing\n\ntype Amount struct{ Picos int64 }\n")
	violations, err := runChecks(checkOptions{rootDir: clean, finopsNoFloat: true})
	if err != nil {
		t.Fatalf("unexpected execution error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("clean finops fixture violations: %v", violations)
	}

	dirty := seedCleanRepo(t)
	writeTestFile(t, dirty, "internal/finops/pricing/calc.go", "package pricing\n\ntype Amount struct{ Dollars float64 }\n")
	assertViolationsContainRule(t, dirty, checkOptions{finopsNoFloat: true}, "finops-float-type")
}

// TestCLIEnvParityGate is the TP-IMP-0093 R3/A1 gate test: the wired
// --cli-env-parity check passes on the real tree and fails on a synthetic
// unregistered read.
func TestCLIEnvParityGate(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	violations, err := runChecks(checkOptions{rootDir: repoRoot, cliEnvParity: true})
	if err != nil {
		t.Fatalf("unexpected execution error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("real-tree env parity violations: %v", violations)
	}

	dirty := seedCleanRepo(t)
	writeTestFile(t, dirty, "cmd/tanpopo/envprobe.go", "package main\n\nimport \"os\"\n\nvar _ = os.Getenv(\"TANPOPO_SYNTHETIC_GATE\")\n")
	writeTestFile(t, dirty, "docs/reference/cli-and-env.md", "# registry\n")
	assertViolationsContainRule(t, dirty, checkOptions{cliEnvParity: true}, "env-registry")
}

func TestOpenapiRouterParityGate(t *testing.T) {
	seedParity := func(t *testing.T, adminRoute, dataplaneRoute, extraDataplanePath string) string {
		t.Helper()
		root := seedCleanRepo(t)
		writeTestFile(t, root, "openapi/admin-v1.yaml", "openapi: 3.1.0\npaths:\n  /admin/v1/widgets:\n    get:\n      responses: {}\n  /admin/v1/widgets/{id}:\n    post:\n      responses: {}\n")
		writeTestFile(t, root, "openapi/dataplane-v1.yaml", "openapi: 3.1.0\npaths:\n  /v1/models:\n    get:\n      responses: {}\n  /native/{dialect}/{upstreamPath}:\n    post:\n      responses: {}\n"+extraDataplanePath)
		writeTestFile(t, root, "internal/admin/http/server.go", "package http\n\nvar routes = []struct{ Method, Path string }{\n"+adminRoute+"\n}\n")
		writeTestFile(t, root, "internal/ingress/http/server.go", "package http\n\nfunc register(mux interface{ HandleFunc(string, func()) }) {\n"+dataplaneRoute+"\n}\n")
		return root
	}

	green := seedParity(t,
		"{Method: http.MethodGet, Path: \"/admin/v1/widgets\"},\n{Method: http.MethodPost, Path: \"/admin/v1/widgets/{id}\"}",
		"mux.HandleFunc(\"/v1/models\", func() {})\n\tmux.HandleFunc(\"/native/\", func() {})", "")
	violations, err := runChecks(checkOptions{rootDir: green, openapiParity: true})
	if err != nil {
		t.Fatalf("unexpected execution error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("documented parity fixture violations: %v", violations)
	}

	drift := seedParity(t,
		"{Method: http.MethodDelete, Path: \"/admin/v1/widgets/{id}\"}",
		"mux.HandleFunc(\"/v1/models\", func() {})", "")
	assertViolationsContainRule(t, drift, checkOptions{openapiParity: true}, "router-route-undocumented")

	driftDP := seedParity(t,
		"{Method: http.MethodGet, Path: \"/admin/v1/widgets\"}",
		"mux.HandleFunc(\"/v1/undocumented\", func() {})", "")
	assertViolationsContainRule(t, driftDP, checkOptions{openapiParity: true}, "router-route-undocumented")

	// Colon-action path (FEAT-002 Gemini): the widened capture must see
	// /v1beta/models/{model}:{action} so the subtree mount passes parity.
	greenColon := seedParity(t,
		"{Method: http.MethodGet, Path: \"/admin/v1/widgets\"},\n{Method: http.MethodPost, Path: \"/admin/v1/widgets/{id}\"}",
		"mux.HandleFunc(\"/v1/models\", func() {})\n\tmux.HandleFunc(\"/native/\", func() {})\n\tmux.HandleFunc(\"/v1beta/models/\", func() {})",
		"  /v1beta/models/{model}:{action}:\n    post:\n      responses: {}\n")
	violations, err = runChecks(checkOptions{rootDir: greenColon, openapiParity: true})
	if err != nil {
		t.Fatalf("unexpected execution error: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("colon-action documented fixture violations: %v", violations)
	}
}

// TestTdsBoundariesNegativeCases proves the activated --tds-boundaries
// gate fails closed on bypass forms (TP-IMP-0055 security review):
// B multiline specifier, C template-literal import, D concatenated
// specifier, E direct adapter import from a gated dir, F .js file.
func TestTdsBoundariesNegativeCases(t *testing.T) {
	root := t.TempDir()
	contract := `{"visual_identity_locked":false,"token_roles":{}}`
	writeTestFile(t, root, "web/console/src/ui/tokens/tds-tokens.contract.json", contract)
	writeTestFile(t, root, "web/console/src/pages/b.tsx", "import {Button} from\n  '@astryxdesign/core/Button';\nexport const x = Button;\n")
	writeTestFile(t, root, "web/console/src/pages/c.tsx", "export const load = () => import(`@astryxdesign/core`);\n")
	writeTestFile(t, root, "web/console/src/pages/d.tsx", "export const load = () => import('@astryxdesign/' + 'core');\n")
	writeTestFile(t, root, "web/console/src/pages/e.tsx", "import {Button} from '../../ui/adapters/astryx/primitives-astryx';\nexport const x = Button;\n")
	writeTestFile(t, root, "web/console/src/pages/f.js", "import {Button} from '@astryxdesign/core/Button';\nexport const x = Button;\n")
	writeTestFile(t, root, "web/console/src/pages/g.tsx", "import {Button} from '../../ui/primitives/index';\nexport const x = Button;\n")

	violations, err := checkTdsBoundaries(root)
	if err != nil {
		t.Fatalf("checkTdsBoundaries error: %v", err)
	}
	byFile := map[string]string{}
	for _, v := range violations {
		byFile[v.File] = v.Rule
	}
	want := map[string]string{
		"web/console/src/pages/b.tsx": "astryx-import-outside-quarantine",
		"web/console/src/pages/c.tsx": "astryx-import-outside-quarantine",
		"web/console/src/pages/d.tsx": "astryx-import-outside-quarantine",
		"web/console/src/pages/e.tsx": "direct-adapter-import",
		"web/console/src/pages/f.js":  "astryx-import-outside-quarantine",
	}
	for file, rule := range want {
		if byFile[file] != rule {
			t.Fatalf("expected %s rule %s, violations=%v", file, rule, violations)
		}
	}
	if _, bad := byFile["web/console/src/pages/g.tsx"]; bad {
		t.Fatalf("clean facade import must not be flagged, violations=%v", violations)
	}
}

func TestActiveGatesFailClosedOnMissingTree(t *testing.T) {
	// Both formerly staged gates are now active: --db-parity activated in
	// TP-IMP-0051 and --tds-boundaries in TP-IMP-0055. Each must fail
	// closed on a missing tree but never report STAGED-INACTIVE, and each
	// passes on the actual workspace (TestActualWorkspacePassesAllChecks,
	// TestDBParityGate).
	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"--db-parity"}, &out, &errBuf); code == 0 {
		t.Fatalf("active gate [--db-parity] on missing tree exited 0 (vacuous pass), want fail-closed non-zero")
	}
	if strings.Contains(errBuf.String(), "STAGED-INACTIVE") {
		t.Fatalf("active gate [--db-parity] stderr %q must not report STAGED-INACTIVE after TP-IMP-0051 activation", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--tds-boundaries"}, &out, &errBuf); code == 0 {
		t.Fatalf("active gate [--tds-boundaries] on missing console tree exited 0, want fail-closed non-zero")
	}
	if strings.Contains(errBuf.String(), "STAGED-INACTIVE") {
		t.Fatalf("active gate [--tds-boundaries] stderr %q must not report STAGED-INACTIVE after TP-IMP-0055 activation", errBuf.String())
	}
}

// TestDBParityGate proves the TP-IMP-0051 --db-parity gate fails closed on
// a missing tree and detects fixture drift against the live chain.
func TestDBParityGate(t *testing.T) {
	// Missing tree: execution error, never a vacuous pass.
	root := seedCleanRepo(t)
	if _, err := runChecks(checkOptions{rootDir: root, dbParity: true}); err == nil {
		t.Fatalf("db-parity on tree without db/spec-check must fail closed with an error")
	}

	// Drift: copy the real fixtures + sqlite chain into a temp root, then
	// rename one PG fixture column. The live chain inventory must no
	// longer match the PG fixture (ordered parity violation).
	repoRoot := filepath.Join("..", "..")
	driftRoot := t.TempDir()
	copyTreeForDBParityTest(t, repoRoot, driftRoot)
	pgPath := filepath.Join(driftRoot, "db", "spec-check", "postgres_schema.sql")
	raw, err := os.ReadFile(pgPath)
	if err != nil {
		t.Fatalf("read pg fixture copy: %v", err)
	}
	mutated := strings.Replace(string(raw), "witness_org_digest", "witness_org_digesz", 1)
	if mutated == string(raw) {
		t.Fatalf("drift mutation did not apply to pg fixture copy")
	}
	if err := os.WriteFile(pgPath, []byte(mutated), 0o600); err != nil {
		t.Fatalf("write mutated pg fixture: %v", err)
	}
	assertViolationsContainRule(t, driftRoot, checkOptions{dbParity: true}, "schema-parity")
}

func copyTreeForDBParityTest(t *testing.T, srcRoot, dstRoot string) {
	t.Helper()
	for _, rel := range []string{
		"db/spec-check/sqlite_schema.sql",
		"db/spec-check/postgres_schema.sql",
	} {
		raw, err := os.ReadFile(filepath.Join(srcRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		writeTestFile(t, dstRoot, rel, string(raw))
	}
	migDir := filepath.Join(srcRoot, "db", "migrations", "sqlite")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(migDir, e.Name()))
		if err != nil {
			t.Fatalf("read migration %s: %v", e.Name(), err)
		}
		writeTestFile(t, dstRoot, "db/migrations/sqlite/"+e.Name(), string(raw))
	}
}

func TestActualWorkspacePassesAllChecks(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	var out, errBuf bytes.Buffer
	code := runCLI([]string{"--root", repoRoot, "--all"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("actual workspace check --all failed (exit=%d):\nstdout=%s\nstderr=%s", code, out.String(), errBuf.String())
	}
}
