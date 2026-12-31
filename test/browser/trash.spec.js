const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');
const { throwAway, addTrashed, addByClaude, paper, tray, grow, sheet, startPicking, pressPutBack } = require('./support/trash');

test('a document thrown away is put back from the Trash', async ({ page, standin }) => {
  const [{ id, title }] = await addTrashed(page, standin);
  await page.goto('/#/trash');
  await expect(paper(page, id)).toBeVisible();
  await noSidewaysScroll(page);
  await pressPutBack(page.getByRole('button', { name: `Put back ${title}` }));
  await expect(paper(page, id)).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});

test('a paper Claude moved stands in the tray at its day, named after it, with a Put back and no question', async ({ page, standin }) => {
  const [{ id, title }] = await addByClaude(page, standin);
  await page.goto('/#/trash');
  const day = await page.evaluate(async () => (await window.appModule('trash/words.js')).dayOf(new Date(Date.now() + 30 * 86_400_000).toISOString()));
  await expect(tray(page).locator(`.td-day[data-day="${day}"]`)).toBeVisible();
  const own = tray(page).locator(`.td-p[data-id="${id}"]`);
  await expect(own.locator('[data-role="name"]')).toHaveAccessibleName(new RegExp(`^${title}, Claude for \\S+, 30 days left$`));
  await expect(tray(page).locator('.td-cap')).toContainText(/Claude, for \S+/);
  await expect(own.getByRole('button', { name: `Put back ${title}` })).toHaveCount(1);
  await expect(page.getByRole('button', { name: /let go|No, put back|Answer/ })).toHaveCount(0);
  const view = await grow(page, { id, title });
  await expect(view.locator('.td-goes')).toContainText(/Claude threw it away for \S+/);
  await expect(view.locator('.td-goes')).toContainText('Goes in 30 days');
});

test('the Empty button stands at the end of the heading whatever the count beside it says', async ({ page, standin }) => {
  await addTrashed(page, standin);
  await page.goto('/#/trash');
  const button = page.getByRole('button', { name: 'Empty Trash…' });
  await expect(button).toBeVisible();
  // A phone has it at the page's foot.
  if (page.viewportSize().width >= 700) {
    for (const text of ['1 paper', '1,240 of 12,400 papers']) {
      await page.locator('.td-n').evaluate((el, words) => { el.textContent = words; }, text);
      const box = await button.boundingBox();
      const head = await page.locator('.td-head').boundingBox();
      const heading = await page.getByRole('heading', { level: 1, name: 'Trash' }).boundingBox();
      expect(box.x + box.width).toBeCloseTo(head.x + head.width, 0);
      expect(box.y).toBeLessThan(heading.y + heading.height);
      expect(box.x).toBeGreaterThan(heading.x + heading.width);
    }
  }
  await noSidewaysScroll(page);
});

test('deleting for good with no passkey leads to adding one, and back', async ({ page, standin, expectError }) => {
  await page.addInitScript(() => {
    const bytes = new Uint8Array(4).buffer;
    const create = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, attestationObject: bytes } });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { create } });
  });
  const [doc] = await addTrashed(page, standin);
  expectError(409, '/api/stepup/begin');
  // The server's half of making a passkey, and the device's, are made up: only the way back is on trial.
  await page.route('**/api/passkeys/begin', (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { rp: {}, user: { id: 'AAAA' }, challenge: 'AAAA' } } } }));
  await page.route('**/api/passkeys/finish', (route) => route.fulfill({ status: 204 }));
  await page.goto('/#/trash');
  const view = await grow(page, doc);
  await view.getByRole('button', { name: 'Delete for good…' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(sheet(page).getByRole('heading')).toHaveText(`Delete “${doc.title}” for good?`);
  await expect(sheet(page).getByRole('alert')).toContainText('You have no passkey yet');
  await page.getByRole('link', { name: 'Add a passkey' }).click();
  await expect(page).toHaveURL(/#\/settings\/account$/);
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(page).toHaveURL(new RegExp(`#/trash\\?paper=${doc.id}$`));
  await expect(page.getByRole('dialog', { name: doc.title })).toBeVisible();
});

test('the search says how many papers it looks through', async ({ page, standin }) => {
  await addTrashed(page, standin, 2);
  await page.goto('/#/trash');
  await expect(page.getByRole('searchbox', { name: 'Search the Trash' })).toHaveAttribute('placeholder', /^Search \d+ papers$/);
});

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

test('somebody who may empty the Trash but not put back sees it with no Put back', async ({ page, standin }) => {
  const doc = await addDocument(page, standin);
  await throwAway(page, standin, [doc.id]);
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
  await expect(paper(page, doc.id)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Empty Trash…' })).toBeVisible();
  await expect(page.getByRole('button', { name: /put back|put it back/i })).toHaveCount(0);
  await expect(page.getByRole('checkbox')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toHaveCount(0);
  const view = await grow(page, doc);
  await expect(view.getByRole('button', { name: 'Delete for good…' })).toBeVisible();
  await expect(view.getByRole('button', { name: /put/i })).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('a look at a document leaves the Trash search and ticks, and signing out drops them', async ({ page, standin }) => {
  const [{ id, title }] = await addTrashed(page, standin);
  await page.goto('/#/trash');
  const search = page.getByRole('searchbox', { name: 'Search the Trash' });
  await search.fill(title);
  const tick = page.getByRole('checkbox', { name: `Select ${title}` });
  await startPicking(page);
  await tick.click();
  await page.evaluate((hash) => { location.hash = hash; }, `#/doc/${id}`);
  await expect(page.getByText(title).first()).toBeVisible();
  await expect(search).toHaveCount(0);
  await page.goBack();
  await expect(search).toHaveValue(title);
  await expect(tick).toBeChecked();
  await expect(page.getByRole('button', { name: 'Put 1 back' })).toBeEnabled();
  await page.evaluate(() => dispatchEvent(new Event('archive:signout')));
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(search).toHaveValue('');
  await expect(tick).not.toBeChecked();
});
