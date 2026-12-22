const { test, expect } = require('./support/fixtures');

// The lists are answered as those of an archive with nothing filed.
test.beforeEach(async ({ page }) => {
  await page.route(/\/api\/(documents|facets|arrivals)(\?|$)/, async (route) => {
    const path = new URL(route.request().url()).pathname;
    const json = await (await route.fetch()).json();
    await route.fulfill({
      json: path.endsWith('documents') ? { ...json, documents: [], total: 0, next_cursor: '' }
        : path.endsWith('facets') ? { total: 0 }
          : { ...json, processing: [], needs_look: [], processing_total: 0, needs_look_total: 0 },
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
    await expect(page.getByRole('button', { name: /Add your first document/ })).toContainText('A PDF, or a photo of a letter or receipt');
    await expect(page.getByText('Drop PDFs')).toHaveCount(0);
  });
});

test('somebody who may not upload is not told to', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => p !== 'upload' && p !== 'manage_settings') } });
  });
  await page.goto('/#/library');
  await expect(page.getByText('Nothing has been filed yet.')).toBeVisible();
  await expect(page.getByText('Ask an admin which address')).toBeVisible();
  await expect(page.getByText('Photograph paper')).toHaveCount(0);
});
