const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, SOON } = require('./support/helpers');

// Flags no other file asks for give this one a stand-in of its own, which it may change.
test.use({ standinFlags: ['-docs', '2'] });
test.describe.configure({ mode: 'parallel' });

const bar = (page) => page.getByRole('region', { name: 'Unsaved changes' });
const openProxies = (page) => page.getByRole('button', { name: 'Set up trusted proxies' }).click();

test('gateway values that would lock the saver out are refused and kept on screen', async ({ page }) => {
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /gateway in front/ }).click();
  await page.getByLabel('Team domain').fill('yourteam');
  await page.getByLabel('Web app AUD tag').fill('web-tag');
  await page.getByRole('button', { name: 'Check the gateway' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'did not come through the gateway' })).toBeVisible();
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(bar(page)).toContainText('did not come through the gateway');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.getByLabel('Team domain')).toHaveValue('yourteam');
  expect((await (await page.request.get('/api/settings/signin')).json()).mode).toBe('own');
  await noSidewaysScroll(page);
});

test.describe('a proxy in front', () => {
  test.use({ ownStandin: true });

  test('is filled in from the request, and takes one line once it works', async ({ page, context }) => {
    await context.setExtraHTTPHeaders({ 'X-Forwarded-For': '203.0.113.9' });
    await page.goto('/#/settings/signin');
    await page.getByRole('button', { name: 'Fill in from this request' }).click();
    await expect(page.getByLabel('Proxy addresses')).toHaveValue('127.0.0.1');
    await bar(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Behind a proxy at 127.0.0.1. Your address: 203.0.113.9.')).toBeVisible();
    await expect(page.getByLabel('Proxy addresses')).toHaveCount(0);
    await noSidewaysScroll(page);
    await page.getByRole('button', { name: 'Change the trusted proxies' }).click();
    await expect(page.getByLabel('Proxy addresses')).toBeFocused();
    await expect(page.getByLabel('Address header')).toHaveValue('X-Forwarded-For');
    await noSidewaysScroll(page);
  });
});

test('where two proxies named the visitor the nearer one is filled in, written as people write it', async ({ page, context }) => {
  await context.setExtraHTTPHeaders({ 'CF-Connecting-IP': '203.0.113.9', 'X-Real-IP': '203.0.113.9' });
  await page.route('**/api/settings/proxies', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), header: 'X-Real-Ip' } });
  });
  await page.goto('/#/settings/signin');
  await expect(page.getByLabel('Address header')).toHaveValue('X-Real-IP');
  await page.getByLabel('Address header').fill('');
  await page.getByRole('button', { name: 'Fill in from this request' }).click();
  await expect(page.getByLabel('Address header')).toHaveValue('X-Real-IP');
});

test('saying no to a change of mode reports no error and keeps the change', async ({ page }) => {
  // The server's answer for someone who is behind the gateway; this stand-in has none in front.
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: 'Fine.' } }));
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /gateway in front/ }).click();
  await page.getByLabel('Team domain').fill('yourteam');
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(bar(page).getByRole('button', { name: 'Save' })).toBeEnabled();
  await expect(page.locator('.toasts .msg')).toHaveCount(0, SOON);
  await expect(page.getByLabel('Team domain')).toHaveValue('yourteam');
});

test('a sign-in change that is refused or cancelled leaves the proxies unsaved', async ({ page }) => {
  const saved = [];
  page.on('request', (r) => { if (r.method() === 'PUT' && r.url().includes('/api/settings/')) saved.push(r.url()); });
  await page.goto('/#/settings/signin');
  await openProxies(page);
  await page.getByLabel('Proxy addresses').fill('192.0.2.7');
  await page.getByLabel('Address header').fill('X-Real-IP');
  await page.getByRole('radio', { name: /gateway in front/ }).click();
  await page.getByLabel('Team domain').fill('yourteam');
  await page.getByLabel('Web app AUD tag').fill('web-tag');
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('did not come through the gateway').first()).toBeVisible();
  expect(saved).toEqual([]);
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: 'Fine.' } }));
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(bar(page).getByRole('button', { name: 'Save' })).toBeEnabled();
  expect(saved).toEqual([]);
});

