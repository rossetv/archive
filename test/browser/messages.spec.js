// The messages at the foot of the screen, and what uploading says and keeps.
const fs = require('node:fs');
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openDetails, settled, SOON, pressToFocus } = require('./support/helpers');
const { account, answerFirstPages, endsSession, signOutFromMenu } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

const message = (page) => page.locator('.toast:not(.leaving) .msg');
const tray = (page) => page.getByRole('region', { name: 'Files being added' });

async function library(page) {
  await page.goto('/#/library');
  await expect(account(page)).toBeVisible();
}
// Where the tray tells of the files added, and nothing else asks about them: the Library has its own place and messages.
async function trash(page) {
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
}
// From here on time passes only as the test says, so that no message runs out under a slow check.
const stopClock = async (page) => page.clock.pauseAt(await page.evaluate(() => Date.now()) + 60_000);
// Upload at the top, or Add in the bar at the foot of a phone: whichever the page shows.
const addButton = (page) => page.getByRole('button', { name: /^(Upload|Add)$/ }).first();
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
  await stopClock(page);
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
    await stopClock(page);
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
  await pressToFocus(undo);
  await page.evaluate(() => window.offer('second'));
  await expect(undo).toBeFocused();
  await undo.click();
  expect(await page.evaluate(() => window.asked)).toEqual(['first', 'second']);
  for (const name of ['first', 'second']) {
    await page.evaluate((n) => window.finish[n](), name);
    await expect(message(page).filter({ hasText: `${name} restored` })).toBeVisible();
  }
  await expect(undo).toHaveCount(0, SOON);
});

test('the region that reads messages out is there before the first one', async ({ page }) => {
  await library(page);
  await expect(page.locator('body > .vh[role="status"]')).toHaveCount(1);
});

test('a running upload warns before the page is left, and Cancel keeps what was sent', async ({ page }) => {
  await trash(page);
  const warns = () => page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })));
  let asked = 0;
  await uploads(page, (route) => (asked++ ? undefined : route.fulfill(results({ name: 'a.pdf', document_id: 1, duplicate: true }))));
  await pick(page, ['a.pdf', 'b.pdf', 'c.pdf']);
  await expect.poll(() => asked).toBe(2);
  expect(await warns()).toBe(true);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(message(page)).toContainText('2 not added, 1 already here');
  await expect(page.getByRole('button', { name: 'Retry 2 files' })).toBeVisible();
  // The files not sent exist only in this page.
  expect(await warns()).toBe(true);
  await page.getByRole('button', { name: 'Dismiss' }).click();
  expect(await warns()).toBe(false);
});

test('cancelling after a file was refused still names it, and Retry sends it with the rest', async ({ page, expectError }) => {
  await trash(page);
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
  await expect(tray(page)).toContainText('That file is damaged');
  down = false;
  asked.length = 0;
  await tray(page).getByRole('button', { name: 'Retry 2 files' }).click();
  await expect(message(page)).toContainText('2 already here');
  expect(asked).toEqual(['a.pdf', 'b.pdf']);
});

test('a file deleted after it was picked is named, and the others are still sent', async ({ page, expectError }, testInfo) => {
  await trash(page);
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
  await addButton(page).click();
  await (await chooser).setFiles(paths);
  await expect.poll(() => asked).toBe(1);
  fs.rmSync(paths[1]);
  // WebKit alone also logs its failed read of the file.
  expectError(0, 'blob:');
  release();
  await expect(tray(page).getByRole('listitem').filter({ hasText: 'b.pdf' })).toContainText('Couldn’t be read');
  await expect(tray(page).getByRole('listitem').filter({ hasText: 'c.pdf' })).toContainText('Already in the archive');
  // Nothing is left that sending again could help.
  await expect(tray(page).getByRole('button', { name: /^Retry/ })).toHaveCount(0);
  expect(asked).toBe(2);
});

