// Deleting and putting back from a document's own page, and what it says of the Trash.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openDetails, closeDetails } = require('./support/helpers');
const { addTrashed, grow, sheet } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const inTrash = async (page, id) => Boolean((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash);
const said = (page, text) => page.locator('.toast .msg', { hasText: text });

// Holds every restore until release(), then answers it, failing the ids in `failing`.
async function holdRestores(page, failing = []) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/documents/*/restore', async (route) => {
    await held;
    const id = Number(route.request().url().split('/').at(-2));
    if (failing.includes(id)) await route.fulfill({ status: 500, json: { error: 'Something broke' } });
    else await route.continue();
  });
  return release;
}

// A passkey that always says yes, and a delete that only records that it was asked for.
async function fakePasskey(page) {
  await page.addInitScript(() => {
    const bytes = new ArrayBuffer(1);
    const get = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, authenticatorData: bytes, signature: bytes } });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { get } });
  });
  await page.route('**/api/stepup/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { challenge: 'AAAA' } } } }));
  await page.route('**/api/stepup/finish', (route) => route.fulfill({ json: { token: 't' } }));
  const deletes = [];
  await page.route('**/api/trash/empty', (route) => {
    deletes.push(route.request().url());
    return route.fulfill({ json: { count: 0 } });
  });
  return deletes;
}

// Holds the requests that match until release(), then answers them.
async function holdAnswer(page, url, method, answer) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => {
    if (route.request().method() !== method) return route.fallback();
    await held;
    return route.fulfill(answer);
  });
  return release;
}

// Presses the named button, confirms, and closes the dialog while the delete is still on its way.
async function closeWhileDeleting(page, button) {
  await button.click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog')).toContainText('Deleting…');
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
}

// Presses the named button and confirms, then asks again from the dialog that says the first try got no answer.
async function tryTwice(page, button) {
  await button.click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog').getByRole('alert')).toContainText('may or may not have been deleted');
  await page.getByRole('button', { name: 'Try again' }).click();
}

// The first delete gets no answer; the next is told the document is not there, as gone says whether that is so.
async function loseThenNotFound(page, id, gone) {
  let sent = 0;
  await page.route(`**/api/documents/${id}`, (route) => {
    const method = route.request().method();
    if (method === 'DELETE') return sent++ ? route.fulfill({ status: 404, json: { error: 'not found' } }) : route.abort();
    return gone && sent > 1 ? route.fulfill({ status: 404, json: { error: 'not found' } }) : route.fallback();
  });
}

