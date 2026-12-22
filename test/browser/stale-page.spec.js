const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });

async function change(page, standin, id, data) {
  const res = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data });
  expect(res.ok(), await res.text()).toBe(true);
}

test('a refused Undo shows the document as it is now and says why', async ({ page, standin, expectError }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const field = page.getByRole('textbox', { name: 'Title' });
  await expect(field).toHaveValue(title);
  const { history } = await (await page.request.get(`/api/documents/${id}`)).json();
  await change(page, standin, id, { title: `${title}, theirs` });

  expectError(400, `/api/history/${history.find((entry) => entry.can_undo).id}/undo`);
  await page.getByRole('button', { name: 'Undo' }).first().click();

  await expect(field).toHaveValue(`${title}, theirs`);
  await expect(page.locator('.toasts')).toContainText('changed elsewhere. It now shows the latest');
});

test('a refused save keeps what was typed beside the newer values, to send again', async ({ page, standin, expectError }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const field = page.getByRole('textbox', { name: 'Title' });
  await expect(field).toHaveValue(title);
  await change(page, standin, id, { note: 'written elsewhere' });
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
    ? route.fulfill({ status: 409, json: { error: 'a later change replaced this one' } }) : route.fallback()), { times: 1 });

  expectError(409, `/api/documents/${id}`);
  await field.fill(`${title}, mine`);
  await field.press('Enter');

  await expect(page.getByRole('textbox', { name: 'Note' })).toHaveValue('written elsewhere');
  await expect(field).toHaveValue(`${title}, mine`);
  await expect(page.locator('.toasts')).toContainText('What you typed is kept');
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  await page.reload();
  await expect(field).toHaveValue(`${title}, mine`);
});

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
