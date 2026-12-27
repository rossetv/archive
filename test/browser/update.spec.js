// A page left open while Archive is updated.
const { test, expect } = require('./support/fixtures');
const { account, answerFirstPages } = require('./support/session');

const NEWER = { 'Archive-Version': '0000000000000000' };
// From here on every answer of the API names a release this page did not come from.
const update = (page) => page.route('**/api/**', async (route) => {
  const response = await route.fetch();
  await route.fulfill({ response, headers: { ...response.headers(), ...NEWER } });
});
const mark = (page) => page.evaluate(() => { window.samePage = true; });
const samePage = (page) => page.evaluate(() => Boolean(window.samePage));
const said = (page) => page.locator('.toast:not(.leaving) .msg');
const go = (page, hash) => page.evaluate((h) => { location.hash = h; }, hash);
const heading = (page, name) => page.getByRole('heading', { name, exact: true });

// An answer may still be on its way through the route as a test ends.
test.afterEach(({ page }) => page.unrouteAll({ behavior: 'ignoreErrors' }));

async function open(page, hash) {
  await answerFirstPages(page);
  await page.goto(hash);
  await expect(account(page)).toBeVisible();
}

test('after an update, moving to another page loads the new version, once', async ({ page }) => {
  // The library asks for these after the account shows; one answered as updated would make the first move reload.
  const loaded = Promise.all(['documents?', 'facets', 'arrivals'].map((what) => page.waitForResponse((r) => r.url().includes(`/api/${what}`))));
  await open(page, '/#/library');
  await loaded;
  await update(page);
  await go(page, '#/activity');
  await expect(said(page).filter({ hasText: 'Archive was updated' })).toBeVisible();
  await mark(page);
  await go(page, '#/trash');
  await expect(heading(page, 'Trash')).toBeVisible();
  expect(await samePage(page)).toBe(false);
  // The server still names another release: that must not load the page again and again.
  await mark(page);
  await go(page, '#/activity');
  await expect(heading(page, 'Activity')).toBeVisible();
  expect(await samePage(page)).toBe(true);
});

test('after an update, what is typed and not saved stays until it is saved or given up', async ({ page }) => {
  await open(page, '/#/settings/rules');
  await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
  // Only the open instruction is a field.
  const rule = page.getByRole('textbox', { name: /^Instruction \d+$/ });
  await rule.fill('Not saved yet');
  await mark(page);
  await update(page);
  await page.evaluate(async () => (await window.appModule('api.js')).api.get('/api/me'));
  await page.getByRole('button', { name: 'Reload', exact: true }).click();
  await expect(said(page).filter({ hasText: 'Save or finish' })).toBeVisible();
  await go(page, '#/trash');
  await page.getByRole('dialog', { name: 'Leave without saving?' }).getByRole('button', { name: 'Keep editing' }).click();
  await expect(rule).toHaveValue('Not saved yet');
  expect(await samePage(page)).toBe(true);
});

test('a script an update took away is said to be one, and an upload under way is not cut off', async ({ page, expectError }) => {
  // The router logs the failed import, as it should.
  await page.addInitScript(() => { console.error = () => {}; });
  // Or the code fetched ahead for the document page would bring the script in first, or ask for it a second time.
  await page.addInitScript(() => Object.defineProperty(navigator, 'connection', { value: { saveData: true } }));
  await open(page, '/#/library');
  await page.route('**/js/trash.js', (route) => route.fulfill({ status: 404, body: 'gone' }));
  expectError(404, '/js/trash.js');
  await update(page);
  // Never answered.
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? undefined : route.fallback()));
  await page.evaluate(async () => {
    const { uploadFiles } = await window.appModule('upload.js');
    uploadFiles([new File(['%PDF'], 'a.pdf', { type: 'application/pdf' })]);
  });
  await mark(page);
  await go(page, '#/trash');
  await expect(heading(page, 'Archive was updated')).toBeVisible();
  await expect(page.getByText('Reload to open this page.')).toBeVisible();
  expect(await samePage(page)).toBe(true);
});

test.describe('signing in', () => {
  test.use({ user: null });

  test('an update does not start signing in again, and is loaded once signed in', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await page.goto('/#/login/password');
    await expect(page.getByLabel('Email')).toBeVisible();
    await update(page);
    await mark(page);
    const { email, password } = standin.info.sam;
    await page.getByLabel('Email').fill(email);
    await page.getByLabel('Password').fill(password);
    await page.getByRole('button', { name: 'Continue' }).click();
    const { code } = await standin.control('/totp', { user: 'sam' });
    // The sixth digit sends the form: held back, so that the page is looked at while signing in is under way.
    let send;
    await page.route('**/api/login/code', (route) => { send = () => route.continue(); });
    await page.getByLabel('Code', { exact: true }).fill(code);
    await expect.poll(() => Boolean(send)).toBe(true);
    expect(await samePage(page)).toBe(true);
    send();
    await expect(account(page)).toBeVisible();
    // Asked from inside the page, which carries on over the reload this waits for.
    await page.waitForFunction(() => !window.samePage);
  });
});
