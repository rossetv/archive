// What the Library keeps of a visit: its pages and place, its search and order, past a reload, a sign-in and a new paper.
const { test, expect } = require('./support/fixtures');
const { newPDF } = require('./support/documents');
const { searchBox } = require('./support/helpers');
const { readsAnswered } = require('./support/reads');
const { account, answerFirstPages, endsSession, signIn, signOutFromMenu, ask, boardRead, dropSession } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

const cards = (page) => page.locator('.l-open .l-card');
const card = (page, id) => page.locator(`.l-open .l-card[data-id="${id}"]`);
const deskPapers = (page) => page.locator('.l-desk .l-card');
const ALL = '/#/library?sort=newest';
const list = (page) => page.evaluate(() => JSON.parse(sessionStorage.getItem('archive-list'))?.value ?? { ids: [] });
const order = (page) => page.getByRole('button', { name: /^Order: / });
const goto = (page, hash) => page.evaluate((to) => { location.hash = to; }, hash);
const counted = (page, n) => expect(page.locator('.l-open-count')).toHaveText(`${n} papers`);
const heading = (page, name) => page.getByRole('heading', { level: 1, name, exact: true });

async function away(page, screen = 'settings/account') {
  await goto(page, `#/${screen}`);
  await expect(screen === 'activity' ? heading(page, 'Activity') : page.getByRole('dialog', { name: 'You' })).toBeVisible();
  await expect(cards(page)).toHaveCount(0);
}

// Makes the list 130 papers long, so that there are pages to keep.
async function longList(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const all = Array.from({ length: 130 }, (_, i) => (documents[i]
    || { ...documents[i % documents.length], id: 1000 + i, title: `Letter ${i}`, status: 'ready' }));
  // The made-up ones have no file: they are answered as a paper with no picture is.
  // On the context, which still answers while the page's own routes are taken away as the test ends.
  await page.context().route(/\/api\/documents\/1\d{3}\/(thumb|pages\/)/, (route) => route.fulfill({ status: 204 }));
  await page.route(/\/api\/documents\?/, (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, sort: 'newest', next_cursor: to < all.length ? String(to) : '' } });
  });
  return all;
}

// The next ones are asked for as the end comes near.
async function showAll(page, shown = 130) {
  await expect.poll(async () => {
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
    return (await list(page)).ids.length;
  }).toBe(shown);
}

// The first paper in view, once those in view have their own heights. Those out of sight stand at an estimate, so the
// height scrolled to says nothing of which paper is there.
async function reading(page) {
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done)))));
  const id = await cards(page).evaluateAll((els) => els.find((el) => el.getBoundingClientRect().bottom > 0).dataset.id);
  const top = () => card(page, id).evaluate((el) => el.getBoundingClientRect().top);
  const before = await top();
  // Within the pixel a scroll position rounds to.
  return () => expect.poll(async () => Math.abs(await top() - before)).toBeLessThanOrEqual(1);
}

const KEPT = ['archive-list', 'archive-place', 'archive-person'];
const stored = (page) => page.evaluate((keys) => keys.filter((k) => sessionStorage.getItem(k) !== null), KEPT);

test('signing out forgets the last search, and the next sign-in starts on the desk', async ({ page, standin, expectError }) => {
  await answerFirstPages(page);
  await page.goto(ALL);
  await expect(cards(page).first()).toBeVisible();
  await away(page);
  await page.reload();
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
  expect(await stored(page)).toEqual(KEPT);
  // A phone's panel covers the menu. Closing it would load the list again, so on to the board.
  await page.evaluate(() => { location.hash = '#/settings'; });
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await boardRead(page);
  await endsSession(page);
  expectError(401, '/api/me');
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  expect(await stored(page)).toEqual([]);
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'alex');
  await expect(deskPapers(page).first()).toBeVisible();
  await expect(page).toHaveURL(/#\/library$/);
});

