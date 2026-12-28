// The words of a document in the same one scroll as its pages, and the way through the matches of a search.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });
test.describe.configure({ mode: 'parallel' });

const FOUND = 'standing charge';

const leaf = (page, n, of = 48) => page.getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const said = (page, n, of) => leaf(page, n, of).locator('.words');
const counter = (page) => page.locator('.bar.doc .at .count');
const open = (page, id, query = '') => page.goto(`/#/doc/${id}${query && `?${query}`}`, { waitUntil: 'commit' });
const search = (n, q = FOUND) => `q=${encodeURIComponent(q)}${n ? `&page=${n}` : ''}`;
const stood = (page) => page.locator('.reader mark.on');

// Once the pages are up, through the bar as a person would.
// A phone's tools are out of the window while the reader reads down. The keyboard brings them back without
// moving the page, where scrolling up would.
const show = async (page, name) => {
  const button = page.locator('.bar.doc').getByRole('button', { name: new RegExp(`^${name}s?$`) });
  await button.focus();
  await button.click();
};

// As the reader's own scroll, in every engine: the page has not asked for it.
const scrollBy = (page, y) => page.evaluate((by) => new Promise((done) => {
  addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
  window.scrollBy({ top: by, behavior: 'instant' });
}), y);

// What is on the line a reader's eyes are taken to be on, as a page and how far down it that is.
const onTheLine = (page) => page.evaluate(() => {
  const top = parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop);
  // Where it rests, though it has slid away.
  const bottom = (innerWidth < 700 ? document.querySelector('.nav').offsetTop + document.querySelector('.tabs-row').offsetTop : document.querySelector('.bar.doc').offsetTop) - 8;
  const y = top + (bottom - top) * 0.35;
  const on = [...document.querySelectorAll('.leaf')].find((el) => el.getBoundingClientRect().bottom > y);
  const r = on.getBoundingClientRect();
  return { label: on.getAttribute('aria-label'), down: (y - r.top) / r.height, y };
});
const movedBy = (page, spot) => page.evaluate(({ label, down, y }) => {
  const r = document.querySelector(`.leaf[aria-label="${label}"]`).getBoundingClientRect();
  return Math.abs(r.top + down * r.height - y);
}, spot);

const barRisen = (page) => page.waitForFunction(() => document.querySelector('.bar.doc')?.parentElement.getAnimations({ subtree: true }).every((a) => a.playState !== 'running'));

// Holds back what is asked for at url until the returned function is called.
async function holdBack(page, url, json) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => { await gate; await (json ? route.fulfill({ json }) : route.continue()); });
  return release;
}
const textOf = (id, n) => new RegExp(`/api/documents/${id}/text\\?page=${n}(&|$)`);

// Whether the match stood on is on screen with nothing over it.
const uncovered = (page) => stood(page).evaluate((el) => {
  const r = el.getClientRects()[0];
  return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === el;
}).catch(() => false);
const top = (page) => stood(page).evaluate((el) => el.getBoundingClientRect().top);

const step = (page, way) => page.evaluate(async (name) => (await window.appModule('document/words.js')).matches[name](), way);
const at = (page) => page.evaluate(async () => (await window.appModule('document/words.js')).matches.at);
const listed = async (page, id, q = FOUND) => (await (await page.request.get(`/api/documents/${id}/matches?q=${encodeURIComponent(q)}`)).json()).pages;

test('the words of every page stand in one scroll, each under its number, and stay once read', async ({ page, samples }) => {
  await open(page, samples.bill);
  await show(page, 'Text');
  await expect(said(page, 1, 3)).toContainText('Your water bill');
  await expect(page.locator('.reader').getByRole('heading', { name: /^Page \d$/ })).toHaveText(['Page 1', 'Page 2', 'Page 3']);
  await expect(counter(page)).toHaveText('1 of 3');
  await page.keyboard.press('End');
  await expect(said(page, 3, 3)).toContainText('Page 3 of 3');
  await expect(counter(page)).toHaveText('3 of 3');
});

