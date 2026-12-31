// What Review, and a document's own page, ask about the household's attributes.
const { test, expect } = require('./support/fixtures');
const { bar, leave } = require('./support/pile');
const { openDetails, closeDetails, openQuestion, closeQuestion, ready, SOON } = require('./support/helpers');

// Each test settles the document that waits, or changes what the household records.
test.use({ ownStandin: true, standinFlags: ['-attributes', 'library'] });
test.describe.configure({ mode: 'parallel' });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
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
  await ready(page);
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
  for (const name of ['SM-44019', 'No account', 'Another ID…', 'Skip']) await expect(button(bar(page), name)).toBeVisible();
  await expect(page.locator('.rv-sheet:not(.leaving) .rv-mark.shown')).toHaveCount(2);
  await expect(filled(page)).toHaveCount(1);
  await readIt(page, bar(page));
  await button(bar(page), 'Another ID…').click();
  await expect(button(bar(page), 'No account')).toBeVisible();
  const both = button(bar(page), 'Both, it is one account');
  await both.hover();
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
  for (const number of ['5530 1188', 'SM-44019']) await expect(bar(page).locator(`[data-value="${number}"]`)).toBeVisible();
  await expect(bar(page).getByRole('button', { name: /^Both/ })).toHaveCount(0);
});

test('a question with no reason and nothing to offer is answered by typing', async ({ page }) => {
  const id = await plan(page);
  await asks(page, id, { field: 'amount' });
  await page.goto(`/#/review/${id}`);
  await expect(bar(page)).toContainText('What is the amount?');
  await expect(bar(page).locator('.rv-lab')).toHaveText('Amount');
  await expect(bar(page).locator('.rv-why')).toHaveCount(0);
  await readIt(page, button(bar(page), 'Type an amount…'));
  await button(bar(page), 'Type an amount…').click();
  await expect(button(bar(page), 'No Amount')).toBeVisible();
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
  await expect(page.locator('.toasts')).not.toContainText('is off', SOON);
});

test('the document\'s own page asks the same, and takes the answer', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const card = page.getByRole('group', { name: 'Which account is it for?' });
  for (const name of ['5530 1188', 'SM-44019', 'Both, it is one account', 'Another ID…', 'No account']) await expect(button(card, name)).toBeVisible();
  await expect(page.locator('.reader .asked-box')).toHaveCount(2);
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
  await openQuestion(page);
  const card = page.locator(`.callout [data-key="q-${guests}"]`);
  await readIt(page, card);
  await button(card, 'Type a name…').click();
  await card.getByRole('combobox').fill('Robin');
  await button(card, 'File it').click();
  await elsewhere(page, standin, id, { attributes: { [guests]: { add: [{ name: 'Alex' }] } } });

  // Another attribute, saved in the details, brings the document as it now is.
  await closeQuestion(page);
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
  const opener = bar(page).locator('.rv-chips button').filter({ hasText: /^(Something else|Type a name|Add another)/ }).first();
  await readIt(page, opener);
  await opener.click();
  await expect(button(bar(page), 'No tags')).toBeVisible();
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
  await openQuestion(page);
  const card = page.locator('.callout [data-key="q-note"]');
  await readIt(page, card);
  await button(card, 'Something else…').or(button(card, 'Type a name…')).click();
  await card.getByRole('textbox').fill('Mine');
  await button(card, 'File it').click();
  await elsewhere(page, standin, id, { note: 'Theirs' });

  await closeQuestion(page);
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
  await leave(page);
  await expect(page).not.toHaveURL(/#\/review/);
  release();
  await expect(page.locator('.toasts')).toContainText('was sorted out meanwhile. What you changed was not sent.');
  await expect(page.locator('.toasts')).not.toContainText('Not saved', SOON);
});

