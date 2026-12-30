// The pages behind one-time links, seen by someone signed out.
const { test, expect } = require('./support/fixtures');
const { boardRead } = require('./support/session');

test.use({ user: null });

const link = async (standin, kind) => (await standin.control('/link', { kind })).url;

test('an invite link offers a way to sign in', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'invite'));
  await expect(page.getByRole('radio').first()).toBeVisible();
});

test('a recovery link signs in and lands on your own sign-in', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'recovery'));
  await expect(page).toHaveURL(/#\/settings\/account$/);
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
  expect((await page.request.get('/api/me')).status()).toBe(200);
});

test('a recovery session is not sent on to authorise anything', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'recovery'));
  await expect(page).toHaveURL(/#\/settings\/account$/);
  // Stands in for the server, which would only send a recovery session back to sign-in.
  let asked = 0;
  await page.route('**/oauth/authorize**', (route) => { asked++; return route.fulfill({ contentType: 'text/html', body: 'authorise' }); });
  await page.goto('/#/login?next=%2Foauth%2Fauthorize%3Fclient_id%3Dc');
  await expect(page).toHaveURL(/#\/settings\/account$/);
  expect(asked).toBe(0);
});

test('a passkey link offers a new authenticator code', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'passkey'));
  await expect(page.getByRole('button', { name: /authenticator/i })).toBeVisible();
});

test('a code pasted with a space keeps all six digits while setting up an authenticator', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  // Six digits are sent at once, and these are made up.
  expectError(400, '/api/totp/confirm');
  await page.goto(await link(standin, 'passkey'));
  await page.getByRole('button', { name: /authenticator/i }).click();
  const code = page.getByLabel('Code', { exact: true });
  await code.fill('896 748');
  await expect(page.getByRole('alert')).toBeVisible();
  await expect(code).toHaveValue('896748');
});

