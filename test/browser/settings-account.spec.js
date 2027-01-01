const { test, expect } = require('./support/fixtures');
const { account, quiet, slowPasskey, touch } = require('./support/session');
const { noSidewaysScroll, SOON } = require('./support/helpers');
const { startStandin } = require('./support/standin');

test.describe.configure({ mode: 'parallel' });

const you = (page) => page.getByRole('dialog', { name: 'You' });
const open = async (page) => {
  await page.goto('/#/settings/account');
  await expect(you(page).getByText('How you get in')).toBeVisible();
};
const toast = (page, text) => page.getByRole('status').filter({ hasText: text });
const asked = (page, name) => page.getByRole('group', { name });
const password = (page) => page.getByRole('button', { name: /^(Set|Change) password$/ });
const codeButton = (page) => page.getByRole('button', { name: /^(Set up|Replace) authenticator code$/ });

const passkey = (more) => ({ id: 1, name: 'Old laptop', added_at: '2026-01-05T12:00:00Z', ...more });
const holding = (page, json) => page.route('**/api/passkeys', (route) => route.fulfill({ json }));
const code = (page) => page.route('**/api/totp/begin', (route) => route.fulfill({ json: { secret: 'ABCDABCD', uri: 'otpauth://totp/Archive' } }));

// Answers a request only when let() is called; asked says how often it was made.
async function held(page, url, answer) {
  const gate = { asked: 0 };
  const wait = new Promise((resolve) => { gate.let = resolve; });
  await page.route(url, async (route) => { gate.asked += 1; await wait; await route.fulfill(answer); });
  return gate;
}

