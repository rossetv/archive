const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

// Every ready-made attribute is on, so that there is a date to set.
test.use({ standinFlags: ['-attributes', 'library'] });

const cards = (page) => page.locator('.l-open .l-card[data-id]');
const bar = (page) => page.getByRole('toolbar', { name: 'Picked papers' });
const start = (page) => page.evaluate(() => window.appModule('./library/pick.js').then((m) => m.start()));

async function pickAdded(page, standin) {
  const own = [await addDocument(page, standin), await addDocument(page, standin)];
  await page.goto('/#/library?sort=added');
  for (const { id } of own) await expect(page.locator(`.l-open .l-card[data-id="${id}"]`)).toBeVisible();
  await start(page);
  for (const { id } of own) await page.locator(`.l-open .l-card[data-id="${id}"]`).click();
  return own;
}

test('picked papers are moved to the Trash together', async ({ page, standin }) => {
  const own = await pickAdded(page, standin);
  // The day they go for good, from the server's own keeping time, in the reader's time zone.
  const { trash_days: days } = await (await page.request.get('/api/me')).json();
  const day = await page.evaluate((n) => {
    const at = new Date();
    at.setDate(at.getDate() + n);
    return at.toLocaleDateString('en-GB', { day: 'numeric', month: 'long' });
  }, days);
  await bar(page).getByRole('button', { name: 'Trash' }).click();
  await expect(page.locator('.toast .msg')).toHaveText(`2 papers are in the Trash until ${day}`);
  for (const { id } of own) {
    await expect(page.locator(`.l-open .l-card[data-id="${id}"]`)).toHaveCount(0);
    expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBe(true);
  }
});

test('an undo that leaves a paper says so', async ({ page, standin }) => {
  const own = await pickAdded(page, standin);
  await bar(page).getByRole('button', { name: 'Trash' }).click();
  await expect(page.getByRole('button', { name: 'Undo' })).toBeVisible();
  const restored = await page.request.post(`/api/documents/${own[0].id}/restore`, { headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(restored.ok()).toBe(true);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.getByRole('status').getByText('1 undone, 1 had changed since')).toBeVisible();
});

test('the picks go with the right to see the papers', async ({ page, expectError }) => {
  await page.goto('/#/library?sort=newest');
  await cards(page).first().waitFor();
  await start(page);
  await cards(page).first().click();
  await expect(bar(page)).toContainText('1 picked');
  for (const path of ['/api/documents', '/api/facets', '/api/arrivals']) expectError(403, path);
  await page.route(/\/api\/(documents|facets|arrivals)(\?|$)/, (route) => route.fulfill({ status: 403, json: { error: 'forbidden' } }));
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(bar(page)).toHaveCount(0);
  await expect(page.locator('.l-card.picked')).toHaveCount(0);
});

test('a date is set only once given, and a refusal stays under the field', async ({ page, expectError }) => {
  await page.goto('/#/library?sort=newest');
  await cards(page).first().waitFor();
  await start(page);
  await cards(page).first().click();
  await bar(page).getByRole('button', { name: 'More' }).click();
  await page.getByRole('menuitem', { name: 'Due…' }).click();
  const save = page.getByRole('button', { name: 'Save' });
  await expect(page.getByRole('menuitem', { name: 'No date' })).toBeVisible();
  const sent = [];
  await page.route('**/api/bulk', (route) => {
    sent.push(route.request().postDataJSON());
    return route.fulfill({ status: 400, json: { error: 'Due does not cover one of them.' } });
  });
  const said = page.locator('.menu[role=menu]').getByRole('alert');
  await save.click();
  await expect(said).toHaveText('Choose a date first, or press No date.');
  expect(sent).toEqual([]);
  expectError(400, '/api/bulk');
  await page.locator('.l-pick-finder input').fill('2027-01-04');
  await expect(said).toBeHidden();
  await save.click();
  await expect(said).toHaveText('Due does not cover one of them.');
  expect(sent[0]).toMatchObject({ op: 'set_value', attribute: 'due', change: { date: '2027-01-04' } });
});

test('on a phone what is under More waits for the last change where it stands, and then works', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wider bar’s More waits by itself');
  await page.goto('/#/library?sort=newest');
  await cards(page).first().waitFor();
  await start(page);
  await cards(page).first().click();
  const sent = [];
  await page.route('**/api/bulk', (route) => {
    sent.push(route.request().postDataJSON().what);
    return route.fulfill({ json: { batch: 'b1', count: 1, undoable: false } });
  });
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route(/\/api\/documents\?/, async (route) => { await held; await route.continue(); });
  const more = bar(page).getByRole('button', { name: 'More' });
  const item = (name) => page.locator('.menu[role=menu]').getByRole('menuitem', { name });
  await more.click();
  const asked = page.waitForRequest(/\/api\/documents\?/);
  await item('File again with AI').click();
  await asked;

  await more.click();
  await expect(item('Search')).toBeEnabled();
  await expect(item('Read the text again')).toBeDisabled();
  release();
  await item('Read the text again').click();
  await expect.poll(() => sent).toEqual(['classify', 'text']);
});

