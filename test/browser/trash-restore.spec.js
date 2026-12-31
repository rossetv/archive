const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, openDetails, openPage, SOON } = require('./support/helpers');
const { addDocument } = require('./support/documents');
const { headers, addTrashed, clearTrash, paper, grow, sheet, startPicking, trashAs, pressPutBack } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const quiet = (page) => page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done, 100)))));

const tray = (page) => page.getByRole('group', { name: 'Papers by the day they go' });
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

test('putting the picked back works again after it has been used', async ({ page, standin }) => {
  const [one, two] = await addTrashed(page, standin, 2);
  await page.goto('/#/trash');
  for (const { id, title } of [one, two]) {
    await startPicking(page);
    await tick(page, title).click();
    await page.getByRole('button', { name: 'Put 1 back' }).click();
    await expect(paper(page, id)).toHaveCount(0);
    expect(await inTrash(page, id)).toBe(false);
  }
});

test('a failed Put back can be pressed again', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  await page.route(`**/api/documents/${id}/restore`, (route) => route.fulfill({ status: 500, json: { error: 'Something broke' } }), { times: 1 });
  expectError(500, `/api/documents/${id}/restore`);
  await page.goto('/#/trash');
  const button = putBack(page, title);
  await pressPutBack(button);
  await expect(page.locator('.toast .msg')).toContainText('Something broke');
  await expect(button).not.toHaveAttribute('aria-busy');
  await expect(button.locator('.spinner')).toHaveCount(0);
  await button.click();
  await expect(paper(page, id)).toHaveCount(0);
});

test('Empty Trash waits for a paper being put back, also after leaving and coming back', async ({ page, standin }) => {
  const [{ id, title }] = await addTrashed(page, standin, 2);
  const release = await holdRestores(page);
  await page.goto('/#/trash');
  const empty = emptyButton(page);
  await pressPutBack(putBack(page, title));
  await expect(empty).toBeDisabled();
  await expect(paper(page, id)).toHaveAttribute('aria-busy', 'true');
  await noSidewaysScroll(page);
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(paper(page, id)).toHaveCount(0);
  await openPage(page, 'Trash');
  await expect(putBack(page, title)).toHaveAttribute('aria-busy', 'true');
  await expect(empty).toBeDisabled();
  release();
  await expect(paper(page, id)).toHaveCount(0);
  await expect(empty).toBeEnabled();
});

test('a paper whose putting back fails after coming back is left ready to press', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  const release = await holdRestores(page, [id]);
  expectError(500, `/api/documents/${id}/restore`);
  await page.goto('/#/trash');
  const button = putBack(page, title);
  await pressPutBack(button);
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(paper(page, id)).toHaveCount(0);
  await openPage(page, 'Trash');
  await expect(button).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(page.locator('.toasts')).toContainText('Something broke');
  await expect(button).not.toHaveAttribute('aria-busy');
  await expect(button).not.toHaveAttribute('aria-disabled');
});

test('no delete is sent for a paper put back while the passkey was asked', async ({ page, standin }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  const deletes = await fakePasskey(page);
  const release = await holdRestores(page);
  await page.goto('/#/trash');
  await emptyButton(page).click();
  // The sheet covers the paper, so the press is made from inside the page.
  await putBack(page, title).dispatchEvent('click');
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(sheet(page).getByRole('alert')).toHaveText('Putting back, one moment');
  expect(deletes).toEqual([]);
  release();
  // Still on its way as the test ends, it would take the paper out of the Trash under the next one.
  await expect(paper(page, id)).toHaveCount(0);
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
  await expect(sheet(page)).toContainText('Deleting…');
  await sheet(page).getByRole('button', { name: 'Close' }).click();
  await expect(sheet(page)).toHaveCount(0);
}

const said = (page, text) => page.locator('.toast .msg', { hasText: text });
// The last message as a screen reader hears it. It stays, where the one on screen closes by a clock.
const lastSaid = (page) => page.locator('body > [role="status"]');
const putBack = (page, title) => page.getByRole('button', { name: `Put back ${title}` });
const tick = (page, title) => page.getByRole('checkbox', { name: `Select ${title}` });
const emptyButton = (page) => page.getByRole('button', { name: 'Empty Trash…' });
const deleteButton = (view) => view.getByRole('button', { name: 'Delete for good…' });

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
    const button = deleteButton(await grow(page, { id, title }));
    await closeWhileDeleting(page, button);
    await button.click();
    await expect(said(page, 'Deleting…, one moment')).toBeVisible();
    await expect(sheet(page)).toHaveCount(0);
    // The list is read again, so what has arrived meanwhile shows.
    const [late] = answer.status === 500 ? await addTrashed(page, standin, 1) : [];
    release();
    await expect(said(page, told)).toBeVisible();
    if (late) await expect(paper(page, late.id)).toBeVisible();
  });
}

