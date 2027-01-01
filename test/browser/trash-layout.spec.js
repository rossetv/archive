const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { trashAs, tray, pressPutBack } = require('./support/trash');

test.use({ standinFlags: ['-household', '-trash', '11'] });

const box = (loc) => loc.boundingBox();
const page_ = (page) => page.locator('.td-page');
const folds = (page) => page.locator('.td-folds');

// The width a page has in its window, which is less where a scrollbar takes room. Not clientWidth: it leaves out the
// room kept for a scrollbar that is not shown.
const room = (page) => page.evaluate(() => document.body.getBoundingClientRect().width);

// The page once its folders stand, at a window of this width.
async function at(page, width, state = '') {
  await page.setViewportSize({ width, height: 890 });
  await trashAs(page, state);
  await page.goto('/#/trash');
  await expect(folds(page).locator('.td-fold').first()).toBeVisible();
}

test.describe('the frame', () => {
  test.beforeEach(({ page }) => test.skip(page.viewportSize().width < 700, 'sets its own widths'));

  test('at 1440 the column is 1240, Empty Trash ends the heading and the folders take the whole width', async ({ page }) => {
    await at(page, 1440);
    await expect(tray(page).locator('.td-p').first()).toBeVisible();
    const col = await box(page_(page));
    expect(col.width).toBe(1240);
    const heading = await box(page.getByRole('heading', { level: 1 }));
    expect(heading.y).toBeLessThan(100);
    const empty = await box(page.getByRole('button', { name: 'Empty Trash…' }));
    expect(empty.x + empty.width).toBeCloseTo(col.x + col.width, 0);
    expect(empty.y).toBeLessThan(heading.y + heading.height);
    const first = await box(folds(page).locator('.td-fold').first());
    const last = await box(folds(page).locator('.td-fold').last());
    expect(first.width).toBe(200);
    expect(first.x).toBeCloseTo(col.x, 0);
    expect(last.x + last.width).toBeCloseTo(col.x + col.width, 0);
  });

  for (const width of [1100, 800]) {
    test(`at ${width} the folders stand in one row under the tray, across the column`, async ({ page }) => {
      await at(page, width);
      const col = await box(page_(page));
      const t = await box(tray(page));
      const f = await box(folds(page));
      expect(col.width).toBe((await room(page)) - 48);
      expect(t.y + t.height).toBeLessThanOrEqual(f.y);
      expect(f.width).toBeCloseTo(col.width, 0);
      const feet = await folds(page).locator('.td-fold').evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().bottom)));
      expect(new Set(feet).size).toBe(1);
    });
  }

  test('no width from 390 to 1920 scrolls sideways, also with a day laid out, empty and failed', async ({ page, expectError }) => {
    await at(page, 1440);
    for (const width of [390, 700, 1000, 1287, 1288, 1920]) {
      await page.setViewportSize({ width, height: 890 });
      await noSidewaysScroll(page);
    }
    // The made-up papers have no pictures to lay out.
    await page.route(/\/api\/documents\/9\d{4}\/(thumb|pages)/, (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="21" height="30"/>' }));
    const day = await page.evaluate(async () => (await window.appModule('trash/words.js')).dayOf(new Date(Date.now() + 29 * 86_400_000).toISOString()));
    await page.goto(`/#/trash?day=${day}`);
    await expect(page.locator('.td-laid .td-p')).toHaveCount(2);
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 890 });
      await noSidewaysScroll(page);
    }
    expectError(500, '/api/trash');
    // Left before its answers go: pictures it still waits for would be asked of the server, which has no such papers.
    for (const state of ['failed', 'loading']) {
      await page.goto('about:blank');
      await page.unrouteAll({ behavior: 'ignoreErrors' });
      await trashAs(page, state);
      await page.goto('/#/trash');
      await expect(page.locator(state === 'failed' ? '.td-broken' : '.td-waiting')).toBeVisible();
      await noSidewaysScroll(page);
    }
    await page.goto('about:blank');
    await page.unrouteAll({ behavior: 'ignoreErrors' });
    await trashAs(page, '', { count: 0 });
    await page.goto('/#/trash');
    await expect(page.getByText('Nothing in the Trash')).toBeVisible();
    await noSidewaysScroll(page);
  });
});

