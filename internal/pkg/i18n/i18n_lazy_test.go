// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package i18n

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

const lazyChildEnv = "TANPOPO_I18N_LAZY_TEST_CHILD"

// loadedCatalogCount reports how many locale catalogs are currently loaded
// in memory. Tests in this package share one process, so laziness is
// verified in a re-execed child (see TestLazyCatalogLoading).
func loadedCatalogCount() int {
	catalogsMu.RLock()
	defer catalogsMu.RUnlock()
	return len(catalogs)
}

// TestLazyCatalogLoading proves catalogs load on demand instead of all 15
// locales being parsed into memory at package init (PAND-182 idle-RSS fix:
// TP-IMP-0093 grew every locale by 146 keys, and eager loading retained
// the full delta for the life of the server process).
func TestLazyCatalogLoading(t *testing.T) {
	if os.Getenv(lazyChildEnv) == "1" {
		_ = T(LocaleEn, "cli.root.short")
		t.Logf("LAZYLOADED=%d", loadedCatalogCount())
		_ = T(LocaleDe, "cli.root.short")
		t.Logf("LAZYLOADED2=%d", loadedCatalogCount())
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run", "^TestLazyCatalogLoading$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), lazyChildEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("lazy-load child test failed: %v\n%s", err, out)
	}
	text := string(out)
	if !strings.Contains(text, "LAZYLOADED=1") {
		t.Fatalf("expected exactly 1 catalog (en) loaded after first en lookup; output:\n%s", text)
	}
	if !strings.Contains(text, "LAZYLOADED2=2") {
		t.Fatalf("expected 2 catalogs (en+de) after first de lookup; output:\n%s", text)
	}
}

// TestLazyCatalogConcurrentAccess hammers on-demand loading from many
// goroutines; run with -race it guards the lazy loader's locking.
func TestLazyCatalogConcurrentAccess(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = T(LocaleDe, "cli.root.short")
				_ = T(LocaleEn, "cli.root.short")
				_, _ = Catalog(LocaleJa)
				_ = HasKey(LocaleFr, "cli.root.short")
			}
		}()
	}
	wg.Wait()

	if got := T(LocaleDe, "cli.root.short"); got == "" || got == "cli.root.short" {
		t.Fatalf("expected localized de message, got %q", got)
	}
	if got := T(LocaleEn, "cli.root.short"); got == "" || got == "cli.root.short" {
		t.Fatalf("expected en message, got %q", got)
	}
}
