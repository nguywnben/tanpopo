#!/usr/bin/env node
/**
 * TDS boundary gate (TP-IMP-0055, DOC-13 §4.1).
 *
 * Fails closed (exit 1) when:
 * 1. Any file outside `src/ui/adapters/astryx/**` imports/requires
 *    `@astryxdesign/*` or `astryx-themes` (TS/TSX/CSS specifiers).
 * 2. Any file under `src/pages/**`, `src/shell/**`, `src/ui/patterns/**`,
 *    or `src/ui/declarative/**` hardcodes raw `#hex`, `rgb(`, `hsl(`,
 *    `oklch(` colors, or Astryx `--color-*` variables instead of
 *    `--tp-*` semantic tokens.
 * 3. Any JSON descriptor under `src/` references `@astryxdesign/`
 *    (Astryx names must never leak into `tanpopo.ui.v1` descriptors).
 * 4. The Layer-1 token contract is missing, locks the visual identity,
 *    or carries a non-null locked visual value.
 */
import {existsSync, readFileSync, readdirSync, statSync} from 'node:fs';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const consoleRoot = path.resolve(scriptDir, '..');
const srcRoot = path.join(consoleRoot, 'src');
const adapterDir = path.join(srcRoot, 'ui', 'adapters', 'astryx');

const rawColorRe = /#[0-9a-fA-F]{3,8}\b|\b(?:rgb|hsl|oklch)\(|--color-[a-z0-9-]+/;
const gatedDirs = ['pages', 'shell', path.join('ui', 'patterns'), path.join('ui', 'declarative')];

function walk(dir, out = []) {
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

function importSpecifiers(text) {
  const specs = [];
  const patterns = [
    /\bfrom\s*['"]([^'"]+)['"]/g,
    /\bimport\s*['"]([^'"]+)['"]/g,
    /\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
    /\brequire\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
    /@import\s+(?:url\(\s*)?['"]([^'"]+)['"]/g,
  ];
  for (const re of patterns) {
    for (const match of text.matchAll(re)) {
      specs.push({specifier: match[1], index: match.index});
    }
  }
  return specs;
}

function lineOf(text, index) {
  return text.slice(0, index).split('\n').length;
}

const violations = [];

if (!existsSync(srcRoot)) {
  console.error(`tds-boundaries: console src not found at ${srcRoot}`);
  process.exit(2);
}

for (const file of walk(srcRoot)) {
  const rel = path.relative(consoleRoot, file);
  const inAdapter = file.startsWith(adapterDir + path.sep);
  const ext = path.extname(file);
  if (!['.ts', '.tsx', '.css', '.json'].includes(ext)) continue;
  const text = readFileSync(file, 'utf8');

  if (ext === '.json') {
    if (!inAdapter && text.includes('@astryxdesign/')) {
      violations.push(`${rel}: Astryx package reference in JSON descriptor (tanpopo.ui.v1 leakage)`);
    }
    continue;
  }

  // The historical src/astryx-themes.ts shim re-exports the adapter
  // module for the locked W5B-BOUNDARY validator rule; it contains no
  // @astryxdesign/* import itself and is the sole exempt path.
  const isThemeShim = rel === path.join('src', 'astryx-themes.ts');
  if (!inAdapter && !isThemeShim) {
    for (const {specifier, index} of importSpecifiers(text)) {
      if (specifier.startsWith('@astryxdesign/') || specifier.includes('astryx-themes')) {
        violations.push(
          `${rel}:${lineOf(text, index)}: quarantined import '${specifier}' outside ui/adapters/astryx/`,
        );
      }
    }
  }

  const gated = gatedDirs.some(dir => file.startsWith(path.join(srcRoot, dir) + path.sep));
  if (gated) {
    const lines = text.split('\n');
    lines.forEach((line, idx) => {
      if (rawColorRe.test(line)) {
        violations.push(`${rel}:${idx + 1}: raw color or Astryx --color-* variable; use --tp-* tokens`);
      }
    });
  }
}

// Layer-1 token contract lock assertions.
const contractPath = path.join(srcRoot, 'ui', 'tokens', 'tds-tokens.contract.json');
if (!existsSync(contractPath)) {
  violations.push('src/ui/tokens/tds-tokens.contract.json: missing Layer-1 token contract');
} else {
  const contract = JSON.parse(readFileSync(contractPath, 'utf8'));
  if (contract.visual_identity_locked !== false) {
    violations.push('src/ui/tokens/tds-tokens.contract.json: visual_identity_locked must be false until W5B');
  }
  const stack = [contract.token_roles ?? {}];
  while (stack.length > 0) {
    const current = stack.pop();
    for (const value of Object.values(current ?? {})) {
      if (Array.isArray(value)) {
        for (const item of value) {
          if (item && typeof item === 'object') {
            if ('locked_visual_value' in item && item.locked_visual_value !== null) {
              violations.push(`src/ui/tokens/tds-tokens.contract.json: locked_visual_value must be null (${item.css_var ?? 'unknown'})`);
            }
            if ('locked_font_family' in item && item.locked_font_family !== null) {
              violations.push(`src/ui/tokens/tds-tokens.contract.json: locked_font_family must be null (${item.css_var ?? 'unknown'})`);
            }
          }
        }
      }
    }
  }
}

if (violations.length > 0) {
  console.error(`tds-boundaries: ${violations.length} violation(s)`);
  for (const violation of violations) console.error(`  ${violation}`);
  process.exit(1);
}

console.log('tds-boundaries: OK (Astryx quarantined in ui/adapters/astryx/, --tp-* tokens only)');
