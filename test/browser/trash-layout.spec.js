const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { trashAs, tray } = require('./support/trash');

test.use({ standinFlags: ['-household', '-trash', '11'] });

const box = (loc) => loc.boundingBox();
const page_ = (page) => page.locator('.td-page');
const folds = (page) => page.locator('.td-folds');
const ask = (page) => page.getByRole('region', { name: 'Claude asks' });

// The page once its folders stand, at a window of this width.
async function at(page, width, state = '') {
  await page.setViewportSize({ width, height: 890 });
  await trashAs(page, state);
  await page.goto('/#/trash');
  await expect(folds(page).locator('.td-fold').first()).toBeVisible();
}

test.describe('the frame', () => {
  test.beforeEach(({ page }) => test.skip(page.viewportSize().width < 700, 'sets its own widths'));

  test('at 1440 the column is 1240 and the folders stand beside the question, level at their feet', async ({ page }) => {
    await at(page, 1440);
    await expect(ask(page)).toBeVisible();
    const col = await box(page_(page));
    expect(col.width).toBe(1240);
    expect((await box(page.getByRole('heading', { level: 1 }))).y).toBeLessThan(100);
    const f = await box(folds(page));
    const a = await box(ask(page));
    expect(f.x).toBeCloseTo(col.x, 0);
    expect(a.x + a.width).toBeCloseTo(col.x + col.width, 0);
    expect(a.x).toBeGreaterThanOrEqual(f.x + f.width);
    expect(Math.abs(f.y + f.height - (a.y + a.height))).toBeLessThan(2);
  });

  for (const width of [1100, 800]) {
    test(`at ${width} the question stands centred over the folders`, async ({ page }) => {
      await at(page, width);
      const col = await box(page_(page));
      const a = await box(ask(page));
      const f = await box(folds(page));
      expect(col.width).toBe(width - 48);
      expect(a.y + a.height).toBeLessThanOrEqual(f.y);
      expect(a.x + a.width / 2).toBeCloseTo(width / 2, 0);
      expect(f.width).toBeCloseTo(col.width, 0);
    });
  }

  test('with nothing to ask, the folders take the whole width at their larger size', async ({ page }) => {
    await at(page, 1440, 'agreed');
    await expect(page.locator('.td-tray .td-p').first()).toBeVisible();
    await expect(ask(page)).toHaveCount(0);
    const col = await box(page_(page));
    const first = await box(folds(page).locator('.td-fold').first());
    const last = await box(folds(page).locator('.td-fold').last());
    expect(first.width).toBe(200);
    expect(first.x).toBeCloseTo(col.x, 0);
    expect(last.x + last.width).toBeCloseTo(col.x + col.width, 0);
  });

  test('no width from 390 to 1920 scrolls sideways, also with a day laid out, empty and failed', async ({ page, expectError }) => {
    await at(page, 1440);
    for (const width of [390, 700, 1000, 1287, 1288, 1920]) {
      await page.setViewportSize({ width, height: 890 });
      await noSidewaysScroll(page);
    }
    await page.goto('/#/trash?day=claude');
    await expect(page.getByRole('heading', { name: 'Can these go?' })).toBeVisible();
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 890 });
      await noSidewaysScroll(page);
    }
    expectError(500, '/api/trash');
    for (const state of ['failed', 'loading']) {
      await page.unrouteAll({ behavior: 'ignoreErrors' });
      await trashAs(page, state);
      await page.goto('about:blank');
      await page.goto('/#/trash');
      await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
      await noSidewaysScroll(page);
    }
    await page.unrouteAll({ behavior: 'ignoreErrors' });
    await trashAs(page, '', { count: 0 });
    await page.goto('about:blank');
    await page.goto('/#/trash');
    await expect(page.getByText('Nothing in the Trash')).toBeVisible();
    await noSidewaysScroll(page);
  });
});

test('on a phone the question stands over the folders, two across, and emptying comes last', async ({ page }) => {
  await at(page, 390);
  // The folders are drawn with their names before the list is read.
  await expect(page.getByRole('button', { name: 'Empty Trash…' })).toBeVisible();
  const a = await box(ask(page));
  const f = await box(folds(page));
  const [one, two] = await Promise.all([0, 1].map((i) => box(folds(page).locator('.td-fold').nth(i))));
  const empty = await box(page.getByRole('button', { name: 'Empty Trash…' }));
  expect(a.y + a.height).toBeLessThanOrEqual(f.y);
  expect(one.y).toBe(two.y);
  expect(two.x).toBeGreaterThan(one.x + one.width);
  expect(empty.y).toBeGreaterThanOrEqual(f.y + f.height);
  // Last for the keyboard too.
  expect(await page.getByRole('button', { name: 'Empty Trash…' }).evaluate((el) => el === el.parentElement.lastElementChild)).toBe(true);
  await noSidewaysScroll(page);
});

test('the folder of a paper has its first pages, read once for the page and the paper', async ({ page }) => {
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { level: 1 }).first()).toBeVisible();
  const read = await page.evaluate(async () => {
    const filed = await window.appModule('trash/filed.js');
    filed.forget();
    const asked = [];
    const ctx = {
      me: () => ({ collections: [{ id: 2, name: 'Car' }] }),
      api: {
        get: async (url) => {
          asked.push(url);
          return url === '/api/facets' ? { collection: [{ value: '2', count: 5 }] } : { documents: [{ id: 1 }, { id: 2 }, { id: 3 }] };
        },
      },
    };
    await filed.folders(ctx, [2]);
    const folder = await filed.folderOf(ctx, { id: 2, name: 'Car' });
    filed.forget();
    return { pages: folder.papers.length, lists: asked.filter((u) => u.startsWith('/api/documents')).length };
  });
  expect(read).toEqual({ pages: 3, lists: 1 });
});