for (const [action, trashed] of [['Move to Trash', false], ['Restore', true]]) {
  test(`a refused ${action} shows the document as it now is, and keeps what was not saved`, async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    const api = (method, path, data) => page.request.fetch(`/api/documents/${id}${path}`, { method, data, headers: { 'X-Archive': '1', Origin: standin.url } });
    if (trashed) await api('POST', '/trash');
    const path = `/api/documents/${id}/${trashed ? 'restore' : 'trash'}`;
    await page.route(`**${path}`, (route) => route.fulfill({ status: 409, json: { error: 'It changed meanwhile' } }));
    expectError(409, path);
    await page.goto(`/#/doc/${id}`);
    const details = await openDetails(page);
    await expect(page.getByRole('button', { name: 'More actions' })).toBeVisible();
    if (!trashed) {
      await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
      expectError(500, `/api/documents/${id}`);
      await page.getByRole('textbox', { name: 'Note' }).fill('Keep me');
      await page.getByRole('textbox', { name: 'Note' }).blur();
      await expect(details.getByText('Not saved', { exact: true })).toBeVisible();
      // Someone else renames it while the page is open.
      expect((await page.request.patch(`/api/documents/${id}`, { data: { title: 'Renamed elsewhere' }, headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
      await page.getByRole('button', { name: action }).click();
      await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Renamed elsewhere');
      await expect(page.getByRole('textbox', { name: 'Note' })).toHaveValue('Keep me');
    } else {
      await api('POST', '/restore');
      await closeDetails(page);
      await page.getByRole('button', { name: action, exact: true }).first().click();
      await expect(page.getByText('This document is in the Trash.')).toHaveCount(0);
    }
  });
}

// The page's half of two the Trash also has.
test('a second delete from its page says the first one, never answered, went through', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  await loseThenNotFound(page, id, true);
  for (const status of [0, 404, 404]) expectError(status, `/api/documents/${id}`);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await tryTwice(page, page.getByRole('menuitem', { name: 'Delete for good…' }));
  await expect(said(page, 'Already deleted: the first try went through.')).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('a document deleted for good by someone else is said to be gone, asked from its page', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  let gone = false;
  await page.route(`**/api/documents/${id}`, (route) => {
    gone ||= route.request().method() === 'DELETE';
    return gone ? route.fulfill({ status: 404, json: { error: 'not found' } }) : route.fallback();
  });
  // The list no longer has it either.
  await page.route('**/api/trash', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    if (gone) json.documents = json.documents.filter((d) => d.id !== id);
    if (gone && json.total) json.total -= 1;
    await route.fulfill({ response, json });
  });
  for (let i = 0; i < 2; i++) expectError(404, `/api/documents/${id}`);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Delete for good…' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(said(page, 'This document is no longer here')).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page).toHaveURL(/#\/trash$/);
});

test('a delete started on a document holds up one asked for in the Trash', async ({ page, standin }) => {
  const [first, second] = await addTrashed(page, standin, 2);
  await fakePasskey(page);
  const release = await holdAnswer(page, `**/api/documents/${first.id}`, 'DELETE', { status: 204 });
  await page.goto(`/#/doc/${first.id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await closeWhileDeleting(page, page.getByRole('menuitem', { name: 'Delete for good…' }));
  await page.evaluate(() => { location.hash = '#/trash'; });
  const view = await grow(page, second);
  await view.getByRole('button', { name: 'Delete for good…' }).click();
  await expect(said(page, 'Deleting…, one moment')).toBeVisible();
  await expect(sheet(page)).toHaveCount(0);
  release();
});

test('a refused delete closed before it answered shows the document as it now is', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  const release = await holdAnswer(page, `**/api/documents/${id}`, 'DELETE', { status: 409, json: { error: 'It changed meanwhile' } });
  expectError(409, `/api/documents/${id}`);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await closeWhileDeleting(page, page.getByRole('menuitem', { name: 'Delete for good…' }));
  // Someone else restores it while the delete is on its way.
  expect((await page.request.post(`/api/documents/${id}/restore`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
  release();
  await expect(said(page, 'It changed meanwhile')).toBeVisible();
  await expect(page.getByText('This document is in the Trash.')).toHaveCount(0);
});

test('a delete that ends after the person has moved on does not take them back', async ({ page, standin }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'DELETE') return route.fallback();
    await held;
    return route.fulfill({ status: 204 });
  });
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Delete for good…' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog')).toContainText('Deleting…');
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(page.getByRole('dialog')).toHaveCount(0);
  release();
  await expect(page.locator('.toast .msg')).toHaveText('Deleted for good');
  await expect(page).toHaveURL(/#\/activity$/);
});

// One row: nothing wraps and nothing runs off the side. What says the document is in the Trash stands over the bar,
// in a row of its own.
const oneRow = (bar) => bar.evaluate((el) => [el, el.querySelector('.trashed')].every((box) => {
  const controls = [...box.querySelectorAll('a, button, .in-trash')].filter((n) => n.getClientRects().length && (box !== el || !n.closest('.trashed')));
  const middles = controls.map((n) => { const r = n.getBoundingClientRect(); return r.top + r.height / 2; });
  const { left, right } = box.getBoundingClientRect();
  // A bar too narrow for its controls cuts them off without itself leaving the window.
  const inside = controls.every((n) => { const r = n.getBoundingClientRect(); return r.left >= left - 1 && r.right <= right + 1; });
  return inside && left >= 0 && right <= innerWidth && (!middles.length || Math.max(...middles) - Math.min(...middles) < 2);
}));

for (const [width, height] of [[320, 640], [390, 844], [844, 390]]) {
  test(`a trashed document says so in its bar and is restored from there, ${width} wide`, async ({ page, standin, expectError }) => {
    const [{ id }] = await addTrashed(page, standin, 1);
    expectError(404, `/api/documents/${id}/pages/1`);
    await page.setViewportSize({ width, height });
    await page.goto(`/#/doc/${id}`);
    // A phone says it on its tabs, a wider window in the bar.
    const bar = width < 700 ? page.locator('.nav-line') : page.getByRole('toolbar', { name: 'Document' });
    const fits = width < 700 ? () => bar.evaluate((el) => [...el.querySelectorAll('.t, .btn')].every((n) => {
      const r = n.getBoundingClientRect();
      return r.left >= 0 && r.right <= innerWidth && n.scrollWidth <= n.clientWidth + 1;
    })) : () => oneRow(bar);
    await expect(bar.getByText('In Trash')).toBeInViewport();
    expect(await fits()).toBe(true);
    // Other machines draw text wider: there is room for that too.
    await bar.evaluate((el) => el.querySelectorAll('*').forEach((n) => { n.style.letterSpacing = '1px'; }));
    expect(await fits(), 'in wider text').toBe(true);
    await bar.getByRole('button', { name: 'Restore' }).click();
    await expect(bar.getByText('In Trash')).toHaveCount(0);
    await expect(bar.getByRole('button', { name: 'Restore' })).toHaveCount(0);
    expect(await inTrash(page, id)).toBe(false);
  });
}

test('a trashed document reached from the list keeps its bar on one row at 700 wide', async ({ page, standin, expectError }) => {
  await page.setViewportSize({ width: 700, height: 900 });
  await page.goto('/#/library');
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const { id } = documents.find((d) => d.pages === 12 && !d.photo);
  await page.locator('#results .entry').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 2 }), [id, documents.find((d) => d.id !== id).id]);
  await page.evaluate((wanted) => { location.hash = `#/doc/${wanted}`; }, id);
  const bar = page.getByRole('toolbar', { name: 'Document' });
  await expect(page.getByRole('group', { name: 'Documents' })).toBeVisible();
  expectError(0, `${new URL(page.url()).origin}/api/documents/${id}/`);
  const moved = await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(moved.ok(), await moved.text()).toBe(true);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(bar.getByText('In Trash')).toBeVisible();
  expect(await oneRow(bar)).toBe(true);
  await expect(bar.getByRole('status')).toHaveText('Page 1 of 12');
  // The pages can still be turned from the bar.
  await page.keyboard.press('ArrowRight');
  await expect(bar.getByRole('status')).toHaveText('Page 2 of 12');
});

