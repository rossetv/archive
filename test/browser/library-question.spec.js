// The question on a paper, on the desk and beside the paper shown large.
const { test, expect } = require('./support/fixtures');
const { bar } = require('./support/pile');
const { ready } = require('./support/helpers');
const { account, answerFirstPages, ask, dropSession, signIn } = require('./support/session');

// Every test answers or changes a paper, so each has an Archive of its own.
test.use({ standinFlags: ['-household'], ownStandin: true });

const note = (page) => page.locator('.l-note-paper');
const question = (page) => page.locator('.l-note-q');
const answer = (page, name) => note(page).getByRole('button', { name, exact: true });
const toast = (page, text) => page.locator('.toasts').getByText(text);

// A press that comes as the question does was meant for the one before, and is not taken.
const read = async (page) => {
  await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
  await ready(page);
};

async function press(page, name) {
  await expect(answer(page, name)).toBeVisible();
  await read(page);
  await answer(page, name).click();
}

// The newest of the three, a scan with no date, is put off until the one wanted is in front.
async function goTo(page, title) {
  await page.goto('/#/library');
  await expect(note(page)).toBeVisible();
  for (let i = 0; i < 3 && !await page.getByRole('link', { name: `Look at ${title}` }).isVisible(); i++) await press(page, 'Not now');
  await expect(page.getByRole('link', { name: `Look at ${title}` })).toBeVisible();
}

const patches = (page) => {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PATCH') sent.push(r.postDataJSON()); });
  return sent;
};

const get = (page, path) => page.evaluate(async (p) => (await window.appModule('api.js')).api.get(p), path);
const waiting = async (page) => (await get(page, '/api/documents?status=needs')).documents;

// A paper that comes while the desk is up goes to the end, so it has to wait already as the desk is first drawn.
async function mailWaits(page, standin, files, cause) {
  await page.goto('/#/trash');
  await standin.control('/mail', { files });
  await expect.poll(async () => (await waiting(page)).map((d) => d.cause)).toContain(cause);
}

test('pressing an answer files the paper, says where, and brings the next question', async ({ page }) => {
  await goTo(page, 'Service plan');
  await expect(question(page)).toHaveText('Is this for Alex or Sam?');
  await expect(note(page)).toContainText('1 of 3');
  await press(page, 'Sam');
  await expect(toast(page, 'Filed in Car, for Sam')).toBeVisible();
  await expect(question(page)).not.toHaveText('Is this for Alex or Sam?');
  await expect(note(page)).toContainText('1 of 2');
});

test('a press made before the next question could be seen never answers it', async ({ page }) => {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const review = await response.json();
    if (review.doubts[0]?.field === 'person') review.doubts.push({ field: 'type', why: '', others: [{ value: 'Bill' }, { value: 'Letter' }] });
    await route.fulfill({ response, json: review });
  });
  const sent = patches(page);
  await goTo(page, 'Service plan');
  await expect(answer(page, 'Sam')).toBeVisible();
  await read(page);
  // Drawing the next question takes this machine a while, and the person, who still sees the first one, presses again.
  await answer(page, 'Sam').evaluate((el) => {
    el.click();
    const until = performance.now() + 600;
    while (performance.now() < until);
    document.querySelector('.l-note-paper .l-note-opt').dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
  });
  await expect(question(page)).toHaveText('What kind of paper is it?');
  await ready(page);
  expect(sent).toHaveLength(0);
  await answer(page, 'Bill').click();
  await expect.poll(() => sent.length).toBe(1);
});

test('two doubts on one paper are answered together and taken back by one Undo', async ({ page }) => {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const review = await response.json();
    if (review.doubts[0]?.field === 'date') review.doubts = [{ field: 'sender', why: '', guess: null, others: [] }, ...review.doubts];
    await route.fulfill({ response, json: review });
  });
  const sent = patches(page);
  await goTo(page, 'Scan 27 December');
  await expect(question(page)).toHaveText('Who is it from, and when?');
  await note(page).getByLabel('From', { exact: true }).fill('Corner Hardware');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-27');
  await press(page, 'Save');
  await expect(toast(page, /^Filed in Household, from Corner Hardware, 27 December 2026$/)).toBeVisible();
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ sender: { name: 'Corner Hardware' }, date: '2026-12-27', confirm: true });
  await page.locator('.toasts').getByRole('button', { name: 'Undo' }).click();
  await expect(question(page)).toHaveText('Who is it from, and when?');
  await expect.poll(async () => {
    const scan = (await waiting(page)).find((d) => d.title === 'Scan 27 December');
    return scan && [scan.sender, scan.date];
  }).toEqual([undefined, undefined]);
});

