import {useEffect, useMemo, useRef, type ComponentType, type ReactNode} from 'react';
import {
  CommandPalette as AstryxCommandPalette,
  Kbd as AstryxKbd,
  Popover,
  Skeleton as AstryxSkeleton,
  createStaticSource,
  type SearchableItem,
} from '../adapters/astryx/primitives-astryx';
import {
  CheckboxField,
  CountPill,
  KeyValueList,
  StatusPill,
  TextAreaField,
  TextField,
  type StatusTone,
} from './index';
import {DataTable, type DataColumn} from './DataTable';
import {MultiSelectField} from './MultiSelectField';
import {RouteTypeahead} from './RouteTypeahead';
import {SelectField} from './SelectField';
import {ConfirmDialog, Drawer, Modal} from './Overlays';
import './primitives.css';

export {Popover};
export {TextField as TextInput, TextAreaField as TextArea};
export {DataTable as Table};
export type {DataColumn};
export {Drawer};

/** Spec-shaped Select: `value === null` means zero implicit preselection. */
export function Select({
  id,
  label,
  options,
  value,
  onChange,
  placeholder,
  hint,
  error,
  disabled,
}: {
  id?: string;
  label: string;
  options: ReadonlyArray<{value: string; label: string; disabled?: boolean}>;
  value: string | null;
  onChange: (value: string) => void;
  placeholder?: string;
  hint?: string;
  error?: string;
  disabled?: boolean;
}) {
  return (
    <SelectField
      id={id}
      label={label}
      options={[...options]}
      value={value ?? ''}
      onChange={onChange}
      placeholder={placeholder}
      hint={hint}
      error={error}
      disabled={disabled}
    />
  );
}

export function MultiSelect({
  id,
  label,
  options,
  values,
  onChange,
  emptyHint,
}: {
  id?: string;
  label: string;
  options: ReadonlyArray<{value: string; label: string; disabled?: boolean}>;
  values: ReadonlyArray<string>;
  onChange: (values: string[]) => void;
  emptyHint?: string;
}) {
  return (
    <MultiSelectField
      id={id}
      label={label}
      options={[...options]}
      value={[...values]}
      onChange={onChange}
      placeholder={emptyHint}
    />
  );
}

export function Combobox({
  id,
  label,
  items,
  value,
  onSelect,
  onQueryChange,
  placeholder,
  hint,
  error,
  disabled,
}: {
  id?: string;
  label: string;
  items: ReadonlyArray<string>;
  value: string;
  onSelect: (value: string) => void;
  onQueryChange?: (query: string) => void;
  placeholder?: string;
  hint?: string;
  error?: string;
  disabled?: boolean;
}) {
  return (
    <RouteTypeahead
      id={id}
      label={label}
      suggestions={[...items]}
      value={value}
      onChange={next => {
        onSelect(next);
        onQueryChange?.(next);
      }}
      placeholder={placeholder}
      hint={hint}
      error={error}
      disabled={disabled}
    />
  );
}

export function Checkbox({
  id,
  label,
  checked,
  onChange,
  description,
  disabled,
}: {
  id?: string;
  label: string;
  checked: boolean | 'indeterminate';
  onChange: (checked: boolean) => void;
  description?: string;
  disabled?: boolean;
}) {
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (inputRef.current) {
      inputRef.current.indeterminate = checked === 'indeterminate';
    }
  }, [checked]);

  if (checked !== 'indeterminate') {
    return (
      <CheckboxField id={id} label={label} description={description} checked={checked} disabled={disabled} onChange={onChange} />
    );
  }

  return (
    <div>
      <label htmlFor={id}>{label}</label>
      <input
        ref={inputRef}
        id={id}
        type="checkbox"
        checked={false}
        disabled={disabled}
        aria-checked="mixed"
        onChange={event => onChange(event.target.checked)}
      />
      {description ? <p className="tp-muted">{description}</p> : null}
    </div>
  );
}

