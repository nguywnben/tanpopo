// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package ui implements the host-rendered declarative extension UI engine
// (tanpopo.ui.v1, ADR-CAND-15, DEC-CAND-17=A, FEAT-104, TP-IMP-0087).
//
// Extensions contribute Console UI exclusively as static JSON descriptors
// validated against the frozen tanpopo-ui-v1 schema, persisted in
// extension_ui_descriptors, and rendered by host TDS code. Extension JSON
// is data, never code: this package is the authoritative server-side fence
// (7 slots, 14 semantic node types, structural bounds, zero-code/prototype
// pollution prohibitions) that the Console renderer re-checks defensively.
package ui

import "errors"

// SchemaVersion is the only accepted descriptor schema version.
const SchemaVersion = "tanpopo.ui.v1"

// CanonicalErrorInvalidDeclarativeUI is the canonical error code emitted
// (HTTP 422) for every descriptor/schema/action validation failure owned
// by this unit.
const CanonicalErrorInvalidDeclarativeUI = "invalid_declarative_ui_schema"

// ErrInvalidDescriptor marks every validation failure of a tanpopo.ui.v1
// descriptor. Handlers map it to 422 invalid_declarative_ui_schema.
var ErrInvalidDescriptor = errors.New(CanonicalErrorInvalidDeclarativeUI)

// Structural bounds from the frozen schema and DOC-13 §6.
const (
	MaxContributions          = 32
	MaxDataSources            = 32
	MaxActions                = 32
	MaxNodesPerContribution   = 256
	MaxSectionDepth           = 4
	MaxRestrictedPathDepth    = 8
	MaxRestrictedPathIndex    = 999
	MaxTextLength             = 16384
	MaxCodeBytes              = 65536
	MinDataSourcePayloadBytes = 256
	MaxDataSourcePayloadBytes = 1048576
	// MaxDescriptorBytes caps one raw descriptor document at the largest
	// declared data-source payload bound (1 MiB).
	MaxDescriptorBytes = 1048576
)

// SlotKind is one of the canonical 7 extension UI mount slots.
type SlotKind string

const (
	SlotSettingsForm     SlotKind = "settings_form"
	SlotStandalonePage   SlotKind = "standalone_page"
	SlotEntityDetailTab  SlotKind = "entity_detail_tab"
	SlotDashboardWidget  SlotKind = "dashboard_widget"
	SlotReportTable      SlotKind = "report_table"
	SlotChartPanel       SlotKind = "chart_panel"
	SlotContextualAction SlotKind = "contextual_action"
)

// AllSlotKinds lists the canonical 7 slots in schema order.
func AllSlotKinds() []SlotKind {
	return []SlotKind{
		SlotSettingsForm, SlotStandalonePage, SlotEntityDetailTab,
		SlotDashboardWidget, SlotReportTable, SlotChartPanel,
		SlotContextualAction,
	}
}

// NodeType is one of the canonical 14 semantic node types.
type NodeType string

const (
	NodeSection          NodeType = "section"
	NodeFieldText        NodeType = "field.text"
	NodeFieldNumber      NodeType = "field.number"
	NodeFieldBoolean     NodeType = "field.boolean"
	NodeFieldSelect      NodeType = "field.select"
	NodeFieldMultiSelect NodeType = "field.multi_select"
	NodeFieldSecretSlot  NodeType = "field.secret_slot"
	NodeFieldCode        NodeType = "field.code"
	NodeKeyValueList     NodeType = "key_value_list"
	NodeStatGroup        NodeType = "stat_group"
	NodeDataTable        NodeType = "data_table"
	NodeChart            NodeType = "chart"
	NodeAlert            NodeType = "alert"
	NodeActionButton     NodeType = "action_button"
)

// AllNodeTypes lists the canonical 14 node types in schema order.
func AllNodeTypes() []NodeType {
	return []NodeType{
		NodeSection, NodeFieldText, NodeFieldNumber, NodeFieldBoolean,
		NodeFieldSelect, NodeFieldMultiSelect, NodeFieldSecretSlot,
		NodeFieldCode, NodeKeyValueList, NodeStatGroup, NodeDataTable,
		NodeChart, NodeAlert, NodeActionButton,
	}
}

