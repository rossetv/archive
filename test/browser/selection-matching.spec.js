const { test, expect } = require('./support/fixtures');

// More documents than one page of the list holds.
test.use({ standinFlags: ['-docs', '40'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const bar = (page) => page.getByRole('toolbar', { name: 'Picked papers' });
const cards = (page) => page.locator('.l-open .l-card[data-id]');
const call = (page, module, fn, ...args) => page.evaluate(([m, f, a]) => window.appModule(`./library/${m}.js`).then((x) => { x[f](...a); }), [module, fn, args]);

const post = async (page, standin, data) => {
  const res = await page.request.post('/api/bulk', { headers: { 'X-Archive': '1', Origin: standin.url }, data });
  expect(res.ok(), await res.text()).toBe(true);
};

// Every document under one tag, and the Library filtered to it.
async function openTagged(page, standin) {
  const { ids } = await (await page.request.get('/api/documents/ids')).json();
  expect(ids.length).toBeGreaterThan(60);
  await post(page, standin, { ids, op: 'add_tag', value: { name: 'Batch' } });
  const { values } = await (await page.request.get('/api/values/tag?q=Batch')).json();
  await page.goto(`/#/library?tag=${values[0].id}`);
  await expect(cards(page)).toHaveCount(60);
  return { ids, tag: values[0].id };
}

const more = async (page) => bar(page).getByRole('button', { name: 'More' }).click();

// Picks the first paper, then every match.
async function pickAll(page, total) {
  await call(page, 'pick', 'start');
  await cards(page).first().click();
  if (page.viewportSize().width < 700) {
    await more(page);
    await page.getByRole('menuitem', { name: `Pick all ${total}` }).click();
  } else await bar(page).getByRole('button', { name: `All ${total}` }).click();
  await expect(bar(page)).toContainText(`${total} picked`);
}

// What the next action would reach, without doing it.
async function reached(page) {
  let ids;
  await page.route('**/api/bulk', (route) => {
    ids = route.request().postDataJSON().ids;
    return route.fulfill({ json: { batch: 'b1', count: 0 } });
  });
  await more(page);
  await page.getByRole('menuitem', { name: 'File again with AI' }).click();
  await expect.poll(() => ids).toBeTruthy();
  await page.unroute('**/api/bulk');
  return ids;
}

const newTag = async (page, name) => {
  await bar(page).getByRole('button', { name: 'Tag' }).click();
  await page.getByRole('searchbox', { name: 'New tag' }).fill(name);
  await page.getByRole('menuitem', { name: `Add “${name}”` }).click();
};

// Keeps each request for the matching ids until the test lets it go.
async function holdIds(page) {
  const held = [];
  await page.route('**/api/documents/ids?*', (route) => { held.push(route); });
  return held;
}

const toolButtons = async (page, disabled) => {
  for (const name of ['Tag', 'Move', 'For', 'Trash']) await expect(bar(page).getByRole('button', { name, exact: true })).toHaveAttribute('aria-disabled', disabled);
};

// The list reloads on its own, as when a document arrives.
const reload = (page) => page.evaluate(() => { window.appModule('./library/data.js').then((m) => m.load()); });
const hidden = (page) => bar(page).getByText('not shown here');

test('undoing an action leaves every match picked', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await pickAll(page, ids.length);
  await newTag(page, 'Extra');
  // The action has drawn its own list before the undo starts.
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-busy', 'false');
  const asked = [];
  page.on('request', (r) => { if (r.url().includes('/api/documents/ids')) asked.push(r.url()); });
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.getByRole('status').getByText(`Undone for ${ids.length} papers`)).toBeVisible();
  await expect.poll(() => asked.length).toBe(1);
  await expect(hidden(page)).toBeHidden();
  expect(await reached(page)).toHaveLength(ids.length);
});

test('Show brings back every paper the filters hid', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await pickAll(page, ids.length);
  await more(page);
  await page.getByRole('menuitem', { name: 'Remove a tag…' }).click();
  await page.getByRole('menuitem', { name: /^Batch/ }).click();
  await expect(bar(page)).toContainText(`${ids.length} not shown here`);
  await bar(page).getByRole('button', { name: 'Show', exact: true }).click();
  await expect(cards(page).first()).toBeVisible();
  await expect(hidden(page)).toBeHidden();
  expect(await reached(page)).toHaveLength(ids.length);
});

test('a new sort keeps the picks past the first page', async ({ page, standin }) => {
  await openTagged(page, standin);
  await page.getByRole('button', { name: /^Show \d+ more$/ }).click();
  await expect.poll(() => cards(page).count()).toBeGreaterThan(60);
  await call(page, 'pick', 'start');
  for (const n of [0, 60, 61]) await cards(page).nth(n).click();
  await call(page, 'state', 'narrow', 'sort', 'oldest');
  await expect(page).toHaveURL(/sort=oldest/);
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-disabled', 'false');
  await expect(bar(page)).toContainText('3 picked');
  await expect(hidden(page)).toBeHidden();
  expect(await reached(page)).toHaveLength(3);
});

