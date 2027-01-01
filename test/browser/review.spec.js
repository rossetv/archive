const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { noSidewaysScroll, openQuestion, ready, SOON } = require('./support/helpers');
const { bar, rows, leaving: question, leave, small } = require('./support/pile');
const { account, answerFirstPages, signIn, ask, dropSession } = require('./support/session');

// Every test settles documents, so each has an Archive of its own.
test.use({ ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
// The answer that keeps the value the document has.
const keep = (page) => bar(page).locator('[data-main]');
const toast = (page) => page.locator('.toasts');

// Documents the AI refused, newest first, so that they are the first ones reviewed.
async function waiting(page, standin, count) {
  await standin.control('/ai', { mode: 'error400' });
  const ids = [];
  for (let i = 0; i < count; i++) {
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    expect((await filed(page, id)).status).toBe('needs');
    ids.unshift(id);
  }
  await standin.control('/ai', { mode: 'ok' });
  await rows(page);
  return ids;
}

// What the server says is in doubt on a document.
const doubts = (page, id, list, more) => page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
  json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: list, ...more },
}));
const doubt = (field, why, guess, ...others) => ({ field, why, guess: guess && { value: guess, page: 1, box: { x: 0.1, y: 0.1, w: 0.3, h: 0.03 } }, others: others.map((value) => ({ value })) });

// The one-page sample with its page turned or cut, added as an incremental update so that it stays a real PDF.
function samplePDF(standin, keys) {
  const sample = newPDF(standin);
  const text = sample.buffer.toString('latin1');
  const [, object] = text.match(/4 0 obj\n(<< \/Type \/Page .*) >>\nendobj/);
  const size = Number(text.match(/\/Size (\d+)/)[1]);
  const previous = text.match(/startxref\n(\d+)/)[1];
  const page = `\n4 0 obj\n${object} ${keys} >>\nendobj\n`;
  const xref = `xref\n4 1\n${String(sample.buffer.length + 1).padStart(10, '0')} 00000 n \ntrailer\n<< /Size ${size} /Root 1 0 R /Prev ${previous} >>\nstartxref\n${sample.buffer.length + page.length}\n%%EOF\n`;
  return { ...sample, buffer: Buffer.concat([sample.buffer, Buffer.from(page + xref, 'latin1')]) };
}

// Where a point of the sample's A4 page, in points from its bottom left, shows on it: fractions from the top left.
const PAGES = {
  ordinary: { keys: '', at: (x, y) => [x / 595, (842 - y) / 842] },
  rotated: { keys: '/Rotate 90', at: (x, y) => [y / 842, x / 595] },
  cropped: { keys: '/CropBox [28 100 567 820]', at: (x, y) => [(x - 28) / 539, (820 - y) / 720] },
};

// The sender stands first on the page, in 20pt type from 56pt across and 780pt up.
async function expectBoxOnSender(page, at) {
  const picture = page.locator('.rv-sheet:not(.leaving) .rv-page img');
  await expect.poll(() => picture.evaluate((img) => img.complete && img.naturalWidth > 0 && !img.parentNode.classList.contains('loading'))).toBe(true);
  // Both measured in one go, so that the page cannot move between the two.
  const box = await picture.evaluate((img) => {
    const frame = img.getBoundingClientRect();
    const mark = img.parentNode.querySelector('.rv-mark.cur').getBoundingClientRect();
    return { l: (mark.left - frame.left) / frame.width, t: (mark.top - frame.top) / frame.height, r: (mark.right - frame.left) / frame.width, b: (mark.bottom - frame.top) / frame.height };
  });
  for (const [x, y] of [[60, 785], [90, 785]]) {
    const [px, py] = at(x, y);
    expect(px > box.l && px < box.r && py > box.t && py < box.b, `the box ${JSON.stringify(box)} covers ${px}, ${py}`).toBe(true);
  }
  // Nothing before the first letter, over the line above it or far below it.
  for (const [x, y] of [[48, 785], [60, 803], [60, 764]]) {
    const [px, py] = at(x, y);
    expect(px > box.l && px < box.r && py > box.t && py < box.b, `the box ${JSON.stringify(box)} stops short of ${px}, ${py}`).toBe(false);
  }
}

for (const [name, { keys, at }] of Object.entries(PAGES)) {
  test(`the box stands on the words, page ${name}, also after the window changes size`, async ({ page, standin }) => {
    await standin.control('/ai', { mode: 'doubt' });
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: samplePDF(standin, keys) } });
    const [{ document_id: id }] = (await added.json()).results;
    expect((await filed(page, id)).status).toBe('needs');
    await page.goto(`/#/review/${id}`);
    await expect(bar(page)).toContainText('Someone else may have sent it');
    await expectBoxOnSender(page, at);
    await page.setViewportSize({ width: 820, height: 1180 });
    await expectBoxOnSender(page, at);
  });
}

// A press this soon after a question appears was meant for the one before it, and is ignored; a person reading takes longer.
const read_it = async (page) => {
  await expect(bar(page)).toBeVisible();
  await ready(page);
};

// Two presses that say they came 100 ms apart, however slowly this machine sends them.
async function atOnce(page, press) {
  await page.evaluate(() => {
    const own = Object.getOwnPropertyDescriptor(Event.prototype, 'timeStamp');
    let first;
    Object.defineProperty(Event.prototype, 'timeStamp', {
      configurable: true,
      get() {
        const at = own.get.call(this);
        if (!/^(pointer|mouse|touch|key|click)/.test(this.type)) return at;
        first ??= at;
        return Math.min(at, first + 100);
      },
    });
    window.ownTimes = () => Object.defineProperty(Event.prototype, 'timeStamp', own);
  });
  await press();
  await page.evaluate(() => window.ownTimes());
}

test.describe('a second press that comes at once', () => {
  test.use({ hasTouch: true });

  const presses = {
    'a double click': (look) => look.dblclick(),
    'a double tap': async (look, page) => {
      const at = await look.boundingBox();
      for (let i = 0; i < 2; i++) await page.touchscreen.tap(at.x + at.width / 2, at.y + at.height / 2);
    },
    'Enter twice': async (look, page) => {
      await page.keyboard.press('Enter');
      await page.keyboard.press('Enter');
    },
  };
  for (const [how, press] of Object.entries(presses)) {
    test(`${how} answers one doubt, never the one not yet read`, async ({ page, standin }) => {
      const [id] = await waiting(page, standin, 1);
      await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '2025-06-12' } });
      await doubts(page, id, [doubt('date', 'Two dates appear on it', '2025-06-12'), doubt('title', 'The top is cut off', null)]);
      await page.goto(`/#/review/${id}`);
      await expect(bar(page)).toContainText('Two dates appear on it');
      await read_it(page);
      await atOnce(page, () => press(keep(page), page));
      await expect(bar(page)).toContainText('The top is cut off');
      // Long enough for a second answer to have been saved.
      await page.waitForTimeout(500);
      await read_it(page);
      expect((await read(page, id)).status).toBe('needs');
      await press(keep(page), page);
      await expect.poll(async () => (await read(page, id)).status).toBe('ready');
    });
  }
});

// A twelve-page document from the samples, waiting on a doubt about its first page.
async function longDocument(page, standin, list) {
  const sample = fs.readFileSync(path.join(standin.info.samples, 'born-digital-12pages.pdf'));
  await standin.control('/ai', { mode: 'error400' });
  const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: { name: 'long.pdf', mimeType: 'application/pdf', buffer: sample } } });
  const [{ document_id: id }] = (await added.json()).results;
  expect((await filed(page, id)).status).toBe('needs');
  await doubts(page, id, list);
  return id;
}

