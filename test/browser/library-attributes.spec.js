const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-attributes', 'library', '-docs', '40'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const get = async (page, path) => (await page.request.get(path)).json();
const total = async (page, query) => (await get(page, `/api/facets?${query}`)).total;
const papers = (n) => `Show ${n} ${n === 1 ? 'paper' : 'papers'}`;

async function change(page, standin, method, path, data) {
  const res = await page.request.fetch(path, { method, data, headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(res.ok(), `${method} ${path}: ${res.status()} ${res.ok() ? '' : await res.text()}`).toBe(true);
  return res.status() === 204 ? null : res.json();
}

async function choose(page, query = '?sort=newest') {
  const counted = page.waitForResponse((r) => r.url().includes('/api/facets'));
  await page.goto(`/#/library${query}`);
  await counted;
  return openPanel(page);
}

async function openPanel(page) {
  await page.evaluate(async () => (await window.appModule('library/more.js')).openMore(document.getElementById('q')));
  const panel = page.getByRole('dialog', { name: 'Choose papers' });
  await expect(panel.getByRole('heading', { name: 'Date on the paper' })).toBeVisible();
  return panel;
}

const part = (panel, key) => panel.locator(`[data-group="${key}"]`);
const own = (panel, key) => panel.locator(`details[data-group="${key}"]`);
const show = (panel) => panel.locator('[data-key="show"]');

test('a picked sender opens the accounts on its own, and a picked account stays through a reload', async ({ page }) => {
  const sender = (await get(page, '/api/facets')).sender.find((v) => v.name === 'Acme Energy').value;
  let panel = await choose(page);
  await expect(own(panel, 'account')).not.toHaveAttribute('open');
  await page.keyboard.press('Escape');
  panel = await choose(page, `?sender=${sender}`);
  const account = own(panel, 'account');
  await expect(account).toHaveAttribute('open');
  await expect(account.getByRole('button', { name: /Acme Energy/ }).first()).toBeVisible();
  await expect(account.getByRole('button', { name: /Umbrella Bank/ })).toBeDisabled();
  await account.getByRole('button', { name: /1234 5678/ }).click();
  await show(panel).click();
  await expect(page).toHaveURL(/account=\d+/);
  await page.reload();
  // The panel opens only once the Library is there, and a count could still be the page's before the reload.
  await expect(page.getByRole('button', { name: /^Take off .*1234 5678/ })).toBeVisible();
  panel = await openPanel(page);
  await expect(own(panel, 'account').getByRole('button', { name: /1234 5678/ })).toHaveAttribute('aria-pressed', 'true');
});

test('an account is found by the digits of its ID', async ({ page }) => {
  const panel = await choose(page);
  const account = own(panel, 'account');
  await account.locator('summary').click();
  await account.getByRole('searchbox', { name: 'Find an account' }).fill('1234 56');
  await expect(account.getByRole('button', { name: /·/ })).toHaveCount(1);
  await expect(account.getByRole('button', { name: /1234 5678/ })).toBeVisible();
});

test('an amount typed as money is read, an unreadable or reversed one is refused, and a date of the household’s own is asked for too', async ({ page }) => {
  const panel = await choose(page);
  const amount = part(panel, 'amount');
  const from = amount.getByRole('textbox', { name: 'Amount from' });
  const upTo = amount.getByRole('textbox', { name: 'Amount up to' });
  await from.fill('lots');
  await from.press('Enter');
  await expect(amount.getByRole('alert')).toHaveText('There is no such amount.');
  await expect(show(panel)).toBeDisabled();
  await from.fill('£1,200.50');
  await from.press('Enter');
  await expect(from).toHaveValue('1200.50');
  await upTo.fill('10');
  await upTo.press('Enter');
  await expect(amount.getByRole('alert').filter({ hasText: 'From is more than up to' })).toBeVisible();
  await expect(show(panel)).toBeDisabled();
  await upTo.fill('5000');
  await upTo.press('Enter');
  const due = own(panel, 'due');
  await due.locator('summary').click();
  await due.getByLabel('Due from').fill('2000-01-01');
  await due.getByLabel('Due from').press('Tab');
  await expect(show(panel)).toHaveText(papers(await total(page, 'amount.from=1200.50&amount.to=5000&due.from=2000-01-01')) === 'Show 0 papers' ? 'No papers match' : papers(await total(page, 'amount.from=1200.50&amount.to=5000&due.from=2000-01-01')));
  await upTo.fill('');
  await upTo.press('Enter');
  await from.fill('5');
  await from.press('Enter');
  await show(panel).click();
  await expect(page).toHaveURL(/amount\.from=5&due\.from=2000-01-01/);
});

test('what an old link names of an attribute that is off is ignored, and the panel does not offer it', async ({ page, standin }) => {
  const before = await get(page, '/api/facets');
  const sender = before.sender[0].value;
  for (const key of ['sender', 'amount']) await change(page, standin, 'PATCH', `/api/attributes/${key}`, { on: false });
  const panel = await choose(page, `?sender=${sender}&amount.from=50`);
  await expect(own(panel, 'due')).toHaveCount(1);
  await expect(show(panel)).toHaveText(papers(await total(page, '')));
  await expect(part(panel, 'sender')).toHaveCount(0);
  await expect(part(panel, 'amount')).toHaveCount(0);
});

test('a household whose money has three decimals types them', async ({ page }) => {
  await page.route('**/api/facets**', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const a of json.attributes || []) if (a.key === 'amount') a.currency = 'KWD';
    await route.fulfill({ response, json });
  });
  const panel = await choose(page);
  const from = part(panel, 'amount').getByRole('textbox', { name: 'Amount from' });
  await from.fill('12.345');
  await from.press('Enter');
  await expect(from).toHaveValue('12.345');
  await show(panel).click();
  await expect(page).toHaveURL(/amount\.from=12\.345/);
});

test('a heading and a find box take the household’s own name for an attribute, with no article for one that may be no noun', async ({ page, standin }) => {
  await change(page, standin, 'PATCH', '/api/attributes/sender', { name: 'From' });
  const panel = await choose(page);
  await expect(part(panel, 'sender').getByRole('heading', { name: 'From' })).toBeVisible();
  const find = part(panel, 'sender').getByRole('searchbox', { name: 'Find in From' });
  await find.fill('qqzz');
  await expect(part(panel, 'sender').getByText('Nothing matches')).toBeVisible();
});

test('a chip goes when its attribute is turned off elsewhere', async ({ page, standin }) => {
  const sender = (await get(page, '/api/facets')).sender.find((v) => v.name === 'Acme Energy').value;
  await page.goto(`/#/library?sender=${sender}&amount.from=1`);
  await expect(page.getByRole('button', { name: 'Take off Acme Energy' })).toBeVisible();
  for (const key of ['sender', 'amount']) await change(page, standin, 'PATCH', `/api/attributes/${key}`, { on: false });
  // Whatever asks for the list again, here news of an upload.
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(page.getByRole('button', { name: /^Take off / })).toHaveCount(0);
  await expect(page).not.toHaveURL(/sender|amount/);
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
  await page.goto('/#/library');
  const read = await page.evaluate(async (typed) => {
    const { readAmount } = await window.appModule('library/state.js');
    return Object.fromEntries(typed.map((t) => [t, readAmount(t)]));
  }, Object.keys(AMOUNTS));
  expect(read).toEqual(AMOUNTS);
});