test('a change refused after its page was left says which part was saved', async ({ page, expectError }) => {
  expectError(409, '/api/settings/signin');
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: 'Fine.' } }));
  // Answered here, so that the other tests find the proxies as they were.
  await page.route('**/api/settings/proxies', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: { version: 2 } }) : route.fallback()));
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/settings/signin', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    await held;
    return route.fulfill({ status: 409, json: { error: 'changed', stale: true } });
  });
  await page.goto('/#/settings/signin');
  await openProxies(page);
  await page.getByLabel('Proxy addresses').fill('192.0.2.7');
  await page.getByLabel('Address header').fill('X-Real-IP');
  // A change that asks no question: the same place, written differently.
  const address = page.getByLabel('Public address');
  await address.fill(`${await address.inputValue()}/`);
  const sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().endsWith('/api/settings/signin'));
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await sent;
  await page.evaluate(() => { location.hash = '#/settings/email'; });
  await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Email inbox' })).toBeVisible();
  release();
  await expect(page.locator('.toasts .msg')).toHaveText('Partly saved: Sign-in. The trusted proxies were saved, the sign-in settings were not: someone else changed them while you were here, so yours were dropped.');
});

test('behind a gateway a settings manager can set up their own sign-in, and nobody else is offered it', async ({ page, expectError }) => {
  expectError(403, '/api/password');
  let manages = true;
  await page.route('**/api/me', async (route) => {
    const me = await (await route.fetch()).json();
    await route.fulfill({ json: { ...me, mode: 'sso', perms: manages ? me.perms : ['view'] } });
  });
  let sent;
  let stale = true;
  await page.route('**/api/password', (route) => {
    if (stale) return route.fulfill({ status: 403, json: { error: 'sign in again' } });
    sent = route.request().postDataJSON();
    return route.fulfill({ status: 204 });
  });
  await page.goto('/#/settings/account');
  await expect(page.getByText('for when Archive’s own sign-in is on')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add a passkey' })).toBeVisible();
  // The gateway's session is not Archive's to end.
  await expect(page.locator('div.after').getByRole('button', { name: 'Sign out' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Change password' }).click();
  await page.getByRole('dialog').getByLabel('New password').fill('a long enough password');
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('dialog').getByRole('link', { name: 'Sign out of the gateway' })).toHaveAttribute('href', '/cdn-cgi/access/logout');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  stale = false;
  await page.getByRole('button', { name: 'Change password' }).click();
  await page.getByRole('dialog').getByLabel('New password').fill('a long enough password');
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Password saved' })).toBeVisible();
  expect(sent).toEqual({ password: 'a long enough password' });
  await noSidewaysScroll(page);
  manages = false;
  await page.reload();
  await expect(page.getByText('Where you’re signed in')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Set password' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Add a passkey' })).toHaveCount(0);
});

test('a passkey check that fails behind a gateway offers its sign-out', async ({ page, expectError }) => {
  expectError(403, '/api/passkeys/1');
  expectError(400, '/api/stepup/begin');
  await page.route('**/api/me', async (route) => route.fulfill({ json: { ...(await (await route.fetch()).json()), mode: 'sso' } }));
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ id: 1, name: 'Laptop', added_at: '2026-01-05T12:00:00Z' }] } }));
  await page.route('**/api/passkeys/1', (route) => route.fulfill({ status: 403, json: { error: 'sign in again' } }));
  await page.route('**/api/stepup/begin', (route) => route.fulfill({ status: 400, json: { error: 'no passkey for this address' } }));
  await page.goto('/#/settings/account');
  await page.getByRole('button', { name: 'Remove', exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await expect(page.getByRole('dialog').getByRole('link', { name: 'Sign out of the gateway' })).toHaveAttribute('href', '/cdn-cgi/access/logout');
});

test('while the change of mode is still a question, leaving still asks and closing still warns', async ({ page }) => {
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: 'Fine.' } }));
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /gateway in front/ }).click();
  await page.getByLabel('Team domain').fill('yourteam');
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('dialog', { name: 'Change the sign-in mode?' })).toBeVisible();
  expect(await page.evaluate(() => !dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true);
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await page.getByRole('dialog', { name: 'Leave without saving?' }).getByRole('button', { name: 'Keep editing' }).click();
  await expect(page.getByLabel('Team domain')).toHaveValue('yourteam');
});

