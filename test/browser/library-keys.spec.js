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

test('in the field, Down and Enter go to the first of what was found', async ({ page }) => {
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

test('arrows reach the band from the papers', async ({ page }) => {
  await page.goto(`/#/library?collection=${await home(page)}&view=piles`);
  await expect(cards(page).first()).toBeVisible();
  await page.locator('.l-open [data-nav]').last().focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('navigation', { name: 'The desk' }).locator(':focus')).toHaveCount(1);
});

test('x picks a paper, Shift x up to here, and Escape stops picking before it puts away', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).nth(3)).toBeVisible();
  await cards(page).first().focus();
  await page.keyboard.press('x');
  await expect(page.getByRole('button', { name: 'Done', exact: true })).toBeVisible();
  await cards(page).nth(2).focus();
  await page.keyboard.press('Shift+X');
  await expect(page.locator('.l-pick-count')).toHaveText('3 picked');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible();
  await expect.poll(() => hash(page)).toContain('sort=newest');
});

test('Escape closes a menu before anything else', async ({ page }) => {
  await page.goto(`/#/library?collection=${await home(page)}`);
  await expect(cards(page).first()).toBeVisible();
  await page.getByRole('button', { name: /first|piles/i }).first().click();
  await expect(page.getByRole('menu')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menu')).toBeHidden();
  await expect.poll(() => hash(page)).toContain('collection=');
});

test('Enter before the words are read takes what they turn out to say', async ({ page }) => {
  await page.goto('/#/library');
  await expect(desk(page)).toBeVisible();
  await page.keyboard.press('/');
  await page.keyboard.type('water 2025');
  await page.keyboard.press('Enter');
  await expect.poll(() => hash(page)).toContain('year=2025');
  await expect(cards(page).first()).toBeFocused();
});

const shown = (locator) => locator.evaluate((el) => el.matches(':focus-visible'));

test('put away by keyboard shows the place it lands on, and by mouse does not', async ({ page }) => {
  const id = await home(page);
  const folder = page.locator(`.l-desk [data-key="folder-${id}"]`);
  const away = page.getByRole('button', { name: 'Put away' });
  await page.goto('/#/library');
  await folder.click();
  await away.click();
  await expect(folder).toBeFocused();
  expect(await shown(folder)).toBe(false);
  await folder.click();
  await away.focus();
  await page.keyboard.press('Enter');
  await expect(folder).toBeFocused();
  expect(await shown(folder)).toBe(true);
});

test('Escape puts away as the button does: the papers shrink back and the folder is focused', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  const id = await home(page);
  const folder = page.locator(`.l-desk [data-key="folder-${id}"]`);
  await page.goto('/#/library');
  await folder.click();
  await expect(cards(page).first()).toBeVisible();
  await page.evaluate(() => {
    window.stowed = 0;
    new MutationObserver((list) => {
      for (const m of list) for (const el of m.addedNodes) if (el.style?.position === 'fixed' && el.getAttribute('aria-hidden')) window.stowed += 1;
    }).observe(document.body, { childList: true });
  });
  await page.keyboard.press('Escape');
  await expect(folder).toBeFocused();
  expect(await shown(folder)).toBe(true);
  await expect.poll(() => page.evaluate(() => window.stowed)).toBeGreaterThan(0);
});

test('a moving key goes back to the paper last on, however far out of sight it was', async ({ page }) => {
  // How far off a card must be to leave the page goes by the window's height.
  await page.setViewportSize({ width: 1280, height: 240 });
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).first()).toBeVisible();
  // A second page of them, so that the first can leave.
  expect(await page.evaluate(async () => (await window.appModule('library/data.js')).load({ more: true }))).toBe(true);
  // Its cards are not counted: a block this far below a short window is soon emptied.
  await expect(page.locator('.l-open .l-card-block')).toHaveCount(2);
  await page.keyboard.press('j');
  await expect(page.locator('.l-open .l-card:focus')).toHaveCount(1);
  const id = await page.evaluate(() => document.activeElement.dataset.id);
  const first = page.locator(`.l-open .l-card[data-id="${id}"]`);
  await page.evaluate(() => { document.activeElement.blur(); scrollTo(0, document.body.scrollHeight); });
  await expect(first).toHaveCount(0);
  await page.keyboard.press('j');
  await expect(first).toBeFocused();
});

test('j goes down all papers to the last row before the desk at the foot, and k leads back', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).first()).toBeVisible();
  const hidden = new Set();
  const press = async () => {
    await page.keyboard.press('j');
    return page.evaluate(() => {
      const el = document.activeElement;
      const dock = document.querySelector('.l-band-dock');
      if (dock.contains(el)) return { atFoot: true };
      const r = el.getBoundingClientRect();
      // The top bar's height, and where the desk at the foot begins.
      return { atFoot: false, under: r.top < 60 || r.bottom > dock.getBoundingClientRect().top, key: el.dataset.id || el.dataset.key };
    });
  };
  let last;
  await expect.poll(async () => {
    const at = await press();
    if (!at.atFoot) {
      last = at.key;
      if (at.under) hidden.add(at.key);
    }
    return at.atFoot;
  }, { intervals: [20], timeout: 25_000 }).toBe(true);
  expect([...hidden]).toEqual([]);
  // Also from the far end of the desk at the foot, which stands under other papers than the one left.
  await page.evaluate(() => {
    const x = (el) => el.getBoundingClientRect().left;
    const from = x(document.activeElement);
    [...document.querySelectorAll('.l-band-dock [data-nav]')].sort((a, b) => Math.abs(x(b) - from) - Math.abs(x(a) - from))[0].focus();
  });
  await page.keyboard.press('k');
  await expect.poll(() => page.evaluate(() => {
    const el = document.activeElement;
    const from = el.getBoundingClientRect().top;
    return {
      key: el.dataset.id || el.dataset.key,
      below: [...document.querySelectorAll('.l-open [data-nav]')].filter((other) => other.getBoundingClientRect().top > from + el.offsetHeight).length,
    };
  })).toEqual({ key: last, below: 0 });
  const { ids } = await get(page, '/api/documents/ids?sort=newest');
  expect(ids.slice(-14).map(String)).toContain(last);
});

test('the picking bar is one Tab and Enter from a picked paper, and Tab goes on where it was', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).nth(3)).toBeVisible();
  const jump = page.getByRole('button', { name: 'To the picking bar' });
  const bar = page.getByRole('toolbar', { name: 'Picked papers' });
  await cards(page).first().focus();
  // Where a plain Tab goes from there differs between browsers.
  await page.keyboard.press('Tab');
  const next = await page.evaluateHandle(() => document.activeElement);
  await cards(page).first().focus();
  await page.keyboard.press('x');
  await page.keyboard.press('Tab');
  await expect(jump).toBeFocused();
  await page.keyboard.press('Tab');
  await expect.poll(() => next.evaluate((el) => el === document.activeElement)).toBe(true);
  await cards(page).first().focus();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(bar.locator(':focus')).toHaveCount(1);
});

test('a narrow window’s Select leaves the keyboard on the way to the picking bar', async ({ page }) => {
  await page.setViewportSize({ width: 600, height: 800 });
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).first()).toBeVisible();
  await page.getByRole('button', { name: 'Select', exact: true }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'To the picking bar' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(page.locator('.l-open-order')).toBeFocused();
});
