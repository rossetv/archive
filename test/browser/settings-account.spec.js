const { test, expect } = require('./support/fixtures');
const { account, quiet, slowPasskey, touch } = require('./support/session');
const { noSidewaysScroll, SOON } = require('./support/helpers');
const { startStandin } = require('./support/standin');

test.describe.configure({ mode: 'parallel' });

const open = async (page) => {
  await page.goto('/#/settings/account');
  await expect(page.getByText('Where you’re signed in')).toBeVisible();
};
const toast = (page, text) => page.getByRole('status').filter({ hasText: text });

test.describe('a limited person', () => {
  test.use({ user: 'sam', ownStandin: true });

  test('is shown every step for connecting Claude, the one uploads need included', async ({ page }) => {
    await page.route('**/api/me/claude', (route) => route.fulfill({ json: { set_up: true, url: 'https://archive.example.com/mcp', clients: [] } }));
    await open(page);
    await page.getByText('How to connect Claude').click();
    await expect(page.getByText('Allow network egress')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Copy upload domain' })).toBeVisible();
    await noSidewaysScroll(page);
  });

  test('loads the page without a refused request and changes the password there', async ({ page }) => {
    await open(page);
    await expect(page.getByRole('button', { name: 'Add a passkey' })).toBeVisible();
    await page.getByRole('button', { name: 'Change password' }).click();
    await page.getByRole('dialog').getByLabel('New password').fill('a long enough password');
    await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
    await expect(toast(page, 'connected Claude stays connected')).toBeVisible();
    await noSidewaysScroll(page);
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
  await page.getByRole('button', { name: 'Sign out everywhere else' }).click();
  await expect(page.getByRole('dialog')).toContainText('does not disconnect Claude');
  expect(sent).toBe(0);
  await page.getByRole('dialog').getByRole('button', { name: 'Sign out everywhere else' }).click();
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
  await expect(page.getByText('Where you’re signed in')).toBeFocused();
});

test('an authenticator code that needs a fresh sign-in offers to sign out', async ({ page, expectError }) => {
  expectError(403, '/api/totp/begin');
  await page.route('**/api/totp/begin', (route) => route.fulfill({ status: 403, json: { error: 'recent' } }));
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [], has_code: true } }));
  await open(page);
  await page.getByRole('button', { name: 'Replace' }).click();
  await expect(page.getByRole('dialog', { name: 'Sign in again' }).getByRole('button', { name: 'Sign out' })).toBeVisible();
});

test('a person sees their Claude connection and ends it only after being asked', async ({ page }) => {
  let sent = [];
  await page.route('**/api/me/claude', (route) => route.fulfill({ json: { set_up: true, url: 'https://archive.example.com/mcp', clients: [{ id: 7, user: { id: 1, name: 'Alex' }, since: '2026-01-05T12:00:00Z' }] } }));
  await page.route('**/api/me/claude/*', (route) => { sent = [...sent, route.request().method() + ' ' + route.request().url().split('/').pop()]; return route.fulfill({ status: 204 }); });
  await open(page);
  await expect(page.getByText('Connected since 5 Jan 2026')).toBeVisible();
  await page.getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByRole('dialog')).toContainText('at once');
  expect(sent).toEqual([]);
  await page.getByRole('dialog').getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByText('Connected since')).toHaveCount(0);
  await page.getByText('How to connect Claude').click();
  await expect(page.getByText('Allow network egress')).toBeVisible();
  expect(sent).toEqual(['DELETE 7']);
  await noSidewaysScroll(page);
});

test('the Claude section is left out where Claude cannot be connected', async ({ page }) => {
  const answered = page.waitForResponse('**/api/me/claude');
  await page.route('**/api/me/claude', (route) => route.fulfill({ json: { clients: [] } }));
  await open(page);
  await answered;
  await expect(page.getByRole('group', { name: 'Theme' })).toBeVisible();
  await expect(page.getByText('custom connector')).toHaveCount(0);
});