const sheet = (page) => page.locator('.rv-sheet:not(.leaving)');
// How far down the screen a page starts.
const top = (page, n) => sheet(page).locator(`[data-page="${n}"]`).evaluate((el) => el.getBoundingClientRect().top);
const loaded = (page, n) => expect(sheet(page).locator(`[data-page="${n}"]`)).not.toHaveClass(/loading/);
// A picture half as wide as it is tall, so that a page is taller once it has loaded than the room kept for it.
const tallPage = { contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="100" height="200"><rect width="100" height="200" fill="#fff"/></svg>' };

test('pages loading do not move the page under someone who has scrolled', async ({ page, standin }) => {
  const id = await longDocument(page, standin, [doubt('title', 'The top is cut off', null)]);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/pages/*`, async (route) => { await held; await route.continue(); });
  // The held pages hold back the load event too.
  await page.goto(`/#/review/${id}`, { waitUntil: 'commit' });
  await expect(bar(page)).toBeVisible();
  // As a wheel does it; mobile WebKit has none to turn.
  await sheet(page).dispatchEvent('wheel');
  await sheet(page).evaluate((el) => { el.scrollTop = 900; });
  release();
  await loaded(page, 1);
  await loaded(page, 2);
  expect(Math.abs(await sheet(page).evaluate((el) => el.scrollTop) - 900)).toBeLessThan(2);
  await page.setViewportSize({ width: page.viewportSize().width, height: page.viewportSize().height - 60 });
  // The resize is handled before the next frame is drawn.
  await page.evaluate(() => new Promise(requestAnimationFrame));
  expect(Math.abs(await sheet(page).evaluate((el) => el.scrollTop) - 900)).toBeLessThan(2);
});

for (const [name, viewport, deviceScaleFactor, width] of [
  ['a laptop at density 2', { width: 1440, height: 900 }, 2, 1600],
  // Opened close on the doubt: 342 px of column, 1.75 times as wide.
  ['a phone at density 3', { width: 390, height: 844 }, 3, 2400],
]) {
  test.describe(name, () => {
    test.use({ viewport, deviceScaleFactor });

    test('asks once for each page, at the width it will be shown', async ({ page, standin }) => {
      const [id] = await waiting(page, standin, 1);
      await doubts(page, id, [doubt('title', 'The top is cut off', 'Boiler service')]);
      const asked = [];
      page.on('request', (r) => { if (r.url().includes(`/documents/${id}/pages/`)) asked.push(new URL(r.url()).search); });
      await page.goto(`/#/review/${id}`);
      const picture = page.locator('.rv-page img');
      // An A4 page stops a little short of 2400, at the most pixels the server draws.
      await expect.poll(() => picture.evaluate((img) => img.naturalWidth)).toBeGreaterThan(width * 0.98);
      await expect(page.locator('.rv-mark.shown')).toBeVisible();
      await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
      // The screen is drawn twice as it opens: the same address may be asked for again.
      expect([...new Set(asked)]).toEqual([`?w=${width}`]);
    });
  });
}

test('a doubt far down a long document draws the pages around it, and stays put as those above it load', async ({ page, standin }) => {
  const id = await longDocument(page, standin, [{ ...doubt('title', 'The top is cut off', null), page: 300 }]);
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), pages: 300 } });
  });
  const asked = new Set();
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/pages/*`, async (route) => {
    const n = Number(new URL(route.request().url()).pathname.split('/').pop());
    asked.add(n);
    if (n !== 300) await held;
    await route.fulfill(tallPage);
  });
  await page.goto(`/#/review/${id}`);
  await loaded(page, 300);
  const before = await top(page, 300);
  release();
  await loaded(page, 299);
  expect(Math.abs(await top(page, 300) - before)).toBeLessThan(2);
  expect(asked.size).toBeLessThan(12);
});

test('a pile is gone through with a yes, another value, a skip and an undo', async ({ page, standin }) => {
  const [first, second, third] = await waiting(page, standin, 3);
  await page.request.patch(`/api/documents/${first}`, { headers: headers(standin), data: { date: '2025-06-12' } });
  await doubts(page, first, [doubt('date', 'Two different dates appear on it', '2025-06-12', '2025-06-03')]);
  await doubts(page, second, [doubt('sender', 'Someone else signed it', null, 'Oakridge School')]);
  await doubts(page, third, [doubt('title', 'The top is cut off', null)]);

  await page.goto('/#/review');
  await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
  await expect(bar(page)).toContainText('12 June 2025');
  await expect(small(page)).toHaveCount(4);
  await noSidewaysScroll(page);

  await read_it(page);
  await keep(page).click();
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await expect(toast(page)).toContainText('Filed under 12 June 2025');
  expect((await read(page, first)).status).toBe('ready');

  await read_it(page);
  await button(bar(page), 'Oakridge School').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${third}$`));
  expect((await read(page, second)).sender.name).toBe('Oakridge School');
  await button(toast(page), 'Undo').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await expect(button(bar(page), 'Oakridge School')).toBeVisible();
  await expect(bar(page).locator('.rv-facts')).toContainText('FromNone');
  const undone = await read(page, second);
  expect([undone.status, undone.sender]).toEqual(['needs', undefined]);

  await button(bar(page), 'Skip').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${third}$`));
  await read_it(page);
  await button(bar(page), 'Something else…').click();
  await read_it(page);
  await bar(page).getByRole('textbox', { name: 'Title' }).fill('Summer fair helpers');
  await page.keyboard.press('Enter');
  await expect(toast(page)).toContainText('Filed as “Summer fair helpers”');
  expect(await read(page, third)).toMatchObject({ status: 'ready', title: 'Summer fair helpers' });
});

test('the card names the paper, and which of its questions this is', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { title: 'Water bill', date: '2025-06-12', sender: { name: 'Hill Water' } } });
  await doubts(page, id, [doubt('date', 'Two dates appear on it', '2025-06-12'), doubt('sender', 'Someone else signed it', 'Hill Water')]);
  await page.goto(`/#/review/${id}`);
  const name = bar(page).locator('.rv-name');
  await expect(name).toHaveText('Water bill · question 1 of 2');
  await read_it(page);
  await keep(page).click();
  await expect(bar(page)).toContainText('Someone else signed it');
  await expect(name).toHaveText('Water bill · question 2 of 2');
});

test('a paper that Archive gave a sender can be filed without one', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { sender: { name: 'Hill Water' } } });
  await doubts(page, id, [doubt('sender', 'Two offices issued it', 'Hill Water', 'Oakridge School')]);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  // It stands with the other answers, before the one that opens the box.
  await expect(bar(page).getByRole('button', { name: /^(No sender|Someone else…)$/ })).toHaveText(['No sender', 'Someone else…']);
  await button(bar(page), 'No sender').click();
  await expect(toast(page)).toContainText('Filed without a sender');
  const filed = await read(page, id);
  expect([filed.status, filed.sender]).toEqual(['ready', undefined]);
  await button(toast(page), 'Undo').click();
  await expect.poll(async () => { const doc = await read(page, id); return [doc.status, doc.sender?.name]; }).toEqual(['needs', 'Hill Water']);
});

test('a paper that Archive gave a kind can be filed without one', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { type: { name: 'Invoice' } } });
  await doubts(page, id, [doubt('type', 'It could be either', 'Invoice', 'Letter')]);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await button(bar(page), 'No type').click();
  await expect.poll(async () => { const doc = await read(page, id); return [doc.status, doc.type]; }).toEqual(['ready', undefined]);
});

test('a reason stored with advice to open the document is shown without it', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  const reason = 'OpenAI refused this document; open it to press Retry or fill in its details. OpenAI said: nope';
  await doubts(page, id, [], { cause: 'ai_refused', can_retry: true, reason });
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('OpenAI refused this document. OpenAI said: nope');
});

test('a paper stopped by a spend limit is not said to be out of credit', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  const reason = 'OpenAI has reached a spend limit you set; raise or remove it at OpenAI, then press Test in Settings, AI.';
  await doubts(page, id, [], { cause: 'no_credit', can_retry: true, reason });
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('The AI account has reached a spend limit');
});

test('the box for another sender does not offer again what the question offered',async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [doubt('sender', 'Someone else signed it', null, 'Oakridge School')]);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  const offered = await bar(page).locator('.rv-chips [data-value]').evaluateAll((all) => all.map((b) => b.dataset.value));
  expect(offered).toContain('Oakridge School');
  const { values } = await (await page.request.get('/api/values/sender?q=')).json();
  const usual = values.map((v) => v.name).find((n) => !offered.includes(n));
  await button(bar(page), 'Someone else…').click();
  await expect(bar(page).getByRole('textbox', { name: 'Sender' })).toHaveAttribute('placeholder', 'A name');
  await expect(button(bar(page), usual)).toBeVisible();
  await expect(button(bar(page), 'No sender')).toBeVisible();
  for (const name of offered) await expect(button(bar(page), name)).toHaveCount(0);
});

test('with nothing suggested, the types in use are each one press away', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [doubt('type', 'It could be either', null)]);
  const { values: [common] } = await (await page.request.get('/api/values/type?q=')).json();
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await button(bar(page), common.name).click();
  await expect.poll(async () => (await read(page, id)).type?.name).toBe(common.name);
});

test('choosing a type marks the present one', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  const patched = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { type: { name: 'Invoice' } } });
  expect(patched.ok()).toBe(true);
  await doubts(page, id, [doubt('type', 'It could be either', 'Invoice')]);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await button(bar(page), 'Something else…').click();
  await expect(button(bar(page), 'Invoice')).toHaveAttribute('aria-current', 'true');
  await expect(bar(page).locator('.chip[aria-current]')).toHaveCount(1);
});

test('the only paper left cannot be skipped, and its answer closes the pile', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await rows(page, (docs) => docs.filter((d) => d.id === id));
  await doubts(page, id, [doubt('title', 'Two titles fit it', null, 'Mine')]);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await expect(button(bar(page), 'Skip')).toBeDisabled();
  await button(bar(page), 'Mine').click();
  await expect(page).toHaveURL(/#\/activity$/);
  await expect(bar(page)).toBeHidden();
  await expect(toast(page)).toContainText('Filed as “Mine”');
});

test('the details name the collection', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  const { collection } = await read(page, id);
  await page.goto(`/#/review/${id}`);
  await expect(bar(page).locator('.dk-facts')).toContainText(`Collection${collection.name}`);
});

test('a failed save keeps what was typed and stays on the document', async ({ page, standin, expectError }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [doubt('title', 'The top is cut off', null)]);
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
    ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.continue()));
  expectError(500, `/api/documents/${id}`);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await button(bar(page), 'Something else…').click();
  const title = bar(page).getByRole('textbox', { name: 'Title' });
  await title.fill('Kept while it fails');
  await read_it(page);
  await button(bar(page), 'File it').click();
  await expect(bar(page)).toContainText('Not saved: The disk is full');
  await expect(title).toHaveValue('Kept while it fails');
  await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
});

test('leaving with something typed asks once, and staying keeps it', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [doubt('title', 'The top is cut off', null)]);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await button(bar(page), 'Something else…').click();
  const title = bar(page).getByRole('textbox', { name: 'Title' });
  await title.fill('Typed, not filed');
  await leave(page);
  await expect(question(page)).toContainText('“Typed, not filed” is not sent yet.');
  await button(question(page), 'Keep editing').click();
  await expect(question(page)).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
  await expect(title).toHaveValue('Typed, not filed');
  await leave(page);
  await button(question(page), 'Leave').click();
  await expect(page).toHaveURL(/#\/library$/);
});

test('a page that could not be read can be filed as it is, and taken back', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [{ field: 'read', why: 'The scan is too blurred to read', guess: null, others: [], page: 1 }], { cause: 'unread_pages', can_retry: true });
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('Page 1 can’t be read');
  await expect(button(bar(page), 'Try again')).toBeVisible();
  await read_it(page);
  await button(bar(page), 'File it as it is').click();
  await expect(toast(page)).toContainText('Filed as it is');
  expect((await read(page, id)).status).toBe('ready');
  await button(toast(page), 'Undo').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('needs');
});

test('a missing AI key is added without leaving, and a wrong one is kept to correct', async ({ page }) => {
  await rows(page, (docs) => docs.map((d) => ({ ...d, cause: 'no_key', can_retry: false })));
  const sent = [];
  let works = false;
  await page.route('**/api/settings/ai', (route) => {
    if (route.request().method() !== 'PUT') return route.continue();
    sent.push(route.request().postDataJSON());
    return route.fulfill({ json: {} });
  });
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: works ? { ok: true } : { ok: false, message: 'The key was refused' } }));
  await page.goto('/#/review');
  await expect(bar(page)).toContainText('1 paper can’t be read without one');
  await read_it(page);
  await button(bar(page), 'Add the key').click();
  const dialog = bar(page).getByRole('group', { name: /key$/ });
  const key = dialog.getByLabel('Key', { exact: true });
  await key.fill('not-a-real-key');
  await button(dialog, 'Save and test').click();
  await expect(dialog).toContainText('The key was refused');
  await expect(key).toHaveValue('not-a-real-key');
  works = true;
  await button(dialog, 'Save and test').click();
  await expect(toast(page)).toContainText('1 document on the way');
  await expect(page).toHaveURL(/#\/activity$/);
  expect(Object.keys(sent[0])[0]).toMatch(/_key$/);
});

