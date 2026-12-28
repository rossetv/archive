const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, openDetails, closeDetails } = require('./support/helpers');

test('a document moves to the Trash and is restored from it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  await expect(page.locator('.toast .msg')).toContainText('moved to Trash');

  await page.goto('/#/trash');
  const row = page.locator('.li', { hasText: title });
  await expect(row).toBeVisible();
  await noSidewaysScroll(page);
  await row.getByRole('button', { name: 'Restore' }).click();
  await expect(row).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});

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

test('the Empty button keeps its place whatever the sentence beside it says', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  expect((await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
  await page.goto('/#/trash');
  const sentence = page.locator('.page-head .sub');
  await expect(sentence).toBeVisible();
  const wide = page.viewportSize().width >= 700;
  // Too long to share a line on a laptop, and short enough to share one on a phone.
  await sentence.evaluate((el, text) => { el.textContent = text; }, wide ? 'These documents wait here until you decide. '.repeat(6) : 'One.');
  const button = await page.getByRole('button', { name: 'Empty Trash…' }).boundingBox();
  const heading = await page.getByRole('heading', { level: 1, name: 'Trash' }).boundingBox();
  if (wide) {
    expect(button.y).toBeLessThan(heading.y + heading.height);
    expect(button.x).toBeGreaterThan(heading.x + heading.width);
  } else {
    const words = await sentence.boundingBox();
    expect(button.y).toBeGreaterThanOrEqual(words.y + words.height);
  }
  await noSidewaysScroll(page);
});

test('deleting for good with no passkey leads to adding one, and back', async ({ page, standin, expectError }) => {
  await page.addInitScript(() => {
    const bytes = new Uint8Array(4).buffer;
    const create = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, attestationObject: bytes } });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { create } });
  });
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'moved to Trash' })).toHaveCount(1);
  expectError(409, '/api/stepup/begin');
  // The server's half of making a passkey, and the device's, are made up: only the way back is on trial.
  await page.route('**/api/passkeys/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { rp: {}, user: { id: 'AAAA' }, challenge: 'AAAA' } } } }));
  await page.route('**/api/passkeys/finish', (route) => route.fulfill({ status: 204 }));
  await page.goto('/#/trash');
  await page.locator('.li', { hasText: title }).getByRole('button', { name: 'Delete for good…' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await page.getByRole('link', { name: 'Add a passkey' }).click();
  await expect(page).toHaveURL(/#\/settings\/account$/);
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(page).toHaveURL(/#\/trash$/);
  await expect(page.locator('.li', { hasText: title })).toBeVisible();
});

for (const [case_, on, hint] of [
  ['as today', [['Sender', true], ['Type', true]], 'Filter by title, sender or type'],
  ['by the names the household gave', [['From', true], ['Type', true]], 'Filter by title, From or type'],
  ['with both off', [['Sender', false], ['Type', false]], 'Filter by title'],
]) {
  test(`the filter says what it goes by, ${case_}`, async ({ page, standin }) => {
    const { id } = await addDocument(page, standin);
    expect((await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    await page.route('**/api/me', async (route) => {
      const response = await route.fetch();
      const me = await response.json();
      const given = { sender: on[0], type: on[1] };
      const attributes = me.attributes.flatMap((a) => (!given[a.key] ? [a] : given[a.key][1] ? [{ ...a, name: given[a.key][0] }] : []));
      await route.fulfill({ response, json: { ...me, attributes } });
    });
    await page.goto('/#/trash');
    await expect(page.getByRole('searchbox', { name: 'Filter the Trash' })).toHaveAttribute('placeholder', hint);
  });
}

test('somebody who may not view documents is offered no Trash, and its address says why', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => p !== 'view') } });
  });
  await page.goto('/#/trash');
  await expect(page.getByText('Your groups don’t let you view documents.')).toBeVisible();
  await expect(page.locator('a[data-tab="trash"]')).toHaveCount(0);
});

test('somebody who may empty the Trash but not restore sees it with no Restore', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  await expect(page.locator('.toast .msg')).toContainText('moved to Trash');
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    await route.fulfill({ response, json: { ...me, perms: me.perms.filter((p) => p !== 'restore') } });
  });
  await page.goto('/#/trash');
  await page.reload();
  // A phone's bar leaves Trash to the account menu.
  if (page.viewportSize().width >= 700) await expect(page.locator('a[data-tab="trash"]')).toBeVisible();
  else {
    await page.getByRole('button', { name: /^Account/ }).click();
    await expect(page.getByRole('menuitem', { name: 'Trash' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('menu')).toHaveCount(0);
  }
  const row = page.locator('.li', { hasText: title });
  await expect(row.getByRole('button', { name: 'Delete for good…' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Empty Trash…' })).toBeVisible();
  await expect(page.getByRole('button', { name: /restore/i })).toHaveCount(0);
  await expect(page.getByRole('checkbox')).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('a look at a document leaves the Trash filter and ticks, and signing out drops them', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  expect((await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
  await page.goto('/#/trash');
  const filter = page.getByRole('searchbox', { name: 'Filter the Trash' });
  await filter.fill(title);
  const tick = page.getByRole('checkbox', { name: `Select ${title}` });
  await tick.click();
  await page.locator('.li', { hasText: title }).getByRole('link').click();
  await expect(page.getByText('This document is in the Trash.')).toBeVisible();
  await expect(filter).toHaveCount(0);
  await page.goBack();
  await expect(filter).toHaveValue(title);
  await expect(tick).toBeChecked();
  await expect(page.getByRole('button', { name: 'Restore 1 selected' })).toBeEnabled();
  await page.evaluate(() => dispatchEvent(new Event('archive:signout')));
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(filter).toHaveValue('');
  await expect(tick).not.toBeChecked();
});
