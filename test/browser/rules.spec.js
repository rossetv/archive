const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });
// Each changes the instructions the household shares.
test.use({ ownStandin: true });

const headers = (standin) => ({ 'X-Archive': '1', Origin: new URL(standin.url).origin });
const held = async (page) => (await page.request.get('/api/rules')).json();
const texts = async (page) => (await held(page)).rules.map((r) => r.text);

// Somebody else's change, made behind the page's back.
async function theirs(page, standin, change) {
  const { rules, version } = await held(page);
  const put = await page.request.put('/api/rules', { headers: headers(standin), data: { version, rules: change(rules) } });
  expect(put.ok()).toBe(true);
}

const lines = (page) => page.locator('.p-filing .sb-line');
const line = (page, n) => page.getByRole('button', { name: new RegExp(`^Change line ${n}:`) });
const words = (page) => page.getByRole('textbox', { name: 'Instruction', exact: true });
const press = (page, name) => page.locator('.p-filing').getByRole('button', { name, exact: true });
const tileField = (page) => page.getByRole('textbox', { name: 'Tell Archive how to file' });

async function open(page, at = 'rules') {
  await page.goto(`/#/settings/${at}`);
  await expect(page.locator('.p-filing').getByRole('heading', { name: 'How to file' })).toBeVisible();
}

// What the page sends that changes the sheet or costs a check.
function sent(page) {
  const all = { saves: [], checks: [] };
  page.on('request', (r) => {
    if (r.method() === 'PUT' && r.url().endsWith('/api/rules')) all.saves.push(r.postDataJSON());
    if (r.url().endsWith('/api/rule-advice/check')) all.checks.push(r.postDataJSON().text);
  });
  return all;
}
const asks = (page) => page.getByRole('group', { name: 'Save this line first?' });

for (const way of ['Cancel', 'the close button', 'Escape']) {
  test(`words typed into a line and left by ${way} are neither saved nor checked`, async ({ page }) => {
    const { saves, checks } = sent(page);
    await open(page);
    const before = await texts(page);
    await line(page, 1).click();
    await words(page).fill('Typed and never saved.');
    await page.getByRole('heading', { name: 'How to file' }).click();
    if (way === 'Cancel') await press(page, 'Cancel').click();
    else {
      const leave = () => (way === 'Escape' ? page.keyboard.press('Escape') : page.locator('.p-filing .panel-top').getByRole('button', { name: 'Close', exact: true }).click());
      await leave();
      await page.getByRole('button', { name: 'Keep editing' }).click();
      await expect(words(page)).toHaveValue('Typed and never saved.');
      await leave();
      await page.getByRole('button', { name: 'Leave', exact: true }).click();
      await expect(page.locator('.p-filing')).toHaveCount(0);
      await open(page);
    }
    await expect(words(page)).toHaveCount(0);
    // Saves go one at a time, so one for the typed words would be in before this.
    await line(page, 2).click();
    await press(page, 'Down').click();
    await expect.poll(async () => (await texts(page))[2]).toBe(before[1]);
    expect(saves).toHaveLength(1);
    expect((await texts(page))[0]).toBe(before[0]);
    expect(checks.filter((t) => t.includes('never saved'))).toEqual([]);
  });
}

for (const answer of ['Save', 'Don’t save', 'Keep writing']) {
  test(`another line pressed while words are typed asks first, and "${answer}" does that`, async ({ page }) => {
    const { saves } = sent(page);
    await open(page);
    const before = await texts(page);
    await line(page, 1).click();
    await words(page).fill('Typed words.');
    await line(page, 3).click();
    await expect(words(page)).toHaveValue('Typed words.');
    await asks(page).getByRole('button', { name: answer, exact: true }).click();
    await expect(asks(page)).toHaveCount(0);
    if (answer === 'Keep writing') {
      await expect(words(page)).toHaveValue('Typed words.');
      await expect(words(page)).toBeFocused();
      await expect(press(page, 'Save')).toBeVisible();
    } else await expect(words(page)).toHaveValue(before[2].replace(/^[^:]+: /, ''));
    if (answer === 'Save') await expect.poll(async () => (await texts(page))[0]).toBe(`${heading(before[0])}: Typed words.`);
    else expect(await texts(page)).toEqual(before);
    expect(saves).toHaveLength(answer === 'Save' ? 1 : 0);
  });
}

test('a save that is refused keeps the words in the open line, with the reason', async ({ page, expectError }) => {
  await open(page);
  const before = await texts(page);
  expectError(422, '/api/rules');
  await page.route('**/api/rules', (route) => (route.request().method() === 'PUT' ? route.fulfill({ status: 422, json: { error: 'not today' } }) : route.fallback()));
  await line(page, 2).click();
  await words(page).fill('Words the server will not take.');
  await press(page, 'Save').click();
  await expect(page.getByRole('alert')).toHaveText(/not today/i);
  await expect(words(page)).toHaveValue('Words the server will not take.');
  await expect(press(page, 'Save')).toBeEnabled();
  expect(await texts(page)).toEqual(before);
});