test('an empty pile opens nothing', async ({ page }) => {
  await rows(page, () => []);
  await page.goto('/#/review');
  await expect(page).toHaveURL(/#\/activity$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
  await expect(bar(page)).toBeHidden();
});

test('a link and a reload land on the document, and Escape closes', async ({ page, standin }) => {
  const [, second] = await waiting(page, standin, 2);
  await page.goto(`/#/review/${second}`);
  await expect(bar(page)).toBeVisible();
  await page.reload();
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await expect(small(page)).toHaveCount(3);
  await page.keyboard.press('Escape');
  await expect(page).toHaveURL(/#\/activity$/);
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('is sent to Activity instead', async ({ page }) => {
    await page.goto('/#/review');
    await expect(page).toHaveURL(/#\/activity$/);
    await expect(page.getByRole('button', { name: /^Review/ })).toHaveCount(0);
  });
});

const ONE_FIELD = [doubt('title', 'The top is cut off', null)];

// Holds the requests that match until release(), then lets them through.
async function hold(page, url, method) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => {
    if (route.request().method() === method) await held;
    await route.fallback();
  });
  return release;
}

async function typeTitle(page, text) {
  await read_it(page);
  await button(bar(page), 'Something else…').click();
  const field = bar(page).getByRole('textbox', { name: 'Title' });
  await field.fill(text);
  return field;
}

// Answers the browser's questions with what answer() says, and keeps them.
function dialogs(page, answer) {
  const asked = [];
  page.on('dialog', (d) => {
    asked.push(d.message());
    return answer() ? d.accept() : d.dismiss();
  });
  return asked;
}

// A finger moved across the middle of the screen, as a phone reports it.
async function swipe(page, from, to) {
  const touch = await page.context().newCDPSession(page);
  const send = (type, x) => touch.send('Input.dispatchTouchEvent', { type, touchPoints: x === undefined ? [] : [{ x, y: 300 }] });
  await send('touchStart', from);
  for (let i = 1; i <= 4; i++) await send('touchMove', from + ((to - from) * i) / 4);
  await send('touchEnd');
}

// Several fingers at once, as a phone reports them; only Chromium can be told to make them.
async function fingers(page) {
  const touch = await page.context().newCDPSession(page);
  const send = (type, ...at) => touch.send('Input.dispatchTouchEvent', { type, touchPoints: at.map(([id, x, y = 400]) => ({ id, x, y })) });
  return {
    down: (...at) => send('touchStart', ...at),
    move: (...at) => send('touchMove', ...at),
    // The fingers named are the ones lifted; none named lifts them all.
    up: (...at) => send('touchEnd', ...at),
  };
}

test.describe('under two fingers', () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 390, height: 844 } });
  test.skip(({ browserName }) => browserName !== 'chromium', 'only Chromium can be sent two touches');
  const zoom = (page) => page.evaluate(() => visualViewport.scale);

  async function piled(page, standin) {
    await answerFirstPages(page);
    const [id, other] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${id}`);
    await loaded(page, 1);
    return { id, other };
  }

  test('a pinch zooms the page, and a finger then pans it', async ({ page, standin }) => {
    const { id } = await piled(page, standin);
    const barFoot = () => bar(page).evaluate((el) => getComputedStyle(el).bottom);
    const foot = await barFoot();
    const hand = await fingers(page);
    await hand.down([1, 155], [2, 235]);
    for (let x = 1; x <= 5; x++) await hand.move([1, 155 - 22 * x], [2, 235 + 22 * x]);
    await hand.up();
    await expect.poll(() => zoom(page)).toBeGreaterThan(1.5);
    // The zoomed screen is not taken for one a keyboard has shortened.
    await expect.poll(barFoot).toBe(foot);
    const left = () => page.evaluate(() => visualViewport.offsetLeft);
    const was = await left();
    await hand.down([1, 300]);
    for (let x = 1; x <= 5; x++) await hand.move([1, 300 - 50 * x]);
    await hand.up();
    await expect.poll(left).toBeGreaterThan(was);
    await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
  });

  test('a second finger on something over Review ends the swipe too', async ({ page, standin }) => {
    const { id } = await piled(page, standin);
    // Stands for a message, which lies outside the view.
    await page.evaluate(() => {
      const over = document.body.appendChild(document.createElement('div'));
      over.style.cssText = 'position: fixed; left: 0; top: 600px; width: 100%; height: 80px; z-index: 999';
    });
    const hand = await fingers(page);
    await hand.down([1, 300]);
    await hand.move([1, 240]);
    await hand.down([1, 240], [2, 100, 640]);
    await hand.move([1, 30], [2, 100, 640]);
    await hand.up();
    await expect(sheet(page)).toHaveAttribute('style', /^$/);
    await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
  });

  test('a second finger ends the swipe, also once the first has lifted', async ({ page, standin }) => {
    const { id, other } = await piled(page, standin);
    const hand = await fingers(page);
    await hand.down([1, 300]);
    await hand.move([1, 240]);
    await hand.down([1, 240], [2, 100, 600]);
    await hand.move([1, 60], [2, 100, 600]);
    await hand.up([1, 60]);
    await hand.move([2, 360, 600]);
    await hand.up();
    await expect(sheet(page)).toHaveAttribute('style', /^$/);
    await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
    // One finger again turns as before.
    await swipe(page, 300, 30);
    await expect(page).toHaveURL(new RegExp(`#/review/${other}$`));
  });
});

test('the bar rises above the keyboard, on a zoomed page too, and not for the zoom alone', async ({ page, standin }) => {
  await answerFirstPages(page);
  const [id] = await waiting(page, standin, 1);
  await page.goto(`/#/review/${id}`);
  await loaded(page, 1);
  // What a browser reports, by the scale of the zoom and the height a keyboard takes.
  const screen = (scale, keys, offsetTop = 0) => page.evaluate(([scale, keys, offsetTop]) => {
    const report = { scale, height: (innerHeight - keys) / scale, offsetTop };
    for (const [name, value] of Object.entries(report)) Object.defineProperty(visualViewport, name, { configurable: true, get: () => value });
    visualViewport.dispatchEvent(new Event('resize'));
    return getComputedStyle(document.querySelector('.rv-bar')).getPropertyValue('--rv-kb');
  }, [scale, keys, offsetTop]);
  expect(await screen(1, 300)).toBe('300px');
  expect(await screen(2.7, 0, 200)).toBe('0px');
  expect(await screen(2.7, 300, 200)).toBe('300px');
});

test.describe('with something typed and not sent', () => {
  test.use({ hasTouch: true });
  const scrolled = (page) => sheet(page).evaluate((el) => el.scrollTop);

  test('a swipe or an arrow turns this document’s pages and leaves the field as it was', async ({ page, standin, browserName }) => {
    const id = await longDocument(page, standin, ONE_FIELD);
    await page.goto(`/#/review/${id}`);
    await loaded(page, 1);
    const field = await typeTitle(page, 'Typed, not filed');
    await field.press('ArrowLeft');
    expect(await scrolled(page)).toBe(0);
    if (browserName === 'chromium') {
      const [near, far] = [page.viewportSize().width / 4, page.viewportSize().width / 2];
      await swipe(page, far, near);
      await expect.poll(() => scrolled(page)).toBeGreaterThan(0);
      await expect(field).toBeFocused();
      await swipe(page, near, far);
      await expect.poll(() => scrolled(page)).toBe(0);
    }
    await button(bar(page), 'Cancel').focus();
    await page.keyboard.press('ArrowRight');
    await expect.poll(() => scrolled(page)).toBeGreaterThan(0);
    await expect(field).toHaveValue('Typed, not filed');
    await expect(button(bar(page), 'Cancel')).toBeFocused();
    await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
  });
});

