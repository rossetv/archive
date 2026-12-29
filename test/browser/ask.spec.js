const { test, expect } = require('./support/fixtures');
const { openDetails } = require('./support/helpers');

// gpt-6-luna has a known price, so the estimates carry one.
const PRICED = ['-attributes', 'settings', '-model', 'gpt-6-luna'];
test.use({ standinFlags: PRICED, ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const LONG = 30_000;
const COUNTRY = 'I want all documents to have an attribute with their country of issue';
const BRITISH = 'Always write in British English';
// Asked in words, as the box takes it.
const ORIGIN = 'I want all documents to be classified whether they’re a digital born document, or scanned document';
// The ideas, each where what it adds will stand.
const country = (page) => page.getByRole('button', { name: /^Country of issue/ });
const british = (page) => page.getByRole('button', { name: 'Add this', exact: true });

const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => (await window.appModule('api.js')).api[m](p, b), [method, path, body]);
const attributes = async (page) => (await api(page, 'get', '/api/attributes')).attributes;
const byName = async (page, name) => (await attributes(page)).filter((a) => a.name === name);
const rules = async (page) => (await api(page, 'get', '/api/rules')).rules.map((r) => r.text);

const box = (page) => page.getByRole('textbox', { name: 'Tell Archive how to file, in your own words' });
const card = (page) => page.getByRole('region', { name: 'What the AI suggests' });
const main = (page) => card(page).locator('.acts .btn.primary');
const filed = (page) => card(page).getByRole('radio', { name: /^Also/ });
// The radios stand unseen: their words are what a person presses.
const chooseFiled = (page) => card(page).getByText(/^Also (the|those)/).click();
const chooseNew = (page) => card(page).getByText('New ones', { exact: true }).click();
const toast = (page, text) => page.locator('.toasts .toast').filter({ hasText: text });
// An offer to go through the filed documents stands under the line.
const offered = (page, text) => page.locator('.rp-offer').filter({ hasText: text });
const press = (page, name) => page.getByRole('button', { name, exact: true }).click();

async function home(page) {
  await page.goto('/#/settings/rules');
  await expect(box(page)).toBeVisible();
}
async function request(page, words) {
  await box(page).fill(words);
  await box(page).press('Enter');
}
// The requests of one kind the page sends, as they are sent.
function sent(page, path) {
  const bodies = [];
  page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname === path) bodies.push(r.postDataJSON()); });
  return bodies;
}

test('pressing "new ones" while the cost is still worked out frees the button', async ({ page }) => {
  await home(page);
  let free;
  const costed = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/reprocess/estimate', async (route) => { await costed; await route.fallback(); });
  await request(page, ORIGIN);
  await expect(main(page)).toBeDisabled();
  await chooseNew(page);
  await expect(main(page)).toBeEnabled();
  await expect(main(page)).toHaveText('Turn on');
  free();
});

test('a suggested attribute is added and the filed ones are gone through at the cost on the button', async ({ page }) => {
  await home(page);
  const starts = sent(page, '/api/reprocess');
  await request(page, COUNTRY);
  await expect(card(page).getByLabel('Name', { exact: true })).toHaveValue('Country of issue');
  await expect(filed(page)).not.toBeChecked();
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/^Add and start · (about \$|less than \$)/);
  await main(page).click();
  await expect(page.locator('.job').filter({ hasText: 'Nothing for Country of issue was found' })).toBeVisible({ timeout: LONG });
  await expect(box(page)).toHaveValue('');
  const [country] = await byName(page, 'Country of issue');
  expect(starts.map((s) => s.subjects)).toEqual([[{ key: country.key, way: 'fill' }]]);
});

test('for new documents only, nothing is started on the filed ones', async ({ page }) => {
  await home(page);
  const starts = sent(page, '/api/reprocess');
  await request(page, COUNTRY);
  await expect(main(page)).toHaveText('Add');
  await main(page).click();
  await expect(toast(page, 'Country of issue added for new documents')).toBeVisible();
  expect(await byName(page, 'Country of issue')).toHaveLength(1);
  expect(starts).toEqual([]);
});

