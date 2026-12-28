const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');
const { answerFirstPages, endsSession, signIn, signOutFromMenu, ask, boardRead } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

const rows = (page) => page.locator('#results .entry');
const row = (page, title) => page.locator('#results').getByRole('link', { name: title, exact: true });
const billChip = (page) => page.getByRole('button', { name: /^Bill\s*\d+$/ });

// What Next and Previous walk: the arrivals card first, then the rest of the list, each once.
async function walked(page, ids) {
  const card = await page.locator('#results .arrivals .entry').evaluateAll((els) => els.map((el) => Number(el.dataset.id)));
  return [...new Set([...card, ...ids])];
}

// Makes the list 130 documents long, so that there are pages to keep.
async function longList(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const all = Array.from({ length: 130 }, (_, i) => (documents[i]
    || { ...documents[i % documents.length], id: 1000 + i, title: `Letter ${i}`, status: 'ready' }));
  // The made-up ones have no file: they are answered as a document with no picture is.
  // On the context, which still answers while the page's own routes are taken away as the test ends.
  await page.context().route(/\/api\/documents\/1\d{3}\/thumb(\?|$)/, (route) => route.fulfill({ status: 204 }));
  await page.route(/\/api\/documents\?/, (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, sort: 'newest', next_cursor: to < all.length ? String(to) : '' } });
  });
  return all;
}

async function showAll(page, shown = 130) {
  await page.getByRole('button', { name: 'Show 60 more' }).click();
  await page.getByRole('button', { name: 'Show 10 more' }).click();
  await expect(rows(page)).toHaveCount(shown);
}

// The first row in view once those in view have their own heights. Rows out of sight stand at an estimate, so the
// height scrolled to says nothing of which row is there.
async function reading(page) {
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done)))));
  const id = await rows(page).evaluateAll((els) => els.find((el) => el.getBoundingClientRect().bottom > 0).dataset.id);
  const top = () => page.locator(`#results .entry[data-id="${id}"]`).evaluate((el) => el.getBoundingClientRect().top);
  const before = await top();
  // Within the pixel a scroll position rounds to.
  return () => expect.poll(async () => Math.abs(await top() - before)).toBeLessThanOrEqual(1);
}

test('filters are in the address, and both it and the bare one bring them back', async ({ page }) => {
  await page.goto('/#/library');
  await billChip(page).click();
  await page.getByRole('button', { name: 'Grid' }).click();
  await expect(page).toHaveURL(/#\/library\?type=\d+&view=grid$/);
  await expect(page.locator('#results .page-head').getByText(/\d+ of \d+ documents/)).toBeVisible();
  const address = page.url();
  const count = await rows(page).count();

  await page.reload();
  await expect(page.locator('#results .cards .entry')).toHaveCount(count);

  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(rows(page)).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page).toHaveURL(address);
  await expect(page.locator('#results .cards .entry')).toHaveCount(count);
});

test('the next sign-in starts without the last search', async ({ page, standin, expectError }) => {
  await answerFirstPages(page);
  await page.goto('/#/library');
  await billChip(page).click();
  await expect(page).toHaveURL(/type=/);
  await endsSession(page);
  expectError(401, '/api/me');
  await signOutFromMenu(page);
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'alex');
  await expect(billChip(page)).toHaveAttribute('aria-pressed', 'false');
  await expect(page).not.toHaveURL(/type=/);
});

