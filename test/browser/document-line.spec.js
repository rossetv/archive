// The page line beside the paper of a wide window, and on a narrow one the handle at its edge.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });

const leaf = (page, n, of = 48) => page.getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const line = (page) => page.getByRole('slider', { name: 'Page' });
const counter = (page) => page.locator('.bar.doc .at .count');
const handle = (page) => page.locator('.line-handle');
const open = async (page, id, rest = '') => {
  await page.goto(`/#/doc/${id}${rest}`, { waitUntil: 'commit' });
  await expect(counter(page)).toHaveText(/ of /);
};
const barRisen = (page) => page.waitForFunction(() => document.querySelector('.bar.doc').parentElement.getAnimations({ subtree: true }).every((a) => a.playState !== 'running'));

// How far the top of page n is from the top of the room between the bars.
const short = (page, n, of) => leaf(page, n, of).evaluate((el) => el.getBoundingClientRect().top - parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop));
const atEnd = (page) => page.evaluate(() => scrollY + innerHeight >= document.documentElement.scrollHeight - 2);
const landed = (page, n, of) => expect.poll(async () => Math.abs(await short(page, n, of))).toBeLessThan(2);

// Where on the line the middle of page n's stretch is.
async function spot(page, n, of) {
  const r = await line(page).boundingBox();
  return { x: r.x + r.width - 14, y: r.y + (r.height * (n - 0.5)) / of };
}
const press = async (page, n, of) => {
  const at = await spot(page, n, of);
  await page.mouse.click(at.x, at.y);
};

