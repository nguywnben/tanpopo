// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0060 workforce federation handlers (FEAT-061..064): IdP CRUD +
// handshake test, tenant-namespaced OIDC/SAML SSO, SCIM token admin,
// WIF trust-policy CRUD + RFC 8693 STS exchange, and policy-as-code
// validate / reset-to-parent endpoints. All admin-session routes keep
// CSRF + If-Match guards via central dispatch; Bearer provisioning
// planes (SCIM/STS) authenticate inside their handlers.
package http

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/iam/oidc"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/saml"
	"github.com/nguywnben/tanpopo/internal/iam/scim"
	"github.com/nguywnben/tanpopo/internal/iam/wif"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	policyengine "github.com/nguywnben/tanpopo/internal/policy/engine"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

var idpSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func fedRandomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "idp_" + hex.EncodeToString(b), nil
}

// srbRandomID mints role-binding IDs for federation-sync-derived bindings.
// The srb_ prefix is the ownership marker reconcile uses to distinguish
// sync-managed bindings from manually granted ones.
func srbRandomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "srb_" + hex.EncodeToString(b), nil
}

// --- Identity provider CRUD -------------------------------------------------

type idpDTO struct {
	ID                 string                  `json:"id"`
	ProtocolKind       string                  `json:"protocol_kind"`
	Slug               string                  `json:"slug"`
	DisplayName        string                  `json:"display_name"`
	IssuerURL          string                  `json:"issuer_url"`
	SSOURL             string                  `json:"sso_url"`
	ACSURL             string                  `json:"acs_url"`
	MetadataURL        string                  `json:"metadata_url,omitempty"`
	ClientID           string                  `json:"client_id,omitempty"`
	SecretCredentialID string                  `json:"secret_credential_id,omitempty"`
	PinnedCertSHA256s  []string                `json:"pinned_cert_sha256s,omitempty"`
	GroupRoleMappings  []oidc.GroupRoleMapping `json:"group_role_mappings,omitempty"`
	EnforceSSOOnly     *bool                   `json:"enforce_sso_only,omitempty"`
	HandshakeVerified  bool                    `json:"handshake_verified"`
	Enabled            *bool                   `json:"enabled,omitempty"`
	Version            int64                   `json:"version"`
}

func federationToDTO(f *oidc.Federation) idpDTO {
	dto := idpDTO{
		ID: f.ID, ProtocolKind: f.ProtocolKind, Slug: f.Slug, DisplayName: f.DisplayName,
		IssuerURL: f.IssuerURL, SSOURL: f.SSOURL, ACSURL: f.ACSURL,
		PinnedCertSHA256s: f.PinnedCertSHA256s, GroupRoleMappings: f.GroupMappings,
		HandshakeVerified: f.HandshakeVerified, Version: f.Version,
	}
	if f.MetadataURL != nil {
		dto.MetadataURL = *f.MetadataURL
	}
	if f.ClientID != nil {
		dto.ClientID = *f.ClientID
	}
	if f.SecretCredentialID != nil {
		dto.SecretCredentialID = *f.SecretCredentialID
	}
	enforce := f.EnforceSSOOnly
	dto.EnforceSSOOnly = &enforce
	enabled := f.Enabled
	dto.Enabled = &enabled
	return dto
}

// isLoopbackHostName reports whether host is localhost or a loopback IP.
func isLoopbackHostName(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isHTTPSorLoopbackURL validates an absolute URL whose scheme is https, or
// http toward a loopback host only.
func isHTTPSorLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		return isLoopbackHostName(u.Hostname())
	default:
		return false
	}
}

func xmlAttrEscape(s string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;")
	return replacer.Replace(s)
}

func validateIdPDTO(w http.ResponseWriter, r *http.Request, dto *idpDTO, existing *oidc.Federation) bool {
	kind := strings.ToUpper(strings.TrimSpace(dto.ProtocolKind))
	if existing == nil {
		if kind != "OIDC_PKCE" && kind != "SAML_2_0" {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "protocol_kind must be OIDC_PKCE or SAML_2_0", false, nil)
			return false
		}
		if !idpSlugRe.MatchString(dto.Slug) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "slug must match ^[a-z0-9][a-z0-9-]{0,62}$", false, nil)
			return false
		}
	}
	if strings.TrimSpace(dto.DisplayName) == "" || len(dto.DisplayName) > 128 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "display_name (<=128) is required", false, nil)
		return false
	}
	// SA-01: federation trust-anchor URLs must be HTTPS (loopback http is
	// permitted for hermetic/self-hosted IdPs, mirroring the WIF issuer
	// standard). Plain-http public issuers would let a network attacker
	// substitute discovery/metadata/JWKS documents.
	urlFields := []struct {
		name, val string
		required  bool
	}{
		{"issuer_url", dto.IssuerURL, existing == nil},
		{"sso_url", dto.SSOURL, existing == nil && kind == "SAML_2_0"}, // OIDC discovery supplies endpoints
		{"acs_url", dto.ACSURL, false},
		{"metadata_url", dto.MetadataURL, false},
	}
	for _, uf := range urlFields {
		v := strings.TrimSpace(uf.val)
		if v == "" {
			if uf.required {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", uf.name+" is required", false, nil)
				return false
			}
			continue
		}
		if !isHTTPSorLoopbackURL(v) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", uf.name+" must use https (http permitted only for loopback)", false, nil)
			return false
		}
	}
	if err := oidc.ValidateFederationMappings(dto.GroupRoleMappings); err != nil {
		if errors.Is(err, oidc.ErrRoleCeilingExceeded) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "role_ceiling_exceeded", "invalid_request_error", err.Error(), false, nil)
		} else {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
		}
		return false
	}
	if dto.EnforceSSOOnly != nil && *dto.EnforceSSOOnly {
		verified := existing != nil && existing.HandshakeVerified
		if !verified {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "sso_handshake_not_verified", "invalid_request_error", "enforce_sso_only requires a verified IdP handshake (POST /identity-providers/{id}/test first)", false, nil)
			return false
		}
	}
	return true
}