test('the words stand in a centred column no wider than a line reads well', async ({ page, samples }) => {
  await open(page, samples.bill);
  await show(page, 'Text');
  await expect(said(page, 1, 3)).toBeVisible();
  const [column, words] = await Promise.all([page.locator('.reader').boundingBox(), leaf(page, 1, 3).boundingBox()]);
  expect(words.width).toBeLessThanOrEqual(640);
  expect(Math.abs(words.x - column.x - (column.x + column.width - words.x - words.width))).toBeLessThanOrEqual(2);
});

test('a text once shown is still there far away from it', async ({ page, samples }) => {
  await open(page, samples.agreement);
  await show(page, 'Text');
  await expect(said(page, 1)).toBeVisible();
  await page.keyboard.press('End');
  await expect(said(page, 48)).toBeVisible();
  await expect(said(page, 1)).toHaveCount(1);
});

test('switching between pages and text keeps the page and about how far down it', async ({ page, samples }) => {
  await open(page, samples.agreement, 'page=17');
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  await barRisen(page);
  // To past the middle of the page, which is short on a phone.
  await scrollBy(page, await leaf(page, 17).evaluate((el, y) => el.getBoundingClientRect().top + el.offsetHeight * 0.6 - y, (await onTheLine(page)).y));
  const was = await onTheLine(page);
  expect(was.label).toBe('Page 17 of 48');

  await show(page, 'Text');
  await expect(said(page, 17)).toBeVisible();
  await expect(said(page, 18)).toBeVisible();
  await expect(counter(page)).toHaveText(/^1[78] of 48$/);
  const inText = await onTheLine(page);
  expect(inText.label).toBe(was.label);
  expect(Math.abs(inText.down - was.down)).toBeLessThan(0.02);

  await show(page, 'Page');
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  const back = await onTheLine(page);
  expect(back.label).toBe(was.label);
  expect(Math.abs(back.down - was.down)).toBeLessThan(0.02);
});

test('switching to the pages from a match keeps the spot, not the top of its page', async ({ page, samples }) => {
  await open(page, samples.agreement, search(23));
  await expect.poll(() => uncovered(page)).toBe(true);
  await barRisen(page);
  const was = await onTheLine(page);
  await show(page, 'Page');
  await expect(page.getByRole('img', { name: 'Page 23 of 48', exact: true })).toBeVisible();
  const now = await onTheLine(page);
  expect(now.label).toBe(was.label);
  expect(Math.abs(now.down - was.down)).toBeLessThan(0.02);
});

test('a text that comes late above what is being read moves nothing', async ({ page, samples }) => {
  // Far longer than its count of characters foretells: one word to a line.
  const release = await holdBack(page, textOf(samples.agreement, 17), { page: 17, total_pages: 48, text: 'word\n'.repeat(60), ranges: [] });
  await open(page, samples.agreement, 'page=18');
  await expect(page.getByRole('img', { name: 'Page 18 of 48', exact: true })).toBeVisible();
  await show(page, 'Text');
  await expect(said(page, 18)).toBeVisible();
  await expect(leaf(page, 17)).toHaveAttribute('aria-busy', 'true');
  await barRisen(page);
  const spot = await onTheLine(page);
  const height = () => leaf(page, 17).evaluate((el) => el.offsetHeight);
  const guessed = await height();
  release();
  await expect(said(page, 17)).toHaveCount(1);
  expect(await height()).toBeGreaterThan(guessed * 2);
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
});

test('a search opens the text at the match on the page it found, clear of the bars', async ({ page, samples }) => {
  await open(page, samples.agreement, search(23));
  await expect.poll(() => uncovered(page)).toBe(true);
  expect(await stood(page).evaluate((el) => el.closest('.leaf').getAttribute('aria-label'))).toBe('Page 23 of 48');
  await expect(counter(page)).toHaveText('23 of 48');
  await expect(page).toHaveURL(/page=23$/);
});

