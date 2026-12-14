import {render, screen} from '@testing-library/react';
import {describe, expect, it} from 'vitest';
import {PicoAmountDisplay, diffLines, escapeInvisibleCharacters, formatPicoAmount} from './index';

describe('formatPicoAmount (string/BigInt decimal placement, zero float loss)', () => {
  it('places the pico decimal point by string slicing', () => {
    expect(formatPicoAmount('1000000000000')).toBe('1');
    expect(formatPicoAmount('1500000000000')).toBe('1.5');
    expect(formatPicoAmount('1')).toBe('0.000000000001');
    expect(formatPicoAmount('123456789012345678')).toBe('123,456.789012345678');
  });

  it('keeps exact precision on request and honors micro units', () => {
    expect(formatPicoAmount('1500000000000', {precision: 'exact'})).toBe('1.500000000000');
    expect(formatPicoAmount('1500000', {unit: 'micro'})).toBe('1.5');
    expect(formatPicoAmount(2500000000000n)).toBe('2.5');
  });

  it('handles zero and negatives without float artifacts', () => {
    expect(formatPicoAmount('0')).toBe('0');
    expect(formatPicoAmount('-500000000000')).toBe('-0.5');
    expect(() => formatPicoAmount('1.5')).toThrow(/Invalid integer amount/);
  });

  it('renders tabular-nums mono output', () => {
    render(<PicoAmountDisplay value="1234567890123" />);
    expect(screen.getByText('1.234567890123')).toBeInTheDocument();
  });
});

describe('diffLines (WhatIfDiffViewer)', () => {
  it('classifies context, removed, and added lines via LCS', () => {
    const {beforeLines, afterLines} = diffLines('a\nb\nc', 'a\nx\nc');
    expect(beforeLines).toEqual([
      {kind: 'context', text: 'a'},
      {kind: 'removed', text: 'b'},
      {kind: 'context', text: 'c'},
    ]);
    expect(afterLines).toEqual([
      {kind: 'context', text: 'a'},
      {kind: 'added', text: 'x'},
      {kind: 'context', text: 'c'},
    ]);
  });

  it('caps oversized payloads and reports truncation', () => {
    const big = Array.from({length: 500}, (_, i) => `line-${i}`).join('\n');
    const result = diffLines(big, 'short');
    expect(result.truncated).toBe(true);
    expect(result.beforeLines.length).toBeLessThanOrEqual(400);
  });
});

describe('escapeInvisibleCharacters', () => {
  it('makes tag characters and bidi overrides explicit', () => {
    expect(escapeInvisibleCharacters('a\u{E0041}b')).toBe('a[U+E0041]b');
    expect(escapeInvisibleCharacters('x\u202Ey')).toBe('x[U+202E]y');
    expect(escapeInvisibleCharacters('plain')).toBe('plain');
  });
});
