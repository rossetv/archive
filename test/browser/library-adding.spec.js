const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { ready } = require('./support/helpers');
const { newPDF } = require('./support/documents');
const { account } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

const message = (page) => page.locator('.toast:not(.leaving):not(.tray)');
const tray = (page) => page.locator('.tray:not(.leaving)').and(page.getByRole('region', { name: 'Files being added' }));
const add = (page, ...files) => page.evaluate(async (list) => (await window.appModule('upload.js')).uploadFiles(list.map(({ name, bytes }) => new File([new Uint8Array(bytes)], name, { type: 'application/pdf' }))),
  files.map((f) => ({ name: f.name, bytes: [...f.buffer] })));
const at = async (page, hash) => {
  await page.goto(`/${hash}`);
  // A phone hides the account button while something is open, so what is open is told by its papers.
  await expect(hash === OPEN ? page.locator('.l-open .l-card').first() : account(page)).toBeVisible();
};
const hashOf = (page) => page.evaluate(() => location.hash);
const OPEN = '#/library?sort=newest';

// The sending answered here, one answer for each file.
const answer = (page, result) => page.route('**/api/documents', (route) => (route.request().method() === 'POST'
  ? route.fulfill({ json: { results: [result] } }) : route.fallback()));

// In the page, as soon as it is there: a message goes after a few seconds, and a slow machine's click can take longer.
// Looked for by the clock, as WebKit on CI can draw no frame for as long as the message stays.
const pressShow = (page, on) => page.waitForFunction((box) => {
  const show = [...document.querySelectorAll(`${box}:not([inert]) button`)].find((b) => b.textContent === 'Show');
  show?.click();
  return Boolean(show);
}, on, { polling: 100, timeout: 30_000 });

test.describe('with something open', () => {
  test.use({ ownStandin: true });

  test('a message says how far a paper is, then where it was filed, and what is open stays', async ({ page, standin }) => {
    await standin.control('/ai', { mode: 'slow', delayMs: 2500 });
    const file = newPDF(standin);
    await at(page, OPEN);
    const first = page.locator('.l-open .l-card').first();
    await expect(first).toBeVisible();
    const held = await first.getAttribute('data-id');
    await add(page, file);
    await expect(message(page).filter({ hasText: `${file.name} is being read` })).toBeVisible();
    await expect(tray(page)).toHaveCount(0);
    await expect(message(page).filter({ hasText: ' is filed in ' })).toBeVisible({ timeout: 30_000 });
    await expect(message(page).filter({ hasText: 'being read' })).toHaveCount(0);
    await expect(first).toHaveAttribute('data-id', held);
    expect(await hashOf(page)).toBe(OPEN);
    await message(page).getByRole('button', { name: 'Look' }).click();
    await expect.poll(() => hashOf(page)).toContain('paper=');
  });
});

for (const where of ['the desk', 'a folder', 'a large paper']) {
  test(`Show over ${where} brings out the latest first, and one Back returns to the desk`, async ({ page, standin }) => {
    await at(page, '#/library');
    // Papers added before the Library is up are told of by the tray, not by the message.
    await expect(page.locator('.l-desk [data-key="all"]')).toBeVisible();
    if (where === 'a folder') {
      await page.locator('.l-desk [data-key^="folder-"]').first().click();
      await expect.poll(() => hashOf(page)).toContain('collection=');
    }
    if (where === 'a large paper') {
      await page.locator('.l-desk [data-key="all"]').click();
      await page.locator('.l-open .l-card').first().click();
      await expect.poll(() => hashOf(page)).toContain('paper=');
    }
    await add(page, newPDF(standin), newPDF(standin));
    await pressShow(page, '.toast:not(.tray)');
    await expect.poll(() => hashOf(page)).toBe('#/library?sort=added');
    await page.goBack();
    await expect.poll(() => hashOf(page)).toBe('#/library');
  });
}

test('Show on the message elsewhere goes to the latest by an address of its own', async ({ page, standin }) => {
  await at(page, '#/activity');
  await add(page, newPDF(standin), newPDF(standin));
  await pressShow(page, '.tray');
  await expect.poll(() => hashOf(page)).toBe('#/library?sort=added');
});

test('the files are told by the tray again once the Library is left', async ({ page, standin }) => {
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? undefined : route.fallback()));
  await at(page, OPEN);
  await add(page, newPDF(standin));
  await expect(message(page).filter({ hasText: 'on its way' })).toBeVisible();
  await expect(tray(page)).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(tray(page)).toContainText('Uploading');
  await expect(message(page).filter({ hasText: 'on its way' })).toHaveCount(0);
});