func (s *Server) handleListIdPs(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionIdPRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	feds, err := s.fedRegistry.List(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing identity providers", true, nil)
		return
	}
	out := make([]idpDTO, 0, len(feds))
	for _, f := range feds {
		out = append(out, federationToDTO(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"identity_providers": out})
}

func (s *Server) handleGetIdP(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionIdPRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	fed, err := s.fedRegistry.GetByID(r.Context(), orgID, strings.TrimSpace(r.PathValue("idpId")))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "identity provider not found", false, nil)
		return
	}
	out := federationToDTO(fed)
	w.Header().Set("ETag", FormatETag(out.Version))
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateIdP(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var dto idpDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &dto) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionIdPWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !validateIdPDTO(w, r, &dto, nil) {
		return
	}
	id, err := fedRandomID()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed allocating identity provider id", true, nil)
		return
	}
	now := s.nowMs()
	enforce := false
	if dto.EnforceSSOOnly != nil {
		enforce = *dto.EnforceSSOOnly
	}
	enabled := true
	if dto.Enabled != nil {
		enabled = *dto.Enabled
	}
	mappingsJSON, _ := json.Marshal(dto.GroupRoleMappings)
	if dto.GroupRoleMappings == nil {
		mappingsJSON = []byte("[]")
	}
	pinned := dto.PinnedCertSHA256s
	if pinned == nil {
		pinned = []string{}
	}
	pinnedJSON, _ := json.Marshal(pinned)
	_, err = s.db.ExecContext(r.Context(), s.rebind(`
		INSERT INTO idp_federations (id, org_id, protocol_kind, slug, display_name, issuer_url, sso_url, acs_url,
			client_id, secret_credential_id, metadata_url, pinned_cert_sha256s_json, group_role_mappings_json,
			enforce_sso_only, handshake_verified, enabled, version, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 1, ?, ?)`),
		id, orgID, strings.ToUpper(strings.TrimSpace(dto.ProtocolKind)), dto.Slug, strings.TrimSpace(dto.DisplayName),
		strings.TrimSpace(dto.IssuerURL), strings.TrimSpace(dto.SSOURL), strings.TrimSpace(dto.ACSURL),
		nullStr(dto.ClientID), nullStr(dto.SecretCredentialID), nullStr(dto.MetadataURL),
		string(pinnedJSON), string(mappingsJSON), port.BoolVal(s.dialect, enforce), port.BoolVal(s.dialect, enabled), now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", "identity provider slug already exists", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed creating identity provider", true, nil)
		return
	}
	fed, err := s.fedRegistry.GetByID(r.Context(), orgID, id)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading identity provider", true, nil)
		return
	}
	out := federationToDTO(fed)
	w.Header().Set("ETag", FormatETag(out.Version))
	writeJSON(w, http.StatusCreated, out)
}

func nullStr(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.TrimSpace(s)
}

