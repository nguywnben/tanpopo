import {readFileSync, readdirSync, existsSync, mkdtempSync, mkdirSync, writeFileSync, rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {dirname, join, relative, resolve} from 'node:path';
import {fileURLToPath} from 'node:url';

const REQUIRED_LOCALES = [
  'zh-Hans',
  'zh-Hant',
  'de',
  'en',
  'es',
  'fr',
  'id',
  'it',
  'ja',
  'ko',
  'pt',
  'ru',
  'th',
  'tr',
  'vi',
];

const consoleRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const repoRoot = resolve(consoleRoot, '..', '..');
const webLocalesDir = join(consoleRoot, 'src', 'i18n', 'locales');
const goLocalesDir = join(repoRoot, 'internal', 'pkg', 'i18n', 'locales');
const guidesDir = join(repoRoot, 'docs', 'guides');

const onlyEn = process.argv.includes('--en-only');
const webOnly = process.argv.includes('--web-only');
const selfTest = process.argv.includes('--self-test');
const targetLocales = onlyEn ? ['en'] : REQUIRED_LOCALES;

const errors = [];

function extractPlaceholders(str) {
  return [...new Set([...str.matchAll(/\{\{(\w+)\}\}/g)].map(m => m[1]))].sort();
}

function walkFiles(dir, out = []) {
  for (const entry of readdirSync(dir, {withFileTypes: true})) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      walkFiles(full, out);
    } else if (/\.(ts|tsx)$/.test(entry.name) && !entry.name.endsWith('.test.ts') && !entry.name.endsWith('.test.tsx')) {
      out.push(full);
    }
  }
  return out;
}

function checkCatalogSet(label, dir) {
  const enPath = join(dir, 'en.json');
  if (!existsSync(enPath)) {
    errors.push(`[${label}] Missing canonical en.json at ${enPath}`);
    return null;
  }
  const en = JSON.parse(readFileSync(enPath, 'utf8'));
  const enKeys = Object.keys(en).sort();
  if (enKeys.length === 0) {
    errors.push(`[${label}] en.json is empty`);
    return null;
  }
  for (const key of enKeys) {
    if (typeof en[key] !== 'string' || en[key].trim() === '') {
      errors.push(`[${label}] en.json key "${key}" is empty or not a string`);
    }
  }

  for (const loc of targetLocales) {
    const filePath = join(dir, `${loc}.json`);
    if (!existsSync(filePath)) {
      errors.push(`[${label}] Missing locale catalog: ${loc}.json`);
      continue;
    }
    let data;
    try {
      data = JSON.parse(readFileSync(filePath, 'utf8'));
    } catch (err) {
      errors.push(`[${label}] Invalid JSON in ${loc}.json: ${err.message}`);
      continue;
    }
    const keys = Object.keys(data).sort();
    const keySet = new Set(keys);
    const enSet = new Set(enKeys);

    const missing = enKeys.filter(k => !keySet.has(k));
    const extra = keys.filter(k => !enSet.has(k));
    if (missing.length > 0) {
      errors.push(`[${label}] ${loc}.json missing ${missing.length} key(s): ${missing.slice(0, 8).join(', ')}`);
    }
    if (extra.length > 0) {
      errors.push(`[${label}] ${loc}.json has ${extra.length} extra key(s): ${extra.slice(0, 8).join(', ')}`);
    }

    for (const key of enKeys) {
      if (!keySet.has(key)) continue;
      const val = data[key];
      if (typeof val !== 'string' || val.trim() === '') {
        errors.push(`[${label}] ${loc}.json key "${key}" is empty or not a string`);
        continue;
      }
      const expectedVars = extractPlaceholders(en[key]);
      const actualVars = extractPlaceholders(val);
      if (expectedVars.join(',') !== actualVars.join(',')) {
        errors.push(
          `[${label}] ${loc}.json key "${key}" placeholder mismatch: expected [${expectedVars.join(', ')}], got [${actualVars.join(', ')}]`,
        );
      }
    }
  }
  return en;
}

// ---------------------------------------------------------------------------
// PG-003 TypeScript-AST gate (DOC-13 §7, AC-122-02):
//   (b) 0 hardcoded user-facing JSX text literals outside locales/*.json
//   (c) 0 direct JSX interpolation of enum-typed DTO properties without
//       tEnum(...) / tErrorCode(...) / formatOperationalState(...)
// Diagnostics carry exact file:line:column.
// ---------------------------------------------------------------------------

