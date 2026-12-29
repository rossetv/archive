// The foot of the Library: the search field, its panel, and the desk in small while something is open.
const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

test.use({ standinFlags: ['-household'] });
test.describe.configure({ mode: 'parallel' });

const get = async (page, path) => (await page.request.get(path)).json();
const hash = (page) => page.evaluate(() => location.hash);
const band = (page) => page.getByRole('navigation', { name: 'The desk' });
const panel = (page) => page.getByRole('group', { name: 'Ways to choose' });
const openHead = (page) => page.locator('.l-open h1');
const folders = async (page) => (await get(page, '/api/me')).collections;
const home = async (page) => (await folders(page)).find((c) => c.name === 'Household').id;

test('the field says where it looks, and its cross takes the words away', async ({ page, isMobile }) => {
  const { total } = await get(page, '/api/facets');
  const id = await home(page);
  await page.goto('/#/library');
  const box = await searchBox(page);
  await expect(box).toHaveAttribute('placeholder', `Search ${total} papers`);
  await box.fill('boiler');
  await expect(openHead(page)).toBeVisible();
  await page.getByRole('button', { name: 'Clear search' }).click();
  await expect(box).toHaveValue('');
  await expect.poll(() => hash(page)).toBe('#/library');
  await page.goto(`/#/library?collection=${id}`);
  await expect(page.locator('#q')).toHaveAttribute('placeholder', 'Search in Household');
  const select = page.getByRole('button', { name: 'Select', exact: true });
  // In the bar on a wide screen, in the head of the folder on a phone.
  await expect(select).toBeVisible();
});

test('two faces or folders chosen are both named, and the field then names neither', async ({ page, isMobile }) => {
  const facets = await get(page, '/api/facets');
  const [a, b] = facets.person;
  await page.goto(`/#/library?person=${a.value}&person=${b.value}`);
  await expect(openHead(page)).toHaveText(`${a.name} and ${b.name}’s papers`);
  expect(await openHead(page).evaluate((el) => el.scrollWidth - el.clientWidth), 'nothing of the names is cut').toBe(0);
  await expect(page.locator('#q')).toHaveAttribute('placeholder', /^Search these \d+ papers$/);
  const [c, d] = await folders(page);
  await page.goto(`/#/library?collection=${c.id}&collection=${d.id}`);
  await expect(openHead(page)).toHaveText(`${c.name} and ${d.name}`);
  await expect(page.locator('#q')).toHaveAttribute('placeholder', /^Search these \d+ papers$/);
  if (!isMobile) for (const f of [c, d]) await expect(band(page).getByRole('button', { name: f.name, exact: true })).toHaveAttribute('aria-current', 'true');
  // Piles lie for one folder alone, so an order in piles is not offered.
  await page.getByRole('button', { name: /^Order:/ }).click();
  await expect(page.getByRole('menuitemradio', { name: 'As lines' }).or(page.getByRole('menuitem', { name: 'As lines' }))).toBeVisible();
  await expect(page.getByText('In piles', { exact: true })).toHaveCount(0);
});

test('a press or Up on a field that holds words offers the ways to narrow them, which stay', async ({ page, isMobile }) => {
  await page.goto('/#/library');
  const box = await searchBox(page);
  await box.fill('insurance');
  await expect(page.locator('.l-open .l-card').first()).toBeVisible();
  await expect(panel(page)).toBeHidden();
  if (!isMobile) {
    await box.press('ArrowUp');
    await expect(panel(page).locator('[data-nav]').first()).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(panel(page)).toBeHidden();
    await box.press('e');
    await box.press('Backspace');
  }
  await box.click();
  const tag = panel(page).locator('[data-key^="tag:"]').first();
  const value = (await tag.getAttribute('data-key')).slice(4);
  await tag.click();
  await expect.poll(() => hash(page)).toContain(`tag=${value}`);
  expect(await hash(page)).toContain('q=insurance');
});