test('words are saved by Save, a move and a deletion at once, and a deleted line goes back where it stood', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
  await press(page, 'Save').click();
  await expect(words(page)).toHaveCount(0);
  await line(page, 2).click();
  await press(page, 'Down').click();
  await expect.poll(async () => (await texts(page))[2]).toBe(`${before[1].split(':')[0]}: Changed words.`);

  await press(page, 'Delete').click();
  await expect.poll(() => texts(page)).toHaveLength(before.length - 1);
  await line(page, 1).click();
  await press(page, 'Delete').click();
  await expect.poll(() => texts(page)).toHaveLength(before.length - 2);
  // Both deletions still offer to come back.
  await expect(press(page, 'Put it back')).toHaveCount(2);
  await press(page, 'Put it back').last().click();
  await expect(press(page, 'Put it back')).toHaveCount(1);
  await press(page, 'Put it back').click();
  const want = [before[0], before[2], `${before[1].split(':')[0]}: Changed words.`, ...before.slice(3)];
  await expect.poll(() => texts(page)).toEqual(want);
  await expect(press(page, 'Put it back')).toHaveCount(0);
});

test('an instruction deleted while it waits its turn to be checked is not asked about', async ({ page }) => {
  // All still to be checked, which is done a few at a time.
  await page.route('**/api/rule-advice?list=filing', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    await route.fulfill({ response: res, json: { ...body, ready: true, advice: body.advice.map((a) => ({ ...a, verdict: '', due: true })) } });
  });
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const asked = [];
  await page.route('**/api/rule-advice/check', async (route) => {
    asked.push(route.request().postDataJSON().text);
    await gate;
    await route.fulfill({ json: { verdict: 'works' } });
  });
  await open(page);
  const before = await texts(page);
  await expect.poll(() => asked.length).toBeGreaterThan(0);
  await line(page, before.length - 1).click();
  // The server has the deletion before the page hears that it does, and only then does the page drop its turn.
  await page.evaluate(() => {
    const mark = document.querySelector('.p-filing .saved-mark');
    new MutationObserver(() => { window.heard ||= mark.classList.contains('on') && mark.textContent === 'Saved'; }).observe(mark, { attributes: true, childList: true });
  });
  await press(page, 'Delete').click();
  await page.waitForFunction(() => window.heard);
  expect(await texts(page)).toHaveLength(before.length - 1);
  release();
  // The one below it has its turn later, so by then the deleted one has had its own.
  await expect.poll(() => asked).toContain(before.at(-1));
  expect(asked).not.toContain(before.at(-2));
});

for (const refused of [false, true]) {
  test(`a deleted line is not asked about while its deletion is being saved${refused ? ', and is once that is refused' : ''}`, async ({ page, expectError }) => {
    if (refused) expectError(422, '/api/rules');
    await page.route('**/api/rule-advice?list=filing', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      await route.fulfill({ response: res, json: { ...body, ready: true, advice: body.advice.map((a) => ({ ...a, verdict: '', due: true })) } });
    });
    let release;
    const gate = new Promise((resolve) => { release = resolve; });
    const asked = [];
    await page.route('**/api/rule-advice/check', async (route) => {
      asked.push(route.request().postDataJSON().text);
      await gate;
      await route.fulfill({ json: { verdict: 'works' } });
    });
    const next = await holdSaves(page);
    await open(page);
    const before = await texts(page);
    await expect.poll(() => asked.length).toBeGreaterThan(0);
    await line(page, before.length - 1).click();
    await press(page, 'Delete').click();
    release();
    // The one below it has its turn later, so by then the deleted one's has passed.
    await expect.poll(() => asked).toContain(before.at(-1));
    expect(asked).not.toContain(before.at(-2));
    await next(refused);
    if (refused) await expect.poll(() => asked).toContain(before.at(-2));
  });
}

// Holds back every save of the list. next() lets the oldest one go, or refuses it, and resolves once it is answered.
async function holdSaves(page) {
  const waiting = [];
  await page.route('**/api/rules', (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    waiting.push(route);
  });
  return async (refused) => {
    await expect.poll(() => waiting.length).toBeGreaterThan(0);
    const route = waiting.shift();
    const answer = page.waitForResponse((r) => r.request() === route.request());
    await (refused ? route.fulfill({ status: 422, json: { error: 'not today' } }) : route.continue());
    await (await answer).finished();
  };
}
const heading = (text) => text.split(':')[0];
const headings = (page) => lines(page).evaluateAll((all) => all.map((li) => li.querySelector('.ink-name')?.value ?? li.querySelector('.ink b').textContent));

