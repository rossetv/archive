const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');

// The message on screen; the status role also reads each one out and marks loading.
const message = (page) => page.locator('.toast:not(.leaving) .msg');

async function upload(page, file) {
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: 'Upload', exact: true }).click();
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/documents'),
    (await chooser).setFiles(file),
  ]);
  return (await response.json()).results[0];
}

test('an uploaded file arrives and is filed', async ({ page, standin }) => {
  const file = newPDF(standin);
  await page.goto('/#/library');
  const { document_id: id } = await upload(page, file);
  await expect(message(page)).toContainText(`${file.name} added`);

  const doc = await filed(page, id);
  expect(doc.status).toBe('ready');
  expect(doc.sender.name).toBeTruthy();
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(doc.title);
});

test('a file already in the archive is said to be', async ({ page, standin }) => {
  const file = newPDF(standin);
  await page.goto('/#/library');
  const first = await upload(page, file);
  await expect(message(page)).toContainText(`${file.name} added`);
  // The first one's filing is reported later: waited for, so that it cannot land on top of the answer to the second.
  await expect(message(page)).toContainText('Filed: ');
  const second = await upload(page, file);
  await expect(message(page)).toContainText(`${file.name} is already in the archive`);
  expect(second.document_id).toBe(first.document_id);
});
