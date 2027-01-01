// The desk that #/library shows.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, ready } = require('./support/helpers');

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
    export const awaited = () => !front;
    export const note = () => box;
    export const put = (el) => el.append(box);
    export const takeOff = (el) => el.remove();
    export const feed = () => {};
    export const leaving = () => true;
  `,
}));

test('without a question the tray holds what just came in, larger, and dates lie beside it', async ({ page }) => {
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), needs_look: [], needs_look_total: 0 } });
  });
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
  await deskAs(page, (d) => ({ ...d, coming_total: 8, coming: Array.from({ length: 8 }, (_, i) => ({ ...d.coming[0], key: `k${i}` })) }));
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-coming')).toHaveCount(3);
  await page.getByRole('button', { name: 'All 8' }).click();
  await expect(page.locator('.l-desk-coming')).toHaveCount(8);
  // The foot fades until the last is reached.
  const list = page.locator('.l-desk-soon-list');
  await expect(list).toHaveClass(/l-desk-more-below/);
  await list.evaluate((el) => el.scrollTo(0, el.scrollHeight));
  await expect(list).not.toHaveClass(/l-desk-more-below/);
});

test('on a phone the dates fade at the side until the last is reached, and three do not', async ({ page }) => {
  test.skip(!narrow(page), 'a wider window has All');
  await page.clock.install({ time: new Date('2026-03-10T12:00:00') });
  await deskAs(page, (d) => ({ ...d, coming_total: 7, coming: Array.from({ length: 7 }, (_, i) => ({ ...d.coming[0], key: `k${i}`, date: i < 4 ? '2026-03-10' : '2026-03-12' })) }));
  await page.goto('/#/library');
  const list = page.locator('.l-desk-soon-list');
  await expect(list).toHaveClass(/l-desk-more-aside/);
  await list.evaluate((el) => el.scrollTo(el.scrollWidth, 0));
  await expect(list).not.toHaveClass(/l-desk-more-aside/);
  await list.evaluate((el) => el.scrollTo(0, 0));
  await expect(list).toHaveClass(/l-desk-more-aside/);
  await page.clock.setSystemTime(new Date('2026-03-11T12:00:00'));
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(page.locator('.l-desk-coming')).toHaveCount(3);
  await expect(list).not.toHaveClass(/l-desk-more-aside/);
});

test('a date that passes while the desk stands open is left out, not said to be today', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-03-10T12:00:00') });
  await deskAs(page, (d) => ({ ...d, coming_total: 2, coming: ['2026-03-10', '2026-03-12'].map((date, i) => ({ ...d.coming[0], key: `k${i}`, date })) }));
  await page.goto('/#/library');
  const rows = page.locator('.l-desk-coming');
  await expect(rows.first()).toContainText('today');
  await expect(rows).toHaveCount(2);
  await page.clock.setSystemTime(new Date('2026-03-11T12:00:00'));
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText('tomorrow');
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

test('a question that is slow to come moves nothing on the desk', async ({ page }) => {
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  // With more waiting than the arrivals name, all that wait are read before anything is asked.
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: { ...json, needs_look: json.needs_look.slice(0, 1) } });
  });
  await page.route('**/api/documents?status=needs*', async (route) => { await held; await route.continue(); });
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-ghost-asked')).toBeVisible();
  await expect(papers(page).first()).toBeVisible();
  const before = await boxes(page);
  answer();
  await expect(page.locator('.l-desk-asked')).toBeVisible();
  await expect(page.locator('.l-desk-ghost-asked')).toHaveCount(0);
  expect(await boxes(page)).toEqual(before);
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

test('a desk said to be from before is asked for again once the archive answers', async ({ page, expectError }) => {
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  expectError(0, '/api/documents');
  expectError(0, '/api/desk');
  const lost = /\/api\/(desk|documents)\?/;
  await page.route(lost, (route) => route.abort());
  await page.locator('.l-desk [data-key="all"]').click();
  await expect(page.locator('.l-open').getByRole('button', { name: 'Try again' })).toBeVisible();
  const asked = page.waitForEvent('requestfailed', (r) => r.url().includes('/api/desk'));
  await page.goBack();
  await asked;
  const before = page.getByText('The desk below is from before.');
  await expect(before).toBeVisible();
  await page.unroute(lost);
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(before).toHaveCount(0);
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
  await expect(page.locator('.l-desk-asked')).toBeVisible();
  const before = await boxes(page);
  const was = await papers(page).evaluateAll((all) => all.slice(1).map((el) => el.dataset.id));
  news = true;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(papers(page).first()).toContainText('Gas certificate');
  expect(await papers(page).evaluateAll((all) => all.slice(1).map((el) => el.dataset.id))).toEqual(was);
  expect((await boxes(page)).slice(1)).toEqual(before.slice(1));
});

test('news that changes which folder and pile is largest leaves each in its place', async ({ page }) => {
  let news = false;
  await deskAs(page, (d) => {
    const folders = d.folders.slice(0, 2);
    return news ? { ...d, total: d.total + 1, folders: folders.map((f, i) => ({ ...f, count: 500 + i })).reverse(), people: [...d.people].reverse() } : { ...d, folders };
  });
  await page.route('**/api/piles', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: news ? { ...json, piles: json.piles.map((p) => ({ ...p, count: 900 - p.count })) } : json });
  });
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: news ? { ...json, newest: [{ ...json.newest[0], id: 999999 }] } : json });
  });
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  await page.waitForLoadState('networkidle');
  const keys = () => page.locator('.l-desk-folder, .l-desk-pile, .l-desk-face').evaluateAll((all) => all.map((el) => el.dataset.key));
  const before = await keys();
  news = true;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(page.locator('.l-desk-main')).toHaveAccessibleName(/, 500 papers$/);
  for (const pile of await page.locator('.l-desk-pile').all()) await expect(pile).toHaveAccessibleName(/pile of 8\d\d$/);
  expect(await keys()).toEqual(before);
});

test('news brings the totals and the piles up to date, and a quiet look asks for neither', async ({ page }) => {
  let news = false;
  await deskAs(page, (d) => ({ ...d, folders: d.folders.slice(0, 2), ...(news && { total: d.total + 1 }) }));
  await page.route('**/api/facets', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: news ? { ...json, total: json.total + 1 } : json });
  });
  await page.route('**/api/piles', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: news ? { ...json, piles: json.piles.map((p) => ({ ...p, name: `New ${p.name}` })) } : json });
  });
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: news ? { ...json, newest: [{ ...json.newest[0], id: 999999 }] } : json });
  });
  const { total } = await (await page.request.get('/api/facets')).json();
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  // What the desk itself asks has come, so that nothing below is taken for the look's own.
  await page.waitForLoadState('networkidle');
  const asked = [];
  page.on('request', (r) => { if (/\/api\/(desk|facets|piles|arrivals)/.test(r.url())) asked.push(new URL(r.url()).pathname); });
  const look = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  const answered = page.waitForResponse('**/api/arrivals');
  await look();
  await answered;
  expect(asked).toEqual(['/api/arrivals']);
  news = true;
  await look();
  await expect(page.locator('.l-desk [data-key="all"]')).toContainText(`All ${total + 1} papers`);
  await expect(page.locator('#q')).toHaveAttribute('placeholder', `Search ${total + 1} papers`);
  // A window too narrow for piles beside the folders has none to bring up to date.
  for (const pile of await page.locator('.l-desk-pile').all()) await expect(pile).toHaveAccessibleName(/^New /);
});

test('after Back out of a folder, a paper opened from the desk closes to the desk', async ({ page }) => {
  await page.goto('/#/library');
  await page.locator('.l-desk-folder').first().click();
  await expect(page.locator('.l-open h1')).toBeVisible();
  await page.goBack();
  await expect(papers(page).first()).toBeVisible();
  await papers(page).first().click();
  await page.locator('.l-view').getByRole('button', { name: 'Close' }).click();
  await expect(page.locator('.l-view')).toBeHidden();
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('.l-desk')).toBeVisible();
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
  await expect(page.locator('.l-desk-folder')).toHaveCount(known.length + 1);
  expect((await keys('.l-desk-folder')).slice(0, known.length)).toEqual(known);
  expect(await keys('.l-desk-face')).toEqual(faces);
  // The band of something open, where the desk has not been asked, stands the same way.
  await page.goto(`/#/library?collection=${answered[0]}`);
  await page.reload();
  await expect.poll(() => keys('.l-band [data-key^="face-"]')).toEqual(faces);
  await expect.poll(async () => (await keys('.l-band [data-key^="folder-"]')).slice(0, known.length)).toEqual(known);
  release();
  await page.evaluate(() => dispatchEvent(new Event('archive:signout')));
  expect(await page.evaluate(() => sessionStorage.getItem('archive-order'))).toBeNull();
});

