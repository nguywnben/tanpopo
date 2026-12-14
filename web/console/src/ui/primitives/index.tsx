import {
  useState,
  type ButtonHTMLAttributes,
  type ChangeEvent,
  type InputHTMLAttributes,
  type ReactNode,
  type TextareaHTMLAttributes,
} from 'react';
import {Eye, EyeOff} from 'lucide-react';
import {Badge as AstryxBadge} from '../adapters/astryx/primitives-astryx';
import {CheckboxInput as AstryxCheckboxInput} from '../adapters/astryx/primitives-astryx';
import {CodeBlock as AstryxCodeBlock} from '../adapters/astryx/primitives-astryx';
import type {DropdownMenuOption} from '../adapters/astryx/primitives-astryx';
import {EmptyState as AstryxEmptyState} from '../adapters/astryx/primitives-astryx';
import {IconButton as AstryxIconButton} from '../adapters/astryx/primitives-astryx';
import {InputGroup as AstryxInputGroup} from '../adapters/astryx/primitives-astryx';
import {MetadataList, MetadataListItem} from '../adapters/astryx/primitives-astryx';
import {MoreMenu as AstryxMoreMenu} from '../adapters/astryx/primitives-astryx';
import {Tab, TabList} from '../adapters/astryx/primitives-astryx';
import {TextArea as AstryxTextArea} from '../adapters/astryx/primitives-astryx';
import {TextInput as AstryxTextInput, type TextInputType} from '../adapters/astryx/primitives-astryx';
import {formatLocalizedMicroUSD} from '../../i18n/catalog';
import {getActiveLocale, translateRuntime, useI18n} from '../../i18n/I18nProvider';
export {SelectField, type SelectFieldOption, type SelectOption} from './SelectField';
export {Banner, Button} from './actions';

export type StatusTone = 'ok' | 'warn' | 'danger' | 'info' | 'neutral';

export function TanpopoMark({size = 22}: {size?: number}) {
  return (
    <svg width={size} height={size} viewBox="0 0 512 512" fill="none" aria-hidden="true">
      <rect x="12" y="12" width="488" height="488" rx="108" fill="#141417" stroke="#2c2c32" strokeWidth="24" />
      <circle cx="242" cy="268" r="44" fill="#ffffff" />
      <g stroke="#ffffff" strokeWidth="26" strokeLinecap="round">
        <line x1="242" y1="196" x2="242" y2="136" />
        <line x1="179.6" y1="232" x2="127.7" y2="202" />
        <line x1="179.6" y1="304" x2="127.7" y2="334" />
        <line x1="242" y1="340" x2="242" y2="400" />
        <line x1="304.4" y1="304" x2="356.3" y2="334" />
      </g>
      <g fill="#a1a1aa">
        <circle cx="242" cy="96" r="18" />
        <circle cx="93" cy="182" r="18" />
        <circle cx="93" cy="354" r="18" />
        <circle cx="242" cy="440" r="18" />
        <circle cx="391" cy="354" r="18" />
      </g>
      <line x1="334" y1="215" x2="376" y2="190.8" stroke="#a1a1aa" strokeWidth="22" strokeLinecap="round" />
      <circle cx="412" cy="170" r="24" fill="#ffffff" />
    </svg>
  );
}

export function IconButton({
  label: labelProp,
  ariaLabel,
  variant = 'ghost',
  size = 'sm',
  className = '',
  children,
  type = 'button',
  disabled,
  onClick,
  style,
  'aria-expanded': ariaExpanded,
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  label: string;
  /** Canonical DOC-13 alias for `label` (accessible name, required). */
  ariaLabel?: string;
  variant?: 'ghost' | 'secondary';
  size?: 'sm' | 'md' | 'lg';
}) {
  const label = ariaLabel ?? labelProp;
  return (
    <AstryxIconButton
      type={type}
      label={label}
      tooltip={label}
      icon={children}
      variant={variant}
      size={size}
      isDisabled={Boolean(disabled)}
      onClick={onClick}
      className={className || undefined}
      style={style}
      aria-expanded={ariaExpanded}
    />
  );
}

export function RowActionsMenu({
  label,
  items,
  disabled = false,
}: {
  label: string;
  items: DropdownMenuOption[];
  disabled?: boolean;
}) {
  if (items.length === 0) return null;
  return (
    <AstryxMoreMenu
      label={label}
      items={items}
      variant="ghost"
      size="sm"
      alignment="end"
      isDisabled={disabled}
    />
  );
}

const allowedTextTypes = new Set<TextInputType>(['text', 'password', 'email', 'search', 'tel', 'url']);

