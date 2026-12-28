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
  if (isMobile) await expect(select).toBeHidden();
  else await expect(select).toBeVisible();
});

test('two faces or folders chosen are both named, and the field then names neither', async ({ page, isMobile }) => {
  const facets = await get(page, '/api/facets');
  const [a, b] = facets.person;
  await page.goto(`/#/library?person=${a.value}&person=${b.value}`);
  await expect(openHead(page)).toHaveText(`${a.name} and ${b.name}’s papers`);
  await expect(page.locator('#q')).toHaveAttribute('placeholder', `Search ${facets.total} papers`);
  const [c, d] = await folders(page);
  await page.goto(`/#/library?collection=${c.id}&collection=${d.id}`);
  await expect(openHead(page)).toHaveText(`${c.name} and ${d.name}`);
  await expect(page.locator('#q')).toHaveAttribute('placeholder', `Search ${facets.total} papers`);
  if (!isMobile) for (const f of [c, d]) await expect(band(page).getByRole('button', { name: f.name, exact: true })).toHaveAttribute('aria-current', 'true');
  // Piles lie for one folder alone, so an order in piles is not offered.
  await page.getByRole('button', { name: /^Order:/ }).click();
  await expect(page.getByRole('menuitemradio', { name: 'As lines' }).or(page.getByRole('menuitem', { name: 'As lines' }))).toBeVisible();
  await expect(page.getByText('In piles', { exact: true })).toHaveCount(0);
});

test('a folder pressed in the band takes the place of what is open', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no band');
  const [all, id] = [await folders(page), await home(page)];
  const other = all.find((c) => c.id !== id);
  await page.goto(`/#/library?collection=${id}&year=2025`);
  await expect(band(page).getByRole('button', { name: 'Household', exact: true })).toHaveAttribute('aria-current', 'true');
  await band(page).getByRole('button', { name: other.name, exact: true }).click();
  await expect(openHead(page)).toHaveText(other.name);
  expect(await hash(page)).not.toContain('year=');
  expect(await hash(page)).toContain(`collection=${other.id}`);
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