for (const [name, answer, told] of [
  ['a delete', { status: 204 }, 'Deleted for good'],
  ['emptying', { json: { count: 1 } }, '1 paper deleted for good'],
]) {
  test(`${name} that ends after the Trash was left is still told`, async ({ page, standin }) => {
    const [{ id, title }] = await addTrashed(page, standin, 1);
    await fakePasskey(page);
    const all = name === 'emptying';
    const release = await holdAnswer(page, all ? '**/api/trash/empty' : `**/api/documents/${id}`, all ? 'POST' : 'DELETE', answer);
    await page.goto('/#/trash');
    await closeWhileDeleting(page, all ? emptyButton(page) : deleteButton(await grow(page, { id, title })));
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
  await closeWhileDeleting(page, emptyButton(page));
  const read = page.waitForResponse('**/api/trash');
  release();
  await expect(said(page, 'nothing was deleted')).toBeVisible();
  await read;
  await quiet(page);
  await expect(sheet(page)).toHaveCount(0);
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
    await closeWhileDeleting(page, emptyButton(page));
    // One paper leaves the Trash meanwhile, as it would had the server got part of the way.
    expect((await page.request.post(`/api/documents/${gone.id}/restore`, { headers: headers(standin) })).ok()).toBe(true);
    release();
    await expect(said(page, answer ? 'The disk is full' : 'may or may not have been deleted')).toBeVisible();
    await expect(paper(page, gone.id)).toHaveCount(0);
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
  const view = await grow(page, hung);
  await closeWhileDeleting(page, deleteButton(view));
  const read = page.waitForResponse('**/api/trash');
  await page.clock.runFor(61_000);
  await expect(said(page, 'may or may not have been deleted')).toBeVisible();
  await read;
  await view.getByRole('button', { name: 'Close' }).click();
  await deleteButton(await grow(page, other)).click();
  await expect(sheet(page)).toBeVisible();
  expect(sent).toBe(1);
});

// Presses the named button and confirms, then asks again from the dialog that says the first try got no answer.
async function tryTwice(page, button) {
  await button.click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(sheet(page).getByRole('alert')).toContainText('may or may not have been deleted');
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

test('a second delete from the Trash says the first one, never answered, went through', async ({ page, standin, expectError }) => {
  const [doc] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  await loseThenNotFound(page, doc.id, true);
  for (const status of [0, 404, 404]) expectError(status, `/api/documents/${doc.id}`);
  await page.goto('/#/trash');
  await tryTwice(page, deleteButton(await grow(page, doc)));
  await expect(said(page, 'Already deleted: the first try went through.')).toBeVisible();
  await expect(sheet(page)).toHaveCount(0);
});

test('a second delete of a document restored meanwhile does not claim the first went through', async ({ page, standin, expectError }) => {
  const [{ id, title }] = await addTrashed(page, standin, 1);
  await fakePasskey(page);
  await loseThenNotFound(page, id, false);
  for (const status of [0, 404]) expectError(status, `/api/documents/${id}`);
  await page.goto('/#/trash');
  await tryTwice(page, deleteButton(await grow(page, { id, title })));
  await expect(sheet(page).getByRole('alert')).toHaveText('Not found');
});

test('a paper deleted for good by someone else is said to be gone, asked from the Trash', async ({ page, standin, expectError }) => {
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
  await page.goto('/#/trash');
  await deleteButton(await grow(page, { id, title })).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(said(page, 'This paper is no longer here')).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page).toHaveURL(/#\/trash$/);
  await expect(paper(page, id)).toHaveCount(0);
});

for (const [name, second, check] of [
  ['finds nothing left, however that came about', { json: { count: 0 } }, (page) => expect(said(page, 'The Trash is empty now')).toBeVisible()],
  ['says it may have gone through, with more there now', { status: 409, json: { error: 'The Trash changed', stale: true } },
    (page) => expect(sheet(page)).toContainText('nothing more was deleted')],
]) {
  test(`a second emptying, the first never answered, ${name}`, async ({ page, standin, expectError }) => {
    await addTrashed(page, standin, 1);
    await fakePasskey(page);
    let sent = 0;
    await page.route('**/api/trash/empty', (route) => (sent++ ? route.fulfill(second) : route.abort()));
    expectError(0, '/api/trash/empty');
    if (second.status) expectError(second.status, '/api/trash/empty');
    await page.goto('/#/trash');
    await tryTwice(page, emptyButton(page));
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
    await deleteButton(await grow(page, { id, title })).click();
    await page.getByRole('button', { name: 'Confirm with passkey' }).click();
    await expect(sheet(page).getByRole('alert')).toContainText('may or may not have been deleted');
  });
}

test('failures of putting back are told after leaving the Trash', async ({ page, standin, expectError }) => {
  const docs = await addTrashed(page, standin, 2);
  const release = await holdRestores(page, [docs[1].id]);
  expectError(500, `/api/documents/${docs[1].id}/restore`);
  await page.goto('/#/trash');
  await startPicking(page);
  for (const { title } of docs) await tick(page, title).click();
  await page.getByRole('button', { name: 'Put 2 back' }).click();
  // While picking, a phone's bar for it stands where the tabs are, so the way there is by the address.
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { name: 'Trash' })).toHaveCount(0);
  release();
  await expect(page.locator('.toasts')).toContainText('1 of 2 papers is back. Something broke');
});