func (s *Server) handleUpdateIdP(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var dto idpDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &dto) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionIdPWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	id := strings.TrimSpace(r.PathValue("idpId"))
	cur, err := s.fedRegistry.GetByID(r.Context(), orgID, id)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "identity provider not found", false, nil)
		return
	}
	expectedVer, okVer := requireIfMatch(w, r)
	if !okVer {
		return
	}
	if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, federationToDTO(cur))
		return
	}
	// PATCH semantics: empty display_name keeps current (title immutable fields ignored).
	if strings.TrimSpace(dto.DisplayName) == "" {
		dto.DisplayName = cur.DisplayName
	}
	if !validateIdPDTO(w, r, &dto, cur) {
		return
	}
	enforce := cur.EnforceSSOOnly
	if dto.EnforceSSOOnly != nil {
		enforce = *dto.EnforceSSOOnly
	}
	enabled := cur.Enabled
	if dto.Enabled != nil {
		enabled = *dto.Enabled
	}
	// Turning enforce on is also gated on verified handshake.
	if enforce && !cur.HandshakeVerified {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "sso_handshake_not_verified", "invalid_request_error", "enforce_sso_only requires a verified IdP handshake", false, nil)
		return
	}
	mappings := dto.GroupRoleMappings
	if mappings == nil {
		mappings = cur.GroupMappings
	}
	mappingsJSON, _ := json.Marshal(mappings)
	pinned := dto.PinnedCertSHA256s
	if pinned == nil {
		pinned = cur.PinnedCertSHA256s
	}
	pinnedJSON, _ := json.Marshal(pinned)
	now := s.nowMs()
	res, err := s.db.ExecContext(r.Context(), s.rebind(`
		UPDATE idp_federations SET display_name = ?, issuer_url = ?, sso_url = ?, acs_url = ?,
			client_id = ?, secret_credential_id = ?, metadata_url = ?, pinned_cert_sha256s_json = ?,
			group_role_mappings_json = ?, enforce_sso_only = ?, enabled = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		strings.TrimSpace(dto.DisplayName), orStr(dto.IssuerURL, cur.IssuerURL), orStr(dto.SSOURL, cur.SSOURL),
		orStr(dto.ACSURL, cur.ACSURL), nullStr(dto.ClientID), nullStr(dto.SecretCredentialID), nullStr(dto.MetadataURL),
		string(pinnedJSON), string(mappingsJSON), port.BoolVal(s.dialect, enforce), port.BoolVal(s.dialect, enabled),
		now, orgID, id, expectedVer)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed updating identity provider", true, nil)
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		writeOptimisticConflict(w, r, cur.Version, federationToDTO(cur))
		return
	}
	updated, err := s.fedRegistry.GetByID(r.Context(), orgID, id)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading identity provider", true, nil)
		return
	}
	out := federationToDTO(updated)
	w.Header().Set("ETag", FormatETag(out.Version))
	writeJSON(w, http.StatusOK, out)
}

func orStr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimSpace(v)
}

func (s *Server) handleDeleteIdP(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionIdPWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	id := strings.TrimSpace(r.PathValue("idpId"))
	cur, err := s.fedRegistry.GetByID(r.Context(), orgID, id)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "identity provider not found", false, nil)
		return
	}
	if expectedVer, okVer := requireIfMatch(w, r); !okVer {
		_ = expectedVer
		return
	} else if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, federationToDTO(cur))
		return
	}
	if _, err := s.db.ExecContext(r.Context(), s.rebind(`DELETE FROM idp_federations WHERE org_id = ? AND id = ?`), orgID, id); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed deleting identity provider", true, nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestIdP(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionIdPWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	id := strings.TrimSpace(r.PathValue("idpId"))
	fed, err := s.fedRegistry.GetByID(r.Context(), orgID, id)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "identity provider not found", false, nil)
		return
	}
	var fingerprints []string
	switch strings.ToUpper(fed.ProtocolKind) {
	case "OIDC_PKCE":
		if err := s.fedRegistry.VerifyHandshake(r.Context(), fed); err != nil {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "sso_handshake_failed", "invalid_request_error", "OIDC discovery/JWKS handshake failed", false, nil)
			return
		}
	case "SAML_2_0":
		certs, ferr := s.fetchSAMLMetadataCerts(r.Context(), fed)
		if ferr != nil || len(certs) == 0 {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "sso_handshake_failed", "invalid_request_error", "SAML metadata fetch failed or contains no signing certificates", false, nil)
			return
		}
		for _, c := range certs {
			fingerprints = append(fingerprints, saml.CertFingerprintSHA256(c))
		}
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unknown protocol_kind", false, nil)
		return
	}
	now := s.nowMs()
	if len(fingerprints) > 0 {
		merged := mergeFingerprints(fed.PinnedCertSHA256s, fingerprints)
		mergedJSON, _ := json.Marshal(merged)
		_, _ = s.db.ExecContext(r.Context(), s.rebind(`
			UPDATE idp_federations SET handshake_verified = ?, pinned_cert_sha256s_json = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ?`), port.BoolVal(s.dialect, true), string(mergedJSON), now, orgID, id)
		fingerprints = merged
	} else {
		_, _ = s.db.ExecContext(r.Context(), s.rebind(`
			UPDATE idp_federations SET handshake_verified = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ?`), port.BoolVal(s.dialect, true), now, orgID, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"handshake_verified":  true,
		"pinned_cert_sha256s": fingerprints,
		"protocol_kind":       fed.ProtocolKind,
	})
}

func mergeFingerprints(existing, add []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range append(append([]string{}, existing...), add...) {
		f = strings.ToLower(strings.TrimSpace(f))
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// fetchSAMLMetadataCerts fetches IdP metadata through an SSRF-guarded
// client pinned to the metadata host (fallback: SSO URL when it is not
// itself a metadata document is NOT guessed; metadata_url is required
// for SAML unless sso_url path contains "metadata").
func (s *Server) fetchSAMLMetadataCerts(ctx context.Context, fed *oidc.Federation) ([]*x509.Certificate, error) {
	metaURL := ""
	if fed.MetadataURL != nil {
		metaURL = strings.TrimSpace(*fed.MetadataURL)
	}
	if metaURL == "" && strings.Contains(strings.ToLower(fed.SSOURL), "metadata") {
		metaURL = fed.SSOURL
	}
	if metaURL == "" {
		return nil, fmt.Errorf("saml metadata_url is required")
	}
	u, err := url.Parse(metaURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid metadata_url")
	}
	var pol egress.Policy
	if s.fedEgressPolicy() != nil {
		pol = *s.fedEgressPolicy()
	} else {
		pol = egress.Policy{AllowedHosts: []string{u.Host}, AllowPrivateIP: false, RequireTLS: !isLoopbackHostName(u.Hostname())}
	}
	client, err := egress.NewGuardedHTTPClient(egress.ClientConfig{Policy: pol, Timeout: 10 * time.Second, Resolver: s.hostResolver, DenyCrossOriginRedirects: true})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metadata endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 256*1024 {
		return nil, fmt.Errorf("metadata document exceeds size bound")
	}
	return saml.ParseMetadataSigningCerts(body)
}

func (s *Server) fedEgressPolicy() *egress.Policy { return s.federationEgressPolicy }

// --- Tenant-namespaced OIDC SSO ---------------------------------------------

func (s *Server) federationRedirectURI(r *http.Request, path string) string {
	scheme := "http"
	if s.oidcRequestIsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + path
}

func (s *Server) resolveFederationForLogin(w http.ResponseWriter, r *http.Request, kind string) *oidc.Federation {
	orgSlug := strings.TrimSpace(r.PathValue("orgSlug"))
	idpSlug := strings.TrimSpace(r.PathValue("idpSlug"))
	fed, err := s.fedRegistry.ResolveBySlug(r.Context(), orgSlug, idpSlug)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "identity provider not found", false, nil)
		return nil
	}
	if !strings.EqualFold(fed.ProtocolKind, kind) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "identity provider not found", false, nil)
		return nil
	}
	if err := oidc.CheckSSOGate(fed); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "sso_handshake_not_verified", "invalid_request_error", "SSO handshake has not been verified for this identity provider", false, nil)
		return nil
	}
	return fed
}

func (s *Server) handleOIDCFederationLogin(w http.ResponseWriter, r *http.Request) {
	fed := s.resolveFederationForLogin(w, r, "OIDC_PKCE")
	if fed == nil {
		return
	}
	orgSlug := strings.TrimSpace(r.PathValue("orgSlug"))
	idpSlug := strings.TrimSpace(r.PathValue("idpSlug"))
	callbackPath := "/admin/v1/auth/oidc/" + orgSlug + "/" + idpSlug + "/callback"
	provider, err := s.fedRegistry.ProviderFor(r.Context(), fed, s.federationRedirectURI(r, callbackPath))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "oidc_not_configured", "api_error", "enterprise OIDC SSO is not configured for this organization", true, nil)
		return
	}
	authURL, stateVal, err := provider.StartAuth(r.Context())
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "oidc_start_failed", "upstream_error", "failed initializing OIDC login flow", true, nil)
		return
	}
	isHTTPS := s.oidcRequestIsHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name: s.oidcStateCookieName(r), Value: s.computeOIDCStateCookieMAC(stateVal),
		Path: callbackPath, HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCFederationCallback(w http.ResponseWriter, r *http.Request) {
	fed := s.resolveFederationForLogin(w, r, "OIDC_PKCE")
	if fed == nil {
		return
	}
	orgSlug := strings.TrimSpace(r.PathValue("orgSlug"))
	idpSlug := strings.TrimSpace(r.PathValue("idpSlug"))
	callbackPath := "/admin/v1/auth/oidc/" + orgSlug + "/" + idpSlug + "/callback"
	provider, err := s.fedRegistry.ProviderFor(r.Context(), fed, s.federationRedirectURI(r, callbackPath))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "oidc_not_configured", "api_error", "enterprise OIDC SSO is not configured for this organization", true, nil)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	isHTTPS := s.oidcRequestIsHTTPS(r)
	cookieName := s.oidcStateCookieName(r)
	stateCookie, cerr := r.Cookie(cookieName)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: callbackPath, HttpOnly: true,
		Secure: isHTTPS, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	if cerr != nil || state == "" {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_oidc_token", "authentication_error", "missing or invalid OIDC login state cookie", false, nil)
		return
	}
	expectedMAC := s.computeOIDCStateCookieMAC(state)
	if !hmac.Equal([]byte(strings.TrimSpace(stateCookie.Value)), []byte(expectedMAC)) {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_oidc_token", "authentication_error", "OIDC login state binding mismatch", false, nil)
		return
	}
	res, err := provider.HandleCallback(r.Context(), code, state)
	if err != nil {
		switch {
		case errors.Is(err, oidc.ErrRoleCeilingExceeded):
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "role_ceiling_exceeded", "permission_error", "OIDC group mapping exceeds tenant role ceiling", false, nil)
		case errors.Is(err, oidc.ErrInvalidOIDCToken), errors.Is(err, oidc.ErrInvalidOIDCState):
			writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_oidc_token", "authentication_error", "invalid or untrusted OIDC identity token", false, nil)
		case errors.Is(err, oidc.ErrGroupMappingDenied):
			writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "OIDC identity has no mapped organization role", false, nil)
		case errors.Is(err, auth.ErrPrincipalInactive):
			writeErrorEnvelope(w, r, http.StatusForbidden, "principal_inactive", "permission_error", "OIDC principal is suspended or disabled", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "oidc_callback_failed", "upstream_error", "failed completing OIDC SSO login", true, nil)
		}
		return
	}
	http.SetCookie(w, res.Cookie)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", "/overview")
	w.WriteHeader(http.StatusFound)
}

// --- SAML SSO -----------------------------------------------------------------

func (s *Server) samlServiceFor(ctx context.Context, fed *oidc.Federation, acsURL string) (*saml.Service, error) {
	cacheKey := fed.ID + "|" + fmt.Sprint(fed.Version)
	s.samlMu.Lock()
	if svc, ok := s.samlSvcs[cacheKey]; ok {
		s.samlMu.Unlock()
		return svc, nil
	}
	s.samlMu.Unlock()
	certs, err := s.fetchSAMLMetadataCerts(ctx, fed)
	if err != nil {
		return nil, err
	}
	pinned := saml.FingerprintPinnedCerts(certs, fed.PinnedCertSHA256s)
	if len(pinned) == 0 {
		// Pinned-only invariant (saml.VerifyConfig): SAML login requires at
		// least one metadata certificate matching the federation's pinned
		// fingerprints. Never fall back to trusting whatever the metadata
		// endpoint currently serves.
		return nil, fmt.Errorf("saml: no metadata certificate matches pinned fingerprints (pin required for login)")
	}
	svc, err := saml.NewService(saml.Config{
		SPEntityID: "tanpopo-sp-" + fed.OrgID, ACSURL: acsURL, SSOURL: fed.SSOURL,
		IssuerEntityID: fed.IssuerURL, PinnedCerts: pinned,
	})
	if err != nil {
		return nil, err
	}
	s.samlMu.Lock()
	if s.samlSvcs == nil {
		s.samlSvcs = map[string]*saml.Service{}
	}
	s.samlSvcs[cacheKey] = svc
	s.samlMu.Unlock()
	return svc, nil
}

func (s *Server) samlCookieName(r *http.Request) string {
	if s.oidcRequestIsHTTPS(r) {
		return "__Host-tanpopo_saml_state"
	}
	return "tanpopo_saml_state"
}

func (s *Server) handleSAMLLogin(w http.ResponseWriter, r *http.Request) {
	fed := s.resolveFederationForLogin(w, r, "SAML_2_0")
	if fed == nil {
		return
	}
	orgSlug := strings.TrimSpace(r.PathValue("orgSlug"))
	idpSlug := strings.TrimSpace(r.PathValue("idpSlug"))
	acsPath := "/admin/v1/auth/saml/" + orgSlug + "/" + idpSlug + "/acs"
	acsURL := fed.ACSURL
	if strings.TrimSpace(acsURL) == "" {
		acsURL = s.federationRedirectURI(r, acsPath)
	}
	svc, err := s.samlServiceFor(r.Context(), fed, acsURL)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "saml_not_configured", "api_error", "SAML SSO trust anchors are unavailable", true, nil)
		return
	}
	redirectURL, _, relayState, err := svc.BeginAuthn()
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "saml_start_failed", "upstream_error", "failed initializing SAML login flow", true, nil)
		return
	}
	isHTTPS := s.oidcRequestIsHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name: s.samlCookieName(r), Value: relayState, Path: acsPath,
		HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (s *Server) handleSAMLACS(w http.ResponseWriter, r *http.Request) {
	fed := s.resolveFederationForLogin(w, r, "SAML_2_0")
	if fed == nil {
		return
	}
	orgSlug := strings.TrimSpace(r.PathValue("orgSlug"))
	idpSlug := strings.TrimSpace(r.PathValue("idpSlug"))
	acsPath := "/admin/v1/auth/saml/" + orgSlug + "/" + idpSlug + "/acs"
	acsURL := fed.ACSURL
	if strings.TrimSpace(acsURL) == "" {
		acsURL = s.federationRedirectURI(r, acsPath)
	}
	if err := r.ParseForm(); err != nil {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "saml_assertion_invalid", "authentication_error", "invalid SAML assertion", false, nil)
		return
	}
	samlResponse := r.Form.Get("SAMLResponse")
	relayState := r.Form.Get("RelayState")
	isHTTPS := s.oidcRequestIsHTTPS(r)
	cookieName := s.samlCookieName(r)
	stateCookie, cerr := r.Cookie(cookieName)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: acsPath, HttpOnly: true,
		Secure: isHTTPS, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	if cerr != nil || relayState == "" || !hmac.Equal([]byte(strings.TrimSpace(stateCookie.Value)), []byte(relayState)) {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "saml_assertion_invalid", "authentication_error", "SAML login state binding mismatch", false, nil)
		return
	}
	svc, err := s.samlServiceFor(r.Context(), fed, acsURL)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "saml_not_configured", "api_error", "SAML SSO trust anchors are unavailable", true, nil)
		return
	}
	assertion, err := svc.VerifyACS(samlResponse, relayState)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "saml_assertion_invalid", "authentication_error", "invalid SAML assertion", false, nil)
		return
	}
	principalID, err := s.provisionSAMLPrincipal(r.Context(), fed, assertion)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusForbidden, "insufficient_role_permission", "permission_error", "SAML identity has no mapped organization role", false, nil)
		return
	}
	orgCopy := fed.OrgID
	info, cookie, err := s.auth.IssueExternalSession(r.Context(), auth.ExternalSessionParams{
		PrincipalID: principalID, Email: assertion.NameID, OrgID: &orgCopy,
		CredentialPlane: rbac.CredentialPlaneAdminOIDC, AuditEventType: "auth.saml_login_succeeded",
	})
	_ = info
	if err != nil {
		if errors.Is(err, auth.ErrPrincipalInactive) {
			writeErrorEnvelope(w, r, http.StatusForbidden, "principal_inactive", "permission_error", "SAML principal is suspended or disabled", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "saml_callback_failed", "upstream_error", "failed completing SAML SSO login", true, nil)
		return
	}
	http.SetCookie(w, cookie)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", "/overview")
	w.WriteHeader(http.StatusFound)
}

// provisionSAMLPrincipal finds/creates the HUMAN_SAML principal and
// reconciles group-derived role bindings. Returns ErrGroupMappingDenied
// shape via a plain error when no role maps.
func (s *Server) provisionSAMLPrincipal(ctx context.Context, fed *oidc.Federation, assertion *saml.Assertion) (string, error) {
	nameID := strings.TrimSpace(assertion.NameID)
	display := nameID
	for _, attrName := range []string{"displayName", "name", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name"} {
		if vals := assertion.Attributes[attrName]; len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			display = strings.TrimSpace(vals[0])
			break
		}
	}
	var principalID string
	err := s.withOrgTx(ctx, fed.OrgID, func(tx *sql.Tx) error {
		var existingID, status, existingFedID string
		err := tx.QueryRowContext(ctx, s.rebind(`
			SELECT id, status, COALESCE(idp_federation_id, '') FROM principals
			WHERE org_id = ? AND kind = 'HUMAN_SAML' AND email_or_sub = ? LIMIT 1`), fed.OrgID, nameID).Scan(&existingID, &status, &existingFedID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// SA-02: a NameID already provisioned under a different federation
		// is never reused across IdPs (cross-IdP role inheritance).
		if err == nil && existingFedID != "" && existingFedID != fed.ID {
			return fmt.Errorf("saml: principal belongs to a different federation")
		}
		now := s.nowMs()
		if errors.Is(err, sql.ErrNoRows) {
			pid, idErr := idgen.New(idgen.PrefixPrincipal)
			if idErr != nil {
				return idErr
			}
			principalID = pid
			if _, err := tx.ExecContext(ctx, s.rebind(`
				INSERT INTO principals (id, org_id, org_key, scope_kind, kind, email_or_sub, display_name,
					password_argon2id, oidc_issuer, idp_federation_id, scim_external_id,
					mfa_required, password_must_rotate, status, version, last_login_at_ms, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, 'TENANT', 'HUMAN_SAML', ?, ?, NULL, ?, ?, NULL, 0, 0, 'ACTIVE', 1, NULL, ?, ?)`),
				pid, fed.OrgID, fed.OrgID, nameID, truncateStr(display, 128), fed.IssuerURL, fed.ID, now, now); err != nil {
				return err
			}
		} else {
			principalID = existingID
			if status != "ACTIVE" {
				return auth.ErrPrincipalInactive
			}
		}
		return s.reconcileSAMLBindingsTx(ctx, tx, fed, principalID, assertion.Groups)
	})
	if err != nil {
		return "", err
	}
	// Require at least one mapped binding.
	var count int
	_ = s.db.QueryRowContext(ctx, s.rebind(`SELECT COUNT(*) FROM role_bindings WHERE principal_id = ? AND org_id = ?`), principalID, fed.OrgID).Scan(&count)
	if count == 0 {
		return "", oidc.ErrGroupMappingDenied
	}
	return principalID, nil
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func (s *Server) reconcileSAMLBindingsTx(ctx context.Context, tx *sql.Tx, fed *oidc.Federation, principalID string, groups []string) error {
	type key struct{ scopeType, scopeID, role string }
	universe := map[key]bool{}
	desired := map[key]bool{}
	groupSet := map[string]bool{}
	for _, g := range groups {
		groupSet[g] = true
	}
	for _, m := range fed.GroupMappings {
		scopeType := strings.ToUpper(strings.TrimSpace(m.ScopeType))
		if scopeType == "" {
			scopeType = rbac.ScopeOrg
		}
		scopeID := strings.TrimSpace(m.ScopeID)
		if scopeID == "" && scopeType == rbac.ScopeOrg {
			scopeID = fed.OrgID
		}
		k := key{scopeType, scopeID, strings.ToUpper(strings.TrimSpace(m.RoleName))}
		// Role ceiling first: OPERATOR/INSTANCE mappings never enter the
		// reconcile universe, so sync can neither grant nor strip them.
		if k.role == rbac.RoleOperator || scopeType == rbac.ScopeInstance {
			continue
		}
		universe[k] = true
		if groupSet[m.Group] {
			desired[k] = true
		}
	}
	rows, err := tx.QueryContext(ctx, s.rebind(`
		SELECT id, scope_type, scope_id, role_name FROM role_bindings
		WHERE org_id = ? AND principal_id = ?`), fed.OrgID, principalID)
	if err != nil {
		return err
	}
	type existing struct {
		id string
		k  key
	}
	var current []existing
	for rows.Next() {
		var e existing
		if err := rows.Scan(&e.id, &e.k.scopeType, &e.k.scopeID, &e.k.role); err != nil {
			_ = rows.Close()
			return err
		}
		current = append(current, e)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	now := s.nowMs()
	have := map[key]bool{}
	for _, e := range current {
		have[e.k] = true
		// Only bindings minted by federation sync (srb_ IDs) are owned by
		// this reconcile; manually or otherwise granted bindings with the
		// same key are never deleted.
		if universe[e.k] && !desired[e.k] && strings.HasPrefix(e.id, "srb_") {
			if _, err := tx.ExecContext(ctx, s.rebind(`DELETE FROM role_bindings WHERE org_id = ? AND id = ?`), fed.OrgID, e.id); err != nil {
				return err
			}
		}
	}
	for k := range desired {
		if have[k] {
			continue
		}
		bid, err := srbRandomID()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`
			INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
			VALUES (?, ?, ?, 'TENANT', ?, ?, ?, ?, 1, ?)`), bid, fed.OrgID, fed.OrgID, principalID, k.scopeType, k.scopeID, k.role, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) handleSAMLMetadata(w http.ResponseWriter, r *http.Request) {
	fed := s.resolveFederationForLogin(w, r, "SAML_2_0")
	if fed == nil {
		return
	}
	orgSlug := strings.TrimSpace(r.PathValue("orgSlug"))
	idpSlug := strings.TrimSpace(r.PathValue("idpSlug"))
	acsPath := "/admin/v1/auth/saml/" + orgSlug + "/" + idpSlug + "/acs"
	acsURL := fed.ACSURL
	if strings.TrimSpace(acsURL) == "" {
		acsURL = s.federationRedirectURI(r, acsPath)
	}
	svc, err := saml.NewService(saml.Config{
		SPEntityID: "tanpopo-sp-" + fed.OrgID, ACSURL: acsURL, SSOURL: fed.SSOURL,
		IssuerEntityID: fed.IssuerURL, PinnedCerts: []*x509.Certificate{},
	})
	if err != nil {
		// NewService does not require certs; fallback inline metadata.
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="tanpopo-sp-`+xmlAttrEscape(fed.OrgID)+`"><md:SPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"><md:AssertionConsumerService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="`+xmlAttrEscape(acsURL)+`" index="0" isDefault="true"/></md:SPSSODescriptor></md:EntityDescriptor>`)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, svc.Metadata())
}