async function searched(page) {
  await answerFirstPages(page);
  await page.goto('/#/library');
  // A phone's Search pressed before the desk is there is not heard.
  await expect(deskPapers(page).first()).toBeVisible();
  const box = await searchBox(page);
  // All are waited for: one still on its way as the session ends is refused, which the browser logs.
  const found = ['/api/documents', '/api/facets', '/api/search/close'].map((path) => page.waitForResponse((r) => {
    const url = new URL(r.url());
    return url.pathname === path && url.searchParams.get('q') === 'water';
  }));
  await box.fill('water');
  await Promise.all(found);
  await expect(page).toHaveURL(/q=water/);
}

test('leaving the sign-in question from a search forgets it', async ({ page, expectError }) => {
  await searched(page);
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await page.getByRole('button', { name: 'Leave this page' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  expect(await stored(page)).toEqual([]);
});

// The Library stands for a moment after nobody is signed in, until the address change is heard.
test('words still waiting are not heard by meaning once the sign-in question is left', async ({ page, expectError }) => {
  await page.clock.install({ time: 0 });
  await answerFirstPages(page);
  await page.goto('/#/library');
  await expect(deskPapers(page).first()).toBeVisible();
  const box = await searchBox(page);
  // Stopped, so that the wait after the last key is still running when the question is left.
  await page.clock.pauseAt(60_000);
  let asked = 0;
  page.on('request', (r) => { if (r.url().includes('/api/search/close')) asked++; });
  const listed = page.waitForResponse((r) => r.url().includes('/api/documents?') && r.url().includes('q=water'));
  await box.fill('water');
  await page.clock.runFor(500);
  await listed;
  await expect(page).toHaveURL(/q=water/);
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  const leave = page.getByRole('button', { name: 'Leave this page' });
  await expect(leave).toBeVisible();
  // The wait ends as it can by itself: nobody is signed in any more, and the router has still to hear of the move.
  await page.evaluate(async () => {
    const [{ hurry }, { askingSignIn }] = await Promise.all(['library/meaning.js', 'api.js'].map(window.appModule));
    addEventListener('popstate', async () => {
      if (location.hash !== '#/login') return;
      // In microtasks, which all run before the next task: the one that tells the router.
      while (askingSignIn()) await null;
      hurry();
    });
  });
  await leave.click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  expect(asked).toBe(0);
});

// Each signs in: on a stand-in of its own, or together they pass the sign-in limit of one minute.
test.describe('signing in after a session expired', () => {
  test.use({ ownStandin: true });

  for (const [who, q, name] of [
    ['sam', '', 'someone else signing in gets the desk'],
    ['alex', 'water', 'signing in again after a session expired returns to the search'],
  ]) {
    test(name, async ({ page, standin, expectError }) => {
      await searched(page);
      await dropSession(page);
      expectError(401, '/api/me');
      await page.reload();
      await page.getByRole('link', { name: 'Use email and password' }).click();
      await signIn(page, standin, who);
      await expect(page.locator('#q')).toHaveValue(q);
      await expect(page).toHaveURL(q ? /#\/library\?q=water$/ : /#\/library$/);
    });
  }

  // listed: the words had been read, and only what is close by meaning was still to be asked for.
  // left: the Library is left while the question is up, so nothing is to be sent at all.
  for (const [name, listed, left] of [
    ['words waiting to be read are sent only once signed in again', false, false],
    ['words waiting to be heard by meaning are sent only once signed in again', true, false],
    ['words waiting to be read are dropped where the Library was left at the question', false, true],
  ]) {
    test(name, async ({ page, standin, expectError }) => {
      await answerFirstPages(page);
      await page.clock.install();
      await page.goto('/#/library');
      await expect(deskPapers(page).first()).toBeVisible();
      const box = await searchBox(page);
      // The waits after a key run out only where the test lets the time pass.
      await page.clock.pauseAt(Date.now() + 60_000);
      // The minute that passes sets off a look for what has come, refused if still on its way as the session ends.
      await readsAnswered(page);
      const sent = [];
      page.on('request', (r) => { if (r.url().includes('/api/search/')) sent.push(new URL(r.url()).pathname); });
      const end = async () => {
        await page.context().clearCookies();
        expectError(401, '/api/trash');
        await ask(page, '/api/trash');
        await expect(page.getByRole('dialog', { name: 'Sign in again' })).toBeVisible();
      };
      if (listed) {
        // Fetched while signed in, and let in under the question.
        let release;
        const held = new Promise((resolve) => { release = resolve; });
        let fetched;
        const answered = new Promise((resolve) => { fetched = resolve; });
        const facets = page.waitForResponse((r) => r.url().includes('/api/facets?') && r.url().includes('q=water'));
        await page.route(/\/api\/documents\?.*q=water/, async (route) => {
          const response = await route.fetch();
          fetched((await response.json()).documents.length);
          await held;
          await route.fulfill({ response });
        });
        await box.fill('water');
        // Long enough for the words to be read, and not for them to be heard by meaning.
        await page.clock.runFor(200);
        const found = await answered;
        await facets;
        await end();
        release();
        await expect(page.locator('.l-open-list .l-card')).toHaveCount(found);
      } else {
        await box.fill('water');
        await end();
      }
      const before = sent.length;
      // Past the wait after the last key, at the end of which either would be sent.
      await page.clock.runFor(1500);
      // Whatever was sent by then has been heard of once a later request is answered.
      await page.evaluate(() => fetch('/healthz'));
      expect(sent.slice(before)).toEqual([]);
      await page.clock.resume();
      if (left) {
        // Refused too, and held at the same question.
        expectError(401, '/api/trash');
        await goto(page, '#/trash');
        await signIn(page.getByRole('dialog', { name: 'Sign in again' }), standin, 'alex');
        await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
        expect(sent.slice(before)).toEqual([]);
        return;
      }
      const wanted = listed ? '/api/search/close' : '/api/search/read';
      const next = page.waitForRequest((r) => new URL(r.url()).pathname === wanted);
      await signIn(page.getByRole('dialog', { name: 'Sign in again' }), standin, 'alex');
      await next;
    });
  }
});

test('a link opened by someone signed out still leads there after signing in', async ({ page, standin, expectError }) => {
  await answerFirstPages(page);
  await page.context().clearCookies();
  expectError(401, '/api/me');
  await page.goto('/#/library?q=water');
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'sam');
  await expect(page.locator('#q')).toHaveValue('water');
});

test('coming back finds the pages loaded and the place in them, also after a reload', async ({ page }) => {
  const all = await longList(page);
  await page.goto(ALL);
  await showAll(page);
  await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight * 0.6));
  const stillThere = await reading(page);
  expect(await page.evaluate(() => scrollY)).toBeGreaterThan(500);
  expect(await list(page)).toMatchObject({ ids: all.map((d) => d.id), cursor: '', total: 130 });

  await away(page, 'activity');
  await page.goBack();
  await stillThere();
  expect((await list(page)).ids).toHaveLength(130);

  await page.reload();
  await stillThere();
  expect((await list(page)).ids).toHaveLength(130);
});

