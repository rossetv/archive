// A document's own page while in the Trash, and throwing it away from there.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openDetails, closeDetails } = require('./support/helpers');
const { addTrashed, addAsked, headers, throwAway, grow, paper, sheet } = require('./support/trash');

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

for (const [action, trashed] of [['Move to Trash', false], ['Put it back', true]]) {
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
  test(`a trashed document says so in its bar and is put back from there, ${width} wide`, async ({ page, standin, expectError }) => {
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
    await bar.getByRole('button', { name: 'Put it back' }).click();
    await expect(bar.getByText('In Trash')).toHaveCount(0);
    await expect(bar.getByRole('button', { name: 'Put it back' })).toHaveCount(0);
    expect(await inTrash(page, id)).toBe(false);
  });
}

test('a trashed document reached from the list keeps its bar on one row at 700 wide', async ({ page, standin, expectError }) => {
  await page.setViewportSize({ width: 700, height: 900 });
  await page.goto('/#/library');
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const { id } = documents.find((d) => d.pages === 12 && !d.photo);
  await page.locator('.l-card').first().waitFor();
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

test('a slow put back shows that it is working, and neither button sends it again', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  const release = await holdRestores(page);
  let sent = 0;
  page.on('request', (r) => { if (r.url().endsWith('/restore')) sent++; });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${id}`);
  const inBar = page.locator('.nav-line').getByRole('button', { name: 'Put it back' });
  const inNotice = page.locator('.doc-sheet').getByRole('button', { name: 'Put it back' });
  await inBar.click();
  await expect(inBar).toHaveAttribute('aria-busy', 'true');
  await openDetails(page);
  await expect(inNotice).toHaveAttribute('aria-busy', 'true');
  await expect(inNotice).toBeInViewport({ ratio: 0.99 });
  await inNotice.click({ force: true });
  release();
  await expect(inBar).toHaveCount(0);
  expect(sent).toBe(1);
});

test('a put back whose answer was lost is said to be done when it is asked for again', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.route(`**/api/documents/${id}/restore`, async (route) => {
    await route.fetch();
    await route.abort();
  }, { times: 1 });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${id}`);
  expectError(0, `${new URL(page.url()).origin}/api/documents/${id}/restore`);
  const inBar = page.locator('.nav-line').getByRole('button', { name: 'Put it back' });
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
  await expect(page.locator('.toasts')).toContainText('is back in');
  await expect(inBar).toHaveCount(0);
});

test('putting back a document deleted meanwhile leaves the page saying it is gone', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${id}`);
  const restore = page.locator('.nav-line').getByRole('button', { name: 'Put it back' });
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

test('someone who may not put back is told it is in the Trash and offered no Put it back', async ({ page, standin, expectError }) => {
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
  await expect(bar.getByRole('button', { name: 'Put it back' })).toHaveCount(0);
});

// What stands at the head of the page for a paper in the Trash: beside it, above it, or behind a phone's sheet.
const head = async (page) => (page.viewportSize().width < 700 ? openDetails(page) : page.locator('.td-kept'));
const answers = (where) => where.getByRole('button', { name: /^(No, put back|Yes, let go)$/ });

for (const [width, height] of [[390, 844], [800, 900], [1440, 900]]) {
  test(`a paper in the Trash says when it goes and is put back from its page, ${width} wide`, async ({ page, standin, expectError }) => {
    const [{ id }] = await addTrashed(page, standin, 1);
    expectError(404, `/api/documents/${id}/pages/1`);
    await page.setViewportSize({ width, height });
    await page.goto(`/#/doc/${id}`);
    const kept = await head(page);
    await expect(kept.getByText(/Goes in 30 days/)).toBeVisible();
    await expect(kept.getByRole('img', { name: /, (\d+ papers?|Empty)$/ })).toBeVisible();
    await expect(answers(kept)).toHaveCount(0);
    await kept.getByRole('button', { name: 'Put it back' }).click();
    await expect(said(page, 'is back in')).toBeVisible();
    await expect(page.locator('.td-kept')).toHaveCount(0);
    // A second Enter lands where it does nothing.
    if (width >= 700) await expect(page.locator('#page')).toBeFocused();
    expect(await inTrash(page, id)).toBe(false);
  });

  test(`Claude's paper is answered from its page, and the yes taken back, ${width} wide`, async ({ page, standin, expectError }) => {
    const [{ id }] = await addAsked(page, standin, 1);
    expectError(404, `/api/documents/${id}/pages/1`);
    await page.setViewportSize({ width, height });
    await page.goto(`/#/doc/${id}`);
    if (width < 700) {
      await page.locator('.nav-line').getByRole('button', { name: /Can this one go\?/ }).click();
      const asks = page.getByRole('dialog', { name: 'Claude asks' });
      await expect(answers(asks)).toHaveCount(2);
      await asks.getByRole('button', { name: 'Yes, let go' }).click();
      await expect(asks).toHaveCount(0);
      await expect(page.locator('.nav-line')).toContainText('In Trash, goes in 30 days');
    } else {
      if (width < 1060) await expect(page.getByRole('toolbar', { name: 'Document' })).toContainText('Can this one go?');
      await expect(page.locator('.td-kept').getByRole('button', { name: 'Put it back' })).toHaveCount(0);
      await page.locator('.td-kept').getByRole('button', { name: 'Yes, let go' }).click();
      await expect(page.locator('.td-kept .td-goes')).toBeFocused();
    }
    await expect(said(page, 'goes on')).toBeVisible();
    const kept = await head(page);
    await kept.getByRole('button', { name: 'Ask again whether this paper can go' }).click();
    await expect(said(page, 'Claude’s question is back')).toBeVisible();
    // Neither answer: a second Enter must not give one.
    if (width >= 700) await expect(page.locator('.td-kept .td-note')).toBeFocused();
    const doc = await (await page.request.get(`/api/documents/${id}`)).json();
    expect(doc.trash.agreed_at).toBeUndefined();
  });
}

