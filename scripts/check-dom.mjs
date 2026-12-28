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
for (const name of ['library', 'document', 'activity', 'review', 'trash']) {
  await import(pathToFileURL(join(staticDir, 'js', `${name}.js`)).href).catch((e) => problems.push(`web/static/js/${name}.js: ${e.message}`));
}

// Settings imports each page only when it opens, so a mistyped import or a missing export would otherwise wait for a visitor.
async function settingsModulesLoad() {
  const js = join(staticDir, 'js');
  for (const f of [...walk(join(js, 'settings'), '.js'), join(js, 'settings.js')]) {
    const name = basename(f, '.js');
    try {
      const mod = await import(pathToFileURL(f).href);
      // A page module exports a function of its own name, which settings.js calls.
      // ui, clash, reprocess, connect, saved and secret hold what pages share; they are no page of their own.
      if (!['ui', 'clash', 'connect', 'saved', 'secret', 'attribute-delete', 'reprocess', 'settings'].includes(name) && typeof mod[name] !== 'function') problems.push(`${relative(root, f)}: no exported function ${name}`);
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