test('a slow Restore shows that it is working, and neither button sends it again', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  const release = await holdRestores(page);
  let sent = 0;
  page.on('request', (r) => { if (r.url().endsWith('/restore')) sent++; });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${id}`);
  const inBar = page.locator('.nav-line').getByRole('button', { name: 'Restore' });
  const inNotice = page.locator('.doc-sheet').getByRole('button', { name: 'Restore' });
  await inBar.click();
  await expect(inBar).toHaveAttribute('aria-busy', 'true');
  await openDetails(page);
  await expect(inNotice).toHaveAttribute('aria-busy', 'true');
  await expect(inNotice).toBeInViewport({ ratio: 1 });
  await inNotice.click({ force: true });
  release();
  await expect(inBar).toHaveCount(0);
  expect(sent).toBe(1);
});

test('a Restore whose answer was lost is said to be done when it is asked for again', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.route(`**/api/documents/${id}/restore`, async (route) => {
    await route.fetch();
    await route.abort();
  }, { times: 1 });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${id}`);
  expectError(0, `${new URL(page.url()).origin}/api/documents/${id}/restore`);
  const inBar = page.locator('.nav-line').getByRole('button', { name: 'Restore' });
  await expect(inBar).toBeVisible();
  // Nor can what became of it be read, until it is asked for again.
  let down = true;
  await page.route(`**/api/documents/${id}`, (route) => (down ? route.abort() : route.fallback()));
  for (let i = 0; i < 4; i++) expectError(0, `${new URL(page.url()).origin}/api/documents/${id}`);
  await inBar.click();
  await expect(page.locator('.toasts')).toContainText('may or may not have been saved');
  await expect(inBar).not.toHaveAttribute('aria-busy', 'true');
  down = false;
  expectError(404, `/api/documents/${id}/restore`);
  await inBar.click();
  await expect(page.locator('.toasts')).toContainText('Restored');
  await expect(inBar).toHaveCount(0);
});

test('Restore on a document deleted meanwhile leaves the page saying it is gone', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${id}`);
  const restore = page.locator('.nav-line').getByRole('button', { name: 'Restore' });
  await expect(restore).toBeVisible();
  // As the server answers once it has been deleted for good.
  await page.route(`**/api/documents/${id}{,/restore}`, (route) => route.fulfill({ status: 404, json: { error: 'Not found' } }));
  expectError(404, `/api/documents/${id}/restore`);
  expectError(404, `/api/documents/${id}`);
  expectError(404, `/api/documents/${id}`);
  const gone = page.getByRole('heading', { name: 'This document isn’t here' });
  await restore.click();
  await expect(gone).toBeVisible();
  // Busy ends after that was drawn, and must not draw over it.
  await page.waitForLoadState('networkidle');
  await expect(gone).toBeVisible();
  await expect(page.getByRole('toolbar', { name: 'Document' })).toHaveCount(0);
});

test('someone who may not restore is told it is in the Trash and offered no Restore', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), actions: ['view'] } });
  });
  await page.goto(`/#/doc/${id}`);
  const bar = page.locator('.nav-line');
  await expect(bar.getByText('In Trash')).toBeVisible();
  await expect(bar.getByRole('button', { name: 'Restore' })).toHaveCount(0);
});
