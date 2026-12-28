const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');

// The documents of `recent` as Activity's newest papers.
const answer = (data) => ({ ...data, came: data.recent, changed: [], new: false, lately: { entries: [], more: false, changes: true } });

test('Activity shows each first page, and a refresh keeps them without asking again', async ({ page }) => {
  const asked = [];
  await page.route('**/api/documents/*/thumb*', (route) => {
    asked.push(route.request().url().split('/api/documents/')[1]);
    return route.fulfill({ contentType: 'image/png', body: PNG });
  });
  const doc = (id, more) => ({ id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: '2026-01-05T12:00:00Z', ...more });
  const data = {
    processing: [doc(1, { status: 'processing', step: 1 })], processing_total: 1, needs_look: [], needs_look_total: 0,
    recent: [doc(2), doc(3, { status: 'needs', cause: 'locked' })], held: [], warnings: [], rules_need: [],
  };
  await page.route('**/api/activity', (route) => route.fulfill({ json: answer(data) }));
  await page.goto('/#/activity');
  const picture = page.locator('.dk-came .dk-doc .dk-pg.has-image img');
  await expect(picture).toHaveCount(1);
  await picture.evaluate((img) => { img.dataset.first = 'yes'; });

  // One card changes and another arrives before it.
  data.recent = [doc(4), doc(2, { title: 'Renamed' }), data.recent[1]];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(picture).toHaveCount(2);
  await expect(page.locator('.dk-came .dk-doc', { hasText: 'Renamed' }).locator('.dk-pg.has-image img')).toHaveAttribute('data-first', 'yes');
  expect(asked).toEqual(['2/thumb?w=240', '4/thumb?w=240']);
});

test('a refresh keeps the keyboard on the same document, and on no other once it has gone', async ({ page }) => {
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  const doc = (id, added = '2026-01-05T12:00:00Z') => ({ id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: added });
  const data = { processing: [], processing_total: 0, needs_look: [], needs_look_total: 0, recent: [doc(1), doc(2), doc(3)], held: [], warnings: [], rules_need: [] };
  await page.route('**/api/activity', (route) => route.fulfill({ json: answer(data) }));
  await page.goto('/#/activity');
  const row = (title) => page.locator('.dk-came').getByRole('button', { name: title });
  await row('Letter 2').focus();

  // Its own text changes as two others arrive before it.
  data.recent = [doc(4), doc(5), doc(1), doc(2, '2025-03-04T12:00:00Z'), doc(3)];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(row('Letter 4')).toBeVisible();
  await expect(row('Letter 2')).toBeFocused();

  data.recent = [doc(4), doc(5), doc(1), doc(3)];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(row('Letter 2')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Came in' })).toBeFocused();
});

test.describe('the Trash', () => {
  // It adds a document, which other tests must not see.
  test.use({ ownStandin: true });

  test('shows the first page of what is in it, to those who may open it there only', async ({ page, standin, playwright }) => {
    const { id, title } = await addDocument(page, standin);
    expect((await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    await page.goto('/#/trash');
    // It stands wider than a small picture covers, so its page is what is asked for.
    await expect(page.locator(`.td-p[data-id="${id}"] .thumb.has-image img`)).toHaveAttribute('src', `/api/documents/${id}/pages/1?w=480`);

    const viewer = await playwright.request.newContext({ ignoreHTTPSErrors: true, extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.robin.session}` } });
    expect((await viewer.get(`${standin.url}/api/me`)).status()).toBe(200);
    expect((await viewer.get(`${standin.url}/api/documents/${id}/thumb?w=240`)).status()).toBe(404);
    expect((await viewer.get(`${standin.url}/api/documents/${id}/pages/1?w=480`)).status()).toBe(404);
    await viewer.dispose();
  });
});
