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
  const sent = [];
  page.on('request', (r) => { if (r.url().endsWith('/api/login/code')) sent.push(r.postDataJSON().code); });
  const wrong = totp(secret) === '000000' ? '111111' : '000000';
  // More than six digits is not a code, and is not sent by itself.
  await code.fill(`${wrong}9`);
  await code.fill(wrong);
  await expect(page.getByRole('alert')).toBeVisible();
  await code.press('Backspace');
  await code.press('End');
  await code.pressSequentially(wrong);

  // A code works once, and another test sharing this Archive may just have signed Sam in with this one.
  const { code: right } = await standin.control('/totp', { user: 'sam' });
  await code.fill(right);
  await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
  expect(sent).toEqual([wrong, right]);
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

test('the title stays where it is from one sign-in step to the next', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  const top = async () => (await page.getByRole('heading', { level: 1 }).boundingBox()).y;
  await page.goto('/#/login');
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  // The step's arrival moves it for a moment.
  await page.waitForTimeout(500);
  const first = await top();
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in with a password' })).toBeVisible();
  await expect.poll(top).toBe(first);
});

test('the recover command is folded away, and has its own row and a button to copy it', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.addInitScript(() => Object.defineProperty(navigator, 'clipboard', { value: { writeText: async (text) => { window.copied = text; } } }));
  await page.goto('/#/login/password');
  const copy = page.getByRole('button', { name: 'Copy' });
  await expect(page.getByText('Only admin?')).toBeVisible();
  await expect(copy).toBeHidden();
  await page.getByText('Only admin?').click();
  await expect(page.locator('.setup-key code')).toHaveCSS('text-align', 'left');
  await copy.click();
  expect(await page.evaluate(() => window.copied)).toBe(`docker exec archive /archive recover --base ${new URL(standin.url).origin}`);
});

test('a refusal starts with a capital letter', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/login/code');
  await page.goto('/#/login/password');
  await page.getByLabel('Email').fill('nobody@example.com');
  await page.getByLabel('Password').fill('not the password');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByLabel('Code', { exact: true }).fill('000000');
  await expect(page.getByRole('alert')).toContainText(/^Email, password or code/);
});
