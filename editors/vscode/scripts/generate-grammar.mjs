#!/usr/bin/env node
// Generates syntaxes/cel.tmLanguage.json (the TextMate grammar for this VSCode
// extension) from bufbuild/tree-sitter-cel's grammar.js at the pinned version
// in editors/shared/tree-sitter-cel-version (the pin is shared with the Zed
// grammar build in editors/zed).
//
// What is generated from grammar.js:
//   - keyword.control   <- the reserved_keyword rule
//   - constant.language <- the true/false/null literal rules
//   - keyword.operator  <- the binary/unary/ternary operator tokens
// What is hand-authored (the "patch layer", because tree-sitter and TextMate
// are different mechanisms and the rest is structural or not in grammar.js):
//   - comments (block comments are added; tree-sitter-cel only has //)
//   - strings, numbers
//   - member access, function calls, types, identifiers
//   - the `has` macro keyword (not a tree-sitter reserved word)
//
// Usage:
//   node generate-grammar.mjs [--cel-dir <checkout>]
//   CEL_TREE_SITTER_DIR=<checkout> node generate-grammar.mjs
// When --cel-dir / CEL_TREE_SITTER_DIR is omitted, the pinned version is
// fetched into editors/vscode/.tree-sitter-cel (a gitignored cache).

import { execFileSync } from 'child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'fs';
import { dirname, join } from 'path';
import { fileURLToPath } from 'url';
import vm from 'vm';

const __dirname = dirname(fileURLToPath(import.meta.url));
const VERSION_FILE = join(__dirname, '..', '..', 'shared', 'tree-sitter-cel-version');
const OUT = join(__dirname, '..', 'syntaxes', 'cel.tmLanguage.json');
const CACHE = join(__dirname, '..', '.tree-sitter-cel');
const REPO = 'https://github.com/bufbuild/tree-sitter-cel';

// ---------------------------------------------------------------------------
// tree-sitter DSL mocks: evaluate grammar.js without the tree-sitter runtime,
// producing an introspectable tagged tree instead of a real parser.
// ---------------------------------------------------------------------------
const T = (t, ...args) => ({ t, args });
const seq = (...a) => T('seq', ...a);
const choice = (...a) => T('choice', ...a);
const repeat = (x) => T('repeat', x);
const optional = (x) => T('optional', x);
const field = (n, x) => T('field', n, x);
const token = (x) => T('token', x);
const prec = (n, x) => T('prec', n, x);
prec.left = (n, x) => T('prec', n, x, 'left');
prec.right = (n, x) => T('prec', n, x, 'right');
const grammar = (def) => def;

function loadGrammar(version) {
  const celDir = process.argv.find((a) => a.startsWith('--cel-dir='))?.slice('--cel-dir='.length)
    || process.env.CEL_TREE_SITTER_DIR;
  const srcDir = celDir ? ensureCelDir(celDir) : fetchCel(version);
  const src = readFileSync(join(srcDir, 'grammar.js'), 'utf8');

  const sandbox = {
    module: { exports: {} },
    exports: {},
    seq, choice, repeat, optional, field, token, prec, grammar,
  };
  vm.createContext(sandbox);
  vm.runInContext(src, sandbox, { filename: 'grammar.js' });
  return sandbox.module.exports;
}

function ensureCelDir(dir) {
  if (!existsSync(join(dir, 'grammar.js'))) {
    throw new Error(`--cel-dir ${dir} has no grammar.js`);
  }
  return dir;
}

function fetchCel(version) {
  if (!existsSync(join(CACHE, 'grammar.js'))) {
    mkdirSync(CACHE, { recursive: true });
    console.log(`fetching tree-sitter-cel@${version} -> ${CACHE}`);
    execFileSync('git', ['init', '-q'], { cwd: CACHE });
    execFileSync('git', ['remote', 'add', 'origin', REPO], { cwd: CACHE });
    execFileSync('git', ['fetch', '-q', '--depth', '1', 'origin', version], { cwd: CACHE });
    execFileSync('git', ['checkout', '-q', '--detach', 'FETCH_HEAD'], { cwd: CACHE });
  }
  return CACHE;
}

// ---------------------------------------------------------------------------
// Extraction
// ---------------------------------------------------------------------------
function collectStrings(node, out = []) {
  if (typeof node === 'string') { out.push(node); }
  else if (Array.isArray(node)) { for (const c of node) collectStrings(c, out); }
  else if (node && typeof node === 'object' && Array.isArray(node.args)) {
    for (const a of node.args) collectStrings(a, out);
  }
  return out;
}

function collectRegex(node, out = []) {
  if (node instanceof RegExp) { out.push(node.source); }
  else if (Array.isArray(node)) { for (const c of node) collectRegex(c, out); }
  else if (node && typeof node === 'object' && Array.isArray(node.args)) {
    for (const a of node.args) collectRegex(a, out);
  }
  return out;
}

