// The password of a locked PDF, typed on its note in the Library.
const { test, expect } = require('./support/fixtures');
const { ready } = require('./support/helpers');

test.use({ standinFlags: ['-household'], ownStandin: true });

const note = (page) => page.locator('.l-note-paper');
// Review has a field of the same name, so only the note's counts.
const field = (page) => page.locator('.l-note').getByLabel('Password of this file');
const refusal = (page) => note(page).getByRole('alert');
const button = (page, name) => note(page).getByRole('button', { name, exact: true });
const get = (page, path) => page.evaluate(async (p) => (await window.appModule('api.js')).api.get(p), path);
const locked = async (page) => (await get(page, '/api/documents?status=needs')).documents.filter((d) => d.cause === 'locked');

// Locked papers have to wait already as the desk is drawn, the newest in front.
async function lockedWait(page, standin, count) {
  await page.goto('/#/trash');
  await standin.control('/mail', { files: Array(count).fill('locked') });
  await expect.poll(async () => (await locked(page)).length).toBe(count);
}

async function read(page) {
  await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
  await ready(page);
}

// The server's part: what each password sent is answered with, the last one over again.
async function answers(page, ...results) {
  const sent = [];
  await page.route('**/api/documents/*/unlock', async (route) => {
    sent.push(route.request().postDataJSON().password);
    const result = results[Math.min(sent.length, results.length) - 1];
    const id = Number(new URL(route.request().url()).pathname.split('/').at(-2));
    await route.fulfill({ json: typeof result === 'function' ? await result(id) : result });
  });
  return sent;
}

const nothing = (left) => ({ unlocked: false, opened: [], left, stuck: 0, this_stuck: false });

const selected = (page) => field(page).evaluate((el) => el === document.activeElement && el.value.slice(el.selectionStart, el.selectionEnd));

async function open(page) {
  await page.goto('/#/library');
  await expect(field(page)).toBeVisible();
  await read(page);
}

test('what is typed is dropped without a question on leaving, and is nowhere afterwards', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  await open(page);
  const kept = () => page.evaluate(() => [location.href, JSON.stringify(localStorage), JSON.stringify(sessionStorage),
    document.documentElement.outerHTML, ...[...document.querySelectorAll('input')].map((i) => i.value)].join('\n'));

  await field(page).fill('heron');
  await button(page, 'Not now').click();
  await expect(field(page)).toHaveCount(0);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(await kept()).not.toContain('heron');

  await page.reload();
  await expect(field(page)).toBeVisible();
  await read(page);
  await field(page).fill('heron');
  await page.getByRole('link', { name: 'Activity' }).first().click();
  await expect(field(page)).toHaveCount(0);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.goBack();
  await expect(field(page)).toHaveValue('');
  expect(await kept()).not.toContain('heron');
});

test('Enter sends what is typed once, however long it is held, and nothing for an empty field', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  const sent = await answers(page, nothing(1));
  await open(page);

  await button(page, 'Unlock').click();
  await expect(field(page)).toBeFocused();
  await field(page).press('Enter');
  await field(page).fill(' heron ');
  await page.keyboard.down('Enter');
  await expect(refusal(page)).toHaveText('That isn’t its password.');
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  await read(page);
  expect(sent).toEqual([' heron ']);
  expect(await page.evaluate(() => location.href + JSON.stringify(localStorage) + JSON.stringify(sessionStorage))).not.toContain('heron');
});

test('a wrong password stays, selected, to be typed over', async ({ page, standin }) => {
  await lockedWait(page, standin, 3);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await answers(page, async () => { await held; return nothing(3); }, async (id) => {
    const other = (await locked(page)).find((d) => d.id !== id).id;
    await page.evaluate(async (n) => (await window.appModule('api.js')).api.post(`/api/documents/${n}/trash`), other);
    return { ...nothing(2), opened: [other] };
  });
  await open(page);
  await expect(note(page)).toContainText('the 2 other locked papers');

  await field(page).fill('tide');
  await button(page, 'Unlock').click();
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(button(page, 'Unlock')).toHaveAttribute('data-waiting', '');
  release();
  await expect(refusal(page)).toHaveText('It opens none of them.');
  await expect(field(page)).toHaveAttribute('aria-invalid', 'true');
  expect(await selected(page)).toBe('tide');

  await field(page).pressSequentially('heron');
  await expect(refusal(page)).toHaveCount(0);
  await expect(field(page)).not.toHaveAttribute('aria-invalid');

  await read(page);
  await field(page).press('Enter');
  await expect(refusal(page)).toHaveText('Not this one’s, but it opened 1 other.');
  // The count is drawn anew, around the same field.
  await expect(note(page)).toContainText('It has another password. Archive tries it on the other locked paper');
  await expect(field(page)).toHaveValue('heron');
  expect(await selected(page)).toBe('heron');
});

test('a password half typed outlives an arrival', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  await open(page);
  await field(page).pressSequentially('her');
  const before = await page.locator('.l-note-foot span').textContent();
  await standin.control('/mail', { files: ['locked'] });
  await expect.poll(async () => (await locked(page)).length).toBe(2);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] })));
  await expect(page.locator('.l-note-foot span')).not.toHaveText(before);
  await expect(field(page)).toHaveValue('her');
  await expect(field(page)).toBeFocused();
});

// Has the desk read again what waits, as it does after an upload or a move to the Trash.
const reread = (page) => page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] })));

