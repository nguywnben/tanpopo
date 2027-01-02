// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package worm

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// HTTPDoer is the injected transport satisfied by *http.Client. The
// concrete client MUST be SSRF-guarded by the wiring layer
// (CONSTRAINTS.md egress floor); this package never constructs one.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// HeaderFunc injects authentication/transport headers (for example a
// SigV4 signer or a cloud IAM bearer) into each sink request.
type HeaderFunc func(req *http.Request)

// CloudObjectLockSink is the Mode C CLOUD_OBJECT_LOCK_* backend for
// S3-compatible stores: sealed bytes are PUT with
// x-amz-object-lock-mode, the manifest as a sibling object, and
// listing uses ListObjectsV2 XML. GCS/Azure deployments map the same
// port onto their immutable-storage APIs behind HeaderFunc transport
// injection; live-provider evidence is operator-verified, never
// claimed by this slice's hermetic tests.
type CloudObjectLockSink struct {
	BaseURL   string
	Bucket    string
	Client    HTTPDoer
	LockMode  string // COMPLIANCE (default) or GOVERNANCE
	Headers   HeaderFunc
	manifests map[string][]byte
}

// NewCloudObjectLockSink validates configuration; Client is required
// (never http.DefaultClient).
func NewCloudObjectLockSink(baseURL, bucket string, client HTTPDoer, lockMode string) (*CloudObjectLockSink, error) {
	if strings.TrimSpace(baseURL) == "" || strings.TrimSpace(bucket) == "" {
		return nil, fmt.Errorf("%w: cloud base URL and bucket are required", ErrInvalidWormInput)
	}
	if client == nil {
		return nil, fmt.Errorf("%w: cloud client must be injected (SSRF-guarded), never a default client", ErrInvalidWormInput)
	}
	if lockMode == "" {
		lockMode = "COMPLIANCE"
	}
	if lockMode != "COMPLIANCE" && lockMode != "GOVERNANCE" {
		return nil, fmt.Errorf("%w: unsupported object lock mode %q", ErrInvalidWormInput, lockMode)
	}
	if _, err := url.Parse(baseURL); err != nil {
		return nil, fmt.Errorf("%w: parse cloud base URL: %v", ErrInvalidWormInput, err)
	}
	return &CloudObjectLockSink{
		BaseURL: strings.TrimSuffix(baseURL, "/"), Bucket: bucket,
		Client: client, LockMode: lockMode, manifests: map[string][]byte{},
	}, nil
}

func (s *CloudObjectLockSink) objectURL(orgID, matterID string, seq int64, suffix string) string {
	return fmt.Sprintf("%s/%s/%s/%s/%d%s", s.BaseURL, url.PathEscape(s.Bucket), url.PathEscape(orgID), url.PathEscape(matterID), seq, suffix)
}

func (s *CloudObjectLockSink) do(req *http.Request) (*http.Response, error) {
	if s.Headers != nil {
		s.Headers(req)
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWormSinkUnavailable, err)
	}
	return resp, nil
}

func requireOK(resp *http.Response, op string) error {
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("%w: %s returned %s", ErrWormSinkUnavailable, op, resp.Status)
}

// Put stores ciphertext (with Object Lock) and manifest objects.
func (s *CloudObjectLockSink) Put(ctx context.Context, obj Object) (Receipt, error) {
	if s == nil || s.Client == nil {
		return Receipt{}, fmt.Errorf("%w: cloud sink not configured", ErrWormSinkUnavailable)
	}
	if err := validateObject(obj); err != nil {
		return Receipt{}, err
	}
	metas, err := s.List(ctx, obj.OrgID, obj.MatterID)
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
	sha := manifestSHA(obj.ManifestJSON)
	created := obj.CreatedAtMs
	if created == 0 {
		created = NowMsDefault()
	}
	binURL := s.objectURL(obj.OrgID, obj.MatterID, obj.Seq, ".bin")
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPut, binURL, bytes.NewReader(obj.Ciphertext))
	if rerr != nil {
		return Receipt{}, fmt.Errorf("worm: build PUT: %w", rerr)
	}
	req.Header.Set("x-amz-object-lock-mode", s.LockMode)
	req.Header.Set("x-amz-legal-hold", "ON")
	req.Header.Set("x-amz-meta-manifest-sha256", sha)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, derr := s.do(req)
	if derr != nil {
		return Receipt{}, derr
	}
	etag := TrimETag(resp.Header.Get("ETag"))
	if kerr := requireOK(resp, "PUT object"); kerr != nil {
		return Receipt{}, kerr
	}
	if len(obj.EncBlob) > 0 {
		encURL := s.objectURL(obj.OrgID, obj.MatterID, obj.Seq, ".enc")
		ereq, rerr := http.NewRequestWithContext(ctx, http.MethodPut, encURL, bytes.NewReader(obj.EncBlob))
		if rerr != nil {
			return Receipt{}, fmt.Errorf("worm: build enc PUT: %w", rerr)
		}
		ereq.Header.Set("x-amz-object-lock-mode", s.LockMode)
		eres, derr := s.do(ereq)
		if derr != nil {
			return Receipt{}, derr
		}
		if kerr := requireOK(eres, "PUT enc"); kerr != nil {
			return Receipt{}, kerr
		}
	}
	manURL := s.objectURL(obj.OrgID, obj.MatterID, obj.Seq, ".manifest")
	mreq, rerr := http.NewRequestWithContext(ctx, http.MethodPut, manURL, bytes.NewReader(obj.ManifestJSON))
	if rerr != nil {
		return Receipt{}, fmt.Errorf("worm: build manifest PUT: %w", rerr)
	}
	mreq.Header.Set("x-amz-object-lock-mode", s.LockMode)
	mreq.Header.Set("Content-Type", "application/json")
	mresp, derr := s.do(mreq)
	if derr != nil {
		return Receipt{}, derr
	}
	if kerr := requireOK(mresp, "PUT manifest"); kerr != nil {
		return Receipt{}, kerr
	}
	key := obj.OrgID + "/" + obj.MatterID + "/" + strconv.FormatInt(obj.Seq, 10)
	s.manifests[key] = append([]byte(nil), obj.ManifestJSON...)
	return Receipt{
		Meta: Meta{
			OrgID: obj.OrgID, MatterID: obj.MatterID, Seq: obj.Seq,
			ManifestSHA256: sha, PrevManifestSHA: prevSHA, StorageURI: binURL,
			ETag: etag, KEMSuite: obj.KEMSuite, CreatedAtMs: created,
		},
		ManifestSHA256: sha, PrevManifestSHA: prevSHA,
	}, nil
}

