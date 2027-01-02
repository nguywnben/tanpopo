// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

import {spawnSync} from 'node:child_process';
import {mkdirSync, mkdtempSync, readdirSync, readFileSync, statSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import path from 'node:path';
import {describe, expect, it} from 'vitest';

// TP-IMP-0058 (Wave W0 exit gate): TDS boundary audit. Fixture specifiers
// are assembled by concatenation so this test file itself stays clean
// under the boundary gates' literal scans.
const ASTRYX = '@astryx' + 'design';
const ASTRYX_PKG = ASTRYX + '/';

const scriptPath = path.resolve(process.cwd(), 'scripts/check-tds-boundaries.mjs');
const contractText = readFileSync(
  path.resolve(process.cwd(), 'src/ui/tokens/tds-tokens.contract.json'),
  'utf8',
);

function makeFixture(files: Record<string, string>): string {
  const root = mkdtempSync(path.join(tmpdir(), 'tds-w0gate-'));
  const src = path.join(root, 'src');
  mkdirSync(path.join(src, 'ui', 'tokens'), {recursive: true});
  writeFileSync(path.join(src, 'ui', 'tokens', 'tds-tokens.contract.json'), contractText);
  for (const [rel, content] of Object.entries(files)) {
    const full = path.join(src, rel);
    mkdirSync(path.dirname(full), {recursive: true});
    writeFileSync(full, content);
  }
  return root;
}

function runGate(root?: string) {
  const args = root ? [scriptPath, root] : [scriptPath];
  return spawnSync('node', args, {encoding: 'utf8'});
}

function walk(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const full = path.join(dir, entry);
    if (statSync(full).isDirectory()) {
      walk(full, out);
    } else {
      out.push(full);
    }
  }
  return out;
}

describe('TP-IMP-0058 TDS boundary audit (Wave W0 exit)', () => {
  it('passes the real console tree with zero quarantined specifiers outside the adapter', () => {
    const result = runGate();
    expect(result.status, result.stderr).toBe(0);
    expect(result.stdout).toContain('tds-boundaries: OK');

    // Independent specifier scan (not the gate script): any quoted
    // module specifier naming the quarantined packages outside
    // ui/adapters/astryx/** fails here even if the gate regresses.
    const srcRoot = path.resolve(process.cwd(), 'src');
    const adapterDir = path.join(srcRoot, 'ui', 'adapters', 'astryx');
    const specifierRe = new RegExp(
      `(?:from\\s+|import\\s*\\(?\\s*|require\\s*\\(\\s*|@import\\s+(?:url\\(\\s*)?)['"\`]${ASTRYX_PKG}`,
    );
    const offenders: string[] = [];
    for (const file of walk(srcRoot)) {
      if (file.startsWith(adapterDir + path.sep)) continue;
      if (!/\.(ts|tsx|js|jsx|mts|mjs|cts|cjs|css)$/.test(file)) continue;
      const text = readFileSync(file, 'utf8');
      if (specifierRe.test(text)) {
        offenders.push(path.relative(srcRoot, file));
      }
    }
    expect(offenders).toEqual([]);
  });

  it('fails closed on a misplaced CSS @import outside the adapter', () => {
    const root = makeFixture({
      'pages/w0gate.css': `@import '${ASTRYX_PKG}core/theme.css';\n`,
    });
    const result = runGate(root);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('w0gate.css');
  });

  it('fails closed on Astryx leakage into a JSON descriptor outside the adapter', () => {
    const root = makeFixture({
      'ui/descriptor.json': JSON.stringify({component: `${ASTRYX_PKG}core/Button`}),
    });
    const result = runGate(root);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('descriptor.json');
  });

  it('fails closed on a misplaced import under ui/primitives (non-gated, non-adapter)', () => {
    const root = makeFixture({
      'ui/primitives/w0gate.tsx': `import {Button} from '${ASTRYX_PKG}core/Button';\nexport const x = Button;\n`,
    });
    const result = runGate(root);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('w0gate.tsx');
  });

  it('fails closed on raw colors in a gated directory', () => {
    const root = makeFixture({
      'pages/w0gate.tsx': `export const style = {color: '#a1b2c3', background: 'var(--color-surface)'};\n`,
    });
    const result = runGate(root);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('w0gate.tsx');
    expect(result.stderr).toContain('raw color');
  });

  it('passes when the quarantined import stays inside the adapter', () => {
    const root = makeFixture({
      'ui/adapters/astryx/w0gate.ts': `import {Button} from '${ASTRYX_PKG}core/Button';\nexport const x = Button;\n`,
      'ui/primitives/w0gate.tsx': `export const y = 1;\n`,
    });
    const result = runGate(root);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain('tds-boundaries: OK');
  });
});
