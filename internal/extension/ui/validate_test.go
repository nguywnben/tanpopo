// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import (
	"errors"
	"strings"
	"testing"
)

// validDescriptor exercises all 7-slot machinery with one contribution
// containing every semantic node type except a nested section shape.
const validDescriptor = `{
  "schema_version": "tanpopo.ui.v1",
  "package_id": "acme.ext-settings",
  "supported_locales": ["en","zh-Hans","zh-Hant","de","es","fr","id","it","ja","ko","pt","ru","th","tr","vi"],
  "data_sources": [
    {"source_id": "overview_data", "required_permission": "extensions:ui_data:read", "max_payload_bytes": 65536}
  ],
  "actions": [
    {"action_id": "save_settings", "risk_class": "MUTATING", "required_permission": "extensions:settings:write", "requires_if_match": true, "requires_csrf": true, "confirm_dialog_i18n_key": "ext.confirm_save"},
    {"action_id": "copy_summary", "risk_class": "READ_SAFE", "required_permission": "extensions:ui_data:read", "requires_if_match": true, "requires_csrf": true}
  ],
  "contributions": [
    {
      "contribution_id": "settings_main",
      "slot": "settings_form",
      "title_i18n_key": "ext.settings_title",
      "icon": "settings",
      "data_source_id": "overview_data",
      "submit_action_id": "save_settings",
      "required_permission": "extensions:ui_data:read",
      "root_nodes": [
        {"id": "sec_main", "node_type": "section", "i18n_key": "ext.section_main", "children": [
          {"id": "f_name", "node_type": "field.text", "i18n_key": "ext.field_name", "bind_path": "$.settings.name", "max_length": 128},
          {"id": "f_count", "node_type": "field.number", "i18n_key": "ext.field_count", "bind_path": "$.settings.count", "integer_only": true, "minimum": 0, "maximum": 10},
          {"id": "f_enabled", "node_type": "field.boolean", "i18n_key": "ext.field_enabled", "bind_path": "$.settings.enabled", "default_value": false},
          {"id": "f_mode", "node_type": "field.select", "i18n_key": "ext.field_mode", "bind_path": "$.settings.mode", "options": [{"value": "auto", "i18n_key": "ext.mode_auto"}, {"value": "manual", "i18n_key": "ext.mode_manual"}]},
          {"id": "f_tags", "node_type": "field.multi_select", "i18n_key": "ext.field_tags", "bind_path": "$.settings.tags", "options": [{"value": "a", "i18n_key": "ext.tag_a"}]},
          {"id": "f_secret", "node_type": "field.secret_slot", "i18n_key": "ext.field_secret", "x-tanpopo-secret-slot": "api_token", "write_only": true},
          {"id": "f_code", "node_type": "field.code", "i18n_key": "ext.field_code", "bind_path": "$.settings.payload", "language": "json", "max_bytes": 4096},
          {"id": "kv_main", "node_type": "key_value_list", "i18n_key": "ext.kv_main", "items": [{"column_id": "c1", "i18n_key": "ext.col_name", "bind_path": "$.rows[0].name", "value_format": "text"}]},
          {"id": "stats_main", "node_type": "stat_group", "i18n_key": "ext.stats_main", "stats": [{"stat_id": "s1", "i18n_key": "ext.stat_total", "bind_path": "$.totals.count", "value_format": "integer"}]},
          {"id": "tbl_main", "node_type": "data_table", "i18n_key": "ext.tbl_main", "rows_bind_path": "$.rows", "row_key_field": "id", "empty_i18n_key": "ext.tbl_empty", "columns": [{"column_id": "c1", "i18n_key": "ext.col_name", "bind_path": "$.name", "value_format": "text"}]},
          {"id": "chart_main", "node_type": "chart", "i18n_key": "ext.chart_main", "chart_kind": "bar", "series_bind_path": "$.series", "x_field": "label", "y_field": "value", "accessible_table_fallback": true},
          {"id": "alert_main", "node_type": "alert", "tone": "info", "i18n_key": "ext.alert_main", "visible_when": {"bind_path": "$.settings.enabled", "operator": "eq", "equals_value": true}},
          {"id": "btn_save", "node_type": "action_button", "i18n_key": "ext.btn_save", "action_id": "save_settings", "tone": "primary"},
          {"id": "btn_copy", "node_type": "action_button", "i18n_key": "ext.btn_copy", "action_id": "copy_summary", "tone": "neutral"}
        ]}
      ]
    }
  ]
}`

func TestValidateAcceptsFullDescriptor(t *testing.T) {
	descriptor, canonical, err := Validate([]byte(validDescriptor))
	if err != nil {
		t.Fatalf("valid descriptor rejected: %v", err)
	}
	if len(descriptor.Contributions) != 1 || descriptor.PackageID != "acme.ext-settings" {
		t.Fatalf("unexpected descriptor: %+v", descriptor)
	}
	if len(canonical) == 0 || !strings.Contains(string(canonical), `"schema_version":"tanpopo.ui.v1"`) {
		t.Fatalf("canonical form unexpected: %s", canonical)
	}
	names := descriptor.SecretSlotNames()
	if len(names) != 1 || names[0] != "api_token" {
		t.Fatalf("secret slots = %v, want [api_token]", names)
	}
}