test('both numbers the paper prints stay on offer beside the box for another ID', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/review/${id}`);
  await readIt(page, bar(page));
  await button(bar(page), 'Another ID…').click();
  for (const number of ['5530 1188', 'SM-44019']) await expect(button(bar(page), number)).toBeVisible();
});

test('a name typed into a question about Tags joins those the document holds, as the document\'s own box takes it', async ({ page, standin }) => {
  const id = await plan(page);
  await elsewhere(page, standin, id, { add_tags: [{ name: 'boiler' }] });
  const had = await tagsOf(page, id);
  await asks(page, id, { field: 'tag' });
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'Add another…'));
  await button(bar(page), 'Add another…').click();
  await expect(bar(page).getByRole('textbox')).toHaveAttribute('placeholder', 'Another name');
  await bar(page).getByRole('textbox').fill('car, plan');
  await button(bar(page), 'File it').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  // One name, which is what the box for Tags on the document's page makes of the same words.
  expect(await tagsOf(page, id)).toEqual([...had, 'car, plan'].sort());
});

test('a name typed beside an answer of several joins it, on the document\'s own page', async ({ page, standin }) => {
  const { id, guests, helpers } = await twoAsked(page, standin, (keys) => keys);
  // Two names were read for Guests, and none for Helpers.
  await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
    json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: guests, why: '', guess: { value: 'Alex\nRobin' }, others: [] }, { field: helpers, why: '', guess: null, others: [] }] },
  }));
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const card = page.locator(`.callout [data-key="q-${guests}"]`);
  const next = page.locator(`.callout [data-key="q-${helpers}"]`);
  // A phone shows one question at a time.
  await readIt(page, card);
  await button(card, 'Add another…').click();
  await card.getByRole('combobox').fill('Sam');
  await button(card, 'File it').click();
  await readIt(page, next);
  await button(next, 'No Helpers').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await namesOf(page, id, guests)).toEqual(['Alex', 'Robin', 'Sam']);
});

test('a name typed to add to Tags does not go over a change made meanwhile', async ({ page, standin, expectError }) => {
  const id = await plan(page);
  await elsewhere(page, standin, id, { add_tags: [{ name: 'garage' }] });
  await asks(page, id, { field: 'tag' });
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'Add another…'));
  await button(bar(page), 'Add another…').click();
  await bar(page).getByRole('textbox').fill('shed');
  const had = await tagsOf(page, id);
  await elsewhere(page, standin, id, { add_tags: [{ name: 'attic' }] });
  await button(bar(page), 'File it').click();
  await expect(page.locator('.toasts')).toContainText('changed meanwhile, so nothing was saved');
  expect(await tagsOf(page, id)).toEqual([...had, 'attic'].sort());
  // The box keeps what was typed, and nothing else, to send again.
  await expect(bar(page).getByRole('textbox')).toHaveValue('shed');
  await readIt(page, button(bar(page), 'File it'));
  await button(bar(page), 'File it').click();
  await expect.poll(async () => tagsOf(page, id)).toEqual([...had, 'attic', 'shed'].sort());
  expectError(409, `/api/documents/${id}`);
});

for (const where of ['Review', 'the document\'s own page']) {
  test(`a name typed into "Who is it about?" takes the place of the one there, on ${where}`, async ({ page, standin }) => {
    const id = await plan(page);
    const was = (await read(page, id)).people.map((p) => p.name);
  await elsewhere(page, standin, id, { people: [{ name: 'Alex' }], seen: { people: was } });
    await asks(page, id, { field: 'person' });
    const own = where !== 'Review';
    await page.goto(own ? `/#/doc/${id}` : `/#/review/${id}`);
    if (own) await openQuestion(page);
    const asked = own ? page.locator('.callout [data-key="q-person"]') : bar(page);
    await readIt(page, button(asked, 'Someone else…'));
    await button(asked, 'Someone else…').click();
    await asked.getByRole(own ? 'combobox' : 'textbox').fill('Sam');
    await button(asked, 'File it').click();
    await expect.poll(async () => (await read(page, id)).status).toBe('ready');
    expect((await read(page, id)).people.map((p) => p.name)).toEqual(['Sam']);
  });
}

for (const where of ['Review', 'the document\'s own page']) {
  test(`a name typed where Tags holds only one takes its place, on ${where}`, async ({ page }) => {
    const id = await plan(page);
    await asks(page, id, { field: 'tag' });
    const own = where !== 'Review';
    await page.goto(own ? `/#/doc/${id}` : `/#/review/${id}`);
    if (own) await openQuestion(page);
    const asked = own ? page.locator('.callout [data-key="q-tag"]') : bar(page);
    await readIt(page, button(asked, 'Something else…'));
    await button(asked, 'Something else…').click();
    await asked.getByRole(own ? 'combobox' : 'textbox').fill('bike');
    await button(asked, 'File it').click();
    await expect.poll(async () => (await read(page, id)).status).toBe('ready');
    expect(await tagsOf(page, id)).toEqual(['bike']);
  });
}