test('origin is turned on, its values renamed, and the filed ones chosen since they cost nothing', async ({ page }) => {
  // Every sample document is gone through, which a slow machine needs longer for.
  test.slow();
  await home(page);
  let answer;
  let free;
  const answered = new Promise((resolve) => { answer = resolve; });
  const costed = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/rule-request', async (route) => { await answered; await route.continue(); });
  await page.route('**/api/reprocess/estimate', async (route) => { await costed; await route.continue(); });
  await request(page, ORIGIN);
  // The keyboard waits in the box, so the card that comes takes it.
  await box(page).focus();
  answer();
  // Until the cost says the filed ones cost nothing, a press would leave them out: the button waits.
  await expect(card(page)).toBeFocused();
  await expect(main(page)).toBeDisabled();
  await page.keyboard.press('Enter');
  free();
  await expect(filed(page)).toBeChecked();
  await expect(card(page).getByText('Costs nothing.')).toBeVisible();
  await expect(main(page)).toBeFocused();
  await card(page).getByLabel('Or', { exact: true }).fill('From paper');
  await expect(main(page)).toHaveText('Turn on and start');
  await main(page).click();
  await expect(page.locator('.job').filter({ hasText: 'Origin is filled in' })).toBeVisible({ timeout: 2 * LONG });
  const [origin] = await byName(page, 'Origin');
  expect(origin.on).toBe(true);
  expect(origin.values.map((v) => v.name)).toEqual(['Digital-born', 'From paper']);
});

