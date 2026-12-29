// Going back: the question before is asked again, and a paper that was filed waits again, taken back on the server.
// And what the card says and keeps: where a suggestion was read, a typed kind of paper, answers not yet filed.
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { ready, SOON } = require('./support/helpers');
const { bar, rows, leave } = require('./support/pile');

// Every test settles documents, so each has an Archive of its own.
test.use({ ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const toast = (page) => page.locator('.toasts');
const toDesk = (page) => page.evaluate(() => { location.hash = '#/activity'; });
const takenBack = (answer) => `Taken back, so it waits again. You had answered “${answer}”.`;

const box = { x: 0.1, y: 0.1, w: 0.3, h: 0.03 };
const ask = (field, why, guess, ...others) => ({
  field, why, guess: guess && { value: guess, page: 1, box }, others: others.map((value) => ({ value })),
});
const TITLE = ask('title', 'Two titles fit it', null, 'Mine');

// What is asked about a paper, in place of what the server says.
const asks = (page, id, doubts) => page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
  json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts },
}));

// Papers that wait over the given doubts, newest first, and nothing else waits. mode is how the AI fails them: one it
// refused holds no date, and only one it was unsure of is left unconfirmable by another's later change.
async function waiting(page, standin, count, doubts = [TITLE], mode = 'error400') {
  await standin.control('/ai', { mode });
  const ids = [];
  for (let i = 0; i < count; i++) {
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    await asks(page, id, doubts);
    ids.unshift(id);
  }
  await standin.control('/ai', { mode: 'ok' });
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id)));
  return ids;
}

// A press this soon after a question appears is ignored.
async function readIt(page, what) {
  await expect(what).toBeVisible();
  await ready(page);
}

// Presses an answer once a press of it counts, and waits until the server has it.
async function file(page, id, name = 'Mine') {
  await readIt(page, button(bar(page), name));
  await button(bar(page), name).click();
  await expect.poll(async () => (await read(page, id)).status).toBe('ready');
}

async function back(page) {
  await readIt(page, button(bar(page), 'Back'));
  await button(bar(page), 'Back').click();
}

// The paper the pile has on top, by the address the grown one gives it.
const onShow = (page, id) => expect(page).toHaveURL(new RegExp(`#/review/${id}$`));

test('Back over two filed papers takes each back in turn and asks it again with the answer ticked', async ({ page, standin }) => {
  const [first, second, third] = await waiting(page, standin, 3);
  const { title } = await read(page, first);
  await page.goto(`/#/review/${first}`);
  await file(page, first);
  await onShow(page, second);
  await file(page, second);
  await onShow(page, third);
  for (const id of [second, first]) {
    await back(page);
    await onShow(page, id);
    await expect(bar(page)).toContainText(takenBack('Mine'));
    await expect(button(bar(page), 'Mine').locator('svg')).toHaveCount(1);
    expect((await read(page, id)).status).toBe('needs');
  }
  expect((await read(page, first)).title).toBe(title);
});

// The ways of looking back at a paper, which take nothing back.
const LOOKS = {
  'the arrow key': (page) => page.keyboard.press('ArrowLeft'),
  'a swipe': async (page) => {
    const touch = await page.context().newCDPSession(page);
    const { x, y, width, height } = await page.locator('.rv-sheet').boundingBox();
    const send = (type, by) => touch.send('Input.dispatchTouchEvent', { type, touchPoints: by === undefined ? [] : [{ x: x + width / 2 + by, y: y + height / 3 }] });
    await send('touchStart', -75);
    for (const by of [-25, 25, 75]) await send('touchMove', by);
    await send('touchEnd');
  },
};

for (const [how, look] of Object.entries(LOOKS)) {
  test(`Back over a filed paper looked back at by ${how} takes back that one, then the one before`, async ({ page, standin, browserName }) => {
    test.skip(how === 'a swipe' && browserName !== 'chromium', 'only Chromium can be given a dragging finger');
    const [first, second, third] = await waiting(page, standin, 3);
    await page.goto(`/#/review/${first}`);
    await file(page, first);
    await onShow(page, second);
    await file(page, second);
    await onShow(page, third);
    await ready(page);
    await look(page);
    await onShow(page, second);
    await expect(bar(page)).toContainText('Done');
    await back(page);
    await expect(bar(page)).toContainText(takenBack('Mine'));
    await onShow(page, second);
    expect([(await read(page, first)).status, (await read(page, second)).status]).toEqual(['ready', 'needs']);
    await back(page);
    await onShow(page, first);
    await expect(bar(page)).toContainText(takenBack('Mine'));
    expect((await read(page, first)).status).toBe('needs');
  });
}