// A typed answer on the screen, and the session gone from under it.
async function typedAsSessionEnds(page, standin, expectError) {
  await answerFirstPages(page);
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/review/${id}`);
  await typeTitle(page, 'Typed, not filed');
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  return page.locator('dialog.reauth');
}

test('the sign-in question over a typed answer says what leaving would lose', async ({ page, standin, expectError }) => {
  const reauth = await typedAsSessionEnds(page, standin, expectError);
  await expect(reauth).toContainText('what you have not saved is lost');
});

test('someone else signing in over a typed answer is not asked to keep it', async ({ page, standin, expectError }) => {
  const asked = dialogs(page, () => false);
  const reauth = await typedAsSessionEnds(page, standin, expectError);
  await signIn(reauth, standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveCount(0);
  expect(asked).toEqual([]);
});

test('the field is read-only while its save runs', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  const release = await hold(page, `**/api/documents/${id}`, 'PATCH');
  await page.goto(`/#/review/${id}`);
  const field = await typeTitle(page, 'On its way');
  await read_it(page);
  await field.press('Enter');
  await expect(field).not.toBeEditable();
  await page.keyboard.press('Escape');
  await expect(field).toHaveValue('On its way');
  release();
  await expect(toast(page)).toContainText('Filed as “On its way”');
});

test('a typed first answer counts as typed when leaving', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [doubt('title', 'The top is cut off', null), doubt('sender', 'Someone else signed it', null, 'Oakridge School')]);
  await page.goto(`/#/review/${id}`);
  const field = await typeTitle(page, 'Typed first');
  await read_it(page);
  await field.press('Enter');
  await expect(bar(page)).toContainText('Someone else signed it');
  await leave(page);
  await expect(question(page)).toContainText('“Typed first” is not sent yet.');
  await button(question(page), 'Keep editing').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${id}$`));
});

test('Undo on the message loses nothing of what is typed on the next document', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await (await typeTitle(page, 'First filed')).press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await typeTitle(page, 'Typed, not filed');
  await button(toast(page), 'Undo').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
  await expect(question(page)).toHaveCount(0);
  expect((await read(page, first)).status).toBe('needs');
  await button(bar(page), 'Skip').click();
  await expect(bar(page).getByRole('textbox', { name: 'Title' })).toHaveValue('Typed, not filed');
});

test('keeping a value does not put back a value someone else has corrected', async ({ page, standin, expectError }) => {
  const [id] = await waiting(page, standin, 1);
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '2025-06-12' } });
  await doubts(page, id, [doubt('date', 'Two dates appear on it', '2025-06-12')]);
  expectError(409, `/api/documents/${id}`);
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('12 June 2025');
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '2025-06-03' } });
  await read_it(page);
  await keep(page).click();
  await expect(toast(page)).toContainText('changed meanwhile');
  await expect(bar(page)).toContainText('3 June 2025');
  expect(await read(page, id)).toMatchObject({ status: 'needs', date: '2025-06-03' });
});

test('of many papers the small ones show a few, and how many more there are', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  await rows(page, (docs) => docs.concat(Array.from({ length: 90 }, (_, i) => ({ ...docs[0], id: 100000 + i }))));
  await page.route('**/api/documents/100*/{thumb*,pages/*}', (route) => route.fulfill(tallPage));
  await page.goto(`/#/review/${id}`);
  await expect(small(page)).toHaveCount(6);
  await expect(page.getByText(/^\+8\d$/)).toBeVisible();
});

test('the bar of the question before does nothing while the next document loads', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  const release = await hold(page, `**/api/documents/${second}`, 'GET');
  await page.goto(`/#/review/${first}`);
  await expect(button(bar(page), 'Something else…')).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await button(bar(page), 'Something else…').click();
  await expect(bar(page).getByRole('textbox')).toHaveCount(0);
  release();
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
});

test('a document hidden meanwhile is passed over, without its name', async ({ page, standin, expectError }) => {
  const [first, second] = await waiting(page, standin, 2);
  await page.request.patch(`/api/documents/${first}`, { headers: headers(standin), data: { title: 'Private letter', date: '2025-06-12' } });
  await doubts(page, first, [doubt('date', 'Two dates appear on it', '2025-06-12')]);
  await doubts(page, second, ONE_FIELD);
  expectError(404, `/api/documents/${first}`);
  await page.goto(`/#/review/${first}`);
  await expect(bar(page)).toContainText('12 June 2025');
  await page.route(`**/api/documents/${first}`, (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await read_it(page);
  await keep(page).click();
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await expect(toast(page)).toContainText('no longer here');
  await expect(toast(page)).not.toContainText('Private letter', SOON);
});

test('one message shows at a time', async ({ page, standin }) => {
  const [first, second, third] = await waiting(page, standin, 3);
  for (const id of [first, second, third]) await doubts(page, id, ONE_FIELD);
  await rows(page, (docs) => docs.filter((d) => [first, second, third].includes(d.id)));
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await (await typeTitle(page, 'First filed')).press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await button(bar(page), 'Skip').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${third}$`));
  // Skipping the last one not yet seen comes round to the other again, which is said.
  await button(bar(page), 'Skip').click();
  await expect(toast(page)).toContainText('Back to what you skipped');
  // Counted at once: a second message would be gone by itself a few seconds later.
  expect(await toast(page).locator('.toast:not(.leaving):visible').count()).toBe(1);
});

test('using the bar’s Undo takes the message’s Undo away', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await (await typeTitle(page, 'First filed')).press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await read_it(page);
  await page.keyboard.press('ArrowLeft');
  await button(bar(page), 'Undo').click();
  await expect(bar(page)).toContainText('The top is cut off');
  expect(await button(toast(page).locator('.toast:not(.leaving)'), 'Undo').count()).toBe(0);
});

// Documents held for want of a key, with reading and filing on different providers. Returns what was saved.
async function keys(page, saved) {
  await rows(page, (docs) => docs.map((d) => ({ ...d, cause: 'no_key', can_retry: false })));
  const sent = [];
  await page.route('**/api/settings/ai', async (route) => {
    if (route.request().method() === 'PUT') {
      sent.push(route.request().postDataJSON());
      return route.fulfill({ json: {} });
    }
    const response = await route.fetch();
    return route.fulfill({ response, json: { ...await response.json(), ...saved, read: { provider: 'openai', model: 'm' }, classify: { provider: 'anthropic', model: 'm' } } });
  });
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: { ok: true } }));
  return sent;
}

async function saveKey(page, heading) {
  await read_it(page);
  await button(bar(page), 'Add the key').click();
  const dialog = bar(page).getByRole('group', { name: heading });
  await dialog.getByLabel('Key', { exact: true }).fill('not-a-real-key');
  await button(dialog, 'Save and test').click();
}

test('the key sheet asks for the reading key when only that one is missing', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  const sent = await keys(page, { openai_key: { set: false }, anthropic_key: { set: true } });
  await page.goto(`/#/review/${id}`);
  await saveKey(page, 'Add the OpenAI key');
  await expect(toast(page)).toContainText('on the way');
  expect(sent).toEqual([{ openai_key: 'not-a-real-key' }]);
});

test('a pile waiting for both keys is not said to be on its way after one', async ({ page, standin }) => {
  await waiting(page, standin, 2);
  await keys(page, { openai_key: { set: false }, anthropic_key: { set: false } });
  await page.goto('/#/review');
  await saveKey(page, 'Add the Anthropic key');
  await expect(toast(page)).toContainText('Reading still needs the OpenAI key');
  await expect(bar(page)).toContainText('3 papers can’t be read');
});

// Lets something happen between the screen reading a document and saving the answer to it.
async function beforeSave(page, id, what) {
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() === 'PATCH') await what();
    await route.fallback();
  });
}

test('an answer to a document settled meanwhile is said not to be needed, and offers no Undo', async ({ page, standin, expectError }) => {
  const [first, second] = await waiting(page, standin, 2);
  await page.request.patch(`/api/documents/${first}`, { headers: headers(standin), data: { date: '2025-06-12' } });
  await doubts(page, first, [doubt('date', 'Two dates appear on it', '2025-06-12')]);
  await doubts(page, second, ONE_FIELD);
  await beforeSave(page, first, () => page.request.post(`/api/documents/${first}/confirm`, { headers: headers(standin) }));
  expectError(409, `/api/documents/${first}`);
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await keep(page).click();
  await expect(bar(page)).toContainText('already sorted out');
  expect(await button(page, 'Undo').count()).toBe(0);
  await button(bar(page), 'Next').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  expect((await read(page, first)).status).toBe('ready');
});

test.describe('a finger during a save', () => {
  test.use({ hasTouch: true });

  test('a swipe while a save that fails is on its way leaves the page in place', async ({ page, standin, browserName, expectError }) => {
  test.skip(browserName !== 'chromium', 'only Chromium can be told to move a finger');
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  let fail;
  const held = new Promise((resolve) => { fail = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    await held;
    return route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  expectError(500, `/api/documents/${id}`);
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await (await typeTitle(page, 'Not yet')).press('Enter');
  const left = () => sheet(page).evaluate((el) => el.getBoundingClientRect().left);
  const before = await left();
  await swipe(page, 300, 30);
  fail();
  await expect(bar(page)).toContainText('Not saved');
  await expect.poll(left).toBe(before);
});
});

test('a typed value refused because the document changed stays in the field, beside the saved one', async ({ page, standin, expectError }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  expectError(409, `/api/documents/${id}`);
  await page.goto(`/#/review/${id}`);
  const field = await typeTitle(page, 'Mine');
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { title: 'Theirs' } });
  await read_it(page);
  await field.press('Enter');
  await expect(toast(page)).toContainText('changed meanwhile');
  await expect(bar(page)).toContainText('Saved now: Theirs');
  await expect(field).toHaveValue('Mine');
  await read_it(page);
  await field.press('Enter');
  await expect.poll(async () => (await read(page, id)).title).toBe('Mine');
});

