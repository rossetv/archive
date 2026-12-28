const { test, expect } = require('./support/fixtures');

// The desk is answered as that of an archive with nothing filed.
test.beforeEach(async ({ page }) => {
  await page.route(/\/api\/(desk|facets|arrivals)(\?|$)/, async (route) => {
    const path = new URL(route.request().url()).pathname;
    const json = await (await route.fetch()).json();
    await route.fulfill({
      json: path.endsWith('desk') ? { ...json, total: 0, added_week: 0, newest: [], coming: [], coming_total: 0, people: [], folders: json.folders.map((f) => ({ ...f, count: 0, papers: [] })) }
        : path.endsWith('facets') ? { total: 0 }
          : { ...json, newest: [], processing: [], needs_look: [], processing_total: 0, needs_look_total: 0 },
    });
  });
});

const PHONE = { width: 390, height: 844 };

test('an admin is pointed to the email settings', async ({ page }) => {
  await page.goto('/#/library');
  await expect(page.getByRole('link', { name: 'Set up the email inbox' })).toHaveAttribute('href', '#/settings/email');
});

test.describe('on a touch screen', () => {
  test.use({ viewport: PHONE, hasTouch: true, isMobile: true });

  test('the first document is asked for without a word about dropping', async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.getByRole('button', { name: /Add your first paper/ })).toContainText('A PDF, or a photo of a letter or receipt');
    await expect(page.getByText('Drop PDFs')).toHaveCount(0);
  });

  for (const from of ['library', 'activity']) {
    test(`Search pressed on ${from} says there is nothing to search yet, and the keyboard stays somewhere`, { tag: '@together' }, async ({ page }) => {
      await page.goto(`/#/${from}`);
      const search = page.getByRole('navigation', { name: 'Main' }).getByRole('button', { name: 'Search' });
      await expect(page.getByRole('heading', { level: 1 }).or(page.getByRole('heading', { name: 'Your archive is empty' })).first()).toBeVisible();
      await search.click();
      await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
      await expect(page.locator('.toasts .msg')).toHaveText('Nothing to search yet');
      expect(await page.evaluate(() => document.activeElement !== document.body)).toBe(true);
    });
  }
});

test('somebody who may not upload is not told to', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => p !== 'upload' && p !== 'manage_settings') } });
  });
  await page.goto('/#/library');
  await expect(page.getByText('Nothing has been filed yet.')).toBeVisible();
  await expect(page.getByText('Other ways in')).toHaveCount(0);
  await expect(page.getByText('Photograph paper')).toHaveCount(0);
});

test('somebody who may upload but not set up email is told whom to ask', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => p !== 'manage_settings') } });
  });
  await page.goto('/#/library');
  await expect(page.getByText('Ask an admin which address to send attachments to.')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Set up the email inbox' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: /Photograph paper/ })).toBeVisible();
});

test('somebody who may add files but not view them is told so, and that an upload arrived', async ({ page, expectError }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), perms: ['upload'] } });
  });
  // Each of the two looks at the Library is refused three times.
  for (const path of ['/api/desk', '/api/facets', '/api/arrivals', '/api/piles']) for (let i = 0; i < 2; i++) expectError(403, path);
  await page.route(/\/api\/(documents|desk|facets|arrivals|piles)(\?|$)/, (route) => route.fulfill(route.request().method() === 'POST'
    ? { json: { results: [{ name: 'a.pdf', document_id: 1 }] } }
    : { status: 403, json: { error: 'forbidden' } }));
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { name: 'You can add files here' })).toBeVisible();
  await expect(page.locator('#barhost .l-band')).toHaveJSProperty('hidden', true);
  await page.evaluate(async () => {
    const { uploadFiles } = await window.appModule('upload.js');
    uploadFiles([new File(['%PDF'], 'a.pdf', { type: 'application/pdf' })]);
  });
  await expect(page.getByRole('heading', { name: 'Your upload arrived' })).toBeVisible();
  await expect(page.getByText('Ask an admin')).toHaveCount(0);
});

test('search comes back once the Library may be seen again', async ({ page, expectError }) => {
  let refused = true;
  for (const path of ['/api/desk', '/api/facets', '/api/arrivals', '/api/piles']) expectError(403, path);
  // Real documents: an archive with nothing in it has no search bar anyway.
  await page.unrouteAll();
  await page.route(/\/api\/(desk|facets|arrivals|piles)(\?|$)/, (route) => (refused ? route.fulfill({ status: 403, json: { error: 'forbidden' } }) : route.fallback()));
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { name: 'No documents to show yet' }).or(page.getByRole('heading', { name: 'You can add files here' }))).toBeVisible();
  await expect(page.locator('#barhost .l-band')).toHaveJSProperty('hidden', true);
  // The right to view is given while the page is open, and the list is asked for again.
  refused = false;
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(page.locator('.l-desk-folder').first()).toBeVisible();
  await expect(page.locator('#barhost .l-band')).toHaveJSProperty('hidden', false);
});

test.describe('on a phone', () => {
  test.use({ viewport: PHONE, hasTouch: true, isMobile: true });

  test('messages keep their usual place where there is no search bar', async ({ page, expectError }) => {
    await page.route('**/api/me', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), perms: ['upload'] } });
    });
    for (const path of ['/api/desk', '/api/facets', '/api/arrivals', '/api/piles']) expectError(403, path);
    await page.route(/\/api\/(desk|facets|arrivals|piles)(\?|$)/, (route) => route.fulfill({ status: 403, json: { error: 'forbidden' } }));
    await page.goto('/#/library');
    await expect(page.getByRole('heading', { name: 'You can add files here' })).toBeVisible();
    await page.evaluate(async () => {
      const { toast } = await window.appModule('toast.js');
      toast('Copied');
    });
    await expect(page.locator('.toasts')).toHaveCSS('bottom', '84px');
  });
});
