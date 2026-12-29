// Coming back to the Library: the list it showed is there at once, and is then checked with the server.
const { test, expect } = require('./support/fixtures');
const { answerFirstPages, endsSession, signIn, signOutFromMenu, boardRead } = require('./support/session');

const rows = (page) => page.locator('.l-open .l-card');
const row = (page, id) => page.locator(`.l-open .l-card[data-id="${id}"]`);
const ALL = '/#/library?sort=newest';
const desk = (page) => page.locator('.l-desk .l-card').first();
const LIST = /\/api\/documents\?/;

async function leave(page) {
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
}

// Holds every later request for the list until answer() is called, which fulfils them as `how` says.
async function holdList(page) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(LIST, async (route) => (await held)(route));
  return { answer: (how = (route) => route.continue()) => release(how) };
}

// The server's own answer, without one document.
const without = (id) => async (route) => {
  const json = await (await route.fetch()).json();
  json.documents = json.documents.filter((d) => d.id !== id);
  json.total--;
  await route.fulfill({ json });
};

// 70 papers, of which a page holds 60: serve answers from all, which a test may change.
async function longList(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const all = Array.from({ length: 70 }, (_, i) => documents[i] || { ...documents[0], id: 1000 + i, title: `Letter ${i}` });
  // On the context: the page's own routes go as the test ends, while rows are still asking for pictures.
  await page.context().route(/\/api\/documents\/1\d{3}\/thumb(\?|$)/, (route) => route.fulfill({ status: 204 }));
  const serve = (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, next_cursor: to < all.length ? String(to) : '' } });
  };
  return { all, serve };
}

const ids = async (page) => rows(page).evaluateAll((els) => els.map((el) => Number(el.dataset.id)));

test('going back shows the list at once, then takes out what has gone without moving the page', async ({ page }) => {
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await page.evaluate(() => scrollTo(0, 300));
  const shown = await ids(page);
  await leave(page);
  const server = await holdList(page);
  await page.goBack();
  await expect(rows(page)).toHaveCount(shown.length);
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(200);
  await expect(page.locator('.wait')).toHaveCount(0);

  // The place is put back over a few frames, which must be over before the focus below moves the page.
  await page.evaluate(() => new Promise((done) => {
    const frame = (n) => (n ? requestAnimationFrame(() => frame(n - 1)) : done());
    frame(5);
  }));
  // Focused while the answer is still on its way, and not to be ticked before it.
  const kept = row(page, shown[4]);
  await kept.focus();
  await page.keyboard.press('x');
  await expect(kept).not.toHaveClass(/picked/);
  const top = await kept.evaluate((el) => el.getBoundingClientRect().top);
  // Not the last: where a further page follows, that one may only have been pushed on to it.
  const gone = shown.at(-2);
  server.answer(without(gone));
  await expect(row(page, gone)).toHaveCount(0);
  await expect(kept).toBeFocused();
  await expect.poll(async () => Math.abs(await kept.evaluate((el) => el.getBoundingClientRect().top) - top)).toBeLessThanOrEqual(1);
  await page.keyboard.press('x');
  await expect(kept).toHaveClass(/picked/);
});

test('going back to a list with a further page takes out what has gone from it', async ({ page }) => {
  const { all, serve } = await longList(page);
  await page.route(LIST, serve);
  await page.goto(ALL);
  await expect(page.locator('.l-open-count')).toHaveText('70 papers');
  await leave(page);
  // As the server does, the page is filled up with the first of the next one.
  const [{ id: gone }] = all.splice(3, 1);
  const last = all[58].id;
  await page.goBack();
  await expect(page.locator('.l-open-count')).toHaveText('69 papers');
  await expect(row(page, gone)).toHaveCount(0);
  await expect(row(page, last)).toHaveCount(1);
});

test('going back to the desk shows it at once, before it is checked', async ({ page }) => {
  await page.goto('/#/library');
  const folders = page.locator('.l-desk [data-key^="folder-"]');
  await expect(folders.first()).toBeVisible();
  await leave(page);
  await page.route(/\/api\/desk\?/, () => {});
  await page.goBack();
  await expect(folders.first()).toBeVisible();
});

