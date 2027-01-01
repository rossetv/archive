// A locked paper that was filed as it is: it keeps its padlock, and is asked about nowhere.
const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { filed } = require('./support/documents');
const { openQuestion } = require('./support/helpers');

// It adds a document, which other tests must not see.
test.use({ ownStandin: true });

const locked = (standin) => fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf'));
const keepAsItIs = async (page, standin, id) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  await expect.poll(async () => (await page.request.post(`/api/documents/${id}/confirm`, { headers })).status()).toBe(200);
};

test('a locked paper filed as it is has its padlock in the Library, in Activity and in the Trash', async ({ page, standin }) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const added = await page.request.post('/api/documents', { headers, multipart: { files: { name: 'locked.pdf', mimeType: 'application/pdf', buffer: locked(standin) } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await keepAsItIs(page, standin, id);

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

test('a locked paper kept as it is during the visit has its padlock in the place for what has just come in', async ({ page, standin }) => {
  await page.goto('/#/library');
  await expect(page.locator('.l-desk [data-key="all"]')).toBeVisible();
  const sent = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/documents');
  await page.evaluate(async (bytes) => (await window.appModule('upload.js')).uploadFiles([new File([new Uint8Array(bytes)], 'locked.pdf', { type: 'application/pdf' })]), [...locked(standin)]);
  const [{ document_id: id }] = (await (await sent).json()).results;
  await filed(page, id);
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  await page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout').getByRole('button', { name: 'Looks right' }).click();
  await expect.poll(async () => (await (await page.request.get(`/api/documents/${id}`)).json()).status).not.toBe('needs');
  await page.goto('/#/library');
  await expect(page.locator('.l-add-slot .l-add-page svg')).toBeVisible();
});

test('a locked paper among the picked ones has its padlock in the hand, and its page once it is unlocked', async ({ page, standin }) => {
  test.skip(page.viewportSize().width < 1000, 'the bar has no room for the hand');
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const added = await page.request.post('/api/documents', { headers, multipart: { files: { name: 'locked.pdf', mimeType: 'application/pdf', buffer: locked(standin) } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await keepAsItIs(page, standin, id);
  await page.goto('/#/library?sort=added');
  const card = page.locator(`.l-open .l-card[data-id="${id}"]`);
  await expect(card).toBeVisible();
  await page.evaluate(async () => (await window.appModule('library/pick.js')).start());
  await card.click();
  const hand = page.locator('.l-pick-hand > span');
  await expect(hand.locator('svg')).toBeVisible();

  await page.route(/\/api\/documents\?/, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const d of json.documents) if (d.id === id) delete d.cause;
    await route.fulfill({ response, json });
  });
  await page.route(`**/api/documents/${id}/thumb*`, (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="210" height="297"/>' }));
  await page.evaluate(async () => (await window.appModule('library/data.js')).load({ quiet: true }));
  await expect(hand.locator('img')).toBeVisible();
  await expect(hand.locator('svg')).toHaveCount(0);
});