test('“No, put back” on the page brings Claude’s paper back', async ({ page, standin, expectError }) => {
  const [{ id }] = await addAsked(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  await page.locator('.td-kept').getByRole('button', { name: 'No, put back' }).click();
  await expect(said(page, 'is back in')).toBeVisible();
  await expect(page.locator('.td-kept')).toHaveCount(0);
  expect(await inTrash(page, id)).toBe(false);
});

test('someone who may only throw away answers Claude on the page, and is not sent to the Trash', async ({ page, standin, expectError }) => {
  const [{ id }] = await addAsked(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => !['restore', 'empty_trash'].includes(p)) } });
  });
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: { ...json, actions: json.actions.filter((a) => !['restore', 'delete_forever'].includes(a)) } });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  const kept = page.locator('.td-kept');
  await expect(answers(kept)).toHaveCount(1);
  await expect(page.getByRole('link', { name: 'Trash' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'More actions' })).toHaveCount(0);
  await kept.getByRole('button', { name: 'Yes, let go' }).click();
  await expect(kept.getByRole('button', { name: 'Ask again whether this paper can go' })).toBeVisible();
});

test('an “Ask again” that comes after the paper is gone says so', async ({ page, standin, expectError }) => {
  const [{ id }] = await addAsked(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  expect((await page.request.post('/api/trash/agree', { data: { ids: [id] }, headers: headers(standin) })).ok()).toBe(true);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  const again = page.locator('.td-kept').getByRole('button', { name: 'Ask again whether this paper can go' });
  await expect(again).toBeVisible();
  // Deleted for good meanwhile.
  await page.route('**/api/trash/ask-again', (route) => route.fulfill({ json: { ids: [] } }));
  await page.route(`**/api/documents/${id}`, (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  // Asked once for the message, once for the page.
  expectError(404, `/api/documents/${id}`);
  expectError(404, `/api/documents/${id}`);
  await again.click();
  await expect(said(page, 'was no longer in the Trash')).toBeVisible();
  await expect(said(page, 'Claude’s question is back')).toHaveCount(0);
});

test('the way back leads to the paper in the Trash only from the document opened there', async ({ page, standin, expectError }) => {
  const [first, second] = await addTrashed(page, standin, 2);
  for (const { id } of [first, second]) expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 1440, height: 900 });
  const back = page.locator('.along a.back');
  await page.goto('/#/trash');
  await (await grow(page, first)).getByRole('button', { name: 'Open' }).click();
  await expect(back).toHaveAttribute('href', `#/trash?paper=${first.id}`);
  await page.goto('/#/library');
  await page.goto(`/#/doc/${second.id}`);
  await expect(back).toHaveAttribute('href', '#/trash');
});

test('a put back leaves the keyboard where the person has gone meanwhile', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  const release = await holdRestores(page);
  await page.locator('.td-kept').getByRole('button', { name: 'Put it back' }).click();
  await page.getByRole('button', { name: /^Account/ }).click();
  const chosen = page.getByRole('menu').locator(':focus');
  await expect(chosen).toHaveCount(1);
  release();
  await expect(said(page, 'is back in')).toBeVisible();
  await expect(page.locator('.td-kept')).toHaveCount(0);
  await expect(chosen).toHaveCount(1);
});

