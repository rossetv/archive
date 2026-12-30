// The pile of papers that need an answer: one element, on the desk and grown over it. What it asks and saves is in
// review.spec.js and sitting.spec.js.
const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { bar, rows, leaving, leave, small } = require('./support/pile');
const { ready } = require('./support/helpers');

// Every test settles documents, so each has an Archive of its own.
test.use({ ownStandin: true, standinFlags: ['-attributes', 'library'] });
test.describe.configure({ mode: 'parallel' });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const toast = (page) => page.locator('.toasts');
const field = (page) => bar(page).getByRole('textbox', { name: 'Title' });
const larger = (page) => page.getByRole('button', { name: /^See .* larger$/ });
const count = (page) => bar(page).locator('.rv-left');
const grown = (page) => page.getByRole('dialog', { name: 'Papers that need you' });
const at = (page, hash) => expect.poll(() => page.evaluate(() => location.hash)).toBe(hash);

// Papers whose title is asked for, the first on top, and nothing else that waits.
async function papers(page, standin, count) {
  await standin.control('/ai', { mode: 'error400' });
  const ids = [];
  for (let i = 0; i < count; i++) {
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    ids.unshift(id);
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts: [{ field: 'title', why: 'The top is cut off', guess: null, others: [] }] },
    }));
  }
  await standin.control('/ai', { mode: 'ok' });
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id)));
  return ids;
}

// A press this soon after a question appears was meant for the one before it, and is ignored.
const readIt = async (page) => {
  await expect(bar(page)).toBeVisible();
  await ready(page);
};

async function type(page, text) {
  await readIt(page);
  await button(bar(page), 'Something else…').click();
  await field(page).fill(text);
}

// Holds the change to a paper until it is let go with what then becomes of it. Returns the changes sent.
async function held(page, id) {
  const sent = [];
  let go;
  const gate = new Promise((resolve) => { go = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    sent.push(route.request().postDataJSON().title);
    return (await gate)(route);
  });
  return { sent, go };
}

// The one element the title is typed into, and the pile it stands in.
const remember = (page) => page.evaluate(() => { window.was = ['#rv-input', '.dk-pile'].map((s) => document.querySelector(s)); });
const same = (page) => page.evaluate(() => {
  const [input, pile] = window.was;
  return { same: input === document.querySelector('#rv-input') && pile === document.querySelector('.dk-pile'), text: input.value, focused: input === document.activeElement, cursor: input.selectionStart };
});

const closings = {
  'the cross': (page) => button(grown(page), 'Close').click(),
  Escape: (page) => page.keyboard.press('Escape'),
  Back: (page) => page.goBack(),
};
for (const [how, close] of Object.entries(closings)) {
  test(`text typed on the desk goes along as the pile grows, and back by ${how}`, async ({ page, standin }) => {
    const [id] = await papers(page, standin, 2);
    await page.goto('/#/activity');
    await type(page, 'Summer fair');
    await page.evaluate(() => document.querySelector('#rv-input').setSelectionRange(3, 3));
    await remember(page);
    const kept = { same: true, text: 'Summer fair', focused: true, cursor: 3 };

    await larger(page).click();
    await expect(grown(page)).toBeVisible();
    await at(page, `#/review/${id}`);
    await expect.poll(() => same(page)).toEqual(kept);

    await close(page);
    await expect(grown(page)).toHaveCount(0);
    await at(page, '#/activity');
    await expect.poll(() => same(page)).toEqual(kept);
    await expect(leaving(page)).toHaveCount(0);
  });
}

test('a refresh changes nothing in the pile, in neither size', async ({ page, standin }) => {
  await papers(page, standin, 2);
  await page.goto('/#/activity');
  await type(page, 'Summer fair');
  await remember(page);
  const refresh = async () => {
    const answered = page.waitForResponse(/\/api\/activity(\?|$)/);
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await (await answered).finished();
  };
  const changes = () => page.evaluate(() => window.changed);
  await page.evaluate(() => {
    window.changed = [];
    new MutationObserver((list) => window.changed.push(...list.map((m) => m.target.className))).observe(document.querySelector('.rv-bar'), { childList: true, subtree: true });
  });
  await refresh();
  expect(await changes()).toEqual([]);
  await larger(page).click();
  await expect(grown(page)).toBeVisible();
  await refresh();
  await refresh();
  expect(await changes()).toEqual([]);
  expect(await same(page)).toMatchObject({ same: true, text: 'Summer fair', focused: true });
});

const ends = {
  'goes through': async (page, first, second, go) => {
    go((route) => route.continue());
    await expect(toast(page)).toContainText('Filed as “Mine”');
    await expect(field(page)).toHaveCount(0);
    await expect(count(page)).toHaveText('1 left');
    expect(await read(page, first)).toMatchObject({ status: 'ready', title: 'Mine' });
    // The one now asked about is the other.
    await type(page, 'Second');
    await field(page).press('Enter');
    await expect.poll(async () => (await read(page, second)).title).toBe('Second');
  },
  'is refused': async (page, first, second, go, expectError) => {
    expectError(500, `/api/documents/${first}`);
    go((route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }));
    await expect(bar(page)).toContainText('Not saved: The disk is full');
    await expect(field(page)).toHaveValue('Mine');
    await expect(count(page)).toHaveText('2 left');
    expect((await read(page, first)).status).toBe('needs');
  },
  'is lost': async (page, first, second, go, expectError) => {
    for (let i = 0; i < 3; i++) expectError(0, `/api/documents/${first}`);
    go(async (route) => { await route.fetch(); await route.abort(); });
    // Read again, and found to have arrived.
    await expect(toast(page)).toContainText('Filed as “Mine”');
    await expect(count(page)).toHaveText('1 left');
    expect(await read(page, first)).toMatchObject({ status: 'ready', title: 'Mine' });
  },
};
for (const [how, end] of Object.entries(ends)) {
  test(`growing and closing while an answer is on its way that ${how} sends it once`, async ({ page, standin, expectError }) => {
    const [first, second] = await papers(page, standin, 2);
    const { sent, go } = await held(page, first);
    await page.goto('/#/activity');
    await type(page, 'Mine');
    await field(page).press('Enter');
    await expect.poll(() => sent.length).toBe(1);
    await larger(page).click();
    await expect(grown(page)).toBeVisible();
    await button(grown(page), 'Close').click();
    await expect(grown(page)).toHaveCount(0);
    await end(page, first, second, go, expectError);
    expect(sent).toEqual(['Mine']);
  });
}

test('the typed answer to the last paper, once saved, holds nobody back', async ({ page, standin }) => {
  await papers(page, standin, 1);
  await page.goto('/#/activity');
  await larger(page).click();
  await type(page, 'Mine');
  await field(page).press('Enter');
  await expect(toast(page)).toContainText('Filed as “Mine”');
  await at(page, '#/activity');
  await expect(bar(page)).toBeHidden();
  await leave(page);
  await expect(page.locator('.l-frame')).toBeVisible();
  await at(page, '#/library');
});

