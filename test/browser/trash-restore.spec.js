const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, openPage, openDetails, SOON } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

async function addTrashed(page, standin, count) {
  const docs = [];
  for (let i = 0; i < count; i++) {
    const doc = await addDocument(page, standin);
    const moved = await page.request.post(`/api/documents/${doc.id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } });
    expect(moved.ok(), await moved.text()).toBe(true);
    docs.push(doc);
  }
  return docs;
}

const quiet = (page) => page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done, 100)))));

const inTrash = async (page, id) => Boolean((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash);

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

test('Restore selected works again after it has been used', async ({ page, standin }) => {
  const [one, two] = await addTrashed(page, standin, 2);
  await page.goto('/#/trash');
  for (const { id, title } of [one, two]) {
    await page.getByRole('checkbox', { name: `Select ${title}` }).click();
    await page.getByRole('button', { name: 'Restore 1 selected' }).click();
    await expect(page.locator('.li', { hasText: title })).toHaveCount(0);
    expect(await inTrash(page, id)).toBe(false);
  }
});

test('a failed Restore can be pressed again and has its icon back', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  await page.route(`**/api/documents/${id}/restore`, (route) => route.fulfill({ status: 500, json: { error: 'Something broke' } }), { times: 1 });
  expectError(500, `/api/documents/${id}/restore`);
  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  const restore = row.getByRole('button', { name: 'Restore' });
  await restore.click();
  await expect(page.locator('.toast .msg')).toContainText('Something broke');
  await expect(restore).not.toHaveAttribute('aria-busy');
  await expect(restore.locator('.i')).toBeVisible();
  await restore.click();
  await expect(row).toHaveCount(0);
});

test('Empty Trash waits for a running restore, also after leaving and coming back', async ({ page, standin }) => {
  const [{ title }] = await addTrashed(page, standin, 2);
  const release = await holdRestores(page);
  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  // It keeps its name: the row says what is happening, and nothing is being emptied.
  const empty = page.getByRole('button', { name: 'Empty Trash…' });
  await row.getByRole('button', { name: 'Restore' }).click();
  await expect(empty).toBeDisabled();
  await expect(row.getByText('Restoring…')).toBeVisible();
  await noSidewaysScroll(page);
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(row).toHaveCount(0);
  await openPage(page, 'Trash');
  await expect(row.getByRole('button', { name: 'Restore' })).toHaveAttribute('aria-busy', 'true');
  await expect(empty).toBeDisabled();
  await expect(row.getByText('Restoring…')).toBeVisible();
  release();
  await expect(row).toHaveCount(0);
  await expect(empty).toBeEnabled();
});

test('a restore that fails after coming back leaves its row ready to press', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  const release = await holdRestores(page, [id]);
  expectError(500, `/api/documents/${id}/restore`);
  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  const restore = row.getByRole('button', { name: 'Restore' });
  await restore.click();
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(row).toHaveCount(0);
  await openPage(page, 'Trash');
  await expect(restore).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(page.locator('.toasts')).toContainText('Something broke');
  await expect(restore).not.toHaveAttribute('aria-busy');
  await expect(restore).not.toHaveAttribute('aria-disabled');
});

test('no delete is sent for a restore that started while the passkey was asked', async ({ page, standin }) => {
  const [{ title }] = await addTrashed(page, standin, 1);
  const deletes = await fakePasskey(page);
  const release = await holdRestores(page);
  await page.goto('/#/trash');
  const restore = page.locator('.li', { hasText: title }).locator('.restore');
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  // The dialog covers the row, so the press is made from inside the page.
  await restore.dispatchEvent('click');
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.getByRole('dialog').getByRole('alert')).toHaveText('Restoring…, one moment');
  expect(deletes).toEqual([]);
  release();
});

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

const said = (page, text) => page.locator('.toast .msg', { hasText: text });

for (const [name, answer, told] of [
  ['done', { status: 204 }, 'Deleted for good'],
  ['refused', { status: 500, json: { error: 'The disk is full' } }, 'The disk is full'],
]) {
  test(`a delete ${name} after its dialog was closed is still told`, async ({ page, standin, expectError }) => {
    const [{ id, title }] = await addTrashed(page, standin, 1);
    await fakePasskey(page);
    const release = await holdAnswer(page, `**/api/documents/${id}`, 'DELETE', answer);
    if (answer.status === 500) expectError(500, `/api/documents/${id}`);
    await page.goto('/#/trash');
    const button = page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' });
    await closeWhileDeleting(page, button);
    await button.click();
    await expect(said(page, 'Deleting…, one moment')).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(0);
    // The list is read again, so what has arrived meanwhile shows.
    const [late] = answer.status === 500 ? await addTrashed(page, standin, 1) : [];
    release();
    await expect(said(page, told)).toBeVisible();
    if (late) await expect(page.locator('.li', { hasText: late.title })).toBeVisible();
  });
}

for (const [name, answer, told] of [
  ['a delete', { status: 204 }, 'Deleted for good'],
  ['emptying', { json: { count: 1 } }, '1 document deleted for good'],
]) {
  test(`${name} that ends after the Trash was left is still told`, async ({ page, standin }) => {
    const [{ id, title }] = await addTrashed(page, standin, 1);
    await fakePasskey(page);
    const all = name === 'emptying';
    const release = await holdAnswer(page, all ? '**/api/trash/empty' : `**/api/documents/${id}`, all ? 'POST' : 'DELETE', answer);
    await page.goto('/#/trash');
    await closeWhileDeleting(page, all ? page.getByRole('button', { name: 'Empty Trash…' })
      : page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' }));
    await page.evaluate(() => { location.hash = '#/activity'; });
    await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
    release();
    await expect(said(page, told)).toBeVisible();
    await expect(page).toHaveURL(/#\/activity$/);
  });
}

test('a Trash that changed under an emptying nobody waits for is told, and not asked about again', async ({ page, standin, expectError }) => {
  await addTrashed(page, standin, 1);
  await fakePasskey(page);
  const release = await holdAnswer(page, '**/api/trash/empty', 'POST', { status: 409, json: { error: 'The Trash changed', stale: true } });
  expectError(409, '/api/trash/empty');
  await page.goto('/#/trash');
  await closeWhileDeleting(page, page.getByRole('button', { name: 'Empty Trash…' }));
  const read = page.waitForResponse('**/api/trash');
  release();
  await expect(said(page, 'nothing was deleted')).toBeVisible();
  await read;
  await quiet(page);
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

for (const [name, answer] of [['refused', { status: 500, json: { error: 'The disk is full' } }], ['unanswered', null]]) {
  test(`an emptying ${name} after its dialog was closed leaves no row that is gone`, async ({ page, standin, expectError }) => {
    const [gone] = await addTrashed(page, standin, 2);
    await fakePasskey(page);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/trash/empty', async (route) => {
      await held;
      return answer ? route.fulfill(answer) : route.abort();
    });
    expectError(answer ? 500 : 0, '/api/trash/empty');
    await page.goto('/#/trash');
    await closeWhileDeleting(page, page.getByRole('button', { name: 'Empty Trash…' }));
    // One row leaves the Trash meanwhile, as it would had the server got part of the way.
    expect((await page.request.post(`/api/documents/${gone.id}/restore`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    release();
    await expect(said(page, answer ? 'The disk is full' : 'may or may not have been deleted')).toBeVisible();
    await expect(page.locator('.li', { hasText: gone.title })).toHaveCount(0);
  });
}

test('a delete that is never answered is given up, said to be in doubt and not sent again', async ({ page, standin, expectError }) => {
  await page.clock.install();
  // The browser's own time limit does not follow the test's clock.
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
  const [hung, other] = await addTrashed(page, standin, 2);
  await fakePasskey(page);
  let sent = 0;
  await page.route(`**/api/documents/${hung.id}`, (route) => {
    if (route.request().method() !== 'DELETE') return route.fallback();
    sent++;
  });
  expectError(0, `/api/documents/${hung.id}`);
  await page.goto('/#/trash');
  const press = (title) => page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' });
  await closeWhileDeleting(page, press(hung.title));
  const read = page.waitForResponse('**/api/trash');
  await page.clock.runFor(61_000);
  await expect(said(page, 'may or may not have been deleted')).toBeVisible();
  await read;
  await press(other.title).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(sent).toBe(1);
});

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

for (const from of ['the Trash', 'its page']) {
  test(`a second delete from ${from} says the first one, never answered, went through`, async ({ page, standin, expectError }) => {
    const [{ id, title }] = await addTrashed(page, standin, 1);
    await fakePasskey(page);
    await loseThenNotFound(page, id, true);
    for (const status of [0, 404, 404]) expectError(status, `/api/documents/${id}`);
    if (from === 'its page') {
      await page.goto(`/#/doc/${id}`);
      await openDetails(page);
      await page.getByRole('button', { name: 'More actions' }).click();
      await tryTwice(page, page.getByRole('menuitem', { name: 'Delete for good…' }));
    } else {
      await page.goto('/#/trash');
      await tryTwice(page, page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' }));
    }
    await expect(said(page, 'Already deleted: the first try went through.')).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(0);
  });
}

