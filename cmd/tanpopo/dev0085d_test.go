// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
)

// DEV-0085-D item 1 (production Tier-3 factory): the stored manifest's
// declared abiVersion must reach sidecar.NewClient. An unsupported value
// fails closed with an abi_version rejection; a supported value loads.
func TestDEV0085DProductionSidecarFactoryPropagatesABIVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	sockDir, err := os.MkdirTemp("/tmp", "d85d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "dev0085d-sidecar.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if err := os.Chmod(sockPath, 0o600); err != nil {
		t.Fatal(err)
	}

	factory := newProductionSidecarFactory(sockDir, nil, nil, nil)
	mkAdp := func(abiVersion string) *snapshot.ProviderAdapterView {
		raw, merr := json.Marshal(installer.ExtensionManifest{
			Metadata: installer.ManifestMetadata{ID: "@acme/dev0085d", Version: "1.0.0"},
			Compatibility: installer.ManifestCompat{
				ContractVersion:  "0.1",
				CoreVersionRange: ">=0.1.0",
				ABIVersion:       abiVersion,
			},
			Runtime: &installer.ManifestRuntime{Tier: "isolated_sidecar", Entrypoint: "dev0085d-sidecar"},
		})
		if merr != nil {
			t.Fatal(merr)
		}
		return &snapshot.ProviderAdapterView{
			InstallationID: "inst-dev0085d",
			ManifestJSON:   string(raw),
		}
	}

	rt, closer, err := factory(context.Background(), mkAdp("1.1"), installer.PermissionSet{})
	if err != nil {
		t.Fatalf("production factory must load sidecar with manifest abiVersion 1.1, got %v", err)
	}
	if rt == nil {
		t.Fatal("production factory must return a runtime")
	}
	if closer != nil {
		_ = closer.Close()
	}

	_, _, err = factory(context.Background(), mkAdp("9.9"), installer.PermissionSet{})
	if err == nil {
		t.Fatal("production factory must reject unsupported manifest abiVersion 9.9")
	}
	if !strings.Contains(err.Error(), "abi_version") {
		t.Fatalf("expected abi_version rejection, got %v", err)
	}
}
