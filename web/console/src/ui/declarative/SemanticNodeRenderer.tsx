import {useId, useState, type ReactNode} from 'react';
import {useI18n} from '../../i18n/I18nProvider';
import {PermissionBoundary} from '../patterns/index';
import {OperationalChart, PicoAmountDisplay, StackedResponsiveTable, formatPicoAmount} from '../patterns/index';
import {
  Banner,
  Button,
  CheckboxField,
  CodeBlock,
  KeyValueList,
  MetricStrip,
  SelectField,
  StatusPill,
  TextAreaField,
  TextField,
  formatMicroUSD,
  stateTone,
} from '../primitives/index';
import {MultiSelectField} from '../primitives/MultiSelectField';
import {bindPath, evaluateVisibility} from './jsonPathBinding';
import type {SemanticNode, TableColumn} from './types';

export interface SemanticNodeRendererProps {
  node: SemanticNode;
  /** Current form values (bound data view; secret slots never read from here). */
  data: unknown;
  secrets: Record<string, string>;
  onValueChange: (node: SemanticNode, value: unknown) => void;
  onSecretChange: (slotName: string, value: string) => void;
  onAction: (actionId: string) => void;
  hasPermission?: (permission: string) => boolean;
  /** Translated confirmation label for actions declaring one, if any. */
  confirmLabelFor?: (actionId: string) => string | undefined;
  sectionDepth?: number;
}

type Translate = (key: string, vars?: Record<string, string | number>) => string;

function formatScalar(value: unknown, format: string | undefined, t: Translate): ReactNode {
  if (value === undefined || value === null) return '';
  switch (format) {
    case 'pico_usd_str':
      return typeof value === 'string' && /^-?\d+$/.test(value) ? (
        <PicoAmountDisplay value={value} />
      ) : (
        String(value)
      );
    case 'micro_usd':
      return typeof value === 'number' ? formatMicroUSD(value) : String(value);
    case 'duration_ms':
      return t('extensions.declarative.durationMs', {value: String(value)});
    case 'percentage_bps': {
      const n = typeof value === 'number' ? value : Number(value);
      return Number.isFinite(n) ? `${(n / 100).toFixed(2)}%` : String(value);
    }
    case 'status_tone':
      return <StatusPill tone={stateTone(String(value))} label={String(value)} />;
    default:
      return typeof value === 'object' ? '' : String(value);
  }
}

function formatStatString(value: unknown, format: string | undefined, t: Translate): string {
  const rendered = formatScalar(value, format, t);
  if (typeof rendered === 'string') return rendered;
  if (format === 'pico_usd_str' && typeof value === 'string' && /^-?\d+$/.test(value)) {
    return formatPicoAmount(value);
  }
  return value === undefined || value === null ? '' : String(value);
}

function formatEnumCell(value: unknown, column: TableColumn, t: Translate): ReactNode {
  const raw = String(value ?? '');
  const key = column.enum_i18n_prefix ? `${column.enum_i18n_prefix}.${raw.toLowerCase()}` : '';
  const translated = key ? t(key) : raw;
  const label = !translated || translated === key ? raw : translated;
  return <StatusPill tone={stateTone(raw)} label={label} />;
}

function boundString(data: unknown, path: string | undefined): string {
  const value = path ? bindPath(data, path) : undefined;
  return typeof value === 'string' ? value : value === undefined || value === null ? '' : String(value);
}

/**
 * Renders one semantic node to its TDS Layer 3/4 mapping (DOC-13 §6.1).
 * Unknown node types throw so the ExtensionErrorBoundary degrades the
 * slot instead of rendering untrusted shape guesses.
 */
