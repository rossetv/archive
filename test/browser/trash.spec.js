const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

test('a document moves to the Trash and is restored from it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Move to Trash' }).click();
  // The next page may still be loading, with a status of its own.
  await expect(page.getByRole('status').filter({ hasText: 'Moved to Trash' })).toHaveCount(1);

  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  await expect(row).toBeVisible();
  await noSidewaysScroll(page);
  await row.getByRole('button', { name: 'Restore' }).click();
  await expect(row).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});

test('deleting for good with no passkey leads to adding one, and back', async ({ page, standin, expectError }) => {
  await page.addInitScript(() => {
    const bytes = new Uint8Array(4).buffer;
    const create = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, attestationObject: bytes } });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { create } });
  });
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Move to Trash' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Moved to Trash' })).toHaveCount(1);
  expectError(409, '/api/stepup/begin');
  // The server's half of making a passkey, and the device's, are made up: only the way back is on trial.
  await page.route('**/api/passkeys/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { rp: {}, user: { id: 'AAAA' }, challenge: 'AAAA' } } } }));
  await page.route('**/api/passkeys/finish', (route) => route.fulfill({ status: 204 }));
  await page.goto('/#/trash');
  await page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete forever…' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await page.getByRole('link', { name: 'Add a passkey' }).click();
  await expect(page).toHaveURL(/#\/settings\/account$/);
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(page).toHaveURL(/#\/trash$/);
  await expect(page.locator('.li', { hasText: title })).toBeVisible();
});