for (const [width, height] of [[390, 844], [1440, 900]]) {
  test(`a put back is told without waiting for the folder's papers, ${width} wide`, async ({ page, standin }) => {
    await page.setViewportSize({ width, height });
    // One with pictures, which would fly.
    const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
    const { id } = documents.find((d) => d.pages === 12 && !d.photo);
    await throwAway(page, standin, [id]);
    const release = await holdAnswer(page, '**/api/facets', 'GET', { json: { collection: [] } });
    await page.goto(`/#/doc/${id}`);
    await (width < 700 ? page.locator('.nav-line') : page.locator('.td-kept')).getByRole('button', { name: 'Put it back' }).click();
    await expect(said(page, 'is back in')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Put it back' })).toHaveCount(0);
    release();
  });
}

for (const [who, lacking, answered] of [
  ['neither put back nor throw away is offered no Answer', ['restore', 'trash'], false],
  ['only throw away is led by Answer to the note', ['restore', 'empty_trash'], true],
]) {
  test(`someone who may ${who} in the bar`, async ({ page, standin, expectError }) => {
    const [{ id }] = await addAsked(page, standin, 1);
    expectError(404, `/api/documents/${id}/pages/1`);
    await page.route('**/api/me', async (route) => {
      const response = await route.fetch();
      const me = await response.json();
      await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => !lacking.includes(p)) } });
    });
    await page.setViewportSize({ width: 900, height: 900 });
    await page.goto(`/#/doc/${id}`);
    const bar = page.getByRole('toolbar', { name: 'Document' });
    await expect(bar).toContainText('Can this one go?');
    const answer = bar.getByRole('button', { name: 'Answer' });
    if (!answered) {
      await expect(answer).toHaveCount(0);
      // A phone's line still opens the sheet, which says who decides.
      await page.setViewportSize({ width: 390, height: 844 });
      const line = page.locator('.nav-line').getByRole('button', { name: /Can this one go\?/ });
      await expect(line).toBeVisible();
      await expect(line).not.toContainText('Answer');
      await line.click();
      await expect(page.getByRole('dialog', { name: 'Claude asks' })).toContainText('has to answer');
      return;
    }
    await answer.click();
    await expect(answers(page.locator('.td-kept'))).toBeFocused();
  });
}

test('throwing away from the page says until when, and the Undo turns it into the way back', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  const until = new Date(Date.now() + 30 * 86_400_000).toLocaleDateString('en-GB', { day: 'numeric', month: 'long' });
  await expect(said(page, `“${title}” is in the Trash until ${until}`)).toBeVisible();
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(said(page, `“${title}” is back in `)).toBeVisible();
  await expect(page.locator('.toast').getByRole('button', { name: 'Open' })).toBeVisible();
  expect(await inTrash(page, id)).toBe(false);
});

for (const grown of [false, true]) {
  test(`an Undo pressed in the Trash takes the paper off it${grown ? ', also while it is grown' : ''}`, async ({ page, standin }) => {
    const [other] = await addTrashed(page, standin, 1);
    const doc = await addDocument(page, standin);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/#/doc/${doc.id}`);
    await openDetails(page);
    await page.getByRole('button', { name: 'Move to Trash' }).click();
    await expect(said(page, 'is in the Trash until')).toBeVisible();
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Trash' }).click();
    await expect(paper(page, doc.id)).toBeVisible();
    if (grown) await grow(page, doc);
    await page.keyboard.press('Control+z');
    await expect(said(page, 'is back in')).toBeVisible();
    await expect(paper(page, doc.id)).toHaveCount(0);
    await expect(paper(page, other.id)).toBeVisible();
    await expect(page.locator('.td-head').getByRole('status')).toHaveText('1 paper');
    await expect(page).toHaveURL(/#\/trash$/);
  });
}

test('a put back that ends once the person is in the Trash takes the paper off it', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  const release = await holdRestores(page);
  await page.locator('.td-kept').getByRole('button', { name: 'Put it back' }).click();
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(paper(page, id)).toBeVisible();
  release();
  await expect(said(page, 'is back in')).toBeVisible();
  await expect(paper(page, id)).toHaveCount(0);
});

