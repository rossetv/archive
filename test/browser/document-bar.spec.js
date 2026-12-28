// The bar at the foot of a document and every key of its page: what is being read, typing a page to go to, the
// words searched for, and on a phone the bars making way for the paper.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });
test.describe.configure({ mode: 'parallel' });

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

// The page that fills most of the room between the header and the foot at rest: a phone's tabs slide away as one reads.
const fills = (page) => page.evaluate(() => {
  const top = parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop);
  const bottom = (innerWidth < 700 ? document.querySelector('.nav').offsetTop + document.querySelector('.tabs-row').offsetTop : document.querySelector('.bar.doc').offsetTop) - 8;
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
    // Where Space and the arrows scroll the paper.
    await expect(page.locator('#page')).toBeFocused();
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

test('in a narrow window with no keyboard up, the page box stays above the tabs', async ({ page, samples }) => {
  await page.setViewportSize({ width: 500, height: 800 });
  await open(page, samples.agreement);
  await goTo(page).click();
  await expect(box(page)).toBeFocused();
  await expect.poll(() => box(page).evaluate((el) => {
    const r = el.getBoundingClientRect();
    return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === el;
  })).toBe(true);
  await box(page).fill('17');
  // Only a finger has a button for it.
  const go = bar(page).getByRole('button', { name: 'Go', exact: true });
  if (await go.isVisible()) await go.click();
  else await box(page).press('Enter');
  await expect(counter(page)).toHaveText('17 of 48');
});

test.describe('typing a page number on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('the box takes the counter\'s place, and nothing leaves the bar', async ({ page, samples }) => {
    await open(page, samples.agreement, '?page=17');
    for (const width of [390, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await goTo(page).click();
      await expect(box(page)).toBeFocused();
      await expect(counter(page)).toBeHidden();
      const room = await bar(page).boundingBox();
      for (const control of await bar(page).locator('button:visible, input:visible').all()) {
        const r = await control.boundingBox();
        expect(r.x).toBeGreaterThanOrEqual(room.x - 0.5);
        expect(r.x + r.width).toBeLessThanOrEqual(room.x + room.width + 0.5);
      }
      await page.keyboard.press('Escape');
      await expect(counter(page)).toBeVisible();
    }
  });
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

test('the bar turns pages by its counter alone, without arrows of its own', async ({ page, samples }) => {
  await open(page, samples.bill);
  await expect(counter(page)).toHaveText('1 of 3');
  await expect(bar(page).getByRole('button', { name: /^(Previous|Next) page$/ })).toHaveCount(0);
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

test('the words searched for stand in the bar with Text only, and Pages keeps its counter', async ({ page, samples }) => {
  await open(page, samples.agreement, `?q=${encodeURIComponent('standing charge')}&page=6`);
  const shows = async (words) => {
    await expect(counter(page)).toBeVisible({ visible: !words || page.viewportSize().width >= 700 });
    await expect(bar(page).locator('.words-sought')).toHaveCount(words ? 1 : 0);
    await expect(pressed(page, 'Next match')).toHaveCount(words ? 1 : 0);
    await expect(pressed(page, 'Previous match')).toHaveCount(words ? 1 : 0);
  };
  await pressed(page, 'Pages').click();
  await shows(false);
  await pressed(page, 'Text').click();
  await shows(true);
  await page.keyboard.press('t');
  await shows(false);
});

test('next and previous match go through the whole document and round its ends', async ({ page, samples }) => {
  await open(page, samples.agreement, `?q=${encodeURIComponent('standing charge')}&page=6`);
  await pressed(page, 'Text').click();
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
  const forward = await through('Next match', 20);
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
  const tools = page.locator('.doc-tools');
  const where = page.locator('.doc-where');
  const corner = () => page.evaluate(() => innerWidth - document.querySelector('.doc-where').getBoundingClientRect().right);
  const atRest = await corner();
  const leafTop = () => page.locator('.leaf').nth(2).evaluate((el) => el.getBoundingClientRect().top);
  const rest = async (by) => {
    await scrollBy(page, by);
    const before = await leafTop();
    await page.evaluate(() => Promise.all([...document.querySelectorAll('.top, .nav, .bar.doc, .doc-tools, .doc-where')].flatMap((el) => el.getAnimations()).map((a) => a.finished.catch(() => {}))));
    expect(Math.abs(await leafTop() - before)).toBeLessThanOrEqual(1);
  };
  await rest(600);
  await away();
  await expect(tabs).toHaveCSS('opacity', '0');
  await expect(tools).toHaveCSS('opacity', '0');
  // Only the count stays, and takes the corner the account button left.
  await expect(where).toHaveCSS('opacity', '1');
  await expect.poll(corner).toBeLessThan(atRest - 40);
  await rest(-60);
  await back();
  await expect(tools).toHaveCSS('opacity', '1');
  await expect.poll(corner).toBeCloseTo(atRest, 0);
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
  await pressed(page, 'Pages').click();
  await expect(counter(page)).toBeVisible();
  await fits();
  await pressed(page, 'Text').click();
  await expect(pressed(page, 'Next match')).toBeVisible();
  await fits();
});

test('on a phone the warning beside the account button gives way before anything of the bar', async ({ page, isMobile, samples }) => {
  test.skip(!isMobile, 'a phone’s width');
  await page.setViewportSize({ width: 360, height: 780 });
  await page.route('**/api/me', async (route) => {
    const answer = await (await route.fetch()).json();
    await route.fulfill({ json: { ...answer, warnings: [{ key: 'llm', title: 'AI', state: 'bad', summary: 'The AI provider refuses the key' }] } });
  });
  const warning = page.locator('.top .health');
  await open(page, samples.agreement);
  await expect(counter(page)).toHaveText('1 of 48');
  await expect(pressed(page, 'Enlarge')).toBeVisible();
  await expect(warning).toBeHidden();
  // Where there is room for both, it stays.
  await page.goto(`/#/doc/${samples.receipt}`);
  await expect(pressed(page, 'Enlarge')).toBeVisible();
  await expect(warning).toBeVisible();
});

test('a long title unfolding and folding again moves nothing that is being read',async ({ page, samples }) => {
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

test('under a finger, every control of the page is at least 44 px', async ({ page, hasTouch, samples, expectError }) => {
  test.skip(!hasTouch, 'a mouse needs no such room');
  // What a press can land on: the box, and what an ::after adds around it.
  const small = (root) => page.locator(root).evaluate((el) => [...el.querySelectorAll('button, a[href], input, select, textarea, [role="slider"], .line-handle')]
    .filter((c) => c.checkVisibility({ visibilityProperty: true }))
    .map((c) => {
      const r = c.getBoundingClientRect();
      const after = getComputedStyle(c, '::after');
      const more = (side) => (after.content !== 'none' && after.position === 'absolute' ? Math.max(0, -parseFloat(after[side]) || 0) : 0);
      const w = r.width + more('left') + more('right');
      const h = r.height + more('top') + more('bottom');
      return Math.min(w, h) < 43.5 && `${c.ariaLabel || c.textContent.trim() || c.className} ${Math.round(w)}x${Math.round(h)}`;
    })
    .filter(Boolean));

  const found = {};
  expectError(500, `/api/documents/${samples.certificate}/pages/1`);
  await page.route(/\/pages\/1\?/, (route) => route.fulfill({ status: 500, body: '' }));
  await page.goto(`/#/doc/${samples.certificate}`);
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
  await expect(page.locator(page.viewportSize().width < 700 ? '.nav button.ask-line' : '.callout.questions')).toBeVisible();
  // Its box too, as it is drawn with an edge: room around it that nothing shows is not found by a finger.
  expect((await page.getByRole('button', { name: 'Try again' }).boundingBox()).height).toBeGreaterThanOrEqual(43.5);
  found.page = await small('#page');
  found.bar = await small('.bar.doc');
  await goTo(page).click();
  found.typing = await small('.bar.doc');
  await page.keyboard.press('Escape');
  await page.locator('.doc-top').getByRole('button', { name: /details/i }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  found.sheet = await small('[role="dialog"]');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.unroute(/\/pages\/1\?/);

  await open(page, samples.agreement, `?q=${encodeURIComponent('standing charge')}`);
  await pressed(page, 'Text').click();
  await expect(pressed(page, 'Next match')).toBeVisible();
  found.matches = await small('.bar.doc');
  await pressed(page, 'Pages').click();
  await scrollBy(page, 600);
  await expect(page.locator('.line-handle.on')).toBeVisible();
  found.handle = await small('.doc-gutter');
  // Out of the window after reading down, on a phone.
  await pressed(page, 'Enlarge').focus();
  await pressed(page, 'Enlarge').click();
  await expect(page.getByRole('dialog', { name: 'Close up' })).toBeVisible();
  found.closeup = await small('[role="dialog"]');

  expect(found).toEqual(Object.fromEntries(Object.keys(found).map((k) => [k, []])));
});

test('tabbing from the paper into the details leaves the reader on their page', async ({ page, hasTouch }) => {
  test.skip(hasTouch, 'no Tab key, and WebKit does not tab to buttons');
  // Or the page is still on its way to page 3 as the keys are pressed.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/#/library');
  await page.locator('#results .entry', { hasText: 'Tenancy agreement' }).press('Enter');
  await goTo(page).click();
  await box(page).fill('3');
  await box(page).press('Enter');
  await expect(counter(page)).toHaveText('3 of 48');
  // The one below the last page is what would be tabbed to.
  await expect(page.locator('.after button')).toHaveCount(1);
  const at = await page.evaluate(() => scrollY);
  await page.locator('#page').focus();
  const inDetails = () => page.evaluate(() => Boolean(document.activeElement.closest('.doc-side')));
  for (let i = 0; i < 30 && !await inDetails(); i += 1) await page.keyboard.press('Tab');
  for (let i = 0; i < 4; i += 1) await page.keyboard.press('Tab');
  expect(await inDetails()).toBe(true);
  // A frame or two after a jump, the counter would say so.
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect(await page.evaluate(() => scrollY)).toBe(at);
});

test('at the end of a document the details still stand clear of the header', async ({ page, samples }) => {
  test.skip(page.viewportSize().width < 1060, 'the details stand beside the paper on a wide window');
  await page.setViewportSize({ width: 1280, height: 800 });
  await open(page, samples.certificate);
  await expect(page.locator('.callout.questions')).toBeVisible();
  const side = page.locator('.doc-side');
  const top = (await side.boundingBox()).y;
  await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
  await expect.poll(() => atEnd(page)).toBe(true);
  expect((await side.boundingBox()).y).toBeGreaterThanOrEqual(top - 13);
});

test('what stands below the last page takes its styles to no other screen', async ({ page }) => {
  await page.goto('/#/settings/collections');
  await expect(page.locator('.hint.after')).toHaveCSS('display', 'block');
});

test('a wheel past the end of the details leaves the paper where it is, and over details that do not scroll moves it', async ({ page, hasTouch, samples }) => {
  test.skip(hasTouch, 'no wheel');
  await page.setViewportSize({ width: 1280, height: 800 });
  const side = page.locator('.doc-side');
  const wheel = async () => {
    const r = await side.boundingBox();
    await page.mouse.move(r.x + r.width / 2, r.y + r.height / 2);
    await page.mouse.wheel(0, 4000);
  };
  const down = () => page.evaluate(() => scrollY);

  await open(page, samples.certificate);
  await expect(page.locator('.callout.questions')).toBeVisible();
  await wheel();
  await expect.poll(() => side.evaluate((el) => el.scrollTop + el.clientHeight >= el.scrollHeight - 1)).toBe(true);
  const at = await down();
  await wheel();
  await page.waitForTimeout(300);
  expect(await down()).toBe(at);

  await page.setViewportSize({ width: 1440, height: 1100 });
  await open(page, samples.agreement);
  expect(await side.evaluate((el) => el.scrollHeight <= el.clientHeight)).toBe(true);
  await wheel();
  await expect.poll(down).toBeGreaterThan(500);
});

test('a control that T takes off the bar hands the keyboard to the pages or text button', async ({ page, samples }) => {
  await open(page, samples.bill, '?q=standing+charge');
  await expect(pressed(page, 'Next match')).toBeVisible();
  await pressed(page, 'Next match').focus();
  await page.keyboard.press('t');
  await expect(pressed(page, 'Next match')).toHaveCount(0);
  await expect(bar(page).getByRole('button', { name: /^(Pages|Photo)$/ })).toBeFocused();
});

test('details that turn short under a resting pointer let the wheel move the paper at once', async ({ page, hasTouch, samples }) => {
  test.skip(hasTouch, 'no wheel');
  await page.setViewportSize({ width: 1440, height: 1100 });
  await open(page, samples.agreement);
  const side = page.locator('.doc-side');
  const history = side.getByRole('button', { name: 'History' });
  await expect(history).toBeVisible();
  // Just tall enough for the details with History folded.
  await page.setViewportSize({ width: 1440, height: await side.evaluate((el) => el.scrollHeight + innerHeight - parseFloat(getComputedStyle(el).maxHeight)) + 8 });
  await history.press('Enter');
  await expect.poll(() => side.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
  const r = await side.boundingBox();
  await page.mouse.move(r.x + r.width / 2, r.y + r.height / 2);
  await history.press('Enter');
  await expect.poll(() => side.evaluate((el) => el.scrollHeight <= el.clientHeight)).toBe(true);
  await page.mouse.wheel(0, 400);
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(0);
});

test('what is typed straight after "/" reaches the search box of a Library slow to come', async ({ page, samples }) => {
  let arrive;
  const slow = new Promise((resolve) => { arrive = resolve; });
  await page.route('**/js/library.js', async (route) => { await slow; await route.fallback(); });
  await open(page, samples.bill);
  await page.keyboard.press('/');
  await page.keyboard.type('water');
  arrive();
  await expect(page.locator('#q')).toHaveValue('water');
  await expect(page.locator('#q')).toBeFocused();
});

for (const answer of ['Leave', 'Keep editing']) {
  test(`"/" over a note that was not saved, answered "${answer}"`, async ({ page, samples, expectError }) => {
    await page.route(`**/api/documents/${samples.bill}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500 }) : route.fallback()));
    expectError(500, `/api/documents/${samples.bill}`);
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.bill);
    const note = page.locator('.doc-side').getByRole('textbox', { name: 'Note' });
    await note.fill('In the blue folder');
    await note.blur();
    await expect(page.locator('.doc-side').getByText('Not saved', { exact: true })).toBeVisible();
    await page.keyboard.press('/');
    await page.getByRole('dialog', { name: 'Leave without saving?' }).getByRole('button', { name: answer }).click();
    if (answer === 'Leave') await expect(page.locator('#q')).toBeFocused();
    else await expect(page.locator('#page')).toBeFocused();
    // The box that held the keyboard meanwhile is gone.
    await expect(page.locator('body > input')).toHaveCount(0);
  });
}
