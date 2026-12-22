const { test, expect } = require('./support/fixtures');

let docs;

test.beforeEach(async ({ page }) => {
  docs = (await (await page.request.get('/api/documents?limit=60')).json()).documents;
  await page.goto('/#/library');
  // WebKit logs an error for a page left while its scripts load, and several tests here leave it at once.
  await expect(page.locator('#results .entry').first()).toBeVisible();
});

const row = (page, id) => page.locator(`#results .entry[data-id="${id}"]`);
const patch = (page, doc) => page.evaluate(async (d) => (await window.appModule('library/list.js')).patchRow(d), doc);

test('a changed document redraws its own row and leaves focus on it', async ({ page }) => {
  const [first, second] = docs;
  await row(page, first.id).focus();
  await row(page, second.id).evaluate((el) => { el.dataset.untouched = '1'; });
  await patch(page, { ...first, title: 'Renamed letter' });
  await expect(row(page, first.id)).toContainText('Renamed letter');
  await expect(row(page, first.id)).toBeFocused();
  await expect(row(page, second.id)).toHaveAttribute('data-untouched', '1');
});

test('the tick box keeps the focus when its row is redrawn', async ({ page }) => {
  const [first] = docs;
  const box = row(page, first.id).getByRole('checkbox');
  await box.focus();
  await patch(page, { ...first, title: 'Renamed letter' });
  await expect(box).toBeFocused();
  await expect(row(page, first.id)).toContainText('Renamed letter');
});

const thumbs = '**/api/documents/*/thumb';
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');

// Routes the thumbnail address before the Library first asks, and returns the requests made to it.
async function serveThumbs(page, reply) {
  const asked = [];
  // Left first, so that the drawn list cannot ask once more after the route is in place.
  await page.goto('about:blank');
  await page.route(thumbs, (route) => { asked.push(route.request().url()); return route.fulfill(reply); });
  await page.goto('/#/library');
  return asked;
}

test('a server without thumbnails is asked once, and the drawings stay', async ({ page }) => {
  const asked = await serveThumbs(page, { status: 404, contentType: 'application/json', body: '{}' });
  await expect.poll(() => asked.length).toBe(1);
  await page.getByRole('button', { name: 'Grid' }).click();
  await expect(page.locator('#results .cards .thumb').first()).toBeVisible();
  await expect(page.locator('#results .thumb img')).toHaveCount(0);
  expect(asked).toHaveLength(1);
});

test('a first page covers its drawing once it has loaded', async ({ page }) => {
  await serveThumbs(page, { contentType: 'image/png', body: PNG });
  await expect(row(page, docs[0].id).locator('.thumb')).toHaveClass(/has-image/);
});

test('a thumbnail that cannot be shown leaves the drawing', async ({ page }) => {
  const asked = await serveThumbs(page, { contentType: 'image/jpeg', body: 'not an image' });
  await expect.poll(() => asked.length).toBeGreaterThan(1);
  await expect(row(page, docs[0].id).locator('.thumb img')).toHaveCount(0);
  await expect(row(page, docs[0].id).locator('.thumb')).not.toHaveClass(/has-image/);
});

test('a search in the grid shows where the words were found', async ({ page }) => {
  await page.getByRole('button', { name: 'Grid' }).click();
  await page.getByRole('searchbox', { name: 'Search' }).fill(docs[0].title);
  await expect(page.locator('#results .cards .match').first()).toBeVisible();
});

test.describe('the preview', () => {
  test.skip(({ viewport }) => viewport.width < 1400, 'the preview is only on a wide window');
  const pages = '**/api/documents/*/pages/*';

  test('a page that fails says so and can be tried again', async ({ page, expectError }) => {
    const ready = docs.find((d) => d.status === 'ready');
    let fail = true;
    await page.route(pages, (route) => (fail ? route.fulfill({ status: 422, body: '' }) : route.fulfill({ contentType: 'image/png', body: PNG })));
    expectError(422, `/api/documents/${ready.id}/pages/1`);
    await page.reload();
    await row(page, ready.id).click();
    const preview = page.getByRole('complementary', { name: 'Preview' });
    await expect(preview.getByText('This page didn’t load.')).toBeVisible();
    fail = false;
    await preview.getByRole('button', { name: 'Try again' }).click();
    await expect(preview.getByRole('img', { name: /^Page 1 of/ })).toBeVisible();
  });

  test('redrawing the list keeps the page that is shown', async ({ page }) => {
    const img = page.getByRole('complementary', { name: 'Preview' }).getByRole('img', { name: /^Page 1 of/ });
    await expect(img).toBeVisible();
    await img.evaluate((el) => { el.dataset.untouched = '1'; });
    await page.getByRole('button', { name: 'Grid' }).click();
    await page.evaluate(async () => (await window.appModule('library/preview.js')).drawPreview());
    await expect(img).toHaveAttribute('data-untouched', '1');
  });
});
