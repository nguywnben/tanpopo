import {
  InternationalizationProvider,
  type Overrides,
  type ProviderMessagesByLocale,
} from '@astryxdesign/core/i18n';
import type {ReactNode} from 'react';

export type {ProviderMessagesByLocale};

/**
 * Transitional Astryx i18n bridge. The Tanpopo locale catalog stays in
 * `src/i18n/`; only Astryx-internal message plumbing lives here so the
 * W5B swap can delete it without touching feature code.
 */
export function AstryxI18nBridge({
  localeTag,
  messages,
  overrides,
  children,
}: {
  localeTag: string;
  messages?: ProviderMessagesByLocale;
  overrides?: Overrides;
  children: ReactNode;
}) {
  return (
    <InternationalizationProvider locale={localeTag} messages={messages} overrides={overrides}>
      {children}
    </InternationalizationProvider>
  );
}