// Middle and width, as the screen shows them.
const onScreen = (locator) => locator.evaluate((el) => {
  const r = el.getBoundingClientRect();
  return [r.x + r.width / 2, r.y + r.height / 2, r.width];
});
const near = (got, want, what) => got.forEach((v, i) => expect(Math.abs(v - want[i]), `${what}: ${got} for ${want}`).toBeLessThan(4));

test('a very large window holds the same desk larger, as wide as the header', async ({ page }) => {
  test.skip(!wide(page), 'only a large window grows');
  const box = (selector) => page.locator(selector).first().boundingBox();
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  // The page keeps a gutter for its scrollbar, where the system draws one that takes room.
  const room = await page.evaluate(() => document.body.getBoundingClientRect().width);
  expect(await box('.l-desk')).toMatchObject({ x: (room - 1240) / 2, y: 84, width: 1240 });
  expect((await box('.l-desk-main .art-bigfold')).width).toBe(224);

  await page.setViewportSize({ width: 2560, height: 1440 });
  const head = await box('.top');
  await expect.poll(async () => (await box('.l-desk')).width).toBeCloseTo(head.width, 0);
  const desk = await box('.l-desk');
  expect(desk.x).toBeCloseTo(head.x, 0);
  expect((await box('.l-desk-main .art-bigfold')).width).toBeCloseTo((224 * 1640) / 1240, 0);
  expect(desk.y + desk.height).toBeLessThan((await box('.l-band-bar')).y);
  await noSidewaysScroll(page);
});

