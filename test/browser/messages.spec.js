// The messages at the foot of the screen, and what uploading says and keeps.
const fs = require('node:fs');
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { account, answerFirstPages, endsSession, signOutFromMenu } = require('./support/session');

const message = (page) => page.locator('.toast:not(.leaving) .msg');

async function library(page) {
  await page.goto('/#/library');
  await expect(account(page)).toBeVisible();
}
const uploads = (page, handler) => page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? handler(route) : route.fallback()));
const nameIn = (route) => route.request().postDataBuffer()?.toString().match(/filename="([^"]+)"/)?.[1];
const pick = (page, names) => page.evaluate(async (list) => {
  const { uploadFiles } = await window.appModule('upload.js');
  uploadFiles(list.map((n) => new File(['%PDF ' + n], n, { type: 'application/pdf' })));
}, names);
const results = (...list) => ({ json: { results: list } });
// Steps the clock in less than a message's lifetime until one reads as given.
const comesTo = (page, text) => expect.poll(async () => {
  await page.clock.runFor(5000);
  return message(page).allTextContents();
}, { intervals: [20], timeout: 15_000 }).toContain(text);
// Whether every message ends above the sheet, once everything has stopped sliding.
const clearOf = async (page, sheet) => {
  await sheet.evaluate((el) => Promise.all([el, ...document.querySelectorAll('.toast')].flatMap((n) => n.getAnimations()).map((a) => a.finished.catch(() => {}))));
  const { y } = await sheet.boundingBox();
  const boxes = await Promise.all((await page.locator('.toast:not(.leaving)').all()).map((t) => t.boundingBox()));
  return boxes.length > 0 && boxes.every((b) => b.y + b.height <= y);
};

test('Undo survives other messages, and waits under the pointer and the focus', async ({ page }) => {
  await page.clock.install();
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    toast('Moved', { undo: () => {} });
    toast('Copied');
  });
  const undo = page.getByRole('button', { name: 'Undo' });
  await undo.hover();
  await page.clock.runFor(20_000);
  await expect(undo).toBeVisible();
  await undo.focus();
  await page.mouse.move(0, 0);
  await page.clock.runFor(20_000);
  await expect(undo).toBeFocused();
  await undo.blur();
  await page.clock.runFor(20_000);
  await expect(undo).toHaveCount(0);
});

for (const [screen, size, together] of [['a tall', { width: 390, height: 844 }, true], ['a short', { width: 844, height: 390 }, false]]) {
  test(`on ${screen} screen a failure is not wiped by the success that follows it`, async ({ page }) => {
    await page.setViewportSize(size);
    await page.clock.install();
    await library(page);
    await page.evaluate(async () => {
      const { toast } = await window.appModule('toast.js');
      toast('Couldn’t copy', { kind: 'bad' });
      toast('Saved', { kind: 'ok' });
    });
    const shown = page.locator('.toast:not(.leaving):visible .msg');
    await expect(shown).toHaveText(together ? ['Couldn’t copy', 'Saved'] : ['Couldn’t copy']);
    await page.clock.runFor(4000);
    await expect(shown).toHaveText(together ? [] : ['Saved']);
  });
}

test('Ctrl+Z undoes once, not from a text field, and a failed undo stays offered', async ({ page }) => {
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    window.undone = 0;
    toast('Moved', { undo: () => { window.undone++; return new Promise((_, reject) => { window.fail = () => reject(new Error('Not undone')); }); } });
    document.body.append(Object.assign(document.createElement('input'), { id: 'field' }));
    document.getElementById('field').focus();
  });
  await page.keyboard.press('Control+z');
  expect(await page.evaluate(() => window.undone)).toBe(0);
  await page.evaluate(() => document.getElementById('field').remove());
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+z');
  expect(await page.evaluate(() => window.undone)).toBe(1);
  await page.evaluate(() => window.fail());
  await expect(page.locator('.toast.bad')).toHaveText('Not undone');
  await expect(page.getByRole('button', { name: 'Undo' })).toBeEnabled();
});

