// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// SCIM 2.0 provisioning-plane handlers (FEAT-062): RFC 7643/7644
// Users/Groups CRUD + PATCH, ServiceProviderConfig/Schemas/
// ResourceTypes discovery, and admin-plane scim_tp_* token lifecycle.
// SCIM bearer tokens authenticate here only; they are never accepted
// on the admin or data planes (BR-062-03 plane isolation).
package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/scim"
)

const (
	scimSchemaUser         = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimSchemaGroup        = "urn:ietf:params:scim:schemas:core:2.0:Group"
	scimSchemaList         = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimSchemaError        = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimSchemaPatchOp      = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimSchemaSPConfig     = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	scimSchemaResourceType = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
)

type scimContext struct {
	orgID string
	token *scim.TokenRecord
}

func writeSCIMError(w http.ResponseWriter, status int, scimType, detail string) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"schemas":  []string{scimSchemaError},
		"scimType": scimType,
		"status":   strconv.Itoa(status),
		"detail":   detail,
	})
}

func (s *Server) authenticateSCIM(w http.ResponseWriter, r *http.Request) (*scimContext, bool) {
	authHeader := r.Header.Get("Authorization")
	raw := ""
	if strings.HasPrefix(authHeader, "Bearer ") {
		raw = strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	}
	if raw == "" || s.scimSvc == nil {
		writeSCIMError(w, http.StatusUnauthorized, "invalidValue", "missing or invalid SCIM bearer token")
		return nil, false
	}
	rec, err := s.scimSvc.Authenticate(r.Context(), raw)
	if err != nil {
		writeSCIMError(w, http.StatusUnauthorized, "invalidValue", "missing or invalid SCIM bearer token")
		return nil, false
	}
	return &scimContext{orgID: rec.OrgID, token: rec}, true
}

func writeSCIMJSON(w http.ResponseWriter, status int, etag string, payload any) {
	w.Header().Set("Content-Type", "application/scim+json")
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func msToRFC3339(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func userToSCIM(u *scim.User) map[string]any {
	emails := []map[string]any{{"value": u.Email, "type": "work", "primary": true}}
	groups := make([]map[string]any, 0, len(u.Groups))
	for _, g := range u.Groups {
		groups = append(groups, map[string]any{"value": g.Value, "display": g.Display, "$ref": g.Ref})
	}
	doc := map[string]any{
		"schemas":     []string{scimSchemaUser},
		"id":          u.ID,
		"externalId":  u.ExternalID,
		"userName":    u.UserName,
		"displayName": u.DisplayName,
		"name": map[string]any{
			"formatted":  u.DisplayName,
			"givenName":  u.GivenName,
			"familyName": u.FamilyName,
		},
		"emails": emails,
		"active": u.Active,
		"groups": groups,
		"meta": map[string]any{
			"resourceType": "User",
			"created":      msToRFC3339(u.CreatedAtMs),
			"lastModified": msToRFC3339(u.UpdatedAtMs),
			"version":      strconv.FormatInt(u.Version, 10),
		},
	}
	if u.ExternalID == "" {
		delete(doc, "externalId")
	}
	return doc
}

func groupToSCIM(g *scim.Group) map[string]any {
	members := make([]map[string]any, 0, len(g.Members))
	for _, m := range g.Members {
		members = append(members, map[string]any{"value": m, "$ref": "/scim/v2/Users/" + m})
	}
	doc := map[string]any{
		"schemas":     []string{scimSchemaGroup},
		"id":          g.ID,
		"displayName": g.DisplayName,
		"members":     members,
		"meta": map[string]any{
			"resourceType": "Group",
			"created":      msToRFC3339(g.CreatedAtMs),
			"lastModified": msToRFC3339(g.UpdatedAtMs),
			"version":      strconv.FormatInt(g.Version, 10),
		},
	}
	if g.ExternalID != "" {
		doc["externalId"] = g.ExternalID
	}
	return doc
}

func writeSCIMServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scim.ErrNotFound):
		writeSCIMError(w, http.StatusNotFound, "invalidValue", "resource not found")
	case errors.Is(err, scim.ErrConflict):
		writeSCIMError(w, http.StatusConflict, "uniqueness", err.Error())
	case errors.Is(err, scim.ErrLastOrgOwner):
		writeSCIMError(w, http.StatusConflict, "uniqueness", "last_org_owner_protected: cannot deprovision the last organization owner")
	case errors.Is(err, scim.ErrForbidden):
		writeSCIMError(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, scim.ErrInvalidInput):
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", err.Error())
	default:
		writeSCIMError(w, http.StatusInternalServerError, "invalidValue", "internal provisioning error")
	}
}

