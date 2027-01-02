// What is open where it stands: the heading, the year tabs, the one-offs, the piles and the orders.
const { test, expect } = require('./support/fixtures');
const { pressToFocus } = require('./support/helpers');

const get = async (page, path) => (await page.request.get(path)).json();
const household = async (page) => (await get(page, '/api/me')).collections.find((c) => c.name === 'Household').id;
const heading = (page) => page.locator('.l-open h1');
const count = (page) => page.locator('.l-open-count');
const fan = (page) => page.locator('.l-open-fan .l-card');
const cards = (page) => page.locator('.l-open .l-card');
const piles = (page) => page.locator('.l-open-pile');
const order = (page) => page.getByRole('button', { name: /^Order: / });
const hash = (page) => page.evaluate(() => location.hash);
const ids = (items) => items.evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
const papers = (n) => `${n} ${n === 1 ? 'paper' : 'papers'}`;

async function openFolder(page, more = '') {
  const id = await household(page);
  await page.goto(`/#/library?collection=${id}&view=piles${more}`);
  await expect(heading(page)).toContainText('Household');
  return id;
}

test.use({ standinFlags: ['-few'] });

test('the piles stand under their own names, and a press brings one out', async ({ page }) => {
  const home = await openFolder(page);
  const answer = await get(page, `/api/piles?collection=${home}`);
  await expect(piles(page)).toHaveCount(answer.piles.length);
  const [first] = answer.piles;
  await expect(piles(page).first()).toHaveAccessibleName(`${first.name}, pile of ${first.count}`);
  await pressToFocus(piles(page).first());
  await expect(heading(page)).toHaveText(first.name);
  await expect(heading(page)).toBeFocused();
  await expect(cards(page)).toHaveCount(first.count);
});

test('a pile’s link opened afresh is headed by the name the server gives it', async ({ page }) => {
  const [pile] = (await get(page, `/api/piles?collection=${await household(page)}`)).piles;
  // Capitals the key cannot carry.
  // The name comes after the papers are laid out.
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/piles?pile=*', async (route) => {
    await held;
    await route.fulfill({ json: { piles: [{ ...pile, name: 'ACME Energy bill' }], one_offs: [], loose: 0 } });
  });
  await page.goto(`/#/library?pile=${encodeURIComponent(pile.key)}`);
  await expect(cards(page).first()).toBeVisible();
  answer();
  await expect(heading(page)).toHaveText('ACME Energy bill');
  await expect(page.getByRole('button', { name: 'Take off ACME Energy bill' })).toBeVisible();
  await expect(page.locator('#q')).toHaveAttribute('placeholder', /^Search these \d+ papers$/);
});

test('a year tab narrows to its year, and pressed again comes off', async ({ page }) => {
  const home = await openFolder(page);
  const { year } = await get(page, `/api/facets?collection=${home}`);
  const [{ value, count: n }] = year;
  const tab = page.getByRole('group', { name: 'Year' }).getByRole('button', { name: value });
  await tab.click();
  await expect(tab).toHaveAttribute('aria-pressed', 'true');
  await expect(heading(page)).toHaveText(`Household, ${value}`);
  await expect(count(page)).toHaveText(papers(n));
  await tab.click();
  await expect(heading(page)).toHaveText('Household');
  await expect(tab).toHaveAttribute('aria-pressed', 'false');
});

test('an order lays the piles out, "In piles" brings them back and "As lines" lays them out too', async ({ page }) => {
  const home = await openFolder(page);
  const { total } = await get(page, `/api/documents?collection=${home}&limit=1`);
  const pick = async (name) => {
    await order(page).click();
    await page.getByRole('menuitemradio', { name }).click();
  };
  await pick('Oldest first');
  await expect(order(page)).toHaveText('Oldest first');
  await expect(piles(page)).toHaveCount(0);
  await expect(cards(page)).toHaveCount(total);
  await pick('In piles');
  await expect(piles(page)).not.toHaveCount(0);
  await pick('As lines');
  await expect(piles(page)).toHaveCount(0);
  await expect.poll(() => hash(page)).toContain('view=lines');
});

test('“As lines” outlasts a folder, which comes out in piles', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await order(page).click();
  await page.getByRole('menuitemradio', { name: 'As lines' }).click();
  await page.getByRole('button', { name: 'Put away' }).click();
  await page.getByRole('button', { name: /^Household, / }).click();
  await expect(piles(page)).not.toHaveCount(0);
  await page.getByRole('button', { name: 'Put away' }).click();
  await page.locator('.l-desk [data-key="all"]').click();
  await expect(page.locator('.l-card-lines')).toBeVisible();
});

test('a pile pressed lies newest first whatever order was picked, and one picked in it holds there', async ({ page }) => {
  const [pile] = (await get(page, `/api/piles?collection=${await household(page)}`)).piles;
  const listed = async (sort) => (await get(page, `/api/documents?${new URLSearchParams({ pile: pile.key, sort })}`)).documents.map((d) => d.id);
  const newest = await listed('newest');
  const oldest = await listed('oldest');
  expect(newest).not.toEqual(oldest);
  const pick = async (name) => {
    await order(page).click();
    await page.getByRole('menuitemradio', { name }).click();
    await expect(order(page)).toHaveText(name);
  };
  await page.goto('/#/library?sort=newest');
  await pick('Oldest first');
  await page.getByRole('button', { name: 'Put away' }).click();
  await page.getByRole('button', { name: /^Household, / }).click();
  await page.locator(`.l-open-pile[data-key="${pile.key}"]`).click();
  await expect.poll(() => ids(cards(page))).toEqual(newest);
  await page.reload();
  await expect.poll(() => ids(cards(page))).toEqual(newest);

  await pick('Oldest first');
  await expect.poll(() => ids(cards(page))).toEqual(oldest);
  await page.reload();
  await expect.poll(() => ids(cards(page))).toEqual(oldest);

  // Without the pile, the folder has the order picked for lists.
  await page.getByRole('button', { name: `Take off ${pile.name}` }).click();
  await expect(heading(page)).toHaveText('Household');
  await order(page).click();
  await page.getByRole('menuitemradio', { name: 'As lines' }).click();
  await expect(order(page)).toHaveText('Oldest first');
});

test('a press on a folder lands on its heading, and "Put away" on the folder', async ({ page }) => {
  await page.goto('/#/library');
  const folder = page.getByRole('button', { name: /^Household, / });
  await folder.press('Enter');
  await expect(heading(page)).toBeFocused();
  await page.getByRole('button', { name: 'Put away' }).press('Enter');
  await expect(folder).toBeFocused();
});

test('choices that nothing matches can all be taken off', async ({ page }) => {
  await openFolder(page, '&year=1900');
  await expect(page.getByText('No papers match all of this.')).toBeVisible();
  await page.getByRole('button', { name: 'Take everything off' }).click();
  await expect(heading(page)).toHaveText('All papers');
  await expect(cards(page).first()).toBeVisible();
});

test('a folder that did not load says so, and loads on another try', async ({ page, expectError }) => {
  const home = await household(page);
  expectError(503, '/api/piles');
  await page.route('**/api/piles?*', (route) => route.fulfill({ status: 503, json: { error: 'Archive is busy.' } }), { times: 1 });
  await page.goto(`/#/library?collection=${home}&view=piles`);
  await expect(page.getByRole('alert')).toContainText('Archive is busy.');
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(fan(page).first()).toBeVisible();
});
