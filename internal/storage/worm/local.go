// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package worm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// LocalHashChainSink is the Mode A/D LOCAL_SEALED_HASH_CHAIN backend:
// an append-only directory tree
//
//	<Dir>/<org>/<matter>/<seq>.bin         sealed ciphertext
//	<Dir>/<org>/<matter>/<seq>.enc         HPKE encapsulated key
//	<Dir>/<org>/<matter>/<seq>.manifest    caller manifest JSON
//	<Dir>/<org>/<matter>/<seq>.meta.json   chain metadata
//
// Object files are created with O_EXCL and fsynced; rewriting history
// fails closed. A local root can still delete files (disclosed Mode A
// bound in ADR-CAND-24), but deletion breaks VerifyContinuity.
type LocalHashChainSink struct {
	Dir string
}

// NewLocalHashChainSink validates and constructs the local sink.
func NewLocalHashChainSink(dir string) (*LocalHashChainSink, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: local worm dir is required", ErrInvalidWormInput)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("worm: create local dir: %w", err)
	}
	return &LocalHashChainSink{Dir: dir}, nil
}

func (s *LocalHashChainSink) matterDir(orgID, matterID string) string {
	return filepath.Join(s.Dir, orgID, matterID)
}

type localMetaFile struct {
	OrgID           string `json:"org_id"`
	MatterID        string `json:"matter_id"`
	Seq             int64  `json:"seq"`
	ManifestSHA256  string `json:"manifest_sha256"`
	PrevManifestSHA string `json:"prev_manifest_sha256"`
	StorageURI      string `json:"storage_uri"`
	KEMSuite        string `json:"kem_suite"`
	CreatedAtMs     int64  `json:"created_at_ms"`
}

// Put appends obj at its sequence position. The caller-supplied Seq
// must equal head+1 (no gaps, no overwrites).
func (s *LocalHashChainSink) Put(_ context.Context, obj Object) (Receipt, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return Receipt{}, fmt.Errorf("%w: local sink not configured", ErrWormSinkUnavailable)
	}
	if err := validateObject(obj); err != nil {
		return Receipt{}, err
	}
	metas, err := s.List(context.Background(), obj.OrgID, obj.MatterID)
	if err != nil {
		return Receipt{}, err
	}
	if want := NextSeq(metas); obj.Seq != want {
		return Receipt{}, fmt.Errorf("%w: seq %d, want next %d", ErrSequenceGap, obj.Seq, want)
	}
	prevSHA := ""
	if len(metas) > 0 {
		prevSHA = metas[len(metas)-1].ManifestSHA256
	}
	dir := s.matterDir(obj.OrgID, obj.MatterID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Receipt{}, fmt.Errorf("worm: create matter dir: %w", err)
	}
	base := filepath.Join(dir, strconv.FormatInt(obj.Seq, 10))
	uri := "file://" + base + ".bin"
	sha := manifestSHA(obj.ManifestJSON)
	created := obj.CreatedAtMs
	if created == 0 {
		created = NowMsDefault()
	}
	mf := localMetaFile{
		OrgID: obj.OrgID, MatterID: obj.MatterID, Seq: obj.Seq,
		ManifestSHA256: sha, PrevManifestSHA: prevSHA, StorageURI: uri,
		KEMSuite: obj.KEMSuite, CreatedAtMs: created,
	}
	metaBytes, merr := json.Marshal(mf)
	if merr != nil {
		return Receipt{}, fmt.Errorf("worm: marshal meta: %w", merr)
	}
	files := []struct {
		suffix string
		data   []byte
	}{
		{".bin", obj.Ciphertext},
		{".enc", obj.EncBlob},
		{".manifest", obj.ManifestJSON},
		{".meta.json", metaBytes},
	}
	for _, f := range files {
		if werr := writeExcl(base+f.suffix, f.data); werr != nil {
			return Receipt{}, werr
		}
	}
	return Receipt{
		Meta: Meta{
			OrgID: obj.OrgID, MatterID: obj.MatterID, Seq: obj.Seq,
			ManifestSHA256: sha, PrevManifestSHA: prevSHA, StorageURI: uri,
			KEMSuite: obj.KEMSuite, CreatedAtMs: created,
		},
		ManifestSHA256: sha, PrevManifestSHA: prevSHA,
	}, nil
}