// `$` is a Proxy: rule bodies reference sibling rules via `$.name`, which we
// render as a placeholder ref node so we only see the current rule's terminals.
const rulesProxy = new Proxy({}, { get: (_t, prop) => T('ref', String(prop)) });

function callRules(def) {
  const rules = {};
  for (const [name, rule] of Object.entries(def.rules || {})) {
    rules[name] = typeof rule === 'function' ? rule(rulesProxy) : rule;
  }
  return rules;
}

// Escape a symbol for inclusion in a TextMate regex character-free alternation.
const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

function build() {
  const version = readFileSync(VERSION_FILE, 'utf8').trim();
  const def = loadGrammar(version);
  const rules = callRules(def);

  // Keywords from the reserved_keyword rule (all string leaves).
  const keywords = [...new Set(collectStrings(rules.reserved_keyword))];

  // Operators from the binary/unary/conditional operator tokens.
  const operatorTokens = [
    ...collectStrings(rules.binary_expression),
    ...collectStrings(rules.unary_expression),
    ...collectStrings(rules.conditional_expression),
  ];
  // Keep only symbol operators (drop word operators like `in`; those are
  // keywords). Sort longest-first so TextMate alternation prefers `&&` over `&`.
  const symbolOps = [...new Set(operatorTokens)]
    .filter((s) => /^[^\p{L}\p{N}]+$/u.test(s))
    .sort((a, b) => b.length - a.length || a.localeCompare(b));
  // Optional chaining (`?.`) is a CEL construct tree-sitter lexes as part of
  // select_expression; keep it in the operator set (patch layer).
  if (!symbolOps.includes('?.') && symbolOps.includes('?')) {
    symbolOps.push('?.');
  }
  const operatorPattern = '(' + symbolOps.map(esc).join('|') + ')';

  const identifierPattern = '[A-Za-z_][A-Za-z0-9_]*'; // ASCII approximation of \p{XID_Start}...

  const keywordControl = [...keywords, 'has'];
  const languageConstants = ['true', 'false', 'null'];

  // Hand-authored patch layer: structural/semantic scopes not derivable from
  // grammar.js, plus block comments (tree-sitter-cel has none).
  const grammar = {
    scopeName: 'source.cel',
    name: 'CEL',
    fileTypes: ['cel'],
    patterns: [
      { include: '#comments' },
      { include: '#strings' },
      { include: '#numbers' },
      { include: '#keywords' },
      { include: '#member-access' },
      { include: '#function-call' },
      { include: '#operators' },
      { include: '#type' },
      { include: '#identifiers' },
    ],
    repository: {
      comments: {
        patterns: [
          { name: 'comment.line.double-slash.cel', match: '//.*$' },
          { begin: '/\\*', end: '\\*/', name: 'comment.block.cel' },
        ],
      },
      strings: {
        patterns: [
          {
            begin: "'",
            end: "'",
            name: 'string.quoted.single.cel',
            patterns: [{ include: '#escapes' }],
          },
          {
            begin: '"',
            end: '"',
            name: 'string.quoted.double.cel',
            patterns: [{ include: '#escapes' }],
          },
        ],
      },
      escapes: {
        patterns: [
          {
            name: 'constant.character.escape.cel',
            match: '\\\\([\\\\\'"abfnrtv]|u[0-9A-Fa-f]{4}|U[0-9A-Fa-f]{8}|x[0-9A-Fa-f]{2})',
          },
          { name: 'constant.character.escape.cel', match: '\\\\[0-7]{1,3}' },
        ],
      },
      numbers: {
        name: 'constant.numeric.cel',
        match: '\\b(0[xX][0-9A-Fa-f]+|(?:\\d+(?:\\.\\d*)?|\\.\\d+)(?:[eE][+-]?\\d+)?)\\b',
      },
      keywords: {
        patterns: [
          {
            name: 'constant.language.cel',
            match: '\\b(' + languageConstants.join('|') + ')\\b',
          },
          {
            name: 'keyword.control.cel',
            match: '\\b(' + keywordControl.join('|') + ')\\b',
          },
        ],
      },
      'member-access': {
        name: 'variable.other.member.cel',
        match: '(?:\\.|\\?\\.)\\s*(' + identifierPattern + ')',
      },
      'function-call': {
        patterns: [
          {
            name: 'entity.name.function.cel',
            match: '\\b(' + identifierPattern + ')\\s*(?=\\()',
          },
        ],
      },
      operators: {
        patterns: [{ name: 'keyword.operator.cel', match: operatorPattern }],
      },
      type: {
        name: 'support.type.cel',
        match: '\\b([A-Z][A-Za-z0-9_]*)\\b',
      },
      identifiers: {
        name: 'variable.cel',
        match: '\\b(' + identifierPattern + ')\\b',
      },
    },
  };

  writeFileSync(OUT, JSON.stringify(grammar, null, 2) + '\n');
  console.log(`generated ${OUT} from tree-sitter-cel@${version}`);
  console.log(`  keywords: ${keywordControl.join(', ')}`);
  console.log(`  operators: ${symbolOps.join(' ')}`);
}

build();