// Watches every frame: what the folders look like while papers fly into them.
const watch = (page) => page.evaluate(() => {
  const seen = { most: 0, shutWhileFlying: 0, inFront: 0, landedWhileOpen: false };
  let opened = false;
  const look = () => {
    const flyers = [...document.querySelectorAll('.td-flyer')];
    const open = document.querySelector('.art-bigfold.art-open');
    if (open) opened = true;
    seen.most = Math.max(seen.most, flyers.length);
    if (opened && flyers.length && !open) seen.shutWhileFlying++;
    if (opened && open && flyers.length && flyers.length < seen.most) seen.landedWhileOpen = true;
    for (const f of flyers) {
      const art = f.closest('.art-bigfold');
      if (!art || Number(getComputedStyle(f).zIndex) >= Number(getComputedStyle(art.querySelector('.art-cover')).zIndex)) seen.inFront++;
    }
    requestAnimationFrame(look);
  };
  look();
  window.seen = seen;
});
const nothingLeft = async (page) => {
  await expect(page.locator('.td-flyer')).toHaveCount(0);
  await expect(page.locator('.art-bigfold.art-open')).toHaveCount(0);
};
const HOUSEHOLD = ['Boiler service record Mar 2023', 'Notice of tax code Feb 2023'];

test.describe('going home', () => {
  test.beforeEach(({ page }) => test.skip(page.viewportSize().width < 700, 'the folder is in sight on a wide window'));

  test('each paper goes in behind the front of its folder, which stays open until the last is in', async ({ page }) => {
    await at(page, 1440);
    for (const title of HOUSEHOLD) await page.getByRole('checkbox', { name: `Select ${title}` }).click();
    await watch(page);
    await page.getByRole('button', { name: 'Put 2 back' }).click();
    await expect.poll(() => page.evaluate(() => window.seen.most)).toBe(2);
    await nothingLeft(page);
    expect(await page.evaluate(() => window.seen)).toEqual({ most: 2, shutWhileFlying: 0, inFront: 0, landedWhileOpen: true });
  });

  test('in a very large window the desk is larger, and a paper sets off from where it stands', async ({ page }) => {
    await at(page, 2560);
    await page.setViewportSize({ width: 2560, height: 1440 });
    await expect.poll(async () => (await box(page_(page))).width).toBeCloseTo(1640, 0);
    const paper = tray(page).locator('.td-p', { has: page.getByRole('button', { name: `Put back ${HOUSEHOLD[0]}` }) });
    await paper.hover({ position: { x: 60, y: 120 } });
    await page.evaluate(() => new MutationObserver((_, watch) => {
      const flyer = document.querySelector('.td-flyer');
      if (!flyer) return;
      watch.disconnect();
      window.setOff = flyer.getBoundingClientRect().toJSON();
    }).observe(document.body, { subtree: true, childList: true }));
    // Where it stands risen, which is where it leaves from.
    const stood = await paper.locator('.td-face').evaluate(async (el) => {
      await Promise.all(el.parentElement.getAnimations().map((a) => a.finished));
      return el.getBoundingClientRect().toJSON();
    });
    await paper.getByRole('button', { name: /^Put back / }).click();
    const setOff = await (await page.waitForFunction(() => window.setOff)).jsonValue();
    for (const side of ['x', 'y', 'width']) expect(Math.abs(setOff[side] - stood[side])).toBeLessThan(6);
  });

  test('the message waits for the paper to land, and is said also when the page is left meanwhile', async ({ page }) => {
    await at(page, 1440);
    const said = page.locator('.toast .msg', { hasText: 'is back in Household' });
    await page.getByRole('button', { name: `Put back ${HOUSEHOLD[0]}` }).click();
    await expect(page.locator('.td-flyer')).toHaveCount(1);
    expect(await said.count()).toBe(0);
    await expect(said).toBeVisible();
    await nothingLeft(page);
    await page.getByRole('button', { name: `Put back ${HOUSEHOLD[1]}` }).click();
    await expect(page.locator('.td-flyer')).toHaveCount(1);
    await page.evaluate(() => { location.hash = '#/library'; });
    await expect(said.filter({ hasText: HOUSEHOLD[1] })).toBeVisible();
  });

  test('with less motion the folder shows its edge for a moment, also when its count is drawn anew', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await at(page, 1440);
    // Drawn anew with the count read again, the card is another element than the one the paper left for.
    await page.route('**/api/facets', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), collection: [{ value: '1', name: 'Household', count: 85 }] } });
    });
    await page.getByRole('button', { name: `Put back ${HOUSEHOLD[0]}` }).click();
    const card = page.locator('.td-folds .td-fold[data-c="1"]');
    await expect(card).toHaveAttribute('aria-label', 'Household, 85 papers');
    await expect(card.locator('.art-bigfold')).toHaveClass(/art-open/);
    await expect(page.locator('.td-flyer')).toHaveCount(0);
    await nothingLeft(page);
  });
});
