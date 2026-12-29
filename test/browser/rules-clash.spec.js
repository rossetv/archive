// Two lines of the filing sheet that clash or say the same. Every rule here is made up.
const fixtures = require('./support/fixtures');
const { startStandin } = require('./support/standin');

const { expect } = fixtures;
// A stand-in of its own for each test, with the sample rules of one kind.
const test = fixtures.test.extend({
  kind: ['change', { option: true }],
  standin: [async ({ kind }, use) => {
    const standin = await startStandin(['-docs', '12', '-rules', kind]);
    await use(standin);
    await standin.stop();
  }, { timeout: 60_000 }],
});
// Nothing is shared between these tests, not even to warm the browser.
test.use({ standinFlags: ['-empty'] });
test.describe.configure({ mode: 'parallel' });

const PATH = '/#/settings/rules';
const rows = (page) => page.locator('.sheet-of li.sb-line');
const row = (page, n) => rows(page).nth(n - 1);

const dialog = (page) => page.getByRole('dialog', { name: 'Filing' });
const clash = (page, n, other) => row(page, n).getByRole('button', { name: `Clashes with line ${other}` });
const press = (scope, name) => scope.getByRole('button', { name, exact: true }).click();
const held = async (page) => (await page.request.get('/api/rules')).json();
const texts = async (page) => (await held(page)).rules.map((r) => r.text);
const pairsOf = async (page) => (await (await page.request.get('/api/rule-advice?list=filing')).json()).pairs;
const count = async (page) => (await (await page.request.get('/api/me')).json()).activity_count;
const edit = (page, n) => page.getByRole('button', { name: new RegExp(`^Change line ${n}: `) });
const words = (page) => page.locator('.sheet-of').getByRole('textbox', { name: 'Instruction', exact: true });

async function open(page, hash = '') {
  await page.goto(PATH + hash);
  await expect(dialog(page)).toBeVisible();
  await expect(rows(page).first()).toBeVisible();
}
// The address names a clash by the two lines' ids.
const named = async (page, a, b) => {
  await page.goto('/#/library');
  const { rules } = await held(page);
  return `/${rules[a - 1].id}-${rules[b - 1].id}`;
};

// Stores the list as somebody else would, in another window.
const store = (page, { top = [], end = [], third } = {}) => page.evaluate(async (change) => {
  const { api } = await window.appModule('api.js');
  const { version, rules } = await api.get('/api/rules');
  if (change.third) rules[2].text = change.third;
  await api.put('/api/rules', { version, rules: [...change.top.map((text) => ({ text })), ...rules, ...change.end.map((text) => ({ text }))] });
}, { top, end, third });