test('on a phone the folders stand under the tray, two across, and emptying comes last', async ({ page }) => {
  await at(page, 390);
  // Measured together and again until they stand: a folder is drawn anew as its count and first pages arrive.
  await expect(async () => {
    const [t, f, one, two, empty] = await Promise.all([tray(page), folds(page), folds(page).locator('.td-fold').first(),
      folds(page).locator('.td-fold').nth(1), page.getByRole('button', { name: 'Empty Trash…' })].map(box));
    expect(t.y + t.height).toBeLessThanOrEqual(f.y);
    expect(one.y).toBe(two.y);
    expect(two.x).toBeGreaterThan(one.x + one.width);
    expect(empty.y).toBeGreaterThanOrEqual(f.y + f.height);
  }).toPass();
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

// How each flight ended: the folder its paper was in then, and whether that leaned open.
const flights = (page) => page.evaluate(() => {
  window.landed = [];
  new MutationObserver((changes) => {
    for (const flyer of changes.flatMap((c) => [...c.addedNodes]).filter((n) => n.classList?.contains('td-flyer'))) {
      const { src } = flyer;
      flyer.getAnimations()[0]?.finished.then(() => {
        const card = flyer.isConnected && flyer.closest('.td-fold');
        window.landed.push({ src: src.match(/documents\/(\d+)/)[1], in: card && card.dataset.c, open: Boolean(card && card.querySelector('.art-open')), said: card && card.textContent });
      });
    }
  }).observe(document.body, { subtree: true, childList: true });
});
// Keeps each paper where its flight starts until let go, so that no check comes after it has landed.
const holdFlights = (page) => page.evaluate(() => {
  const held = new Map();
  const watch = new MutationObserver(() => {
    for (const flyer of document.querySelectorAll('.td-flyer')) {
      const [flight] = flyer.getAnimations();
      // The picture of a page on its way out has a flyer that does not fly.
      if (!flight || held.has(flyer)) continue;
      flight.pause();
      held.set(flyer, flight);
    }
  });
  watch.observe(document.body, { subtree: true, childList: true });
  window.letFly = () => {
    watch.disconnect();
    held.forEach((flight) => flight.play());
  };
});
const landed = (page) => page.evaluate(() => window.landed);
const backButton = (page, title) => page.getByRole('button', { name: `Put back ${title}` });

test('a paper put back lands in its folder, which leans open for it and counts it once it is in', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  const car = folds(page).locator('.td-fold[data-c="2"]');
  await expect(car).toHaveAttribute('aria-label', 'Car, 17 papers');
  await flights(page);
  await pressPutBack(backButton(page, 'Car service receipt Jan 2023'));
  await expect.poll(() => landed(page)).toEqual([{ src: '90000', in: '2', open: true, said: 'Car17 papers' }]);
  await expect(car).toHaveAttribute('aria-label', 'Car, 18 papers');
  await expect(car).toHaveText('Car18 papers');
  await nothingLeft(page);
});

test('a paper on its way is not lost when another lands', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  const household = folds(page).locator('.td-fold[data-c="1"]');
  await expect(household).toHaveAttribute('aria-label', 'Household, 84 papers');
  await flights(page);
  // Held from before the press: a flight can be over before the test first looks.
  await holdFlights(page);
  await pressPutBack(backButton(page, HOUSEHOLD[0]));
  await expect(page.locator('.td-flyer')).toHaveCount(1);
  // Ahead of the second, so that it lands first.
  await page.evaluate(() => { document.querySelector('.td-flyer').getAnimations()[0].currentTime = 300; });
  // A still pointer is offered no button after a put back.
  await page.mouse.move(0, 0);
  await pressPutBack(backButton(page, HOUSEHOLD[1]));
  await expect(page.locator('.td-flyer')).toHaveCount(2);
  await page.evaluate(() => window.letFly());
  await expect.poll(() => landed(page)).toMatchObject([{ in: '1', open: true }, { in: '1', open: true }]);
  await expect(household).toHaveAttribute('aria-label', 'Household, 86 papers');
  await nothingLeft(page);
});