for (const unsaid of [false, true]) test(`in a very large window papers come out of their folder, and one opened goes back to its place${unsaid ? ', also where the browser does not say how large an element stands' : ''}`, async ({ page }) => {
  test.skip(!wide(page), 'only a large window grows');
  if (unsaid) await page.addInitScript(() => { delete Element.prototype.currentCSSZoom; });
  await page.setViewportSize({ width: 2560, height: 1440 });
  await page.goto('/#/library');
  await expect(papers(page).first()).toBeVisible();
  // Every flight is held where it starts.
  await page.evaluate(() => {
    const animate = Element.prototype.animate;
    window.flights = [];
    Element.prototype.animate = function held(...args) {
      const flight = animate.apply(this, args);
      flight.pause();
      window.flights.push([this, flight]);
      return flight;
    };
  });
  const flying = (selector) => expect.poll(() => page.evaluate((s) => window.flights.some(([el]) => el.matches(s)), selector)).toBe(true);
  const land = () => page.evaluate(() => window.flights.splice(0).forEach(([, flight]) => flight.finish()));

  const folder = page.locator('.l-desk-main');
  const from = await onScreen(folder);
  await folder.click();
  await flying('.l-open-slot');
  const slot = page.locator('.l-open-slot').first();
  near((await onScreen(slot)).slice(0, 2), from.slice(0, 2), 'out of the folder');
  await page.mouse.move(1, 1);
  await land();

  const sheet = slot.locator('.l-card-page');
  const place = await onScreen(sheet);
  await slot.locator('.l-card').evaluate((el) => el.click());
  await flying('.l-view-full');
  const paper = page.locator('.l-view-full');
  near(await onScreen(paper), place, 'grows from its place');
  await land();

  await page.keyboard.press('Escape');
  await flying('.l-view-full');
  await page.evaluate(() => window.flights.forEach(([, flight]) => { flight.currentTime = flight.effect.getComputedTiming().endTime - 0.01; }));
  near(await onScreen(paper), place, 'goes back to it');
  await land();
  await expect(paper).toHaveCount(0);
});

test('with more dates than were sent the toggle says how many of how many it brings', async ({ page }) => {
  test.skip(narrow(page), 'a phone swipes through them');
  await deskAs(page, (d) => ({ ...d, coming_total: 63, coming: Array.from({ length: 5 }, (_, i) => ({ ...d.coming[0], key: `k${i}` })) }));
  await page.goto('/#/library');
  await expect(page.getByRole('button', { name: 'Next 5 of 63' })).toBeVisible();
});

test('with nothing in the tray but the paper asked about, there is no Just in', async ({ page }) => {
  await asks(page);
  await deskAs(page, (d) => ({ ...d, newest: [], added_week: 1 }));
  await page.goto('/#/library');
  await expect(lab(page, 'A quick question')).toBeVisible();
  await expect(lab(page, /^Just in/)).toHaveCount(0);
  await expect(page.locator('.l-desk-low-tray')).toHaveCount(0);
});