test('a paper filed where its sender cannot see it names no folder', async ({ page, expectError }) => {
  expectError(404, '/api/documents/99999');
  // The server answers for it as for one that is not there, which is what filing it out of sight looks like.
  await page.route(/\/api\/documents(\/99999)?(\?.*)?$/, async (route) => {
    if (route.request().method() === 'POST') return route.fulfill({ json: { results: [{ document_id: 99999 }] } });
    const url = new URL(route.request().url());
    if (url.pathname.endsWith('/99999')) return route.fulfill({ status: 404, json: { error: 'not found' } });
    return route.fallback();
  });
  await at(page, OPEN);
  await add(page, { name: 'private.pdf', buffer: Buffer.from('%PDF private') });
  await expect(message(page).filter({ hasText: 'private.pdf added' })).toBeVisible({ timeout: 20_000 });
  await expect(message(page).filter({ hasText: 'filed in' })).toHaveCount(0);
});

test('a cancelled upload is said to be, and Try again sends it', async ({ page, standin }) => {
  let posts = 0;
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' && !posts++ ? undefined : route.fallback()));
  const file = newPDF(standin);
  await at(page, OPEN);
  await add(page, file);
  await message(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(message(page).filter({ hasText: `${file.name}: Not sent: you cancelled it` })).toBeVisible();
  await message(page).getByRole('button', { name: 'Try again' }).click();
  await expect(message(page).filter({ hasText: ' is filed' })).toBeVisible({ timeout: 30_000 });
});

test('a refused file is said with its reason, and offered no retry', async ({ page }) => {
  await answer(page, { error: 'not a file Archive can read' });
  await at(page, OPEN);
  await add(page, { name: 'notes.pdf', buffer: Buffer.from('x') });
  await expect(message(page).filter({ hasText: 'notes.pdf: Not a file Archive can read' })).toBeVisible();
  await expect(message(page).getByRole('button', { name: 'Try again' })).toHaveCount(0);
  await message(page).getByRole('button', { name: 'Dismiss' }).click();
  await expect(message(page)).toHaveCount(0);
});

test('files that failed are still told of after a folder and Back, and Retry sends them', async ({ page, standin, expectError }) => {
  expectError(400, '/api/documents');
  expectError(400, '/api/documents');
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ status: 400, json: { error: 'that file is damaged' } }) : route.fallback()));
  const files = [newPDF(standin), newPDF(standin)];
  await at(page, '#/library');
  await add(page, ...files);
  const told = message(page).filter({ hasText: '2 not added' });
  await told.getByRole('button', { name: 'Show' }).click();
  await expect(tray(page)).toBeVisible();
  await page.locator('.l-desk [data-key^="folder-"]').first().click();
  await expect.poll(() => hashOf(page)).toContain('collection=');
  await expect(told).toHaveCount(1);
  await page.goBack();
  await expect.poll(() => hashOf(page)).toBe('#/library');
  await expect(told).toHaveCount(1);
  await told.getByRole('button', { name: 'Show' }).click();
  for (const { name } of files) await expect(tray(page).getByRole('listitem').filter({ hasText: name })).toContainText('That file is damaged');
  await page.unroute('**/api/documents');
  const sent = [];
  await page.route('**/api/documents', (route) => {
    if (route.request().method() === 'POST') sent.push(route.request().postDataBuffer()?.toString().match(/filename="([^"]+)"/)?.[1]);
    return route.fallback();
  });
  await tray(page).getByRole('button', { name: 'Retry 2 files' }).click();
  await expect.poll(() => [...sent].sort()).toEqual(files.map((f) => f.name).sort());
  await expect(told).toHaveCount(0);
});

test('a file picked before the desk has loaded is told of in one place once it has', async ({ page }) => {
  let release;
  const loaded = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/desk*', async (route) => { await loaded; await route.fallback(); });
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? undefined : route.fallback()));
  await at(page, '#/library');
  await add(page, { name: 'early.pdf', buffer: Buffer.from('%PDF early') });
  await expect(tray(page)).toContainText('Uploading');
  release();
  await expect(page.locator('.l-add-slot')).toContainText('early.pdf');
  await expect(tray(page)).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Cancel' })).toHaveCount(1);
});