test('a paper of a laid-out day flies home too, though the day hides the folders', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  await expect(folds(page).locator('.td-fold').first()).toBeVisible();
  const day = await page.evaluate(async () => (await window.appModule('trash/words.js')).dayOf(new Date(Date.now() + 30 * 86_400_000).toISOString()));
  await page.evaluate((d) => { location.hash = `#/trash?day=${d}`; }, day);
  await expect(page.locator('.td-laid')).toBeVisible();
  await flights(page);
  await page.evaluate(() => new MutationObserver(() => {
    window.counted = document.querySelector('.td-rise small')?.textContent ?? window.counted;
  }).observe(document.body, { subtree: true, childList: true, characterData: true }));
  // It goes 240 ms after the paper is in, and a busy machine may take longer to read the new count.
  await page.evaluate(() => {
    const wait = window.setTimeout;
    window.setTimeout = (fn, ms, ...rest) => {
      const go = () => (window.counted === '85 papers' ? fn() : wait(go, 20));
      return ms === 240 ? wait(go, ms) : wait(fn, ms, ...rest);
    };
  });
  await pressPutBack(backButton(page, HOUSEHOLD[0]));
  await expect.poll(() => landed(page)).toMatchObject([{ in: '1', open: true }]);
  await expect(page.locator('.td-rise')).toHaveCount(0);
  expect(await page.evaluate(() => window.counted)).toBe('85 papers');
});

test('a folder that rose for a paper stays until it is in, however slowly the machine flies it', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  await expect(folds(page).locator('.td-fold').first()).toBeVisible();
  await page.evaluate(async () => { location.hash = `#/trash?day=${(await window.appModule('trash/words.js')).dayOf(new Date(Date.now() + 29 * 86_400_000).toISOString())}`; });
  await expect(page.locator('.td-laid')).toBeVisible();
  await flights(page);
  await page.evaluate(() => new MutationObserver((_, watch) => {
    const flyer = document.querySelector('.td-rise .td-flyer');
    if (!flyer) return;
    watch.disconnect();
    flyer.getAnimations()[0].playbackRate = 0.5;
  }).observe(document.body, { subtree: true, childList: true }));
  await pressPutBack(backButton(page, 'Car insurance quote Nov 2026'));
  await expect.poll(() => landed(page)).toMatchObject([{ in: '2', open: true }]);
  await expect(page.locator('.td-rise')).toHaveCount(0);
});

test('leaving while a paper flies leaves nothing of it on the next page', async ({ page }) => {
  await trashAs(page);
  await page.goto('/#/trash');
  await expect(folds(page).locator('.td-fold').first()).toBeVisible();
  await holdFlights(page);
  await pressPutBack(backButton(page, HOUSEHOLD[0]));
  await expect(page.locator('.td-flyer')).toHaveCount(1);
  expect(await page.evaluate(() => new Promise((done) => {
    new MutationObserver((_, watch) => {
      if (document.querySelector('.td-page')) return;
      watch.disconnect();
      done(document.querySelectorAll('.td-flyer, .td-rise').length);
    }).observe(document.body, { subtree: true, childList: true });
    location.hash = '#/library';
  }))).toBe(0);
});

test.describe('the foot', () => {
  test.beforeEach(({ page }) => test.skip(page.viewportSize().width < 700, 'sets its own widths'));

  test('with the last paper gone, the message still stands clear of the folders', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await trashAs(page, '', { count: 1 });
    await page.goto('/#/trash');
    await pressPutBack(backButton(page, 'Car service receipt Jan 2023'));
    const message = page.locator('.toast', { hasText: 'is back in Car' });
    await expect(message).toBeVisible();
    await expect(page.locator('.td-page > .bar')).toHaveCount(0);
    const right = await box(page_(page)).then((b) => b.x + b.width);
    await expect.poll(async () => { const b = await box(message); return b.x + b.width; }).toBeCloseTo(right, 0);
    const feet = await box(folds(page));
    expect((await box(message)).y).toBeGreaterThanOrEqual(feet.y + feet.height);
  });

  test('in a very large window the search bar is as large as in any other, and a message stands clear of it', async ({ page }) => {
    await at(page, 1440);
    const bar = page.locator('.td-page > .bar');
    const size = async () => { const b = await box(bar); return [b.width, b.height].map(Math.round); };
    const usual = await size();
    await page.setViewportSize({ width: 2560, height: 1440 });
    await expect.poll(async () => (await box(page_(page))).width).toBeCloseTo(1640, 0);
    expect(await size()).toEqual(usual);
    const middle = await box(bar);
    const wide = await room(page);
    expect(middle.x + middle.width / 2).toBeCloseTo(wide / 2, 0);
    // It rises into its place as the page opens.
    await expect.poll(async () => { const b = await box(bar); return Math.abs(b.y + b.height - 1420); }).toBeLessThan(3);
    await pressPutBack(backButton(page, HOUSEHOLD[0]));
    const message = page.locator('.toast', { hasText: 'is back in Household' });
    await expect(message).toBeVisible();
    await expect.poll(async () => { const b = await box(message); return b.x + b.width; }).toBeCloseTo(wide / 2 + 820, 0);
    expect((await box(message)).x).toBeGreaterThan(middle.x + middle.width);
  });
});