test.describe('a limited person', () => {
  test.use({ user: 'sam', ownStandin: true });

  test('opens the panel without a refused request and changes the password there, which is not kept', async ({ page }) => {
    await open(page);
    await expect(you(page).getByRole('button', { name: 'Add a passkey' })).toBeVisible();
    await password(page).click();
    await page.getByLabel('New password').fill('a long enough password');
    await you(page).getByRole('button', { name: 'Save it' }).click();
    await expect(toast(page, 'Saved')).toBeVisible();
    // Neither the field nor what was typed is left on the page.
    await expect(page.locator('input[type="password"]')).toHaveCount(0);
    await noSidewaysScroll(page);
  });

  test('is offered the way to the Claude panel', async ({ page }) => {
    await page.route('**/api/me/claude', (route) => route.fulfill({ json: { set_up: true, url: 'https://archive.example.com/mcp', clients: [] } }));
    await open(page);
    await you(page).getByRole('button', { name: 'How to connect it' }).click();
    await expect(page).toHaveURL(/#\/settings\/claude$/);
  });

  test('is told an admin changes the name', async ({ page }) => {
    await open(page);
    await expect(you(page).getByText('An admin can change your name.')).toBeVisible();
    await expect(you(page).getByRole('button', { name: 'Change your name in People' })).toHaveCount(0);
  });
});

test('signing out everywhere else asks first, says what stays, and leaves this browser in', async ({ page }) => {
  await page.route('**/api/sessions', async (route) => {
    const { sessions } = await (await route.fetch()).json();
    await route.fulfill({ json: { sessions: [...sessions, { ...sessions[0], id: 9999, current: false }] } });
  });
  let sent = 0;
  await page.route('**/api/sessions/revoke-others', (route) => { sent += 1; return route.fulfill({ status: 204 }); });
  await open(page);
  await you(page).getByRole('button', { name: 'Sign out everywhere else' }).click();
  const question = asked(page, 'Sign out everywhere else?');
  await expect(question).toContainText('does not disconnect Claude');
  expect(sent).toBe(0);
  await question.getByRole('button', { name: 'Sign out everywhere else' }).click();
  await expect(toast(page, 'Signed out everywhere else')).toBeVisible();
  expect(sent).toBe(1);
});

test('signing another browser out says so and moves to the next one, then to the heading', async ({ page }) => {
  let others = [9001, 9002];
  await page.route('**/api/sessions', async (route) => {
    const { sessions } = await (await route.fetch()).json();
    const mine = sessions.find((s) => s.current);
    await route.fulfill({ json: { sessions: [mine, ...others.map((id) => ({ ...mine, id, current: false }))] } });
  });
  await page.route('**/api/sessions/9*', (route) => {
    others = others.filter((id) => !route.request().url().endsWith(`/${id}`));
    return route.fulfill({ status: 204 });
  });
  await open(page);
  const out = page.getByRole('button', { name: /^Sign out .*signed in / });
  await out.first().press('Enter');
  await expect(toast(page, 'Signed out')).toBeVisible();
  await expect(out).toHaveCount(1);
  await expect(out).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(you(page).getByText('Where you’re signed in')).toBeFocused();
});

test('removing the only way in asks first and says what it costs, and keeping it removes nothing', async ({ page }) => {
  let sent = 0;
  await holding(page, { passkeys: [passkey({ only_way: true })] });
  await page.route('**/api/passkeys/1', (route) => { sent += 1; return route.fulfill({ status: 204 }); });
  await open(page);
  await you(page).getByRole('button', { name: 'Remove Old laptop' }).click();
  const question = asked(page, 'Remove “Old laptop”?');
  await expect(question).toContainText('your only way to sign in');
  await expect(question.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await question.getByRole('button', { name: 'Cancel' }).click();
  await expect(question).toHaveCount(0);
  await quiet(page);
  expect(sent).toBe(0);
});

test('an authenticator code counts only after Confirm, and its key goes when the row closes', async ({ page }) => {
  await code(page);
  let confirmed = [];
  await page.route('**/api/totp/confirm', (route) => { confirmed = [...confirmed, route.request().postDataJSON()]; return route.fulfill({ status: 204 }); });
  await holding(page, { passkeys: [] });
  await open(page);
  await codeButton(page).click();
  await expect(you(page).getByText('ABCD ABCD')).toBeVisible();
  const box = you(page).getByLabel('Code', { exact: true });
  await box.pressSequentially('123 456');
  await expect(box).toHaveValue('123456');
  await quiet(page);
  expect(confirmed).toEqual([]);
  await you(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(you(page).getByText('ABCD ABCD')).toHaveCount(0);
  await expect(you(page).getByText('Not set up')).toBeVisible();
  expect(confirmed).toEqual([]);

  await codeButton(page).click();
  await you(page).getByLabel('Code', { exact: true }).fill('654321');
  await you(page).getByRole('button', { name: 'Confirm' }).click();
  await expect(toast(page, 'Saved')).toBeVisible();
  expect(confirmed).toEqual([{ code: '654321' }]);
  await expect(you(page).getByText('ABCD ABCD')).toHaveCount(0);
});

test('the code and password rows open on the box to type in', async ({ page }) => {
  await code(page);
  await open(page);
  await codeButton(page).click();
  await expect(you(page).getByLabel('Code', { exact: true })).toBeFocused();
  await you(page).getByRole('button', { name: 'Cancel' }).click();
  await password(page).click();
  await expect(you(page).getByLabel('New password')).toBeFocused();
});

test('a password half typed is asked about before the panel is closed', async ({ page }) => {
  await open(page);
  await password(page).click();
  await you(page).getByLabel('New password').fill('half typed');
  await you(page).getByRole('button', { name: 'Close', exact: true }).click();
  await expect(asked(page, 'Leave without saving?')).toBeVisible();
  await expect(you(page)).toBeVisible();
});

test('an authenticator code that needs a fresh sign-in offers to sign out', async ({ page, expectError }) => {
  expectError(403, '/api/totp/begin');
  await page.route('**/api/totp/begin', (route) => route.fulfill({ status: 403, json: { error: 'recent' } }));
  await holding(page, { passkeys: [], has_code: true });
  await open(page);
  await codeButton(page).click();
  await expect(you(page).getByRole('heading', { name: 'Sign in again' })).toBeVisible();
  await expect(you(page).getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
});

test('a change that needs a passkey check carries on after it, and turning back changes nothing', async ({ page, expectError }) => {
  expectError(403, '/api/password');
  expectError(403, '/api/password');
  const proofs = [];
  await page.route('**/api/password', (route) => {
    const proof = route.request().headers()['x-archive-stepup'];
    proofs.push(proof || 'none');
    return proof ? route.fulfill({ status: 204 }) : route.fulfill({ status: 403, json: { error: 'recent' } });
  });
  await holding(page, { passkeys: [passkey()], has_password: true, has_code: true });
  await page.route('**/api/stepup/finish', (route) => route.fulfill({ json: { token: 'granted' } }));
  await open(page);
  await slowPasskey(page);
  await password(page).click();
  await you(page).getByLabel('New password').fill('a long enough password');
  await you(page).getByRole('button', { name: 'Save it' }).click();
  await expect(you(page).getByRole('heading', { name: 'Confirm it’s you' })).toBeVisible();
  await you(page).getByRole('button', { name: 'You', exact: true }).click();
  await expect(you(page).getByLabel('New password')).toHaveValue('a long enough password');
  expect(proofs).toEqual(['none']);

  await you(page).getByRole('button', { name: 'Save it' }).click();
  await you(page).getByRole('button', { name: 'Confirm with passkey' }).click();
  await touch(page);
  await expect(toast(page, 'Saved')).toBeVisible();
  expect(proofs).toEqual(['none', 'none', 'granted']);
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
  await holding(page, { passkeys: [] });
  await open(page);
  await expect(you(page).getByText('for when Archive’s own sign-in is on')).toBeVisible();
  await expect(you(page).getByRole('button', { name: 'Add a passkey' })).toBeVisible();
  // The gateway's session is not Archive's to end.
  await expect(you(page).getByRole('button', { name: 'Sign out here' })).toHaveCount(0);
  await password(page).click();
  await you(page).getByLabel('New password').fill('a long enough password');
  await you(page).getByRole('button', { name: 'Save it' }).click();
  await expect(you(page).getByRole('link', { name: 'Sign out of the gateway' })).toHaveAttribute('href', '/cdn-cgi/access/logout');
  await you(page).getByRole('button', { name: 'You', exact: true }).click();
  stale = false;
  await you(page).getByRole('button', { name: 'Save it' }).click();
  await expect(toast(page, 'Saved')).toBeVisible();
  expect(sent).toEqual({ password: 'a long enough password' });
  await noSidewaysScroll(page);
  manages = false;
  await page.reload();
  await expect(you(page).getByText('Where you’re signed in')).toBeVisible();
  await expect(password(page)).toHaveCount(0);
  await expect(codeButton(page)).toHaveCount(0);
  await expect(you(page).getByRole('button', { name: 'Add a passkey' })).toBeHidden();
  await expect(you(page).getByText('How you get in')).toBeHidden();
});

test('a passkey check that fails behind a gateway offers its sign-out', async ({ page, expectError }) => {
  expectError(403, '/api/passkeys/1');
  expectError(400, '/api/stepup/begin');
  await page.route('**/api/me', async (route) => route.fulfill({ json: { ...(await (await route.fetch()).json()), mode: 'sso' } }));
  await holding(page, { passkeys: [passkey()] });
  await page.route('**/api/passkeys/1', (route) => route.fulfill({ status: 403, json: { error: 'sign in again' } }));
  await page.route('**/api/stepup/begin', (route) => route.fulfill({ status: 400, json: { error: 'no passkey for this address' } }));
  await open(page);
  await you(page).getByRole('button', { name: 'Remove Old laptop' }).click();
  await asked(page, 'Remove “Old laptop”?').getByRole('button', { name: 'Remove' }).click();
  await you(page).getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(you(page).getByRole('link', { name: 'Sign out of the gateway' })).toHaveAttribute('href', '/cdn-cgi/access/logout');
});

test('the groups a person is in are named with who they are, and no line stands for none', async ({ page }) => {
  let groups = ['Household', 'School run and after-school clubs'];
  await page.route('**/api/me', async (route) => {
    const me = await (await route.fetch()).json();
    await route.fulfill({ json: { ...me, user: { ...me.user, groups } } });
  });
  await open(page);
  await expect(you(page).getByText('Groups: Household, School run and after-school clubs.')).toBeVisible();
  groups = [];
  await page.reload();
  await expect(you(page).getByText('How you get in')).toBeVisible();
  await expect(you(page).getByText(/^Groups/)).toHaveCount(0);
});

test('a passkey made after the panel was closed is still told of, and the tile is read again', async ({ page }) => {
  await page.addInitScript(() => {
    const bytes = new Uint8Array(4).buffer;
    const create = () => new Promise((resolve) => {
      window.make = () => resolve({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, attestationObject: bytes } });
    });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { create } });
  });
  await holding(page, { passkeys: [] });
  await page.route('**/api/passkeys/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { rp: { name: 'Archive' }, challenge: 'AAAA', user: { id: 'AAAA' } } } } }));
  await page.route('**/api/passkeys/finish', (route) => route.fulfill({ status: 204 }));
  await open(page);
  await you(page).getByRole('button', { name: 'Add a passkey' }).click();
  await page.waitForFunction(() => window.make);
  await you(page).getByRole('button', { name: 'Close', exact: true }).click();
  await expect(you(page)).toHaveCount(0);
  await quiet(page);
  const read = page.waitForRequest('**/api/sessions');
  await page.evaluate(() => window.make());
  await read;
  await expect(toast(page, 'Passkey added')).toBeVisible();
});

test('a person sees their Claude connection and ends it only after being asked', async ({ page }) => {
  let sent = [];
  await page.route('**/api/me/claude', (route) => route.fulfill({ json: { set_up: true, url: 'https://archive.example.com/mcp', clients: [{ id: 7, user: { id: 1, name: 'Alex' }, since: '2026-01-05T12:00:00Z' }] } }));
  await page.route('**/api/me/claude/*', (route) => { sent = [...sent, route.request().method() + ' ' + route.request().url().split('/').pop()]; return route.fulfill({ status: 204 }); });
  await open(page);
  await expect(you(page).getByText('Connected since 5 Jan 2026')).toBeVisible();
  await you(page).getByRole('button', { name: 'Disconnect' }).click();
  const question = asked(page, 'Disconnect Claude?');
  await expect(question).toContainText('at once');
  expect(sent).toEqual([]);
  await question.getByRole('button', { name: 'Disconnect' }).click();
  await expect(you(page).getByText('Connected since')).toHaveCount(0);
  expect(sent).toEqual(['DELETE 7']);
  await noSidewaysScroll(page);
});

test('the Claude part is left out where Claude cannot be connected', async ({ page }) => {
  await page.route('**/api/me/claude', (route) => route.fulfill({ json: { clients: [] } }));
  await open(page);
  await expect(you(page).getByText('Your Claude')).toHaveCount(0);
});

test('the theme control shows a choice made in the account menu', async ({ page }) => {
  await page.goto('/#/settings');
  const themes = page.getByRole('group', { name: 'Theme' });
  await expect(themes.getByRole('button', { name: 'Dark' })).toHaveAttribute('aria-pressed', 'true');
  await account(page).click();
  await page.getByRole('menuitemradio', { name: 'System' }).or(page.getByRole('menuitem', { name: 'System' })).click();
  await expect(themes.getByRole('button', { name: 'Like my device' })).toHaveAttribute('aria-pressed', 'true');
});

test('a passkey made for another address says so and needs no check before adding one', async ({ page }) => {
  await holding(page, { passkeys: [passkey({ other_address: true })] });
  const sent = [];
  await page.route(/\/api\/(stepup|passkeys)\/begin$/, (route) => {
    sent.push(new URL(route.request().url()).pathname.replace(/^.*\/api/, '/api'));
    return route.fulfill({ json: { ceremony: 'c', options: {} } });
  });
  await open(page);
  await expect(you(page).getByText('Made for another address')).toBeVisible();
  await you(page).getByRole('button', { name: 'Add a passkey' }).click();
  await expect.poll(() => sent).toEqual(['/api/passkeys/begin']);
});

// Its own stand-in behind a made-up gateway: the flags cannot be chosen for one test only.
test('behind a gateway someone who can delete for ever adds a passkey, and adding it again is no error', async ({ browser, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium offers a virtual authenticator');
  const standin = await startStandin(['-docs', '2', '-mode', 'access']);
  const context = await browser.newContext({ baseURL: standin.url, ignoreHTTPSErrors: true, extraHTTPHeaders: { 'Cf-Access-Jwt-Assertion': standin.info.alex.access_jwt } });
  try {
    const page = await context.newPage();
    const errors = [];
    page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
    page.on('pageerror', (e) => errors.push(e.message));
    const cdp = await context.newCDPSession(page);
    await cdp.send('WebAuthn.enable');
    await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
    // Not a manager: only the right to delete for ever.
    await page.route('**/api/me', async (route) => route.fulfill({ json: { ...(await (await route.fetch()).json()), perms: ['view', 'empty_trash'] } }));
    await page.goto('/#/settings/account');
    await expect(you(page).getByText('before documents are deleted for good')).toBeVisible();
    await you(page).getByRole('button', { name: 'Add a passkey' }).click();
    await expect(toast(page, 'Passkey added')).toBeVisible();
    await you(page).getByRole('button', { name: 'Add a passkey' }).click();
    await you(page).getByRole('button', { name: 'Confirm with passkey' }).click();
    await expect(toast(page, 'This device already has a passkey for Archive')).toBeVisible();
    await expect(toast(page, 'own sign-in')).toHaveCount(0, SOON);
    expect(errors).toEqual([]);
  } finally {
    await context.close();
    await standin.stop();
  }
});

test.describe('after a recovery link', () => {
  test.use({ user: null, ownStandin: true });

  const link = async (page, standin, kind = 'recovery') => {
    await page.goto((await standin.control('/link', { kind })).url);
  };
  const refused = (page) => {
    const asks = [];
    page.on('request', (r) => { if (/\/api\/(me\/claude|me\/pdf-passwords|sessions|settings|connector)/.test(r.url())) asks.push(new URL(r.url()).pathname); });
    return asks;
  };

  test('the panel says the link opens only settings, asks for nothing refused, and signs out', async ({ page, standin, expectError }) => {
    // Once opening the link signed out, and once after signing out again.
    expectError(401, '/api/me');
    expectError(401, '/api/me');
    const asks = refused(page);
    await link(page, standin);
    await expect(page).toHaveURL(/#\/settings\/account$/);
    await expect(you(page).getByText('How you get in')).toBeVisible();
    await expect(you(page).getByText('An admin can change your name.')).toBeVisible();
    await expect(page.locator('.recovering-note')).toContainText('only opens your own settings');
    await expect(you(page).getByText('Your Claude')).toHaveCount(0);
    // A recovery session may list its browsers, and Sign-in has a tile of its own.
    expect(asks.filter((path) => path !== '/api/sessions' && path !== '/api/settings/signin')).toEqual([]);
    await you(page).getByRole('button', { name: 'Sign out here' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  });

  test('a passkey link opens the panel without asking for browsers or connections', async ({ page, standin, expectError }) => {
    const asks = refused(page);
    // A link session is made by the browser's passkey check, so the page is only told it is one.
    await page.route('**/api/me', async (route) => route.fulfill({ json: { ...(await (await route.fetch()).json()), recovery: true, link_session: true } }));
    await page.context().addCookies([{ name: '__Host-archive', value: standin.info.alex.session, url: standin.url, secure: true, httpOnly: true, sameSite: 'Lax' }]);
    await page.goto('/#/settings/account');
    await expect(you(page).getByText('How you get in')).toBeVisible();
    await expect(you(page).getByText('Where you’re signed in')).toHaveCount(0);
    await quiet(page);
    expect(asks).toEqual([]);
  });

  const recovered = async (page, standin) => {
    await page.route('**/api/passkeys/1', (route) => route.fulfill({ status: 204 }));
    await holding(page, { passkeys: [passkey()], has_password: true, has_code: true });
    await link(page, standin);
    await expect(you(page).getByText('How you get in')).toBeVisible();
    return you(page).getByText('You can sign in again');
  };

  test('half a way in does not say the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await page.route('**/api/password', (route) => route.fulfill({ status: 204 }));
    await code(page);
    await page.route('**/api/totp/confirm', (route) => route.fulfill({ status: 204 }));
    const set = await recovered(page, standin);
    await password(page).click();
    await you(page).getByLabel('New password').fill('a made up passphrase');
    await you(page).getByRole('button', { name: 'Save it' }).click();
    await expect(you(page).locator('input[type="password"]')).toHaveCount(0);
    await expect(set).toBeHidden();

    await codeButton(page).click();
    await you(page).getByLabel('Code', { exact: true }).fill('123456');
    await you(page).getByRole('button', { name: 'Confirm' }).click();
    await expect(set).toBeVisible();
  });

  test('someone with no way in is told so, with the command', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await holding(page, { passkeys: [] });
    await link(page, standin);
    await expect(you(page).getByText('You have no way to sign in yet.')).toBeVisible();
    await expect(you(page).getByText('docker exec archive /archive recover')).toBeVisible();
  });

  // The browser's passkey prompt and the server's two answers to it, made up.
  const passkeyMaker = async (page) => {
    await page.addInitScript(() => {
      const bytes = new Uint8Array(4).buffer;
      const create = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, attestationObject: bytes } });
      Object.defineProperty(navigator, 'credentials', { configurable: true, value: { create } });
    });
    await page.route('**/api/passkeys/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { rp: { name: 'Archive' }, challenge: 'AAAA', user: { id: 'AAAA' } } } } }));
    await page.route('**/api/passkeys/finish', (route) => route.fulfill({ status: 204 }));
  };
  const add = (page) => you(page).getByRole('button', { name: 'Add a passkey' }).click();

  test('a passkey added after a recovery link says the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    const set = await recovered(page, standin);
    await add(page);
    await expect(set).toBeVisible();
  });

  test('a passkey does not say the person is set while passkey sign-in is off', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    await page.route('**/api/login/next', (route) => route.fulfill({ json: { mode: 'own', passkeys: false, password_code: true } }));
    await holding(page, { passkeys: [] });
    await link(page, standin);
    await expect(you(page).getByText('How you get in')).toBeVisible();
    await holding(page, { passkeys: [passkey()] });
    await page.getByRole('button', { name: /password/i }).waitFor();
    await expect(you(page).getByText('You can sign in again')).toBeHidden();
  });

  test('a passkey added and then removed no longer says the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    const set = await recovered(page, standin);
    await add(page);
    await expect(set).toBeVisible();
    // As first sign-in setup leaves it.
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await you(page).getByRole('button', { name: 'Remove Old laptop' }).click();
    await asked(page, 'Remove “Old laptop”?').getByRole('button', { name: 'Remove' }).click();
    await expect(set).toBeHidden();
  });

  test('a passkey removed elsewhere does not say the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    const set = await recovered(page, standin);
    // Only one that cannot be used at this address is left, whatever was made earlier.
    await holding(page, { passkeys: [passkey({ id: 2, name: 'Made elsewhere', other_address: true })] });
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await add(page);
    await expect(you(page).getByText('Made elsewhere', { exact: true })).toBeVisible();
    await expect(set).toBeHidden();
  });

  test('without knowing how people sign in, a passkey does not say the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    await page.route('**/api/login/next', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: 'not an answer' }));
    const set = await recovered(page, standin);
    await holding(page, { passkeys: [passkey({ id: 2, name: 'New phone' })] });
    await add(page);
    await expect(you(page).getByText('New phone', { exact: true })).toBeVisible();
    await expect(set).toBeHidden();
  });

  test('signing out forgets what a recovery finished', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    expectError(401, '/api/me');
    await recovered(page, standin);
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await you(page).getByRole('button', { name: 'Sign out here' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
    expect(await page.evaluate(() => sessionStorage.getItem('archive-secured'))).toBeNull();
  });

  test('a passkey link does not inherit what an earlier recovery finished', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await page.goto('/');
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await link(page, standin, 'passkey');
    await expect(page.getByText('This link works once.')).toBeVisible();
    expect(await page.evaluate(() => sessionStorage.getItem('archive-secured'))).toBeNull();
  });

  test('adding a passkey after Archive moved says where the address is changed', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    expectError(409, '/api/passkeys/begin');
    await link(page, standin);
    await expect(you(page).getByText('How you get in')).toBeVisible();
    // The saved address is now another one than the page's.
    const saved = await (await page.request.get('/api/settings/signin')).json();
    const moved = await page.request.put('/api/settings/signin', { data: { ...saved, public_url: 'https://old.example.com' }, headers: { 'X-Archive': '1', Origin: new URL(standin.url).origin } });
    expect(moved.status()).toBe(200);
    await page.reload();
    await add(page);
    await expect(asked(page, 'The passkey wasn’t added')).toContainText('https://old.example.com');
    await expect(asked(page, 'The passkey wasn’t added')).toContainText('Settings, Sign-in');
  });
});