test('an upload refused while the server restarts says the archive cannot be reached', async ({ page, expectError }) => {
  await trash(page);
  await uploads(page, (route) => route.fulfill({ status: 502, body: 'Bad Gateway' }));
  expectError(502, '/api/documents');
  await pick(page, ['a.pdf']);
  await expect(tray(page)).toContainText('Can’t reach the archive.');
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
  // Said again, since a slow machine may take longer to get here than a message stays.
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    toast('a.pdf added', { action: { label: 'Open', fn: () => {} } });
  });
  await account(page).click();
  await expect.poll(() => clearOf(page, page.getByRole('menu'))).toBe(true);
});

test('files that could not be sent are kept, and only those are retried', async ({ page, expectError }) => {
  await trash(page);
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
  const again = tray(page).getByRole('button', { name: 'Retry 2 files' });
  await expect(again).toBeVisible();

  // Another screen folds the list, and the files are still there.
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
  down = false;
  asked.length = 0;
  await again.click();
  await expect(message(page)).toContainText('3 already here');
  expect(asked).toEqual(['b.pdf', 'c.pdf']);
});

test('a dropped folder uploads what it holds and names what was skipped', async ({ page }) => {
  await trash(page);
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
  await expect(message(page)).toContainText('2 already here, 1 skipped');
  expect(asked).toEqual(['a.pdf', 'b.JPG']);
  await tray(page).getByRole('button', { name: /1 skipped/ }).click();
  await expect(tray(page).getByRole('listitem').filter({ hasText: 'notes.txt' })).toBeVisible();
});

test('a filed document is announced by its title, asking only while the page is visible', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let asked = 0;
  await uploads(page, (route) => route.fulfill(results({ name: 'a.pdf', document_id: 9001 })));
  await page.route('**/api/documents/9001', (route) => route.fulfill({ json: { id: 9001, status: ++asked < 2 ? 'processing' : 'ready', title: 'Water bill', file: 'a.pdf' } }));
  const hidden = (value) => page.evaluate((v) => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => v });
    document.dispatchEvent(new Event('visibilitychange'));
  }, value);
  await pick(page, ['a.pdf']);
  await expect(message(page)).toHaveText('Reading a.pdf…');
  await hidden(true);
  await page.clock.runFor(60_000);
  expect(asked).toBe(0);
  await hidden(false);
  await expect.poll(() => asked).toBe(1);
  await comesTo(page, 'Filed: Water bill');
  await expect(tray(page).getByRole('link', { name: 'Open Water bill' })).toBeVisible();
});

test('other news while a check is on its way does not make a second one', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let asked = 0;
  await uploads(page, (route) => route.fulfill(results({ name: 'a.pdf', document_id: 9001 })));
  await page.route('**/api/documents/9001', async (route) => {
    asked++;
    await held;
    await route.fulfill({ json: { id: 9001, status: 'processing' } });
  });
  await pick(page, ['a.pdf']);
  await expect(message(page)).toHaveText('Reading a.pdf…');
  const hear = (names) => page.evaluate((list) => {
    for (const name of list) {
      // Listeners read where a change of address came from, so this one says.
      const event = name === 'hashchange' ? new HashChangeEvent(name, { oldURL: location.href, newURL: location.href }) : new Event(name);
      (name === 'visibilitychange' ? document : window).dispatchEvent(event);
    }
  }, names);
  await hear(['visibilitychange']);
  await expect.poll(() => asked).toBe(1);
  await hear(['visibilitychange', 'hashchange', 'archive:count', 'archive:looked', 'archive:me']);
  const answered = page.waitForResponse('**/api/documents/9001');
  release();
  await (await answered).finished();
  // A request the page sends at once is out before one of the test's own is answered.
  await page.evaluate(() => fetch('/healthz'));
  expect(asked).toBe(1);
});

