// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
)

// Validate fully validates one tanpopo.ui.v1 descriptor document against
// the frozen schema rules (tanpopo-ui-v1.schema.json) and DOC-13 §6, and
// returns the typed descriptor plus its JCS-canonical encoding (the form
// persisted in extension_ui_descriptors.descriptor_jcs_json). Every
// failure wraps ErrInvalidDescriptor so handlers can map it to HTTP 422
// invalid_declarative_ui_schema without echoing payload internals.
func Validate(raw []byte) (*Descriptor, []byte, error) {
	if len(raw) == 0 || len(raw) > MaxDescriptorBytes {
		return nil, nil, fmt.Errorf("%w: descriptor size must be 1..%d bytes", ErrInvalidDescriptor, MaxDescriptorBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, fmt.Errorf("%w: malformed JSON: %v", ErrInvalidDescriptor, err)
	}
	root, err := asObject(doc, "$")
	if err != nil {
		return nil, nil, err
	}
	if err := validateZeroCodeFence(doc, "$"); err != nil {
		return nil, nil, err
	}
	if err := validateTopLevel(root); err != nil {
		return nil, nil, err
	}
	// Typed decode uses plain float64 numbers; run it on a fresh decode.
	var descriptor Descriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return nil, nil, fmt.Errorf("%w: typed decode failed: %v", ErrInvalidDescriptor, err)
	}
	if err := validateCrossReferences(&descriptor); err != nil {
		return nil, nil, err
	}
	canonical, err := jcs.CanonicalizeJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: canonicalization failed: %v", ErrInvalidDescriptor, err)
	}
	return &descriptor, canonical, nil
}

var (
	identifierRe     = regexp.MustCompile(`^[a-z][a-z0-9_.-]{1,63}$`)
	i18nKeyRe        = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)+$`)
	permissionRe     = regexp.MustCompile(`^[a-z][a-z0-9_]*:[a-z][a-z0-9_]*:[a-z][a-z0-9_]*$`)
	packageIDRe      = regexp.MustCompile(`^(@[a-z0-9][a-z0-9-]*/)?[a-z0-9][a-z0-9._-]{1,63}$`)
	safeIconRe       = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
	secretSlotRe     = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	selectValueRe    = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,64}$`)
	dataEndpointRe   = regexp.MustCompile(`^/admin/v1/extensions/([a-zA-Z0-9_-]+|\{installationId\})/ui-data/[a-z][a-zA-Z0-9_-]{1,63}$`)
	actionEndpointRe = regexp.MustCompile(`^/admin/v1/extensions/([a-zA-Z0-9_-]+|\{installationId\})/ui-actions/[a-z][a-zA-Z0-9_-]{1,63}$`)
)

func failf(path, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrInvalidDescriptor, path, fmt.Sprintf(format, args...))
}

func asObject(v any, path string) (map[string]any, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, failf(path, "must be an object")
	}
	return obj, nil
}

func asArray(v any, path string) ([]any, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, failf(path, "must be an array")
	}
	return arr, nil
}

func checkKeys(obj map[string]any, allowed, required []string, path string) error {
	allowedSet := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		allowedSet[k] = true
	}
	for k := range obj {
		if !allowedSet[k] {
			return failf(path, "unknown property %q", k)
		}
	}
	for _, k := range required {
		if _, ok := obj[k]; !ok {
			return failf(path, "missing required property %q", k)
		}
	}
	return nil
}

func stringField(obj map[string]any, key, path string) (string, bool, error) {
	v, present := obj[key]
	if !present {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", true, failf(path+"."+key, "must be a string")
	}
	return s, true, nil
}

func boolField(obj map[string]any, key, path string) (bool, bool, error) {
	v, present := obj[key]
	if !present {
		return false, false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, true, failf(path+"."+key, "must be a boolean")
	}
	return b, true, nil
}

func intField(obj map[string]any, key, path string) (int, bool, error) {
	v, present := obj[key]
	if !present {
		return 0, false, nil
	}
	n, ok := v.(json.Number)
	if !ok {
		return 0, true, failf(path+"."+key, "must be an integer")
	}
	i, err := n.Int64()
	if err != nil {
		return 0, true, failf(path+"."+key, "must be an integer")
	}
	return int(i), true, nil
}

func numberField(obj map[string]any, key, path string) (float64, bool, error) {
	v, present := obj[key]
	if !present {
		return 0, false, nil
	}
	n, ok := v.(json.Number)
	if !ok {
		return 0, true, failf(path+"."+key, "must be a number")
	}
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, true, failf(path+"."+key, "must be a finite number")
	}
	return f, true, nil
}

