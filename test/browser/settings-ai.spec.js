const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// These tests turn the made-up provider against the app, so this file gets a stand-in nothing else uses.
test.use({ standinFlags: ['-docs', '4'] });

test.afterEach(async ({ standin }) => {
  await standin.control('/ai', { mode: 'ok' });
});

const row = (page, name) => page.locator('.srow', { has: page.getByText(name, { exact: true }) });
const keyRow = (page, name) => page.locator('.srow', { has: page.locator('.with-mark', { hasText: name }) });

test('each step offers usable models and can try the chosen one', async ({ page, standin }) => {
  await page.goto('/#/settings/ai');
  const embed = page.getByRole('combobox', { name: 'Search by meaning: model' });
  await expect(embed.getByRole('option', { name: 'text-embedding-3-small (recommended)' })).toBeAttached();
  await expect(embed.getByRole('option', { name: /ada-002/ })).toHaveCount(0);

  for (const step of ['Reading scans', 'Classifying', 'Search by meaning']) {
    await expect(row(page, step).getByText('sends one small request to OpenAI')).toBeVisible();
    await page.getByRole('button', { name: `Try it: ${step}` }).click();
    await expect(row(page, step).getByRole('status')).toHaveText('It works.');
  }
  await noSidewaysScroll(page);

  // An answer is about the model that was asked, and goes when another is chosen.
  await page.getByRole('combobox', { name: 'Classifying: model' }).selectOption('gpt-4.1');
  await expect(row(page, 'Classifying').getByRole('status')).toHaveText('');
  await standin.control('/ai', { mode: 'error400' });
  await page.getByRole('button', { name: 'Try it: Classifying' }).click();
  await expect(row(page, 'Classifying').getByRole('status')).toContainText('this request is refused on purpose');
});

test('a key has one status line, and search off says what to do with the saved key', async ({ page, standin, expectError }) => {
  await page.goto('/#/settings/ai');
  const key = keyRow(page, 'OpenAI');
  // The model lists are in before the provider starts refusing.
  await expect(page.getByRole('option', { name: 'text-embedding-3-small (recommended)' })).toBeAttached();
  await standin.control('/ai', { mode: 'badkey' });
  await key.getByRole('button', { name: 'Test' }).click();
  await expect(key.getByRole('status')).toContainText('key was refused');
  // A refused key cannot list models either.
  expectError(502, '/api/ai/models');
  await page.reload();
  await expect(key.getByRole('status')).toContainText('key was refused');

  await standin.control('/ai', { mode: 'ok' });
  await key.getByRole('button', { name: 'Test' }).click();
  await expect(key.getByRole('status')).toHaveText('The key works.');
  await expect(key).not.toContainText('refused');

  await page.getByRole('combobox', { name: 'Search by meaning: provider' }).selectOption('');
  await expect(page.getByText('Choose OpenAI for it above to turn it on.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Try it: Search by meaning' })).toBeHidden();
});
