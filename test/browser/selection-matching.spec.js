const { test, expect } = require('./support/fixtures');

// More documents than one page of the list holds.
test.use({ standinFlags: ['-docs', '40'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const bar = (page) => page.getByRole('toolbar', { name: 'Selection' });
const rows = (page) => page.locator('#results .entry');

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
  await expect(rows(page)).toHaveCount(60);
  return { ids, tag: values[0].id };
}

async function selectAllMatching(page, total) {
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await bar(page).getByRole('button', { name: /documents$|^None yet$/ }).click();
  await page.getByRole('menuitem', { name: `Select all ${total} matching` }).click();
  await expect(bar(page)).toContainText(`${total} selected`);
}

// What the next action would reach, without doing it.
async function reached(page) {
  let ids;
  await page.route('**/api/bulk', (route) => {
    ids = route.request().postDataJSON().ids;
    return route.fulfill({ json: { batch: 'b1', count: 0 } });
  });
  await bar(page).getByRole('button', { name: 'Read again' }).click();
  await page.getByRole('menuitem', { name: 'File again with AI' }).click();
  await expect.poll(() => ids).toBeTruthy();
  await page.unroute('**/api/bulk');
  return ids;
}

const sortBy = async (page, button, name) => {
  await page.locator('.lib-tools').getByRole('button', { name: button }).click();
  await page.getByRole('menuitemradio', { name }).click();
};

test('undoing an action leaves every match selected', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await selectAllMatching(page, ids.length);
  await bar(page).getByRole('button', { name: 'Tag' }).click();
  await page.getByRole('menuitem', { name: 'Find or add a tag…' }).click();
  await page.getByRole('dialog').getByRole('searchbox').fill('Extra');
  await page.getByRole('dialog').getByRole('button', { name: 'New tag “Extra”' }).click();
  // The action has drawn its own list before the undo starts.
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-busy', 'false');
  const asked = [];
  page.on('request', (r) => { if (r.url().includes('/api/documents/ids')) asked.push(r.url()); });
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.getByRole('status').getByText(`Undone for ${ids.length} documents`)).toBeVisible();
  await expect.poll(() => asked.length).toBe(1);
  await expect(bar(page).getByText('hidden by filters')).toBeHidden();
  expect(await reached(page)).toHaveLength(ids.length);
});

test('Show brings back every document the filters hid', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await selectAllMatching(page, ids.length);
  await bar(page).getByRole('button', { name: 'Tag' }).click();
  await page.getByRole('menuitem', { name: 'Remove a tag…' }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^Batch/ }).click();
  await expect(bar(page)).toContainText(`${ids.length} hidden by filters`);
  await bar(page).getByRole('button', { name: 'Show', exact: true }).click();
  await expect(rows(page).first()).toBeVisible();
  await expect(bar(page).getByText(/hidden by filters|not shown/)).toBeHidden();
  expect(await reached(page)).toHaveLength(ids.length);
});

test('a new sort keeps the ticks past the first page', async ({ page, standin }) => {
  await openTagged(page, standin);
  await page.locator('.more-row button').click();
  await expect.poll(() => rows(page).count()).toBeGreaterThan(60);
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  for (const n of [0, 60, 61]) await rows(page).nth(n).getByRole('checkbox').click();
  await sortBy(page, 'Newest', 'Oldest first');
  await expect(page).toHaveURL(/sort=oldest/);
  await expect(page.locator('.lib-tools').getByRole('button', { name: 'Oldest' })).toBeVisible();
  await expect(bar(page)).toContainText('3 selected');
  await expect(bar(page).getByText(/hidden by filters|not shown/)).toBeHidden();
  expect(await reached(page)).toHaveLength(3);
});

test('a document refiled since it was selected is hidden after a reload, not acted on', async ({ page, standin }) => {
  const { ids, tag } = await openTagged(page, standin);
  await selectAllMatching(page, ids.length);
  const gone = ids.at(-1);
  await post(page, standin, { ids: [gone], op: 'remove_tag', value: { id: tag } });
  await sortBy(page, 'Newest', 'Title A–Z');
  await expect(bar(page)).toContainText('1 hidden by filters');
  expect(await reached(page)).not.toContain(gone);
});

// The list reloads on its own, as when a document arrives.
const reload = (page) => page.evaluate(() => { window.appModule('./library/data.js').then((m) => m.load()); });

// Keeps each request for the matching ids until the test lets it go.
async function holdIds(page) {
  const held = [];
  await page.route('**/api/documents/ids?*', (route) => { held.push(route); });
  return held;
}

const toolButtons = async (page, disabled) => {
  for (const name of ['Tag', 'Details', 'Read again', 'Trash']) await expect(bar(page).getByRole('button', { name, exact: true })).toHaveAttribute('aria-disabled', disabled);
};

const newTag = async (page, name) => {
  await bar(page).getByRole('button', { name: 'Tag' }).click();
  await page.getByRole('menuitem', { name: 'Find or add a tag…' }).click();
  await page.getByRole('dialog').getByRole('searchbox').fill(name);
  await page.getByRole('dialog').getByRole('button', { name: `New tag “${name}”` }).click();
};

