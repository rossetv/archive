const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { filed } = require('./support/documents');

// It adds documents, which other tests must not see.
test.use({ ownStandin: true });

// A till receipt: every page seven times as tall as it is wide.
function receipt(pages = 1) {
  const text = Array.from({ length: 60 }, (_, i) => `BT /F1 9 Tf 18 ${1470 - i * 20} Td (Item ${i + 1}   oat milk   1.20) Tj ET`).join('\n');
  const sheet = '<</Type/Page/Parent 2 0 R/MediaBox[0 0 220 1500]/Contents 3 0 R/Resources<</Font<</F1<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>>>>>>>';
  const kids = Array.from({ length: pages }, (_, i) => `${4 + i} 0 R`).join(' ');
  const objects = ['<</Type/Catalog/Pages 2 0 R>>', `<</Type/Pages/Kids[${kids}]/Count ${pages}>>`,
    `<</Length ${text.length}>>stream\n${text}\nendstream\n`, ...Array(pages).fill(sheet)];
  return Buffer.from(`%PDF-1.4\n${objects.map((o, i) => `${i + 1} 0 obj${o}endobj\n`).join('')}trailer<</Root 1 0 R>>\n%%EOF\n`);
}

async function add(page, standin, name, buffer) {
  const added = await page.request.post('/api/documents', {
    headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: { name, mimeType: 'application/pdf', buffer } },
  });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  return id;
}

test('the grid shows first pages, and the drawing where a file gives none', async ({ page, standin }) => {
  const locked = await add(page, standin, 'locked.pdf', fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf')));
  const readable = await add(page, standin, 'receipt.pdf', receipt());
  await page.goto('/#/library');
  await page.getByRole('button', { name: 'Grid' }).click();
  const tile = (id) => page.locator(`#results .cards .entry[data-id="${id}"] .thumb`);
  const picture = tile(readable).locator('img');
  // Not Playwright's scroll, which in WebKit does not move to a tile left undrawn while out of sight.
  await tile(readable).evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await expect(tile(readable)).toHaveClass(/has-image/);
  // The smaller picture where it covers the tile on this screen, the larger one where it would not.
  const [shown, natural] = await picture.evaluate((img) => [img.clientWidth * devicePixelRatio, img.naturalWidth]);
  expect(natural).toBe(shown > 240 ? 480 : 240);
  // Waiting for a person, it may show only in the card above the grid.
  const drawn = page.locator(`#results .entry[data-id="${locked}"] .thumb`).first();
  await drawn.scrollIntoViewIfNeeded();
  await expect(drawn.locator('img')).toHaveCount(0);
  await expect(drawn).not.toHaveClass(/has-image/);

  // A redrawn row has the picture at once, without fading it in again.
  const doc = await (await page.request.get(`/api/documents/${readable}`)).json();
  await page.evaluate(async (d) => (await window.appModule('library/list.js')).patchRow(d), doc);
  await expect(tile(readable)).toHaveClass(/has-image/);
  await expect(picture).not.toHaveClass(/fresh/);
});

test('a tall receipt is read by width and scrolled, on its page and close up', async ({ page, standin }) => {
  const id = await add(page, standin, 'receipt.pdf', receipt());
  await page.goto(`/#/doc/${id}`);
  const sheet = page.getByRole('img', { name: 'Page 1 of 1' });
  const needed = (img) => Math.round(img.clientWidth * devicePixelRatio);
  await expect.poll(() => sheet.evaluate((img) => img.naturalWidth)).toBeGreaterThan(0);
  expect(await sheet.evaluate((img) => img.naturalWidth)).toBeGreaterThanOrEqual(await sheet.evaluate(needed));
  const normal = await sheet.evaluate((img) => img.clientWidth);
  await sheet.click();
  const view = page.getByRole('dialog', { name: 'Close up' });
  const near = view.getByRole('img', { name: 'Page 1 of 1' });
  await expect.poll(() => near.evaluate((img) => img.clientWidth)).toBeGreaterThan(normal);
  // Wider than it was, it is as sharp as the server draws it.
  await expect.poll(() => near.evaluate((img) => img.naturalWidth)).toBeGreaterThan(1000);
  expect(await view.locator('.closeup-scroll').evaluate((el) => el.scrollHeight > 3 * el.clientHeight)).toBe(true);
});

test('the first picture does not wait for the shapes of the pages, and later ones are asked for at the width shown', async ({ page, standin }) => {
  const id = await add(page, standin, 'receipts.pdf', receipt(6));
  const asked = [];
  page.on('request', (r) => {
    const at = r.url().match(/\/pages\/(\d+)\?w=(\d+)$/);
    if (at) asked.push({ n: Number(at[1]), w: Number(at[2]) });
  });
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/sizes`, async (route) => { await gate; await route.continue(); });
  await page.goto(`/#/doc/${id}`);
  const first = page.getByRole('img', { name: 'Page 1 of 6' });
  await expect.poll(() => first.evaluate((img) => img.naturalWidth).catch(() => 0)).toBeGreaterThan(0);
  release();
  // The last page takes its own shape only once the shapes are in.
  const last = page.getByRole('group', { name: 'Page 6 of 6' });
  await expect.poll(() => last.evaluate((el) => el.offsetHeight / el.offsetWidth)).toBeGreaterThan(6);
  expect(await first.evaluate((img) => img.naturalWidth >= Math.round(img.clientWidth * devicePixelRatio))).toBe(true);
  expect(asked.some((one) => one.n === 6)).toBe(false);
  await page.keyboard.press('End');
  await expect.poll(() => asked.filter((one) => one.n === 6).length).toBeGreaterThan(0);
  const up = await last.evaluate((el) => [480, 800, 1200, 1600, 2400].find((w) => w >= Math.round(el.clientWidth * devicePixelRatio)));
  // Each width once: with a route set, Playwright turns the browser's cache off, and Chromium asks again for a picture it has.
  const widths = (n) => [...new Set(asked.filter((one) => one.n === n).map((one) => one.w))];
  expect(widths(6)).toEqual([up]);
  expect(widths(1)).toHaveLength(1);
});
