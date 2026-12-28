import {cleanup, fireEvent, render, screen} from '@testing-library/react';
import {afterEach, describe, expect, it, vi} from 'vitest';

afterEach(() => cleanup());
import {I18nProvider} from '../../i18n/I18nProvider';
import {DeclarativeSlotHost} from './DeclarativeSlotHost';
import type {ActionDescriptor, DeclarativeActionRequest, SemanticNode, SlotContribution} from './types';

const actions: ActionDescriptor[] = [
  {
    action_id: 'save_settings',
    risk_class: 'MUTATING',
    required_permission: 'extensions:settings:write',
    requires_if_match: true,
    requires_csrf: true,
    confirm_dialog_i18n_key: 'ext.confirm_save',
  },
  {
    action_id: 'copy_summary',
    risk_class: 'READ_SAFE',
    required_permission: 'extensions:ui_data:read',
    requires_if_match: true,
    requires_csrf: true,
  },
];

const contribution: SlotContribution = {
  contribution_id: 'settings_main',
  slot: 'settings_form',
  title_i18n_key: 'ext.settings_title',
  required_permission: 'extensions:ui_data:read',
  data_source_id: 'overview_data',
  submit_action_id: 'save_settings',
  root_nodes: [
    {
      id: 'sec_main',
      node_type: 'section',
      i18n_key: 'ext.section_main',
      children: [
        {id: 'f_name', node_type: 'field.text', i18n_key: 'ext.field_name', bind_path: '$.settings.name'},
        {id: 'f_count', node_type: 'field.number', i18n_key: 'ext.field_count', bind_path: '$.settings.count', integer_only: true},
        {id: 'f_enabled', node_type: 'field.boolean', i18n_key: 'ext.field_enabled', bind_path: '$.settings.enabled', default_value: false},
        {
          id: 'f_mode',
          node_type: 'field.select',
          i18n_key: 'ext.field_mode',
          bind_path: '$.settings.mode',
          options: [
            {value: 'auto', i18n_key: 'ext.mode_auto'},
            {value: 'manual', i18n_key: 'ext.mode_manual'},
          ],
        },
        {
          id: 'f_tags',
          node_type: 'field.multi_select',
          i18n_key: 'ext.field_tags',
          bind_path: '$.settings.tags',
          options: [{value: 'a', i18n_key: 'ext.tag_a'}],
        },
        {
          id: 'f_secret',
          node_type: 'field.secret_slot',
          i18n_key: 'ext.field_secret',
          'x-tanpopo-secret-slot': 'api_token',
          write_only: true,
        },
        {id: 'f_code', node_type: 'field.code', i18n_key: 'ext.field_code', bind_path: '$.settings.payload', language: 'json'},
        {
          id: 'kv_main',
          node_type: 'key_value_list',
          i18n_key: 'ext.kv_main',
          items: [{column_id: 'c1', i18n_key: 'ext.col_name', bind_path: '$.rows[0].name', value_format: 'text'}],
        },
        {
          id: 'stats_main',
          node_type: 'stat_group',
          i18n_key: 'ext.stats_main',
          stats: [{stat_id: 's1', i18n_key: 'ext.stat_total', bind_path: '$.totals.count', value_format: 'integer'}],
        },
        {
          id: 'tbl_main',
          node_type: 'data_table',
          i18n_key: 'ext.tbl_main',
          rows_bind_path: '$.rows',
          row_key_field: 'id',
          empty_i18n_key: 'ext.tbl_empty',
          columns: [{column_id: 'c1', i18n_key: 'ext.col_name', bind_path: '$.name', value_format: 'text'}],
        },
        {
          id: 'chart_main',
          node_type: 'chart',
          i18n_key: 'ext.chart_main',
          chart_kind: 'bar',
          series_bind_path: '$.series',
          x_field: 'label',
          y_field: 'value',
          accessible_table_fallback: true,
        },
        {
          id: 'alert_main',
          node_type: 'alert',
          tone: 'info',
          i18n_key: 'ext.alert_main',
          visible_when: {bind_path: '$.settings.enabled', operator: 'eq', equals_value: true},
        },
        {id: 'btn_save', node_type: 'action_button', i18n_key: 'ext.btn_save', action_id: 'save_settings', tone: 'primary'},
        {id: 'btn_copy', node_type: 'action_button', i18n_key: 'ext.btn_copy', action_id: 'copy_summary', tone: 'neutral'},
      ],
    },
  ],
};