test('a name typed over one that held a failed save does not take a held tag off', async ({ page, standin, expectError }) => {
  const id = await plan(page);
  await elsewhere(page, standin, id, { add_tags: [{ name: 'boiler' }, { name: 'gas' }] });
  const had = await tagsOf(page, id);
  await asks(page, id, { field: 'tag' });
  let fail = true;
  await page.route(`**/api/documents/${id}`, (route) => {
    if (route.request().method() !== 'PATCH' || !fail) return route.fallback();
    fail = false;
    return route.fulfill({ status: 500, json: { error: 'something went wrong' } });
  });
  expectError(500, `/api/documents/${id}`);
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'Add another…'));
  await button(bar(page), 'Add another…').click();
  await bar(page).getByRole('textbox').fill('GAS');
  await button(bar(page), 'File it').click();
  await expect(bar(page)).toContainText('Not saved');
  await bar(page).getByRole('textbox').fill('shed');
  await button(bar(page), 'File it').click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await tagsOf(page, id)).toEqual([...had, 'shed'].sort());
});

// Two questions on a document of two tags, so that the first answer waits for the second.
async function tagAndAmount(page, standin) {
  const id = await plan(page);
  await elsewhere(page, standin, id, { add_tags: [{ name: 'boiler' }] });
  await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
    json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: ['tag', 'amount'].map((field) => ({ field, why: '', guess: null, others: [] })) },
  }));
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const tag = page.locator('.callout [data-key="q-tag"]');
  const type = async (name) => {
    await readIt(page, tag);
    await button(tag, 'Add another…').click();
    await tag.getByRole('combobox').fill(name);
    await button(tag, 'File it').click();
  };
  // A phone shows one question at a time, and turns to the next once one is answered.
  const turn = async (to) => {
    const arrow = page.getByRole('button', { name: `${to} question` });
    if (await arrow.isVisible()) await arrow.click();
  };
  const answerAmount = async () => {
    const card = page.locator('.callout [data-key="q-amount"]');
    await readIt(page, card);
    await button(card, 'No Amount').click();
  };
  return { id, tag, type, turn, answerAmount };
}

test('each press of "Add another…" on the document\'s own page adds a name', async ({ page, standin }) => {
  const { id, type, turn, answerAmount } = await tagAndAmount(page, standin);
  const had = await tagsOf(page, id);
  await type('shed');
  await turn('Previous');
  await type('attic');
  await answerAmount();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await tagsOf(page, id)).toEqual([...had, 'shed', 'attic'].sort());
});

test('"Add another…" pressed while a save in the details is on its way still adds', async ({ page, standin }) => {
  const { id, tag, type, turn } = await tagAndAmount(page, standin);
  const had = await tagsOf(page, id);
  await type('shed');
  await closeQuestion(page);
  const details = await openDetails(page);
  let release;
  const held = new Promise((done) => { release = done; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() === 'PATCH') await held;
    await route.fallback();
  });
  const sent = page.waitForRequest((r) => r.method() === 'PATCH');
  await details.getByRole('button', { name: /^Date:/ }).click();
  await details.getByLabel('Date', { exact: true }).fill('2026-11-20');
  await details.getByLabel('Date', { exact: true }).press('Enter');
  await sent;
  await closeDetails(page);
  await openQuestion(page);
  await turn('Previous');
  await readIt(page, tag);
  await button(tag, 'Add another…').click();
  release();
  await expect.poll(() => tagsOf(page, id)).toEqual([...had, 'shed'].sort());
  await expect(tag.getByRole('combobox')).toHaveAttribute('placeholder', 'Add a name');
  await tag.getByRole('combobox').fill('attic');
  await button(tag, 'File it').click();
  await expect.poll(() => tagsOf(page, id)).toEqual([...had, 'shed', 'attic'].sort());
});

test('a box opened again and cancelled leaves the name typed before', async ({ page, standin }) => {
  const { id, tag, type, turn, answerAmount } = await tagAndAmount(page, standin);
  const had = await tagsOf(page, id);
  await type('shed');
  await turn('Previous');
  await readIt(page, tag);
  await button(tag, 'Add another…').click();
  await button(tag, 'Cancel').click();
  await turn('Next');
  await answerAmount();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  expect(await tagsOf(page, id)).toEqual([...had, 'shed'].sort());
});

test('after a conflict on the document\'s own page, the box holds the typed tag alone', async ({ page, standin, expectError }) => {
  const { id, tag, type, answerAmount } = await tagAndAmount(page, standin);
  await type('shed');
  await elsewhere(page, standin, id, { add_tags: [{ name: 'attic' }] });
  await answerAmount();
  await expect(tag.getByRole('combobox')).toHaveValue('shed');
  await expect(page.locator('.toasts')).not.toContainText('and shed', SOON);
});

