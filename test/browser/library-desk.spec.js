// The desk that #/library shows.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.use({ standinFlags: ['-household'] });

const papers = (page) => page.locator('.l-desk-paper');
const wide = (page) => page.viewportSize().width >= 1288;
const narrow = (page) => page.viewportSize().width < 700;
const lab = (page, name) => page.getByRole('heading', { level: 2, name });

// The desk's answer, changed on its way. Call before the page loads.
const deskAs = (page, change) => page.route('**/api/desk*', async (route) => {
  const response = await route.fetch();
  await route.fulfill({ response, json: change(await response.json()) });
});

// Where every box of the desk stands, but for those in the tray's first place.
const boxes = (page) => page.evaluate(() => [...document.querySelectorAll('.l-desk-head > *, .l-desk-coming, .l-desk-folder, .l-desk-face, .l-desk-paper:not(:first-of-type) .l-desk-stand')]
  .map((el) => { const r = el.getBoundingClientRect(); return [Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height)].join(); }));

// The note's module, answering with the first paper that needs a look.
const asks = (page) => page.route('**/js/library/note.js', (route) => route.fulfill({
  contentType: 'text/javascript',
  body: `
    import { redrawDesk } from './desk.js';
    let front = null;
    const box = document.createElement('div');
    box.textContent = 'A question';
    fetch('/api/documents?status=needs&limit=5').then((r) => r.json()).then((d) => {
      front = { paper: d.documents[0], place: '1 of 3', behind: d.documents.slice(1) };
      redrawDesk('note');
    });
    export const asking = () => front;
    export const note = () => box;
    export const feed = () => {};
    export const leaving = () => true;
  `,
}));

test('without a question the tray holds what just came in, larger, and dates lie beside it', async ({ page }) => {
  await page.goto('/#/library');
  await expect(lab(page, /^Just in/)).toBeVisible();
  await expect(lab(page, /question|answer/)).toHaveCount(0);
  await expect(papers(page)).toHaveCount(narrow(page) ? 3 : 4);
  await expect(lab(page, 'Coming up')).toBeVisible();
  await expect(page.locator('.l-desk-coming')).toHaveCount(3);
  await expect(page.getByRole('button', { name: /^All \d+ papers, newest first$/ })).toBeVisible();
  await noSidewaysScroll(page);
});

test('the desk has no page drawn for it, and a paper opened from the tray has its picture at once', async ({ page }) => {
  const drawn = [];
  page.on('request', (r) => { if (r.url().includes('/pages/')) drawn.push(r.url()); });
  await page.goto('/#/library');
  await expect(papers(page).first().locator('.has-image')).toBeVisible();
  await page.waitForLoadState('networkidle');
  expect(drawn).toEqual([]);
  // Held, so that only what the desk already has can show.
  await page.route('**/pages/**', () => {});
  await papers(page).first().click();
  await expect(page.locator('.l-view-paper .page-soft')).toBeVisible();
});

test('with a question the paper asked about stands first, and fewer come in beside it', async ({ page }) => {
  await asks(page);
  await page.goto('/#/library');
  await expect(lab(page, 'A quick question')).toBeVisible();
  await expect(page.getByRole('link', { name: /^Look at / })).toBeVisible();
  await expect(papers(page)).toHaveCount(3);
  await noSidewaysScroll(page);
});

test('with no date to come there is no column, and the tray takes five', async ({ page }) => {
  await deskAs(page, (d) => ({ ...d, coming: [], coming_total: 0 }));
  await page.goto('/#/library');
  await expect(papers(page)).toHaveCount(narrow(page) ? 3 : wide(page) ? 5 : 4);
  await expect(lab(page, 'Coming up')).toHaveCount(0);
});

test('a fourth date is reached from All, in place', async ({ page }) => {
  test.skip(narrow(page), 'a phone swipes through them');
  await deskAs(page, (d) => ({ ...d, coming_total: 5, coming: Array.from({ length: 5 }, (_, i) => ({ ...d.coming[0], key: `k${i}` })) }));
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-coming')).toHaveCount(3);
  await page.getByRole('button', { name: 'All 5' }).click();
  await expect(page.locator('.l-desk-coming')).toHaveCount(5);
});

test('past five folders and three people the rest are in a menu', async ({ page }) => {
  await deskAs(page, (d) => ({
    ...d,
    folders: d.folders.concat({ id: 99, name: 'Boat', count: 2, papers: [] }),
    people: d.people.concat({ id: 98, name: 'Jo', count: 2 }, { id: 99, name: 'Kim', count: 1 }),
  }));
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-folder')).toHaveCount(5);
  await expect(page.locator('.l-desk-face')).toHaveCount(4);
  await page.getByRole('button', { name: 'All folders, 2 more' }).click();
  await expect(page.getByRole('menuitem', { name: /^Boat/ })).toBeVisible();
});

