const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings'] });
test.describe.configure({ mode: 'parallel' });

const panel = (page) => page.getByRole('dialog', { name: 'Filing' });
const asked = (page) => panel(page).locator('.asked');
const value = (page, name) => page.getByRole('button', { name: `Change ${name}`, exact: true });
const tick = (page, name) => page.getByRole('checkbox', { name, exact: true });
const names = (page) => page.locator('.names li > button');
const list = async (page, key) => (await (await page.request.get(`/api/taxonomy/${key}`)).json()).values;
const changes = (page) => {
  const sent = [];
  page.on('request', (r) => { if (['DELETE', 'POST'].includes(r.method()) && r.url().includes('/api/taxonomy/') && !r.url().endsWith('impact')) sent.push(new URL(r.url()).pathname); });
  return sent;
};

async function open(page, key = 'sender') {
  await page.goto(`/#/settings/attributes/${key}`);
  await expect(page.getByRole('heading', { name: / it knows$/ })).toBeVisible();
}

// The values as the test wants them, with the server never asked to change one.
const fake = (page, values) => page.route('**/api/taxonomy/sender', (route) => route.fulfill({ json: { kind: 'sender', values } }));
const impact = (page, body) => page.route('**/impact', (route) => route.fulfill({ json: { documents: 1, samples: [], ...body } }));

test('a name is found without its accents', async ({ page }) => {
  await fake(page, ['Müller', 'Crèche', 'Søren', 'Robin’s Bakery', 'Acme', 'Energy', 'Farm'].map((name, i) => ({ id: i + 1, name, count: 1 })));
  await open(page);
  const find = page.getByRole('searchbox', { name: 'Find' });
  for (const [typed, found] of [['creche', 'Crèche'], ['robin\'s', 'Robin’s Bakery']]) {
    await find.fill(typed);
    await expect(names(page)).toHaveCount(1);
    await expect(value(page, found)).toBeVisible();
  }
});

test('a delete says how many of the documents are in Trash', async ({ page }) => {
  await impact(page, { documents: 9, in_trash: 3 });
  await open(page);
  await names(page).first().click();
  await page.getByRole('button', { name: /^Delete / }).click();
  await expect(asked(page)).toContainText('12 documents, 3 of them in Trash, which keep everything else. This can’t be undone.');
});

test('without the right to view, no name is listed', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    const me = await res.json();
    await route.fulfill({ response: res, json: { ...me, perms: me.perms.filter((p) => p !== 'view') } });
  });
  const reads = [];
  page.on('request', (r) => { if (r.url().includes('/api/taxonomy/')) reads.push(r.url()); });
  await open(page);
  await expect(panel(page)).toContainText('no names are listed here');
  await expect(names(page)).toHaveCount(0);
  expect(reads).toEqual([]);
});

test('a list that fails to load says so and can be tried again', async ({ page, expectError }) => {
  let broken = true;
  await page.route('**/api/taxonomy/tag', (route) => (broken ? route.fulfill({ status: 500, json: { error: 'the database is busy' } }) : route.continue()));
  expectError(500, '/api/taxonomy/tag');
  await page.goto('/#/settings/attributes/tag');
  await expect(panel(page).getByText('the database is busy')).toBeVisible();
  broken = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(names(page).first()).toBeVisible();
});