// The change waits at the server until it is let go, with More open over it meanwhile.
async function moreMeanwhile(page, press) {
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route('**/api/bulk', async (route) => { await held; await route.continue(); });
  await press();
  await bar(page).getByRole('button', { name: 'More' }).click();
  await expect(page.locator('.menu[role=menu]').getByRole('menuitem', { name: 'Read the text again' })).toBeDisabled();
  release();
}

test('on a phone More closes once its papers are in the Trash, and the keyboard goes to a paper', async ({ page, standin, isMobile }) => {
  test.skip(!isMobile, 'a wider bar’s More waits by itself');
  await pickAdded(page, standin);
  await moreMeanwhile(page, () => bar(page).getByRole('button', { name: 'Trash' }).click());
  await expect(page.locator('.menu[role=menu]')).toHaveCount(0);
  await expect(bar(page)).toHaveCount(0);
  await expect(page.locator('.l-open .l-card[data-id]:focus')).toHaveCount(1);
});

test('on a phone More closes once its papers have left the folder shown, and gets the keyboard', async ({ page, standin, isMobile }) => {
  test.skip(!isMobile, 'a wider bar’s More waits by itself');
  const { id } = await addDocument(page, standin);
  const { collection } = await (await page.request.get(`/api/documents/${id}`)).json();
  const { collections } = await (await page.request.get('/api/me')).json();
  await page.goto(`/#/library?collection=${collection.id}&sort=added`);
  const card = page.locator(`.l-open .l-card[data-id="${id}"]`);
  await expect(card).toBeVisible();
  await start(page);
  await card.click();
  await moreMeanwhile(page, async () => {
    await bar(page).getByRole('button', { name: 'Move' }).click();
    await page.getByRole('menuitem', { name: collections.find((c) => c.id !== collection.id).name }).click();
  });
  await expect(page.locator('.menu[role=menu]')).toHaveCount(0);
  await expect(bar(page)).toContainText('1 not shown here');
  await expect(bar(page).getByRole('button', { name: 'More' })).toBeFocused();
});

