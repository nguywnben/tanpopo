import enCatalog from './locales/en.json';
import type {LocaleCode} from './locales';

export type MessageCatalog = Record<string, string>;
export type TranslationVars = Record<string, string | number | undefined>;

const enMessages: MessageCatalog = enCatalog;
const loadedCatalogs = new Map<LocaleCode, MessageCatalog>([['en', enMessages]]);

const localeLoaders: Record<Exclude<LocaleCode, 'en'>, () => Promise<{default: MessageCatalog}>> = {
  'zh-Hans': () => import('./locales/zh-Hans.json'),
  'zh-Hant': () => import('./locales/zh-Hant.json'),
  de: () => import('./locales/de.json'),
  es: () => import('./locales/es.json'),
  fr: () => import('./locales/fr.json'),
  id: () => import('./locales/id.json'),
  it: () => import('./locales/it.json'),
  ja: () => import('./locales/ja.json'),
  ko: () => import('./locales/ko.json'),
  pt: () => import('./locales/pt.json'),
  ru: () => import('./locales/ru.json'),
  th: () => import('./locales/th.json'),
  tr: () => import('./locales/tr.json'),
  vi: () => import('./locales/vi.json'),
};

export function getEnglishCatalog(): MessageCatalog {
  return enMessages;
}

export function getLoadedCatalog(locale: LocaleCode): MessageCatalog {
  return loadedCatalogs.get(locale) ?? enMessages;
}

export async function preloadLocale(locale: LocaleCode): Promise<MessageCatalog> {
  const cached = loadedCatalogs.get(locale);
  if (cached) return cached;
  if (locale === 'en') return enMessages;
  const mod = await localeLoaders[locale]();
  const catalog = mod.default;
  loadedCatalogs.set(locale, catalog);
  return catalog;
}

export function interpolateMessage(template: string, vars?: TranslationVars): string {
  if (!vars) return template;
  return template.replace(/\{\{(\w+)\}\}/g, (match, key: string) => {
    const value = vars[key];
    return value === undefined ? match : String(value);
  });
}

export function translateWithCatalog(
  catalog: MessageCatalog,
  key: string,
  vars?: TranslationVars,
): string {
  const raw = catalog[key] ?? enMessages[key] ?? key;
  return interpolateMessage(raw, vars);
}

export function formatLocalizedNumber(
  locale: LocaleCode,
  value: number,
  options?: Intl.NumberFormatOptions,
): string {
  try {
    return new Intl.NumberFormat(locale, options).format(value);
  } catch {
    return value.toLocaleString('en-US');
  }
}

export function formatLocalizedPercent(locale: LocaleCode, ratio: number, fractionDigits = 2): string {
  try {
    return new Intl.NumberFormat(locale, {
      style: 'percent',
      minimumFractionDigits: fractionDigits,
      maximumFractionDigits: fractionDigits,
    }).format(ratio);
  } catch {
    return `${(ratio * 100).toFixed(fractionDigits)}%`;
  }
}

export function formatLocalizedDateTime(
  locale: LocaleCode,
  input: string | number | Date,
  options?: Intl.DateTimeFormatOptions,
  timeZone?: string,
): string {
  const date = input instanceof Date ? input : new Date(input);
  if (Number.isNaN(date.getTime())) return String(input);
  try {
    return new Intl.DateTimeFormat(
      locale,
      {...(options ?? {dateStyle: 'medium', timeStyle: 'medium'}), ...(timeZone ? {timeZone} : {})},
    ).format(date);
  } catch {
    return date.toLocaleString();
  }
}

export function formatLocalizedTime(locale: LocaleCode, input: string | number | Date, timeZone?: string): string {
  const date = input instanceof Date ? input : new Date(input);
  if (Number.isNaN(date.getTime())) return String(input);
  try {
    return new Intl.DateTimeFormat(locale, {timeStyle: 'medium', ...(timeZone ? {timeZone} : {})}).format(date);
  } catch {
    return date.toLocaleTimeString();
  }
}

/**
 * PG-003 (FEAT-122): exhaustive enum categories rendered through
 * `tEnum(category, value)`. The `state` category resolves through the
 * shared `state.*` catalog keys (same table `formatOperationalState`
 * uses); every other category resolves through `enum.<category>.<value>`.
 */
export const ENUM_CATEGORIES = [
  'state',
  'memberKind',
  'tokenKind',
  'executionTier',
  'scopeTier',
  'dataRegion',
  'precedenceLayer',
  'zeroCostPosture',
  'pricingDimension',
  'modalityTier',
  'notificationChannel',
  'guardrailKind',
  'alertCode',
] as const;

export type EnumCategory = (typeof ENUM_CATEGORIES)[number];