test('a reload before the list come back to has been checked keeps its pages', async ({ page }) => {
  await longList(page);
  await page.goto(ALL);
  await showAll(page);
  await away(page, 'activity');
  // The check is still waiting for its answer as the page goes.
  let hold = true;
  await page.route(/\/api\/documents\?/, (route) => (hold ? undefined : route.fallback()));
  const asked = page.waitForRequest(/\/api\/documents\?/);
  await page.goBack();
  await expect(cards(page).first()).toBeVisible();
  await asked;
  hold = false;
  await page.reload();
  await expect(cards(page).first()).toBeVisible();
  await expect.poll(async () => (await list(page)).ids.length).toBe(130);
});

test('a search cleared just before a reload does not come back', async ({ page }) => {
  await page.goto('/#/library?q=zzzzqq');
  await expect(page.locator('#q')).toHaveValue('zzzzqq');
  const clear = page.getByRole('button', { name: 'Clear search' }).first();
  await expect(clear).toBeVisible();
  // Leaves this search as the place kept.
  await page.reload();
  await expect(clear).toBeVisible();
  let hold = true;
  await page.route(/\/api\/desk\?/, (route) => (hold ? undefined : route.fallback()));
  const asked = page.waitForRequest(/\/api\/desk\?/);
  await clear.click();
  await asked;
  await expect(page).toHaveURL(/#\/library$/);
  hold = false;
  await page.reload();
  await expect(deskPapers(page).first()).toBeVisible();
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('#q')).toHaveValue('');
});