// A question about Tags alone, on a document that holds these, asked on Review or on the document's own page.
async function tagsAsked(page, standin, where, more) {
  const id = await plan(page);
  if (more.length) await elsewhere(page, standin, id, { add_tags: more.map((name) => ({ name })) });
  await asks(page, id, { field: 'tag' });
  const own = where !== 'Review';
  await page.goto(own ? `/#/doc/${id}` : `/#/review/${id}`);
  if (own) await openQuestion(page);
  const asked = own ? page.locator('.callout [data-key="q-tag"]') : bar(page);
  const box = asked.getByRole(own ? 'combobox' : 'textbox');
  const press = async (name) => {
    // On the pile, where another button opens the box, adding a name waits inside it.
    if (!own && name === 'Add another…') {
      const opener = button(asked, 'Something else…');
      await expect(asked.locator('.rv-chips button').first()).toBeVisible();
      if (await opener.isVisible()) {
        await readIt(page, opener);
        await opener.click();
      }
    }
    await readIt(page, button(asked, name));
    await button(asked, name).click();
  };
  const send = async () => {
    await readIt(page, button(asked, 'File it'));
    await button(asked, 'File it').click();
  };
  const file = async (name) => {
    await box.fill(name);
    await send();
  };
  // Sent as it was put back: typed again just as the box is redrawn, the name would be in it twice.
  const fileAgain = async (name) => {
    await expect(page.locator('.toasts')).toContainText(/changed/i);
    await expect(box).toHaveValue(name);
    await send();
  };
  const takeOff = async (name) => {
    const tag = (await read(page, id)).tags.find((t) => t.name === name);
    await elsewhere(page, standin, id, { remove_tags: [tag.id] });
  };
  const ends = async (names) => {
    await expect.poll(async () => (await read(page, id)).status).toBe('ready');
    expect(await tagsOf(page, id)).toEqual([...names].sort());
  };
  return { id, asked, box, press, file, fileAgain, takeOff, ends };
}

test('a suggested tag offered in its place can still be added beside the one held', async ({ page, standin }) => {
  const id = await plan(page);
  await elsewhere(page, standin, id, { remove_tags: (await read(page, id)).tags.map((t) => t.id), add_tags: [{ name: 'tax' }] });
  await asks(page, id, { field: 'tag', others: [{ value: 'bills' }] });
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'bills'));
  await button(bar(page), 'Something else…').click();
  await readIt(page, button(bar(page), 'Add another…'));
  await button(bar(page), 'Add another…').click();
  await readIt(page, button(bar(page), 'bills'));
  await button(bar(page), 'bills').click();
  await expect.poll(async () => (await tagsOf(page, id)).sort()).toEqual(['bills', 'tax']);
});

for (const where of ['Review', 'the document\'s own page']) {
  test(`where Tags holds one, "Add another…" adds beside "Something else…", on ${where}`, async ({ page, standin }) => {
    const { asked, press, file, ends } = await tagsAsked(page, standin, where, []);
    await expect(button(asked, 'Something else…')).toBeVisible();
    await press('Add another…');
    await file('bike');
    await ends(['car', 'bike']);
  });

  test(`an added name survives a name taken off meanwhile, on ${where}`, async ({ page, standin, expectError }) => {
    const { id, box, press, file, fileAgain, takeOff, ends } = await tagsAsked(page, standin, where, ['boiler']);
    await press('Add another…');
    await box.fill('shed');
    await takeOff('car');
    expectError(409, `/api/documents/${id}`);
    await file('shed');
    await fileAgain('shed');
    await ends(['boiler', 'shed']);
  });

  test(`a replacing name keeps what was added meanwhile, on ${where}`, async ({ page, standin, expectError }) => {
    const { id, box, press, file, fileAgain, ends } = await tagsAsked(page, standin, where, []);
    await press('Something else…');
    await box.fill('bike');
    await elsewhere(page, standin, id, { add_tags: [{ name: 'attic' }] });
    expectError(409, `/api/documents/${id}`);
    await file('bike');
    await fileAgain('bike');
    await ends(['attic', 'bike']);
  });
}

test('a box left open by a failed save corrects the name typed in it', async ({ page, standin, expectError }) => {
  const { id, press, file, ends } = await tagsAsked(page, standin, 'the document\'s own page', ['boiler']);
  let fail = true;
  await page.route(`**/api/documents/${id}`, (route) => {
    if (route.request().method() !== 'PATCH' || !fail) return route.fallback();
    fail = false;
    return route.fulfill({ status: 500, json: { error: 'something went wrong' } });
  });
  expectError(500, `/api/documents/${id}`);
  await press('Add another…');
  await file('shde');
  await expect(page.locator('.callout')).toContainText('Not saved.');
  await file('shed');
  await ends(['car', 'boiler', 'shed']);
});