test.describe('on a wide window', () => {
  test.skip(({ viewport }) => viewport.width < 1060, 'the line is for a wide window');

  test('pressing a page on the line brings its top to the top of the window', async ({ page, samples }) => {
    await open(page, samples.agreement);
    // 17 is a landscape page.
    for (const n of [24, 17]) {
      await press(page, n, 48);
      await landed(page, n, 48);
      await expect(counter(page)).toHaveText(`${n} of 48`);
    }
    await open(page, samples.bill);
    await press(page, 3, 3);
    await expect(counter(page)).toHaveText('3 of 3');
    await expect.poll(async () => await atEnd(page) || Math.abs(await short(page, 3, 3)) < 2).toBe(true);
  });

  test('pointing at the line shows a small picture of that page and its number', async ({ page, samples }) => {
    await open(page, samples.agreement);
    const at = await spot(page, 24, 48);
    await page.mouse.move(at.x, at.y);
    const peek = page.locator('.line-peek');
    await expect(peek).toHaveText('Page 24');
    await expect(peek.locator('img')).toHaveAttribute('src', /\/pages\/24\?/);
    await page.mouse.move(600, 300);
    await expect(peek).toBeHidden();
  });

  test('the small picture stays below the header and above the fade at the foot', async ({ page, samples }) => {
    await open(page, samples.agreement);
    const at = await spot(page, 1, 48);
    await page.mouse.move(at.x, at.y);
    await expect(page.locator('.line-peek img')).toBeVisible();
    const header = await page.locator('.top:visible').first().boundingBox();
    expect((await page.locator('.line-peek').boundingBox()).y).toBeGreaterThanOrEqual(header.y + header.height);

    const last = await spot(page, 48, 48);
    await page.mouse.move(last.x, last.y);
    await expect(page.locator('.line-peek')).toHaveText('Page 48');
    const fade = await page.locator('.fade-bottom:visible').first().boundingBox();
    const peek = await page.locator('.line-peek').boundingBox();
    expect(peek.y + peek.height).toBeLessThanOrEqual(fade.y);
  });

  test('dragging along the line moves through the document under the pointer', async ({ page, samples }) => {
    await open(page, samples.agreement);
    const from = await spot(page, 2, 48);
    const to = await spot(page, 30, 48);
    await page.mouse.move(from.x, from.y);
    await page.mouse.down();
    await page.mouse.move(to.x, to.y, { steps: 8 });
    await expect(counter(page)).toHaveText('30 of 48');
    // Half a page's stretch down, so half way down that page.
    await expect.poll(() => leaf(page, 30).evaluate((el) => {
      const r = el.getBoundingClientRect();
      return Math.abs((parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop) - r.top) / r.height - 0.5) < 0.05;
    })).toBe(true);
    await page.mouse.up();
    await expect(counter(page)).toHaveText('30 of 48');
  });

  test('the bright part of the line is what is in the window', async ({ page, samples }) => {
    await open(page, samples.agreement);
    // Where the bright part starts, in pages from the start of the line.
    const lit = async () => {
      const [a, b] = await Promise.all([line(page).boundingBox(), page.locator('.line-lit').boundingBox()]);
      return ((b.y - a.y) / a.height) * 48;
    };
    await expect.poll(lit).toBeLessThan(0.2);
    await press(page, 24, 48);
    await expect.poll(async () => Math.abs(await lit() - 23)).toBeLessThan(0.1);
    // A turn of the wheel is lost while the press's smooth scroll still runs.
    await page.evaluate(() => new Promise((rested) => {
      let last;
      let still = 0;
      const look = () => {
        still = scrollY === last ? still + 1 : 0;
        last = scrollY;
        if (still < 10) requestAnimationFrame(look);
        else rested();
      };
      look();
    }));
    await page.mouse.move(600, 400);
    await page.mouse.wheel(0, 4000);
    await expect.poll(lit).toBeGreaterThan(24);
  });

  test('the line numbers every page of a short document and every so many of a long one', async ({ page, samples }) => {
    const numbers = async () => (await page.locator('.line-n').allTextContents()).map(Number);
    await open(page, samples.bill);
    await expect.poll(numbers).toEqual([1, 2, 3]);
    await open(page, samples.agreement);
    await expect.poll(numbers).toEqual([1, 5, 10, 15, 20, 25, 30, 35, 40, 45, 48]);
    await open(page, samples.book);
    await expect.poll(async () => (await numbers()).at(-1)).toBe(500);
    expect((await numbers()).length).toBeLessThan(30);
    expect(await line(page).evaluate((el) => el.querySelectorAll('*').length)).toBeLessThan(60);
  });

  test('pages with a match for the search are marked, and said', async ({ page, samples }) => {
    await open(page, samples.agreement, '?q=standing%20charge&page=6');
    await expect(page.locator('.line-mark')).toHaveCount(3);
    await expect(line(page)).toHaveAccessibleDescription('Matches on pages 6, 23 and 44');
    await press(page, 23, 48);
    await expect(line(page)).toHaveAttribute('aria-valuetext', 'Page 23 of 48, has a match');
  });

  test('a press or a drag on the line leaves the scroll keys to the paper', async ({ page, samples }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await open(page, samples.agreement);
    const paged = async (n) => {
      await expect(counter(page)).toHaveText(`${n} of 48`);
      await expect(line(page)).not.toBeFocused();
      const from = await page.evaluate(() => scrollY);
      const moved = () => page.evaluate((y) => scrollY - y, from);
      await page.keyboard.press('PageDown');
      // Once it rests: the counter still says the old page while the scroll is under way.
      await expect.poll(async () => {
        const by = await moved();
        await page.waitForTimeout(200);
        return by > 0 && by === await moved();
      }).toBe(true);
      // A window's height on, not ten pages.
      expect(await moved()).toBeLessThan(await page.evaluate(() => innerHeight));
      await expect(counter(page)).toHaveText(new RegExp(`^(${n}|${n + 1}) of 48$`));
    };
    await press(page, 31, 48);
    await paged(31);
    const from = await spot(page, 20, 48);
    const to = await spot(page, 8, 48);
    await page.mouse.move(from.x, from.y);
    await page.mouse.down();
    await page.mouse.move(to.x, to.y, { steps: 4 });
    await page.mouse.up();
    await paged(8);
  });

  test('the line works from the keyboard and says the page', async ({ page, samples }) => {
    await open(page, samples.agreement);
    await line(page).focus();
    await expect(line(page)).toHaveAttribute('aria-valuetext', 'Page 1 of 48');
    for (const [key, n] of [['ArrowDown', 2], ['ArrowRight', 3], ['ArrowUp', 2], ['PageDown', 12], ['End', 48], ['PageUp', 38], ['Home', 1], ['ArrowDown', 2]]) {
      await page.keyboard.press(key);
      await expect(line(page)).toHaveAttribute('aria-valuetext', `Page ${n} of 48`);
      await expect(counter(page)).toHaveText(`${n} of 48`);
    }
    await landed(page, 2, 48);
    // One stop for the keyboard, whatever is on the line.
    expect(await line(page).evaluate((el) => el.parentElement.querySelectorAll('[tabindex], button, a').length)).toBe(1);
  });

  test('a document of one page has no line', async ({ page, samples }) => {
    await page.goto(`/#/doc/${samples.receipt}`, { waitUntil: 'commit' });
    await expect(leaf(page, 1, 1)).toBeVisible();
    await expect(line(page)).toHaveCount(0);
    await expect(handle(page)).toHaveCount(0);
  });

  test('a window made narrow has the handle instead, and made wide the line again', async ({ page, samples }) => {
    await open(page, samples.agreement);
    await expect(line(page)).toBeVisible();
    await page.setViewportSize({ width: 800, height: 900 });
    await expect(line(page)).toHaveCount(0);
    await expect(handle(page)).toHaveCount(1);
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(line(page)).toBeVisible();
    await expect(handle(page)).toHaveCount(0);
  });
});

