const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

async function addTrashed(page, standin, count) {
  const docs = [];
  for (let i = 0; i < count; i++) {
    const doc = await addDocument(page, standin);
    const moved = await page.request.post(`/api/documents/${doc.id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } });
    expect(moved.ok(), await moved.text()).toBe(true);
    docs.push(doc);
  }
  return docs;
}

const inTrash = async (page, id) => Boolean((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash);

test('a double tap on Restore asks once', async ({ page, standin }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  let asked = 0;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/restore`, async (route) => {
    asked++;
    await held;
    await route.continue();
  });

  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  await row.getByRole('button', { name: 'Restore' }).dblclick();
  await expect(row.getByRole('button', { name: 'Restore' })).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(row).toHaveCount(0);
  expect(asked).toBe(1);
});

test('documents in the Trash are found by name and restored together', async ({ page, standin }) => {
  const [one, two, kept] = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  const rows = page.locator('.trash-list .li');
  const filter = page.getByRole('searchbox', { name: 'Filter the Trash' });

  await filter.fill(one.title.replace('Own', 'ówn'));
  await expect(rows).toHaveCount(1);
  await noSidewaysScroll(page);
  await page.getByRole('checkbox', { name: `Select ${one.title}` }).click();
  await filter.fill(two.title);
  await page.getByRole('checkbox', { name: `Select ${two.title}` }).click();
  await filter.fill(kept.title);
  await page.getByRole('button', { name: 'Restore 2 selected (2 hidden)' }).click();
  await expect(page.locator('.toast .msg')).toContainText('Restored 2 documents');

  await filter.fill('');
  await expect(page.locator('.li', { hasText: kept.title })).toBeVisible();
  await expect(page.locator('.li', { hasText: one.title })).toHaveCount(0);
  await expect(page.locator('.li', { hasText: two.title })).toHaveCount(0);
  expect(await inTrash(page, one.id)).toBe(false);
  expect(await inTrash(page, two.id)).toBe(false);
  expect(await inTrash(page, kept.id)).toBe(true);
});

test('a row in the Trash opens its document', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  // Page images of a trashed document may be refused.
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.goto('/#/trash');
  await page.getByRole('link', { name: title }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await expect(page.getByText(title).first()).toBeVisible();
});

test('an empty Trash says so once', async ({ page }) => {
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents: [] } }));
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { name: 'Trash is empty' })).toBeVisible();
  await expect(page.getByText(/30 days/)).toHaveCount(1);
  await expect(page.getByText('Empty', { exact: true })).toHaveCount(0);
});
