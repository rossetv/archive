const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const open = async (page) => {
  await page.goto('/#/settings/email');
  await expect(page.getByRole('heading', { level: 1, name: 'Email inbox' })).toBeVisible();
};

test('long addresses, names and subjects fit the window', async ({ page }) => {
  const long = 'averyveryverylongunbrokenmailboxnameindeed'.repeat(3);
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.senders = [{ address: `${long}@example.com`, user: { id: 1, name: long } }];
    body.recent_skipped = [{ at: '2026-03-01T12:00:00Z', from: `${long}@example.com`, subject: long, outcome: 'held' }];
    await route.fulfill({ response: res, json: body });
  });
  await open(page);
  await expect(page.getByRole('textbox', { name: 'Sender address' })).toHaveValue(`${long}@example.com`);
  await expect(page.getByRole('combobox', { name: 'Files as' })).toBeVisible();
  await noSidewaysScroll(page);
});

test('a button worked from the keyboard keeps the focus', async ({ page }) => {
  await open(page);
  const button = page.getByRole('button', { name: 'Test connection' });
  await button.press('Enter');
  await expect(page.locator('.mail-status [role="status"]')).toContainText('Connected to the mailbox.');
  await expect(button).toBeFocused();
});

// Nothing here is saved, so the other tests' stand-in keeps its mailbox.
test('Test connection tries what is on the page before it is saved', async ({ page }) => {
  await open(page);
  const button = page.getByRole('button', { name: 'Test connection' });
  const result = page.locator('.mail-status [role="status"]');
  await button.click();
  await expect(result).toContainText('Connected to the mailbox.');
  await page.getByRole('textbox', { name: 'Folder to read' }).fill('Nowhere');
  await button.click();
  await expect(result).toContainText('folder could not be opened');
});

test('a new server asks for the password again and the port follows the security', async ({ page }) => {
  await open(page);
  const port = page.getByRole('spinbutton', { name: 'Port' });
  // The stand-in's mail server is on a port of its own, so the folded fields start open.
  await port.fill('993');
  await page.getByRole('combobox', { name: 'Security' }).selectOption('starttls');
  await expect(port).toHaveValue('143');
  await expect(page.getByRole('alert')).toHaveCount(0);
  await page.getByRole('textbox', { name: 'Server', exact: true }).fill('imap.example.org');
  await expect(page.getByRole('alert')).toContainText('enter the password again');
});

test('Check now says how the check ended', async ({ page, standin }) => {
  await open(page);
  const button = page.getByRole('button', { name: 'Check now' });
  const result = page.locator('.mail-status [role="status"]');
  await button.click();
  await expect(result).toHaveText('Nothing new.');
  await standin.control('/mailserver', { mode: 'down' });
  await button.click();
  await expect(result).toContainText('Could not reach the mail server');
  await expect(page.locator('.mail-status').first()).not.toContainText('Connected');
  await standin.control('/mailserver', { mode: 'ok' });
});

test('rarely changed fields are folded away unless one of them is not the usual', async ({ page }) => {
  let changed = {};
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), port: 143, security: 'none', read_folder: 'INBOX', trusted_authserv_id: '', recent_skipped: [], ...changed } });
  });
  await open(page);
  const folder = page.getByRole('textbox', { name: 'Folder to read' });
  await expect(folder).toBeHidden();
  await expect(page.getByText('Recently skipped')).toHaveCount(0);
  await page.getByText('Technical details').click();
  await expect(folder).toBeVisible();

  for (const odd of [{ port: 1143 }, { read_folder: 'Documents' }, { trusted_authserv_id: 'mx.example.com' }]) {
    changed = odd;
    await page.reload();
    await expect(folder, JSON.stringify(odd)).toBeVisible();
  }
});

test('a save is done although who is signed in is never answered', async ({ page }) => {
  await page.goto('/#/settings/email');
  const login = page.getByRole('textbox', { name: 'Email address or login' });
  await expect(login).toBeVisible();
  await page.route('**/api/me', () => {});
  await page.route('**/api/settings/mail', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.continue()));
  await login.fill('docs@example.com');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Recorded in the security log' })).toBeVisible();
  await expect(page.locator('.spage')).not.toHaveAttribute('inert');
});

// Saves give up after a minute by the test's clock; the browser's own time limit does not follow it.
async function testClock(page) {
  await page.clock.install();
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
}

// Never answers the saves to a path.
const unanswered = (page, path) => page.route(path, (route) => (route.request().method() === 'PUT' ? undefined : route.fallback()));

test('a mail password whose save got no answer stays to be saved, and is said to be in doubt', async ({ page, expectError }) => {
  await testClock(page);
  expectError(0, '/api/settings/mail');
  await unanswered(page, '**/api/settings/mail');
  await page.goto('/#/settings/email');
  await page.getByRole('button', { name: /^(Set|Replace)$/ }).click();
  await page.getByRole('dialog').getByLabel('Password').fill('made-up');
  await page.getByRole('button', { name: 'Use this password' }).click();
  const sent = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await sent;
  await page.clock.runFor(61_000);
  await expect(page.locator('.savebar')).toContainText('may or may not have been saved');
  await expect(page.getByText('Will be replaced when you save')).toBeVisible();
});
