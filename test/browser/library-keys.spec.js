// The Library by keyboard: to the field, among the papers and the band, and back out one step at a time.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-household'] });
test.describe.configure({ mode: 'parallel' });
test.skip(({ isMobile }) => isMobile, 'keys are a keyboard’s');

const get = async (page, path) => (await page.request.get(path)).json();
const hash = (page) => page.evaluate(() => location.hash);
const home = async (page) => (await get(page, '/api/me')).collections.find((c) => c.name === 'Household').id;
const panel = (page) => page.getByRole('group', { name: 'Ways to choose' });
const desk = (page) => page.getByRole('heading', { level: 1, name: 'Library' });
const cards = (page) => page.locator('.l-open .l-card');
const box = (page) => page.locator('#q');

test('Escape goes back one step at a time: the panel, the words, what is open', async ({ page }) => {
  await page.goto(`/#/library?collection=${await home(page)}`);
  await expect(cards(page).first()).toBeVisible();
  await page.keyboard.press('/');
  await expect(box(page)).toBeFocused();
  await expect(panel(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toBeHidden();
  await expect(box(page)).toBeFocused();
  await page.keyboard.type('boiler');
  await expect.poll(() => hash(page)).toContain('q=boiler');
  await page.keyboard.press('Escape');
  await expect(box(page)).toHaveValue('');
  await expect.poll(() => hash(page)).not.toContain('q=');
  expect(await hash(page)).toContain('collection=');
  await page.keyboard.press('Escape');
  await expect(desk(page)).toBeVisible();
});

test('arrows go to what lies that way, and Enter opens the paper large', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).nth(6)).toBeVisible();
  const first = cards(page).first();
  await page.keyboard.press('j');
  await expect(first).toBeFocused();
  const middle = async () => page.evaluate(() => { const r = document.activeElement.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; });
  const start = await middle();
  await page.keyboard.press('ArrowRight');
  await expect(first).not.toBeFocused();
  expect((await middle()).x).toBeGreaterThan(start.x);
  await page.keyboard.press('ArrowLeft');
  await expect(first).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(first).not.toBeFocused();
  expect((await middle()).y).toBeGreaterThan(start.y);
  await page.keyboard.press('k');
  await expect(first).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toBeHidden();
});

test('in the field, Down and Enter go to the first of what was found', { tag: '@together' }, async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).first()).toBeVisible();
  await page.keyboard.press('/');
  await page.keyboard.type('boiler');
  await expect(page.locator('.l-open h1')).toBeVisible();
  await expect(page.locator('.l-open')).not.toHaveAttribute('aria-busy');
  await page.keyboard.press('ArrowDown');
  await expect(cards(page).first()).toBeFocused();
  await page.keyboard.press('/');
  await page.keyboard.press('Enter');
  await expect(cards(page).first()).toBeFocused();
});

test('arrows reach the band from the papers', { tag: '@together' }, async ({ page }) => {
  await page.goto(`/#/library?collection=${await home(page)}&view=piles`);
  await expect(cards(page).first()).toBeVisible();
  await page.locator('.l-open [data-nav]').last().focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('navigation', { name: 'The desk' }).locator(':focus')).toHaveCount(1);
});

test('x picks a paper, Shift x up to here, and Escape stops picking before it puts away', { tag: '@together' }, async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).nth(3)).toBeVisible();
  await cards(page).first().focus();
  await page.keyboard.press('x');
  await expect(page.getByRole('button', { name: 'Done', exact: true })).toBeVisible();
  await cards(page).nth(2).focus();
  await page.keyboard.press('Shift+X');
  await expect(page.getByText('3 picked')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible();
  await expect.poll(() => hash(page)).toContain('sort=newest');
});

test('Escape closes a menu before anything else', { tag: '@together' }, async ({ page }) => {
  await page.goto(`/#/library?collection=${await home(page)}`);
  await expect(cards(page).first()).toBeVisible();
  await page.getByRole('button', { name: /first|piles/i }).first().click();
  await expect(page.getByRole('menu')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menu')).toBeHidden();
  await expect.poll(() => hash(page)).toContain('collection=');
});

test('Enter before the words are read takes what they turn out to say', { tag: '@together' }, async ({ page }) => {
  await page.goto('/#/library');
  await expect(desk(page)).toBeVisible();
  await page.keyboard.press('/');
  await page.keyboard.type('water 2025');
  await page.keyboard.press('Enter');
  await expect.poll(() => hash(page)).toContain('year=2025');
  await expect(cards(page).first()).toBeFocused();
});
