// Host-rendered declarative extension UI types (tanpopo.ui.v1,
// ADR-CAND-15, FEAT-104, TP-IMP-0087). These mirror the frozen schema at
// docs/teep/04-specifications/contracts/schemas/tanpopo-ui-v1.schema.json;
// the Go engine (internal/extension/ui) is authoritative and this layer
// re-checks defensively before rendering. Extension JSON is data, never
// code: no eval, no raw HTML, no iframes, no third-party bundles.

export const SLOT_KINDS = [
  'settings_form',
  'standalone_page',
  'entity_detail_tab',
  'dashboard_widget',
  'report_table',
  'chart_panel',
  'contextual_action',
] as const;
export type SlotKind = (typeof SLOT_KINDS)[number];

export const NODE_TYPES = [
  'section',
  'field.text',
  'field.number',
  'field.boolean',
  'field.select',
  'field.multi_select',
  'field.secret_slot',
  'field.code',
  'key_value_list',
  'stat_group',
  'data_table',
  'chart',
  'alert',
  'action_button',
] as const;
export type SemanticNodeType = (typeof NODE_TYPES)[number];

export interface VisibilityCondition {
  bind_path: string;
  operator: 'eq' | 'neq';
  equals_value: string | number | boolean;
}

export interface SelectOption {
  value: string;
  i18n_key: string;
}

export interface TableColumn {
  column_id: string;
  i18n_key: string;
  bind_path: string;
  value_format:
    | 'text'
    | 'monospace_id'
    | 'integer'
    | 'duration_ms'
    | 'timestamp_utc'
    | 'micro_usd'
    | 'pico_usd_str'
    | 'enum_i18n'
    | 'status_tone';
  enum_i18n_prefix?: string;
}

export interface StatItem {
  stat_id: string;
  i18n_key: string;
  bind_path: string;
  value_format: 'integer' | 'duration_ms' | 'micro_usd' | 'pico_usd_str' | 'percentage_bps';
}

export interface SemanticNode {
  id: string;
  node_type: SemanticNodeType;
  i18n_key: string;
  description_i18n_key?: string;
  help_i18n_key?: string;
  placeholder_i18n_key?: string;
  bind_path?: string;
  required?: boolean;
  multiline?: boolean;
  min_length?: number;
  max_length?: number;
  integer_only?: boolean;
  minimum?: number;
  maximum?: number;
  default_value?: boolean;
  min_selected?: number;
  max_selected?: number;
  options?: SelectOption[];
  /** field.secret_slot only: write-only Vault slot name. */
  'x-tanpopo-secret-slot'?: string;
  write_only?: boolean;
  language?: 'json' | 'yaml' | 'cel' | 'text';
  read_only?: boolean;
  max_bytes?: number;
  items?: TableColumn[];
  stats?: StatItem[];
  rows_bind_path?: string;
  row_key_field?: string;
  empty_i18n_key?: string;
  columns?: TableColumn[];
  chart_kind?: 'line' | 'bar' | 'stacked_bar' | 'area';
  series_bind_path?: string;
  x_field?: string;
  y_field?: string;
  y_value_format?: 'integer' | 'duration_ms' | 'micro_usd' | 'pico_usd_str';
  accessible_table_fallback?: boolean;
  tone?: string;
  body_i18n_key?: string;
  action_id?: string;
  required_permission?: string;
  visible_when?: VisibilityCondition;
  children?: SemanticNode[];
}

export interface SlotContribution {
  contribution_id: string;
  slot: SlotKind;
  title_i18n_key: string;
  subtitle_i18n_key?: string;
  icon?: string;
  target_entity?: string;
  data_source_id?: string;
  submit_action_id?: string;
  required_permission: string;
  root_nodes: SemanticNode[];
}

export interface DataSourceDescriptor {
  source_id: string;
  endpoint_path?: string;
  required_permission: string;
  max_payload_bytes: number;
  cache_ttl_seconds?: number;
}

export interface ActionDescriptor {
  action_id: string;
  endpoint_path?: string;
  risk_class: 'READ_SAFE' | 'MUTATING' | 'HIGH_RISK_FOUR_EYES';
  required_permission: string;
  requires_if_match: boolean;
  requires_csrf: boolean;
  confirm_dialog_i18n_key?: string;
}

export interface DeclarativeDescriptor {
  schema_version: 'tanpopo.ui.v1';
  package_id: string;
  supported_locales?: string[];
  data_sources?: DataSourceDescriptor[];
  actions?: ActionDescriptor[];
  contributions: SlotContribution[];
}

/** One dispatched declarative action, secret values on their own channel. */
export interface DeclarativeActionRequest {
  actionId: string;
  contributionId: string;
  values: Record<string, unknown>;
  secrets: Record<string, string>;
}