for (const [how, width] of [['the Search button', 390], ['the / key', 1280]]) {
  test(`${how} pressed before the Library is there opens its search, with what was typed meanwhile`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    let arrive;
    const arrived = new Promise((done) => { arrive = done; });
    await page.route('**/js/library.js', async (route) => { await arrived; await route.continue(); });
    // WebKit counts the held script as part of the page's loading.
    await page.goto('/#/library?type=1', { waitUntil: 'commit' });
    if (width < 700) {
      const search = page.getByRole('button', { name: 'Search', exact: true });
      await search.click();
      // And again, as where a press on a button leaves the focus alone.
      await search.evaluate((el) => el.click());
    } else {
      await expect(account(page)).toBeVisible();
      await page.keyboard.press('/');
    }
    await page.keyboard.type('wat');
    arrive();
    await expect(page.locator('#q')).toBeFocused();
    await expect(page.locator('#q')).toHaveValue('wat');
    // The filter that came with the address is still on.
    await expect(page).toHaveURL(/type=1/);
  });
}

const hidden = (page, value) => page.evaluate((v) => {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => v });
  document.dispatchEvent(new Event('visibilitychange'));
}, value);

// Answers /api/arrivals with whatever is in `now.processing`.
async function arrivals(page, now) {
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing: now.processing, needs_look: [], processing_total: now.processing.length, needs_look_total: 0 },
  }));
}
const arriving = (like, id, title) => ({ ...like, id, title, status: 'processing', step: 1 });
const topOf = (locator) => locator.evaluate((el) => Math.round(el.getBoundingClientRect().top));
// From the top, where the paper is in the page.
async function scrolledTo(page, id) {
  await page.evaluate(() => scrollTo(0, 0));
  await card(page, id).evaluate((el) => scrollTo(0, el.getBoundingClientRect().top + scrollY - 1));
}

for (const view of ['', 'lines']) {
  const how = view || 'pictures';

  test(`a paper arriving moves nothing being read in ${how}, keeps the focus, and is not asked for while hidden`, async ({ page }) => {
    const all = await longList(page);
    const now = { processing: [arriving(all[0], 5000, 'On its way')] };
    let asked = 0;
    await arrivals(page, now);
    page.on('request', (r) => { if (r.url().includes('/api/arrivals')) asked++; });
    await page.clock.install();
    await page.goto(`${ALL}${view && `&view=${view}`}`);
    await showAll(page);
    // In pictures, the last of its row: one more paper above pushes it on to the next.
    await page.evaluate(() => scrollTo(0, 0));
    await expect(card(page, all[0].id).first()).toBeAttached();
    const at =view ? 30 : await cards(page).evaluateAll((els) => els.findIndex((el, i) => i > 20
      && els[i + 1].getBoundingClientRect().top > el.getBoundingClientRect().top + 50));
    const id = view ? all[at].id : Number(await cards(page).nth(at).getAttribute('data-id'));
    const read = card(page, id);
    await scrolledTo(page, id);
    await read.evaluate((el) => el.focus({ preventScroll: true }));
    const before = await topOf(read);

    await hidden(page, true);
    const soFar = asked;
    await page.clock.runFor(120_000);
    expect(asked).toBe(soFar);

    all.unshift({ ...all[3], id: 1999, title: 'Just in' });
    now.processing = [...now.processing, arriving(all[1], 5001, 'Also on its way')];
    await hidden(page, false);
    await counted(page, 131);
    await expect(read).toBeFocused();
    await expect.poll(async () => Math.abs(await topOf(read) - before)).toBeLessThanOrEqual(1);
  });

  test(`a paper refiled further down the list stays where it is being read in ${how}`, async ({ page }) => {
    const all = await longList(page);
    const now = { processing: [arriving(all[0], 5000, 'On its way')] };
    await arrivals(page, now);
    await page.goto(`${ALL}${view && `&view=${view}`}`);
    await showAll(page);
    const moving = all[30];
    await scrolledTo(page, moving.id);
    const before = await topOf(card(page, moving.id));
    // Refiled to the far end, seen with the next change of what is arriving.
    all.splice(30, 1);
    all.splice(110, 0, { ...moving, title: 'Refiled', date: '2001-01-01' });
    now.processing = [...now.processing, arriving(all[1], 5001, 'Also on its way')];
    await hidden(page, false);
    await expect(card(page, moving.id)).toContainText('Refiled');
    expect((await list(page)).ids.indexOf(moving.id)).toBe(30);
    await expect.poll(async () => Math.abs(await topOf(card(page, moving.id)) - before)).toBeLessThanOrEqual(1);
  });
}

