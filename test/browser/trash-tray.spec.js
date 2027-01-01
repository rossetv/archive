// The Trash's tray: each paper at the day it goes, piles when it is full, and one Tab stop for them all.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { trashAs, paper, tray, pressPutBack } = require('./support/trash');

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

// first: the title of the first paper, where it must be told from the rest.
async function open(page, days, { total, first } = {}) {
  await pictures(page);
  const documents = rows(days);
  if (first) documents[0].title = first;
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents, total: total ?? days.length, seen: 's' } }));
  await page.goto('/#/trash');
  // The tray stands, with no papers in it, while the list is read.
  await expect(page.locator('.td-settled')).toBeVisible();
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
    : route.fulfill({ json: { documents: rows([9]), total: 1, seen: 's' } })));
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

test('an upright tablet sweeps a tray too full for titles, and shows it whole again once there is room', async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 1180 });
  await open(page, Array.from({ length: 20 }, (_, i) => 30 - Math.floor(i * 1.5)), { first: 'Tent poles' });
  const weeks = page.getByRole('group', { name: 'Days left' });
  await expect(tray(page).locator('.td-cap button')).toHaveCount(20);
  await noSidewaysScroll(page);
  const last = paper(page, FIRST + 19);
  await expect(last).not.toBeInViewport();
  await weeks.getByRole('button', { name: 'Last week' }).click();
  await expect(last).toBeInViewport({ ratio: 0.6 });
  await expect(weeks.getByRole('button', { name: 'Last week' })).toHaveAttribute('aria-pressed', 'true');
  // The arrows go round the end, and the first paper comes into sight.
  await last.locator('[data-role="name"]').focus();
  await page.keyboard.press('ArrowRight');
  await expect(paper(page, FIRST)).toBeInViewport({ ratio: 0.6 });

  const search = page.getByRole('searchbox', { name: 'Search the Trash' });
  await search.fill('tent');
  await expect(weeks).toBeHidden();
  await expect(tray(page).locator('.td-p')).toHaveCount(1);
  await expect(search).toBeFocused();
  await search.fill('');
  await expect(weeks).toBeVisible();
});

test('with a mouse, a wide window shows a full tray whole, and what had the focus does not lose it to nothing', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A finger sweeps it at any width');
  await page.setViewportSize({ width: 820, height: 1180 });
  await open(page, Array.from({ length: 20 }, (_, i) => 30 - Math.floor(i * 1.5)));
  const weeks = page.getByRole('group', { name: 'Days left' });
  await weeks.getByRole('button', { name: 'Last week' }).focus();
  await page.setViewportSize({ width: 1180, height: 820 });
  await expect(weeks).toBeHidden();
  await expect(tray(page).locator('.td-p button:focus')).toHaveCount(1);
});

test.describe('a tablet lying down', () => {
  test.use({ viewport: { width: 1180, height: 820 }, hasTouch: true, isMobile: true });

  test('sweeps a tray too full for titles, and only that', async ({ page }) => {
    await open(page, Array.from({ length: 20 }, (_, i) => 30 - Math.floor(i * 1.5)), { first: 'Tent poles' });
    const weeks = page.getByRole('group', { name: 'Days left' });
    await expect(tray(page).locator('.td-cap button')).toHaveCount(20);
    await weeks.getByRole('button', { name: 'Last week' }).tap();
    await expect(paper(page, FIRST + 19)).toBeInViewport({ ratio: 0.6 });
    await noSidewaysScroll(page);
    await page.getByRole('searchbox', { name: 'Search the Trash' }).fill('tent');
    await expect(weeks).toBeHidden();
    await expect(paper(page, FIRST)).toBeVisible();
  });

  for (const [count, swept] of [[14, true], [11, false]]) {
    test(`${swept ? 'sweeps' : 'shows whole'} a tray of ${count} days, and covers no part of a Put back`, async ({ page }) => {
      await open(page, Array.from({ length: count }, (_, i) => 30 - Math.floor(i * (30 / (count - 1)))));
      await expect(tray(page).locator('.td-day')).toHaveCount(count);
      await expect(page.getByRole('group', { name: 'Days left' })).toBeVisible({ visible: swept });
      const covered = await tray(page).getByRole('button', { name: /^Put back/ }).evaluateAll((all) => all.filter((b) => {
        b.scrollIntoView({ block: 'nearest', inline: 'center' });
        const box = b.getBoundingClientRect();
        return !b.contains(document.elementFromPoint(box.right - 3, box.top + box.height / 2));
      }).map((b) => b.getAttribute('aria-label')));
      expect(covered).toEqual([]);
    });
  }
});

