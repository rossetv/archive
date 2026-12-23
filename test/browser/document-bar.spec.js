// The bar at the foot of a document and every key of its page: what is being read, typing a page to go to, the
// words searched for, and on a phone the bars making way for the paper.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });

const bar = (page) => page.getByRole('toolbar', { name: 'Document' });
const counter = (page) => page.locator('.bar.doc .at .count');
const goTo = (page) => bar(page).getByRole('button', { name: 'Go to a page' });
const box = (page) => bar(page).getByRole('textbox', { name: 'Page number' });
const pressed = (page, name) => bar(page).getByRole('button', { name, exact: true });
const open = async (page, id, query = '') => {
  await page.goto(`/#/doc/${id}${query}`);
  await expect(page.locator('.leaf').first()).toBeVisible();
};

// As the reader's own scroll, in every engine: the page has not asked for it.
const scrollBy = (page, y) => page.evaluate((by) => new Promise((done) => {
  addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
  window.scrollBy({ top: by, behavior: 'instant' });
}), y);
const atEnd = (page) => page.evaluate(() => scrollY + innerHeight >= document.documentElement.scrollHeight - 2);

// The page that fills most of the room between the header and the bar.
const fills = (page) => page.evaluate(() => {
  const top = parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop);
  const bottom = document.querySelector('.bar.doc').getBoundingClientRect().top - 8;
  const parts = [...document.querySelectorAll('.leaf')].map((el) => {
    const r = el.getBoundingClientRect();
    return Math.min(r.bottom, bottom) - Math.max(r.top, top);
  });
  return parts.indexOf(Math.max(...parts)) + 1;
});

test('the counter names the page that fills most of the window as the reader scrolls, and the last at the end', async ({ page, samples }) => {
  await open(page, samples.bill);
  await expect(counter(page)).toHaveText('1 of 3');
  const seen = new Set([1]);
  while (!await atEnd(page)) {
    await scrollBy(page, 150);
    const now = await atEnd(page) ? 3 : await fills(page);
    await expect(counter(page)).toHaveText(`${now} of 3`);
    seen.add(now);
  }
  expect([...seen]).toEqual([1, 2, 3]);
  await expect(bar(page).locator('.at [role="status"]')).toHaveText('Page 3 of 3');
});

test('a page typed in the counter is gone to, past the end means the last, and anything else does nothing', async ({ page, samples }) => {
  await open(page, samples.agreement);
  const type = async (text) => {
    await goTo(page).click();
    await expect(box(page)).toBeFocused();
    await expect(box(page)).toHaveAttribute('inputmode', 'numeric');
    await box(page).fill(text);
    await box(page).press('Enter');
    await expect(box(page)).toBeHidden();
    await expect(goTo(page)).toBeFocused();
  };
  await type('47');
  await expect(counter(page)).toHaveText('47 of 48');
  await expect(page).toHaveURL(/[?&]page=47/);
  await type('999');
  await expect(counter(page)).toHaveText('48 of 48');
  for (const nonsense of ['abc', '0', '-3', '2.5', '']) await type(nonsense);
  await expect(counter(page)).toHaveText('48 of 48');

  await goTo(page).click();
  await box(page).fill('3');
  await box(page).press('Escape');
  await expect(goTo(page)).toBeFocused();
  await goTo(page).click();
  await box(page).fill('3');
  await box(page).blur();
  await expect(box(page)).toBeHidden();
  await expect(goTo(page)).toBeVisible();
  await expect(counter(page)).toHaveText('48 of 48');
});

test('a one-page document and a photo keep the bar, without a counter', async ({ page, samples }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  for (const id of [samples.receipt, documents.find((d) => d.photo).id]) {
    await page.goto(`/#/doc/${id}`);
    await expect(pressed(page, 'Text')).toBeVisible();
    await expect(bar(page).getByRole('button', { name: 'Enlarge' })).toBeVisible();
    await expect(goTo(page)).toHaveCount(0);
  }
});

