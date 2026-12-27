// Every spec imports test and expect from here: a signed-in page on its own made-up Archive, and a
// failure for any page error, console error, CSP violation or request that leaves the machine.
const base = require('@playwright/test');
const { kind, startStandin } = require('./standin');

// The first to ask for a kind of stand-in waits while it is built, the largest for a minute on a busy machine.
const BUILT = 120_000;

const start = (flags) => startStandin(kind(flags));

// On CI, WebKit can draw no frame for seconds on the first document of a run, and a page's picture is asked for only
// once it does. This draws one, by looking only, so that no test is the one that waits.
async function drawOne(browser, standin) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const { info, url } = standin;
    if (info.mode === 'access') await context.setExtraHTTPHeaders({ 'Cf-Access-Jwt-Assertion': info.alex.access_jwt });
    else await context.addCookies([{ name: '__Host-archive', value: info.alex.session, domain: new URL(url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    const page = await context.newPage();
    const drawn = (selector) => page.waitForFunction((s) => [...document.querySelectorAll(s)].some((img) => img.naturalWidth > 0), selector, { timeout: 60_000 });
    await page.goto(`${url}/#/library`);
    await drawn('.thumb img');
    const { documents } = await (await page.request.get(`${url}/api/documents`)).json();
    await page.goto(`${url}/#/doc/${documents[0].id}`);
    await drawn('.reader img');
  } finally {
    await context.close();
  }
}

// WebKit logs a module still loading as its page is left in the same words as a broken one. It is let off only
// where the main frame went to another document then, and no script of that page went wrong in any other way.
const UNIMPORTED = 'TypeError: Importing a module script failed.';
const near = (a, b) => Math.abs(a - b) < 1000;

function watchLeaving(context) {
  const left = [];
  const broken = [];
  context.on('page', (page) => {
    let opened = false;
    const wrong = () => broken.push({ page, at: Date.now() });
    page.on('request', (request) => {
      if (!request.isNavigationRequest() || request.frame() !== page.mainFrame()) return;
      // A page's first document leaves none behind.
      if (opened) left.push({ page, request, at: Date.now() });
      opened = true;
    });
    page.on('response', (r) => {
      if (r.request().resourceType() !== 'script') return;
      if (r.status() >= 400 || (r.status() === 200 && !/javascript/.test(r.headers()['content-type']))) wrong();
    });
    page.on('requestfailed', (r) => {
      if (r.resourceType() === 'script' && !/cancel/i.test(r.failure().errorText)) wrong();
    });
  });
  return (p) => p.text === UNIMPORTED
    && left.some((n) => n.page === p.page && !n.request.failure() && near(n.at, p.at))
    && !broken.some((b) => b.page === p.page && near(b.at, p.at));
}

const test = base.test.extend({
  // Flags the stand-in starts with, e.g. test.use({ standinFlags: ['-empty'] }).
  // test.use({ ownStandin: true }) gives each test a stand-in of its own, for one that changes shared settings.
  standinFlags: [[], { option: true, scope: 'worker' }],

  // Who the page is signed in as: 'alex' (admin), 'sam' (limited), 'robin' (view only) or null.
  user: ['alex', { option: true }],

  ownStandin: [false, { option: true }],

  // The worker's stand-in, started by the first test that asks, so that a test with its own starts no other.
  sharedStandin: [async ({ standinFlags }, use) => {
    let shared;
    await use(() => (shared ??= start(standinFlags)));
    if (shared) await (await shared).stop();
  }, { scope: 'worker' }],

  // A stand-in takes a moment to start, so the next test's is started while this one runs.
  freshStandin: [async ({ standinFlags }, use) => {
    let next;
    await use(() => {
      const mine = next ?? start(standinFlags);
      next = start(standinFlags);
      // A failed start fails the test that takes it, not the one running as it fails.
      next.catch(() => {});
      return mine;
    });
    if (!next) return;
    // One still making its data is not waited for, which can outlast the teardown on a loaded machine: should it not
    // be ready soon, leaving the worker kills it.
    const stopped = next.then((standin) => standin.stop(), () => {});
    let timer;
    await Promise.race([stopped, new Promise((resolve) => { timer = setTimeout(resolve, 5_000); })]);
    clearTimeout(timer);
  }, { scope: 'worker' }],

  // Once in each worker's browser, before its first test. An empty Archive has nothing to draw.
  warmed: [async ({ browser, browserName, standinFlags, sharedStandin }, use) => {
    if (browserName === 'webkit' && !standinFlags.includes('-empty')) await drawOne(browser, await sharedStandin());
    await use();
  }, { scope: 'worker', auto: true, timeout: BUILT }],

  standin: [async ({ ownStandin, sharedStandin, freshStandin }, use) => {
    const standin = await (ownStandin ? freshStandin() : sharedStandin());
    await use(standin);
    if (ownStandin) await standin.stop();
  }, { timeout: BUILT }],

  // Long, mixed and tall documents, for a file that says test.use({ standinFlags: ['-pages'] }). Their ids by
  // name: bill (3 pages, "standing charge" on 2 and 3), agreement (48 pages, 17 and 31 landscape), receipt (one
  // page, 1:7), certificate (2 pages, needs review, answers boxed on both) and book (500 pages).
  samples: async ({ standin }, use) => {
    if (!standin.info.page_samples) throw new Error("no samples: test.use({ standinFlags: ['-pages'] })");
    await use(standin.info.page_samples);
  },

  baseURL: async ({ standin }, use) => use(standin.url),
  ignoreHTTPSErrors: true,

  extraHTTPHeaders: async ({ standin, user }, use) => {
    // Behind Access the gateway's token signs the person in, not a cookie.
    await use(user && standin.info.mode === 'access' ? { 'Cf-Access-Jwt-Assertion': standin.info[user].access_jwt } : {});
  },

  // Console errors a test provokes on purpose: expectError(status, path), one entry per error allowed. Status 0
  // is a load that got no answer at all, with path its path or the start of its address.
  expectedErrors: async ({}, use) => use([]),
  expectError: async ({ expectedErrors }, use) => {
    await use((status, path) => expectedErrors.push({ status, path }));
  },

  // A route handler may still be fetching when a test's body ends, which would fail a test that passed.
  page: async ({ page }, use) => {
    await use(page);
    await page.unrouteAll({ behavior: 'ignoreErrors' });
  },

  context: async ({ context, standin, user, expectedErrors }, use) => {
    const problems = [];
    const { hostname } = new URL(standin.url);

    if (user && standin.info.mode !== 'access') {
      await context.addCookies([{ name: '__Host-archive', value: standin.info[user].session, domain: hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    }
    const leftLoading = watchLeaving(context);
    await context.exposeBinding('reportViolation', (_, text) => problems.push({ text }));
    await context.addInitScript(() => {
      // The app's scripts live under a hash of the release; any other address would load a second copy.
      window.appModule = (name) => import(new URL(name, document.querySelector('script[type=module]').src).href);
      // The glow behind the page drifts into place for longer than most tests last. With no graphics chip, painting it
      // anew all the while kept the machine busy, so here it starts in its place.
      const settled = new CSSStyleSheet();
      settled.replaceSync(':root { --duration-drift: 0s }');
      document.adoptedStyleSheets.push(settled);
      addEventListener('securitypolicyviolation', (e) => window.reportViolation(`CSP violation: ${e.violatedDirective} ${e.blockedURI}`));
    });
    context.on('weberror', (e) => problems.push({ text: `page error: ${e.error().stack || e.error().message}` }));
    context.on('console', (m) => {
      if (m.type() === 'error') problems.push({ text: m.text(), url: m.location().url, page: m.page(), at: Date.now() });
    });
    context.on('request', (r) => {
      const url = new URL(r.url());
      if (!['data:', 'blob:'].includes(url.protocol) && url.hostname !== hostname) problems.push({ text: `request to another host: ${r.url()}` });
    });

    await use(context);

    const unexpected = problems.filter((p) => {
      if (leftLoading(p)) return false;
      const at = expectedErrors.findIndex((x) => {
        if (!p.url) return false;
        const path = new URL(p.url).pathname.replace(/^\/s\/[^/]+/, '');
        if (x.status) return path === x.path && p.text.startsWith(`Failed to load resource: the server responded with a status of ${x.status} (`);
        return (path === x.path || p.url.startsWith(x.path)) && p.text.startsWith('Failed to load resource');
      });
      if (at < 0) return true;
      expectedErrors.splice(at, 1);
      return false;
    });
    base.expect(unexpected.map((p) => (p.url ? `${p.text} (${p.url})` : p.text))).toEqual([]);
  },
});

module.exports = { test, expect: base.expect };
