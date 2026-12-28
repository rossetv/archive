const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// Flags no other file asks for give this one a stand-in of its own, which it may change.
test.use({ standinFlags: ['-docs', '3'] });

test.describe('on a phone, a manager of people only', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('reaches every settings page they may open, and gets back to the list', async ({ page }) => {
    await page.route('**/api/me', async (route) => {
      const reply = await route.fetch();
      const me = await reply.json();
      await route.fulfill({ response: reply, json: { ...me, perms: me.perms.filter((p) => p !== 'manage_settings') } });
    });
    await page.goto('/#/settings/account');
    await page.getByRole('link', { name: 'Settings', exact: true }).last().click();
    await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
    await page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'Users and groups' }).click();
    await expect(page.getByRole('heading', { level: 1, name: 'Users and groups' })).toBeVisible();
    await noSidewaysScroll(page);
  });
});

test('leaving a page with unsaved changes asks first', async ({ page }) => {
  const asksOnClose = () => page.evaluate(() => {
    const e = new Event('beforeunload', { cancelable: true });
    dispatchEvent(e);
    return e.defaultPrevented;
  });
  await page.goto('/#/settings/rules');
  await expect(page.getByRole('button', { name: /^Edit instruction 1: / })).toBeVisible();
  expect(await asksOnClose()).toBe(false);
  await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
  // Only the open rule is a field, whatever its number.
  const rule = page.getByRole('textbox', { name: /^Instruction \d+$/ });
  await rule.fill('Not saved yet');
  expect(await asksOnClose()).toBe(true);

  const ask = page.getByRole('dialog', { name: 'Leave without saving?' });
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await ask.getByRole('button', { name: 'Keep editing' }).click();
  await expect(page).toHaveURL(/settings\/rules/);
  await expect(rule).toHaveValue('Not saved yet');

  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await ask.getByRole('button', { name: 'Leave' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
  expect(await asksOnClose()).toBe(false);
});

test('the overview leads to what is left to do', async ({ page }) => {
  await page.goto('/#/settings/overview');
  await page.getByRole('link', { name: 'Connect Claude' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Claude connector' })).toBeVisible();
});

test('the Claude page names the domain that uploads go to', async ({ page }) => {
  await page.route('**/api/connector', (route) => route.fulfill({ json: { url: 'https://archive.example.com/mcp', clients: [], activity: [] } }));
  await page.goto('/#/settings/claude');
  await expect(page.locator('.copyline code')).toHaveText(['https://archive.example.com/mcp', 'Archive', 'archive.example.com']);
  await expect(page.getByRole('button', { name: 'Copy upload domain' })).toBeVisible();
});

test('the security log on a phone still says what changed, who did it and from where', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const entry = { at: '2026-01-05T10:00:00Z', who: 'alexandra.verylongname@example.com', what: 'Changed a user or group', kind: 'users', where: '192.0.2.7', subject: 'Readers' };
  await page.route('**/api/security-log?*', (route) => route.fulfill({ json: { entries: [entry], next_cursor: '' } }));
  await page.goto('/#/settings/log');
  const cell = page.getByRole('cell', { name: /Changed a user or group/ });
  await expect(cell.getByText('Readers')).toBeVisible();
  await expect(cell.getByText('alexandra.verylongname@example.com · 192.0.2.7')).toBeVisible();
  await noSidewaysScroll(page);
});

test.describe('somewhere east of Greenwich', () => {
  test.use({ timezoneId: 'Asia/Karachi' });

  test('the last thing in the security log is timed by the reader’s clock', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-12-22T12:00:00Z'));
    let at;
    await page.route('**/api/health', (route) => route.fulfill({ json: { parts: [{ key: 'log', title: 'Security log', state: 'info', summary: 'Last: Signed in by Alex', link: '#/settings/log', at }] } }));
    at = '2026-12-13T13:20:00Z';
    await page.goto('/#/settings/overview');
    await expect(page.getByText('Last: Signed in by Alex, 13 Dec, 18:20')).toBeVisible();
    at = '2026-12-22T04:12:00Z';
    await page.reload();
    await expect(page.getByText('Last: Signed in by Alex, today 09:12')).toBeVisible();
  });
});
