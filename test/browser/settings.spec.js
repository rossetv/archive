const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, overflows } = require('./support/helpers');
const { addDocument } = require('./support/documents');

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
      // The people list and the mail page do not fit a phone yet; once one does, delete its name here.
      if (isMobile && ['users', 'email'].includes(name)) await overflows(page);
      else await noSidewaysScroll(page);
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

test.describe('saving', () => {
  test.use({ ownStandin: true });

  test('a name with nowhere to break stays inside the window on a phone', async ({ page, standin, isMobile }) => {
    test.skip(!isMobile, 'only a narrow window is at risk');
    const name = 'x'.repeat(200);
    const { id } = await addDocument(page, standin);
    const patched = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { sender: { name }, add_tags: [{ name }] } });
    expect(patched.ok(), await patched.text()).toBe(true);
    for (const [path, heading] of Object.entries(PAGES)) {
      // The people list and the mail page do not fit a phone whatever the names are.
      if (['users', 'email'].includes(path)) continue;
      await test.step(path, async () => {
        await page.goto(`/#/settings/${path}`);
        await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
        if (path === 'taxonomy') {
          await expect(page.getByRole('cell', { name, exact: true })).toBeVisible();
          await noSidewaysScroll(page);
          await page.getByRole('tab', { name: /^Tags/ }).click();
          await expect(page.getByRole('cell', { name, exact: true })).toBeVisible();
        }
        await noSidewaysScroll(page);
      });
    }
  });

  test('a rule of one’s own is still there after a reload', async ({ page }) => {
    await page.goto('/#/settings/rules');
    await page.getByRole('button', { name: 'Add rule' }).click();
    await page.getByRole('textbox', { name: 'Rule 1' }).fill('File anything about the boiler under Home');
    await page.getByRole('button', { name: 'Save' }).click();
    await expect(page.getByRole('region', { name: 'Unsaved changes' })).toHaveCount(0);
    await page.reload();
    await expect(page.getByRole('textbox', { name: 'Rule 1' })).toHaveValue('File anything about the boiler under Home');
  });
});
