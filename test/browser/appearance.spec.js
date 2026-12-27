// The theme from the first paint on, and stylesheets that fail to arrive.
const { test, expect } = require('./support/fixtures');
const { themed } = require('./support/helpers');

const theme = (page) => page.locator('html');

test('a light-theme reader is in light before any module has run', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('archive-theme', 'light'));
  await page.route('**/js/main.js', () => {});
  await page.goto('/#/library', { waitUntil: 'commit' });
  await expect(theme(page)).toHaveAttribute('data-theme', 'light');
});

test('dark is the default, and System follows the system and is remembered', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto('/#/library');
  await expect(theme(page)).toHaveAttribute('data-theme', 'dark');
  await page.getByRole('button', { name: /^Account:/ }).click();
  await page.getByRole('menuitemradio', { name: 'System' }).click();
  await themed(page, 'light');
  await page.reload();
  await expect(theme(page)).toHaveAttribute('data-theme', 'light');
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect(theme(page)).toHaveAttribute('data-theme', 'dark');
});

test('a chosen theme does not wait for a cross-fade that is slow to start', async ({ page }) => {
  // As where the browser is too busy to draw the frame that a cross-fade starts from.
  await page.addInitScript(() => {
    Document.prototype.startViewTransition = (change) => {
      window.changes = 0;
      return { ready: new Promise(() => {}), skipTransition: () => { window.changes += 1; change(); } };
    };
  });
  await page.goto('/#/library');
  await expect(theme(page)).toHaveAttribute('data-theme', 'dark');
  await page.evaluate(() => window.archiveTheme.set('light'));
  await expect(theme(page)).toHaveAttribute('data-theme', 'light');
  expect(await page.evaluate(() => window.changes)).toBe(1);
});

test('a stylesheet that failed to load is asked for again', async ({ page, expectError }) => {
  let asked = 0;
  await page.route('**/css/trash.css*', (route) => (asked++ ? route.fallback() : route.fulfill({ status: 500, body: 'no' })));
  expectError(500, '/css/trash.css');
  await page.goto('/#/trash');
  const rules = () => page.evaluate(() => {
    try { return document.querySelector('link[href*="/css/trash.css"]').sheet.cssRules.length; } catch { return 0; }
  });
  await expect.poll(rules).toBeGreaterThan(0);
  expect(asked).toBe(2);
});

test('the theme choice is told to the server, which renders pages that run no script', async ({ page, context }) => {
  const cookie = async () => (await context.cookies()).find((c) => c.name === 'theme')?.value;
  await page.goto('/#/library');
  await expect.poll(cookie).toBe('dark');
  await page.evaluate(() => window.archiveTheme.set('system'));
  await themed(page, 'light');
  await expect.poll(cookie).toBe('system');
});

test('a change of theme is made at once, with no colour easing behind it', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.goto('/#/library');
  await expect(page.getByRole('button', { name: /^Account:/ })).toBeVisible();
  await page.evaluate(() => window.archiveTheme.set('system'));
  const eased = () => page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done(window.eased)))));
  await page.evaluate(() => {
    window.eased = 0;
    addEventListener('transitionrun', () => { window.eased++; }, true);
  });
  await page.emulateMedia({ colorScheme: 'light' });
  await expect(theme(page)).toHaveAttribute('data-theme', 'light');
  expect(await eased()).toBe(0);
  await page.evaluate(() => window.archiveTheme.set('dark'));
  expect(await eased()).toBe(0);
});

test('the account page shows System as chosen', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('archive-theme', 'system'));
  await page.goto('/#/settings/account');
  await expect(page.getByRole('group', { name: 'Theme' }).getByRole('button', { name: 'System' })).toHaveAttribute('aria-pressed', 'true');
});