test('a move still being saved stays on the sheet, and a line deleted then goes back where it had been moved to', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  const next = await holdSaves(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
  await press(page, 'Save').click();
  await press(page, 'Down').click();
  const moved = [before[0], before[2], `${heading(before[1])}: Changed words.`, ...before.slice(3)];
  await next();
  // The words are in, and the move behind them waits for its answer.
  await expect(words(page)).toHaveCount(0);
  expect(await headings(page)).toEqual(moved.map(heading));
  await line(page, 3).click();
  await press(page, 'Delete').click();
  await press(page, 'Put it back').click();
  await expect.poll(() => headings(page)).toEqual(moved.map(heading));
  for (let i = 0; i < 3; i++) await next();
  await expect.poll(() => texts(page)).toEqual(moved);
  expect(await headings(page)).toEqual(moved.map(heading));
});

test('a move refused goes back, and the deletion pressed after it stays', async ({ page, expectError }) => {
  await open(page);
  const before = await texts(page);
  const next = await holdSaves(page);
  await line(page, 2).click();
  await press(page, 'Down').click();
  await line(page, 1).click();
  await press(page, 'Delete').click();
  expectError(422, '/api/rules');
  await next(true);
  await expect(page.getByRole('alert')).toHaveText(/not today/i);
  expect(await headings(page)).toEqual(before.slice(1).map(heading));
  await next();
  await expect.poll(() => texts(page)).toEqual(before.slice(1));
  expect(await headings(page)).toEqual(before.slice(1).map(heading));
});

test('neighbours deleted together find their order again', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  for (const n of [3, 2]) {
    await line(page, n).click();
    await press(page, 'Delete').click();
  }
  await press(page, 'Put it back').first().click();
  await expect(press(page, 'Put it back')).toHaveCount(1);
  await press(page, 'Put it back').click();
  await expect.poll(() => texts(page)).toEqual(before);
  expect(await headings(page)).toEqual(before.map(heading));
});

test('a line put back whose answer was lost is not added a second time by Try again', async ({ page, expectError }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 2).click();
  await press(page, 'Delete').click();
  await expect.poll(() => texts(page)).toHaveLength(before.length - 1);
  let lost = false;
  await page.route('**/api/rules', async (route) => {
    if (lost || route.request().method() !== 'PUT') return route.fallback();
    lost = true;
    await route.fetch();
    return route.abort();
  });
  expectError(0, '/api/rules');
  // The tile behind the panel reads the list again.
  const read = page.waitForResponse((r) => lost && r.request().method() === 'GET' && r.url().endsWith('/api/rules'));
  await press(page, 'Put it back').click();
  await (await read).finished();
  await page.getByRole('button', { name: 'Try again' }).click();
  // Saved behind the second try, so that is over once this is in.
  await line(page, 1).click();
  await press(page, 'Down').click();
  const want = [before[1], before[0], ...before.slice(2)];
  await expect.poll(async () => (await texts(page))[1]).toBe(before[0]);
  expect(await texts(page)).toEqual(want);
  expect(await headings(page)).toEqual(want.map(heading));
});

test('a line put back that is saved late leaves the keyboard in the line being written', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 2).click();
  await press(page, 'Delete').click();
  await expect.poll(() => texts(page)).toHaveLength(before.length - 1);
  const next = await holdSaves(page);
  await press(page, 'Put it back').click();
  await line(page, 1).click();
  await words(page).fill('Half a');
  await next();
  await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
  await page.keyboard.type(' sentence.');
  await expect(words(page)).toHaveValue('Half a sentence.');
  await expect(words(page)).toBeFocused();
  expect(await texts(page)).toEqual(before);
});

// Answered in the server's place, once: a delete that is refused, or one that gets no answer and is refused when tried again.
for (const lost of [false, true]) {
  test(`a deletion refused${lost ? ' on trying again' : ''} brings the line back and no offer to add it twice`, async ({ page, expectError }) => {
    await open(page);
    const before = await texts(page);
    if (lost) expectError(0, '/api/rules');
    expectError(422, '/api/rules');
    let asked = 0;
    await page.route('**/api/rules', (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      asked += 1;
      return lost && asked === 1 ? route.abort() : route.fulfill({ status: 422, json: { error: 'not today' } });
    });
    await line(page, 1).click();
    await press(page, 'Delete').click();
    if (lost) await page.getByRole('button', { name: 'Try again' }).click();
    await expect(page.getByRole('alert')).toHaveText(/not today/i);
    await expect(lines(page)).toHaveCount(before.length);
    await expect(press(page, 'Put it back')).toHaveCount(0);
  });
}

test('somebody else’s change to another line does not stop the words being saved', async ({ page, standin }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 1).click();
  await words(page).fill('Mine.');
  await theirs(page, standin, (rules) => [{ text: 'Added by another.' }, ...rules]);
  await press(page, 'Save').click();
  await expect.poll(() => texts(page)).toEqual(['Added by another.', `${heading(before[0])}: Mine.`, ...before.slice(1)]);
});