test('a paper answered by somebody else meanwhile is not saved over', async ({ page }) => {
  await goTo(page, 'Service plan');
  const [plan] = (await waiting(page)).filter((d) => d.title === 'Service plan');
  await page.evaluate(async (id) => {
    const { api } = await window.appModule('api.js');
    await api.patch(`/api/documents/${id}`, { confirm: true, seen: {} });
  }, plan.id);
  const sent = patches(page);
  await press(page, 'Sam');
  await expect(note(page).getByRole('alert')).toHaveText(/was sorted out meanwhile/);
  expect(sent).toEqual([]);
  expect((await get(page, `/api/documents/${plan.id}`)).people.map((p) => p.name)).toEqual(['Alex']);
});

test('an answer whose reply is lost is looked up, not sent twice', async ({ page, expectError }) => {
  await goTo(page, 'Service plan');
  const sent = patches(page);
  await page.route('**/api/documents/*', async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    await route.fetch();
    expectError(0, new URL(route.request().url()).pathname);
    return route.abort();
  });
  await press(page, 'Sam');
  await expect(toast(page, 'Filed in Car, for Sam')).toBeVisible();
  expect(sent).toHaveLength(1);
});

test('a refusal stands on the note with the question', async ({ page, expectError }) => {
  await goTo(page, 'Service plan');
  await page.route('**/api/documents/*', (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    expectError(400, new URL(route.request().url()).pathname);
    return route.fulfill({ status: 400, json: { error: 'That name is too long' } });
  });
  await press(page, 'Sam');
  await expect(note(page).getByRole('alert')).toHaveText('Not saved: That name is too long');
  await expect(question(page)).toHaveText('Is this for Alex or Sam?');
});

test('answered beside the large paper, that paper stays and no longer asks', async ({ page }) => {
  await goTo(page, 'Service plan');
  await page.getByRole('link', { name: 'Look at Service plan' }).click();
  const view = page.getByRole('dialog', { name: 'Service plan' });
  await expect(view.locator('.l-note-q')).toHaveText('Is this for Alex or Sam?');
  await expect(view.locator('.l-note-foot')).toHaveCount(0);
  await read(page);
  await view.getByRole('button', { name: 'Sam', exact: true }).click();
  await expect(toast(page, 'Filed in Car, for Sam')).toBeVisible();
  await expect(view.locator('.l-note-paper')).toBeHidden();
  await expect(view.getByRole('button', { name: /^Sam/ })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(note(page)).toContainText('1 of 2');
});

test('what is typed outlasts an opened folder, and leaving the Library asks', async ({ page }) => {
  await goTo(page, 'Scan 27 December');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-20');
  await page.getByRole('button', { name: /^Household, / }).click();
  await expect(page).toHaveURL(/collection=/);
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(note(page).getByLabel('Date', { exact: true })).toHaveValue('2026-12-20');
  await page.getByRole('link', { name: /^Activity/ }).first().click();
  const ask = page.getByRole('dialog', { name: 'Leave without saving?' });
  await ask.getByRole('button', { name: 'Keep editing' }).click();
  await expect(note(page).getByLabel('Date', { exact: true })).toHaveValue('2026-12-20');
});

test('after the last answer the note says all is filed, until the person comes again', async ({ page }) => {
  await goTo(page, 'Service plan');
  await press(page, 'Sam');
  await expect(question(page)).toHaveText(/amount|date/);
  await goTo(page, 'Refund letter');
  await press(page, '£18.20');
  await expect(question(page)).toHaveText(/date/);
  await expect(note(page)).toContainText('The last one');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-27');
  await press(page, 'Save');
  await expect(page.getByText('Everything is filed.')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Nothing to answer' })).toBeVisible();
  await page.reload();
  await expect(page.locator('.l-desk-paper').first()).toBeVisible();
  await expect(page.getByText('Everything is filed.')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Nothing to answer' })).toHaveCount(0);
});

test('an answer by the keyboard leaves the focus on the next one', async ({ page }) => {
  await goTo(page, 'Service plan');
  await read(page);
  await answer(page, 'Sam').focus();
  await page.keyboard.press('Enter');
  await expect(question(page)).not.toHaveText('Is this for Alex or Sam?');
  await expect(note(page).locator('.l-note-opts :is(button, input)').first()).toBeFocused();
  await read(page);
  await note(page).getByRole('button', { name: 'Not now' }).press('Enter');
  await expect(note(page).locator('.l-note-opts :is(button, input)').first()).toBeFocused();
});

test('a locked file can be put in Trash from its note, and brought back', async ({ page, standin }) => {
  await mailWaits(page, standin, ['locked'], 'locked');
  await page.goto('/#/library');
  await expect(question(page)).toHaveText('This file is locked');
  await expect(page.getByRole('heading', { name: 'Needs a hand' })).toBeVisible();
  await expect(answer(page, 'Fill it in')).toBeVisible();
  await press(page, 'Trash');
  await expect(toast(page, /is in the Trash until \d+ \w+$/)).toBeVisible();
  await expect(question(page)).not.toHaveText('This file is locked');
  await page.locator('.toasts').getByRole('button', { name: 'Undo' }).click();
  await expect(note(page)).toContainText('1 of 4');
});

test('a double click on Trash takes one paper, not the next one unread', async ({ page, standin }) => {
  await mailWaits(page, standin, ['locked', 'locked'], 'locked');
  await expect.poll(async () => (await waiting(page)).filter((d) => d.cause === 'locked').length).toBe(2);
  await page.goto('/#/library');
  await expect(answer(page, 'Trash')).toBeVisible();
  await read(page);
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'POST' && r.url().endsWith('/trash')) sent.push(r.url()); });
  await page.evaluate(async () => {
    const trash = () => [...document.querySelectorAll('.l-note-opts button')].find((b) => b.textContent === 'Trash');
    const second = () => trash().dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 2 }));
    const first = trash();
    first.click();
    second();
    while (!trash() || trash() === first) await new Promise((done) => setTimeout(done, 10));
    second();
  });
  await waiting(page);
  expect(sent).toHaveLength(1);
});