test('the match landed on stays put as the texts above it come in', async ({ page, samples }) => {
  const release = await holdBack(page, textOf(samples.agreement, 22));
  await open(page, samples.agreement, search(23));
  await expect.poll(() => uncovered(page)).toBe(true);
  await barRisen(page);
  const was = await top(page);
  release();
  await expect(said(page, 22)).toHaveCount(1);
  expect(Math.abs(await top(page) - was)).toBeLessThanOrEqual(1);
});

test('a reader who scrolls before the text has come is left where they are', async ({ page, samples }) => {
  const release = await holdBack(page, textOf(samples.agreement, 23));
  // Tall enough for the next page to be read below the one still to come.
  await page.setViewportSize({ width: page.viewportSize().width, height: 1600 });
  await open(page, samples.agreement, search(23));
  await expect(leaf(page, 23)).toHaveAttribute('aria-busy', 'true');
  await barRisen(page);
  await scrollBy(page, 120);
  // What can be read is what stays: the text already shown below, not the place of the one to come.
  await expect(said(page, 24)).toBeInViewport();
  const below = () => said(page, 24).evaluate((el) => el.getBoundingClientRect().top);
  const was = await below();
  release();
  await expect(said(page, 23)).toBeVisible();
  // What comes a frame or two after the text would have moved it by now.
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect(Math.abs(await below() - was)).toBeLessThanOrEqual(1);
  await expect(stood(page)).toHaveCount(0);
});

test('next and previous go through the matches of every page and round the ends, past a page with none', async ({ page, samples }) => {
  const real = await listed(page, samples.agreement);
  expect(real).toEqual(expect.arrayContaining([6, 23, 44]));
  // A page the index names for another spelling holds no mark.
  const without = [2, 3, 4, 5].find((n) => !real.includes(n));
  await page.route(`**/api/documents/${samples.agreement}/matches?*`, (route) => route.fulfill({ json: { pages: [...real, without].sort((a, b) => a - b) } }));
  await open(page, samples.agreement, search(real[0]));
  await expect.poll(() => uncovered(page)).toBe(true);

  const seen = [await at(page)];
  const same = (a, b) => a.n === b.n && a.i === b.i;
  for (;;) {
    await step(page, 'next');
    const now = await at(page);
    if (same(now, seen[0])) break;
    expect(seen.some((one) => same(one, now))).toBe(false);
    seen.push(now);
    await expect.poll(() => uncovered(page), { message: `match on page ${now.n}` }).toBe(true);
  }
  expect([...new Set(seen.map((one) => one.n))]).toEqual(real);

  await step(page, 'prev');
  expect(await at(page)).toEqual(seen.at(-1));
  await expect.poll(() => uncovered(page)).toBe(true);
  await expect(counter(page)).toHaveText(`${seen.at(-1).n} of 48`);
});

test('a reader who turns the wheel while the next match is fetched is left where they are', async ({ page, samples }) => {
  const real = await listed(page, samples.agreement);
  const after = real[real.indexOf(23) + 1];
  const release = await holdBack(page, textOf(samples.agreement, after));
  await open(page, samples.agreement, search(23));
  await expect.poll(() => uncovered(page)).toBe(true);
  const last = await leaf(page, 23).locator('mark').count() - 1;
  for (let i = 0; i < last; i += 1) await step(page, 'next');
  await page.evaluate(async () => {
    const { matches } = await window.appModule('document/words.js');
    window.walking = matches.next();
  });
  await page.evaluate(() => dispatchEvent(new Event('wheel')));
  release();
  await page.evaluate(() => window.walking);
  expect(await at(page)).toEqual({ n: 23, i: last });
});

test('next does nothing while the pages are shown', async ({ page, samples }) => {
  await open(page, samples.agreement, search(23));
  await expect.poll(() => uncovered(page)).toBe(true);
  const was = await at(page);
  await show(page, 'Page');
  await expect(page.getByRole('img', { name: 'Page 23 of 48', exact: true })).toBeVisible();
  const asked = [];
  page.on('request', (r) => { if (r.url().includes('/text?')) asked.push(r.url()); });
  await step(page, 'next');
  expect(await at(page)).toEqual(was);
  expect(asked).toEqual([]);
});