// Which folders a paper put back goes into, noted as it does: each is gone again at once.
const watchFlights = (page) => page.evaluate(() => {
  window.took = [];
  new MutationObserver((all) => all.flatMap((m) => [...m.addedNodes]).forEach((n) => {
    if (n.matches?.('.td-flyer')) window.took.push(n.closest('.td-rise') ? 'risen' : 'own');
  })).observe(document.body, { childList: true, subtree: true });
});
const flownInto = async (page) => [...new Set(await page.evaluate(() => window.took))];
// What flies is the page's picture, so there is no flight before it is drawn.
const pictured = (page) => expect.poll(() => page.locator('.reader img').first().evaluate((img) => img.naturalWidth)).toBeGreaterThan(0);

test('a paper put back flies to its folder though the folder has not been read yet', async ({ page, standin }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(/\/api\/(facets|documents\?collection)/, async (route) => {
    await held;
    await route.continue();
  });
  await page.goto(`/#/doc/${id}`);
  await pictured(page);
  await watchFlights(page);
  await page.getByRole('button', { name: 'Put it back' }).filter({ visible: true }).click();
  await expect(said(page, 'is back in')).toBeVisible();
  expect(await flownInto(page)).toEqual(['risen']);
  release();
});

for (const scrolled of [false, true]) {
  test(`a paper put back flies to ${scrolled ? 'a folder that rises, where its own is scrolled away' : 'its own folder, where that is in view'}`, async ({ page, standin }) => {
    await page.setViewportSize({ width: 900, height: 900 });
    const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
    const { id } = documents.find((d) => d.pages === 12 && !d.photo);
    await throwAway(page, standin, [id]);
    await page.goto(`/#/doc/${id}`);
    const folder = page.locator('.td-kept .td-fold');
    await expect(folder).toBeInViewport({ ratio: 0.99 });
    await pictured(page);
    if (scrolled) {
      await page.locator('.reader img').first().evaluate((el) => el.scrollIntoView({ block: 'end' }));
      await expect(folder).not.toBeInViewport();
    }
    await watchFlights(page);
    await page.getByRole('toolbar', { name: 'Document' }).getByRole('button', { name: 'Put it back' }).click();
    await expect(said(page, 'is back in')).toBeVisible();
    expect(await flownInto(page)).toEqual([scrolled ? 'risen' : 'own']);
  });
}

const current = (page, name) => expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name })).toHaveAttribute('aria-current', 'page');

test('the bar lights Trash while the open document lies there, and Library once it is out', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  await current(page, 'Trash');
  await page.locator('.td-kept').getByRole('button', { name: 'Put it back' }).click();
  await current(page, 'Library');
  // Thrown away elsewhere, with the page still open.
  await throwAway(page, standin, [id]);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await current(page, 'Trash');
  // A phone's bar has no Trash to light.
  await page.setViewportSize({ width: 390, height: 844 });
  await current(page, 'Library');
});

// Someone who may throw papers away and nothing else in the Trash: they may not read its list.
async function onlyThrows(page, id) {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => !['restore', 'empty_trash'].includes(p)) } });
  });
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: { ...json, actions: json.actions.filter((a) => !['restore', 'delete_forever'].includes(a)) } });
  });
  await page.route('**/api/trash', (route) => route.fulfill({ status: 403, json: { error: 'your groups do not let you' } }));
}

