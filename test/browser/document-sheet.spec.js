// The page sheet of the open document: where it says what it is doing, and what moves.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { showText } = require('./support/helpers');

// The seeded document with twelve pages.
async function longDocument(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  return documents.find((d) => d.pages === 12 && !d.photo);
}

const strip = (page) => page.getByRole('group', { name: 'Pages' });
const shortScreen = { width: 844, height: 390 };

// Holds the requests for url until release() is called, then answers them with reply.
async function hold(page, url, reply) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => {
    await gate;
    await route.fulfill(reply);
  });
  return release;
}

test('a short screen shows that the page is loading, or has failed, without scrolling', async ({ page, expectError }) => {
  // Room for the wait below.
  test.slow();
  await page.setViewportSize(shortScreen);
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/pages/1`;
  const release = await hold(page, `**${path}?*`, { status: 500 });
  expectError(500, path);
  // Not `load`, which a held picture can keep from coming.
  await page.goto(`/#/doc/${id}`, { waitUntil: 'commit' });
  // The picture is asked for only once the sheet has been laid out, which the first page of a run is slow to do.
  await expect(page.getByRole('article', { name: 'Page 1 of 12' })).toHaveAttribute('aria-busy', 'true', { timeout: 45_000 });
  await expect(page.locator('.paper .spinner')).toBeInViewport({ ratio: 1 });
  release();
  const retry = page.getByRole('button', { name: 'Retry' });
  await expect(retry).toBeInViewport({ ratio: 1 });
  await retry.click({ trial: true });
});

test('a short screen shows that a document is still being read', async ({ page, standin }) => {
  await page.setViewportSize(shortScreen);
  const { id } = await addDocument(page, standin);
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'processing', step: 1 } });
  });
  await page.goto(`/#/doc/${id}`);
  await expect(page.locator('.paper .spinner')).toBeInViewport({ ratio: 1 });
});

test('a page of text that cannot be loaded can be tried again', async ({ page, expectError }) => {
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/text`;
  await page.route(`**${path}?page=1*`, (route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await showText(page);
  const first = page.locator('.text-page').first();
  await expect(first).toContainText('The disk is full');
  await first.getByRole('button', { name: 'Retry' }).click();
  await expect(first).not.toContainText('The disk is full');
  await expect(first.locator('.text-body')).not.toBeEmpty();
});

test('a match on the first page is brought into view, and without one nothing moves', async ({ page }) => {
  await page.setViewportSize(shortScreen);
  const { id } = await longDocument(page);
  const lines = Array.from({ length: 60 }, (_, i) => `Line ${i + 1} of the letter.`).join('\n') + '\n';
  const text = lines + 'boiler';
  await page.route(`**/api/documents/${id}/text*`, (route) => {
    const q = new URL(route.request().url()).searchParams;
    const found = q.get('page') === '1' && q.get('q') === 'boiler';
    return route.fulfill({ json: { page: Number(q.get('page')), total_pages: 12, text, ranges: found ? [[lines.length, text.length]] : [] } });
  });
  await page.goto(`/#/doc/${id}?q=boiler`);
  const match = page.locator('.text-page mark');
  await expect.poll(() => match.evaluateAll((all) => all.some((el) => {
    const r = el.getBoundingClientRect();
    return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === el;
  })), { message: 'the match is on screen and uncovered' }).toBe(true);

  await page.goto('/#/library');
  await page.goto(`/#/doc/${id}?q=nowhere`);
  await expect(page.locator('.text-page').first()).toContainText('Line 60');
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('the page strip does not move when a landscape page arrives', async ({ page }) => {
  const { id } = await longDocument(page);
  const body = '<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="600"><rect width="1200" height="600" fill="#ddd"/></svg>';
  const release = await hold(page, `**/api/documents/${id}/pages/1?*`, { contentType: 'image/svg+xml', body });
  await page.goto(`/#/doc/${id}`, { waitUntil: 'commit' });
  await expect(page.locator('.paper .spinner')).toBeVisible();
  // Nothing to see yet, so nothing that could be seen to move.
  await expect(strip(page)).toBeHidden();
  release();
  await expect(page.getByRole('img', { name: 'Page 1 of 12' })).toBeVisible();
  await expect(strip(page)).toBeVisible();
});

test('a change in the panel leaves the page strip where it was scrolled to', async ({ page }) => {
  // Narrow enough for twelve pages not to fit.
  await page.setViewportSize({ width: 390, height: 844 });
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('img', { name: 'Page 1 of 12' })).toBeVisible();
  await strip(page).getByRole('button', { name: 'Page 12' }).click();
  await expect(page.getByRole('img', { name: 'Page 12 of 12' })).toBeVisible();
  const at = await strip(page).evaluate((el) => el.scrollLeft);
  expect(at).toBeGreaterThan(0);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('A note');
  await note.blur();
  await expect(page.getByRole('button', { name: 'Undo' }).first()).toBeVisible();
  expect(await strip(page).evaluate((el) => el.scrollLeft)).toBe(at);
});
