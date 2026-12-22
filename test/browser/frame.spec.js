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

// From here on only what a test lets run does, so the old page cannot time out under its checks.
async function stopClock(page) {
  await page.clock.install({ time: new Date('2026-06-01T12:00:00') });
  await page.clock.pauseAt(new Date('2026-06-01T12:00:05'));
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
  await expect(page.locator('.entry .thumb.has-image').first()).toBeVisible();
  // A fade that is over is taken off its picture, or whatever moves its row would run it again.
  await expect(page.locator('.entry img.fresh')).toHaveCount(0);
  const release = await holdDocument(page, id);
  await stopClock(page);
  await open(page, row);
  const old = page.locator('.leaving-page');
  await expect(old.locator('.entry', { hasText: title })).toBeVisible();
  await expect(old).toHaveAttribute('inert', '');
  // Nor does anything in it play its way in a second time.
  expect(await old.evaluate((el) => el.getAnimations({ subtree: true }).filter((a) => a.animationName === 'fade-in').length)).toBe(0);
  await expect(page).toHaveTitle(/^Document/);
  await expect(page.locator('#page')).toBeFocused();
  release();
  await expect(page.locator('.doc-side')).toBeVisible();
  await expect(old).toHaveCount(0);
});

test('a page that draws nothing does not keep the old one up', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  const release = await holdDocument(page, id);
  await open(page, row);
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  release();
});

test('going back while the next page waits shows the page again', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  const release = await holdDocument(page, id);
  await stopClock(page);
  await open(page, row);
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  await page.goBack();
  await expect(page.locator('#page .entry', { hasText: title })).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  release();
});

test.describe('in a short wide window', () => {
  test.use({ viewport: { width: 1440, height: 500 }, isMobile: false, hasTouch: false });

  test('a panel of the page left stays where it was scrolled', async ({ page }) => {
    await page.goto('/#/library');
    const rail = page.locator('.rail');
    await expect(rail.getByRole('button').first()).toBeVisible();
    await rail.evaluate((el) => { el.scrollTop = 120; });
    expect(await rail.evaluate((el) => el.scrollTop)).toBe(120);
    let release;
    const gate = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/trash**', async (route) => {
      await gate;
      await route.continue();
    });
    await stopClock(page);
    await page.getByRole('link', { name: 'Trash' }).click();
    await expect(page.locator('.leaving-page .rail')).toBeVisible();
    expect(await page.locator('.leaving-page .rail').evaluate((el) => el.scrollTop)).toBe(120);
    release();
  });
});

test('turning the page before the first has come leaves no stand-in under the next', async ({ page }) => {
  await page.goto('/#/library');
  const { documents } = await (await page.request.get('/api/documents')).json();
  const { id } = documents.find((d) => d.pages > 1 && d.status === 'ready');
  await page.locator(`.entry[data-id="${id}"]`).scrollIntoViewIfNeeded();
  await expect(page.locator(`.entry[data-id="${id}"] .thumb.has-image`)).toBeVisible();
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route('**/pages/**', async (route) => {
    await gate;
    await route.continue();
  });
  await page.evaluate((doc) => { location.hash = `#/doc/${doc}`; }, id);
  await expect(page.locator('.page-soft')).toHaveCount(1);
  await page.keyboard.press('ArrowRight');
  await expect(page.locator('.paper.scan')).toHaveAttribute('aria-label', /^Page 2 of/);
  await expect(page.locator('.page-soft')).toHaveCount(0);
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