test('text typed in the grown pile is asked about once on the way back to a document', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 2);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toBeVisible();
  // As the document's own Review button goes.
  await page.evaluate(async (wanted) => {
    const [{ openReview }, { navigate }] = await Promise.all([window.appModule('review/pile.js'), window.appModule('router.js')]);
    openReview(navigate, wanted);
  }, id);
  await type(page, 'Summer fair');
  await button(grown(page), 'Close').click();
  await expect(leaving(page)).toContainText('“Summer fair” is not sent yet.');
  await button(leaving(page), 'Keep editing').click();
  await expect(leaving(page)).toHaveCount(0);
  await expect(field(page)).toHaveValue('Summer fair');
  await expect(field(page)).toBeFocused();
  await at(page, `#/review/${id}`);
  await button(grown(page), 'Close').click();
  await button(leaving(page), 'Leave').click();
  await at(page, `#/doc/${id}`);
  expect((await read(page, id)).status).toBe('needs');
});

test('text typed on the desk is asked about on the way to the Library, and Escape stays', async ({ page, standin }) => {
  await papers(page, standin, 1);
  await page.goto('/#/activity');
  await type(page, 'Summer fair');
  await leave(page);
  await expect(button(leaving(page), 'Keep editing')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(leaving(page)).toHaveCount(0);
  await at(page, '#/activity');
  await expect(field(page)).toHaveValue('Summer fair');
});

test('staying after pressing Search on the desk puts the keyboard back in the answer', async ({ page, standin }) => {
  // Only a phone's bar has a Search button.
  await page.setViewportSize({ width: 390, height: 844 });
  await papers(page, standin, 1);
  await page.goto('/#/activity');
  await type(page, 'Summer fair');
  await button(page, 'Search').click();
  await button(leaving(page), 'Keep editing').click();
  await expect(page.locator('input[type=search].vh')).toHaveCount(0);
  await expect(field(page)).toBeFocused();
  await expect(field(page)).toHaveValue('Summer fair');
  await at(page, '#/activity');
});

test('a link to a paper closes to the desk, with what was typed and no question', async ({ page, standin }) => {
  const [, second] = await papers(page, standin, 2);
  await page.goto(`/#/review/${second}`);
  await type(page, 'Summer fair');
  await button(grown(page), 'Close').click();
  await at(page, '#/activity');
  await expect(leaving(page)).toHaveCount(0);
  await expect(field(page)).toHaveValue('Summer fair');
});

test('text typed for one paper waits there while another is looked at', async ({ page, standin }) => {
  await papers(page, standin, 2);
  await page.goto('/#/review');
  await type(page, 'Summer fair');
  await button(grown(page), 'Skip').click();
  await expect(small(page).nth(1)).toHaveAttribute('aria-current', 'true');
  await expect(field(page)).toHaveCount(0);
  await small(page).nth(0).click();
  await expect(field(page)).toHaveValue('Summer fair');
  await readIt(page);
  await button(grown(page), 'Back').click();
  await expect(small(page).nth(1)).toHaveAttribute('aria-current', 'true');
});

test('an answer drawn for a paper that is asked about anew after an Undo files nothing by itself', async ({ page, standin }) => {
  const [first] = await papers(page, standin, 2);
  await page.goto('/#/activity');
  await readIt(page);
  // The button of the question before, pressed once more after its paper came back.
  await page.evaluate(() => { window.old = document.querySelector('.rv-bar [data-main]'); });
  await page.evaluate(() => window.old.click());
  await expect(count(page)).toHaveText('1 left');
  await button(toast(page), 'Undo').click();
  await expect(count(page)).toHaveText('2 left');
  await readIt(page);
  const sends = await page.evaluate(() => { window.old.click(); return document.querySelector('.rv-bar').hasAttribute('aria-busy'); });
  expect(sends).toBe(false);
  await expect(count(page)).toHaveText('2 left');
  expect((await read(page, first)).status).toBe('needs');
});

for (const [what, count] of [['while another lies on top', 2], ['while none lies there', 1]]) {
  test(`a paper that came in since the pile last heard is the one that opens, ${what}`, async ({ page, standin }) => {
    const ids = await papers(page, standin, count);
    let come = false;
    await rows(page, (docs) => docs.filter((d) => ids.includes(d.id) && (come || d.id !== ids[0])));
    await page.goto('/#/activity');
    await expect(page.getByRole('heading', { name: 'Activity', level: 1 })).toBeVisible();
    await expect(bar(page)).toBeVisible({ visible: count > 1 });
    come = true;
    await page.evaluate((id) => { location.hash = `#/review/${id}`; }, ids[0]);
    const { title } = await read(page, ids[0]);
    await expect(small(page).and(page.locator('[aria-current]'))).toHaveAccessibleName(title);
    await expect(bar(page)).toContainText('What should it be called?');
    await at(page, `#/review/${ids[0]}`);
    await expect(toast(page)).not.toContainText('already sorted out');
  });
}

test('the second click of a double click on the paper answers nothing', async ({ page, standin }) => {
  const [first] = await papers(page, standin, 2);
  await page.goto('/#/activity');
  await readIt(page);
  await page.waitForTimeout(1000);
  // Clicks again in the very moment the pile has grown, however slow the machine.
  const again = page.evaluate(() => new Promise((resolve) => {
    const look = new MutationObserver(() => {
      if (!document.querySelector('.dk-grown')) return;
      look.disconnect();
      const bar = document.querySelector('.rv-bar');
      bar.querySelector('[data-main]').dispatchEvent(new MouseEvent('click', { detail: 2, bubbles: true }));
      resolve(bar.hasAttribute('aria-busy'));
    });
    look.observe(document.body, { subtree: true, childList: true, attributes: true });
  }));
  await larger(page).click();
  expect(await again).toBe(false);
  await expect(grown(page)).toBeVisible();
  await expect(count(page)).toHaveText('2 left');
  expect((await read(page, first)).status).toBe('needs');
});

// Refuses the first changes to a paper, and lets the later ones through. Returns the changes sent.
async function refused(page, id, expectError, times = 1) {
  const sent = [];
  for (let i = 0; i < times; i++) expectError(500, `/api/documents/${id}`);
  await page.route(`**/api/documents/${id}`, (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    sent.push(route.request().postDataJSON());
    return sent.length > times ? route.continue() : route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  return sent;
}

const asks = (page, id, ...doubts) => page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
  json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts: doubts.map((doubt) => ({ why: 'Not sure', guess: null, others: [], ...doubt })) },
}));