// Leaves the Library for a page that does not load it again, with its list and place kept.
async function leftLibrary(page) {
  await answerFirstPages(page);
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
  await page.reload();
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
}
const KEPT = ['archive-list', 'archive-place', 'archive-person'];
const stored = (page) => page.evaluate((keys) => keys.filter((k) => sessionStorage.getItem(k) !== null), KEPT);
const search = (page) => page.getByRole('combobox', { name: 'Search' });
async function searched(page) {
  await answerFirstPages(page);
  await page.goto('/#/library');
  // A phone's Search pressed before the list is there is not heard.
  await expect(rows(page).first()).toBeVisible();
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

test('signing out forgets the last search', async ({ page, expectError }) => {
  await leftLibrary(page);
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
});

test('leaving the sign-in question from a search forgets it', async ({ page, expectError }) => {
  await searched(page);
  await page.context().clearCookies();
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
  await expect(rows(page).first()).toBeVisible();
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
  await page.context().clearCookies();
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
    ['sam', '', 'someone else signing in gets the Library plain'],
    ['alex', 'water', 'signing in again after a session expired returns to the search'],
  ]) {
    test(name, async ({ page, standin, expectError }) => {
      await searched(page);
      await page.context().clearCookies();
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
      await expect(rows(page).first()).toBeVisible();
      const box = await searchBox(page);
      // The waits after a key run out only where the test lets the time pass.
      await page.clock.pauseAt(Date.now() + 60_000);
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
        await expect(rows(page)).toHaveCount(found);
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
        await page.evaluate(() => { location.hash = '#/trash'; });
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
  await page.goto('/#/library');
  await showAll(page);
  await row(page, 'Letter 100').scrollIntoViewIfNeeded();
  const stillThere = await reading(page);
  expect(await page.evaluate(() => scrollY)).toBeGreaterThan(1000);
  const list = await page.evaluate(() => JSON.parse(sessionStorage.getItem('archive-list')).value);
  expect(list.ids).toEqual(await walked(page, all.map((d) => d.id)));
  expect(list).toMatchObject({ cursor: '', total: 130 });

  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(rows(page)).toHaveCount(0);
  await page.goBack();
  await expect(rows(page)).toHaveCount(130);
  await stillThere();

  await page.reload();
  await expect(rows(page)).toHaveCount(130);
  await stillThere();
});

test('a reload before the list come back to has been checked keeps its pages', async ({ page }) => {
  await longList(page);
  await page.goto('/#/library');
  await showAll(page);
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(rows(page)).toHaveCount(0);
  // The check is still waiting for its answer as the page goes.
  let hold = true;
  await page.route(/\/api\/documents\?/, (route) => (hold ? undefined : route.fallback()));
  const asked = page.waitForRequest(/\/api\/documents\?/);
  await page.goBack();
  await expect(rows(page)).toHaveCount(130);
  await asked;
  hold = false;
  await page.reload();
  await expect(rows(page)).toHaveCount(130);
});

test('a search cleared just before a reload does not come back', async ({ page }) => {
  await page.goto('/#/library?q=zzzzqq');
  await expect(page.locator('#q')).toHaveValue('zzzzqq');
  await expect(page.getByRole('button', { name: 'Clear search' }).first()).toBeVisible();
  // Leaves this search as the place kept.
  await page.reload();
  await expect(page.getByRole('button', { name: 'Clear search' }).first()).toBeVisible();
  let hold = true;
  await page.route(/\/api\/documents\?/, (route) => (hold ? undefined : route.fallback()));
  const asked = page.waitForRequest(/\/api\/documents\?/);
  await page.getByRole('button', { name: 'Clear search' }).first().click();
  await asked;
  await expect(page).toHaveURL(/#\/library$/);
  hold = false;
  await page.reload();
  await expect(rows(page).first()).toBeVisible();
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
      await expect(page.getByRole('button', { name: /^Account:/ })).toBeVisible();
      await page.keyboard.press('/');
    }
    await page.keyboard.type('wat');
    arrive();
    await expect(page.locator('#q')).toBeFocused();
    await expect(page.locator('#q')).toHaveValue('wat');
    await expect(page.locator('#search-panel')).toBeVisible();
    // The filter that came with the address is still on.
    await expect(page).toHaveURL(/type=1/);
  });
}

test('the refresh keeps pages, focus and scroll, and stops while the tab is hidden', async ({ page }) => {
  const all = await longList(page);
  const arriving = { ...all[0], id: 5000, title: 'On its way', status: 'processing', step: 1 };
  let processing = [arriving];
  let asked = 0;
  await page.route('**/api/arrivals', (route) => {
    asked++;
    return route.fulfill({ json: { processing, needs_look: [], processing_total: processing.length, needs_look_total: 0 } });
  });
  const hide = (hidden) => page.evaluate((value) => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => value });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
  await page.clock.install();
  await page.goto('/#/library');
  // One more row than the list, for the document in the card above it.
  await showAll(page, 131);
  await row(page, 'Letter 100').focus();
  await row(page, 'Letter 100').scrollIntoViewIfNeeded();
  const y = await page.evaluate(() => scrollY);

  await hide(true);
  const before = asked;
  await page.clock.runFor(120_000);
  expect(asked).toBe(before);

  processing = [arriving, { ...arriving, id: 5001, title: 'Also on its way' }];
  await hide(false);
  await expect(row(page, 'Also on its way')).toHaveCount(1);
  await expect(rows(page)).toHaveCount(132);
  await expect(row(page, 'Letter 100')).toBeFocused();
  // The card above grew by a row, and the row being read stayed where it was.
  expect(await page.evaluate(() => scrollY)).toBeGreaterThan(y);
});