type scimEmailJSON struct {
	Value   string `json:"value"`
	Type    string `json:"type"`
	Primary bool   `json:"primary"`
}

type scimUserJSON struct {
	ExternalID  string `json:"externalId"`
	UserName    string `json:"userName"`
	DisplayName string `json:"displayName"`
	Name        struct {
		Formatted  string `json:"formatted"`
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	} `json:"name"`
	Emails []scimEmailJSON `json:"emails"`
	Active *bool           `json:"active"`
	Groups []struct {
		Value   string `json:"value"`
		Display string `json:"display"`
	} `json:"groups"`
}

func (in scimUserJSON) toInput() scim.UserInput {
	out := scim.UserInput{
		UserName: in.UserName, ExternalID: in.ExternalID, DisplayName: in.DisplayName,
		GivenName: in.Name.GivenName, FamilyName: in.Name.FamilyName, Active: in.Active,
	}
	for _, e := range in.Emails {
		out.Emails = append(out.Emails, scim.SCIMEmail{Value: e.Value, Type: e.Type, Primary: e.Primary})
	}
	return out
}

type scimGroupJSON struct {
	ExternalID  string `json:"externalId"`
	DisplayName string `json:"displayName"`
	Members     []struct {
		Value string `json:"value"`
	} `json:"members"`
}

func (s *Server) decodeSCIMBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "invalid request body")
		return false
	}
	if err := json.Unmarshal(body, dst); err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "invalid JSON body")
		return false
	}
	return true
}

func parseSCIMFilter(r *http.Request, allowed map[string]bool) (attr, value string, err error) {
	raw := strings.TrimSpace(r.URL.Query().Get("filter"))
	if raw == "" {
		return "", "", nil
	}
	// Supported grammar: <attr> eq "<value>" (RFC 7644 §3.4.2.2 subset).
	parts := strings.SplitN(raw, " eq ", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("unsupported filter")
	}
	attr = strings.TrimSpace(parts[0])
	if !allowed[attr] {
		return "", "", fmt.Errorf("unsupported filter attribute %q", attr)
	}
	v := strings.TrimSpace(parts[1])
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return "", "", fmt.Errorf("filter value must be quoted")
	}
	return attr, v[1 : len(v)-1], nil
}

func parseSCIMPagination(r *http.Request) (startIndex, count int) {
	startIndex = 1
	count = 100
	if v := r.URL.Query().Get("startIndex"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			startIndex = n
		}
	}
	if v := r.URL.Query().Get("count"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			count = n
		}
	}
	if count > 200 {
		count = 200
	}
	return startIndex, count
}

func (s *Server) handleSCIMServiceProviderConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateSCIM(w, r); !ok {
		return
	}
	writeSCIMJSON(w, http.StatusOK, "", map[string]any{
		"schemas":          []string{scimSchemaSPConfig},
		"documentationUri": "https://tanpopo.ai/docs/scim",
		"patch":            map[string]any{"supported": true},
		"bulk":             map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":           map[string]any{"supported": true, "maxResults": 200},
		"changePassword":   map[string]any{"supported": false},
		"sort":             map[string]any{"supported": false},
		"etag":             map[string]any{"supported": true},
		"authenticationSchemes": []map[string]any{{
			"type": "oauthbearertoken", "name": "SCIM Token",
			"description": "Tanpopo SCIM provisioning token (scim_tp_*)",
		}},
	})
}

