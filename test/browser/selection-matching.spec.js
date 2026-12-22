const { test, expect } = require('./support/fixtures');

// More documents than one page of the list holds.
test.use({ standinFlags: ['-docs', '40'], ownStandin: true });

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
  await page.getByRole('search').locator('button', { hasText: 'Select' }).click();
  await bar(page).locator('button', { hasText: 'documents' }).click();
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
  await bar(page).getByRole('button', { name: 'Re-run' }).click();
  await page.getByRole('menuitem', { name: 'Classify again' }).click();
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
  await page.getByRole('menuitem', { name: 'New tag…' }).click();
  await page.getByRole('dialog').getByRole('textbox').fill('Extra');
  await page.getByRole('dialog').getByRole('button', { name: 'Add' }).click();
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
  await bar(page).getByRole('button', { name: 'Show' }).click();
  await expect(rows(page).first()).toBeVisible();
  await expect(bar(page).getByText(/hidden by filters|not shown/)).toBeHidden();
  expect(await reached(page)).toHaveLength(ids.length);
});

test('a new sort keeps the ticks past the first page', async ({ page, standin }) => {
  await openTagged(page, standin);
  await page.locator('.more-row button').click();
  await expect.poll(() => rows(page).count()).toBeGreaterThan(60);
  await page.getByRole('search').locator('button', { hasText: 'Select' }).click();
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
  await expect(tools.getByRole('button', { name: 'Oldest' })).toBeFocused();

  await page.goto('/#/library?status=ready&sort=oldest');
  await press(page.getByRole('button', { name: 'Clear all' }));
  await expect(page.locator('.active-chips')).toHaveCount(0);
  await expect(tools.getByRole('button', { name: 'Oldest' })).toBeFocused();
});
