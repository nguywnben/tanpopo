// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package testharness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"

	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// LocaleLintReport summarizes ui/locales catalog coverage against the
// canonical 15 supported locales (FEAT-103 dev-mode lint, BRULE-050).
type LocaleLintReport struct {
	Present []string `json:"present" yaml:"present"`
	Missing []string `json:"missing" yaml:"missing"`
	Invalid []string `json:"invalid" yaml:"invalid"`
	Status  string   `json:"status" yaml:"status"`
}

// LintExtensionLocales parses every ui/locales/<locale>.json catalog
// present under dir and reports missing/invalid entries. Symlinked or
// non-regular catalog files count as invalid (fail closed).
func LintExtensionLocales(dir string) (*LocaleLintReport, error) {
	report := &LocaleLintReport{Present: []string{}, Missing: []string{}, Invalid: []string{}, Status: "VALID"}
	for _, loc := range i18n.SupportedLocales() {
		code := string(loc)
		path := filepath.Join(dir, "ui", "locales", code+".json")
		fi, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				report.Missing = append(report.Missing, code)
				continue
			}
			return nil, validationErr("stat locale catalog", err)
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			report.Invalid = append(report.Invalid, code)
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, validationErr("read locale catalog", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			report.Invalid = append(report.Invalid, code)
			continue
		}
		report.Present = append(report.Present, code)
	}
	sort.Strings(report.Present)
	sort.Strings(report.Missing)
	sort.Strings(report.Invalid)
	if len(report.Invalid) > 0 {
		report.Status = "INVALID"
	} else if len(report.Missing) > 0 {
		report.Status = "VALID_WITH_MISSING"
	}
	return report, nil
}
