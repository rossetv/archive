const { test, expect } = require('./support/fixtures');
const { openQuestion } = require('./support/helpers');

test.use({ standinFlags: ['-desk'] });

// The desk's one paper that waits for its password.
async function openLocked(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  const { id } = documents.find((d) => d.reason === 'Password protected');
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  return { id, callout: page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout') };
}

test('a locked paper says so and leads to Review, with no password field', async ({ page }) => {
  const { id, callout } = await openLocked(page);
  await expect(callout).toContainText('It is locked with a password. “Looks right” keeps it as it is.');
  await expect(callout.locator('input')).toHaveCount(0);
  await expect(callout.getByRole('button')).toHaveText(['Unlock it', 'Looks right']);
  await callout.getByRole('button', { name: 'Unlock it' }).click();
  await expect(page).toHaveURL(new RegExp(`#/review.*\\b${id}\\b`));
});

const sheet = (page) => page.locator('.reader .paper.none');
const lock = (page) => page.evaluate(async () => (await window.appModule('icons.js')).icon('lock').innerHTML);

test('where its pages would be it has a padlock, its words and the way to Review', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  const { id } = documents.find((d) => d.reason === 'Password protected');
  await page.goto(`/#/doc/${id}`);
  await expect(sheet(page)).toContainText('This file is locked with a password');
  expect(await sheet(page).locator('svg').innerHTML()).toBe(await lock(page));
  // Beside the details, which have the same button, the sheet leaves it to them.
  const unlock = sheet(page).locator('button', { hasText: 'Unlock it' });
  if (page.viewportSize().width >= 1060) {
    await expect(page.locator('.doc-side .callout').getByRole('button', { name: 'Unlock it' })).toBeVisible();
    await expect(unlock).toBeHidden();
    return;
  }
  await unlock.click();
  await expect(page).toHaveURL(new RegExp(`#/review.*\\b${id}\\b`));
});

test('a damaged file has no padlock and keeps its own words', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  const { id } = documents.find((d) => d.reason === 'Password protected');
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), cause: 'unreadable', reason: 'Could not be read as a PDF' } });
  });
  await page.goto(`/#/doc/${id}`);
  await expect(sheet(page)).toContainText('This file has no pages to show');
  await expect(sheet(page).locator('button, svg')).toHaveCount(0);
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('a locked paper says so and offers nothing', async ({ page }) => {
    const { callout } = await openLocked(page);
    await expect(callout).toContainText('Password protected');
    await expect(callout.locator('input, button')).toHaveCount(0);
    await expect(sheet(page)).toContainText('This file is locked with a password');
    await expect(sheet(page).locator('button')).toHaveCount(0);
  });
});