test('what is typed over a name that was refused is what is tried again, and the keyboard stays', async ({ page, standin, expectError }) => {
  const [first] = await papers(page, standin, 2);
  await asks(page, first, { field: 'sender', others: [{ value: 'Globex Gas' }] });
  const sent = await refused(page, first, expectError);
  await page.goto('/#/activity');
  await readIt(page);
  await button(bar(page), 'Someone else…').click();
  await bar(page).getByRole('textbox').fill('Globex Gas');
  await button(bar(page), 'File it').press('Enter');
  await expect(bar(page)).toContainText('Not saved: The disk is full');
  await bar(page).getByRole('textbox').fill('Northwind');
  await button(bar(page), 'Try again').press('Enter');
  await expect(toast(page)).toContainText('Northwind');
  expect(sent.map((s) => s.sender.name)).toEqual(['Globex Gas', 'Northwind']);
  await expect(bar(page)).toContainText('What should it be called?');
  await expect(bar(page).locator(':focus')).toHaveCount(1);
});

test('a type that was refused can be tried again', async ({ page, standin, expectError }) => {
  const [first] = await papers(page, standin, 2);
  await asks(page, first, { field: 'type' });
  const sent = await refused(page, first, expectError);
  await page.goto('/#/activity');
  await readIt(page);
  await button(bar(page), 'Something else…').click();
  await button(bar(page), 'Statement').click();
  await expect(bar(page)).toContainText('Not saved: The disk is full');
  await button(bar(page), 'Try again').click();
  await expect(count(page)).toHaveText('1 left');
  expect(sent).toHaveLength(2);
  expect(sent[1]).toEqual(sent[0]);
});

test('an answer the open box cannot show is tried again as it was given', async ({ page, standin, expectError }) => {
  const [first, second] = await papers(page, standin, 2);
  await asks(page, first, { field: 'account', guess: { value: '5530 1188', page: 1 }, others: [{ value: 'SM-44019', page: 1 }] });
  await asks(page, second, { field: 'date' });
  const both = await refused(page, first, expectError);
  const none = await refused(page, second, expectError);
  await page.goto('/#/activity');
  const refuse = async (opens, answer) => {
    await readIt(page);
    await button(bar(page), opens).click();
    await button(bar(page), answer).click();
    await expect(bar(page)).toContainText('Not saved: The disk is full');
    // Nothing stands there that "File it" would send as something else.
    await expect(bar(page).locator('#rv-input')).toHaveValue('');
    await button(bar(page), 'Try again').click();
  };
  await refuse('Another ID…', 'Both, it is one account');
  await expect(count(page)).toHaveText('1 left');
  await refuse('Add a date…', 'No date');
  await expect(bar(page)).toBeHidden();
  expect(both.map((s) => s.attributes.account)).toEqual(Array(2).fill({ ids: ['5530 1188', 'SM-44019'] }));
  expect(none.map((s) => s.date)).toEqual(['', '']);
});

test('"Try again" can be pressed again and again by the keyboard', async ({ page, standin, expectError }) => {
  const [first] = await papers(page, standin, 2);
  const sent = await refused(page, first, expectError, 2);
  await page.goto('/#/review');
  await type(page, 'Mine');
  await field(page).press('Enter');
  await button(bar(page), 'Try again').press('Enter');
  await expect.poll(() => sent.length).toBe(2);
  await expect(button(bar(page), 'Try again')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(count(page)).toHaveText('1 left');
  expect(sent.map((s) => s.title)).toEqual(['Mine', 'Mine', 'Mine']);
});

const SENDER_AND_TITLE = [{ field: 'sender', others: [{ value: 'Globex Gas' }] }, { field: 'title' }];

test('"Back" goes from text typed for the second question to the first, and the text waits', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 1);
  await asks(page, id, ...SENDER_AND_TITLE);
  await page.goto('/#/review');
  await readIt(page);
  await button(bar(page), 'Globex Gas').click();
  await type(page, 'Summer fair');
  await button(grown(page), 'Back').click();
  await expect(bar(page)).toContainText('Who is it from?');
  await readIt(page);
  await button(bar(page), 'Globex Gas').click();
  await expect(field(page)).toHaveValue('Summer fair');
});

test('an answer that was lost is not offered to the question gone back to', async ({ page, standin, expectError }) => {
  const [id] = await papers(page, standin, 1);
  await asks(page, id, ...SENDER_AND_TITLE);
  let down = false;
  for (let i = 0; i < 9; i++) expectError(0, `/api/documents/${id}`);
  await page.route(`**/api/documents/${id}`, (route) => {
    down ||= route.request().method() === 'PATCH';
    return down ? route.abort() : route.fallback();
  });
  await page.goto('/#/activity');
  await readIt(page);
  await button(bar(page), 'Globex Gas').click();
  await type(page, 'Summer fair');
  await field(page).press('Enter');
  await expect(button(bar(page), 'Try again')).toBeVisible();
  await button(bar(page), 'Change Sender: Globex Gas').click();
  await expect(bar(page)).toContainText('Who is it from?');
  down = false;
  await page.evaluate(() => dispatchEvent(new Event('online')));
  await expect(bar(page)).toContainText('Not saved');
  await expect(button(bar(page), 'Try again')).toHaveCount(0);
});

// Opens a paper the pile has not heard of, and holds the list it is looked up in. Returns what lets that go.
async function lookedUp(page, id, come) {
  let go;
  const gate = new Promise((resolve) => { go = resolve; });
  await page.route(/\/api\/activity(\?|$)/, async (route) => { await gate; return route.fallback(); });
  const asked = page.waitForRequest(/\/api\/activity(\?|$)/);
  await page.evaluate((wanted) => { location.hash = `#/review/${wanted}`; }, id);
  await asked;
  return () => { come(); go(); };
}

test('while a paper is looked up, no key answers for the one it takes the place of', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  let come = false;
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id) && (come || d.id !== ids[0])));
  await page.goto(`/#/review/${ids[1]}`);
  await readIt(page);
  const go = await lookedUp(page, ids[0], () => { come = true; });
  await page.keyboard.press('Enter');
  const sends = await page.evaluate(() => document.querySelector('.rv-bar').hasAttribute('aria-busy'));
  expect(sends).toBe(false);
  go();
  await expect(small(page).and(page.locator('[aria-current]'))).toHaveAccessibleName((await read(page, ids[0])).title);
  expect((await read(page, ids[1])).status).toBe('needs');
});

test('the question about leaving can be answered while a paper is looked up', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  await rows(page, (docs) => docs.filter((d) => d.id === ids[1]));
  await page.goto(`/#/review/${ids[1]}`);
  await type(page, 'Summer fair');
  await lookedUp(page, ids[0], () => {});
  await leave(page);
  await button(page, 'Leave').click();
  await at(page, '#/library');
});

