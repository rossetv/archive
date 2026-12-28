// The pile of papers that need an answer: one element, on the desk and grown over it. What it asks and saves is in
// review.spec.js and sitting.spec.js.
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { bar, rows, leaving, leave, small } = require('./support/pile');

// Every test settles documents, so each has an Archive of its own.
test.use({ ownStandin: true });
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
  await page.waitForTimeout(400);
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
  await expect(page.locator('#results')).toBeVisible();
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
  await small(page).nth(1).click();
  await expect(small(page).nth(1)).toHaveAttribute('aria-current', 'true');
  await expect(field(page)).toHaveCount(0);
  await small(page).nth(0).click();
  await expect(field(page)).toHaveValue('Summer fair');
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
  await page.evaluate(() => window.old.click());
  await expect(count(page)).toHaveText('2 left');
  expect((await read(page, first)).status).toBe('needs');
});