test('a second delete of a document restored meanwhile does not claim the first went through', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  await loseThenNotFound(page, id, false);
  for (const status of [0, 404]) expectError(status, `/api/documents/${id}`);
  await page.goto('/#/trash');
  await tryTwice(page, page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' }));
  await expect(page.getByRole('dialog').getByRole('alert')).toHaveText('Not found');
});

for (const from of ['the Trash', 'its page']) {
  test(`a document deleted for good by someone else is said to be gone, asked from ${from}`, async ({ page, standin, expectError }) => {
    const [{ id, title }] = await addTrashed(page, standin, 1);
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
    const row = page.locator('.li', { hasText: title });
    if (from === 'its page') {
      await page.goto(`/#/doc/${id}`);
      await openDetails(page);
      await page.getByRole('button', { name: 'More actions' }).click();
      await page.getByRole('menuitem', { name: 'Delete for good…' }).click();
    } else {
      await page.goto('/#/trash');
      await row.getByRole('button', { name: 'Delete for good…' }).click();
    }
    await page.getByRole('button', { name: 'Confirm with passkey' }).click();
    await expect(said(page, 'This document is no longer here')).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await expect(page).toHaveURL(/#\/trash$/);
    if (from === 'the Trash') await expect(row).toHaveCount(0);
  });
}

for (const [name, second, check] of [
  ['finds nothing left, however that came about', { json: { count: 0 } }, (page) => expect(said(page, 'The Trash is empty now')).toBeVisible()],
  ['says it may have gone through, with more there now', { status: 409, json: { error: 'The Trash changed', stale: true } },
    (page) => expect(page.getByRole('dialog')).toContainText('nothing more was deleted')],
]) {
  test(`a second emptying, the first never answered, ${name}`, async ({ page, standin, expectError }) => {
    await addTrashed(page, standin, 1);
    await fakePasskey(page);
    let sent = 0;
    await page.route('**/api/trash/empty', (route) => (sent++ ? route.fulfill(second) : route.abort()));
    expectError(0, '/api/trash/empty');
    if (second.status) expectError(second.status, '/api/trash/empty');
    await page.goto('/#/trash');
    await tryTwice(page, page.getByRole('button', { name: 'Empty Trash…' }));
    await check(page);
  });
}

for (const status of [502, 503, 504]) {
  test(`a delete a gateway answers ${status} is said to be in doubt`, async ({ page, standin, expectError }) => {
    const [{ id, title }] = await addTrashed(page, standin, 1);
    await fakePasskey(page);
    await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'DELETE'
      ? route.fulfill({ status, contentType: 'text/html', body: '<h1>Bad gateway</h1>' }) : route.fallback()));
    expectError(status, `/api/documents/${id}`);
    await page.goto('/#/trash');
    await page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' }).click();
    await page.getByRole('button', { name: 'Confirm with passkey' }).click();
    await expect(page.getByRole('dialog').getByRole('alert')).toContainText('may or may not have been deleted');
  });
}

