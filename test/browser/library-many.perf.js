// How quickly the Library answers with 10,000 papers, this checkout beside another commit, and how smoothly it
// scrolls. Not a test: run it by hand on a quiet machine with `node library-many.perf.js [commit]`, the commit
// being origin/main where none is named. It builds both, so it needs Go.
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium, webkit, request } = require('@playwright/test');
const { startStandin } = require('./support/standin');

const FLAGS = ['-many', '10000'];
const RUNS = 5;
// Papers to scroll past, and pixels to move at each frame.
const PAST = 3000;
const STRIDE = 100;
const WORD = 'note';

const ref = process.argv[2] ?? 'origin/main';
const root = path.join(__dirname, '../..');
const work = fs.mkdtempSync(path.join(os.tmpdir(), 'library-many-'));
const sh = (cwd, cmd, ...args) => execFileSync(cmd, args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim();
const build = (from, to) => sh(from, 'go', 'build', '-tags', 'dev,nodynamic,wasm2go', '-o', to, './internal/devtools/standin');

function builds() {
  const other = path.join(work, 'other');
  sh(root, 'git', 'clone', '-q', '--shared', root, other);
  sh(other, 'git', 'checkout', '-q', sh(root, 'git', 'rev-parse', ref));
  const here = path.join(work, 'here');
  const there = path.join(work, 'there');
  build(root, here);
  build(other, `${there}.bin`);
  // A commit from before -many is given the same data and started without the flag.
  fs.writeFileSync(there, '#!/bin/sh\nfor a; do\n  shift\n  if [ "$a" = -many ]; then skip=1; elif [ "$skip" ]; then skip=; else set -- "$@" "$a"; fi\ndone\nexec "$0.bin" "$@"\n', { mode: 0o755 });
  return { here, there };
}

// In the page: whether every picture in sight has come.
const pictured = () => [...document.images].every((img) => {
  const box = img.getBoundingClientRect();
  return !box.width || box.bottom < 0 || box.top > innerHeight || (img.complete && img.naturalWidth > 0);
});

// Does `act`, then gives the ms until `done` holds, and until the pictures in sight have come too.
const timed = (page, act, done, arg) => page.evaluate(async ([act, done, pictured, arg]) => {
  const [run, ready, seen] = [act, done, pictured].map((f) => (0, eval)(`(${f})`));
  const frame = () => new Promise(requestAnimationFrame);
  const began = performance.now();
  run(arg);
  const until = async (check) => {
    while (!check(arg)) {
      if (performance.now() - began > 60_000) throw new Error('not done in a minute');
      await frame();
    }
    await frame();
    return performance.now() - began;
  };
  return { shown: await until(ready), pictures: await until(() => ready(arg) && seen()) };
}, [String(act), String(done), String(pictured), arg]);

const count = (text, n) => Boolean(text) && text.includes(n.toLocaleString('en-GB'));
const said = `const count = ${count};`;
// A function for the page that may use count().
const inPage = (body) => `(a) => { ${said} return ${body}; }`;

// What each build shows, and what is pressed, for the same five things.
const LOOKS = {
  here: {
    first: '#/library',
    all: '#/library?sort=newest',
    ready: () => document.querySelector('.l-desk .art-bigfold') && document.querySelector('.l-desk-paper'),
    paper: '.l-open .l-card[data-id]',
    folder: (a) => document.querySelector(`.l-desk [data-key="folder-${a.folder}"]`).click(),
    folderDone: 'count(document.querySelector(".l-open-count")?.textContent, a.inFolder) && document.querySelector(".l-open-pile, .l-open .l-card")',
    year: (a) => document.querySelector(`.l-open-years [data-key="year:${a.year}"]`).click(),
    yearDone: 'count(document.querySelector(".l-open-count")?.textContent, a.inYear) && document.querySelector(".l-open .l-card")',
    searchDone: 'count(document.querySelector(".l-find-count")?.textContent, a.found) && document.querySelector(".l-open .l-card")',
    openDone: (a) => [...document.querySelectorAll(`.l-view-paper img[src*="/documents/${a.id}/pages/"]`)].some((img) => img.complete && img.naturalWidth > 0),
  },
  there: {
    first: '#/library',
    all: '#/library',
    ready: () => document.querySelector('.entry[data-id]') && document.querySelector('[data-key^="collection:"]'),
    paper: '.entry[data-id]',
    folder: (a) => document.querySelector(`[data-key="collection:${a.folder}"]`).click(),
    folderDone: 'count(document.querySelector(".more-row span")?.textContent, a.inFolder)',
    year: (a) => document.querySelector(`[data-key="year:${a.year}"]`).click(),
    yearDone: 'count(document.querySelector(".more-row span")?.textContent, a.inYear)',
    searchDone: 'count(document.querySelector(".more-row span")?.textContent, a.found)',
    openDone: (a) => [...document.querySelectorAll(`.preview img[src*="/documents/${a.id}/pages/"]`)].some((img) => img.complete && img.naturalWidth > 0),
  },
};

const type = (word) => {
  const box = document.querySelector('#q');
  box.focus();
  box.value = word;
  box.dispatchEvent(new Event('input', { bubbles: true }));
};

async function signedIn(browser, standin) {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, ignoreHTTPSErrors: true, baseURL: standin.url });
  await context.addCookies([{ name: '__Host-archive', value: standin.info.alex.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
  return context;
}

async function asked(standin) {
  const api = await request.newContext({ baseURL: standin.url, ignoreHTTPSErrors: true, extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.alex.session}` } });
  const get = async (p) => (await api.get(p)).json();
  const { collections } = await get('/api/me');
  const folder = collections.find((c) => c.name === 'Household').id;
  const year = new Date().getFullYear() - 1;
  const facts = {
    folder,
    year,
    inFolder: (await get(`/api/documents?limit=1&collection=${folder}`)).total,
    inYear: (await get(`/api/documents?limit=1&collection=${folder}&year=${year}`)).total,
    found: (await get(`/api/documents?limit=1&q=${WORD}`)).total,
  };
  await api.dispose();
  return facts;
}

// Each step from a page of its own, with nothing kept from the one before.
async function once(browser, standin, look, facts, run) {
  const out = {};
  const open = async (hash, ready) => {
    const context = await signedIn(browser, standin);
    const page = await context.newPage();
    await page.goto(`/${hash}`);
    await page.waitForFunction(ready);
    await page.waitForLoadState('networkidle');
    return page;
  };
  {
    const context = await signedIn(browser, standin);
    await context.addInitScript(`(() => {
      const ready = ${look.ready};
      const seen = ${pictured};
      const tick = () => {
        if (ready()) { window.shownAt ??= performance.now(); if (seen()) window.picturesAt = performance.now(); }
        if (!window.picturesAt) requestAnimationFrame(tick);
      };
      requestAnimationFrame(tick);
    })()`);
    const page = await context.newPage();
    await page.goto(`/${look.first}`);
    await page.waitForFunction(() => window.picturesAt, null, { timeout: 60_000 });
    out['first screen'] = await page.evaluate(() => ({ shown: window.shownAt, pictures: window.picturesAt }));
    await context.close();
  }
  let page = await open(look.first, look.ready);
  out['open the largest folder'] = await timed(page, look.folder, inPage(look.folderDone), facts);
  await page.waitForLoadState('networkidle');
  out['narrow by year'] = await timed(page, look.year, inPage(look.yearDone), facts);
  await page.context().close();

  page = await open(look.first, look.ready);
  out['search'] = await timed(page, `(a) => (${type})(a.word)`, inPage(look.searchDone), { ...facts, word: WORD });
  await page.context().close();

  page = await open(look.all, inPage(`document.querySelector('${look.paper}')`));
  // A paper of its own each run, none of them shown already.
  const id = await page.locator(look.paper).nth(2 + run).getAttribute('data-id');
  out['open a paper'] = await timed(page, `(a) => document.querySelector('${look.paper}[data-id="' + a.id + '"]').click()`, look.openDone, { id });
  await page.context().close();
  return out;
}

// Down until PAST papers have been in the page and back up, a stride at each frame.
async function scrolled(browser, standin, look) {
  const context = await signedIn(browser, standin);
  const page = await context.newPage();
  await page.goto(`/${look.all}`);
  await page.waitForSelector(look.paper);
  await page.waitForLoadState('networkidle');
  const result = await page.evaluate(async ([paper, past, stride]) => {
    const seen = new Set();
    const frame = () => new Promise(requestAnimationFrame);
    const run = async (done, by) => {
      const gaps = [];
      let last = await frame();
      const began = last;
      for (let n = 0; !done() && last - began < 240_000; n++) {
        scrollBy(0, by);
        // Today's Library brings more only when asked.
        const more = document.querySelector('.more-row button');
        if (more && more.getBoundingClientRect().top < innerHeight * 3 && !more.disabled && more.getAttribute('aria-busy') !== 'true') more.click();
        const now = await frame();
        gaps.push(now - last);
        last = now;
        if (n % 10 === 0) for (const el of document.querySelectorAll(paper)) seen.add(el.dataset.id);
      }
      gaps.sort((a, b) => a - b);
      return {
        fps: (gaps.length * 1000) / (last - began),
        p95: gaps[Math.floor(gaps.length * 0.95)],
        slow: (100 * gaps.filter((g) => g > 50).length) / gaps.length,
        seconds: (last - began) / 1000,
      };
    };
    const down = await run(() => seen.size >= past, stride);
    const passed = seen.size;
    const up = await run(() => scrollY <= 0, -stride);
    return { down, up, passed };
  }, [look.paper, PAST, STRIDE]);
  await context.close();
  return result;
}

const middle = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];
const ms = (n) => `${Math.round(n)} ms`;
const load = () => os.loadavg()[0].toFixed(1);

async function main() {
  const bins = builds();
  const servers = {};
  for (const [name, bin] of Object.entries(bins)) {
    process.env.STANDIN_BIN = bin;
    servers[name] = await startStandin(FLAGS);
  }
  try {
    const facts = {};
    for (const [name, standin] of Object.entries(servers)) facts[name] = await asked(standin);
    console.log('papers:', JSON.stringify(facts));
    const browser = await chromium.launch();
    const times = { here: [], there: [] };
    console.log(`load at the start: ${load()}`);
    // One run thrown away, as the server reads its database into memory on the first. The builds take turns,
    // so that what else the machine does falls on both.
    for (let run = 0; run <= RUNS; run++) {
      for (const name of ['there', 'here']) {
        const result = await once(browser, servers[name], LOOKS[name], facts[name], run);
        if (run) times[name].push(result);
      }
      console.log(`run ${run} done, load ${load()}`);
    }
    await browser.close();
    console.log(`\n| Step (middle of ${RUNS}) | ${ref} | this checkout | with pictures: ${ref} | this checkout |\n|---|---|---|---|---|`);
    for (const step of Object.keys(times.here[0])) {
      const at = (name, key) => ms(middle(times[name].map((t) => t[step][key])));
      console.log(`| ${step} | ${at('there', 'shown')} | ${at('here', 'shown')} | ${at('there', 'pictures')} | ${at('here', 'pictures')} |`);
    }
    console.log(`\nScrolling past ${PAST} papers, down (loading) and back up\n| Browser | Build | fps down | fps up | 95th frame down, up | frames over 50 ms down, up | time down | load |\n|---|---|---|---|---|---|---|---|`);
    for (const type of [chromium, webkit]) {
      const b = await type.launch();
      for (const name of ['there', 'here']) {
        const r = await scrolled(b, servers[name], LOOKS[name]);
        console.log(`| ${type.name()} | ${name === 'there' ? ref : 'this checkout'} | ${r.down.fps.toFixed(1)} | ${r.up.fps.toFixed(1)} | ${ms(r.down.p95)}, ${ms(r.up.p95)} | ${r.down.slow.toFixed(1)}%, ${r.up.slow.toFixed(1)}% | ${r.down.seconds.toFixed(0)} s (${r.passed} papers) | ${load()} |`);
      }
      await b.close();
    }
  } finally {
    for (const standin of Object.values(servers)) await standin.stop();
  }
}

main().finally(() => fs.rmSync(work, { recursive: true, force: true }));
