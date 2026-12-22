const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-mode', 'access'] });

test('the gateway signs the person in', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Account: Alex' })).toBeVisible();
});

test.describe('without the gateway’s token', () => {
  test.use({ user: null });

  test('a session cookie alone signs nobody in', async ({ page, context, standin }) => {
    await context.addCookies([{ name: '__Host-archive', value: standin.info.alex.session, domain: 'localhost', path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    expect((await page.request.get('/api/me')).status()).toBe(401);
  });
});