test('the field names a folder, and says how many papers it searches of anything else open', async ({ page }) => {
  const { sender: [sender], tag: [tag] } = await get(page, '/api/facets');
  const id = await home(page);
  const field = page.locator('#q');
  await page.goto(`/#/library?collection=${id}`);
  await expect(field).toHaveAttribute('placeholder', 'Search in Household');
  for (const query of ['added=7d', `sender=${sender.value}`, `tag=${tag.value}`, 'year=2025', `collection=${id}&year=2025`]) {
    const { total } = await get(page, `/api/documents?limit=1&${query}`);
    await page.goto(`/#/library?${query}`);
    await expect(field, query).toHaveAttribute('placeholder', `Search these ${total} papers`);
  }
  await page.goto(`/#/library?collection=${id}&view=piles`);
  await page.locator('.l-open-pile').first().click();
  await expect(field).toHaveAttribute('placeholder', /^Search these \d+ papers$/);
});

test('a folder pressed in the band takes the place of what is open', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no band');
  const [all, id] = [await folders(page), await home(page)];
  const other = all.find((c) => c.id !== id);
  await page.goto(`/#/library?collection=${id}&year=2025`);
  await expect(band(page).getByRole('button', { name: 'Household', exact: true })).toHaveAttribute('aria-current', 'true');
  await band(page).getByRole('button', { name: other.name, exact: true }).click();
  await expect(openHead(page)).toHaveText(other.name);
  await expect.poll(() => hash(page)).toContain(`collection=${other.id}`);
  await expect.poll(() => hash(page)).not.toContain('year=');
  await expect(band(page).getByRole('button', { name: other.name, exact: true })).toHaveAttribute('aria-current', 'true');
  await expect(band(page).getByRole('button', { name: 'Household', exact: true })).not.toHaveAttribute('aria-current');
  await band(page).getByRole('button', { name: 'Just in' }).click();
  await expect.poll(() => hash(page)).toContain('added=7d');
  await band(page).getByRole('button', { name: 'All', exact: true }).click();
  await expect(openHead(page)).toHaveText('All papers');
});

test('the empty field offers kinds of paper, and one pressed opens them', async ({ page }) => {
  const facets = await get(page, '/api/facets');
  const [kind] = facets.type;
  await page.goto('/#/library');
  const box = await searchBox(page);
  await box.click();
  await expect(panel(page).getByRole('button', { name: kind.name, exact: true })).toBeVisible();
  await expect(panel(page).getByRole('button', { name: 'More ways to choose' })).toBeVisible();
  await panel(page).getByRole('button', { name: kind.name, exact: true }).click();
  await expect(panel(page)).toBeHidden();
  await expect.poll(() => hash(page)).toContain(`type=${kind.value}`);
});

test('a phone has no band, and its Search brings the field with a way out', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wide window always has the field');
  await page.goto(`/#/library?collection=${await home(page)}`);
  await expect(band(page)).toBeHidden();
  await expect(page.locator('#q')).toBeHidden();
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  await expect(page.locator('#q')).toBeFocused();
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.locator('#q')).toBeHidden();
});

test('a paper found on a later page shows the marked word on its first line', async ({ page }) => {
  await page.goto('/#/library?q=boiler');
  const at = page.locator('.l-open .l-card-at').first();
  await expect(at).toBeVisible();
  const [said, marked] = await Promise.all([at, at.locator('xpath=..').locator('mark').first()].map((l) => l.evaluate((el) => el.getClientRects()[0].top)));
  expect(Math.abs(marked - said)).toBeLessThan(9);
});

test('two who share a first name are named whole in the band, anyone else by the first', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no band');
  const names = { Alex: 'Sam Reed', Sam: 'Sam Okafor', Robin: 'Robin Hale' };
  await page.route(/\/api\/(desk|facets)(\?|$)/, async (route) => {
    const response = await route.fetch();
    const body = (await response.text()).replace(/"name":"(Alex|Sam|Robin)"/g, (_, was) => `"name":"${names[was]}"`);
    await route.fulfill({ response, body });
  });
  await page.goto(`/#/library?collection=${await home(page)}`);
  const said = band(page).locator('[data-key^="face-"] .l-band-name');
  await expect(said.filter({ hasText: 'Sam' })).toHaveText(['Sam Reed', 'Sam Okafor'], { ignoreCase: false });
  await expect(said.filter({ hasText: 'Robin' })).toHaveText(['Robin']);
});
