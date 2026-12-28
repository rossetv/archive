const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');
const rows = (page) => page.locator('#results .entry');

// Answers every picture with a dot, and returns the addresses asked for, as "1/thumb?w=240". Playwright turns the
// browser's cache off for a page with a route, so Chromium asks again for a picture that is drawn anew.
async function pictures(page) {
  const asked = [];
  await page.route(/\/api\/documents\/\d+\/(thumb|pages\/)/, (route) => {
    asked.push(route.request().url().split('/api/documents/')[1]);
    return route.fulfill({ contentType: 'image/png', body: PNG });
  });
  return asked;
}
const thumbs = (asked) => asked.filter((u) => u.includes('/thumb'));
const widths = (asked) => [...new Set(thumbs(asked).map((u) => u.split('/thumb')[1]))];

// A list of made-up documents, answered a page at a time as the server does.
async function madeUp(page, count, each = () => ({})) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const [like] = documents;
  const all = Array.from({ length: count }, (_, i) => ({ ...like, id: 1000 + i, title: `Letter ${i}`, status: 'ready', cause: undefined, ...each(i) }));
  const answer = (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, sort: 'newest', next_cursor: to < all.length ? String(to) : '' } });
  };
  await page.route(/\/api\/documents\?/, answer);
  return { all, answer };
}

async function showAll(page, count) {
  for (let n = 60; n < count; n += 60) {
    await page.locator('#results .more-row button').click();
    await expect(rows(page)).toHaveCount(Math.min(count, n + 60));
  }
}

test('a row asks for the small picture, once, and none for a locked file', async ({ page }) => {
  const asked = await pictures(page);
  await madeUp(page, 3, (i) => (i === 1 ? { status: 'needs', cause: 'locked' } : {}));
  await page.goto('/#/library');
  await expect(page.locator('#results .thumb.has-image')).toHaveCount(2);
  expect(thumbs(asked).filter((u) => u.startsWith('100')).sort()).toEqual(['1000/thumb?w=240', '1002/thumb?w=240']);
});

for (const [density, width] of [[1, '?w=240'], [2, '']]) {
  test.describe(`at density ${density}`, () => {
    test.use({ deviceScaleFactor: density, viewport: { width: 1440, height: 900 } });

    test('a tile asks for the picture that covers it', async ({ page }) => {
      const asked = await pictures(page);
      await madeUp(page, 3);
      await page.goto('/#/library?view=grid');
      await expect(page.locator('#results .cards .thumb.has-image')).toHaveCount(3);
      expect(widths(asked)).toEqual([width]);
      expect(thumbs(asked)).toHaveLength(3);
    });
  });
}

test.describe('a window that grows', () => {
  test.use({ deviceScaleFactor: 1, viewport: { width: 1440, height: 900 } });

  test('tiles ask again only for a sharper picture', async ({ page }) => {
    const asked = await pictures(page);
    await madeUp(page, 2);
    await page.goto('/#/library?view=grid');
    await expect(page.locator('#results .cards .thumb.has-image')).toHaveCount(2);
    // One tile to a line is wider than 240.
    await page.setViewportSize({ width: 320, height: 700 });
    await expect.poll(() => widths(asked)).toEqual(['?w=240', '']);
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(page.locator('#results .cards .thumb.has-image')).toHaveCount(2);
    expect(thumbs(asked).filter((u) => u === '1000/thumb?w=240')).toHaveLength(1);
    await page.getByRole('button', { name: 'List' }).click();
    await page.getByRole('button', { name: 'Grid' }).click();
    await expect(page.locator('#results .cards .thumb.has-image')).toHaveCount(2);
    expect(widths(asked)).toEqual(['?w=240', '']);
  });

  test('the preview asks for the page at the width it shows', async ({ page }) => {
    const asked = await pictures(page);
    const pages = () => asked.filter((u) => u.includes('/pages/'));
    await madeUp(page, 2);
    await page.goto('/#/library');
    await expect(page.getByRole('complementary', { name: 'Preview' }).getByRole('img', { name: /^Page 1 of/ })).toBeVisible();
    // The rows' own pictures too: one asked for as the test ends would go to the server, which has no such document.
    await expect(page.locator('#results .thumb.has-image')).toHaveCount(2);
    expect(pages()).toEqual(['1000/pages/1?w=480']);
    await page.setViewportSize({ width: 2000, height: 1000 });
    await page.evaluate(() => dispatchEvent(new Event('resize')));
    expect(pages()).toEqual(['1000/pages/1?w=480']);
  });
});

test.describe('the preview on a dense screen', () => {
  test.use({ deviceScaleFactor: 2, viewport: { width: 2560, height: 1440 } });

  test('asks for one large page and no small picture first', async ({ page }) => {
    const asked = await pictures(page);
    await madeUp(page, 1);
    await page.goto('/#/library?view=grid');
    await expect(page.getByRole('complementary', { name: 'Preview' }).getByRole('img', { name: /^Page 1 of/ })).toBeVisible();
    await expect(page.locator('#results .cards .thumb.has-image')).toHaveCount(1);
    expect(asked.filter((u) => u.startsWith('1000/')).sort()).toEqual(['1000/pages/1?w=1200', '1000/thumb']);
  });
});