for (const answer of ['Save', 'Cancel']) {
  test(`a line somebody else has changed shows theirs and keeps the words, and ${answer} says which stays`, async ({ page, standin }) => {
    await open(page);
    const before = await texts(page);
    await line(page, 1).click();
    await words(page).fill('Mine.');
    await theirs(page, standin, (rules) => [{ ...rules[0], text: 'Changed by another.' }, ...rules.slice(1)]);
    await press(page, 'Save').click();
    await expect(page.getByRole('alert')).toContainText('It now says: “Changed by another.”');
    await expect(words(page)).toHaveValue('Mine.');
    expect((await texts(page))[0]).toBe('Changed by another.');
    await press(page, answer).click();
    await expect(words(page)).toHaveCount(0);
    await expect.poll(async () => (await texts(page))[0]).toBe(answer === 'Save' ? `${heading(before[0])}: Mine.` : 'Changed by another.');
  });
}

for (const act of ['Down', 'Delete']) {
  test(`${act} pressed over somebody else’s change is not carried out`, async ({ page, standin, expectError }) => {
    await open(page);
    await line(page, 1).click();
    await theirs(page, standin, (rules) => [...rules, { text: 'Added by another.' }]);
    const stored = await texts(page);
    expectError(409, '/api/rules');
    await press(page, act).click();
    await expect(page.getByRole('alert')).toContainText('so that was not done');
    expect(await texts(page)).toEqual(stored);
  });
}

test('words typed after Save is pressed stay in the line, not saved yet', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  const next = await holdSaves(page);
  await line(page, 1).click();
  await words(page).fill('Sent.');
  await press(page, 'Save').click();
  await words(page).fill('Sent. Typed later.');
  await next();
  await expect.poll(async () => (await texts(page))[0]).toBe(`${heading(before[0])}: Sent.`);
  await expect(words(page)).toHaveValue('Sent. Typed later.');
  await expect(press(page, 'Save')).toBeVisible();
});

test('the line on the tile adds on top and can be undone, and the sheet keeps it', async ({ page }) => {
  await page.goto('/#/settings');
  const before = await texts(page);
  await tileField(page).fill('Garden: Tag garden club papers.');
  await tileField(page).press('Enter');
  await expect(page.getByText('On top of the pile.')).toBeVisible();
  expect(await texts(page)).toEqual(['Garden: Tag garden club papers.', ...before]);
  await page.locator('.t-filing').getByRole('button', { name: 'Undo' }).click();
  await expect.poll(() => texts(page)).toEqual(before);

  await tileField(page).fill('Added from the tile.');
  await tileField(page).press('Enter');
  await expect(page.getByText('On top of the pile.')).toBeVisible();
  await page.getByRole('button', { name: 'Open Filing' }).click();
  await line(page, 2).click();
  await press(page, 'Down').click();
  await expect.poll(async () => (await texts(page))[0]).toBe('Added from the tile.');
  await expect.poll(async () => (await texts(page))[2]).toBe(before[0]);
});

test("the tile adds on top of somebody else's change, and undoes nothing once the list has moved on", async ({ page, standin, expectError }) => {
  await page.goto('/#/settings');
  await expect(tileField(page)).toBeVisible();
  await theirs(page, standin, (rules) => [{ text: 'Theirs, first.' }, ...rules]);
  expectError(409, '/api/rules/add');
  await tileField(page).fill('Mine, second.');
  await tileField(page).press('Enter');
  await expect(page.getByText('On top of the pile.')).toBeVisible();
  expect((await texts(page)).slice(0, 2)).toEqual(['Mine, second.', 'Theirs, first.']);

  await theirs(page, standin, (rules) => [...rules, { text: 'Theirs, later.' }]);
  expectError(409, '/api/rules');
  await page.locator('.t-filing').getByRole('button', { name: 'Undo' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Not undone' })).toBeVisible();
  expect(await texts(page)).toContain('Mine, second.');
});

test('words typed on the tile and not added are still there after a reload', async ({ page }) => {
  await page.goto('/#/settings');
  await tileField(page).pressSequentially('Garden: not added yet');
  await page.reload();
  await expect(tileField(page)).toHaveValue('Garden: not added yet');
});

test('a press held as the twelve seconds end still undoes', async ({ page }) => {
  await page.clock.install();
  await page.goto('/#/settings');
  const before = await texts(page);
  await tileField(page).fill('Added, then taken back late.');
  await tileField(page).press('Enter');
  await page.locator('.t-filing').getByRole('button', { name: 'Undo' }).hover();
  await page.mouse.down();
  await page.clock.fastForward(12_000);
  await page.mouse.up();
  await expect.poll(() => texts(page)).toEqual(before);
});

test('a line moved while an add is on its way stays moved', async ({ page }) => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/rules/add', async (route) => { await gate; await route.fallback(); });
  await open(page);
  const before = await texts(page);
  const ask = page.getByRole('textbox', { name: 'Tell Archive how to file, in your own words' });
  await ask.fill('Added slowly.');
  await press(page, 'Add as written').click();
  await line(page, 1).click();
  await press(page, 'Down').click();
  release();
  const want = ['Added slowly.', before[1], before[0], ...before.slice(2)];
  await expect.poll(() => texts(page)).toEqual(want);
  await expect(lines(page).first()).toContainText('Added slowly.');
  await expect(lines(page).nth(2)).toHaveClass(/open/);
});

test('the offer to undo goes after twelve seconds', async ({ page }) => {
  await page.clock.install();
  await page.goto('/#/settings');
  await tileField(page).fill('Added a while ago.');
  await tileField(page).press('Enter');
  await expect(page.getByText('On top of the pile.')).toBeVisible();
  await page.clock.fastForward(12_000);
  await expect(page.getByText('On top of the pile.')).toBeHidden();
});

test('the tile says first what waits for the AI, then a clash, then how much is noted', async ({ page }) => {
  const tile = page.locator('.t-filing');
  let causes = {};
  let pairs = [];
  await page.route('**/api/arrivals', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), needs_look_causes: causes } });
  });
  await page.route('**/api/rule-advice?list=filing', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), pairs } });
  });
  await page.goto('/#/settings');
  await expect(tile.getByText(/instructions?, \d+ details? noted/)).toBeVisible();
  const [a, b] = await texts(page);
  pairs = [{ id: '1-2', texts: [a, b], quotes: ['', ''], same: false, kept: false }];
  await page.reload();
  await expect(tile.getByText('Two instructions clash')).toBeVisible();
  causes = { ai_down: 3, no_credit: 1, locked: 9 };
  await page.reload();
  await expect(tile.getByText('4 documents wait for the AI')).toBeVisible();
});

