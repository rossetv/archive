const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, openDetails } = require('./support/helpers');

// gpt-6-luna has a known price, so the estimates carry one.
const PRICED = ['-attributes', 'settings', '-model', 'gpt-6-luna'];
test.use({ standinFlags: PRICED, ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const LONG = 30_000;
const COUNTRY = 'I want all documents to have an attribute with their country of issue';
const BRITISH = 'Always write in British English';

const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => (await window.appModule('api.js')).api[m](p, b), [method, path, body]);
const attributes = async (page) => (await api(page, 'get', '/api/attributes')).attributes;
const byName = async (page, name) => (await attributes(page)).filter((a) => a.name === name);
const rules = async (page) => (await api(page, 'get', '/api/rules')).rules.map((r) => r.text);

const box = (page) => page.getByRole('textbox', { name: 'What should the AI do with your documents?' });
const card = (page) => page.getByRole('region', { name: 'What the AI suggests' });
const main = (page) => card(page).locator('.suggest-foot .btn.primary');
const filed = (page) => card(page).getByRole('radio', { name: /already filed/ });
const toast = (page, text) => page.locator('.toasts .toast').filter({ hasText: text });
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

test('a suggested attribute is added and the filed ones are gone through at the cost on the button', async ({ page }) => {
  await home(page);
  const starts = sent(page, '/api/reprocess');
  await request(page, COUNTRY);
  await expect(card(page).getByLabel('Name', { exact: true })).toHaveValue('Country of issue');
  await expect(filed(page)).not.toBeChecked();
  await filed(page).check();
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
  await press(page, 'Digital or scanned');
  await box(page).press('Enter');
  await expect(filed(page)).toBeChecked();
  await expect(card(page).getByText('Costs nothing.')).toBeVisible();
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
  await filed(page).check();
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
  await expect(page.getByRole('heading', { name: 'What would help you most with the car documents?' })).toBeFocused();
  await press(page, 'Say which car each one is about');
  await expect(card(page).getByText('Suggested: an attribute and an instruction')).toBeVisible();
  expect(requests.at(-1).asked).toEqual([{ question: 'What would help you most with the car documents?', answer: 'Say which car each one is about' }]);
  let free;
  const held = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/reprocess/estimate', async (route) => { await held; await route.fallback(); });
  await filed(page).check();
  await press(page, 'Leave out: New attribute');
  await expect(card(page).getByText('Suggested: an instruction')).toBeVisible();
  // With its cost asked again the button waits, and Enter must not drop the card.
  await expect(card(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(card(page)).toBeVisible();
  free();
  await card(page).getByRole('radio', { name: 'New ones from now on' }).check();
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
  await expect(page.getByRole('heading', { name: 'Second?' })).toBeVisible();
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
  await expect(card(page).getByText('Suggested: turn on Due')).toBeVisible();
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
  await expect(card(page).getByText('Suggested: put back Due')).toBeVisible();
  await expect(card(page).locator('.known .badge')).toHaveText('Deleted');
  await expect(card(page)).toContainText('You had this attribute and deleted it.');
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
  await filed(page).check();
  await expect(main(page)).toHaveText(/and start/);
  await main(page).click();
  await expect(toast(page, 'Country of issue added, but nothing was started on the filed documents')).toBeVisible();
  await expect(page.getByRole('button', { name: /filed ones? too$/ })).toBeVisible();
  expect(await byName(page, 'Country of issue')).toHaveLength(1);
});

test('a request that fails keeps the words, which can be added as written', async ({ page, standin }) => {
  await home(page);
  await standin.control('/ai', { mode: 'error500' });
  await request(page, 'Keep titles short');
  await expect(page.getByRole('alert').filter({ hasText: 'The AI didn’t answer.' })).toBeVisible({ timeout: LONG });
  await expect(box(page)).toHaveValue('Keep titles short');
  await press(page, 'Add as written');
  await expect(toast(page, 'Added for new documents')).toBeVisible();
  expect((await rules(page))[0]).toBe('Keep titles short');
});

test('with no working key what is typed is added word for word, and nothing is asked', async ({ page, standin }) => {
  await home(page);
  await standin.control('/ai', { mode: 'badkey' });
  await api(page, 'post', '/api/settings/ai/test', { provider: 'openai' });
  await home(page);
  await page.reload();
  const requests = sent(page, '/api/rule-request');
  await expect(page.getByText('No AI is working, so what you write is added as an instruction, word for word.')).toBeVisible();
  await request(page, 'Keep titles short');
  await expect(toast(page, 'Added for new documents')).toBeVisible();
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
  await expect(card(page).getByRole('alert')).toHaveText('Twelve attributes are on already. Turn one off to add this.');
  await expect(main(page)).toBeDisabled();
});

test('typed words are still there after leaving the page and after a reload', async ({ page }) => {
  await home(page);
  await box(page).fill('Call it what the letter calls it');
  await page.goto('/#/settings/account');
  await expect(box(page)).toHaveCount(0);
  await home(page);
  await expect(box(page)).toHaveValue('Call it what the letter calls it');
  await page.reload();
  await expect(box(page)).toHaveValue('Call it what the letter calls it');
});

test('a phone keeps the button in reach under a long suggestion', async ({ page }, info) => {
  test.skip(!info.project.name.endsWith('phone'), 'only where the card is longer than the screen');
  await home(page);
  await request(page, 'sort out the car stuff');
  await press(page, 'Say which car each one is about');
  await card(page).getByLabel('Name', { exact: true }).scrollIntoViewIfNeeded();
  await expect(main(page)).toBeInViewport({ ratio: 1 });
  // Not under the navigation: the press lands on the button.
  await main(page).click({ trial: true });
  await noSidewaysScroll(page);
});

test('with no known price the cost is said to be unknown and the button carries no figure', async ({ page }) => {
  await home(page);
  await page.route('**/api/reprocess/estimate', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), known: false, cost: '' } });
  });
  await request(page, COUNTRY);
  await filed(page).check();
  await expect(card(page).getByText('Cost not known:')).toBeVisible();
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
  await filed(page).check();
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
  await expect(toast(page, 'Added for new documents')).toBeVisible();
  expect((await rules(page))[0]).toBe('Keep titles short');
});