test.describe('changing names', () => {
  test.use({ ownStandin: true });

  test('a pressed name starts selected, and is renamed on Enter', async ({ page }) => {
    await open(page);
    const [first] = await list(page, 'sender');
    await value(page, first.name).click();
    const field = page.getByRole('textbox', { name: 'Name', exact: true });
    await expect(field).toBeFocused();
    expect(await field.evaluate((el) => [el.selectionStart, el.selectionEnd])).toEqual([0, first.name.length]);
    await expect(panel(page)).toContainText(`Renaming shows the new name on ${first.count} documents.`);
    await page.keyboard.type('Renamed Company');
    await page.keyboard.press('Enter');
    await expect.poll(async () => (await list(page, 'sender')).find((v) => v.id === first.id).name).toBe('Renamed Company');
  });

  test('two names are merged only after the count and that it cannot be undone are shown', async ({ page }) => {
    await open(page);
    const [first, second] = await list(page, 'sender');
    const sent = changes(page);
    let release;
    const wait = new Promise((resolve) => { release = resolve; });
    await page.route('**/impact', async (route) => { await wait; await route.fallback(); });
    await value(page, second.name).click();
    await page.getByRole('combobox', { name: 'Same as…' }).selectOption({ label: first.name });
    await expect(asked(page).getByRole('button', { name: 'Merge' })).toBeDisabled();
    release();
    await expect(asked(page)).toContainText(`${second.count} documents will move. Archive remembers the other name. This can’t be undone.`);
    await asked(page).getByRole('button', { name: 'Keep them apart' }).click();
    expect(sent).toEqual([]);

    await value(page, second.name).or(page.getByRole('textbox', { name: 'Name', exact: true })).first().isVisible();
    await page.getByRole('combobox', { name: 'Same as…' }).selectOption({ label: first.name });
    await asked(page).getByRole('button', { name: 'Merge' }).click();
    await expect.poll(async () => (await list(page, 'sender')).map((v) => v.id)).not.toContain(second.id);
  });

  test('a shift-chosen run of names is deleted at once, after the count, and no others', async ({ page }) => {
    await open(page);
    const values = await list(page, 'sender');
    const sent = changes(page);
    await page.getByRole('button', { name: 'Choose several' }).click();
    await tick(page, values[0].name).click();
    await tick(page, values[2].name).click({ modifiers: ['Shift'] });
    await expect(panel(page)).toContainText('3 chosen');
    await page.locator('.sb-picked').getByRole('button', { name: 'Delete' }).click();
    await expect(asked(page)).toContainText(/They are cleared from \d+ documents.*This can’t be undone\./);
    await asked(page).getByRole('button', { name: 'Keep' }).click();
    expect(sent).toEqual([]);

    await page.locator('.sb-picked').getByRole('button', { name: 'Delete' }).click();
    await asked(page).getByRole('button', { name: 'Delete' }).click();
    await expect.poll(async () => (await list(page, 'sender')).map((v) => v.id)).toEqual(values.slice(3).map((v) => v.id));
    await noSidewaysScroll(page);
  });

  test('a number the documents print is removed only after they are shown', async ({ page, expectError }) => {
    await open(page, 'account');
    const account = (await list(page, 'account')).find((v) => v.ids.includes('1234 5678'));
    await value(page, `${account.own || account.of} · ${account.ids[0]}`).click();
    const sent = changes(page);
    expectError(409, `/api/taxonomy/account/${account.id}/ids`);
    await page.getByRole('button', { name: 'Remove 1234 5678' }).click();
    await expect(asked(page)).toContainText(/print (it|it\.)/);
    expect(sent).toEqual([`/api/taxonomy/account/${account.id}/ids`]);
    await asked(page).getByRole('button', { name: 'Cancel' }).click();
    expect((await list(page, 'account')).find((v) => v.id === account.id).ids).toContain('1234 5678');
  });

  test('another way a name is written is taken off and put back', async ({ page }) => {
    await open(page);
    const written = (await list(page, 'sender')).find((v) => v.also?.length);
    await value(page, written.name).click();
    await page.getByRole('button', { name: `Remove ${written.also[0]}` }).click();
    await expect.poll(async () => (await list(page, 'sender')).find((v) => v.id === written.id).also || []).not.toContain(written.also[0]);
    await page.getByRole('button', { name: 'Undo' }).click();
    await expect.poll(async () => (await list(page, 'sender')).find((v) => v.id === written.id).also || []).toContain(written.also[0]);
  });
});