test('an answer refused while something is open over the desk is said in a message', async ({ page, standin, expectError }) => {
  const [first] = await papers(page, standin, 2);
  expectError(500, `/api/documents/${first}`);
  const { sent, go } = await held(page, first);
  await page.goto('/#/activity');
  await type(page, 'Mine');
  await field(page).press('Enter');
  await expect.poll(() => sent.length).toBe(1);
  await page.getByRole('button', { name: 'Everything lately' }).click();
  await expect(page.locator('.of-lately')).toBeVisible();
  go((route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }));
  await expect(toast(page)).toContainText('Not saved: The disk is full');
});

test('papers that cannot be read are not said to be done', async ({ page, standin, expectError }) => {
  const ids = await papers(page, standin, 2);
  // The desk hears of the newest alone, so the whole list is asked for.
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: { ...json, needs_look: json.needs_look.filter((d) => d.id === ids[0]), needs_look_total: 2 } });
  });
  let broken = true;
  expectError(500, '/api/documents');
  await page.route('**/api/documents?status=needs*', (route) => (broken ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  await page.goto('/#/activity');
  await expect(bar(page)).toContainText('The papers can’t be shown');
  await expect(bar(page)).toContainText('The disk is full');
  await expect(count(page)).toBeHidden();
  broken = false;
  await button(bar(page), 'Try again').click();
  await expect(bar(page)).toContainText('What should it be called?');
  await expect(count(page)).toHaveText('2 left');
});

// The top paper waits for an AI key, which has been typed and is being tried. Returns what lets the answer come.
async function trying(page, ids, answer) {
  const [id] = ids;
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id)).map((d) => (d.id === id ? { ...d, cause: 'no_key' } : d)));
  await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'no_key', can_retry: false, reason: 'No key', doubts: [] } }));
  let go;
  const gate = new Promise((resolve) => { go = resolve; });
  await page.route('**/api/settings/ai', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.fallback()));
  await page.route('**/api/settings/ai/test', async (route) => { await gate; return route.fulfill({ json: answer }); });
  await page.goto('/#/review');
  await readIt(page);
  await button(bar(page), 'Add the key').click();
  const box = bar(page).getByRole('group', { name: /key$/ });
  await box.getByLabel('Key', { exact: true }).fill('not-a-real-key');
  const asked = page.waitForRequest('**/api/settings/ai/test');
  await button(box, 'Save and test').click();
  await asked;
  return go;
}

test('a key that turns out to work leaves alone what is being typed for the next paper', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  const [, second] = ids;
  const go = await trying(page, ids, { ok: true });
  await button(grown(page), 'Skip').click();
  await at(page, `#/review/${second}`);
  await type(page, 'Summer f');
  go();
  await expect(toast(page)).toContainText('on the way');
  await expect(field(page)).toHaveValue('Summer f');
  await page.keyboard.type('air');
  await page.keyboard.press('Enter');
  await expect.poll(async () => (await read(page, second)).title).toBe('Summer fair');
});

const goings = {
  'gone on to the next paper': (page) => button(grown(page), 'Skip').click(),
  'left Activity': (page) => leave(page),
};
for (const [how, going] of Object.entries(goings)) {
  test(`a key refused after the person has ${how} is still said`, async ({ page, standin }) => {
    const ids = await papers(page, standin, 2);
    const go = await trying(page, ids, { ok: false, message: 'The key was refused' });
    await going(page);
    await expect(bar(page).getByLabel('Key', { exact: true })).toHaveCount(0);
    go();
    await expect(toast(page)).toContainText('The key was refused');
  });
}

test('Enter twice on "Skip" skips two papers and files neither', async ({ page, standin }) => {
  const ids = await papers(page, standin, 3);
  for (const id of ids) await asks(page, id, { field: 'sender', guess: { value: 'Globex Gas', page: 1 } });
  let changes = 0;
  page.on('request', (r) => { if (r.method() === 'PATCH') changes++; });
  await page.goto('/#/review');
  await readIt(page);
  await button(grown(page), 'Skip').press('Enter');
  await at(page, `#/review/${ids[1]}`);
  await readIt(page);
  await page.keyboard.press('Enter');
  await at(page, `#/review/${ids[2]}`);
  expect(changes).toBe(0);
});

// The ids of the papers that the page sends an answer for, in turn.
function answers(page) {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PATCH') sent.push(Number(r.url().split('/').at(-1))); });
  return sent;
}

// Enter wherever the keyboard is, once the question on show has been there long enough to be answered.
async function enter(page) {
  await readIt(page);
  await page.keyboard.press('Enter');
  // Long enough for an answer to have been sent.
  await readIt(page);
}

const settleElsewhere = async (page, standin, id) => {
  expect((await page.request.post(`/api/documents/${id}/confirm`, { headers: headers(standin) })).ok()).toBe(true);
  await page.evaluate(() => dispatchEvent(new Event('focus')));
};

test('a link to another paper followed while an answer is on its way is answered, not dropped', async ({ page, standin }) => {
  const [first, second] = await papers(page, standin, 2);
  const { sent, go } = await held(page, first);
  await page.goto('/#/review');
  await type(page, 'Gas bill');
  await field(page).press('Enter');
  await expect.poll(() => sent.length).toBe(1);
  await page.evaluate((id) => { location.hash = `#/review/${id}`; }, second);
  await expect(toast(page)).toContainText('still being saved');
  await at(page, `#/review/${first}`);
  go((route) => route.fallback());
  await expect.poll(async () => (await read(page, first)).title).toBe('Gas bill');
});

test('pressing the small paper of a skipped one is not said to be coming round again', async ({ page, standin }) => {
  const [first, second] = await papers(page, standin, 2);
  await page.goto('/#/review');
  await readIt(page);
  await button(grown(page), 'Skip').click();
  await at(page, `#/review/${second}`);
  await small(page).nth(0).click();
  await at(page, `#/review/${first}`);
  await expect(toast(page)).not.toContainText('Back to what you skipped', { timeout: 2000 });
});

test('leaving Activity while who settled the paper is asked for is quiet', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 1);
  await page.goto('/#/review');
  await readIt(page);
  let go;
  const gate = new Promise((resolve) => { go = resolve; });
  let reads = 0;
  // The first look finds it settled; the one after asks by whom.
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (++reads === 2) await gate;
    return route.fallback();
  });
  await settleElsewhere(page, standin, id);
  await expect.poll(() => reads).toBe(2);
  await leave(page);
  await expect(page.locator('.rv-sheet')).toHaveCount(0);
  const answered = page.waitForResponse(`**/api/documents/${id}`);
  go();
  await (await answered).finished();
  await ready(page);
});

