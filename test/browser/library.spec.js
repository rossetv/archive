const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

let docs;
let entry;

test.beforeEach(async ({ page }) => {
  docs = (await (await page.request.get('/api/documents?limit=60')).json()).documents;
  entry = (title) => page.locator('#results').getByRole('link', { name: title, exact: true }).first();
  await page.goto('/#/library');
});

test('the documents are listed', async ({ page }) => {
  await expect(entry(docs[0].title)).toBeVisible();
  await noSidewaysScroll(page);
});

test('search finds a document and leaves out the rest', async ({ page }) => {
  const wanted = docs.find((d) => d.sender && d.sender.name === 'Initech Insurance');
  const other = docs.find((d) => d.sender && d.sender.name === 'Globex Water');
  await page.getByRole('searchbox', { name: 'Search' }).fill(wanted.title);
  await expect(page.getByText('Best matches')).toBeVisible();
  await expect(entry(wanted.title)).toBeVisible();
  await expect(entry(other.title)).toHaveCount(0);
});

test('the words searched for are marked letter for letter, however they are typed', async ({ page }) => {
  // The server's search is not on trial: it answers with one title made for this.
  const made = { ...docs[0], title: 'Søren Łódź Cafe\u0301 Straße 5', match: null };
  await page.route('**/api/documents?q=*', (route) => route.fulfill({ json: { documents: [made], total: 1, next_cursor: '' } }));
  const marks = page.locator('#results .entry mark');
  for (const [typed, marked] of [['soren lodz cafe strasse', ['Søren', 'Łódź', 'Cafe\u0301', 'Straße']], ['lod stras 5', ['Łód', 'Straß', '5']]]) {
    await page.getByRole('searchbox', { name: 'Search' }).fill(typed);
    await expect(marks).toHaveText(marked);
  }
});

test('a type filter narrows the list', async ({ page }) => {
  const bill = docs.find((d) => d.type && d.type.name === 'Bill');
  const other = docs.find((d) => d.type && d.type.name !== 'Bill');
  // The rail on a wide window, the row of chips on a narrow one.
  await page.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await expect(page.locator('#results .page-head').getByText(/\d+ of \d+ documents/)).toBeVisible();
  await expect(entry(bill.title)).toBeVisible();
  await expect(entry(other.title)).toHaveCount(0);
});

test('the list turns into a grid and back', async ({ page }) => {
  const grid = page.locator('#results .cards');
  await page.getByRole('button', { name: 'Grid' }).click();
  await expect(grid.getByRole('link').first()).toBeVisible();
  await noSidewaysScroll(page);
  await page.getByRole('button', { name: 'List', exact: true }).click();
  await expect(grid).toHaveCount(0);
  await expect(entry(docs[0].title)).toBeVisible();
});

test('the Activity badge follows the count that comes with the arrivals', async ({ page }) => {
  let count = 7;
  await page.route('**/api/arrivals', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), activity_count: count } });
  });
  // A reload while the first load is still importing its screen fails that import, which WebKit logs.
  await expect(entry(docs[0].title)).toBeVisible();
  await page.reload();
  await expect(page.getByLabel('7 waiting').first()).toBeVisible();
  count = 0;
  await page.reload();
  await expect(entry(docs[0].title)).toBeVisible();
  await expect(page.getByLabel(/\d+ waiting/)).toHaveCount(0);
});

test('the search box counts no documents before the count is known', async ({ page }) => {
  // A phone's box never counts them.
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(entry(docs[0].title)).toBeVisible();
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route(/\/api\/facets\b/, async (route) => { await held; await route.continue(); });
  await page.reload();
  await expect(page.getByRole('searchbox', { name: 'Search' })).toHaveAttribute('placeholder', 'Search');
  answer();
  await expect(page.getByRole('searchbox', { name: 'Search' })).toHaveAttribute('placeholder', /^Search \d+ documents$/);
});

test('Best match for one search leaves the order the person chose', async ({ page }) => {
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Sort: / }).click();
  await page.getByRole('menuitemradio', { name: 'Title A–Z' }).click();
  const box = page.getByRole('searchbox', { name: 'Search' });
  await box.fill('water');
  await expect(page.getByText('Best matches')).toBeVisible();
  await page.getByRole('button', { name: 'Sort: Title' }).click();
  await page.getByRole('menuitemradio', { name: 'Best match' }).click();
  await expect(page).toHaveURL(/sort=best/);
  // The address alone brings the same order back.
  await page.reload();
  await expect(page.getByRole('button', { name: 'Sort: Best match' })).toBeVisible();
  await page.getByRole('button', { name: 'Clear search' }).click();
  await expect(page.getByRole('button', { name: 'Sort: Title' })).toBeVisible();
});
