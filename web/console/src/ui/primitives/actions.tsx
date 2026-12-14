import {
  Children,
  isValidElement,
  type ButtonHTMLAttributes,
  type ReactNode,
} from 'react';
import {Banner as AstryxBanner, Button as AstryxButton} from '../adapters/astryx/primitives-astryx';
import {translateRuntime} from '../../i18n/I18nProvider';

/**
 * Lightweight Layer-3 actions (DOC-13 §3.1 Button/Banner) split from the
 * monolithic primitives index so the entry error boundary can import
 * them without pulling every primitive into the initial bundle
 * (<= 250 KB gzip budget, NFR-015).
 */

function extractText(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).filter(Boolean).join(' ').trim();
  if (isValidElement<{children?: ReactNode}>(node)) return extractText(node.props.children);
  return '';
}

type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'danger-outline';

export function Button({
  variant = 'secondary',
  tone,
  size = 'md',
  loading = false,
  className = '',
  children,
  disabled,
  type = 'button',
  onClick,
  'aria-label': ariaLabel,
  id,
  name,
  value,
  form,
  title,
  style,
  icon,
  endContent,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  /** Leading decorative icon (forwarded to the backing adapter). */
  icon?: ReactNode;
  /** Trailing decorative content such as a count badge or Kbd hint. */
  endContent?: ReactNode;
  variant?: ButtonVariant;
  /** Canonical DOC-13 alias for `variant`. */
  tone?: ButtonVariant;
  size?: 'sm' | 'md' | 'lg';
  loading?: boolean;
}) {
  variant = tone ?? variant;
  const astryxVariant =
    variant === 'danger' ? 'destructive' :
    variant === 'danger-outline' ? 'secondary' :
    variant;
  const computedClass =
    variant === 'danger-outline'
      ? `tp-btn-danger-outline ${className}`.trim()
      : className || undefined;

  const isPlainText =
    typeof children === 'string' ||
    typeof children === 'number' ||
    (Array.isArray(children) && Children.toArray(children).every(child => typeof child === 'string' || typeof child === 'number'));

  const textLabel = ariaLabel ?? (extractText(children) || translateRuntime('common.action'));

  return (
    <AstryxButton
      type={type}
      variant={astryxVariant}
      size={size}
      label={textLabel}
      isDisabled={Boolean(disabled)}
      isLoading={loading}
      onClick={onClick}
      className={computedClass}
      id={id}
      name={name}
      value={value}
      form={form}
      tooltip={title}
      style={style}
      icon={icon}
      endContent={endContent}
      {...rest}
    >
      {isPlainText ? undefined : <span className="tp-btn-content">{children}</span>}
    </AstryxButton>
  );
}

export function Banner({
  tone = 'info',
  title,
  children,
  action,
}: {
  tone?: 'info' | 'ok' | 'warn' | 'danger';
  title?: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  const status =
    tone === 'ok' ? 'success' :
    tone === 'warn' ? 'warning' :
    tone === 'danger' ? 'error' :
    'info';
  const resolvedTitle = title ?? (children ?? translateRuntime('common.notice'));
  const resolvedDescription = title ? children : undefined;
  const role = tone === 'danger' || tone === 'warn' ? 'alert' : undefined;

  return (
    <AstryxBanner
      status={status}
      title={resolvedTitle}
      description={resolvedDescription}
      endContent={action}
      container="card"
      collapsible={false}
      role={role}
    />
  );
}

