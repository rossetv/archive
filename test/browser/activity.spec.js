const { test, expect } = require('./support/fixtures');
const { addDocument, newPDF, filed } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

test('a recently added document opens from Activity', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  await noSidewaysScroll(page);
  await page.getByRole('link', { name: title, exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('a document the AI refused needs a look, and Retry files it', async ({ page, standin }) => {
  const file = newPDF(standin);
  let id;
  await standin.control('/ai', { mode: 'error400' });
  try {
    const added = await page.request.post('/api/documents', { headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: file } });
    id = (await added.json()).results[0].document_id;
    expect((await filed(page, id)).status).toBe('needs');
  } finally {
    await standin.control('/ai', { mode: 'ok' });
  }

  await page.goto('/#/activity');
  const row = page.locator('.li', { has: page.locator(`a[href="#/doc/${id}"]`) });
  await row.getByRole('button', { name: 'Retry' }).click();
  await expect(row.getByRole('button', { name: 'Retry' })).toHaveCount(0);
  expect((await filed(page, id)).status).toBe('ready');
});