test('a delete started on a document holds up one asked for in the Trash', async ({ page, standin }) => {
  const [first, second] = await addTrashed(page, standin, 2);
  await fakePasskey(page);
  const release = await holdAnswer(page, `**/api/documents/${first.id}`, 'DELETE', { status: 204 });
  await page.goto(`/#/doc/${first.id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await closeWhileDeleting(page, page.getByRole('menuitem', { name: 'Delete for good…' }));
  await page.evaluate(() => { location.hash = '#/trash'; });
  await page.locator('.li', { hasText: second.title }).getByRole('button', { name: 'Delete for good…' }).click();
  await expect(said(page, 'Deleting…, one moment')).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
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

test('failures of a restore are told after leaving the Trash', async ({ page, standin, expectError }) => {
  const docs = await addTrashed(page, standin, 2);
  const release = await holdRestores(page, [docs[1].id]);
  expectError(500, `/api/documents/${docs[1].id}/restore`);
  await page.goto('/#/trash');
  for (const { title } of docs) await page.getByRole('checkbox', { name: `Select ${title}` }).click();
  await page.getByRole('button', { name: 'Restore 2 selected' }).click();
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(page.getByRole('heading', { name: 'Trash' })).toHaveCount(0);
  release();
  await expect(page.locator('.toasts')).toContainText('Restored 1 of 2. Something broke');
});

test('two queued presses on a delete open one dialog', async ({ page, standin }) => {
  const [{ title }] = await addTrashed(page, standin, 1);
  await page.goto('/#/trash');
  const sheets = page.locator('.sheet-layer');
  const twice = (button) => button.evaluate((b) => {
    b.click();
    b.click();
    return document.querySelectorAll('.sheet-layer').length;
  });
  for (const button of [
    page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' }),
    page.getByRole('button', { name: 'Empty Trash…' }),
  ]) {
    expect(await twice(button)).toBe(1);
    await page.getByRole('button', { name: 'Close' }).click();
    await expect(sheets).toHaveCount(0);
  }
});

test('a double tap on Restore asks once', async ({ page, standin }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  let asked = 0;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/restore`, async (route) => {
    asked++;
    await held;
    await route.continue();
  });

  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  await row.getByRole('button', { name: 'Restore' }).dblclick();
  await expect(row.getByRole('button', { name: 'Restore' })).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(row).toHaveCount(0);
  expect(asked).toBe(1);
});

