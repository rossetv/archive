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

test('every match can be selected, beyond the rows on screen', async ({ page }) => {
  // A page of three rows, so that there are more matches than rows.
  await page.route('**/library/state.js', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, body: (await response.text()).replace(/PAGE = \d+/, 'PAGE = 3') });
  });
  await page.goto('/#/library');
  const { total } = await (await page.request.get('/api/documents/ids')).json();
  await page.getByRole('search').locator('button', { hasText: 'Select' }).click();
  const bar = page.getByRole('toolbar', { name: 'Selection' });
  await bar.getByRole('button', { name: /documents$|^None yet$/ }).click();
  await page.getByRole('menuitem', { name: `Select all ${total} matching` }).click();
  await expect(bar.getByText(`${total} selected`)).toBeVisible();
});

test('an undo that leaves a document says so', async ({ page, standin }) => {
  const own = [await addDocument(page, standin), await addDocument(page, standin)];
  await page.goto('/#/library');
  await page.getByRole('search').locator('button', { hasText: 'Select' }).click();
  for (const { title } of own) await page.locator('#results').getByRole('link', { name: title, exact: true }).first().click();
  await page.getByRole('toolbar', { name: 'Selection' }).locator('button', { hasText: 'Trash' }).click();
  await expect(page.getByRole('button', { name: 'Undo' })).toBeVisible();
  const restored = await page.request.post(`/api/documents/${own[0].id}/restore`, { headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(restored.ok()).toBe(true);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.getByRole('status').getByText('1 undone, 1 had changed since')).toBeVisible();
});