test('Back over a paper that was asked about twice says what was answered first', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  // The title is saved without settling the paper, so the server has one more thing to ask.
  let saved = false;
  await page.route(`**/api/documents/${first}`, (route) => {
    if (saved || route.request().method() !== 'PATCH') return route.fallback();
    saved = true;
    return route.continue({ postData: { ...route.request().postDataJSON(), confirm: false } });
  });
  await page.route(`**/api/documents/${first}/review`, async (route) => {
    const { title } = await read(page, first);
    await route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [title === 'Mine' ? ask('type', 'Two kinds fit it', null, 'Form') : TITLE] } });
  });
  await page.goto(`/#/review/${first}`);
  await readIt(page, button(bar(page), 'Mine'));
  await button(bar(page), 'Mine').click();
  await readIt(page, button(bar(page), 'Form'));
  await button(bar(page), 'Form').click();
  await onShow(page, second);
  await back(page);
  await onShow(page, first);
  await expect(bar(page)).toContainText(takenBack('Mine'));
});

test('Back takes a paper back after Activity was left and come back to', async ({ page, standin }) => {
  const [first] = await waiting(page, standin, 2);
  await page.goto('/#/activity');
  await file(page, first);
  await leave(page);
  await expect(bar(page)).toHaveCount(0);
  await toDesk(page);
  await back(page);
  await expect(bar(page)).toContainText(takenBack('Mine'));
  expect((await read(page, first)).status).toBe('needs');
});

test('an answer still on its way as Activity is left is offered by Back once saved', async ({ page, standin }) => {
  const [first] = await waiting(page, standin, 2);
  let release;
  const held = new Promise((done) => { release = done; });
  await page.route(`**/api/documents/${first}`, async (route) => {
    if (route.request().method() === 'PATCH') await held;
    await route.fallback();
  });
  await page.goto('/#/activity');
  await readIt(page, button(bar(page), 'Mine'));
  const sent = page.waitForRequest((r) => r.method() === 'PATCH');
  await button(bar(page), 'Mine').click();
  await sent;
  await leave(page);
  // Leaving waits a few seconds for the answer before it goes.
  await expect(bar(page)).toHaveCount(0, { timeout: 15_000 });
  release();
  // Said once the answer is in.
  await expect(toast(page)).toContainText('Filed as “Mine”');
  await toDesk(page);
  await back(page);
  await expect(bar(page)).toContainText(takenBack('Mine'));
  expect((await read(page, first)).status).toBe('needs');
});

// As Sam, signed in beside the page. The papers are moved to a folder of Sam's.
async function sam(page, playwright, standin, ids) {
  const request = await playwright.request.newContext({
    baseURL: standin.url, ignoreHTTPSErrors: true,
    extraHTTPHeaders: { ...headers(standin), Cookie: `__Host-archive=${standin.info.sam.session}` },
  });
  const [folder] = (await (await request.get('/api/me')).json()).collections;
  for (const id of ids) await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { collection: folder.id } });
  return async (id, data) => {
    const saved = await request.patch(`/api/documents/${id}`, { data });
    expect(saved.ok(), await saved.text()).toBe(true);
  };
}

// The entry of Alex's answer, which Back asks the server to undo.
const answered = async (page, id) => (await read(page, id)).history.find((e) => e.field === 'title' && e.who === 'Alex').id;

test('a refused Back says who changed it, and changes nothing', async ({ page, standin, playwright, expectError }) => {
  const [first, second] = await waiting(page, standin, 2, [TITLE], 'doubt');
  const change = await sam(page, playwright, standin, [first]);
  await page.goto(`/#/review/${first}`);
  await file(page, first);
  await onShow(page, second);
  await change(first, { title: 'Sam’s title' });
  expectError(400, `/api/history/${await answered(page, first)}/undo`);
  await back(page);
  await expect(bar(page)).toContainText(/Sam\b.* changed it since, so your answer can’t be taken back\. This is how it stands now\./);
  expect(await read(page, first)).toMatchObject({ status: 'ready', title: 'Sam’s title' });
});

