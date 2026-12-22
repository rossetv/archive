const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// Flags no other file asks for give this one a stand-in of its own, which it may change.
test.use({ standinFlags: ['-docs', '2'] });

const bar = (page) => page.getByRole('region', { name: 'Unsaved changes' });

test('gateway values that would lock the saver out are refused and kept on screen', async ({ page }) => {
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /Single sign-on/ }).click();
  await page.getByLabel('Team domain').fill('yourteam');
  await page.getByLabel('Web app AUD tag').fill('web-tag');
  await page.getByRole('button', { name: 'Check the gateway' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'did not come through the gateway' })).toBeVisible();
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('did not come through the gateway')).toHaveCount(2);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.getByLabel('Team domain')).toHaveValue('yourteam');
  expect((await (await page.request.get('/api/settings/signin')).json()).mode).toBe('own');
  await noSidewaysScroll(page);
});

test('a proxy is filled in from the request and saved', async ({ page, context }) => {
  await context.setExtraHTTPHeaders({ 'X-Forwarded-For': '203.0.113.9' });
  await page.goto('/#/settings/signin');
  await page.getByRole('button', { name: 'Fill in from this request' }).click();
  await expect(page.getByLabel('Proxy addresses')).toHaveValue('127.0.0.1');
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('takes your address to be 203.0.113.9')).toBeVisible();
  await expect(page.getByLabel('Address header')).toHaveValue('X-Forwarded-For');
  await noSidewaysScroll(page);
});

test('saying no to a change of mode reports no error and keeps the change', async ({ page }) => {
  // The server's answer for someone who is behind the gateway; this stand-in has none in front.
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: 'Fine.' } }));
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /Single sign-on/ }).click();
  await page.getByLabel('Team domain').fill('yourteam');
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(bar(page).getByRole('button', { name: 'Save' })).toBeEnabled();
  await expect(page.locator('.toasts .msg')).toHaveCount(0);
  await expect(page.getByLabel('Team domain')).toHaveValue('yourteam');
});