export function SemanticNodeRenderer(props: SemanticNodeRendererProps): ReactNode {
  const {node, data, sectionDepth = 0} = props;
  const {t} = useI18n();
  if (node.visible_when && !evaluateVisibility(node.visible_when, data)) {
    return null;
  }
  switch (node.node_type) {
    case 'section':
      return <SectionNode {...props} depth={sectionDepth} />;
    case 'field.text':
      return node.multiline ? (
        <TextAreaField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          hint={node.help_i18n_key ? t(node.help_i18n_key) : undefined}
          placeholder={node.placeholder_i18n_key ? t(node.placeholder_i18n_key) : undefined}
          required={node.required}
          value={boundString(data, node.bind_path)}
          maxLength={node.max_length}
          onChange={event => props.onValueChange(node, event.currentTarget.value)}
        />
      ) : (
        <TextField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          hint={node.help_i18n_key ? t(node.help_i18n_key) : undefined}
          placeholder={node.placeholder_i18n_key ? t(node.placeholder_i18n_key) : undefined}
          required={node.required}
          value={boundString(data, node.bind_path)}
          maxLength={node.max_length}
          onChange={event => props.onValueChange(node, event.currentTarget.value)}
        />
      );
    case 'field.number': {
      const bound = node.bind_path ? bindPath(data, node.bind_path) : undefined;
      return (
        <TextField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          hint={node.help_i18n_key ? t(node.help_i18n_key) : undefined}
          required={node.required}
          inputMode={node.integer_only ? 'numeric' : 'decimal'}
          value={bound === undefined || bound === null ? '' : String(bound)}
          onChange={event => {
            const text = event.currentTarget.value;
            if (text.trim() === '') {
              props.onValueChange(node, undefined);
              return;
            }
            const parsed = Number(text);
            if (Number.isFinite(parsed)) {
              props.onValueChange(node, node.integer_only ? Math.trunc(parsed) : parsed);
            }
          }}
        />
      );
    }
    case 'field.boolean': {
      const bound = node.bind_path ? bindPath(data, node.bind_path) : undefined;
      const checked = bound === undefined ? (node.default_value ?? false) : bound === true;
      return (
        <CheckboxField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          description={node.help_i18n_key ? t(node.help_i18n_key) : undefined}
          checked={checked}
          onChange={next => props.onValueChange(node, next)}
        />
      );
    }
    case 'field.select': {
      const bound = node.bind_path ? bindPath(data, node.bind_path) : undefined;
      return (
        <SelectField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          required={node.required}
          value={typeof bound === 'string' ? bound : ''}
          options={(node.options ?? []).map(option => ({value: option.value, label: t(option.i18n_key)}))}
          onChange={next => props.onValueChange(node, next)}
        />
      );
    }
    case 'field.multi_select': {
      const bound = node.bind_path ? bindPath(data, node.bind_path) : undefined;
      const values = Array.isArray(bound) ? bound.filter((v): v is string => typeof v === 'string') : [];
      return (
        <MultiSelectField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          value={values}
          options={(node.options ?? []).map(option => ({value: option.value, label: t(option.i18n_key)}))}
          onChange={next => props.onValueChange(node, next)}
        />
      );
    }
    case 'field.secret_slot': {
      const slotName = node['x-tanpopo-secret-slot'] ?? '';
      return (
        <TextField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          hint={t('extensions.declarative.secretHint')}
          type="password"
          autoComplete="off"
          required={node.required}
          value={slotName ? (props.secrets[slotName] ?? '') : ''}
          onChange={event => props.onSecretChange(slotName, event.currentTarget.value)}
        />
      );
    }
    case 'field.code': {
      const code = boundString(data, node.bind_path);
      if (node.read_only) {
        return (
          <CodeBlock
            title={t(node.i18n_key)}
            code={code}
            language={node.language === 'cel' ? 'text' : (node.language ?? 'text')}
          />
        );
      }
      return (
        <TextAreaField
          id={`declarative-${node.id}`}
          label={t(node.i18n_key)}
          value={code}
          maxLength={node.max_bytes}
          onChange={event => props.onValueChange(node, event.currentTarget.value)}
        />
      );
    }
    case 'key_value_list':
      return (
        <KeyValueList
          items={(node.items ?? []).map(column => ({
            label: t(column.i18n_key),
            value:
              column.value_format === 'enum_i18n'
                ? formatEnumCell(column.bind_path ? bindPath(data, column.bind_path) : undefined, column, t)
                : formatScalar(column.bind_path ? bindPath(data, column.bind_path) : undefined, column.value_format, t),
          }))}
        />
      );
    case 'stat_group':
      return (
        <MetricStrip
          items={(node.stats ?? []).map(stat => ({
            label: t(stat.i18n_key),
            value: formatStatString(bindPath(data, stat.bind_path), stat.value_format, t),
          }))}
        />
      );
    case 'data_table':
      return <DataTableNode {...props} />;
    case 'chart':
      return <ChartNode {...props} />;
    case 'alert': {
      const tone =
        node.tone === 'success' ? 'ok' : node.tone === 'warning' ? 'warn' : node.tone === 'danger' ? 'danger' : 'info';
      return (
        <Banner tone={tone} title={t(node.i18n_key)}>
          {node.body_i18n_key ? t(node.body_i18n_key) : undefined}
        </Banner>
      );
    }
    case 'action_button':
      return <ActionButtonNode {...props} />;
    default:
      throw new Error('invalid_declarative_ui_schema: unknown semantic node type');
  }
}