test('a second Undo pressed while the first still works is done too', async ({ page }) => {
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    window.asked = [];
    window.finish = {};
    window.offer = (name) => toast(`${name} moved`, {
      undo: () => new Promise((resolve) => {
        window.asked.push(name);
        window.finish[name] = () => { toast(`${name} restored`); resolve(); };
      }),
    });
    window.offer('first');
  });
  const undo = page.locator('.toast:not(.leaving)').getByRole('button', { name: 'Undo' });
  await undo.click();
  await page.evaluate(() => window.offer('second'));
  await expect(undo).toBeFocused();
  await undo.click();
  expect(await page.evaluate(() => window.asked)).toEqual(['first', 'second']);
  for (const name of ['first', 'second']) {
    await page.evaluate((n) => window.finish[n](), name);
    await expect(message(page).filter({ hasText: `${name} restored` })).toBeVisible();
  }
  await expect(undo).toHaveCount(0);
});

test('the region that reads messages out is there before the first one', async ({ page }) => {
  await library(page);
  await expect(page.locator('body > .vh[role="status"]')).toHaveCount(1);
});

test('a running upload warns before the page is left, and Cancel keeps what was sent', async ({ page }) => {
  await library(page);
  const warns = () => page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })));
  let asked = 0;
  await uploads(page, (route) => (asked++ ? undefined : route.fulfill(results({ name: 'a.pdf', document_id: 1, duplicate: true }))));
  await pick(page, ['a.pdf', 'b.pdf', 'c.pdf']);
  await expect.poll(() => asked).toBe(2);
  expect(await warns()).toBe(true);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(message(page)).toContainText('Upload cancelled. 1 of 3 files were sent');
  await expect(page.getByRole('button', { name: 'Retry' })).toBeVisible();
  // The files not sent exist only in this page.
  expect(await warns()).toBe(true);
  await page.getByRole('button', { name: 'Dismiss' }).click();
  expect(await warns()).toBe(false);
});

test('cancelling after a file was refused still names it, and Retry sends it with the rest', async ({ page, expectError }) => {
  await library(page);
  const asked = [];
  let down = true;
  await uploads(page, (route) => {
    const name = nameIn(route);
    asked.push(name);
    if (!down) return route.fulfill(results({ name, document_id: 1, duplicate: true }));
    if (name === 'a.pdf') return route.fulfill({ status: 400, json: { error: 'that file is damaged' } });
    return undefined;
  });
  expectError(400, '/api/documents');
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect.poll(() => asked.length).toBe(2);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  const report = page.getByRole('dialog', { name: 'Upload results' });
  await expect(report).toContainText('That file is damaged');
  down = false;
  asked.length = 0;
  await report.getByRole('button', { name: 'Retry 2 files' }).click();
  await expect(message(page)).toContainText('2 already in the archive');
  expect(asked).toEqual(['a.pdf', 'b.pdf']);
});

test('a file deleted after it was picked is named, and the others are still sent', async ({ page, expectError }, testInfo) => {
  await library(page);
  const paths = ['a.pdf', 'b.pdf', 'c.pdf'].map((n) => testInfo.outputPath(n));
  for (const p of paths) fs.writeFileSync(p, `%PDF ${p}`);
  let asked = 0;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await uploads(page, async (route) => {
    const id = ++asked;
    if (id === 1) await held;
    return route.fulfill(results({ document_id: id, duplicate: true }));
  });
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: 'Upload', exact: true }).click();
  await (await chooser).setFiles(paths);
  await expect.poll(() => asked).toBe(1);
  fs.rmSync(paths[1]);
  // WebKit alone also logs its failed read of the file.
  expectError(0, 'blob:');
  release();
  const report = page.getByRole('dialog', { name: 'Upload results' });
  await expect(report.getByRole('listitem').filter({ hasText: 'b.pdf' })).toContainText('read');
  await expect(report.getByRole('listitem').filter({ hasText: 'c.pdf' })).toContainText('Already in the archive');
  // Nothing is left that sending again could help.
  await expect(report.getByRole('button', { name: /^Retry/ })).toHaveCount(0);
  expect(asked).toBe(2);
});

test('an upload refused while the server restarts says the archive cannot be reached', async ({ page, expectError }) => {
  await library(page);
  await uploads(page, (route) => route.fulfill({ status: 502, body: 'Bad Gateway' }));
  expectError(502, '/api/documents');
  await pick(page, ['a.pdf']);
  await expect(page.getByRole('dialog', { name: 'Upload results' })).toContainText('Can’t reach the archive.');
});

