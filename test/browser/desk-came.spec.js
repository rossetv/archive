// What came in on the desk: the letterbox, the newest papers, and one of them opened.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const paper = (id, more) => ({
  id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: '2026-01-05T12:00:00Z',
  collection: { id: 1, name: 'Household' }, people: [], tags: [], via: { how: 'upload', by: 'Sam' }, ...more,
});
const onWay = (id, step, more) => paper(id, { status: 'processing', step, ...more });
const nothing = { processing: [], needs_look: [], processing_total: 0, needs_look_total: 0, held: [], warnings: [], rules_need: [], came: [], changed: [], new: false, lately: { entries: [], more: false, changes: true } };
const papers = (from, n) => Array.from({ length: n }, (_, i) => paper(from + i));

// Activity as `server.now` has it, which a test may change between two reads.
async function desk(page, more) {
  const server = { now: { ...nothing, ...more } };
  await page.route('**/api/activity**', (route) => route.fulfill({ json: server.now }));
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  return server;
}

const cards = (page) => page.locator('.dk-came .dk-doc');
const box = (page) => page.locator('.dk-came .dk-box');
// A read still under way would answer with what was there before, and coming back starts no other beside it.
const comeBack = (page) => page.evaluate(async () => {
  const { A } = await window.appModule('activity/ui.js');
  while (A.st.loading) await new Promise((done) => setTimeout(done, 20));
  dispatchEvent(new Event('focus'));
});
const said = (page) => page.getByRole('status').filter({ hasText: /arrived|needs you|Filed/ });

test('the row holds one paper less while the letterbox is there, and the box says where the furthest one is', async ({ page, isMobile }) => {
  const server = await desk(page, { came: papers(1, 10) });
  await page.goto('/#/activity');
  await expect(cards(page)).toHaveCount(isMobile ? 6 : 5);
  await expect(box(page)).toHaveCount(0);

  server.now = { ...server.now, processing: [onWay(21, 0), onWay(20, 2)], processing_total: 51 };
  await comeBack(page);
  await expect(box(page).locator('.dk-step')).toHaveText('Working out what it is, 50 more');
  await expect(box(page)).toContainText('letter-20.pdf');
  await expect(cards(page)).toHaveCount(isMobile ? 5 : 4);
  await noSidewaysScroll(page);
});

// Each is written on one line, and could run on under the paper beside it.
const datesRunOver = (page) => page.evaluate(() => [...document.querySelectorAll('.dk-came .dk-doc')].filter((el) => {
  const words = document.createRange();
  words.selectNodeContents(el.querySelector('small'));
  return words.getBoundingClientRect().right > el.getBoundingClientRect().right + 0.5;
}).map((el) => el.textContent));

for (const [name, more, n] of [
  ['beside the letterbox', { processing: [onWay(20, 1)], processing_total: 1 }, [4, 3, 5]],
  ['with no letterbox', {}, [5, 4, 6]],
  ['in two rows', { lately: { entries: [], more: false, changes: false } }, [10, 8, 12]],
]) {
  test(`a long date stays under its own paper ${name}, however wide the window`, async ({ page, isMobile }) => {
    test.skip(isMobile, 'the window takes each width here');
    await page.clock.setFixedTime(new Date('2027-02-10T12:00:00Z'));
    const came = papers(1, 12).map((d, i) => ({ ...d, added_at: i % 3 ? '2026-12-25T12:00:00Z' : '2026-11-30T12:00:00Z' }));
    await desk(page, { came, ...more });
    await page.goto('/#/activity');
    for (const width of [1680, 1440, 1230, 1180, 1179, 900, 899, 600, 360]) {
      await page.setViewportSize({ width, height: 900 });
      await expect(cards(page)).toHaveCount(n[width >= 1180 ? 0 : width >= 900 ? 1 : 2]);
      expect(await datesRunOver(page), `at ${width} pixels`).toEqual([]);
    }
    await expect(cards(page).nth(1).locator('small')).toHaveText('25 Dec 2026');
  });
}

test('an arriving paper moves on in the same box, lies down among the others and is said, and no other card changes', async ({ page }) => {
  const server = await desk(page, { came: papers(1, 4), processing: [onWay(9, 1)], processing_total: 1 });
  await page.goto('/#/activity');
  await box(page).evaluate((el) => { el.dataset.first = 'yes'; });
  await cards(page).first().evaluate((el) => { el.dataset.first = 'yes'; });

  server.now = { ...server.now, processing: [onWay(9, 3)] };
  await comeBack(page);
  await expect(box(page).locator('.dk-step')).toHaveText('Putting it away');
  await expect(box(page)).toHaveAttribute('data-first', 'yes');

  server.now = { ...server.now, processing: [], processing_total: 0, came: [paper(9), ...papers(1, 4)] };
  await comeBack(page);
  await expect(box(page)).toHaveCount(0);
  await expect(cards(page)).toHaveCount(5);
  await expect(said(page)).toHaveText('Letter 9 has arrived');
  await expect(page.locator('.dk-came [data-k="doc-1"]')).toHaveAttribute('data-first', 'yes');
});

