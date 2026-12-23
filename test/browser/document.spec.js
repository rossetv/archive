const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { addDocument, filed } = require('./support/documents');
const { noSidewaysScroll, settled, besidePaper, openDetails } = require('./support/helpers');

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

  await openDetails(page);
  await page.getByRole('button', { name: 'History' }).click();
  await page.getByRole('button', { name: 'Undo' }).first().click();
  await expect(field).toHaveValue(title);
});

test('news of a change elsewhere redraws the page, keeping what is being typed and the page being read', async ({ page, standin }) => {
  const sample = fs.readFileSync(path.join(standin.info.samples, 'born-digital-12pages.pdf'));
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const added = await page.request.post('/api/documents', { headers, multipart: { files: { name: 'long.pdf', mimeType: 'application/pdf', buffer: sample } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await page.goto(`/#/doc/${id}?page=3`);
  const note = page.getByRole('textbox', { name: 'Note' });
  await openDetails(page);
  await note.fill('Half a sentence');
  const scrolled = await page.evaluate(() => scrollY);
  const changed = await page.request.patch(`/api/documents/${id}`, { headers, data: { title: 'Changed elsewhere' } });
  expect(changed.ok(), await changed.text()).toBe(true);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Changed elsewhere');
  await expect(note).toBeFocused();
  await expect(note).toHaveValue('Half a sentence');
  // Where the note is in a sheet, the reader has had to go back up to the line that opens it.
  if (besidePaper(page)) await expect(page.getByRole('group', { name: 'Page 3 of 12' })).toBeInViewport();
  else expect(await page.evaluate(() => scrollY)).toBe(scrolled);
});

test('news that comes while the page is first being read is not lost', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  let release, read;
  const held = new Promise((resolve) => { release = resolve; });
  const answered = new Promise((resolve) => { read = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    read();
    await held;
    await route.fulfill({ response });
  }, { times: 1 });
  await page.goto(`/#/doc/${id}`);
  await answered;
  const changed = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { title: 'Changed meanwhile' } });
  expect(changed.ok(), await changed.text()).toBe(true);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  release();
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Changed meanwhile');
});
