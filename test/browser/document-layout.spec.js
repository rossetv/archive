// The document page's layout: the paper with the details beside it, and nothing on it moving the reader.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });

const leaf = (page, n, of = 48) => page.getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const counter = (page) => page.locator('.bar.doc .at .count');
const open = (page, id, n) => page.goto(`/#/doc/${id}${n ? `?page=${n}` : ''}`, { waitUntil: 'commit' });
const topOf = (page, n, of) => leaf(page, n, of).evaluate((el) => el.getBoundingClientRect().top);
const wide = (page) => page.viewportSize().width >= 1060 && page.viewportSize().height >= 500;

// Page 17 with its picture, a little way down it, as someone reading it would stand.
async function readingPage17(page, id) {
  await open(page, id, 17);
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  await page.evaluate(() => new Promise((done) => {
    addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
    window.scrollBy({ top: 120, behavior: 'instant' });
  }));
  return topOf(page, 17);
}

async function unmoved(page, was) {
  // The title is given its height, and the panel its place, a moment after the redraw.
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect(Math.abs(await topOf(page, 17) - was)).toBeLessThanOrEqual(1);
}

const patch = (page, title) => page.evaluate(async (t) => (await window.appModule('document/state.js')).patch({ title: t }, 'title', t), title);
const changedElsewhere = (page) => page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));

// The server's answer with a change of status, as an answered question or another person's doing would bring.
const asNeedingALook = (page, id, method) => page.route(`**/api/documents/${id}`, async (route) => {
  if (route.request().method() !== method) return route.fallback();
  const response = await route.fetch();
  await route.fulfill({ response, json: { ...await response.json(), status: 'needs' } });
});

test.describe('while page 17 is being read', () => {
  test.use({ ownStandin: true });

  test('a save moves nothing', async ({ page, samples }) => {
    await asNeedingALook(page, samples.agreement, 'PATCH');
    const was = await readingPage17(page, samples.agreement);
    await patch(page, 'Lease of the garden flat, signed');
    await expect(page.locator('.callout')).toBeVisible();
    await unmoved(page, was);
  });

  test('a save that makes the details taller leaves the counter on the page gone to', async ({ page, samples }) => {
    await asNeedingALook(page, samples.agreement, 'PATCH');
    // Page 17 lies on its side: on a narrow window the next one fills more of it, so only the going there names it.
    await open(page, samples.agreement, 17);
    await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
    await expect(counter(page)).toHaveText('17 of 48');
    await patch(page, 'Lease of the garden flat, signed');
    await expect(page.locator('.callout')).toBeVisible();
    await page.evaluate(() => new Promise((done) => setTimeout(done, 300)));
    await expect(counter(page)).toHaveText('17 of 48');
  });

  test('an update made elsewhere moves nothing', async ({ page, samples }) => {
    const was = await readingPage17(page, samples.agreement);
    await asNeedingALook(page, samples.agreement, 'GET');
    await changedElsewhere(page);
    await expect(page.locator('.callout')).toBeVisible();
    await unmoved(page, was);
  });

  test('a move to the bin elsewhere, and the way back from it, move nothing', async ({ page, samples }) => {
    const was = await readingPage17(page, samples.agreement);
    await page.evaluate(async (id) => (await window.appModule('api.js')).api.post(`/api/documents/${id}/trash`), samples.agreement);
    await changedElsewhere(page);
    await expect(page.locator('.bar.doc .in-trash')).toBeAttached();
    await unmoved(page, was);
    await page.evaluate(async () => (await window.appModule('document/actions.js')).restore());
    await expect(page.locator('.bar.doc .in-trash')).toHaveCount(0);
    await unmoved(page, was);
  });
});

for (const [width, height] of [[1280, 800], [1728, 1000]]) {
  test(`at ${width} wide the details stay beside the paper and can all be reached`, async ({ page, samples }) => {
    await page.setViewportSize({ width, height });
    await readingPage17(page, samples.agreement);
    const side = page.locator('.doc-side');
    const boxes = () => Promise.all([side, leaf(page, 17)].map((l) => l.boundingBox()));
    const [details, paper] = await boxes();
    expect(details.x).toBeGreaterThanOrEqual(paper.x + paper.width);
    expect(paper.width).toBe(width === 1280 ? 748 : 880);
    await expect(page.locator('.doc-title')).toBeInViewport();
    const y = await page.evaluate(() => scrollY);
    // The panel scrolls by itself, down to its last line, and the paper stays.
    await side.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await expect(side.locator('.history > :last-child')).toBeInViewport();
    expect(await page.evaluate(() => scrollY)).toBe(y);
  });
}