test('a paper that finishes being read is drawn again where it is, and the page does not move', async ({ page }) => {
  const all = await longList(page);
  all[20] = { ...all[20], status: 'processing', step: 1 };
  const now = { processing: [all[20]] };
  await arrivals(page, now);
  await page.goto(ALL);
  await showAll(page);
  await scrolledTo(page, all[10].id);
  const before = await topOf(card(page, all[10].id));
  all[20] = { ...all[20], status: 'ready' };
  now.processing = [];
  await hidden(page, false);
  await expect(card(page, all[20].id).locator('.l-card-step')).toHaveCount(0);
  expect(Math.abs(await topOf(card(page, all[10].id)) - before)).toBeLessThanOrEqual(1);
});

test('a filtered list with a paper being read refreshes until it is, and not while hidden', async ({ page }) => {
  const all = await longList(page);
  all[0] = { ...all[0], status: 'processing', step: 1 };
  let asked = 0;
  page.on('request', (r) => { if (r.url().includes('/api/documents?')) asked++; });
  await page.clock.install();
  await page.goto('/#/library?from=2000-01-01');
  await expect(page.locator('.l-open .l-card-step')).toHaveCount(1);

  await hidden(page, true);
  const before = asked;
  await page.clock.runFor(120_000);
  expect(asked).toBe(before);

  all[0] = { ...all[0], status: 'ready' };
  await hidden(page, false);
  await expect(page.locator('.l-open .l-card-step')).toHaveCount(0);
  const done = asked;
  await page.clock.runFor(120_000);
  expect(asked).toBe(done);
});

test('a filtered list asks for itself again only when something finished, and redraws only what changed', async ({ page }) => {
  const all = await longList(page);
  all[0] = { ...all[0], status: 'processing', step: 1 };
  const now = { processing: [all[0]] };
  await arrivals(page, now);
  let asked = 0;
  page.on('request', (r) => { if (r.url().includes('/api/documents?')) asked++; });
  await page.clock.install();
  await page.goto('/#/library?from=2000-01-01');
  await expect(card(page, all[1].id)).toBeVisible();
  // Stands for a picking, or anything else that a redraw would drop.
  const kept = () => card(page, all[1].id).evaluate((el) => Boolean(el.mark));
  await card(page, all[1].id).evaluate((el) => { el.mark = true; });
  const before = asked;
  await page.clock.runFor(16_000);
  expect(asked).toBe(before);
  expect(await kept()).toBe(true);

  // Not among the arrivals any more, yet the list answers the same: nothing is redrawn.
  now.processing = [];
  await page.clock.runFor(6_000);
  await expect.poll(() => asked).toBeGreaterThan(before);
  await expect(page.locator('.l-open')).not.toHaveAttribute('aria-busy');
  expect(await kept()).toBe(true);

  all[0] = { ...all[0], status: 'ready' };
  await page.clock.runFor(31_000);
  await expect(page.locator('.l-open .l-card-step')).toHaveCount(0);
  expect(await kept()).toBe(true);
});

test('a refresh behind the open order menu leaves the focus its way back', async ({ page }) => {
  const all = await longList(page);
  const now = { processing: [arriving(all[0], 5000, 'On its way')] };
  await arrivals(page, now);
  await page.goto(ALL);
  await order(page).press('Enter');
  await expect(page.locator('.menu')).toBeVisible();
  all.unshift({ ...all[3], id: 1999, title: 'Just in' });
  now.processing = [...now.processing, arriving(all[1], 5001, 'Also on its way')];
  await hidden(page, false);
  await counted(page, all.length);
  await page.keyboard.press('Escape');
  await expect(order(page)).toBeFocused();
});