test('an answer heard while a check is on its way is checked once more', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  // What is being read is also asked about by the clock.
  await stopClock(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let asked = 0;
  await uploads(page, (route) => route.fulfill(results({ name: 'a.pdf', document_id: 9001 })));
  await page.route('**/api/documents/9001', async (route) => {
    if (++asked === 2) await held;
    await route.fulfill({ json: { id: 9001, status: 'needs', title: 'Water bill' } });
  });
  // Adding a file has the app ask who is signed in, and that answer has it check too where a file needs a look.
  const known = page.evaluate(() => new Promise((heard) => addEventListener('archive:me', () => heard(), { once: true })));
  await pick(page, ['a.pdf']);
  await expect(message(page)).toHaveText('Reading a.pdf…');
  await known;
  const look = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await look();
  await expect(message(page)).toHaveText('Water bill needs a look');
  await look();
  await expect.poll(() => asked).toBe(2);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  release();
  await expect.poll(() => asked).toBe(3);
});

test('the app asks only now and then about files that are never filed', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let id = 100;
  let asked = 0;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  await page.route('**/api/documents?sort=added&limit=100', (route) => {
    asked++;
    return route.fulfill({ json: { documents: [101, 102].map((d) => ({ id: d, status: 'processing' })) } });
  });
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('Reading 2 files…');
  await comesTo(page, '2 files still being read');
  // Counted from a look that has been answered, with the clock standing still between steps.
  const heard = async (go) => {
    const reply = page.waitForResponse('**/api/documents?sort=added&limit=100');
    await go();
    await (await reply).finished();
    await page.evaluate(() => fetch('/healthz'));
  };
  await stopClock(page);
  await heard(() => page.clock.runFor(30_000));
  for (let more = 1; more <= 3; more++) {
    const before = asked;
    await page.clock.runFor(29_000);
    await page.evaluate(() => fetch('/healthz'));
    expect(asked).toBe(before);
    await heard(() => page.clock.runFor(1_000));
    expect(asked).toBe(before + 1);
  }
});

test('documents that are filed are reported while others are still being read', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let id = 200;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  await page.route('**/api/documents?sort=added&limit=100', (route) => route.fulfill({
    json: { documents: [{ id: 201, status: 'ready' }, { id: 202, status: 'processing' }] },
  }));
  // With one left it is asked for by itself.
  await page.route('**/api/documents/202', (route) => route.fulfill({ json: { id: 202, status: 'processing' } }));
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('Reading 2 files…');
  await comesTo(page, 'Reading 1 file…');
  await expect(tray(page).locator('.tray-list li.filed')).toHaveCount(1);
});

test('a screen reader is told when files start on their way', async ({ page }) => {
  await trash(page);
  await uploads(page, () => undefined);
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(page.locator('body > .vh[role="status"]')).toHaveText('Uploading 2 files…');
});

test('a file still being read is seen to be filed when Activity next looks', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let status = 'processing';
  await uploads(page, (route) => route.fulfill(results({ name: 'a.pdf', document_id: 9001 })));
  await page.route('**/api/documents/9001', (route) => route.fulfill({ json: { id: 9001, status, title: 'Water bill' } }));
  await pick(page, ['a.pdf']);
  await comesTo(page, 'a.pdf is still being read');
  const asked = page.waitForResponse('**/api/documents/9001');
  await page.evaluate(() => { location.hash = '#/activity'; });
  await asked;
  await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
  status = 'ready';
  await comesTo(page, 'Filed: Water bill');
});

