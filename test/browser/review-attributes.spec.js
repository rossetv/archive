// What Review, and a document's own page, ask about the household's attributes.
const { test, expect } = require('./support/fixtures');
const { openDetails } = require('./support/helpers');

// Each test settles the document that waits, or changes what the household records.
test.use({ ownStandin: true, standinFlags: ['-attributes', 'library'] });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const bar = (page) => page.getByRole('region', { name: 'What needs a look' });
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const filled = (page) => page.locator('.rv-sheet:not(.leaving) .rv-mark.cur');

// The letter that prints two numbers, neither of which is known yet.
async function plan(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs&limit=50')).json();
  return documents.find((d) => d.title === 'Your service plan').id;
}

// A press this soon after a question appears was meant for the one before it, and is ignored; a person reading takes
// longer.
const readIt = async (page, question) => {
  await expect(question).toBeVisible();
  await page.waitForTimeout(500);
};

// Stands in for the server's question, on the same document, which a save then answers for real.
const asks = (page, id, doubt) => page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
  json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ why: '', guess: null, others: [], ...doubt }] },
}));

test('two printed numbers are framed, and "Both" puts them on one account', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('Which account is it for?');
  await expect(bar(page)).toContainText('Two numbers are printed on it.');
  await expect(bar(page).locator('[data-main]')).toHaveText('5530 1188');
  for (const name of ['SM-44019', 'Another ID…', 'No account', 'Skip']) await expect(button(bar(page), name)).toBeVisible();
  await expect(page.locator('.rv-sheet:not(.leaving) .rv-mark.shown')).toHaveCount(2);
  await expect(filled(page)).toHaveCount(1);
  await readIt(page, bar(page));
  const both = button(bar(page), 'Both, it is one account');
  await both.focus();
  await expect(filled(page)).toHaveCount(2);

  const save = page.waitForRequest((r) => r.method() === 'PATCH');
  await both.click();
  const sent = (await save).postDataJSON();
  expect(sent.attributes.account).toEqual({ ids: ['5530 1188', 'SM-44019'] });
  // What was seen goes with it, so that a change made elsewhere meanwhile is not written over.
  expect(sent.seen.attributes).toEqual({ account: '' });
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  const { values } = await (await page.request.get('/api/taxonomy/account')).json();
  expect(values.find((v) => v.ids.includes('SM-44019')).ids).toContain('5530 1188');
});

test('"Both" is not offered where the two printed numbers are of different accounts', async ({ page, standin }) => {
  const id = await plan(page);
  const { documents } = await (await page.request.get('/api/documents?status=ready&limit=2')).json();
  for (const [at, account] of ['5530 1188', 'SM-44019'].entries()) {
    const saved = await page.request.patch(`/api/documents/${documents[at].id}`, { headers: headers(standin), data: { attributes: { account: { id: account } } } });
    expect(saved.ok(), await saved.text()).toBe(true);
  }
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('Which account is it for?');
  await expect(button(bar(page), 'Another ID…')).toBeVisible();
  for (const number of ['5530 1188', 'SM-44019']) await expect(bar(page).getByRole('button', { name: number })).toBeVisible();
  await expect(bar(page).getByRole('button', { name: /^Both/ })).toHaveCount(0);
});

test('a question with no reason and nothing to offer is answered by typing', async ({ page }) => {
  const id = await plan(page);
  await asks(page, id, { field: 'amount' });
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('What goes under “Amount”?');
  await expect(bar(page).locator('.rv-why')).toHaveText('Amount');
  await readIt(page, button(bar(page), 'No Amount'));
  await button(bar(page), 'Type an amount…').click();
  await bar(page).getByRole('textbox', { name: 'Amount' }).fill('£12.50');
  await button(bar(page), 'File it').click();
  await expect.poll(async () => (await read(page, id)).attributes?.find((v) => v.key === 'amount')?.amount).toEqual({ figure: '12.50', currency: 'GBP' });
  expect((await read(page, id)).status).toBe('ready');
});

test('a question about an attribute turned off meanwhile goes, with no error left', async ({ page, standin, expectError }) => {
  const id = await plan(page);
  await page.goto(`/#/review/${id}`);
  await readIt(page, bar(page).getByText('Which account is it for?'));
  const off = await page.request.patch('/api/attributes/account', { headers: headers(standin), data: { on: false } });
  expect(off.ok(), await off.text()).toBe(true);
  // Whether the save is refused or never sent, nothing is said of it being off.
  expectError(400, `/api/documents/${id}`);
  await button(bar(page), '5530 1188').click();
  await expect(bar(page)).not.toContainText('Which account is it for?');
  await expect(page.locator('.toasts')).not.toContainText('is off');
});

