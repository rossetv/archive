// Fails when the web app could turn text into markup or a settings module does not load: run before shipping the static files.
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { basename, dirname, join, relative } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const staticDir = join(root, 'web', 'static');

const BANNED = [
  [/\binnerHTML\b/, 'innerHTML'],
  [/\bouterHTML\b/, 'outerHTML'],
  [/\binsertAdjacentHTML\b/, 'insertAdjacentHTML'],
  [/\bdocument\.write(ln)?\s*\(/, 'document.write'],
  [/\beval\s*\(/, 'eval('],
  [/\bnew\s+Function\b/, 'new Function'],
  [/\.(append|prepend)\((?:[^()]|\([^()]*\))*?\b\w+ && /, 'a value && ... passed to append (native append writes "undefined" or "false" as text)'],
  [/setAttribute(NS)?\s*\(\s*(\w+\s*,\s*)?['"`]on/i, 'inline event handler attribute'],
];

function* walk(dir, ext) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) yield* walk(p, ext);
    else if (p.endsWith(ext)) yield p;
  }
}

const problems = [];
const scan = (file, patterns) => {
  readFileSync(file, 'utf8').split('\n').forEach((line, i) => {
    for (const [re, what] of patterns) {
      if (re.test(line)) problems.push(`${relative(root, file)}:${i + 1}: ${what}`);
    }
  });
};

for (const f of walk(join(staticDir, 'js'), '.js')) scan(f, BANNED);
scan(join(staticDir, 'index.html'), [[/\sstyle\s*=/i, 'style= attribute'], [/<script(?![^>]*\bsrc=)/i, 'inline script'], [/\son[a-z]+\s*=/i, 'inline event handler']]);

// A variable nothing sets leaves its declaration without effect, silently; one with a fallback has a value anyway.
const styles = [...walk(staticDir, '.css'), ...walk(staticDir, '.js')].map((f) => [f, readFileSync(f, 'utf8')]);
const defined = new Set(styles.flatMap(([, text]) => [...text.matchAll(/(--[\w-]+)(?=\s*:|')/g)].map((m) => m[1])));
for (const [f, text] of styles) {
  for (const [, name] of text.matchAll(/var\(\s*(--[\w-]+)\s*\)/g)) {
    if (!defined.has(name)) problems.push(`${relative(root, f)}: var(${name}) is never set`);
  }
}

// A sheet of Settings stays loaded for the life of the page, so each of its rules keeps to a root of Settings, or to a
// name of its own where it serves another screen too.
const ROOT = String.raw`\.(?:sboard|spanel|sb-stage|[tp]-(?:account|users|collections|ai|email|claude|signin|log|overview|filing|theme)|adv[\w-]*|rp[\w-]*|impact|samples)(?![\w-])`;
const ROOTED = new RegExp(`^(?::root(?:\\[data-theme='\\w+'\\])?\\s+)?(?:${ROOT}|:is\\(${ROOT}(?:,\\s*${ROOT})*\\))`);
// Splits at the commas that stand in no bracket.
function selectors(list) {
  const out = [''];
  let depth = 0;
  for (const c of list) {
    if (c === ',' && !depth) { out.push(''); continue; }
    depth += '(['.includes(c) - ')]'.includes(c);
    out[out.length - 1] += c;
  }
  return out.map((x) => x.trim());
}
function strays(css) {
  const out = [];
  const open = []; // the at-rules and rules the place is in: true where its rules are read
  const text = css.replace(/\/\*[\s\S]*?\*\/|"[^"]*"/g, (m) => m.replace(/[^\n]/g, ' '));
  for (const { 0: whole, 1: head, 2: end, index } of text.matchAll(/([^{};]*)([{};])/g)) {
    if (end === '}') { open.pop(); continue; }
    if (end === ';') continue;
    const name = head.trim();
    const read = open.every(Boolean);
    const group = /^@(media|supports|container|layer)\b/.test(name);
    if (read && !name.startsWith('@')) {
      const line = text.slice(0, index + whole.search(/\S/)).split('\n').length;
      for (const one of selectors(name)) if (!ROOTED.test(one)) out.push([line, one]);
    }
    open.push(group);
  }
  return out;
}
for (const f of [join(staticDir, 'css', 'settings.css'), ...walk(join(staticDir, 'css', 'settings'), '.css')]) {
  const css = readFileSync(f, 'utf8');
  for (const [line, one] of strays(css)) problems.push(`${relative(root, f)}:${line}: "${one}" would style other screens too: start it with .sboard, .spanel, .t-<area> or .p-<area>`);
}

// A recovery link opened while signed out must stay on its page when an API call answers 401.
async function recoverStaysPut() {
  // api.js listens for what a person does from the moment it loads.
  globalThis.addEventListener = () => {};
  globalThis.document = { addEventListener() {} };
  globalThis.history = { state: null, replaceState() {}, pushState() {} };
  const at = {};
  for (const [hash, stays] of [['#/recover/abc', true], ['#/library', false]]) {
    globalThis.location = { hash };
    globalThis.fetch = async () => new Response('{"error":"no"}', { status: 401, headers: { 'Content-Type': 'application/json' } });
    const { api } = await import(`${pathToFileURL(join(staticDir, 'js', 'api.js')).href}?${hash}`);
    await api.get('/api/me').catch(() => {});
    at[hash] = location.hash;
    if ((location.hash === hash) !== stays) problems.push(`web/static/js/api.js: a 401 on ${hash} ${stays ? 'must not' : 'must'} redirect to sign-in`);
  }
}
await recoverStaysPut();

// Linking the screens catches a mistyped import between their modules; the frame needs these globals to load.
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
for (const name of ['library', 'document', 'activity', 'trash']) {
  await import(pathToFileURL(join(staticDir, 'js', `${name}.js`)).href).catch((e) => problems.push(`web/static/js/${name}.js: ${e.message}`));
}

// Settings imports each page only when it opens, so a mistyped import or a missing export would otherwise wait for a visitor.
// The modules that are no area of their own: what areas share, the parts of Filing's panel, and what the board is made of.
const SHARED = ['ui', 'connect', 'secret', 'attribute-delete', 'reprocess', 'advice', 'values', 'ask', 'clash', 'rules', 'attributes', 'attribute', 'diff', 'motion', 'subject',
  'confirmations', 'reorder',
  'settings', 'board', 'grow', 'panel', 'save', 'parts', 'reads'];
async function settingsModulesLoad() {
  const js = join(staticDir, 'js');
  for (const f of [...walk(join(js, 'settings'), '.js'), join(js, 'settings.js')]) {
    const name = basename(f, '.js');
    try {
      const mod = await import(pathToFileURL(f).href);
      // An area exports its tile or its panel.
      if (!SHARED.includes(name) && !mod.tile && !mod.panel) problems.push(`${relative(root, f)}: exports neither a tile nor a panel`);
    } catch (e) {
      problems.push(`${relative(root, f)}: ${e.message}`);
    }
  }
  // Importing settings.js never runs its page imports, so their paths are read from its source.
  for (const [, path] of readFileSync(join(js, 'settings.js'), 'utf8').matchAll(/\bimport\('(\.\/settings\/[^']+)'\)/g)) {
    if (!existsSync(join(js, path))) problems.push(`web/static/js/settings.js: imports ${path}, which does not exist`);
  }
}
await settingsModulesLoad();

// The Library's screen imports only what it calls, so each of its parts is loaded by itself too.
for (const name of ['state', 'data', 'filters', 'context', 'drop', 'fly', 'desk', 'note', 'open', 'piles', 'card', 'spread', 'band', 'keys', 'find', 'meaning', 'view', 'pick', 'more', 'adding']) {
  await import(pathToFileURL(join(staticDir, 'js', 'library', `${name}.js`)).href).catch((e) => problems.push(`web/static/js/library/${name}.js: ${e.message}`));
}

// A sheet once loaded stays, and other screens have bare rules for the same words: each rule of a part's sheet starts
// with the part's own root, and the frame's with a class of the layer.
for (const f of walk(join(staticDir, 'css', 'library'), '.css')) {
  const part = basename(f, '.css');
  const own = part === 'frame' ? /^\.l-(at-desk|at-open|at-view|picking)(?!\w)/ : new RegExp(`^\\.l-${part}(?!\\w)`);
  const css = readFileSync(f, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '').replace(/@keyframes[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}/g, '');
  for (const [, head] of css.matchAll(/([^{}]+)\{/g)) {
    const selectors = head.trim();
    if (selectors.startsWith('@')) continue;
    // Commas inside :where() and the like separate no rules.
    for (const one of selectors.split(/,(?![^(]*\))/)) {
      if (!own.test(one.trim())) problems.push(`${relative(root, f)}: "${one.trim()}" does not start with its part's root`);
    }
  }
}
if (problems.length) {
  console.error(problems.join('\n'));
  process.exit(1);
}
console.log('check-dom: ok');