test('the second click of the double click that opens a paper large answers nothing', async ({ page }) => {
  await goTo(page, 'Service plan');
  const sent = patches(page);
  // More than the second the second click of a double click is given, so that only the note's move can refuse it.
  await ready(page);
  await page.waitForTimeout(700);
  // Clicks in the very moment the large paper has its question, however slow the machine.
  const again = page.evaluate(() => new Promise((done) => {
    const look = new MutationObserver(() => {
      const sam = [...document.querySelectorAll('.l-note[data-at="view"] .l-note-person')].find((b) => b.textContent.endsWith('Sam'));
      if (!sam?.isConnected) return;
      look.disconnect();
      sam.dispatchEvent(new MouseEvent('click', { detail: 2, bubbles: true }));
      done();
    });
    look.observe(document.body, { subtree: true, childList: true, attributes: true });
  }));
  await page.getByRole('link', { name: 'Look at Service plan' }).click();
  await again;
  await waiting(page);
  expect(sent).toEqual([]);
});

// The scan asks who it is from as well as when.
async function twoFields(page) {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const review = await response.json();
    if (review.doubts[0]?.field === 'date') review.doubts = [...review.doubts, { field: 'sender', why: '', guess: null, others: [] }];
    await route.fulfill({ response, json: review });
  });
  await goTo(page, 'Scan 27 December');
  await expect(question(page)).toHaveText('Who is it from, and when?');
}

test('a refused Save leaves both fields, and the name can be put right', async ({ page, expectError }) => {
  await twoFields(page);
  const sent = patches(page);
  await page.route('**/api/documents/*', (route) => {
    if (route.request().method() !== 'PATCH' || sent.length > 1) return route.fallback();
    expectError(400, new URL(route.request().url()).pathname);
    return route.fulfill({ status: 400, json: { error: 'That name is too long' } });
  });
  const from = note(page).getByLabel('From', { exact: true });
  await from.fill('Corner Hardware and Sons');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-27');
  await press(page, 'Save');
  await expect(note(page).getByRole('alert')).toBeVisible();
  await expect(note(page).getByLabel('Date', { exact: true })).toHaveValue('2026-12-27');
  await expect(from).toHaveValue('Corner Hardware and Sons');
  await from.fill('Corner Hardware');
  await press(page, 'Save');
  await expect(toast(page, /^Filed in Household.*from Corner Hardware/)).toBeVisible();
  expect(sent[1]).toMatchObject({ sender: { name: 'Corner Hardware' }, date: '2026-12-27' });
});