test('an instruction is two presses of Enter, goes to the top and asks no cost unless the filed ones are chosen', async ({ page }) => {
  await home(page);
  const estimates = sent(page, '/api/reprocess/estimate');
  await request(page, BRITISH);
  await expect(card(page).getByLabel('Instruction')).toHaveValue(/British English/);
  await expect(main(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(toast(page, 'Instruction added for new documents')).toBeVisible();
  expect((await rules(page))[0]).toMatch(/British English/);
  expect(estimates).toEqual([]);
});

test('the button waits for the cost of the words as they now are', async ({ page }) => {
  await home(page);
  await request(page, BRITISH);
  const words = card(page).getByLabel('Instruction');
  await expect(words).toBeVisible();
  const estimates = sent(page, '/api/reprocess/estimate');
  let free;
  let held = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/reprocess/estimate', async (route) => { await held; await route.continue(); });
  await chooseFiled(page);
  await expect(main(page)).toBeDisabled();
  free();
  await expect(main(page)).toBeEnabled();
  held = new Promise((resolve) => { free = resolve; });
  await words.fill('Write titles in British English.');
  await expect(main(page)).toBeDisabled();
  free();
  await expect(main(page)).toBeEnabled();
  expect(estimates.at(-1).subjects).toEqual([{ rules: ['Write titles in British English.'] }]);
});

test('one question leads to two parts, and one left out is not added', async ({ page }) => {
  await home(page);
  const requests = sent(page, '/api/rule-request');
  await request(page, 'sort out the car stuff');
  await expect(page.locator('.ask-q')).toContainText('What would help you most with the car documents?');
  await expect(page.locator('.ask-q')).toBeFocused();
  await press(page, 'Say which car each one is about');
  await expect(card(page).getByRole('heading', { name: 'A new detail' })).toBeVisible();
  expect(requests.at(-1).asked).toEqual([{ question: 'What would help you most with the car documents?', answer: 'Say which car each one is about' }]);
  let free;
  const held = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/reprocess/estimate', async (route) => { await held; await route.fallback(); });
  await chooseFiled(page);
  await press(page, 'Leave out: A new detail');
  await expect(card(page).getByLabel('Name', { exact: true })).toHaveCount(0);
  // With its cost asked again the button waits, and Enter must not drop the card.
  await expect(card(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(card(page)).toBeVisible();
  free();
  await chooseNew(page);
  await main(page).click();
  await expect(toast(page, 'Instruction added for new documents')).toBeVisible();
  expect((await rules(page))[0]).toMatch(/^Tag every document about a car/);
  expect(await byName(page, 'Car')).toEqual([]);
});

test('a second question carries both answers', async ({ page }) => {
  await home(page);
  const asked = [];
  await page.route('**/api/rule-request', async (route) => {
    asked.push(route.request().postDataJSON().asked);
    const question = ['First?', 'Second?'][asked.length - 1];
    await route.fulfill({ json: question ? { cannot: '', question, answers: ['Yes'], attribute: null, instruction: '' } : { cannot: '', question: '', answers: [], attribute: null, instruction: 'Be brief.' } });
  });
  await request(page, 'help');
  await press(page, 'Yes');
  await expect(page.locator('.ask-q')).toContainText('Second?');
  await page.getByLabel('Your own answer').fill('Only titles');
  await press(page, 'Answer');
  await expect(card(page).getByLabel('Instruction')).toHaveValue('Be brief.');
  expect(asked.at(-1)).toEqual([{ question: 'First?', answer: 'Yes' }, { question: 'Second?', answer: 'Only titles' }]);
});

test('an attribute that is off is turned on, never made twice, and said with what filing cannot do', async ({ page }) => {
  await home(page);
  const before = (await attributes(page)).length;
  await request(page, 'remind me by email');
  await expect(page.getByRole('status').filter({ hasText: 'can’t send reminders' }).first()).toBeVisible();
  await expect(card(page).locator('.known b')).toHaveText('Due');
  await expect(main(page)).toHaveText('Turn on');
  await main(page).click();
  await expect(toast(page, 'Due is on for new documents')).toBeVisible();
  const after = await attributes(page);
  expect(after).toHaveLength(before);
  expect(after.find((a) => a.name === 'Due').on).toBe(true);
});

test('a deleted default is put back and turned on', async ({ page }) => {
  await home(page);
  const [due] = await byName(page, 'Due');
  await api(page, 'del', `/api/attributes/${due.key}?confirm=1`);
  await request(page, 'show when a bill has to be paid');
  await expect(card(page).locator('.known .badge')).toHaveText('Deleted');
  await expect(card(page)).toContainText('You had this detail and deleted it.');
  await expect(card(page)).not.toContainText('only turned off');
  await expect(main(page)).toHaveText('Put back');
  await main(page).click();
  await expect(toast(page, 'Due is back for new documents')).toBeVisible();
  expect((await byName(page, 'Due'))[0]).toMatchObject({ key: due.key, on: true });
});

test('a changed rule shows what is new, and one changed elsewhere meanwhile is not written over', async ({ page, expectError }) => {
  await home(page);
  const [type] = await byName(page, 'Type');
  await request(page, 'call every bill an invoice');
  await expect(card(page).getByText('New in it: “Call every bill an Invoice.”')).toBeVisible();
  const typed = await card(page).getByLabel('Rule').inputValue();
  await api(page, 'patch', `/api/attributes/${type.key}`, { rule: 'One word for what it is.' });
  expectError(409, `/api/attributes/${type.key}`);
  await main(page).click();
  await expect(card(page).getByText('This rule has changed since. Look at it again.')).toBeVisible();
  await expect(card(page).getByText('It now says: “One word for what it is.”')).toBeVisible();
  await expect(card(page).getByLabel('Rule')).toHaveValue(typed);
  expect((await byName(page, 'Type'))[0].rule).toBe('One word for what it is.');
  await main(page).click();
  await expect(toast(page, 'Type’s rule changed for new documents')).toBeVisible();
  expect((await byName(page, 'Type'))[0].rule).toBe(typed);
});

test('a start that is refused keeps what was added, says so and offers the filed ones again', async ({ page, expectError }) => {
  await home(page);
  await page.route('**/api/reprocess', (route) => (route.request().method() === 'POST' ? route.fulfill({ status: 409, json: { error: 'already_running' } }) : route.continue()));
  expectError(409, '/api/reprocess');
  await request(page, COUNTRY);
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/and start/);
  await main(page).click();
  await expect(offered(page, 'Country of issue added, but nothing was started on the filed documents').getByRole('button', { name: 'Fill in' })).toBeVisible();
  expect(await byName(page, 'Country of issue')).toHaveLength(1);
});

test('a request that fails keeps the words, which can be added as written', async ({ page, standin }) => {
  await home(page);
  await standin.control('/ai', { mode: 'error500' });
  await request(page, 'Keep titles short');
  await expect(page.getByRole('alert').filter({ hasText: 'The AI didn’t answer.' })).toBeVisible({ timeout: LONG });
  await expect(box(page)).toHaveValue('Keep titles short');
  await press(page, 'Add it as written');
  await expect(page.getByText('Added for new documents').first()).toBeVisible();
  expect((await rules(page))[0]).toBe('Keep titles short');
});

test('with no working key what is typed is added word for word, and nothing is asked', async ({ page, standin }) => {
  await home(page);
  await standin.control('/ai', { mode: 'badkey' });
  await api(page, 'post', '/api/settings/ai/test', { provider: 'openai' });
  await home(page);
  await page.reload();
  const requests = sent(page, '/api/rule-request');
  await expect(page.getByText('No AI is working, so what you write is added word for word.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add this instruction' })).toBeVisible();
  await box(page).fill('Keep titles short');
  await press(page, 'Add this instruction');
  await expect(page.getByText('Added for new documents').first()).toBeVisible();
  expect((await rules(page))[0]).toBe('Keep titles short');
  expect(requests).toEqual([]);
});

test('full lists say what to do and block the button', async ({ page }) => {
  await home(page);
  const { version, rules: have } = await api(page, 'get', '/api/rules');
  await api(page, 'put', '/api/rules', { version, rules: [...have, ...Array.from({ length: 40 - have.length }, (_, i) => ({ text: `Rule of thumb ${i}` }))] });
  for (let n = (await api(page, 'get', '/api/attributes')).on; n < 12; n += 1) {
    await api(page, 'post', '/api/attributes', { name: `Spare ${n}`, kind: 'text', rule: 'A few words.' });
  }
  await page.reload();
  await request(page, BRITISH);
  await expect(card(page).getByRole('alert')).toHaveText('You have all 40 instructions. Delete one to add this.');
  await expect(main(page)).toBeDisabled();
  await request(page, COUNTRY);
  await expect(card(page).getByRole('alert')).toHaveText('Twelve details are on already. Turn one off to add this.');
  await expect(main(page)).toBeDisabled();
});

test('typed words are asked about on leaving and are still there after a reload', async ({ page }) => {
  await home(page);
  await box(page).fill('Call it what the letter calls it');
  await press(page, 'Close');
  await press(page, 'Keep editing');
  await expect(box(page)).toHaveValue('Call it what the letter calls it');
  // On a phone the question's own step in the history goes back now, which would cancel a reload.
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);
  page.once('dialog', (d) => d.accept());
  await page.reload();
  await expect(box(page)).toHaveValue('Call it what the letter calls it');
});

test('a question or a suggestion that waits is asked about on leaving', async ({ page }) => {
  await home(page);
  await request(page, BRITISH);
  await expect(card(page)).toBeVisible();
  await box(page).fill('');
  await expect(card(page)).toHaveCount(0);
  await request(page, 'sort out the car stuff');
  await expect(page.locator('.ask-q')).toBeVisible();
  await press(page, 'Close');
  await expect(page.getByText('Leave without saving?')).toBeVisible();
});

test('closing asks nothing about a suggestion for an idea that was only pressed', async ({ page }) => {
  await home(page);
  await country(page).click();
  await expect(card(page)).toBeVisible();
  await press(page, 'Close');
  await expect(card(page)).toHaveCount(0);
  await expect(page.getByText('Leave without saving?')).toHaveCount(0);
});

test('the way to add the words as they are is there while anything waits', async ({ page, standin }) => {
  await home(page);
  const asWritten = (name) => page.getByRole('button', { name, exact: true });
  await box(page).fill('Keep titles short');
  await expect(asWritten('Add as written')).toBeVisible();
  await request(page, 'sort out the car stuff');
  await expect(asWritten('Add it as written')).toBeVisible();
  await press(page, 'Never mind');
  await request(page, BRITISH);
  await expect(asWritten('Use my own words')).toBeVisible();
  await press(page, 'Not now');
  await request(page, COUNTRY);
  await expect(asWritten('Use my own words')).toBeVisible();
  await press(page, 'Not now');
  const free = await hold(page, '**/api/rule-request');
  await request(page, 'Keep titles short');
  await expect(asWritten('Add it as written')).toBeVisible();
  free();
  await expect(card(page)).toBeVisible();
  await press(page, 'Not now');
  await page.unroute('**/api/rule-request');
  await standin.control('/ai', { mode: 'error500' });
  await request(page, 'Keep titles short');
  await expect(page.getByRole('alert').filter({ hasText: 'The AI didn’t answer.' })).toBeVisible({ timeout: LONG });
  await expect(asWritten('Add it as written')).toBeVisible();
  expect((await rules(page)).includes('Keep titles short')).toBe(false);
});

test('with no working AI the sheet is first shown where it stays, under what the line says', async ({ page, standin }) => {
  await home(page);
  await standin.control('/ai', { mode: 'badkey' });
  await api(page, 'post', '/api/settings/ai/test', { provider: 'openai' });
  await page.goto('/#/library');
  // Asked for again before the page has left it, Filing would stay as it is and read nothing.
  await expect(page.locator('.l-desk [data-key="all"]')).toBeVisible();
  const free = await hold(page, '**/api/rule-advice?list=filing');
  const read = page.waitForResponse('**/api/rules');
  await page.goto('/#/settings/rules');
  await (await read).finished();
  const sheet = page.locator('.sheet-of');
  // The sheet waits for the same read: shown before it, the line under it would push it down.
  await expect(sheet).toBeHidden();
  free();
  await expect(page.getByText('No AI is working, so what you write is added word for word.')).toBeVisible();
  await expect(sheet).toBeVisible();
  const at = (await sheet.boundingBox()).y;
  const hint = await page.locator('.tell-line > .hint').boundingBox();
  expect(at).toBeGreaterThanOrEqual(hint.y + hint.height);
});

test('with no known price the cost is said to be unknown and the button carries no figure', async ({ page }) => {
  await home(page);
  await page.route('**/api/reprocess/estimate', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), known: false, cost: '' } });
  });
  await request(page, COUNTRY);
  await chooseFiled(page);
  await expect(card(page).getByText('The cost isn’t known:')).toBeVisible();
  await expect(main(page)).toHaveText('Add and start');
});