test('the document\'s own page asks the same, and takes the answer', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/doc/${id}`);
  const card = page.getByRole('group', { name: 'Which account is it for?' });
  for (const name of ['5530 1188', 'SM-44019', 'Both, it is one account', 'Another ID…', 'No account']) await expect(button(card, name)).toBeVisible();
  await expect(page.locator('.asked-box')).toHaveCount(2);
  await readIt(page, card);
  await button(card, 'SM-44019').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect((await read(page, id)).attributes.find((v) => v.key === 'account').account.id).toBe('SM-44019');
});

// Two questions about one letter, and two attributes of several names that the household added.
async function twoAsked(page, standin, doubts) {
  const id = await plan(page);
  const keys = [];
  // Room for two more: only twelve can be on.
  for (const key of ['type', 'note']) await page.request.patch(`/api/attributes/${key}`, { headers: headers(standin), data: { on: false } });
  for (const name of ['Guests', 'Helpers']) {
    const made = await page.request.post('/api/attributes', { headers: headers(standin), data: { name, kind: 'several', rule: 'Who else is on it' } });
    expect(made.ok(), await made.text()).toBe(true);
    keys.push((await made.json()).key);
  }
  await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
    json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: doubts(keys).map((field) => ({ field, why: '', guess: null, others: [] })) },
  }));
  return { id, guests: keys[0], helpers: keys[1] };
}
const namesOf = async (page, id, key) => ((await read(page, id)).attributes?.find((v) => v.key === key)?.refs || []).map((r) => r.name);
const elsewhere = async (page, standin, id, data) => {
  const saved = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data });
  expect(saved.ok(), await saved.text()).toBe(true);
};

test('a held answer does not go over a value that changed before another attribute was saved', async ({ page, standin, expectError }) => {
  const { id, guests, helpers } = await twoAsked(page, standin, ([first]) => [first, 'amount']);
  await page.goto(`/#/doc/${id}`);
  const card = page.locator(`.callout [data-key="q-${guests}"]`);
  await readIt(page, card);
  await button(card, 'Type a name…').click();
  await card.getByRole('combobox').fill('Robin');
  await button(card, 'File it').click();
  await elsewhere(page, standin, id, { attributes: { [guests]: { add: [{ name: 'Alex' }] } } });

  // Another attribute, saved in the details, brings the document as it now is.
  const details = await openDetails(page);
  const panel = details.locator(`[data-key="${helpers}"]`);
  await button(details, 'Add attribute').click();
  await page.getByRole('menuitem', { name: /^Helpers/ }).click();
  await panel.getByRole('combobox').fill('Sam');
  await panel.getByRole('combobox').press('Enter');
  await expect.poll(() => namesOf(page, id, helpers)).toEqual(['Sam']);

  expectError(409, `/api/documents/${id}`);
  // The document is filed by now, so the held answer is sent by itself.
  await expect(page.locator('.toasts')).toContainText('already sorted out');
  expect(await namesOf(page, id, guests)).toEqual(['Alex']);
});

const tagsOf = async (page, id) => (await read(page, id)).tags.map((t) => t.name).sort();

test('an answer about Tags does not take off a tag added while the question stood', async ({ page, standin, expectError }) => {
  const id = await plan(page);
  await asks(page, id, { field: 'tag' });
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'No tags'));
  const had = await tagsOf(page, id);
  await elsewhere(page, standin, id, { add_tags: [{ name: 'spare' }] });
  await button(bar(page), 'No tags').click();
  await expect(page.locator('.toasts')).toContainText('changed meanwhile, so nothing was saved');
  expect(await tagsOf(page, id)).toEqual([...had, 'spare'].sort());
  expectError(409, `/api/documents/${id}`);
});

test('a note held as an answer does not replace one written meanwhile, when a save in the details files the document', async ({ page, standin }) => {
  const id = await plan(page);
  await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
    json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: ['note', 'amount'].map((field) => ({ field, why: '', guess: null, others: [] })) },
  }));
  await page.goto(`/#/doc/${id}`);
  const card = page.locator('.callout [data-key="q-note"]');
  await readIt(page, card);
  await button(card, 'Something else…').or(button(card, 'Type a name…')).click();
  await card.getByRole('textbox').fill('Mine');
  await button(card, 'File it').click();
  await elsewhere(page, standin, id, { note: 'Theirs' });

  const details = await openDetails(page);
  await details.getByRole('button', { name: /^Date:/ }).click();
  await details.getByLabel('Date', { exact: true }).fill('2026-11-20');
  await expect(page.locator('[data-key="date-unsaved"]')).toBeVisible();
  expect((await read(page, id)).note).toBe('Theirs');
});

test('leaving while a document found settled is being looked into says what was not sent', async ({ page, standin }) => {
  const id = await plan(page);
  await page.goto(`/#/review/${id}`);
  await readIt(page, bar(page));
  await elsewhere(page, standin, id, { attributes: { account: { id: 'SM-44019' } }, confirm: true });
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/me', async (route) => { await held; await route.fallback(); });
  const asked = page.waitForRequest('**/api/me');
  await button(bar(page), '5530 1188').click();
  await asked;
  await page.getByRole('button', { name: 'Leave review' }).click();
  await expect(page).not.toHaveURL(/#\/review/);
  release();
  await expect(page.locator('.toasts')).toContainText('was sorted out meanwhile. What you changed was not sent.');
  await expect(page.locator('.toasts')).not.toContainText('Not saved');
});

test('both numbers the paper prints stay on offer beside the box for another ID', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/review/${id}`);
  await readIt(page, bar(page));
  await button(bar(page), 'Another ID…').click();
  for (const number of ['5530 1188', 'SM-44019']) await expect(button(bar(page), number)).toBeVisible();
});
