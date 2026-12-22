const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const PAGES = {
  overview: 'Settings', account: 'Your account', signin: 'Sign-in', users: 'Users and groups',
  collections: 'Collections', ai: 'AI providers', rules: 'Classification rules', email: 'Email inbox',
  taxonomy: 'Tags, types and senders', claude: 'Claude connector', log: 'Security log',
};

test('every settings page opens for an admin', async ({ page, isMobile }) => {
  for (const [name, heading] of Object.entries(PAGES)) {
    await test.step(name, async () => {
      await page.goto(`/#/settings/${name}`);
      await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
      // The people list and the mail page do not fit a phone yet.
      if (!(isMobile && ['users', 'email'].includes(name))) await noSidewaysScroll(page);
    });
  }
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('the admin pages are refused', async ({ page }) => {
    await page.goto('/#/settings/users');
    await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
    // Not by role: a narrow window hides the list of pages.
    await expect(page.locator('nav[aria-label="Settings"] a')).toHaveText(['Your account']);
    expect((await page.request.get('/api/users')).status()).toBe(403);
    expect((await page.request.get('/api/settings/signin')).status()).toBe(403);
  });
});
