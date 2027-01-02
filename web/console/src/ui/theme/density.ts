export type TdsDensity = 'default' | 'compact';

const DENSITY_STORAGE_KEY = 'tanpopo-console-density';

export function loadStoredDensity(): TdsDensity {
  if (typeof window === 'undefined') return 'default';
  try {
    return window.localStorage.getItem(DENSITY_STORAGE_KEY) === 'compact' ? 'compact' : 'default';
  } catch {
    return 'default';
  }
}

export function saveStoredDensity(density: TdsDensity): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(DENSITY_STORAGE_KEY, density);
  } catch {
    // Ignore storage restrictions in private browsing modes.
  }
}