// Holds every answer of a path until the returned function is called.
async function hold(page, path) {
  let free;
  const held = new Promise((resolve) => { free = resolve; });
  await page.route(path, async (route) => { await held; await route.fallback(); });
  return free;
}
const clickAt = async (page, locator) => {
  const at = await locator.boundingBox();
  await page.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
};

test('nothing in the box can be pressed or typed while an add is being stored', async ({ page }) => {
  await home(page);
  const starts = sent(page, '/api/reprocess');
  await request(page, COUNTRY);
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/and start/);
  const free = await hold(page, '**/api/attributes');
  await main(page).click();
  await clickAt(page, card(page).getByRole('button', { name: 'Not now' }));
  await clickAt(page, box(page));
  await page.keyboard.type(' and more');
  await expect(card(page)).toBeVisible();
  await expect(box(page)).toHaveValue(COUNTRY);
  free();
  await expect.poll(() => starts.length).toBe(1);
  await expect(box(page)).toHaveValue('');
});

test('words added as written cannot be typed over while they are stored', async ({ page }) => {
  await home(page);
  await box(page).fill('Keep titles short');
  const free = await hold(page, '**/api/rules/add');
  await press(page, 'Add as written');
  await clickAt(page, box(page));
  await page.keyboard.type(' and more');
  await expect(box(page)).toHaveValue('Keep titles short');
  free();
  await expect(page.getByText('Added for new documents').first()).toBeVisible();
  expect((await rules(page))[0]).toBe('Keep titles short');
});