// What may bring another question on show, or take away what the keyboard is on, and is no answer. waits: how many
// papers there are; go opens the pile and does it, and gives the ids of those that were answered on the way.
const strays = {
  '"Next" on a paper looked back at': { waits: 3, go: async (page, ids) => {
    await enter(page);
    await at(page, `#/review/${ids[1]}`);
    await page.keyboard.press('ArrowLeft');
    await button(bar(page), 'Next').press('Enter');
    await at(page, `#/review/${ids[1]}`);
    return [ids[0]];
  } },
  'somebody else settling the only other paper, with the keyboard on "Skip"': { waits: 2, go: async (page, ids, standin) => {
    await page.keyboard.press('Tab');
    await button(grown(page), 'Skip').focus();
    await settleElsewhere(page, standin, ids[1]);
    await expect(count(page)).toHaveText('1 left');
    return [];
  } },
  '"Skip" onto the last paper, where it can be pressed no more': { waits: 2, go: async (page, ids, standin) => {
    await type(page, 'Summer fair');
    await settleElsewhere(page, standin, ids[0]);
    await expect(toast(page)).toContainText('sorted out meanwhile');
    await button(grown(page), 'Skip').press('Enter');
    await at(page, `#/review/${ids[1]}`);
    return [];
  } },
  'a click on "Skip"': { waits: 3, go: async (page, ids) => {
    await button(grown(page), 'Skip').click();
    await at(page, `#/review/${ids[1]}`);
    return [];
  } },
  '"Undo" in the pile': { waits: 2, go: async (page, ids) => {
    await enter(page);
    await at(page, `#/review/${ids[1]}`);
    await page.keyboard.press('ArrowLeft');
    await button(bar(page), 'Undo').press('Enter');
    await expect(count(page)).toHaveText('2 left');
    return [ids[0]];
  } },
  '"Back" over a filed paper': { waits: 2, go: async (page, ids) => {
    await enter(page);
    await at(page, `#/review/${ids[1]}`);
    await readIt(page);
    await button(grown(page), 'Back').press('Enter');
    await expect(count(page)).toHaveText('2 left');
    return [ids[0]];
  } },
  '"Cancel" of what was typed': { waits: 2, go: async (page) => {
    await type(page, 'Summer fair');
    await button(bar(page), 'Cancel').press('Enter');
    await expect(field(page)).toHaveCount(0);
    return [];
  } },
  'looking for a paper that was sorted out': { waits: 2, go: async (page) => {
    await page.evaluate(() => { location.hash = '#/review/999999'; });
    await expect(toast(page)).toContainText('already sorted out');
    return [];
  } },
  'the paper changing while it is looked at': { waits: 2, go: async (page, ids) => {
    await button(grown(page), 'Skip').click();
    await at(page, `#/review/${ids[1]}`);
    await readIt(page);
    await asks(page, ids[0], { field: 'title', why: 'Two titles fit it' });
    const looked = page.waitForResponse(`**/api/documents/${ids[0]}/review`);
    await page.keyboard.press('ArrowLeft');
    await looked;
    await expect(bar(page)).toContainText('Two titles fit it');
    return [];
  } },
};
for (const [what, { waits, go }] of Object.entries(strays)) {
  test(`Enter after ${what} files nothing, and the keyboard is still in the pile`, async ({ page, standin }) => {
    const ids = await papers(page, standin, waits);
    const sent = answers(page);
    await page.goto('/#/review');
    await readIt(page);
    const meant = await go(page, ids, standin);
    await expect(grown(page).locator(':focus')).toBeVisible();
    await enter(page);
    expect(sent).toEqual(meant);
  });
}

test('Enter meant for an AI key files nothing where an earlier key turns out to work meanwhile', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  const sent = answers(page);
  const go = await trying(page, ids, { ok: true });
  await button(grown(page), 'Skip').click();
  await at(page, `#/review/${ids[1]}`);
  await small(page).nth(0).click();
  await expect(bar(page)).toContainText('There is no AI key');
  await readIt(page);
  await button(bar(page), 'Add the key').click();
  await bar(page).getByLabel('Key', { exact: true }).fill('another-made-up-key');
  go();
  await at(page, `#/review/${ids[1]}`);
  await enter(page);
  expect(sent).toEqual([]);
});

test('Enter twice on "Back" at the second question of the only paper stays at the first', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 1);
  await asks(page, id, { field: 'title' }, { field: 'sender' });
  await page.goto('/#/review');
  await enter(page);
  await expect(bar(page)).toContainText('Who is it from?');
  await button(grown(page), 'Back').press('Enter');
  await expect(bar(page)).toContainText('What should it be called?');
  await enter(page);
  await expect(bar(page)).toContainText('What should it be called?');
  await expect(grown(page).locator(':focus-visible')).toBeVisible();
});

// One paper of twelve pages waits, and nothing else.
async function twelvePages(page, standin) {
  await standin.control('/ai', { mode: 'error400' });
  const buffer = fs.readFileSync(path.join(standin.info.samples, 'born-digital-12pages.pdf'));
  const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: { name: 'long.pdf', mimeType: 'application/pdf', buffer } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await asks(page, id, { field: 'title' });
  await rows(page, (docs) => docs.filter((d) => d.id === id));
  return id;
}

test('Enter on "Next page" at the last page files nothing', async ({ page, standin }) => {
  await twelvePages(page, standin);
  const sent = answers(page);
  await page.goto('/#/review');
  await readIt(page);
  const next = page.getByRole('button', { name: 'Next page' });
  await next.press('Enter');
  // Told as a person's own: without a wheel, a picture that comes late goes on with the turn and takes the page back.
  await page.locator('.rv-sheet').evaluate((el) => { el.dispatchEvent(new Event('wheel', { bubbles: true })); el.scrollTop = el.scrollHeight; });
  await expect(next).toBeDisabled();
  await enter(page);
  expect(sent).toEqual([]);
  await expect(grown(page).locator(':focus')).toBeVisible();
});

// Chromium takes the keyboard off the answer for a click on the page, and Safari for a click on a button of it too.
for (const [what, press] of Object.entries({
  '"Next page"': (page) => page.getByRole('button', { name: 'Next page' }).click(),
  'the page itself': (page) => page.locator('.rv-sheet').click({ position: { x: 20, y: 200 } }),
})) {
  test(`Enter after a click on ${what} files nothing`, async ({ page, standin }) => {
    const id = await twelvePages(page, standin);
    await asks(page, id, { field: 'title', others: [{ value: 'Summer fair' }] });
    const sent = answers(page);
    await page.goto('/#/review');
    await readIt(page);
    await expect(bar(page).locator('[data-main]')).toBeFocused();
    await press(page);
    await enter(page);
    expect(sent).toEqual([]);
  });
}