// The line drops as the first change is made: its answer is lost, and every reading after it, until the line is back.
async function lineDrops(page, expectError) {
  let down = false;
  let dropped = false;
  await page.route('**/api/documents/*', async (route) => {
    const change = route.request().method() === 'PATCH';
    if (change && !dropped) {
      await route.fetch();
      dropped = down = true;
    }
    if (!down) return route.fallback();
    expectError(0, new URL(route.request().url()).pathname);
    return route.abort();
  });
  return async () => {
    down = false;
    await page.evaluate(() => dispatchEvent(new Event('online')));
  };
}

test('what was said of a lost answer goes with its paper', async ({ page, expectError }) => {
  await goTo(page, 'Service plan');
  const back = await lineDrops(page, expectError);
  await press(page, 'Sam');
  await expect(note(page).getByRole('alert')).toContainText('No answer came back');
  await back();
  await expect(toast(page, 'Filed in Car, for Sam')).toBeVisible();
  await expect(question(page)).not.toHaveText('Is this for Alex or Sam?');
  await expect(note(page)).toContainText('1 of 2');
  await expect(note(page).getByRole('alert')).toHaveCount(0);
});

test('a second field changed after a lost answer is not dropped without a word', async ({ page, expectError }) => {
  await twoFields(page);
  const date = note(page).getByLabel('Date', { exact: true });
  await note(page).getByLabel('From', { exact: true }).fill('Corner Hardware');
  await date.fill('2026-12-27');
  const back = await lineDrops(page, expectError);
  await press(page, 'Save');
  await expect(note(page).getByRole('alert')).toContainText('No answer came back');
  await date.fill('2026-12-20');
  await back();
  await expect(note(page).getByRole('alert')).toContainText('What you changed since was not sent.');
  await expect(date).toHaveValue('2026-12-20');
  await expect(date).toBeFocused();
});

test('a name typed on the form of two is named on leaving, and comes back where it was', async ({ page }) => {
  await twoFields(page);
  await note(page).getByLabel('From', { exact: true }).fill('Corner Hardware');
  const leave = async (said = '“Corner Hardware” is not sent yet.') => {
    await page.getByRole('link', { name: /^Activity/ }).first().click();
    const ask = page.getByRole('dialog', { name: 'Leave without saving?' });
    await expect(ask).toContainText(said);
    await ask.getByRole('button', { name: 'Keep editing' }).click();
  };
  await leave();
  await press(page, 'Not now');
  await expect(question(page)).not.toHaveText('Who is it from, and when?');
  await leave();
  for (let i = 0; i < 3 && await question(page).textContent() !== 'Who is it from, and when?'; i++) await press(page, 'Not now');
  await expect(note(page).getByLabel('From', { exact: true })).toHaveValue('Corner Hardware');
  await expect(note(page).getByLabel('Date', { exact: true })).toHaveValue('');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-20');
  await leave('2 answers are not sent yet.');
  await press(page, 'Not now');
  await expect(question(page)).not.toHaveText('Who is it from, and when?');
  await leave('2 answers are not sent yet.');
});

// The service plan asks two things, and the first has been answered.
async function firstOfTwo(page, second) {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const review = await response.json();
    if (review.doubts[0]?.field === 'person') review.doubts.push({ why: '', guess: null, ...second });
    await route.fulfill({ response, json: review });
  });
  await goTo(page, 'Service plan');
  await press(page, 'Sam');
}

// Puts papers off until this is asked.
async function goOn(page, asked) {
  for (let i = 0; i < 3 && await question(page).textContent() !== asked; i++) await press(page, 'Not now');
  await expect(question(page)).toHaveText(asked);
}

const KIND = { field: 'type', others: [{ value: 'Bill' }, { value: 'Letter' }] };