func (s *Server) handleSCIMSchemas(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateSCIM(w, r); !ok {
		return
	}
	writeSCIMJSON(w, http.StatusOK, "", map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": 2, "startIndex": 1, "itemsPerPage": 2,
		"Resources": []any{scimUserSchema(), scimGroupSchema()},
	})
}

func (s *Server) handleSCIMSchema(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateSCIM(w, r); !ok {
		return
	}
	switch strings.TrimSpace(r.PathValue("schemaId")) {
	case scimSchemaUser:
		writeSCIMJSON(w, http.StatusOK, "", scimUserSchema())
	case scimSchemaGroup:
		writeSCIMJSON(w, http.StatusOK, "", scimGroupSchema())
	default:
		writeSCIMError(w, http.StatusNotFound, "invalidValue", "schema not found")
	}
}

func scimUserSchema() map[string]any {
	attr := func(name, typ, desc string, required bool) map[string]any {
		return map[string]any{"name": name, "type": typ, "multiValued": false, "description": desc, "required": required, "readOnly": false}
	}
	return map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:Schema"},
		"id":      scimSchemaUser, "name": "User", "description": "Tanpopo SCIM User",
		"attributes": []any{
			attr("userName", "string", "Unique user identifier (email)", true),
			attr("displayName", "string", "Display name", false),
			attr("active", "boolean", "Active state", false),
			attr("externalId", "string", "IdP external identifier", false),
		},
		"meta": map[string]any{"resourceType": "Schema"},
	}
}

func scimGroupSchema() map[string]any {
	return map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:Schema"},
		"id":      scimSchemaGroup, "name": "Group", "description": "Tanpopo SCIM Group",
		"attributes": []any{
			map[string]any{"name": "displayName", "type": "string", "multiValued": false, "required": true, "readOnly": false},
			map[string]any{"name": "members", "type": "reference", "multiValued": true, "required": false, "readOnly": false},
			map[string]any{"name": "externalId", "type": "string", "multiValued": false, "required": false, "readOnly": false},
		},
		"meta": map[string]any{"resourceType": "Schema"},
	}
}

func (s *Server) handleSCIMResourceTypes(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateSCIM(w, r); !ok {
		return
	}
	writeSCIMJSON(w, http.StatusOK, "", map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": 2, "startIndex": 1, "itemsPerPage": 2,
		"Resources": []any{
			map[string]any{"schemas": []string{scimSchemaResourceType}, "id": "User", "name": "User", "endpoint": "/Users", "schema": scimSchemaUser, "meta": map[string]any{"resourceType": "ResourceType"}},
			map[string]any{"schemas": []string{scimSchemaResourceType}, "id": "Group", "name": "Group", "endpoint": "/Groups", "schema": scimSchemaGroup, "meta": map[string]any{"resourceType": "ResourceType"}},
		},
	})
}

// --- Users --------------------------------------------------------------------

func (s *Server) handleSCIMListUsers(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	attr, value, ferr := parseSCIMFilter(r, map[string]bool{"userName": true, "displayName": true})
	if ferr != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidFilter", ferr.Error())
		return
	}
	userNameFilter := ""
	displayNameFilter := ""
	if attr == "userName" {
		userNameFilter = value
	}
	if attr == "displayName" {
		displayNameFilter = value
	}
	startIndex, count := parseSCIMPagination(r)
	users, total, err := s.scimSvc.ListUsers(r.Context(), scx.orgID, userNameFilter, displayNameFilter, startIndex, count)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	resources := []map[string]any{}
	for _, u := range users {
		resources = append(resources, userToSCIM(u))
	}
	writeSCIMJSON(w, http.StatusOK, "", map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": total, "startIndex": startIndex, "itemsPerPage": len(resources),
		"Resources": resources,
	})
}