const data: Record<string, unknown> = {
  settings: {name: 'Acme', count: 3, enabled: true, mode: 'auto', tags: ['a'], payload: '{"k":1}'},
  rows: [{id: 'r1', name: 'Row One'}],
  totals: {count: 42},
  series: [
    {label: 'Jan', value: 10},
    {label: 'Feb', value: 20},
  ],
  api_token: 'should-never-render',
};

function renderHost(onAction: (request: DeclarativeActionRequest) => void) {
  return render(
    <I18nProvider>
      <DeclarativeSlotHost contribution={contribution} actions={actions} data={data} onAction={onAction} />
    </I18nProvider>,
  );
}

describe('DeclarativeSlotHost renders all 14 semantic node types', () => {
  it('maps every node type to its host control with bound values', () => {
    const onAction = vi.fn();
    const {container} = renderHost(onAction);
    // section heading + text/number fields
    expect(screen.getByText('ext.section_main')).toBeInTheDocument();
    expect(screen.getByLabelText(/ext\.field_name/)).toHaveValue('Acme');
    expect(screen.getByLabelText(/ext\.field_count/)).toHaveValue('3');
    // key_value_list + stat_group + data_table bindings
    expect(screen.getAllByText('Row One').length).toBeGreaterThan(0);
    expect(screen.getByText('42')).toBeInTheDocument();
    // chart with mandatory accessible table toggle (host i18n copy)
    expect(screen.getByText('Show data table')).toBeInTheDocument();
    expect(container.querySelector('svg')).not.toBeNull();
    // alert (visible_when eq true)
    expect(screen.getByText('ext.alert_main')).toBeInTheDocument();
    // secret slot: write-only, ui-data content never rendered back
    const secretInput = container.querySelector('input[type="password"]') as HTMLInputElement;
    expect(secretInput).not.toBeNull();
    expect(secretInput.value).toBe('');
    expect(secretInput.type).toBe('password');
    expect(container.textContent).not.toContain('should-never-render');
  });

  it('dispatches declared actions with confirm two-step and secret channel', () => {
    const onAction = vi.fn();
    const {container} = renderHost(onAction);
    const secretInput = container.querySelector('input[type="password"]') as HTMLInputElement;
    expect(secretInput).not.toBeNull();
    fireEvent.change(secretInput, {target: {value: 'tok-123'}});
    // First click arms confirmation; no dispatch yet.
    fireEvent.click(screen.getByText('ext.btn_save'));
    expect(onAction).not.toHaveBeenCalled();
    expect(screen.getByText('ext.confirm_save')).toBeInTheDocument();
    // Second click (on the confirm label) dispatches with the secret channel.
    fireEvent.click(screen.getByText('ext.confirm_save'));
    expect(onAction).toHaveBeenCalledTimes(1);
    const request = onAction.mock.calls[0][0] as DeclarativeActionRequest;
    expect(request.actionId).toBe('save_settings');
    expect(request.contributionId).toBe('settings_main');
    expect(request.secrets).toEqual({api_token: 'tok-123'});
    expect(JSON.stringify(request.values)).not.toContain('tok-123');
    // Unconfirmed action dispatches immediately.
    fireEvent.click(screen.getByText('ext.btn_copy'));
    expect(onAction).toHaveBeenCalledTimes(2);
    expect((onAction.mock.calls[1][0] as DeclarativeActionRequest).actionId).toBe('copy_summary');
  });
});

describe('ExtensionErrorBoundary fault isolation (AC-104-03)', () => {
  it('degrades a broken slot to a Banner while siblings keep rendering', () => {
    const broken: SlotContribution = {
      ...contribution,
      contribution_id: 'broken_slot',
      root_nodes: [
        {id: 'bad1', node_type: 'field.hack', i18n_key: 'ext.bad'} as unknown as SemanticNode,
      ],
    };
    const onError = vi.fn();
    render(
      <I18nProvider>
        <DeclarativeSlotHost contribution={broken} actions={actions} data={data} onAction={vi.fn()} />
        <DeclarativeSlotHost contribution={contribution} actions={actions} data={data} onAction={vi.fn()} />
      </I18nProvider>,
    );
    expect(screen.getByText('Extension panel unavailable')).toBeInTheDocument();
    expect(screen.getByText('ext.section_main')).toBeInTheDocument();
    void onError;
  });
});
