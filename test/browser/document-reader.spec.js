const { test, expect } = require('./support/fixtures');

// The seeded document with twelve pages.
async function longDocument(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  return documents.find((d) => d.pages === 12 && !d.photo);
}

const pageImage = (page, n) => page.getByRole('img', { name: `Page ${n} of 12` });
const bar = (page) => page.getByRole('toolbar', { name: 'Document' });

test('a search match deep in a long document is scrolled to, clear of the bars', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}?q=the&page=9`);
  const match = page.locator('.text-page').nth(8).locator('mark').first();
  await expect.poll(() => match.evaluate((el) => {
    const r = el.getBoundingClientRect();
    return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === el;
  }), { message: 'the match is on screen and uncovered' }).toBe(true);
});

test('a page that cannot be loaded says so and can be tried again', async ({ page, expectError }) => {
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/pages/1`;
  await page.route(`**${path}`, (route) => route.fulfill({ status: 500 }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('alert')).toContainText('couldn’t be shown');
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(pageImage(page, 1)).toBeVisible();
});

test('the next page replaces the one shown only once it has arrived, and starts at its top', async ({ page }) => {
  const { id } = await longDocument(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/pages/2`, async (route) => { await held; await route.continue(); });
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await page.mouse.wheel(0, 600).catch(() => page.evaluate(() => scrollTo(0, 600)));
  await bar(page).getByRole('button', { name: 'Next page' }).click();
  await expect(page.getByRole('article', { name: 'Page 2 of 12' })).toHaveAttribute('aria-busy', 'true');
  await expect(pageImage(page, 1)).toBeVisible();
  release();
  await expect(pageImage(page, 2)).toBeVisible();
  await expect.poll(() => page.locator('.reader').evaluate((el) => el.getBoundingClientRect().top)).toBeGreaterThanOrEqual(0);
});

test('keys turn the pages and the address keeps the page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('j');
  await page.keyboard.press('k');
  await expect(pageImage(page, 2)).toBeVisible();
  await page.reload();
  await expect(pageImage(page, 2)).toBeVisible();
});

test('a swipe turns the page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await pageImage(page, 1).evaluate((el) => {
    const send = (type, x, down) => {
      const at = { clientX: x, clientY: 200 };
      const e = new Event(type, { bubbles: true });
      Object.defineProperties(e, { touches: { value: down ? [at] : [] }, changedTouches: { value: [at] } });
      el.dispatchEvent(e);
    };
    send('touchstart', 300, true);
    send('touchend', 100, false);
  });
  await expect(pageImage(page, 2)).toBeVisible();
});

test('the bar stays in place as pages turn, with every control named and on screen', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(bar(page).getByRole('link', { name: 'Library' })).toBeVisible();
  await expect(bar(page).getByRole('link', { name: 'Download' })).toBeVisible();
  await bar(page).evaluate((el) => { el.dataset.first = 'yes'; });
  const next = bar(page).getByRole('button', { name: 'Next page' });
  await next.focus();
  await next.press('Enter');
  await expect(bar(page)).toContainText('2 of 12');
  await expect(bar(page)).toHaveAttribute('data-first', 'yes');
  await expect(next).toBeFocused();
  const { width } = page.viewportSize();
  for (const control of await bar(page).locator('a, button').all()) {
    const box = await control.boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(width);
  }
});

test('a document trashed while still being read shows its pages', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'processing', in_trash: true } });
  });
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await expect(bar(page).getByRole('button', { name: 'Next page' })).toBeVisible();
});
