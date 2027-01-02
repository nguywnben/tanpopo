// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

// TP-IMP-0088 marketplace handlers (FEAT-105/106/107): calm disable,
// canary promotion, 7-stage publisher validation portal, org-owner review
// requests, and catalog yank. Staging/approve/upgrade/rollback handlers
// remain in extensions.go; this file owns only the marketplace additions.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/registry"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	extensionui "github.com/nguywnben/tanpopo/internal/extension/ui"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// marketplaceCatalogMu guards in-memory catalog mutations (yank) against
// concurrent catalog reads. Package-level per TP-IMP-0088 ruling bounds
// (no new Server fields).
var marketplaceCatalogMu sync.RWMutex

// catalogNutritionLabelBySHA returns the catalog-declared Security
// Nutrition Label for a bundle digest (TP-IMP-0088 item 9 ruling): first
// digest match in the seeded catalog under the catalog read lock,
// returned as-is; nil only when no entry matches or it declares no label.
func (s *Server) catalogNutritionLabelBySHA(sha string) *installer.NutritionLabel {
	want := strings.ToLower(strings.TrimSpace(sha))
	if want == "" {
		return nil
	}
	marketplaceCatalogMu.RLock()
	defer marketplaceCatalogMu.RUnlock()
	for i := range s.marketplace {
		if strings.EqualFold(strings.TrimSpace(s.marketplace[i].ExpectedSHA256), want) {
			return s.marketplace[i].Nutrition
		}
	}
	return nil
}

// writeMarketplaceError maps TP-IMP-0088 lifecycle errors to canonical
// envelopes, delegating common installer errors to writeInstallerError.
func (s *Server) writeMarketplaceError(w http.ResponseWriter, r *http.Request, err error, currentResource any) {
	var inUse *installer.ErrExtensionInUse
	switch {
	case errors.As(err, &inUse):
		writeErrorEnvelope(w, r, http.StatusConflict, "extension_in_use_by_active_resources", "conflict_error",
			"extension is referenced by active resources; unbind them before disabling", false,
			map[string]any{"blocking_ids": inUse.BlockingIDs})
	case errors.Is(err, installer.ErrDeltaPConsentRequired):
		writeErrorEnvelope(w, r, http.StatusConflict, "delta_p_consent_required", "conflict_error",
			"extension upgrade widens permissions and awaits explicit operator consent", false, currentResource)
	case errors.Is(err, installer.ErrProvenanceNutritionMismatch):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "provenance_nutrition_mismatch", "extension_error",
			"catalog security nutrition label contradicts manifest/Wasm evidence", false, nil)
	case errors.Is(err, installer.ErrUnsatisfiedExtensionDependency):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "unsatisfied_extension_dependency", "extension_error",
			"required companion extension is not enabled", false, nil)
	default:
		s.writeInstallerError(w, r, err, currentResource)
	}
}

type marketplaceLifecycleRequest struct {
	Reason string `json:"reason,omitempty"`
}

func (s *Server) handleDisableExtension(w http.ResponseWriter, r *http.Request) {
	s.handleMarketplaceLifecycleTransition(w, r, "disable")
}

func (s *Server) handlePromoteCanaryExtension(w http.ResponseWriter, r *http.Request) {
	s.handleMarketplaceLifecycleTransition(w, r, "promote-canary")
}

func (s *Server) handleMarketplaceLifecycleTransition(w http.ResponseWriter, r *http.Request, kind string) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	insID := strings.TrimSpace(r.PathValue("installationId"))
	if insID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
		return
	}
	var req marketplaceLifecycleRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionApprove, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if s.installer == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "extension_installer_unavailable", "extension_error", "extension installer is not configured", true, nil)
		return
	}
	curDTO, _, err := s.loadExtensionInstallationDTO(r.Context(), insID)
	if errors.Is(err, port.ErrNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "extension installation not found", false, nil)
		return
	}
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading installation", true, nil)
		return
	}
	if curDTO.Version != expectedVer {
		writeOptimisticConflict(w, r, curDTO.Version, curDTO)
		return
	}
	approverOrg := orgID
	if sc.IsOperator && !actorHasOrgScopedApproverBinding(sc.Actor, orgID) {
		approverOrg = ""
	}
	reqID := requestIDFromContext(r.Context())
	var rec *installer.InstallationRecord
	if kind == "disable" {
		rec, err = s.installer.DisableInstallation(r.Context(), insID, expectedVer, sc.Actor.PrincipalID, approverOrg, reqID)
	} else {
		rec, err = s.installer.PromoteCanaryInstallation(r.Context(), insID, expectedVer, sc.Actor.PrincipalID, approverOrg, reqID)
	}
	if err != nil {
		latest, _, _ := s.loadExtensionInstallationDTO(r.Context(), insID)
		s.writeMarketplaceError(w, r, err, latest)
		return
	}
	if syncErr := s.syncExtensionProviderAdapters(r.Context(), rec.InstallationID); syncErr != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "adapter_registration_failed", "upstream_error", "extension transitioned cleanly, but failed syncing provider adapters", true, nil)
		return
	}
	if s.snapshots != nil {
		_ = s.snapshots.Refresh(r.Context())
	}
	out, _, err := s.loadExtensionInstallationDTO(r.Context(), rec.InstallationID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed reloading installation", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(out.Version))
	writeJSON(w, http.StatusOK, out)
}