test('a file over the limit, added on the desk, is named with its size and the limit', async ({ page }) => {
  await at(page, '#/library');
  await page.evaluate(async () => {
    const { uploadFiles } = await window.appModule('upload.js');
    const big = new File(['%PDF'], 'big.pdf', { type: 'application/pdf' });
    // The size alone is read before sending; a real file this large would only slow the test.
    Object.defineProperty(big, 'size', { value: 120 * 1024 * 1024 });
    uploadFiles([big]);
  });
  await expect(message(page)).toContainText('big.pdf: Too large: 120.0 MB. The limit is 100 MB a file.');
});

test('a second failure takes the place of the first one’s message', async ({ page, expectError }) => {
  expectError(0, '/api/documents');
  expectError(0, '/api/documents');
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? route.abort() : route.fallback()));
  await at(page, OPEN);
  await add(page, { name: 'first.pdf', buffer: Buffer.from('x') });
  await expect(message(page).filter({ hasText: 'first.pdf' })).toBeVisible();
  await add(page, { name: 'second.pdf', buffer: Buffer.from('y') });
  await expect(message(page).filter({ hasText: '2 ' })).toBeVisible();
  await expect(message(page)).toHaveCount(1);
});

test('Look still opens the paper once the Library is left', async ({ page }) => {
  await answer(page, { document_id: 1, duplicate: true });
  await at(page, OPEN);
  await add(page, { name: 'again.pdf', buffer: Buffer.from('x') });
  await expect(message(page).filter({ hasText: 'already in the archive' })).toBeVisible();
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(page.locator('.l-frame')).toHaveCount(0);
  await message(page).getByRole('button', { name: 'Look' }).click();
  await expect.poll(() => hashOf(page)).toBe('#/library?paper=1');
  await expect(page.getByRole('dialog')).toBeVisible();
});

test('a paper already there is offered to be looked at', async ({ page }) => {
  await answer(page, { document_id: 1, duplicate: true });
  await at(page, OPEN);
  await add(page, { name: 'again.pdf', buffer: Buffer.from('x') });
  await expect(message(page).filter({ hasText: 'again.pdf is already in the archive' })).toBeVisible();
  await message(page).getByRole('button', { name: 'Look' }).click();
  await expect.poll(() => hashOf(page)).toBe(`${OPEN}&paper=1`);
});

test('several papers already there are listed by Show, each to be opened, and closing the tray ends it', async ({ page }) => {
  let id = 0;
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ json: { results: [{ document_id: ++id, duplicate: true }] } }) : route.fallback()));
  await at(page, '#/library');
  await add(page, { name: 'again.pdf', buffer: Buffer.from('x') }, { name: 'twice.pdf', buffer: Buffer.from('y') });
  await message(page).filter({ hasText: '2 already here' }).getByRole('button', { name: 'Show' }).click();
  for (const name of ['again.pdf', 'twice.pdf']) await expect(tray(page).getByRole('link', { name: `Open ${name}` })).toBeVisible();
  await tray(page).getByRole('button', { name: 'Dismiss' }).click();
  await expect(tray(page)).toHaveCount(0);
  await page.locator('.l-desk [data-key^="folder-"]').first().click();
  await expect.poll(() => hashOf(page)).toContain('collection=');
  await expect(message(page)).toHaveCount(0);
});

// The papers the files become: those of dropped give way to paper 1, which was kept, and the rest are filed, all found
// at one look.
async function readTogether(page, dropped) {
  const ids = new Map();
  await page.route(/\/api\/documents(\?sort=added&limit=100)?$/, (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { documents: [...ids].filter(([name]) => !dropped.includes(name)).map(([name, id]) => ({ id, title: name, file: name, status: 'ready' })) } });
    const name = route.request().postDataBuffer().toString().match(/filename="([^"]+)"/)[1];
    ids.set(name, 9001 + ids.size);
    return route.fulfill({ json: { results: [{ name, document_id: ids.get(name) }] } });
  });
  await page.route(/\/api\/documents\/90\d\d$/, (route) => route.fulfill({
    json: { id: Number(route.request().url().split('/').pop()), status: 'ready', in_trash: true, kept: 1, trash: { moved_by: 'Archive', by_archive: true } },
  }));
}
const made = (...names) => names.map((name) => ({ name, buffer: Buffer.from(name) }));

