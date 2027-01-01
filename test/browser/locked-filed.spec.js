// A locked paper that was filed as it is: it keeps its padlock, and is asked about nowhere.
const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { filed } = require('./support/documents');

// It adds a document, which other tests must not see.
test.use({ ownStandin: true });

test('a locked paper filed as it is has its padlock in the Library, in Activity and in the Trash', async ({ page, standin }) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const buffer = fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf'));
  const added = await page.request.post('/api/documents', { headers, multipart: { files: { name: 'locked.pdf', mimeType: 'application/pdf', buffer } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await expect.poll(async () => (await page.request.post(`/api/documents/${id}/confirm`, { headers })).status()).toBe(200);

  await page.goto('/#/library?sort=added');
  const card = page.locator(`.l-card[data-id="${id}"]`);
  await expect(card.locator('.l-card-lock')).toBeVisible();
  await card.click();
  const large = page.locator('.l-view');
  await expect(large.locator('.l-view-lock')).toBeVisible();
  await expect(large.getByRole('textbox')).toHaveCount(0);

  await page.goto('/#/activity');
  const lying = page.locator(`.dk-came [data-k="doc-${id}"]`);
  const padlock = await page.evaluate(async () => (await window.appModule('icons.js')).icon('lock').innerHTML);
  expect(await lying.locator('.dk-pg svg').innerHTML()).toBe(padlock);

  expect((await page.request.post(`/api/documents/${id}/trash`, { headers })).ok()).toBe(true);
  await page.goto('/#/trash');
  await expect(page.locator('.td-p .thumb.locked svg')).toBeVisible();
  await page.goto(`/#/trash?paper=${id}`);
  await expect(page.locator('.td-view .thumb.locked svg')).toBeVisible();
});
