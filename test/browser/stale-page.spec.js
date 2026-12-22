const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });

test('Empty Trash asks again when more has come into the Trash since it was listed', async ({ page, standin, expectError }) => {
  const trash = async () => {
    const doc = await addDocument(page, standin);
    const res = await page.request.post(`/api/documents/${doc.id}/trash`, { headers: headers(standin) });
    expect(res.ok(), await res.text()).toBe(true);
    return doc;
  };
  // The passkey always says yes; the server's answer to the delete is made up, so that it deletes nothing.
  await page.addInitScript(() => {
    const bytes = new ArrayBuffer(1);
    const get = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, authenticatorData: bytes, signature: bytes } });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { get } });
  });
  await page.route('**/api/stepup/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { challenge: 'AAAA' } } } }));
  await page.route('**/api/stepup/finish', (route) => route.fulfill({ json: { token: 't' } }));
  const sent = [];
  await page.route('**/api/trash/empty', (route) => {
    sent.push(route.request().postDataJSON());
    return route.fulfill(sent.length === 1 ? { status: 409, json: { error: 'more', stale: true } } : { json: { count: 2 } });
  });
  await trash();
  await page.goto('/#/trash');
  const empty = page.getByRole('button', { name: 'Empty Trash…' });
  await expect(empty).toBeVisible();
  const later = await trash();
  const { total } = await (await page.request.get('/api/trash')).json();

  expectError(409, '/api/trash/empty');
  await empty.click();
  const dialog = page.getByRole('dialog');
  const confirm = dialog.getByRole('button', { name: 'Confirm with passkey' });
  await confirm.click();

  await expect(dialog).toContainText('nothing was deleted');
  await expect(dialog.getByRole('heading')).toHaveText(`Delete ${total} documents for good?`);
  await expect(page.locator('.li', { hasText: later.title })).toHaveCount(1);
  await confirm.click();
  await expect(page.locator('.toasts')).toContainText('2 documents deleted for good');
  expect(sent[0].seen).toBeTruthy();
  expect(sent[1].seen).not.toBe(sent[0].seen);
});