type scimGroupRef struct {
	Value   string `json:"value"`
	Display string `json:"display"`
}

// scimResolveGroup locates a group by display name, then by ID/external ID.
func (s *Server) scimResolveGroup(ctx context.Context, orgID, name string) (*scim.Group, error) {
	if grp, err := s.scimSvc.GetGroupByDisplayName(ctx, orgID, name); err == nil {
		return grp, nil
	}
	if grp, err := s.scimSvc.GetGroup(ctx, orgID, name); err == nil {
		return grp, nil
	}
	return s.scimSvc.GetGroupByExternalID(ctx, orgID, name)
}

func (s *Server) scimAddUserToGroup(ctx context.Context, orgID, userID, name string) error {
	grp, err := s.scimResolveGroup(ctx, orgID, name)
	if err != nil {
		grp, err = s.scimSvc.CreateGroup(ctx, orgID, scim.GroupInput{DisplayName: name})
		if err != nil {
			return err
		}
	}
	for _, m := range grp.Members {
		if m == userID {
			return nil
		}
	}
	_, err = s.scimSvc.ReplaceGroupMembers(ctx, orgID, grp.ID, append(append([]string{}, grp.Members...), userID))
	return err
}

func (s *Server) scimRemoveUserFromGroup(ctx context.Context, orgID, userID, name string) error {
	grp, err := s.scimResolveGroup(ctx, orgID, name)
	if err != nil {
		return nil // idempotent removal of a non-existent group
	}
	members := make([]string, 0, len(grp.Members))
	for _, m := range grp.Members {
		if m != userID {
			members = append(members, m)
		}
	}
	_, err = s.scimSvc.ReplaceGroupMembers(ctx, orgID, grp.ID, members)
	return err
}

func scimGroupRefs(groups []struct {
	Value   string `json:"value"`
	Display string `json:"display"`
}) []scimGroupRef {
	out := make([]scimGroupRef, 0, len(groups))
	for _, g := range groups {
		out = append(out, scimGroupRef{Value: g.Value, Display: g.Display})
	}
	return out
}

func (s *Server) scimEnsureUserGroups(ctx context.Context, orgID, userID string, groups []scimGroupRef) error {
	for _, g := range groups {
		name := strings.TrimSpace(g.Display)
		if name == "" {
			name = strings.TrimSpace(g.Value)
		}
		if name == "" {
			continue
		}
		if err := s.scimAddUserToGroup(ctx, orgID, userID, name); err != nil {
			return err
		}
	}
	return nil
}

// scimReplaceUserGroups reconciles membership exactly: the user is removed
// from every existing group, then added to the named groups (PUT semantics).
func (s *Server) scimReplaceUserGroups(ctx context.Context, orgID, userID string, groups []scimGroupRef) error {
	existing, _, err := s.scimSvc.ListGroups(ctx, orgID, "", 1, 0)
	if err != nil {
		return err
	}
	for _, grp := range existing {
		if err := s.scimRemoveUserFromGroup(ctx, orgID, userID, grp.DisplayName); err != nil {
			return err
		}
	}
	return s.scimEnsureUserGroups(ctx, orgID, userID, groups)
}

func (s *Server) handleSCIMCreateUser(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	var in scimUserJSON
	if !s.decodeSCIMBody(w, r, &in) {
		return
	}
	user, err := s.scimSvc.CreateUser(r.Context(), scx.orgID, in.toInput())
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	if err := s.scimEnsureUserGroups(r.Context(), scx.orgID, user.ID, scimGroupRefs(in.Groups)); err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	if refreshed, gerr := s.scimSvc.GetUser(r.Context(), scx.orgID, user.ID); gerr == nil {
		user = refreshed
	}
	writeSCIMJSON(w, http.StatusCreated, fmt.Sprintf(`W/"%d"`, user.Version), userToSCIM(user))
}