test('nothing stands in the place of the instructions while they are on their way', async ({ page }) => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/rules', async (route) => { await gate; await route.continue(); });
  await page.goto('/#/settings');
  const tile = page.locator('.t-filing');
  await expect(tile.getByRole('heading', { name: 'Filing' })).toBeVisible();
  await expect(tile.getByText(/instruction/i)).toHaveCount(0);
  await expect(tileField(page)).toHaveCount(0);
  release();
  await expect(tileField(page)).toBeVisible();
});

test('a line whose heading is followed by two spaces can be closed', async ({ page, standin }) => {
  await open(page);
  await theirs(page, standin, (rules) => [{ text: 'Money:  Keep the currency.' }, ...rules.slice(1)]);
  await page.reload();
  await line(page, 1).click();
  await page.locator('.p-filing .ink-acts').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(line(page, 1)).toBeVisible();
});

test('a line deleted near the top of a long sheet brings "Put it back" into view', async ({ page, standin }) => {
  await open(page);
  await theirs(page, standin, (rules) => [...rules, ...Array.from({ length: 15 }, (_, i) => ({ text: `Rule of thumb ${i}` }))]);
  await page.reload();
  await line(page, 2).click();
  await press(page, 'Delete').click();
  await expect(press(page, 'Put it back')).toBeFocused();
  await expect(press(page, 'Put it back')).toBeInViewport();
  await expect(page.locator('.p-filing ol > li').nth(1)).toHaveClass('sb-gone');
});

test('an address naming a line opens it for writing', async ({ page }) => {
  const second = (await held(page)).rules[1];
  await open(page, `rules/${second.id}`);
  await expect(words(page)).toHaveValue(second.text.replace(/^[^:]+: /, ''));
});

test('a line dragged with the mouse stays where it was dropped', async ({ page }, testInfo) => {
  test.skip(testInfo.project.use.hasTouch, 'a finger drags by the grip, tried below');
  await open(page);
  const before = await texts(page);
  // Waits until the line has stopped moving under the pointer.
  await lines(page).nth(0).hover({ position: { x: 100, y: 20 } });
  const from = await lines(page).nth(0).boundingBox();
  const to = await lines(page).nth(2).boundingBox();
  await page.mouse.down();
  // Its foot ends where the third line's does.
  await page.mouse.move(from.x + 100, from.y + 20 + (to.y + to.height) - (from.y + from.height), { steps: 8 });
  await page.mouse.up();
  await expect.poll(() => texts(page)).toEqual([before[1], before[2], before[0], ...before.slice(3)]);
});

test('a finger drags a line by its grip, and a drag the browser takes back moves nothing', async ({ page, browserName }, testInfo) => {
  test.skip(!testInfo.project.use.hasTouch || browserName !== 'chromium', 'only Chromium can be given real touches');
  await open(page);
  const before = await texts(page);
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PUT' && r.url().endsWith('/api/rules')) sent.push(r.url()); });
  const touches = await page.context().newCDPSession(page);
  const touch = (type, x, y) => touches.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' || type === 'touchCancel' ? [] : [{ x, y }] });
  const drag = async (end) => {
    const grip = await lines(page).first().locator('.grip').boundingBox();
    const below = await lines(page).nth(1).boundingBox();
    const x = grip.x + grip.width / 2;
    const y = grip.y + grip.height / 2;
    await touch('touchStart', x, y);
    for (let i = 1; i <= 8; i++) await touch('touchMove', x, y + ((below.height + 12) * i) / 8);
    await touch(end, x, y);
  };
  await drag('touchCancel');
  await expect(lines(page).first().locator('b')).toHaveText(before[0].split(':')[0]);
  expect(sent).toHaveLength(0);
  await drag('touchEnd');
  await expect.poll(() => texts(page)).toEqual([before[1], before[0], ...before.slice(2)]);
  await expect.poll(() => sent.length).toBe(1);
});

