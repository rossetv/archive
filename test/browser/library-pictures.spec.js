// What the papers laid out ask the server for, and which of them stay in the page.
const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');
const cards = (page) => page.locator('.l-open .l-card');
const card = (page, id) => page.locator(`.l-open .l-card[data-id="${id}"]`);
const patch = (page, doc) => page.evaluate(async (d) => (await window.appModule('library/card.js')).patchRow(d), doc);

// Answers every picture with a dot, and returns the addresses asked for, as "1000/thumb".
async function pictures(page, answer = { contentType: 'image/png', body: PNG }) {
  const asked = [];
  await page.route(/\/api\/documents\/\d+\/(thumb|pages\/)/, (route) => {
    // Not where the page only asks whether there is one.
    if (route.request().method() === 'GET') asked.push(route.request().url().split('/api/documents/')[1]);
    return route.fulfill(answer);
  });
  return asked;
}

// A list of made-up papers, answered a page at a time as the server does.
async function madeUp(page, count, each = () => ({})) {
  const { documents: [like] } = await (await page.request.get('/api/documents?limit=1')).json();
  const all = Array.from({ length: count }, (_, i) => ({
    ...like, id: 1000 + i, title: `Letter ${i}`, status: 'ready', cause: undefined,
    date: `2025-${String(12 - Math.floor((i * 12) / count)).padStart(2, '0')}-05`, ...each(i),
  }));
  await page.route(/\/api\/documents\?/, (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = Number(q.get('cursor') || 0);
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, sort: 'newest', next_cursor: to < all.length ? String(to) : '' } });
  });
  return all;
}

// Scrolls to the end until the last of the papers has been fetched.
async function loadAll(page, last) {
  await expect.poll(async () => {
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
    return card(page, last).count();
  }, { timeout: 60_000, intervals: [50] }).toBe(1);
}

test('a picture is asked for only near the window, and none for a locked file', async ({ page }) => {
  const asked = await pictures(page);
  await madeUp(page, 60, (i) => (i === 1 ? { status: 'needs', cause: 'locked' } : {}));
  await page.goto('/#/library?sort=newest');
  await expect(card(page, 1000).locator('img')).toBeAttached();
  await expect(card(page, 1001).locator('.l-card-lock')).toBeAttached();
  expect(asked.some((u) => u.startsWith('1001/'))).toBe(false);
  expect(asked.some((u) => u.startsWith('1059/'))).toBe(false);
  await card(page, 1059).evaluate((el) => el.scrollIntoView());
  await expect(card(page, 1059).locator('img')).toBeAttached();
});

test('a paper still flying in is asked for at the width it is laid out at', async ({ page }) => {
  const asked = await pictures(page);
  await madeUp(page, 3);
  await page.goto('/#/library');
  // Drawn as small as a paper is on its way from what was pressed.
  await page.evaluate(() => {
    const sheet = new CSSStyleSheet();
    sheet.replaceSync('.l-card { scale: .2; }');
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
    location.hash = '#/library?sort=newest';
  });
  // Once it has loaded it has been asked for; one that is only in the page may not have been yet.
  await expect(card(page, 1000).locator('.has-image')).toBeAttached();
  expect(asked.filter((u) => u.startsWith('1000/'))).toEqual(['1000/thumb']);
});

test('a paper with no picture is asked for once, however often its card is drawn', async ({ page }) => {
  const asked = await pictures(page, { status: 204 });
  const [first] = await madeUp(page, 3);
  await page.goto('/#/library?sort=newest');
  await expect.poll(() => asked.filter((u) => u.startsWith('1000/')).length).toBe(1);
  // Answered, and not only asked for.
  await expect(card(page, 1000).locator('img')).toHaveCount(0);
  await expect(card(page, 1000).locator('.l-card-page')).not.toHaveAttribute('data-lost');
  await patch(page, { ...first, title: 'Renamed letter' });
  await expect(card(page, 1000)).toContainText('Renamed letter');
  await expect(card(page, 1000).locator('img')).toHaveCount(0);
  expect(asked.filter((u) => u.startsWith('1000/'))).toHaveLength(1);
});

