// The notes of what changed on the desk: what each offers, and what pressing it does.
const { test, expect } = require('./support/fixtures');
const { connectClaude } = require('./support/claude');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, ready } = require('./support/helpers');
const { kind, startStandin } = require('./support/standin');

const at = (minute) => `2026-01-05T12:${String(minute).padStart(2, '0')}:00Z`;
// A line as the server sends it, of one change unless told.
const line = (id, minute, more) => ({ id, first: id, at: at(minute), from: at(minute), what: `Renamed tag ‘${id}’`, tally: '', documents: 0, who: 'Alex', maker: 1,
  claude: false, trash: false, changes: 1, taken_back: 0, undone: false, see: false, undo: `/api/changes/${id}/undo`, ...more });
const entry = (c) => ({ at: c.at, line: c });

// Activity as `server.changed` has it, which a test may change between two reads.
async function desk(page, changed, entries = []) {
  const server = { changed, lately: { entries, more: false, changes: true } };
  await page.route('**/api/activity**', (route) => route.fulfill({ json: {
    processing: [], needs_look: [], processing_total: 0, needs_look_total: 0, held: [], warnings: [], rules_need: [], came: [], new: false,
    lately: server.lately, changed: server.changed,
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
    const trashed = note(page, `Claude moved ‘${title}’ to Trash`);
    await expect(trashed).toBeVisible();
    await ready(page);
    await trashed.getByRole('button', { name: 'Undo' }).focus();
    await page.keyboard.press('Enter');
    await expect(said(page, 'Brought back 1 document from Trash')).toBeVisible();
    await expect(trashed.getByText('Undone')).toBeFocused();
    await expect(trashed.getByRole('button')).toHaveCount(0);
    expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
  });

  test('a rule saved several times is one note, which shows it before and after once and each save when asked', async ({ page, standin }) => {
    const rule = async () => (await (await page.request.get('/api/attributes')).json()).attributes.find((a) => a.key === 'sender').rule;
    const before = await rule();
    const saves = ['Whoever wrote the letter.', 'The firm named at the head.', 'Company printed on top, never a clerk.'];
    for (const text of saves) {
      const res = await page.request.patch('/api/attributes/sender', { headers: { 'X-Archive': '1', Origin: standin.url }, data: { rule: text } });
      expect(res.ok(), await res.text()).toBe(true);
    }
    await page.goto('/#/activity');
    const pile = page.locator('.dk-notes .dk-pack');
    await expect(pile.locator('.what')).toHaveText('Reworded the rule of ‘Sender’');
    await expect(pile.locator('.dk-by')).toContainText('3 saves');
    await expect(pile.getByRole('button')).toHaveText(['See changes']);
    await ready(page);
    await pile.getByRole('button', { name: 'See what changed' }).click();

    const sheet = page.locator('.dk-linesheet');
    await expect(sheet.locator('.dk-two')).toHaveCount(1);
    await expect(sheet.locator('.dk-two > :first-child')).toContainText(before);
    await expect(sheet.locator('.dk-two > :last-child')).toContainText(saves[2]);
    await expect(sheet.locator('.dk-does')).toHaveText(/before \d\d:\d\d\./);
    const steps = sheet.locator('.dk-saves li');
    await expect(steps.first()).toBeHidden();
    await sheet.getByText('Each of the 3 saves').click();
    await expect(steps).toHaveCount(3);
    await expect(steps.first()).toBeVisible();
    // Only the newest that stands can go by itself.
    await expect(sheet.getByRole('button', { name: /^Undo the save/ })).toHaveCount(1);
    await noSidewaysScroll(page);
    await steps.first().getByRole('button', { name: /^Undo the save/ }).click();
    await expect(steps.first()).toContainText('Undone');
    await expect(steps.nth(1).getByRole('button', { name: /^Undo the save/ })).toBeVisible();
    await expect(sheet.locator('.dk-two > :last-child')).toContainText(saves[1]);
    expect(await rule()).toBe(saves[1]);

    // The one at the foot goes back to before the first save, and leaves nothing to look at.
    await sheet.getByRole('button', { name: /^Undo: Reworded/ }).click();
    await expect(sheet).toHaveCount(0);
    await expect(page.locator('.dk-notes .dk-note')).toContainText('Undone');
    expect(await rule()).toBe(before);
  });
});

// The household Activity is looked at with: its changes were made at times of their own, minutes apart.
const atTheDesk = test.extend({
  standin: [async ({}, use) => {
    const standin = await startStandin(kind(['-desk']));
    await use(standin);
    await standin.stop();
  }, { timeout: 120_000 }],
});

atTheDesk('changes of a few minutes are one note with one sentence, at the time of the latest', async ({ page }) => {
  const { lately } = await (await page.request.get('/api/activity?show=changes')).json();
  const mine = lately.entries.map((e) => e.line).find((l) => !l.claude && !l.run && l.changes === 4);
  expect(Date.parse(mine.at) - Date.parse(mine.from)).toBe(7 * 60_000);
  await page.goto('/#/activity/lately');
  const clock = (iso) => page.evaluate((i) => new Date(i).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' }), iso);
  const [first, latest] = [await clock(mine.from), await clock(mine.at)];
  const line = page.locator(`.of-lately [data-change="${mine.id}"]`);
  const sentence = 'Added the attribute ‘Warranty’, and 3 more changes';
  await expect(line.locator('.what')).toHaveText(sentence);
  await expect(line.locator('.dk-by')).toContainText(latest);
  await expect(line.locator('.dk-by')).not.toContainText(first);
  await ready(page);
  await line.getByRole('button', { name: 'See what changed' }).click();
  const sheet = page.locator('.dk-linesheet');
  await expect(sheet.getByRole('heading', { level: 2 })).toHaveText(sentence);
  await expect(sheet.locator('.dk-why')).toContainText(`${first} to ${latest}`);
  await expect(sheet.locator('.dk-changes>li')).toHaveCount(4);
  await expect(sheet.getByRole('button', { name: `Undo: ${sentence}` })).toHaveText('Undo all 4');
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
  const server = await desk(page, [line('c1', 0)]);
  const undo = note(page, 'c1').getByRole('button', { name: 'Undo' });
  await ready(page);
  await undo.click();
  await expect(undo).toHaveAttribute('aria-busy', 'true');
  await undo.click({ force: true });
  server.changed = [line('c1', 0, { undone: true, taken_back: 1, undo: '' })];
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
  await desk(page, [line('c1', 30), line('c2', 0)]);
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
    server.changed = [line('c1', 0, { what: 'Added the attribute ‘Trip’', undone: true, taken_back: 1, undo: '' })];
    return route.fulfill({ json: { message: 'Deleted the attribute ‘Trip’' } });
  });
  server = await desk(page, [line('c1', 0, { what: 'Added the attribute ‘Trip’' })]);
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

const run = (more) => line('r12', 0, { what: 'Filed again by the instruction “Money”', tally: '64 papers', run: 12, documents: 64, undo: '/api/reprocess/12/undo',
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
  await desk(page, [run({ again, who: 'Alex Rivera' }), line('c3', 0, { maker: 2 }), line('c2', 0, { maker: 3 }), line('c1', 0, { maker: 4 })]);
  const undo = note(page, 'Money').getByRole('button', { name: /^Undo/ });
  await undo.focus();
  const wood = page.locator('.dk-top');
  const [button, box] = [await undo.boundingBox(), await wood.boundingBox()];
  expect(button.y + button.height).toBeLessThanOrEqual(box.y + box.height);
  expect(await wood.evaluate((el) => el.scrollTop)).toBe(0);
});

test('a note of several changes is a pile that says what came of them, with no Undo of its own', async ({ page }) => {
  await desk(page, [
    line('c4', 9, { first: 'c0', what: 'Rewrote the rules of 3 attributes', tally: '28 saves', changes: 28, taken_back: 4, see: true, undo: '' }),
    line('o1', 0, { what: 'Claude turned off ‘Due’', claude: true, who: undefined, maker: 0, undo: '', replaced: true }),
  ]);
  const pile = page.locator('.dk-notes .dk-pack', { hasText: 'Rewrote' });
  await expect(pile.locator('.dk-by')).toContainText('28 saves · 4 undone');
  await expect(pile.getByRole('button')).toHaveText(['See changes']);
  // The server leaves a name out, and nothing is put in its place.
  const other = note(page, 'turned off');
  await expect(other.locator('.dk-by')).toContainText('Claude');
  await expect(other.locator('.dk-by')).not.toContainText('for');
  await expect(other).toContainText('Changed since');
  await expect(other.getByRole('button')).toHaveCount(0);
  await expect(page.locator('.dk-notes .dk-pack')).toHaveCount(1);
  await noSidewaysScroll(page);
});

test('the sheet names the day at both ends of a line past midnight, and says once why it stays', async ({ page }) => {
  await page.goto('/');
  const [from, to] = await page.evaluate(() => [[-1, 23, 55], [0, 0, 10]].map(([days, hours, minutes]) => {
    const at = new Date();
    at.setDate(at.getDate() + days);
    at.setHours(hours, minutes, 0, 0);
    return at.toISOString();
  }));
  const late = line('n2', 0, { first: 'n1', from, at: to, what: 'Renamed tag ‘a’ to ‘c’', undo: '', see: true });
  await page.route('**/api/changes/n2/n1', (route) => route.fulfill({ json: { ...late, stays: 'Changed again later',
    changes: [{ id: 'n2', what: late.what, undo: '', undone: false, why: 'Changed again later' }] } }));
  await desk(page, [late]);
  await ready(page);
  await note(page, late.what).getByRole('button', { name: 'See what changed' }).click();
  const sheet = page.locator('.dk-linesheet');
  await expect(sheet.locator('.dk-why')).toContainText('Yesterday, 23:55 to today, 00:10');
  await expect(sheet.getByText('Changed again later')).toHaveCount(1);
  await expect(sheet.locator('.dk-does')).toHaveText('Changed again later');
});

test('“All changes” beside the notes opens the list with Changes chosen', async ({ page }) => {
  await desk(page, [line('c1', 0)], [entry(line('c1', 0))]);
  await ready(page);
  await page.getByRole('button', { name: 'All changes' }).click();
  await expect(page.locator('.of-lately').getByRole('button', { name: 'Changes', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.of-lately [data-change="c1"]')).toBeVisible();
});

test('what a change is called stays text, and somebody who may not see changes gets no notes', async ({ page }) => {
  const server = await desk(page, [line('c1', 0, { what: '<img src=x onerror=alert(1)> ‘Acme’', who: '<b>Alex</b>' })]);
  await expect(note(page, '<img src=x')).toContainText('<b>Alex</b>');
  await expect(page.locator('.dk-notes img')).toHaveCount(0);
  server.changed = [];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page.getByText('Nothing has been changed yet.')).toBeVisible();
  server.lately = { entries: [], more: false, changes: false };
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page.locator('.dk-notes')).toHaveCount(0);
});

test('a press that follows at once on opening the list neither undoes nor carries on', async ({ page }) => {
  let sent = 0;
  await page.route(/\/api\/(changes\/\w+\/undo|reprocess\/12\/carry-on)$/, (route) => { sent++; return route.fulfill({ json: {} }); });
  const entries = [run({ at: at(30), maker: 2 }), line('c2', 1), line('c1', 0)].map(entry);
  await desk(page, [], entries);
  expect(await pressedAtOnce(page, '#/activity/lately', ['.of-lately [data-act="carry_on-12"]', '.of-lately [data-change="r12"] [data-act="undo"]'])).toEqual([null, null]);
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
  server.lately = { entries: [entry(line('c1', 0))], more: false, changes: true };
  expect(await pressedAtOnce(page, '.of-lately .dk-older', ['.of-lately [data-change="c1"] [data-act="undo"]'])).toEqual([null]);
});

test('a press as a new change pushes the notes along does not undo the one that came under it', async ({ page }) => {
  await page.route('**/api/changes/*/undo', (route) => route.fulfill({ json: {} }));
  const server = await desk(page, [line('c1', 0)]);
  await ready(page);
  server.changed = [line('c2', 30, { maker: 2 }), line('c1', 0)];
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
  const server = await desk(page, [], [entry(line('c1', 0))]);
  await page.goto('/#/activity/lately');
  await expect(page.locator('.of-lately [data-change="c1"]')).toBeVisible();
  await ready(page);
  server.lately = { ...server.lately, entries: [entry(line('c2', 30, { maker: 2 })), entry(line('c1', 0))] };
  const busy = await page.evaluate(async () => {
    const { load } = await window.appModule('activity.js');
    await load();
    const button = document.querySelector('.of-lately [data-change="c2"] [data-act="undo"]');
    button.click();
    return button.getAttribute('aria-busy');
  });
  expect(busy).toBeNull();
});