// Every name in these answers that is a key of names, changed on its way. Call before the page loads.
const renamed = (page, paths, names) => page.route(paths, async (route) => {
  const response = await route.fetch();
  const body = Object.entries(names).reduce((text, [was, now]) => text.replaceAll(`:"${was}"`, `:"${now}"`), await response.text());
  await route.fulfill({ response, body });
});

test('two who share a first name are named whole on the desk, anyone else by the first', async ({ page }) => {
  await renamed(page, /\/api\/(desk|facets)(\?|$)/, { Alex: 'Sam Reed', Sam: 'Sam Okafor', Robin: 'Robin Hale' });
  await page.goto('/#/library');
  const said = page.locator('.l-desk-face > span:last-child');
  await expect(said.filter({ hasText: 'Sam' })).toHaveText(['Sam Reed', 'Sam Okafor']);
  await expect(said.filter({ hasText: 'Robin' })).toHaveText(['Robin']);
});

test('long names that share a first name stay inside the faces’ row, and More with them', async ({ page }) => {
  const names = ['Alexandrina Featherstonehaugh', 'Alexandrina Featherington', 'Alexandrina Fotheringay', 'Alexandrina Featherby', 'Alexandrina Feld'];
  await deskAs(page, (d) => ({ ...d, people: names.map((name, i) => ({ id: i + 1, name, count: 9 - i })) }));
  await page.goto('/#/library');
  await expect(page.getByRole('button', { name: '2 more people' })).toBeVisible();
  // Everything that is drawn of a face lies within the row, and the row within the window.
  const outside = () => page.locator('.l-desk-faces').evaluate((row) => {
    const box = row.getBoundingClientRect();
    const out = (el) => { const r = el.getBoundingClientRect(); return r.left < box.left - 1 || r.right > box.right + 1; };
    return [...row.querySelectorAll('.l-desk-face, .l-desk-face > span')].filter(out).length + (box.right > document.documentElement.clientWidth ? 1 : 0);
  });
  await expect.poll(outside).toBe(0);
  await noSidewaysScroll(page);
});

const twoSams = (page) => renamed(page, /\/api\/(users|collections|collection-rules|invites)(\?|$)/, { Alex: 'Sam Reed', Sam: 'Sam Okafor' });
const settings = (page, name) => page.getByRole('dialog', { name, exact: true });

test('two users with one first name are told apart among People', async ({ page }) => {
  await twoSams(page);
  await page.goto('/#/settings/users');
  const said = settings(page, 'People').locator('.who span[title]');
  await expect(said.filter({ hasText: 'Sam' })).toHaveText(['Sam Reed', 'Sam Okafor']);
  await expect(said.filter({ hasText: 'Robin' })).toHaveText(['Robin']);
});

test('two users with one first name are told apart among who may send email, and as who it files as', async ({ page }) => {
  await twoSams(page);
  await page.route('**/api/settings/mail', async (route) => {
    const response = await route.fetch();
    const { users } = await (await page.request.get('/api/users')).json();
    const who = (name) => users.find((u) => u.name === name);
    const senders = ['Alex', 'Sam'].map((name) => ({ address: `${name.toLowerCase()}@example.org`, user: { id: who(name).id, name: who(name).name } }));
    senders[0].user.name = 'Sam Reed';
    senders[1].user.name = 'Sam Okafor';
    await route.fulfill({ response, json: { ...await response.json(), senders } });
  });
  await page.goto('/#/settings/email');
  await expect(settings(page, 'Email').locator('.sender b')).toHaveText(['Sam Reed', 'Sam Okafor']);
  await expect(settings(page, 'Email').getByRole('combobox', { name: 'Files as' }).locator('option')).toContainText(['Sam Reed', 'Sam Okafor']);
});

test('two users with one first name are told apart among who opens a collection', async ({ page }) => {
  await twoSams(page);
  await page.goto('/#/settings/collections');
  const openers = settings(page, 'Collections').locator('.openers');
  await expect(openers).toContainText('Sam Reed');
  await expect(openers).toContainText('Sam Okafor');
});