test('a search that fails says so, and the old rows are not passed off as its answer', async ({ page, expectError }) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  const count = await rows(page).count();
  expectError(500, '/api/documents');
  let fail = true;
  await page.route(/\/api\/documents\?.*q=/, (route) => (fail ? route.fulfill({ status: 500, json: { error: 'internal error' } }) : route.continue()));
  const search = await searchBox(page);
  await expect(search).toHaveAttribute('maxlength', '200');
  await search.fill('water');
  const alert = page.locator('#results').getByRole('alert');
  await expect(alert).toContainText('The search didn’t go through. The list below is from before.');
  await expect(alert).not.toContainText(/internal error/i);
  await expect(rows(page)).toHaveCount(count);
  fail = false;
  await alert.getByRole('button', { name: 'Try again' }).click();
  await expect(alert).toHaveCount(0);
  await expect(page.getByText('With your words')).toBeVisible();
});

test('a refusal with no full stop does not run into the next sentence', async ({ page, expectError }) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  expectError(400, '/api/documents');
  await page.route(/\/api\/documents\?.*q=/, (route) => route.fulfill({ status: 400, json: { error: 'no such filter (year)' } }));
  await (await searchBox(page)).fill('water');
  await expect(page.locator('#results').getByRole('alert')).toContainText('No such filter (year). The list below is from before.');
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
    await page.goto('/#/library');
    const sorted = (name) => page.getByRole('button', { name: `Sort: ${name}` });
    await sorted('Newest').click();
    await page.getByText('Title A–Z').click();
    await expect(sorted('Title')).toBeVisible();
    await page.evaluate(() => { location.hash = '#/activity'; });
    await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
    await page.reload();
    await page.getByRole('button', { name: 'Show in the Library' }).click();
    // Nothing this person may see needs a look, so there is no sort button: the address says the order.
    await expect(page).toHaveURL(/sort=title/);
    await page.evaluate(() => { location.hash = '#/library?year=2025'; });
    await expect(sorted('Title')).toBeVisible();
  });
});

test('dates the wrong way round are named', async ({ page }) => {
  await page.goto('/#/library?from=2025-02-01&to=2024-01-01');
  await expect(page.locator('#results')).toContainText('The From date is after the To date.');
  await page.getByRole('button', { name: /^Remove From/ }).click();
  await expect(rows(page).first()).toBeVisible();
});

test('the Library link on the Library shows the whole list, and with nothing to take off only goes to the top', async ({ page }) => {
  await longList(page);
  await page.goto('/#/library');
  const link = page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Library' });
  const entries = () => page.evaluate(() => history.length);

  await billChip(page).click();
  await expect(page).toHaveURL(/type=/);
  const filtered = await entries();
  await link.click();
  await expect(billChip(page)).toHaveAttribute('aria-pressed', 'false');
  await expect(page).toHaveURL(/#\/library$/);
  expect(await entries()).toBe(filtered + 1);
  await page.goBack();
  await expect(billChip(page)).toHaveAttribute('aria-pressed', 'true');
  await link.click();
  await expect(billChip(page)).toHaveAttribute('aria-pressed', 'false');

  await showAll(page);
  await page.evaluate(() => scrollTo(0, 2000));
  const before = await entries();
  await link.click();
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(0);
  await expect(rows(page)).toHaveCount(130);
  expect(await entries()).toBe(before);
});

const hidden = (page, value) => page.evaluate((v) => {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => v });
  document.dispatchEvent(new Event('visibilitychange'));
}, value);
const listIds = (page) => page.evaluate(() => JSON.parse(sessionStorage.getItem('archive-list')).value.ids);

