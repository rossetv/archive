// The notes of what changed on the desk: what each offers, and what pressing it does.
const { test, expect } = require('./support/fixtures');
const { connectClaude } = require('./support/claude');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, ready } = require('./support/helpers');

const at = (minute) => `2026-01-05T12:${String(minute).padStart(2, '0')}:00Z`;
const change = (id, minute, more) => ({ id, at: at(minute), what: `Renamed tag ‘${id}’`, documents: 0, who: 'Alex', maker: 1, undo: `/api/changes/${id}/undo`, claude: false, ...more });
// A line of the desk as the server sends it: its newest changes, and what holds for all of it.
const line = (changes, more) => ({ changes, total: changes.length, undone: changes.filter((c) => c.undone).length, first: { id: changes.at(-1).id, at: changes.at(-1).at }, ...more });
const lines = (list) => list.map((c) => (c.changes ? c : line([c])));

// Activity as `server.changed` has it, which a test may change between two reads.
async function desk(page, changed, entries = []) {
  const server = { changed, lately: { entries, more: false, changes: true } };
  await page.route('**/api/activity**', (route) => route.fulfill({ json: {
    processing: [], needs_look: [], processing_total: 0, needs_look_total: 0, held: [], warnings: [], rules_need: [], came: [], new: false,
    lately: server.lately, changed: lines(server.changed),
  } }));
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
  return server;
}

const note = (page, what) => page.locator('.dk-notes .dk-note', { hasText: what });
const said = (page, text) => page.locator('.toasts .msg').filter({ hasText: text });

// Opens what `first` names and presses the others the moment they are there, as a second click or tap would. Gives
// what each then says of being at work.
const pressedAtOnce = (page, first, others) => page.evaluate(([first, others]) => new Promise((done) => {
  new MutationObserver((_, seen) => {
    const found = others.map((s) => document.querySelector(s));
    if (!found.every(Boolean)) return;
    seen.disconnect();
    setTimeout(() => done(found.map((el) => { el.click(); return el.getAttribute('aria-busy'); })));
  }).observe(document.body, { childList: true, subtree: true });
  if (first.startsWith('#')) location.hash = first;
  else document.querySelector(first).click();
}), [first, others]);

// What others did before on a shared Archive would be told on the same note.
test.describe('on an Archive of its own', () => {
  test.use({ ownStandin: true });

  test('a change by Claude is undone on its note, which then says so and keeps the keyboard', async ({ page, standin }) => {
    const { id, title } = await addDocument(page, standin);
    const claude = await connectClaude(page);
    await claude('move_to_trash', { id });
    await page.goto('/#/activity');
    const trashed = note(page, `Moved ‘${title}’ to Trash`);
    await expect(trashed).toContainText('Claude');
    await ready(page);
    await trashed.getByRole('button', { name: 'Undo' }).focus();
    await page.keyboard.press('Enter');
    await expect(said(page, 'Brought back 1 document from Trash')).toBeVisible();
    await expect(trashed.getByText('Undone')).toBeFocused();
    await expect(trashed.getByRole('button')).toHaveCount(0);
    expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
  });
});

test('an undo answered late keeps the button busy, and cannot be sent twice', async ({ page }) => {
  let answer;
  const held = new Promise((done) => { answer = done; });
  let sent = 0;
  await page.route('**/api/changes/c1/undo', async (route) => {
    sent++;
    await held;
    await route.fulfill({ json: { message: 'Brought it back' } });
  });
  const server = await desk(page, [change('c1', 0)]);
  const undo = note(page, 'c1').getByRole('button', { name: 'Undo' });
  await ready(page);
  await undo.click();
  await expect(undo).toHaveAttribute('aria-busy', 'true');
  await undo.click({ force: true });
  server.changed = [change('c1', 0, { undone: true, undo: undefined })];
  answer();
  await expect(said(page, 'Brought it back')).toBeVisible();
  await expect(note(page, 'c1')).toContainText('Undone');
  expect(sent).toBe(1);
});