test('two queued presses on a delete open one dialog', async ({ page, standin }) => {
  const [doc] = await addTrashed(page, standin, 1);
  await page.goto('/#/trash');
  const sheets = page.locator('.sheet-layer');
  const twice = (button) => button.evaluate((b) => {
    b.click();
    b.click();
    return document.querySelectorAll('.sheet-layer').length;
  });
  const once = async (button) => {
    expect(await twice(button)).toBe(1);
    await sheet(page).getByRole('button', { name: 'Close' }).click();
    await expect(sheets).toHaveCount(0);
  };
  await once(emptyButton(page));
  await once(deleteButton(await grow(page, doc)));
});

test('with no message on screen, a sheet over a grown paper keeps its whole height', async ({ page, standin }) => {
  const [doc] = await addTrashed(page, standin, 1);
  await page.goto('/#/trash');
  await deleteButton(await grow(page, doc)).click();
  await expect(sheet(page)).toBeVisible();
  // A sheet ends below the messages, as tall as they are.
  await expect(page.locator('.toasts')).toHaveJSProperty('offsetHeight', 0);
});

test('a double tap on Put back asks once', async ({ page, standin }) => {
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
  await putBack(page, title).hover();
  await putBack(page, title).dblclick();
  await expect(putBack(page, title)).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(paper(page, id)).toHaveCount(0);
  expect(asked).toBe(1);
});

test('the Trash search takes a plain apostrophe for a curly one', async ({ page, standin }) => {
  const [{ id }] = await addTrashed(page, standin, 2);
  const post = (path) => page.request.post(`/api/documents/${id}${path}`, { headers: headers(standin) });
  await post('/restore');
  expect((await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { title: 'Robin’s letter' } })).ok()).toBe(true);
  await post('/trash');
  await page.goto('/#/trash');
  await page.getByRole('searchbox', { name: 'Search the Trash' }).fill("robin's");
  await expect(tray(page).locator('.td-p')).toHaveCount(1);
});

test('papers are found by name and put back together', async ({ page, standin }) => {
  const [one, two, kept] = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  const papers = tray(page).locator('.td-p');
  const search = page.getByRole('searchbox', { name: 'Search the Trash' });

  await search.fill(one.title.replace('Own', 'ówn'));
  await expect(papers).toHaveCount(1);
  await noSidewaysScroll(page);
  await startPicking(page);
  await tick(page, one.title).click();
  await search.fill(two.title);
  // By its own paper: the one the first search took away may still be fading beside it.
  await paper(page, two.id).getByRole('checkbox').click();
  await search.fill(kept.title);
  await expect(page.getByRole('toolbar', { name: 'Picked papers' })).toContainText('2 not shown');
  await page.getByRole('button', { name: 'Put 2 back' }).click();
  await expect(page.locator('.toast .msg')).toContainText('2 papers are back in');

  await search.fill('');
  await expect(paper(page, kept.id)).toBeVisible();
  await expect(paper(page, one.id)).toHaveCount(0);
  await expect(paper(page, two.id)).toHaveCount(0);
  expect(await inTrash(page, one.id)).toBe(false);
  expect(await inTrash(page, two.id)).toBe(false);
  expect(await inTrash(page, kept.id)).toBe(true);
});

