// Turing-incomplete RestrictedJsonPath binding (DOC-13 §6.2, CTV-SEC-06).
// Grammar: `$` + 1..8 segments `.name` / `.name[index]` (index 0..999).
// Recursive descent, filters, scripts, and wildcards cannot match. The
// prototype-pollution denylist (__proto__/constructor/prototype as any
// segment) is enforced after parsing, and evaluation uses Object.hasOwn
// semantics only, so inherited prototype members are never visible.

export interface PathSegment {
  name: string;
  index?: number;
}

const RESTRICTED_PATH_RE = /^\$(?:\.[a-zA-Z][a-zA-Z0-9_]{0,63}(?:\[[0-9]{1,3}\])?){1,8}$/;
const DENIED_SEGMENTS = new Set(['__proto__', 'constructor', 'prototype']);

export function parseRestrictedPath(raw: string): PathSegment[] | null {
  if (typeof raw !== 'string' || raw.length > 160 || !RESTRICTED_PATH_RE.test(raw)) {
    return null;
  }
  if (raw.includes('..') || raw.includes('?')) {
    return null;
  }
  const parts = raw.slice(2).split('.');
  if (parts.length < 1 || parts.length > 8) {
    return null;
  }
  const segments: PathSegment[] = [];
  for (const part of parts) {
    const bracket = part.indexOf('[');
    let name = part;
    let index: number | undefined;
    if (bracket >= 0) {
      if (!part.endsWith(']')) return null;
      name = part.slice(0, bracket);
      index = Number(part.slice(bracket + 1, -1));
      if (!Number.isInteger(index) || index < 0 || index > 999) return null;
    }
    if (DENIED_SEGMENTS.has(name)) return null;
    segments.push(index === undefined ? {name} : {name, index});
  }
  return segments;
}

export function isValidRestrictedPath(raw: string): boolean {
  return parseRestrictedPath(raw) !== null;
}

/** Immutable own-key lookup; absent/wrong-shape steps resolve undefined. */
export function bindPath(data: unknown, rawPath: string): unknown {
  const segments = parseRestrictedPath(rawPath);
  if (!segments) return undefined;
  let current: unknown = data;
  for (const segment of segments) {
    if (current === null || typeof current !== 'object') return undefined;
    if (!Object.hasOwn(current as Record<string, unknown>, segment.name)) return undefined;
    current = (current as Record<string, unknown>)[segment.name];
    if (segment.index !== undefined) {
      if (!Array.isArray(current) || segment.index >= current.length) return undefined;
      current = current[segment.index];
    }
  }
  return current;
}

/** Returns a cloned root with the bound value replaced (form editing). */
export function setBinding(data: unknown, rawPath: string, value: unknown): unknown {
  const segments = parseRestrictedPath(rawPath);
  if (!segments || segments.length === 0) return data;
  const root: Record<string, unknown> =
    data !== null && typeof data === 'object' && !Array.isArray(data)
      ? {...(data as Record<string, unknown>)}
      : {};
  let target: Record<string, unknown> = root;
  for (let i = 0; i < segments.length - 1; i += 1) {
    const segment = segments[i];
    let next: unknown = Object.hasOwn(target, segment.name) ? target[segment.name] : undefined;
    if (segment.index !== undefined) {
      const arr: unknown[] = Array.isArray(next) ? [...next] : [];
      const element = arr[segment.index];
      const clonedElement =
        element !== null && typeof element === 'object' && !Array.isArray(element)
          ? {...(element as Record<string, unknown>)}
          : {};
      arr[segment.index] = clonedElement;
      target[segment.name] = arr;
      target = clonedElement;
    } else {
      const cloned =
        next !== null && typeof next === 'object' && !Array.isArray(next)
          ? {...(next as Record<string, unknown>)}
          : {};
      target[segment.name] = cloned;
      target = cloned;
    }
    void next;
  }
  const last = segments[segments.length - 1];
  if (last.index !== undefined) {
    const arr: unknown[] = Array.isArray(target[last.name]) ? [...(target[last.name] as unknown[])] : [];
    arr[last.index] = value;
    target[last.name] = arr;
  } else {
    target[last.name] = value;
  }
  return root;
}

export interface VisibilityConditionLike {
  bind_path: string;
  operator: 'eq' | 'neq';
  equals_value: string | number | boolean;
}

export function evaluateVisibility(condition: VisibilityConditionLike | undefined, data: unknown): boolean {
  if (!condition) return true;
  const value = bindPath(data, condition.bind_path);
  if (value === undefined) {
    return condition.operator === 'neq';
  }
  const equal =
    typeof value === typeof condition.equals_value
      ? value === condition.equals_value
      : typeof value === 'number' && typeof condition.equals_value === 'number'
        ? value === condition.equals_value
        : false;
  return condition.operator === 'neq' ? !equal : equal;
}
