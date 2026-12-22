const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, settled } = require('./support/helpers');

test('a document opens and shows its page', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(title);
  await expect.poll(() => page.getByRole('img', { name: 'Page 1 of 1' }).evaluate((img) => img.naturalWidth)).toBeGreaterThan(0);
  await settled(page);
  await noSidewaysScroll(page);
});

test('an edited title is saved, and Undo restores it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const field = page.getByRole('textbox', { name: 'Title' });
  await field.fill(`${title}, edited`);
  await field.press('Enter');
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  await page.reload();
  await expect(field).toHaveValue(`${title}, edited`);

  await page.getByRole('button', { name: 'Undo' }).first().click();
  await expect(field).toHaveValue(title);
});
