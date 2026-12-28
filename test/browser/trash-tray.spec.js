// The Trash's tray: each paper at the day it goes, piles when it is full, and one Tab stop for them all.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { trashAs, paper, tray } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });
test.use({ standinFlags: ['-household', '-trash', '11'] });

// Where the papers come to rest at once, so that where they stand can be asked.
test.beforeEach(({ page }) => page.emulateMedia({ reducedMotion: 'reduce' }));

const FIRST = 90_000;
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');
const goes = (days) => {
  const at = new Date();
  at.setHours(12, 0, 0, 0);
  at.setDate(at.getDate() + days);
  return at.toISOString();
};

// A paper for each of the days left given, thrown away by Alex; its title says how many are left.
const rows = (days) => days.map((left, i) => ({
  id: FIRST + i, title: `Paper ${i} with ${left} days`, date: '2023-01-03', photo: false,
  moved_by: 'Alex', moved_by_id: 1, by_claude: false, moved_at: goes(left - 30), goes_at: goes(left),
  collection: { id: 1, name: 'Car' },
}));

// The made-up papers' pictures are answered at once, so that none is still on its way as a test ends.
async function pictures(page) {
  await trashAs(page);
  await page.route(/\/api\/documents\/9\d{4}\/(thumb|pages)\b/, (route) => route.fulfill({ contentType: 'image/png', body: PNG }));
}

async function open(page, days, { total } = {}) {
  await pictures(page);
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents: rows(days), total: total ?? days.length, waiting: 0, seen: 's' } }));
  await page.goto('/#/trash');
  await expect(tray(page)).toBeVisible();
}

const left = (locator) => locator.evaluate((el) => el.getBoundingClientRect().left);

test('the most days left stand on the left, each behind its card, and the last week is amber', async ({ page }) => {
  await open(page, [8, 30, 0, 21, 7, 15, 22, 1, 14]);
  const names = await tray(page).locator('.td-p [data-role="name"]').evaluateAll((all) => all.map((b) => b.getAttribute('aria-label').match(/Paper \d+ with (\d+)/)[1]));
  expect(names).toEqual(['30', '22', '21', '15', '14', '8', '7', '1', '0']);

  // The card a paper stands behind is the last whose left edge it has passed.
  const cards = await page.locator('.td-card').evaluateAll((all) => all.map((c) => c.getBoundingClientRect().left));
  const behind = [];
  for (let i = 0; i < 9; i++) {
    const x = await left(tray(page).locator('.td-day').nth(i).locator('.td-leaf, .td-caps').first());
    behind.push(cards.filter((c) => c <= x).length - 1);
  }
  expect(behind).toEqual([0, 0, 1, 1, 2, 2, 3, 3, 3]);
  await expect(tray(page).locator('.td-day.soon')).toHaveCount(3);
  await expect(tray(page).locator('.td-day.soon').first()).toContainText('in 7 days');
});

test('eight papers of one day stand side by side, each with its title', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A phone sweeps the tray, which the width test covers');
  await open(page, Array(8).fill(30));
  const faces = tray(page).locator('.td-p');
  await expect(faces).toHaveCount(8);
  await expect(tray(page).locator('.td-cap')).toHaveCount(8);
  const at = await faces.evaluateAll((all) => all.map((p) => Math.round(p.getBoundingClientRect().left)));
  expect(new Set(at).size).toBe(8);
  await expect(page.locator('.td-pile')).toHaveCount(0);
});

