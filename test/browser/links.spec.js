// The pages behind one-time links, seen by someone signed out.
const { test, expect } = require('./support/fixtures');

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
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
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
