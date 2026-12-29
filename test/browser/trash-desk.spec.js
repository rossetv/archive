// The Trash as one page: what only shows with every part in place.
const { test, expect } = require('./support/fixtures');
const { trashAs, paper, tray } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });
// Pictures still loading are dropped with the page, before the answers made up for them are taken away.
test.afterEach(({ page }) => page.goto('about:blank'));

const CAR = { id: 90000, title: 'Car service receipt Jan 2023' };
const BOILER = { id: 90001, title: 'Boiler service record Mar 2023' };
const name = (page, { id }) => paper(page, id).locator('[data-role="name"]');

async function open(page) {
  await trashAs(page);
  await page.goto('/#/trash');
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
}

test('by keyboard a paper is reached, turned, grown and put back, and another has the focus', async ({ page }) => {
  await open(page);
  await name(page, CAR).focus();
  await page.keyboard.press('ArrowRight');
  await expect(name(page, BOILER)).toBeFocused();
  await page.keyboard.press('Enter');
  const view = page.getByRole('dialog', { name: BOILER.title });
  await expect(view.getByRole('button', { name: 'Put it back' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(view).toHaveCount(0);
  await expect(paper(page, BOILER.id)).toHaveCount(0);
  await expect(page.locator(':focus')).toHaveAttribute('data-role', 'name');
});

// The computed look of what another screen is made of.
const looks = (page) => page.evaluate(() => [...document.querySelectorAll('h1, h2, .btn, .l-card, .bar, .thumb, .nav a')].slice(0, 60)
  .map((el) => {
    const s = getComputedStyle(el);
    // A picture may still come in between the two looks.
    return [el.tagName, el.className.replace(/ has-image| wide-page/g, ''), s.display, s.position, s.color, s.backgroundColor, s.fontSize, s.margin, s.padding, s.transform].join('|');
  }));

test('the Trash leaves the look of the Library as it was', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await trashAs(page);
  await page.goto('/#/library');
  // The question comes a moment after the papers, which then make room for it.
  await expect(page.locator('.l-desk-asked')).toBeVisible();
  const before = await looks(page);
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.td-page')).toHaveCount(0);
  await expect(page.locator('.l-card').first()).toBeVisible();
  await expect.poll(() => looks(page)).toEqual(before);
});

test('a window that crosses the phone’s width keeps the grown paper, and emptying moves with it', async ({ page }) => {
  test.skip(page.viewportSize().width < 700, 'starts wide');
  await open(page);
  const empty = page.getByRole('button', { name: 'Empty Trash…' });
  await name(page, CAR).press('Enter');
  const view = page.getByRole('dialog', { name: CAR.title });
  await expect(view).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(view).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(view).toHaveCount(0);
  await expect.poll(() => empty.evaluate((el) => el === el.parentElement.lastElementChild)).toBe(true);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.locator('.td-head').getByRole('button', { name: 'Empty Trash…' })).toBeVisible();
});

test('Escape goes back one step at a time: the grown paper, the picking, the day, the search', async ({ page }) => {
  test.skip(page.viewportSize().width < 700, 'a phone has no keys');
  await open(page);
  const day = await page.evaluate(async () => (await import('/js/trash/words.js')).dayOf(new Date(Date.now() + 30 * 86_400_000).toISOString()));
  await page.getByRole('searchbox', { name: 'Search the Trash' }).fill('service');
  await page.evaluate((d) => { location.hash = `#/trash?day=${d}`; }, day);
  const laid = page.locator('.td-laid');
  await laid.getByRole('button', { name: 'Select all' }).click();
  await laid.locator('.td-face').first().focus();
  await page.keyboard.press('Meta+Enter');
  const bar = page.getByRole('toolbar', { name: 'Picked papers' });
  await expect(bar).toBeVisible();
  // Picking turns a press into a pick, so the paper is grown by its address.
  await page.evaluate((id) => { location.hash = `#/trash?paper=${id}`; }, CAR.id);
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(laid).toBeVisible();
  await expect(bar).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(bar).toHaveCount(0);
  await expect(laid).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(laid).toHaveCount(0);
  await expect(page.getByRole('searchbox', { name: 'Search the Trash' })).toHaveValue('service');
});
