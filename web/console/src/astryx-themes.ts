/**
 * Transitional Astryx theme entry shim (W0..W5).
 *
 * The CLI-generated theme record lives in the quarantine at
 * `src/ui/adapters/astryx/astryx-themes.ts` (TP-IMP-0055). This shim
 * preserves the historical entry path required by the locked
 * `W5B-BOUNDARY` validator rule ("transitional Astryx theme entry
 * must exist until W5B") and re-exports the adapter module so no
 * `@astryxdesign/*` import exists outside the quarantine. Deleted
 * at the Wave W5B cutover together with the adapter directory.
 */
export * from './ui/adapters/astryx/astryx-themes';