test('one tap on the Put back of a paper cut off at the edge of a swept tray puts it back', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'A finger’s');
  await trashAs(page);
  await page.goto('/#/trash');
  const cut = tray(page).getByRole('button', { name: 'Put back Under-12s fixtures 17 Nov 2026' });
  // Its first 30 pixels are in sight.
  await cut.evaluate((b) => {
    const run = b.closest('.td-run');
    run.scrollLeft += b.getBoundingClientRect().left + 30 - run.getBoundingClientRect().right;
  });
  const box = await cut.boundingBox();
  await page.touchscreen.tap(box.x + 15, box.y + box.height / 2);
  await expect(page.locator('.toast')).toContainText('is back in');
  await expect(cut).toHaveCount(0);
});

test('titles never lie over each other while the papers close up', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A phone’s papers keep their widths');
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await trashAs(page);
  await page.goto('/#/trash');
  await expect(page.locator('.td-settled')).toBeVisible();
  await page.evaluate(() => {
    window.over = new Set();
    const look = () => {
      const all = [...document.querySelectorAll('.td-cap button')].map((b) => ({ text: b.textContent, box: b.getBoundingClientRect() }));
      all.forEach((a, i) => all.slice(i + 1).forEach((b) => {
        if (a.box.left < b.box.right - 1 && b.box.left < a.box.right - 1) window.over.add(`${a.text} / ${b.text}`);
      }));
      requestAnimationFrame(look);
    };
    look();
  });
  await pressPutBack(tray(page).getByRole('button', { name: 'Put back Under-12s fixtures 17 Nov 2026' }));
  await expect(tray(page).locator('.td-cap')).toHaveCount(10);
  await page.locator('.td-tray').evaluate((el) => Promise.allSettled(el.getAnimations({ subtree: true }).map((a) => a.finished)));
  expect(await page.evaluate(() => [...window.over])).toEqual([]);
});

test('the title of the next paper turns amber for the keyboard, not after a press', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  const titleOf = (i) => tray(page).locator(`.td-cap button[data-for="${FIRST + i}"]`);
  await pressPutBack(tray(page).getByRole('button', { name: 'Put back Under-12s fixtures 17 Nov 2026' }));
  await page.mouse.move(0, 0);
  await expect(paper(page, FIRST + 7).locator('[data-role="name"]')).toBeFocused();
  const plain = await titleOf(10).evaluate((el) => getComputedStyle(el).color);
  await expect(titleOf(7)).toHaveCSS('color', plain);
  await page.keyboard.press('ArrowRight');
  await expect(titleOf(8)).not.toHaveCSS('color', plain);
});

test('a second press where a paper was just put back with the mouse puts no other one back', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A mouse’s');
  await trashAs(page);
  let restored = 0;
  page.on('request', (r) => { if (r.url().endsWith('/restore')) restored++; });
  await page.goto('/#/trash');
  const button = paper(page, FIRST).locator('.td-back');
  await paper(page, FIRST).hover({ position: { x: 20, y: 50 } });
  const box = await button.boundingBox();
  const at = [box.x + box.width / 2, box.y + box.height / 2];
  await page.mouse.click(...at);
  await expect(paper(page, FIRST)).toHaveCount(0);
  await expect(paper(page, FIRST + 1).locator('.td-back')).toHaveCSS('opacity', '0');
  await page.mouse.click(...at);
  // The press lands on the paper instead, which grows. The button comes back once the pointer has moved.
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(restored).toBe(1);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.mouse.move(at[0] + 4, at[1]);
  await expect(paper(page, FIRST + 1).locator('.td-back')).toHaveCSS('opacity', '1');
});

test('a put back that fails leaves the button under the still pointer', async ({ page, isMobile, expectError }) => {
  test.skip(isMobile, 'A mouse’s');
  await trashAs(page, 'put-fails');
  expectError(500, `/api/documents/${FIRST}/restore`);
  await page.goto('/#/trash');
  await paper(page, FIRST).hover({ position: { x: 20, y: 50 } });
  const button = paper(page, FIRST).locator('.td-back');
  await button.click();
  await expect(page.locator('.toast.bad')).toBeVisible();
  await expect(button).toHaveCSS('opacity', '1');
});