test('a Back refused half way says that only part was taken back, and who changed the rest', async ({ page, standin, playwright, expectError }) => {
  const doubts = [ask('type', 'Two kinds fit it', null, 'Form'), ask('person', 'No name on it', null, 'Alex')];
  const [first, second] = await waiting(page, standin, 2, doubts, 'doubt');
  const change = await sam(page, playwright, standin, [first]);
  const { people } = await read(page, first);
  await page.goto(`/#/review/${first}`);
  await readIt(page, button(bar(page), 'Form'));
  await button(bar(page), 'Form').click();
  await file(page, first, 'Alex');
  await onShow(page, second);
  const filedAs = await read(page, first);
  expect(filedAs.people).not.toEqual(people);
  await change(first, { type: { name: 'Bill' } });
  // A later change of something else is not what stands in the way.
  await page.request.patch(`/api/documents/${first}`, { headers: headers(standin), data: { note: 'Read twice' } });
  const type = filedAs.history.find((e) => e.field === 'type' && e.who === 'Alex').id;
  expectError(400, `/api/history/${type}/undo`);
  await back(page);
  await expect(bar(page)).toContainText(/Sam\b.* changed it since, so only part of your answer could be taken back\. This is how it stands now\./);
  expect(await read(page, first)).toMatchObject({ status: 'ready', people, type: { name: 'Bill' } });
});

for (const [name, said] of [['Back', 'It’s in the Trash now, so your answer can’t be taken back.'], ['Undo', 'Not done: this document is in the Trash.']]) {
  test(`${name} on a paper put in the Trash since says that it is there`, async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    await file(page, first);
    await onShow(page, second);
    await ready(page);
    await page.keyboard.press('ArrowLeft');
    await onShow(page, first);
    // The newest entry of the answer is the first to be undone.
    const newest = Math.max(...(await read(page, first)).history.map((e) => e.id));
    expectError(404, `/api/history/${newest}/undo`);
    const trashed = await page.request.post(`/api/documents/${first}/trash`, { headers: headers(standin) });
    expect(trashed.ok()).toBe(true);
    await readIt(page, button(bar(page), name));
    await button(bar(page), name).click();
    await expect(name === 'Back' ? bar(page) : toast(page)).toContainText(said);
  });
}

test('Back leaves what somebody else changed while the answer was being saved', async ({ page, standin, playwright }) => {
  const [first, second] = await waiting(page, standin, 2);
  const change = await sam(page, playwright, standin, [first]);
  // After the save has read the document and before its change goes on: theirs is as new to the page as the answer.
  await page.route(`**/api/documents/${first}`, async (route) => {
    if (route.request().method() === 'PATCH') await change(first, { note: 'Sam’s note' });
    await route.fallback();
  });
  await page.goto(`/#/review/${first}`);
  await file(page, first);
  await onShow(page, second);
  await back(page);
  await expect(bar(page)).toContainText(takenBack('Mine'));
  expect(await read(page, first)).toMatchObject({ status: 'needs', note: 'Sam’s note' });
});

test('a double click on the last "File it" takes nothing back', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  const undone = [];
  page.on('request', (r) => { if (r.url().endsWith('/undo')) undone.push(r.url()); });
  await page.goto('/#/activity');
  await readIt(page, button(bar(page), 'Something else…'));
  await button(bar(page), 'Something else…').click();
  await bar(page).getByRole('textbox', { name: 'Title' }).fill('Typed');
  // A second press that lands on the way back the moment it stands there.
  await page.evaluate(() => {
    new MutationObserver((_, seen) => {
      const way = document.querySelector('.dk-back');
      if (!way) return;
      seen.disconnect();
      way.click();
    }).observe(document.body, { childList: true, subtree: true });
  });
  await readIt(page, button(bar(page), 'File it'));
  await button(bar(page), 'File it').dblclick();
  await expect(button(page, 'Back to the last paper')).toBeVisible();
  // Long enough for an Undo to have been sent.
  await page.waitForTimeout(500);
  expect(undone).toEqual([]);
  expect((await read(page, id)).status).toBe('ready');
});