// --- WIF trust policies + STS -------------------------------------------------

type wifPolicyDTO struct {
	ID             string   `json:"id"`
	OrgID          string   `json:"org_id"`
	ProjectID      string   `json:"project_id"`
	EnvID          string   `json:"env_id"`
	Name           string   `json:"name"`
	IssuerURL      string   `json:"issuer_url"`
	Audience       string   `json:"audience"`
	SubjectPinExpr string   `json:"subject_pin_expr"`
	ClaimFilterJCS string   `json:"claim_filter_ast_jcs,omitempty"`
	AllowedPlanes  string   `json:"allowed_planes"`
	AllowedModels  []string `json:"allowed_models,omitempty"`
	AllowedRoutes  []string `json:"allowed_routes,omitempty"`
	MaxTTLms       int64    `json:"max_ttl_ms"`
	Enabled        bool     `json:"enabled"`
	Version        int64    `json:"version"`
}

func wifPolicyToDTO(p *wif.Policy) wifPolicyDTO {
	return wifPolicyDTO{
		ID: p.ID, OrgID: p.OrgID, ProjectID: p.ProjectID, EnvID: p.EnvID, Name: p.Name,
		IssuerURL: p.IssuerURL, Audience: p.Audience, SubjectPinExpr: p.SubjectPinExpr,
		ClaimFilterJCS: p.ClaimFilterJCS, AllowedPlanes: p.AllowedPlanes,
		AllowedModels: p.AllowedModels, AllowedRoutes: p.AllowedRoutes,
		MaxTTLms: p.MaxTTLms, Enabled: p.Enabled, Version: p.Version,
	}
}