test('the theme control shows a choice made in the account menu', async ({ page }) => {
  await open(page);
  const themes = page.getByRole('group', { name: 'Theme' });
  await expect(themes.getByRole('button', { name: 'Dark' })).toHaveAttribute('aria-pressed', 'true');
  await account(page).click();
  await page.getByRole('menuitemradio', { name: 'System' }).or(page.getByRole('menuitem', { name: 'System' })).click();
  await expect(themes.getByRole('button', { name: 'System' })).toHaveAttribute('aria-pressed', 'true');
  // The menu stays open on a choice, over the page's own control.
  await page.keyboard.press('Escape');
  await themes.getByRole('button', { name: 'Light' }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
});

test('a sign-in code pasted with a space keeps all six digits', async ({ page }) => {
  await page.route('**/api/totp/begin', (route) => route.fulfill({ json: { secret: 'ABCDABCD', uri: 'otpauth://totp/Archive' } }));
  await open(page);
  await page.getByRole('button', { name: 'Replace' }).click();
  const code = page.getByRole('dialog').getByLabel('Code', { exact: true });
  await code.pressSequentially('123 456');
  await expect(code).toHaveValue('123456');
});

test('the code and password dialogs open on the box to type in', async ({ page }) => {
  await page.route('**/api/totp/begin', (route) => route.fulfill({ json: { secret: 'ABCDABCD', uri: 'otpauth://totp/Archive' } }));
  await page.setViewportSize({ width: 1280, height: 800 });
  await open(page);
  const dialog = page.getByRole('dialog');
  await page.getByRole('button', { name: 'Replace' }).click();
  await expect(dialog.getByLabel('Code', { exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  // Where the box is below the fold, going to it would scroll past what is to be scanned.
  for (const [width, height] of [[844, 390], [1366, 650]]) {
    await page.setViewportSize({ width, height });
    await page.getByRole('button', { name: 'Replace' }).click();
    await expect(dialog).toBeFocused();
    await expect(dialog.getByRole('heading', { name: 'Set up your code' })).toBeInViewport({ ratio: 1 });
    await page.keyboard.press('Escape');
    await expect(dialog).toHaveCount(0);
  }
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await page.getByRole('button', { name: /^(Set|Change) password$/ }).click();
  await expect(dialog.getByLabel('New password')).toBeFocused();
});

test('a passkey made for another address says so and needs no check before adding one', async ({ page }) => {
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ id: 1, name: 'Old laptop', added_at: '2026-01-05T12:00:00Z', other_address: true }] } }));
  const asked = [];
  await page.route(/\/api\/(stepup|passkeys)\/begin$/, (route) => {
    asked.push(new URL(route.request().url()).pathname.replace(/^.*\/api/, '/api'));
    return route.fulfill({ json: { ceremony: 'c', options: {} } });
  });
  await open(page);
  await expect(page.getByText('Made for another address')).toBeVisible();
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect.poll(() => asked).toEqual(['/api/passkeys/begin']);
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
    await expect(page.getByText('before documents are deleted for good')).toBeVisible();
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(toast(page, 'Passkey added')).toBeVisible();
    await page.getByRole('button', { name: 'Add a passkey' }).click();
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

  test('the account page says the link opens only settings, and signs out from there', async ({ page, standin, expectError }) => {
    // Once opening the link signed out, and once after signing out again.
    expectError(401, '/api/me');
    expectError(401, '/api/me');
    await page.goto((await standin.control('/link', { kind: 'recovery' })).url);
    await expect(page).toHaveURL(/#\/settings\/account$/);
    // An admin who came to put the sign-in settings right is one choice from them.
    await page.getByRole('button', { name: /^Account:/ }).click();
    await page.getByRole('menuitem', { name: 'Sign-in' }).click();
    await expect(page.getByRole('heading', { level: 1, name: 'Sign-in' })).toBeVisible();
    await page.goto('/#/settings/account');
    // The link's session is refused Users and groups, so the page offers no way there.
    await expect(page.getByText('An admin can change it.')).toBeVisible();
    await expect(page.getByRole('link', { name: 'Change it under Users and groups' })).toHaveCount(0);
    const notice = page.locator('.recovering', { hasText: 'This link' });
    await expect(notice).toContainText('only opens your own settings');
    await notice.getByRole('button', { name: 'Sign out' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  });

  const recovered = async (page, standin) => {
    await page.route('**/api/passkeys/1', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ id: 1, name: 'Old laptop', added_at: '2026-01-05T12:00:00Z' }], has_password: true, has_code: true } }));
    await page.goto((await standin.control('/link', { kind: 'recovery' })).url);
    await expect(page).toHaveURL(/#\/settings\/account$/);
    const notice = page.locator('.recovering', { hasText: 'see your documents' });
    await expect(notice).toContainText('Once you have added a way to sign in');
    return notice;
  };

  test('the sign-in sections come first, and half a way in does not say the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await page.route('**/api/password', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/totp/begin', (route) => route.fulfill({ json: { secret: 'ABCDABCD', uri: 'otpauth://totp/Archive' } }));
    await page.route('**/api/totp/confirm', (route) => route.fulfill({ status: 204 }));
    const notice = await recovered(page, standin);
    const top = async (name) => (await page.locator('.sgroup-h .ttl', { hasText: name }).boundingBox()).y;
    expect(await top('Passkeys')).toBeLessThan(await top('Profile'));
    expect(await top('Authenticator code')).toBeLessThan(await top('Profile'));

    const dialog = page.getByRole('dialog');
    await page.getByRole('button', { name: 'Remove' }).click();
    await dialog.getByRole('button', { name: 'Remove' }).click();
    await expect(dialog).toHaveCount(0);
    await page.getByRole('button', { name: 'Change password' }).click();
    await dialog.getByLabel('New password').fill('a made up passphrase');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(page.locator('.toasts').getByText('Password saved')).toBeVisible();
    await expect(notice).toContainText('Once you have added a way to sign in');

    // The button says Replace where there is a code already.
    await page.getByRole('button', { name: /^(Set up|Replace)$/ }).click();
    await dialog.getByLabel('Code', { exact: true }).fill('123456');
    await dialog.getByRole('button', { name: 'Confirm' }).click();
    await expect(notice).toContainText('You’re set. Sign out, then sign in to see your documents.');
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

  test('a passkey added after a recovery link says the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    const notice = await recovered(page, standin);
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(notice).toContainText('You’re set.');
  });

  test('a passkey does not say the person is set while passkey sign-in is off', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    await page.route('**/api/login/next', (route) => route.fulfill({ json: { mode: 'own', passkeys: false, password_code: true } }));
    const notice = await recovered(page, standin);
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(page.locator('.toasts').getByText('Passkey added')).toBeVisible();
    await expect(notice).toContainText('Once you have added a way to sign in');
  });

  test('a passkey added and then removed no longer says the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    const notice = await recovered(page, standin);
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(notice).toContainText('You’re set.');
    // As first sign-in setup leaves it.
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await page.getByRole('button', { name: 'Remove' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
    await expect(notice).toContainText('Once you have added a way to sign in');
  });

  // What the server says is there from now on: shown by name once the page has read it.
  const nowHolds = (page, name, more) => page.route('**/api/passkeys', (route) => route.fulfill({
    json: { passkeys: [{ id: 2, name, added_at: '2026-01-05T12:00:00Z', ...more }] },
  }));

  test('a passkey removed elsewhere does not say the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await passkeyMaker(page);
    const notice = await recovered(page, standin);
    // Only one that cannot be used at this address is left, whatever was made earlier.
    await nowHolds(page, 'Made elsewhere', { other_address: true });
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(page.locator('.rule', { hasText: 'Made elsewhere' })).toBeVisible();
    await expect(notice).toContainText('Once you have added a way to sign in');
  });

  test('without knowing how people sign in, a passkey does not say the person is set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    expectError(500, '/api/login/next');
    await passkeyMaker(page);
    await page.route('**/api/login/next', (route) => route.fulfill({ status: 500, json: { error: 'Something went wrong' } }));
    const notice = await recovered(page, standin);
    await nowHolds(page, 'New phone');
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(page.locator('.rule', { hasText: 'New phone' })).toBeVisible();
    await expect(notice).toContainText('Once you have added a way to sign in');
  });

  test('signing out forgets what a recovery finished', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    expectError(401, '/api/me');
    const notice = await recovered(page, standin);
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await page.locator('.recovering').getByRole('button', { name: 'Sign out' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
    await expect(notice).toHaveCount(0);
    expect(await page.evaluate(() => sessionStorage.getItem('archive-secured'))).toBeNull();
  });

  test('a passkey link does not inherit what an earlier recovery finished', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await page.goto('/');
    await page.evaluate(() => sessionStorage.setItem('archive-secured', '1'));
    await page.goto((await standin.control('/link', { kind: 'passkey' })).url);
    await expect(page.getByText('This link works once.')).toBeVisible();
    expect(await page.evaluate(() => sessionStorage.getItem('archive-secured'))).toBeNull();
  });

  test('adding a passkey after Archive moved says where the address is changed', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    expectError(409, '/api/passkeys/begin');
    await page.goto((await standin.control('/link', { kind: 'recovery' })).url);
    await expect(page).toHaveURL(/#\/settings\/account$/);
    // The saved address is now another one than the page's.
    const saved = await (await page.request.get('/api/settings/signin')).json();
    const moved = await page.request.put('/api/settings/signin', { data: { ...saved, public_url: 'https://old.example.com' }, headers: { 'X-Archive': '1', Origin: new URL(standin.url).origin } });
    expect(moved.status()).toBe(200);
    await page.goto('/#/settings/account');
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(page.getByRole('dialog')).toContainText('https://old.example.com');
    await expect(page.getByRole('dialog')).toContainText('Settings, Sign-in');
  });
});