test('a message never covers an open sheet, and its Undo stays reachable', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await library(page);
  await page.evaluate(async () => {
    const { sheet } = await window.appModule('sheet.js');
    const { toast } = await window.appModule('toast.js');
    const tall = document.createElement('div');
    tall.style.height = '2000px';
    sheet(tall, { label: 'Tall' });
    toast('Moved', { undo: () => { window.undone = true; } });
    toast('a.pdf added', { action: { label: 'Open', fn: () => {} } });
  });
  const panel = page.getByRole('dialog', { name: 'Tall' });
  const undo = page.getByRole('button', { name: 'Undo' });
  await expect.poll(() => clearOf(page, panel)).toBe(true);
  await undo.click();
  expect(await page.evaluate(() => window.undone)).toBe(true);

  await page.keyboard.press('Escape');
  await expect(panel).toHaveCount(0);
  await account(page).click();
  await expect.poll(() => clearOf(page, page.getByRole('menu'))).toBe(true);
});

test('files that could not be sent are kept, and only those are retried', async ({ page, expectError }) => {
  await library(page);
  const asked = [];
  let down = true;
  await uploads(page, (route) => {
    const name = nameIn(route);
    asked.push(name);
    if (down && asked.length > 1) return route.fulfill({ status: 500, json: { error: 'disk full' } });
    return route.fulfill(results({ name, document_id: 1, duplicate: true }));
  });
  expectError(500, '/api/documents');
  await pick(page, ['a.pdf', 'b.pdf', 'c.pdf']);
  const report = page.getByRole('dialog', { name: 'Upload results' });
  await expect(report.getByRole('button', { name: 'Retry 2 files' })).toBeVisible();

  // Closed by accident, the files are still there.
  await report.getByRole('button', { name: 'Close' }).last().click();
  await page.getByRole('button', { name: 'Show', exact: true }).click();
  down = false;
  asked.length = 0;
  await report.getByRole('button', { name: 'Retry 2 files' }).click();
  await expect(message(page)).toContainText('2 already in the archive');
  expect(asked).toEqual(['b.pdf', 'c.pdf']);
});

test('a dropped folder uploads what it holds and names what was skipped', async ({ page }) => {
  await library(page);
  const asked = [];
  await uploads(page, (route) => { asked.push(nameIn(route)); return route.fulfill(results({ name: asked.at(-1), document_id: 1, duplicate: true })); });
  await page.evaluate(async () => {
    const file = (name) => ({ name, isDirectory: false, file: (ok) => ok(new File(['%PDF ' + name], name)) });
    // A folder is read in batches, ending with an empty one.
    const dir = (name, children) => ({
      name, isDirectory: true,
      createReader: () => { const batches = [children.slice(0, 2), children.slice(2), []]; return { readEntries: (ok) => ok(batches.shift()) }; },
    });
    const tree = dir('scans', [file('a.pdf'), file('.DS_Store'), file('notes.txt'), dir('more', [file('b.JPG')])]);
    const { dropFiles } = await window.appModule('upload.js');
    dropFiles({ items: [{ webkitGetAsEntry: () => tree }], files: [] });
  });
  await expect(message(page)).toContainText('2 already in the archive, 1 skipped');
  expect(asked).toEqual(['a.pdf', 'b.JPG']);
  await page.getByRole('button', { name: 'Details' }).click();
  await expect(page.getByRole('dialog')).toContainText('notes.txt');
});

test('a filed document is announced by its title, asking only while the page is visible', async ({ page }) => {
  await page.clock.install();
  await library(page);
  let asked = 0;
  await uploads(page, (route) => route.fulfill(results({ name: 'a.pdf', document_id: 9001 })));
  await page.route('**/api/documents/9001', (route) => route.fulfill({ json: { id: 9001, status: ++asked < 2 ? 'processing' : 'ready', title: 'Water bill', file: 'a.pdf' } }));
  const hidden = (value) => page.evaluate((v) => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => v });
    document.dispatchEvent(new Event('visibilitychange'));
  }, value);
  await pick(page, ['a.pdf']);
  await expect(message(page)).toHaveText('a.pdf added');
  await hidden(true);
  await page.clock.runFor(60_000);
  expect(asked).toBe(0);
  await hidden(false);
  await expect.poll(() => asked).toBe(1);
  await comesTo(page, 'Filed: Water bill');
  await expect(page.getByRole('button', { name: 'Open' })).toBeVisible();
});

