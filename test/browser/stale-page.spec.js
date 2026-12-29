const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openDetails, closeDetails } = require('./support/helpers');
const { clearTrash, pressPutBack } = require('./support/trash');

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
  await openDetails(page);
  await page.getByRole('button', { name: 'History' }).click();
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

  await openDetails(page);
  await expect(page.getByRole('textbox', { name: 'Note' })).toHaveValue('written elsewhere');
  await expect(field).toHaveValue(`${title}, mine`);
  await expect(page.locator('.toasts')).toContainText('What you typed is kept');
  // The title's Retry stands above the paper, behind the sheet.
  await closeDetails(page);
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  await page.reload();
  await expect(field).toHaveValue(`${title}, mine`);
});

async function addTrashed(page, standin) {
  await clearTrash(page, standin);
  const doc = await addDocument(page, standin);
  const res = await page.request.post(`/api/documents/${doc.id}/trash`, { headers: headers(standin) });
  expect(res.ok(), await res.text()).toBe(true);
  return doc;
}

// The passkey always says yes, and the server's answers to the delete are made up, so that it deletes nothing.
// Returns what each delete sent.
async function fakeEmptying(page, answers) {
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
    return route.fulfill(answers[sent.length - 1]);
  });
  return sent;
}

const refusal = { status: 409, json: { error: 'changed', stale: true } };
const listed = async (page) => (await page.request.get('/api/trash')).json();

test('Empty Trash asks again when more has come into the Trash since it was listed', async ({ page, standin, expectError }) => {
  const sent = await fakeEmptying(page, [refusal, { json: { count: 2 } }]);
  await addTrashed(page, standin);
  await page.goto('/#/trash');
  const empty = page.getByRole('button', { name: 'Empty Trash…' });
  await expect(empty).toBeVisible();
  const later = await addTrashed(page, standin);
  const { total } = await listed(page);

  expectError(409, '/api/trash/empty');
  await empty.click();
  const dialog = page.getByRole('dialog');
  const confirm = dialog.getByRole('button', { name: 'Confirm with passkey' });
  await confirm.click();

  await expect(dialog).toContainText('nothing was deleted');
  await expect(dialog.getByRole('heading')).toHaveText(`Delete ${total} papers for good?`);
  await expect(page.locator(`.td-p[data-id="${later.id}"]`)).toHaveCount(1);
  await confirm.click();
  await expect(page.locator('.toasts')).toContainText('2 papers deleted for good');
  expect(sent[0].seen).toBeTruthy();
  expect(sent[1].seen).not.toBe(sent[0].seen);
});

// The newcomer that got it refused has left again, so the page's list is the same as before.
test('a refused Empty Trash says that nothing was deleted when the list has not changed', async ({ page, standin, expectError }) => {
  await fakeEmptying(page, [refusal]);
  await addTrashed(page, standin);
  await page.goto('/#/trash');
  expectError(409, '/api/trash/empty');
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog')).toContainText('nothing was deleted');
});

test('after a paper is put back the page empties by what it now lists', async ({ page, standin }) => {
  const sent = await fakeEmptying(page, [{ json: { count: 1 } }]);
  await addTrashed(page, standin);
  const { id, title } = await addTrashed(page, standin);
  await page.goto('/#/trash');
  const again = page.waitForResponse((res) => new URL(res.url()).pathname === '/api/trash');
  await pressPutBack(page.getByRole('button', { name: `Put back ${title}` }));
  await (await again).finished();
  await expect(page.locator(`.td-p[data-id="${id}"]`)).toHaveCount(0);
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(sent[0].seen).toBe((await listed(page)).seen);
});

test('each tab empties by its own listing, not by what another has listed', async ({ page, context, standin }) => {
  const sent = await fakeEmptying(page, [{ json: { count: 1 } }]);
  await addTrashed(page, standin);
  const first = page.waitForResponse((res) => new URL(res.url()).pathname === '/api/trash');
  await page.goto('/#/trash');
  const { seen } = await (await first).json();
  const empty = page.getByRole('button', { name: 'Empty Trash…' });
  await expect(empty).toBeVisible();
  await addTrashed(page, standin);
  const other = await context.newPage();
  await other.goto('/#/trash');
  await expect(other.getByRole('button', { name: 'Empty Trash…' })).toBeVisible();
  await page.bringToFront();
  await empty.click();
  await page.getByRole('dialog').getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(sent[0].seen).toBe(seen);
});

test('a refused Empty Trash shows the swapped document before it asks again', async ({ page, standin, expectError }) => {
  await fakeEmptying(page, [refusal]);
  const gone = await addTrashed(page, standin);
  await page.goto('/#/trash');
  const row = ({ id }) => page.locator(`.td-p[data-id="${id}"]`);
  await expect(row(gone)).toBeVisible();
  // As many as before, but not the same ones.
  const restored = await page.request.post(`/api/documents/${gone.id}/restore`, { headers: headers(standin) });
  expect(restored.ok(), await restored.text()).toBe(true);
  const came = await addTrashed(page, standin);

  expectError(409, '/api/trash/empty');
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Confirm with passkey' }).click();

  await expect(page.getByRole('dialog')).toContainText('nothing was deleted');
  await expect(row(came)).toHaveCount(1);
  await expect(row(gone)).toHaveCount(0);
});
