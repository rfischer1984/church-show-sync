#!/usr/bin/env node
// Builds the admin page served at /admin.
//
//   node tools/build-admin.mjs          type-checks web/admin/*.ts and writes internal/server/static/admin.html
//   node tools/build-admin.mjs --check  fails if admin.html isn't what the sources build
//
// The page is served with a CSP that allows only inline scripts and styles and data: images, so
// everything goes into one file: the compiled TypeScript, the CSS, the logo and the banner art.
// The modules in web/admin import each other by name only (no "as", no default exports); this
// script puts them in import order inside one function and drops the import and export words.
// The output depends only on the sources, so building twice gives the same bytes.

import { createRequire } from 'node:module';
import { readFileSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join, relative, basename } from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const src = join(root, 'web', 'admin');
const out = join(root, 'internal', 'server', 'static', 'admin.html');
const check = process.argv.includes('--check');

function fail(message) {
  console.error('build-admin: ' + message);
  process.exit(1);
}

function loadTypeScript() {
  const candidate = join(root, 'node_modules', 'typescript');
  if (!existsSync(join(candidate, 'package.json'))) fail('TypeScript isn\'t installed. Run "npm install" in ' + root + '.');
  return createRequire(import.meta.url)(candidate);
}

const ts = loadTypeScript();

// ------------------------------------------------------------------ type-check and compile

const configPath = join(src, 'tsconfig.json');
const configFile = ts.readConfigFile(configPath, ts.sys.readFile);
if (configFile.error) fail(ts.flattenDiagnosticMessageText(configFile.error.messageText, '\n'));
const config = ts.parseJsonConfigFileContent(configFile.config, ts.sys, src);
const fileNames = [...config.fileNames].sort();
const program = ts.createProgram(fileNames, { ...config.options, noEmit: false, outDir: undefined, sourceMap: false, declaration: false });

const diagnostics = ts.getPreEmitDiagnostics(program);
if (diagnostics.length) {
  const host = { getCanonicalFileName: f => f, getCurrentDirectory: () => root, getNewLine: () => '\n' };
  console.error(ts.formatDiagnosticsWithColorAndContext(diagnostics, host));
  fail(diagnostics.length + ' TypeScript error' + (diagnostics.length === 1 ? '' : 's') + '.');
}

const emitted = new Map();
const result = program.emit(undefined, (fileName, text) => {
  emitted.set(basename(fileName, '.js'), text);
});
if (result.emitSkipped) fail('TypeScript didn\'t write any JavaScript.');

// ------------------------------------------------------------------ one scope: no name twice

// The modules end up in one function, where a second top-level function with the same name
// would quietly replace the first (a second const or let fails to parse, which is checked
// below too). Refuse any top-level name declared in two modules.
const declaredIn = new Map();
for (const file of fileNames) {
  const name = basename(file, '.ts');
  const names = [];
  for (const statement of program.getSourceFile(file).statements) {
    if (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement) || ts.isEnumDeclaration(statement)) {
      if (statement.name) names.push(statement.name.text);
    } else if (ts.isVariableStatement(statement)) {
      for (const d of statement.declarationList.declarations) {
        if (ts.isIdentifier(d.name)) names.push(d.name.text);
        else fail(name + '.ts: top-level destructuring isn\'t supported; declare each name on its own.');
      }
    }
  }
  for (const declared of new Set(names)) {
    const other = declaredIn.get(declared);
    if (other) fail(declared + ' is declared at the top of both ' + other + '.ts and ' + name + '.ts; the modules share one scope, so rename one.');
    declaredIn.set(declared, name);
  }
}

// ------------------------------------------------------------------ put the modules in import order

const importLine = /^import\s+(type\s+)?\{([^}]*)\}\s+from\s+'\.\/([\w-]+)\.js';$/;
const sources = new Map(fileNames.map(file => [basename(file, '.ts'), readFileSync(file, 'utf8')]));
const imports = new Map();
for (const [name, text] of sources) {
  const deps = [];
  for (const line of text.split('\n')) {
    if (!line.startsWith('import')) continue;
    const match = importLine.exec(line.trim());
    if (!match) fail(name + '.ts: write imports on one line as  import { a, b } from \'./module.js\';  (found: ' + line.trim() + ')');
    if (/\bas\b/.test(match[2].replace(/\btype\s+/g, ''))) fail(name + '.ts: imports can\'t be renamed with "as", because the modules share one scope.');
    if (!sources.has(match[3])) fail(name + '.ts imports ./' + match[3] + '.js, which isn\'t in web/admin.');
    deps.push(match[3]);
  }
  imports.set(name, deps);
}

const order = [];
const state = new Map();
function visit(name, path) {
  if (state.get(name) === 'done') return;
  if (state.get(name) === 'busy') fail('The modules import each other in a circle: ' + [...path, name].join(' → '));
  state.set(name, 'busy');
  for (const dep of imports.get(name)) visit(dep, [...path, name]);
  state.set(name, 'done');
  order.push(name);
}
for (const name of [...sources.keys()].sort()) visit(name, []);

function strip(name, js) {
  const lines = [];
  for (const line of js.split('\n')) {
    if (/^import\s/.test(line)) continue;
    if (/^export \{\};?$/.test(line)) continue;
    if (/^export\s/.test(line)) {
      if (!/^export (async function|function|const|let|class) /.test(line)) fail(name + '.ts: only "export function/const/let/class" is supported (found: ' + line + ')');
      lines.push(line.slice('export '.length));
      continue;
    }
    lines.push(line);
  }
  return lines.join('\n').trim();
}

const parts = [];
for (const name of order) {
  const js = emitted.get(name);
  if (js === undefined) fail('TypeScript wrote nothing for ' + name + '.ts.');
  const body = strip(name, js);
  if (body) parts.push('// ---- web/admin/' + name + '.ts\n' + body);
}
const script = '(() => {\n\'use strict\';\n' + parts.join('\n\n') + '\n})();';

try {
  new vm.Script(script, { filename: 'admin.js' });
} catch (e) {
  fail('The combined script doesn\'t parse (two modules may declare the same name): ' + e.message);
}

// ------------------------------------------------------------------ one HTML file

const read = file => readFileSync(join(src, file), 'utf8');
const css = read('admin.css').trim();
const scene = read('assets/scene.svg').trim();
const logo = 'data:image/png;base64,' + readFileSync(join(src, 'assets', 'logo.png')).toString('base64');

if (/<\/script/i.test(script)) fail('The script contains "</script", which would end it early.');
if (/<\/style/i.test(css)) fail('admin.css contains "</style", which would end it early.');

let html = read('admin.src.html');
const swap = (marker, value) => {
  if (!html.includes(marker)) fail('admin.src.html is missing ' + marker + '.');
  html = html.split(marker).join(value);
};
swap('/*@CSS@*/', css);
swap('@SCENE@', scene);
swap('@LOGO@', logo);
swap('/*@JS@*/', script);
html = html.replace('<!doctype html>\n', '<!doctype html>\n<!-- Built by tools/build-admin.mjs from web/admin. Edit those files, then run: node tools/build-admin.mjs -->\n');
if (!html.endsWith('\n')) html += '\n';

const where = relative(root, out);
if (check) {
  const current = existsSync(out) ? readFileSync(out, 'utf8') : '';
  if (current !== html) fail(where + ' is out of date. Run: node tools/build-admin.mjs');
  console.log(where + ' is up to date.');
} else {
  writeFileSync(out, html);
  console.log('Wrote ' + where + ' (' + Math.round(Buffer.byteLength(html) / 1024) + ' KB, modules: ' + order.join(', ') + ').');
}