test('the bar and T switch between the pages and their text, keeping the page', async ({ page, samples }) => {
  await open(page, samples.bill, '?page=2');
  await pressed(page, 'Text').click();
  await expect(pressed(page, 'Text')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.reader-words, .reading-words')).toHaveCount(1);
  await expect(counter(page)).toHaveText('2 of 3');
  await expect(bar(page).getByRole('button', { name: 'Enlarge' })).toHaveCount(0);
  await page.keyboard.press('t');
  await expect(pressed(page, 'Pages')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.reading-words')).toHaveCount(0);
  await page.keyboard.press('T');
  await expect(page.locator('.reading-words')).toHaveCount(1);
});

test('next and previous match go through the whole document and round its ends, from the pages too', async ({ page, samples }) => {
  await open(page, samples.agreement, `?q=${encodeURIComponent('standing charge')}&page=6`);
  await expect(bar(page).locator('.words-sought')).toHaveText('standing charge');
  const at = () => page.evaluate(async () => (await window.appModule('document/words.js')).matches.at);
  await expect.poll(async () => (await at())?.n).toBe(6);
  // A page may hold several matches: each press moves one, and this tells the pages they went through.
  const through = async (name, times) => {
    const pages = [];
    for (let i = 0; i < times; i += 1) {
      const before = JSON.stringify(await at());
      await pressed(page, name).click();
      await expect.poll(async () => JSON.stringify(await at())).not.toBe(before);
      const { n } = await at();
      if (n !== pages.at(-1)) pages.push(n);
      await expect(counter(page)).toHaveText(`${n} of 48`);
      if (name === 'Next match' && n === 6 && pages.includes(44)) break;
    }
    return pages;
  };
  await pressed(page, 'Pages').click();
  const forward = await through('Next match', 20);
  await expect(pressed(page, 'Text')).toHaveAttribute('aria-pressed', 'true');
  expect(forward.filter((n, i) => i > 0 || n !== 6)).toEqual([23, 44, 6]);
  // Back from the first match of page 6, round to the last page with one.
  expect((await through('Previous match', 2)).at(-1)).toBe(44);
});

test('a document opened without a search has no match buttons', async ({ page, samples }) => {
  await open(page, samples.bill);
  await expect(pressed(page, 'Next match')).toHaveCount(0);
});

test('the arrows, K, J, Home and End go by page, + enlarges and Esc goes back', async ({ page, samples }) => {
  await open(page, samples.agreement);
  for (const [key, n] of [['ArrowRight', 2], ['j', 3], ['k', 2], ['ArrowLeft', 1], ['End', 48], ['Home', 1]]) {
    await page.keyboard.press(key);
    await expect(counter(page)).toHaveText(`${n} of 48`);
  }
  await page.keyboard.press('+');
  const close = page.getByRole('dialog', { name: 'Close up' });
  await expect(close).toBeVisible();
  // The keys under it are not heard.
  await page.keyboard.press('t');
  await page.keyboard.press('Escape');
  await expect(close).toBeHidden();
  await expect(pressed(page, 'Pages')).toHaveAttribute('aria-pressed', 'true');
});

test('no key acts while typing, with a menu open, with a modifier or on the page line', async ({ page, isMobile, samples }) => {
  await open(page, samples.agreement);
  const still = async () => {
    await expect(pressed(page, 'Pages')).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByRole('dialog')).toHaveCount(0);
  };
  for (const key of ['Control+t', 'Alt+t', 'Meta+t']) await page.keyboard.press(key);
  await still();
  await goTo(page).click();
  for (const key of ['t', '+', 'j']) await box(page).press(key);
  await still();
  await box(page).press('Escape');
  await expect(counter(page)).toHaveText('1 of 48');
  // A narrow window keeps the document's own menu in the sheet, which holds the keys by itself.
  await page.getByRole('button', { name: isMobile ? /^Account/ : 'More actions' }).click();
  await expect(page.getByRole('menu')).toBeVisible();
  await page.keyboard.press('t');
  await page.keyboard.press('j');
  await expect(counter(page)).toHaveText('1 of 48');
  await page.keyboard.press('Escape');
  await still();
  if (isMobile) return;
  // The line has its own keys, which go a page, not two.
  await page.getByRole('slider', { name: 'Page' }).focus();
  await page.keyboard.press('ArrowRight');
  await expect(counter(page)).toHaveText('2 of 48');
});

test('N and P, like the arrows, step through the list the document came from', async ({ page }) => {
  await page.goto('/#/library');
  await page.locator('#results .entry').nth(1).press('Enter');
  await expect(bar(page)).toBeVisible();
  const opened = page.url();
  await page.keyboard.press('n');
  await expect(page).not.toHaveURL(opened);
  await expect(page.locator('.along')).toContainText('3 of');
  await page.keyboard.press('p');
  await expect(page).toHaveURL(opened);
  await expect(page.locator('.along')).toContainText('2 of');
});

test('on a phone the bars give their room while reading down and return, without moving the text', async ({ page, isMobile, samples }) => {
  test.skip(!isMobile, 'only a phone’s bars give way');
  await open(page, samples.agreement);
  const header = page.locator('.top:not(.static)');
  const tabs = page.locator('.nav');
  const away = () => expect(header).toHaveCSS('opacity', '0');
  const back = async () => {
    await expect(header).toHaveCSS('opacity', '1');
    await expect(tabs).toHaveCSS('opacity', '1');
  };
  await back();
  const leafTop = () => page.locator('.leaf').nth(2).evaluate((el) => el.getBoundingClientRect().top);
  const rest = async (by) => {
    await scrollBy(page, by);
    const before = await leafTop();
    await page.evaluate(() => Promise.all([...document.querySelectorAll('.top, .nav, .bar.doc')].flatMap((el) => el.getAnimations()).map((a) => a.finished.catch(() => {}))));
    expect(Math.abs(await leafTop() - before)).toBeLessThanOrEqual(1);
  };
  await rest(600);
  await away();
  await expect(tabs).toHaveCSS('opacity', '0');
  await rest(-60);
  await back();
  await rest(300);
  await away();
  await bar(page).getByRole('button', { name: 'Go to a page' }).focus();
  await back();
  await rest(300);
  await away();
  // To the very end by the reader's own hand, where the bars are back.
  await scrollBy(page, 1e6);
  await back();
});

test('on a phone 320 wide nothing of the bar is cut off, with a search and a count of three figures', async ({ page, isMobile, samples }) => {
  test.skip(!isMobile, 'a phone’s width');
  await page.setViewportSize({ width: 320, height: 640 });
  const fits = async () => {
    for (const control of await bar(page).locator('a:visible, button:visible, .words-sought:visible').all()) {
      const r = await control.boundingBox();
      expect(r.x).toBeGreaterThanOrEqual(0);
      expect(r.x + r.width).toBeLessThanOrEqual(320);
    }
  };
  await open(page, samples.book, '?page=400');
  await expect(counter(page)).toHaveText('400 of 500');
  await fits();
  await open(page, samples.agreement, `?q=${encodeURIComponent('standing charge')}`);
  await expect(pressed(page, 'Next match')).toBeVisible();
  await fits();
});

test('a long title unfolding and folding again moves nothing that is being read', async ({ page, samples }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route(`**/api/documents/${samples.bill}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), title: 'Annual statement of the standing charges for the flat '.repeat(5).trim() } });
  });
  await open(page, samples.bill);
  const title = page.getByRole('textbox', { name: 'Title' });
  const second = page.getByRole('group', { name: 'Page 2 of 3' });
  const folded = (await title.boundingBox()).height;
  await title.focus();
  await expect.poll(async () => (await title.boundingBox()).height).toBeGreaterThan(folded + 30);
  await second.evaluate((el) => window.scrollBy({ top: el.getBoundingClientRect().top - 100, behavior: 'instant' }));
  await page.waitForTimeout(300);
  const before = (await second.boundingBox()).y;
  await title.evaluate((el) => el.blur());
  await expect.poll(async () => (await title.boundingBox()).height).toBeLessThanOrEqual(folded + 1);
  await page.waitForTimeout(100);
  expect(Math.abs((await second.boundingBox()).y - before)).toBeLessThanOrEqual(1);
});
