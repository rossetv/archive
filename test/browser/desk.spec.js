// The frame of Activity: what stands where, what grows open and goes back, and reading. A small pile with one field
// stands in for the real one, whose own tests are elsewhere.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, ready } = require('./support/helpers');

const PILE = `
import { A } from './ui.js';
let box;
export function mount(b) {
  box = b;
  const make = (tag, name, more) => box.appendChild(Object.assign(document.createElement(tag), { textContent: name, ...more }));
  make('input', '').setAttribute('aria-label', 'Answer');
  make('button', 'Main answer').dataset.main = '';
  make('button', 'See it larger', { onclick: () => A.st.ctx.navigate('#/review') });
  window.fed = [];
}
export const feed = (data, asked) => window.fed.push(asked);
export const move = (params) => { (window.moved ??= []).push(params.id); };
export const grow = () => {}, shrink = () => {}, unmount = () => {}, keepClear = () => {}, goBack = () => {};
export const putOn = (el) => el.focus({ preventScroll: true });
export const canGoBack = () => false;
export const mayLeave = () => window.mayLeave?.() ?? true;
export const lies = () => (!A.st.data.needs_look_total ? '' : A.st.ctx.can('edit') ? 'mine' : 'others');
`;

const letter = (id) => ({ id, from: 'office@school.example', subject: `Letter ${id}`, files: 1, received_at: '2026-01-05T12:00:00Z', reason: 'unknown', can_allow: true });
const warning = { key: 'mail', state: 'bad', summary: 'Email inbox can’t connect', explain: 'The server did not answer.' };
const clash = { list: 'filing', id: '1-2', numbers: [1, 2], name: '', reason: 'They say two things.' };

const nothing = { processing: [], needs_look: [], processing_total: 0, needs_look_total: 0, held: [], warnings: [], rules_need: [], came: [], changed: [], new: false, lately: { entries: [], more: false, changes: true } };