func writeWIFError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, wif.ErrUnpinnedPublicIssuer):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "unpinned_public_issuer_claim", "invalid_request_error", "Workload issuer requires a concrete subject/repo pin", false, nil)
	case errors.Is(err, wif.ErrAllowedPlanesRequired):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "allowed_planes_required", "invalid_request_error", "allowed_planes is required", false, nil)
	case errors.Is(err, wif.ErrInvalidWorkloadToken):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_workload_token", "authentication_error", "invalid workload token", false, nil)
	case errors.Is(err, wif.ErrRevoked):
		writeErrorEnvelope(w, r, http.StatusForbidden, "plane_not_authorized", "permission_error", "workload trust is revoked or suspended", false, nil)
	case errors.Is(err, wif.ErrExchangeUnavailable):
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "issuer_unavailable", "upstream_error", "issuer unavailable and no fresh cached JWKS", true, nil)
	case errors.Is(err, wif.ErrNotFound):
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "resource not found", false, nil)
	case errors.Is(err, port.ErrVersionConflict):
		writeErrorEnvelope(w, r, http.StatusConflict, "optimistic_lock_conflict", "conflict_error", "resource version conflict", false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
	}
}

func (s *Server) handleListWIFPolicies(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWIFPolicyRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	pols, err := s.wifSvc.ListPolicies(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing WIF trust policies", true, nil)
		return
	}
	out := make([]wifPolicyDTO, 0, len(pols))
	for _, p := range pols {
		out = append(out, wifPolicyToDTO(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"trust_policies": out})
}

func (s *Server) handleGetWIFPolicy(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWIFPolicyRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	p, err := s.wifSvc.GetPolicy(r.Context(), orgID, strings.TrimSpace(r.PathValue("policyId")))
	if err != nil {
		writeWIFError(w, r, err)
		return
	}
	w.Header().Set("ETag", FormatETag(p.Version))
	writeJSON(w, http.StatusOK, wifPolicyToDTO(p))
}

func (s *Server) handleCreateWIFPolicy(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var dto wifPolicyDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &dto) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWIFPolicyWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	p, err := s.wifSvc.CreatePolicy(r.Context(), wif.CreatePolicyParams{
		OrgID: orgID, ProjectID: dto.ProjectID, EnvID: dto.EnvID, Name: dto.Name,
		IssuerURL: dto.IssuerURL, Audience: dto.Audience, SubjectPinExpr: dto.SubjectPinExpr,
		ClaimFilterJCS: dto.ClaimFilterJCS, AllowedPlanes: dto.AllowedPlanes,
		AllowedModels: dto.AllowedModels, AllowedRoutes: dto.AllowedRoutes, MaxTTLms: dto.MaxTTLms,
	})
	if err != nil {
		writeWIFError(w, r, err)
		return
	}
	out := wifPolicyToDTO(p)
	w.Header().Set("ETag", FormatETag(out.Version))
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleUpdateWIFPolicy(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var dto struct {
		Name           *string   `json:"name"`
		SubjectPinExpr *string   `json:"subject_pin_expr"`
		ClaimFilterJCS *string   `json:"claim_filter_ast_jcs"`
		AllowedPlanes  *string   `json:"allowed_planes"`
		AllowedModels  *[]string `json:"allowed_models"`
		AllowedRoutes  *[]string `json:"allowed_routes"`
		MaxTTLms       *int64    `json:"max_ttl_ms"`
		Enabled        *bool     `json:"enabled"`
	}
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &dto) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWIFPolicyWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	policyID := strings.TrimSpace(r.PathValue("policyId"))
	expectedVer, okVer := requireIfMatch(w, r)
	if !okVer {
		return
	}
	p, err := s.wifSvc.UpdatePolicy(r.Context(), orgID, policyID, expectedVer, wif.UpdatePolicyParams{
		Name: dto.Name, SubjectPinExpr: dto.SubjectPinExpr, ClaimFilterJCS: dto.ClaimFilterJCS,
		AllowedPlanes: dto.AllowedPlanes, AllowedModels: dto.AllowedModels, AllowedRoutes: dto.AllowedRoutes,
		MaxTTLms: dto.MaxTTLms, Enabled: dto.Enabled,
	})
	if err != nil {
		writeWIFError(w, r, err)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	out := wifPolicyToDTO(p)
	w.Header().Set("ETag", FormatETag(out.Version))
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteWIFPolicy(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWIFPolicyWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	policyID := strings.TrimSpace(r.PathValue("policyId"))
	cur, err := s.wifSvc.GetPolicy(r.Context(), orgID, policyID)
	if err != nil {
		writeWIFError(w, r, err)
		return
	}
	if expectedVer, okVer := requireIfMatch(w, r); !okVer {
		return
	} else if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, wifPolicyToDTO(cur))
		return
	}
	if err := s.wifSvc.DeletePolicy(r.Context(), orgID, policyID); err != nil {
		writeWIFError(w, r, err)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	w.WriteHeader(http.StatusNoContent)
}

type stsRequestDTO struct {
	GrantType    string `json:"grant_type"`
	SubjectToken string `json:"subject_token"`
	Audience     string `json:"audience"`
	TTLms        int64  `json:"ttl_ms"`
}

func (s *Server) handleSTSToken(w http.ResponseWriter, r *http.Request) {
	if s.wifSvc == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "wif_not_configured", "api_error", "workload federation is not configured", true, nil)
		return
	}
	var req stsRequestDTO
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid form body", false, nil)
			return
		}
		req.GrantType = r.Form.Get("grant_type")
		req.SubjectToken = r.Form.Get("subject_token")
		req.Audience = r.Form.Get("audience")
		if v := r.Form.Get("ttl_ms"); v != "" {
			var n int64
			if _, err := fmt.Sscan(v, &n); err == nil {
				req.TTLms = n
			}
		}
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid request body", false, nil)
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid JSON body", false, nil)
				return
			}
		}
	}
	if req.GrantType != "" && req.GrantType != "urn:ietf:params:oauth:grant-type:token-exchange" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unsupported grant_type", false, nil)
		return
	}
	res, err := s.wifSvc.Exchange(r.Context(), wif.ExchangeRequest{
		SubjectToken: req.SubjectToken, Audience: req.Audience, TTLms: req.TTLms,
	})
	if err != nil {
		writeWIFError(w, r, err)
		return
	}
	// Publish the ephemeral backing key to the data-plane snapshot now so
	// the wst is usable immediately (multi-instance pollers converge too).
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":      res.Token,
		"issued_token_type": "urn:ietf:params:oauth:token-type:token-exchange",
		"token_type":        "Bearer",
		"expires_in":        res.ExpiresInS,
		"policy_id":         res.PolicyID,
		"org_id":            res.OrgID,
		"project_id":        res.ProjectID,
		"env_id":            res.EnvID,
		"subject":           res.Subject,
		"planes":            res.Planes,
		"virtual_key_id":    res.VirtualKeyID,
	})
}