// A browser can report a scroll after the screen that held it has gone.
test('a scroll of the grown pile that is told of after it has been left does nothing', async ({ page, standin }) => {
  await papers(page, standin, 1);
  await page.goto('/#/review');
  await readIt(page);
  const sheet = await page.locator('.rv-sheet').elementHandle();
  await leave(page);
  await expect(page.locator('.rv-sheet')).toHaveCount(0);
  await sheet.evaluate((el) => el.dispatchEvent(new Event('scroll')));
});

test('"Next page" pressed while a tap’s zoom is still moving goes to the top of the next page', async ({ page, standin }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await twelvePages(page, standin);
  await page.goto('/#/review');
  await readIt(page);
  await expect(page.locator('.rv-page[data-page="1"]:not(.loading), .rv-page[data-page="2"]:not(.loading)')).toHaveCount(2);
  // The tap and the press in one go, so that the zoom has only just begun.
  await page.locator('.rv-sheet').evaluate((el) => {
    const at = el.getBoundingClientRect();
    for (const type of ['pointerdown', 'pointerup']) {
      el.dispatchEvent(new PointerEvent(type, { bubbles: true, isPrimary: true, pointerType: 'touch', clientX: at.left + at.width / 2, clientY: at.top + 120 }));
    }
    document.querySelector('[aria-label="Next page"]').click();
  });
  // How far under the top of the screen the second page comes to rest.
  await expect.poll(() => page.locator('.rv-sheet').evaluate((el) => Math.round(el.querySelector('[data-page="2"]').getBoundingClientRect().top - el.getBoundingClientRect().top))).toBe(16);
});

test('Space pressed twice on "Next page" while the first page still glides turns two pages', async ({ page, standin }) => {
  await twelvePages(page, standin);
  await page.goto('/#/review');
  await readIt(page);
  // In one go, so that the glide has only just begun. The browser presses the button as Space is let go.
  await page.getByRole('button', { name: 'Next page' }).evaluate((el) => {
    el.focus();
    for (let i = 0; i < 2; i++) {
      el.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true, cancelable: true }));
      el.click();
    }
  });
  await expect(page.locator('.rv-pageno span')).toHaveText('Page 3 of 12');
});

test('a second Enter at once on what makes the paper larger files nothing', async ({ page, standin }) => {
  await papers(page, standin, 2);
  const sent = answers(page);
  await page.goto('/#/activity');
  await readIt(page);
  // Pressed from inside the page the moment the main answer has the keyboard, whatever the machine is busy with.
  await page.evaluate(() => {
    const press = () => document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
    document.addEventListener('focusin', (e) => {
      // The browser presses the button unless the key was taken.
      if (e.target.matches('.dk-grown [data-main]') && press()) e.target.click();
    });
  });
  await larger(page).press('Enter');
  await expect(bar(page).locator('[data-main]')).toBeFocused();
  await readIt(page);
  expect(sent).toEqual([]);
});

test('Enter after an answer was refused gives that one again, not the main answer', async ({ page, standin, expectError }) => {
  const [id] = await papers(page, standin, 2);
  await asks(page, id, { field: 'title', others: [{ value: 'Summer fair' }] });
  expectError(500, `/api/documents/${id}`);
  const { sent, go } = await held(page, id);
  await page.goto('/#/review');
  await readIt(page);
  await button(bar(page), 'Summer fair').click();
  // Safari gives a button that is clicked no keyboard.
  await page.evaluate(() => document.activeElement.blur());
  go((route) => (sent.length > 1 ? route.continue() : route.fulfill({ status: 500, json: { error: 'The disk is full' } })));
  await expect(bar(page)).toContainText('The disk is full');
  await enter(page);
  expect(sent).toEqual(['Summer fair', 'Summer fair']);
});

test('Enter, Enter, Enter files three papers by their main answers', async ({ page, standin }) => {
  const ids = await papers(page, standin, 3);
  const sent = answers(page);
  await page.goto('/#/review');
  for (const id of ids) {
    await at(page, `#/review/${id}`);
    await readIt(page);
    await page.keyboard.press('Enter');
  }
  await at(page, '#/activity');
  expect(sent).toEqual(ids);
});

test('typed and sent with Enter, the next paper takes Enter for its main answer', async ({ page, standin }) => {
  const ids = await papers(page, standin, 3);
  const sent = answers(page);
  await page.goto('/#/review');
  await type(page, 'Summer fair');
  await field(page).press('Enter');
  await at(page, `#/review/${ids[1]}`);
  await enter(page);
  expect(sent).toEqual(ids.slice(0, 2));
});

test('Right goes on, and Enter then gives the main answer of the paper it went to', async ({ page, standin }) => {
  const ids = await papers(page, standin, 3);
  const sent = answers(page);
  await page.goto('/#/review');
  await readIt(page);
  await page.keyboard.press('ArrowRight');
  await at(page, `#/review/${ids[1]}`);
  await expect(bar(page).locator('[data-main]:focus-visible')).toHaveCount(1);
  await enter(page);
  expect(sent).toEqual([ids[1]]);
});

test('closed on a paper answered already, the desk asks about the next one that waits', async ({ page, standin }) => {
  const ids = await papers(page, standin, 3);
  await page.goto('/#/review');
  await enter(page);
  await at(page, `#/review/${ids[1]}`);
  // Only shown: the button Back would have it asked again.
  await page.keyboard.press('ArrowLeft');
  await expect(button(bar(page), 'Next')).toBeVisible();
  await button(grown(page), 'Close').click();
  await expect(grown(page)).toHaveCount(0);
  await expect(bar(page).locator('.rv-name')).toHaveText((await read(page, ids[1])).title);
  await expect(bar(page)).toContainText('What should it be called?');
  await expect(count(page)).toHaveText('2 left');
});

test('closed on the last paper, which somebody else has settled, the desk goes on to the letters', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 1);
  await page.goto('/#/review');
  await readIt(page);
  await settleElsewhere(page, standin, id);
  await expect(bar(page)).toContainText('already sorted out');
  await button(grown(page), 'Close').click();
  await expect(grown(page)).toHaveCount(0);
  await expect(bar(page)).toBeHidden();
  await expect(page.getByRole('heading', { name: 'Do you want this one?' })).toBeVisible();
});

test('"Skip" comes on the desk with another paper, and stays, switched off, when that one is gone', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  let come = false;
  await rows(page, (docs) => docs.filter((d) => d.id === ids[0] || (come && d.id === ids[1])));
  await page.goto('/#/activity');
  await expect(count(page)).toHaveText('1 left');
  const skip = button(bar(page), 'Skip');
  await expect(skip).toBeHidden();
  const answer = bar(page).locator('[data-main]');
  await expect(answer).toBeVisible();
  await answer.focus();
  // Whole pixels: a phone lays answers out in fractions.
  const place = async () => Object.fromEntries(Object.entries(await answer.boundingBox()).map(([side, px]) => [side, Math.round(px)]));
  come = true;
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(count(page)).toHaveText('2 left');
  await expect(skip).toBeVisible();
  await expect(answer).toBeFocused();
  const lay = await place();
  await settleElsewhere(page, standin, ids[1]);
  await expect(count(page)).toHaveText('1 left');
  // It stays where it was, switched off: gone, it would bring the answers under a finger on its way to it.
  await expect(skip).toBeDisabled();
  expect(await place()).toEqual(lay);
  await readIt(page);
  await button(bar(page), 'Something else…').click();
  await expect(skip).toBeHidden();
});