test('the Trash filter takes a plain apostrophe for a curly one', async ({ page, standin }) => {
  const [{ id }] = await addTrashed(page, standin, 2);
  const post = (path) => page.request.post(`/api/documents/${id}${path}`, { headers: { 'X-Archive': '1', Origin: standin.url } });
  await post('/restore');
  expect((await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { title: 'Robin’s letter' } })).ok()).toBe(true);
  await post('/trash');
  await page.goto('/#/trash');
  await page.getByRole('searchbox', { name: 'Filter the Trash' }).fill("robin's");
  await expect(page.locator('.trash-list .li')).toHaveCount(1);
});

test('documents in the Trash are found by name and restored together', async ({ page, standin }) => {
  const [one, two, kept] = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  const rows = page.locator('.trash-list .li');
  const filter = page.getByRole('searchbox', { name: 'Filter the Trash' });

  await filter.fill(one.title.replace('Own', 'ówn'));
  await expect(rows).toHaveCount(1);
  await noSidewaysScroll(page);
  await page.getByRole('checkbox', { name: `Select ${one.title}` }).click();
  await filter.fill(two.title);
  await page.getByRole('checkbox', { name: `Select ${two.title}` }).click();
  await filter.fill(kept.title);
  await page.getByRole('button', { name: 'Restore 2 selected (2 hidden)' }).click();
  await expect(page.locator('.toast .msg')).toContainText('Restored 2 documents');

  await filter.fill('');
  await expect(page.locator('.li', { hasText: kept.title })).toBeVisible();
  await expect(page.locator('.li', { hasText: one.title })).toHaveCount(0);
  await expect(page.locator('.li', { hasText: two.title })).toHaveCount(0);
  expect(await inTrash(page, one.id)).toBe(false);
  expect(await inTrash(page, two.id)).toBe(false);
  expect(await inTrash(page, kept.id)).toBe(true);
});

