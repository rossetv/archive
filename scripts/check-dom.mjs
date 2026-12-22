// Fails when the web app could turn text into markup: run before shipping the static files.
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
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
globalThis.history = { state: null, replaceState() {}, pushState() {} };
for (const name of ['library', 'document', 'activity', 'trash']) {
  await import(pathToFileURL(join(staticDir, 'js', `${name}.js`)).href).catch((e) => problems.push(`web/static/js/${name}.js: ${e.message}`));
}

if (problems.length) {
  console.error(problems.join('\n'));
  process.exit(1);
}
console.log('check-dom: ok');
