import {useContext} from 'react';
import {TdsThemeContext, type TdsThemeContextValue} from './TanpopoThemeProvider';

/**
 * Layer 2 hook: current mode (`light | dark | system`), resolved theme,
 * density, and setters. Falls back to a light default outside a provider
 * so isolated primitive stories/tests render deterministically.
 */
export function useThemeMode(): TdsThemeContextValue {
  return useContext(TdsThemeContext);
}
