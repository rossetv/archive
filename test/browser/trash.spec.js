const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

test('a document moves to the Trash and is restored from it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Move to Trash' }).click();
  // The next page may still be loading, with a status of its own.
  await expect(page.getByRole('status').filter({ hasText: 'Moved to Trash' })).toHaveCount(1);

  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  await expect(row).toBeVisible();
  await noSidewaysScroll(page);
  await row.getByRole('button', { name: 'Restore' }).click();
  await expect(row).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});