// --- Policy-as-code validate / reset-to-parent --------------------------------

type validatePolicyRequestDTO struct {
	Expression string                  `json:"expression"`
	Rules      []policyengine.ABACRule `json:"rules"`
}

func (s *Server) handleValidatePolicyExpression(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionPolicyRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	var req validatePolicyRequestDTO
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	rules := req.Rules
	if len(rules) == 0 && strings.TrimSpace(req.Expression) != "" {
		rules = []policyengine.ABACRule{{Effect: policyengine.ABACEffectPermit, When: req.Expression}}
	}
	if len(rules) == 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "expression or rules is required", false, nil)
		return
	}
	type ruleVerdict struct {
		Effect            string   `json:"effect"`
		ReferencedFields  []string `json:"referenced_fields"`
		FieldBitmask      uint64   `json:"field_dependency_bitmask"`
		HasNonPersisted   bool     `json:"has_non_persisted_fields"`
		TargetConstraints any      `json:"target_constraints"`
	}
	verdicts := make([]ruleVerdict, 0, len(rules))
	fieldUnion := map[string]bool{}
	for _, rule := range rules {
		effect := strings.ToUpper(strings.TrimSpace(rule.Effect))
		if effect != policyengine.ABACEffectPermit && effect != policyengine.ABACEffectForbid {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "rule effect must be PERMIT or FORBID", false, nil)
			return
		}
		prog, err := policyengine.CompileExpr(rule.When)
		if err != nil {
			var pe *policyengine.ParseError
			extra := map[string]any{}
			if errors.As(err, &pe) {
				extra["line"] = pe.Line
				extra["column"] = pe.Column
			}
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_policy_expression", "invalid_request_error", err.Error(), false, extra)
			return
		}
		fields := prog.ReferencedFields()
		for _, f := range fields {
			fieldUnion[f] = true
		}
		verdicts = append(verdicts, ruleVerdict{
			Effect: effect, ReferencedFields: fields,
			FieldBitmask:      prog.FieldDependencyBitmask(),
			HasNonPersisted:   prog.HasNonPersistedFields(),
			TargetConstraints: prog.ExtractTargetConstraints(),
		})
	}
	allFields := make([]string, 0, len(fieldUnion))
	for f := range fieldUnion {
		allFields = append(allFields, f)
	}
	sort.Strings(allFields)
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":             true,
		"dialect":           policyengine.ExprDialect,
		"referenced_fields": allFields,
		"rules":             verdicts,
	})
}