const boxes = {
  'a date': { open: 'Another date…', label: 'Date', typed: '2025-06-12' },
  'the name of a collection': { fix: 'collection', label: 'Find a collection', typed: 'Shelf 1' },
};
for (const [what, { fix, open, label, typed }] of Object.entries(boxes)) {
  test(`${what} being typed on the desk stays where it is as another paper comes`, async ({ page, standin }) => {
    const ids = await papers(page, standin, 2);
    await page.route(`**/api/documents/${ids[0]}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts: [{ field: 'date', why: 'Two dates appear on it', guess: null, others: [{ value: '2025-06-03' }] }] },
    }));
    await page.route(`**/api/documents/${ids[0]}`, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), fix } });
    });
    // More than are shown without a box to look through them.
    await page.route('**/api/me', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), collections: Array.from({ length: 14 }, (_, i) => ({ id: i + 1, name: `Shelf ${i + 1}` })) } });
    });
    let come = false;
    await rows(page, (docs) => docs.filter((d) => d.id === ids[0] || (come && d.id === ids[1])));
    await page.goto('/#/activity');
    await readIt(page);
    if (open) await button(bar(page), open).click();
    const box = bar(page).getByLabel(label, { exact: true });
    await box.fill(typed);
    const top = () => box.evaluate((el) => el.getBoundingClientRect().top);
    const was = await top();
    come = true;
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await expect(count(page)).toHaveText('2 left');
    await expect(box).toHaveValue(typed);
    await expect(box).toBeFocused();
    expect(Math.abs(await top() - was)).toBeLessThan(1);
    // Done with the box, the way on to the other paper is there.
    if (open) await button(bar(page), 'Cancel').click();
    else await box.blur();
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await expect(button(bar(page), 'Skip')).toBeVisible();
  });
}

test('names that come after the first letter are given all their room', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 1);
  await asks(page, id, { field: 'sender', others: [{ value: 'Globex Gas' }] });
  const names = ['Umbrella Bank', 'Oakridge School', 'Hill Water', 'Corner Hardware', 'Initech Insurance', 'Stark Motors'];
  let come;
  const slow = new Promise((resolve) => { come = resolve; });
  await page.route('**/api/values/sender?q=*', async (route) => {
    const q = new URL(route.request().url()).searchParams.get('q').toLowerCase();
    if (!q) await slow;
    await route.fulfill({ json: { values: names.filter((name) => name.toLowerCase().includes(q)).map((name) => ({ name })) } });
  });
  await page.goto(`/#/review/${id}`);
  await readIt(page);
  await button(bar(page), 'Someone else…').click();
  const box = bar(page).getByRole('textbox', { name: 'Sender' });
  await box.fill('Hill');
  await expect(button(bar(page), 'Hill Water')).toBeVisible();
  come();
  await box.fill('');
  await expect(button(bar(page), 'Stark Motors')).toBeVisible();
  // Nothing of the last one is cut off.
  expect(await bar(page).locator('.rv-chips').evaluate((el) => el.lastChild.getBoundingClientRect().bottom - el.getBoundingClientRect().bottom)).toBeLessThan(1);
});

for (const grown of [false, true]) {
  test(`the box for a name stays where it is as the names above it come and go, ${grown ? 'grown' : 'on the desk'}`, async ({ page, standin }) => {
    const [id] = await papers(page, standin, 1);
    await asks(page, id, { field: 'sender', others: [{ value: 'Globex Gas' }] });
    const names = ['Umbrella Bank', 'Oakridge School', 'Hill Water', 'Corner Hardware', 'Initech Insurance', 'Stark Motors'];
    await page.route('**/api/values/sender?q=*', (route) => {
      const q = new URL(route.request().url()).searchParams.get('q').toLowerCase();
      return route.fulfill({ json: { values: names.filter((name) => name.toLowerCase().includes(q)).map((name) => ({ name })) } });
    });
    await page.goto(grown ? `/#/review/${id}` : '/#/activity');
    await readIt(page);
    await button(bar(page), 'Someone else…').click();
    const box = bar(page).getByRole('textbox', { name: 'Sender' });
    await expect(button(bar(page), 'Hill Water')).toBeVisible();
    const top = () => box.evaluate((el) => el.getBoundingClientRect().top);
    const was = await top();
    const tops = {};
    const type = async (typed, seen) => {
      await box.fill(typed);
      await seen();
      tops[typed] = Math.abs(await top() - was) < 1;
    };
    await type('Hill', () => expect(button(bar(page), 'Umbrella Bank')).toHaveCount(0));
    const long = 'Northwind Traders and Sons of the Upper Valley, Household Department';
    await type(long, () => expect(bar(page).getByRole('status').filter({ hasText: 'would be a new name' })).toBeVisible());
    await type('', () => expect(button(bar(page), 'Umbrella Bank')).toBeVisible());
    expect(tops).toEqual({ Hill: true, [long]: true, '': true });
  });
}

test('a press on an answer that the row with "Skip" has just moved, before it is painted, files nothing', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  let come = false;
  await rows(page, (docs) => docs.filter((d) => d.id === ids[0] || (come && d.id === ids[1])));
  const sent = answers(page);
  await page.goto('/#/activity');
  await readIt(page);
  // Pressed the moment the row with "Skip" is under the answers, on a machine so busy that nothing is painted for a while.
  const pressed = page.evaluate(() => new Promise((done) => {
    const foot = document.querySelector('.rv-foot');
    new MutationObserver((_, seen) => {
      if (foot.hidden) return;
      seen.disconnect();
      for (const until = performance.now() + 400; performance.now() < until;);
      document.querySelector('.rv-bar [data-main]').click();
      done();
    }).observe(foot, { attributeFilter: ['hidden'] });
  }));
  come = true;
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await pressed;
  // What a press sends has left by the end of this.
  await ready(page);
  await expect(count(page)).toHaveText('2 left');
  expect(sent).toEqual([]);
});

test('papers that wait for the same key join the one on show, but not while a key is typed for it', async ({ page, standin }) => {
  const ids = await papers(page, standin, 3);
  let come = 1;
  await rows(page, (docs) => docs.filter((d) => ids.slice(-come).includes(d.id)).map((d) => ({ ...d, cause: 'no_key' })));
  const refresh = async (n) => {
    come = n;
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await expect(count(page)).toHaveText(`${n} left`);
  };
  await page.goto('/#/activity');
  await expect(bar(page)).toContainText('1 paper can’t be read without one');
  await refresh(2);
  await expect(bar(page)).toContainText('2 papers can’t be read without one');
  await readIt(page);
  await button(bar(page), 'Add the key').click();
  const key = bar(page).getByLabel('Key', { exact: true });
  await key.fill('not-a-real-key');
  await refresh(3);
  await expect(bar(page)).toContainText('2 papers can’t be read without one');
  await expect(key).toHaveValue('not-a-real-key');
  await expect(key).toBeFocused();
  // Nothing comes under the box, which would move its buttons.
  await expect(bar(page).locator('.rv-foot')).toBeHidden();
  await readIt(page);
  await button(bar(page), 'Cancel').click();
  await refresh(3);
  await expect(bar(page)).toContainText('3 papers can’t be read without one');
});

test('others that join a paper with a marked page leave no mark under their one question', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  let come = 1;
  await rows(page, (docs) => docs.filter((d) => ids.slice(-come).includes(d.id)).map((d) => ({ ...d, cause: 'ai_refused', can_retry: true })));
  await asks(page, ids[1], { field: 'sender', guess: { value: 'Globex Gas', page: 1, box: { x: 0.1, y: 0.1, w: 0.3, h: 0.05 } } });
  await page.goto('/#/activity');
  await expect(page.locator('.rv-mark.shown')).toHaveCount(1);
  come = 2;
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(button(bar(page), 'Retry all 2')).toBeVisible();
  await expect(page.locator('.rv-mark.shown')).toHaveCount(0);
});