type s3ListResult struct {
	XMLName  xml.Name `xml:"ListBucketResult"`
	Contents []struct {
		Key  string `xml:"Key"`
		ETag string `xml:"ETag"`
	} `xml:"Contents"`
}

func (s *CloudObjectLockSink) getBytes(ctx context.Context, rawURL string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("worm: build GET: %w", err)
	}
	resp, derr := s.do(req)
	if derr != nil {
		return nil, nil, derr
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, nil, fmt.Errorf("%w: GET %s returned %s", ErrWormSinkUnavailable, rawURL, resp.Status)
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 33<<20))
	if rerr != nil {
		return nil, nil, fmt.Errorf("worm: read GET body: %w", rerr)
	}
	return body, resp.Header, nil
}

// List enumerates archived sequences via ListObjectsV2 and chains
// manifest hashes in sequence order.
func (s *CloudObjectLockSink) List(ctx context.Context, orgID, matterID string) ([]Meta, error) {
	if s == nil || s.Client == nil {
		return nil, fmt.Errorf("%w: cloud sink not configured", ErrWormSinkUnavailable)
	}
	if !ValidID(orgID) || !ValidID(matterID) {
		return nil, fmt.Errorf("%w: org_id and matter_id must be single path segments", ErrInvalidWormInput)
	}
	prefix := url.PathEscape(orgID) + "/" + url.PathEscape(matterID) + "/"
	listURL := fmt.Sprintf("%s/%s?list-type=2&prefix=%s", s.BaseURL, url.PathEscape(s.Bucket), url.QueryEscape(prefix))
	body, _, err := s.getBytes(ctx, listURL)
	if err != nil {
		return nil, err
	}
	var parsed s3ListResult
	if xerr := xml.Unmarshal(body, &parsed); xerr != nil {
		return nil, fmt.Errorf("%w: parse list response: %v", ErrWormSinkUnavailable, xerr)
	}
	var seqs []int64
	etags := map[int64]string{}
	for _, c := range parsed.Contents {
		if !strings.HasSuffix(c.Key, ".bin") {
			continue
		}
		base := strings.TrimSuffix(c.Key, ".bin")
		parts := strings.Split(base, "/")
		seq, perr := strconv.ParseInt(parts[len(parts)-1], 10, 64)
		if perr != nil {
			continue
		}
		seqs = append(seqs, seq)
		etags[seq] = TrimETag(c.ETag)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	var metas []Meta
	prevSHA := ""
	for _, seq := range seqs {
		manifest, _, gerr := s.getBytes(ctx, s.objectURL(orgID, matterID, seq, ".manifest"))
		if gerr != nil {
			return nil, gerr
		}
		sha := manifestSHA(manifest)
		key := orgID + "/" + matterID + "/" + strconv.FormatInt(seq, 10)
		s.manifests[key] = manifest
		metas = append(metas, Meta{
			OrgID: orgID, MatterID: matterID, Seq: seq,
			ManifestSHA256: sha, PrevManifestSHA: prevSHA,
			StorageURI: s.objectURL(orgID, matterID, seq, ".bin"),
			ETag:       etags[seq],
		})
		prevSHA = sha
	}
	return metas, nil
}

// Get returns one archived object and its metadata.
func (s *CloudObjectLockSink) Get(ctx context.Context, orgID, matterID string, seq int64) (Object, Meta, error) {
	metas, err := s.List(ctx, orgID, matterID)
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
	ct, _, gerr := s.getBytes(ctx, s.objectURL(orgID, matterID, seq, ".bin"))
	if gerr != nil {
		return Object{}, Meta{}, gerr
	}
	encBlob, _, _ := s.getBytes(ctx, s.objectURL(orgID, matterID, seq, ".enc"))
	key := orgID + "/" + matterID + "/" + strconv.FormatInt(seq, 10)
	manifest := s.manifests[key]
	if manifest == nil {
		manifest, _, gerr = s.getBytes(ctx, s.objectURL(orgID, matterID, seq, ".manifest"))
		if gerr != nil {
			return Object{}, Meta{}, gerr
		}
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

// ManifestSHAHex is exported for caller-side receipt binding.
func ManifestSHAHex(manifestJSON []byte) string { return manifestSHA(manifestJSON) }

// DecodeHexSHA validates a hex sha256 string shape.
func DecodeHexSHA(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}