const ALLOWED_WRAPPER_CALLEES = new Set([
  't',
  'tEnum',
  'tErrorCode',
  'translateRuntime',
  'translateEnumRuntime',
  'formatOperationalState',
  'formatLabel',
]);

function calleeName(expr, sf) {
  return expr.expression.getText(sf).split('.').pop();
}

function isAllowedWrapper(name) {
  return ALLOWED_WRAPPER_CALLEES.has(name) || name.startsWith('format');
}

async function loadTypescript() {
  try {
    const mod = await import('typescript');
    return mod.default ?? mod;
  } catch (err) {
    errors.push(`[ast-gate] typescript compiler API unavailable (run npm ci --ignore-scripts): ${err.message}`);
    return null;
  }
}

function buildProgram(ts, files) {
  return ts.createProgram(files, {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler,
    jsx: ts.JsxEmit.ReactJSX,
    strict: true,
    skipLibCheck: true,
    noEmit: true,
    esModuleInterop: true,
    resolveJsonModule: true,
    isolatedModules: true,
    allowImportingTsExtensions: true,
  });
}

function isEnumLikeType(ts, type) {
  if (!type) return false;
  const parts = type.isUnion() ? type.types : [type];
  if (parts.length < 2) return false;
  return parts.every(p => (p.flags & ts.TypeFlags.StringLiteral) || (p.flags & ts.TypeFlags.EnumLiteral));
}

function isDtoTyped(ts, checker, node) {
  let cur = node;
  while (ts.isPropertyAccessExpression(cur) || ts.isElementAccessExpression(cur)) cur = cur.expression;
  if (!ts.isIdentifier(cur)) return false;
  const sym = checker.getTypeAtLocation(cur).getSymbol();
  const decls = sym?.getDeclarations() ?? [];
  return decls.some(d => d.getSourceFile()?.fileName?.includes('api/generated'));
}