func TestValidateRejectsMutations(t *testing.T) {
	mutations := map[string]string{
		"wrong schema version":   strings.Replace(validDescriptor, `"tanpopo.ui.v1"`, `"tanpopo.ui.v2"`, 1),
		"script markup":          strings.Replace(validDescriptor, `"ext.settings_title"`, `"<script>alert(1)</script>"`, 1),
		"external URL icon":      strings.Replace(validDescriptor, `"settings"`, `"https://evil.example/x.svg"`, 1),
		"proto pollution path":   strings.Replace(validDescriptor, `$.settings.name`, `$.settings.__proto__`, 1),
		"constructor path":       strings.Replace(validDescriptor, `$.settings.name`, `$.constructor.prototype`, 1),
		"recursive descent path": strings.Replace(validDescriptor, `$.settings.name`, `$..name`, 1),
		"filter path":            strings.Replace(validDescriptor, `$.settings.name`, `$.settings[?(@.x)]`, 1),
		"path too deep":          strings.Replace(validDescriptor, `$.settings.name`, `$.a.b.c.d.e.f.g.h.i`, 1),
		"unknown node type":      strings.Replace(validDescriptor, `"field.text"`, `"field.hack"`, 1),
		"secret slot readable":   strings.Replace(validDescriptor, `"write_only": true`, `"write_only": false`, 1),
		"secret slot with bind":  strings.Replace(validDescriptor, `"x-tanpopo-secret-slot": "api_token"`, `"x-tanpopo-secret-slot": "api_token", "bind_path": "$.settings.name"`, 1),
		"chart without fallback": strings.Replace(validDescriptor, `"accessible_table_fallback": true`, `"accessible_table_fallback": false`, 1),
		"unknown top property":   strings.Replace(validDescriptor, `"package_id":`, `"evil": 1, "package_id":`, 1),
		"mutating w/o confirm":   strings.Replace(validDescriptor, `, "confirm_dialog_i18n_key": "ext.confirm_save"`, ``, 1),
		"dangling data source":   strings.Replace(validDescriptor, `"data_source_id": "overview_data"`, `"data_source_id": "nope_data"`, 1),
		"dangling action ref":    strings.Replace(validDescriptor, `"action_id": "copy_summary"`, `"action_id": "ghost_action"`, 1),
		"payload ceiling below":  strings.Replace(validDescriptor, `"max_payload_bytes": 65536`, `"max_payload_bytes": 128`, 1),
		"text too long":          strings.Replace(validDescriptor, `"max_length": 128`, `"max_length": 99999`, 1),
		"code too large":         strings.Replace(validDescriptor, `"max_bytes": 4096`, `"max_bytes": 999999`, 1),
		"bad locale set":         strings.Replace(validDescriptor, `"vi"`, `"xx"`, 1),
		"duplicate slot":         strings.Replace(validDescriptor, `"slot": "settings_form"`, `"slot": "settings_form"`, 1),
	}
	// duplicate-slot mutation needs a second contribution; handled separately.
	delete(mutations, "duplicate slot")
	for name, mutated := range mutations {
		t.Run(name, func(t *testing.T) {
			if mutated == validDescriptor {
				t.Fatalf("mutation %s did not change the document", name)
			}
			_, _, err := Validate([]byte(mutated))
			if !errors.Is(err, ErrInvalidDescriptor) {
				t.Fatalf("expected ErrInvalidDescriptor, got %v", err)
			}
		})
	}
}

func TestValidateRejectsDuplicateSlotAndDeepSections(t *testing.T) {
	dup := strings.Replace(validDescriptor, `"contributions": [`, `"contributions": [{"contribution_id":"second_ct","slot":"settings_form","title_i18n_key":"ext.t2","required_permission":"extensions:ui_data:read","root_nodes":[{"id":"n1","node_type":"alert","tone":"info","i18n_key":"ext.a1"}]},`, 1)
	if _, _, err := Validate([]byte(dup)); !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("duplicate slot: expected ErrInvalidDescriptor, got %v", err)
	}

	deep := strings.Replace(validDescriptor,
		`{"id": "f_name", "node_type": "field.text"`,
		`{"id":"d2","node_type":"section","i18n_key":"ext.d2","children":[{"id":"d3","node_type":"section","i18n_key":"ext.d3","children":[{"id":"d4","node_type":"section","i18n_key":"ext.d4","children":[{"id":"d5","node_type":"section","i18n_key":"ext.d5","children":[{"id":"leaf1","node_type":"alert","tone":"info","i18n_key":"ext.a1"}]}]}]},{"id": "f_name", "node_type": "field.text"`, 1)
	if _, _, err := Validate([]byte(deep)); !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("depth-5 section: expected ErrInvalidDescriptor, got %v", err)
	}
}

func TestValidateRejectsTooManyNodes(t *testing.T) {
	var nodes strings.Builder
	for i := 0; i < MaxNodesPerContribution+1; i++ {
		if i > 0 {
			nodes.WriteString(",")
		}
		nodes.WriteString(`{"id":"node_` + strings.Repeat("x", 1) + strings.Repeat("y", 0) + `z` + itoa(i) + `","node_type":"alert","tone":"info","i18n_key":"ext.a"}`)
	}
	doc := `{"schema_version":"tanpopo.ui.v1","package_id":"acme.big","contributions":[{"contribution_id":"big_one","slot":"dashboard_widget","title_i18n_key":"ext.t","required_permission":"extensions:ui_data:read","root_nodes":[` + nodes.String() + `]}]}`
	if _, _, err := Validate([]byte(doc)); !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("257 nodes: expected ErrInvalidDescriptor, got %v", err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	digits := ""
	for i > 0 {
		digits = string(rune('0'+i%10)) + digits
		i /= 10
	}
	return digits
}