test('someone who cannot sign in again is told, and offered nothing that would fail', async ({ page }) => {
  await holding(page, { passkeys: [passkey()], no_way_in: true });
  await open(page);
  await expect(you(page).getByText('once you sign out you can’t get back in', { exact: false })).toBeVisible();
  await expect(you(page).getByText(`docker exec archive /archive recover --base ${new URL(page.url()).origin}`)).toBeAttached();
  await expect(you(page).getByRole('button', { name: 'Copy recovery command' })).toBeVisible();
  await expect(you(page).getByRole('button', { name: 'Add a passkey' })).toBeHidden();
  await expect(you(page).getByRole('button', { name: /password|authenticator|^Remove/i })).toHaveCount(0);
});

for (const { name, find, path, answer } of [
  { name: 'Replace', find: codeButton, path: '/api/totp/begin', answer: { json: { secret: 'ABCDEFGH', uri: 'otpauth://totp/Archive?secret=ABCDEFGH' } } },
  { name: 'Add a passkey', find: (page) => page.getByRole('button', { name: 'Add a passkey' }), path: '/api/passkeys/begin', answer: { status: 409, json: { error: 'not this one' } } },
]) {
  test(`${name} shows it is working, asks once, and opens nothing after the panel is left`, async ({ page, expectError }) => {
    if (answer.status) expectError(answer.status, path);
    await holding(page, { passkeys: [], has_code: true });
    const gate = await held(page, `**${path}`, answer);
    await open(page);
    const press = find(page);
    await press.click();
    await expect(press).toHaveAttribute('aria-busy', 'true');
    await press.click({ force: true });
    await page.evaluate(() => { location.hash = '#/settings'; });
    await expect(you(page)).toHaveCount(0);
    const answered = page.waitForResponse(`**${path}`);
    gate.let();
    await (await answered).finished();
    await quiet(page);
    await expect(page.locator('.asked, .qr, [role="dialog"]')).toHaveCount(0);
    expect(gate.asked).toBe(1);
  });
}

