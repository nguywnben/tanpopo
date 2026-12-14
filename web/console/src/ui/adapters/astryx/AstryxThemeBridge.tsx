import {useLayoutEffect, type ReactNode} from 'react';
import {Theme} from '@astryxdesign/core/theme';
import './astryx-themes';
import {defaultThemeSlug, themes} from './astryx-themes';

export {defaultThemeSlug, themes};

/**
 * Transitional theme bridge: renders the Astryx Neutral theme for the
 * resolved TDS mode and stamps `data-astryx-theme="neutral"` on the root
 * element, which the transitional token sheets key off. Removed at the
 * Wave W5B native cutover together with this adapter directory.
 */
export function AstryxThemeBridge({mode, children}: {mode: 'light' | 'dark'; children: ReactNode}) {
  useLayoutEffect(() => {
    if (typeof document !== 'undefined') {
      document.documentElement.dataset.astryxTheme = defaultThemeSlug;
    }
  }, [mode]);

  return (
    <Theme theme={themes[defaultThemeSlug]} mode={mode}>
      {children}
    </Theme>
  );
}