test('a refused undo says why on the note in the button’s place, a lost one keeps the button', async ({ page, expectError }) => {
  expectError(409, '/api/changes/c1/undo');
  expectError(0, '/api/changes/c2/undo');
  await page.route('**/api/changes/c1/undo', (route) => route.fulfill({ status: 409, json: { error: 'Undo the later change to “Circle” first' } }));
  let lost = true;
  await page.route('**/api/changes/c2/undo', (route) => (lost ? route.abort() : route.fulfill({ json: { message: 'Brought it back' } })));
  await desk(page, [change('c1', 30), change('c2', 0)]);
  const first = note(page, 'c1');
  await ready(page);
  await first.getByRole('button', { name: 'Undo' }).focus();
  await page.keyboard.press('Enter');
  await expect(first.getByText('Undo the later change to “Circle” first')).toBeFocused();
  await expect(first.getByRole('button')).toHaveCount(0);

  const second = note(page, 'c2');
  await second.getByRole('button', { name: 'Undo' }).click();
  await expect(second.locator('.dk-gone')).toContainText('reach');
  lost = false;
  await second.getByRole('button', { name: 'Undo' }).click();
  // The failure still being read hides it, so it is only looked for.
  await expect(said(page, 'Brought it back')).toBeAttached();
  // What was refused may go through now that another has.
  await expect(first.getByRole('button', { name: 'Undo' })).toBeVisible();
});

test('an undo that deletes asks first, saying what, and only Delete sends it', async ({ page, expectError }) => {
  expectError(409, '/api/changes/c1/undo');
  expectError(409, '/api/changes/c1/undo');
  const sent = [];
  let server;
  await page.route('**/api/changes/c1/undo', (route) => {
    sent.push(route.request().postDataJSON());
    if (!sent.at(-1).confirm) return route.fulfill({ status: 409, json: { error: 'It deletes values', impact: { documents: 13, in_trash: 1, samples: ['A day at the museum', '<b>Car hire</b>'], values: 0 } } });
    server.changed = [change('c1', 0, { what: 'Added the attribute ‘Trip’', undone: true, undo: undefined })];
    return route.fulfill({ json: { message: 'Deleted the attribute ‘Trip’' } });
  });
  server = await desk(page, [change('c1', 0, { what: 'Added the attribute ‘Trip’' })]);
  const undo = note(page, 'Trip').getByRole('button', { name: 'Undo' });
  const dialog = page.getByRole('dialog', { name: 'Undo and delete?' });
  await ready(page);
  await undo.click();
  await expect(dialog).toContainText('14 documents, 1 of them in Trash, will lose');
  await expect(dialog).toContainText('A day at the museum');
  await expect(dialog).toContainText('<b>Car hire</b>');
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await noSidewaysScroll(page);
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  expect(sent).toEqual([{}]);

  await undo.click();
  await dialog.getByRole('button', { name: 'Delete' }).click();
  await expect(said(page, 'Deleted the attribute ‘Trip’')).toBeVisible();
  await expect(note(page, 'Trip')).toContainText('Undone');
  expect(sent).toEqual([{}, {}, { confirm: true }]);
});

const run = (more) => change('r12', 0, { what: 'Filed again by the instruction “Money”', run: 12, documents: 64, undo: '/api/reprocess/12/undo',
  again: [{ id: 12, do: 'carry_on', name: 'Money', rest: '$0.20', known: true }], ...more });