export function TextField({
  label,
  hint,
  error,
  id,
  className = '',
  type = 'text',
  value,
  onChange,
  placeholder,
  required,
  disabled,
  readOnly,
  autoFocus,
  autoComplete,
  name,
  min,
  max,
  step,
  inputMode,
  fieldSize = 'md',
}: InputHTMLAttributes<HTMLInputElement> & {
  label: string;
  hint?: string;
  error?: string;
  fieldSize?: 'sm' | 'md';
}) {
  const {t} = useI18n();
  const [revealed, setRevealed] = useState(false);
  const isPassword = type === 'password';
  const isNumber = type === 'number';
  const mappedType: TextInputType = isPassword
    ? (revealed ? 'text' : 'password')
    : allowedTextTypes.has(type as TextInputType)
      ? (type as TextInputType)
      : 'text';
  const resolvedInputMode = inputMode ?? (isNumber ? 'decimal' : undefined);
  const stringValue = value === undefined || value === null ? '' : String(value);

  const handleInputChange = (_: string, event: ChangeEvent<HTMLInputElement>) => {
    if (!onChange) return;
    if (isNumber && min !== undefined && event.target.value !== '') {
      const parsed = Number(event.target.value);
      if (!Number.isNaN(parsed) && typeof min === 'number' && parsed < min) {
        onChange(event);
        return;
      }
    }
    onChange(event);
  };

  if (isPassword) {
    const toggleLabel = revealed ? t('common.hideSecret') : t('common.showSecret');
    return (
      <AstryxInputGroup
        label={label}
        description={hint}
        status={error ? {type: 'error', message: error} : undefined}
        isRequired={Boolean(required)}
        isDisabled={Boolean(disabled)}
        size={fieldSize}
        className={`tp-secret-group ${className}`.trim()}
      >
        <AstryxTextInput
          id={id}
          label={label}
          isLabelHidden
          type={mappedType}
          inputMode={resolvedInputMode}
          value={stringValue}
          onChange={handleInputChange}
          placeholder={placeholder}
          isRequired={Boolean(required)}
          isDisabled={Boolean(disabled)}
          isReadOnly={Boolean(readOnly)}
          hasAutoFocus={Boolean(autoFocus)}
          autoComplete={autoComplete}
          htmlName={name}
          width="100%"
          size={fieldSize}
          controlClassName="tp-secret-input"
        />
        <button
          type="button"
          className="tp-secret-eye"
          aria-label={toggleLabel}
          aria-pressed={revealed}
          title={toggleLabel}
          disabled={Boolean(disabled)}
          onClick={() => setRevealed(prev => !prev)}
        >
          {revealed ? <EyeOff size={15} strokeWidth={1.75} aria-hidden="true" /> : <Eye size={15} strokeWidth={1.75} aria-hidden="true" />}
        </button>
      </AstryxInputGroup>
    );
  }

  return (
    <AstryxTextInput
      id={id}
      label={label}
      type={mappedType}
      inputMode={resolvedInputMode}
      value={stringValue}
      onChange={handleInputChange}
      placeholder={placeholder}
      description={hint}
      status={error ? {type: 'error', message: error} : undefined}
      isRequired={Boolean(required)}
      isDisabled={Boolean(disabled)}
      isReadOnly={Boolean(readOnly)}
      hasAutoFocus={Boolean(autoFocus)}
      autoComplete={autoComplete}
      htmlName={name}
      width="100%"
      size={fieldSize}
      containerClassName={className || undefined}
      data-min={min}
      data-max={max}
      data-step={step}
    />
  );
}

export function TextAreaField({
  label,
  hint,
  error,
  id,
  className = '',
  value,
  onChange,
  onKeyDown,
  placeholder,
  rows,
  required,
  disabled,
  readOnly,
  autoFocus,
  name,
}: TextareaHTMLAttributes<HTMLTextAreaElement> & {
  label: string;
  hint?: string;
  error?: string;
}) {
  const stringValue = value === undefined || value === null ? '' : String(value);
  return (
    <AstryxTextArea
      id={id}
      label={label}
      value={stringValue}
      onChange={(_, event) => onChange?.(event)}
      onKeyDown={onKeyDown}
      placeholder={placeholder}
      rows={rows}
      description={hint}
      status={error ? {type: 'error', message: error} : undefined}
      isRequired={Boolean(required)}
      isDisabled={Boolean(disabled)}
      isReadOnly={Boolean(readOnly)}
      hasAutoFocus={Boolean(autoFocus)}
      htmlName={name}
      width="100%"
      containerClassName={className || undefined}
    />
  );
}

export function CheckboxField({
  label,
  description,
  checked,
  disabled,
  onChange,
  id,
}: {
  label: string;
  description?: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (checked: boolean) => void;
  id?: string;
}) {
  return (
    <AstryxCheckboxInput
      id={id}
      label={label}
      description={description}
      value={checked}
      isDisabled={Boolean(disabled)}
      onChange={next => onChange(next)}
      size="sm"
    />
  );
}

export function StatusPill({
  tone = 'neutral',
  label,
}: {
  tone?: StatusTone;
  label: string;
}) {
  return (
    <span className="tp-status-text" data-tone={tone}>
      {label}
    </span>
  );
}

export function CountPill({count}: {count: number}) {
  return <AstryxBadge variant="neutral" label={count} />;
}