test.describe('a phone on its side', () => {
  test.use({ viewport: { width: 844, height: 390 }, hasTouch: true });

  test('the question stands beside the page, not over it', async ({ page, standin }) => {
    const [id] = await waiting(page, standin, 1);
    await page.goto(`/#/review/${id}`);
    const sheet = page.locator('.rv-sheet:not(.leaving) .rv-page').first();
    await expect(button(bar(page), 'Try again')).toBeVisible();
    const beside = async () => {
      const [paper, asked] = [await sheet.boundingBox(), await bar(page).boundingBox()];
      return paper.width > 400 && paper.x + paper.width <= asked.x;
    };
    await expect.poll(beside).toBe(true);
    for (const name of ['Skip', 'Try again']) expect((await button(bar(page), name).boundingBox()).height).toBeGreaterThanOrEqual(44);
    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(async () => (await sheet.boundingBox()).y < (await bar(page).boundingBox()).y).toBe(true);
    await page.setViewportSize({ width: 844, height: 390 });
    await expect.poll(beside).toBe(true);
  });
});

const natural = (page, n) => sheet(page).locator(`[data-page="${n}"] img`).evaluate((img) => img.naturalWidth);

test.describe('the pictures of a page', () => {
  test.describe('on a laptop', () => {
    test.use({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 });

    test('get sharper on a denser screen', async ({ page, standin }) => {
      const [id] = await waiting(page, standin, 1);
      await page.goto(`/#/review/${id}`);
      await expect.poll(() => natural(page, 1)).toBe(800);
      // As when the window is dragged to a screen of another density, which only a resize tells of.
      await page.evaluate(() => {
        Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 2 });
        window.dispatchEvent(new Event('resize'));
      });
      await expect.poll(() => natural(page, 1)).toBe(1600);
    });
  });

  // A browser that draws scrollbars keeps room for one, so the column's width differs; at this density both ask alike.
  test.describe('on a phone', () => {
    test.use({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 3, hasTouch: true });

    test('get sharper as each comes into view of someone zoomed in', async ({ page, standin }) => {
      const id = await longDocument(page, standin, [doubt('title', 'The top is cut off', null)]);
      const sharp = [];
      page.on('request', (r) => { if (r.url().endsWith('?w=2400')) sharp.push(new URL(r.url()).pathname.split('/').pop()); });
      // What was asked and answered for the third page, told if its picture never shows.
      const third = [];
      const since = Date.now();
      const note = (r, what) => {
        const url = new URL(r.url());
        if (url.pathname === `/api/documents/${id}/pages/3`) third.push(`${Date.now() - since} ms ${url.pathname}${url.search} ${what}`);
      };
      page.on('request', (r) => note(r, 'asked'));
      page.on('response', (r) => note(r, `answered ${r.status()}`));
      page.on('requestfinished', (r) => note(r, 'finished'));
      page.on('requestfailed', (r) => note(r, `failed: ${r.failure()?.errorText}`));
      await page.goto(`/#/review/${id}`);
      await expect.poll(() => natural(page, 1)).toBe(1200);
      const box = await sheet(page).locator('[data-page="1"]').boundingBox();
      await page.touchscreen.tap(box.x + box.width / 2, box.y + 100);
      // An A4 page stops a little short of 2400, at the most pixels the server draws.
      await expect.poll(() => natural(page, 1)).toBeGreaterThan(2300);
      // scrollIntoView aims at where a page is drawn, which is elsewhere until the zoom has ended.
      await sheet(page).locator('.rv-pages').evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
      await sheet(page).locator('[data-page="3"]').evaluate((el) => el.scrollIntoView());
      await expect.poll(() => natural(page, 3)).toBeGreaterThan(2300).catch(async (e) => {
        const stands = await sheet(page).locator('[data-page="3"]').evaluate((el) => `${el.getBoundingClientRect().top} px down the screen, asking for ${el.querySelector('img').getAttribute('src')}`);
        throw new Error(`${e.message}\n\nThe third page's picture:\n${third.join('\n') || 'never asked for'}\nIt stands ${stands}`, { cause: e });
      });
      expect(sharp).not.toContain('12');
    });
  });

  test.describe('on a dense phone', () => {
    test.use({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 3 });

    test('are read ahead for the next document at the width it opens at', async ({ page, standin }) => {
      const [first, next] = await waiting(page, standin, 2);
      const asked = [];
      page.on('request', (r) => { if (r.url().includes(`/documents/${next}/pages/`)) asked.push(new URL(r.url()).search); });
      await page.goto(`/#/review/${first}`);
      await expect.poll(() => asked.length).toBeGreaterThan(0);
      expect(asked).toEqual(['?w=1200']);
    });
  });
});

// Two documents waiting, the first on show and the second read ahead of it.
async function readAhead(page, standin, second = ONE_FIELD) {
  const ids = await waiting(page, standin, 2);
  await doubts(page, ids[0], ONE_FIELD);
  await doubts(page, ids[1], second);
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id)));
  const read_ = page.waitForResponse((r) => r.url().endsWith(`/api/documents/${ids[1]}`));
  await page.goto(`/#/review/${ids[0]}`);
  await (await read_).finished();
  return ids;
}

const NEXT = [doubt('title', 'The bottom is cut off', null)];

test('Skip shows the document read ahead without waiting for the server', async ({ page, standin }) => {
  const [, second] = await readAhead(page, standin, NEXT);
  const release = await hold(page, `**/api/documents/${second}`, 'GET');
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('The bottom is cut off');
  release();
});

test('Skip is marked busy while the next document has not been read', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  await doubts(page, first, ONE_FIELD);
  await doubts(page, second, NEXT);
  await rows(page, (docs) => docs.filter((d) => [first, second].includes(d.id)));
  const release = await hold(page, `**/api/documents/${second}`, 'GET');
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await button(bar(page), 'Skip').click();
  await expect(button(bar(page), 'Skip')).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(bar(page)).toContainText('The bottom is cut off');
});

test('a document changed since it was read ahead is drawn again', async ({ page, standin }) => {
  const [, second] = await readAhead(page, standin);
  await page.request.patch(`/api/documents/${second}`, { headers: headers(standin), data: { title: 'Theirs' } });
  await button(bar(page), 'Skip').click();
  await expect(bar(page).locator('.rv-name')).toContainText('Theirs');
  await expect(toast(page)).toContainText('changed meanwhile');
});

test('a document settled since it was read ahead says so', async ({ page, standin }) => {
  const [first, second] = await readAhead(page, standin, NEXT);
  await page.request.post(`/api/documents/${second}/confirm`, { headers: headers(standin) });
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('already sorted out');
  await button(bar(page), 'Next').click();
  await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
});

test('an answer to what was read ahead files nothing that has changed since', async ({ page, standin, expectError }) => {
  const [, second] = await readAhead(page, standin, [doubt('none', 'Is it right?', null)]);
  await page.request.patch(`/api/documents/${second}`, { headers: headers(standin), data: { date: '2024-01-02' } });
  const release = await hold(page, `**/api/documents/${second}`, 'GET');
  expectError(409, `/api/documents/${second}`);
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('Is it right?');
  await read_it(page);
  // The check is still on its way, and so is the read before the save; both come at once.
  await button(bar(page), 'Looks right').click();
  release();
  await expect(toast(page)).toContainText('changed meanwhile');
  expect((await read(page, second)).status).toBe('needs');
});

test('the picture the list had stands in for a page on its way', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  await page.goto('/#/library?sort=added');
  await expect(page.locator(`.l-open .l-card[data-id="${id}"] .has-image`)).toBeVisible();
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(`**/documents/${id}/pages/**`, async (route) => {
    await gate;
    await route.continue();
  });
  await page.evaluate((doc) => { location.hash = `#/review/${doc}`; }, id);
  const soft = sheet(page).locator('.rv-page .page-soft');
  await expect(soft).toHaveAttribute('src', new RegExp(`/documents/${id}/thumb`));
  await expect(soft).toBeVisible();
  release();
  await expect(soft).toHaveCount(0);
  await loaded(page, 1);
});

// A phone opens a page close on its doubt, which wants a wider picture than the one read ahead.
test.describe('the next page on a dense phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 3 });

  test('is on show at once after Skip, sharper to follow', async ({ page, standin }) => {
    const pages = [];
    page.on('requestfinished', (r) => { if (r.url().includes('/pages/1')) pages.push(r.url()); });
    const ids = await readAhead(page, standin, [doubt('title', 'The bottom is cut off', 'A guess')]);
    await expect.poll(() => pages.some((u) => u.includes(`/documents/${ids[1]}/`))).toBe(true);
    await page.route(`**/api/documents/${ids[1]}/pages/**`, () => {});
    await button(bar(page), 'Skip').click();
    await expect(bar(page)).toContainText('The bottom is cut off');
    await loaded(page, 1);
    await expect.poll(() => natural(page, 1)).toBeGreaterThan(0);
  });
});

const change = (page, standin, id, data) => page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data });

// Files the first of two documents by its title and goes back to it, its bar saying "Filed".
async function filedAndBack(page, standin) {
  const [first, second] = await waiting(page, standin, 2);
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await (await typeTitle(page, 'First filed')).press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await read_it(page);
  await page.keyboard.press('ArrowLeft');
  await expect(bar(page)).toContainText('Filed');
  return first;
}