test('someone who cannot sign in again is told, and offered nothing that would fail', async ({ page }) => {
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [], no_way_in: true } }));
  await open(page);
  await expect(page.getByText('once you sign out you can’t get back in')).toContainText(`docker exec archive /archive recover --base ${new URL(page.url()).origin}`);
  await expect(page.getByRole('button', { name: 'Copy recovery command' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add a passkey' })).toBeHidden();
  await expect(page.getByRole('button', { name: /password|^(Set up|Replace)$/i })).toHaveCount(0);
});

// Answers a request only when let() is called; asked says how often it was made.
async function held(page, url, answer) {
  const gate = { asked: 0 };
  const open = new Promise((resolve) => { gate.let = resolve; });
  await page.route(url, async (route) => { gate.asked += 1; await open; await route.fulfill(answer); });
  return gate;
}

for (const { button, path, answer } of [
  { button: 'Replace', path: '/api/totp/begin', answer: { json: { secret: 'ABCDEFGH', uri: 'otpauth://totp/Archive?secret=ABCDEFGH' } } },
  { button: 'Add a passkey', path: '/api/passkeys/begin', answer: { status: 409, json: { error: 'not this one' } } },
]) {
  test(`${button} shows it is working, asks once, and opens nothing after the page is left`, async ({ page, expectError }) => {
    if (answer.status) expectError(answer.status, path);
    await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [], has_code: true } }));
    const gate = await held(page, `**${path}`, answer);
    await open(page);
    const press = page.getByRole('button', { name: button });
    await press.click();
    await expect(press).toHaveAttribute('aria-busy', 'true');
    await press.click({ force: true });
    await page.evaluate(() => { location.hash = '#/settings/claude'; });
    await expect(page.getByRole('heading', { level: 1, name: 'Claude connector' })).toBeVisible();
    const answered = page.waitForResponse(`**${path}`);
    gate.let();
    await (await answered).finished();
    await quiet(page);
    await expect(page.getByRole('dialog')).toHaveCount(0);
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
  await page.getByRole('button', { name: /^(Set|Change) password$/ }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('New password').fill('a long enough password');
  const sent = page.waitForRequest('**/api/password');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await sent;
  await page.clock.runFor(61_000);
  await expect(dialog.getByRole('alert')).toContainText('may or may not have been saved');
});