func (s *Server) resolveSCIMUserID(r *http.Request, orgID, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if u, err := s.scimSvc.GetUser(r.Context(), orgID, ref); err == nil {
		return u.ID, nil
	}
	if u, err := s.scimSvc.GetUserByExternalID(r.Context(), orgID, ref); err == nil {
		return u.ID, nil
	}
	return "", scim.ErrNotFound
}

func (s *Server) handleSCIMGetUser(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	userID, err := s.resolveSCIMUserID(r, scx.orgID, strings.TrimSpace(r.PathValue("userId")))
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	user, err := s.scimSvc.GetUser(r.Context(), scx.orgID, userID)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, fmt.Sprintf(`W/"%d"`, user.Version), userToSCIM(user))
}

func (s *Server) handleSCIMReplaceUser(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	userID, err := s.resolveSCIMUserID(r, scx.orgID, strings.TrimSpace(r.PathValue("userId")))
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	var in scimUserJSON
	if !s.decodeSCIMBody(w, r, &in) {
		return
	}
	user, err := s.scimSvc.UpdateUser(r.Context(), scx.orgID, userID, in.toInput())
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	if in.Groups != nil {
		if err := s.scimReplaceUserGroups(r.Context(), scx.orgID, userID, scimGroupRefs(in.Groups)); err != nil {
			writeSCIMServiceError(w, err)
			return
		}
		if refreshed, gerr := s.scimSvc.GetUser(r.Context(), scx.orgID, userID); gerr == nil {
			user = refreshed
		}
	}
	writeSCIMJSON(w, http.StatusOK, fmt.Sprintf(`W/"%d"`, user.Version), userToSCIM(user))
}

type scimPatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

type scimPatchRequest struct {
	Schemas    []string      `json:"schemas"`
	Operations []scimPatchOp `json:"Operations"`
}