test.describe('at another address than the public one', () => {
  test.use({ ownStandin: true });

  test('a passkey link names the right one and is not used up', async ({ page, standin, playwright, expectError }) => {
    const url = await link(standin, 'passkey');
    const here = new URL(standin.url).origin;
    const api = await playwright.request.newContext({
      baseURL: standin.url,
      ignoreHTTPSErrors: true,
      extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.alex.session}`, 'X-Archive': '1', Origin: here },
    });
    const saved = await (await api.get('/api/settings/signin')).json();
    expect((await api.put('/api/settings/signin', { data: { ...saved, public_url: 'https://old.example.com' } })).status()).toBe(200);
    await api.dispose();
    // Nobody is signed in, before the reload or after it.
    expectError(401, '/api/me');
    expectError(401, '/api/me');
    expectError(409, `/api/passkey-link/${url.split('/').pop()}`);
    await page.goto(url);
    await page.getByRole('button', { name: 'Add a passkey' }).click();
    await expect(page.getByRole('alert')).toContainText('https://old.example.com');
    await page.reload();
    await expect(page.getByRole('button', { name: 'Add a passkey' })).toBeVisible();
  });
});

test.describe('an old sign-in with no password', () => {
  test.use({ user: 'sam' });

  test('is told what is missing after setting up only a code', async ({ page, standin }) => {
    const url = await link(standin, 'passkey');
    await page.route('**/api/totp/begin*', (route) => route.fulfill({ json: { secret: 'ABCDABCD', uri: 'otpauth://totp/Archive' } }));
    await page.route('**/api/totp/confirm', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [], has_code: true, no_way_in: true } }));
    await page.goto(url);
    await page.getByRole('button', { name: /authenticator/i }).click();
    await page.getByLabel('Code', { exact: true }).fill('896748');
    await expect(page.getByRole('heading', { name: 'You still need a password' })).toBeVisible();
    await expect(page.getByText('recovery link')).toContainText(`archive recover --base ${new URL(standin.url).origin}`);
    await expect(page.getByText('Sign-in updated')).toHaveCount(0);
  });
});

test('an invite whose answer was lost says the account may be ready, and keeps saying it', async ({ page, standin, expectError }) => {
  const url = await link(standin, 'invite');
  const accept = `/api/invites/${url.split('/').pop()}/accept`;
  expectError(401, '/api/me');
  expectError(0, accept);
  expectError(404, accept);
  await page.goto(url);
  await page.getByRole('radio', { name: /Password/ }).click();
  await page.locator('input[name=password]').fill('a long enough password');
  await page.route('**/accept', (route) => route.abort(), { times: 1 });
  const go = page.getByRole('button', { name: 'Continue' });
  await go.click();
  await expect(page.getByRole('alert')).toContainText('account may be ready');
  await page.route('**/accept', (route) => route.fulfill({ status: 404, json: { error: 'this link is invalid or has expired' } }));
  await go.click();
  await expect(page.getByRole('alert')).toContainText('account may be ready');
  await expect(page.getByRole('alert').getByRole('link', { name: 'Go to sign-in' })).toBeVisible();
});

test('a passkey link whose answer was lost says it may be used up, and keeps saying it', async ({ page, standin, expectError }) => {
  const url = await link(standin, 'passkey');
  const claim = `/api/passkey-link/${url.split('/').pop()}`;
  expectError(401, '/api/me');
  expectError(0, claim);
  expectError(404, claim);
  const posts = (answer) => page.route('**/api/passkey-link/*', (route) => (route.request().method() === 'POST' ? answer(route) : route.fallback()));
  await page.goto(url);
  const code = page.getByRole('button', { name: /authenticator/i });
  await posts((route) => route.abort());
  await code.click();
  await expect(page.getByRole('alert')).toContainText('may be used up');
  await posts((route) => route.fulfill({ status: 404, json: { error: 'this link is invalid or has expired' } }));
  await code.click();
  await expect(page.getByRole('alert')).toContainText('ask an admin for a new recovery link');
});

test('a recovery link whose answer was lost says it may be used up', async ({ page, standin, expectError }) => {
  const url = await link(standin, 'recovery');
  expectError(401, '/api/me');
  expectError(0, `${new URL(standin.url).origin}/api/recovery/`);
  await page.route('**/api/recovery/*', (route) => route.abort());
  await page.goto(url);
  await expect(page.getByText('may be used up')).toBeVisible();
  await expect(page.getByText('archive recover')).toBeVisible();
});

test.describe('in a tab whose session has ended', () => {
  test.use({ user: 'sam', ownStandin: true });

  const save = (page) => page.getByRole('button', { name: 'Save password' }).click();
  const password = async (page) => {
    await page.getByRole('button', { name: 'Set a new password' }).click();
    await page.locator('input[name=password]').fill('a long enough password');
    await save(page);
  };
  const press = (name) => (page) => page.getByRole('button', { name }).click();
  const choices = [
    ['a passkey', press('Add a passkey'), press('Add a passkey')],
    ['an authenticator code', press(/authenticator/), press(/authenticator/)],
    ['a password', password, save],
  ];

  for (const [what, first, again] of choices) {
    test(`a passkey link is still claimed for ${what}`, async ({ page, context, standin, expectError }) => {
      const url = await link(standin, 'passkey');
      const claim = `/api/passkey-link/${url.split('/').pop()}`;
      await page.goto('/#/settings/account');
      await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
      await boardRead(page);
      await context.clearCookies();
      // Asking who is signed in gets no answer the first time, which must leave the link unused.
      expectError(0, '/api/me');
      expectError(401, '/api/me');
      await page.goto(url);
      // Only the part after the # has changed, so the page before is still up for a moment, with buttons of the same names.
      await expect(page.getByRole('heading', { name: 'Get back in' })).toBeVisible();
      const claims = [];
      page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname === claim) claims.push(r); });
      await page.route('**/api/me', (route) => route.abort(), { times: 1 });
      await first(page);
      await expect(page.getByRole('alert')).toBeVisible();
      expect(claims).toHaveLength(0);
      const claimed = page.waitForResponse((r) => new URL(r.url()).pathname === claim && r.request().method() === 'POST');
      await again(page);
      expect((await claimed).status()).toBeLessThan(300);
    });
  }
});
