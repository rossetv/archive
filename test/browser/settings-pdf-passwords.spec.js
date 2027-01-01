const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const you = (page) => page.getByRole('dialog', { name: 'You' });
const open = async (page) => {
  await page.goto('/#/settings/account');
  await expect(you(page).getByText('How you get in')).toBeVisible();
};
const heading = (page) => you(page).getByRole('heading', { name: 'Passwords for locked PDFs' });
const remove = (page, name) => you(page).getByRole('button', { name: `Remove the password for ${name}` });
const question = (page) => page.getByRole('group', { name: 'Remove this password?' });

const entry = (id, more) => ({ id, from: '', file: '', opened: 1, last_opened: '2026-03-10T09:00:00Z', ...more });
const TWO = [
  entry(3, { from: 'Juniper Works and 1 more', opened: 24 }),
  entry(8, { file: 'statement.pdf', last_opened: '2026-03-09T09:00:00Z' }),
];

// Answers the list, and every removal with `status`; gives the removals asked for.
async function kept(page, passwords, status = 204) {
  const sent = [];
  await page.route('**/api/me/pdf-passwords', (route) => route.fulfill({ json: { passwords } }));
  await page.route('**/api/me/pdf-passwords/*', (route) => {
    sent.push(`${route.request().method()} ${route.request().url().split('/').pop()}`);
    return route.fulfill(status === 204 ? { status } : { status, json: { error: 'The server is busy.' } });
  });
  return sent;
}

test('each password is named after its sender, else a file, and says what it opened and when', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2026-03-10T12:00:00Z'));
  await kept(page, [...TWO, entry(9, { opened: 3, last_opened: '2025-11-09T12:00:00Z' })]);
  await open(page);
  await expect(heading(page)).toBeVisible();
  const rows = you(page).locator('.opens .item');
  await expect(rows).toHaveText([
    /Juniper Works and 1 more.*Opened 24 papers, last today/,
    /statement\.pdf.*Opened 1 paper, last yesterday/,
    /A locked PDF.*Opened 3 papers, last 9 November 2025/,
  ]);
  await noSidewaysScroll(page);
});

test('a long name is shown whole, not cut', async ({ page }) => {
  const long = 'Brightwater Building Society of the Northern Shires Mutual Benefit and Provident Association and 12 more';
  await kept(page, [entry(3, { from: long })]);
  await open(page);
  const name = you(page).locator('.opens .item b');
  await expect(name).toHaveText(long);
  expect(await name.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await remove(page, long).scrollIntoViewIfNeeded();
  await expect(remove(page, long)).toBeInViewport({ ratio: 1 });
  await noSidewaysScroll(page);
});

test('a password is removed only after the question, and it is the one asked about', async ({ page }) => {
  const sent = await kept(page, TWO);
  await open(page);
  await remove(page, 'statement.pdf').click();
  await expect(question(page)).toContainText('It opened locked PDFs.');
  await question(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(question(page)).toHaveCount(0);
  expect(sent).toEqual([]);

  await remove(page, 'statement.pdf').click();
  await question(page).getByRole('button', { name: 'Remove' }).click();
  await expect(remove(page, 'statement.pdf')).toHaveCount(0);
  await expect(remove(page, 'Juniper Works and 1 more')).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: 'Password removed' })).toBeVisible();
  await expect(heading(page)).toBeFocused();

  await remove(page, 'Juniper Works and 1 more').click();
  await expect(question(page)).toContainText('It opened papers from Juniper Works and 1 more.');
  await question(page).getByRole('button', { name: 'Remove' }).click();
  await expect(heading(page)).toHaveCount(0);
  await expect(you(page).getByRole('heading', { name: 'You', exact: true })).toBeFocused();
  expect(sent).toEqual(['DELETE 8', 'DELETE 3']);
});

test('a removal that fails says why in the question and keeps the row', async ({ page, expectError }) => {
  expectError(503, '/api/me/pdf-passwords/3');
  await kept(page, TWO, 503);
  await open(page);
  await remove(page, 'Juniper Works and 1 more').click();
  await question(page).getByRole('button', { name: 'Remove' }).click();
  await expect(question(page)).toContainText('The server is busy');
  await question(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(remove(page, 'Juniper Works and 1 more')).toBeVisible();
});

test('nothing stands there while no password is remembered', async ({ page }) => {
  await kept(page, []);
  await open(page);
  await expect(you(page).locator('.opens')).toBeEmpty();
  await expect(heading(page)).toHaveCount(0);
});

test('a list that cannot be read leaves the rest of the panel', async ({ page, expectError }) => {
  expectError(404, '/api/me/pdf-passwords');
  await page.route('**/api/me/pdf-passwords', (route) => route.fulfill({ status: 404, json: { error: 'Not found.' } }));
  await open(page);
  await expect(you(page).getByRole('button', { name: 'Add a passkey' })).toBeVisible();
  await expect(heading(page)).toHaveCount(0);
});