test('two users with one first name are told apart in what Claude did', async ({ page }) => {
  const at = '2026-02-03T12:00:00Z';
  const activity = ['Sam Reed', 'Sam Okafor'].map((name, i) => ({ at, what: 'Moved a paper', for: name, for_id: i + 1 }));
  const clients = activity.map((a) => ({ id: a.for_id, user: { id: a.for_id, name: a.for }, since: at }));
  await page.route('**/api/connector', (route) => route.fulfill({ json: { url: '', clients, activity } }));
  await page.goto('/#/settings/claude');
  await expect(settings(page, 'Claude')).toContainText('for Sam Reed,');
  await expect(settings(page, 'Claude')).toContainText('for Sam Okafor,');
});

// The card's questions, each made to be about page 2 of the paper and, where asked, about another field.
const doubts = async (page, ...asked) => {
  await page.route(/\/api\/documents\/\d+\/review$/, async (route) => {
    const response = await route.fetch();
    const review = await response.json();
    await route.fulfill({ response, json: { ...review, doubts: asked.map((doubt) => ({ why: '', ...doubt })) } });
  });
  // A paper has two pages wherever it is told of, in the lists too.
  await page.route(/\/api\/(documents(\/\d+)?|arrivals|desk)(\?|$)/, async (route) => {
    const response = await route.fetch();
    const told = JSON.parse(await response.text(), (key, value) => (value?.pages === 1 ? { ...value, pages: 2 } : value));
    await route.fulfill({ response, json: told });
  });
  await page.route(/\/pages\/2\?/, (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="6" height="8"/>' }));
};

test('the card shows the page its question is about', async ({ page }) => {
  await doubts(page, { field: 'type', page: 2, others: [{ value: 'Bill' }, { value: 'Letter' }] });
  await page.goto('/#/library');
  const picture = page.locator('.l-desk-asked img');
  await expect(picture).toHaveAttribute('src', /\/pages\/2\?w=(480|800|1200|1600|2400)$/);
  await expect.poll(() => picture.evaluate((el) => el.naturalWidth)).toBeGreaterThan(0);
});

test('pressing the card opens the large paper on the page asked about, with no other page on the way', async ({ page }) => {
  await doubts(page, { field: 'type', page: 2, others: [{ value: 'Bill' }, { value: 'Letter' }] });
  await page.goto('/#/library');
  const picture = page.locator('.l-desk-asked img');
  // The first page stands there until the question has been read.
  await expect(picture).toHaveAttribute('src', /\/pages\/2\?/);
  await expect.poll(() => picture.evaluate((el) => el.naturalWidth)).toBeGreaterThan(0);
  // Held, so that what stands on the paper meanwhile can be read.
  let letGo;
  const held = new Promise((resolve) => { letGo = resolve; });
  await page.route(/\/pages\/2\?/, async (route) => { await held; await route.fallback(); });
  await page.locator('.l-desk-asked').click();
  const shown = page.locator('.l-view-paper img');
  await expect(shown.first()).toBeAttached();
  const sources = () => shown.evaluateAll((all) => all.map((el) => el.getAttribute('src')));
  for (const src of await sources()) expect(src).toContain('/pages/2?');
  letGo();
  await expect(page.locator('.l-view-paper img:not(.page-soft)')).toHaveAttribute('src', /\/pages\/2\?/);
});

test('the large paper turns to the page of the next question', async ({ page }) => {
  await doubts(page, { field: 'sender', page: 2, others: [{ value: 'North Power' }, { value: 'South Power' }] },
    { field: 'date', page: 1, others: [{ value: '2026-01-02' }, { value: '2026-02-03' }] });
  await page.goto('/#/library');
  await page.locator('.l-desk-asked').click();
  const view = page.getByRole('dialog');
  const picture = view.locator('.l-view-paper img:not(.page-soft)');
  await expect(picture).toHaveAttribute('src', /\/pages\/2\?/);
  // A press that comes as the question does is not taken.
  await ready(page);
  await view.getByRole('button', { name: 'North Power' }).click();
  await expect(view.getByRole('button', { name: 'Another date…' })).toBeVisible();
  await expect(picture).toHaveAttribute('src', /\/pages\/1\?/);
  // It is still there for who steps to the next paper and back.
  await view.getByRole('button', { name: 'Next paper' }).click();
  await expect(view.locator('.l-view-count')).toHaveText(/^2 of/);
  await view.getByRole('button', { name: 'Previous paper' }).click();
  await expect(view.locator('.l-view-count')).toHaveText(/^1 of/);
  await expect(view.getByRole('button', { name: 'Another date…' })).toBeVisible();
  await expect(picture).toHaveAttribute('src', /\/pages\/1\?/);
});

test('a waiting paper opened from a search stays on the page of the words until its next question', async ({ page }) => {
  await doubts(page, { field: 'sender', page: 1, others: [{ value: 'North Power' }, { value: 'South Power' }] },
    { field: 'date', page: 1, others: [{ value: '2026-01-02' }, { value: '2026-02-03' }] });
  await page.route(/\/api\/documents\?/, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const d of json.documents) if (d.match) Object.assign(d, { pages: 2, match: { ...d.match, page: 2 } });
    await route.fulfill({ response, json });
  });
  await page.goto('/#/library?q=refund');
  await page.locator('.l-open .l-card', { hasText: 'Refund letter' }).click();
  const view = page.getByRole('dialog');
  const picture = view.locator('.l-view-paper img:not(.page-soft)');
  await expect(view.getByRole('button', { name: 'North Power' })).toBeVisible();
  await ready(page);
  await expect(picture).toHaveAttribute('src', /\/pages\/2\?/);
  await view.getByRole('button', { name: 'North Power' }).click();
  await expect(view.getByRole('button', { name: 'Another date…' })).toBeVisible();
  await expect(picture).toHaveAttribute('src', /\/pages\/1\?/);
});