test('the app stops asking about files that are never filed', async ({ page }) => {
  await page.clock.install();
  await library(page);
  let id = 100;
  let asked = 0;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  await page.route('**/api/documents?sort=added&limit=100', (route) => {
    asked++;
    return route.fulfill({ json: { documents: [101, 102].map((d) => ({ id: d, status: 'processing' })) } });
  });
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('2 files added');
  await comesTo(page, '2 still being read');
  expect(asked).toBe(6);
  await page.clock.runFor(300_000);
  expect(asked).toBe(6);
});

test('documents that are filed are reported while others are still being read', async ({ page }) => {
  await page.clock.install();
  await library(page);
  let id = 200;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  await page.route('**/api/documents?sort=added&limit=100', (route) => route.fulfill({
    json: { documents: [{ id: 201, status: 'ready' }, { id: 202, status: 'processing' }] },
  }));
  // With one left it is asked for by itself.
  await page.route('**/api/documents/202', (route) => route.fulfill({ json: { id: 202, status: 'processing' } }));
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('2 files added');
  await comesTo(page, '1 filed, 1 still being read');
  await page.getByRole('button', { name: 'Activity' }).last().click();
  await expect(page).toHaveURL(/#\/activity/);
});

test('signing out asks first about files still uploading or not sent', async ({ page, expectError, isMobile }) => {
  await answerFirstPages(page);
  await library(page);
  let fails = true;
  await uploads(page, (route) => (fails ? route.fulfill({ status: 500, json: { error: 'disk full' } }) : undefined));
  expectError(500, '/api/documents');
  await pick(page, ['lost.pdf']);
  await page.getByRole('dialog', { name: 'Upload results' }).getByRole('button', { name: 'Close' }).last().click();
  fails = false;
  await pick(page, ['going.pdf']);
  await endsSession(page);
  const question = page.getByRole('dialog', { name: '1 file is still uploading and 1 was not sent' });
  const keeps = [
    () => question.getByRole('button', { name: 'Keep uploading' }).click(),
    () => page.keyboard.press('Escape'),
    ...(isMobile ? [() => page.evaluate(() => history.back())] : []),
  ];
  for (const keep of keeps) {
    await signOutFromMenu(page);
    await expect(question).toBeVisible();
    await keep();
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await expect(account(page)).toBeVisible();
  }
  const native = [];
  page.on('dialog', (d) => { native.push(d.type()); d.dismiss(); });
  expectError(401, '/api/me');
  await signOutFromMenu(page);
  await question.getByRole('button', { name: 'Sign out and stop them' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  await expect(page.locator('.toast')).toHaveCount(0);
  expect(native).toEqual([]);
});

test('a leaving message fades where it was, and the one that stays moves into its place', async ({ page }) => {
  await library(page);
  // How far each box is from where it was, the moment the other leaves and once all is still.
  const leaveOne = (which) => page.evaluate(async (which) => {
    const { toast } = await window.appModule('toast.js');
    const still = () => Promise.all([...document.querySelectorAll('.toast')].flatMap((el) => el.getAnimations()).map((a) => a.finished.catch(() => {})));
    const top = (el) => el.getBoundingClientRect().top;
    const handles = [toast(`upper ${which}`), toast(`lower ${which}`, { undo: () => {} })];
    const [upper, lower] = ['upper', 'lower'].map((name) => [...document.querySelectorAll('.toast:not(.leaving)')].find((el) => el.textContent.includes(`${name} ${which}`)));
    await still();
    const [leaver, stayer] = which === 'upper' ? [upper, lower] : [lower, upper];
    const from = top(leaver), was = top(stayer);
    handles[which === 'upper' ? 0 : 1].close();
    const moved = { leaver: top(leaver) - from, atOnce: top(stayer) - was };
    await still();
    moved.inTheEnd = top(stayer) - was;
    handles.forEach((t) => t.close());
    await still();
    return moved;
  }, which);
  const upper = await leaveOne('upper');
  expect(upper.leaver).toBeCloseTo(0, 0);
  const lower = await leaveOne('lower');
  expect(lower.leaver).toBeCloseTo(0, 0);
  expect(lower.atOnce).toBeCloseTo(0, 0);
  expect(lower.inTheEnd).toBeGreaterThan(1);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const calm = await leaveOne('lower');
  expect(calm.atOnce).toBeCloseTo(calm.inTheEnd, 0);
});

test('on a short screen messages take one row over a sheet, and wait their turn', async ({ page, expectError }) => {
  await page.setViewportSize({ width: 667, height: 375 });
  await library(page);
  await uploads(page, (route) => route.fulfill({ status: 502, body: 'Bad Gateway' }));
  expectError(502, '/api/documents');
  await pick(page, ['a.pdf']);
  const report = page.getByRole('dialog', { name: 'Upload results' });
  await expect(report).toBeVisible();
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    window.offered = toast('Moved', { undo: () => {} });
    toast('b.pdf added', { action: { label: 'Open', fn: () => {} } });
    window.stuck = toast('Upload stopped', { sticky: true });
    toast('Copied');
  });
  const shown = page.locator('.toast:not(.leaving):visible');
  for (const [width, height] of [[667, 375], [844, 390]]) {
    await page.setViewportSize({ width, height });
    await expect(shown).toHaveCount(1);
    for (const name of ['Retry', 'Close']) await expect(report.locator('.panel-foot').getByRole('button', { name })).toBeInViewport({ ratio: 1 });
  }
  await expect(shown.getByRole('button', { name: 'Undo' })).toBeVisible();
  // Once the Undo is gone the next one has its turn, and none has been lost.
  await page.evaluate(() => window.offered.close());
  await expect(shown).toHaveText('Copied');
  await page.keyboard.press('Escape');
  await expect(report).toHaveCount(0);
  // The report's own message is the newest, so it is in front until it is dismissed.
  await shown.filter({ hasText: 'wasn’t sent' }).getByRole('button', { name: 'Dismiss' }).click();
  await expect(page.locator('.toast:not(.leaving)').filter({ hasText: 'Upload stopped' })).toBeVisible();
});

test('on a short screen a failure comes before a waiting Undo, which is still there after it', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    const upload = toast('Uploading a.pdf', { sticky: true });
    toast('Moved', { undo: () => {} });
    upload.update({ kind: 'bad', text: 'a.pdf was not sent', action: { label: 'Close', fn: () => {} } });
  });
  const shown = page.locator('.toast:not(.leaving):visible');
  await expect(shown).toContainText('a.pdf was not sent');
  await shown.getByRole('button', { name: 'Close' }).click();
  await expect(shown.getByRole('button', { name: 'Undo' })).toBeVisible();
});

