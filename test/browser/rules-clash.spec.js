// Two numbered rules that clash or say the same, on the rules page. Every rule here is made up.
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
const rows = (page) => page.locator('.rules-list .rule');
const row = (page, n) => rows(page).nth(n - 1);
const bar = (page) => page.locator('.savebar:not(.leaving)');
const edit = (page, n) => page.getByRole('button', { name: new RegExp(`^Edit instruction ${n}: `) });
const field = (page, n) => page.getByRole('textbox', { name: `Instruction ${n}`, exact: true });
const clash = (page, n, other) => row(page, n).getByRole('button', { name: `Clashes with instruction ${other}` });
const addAsWritten = async (page, text) => {
  await page.getByRole('textbox', { name: 'What should the AI do with your documents?' }).fill(text);
  await page.getByRole('button', { name: 'Add as written' }).click();
  await expect(rows(page).first()).toHaveAttribute('data-row', text);
};
const press = (page, name) => page.getByRole('button', { name, exact: true }).click();
const held = async (page) => (await page.request.get('/api/rules')).json();
const texts = async (page) => (await held(page)).rules.map((r) => r.text);
const pairsOf = async (page) => (await (await page.request.get('/api/rule-advice?list=filing')).json()).pairs;
const count = async (page) => (await (await page.request.get('/api/me')).json()).activity_count;

async function open(page, hash = '') {
  await page.goto(PATH + hash);
  await expect(page.getByRole('heading', { level: 1, name: 'Classification rules' })).toBeVisible();
}

// Stores the list as somebody else would, in another window.
const store = (page, { top = [], end = [], third } = {}) => page.evaluate(async (change) => {
  const { api } = await window.appModule('api.js');
  const { version, rules } = await api.get('/api/rules');
  if (change.third) rules[2].text = change.third;
  await api.put('/api/rules', { version, rules: [...change.top.map((text) => ({ text })), ...rules, ...change.end.map((text) => ({ text }))] });
}, { top, end, third });

async function save(page) {
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(bar(page)).toHaveCount(0);
}