test('two fast presses on Back take back one paper', async ({ page, standin }) => {
  const [first, second, third] = await waiting(page, standin, 3);
  await page.goto(`/#/review/${first}`);
  await file(page, first);
  await onShow(page, second);
  await file(page, second);
  await onShow(page, third);
  await readIt(page, button(bar(page), 'Back'));
  await button(bar(page), 'Back').dblclick();
  await expect(bar(page)).toContainText(takenBack('Mine'));
  // Long enough for a second paper to have been taken back.
  await page.waitForTimeout(500);
  await onShow(page, second);
  expect((await read(page, first)).status).toBe('ready');
});

test('Enter pressed again after Back over a skipped paper files nothing', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2);
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PATCH') sent.push(r.url()); });
  await page.goto(`/#/review/${first}`);
  await readIt(page, button(bar(page), 'Skip'));
  await button(bar(page), 'Skip').click();
  await onShow(page, second);
  await readIt(page, button(bar(page), 'Back'));
  await button(bar(page), 'Back').press('Enter');
  await onShow(page, first);
  // Past the moment in which a second press is taken for the first one.
  await page.waitForTimeout(600);
  await page.keyboard.press('Enter');
  await expect(bar(page).locator('.rv-q')).toBeFocused();
  // Long enough for an answer to have been sent.
  await page.waitForTimeout(500);
  expect(sent).toEqual([]);
});

test('an answer saved after Activity was left and come back to is not said to be unsent', async ({ page, standin }) => {
  const [first] = await waiting(page, standin, 2);
  let release;
  const held = new Promise((done) => { release = done; });
  await page.route(`**/api/documents/${first}`, async (route) => {
    if (route.request().method() === 'PATCH') await held;
    await route.fallback();
  });
  await page.goto('/#/activity');
  await readIt(page, button(bar(page), 'Mine'));
  const sent = page.waitForRequest((r) => r.method() === 'PATCH');
  await button(bar(page), 'Mine').click();
  await sent;
  await leave(page);
  // Leaving waits a few seconds for the answer before it goes.
  await expect(bar(page)).toHaveCount(0, { timeout: 15_000 });
  await toDesk(page);
  await expect(button(bar(page), 'Mine')).toBeVisible();
  release();
  await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
  await expect(toast(page)).not.toContainText('not sent', SOON);
});

// The pile opened from the Library, which is told how many were filed as it is closed.
async function fromLibrary(page) {
  await page.goto('/#/library');
  const more = button(page.locator('.l-note'), 'Something else…');
  await readIt(page, more);
  await more.click();
  await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toBeVisible();
  // It opens with the box to type in.
  await button(bar(page), 'Cancel').click();
}

const BACKS = {
  'is refused': {
    said: '2 papers filed',
    async before({ page, change, expectError, id }) {
      await change(id, { title: 'Sam’s title' });
      expectError(400, `/api/history/${await answered(page, id)}/undo`);
    },
    after: (page) => expect(bar(page)).toContainText('changed it since'),
  },
  'is lost': {
    said: '2 papers filed',
    async before({ page, standin, expectError }) {
      await page.route('**/api/history/*/undo', (route) => route.abort());
      expectError(0, `${standin.url}/api/history/`);
    },
    after: (page) => expect(toast(page)).toContainText('Not undone'),
  },
  works: {
    said: '1 paper filed',
    before: async () => {},
    after: (page) => expect(bar(page)).toContainText(takenBack('Mine')),
  },
};

for (const [how, { said, before, after }] of Object.entries(BACKS)) {
  test(`the papers said to be filed are those still filed after a Back that ${how}`, async ({ page, standin, playwright, expectError }) => {
    const [first, second, third] = await waiting(page, standin, 3, [TITLE], 'doubt');
    const change = await sam(page, playwright, standin, [second]);
    await fromLibrary(page);
    await file(page, first);
    await file(page, second);
    await onShow(page, third);
    await before({ page, standin, change, expectError, id: second });
    await back(page);
    await after(page);
    const close = button(page.getByRole('dialog', { name: 'Papers that need you' }), 'Close');
    await readIt(page, close);
    await close.click();
    await expect(toast(page)).toContainText(said);
  });
}

