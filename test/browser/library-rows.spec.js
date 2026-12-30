// What one paper says of itself as it lies, and how a spread of them is laid.
const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });

const card = (page, id) => page.locator(`.l-open .l-card[data-id="${id}"]`);
const patch = (page, doc) => page.evaluate(async (d) => (await window.appModule('library/card.js')).patchRow(d), doc);
const year = new Date().getFullYear();
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');

// Made-up papers in place of the server's, on the address asked for.
async function show(page, docs, address = '/#/library?sort=newest') {
  const { documents: [like] } = await (await page.request.get('/api/documents?limit=1')).json();
  const all = docs.map((d, i) => ({
    ...like, id: 1000 + i, title: `Letter ${i}`, status: 'ready', cause: undefined, match: undefined, amount: undefined, own: undefined,
    sender: { id: 1, name: 'Acme Energy' }, date: '2020-03-05', ...d,
  }));
  await page.route(/\/api\/documents\/\d+\/(thumb|pages\/)/, (route) => route.fulfill({ contentType: 'image/png', body: PNG }));
  await page.route(/\/api\/documents\?/, (route) => route.fulfill({ json: { documents: all, total: all.length, sort: 'newest', next_cursor: '' } }));
  await page.goto(address);
  await expect(card(page, 1000)).toBeVisible();
  return all;
}

test('a changed paper redraws its own card and leaves focus on it', async ({ page }) => {
  const [first] = await show(page, [{}, {}, {}, {}]);
  await card(page, 1000).focus();
  await card(page, 1001).evaluate((el) => { el.dataset.untouched = '1'; });
  await patch(page, { ...first, title: 'Renamed letter' });
  await expect(card(page, 1000)).toContainText('Renamed letter');
  await expect(card(page, 1000)).toBeFocused();
  await expect(card(page, 1001)).toHaveAttribute('data-untouched', '1');
});

test('under its picture stand the date, the year only if another, and the amount', async ({ page, isMobile }) => {
  await show(page, [{ date: `${year}-03-05`, amount: { figure: '132.08', currency: 'GBP' } }, {}, { date: '' }, {}]);
  await expect(card(page, 1000).locator('.l-card-said')).toHaveText(isMobile ? '5 Mar · £132.08' : 'Acme Energy · 5 Mar · £132.08');
  await expect(card(page, 1001).locator('.l-card-said')).toHaveText('5 Mar 2020');
  await expect(card(page, 1002).locator('.l-card-said')).toHaveText('No date');
});

test('the date on a card stays in one piece, however little room there is', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  const said = page.locator('.l-open .l-card-said').first();
  await expect(said).toContainText(/\d{1,2} [A-Z][a-z]{2}/);
  const lines = await said.evaluate((el) => {
    el.style.width = '3ch';
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    for (let node = walk.nextNode(); node; node = walk.nextNode()) {
      const date = node.data.match(/\d{1,2} [A-Z][a-z]{2}( \d{4})?/);
      if (!date) continue;
      const range = document.createRange();
      range.setStart(node, date.index);
      range.setEnd(node, date.index + date[0].length);
      return new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size;
    }
    return 0;
  });
  expect(lines).toBe(1);
});

test('the attribute the household shows stands on cards and on lines, a date saying which it is', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    const attributes = [...me.attributes.map((a) => ({ ...a, on_rows: false })), { key: 'renews', name: 'Renews', kind: 'date', on_rows: true }];
    await route.fulfill({ response, json: { ...me, attributes } });
  });
  const own = { key: 'renews', kind: 'date', date: '2021-04-09' };
  await show(page, [{ own, amount: { figure: '132.08', currency: 'GBP' } }, {}, {}, {}]);
  const said = card(page, 1000).locator('.l-card-said');
  await expect(said).toContainText('Renews 9 Apr 2021');
  await expect(said).not.toContainText('132.08');
  await page.evaluate(() => { location.hash = '#/library?sort=newest&view=lines'; });
  await expect(page.locator('.l-open .l-card-line').first().locator('.l-card-said')).toContainText('Renews 9 Apr 2021');
});

test('a long value the household shows is cut within its card', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    const attributes = [...me.attributes.map((a) => ({ ...a, on_rows: false })), { key: 'ref', name: 'Reference', kind: 'text', on_rows: true }];
    await route.fulfill({ response, json: { ...me, attributes } });
  });
  const text = 'ACME-ENERGY-HOUSEHOLD-SUPPLY-CONTRACT-NUMBER-0001';
  await show(page, [{}, { own: { key: 'ref', kind: 'text', text } }, {}, {}]);
  const value = card(page, 1001).locator('.l-card-extra');
  await expect(value).toHaveAttribute('title', text);
  expect(await value.evaluate((el) => el.scrollWidth > el.clientWidth && el.getBoundingClientRect().right <= el.closest('.l-card').getBoundingClientRect().right + 1)).toBe(true);
});

test('the large first paper comes only with more than three, and never on a phone', async ({ page, isMobile }) => {
  await show(page, [{}, {}, {}, {}]);
  await expect(page.locator('.l-open .l-card-lead')).toHaveCount(isMobile ? 0 : 1);
});

