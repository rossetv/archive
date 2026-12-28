const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, searchBox } = require('./support/helpers');

let docs;

// Few papers and no three alike: what a household has before any pile makes itself.
test.use({ standinFlags: ['-few', '-no-piles'] });

test.beforeEach(async ({ page }) => {
  docs = (await (await page.request.get('/api/documents?limit=60')).json()).documents;
});

const card = (page, title) => page.locator('.l-open .l-card').filter({ hasText: title }).first();
const order = (page) => page.getByRole('button', { name: /^Order: / });

test('all papers are laid out', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(page.locator('.l-open h1')).toHaveText('All papers');
  await expect(card(page, docs[0].title)).toBeVisible();
  await noSidewaysScroll(page);
});

test('the Activity badge follows the count that comes with the arrivals', async ({ page }) => {
  let count = 7;
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), activity_count: count } });
  });
  await page.goto('/#/library?sort=newest');
  await expect(page.getByLabel('7 waiting').first()).toBeVisible();
  // A reload while the first load is still importing its screen fails that import, which WebKit logs.
  await expect(card(page, docs[0].title)).toBeVisible();
  count = 0;
  await page.reload();
  await expect(card(page, docs[0].title)).toBeVisible();
  await expect(page.getByLabel(/\d+ waiting/)).toHaveCount(0);
});

test('the search box counts no papers before the count is known', async ({ page }) => {
  // A phone's box never counts them.
  await page.setViewportSize({ width: 1280, height: 900 });
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route(/\/api\/facets\b/, async (route) => { await held; await route.continue(); });
  await page.goto('/#/library?sort=newest');
  await expect(page.locator('#q')).toHaveAttribute('placeholder', 'Search');
  answer();
  await expect(page.locator('#q')).toHaveAttribute('placeholder', /^Search \d+ papers$/);
});

test('Best match for one search leaves the order the person chose', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await order(page).click();
  await page.getByRole('menuitemradio', { name: 'Title, A to Z' }).click();
  await (await searchBox(page)).fill('water');
  await expect(page).toHaveURL(/q=water/);
  await order(page).click();
  await page.getByRole('menuitemradio', { name: 'Best match first' }).click();
  await expect(page).toHaveURL(/sort=best/);
  // The address alone brings the same order back.
  await page.reload();
  await expect(order(page)).toHaveAccessibleName('Order: Best match first');
  await page.getByRole('button', { name: 'Clear search' }).click();
  await expect(page).not.toHaveURL(/q=water/);
  await page.evaluate(() => { location.hash = '#/library?type=1'; });
  await expect(order(page)).toHaveAccessibleName('Order: Title, A to Z');
});

test('with no piles a folder is its one-offs, and the button brings out all of them', async ({ page }) => {
  const get = async (path) => (await page.request.get(path)).json();
  const home = (await get('/api/me')).collections.find((c) => c.name === 'Household').id;
  const { total } = await get(`/api/documents?collection=${home}&limit=1`);
  expect(total).toBeGreaterThan(8);
  await page.goto(`/#/library?collection=${home}&view=piles`);
  await expect(page.locator('.l-open-fan .l-card')).toHaveCount(8);
  await expect(page.locator('.l-open-count')).toHaveText(`${total} papers`);
  await expect(page.getByRole('heading', { name: 'Regular post' })).toHaveCount(0);
  await page.getByRole('button', { name: `All ${total}`, exact: true }).click();
  await expect(page.locator('.l-open .l-card')).toHaveCount(total);
  await expect(page).toHaveURL(/loose=1/);
});