// CanonicalLocales is the exact shipped 15-locale set.
var CanonicalLocales = []string{
	"en", "zh-Hans", "zh-Hant", "de", "es", "fr", "id", "it",
	"ja", "ko", "pt", "ru", "th", "tr", "vi",
}

// Descriptor is a validated tanpopo.ui.v1 document.
type Descriptor struct {
	SchemaVersion    string             `json:"schema_version"`
	PackageID        string             `json:"package_id"`
	SupportedLocales []string           `json:"supported_locales,omitempty"`
	DataSources      []DataSource       `json:"data_sources,omitempty"`
	Actions          []ActionDescriptor `json:"actions,omitempty"`
	Contributions    []SlotContribution `json:"contributions"`
}

// DataSource is a server-resolved ui-data declaration. Hosts fetch data
// only through the ui-data endpoint for a declared source; the optional
// endpoint_path is constrained by validation to the extension's own
// ui-data namespace.
type DataSource struct {
	SourceID           string `json:"source_id"`
	EndpointPath       string `json:"endpoint_path,omitempty"`
	RequiredPermission string `json:"required_permission"`
	MaxPayloadBytes    int    `json:"max_payload_bytes"`
	CacheTTLSeconds    int    `json:"cache_ttl_seconds,omitempty"`
}

// ActionDescriptor is a host-mediated action declaration. Dispatch is
// allowlist-only through POST /extensions/{id}/ui-actions/{actionId} with
// CSRF + If-Match + RBAC/ABAC + Four-Eyes for HIGH_RISK_FOUR_EYES.
type ActionDescriptor struct {
	ActionID             string `json:"action_id"`
	EndpointPath         string `json:"endpoint_path,omitempty"`
	RiskClass            string `json:"risk_class"`
	RequiredPermission   string `json:"required_permission"`
	RequiresIfMatch      bool   `json:"requires_if_match"`
	RequiresCSRF         bool   `json:"requires_csrf"`
	ConfirmDialogI18nKey string `json:"confirm_dialog_i18n_key,omitempty"`
}

// Risk classes for ActionDescriptor.
const (
	RiskReadSafe         = "READ_SAFE"
	RiskMutating         = "MUTATING"
	RiskHighRiskFourEyes = "HIGH_RISK_FOUR_EYES"
)

// SlotContribution mounts semantic nodes into one UI slot.
type SlotContribution struct {
	ContributionID     string         `json:"contribution_id"`
	Slot               SlotKind       `json:"slot"`
	TitleI18nKey       string         `json:"title_i18n_key"`
	SubtitleI18nKey    string         `json:"subtitle_i18n_key,omitempty"`
	Icon               string         `json:"icon,omitempty"`
	TargetEntity       string         `json:"target_entity,omitempty"`
	DataSourceID       string         `json:"data_source_id,omitempty"`
	SubmitActionID     string         `json:"submit_action_id,omitempty"`
	RequiredPermission string         `json:"required_permission"`
	RootNodes          []SemanticNode `json:"root_nodes"`
}

// VisibilityCondition gates a node on a primitive equality comparison
// against bound data (operator eq|neq only; Turing-incomplete).
type VisibilityCondition struct {
	BindPath    string `json:"bind_path"`
	Operator    string `json:"operator"`
	EqualsValue any    `json:"equals_value"`
}

// SelectOption is one field.select / field.multi_select choice.
type SelectOption struct {
	Value   string `json:"value"`
	I18nKey string `json:"i18n_key"`
}

// TableColumn binds one key_value_list item or data_table column.
type TableColumn struct {
	ColumnID       string `json:"column_id"`
	I18nKey        string `json:"i18n_key"`
	BindPath       string `json:"bind_path"`
	ValueFormat    string `json:"value_format"`
	EnumI18nPrefix string `json:"enum_i18n_prefix,omitempty"`
}

// StatItem binds one stat_group metric.
type StatItem struct {
	StatID      string `json:"stat_id"`
	I18nKey     string `json:"i18n_key"`
	BindPath    string `json:"bind_path"`
	ValueFormat string `json:"value_format"`
}

