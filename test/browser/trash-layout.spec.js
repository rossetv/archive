const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { trashAs } = require('./support/trash');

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
  const a = await box(ask(page));
  const f = await box(folds(page));
  const [one, two] = await Promise.all([0, 1].map((i) => box(folds(page).locator('.td-fold').nth(i))));
  const empty = await box(page.getByRole('button', { name: 'Empty Trash…' }));
  expect(a.y + a.height).toBeLessThanOrEqual(f.y);
  expect(one.y).toBe(two.y);
  expect(two.x).toBeGreaterThan(one.x + one.width);
  expect(empty.y).toBeGreaterThanOrEqual(f.y + f.height);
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