func (s *Server) handleListPolicies(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionPolicyRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	rows, err := s.db.QueryContext(r.Context(), s.rebind(`
		SELECT id FROM policies WHERE org_id = ? ORDER BY scope_type, scope_id, policy_type, id`), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing policies", true, nil)
		return
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	out := make([]policyDocumentDTO, 0, len(ids))
	for _, id := range ids {
		rec, err := s.policies.GetPolicy(r.Context(), orgID, id)
		if err != nil {
			continue
		}
		out = append(out, policyRecordToDTO(rec))
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": out})
}

func (s *Server) handleGetPolicy(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionPolicyRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	rec, err := s.policies.GetPolicy(r.Context(), orgID, strings.TrimSpace(r.PathValue("policyId")))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "policy not found", false, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(rec.Version))
	writeJSON(w, http.StatusOK, policyRecordToDTO(rec))
}

// handleDeletePolicyReset implements DELETE /policies/{id}: remove the
// row so effective resolution falls back to the parent scope
// (reset-to-parent, FEAT-063). Guarded by If-Match + audit + changelog.
func (s *Server) handleDeletePolicyReset(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	policyID := strings.TrimSpace(r.PathValue("policyId"))
	cur, err := s.policies.GetPolicy(r.Context(), orgID, policyID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "policy not found", false, nil)
		return
	}
	target := rbac.TargetScope{OrgID: orgID, ProjectID: cur.ScopeID}
	if cur.ScopeType == "ENV" {
		target.ProjectID = cur.ScopeID
	}
	if !s.authorize(w, r, sc, rbac.ActionPolicyProjectWrite, target) {
		return
	}
	expectedVer, okVer := requireIfMatch(w, r)
	if !okVer {
		return
	}
	if cur.Version != expectedVer {
		writeOptimisticConflict(w, r, cur.Version, policyRecordToDTO(cur))
		return
	}
	err = s.withOrgTx(r.Context(), orgID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), s.rebind(`
			DELETE FROM policies WHERE org_id = ? AND id = ? AND version = ?`), orgID, policyID, expectedVer)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return port.ErrVersionConflict
		}
		return s.appendChangelogAndAuditTx(r.Context(), tx, &orgID, "policy", policyID, port.MutationDelete, false, sc.Actor.PrincipalID, "policy.reset_to_parent", map[string]any{
			"scope_type": cur.ScopeType, "scope_id": cur.ScopeID, "policy_type": cur.PolicyType,
		}, requestIDFromContext(r.Context()), s.nowMs())
	})
	if err != nil {
		if errors.Is(err, port.ErrVersionConflict) {
			writeOptimisticConflict(w, r, cur.Version, policyRecordToDTO(cur))
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed resetting policy to parent", true, nil)
		return
	}
	s.publishChange(r.Context(), snapshot.ChangeEvent{
		OrgID: orgID, EntityKind: "policy", EntityID: policyID,
		MutationType: port.MutationDelete,
	})
	w.WriteHeader(http.StatusNoContent)
}