test('a list emptied says so, and takes Archive’s own back at once', async ({ page, standin }) => {
  const { defaults } = await held(page);
  await theirs(page, standin, () => []);
  await open(page);
  await expect(page.getByText('None yet. The AI files documents by its own judgement.')).toBeVisible();
  await press(page, 'Show them').click();
  await press(page, `Put back all ${defaults.length}`).click();
  await expect.poll(() => texts(page)).toEqual(defaults);
});

test('new words are offered for the documents already filed, and a move is not', async ({ page }) => {
  const offer = page.getByRole('button', { name: /^Check the \d+ filed ones too$/ });
  await open(page);
  await line(page, 1).click();
  await press(page, 'Down').click();
  await expect(page.getByText('Saved', { exact: true }).first()).toBeAttached();
  await words(page).fill('New words.');
  await expect(offer).toHaveCount(0);
  await press(page, 'Save').click();
  await expect(offer).toHaveCount(1);
});

// Whatever an answer just heard would redraw has been drawn by then.
const painted = (page) => page.evaluate(() => new Promise((done) => { requestAnimationFrame(() => requestAnimationFrame(done)); }));

for (const pointer of ['mouse', 'finger']) {
  test(`a ${pointer}’s press on Down moves the line, though the words saved before it are answered under it`, async ({ page, browserName }, testInfo) => {
    test.skip(pointer === 'finger' && (!testInfo.project.use.hasTouch || browserName !== 'chromium'), 'only Chromium can be given real touches');
    await open(page);
    const before = await texts(page);
    const next = await holdSaves(page);
    await line(page, 2).click();
    await words(page).fill('Changed words.');
    await press(page, 'Save').click();
    await press(page, 'Down').scrollIntoViewIfNeeded();
    const { x, y, width, height } = await press(page, 'Down').boundingBox();
    const at = { x: x + width / 2, y: y + height / 2 };
    const touches = pointer === 'finger' && await page.context().newCDPSession(page);
    if (touches) await touches.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [at] });
    else {
      await page.mouse.move(at.x, at.y);
      await page.mouse.down();
    }
    await next();
    await painted(page);
    if (touches) await touches.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    else await page.mouse.up();
    await next();
    await expect.poll(() => texts(page)).toEqual([before[0], before[2], `${heading(before[1])}: Changed words.`, ...before.slice(3)]);
  });
}

const topBox = (page) => page.getByRole('textbox', { name: 'Tell Archive how to file, in your own words' });

for (const where of ['the line it was in', 'another line', 'the box on top']) {
  test(`a save that ends with the keyboard on ${where} leaves it there`, async ({ page }) => {
    await open(page);
    const next = await holdSaves(page);
    await line(page, 2).click();
    await words(page).fill('Changed words.');
    await words(page).press('Enter');
    const to = { 'another line': line(page, 3), 'the box on top': topBox(page) }[where];
    await to?.focus();
    await next();
    await expect(words(page)).toHaveCount(0);
    await expect(to || line(page, 2)).toBeFocused();
  });
}

for (const refused of [false, true]) {
  test(`another line pressed during a save that is ${refused ? 'refused asks' : 'then opens'} without taking the keyboard from where it went`, async ({ page, expectError }) => {
    if (refused) expectError(422, '/api/rules');
    await open(page);
    const before = await texts(page);
    const next = await holdSaves(page);
    await line(page, 2).click();
    await words(page).fill('Changed words.');
    await words(page).press('Enter');
    await line(page, 3).click();
    await topBox(page).focus();
    await next(refused);
    if (refused) await expect(asks(page)).toBeVisible();
    else await expect(words(page)).toHaveValue(before[2].replace(/^[^:]+: /, ''));
    await expect(topBox(page)).toBeFocused();
  });
}

test('of two lines pressed during a save the last opens, and closing it opens no other', async ({ page }) => {
  await open(page);
  const next = await holdSaves(page);
  await line(page, 1).click();
  await words(page).fill('Changed words.');
  await press(page, 'Save').click();
  await line(page, 2).click();
  await line(page, 3).click();
  await next();
  await expect(lines(page).nth(2)).toHaveClass(/open/);
  await lines(page).getByRole('button', { name: 'Close', exact: true }).click();
  await expect(line(page, 3)).toBeVisible();
  await expect(words(page)).toHaveCount(0);
});

test('a save asked for by the question and refused leaves the keyboard where it went', async ({ page, expectError }) => {
  expectError(422, '/api/rules');
  await open(page);
  const next = await holdSaves(page);
  await line(page, 1).click();
  await words(page).fill('Typed words.');
  await line(page, 3).click();
  await asks(page).getByRole('button', { name: 'Save', exact: true }).click();
  await topBox(page).focus();
  await next(true);
  await expect(page.getByRole('alert')).toHaveText(/not today/i);
  await expect(topBox(page)).toBeFocused();
});

