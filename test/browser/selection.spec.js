const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

test('selected documents are moved to the Trash together', async ({ page, standin }) => {
  const own = [await addDocument(page, standin), await addDocument(page, standin)];
  await page.goto('/#/library');
  // By text: a narrow window shows these buttons as icons only.
  await page.getByRole('search').locator('button', { hasText: 'Select' }).click();
  for (const { title } of own) await page.locator('#results').getByRole('link', { name: title, exact: true }).first().click();
  await page.getByRole('toolbar', { name: 'Selection' }).locator('button', { hasText: 'Trash' }).click();
  for (const { id, title } of own) {
    await expect(page.locator('#results').getByRole('link', { name: title, exact: true })).toHaveCount(0);
    expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBe(true);
  }
});
