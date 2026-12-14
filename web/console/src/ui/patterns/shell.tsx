import type {ReactNode} from 'react';
import {Select} from '../primitives/canonical';
import './patterns.css';

export interface ScopeSelection {
  org?: string | null;
  ou?: string | null;
  project?: string | null;
  env?: string | null;
}

export interface ScopeOptions {
  org?: ReadonlyArray<{value: string; label: string}>;
  ou?: ReadonlyArray<{value: string; label: string}>;
  project?: ReadonlyArray<{value: string; label: string}>;
  env?: ReadonlyArray<{value: string; label: string}>;
}

/** Read `(org, ou, project, env)` from URL search params (PG-005). */
export function readScopeFromSearchParams(params: URLSearchParams): ScopeSelection {
  return {
    org: params.get('org'),
    ou: params.get('ou'),
    project: params.get('project'),
    env: params.get('env'),
  };
}

/** Serialize scope back to URL search params, omitting empty values. */
export function buildScopeSearchParams(scope: ScopeSelection): URLSearchParams {
  const params = new URLSearchParams();
  if (scope.org) params.set('org', scope.org);
  if (scope.ou) params.set('ou', scope.ou);
  if (scope.project) params.set('project', scope.project);
  if (scope.env) params.set('env', scope.env);
  return params;
}

/**
 * WorkspaceShell (DOC-13 §3.2): persistent nav rail landmark, skip link,
 * and a single `<main>` region. Collapsing at narrow widths is handled
 * by the consuming shell's responsive rules.
 */
export function WorkspaceShell({
  nav,
  children,
  navLabel,
  skipLabel,
  navBadge,
  navOpen,
}: {
  nav: ReactNode;
  children: ReactNode;
  navLabel: string;
  skipLabel: string;
  /** Live badge slot (e.g. pending approvals); the consuming shell owns SSE sync. */
  navBadge?: ReactNode;
  /** When set, the nav collapses below 1024px unless open (toggle owned by the shell). */
  navOpen?: boolean;
}) {
  return (
    <div className="tp-workspace-shell">
      <a className="tp-skip-link" href="#tp-main">
        {skipLabel}
      </a>
      <nav className="tp-workspace-nav" aria-label={navLabel} data-open={navOpen === undefined ? undefined : navOpen ? 'true' : 'false'}>
        {nav}
        {navBadge}
      </nav>
      <main className="tp-workspace-main" id="tp-main" tabIndex={-1}>
        {children}
      </main>
    </div>
  );
}

/**
 * ScopeSwitcher (PG-005/PG-011/BRULE-034): pickers hide progressively when
 * an axis offers fewer than two options (single-org/Solo deployments).
 * URL synchronization is via `readScopeFromSearchParams` /
 * `buildScopeSearchParams`; callers invalidate scope-keyed queries on
 * every change (PG-011).
 */
/** Persisted scope fallback (sessionStorage, PG-005 reload survival). */
export function readStoredScope(storageKey: string): ScopeSelection | null {
  if (typeof sessionStorage === 'undefined') return null;
  try {
    const raw = sessionStorage.getItem(storageKey);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as ScopeSelection;
    return {
      org: parsed.org ?? null,
      ou: parsed.ou ?? null,
      project: parsed.project ?? null,
      env: parsed.env ?? null,
    };
  } catch {
    return null;
  }
}

export function storeScope(storageKey: string, scope: ScopeSelection): void {
  if (typeof sessionStorage === 'undefined') return;
  try {
    sessionStorage.setItem(storageKey, JSON.stringify(scope));
  } catch {
    // Ignore storage restrictions; URL params remain the primary sync.
  }
}

export function ScopeSwitcher({
  labels,
  options,
  value,
  onChange,
  storageKey,
  onScopeInvalidated,
}: {
  labels: {org: string; ou: string; project: string; env: string};
  options: ScopeOptions;
  value: ScopeSelection;
  onChange: (scope: ScopeSelection) => void;
  /** When set, every change is persisted for reload survival. */
  storageKey?: string;
  /** Invoked after every change so callers can invalidate scope-keyed queries (PG-011). */
  onScopeInvalidated?: (scope: ScopeSelection) => void;
}) {
  const handleChange = (next: ScopeSelection) => {
    if (storageKey) storeScope(storageKey, next);
    onChange(next);
    onScopeInvalidated?.(next);
  };
  const axes: Array<{
    key: keyof ScopeSelection;
    label: string;
    opts?: ReadonlyArray<{value: string; label: string}>;
  }> = [
    {key: 'org', label: labels.org, opts: options.org},
    {key: 'ou', label: labels.ou, opts: options.ou},
    {key: 'project', label: labels.project, opts: options.project},
    {key: 'env', label: labels.env, opts: options.env},
  ];

  return (
    <div className="tp-scope-switcher">
      {axes
        .filter(axis => (axis.opts?.length ?? 0) >= 2)
        .map(axis => (
          <Select
            key={axis.key}
            label={axis.label}
            options={axis.opts!}
            value={value[axis.key] ?? null}
            onChange={next => handleChange({...value, [axis.key]: next || null})}
          />
        ))}
    </div>
  );
}