test('a password whose save got no answer may have been saved', async ({ page, expectError }) => {
  await page.clock.install();
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
  expectError(0, '/api/password');
  await page.route('**/api/password', () => {});
  await open(page);
  await password(page).click();
  await you(page).getByLabel('New password').fill('a long enough password');
  const sent = page.waitForRequest('**/api/password');
  await you(page).getByRole('button', { name: 'Save it' }).click();
  await sent;
  await page.clock.runFor(61_000);
  await expect(you(page).getByRole('alert')).toContainText('may or may not have been saved');
});

for (const { change, lost, start } of [
  {
    change: 'a password', lost: '/api/stepup/begin', start: async (page) => {
      await password(page).click();
      await you(page).getByLabel('New password').fill('a long enough password');
      await you(page).getByRole('button', { name: 'Save it' }).click();
      await you(page).getByRole('button', { name: 'Confirm with passkey' }).click();
    },
  },
  {
    change: 'a passkey removal', lost: '/api/stepup/finish', start: async (page) => {
      await you(page).getByRole('button', { name: 'Remove Old laptop' }).click();
      await asked(page, 'Remove “Old laptop”?').getByRole('button', { name: 'Remove' }).click();
      await you(page).getByRole('button', { name: 'Confirm with passkey' }).click();
      await touch(page);
    },
  },
]) {
  test(`${change} whose passkey check is lost is not said to be in doubt`, async ({ page, expectError }) => {
    expectError(403, change === 'a password' ? '/api/password' : '/api/passkeys/1');
    expectError(0, lost);
    const no = (route) => route.fulfill({ status: 403, json: { error: 'recent' } });
    await page.route('**/api/password', no);
    await page.route('**/api/passkeys/1', no);
    await holding(page, { passkeys: [passkey()], has_password: true, has_code: true });
    await open(page);
    await slowPasskey(page);
    await page.route(`**${lost}`, (route) => route.abort());
    await start(page);
    await expect(you(page).getByRole('alert')).toContainText('Can’t reach the archive');
  });
}