func (s *Server) handleSCIMPatchUser(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	userID, err := s.resolveSCIMUserID(r, scx.orgID, strings.TrimSpace(r.PathValue("userId")))
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	var patch scimPatchRequest
	if !s.decodeSCIMBody(w, r, &patch) {
		return
	}
	current, err := s.scimSvc.GetUser(r.Context(), scx.orgID, userID)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	input := scim.UserInput{UserName: current.UserName, DisplayName: current.DisplayName, Emails: []scim.SCIMEmail{{Value: current.Email, Type: "work", Primary: true}}}
	changed := false
	type pendingGroupOp struct {
		op    string
		refs  []scimGroupRef
		pathV string
	}
	var groupOps []pendingGroupOp
	for _, op := range patch.Operations {
		opName := strings.ToLower(strings.TrimSpace(op.Op))
		path := strings.TrimSpace(op.Path)
		switch {
		case path == "active":
			if opName == "remove" {
				writeSCIMError(w, http.StatusBadRequest, "invalidPath", "cannot remove active")
				return
			}
			var b bool
			if err := json.Unmarshal(op.Value, &b); err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidValue", "active must be boolean")
				return
			}
			input.Active = &b
			changed = true
		case path == "userName", path == "emails":
			if path == "userName" {
				var v string
				if err := json.Unmarshal(op.Value, &v); err != nil {
					writeSCIMError(w, http.StatusBadRequest, "invalidValue", "userName must be string")
					return
				}
				input.UserName = v
			} else {
				var emails []scimEmailJSON
				if err := json.Unmarshal(op.Value, &emails); err != nil {
					writeSCIMError(w, http.StatusBadRequest, "invalidValue", "emails must be an array")
					return
				}
				input.Emails = nil
				for _, e := range emails {
					input.Emails = append(input.Emails, scim.SCIMEmail{Value: e.Value, Type: e.Type, Primary: e.Primary})
				}
			}
			changed = true
		case path == "displayName":
			var v string
			if err := json.Unmarshal(op.Value, &v); err == nil {
				input.DisplayName = v
				changed = true
			}
		case strings.HasPrefix(path, "name."):
			var v string
			if err := json.Unmarshal(op.Value, &v); err == nil {
				switch strings.TrimPrefix(path, "name.") {
				case "givenName":
					input.GivenName = v
				case "familyName":
					input.FamilyName = v
				case "formatted":
					input.DisplayName = v
				}
				changed = true
			}
		case path == "groups" || strings.HasPrefix(path, "groups["):
			var refs []scimGroupRef
			if len(op.Value) > 0 && string(op.Value) != "null" {
				if err := json.Unmarshal(op.Value, &refs); err != nil {
					writeSCIMError(w, http.StatusBadRequest, "invalidValue", "groups must be an array")
					return
				}
			}
			pathVal := ""
			if strings.HasPrefix(path, "groups[") {
				if q1 := strings.Index(path, "\""); q1 >= 0 {
					if q2 := strings.Index(path[q1+1:], "\""); q2 >= 0 {
						pathVal = path[q1+1 : q1+1+q2]
					}
				}
			}
			groupOps = append(groupOps, pendingGroupOp{op: opName, refs: refs, pathV: pathVal})
			changed = true
		default:
			writeSCIMError(w, http.StatusBadRequest, "invalidPath", "unsupported patch path "+path)
			return
		}
	}
	var user *scim.User
	if changed {
		user, err = s.scimSvc.UpdateUser(r.Context(), scx.orgID, userID, input)
	} else {
		user = current
	}
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	for _, gop := range groupOps {
		refs := gop.refs
		if len(refs) == 0 && gop.pathV != "" {
			refs = []scimGroupRef{{Value: gop.pathV}}
		}
		switch gop.op {
		case "add":
			for _, ref := range refs {
				name := strings.TrimSpace(ref.Display)
				if name == "" {
					name = strings.TrimSpace(ref.Value)
				}
				if name == "" {
					continue
				}
				if err := s.scimAddUserToGroup(r.Context(), scx.orgID, userID, name); err != nil {
					writeSCIMServiceError(w, err)
					return
				}
			}
		case "remove":
			if len(refs) == 0 {
				// Remove from all groups.
				if err := s.scimReplaceUserGroups(r.Context(), scx.orgID, userID, nil); err != nil {
					writeSCIMServiceError(w, err)
					return
				}
				break
			}
			for _, ref := range refs {
				name := strings.TrimSpace(ref.Display)
				if name == "" {
					name = strings.TrimSpace(ref.Value)
				}
				if name == "" {
					continue
				}
				if err := s.scimRemoveUserFromGroup(r.Context(), scx.orgID, userID, name); err != nil {
					writeSCIMServiceError(w, err)
					return
				}
			}
		case "replace":
			names := refs
			if err := s.scimReplaceUserGroups(r.Context(), scx.orgID, userID, names); err != nil {
				writeSCIMServiceError(w, err)
				return
			}
		default:
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "unsupported groups patch op "+gop.op)
			return
		}
	}
	if len(groupOps) > 0 {
		if refreshed, gerr := s.scimSvc.GetUser(r.Context(), scx.orgID, userID); gerr == nil {
			user = refreshed
		}
	}
	writeSCIMJSON(w, http.StatusOK, fmt.Sprintf(`W/"%d"`, user.Version), userToSCIM(user))
}