test('the suggested answer and its page are said to a screen reader, also after Back', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2, [ask('date', 'Two dates appear on it', '2025-06-12')]);
  await page.goto(`/#/review/${first}`);
  const suggested = button(bar(page), '12 June 2025');
  const said = 'Archive’s suggestion. Read on page 1.';
  await expect(suggested).toHaveAccessibleDescription(said);
  // With the answer alone, not a second time as a line of its own.
  await expect(bar(page).getByText(said)).toHaveAttribute('aria-hidden', 'true');
  await file(page, first, '12 June 2025');
  await onShow(page, second);
  await back(page);
  await onShow(page, first);
  await expect(suggested).toHaveAccessibleDescription(said);
});

test('the suggested folder is said to a screen reader', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1);
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), fix: 'collection', collection: { id: 1, name: 'Documents' } } });
  });
  await page.goto(`/#/review/${id}`);
  await expect(button(bar(page), 'Keep in Documents')).toHaveAccessibleDescription('Archive’s suggestion.');
});

test('a kind of paper that is typed is said to be new, and saved', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1, [ask('type', 'It has a letter and a form', null, 'Letter')]);
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'Something else…'));
  await button(bar(page), 'Something else…').click();
  const field = bar(page).getByRole('textbox');
  await expect(field).toHaveAttribute('placeholder', 'A kind of paper');
  await field.fill('Booking slip');
  const said = bar(page).getByRole('status');
  await expect(said).toHaveText('“Booking slip” would be a new type of paper.');
  await field.fill('');
  await expect(said).toHaveText('');
  await field.fill('Booking slip');
  await expect(said).toHaveText('“Booking slip” would be a new type of paper.');
  await button(bar(page), 'File it').click();
  await expect.poll(async () => (await read(page, id)).type?.name).toBe('Booking slip');
});

test('answers picked and not filed are still picked after Activity was left', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1, [TITLE, ask('date', 'Two dates appear on it', '2025-06-12')]);
  await page.goto('/#/activity');
  await readIt(page, button(bar(page), 'Mine'));
  await button(bar(page), 'Mine').click();
  await expect(bar(page)).toContainText('question 2 of 2');
  await leave(page);
  await expect(bar(page)).toHaveCount(0);
  await toDesk(page);
  await expect(bar(page)).toContainText('question 2 of 2');
  await expect(bar(page)).toContainText('Title: Mine');
  expect((await read(page, id)).status).toBe('needs');
});

const warns = (page) => page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })));

test('an answer being thought over is warned about on a reload, and still there after Activity was left', async ({ page, standin }) => {
  const [first, second] = await waiting(page, standin, 2, [TITLE, ask('date', 'Two dates appear on it', '2025-06-12')]);
  await asks(page, first, [TITLE]);
  await page.goto(`/#/review/${second}`);
  await readIt(page, button(bar(page), 'Mine'));
  await button(bar(page), 'Mine').click();
  await expect(bar(page)).toContainText('question 2 of 2');
  await back(page);
  await expect(bar(page)).toContainText('question 1 of 2');
  expect(await warns(page)).toBe(true);
  await leave(page);
  await expect(bar(page)).toHaveCount(0);
  await toDesk(page);
  await expect(bar(page)).toContainText('question 1 of 2');
  await expect(bar(page)).toContainText('You had answered “Mine”.');
  expect((await read(page, second)).status).toBe('needs');
});

test('an answer taken back is not kept as a new one when Activity is left', async ({ page, standin }) => {
  const [first] = await waiting(page, standin, 2);
  await page.goto(`/#/review/${first}`);
  await file(page, first);
  await back(page);
  await expect(bar(page)).toContainText(takenBack('Mine'));
  expect(await warns(page)).toBe(false);
  await leave(page);
  await expect(bar(page)).toHaveCount(0);
  await toDesk(page);
  await readIt(page, button(bar(page), 'Mine'));
  await expect(bar(page)).not.toContainText('You had answered');
});

test('an empty date says what is needed, and files nothing', async ({ page, standin }) => {
  const [id] = await waiting(page, standin, 1, [ask('date', 'Two dates appear on it', '2025-06-12', '2025-06-03')]);
  await page.goto(`/#/review/${id}`);
  await readIt(page, button(bar(page), 'Another date…'));
  await button(bar(page), 'Another date…').click();
  const field = bar(page).getByLabel('Date', { exact: true });
  await field.fill('');
  await button(bar(page), 'File it').click();
  await expect(bar(page).getByRole('alert')).toHaveText('Choose a date first, or press No date.');
  expect((await read(page, id)).status).toBe('needs');
});