test('"Skip" pressed before the settings are read does not lead from the next paper to Settings', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id)).map((d) => (d.id === ids[0] ? { ...d, cause: 'no_key' } : d)));
  let go;
  const gate = new Promise((resolve) => { go = resolve; });
  await page.route('**/api/settings/ai', async (route) => { await gate; return route.fulfill({ json: { read: { model: '' }, classify: { model: '' } } }); });
  await page.goto('/#/activity');
  await readIt(page);
  const asked = page.waitForRequest('**/api/settings/ai');
  await button(bar(page), 'Add the key').click();
  await asked;
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('What should it be called?');
  const read = page.waitForResponse('**/api/settings/ai');
  go();
  await read;
  await expect(page).not.toHaveURL(/settings/, { timeout: 2000 });
  await expect(bar(page)).toContainText('What should it be called?');
});

test('an older key box whose key works leaves a newer one, and what is typed in it', async ({ page, standin }) => {
  const ids = await papers(page, standin, 2);
  // A scan: no text yet, so the reading key is asked for first and the other is still needed after it.
  await page.route(`**/api/documents/${ids[0]}/text*`, (route) => route.fulfill({ json: { text: '' } }));
  // Reading and filing use different providers, and neither has a key: one alone moves nothing on.
  await page.route('**/api/settings/ai', async (route) => {
    if (route.request().method() === 'PUT') return route.fulfill({ json: {} });
    const response = await route.fetch();
    return route.fulfill({ response, json: { ...await response.json(), openai_key: { set: false }, anthropic_key: { set: false }, read: { provider: 'openai', model: 'm' }, classify: { provider: 'anthropic', model: 'm' } } });
  });
  const go = await trying(page, ids, { ok: true });
  await button(grown(page), 'Skip').click();
  await small(page).nth(0).click();
  await expect(bar(page)).toContainText('There is no AI key');
  await readIt(page);
  await button(bar(page), 'Add the key').click();
  const key = bar(page).getByLabel('Key', { exact: true });
  await key.fill('another-made-up-key');
  go();
  await expect(toast(page)).toContainText('still needs');
  await expect(key).toHaveValue('another-made-up-key');
});

test('a paper the AI refused that also waits for a folder can be read again', async ({ page, standin }) => {
  const [id] = await papers(page, standin, 1);
  await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
    json: { cause: 'ai_refused', can_retry: true, reason: 'Refused', doubts: [] },
  }));
  // A collection rule may still claim it.
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    return route.fulfill({ response, json: { ...await response.json(), waiting: true } });
  });
  const sent = [];
  await page.route(`**/api/documents/${id}/rerun`, (route) => { sent.push(route.request().postDataJSON()); return route.fulfill({ json: {} }); });
  await page.goto('/#/review');
  await readIt(page);
  await expect(bar(page)).toContainText('Where does it belong?');
  await button(bar(page), 'Try again').click();
  await expect.poll(() => sent).toEqual([{ what: 'retry' }]);
});

const unasked = {
  'where the settings could not be read': async (page, add, expectError) => {
    expectError(500, '/api/settings/ai');
    await page.route('**/api/settings/ai', (route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }));
    await readIt(page);
    await add.click();
    await expect(toast(page)).toContainText('The disk is full');
  },
  // The second click of a double click that began before the question came up.
  'after a press that came too soon': async (page, add) => {
    await readIt(page);
    // By the event's own time, or on a slow machine it would come late enough to be a press of its own.
    await add.evaluate((el) => {
      const click = new MouseEvent('click', { bubbles: true, cancelable: true, detail: 2 });
      Object.defineProperty(click, 'timeStamp', { value: 0 });
      el.dispatchEvent(click);
    });
  },
};
for (const [when, pressIt] of Object.entries(unasked)) {
  test(`papers that wait for the same key still join ${when}`, async ({ page, standin, expectError }) => {
    const ids = await papers(page, standin, 2);
    let come = 1;
    await rows(page, (docs) => docs.filter((d) => ids.slice(-come).includes(d.id)).map((d) => ({ ...d, cause: 'no_key' })));
    await page.goto('/#/activity');
    await expect(bar(page)).toContainText('1 paper can’t be read without one');
    await pressIt(page, button(bar(page), 'Add the key'), expectError);
    come = 2;
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await expect(bar(page)).toContainText('2 papers can’t be read without one');
  });
}

for (const [size, address] of [['on the desk', '/#/activity'], ['in the grown pile', '/#/review']]) {
  for (const [how, leaves] of [['Escape', (page) => page.keyboard.press('Escape')], ['"Cancel"', (page) => button(bar(page), 'Cancel').press('Enter')]]) {
    test(`${how} gives the keyboard back to the button that opened the box, ${size}`, async ({ page, standin }) => {
      await papers(page, standin, 2);
      const sent = answers(page);
      await page.goto(address);
      await readIt(page);
      const opens = button(bar(page), 'Something else…');
      await opens.press('Enter');
      await expect(field(page)).toBeFocused();
      await leaves(page);
      await expect(opens).toBeFocused();
      await enter(page);
      await expect(field(page)).toBeFocused();
      expect(sent).toEqual([]);
    });
  }
}
