const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');

test('Activity shows each first page, and a refresh keeps them without asking again', async ({ page }) => {
  const asked = [];
  await page.route('**/api/documents/*/thumb*', (route) => {
    asked.push(route.request().url().split('/api/documents/')[1]);
    return route.fulfill({ contentType: 'image/png', body: PNG });
  });
  const doc = (id, more) => ({ id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: '2026-01-05T12:00:00Z', ...more });
  const data = {
    processing: [doc(1, { status: 'processing', step: 1 })], processing_total: 1, needs_look: [], needs_look_total: 0,
    recent: [doc(2), doc(3, { status: 'needs', cause: 'locked' })], held: [], warnings: [],
  };
  await page.route('**/api/activity', (route) => route.fulfill({ json: data }));
  await page.goto('/#/activity');
  const picture = page.locator('.entry .thumb.has-image img');
  await expect(picture).toHaveCount(1);
  await picture.evaluate((img) => { img.dataset.first = 'yes'; });

  // One row changes and another arrives above it.
  data.recent = [doc(4), doc(2, { title: 'Renamed' }), data.recent[1]];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(picture).toHaveCount(2);
  await expect(page.locator('.entry', { hasText: 'Renamed' }).locator('.thumb.has-image img')).toHaveAttribute('data-first', 'yes');
  expect(asked).toEqual(['2/thumb?w=240', '4/thumb?w=240']);
});

test.describe('the Trash', () => {
  // It adds a document, which other tests must not see.
  test.use({ ownStandin: true });

  test('shows the first page of what is in it, to those who may open it there only', async ({ page, standin, playwright }) => {
    const { id, title } = await addDocument(page, standin);
    expect((await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    await page.goto('/#/trash');
    await expect(page.locator('.li', { hasText: title }).locator('.thumb.has-image img')).toHaveAttribute('src', `/api/documents/${id}/thumb?w=240`);

    const viewer = await playwright.request.newContext({ ignoreHTTPSErrors: true, extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.robin.session}` } });
    expect((await viewer.get(`${standin.url}/api/me`)).status()).toBe(200);
    expect((await viewer.get(`${standin.url}/api/documents/${id}/thumb?w=240`)).status()).toBe(404);
    await viewer.dispose();
  });
});