// SemanticNode is the typed union of the 14 node types. Only fields valid
// for the node's NodeType are populated; Validate enforces the exact
// per-type key sets from the frozen schema.
type SemanticNode struct {
	ID       string   `json:"id"`
	NodeType NodeType `json:"node_type"`
	I18nKey  string   `json:"i18n_key"`

	DescriptionI18nKey string `json:"description_i18n_key,omitempty"`
	HelpI18nKey        string `json:"help_i18n_key,omitempty"`
	PlaceholderI18nKey string `json:"placeholder_i18n_key,omitempty"`

	BindPath string `json:"bind_path,omitempty"`

	Required     bool           `json:"required,omitempty"`
	Multiline    bool           `json:"multiline,omitempty"`
	MinLength    *int           `json:"min_length,omitempty"`
	MaxLength    *int           `json:"max_length,omitempty"`
	IntegerOnly  bool           `json:"integer_only,omitempty"`
	Minimum      *float64       `json:"minimum,omitempty"`
	Maximum      *float64       `json:"maximum,omitempty"`
	DefaultValue *bool          `json:"default_value,omitempty"`
	MinSelected  *int           `json:"min_selected,omitempty"`
	MaxSelected  *int           `json:"max_selected,omitempty"`
	Options      []SelectOption `json:"options,omitempty"`

	// field.secret_slot write-only Vault binding (never read back).
	SecretSlot string `json:"x-tanpopo-secret-slot,omitempty"`
	WriteOnly  bool   `json:"write_only,omitempty"`

	// field.code
	Language string `json:"language,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
	MaxBytes *int   `json:"max_bytes,omitempty"`

	// key_value_list / stat_group / data_table
	Items        []TableColumn `json:"items,omitempty"`
	Stats        []StatItem    `json:"stats,omitempty"`
	RowsBindPath string        `json:"rows_bind_path,omitempty"`
	RowKeyField  string        `json:"row_key_field,omitempty"`
	EmptyI18nKey string        `json:"empty_i18n_key,omitempty"`
	Columns      []TableColumn `json:"columns,omitempty"`

	// chart
	ChartKind               string `json:"chart_kind,omitempty"`
	SeriesBindPath          string `json:"series_bind_path,omitempty"`
	XField                  string `json:"x_field,omitempty"`
	YField                  string `json:"y_field,omitempty"`
	YValueFormat            string `json:"y_value_format,omitempty"`
	AccessibleTableFallback bool   `json:"accessible_table_fallback,omitempty"`

	// alert / action_button
	Tone        string `json:"tone,omitempty"`
	BodyI18nKey string `json:"body_i18n_key,omitempty"`
	ActionID    string `json:"action_id,omitempty"`

	RequiredPermission string               `json:"required_permission,omitempty"`
	VisibleWhen        *VisibilityCondition `json:"visible_when,omitempty"`
	Children           []SemanticNode       `json:"children,omitempty"`
}

// DataSourceByID returns the declared data source or nil.
func (d *Descriptor) DataSourceByID(sourceID string) *DataSource {
	for i := range d.DataSources {
		if d.DataSources[i].SourceID == sourceID {
			return &d.DataSources[i]
		}
	}
	return nil
}

// ActionByID returns the declared action or nil.
func (d *Descriptor) ActionByID(actionID string) *ActionDescriptor {
	for i := range d.Actions {
		if d.Actions[i].ActionID == actionID {
			return &d.Actions[i]
		}
	}
	return nil
}

// SecretSlotNames returns every declared write-only secret slot name in
// the descriptor (key-by-key locale resolution is a renderer concern;
// secret values themselves never appear in a descriptor).
func (d *Descriptor) SecretSlotNames() []string {
	var names []string
	var walk func(nodes []SemanticNode)
	walk = func(nodes []SemanticNode) {
		for _, n := range nodes {
			if n.NodeType == NodeFieldSecretSlot && n.SecretSlot != "" {
				names = append(names, n.SecretSlot)
			}
			walk(n.Children)
		}
	}
	for _, c := range d.Contributions {
		walk(c.RootNodes)
	}
	return names
}
