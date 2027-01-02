import type {ReactNode} from 'react';
import {TanpopoThemeProvider, useThemeMode, type TdsThemeContextValue} from '../ui/theme';
import {AstryxThemeBridge} from '../ui/adapters/astryx/AstryxThemeBridge';

/**
 * Compatibility composition root (RC9 import path). The Layer-2 engine
 * lives in `src/ui/theme/`; the transitional Astryx backing theme is
 * injected here via the `bridge` render prop so Layer 2 stays free of
 * adapter imports. Deleted with the adapter quarantine at Wave W5B.
 */
export type ThemeMode = 'light' | 'dark';
export type ThemeContextValue = TdsThemeContextValue;

export function ThemeProvider({children}: {children: ReactNode}) {
  return (
    <TanpopoThemeProvider
      bridge={resolved => <AstryxThemeBridge mode={resolved}>{children}</AstryxThemeBridge>}
    >
      {children}
    </TanpopoThemeProvider>
  );
}

export function useTheme(): TdsThemeContextValue {
  return useThemeMode();
}