test.describe('a clash with a suggestion', () => {
  test.use({ kind: 'change' });

  test('both rows are named and their words marked, and opening by address leaves a plain address', async ({ page }) => {
    await open(page, '/3-5');
    await expect(clash(page, 3, 5)).toHaveAttribute('aria-expanded', 'true');
    await expect(clash(page, 5, 3)).toHaveAttribute('aria-expanded', 'false');
    await expect(row(page, 3).locator('.rule-say mark')).toHaveText('Spell out the currency in a note');
    await expect(row(page, 5).locator('.rule-say mark')).toHaveText('keep the currency symbol or code the document uses and its own number format');
    await expect(row(page, 3)).toContainText('If you do nothing, instruction 3 wins, because it is nearer the top.');
    await expect(page).toHaveURL(/#\/settings\/rules$/);

    const rest = row(page, 3).getByRole('button', { name: 'Show the rest of instruction 5' });
    await expect(row(page, 3)).not.toContainText('never guess a missing amount');
    await rest.click();
    await expect(rest).toHaveCount(0);
    await expect(row(page, 3).locator('.clash-fix').nth(1)).toContainText('never guess a missing amount');
  });

  test('accepting, undoing and keeping store no rule; only Save does', async ({ page }) => {
    const writes = [];
    page.on('request', (r) => { if (r.method() === 'PUT') writes.push(new URL(r.url()).pathname); });
    await open(page);
    const before = await texts(page);
    const start = await count(page);
    await clash(page, 3, 5).click();
    await press(page, 'Change both instructions');
    await expect(row(page, 3)).toContainText('Changed together with instruction 5. Not saved yet.');
    await expect(row(page, 5)).toContainText('Changed together with instruction 3. Not saved yet.');
    await row(page, 5).getByRole('button', { name: 'Undo' }).click();
    await expect(row(page, 3).locator('.rule-say')).toContainText(before[2]);
    await expect(clash(page, 5, 3)).toBeFocused();
    await clash(page, 3, 5).click();
    await press(page, 'Keep both as they are');
    await expect(row(page, 3)).toContainText('You kept this and instruction 5 as they are. Instruction 3 wins.');
    await expect(row(page, 5)).toContainText('You kept this and instruction 3 as they are. Instruction 3 wins.');
    await expect.poll(() => count(page)).toBe(start - 1);
    await page.getByRole('link', { name: /^Activity/ }).first().click();
    await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
    expect(writes).toEqual([]);
    expect(await texts(page)).toEqual(before);

    await open(page);
    await row(page, 3).getByRole('button', { name: /You kept this/ }).click();
    await press(page, 'Change both instructions');
    expect(writes).toEqual([]);
    await save(page);
    expect(writes).toEqual(['/api/rules']);
    const after = await texts(page);
    expect(after[2]).not.toBe(before[2]);
    expect(after[4]).not.toBe(before[4]);
    await expect.poll(async () => (await pairsOf(page)).length).toBe(0);
    await expect(row(page, 3).getByText('This instruction looks good')).toBeVisible();
    await expect(page.locator('.rules-list .rule.has-clash')).toHaveCount(0);
  });

  test('an edited rule waits for a save, its words put back are the clash again, and a deleted one takes it along', async ({ page }) => {
    await open(page);
    const [was] = (await texts(page)).slice(2);
    await clash(page, 3, 5).click();
    await edit(page, 3).click();
    await field(page, 3).fill(`${was} Also for the made-up garden club.`);
    await field(page, 3).press('Enter');
    await expect(row(page, 3)).toContainText('The clash with instruction 5 is checked again when you save.');
    await expect(row(page, 5)).toContainText('The clash with instruction 3 is checked again when you save.');
    await expect(page.locator('.clash-says')).toHaveCount(0);
    await edit(page, 3).click();
    await field(page, 3).fill(was);
    await field(page, 3).press('Enter');
    await expect(clash(page, 5, 3)).toBeVisible();

    await edit(page, 3).click();
    await page.getByRole('button', { name: 'Delete instruction 3' }).click();
    await expect(page.getByRole('button', { name: /Clashes with instruction/ })).toHaveCount(0);
    await bar(page).getByRole('button', { name: 'Discard' }).click();
    await expect(clash(page, 5, 3)).toBeVisible();
  });

  test('deleting one of two changed rules leaves the other to be undone, with no number for the one gone', async ({ page }) => {
    await open(page);
    const before = await texts(page);
    await clash(page, 3, 5).click();
    await press(page, 'Change both instructions');
    await edit(page, 5).click();
    await page.getByRole('button', { name: 'Delete instruction 5' }).click();
    await expect(row(page, 3)).toContainText('Changed. Not saved yet.');
    await row(page, 3).getByRole('button', { name: 'Undo' }).click();
    await expect(row(page, 3).locator('.rule-say')).toContainText(before[2]);
    await expect(rows(page)).toHaveCount(before.length - 1);
    await expect(page.getByText('Not saved yet')).toHaveCount(0);
  });

  test('the line pressed stays on screen when what it opens cannot fit below it', async ({ page }) => {
    await open(page);
    for (const [n, other] of [[3, 5], [5, 3]]) {
      const line = clash(page, n, other);
      await line.evaluate((el) => scrollBy(0, el.getBoundingClientRect().top - innerHeight * 0.75));
      await line.click();
      await expect(line).toHaveAttribute('aria-expanded', 'true');
      await expect(line).toBeInViewport({ ratio: 1 });
    }
  });

  test('a press on an instruction opens it though the clashes are drawn again meanwhile', async ({ page }) => {
    await open(page);
    await expect(clash(page, 3, 5)).toBeVisible();
    await edit(page, 4).scrollIntoViewIfNeeded();
    const { x, y } = await edit(page, 4).locator('.two-lines').boundingBox();
    await page.mouse.move(x + 10, y + 8);
    await page.mouse.down();
    await page.evaluate(() => { dispatchEvent(new Event('resize')); });
    await page.mouse.up();
    await expect(field(page, 4)).toBeFocused();
  });

  test('undo shows the line of the rule it was pressed under, far below the other', async ({ page }) => {
    await open(page);
    await page.evaluate(async () => {
      const { api } = await window.appModule('api.js');
      const { version, rules } = await api.get('/api/rules');
      rules.splice(3, 0, ...Array.from({ length: 20 }, (_, i) => ({ text: `Keep the made-up receipt ${i + 1}.` })));
      await api.put('/api/rules', { version, rules });
    });
    await page.reload();
    // The clash is shown a moment after the rules, and moves those below it.
    await expect(clash(page, 3, 25)).toBeVisible();
    // Another change not saved, so that the save bar stays.
    await edit(page, 10).click();
    await field(page, 10).fill('Keep the made-up typed words.');
    await field(page, 10).press('Enter');
    await clash(page, 3, 25).click();
    await press(page, 'Change both instructions');
    await row(page, 25).getByRole('button', { name: 'Undo' }).click();
    await expect(clash(page, 25, 3)).toBeFocused();
    await expect(clash(page, 25, 3)).toBeInViewport({ ratio: 1 });
    const edge = async (part, side) => (await part.evaluate((el) => el.getBoundingClientRect().toJSON()))[side];
    await expect.poll(async () => await edge(bar(page), 'top') - await edge(clash(page, 25, 3), 'bottom')).toBeGreaterThan(0);
  });

  test('undo keeps the words typed over the other suggestion', async ({ page }) => {
    await open(page);
    const before = await texts(page);
    await clash(page, 3, 5).click();
    await press(page, 'Change both instructions');
    await edit(page, 5).click();
    await field(page, 5).fill('Keep the made-up typed words.');
    await field(page, 5).press('Enter');
    await row(page, 3).getByRole('button', { name: 'Undo' }).click();
    await expect(row(page, 3).locator('.rule-say')).toContainText(before[2]);
    await expect(row(page, 5).locator('.rule-say')).toContainText('Keep the made-up typed words.');
  });

  test('a clash the server still holds after a refusal stays on the page', async ({ page, expectError }) => {
    expectError(404, '/api/rule-advice/keep-both');
    await page.route('**/api/rule-advice/keep-both', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
    await open(page);
    await clash(page, 3, 5).click();
    const read = page.waitForResponse('**/api/rule-advice?list=filing');
    await press(page, 'Keep both as they are');
    await (await read).finished();
    await expect(clash(page, 3, 5)).toHaveAttribute('aria-expanded', 'true');
    await expect(page.locator('.toasts').getByText('That was not taken.')).toBeVisible();
    await expect(page.getByText('has changed since')).toHaveCount(0);
  });

  test('a rule someone else changed takes the suggestion with it', async ({ page, expectError }) => {
    expectError(404, '/api/rule-advice/keep-both');
    await open(page);
    await clash(page, 3, 5).click();
    await store(page, { third: 'Write the made-up club in full.' });
    await press(page, 'Keep both as they are');
    await expect(page.getByText('One of these instructions has changed since, so the suggestion is gone.').first()).toBeVisible();
    await expect(page.getByRole('button', { name: /Clashes with instruction/ })).toHaveCount(0);
  });

  test('an instruction added at once goes to the top and keeps the unsaved deletion and default put back, the default at the bottom', async ({ page }) => {
    await open(page);
    await edit(page, 5).click();
    await page.getByRole('button', { name: 'Delete instruction 5' }).click();
    await press(page, 'Put back a default');
    await page.getByRole('menuitem').first().click();
    await expect(rows(page).last().locator('.rule-say')).toBeFocused();
    await expect(rows(page).last().locator('.rule-say')).toBeInViewport();
    await expect(rows(page).last().locator('b')).toHaveText('Money');
    const unsaved = await rows(page).locator('.two-lines').allTextContents();
    await addAsWritten(page, 'Keep the made-up receipts.');
    await expect(rows(page).locator('.two-lines')).toHaveText(['Keep the made-up receipts.', ...unsaved]);
    await expect(bar(page)).toBeVisible();
    await bar(page).getByRole('button', { name: 'Discard' }).click();
    await expect(rows(page)).toHaveCount(unsaved.length + 1);
  });

  test('a clash found with the page closed is on both rows at the next visit', async ({ page }) => {
    await page.goto('/#/library');
    const before = await count(page);
    await store(page, { end: ['Write titles in capitals.', 'Never use capitals.'] });
    await expect.poll(() => count(page), { timeout: 30_000 }).toBe(before + 1);
    await open(page);
    await expect(clash(page, 11, 12)).toHaveAttribute('aria-expanded', 'false');
    await expect(clash(page, 12, 11)).toHaveAttribute('aria-expanded', 'false');
  });

  test('a rule saved on its own has its clash opened under it', async ({ page }) => {
    await page.goto('/#/library');
    await store(page, { end: ['Write titles in capitals.'] });
    await open(page);
    await addAsWritten(page, 'Never use capitals.');
    await expect(clash(page, 1, 12)).toHaveAttribute('aria-expanded', 'true');
    await expect(clash(page, 12, 1)).toHaveAttribute('aria-expanded', 'false');
  });
});

test.describe('a clash the AI asks about', () => {
  test.use({ kind: 'ask' });

  test('an answer under way, failed, tried again and given again after a reload', async ({ page, standin }) => {
    const sent = [];
    const writes = [];
    page.on('request', (r) => {
      if (r.url().endsWith('/api/rule-advice/answer')) sent.push(r.postDataJSON());
      if (r.method() === 'PUT') writes.push(r.url());
    });
    await open(page, '/3-5');
    const before = await texts(page);
    const own = page.getByRole('textbox', { name: 'Your answer' });
    await expect(page.getByRole('button', { name: 'Answer', exact: true })).toBeDisabled();

    await standin.control('/ai', { mode: 'hang' });
    await own.fill('As the paper has it');
    await own.press('Enter');
    await expect(row(page, 3)).toContainText('You said “As the paper has it”.');
    await expect(row(page, 5)).toContainText('Working out new instructions…');
    await expect(page.getByRole('button', { name: 'Keep both as they are' })).toBeDisabled();
    await standin.control('/ai', { mode: 'error500' });
    await expect(row(page, 3)).toContainText('but the AI didn’t answer.', { timeout: 30_000 });
    await expect(own).toHaveValue('As the paper has it');
    await expect(row(page, 5)).toContainText('No suggestion yet');
    const again = page.getByRole('button', { name: 'Try again' });
    await expect(again).toBeFocused();

    await standin.control('/ai', { mode: 'ok' });
    await again.press('Enter');
    await expect(page.getByText('Suggested changes')).toBeVisible();
    await expect(page.getByRole('button', { name: /^Change (both instructions|instruction \d)$/ })).toBeFocused();

    await page.reload();
    await clash(page, 3, 5).click();
    await expect(row(page, 3)).toContainText('You said “As the paper has it”.');
    await press(page, 'Answer again');
    await expect(page.locator('.clash-answers .chip').first()).toBeFocused();
    await press(page, 'The way the document writes it');
    await expect(row(page, 3)).toContainText('You said “The way the document writes it”.');
    await expect(page.getByRole('button', { name: 'Change instruction 3' })).toBeVisible();
    expect(sent.map((s) => s.again)).toEqual([false, false, true]);
    expect(sent[0].question).toBeTruthy();
    expect(sent.map((s) => s.question)).toEqual(Array(3).fill(sent[0].question));
    expect(writes).toEqual([]);
    expect(await texts(page)).toEqual(before);
    await press(page, 'Change instruction 3');
    await expect(row(page, 3)).toContainText('Changed. Not saved yet.');
    await expect(row(page, 5)).not.toContainText('Not saved yet');
  });

  test('a typed answer not sent is still there after leaving the page', async ({ page }) => {
    await open(page, '/3-5');
    await page.getByRole('textbox', { name: 'Your answer' }).fill('As the made-up paper has it');
    await page.getByRole('link', { name: /^Activity/ }).first().click();
    await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
    await page.goBack();
    await clash(page, 3, 5).click();
    await expect(page.getByRole('textbox', { name: 'Your answer' })).toHaveValue('As the made-up paper has it');

    // Characters the server leaves out, as pasted text carries them.
    await page.getByRole('textbox', { name: 'Your answer' }).fill('As the pa\u00adper has it\u200b');
    await press(page, 'Answer');
    await expect(page.getByText('Suggested changes')).toBeVisible();
    await expect(page.getByText('answered elsewhere')).toHaveCount(0);
  });

  test('an answer not taken is said to be, and the typed words stay', async ({ page }) => {
    const [pair] = await (async () => { await open(page); return pairsOf(page); })();
    await page.route('**/api/rule-advice/answer', (route) => route.fulfill({ json: { pair: { ...pair, question: 'Which made-up way now?', answers: ['This', 'That'], said: '' } } }));
    await clash(page, 3, 5).click();
    await page.getByRole('textbox', { name: 'Your answer' }).fill('As the made-up paper has it');
    await press(page, 'Answer');
    await expect(page.getByText('This was answered elsewhere meanwhile.').first()).toBeVisible();
    await expect(row(page, 3)).toContainText('Which made-up way now?');
    await expect(page.getByRole('textbox', { name: 'Your answer' })).toHaveValue('As the made-up paper has it');
  });

  test('an answer under way is still under way when the page is left and opened again', async ({ page, expectError }) => {
    expectError(500, '/api/rule-advice/answer');
    // Each answer waits here until it is let through, or made to fail.
    const waiting = [];
    await page.route('**/api/rule-advice/answer', (route) => { waiting.push(route); });
    const land = async (how) => {
      await expect.poll(() => waiting.length).toBe(1);
      const route = waiting.pop();
      const landed = page.waitForResponse('**/api/rule-advice/answer');
      await how(route);
      await (await landed).finished();
      await page.evaluate(() => new Promise((done) => { setTimeout(done); }));
    };
    const leave = async () => {
      await page.getByRole('link', { name: /^Activity/ }).first().click();
      await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
    };
    const back = async () => {
      await page.goBack();
      await clash(page, 3, 5).click();
    };
    const use = page.getByRole('button', { name: /^Change (both instructions|instruction \d)$/ });
    const working = async (said) => {
      await expect(row(page, 3)).toContainText(`You said “${said}”.`);
      await expect(row(page, 3)).toContainText('Working out new instructions…');
      await expect(use).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Keep both as they are' })).toBeDisabled();
    };

    await open(page, '/3-5');
    await press(page, 'The way the document writes it');
    await leave();
    await back();
    await working('The way the document writes it');
    await land((route) => route.continue());
    await expect(use).toBeVisible();

    await press(page, 'Answer again');
    await page.getByRole('textbox', { name: 'Your answer' }).fill('As the paper has it');
    await press(page, 'Answer');
    await leave();
    await land((route) => route.fulfill({ status: 500, json: { error: 'made to fail' } }));
    await expect(page.getByText('No suggestion yet')).toHaveCount(0);
    await back();
    await expect(row(page, 3)).toContainText('You said “As the paper has it”, but the AI didn’t answer.');
    await expect(use).toHaveCount(0);

    await press(page, 'Try again');
    await leave();
    await land((route) => route.continue());
    await expect(page.getByText('A suggestion is ready')).toHaveCount(0);
    await back();
    await expect(row(page, 3)).toContainText('You said “As the paper has it”.');
    await expect(use).toBeVisible();
  });
});

test.describe('two rules to be made one', () => {
  test.use({ kind: 'merge' });

  test('merging leaves one rule in the upper place, and undo puts both back where they stood', async ({ page }) => {
    await open(page, '/3-5');
    const before = await rows(page).count();
    const was = await page.locator('.rules-list .two-lines').allTextContents();
    await press(page, 'Merge into one instruction');
    await expect(rows(page)).toHaveCount(before - 1);
    await expect(row(page, 3)).toContainText('Two instructions are now this one. Not saved yet.');
    // A rule added above since moves every place down by one.
    await addAsWritten(page, 'Keep the made-up receipts.');
    await press(page, 'Undo');
    await expect(page.locator('.rules-list .two-lines')).toHaveText(['Keep the made-up receipts.', ...was]);
  });
});

test.describe('two rules that say the same', () => {
  test.use({ kind: 'same' });

  test('the line offers one rule, stays out of Activity, and stands beside what is wrong with a rule', async ({ page }) => {
    await open(page);
    const line = row(page, 2).getByRole('button', { name: 'Says the same as instruction 7' });
    await line.click();
    await expect(row(page, 2)).toContainText('If you do nothing, both stay and nothing goes wrong.');
    await expect(page.getByRole('button', { name: 'Merge into one instruction' })).toBeVisible();
    const { rules_need: need } = await (await page.request.get('/api/activity')).json();
    expect(need.some((n) => n.numbers?.includes(7))).toBe(false);

    await store(page, { top: ['Keep titles short and in plain words. Remind me a week before a bill is due.'] });
    await page.reload();
    await expect(row(page, 1).getByRole('button', { name: /Can’t work/ })).toBeVisible();
    await expect(row(page, 1).getByRole('button', { name: /Says the same as instruction/ })).toBeVisible();
    await expect(row(page, 1)).toHaveClass(/has-bad/);
  });
});

test.describe('three rules in one clash', () => {
  test.use({ kind: 'three' });

  test('once one pair is settled the others wait for the save', async ({ page }) => {
    await open(page, '/3-5');
    await expect(row(page, 10).getByRole('button', { name: /Clashes with instruction/ })).toHaveCount(2);
    await press(page, 'Change both instructions');
    await expect(row(page, 10)).toContainText('The clash with instructions 3 and 5 is checked again when you save.');
    await expect(row(page, 3)).toContainText('The clash with instruction 10 is checked again when you save.');
    await save(page);
    await expect(page.getByText('is checked again when you save')).toHaveCount(0);
    await expect(page.getByText('Not saved yet')).toHaveCount(0);
  });
});

test.describe('a clash whose rule cannot work', () => {
  test.use({ kind: 'cantwork' });

  test('only the clash is said of it until the two are kept', async ({ page }) => {
    await open(page);
    await expect(clash(page, 9, 10)).toBeVisible();
    await expect(row(page, 9).getByRole('button', { name: /Can’t work/ })).toHaveCount(0);
    await expect(row(page, 9)).not.toHaveClass(/has-bad/);
    await clash(page, 9, 10).click();
    await press(page, 'Keep both as they are');
    await expect(row(page, 9).getByRole('button', { name: /Can’t work/ })).toBeVisible();
    await expect(row(page, 9)).toHaveClass(/has-bad/);
    await expect(row(page, 9)).toContainText('You kept this and instruction 10 as they are. Instruction 9 wins.');
  });
});

test.describe('what an address names', () => {
  test.use({ kind: 'change' });

  test('a rule, a collection rule and an attribute are opened on what is wrong with them', async ({ page }) => {
    const { rules_need: need } = await (await page.request.get('/api/activity')).json();
    const of = (list) => need.find((n) => n.list === list && n.numbers.length < 2);
    await open(page, `/${of('filing').id}`);
    await expect(row(page, 9).getByRole('button', { name: /Can’t work/ })).toHaveAttribute('aria-expanded', 'true');
    await expect(row(page, 9)).toBeInViewport();

    await page.goto(`/#/settings/collections/${of('collection').numbers[0]}`);
    const opened = page.getByRole('button', { name: /Can’t work/ });
    await expect(opened).toHaveAttribute('aria-expanded', 'true');
    await expect(opened).toBeInViewport();

    await page.goto(`/#/settings/attributes/${of('attribute').id}`);
    await expect(page.getByRole('button', { name: /Can’t work/ })).toHaveAttribute('aria-expanded', 'true');

    await open(page, '/99999-4');
    await expect(clash(page, 3, 5)).toHaveAttribute('aria-expanded', 'false');
    await expect(page.locator('.clash-says')).toHaveCount(0);
  });
});