test('signing out asks first about files still uploading or not sent', async ({ page, expectError, isMobile }) => {
  await answerFirstPages(page);
  await trash(page);
  let fails = true;
  await uploads(page, (route) => (fails ? route.fulfill({ status: 500, json: { error: 'disk full' } }) : undefined));
  expectError(500, '/api/documents');
  await pick(page, ['lost.pdf']);
  await expect(tray(page).getByRole('button', { name: 'Retry', exact: true })).toBeVisible();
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
  await expect(page.locator('.toast')).toHaveCount(0, SOON);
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

test('on a short screen messages take one row over a sheet, and wait their turn', async ({ page }) => {
  await page.setViewportSize({ width: 667, height: 375 });
  await library(page);
  await page.evaluate(async () => {
    const { sheet } = await window.appModule('sheet.js');
    const { toast } = await window.appModule('toast.js');
    const content = document.createRange().createContextualFragment('<div class="panel-body"></div><div class="panel-foot"><button type="button" class="btn">Keep</button></div>');
    sheet(content, { label: 'Tall' });
    window.offered = toast('Moved', { undo: () => {} });
    toast('b.pdf added', { action: { label: 'Open', fn: () => {} } });
    window.stuck = toast('Upload stopped', { sticky: true });
    toast('Copied');
  });
  const panel = page.getByRole('dialog', { name: 'Tall' });
  const shown = page.locator('.toast:not(.leaving):visible');
  for (const [width, height] of [[667, 375], [844, 390]]) {
    await page.setViewportSize({ width, height });
    await expect(shown).toHaveCount(1);
    await expect(panel.getByRole('button', { name: 'Keep' })).toBeInViewport({ ratio: 0.99 });
  }
  await expect(shown.getByRole('button', { name: 'Undo' })).toBeVisible();
  // Once the Undo is gone the next one has its turn, and none has been lost.
  await page.evaluate(() => window.offered.close());
  await expect(shown).toHaveText('Copied', SOON);
  await expect(page.locator('.toast:not(.leaving)').filter({ hasText: 'Upload stopped' })).toHaveCount(1);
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
  await expect(shown).toContainText('a.pdf was not sent', SOON);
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
  await expect(shown).toBeInViewport({ ratio: 0.99 });
  // Each has its turn as the one in front goes.
  await shown.getByRole('button', { name: 'Dismiss' }).click();
  await expect(shown).toHaveText(/Upload 7 stopped/);
});

test('a file over the limit is named with its size and the limit before anything is sent', async ({ page }) => {
  await trash(page);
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
  const row = tray(page).locator('.tray-list li').filter({ hasText: 'big.pdf' });
  await expect(row).toContainText('Too large: 120.0 MB. The limit is 100 MB');
  release();
  // The reason comes into sight without a press.
  await expect(row).toBeVisible();
});

test('a file too large for something in front of Archive is called so, and only the others are offered again', async ({ page, expectError }) => {
  await trash(page);
  await uploads(page, (route) => (nameIn(route) === 'a.pdf'
    ? route.fulfill({ status: 413, contentType: 'text/html', body: '<h1>413 Payload Too Large</h1>' })
    : route.fulfill({ status: 400, json: { error: 'that file is damaged' } })));
  expectError(413, '/api/documents');
  expectError(400, '/api/documents');
  await pick(page, ['a.pdf', 'b.pdf']);
  const rows = tray(page).getByRole('listitem');
  await expect(rows.filter({ hasText: 'a.pdf' })).toContainText('Too large');
  await expect(tray(page).getByRole('button', { name: 'Retry', exact: true })).toBeVisible();
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'POST') sent.push(r.postDataBuffer()?.toString().match(/filename="([^"]+)"/)?.[1]); });
  expectError(400, '/api/documents');
  await tray(page).getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(rows.filter({ hasText: 'b.pdf' })).toContainText('damaged');
  expect(sent).toEqual(['b.pdf']);
});

test('a document moved to Trash while watched is no longer called still being read', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let id = 300;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  let asked = 0;
  // The first answer shows both; after that 301 is in Trash, which the list leaves out.
  await page.route('**/api/documents?sort=added&limit=100', (route) => route.fulfill({
    json: { documents: (asked++ ? [302] : [301, 302]).map((d) => ({ id: d, status: 'processing' })) },
  }));
  await page.route('**/api/documents/301', (route) => route.fulfill({ json: { id: 301, status: 'processing', in_trash: true } }));
  await page.route('**/api/documents/302', (route) => route.fulfill({ json: { id: 302, status: 'processing' } }));
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('Reading 2 files…');
  await comesTo(page, 'b.pdf is still being read');
  await expect(tray(page).locator('.tray-list li')).toHaveCount(1);
});

