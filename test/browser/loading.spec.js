// What a page fetches to show itself.
const { test, expect } = require('./support/fixtures');
const { answerFirstPages } = require('./support/session');
const { openDetails } = require('./support/helpers');

test.beforeEach(({ page }) => answerFirstPages(page));

// The scripts asked for, without the address of the release.
function scripts(page) {
  const asked = [];
  page.on('request', (r) => {
    const at = new URL(r.url()).pathname.match(/\/js\/(.+)\.js$/);
    if (at) asked.push(at[1]);
  });
  return asked;
}

const twice = (names) => names.filter((n, i) => names.indexOf(n) !== i);
const signInHeading = (page) => page.getByRole('heading', { name: 'Sign in', exact: true });

test('a link to a document asks for its modules before it is known who is signed in', async ({ page }) => {
  const [{ id }] = (await (await page.request.get('/api/documents?limit=1')).json()).documents;
  const asked = scripts(page);
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/me', async (route) => { await held; await route.fallback(); });
  await page.goto(`/#/doc/${id}`);
  await expect.poll(() => asked).toEqual(expect.arrayContaining(['document', 'document/closeup', 'document/reader']));
  answer();
  await openDetails(page);
  await expect(page.getByRole('textbox', { name: 'Note' })).toBeVisible();
  expect(twice(asked)).toEqual([]);
});

const ofLibrary = (name) => name === 'library' || (name.startsWith('library/') && name !== 'library/context');

test('the Library’s modules are asked for before it is known who is signed in, once someone has been', async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  const asked = scripts(page);
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/me', async (route) => { await held; await route.fallback(); });
  await page.reload();
  await expect.poll(() => asked).toEqual(expect.arrayContaining(['library', 'library/list']));
  answer();
  await expect(page.locator('#results .entry').first()).toBeVisible();
});

test.describe('signed out', () => {
  test.use({ user: null });

  test('opening the app fetches no Library module', async ({ page, expectError }) => {
    expectError(401, '/api/me');
    const asked = scripts(page);
    await page.goto('/');
    await expect(signInHeading(page)).toBeVisible();
    await page.waitForLoadState('load');
    expect(asked.filter(ofLibrary)).toEqual([]);
  });

  test('the sign-in page fetches no Library module', async ({ page, expectError }) => {
    expectError(401, '/api/me');
    const asked = scripts(page);
    await page.goto('/#/login');
    await expect(signInHeading(page)).toBeVisible();
    await page.waitForLoadState('load');
    expect(asked).toContain('signin');
    expect(asked.filter(ofLibrary)).toEqual([]);
    expect(twice(asked)).toEqual([]);
  });
});

test('a session that ended is asked about once, with nothing else refused', async ({ page, expectError }) => {
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  // Away first: what the page is still asking for would be refused as well.
  await page.goto('about:blank');
  await page.context().clearCookies();
  expectError(401, '/api/me');
  await page.goto('/#/activity');
  await expect(signInHeading(page)).toHaveCount(1);
  await expect(page.locator('dialog')).toHaveCount(0);
});
