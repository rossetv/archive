// The household's attributes on a document: their rows, what adds one, the ID on the page and the way to the rest.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openDetails, besidePaper, saveSaid } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'library'] });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const held = async (page, id, key) => (await read(page, id)).attributes?.find((v) => v.key === key);
const set = async (page, standin, id, attributes) => {
  const res = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { attributes } });
  expect(res.ok(), await res.text()).toBe(true);
};

async function bill(page) {
  const title = 'Electricity bill Dec 2026';
  const { documents } = await (await page.request.get(`/api/documents?q=${encodeURIComponent(title)}`)).json();
  return documents.find((d) => d.title === title);
}

async function open(page, id) {
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toBeVisible();
  return openDetails(page);
}

const row = (panel, name) => panel.locator('.drow').filter({ has: panel.page().locator('.k', { hasText: new RegExp(`^${name}$`) }) });
const add = (panel) => panel.getByRole('button', { name: 'Add attribute' });
async function choose(panel, name) {
  await add(panel).click();
  await panel.page().getByRole('menuitem', { name }).click();
}

test('a value opens the Library on the documents that share it', async ({ page }) => {
  const { id } = await bill(page);
  const doc = await read(page, id);
  const account = doc.attributes.find((v) => v.key === 'account').account;
  const panel = await open(page, id);
  await expect(row(panel, 'Account')).toContainText('Acme Energy · 1234 5678');
  await expect(panel.getByRole('link', { name: `See all ${doc.see_all.account} from Acme Energy · 1234 5678` })).toHaveAttribute('href', `#/library?account=${account.value_id}`);
  await expect(panel.getByRole('link', { name: `See all ${doc.see_all.sender} from Acme Energy` })).toHaveAttribute('href', `#/library?sender=${doc.sender.id}`);
  await expect(panel.getByRole('link', { name: doc.people[0].name, exact: true })).toHaveAttribute('href', `#/library?person=${doc.people[0].id}`);
  await expect(panel.getByRole('link', { name: doc.tags[0].name, exact: true })).toHaveAttribute('href', `#/library?tag=${doc.tags[0].id}`);
  await panel.getByRole('link', { name: /See all \d+ from Acme Energy · 1234 5678/ }).click();
  await expect(page).toHaveURL(new RegExp(`#/library\\?account=${account.value_id}$`));
});

test('the copy button copies the ID alone', async ({ page, context, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium lets a test read the clipboard');
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  const panel = await open(page, (await bill(page)).id);
  await panel.getByRole('button', { name: 'Copy 1234 5678' }).click();
  await expect(panel.getByRole('status').filter({ hasText: 'Copied' })).toBeAttached();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('1234 5678');
});

test('the ID is outlined on the page once it is drawn, and filled while its row holds the keyboard', async ({ page }) => {
  const { id } = await bill(page);
  const asked = [];
  page.on('request', (r) => r.url().includes(`/api/documents/${id}`) && asked.push(new URL(r.url()).pathname.split('/').pop()));
  await page.goto(`/#/doc/${id}`);
  const box = page.locator('.read-box');
  await expect(box).toHaveCount(1);
  expect(asked.indexOf('places')).toBeGreaterThan(asked.indexOf(String(id)));
  await expect(box).not.toHaveClass(/lit/);
  // A sheet of the details covers the page.
  if (!besidePaper(page)) return;
  await page.getByRole('button', { name: /^Account: Acme/ }).focus();
  await expect(box).toHaveClass(/lit/);
  await page.getByRole('textbox', { name: 'Title' }).focus();
  await expect(box).not.toHaveClass(/lit/);
});

test('Add attribute offers what the document has no value for, and a row left empty goes again', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await set(page, standin, id, { due: { date: '2027-01-04' } });
  const panel = await open(page, id);
  await expect(row(panel, 'Due')).toContainText('4 Jan 2027');
  await expect(row(panel, 'Number')).toHaveCount(0);

  await add(panel).click();
  const items = page.getByRole('menuitem');
  await expect(items.filter({ hasText: /^Number/ })).toHaveCount(1);
  await expect(items.filter({ hasText: /^Due/ })).toHaveCount(0);
  await expect(items.filter({ hasText: /^(Sender|Type|People|Tags|Note)/ })).toHaveCount(0);
  await items.filter({ hasText: /^Number/ }).click();
  const box = panel.getByRole('textbox', { name: 'Number' });
  await expect(box).toBeFocused();
  await box.press('Escape');
  await expect(row(panel, 'Number')).toHaveCount(0);
  await expect(add(panel)).toBeFocused();

  await choose(panel, /^Number/);
  await box.fill('AE-20417');
  await box.press('Enter');
  await expect.poll(async () => (await held(page, id, 'number'))?.text).toBe('AE-20417');
  const value = panel.getByRole('button', { name: 'Number: AE-20417. Change' });
  await expect(value).toBeVisible();

  await value.click();
  await box.fill('');
  await box.press('Enter');
  await expect(row(panel, 'Number')).toHaveCount(0);
  await expect(add(panel)).toBeFocused();
  await expect.poll(async () => held(page, id, 'number')).toBeUndefined();
});