test('the message saying files were added becomes the one saying they were filed', async ({ page }) => {
  await page.clock.install();
  await trash(page);
  let id = 400;
  await uploads(page, (route) => route.fulfill(results({ name: nameIn(route), document_id: ++id })));
  await page.route('**/api/documents?sort=added&limit=100', (route) => route.fulfill({
    json: { documents: [401, 402].map((d) => ({ id: d, status: 'ready' })) },
  }));
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('Reading 2 files…');
  const box = await page.locator('.toast:not(.leaving)').elementHandle();
  await page.clock.runFor(2000);
  await expect(message(page)).toHaveText('2 filed');
  expect(await box.evaluate((el) => el.textContent)).toContain('2 filed');
  // One with a button stays longer than the plain one it took over.
  await page.clock.runFor(5000);
  await expect(page.getByRole('button', { name: 'Show', exact: true })).toBeVisible();
});

test('the results say how many were left out once, and which were never sent', async ({ page, expectError }) => {
  await trash(page);
  await uploads(page, (route) => route.fulfill({ status: 500, json: { error: 'disk full' } }));
  expectError(500, '/api/documents');
  await pick(page, ['a.pdf', 'b.pdf']);
  await expect(message(page)).toHaveText('2 not added');
  await expect(tray(page).locator('.tray-list .fn')).toHaveText(['Disk full', 'Not sent yet']);
});

test('undoing a move to Trash says which document, in the message that offered it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  const box = page.locator('.toast', { has: page.getByRole('button', { name: 'Undo' }) });
  await box.evaluate((el) => { el.dataset.mark = 'first'; });
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toast[data-mark] .msg')).toContainText(`“${title}” is back in `);
  await expect(page.locator('.toast')).toHaveCount(1, SOON);
  await expect(page.getByRole('button', { name: 'Undo' })).toHaveCount(0, SOON);
  // There is nothing left to undo, and the keys say so by doing nothing.
  await page.keyboard.press('Control+z');
});

test.describe('with a link that is shown once', () => {
  // Inviting somebody adds a person.
  test.use({ ownStandin: true });

  for (const [screen, size] of [['laptop', { width: 1512, height: 792 }], ['phone', { width: 390, height: 844 }]]) {
    test(`on a ${screen} a message lies over no button of an open panel, nor over its link`, async ({ page }) => {
      await page.setViewportSize(size);
      await page.goto('/#/settings/users/invite');
      const panel = page.getByRole('dialog', { name: 'People' });
      const form = panel.locator('form');
      await form.getByRole('textbox', { name: 'Their name' }).fill('Nora');
      await form.getByRole('textbox', { name: 'Their email' }).fill('nora@example.com');
      await panel.getByRole('button', { name: 'Only some collections' }).click();
      await panel.locator('.folder-picker .pick-folder').first().click();
      await panel.getByRole('button', { name: 'Make their link' }).click();
      const copy = panel.locator('.link-once button');
      await expect(copy).toBeVisible();
      // Three at once, the most that stand together.
      await page.evaluate(async () => {
        const { toast } = await window.appModule('toast.js');
        toast('A long job is running, and says so for as long as it takes', { sticky: true });
        toast('The collection was renamed', { undo: () => {} });
        toast('Something else was said', { action: { label: 'Open', fn: () => {} } });
      });
      // No message touches the panel, wherever its sides are scrolled to, and the link's button answers a press.
      const covered = async () => (await copy.scrollIntoViewIfNeeded(), panel.evaluate((el) => {
        const boxes = [...document.querySelectorAll('.toast:not(.leaving)')].filter((t) => t.getClientRects().length).map((t) => t.getBoundingClientRect());
        const over = (r) => boxes.some((b) => b.left < r.right && b.right > r.left && b.top < r.bottom && b.bottom > r.top);
        return [el, ...el.querySelectorAll('.link-once button, .link-once code, .panel-top .close')].filter((part) => {
          const r = part.getBoundingClientRect();
          const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
          return over(r) || (part !== el && !part.contains(hit));
        }).map((part) => part.className || part.tagName);
      }));
      await expect(page.locator('.toast:not(.leaving)')).toHaveCount(3);
      await expect.poll(covered).toEqual([]);
    });
  }
});

