// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/security/egress"
)

var (
	// ErrSourceHostNotAllowed is the canonical
	// source_host_not_allowed (403) condition (TP-IMP-0089/AC-110-03):
	// the source host is not on the configured allowlist.
	ErrSourceHostNotAllowed = errors.New("registry: source host not allowed")
	// ErrGitArchiveNotFound means no same-host archive endpoint answered
	// for the pinned ref (404 on every candidate).
	ErrGitArchiveNotFound = errors.New("registry: git archive not found at pinned ref")
	// ErrInvalidGitArchive means the fetched archive is malformed,
	// oversized, traverses paths, or lacks exactly one .tpkg artifact.
	ErrInvalidGitArchive = errors.New("registry: invalid git archive")
	// ErrGitCredentialScope means sealed git credentials do not match
	// the requested source host.
	ErrGitCredentialScope = errors.New("registry: git credentials do not match source host")
)

const (
	// MaxGitArchiveCompressedBytes bounds one pinned-ref archive fetch.
	MaxGitArchiveCompressedBytes   int64 = 64 << 20
	maxGitArchiveEntries                 = 512
	maxGitArchiveUncompressedBytes       = 256 << 20
)

// GitCredentials carries Vault-sealed GIT_SOURCE_AUTH material for one
// exact source host. Buffers are zeroized after use.
type GitCredentials struct {
	Host     string
	Username []byte
	Password []byte
}

// Zeroize clears credential buffers after a git operation.
func (c *GitCredentials) Zeroize() {
	if c == nil {
		return
	}
	clear(c.Username)
	clear(c.Password)
	c.Username = nil
	c.Password = nil
}

// GitCredentialResolver resolves org-scoped sealed git credentials for
// an exact source host (bound audience = host).
type GitCredentialResolver interface {
	CredentialsForGit(context.Context, string, string) (*GitCredentials, error)
}

// GitArchiveResolver resolves commit-pinned git+https stage URIs
// (TP-IMP-0089/FEAT-110) without ever spawning a git or compiler
// subprocess: it fetches the same-host repository archive at the
// immutable ref through an SSRF-guarded client, extracts exactly one
// pre-built .tpkg under the requested subpath with archive guards,
// and snapshots digest-verified bytes for the installer lifecycle.
type GitArchiveResolver struct {
	credentials  GitCredentialResolver
	allowedHosts []string
	resolver     egress.HostResolver
	fetch        func(ctx context.Context, archiveURL string, credentials *GitCredentials) ([]byte, error)
}

// NewGitArchiveResolver creates a git resolver whose production
// transport is an exact-host SSRF-guarded client per source host.
// allowedHosts entries are exact hosts or "*.suffix" wildcards; an
// empty list denies every host (fail-closed, SA-L1).
func NewGitArchiveResolver(credentials GitCredentialResolver, allowedHosts []string) *GitArchiveResolver {
	return &GitArchiveResolver{credentials: credentials, allowedHosts: append([]string(nil), allowedHosts...), resolver: egress.NewStdHostResolver()}
}

// hostAllowed reports whether host matches the configured allowlist.
// Fail-closed (SA-L1/AC-110-03): an empty allowlist denies every host;
// operators opt in via TANPOPO_EXTENSION_SOURCE_HOSTS.
func (r *GitArchiveResolver) hostAllowed(host string) bool {
	if len(r.allowedHosts) == 0 {
		return false
	}
	host = strings.ToLower(strings.TrimSpace(host))
	for _, entry := range r.allowedHosts {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "*.") {
			suffix := entry[1:] // ".suffix"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
			continue
		}
		if host == entry {
			return true
		}
	}
	return false
}