func checkIdentifier(s, path string) error {
	if len(s) > 64 || !identifierRe.MatchString(s) {
		return failf(path, "invalid identifier %q", s)
	}
	return nil
}

func checkI18nKey(s, path string) error {
	if len(s) > 128 || !i18nKeyRe.MatchString(s) {
		return failf(path, "invalid i18n key %q", s)
	}
	return nil
}

func checkPermission(s, path string) error {
	if len(s) > 96 || !permissionRe.MatchString(s) {
		return failf(path, "invalid permission code %q", s)
	}
	return nil
}

func checkEnum(s string, allowed []string, path string) error {
	for _, a := range allowed {
		if s == a {
			return nil
		}
	}
	return failf(path, "invalid value %q", s)
}

func checkBindPath(s, path string) error {
	if _, err := ParseRestrictedPath(s); err != nil {
		return failf(path, "%v", err)
	}
	return nil
}

// validateZeroCodeFence rejects markup/script/URI payloads anywhere in
// the document (values and keys). Extension JSON is data, never code:
type zeroCodeNeedle struct{ needle, what string }

var zeroCodeNeedles = []zeroCodeNeedle{
	{"<script", "script markup"},
	{"<iframe", "iframe markup"},
	{"<embed", "embed markup"},
	{"<object", "object markup"},
	{"<style", "style markup"},
	{"javascript:", "javascript URI"},
	{"data:text/html", "data html URI"},
	{"vbscript:", "vbscript URI"},
}

