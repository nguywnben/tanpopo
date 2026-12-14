#!/usr/bin/env node
/**
 * TDS boundary gate (TP-IMP-0055, DOC-13 §4.1).
 *
 * Fails closed (exit 1) when:
 * 1. Any file outside `src/ui/adapters/astryx/**` imports/requires
 *    `@astryxdesign/*` or `astryx-themes`. JS/TS specifiers are parsed
 *    with the TypeScript AST (multiline, template-literal, and
 *    concatenated specifiers included); CSS `@import` specifiers are
 *    scanned textually. The historical `src/astryx-themes.ts` shim is
 *    exempt only for the `astryx-themes` specifier check — an
 *    `@astryxdesign/*` specifier inside it still fails.
 * 2. Any file under `src/pages/**`, `src/shell/**`, `src/ui/patterns/**`,
 *    or `src/ui/declarative/**` imports `ui/adapters/astryx/**`
 *    directly (Layer 3 and composition roots wire the adapter instead),
 *    or hardcodes raw `#hex`, `rgb(`, `hsl(`, `oklch(` colors, or
 *    Astryx `--color-*` variables instead of `--tp-*` semantic tokens.
 * 3. Any JSON descriptor under `src/` references `@astryxdesign/`
 *    (Astryx names must never leak into `tanpopo.ui.v1` descriptors).
 * 4. The Layer-1 token contract is missing, locks the visual identity,
 *    or carries a non-null locked visual value.
 *
 * Usage: node scripts/check-tds-boundaries.mjs [consoleRoot]
 * The optional root argument exists for gate self-tests.
 */
import {existsSync, readFileSync, readdirSync, statSync} from 'node:fs';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import ts from 'typescript';

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const consoleRoot = process.argv[2] ? path.resolve(process.argv[2]) : path.resolve(scriptDir, '..');
const srcRoot = path.join(consoleRoot, 'src');
const adapterDir = path.join(srcRoot, 'ui', 'adapters', 'astryx');

const rawColorRe = /#[0-9a-fA-F]{3,8}\b|\b(?:rgb|hsl|oklch)\(|--color-[a-z0-9-]+/;
const gatedDirs = ['pages', 'shell', path.join('ui', 'patterns'), path.join('ui', 'declarative')];
const scannedExts = new Set(['.ts', '.tsx', '.js', '.jsx', '.mts', '.mjs', '.cts', '.cjs', '.css', '.json']);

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

function scriptKindFor(file) {
  const ext = path.extname(file);
  if (ext === '.tsx' || ext === '.jsx') return ts.ScriptKind.TSX;
  if (ext === '.ts' || ext === '.mts' || ext === '.cts') return ts.ScriptKind.TS;
  return ts.ScriptKind.JS;
}

/** Resolve a statically-known string expression (literal, template, concatenation). */
function resolveString(node) {
  if (!node) return '';
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (ts.isTemplateExpression(node)) {
    let out = node.head.text;
    for (const span of node.templateSpans) {
      out += resolveString(span.expression) + span.literal.text;
    }
    return out;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    return resolveString(node.left) + resolveString(node.right);
  }
  if (ts.isParenthesizedExpression(node)) return resolveString(node.expression);
  return '';
}

/** Collect module specifiers + node positions via the TypeScript AST. */
function astSpecifiers(file, text) {
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, scriptKindFor(file));
  const specs = [];
  const visit = node => {
    if ((ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) && node.moduleSpecifier) {
      specs.push({specifier: resolveString(node.moduleSpecifier), pos: node.moduleSpecifier.getStart(source)});
    } else if (ts.isCallExpression(node)) {
      const isImportCall = node.expression.kind === ts.SyntaxKind.ImportKeyword;
      const isRequireCall = ts.isIdentifier(node.expression) && node.expression.text === 'require';
      if ((isImportCall || isRequireCall) && node.arguments.length > 0) {
        specs.push({specifier: resolveString(node.arguments[0]), pos: node.arguments[0].getStart(source)});
      }
    } else if (ts.isImportTypeNode(node)) {
      specs.push({specifier: resolveString(node.argument), pos: node.getStart(source)});
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return specs;
}

function cssSpecifiers(text) {
  const specs = [];
  const re = /@import\s+(?:url\(\s*)?['"]([^'"]+)['"]/g;
  for (const match of text.matchAll(re)) {
    specs.push({specifier: match[1], pos: match.index});
  }
  return specs;
}

function lineOf(text, index) {
  return text.slice(0, index).split('\n').length;
}

function resolvesIntoAdapter(specifier, file) {
  if (specifier.includes('ui/adapters/astryx')) return true;
  if (!specifier.startsWith('.')) return false;
  const resolved = path.resolve(path.dirname(file), specifier);
  return resolved === adapterDir || resolved.startsWith(adapterDir + path.sep);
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
  if (!scannedExts.has(ext)) continue;
  const text = readFileSync(file, 'utf8');

  if (ext === '.json') {
    if (!inAdapter && text.includes('@astryxdesign/')) {
      violations.push(`${rel}: Astryx package reference in JSON descriptor (tanpopo.ui.v1 leakage)`);
    }
    continue;
  }

  const gated = gatedDirs.some(dir => file.startsWith(path.join(srcRoot, dir) + path.sep));
  // The historical src/astryx-themes.ts shim re-exports the adapter
  // module for the locked W5B-BOUNDARY validator rule. It is exempt
  // only from the `astryx-themes` specifier check; an `@astryxdesign/*`
  // specifier inside it still fails closed.
  const isThemeShim = rel === path.join('src', 'astryx-themes.ts');

  if (!inAdapter) {
    const specs = ext === '.css' ? cssSpecifiers(text) : astSpecifiers(file, text);
    for (const {specifier, pos} of specs) {
      if (specifier.startsWith('@astryxdesign/')) {
        violations.push(
          `${rel}:${lineOf(text, pos)}: quarantined import '${specifier}' outside ui/adapters/astryx/`,
        );
        continue;
      }
      if (!isThemeShim && specifier.includes('astryx-themes')) {
        violations.push(
          `${rel}:${lineOf(text, pos)}: quarantined import '${specifier}' outside ui/adapters/astryx/`,
        );
        continue;
      }
      if (gated && resolvesIntoAdapter(specifier, file)) {
        violations.push(
          `${rel}:${lineOf(text, pos)}: direct adapter import '${specifier}' from gated dir; consume Layers 1-3 instead`,
        );
      }
    }
  }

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