test('where the instruction of two parts is not stored, the filling of the attribute is still offered', async ({ page, expectError }) => {
  await home(page);
  const starts = sent(page, '/api/reprocess');
  await request(page, 'sort out the car stuff');
  await press(page, 'Say which car each one is about');
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/and start/);
  await page.route('**/api/rules/add', (r) => r.fulfill({ status: 500, json: { error: 'no room left' } }));
  expectError(500, '/api/rules/add');
  await main(page).click();
  await expect(card(page).getByRole('alert')).toContainText('Car is added, but the instruction isn’t.');
  await expect(offered(page, 'Car is added, but nothing was started on the filed documents').getByRole('button', { name: 'Fill in' })).toBeVisible();
  expect(starts).toEqual([]);
});

test('an add whose answer is lost does not claim that nothing was added', async ({ page, expectError }) => {
  await home(page);
  await page.route('**/api/rules/add', (r) => r.abort('connectionreset'));
  expectError(0, '/api/rules/add');
  await box(page).fill('Keep titles short');
  await press(page, 'Add as written');
  await expect(page.getByRole('alert').filter({ hasText: 'No answer came back.' })).toBeVisible();
});

test('Enter in the box leaves a suggestion and what was edited in it', async ({ page }) => {
  await home(page);
  const requests = sent(page, '/api/rule-request');
  await request(page, BRITISH);
  await card(page).getByLabel('Instruction').fill('Words edited in the card.');
  await box(page).press('Enter');
  // A key handled: nothing is on its way.
  await expect(card(page).getByLabel('Instruction')).toHaveValue('Words edited in the card.');
  expect(requests).toHaveLength(1);
});

