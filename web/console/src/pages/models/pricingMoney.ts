// TP-IMP-0063 exact USD <-> pico conversion helpers (FEAT-017).
// Mirrors internal/finops/pricing ParseUSDDecimalToPicos grammar
// ^(0|[1-9][0-9]{0,18})(\.[0-9]{1,12})?$ with BigInt arithmetic
// only: no float ever touches a rate value.

export const PICO_PER_USD = 1_000_000_000_000n;
export const PER_1M = 1_000_000n;

const USD_DECIMAL_RE = /^(0|[1-9][0-9]{0,18})(\.[0-9]{1,12})?$/;

export function isUSDDecimalString(value: string): boolean {
  return USD_DECIMAL_RE.test(value.trim());
}

/** Parses an exact USD decimal string into pico-USD (per-1M total). */
export function usdDecimalToPicosPer1M(value: string): string | null {
  const trimmed = value.trim();
  if (!USD_DECIMAL_RE.test(trimmed)) return null;
  const [whole, frac = ''] = trimmed.split('.');
  const fracPadded = (frac + '0'.repeat(12)).slice(0, 12);
  const picos = BigInt(whole) * PICO_PER_USD + BigInt(fracPadded || '0');
  return picos.toString();
}

/** Renders pico-USD as an exact decimal USD string. */
export function picosToUSDDecimal(picoStr: string): string | null {
  if (!/^(0|[1-9][0-9]*)$/.test(picoStr)) return null;
  const picos = BigInt(picoStr);
  const whole = picos / PICO_PER_USD;
  const rem = picos % PICO_PER_USD;
  if (rem === 0n) return whole.toString();
  const frac = rem.toString().padStart(12, '0').replace(/0+$/, '');
  return `${whole.toString()}.${frac}`;
}

/**
 * Converts a USD-per-1M input into the stored pico string for the
 * given unit denominator. Returns null when the conversion is not
 * exact (the UI must never round a rate).
 */
export function picoStrForDenominator(usdPer1M: string, denominator: number): string | null {
  const total = usdDecimalToPicosPer1M(usdPer1M);
  if (total === null) return null;
  const scaled = BigInt(total) * BigInt(denominator);
  if (scaled % PER_1M !== 0n) return null;
  return (scaled / PER_1M).toString();
}

/** Inverse of picoStrForDenominator: exact USD per 1M or null. */
export function usdPer1MFromPico(picoStr: string, denominator: number): string | null {
  if (!/^(0|[1-9][0-9]*)$/.test(picoStr) || denominator <= 0) return null;
  const scaled = BigInt(picoStr) * PER_1M;
  const denom = BigInt(denominator);
  if (scaled % denom !== 0n) return null;
  return picosToUSDDecimal((scaled / denom).toString());
}

export const UNIT_KINDS = [
  'INPUT_TOKEN',
  'OUTPUT_TOKEN',
  'CACHE_READ_5M',
  'CACHE_READ_1H',
  'CACHE_WRITE',
  'CACHE_WRITE_5M',
  'CACHE_WRITE_1H',
  'REASONING_TOKEN',
  'AUDIO_IN_MS',
  'AUDIO_OUT_MS',
  'IMAGE_COUNT',
  'IMAGE_MPX',
  'VIDEO_MS',
  'OCR_PAGE',
  'TTS_UTF8_CHAR',
  'SEARCH_GROUNDING_QUERY',
  'RERANK_SEARCH',
  'MCP_TOOL_CALL',
] as const;

export const SERVICE_TIERS = ['STANDARD', 'BATCH', 'PRIORITY', 'FLEX', 'PROVISIONED_PTU'] as const;

export const DENOMINATORS = [1, 1000, 1000000] as const;

export const CREATE_LAYERS = ['STICKY_ENTERPRISE_OVERRIDE', 'LIVE_PROVIDER_DISCOVERY', 'CUSTOM_ADMIN_BASELINE'] as const;

export const POSTURES = ['NONE', 'SELF_HOSTED_ZERO_COST', 'COMMERCIAL_ZERO_RATE'] as const;

export const SOURCE_KINDS = ['SIGNED_COURIER_IMPORT', 'EMBEDDED_BASELINE', 'SCHEDULED_FEED'] as const;