// Resolve fetches the pinned-ref archive, extracts the single .tpkg
// under the subpath, verifies its SHA-256 against expectedSHA256, and
// returns a private snapshot request. Caller invokes cleanup after
// the installer consumes the snapshot.
func (r *GitArchiveResolver) Resolve(ctx context.Context, orgID, sourceURI, expectedSHA256 string) (*installer.StageInstallRequest, func(), error) {
	if r == nil {
		return nil, nil, fmt.Errorf("%w: git archive resolver is not configured", ErrInvalidGitArchive)
	}
	if strings.TrimSpace(orgID) == "" {
		return nil, nil, fmt.Errorf("%w: organization scope is required", ErrInvalidGitArchive)
	}
	parsed, err := installer.ParseGitSourceURI(sourceURI)
	if err != nil {
		return nil, nil, err
	}
	repoURL, err := url.Parse(parsed.RepoURL)
	if err != nil || repoURL.Hostname() == "" {
		return nil, nil, fmt.Errorf("%w: malformed git repository URL", ErrInvalidGitArchive)
	}
	host := repoURL.Host
	if !r.hostAllowed(repoURL.Hostname()) {
		return nil, nil, fmt.Errorf("%w: git source host %q is not allowlisted", ErrSourceHostNotAllowed, repoURL.Hostname())
	}
	want, err := decodeSHA256(expectedSHA256)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: expected SHA-256 must be lowercase 64-hex", installer.ErrDigestMismatch)
	}
	var credentials *GitCredentials
	if r.credentials != nil {
		credentials, err = r.credentials.CredentialsForGit(ctx, orgID, host)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve git credentials: %w", err)
		}
		if credentials != nil {
			defer credentials.Zeroize()
			if !strings.EqualFold(strings.TrimSpace(credentials.Host), host) {
				return nil, nil, ErrGitCredentialScope
			}
		}
	}
	archiveURLs := gitArchiveURLs(parsed)
	fetch := r.fetch
	if fetch == nil {
		fetch = r.guardedFetch
	}
	var raw []byte
	var fetchErr error
	for _, archiveURL := range archiveURLs {
		raw, fetchErr = fetch(ctx, archiveURL, credentials)
		if fetchErr == nil {
			break
		}
		if !errors.Is(fetchErr, ErrGitArchiveNotFound) {
			return nil, nil, fetchErr
		}
	}
	if fetchErr != nil {
		return nil, nil, fmt.Errorf("%w: no same-host archive endpoint answered at pinned ref", ErrGitArchiveNotFound)
	}
	// raw archive bytes are not secret material; the .tpkg snapshot is
	// written to a private temp file below. Do not clear raw here:
	// injected fetchers may hand back shared buffers.

	files, err := readGitArchiveTarGz(raw)
	if err != nil {
		return nil, nil, err
	}
	files = stripCommonArchivePrefix(files)
	tpkgBody, err := locateGitTpkg(files, parsed.Subpath)
	if err != nil {
		return nil, nil, err
	}
	sum := sha256Of(tpkgBody)
	if subtle.ConstantTimeCompare(sum, want) != 1 {
		return nil, nil, fmt.Errorf("%w: git .tpkg digest mismatch", installer.ErrDigestMismatch)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	snapshotPath, cleanup, err := writePrivateSnapshot(tpkgBody, ".tpkg")
	if err != nil {
		return nil, nil, err
	}
	return &installer.StageInstallRequest{
		ArchivePath: snapshotPath,
		Source: installer.SourceSpec{
			Kind:           installer.SourceKindGit,
			URI:            strings.TrimSpace(sourceURI),
			Ref:            parsed.Ref,
			ExpectedSHA256: expectedSHA256,
		},
	}, cleanup, nil
}

// gitArchiveURLs derives same-host archive endpoints for the pinned
// ref: GitLab (/−/archive/…/<repo>-<ref>.tar.gz) first, then
// Gitea/Forgejo (/archive/<ref>.tar.gz). No cross-host redirects are
// followed by the guarded transport.
func gitArchiveURLs(parsed installer.GitSourceURI) []string {
	repo := strings.TrimSuffix(strings.TrimSuffix(parsed.RepoURL, "/"), ".git")
	base := path.Base(repo)
	ref := parsed.Ref
	return []string{
		repo + "/-/archive/" + ref + "/" + base + "-" + ref + ".tar.gz",
		repo + "/archive/" + ref + ".tar.gz",
	}
}

func sha256Of(body []byte) []byte {
	sum := sha256.Sum256(body)
	return sum[:]
}

func writePrivateSnapshot(body []byte, suffix string) (string, func(), error) {
	archive, err := os.CreateTemp("", "tanpopo-git-*"+suffix)
	if err != nil {
		return "", nil, fmt.Errorf("create private git archive snapshot: %w", err)
	}
	snapshotPath := archive.Name()
	cleanup := func() { _ = os.Remove(snapshotPath) }
	// os.CreateTemp already creates the snapshot 0600 (O_EXCL).
	if _, err := archive.Write(body); err != nil {
		_ = archive.Close()
		cleanup()
		return "", nil, fmt.Errorf("write git archive snapshot: %w", err)
	}
	if err := archive.Sync(); err != nil {
		_ = archive.Close()
		cleanup()
		return "", nil, fmt.Errorf("sync git archive snapshot: %w", err)
	}
	if err := archive.Close(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("close git archive snapshot: %w", err)
	}
	return snapshotPath, cleanup, nil
}