function runAstGate(ts, files, webEn) {
  const program = buildProgram(ts, files);
  const checker = program.getTypeChecker();
  const usedKeys = new Set();
  let enumHits = 0;
  let textHits = 0;

  const checkRenderedExpr = (expr, node, sf, rel) => {
    if (ts.isCallExpression(expr)) {
      if (isAllowedWrapper(calleeName(expr, sf))) return;
      for (const arg of expr.arguments) checkRenderedExpr(arg, node, sf, rel);
      return;
    }
    if (ts.isTemplateExpression(expr)) {
      for (const span of expr.templateSpans) checkRenderedExpr(span.expression, node, sf, rel);
      return;
    }
    if (ts.isParenthesizedExpression(expr)) {
      checkRenderedExpr(expr.expression, node, sf, rel);
      return;
    }
    if (ts.isConditionalExpression(expr)) {
      checkRenderedExpr(expr.whenTrue, node, sf, rel);
      checkRenderedExpr(expr.whenFalse, node, sf, rel);
      return;
    }
    if (ts.isBinaryExpression(expr)) {
      checkRenderedExpr(expr.left, node, sf, rel);
      checkRenderedExpr(expr.right, node, sf, rel);
      return;
    }
    if (ts.isPropertyAccessExpression(expr) || ts.isElementAccessExpression(expr) || ts.isIdentifier(expr)) {
      const ty = checker.getTypeAtLocation(expr);
      if (isEnumLikeType(ts, ty) && (isDtoTyped(ts, checker, expr) || ts.isPropertyAccessExpression(expr))) {
        const lc = sf.getLineAndCharacterOfPosition(node.getStart(sf));
        errors.push(
          `[ast-gate:enum] ${rel}:${lc.line + 1}:${lc.character + 1} raw DTO enum interpolation {${expr.getText(sf)}} — route through tEnum(...)`,
        );
        enumHits++;
      }
    }
  };

  for (const file of files) {
    const sf = program.getSourceFile(file);
    if (!sf) continue;
    const rel = relative(consoleRoot, file);
    const visit = (node) => {
      if (node.kind === ts.SyntaxKind.JsxText) {
        const text = node.getText(sf).trim();
        if (/[A-Za-z]{2,}/.test(text)) {
          const lc = sf.getLineAndCharacterOfPosition(node.getStart(sf));
          errors.push(
            `[ast-gate:text] ${rel}:${lc.line + 1}:${lc.character + 1} hardcoded JSX text ${JSON.stringify(text.slice(0, 60))} — move copy to src/i18n/locales/*.json`,
          );
          textHits++;
        }
      }
      if (node.kind === ts.SyntaxKind.JsxExpression && node.expression) {
        const parent = node.parent;
        const inChildPosition = ts.isJsxElement(parent) || ts.isJsxFragment(parent);
        if (inChildPosition) checkRenderedExpr(node.expression, node, sf, rel);
      }
      if (ts.isCallExpression(node)) {
        const name = calleeName(node, sf);
        if ((name === 't' || name === 'translateRuntime') && node.arguments.length > 0) {
          const arg = node.arguments[0];
          if (ts.isStringLiteral(arg) || ts.isNoSubstitutionTemplateLiteral(arg)) usedKeys.add(arg.text);
        }
      }
      if (ts.isPropertyAssignment(node) && node.initializer && ts.isStringLiteral(node.initializer)) {
        const propName = node.name.getText(sf);
        if (propName === 'labelKey' || propName === 'titleKey' || propName === 'sectionKey') {
          usedKeys.add(node.initializer.text);
        }
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }

  if (webEn) {
    for (const key of usedKeys) {
      if (!(key in webEn)) {
        errors.push(`[web-usage] Key "${key}" referenced in source is missing from web/console/src/i18n/locales/en.json`);
      }
    }
  }
  return {enumHits, textHits};
}

async function runSelfTest(ts) {
  const fixtureDir = join(consoleRoot, 'src', '__i18n_gate_fixture__');
  try {
    mkdirSync(fixtureDir, {recursive: true});
    const fixturePath = join(fixtureDir, 'fixture.tsx');
    writeFileSync(fixturePath, [
      "import type {components} from '../api/generated';",
      "declare const tEnum: (category: string, value: string) => string;",
      "type Row = components['schemas']['BudgetResource'];",
      'export function BadEnum({row}: {row: Row}) { return <span>{row.scope_tier}</span>; }',
      'export function BadText() { return <div>Hardcoded words here</div>; }',
      "export function Good({row}: {row: Row}) { return <span>{tEnum('scopeTier', row.scope_tier)}</span>; }",
      '',
    ].join('\n'));
    const before = errors.length;
    const {enumHits, textHits} = runAstGate(ts, [fixturePath], null);
    const found = errors.slice(before);
    const ok = enumHits === 1 && textHits === 1;
    for (const line of found) console.error(`  self-test observed: ${line}`);
    console.log(
      ok
        ? 'i18n AST gate self-test passed (planted raw-enum + hardcoded-text fixtures rejected with file:line:column; tEnum-wrapped render clean).'
        : `i18n AST gate self-test FAILED (enumHits=${enumHits}, textHits=${textHits}, expected 1/1)`,
    );
    return ok;
  } finally {
    rmSync(fixtureDir, {recursive: true, force: true});
  }
}

const webEn = checkCatalogSet('web', webLocalesDir);
if (!webOnly) {
  checkCatalogSet('go', goLocalesDir);
}

if (selfTest) {
  const ts = await loadTypescript();
  let ok = false;
  if (ts) {
    ok = await runSelfTest(ts);
  }
  const catalogErrors = errors.filter(e => !e.startsWith('[ast-gate') && !e.startsWith('  self-test'));
  process.exit(ok && catalogErrors.length === 0 ? 0 : 1);
}

const ts = await loadTypescript();
if (ts) {
  const srcFiles = walkFiles(join(consoleRoot, 'src'));
  runAstGate(ts, srcFiles, webEn);
}

// Verify user guides
if (!webOnly) {
  for (const loc of targetLocales) {
    const guidePath = join(guidesDir, loc, 'user-guide.md');
    if (!existsSync(guidePath)) {
      errors.push(`[guides] Missing user guide: docs/guides/${loc}/user-guide.md`);
    } else {
      const body = readFileSync(guidePath, 'utf8').trim();
      if (body.length < 400) {
        errors.push(`[guides] User guide docs/guides/${loc}/user-guide.md is unexpectedly short (${body.length} chars)`);
      }
    }
  }
}

if (errors.length > 0) {
  console.error(`i18n check failed with ${errors.length} error(s):`);
  for (const err of errors) {
    console.error(`  - ${err}`);
  }
  process.exit(1);
}

console.log(
  webOnly
    ? `i18n check passed (${targetLocales.length} locale(s), web catalogs + AST gate).`
    : `i18n check passed (${targetLocales.length} locale(s), web + go catalogs + AST gate + user guides).`,
);