test('few folders have the largest piles beside them, and none where there are no piles', async ({ page }) => {
  await deskAs(page, (d) => ({ ...d, folders: d.folders.slice(0, 2) }));
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-folder')).toHaveCount(2);
  await expect(page.locator('.l-desk-pile')).toHaveCount(narrow(page) || !wide(page) && page.viewportSize().width < 1000 ? 0 : 3);
  await page.route('**/api/piles', (route) => route.fulfill({ json: { piles: [], one_offs: [], loose: 0 } }));
  await page.reload();
  await expect(page.locator('.l-desk-folder')).toHaveCount(2);
  await expect(page.locator('.l-desk-pile')).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('a paper that arrives changes the first place, and no other box moves', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?sort=oldest&limit=1')).json();
  const late = { ...documents[0], title: 'Gas certificate', added_at: new Date().toISOString() };
  let news = false;
  await deskAs(page, (d) => (news ? { ...d, total: d.total + 1, newest: [late, ...d.newest.slice(0, 4)] } : d));
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: { ...json, newest: news ? [late] : [] } });
  });
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-coming').first()).toBeVisible();
  await expect(papers(page).first()).toBeVisible();
  const before = await boxes(page);
  const was = await papers(page).evaluateAll((all) => all.slice(1).map((el) => el.dataset.id));
  news = true;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(papers(page).first()).toContainText('Gas certificate');
  expect(await papers(page).evaluateAll((all) => all.slice(1).map((el) => el.dataset.id))).toEqual(was);
  expect((await boxes(page)).slice(1)).toEqual(before.slice(1));
});

test.describe('somebody who may only view one folder', () => {
  test.use({ user: 'robin' });

  test('sees that folder and its count alone, and no question', async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('.l-desk-folder')).toHaveCount(1);
    await expect(page.locator('.l-desk-folder')).toHaveAccessibleName(/^Household, \d+ papers$/);
    await expect(lab(page, /question/)).toHaveCount(0);
  });
});

test('the places held while the desk loads keep within the window', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/desk*', async (route) => { await held; await route.fallback(); });
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-ghost-1')).toBeAttached();
  await noSidewaysScroll(page);
  release();
  await expect(papers(page).first()).toBeVisible();
});

test('a failed first read says so, and Try again reads it', async ({ page, expectError }) => {
  expectError(500, '/api/desk');
  let fail = true;
  await page.route('**/api/desk*', (route) => (fail ? route.fulfill({ status: 500, json: { error: 'boom' } }) : route.fallback()));
  await page.goto('/#/library');
  await expect(page.getByRole('alert')).toContainText('The Library didn’t load');
  fail = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(papers(page).first()).toBeVisible();
});

test('a failed later read keeps the desk and says it is from before', async ({ page, expectError }) => {
  expectError(500, '/api/desk');
  let fail = false;
  await page.route('**/api/desk*', (route) => (fail ? route.fulfill({ status: 500, json: { error: 'boom' } }) : route.fallback()));
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  fail = true;
  await page.locator('.l-desk [data-key="all"]').click();
  await expect(page.locator('.l-open')).toBeVisible();
  await page.goBack();
  await expect(page.getByRole('alert')).toContainText('The desk below is from before.');
  await expect(papers(page).first()).toBeVisible();
});

test('while the desk is asked again, folders and faces stand in the order it last gave', async ({ page }) => {
  const keys = (selector) => page.locator(selector).evaluateAll((all) => all.map((el) => el.dataset.key));
  let first = true;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  const answered = [];
  await page.route('**/api/desk*', async (route) => {
    if (!first) await held;
    const response = await route.fetch();
    const desk = await response.json();
    // Not alphabetical; the first answer lacks one folder, and has one that is gone by the next.
    const folders = [...desk.folders].reverse();
    if (first) answered.push(...folders.map((f) => f.id), ...desk.people.map((p) => p.id).reverse());
    const missing = first ? folders.pop() : null;
    if (missing) folders.push({ id: 99, name: 'Boat', count: 2, papers: [] });
    await route.fulfill({ response, json: { ...desk, folders, people: [...desk.people].reverse() } });
  });
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  const folders = await keys('.l-desk-folder');
  const faces = await keys('.l-desk-face');
  const known = folders.filter((k) => k !== 'folder-99');
  first = false;
  await page.reload();
  await expect(page.locator('.l-desk-ghost-1')).toBeAttached();
  await expect(page.locator('.l-desk-face')).toHaveCount(faces.length);
  const waiting = await keys('.l-desk-folder');
  expect(waiting.slice(0, known.length)).toEqual(known);
  expect(waiting).toHaveLength(known.length + 1);
  expect(await keys('.l-desk-face')).toEqual(faces);
  // The band of something open, where the desk has not been asked, stands the same way.
  await page.goto(`/#/library?collection=${answered[0]}`);
  await page.reload();
  await expect.poll(() => keys('.l-band [data-key^="face-"]')).toEqual(faces);
  expect((await keys('.l-band [data-key^="folder-"]')).slice(0, known.length)).toEqual(known);
  release();
  await page.evaluate(() => dispatchEvent(new Event('archive:signout')));
  expect(await page.evaluate(() => sessionStorage.getItem('archive-order'))).toBeNull();
});