test('the first of two answers is kept while the Library is left, and sent once with the second', async ({ page }) => {
  const sent = patches(page);
  await firstOfTwo(page, KIND);
  await expect(question(page)).toHaveText('What kind of paper is it?');
  expect(await page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true);
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(note(page)).toHaveCount(0);
  // Away from the Library a reload would lose it as well.
  expect(await page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true);
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(question(page)).toHaveText('What kind of paper is it?');
  await expect(page.getByRole('link', { name: 'Look at Service plan' })).toBeVisible();
  expect(sent).toEqual([]);
  await press(page, 'Bill');
  await expect(toast(page, /^Filed in Car, for Sam/)).toBeVisible();
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ people: [{ name: 'Sam' }], type: { name: 'Bill' } });
});

test('“Someone else…” opens the box to type in, and the answer before it goes along', async ({ page }) => {
  const sent = patches(page);
  await firstOfTwo(page, { field: 'sender', others: [{ value: 'Corner Hardware' }, { value: 'Hill Water' }] });
  await press(page, 'Someone else…');
  const field = bar(page).getByRole('textbox', { name: 'Sender' });
  await expect(field).toBeFocused();
  await expect(bar(page)).toContainText('Person: Sam');
  await field.fill('Oakridge Garage');
  await ready(page);
  await bar(page).getByRole('button', { name: 'File it' }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ people: [{ name: 'Sam' }], sender: { name: 'Oakridge Garage' } });
});

// The paper that is asked for a field is asked these questions in its place.
const asksOf = (page, field, doubts) => page.route('**/api/documents/*/review', async (route) => {
  const response = await route.fetch();
  const review = await response.json();
  if (review.doubts[0]?.field === field) review.doubts = doubts.map((q) => ({ why: '', guess: null, others: [], ...q }));
  await route.fulfill({ response, json: review });
});

test('a typed first answer goes along to the box asked for on the second, with nothing asked about leaving', async ({ page }) => {
  await asksOf(page, 'date', [{ field: 'date' }, KIND]);
  const sent = patches(page);
  await goTo(page, 'Scan 27 December');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-20');
  await press(page, 'Save');
  await expect(question(page)).toHaveText('What kind of paper is it?');
  await press(page, 'Something else…');
  const field = bar(page).getByRole('textbox', { name: 'Type' });
  await expect(field).toBeVisible();
  await expect(bar(page)).toContainText('Date: 20 December 2026');
  await field.fill('Ticket');
  await ready(page);
  await bar(page).getByRole('button', { name: 'File it' }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ date: '2026-12-20', type: { name: 'Ticket' } });
});

test('a refused answer is forgotten once another is to be typed, and the one before it stays', async ({ page, expectError }) => {
  await firstOfTwo(page, KIND);
  await page.route('**/api/documents/*', (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    expectError(400, new URL(route.request().url()).pathname);
    return route.fulfill({ status: 400, json: { error: 'The disk is full' } });
  });
  await press(page, 'Bill');
  await expect(note(page).getByRole('alert')).toBeVisible();
  await press(page, 'Something else…');
  await expect(bar(page).getByRole('textbox', { name: 'Type' })).toBeVisible();
  await expect(bar(page)).toContainText('Person: Sam');
});

test('the box opens on the question it was asked for on, past one that left things as they are', async ({ page }) => {
  await asksOf(page, 'person', [{ field: 'read', page: 1 }, KIND]);
  await goTo(page, 'Service plan');
  await press(page, 'Leave it so');
  await expect(question(page)).toHaveText('What kind of paper is it?');
  await press(page, 'Something else…');
  await expect(bar(page).getByRole('textbox', { name: 'Type' })).toBeVisible();
  await expect(bar(page)).not.toContainText('can’t be read');
});

for (const [asked, title, opener, name] of [['two people', 'Service plan', 'Someone else…', 'Person'], ['two amounts', 'Refund letter', 'Another amount…', 'Amount']]) {
  test(`between ${asked} the person can still type their own`, async ({ page }) => {
    await goTo(page, title);
    await press(page, opener);
    await expect(bar(page).getByRole('textbox', { name })).toBeVisible();
  });
}

// Signed in beside the page.
async function sam(playwright, standin) {
  return playwright.request.newContext({
    baseURL: standin.url, ignoreHTTPSErrors: true, extraHTTPHeaders: { 'X-Archive': '1', Origin: standin.url, Cookie: `__Host-archive=${standin.info.sam.session}` },
  });
}

const warns = (page) => page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })));
const toLibrary = (page) => page.evaluate(() => { location.hash = '#/library'; });
// The Library has read again a paper that no longer waits.
const readAgain = (page, id) => page.waitForResponse((r) => r.request().method() === 'GET' && r.url().endsWith(`/api/documents/${id}`));