function SectionNode(props: SemanticNodeRendererProps & {depth: number}) {
  const {t} = useI18n();
  const headingId = useId();
  const level = Math.min(6, 3 + props.depth);
  const HeadingTag = (`h${level}`) as 'h3' | 'h4' | 'h5' | 'h6';
  const {node} = props;
  return (
    <section className="tp-declarative-section" aria-labelledby={headingId}>
      <HeadingTag id={headingId} className="tp-declarative-section-title">
        {t(node.i18n_key)}
      </HeadingTag>
      {node.description_i18n_key ? <p className="tp-declarative-section-description">{t(node.description_i18n_key)}</p> : null}
      <div className="tp-declarative-section-children">
        {(node.children ?? []).map(child => (
          <SemanticNodeRenderer key={child.id} {...props} node={child} sectionDepth={props.depth} />
        ))}
      </div>
    </section>
  );
}

function DataTableNode(props: SemanticNodeRendererProps) {
  const {t} = useI18n();
  const {node, data} = props;
  const bound = node.rows_bind_path ? bindPath(data, node.rows_bind_path) : undefined;
  const rows: Record<string, unknown>[] = Array.isArray(bound)
    ? bound.filter((row): row is Record<string, unknown> => row !== null && typeof row === 'object')
    : [];
  return (
    <StackedResponsiveTable<Record<string, unknown>>
      ariaLabel={t(node.i18n_key)}
      rows={rows}
      rowKey={row => String(row[node.row_key_field ?? ''] ?? '')}
      emptyTitle={node.empty_i18n_key ? t(node.empty_i18n_key) : undefined}
      columns={(node.columns ?? []).map(column => ({
        id: column.column_id,
        header: t(column.i18n_key),
        render: (row: Record<string, unknown>) => {
          const value = bindPath(row, column.bind_path);
          return column.value_format === 'enum_i18n'
            ? formatEnumCell(value, column, t)
            : formatScalar(value, column.value_format, t);
        },
      }))}
    />
  );
}

function ChartNode(props: SemanticNodeRendererProps) {
  const {t} = useI18n();
  const {node, data} = props;
  const bound = node.series_bind_path ? bindPath(data, node.series_bind_path) : undefined;
  const rows: Record<string, unknown>[] = Array.isArray(bound)
    ? bound.filter((row): row is Record<string, unknown> => row !== null && typeof row === 'object')
    : [];
  const labels = rows.map(row => String(row[node.x_field ?? ''] ?? ''));
  const values = rows.map(row => {
    const raw = row[node.y_field ?? ''];
    return typeof raw === 'number' ? raw : Number(raw);
  });
  // OperationalChart always mounts its accessible data-table toggle
  // (accessible_table_fallback is schema-const true, re-checked in validate.ts).
  return (
    <OperationalChart
      title={t(node.i18n_key)}
      series={[{label: t(node.i18n_key), values}]}
      categoryLabels={labels}
      tableToggleLabel={t('extensions.declarative.chartTableToggle')}
    />
  );
}

function ActionButtonNode(props: SemanticNodeRendererProps) {
  const {t} = useI18n();
  const {node} = props;
  const [armed, setArmed] = useState(false);
  const actionId = node.action_id ?? '';
  const confirmLabel = props.confirmLabelFor?.(actionId);
  const variant = node.tone === 'danger' ? 'danger' : node.tone === 'primary' ? 'primary' : 'secondary';
  const button = (
    <span className="tp-declarative-action-row">
      <Button
        variant={variant}
        onClick={() => {
          if (confirmLabel && !armed) {
            setArmed(true);
            return;
          }
          setArmed(false);
          props.onAction(actionId);
        }}
      >
        {armed && confirmLabel ? confirmLabel : t(node.i18n_key)}
      </Button>
      {armed ? (
        <Button
          variant="secondary"
          onClick={() => setArmed(false)}
        >
          {t('common.cancel')}
        </Button>
      ) : null}
    </span>
  );
  if (node.required_permission) {
    return (
      <PermissionBoundary hasPermission={props.hasPermission?.(node.required_permission) ?? true}>{button}</PermissionBoundary>
    );
  }
  return button;
}