test('the panel is scrolled by itself when the details are taller than the window', async ({ page, samples }) => {
  await page.setViewportSize({ width: 1280, height: 520 });
  await open(page, samples.agreement);
  const side = page.locator('.doc-side');
  await expect(side.locator('.history')).toBeAttached();
  expect(await side.evaluate((el) => el.scrollHeight - el.clientHeight)).toBeGreaterThan(0);
  await side.evaluate((el) => { el.scrollTop = el.scrollHeight; });
  await expect(side.locator('.history > :last-child')).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('Back from page 17 is one step to the list where it was left, and Forward and a reload come back to page 17', async ({ page, samples }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  await page.evaluate(() => scrollBy(0, 200));
  const left = await page.evaluate(() => scrollY);
  expect(left).toBeGreaterThan(0);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, samples.agreement);
  await leaf(page, 17).evaluate((el) => el.scrollIntoView({ behavior: 'instant' }));
  await expect(page).toHaveURL(/page=17/);
  // Part of the way down it, where a browser that restored the scroll itself would leave the reader.
  await page.evaluate(() => scrollBy(0, 300));
  await expect.poll(() => topOf(page, 17)).toBeLessThan(0);

  const there = () => expect(async () => {
    await expect(counter(page)).toHaveText('17 of 48');
    // At its top, below the bars, or at the top of the window where a phone on its side has none.
    expect(await topOf(page, 17)).toBeGreaterThan(0);
    expect(await topOf(page, 17)).toBeLessThan(150);
  }).toPass();
  await page.goBack();
  await expect(page).toHaveURL(/#\/library$/);
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(left);
  await page.goForward();
  await there();
  await page.reload();
  await there();
  // By now a browser that puts the old scroll back itself would have done so.
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  await there();
});

test('printing gives only the page being read, with its details and a note', async ({ page, samples }) => {
  await readingPage17(page, samples.agreement);
  await page.emulateMedia({ media: 'print' });
  // Unlike a real print, this one moves the reader in the print layout: the page being read is asked afterwards.
  await page.evaluate(() => new Promise((done) => setTimeout(done, 300)));
  const n = Number((await counter(page).textContent()).split(' ')[0]);
  await page.evaluate(() => dispatchEvent(new Event('beforeprint')));
  expect(await page.locator('.slot').evaluateAll((all) => all.filter((el) => getComputedStyle(el).display !== 'none').length)).toBe(1);
  await expect(page.locator('.leaf:visible')).toHaveAttribute('aria-label', `Page ${n} of 48`);
  await expect(page.locator('.doc-title')).toBeVisible();
  await expect(page.locator('.reader')).toContainText(`Only page ${n} of 48 is printed here.`);
});

for (const [width, height, paperWidth] of [[320, 640, 288], [844, 390, 760]]) {
  test(`at ${width} by ${height} the paper reads at a comfortable width with no sideways scroll`, async ({ page, samples }) => {
    await page.setViewportSize({ width, height });
    await open(page, samples.bill);
    await expect(page.getByRole('img', { name: 'Page 1 of 3', exact: true })).toBeAttached();
    expect((await leaf(page, 1, 3).boundingBox()).width).toBe(paperWidth);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0);
    expect(wide(page)).toBe(false);
    await expect(page.locator('.doc-side .history')).toBeAttached();
  });
}

test('leaving a 500-page document shows the list at once and asks for no page again', async ({ page, samples }) => {
  await page.goto('/#/library');
  await open(page, samples.book, 250);
  await expect(page.getByRole('img', { name: 'Page 250 of 500', exact: true })).toBeVisible();
  // The pages near it are asked for a moment later, two at a time, and are not what leaving asks for.
  await page.evaluate(() => new Promise((done) => setTimeout(done, 1000)));
  const asked = [];
  page.on('request', (r) => { // Page 1 is what the list's own preview shows.
    if (/\/pages\/(?!1\?)\d+\?/.test(r.url())) asked.push(r.url()); });
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('#results')).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  expect(asked).toEqual([]);
});