test.describe('on a narrow window', () => {
  test.skip(({ viewport }) => viewport.width >= 1060, 'the handle is for a narrow window');

  const scrollBy = (page, y) => page.evaluate((by) => window.scrollBy({ top: by, behavior: 'instant' }), y);

  // A scroll the page hears of in the same task. The browser's own event waits for a frame, and on a busy machine the
  // handle may be gone again before anything has looked at it.
  const nudger = (page) => page.evaluateHandle(() => (by) => {
    window.scrollBy({ top: by, behavior: 'instant' });
    window.dispatchEvent(new Event('scroll'));
  });

  test('scrolling within one page writes nothing to the handle but where it stands', async ({ page, samples }) => {
    await open(page, samples.agreement, '?page=3');
    await landed(page, 3, 48);
    // All in one task, so that the handle cannot rest between the scrolls.
    const seen = await handle(page).evaluate((el, nudge) => {
      nudge(12);
      const on = el.classList.contains('on');
      const writes = new MutationObserver(() => {});
      writes.observe(el, { subtree: true, childList: true, characterData: true, attributes: true });
      for (let i = 0; i < 3; i += 1) nudge(12);
      return { on, written: writes.takeRecords().filter((m) => m.attributeName !== 'style').length };
    }, await nudger(page));
    expect(seen).toEqual({ on: true, written: 0 });
  });

  test('a handle with the page number comes as the page scrolls, and goes once it rests', async ({ page, samples }) => {
    // Or it may still be fading in, and not yet count as visible.
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await open(page, samples.agreement);
    await expect(leaf(page, 1)).toBeVisible();
    await barRisen(page);
    await expect(handle(page)).toBeHidden();
    // The browser's own event, looked at as it arrives: the app's listener, added before this one, has had it.
    const came = await page.evaluate(() => new Promise((done) => {
      addEventListener('scroll', () => done(document.querySelector('.line-handle').classList.contains('on')), { once: true });
      window.scrollBy({ top: 1500, behavior: 'instant' });
    }));
    expect(came).toBe(true);
    await expect(counter(page)).not.toHaveText('1 of 48');
    const seen = await handle(page).evaluate((el, nudge) => {
      nudge(2);
      const r = el.getBoundingClientRect();
      return {
        visibility: getComputedStyle(el).visibility,
        number: el.textContent,
        counter: document.querySelector('.bar.doc .at .count').textContent,
        side: Math.min(r.width, r.height),
        above: document.querySelector(innerWidth < 700 ? '.nav' : '.bar.doc').getBoundingClientRect().top - r.bottom,
      };
    }, await nudger(page));
    expect(seen.visibility).toBe('visible');
    expect(seen.number).toBe(seen.counter.split(' ')[0]);
    expect(seen.side).toBeGreaterThanOrEqual(44);
    expect(seen.above).toBeGreaterThan(0);
    await expect(handle(page)).toHaveAttribute('aria-hidden', 'true');
    await expect(handle(page)).toBeHidden();
    await expect(line(page)).toHaveCount(0);
  });

  test('the handle dragged once takes the reader far on', async ({ page, samples }) => {
    await open(page, samples.agreement);
    await expect(leaf(page, 1)).toBeVisible();
    await barRisen(page);
    await scrollBy(page, 300);
    // Kept out until it is held, however long the steps to it take.
    const keeping = await page.evaluateHandle((nudge) => {
      let by = 2;
      nudge(by);
      return setInterval(() => nudge(by = -by), 200);
    }, await nudger(page));
    await expect(handle(page)).toBeVisible();
    const r = await handle(page).boundingBox();
    const room = (await page.locator(page.viewportSize().width < 700 ? '.nav' : '.bar.doc').boundingBox()).y - (r.y + r.height);
    await page.mouse.move(r.x + r.width - 20, r.y + r.height / 2);
    await page.mouse.down();
    await keeping.evaluate((timer) => clearInterval(timer));
    await page.mouse.move(r.x + r.width - 20, r.y + r.height / 2 + room * 0.62, { steps: 4 });
    await expect.poll(async () => Number((await counter(page).textContent()).split(' ')[0])).toBeGreaterThan(25);
    const now = Number((await counter(page).textContent()).split(' ')[0]);
    expect(now).toBeLessThan(36);
    await expect(handle(page)).toHaveText(String(now));
    // Held, it stays however long the page is still.
    await page.waitForTimeout(1600);
    await expect(handle(page)).toBeVisible();
    await page.mouse.up();
    await expect(handle(page)).toBeHidden();
  });

  test('a document of three pages has no handle', async ({ page, samples }) => {
    await open(page, samples.bill);
    await expect(leaf(page, 1, 3)).toBeVisible();
    await expect(handle(page)).toHaveCount(0);
  });
});