// Answers /api/arrivals with whatever is in `now.processing`.
async function arrivals(page, now) {
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing: now.processing, needs_look: [], processing_total: now.processing.length, needs_look_total: 0 },
  }));
}

test('the arrivals dot moves only while something is being processed', async ({ page }) => {
  const [doc] = await longList(page);
  const card = { processing: [], needs_look: [{ ...doc, status: 'needs' }] };
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { ...card, processing_total: card.processing.length, needs_look_total: card.needs_look.length },
  }));
  const dot = page.locator('#results .arrivals-head .dot');
  await page.goto('/#/library');
  await expect(dot).toHaveCSS('animation-name', 'none');
  card.processing = [{ ...doc, id: 5001, status: 'processing', step: 1 }];
  await hidden(page, false);
  await expect(dot).toHaveCSS('animation-name', 'pulse');
});

test('a document that a later page repeats is listed once', async ({ page }) => {
  const all = await longList(page);
  // As after a document was added above: the next page starts one row early.
  await page.route(/\/api\/documents\?.*cursor=60/, (route) => route.fulfill({ json: { documents: all.slice(59, 119), total: 130, sort: 'newest', next_cursor: '' } }));
  await page.goto('/#/library');
  await page.getByRole('button', { name: 'Show 60 more' }).click();
  await expect(rows(page)).toHaveCount(119);
  expect(await listIds(page)).toEqual(await walked(page, all.slice(0, 119).map((d) => d.id)));
});

test('a failed or unfinished search counts nothing for the old rows, and says so where the reader is', async ({ page, expectError }) => {
  await longList(page);
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route(/\/api\/documents\?.*q=/, async (route) => {
    await held;
    await route.fulfill({ status: 500, json: { error: 'The search broke.' } });
  });
  expectError(500, '/api/documents');
  await page.goto('/#/library');
  await showAll(page);
  await expect(page.locator('#results .page-head .sub')).toBeVisible();
  await page.evaluate(() => scrollTo(0, 3000));
  await (await searchBox(page)).fill('water');
  await expect(page.locator('#results .page-head .sub')).toBeHidden();
  await expect(page.locator('#results .group-h .t3').first()).toBeHidden();
  answer();
  const alert = page.locator('#results').getByRole('alert');
  await expect(alert).toContainText('The search didn’t go through.');
  await expect(alert).toBeInViewport();
  await expect(page.locator('#results .page-head .sub')).toBeHidden();
  await expect(page.locator('#results .group-h .t3').first()).toBeHidden();
});

test('a document on the arrivals card that finishes being read does not take the page with it', async ({ page }) => {
  const all = await longList(page);
  all[100] = { ...all[100], status: 'processing', step: 1 };
  const now = { processing: [all[100]] };
  await arrivals(page, now);
  await page.goto('/#/library');
  await showAll(page);
  await page.evaluate(() => scrollTo(0, 120));
  all[100] = { ...all[100], status: 'ready' };
  now.processing = [];
  await hidden(page, false);
  await expect(page.locator('#results .arrivals')).toContainText('All settled');
  expect(await page.evaluate(() => scrollY)).toBeLessThanOrEqual(120);
});

test('a document that moves down the list does not take the page with it', async ({ page }) => {
  const all = await longList(page);
  const now = { processing: [{ ...all[0], id: 5000, title: 'On its way', status: 'processing', step: 1 }] };
  await arrivals(page, now);
  await page.goto('/#/library');
  await showAll(page, 131);
  const moving = all[30];
  await page.locator(`#results .entry[data-id="${moving.id}"]`).evaluate((el) => scrollTo(0, el.getBoundingClientRect().top + scrollY + 1));
  const y = await page.evaluate(() => scrollY);
  // Refiled to the far end, seen with the next change of what is arriving.
  all.splice(30, 1);
  all.splice(110, 0, { ...moving, date: '2001-01-01' });
  now.processing = [...now.processing, { ...now.processing[0], id: 5001, title: 'Also on its way' }];
  await hidden(page, false);
  await expect(row(page, 'Also on its way')).toHaveCount(1);
  // By no more than the rows that came and went.
  expect(Math.abs(await page.evaluate(() => scrollY) - y)).toBeLessThan(200);
});

