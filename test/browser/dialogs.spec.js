// Dialogs and menus: Back on a phone, taps and keys that must not lose or destroy anything, and Cancel.
const { test, expect } = require('./support/fixtures');
const { ask, slowPasskey, touch, quiet, answerFirstPages } = require('./support/session');

const dialog = (page) => page.getByRole('dialog');

// A dialog made with the app's own sheet: a field, or a destructive button.
const open = (page, kind) => page.evaluate(async (kind) => {
  const { sheet } = await window.appModule('sheet.js');
  const { h } = await window.appModule('dom.js');
  window.ran = window.removed = 0;
  let handle;
  const foot = h('div', { class: 'panel-foot' },
    kind === 'edit' && h('button', { type: 'button', class: 'btn ghost danger push', onclick: () => { window.removed++; } }, 'Remove'),
    h('button', { type: 'button', class: 'btn', onclick: () => handle.close() }, 'Cancel'),
    h('button', { type: 'button', class: ['btn', kind === 'danger' ? 'danger' : 'primary'], onclick: () => { window.ran++; } }, 'Do it'));
  handle = sheet(h('div', null,
    h('div', { class: 'panel-head' }, h('h2', null, kind)),
    h('div', { class: 'panel-body' }, (kind === 'form' || kind === 'edit') && h('input', { class: 'field', 'aria-label': 'Name' }),
      kind === 'long' && Array.from({ length: 12 }, () => h('input', { class: 'field' }))),
    foot, kind === 'folded' &&
      h('details', null, h('summary', null, 'More'), h('button', { type: 'button' }, 'Folded away'))), { label: kind });
}, kind);

// Activity first, so that Back from the page under test has somewhere to go.
async function visit(page, name) {
  await answerFirstPages(page);
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  await page.evaluate((n) => { location.hash = '#/' + n; }, name);
  await expect(page.getByRole('heading', { level: 1, name: new RegExp(name, 'i') })).toBeVisible();
}
const back = (page) => page.evaluate(() => history.back());
// The desk's question and pictures: still on their way as a session ends, they would be refused.
async function deskLoaded(page) {
  await expect(page.locator('.l-note-q')).toBeVisible();
  await expect(page.locator('#page img').first()).toBeAttached();
  await page.waitForFunction(() => [...document.querySelectorAll('#page img')].every((img) => {
    const { top, bottom } = img.getBoundingClientRect();
    return img.complete || bottom < 0 || top > innerHeight;
  }));
}

test('Back on a phone closes a menu or a dialog, and leaves no dead step behind', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'Back closes what is open on phones only');
  await visit(page, 'library');
  await page.getByRole('button', { name: /^Account:/ }).click();
  await back(page);
  await expect(page.getByRole('menu')).toHaveCount(0);
  await expect(page).toHaveURL(/#\/library$/);
  await open(page, 'form');
  await dialog(page).getByRole('button', { name: 'Cancel' }).click();
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);
  await back(page);
  await expect(page).toHaveURL(/#\/activity$/);
});

test('Back closes a dialog on a phone turned on its side', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'needs a touch screen');
  await page.setViewportSize({ width: 844, height: 390 });
  await visit(page, 'library');
  await open(page, 'form');
  await back(page);
  await expect(dialog(page)).toHaveCount(0);
  await expect(page).toHaveURL(/#\/library$/);
});

test('after a reload with a dialog open, one Back goes to the page before', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'Back closes what is open on phones only');
  await visit(page, 'trash');
  await open(page, 'form');
  await page.reload();
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);
  await back(page);
  await expect(page).toHaveURL(/#\/activity$/);
});

test('a navigation made while a menu closes is not undone', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'only a phone steps back in history when a menu closes');
  await visit(page, 'library');
  await page.evaluate(async () => {
    const { navigate } = await window.appModule('router.js');
    for (const name of ['back', 'go']) {
      const real = history[name].bind(history);
      history[name] = (...args) => { history[name] = real; real(...args); navigate('#/settings/account'); };
    }
  });
  await page.getByRole('button', { name: /^Account:/ }).click();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
  await back(page);
  await expect(page).toHaveURL(/#\/library$/);
});

test('a screen may refuse to be left, by a link or by Back', async ({ page }) => {
  await page.route('**/js/trash.js', (route) => route.fulfill({
    contentType: 'text/javascript',
    body: 'export function render(root) { const i = document.createElement("input"); i.id = "probe"; root.append(i); } export async function canLeave() { return Boolean(window.mayGo); }',
  }));
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
  await page.evaluate(() => { location.hash = '#/trash'; });
  await page.locator('#probe').fill('unsaved');
  for (const leave of [() => page.evaluate(() => { location.hash = '#/library'; }), () => back(page)]) {
    await leave();
    await expect(page).toHaveURL(/#\/trash$/);
    await expect(page.locator('#probe')).toHaveValue('unsaved');
  }
  await page.evaluate(() => { window.mayGo = true; });
  await back(page);
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('#probe')).toHaveCount(0);
});