test('a row in the Trash opens its document', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  // Page images of a trashed document may be refused.
  expectError(404, `/api/documents/${id}/pages/1`);
  await page.goto('/#/trash');
  await page.getByRole('link', { name: title }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await expect(page.getByText(title).first()).toBeVisible();
});

test('an empty Trash says so once', async ({ page }) => {
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents: [] } }));
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { name: 'Trash is empty' })).toBeVisible();
  await expect(page.getByText(/30 days/)).toHaveCount(1);
  await expect(page.getByText('Empty', { exact: true })).toHaveCount(0);
});

test('restoring several names the one that had already left the Trash', async ({ page, standin, expectError }) => {
  const docs = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  for (const { title } of docs) await page.getByRole('checkbox', { name: `Select ${title}` }).click();
  await page.request.post(`/api/documents/${docs[1].id}/restore`, { headers: { 'X-Archive': '1', Origin: standin.url } });
  expectError(404, `/api/documents/${docs[1].id}/restore`);
  await page.getByRole('button', { name: 'Restore 3 selected' }).click();
  await expect(page.locator('.toast .msg')).toHaveText(`Restored 2 documents. “${docs[1].title}” was no longer in the Trash.`);
});

test('a filter over a Trash too full to list says it searched only part', async ({ page, standin }) => {
  await addTrashed(page, standin, 1);
  await page.route('**/api/trash', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), total: 1500 } });
  });
  await page.goto('/#/trash');
  await page.getByRole('searchbox', { name: 'Filter the Trash' }).fill('nothing like it');
  await expect(page.locator('.trash-none')).toContainText(/Only the newest \d+ were searched/);
});

test('Restore selected shows only once something is ticked', async ({ page, standin }) => {
  const [{ title }] = await addTrashed(page, standin, 1);
  await page.goto('/#/trash');
  const button = page.locator('.trash-bar button.btn');
  await expect(button).toBeHidden();
  await page.getByRole('checkbox', { name: `Select ${title}` }).click();
  await expect(button).toBeVisible();
  await page.getByRole('checkbox', { name: `Select ${title}` }).click();
  await expect(button).toBeHidden();
});

test('the message about one restored document opens it, and about several offers nothing', async ({ page, standin }) => {
  const [one, two, three] = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  await page.locator('.li', { hasText: one.title }).getByRole('button', { name: 'Restore' }).click();
  await page.locator('.toast').getByRole('button', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${one.id}$`));
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(one.title);

  await page.goto('/#/trash');
  for (const { title } of [two, three]) await page.getByRole('checkbox', { name: `Select ${title}` }).click();
  await page.getByRole('button', { name: 'Restore 2 selected' }).click();
  const said = page.locator('.toast:not(.leaving)', { hasText: 'Restored 2 documents' });
  await expect(said).toBeVisible();
  await expect(said.getByRole('button')).toHaveCount(0, SOON);
});

test('a long name with no spaces wraps inside the question about deleting it for good', async ({ page, standin }) => {
  await addTrashed(page, standin, 1);
  const name = 'scan_'.repeat(8) + 'abcdefghij'.repeat(12);
  await page.route('**/api/trash', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, documents: [{ ...body.documents[0], title: name }] } });
  });
  await page.goto('/#/trash');
  await page.getByRole('button', { name: 'Delete for good…' }).click();
  const said = page.getByRole('dialog').locator('.callout > div');
  for (const [width, height] of [[390, 844], [844, 390], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    expect(await said.evaluate((el) => el.getBoundingClientRect().right <= el.parentElement.getBoundingClientRect().right
      && el.scrollWidth <= el.clientWidth), `${width}x${height}`).toBe(true);
  }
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