// An open settings panel once it has stopped growing, and the messages that may then stand over it.
async function panelOpen(page, size, route) {
  await page.setViewportSize(size);
  await page.goto(route);
  const panel = page.locator('.spanel:not(.leaving):not(.unseen)');
  await expect(panel.locator('.body:not(.coming)')).toBeVisible();
  const rect = async () => (await settled(page), panel.boundingBox());
  return { panel, rect };
}
const say = (page, ...texts) => page.evaluate(async (list) => {
  const { toast, clearToasts } = await window.appModule('toast.js');
  if (!list.length) clearToasts();
  else list.forEach((text, i) => toast(text, i ? { action: { label: 'Open', fn: () => {} } } : { undo: () => {} }));
}, texts);

test('on a laptop a short panel stays on the screen under three messages', async ({ page }) => {
  for (const route of ['/#/settings/ai', '/#/settings/claude']) {
    const { panel, rect } = await panelOpen(page, { width: 1512, height: 792 }, route);
    await page.evaluate(async () => {
      const { toast } = await window.appModule('toast.js');
      toast('A long job is running', { sticky: true });
      toast('The collection was renamed', { undo: () => {} });
      toast('Something else was said', { action: { label: 'Open', fn: () => {} } });
    });
    await expect.poll(async () => {
      const { y, height } = await rect();
      const lowest = Math.max(...await Promise.all((await page.locator('.toast:not(.leaving)').all()).map(async (t) => {
        const box = await t.boundingBox();
        return box.y + box.height;
      })));
      return [y >= lowest, y + height <= 792];
    }, route).toEqual([true, true]);
    await panel.locator('.panel-top .close').click();
    await expect(panel).toHaveCount(0);
    await say(page);
  }
});

test('on a phone a panel closed under a message flies from where it stands', async ({ page }) => {
  const { panel, rect } = await panelOpen(page, { width: 390, height: 844 }, '/#/settings/ai');
  await say(page, 'The collection was renamed');
  await expect(message(page)).toBeVisible();
  const { y } = await rect();
  // Read as the panel starts to leave, before a frame is drawn.
  await panel.evaluate((el) => {
    new MutationObserver((_, watch) => {
      if (!el.classList.contains('leaving')) return;
      watch.disconnect();
      window.leftFrom = el.getBoundingClientRect().top;
    }).observe(el, { attributeFilter: ['class'] });
  });
  await panel.locator('.panel-top .close').click();
  await expect.poll(() => page.evaluate(() => window.leftFrom)).toBeDefined();
  expect(await page.evaluate(() => window.leftFrom)).toBeCloseTo(y, 0);
});

test('on a phone what is in a panel stays put as a message comes and goes', async ({ page }) => {
  const { panel, rect } = await panelOpen(page, { width: 390, height: 844 }, '/#/settings/ai');
  const close = panel.locator('.panel-top .close');
  await rect();
  const before = await close.boundingBox();
  await say(page, 'The collection was renamed');
  const said = page.locator('.toast:not(.leaving)');
  await expect(said).toBeVisible();
  await rect();
  expect(await close.boundingBox()).toEqual(before);
  const box = await said.boundingBox();
  expect(box.y + box.height).toBeLessThanOrEqual((await rect()).y);
  await say(page);
  await expect(said).toHaveCount(0);
  await rect();
  expect(await close.boundingBox()).toEqual(before);
});