// Fills the list of instructions up to the 40 it takes.
async function fillInstructions(page) {
  const { version, rules: have } = await api(page, 'get', '/api/rules');
  await api(page, 'put', '/api/rules', { version, rules: [...have, ...Array.from({ length: 40 - have.length }, (_, i) => ({ text: `Rule of thumb ${i}` }))] });
}

test('a suggestion that was edited stays while something else is typed in the box, and those words outlive the add', async ({ page }) => {
  await home(page);
  await request(page, BRITISH);
  const words = card(page).getByLabel('Instruction');
  await words.fill('Words edited in the card.');
  await box(page).fill('');
  await country(page).click();
  await expect(words).toHaveValue('Words edited in the card.');
  await expect(page.getByText('press “Not now”')).toBeVisible();
  const typed = await box(page).inputValue();
  await main(page).click();
  await expect(toast(page, 'Instruction added for new documents')).toBeVisible();
  await expect(box(page)).toHaveValue(typed);
});

test('a suggestion nobody edited goes as the box is typed in', async ({ page }) => {
  await home(page);
  await request(page, BRITISH);
  await expect(card(page)).toBeVisible();
  await box(page).pressSequentially('!');
  await expect(card(page)).toHaveCount(0);
});

test('a name in a suggestion is no longer than the server takes', async ({ page }) => {
  await home(page);
  await request(page, COUNTRY);
  const name = card(page).getByLabel('Name', { exact: true });
  await name.fill('');
  await name.pressSequentially('n'.repeat(45));
  await expect(name).toHaveValue('n'.repeat(40));
});

test('an add that is never answered gives the box back', async ({ page, expectError }) => {
  await page.clock.install();
  // The browser's own time limit does not follow the test's clock.
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
  await home(page);
  const hang = (route) => (route.request().method() === 'POST' ? null : route.fallback());
  await page.route('**/api/rules/add', hang);
  await page.route('**/api/attributes', hang);
  expectError(0, '/api/rules/add');
  expectError(0, '/api/attributes');
  const lost = page.getByRole('alert').filter({ hasText: 'may or may not have been' });
  await box(page).fill('Keep titles short');
  await press(page, 'Add as written');
  await page.clock.runFor(61_000);
  await expect(lost).toBeVisible();
  await request(page, COUNTRY);
  await main(page).click();
  await page.clock.runFor(61_000);
  await expect(card(page).getByRole('alert')).toContainText('may or may not have been');
  await expect(main(page)).toBeEnabled();
});