test('a press that ends without a click holds no save back', async ({ page }) => {
  await open(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
  await page.evaluate(() => {
    const down = (pointerId) => document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, isPrimary: true, pointerId, buttons: 1 }));
    down(77);
    document.body.dispatchEvent(new PointerEvent('pointercancel', { bubbles: true, isPrimary: true, pointerId: 77 }));
    // Let go outside the window, which nobody tells of: the next move has no button down.
    down(78);
    document.body.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, isPrimary: true, pointerId: 78, buttons: 0 }));
  });
  await words(page).press('Enter');
  await expect(words(page)).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^Check the \d+ filed ones too$/ })).toBeVisible();
});

test('the offer for the filed documents is in sight after a change far down, and so is the line changed', async ({ page, standin }) => {
  await theirs(page, standin, () => Array.from({ length: 15 }, (_, i) => ({ text: `Line ${i + 1}: File the papers of kind ${i + 1} by the year they were sent, and name them after who sent them.` })));
  await open(page);
  await line(page, 12).click();
  await words(page).fill('Changed words.');
  await press(page, 'Save').click();
  await expect(page.getByRole('group', { name: /saved for new documents$/ })).toBeInViewport({ ratio: 0.99 });
  await expect(line(page, 12)).toBeInViewport({ ratio: 0.99 });
});

test('a line saved while the offer of the one before it still stands stays where it is', async ({ page, standin }) => {
  await theirs(page, standin, () => Array.from({ length: 15 }, (_, i) => ({ text: `Line ${i + 1}: File the papers of kind ${i + 1} by the year they were sent, and name them after who sent them.` })));
  await open(page);
  const saved = async (n, text) => {
    await line(page, n).click();
    await words(page).fill(text);
    const row = lines(page).nth(n - 1);
    await row.evaluate((el) => el.scrollIntoView({ block: 'center', behavior: 'instant' }));
    const top = () => row.evaluate((el) => el.getBoundingClientRect().top);
    const was = await top();
    await press(page, 'Save').click();
    const offer = page.getByRole('group', { name: /saved for new documents$/ }).filter({ hasText: `Line ${n}` });
    await expect(offer).toBeVisible();
    await offer.evaluate((el) => Promise.all(el.getAnimations().map((x) => x.finished)));
    return async () => Math.abs(await top() - was);
  };
  await saved(12, 'First words.');
  const moved = await saved(10, 'Second words.');
  await expect.poll(moved).toBeLessThan(2);
});

test.describe("the AI's advice", () => {
  const REMIND = 'Remind me before a bill is due.';
  const advice = (page, n) => lines(page).nth(n - 1).locator('.adv');

  async function write(page, n, text) {
    await line(page, n).click();
    await expect(lines(page).nth(n - 1)).toHaveClass(/open/);
    await words(page).fill(text);
    await press(page, 'Save').click();
  }
  const label = (page, n) => lines(page).nth(n - 1).getByRole('button', { name: /^Can’t work/ });

  test('a line that can’t work opens its reason by itself once saved, folds at the next visit, and takes the suggestion at once', async ({ page }) => {
    await open(page);
    await write(page, 2, REMIND);
    await expect(label(page, 2)).toHaveAttribute('aria-expanded', 'true');
    await expect(advice(page, 2)).toBeVisible();
    await page.reload();
    await expect(label(page, 2)).toHaveAttribute('aria-expanded', 'false');
    await expect(advice(page, 2)).toBeHidden();
    await label(page, 2).click();
    await advice(page, 2).getByRole('button', { name: 'Use this' }).click();
    await expect.poll(async () => (await texts(page))[1]).toContain('write it in the note');
    await expect(advice(page, 2)).toHaveCount(0);
    // The words before the suggestion are a press away.
    await lines(page).nth(1).getByRole('button', { name: 'Put the wording back' }).click();
    await expect.poll(async () => (await texts(page))[1]).toContain(REMIND);
    await expect(page.getByRole('button', { name: 'Put the wording back' })).toHaveCount(0);
  });

  test('a line kept as it is says nothing more, also after a reload', async ({ page }) => {
    await open(page);
    await write(page, 1, 'Add the policy number as an identifier.');
    await advice(page, 1).getByRole('button', { name: 'Keep mine' }).click();
    await expect(advice(page, 1)).toHaveCount(0);
    await expect(line(page, 1)).toBeFocused();
    const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
    await page.reload();
    await read;
    await expect(lines(page).first()).toBeVisible();
    await expect(advice(page, 1)).toHaveCount(0);
  });

  test('with the AI not answering the line is saved, and Try again asks again', async ({ page, standin }) => {
    await open(page);
    await standin.control('/ai', { mode: 'error500' });
    await write(page, 1, REMIND);
    await expect(lines(page).first().getByText('Saved, but not checked: the AI didn’t answer.')).toBeVisible();
    await standin.control('/ai', { mode: 'ok' });
    await lines(page).first().getByRole('button', { name: 'Try again' }).click();
    await expect(label(page, 1)).toBeVisible();
  });
});