test('Undo after leaving Review shows on the document page', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/doc/${id}`);
  const title = page.getByRole('textbox', { name: 'Title' });
  await expect(title).toBeVisible();
  const before = await title.inputValue();
  // Without a reload, as the panel's Review button goes.
  await page.evaluate(async (wanted) => {
    const [{ openReview }, { navigate }] = await Promise.all([window.appModule('review/pile.js'), window.appModule('router.js')]);
    openReview(navigate, wanted);
  }, id);
  await read_it(page);
  await (await typeTitle(page, 'Filed in Review')).press('Enter');
  await button(page, 'Close').click();
  await expect(title).toHaveValue('Filed in Review');
  await button(toast(page), 'Undo').click();
  await expect(title).toHaveValue(before);
});

test('the details of a document just filed show what was saved', async ({ page, standin }) => {
  await filedAndBack(page, standin);
  await expect(bar(page).locator('.dk-facts')).toContainText('TitleFirst filed');
});

test('a refused Undo says the document was changed elsewhere and shows it as it is', async ({ page, standin, expectError }) => {
  const first = await filedAndBack(page, standin);
  await change(page, standin, first, { title: 'Changed elsewhere' });
  expectError(0, `${new URL(page.url()).origin}/api/history/`);
  await button(bar(page), 'Undo').click();
  await expect(toast(page)).toContainText('this document was changed elsewhere. It now shows the latest.');
  await expect(bar(page)).toContainText('Changed elsewhere');
  await expect(button(bar(page), 'Undo')).toHaveCount(0);
  expect((await read(page, first)).title).toBe('Changed elsewhere');
});

test('an Undo that fails on the way can be pressed again', async ({ page, standin, expectError }) => {
  const first = await filedAndBack(page, standin);
  await page.route('**/api/history/*/undo', (route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }), { times: 1 });
  expectError(0, `${new URL(page.url()).origin}/api/history/`);
  await button(bar(page), 'Undo').click();
  await expect(toast(page)).toContainText('Not undone: The disk is full');
  await button(bar(page), 'Undo').click();
  await expect.poll(async () => (await read(page, first)).status).toBe('needs');
});

// The first undo asked for reaches the server, and its answer is lost.
async function loseAnUndo(page, expectError) {
  await page.route('**/api/history/*/undo', async (route) => {
    await route.fetch();
    await route.abort();
  }, { times: 1 });
  expectError(0, `${new URL(page.url()).origin}/api/history/`);
}

test('an Undo whose answer was lost is read again once the line is back, and pressed again for the rest', async ({ page, standin, expectError }) => {
  const first = await filedAndBack(page, standin);
  await loseAnUndo(page, expectError);
  // Nor can what became of it be read.
  await page.route(`**/api/documents/${first}`, (route) => route.abort(), { times: 1 });
  expectError(0, `${new URL(page.url()).origin}/api/documents/`);
  await button(bar(page), 'Undo').click();
  await expect(toast(page)).toContainText('may or may not have been undone');
  await expect(toast(page)).toContainText('changes undone');
  await button(toast(page), 'Undo').click();
  await expect.poll(async () => (await read(page, first)).title).not.toBe('First filed');
  await expect(toast(page)).not.toContainText('changed elsewhere', SOON);
  expect((await read(page, first)).status).toBe('needs');
});

for (const moment of ['popstate', 'hashchange']) {
  test(`Review is left for good although what was filed is answered right after (${moment})`, async ({ page, standin }) => {
    const [id] = await waiting(page, standin, 1);
    await doubts(page, id, ONE_FIELD);
    await page.goto(`/#/doc/${id}`);
    const title = page.getByRole('textbox', { name: 'Title' });
    await expect(title).toBeVisible();
    await page.evaluate(async (wanted) => {
      const [{ openReview }, { navigate }] = await Promise.all([window.appModule('review/pile.js'), window.appModule('router.js')]);
      openReview(navigate, wanted);
    }, id);
    await read_it(page);
    // The answer is let in at that very moment of going back.
    await page.evaluate((type) => {
      const fetched = window.fetch;
      window.fetch = async (...args) => {
        const answer = await fetched(...args);
        if ((args[1]?.method ?? args[0].method) !== 'PATCH') return answer;
        window.answered = true;
        await new Promise((resolve) => { addEventListener(type, resolve, { once: true, capture: true }); });
        return answer;
      };
    }, moment);
    await (await typeTitle(page, 'Filed in Review')).press('Enter');
    await expect.poll(() => page.evaluate(() => window.answered)).toBe(true);
    await button(page, 'Close').click();
    await expect(title).toHaveValue('Filed in Review');
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  });
}

test('an Undo whose answer was lost after Review was left still shows on the document page', async ({ page, standin, expectError }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/doc/${id}`);
  const title = page.getByRole('textbox', { name: 'Title' });
  await expect(title).toBeVisible();
  await page.evaluate(async (wanted) => {
    const [{ openReview }, { navigate }] = await Promise.all([window.appModule('review/pile.js'), window.appModule('router.js')]);
    openReview(navigate, wanted);
  }, id);
  await read_it(page);
  await (await typeTitle(page, 'Filed in Review')).press('Enter');
  await button(page, 'Close').click();
  await expect(title).toHaveValue('Filed in Review');
  await loseAnUndo(page, expectError);
  await button(toast(page), 'Undo').click();
  // What the server holds once the first entry has gone back.
  await openQuestion(page);
  await expect(page.locator('.callout')).toContainText('The AI couldn’t read this one.');
});

// Files the first document by its title and holds the Undo pressed on the message, from the next one on.
async function slowUndo(page, standin) {
  const [first, second] = await waiting(page, standin, 2);
  // These two alone, whatever else waits in the made-up Archive.
  await rows(page, (docs) => docs.filter((d) => d.id === first || d.id === second));
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await (await typeTitle(page, 'First filed')).press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  const release = await hold(page, '**/api/history/*/undo', 'POST');
  return { first, second, release };
}

test('Review is locked while an Undo from the message is on its way', async ({ page, standin }) => {
  const { first, second, release } = await slowUndo(page, standin);
  await read_it(page);
  await button(toast(page), 'Undo').click();
  await expect(bar(page)).toHaveAttribute('aria-busy', 'true');
  await page.keyboard.press('ArrowRight');
  await button(bar(page), 'Something else…').click({ force: true });
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await expect(bar(page).getByRole('textbox')).toHaveCount(0);
  release();
  await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
  await expect(bar(page)).not.toHaveAttribute('aria-busy', 'true');
});

test('an Undo pressed on the message and again in the bar is sent once', async ({ page, standin }) => {
  const { first, release } = await slowUndo(page, standin);
  const sent = [];
  page.on('request', (r) => { if (r.url().endsWith('/undo')) sent.push(r.url()); });
  await read_it(page);
  await page.keyboard.press('ArrowLeft');
  await read_it(page);
  await button(toast(page), 'Undo').click();
  await button(bar(page), 'Undo').click({ force: true });
  release();
  await expect(bar(page)).toContainText('The top is cut off');
  expect(sent.length).toBe(new Set(sent).size);
  await expect(toast(page)).not.toContainText('changed elsewhere', SOON);
  expect((await read(page, first)).status).toBe('needs');
});

test('an Undo that answers after the pile was closed puts its paper on top', async ({ page, standin }) => {
  const { first, release } = await slowUndo(page, standin);
  await read_it(page);
  await button(toast(page), 'Undo').click();
  await button(page, 'Close').click();
  await expect(page).toHaveURL(/#\/activity$/);
  release();
  await expect(page.getByText('2 left')).toBeVisible();
  await expect.poll(async () => (await read(page, first)).status).toBe('needs');
  await expect(page).toHaveURL(/#\/activity$/);
  // Near its top: the card, which now says what was answered before, lies over the middle of the paper.
  await page.getByRole('button', { name: /^See .* larger$/ }).click({ position: { x: 40, y: 40 } });
  await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
});

const TWO_FIELDS = [doubt('title', 'The top is cut off', null), doubt('sender', 'Two names appear on it', 'Oakridge School', 'Harbour Library')];

// Both ways the Undo can come to nothing.
for (const [name, undoFails] of [
  ['is lost on the way', async (page, expectError) => {
    await page.route('**/api/history/*/undo', (route) => route.abort(), { times: 1 });
    expectError(0, `${new URL(page.url()).origin}/api/history/`);
  }],
  ['is refused', async (page, expectError, standin, first) => {
    await change(page, standin, first, { title: 'Changed elsewhere' });
    await page.route('**/api/history/*/undo', (route) => route.fulfill({ status: 400, json: { error: 'Invalid request' } }));
    expectError(0, `${new URL(page.url()).origin}/api/history/`);
  }],
]) {
  test(`an Undo from the message that ${name} leaves each answer under the question it was given to`, async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    await doubts(page, first, ONE_FIELD);
    await doubts(page, second, TWO_FIELDS);
    await page.goto(`/#/review/${first}`);
    await read_it(page);
    await (await typeTitle(page, 'First filed')).press('Enter');
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    await read_it(page);
    await (await typeTitle(page, 'Typed title')).press('Enter');
    await expect(bar(page)).toContainText('Two names appear on it');
    await undoFails(page, expectError, standin, first);
    await button(toast(page), 'Undo').click();
    await expect(toast(page)).toContainText(/Not undone|changed elsewhere/);
    const saved = page.waitForRequest((r) => r.method() === 'PATCH' && r.url().endsWith(`/api/documents/${second}`));
    await read_it(page);
    await button(bar(page), 'Harbour Library').click();
    const { title, sender } = (await saved).postDataJSON();
    expect([title, sender]).toEqual(['Typed title', { name: 'Harbour Library' }]);
  });
}

