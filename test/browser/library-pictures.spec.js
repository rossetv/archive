const { test, expect } = require('./support/fixtures');

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');
const rows = (page) => page.locator('#results .entry');

// Answers every picture with a dot, and returns the addresses asked for, as "1/thumb?w=240".
async function pictures(page) {
  const asked = [];
  await page.route(/\/api\/documents\/\d+\/(thumb|pages\/)/, (route) => {
    asked.push(route.request().url().split('/api/documents/')[1]);
    return route.fulfill({ contentType: 'image/png', body: PNG });
  });
  return asked;
}
const thumbs = (asked) => asked.filter((u) => u.includes('/thumb'));
const widths = (asked) => [...new Set(thumbs(asked).map((u) => u.split('/thumb')[1]))];

// A list of made-up documents, answered a page at a time as the server does.
async function madeUp(page, count, each = () => ({})) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const [like] = documents;
  const all = Array.from({ length: count }, (_, i) => ({ ...like, id: 1000 + i, title: `Letter ${i}`, status: 'ready', cause: undefined, ...each(i) }));
  const answer = (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, sort: 'newest', next_cursor: to < all.length ? String(to) : '' } });
  };
  await page.route(/\/api\/documents\?/, answer);
  return { all, answer };
}

async function showAll(page, count) {
  for (let n = 60; n < count; n += 60) {
    await page.locator('#results .more-row button').click();
    await expect(rows(page)).toHaveCount(Math.min(count, n + 60));
  }
}

test('a long list comes back with its pages asked for side by side', async ({ page }) => {
  await pictures(page);
  const { answer } = await madeUp(page, 420);
  await page.goto('/#/library');
  await showAll(page, 420);
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(rows(page)).toHaveCount(0);

  const held = [];
  await page.unroute(/\/api\/documents\?/);
  await page.route(/\/api\/documents\?/, (route) => { held.push(route); });
  await page.goBack();
  // All sent before any has been answered.
  await expect.poll(() => held.length).toBe(3);
  await Promise.all(held.map(answer));
  await expect(rows(page)).toHaveCount(420);
});