export function Switch({
  id,
  label,
  checked,
  onChange,
  disabled,
}: {
  id?: string;
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <button
      id={id}
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      className="tp-switch"
      data-checked={checked ? 'true' : 'false'}
      disabled={disabled}
      onClick={() => onChange(!checked)}
    >
      <span className="tp-switch-track" aria-hidden="true">
        <span className="tp-switch-thumb" />
      </span>
      <span>{label}</span>
    </button>
  );
}

export function SegmentedControl<T extends string>({
  ariaLabel,
  options,
  value,
  onChange,
}: {
  ariaLabel: string;
  options: ReadonlyArray<{value: T; label: string}>;
  value: T;
  onChange: (value: T) => void;
}) {
  const buttonRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const activeIndex = Math.max(0, options.findIndex(option => option.value === value));

  const focusAndSelect = (index: number) => {
    const target = options[index];
    if (!target) return;
    onChange(target.value);
    buttonRefs.current[index]?.focus();
  };

  const handleKeyDown = (event: {key: string; preventDefault: () => void}, index: number) => {
    const last = options.length - 1;
    if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
      event.preventDefault();
      focusAndSelect(index >= last ? 0 : index + 1);
    } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
      event.preventDefault();
      focusAndSelect(index <= 0 ? last : index - 1);
    } else if (event.key === 'Home') {
      event.preventDefault();
      focusAndSelect(0);
    } else if (event.key === 'End') {
      event.preventDefault();
      focusAndSelect(last);
    }
  };

  return (
    <div className="tp-segmented" role="radiogroup" aria-label={ariaLabel}>
      {options.map((option, index) => (
        <button
          key={option.value}
          ref={el => {
            buttonRefs.current[index] = el;
          }}
          type="button"
          role="radio"
          aria-checked={option.value === value}
          tabIndex={index === activeIndex ? 0 : -1}
          data-active={option.value === value ? 'true' : 'false'}
          className="tp-segmented-item"
          onClick={() => onChange(option.value)}
          onKeyDown={event => handleKeyDown(event, index)}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

export function Dialog({
  open,
  onClose,
  title,
  description,
  footer,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: string;
  footer?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <Modal open={open} onClose={onClose} title={title} subtitle={description} footer={footer}>
      {children}
    </Modal>
  );
}

export function AlertDialog({
  open,
  onCancel,
  onConfirm,
  title,
  description,
  confirmLabel,
  tone,
  confirmationSlug,
}: {
  open: boolean;
  onCancel: () => void;
  onConfirm: () => void;
  title: string;
  description: string;
  confirmLabel: string;
  tone: 'warning' | 'danger';
  confirmationSlug?: string;
}) {
  return (
    <ConfirmDialog
      open={open}
      onClose={onCancel}
      title={title}
      description={description}
      confirmLabel={confirmLabel}
      confirmVariant={tone === 'danger' ? 'danger' : 'primary'}
      requireMatch={confirmationSlug}
      onConfirm={onConfirm}
    />
  );
}

/** Strictly numeric count badge (DOC-13 §3.1 #16). */
export function Badge({count, max = 999}: {count: number; max?: number}) {
  if (count <= max) {
    return <CountPill count={count} />;
  }
  return (
    <span className="tp-badge-count" aria-label={`${max}+`}>
      {max}+
    </span>
  );
}

export function StatusLabel({
  tone = 'neutral',
  label,
  icon: Icon,
}: {
  tone?: StatusTone | 'success' | 'warning';
  label: string;
  icon?: ComponentType<{size?: number; 'aria-hidden'?: boolean | 'true'}>;
}) {
  const pillTone: StatusTone = tone === 'success' ? 'ok' : tone === 'warning' ? 'warn' : (tone as StatusTone);
  return (
    <span style={{display: 'inline-flex', alignItems: 'center', gap: '0.375rem'}}>
      {Icon ? <Icon size={14} aria-hidden="true" /> : null}
      <StatusPill tone={pillTone} label={label} />
    </span>
  );
}

export function MetadataList({
  items,
}: {
  items: ReadonlyArray<{term: string; description: ReactNode; monospace?: boolean}>;
}) {
  return (
    <KeyValueList
      items={items.map(item => ({label: item.term, value: item.description, mono: item.monospace}))}
    />
  );
}

export interface TdsCommand {
  id: string;
  label: string;
  group?: string;
  keywords?: ReadonlyArray<string>;
}

export function CommandPalette({
  open,
  onOpenChange,
  commands,
  recentScopes = [],
  label,
  emptySearchText,
  onSelect,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  commands: ReadonlyArray<TdsCommand>;
  recentScopes?: ReadonlyArray<string>;
  label?: string;
  emptySearchText?: string;
  onSelect: (id: string) => void;
}) {
  const source = useMemo(() => {
    const recentFirst = [
      ...commands.filter(cmd => recentScopes.includes(cmd.id)),
      ...commands.filter(cmd => !recentScopes.includes(cmd.id)),
    ];
    const items: Array<SearchableItem<{group: string}>> = recentFirst.map(cmd => ({
      id: cmd.id,
      label: cmd.label,
      auxiliaryData: {group: cmd.group ?? ''},
    }));
    const byId = new Map(recentFirst.map(cmd => [cmd.id, cmd]));
    return createStaticSource(items, {
      keywords: item => [...(byId.get(item.id)?.keywords ?? []), item.auxiliaryData?.group ?? ''],
    });
  }, [commands, recentScopes]);

  return (
    <AstryxCommandPalette
      isOpen={open}
      onOpenChange={onOpenChange}
      searchSource={source}
      label={label}
      emptySearchText={emptySearchText}
      width={560}
      onValueChange={id => {
        if (id) onSelect(id);
      }}
    />
  );
}

export function Skeleton({
  lines = 1,
  height = 'md',
  width,
  index,
}: {
  lines?: number;
  height?: 'sm' | 'md' | 'lg' | number;
  width?: number | string;
  radius?: number;
  index?: number;
}) {
  if (width !== undefined) {
    return (
      <AstryxSkeleton
        width={width}
        height={typeof height === 'number' ? height : height === 'sm' ? 12 : height === 'lg' ? 40 : 20}
        radius={1}
        index={index ?? 0}
      />
    );
  }
  const sizeHeight = height === 'sm' || height === 'md' || height === 'lg' ? height : 'md';
  return (
    <div className="tp-skeleton-stack" role="status" aria-busy="true">
      {Array.from({length: Math.max(1, lines)}, (_, idx) => (
        <div key={idx} className="tp-skeleton-line" data-height={sizeHeight} />
      ))}
    </div>
  );
}

export function Kbd({keys}: {keys: string | ReadonlyArray<string>}) {
  return <AstryxKbd keys={typeof keys === 'string' ? keys : keys.join('+')} />;
}

export function Stepper({
  steps,
  onStepClick,
  ariaLabel,
}: {
  steps: ReadonlyArray<{id: string; label: string; status: 'complete' | 'current' | 'upcoming'}>;
  onStepClick?: (index: number) => void;
  ariaLabel?: string;
}) {
  return (
    <ol className="tp-stepper" aria-label={ariaLabel}>
      {steps.map((step, index) => (
        <li key={step.id} className="tp-stepper-item">
          <button
            type="button"
            className="tp-stepper-button"
            data-status={step.status}
            aria-current={step.status === 'current' ? 'step' : undefined}
            disabled={!onStepClick || step.status === 'upcoming'}
            onClick={() => onStepClick?.(index)}
          >
            <span aria-hidden="true">{step.status === 'complete' ? '✓' : `${index + 1}.`}</span>
            <span>{step.label}</span>
          </button>
        </li>
      ))}
    </ol>
  );
}