test('on a short screen an Undo is not kept back by a failure older than it', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    toast('a.pdf was not sent', { kind: 'bad', sticky: true, dismiss: () => {} });
    toast('Moved', { undo: () => {} });
  });
  await expect(page.locator('.toast:not(.leaving):visible').getByRole('button', { name: 'Undo' })).toBeVisible();
});

test('on a short screen an Undo that fails under the keyboard shows why, and keeps the keyboard in the page', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    toast('Moved', { undo: () => Promise.reject(new Error('Not undone')) });
  });
  await page.getByRole('button', { name: 'Undo' }).press('Enter');
  await expect(page.locator('.toast:not(.leaving):visible')).toHaveText('Not undone');
  expect(await page.evaluate(() => document.activeElement !== document.body && document.activeElement.checkVisibility())).toBe(true);
});

test('on a short screen many messages do not run off its top', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await library(page);
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    for (let n = 1; n <= 8; n++) toast(`Upload ${n} stopped`, { sticky: true, dismiss: () => {} });
  });
  const shown = page.locator('.toast:not(.leaving):visible');
  await expect(shown).toHaveCount(1);
  await expect(shown).toBeInViewport({ ratio: 1 });
  // Each has its turn as the one in front goes.
  await shown.getByRole('button', { name: 'Dismiss' }).click();
  await expect(shown).toHaveText(/Upload 7 stopped/);
});