test('a run offers carrying on at its price, what it changed, and its undo', async ({ page }) => {
  const carried = [];
  await page.route('**/api/reprocess/12/carry-on', (route) => { carried.push(route.request().postDataJSON()); return route.fulfill({ json: {} }); });
  await page.route('**/api/reprocess', (route) => route.fulfill({ json: { runs: [{ id: 12, state: 'stopped', documents: 71, done: 71, together: [], can: ['undo', 'carry_on'] }] } }));
  await page.route('**/api/reprocess/12/changes**', (route) => route.fulfill({ json: { changed: 64, next: '', unseen: false, documents: [
    { id: 1, title: 'Electricity bill', changes: [{ detail: 'Collection', before: 'Household', after: 'Money' }] },
    { id: 2, title: '<img src=x>', changes: [{ detail: 'Tags', before: '', after: 'money' }] },
  ] } }));
  let undone = 0;
  await page.route('**/api/reprocess/12/undo', (route) => { undone++; return route.fulfill({ json: { count: 64, skipped: [], unseen: false } }); });
  await desk(page, [run()]);
  const on = note(page, 'Money');
  await expect(on).toContainText('Stopped');
  await expect(on.getByRole('button')).toHaveText(['Carry on · about $0.20', 'See changes', 'Undo']);

  await ready(page);
  const carryOn = on.getByRole('button', { name: /^Carry on/ });
  await carryOn.focus();
  await page.keyboard.down('Enter');
  await expect(said(page, 'Carrying on. Follow it in Filing')).toBeVisible();
  // Held down, the key repeats on the button the keyboard came back to, and must not pay for another go.
  await expect(carryOn).toBeFocused();
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');

  const see = on.getByRole('button', { name: 'See what changed' });
  await see.focus();
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'What changed' });
  await expect(dialog).toContainText('64 of 71 changed. Stopped');
  await expect(dialog.getByRole('link', { name: 'Electricity bill' })).toHaveAttribute('href', '#/doc/1');
  await expect(dialog.getByRole('link', { name: '<img src=x>' })).toBeVisible();
  await expect(dialog.locator('li', { hasText: 'Tags' })).toContainText('Nothing');
  await noSidewaysScroll(page);
  await page.keyboard.press('Escape');
  await expect(see).toBeFocused();

  await see.click();
  await dialog.getByRole('button', { name: 'Undo all' }).click();
  await expect(said(page, 'Put back 64 documents')).toBeVisible();
  expect(undone).toBe(1);
  expect(carried).toEqual([{ rest: '$0.20' }]);
});

test('a run with two things to take up keeps all of its note on a low desk, which does not move', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const again = [{ id: 12, do: 'carry_on', name: 'Money', rest: '$0.20', known: true }, { id: 12, do: 'retry', name: 'Money', rest: '$0.03', known: true }];
  await desk(page, [run({ again, who: 'Alex Rivera' }), change('c3', 0, { maker: 2 }), change('c2', 0, { maker: 3 }), change('c1', 0, { maker: 4 })]);
  const undo = note(page, 'Money').getByRole('button', { name: /^Undo/ });
  await undo.focus();
  const wood = page.locator('.dk-top');
  const [button, box] = [await undo.boundingBox(), await wood.boundingBox()];
  expect(button.y + button.height).toBeLessThanOrEqual(box.y + box.height);
  expect(await wood.evaluate((el) => el.scrollTop)).toBe(0);
});

test('changes made together are one stack, which says what waits inside and opens in the list', async ({ page }) => {
  // A long line comes cut, with a run older than the rest, and says how many it holds.
  const rules = [change('c4', 9, { rule: 'sender' }), change('c3', 8, { rule: 'type', undone: true, undo: undefined }), run({ at: at(7) })];
  await desk(page, [
    line(rules, { total: 40, undone: 2, first: { id: 'c0', at: at(1) } }),
    change('o1', 0, { what: 'Turned off ‘Due’', claude: true, who: undefined, maker: 0, undo: undefined, replaced: true }),
  ]);
  const stacked = note(page, '40 changes in Settings');
  await expect(stacked).toContainText('Stopped');
  await expect(stacked).toContainText('2 undone');
  await expect(stacked.getByRole('button')).toHaveText(['Show 40']);
  // The server leaves a name out, and nothing is put in its place.
  const other = note(page, 'Turned off');
  await expect(other.locator('.dk-by')).toContainText('Claude');
  await expect(other.locator('.dk-by')).not.toContainText('for');
  await expect(other).toContainText('Changed since');
  await expect(other.getByRole('button')).toHaveCount(0);
  await noSidewaysScroll(page);
  await stacked.getByRole('button', { name: 'Show 40' }).click();
  await expect.poll(() => page.evaluate(() => location.hash)).toBe('#/activity/lately');
});

test('a group that runs past midnight is opened whole from its note on the desk', async ({ page }) => {
  const night = (id, day, hour, minute) => change(id, 0, { at: new Date(2026, 0, day, hour, minute).toISOString() });
  const changes = [night('c3', 6, 0, 3), night('c2', 6, 0, 2), night('c1', 5, 23, 58)];
  await desk(page, [line(changes)], changes.map((c) => ({ at: c.at, change: c })));
  await ready(page);
  await note(page, '3 changes in Settings').getByRole('button', { name: /^Show 3/ }).click();
  await expect(page.locator('.of-lately [data-change="c2"]')).toBeVisible();
  await expect(page.locator('.of-lately [data-change="c1"]')).toBeVisible();
});