export function MetricStrip({items}: {items: Array<{label: string; value: string; detail?: string}>}) {
  return (
    <div className="tp-metric-strip">
      {items.map(item => (
        <div key={item.label} className="tp-metric-cell">
          <div className="tp-metric-label">{item.label}</div>
          <div className="tp-metric-value">{item.value}</div>
          {item.detail ? <div className="tp-metric-detail">{item.detail}</div> : null}
        </div>
      ))}
    </div>
  );
}

export function Tabs({
  label,
  items,
  activeId,
  onSelect,
  onChange,
}: {
  label: string;
  items: Array<{id: string; label: string; count?: number}>;
  activeId: string;
  onSelect?: (id: string) => void;
  /** Canonical DOC-13 alias for `onSelect`. */
  onChange?: (id: string) => void;
}) {
  const handleSelect = onChange ?? onSelect ?? (() => undefined);
  return (
    <div className="tp-tabs-wrap">
      <TabList
        role="tablist"
        aria-label={label}
        value={activeId}
        onChange={handleSelect}
        hasDivider
        overflow="auto"
      >
        {items.map(item => (
          <Tab
            key={item.id}
            value={item.id}
            label={item.label}
            endContent={item.count !== undefined && item.count > 0 ? <CountPill count={item.count} /> : undefined}
          />
        ))}
      </TabList>
    </div>
  );
}

export function SectionHeader({
  title,
  count,
  actions,
}: {
  title: string;
  count?: number;
  actions?: ReactNode;
}) {
  return (
    <div className="tp-section-head">
      <div className="tp-section-head-left">
        <h2>{title}</h2>
        {count !== undefined ? <CountPill count={count} /> : null}
      </div>
      {actions ? <div className="tp-row">{actions}</div> : null}
    </div>
  );
}

export function CodeBlock({
  title,
  code,
  language: _language,
  copyable: _copyable,
}: {
  title?: string;
  code: string;
  language?: 'json' | 'yaml' | 'cel' | 'bash' | 'typescript' | 'python' | 'go' | 'text';
  copyable?: boolean;
}) {
  return (
    <div className="tp-code-container">
      <AstryxCodeBlock
        code={code}
        title={title}
        width="100%"
        isWrapped
        maxHeight={380}
        hasCopyButton
        size="sm"
      />
    </div>
  );
}

export function EmptyState({
  title,
  description,
  action,
}: {
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="tp-empty-wrap">
      <AstryxEmptyState title={title} description={description} actions={action} isCompact headingLevel={3} />
    </div>
  );
}

export function KeyValueList({items}: {items: Array<{label: string; value: ReactNode; mono?: boolean}>}) {
  return (
    <MetadataList columns="single" label={{position: 'top'}} className="tp-metadata-list">
      {items.map(item => (
        <MetadataListItem key={item.label} label={item.label}>
          <span className={`tp-kv-value ${item.mono ? 'mono' : ''}`.trim()}>{item.value}</span>
        </MetadataListItem>
      ))}
    </MetadataList>
  );
}

export function stateTone(state: string): StatusTone {
  const normalized = state.toUpperCase();
  if (['ACTIVE', 'ACTIVE_HEALTHY', 'ENABLED_ACTIVE', 'CREATED_ACTIVE', 'VERIFIED', 'OFFICIAL', 'EXACT', 'APPROVED', 'OK', 'HEALTHY'].includes(normalized)) {
    return 'ok';
  }
  if (['THROTTLED_COOLDOWN', 'DRAINING_MAINTENANCE', 'STAGED', 'PENDING', 'PENDING_APPROVAL', 'ROTATING_GRACE', 'ESTIMATED', 'TESTED', 'UNVERIFIED_EXTERNAL', 'DRIFT_LOCKED', 'DEGRADED', 'LAGGING'].includes(normalized)) {
    return 'warn';
  }
  if (['CIRCUIT_OPEN_UNHEALTHY', 'REVOKED', 'QUARANTINED', 'FAILED', 'REJECTED', 'UNMETERED_FLAGGED', 'FAIL_CLOSED', 'AUTH_EXPIRED_REAUTH_REQUIRED', 'STALE', 'UNHEALTHY'].includes(normalized)) {
    return 'danger';
  }
  if (['DISABLED', 'PROVISIONED', 'DECLARED', 'DRAFT', 'INACTIVE', 'CREATED_UNVERIFIED', 'UNSETTLED'].includes(normalized)) {
    return 'neutral';
  }
  return 'info';
}

export function formatOperationalState(raw: string): string {
  const key = raw.toUpperCase();
  const stateKey = `state.${key}`;
  const translated = translateRuntime(stateKey);
  if (translated !== stateKey) return translated;
  return formatLabel(raw);
}

export function formatLabel(raw: string): string {
  return raw.replaceAll('_', ' ').toLowerCase().replace(/(^|\s)\S/g, match => match.toUpperCase());
}

export function formatMicroUSD(value: number): string {
  return formatLocalizedMicroUSD(getActiveLocale(), value, translateRuntime('common.unavailable'));
}