test('Undo while the next document is still loading asks nothing about the answer just saved', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  const release = await hold(page, `**/api/documents/${second}`, 'GET');
  await page.goto(`/#/review/${first}`);
  await read_it(page);
  await (await typeTitle(page, 'First filed')).press('Enter');
  await button(toast(page), 'Undo').click();
  await expect(question(page)).toHaveCount(0);
  await expect.poll(async () => (await read(page, first)).status).toBe('needs');
  release();
});

test('an answer is known to have arrived though the name was stored with another apostrophe', async ({ page }) => {
  await page.goto('/#/library');
  expect(await page.evaluate(async () => {
    const { made } = await window.appModule('review/step.js');
    const doc = { status: 'ready', sender: { name: 'O’Brien' }, history: [] };
    return [made(doc, { sender: "o'brien" }, new Set()), made(doc, { sender: 'O Brien' }, new Set())];
  })).toEqual([true, false]);
});

for (const [how, settle] of Object.entries({
  filed: (page, standin, id) => page.request.post(`/api/documents/${id}/confirm`, { headers: headers(standin) }),
  trashed: (page, standin, id) => page.request.post(`/api/documents/${id}/trash`, { headers: headers(standin) }),
})) {
  test(`"Try again" on a document ${how} elsewhere sends nothing and says so`, async ({ page, standin }) => {
    const [first, second] = await waiting(page, standin, 2);
    for (const id of [first, second]) await doubts(page, id, [], { cause: 'failed', can_retry: true });
    let sent = 0;
    page.on('request', (r) => { if (r.url().endsWith('/rerun')) sent++; });
    await page.goto(`/#/review/${first}`);
    await expect(button(bar(page), 'Try again')).toBeVisible();
    expect((await settle(page, standin, first)).ok()).toBe(true);
    await read_it(page);
    await button(bar(page), 'Try again').click();
    await expect(bar(page)).toContainText('already sorted out');
    await button(bar(page), 'Next').click();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    expect(sent).toBe(0);
  });
}

const fileElsewhere = (page, standin, id) => page.request.post(`/api/documents/${id}/confirm`, { headers: headers(standin) });
// From here on the page's own looks at what waits get no answer, so that it is the person's own answer that finds out.
async function unheard(page) {
  // The card stands before its question has been read, and that read would find out too.
  await read_it(page);
  const looks = /\/api\/activity(\?|$)/;
  const cut = new Set();
  await page.route(looks, (route) => { cut.add(route.request()); });
  // A look already on its way is answered first, or it could still tell of what the test does next.
  const sent = (await page.requests()).filter((r) => looks.test(r.url()));
  await expect.poll(() => sent.filter((r) => !cut.has(r) && !r.existingResponse() && !r.failure()).length).toBe(0);
}
const typeAndEnter = async (page) => (await typeTitle(page, 'Mine')).press('Enter');
// The field is still open with what was typed.
const enterAgain = async (page) => { await read_it(page); await bar(page).getByRole('textbox').press('Enter'); };
for (const [how, { when = 'before', asked = ONE_FIELD, answer, again = answer }] of Object.entries({
  'a typed title': { answer: typeAndEnter, again: enterAgain },
  'a typed title, filed as it was being saved': { when: 'during', answer: typeAndEnter, again: enterAgain },
  'a chosen value': {
    asked: [doubt('title', 'Two titles fit it', null, 'Mine')],
    answer: async (page) => { await read_it(page); await button(bar(page), 'Mine').click(); },
  },
})) {
  test(`${how} for a document settled meanwhile is said not to have been sent, and the screen holds`, async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    for (const id of [first, second]) await doubts(page, id, asked);
    if (when === 'during') {
      expectError(409, `/api/documents/${first}`);
      await beforeSave(page, first, () => fileElsewhere(page, standin, first));
    }
    await page.goto(`/#/review/${first}`);
    if (when === 'before') {
      await unheard(page);
      await fileElsewhere(page, standin, first);
    }
    await answer(page);
    await expect(toast(page)).toContainText('was sorted out meanwhile. What you changed was not sent.');
    await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
    // What they do next lets go of it.
    await again(page);
    await expect(bar(page)).toContainText('already sorted out');
    await button(bar(page), 'Next').click();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    expect((await read(page, first)).title).not.toBe('Mine');
  });
}

test('someone who leaves before a settled document is found out is still told', async ({ page, standin }) => {
  const [first] = await waiting(page, standin, 2);
  await doubts(page, first, [doubt('title', 'Two titles fit it', null, 'Mine')]);
  await page.goto(`/#/review/${first}`);
  await unheard(page);
  await fileElsewhere(page, standin, first);
  const release = await hold(page, `**/api/documents/${first}`, 'GET');
  await read_it(page);
  await button(bar(page), 'Mine').click();
  await leave(page);
  await expect(page).toHaveURL(/#\/library$/);
  release();
  await expect(toast(page)).toContainText('What you changed was not sent.');
});

test.describe('leaving while the last answer is being saved', () => {
  // Types a title, sends it and leaves before the server has answered; end answers it.
  async function left(page, standin) {
    const [id] = await waiting(page, standin, 1);
    await doubts(page, id, ONE_FIELD);
    await page.goto(`/#/review/${id}`);
    let end;
    const ended = new Promise((resolve) => { end = resolve; });
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      await (await ended)(route);
    });
    await (await typeTitle(page, 'Mine')).press('Enter');
    await leave(page);
    await expect(question(page)).toContainText('still being saved', { timeout: 10_000 });
    return { id, end };
  }

  test('the question goes, and the desk with it, once the save ends well', async ({ page, standin }) => {
    const { id, end } = await left(page, standin);
    end((route) => route.continue());
    await expect(question(page)).toHaveCount(0);
    await expect(page).toHaveURL(/#\/library$/);
    expect((await read(page, id)).title).toBe('Mine');
  });

  test('the question says the answer is not saved once the save fails', async ({ page, standin, expectError }) => {
    const { id, end } = await left(page, standin);
    expectError(500, `/api/documents/${id}`);
    end((route) => route.fulfill({ status: 500, json: { error: 'something went wrong' } }));
    await expect(question(page)).toContainText('“Mine” is not sent yet.');
    await button(question(page), 'Keep editing').click();
    await expect(bar(page).getByRole('textbox')).toHaveValue('Mine');
  });

  test('the question says the answer may not have been saved once its reply is lost', async ({ page, standin, expectError }) => {
    const { end } = await left(page, standin);
    for (let i = 0; i < 5; i++) expectError(0, standin.url);
    await page.route('**/api/documents/*', (route) => (route.request().method() === 'GET' ? route.abort() : route.fallback()));
    end((route) => route.abort());
    await expect(question(page)).toContainText('may not have been saved');
  });
});

test('an answer typed for a document since moved out of sight is said not to have been sent, without naming it', async ({ page, standin, expectError }) => {
  const [first, second] = await waiting(page, standin, 2);
  for (const id of [first, second]) await doubts(page, id, ONE_FIELD);
  const { file } = await read(page, first);
  await page.goto(`/#/review/${first}`);
  const field = await typeTitle(page, 'Mine');
  expectError(404, `/api/documents/${first}`);
  await page.route(`**/api/documents/${first}`, (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await field.press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
  await expect(toast(page)).toContainText('That one is no longer here. What you changed was not sent.');
  await expect(toast(page)).not.toContainText(file, SOON);
});

for (const [how, { settle, said, refused = 0 }] of Object.entries({
  filed: { settle: 'confirm', said: 'was sorted out meanwhile. What you changed was not sent.' },
  trashed: { settle: 'trash', said: 'That one is no longer here. What you changed was not sent.', refused: 404 },
})) {
  test(`an answer kept for a later question of a document since ${how} is said not to have been sent`, async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    for (const id of [first, second]) await doubts(page, id, [doubt('title', 'Two titles fit it', null, 'Mine'), doubt('date', 'No date stands out', null)]);
    // Changed as it is saved: the date typed for the second question is kept for it.
    expectError(409, `/api/documents/${first}`);
    await beforeSave(page, first, () => page.request.patch(`/api/documents/${first}`, { headers: headers(standin), data: { title: 'Theirs' } }));
    await page.goto(`/#/review/${first}`);
    await read_it(page);
    await button(bar(page), 'Mine').click();
    await read_it(page);
    await button(bar(page), 'Add a date…').click();
    await bar(page).getByLabel('Date', { exact: true }).fill('2025-06-12');
    // Not Enter: on a phone the calendar opens with the field and takes it, choosing today.
    await button(bar(page), 'File it').click();
    await expect(toast(page)).toContainText('changed meanwhile');
    await read_it(page);
    await button(bar(page), 'Skip').click();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    expect((await page.request.post(`/api/documents/${first}/${settle}`, { headers: headers(standin) })).ok()).toBe(true);
    // The server's own word on its doubts from here on: a trashed document has none to give.
    await page.unroute(`**/api/documents/${first}/review`);
    if (refused) expectError(refused, `/api/documents/${first}/review`);
    await page.keyboard.press('ArrowLeft');
    await expect(toast(page)).toContainText(said);
  });
}

test('a "Try again" the server turns down says the document was not read again', async ({ page, standin, expectError }) => {
  const [id] = await waiting(page, standin, 1);
  await doubts(page, id, [], { cause: 'failed', can_retry: true });
  expectError(500, `/api/documents/${id}/rerun`);
  await page.route(`**/api/documents/${id}/rerun`, (route) => route.fulfill({ status: 500, json: { error: 'something went wrong' } }));
  await page.goto(`/#/review/${id}`);
  await read_it(page);
  await button(bar(page), 'Try again').click();
  await expect(bar(page)).toContainText('Not read again');
});

test('a locked file is said to be locked, with no offer to read it again', async ({ page, standin }) => {
  const buffer = fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf'));
  const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: { name: 'locked.pdf', mimeType: 'application/pdf', buffer } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await page.goto(`/#/review/${id}`);
  await expect(page.locator('.rv-sheet:not(.leaving)')).toHaveText('This file is locked with a password');
  await expect(button(bar(page), 'Try again')).toHaveCount(0);
});

test.describe('a small phone with long answers', () => {
  test.use({ viewport: { width: 320, height: 568 }, hasTouch: true });

  test('nothing at the foot covers Close or Details, with files added and an Undo offered', async ({ page }) => {
    const long = (n) => `The Very Long Named Mutual Friendly Society of Householders, Tenants and Neighbours of the District ${n}`;
    await page.route('**/api/documents/*/review', (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [doubt('sender', 'The letterhead and the signature differ', long(1), long(2), long(3))] },
    }));
    await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
      ? route.fulfill({ json: { results: [{ error: 'only PDF, JPEG, PNG and HEIC files are accepted' }] } }) : route.fallback()));
    await page.goto('/#/review');
    await expect(bar(page)).toContainText('Very Long Named');
    await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles([new File(['x'], 'a.txt'), new File(['x'], 'b.txt')]));
    await page.getByRole('button', { name: /2 not added/ }).click();
    const covered = () => page.evaluate(async () => {
      const toasts = [...document.querySelectorAll('.toast:not(.leaving)')];
      await Promise.all(toasts.flatMap((n) => n.getAnimations()).map((a) => a.finished.catch(() => {})));
      return ['.dk-x', '.rv-told'].filter((name) => {
        const a = document.querySelector(name).getBoundingClientRect();
        return toasts.some((t) => { const b = t.getBoundingClientRect(); return b.width && a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom; });
      });
    });
    expect(await covered()).toEqual([]);
    await page.evaluate(async () => (await window.appModule('toast.js')).toast('Filed as Mutual Friendly Society', { undo: () => {} }));
    expect(await covered()).toEqual([]);
  });
});