test.describe('a clash with a suggestion', () => {
  test.use({ kind: 'change' });

  test('both lines are marked, and an address opens the clash with both quoted parts and who wins', async ({ page }) => {
    await open(page, await named(page, 3, 5));
    await expect(clash(page, 3, 5)).toHaveAttribute('aria-expanded', 'true');
    await expect(clash(page, 5, 3)).toHaveAttribute('aria-expanded', 'false');
    // The other line is called by its heading too.
    const [, heading] = /^([^:]+):/.exec((await texts(page))[4]);
    await expect(clash(page, 3, 5)).toHaveText(`Clashes with line 5, ${heading}`);
    await expect(row(page, 3).locator('.clash-quote mark')).toHaveText(['Spell out the currency in a note', 'keep the currency symbol or code the document uses and its own number format']);
    await expect(row(page, 3)).toContainText('If you do nothing, line 3 wins, because it is nearer the top.');
    await expect(row(page, 3).locator('.clash-instead')).toHaveCount(2);
    await expect(row(page, 3).locator('.clash-instead').nth(1)).toContainText('never guess a missing amount');
  });

  test('a suggestion is used only on a press, is saved at once, and can be put back', async ({ page }) => {
    const writes = [];
    page.on('request', (r) => { if (r.method() === 'PUT') writes.push(new URL(r.url()).pathname); });
    await open(page);
    const before = await texts(page);
    await clash(page, 3, 5).click();
    expect(writes).toEqual([]);
    await press(row(page, 3), 'Use both');
    await expect.poll(async () => (await texts(page))[2]).not.toBe(before[2]);
    expect((await texts(page))[4]).not.toBe(before[4]);
    // Once, under the line the press was made on.
    await expect(page.getByRole('button', { name: 'Put the wording back' })).toHaveCount(1);
    await press(row(page, 3), 'Put the wording back');
    await expect.poll(() => texts(page)).toEqual(before);
    // The words are checked again, so the server knows of the clash once more and the sheet marks it. Waited for
    // there first: the mark flashes up from what the page held until the sheet has read anew.
    await expect.poll(async () => (await pairsOf(page)).length, { timeout: 15_000 }).toBe(1);
    await expect(clash(page, 5, 3)).toBeVisible();
  });

  test('a line saved on its own has its clash opened under it, and the keyboard stays where it is', async ({ page }) => {
    await page.goto('/#/library');
    await store(page, { end: ['Write titles in capitals.'] });
    await open(page);
    let free;
    const held = new Promise((resolve) => { free = resolve; });
    await page.route('**/api/rule-advice/check', async (route) => { await held; await route.fallback(); });
    await page.getByRole('textbox', { name: 'Tell Archive how to file, in your own words' }).fill('Never use capitals.');
    await press(page, 'Add as written');
    await expect(rows(page).first()).toContainText('Never use capitals.');
    await edit(page, 3).click();
    await words(page).fill('Still typing');
    free();
    await expect(clash(page, 1, 12)).toHaveAttribute('aria-expanded', 'true', { timeout: 20_000 });
    await expect(clash(page, 12, 1)).toHaveAttribute('aria-expanded', 'false');
    await expect(words(page)).toBeFocused();
    await expect(words(page)).toHaveValue('Still typing');
  });

  test('keeping both stores no line and takes the clash off the count', async ({ page }) => {
    const writes = [];
    page.on('request', (r) => { if (r.method() === 'PUT') writes.push(r.url()); });
    await open(page);
    const before = await texts(page);
    const start = await count(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Keep both as they are');
    await expect(row(page, 3)).toContainText('You kept this and line 5 as they are. Line 3 wins.');
    await expect(row(page, 5)).toContainText('You kept this and line 3 as they are. Line 3 wins.');
    await expect.poll(() => count(page)).toBe(start - 1);
    expect(writes).toEqual([]);
    expect(await texts(page)).toEqual(before);
  });

  test('keeping both, answered after the keyboard has gone elsewhere, leaves it there', async ({ page }) => {
    let free;
    const answered = new Promise((resolve) => { free = resolve; });
    await page.route('**/api/rule-advice/keep-both', async (route) => { await answered; await route.continue(); });
    await open(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Keep both as they are');
    const box = page.getByRole('textbox', { name: 'Tell Archive how to file, in your own words' });
    await box.focus();
    free();
    await expect(row(page, 3)).toContainText('You kept this and line 5 as they are.');
    await expect(box).toBeFocused();
  });

  test('a deleted line takes its clash along', async ({ page }) => {
    await open(page);
    await expect(clash(page, 5, 3)).toBeVisible();
    await edit(page, 3).click();
    await press(page.getByRole('dialog'), 'Delete');
    await expect(page.getByRole('button', { name: /Clashes with line/ })).toHaveCount(0);
  });

  test('putting the wording back keeps the words typed over the other suggestion', async ({ page }) => {
    await open(page);
    const before = await texts(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Use both');
    await expect.poll(async () => (await texts(page))[4]).not.toBe(before[4]);
    await edit(page, 5).click();
    await page.getByRole('textbox', { name: 'Heading' }).fill('');
    await words(page).fill('Keep the made-up typed words.');
    await press(page.getByRole('dialog'), 'Save');
    await expect.poll(async () => (await texts(page))[4]).toBe('Keep the made-up typed words.');
    await press(row(page, 3), 'Put the wording back');
    await expect.poll(async () => (await texts(page))[2]).toBe(before[2]);
    expect((await texts(page))[4]).toBe('Keep the made-up typed words.');
  });

  test('putting one line back leaves the way back of the other, open and typed in, for when it is cancelled', async ({ page }) => {
    await open(page);
    const before = await texts(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Use both');
    await expect.poll(async () => (await texts(page))[4]).not.toBe(before[4]);
    await edit(page, 5).click();
    await words(page).fill('Typed and then given up.');
    // Read anew only once the putting back is saved.
    const read = page.waitForResponse('**/api/rule-advice?list=filing');
    await press(row(page, 3), 'Put the wording back');
    await (await read).finished();
    expect((await texts(page))[2]).toBe(before[2]);
    await press(row(page, 5), 'Cancel');
    await press(row(page, 5), 'Put the wording back');
    await expect.poll(() => texts(page)).toEqual(before);
  });

  test('a line whose deletion is refused comes back with a clash that opens', async ({ page, expectError }) => {
    await open(page);
    await expect(clash(page, 3, 5)).toBeVisible();
    expectError(422, '/api/rules');
    await page.route('**/api/rules', (route) => (route.request().method() === 'PUT' ? route.fulfill({ status: 422, json: { error: 'not today' } }) : route.fallback()));
    await edit(page, 3).click();
    await press(row(page, 3), 'Delete');
    await expect(page.getByRole('alert')).toHaveText(/not today/i);
    await expect(words(page)).toBeVisible();
    await clash(page, 3, 5).click();
    await expect(clash(page, 3, 5)).toHaveAttribute('aria-expanded', 'true');
  });

  test('a refused putting back leaves the way back where it was', async ({ page, expectError }) => {
    await open(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Use both');
    await expect(page.locator('.saved-mark.on:not(.busy)')).toBeVisible();
    const used = await texts(page);
    expectError(422, '/api/rules');
    await page.route('**/api/rules', (route) => (route.request().method() === 'PUT' ? route.fulfill({ status: 422, json: { error: 'not today' } }) : route.fallback()));
    await press(row(page, 3), 'Put the wording back');
    await expect(page.getByRole('alert')).toHaveText(/not today/i);
    await expect(row(page, 3).getByRole('button', { name: 'Put the wording back' })).toBeVisible();
    expect(await texts(page)).toEqual(used);
  });

  test('a clash of the line being written offers nothing to save over the typed words', async ({ page }) => {
    await open(page);
    await clash(page, 3, 5).click();
    await edit(page, 3).click();
    await words(page).fill('Typed and not saved yet.');
    await expect(row(page, 3)).toContainText('is checked again once this is saved');
    await expect(page.getByRole('button', { name: /^(Use both|Use this)$/ })).toHaveCount(0);
  });

  test('a clash the server still holds after a refusal stays on the sheet',async ({ page, expectError }) => {
    expectError(404, '/api/rule-advice/keep-both');
    await page.route('**/api/rule-advice/keep-both', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
    await open(page);
    await clash(page, 3, 5).click();
    const read = page.waitForResponse('**/api/rule-advice?list=filing');
    await press(row(page, 3), 'Keep both as they are');
    await (await read).finished();
    await expect(clash(page, 3, 5)).toHaveAttribute('aria-expanded', 'true');
    await expect(page.locator('.toasts').getByText('That was not taken.')).toBeVisible();
    await expect(page.getByText('has changed since')).toHaveCount(0);
  });

  test('a line someone else changed takes the suggestion with it', async ({ page, expectError }) => {
    expectError(404, '/api/rule-advice/keep-both');
    await open(page);
    await clash(page, 3, 5).click();
    await store(page, { third: 'Write the made-up club in full.' });
    await press(row(page, 3), 'Keep both as they are');
    await expect(page.getByText('One of these lines has changed since, so the suggestion is gone.').first()).toBeVisible();
    await expect(page.getByRole('button', { name: /Clashes with line/ })).toHaveCount(0);
  });

  test('the mark pressed stays on screen when what it opens cannot fit below it', async ({ page }) => {
    await open(page);
    for (const [n, other] of [[3, 5], [5, 3]]) {
      const mark = clash(page, n, other);
      await mark.scrollIntoViewIfNeeded();
      await mark.click();
      await expect(mark).toHaveAttribute('aria-expanded', 'true');
      await expect(mark).toBeInViewport({ ratio: 0.99 });
    }
  });

  test('a clash found with the page closed is on both lines at the next visit', async ({ page }) => {
    await page.goto('/#/library');
    const before = await count(page);
    await store(page, { end: ['Write titles in capitals.', 'Never use capitals.'] });
    await expect.poll(() => count(page), { timeout: 30_000 }).toBe(before + 1);
    await open(page);
    await expect(clash(page, 11, 12)).toHaveAttribute('aria-expanded', 'false');
    await expect(clash(page, 12, 11)).toHaveAttribute('aria-expanded', 'false');
  });
});

test.describe('a clash the AI asks about', () => {
  test.use({ kind: 'ask' });
  const own = (page) => page.getByRole('textbox', { name: 'Your answer' });

  test('an answer under way, failed, tried again and given again after a reload', async ({ page, standin }) => {
    const sent = [];
    const writes = [];
    page.on('request', (r) => {
      if (r.url().endsWith('/api/rule-advice/answer')) sent.push(r.postDataJSON());
      if (r.method() === 'PUT') writes.push(r.url());
    });
    await open(page, await named(page, 3, 5));
    const before = await texts(page);
    await expect(page.getByRole('button', { name: 'Answer', exact: true })).toBeDisabled();

    await standin.control('/ai', { mode: 'hang' });
    await own(page).fill('As the paper has it');
    await own(page).press('Enter');
    await expect(row(page, 3)).toContainText('You said “As the paper has it”.');
    await expect(row(page, 3)).toContainText('Working out new lines…');
    await expect(page.getByRole('button', { name: 'Keep both as they are' })).toBeDisabled();
    await standin.control('/ai', { mode: 'error500' });
    await expect(row(page, 3)).toContainText('but the AI didn’t answer.', { timeout: 30_000 });
    await expect(own(page)).toHaveValue('As the paper has it');
    // The check of line 9 that the page makes as it opens may meet the same fault, and has a button of its own.
    const again = row(page, 3).getByRole('button', { name: 'Try again' });
    await expect(again).toBeFocused();

    await standin.control('/ai', { mode: 'ok' });
    await again.press('Enter');
    await expect(row(page, 3).locator('.clash-instead').first()).toBeVisible();
    await expect(row(page, 3).getByRole('button', { name: 'Use both' })).toBeFocused();

    await page.goto('/#/library');
    await page.reload();
    await open(page);
    await clash(page, 3, 5).click();
    await expect(row(page, 3)).toContainText('You said “As the paper has it”.');
    await press(row(page, 3), 'Answer again');
    await press(row(page, 3), 'The way the document writes it');
    await expect(row(page, 3)).toContainText('You said “The way the document writes it”.');
    expect(sent.map((s) => s.again)).toEqual([false, false, true]);
    expect(sent.map((s) => s.question)).toEqual(Array(3).fill(sent[0].question));
    expect(writes).toEqual([]);
    expect(await texts(page)).toEqual(before);
    await press(row(page, 3), 'Use this');
    await expect.poll(() => writes.length).toBe(1);
  });

  test('an answer not taken is said to be, and the typed words stay', async ({ page }) => {
    await open(page);
    const [pair] = await pairsOf(page);
    await page.route('**/api/rule-advice/answer', (route) => route.fulfill({ json: { pair: { ...pair, question: 'Which made-up way now?', answers: ['This', 'That'], said: '' } } }));
    await clash(page, 3, 5).click();
    await own(page).fill('As the made-up paper has it');
    await press(row(page, 3), 'Answer');
    await expect(page.getByText('This was answered elsewhere meanwhile.').first()).toBeVisible();
    await expect(row(page, 3)).toContainText('Which made-up way now?');
    await expect(own(page)).toHaveValue('As the made-up paper has it');
  });

  test('an answer under way is still under way when the panel is closed and opened again', async ({ page }) => {
    const waiting = [];
    await page.route('**/api/rule-advice/answer', (route) => { waiting.push(route); });
    await open(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'The way the document writes it');
    await press(page, 'Close');
    await open(page);
    await clash(page, 3, 5).click();
    await expect(row(page, 3)).toContainText('Working out new lines…');
    await expect.poll(() => waiting.length).toBe(1);
    await waiting[0].continue();
    await expect(row(page, 3).locator('.clash-instead').first()).toBeVisible();
  });
});

test.describe('two lines to be made one', () => {
  test.use({ kind: 'merge' });

  test('merging leaves one line in the upper place, and putting back brings both back where they stood', async ({ page }) => {
    await open(page);
    const before = await texts(page);
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Merge into one');
    await expect.poll(async () => (await texts(page)).length).toBe(before.length - 1);
    await press(row(page, 3), 'Put the wording back');
    await expect.poll(() => texts(page)).toEqual(before);
  });
});

test.describe('a merge whose answer was lost', () => {
  test.use({ kind: 'merge' });

  test('tried again it finds the lines merged already and says nothing is wrong', async ({ page, expectError }) => {
    expectError(0, '/api/rules');
    await open(page);
    const before = await texts(page);
    let lost = false;
    await page.route('**/api/rules', async (route) => {
      if (route.request().method() !== 'PUT' || lost) return route.fallback();
      lost = true;
      await route.fetch();
      return route.abort();
    });
    await clash(page, 3, 5).click();
    await press(row(page, 3), 'Merge into one');
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect.poll(async () => (await texts(page)).length).toBe(before.length - 1);
    await expect(dialog(page).locator('.saved-mark')).toContainText('Saved');
    await expect(dialog(page)).not.toContainText('One of these lines is gone');
  });
});

test.describe('two lines that say the same', () => {
  test.use({ kind: 'same' });

  test('the mark offers one line and stays out of Activity', async ({ page }) => {
    await open(page);
    await row(page, 2).getByRole('button', { name: 'Says the same as line 7' }).click();
    await expect(row(page, 2)).toContainText('If you do nothing, both stay and nothing goes wrong.');
    await expect(row(page, 2).getByRole('button', { name: 'Merge into one' })).toBeVisible();
    const { rules_need: need } = await (await page.request.get('/api/activity')).json();
    expect(need.some((n) => n.numbers?.includes(7))).toBe(false);
  });
});

test.describe('a clash whose line cannot work', () => {
  test.use({ kind: 'cantwork' });

  test('only the clash is said of it until the two are kept', async ({ page }) => {
    await open(page);
    await expect(clash(page, 9, 10)).toBeVisible();
    await expect(row(page, 9).getByText(/Can’t work/)).toHaveCount(0);
    await clash(page, 9, 10).click();
    await press(row(page, 9), 'Keep both as they are');
    await expect(row(page, 9).getByText(/Can’t work/)).toBeVisible();
    await expect(row(page, 9)).toContainText('You kept this and line 10 as they are. Line 9 wins.');
  });
});
