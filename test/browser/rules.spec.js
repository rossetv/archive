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

test('words, a move and a deletion each save by themselves, and a deleted line goes back where it stood', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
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
  await press(page, 'Down').click();
  const moved = [before[0], before[2], `${heading(before[1])}: Changed words.`, ...before.slice(3)];
  await next();
  // The words are in, and the move behind them waits for its answer.
  await expect(page.getByText('Saved', { exact: true }).first()).toBeAttached();
  expect(await headings(page)).toEqual(moved.map(heading));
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

for (const way of ['the close button', 'Escape']) {
  test(`closing by ${way} keeps the words typed into a line`, async ({ page }) => {
    await open(page);
    await line(page, 1).click();
    await words(page).fill('Typed and then closed.');
    if (way === 'Escape') await page.keyboard.press('Escape');
    else await page.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(page.locator('.p-filing')).toHaveCount(0);
    await expect.poll(async () => (await texts(page))[0]).toContain('Typed and then closed.');
  });
}

test("a line written over somebody else's change is refused, and theirs stays", async ({ page, standin, expectError }) => {
  await open(page);
  await theirs(page, standin, (rules) => [{ text: 'Added by another.' }, ...rules]);
  await line(page, 1).click();
  await words(page).fill('Mine, over an older copy.');
  expectError(409, '/api/rules');
  await press(page, 'Done').click();
  await expect(page.getByRole('alert')).toContainText('Someone else changed this');
  await expect(words(page)).toHaveValue('Mine, over an older copy.');
  expect((await texts(page))[0]).toBe('Added by another.');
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
  await press(page, 'Done').click();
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
  const from = await lines(page).nth(0).boundingBox();
  const to = await lines(page).nth(2).boundingBox();
  await page.mouse.move(from.x + 100, from.y + 20);
  await page.mouse.down();
  await page.mouse.move(from.x + 100, to.y + to.height - from.height + 30, { steps: 8 });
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
  await press(page, 'Put back one of Archive’s own').click();
  await press(page, `All ${defaults.length}`).click();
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
  await press(page, 'Done').click();
  await expect(offer).toHaveCount(1);
});

// Down, held for as long as a person does while what the press sent is answered, and up.
async function slowPress(page, target) {
  const saved = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/api/rules'));
  await target.hover();
  await page.mouse.down();
  await (await saved).finished();
  await page.waitForTimeout(150);
  await page.mouse.up();
}

test('one press on Done closes the line, though its words are saved before the button is let go', async ({ page }) => {
  await open(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
  await slowPress(page, press(page, 'Done'));
  await expect(words(page)).toHaveCount(0);
  await expect(line(page, 2)).toContainText('Changed words.');
});

test('one press on Down moves the line, though its words are saved before the button is let go', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
  await slowPress(page, press(page, 'Down'));
  await expect.poll(() => texts(page)).toEqual([before[0], before[2], `${heading(before[1])}: Changed words.`, ...before.slice(3)]);
});

test('one press on another line opens it, though the words of the first are saved before it is let go', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  await line(page, 1).click();
  await words(page).fill('Changed words.');
  await slowPress(page, line(page, 3));
  await expect(words(page)).toHaveValue(before[2].replace(/^[^:]+: /, ''));
});

test('a finger’s press does what it was aimed at when an earlier save is answered under it', async ({ page, browserName }, testInfo) => {
  test.skip(!testInfo.project.use.hasTouch || browserName !== 'chromium', 'only Chromium can be given real touches');
  await open(page);
  const before = await texts(page);
  const next = await holdSaves(page);
  await line(page, 1).click();
  await words(page).fill('Changed words.');
  await page.getByRole('heading', { name: 'How to file' }).click();
  const { x, y, width, height } = await line(page, 3).boundingBox();
  const touches = await page.context().newCDPSession(page);
  await touches.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: x + width / 2, y: y + height / 2 }] });
  await next();
  await page.waitForTimeout(150);
  await touches.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  await expect(words(page)).toHaveValue(before[2].replace(/^[^:]+: /, ''));
});

test('the keyboard stays on the line it has gone to when the words it left are saved', async ({ page }) => {
  await open(page);
  const before = await texts(page);
  const next = await holdSaves(page);
  await line(page, 2).click();
  await words(page).fill('Changed words.');
  await line(page, 3).focus();
  await next();
  await expect(page.getByRole('button', { name: /^Check the \d+ filed ones too$/ })).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(words(page)).toHaveValue(before[2].replace(/^[^:]+: /, ''));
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

test('the offer for the filed documents is in sight after a change far down, and off the line being changed', async ({ page, standin }) => {
  await theirs(page, standin, () => Array.from({ length: 15 }, (_, i) => ({ text: `Line ${i + 1}: File the papers of kind ${i + 1} by the year they were sent, and name them after who sent them.` })));
  await open(page);
  await line(page, 12).click();
  await words(page).fill('Changed words.');
  // As far up as it goes, where the offer comes.
  await words(page).evaluate((el) => el.closest('.sb-line').scrollIntoView({ block: 'start' }));
  await press(page, 'Down').click();
  const offer = page.getByRole('group', { name: 'Saved for new documents' });
  await expect(offer).toBeInViewport({ ratio: 0.99 });
  await expect(words(page)).toBeInViewport({ ratio: 0.99 });
  await expect(press(page, 'Done')).toBeInViewport({ ratio: 0.99 });
  await expect.poll(async () => {
    const [over, under] = await Promise.all([offer.boundingBox(), page.locator('.p-filing .sb-line.open').boundingBox()]);
    return over.y + over.height <= under.y;
  }).toBe(true);
});

test.describe("the AI's advice", () => {
  const REMIND = 'Remind me before a bill is due.';
  const advice = (page, n) => lines(page).nth(n - 1).locator('.adv');

  async function write(page, n, text) {
    await line(page, n).click();
    await expect(lines(page).nth(n - 1)).toHaveClass(/open/);
    await words(page).fill(text);
    await press(page, 'Done').click();
  }

  test('a line that can’t work says why under it, and the suggestion is taken at once', async ({ page }) => {
    await open(page);
    await write(page, 2, REMIND);
    await expect(advice(page, 2)).toContainText('Can’t work.');
    await advice(page, 2).getByRole('button', { name: 'Use this' }).click();
    await expect.poll(async () => (await texts(page))[1]).toContain('write it in the note');
    await expect(advice(page, 2)).toHaveCount(0);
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
    await expect(advice(page, 1)).toContainText('Can’t work.');
  });
});