// --- publisher validation portal (FEAT-106) ---

type publisherValidateRequest struct {
	Submission   registry.PublisherSubmission `json:"submission"`
	ManifestYAML string                       `json:"manifest_yaml,omitempty"`
	UIDescriptor string                       `json:"ui_descriptor,omitempty"`
}

func (s *Server) handleValidatePublisherSubmission(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req publisherValidateRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionStage, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	sub := req.Submission
	// Host-side evidence is mandatory (fail closed, TP-IMP-0088 CR R1):
	// publisher-attested booleans never stand in for host validation.
	// Absent manifest evidence forces ManifestValid=false; declared UI
	// slots without a descriptor force UISchemaValid=false. Stage-1
	// provenance checks issuer host shape + subject/DNS scope binding
	// structurally; Fulcio/Rekor signature verification stays with the
	// publisher CI evidence bundle (see OpenAPI operation summary).
	if strings.TrimSpace(req.ManifestYAML) == "" {
		sub.ManifestValid = false
	} else if _, err := installer.ParseAndValidateManifest([]byte(req.ManifestYAML), installer.DefaultValidationPolicy(), nil); err != nil {
		sub.ManifestValid = false
	} else {
		sub.ManifestValid = true
	}
	if len(sub.UISlots) > 0 && strings.TrimSpace(req.UIDescriptor) == "" {
		sub.UISchemaValid = false
	} else if strings.TrimSpace(req.UIDescriptor) != "" {
		if _, _, err := extensionui.Validate([]byte(req.UIDescriptor)); err != nil {
			sub.UISchemaValid = false
		} else {
			sub.UISchemaValid = true
		}
	}
	report := registry.RunPublisherValidation(sub)
	status := http.StatusOK
	if report.Verdict == "BLOCKED" {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, report)
}

// --- org-owner review requests (FEAT-105/AC-105-03) ---

type marketplaceReviewRequestBody struct {
	PackageID     string `json:"package_id"`
	CanonicalName string `json:"canonical_name,omitempty"`
	Version       string `json:"version,omitempty"`
	Message       string `json:"message,omitempty"`
}

func (s *Server) handleRequestMarketplaceReview(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req marketplaceReviewRequestBody
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	// Role-safe browsing: any extension reader (DEVELOPER included) may
	// request org-owner review; no staging permission required.
	if !s.authorize(w, r, sc, rbac.ActionExtensionRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	pkgID := strings.TrimSpace(req.PackageID)
	if pkgID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "package_id is required", false, nil)
		return
	}
	if s.db == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "notifications_unavailable", "upstream_error", "notification inbox is not configured", true, nil)
		return
	}
	now := s.nowMs()
	name := strings.TrimSpace(req.CanonicalName)
	if name == "" {
		name = pkgID
	}
	eventID := marketplaceReviewEventID(orgID, pkgID, strings.TrimSpace(req.Version))
	params, _ := json.Marshal(map[string]any{
		"package_id":     pkgID,
		"canonical_name": name,
		"version":        strings.TrimSpace(req.Version),
		"requested_by":   sc.Actor.PrincipalID,
		"message":        strings.TrimSpace(req.Message),
	})
	rowID, err := idgen.New(idgen.PrefixNotification)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed allocating notification id", true, nil)
		return
	}
	q := s.rebind(`INSERT INTO notifications_inbox
		(id, org_id, project_id, domain_event_id, correlation_key, severity, category,
		 required_permission, i18n_title_key, i18n_body_key, redacted_params_jcs,
		 deep_link_path, occurrence_count, state, first_seen_at_ms, last_seen_at_ms)
		VALUES (?, ?, NULL, ?, ?, 'INFO', 'extension_review_request', ?, ?, ?, ?, ?, 1, 'UNREAD', ?, ?)
		ON CONFLICT (org_id, domain_event_id) DO UPDATE SET
			occurrence_count = notifications_inbox.occurrence_count + 1,
			last_seen_at_ms = excluded.last_seen_at_ms`)
	if _, err := s.db.ExecContext(r.Context(), q,
		rowID, orgID, eventID, "marketplace_review:"+pkgID,
		string(rbac.ActionExtensionApprove),
		"extensions.marketplace.reviewRequest.title",
		"extensions.marketplace.reviewRequest.body",
		string(params), "/extensions/marketplace", now, now,
	); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed recording review request", true, nil)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"package_id":      pkgID,
		"canonical_name":  name,
		"version":         strings.TrimSpace(req.Version),
		"domain_event_id": eventID,
		"state":           "UNREAD",
	})
}