test('a tap outside closes a dialog, but not one with something typed', async ({ page }) => {
  await visit(page, 'library');
  await open(page, 'form');
  await page.mouse.click(5, 5);
  await expect(dialog(page)).toHaveCount(0);
  await open(page, 'form');
  await page.keyboard.type('half');
  await page.mouse.click(5, 5);
  await expect(dialog(page).getByLabel('Name')).toHaveValue('half');
});

test('the second click of a double-click does not close the dialog it opened', async ({ page }) => {
  await page.goto('/#/trash');
  await page.getByRole('button', { name: 'Empty Trash…' }).scrollIntoViewIfNeeded();
  const box = await page.getByRole('button', { name: 'Empty Trash…' }).boundingBox();
  await page.mouse.dblclick(box.x + box.width / 2, box.y + box.height / 2);
  await expect(dialog(page)).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(dialog(page)).toHaveCount(0);
});

test('a destructive dialog opens on Cancel, and a held Enter does a main action once', async ({ page }) => {
  await visit(page, 'library');
  await open(page, 'danger');
  await expect(dialog(page).getByRole('button', { name: 'Cancel' })).toBeFocused();
  await dialog(page).getByRole('button', { name: 'Cancel' }).click();
  await open(page, 'form');
  await expect(dialog(page).getByLabel('Name')).toBeFocused();
  await page.keyboard.down('Enter');
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  expect(await page.evaluate(() => window.ran)).toBe(1);
});

test('a phone sheet dragged a little stays and dragged far closes', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'only a phone has sheets to drag');
  await visit(page, 'library');
  await open(page, 'form');
  const drag = async (by) => {
    await page.locator('.panel').evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
    const box = await page.locator('.panel .grabber').boundingBox();
    const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x, y + by, { steps: 5 });
    await page.mouse.up();
  };
  await drag(40);
  await expect(dialog(page)).toBeVisible();
  await drag(160);
  await expect(dialog(page)).toHaveCount(0);
});

test('Cancel while the passkey is being checked deletes nothing', async ({ page }) => {
  let deletes = 0;
  await page.route('**/api/stepup/finish', (route) => route.fulfill({ json: { token: 't' } }));
  await page.route('**/api/trash/empty', (route) => { deletes++; return route.fulfill({ json: { count: 0 } }); });
  await page.goto('/#/trash');
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  await slowPasskey(page);
  await dialog(page).getByRole('button', { name: 'Confirm with passkey' }).click();
  await page.waitForFunction(() => window.touch);
  await dialog(page).getByRole('button', { name: 'Cancel' }).click();
  await Promise.all([page.waitForResponse('**/api/stepup/finish'), touch(page)]);
  await quiet(page);
  expect(deletes).toBe(0);
});

// The check is a page of the You panel: its way back is what cancels.
const backToYou = (page) => page.getByRole('dialog', { name: 'You' }).getByRole('button', { name: 'You', exact: true }).click();

test('Cancel while the passkey is being checked keeps the passkey', async ({ page, expectError }) => {
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ id: 1, name: 'Old phone', added_at: 1700000000 }] } }));
  let deletes = 0;
  await page.route('**/api/passkeys/1', (route) => route.fulfill(deletes++ ? { status: 204 } : { status: 403, json: { error: 'recent' } }));
  expectError(403, '/api/passkeys/1');
  await page.goto('/#/settings/account');
  await slowPasskey(page);
  await page.getByRole('button', { name: 'Remove Old phone' }).click();
  await page.getByRole('group', { name: 'Remove “Old phone”?' }).getByRole('button', { name: 'Remove', exact: true }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await page.waitForFunction(() => window.touch);
  await backToYou(page);
  await touch(page);
  await quiet(page);
  expect(deletes).toBe(1);
});

test('Cancel while the passkey is being checked keeps the password', async ({ page, expectError }) => {
  await page.route('**/api/stepup/finish', (route) => route.fulfill({ json: { token: 't' } }));
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ id: 1, name: 'Old phone', added_at: 1700000000 }] } }));
  let saves = 0;
  await page.route('**/api/password', (route) => route.fulfill(saves++ ? { status: 204 } : { status: 403, json: { error: 'recent' } }));
  expectError(403, '/api/password');
  await page.goto('/#/settings/account');
  await slowPasskey(page);
  await page.getByRole('button', { name: 'Set password' }).click();
  await page.getByLabel('New password').fill('a long enough password');
  await page.getByRole('button', { name: 'Save it' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await page.waitForFunction(() => window.touch);
  await backToYou(page);
  await touch(page);
  await quiet(page);
  expect(saves).toBe(1);
});