for (const [others, sum] of [[[], null], [['new.pdf'], '1 filed, 1 not kept']]) {
  test(`a scan Archive did not keep is told of until seen to, ${sum ? 'also beside a paper that is filed' : 'by itself'}`, async ({ page }) => {
    await page.clock.install();
    await readTogether(page, ['poor.pdf']);
    await at(page, OPEN);
    await add(page, ...made('poor.pdf', ...others));
    if (sum) await expect(message(page).filter({ hasText: sum })).toBeVisible();
    const told = message(page).filter({ hasText: 'poor.pdf wasn’t kept, you already have this paper' });
    await expect(told).toBeVisible();
    await page.clock.runFor(20_000);
    await expect(message(page)).toHaveCount(1);
    await told.getByRole('button', { name: 'Look' }).click();
    await expect.poll(() => hashOf(page)).toBe(`${OPEN}&paper=1`);
    await expect(message(page)).toHaveCount(0);
    await page.evaluate(() => { location.hash = '#/activity'; });
    await expect(page.locator('.l-frame')).toHaveCount(0);
    await expect(tray(page)).toHaveCount(0);
  });
}

test('several scans Archive did not keep are listed by Show, each with the way to the one it kept', async ({ page }) => {
  await readTogether(page, ['poor.pdf', 'worse.pdf']);
  await at(page, OPEN);
  await add(page, ...made('poor.pdf', 'worse.pdf'));
  await message(page).filter({ hasText: '2 not kept' }).getByRole('button', { name: 'Show' }).click();
  for (const name of ['poor.pdf', 'worse.pdf']) {
    const row = tray(page).getByRole('listitem').filter({ hasText: name });
    await expect(row).toContainText('Not kept, you already have this paper');
    await expect(row.getByRole('link', { name: 'Open the scan you have' })).toHaveAttribute('href', '#/doc/1');
  }
});

test('after a reload half-way, what was not sent is said and can be added again', async ({ page }) => {
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? undefined : route.fallback()));
  await at(page, OPEN);
  await add(page, { name: 'held.pdf', buffer: Buffer.from('%PDF held') });
  await expect(message(page).filter({ hasText: 'on its way' })).toBeVisible();
  page.on('dialog', (d) => d.accept());
  await page.reload();
  await expect(message(page).filter({ hasText: 'held.pdf: Not sent: the page was reloaded' })).toBeVisible();
  const chooser = page.waitForEvent('filechooser');
  await message(page).getByRole('button', { name: 'Add again' }).click();
  await chooser;
});

// The boxes of everything that is not the place a paper arrives in.
const others = (page) => page.evaluate(() => [...document.querySelectorAll('.l-desk .l-card, .l-desk .art-bigfold, .l-desk .art-face, .l-desk .art-leaf, .l-desk .l-note')]
  .filter((el) => !el.closest('.l-add-slot'))
  .map((el) => { const r = el.getBoundingClientRect(); return `${el.className} ${Math.round(r.x)},${Math.round(r.y)},${Math.round(r.width)},${Math.round(r.height)}`; }));