test('after an add and start that failed, the keyboard is on the card, and what was done is said', async ({ page, expectError }) => {
  await home(page);
  await request(page, 'remind me by email');
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/and start/);
  await page.route('**/api/attributes/*', (r) => r.fulfill({ status: 500, json: { error: 'no room left' } }));
  expectError(500, '/api/attributes/due');
  let free;
  const held = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/reprocess/estimate', async (route) => { await held; await route.fallback(); });
  await main(page).focus();
  await page.keyboard.press('Enter');
  await expect(card(page).getByRole('alert')).toContainText('room left');
  await expect(card(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(card(page).getByRole('alert')).toContainText('room left');
  free();
});

test('an attribute turned on without its instruction is said to be on', async ({ page, expectError }) => {
  await home(page);
  await page.route('**/api/rule-request', (r) => r.fulfill({ json: { cannot: '', question: '', answers: [], attribute: { do: 'turn_on', key: 'due', name: 'Due', kind: 'date', rule: 'When it has to be paid.', was: 'When it has to be paid.' }, instruction: 'Be brief.' } }));
  await page.route('**/api/attributes/*', (r) => r.fulfill({ json: {} }));
  await page.route('**/api/rules/add', (r) => r.fulfill({ status: 500, json: { error: 'no room left' } }));
  expectError(500, '/api/rules/add');
  await request(page, 'remind me');
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/and start/);
  await main(page).click();
  await expect(card(page).getByRole('alert')).toContainText('Due is on, but the instruction isn’t added.');
  await expect(offered(page, 'Due is on, but nothing was started on the filed documents')).toBeVisible();
});

// A line of the sheet, opened for writing.
const openLine = async (page, n) => {
  await page.getByRole('button', { name: new RegExp(`^Change line ${n}: `) }).click();
  return page.locator('.sheet-of').getByRole('textbox', { name: 'Instruction', exact: true });
};

test('an idea the sheet already has is not offered, until its line is deleted', async ({ page }) => {
  await home(page);
  await expect(british(page)).toBeVisible();
  await box(page).fill(BRITISH);
  await press(page, 'Add as written');
  await expect(country(page)).toBeVisible();
  await expect(british(page)).toHaveCount(0);
  await page.reload();
  await expect(country(page)).toBeVisible();
  await expect(british(page)).toHaveCount(0);
  await openLine(page, 1);
  await press(page, 'Delete');
  await expect(british(page)).toBeVisible();
});

test('an answer that arrives while something else is typed takes neither the keyboard nor the next key', async ({ page }) => {
  await home(page);
  const adds = sent(page, '/api/rules/add');
  for (const [line, words, arrived] of [[1, BRITISH, card(page)], [2, 'sort out the car stuff', page.getByRole('region', { name: 'A question' })]]) {
    const free = await hold(page, '**/api/rule-request');
    await request(page, words);
    const typing = await openLine(page, line);
    await typing.fill('One');
    free();
    await expect(arrived).toBeVisible();
    await page.keyboard.type(' and two');
    await expect(typing).toHaveValue('One and two');
    await press(page, 'Cancel');
    await page.unroute('**/api/rule-request');
  }
  expect(adds).toEqual([]);
});

test('an add that ends while something else is typed leaves the keyboard there', async ({ page, expectError }) => {
  await home(page);
  expectError(500, '/api/rules/add');
  for (const fails of [true, false]) {
    let free;
    const held = new Promise((resolve) => { free = resolve; });
    await page.route('**/api/rules/add', async (route) => {
      await held;
      if (fails) await route.fulfill({ status: 500, json: { error: 'no room left' } });
      else await route.fallback();
    });
    await box(page).fill('Keep titles short');
    await press(page, 'Add as written');
    const typing = await openLine(page, 2);
    await typing.fill('One');
    free();
    if (fails) await expect(page.getByRole('alert').filter({ hasText: 'o room left' })).toBeVisible();
    else await expect(page.getByText('Added for new documents').first()).toBeVisible();
    await page.keyboard.type(' and two');
    await expect(page.locator(':focus')).toHaveValue('One and two');
    await expect(box(page)).not.toBeFocused();
    await page.unroute('**/api/rules/add');
    await press(page, 'Cancel');
  }
});