func marketplaceReviewEventID(orgID, packageID, version string) string {
	sum := sha256.Sum256([]byte("marketplace_review_request|" + orgID + "|" + packageID + "|" + version))
	return hex.EncodeToString(sum[:])
}

// --- catalog yank (FEAT-106/AC-106-03) ---

func (s *Server) handleYankMarketplaceVersion(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	pkgID := strings.TrimSpace(r.PathValue("packageId"))
	version := strings.TrimSpace(r.PathValue("version"))
	if pkgID == "" || version == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "marketplace version not found", false, nil)
		return
	}
	var req marketplaceLifecycleRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionApprove, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
		return
	}
	// Resolve canonical slug from the seeded catalog entry (package_id is
	// the catalog key). Persist first (CR C1): the in-memory flip only
	// applies after the durable update succeeds or the index row is
	// absent (seeded-only catalogs); any other store error surfaces 500
	// and leaves discovery state untouched.
	slug := ""
	marketplaceCatalogMu.RLock()
	for i := range s.marketplace {
		if s.marketplace[i].PackageID == pkgID && s.marketplace[i].Version == version {
			slug = s.marketplace[i].CanonicalName
		}
	}
	marketplaceCatalogMu.RUnlock()
	if slug == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "marketplace version not found", false, nil)
		return
	}
	persisted := false
	if s.db != nil {
		store, err := registry.NewSQLStore(s.db, func() time.Time { return time.UnixMilli(s.nowMs()).UTC() })
		if err != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed opening marketplace index store", true, nil)
			return
		}
		if err := store.MarkYanked(r.Context(), slug, version); err != nil && !errors.Is(err, registry.ErrIndexEntryNotFound) {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting marketplace yank", true, nil)
			return
		} else if err == nil {
			persisted = true
		}
	}
	marketplaceCatalogMu.Lock()
	for i := range s.marketplace {
		if s.marketplace[i].PackageID == pkgID && s.marketplace[i].Version == version {
			s.marketplace[i].Yanked = true
		}
	}
	marketplaceCatalogMu.Unlock()
	// Audit every yank (SA Medium: yank was unaudited and ignored reason).
	// Best-effort like sibling lifecycle reasons: the durable DB row and
	// in-memory flip above are the record; audit append failure never
	// un-yanks a persisted row.
	if audID, aerr := idgen.New(idgen.PrefixAudit); aerr == nil && s.audit != nil {
		rawMeta, _ := json.Marshal(map[string]any{
			"reason":          strings.TrimSpace(req.Reason),
			"package_id":      pkgID,
			"canonical_name":  slug,
			"version":         version,
			"persisted_to_db": persisted,
		})
		_ = s.audit.Append(r.Context(), port.AuditEvent{
			ID:           audID,
			CreatedAtMs:  s.nowMs(),
			OrgID:        &orgID,
			ActorKind:    "PRINCIPAL",
			ActorID:      sc.Actor.PrincipalID,
			EntryPoint:   port.AuditEntryPointAdminAPI,
			EventType:    "extension.catalog_yanked",
			TargetType:   "marketplace_catalog_entry",
			TargetID:     pkgID,
			RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
			MetadataJSON: string(rawMeta),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"package_id":     pkgID,
		"canonical_name": slug,
		"version":        version,
		"yanked":         true,
	})
}

// --- governed extension sources (TP-IMP-0089/FEAT-110) ---

type extensionSourceRequest struct {
	SourceKind     string  `json:"source_kind"`
	URI            string  `json:"uri"`
	ExpectedSHA256 string  `json:"expected_sha256,omitempty"`
	SecretSlotID   *string `json:"secret_slot_id,omitempty"`
}