const goAway = async (page) => {
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(note(page)).toHaveCount(0);
};

test('an answer kept for a paper settled meanwhile is said, once, not to have been sent', async ({ page, playwright, standin }) => {
  await firstOfTwo(page, KIND);
  await goAway(page);
  // Nothing at all waits any more.
  const other = await sam(playwright, standin);
  for (const { id } of await waiting(page)) {
    const saved = await other.patch(`/api/documents/${id}`, { data: { confirm: true, date: '2026-12-20', seen: {} } });
    expect(saved.ok(), await saved.text()).toBe(true);
  }
  expect(await waiting(page)).toEqual([]);
  await page.evaluate(() => { location.hash = '#/library'; });
  const said = toast(page, '“Service plan” was sorted out meanwhile. What you changed was not sent.');
  await expect(said).toBeVisible();
  expect(await page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(false);
});

test('nothing is said of an answer kept for a paper that the person has filed elsewhere themselves', async ({ page }) => {
  await firstOfTwo(page, KIND);
  const [plan] = (await waiting(page)).filter((d) => d.title === 'Service plan');
  await goAway(page);
  await page.evaluate(async (id) => (await window.appModule('api.js')).api.patch(`/api/documents/${id}`, { confirm: true, seen: {} }), plan.id);
  const read = readAgain(page, plan.id);
  await toLibrary(page);
  await read;
  await expect.poll(() => warns(page)).toBe(false);
  // Time for a message to have come.
  await ready(page);
  expect(await toast(page, /not sent/).count()).toBe(0);
});

test('an answer that was saved, though its reply was lost, is not said to be unsent on coming back', async ({ page, playwright, standin, expectError }) => {
  await goTo(page, 'Service plan');
  const [plan] = (await waiting(page)).filter((d) => d.title === 'Service plan');
  const back = await lineDrops(page, expectError);
  await press(page, 'Sam');
  await expect(note(page).getByRole('alert')).toContainText('No answer came back');
  await goAway(page);
  await back();
  // The newest change is somebody else's, so that only the answer itself tells that it arrived.
  const saved = await (await sam(playwright, standin)).patch(`/api/documents/${plan.id}`, { data: { note: 'Seen' } });
  expect(saved.ok(), await saved.text()).toBe(true);
  const read = readAgain(page, plan.id);
  await toLibrary(page);
  await read;
  await expect.poll(() => warns(page)).toBe(false);
  // Time for a message to have come.
  await ready(page);
  expect(await toast(page, /not sent/).count()).toBe(0);
});

test('a kept answer does not hold up the page when somebody else signs in', async ({ page, standin, expectError }) => {
  await answerFirstPages(page);
  await firstOfTwo(page, KIND);
  await goAway(page);
  expect(await warns(page)).toBe(true);
  const questions = [];
  page.on('dialog', (d) => { questions.push(d.type()); d.dismiss(); });
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await signIn(page.locator('dialog.reauth'), standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  expect(questions).toEqual([]);
});

test('an answer kept for a paper changed meanwhile is said not to have been saved', async ({ page }) => {
  await firstOfTwo(page, KIND);
  const [plan] = (await waiting(page)).filter((d) => d.title === 'Service plan');
  await goAway(page);
  await page.route(`**/api/documents/${plan.id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), title: 'Yearly plan' } });
  });
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(toast(page, '“Service plan” was changed meanwhile, so nothing was saved')).toBeVisible();
  await goOn(page, 'Is this for Alex or Sam?');
});

test('a box asked for and closed again does not open by itself later', async ({ page }) => {
  await firstOfTwo(page, KIND);
  await press(page, 'Something else…');
  await expect(bar(page).getByRole('textbox', { name: 'Type' })).toBeVisible();
  await page.goBack();
  await expect(question(page)).toHaveText('What kind of paper is it?');
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(bar(page).getByRole('button', { name: 'Something else…' })).toBeVisible();
  await expect(bar(page).getByRole('textbox')).toHaveCount(0);
});

test('a box asked for is forgotten when the person stays to finish what they typed', async ({ page }) => {
  await firstOfTwo(page, KIND);
  const [plan] = (await waiting(page)).filter((d) => d.title === 'Service plan');
  await goOn(page, 'What date should it be filed under?');
  await note(page).getByLabel('Date', { exact: true }).fill('2026-12-20');
  await goOn(page, 'What kind of paper is it?');
  await press(page, 'Something else…');
  const leave = page.getByRole('dialog', { name: 'Leave without saving?' });
  await leave.getByRole('button', { name: 'Keep editing' }).click();
  await expect(leave).toHaveCount(0);
  await expect(page).toHaveURL(/#\/library$/);
  await page.evaluate((id) => { location.hash = `#/review/${id}`; }, plan.id);
  await leave.getByRole('button', { name: 'Leave' }).click();
  await expect(bar(page).getByRole('button', { name: 'Something else…' })).toBeVisible();
  await expect(bar(page).getByRole('textbox')).toHaveCount(0);
});

test('an empty date says what is needed, and “No date” files the paper without one', async ({ page }) => {
  const sent = patches(page);
  await goTo(page, 'Scan 27 December');
  const date = note(page).getByLabel('Date', { exact: true });
  await press(page, 'Save');
  await expect(note(page).getByRole('alert')).toHaveText('Choose a date first, or press No date.');
  await expect(date).toBeFocused();
  await date.fill('2026-12-20');
  await expect(note(page).getByRole('alert')).toHaveCount(0);
  expect(sent).toEqual([]);
  await press(page, 'No date');
  await expect(toast(page, /^Filed in Household.*without a date$/)).toBeVisible();
  expect(sent).toHaveLength(1);
});

test('“No date” still wants the name that is asked for with it', async ({ page }) => {
  const sent = patches(page);
  await twoFields(page);
  await press(page, 'No date');
  await expect(note(page).getByRole('alert')).toHaveText('Type who it is from first.');
  await note(page).getByLabel('From', { exact: true }).fill('Corner Hardware');
  await press(page, 'No date');
  await expect(toast(page, /^Filed in Household, without a date, from Corner Hardware$/)).toBeVisible();
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ sender: { name: 'Corner Hardware' } });
});

test('a refused key is one note for all it holds up', async ({ page, standin }) => {
  await page.goto('/#/trash');
  await standin.control('/ai', { mode: 'badkey' });
  await mailWaits(page, standin, ['text-pdf'], 'key_refused');
  await page.goto('/#/library');
  for (let i = 0; i < 4 && await question(page).textContent() !== 'The AI key was refused'; i++) await press(page, 'Not now');
  await expect(question(page)).toHaveText('The AI key was refused');
  await expect(note(page)).toContainText('1 paper is waiting');
  await expect(answer(page, 'Replace the key')).toBeVisible();
  await expect(answer(page, 'Not now')).toBeVisible();
  // Closed without a key, it does not pull the person back to the note later.
  await read(page);
  await answer(page, 'Replace the key').press('Enter');
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await page.evaluate(() => {
    document.activeElement.blur();
    document.querySelector('.l-note').addEventListener('focusin', () => { window.pulled = true; });
  });
  await page.evaluate(async () => {
    const { api } = await window.appModule('api.js');
    const [held] = (await api.get('/api/documents?status=needs')).documents.filter((d) => d.cause === 'key_refused');
    await api.post(`/api/documents/${held.id}/trash`);
    dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] }));
  });
  await expect(question(page)).toHaveText('Sorted out');
  expect(await page.evaluate(() => window.pulled)).toBeUndefined();
});