test('a search that fails says so, and the old papers are not passed off as its answer', async ({ page, expectError }) => {
  await page.goto(ALL);
  await expect(cards(page).first()).toBeVisible();
  const count = await cards(page).count();
  expectError(500, '/api/documents');
  let fail = true;
  await page.route(/\/api\/documents\?.*q=/, (route) => (fail ? route.fulfill({ status: 500, json: { error: 'internal error' } }) : route.continue()));
  const search = await searchBox(page);
  await expect(search).toHaveAttribute('maxlength', '200');
  await search.fill('water');
  const alert = page.locator('.l-open').getByRole('alert');
  await expect(alert).toContainText('The search didn’t go through. The list below is from before.');
  await expect(alert).not.toContainText(/internal error/i);
  await expect(cards(page)).toHaveCount(count);
  fail = false;
  await alert.getByRole('button', { name: 'Try again' }).click();
  await expect(alert).toHaveCount(0);
});

test('a refusal with no full stop does not run into the next sentence', async ({ page, expectError }) => {
  await page.goto(ALL);
  await expect(cards(page).first()).toBeVisible();
  expectError(400, '/api/documents');
  await page.route(/\/api\/documents\?.*q=/, (route) => route.fulfill({ status: 400, json: { error: 'no such filter (year)' } }));
  await (await searchBox(page)).fill('water');
  await expect(page.locator('.l-open').getByRole('alert')).toContainText('No such filter (year). The list below is from before.');
});

test('a failed or unfinished search counts nothing for the old papers, and says so where the reader is', async ({ page, expectError }) => {
  await longList(page);
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route(/\/api\/documents\?.*q=/, async (route) => {
    await held;
    await route.fulfill({ status: 500, json: { error: 'The search broke.' } });
  });
  expectError(500, '/api/documents');
  await page.goto(ALL);
  await showAll(page);
  await page.evaluate(() => scrollTo(0, 3000));
  await (await searchBox(page)).fill('water');
  const counts = page.locator('.l-open-count, .l-find-count').filter({ visible: true });
  await expect(counts).toHaveCount(0);
  answer();
  const alert = page.locator('.l-open').getByRole('alert');
  await expect(alert).toContainText('The search didn’t go through.');
  await expect(alert).toBeInViewport();
  await expect(counts).toHaveCount(0);
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('finds the chosen order behind a link with none, and behind Activity after a reload', async ({ page }) => {
    // Nothing to review, so Activity offers the list instead.
    await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/activity**', async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      await route.fulfill({ response, json: { ...json, needs_look: [{ id: 1, title: 'Letter', file: 'a.pdf', status: 'needs', cause: 'failed' }], needs_look_total: 1 } });
    });
    await page.goto(ALL);
    await order(page).click();
    await page.getByText('Title, A to Z').click();
    await expect(order(page)).toHaveAccessibleName('Order: Title, A to Z');
    await away(page, 'activity');
    await page.reload();
    await page.getByRole('link', { name: 'Show in the Library' }).click();
    // The address says the order.
    await expect(page).toHaveURL(/sort=title/);
    await goto(page, '#/library?year=2025');
    await expect(order(page)).toHaveAccessibleName('Order: Title, A to Z');
  });
});

test('dates the wrong way round are named', async ({ page }) => {
  await page.goto('/#/library?from=2025-02-01&to=2024-01-01');
  await expect(page.locator('.l-open')).toContainText('The From date is after the To date.');
  await page.getByRole('button', { name: /^Take off From/ }).click();
  await expect(cards(page).first()).toBeVisible();
});

test('the Library link on the desk only goes to the top', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 300 });
  await page.goto('/#/library');
  await expect(deskPapers(page).first()).toBeVisible();
  await page.evaluate(() => scrollTo(0, 200));
  const entries = await page.evaluate(() => history.length);
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Library' }).click();
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(0);
  expect(await page.evaluate(() => history.length)).toBe(entries);
});

test('a paper that a later page repeats is listed once', async ({ page }) => {
  const all = await longList(page);
  // As after a paper was added above: the next page starts one early.
  await page.route(/\/api\/documents\?.*cursor=60/, (route) => route.fulfill({ json: { documents: all.slice(59, 119), total: 130, sort: 'newest', next_cursor: '' } }));
  await page.goto(ALL);
  await showAll(page, 119);
  expect((await list(page)).ids).toEqual(all.slice(0, 119).map((d) => d.id));
});