test('a card that says a list is full comes right when a line is deleted', async ({ page }) => {
  await home(page);
  await fillInstructions(page);
  await page.reload();
  await request(page, BRITISH);
  const why = card(page).getByRole('alert');
  await expect(why).toContainText('Delete one');
  await openLine(page, 40);
  await press(page, 'Delete');
  await expect(why).toHaveCount(0);
  await expect(main(page)).toBeEnabled();
});

test('an attribute the box turned on is offered on a document without a reload', async ({ page }) => {
  await home(page);
  const [{ id }] = (await api(page, 'get', '/api/documents')).documents;
  await request(page, 'remind me by email');
  await main(page).click();
  await expect(toast(page, 'Due is on for new documents')).toBeVisible();
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: 'Add attribute' }).click();
  await expect(page.getByRole('menuitem', { name: 'Due' })).toBeVisible();
});

test('choosing which documents is no edit, so the card still goes as the box is typed in', async ({ page }) => {
  await home(page);
  await request(page, COUNTRY);
  await chooseFiled(page);
  await chooseNew(page);
  await box(page).pressSequentially('!');
  await expect(card(page)).toHaveCount(0);
});

test('a card for an attribute of the household’s own shows its rule once', async ({ page }) => {
  await home(page);
  const made = await api(page, 'post', '/api/attributes', { name: 'Vehicle', kind: 'text', rule: 'The car it is about.' });
  await api(page, 'patch', `/api/attributes/${made.key}`, { on: false });
  await page.route('**/api/rule-request', (r) => r.fulfill({ json: { cannot: '', question: '', answers: [], attribute: { do: 'turn_on', key: made.key, name: 'Vehicle', kind: 'text', rule: made.rule, was: made.rule }, instruction: '' } }));
  await request(page, 'say which car');
  await expect(card(page).getByLabel('Rule')).toHaveValue('The car it is about.');
  await expect(card(page).getByText('The car it is about.', { exact: true })).toHaveCount(1);
});

test('a rule put back to what it was cannot be pressed as a change', async ({ page }) => {
  await home(page);
  const [type] = await byName(page, 'Type');
  await request(page, 'call every bill an invoice');
  const rule = card(page).getByLabel('Rule');
  const suggested = await rule.inputValue();
  await rule.fill(type.rule);
  await expect(main(page)).toBeDisabled();
  await expect(card(page).getByRole('alert')).toHaveText('The rule is as it was, so there is nothing to change.');
  await rule.fill(suggested);
  await expect(main(page)).toBeEnabled();
  await expect(card(page).getByRole('alert')).toHaveCount(0);
});

test('an answer in one’s own words stays while the box is typed in, and goes with the question’s words', async ({ page }) => {
  await home(page);
  const requests = sent(page, '/api/rule-request');
  await request(page, 'sort out the car stuff');
  const own = page.getByLabel('Your own answer');
  await own.fill('Only the insurance');
  await box(page).fill('something else');
  await box(page).press('Enter');
  await expect(own).toHaveValue('Only the insurance');
  await expect(page.getByText('press “Never mind”')).toBeVisible();
  expect(requests).toHaveLength(1);
  await press(page, 'Answer');
  await expect.poll(() => requests.length).toBe(2);
  expect(requests[1].text).toBe('sort out the car stuff');
  await expect(card(page)).toBeVisible();
  await expect(box(page)).toHaveValue('something else');
});

test('a request refused for a spend limit says so, and what to do', async ({ page }) => {
  await home(page);
  const summary = 'OpenAI has reached a spend limit you set; raise or remove it at OpenAI, then press Test in Settings, AI.';
  await page.route('**/api/health', (route) => route.fulfill({ json: { parts: [{ key: 'ai', title: 'AI', state: 'bad', summary, link: '#/settings/ai' }], todo: [] } }));
  await page.route('**/api/rule-request', (route) => route.fulfill({ json: { failed: true, fault: 'billing' } }));
  await request(page, 'Keep titles short');
  await expect(page.getByRole('alert').filter({ hasText: 'The AI account has reached a spend limit. Get the limit raised at your provider or wait until it starts anew, then press Test in Settings, AI.' })).toBeVisible();
});