test.describe('what papers have of the household’s own', () => {
  test.use({ ownStandin: true });

  const get = async (page, path) => (await page.request.get(path)).json();
  async function change(page, standin, method, path, data) {
    const res = await page.request.fetch(path, { method, data, headers: { 'X-Archive': '1', Origin: standin.url } });
    expect(res.ok(), `${method} ${path}: ${res.status()}`).toBe(true);
    return res.status() === 204 ? null : res.json();
  }
  const attributeName = async (page, key) => (await get(page, '/api/me')).attributes.find((a) => a.key === key).name;
  const firstTwo = async (page) => (await get(page, '/api/documents?limit=60')).documents.slice(0, 2);
  const item = (page, name) => page.getByRole('menuitem', { name, exact: typeof name === 'string' });
  const pickTwo = async (page, two) => {
    await page.goto('/#/library?sort=newest');
    await cards(page).first().waitFor();
    await start(page);
    for (const d of two) await page.locator(`.l-open .l-card[data-id="${d.id}"]`).click();
  };
  const line = async (page, name) => {
    await bar(page).getByRole('button', { name: 'More' }).click();
    await item(page, name).click();
  };
  const field = (page) => page.locator('.menu[role=menu] .field');
  const heldBy = (page, two, key, read) => () => Promise.all(two.map(async (d) => read((await get(page, `/api/documents/${d.id}`)).attributes?.find((a) => a.key === key))));
  const account = (v) => v?.account?.id || '';

  test('several papers are given and relieved of the household’s own attributes, by the names it has now', async ({ page, standin }) => {
    await change(page, standin, 'PATCH', '/api/attributes/person', { name: 'Members' });
    await change(page, standin, 'PATCH', '/api/attributes/sender', { name: 'From' });
    const trip = await change(page, standin, 'POST', '/api/attributes', { name: 'Trip', kind: 'several', rule: 'The holiday the document is part of.' });
    const two = await firstTwo(page);
    const refs = (key) => heldBy(page, two, key, (v) => (v?.refs || []).map((r) => r.name).join(', '));
    await pickTwo(page, two);

    await line(page, 'Add trip…');
    await field(page).fill('Lisbon');
    await item(page, 'Add “Lisbon”').click();
    await expect.poll(refs(trip.key)).toEqual(['Lisbon', 'Lisbon']);
    await line(page, 'Remove trip…');
    await item(page, /^Lisbon/).click();
    await expect.poll(refs(trip.key)).toEqual(['', '']);

    await line(page, 'About…');
    await field(page).fill('Boiler');
    await item(page, /Boiler/).first().click();
    await expect.poll(refs('about')).toEqual(['Boiler', 'Boiler']);

    await bar(page).getByRole('button', { name: 'More' }).click();
    await expect(item(page, 'Remove members…')).toBeVisible();
    // A name that may not be a noun takes no article.
    await item(page, 'From…').click();
    await expect(page.getByRole('searchbox', { name: 'Find in From' })).toBeVisible();
  });

  test('several papers are given an account, a date and an amount, and have them cleared', async ({ page }) => {
    const two = await firstTwo(page);
    const [accountName, dueName, amountName] = await Promise.all(['account', 'due', 'amount'].map((k) => attributeName(page, k)));
    const accounts = heldBy(page, two, 'account', account);
    const dates = heldBy(page, two, 'due', (v) => v?.date || '');
    const amounts = heldBy(page, two, 'amount', (v) => v?.amount?.figure || '');
    await pickTwo(page, two);

    // Found however its ID is spaced, so that no second one is offered.
    await line(page, `${accountName}…`);
    await field(page).fill('12345678');
    await expect(item(page, /Acme Energy · 1234 5678/)).toBeVisible();
    await expect(item(page, /^Add “/)).toHaveCount(0);
    await item(page, /Acme Energy · 1234 5678/).click();
    await expect.poll(accounts).toEqual(['1234 5678', '1234 5678']);
    await line(page, `${accountName}…`);
    await field(page).fill('NEW-77');
    await item(page, 'Add “NEW-77”').click();
    await expect.poll(accounts).toEqual(['NEW-77', 'NEW-77']);
    await line(page, `${accountName}…`);
    await item(page, `No ${accountName.toLowerCase()}`).click();
    await expect.poll(accounts).toEqual(['', '']);

    await line(page, `${dueName}…`);
    await field(page).fill('2027-03-12');
    await page.getByRole('button', { name: 'Save' }).click();
    await expect.poll(dates).toEqual(['2027-03-12', '2027-03-12']);
    await line(page, `${dueName}…`);
    await item(page, 'No date').click();
    await expect.poll(dates).toEqual(['', '']);

    await line(page, `${amountName}…`);
    await field(page).fill('lots');
    await field(page).press('Enter');
    await expect(page.locator('.menu[role=menu]').getByRole('alert')).toHaveText('Archive cannot read that amount');
    await field(page).fill('£42.50');
    await field(page).press('Enter');
    await expect.poll(amounts).toEqual(['42.50', '42.50']);
    await page.getByRole('button', { name: 'Undo' }).click();
    await expect.poll(amounts).not.toContain('42.50');
    await line(page, `${amountName}…`);
    await item(page, `Clear ${amountName.toLowerCase()}`).click();
    await expect.poll(amounts).toEqual(['', '']);
  });

  test('an amount with no currency is refused where the papers use different ones', async ({ page, standin, expectError }) => {
    expectError(400, '/api/bulk');
    const name = await attributeName(page, 'amount');
    const two = await firstTwo(page);
    for (const [i, currency] of ['EUR', 'GBP'].entries()) {
      await change(page, standin, 'PATCH', `/api/documents/${two[i].id}`, { attributes: { amount: { amount: { figure: '1', currency } } } });
    }
    await pickTwo(page, two);
    await line(page, `${name}…`);
    await field(page).fill('5');
    await field(page).press('Enter');
    const alert = page.locator('.menu[role=menu]').getByRole('alert');
    await expect(alert).toHaveText('These documents use different currencies. Add one, like £42.50.');
    // A keyboard with letters and currency signs, and words that stay once the box is left.
    await expect(field(page)).not.toHaveAttribute('inputmode');
    await field(page).blur();
    await expect(alert).toBeVisible();
    await field(page).fill('£42.50');
    await field(page).press('Enter');
    await expect(page.locator('.menu[role=menu]')).toHaveCount(0);
    await expect.poll(async () => (await get(page, `/api/documents/${two[0].id}`)).attributes.find((a) => a.key === 'amount').amount.currency).toBe('GBP');
  });

  test('an account is saved by the ID that was typed, and one only picked leaves its papers as they are', async ({ page, standin }) => {
    const name = await attributeName(page, 'account');
    const two = await firstTwo(page);
    await change(page, standin, 'PATCH', `/api/documents/${two[0].id}`, { attributes: { account: { ids: ['CARD-1111', 'IBAN-2222'] } } });
    await change(page, standin, 'PATCH', `/api/documents/${two[1].id}`, { attributes: { account: { clear: true } } });
    const held = heldBy(page, two, 'account', account);
    await pickTwo(page, two);
    const choose = async (typed, row) => {
      await line(page, `${name}…`);
      await field(page).fill(typed);
      await item(page, row).click();
    };
    await choose('iban 2222', /IBAN-2222/);
    await expect.poll(held).toEqual(['IBAN-2222', 'IBAN-2222']);
    await change(page, standin, 'PATCH', `/api/documents/${two[1].id}`, { attributes: { account: { clear: true } } });
    // Found by part of an ID: the one already on it keeps the ID it shows.
    await choose('card', /CARD-1111/);
    await expect.poll(held).toEqual(['IBAN-2222', 'CARD-1111']);
  });

  test('an account picked from the list without typing is written there with its ID and saved', async ({ page }) => {
    const name = await attributeName(page, 'account');
    const two = await firstTwo(page);
    await pickTwo(page, two);
    await line(page, `${name}…`);
    const row = item(page, /^Umbrella Bank/);
    await expect(row).toContainText('Umbrella Bank · 4471 0093');
    await row.click();
    await expect.poll(heldBy(page, two, 'account', account)).toEqual(['4471 0093', '4471 0093']);
  });
});