test('where the instruction of two parts is not stored, the filling of the attribute is still offered', async ({ page, expectError }) => {
  await home(page);
  const starts = sent(page, '/api/reprocess');
  await request(page, 'sort out the car stuff');
  await press(page, 'Say which car each one is about');
  await filed(page).check();
  await expect(main(page)).toHaveText(/and start/);
  await page.route('**/api/rules/add', (r) => r.fulfill({ status: 500, json: { error: 'no room left' } }));
  expectError(500, '/api/rules/add');
  await main(page).click();
  await expect(card(page).getByRole('alert')).toContainText('Car is added, but the instruction isn’t.');
  await expect(toast(page, 'Car is added, but nothing was started on the filed documents').getByRole('button', { name: /filed ones? too$/ })).toBeVisible();
  expect(starts).toEqual([]);
});

test('an add whose answer is lost does not claim that nothing was added', async ({ page, expectError }) => {
  await home(page);
  await page.route('**/api/rules/add', (r) => r.abort('connectionreset'));
  expectError(0, '/api/rules/add');
  await box(page).fill('Keep titles short');
  await press(page, 'Add as written');
  await expect(page.getByRole('alert').filter({ hasText: 'it may or may not have been added' })).toBeVisible();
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

test('an answer that arrives while something else is typed takes neither the keyboard nor the next key', async ({ page }) => {
  await home(page);
  const before = await rules(page);
  const adds = sent(page, '/api/rules/add');
  for (const [words, arrived] of [[BRITISH, card(page)], ['sort out the car stuff', page.getByRole('region', { name: 'A question' })]]) {
    const free = await hold(page, '**/api/rule-request');
    await request(page, words);
    await page.getByRole('button', { name: /^Edit instruction 1:/ }).click();
    const typing = page.getByRole('textbox', { name: 'Instruction 1', exact: true });
    await typing.fill('One');
    free();
    await expect(arrived).toBeVisible();
    await page.keyboard.type(' and two');
    await expect(typing).toHaveValue('One and two');
    await typing.press('Escape');
    await page.unroute('**/api/rule-request');
  }
  expect(adds).toEqual([]);
  expect(await rules(page)).toEqual(before);
});

// Fills the list of instructions up to the 40 it takes.
async function fillInstructions(page) {
  const { version, rules: have } = await api(page, 'get', '/api/rules');
  await api(page, 'put', '/api/rules', { version, rules: [...have, ...Array.from({ length: 40 - have.length }, (_, i) => ({ text: `Rule of thumb ${i}` }))] });
}

test('a card that says a list is full comes right when room is made, with its edits and choice kept', async ({ page }) => {
  await home(page);
  await fillInstructions(page);
  for (let n = (await api(page, 'get', '/api/attributes')).on; n < 12; n += 1) {
    await api(page, 'post', '/api/attributes', { name: `Spare ${n}`, kind: 'text', rule: 'A few words.' });
  }
  await page.reload();
  const requests = sent(page, '/api/rule-request');
  await request(page, COUNTRY);
  await card(page).getByLabel('Name', { exact: true }).fill('Where from');
  await filed(page).check();
  await expect(card(page).getByRole('alert')).toContainText('Twelve attributes are on already.');
  await page.getByRole('switch', { name: 'Use Spare 11' }).click();
  await expect(card(page).getByRole('alert')).toHaveCount(0);
  await expect(main(page)).toBeEnabled();
  await expect(card(page).getByLabel('Name', { exact: true })).toHaveValue('Where from');
  await expect(filed(page)).toBeChecked();
  expect(requests).toHaveLength(1);

  await press(page, 'Not now');
  await request(page, BRITISH);
  const why = card(page).getByRole('alert');
  await expect(why).toContainText('Delete one');
  // A phone's closed row shows no buttons.
  await page.getByRole('button', { name: /^Edit instruction 40:/ }).click();
  await press(page, 'Delete instruction 40');
  // Not stored yet: the server would still refuse.
  await expect(why).toContainText('Press Save first');
  await expect(main(page)).toBeDisabled();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(why).toHaveCount(0);
  await expect(main(page)).toBeEnabled();
});

test('a suggestion that was edited stays while something else is typed in the box, and those words outlive the add', async ({ page }) => {
  await home(page);
  await request(page, BRITISH);
  const words = card(page).getByLabel('Instruction');
  await words.fill('Words edited in the card.');
  await box(page).fill('');
  await press(page, 'Digital or scanned');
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
    await page.getByRole('button', { name: /^Edit instruction 1:/ }).click();
    const typing = page.getByRole('textbox', { name: 'Instruction 1', exact: true });
    await typing.fill('One');
    free();
    if (fails) {
      await expect(page.getByRole('alert').filter({ hasText: 'o room left' })).toBeVisible();
      await page.keyboard.type(' and two');
      await expect(page.locator(':focus')).toHaveValue('One and two');
      await page.keyboard.press('Escape');
    } else {
      await expect(toast(page, 'Added for new documents')).toBeVisible();
      await expect(box(page)).not.toBeFocused();
    }
    await page.unroute('**/api/rules/add');
  }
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
  const lost = page.getByRole('alert').filter({ hasText: 'it may or may not have been added' });
  await box(page).fill('Keep titles short');
  await press(page, 'Add as written');
  await page.clock.runFor(61_000);
  await expect(lost).toBeVisible();
  await request(page, COUNTRY);
  await main(page).click();
  await page.clock.runFor(61_000);
  await expect(lost).toBeVisible();
  await expect(main(page)).toBeEnabled();
});

test('after an add and start that failed, the keyboard is on the card, and what was done is said', async ({ page, expectError }) => {
  await home(page);
  await request(page, 'remind me by email');
  await filed(page).check();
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
  await filed(page).check();
  await expect(main(page)).toHaveText(/and start/);
  await main(page).click();
  await expect(card(page).getByRole('alert')).toContainText('Due is on, but the instruction isn’t added.');
  await expect(toast(page, 'Due is on, but nothing was started on the filed documents')).toBeVisible();
});

test('on a phone why the button is greyed is in sight with it', async ({ page }, info) => {
  test.skip(!info.project.name.endsWith('phone'), 'only where the buttons stick over the card');
  await home(page);
  for (let n = (await api(page, 'get', '/api/attributes')).on; n < 12; n += 1) {
    await api(page, 'post', '/api/attributes', { name: `Spare ${n}`, kind: 'text', rule: 'A few words.' });
  }
  await page.reload();
  await request(page, COUNTRY);
  await expect(main(page)).toBeDisabled();
  const why = card(page).getByRole('alert');
  // Nothing lies over it, as the card was first shown.
  await expect.poll(() => why.evaluate((el) => {
    const box = el.getBoundingClientRect();
    return el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
  })).toBe(true);
});

test('on a short phone what the filed ones would cost is brought clear of the buttons when they are chosen', async ({ page }, info) => {
  test.skip(!info.project.name.endsWith('phone'), 'only where the buttons stick over the card');
  await page.setViewportSize({ width: 390, height: 664 });
  await home(page);
  await page.route('**/api/reprocess/estimate', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), known: false, cost: '' } });
  });
  await request(page, COUNTRY);
  await expect(main(page)).toBeVisible();
  // The choice as low as it can be pressed: just above the buttons, its words behind them.
  await filed(page).evaluate((radio) => {
    const foot = document.querySelector('.ask-card .suggest-foot').getBoundingClientRect();
    window.scrollBy(0, radio.getBoundingClientRect().bottom - foot.top + 4);
  });
  await clickAt(page, filed(page));
  const words = card(page).getByText('Cost not known:').locator('..');
  await expect(words).toContainText('stay as they are');
  await expect.poll(async () => {
    const [said, foot] = await Promise.all([words.boundingBox(), card(page).locator('.suggest-foot').boundingBox()]);
    return said.y + said.height <= foot.y;
  }).toBe(true);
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
  await filed(page).check();
  await card(page).getByRole('radio', { name: 'New ones from now on' }).check();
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

test('an add that lands while an instruction is being typed in leaves the cursor where it was', async ({ page }) => {
  await home(page);
  const free = await hold(page, '/api/rules/add');
  await box(page).fill('Keep titles short');
  await press(page, 'Add as written');
  await page.locator('.rules-list .rule-say').first().click();
  const open = page.locator('.rules-list textarea');
  await open.fill('Half typed words');
  await open.evaluate((el) => el.setSelectionRange(4, 4));
  free();
  await expect(toast(page, 'Added for new documents')).toBeVisible();
  await expect(open).toBeFocused();
  await page.keyboard.type('!');
  await expect(open).toHaveValue('Half! typed words');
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