test('the question comes although a folder was opened, and the tab left, before what waits was read', async ({ page }) => {
  await page.goto('/#/library');
  const note = page.locator('.l-desk .l-note-paper');
  await expect(note).toBeVisible();
  await leave(page);
  // Settings reads what waits too, which would be taken for the desk's own read.
  await boardRead(page);
  // The desk's own reads of what waits stay on their way; the folder's and the one on coming back to the tab do not.
  let hold = true;
  let asked = 0;
  await page.route('**/api/arrivals', (route) => { asked++; return hold ? undefined : route.continue(); });
  await page.goBack();
  await expect.poll(() => asked).toBe(1);
  hold = false;
  await page.locator('.l-desk [data-key^="folder-"]').first().click();
  await expect(page.locator('.l-open-count')).toHaveText(/papers?$/);
  hold = true;
  const before = asked;
  await page.goBack();
  await expect.poll(() => asked).toBe(before + 1);
  hold = false;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(note).toBeVisible();
});

test.describe('the desk on a phone, with a question up', () => {
  test.use({ viewport: { width: 390, height: 700 } });

  // The place is put back over a few frames.
  const settled = (page) => page.evaluate(() => new Promise((done) => {
    const frame = (n) => (n ? requestAnimationFrame(() => frame(n - 1)) : done(scrollY));
    frame(6);
  }));

  for (const [by, go, back] of [
    ['a paper’s page', async (page) => {
      const id = await page.locator('.l-desk-asked').getAttribute('data-id');
      await page.evaluate((paper) => { location.hash = `#/library?paper=${paper}`; }, id);
      await page.getByRole('dialog').getByRole('link', { name: 'Open', exact: true }).click();
      await expect(page.locator('.doc-title')).toBeVisible();
    }, async (page) => {
      await page.goBack();
      await page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click();
      await expect(page.getByRole('dialog')).toHaveCount(0);
    }],
    ['Activity', async (page) => {
      await page.evaluate(() => { location.hash = '#/activity'; });
      await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
    }, (page) => page.goBack()],
  ]) {
    test(`Back from ${by} leaves the desk where it stood`, async ({ page }) => {
      await page.goto('/#/library');
      const note = page.locator('.l-desk .l-note-paper');
      for (const y of [300, 800]) {
        await expect(note).toBeVisible();
        await page.waitForLoadState('networkidle');
        await page.evaluate((to) => scrollTo(0, to), y);
        expect(await settled(page)).toBe(y);
        await go(page);
        await back(page);
        await expect(note).toBeVisible();
        expect(Math.abs(await settled(page) - y)).toBeLessThanOrEqual(1);
      }
    });
  }
});

test('a kept list is not shown for another search', async ({ page }) => {
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  const server = await holdList(page);
  await page.evaluate(() => { location.hash = '#/library?q=zzzz'; });
  await expect(page.locator('#q')).toHaveValue('zzzz');
  await expect(rows(page)).toHaveCount(0);
  server.answer();
  await expect(page.locator('.l-open h1')).toContainText('zzzz');
  await expect(rows(page)).toHaveCount(0);
});

test('a refused refresh takes the kept list away and forgets it', async ({ page, expectError }) => {
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  const server = await holdList(page);
  await page.goBack();
  await expect(rows(page).first()).toBeVisible();
  expectError(403, '/api/documents');
  server.answer((route) => route.fulfill({ status: 403, json: { error: 'no access' } }));
  await expect(page.getByRole('heading', { name: 'No documents to show yet' })).toBeVisible();
  await expect(rows(page)).toHaveCount(0);

  await leave(page);
  await page.unroute(LIST);
  await holdList(page);
  await page.goBack();
  await expect(page.locator('#q')).toBeAttached();
  await expect(rows(page)).toHaveCount(0);
});

test('"Show more" before the kept list is checked brings the whole list afresh', async ({ page }) => {
  const { all, serve } = await longList(page);
  await page.route(LIST, serve);
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  await page.unroute(LIST);
  const [{ id: gone }] = all.splice(3, 1);
  let asked = 0;
  // The quiet check never answers; what "Show more" asks for does.
  await page.route(LIST, (route) => (asked++ ? serve(route) : undefined));
  await page.goBack();
  await expect(row(page, gone)).toHaveCount(1);
  await page.locator('.l-open-more').click();
  await expect(row(page, gone)).toHaveCount(0);
});