func writeExcl(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: archive object already exists at seq path", ErrWormTampered)
		}
		return fmt.Errorf("worm: create archive file: %w", err)
	}
	if _, werr := f.Write(data); werr != nil {
		_ = f.Close()
		return fmt.Errorf("worm: write archive file: %w", werr)
	}
	if serr := f.Sync(); serr != nil {
		_ = f.Close()
		return fmt.Errorf("worm: sync archive file: %w", serr)
	}
	return f.Close()
}

// List returns chain metadata ordered by sequence.
func (s *LocalHashChainSink) List(_ context.Context, orgID, matterID string) ([]Meta, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return nil, fmt.Errorf("%w: local sink not configured", ErrWormSinkUnavailable)
	}
	if !ValidID(orgID) || !ValidID(matterID) {
		return nil, fmt.Errorf("%w: org_id and matter_id must be single path segments", ErrInvalidWormInput)
	}
	dir := s.matterDir(orgID, matterID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("worm: read matter dir: %w", err)
	}
	var metas []Meta
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".meta.json") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(dir, name))
		if rerr != nil {
			return nil, fmt.Errorf("worm: read meta %s: %w", name, rerr)
		}
		var mf localMetaFile
		if jerr := json.Unmarshal(raw, &mf); jerr != nil {
			return nil, fmt.Errorf("%w: parse meta %s", ErrWormTampered, name)
		}
		metas = append(metas, Meta{
			OrgID: mf.OrgID, MatterID: mf.MatterID, Seq: mf.Seq,
			ManifestSHA256: mf.ManifestSHA256, PrevManifestSHA: mf.PrevManifestSHA,
			StorageURI: mf.StorageURI, KEMSuite: mf.KEMSuite, CreatedAtMs: mf.CreatedAtMs,
		})
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].Seq < metas[j].Seq })
	return metas, nil
}

// Get returns one archived object and its metadata.
func (s *LocalHashChainSink) Get(_ context.Context, orgID, matterID string, seq int64) (Object, Meta, error) {
	metas, err := s.List(context.Background(), orgID, matterID)
	if err != nil {
		return Object{}, Meta{}, err
	}
	var meta Meta
	found := false
	for _, m := range metas {
		if m.Seq == seq {
			meta = m
			found = true
		}
	}
	if !found {
		return Object{}, Meta{}, fmt.Errorf("%w: seq %d not found", ErrWormSinkUnavailable, seq)
	}
	base := filepath.Join(s.matterDir(orgID, matterID), strconv.FormatInt(seq, 10))
	ct, rerr := os.ReadFile(base + ".bin")
	if rerr != nil {
		return Object{}, Meta{}, fmt.Errorf("%w: read ciphertext seq %d", ErrWormTampered, seq)
	}
	encBlob, _ := os.ReadFile(base + ".enc")
	manifest, rerr := os.ReadFile(base + ".manifest")
	if rerr != nil {
		return Object{}, Meta{}, fmt.Errorf("%w: read manifest seq %d", ErrWormTampered, seq)
	}
	if manifestSHA(manifest) != meta.ManifestSHA256 {
		return Object{}, Meta{}, fmt.Errorf("%w: manifest sha mismatch at seq %d", ErrWormTampered, seq)
	}
	return Object{
		OrgID: orgID, MatterID: matterID, Seq: seq, Ciphertext: ct,
		EncBlob: encBlob, KEMSuite: meta.KEMSuite, ManifestJSON: manifest,
		CreatedAtMs: meta.CreatedAtMs,
	}, meta, nil
}
