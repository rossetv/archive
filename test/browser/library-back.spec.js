// Coming back to the Library: the list it showed is there at once, and is then checked with the server.
const { test, expect } = require('./support/fixtures');

const rows = (page) => page.locator('#results .entry');
const row = (page, id) => page.locator(`#results .entry[data-id="${id}"]`);
const LIST = /\/api\/documents\?/;

async function leave(page) {
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
}

// Holds every later request for the list until answer() is called, which fulfils them as `how` says.
async function holdList(page) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(LIST, async (route) => (await held)(route));
  return { answer: (how = (route) => route.continue()) => release(how) };
}

// The server's own answer, without one document.
const without = (id) => async (route) => {
  const json = await (await route.fetch()).json();
  json.documents = json.documents.filter((d) => d.id !== id);
  json.total--;
  await route.fulfill({ json });
};

const ids = async (page) => rows(page).evaluateAll((els) => els.map((el) => Number(el.dataset.id)));

test('going back shows the list at once, then takes out what has gone without moving the page', async ({ page }) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  await page.evaluate(() => scrollTo(0, 300));
  const shown = await ids(page);
  await leave(page);
  const server = await holdList(page);
  await page.goBack();
  await expect(rows(page)).toHaveCount(shown.length);
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(200);
  await expect(page.locator('.wait')).toHaveCount(0);

  // Ticked and focused while the answer is still on its way.
  const kept = row(page, shown[4]);
  await kept.focus();
  await page.keyboard.press('x');
  await expect(kept).toHaveClass(/picked/);
  const top = await kept.evaluate((el) => el.getBoundingClientRect().top);
  server.answer(without(shown[shown.length - 1]));
  await expect(row(page, shown[shown.length - 1])).toHaveCount(0);
  await expect(kept).toHaveClass(/picked/);
  await expect(kept).toBeFocused();
  await expect.poll(async () => Math.abs(await kept.evaluate((el) => el.getBoundingClientRect().top) - top)).toBeLessThanOrEqual(1);
});

test('a kept list is not shown for another search', async ({ page }) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  const server = await holdList(page);
  await page.evaluate(() => { location.hash = '#/library?q=zzzz'; });
  await expect(page.getByRole('searchbox', { name: 'Search' })).toHaveValue('zzzz');
  await expect(rows(page)).toHaveCount(0);
  server.answer();
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
});

test('a refused refresh takes the kept list away and forgets it', async ({ page, expectError }) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  const server = await holdList(page);
  await page.goBack();
  await expect(rows(page).first()).toBeVisible();
  expectError(403, '/api/documents');
  server.answer((route) => route.fulfill({ status: 403, json: { error: 'no access' } }));
  await expect(page.getByRole('heading', { name: 'No documents to show yet' })).toBeVisible();
  await expect(rows(page)).toHaveCount(0);

  await leave(page);
  await page.unroute(LIST);
  await holdList(page);
  await page.goBack();
  await expect(page.getByRole('search')).toBeVisible();
  await expect(rows(page)).toHaveCount(0);
});

test('"Show more" before the kept list is checked brings the whole list afresh', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  let all = Array.from({ length: 70 }, (_, i) => documents[i] || { ...documents[0], id: 1000 + i, title: `Letter ${i}` });
  await page.route(/\/api\/documents\/1\d{3}\/thumb(\?|$)/, (route) => route.fulfill({ status: 204 }));
  const serve = (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, next_cursor: to < all.length ? String(to) : '' } });
  };
  await page.route(LIST, serve);
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  await leave(page);
  await page.unroute(LIST);
  const gone = all[3].id;
  all = all.filter((d) => d.id !== gone);
  let asked = 0;
  // The quiet check never answers; what "Show more" asks for does.
  await page.route(LIST, (route) => (asked++ ? serve(route) : undefined));
  await page.goBack();
  await expect(row(page, gone)).toHaveCount(1);
  await page.getByRole('button', { name: /^Show \d+ more$/ }).click();
  await expect(row(page, gone)).toHaveCount(0);
});