test('leaving "Sign in again" while the passkey is being checked does not sign in', async ({ page, expectError, isMobile }) => {
  let finished = 0;
  await page.route('**/api/login/passkey/finish', (route) => { finished++; return route.fulfill({ status: 204 }); });
  await visit(page, 'library');
  await slowPasskey(page);
  await deskLoaded(page);
  await page.context().clearCookies();
  expectError(401, '/api/activity');
  await ask(page, '/api/activity');
  const reauth = page.locator('dialog.reauth');
  await reauth.getByRole('button', { name: 'Sign in with a passkey' }).click();
  await page.waitForFunction(() => window.touch);
  await reauth.getByRole('button', { name: 'Leave this page' }).click();
  await touch(page);
  await quiet(page);
  expect(finished).toBe(0);
});

test('"Sign in again" leaves as it looked, not from the first frame of its arrival', async ({ page, expectError, isMobile }) => {
  await visit(page, 'library');
  await deskLoaded(page);
  await page.context().clearCookies();
  expectError(401, '/api/activity');
  await ask(page, '/api/activity');
  const button = page.locator('dialog.reauth').getByRole('button', { name: 'Leave this page' });
  await expect(button).toBeVisible();
  const opacity = await button.evaluate((b) => {
    const box = b.closest('dialog');
    for (const a of box.getAnimations()) a.finish();
    b.click();
    return Number(getComputedStyle(box).opacity);
  });
  expect(opacity).toBe(1);
});

test('Enter in a field presses the main button, not a destructive one beside it', async ({ page }) => {
  await visit(page, 'library');
  await open(page, 'edit');
  await dialog(page).getByLabel('Name').press('Enter');
  expect(await page.evaluate(() => [window.ran, window.removed])).toEqual([1, 0]);
});

test('Tab stays in a dialog that ends in a closed fold', async ({ page }) => {
  await visit(page, 'library');
  await open(page, 'folded');
  await dialog(page).locator('summary').focus();
  await page.keyboard.press('Tab');
  await expect(dialog(page).getByRole('button', { name: 'Cancel' })).toBeFocused();
});

test('a dialog waiting behind a menu is there after the menu has led elsewhere', async ({ page }) => {
  await visit(page, 'library');
  await page.getByRole('button', { name: /^Account:/ }).click();
  await page.evaluate(async () => {
    const { sheet } = await window.appModule('sheet.js');
    sheet(document.createElement('p'), { label: 'Report', queue: true });
  });
  await page.getByRole('menuitem', { name: 'You', exact: true }).click();
  await expect(page.locator('.spanel')).toBeVisible();
  await expect(page.getByRole('dialog', { name: 'Report' })).toBeFocused();
});

test('a dialog closed while it is still arriving leaves from where it is', async ({ page }) => {
  await visit(page, 'library');
  // The way in that the fixtures take out of every page.
  await page.evaluate(() => {
    document.documentElement.style.setProperty('--motion-modal-scale', '0.94');
    document.documentElement.style.setProperty('--motion-sheet-offset', '100%');
  });
  await open(page, 'form');
  const jump = await page.locator('.panel').evaluate(async (panel) => {
    for (const a of panel.getAnimations()) { a.pause(); a.currentTime = 20; }
    const before = panel.getBoundingClientRect().top;
    (await window.appModule('sheet.js')).closeSheet();
    return before - panel.getBoundingClientRect().top;
  });
  expect(jump).toBeLessThan(1);
});

test('a click beside a menu on a scrolled page reaches only the menu’s backdrop', async ({ page }) => {
  await visit(page, 'library');
  await page.evaluate(() => {
    document.getElementById('page').append(Object.assign(document.createElement('div'), { style: 'height: 3000px' }));
    scrollTo(0, 1000);
  });
  await page.getByRole('button', { name: /^Account:/ }).click();
  expect(await page.evaluate(() => document.elementFromPoint(20, innerHeight / 3).classList.contains('menu-layer'))).toBe(true);
});

test('turning a phone with a menu open keeps the menu on the screen', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await visit(page, 'library');
  await page.getByRole('button', { name: /^Account:/ }).click();
  await page.setViewportSize({ width: 844, height: 390 });
  await expect(page.getByRole('menu')).toBeInViewport({ ratio: 0.99 });
});

test('every field of a dialog on a short screen can be scrolled clear of its buttons', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await visit(page, 'library');
  await open(page, 'long');
  const hidden = await page.locator('.panel input').evaluateAll((fields) => fields.filter((f) => {
    f.scrollIntoView({ block: 'nearest' });
    const r = f.getBoundingClientRect();
    return document.elementFromPoint(r.x + r.width / 2, r.bottom - 2) !== f;
  }).length);
  expect(hidden).toBe(0);
});

test('Sign out shows in the account menu on a short screen', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await visit(page, 'library');
  await page.getByRole('button', { name: /^Account:/ }).click();
  await expect(page.getByRole('menuitem', { name: 'Sign out' })).toBeInViewport({ ratio: 0.99 });
});