test('a picture lost to a dropped connection comes back when the connection does', async ({ page, expectError }) => {
  await madeUp(page, 3);
  let dropped = false;
  await page.route(/\/api\/documents\/\d+\/(thumb|pages\/)/, (route) => {
    if (dropped || !route.request().url().includes('/1000/')) return route.fulfill({ contentType: 'image/png', body: PNG });
    dropped = true;
    return route.abort('connectionreset');
  });
  expectError(0, '/api/documents/1000/thumb');
  await page.goto('/#/library?sort=newest');
  await expect.poll(() => dropped).toBe(true);
  await expect(card(page, 1000).locator('img')).toHaveCount(0);
  await page.evaluate(() => dispatchEvent(new Event('online')));
  await expect(card(page, 1000).locator('img')).toBeAttached();
});

test('a picture lost once more, after the server was asked whether there is one, comes back too', async ({ page, expectError }) => {
  const { documents: [{ id }] } = await (await page.request.get('/api/documents?status=ready&limit=1')).json();
  const path = `/api/documents/${id}/thumb`;
  await page.goto('/#/settings');
  await expect(page.locator('.board')).toBeVisible();
  let up = false;
  await page.route(`**${path}`, (route) => {
    // The server's own answer: WebKit records one made up here as if it had never begun.
    if (route.request().method() === 'HEAD') return route.continue();
    return up ? route.fulfill({ contentType: 'image/png', body: PNG }) : route.abort('connectionreset');
  });
  expectError(0, path);
  await page.evaluate(async ([doc, src]) => {
    const { showFirstPage } = await window.appModule('common.js');
    // As the page itself asks where the browser does not say what became of a picture.
    await fetch(src, { method: 'HEAD' });
    window.box = document.body.appendChild(document.createElement('span'));
    window.box.className = 'thumb';
    showFirstPage(window.box, { id: doc });
    window.box.querySelector('img').loading = 'eager';
  }, [id, path]);
  await expect.poll(() => page.evaluate(() => window.box.dataset.lost)).toBe(String(id));
  up = true;
  await page.evaluate(() => dispatchEvent(new Event('online')));
  await expect(page.locator('body > .thumb img')).toBeAttached();
});

test('a paper that has not changed is not drawn again as more come', async ({ page }) => {
  await pictures(page);
  await madeUp(page, 120);
  await page.goto('/#/library?sort=newest');
  await card(page, 1005).evaluate((el) => { el.dataset.untouched = '1'; });
  // Asked for as the end coming near would, without moving away from what is in sight.
  await page.evaluate(async () => (await window.appModule('library/data.js')).load({ more: true }));
  // The far ones may be out of the page, so it is the list that is asked.
  await expect.poll(() => page.evaluate(async () => (await window.appModule('library/state.js')).T.docs.length)).toBe(120);
  await expect(card(page, 1005)).toHaveAttribute('data-untouched', '1');
});

test('more papers coming move nothing that is in sight', async ({ page }) => {
  await pictures(page);
  await madeUp(page, 120);
  await page.goto('/#/library?sort=newest');
  await expect(card(page, 1000)).toBeVisible();
  // To the end, which asks for the next ones.
  const y = await page.evaluate(() => { scrollTo(0, document.documentElement.scrollHeight); return scrollY; });
  await expect(card(page, 1119)).toBeAttached();
  expect(await page.evaluate(() => scrollY)).toBe(y);
});