type extensionSourceResource struct {
	ID                   string  `json:"id"`
	OrgID                string  `json:"org_id"`
	SourceKind           string  `json:"source_kind"`
	URI                  string  `json:"uri"`
	PinnedDigestOrCommit string  `json:"pinned_digest_or_commit"`
	SecretSlotID         *string `json:"secret_slot_id"`
	Enabled              bool    `json:"enabled"`
	// ValidationOnly is always true: registration validates the
	// pinning contract; nothing is persisted or fetched (SA-L2).
	ValidationOnly bool `json:"validation_only"`
}

// handleRegisterExtensionSource validates and registers a governed
// private extension source descriptor (POST
// /admin/v1/extension-sources). Registration is pinning validation
// only: mutable git refs (422 mutable_git_ref_prohibited), unpinned
// OCI digests, and malformed URIs fail closed; fetch-time SSRF and
// host-allowlist enforcement lives in the registry resolvers.
func (s *Server) handleRegisterExtensionSource(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req extensionSourceRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionStage, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	// SA-H1: global-mutation parity with sibling extension endpoints.
	if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
		return
	}
	kind, pinned, normalizedURI, err := normalizeExtensionSource(req)
	if err != nil {
		var invalid *extensionSourceInvalidError
		if errors.As(err, &invalid) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", invalid.msg, false, nil)
			return
		}
		s.writeMarketplaceError(w, r, err, nil)
		return
	}
	sum := sha256.Sum256([]byte("extension_source|" + orgID + "|" + kind + "|" + normalizedURI + "|" + pinned))
	id := "extsrc_" + hex.EncodeToString(sum[:13])
	if audID, aerr := idgen.New(idgen.PrefixAudit); aerr == nil && s.audit != nil {
		rawMeta, _ := json.Marshal(map[string]any{
			"source_kind": kind, "uri": normalizedURI, "pinned": pinned, "validation_only": true,
		})
		_ = s.audit.Append(r.Context(), port.AuditEvent{
			ID: audID, CreatedAtMs: s.nowMs(), OrgID: &orgID,
			ActorKind: "PRINCIPAL", ActorID: sc.Actor.PrincipalID,
			EntryPoint: port.AuditEntryPointAdminAPI,
			EventType:  "extension_source.registered",
			TargetType: "extension_source", TargetID: id,
			RequestID:    ptrOrNil(requestIDFromContext(r.Context())),
			MetadataJSON: string(rawMeta),
		})
	}
	writeJSON(w, http.StatusCreated, extensionSourceResource{
		ID: id, OrgID: orgID, SourceKind: kind, URI: normalizedURI,
		PinnedDigestOrCommit: pinned, SecretSlotID: req.SecretSlotID, Enabled: true, ValidationOnly: true,
	})
}

func normalizeExtensionSource(req extensionSourceRequest) (kind, pinned, normalizedURI string, err error) {
	uri := strings.TrimSpace(req.URI)
	expected := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	switch strings.ToUpper(strings.TrimSpace(req.SourceKind)) {
	case "GIT_COMMIT_PINNED", "GIT":
		parsed, perr := installer.ParseGitSourceURI(uri)
		if perr != nil {
			return "", "", "", perr
		}
		if expected != "" && expected != parsed.Ref {
			return "", "", "", fmtErrInvalidSource("expected_sha256 does not match pinned git ref")
		}
		return "GIT_COMMIT_PINNED", parsed.Ref, uri, nil
	case "OCI_REGISTRY", "OCI":
		canon, verr := installer.ValidateSourceRef(installer.SourceSpec{Kind: installer.SourceKindOCI, URI: uri})
		if verr != nil {
			return "", "", "", verr
		}
		digest := canon[strings.LastIndex(canon, "@sha256:")+len("@sha256:"):]
		if expected != "" && expected != digest {
			return "", "", "", fmtErrInvalidSource("expected_sha256 does not match pinned OCI digest")
		}
		return "OCI_REGISTRY", digest, canon, nil
	case "ENTERPRISE_MIRROR", "MIRROR", "URL":
		u, perr := url.Parse(uri)
		if perr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return "", "", "", fmtErrInvalidSource("mirror source must be an https URL without embedded credentials")
		}
		if !hexSHA256Regex.MatchString(expected) {
			return "", "", "", fmtErrInvalidSource("mirror source requires lowercase 64-hex expected_sha256 pin")
		}
		return "ENTERPRISE_MIRROR", expected, uri, nil
	case "OFFLINE_BUNDLE":
		u, perr := url.Parse(uri)
		if perr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return "", "", "", fmtErrInvalidSource("offline bundle source must be an https URL without embedded credentials")
		}
		if !hexSHA256Regex.MatchString(expected) {
			return "", "", "", fmtErrInvalidSource("offline bundle source requires lowercase 64-hex expected_sha256 pin")
		}
		return "OFFLINE_BUNDLE", expected, uri, nil
	default:
		return "", "", "", fmtErrInvalidSource("source_kind must be one of OCI_REGISTRY, GIT_COMMIT_PINNED, ENTERPRISE_MIRROR, OFFLINE_BUNDLE")
	}
}