test('a paper refiled since it was picked is hidden after a reload, not acted on', async ({ page, standin }) => {
  const { ids, tag } = await openTagged(page, standin);
  await pickAll(page, ids.length);
  const gone = ids.at(-1);
  await post(page, standin, { ids: [gone], op: 'remove_tag', value: { id: tag } });
  await call(page, 'state', 'narrow', 'sort', 'title');
  await expect(bar(page)).toContainText('1 not shown here');
  expect(await reached(page)).not.toContain(gone);
});

test('nothing can be acted on until the ids after an Undo have arrived', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await pickAll(page, ids.length);
  await newTag(page, 'Extra');
  await toolButtons(page, 'false');
  const held = await holdIds(page);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect.poll(() => held.length).toBe(1);
  await toolButtons(page, 'true');
  await held[0].continue();
  await toolButtons(page, 'false');
});

test('a reload that overtakes an action keeps the buttons waiting for its ids', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await pickAll(page, ids.length);
  const held = await holdIds(page);
  await newTag(page, 'Extra');
  await expect.poll(() => held.length).toBe(1);
  await reload(page);
  await expect.poll(() => held.length).toBe(2);
  await held[0].continue();
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-busy', 'false');
  await toolButtons(page, 'true');
  await held[1].continue();
  await toolButtons(page, 'false');
  expect(await reached(page)).toHaveLength(ids.length);
});

test('a pick pushed past the most ids given by an arrival still counts', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  // At most 65 ids, as the server gives at most 500; one newer document once it has arrived.
  let arrived = false;
  await page.route('**/api/documents/ids?*', async (route) => {
    const json = await (await route.fetch()).json();
    const newer = arrived && !route.request().url().includes('sort=oldest') ? [999999] : [];
    await route.fulfill({ json: { ids: newer.concat(json.ids).slice(0, 65), total: json.total + newer.length } });
  });
  await call(page, 'pick', 'start');
  await cards(page).first().click();
  if (page.viewportSize().width < 700) {
    await more(page);
    await page.getByRole('menuitem', { name: `Pick all ${ids.length}` }).click();
  } else await bar(page).getByRole('button', { name: `All ${ids.length}` }).click();
  await expect(bar(page)).toContainText('65 picked');
  arrived = true;
  const asked = page.waitForResponse((r) => r.url().includes('/api/documents/ids'));
  await reload(page);
  await asked;
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-disabled', 'false');
  await expect(hidden(page)).toBeHidden();
  expect(await reached(page)).toHaveLength(65);
});

test('ids that arrive after the filters have changed leave the actions usable', async ({ page, standin }) => {
  const { tag } = await openTagged(page, standin);
  await call(page, 'pick', 'start');
  await cards(page).nth(0).click();
  const held = await holdIds(page);
  if (page.viewportSize().width < 700) {
    await more(page);
    await page.getByRole('menuitem', { name: /^Pick all / }).click();
  } else await bar(page).getByRole('button', { name: /^All \d+$/ }).click();
  await expect.poll(() => held.length).toBe(1);
  const loaded = page.waitForResponse((r) => r.url().includes('/api/arrivals'));
  await call(page, 'state', 'takeOff', 'tag', tag);
  await loaded;
  await held[0].continue();
  await expect(bar(page)).toContainText('1 picked');
  await cards(page).nth(1).click();
  await expect(bar(page)).toContainText('2 picked');
  await toolButtons(page, 'false');
});

// Word finds, more than are loaded, with papers close in meaning under them.
async function wordsAndClose(page) {
  await page.route('**/library/state.js', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, body: (await response.text()).replace(/PAGE = \d+/, 'PAGE = 3') });
  });
  await page.goto('/#/library?q=pay');
  const close = page.locator('.l-find-under .l-card').first();
  await expect(close).toBeVisible();
  await call(page, 'pick', 'start');
  await close.click();
  await expect(bar(page)).toContainText('1 picked');
  return { close, id: Number(await close.getAttribute('data-id')) };
}

test('a paper picked among what is close in meaning is reached, also once the list is asked again', async ({ page }) => {
  const { id } = await wordsAndClose(page);
  const { type } = await (await page.request.get(`/api/documents/${id}`)).json();
  // Its own kind, so that it is still close in the list that follows.
  await call(page, 'state', 'narrow', 'type', type.id);
  await expect(page.locator(`.l-find-under .l-card[data-id="${id}"]`)).toHaveClass(/\bpicked\b/);
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-disabled', 'false');
  await expect(hidden(page)).toBeHidden();
  expect(await reached(page)).toEqual([id]);
});

test('picking all takes the word finds, not what is close in meaning', async ({ page }) => {
  const { close } = await wordsAndClose(page);
  const { ids, total } = await (await page.request.get('/api/documents/ids?q=pay')).json();
  if (page.viewportSize().width < 700) {
    await more(page);
    await page.getByRole('menuitem', { name: `Pick all ${total}` }).click();
  } else await bar(page).getByRole('button', { name: `All ${total}` }).click();
  await expect(bar(page)).toContainText(`${total} picked`);
  await expect(close).not.toHaveClass(/\bpicked\b/);
  expect((await reached(page)).sort()).toEqual([...ids].sort());
});
