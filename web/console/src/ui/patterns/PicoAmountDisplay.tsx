/**
 * Formats integer pico/micro amounts with pure string decimal placement.
 * Zero `parseFloat`/`Number()` precision loss (DOC-13 §3.2, ADR-CAND-08).
 *
 * `value` is an integer string (optional leading `-`) in the given unit:
 * - `pico`: 10^12 pico-units per whole unit (12 fractional digits)
 * - `micro`: 10^6 micro-units per whole unit (6 fractional digits)
 */
export function formatPicoAmount(
  value: string | bigint,
  options: {
    unit?: 'pico' | 'micro';
    precision?: 'trim' | 'exact';
    groupSeparator?: string;
    decimalSeparator?: string;
  } = {},
): string {
  const {unit = 'pico', precision = 'trim', groupSeparator = ',', decimalSeparator = '.'} = options;
  const raw = typeof value === 'bigint' ? value.toString() : value.trim();
  if (!/^-?\d+$/.test(raw)) {
    throw new Error(`Invalid integer amount: ${raw}`);
  }
  const negative = raw.startsWith('-');
  const digits = (negative ? raw.slice(1) : raw).replace(/^0+(?=\d)/, '');
  const fractionDigits = unit === 'pico' ? 12 : 6;
  const padded = digits.padStart(fractionDigits + 1, '0');
  const whole = padded.slice(0, padded.length - fractionDigits) || '0';
  let fraction = padded.slice(padded.length - fractionDigits);
  if (precision === 'trim') {
    fraction = fraction.replace(/0+$/, '');
  }
  const groupedWhole = whole.replace(/\B(?=(\d{3})+(?!\d))/g, groupSeparator);
  const sign = negative && !/^0+$/.test(digits) ? '-' : '';
  return fraction ? `${sign}${groupedWhole}${decimalSeparator}${fraction}` : `${sign}${groupedWhole}`;
}

export function PicoAmountDisplay({
  value,
  unit = 'pico',
  precision,
  groupSeparator,
  decimalSeparator,
  label,
}: {
  value: string | bigint;
  unit?: 'pico' | 'micro';
  precision?: 'trim' | 'exact';
  groupSeparator?: string;
  decimalSeparator?: string;
  label?: string;
}) {
  return (
    <span className="tp-pico-amount" aria-label={label}>
      {formatPicoAmount(value, {unit, precision, groupSeparator, decimalSeparator})}
    </span>
  );
}