test('a paper in the Trash opens its document', async ({ page, standin, expectError }) => {
  const [doc] = await addTrashed(page, standin, 1);
  // Page images of a trashed document may be refused.
  expectError(404, `/api/documents/${doc.id}/pages/1`);
  await page.goto('/#/trash');
  const view = await grow(page, doc);
  await view.getByRole('button', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${doc.id}$`));
  await expect(page.getByText(doc.title).first()).toBeVisible();
});

test('an empty Trash says so once', async ({ page }) => {
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents: [] } }));
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { name: 'Nothing in the Trash' })).toBeVisible();
  await expect(page.getByText(/30 days/)).toHaveCount(1);
  await expect(page.getByText('Empty', { exact: true })).toHaveCount(0);
});

test('putting several back names the one that had already left the Trash', async ({ page, standin, expectError }) => {
  const docs = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  await startPicking(page);
  for (const { title } of docs) await tick(page, title).click();
  await page.request.post(`/api/documents/${docs[1].id}/restore`, { headers: headers(standin) });
  expectError(404, `/api/documents/${docs[1].id}/restore`);
  await page.getByRole('button', { name: 'Put 3 back' }).click();
  await expect(page.locator('.toast .msg')).toHaveText(new RegExp(`^2 papers are back in .+\\. “${docs[1].title}” was no longer in the Trash\\.$`));
});

test('a search over a Trash too full to list says it searched only part', async ({ page, standin }) => {
  await addTrashed(page, standin, 1);
  await page.route('**/api/trash', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), total: 1500 } });
  });
  await page.goto('/#/trash');
  await page.getByRole('searchbox', { name: 'Search the Trash' }).fill('nothing like it');
  await expect(page.getByText(/Only the newest [\d,]+ were searched/)).toBeVisible();
});

test('Put back for the picked shows only once something is ticked', async ({ page, standin }) => {
  const [{ title }] = await addTrashed(page, standin, 1);
  await page.goto('/#/trash');
  const button = page.getByRole('button', { name: /^Put \d+ back$/ });
  await expect(button).toHaveCount(0);
  await startPicking(page);
  await tick(page, title).click();
  await expect(button).toBeVisible();
  await tick(page, title).click();
  await expect(button).toHaveCount(0);
});

test('putting the picked back moves the focus to the next paper', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await paper(page, 90001).getByRole('checkbox').click();
  await page.locator('.td-picked').getByRole('button', { name: 'Put 1 back' }).click();
  await expect(paper(page, 90001)).toHaveCount(0);
  await expect(paper(page, 90002).locator('[data-role="name"]')).toBeFocused();
});

test('the message about one paper put back opens it, and about several offers nothing', async ({ page, standin }) => {
  const [one, two, three] = await addTrashed(page, standin, 3);
  await page.goto('/#/trash');
  await pressPutBack(putBack(page, one.title));
  await page.locator('.toast').getByRole('button', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${one.id}$`));
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(one.title);

  await page.goto('/#/trash');
  await startPicking(page);
  for (const { title } of [two, three]) await tick(page, title).click();
  await page.getByRole('button', { name: 'Put 2 back' }).click();
  const many = page.locator('.toast:not(.leaving)', { hasText: '2 papers are back' });
  await expect(many).toBeVisible();
  await expect(many.getByRole('button')).toHaveCount(0, SOON);
});

test('a long name with no spaces wraps inside the question about deleting it for good', async ({ page, standin }) => {
  const [doc] = await addTrashed(page, standin, 1);
  const name = 'scan_'.repeat(8) + 'abcdefghij'.repeat(12);
  await page.route('**/api/trash', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, documents: body.documents.map((d) => (d.id === doc.id ? { ...d, title: name } : d)) } });
  });
  await page.goto('/#/trash');
  await deleteButton(await grow(page, { id: doc.id, title: name })).click();
  const panel = sheet(page);
  for (const [width, height] of [[390, 844], [844, 390], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    expect(await panel.evaluate((el) => {
      const right = el.getBoundingClientRect().right;
      return [...el.querySelectorAll('h2, .td-going')].every((n) => n.getBoundingClientRect().right <= right && n.scrollWidth <= n.clientWidth);
    }), `${width}x${height}`).toBe(true);
  }
});

test('a yes whose answer was lost can still be undone', async ({ page, expectError }) => {
  const made = await trashAs(page);
  // The yes counts, and its answer never arrives.
  await page.route('**/api/trash/agree', (route) => {
    const at = new Date(Date.now() + 30 * 86_400_000).toISOString();
    for (const d of made.papers().filter((x) => route.request().postDataJSON().ids.includes(x.id))) Object.assign(d, { agreed_at: new Date().toISOString(), goes_at: at, days_left: 30 });
    return route.abort();
  });
  expectError(0, '/api/trash/agree');
  await page.goto('/#/trash');
  await page.getByRole('button', { name: /^Yes, let/ }).click();
  await page.locator('.toast', { hasText: 'go on' }).getByRole('button', { name: 'Undo' }).click();
  await expect(said(page, 'Claude’s question is back')).toBeVisible();
});