test.describe('on the desk', () => {
  test.use({ ownStandin: true });

  test('a paper comes to the first place, goes to its folder, and no other box moves', async ({ page, standin }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await standin.control('/ai', { mode: 'slow', delayMs: 2500 });
    const file = newPDF(standin);
    await at(page, '#/library');
    await expect(page.locator('.l-desk .art-bigfold').first()).toBeVisible();
    // The tray's first place: a paper with a question stands as a card of its own, before the tray.
    await expect(page.locator('.l-desk-paper').first()).toBeVisible();
    // The question comes a moment after the papers, which then make room for it.
    await expect(page.locator('.l-desk-asked')).toBeVisible();
    const first = await page.locator('.l-desk-paper').first().boundingBox();
    const all = await others(page);
    // The arriving paper lies over the first place, so that place's own paper is the one box to go.
    const before = all.toSpliced(all.findIndex((box) => box.startsWith('l-card l-desk-paper')), 1);
    await add(page, file);
    const place = page.locator('.l-add-slot');
    await expect(place).toContainText('Being read');
    const { x, y } = await place.boundingBox();
    expect([Math.round(x), Math.round(y)]).toEqual([Math.round(first.x), Math.round(first.y)]);
    expect(await others(page)).toEqual(before);
    expect(await page.evaluate(() => scrollY)).toBe(0);
    await expect(place).toContainText(/In |Filed/, { timeout: 30_000 });
    await expect(message(page).filter({ hasText: ' is filed' })).toBeVisible();
    expect(await others(page)).toEqual(before);
    await expect(tray(page)).toHaveCount(0);
  });

  test('a locked paper added here is followed again once its password opens it', async ({ page, standin }) => {
    // Read slowly enough that it is still being read when the page first asks after the unlocking.
    await standin.control('/ai', { mode: 'slow', delayMs: 2500 });
    const buffer = fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf'));
    await at(page, '#/library');
    await expect(page.locator('.l-desk [data-key="all"]')).toBeVisible();
    await add(page, { name: 'statement.pdf', buffer });
    await expect(message(page).filter({ hasText: 'statement.pdf needs a look' })).toBeVisible({ timeout: 30_000 });
    const field = page.locator('.l-note').getByLabel('Password of this file');
    // The note asks one thing at a time, and another paper's question stands before the password.
    await page.locator('.l-note').getByRole('button', { name: 'Not now' }).click();
    // A press on a question only just shown is ignored.
    await ready(page);
    await field.fill('heron');
    await field.press('Enter');
    const reading = page.locator('.l-add-cap', { hasText: 'being read' });
    await expect(reading).toBeVisible();
    await expect(reading).toHaveCount(0, { timeout: 30_000 });
  });

  test('a paper that comes by email after an upload takes the first place from it', async ({ page, standin }) => {
    const late = (list) => [{ ...list[0], id: 9001, title: 'Sent by email', added_at: '2099-01-01T00:00:00Z' }, ...list.slice(0, 4)];
    await at(page, '#/library');
    await expect(page.locator('.l-desk-paper').first()).toBeVisible();
    await add(page, newPDF(standin));
    const place = page.locator('.l-add-slot');
    await expect(place).toContainText(/In |Filed/, { timeout: 30_000 });
    // Only once the file is sent: a browser whose requests are held here may send it without what it holds.
    await page.context().route(/\/api\/documents\/9001\/(thumb|pages\/)/, (route) => route.fulfill({ status: 204 }));
    for (const path of ['**/api/desk*', '**/api/arrivals']) {
      await page.route(path, async (route) => {
        const response = await route.fetch();
        const json = await response.json();
        await route.fulfill({ response, json: { ...json, newest: late(json.newest) } });
      });
    }
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await expect(page.locator('.l-desk-paper').first()).toContainText('Sent by email');
    await expect(place).toHaveCount(0);
  });

  test('several at once are counted, and a press on the place opens the tray with them', async ({ page, standin }) => {
    await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? undefined : route.fallback()));
    await at(page, '#/library');
    await add(page, newPDF(standin), newPDF(standin), newPDF(standin), newPDF(standin));
    const place = page.locator('.l-add-slot');
    await expect(place).toContainText('4 on their way');
    await place.locator('.l-add-press').click();
    await expect(tray(page).getByRole('listitem')).toHaveCount(4);
    await place.getByRole('button', { name: 'Cancel' }).click();
    await expect(place).toHaveCount(0);
  });
});

test('an open list says a paper is being read once its turn comes, without being read again', async ({ page }) => {
  const doc = {
    id: 901, file: 'turn.pdf', status: 'processing', step: 1, queued: true, pages: 1, added_at: '2026-01-05T12:00:00Z',
    collection: { id: 1, name: 'Household' }, people: [], tags: [], via: { how: 'upload', by: 'Alex' },
  };
  let lists = 0;
  let asked = 0;
  let queued = true;
  await page.route((url) => /^\/api\/documents(\/901)?$/.test(url.pathname), (route) => {
    const request = route.request();
    if (request.method() === 'POST') return route.fulfill({ json: { results: [{ document_id: doc.id }] } });
    if (request.url().endsWith('/901')) { asked++; return route.fulfill({ json: { ...doc, queued } }); }
    lists++;
    return route.fulfill({ json: { documents: [doc], total: 1, sort: 'newest', next_cursor: '' } });
  });
  await page.route('**/api/documents/901/thumb*', (route) => route.fulfill({ status: 204 }));
  await at(page, OPEN);
  const words = page.locator('.l-open .l-card[data-id="901"] .l-card-step');
  await expect(words).toHaveText('Waiting its turn');
  await add(page, { name: doc.file, buffer: Buffer.from('%PDF turn') });
  await expect.poll(() => asked).toBeGreaterThan(0);
  const before = lists;
  queued = false;
  await expect(words).toHaveText('Reading text', { timeout: 15_000 });
  expect(lists).toBe(before);
});
