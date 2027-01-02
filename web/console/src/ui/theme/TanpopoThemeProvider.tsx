import {
  createContext,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import './theme.css';
import {loadStoredDensity, saveStoredDensity, type TdsDensity} from './density';

export type TdsThemeMode = 'light' | 'dark' | 'system';
export type ResolvedTheme = 'light' | 'dark';

export interface TdsThemeContextValue {
  mode: TdsThemeMode;
  /** Resolved light/dark actually applied to the root element. */
  resolvedTheme: ResolvedTheme;
  /** Compatibility alias: resolved theme (existing RC9 consumers). */
  theme: ResolvedTheme;
  density: TdsDensity;
  setMode: (mode: TdsThemeMode) => void;
  setDensity: (density: TdsDensity) => void;
  toggleTheme: () => void;
}

const STORAGE_KEY = 'tanpopo-console-theme';
const SWITCHING_ATTR = 'data-theme-switching';

export const TdsThemeContext = createContext<TdsThemeContextValue>({
  mode: 'light',
  resolvedTheme: 'light',
  theme: 'light',
  density: 'default',
  setMode: () => undefined,
  setDensity: () => undefined,
  toggleTheme: () => undefined,
});

function systemTheme(): ResolvedTheme {
  if (typeof window === 'undefined') return 'light';
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function initialMode(): TdsThemeMode {
  if (typeof window === 'undefined') return 'light';
  try {
    const saved = window.localStorage.getItem(STORAGE_KEY);
    if (saved === 'light' || saved === 'dark' || saved === 'system') return saved;
  } catch {
    // Ignore storage restrictions and fall back to document attribute / media query.
  }
  const preset = document.documentElement.dataset.theme;
  if (preset === 'light' || preset === 'dark') return preset;
  return 'system';
}

function resolveMode(mode: TdsThemeMode): ResolvedTheme {
  return mode === 'system' ? systemTheme() : mode;
}

function applyRootTheme(mode: ResolvedTheme, density: TdsDensity) {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  root.dataset.theme = mode;
  root.dataset.tpTheme = mode;
  root.dataset.tpDensity = density;
  root.style.colorScheme = mode;
}

/**
 * Layer 2 theme engine (DOC-13 §2.2): light/dark/system mode plus
 * density, synchronized with localStorage and the pre-paint
 * `public/theme-init.js` (`data-theme` on `<html>`) for zero FOUC on
 * `/setup`, `/login`, and authenticated routes. The transitional
 * backing theme is injected via the `bridge` render prop by the
 * composition root (`src/styles/theme.tsx`), keeping Layer 2 free of
 * adapter imports; the bridge stamps `data-astryx-theme` in W0..W5.
 */
export function TanpopoThemeProvider({
  children,
  bridge,
  defaultDensity,
}: {
  children: ReactNode;
  bridge?: (resolved: ResolvedTheme) => ReactNode;
  defaultDensity?: TdsDensity;
}) {
  const [mode, setModeState] = useState<TdsThemeMode>(initialMode);
  const [density, setDensityState] = useState<TdsDensity>(() => defaultDensity ?? loadStoredDensity());
  const [resolvedTheme, setResolvedTheme] = useState<ResolvedTheme>(() => resolveMode(initialMode()));
  const switchingRef = useRef(false);
  const rafIdsRef = useRef<{outer: number | null; inner: number | null}>({outer: null, inner: null});

  const cancelPendingRestore = useCallback(() => {
    if (typeof window === 'undefined') return;
    if (rafIdsRef.current.outer !== null) {
      window.cancelAnimationFrame(rafIdsRef.current.outer);
      rafIdsRef.current.outer = null;
    }
    if (rafIdsRef.current.inner !== null) {
      window.cancelAnimationFrame(rafIdsRef.current.inner);
      rafIdsRef.current.inner = null;
    }
  }, []);

  // Track the OS color-scheme while in system mode.
  useEffect(() => {
    if (mode !== 'system' || typeof window === 'undefined') return;
    const query = window.matchMedia?.('(prefers-color-scheme: dark)');
    if (!query) return;
    const onChange = () => setResolvedTheme(systemTheme());
    query.addEventListener?.('change', onChange);
    return () => query.removeEventListener?.('change', onChange);
  }, [mode]);

  useLayoutEffect(() => {
    const resolved = resolveMode(mode);
    setResolvedTheme(resolved);
    applyRootTheme(resolved, density);
    try {
      window.localStorage.setItem(STORAGE_KEY, mode);
    } catch {
      // Ignore storage restrictions in private browsing modes.
    }
    saveStoredDensity(density);

    if (!switchingRef.current || typeof document === 'undefined') {
      return;
    }

    // Flush style recalculation synchronously while data-theme-switching="true" suppresses
    // per-control transitions across main content and document.body portals.
    void document.documentElement.offsetHeight;

    cancelPendingRestore();
    if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
      rafIdsRef.current.outer = window.requestAnimationFrame(() => {
        rafIdsRef.current.outer = null;
        rafIdsRef.current.inner = window.requestAnimationFrame(() => {
          rafIdsRef.current.inner = null;
          switchingRef.current = false;
          document.documentElement.removeAttribute(SWITCHING_ATTR);
        });
      });
    } else {
      switchingRef.current = false;
      document.documentElement.removeAttribute(SWITCHING_ATTR);
    }
  }, [mode, density, cancelPendingRestore]);

  useEffect(() => {
    return () => {
      cancelPendingRestore();
      switchingRef.current = false;
      if (typeof document !== 'undefined') {
        document.documentElement.removeAttribute(SWITCHING_ATTR);
      }
    };
  }, [cancelPendingRestore]);

  const toggleTheme = useCallback(() => {
    cancelPendingRestore();
    if (typeof document !== 'undefined') {
      switchingRef.current = true;
      document.documentElement.setAttribute(SWITCHING_ATTR, 'true');
    }
    setModeState(current => (resolveMode(current) === 'light' ? 'dark' : 'light'));
  }, [cancelPendingRestore]);

  const setMode = useCallback((next: TdsThemeMode) => {
    setModeState(next);
  }, []);

  const setDensity = useCallback((next: TdsDensity) => {
    setDensityState(next);
  }, []);

  const value = useMemo<TdsThemeContextValue>(
    () => ({mode, resolvedTheme, theme: resolvedTheme, density, setMode, setDensity, toggleTheme}),
    [mode, resolvedTheme, density, setMode, setDensity, toggleTheme],
  );

  return (
    <TdsThemeContext.Provider value={value}>
      {bridge ? bridge(resolvedTheme) : children}
    </TdsThemeContext.Provider>
  );
}

/** Compatibility alias for existing RC9 consumers. */
export const ThemeProvider = TanpopoThemeProvider;
export {type TdsDensity};