var _ = scim.ErrUnauthorized

// tryFederationIntercept serves DOM-10 operations that are absent from
// the RC9 frozen OpenAPI target (see server.go governance note):
// POST /v1/sts/token, SCIM 2.0 (/scim/v2/* and the /admin/v1/scim/v2/*
// alias), tenant OIDC login/callback, IdP handshake test, and SCIM
// token rotation. Returns false when the request is not federated.
func (s *Server) tryFederationIntercept(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	// STS token exchange (dataplane yaml declares it; admin yaml cannot
	// per CONTRACT-COMPAT, mirroring the playground bridge precedent).
	if r.Method == http.MethodPost && path == "/v1/sts/token" {
		s.handleSTSToken(w, r)
		return true
	}
	// Tenant-namespaced OIDC login/callback.
	if r.Method == http.MethodGet {
		segs := strings.Split(strings.Trim(path, "/"), "/")
		if len(segs) == 7 && segs[0] == "admin" && segs[1] == "v1" && segs[2] == "auth" && segs[3] == "oidc" && (segs[6] == "login" || segs[6] == "callback") {
			r.SetPathValue("orgSlug", segs[4])
			r.SetPathValue("idpSlug", segs[5])
			if segs[6] == "login" {
				s.handleOIDCFederationLogin(w, r)
			} else {
				s.handleOIDCFederationCallback(w, r)
			}
			return true
		}
	}
	// IdP handshake test (admin session + CSRF inside handler auth).
	if r.Method == http.MethodPost {
		segs := strings.Split(strings.Trim(path, "/"), "/")
		if len(segs) == 5 && segs[0] == "admin" && segs[1] == "v1" && segs[2] == "identity-providers" && segs[4] == "test" {
			r.SetPathValue("idpId", segs[3])
			s.handleTestIdP(w, r)
			return true
		}
		if len(segs) == 6 && segs[0] == "admin" && segs[1] == "v1" && segs[2] == "scim" && segs[3] == "tokens" && segs[5] == "rotate" {
			r.SetPathValue("tokenId", segs[4])
			s.handleRotateSCIMToken(w, r)
			return true
		}
	}
	// SCIM 2.0 provisioning plane (own bearer auth in handlers).
	var rest string
	switch {
	case strings.HasPrefix(path, "/admin/v1/scim/v2"):
		rest = strings.TrimPrefix(path, "/admin/v1/scim/v2")
	case strings.HasPrefix(path, "/scim/v2"):
		rest = strings.TrimPrefix(path, "/scim/v2")
	default:
		return false
	}
	segs := []string{}
	if rest != "" && rest != "/" {
		segs = strings.Split(strings.Trim(rest, "/"), "/")
	}
	dispatchSCIM := func(handler func(http.ResponseWriter, *http.Request)) {
		handler(w, r)
	}
	switch {
	case len(segs) == 1 && segs[0] == "ServiceProviderConfig" && r.Method == http.MethodGet:
		dispatchSCIM(s.handleSCIMServiceProviderConfig)
	case len(segs) == 1 && segs[0] == "Schemas" && r.Method == http.MethodGet:
		dispatchSCIM(s.handleSCIMSchemas)
	case len(segs) == 2 && segs[0] == "Schemas" && r.Method == http.MethodGet:
		r.SetPathValue("schemaId", segs[1])
		dispatchSCIM(s.handleSCIMSchema)
	case len(segs) == 1 && segs[0] == "ResourceTypes" && r.Method == http.MethodGet:
		dispatchSCIM(s.handleSCIMResourceTypes)
	case len(segs) == 1 && segs[0] == "Users" && r.Method == http.MethodGet:
		dispatchSCIM(s.handleSCIMListUsers)
	case len(segs) == 1 && segs[0] == "Users" && r.Method == http.MethodPost:
		dispatchSCIM(s.handleSCIMCreateUser)
	case len(segs) == 2 && segs[0] == "Users":
		r.SetPathValue("userId", segs[1])
		switch r.Method {
		case http.MethodGet:
			dispatchSCIM(s.handleSCIMGetUser)
		case http.MethodPut:
			dispatchSCIM(s.handleSCIMReplaceUser)
		case http.MethodPatch:
			dispatchSCIM(s.handleSCIMPatchUser)
		case http.MethodDelete:
			dispatchSCIM(s.handleSCIMDeleteUser)
		default:
			return false
		}
	case len(segs) == 1 && segs[0] == "Groups" && r.Method == http.MethodGet:
		dispatchSCIM(s.handleSCIMListGroups)
	case len(segs) == 1 && segs[0] == "Groups" && r.Method == http.MethodPost:
		dispatchSCIM(s.handleSCIMCreateGroup)
	case len(segs) == 2 && segs[0] == "Groups":
		r.SetPathValue("groupId", segs[1])
		switch r.Method {
		case http.MethodGet:
			dispatchSCIM(s.handleSCIMGetGroup)
		case http.MethodPut:
			dispatchSCIM(s.handleSCIMReplaceGroup)
		case http.MethodPatch:
			dispatchSCIM(s.handleSCIMPatchGroup)
		case http.MethodDelete:
			dispatchSCIM(s.handleSCIMDeleteGroup)
		default:
			return false
		}
	default:
		return false
	}
	return true
}
