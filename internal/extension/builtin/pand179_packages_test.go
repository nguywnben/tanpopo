// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package builtin

import (
	"encoding/json"
	"io/fs"
	"sort"
	"testing"

	"github.com/nguywnben/tanpopo/extensions/official"
	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
	"github.com/nguywnben/tanpopo/internal/notification"
)

// PAND-179 D-E: FEAT-116/117 descriptor packages pack into the
// builtin catalog with the right tpkg categories, verify clean,
// and their payloads mirror the host-native Go catalogs.

func TestPand179BuiltinPackagePayloads(t *testing.T) {
	t.Parallel()
	cat, err := NewCatalog()
	if err != nil {
		t.Fatalf("NewCatalog: %v", err)
	}
	byID := map[string]Package{}
	for _, pkg := range cat.Packages() {
		byID[pkg.PackageID] = pkg
	}

	// FEAT-116 presets: category + payload parity with the Go catalog.
	presetsPkg, ok := byID["@tanpopo/notify-presets"]
	if !ok {
		t.Fatalf("notify-presets package missing from catalog: %v", keysOf(byID))
	}
	assertTpkgCategory(t, cat, presetsPkg, "NOTIFICATION_SINK")
	rawPresets, err := fs.ReadFile(official.FS(), "notify-presets/presets.json")
	if err != nil {
		t.Fatalf("read presets.json: %v", err)
	}
	var payloadPresets []notification.IntegrationTemplate
	if err := json.Unmarshal(rawPresets, &payloadPresets); err != nil {
		t.Fatalf("decode presets.json: %v", err)
	}
	wantIDs := []string{}
	for _, tmpl := range notification.DefaultIntegrationTemplates() {
		wantIDs = append(wantIDs, tmpl.ID)
	}
	gotIDs := []string{}
	for _, tmpl := range payloadPresets {
		gotIDs = append(gotIDs, tmpl.ID)
	}
	sort.Strings(wantIDs)
	sort.Strings(gotIDs)
	if len(gotIDs) != len(wantIDs) {
		t.Fatalf("preset count payload=%d core=%d", len(gotIDs), len(wantIDs))
	}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] {
			t.Fatalf("preset drift at %d: payload %q core %q (full payload=%v core=%v)", i, gotIDs[i], wantIDs[i], gotIDs, wantIDs)
		}
	}

	// FEAT-117 sinks: category + sender-mechanism parity with sinks.go.
	sinksPkg, ok := byID["@tanpopo/siem-sinks"]
	if !ok {
		t.Fatalf("siem-sinks package missing from catalog: %v", keysOf(byID))
	}
	assertTpkgCategory(t, cat, sinksPkg, "TELEMETRY_EXPORTER")
	rawSinks, err := fs.ReadFile(official.FS(), "siem-sinks/sinks.json")
	if err != nil {
		t.Fatalf("read sinks.json: %v", err)
	}
	var sinksDoc struct {
		Version int `json:"version"`
		Senders []struct {
			ID      string `json:"id"`
			Core    string `json:"core"`
			Payload string `json:"payload"`
		} `json:"senders"`
	}
	if err := json.Unmarshal(rawSinks, &sinksDoc); err != nil {
		t.Fatalf("decode sinks.json: %v", err)
	}
	// Exact sender set mirroring internal/notification/sinks.go
	// constructors (NewBearerSinkSender, NewDatadogSinkSender,
	// NewSplunkHECSender, SinkSender.SendFocusRows).
	wantSenders := map[string]string{
		"generic-bearer":  "notification.NewBearerSinkSender",
		"datadog":         "notification.NewDatadogSinkSender",
		"splunk-hec":      "notification.NewSplunkHECSender",
		"snowflake-focus": "notification.SinkSender.SendFocusRows",
	}
	if len(sinksDoc.Senders) != len(wantSenders) {
		t.Fatalf("sender count payload=%d want %d (%v)", len(sinksDoc.Senders), len(wantSenders), sinksDoc.Senders)
	}
	for _, sender := range sinksDoc.Senders {
		wantCore, known := wantSenders[sender.ID]
		if !known {
			t.Fatalf("unknown sender %q in sinks.json", sender.ID)
		}
		if sender.Core != wantCore {
			t.Fatalf("sender %q core=%q want %q", sender.ID, sender.Core, wantCore)
		}
		if sender.Payload == "" {
			t.Fatalf("sender %q missing payload shape", sender.ID)
		}
	}
}

func assertTpkgCategory(t *testing.T, cat *Catalog, pkg Package, wantCategory string) {
	t.Helper()
	req, cleanup, err := cat.ResolveStageRequest(pkg.SourceURI, pkg.ArchiveSHA256, nil)
	if err != nil {
		t.Fatalf("resolve %s: %v", pkg.PackageID, err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	verified, err := tpkg.VerifyArchive(req.ArchiveReader, tpkg.VerifyOptions{})
	if err != nil {
		t.Fatalf("verify %s archive: %v", pkg.PackageID, err)
	}
	if verified.Manifest.Category != wantCategory {
		t.Fatalf("%s category=%q want %q", pkg.PackageID, verified.Manifest.Category, wantCategory)
	}
	if verified.Manifest.PackageID != pkg.PackageID {
		t.Fatalf("package id mismatch: manifest %q catalog %q", verified.Manifest.PackageID, pkg.PackageID)
	}
	if verified.TreeMerkleSHA256 != pkg.TreeMerkleSHA256 {
		t.Fatalf("tree mismatch for %s", pkg.PackageID)
	}
	// PAND-179 D-E ruling evidence: packed artifact hashes are
	// recorded in the slice PR body from this log line.
	t.Logf("pand179 package %s archive_sha256=%s tree_merkle_sha256=%s category=%s",
		pkg.PackageID, pkg.ArchiveSHA256, verified.TreeMerkleSHA256, verified.Manifest.Category)
}

func keysOf(m map[string]Package) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