test('an amount and a date are typed in place', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const panel = await open(page, id);
  await choose(panel, /^Amount/);
  const amount = panel.getByRole('textbox', { name: 'Amount' });
  await expect(amount).toHaveAttribute('inputmode', 'decimal');
  await amount.fill('£1234.5');
  await amount.press('Enter');
  await expect(row(panel, 'Amount')).toContainText('£1,234.50');

  await choose(panel, /^Expires/);
  const expires = panel.getByLabel('Expires', { exact: true });
  // A passport runs out years from now, which the document's own date may not. A day picked is saved at once.
  await expires.fill('2034-03-09');
  await expect.poll(async () => (await held(page, id, 'expires'))?.date).toBe('2034-03-09');
  await expect(row(panel, 'Expires')).toContainText('9 Mar 2034');
});

test('an ID that is typed joins the account that has it, and is not outlined', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const known = (await held(page, (await bill(page)).id, 'account')).account;
  const panel = await open(page, id);
  await choose(panel, /^Account/);
  const box = panel.getByRole('combobox', { name: 'Account' });
  await box.fill('1234-5678');
  const looked = page.waitForResponse((r) => r.url().endsWith(`/api/documents/${id}/places`));
  await box.press('Enter');
  await expect.poll(async () => (await held(page, id, 'account'))?.account.value_id).toBe(known.value_id);
  // Named after the account it joined, in the spelling that account has.
  await expect(row(panel, 'Account')).toContainText('Acme Energy · 1234 5678');
  expect((await (await looked).json()).places).toEqual([]);
  await expect(page.locator('.read-box')).toHaveCount(0);
});

test('a value changed elsewhere meanwhile is not overwritten, and Retry then does so knowingly', async ({ page, standin, expectError }) => {
  const { id } = await addDocument(page, standin);
  await set(page, standin, id, { number: { text: 'AE-1' } });
  const panel = await open(page, id);
  await panel.getByRole('button', { name: 'Number: AE-1. Change' }).click();
  const box = panel.getByRole('textbox', { name: 'Number' });
  await box.fill('AE-3');
  await set(page, standin, id, { number: { text: 'AE-2' } });
  expectError(409, `/api/documents/${id}`);
  await box.press('Enter');
  await expect(panel.locator('[data-key="number-unsaved"]')).toBeVisible();
  expect((await held(page, id, 'number')).text).toBe('AE-2');
  await panel.getByRole('button', { name: 'Retry' }).click();
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  expect((await held(page, id, 'number')).text).toBe('AE-3');
});

test.describe('after the household changes its attributes', () => {
  test.use({ ownStandin: true });

  test('rows go by the names it gave them, and one turned off shows nowhere', async ({ page, standin }) => {
    const change = async (key, data) => {
      const res = await page.request.patch(`/api/attributes/${key}`, { headers: headers(standin), data });
      expect(res.ok(), await res.text()).toBe(true);
    };
    const { id } = await bill(page);
    await change('sender', { name: 'From whom' });
    await change('type', { on: false });
    await change('tag', { on: false });
    await change('note', { on: false });
    await change('account', { on: false });
    const panel = await open(page, id);
    await expect(row(panel, 'From whom')).toContainText('Acme Energy');
    for (const gone of ['Sender', 'Type', 'Account']) await expect(row(panel, gone)).toHaveCount(0);
    for (const gone of ['tags', 'note']) await expect(panel.locator(`[data-key="${gone}"]`)).toHaveCount(0);
    await add(panel).click();
    await expect(page.getByRole('menuitem', { name: /^Number/ })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: /^Account/ })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(page.locator('.read-box')).toHaveCount(0);

    // Paper gets the rows and not the button; a window that lays a narrow page out for it puts them under the pages.
    await page.emulateMedia({ media: 'print' });
    await page.evaluate(() => dispatchEvent(new Event('beforeprint')));
    const printed = page.locator('.docframe > .doc-side');
    await expect(printed).toContainText('From whom');
    await expect(printed).not.toContainText('null');
    await expect(printed.getByRole('button', { name: 'Add attribute' })).toBeHidden();
  });
});

test('the keyboard stays on a row whose value is saved another way than typed', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const panel = await open(page, id);
  await choose(panel, /^Amount/);
  const box = panel.getByRole('textbox', { name: 'Amount' });
  await box.fill('140');
  await box.press('Enter');
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  await expect(panel.getByRole('button', { name: /^Amount: .*140\.00\. Change$/ })).toBeFocused();
  await panel.getByRole('button', { name: /^Sender:/ }).click();
  const sender = panel.getByRole('combobox', { name: 'Sender' });
  await sender.fill('umbrella bank');
  await sender.press('Enter');
  await expect(panel.getByRole('button', { name: 'Sender: Umbrella Bank. Change' })).toBeVisible();
  await expect(panel.getByRole('button', { name: /^Sender:/ })).toBeFocused();
});

test('the accounts suggested are asked for by the document\'s sender', async ({ page }) => {
  const { id } = await bill(page);
  const panel = await open(page, id);
  const answered = page.waitForResponse((r) => r.url().includes('/api/values/account'));
  await panel.getByRole('button', { name: /^Account:/ }).click();
  const res = await answered;
  expect(new URL(res.url()).searchParams.get('of')).toBe('Acme Energy');
  const { values } = await res.json();
  expect(values.length).toBeGreaterThan(0);
  await expect(panel.locator('#values-account [role=option]')).toHaveCount(values.length);
  expect(values.every((v) => v.of === 'Acme Energy')).toBe(true);
});
