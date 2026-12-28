// The shared check on console errors, against a screen's script that does not arrive.
const { test, expect } = require('./support/fixtures');

test.skip(({ browserName }) => browserName !== 'webkit', 'only WebKit reports a script left loading');

// Asks for the Trash screen from the Library, with its script answered by the handler, once.
async function openTrash(page, handler) {
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  await page.route('**/js/trash.js', handler, { times: 1 });
  const asked = page.waitForRequest('**/js/trash.js');
  await page.evaluate(() => { location.hash = '#/trash'; });
  await asked;
}

test('a script still loading as its page is left is no failure', async ({ page }) => {
  // The real script, held until the page that asked for it has been left.
  let release;
  const left = new Promise((resolve) => { release = resolve; });
  await openTrash(page, async (route) => {
    await left;
    await route.continue().catch(() => {});
  });
  const logged = page.waitForEvent('console', (m) => m.text().includes('Importing a module script failed'));
  await page.reload();
  await logged;
  release();
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
});

test('a script that fails while its page stays is a failure', async ({ page }) => {
  test.fail();
  await openTrash(page, (route) => route.abort());
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
});
