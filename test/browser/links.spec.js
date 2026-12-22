// The pages behind one-time links, seen by someone signed out.
const { test, expect } = require('./support/fixtures');

test.use({ user: null });

const link = async (standin, kind) => (await standin.control('/link', { kind })).url;

test('an invite link offers a way to sign in', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'invite'));
  await expect(page.getByRole('radio').first()).toBeVisible();
});

test('a recovery link signs in and lands on the settings', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'recovery'));
  await expect(page).toHaveURL(/#\/settings\/signin$/);
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  expect((await page.request.get('/api/me')).status()).toBe(200);
});

test('a passkey link offers a new authenticator code', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'passkey'));
  await expect(page.getByRole('button', { name: /authenticator/i })).toBeVisible();
});

test('a code pasted with a space keeps all six digits while setting up an authenticator', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(await link(standin, 'passkey'));
  await page.getByRole('button', { name: /authenticator/i }).click();
  const code = page.getByLabel('Code', { exact: true });
  await code.fill('896 748');
  await expect(code).toHaveValue('896748');
});