test('a file over the limit is named with its size and the limit before anything is sent', async ({ page }) => {
  await library(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await uploads(page, async (route) => { await held; return route.fulfill(results({ name: 'a.pdf', document_id: 1, duplicate: true })); });
  await page.evaluate(async () => {
    const { uploadFiles } = await window.appModule('upload.js');
    const big = new File(['%PDF'], 'big.pdf', { type: 'application/pdf' });
    // The size alone is read before sending; a real file this large would only slow the test.
    Object.defineProperty(big, 'size', { value: 120 * 1024 * 1024 });
    uploadFiles([big, new File(['%PDF a'], 'a.pdf', { type: 'application/pdf' })]);
  });
  await expect(message(page).filter({ hasText: 'big.pdf, 120.0 MB' })).toContainText('100 MB');
  release();
  await expect(page.getByRole('dialog', { name: 'Upload results' }).getByRole('listitem').filter({ hasText: 'big.pdf' })).toContainText('120.0 MB');
});

test('a file too large for something in front of Archive is called so, and only the others are offered again', async ({ page, expectError }) => {
  await library(page);
  await uploads(page, (route) => (nameIn(route) === 'a.pdf'
    ? route.fulfill({ status: 413, contentType: 'text/html', body: '<h1>413 Payload Too Large</h1>' })
    : route.fulfill({ status: 400, json: { error: 'that file is damaged' } })));
  expectError(413, '/api/documents');
  expectError(400, '/api/documents');
  await pick(page, ['a.pdf', 'b.pdf']);
  const report = page.getByRole('dialog', { name: 'Upload results' });
  await expect(report.getByRole('listitem').filter({ hasText: 'a.pdf' })).toContainText('Too large');
  await expect(report.getByRole('button', { name: 'Retry', exact: true })).toBeVisible();
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'POST') sent.push(r.postDataBuffer()?.toString().match(/filename="([^"]+)"/)?.[1]); });
  expectError(400, '/api/documents');
  await report.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(report.getByRole('listitem').filter({ hasText: 'b.pdf' })).toContainText('damaged');
  expect(sent).toEqual(['b.pdf']);
});

test('a document moved to Trash while watched is no longer called still being read', async ({ page }) => {
  await page.clock.install();
  await library(page);
  let id = 300;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  let asked = 0;
  // The first answer shows both; after that 301 is in Trash, which the list leaves out.
  await page.route('**/api/documents?sort=added&limit=100', (route) => route.fulfill({
    json: { documents: (asked++ ? [302] : [301, 302]).map((d) => ({ id: d, status: 'processing' })) },
  }));
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('2 files added');
  await comesTo(page, '2 not confirmed yet');
});

test('the message saying files were added becomes the one saying they were filed', async ({ page }) => {
  await page.clock.install();
  await library(page);
  let id = 400;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  await page.route('**/api/documents?sort=added&limit=100', (route) => route.fulfill({
    json: { documents: [401, 402].map((d) => ({ id: d, status: 'ready' })) },
  }));
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('2 files added');
  const box = await page.locator('.toast:not(.leaving)').elementHandle();
  await page.clock.runFor(2000);
  await expect(message(page)).toHaveText('2 documents filed');
  expect(await box.evaluate((el) => el.textContent)).toContain('2 documents filed');
  // One with a button stays longer than the plain one it took over.
  await page.clock.runFor(5000);
  await expect(page.getByRole('button', { name: 'Show', exact: true })).toBeVisible();
});

test('the results say how many were left out once, and which were never sent', async ({ page, expectError }) => {
  await library(page);
  await uploads(page, (route) => route.fulfill({ status: 500, json: { error: 'disk full' } }));
  expectError(500, '/api/documents');
  await pick(page, ['a.pdf', 'b.pdf']);
  const sheet = page.getByRole('dialog', { name: 'Upload results' });
  await expect(sheet.getByRole('heading')).toHaveText('2 files weren’t added');
  await expect(sheet.locator('.upload-report .fn')).toHaveText(['Disk full', 'Not sent yet']);
  await expect(sheet).not.toContainText('not added');
});

test('undoing a move to Trash says which document, in the message that offered it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Move to Trash' }).click();
  const box = page.locator('.toast', { has: page.getByRole('button', { name: 'Undo' }) });
  await box.evaluate((el) => { el.dataset.mark = 'first'; });
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toast[data-mark] .msg')).toHaveText(`Restored “${title}”`);
  await expect(page.locator('.toast')).toHaveCount(1);
  await expect(page.getByRole('button', { name: 'Undo' })).toHaveCount(0);
  // There is nothing left to undo, and the keys say so by doing nothing.
  await page.keyboard.press('Control+z');
});