test('a session ended elsewhere takes the kept list away before asking to sign in', async ({ page, expectError }) => {
  await answerFirstPages(page);
  await endsSession(page);
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  await boardRead(page);
  // As signing out in another tab does.
  await page.context().clearCookies();
  for (let i = 0; i < 2; i++) for (const path of ['/api/documents', '/api/facets', '/api/arrivals']) expectError(401, path);
  await page.goBack();
  await expect(page.getByRole('dialog', { name: 'Sign in again' })).toBeVisible();
  await expect(rows(page)).toHaveCount(0);
});

test('a kept list that cannot be checked is taken away, with a way to try again', async ({ page, expectError }) => {
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  const server = await holdList(page);
  await page.goBack();
  await expect(rows(page).first()).toBeVisible();
  expectError(500, '/api/documents');
  server.answer((route) => route.fulfill({ status: 500, json: { error: 'Something went wrong' } }));
  await expect(page.getByRole('heading', { name: 'The library didn’t load' })).toBeVisible();
  await expect(rows(page)).toHaveCount(0);
  await page.unroute(LIST);
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(rows(page).first()).toBeVisible();
});

test('a list refused as signed out is not kept for later', async ({ page, expectError }) => {
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  // Behind a gateway there is no signing in again here, and the page stays.
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { mode: 'sso' } }));
  await page.route(LIST, (route) => route.fulfill({ status: 401, json: { error: 'signed out' } }));
  expectError(401, '/api/documents');
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:filed', { detail: [] })));
  await page.getByRole('button', { name: 'Not now' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await leave(page);
  await page.unroute(LIST);
  await holdList(page);
  await page.goBack();
  await expect(page.locator('#q')).toBeAttached();
  await expect(rows(page)).toHaveCount(0);
});