func (s *Server) handleSCIMDeleteUser(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	userID, err := s.resolveSCIMUserID(r, scx.orgID, strings.TrimSpace(r.PathValue("userId")))
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	if _, err := s.scimSvc.DeprovisionUser(r.Context(), scx.orgID, userID); err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Groups -------------------------------------------------------------------

func (s *Server) resolveSCIMMemberIDs(r *http.Request, orgID string, members []struct {
	Value string `json:"value"`
}) ([]string, error) {
	var out []string
	for _, m := range members {
		id, err := s.resolveSCIMUserID(r, orgID, m.Value)
		if err != nil {
			return nil, fmt.Errorf("%w: member %q not found", scim.ErrInvalidInput, m.Value)
		}
		out = append(out, id)
	}
	return out, nil
}

func (s *Server) handleSCIMListGroups(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	attr, value, ferr := parseSCIMFilter(r, map[string]bool{"displayName": true})
	if ferr != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidFilter", ferr.Error())
		return
	}
	_ = attr
	startIndex, count := parseSCIMPagination(r)
	groups, total, err := s.scimSvc.ListGroups(r.Context(), scx.orgID, value, startIndex, count)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	resources := []map[string]any{}
	for _, g := range groups {
		resources = append(resources, groupToSCIM(g))
	}
	writeSCIMJSON(w, http.StatusOK, "", map[string]any{
		"schemas":      []string{scimSchemaList},
		"totalResults": total, "startIndex": startIndex, "itemsPerPage": len(resources),
		"Resources": resources,
	})
}

func (s *Server) handleSCIMCreateGroup(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	var in scimGroupJSON
	if !s.decodeSCIMBody(w, r, &in) {
		return
	}
	memberIDs, err := s.resolveSCIMMemberIDs(r, scx.orgID, in.Members)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	group, err := s.scimSvc.CreateGroup(r.Context(), scx.orgID, scim.GroupInput{
		DisplayName: in.DisplayName, ExternalID: in.ExternalID, Members: memberIDs,
	})
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusCreated, fmt.Sprintf(`W/"%d"`, group.Version), groupToSCIM(group))
}

func (s *Server) handleSCIMGetGroup(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	group, err := s.scimSvc.GetGroup(r.Context(), scx.orgID, strings.TrimSpace(r.PathValue("groupId")))
	if err != nil {
		// Fall back to externalId / displayName resolution (Entra flows).
		if g2, ferr := s.scimSvc.GetGroupByExternalID(r.Context(), scx.orgID, strings.TrimSpace(r.PathValue("groupId"))); ferr == nil {
			group, err = g2, nil
		}
	}
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, fmt.Sprintf(`W/"%d"`, group.Version), groupToSCIM(group))
}

func (s *Server) handleSCIMReplaceGroup(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	groupID := strings.TrimSpace(r.PathValue("groupId"))
	var in scimGroupJSON
	if !s.decodeSCIMBody(w, r, &in) {
		return
	}
	memberIDs, err := s.resolveSCIMMemberIDs(r, scx.orgID, in.Members)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	group, err := s.scimSvc.ReplaceGroupMembers(r.Context(), scx.orgID, groupID, memberIDs)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, fmt.Sprintf(`W/"%d"`, group.Version), groupToSCIM(group))
}

func (s *Server) handleSCIMPatchGroup(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	groupID := strings.TrimSpace(r.PathValue("groupId"))
	current, err := s.scimSvc.GetGroup(r.Context(), scx.orgID, groupID)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	var patch scimPatchRequest
	if !s.decodeSCIMBody(w, r, &patch) {
		return
	}
	members := append([]string{}, current.Members...)
	for _, op := range patch.Operations {
		opName := strings.ToLower(strings.TrimSpace(op.Op))
		path := strings.TrimSpace(op.Path)
		if path != "members" && !strings.HasPrefix(path, "members[") {
			writeSCIMError(w, http.StatusBadRequest, "invalidPath", "unsupported patch path "+path)
			return
		}
		var refs []struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(op.Value, &refs); err != nil {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "members must be an array of {value}")
			return
		}
		ids, err := s.resolveSCIMMemberIDs(r, scx.orgID, refs)
		if err != nil {
			writeSCIMServiceError(w, err)
			return
		}
		switch opName {
		case "add":
			members = append(members, ids...)
		case "remove":
			remove := map[string]bool{}
			for _, id := range ids {
				remove[id] = true
			}
			var kept []string
			for _, m := range members {
				if !remove[m] {
					kept = append(kept, m)
				}
			}
			members = kept
		case "replace":
			members = ids
		default:
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "unsupported patch op "+opName)
			return
		}
	}
	group, err := s.scimSvc.ReplaceGroupMembers(r.Context(), scx.orgID, groupID, members)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIMJSON(w, http.StatusOK, fmt.Sprintf(`W/"%d"`, group.Version), groupToSCIM(group))
}

