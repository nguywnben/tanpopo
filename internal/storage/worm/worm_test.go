// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package worm_test

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/worm"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

func TestMain(m *testing.M) {
	os.Exit(netguard.MustRunHermeticMain(m))
}

func testObject(org, matter string, seq int64) worm.Object {
	return worm.Object{
		OrgID: org, MatterID: matter, Seq: seq,
		Ciphertext:   []byte(fmt.Sprintf("sealed-%d", seq)),
		EncBlob:      []byte(fmt.Sprintf("enc-%d", seq)),
		KEMSuite:     wormTestSuite,
		ManifestJSON: []byte(fmt.Sprintf(`{"seq":%d}`, seq)),
		CreatedAtMs:  1760000000000 + seq,
	}
}

const wormTestSuite = "DHKEM_P256_HKDF_SHA256"

// TP-IMP-0078 (FEAT-137/AC-137-01): local hash-chain sink continuity.
func TestTP0078LocalHashChainContinuityAndGap(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "tpworm")
	sink, err := worm.NewLocalHashChainSink(dir)
	if err != nil {
		t.Fatal(err)
	}
	for seq := int64(1); seq <= 3; seq++ {
		if _, err := sink.Put(ctx, testObject("org1", "matter1", seq)); err != nil {
			t.Fatalf("Put %d: %v", seq, err)
		}
	}
	metas, err := sink.List(ctx, "org1", "matter1")
	if err != nil {
		t.Fatal(err)
	}
	if err := worm.VerifyContinuity(metas); err != nil {
		t.Fatalf("VerifyContinuity: %v", err)
	}
	obj, _, err := sink.Get(ctx, "org1", "matter1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if string(obj.Ciphertext) != "sealed-2" {
		t.Fatalf("Get round trip mismatch: %q", obj.Ciphertext)
	}
	// Gap: remove seq 2 metadata; continuity must fail closed.
	if err := os.Remove(filepath.Join(dir, "org1", "matter1", "2.meta.json")); err != nil {
		t.Fatal(err)
	}
	metas, err = sink.List(ctx, "org1", "matter1")
	if err != nil {
		t.Fatal(err)
	}
	if err := worm.VerifyContinuity(metas); !errors.Is(err, worm.ErrSequenceGap) {
		t.Fatalf("gap: want ErrSequenceGap, got %v", err)
	}
	// Overwrite attempt at existing seq must fail.
	if _, err := sink.Put(ctx, testObject("org1", "matter1", 1)); err == nil {
		t.Fatal("overwrite of seq 1 must fail")
	}
}

// TP-IMP-0078 (AC-137-02): strict gate blocks delivery when the sink
// is unavailable; async mode allows delivery.
func TestTP0078DeliveryGate(t *testing.T) {
	down := worm.ErrWormSinkUnavailable
	if err := worm.GateDelivery(worm.EnforcementFailClosedStrict, down); !worm.IsComplianceArchiveUnavailable(err) {
		t.Fatalf("strict+down: want compliance_archive_unavailable, got %v", err)
	}
	if err := worm.GateDelivery(worm.EnforcementFailClosedStrict, nil); err != nil {
		t.Fatalf("strict+up: want nil, got %v", err)
	}
	if err := worm.GateDelivery(worm.EnforcementAsyncVerified, down); err != nil {
		t.Fatalf("async+down: want nil (deferred archival), got %v", err)
	}
	if err := worm.Probe(context.Background(), nil, "org1", "matter1"); !errors.Is(err, worm.ErrWormSinkUnavailable) {
		t.Fatalf("probe nil port: %v", err)
	}
}

// fakeS3 is a hermetic S3-compatible object store for the cloud sink.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	lockErr bool
}

func (f *fakeS3) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPut {
			if f.lockErr {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			body, _ := io.ReadAll(r.Body)
			f.objects[r.URL.Path] = body
			w.Header().Set("ETag", `"etag-1"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			prefix := r.URL.Query().Get("prefix")
			var keys []string
			for k := range f.objects {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var b strings.Builder
			b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
			for _, k := range keys {
				// Strip leading /bucket from stored path.
				parts := strings.SplitN(strings.TrimPrefix(k, "/"), "/", 2)
				key := parts[1]
				if !strings.HasPrefix(key, prefix) {
					continue
				}
				fmt.Fprintf(&b, `<Contents><Key>%s</Key><ETag>"etag-1"</ETag></Contents>`, xmlEscape(key))
			}
			b.WriteString(`</ListBucketResult>`)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(b.String()))
			return
		}
		if r.Method == http.MethodGet {
			body, ok := f.objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// TP-IMP-0078: cloud object-lock sink over injected transport.
func TestTP0078CloudSinkContinuity(t *testing.T) {
	ctx := context.Background()
	store := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(store.handler())
	defer srv.Close()
	sink, err := worm.NewCloudObjectLockSink(srv.URL, "bucket1", srv.Client(), "COMPLIANCE")
	if err != nil {
		t.Fatal(err)
	}
	for seq := int64(1); seq <= 2; seq++ {
		if _, err := sink.Put(ctx, testObject("org1", "matter1", seq)); err != nil {
			t.Fatalf("cloud Put %d: %v", seq, err)
		}
	}
	metas, err := sink.List(ctx, "org1", "matter1")
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 {
		t.Fatalf("cloud list: got %d metas, want 2", len(metas))
	}
	if err := worm.VerifyContinuity(metas); err != nil {
		t.Fatalf("cloud VerifyContinuity: %v", err)
	}
	obj, _, err := sink.Get(ctx, "org1", "matter1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if string(obj.Ciphertext) != "sealed-1" {
		t.Fatalf("cloud Get mismatch: %q", obj.Ciphertext)
	}
	// Sink down (503) surfaces ErrWormSinkUnavailable.
	store.lockErr = true
	if _, err := sink.Put(ctx, testObject("org1", "matter1", 3)); !errors.Is(err, worm.ErrWormSinkUnavailable) {
		t.Fatalf("cloud down: want ErrWormSinkUnavailable, got %v", err)
	}
	if _, err := worm.NewCloudObjectLockSink(srv.URL, "bucket1", nil, "COMPLIANCE"); err == nil {
		t.Fatal("nil client must fail closed (never DefaultClient)")
	}
}