for (const what of ['a password', 'an authenticator code', 'a passkey’s removal']) {
  test(`${what} saved after You was closed has the tile read again`, async ({ page }) => {
    await code(page);
    await holding(page, { passkeys: [passkey()], has_password: true, has_code: true });
    const url = what === 'a password' ? '**/api/password' : what === 'an authenticator code' ? '**/api/totp/confirm' : '**/api/passkeys/1';
    const save = await held(page, url, { status: 204 });
    await open(page);
    if (what === 'a password') {
      await password(page).click();
      await page.getByLabel('New password').fill('a long enough password');
      await you(page).getByRole('button', { name: 'Save it' }).click();
    } else if (what === 'an authenticator code') {
      await codeButton(page).click();
      await you(page).locator('input[autocomplete="one-time-code"]').fill('123456');
      await you(page).getByRole('button', { name: 'Confirm' }).click();
    } else {
      await you(page).getByRole('button', { name: 'Remove Old laptop' }).click();
      await asked(page, 'Remove “Old laptop”?').getByRole('button', { name: 'Remove', exact: true }).click();
    }
    await expect.poll(() => save.asked).toBe(1);
    await you(page).getByRole('button', { name: 'Close', exact: true }).click();
    const leave = asked(page, 'Leave without saving?').getByRole('button', { name: 'Leave' });
    await expect.poll(async () => await leave.isVisible() || !await you(page).count()).toBe(true);
    if (await leave.isVisible()) await leave.click();
    await expect(you(page)).toHaveCount(0);
    await quiet(page);
    const read = page.waitForRequest('**/api/sessions');
    save.let();
    await read;
  });
}

test('the theme tile listens once, however often the board is drawn', async ({ page }) => {
  await page.addInitScript(() => {
    const add = window.addEventListener.bind(window);
    window.themeListeners = 0;
    window.addEventListener = (type, ...rest) => {
      if (type === 'archive-theme') window.themeListeners += 1;
      add(type, ...rest);
    };
  });
  const board = page.getByRole('group', { name: 'Theme' });
  await page.goto('/#/settings');
  await expect(board).toBeVisible();
  const first = await page.evaluate(() => window.themeListeners);
  await page.goto('/#/library');
  await expect(board).toHaveCount(0);
  await page.goto('/#/settings');
  await expect(board).toBeVisible();
  expect(await page.evaluate(() => window.themeListeners)).toBe(first);
});
