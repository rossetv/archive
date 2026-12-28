const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const panel = (page) => page.getByRole('dialog', { name: 'Log', exact: true });
const chip = (page, name) => panel(page).getByRole('button', { name, exact: true });
const rows = (page) => panel(page).locator('.log-list li');
const open = async (page) => {
  await page.goto('/#/settings/log');
  await expect(panel(page).getByRole('group', { name: 'Show' })).toBeVisible();
};
const entry = { at: '2026-01-05T10:00:00Z', who: 'Alex Rowe', who_id: 1, what: 'Changed a user or group', kind: 'users', where: '192.0.2.7', subject: 'Readers' };

test('a filter asks for its kind, and Show more carries on from the last page', async ({ page }) => {
  const asked = [];
  await page.route('**/api/security-log?*', (route) => {
    const q = new URL(route.request().url()).searchParams;
    // The tile behind the panel asks for the last entry alone.
    if (q.get('limit') === '1') return route.fulfill({ json: { entries: [entry], next_cursor: '' } });
    asked.push(`${q.get('kind') || ''}/${q.get('limit')}/${q.get('cursor') || ''}`);
    const first = !q.get('cursor');
    return route.fulfill({ json: { entries: [{ ...entry, what: first ? 'First page' : 'Second page' }], next_cursor: first ? '9' : '' } });
  });
  await open(page);
  await chip(page, 'People').click();
  await expect(chip(page, 'People')).toHaveAttribute('aria-pressed', 'true');
  await panel(page).getByRole('button', { name: 'Show more' }).click();
  await expect(rows(page)).toHaveText([/First page/, /Second page/]);
  await expect(panel(page).getByRole('button', { name: 'Show more' })).toHaveCount(0);
  expect(asked).toEqual(['/50/', 'users/50/', 'users/50/9']);
});

test('a line says who, from where, about what and how often, also on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const refused = { at: '2026-01-05T09:00:00Z', last_at: '2026-01-05T09:30:00Z', who: 'sam@example.com', what: 'Refused a sign-in, 3 times', kind: 'signin', where: '192.0.2.9' };
  await page.route('**/api/security-log?*', (route) => route.fulfill({ json: { entries: [entry, refused], next_cursor: '' } }));
  await open(page);
  await expect(rows(page).first()).toContainText('Readers');
  await expect(rows(page).first().getByText('Alex Rowe · 192.0.2.7')).toBeVisible();
  await expect(rows(page).first().locator('.art-face')).toHaveText('AR');
  await expect(rows(page).last()).toContainText(/last at \d\d:\d\d/);
  await expect(rows(page).last().getByText('sam@example.com · 192.0.2.9')).toBeVisible();
  await expect(rows(page).last().locator('.art-face')).toHaveText('?');
  await noSidewaysScroll(page);
});

test('a slow filter puts the rows it leaves out of reach', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await open(page);
  await page.route('**/api/security-log?*kind=*', async (route) => { await held; await route.fallback(); });
  await chip(page, 'Sign-ins').click();
  await expect(panel(page).locator('.log-list')).toHaveAttribute('inert');
  release();
  await expect(panel(page).locator('.log-list')).not.toHaveAttribute('inert');
});

test('a filter that fails leaves the chip that the rows belong to', async ({ page, expectError }) => {
  expectError(500, '/api/security-log');
  await open(page);
  await expect(rows(page).first()).toBeVisible();
  await page.route('**/api/security-log?*kind=*', (route) => route.fulfill({ status: 500, json: { error: 'no luck' } }));
  await chip(page, 'Sign-ins').click();
  await expect(page.locator('.toast.bad')).toBeVisible();
  await expect(chip(page, 'All')).toHaveAttribute('aria-pressed', 'true');
  await expect(chip(page, 'Sign-ins')).toHaveAttribute('aria-pressed', 'false');
  await expect(rows(page).first()).toBeVisible();
});

test('a log that cannot be read offers to try again', async ({ page, expectError }) => {
  // The panel's read and the tile's both fail.
  expectError(500, '/api/security-log');
  expectError(500, '/api/security-log');
  await page.route('**/api/security-log?*', (route) => route.fulfill({ status: 500, json: { error: 'no luck' } }));
  await page.goto('/#/settings/log');
  const retry = panel(page).getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  await page.unroute('**/api/security-log?*');
  await retry.click();
  await expect(rows(page).first()).toBeVisible();
});

test.describe('somewhere east of Greenwich', () => {
  test.use({ timezoneId: 'Asia/Karachi' });

  test('the last thing in the log is timed by the reader’s clock', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-12-22T12:00:00Z'));
    await page.route('**/api/security-log?limit=1', (route) => route.fulfill({ json: { entries: [{ ...entry, at: '2026-12-22T04:12:00Z' }], next_cursor: '' } }));
    await page.goto('/#/settings');
    await expect(page.locator('.t-log time')).toHaveText('09:12');
    await expect(page.locator('.t-log')).toContainText('Changed a user or group');
  });
});