test('a long list comes back with its pages asked for side by side', async ({ page }) => {
  await pictures(page);
  const { answer } = await madeUp(page, 420);
  await page.goto('/#/library');
  await showAll(page, 420);
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(rows(page)).toHaveCount(0);

  const held = [];
  await page.unroute(/\/api\/documents\?/);
  await page.route(/\/api\/documents\?/, (route) => { held.push(route); });
  await page.goBack();
  // All sent before any has been answered.
  await expect.poll(() => held.length).toBe(3);
  await Promise.all(held.map(answer));
  await expect(rows(page)).toHaveCount(420);
});

test('a reload keeps the row being read where it was, whatever the rows above stand at', async ({ page }) => {
  await pictures(page);
  await madeUp(page, 120, (i) => (i % 3 ? {} : { match: { text: 'a long line of the words that were found '.repeat(6), ranges: [], page: 1 } }));
  await page.goto('/#/library');
  await showAll(page, 120);
  const read = page.locator('#results .entry[data-id="1090"]');
  // The rows that come into view take their own heights a frame or two after the scroll.
  await read.evaluate((el) => new Promise((done) => {
    scrollTo(0, el.getBoundingClientRect().top + scrollY - 200);
    requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done)));
  }));
  const top = () => read.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await top();
  await page.reload();
  await expect(rows(page)).toHaveCount(120);
  // To the pixel a scroll position rounds to.
  await expect.poll(async () => Math.abs(await top() - before)).toBeLessThanOrEqual(1);
});

test.describe('a grid that narrows before its pictures have all come', () => {
  test.use({ deviceScaleFactor: 1, viewport: { width: 1440, height: 900 } });

  test('asks for the sharper picture only as a tile comes near, and leaves none blank', async ({ page }) => {
    const asked = await pictures(page);
    await madeUp(page, 100);
    await page.goto('/#/library?view=grid');
    await showAll(page, 100);
    await page.setViewportSize({ width: 320, height: 700 });
    // One from the middle, which no scroll had come near: it had no picture yet.
    const far = page.locator('#results .cards .entry[data-id="1030"]');
    await far.scrollIntoViewIfNeeded();
    await expect(far.locator('.thumb')).toHaveClass(/has-image/);
    await expect(far.locator('.thumb img')).toHaveCount(1);
    await expect(far.locator('.thumb img')).toHaveCSS('opacity', '1');
    // The tiles never scrolled to are not asked about.
    expect(thumbs(asked).filter((u) => u.endsWith('/thumb')).length).toBeLessThan(60);
  });
});

test.describe('the preview as its window grows', () => {
  test.use({ deviceScaleFactor: 2, viewport: { width: 1440, height: 900 } });
  const shot = (page) => page.getByRole('complementary', { name: 'Preview' }).locator('.paper.shot');
  const picture = { contentType: 'image/png', body: PNG };

  // Holds every page asked for, by its width, until the test answers it.
  async function heldPages(page) {
    const held = {};
    await madeUp(page, 1);
    await page.route(/\/thumb/, (route) => route.fulfill({ status: 204 }));
    await page.route(/\/pages\//, (route) => { held[new URL(route.request().url()).searchParams.get('w')] = route; });
    // The page's load waits for the held picture.
    await page.goto('/#/library', { waitUntil: 'commit' });
    await expect.poll(() => Object.keys(held)).toEqual(['800']);
    return held;
  }
  const grow = async (page, held) => {
    await page.setViewportSize({ width: 2560, height: 1440 });
    await expect.poll(() => Boolean(held['1200'])).toBe(true);
  };

  test('a coarse page arriving late does not replace the sharp one', async ({ page }) => {
    const held = await heldPages(page);
    await grow(page, held);
    await held['1200'].fulfill(picture);
    await expect(shot(page).locator('img.ready')).toHaveAttribute('src', /w=1200$/);
    const late = page.waitForEvent('requestfinished', (r) => r.url().endsWith('w=800'));
    await held['800'].fulfill(picture).catch(() => {});
    await late;
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => setTimeout(done, 100))));
    await expect(shot(page).locator('img')).toHaveAttribute('src', /w=1200$/);
  });

  test('a page arriving after the sharper one failed is shown', async ({ page, expectError }) => {
    const held = await heldPages(page);
    await grow(page, held);
    expectError(422, '/api/documents/1000/pages/1');
    const failed = page.waitForEvent('requestfinished', (r) => r.url().endsWith('w=1200'));
    await held['1200'].fulfill({ status: 422, body: '' });
    await failed;
    await held['800'].fulfill(picture);
    await expect(shot(page).locator('img.ready')).toHaveAttribute('src', /w=800$/);
    await expect(shot(page).getByRole('alert')).toHaveCount(0);
  });

  test('the page shown stays, unmarked, while a sharper one comes and when that fails', async ({ page, expectError }) => {
    const held = await heldPages(page);
    await held['800'].fulfill(picture);
    await expect(shot(page).locator('img.ready')).toHaveCount(1);
    await grow(page, held);
    await expect(shot(page).getByRole('status')).toHaveCount(0);
    expectError(422, '/api/documents/1000/pages/1');
    await held['1200'].fulfill({ status: 422, body: '' });
    await expect(shot(page).locator('img')).toHaveCount(1);
    await expect(shot(page).getByRole('img', { name: /^Page 1 of/ })).toHaveAttribute('src', /w=800$/);
    await expect(shot(page).getByRole('alert')).toHaveCount(0);
  });
});