test('a document with no match in its words opens quietly', async ({ page, samples }) => {
  const q = 'zyzzyva';
  expect(await listed(page, samples.bill, q)).toEqual([]);
  await open(page, samples.bill, search(0, q));
  await expect(said(page, 1, 3)).toBeVisible();
  await step(page, 'next');
  expect(await at(page)).toBeNull();
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('pages flown past are not asked for', async ({ page, samples }) => {
  const seen = [];
  page.on('request', (r) => {
    const n = /\/text\?page=(\d+)/.exec(r.url())?.[1];
    if (n) seen.push(Number(n));
  });
  await open(page, samples.book);
  await show(page, 'Text');
  await expect(said(page, 1, 500)).toBeVisible();
  await page.evaluate(() => new Promise((done) => {
    const to = document.querySelectorAll('.slot')[399].getBoundingClientRect().top + scrollY;
    const step = () => {
      window.scrollBy(0, 9000);
      if (scrollY < to) requestAnimationFrame(step); else done();
    };
    step();
  }));
  await expect(counter(page)).toHaveText(/^4\d\d of 500$/);
  const n = parseInt(await counter(page).textContent(), 10);
  await expect(said(page, n, 500)).toBeVisible();
  expect(seen.filter((p) => p > 12 && p < n - 8)).toEqual([]);
});

test('a page whose text fails says so in its place and can be tried again', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.bill}/text`;
  await page.route(textOf(samples.bill, 2), (route) => route.fulfill({ status: 500 }), { times: 1 });
  expectError(500, path);
  await open(page, samples.bill);
  await show(page, 'Text');
  const alert = leaf(page, 2, 3).getByRole('alert');
  await expect(alert).toBeVisible();
  await expect(said(page, 1, 3)).toBeVisible();
  await expect(said(page, 3, 3)).toHaveCount(1);
  await alert.getByRole('button', { name: 'Retry' }).click();
  await expect(said(page, 2, 3)).toBeVisible();
  await expect(alert).toHaveCount(0);
});

test('a page with no text says so', async ({ page, samples }) => {
  await page.route(textOf(samples.bill, 2), (route) => route.fulfill({ json: { page: 2, total_pages: 3, text: '', ranges: [] } }));
  await open(page, samples.bill);
  await show(page, 'Text');
  await expect(leaf(page, 2, 3)).toContainText('No text on this page');
});

test('the first text asked for is that of the page the search found', async ({ page, samples }) => {
  const seen = [];
  page.on('request', (r) => { const n = /\/text\?page=(\d+)/.exec(r.url())?.[1]; if (n) seen.push(Number(n)); });
  await open(page, samples.agreement, search(23));
  await expect.poll(() => uncovered(page)).toBe(true);
  expect(seen[0]).toBe(23);
});

test('no text waiting its turn is asked for once the pages are covered', async ({ page, samples }) => {
  const seen = [];
  page.on('request', (r) => { if (r.url().includes('/text?')) seen.push(r.url()); });
  const release = await holdBack(page, `**/api/documents/${samples.book}/text?*`);
  await open(page, samples.book);
  await show(page, 'Text');
  await expect.poll(() => seen.length).toBe(3);
  await page.evaluate(async () => (await window.appModule('document/state.js')).st.scroll.pages.pause());
  release();
  await expect(said(page, 1, 500)).toBeVisible();
  await expect(said(page, 3, 500)).toBeVisible();
  expect(seen.length).toBe(3);
});

test('matches that cannot be fetched are said to have failed when the next one is asked for', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.bill}/matches`;
  await page.route(`**${path}?*`, (route) => route.fulfill({ status: 500 }));
  // Asked for as the document opens, and again at the press.
  expectError(500, path);
  expectError(500, path);
  await open(page, samples.bill, search(2));
  await expect(stood(page)).toBeVisible();
  await page.locator('.bar.doc').getByRole('button', { name: 'Next match' }).click();
  await expect(page.locator('.toasts')).toContainText('Internal Server Error');
});