test('a paper reached by Next in a grown paper opened by its address is brought into sight on Close', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'A finger’s');
  await trashAs(page, '', { count: 20 });
  await page.goto(`/#/trash?paper=${FIRST}`);
  const next = page.getByRole('button', { name: 'Next paper' });
  for (let i = 0; i < 9; i++) await next.tap();
  await page.getByRole('button', { name: 'Close' }).tap();
  const focused = tray(page).locator('[data-role="name"]:focus');
  await expect(focused).toHaveCount(1);
  await expect(focused).toBeInViewport({ ratio: 0.6 });
});

for (const [width, height, days] of [
  [844, 390, [30, 25, 10, 25, 8, 10, 27, 26, 26]],
  [1000, 700, [23, 28, 23, 29, 25, 30, 30]],
  [1100, 750, [28, 11, 3, 28, 11, 11, 11, 12, 12, 11, 3, 3, 28, 12, 9, 2, 9, 28, 28]],
  [1280, 800, [9, 3, 1, 9, 13, 11, 5, 3, 15, 3, 9, 12, 11, 12, 21, 12]],
]) {
  test(`days clumped into piles keep their tabs inside the tray at ${width} wide`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await open(page, days);
    await noSidewaysScroll(page);
    const from = await left(tray(page));
    const tabs = await page.locator('.td-tab').evaluateAll((all) => all.filter((t) => t.checkVisibility()).map((t) => t.getBoundingClientRect().left));
    expect(Math.min(...tabs)).toBeGreaterThanOrEqual(from - 7);
  });
}

test.describe('a tablet turned from upright to lying', () => {
  test.use({ viewport: { width: 820, height: 1180 }, hasTouch: true, isMobile: true });

  test('keeps the focus on its paper', async ({ page }) => {
    const made = await trashAs(page);
    // Nine papers: enough for a pile while upright, too few for the tray to sweep.
    made.papers().splice(3, 2);
    await page.goto('/#/trash');
    // Three papers of a day are a pile while upright.
    await expect(paper(page, FIRST + 2)).toHaveClass(/td-pile/);
    await paper(page, FIRST + 2).locator('[data-role="name"]').focus();
    const on = () => page.evaluate(() => document.activeElement.closest('.td-p')?.dataset.id);
    const was = await on();
    await page.setViewportSize({ width: 1180, height: 820 });
    await expect(page.locator('.td-pile')).toHaveCount(0);
    expect(await on()).toBe(was);
    await paper(page, FIRST).locator('[data-role="name"]').focus();
    await page.setViewportSize({ width: 820, height: 1180 });
    await expect(paper(page, FIRST + 2)).toHaveClass(/td-pile/);
    await expect(paper(page, FIRST + 2).locator('[data-role="name"]')).toBeFocused();
  });
});

test.describe('a screen that cannot hover', () => {
  test.use({ hasTouch: true, isMobile: true });

  test('turns no title amber for a pointer the engine makes up', async ({ page }) => {
    await trashAs(page);
    await page.goto('/#/trash');
    await expect(paper(page, FIRST)).toBeVisible();
    await paper(page, FIRST).locator('.td-face').dispatchEvent('pointerover', { pointerType: 'mouse' });
    await expect(tray(page).locator(`.td-cap button[data-for="${FIRST}"]`)).not.toHaveClass(/td-hot/);
  });
});

test('papers of one day thrown away on different days say so, and are laid out under the day they go', async ({ page }) => {
  await pictures(page);
  const documents = rows(Array(40).fill(10));
  documents.forEach((d, i) => { d.moved_at = goes(i % 2 ? -20 : -25); });
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents, total: documents.length, seen: 's' } }));
  await page.goto('/#/trash');
  await expect(tray(page).locator('.td-cap')).toContainText('on different days');
  await tray(page).locator('.td-p[data-pile]:not([aria-hidden]) .td-face').press('Enter');
  const day = await page.evaluate(async (iso) => {
    const { dayOf, longDay } = await window.appModule('trash/words.js');
    return longDay(dayOf(iso));
  }, documents[0].goes_at);
  await expect(page.locator('.td-laid').getByRole('heading')).toHaveText(`Goes on ${day}`);
});