test('a missing key can be added from the note, after closing its form once', async ({ page }) => {
  await page.route(/\/api\/(arrivals|documents\?status=needs)/, async (route) => {
    const response = await route.fetch();
    const list = await response.json();
    (list.needs_look ?? list.documents).forEach((d) => { d.cause = 'no_key'; });
    await route.fulfill({ response, json: list });
  });
  await page.route('**/api/settings/ai', async (route) => {
    if (route.request().method() !== 'GET') return route.fulfill({ json: {} });
    const response = await route.fetch();
    const settings = await response.json();
    settings.anthropic_key.set = settings.openai_key.set = false;
    return route.fulfill({ response, json: settings });
  });
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: { ok: true } }));
  await page.goto('/#/library');
  const form = page.getByRole('dialog', { name: /^Add the .+ key$/ });
  await press(page, 'Add the key');
  await expect(form.getByRole('heading')).toBeVisible();
  await form.getByRole('button', { name: 'Cancel' }).click();
  await expect(form).toHaveCount(0);
  await press(page, 'Add the key');
  await form.getByLabel('Key', { exact: true }).fill('made-up-key');
  await form.getByRole('button', { name: 'Save and test' }).click();
  await expect(form).toHaveCount(0);
  await expect(toast(page, 'The key works.')).toBeVisible();
});