// A waiting document that names these two, with a question about who it is about.
async function askWho(page, standin) {
  const [id] = await waiting(page, standin, 1);
  await name(page, standin, id, 'Alex Example', 'Sam Example');
  const who = (...names) => names.map((value) => ({ value }));
  await doubts(page, id, [{ field: 'person', why: 'Two owners sign it', guess: null, people: who('Alex Example', 'Sam Example').map((c, i) => ({ ...c, page: 1, box: { x: 0.1, y: 0.1 + i / 10, w: 0.3, h: 0.03 } })), others: who('Tamsin Verrin') }]);
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('Two owners sign it');
  await read_it(page);
  return id;
}
const name = async (page, standin, id, ...names) => {
  const data = { people: names.map((n) => ({ name: n })), seen: { people: await named(page, id) } };
  const saved = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data });
  expect(saved.ok(), await saved.text()).toBe(true);
};
const named = async (page, id) => (await read(page, id)).people.map((p) => p.name).sort();

test('everyone a document names is offered together first, and keeps them all', async ({ page, standin }) => {
  const id = await askWho(page, standin);
  await expect(bar(page).locator('.rv-chips button:not(.rv-see)')).toHaveText(['Alex Example and Sam Example', 'Alex Example', 'Sam Example', 'Tamsin Verrin', 'No person', 'Someone else…']);
  await expect(keep(page)).toHaveText('Alex Example and Sam Example');
  await expect(page.locator('.rv-sheet:not(.leaving) .rv-mark.cur')).toHaveCount(2);
  await keep(page).click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await named(page, id)).toEqual(['Alex Example', 'Sam Example']);
});

test('one of several people chosen is left alone on the document', async ({ page, standin }) => {
  const id = await askWho(page, standin);
  await button(bar(page), 'Sam Example').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await named(page, id)).toEqual(['Sam Example']);
});

test('“No person” empties a named document and can be undone', async ({ page, standin }) => {
  const id = await askWho(page, standin);
  await button(bar(page), 'No person').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await named(page, id)).toEqual([]);
  await button(toast(page), 'Undo').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('needs');
  // Undo takes back one change at a request, the status before the names.
  await expect.poll(() => named(page, id)).toEqual(['Alex Example', 'Sam Example']);
});

test('ten long names leave Skip on screen on a small phone', async ({ page, standin }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  const [id] = await waiting(page, standin, 1);
  const names = ['Alexandra', 'Benjamin', 'Charlotte', 'Dominic', 'Eleanor', 'Frederick', 'Gwendolyn', 'Harrison', 'Isabella', 'Jonathan'].map((n) => `${n} Example-Sampleworthy`);
  await name(page, standin, id, ...names);
  await doubts(page, id, [{ field: 'person', why: 'Ten owners sign it', guess: null, people: names.map((value) => ({ value })), others: [] }]);
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('Ten owners sign it');
  const skip = button(bar(page), 'Skip');
  await expect.poll(async () => {
    const [outer, inner] = [await bar(page).boundingBox(), await skip.boundingBox()];
    return inner.y >= outer.y && inner.y + inner.height <= outer.y + outer.height;
  }).toBe(true);
});

// Two stored people who differ only in an apostrophe cannot be made through the API, so the server is stood in for.
test('a lost swap of spellings inside two names is not taken for saved', async ({ page }) => {
  await page.goto('/');
  const said = await page.evaluate(async () => {
    const { file } = await window.appModule('review/step.js');
    const doc = { id: 1, status: 'needs', actions: ['edit'], people: [{ name: "O'Brien" }, { name: 'Sam' }], title: 't', date: '', collection: { id: 1 }, history: [] };
    const real = window.fetch;
    window.fetch = async (url, options) => {
      // The save is lost on the way; meanwhile someone else has filed the document as it was.
      if (options?.method === 'PATCH') { doc.status = 'ready'; throw new TypeError('lost'); }
      const body = String(url).includes('/api/values/')
        ? { values: ["O'Brien", 'O’Brien', 'Sam'].filter((n) => n === new URL(url, location.href).searchParams.get('q')).map((name) => ({ name })) }
        : doc;
      return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
    };
    try {
      await file(1, { person: 'O’Brien\nSam' }, { person: "O'Brien\nSam" });
      return 'saved';
    } catch { return 'not saved'; } finally { window.fetch = real; }
  });
  expect(said).toBe('not saved');
});

test('a person added meanwhile is not dropped by the answer on show', async ({ page, standin, expectError }) => {
  const id = await askWho(page, standin);
  expectError(409, `/api/documents/${id}`);
  await name(page, standin, id, 'Alex Example', 'Sam Example', 'Robin Sample');
  await keep(page).click();
  await expect(toast(page)).toContainText('was changed meanwhile, so nothing was saved');
  await expect(keep(page)).toHaveText('Alex Example, Robin Sample and Sam Example');
  expect(await named(page, id)).toEqual(['Alex Example', 'Robin Sample', 'Sam Example']);
});

// Saying who is already there, or that it is nobody, is an answer too: it is sent, so that filing it again keeps it.
for (const [said, there] of [['Alex Example and Sam Example', ['Alex Example', 'Sam Example']], ['No person', []]]) {
  test(`“${said}”, which changes nothing, is still sent as the answer and can be undone`, async ({ page, standin }) => {
    const [id] = await waiting(page, standin, 1);
    if (there.length) await name(page, standin, id, ...there);
    await doubts(page, id, [{ field: 'person', why: 'Two owners sign it', guess: null, people: there.map((value) => ({ value })), others: [{ value: 'Tamsin Verrin' }] }]);
    await page.goto(`/#/review/${id}`);
    await read_it(page);
    const lines = async () => (await read(page, id)).history.filter((e) => e.field === 'person').length;
    const before = await lines();
    const sent = page.waitForRequest((r) => r.method() === 'PATCH' && r.url().endsWith(`/api/documents/${id}`));
    if (!there.length) await button(bar(page), 'Someone else…').click();
    await button(bar(page), said).click();
    expect((await sent).postDataJSON()).toMatchObject({ people: there.map((n) => ({ name: n })), seen: { people: there }, confirm: true });
    await expect.poll(async () => (await read(page, id)).status).toBe('ready');
    // People named by hand above are marked already, so only nobody is news to the history.
    expect(await lines()).toBe(there.length ? before : before + 1);
    await button(toast(page), 'Undo').click();
    await expect.poll(async () => (await read(page, id)).status).toBe('needs');
    await expect(button(bar(page), there.length ? said : 'Someone else…')).toBeVisible();
    expect(await named(page, id)).toEqual(there);
  });
}

test('an answer about people that arrived, its reply lost, is not sent again', async ({ page, standin, expectError }) => {
  const id = await askWho(page, standin);
  let cut = true;
  let patches = 0;
  await page.route(`**/api/documents/${id}`, async (route) => {
    const patch = route.request().method() === 'PATCH';
    if (patch) patches++;
    if (!cut) return route.fallback();
    if (patch) await route.fetch();
    else if (!patches) return route.fallback();
    return route.abort();
  });
  // The save and the read after it.
  expectError(0, `/api/documents/${id}`);
  expectError(0, `/api/documents/${id}`);
  await keep(page).click();
  await expect(bar(page)).toContainText('No answer');
  cut = false;
  await keep(page).click();
  await expect(toast(page)).toContainText('Filed for');
  expect(patches).toBe(1);
});