test('a list that cannot be read after a put back leaves a very full Trash on the page', async ({ page, expectError }) => {
  await trashAs(page, 'over');
  await page.goto('/#/trash');
  await expect(paper(page, 90001)).toBeVisible();
  await page.route('**/api/trash', (route) => route.fulfill({ status: 500, json: { error: 'Archive couldn’t be reached.' } }));
  expectError(500, '/api/trash');
  await pressPutBack(putBack(page, 'Car service receipt Jan 2023'));
  await expect(page.locator('.toast.bad')).toBeVisible();
  await expect(paper(page, 90000)).toHaveCount(0);
  await expect(paper(page, 90001)).toBeVisible();
});

test('a grown paper that had already left is named by one message', async ({ page, expectError }) => {
  await trashAs(page, 'gone');
  expectError(404, '/api/documents/90000/restore');
  await page.goto('/#/trash');
  const view = await grow(page, { id: 90000, title: 'Car service receipt Jan 2023' });
  await view.getByRole('button', { name: 'Put it back' }).click();
  await expect(view).toHaveCount(0);
  await expect(paper(page, 90000)).toHaveCount(0);
  await quiet(page);
  await expect(lastSaid(page)).toHaveText('“Car service receipt Jan 2023” was no longer in the Trash');
});

test('a throwing away undone while its paper is grown says only that it is back', async ({ page, standin }) => {
  // Alone in the Trash, so that it stands by itself and not in a pile.
  await clearTrash(page, standin);
  const doc = await addDocument(page, standin);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/#/doc/${doc.id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  await expect(said(page, 'is in the Trash until')).toBeVisible();
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Trash' }).click();
  const view = await grow(page, doc);
  await page.keyboard.press('Control+z');
  await expect(view).toHaveCount(0);
  await expect(paper(page, doc.id)).toHaveCount(0);
  await quiet(page);
  await expect(lastSaid(page)).toContainText('is back');
});

test('putting back the last paper of a swept tray keeps the focus in the tray and the page still', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  const run = page.locator('.td-run');
  await expect(paper(page, 90010)).toBeVisible();
  test.skip(!await run.evaluate((el) => el.scrollWidth > el.clientWidth), 'Only a swept tray');
  await run.evaluate((el) => { el.scrollLeft = el.scrollWidth; });
  await pressPutBack(putBack(page, 'Mobile phone invoice Oct 2022'));
  await expect(paper(page, 90010)).toHaveCount(0);
  await expect(paper(page, 90009).locator('[data-role="name"]')).toBeFocused();
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('on a phone the message of a put back keeps clear of Claude’s answers', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await trashAs(page);
  await page.goto('/#/trash');
  await pressPutBack(putBack(page, 'Car service receipt Jan 2023'));
  const message = page.locator('.toast');
  await expect(message).toContainText('is back');
  const answers = page.getByRole('button', { name: /^(No, put back|Yes, let go)$/ });
  const under = async () => {
    const [toast, ...buttons] = await Promise.all([message, ...await answers.all()].map((l) => l.boundingBox()));
    return buttons.some((b) => toast.y < b.y + b.height && toast.y + toast.height > b.y);
  };
  await expect.poll(under).toBe(false);
  // It follows the page as it scrolls under it.
  await page.evaluate(() => scrollBy(0, 120));
  await expect.poll(under).toBe(false);
});

test('files being added go back to their place on a phone once the message of a put back has gone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await trashAs(page);
  await page.goto('/#/trash');
  await expect(putBack(page, 'Car service receipt Jan 2023')).toBeVisible();
  const files = page.locator('.toasts > .tray');
  await page.evaluate(() => {
    const el = Object.assign(document.createElement('section'), { className: 'toast glass solid tray', textContent: 'Adding 1 file' });
    document.querySelector('.toasts').append(el);
  });
  await files.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
  const place = (await files.boundingBox()).y;
  await pressPutBack(putBack(page, 'Car service receipt Jan 2023'));
  const message = page.locator('.toast:not(.tray)');
  await expect(message).toContainText('is back');
  // One with a button closes by itself after 7 seconds.
  await expect(message).toHaveCount(0, { timeout: 20_000 });
  await expect.poll(async () => Math.abs((await files.boundingBox()).y - place)).toBeLessThan(1);
});