// Claude's paper, open on its page before such a person.
async function askedPage(page, standin, expectError, { agreed = false } = {}) {
  const [doc] = await addAsked(page, standin, 1);
  expectError(404, `/api/documents/${doc.id}/pages/1`);
  if (agreed) expect((await page.request.post('/api/trash/agree', { data: { ids: [doc.id] }, headers: headers(standin) })).ok()).toBe(true);
  await onlyThrows(page, doc.id);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${doc.id}`);
  const kept = page.locator('.td-kept');
  const name = agreed ? 'Ask again whether this paper can go' : 'Yes, let go';
  const button = kept.getByRole('button', { name });
  await expect(button).toBeVisible();
  return { ...doc, button, origin: new URL(page.url()).origin };
}

// The server never gets it, or does and its answer is lost.
const lose = (page, path, { done = false } = {}) => page.route(`**${path}`, async (route) => {
  if (done) await route.fetch();
  await route.abort();
});
// From here on the paper cannot be read: once for the message, once for the page.
async function paperAway(page, expectError, { id, origin }) {
  await page.route(`**/api/documents/${id}`, (route) => route.abort());
  expectError(0, `${origin}/api/documents/${id}`);
  expectError(0, `${origin}/api/documents/${id}`);
}
// Deleted for good by someone else.
async function paperGone(page, expectError, { id }) {
  await page.route(`**/api/documents/${id}`, (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  expectError(404, `/api/documents/${id}`);
  expectError(404, `/api/documents/${id}`);
}
const only = (page) => page.locator('.toast .msg');
const monthOn = () => new Date(Date.now() + 30 * 86_400_000).toLocaleDateString('en-GB', { day: 'numeric', month: 'long' });

test('a lost yes that counted says when the paper goes', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError);
  await lose(page, '/api/trash/agree', { done: true });
  expectError(0, '/api/trash/agree');
  await doc.button.click();
  await expect(only(page)).toHaveText(`“${doc.title}” goes on ${monthOn()}`);
});

test('a lost yes that did not count says the question still stands', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError);
  await lose(page, '/api/trash/agree');
  expectError(0, '/api/trash/agree');
  await doc.button.click();
  await expect(only(page)).toHaveText('No answer came back. Claude’s question still stands.');
});

test('a lost yes with the paper out of reach claims nothing', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError);
  await lose(page, '/api/trash/agree', { done: true });
  expectError(0, '/api/trash/agree');
  await paperAway(page, expectError, doc);
  await doc.button.click();
  await expect(only(page)).toHaveText('No answer came back, so your yes may or may not have counted.');
});

test('a lost yes to a paper somebody else has put back says it is out of the Trash', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError);
  expect((await page.request.post(`/api/documents/${doc.id}/restore`, { headers: headers(standin) })).ok()).toBe(true);
  await lose(page, '/api/trash/agree');
  expectError(0, '/api/trash/agree');
  await doc.button.click();
  await expect(only(page)).toHaveText(/^“.+” was no longer in the Trash$/);
});

for (const [when, done, words] of [
  ['that counted says the question is back', true, /^Claude’s question is back$/],
  ['that did not count says the paper still goes', false, /^No answer came back\. It still goes on \d+ \w+\.$/],
]) {
  test(`a lost “Ask again” ${when}`, async ({ page, standin, expectError }) => {
    const doc = await askedPage(page, standin, expectError, { agreed: true });
    await lose(page, '/api/trash/ask-again', { done });
    expectError(0, '/api/trash/ask-again');
    await doc.button.click();
    await expect(only(page)).toHaveText(words);
  });
}

test('a lost Undo of a yes, with the paper out of reach, warns that it may still go', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError);
  await doc.button.click();
  await expect(said(page, 'goes on')).toBeVisible();
  await lose(page, '/api/trash/ask-again');
  expectError(0, '/api/trash/ask-again');
  await paperAway(page, expectError, doc);
  await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
  await expect(said(page, 'No answer came back, so the paper may still go.')).toBeVisible();
});

test('an “Ask again” of a paper deleted meanwhile says it is gone', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError, { agreed: true });
  await page.route('**/api/trash/ask-again', (route) => route.fulfill({ json: { ids: [] } }));
  await paperGone(page, expectError, doc);
  await doc.button.click();
  await expect(only(page)).toHaveText(/^“.+” was no longer in the Trash$/);
});

test('an “Ask again” somebody else made first says the question is back', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError, { agreed: true });
  expect((await page.request.post('/api/trash/ask-again', { data: { ids: [doc.id] }, headers: headers(standin) })).ok()).toBe(true);
  await doc.button.click();
  await expect(only(page)).toHaveText('Claude’s question is back');
});

test('an “Ask again” answered with nothing, the paper out of reach, does not say no answer came', async ({ page, standin, expectError }) => {
  const doc = await askedPage(page, standin, expectError, { agreed: true });
  await page.route('**/api/trash/ask-again', (route) => route.fulfill({ json: { ids: [] } }));
  await paperAway(page, expectError, doc);
  await doc.button.click();
  await expect(only(page)).toHaveText('1 was already decided on.');
});

test('a second Enter after a yes by keyboard does not take it back', async ({ page, standin, expectError }) => {
  const [{ id }] = await addAsked(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  const kept = page.locator('.td-kept');
  await kept.getByRole('button', { name: 'Yes, let go' }).press('Enter');
  await expect(kept.locator('.td-goes')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(kept.getByRole('button', { name: 'Ask again whether this paper can go' })).toBeVisible();
  const doc = await (await page.request.get(`/api/documents/${id}`)).json();
  expect(doc.in_trash).toBe(true);
  expect(doc.trash.agreed_at).toBeTruthy();
});

test('a paper of a hidden collection put back from its page is back in its collection', async ({ page, standin, expectError }) => {
  const [{ id }] = await addTrashed(page, standin, 1);
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), collection: { id: 0, name: 'another collection' } } });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${id}`);
  await page.locator('.td-kept').getByRole('button', { name: 'Put it back' }).click();
  await expect(said(page, 'is back in')).toContainText('is back in its collection');
});