func fmtErrInvalidSource(msg string) error {
	return &extensionSourceInvalidError{msg: msg}
}

type extensionSourceInvalidError struct{ msg string }

func (e *extensionSourceInvalidError) Error() string { return e.msg }

// --- air-gap bundle courier import (TP-IMP-0089/FEAT-111) ---

// handleImportExtensionBundle verifies and imports a streaming-upload
// .tpbundle (POST /admin/v1/extensions/bundles/import). Verification
// of signatures, tar bounds, and monotonic serials completes BEFORE
// any DB transaction (409 bundle_rollback_detected / 422
// archive_path_traversal fail closed with zero writes);
// ?dry_run=true previews without applying. CSRF + session guards are
// applied by the route middleware like sibling admin POSTs.
func (s *Server) handleImportExtensionBundle(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionExtensionStage, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	// SA-H1: bundle import mutates instance-global feeds/cursors and
	// can quarantine across tenants; multi-tenant deployments require
	// the INSTANCE OPERATOR (sibling parity with stage-install).
	if !s.ensureGlobalExtensionOperatorIfMultiTenant(w, r, sc) {
		return
	}
	if s.db == nil {
		writeErrorEnvelope(w, r, http.StatusServiceUnavailable, "bundle_import_unavailable", "upstream_error", "bundle import database is not configured", true, nil)
		return
	}
	dryRun := r.URL.Query().Get("dry_run") == "true"
	tmp, err := os.CreateTemp("", "tanpopo-bundle-import-*.tpbundle")
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed spooling bundle upload", true, nil)
		return
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()
	// os.CreateTemp already creates the spool 0600 (O_EXCL).
	limited := http.MaxBytesReader(w, r.Body, registry.MaxBundleCompressedBytes)
	if _, err := io.Copy(tmp, limited); err != nil {
		writeErrorEnvelope(w, r, http.StatusRequestEntityTooLarge, "bundle_too_large", "invalid_request_error", "bundle upload exceeds size limit or failed to spool", false, nil)
		return
	}
	if err := tmp.Sync(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed persisting bundle upload spool", true, nil)
		return
	}
	if err := tmp.Close(); err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed closing bundle upload spool", true, nil)
		return
	}
	store, err := registry.NewSQLStore(s.db, func() time.Time { return time.UnixMilli(s.nowMs()).UTC() })
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed opening marketplace feed store", true, nil)
		return
	}
	res, err := registry.ImportVerifiedBundle(r.Context(), registry.ImportVerifiedOptions{
		BundlePath:       tmpPath,
		Now:              func() time.Time { return time.UnixMilli(s.nowMs()).UTC() },
		LookupEnv:        os.LookupEnv,
		DryRun:           dryRun,
		ActorPrincipalID: sc.Actor.PrincipalID,
	}, store)
	if err != nil {
		s.writeBundleImportError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// writeBundleImportError maps bundle courier failures to canonical
// envelopes (TP-IMP-0089/AC-111-01..03).
func (s *Server) writeBundleImportError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, registry.ErrFeedRollback):
		writeErrorEnvelope(w, r, http.StatusConflict, "bundle_rollback_detected", "conflict_error", "bundle feed serials are at or below the stored high-water mark", false, nil)
	case errors.Is(err, registry.ErrArchivePathTraversal):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "archive_path_traversal", "extension_error", "bundle archive entry path escapes the bundle root", false, nil)
	case errors.Is(err, registry.ErrFeedExpired):
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "feed_expired", "extension_error", "bundle feed has expired", false, nil)
	default:
		switch testharness.CodeOf(err) {
		case testharness.ExitValidation:
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "bundle import request is invalid", false, nil)
		case testharness.ExitContract:
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "bundle_verification_failed", "extension_error", "bundle signature, digest, or feed verification failed", false, nil)
		default:
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "bundle import failed", true, nil)
		}
	}
}