test('a move to another address is asked about first, as the old passkeys stop working', async ({ page }) => {
  let saved = 0;
  await page.route('**/api/settings/signin', (route) => {
    if (route.request().method() !== 'PUT') return route.continue();
    saved += 1;
    return route.fulfill({ status: 204 });
  });
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: 'Fine.' } }));
  await page.goto('/#/settings/signin');
  await page.getByRole('textbox', { name: 'Public address' }).fill('https://new.example.com');
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('dialog')).toContainText('Passkeys made for the old address stop working');
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(bar(page).getByRole('button', { name: 'Save' })).toBeEnabled();
  expect(saved).toBe(0);
});

test.describe('a proxy address that is not the proxy', () => {
  test.use({ ownStandin: true });

  test('saves with a warning that stays while it is wrong', async ({ page, context }) => {
    await context.setExtraHTTPHeaders({ 'X-Forwarded-For': '203.0.113.9' });
    await page.goto('/#/settings/signin');
    await page.getByLabel('Proxy addresses').fill('192.0.2.11');
    await page.getByLabel('Address header').fill('X-Forwarded-For');
    await bar(page).getByRole('button', { name: 'Save' }).click();
    const warning = page.getByText('put 127.0.0.1 under Proxy addresses');
    await expect(warning).toBeVisible();
    await page.reload();
    await expect(warning).toBeVisible();
    await noSidewaysScroll(page);
  });
});

test.describe('a change someone else made since the page was opened', () => {
  test.use({ ownStandin: true });

  const cases = {
    'sign-in setting': {
      path: '/api/settings/signin',
      theirs: (saved) => ({ ...saved, session_days: 1 }),
      mine: async (page) => page.getByLabel('Sessions last').selectOption('7'),
      kept: async (page) => expect(page.getByLabel('Sessions last')).toHaveValue('7'),
    },
    'trusted proxy': {
      path: '/api/settings/proxies',
      theirs: (saved) => ({ ...saved, cidrs: ['192.0.2.11'], header: 'X-Real-IP' }),
      mine: async (page) => {
        await openProxies(page);
        await page.getByLabel('Proxy addresses').fill('192.0.2.12');
        await page.getByLabel('Address header').fill('X-Forwarded-For');
      },
      kept: async (page) => expect(page.getByLabel('Proxy addresses')).toHaveValue('192.0.2.12'),
    },
  };
  for (const [name, { path, theirs, mine, kept }] of Object.entries(cases)) {
    test(`to a ${name} is not undone`, async ({ page, standin, expectError }) => {
      await page.goto('/#/settings/signin');
      await mine(page);
      const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
      const saved = await (await page.request.get(path)).json();
      expect((await page.request.put(path, { headers, data: theirs(saved) })).status()).toBe(200);
      expectError(409, path);
      await bar(page).getByRole('button', { name: 'Save' }).click();
      await expect(bar(page)).toContainText('Someone else changed this');
      await kept(page);
    });
  }
});

test.describe('saving after a warning', () => {
  test.use({ ownStandin: true });

  test('goes through once the warning is accepted', async ({ page }) => {
    await page.goto('/#/settings/signin');
    await page.getByRole('textbox', { name: 'Public address' }).fill('https://new.example.com');
    await bar(page).getByRole('button', { name: 'Save' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Move' }).click();
    await expect(page.getByRole('status').filter({ hasText: 'Saved.' })).toBeVisible();
  });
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

test('proxies that got no answer leave both parts typed, and say sign-in was not sent', async ({ page, expectError }) => {
  await testClock(page);
  expectError(0, '/api/settings/proxies');
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true } }));
  await unanswered(page, '**/api/settings/proxies');
  await page.goto('/#/settings/signin');
  await openProxies(page);
  await page.getByRole('textbox', { name: 'Proxy addresses' }).fill('192.0.2.1');
  await page.getByRole('textbox', { name: 'Public address' }).fill('https://archive.example.com');
  const sent = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const move = page.getByRole('dialog').getByRole('button', { name: 'Move' });
  await move.click();
  await sent;
  await page.clock.runFor(61_000);
  await expect(page.locator('.savebar')).toContainText(/the sign-in settings were not sent/i);
  await expect(page.getByRole('textbox', { name: 'Public address' })).toHaveValue('https://archive.example.com');
});

test('a change of sign-in mode is done although who is signed in is never answered', async ({ page }) => {
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true } }));
  await page.route('**/api/settings/signin', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.fallback()));
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /A gateway/ }).click();
  await page.getByRole('textbox', { name: 'Team domain' }).fill('example');
  await page.route('**/api/me', () => {});
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Change it' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Recorded in the security log' })).toBeVisible();
});