func validateZeroCodeFence(v any, path string) error {
	switch node := v.(type) {
	case string:
		lower := strings.ToLower(node)
		for _, n := range zeroCodeNeedles {
			if strings.Contains(lower, n.needle) {
				return failf(path, "forbidden %s in descriptor", n.what)
			}
		}
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return failf(path, "external URL %q is forbidden in descriptors", node)
		}
	case map[string]any:
		for k, child := range node {
			if err := validateZeroCodeFence(k, path); err != nil {
				return err
			}
			if err := validateZeroCodeFence(child, path+"."+k); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range node {
			if err := validateZeroCodeFence(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateTopLevel(root map[string]any) error {
	if err := checkKeys(root,
		[]string{"schema_version", "package_id", "supported_locales", "data_sources", "actions", "contributions"},
		[]string{"schema_version", "package_id", "contributions"}, "$"); err != nil {
		return err
	}
	version, present, err := stringField(root, "schema_version", "$")
	if err != nil {
		return err
	}
	_ = present
	if version != SchemaVersion {
		return failf("$.schema_version", "must be %q", SchemaVersion)
	}
	pkg, _, err := stringField(root, "package_id", "$")
	if err != nil {
		return err
	}
	if len(pkg) > 128 || !packageIDRe.MatchString(pkg) {
		return failf("$.package_id", "invalid package id %q", pkg)
	}
	if rawLocales, ok := root["supported_locales"]; ok {
		locales, err := asArray(rawLocales, "$.supported_locales")
		if err != nil {
			return err
		}
		if len(locales) != len(CanonicalLocales) {
			return failf("$.supported_locales", "must declare exactly %d locales", len(CanonicalLocales))
		}
		seen := map[string]bool{}
		canonical := map[string]bool{}
		for _, l := range CanonicalLocales {
			canonical[l] = true
		}
		for i, item := range locales {
			s, ok := item.(string)
			p := fmt.Sprintf("$.supported_locales[%d]", i)
			if !ok || !canonical[s] {
				return failf(p, "unknown locale %v", item)
			}
			if seen[s] {
				return failf(p, "duplicate locale %q", s)
			}
			seen[s] = true
		}
	}
	if rawSources, ok := root["data_sources"]; ok {
		sources, err := asArray(rawSources, "$.data_sources")
		if err != nil {
			return err
		}
		if len(sources) > MaxDataSources {
			return failf("$.data_sources", "at most %d data sources", MaxDataSources)
		}
		seen := map[string]bool{}
		for i, item := range sources {
			p := fmt.Sprintf("$.data_sources[%d]", i)
			obj, err := asObject(item, p)
			if err != nil {
				return err
			}
			if err := validateDataSource(obj, p); err != nil {
				return err
			}
			id, _, _ := stringField(obj, "source_id", p)
			if seen[id] {
				return failf(p, "duplicate source_id %q", id)
			}
			seen[id] = true
		}
	}
	if rawActions, ok := root["actions"]; ok {
		actions, err := asArray(rawActions, "$.actions")
		if err != nil {
			return err
		}
		if len(actions) > MaxActions {
			return failf("$.actions", "at most %d actions", MaxActions)
		}
		seen := map[string]bool{}
		for i, item := range actions {
			p := fmt.Sprintf("$.actions[%d]", i)
			obj, err := asObject(item, p)
			if err != nil {
				return err
			}
			if err := validateActionDescriptor(obj, p); err != nil {
				return err
			}
			id, _, _ := stringField(obj, "action_id", p)
			if seen[id] {
				return failf(p, "duplicate action_id %q", id)
			}
			seen[id] = true
		}
	}
	contributions, err := asArray(root["contributions"], "$.contributions")
	if err != nil {
		return err
	}
	if len(contributions) < 1 || len(contributions) > MaxContributions {
		return failf("$.contributions", "must contain 1..%d contributions", MaxContributions)
	}
	seenIDs := map[string]bool{}
	seenSlots := map[string]bool{}
	for i, item := range contributions {
		p := fmt.Sprintf("$.contributions[%d]", i)
		obj, err := asObject(item, p)
		if err != nil {
			return err
		}
		id, slot, err := validateContribution(obj, p)
		if err != nil {
			return err
		}
		if seenIDs[id] {
			return failf(p, "duplicate contribution_id %q", id)
		}
		seenIDs[id] = true
		// extension_ui_descriptors is UNIQUE(extension_version_id, slot_name):
		// a descriptor may mount at most one contribution per slot.
		if seenSlots[slot] {
			return failf(p, "duplicate slot %q (one contribution per slot per descriptor)", slot)
		}
		seenSlots[slot] = true
	}
	return nil
}

func validateDataSource(obj map[string]any, path string) error {
	if err := checkKeys(obj,
		[]string{"source_id", "endpoint_path", "required_permission", "max_payload_bytes", "cache_ttl_seconds"},
		[]string{"source_id", "required_permission", "max_payload_bytes"}, path); err != nil {
		return err
	}
	id, _, err := stringField(obj, "source_id", path)
	if err != nil {
		return err
	}
	if err := checkIdentifier(id, path+".source_id"); err != nil {
		return err
	}
	if ep, present, err := stringField(obj, "endpoint_path", path); err != nil {
		return err
	} else if present && (len(ep) > 160 || !dataEndpointRe.MatchString(ep) || strings.Contains(ep, "..") || strings.Contains(ep, "//")) {
		return failf(path+".endpoint_path", "must stay inside the extension ui-data namespace")
	}
	perm, _, err := stringField(obj, "required_permission", path)
	if err != nil {
		return err
	}
	if err := checkPermission(perm, path+".required_permission"); err != nil {
		return err
	}
	maxBytes, _, err := intField(obj, "max_payload_bytes", path)
	if err != nil {
		return err
	}
	if maxBytes < MinDataSourcePayloadBytes || maxBytes > MaxDataSourcePayloadBytes {
		return failf(path+".max_payload_bytes", "must be %d..%d", MinDataSourcePayloadBytes, MaxDataSourcePayloadBytes)
	}
	if ttl, present, err := intField(obj, "cache_ttl_seconds", path); err != nil {
		return err
	} else if present && (ttl < 0 || ttl > 3600) {
		return failf(path+".cache_ttl_seconds", "must be 0..3600")
	}
	return nil
}

func validateActionDescriptor(obj map[string]any, path string) error {
	if err := checkKeys(obj,
		[]string{"action_id", "endpoint_path", "risk_class", "required_permission", "requires_if_match", "requires_csrf", "confirm_dialog_i18n_key"},
		[]string{"action_id", "risk_class", "required_permission", "requires_if_match", "requires_csrf"}, path); err != nil {
		return err
	}
	id, _, err := stringField(obj, "action_id", path)
	if err != nil {
		return err
	}
	if err := checkIdentifier(id, path+".action_id"); err != nil {
		return err
	}
	if ep, present, err := stringField(obj, "endpoint_path", path); err != nil {
		return err
	} else if present && (len(ep) > 160 || !actionEndpointRe.MatchString(ep) || strings.Contains(ep, "..") || strings.Contains(ep, "//")) {
		return failf(path+".endpoint_path", "must stay inside the extension ui-actions namespace")
	}
	risk, _, err := stringField(obj, "risk_class", path)
	if err != nil {
		return err
	}
	if err := checkEnum(risk, []string{RiskReadSafe, RiskMutating, RiskHighRiskFourEyes}, path+".risk_class"); err != nil {
		return err
	}
	perm, _, err := stringField(obj, "required_permission", path)
	if err != nil {
		return err
	}
	if err := checkPermission(perm, path+".required_permission"); err != nil {
		return err
	}
	for _, key := range []string{"requires_if_match", "requires_csrf"} {
		v, _, err := boolField(obj, key, path)
		if err != nil {
			return err
		}
		if !v {
			return failf(path+"."+key, "must be true for declarative actions")
		}
	}
	confirm, confirmPresent, err := stringField(obj, "confirm_dialog_i18n_key", path)
	if err != nil {
		return err
	}
	if confirmPresent {
		if err := checkI18nKey(confirm, path+".confirm_dialog_i18n_key"); err != nil {
			return err
		}
	} else if risk == RiskMutating || risk == RiskHighRiskFourEyes {
		return failf(path, "confirm_dialog_i18n_key is required for %s actions", risk)
	}
	return nil
}

var targetEntities = []string{
	"PROVIDER_CONNECTION", "LOGICAL_MODEL", "ROUTE", "MCP_SERVER",
	"A2A_AGENT", "TRACE", "EVAL_RUN", "EXTENSION_INSTALLATION",
}

func validateContribution(obj map[string]any, path string) (id, slot string, err error) {
	if err := checkKeys(obj,
		[]string{"contribution_id", "slot", "title_i18n_key", "subtitle_i18n_key", "icon", "target_entity", "data_source_id", "submit_action_id", "required_permission", "root_nodes"},
		[]string{"contribution_id", "slot", "title_i18n_key", "required_permission", "root_nodes"}, path); err != nil {
		return "", "", err
	}
	id, _, err = stringField(obj, "contribution_id", path)
	if err != nil {
		return "", "", err
	}
	if err := checkIdentifier(id, path+".contribution_id"); err != nil {
		return "", "", err
	}
	slot, _, err = stringField(obj, "slot", path)
	if err != nil {
		return "", "", err
	}
	slotKinds := make([]string, 0, len(AllSlotKinds()))
	for _, s := range AllSlotKinds() {
		slotKinds = append(slotKinds, string(s))
	}
	if err := checkEnum(slot, slotKinds, path+".slot"); err != nil {
		return "", "", err
	}
	title, _, err := stringField(obj, "title_i18n_key", path)
	if err != nil {
		return "", "", err
	}
	if err := checkI18nKey(title, path+".title_i18n_key"); err != nil {
		return "", "", err
	}
	if sub, present, err := stringField(obj, "subtitle_i18n_key", path); err != nil {
		return "", "", err
	} else if present {
		if err := checkI18nKey(sub, path+".subtitle_i18n_key"); err != nil {
			return "", "", err
		}
	}
	if icon, present, err := stringField(obj, "icon", path); err != nil {
		return "", "", err
	} else if present && !safeIconRe.MatchString(icon) {
		return "", "", failf(path+".icon", "icon must be a host-bundled SafeIconId")
	}
	if entity, present, err := stringField(obj, "target_entity", path); err != nil {
		return "", "", err
	} else if present {
		if err := checkEnum(entity, targetEntities, path+".target_entity"); err != nil {
			return "", "", err
		}
	}
	for _, key := range []string{"data_source_id", "submit_action_id"} {
		if ref, present, err := stringField(obj, key, path); err != nil {
			return "", "", err
		} else if present {
			if err := checkIdentifier(ref, path+"."+key); err != nil {
				return "", "", err
			}
		}
	}
	perm, _, err := stringField(obj, "required_permission", path)
	if err != nil {
		return "", "", err
	}
	if err := checkPermission(perm, path+".required_permission"); err != nil {
		return "", "", err
	}
	nodes, err := asArray(obj["root_nodes"], path+".root_nodes")
	if err != nil {
		return "", "", err
	}
	if len(nodes) < 1 || len(nodes) > 64 {
		return "", "", failf(path+".root_nodes", "must contain 1..64 root nodes")
	}
	state := &nodeWalkState{ids: map[string]bool{}}
	for i, item := range nodes {
		p := fmt.Sprintf("%s.root_nodes[%d]", path, i)
		nodeObj, err := asObject(item, p)
		if err != nil {
			return "", "", err
		}
		if err := validateNode(nodeObj, p, 0, state); err != nil {
			return "", "", err
		}
	}
	if state.count > MaxNodesPerContribution {
		return "", "", failf(path, "contribution exceeds %d semantic nodes (%d)", MaxNodesPerContribution, state.count)
	}
	return id, slot, nil
}

type nodeWalkState struct {
	count int
	ids   map[string]bool
}

var tableValueFormats = []string{"text", "monospace_id", "integer", "duration_ms", "timestamp_utc", "micro_usd", "pico_usd_str", "enum_i18n", "status_tone"}
var statValueFormats = []string{"integer", "duration_ms", "micro_usd", "pico_usd_str", "percentage_bps"}
var chartValueFormats = []string{"integer", "duration_ms", "micro_usd", "pico_usd_str"}

func validateNode(obj map[string]any, path string, sectionDepth int, state *nodeWalkState) error {
	state.count++
	nodeType, _, err := stringField(obj, "node_type", path)
	if err != nil {
		return err
	}
	nodeTypes := make([]string, 0, len(AllNodeTypes()))
	for _, t := range AllNodeTypes() {
		nodeTypes = append(nodeTypes, string(t))
	}
	if err := checkEnum(nodeType, nodeTypes, path+".node_type"); err != nil {
		return err
	}
	id, _, err := stringField(obj, "id", path)
	if err != nil {
		return err
	}
	if err := checkIdentifier(id, path+".id"); err != nil {
		return err
	}
	if state.ids[id] {
		return failf(path, "duplicate node id %q within contribution", id)
	}
	state.ids[id] = true

	switch NodeType(nodeType) {
	case NodeSection:
		if sectionDepth+1 > MaxSectionDepth {
			return failf(path, "section nesting exceeds depth %d", MaxSectionDepth)
		}
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "description_i18n_key", "visible_when", "children"},
			[]string{"id", "node_type", "i18n_key", "children"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		children, err := asArray(obj["children"], path+".children")
		if err != nil {
			return err
		}
		if len(children) < 1 || len(children) > 32 {
			return failf(path+".children", "must contain 1..32 children")
		}
		for i, item := range children {
			p := fmt.Sprintf("%s.children[%d]", path, i)
			child, err := asObject(item, p)
			if err != nil {
				return err
			}
			if err := validateNode(child, p, sectionDepth+1, state); err != nil {
				return err
			}
		}
		return nil
	case NodeFieldText:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "help_i18n_key", "placeholder_i18n_key", "bind_path", "required", "multiline", "min_length", "max_length", "visible_when"},
			[]string{"id", "node_type", "i18n_key", "bind_path"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		if err := checkBindPathField(obj, path); err != nil {
			return err
		}
		minLen, minPresent, err := intField(obj, "min_length", path)
		if err != nil {
			return err
		}
		maxLen, maxPresent, err := intField(obj, "max_length", path)
		if err != nil {
			return err
		}
		if minPresent && (minLen < 0 || minLen > MaxTextLength) {
			return failf(path+".min_length", "must be 0..%d", MaxTextLength)
		}
		if maxPresent && (maxLen < 0 || maxLen > MaxTextLength) {
			return failf(path+".max_length", "must be 0..%d", MaxTextLength)
		}
		if minPresent && maxPresent && minLen > maxLen {
			return failf(path, "min_length exceeds max_length")
		}
		return nil
	case NodeFieldNumber:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "help_i18n_key", "bind_path", "required", "integer_only", "minimum", "maximum", "visible_when"},
			[]string{"id", "node_type", "i18n_key", "bind_path"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		if err := checkBindPathField(obj, path); err != nil {
			return err
		}
		minimum, minPresent, err := numberField(obj, "minimum", path)
		if err != nil {
			return err
		}
		maximum, maxPresent, err := numberField(obj, "maximum", path)
		if err != nil {
			return err
		}
		if minPresent && maxPresent && minimum > maximum {
			return failf(path, "minimum exceeds maximum")
		}
		return nil
	case NodeFieldBoolean:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "help_i18n_key", "bind_path", "required", "default_value", "visible_when"},
			[]string{"id", "node_type", "i18n_key", "bind_path"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		return checkBindPathField(obj, path)
	case NodeFieldSelect, NodeFieldMultiSelect:
		allowed := []string{"id", "node_type", "i18n_key", "help_i18n_key", "bind_path", "required", "options", "visible_when"}
		if nodeType == string(NodeFieldMultiSelect) {
			allowed = append(allowed, "min_selected", "max_selected")
		}
		if err := checkKeys(obj, allowed, []string{"id", "node_type", "i18n_key", "bind_path", "options"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		if err := checkBindPathField(obj, path); err != nil {
			return err
		}
		if err := validateOptions(obj, path); err != nil {
			return err
		}
		if nodeType == string(NodeFieldMultiSelect) {
			minSel, minPresent, err := intField(obj, "min_selected", path)
			if err != nil {
				return err
			}
			maxSel, maxPresent, err := intField(obj, "max_selected", path)
			if err != nil {
				return err
			}
			if minPresent && (minSel < 0 || minSel > 64) {
				return failf(path+".min_selected", "must be 0..64")
			}
			if maxPresent && (maxSel < 1 || maxSel > 64) {
				return failf(path+".max_selected", "must be 1..64")
			}
			if minPresent && maxPresent && minSel > maxSel {
				return failf(path, "min_selected exceeds max_selected")
			}
		}
		return nil
	case NodeFieldSecretSlot:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "help_i18n_key", "x-tanpopo-secret-slot", "write_only", "required", "visible_when"},
			[]string{"id", "node_type", "i18n_key", "x-tanpopo-secret-slot", "write_only"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		slot, _, err := stringField(obj, "x-tanpopo-secret-slot", path)
		if err != nil {
			return err
		}
		if len(slot) > 64 || !secretSlotRe.MatchString(slot) {
			return failf(path+".x-tanpopo-secret-slot", "invalid secret slot name")
		}
		writeOnly, _, err := boolField(obj, "write_only", path)
		if err != nil {
			return err
		}
		if !writeOnly {
			return failf(path+".write_only", "secret slots must be write-only")
		}
		return nil
	case NodeFieldCode:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "bind_path", "language", "read_only", "max_bytes"},
			[]string{"id", "node_type", "i18n_key", "bind_path", "language"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		if err := checkBindPathField(obj, path); err != nil {
			return err
		}
		lang, _, err := stringField(obj, "language", path)
		if err != nil {
			return err
		}
		if err := checkEnum(lang, []string{"json", "yaml", "cel", "text"}, path+".language"); err != nil {
			return err
		}
		if maxBytes, present, err := intField(obj, "max_bytes", path); err != nil {
			return err
		} else if present && (maxBytes < 64 || maxBytes > MaxCodeBytes) {
			return failf(path+".max_bytes", "must be 64..%d", MaxCodeBytes)
		}
		return nil
	case NodeKeyValueList:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "items"},
			[]string{"id", "node_type", "i18n_key", "items"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		items, err := asArray(obj["items"], path+".items")
		if err != nil {
			return err
		}
		if len(items) < 1 || len(items) > 32 {
			return failf(path+".items", "must contain 1..32 items")
		}
		for i, item := range items {
			p := fmt.Sprintf("%s.items[%d]", path, i)
			col, err := asObject(item, p)
			if err != nil {
				return err
			}
			if err := validateTableColumn(col, p); err != nil {
				return err
			}
		}
		return nil
	case NodeStatGroup:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "stats"},
			[]string{"id", "node_type", "i18n_key", "stats"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		stats, err := asArray(obj["stats"], path+".stats")
		if err != nil {
			return err
		}
		if len(stats) < 1 || len(stats) > 8 {
			return failf(path+".stats", "must contain 1..8 stats")
		}
		for i, item := range stats {
			p := fmt.Sprintf("%s.stats[%d]", path, i)
			stat, err := asObject(item, p)
			if err != nil {
				return err
			}
			if err := checkKeys(stat, []string{"stat_id", "i18n_key", "bind_path", "value_format"},
				[]string{"stat_id", "i18n_key", "bind_path", "value_format"}, p); err != nil {
				return err
			}
			statID, _, err := stringField(stat, "stat_id", p)
			if err != nil {
				return err
			}
			if err := checkIdentifier(statID, p+".stat_id"); err != nil {
				return err
			}
			if err := checkI18nKeyField(stat, "i18n_key", p); err != nil {
				return err
			}
			if err := checkBindPathField(stat, p); err != nil {
				return err
			}
			format, _, err := stringField(stat, "value_format", p)
			if err != nil {
				return err
			}
			if err := checkEnum(format, statValueFormats, p+".value_format"); err != nil {
				return err
			}
		}
		return nil
	case NodeDataTable:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "rows_bind_path", "row_key_field", "columns", "empty_i18n_key"},
			[]string{"id", "node_type", "i18n_key", "rows_bind_path", "row_key_field", "columns", "empty_i18n_key"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		rowsPath, _, err := stringField(obj, "rows_bind_path", path)
		if err != nil {
			return err
		}
		if err := checkBindPath(rowsPath, path+".rows_bind_path"); err != nil {
			return err
		}
		keyField, _, err := stringField(obj, "row_key_field", path)
		if err != nil {
			return err
		}
		if err := checkIdentifier(keyField, path+".row_key_field"); err != nil {
			return err
		}
		if err := checkI18nKeyField(obj, "empty_i18n_key", path); err != nil {
			return err
		}
		columns, err := asArray(obj["columns"], path+".columns")
		if err != nil {
			return err
		}
		if len(columns) < 1 || len(columns) > 16 {
			return failf(path+".columns", "must contain 1..16 columns")
		}
		for i, item := range columns {
			p := fmt.Sprintf("%s.columns[%d]", path, i)
			col, err := asObject(item, p)
			if err != nil {
				return err
			}
			if err := validateTableColumn(col, p); err != nil {
				return err
			}
		}
		return nil
	case NodeChart:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "chart_kind", "series_bind_path", "x_field", "y_field", "y_value_format", "accessible_table_fallback"},
			[]string{"id", "node_type", "i18n_key", "chart_kind", "series_bind_path", "x_field", "y_field", "accessible_table_fallback"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		kind, _, err := stringField(obj, "chart_kind", path)
		if err != nil {
			return err
		}
		if err := checkEnum(kind, []string{"line", "bar", "stacked_bar", "area"}, path+".chart_kind"); err != nil {
			return err
		}
		seriesPath, _, err := stringField(obj, "series_bind_path", path)
		if err != nil {
			return err
		}
		if err := checkBindPath(seriesPath, path+".series_bind_path"); err != nil {
			return err
		}
		for _, key := range []string{"x_field", "y_field"} {
			field, _, err := stringField(obj, key, path)
			if err != nil {
				return err
			}
			if err := checkIdentifier(field, path+"."+key); err != nil {
				return err
			}
		}
		if format, present, err := stringField(obj, "y_value_format", path); err != nil {
			return err
		} else if present {
			if err := checkEnum(format, chartValueFormats, path+".y_value_format"); err != nil {
				return err
			}
		}
		fallback, _, err := boolField(obj, "accessible_table_fallback", path)
		if err != nil {
			return err
		}
		if !fallback {
			return failf(path+".accessible_table_fallback", "charts must declare accessible_table_fallback: true")
		}
		return nil
	case NodeAlert:
		if err := checkKeys(obj, []string{"id", "node_type", "tone", "i18n_key", "body_i18n_key", "visible_when"},
			[]string{"id", "node_type", "tone", "i18n_key"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		tone, _, err := stringField(obj, "tone", path)
		if err != nil {
			return err
		}
		if err := checkEnum(tone, []string{"neutral", "info", "success", "warning", "danger"}, path+".tone"); err != nil {
			return err
		}
		if err := checkOptionalI18nField(obj, "body_i18n_key", path); err != nil {
			return err
		}
		return nil
	case NodeActionButton:
		if err := checkKeys(obj, []string{"id", "node_type", "i18n_key", "action_id", "tone", "required_permission", "visible_when"},
			[]string{"id", "node_type", "i18n_key", "action_id", "tone"}, path); err != nil {
			return err
		}
		if err := checkNodeCommon(obj, path); err != nil {
			return err
		}
		actionID, _, err := stringField(obj, "action_id", path)
		if err != nil {
			return err
		}
		if err := checkIdentifier(actionID, path+".action_id"); err != nil {
			return err
		}
		tone, _, err := stringField(obj, "tone", path)
		if err != nil {
			return err
		}
		if err := checkEnum(tone, []string{"primary", "neutral", "danger"}, path+".tone"); err != nil {
			return err
		}
		if perm, present, err := stringField(obj, "required_permission", path); err != nil {
			return err
		} else if present {
			if err := checkPermission(perm, path+".required_permission"); err != nil {
				return err
			}
		}
		return nil
	}
	return failf(path, "unsupported node_type %q", nodeType)
}

func checkNodeCommon(obj map[string]any, path string) error {
	if err := checkI18nKeyField(obj, "i18n_key", path); err != nil {
		return err
	}
	for _, key := range []string{"description_i18n_key", "help_i18n_key", "placeholder_i18n_key"} {
		if err := checkOptionalI18nField(obj, key, path); err != nil {
			return err
		}
	}
	if raw, present := obj["visible_when"]; present {
		cond, err := asObject(raw, path+".visible_when")
		if err != nil {
			return err
		}
		if err := validateVisibilityCondition(cond, path+".visible_when"); err != nil {
			return err
		}
	}
	return nil
}

func checkI18nKeyField(obj map[string]any, key, path string) error {
	s, _, err := stringField(obj, key, path)
	if err != nil {
		return err
	}
	return checkI18nKey(s, path+"."+key)
}

func checkOptionalI18nField(obj map[string]any, key, path string) error {
	s, present, err := stringField(obj, key, path)
	if err != nil {
		return err
	}
	if present {
		return checkI18nKey(s, path+"."+key)
	}
	return nil
}

func checkBindPathField(obj map[string]any, path string) error {
	s, _, err := stringField(obj, "bind_path", path)
	if err != nil {
		return err
	}
	return checkBindPath(s, path+".bind_path")
}

func validateVisibilityCondition(obj map[string]any, path string) error {
	if err := checkKeys(obj, []string{"bind_path", "operator", "equals_value"},
		[]string{"bind_path", "operator", "equals_value"}, path); err != nil {
		return err
	}
	bp, _, err := stringField(obj, "bind_path", path)
	if err != nil {
		return err
	}
	if err := checkBindPath(bp, path+".bind_path"); err != nil {
		return err
	}
	op, _, err := stringField(obj, "operator", path)
	if err != nil {
		return err
	}
	if err := checkEnum(op, []string{"eq", "neq"}, path+".operator"); err != nil {
		return err
	}
	switch obj["equals_value"].(type) {
	case string, bool, json.Number:
	default:
		return failf(path+".equals_value", "must be a string, number, or boolean")
	}
	return nil
}

func validateOptions(obj map[string]any, path string) error {
	options, err := asArray(obj["options"], path+".options")
	if err != nil {
		return err
	}
	if len(options) < 1 || len(options) > 100 {
		return failf(path+".options", "must contain 1..100 options")
	}
	seen := map[string]bool{}
	for i, item := range options {
		p := fmt.Sprintf("%s.options[%d]", path, i)
		opt, err := asObject(item, p)
		if err != nil {
			return err
		}
		if err := checkKeys(opt, []string{"value", "i18n_key"}, []string{"value", "i18n_key"}, p); err != nil {
			return err
		}
		value, _, err := stringField(opt, "value", p)
		if err != nil {
			return err
		}
		if !selectValueRe.MatchString(value) {
			return failf(p+".value", "invalid option value %q", value)
		}
		if seen[value] {
			return failf(p, "duplicate option value %q", value)
		}
		seen[value] = true
		if err := checkI18nKeyField(opt, "i18n_key", p); err != nil {
			return err
		}
	}
	return nil
}

func validateTableColumn(obj map[string]any, path string) error {
	if err := checkKeys(obj, []string{"column_id", "i18n_key", "bind_path", "value_format", "enum_i18n_prefix"},
		[]string{"column_id", "i18n_key", "bind_path", "value_format"}, path); err != nil {
		return err
	}
	id, _, err := stringField(obj, "column_id", path)
	if err != nil {
		return err
	}
	if err := checkIdentifier(id, path+".column_id"); err != nil {
		return err
	}
	if err := checkI18nKeyField(obj, "i18n_key", path); err != nil {
		return err
	}
	if err := checkBindPathField(obj, path); err != nil {
		return err
	}
	format, _, err := stringField(obj, "value_format", path)
	if err != nil {
		return err
	}
	if err := checkEnum(format, tableValueFormats, path+".value_format"); err != nil {
		return err
	}
	if err := checkOptionalI18nField(obj, "enum_i18n_prefix", path); err != nil {
		return err
	}
	return nil
}

func validateCrossReferences(d *Descriptor) error {
	for ci, contribution := range d.Contributions {
		cPath := fmt.Sprintf("$.contributions[%d]", ci)
		if contribution.DataSourceID != "" && d.DataSourceByID(contribution.DataSourceID) == nil {
			return failf(cPath+".data_source_id", "unknown data source %q", contribution.DataSourceID)
		}
		if contribution.SubmitActionID != "" && d.ActionByID(contribution.SubmitActionID) == nil {
			return failf(cPath+".submit_action_id", "unknown action %q", contribution.SubmitActionID)
		}
		var walk func(nodes []SemanticNode, path string) error
		walk = func(nodes []SemanticNode, path string) error {
			for ni, node := range nodes {
				p := fmt.Sprintf("%s[%d]", path, ni)
				if node.NodeType == NodeActionButton && d.ActionByID(node.ActionID) == nil {
					return failf(p+".action_id", "unknown action %q", node.ActionID)
				}
				if err := walk(node.Children, p+".children"); err != nil {
					return err
				}
			}
			return nil
		}
		if err := walk(contribution.RootNodes, cPath+".root_nodes"); err != nil {
			return err
		}
	}
	return nil
}