func (s *Server) handleSCIMDeleteGroup(w http.ResponseWriter, r *http.Request) {
	scx, ok := s.authenticateSCIM(w, r)
	if !ok {
		return
	}
	if err := s.scimSvc.DeleteGroup(r.Context(), scx.orgID, strings.TrimSpace(r.PathValue("groupId"))); err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Admin-plane SCIM token lifecycle -----------------------------------------

type scimTokenDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Prefix       string `json:"token_prefix"`
	State        string `json:"state"`
	ExpiresAtMs  int64  `json:"expires_at_ms"`
	LastUsedAtMs *int64 `json:"last_used_at_ms,omitempty"`
	CreatedAtMs  int64  `json:"created_at_ms"`
	Token        string `json:"token,omitempty"`
}

func scimTokenToDTO(rec *scim.TokenRecord, raw string) scimTokenDTO {
	return scimTokenDTO{
		ID: rec.ID, Name: rec.Name, Prefix: rec.Prefix, State: rec.State,
		ExpiresAtMs: rec.ExpiresAtMs, LastUsedAtMs: rec.LastUsedAtMs,
		CreatedAtMs: rec.CreatedAtMs, Token: raw,
	}
}

func (s *Server) handleListSCIMTokens(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSCIMTokenRead, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	toks, err := s.scimSvc.ListTokens(r.Context(), orgID)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing SCIM tokens", true, nil)
		return
	}
	out := make([]scimTokenDTO, 0, len(toks))
	for i := range toks {
		out = append(out, scimTokenToDTO(&toks[i], ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) handleCreateSCIMToken(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
		Days int    `json:"ttl_days"`
	}
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSCIMTokenWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	ttl := 365 * 24 * time.Hour
	if req.Days > 0 {
		ttl = time.Duration(req.Days) * 24 * time.Hour
	}
	raw, rec, err := s.scimSvc.CreateToken(r.Context(), orgID, req.Name, sc.Actor.PrincipalID, ttl)
	if err != nil {
		if errors.Is(err, scim.ErrInvalidInput) {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed creating SCIM token", true, nil)
		return
	}
	writeJSON(w, http.StatusCreated, scimTokenToDTO(rec, raw))
}

func (s *Server) handleRotateSCIMToken(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSCIMTokenWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	raw, rec, err := s.scimSvc.RotateToken(r.Context(), orgID, strings.TrimSpace(r.PathValue("tokenId")), time.Hour)
	if err != nil {
		if errors.Is(err, scim.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "SCIM token not found", false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", err.Error(), false, nil)
		return
	}
	writeJSON(w, http.StatusOK, scimTokenToDTO(rec, raw))
}

func (s *Server) handleRevokeSCIMToken(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSCIMTokenWrite, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	if err := s.scimSvc.RevokeToken(r.Context(), orgID, strings.TrimSpace(r.PathValue("tokenId"))); err != nil {
		if errors.Is(err, scim.ErrNotFound) {
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "SCIM token not found", false, nil)
			return
		}
		if errors.Is(err, scim.ErrConflict) {
			writeErrorEnvelope(w, r, http.StatusConflict, "resource_already_exists", "conflict_error", err.Error(), false, nil)
			return
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed revoking SCIM token", true, nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
