// Whole ways through the desk, from the first press to the last, by touch or pointer, by keys alone and with
// reduced motion.
const { test, expect } = require('./support/fixtures');
const { newPDF } = require('./support/documents');
const { tabKey } = require('./support/helpers');

test.use({ standinFlags: ['-household'] });
test.describe.configure({ mode: 'parallel' });

const get = async (page, path) => (await page.request.get(path)).json();
const household = async (page) => (await get(page, '/api/me')).collections.find((c) => c.name === 'Household').id;
const folder = (page, id) => page.locator(`.l-desk [data-key="folder-${id}"]`);
const heading = (page) => page.locator('.l-open h1');
const cards = (page) => page.locator('.l-open .l-card[data-id]');
const view = (page) => page.getByRole('dialog');
const desk = (page) => page.getByRole('heading', { level: 1, name: 'Library' });
const away = (page) => page.getByRole('button', { name: 'Put away' });
const ids = (page) => cards(page).evaluateAll((all) => all.map((el) => el.dataset.id));
const message = (page) => page.locator('.toast:not(.leaving):not(.tray)');

async function electricity(page) {
  const home = await household(page);
  const pile = (await get(page, `/api/piles?collection=${home}`)).piles.find((p) => p.name === 'Electricity bill');
  return { home, pile };
}

test.describe('with papers of its own', () => {
  test.use({ ownStandin: true });

  test('a paper added to a folder scrolled halfway down moves none of the papers in sight', async ({ page, standin }) => {
    await standin.control('/ai', { mode: 'slow', delayMs: 2500 });
    const file = newPDF(standin);
    await page.goto(`/#/library?collection=${await household(page)}`);
    await expect(cards(page).nth(20)).toBeVisible();
    await cards(page).nth(20).scrollIntoViewIfNeeded();
    const inSight = () => cards(page).evaluateAll((all) => ({
      scroll: scrollY,
      cards: all.map((el) => [el.dataset.id, Math.round(el.getBoundingClientRect().top)]).filter(([, top]) => top > 0 && top < innerHeight),
    }));
    const before = await inSight();
    expect(before.scroll).toBeGreaterThan(0);
    await page.evaluate(async ({ name, bytes }) => (await window.appModule('upload.js')).uploadFiles([new File([new Uint8Array(bytes)], name, { type: 'application/pdf' })]),
      { name: file.name, bytes: [...file.buffer] });
    await expect(message(page).filter({ hasText: `${file.name} is being read` })).toBeVisible();
    expect(await inSight()).toEqual(before);
    await expect(message(page).filter({ hasText: ' is filed in ' })).toBeVisible({ timeout: 30_000 });
    expect(await inSight()).toEqual(before);
  });
});

test.describe('on a phone', () => {
  test.use({ user: 'sam' });

  test('the tray, the dates, a folder filling the screen, a paper large and put away, by touch', async ({ page, isMobile }) => {
    test.skip(!isMobile, 'a touch journey');
    const home = await household(page);
    await page.goto('/#/library');
    await expect(page.locator('.l-desk-paper').first()).toBeVisible();
    const dates = page.locator('.l-desk-soon-list');
    await expect(dates.locator('.l-desk-coming').first()).toBeVisible();
    await dates.evaluate((el) => el.scrollBy(el.clientWidth, 0));
    await expect(dates.locator('.l-desk-coming').last()).toBeInViewport();
    await folder(page, home).tap();
    await expect(page.locator('.l-desk')).toBeHidden();
    await expect(heading(page)).toContainText('Household');
    await page.locator('.l-open .l-card[data-id]').first().tap();
    await expect(view(page)).toBeVisible();
    await view(page).getByRole('button', { name: 'Close' }).tap();
    await expect(view(page)).toBeHidden();
    await away(page).tap();
    await expect(desk(page)).toBeVisible();
  });
});

test('a folder, a pile, a year, a paper and a pick, by keys alone, the focus always in sight', async ({ page, isMobile }) => {
  test.skip(isMobile, 'keys are a keyboard’s');
  const { home, pile } = await electricity(page);
  const tabTo = async (target) => {
    for (let i = 0; i < 60; i++) {
      if (await target.evaluate((el) => el === document.activeElement).catch(() => false)) break;
      await page.keyboard.press(tabKey(page));
    }
    await expect(target).toBeFocused();
    expect(await target.evaluate((el) => el.matches(':focus-visible'))).toBe(true);
  };
  await page.goto('/#/library');
  await expect(desk(page)).toBeVisible();
  await tabTo(folder(page, home));
  await page.keyboard.press('Enter');
  await expect(heading(page)).toBeFocused();
  await tabTo(page.locator(`.l-open [data-key="${pile.key}"]`));
  await page.keyboard.press('Enter');
  await expect(heading(page)).toHaveText(pile.name);
  const tab = page.getByRole('group', { name: 'Year' }).getByRole('button', { name: '2025' });
  await tabTo(tab);
  await page.keyboard.press('Enter');
  await expect(heading(page)).toHaveText(`${pile.name}, 2025`);
  await page.keyboard.press('j');
  const card = page.locator('.l-open .l-card:focus');
  await expect(card).toBeVisible();
  const first = await card.getAttribute('data-id');
  await page.keyboard.press('Enter');
  await expect(view(page)).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await expect(page).not.toHaveURL(new RegExp(`paper=${first}(&|$)`));
  await page.keyboard.press('Escape');
  await expect(view(page)).toBeHidden();
  await expect(card).toBeVisible();
  await page.keyboard.press('x');
  await expect(page.getByRole('toolbar', { name: 'Picked papers' })).toContainText('1 picked');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('toolbar', { name: 'Picked papers' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(desk(page)).toBeVisible();
  await expect(folder(page, home)).toBeFocused();
  await page.keyboard.press('/');
  await page.keyboard.type('boiler');
  await expect(page.locator('.l-find-count')).toContainText('found in');
});

test('with reduced motion nothing flies, grows or slides, and each step ends where it should', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  // What the Library sets moving itself, which a stylesheet cannot still.
  await page.addInitScript(() => {
    window.moved = [];
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (frames, options) {
      if ([frames].flat().some((f) => f.translate || f.scale || f.transform)) window.moved.push(this.className);
      return animate.call(this, frames, options);
    };
  });
  const { home, pile } = await electricity(page);
  await page.goto('/#/library');
  await folder(page, home).click();
  await page.locator(`.l-open [data-key="${pile.key}"]`).click();
  await cards(page).first().click();
  await expect(view(page)).toBeVisible();
  await view(page).getByRole('button', { name: 'Next paper' }).click();
  await view(page).getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toBeHidden();
  await expect(heading(page)).toHaveText(pile.name);
  await away(page).click();
  await expect(desk(page)).toBeVisible();
  expect(await page.evaluate(() => window.moved)).toEqual([]);
});
