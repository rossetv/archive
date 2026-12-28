const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-attributes', 'library', '-docs', '40'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const rows = (page) => page.locator('#results .entry');

async function open(page, query = '') {
  await page.goto(`/#/library${query}`);
  await expect(rows(page).first()).toBeVisible();
}

// The rail on a wide window, the sheet on a phone.
async function filters(page) {
  if (page.viewportSize().width >= 1100) return page.getByRole('complementary', { name: 'Filters' });
  await page.getByRole('button', { name: /^Filters/ }).click();
  return page.getByRole('dialog', { name: 'Filters' });
}

// The sheet covers the list and its chips.
async function closeFilters(page) {
  if (page.viewportSize().width < 1100) await page.getByRole('dialog', { name: 'Filters' }).getByRole('button', { name: /^Show/ }).click();
}

const group = (within, key) => within.locator(`[data-group="${key}"]`);
const chip = (page, name) => page.getByRole('button', { name: `Remove ${name}`, exact: true });
const get = async (page, path) => (await page.request.get(path)).json();

async function change(page, standin, method, path, data) {
  const res = await page.request.fetch(path, { method, data, headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(res.ok(), `${method} ${path}: ${res.status()} ${res.ok() ? '' : await res.text()}`).toBe(true);
  return res.status() === 204 ? null : res.json();
}

test('a picked sender opens the accounts on its own, and a picked account stays through a reload and Back', async ({ page }) => {
  const sender = (await get(page, '/api/facets')).sender.find((v) => v.name === 'Acme Energy').value;
  await open(page);
  await expect(group(await filters(page), 'account').getByRole('button', { name: 'Account' })).toHaveAttribute('aria-expanded', 'false');
  await open(page, `?sender=${sender}`);
  let panel = await filters(page);
  const account = group(panel, 'account');
  await expect(account.getByRole('button', { name: 'Account' })).toHaveAttribute('aria-expanded', 'true');
  await expect(account.getByRole('button', { name: /Acme Energy/ }).first()).toBeVisible();
  await expect(account.getByRole('button', { name: /Umbrella Bank/ })).toHaveCount(0);

  await account.getByRole('button', { name: /1234 5678/ }).click();
  await closeFilters(page);
  // Written once the sheet is gone.
  await expect(page).toHaveURL(/account=\d+/);
  await page.reload();
  await expect(chip(page, 'Acme Energy · 1234 5678')).toBeVisible();
  await rows(page).first().press('Enter');
  await expect(page).toHaveURL(/#\/doc\//);
  await page.goBack();
  await expect(chip(page, 'Acme Energy · 1234 5678')).toBeVisible();

  panel = await filters(page);
  await group(panel, 'account').getByRole('button', { name: 'Clear' }).click();
  await closeFilters(page);
  await expect(page).not.toHaveURL(/account=/);
});

test('an account is found by the digits of its ID', async ({ page }) => {
  await open(page);
  const panel = await filters(page);
  const account = group(panel, 'account');
  await account.getByRole('button', { name: 'Account' }).click();
  await account.getByRole('searchbox', { name: 'Find an account' }).fill('1234 56');
  await expect(account.getByRole('button', { name: /·/ })).toHaveCount(1);
  await expect(account.getByRole('button', { name: /1234 5678/ })).toBeVisible();
});

test('an amount and a date asked for are chips, are in the address and are all cleared together', async ({ page, isMobile }) => {
  await open(page);
  let panel = await filters(page);
  const amount = group(panel, 'amount');
  await amount.getByRole('button', { name: 'Amount' }).click();
  await amount.getByRole('textbox', { name: 'Amount from' }).fill('lots');
  await amount.getByRole('textbox', { name: 'Amount from' }).press('Enter');
  await expect(amount.getByRole('alert')).toHaveText('There is no such amount.');
  await amount.getByRole('textbox', { name: 'Amount from' }).fill('£1,000');
  await amount.getByRole('textbox', { name: 'Amount from' }).press('Enter');
  await expect(amount.getByRole('textbox', { name: 'Amount from' })).toHaveValue('1000');
  await amount.getByRole('textbox', { name: 'Amount to' }).fill('10');
  await amount.getByRole('textbox', { name: 'Amount to' }).press('Enter');
  await expect(page.getByText('The From amount is more than the To amount.', { exact: false }).first()).toBeVisible();
  await amount.getByRole('textbox', { name: 'Amount from' }).fill('5');
  await amount.getByRole('textbox', { name: 'Amount from' }).press('Enter');
  await amount.getByRole('textbox', { name: 'Amount to' }).fill('5000');
  await amount.getByRole('textbox', { name: 'Amount to' }).press('Enter');
  const due = group(panel, 'due');
  await due.getByRole('button', { name: 'Due' }).click();
  await due.getByLabel('Due from').fill('2026-01-01');
  await due.getByLabel('Due from').press('Tab');
  await closeFilters(page);
  await expect(page).toHaveURL(/amount\.from=5&amount\.to=5000&due\.from=2026-01-01/);

  await page.reload();
  await expect(chip(page, 'Amount from £5')).toBeVisible();
  await expect(chip(page, 'Amount to £5,000')).toBeVisible();
  await expect(chip(page, 'Due from 1 Jan 2026')).toBeVisible();
  if (isMobile) await expect(page.getByRole('button', { name: 'Filters, 3 on' })).toBeVisible();
  await page.getByRole('button', { name: 'Clear all' }).click();
  await expect(page).not.toHaveURL(/amount|due/);
});

test('the marked attribute shows on rows and on tiles', async ({ page }) => {
  const doc = (await get(page, '/api/documents?limit=60')).documents.find((d) => d.own?.amount && d.status === 'ready');
  await open(page);
  const shown = /£[\d,]+\.\d\d/;
  const row = page.locator(`#results .entry[data-id="${doc.id}"]`);
  // An amount stands at the side of the row, so the grey line does not say it twice.
  await expect(row.locator('.side .amount')).toHaveText(shown);
  await expect(row.locator('.meta > .own')).toHaveCount(0);
  await expect(row).toHaveAccessibleDescription(shown);
  await page.getByRole('button', { name: 'Grid' }).click();
  await expect(row.locator('.own-line')).toHaveText(shown);
});

test('what an old link names of an attribute that is off is ignored, and nothing shows it', async ({ page, standin }) => {
  const before = await get(page, '/api/facets');
  const sender = before.sender[0].value;
  for (const key of ['sender', 'amount']) await change(page, standin, 'PATCH', `/api/attributes/${key}`, { on: false });
  await open(page, `?sender=${sender}&amount.from=50`);
  await expect(page).not.toHaveURL(/sender|amount/);
  await expect(page.getByRole('button', { name: /^Remove / })).toHaveCount(0);
  await expect(page.locator('#results .meta > .own')).toHaveCount(0);
  const panel = await filters(page);
  await expect(panel.getByRole('button', { name: 'Due' })).toBeVisible();
  await expect(panel.getByRole('heading', { name: 'Sender' }).or(panel.getByText('Sender', { exact: true }))).toHaveCount(0);
  await expect(panel.getByRole('button', { name: 'Amount' })).toHaveCount(0);
  await closeFilters(page);
  await open(page, '?q=qqzzqq').catch(() => {});
  await expect(page.getByText('No page says it. Start from a type:')).toBeVisible();
});

test('several documents are given and relieved of the household’s own attributes, by the names it has now', async ({ page, standin, hasTouch }) => {
  await change(page, standin, 'PATCH', '/api/attributes/person', { name: 'Members' });
  const trip = await change(page, standin, 'POST', '/api/attributes', { name: 'Trip', kind: 'several', rule: 'The holiday the document is part of.' });
  const two = (await get(page, '/api/documents?limit=60')).documents.slice(0, 2);
  const held = async (key) => Promise.all(two.map(async (d) => {
    const value = (await get(page, `/api/documents/${d.id}`)).attributes?.find((a) => a.key === key);
    return (value?.refs || []).map((r) => r.name).join(', ');
  }));
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  if (hasTouch) await expect(page.getByRole('toolbar', { name: 'Selection' })).toBeVisible();
  for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
  const details = async (item) => {
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
    await page.getByRole('menuitem', { name: item, exact: true }).click();
    return page.getByRole('dialog');
  };

  let dialog = await details('Add trip…');
  await dialog.getByRole('searchbox').fill('Lisbon');
  await dialog.getByRole('button', { name: 'New trip “Lisbon”' }).click();
  await expect.poll(() => held(trip.key)).toEqual(['Lisbon', 'Lisbon']);
  dialog = await details('Remove trip…');
  await dialog.getByRole('button', { name: 'Lisbon' }).click();
  await expect.poll(() => held(trip.key)).toEqual(['', '']);

  dialog = await details('About…');
  await dialog.getByRole('searchbox').fill('Boiler');
  await dialog.getByRole('button', { name: /Boiler/ }).first().click();
  await expect.poll(() => held('about')).toEqual(['Boiler', 'Boiler']);
  await expect(page.getByRole('menuitem', { name: 'Add person…' })).toHaveCount(0);
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
  await expect(page.getByRole('menuitem', { name: 'Add members…' })).toBeVisible();
});

// What a document's own amount box takes, read the same way; null is what it refuses.
const AMOUNTS = {
  '12.34': '12.34', '1,234.56': '1234.56', '140': '140', '12,50': '12.50', '-5': '-5',
  '1.234,56': '1234.56', '1.234': '1234', '1,234': '1234', '1 234,50': '1234.50', "1’234.50": '1234.50',
  '£1,000': '1000', '1.234,56 €': '1234.56', 'CHF 120.-': '120', '(12.50)': '-12.50', '12.50-': '-12.50',
  '1.000.000': '1000000', '1234.567': '1234.567',
  'lots': null, '50-': null, '1.23.4': null, '12,3456': null, '': null,
};

test('a typed amount is read as the document’s own box reads it', async ({ page }) => {
  await open(page);
  const read = await page.evaluate(async (typed) => {
    const { readAmount } = await window.appModule('library/state.js');
    return Object.fromEntries(typed.map((t) => [t, readAmount(t)]));
  }, Object.keys(AMOUNTS));
  expect(read).toEqual(AMOUNTS);
});

test('a household whose money has three decimals types them', async ({ page, isMobile }) => {
  await page.route('**/api/facets**', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const a of json.attributes || []) if (a.key === 'amount') a.currency = 'KWD';
    await route.fulfill({ response, json });
  });
  await open(page);
  let panel = await filters(page);
  const amount = group(panel, 'amount');
  await amount.getByRole('button', { name: 'Amount' }).click();
  const from = amount.getByRole('textbox', { name: 'Amount from' });
  await from.fill('12.345');
  await from.press('Enter');
  await expect(from).toHaveValue('12.345');
  await closeFilters(page);
  await expect(page).toHaveURL(/amount\.from=12\.345/);
  await page.reload();
  await expect(chip(page, 'Amount from KWD 12.345')).toBeVisible();
  if (!isMobile) return;
  panel = await filters(page);
  await expect(group(panel, 'amount').getByRole('textbox', { name: 'Amount from' })).toHaveValue('12.345');
});

test('a find box takes no article for a name that may not be a noun', async ({ page, standin }) => {
  await change(page, standin, 'PATCH', '/api/attributes/sender', { name: 'From' });
  await open(page);
  const sender = group(await filters(page), 'sender');
  const find = sender.getByRole('searchbox', { name: 'Find in From' });
  await find.fill('qqzz');
  await expect(sender.getByText('Nothing matches')).toBeVisible();
  await closeFilters(page);
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  await page.locator('#results .entry').first().getByRole('checkbox').click();
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
  await page.getByRole('menuitem', { name: 'From…', exact: true }).click();
  await expect(page.getByRole('dialog').getByRole('searchbox', { name: 'Find in From' })).toBeVisible();
});

test('a chip goes when its attribute is turned off elsewhere', async ({ page, standin }) => {
  const sender = (await get(page, '/api/facets')).sender.find((v) => v.name === 'Acme Energy').value;
  await open(page, `?sender=${sender}&amount.from=1`);
  await expect(chip(page, 'Acme Energy')).toBeVisible();
  for (const key of ['sender', 'amount']) await change(page, standin, 'PATCH', `/api/attributes/${key}`, { on: false });
  // Whatever asks for the list again, here news of an upload.
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(page.getByRole('button', { name: /^Remove / })).toHaveCount(0);
  await expect(page).not.toHaveURL(/sender|amount/);
});

test('a date shown on rows says which date it is, on a row that still fits', async ({ page, standin }) => {
  await change(page, standin, 'PATCH', '/api/attributes/due', { on_rows: true });
  const doc = (await get(page, '/api/documents?limit=60')).documents.find((d) => d.own?.date && d.status === 'ready');
  await open(page);
  const row = page.locator(`#results .entry[data-id="${doc.id}"]`);
  await expect(row.locator('.meta > .own:not(.sep)')).toHaveText(/^Due \d{1,2} \w{3} \d{4}$/);
  await expect(row).toHaveAccessibleDescription(/Due \d/);
  expect(await row.locator('.text > .meta').evaluate((m) => m.scrollWidth <= m.clientWidth)).toBe(true);
});

test('on a phone a long value on a row gives way before the sender does', async ({ page, standin, isMobile }) => {
  test.skip(!isMobile, 'a wide row has room for both');
  await change(page, standin, 'PATCH', '/api/attributes/about', { on: true, on_rows: true });
  const doc = (await get(page, '/api/documents?limit=60')).documents.find((d) => d.status === 'ready' && d.sender?.name === 'Example School');
  await change(page, standin, 'PATCH', `/api/documents/${doc.id}`, { attributes: { about: { ref: { name: 'Flat 2, 14 Harbour Street' } } } });
  await open(page);
  const meta = page.locator(`#results .entry[data-id="${doc.id}"] .text > .meta`);
  const whole = (span) => span.evaluate((el) => el.scrollWidth <= el.clientWidth);
  const sender = meta.locator('> span').filter({ hasText: 'Example School' });
  expect(await whole(sender)).toBe(true);
  expect(await whole(meta.locator('.own:not(.sep)'))).toBe(false);
});

test('several documents are given an account, a date and an amount, and have them cleared', async ({ page }) => {
  const names = Object.fromEntries((await get(page, '/api/me')).attributes.map((a) => [a.key, a.name]));
  const two = (await get(page, '/api/documents?limit=60')).documents.slice(0, 2);
  const held = async (key) => Promise.all(two.map(async (d) => {
    const v = (await get(page, `/api/documents/${d.id}`)).attributes?.find((a) => a.key === key);
    return v?.account?.id || v?.date || v?.amount?.figure || '';
  }));
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
  const details = async (key) => {
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
    await page.getByRole('menuitem', { name: `${names[key]}…`, exact: true }).click();
    return page.getByRole('dialog');
  };

  // Found however its ID is spaced, so that no second one is offered.
  let dialog = await details('account');
  await dialog.getByRole('searchbox').fill('12345678');
  await expect(dialog.getByRole('button', { name: /^New account/ })).toHaveCount(0);
  await dialog.getByRole('button', { name: /Acme Energy · 1234 5678/ }).click();
  await expect.poll(() => held('account')).toEqual(['1234 5678', '1234 5678']);
  dialog = await details('account');
  await dialog.getByRole('searchbox').fill('NEW-77');
  await dialog.getByRole('button', { name: 'New account “NEW-77”' }).click();
  await expect.poll(() => held('account')).toEqual(['NEW-77', 'NEW-77']);
  dialog = await details('account');
  await dialog.getByRole('button', { name: 'No account' }).click();
  await expect.poll(() => held('account')).toEqual(['', '']);

  dialog = await details('due');
  await dialog.getByLabel(names.due, { exact: true }).fill('2027-03-12');
  await dialog.getByRole('button', { name: `Set ${names.due.toLowerCase()}` }).click();
  await expect.poll(() => held('due')).toEqual(['2027-03-12', '2027-03-12']);
  dialog = await details('due');
  await dialog.getByRole('button', { name: `Clear ${names.due.toLowerCase()}` }).click();
  await expect.poll(() => held('due')).toEqual(['', '']);

  dialog = await details('amount');
  const box = dialog.getByLabel(names.amount, { exact: true });
  await box.fill('lots');
  await box.press('Enter');
  await expect(dialog.getByRole('alert')).toHaveText('Archive cannot read that amount');
  await box.fill('£42.50');
  await box.press('Enter');
  await expect.poll(() => held('amount')).toEqual(['42.50', '42.50']);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect.poll(() => held('amount')).not.toContain('42.50');
});

test('an amount with no currency is refused in the sheet where the documents use different ones', async ({ page, standin, expectError }) => {
  expectError(400, '/api/bulk');
  const name = (await get(page, '/api/me')).attributes.find((a) => a.key === 'amount').name;
  const two = (await get(page, '/api/documents?limit=60')).documents.slice(0, 2);
  for (const [i, currency] of ['EUR', 'GBP'].entries()) {
    await change(page, standin, 'PATCH', `/api/documents/${two[i].id}`, { attributes: { amount: { amount: { figure: '1', currency } } } });
  }
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
  await page.getByRole('menuitem', { name: `${name}…`, exact: true }).click();
  const dialog = page.getByRole('dialog');
  const box = dialog.getByLabel(name, { exact: true });
  await box.fill('5');
  await box.press('Enter');
  await expect(dialog.getByRole('alert')).toHaveText('These documents use different currencies. Add one, like £42.50.');
  // A keyboard with letters and currency signs, and words that stay once the box is left.
  await expect(box).not.toHaveAttribute('inputmode');
  await box.blur();
  await expect(dialog.getByRole('alert')).toBeVisible();
  await box.fill('£42.50');
  await box.press('Enter');
  await expect(dialog).toHaveCount(0);
  await expect.poll(async () => (await get(page, `/api/documents/${two[0].id}`)).attributes.find((a) => a.key === 'amount').amount.currency).toBe('GBP');
});

test('an account is saved by the ID that was typed, and one only picked leaves its documents as they are', async ({ page, standin }) => {
  const name = (await get(page, '/api/me')).attributes.find((a) => a.key === 'account').name;
  const two = (await get(page, '/api/documents?limit=60')).documents.slice(0, 2);
  await change(page, standin, 'PATCH', `/api/documents/${two[0].id}`, { attributes: { account: { ids: ['CARD-1111', 'IBAN-2222'] } } });
  await change(page, standin, 'PATCH', `/api/documents/${two[1].id}`, { attributes: { account: { clear: true } } });
  const held = () => Promise.all(two.map(async (d) => (await get(page, `/api/documents/${d.id}`)).attributes?.find((a) => a.key === 'account')?.account.id || ''));
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
  const pick = async (typed, row) => {
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
    await page.getByRole('menuitem', { name: `${name}…`, exact: true }).click();
    const dialog = page.getByRole('dialog');
    await dialog.getByRole('searchbox').fill(typed);
    await dialog.getByRole('button', { name: row }).click();
  };

  await pick('iban 2222', /IBAN-2222/);
  await expect.poll(held).toEqual(['IBAN-2222', 'IBAN-2222']);
  await change(page, standin, 'PATCH', `/api/documents/${two[1].id}`, { attributes: { account: { clear: true } } });
  // Found by part of an ID: the one already on it keeps the ID it shows.
  await pick('card', /CARD-1111/);
  await expect.poll(held).toEqual(['IBAN-2222', 'CARD-1111']);
});

test('an account picked from the list without typing is written there with its ID and saved', async ({ page }) => {
  const name = (await get(page, '/api/me')).attributes.find((a) => a.key === 'account').name;
  const two = (await get(page, '/api/documents?limit=60')).documents.slice(0, 2);
  const held = () => Promise.all(two.map(async (d) => (await get(page, `/api/documents/${d.id}`)).attributes?.find((a) => a.key === 'account')?.account.id || ''));
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Details' }).click();
  await page.getByRole('menuitem', { name: `${name}…`, exact: true }).click();
  const row = page.getByRole('dialog').getByRole('button', { name: /^Umbrella Bank/ });
  await expect(row).toContainText('Umbrella Bank · 4471 0093');
  await row.click();
  await expect.poll(held).toEqual(['4471 0093', '4471 0093']);
});