test('Back and then Forward to the Library finds the place again', async ({ page }) => {
  await longList(page);
  await page.goto('/#/activity');
  await goto(page, '#/library?sort=newest');
  await showAll(page);
  await page.evaluate(() => scrollTo(0, 3000));
  const stillThere = await reading(page);
  await page.goBack();
  await expect(cards(page)).toHaveCount(0);
  await page.goForward();
  await stillThere();
  expect((await list(page)).ids).toHaveLength(130);
});

test('the paper being read stays put as the window widens and on the way back up', async ({ page }) => {
  // Some fifty steps, each of which waits for the page to be drawn twice.
  test.slow();
  await page.setViewportSize({ width: 1010, height: 600 });
  const all = await longList(page);
  // Taller than those further down, so that what the first ones take can only be guessed from there.
  for (const d of all.slice(0, 60)) d.title = 'A letter about the boiler, the roof and the garden wall';
  await page.goto(ALL);
  await showAll(page);
  await expect(card(page, all[0].id)).toHaveCount(0);
  const stillThere = await reading(page);
  // The place is noted a moment after the scrolling has settled, which nothing on the page says.
  await page.waitForTimeout(150);
  await page.setViewportSize({ width: 1280, height: 600 });
  await stillThere();
  const moved = await page.evaluate(async () => {
    const top = (el) => el.getBoundingClientRect().top;
    let most = 0;
    while (scrollY > 0) {
      const el = [...document.querySelectorAll('.l-open .l-card')].find((c) => c.getBoundingClientRect().bottom > 0);
      const by = Math.min(200, scrollY);
      const to = top(el) + by;
      scrollBy(0, -by);
      await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done))));
      most = Math.max(most, Math.abs(top(el) - to));
    }
    return most;
  });
  // A scroll position rounds to a pixel, and so does what is put right.
  expect(moved).toBeLessThan(2);
  await expect(card(page, all[0].id)).toBeInViewport();
});

test('a right-to-left name stands on its own in a line', async ({ page }) => {
  const all = await longList(page);
  all[0] = { ...all[0], status: 'ready', date: '2026-01-02', sender: { id: 1, name: 'שלום' } };
  await page.goto(`${ALL}&view=lines`);
  await expect(card(page, all[0].id).locator('bdi', { hasText: 'שלום' })).toHaveCount(1);
});

test('a very long sender leaves the folder readable in a line', async ({ page }) => {
  const all = await longList(page);
  all[0] = { ...all[0], status: 'ready', date: '2026-01-02', sender: { id: 1, name: 'The Mutual Friendly Society '.repeat(8) }, people: [], collection: { id: 9, name: 'Medical' } };
  await page.goto(`${ALL}&view=lines`);
  const name = card(page, all[0].id).locator('bdi', { hasText: 'Medical' });
  await expect(name).toBeVisible();
  // Whole, and within the line: it is the sender that is cut.
  expect(await name.evaluate((el) => el.parentElement.scrollWidth - el.parentElement.clientWidth)).toBeLessThanOrEqual(0);
  const box = await name.boundingBox();
  const who = await card(page, all[0].id).locator('.l-card-who').boundingBox();
  expect(box.x + box.width).toBeLessThanOrEqual(who.x + who.width + 1);
});

for (const view of ['', 'lines']) {
  // A jump draws papers that have only stood at an estimate, and not every browser holds the view while they grow or shrink.
  test(`Show more in ${view || 'pictures'} is still under a press aimed before the papers around it were drawn`, async ({ page }) => {
    await longList(page);
    // Held back, so that the next ones are asked for by the press alone.
    await page.addInitScript(() => Object.defineProperty(window, 'scrollY', { configurable: true, get: () => 0 }));
    await page.goto(`${ALL}${view && `&view=${view}`}`);
    await expect.poll(async () => (await list(page)).ids.length).toBe(60);
    const { x, y } = await page.locator('.l-open-more').evaluate(async (button) => {
      await new Promise((done) => setTimeout(done, 300));
      button.scrollIntoView({ block: 'end' });
      const box = button.getBoundingClientRect();
      await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done, 100))));
      return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
    });
    await page.mouse.click(x, y);
    await expect.poll(async () => (await list(page)).ids.length).toBe(120);
  });
}