/** Canonical OpenAPI value sets per category (catalog-coverage tested). */
export const ENUM_CATEGORY_VALUES: Record<Exclude<EnumCategory, 'state'>, readonly string[]> = {
  memberKind: ['HUMAN', 'SERVICE_ACCOUNT'],
  tokenKind: ['PAT', 'SAK'],
  executionTier: ['declarative', 'sandboxed_wasm', 'isolated_sidecar'],
  scopeTier: ['INSTANCE', 'ORGANIZATION', 'PROJECT', 'ENVIRONMENT', 'VIRTUAL_KEY'],
  dataRegion: ['EU', 'US', 'APAC', 'ON_PREM'],
  precedenceLayer: ['STICKY_ENTERPRISE_OVERRIDE', 'LIVE_PROVIDER_DISCOVERY', 'SIGNED_MODEL_PACK', 'CUSTOM_ADMIN_BASELINE'],
  zeroCostPosture: ['SELF_HOSTED_ZERO_COST', 'COMMERCIAL_ZERO_RATE'],
  pricingDimension: [
    'INPUT_TOKEN', 'OUTPUT_TOKEN', 'CACHE_READ_5M', 'CACHE_READ_1H', 'CACHE_WRITE',
    'CACHE_WRITE_5M', 'CACHE_WRITE_1H', 'REASONING_TOKEN', 'AUDIO_IN_MS', 'AUDIO_OUT_MS',
    'IMAGE_COUNT', 'IMAGE_MPX', 'VIDEO_MS', 'OCR_PAGE', 'TTS_UTF8_CHAR',
    'SEARCH_GROUNDING_QUERY', 'RERANK_SEARCH', 'MCP_TOOL_CALL',
  ],
  modalityTier: ['STANDARD', 'BATCH', 'PRIORITY', 'FLEX', 'PROVISIONED_PTU'],
  notificationChannel: ['in_app', 'email', 'telegram', 'webhook'],
  guardrailKind: ['ONNX_GLINER_SIDECAR', 'NEMO_SIDECAR', 'BEDROCK', 'AZURE_AI_SHIELD', 'MODEL_ARMOR', 'LAKERA'],
  alertCode: [
    'ALT-GATEWAY-BURN', 'ALT-LATENCY-SLO', 'ALT-REVOCATION-LAG', 'ALT-AUDIT-TAMPER',
    'ALT-PLUGIN-TRAP', 'ALT-BUDGET-80', 'ALT-OAUTH-EXPIRY', 'ALT-UNMETERED-SPEND',
  ],
};

export function enumCatalogKey(category: EnumCategory, value: string): string {
  return category === 'state' ? `state.${value.toUpperCase()}` : `enum.${category}.${value}`;
}

function humanizeEnumValue(value: string): string {
  return value
    .replaceAll('_', ' ')
    .replaceAll('-', ' ')
    .toLowerCase()
    .replace(/(^|\s)\S/g, match => match.toUpperCase());
}

/**
 * Translate a DTO enum value (PG-003). Falls back to the canonical
 * English catalog, then to a humanized label for values newer than
 * the shipped catalogs — never renders the raw wire value.
 */
export function translateEnumWithCatalog(
  catalog: MessageCatalog,
  category: EnumCategory,
  value: string,
): string {
  const key = enumCatalogKey(category, value);
  const raw = catalog[key] ?? enMessages[key];
  if (raw !== undefined) return raw;
  return humanizeEnumValue(value);
}

/**
 * Translate a canonical error code (FND-017). Returns `null` when the
 * code has no shipped localization so callers can fall back to a
 * generic localized message instead of leaking the raw code.
 */
export function translateErrorCodeWithCatalog(
  catalog: MessageCatalog,
  code: string,
): string | null {
  const key = `errorCode.${code}`;
  return catalog[key] ?? enMessages[key] ?? null;
}

/**
 * Formats integer micro-USD amounts with exact BigInt precision (zero floating-point
 * rounding) while applying locale-appropriate thousands and decimal separators.
 */
export function formatLocalizedMicroUSD(locale: LocaleCode, value: number, unavailableLabel = 'Unavailable'): string {
  if (!Number.isSafeInteger(value)) return unavailableLabel;
  const amount = BigInt(value);
  const sign = amount < 0n ? '-' : '';
  const abs = amount < 0n ? -amount : amount;
  const whole = abs / 1_000_000n;
  const fraction = String(abs % 1_000_000n).padStart(6, '0');

  let decimalSep = '.';
  let wholeFormatted = whole.toLocaleString('en-US');
  try {
    const parts = new Intl.NumberFormat(locale).formatToParts(1234.5);
    decimalSep = parts.find(part => part.type === 'decimal')?.value ?? '.';
    wholeFormatted = new Intl.NumberFormat(locale).format(whole);
  } catch {
    // Keep US fallback separators.
  }
  return `${sign}$${wholeFormatted}${decimalSep}${fraction}`;
}