test('a recovery session is shown no kept list', async ({ page }) => {
  await page.goto(ALL);
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  await holdList(page);
  await page.evaluate(async () => {
    const shell = await window.appModule('shell.js');
    shell.setMe({ ...shell.me(), recovery: true });
    window.drawn = 0;
    new MutationObserver(() => { window.drawn += document.querySelectorAll('.l-open .l-card').length; })
      .observe(document.getElementById('page'), { childList: true, subtree: true });
    location.hash = '#/library';
  });
  await expect(page).toHaveURL(/#\/settings\/account/);
  expect(await page.evaluate(() => window.drawn)).toBe(0);
});

test('a search gone Back to after signing out is not kept for whoever signs in next', async ({ page, standin, expectError }) => {
  await answerFirstPages(page);
  await endsSession(page);
  // Signed out, the page asks who is there.
  expectError(401, '/api/me');
  await page.goto('/#/library?q=invoice');
  await expect(rows(page).first()).toBeVisible();
  // A second entry behind the one signing out takes the place of. The board: a panel would cover the menu on a phone.
  await page.evaluate(() => { location.hash = '#/settings'; });
  await boardRead(page);
  await signOutFromMenu(page);
  // Signing out loads the page anew, after the address has changed: Back only once that is done.
  await expect(page.getByRole('link', { name: 'Use email and password' })).toBeVisible();
  // The page turns this one away at once, which page.goBack reports as a failure. Resolves once it has happened.
  const went = await page.evaluate(() => new Promise((resolve) => {
    addEventListener('hashchange', (e) => resolve(e.newURL), { once: true });
    history.back();
  }));
  expect(went).toContain('q=invoice');
  await expect(page.getByRole('link', { name: 'Use email and password' })).toBeVisible();
  await expect(page).toHaveURL(/#\/login$/);
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'sam');
  await expect(page.locator('#q')).toBeAttached();
  await expect(page).toHaveURL(/#\/library$/);
});

// Where in history the page is. Not history.length: a phone's menu leaves an entry ahead.
const position = (page) => page.evaluate(() => navigation.currentEntry.index);

// Back to the entry rejected just before the one at `then`, where sign-in followed it, and in as alex.
async function backToRejected(page, standin, then) {
  const by = then - 1 - await position(page);
  await page.evaluate((delta) => { setTimeout(() => history.go(delta)); }, by);
  // Turned away at once, sign-in takes the entry after it.
  await expect(async () => expect(await position(page)).toBe(then)).toPass();
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'alex');
  await expect(page.locator('#q')).toBeAttached();
  await expect(page).toHaveURL(/#\/library$/);
}

// Each signs in: on a stand-in of its own, or together they pass the sign-in limit of one minute.
test.describe('signing in from an address', () => {
  test.use({ ownStandin: true });

  for (const [how, openIt] of [
    ['the page was loaded on', async (page, expectError) => {
      await page.context().clearCookies();
      expectError(401, '/api/me');
      await page.goto('/#/library?q=invoice');
    }],
    ['typed after signing out', async (page, expectError) => {
      expectError(401, '/api/me');
      await page.goto('/#/library');
      await expect(desk(page)).toBeVisible();
      await signOutFromMenu(page);
      await expect(page.getByRole('link', { name: 'Use email and password' })).toBeVisible();
      await page.evaluate(() => { location.hash = '#/library?q=invoice'; });
    }],
  ]) {
    test(`the address ${how} with no session is not kept past a later sign-out`, async ({ page, standin, browserName, expectError }) => {
      test.skip(how === 'the page was loaded on' && browserName === 'webkit', 'WebKit puts sign-in in place of an address it loads signed out: nothing to go Back to');
      await answerFirstPages(page);
      await endsSession(page);
      await openIt(page, expectError);
      await expect(page).toHaveURL(/#\/login$/);
      const then = await position(page);
      await page.getByRole('link', { name: 'Use email and password' }).click();
      // Still on its way at the sign-out, the search by meaning would be refused, which the browser logs.
      const heard = page.waitForResponse('**/api/search/close*');
      await signIn(page, standin, 'sam');
      await expect(page).toHaveURL(/#\/library\?q=invoice$/);
      await heard;
      expectError(401, '/api/me');
      // A phone has its account button on the desk alone; what was asked for there is answered first.
      if (page.viewportSize().width < 700) {
        await page.getByRole('button', { name: 'Put away' }).click();
        await page.waitForLoadState('networkidle');
      }
      await signOutFromMenu(page);
      // The page loads anew: its place in history is read once that is done.
      await expect(page.getByRole('link', { name: 'Use email and password' })).toBeVisible();
      await backToRejected(page, standin, then);
    });
  }

  for (const [how, openIt] of [
    ['typed', (page) => page.evaluate(() => { location.hash = '#/library?q=invoice'; })],
    ['loaded from a link', async (page, expectError) => {
      // The page loaded anew asks once more who is there.
      expectError(401, '/api/me');
      await page.goto('about:blank');
      await page.goto('/#/library?q=invoice');
    }],
  ]) {
    test(`an address ${how} after signing out is where signing in goes`, async ({ page, standin, expectError }) => {
      await answerFirstPages(page);
      await endsSession(page);
      expectError(401, '/api/me');
      await page.goto('/#/library');
      await expect(desk(page)).toBeVisible();
      await signOutFromMenu(page);
      await expect(page.getByRole('link', { name: 'Use email and password' })).toBeVisible();
      await openIt(page, expectError);
      await page.getByRole('link', { name: 'Use email and password' }).click();
      await signIn(page, standin, 'sam');
      await expect(page).toHaveURL(/#\/library\?q=invoice$/);
    });
  }
});

test('the Library link of a document opened from a paper large leads back to it', async ({ page }) => {
  // The document's code comes only after its address, as on a slow line.
  let opened;
  const asked = new Promise((resolve) => { opened = resolve; });
  await page.route('**/js/document/side.js', async (route) => { await asked; await route.fallback(); });
  // WebKit holds the page's load event for it.
  await page.goto(ALL, { waitUntil: 'commit' });
  await rows(page).first().click();
  const large = page.getByRole('dialog');
  await large.getByRole('link', { name: 'Open', exact: true }).click();
  await expect(page).toHaveURL(/#\/doc\/\d+/);
  opened();
  await page.getByRole('link', { name: 'Library', exact: true }).and(page.locator('.back')).click();
  await expect(large).toBeVisible();
  await expect(page).toHaveURL(/paper=\d+/);
  await page.goBack();
  await expect(large).toHaveCount(0);
  await expect(page).toHaveURL(/sort=newest$/);
});