// The Library's code, held on its way until let in, or answered as not there.
async function slowLibrary(page) {
  let arrive;
  const arrived = new Promise((done) => { arrive = done; });
  await page.route('**/js/library.js', async (route) => {
    if (await arrived === 'lost') await route.fulfill({ status: 404 });
    else await route.continue();
  });
  return (how) => arrive(how);
}

test('the box holding the keyboard for a search goes when the Library cannot load', async ({ page, expectError }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const arrive = await slowLibrary(page);
  await page.goto('/#/activity');
  // What the page itself says of the failure.
  await page.evaluate(() => { console.error = () => {}; });
  // WebKit asks again for what failed.
  expectError(404, '/js/library.js');
  expectError(404, '/js/library.js');
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  const box = page.getByRole('searchbox', { name: 'Search' });
  await expect(box).toBeFocused();
  // No answer, so that the card is not reloaded away.
  await page.route('**/healthz', () => {});
  arrive('lost');
  await expect(page.getByRole('heading', { name: 'Can’t reach the archive' })).toBeVisible();
  await expect(box).toHaveCount(0);
});

test('a search given up for another page leaves no box holding the keyboard', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  const arrive = await slowLibrary(page);
  await page.goto('/#/activity');
  const [{ id }] = (await (await page.request.get('/api/documents?limit=1')).json()).documents;
  await goto(page, `#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toBeVisible();
  await page.keyboard.press('/');
  const box = page.getByRole('searchbox', { name: 'Search' });
  await expect(box).toBeFocused();
  // The Library is being opened: Back any sooner is a move that never left.
  await expect(page).toHaveTitle(/^Library/);
  await page.goBack();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await expect(box).toHaveCount(0);
  arrive();
});

test.describe('after "Show" has shown what was added', () => {
  test.use({ ownStandin: true });

  // Adds two files from where the page is, and follows the message's Show.
  async function addAndShow(page, standin) {
    const files = [newPDF(standin), newPDF(standin)].map((f) => ({ name: f.name, bytes: [...f.buffer] }));
    await page.evaluate(async (list) => (await window.appModule('upload.js')).uploadFiles(list.map(({ name, bytes }) => new File([new Uint8Array(bytes)], name, { type: 'application/pdf' }))), files);
    await page.locator('.toast:not(.leaving)').getByRole('button', { name: 'Show', exact: true }).click({ timeout: 30_000 });
    await expect(order(page)).toHaveAccessibleName('Order: Recently added');
  }

  for (const reloaded of ['on the list Show led to', 'on another screen']) {
    test(`the order chosen by hand comes back, with a reload ${reloaded}`, async ({ page, standin }) => {
      await page.goto(ALL);
      await order(page).click();
      await page.getByText('Title, A to Z').click();
      await expect(order(page)).toHaveAccessibleName('Order: Title, A to Z');
      await addAndShow(page, standin);
      if (reloaded === 'on the list Show led to') await page.reload();
      await expect(order(page)).toHaveAccessibleName('Order: Recently added');
      await away(page, 'activity');
      if (reloaded === 'on another screen') await page.reload();
      await goto(page, '#/library?year=2025');
      await expect(order(page)).toHaveAccessibleName('Order: Title, A to Z');
    });
  }

  test('Back past a document that something was added from returns to the order the list had', async ({ page, standin }) => {
    await page.goto(ALL);
    const id = await cards(page).first().getAttribute('data-id');
    await goto(page, `#/doc/${id}`);
    await expect(page.getByRole('toolbar', { name: 'Document' })).toBeVisible();
    await addAndShow(page, standin);
    await page.goBack();
    await expect(page.getByRole('toolbar', { name: 'Document' })).toBeVisible();
    await page.goBack();
    await expect(order(page)).toHaveAccessibleName('Order: Newest first');
    await expect(heading(page, 'All papers')).toBeVisible();
  });
});