for (const { change, lost, start } of [
  {
    change: 'a password', lost: '/api/stepup/begin', start: async (page) => {
      await page.getByRole('button', { name: /^(Set|Change) password$/ }).click();
      await page.getByRole('dialog').getByLabel('New password').fill('a long enough password');
      await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
    },
  },
  {
    change: 'a passkey removal', lost: '/api/stepup/finish', start: async (page) => {
      await page.getByRole('button', { name: 'Remove', exact: true }).click();
      await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
      await touch(page);
    },
  },
]) {
  test(`${change} whose passkey check is lost is not said to be in doubt`, async ({ page, expectError }) => {
    expectError(403, change === 'a password' ? '/api/password' : '/api/passkeys/1');
    expectError(0, lost);
    const refused = (route) => route.fulfill({ status: 403, json: { error: 'recent' } });
    await page.route('**/api/password', refused);
    await page.route('**/api/passkeys/1', refused);
    await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ id: 1, name: 'Old laptop', added_at: '2026-01-05T12:00:00Z' }], has_password: true, has_code: true } }));
    await open(page);
    await slowPasskey(page);
    await page.route(`**${lost}`, (route) => route.abort());
    await start(page);
    await expect(page.getByRole('dialog').getByRole('alert')).toContainText('Can’t reach the archive');
  });
}
