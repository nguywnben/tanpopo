import {describe, expect, it} from 'vitest';
import {bindPath, evaluateVisibility, isValidRestrictedPath, parseRestrictedPath, setBinding} from './jsonPathBinding';

describe('parseRestrictedPath (CTV-SEC-06 fence)', () => {
  it('accepts the restricted grammar', () => {
    for (const path of ['$.name', '$.settings.name', '$.rows[0].name', '$.a.b.c.d.e.f.g.h', '$.items[999]']) {
      expect(parseRestrictedPath(path), path).not.toBeNull();
      expect(isValidRestrictedPath(path), path).toBe(true);
    }
  });

  it('rejects prototype pollution, descent, filters, and overflow', () => {
    for (const path of [
      '',
      '$',
      '$.a..b',
      '$..name',
      '$.settings[?(@.admin)]',
      '$.settings.__proto__',
      '$.settings.__proto__.polluted',
      '$.constructor',
      '$.a.constructor.prototype',
      '$.a.prototype',
      '$.a.b.c.d.e.f.g.h.i',
      '$.items[1000]',
      '$.items[*]',
      "$.a['b']",
      '$.a[0][1]',
    ]) {
      expect(parseRestrictedPath(path), path).toBeNull();
    }
  });
});

describe('bindPath own-key semantics', () => {
  const data = {settings: {name: 'Acme', enabled: true}, rows: [{id: 'r1'}, {id: 'r2'}]};

  it('resolves nested and indexed bindings', () => {
    expect(bindPath(data, '$.settings.name')).toBe('Acme');
    expect(bindPath(data, '$.rows[1].id')).toBe('r2');
  });

  it('never resolves absent, inherited, or denied steps', () => {
    expect(bindPath(data, '$.settings.missing')).toBeUndefined();
    expect(bindPath(data, '$.rows[9].id')).toBeUndefined();
    expect(bindPath(data, '$.settings.__proto__')).toBeUndefined();
    expect(bindPath(data, '$.toString')).toBeUndefined();
    const hostile = JSON.parse('{"__proto__":{"polluted":true}}') as unknown;
    expect(bindPath(hostile, '$.__proto__')).toBeUndefined();
    expect(({} as Record<string, unknown>)['polluted']).toBeUndefined();
  });

  it('setBinding clones instead of mutating the source', () => {
    const next = setBinding(data, '$.settings.name', 'Beta') as typeof data;
    expect(next.settings.name).toBe('Beta');
    expect(data.settings.name).toBe('Acme');
  });
});

describe('evaluateVisibility', () => {
  const data = {settings: {enabled: true, mode: 'auto'}};
  it('evaluates eq/neq against primitives with absent-binding rules', () => {
    expect(evaluateVisibility(undefined, data)).toBe(true);
    expect(evaluateVisibility({bind_path: '$.settings.enabled', operator: 'eq', equals_value: true}, data)).toBe(true);
    expect(evaluateVisibility({bind_path: '$.settings.enabled', operator: 'eq', equals_value: false}, data)).toBe(false);
    expect(evaluateVisibility({bind_path: '$.settings.mode', operator: 'neq', equals_value: 'manual'}, data)).toBe(true);
    expect(evaluateVisibility({bind_path: '$.settings.absent', operator: 'eq', equals_value: 'x'}, data)).toBe(false);
    expect(evaluateVisibility({bind_path: '$.settings.absent', operator: 'neq', equals_value: 'x'}, data)).toBe(true);
  });
});