test('three hundred papers close up into piles of five at most, whose counts add up', async ({ page }) => {
  await open(page, Array.from({ length: 300 }, (_, i) => 30 - (i % 24)));
  await expect(tray(page).locator('.td-pile').first()).toBeVisible();
  const counts = await tray(page).locator('.td-p:not([aria-hidden]) [data-role="name"]')
    .evaluateAll((all) => all.map((b) => Number(b.getAttribute('aria-label').match(/^([\d,]+) papers/)[1])));
  expect(counts.reduce((a, n) => a + n, 0)).toBe(300);
  expect(await tray(page).locator('.td-p').count()).toBeLessThanOrEqual(24 * 5);
  await expect(tray(page).getByRole('button', { name: /^Put back/ })).toHaveCount(0);
  await noSidewaysScroll(page);

  await tray(page).locator('.td-p:not([aria-hidden]) [data-role="name"]').first().click({ position: { x: 4, y: 100 } });
  await expect(page).toHaveURL(/#\/trash\?day=\d{4}-\d{2}-\d{2}$/);
});

test('one paper alone stands with its day', async ({ page }) => {
  await open(page, [12]);
  await expect(tray(page).locator('.td-p')).toHaveCount(1);
  await expect(tray(page).locator('.td-day')).toContainText('in 12 days');
  await expect(tray(page).locator('.td-day')).toContainText('Paper 0 with 12 days');
});

test('past the thousand listed, the rest are said to be there', async ({ page }) => {
  await open(page, Array.from({ length: 1000 }, (_, i) => 30 - (i % 20)), { total: 1240 });
  await expect(tray(page)).toContainText('240 more');
  await expect(tray(page)).toContainText('not listed here');
});

test('the papers are one Tab stop, the arrows go round their end and x picks', async ({ page }) => {
  await open(page, [30, 20, 10]);
  const name = (i) => paper(page, FIRST + i).locator('[data-role="name"]');
  await expect(tray(page).locator('.td-p button[tabindex="0"][data-role="name"]')).toHaveCount(1);
  await name(0).focus();
  await page.keyboard.press('ArrowLeft');
  await expect(name(2)).toBeFocused();
  await expect(name(2)).toHaveAttribute('tabindex', '0');
  await expect(tray(page).locator('.td-p button[data-role="name"][tabindex="-1"]')).toHaveCount(2);
  await page.keyboard.press('ArrowRight');
  await expect(name(0)).toBeFocused();
  await page.keyboard.press('x');
  await expect(tray(page).getByRole('checkbox', { name: 'Select Paper 0 with 30 days' })).toHaveAttribute('aria-checked', 'true');
  await expect(name(0)).toBeFocused();
});

test('a Trash that could not be read is read again on asking', async ({ page, expectError }) => {
  let fails = true;
  expectError(500, '/api/trash');
  await pictures(page);
  await page.route('**/api/trash', (route) => (fails
    ? route.fulfill({ status: 500, json: { error: 'Archive couldn’t be reached.' } })
    : route.fulfill({ json: { documents: rows([9]), total: 1, waiting: 0, seen: 's' } })));
  await page.goto('/#/trash');
  await expect(tray(page).getByRole('alert')).toContainText('The Trash can’t be shown');
  fails = false;
  await tray(page).getByRole('button', { name: 'Try again' }).click();
  await expect(paper(page, FIRST)).toBeVisible();
});

test('nothing found in the tray is shown again in full on asking', async ({ page }) => {
  await open(page, [30, 20]);
  await page.getByRole('searchbox', { name: 'Search the Trash' }).fill('nothing like it');
  await expect(tray(page).getByRole('heading', { name: /Nothing here for/ })).toBeVisible();
  await expect(tray(page).locator('.td-p')).toHaveCount(0);
  await tray(page).getByRole('button', { name: 'Show everything' }).click();
  await expect(tray(page).locator('.td-p')).toHaveCount(2);
});

test('the page never scrolls sideways, however narrow', async ({ page }) => {
  await open(page, Array.from({ length: 40 }, (_, i) => 30 - (i % 15)));
  for (const width of [390, 700, 1024, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(tray(page).locator('.td-p').first()).toBeVisible();
    await noSidewaysScroll(page);
  }
});

test('papers past their day are counted, picked and laid out with today’s', async ({ page }) => {
  // Enough of them for a phone to pile them too.
  await open(page, [-1, -1, ...Array(28).fill(0)]);
  const pile = tray(page).locator('.td-p[data-pile]:not([aria-hidden]) .td-face');
  await expect(pile).toHaveAttribute('aria-label', /^30 papers/);
  await pile.press('Enter');
  await expect(page.locator('.td-laid .td-p')).toHaveCount(30);
});