test.describe('for someone who may not change settings', () => {
  test.use({ user: 'sam' });

  test('papers held up by the key are shown, with who can help', async ({ page }) => {
    let cause = 'no_key';
    await page.route(/\/api\/(arrivals|documents\?status=needs)/, async (route) => {
      const response = await route.fetch();
      const list = await response.json();
      (list.needs_look ?? list.documents).forEach((d) => { d.cause = cause; });
      await route.fulfill({ response, json: list });
    });
    await page.goto('/#/library');
    await expect(question(page)).toHaveText('There is no AI key');
    await expect(note(page)).toContainText('3 papers are waiting');
    await expect(note(page)).toContainText('An admin can add it in Settings.');
    await expect(note(page).getByRole('button')).toHaveCount(0);
    await expect(page.locator('.l-desk-asked')).toBeVisible();
    cause = 'key_refused';
    await page.reload();
    await expect(question(page)).toHaveText('The AI key was refused');
    await expect(note(page)).toContainText('An admin can replace it in Settings.');
    await expect(note(page).getByRole('button')).toHaveCount(0);
  });
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('there is no question, and none is asked for', async ({ page }) => {
    const asked = [];
    page.on('request', (r) => { if (r.url().endsWith('/review')) asked.push(r.url()); });
    await page.goto('/#/library');
    await expect(page.locator('.l-desk-paper').first()).toBeVisible();
    await expect(page.locator('.l-note-paper')).toHaveCount(0);
    expect(asked).toEqual([]);
  });
});

test('a paper brought back from Trash with no answer is not said to have failed', async ({ page, standin, expectError }) => {
  await mailWaits(page, standin, ['locked'], 'locked');
  await page.goto('/#/library');
  await expect(question(page)).toHaveText('This file is locked');
  await press(page, 'Trash');
  await expect(toast(page, /is in the Trash until \d+ \w+$/)).toBeVisible();
  await page.route('**/api/documents/*/restore', async (route) => {
    await route.fetch();
    expectError(0, new URL(route.request().url()).pathname);
    return route.abort();
  });
  await page.locator('.toasts').getByRole('button', { name: 'Undo' }).click();
  await expect(toast(page, 'No answer came back, so it may or may not have been saved.')).toBeVisible();
});

test('whoever goes to search while the next question loads stays there', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no search box on the desk');
  // The paper asked about first is read at once, those after it only when let through.
  let first;
  let through;
  const held = new Promise((resolve) => { through = resolve; });
  await page.route(/\/api\/documents\/\d+$/, async (route) => {
    first ??= route.request().url();
    if (route.request().url() !== first) await held;
    await route.fallback();
  });
  await page.goto('/#/library');
  await expect(note(page)).toBeVisible();
  const asked = await note(page).elementHandle();
  await press(page, 'Not now');
  const search = page.getByRole('combobox', { name: 'Search' });
  await search.click();
  expect(await asked.isVisible(), 'the next question is still to come').toBe(true);
  through();
  await expect.poll(() => asked.isVisible()).toBe(false);
  await ready(page);
  await expect(search).toBeFocused();
});

test('a press with the pointer does not put the cursor in the next question’s field', async ({ page }) => {
  await goTo(page, 'Scan 27 December');
  // Round the three, back to the one with a date to type.
  for (let i = 0; i < 3; i++) {
    const before = await question(page).textContent();
    await press(page, 'Not now');
    await expect(question(page)).not.toHaveText(before);
  }
  await expect(note(page).getByLabel('Date', { exact: true })).toBeVisible();
  await expect(note(page)).toBeFocused();
});

test('with many folders the note offers three besides its own, and Review for the rest', async ({ page }) => {
  await page.route(/\/api\/documents\/\d+$/, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), fix: 'collection' } });
  });
  await page.goto('/#/library');
  await expect(question(page)).toHaveText('Where does it belong?');
  await expect(note(page).locator('.l-note-opts button')).toHaveText([/^Keep in /, /./, /./, /./, 'Something else…']);
});