test('all papers, more than a screen of them, are read by month', async ({ page }) => {
  await show(page, Array.from({ length: 14 }, (_, i) => ({ date: i < 9 ? '2020-03-05' : '2020-02-05' })));
  await expect(page.locator('.l-open .l-card-lead')).toHaveCount(0);
  await expect(page.locator('.l-open h2.l-card-mon')).toHaveText(['March 2020', 'February 2020']);
});

test('a search marks the words through their accents and says the page they stand on', async ({ page }) => {
  await show(page, [
    { title: 'Électricité 2020', match: { text: 'Une facture', ranges: [], page: 1 } },
    { title: 'Home insurance', match: { text: 'covers the electricite meter', ranges: [[11, 22]], page: 3 } },
  ], '/#/library?q=electricite');
  await expect(card(page, 1000).locator('.l-card-title mark')).toHaveText('Électricité');
  // The title says the word, so no line of the page need.
  await expect(card(page, 1000).locator('.l-card-found')).toHaveCount(0);
  await expect(card(page, 1001).locator('.l-card-found')).toContainText('Page 3 · ');
  await expect(card(page, 1001).locator('.l-card-found mark')).toHaveText('electricite');
});

test('a paper that needs a look says why, and one being read says its step', async ({ page }) => {
  await show(page, [{ status: 'needs', reason: 'Who is it from?' }, { status: 'processing', step: 1, title: '', file: 'scan-0112.pdf' }]);
  await expect(card(page, 1000).locator('.l-card-needs')).toHaveAttribute('title', 'Who is it from?');
  await expect(card(page, 1001)).toContainText('scan-0112.pdf');
  await expect(card(page, 1001)).toContainText('Reading text');
});

test('as lines, a paper keeps the slip that says it needs a look', async ({ page }) => {
  await show(page, [{ status: 'needs', reason: 'Who is it from?' }], '/#/library?sort=newest&view=lines');
  await expect(card(page, 1000).locator('.l-card-needs')).toBeVisible();
});

test('as lines, a paper says who it is from and for, but not the Household or the folder that is open', async ({ page }) => {
  const household = { id: 2, name: 'Alex Example' };
  const car = { id: 9, name: 'Car' };
  await show(page, [
    { type: { id: 1, name: 'Bill' }, people: [household], collection: car },
    { type: undefined, people: [{ id: 3, name: 'Household' }], collection: { id: 2, name: 'Household' } },
  ], '/#/library?sort=newest&view=lines');
  await expect(card(page, 1000).locator('.l-card-who')).toHaveText('Acme Energy · Bill · Alex Example · Car');
  await expect(card(page, 1001).locator('.l-card-who')).toHaveText('Acme Energy');
  // As high with a line of names as with one name.
  const heights = await page.locator('.l-open .l-card-line').evaluateAll((all) => all.map((el) => el.offsetHeight));
  expect(heights[0]).toBe(heights[1]);
  await page.evaluate(() => { location.hash = '#/library?collection=9&view=lines'; });
  await expect(card(page, 1000).locator('.l-card-who')).toHaveText('Acme Energy · Bill · Alex Example');
});

test('the tick is out of the way until pointed at, and a touch screen waits for the picking', async ({ page, hasTouch }) => {
  await show(page, [{}, {}, {}, {}]);
  const tick = card(page, 1001).locator('[role="checkbox"]');
  await expect(tick).toHaveCSS('opacity', '0');
  await card(page, 1001).hover();
  await expect(tick).toHaveCSS('opacity', hasTouch ? '0' : '1');
  await page.evaluate(() => document.body.classList.add('l-picking'));
  await expect(tick).toHaveCSS('opacity', '1');
});

test('a line keeps its names after a visit to Settings', async ({ page }) => {
  // Settings' styles stay loaded once its panels have been seen.
  for (const [address, panel] of [['rules', 'filing'], ['collections', 'collections'], ['email', 'email']]) {
    await page.goto(`/#/settings/${address}`);
    await expect(page.locator(`.spanel.p-${panel}:not(.unseen)`)).toBeVisible();
    // One panel takes another's place in history by a step back, which would undo an address set before it lands.
    await expect.poll(() => page.evaluate(() => history.state?.n)).toBe(1);
  }
  await show(page, [{ type: undefined, people: [], collection: { id: 9, name: 'Car' } }], '/#/library?sort=newest&view=lines');
  await expect(card(page, 1000).locator('.l-card-who')).toBeVisible();
  await expect(card(page, 1000).locator('.l-card-who')).toHaveText('Acme Energy · Car');
});

test.describe('for who may only look', () => {
  test.use({ user: 'robin' });

  test('no paper has a tick', async ({ page }) => {
    await page.goto('/#/library?sort=newest');
    await expect(page.locator('.l-open .l-card').first()).toBeVisible();
    await expect(page.locator('.l-open [role="checkbox"]')).toHaveCount(0);
  });
});
