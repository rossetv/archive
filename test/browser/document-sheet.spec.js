// The page sheet of the open document: where it says what it is doing, and what moves.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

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

test('a page of text that cannot be loaded can be tried again', async ({ page, expectError }) => {
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/text`;
  await page.route(`**${path}?page=1*`, (route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'Text', exact: true }).click();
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
