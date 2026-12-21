import {describe, expect, it} from 'vitest';
import {
  isUSDDecimalString,
  picoStrForDenominator,
  picosToUSDDecimal,
  usdDecimalToPicosPer1M,
  usdPer1MFromPico,
} from './pricingMoney';

// AC-017-01 client mirror: $0.0875 per 1M round-trips exactly.
describe('pricingMoney exact conversions', () => {
  it('parses canonical USD decimals into picos', () => {
    expect(usdDecimalToPicosPer1M('0.0875')).toBe('87500000000');
    expect(usdDecimalToPicosPer1M('3')).toBe('3000000000000');
    expect(usdDecimalToPicosPer1M('0')).toBe('0');
    expect(usdDecimalToPicosPer1M('1.400000000000')).toBe('1400000000000');
  });

  it('rejects scientific notation, signs, and excess precision', () => {
    for (const bad of ['1e-6', '-0.50', '01.5', '1.', '.5', '', '1.1234567890123']) {
      expect(isUSDDecimalString(bad)).toBe(false);
      expect(usdDecimalToPicosPer1M(bad)).toBeNull();
    }
  });

  it('formats picos back to exact USD decimals', () => {
    expect(picosToUSDDecimal('87500000000')).toBe('0.0875');
    expect(picosToUSDDecimal('3000000000000')).toBe('3');
    expect(picosToUSDDecimal('1')).toBe('0.000000000001');
    expect(picosToUSDDecimal('0')).toBe('0');
  });

  it('converts across denominators only when exact', () => {
    expect(picoStrForDenominator('0.0875', 1000000)).toBe('87500000000');
    expect(picoStrForDenominator('3', 1000)).toBe('3000000000');
    expect(picoStrForDenominator('3', 1)).toBe('3000000');
    // $0.0875 per 1M converts to an integral 87500 picos per token.
    expect(picoStrForDenominator('0.0875', 1)).toBe('87500');
    // Sub-pico-per-unit amounts have no exact representation.
    expect(picoStrForDenominator('0.000000000001', 1)).toBeNull();
    expect(usdPer1MFromPico('87500000000', 1000000)).toBe('0.0875');
    expect(usdPer1MFromPico('3000000', 1)).toBe('3');
    expect(usdPer1MFromPico('87500000001', 1000000)).toBe('0.087500000001');
  });
});
