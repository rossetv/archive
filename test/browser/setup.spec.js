const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { totp } = require('./support/totp');

test.use({ standinFlags: ['-empty'], user: null });

test('the setup link creates the first admin through the code step', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await noSidewaysScroll(page);
  await page.getByRole('button', { name: 'Continue' }).click();

  const key = await page.locator('.setup-key').innerText();
  await page.getByLabel('Code', { exact: true }).fill(totp(key));
  await page.getByRole('button', { name: 'Confirm' }).click();
  await expect(page.getByText('Step 3 of 5')).toBeVisible();
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await expect(page.getByRole('heading', { name: 'Archive is ready' })).toBeVisible();
  await page.getByRole('link', { name: 'Open the library' }).click();
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
});
