/**
 * PG-005 / RR-012 scope synchronization (FEAT-121): the active
 * `(org, project, env)` scope is URL truth — mirrored into search
 * params plus a `sessionStorage` fallback so an F5 reload restores
 * the exact scope. The `ou` axis is carried through untouched when
 * present (the shell renders an OU picker only when the deployment
 * exposes multiple org units; see ScopeSwitcher in ui/patterns).
 */

export interface ShellScope {
  org: string;
  project: string;
  env: string;
}

export type PartialShellScope = Partial<ShellScope>;

export const SHELL_SCOPE_STORAGE_KEY = 'tanpopo-console-scope';

export function parseScopeSearch(search: string): PartialShellScope {
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search);
  const scope: PartialShellScope = {};
  const org = params.get('org');
  const project = params.get('project');
  const env = params.get('env');
  if (org) scope.org = org;
  if (project) scope.project = project;
  if (env) scope.env = env;
  return scope;
}

/**
 * Rewrite org/project/env params in place, preserving every other
 * param (ou, request_id, filters). Empty scope values remove their
 * param. Returns a canonical `?k=v&…` string ('' when no params).
 */
export function withScopeParams(search: string, scope: ShellScope): string {
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search);
  // Legacy per-page scope aliases are superseded by the canonical
  // org/project/env keys — never resurrect them (org purge strips
  // them from the live URL; the router's cached search may lag).
  params.delete('org_id');
  params.delete('project_id');
  params.delete('env_id');
  const apply = (name: string, value: string) => {
    if (value) params.set(name, value);
    else params.delete(name);
  };
  apply('org', scope.org);
  apply('project', scope.project);
  apply('env', scope.env);
  const text = params.toString();
  return text ? `?${text}` : '';
}

export function readStoredShellScope(): PartialShellScope | null {
  if (typeof sessionStorage === 'undefined') return null;
  try {
    const raw = sessionStorage.getItem(SHELL_SCOPE_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as PartialShellScope;
    const scope: PartialShellScope = {};
    if (typeof parsed.org === 'string' && parsed.org) scope.org = parsed.org;
    if (typeof parsed.project === 'string' && parsed.project) scope.project = parsed.project;
    if (typeof parsed.env === 'string' && parsed.env) scope.env = parsed.env;
    return Object.keys(scope).length > 0 ? scope : null;
  } catch {
    return null;
  }
}

export function storeShellScope(scope: ShellScope): void {
  if (typeof sessionStorage === 'undefined') return;
  try {
    sessionStorage.setItem(SHELL_SCOPE_STORAGE_KEY, JSON.stringify(scope));
  } catch {
    // Ignore storage restrictions; URL params remain the primary sync.
  }
}

/**
 * Validate a requested scope against the authorized session scope
 * lists (PG-005): unknown org/project/env values fall back to the
 * supplied defaults instead of being trusted from the URL.
 */
export function pickAuthorizedValue(
  requested: string | undefined,
  authorizedIds: ReadonlyArray<string>,
  fallback: string,
): string {
  if (requested && authorizedIds.includes(requested)) return requested;
  if (fallback && authorizedIds.includes(fallback)) return fallback;
  return fallback;
}
