// The frame and the way through: moving between pages, the account menu and undoing from a message.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

// Keeps every read of one document waiting until the returned function is called.
async function holdDocument(page, id) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    await gate;
    await route.continue();
  });
  return release;
}

// A wide window shows the row in the preview first, and opens it from there.
async function open(page, row) {
  await row.click();
  if (page.viewportSize().width >= 1100) await page.locator('.preview').getByRole('link', { name: 'Open' }).click();
}

test('the page left stays, out of reach, until the next one draws', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  const release = await holdDocument(page, id);
  // Stops the clock, so that the old page cannot time out under the checks.
  await page.clock.install();
  await open(page, row);
  const old = page.locator('.leaving-page');
  await expect(old.locator('.entry', { hasText: title })).toBeVisible();
  await expect(old).toHaveAttribute('inert', '');
  await expect(page).toHaveTitle(/^Document/);
  await expect(page.locator('#page')).toBeFocused();
  release();
  await expect(page.locator('.doc-side')).toBeVisible();
  await expect(old).toHaveCount(0);
});

test('a page that draws nothing does not keep the old one up, nor does going back', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  const release = await holdDocument(page, id);
  await open(page, row);
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  await page.goBack();
  await expect(row).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  release();
});

test('Undo of Trash puts the document back and leaves you where you are', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Move to Trash' }).click();
  await expect(page.locator('.toast .msg')).toHaveText(`“${title}” moved to Trash`);
  await expect(page.locator('.entry', { hasText: title })).toHaveCount(0);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.entry', { hasText: title })).toBeVisible();
  await expect(page).toHaveURL(/#\/library$/);
});

test('choosing a theme keeps the menu open, with the choice ticked', async ({ page }) => {
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Account:/ }).click();
  const light = page.getByRole('menuitemradio', { name: 'Light' });
  await light.click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await expect(light).toHaveAttribute('aria-checked', 'true');
  await expect(page.getByRole('menuitemradio', { name: 'Dark' })).toHaveAttribute('aria-checked', 'false');
  await expect(page.getByRole('menu')).toBeVisible();
});
