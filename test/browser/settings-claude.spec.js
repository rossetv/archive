const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const since = '2026-01-05T12:00:00Z';
const alex = { id: 7, user: { id: 1, name: 'Alex' }, since };
const sam = { id: 7, user: { id: 2, name: 'Sam' }, since };

const open = async (page) => {
  const deleted = [];
  await page.route('**/api/connector', (route) => route.fulfill({ json: { url: '', clients: [alex, sam], activity: [] } }));
  await page.route('**/api/connector/clients/**', (route) => {
    deleted.push(new URL(route.request().url()).pathname.replace(/^.*\/api/, '/api'));
    return route.fulfill({ status: 204 });
  });
  await page.goto('/#/settings/claude');
  await expect(page.getByRole('heading', { name: 'Claude connector' })).toBeVisible();
  return deleted;
};
const confirm = (page, name) => page.getByRole('dialog').getByRole('button', { name, exact: true }).click();

test('disconnecting one person leaves the others on the same connection', async ({ page }) => {
  const deleted = await open(page);
  await page.getByRole('button', { name: 'Disconnect Sam' }).click();
  await confirm(page, 'Disconnect');
  await expect(page.getByRole('button', { name: 'Disconnect Sam' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Disconnect Alex' })).toBeVisible();
  expect(deleted).toEqual(['/api/connector/clients/7/users/2']);
  await noSidewaysScroll(page);
});

test('a shared connection can still be ended for everybody', async ({ page }) => {
  const deleted = await open(page);
  await page.getByRole('button', { name: 'Disconnect everybody' }).click();
  await expect(page.getByRole('dialog')).toContainText('Alex and Sam');
  await confirm(page, 'Disconnect everybody');
  await expect(page.getByText('Nobody has connected yet.')).toBeVisible();
  expect(deleted).toEqual(['/api/connector/clients/7']);
});

test('Claude on the same computer is allowed from here, and saved with the sign-in settings', async ({ page }) => {
  let sent;
  await page.route('**/api/settings/signin', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sent = route.request().postDataJSON();
    return route.fulfill({ json: sent });
  });
  const before = await (await page.request.get('/api/settings/signin')).json();
  await open(page);
  await page.getByRole('switch', { name: 'Allow Claude clients on the same computer' }).click();
  await page.getByRole('region', { name: 'Unsaved changes' }).getByRole('button', { name: 'Save' }).click();
  await expect.poll(() => sent).toEqual({ ...before, allow_loopback_redirects: true });
});

test('copying answers on the button, and only a failure says more', async ({ page }) => {
  await page.addInitScript(() => {
    navigator.clipboard.writeText = () => (window.refuseCopy ? Promise.reject(new Error('no')) : Promise.resolve());
  });
  await open(page);
  const button = page.getByRole('button', { name: 'Copy address' });
  await button.click();
  await expect(button).toHaveText('Copied');
  await expect(page.locator('.copyline [role="status"]').filter({ hasText: 'Copied' })).toHaveCount(1);
  await expect(page.locator('.toasts .msg')).toHaveCount(0);
  await expect(button).toHaveText('Copy');
  await page.evaluate(() => { window.refuseCopy = true; });
  await button.click();
  await expect(page.locator('.toasts .msg')).toContainText('Couldn’t copy');
});