test('Show all words is offered only while some line is cut off', async ({ page, standin }) => {
  const put = (rules) => theirs(page, standin, () => rules.map((text) => ({ text })));
  await page.goto('/#/library');
  await put(['Short: keep it.', 'Also short: keep it.']);
  await open(page);
  await expect(press(page, 'Show all words')).toBeHidden();
  await line(page, 1).click();
  await words(page).fill(`Long: ${'every one of these made-up words has to be read. '.repeat(8)}`);
  await press(page, 'Save').click();
  await expect(press(page, 'Show all words')).toBeVisible();
});

test('a refused deletion leaves the line open with the words typed in it', async ({ page, expectError }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 2).click();
  await words(page).fill('Typed before the delete.');
  expectError(422, '/api/rules');
  const next = await holdSaves(page);
  await press(page, 'Delete').click();
  await next(true);
  await expect(words(page)).toHaveValue('Typed before the delete.');
  expect(await texts(page)).toEqual(before);
});

const closePanel = (page) => page.locator('.p-filing .panel-top').getByRole('button', { name: 'Close', exact: true }).click();
const leaving = (page) => page.getByRole('group', { name: 'Leave without saving?' });

test('words typed in a line whose deletion is refused under another open line are asked about, and come back as that one closes', async ({ page, expectError }) => {
  await open(page);
  await line(page, 2).click();
  await words(page).fill('Typed before the delete.');
  expectError(422, '/api/rules');
  const next = await holdSaves(page);
  await press(page, 'Delete').click();
  // The third line, second while the deletion is on its way.
  await line(page, 2).click();
  await next(true);
  await expect(page.getByRole('alert')).toHaveText(/not today/i);
  await closePanel(page);
  await leaving(page).getByRole('button', { name: 'Keep editing' }).click();
  await expect(leaving(page)).toHaveCount(0);
  await lines(page).getByRole('button', { name: 'Close', exact: true }).click();
  await expect(words(page)).toHaveValue('Typed before the delete.');
  await expect(lines(page).nth(1)).toContainText('Not saved yet');
});

for (const way of ['Put it back', 'Try again']) {
  test(`words typed in a line whose deletion got no answer are asked about, until "${way}" settles it`, async ({ page, expectError }) => {
    await open(page);
    const before = await texts(page);
    expectError(0, '/api/rules');
    let lost = false;
    await page.route('**/api/rules', (route) => {
      if (route.request().method() !== 'PUT' || lost) return route.fallback();
      lost = true;
      return route.abort();
    });
    await line(page, 2).click();
    await words(page).fill('Typed before the delete.');
    await press(page, 'Delete').click();
    await expect(page.getByRole('alert')).toContainText('No answer came back');
    await closePanel(page);
    await leaving(page).getByRole('button', { name: 'Keep editing' }).click();
    await expect(leaving(page)).toHaveCount(0);
    await press(page, way).click();
    if (way === 'Put it back') {
      await expect(words(page)).toHaveValue('Typed before the delete.');
      expect(await texts(page)).toEqual(before);
      return;
    }
    await expect(page.locator('.saved-mark.on:not(.busy)')).toBeVisible();
    await closePanel(page);
    await expect(page.locator('.p-filing')).toHaveCount(0);
    expect(await texts(page)).toEqual(before.filter((t, i) => i !== 1));
  });
}

test('while a line is on its way Delete waits, and closing does not call its words unsaved', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  const next = await holdSaves(page);
  await line(page, 2).click();
  await words(page).fill('Sent and not answered yet.');
  await press(page, 'Save').click();
  await press(page, 'Delete').click({ force: true });
  await page.locator('.p-filing .panel-top').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.getByRole('group', { name: 'Leave without saving?' })).toContainText('still being saved');
  await next();
  await expect(page.locator('.p-filing')).toHaveCount(0);
  const after = await texts(page);
  expect(after).toHaveLength(before.length);
  expect(after[1]).toContain('Sent and not answered yet.');
});

test('the reason of a refused Save goes when the next is sent', async ({ page, expectError }) => {
  await open(page);
  expectError(422, '/api/rules');
  expectError(0, '/api/rules');
  let sends = 0;
  await page.route('**/api/rules', (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sends += 1;
    return sends === 1 ? route.fulfill({ status: 422, json: { error: 'not today' } }) : route.abort();
  });
  await line(page, 2).click();
  await words(page).fill('Refused, then lost.');
  await press(page, 'Save').click();
  await expect(page.getByRole('alert')).toHaveText(/not today/i);
  await press(page, 'Save').click();
  await expect(page.getByRole('alert')).toContainText('No answer came back');
  await expect(page.getByText(/not today/i)).toHaveCount(0);
});