// guardedFetch fetches one archive URL through an exact-host
// SSRF-guarded client (same-host redirects only, bounded body).
func (r *GitArchiveResolver) guardedFetch(ctx context.Context, archiveURL string, credentials *GitCredentials) ([]byte, error) {
	u, err := url.Parse(archiveURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("%w: invalid git archive URL", ErrInvalidGitArchive)
	}
	if !r.hostAllowed(u.Hostname()) {
		return nil, fmt.Errorf("%w: git archive host %q is not allowlisted", ErrSourceHostNotAllowed, u.Hostname())
	}
	portNum := 443
	if rawPort := u.Port(); rawPort != "" {
		portNum, err = strconv.Atoi(rawPort)
		if err != nil || portNum < 1 || portNum > 65535 {
			return nil, fmt.Errorf("%w: invalid git archive port", ErrInvalidGitArchive)
		}
	}
	resolver := r.resolver
	if resolver == nil {
		resolver = egress.NewStdHostResolver()
	}
	client, err := egress.NewGuardedHTTPClient(egress.ClientConfig{
		Policy:                   egress.Policy{AllowedHosts: []string{u.Hostname()}, AllowedPorts: []int{portNum}, RequireTLS: true},
		Resolver:                 resolver,
		Timeout:                  60 * time.Second,
		MaxRedirects:             3,
		DenyCrossOriginRedirects: true,
	})
	if err != nil {
		return nil, fmt.Errorf("configure guarded git client: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot construct git archive request", ErrInvalidGitArchive)
	}
	request.Header.Set("Accept", "application/gzip")
	if credentials != nil && len(credentials.Username) > 0 && len(credentials.Password) > 0 {
		request.SetBasicAuth(string(credentials.Username), string(credentials.Password))
		defer request.Header.Del("Authorization")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, ErrGitArchiveNotFound
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry: git archive endpoint returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxGitArchiveCompressedBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > MaxGitArchiveCompressedBytes {
		clear(body)
		return nil, fmt.Errorf("%w: git archive exceeds size limit", ErrInvalidGitArchive)
	}
	return body, nil
}

// readGitArchiveTarGz safely unpacks a bounded tar.gz into memory:
// regular files only, cleaned relative paths, entry/byte ceilings.
func readGitArchiveTarGz(raw []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid gzip archive", ErrInvalidGitArchive)
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, maxGitArchiveUncompressedBytes+1024*1024))
	files := make(map[string][]byte)
	var total int64
	for {
		hdr, herr := tr.Next()
		if errors.Is(herr, io.EOF) {
			break
		}
		if herr != nil {
			return nil, fmt.Errorf("%w: corrupt tar framing", ErrInvalidGitArchive)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue // directories and special entries are ignored, never extracted
		}
		if len(files) >= maxGitArchiveEntries {
			return nil, fmt.Errorf("%w: git archive exceeds entry limit", ErrInvalidGitArchive)
		}
		clean := path.Clean("/" + strings.TrimPrefix(hdr.Name, "/"))
		if clean == "/" || clean == "." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("%w: unsafe archive entry %q", ErrInvalidGitArchive, hdr.Name)
		}
		rel := strings.TrimPrefix(clean, "/")
		body, rerr := io.ReadAll(io.LimitReader(tr, MaxGitArchiveCompressedBytes+1))
		if rerr != nil {
			return nil, fmt.Errorf("%w: read archive entry %q", ErrInvalidGitArchive, rel)
		}
		total += int64(len(body))
		if total > maxGitArchiveUncompressedBytes {
			return nil, fmt.Errorf("%w: git archive exceeds uncompressed limit", ErrInvalidGitArchive)
		}
		files[rel] = body
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: git archive contains no files", ErrInvalidGitArchive)
	}
	return files, nil
}

// stripCommonArchivePrefix removes a single wrapper directory shared
// by every entry (GitLab/Gitea archives wrap in <repo>-<ref>/).
func stripCommonArchivePrefix(files map[string][]byte) map[string][]byte {
	prefix := ""
	for name := range files {
		first, _, found := strings.Cut(name, "/")
		if !found {
			return files // a root-level file: no wrapper to strip
		}
		if prefix == "" {
			prefix = first
		} else if prefix != first {
			return files
		}
	}
	if prefix == "" {
		return files
	}
	out := make(map[string][]byte, len(files))
	for name, body := range files {
		out[strings.TrimPrefix(name, prefix+"/")] = body
	}
	return out
}

// locateGitTpkg finds the single .tpkg artifact under subpath. Raw
// source trees without any .tpkg (or .wasm) fail with the canonical
// prebuilt-artifact error; ambiguous layouts fail closed as invalid.
func locateGitTpkg(files map[string][]byte, subpath string) ([]byte, error) {
	prefix := ""
	if subpath != "" {
		prefix = subpath + "/"
	}
	var matches []string
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
		if strings.HasSuffix(name, ".tpkg") && (subpath == "" || name == subpath || strings.HasPrefix(name, prefix)) {
			matches = append(matches, name)
		}
	}
	if len(matches) == 1 {
		return files[matches[0]], nil
	}
	if len(matches) == 0 {
		if err := installer.ValidatePrebuiltArtifactEntries(names); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: no .tpkg artifact under git subpath %q", ErrInvalidGitArchive, subpath)
	}
	return nil, fmt.Errorf("%w: multiple .tpkg artifacts under git subpath %q; pin the exact file", ErrInvalidGitArchive, subpath)
}