test('how many others are locked follows what waits, around a refusal and what is selected', async ({ page, standin }) => {
  await lockedWait(page, standin, 2);
  await answers(page, nothing(2));
  await open(page);
  await expect(note(page)).toContainText('on the other locked paper,');
  await field(page).fill('tide');
  await field(page).press('Enter');
  await expect(refusal(page)).toHaveText('It opens none of them.');
  await read(page);
  await field(page).evaluate((el) => el.setSelectionRange(1, 3));
  const stands = async () => {
    await expect(refusal(page)).toHaveText('It opens none of them.');
    await expect(field(page)).toHaveValue('tide');
    expect(await selected(page)).toBe('id');
  };
  const front = Number(await page.locator('.l-desk-asked').getAttribute('data-id'));
  const other = (await locked(page)).find((d) => d.id !== front).id;
  const post = (act) => page.evaluate(async (path) => (await window.appModule('api.js')).api.post(path), `/api/documents/${other}/${act}`);

  await standin.control('/mail', { files: ['locked'] });
  await expect.poll(async () => (await locked(page)).length).toBe(3);
  await reread(page);
  await expect(note(page)).toContainText('on the 2 other locked papers,');
  await stands();

  await post('trash');
  await reread(page);
  await expect(note(page)).toContainText('on the other locked paper,');
  await stands();

  await post('restore');
  await reread(page);
  await expect(note(page)).toContainText('on the 2 other locked papers,');
  await stands();
});

test('another paper unlocked and back with a question between two reads is no longer counted', async ({ page, standin }) => {
  await lockedWait(page, standin, 2);
  await open(page);
  await expect(note(page)).toContainText('on the other locked paper,');
  const front = Number(await page.locator('.l-desk-asked').getAttribute('data-id'));
  await page.route('**/api/arrivals*', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const d of json.needs_look) if (d.id !== front) d.cause = 'doubt';
    await route.fulfill({ response, json });
  });
  await reread(page);
  await expect(note(page)).toContainText('Archive takes it off, and keeps it');
});

test('beside the large paper the field keeps the keyboard, and the paper stays up once it opens', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  const [paper] = await locked(page);
  let opened = false;
  let looks = 0;
  await answers(page, nothing(1), () => {
    opened = true;
    return { ...nothing(0), unlocked: true, opened: [paper.id] };
  });
  // Once opened it is being read at the first look, and read at the next.
  await page.route(new RegExp(`/api/documents/${paper.id}$`), async (route) => {
    const response = await route.fetch();
    const doc = await response.json();
    if (!opened) return route.fulfill({ response });
    const reading = ++looks === 1;
    return route.fulfill({ json: { ...doc, cause: undefined, status: reading ? 'processing' : 'ready', title: reading ? doc.title : 'Opened letter' } });
  });
  await page.goto(`/#/library?paper=${paper.id}`);
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Password of this file')).toBeVisible();
  await read(page);

  await field(page).fill('tide');
  const again = page.waitForResponse((r) => r.url().endsWith(`/api/documents/${paper.id}`));
  await field(page).press('Enter');
  await expect(refusal(page)).toHaveText('That isn’t its password.');
  await again;
  await read(page);
  expect(await selected(page)).toBe('tide');

  await field(page).pressSequentially('heron');
  await field(page).press('Enter');
  await expect(page.locator('.toasts').getByText('Unlocked. Archive is reading it.')).toBeVisible();
  await expect(dialog.getByLabel('Password of this file')).toHaveCount(0);
  await expect(dialog).toBeFocused();
  await expect(dialog.getByRole('heading', { name: 'Opened letter' })).toBeVisible();
});

test('on the desk the opened paper leaves and the next one is asked about', async ({ page, standin }) => {
  await lockedWait(page, standin, 2);
  await answers(page, async (id) => {
    await page.evaluate(async (n) => (await window.appModule('api.js')).api.post(`/api/documents/${n}/trash`), id);
    return { ...nothing(1), unlocked: true, opened: [id] };
  });
  await open(page);
  const front = await page.locator('.l-desk-asked').getAttribute('data-id');
  // The sheet on its way to its folder is a copy, straight under the body.
  await page.evaluate(() => {
    window.flown = [];
    new MutationObserver((list) => {
      for (const el of list.flatMap((m) => [...m.addedNodes])) if (el.matches?.('.l-desk-page')) window.flown.push(Boolean(el.querySelector('.l-desk-lock')));
    }).observe(document.body, { childList: true });
  });
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect(page.locator('.toasts').getByText('Unlocked. The other one has another password.')).toBeVisible();
  await expect(page.locator('.l-desk-asked')).not.toHaveAttribute('data-id', front);
  await expect(note(page)).toContainText('It has another password. Type it,');
  await expect(field(page)).toHaveValue('');
  // No padlock on the one that is open; the next one is still locked.
  expect(await page.evaluate(() => window.flown)).toEqual([false]);
  await expect(page.locator('.l-desk-asked .l-desk-lock')).toBeVisible();
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('the large paper says it is locked, and offers no field', async ({ page, standin }) => {
    await standin.control('/mail', { files: ['locked'] });
    await page.goto('/#/library');
    await expect.poll(async () => (await locked(page)).length).toBe(1);
    const [paper] = await locked(page);
    await page.goto(`/#/library?paper=${paper.id}`);
    await expect(page.getByRole('dialog')).toContainText('Locked with a password');
    await expect(page.getByRole('dialog')).not.toContainText('Needs a look');
    await expect(field(page)).toHaveCount(0);
  });
});
