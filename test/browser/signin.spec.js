const { test, expect } = require('./support/fixtures');
const { totp } = require('./support/totp');

test.use({ user: null });

test('a signed-out visitor lands on sign-in', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/documents');
  expectError(401, '/api/facets');
  expectError(401, '/api/arrivals');
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
});

test('with passkeys off, sign-in starts on the way in that is left', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { next: '/', mode: 'own', passkeys: false, password_code: true } }));
  await page.goto('/#/login');
  await expect(page.getByRole('link', { name: 'Use email and password' })).toBeFocused();
});

test('the password then the code sign in, and a wrong code is refused', async ({ page, standin, expectError }) => {
  const { email, password, totp_secret: secret } = standin.info.sam;
  expectError(401, '/api/me');
  expectError(401, '/api/login/code');
  await page.goto('/#/login/password');
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();

  const code = page.getByLabel('Code', { exact: true });
  await code.fill(totp(secret) === '000000' ? '111111' : '000000');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('alert')).toBeVisible();

  // A code works once, and another test sharing this Archive may just have signed Sam in with this one.
  await code.fill((await standin.control('/totp', { user: 'sam' })).code);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
});

test('someone the gateway lets in who is not a user is told so and can sign out', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { next: '/', mode: 'sso', passkeys: true, password_code: true, gateway_email: 'casey@example.com' } }));
  await page.goto('/#/login');
  await expect(page.getByRole('heading', { name: 'You’re not a user here' })).toBeVisible();
  await expect(page.getByText('casey@example.com')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Sign out of the gateway' })).toHaveAttribute('href', '/cdn-cgi/access/logout');
  await expect(page.getByRole('button', { name: /passkey/i })).toHaveCount(0);
});

test('behind a gateway that could not be checked, sign-in offers only a reload', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { next: '/', mode: 'sso', passkeys: true, password_code: true } }));
  await page.goto('/#/login/password');
  await expect(page.getByRole('button', { name: 'Reload' })).toBeVisible();
  await expect(page.getByLabel('Password')).toHaveCount(0);
  await expect(page.getByRole('link', { name: /gateway/ })).toHaveCount(0);
});
