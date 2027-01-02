import contract from './tds-tokens.contract.json';

/**
 * Layer 1 — semantic token role contract (DOC-13 §2).
 * Zero framework or adapter imports. Visual values stay unlocked
 * (`visual_identity_locked: false`, every locked value null) until
 * the Founder Google Stitch lock in Wave W5B; transitional values
 * are bridged in `src/ui/adapters/astryx/token-bridge.css`.
 */
export const tdsTokenContract = contract;

export const TP_TOKENS = {
  surfaceCanvas: '--tp-surface-canvas',
  surfaceRaised: '--tp-surface-raised',
  surfaceOverlay: '--tp-surface-overlay',
  surfaceSunken: '--tp-surface-sunken',
  surfaceSelected: '--tp-surface-selected',
  textPrimary: '--tp-text-primary',
  textSecondary: '--tp-text-secondary',
  textMuted: '--tp-text-muted',
  textInverse: '--tp-text-inverse',
  textOnAccent: '--tp-text-on-accent',
  borderSubtle: '--tp-border-subtle',
  borderDefault: '--tp-border-default',
  borderStrong: '--tp-border-strong',
  borderFocus: '--tp-border-focus',
  actionPrimaryBg: '--tp-action-primary-bg',
  actionPrimaryFg: '--tp-action-primary-fg',
  actionSecondaryBg: '--tp-action-secondary-bg',
  actionSecondaryFg: '--tp-action-secondary-fg',
  actionGhostBg: '--tp-action-ghost-bg',
  actionGhostFg: '--tp-action-ghost-fg',
  actionDestructiveBg: '--tp-action-destructive-bg',
  actionDestructiveFg: '--tp-action-destructive-fg',
  statusNeutralFg: '--tp-status-neutral-fg',
  statusInfoFg: '--tp-status-info-fg',
  statusSuccessFg: '--tp-status-success-fg',
  statusWarningFg: '--tp-status-warning-fg',
  statusDangerFg: '--tp-status-danger-fg',
  fontSans: '--tp-font-sans',
  fontMono: '--tp-font-mono',
} as const;

export type TpTokenName = (typeof TP_TOKENS)[keyof typeof TP_TOKENS];

/** Typed CSS-variable reference for inline styles: `var(--tp-*)`. */
export function tpVar(token: TpTokenName): string {
  return `var(${token})`;
}

export const TP_SPACE = {
  0: '--tp-space-0',
  1: '--tp-space-1',
  2: '--tp-space-2',
  3: '--tp-space-3',
  4: '--tp-space-4',
  6: '--tp-space-6',
  8: '--tp-space-8',
  12: '--tp-space-12',
} as const;

export const TP_RADIUS = {
  none: '--tp-radius-none',
  sm: '--tp-radius-sm',
  md: '--tp-radius-md',
  lg: '--tp-radius-lg',
  full: '--tp-radius-full',
} as const;

export const TP_Z = {
  base: '--tp-z-base',
  sticky: '--tp-z-sticky',
  drawer: '--tp-z-drawer',
  modal: '--tp-z-modal',
  popover: '--tp-z-popover',
  toast: '--tp-z-toast',
} as const;