// Activity as `server.now` has it, which a test may change between two reads.
async function desk(page, more) {
  const server = { now: { ...nothing, ...more }, status: 200, error: 'Something broke', asked: 0 };
  await page.route('**/js/activity/pile.js', (route) => route.fulfill({ contentType: 'text/javascript', body: PILE }));
  // The pile's own address belongs to the desk.
  await page.route('**/js/main.js', async (route) => {
    const response = await route.fetch();
    const body = (await response.text()).replace(/register\('review\/:id\?'.*\n/, '')
      .replace(/register\('activity\/:what\?\/:id\?', .*\n/, "const desk = () => import('./activity.js');\nregister('activity/:what?/:id?', desk);\nregister('review/:id?', desk);\n");
    await route.fulfill({ response, body });
  });
  await page.route('**/api/activity**', (route) => {
    server.asked++;
    return route.fulfill({ status: server.status, json: server.status === 200 ? server.now : { error: server.error } });
  });
  await page.route('**/api/held/*/text', (route) => route.fulfill({ json: { text: 'Hello' } }));
  await page.route('**/api/held/*/files', (route) => route.fulfill({ json: { files: [] } }));
  return server;
}

const title = (page) => page.getByRole('heading', { level: 1, name: 'Activity' });
const place = (page) => page.locator('.dk-main');
// Nor in the copy of the page being left, which stands until the next one has drawn.
const open = (page) => page.locator('.dk-open:not(.leaving *, .leaving-page *), .dk-grown:not(.leaving, .leaving-page *)');
const at = (page, hash) => expect.poll(() => page.evaluate(() => location.hash)).toBe(hash);
// A read still under way would answer with what was there before, and coming back starts no other beside it.
const comeBack = (page) => page.evaluate(async () => {
  const { A } = await window.appModule('activity/ui.js');
  while (A.st.loading) await new Promise((done) => setTimeout(done, 20));
  dispatchEvent(new Event('focus'));
});
const go = (page, hash) => page.evaluate((to) => { location.hash = to; }, hash);
const lately = (page) => page.getByRole('button', { name: 'Everything lately' });
const outOfReach = (page) => lately(page).evaluate((button) => Boolean(button.closest('[inert]')));
const tab = (page) => page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Activity' });
// A narrow window has no room for the tabs beside what is open.
const toTheDesk = (page) => tab(page).or(page.locator('.nav a[data-tab="activity"]')).first().evaluate((a) => a.click());
const paperId = async (page) => (await (await page.request.get('/api/documents')).json()).documents[0].id;

test('what stands in the pile’s place is the first that applies, and the line says what needs the person', async ({ page }) => {
  await desk(page);
  await page.goto('/#/activity');
  await expect(title(page)).toBeVisible();
  const said = await page.evaluate(async () => {
    const { inPlace, needs } = await window.appModule('activity/desk.js');
    const all = { lies: 'others', rules: 1, letters: 1, broken: 1, fresh: true, stale: true };
    const places = [];
    for (const gone of ['', 'lies', 'rules', 'letters', 'broken', 'stale', 'fresh']) {
      all[gone] = 0;
      places.push(inPlace(all));
    }
    return { places, lines: [[6, 3, 0], [6, 3, 1], [1, 0, 0], [0, 0, 2]].map(([papers, letters, rules]) => needs({ papers, letters, rules })),
      idle: [needs({ papers: 0, letters: 0, rules: 0, lies: 'others' }), needs({ papers: 0, letters: 0, rules: 0, fresh: true }), needs({ papers: 0, letters: 0, rules: 0 })] };
  });
  expect(said).toEqual({
    places: ['pile', 'rule', 'letters', 'trouble', 'nothing', 'new', 'cup'],
    lines: ['6 papers and 3 letters need you', '6 papers, 3 letters and 1 instruction need you', '1 paper needs you', '2 instructions need you'],
    idle: ['Nothing needs you', 'Ready', 'All settled'],
  });
});

// Told of everything, whatever the server would have sent them.
const everything = { needs_look_total: 6, needs_look_causes: { no_key: 2 }, held: [letter(1)], rules_need: [clash] };
for (const { name, user, me, headings, line, changes = true } of [
  { name: 'an admin who sees every collection', user: 'alex', headings: ['Came in', 'From strangers', 'Changed'], line: '6 papers, 1 letter and 1 instruction need you' },
  { name: 'an admin who does not', user: 'alex', me: { all_collections: false }, headings: ['Came in', 'Changed'], line: '6 papers and 1 instruction need you' },
  { name: 'a member who may edit', user: 'sam', headings: ['Came in', 'Changed'], line: '4 papers need you' },
  { name: 'somebody who may only look', user: 'robin', changes: false, headings: ['Came in'], line: 'Nothing needs you' },
]) {
  test.describe(name, () => {
    test.use({ user });
    test('sees a desk with nothing on it that is not theirs', async ({ page }) => {
      await desk(page, { ...everything, lately: { ...nothing.lately, changes } });
      if (me) await page.route('**/api/me', async (route) => { const response = await route.fetch(); await route.fulfill({ response, json: { ...await response.json(), ...me } }); });
      await page.goto('/#/activity');
      await expect(page.locator('.dk-state')).toHaveText(line);
      await expect(page.locator('.dk-side h2')).toHaveText(headings);
      await expect(place(page)).toHaveClass(/dk-has-pile/);
    });
  });
}

test('letters alone take the pile’s place, and leave none beside the changes', async ({ page }) => {
  await desk(page, { held: [letter(1)] });
  await page.goto('/#/activity');
  await expect(place(page)).toHaveClass(/dk-has-letters/);
  await expect(page.locator('.dk-side h2')).toHaveText(['Came in', 'Changed']);
  await expect(page.getByRole('textbox', { name: 'Answer' })).toBeHidden();
});

test('each address opens what it names, and closing it leads to the desk and not back to it', async ({ page }) => {
  await desk(page, { needs_look_total: 2, held: [letter(7)] });
  await page.goto('/#/library');
  const paper = await paperId(page);
  for (const [hash, kind] of [['#/activity/7', '.of-mail'], ['#/activity/lately', '.of-lately'], [`#/activity/paper/${paper}`, '.of-paper'], ['#/review', '.dk-grown']]) {
    await go(page, '#/library');
    await expect(page).toHaveTitle('Library · Archive');
    await go(page, hash);
    await expect(open(page).and(page.locator(kind))).toHaveCount(1);
    await expect(open(page)).toBeVisible();
    await page.keyboard.press('Escape');
    await at(page, '#/activity');
    await expect(page).toHaveTitle('Activity · Archive');
    await expect(open(page)).toHaveCount(0);
    await expect(title(page)).toBeVisible();
    await page.goBack();
    await at(page, '#/library');
  }
});

test('an address with nothing behind it opens the desk, and a letter that is gone is told of', async ({ page }) => {
  await desk(page, { held: [letter(7)] });
  await page.goto('/#/activity/nowhere');
  await at(page, '#/activity');
  await go(page, '#/activity/8');
  await expect(page.getByText('That message is no longer held.').last()).toBeVisible();
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
});

test('the address of a held email that is gone leaves the open one as it was, and says so', async ({ page }) => {
  await desk(page, { held: [letter(7)] });
  await page.goto('/#/activity/7');
  await expect(open(page)).toBeVisible();
  await go(page, '#/activity/8');
  await expect(page.getByText('That message is no longer held.').last()).toBeVisible();
  await at(page, '#/activity/7');
  await expect(open(page)).toHaveCount(1);
  // One press closes it: the gone address has left no step behind.
  await open(page).getByRole('button', { name: 'Close' }).click();
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
});

test('“All changes” opens the list out of the notes and back into them', async ({ page }) => {
  const changed = { id: 'c4', first: 'c4', at: '2026-01-05T12:04:00Z', from: '2026-01-05T12:04:00Z', what: 'Renamed tag', tally: '', documents: 0, who: 'Alex', maker: 1, claude: false, changes: 1, undo: '' };
  const server = await desk(page, { changed: [changed] });
  await page.goto('/#/activity');
  const show = page.getByRole('button', { name: 'All changes' });
  await expect(show).toBeVisible();
  // What the list is opened out of and closed back into.
  await page.evaluate(async () => {
    const { part } = await window.appModule('activity/everything.js');
    const { from } = part;
    window.froms = [];
    part.from = (...args) => {
      const el = from(...args);
      window.froms.push(el?.matches('.dk-came') ? 'came' : el?.dataset.key);
      return el;
    };
  });
  const froms = () => page.evaluate(() => [...new Set(window.froms.splice(0))]);
  const shut = async () => {
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog')).toHaveCount(0);
  };

  await show.click();
  await expect(open(page)).toBeVisible();
  await shut();
  expect(await froms()).toEqual(['notes']);

  // Back and Forward keep what it was opened out of.
  await show.click();
  await expect(open(page)).toBeVisible();
  await page.goBack();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await froms();
  await page.goForward();
  await expect(open(page)).toBeVisible();
  await shut();
  expect(await froms()).toEqual(['notes']);

  await lately(page).click();
  await expect(open(page)).toBeVisible();
  await shut();
  expect(await froms()).toEqual(['came']);

  await show.click();
  await expect(open(page)).toBeVisible();
  server.now = { ...server.now, changed: [], lately: { ...server.now.lately, changes: false } };
  await comeBack(page);
  await expect(show).toHaveCount(0);
  await froms();
  await shut();
  expect(await froms()).toEqual(['came']);
});

test('a paper opened from the list closes back to it, by Back and by its cross, also after a reload', async ({ page }) => {
  await desk(page);
  await page.goto('/#/library');
  const paper = await paperId(page);
  await go(page, '#/activity');
  await lately(page).click();
  await expect(open(page)).toHaveCount(1);
  await go(page, `#/activity/paper/${paper}`);
  await expect(open(page)).toHaveCount(2);
  await page.goBack();
  await expect(open(page)).toHaveCount(1);
  await expect(open(page).and(page.locator('.of-lately'))).toBeVisible();
  await page.goForward();
  await expect(open(page).and(page.locator('.of-paper'))).toBeVisible();
  await page.reload();
  await expect(open(page).and(page.locator('.of-paper'))).toBeVisible();
  await open(page).and(page.locator('.of-paper')).getByRole('button', { name: 'Close' }).click();
  await at(page, '#/activity/lately');
  await expect(open(page).and(page.locator('.of-lately'))).toBeVisible();
  await page.getByRole('button', { name: 'Close' }).click();
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
  await page.goBack();
  await at(page, '#/library');
});

test('closed twice in one breath, only what is on top closes', async ({ page }) => {
  await desk(page);
  await page.goto('/#/activity');
  await lately(page).click();
  await expect(open(page)).toHaveCount(1);
  await page.evaluate(async () => { const { close } = await window.appModule('activity.js'); close(); close(); });
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
  await expect(title(page)).toBeVisible();
  // The step beneath the desk has not been taken.
  await page.goForward();
  await at(page, '#/activity/lately');
});

test('the tab leads from anything open to the desk, and starts it anew', async ({ page }) => {
  await desk(page);
  await page.goto('/#/library');
  const paper = await paperId(page);
  await go(page, '#/activity');
  await lately(page).click();
  await expect(open(page)).toHaveCount(1);
  await go(page, `#/activity/paper/${paper}`);
  await expect(open(page)).toHaveCount(2);
  await page.evaluate(async () => (await window.appModule('activity/ui.js')).settled(1));
  await toTheDesk(page);
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
  expect(await page.evaluate(async () => (await window.appModule('activity/ui.js')).A.st.settled)).toBe(0);
  await page.goBack();
  await at(page, '#/library');
});

test('the tab ends on a desk that still opens, when only a paper is left of what was open over the list', async ({ page }) => {
  await desk(page);
  await page.goto('/#/library');
  const paper = await paperId(page);
  await go(page, '#/activity');
  await lately(page).click();
  await expect(open(page)).toHaveCount(1);
  await go(page, `#/activity/paper/${paper}`);
  await expect(open(page)).toHaveCount(2);
  await go(page, `#/doc/${paper}`);
  await expect(title(page)).toHaveCount(0);
  await page.goBack();
  await expect(open(page)).toHaveCount(1);
  await toTheDesk(page);
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
  await lately(page).click();
  await expect(open(page).and(page.locator('.of-lately'))).toBeVisible();
  await at(page, '#/activity/lately');
});

test('the tab ends on the desk from papers gone through from the Library, which the cross leads back to', async ({ page }) => {
  await desk(page, { needs_look_total: 1 });
  await page.goto('/#/library');
  await expect(page).toHaveTitle('Library · Archive');
  const fromLibrary = () => page.evaluate(async () => {
    (await window.appModule('review/pile.js')).openReview((hash) => { location.hash = hash; });
  });
  await fromLibrary();
  await page.getByRole('button', { name: 'Close' }).click();
  await at(page, '#/library');
  await expect(page).toHaveTitle('Library · Archive');
  await fromLibrary();
  await expect(open(page)).toHaveCount(1);
  await toTheDesk(page);
  await at(page, '#/activity');
  await expect(open(page)).toHaveCount(0);
  await lately(page).click();
  await expect(open(page).and(page.locator('.of-lately'))).toBeVisible();
});

test('the tab pressed before the first answer is in leaves nothing to open over the desk', async ({ page }) => {
  await desk(page);
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/activity**', async (route) => { await held; await route.fallback(); });
  const asked = page.waitForRequest('**/api/activity**');
  await page.goto('/#/activity/lately');
  await asked;
  await toTheDesk(page);
  answer();
  await at(page, '#/activity');
  await expect(title(page)).toBeVisible();
  await expect(lately(page)).toBeVisible();
  await expect(open(page)).toHaveCount(0);
  await lately(page).click();
  await expect(open(page).and(page.locator('.of-lately'))).toBeVisible();
});

test('an address under Activity that leads nowhere is leaving it, and the pile is asked', async ({ page }) => {
  await desk(page, { needs_look_total: 1 });
  await page.goto('/#/activity');
  await expect(title(page)).toBeVisible();
  await page.evaluate(() => { window.asks = 0; window.mayLeave = () => { window.asks++; return false; }; });
  await go(page, '#/activity/a/b/c');
  await expect.poll(() => page.evaluate(() => window.asks)).toBe(1);
  await at(page, '#/activity');
  await expect(title(page)).toBeVisible();
});

test('the pile is told of an address it was opened with, once it has gone on to another paper', async ({ page }) => {
  await desk(page, { needs_look_total: 2 });
  await page.goto('/#/activity');
  await go(page, '#/review/1');
  await expect(open(page)).toBeVisible();
  // The pile rewrites the address as its papers go by.
  await page.evaluate(async () => { (await window.appModule('router.js')).replace('#/review/2'); window.moved = []; });
  await go(page, '#/review/1');
  await expect.poll(() => page.evaluate(() => window.moved)).toContain(1);
});

test('what is open holds the keyboard, and gives it back to what was pressed', async ({ page }) => {
  await desk(page, { needs_look_total: 1 });
  await page.goto('/#/activity');
  await lately(page).focus();
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Lately' });
  await expect(dialog).toBeFocused();
  expect(await outOfReach(page)).toBe(true);
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await expect(dialog.locator(':focus')).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(lately(page)).toBeFocused();
});

test('closed with nothing that opened it, the keyboard goes to the heading and not to an answer', async ({ page }) => {
  await desk(page, { needs_look_total: 1, held: [letter(7)] });
  // An envelope that lies on the desk would have it first.
  await page.goto('/#/activity/7');
  await expect(open(page)).toBeVisible();
  await page.evaluate(() => document.querySelectorAll('[data-k="env-7"]').forEach((el) => el.remove()));
  await page.keyboard.press('Escape');
  await expect(title(page)).toBeFocused();
});

test('an envelope that goes under the keyboard does not hand it to an answer of the pile’s', async ({ page }) => {
  const server = await desk(page, { held: [letter(7)] });
  await page.goto('/#/activity');
  await page.locator('.dk-main [data-k="env-7"]').focus();
  server.now = { ...server.now, held: [], needs_look_total: 1 };
  await comeBack(page);
  await expect(page.getByRole('button', { name: 'Main answer' })).toBeVisible();
  await expect(title(page)).toBeFocused();
});

test('once the last paper goes from under the keyboard, it is on the page’s heading, though a letter takes its place', async ({ page }) => {
  const server = await desk(page, { needs_look_total: 1, held: [letter(7)] });
  await page.goto('/#/activity');
  await page.getByRole('button', { name: 'Main answer' }).focus();
  server.now = { ...server.now, needs_look_total: 0 };
  await comeBack(page);
  await expect(page.getByRole('button', { name: 'File…' })).toBeVisible();
  await expect(title(page)).toBeFocused();
});

test('the pile grows where it lies: its field keeps the text, the keyboard and the cursor, whatever is read meanwhile', async ({ page }) => {
  const server = await desk(page, { needs_look_total: 2 });
  await page.goto('/#/activity');
  const field = page.getByRole('textbox', { name: 'Answer' });
  await field.fill('Globex Gas');
  await field.evaluate((el) => {
    el.setSelectionRange(2, 4);
    el.was = true;
    // A field taken out and put back shuts a phone's keyboard, though it looks untouched.
    el.blurred = 0;
    el.addEventListener('blur', () => { el.blurred++; });
  });
  const kept = () => page.evaluate(() => {
    const el = document.activeElement;
    return { was: el.was, value: el.value, from: el.selectionStart, to: el.selectionEnd };
  });
  const same = { was: true, value: 'Globex Gas', from: 2, to: 4 };
  for (const close of [() => page.keyboard.press('Escape'), () => page.goBack()]) {
    await go(page, '#/review');
    await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toBeVisible();
    expect(await outOfReach(page)).toBe(true);
    const asked = server.asked;
    server.now = { ...server.now, needs_look_total: server.now.needs_look_total + 1, held: [letter(asked)] };
    await comeBack(page);
    await expect.poll(() => page.evaluate(() => window.fed.length)).toBeGreaterThan(asked);
    expect(await kept()).toEqual(same);
    await close();
    await at(page, '#/activity');
    await expect(page.getByRole('dialog')).toHaveCount(0);
    expect(await kept()).toEqual(same);
    expect(await field.evaluate((el) => el.blurred)).toBe(0);
  }
  // Its cross takes the keyboard, and the field gets it back.
  await page.getByRole('button', { name: 'See it larger' }).click();
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Globex Gas');
  // It is the same pile too when nobody is on it and nothing is typed.
  await expect(page.locator('.leaving')).toHaveCount(0);
  await field.fill('');
  await lately(page).focus();
  await page.evaluate(() => { window.fed.length = 0; });
  await comeBack(page);
  await page.waitForFunction(() => window.fed.length > 0);
  // At once, as another read would put it back.
  expect(await page.evaluate(() => document.querySelector('.dk-own input')?.was)).toBe(true);
});

test('leaving Activity asks the pile, moving within it does not, and what is refused can still be closed', async ({ page }) => {
  await desk(page, { needs_look_total: 1 });
  await page.goto('/#/library');
  await expect(page).toHaveTitle('Library · Archive');
  await page.evaluate(() => { window.asks = 0; window.mayLeave = () => { window.asks++; return window.asks > 1; }; });
  await go(page, '#/activity');
  await expect(title(page)).toBeVisible();
  await lately(page).click();
  await expect(open(page)).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(open(page)).toHaveCount(0);
  await lately(page).click();
  await expect(open(page)).toHaveCount(1);
  expect(await page.evaluate(() => window.asks)).toBe(0);
  await go(page, '#/library');
  await expect.poll(() => page.evaluate(() => window.asks)).toBe(1);
  await at(page, '#/activity/lately');
  await page.keyboard.press('Escape');
  await at(page, '#/activity');
  await go(page, '#/library');
  await expect(page).toHaveTitle('Library · Archive');
});

test('a press just as another thing takes the pile’s place does nothing', async ({ page }) => {
  const server = await desk(page, { held: [letter(1)] });
  await page.goto('/#/activity');
  await expect(place(page)).toHaveClass(/dk-has-letters/);
  await page.evaluate(async () => {
    window.pressed = 0;
    window.press = (await window.appModule('activity/ui.js')).guarded(() => { window.pressed++; });
    window.load = (await window.appModule('activity.js')).load;
  });
  // The next letter, a paper, and a letter again: each is another thing under the finger.
  for (const [now, stands] of [[{ held: [letter(2)] }, /dk-has-letters/], [{ needs_look_total: 1 }, /dk-has-pile/], [{ held: [letter(2)], needs_look_total: 0 }, /dk-has-letters/]]) {
    await ready(page);
    server.now = { ...server.now, ...now };
    const [before, soon] = await page.evaluate(async () => {
      window.pressed = 0;
      window.press({ detail: 1 });
      const was = window.pressed;
      await window.load();
      window.press({ detail: 1 });
      return [was, window.pressed];
    });
    expect([before, soon]).toEqual([1, 1]);
    await expect(place(page)).toHaveClass(stands);
  }
});

test('with reduced motion a thing is there at once, and gone at once', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await desk(page, { needs_look_total: 1 });
  await page.goto('/#/activity');
  const moving = () => page.evaluate(() => document.getAnimations().filter((a) => a.effect.target?.closest('.dk')).length);
  await expect(title(page)).toBeVisible();
  await page.evaluate(async () => { (await window.appModule('activity.js')).openLately(); });
  await expect(open(page)).toHaveCount(1);
  expect(await moving()).toBe(0);
  await page.keyboard.press('Escape');
  await expect(open(page)).toHaveCount(0);
  await expect(page.locator('.dk-layer')).toHaveCount(0);
  await go(page, '#/review');
  await expect(open(page)).toHaveCount(1);
  expect(await moving()).toBe(0);
});

test('no width of a window scrolls sideways, with the desk alone or something open', async ({ page }) => {
  await desk(page, { needs_look_total: 1, held: [letter(1)] });
  await page.goto('/#/activity');
  for (const width of [1680, 1180, 1179, 900, 899, 700, 699, 480, 390, 320]) {
    await page.setViewportSize({ width, height: 800 });
    await expect(title(page)).toBeVisible();
    await noSidewaysScroll(page);
    await go(page, '#/activity/lately');
    await expect(open(page)).toBeVisible();
    const box = await open(page).boundingBox();
    expect(box.x >= 0 && box.x + box.width <= width, `at ${width}`).toBe(true);
    await page.goBack();
    await expect(open(page)).toHaveCount(0);
  }
});

test('a first read that fails says why, and trying again opens what was asked for', async ({ page, expectError }) => {
  const server = await desk(page);
  server.status = 500;
  expectError(500, '/api/activity');
  await page.goto('/#/activity/lately');
  await expect(page.getByRole('heading', { name: 'Activity can’t be shown' })).toBeVisible();
  await expect(page.getByText('Something broke')).toBeVisible();
  await expect(title(page)).toBeVisible();
  // The keyboard stays on the button, which is drawn anew each time.
  const again = page.getByRole('button', { name: 'Try again' });
  expectError(500, '/api/activity');
  server.error = 'Still broken';
  await again.press('Enter');
  await expect(page.getByText('Still broken')).toBeVisible();
  await expect(again).toBeFocused();
  server.status = 200;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(open(page).and(page.locator('.of-lately'))).toBeVisible();
  await expect(page.getByText('Activity can’t be shown')).toHaveCount(0);
});

test('a refresh that fails keeps the desk, says so, never that nothing is needed, and recovers', async ({ page, expectError }) => {
  const server = await desk(page);
  await page.goto('/#/activity');
  await expect(page.locator('.dk-state')).toHaveText('All settled');
  server.status = 500;
  expectError(500, '/api/activity');
  await comeBack(page);
  await expect(page.getByText('Couldn’t refresh. This may be out of date.')).toBeVisible();
  await expect(page.getByText('All settled')).toHaveCount(0);
  await expect(place(page)).toHaveClass(/dk-has-nothing/);
  await expect(page.getByRole('heading', { name: 'Came in' })).toBeVisible();
  server.status = 200;
  server.now.needs_look_total = 1;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.dk-state')).toHaveText('1 paper needs you');
});

test('an older answer that arrives last does not win', async ({ page }) => {
  await desk(page);
  await page.goto('/#/activity');
  await expect(page.locator('.dk-state')).toHaveText('All settled');
  let first;
  let asked = 0;
  await page.route('**/api/activity**', async (route) => {
    asked++;
    const n = asked;
    if (n === 1) await new Promise((resolve) => { first = resolve; });
    await route.fulfill({ json: { ...nothing, needs_look_total: n } });
  });
  const load = () => page.evaluate(() => { window.appModule('activity.js').then((m) => m.load()); });
  await load();
  await expect.poll(() => asked).toBe(1);
  await load();
  await expect(page.locator('.dk-state')).toHaveText('2 papers need you');
  const late = page.waitForResponse('**/api/activity**');
  first();
  await (await late).finished();
  await page.evaluate(() => new Promise((resolve) => { requestAnimationFrame(() => setTimeout(resolve)); }));
  await expect(page.locator('.dk-state')).toHaveText('2 papers need you');
});

test('opening, closing and a refresh leave a desk scrolled down where it is', async ({ page }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  const server = await desk(page, { needs_look_total: 1, held: [letter(1)] });
  await page.goto('/#/activity');
  await expect(title(page)).toBeVisible();
  await page.evaluate(() => scrollTo(0, 150));
  const y = () => page.evaluate(() => Math.round(scrollY));
  await page.evaluate(async () => { (await window.appModule('activity.js')).openLately(); });
  await expect(open(page)).toBeVisible();
  expect(await y()).toBe(150);
  const { asked } = server;
  await comeBack(page);
  await expect.poll(() => server.asked).toBeGreaterThan(asked);
  await page.keyboard.press('Escape');
  await expect(open(page)).toHaveCount(0);
  await expect.poll(y).toBe(150);
});

test('Back from a document finds what was open, the scroll and how much was settled', async ({ page }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  await desk(page, { needs_look_total: 1 });
  await page.goto('/#/library');
  const paper = await paperId(page);
  await go(page, '#/activity');
  await expect(title(page)).toBeVisible();
  await page.evaluate(async () => {
    // Not by the browser's own help, which not every page is long enough for in time.
    history.scrollRestoration = 'manual';
    (await window.appModule('activity/ui.js')).settled(1);
    scrollTo(0, 150);
  });
  await go(page, `#/activity/paper/${paper}`);
  await expect(open(page)).toBeVisible();
  await go(page, `#/doc/${paper}`);
  await expect(title(page)).toHaveCount(0);
  await page.goBack();
  await expect(open(page).and(page.locator('.of-paper'))).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(open(page)).toHaveCount(0);
  await at(page, '#/activity');
  await expect.poll(() => page.evaluate(() => Math.round(scrollY))).toBe(150);
  expect(await page.evaluate(async () => (await window.appModule('activity/ui.js')).A.st.settled)).toBe(1);
});

test('on a phone, what arrives above what is in view does not move it', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 500 });
  const server = await desk(page, { needs_look_total: 1 });
  await page.goto('/#/activity');
  const heading = page.getByRole('heading', { name: 'Changed' });
  // Room below, so that what is above the changes can be scrolled out of view.
  await heading.evaluate((el) => {
    document.body.style.paddingBottom = '100vh';
    scrollBy(0, el.getBoundingClientRect().top - 40);
  });
  const top = () => heading.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await top();
  server.now = { ...server.now, held: [letter(1)] };
  await comeBack(page);
  // The strangers' letters come in above the changes.
  await expect(page.getByRole('heading', { name: 'From strangers' })).toHaveCount(1);
  expect(await top()).toBe(before);
});