test('a paper filed out of sight is told of in a message, and one that needs an answer too', async ({ page }) => {
  const server = await desk(page, { came: papers(1, 8), processing: [onWay(20, 1), onWay(21, 1)], processing_total: 2 });
  // The pile opens the one that needs an answer. Not found, it would say so in this message's place.
  await page.route(/\/api\/documents\/20(\/review)?$/, () => {});
  await page.goto('/#/activity');
  await expect(box(page)).toBeVisible();

  // Filed, but older than those in the row.
  server.now = { ...server.now, processing: [onWay(20, 1)], processing_total: 1, came: [...papers(1, 8), paper(21)] };
  await comeBack(page);
  await expect(page.locator('.toast', { hasText: 'Filed: Letter 21' }).locator('.dk-folder')).toBeVisible();

  server.now = { ...server.now, processing: [], processing_total: 0, needs_look: [paper(20, { status: 'needs', cause: 'doubt' })], needs_look_total: 1 };
  await comeBack(page);
  await expect(page.locator('.toast', { hasText: 'letter-20.pdf needs you' })).toBeVisible();
});

test('a failing inbox has the letterbox say so with no paper on its way', async ({ page }) => {
  await desk(page, { came: papers(1, 2), warnings: [{ key: 'mail', state: 'bad', summary: 'Email inbox can’t connect', explain: 'No answer.' }] });
  await page.goto('/#/activity');
  await expect(box(page)).toContainText('Email can’t connect');
  await expect(box(page)).toContainText('Nothing is lost');
});

test('an Archive nothing has come into has an empty letterbox and no list to open, and a row with nothing to show says so', async ({ page }) => {
  const server = await desk(page, { new: true });
  await page.goto('/#/activity');
  await expect(box(page)).toContainText('Nothing has come in yet');
  await expect(page.getByRole('button', { name: 'Everything lately' })).toHaveCount(0);

  server.now = { ...server.now, new: false };
  await comeBack(page);
  await expect(page.locator('.dk-came .dk-none-yet')).toHaveText('Nothing has come in yet.');
});

test('who is shown no changes has a second row of papers', async ({ page, isMobile }) => {
  await desk(page, { came: papers(1, 10), lately: { entries: [], more: false, changes: false } });
  await page.goto('/#/activity');
  await expect(page.locator('.dk-row2 .dk-doc')).toHaveCount(isMobile ? 4 : 5);
});

test.describe('a paper opened', () => {
  const detail = { ...paper(3, { title: '<b>Water</b> bill', date: '2026-01-03', sender: { id: 2, name: 'Globex Water' } }), note: 'To pay by 11 January', actions: ['view'], history: [] };
  const opened = async (page) => {
    await desk(page, { came: [detail, paper(4)] });
    await page.route('**/api/documents/3', (route) => route.fulfill({ json: detail }));
    await page.route('**/api/documents/3/pages/**', (route) => route.fulfill({ status: 204 }));
    await page.goto('/#/activity');
  };
  const panel = (page) => page.getByRole('dialog', { name: '<b>Water</b> bill' });

  test('shows what the document says as text, leads to it, and goes back to its card', async ({ page }) => {
    await opened(page);
    const card = page.getByRole('button', { name: /Water/ });
    await card.click();
    await expect(page).toHaveURL(/#\/activity\/paper\/3$/);
    await expect(panel(page)).toContainText('To pay by 11 January');
    await expect(panel(page).locator('dd').first()).toHaveText('Globex Water');
    await expect(panel(page).getByRole('button', { name: 'Back to lately' })).toHaveCount(0);
    await noSidewaysScroll(page);

    await panel(page).getByRole('link', { name: 'Open the document' }).click();
    await expect(page).toHaveURL(/#\/doc\/3$/);
    await page.goBack();
    await expect(panel(page)).toBeVisible();

    await page.keyboard.press('Escape');
    await expect(panel(page)).toHaveCount(0);
    await expect(page).toHaveURL(/#\/activity$/);
    await expect(card).toBeFocused();
  });

  test('over the list has a way back to it', async ({ page }) => {
    await opened(page);
    await page.getByRole('button', { name: 'Everything lately' }).click();
    await expect(page.getByRole('dialog', { name: 'Lately' })).toBeVisible();
    await page.evaluate(() => { location.hash = '#/activity/paper/3'; });
    await panel(page).getByRole('button', { name: 'Back to lately' }).click();
    await expect(page).toHaveURL(/#\/activity\/lately$/);
    await expect(panel(page)).toHaveCount(0);
  });

  test('that is gone says so and leaves the desk', async ({ page, expectError }) => {
    expectError(404, '/api/documents/99');
    await desk(page);
    await page.route('**/api/documents/99', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
    await page.goto('/#/activity/paper/99');
    await expect(page.locator('.toast', { hasText: 'That document isn’t here.' })).toBeVisible();
    await expect(page).toHaveURL(/#\/activity$/);
    await expect(page.getByRole('dialog')).toHaveCount(0);
  });
});