test.describe('the preview as another document is chosen', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  // With no route set: the small picture is the row's, which the browser has only while its cache is on.
  test('shows its small picture and nothing of the one before until its page comes', async ({ page }) => {
    await page.goto('/#/library');
    const preview = page.getByRole('complementary', { name: 'Preview' });
    await expect(preview.locator('.paper.shot img.ready')).toBeVisible();
    const before = await preview.locator('.paper.shot').getAttribute('data-src');
    const id = await page.locator('#results .entry:not(.current)', { has: page.locator('.thumb.has-image') }).first().getAttribute('data-id');
    expect(before).not.toContain(`/${id}/`);

    // What the preview shows of the other document, at every change from the first.
    await page.evaluate((from) => {
      window.states = [];
      new MutationObserver(() => {
        const paper = document.querySelector('.paper.shot');
        if (!paper || paper.dataset.src === from) return;
        const shown = [...paper.querySelectorAll('img')].filter((i) => getComputedStyle(i).opacity !== '0').map((i) => i.getAttribute('src').split('?')[0]);
        window.states.push({ come: Boolean(paper.querySelector('img.ready')), shown });
      }).observe(document.body, { childList: true, subtree: true });
    }, before);
    await page.locator(`#results .entry[data-id="${id}"]`).click();
    await expect(preview.locator(`.paper.shot img.ready[src^="/api/documents/${id}/pages/"]`)).toBeVisible();
    await expect(preview.locator('.paper.shot img')).toHaveCount(1);
    const states = await page.evaluate(() => window.states);
    expect(states[0].come).toBe(false);
    for (const { shown } of states.filter((s) => !s.come)) expect(shown).toEqual([`/api/documents/${id}/thumb`]);
    expect(states.flatMap((s) => s.shown).filter((src) => !src.startsWith(`/api/documents/${id}/`))).toEqual([]);
  });

  test('shows blank paper and nothing of the one before until its page comes', async ({ page }) => {
    const picture = { contentType: 'image/png', body: PNG };
    let held;
    await madeUp(page, 2);
    await page.route(/\/thumb/, (route) => route.fulfill({ status: 204 }));
    await page.route(/\/1000\/pages\//, (route) => route.fulfill(picture));
    await page.route(/\/1001\/pages\//, (route) => { held = route; });
    await page.goto('/#/library');
    const preview = page.getByRole('complementary', { name: 'Preview' });
    // A picture fading in counts as shown.
    const shown = () => preview.locator('.paper.shot img').evaluateAll(async (all) => {
      await Promise.allSettled(all.flatMap((i) => i.getAnimations()).map((a) => a.finished));
      return all.filter((i) => getComputedStyle(i).opacity !== '0').map((i) => i.getAttribute('src').split('?')[0]);
    });
    await expect(preview.getByRole('img', { name: 'Page 1 of Letter 0' })).toBeVisible();

    await page.locator('#results .entry[data-id="1001"]').click();
    await expect(preview.getByRole('heading', { name: 'Letter 1' })).toBeVisible();
    await expect.poll(() => Boolean(held)).toBe(true);
    expect(await shown()).toEqual([]);

    await held.fulfill(picture);
    await expect.poll(shown).toEqual(['/api/documents/1001/pages/1']);
  });
});

test('a list that arrives once nobody is signed in is not drawn', async ({ page }) => {
  await pictures(page);
  const { answer } = await madeUp(page, 3);
  await page.goto('/#/library');
  await expect(rows(page)).toHaveCount(3);
  let held;
  await page.route(/\/api\/documents\?/, (route) => { held = route; });
  await (await searchBox(page)).fill('water');
  await expect.poll(() => Boolean(held)).toBe(true);
  // What a session ending does, ahead of the move to the sign-in page.
  await page.evaluate(async () => (await window.appModule('shell.js')).setMe(null));
  const finished = page.waitForEvent('requestfinished', (r) => r === held.request());
  await answer(held);
  await finished;
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => setTimeout(done, 100))));
});