test('a reload while the selection menu is open leaves "all matching" whole', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await bar(page).getByRole('button', { name: /documents$|^None yet$/ }).click();
  const all = page.getByRole('menuitem', { name: `Select all ${ids.length} matching` });
  await expect(all).toBeVisible();
  const loaded = page.waitForResponse((r) => r.url().includes('/api/facets'));
  await reload(page);
  await loaded;
  await all.click();
  await expect(bar(page)).toContainText(`${ids.length} selected`);
  await expect(bar(page).getByText(/hidden by filters|not shown/)).toBeHidden();
  expect(await reached(page)).toHaveLength(ids.length);
});

test('nothing can be acted on until the ids after an Undo have arrived', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  await selectAllMatching(page, ids.length);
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
  await selectAllMatching(page, ids.length);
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

test('a tick pushed past the most ids given by an arrival still counts', async ({ page, standin }) => {
  const { ids } = await openTagged(page, standin);
  // At most 65 ids, as the server gives at most 500; one newer document once it has arrived.
  let arrived = false;
  await page.route('**/api/documents/ids?*', async (route) => {
    const json = await (await route.fetch()).json();
    const newer = arrived && !route.request().url().includes('sort=oldest') ? [999999] : [];
    await route.fulfill({ json: { ids: newer.concat(json.ids).slice(0, 65), total: json.total + newer.length } });
  });
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await bar(page).getByRole('button', { name: /documents$|^None yet$/ }).click();
  await page.getByRole('menuitem', { name: `Select first 65 of ${ids.length} matching` }).click();
  arrived = true;
  const asked = page.waitForResponse((r) => r.url().includes('/api/documents/ids'));
  await reload(page);
  await asked;
  await expect(bar(page).getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-disabled', 'false');
  await expect(bar(page).getByText(/hidden by filters|not shown/)).toBeHidden();
  expect(await reached(page)).toHaveLength(65);
});

test('ticks on documents the arrivals card leaves out still count', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=200')).json();
  await page.goto('/#/library');
  await expect(page.locator('.more-row')).toBeVisible();
  await selectAllMatching(page, documents.length);
  // Only the ticks past the first page stay.
  await rows(page).getByRole('checkbox').evaluateAll((boxes) => boxes.forEach((b) => b.click()));
  const far = await reached(page);
  expect(far.length).toBeGreaterThan(0);
  // All of them need a look, behind the four the card has room for.
  await page.route('**/api/arrivals', async (route) => {
    const json = await (await route.fetch()).json();
    const look = documents.filter((d) => !far.includes(d.id)).slice(0, 4).concat(documents.filter((d) => far.includes(d.id))).map((d) => ({ ...d, status: 'needs' }));
    await route.fulfill({ json: { ...json, processing: [], processing_total: 0, needs_look: look, needs_look_total: look.length } });
  });
  await reload(page);
  await expect(page.getByRole('region', { name: 'Arriving and needing a look' })).toContainText(`${far.length + 4} need a look`);
  await expect(bar(page).getByText(/hidden by filters|not shown/)).toBeHidden();
  expect(await reached(page)).toHaveLength(far.length);
});

test('ids that arrive after the filters have changed leave the actions usable', async ({ page, standin }) => {
  await openTagged(page, standin);
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await rows(page).nth(0).getByRole('checkbox').click();
  const held = await holdIds(page);
  await bar(page).getByRole('button', { name: '1 selected' }).click();
  await expect.poll(() => held.length).toBe(1);
  const loaded = page.waitForResponse((r) => r.url().includes('/api/arrivals'));
  await page.getByRole('button', { name: 'Remove Batch' }).click();
  await loaded;
  await expect(page.locator('.active-chips')).toHaveCount(0);
  await held[0].continue();
  await expect(page.getByRole('menuitem', { name: 'Clear selection' })).toBeVisible();
  await page.keyboard.press('Escape');
  await rows(page).nth(1).getByRole('checkbox').click();
  await expect(bar(page)).toContainText('2 selected');
  await toolButtons(page, 'false');
});

test('redrawing the list never drops the keyboard focus', async ({ page, standin }) => {
  await openTagged(page, standin);
  const press = async (control) => {
    await control.focus();
    await page.keyboard.press('Enter');
  };
  const tools = page.locator('.lib-tools');

  await press(page.locator('.more-row button'));
  await expect(page.locator('.more-row')).toHaveCount(0);
  await expect(rows(page).nth(60)).toBeFocused();

  await press(tools.getByRole('button', { name: 'Grid' }));
  await expect(tools.getByRole('button', { name: 'Grid' })).toBeFocused();

  await press(tools.getByRole('button', { name: 'Newest' }));
  await page.getByRole('menuitemradio', { name: 'Oldest first' }).press('Enter');
  await expect(tools.getByRole('button', { name: 'Oldest' })).toBeFocused();

  await press(page.getByRole('button', { name: 'Remove Batch' }));
  await expect(page.locator('.active-chips')).toHaveCount(0);
  // The last chip taken off leaves the keyboard on the current row, or on the first where none is marked, as on a
  // phone. Here the current row is the first.
  await expect(rows(page).first()).toBeFocused();

  await page.goto('/#/library?status=ready&sort=oldest');
  await press(page.getByRole('button', { name: 'Clear all' }));
  await expect(page.locator('.active-chips')).toHaveCount(0);
  await expect(tools.getByRole('button', { name: 'Oldest' })).toBeFocused();
});
