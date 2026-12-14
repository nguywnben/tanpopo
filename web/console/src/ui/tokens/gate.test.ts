import {spawnSync} from 'node:child_process';
import {mkdirSync, mkdtempSync, readFileSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import path from 'node:path';
import {afterEach, describe, expect, it} from 'vitest';

const scriptPath = path.resolve(process.cwd(), 'scripts/check-tds-boundaries.mjs');
const contractText = readFileSync(
  path.resolve(process.cwd(), 'src/ui/tokens/tds-tokens.contract.json'),
  'utf8',
);

const fixtureRoots: string[] = [];

afterEach(() => {
  // Fixture dirs live in the OS temp dir; removal is best-effort in tests.
  void fixtureRoots;
});

function makeFixture(files: Record<string, string>): string {
  const root = mkdtempSync(path.join(tmpdir(), 'tds-gate-'));
  fixtureRoots.push(root);
  const src = path.join(root, 'src');
  mkdirSync(path.join(src, 'pages'), {recursive: true});
  mkdirSync(path.join(src, 'ui', 'tokens'), {recursive: true});
  writeFileSync(path.join(src, 'ui', 'tokens', 'tds-tokens.contract.json'), contractText);
  for (const [name, content] of Object.entries(files)) {
    writeFileSync(path.join(src, 'pages', name), content);
  }
  return root;
}

function runGate(root: string) {
  return spawnSync('node', [scriptPath, root], {encoding: 'utf8'});
}

describe('check-tds-boundaries.mjs negative cases (security review probes)', () => {
  it('fails closed on multiline, template-literal, concatenated, direct-adapter, and .js imports', () => {
    const root = makeFixture({
      'b.tsx': "import {Button} from\n  '@astryxdesign/core/Button';\nexport const x = Button;\n",
      'c.tsx': 'export const load = () => import(`@astryxdesign/core`);\n',
      'd.tsx': "export const load = () => import('@astryxdesign/' + 'core');\n",
      'e.tsx':
        "import {Button} from '../../ui/adapters/astryx/primitives-astryx';\nexport const x = Button;\n",
      'f.js': "import {Button} from '@astryxdesign/core/Button';\nexport const x = Button;\n",
    });
    const result = runGate(root);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('b.tsx');
    expect(result.stderr).toContain('c.tsx');
    expect(result.stderr).toContain('d.tsx');
    expect(result.stderr).toContain('e.tsx');
    expect(result.stderr).toContain('direct adapter import');
    expect(result.stderr).toContain('f.js');
  });

  it('passes a clean facade-only tree', () => {
    const root = makeFixture({
      'g.tsx':
        "import {Button} from '../../ui/primitives/index';\nexport const x = Button;\n",
    });
    const result = runGate(root);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain('tds-boundaries: OK');
  });

  it('still flags an @astryxdesign import hidden in the astryx-themes shim', () => {
    const root = makeFixture({});
    const src = path.join(root, 'src');
    writeFileSync(
      path.join(src, 'astryx-themes.ts'),
      "import {neutralTheme} from '@astryxdesign/theme-neutral';\nexport const themes = neutralTheme;\n",
    );
    const result = runGate(root);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('astryx-themes.ts');
  });
});