// One walk, every window from the top to the foot and back: where each paper in sight stood in the page, and how many
// were in it at most.
const walk = (page) => page.evaluate(async () => {
  const frame = () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
  const root = document.documentElement;
  const stood = new Map();
  const moved = [];
  const heights = new Set();
  let most = 0;
  const look = async (y) => {
    scrollTo(0, y);
    // What the scroll brings into reach is filled after the first frame is drawn, and stands by the second.
    await frame();
    heights.add(root.scrollHeight);
    const all = document.querySelectorAll('.l-open .l-card');
    most = Math.max(most, all.length);
    let inSight = 0;
    for (const el of all) {
      const box = el.getBoundingClientRect();
      if (box.bottom <= 0 || box.top >= innerHeight) continue;
      inSight++;
      const top = box.top + scrollY;
      const was = stood.get(el.dataset.id);
      if (was === undefined) stood.set(el.dataset.id, top);
      else if (Math.abs(top - was) > 1) moved.push([el.dataset.id, was, top]);
    }
    if (!inSight) moved.push(['nothing in sight', y]);
  };
  const end = root.scrollHeight - innerHeight;
  for (let y = 0; y < end; y += innerHeight) await look(y);
  for (let y = end; y > 0; y -= innerHeight) await look(y);
  await look(0);
  return { seen: stood.size, most, moved: moved.slice(0, 5), heights: [...heights] };
});

test('with 1,200 papers no more than 1,000 are in the page, and nothing in sight jumps either way', async ({ page }) => {
  test.slow();
  // Three windows high: a third of the steps to walk, each of them slow on a machine with no graphics chip, and still
  // far from 1,000 papers filled at once.
  const { width, height } = page.viewportSize();
  await page.setViewportSize({ width, height: height * 3 });
  await pictures(page);
  await madeUp(page, 1200);
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).first()).toBeVisible();
  await page.evaluate(async () => (await window.appModule('library/state.js')).T.picked.add(1003));
  // Nor are the papers painted there, which moves none of them, from before they are fetched: painting is slow with no
  // graphics chip.
  await page.evaluate(() => {
    const unpainted = new CSSStyleSheet();
    unpainted.replaceSync('.l-card { visibility: hidden; }');
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, unpainted];
  });
  await loadAll(page, 2199);
  // The walk starts at the top: the jump there from the foot is no step of it, and is filled in its own time.
  await page.evaluate(() => scrollTo(0, 0));
  await expect(card(page, 1000)).toBeAttached();
  const all = await walk(page);
  expect(all.seen).toBe(1200);
  expect(all.most).toBeLessThanOrEqual(1000);
  expect(all.moved).toEqual([]);
  expect(all.heights).toHaveLength(1);
  // What was picked is still picked on the card drawn anew.
  await expect(card(page, 1003)).toHaveClass(/picked/);
  await expect(card(page, 1003).locator('[role="checkbox"]')).toHaveAttribute('aria-checked', 'true');
});

test('a reload keeps the paper being read where it was', async ({ page }) => {
  await pictures(page);
  await madeUp(page, 120, (i) => (i % 3 ? {} : { title: 'A very long title that takes two lines of its card '.repeat(2) }));
  await page.goto('/#/library?sort=newest');
  await loadAll(page, 1119);
  const read = card(page, 1090);
  await page.evaluate(async () => (await window.appModule('library/spread.js')).reveal(1090));
  await read.evaluate((el) => new Promise((done) => {
    scrollTo(0, el.getBoundingClientRect().top + scrollY - 200);
    requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done)));
  }));
  const top = () => read.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await top();
  await page.reload();
  await expect.poll(async () => Math.abs(await top() - before)).toBeLessThanOrEqual(1);
});

test('a list that arrives once nobody is signed in is not drawn', async ({ page, expectError }) => {
  await pictures(page);
  await madeUp(page, 3);
  await page.goto('/#/library?sort=newest');
  await expect(cards(page)).toHaveCount(3);
  let held;
  await page.route(/\/api\/documents\?/, (route) => { held = route; });
  await page.evaluate(() => { location.hash = '#/library?sort=title'; });
  await expect.poll(() => Boolean(held)).toBe(true);
  // What a session ending does, ahead of the move to the sign-in page.
  await page.evaluate(async () => (await window.appModule('shell.js')).setMe(null));
  const finished = page.waitForEvent('requestfinished', (r) => r === held.request());
  await held.fulfill({ json: { documents: [], total: 0, next_cursor: '' } });
  await finished;
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => setTimeout(done, 100))));
  await expect(cards(page)).toHaveCount(3);
});