test.describe('going home', () => {
  test.beforeEach(({ page }) => test.skip(page.viewportSize().width < 700, 'the folder is in sight on a wide window'));

  test('each paper goes in behind the front of its folder, which stays open until the last is in', async ({ page }) => {
    await at(page, 1440);
    for (const title of HOUSEHOLD) await page.getByRole('checkbox', { name: `Select ${title}` }).click();
    await watch(page);
    // Both can land between two frames of a busy machine, so the second waits until the first is seen to be in.
    await holdFlights(page);
    await page.getByRole('button', { name: 'Put 2 back' }).click();
    await expect.poll(() => page.evaluate(() => window.seen.most)).toBe(2);
    await page.evaluate(() => { document.querySelector('.td-flyer').getAnimations()[0].play(); });
    await expect.poll(() => page.evaluate(() => window.seen.landedWhileOpen)).toBe(true);
    await page.evaluate(() => window.letFly());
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
    await pressPutBack(paper.getByRole('button', { name: /^Put back / }));
    const setOff = await (await page.waitForFunction(() => window.setOff)).jsonValue();
    for (const side of ['x', 'y', 'width']) expect(Math.abs(setOff[side] - stood[side])).toBeLessThan(6);
  });

  test('the message waits for the paper to land, and is said also when the page is left meanwhile', async ({ page }) => {
    await at(page, 1440);
    const said = page.locator('.toast .msg', { hasText: 'is back in Household' });
    await holdFlights(page);
    await pressPutBack(page.getByRole('button', { name: `Put back ${HOUSEHOLD[0]}` }));
    await expect(page.locator('.td-flyer')).toHaveCount(1);
    expect(await said.count()).toBe(0);
    await page.evaluate(() => window.letFly());
    await expect(said).toBeVisible();
    await nothingLeft(page);
    await holdFlights(page);
    await page.mouse.move(0, 0);
    await pressPutBack(page.getByRole('button', { name: `Put back ${HOUSEHOLD[1]}` }));
    await expect(page.locator('.td-flyer')).toHaveCount(1);
    await page.evaluate(() => { location.hash = '#/library'; });
    await expect(page_(page)).toHaveCount(0);
    await page.evaluate(() => window.letFly());
    await expect(said.filter({ hasText: HOUSEHOLD[1] })).toBeVisible();
  });

  test('with less motion the folder shows its edge for a moment, also when its count is drawn anew', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await at(page, 1440);
    await page.route('**/api/facets', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), collection: [{ value: '1', name: 'Household', count: 85 }] } });
    });
    // The edge shows for a moment only, which a slow machine may miss by looking.
    await page.evaluate(() => {
      new MutationObserver(() => { window.edge ||= Boolean(document.querySelector('.td-folds .td-fold[data-c="1"] .art-open')); })
        .observe(document.body, { subtree: true, childList: true, attributeFilter: ['class'] });
    });
    await pressPutBack(page.getByRole('button', { name: `Put back ${HOUSEHOLD[0]}` }));
    const card = page.locator('.td-folds .td-fold[data-c="1"]');
    await expect(card).toHaveAttribute('aria-label', 'Household, 85 papers');
    await expect.poll(() => page.evaluate(() => window.edge)).toBe(true);
    await expect(page.locator('.td-flyer')).toHaveCount(0);
    await nothingLeft(page);
  });
});