test('Next and Previous walk the arrivals card first, then the list, each document once', async ({ page }) => {
  const all = await longList(page);
  all[100] = { ...all[100], status: 'processing', step: 1 };
  await arrivals(page, { processing: [all[100], { ...all[2], status: 'processing', step: 1 }] });
  await page.goto('/#/library');
  await expect(page.locator('#results .arrivals .entry')).toHaveCount(2);
  const ids = all.slice(0, 60).map((d) => d.id);
  expect(await listIds(page)).toEqual([all[100].id, all[2].id, ...ids.filter((id) => id !== all[2].id)]);
});

test('a filtered list with a document being read refreshes until it is, and not while hidden', async ({ page }) => {
  const all = await longList(page);
  all[0] = { ...all[0], status: 'processing', step: 1 };
  let asked = 0;
  page.on('request', (r) => { if (r.url().includes('/api/documents?')) asked++; });
  await page.clock.install();
  await page.goto('/#/library?from=2000-01-01');
  await expect(rows(page)).toHaveCount(60);
  await expect(page.locator('#results .entry .state .dot.busy')).toHaveCount(1);

  await hidden(page, true);
  const before = asked;
  await page.clock.runFor(120_000);
  expect(asked).toBe(before);

  all[0] = { ...all[0], status: 'ready' };
  await hidden(page, false);
  await expect(page.locator('#results .entry .state .dot.busy')).toHaveCount(0);
  const done = asked;
  await page.clock.runFor(120_000);
  expect(asked).toBe(done);
});

test('Back and then Forward to the Library finds the place again', async ({ page }) => {
  await longList(page);
  await page.goto('/#/activity');
  await page.evaluate(() => { location.hash = '#/library'; });
  await showAll(page);
  await page.evaluate(() => scrollTo(0, 3000));
  const stillThere = await reading(page);
  await page.goBack();
  await expect(rows(page)).toHaveCount(0);
  await page.goForward();
  await expect(rows(page)).toHaveCount(130);
  await stillThere();
});

test('a refresh behind the open sort menu leaves the focus its way back', async ({ page }) => {
  const now = { processing: [] };
  const all = await longList(page);
  now.processing = [{ ...all[0], id: 5000, title: 'On its way', status: 'processing', step: 1 }];
  await arrivals(page, now);
  await page.goto('/#/library');
  const sort = page.locator('#results').getByRole('button', { name: 'Newest' });
  await sort.press('Enter');
  await expect(page.locator('.menu')).toBeVisible();
  now.processing = [...now.processing, { ...now.processing[0], id: 5001, title: 'Also on its way' }];
  await hidden(page, false);
  await expect(row(page, 'Also on its way')).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(sort).toBeFocused();
});

test('a filtered list asks for itself again only when something finished, and redraws only what changed', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const all = await longList(page);
  all[0] = { ...all[0], status: 'processing', step: 1 };
  const now = { processing: [all[0]] };
  await arrivals(page, now);
  let asked = 0;
  page.on('request', (r) => { if (r.url().includes('/api/documents?')) asked++; });
  await page.clock.install();
  await page.goto('/#/library?from=2000-01-01');
  await expect(rows(page)).toHaveCount(60);
  const chips = page.locator('#results .kinds');
  await chips.evaluate((el) => { el.scrollLeft = 100; });
  // Stands for a selection, or anything else that a redraw would drop.
  const kept = () => page.evaluate(() => Boolean(document.querySelector('#results .entry:nth-of-type(2)').mark));
  await page.evaluate(() => { document.querySelector('#results .entry:nth-of-type(2)').mark = true; });
  const before = asked;
  await page.clock.runFor(16_000);
  expect(asked).toBe(before);
  expect(await kept()).toBe(true);

  // Not among the arrivals any more, yet the list answers the same: nothing is redrawn.
  now.processing = [];
  await page.clock.runFor(6_000);
  await expect.poll(() => asked).toBeGreaterThan(before);
  await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
  expect(await kept()).toBe(true);

  all[0] = { ...all[0], status: 'ready' };
  await page.clock.runFor(31_000);
  await expect(page.locator('#results .entry .state .dot.busy')).toHaveCount(0);
  expect(await chips.evaluate((el) => el.scrollLeft)).toBe(100);
});