test('what a change is called stays text, and somebody who may not see changes gets no notes', async ({ page }) => {
  const server = await desk(page, [change('c1', 0, { what: '<img src=x onerror=alert(1)> ‘Acme’', who: '<b>Alex</b>' })]);
  await expect(note(page, '<img src=x')).toContainText('<b>Alex</b>');
  await expect(page.locator('.dk-notes img')).toHaveCount(0);
  server.changed = [];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page.getByText('Nothing has been changed yet.')).toBeVisible();
  server.lately = { entries: [], more: false, changes: false };
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page.locator('.dk-notes')).toHaveCount(0);
});

test('a press that follows at once on opening the list or a group neither undoes nor carries on', async ({ page }) => {
  let sent = 0;
  await page.route(/\/api\/(changes\/\w+\/undo|reprocess\/12\/carry-on)$/, (route) => { sent++; return route.fulfill({ json: {} }); });
  const entries = [run({ at: at(30), maker: 2 }), change('c2', 1), change('c1', 0)].map((c) => ({ at: c.at, change: c }));
  await desk(page, [], entries);
  expect(await pressedAtOnce(page, '#/activity/lately', ['.of-lately [data-act="carry_on-12"]', '.of-lately [data-change="r12"] [data-act="undo"]'])).toEqual([null, null]);
  expect(await pressedAtOnce(page, '.of-lately button.chg-line', ['.of-lately [data-change="c2"] [data-act="undo"]'])).toEqual([null]);
  expect(sent).toBe(0);
  await ready(page);
  await page.locator('.of-lately [data-change="c2"]').getByRole('button', { name: 'Undo' }).click();
  await expect.poll(() => sent).toBe(1);
});

test('a press that follows at once on "Show older" does not undo what that brought', async ({ page }) => {
  await page.route('**/api/changes/c1/undo', (route) => route.fulfill({ json: {} }));
  const server = await desk(page, []);
  await page.goto('/#/activity/lately');
  server.lately = { entries: [], more: true, changes: true };
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page.getByRole('button', { name: 'Show older' })).toBeVisible();
  await ready(page);
  server.lately = { entries: [{ at: at(0), change: change('c1', 0) }], more: false, changes: true };
  expect(await pressedAtOnce(page, '.of-lately .dk-older', ['.of-lately [data-change="c1"] [data-act="undo"]'])).toEqual([null]);
});

test('a press as a new change pushes the notes along does not undo the one that came under it', async ({ page }) => {
  await page.route('**/api/changes/*/undo', (route) => route.fulfill({ json: {} }));
  const server = await desk(page, [change('c1', 0)]);
  await ready(page);
  server.changed = [change('c2', 30, { maker: 2 }), change('c1', 0)];
  const busy = await page.evaluate(async () => {
    const { load } = await window.appModule('activity.js');
    await load();
    const button = document.querySelector('.dk-notes [data-change="c2"] [data-act="undo"]');
    button.click();
    return button.getAttribute('aria-busy');
  });
  expect(busy).toBeNull();
});

test('a press as something new arrives in "Everything lately" does not undo the one that came under it', async ({ page }) => {
  await page.route('**/api/changes/*/undo', (route) => route.fulfill({ json: {} }));
  const entry = (c) => ({ at: c.at, change: c });
  const server = await desk(page, [], [entry(change('c1', 0))]);
  await page.goto('/#/activity/lately');
  await expect(page.locator('.of-lately [data-change="c1"]')).toBeVisible();
  await ready(page);
  server.lately = { ...server.lately, entries: [entry(change('c2', 30, { maker: 2 })), entry(change('c1', 0))] };
  const busy = await page.evaluate(async () => {
    const { load } = await window.appModule('activity.js');
    await load();
    const button = document.querySelector('.of-lately [data-change="c2"] [data-act="undo"]');
    button.click();
    return button.getAttribute('aria-busy');
  });
  expect(busy).toBeNull();
});