test('a question that names no page shows the first', async ({ page }) => {
  await doubts(page, { field: 'type', others: [{ value: 'Bill' }, { value: 'Letter' }] });
  await page.goto('/#/library');
  await expect(page.locator('.l-note-q')).toHaveText('What kind of paper is it?');
  await expect(page.locator('.l-desk-asked img')).toHaveAttribute('src', /\/thumb/);
});

for (const [field, words] of [['sender', 'Someone else…'], ['date', 'Another date…'], ['title', 'Something else…']]) {
  test(`the last choice for a ${field} says ${words}`, async ({ page }) => {
    const values = field === 'date' ? ['2026-01-02', '2026-02-03'] : ['North Power', 'South Power'];
    await doubts(page, { field, others: values.map((value) => ({ value })) });
    await page.goto('/#/library');
    await expect(page.locator('.l-note-opts .l-note-opt').last()).toHaveText(words);
  });
}

test('the pages turn from the page asked about, and Open and the way back keep the one shown', async ({ page }) => {
  await doubts(page, { field: 'type', page: 2, others: [{ value: 'Bill' }, { value: 'Letter' }] });
  await page.route(/\/api\/documents\/\d+$/, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), pages: 3 } });
  });
  await page.route(/\/pages\/3\?/, (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="6" height="8"/>' }));
  await page.goto('/#/library');
  await page.locator('.l-desk-asked').click();
  const view = page.getByRole('dialog').filter({ has: page.locator('.l-view-full') });
  const said = view.locator('.l-view-pager [role="status"]');
  const picture = view.locator('.l-view-paper:not([hidden]) img:not(.page-soft)').last();
  await expect(said).toHaveText('Page 2 of 3');
  await expect(picture).toHaveAttribute('src', /\/pages\/2\?/);
  await view.getByRole('button', { name: 'Next page' }).click();
  await expect(picture).toHaveAttribute('src', /\/pages\/3\?/);
  await view.getByRole('link', { name: 'Open' }).click();
  await expect(page).toHaveURL(/#\/doc\/\d+\?page=3/);
  await page.goBack();
  await expect(said).toHaveText('Page 3 of 3');
});

test('a next question about the same page turns back to it', async ({ page }) => {
  await doubts(page, { field: 'sender', page: 2, others: [{ value: 'North Power' }, { value: 'South Power' }] },
    { field: 'date', page: 2, others: [{ value: '2026-01-02' }, { value: '2026-02-03' }] });
  await page.goto('/#/library');
  await page.locator('.l-desk-asked').click();
  const view = page.getByRole('dialog');
  const said = view.locator('.l-view-pager [role="status"]');
  await expect(said).toHaveText('Page 2 of 2');
  await view.getByRole('button', { name: 'Previous page' }).click();
  await expect(said).toHaveText('Page 1 of 2');
  // A press that comes as the question does is not taken.
  await ready(page);
  await view.getByRole('button', { name: 'North Power' }).click();
  await expect(view.getByRole('button', { name: 'Another date…' })).toBeVisible();
  await expect(said).toHaveText('Page 2 of 2');
});