for (const [view, where] of [['list', 'just below'], ['grid', 'above']]) {
  test(`coming back holds the row being read in the ${view}, when a document came in ${where} it`, async ({ page }) => {
    const all = await longList(page);
    const now = { processing: [{ ...all[0], id: 5000, title: 'On its way', status: 'processing', step: 1 }] };
    await arrivals(page, now);
    await page.goto(`/#/library?view=${view}`);
    await showAll(page, 131);
    // In a grid, the last of its row: one more document above pushes it on to the next.
    const at = view === 'list' ? 30 : await rows(page).evaluateAll((els) => els.findIndex((el, i) => i > 30
      && els[i + 1].getBoundingClientRect().top > el.getBoundingClientRect().top + 50));
    const id = view === 'list' ? all[at].id : Number(await rows(page).nth(at).getAttribute('data-id'));
    const read = page.locator(`#results .entry[data-id="${id}"]`);
    await read.evaluate((el) => scrollTo(0, el.getBoundingClientRect().top + scrollY + 1));
    await read.evaluate((el) => el.focus({ preventScroll: true }));
    const top = () => read.evaluate((el) => Math.round(el.getBoundingClientRect().top));
    const before = await top();
    all.splice(view === 'list' ? 31 : 5, 0, { ...all[30], id: 1999, title: 'Just in' });
    now.processing = [];
    await hidden(page, false);
    await expect(row(page, 'Just in')).toHaveCount(1);
    // In a grid it is now a row further down, and the page has gone with it.
    expect(Math.abs(await top() - before)).toBeLessThanOrEqual(1);
  });
}

test('a right-to-left name stands on its own in a row', async ({ page }) => {
  const all = await longList(page);
  all[0] = { ...all[0], status: 'ready', date: '2026-01-02', sender: { id: 1, name: 'שלום' } };
  await page.goto('/#/library');
  const first = page.locator(`#results .entry[data-id="${all[0].id}"]`);
  await expect(first.locator('.meta bdi', { hasText: 'שלום' })).toHaveCount(1);
});

test('a very long sender leaves the collection readable in a row', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s rows leave the collection out');
  const all = await longList(page);
  all[0] = { ...all[0], status: 'ready', date: '2026-01-02', sender: { id: 1, name: 'The Mutual Friendly Society '.repeat(8) }, person: { id: 2, name: 'Robin' }, collection: { id: 9, name: 'Medical' } };
  await page.goto('/#/library');
  const name = page.locator(`#results .entry[data-id="${all[0].id}"] .meta > .coll:not(.sep)`);
  await expect(name).toBeVisible();
  expect((await name.boundingBox()).width).toBeGreaterThan(30);
});

for (const view of ['list', 'grid']) {
  // A jump draws rows that have only stood at an estimate, and not every browser holds the view while they grow or shrink.
  test(`Show more in the ${view} is still under a press aimed before the rows around it were drawn`, async ({ page }) => {
    await longList(page);
    await page.goto(`/#/library?view=${view}`);
    await expect(rows(page)).toHaveCount(60);
    const { x, y } = await page.locator('#results .more-row button').evaluate(async (button) => {
      await new Promise((done) => setTimeout(done, 300));
      button.scrollIntoView({ block: 'end' });
      const box = button.getBoundingClientRect();
      await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done, 100))));
      return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
    });
    await page.mouse.click(x, y);
    await expect(rows(page)).toHaveCount(120);
  });

  test(`Show more in the ${view} leaves the rows being read where they are`, async ({ page }) => {
    await longList(page);
    await page.goto(`/#/library?view=${view}`);
    await expect(rows(page)).toHaveCount(60);
    // Read down to the button, so that the rows have been drawn.
    await page.evaluate(async () => {
      for (let y = 0; y < document.documentElement.scrollHeight; y += innerHeight / 2) {
        scrollTo(0, y);
        await new Promise((done) => requestAnimationFrame(() => setTimeout(done, 30)));
      }
    });
    const stillThere = await reading(page);
    // Not a click of the test's own, which scrolls to the button first.
    await page.evaluate(() => document.querySelector('#results .more-row button').click());
    await expect(rows(page)).toHaveCount(120);
    await stillThere();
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
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, id);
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
