// The pages of a document as one scroll: moving through them, and never being moved by them.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });

const leaf = (page, n, of = 48) => page.getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const picture = (page, n, of = 48) => page.getByRole('img', { name: `Page ${n} of ${of}`, exact: true });
const counter = (page) => page.locator('.bar.doc .at .count');
const open = (page, id, n) => page.goto(`/#/doc/${id}${n ? `?page=${n}` : ''}`, { waitUntil: 'commit' });
const topOf = (page, n, of) => leaf(page, n, of).evaluate((el) => el.getBoundingClientRect().top);
const shape = (page, n, of) => leaf(page, n, of).evaluate((el) => el.offsetHeight / el.offsetWidth);

// As the reader's own scroll, in every engine: the page has not asked for it.
const scrollBy = (page, y) => page.evaluate((by) => new Promise((done) => {
  addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
  window.scrollBy({ top: by, behavior: 'instant' });
}), y);

// The room between the bars, and the line in it that a reader's eyes are taken to be on.
const between = (page) => page.evaluate(() => {
  const top = parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop);
  // Where it rests, though it has slid away.
  const bottom = document.querySelector('.bar.doc').offsetTop - 8;
  return { top, bottom, line: top + (bottom - top) * 0.35 };
});

const barRisen = (page) => page.waitForFunction(() => document.querySelector('.bar.doc').parentElement.getAnimations({ subtree: true }).every((a) => a.playState !== 'running'));

// What is on the line, as a page and how far down it that is; and where that spot is now.
async function onTheLine(page) {
  const { line } = await between(page);
  return page.evaluate((y) => {
    const on = [...document.querySelectorAll('.leaf')].find((el) => el.getBoundingClientRect().bottom > y);
    const r = on.getBoundingClientRect();
    return { label: on.getAttribute('aria-label'), down: (y - r.top) / r.height, y };
  }, line);
}
const movedBy = (page, spot) => page.evaluate(({ label, down, y }) => {
  const r = document.querySelector(`.leaf[aria-label="${label}"]`).getBoundingClientRect();
  return Math.abs(r.top + down * r.height - y);
}, spot);

// Holds back what is asked for at url until the returned function is called.
async function holdBack(page, url, answer = (route) => route.continue()) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => { await gate; await answer(route); });
  return release;
}

// The pages asked for, in order, and the most that were on their way at once.
function asked(page) {
  const seen = { pages: [], most: 0, open: new Set() };
  const number = (r) => Number(/\/pages\/(\d+)\?/.exec(r.url())?.[1]);
  page.on('request', (r) => {
    if (!number(r)) return;
    seen.pages.push(number(r));
    seen.open.add(r);
    seen.most = Math.max(seen.most, seen.open.size);
  });
  for (const type of ['requestfinished', 'requestfailed']) page.on(type, (r) => seen.open.delete(r));
  return seen;
}

test('every page follows the one before in the window’s own scroll, from the first to the last', async ({ page, samples }) => {
  await open(page, samples.bill);
  await expect(picture(page, 1, 3)).toBeVisible();
  const read = [await counter(page).textContent()];
  const end = () => page.evaluate(() => scrollY + innerHeight >= document.documentElement.scrollHeight - 2);
  while (!await end()) {
    await scrollBy(page, 200);
    const now = await counter(page).textContent();
    if (now !== read.at(-1)) read.push(now);
  }
  expect(read).toEqual(['1 of 3', '2 of 3', '3 of 3']);
  await expect(picture(page, 3, 3)).toBeVisible();
  // Nothing around the pages scrolls by itself.
  expect(await page.locator('.reader').evaluate((el) => [el, ...el.querySelectorAll('*')].filter((n) => n.scrollHeight > n.clientHeight + 1 && /auto|scroll/.test(getComputedStyle(n).overflowY)).length)).toBe(0);
});

for (const sizes of ['known', 'late', 'missing']) {
  test(`a landscape page that comes late moves nothing below it, with the shapes ${sizes}`, async ({ page, samples, expectError }) => {
    const path = `/api/documents/${samples.agreement}/sizes`;
    const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
    let tellSizes = () => {};
    if (sizes === 'late') tellSizes = await holdBack(page, `**${path}`);
    if (sizes === 'missing') {
      await page.route(`**${path}`, (route) => route.fulfill({ status: 422, json: { error: 'no' } }));
      expectError(422, path);
    }
    await open(page, samples.agreement, 18);
    await expect(picture(page, 18)).toBeVisible();
    await scrollBy(page, 150);
    await expect(leaf(page, 17)).toHaveAttribute('aria-busy', 'true');
    if (sizes === 'known') await expect.poll(() => shape(page, 17)).toBeLessThan(1);
    else expect(await shape(page, 17)).toBeGreaterThan(1);
    const spot = await onTheLine(page);
    tellSizes();
    if (sizes === 'late') await expect.poll(() => shape(page, 17)).toBeLessThan(1);
    expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
    release();
    await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
    await expect.poll(() => shape(page, 17)).toBeLessThan(1);
    expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
  });
}

test('while a finger is down a page takes no other height, and its picture is shown whole in the room it has', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.agreement}/sizes`;
  await page.route(`**${path}`, (route) => route.fulfill({ status: 422, json: { error: 'no' } }));
  expectError(422, path);
  const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollBy(page, 150);
  // Touch events as a browser would send them, which no test driver can make in every engine.
  const touch = (type, touches) => picture(page, 18).evaluate((el, [name, count]) => {
    const e = new Event(name, { bubbles: true });
    Object.defineProperty(e, 'touches', { value: Array(count).fill({ clientX: 100, clientY: 300 }) });
    el.dispatchEvent(e);
  }, [type, touches]);
  await touch('touchstart', 1);
  const spot = await onTheLine(page);
  release();
  await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
  expect(await shape(page, 17)).toBeGreaterThan(1);
  await touch('touchend', 0);
  await expect.poll(() => shape(page, 17)).toBeLessThan(1);
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
});

test('a page that changes just as the reader scrolls does not take the scroll back', async ({ page, samples }) => {
  await open(page, samples.agreement, 30);
  await expect(picture(page, 30)).toBeVisible();
  // Before the browser has told of the scroll.
  const moved = await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    const from = scrollY;
    window.scrollBy({ top: 260, behavior: 'instant' });
    st.scroll.pages.hold(() => {});
    return scrollY - from;
  });
  expect(moved).toBe(260);
});

test('what is being read stays on its line as the window changes width', async ({ page, samples }) => {
  const { width, height } = page.viewportSize();
  await open(page, samples.agreement, 30);
  await expect(picture(page, 30)).toBeVisible();
  await scrollBy(page, 260);
  // The bar rises into its place, and the line is measured from it.
  await barRisen(page);
  const spot = await onTheLine(page);
  const column = () => leaf(page, 30).evaluate((el) => el.offsetWidth);
  const was = await column();
  // Below 700 there is less room above the pages too.
  await page.setViewportSize({ width: width > 700 ? 690 : 330, height });
  await expect.poll(column).toBeLessThan(was);
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
  await page.setViewportSize({ width, height });
  await expect.poll(column).toBe(was);
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
});

test('pages flown past are not asked for, and no more than two are on their way at once', async ({ page, samples }) => {
  // As in a flick, which tells of no end until it is over. Told of one in every frame, the flight would be a row of stops.
  await noScrollend(page);
  const seen = asked(page);
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  // The pages after it too, since one given up on is told of only after the next has been asked for.
  await expect.poll(() => seen.pages.length > 2 && seen.open.size === 0).toBe(true);
  // One flight, a stretch in every frame.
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
  await expect(picture(page, n, 500)).toBeVisible();
  expect(seen.pages.filter((p) => p > 5 && p < n - 2)).toEqual([]);
  expect(seen.most).toBeLessThanOrEqual(2);
  // Away from the window a page is an empty place.
  expect(await page.locator('.face:not(:empty)').count()).toBeLessThan(15);
});

test('a page that fails says so in its place and can be tried again, and nothing else moves', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.bill}/pages/2`;
  await page.route(`**${path}?*`, (route) => route.fulfill({ status: 422 }), { times: 1 });
  expectError(422, path);
  await open(page, samples.bill);
  await expect(leaf(page, 2, 3).getByRole('alert')).toContainText('This page couldn’t be shown.');
  await expect(picture(page, 1, 3)).toBeVisible();
  const tops = () => Promise.all([1, 2, 3].map((n) => topOf(page, n, 3)));
  await page.keyboard.press('ArrowRight');
  await expect.poll(async () => Math.round(await topOf(page, 2, 3) - (await between(page)).top)).toBe(0);
  await expect(picture(page, 3, 3)).toBeVisible();
  const were = await tops();
  await leaf(page, 2, 3).getByRole('button', { name: 'Try again' }).click();
  await expect(picture(page, 2, 3)).toBeVisible();
  expect(await tops()).toEqual(were);
});

test('the counter names the page that fills most of the window', async ({ page, samples }) => {
  await open(page, samples.agreement, 16);
  await expect(counter(page)).toHaveText('16 of 48');
  // The bar rises into its place.
  await barRisen(page);
  const { top, bottom } = await between(page);
  for (let i = 0; i < 14; i += 1) {
    await scrollBy(page, 130);
    const most = await page.evaluate(([from, to]) => {
      const part = (el) => { const r = el.getBoundingClientRect(); return Math.min(r.bottom, to) - Math.max(r.top, from); };
      const all = [...document.querySelectorAll('.leaf')];
      return all.indexOf(all.reduce((a, b) => (part(b) > part(a) ? b : a))) + 1;
    }, [top, bottom]);
    await expect(counter(page)).toHaveText(`${most} of 48`);
  }
});

test('at the very end the counter names the last page, though the one before is seen as well', async ({ page, samples }) => {
  // Pages small enough for the last two to be seen whole.
  await page.setViewportSize({ width: 700, height: 3000 });
  await open(page, samples.bill);
  await expect(picture(page, 1, 3)).toBeVisible();
  await scrollBy(page, 100_000);
  await expect(counter(page)).toHaveText('3 of 3');
});

test('going to a page reaches its very top, and it is the page counted from until the reader scrolls', async ({ page, samples }) => {
  // So tall that the page after a landscape one fills more of the window.
  await page.setViewportSize({ width: page.viewportSize().width, height: 1400 });
  await open(page, samples.agreement, 16);
  await expect(picture(page, 16)).toBeVisible();
  const lands = async (n) => {
    await expect(counter(page)).toHaveText(`${n} of 48`);
    await expect.poll(async () => Math.abs(await topOf(page, n) - (await between(page)).top)).toBeLessThanOrEqual(1);
    await expect(counter(page)).toHaveText(`${n} of 48`);
  };
  await page.keyboard.press('ArrowRight');
  await lands(17);
  await page.keyboard.press('j');
  await lands(18);
  await page.keyboard.press('k');
  await lands(17);
  // Three in a row go three pages on, though none has been reached yet.
  for (let i = 0; i < 3; i += 1) await page.keyboard.press('ArrowRight');
  await lands(20);
  await page.keyboard.press('Home');
  await expect(counter(page)).toHaveText('1 of 48');
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(0);
  await page.keyboard.press('End');
  await expect(counter(page)).toHaveText('48 of 48');
  await expect(picture(page, 48)).toBeInViewport();
});

test('an old link opens at the top of its page, and the address follows the reader without steps for Back', async ({ page, samples }) => {
  await open(page, samples.agreement, 5);
  await expect(picture(page, 5)).toBeVisible();
  await expect(counter(page)).toHaveText('5 of 48');
  expect(Math.abs(await topOf(page, 5) - (await between(page)).top)).toBeLessThanOrEqual(1);
  const steps = await page.evaluate(() => history.length);
  await scrollBy(page, await topOf(page, 9));
  await expect(page).toHaveURL(/\?page=9$/);
  expect(await page.evaluate(() => history.length)).toBe(steps);
});

test('below the last page is the way to the next document, and the scroll does not run on into it', async ({ page, samples }) => {
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 2 }), [samples.bill, samples.receipt]);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, samples.bill);
  await expect(picture(page, 1, 3)).toBeVisible();
  const next = page.locator('.reader').getByRole('button', { name: 'Next document' });
  await page.keyboard.press('End');
  await expect.poll(() => topOf(page, 3, 3)).toBeLessThan(page.viewportSize().height);
  expect(await next.evaluate((el) => el.getBoundingClientRect().top - [...document.querySelectorAll('.leaf')].at(-1).getBoundingClientRect().bottom)).toBeGreaterThanOrEqual(0);
  await next.click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${samples.receipt}$`));
  await expect(picture(page, 1, 1)).toBeVisible();
  await expect(next).toHaveCount(0);
});

test('a change of size keeps the spot it is made about, and no size is taller than a browser can lay out', async ({ page, samples }) => {
  await open(page, samples.book, 250);
  await expect(picture(page, 250, 500)).toBeVisible();
  await scrollBy(page, 200);
  const result = await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    const { pages } = st.scroll;
    const spot = pages.point(innerWidth / 2, 400);
    const at = () => {
      const r = document.querySelectorAll('.leaf')[spot.n - 1].getBoundingClientRect();
      return r.top + spot.fy * r.height + spot.over;
    };
    const moved = [2.5, 0.5, 1].map((z) => { pages.setZoom(z, spot); return Math.abs(at() - 400); });
    const z = pages.setZoom(1000, spot);
    return { moved, z, tall: document.documentElement.scrollHeight };
  });
  for (const by of result.moved) expect(by).toBeLessThanOrEqual(1);
  expect(result.z).toBeGreaterThan(4);
  expect(result.tall).toBeLessThan(8.1e6);
});

// Touch events as a browser would send them, which no test driver can make in every engine.
const touch = (target, type, count) => target.evaluate((el, [name, n]) => {
  const e = new Event(name, { bubbles: true });
  Object.defineProperty(e, 'touches', { value: Array(n).fill({ clientX: 100, clientY: 300 }) });
  el.dispatchEvent(e);
}, [type, count]);
const frames = (page) => page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
// A reader's scroll that goes on, a few pixels in every frame, until stop() is called. No scrollend comes of it.
async function keepScrolling(page, by) {
  await page.evaluate((px) => {
    window.moving = true;
    window.scrolled = 0;
    const step = () => { if (!window.moving) return; window.scrollBy({ top: px, behavior: 'instant' }); window.scrolled += px; requestAnimationFrame(step); };
    step();
  }, by);
  return () => page.evaluate(() => { window.moving = false; });
}
const noScrollend = (page) => page.addInitScript(() => addEventListener('scrollend', (e) => e.stopImmediatePropagation()));
const noShapes = async (page, id, expectError) => {
  const path = `/api/documents/${id}/sizes`;
  await page.route(`**${path}`, (route) => route.fulfill({ status: 422, json: { error: 'no' } }));
  expectError(422, path);
};

test('a window that only changes its height under a finger moves nothing until the finger lifts', async ({ page, samples, expectError }) => {
  await noShapes(page, samples.agreement, expectError);
  const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollBy(page, 150);
  await barRisen(page);
  await touch(picture(page, 18), 'touchstart', 1);
  release();
  await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
  const from = await page.evaluate(() => scrollY);
  const { width, height } = page.viewportSize();
  await page.setViewportSize({ width, height: height + 60 });
  await frames(page);
  expect(await page.evaluate(() => scrollY)).toBe(from);
  expect(await shape(page, 17)).toBeGreaterThan(1);
  await touch(picture(page, 18), 'touchend', 0);
  await expect.poll(() => shape(page, 17)).toBeLessThan(1);
});

test('a window that changes height in mid-flight asks for no page flown past', async ({ page, samples }) => {
  const seen = asked(page);
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  await expect.poll(() => seen.pages.length > 2 && seen.open.size === 0).toBe(true);
  await page.evaluate(() => new Promise((done) => {
    const to = document.querySelectorAll('.slot')[199].getBoundingClientRect().top + scrollY;
    const step = () => {
      window.scrollBy(0, 9000);
      dispatchEvent(new Event('resize'));
      if (scrollY < to) requestAnimationFrame(step); else done();
    };
    step();
  }));
  await expect(counter(page)).toHaveText(/^[23]\d\d of 500$/);
  const n = parseInt(await counter(page).textContent(), 10);
  await expect(picture(page, n, 500)).toBeVisible();
  expect(seen.pages.filter((p) => p > 5 && p < n - 2)).toEqual([]);
});

test('an ask that is due as the reader flies on is not made', async ({ page, samples }) => {
  // A scrollend would look, and so put the ask off again, before it is made.
  await noScrollend(page);
  const seen = asked(page);
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  await expect.poll(() => seen.pages.length > 2 && seen.open.size === 0).toBe(true);
  await page.evaluate(async () => {
    const frame = () => new Promise(requestAnimationFrame);
    const to = (n) => window.scrollTo(0, document.querySelectorAll('.slot')[n - 1].offsetTop);
    window.scrollBy(0, 5);
    await frame();
    await frame();
    // Busy for longer than the wait before an ask, and then on to another page.
    const until = performance.now() + 150;
    while (performance.now() < until);
    to(100);
    // The timer that has come due runs before this one, ahead of the frame that tells of the scroll.
    await new Promise((done) => setTimeout(done));
    // One frame only: on a slow machine a second would be long enough to count as a stop.
    await frame();
    to(300);
  });
  await expect(picture(page, 300, 500)).toBeVisible();
  expect(seen.pages.filter((p) => p > 50 && p < 290)).toEqual([]);
});

test('a flick is not taken for a stop when the frame that tells of it is slow', async ({ page, samples }) => {
  await noScrollend(page);
  const seen = asked(page);
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  await expect.poll(() => seen.pages.length > 2 && seen.open.size === 0).toBe(true);
  await page.evaluate(async () => {
    const frame = () => new Promise(requestAnimationFrame);
    const to = (n) => window.scrollTo(0, document.querySelectorAll('.slot')[n - 1].offsetTop);
    // Heard after the pages have heard of it, and before they look: longer than the time slow scrolling is judged by.
    addEventListener('scroll', () => {
      const until = performance.now() + 300;
      while (performance.now() < until);
    }, { once: true });
    to(100);
    await frame();
    await frame();
    to(300);
  });
  await expect(picture(page, 300, 500)).toBeVisible();
  expect(seen.pages.filter((p) => p > 50 && p < 290)).toEqual([]);
});

test('a place gone to by an element is still kept once the element is drawn anew', async ({ page, samples }) => {
  await open(page, samples.agreement, 6);
  await expect(picture(page, 6)).toBeVisible();
  await barRisen(page);
  const tops = await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    const { pages } = st.scroll;
    const redo = pages.decorate((n, layer) => {
      const spot = layer.appendChild(document.createElement('i'));
      spot.style.cssText = 'position: absolute; top: 60%';
    });
    const spot = () => document.querySelectorAll('.leaf')[5].querySelector('.layer i');
    const top = () => spot().getBoundingClientRect().top;
    await pages.go(6, { el: spot(), y: 300, jump: true });
    const was = top();
    redo();
    pages.hold();
    return [was, top()];
  });
  for (const top of tops) expect(Math.abs(top - 300)).toBeLessThanOrEqual(1);
});

test('a scroll that is over moves the window no more', async ({ page, samples }) => {
  await open(page, samples.agreement, 5);
  await expect(picture(page, 5)).toBeVisible();
  const result = await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    const { pages } = st.scroll;
    pages.end();
    const from = scrollY;
    const went = await Promise.race([Promise.all([pages.go(20), pages.next(1)]), new Promise((done) => setTimeout(done, 2000, 'never'))]);
    return { went, moved: scrollY - from };
  });
  expect(result).toEqual({ went: [false, false], moved: 0 });
});

test('End goes to the foot of a page taller than the window', async ({ page, samples }) => {
  await open(page, samples.receipt);
  await expect(picture(page, 1, 1)).toBeVisible();
  await barRisen(page);
  await page.keyboard.press('End');
  await expect.poll(async () => Math.abs(await leaf(page, 1, 1).evaluate((el) => el.getBoundingClientRect().bottom) - (await between(page)).bottom)).toBeLessThanOrEqual(1);
});

test('Home goes to the very start, even where the first page begins far down the window', async ({ page, samples }) => {
  await open(page, samples.agreement, 5);
  await expect(picture(page, 5)).toBeVisible();
  // As what stands above the pages on a narrow window.
  await page.evaluate(() => {
    const above = document.createElement('div');
    above.style.height = '1200px';
    document.querySelector('.pages-column').before(above);
  });
  await page.keyboard.press('Home');
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(0);
});

test('the first page asked for is the one the address names', async ({ page, samples }) => {
  const seen = asked(page);
  await open(page, samples.book, 250);
  await expect(picture(page, 250, 500)).toBeVisible();
  expect(seen.pages[0]).toBe(250);
});

test('a glance that runs across the pages asks only for the one it rests on', async ({ page, samples }) => {
  const small = [];
  page.on('request', (r) => { const n = /\/pages\/(\d+)\?w=480$/.exec(r.url())?.[1]; if (n) small.push(Number(n)); });
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    for (let n = 200; n <= 212; n += 1) {
      st.pages.peek(n);
      await new Promise((done) => setTimeout(done, 5));
    }
  });
  await expect.poll(() => page.evaluate(async () => (await window.appModule('document/state.js')).st.pages.peek(212))).toContain('/pages/212?');
  // A narrow window asks for the pages in view at this width too.
  expect(small.filter((n) => n > 50)).toEqual([212]);
});

test('at the end the last page is counted, though the browser says the window is shorter than it is', async ({ page, samples }) => {
  // Pages small enough for the last two to be seen whole.
  await page.setViewportSize({ width: 700, height: 3000 });
  await open(page, samples.bill);
  await expect(picture(page, 1, 3)).toBeVisible();
  // As on a phone whose address bar has slid away.
  await page.evaluate(() => Object.defineProperty(document.documentElement, 'clientHeight', { configurable: true, get: () => innerHeight - 100 }));
  await scrollBy(page, 100_000);
  await expect(counter(page)).toHaveText('3 of 3');
});

test('a change of size made about a spot keeps it sideways too where the window scrolls', async ({ page, samples, browserName, isMobile }) => {
  test.skip(isMobile && browserName === 'chromium', 'a phone’s Chrome widens its window instead of scrolling it sideways');
  await open(page, samples.agreement, 5);
  await expect(picture(page, 5)).toBeVisible();
  await barRisen(page);
  const moved = await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    const { pages } = st.scroll;
    pages.setZoom(3);
    const r = document.querySelectorAll('.leaf')[4].getBoundingClientRect();
    const spot = pages.point(innerWidth * 0.3, Math.max(200, r.top + 50));
    const off = () => {
      const now = document.querySelectorAll('.leaf')[spot.n - 1].getBoundingClientRect();
      return Math.abs(now.left + spot.fx * now.width + spot.beside - spot.x);
    };
    return [4, 3].map((z) => { pages.setZoom(z, spot); return off(); });
  });
  for (const by of moved) expect(by).toBeLessThanOrEqual(1);
});

test('nothing waiting its turn is asked for once the pages are covered', async ({ page, samples }) => {
  const seen = asked(page);
  const release = await holdBack(page, `**/api/documents/${samples.book}/pages/*`);
  await open(page, samples.book, 100);
  await expect.poll(() => seen.pages.length).toBe(2);
  await page.evaluate(async () => (await window.appModule('document/state.js')).st.scroll.pages.pause());
  release();
  await expect(picture(page, 100, 500)).toBeVisible();
  await expect.poll(() => seen.open.size).toBe(0);
  expect(seen.pages.length).toBe(2);
});

test('a page’s new height waits while the scroll goes on, though no finger is down', async ({ page, samples, expectError }) => {
  await noScrollend(page);
  await noShapes(page, samples.agreement, expectError);
  const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollBy(page, 150);
  const stop = await keepScrolling(page, 1);
  release();
  await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
  await frames(page);
  expect(await shape(page, 17)).toBeGreaterThan(1);
  await stop();
  await expect.poll(() => shape(page, 17)).toBeLessThan(1);
});

test('pages that go by slowly are asked for while the scroll goes on', async ({ page, samples }) => {
  // A slow machine takes as long as it takes: what ends the test is how far it has scrolled.
  test.slow();
  await noScrollend(page);
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  const further = page.waitForRequest((r) => Number(/\/pages\/(\d+)\?/.exec(r.url())?.[1]) > 5, { timeout: 0 }).then(() => 'asked for');
  const scrolled = page.evaluate(() => new Promise((done) => {
    const far = document.querySelectorAll('.slot')[7].offsetTop;
    // A few pixels in every frame: slow however long a frame takes.
    const step = () => {
      window.scrollBy({ top: 8, behavior: 'instant' });
      if (window.scrollY < far) requestAnimationFrame(step);
      else done('scrolled past without');
    };
    step();
  })).catch(() => {});
  expect(await Promise.race([further, scrolled])).toBe('asked for');
});

test('pictures of pages left far behind are let go', async ({ page, samples }) => {
  await open(page, samples.book);
  for (const n of [1, 30, 60, 90]) {
    if (n > 1) await page.evaluate(async (to) => (await window.appModule('document/state.js')).st.scroll.pages.go(to, { jump: true }), n);
    await expect(picture(page, n, 500)).toBeVisible();
  }
  const held = () => page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    return [1, 90].map((n) => st.pages.at(n).src !== null);
  });
  await expect.poll(held).toEqual([false, true]);
});

// A landscape page still in a portrait page's box as its picture comes, so that the picture lies in the middle of it
// with blank above and below.
for (const [where, at] of [['the picture', 0.4], ['the blank above the picture', 0.1], ['the blank below the picture', 0.8]]) {
  test(`with ${where} on the reading line, a page taking its picture’s shape leaves the picture where it is`, async ({ page, samples, expectError }) => {
    await noShapes(page, samples.agreement, expectError);
    // With no other page drawn, page 17 is all there is to read as it comes.
    await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/pages/(?!17\\?)`));
    const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
    await open(page, samples.agreement, 17);
    await expect(leaf(page, 17)).toHaveAttribute('aria-busy', 'true');
    await barRisen(page);
    const { line } = await between(page);
    await leaf(page, 17).evaluate((el, [y, part]) => new Promise((done) => {
      const r = el.getBoundingClientRect();
      addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
      window.scrollBy({ top: r.top + r.height * part - y, behavior: 'instant' });
    }), [line, at]);
    await touch(leaf(page, 17), 'touchstart', 1);
    release();
    await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
    expect(await shape(page, 17)).toBeGreaterThan(1);
    // The part of its box the picture is drawn in, shown whole and centred.
    const drawn = () => picture(page, 17).evaluate((el) => {
      const r = el.getBoundingClientRect();
      const height = Math.min(r.height, r.width * el.naturalHeight / el.naturalWidth);
      const top = r.top + (r.height - height) / 2;
      return { top, height };
    });
    const was = await drawn();
    // What is to stay: the spot of the picture on the line, or its edge nearer to the line.
    const part = Math.min(1, Math.max(0, (line - was.top) / was.height));
    await touch(leaf(page, 17), 'touchend', 0);
    await expect.poll(() => shape(page, 17)).toBeLessThan(1);
    const now = await drawn();
    expect(Math.abs(now.top + part * now.height - (was.top + part * was.height))).toBeLessThanOrEqual(1);
  });
}

test('the last page’s foot and a place gone to stay in a window made much shorter', async ({ page, samples }) => {
  const { width } = page.viewportSize();
  await page.setViewportSize({ width, height: 1100 });
  await open(page, samples.agreement);
  await expect(picture(page, 1)).toBeVisible();
  await barRisen(page);
  await page.keyboard.press('End');
  const foot = async () => Math.abs(await leaf(page, 48).evaluate((el) => el.getBoundingClientRect().bottom) - (await between(page)).bottom);
  await expect.poll(foot).toBeLessThanOrEqual(1);
  await page.setViewportSize({ width, height: 420 });
  await expect.poll(foot).toBeLessThanOrEqual(1);
  // As a match of a search or a section of the details, put part of the way down the window.
  await page.setViewportSize({ width, height: 1100 });
  await page.evaluate(async () => (await window.appModule('document/state.js')).st.scroll.pages.go(6, { y: 900, jump: true }));
  await page.setViewportSize({ width, height: 420 });
  await expect.poll(async () => {
    const { top, bottom } = await between(page);
    const y = await topOf(page, 6);
    return y >= top - 1 && y <= bottom;
  }).toBe(true);
});

test('a fraction of a pixel lost at each redraw does not add up in what is being read', async ({ page, samples }) => {
  await open(page, samples.agreement, 17);
  await expect(picture(page, 17)).toBeVisible();
  await scrollBy(page, 100);
  await barRisen(page);
  const spot = await onTheLine(page);
  for (let i = 1; i <= 16; i += 1) {
    await page.evaluate(async (by) => {
      // Too little to be put right on its own, as what rounding leaves behind.
      document.querySelector('.pages-column').style.marginTop = `${by}px`;
      (await window.appModule('document.js')).draw();
    }, i * 0.4);
  }
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
});

// Scrolls up until page 18's top is px below the reading line, so that the page before it covers the line.
const scrollAbove = async (page, px) => {
  await barRisen(page);
  const { line } = await between(page);
  await scrollBy(page, await topOf(page, 18) - line - px);
  await barRisen(page);
};
const heightOf = (page, n) => leaf(page, n).evaluate((el) => el.offsetHeight);

test('a page that comes late above a drawn one does not move it', async ({ page, samples, expectError }) => {
  await noShapes(page, samples.agreement, expectError);
  const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollAbove(page, 100);
  await expect(leaf(page, 17)).toHaveAttribute('aria-busy', 'true');
  const [was, height] = [await topOf(page, 18), await heightOf(page, 17)];
  release();
  await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
  await expect.poll(() => heightOf(page, 17)).toBeLessThan(height);
  expect(Math.abs(await topOf(page, 18) - was)).toBeLessThan(1);
});

test('a text that comes late above one being shown does not move it', async ({ page, samples }) => {
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=17(&|$)`));
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await page.locator('.bar.doc').getByRole('button', { name: /^Text$/ }).click();
  await expect(leaf(page, 18).locator('.words')).toBeVisible();
  await scrollAbove(page, 100);
  await expect(leaf(page, 17)).toHaveAttribute('aria-busy', 'true');
  const [was, height] = [await topOf(page, 18), await heightOf(page, 17)];
  release();
  await expect(leaf(page, 17).locator('.words')).toHaveCount(1);
  await expect.poll(() => heightOf(page, 17)).not.toBe(height);
  expect(Math.abs(await topOf(page, 18) - was)).toBeLessThan(1);
});

test('in the enlarged view too, a page that comes late above a drawn one does not move it', async ({ page, samples, expectError }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await noShapes(page, samples.agreement, expectError);
  const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await picture(page, 18).click({ position: { x: 100, y: 100 } });
  const view = page.getByRole('dialog', { name: 'Close up' });
  const near = (n) => view.getByRole('group', { name: `Page ${n} of 48`, exact: true });
  await expect(near(18).getByRole('img')).toBeVisible();
  await near(18).evaluate((el) => new Promise((done) => {
    const scroller = el.closest('.closeup-scroll');
    scroller.addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
    scroller.scrollBy({ top: el.getBoundingClientRect().top - innerHeight * 0.5, behavior: 'instant' });
  }));
  await expect(near(17)).toHaveAttribute('aria-busy', 'true');
  const at = () => near(18).evaluate((el) => el.getBoundingClientRect().top);
  const height = () => near(17).evaluate((el) => el.offsetHeight);
  const [was, tall] = [await at(), await height()];
  release();
  await expect(near(17)).toHaveAttribute('data-state', 'ok');
  await expect.poll(height).toBeLessThan(tall);
  expect(Math.abs(await at() - was)).toBeLessThan(1);
});

test('while the reader is still moving, a page between the reading line and a drawn one takes no other height', async ({ page, samples }) => {
  // Tall enough for two pages still to come above the drawn one.
  await page.setViewportSize({ width: 390, height: 1600 });
  await noScrollend(page);
  const tellSizes = await holdBack(page, `**/api/documents/${samples.agreement}/sizes`);
  await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/pages/1[67]\\?`));
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await barRisen(page);
  const { line, bottom } = await between(page);
  await scrollBy(page, await topOf(page, 18) - bottom + 150);
  expect(await topOf(page, 17)).toBeGreaterThan(line);
  // Where page 18 is on screen but for the reader's own scrolling: the same whether or not a slow machine makes the
  // page think the reader has stopped, and puts the scroll right itself.
  const at = () => leaf(page, 18).evaluate((el) => el.getBoundingClientRect().top + window.scrolled);
  const stop = await keepScrolling(page, -1);
  const was = await at();
  const came = page.waitForResponse(`**/api/documents/${samples.agreement}/sizes`);
  tellSizes();
  await came;
  await frames(page);
  expect(Math.abs(await at() - was)).toBeLessThan(1);
  await stop();
});

test('a switch to the text while the page on the line is still to come opens at that page', async ({ page, samples }) => {
  await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollAbove(page, 150);
  const was = await onTheLine(page);
  // With no text in yet, nothing but the switch decides where the reader is.
  await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=`));
  await page.locator('.bar.doc').getByRole('button', { name: /^Texts?$/ }).click();
  await expect(leaf(page, 17).locator('.words-wait')).toBeAttached();
  const now = await onTheLine(page);
  expect(now.label).toBe(was.label);
  expect(Math.abs(now.down - was.down)).toBeLessThan(0.02);
});

const show = (page, name) => page.locator('.bar.doc').getByRole('button', { name: new RegExp(`^${name}s?$`) }).click();
// Every text in the window is in, and laid out at its own height.
const textShown = async (page) => {
  await expect(page.locator('.reader .words').first()).toBeAttached();
  await page.waitForFunction(() => [...document.querySelectorAll('.reader .leaf[aria-busy]')].every((el) => {
    const r = el.getBoundingClientRect();
    return r.bottom < 0 || r.top > innerHeight;
  }));
  await frames(page);
};

for (const [where, doc, of, n, scroll] of [
  ['most of the way down a tall receipt', 'receipt', 1, 1, 0.8],
  ['on the last page of a bill', 'bill', 3, 3, 0.4],
  ['at the very end of a long document', 'agreement', 48, 48, null],
]) {
  test(`to the text and back, twice, leaves a reader ${where} where they were`, async ({ page, samples }) => {
    await open(page, samples[doc], n);
    await expect(picture(page, n, of)).toBeVisible();
    await barRisen(page);
    const { line } = await between(page);
    // Not waited for by its event: a short last page may have no further to go.
    await page.evaluate((by) => window.scrollBy({ top: by, behavior: 'instant' }), scroll === null ? 1e7 : await leaf(page, n, of).evaluate((el, [y, part]) => el.getBoundingClientRect().top + el.offsetHeight * part - y, [line, scroll]));
    await frames(page);
    await barRisen(page);
    const at = () => page.evaluate(() => scrollY);
    const was = await at();
    for (let i = 0; i < 2; i += 1) {
      await show(page, 'Text');
      await textShown(page);
      await show(page, '(Page|Photo)');
      await expect(picture(page, n, of)).toBeVisible();
      await frames(page);
      expect(Math.abs(await at() - was)).toBeLessThanOrEqual(1);
    }
  });
}

test('a text that comes after the switch to it opens as far down as the page was read, though its place began too short', async ({ page, samples }) => {
  await open(page, samples.receipt);
  await expect(picture(page, 1, 1)).toBeVisible();
  await barRisen(page);
  const { line } = await between(page);
  const down = () => leaf(page, 1, 1).evaluate((el, y) => { const r = el.getBoundingClientRect(); return (y - r.top) / r.height; }, line);
  await scrollBy(page, await leaf(page, 1, 1).evaluate((el, y) => el.getBoundingClientRect().top + el.offsetHeight * 0.6 - y, line));
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.receipt}/text\\?page=`));
  await show(page, 'Text');
  await expect(leaf(page, 1, 1)).toHaveAttribute('aria-busy', 'true');
  release();
  await textShown(page);
  expect(Math.abs(await down() - 0.6)).toBeLessThan(0.02);
});

const onLabel = async (page) => (await onTheLine(page)).label;
for (const [how, move] of [
  ['scrolled', (page) => scrollBy(page, 900)],
  ['gone to another page', async (page) => {
    await page.keyboard.press('ArrowRight');
    // There, and not only on the way.
    await expect.poll(() => onLabel(page)).toBe('Page 18 of 48');
  }],
]) {
  test(`back from the text, a reader who has ${how} there is at the page they read in it`, async ({ page, samples }) => {
    await open(page, samples.agreement, 17);
    await expect(picture(page, 17)).toBeVisible();
    await show(page, 'Text');
    await textShown(page);
    const before = await onLabel(page);
    // No picture comes from here on, to put right afterwards what the switch got wrong.
    await holdBack(page, `**/api/documents/${samples.agreement}/pages/*`);
    await move(page);
    const read = await onLabel(page);
    expect(read).not.toBe(before);
    // Looked at in the same task as the press, before anything that arrives can put it right.
    const { line } = await between(page);
    expect(await page.evaluate((y) => {
      [...document.querySelectorAll('.bar.doc button')].find((b) => /^Pages?$/.test(b.textContent.trim())).click();
      return [...document.querySelectorAll('.reader .leaf')].find((el) => el.getBoundingClientRect().bottom > y).getAttribute('aria-label');
    }, line)).toBe(read);
  });
}

test('back from a text still partly to come, a reader who has not scrolled is where they were', async ({ page, samples }) => {
  await open(page, samples.agreement, 17);
  await expect(picture(page, 17)).toBeVisible();
  await barRisen(page);
  const { line } = await between(page);
  await scrollBy(page, await topOf(page, 17) + await heightOf(page, 17) * 0.6 - line);
  const spot = await onTheLine(page);
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=17(&|$)`));
  await show(page, 'Text');
  await expect(leaf(page, 18).locator('.words')).toBeAttached();
  // The page on the line comes after the one below it.
  release();
  await textShown(page);
  await show(page, '(Page|Photo)');
  await expect(picture(page, 17)).toBeVisible();
  await frames(page);
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
});

test('at the very top of the text the first page is the one named, though the next one fills more of the window', async ({ page, samples }) => {
  await open(page, samples.agreement);
  await expect(picture(page, 1)).toBeVisible();
  await show(page, 'Text');
  await textShown(page);
  expect(await page.evaluate(() => scrollY)).toBe(0);
  await expect(counter(page)).toHaveText('1 of 48');
});

test('where no text is in yet, the page the reader stopped at keeps its top as its text arrives', async ({ page, samples }) => {
  // Only the text of page 23 ever comes, far longer than its count of characters foretells.
  await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=(?!23(&|$))`));
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=23(&|$)`),
    (route) => route.fulfill({ json: { page: 23, total_pages: 48, text: 'word\n'.repeat(60), ranges: [] } }));
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await show(page, 'Text');
  await page.evaluate(async () => (await window.appModule('document/state.js')).st.scroll.pages.go(23, { jump: true }));
  await expect(leaf(page, 23)).toHaveAttribute('aria-busy', 'true');
  await barRisen(page);
  await scrollBy(page, 120);
  await expect(counter(page)).toHaveText('23 of 48');
  const [was, height] = [await topOf(page, 23), await heightOf(page, 23)];
  release();
  await expect.poll(() => heightOf(page, 23)).toBeGreaterThan(height * 2);
  await frames(page);
  expect(Math.abs(await topOf(page, 23) - was)).toBeLessThanOrEqual(1);
});

test.describe('turning a phone', () => {
  // As a phone's Chrome, which moves the scroll by a little of its own as it turns.
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('the line being read is kept, however often the phone is turned', async ({ page, samples, browserName }) => {
    test.skip(browserName !== 'chromium', 'only Chrome is emulated as a phone that turns');
    await open(page, samples.agreement, 20);
    await expect(picture(page, 20)).toBeVisible();
    await barRisen(page);
    const { line } = await between(page);
    await scrollBy(page, await leaf(page, 20).evaluate((el, y) => el.getBoundingClientRect().top + el.offsetHeight * 0.78 - y, line));
    await barRisen(page);
    const was = await onTheLine(page);
    const column = () => leaf(page, 20).evaluate((el) => el.offsetWidth);
    const upright = await column();
    for (let turn = 1; turn <= 3; turn += 1) {
      await page.setViewportSize({ width: 844, height: 390 });
      await expect.poll(column).toBeGreaterThan(upright);
      await frames(page);
      const sideways = await onTheLine(page);
      expect(sideways.label).toBe(was.label);
      expect(Math.abs(sideways.down - was.down)).toBeLessThan(0.02);
      await page.setViewportSize({ width: 390, height: 844 });
      await expect.poll(column).toBe(upright);
      await frames(page);
      const now = await onTheLine(page);
      expect(now.label).toBe(was.label);
      expect(Math.abs(now.down - was.down)).toBeLessThan(0.02);
    }
  });

  test('a text read near its end is back at the same line once the phone is turned back', async ({ page, samples, browserName }) => {
    test.skip(browserName !== 'chromium', 'only Chrome is emulated as a phone that turns');
    await open(page, samples.agreement, 17);
    await expect(picture(page, 17)).toBeVisible();
    await show(page, 'Text');
    await textShown(page);
    await barRisen(page);
    const { line } = await between(page);
    await scrollBy(page, await leaf(page, 17).evaluate((el, y) => el.getBoundingClientRect().top + el.offsetHeight * 0.97 - y, line));
    await textShown(page);
    await barRisen(page);
    const spot = await onTheLine(page);
    const column = () => leaf(page, 17).evaluate((el) => el.offsetWidth);
    const upright = await column();
    await page.setViewportSize({ width: 844, height: 390 });
    await expect.poll(column).toBeGreaterThan(upright);
    await textShown(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(column).toBe(upright);
    await textShown(page);
    expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
  });
});

test('a scroll made while pinch zoomed is not taken back, though the window then calls itself narrower', async ({ page, samples }) => {
  await open(page, samples.agreement, 30);
  await expect(picture(page, 30)).toBeVisible();
  const moved = await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    const wide = innerWidth;
    // As WebKit reports a pinch: the window's width shrinks with it.
    const pinch = (scale) => {
      Object.defineProperty(window, 'innerWidth', { configurable: true, get: () => Math.round(wide / scale) });
      Object.defineProperty(window.visualViewport, 'scale', { configurable: true, get: () => scale });
    };
    const read = () => {
      const from = scrollY;
      window.scrollBy({ top: 260, behavior: 'instant' });
      st.scroll.pages.hold();
      return scrollY - from;
    };
    pinch(1.5);
    const zoomed = read();
    // A resize that comes while zoomed, as when the bars fold away, and then the pinch is let go.
    window.dispatchEvent(new Event('resize'));
    pinch(1);
    const after = read();
    // Another width that no resize tells of is not waited on for good: the first scroll may be, a later one not.
    Object.defineProperty(window, 'innerWidth', { configurable: true, get: () => wide - 100 });
    read();
    await new Promise((done) => setTimeout(done, 1100));
    return [zoomed, after, read()];
  });
  expect(moved).toEqual([260, 260, 260]);
});

test('a text that comes above a drawn one under a resting finger does not move it as the finger lifts', async ({ page, samples }) => {
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=17(&|$)`));
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await show(page, 'Text');
  await expect(leaf(page, 18).locator('.words')).toBeVisible();
  await scrollAbove(page, 100);
  const words = leaf(page, 18).locator('.words');
  await touch(words, 'touchstart', 1);
  const [was, height] = [await topOf(page, 18), await heightOf(page, 17)];
  release();
  await expect(leaf(page, 17).locator('.words')).toHaveCount(1);
  await frames(page);
  await touch(words, 'touchend', 0);
  await expect.poll(() => heightOf(page, 17)).not.toBe(height);
  expect(Math.abs(await topOf(page, 18) - was)).toBeLessThan(1);
});

for (const how of ['late', 'by Retry']) {
  test(`a page readable above the one still to come stays put as that one arrives ${how}, though one shows below`, async ({ page, samples, expectError }) => {
    const path = `/api/documents/${samples.agreement}/text`;
    const url = new RegExp(`${path}\\?page=23(&|$)`);
    // Far longer than its count of characters foretells: one word to a line.
    const long = (route) => route.fulfill({ json: { page: 23, total_pages: 48, text: 'word\n'.repeat(60), ranges: [] } });
    const release = await holdBack(page, url, long);
    if (how === 'by Retry') {
      await page.route(url, (route) => route.fulfill({ status: 500 }), { times: 1 });
      expectError(500, path);
    }
    // Tall enough for the end of the page above and the start of the one below to show round it.
    await page.setViewportSize({ width: page.viewportSize().width, height: 1600 });
    await open(page, samples.agreement, 22);
    await expect(picture(page, 22)).toBeVisible();
    await show(page, 'Text');
    await expect(leaf(page, 24).locator('.words')).toBeAttached();
    await barRisen(page);
    const { line, bottom } = await between(page);
    await scrollBy(page, await topOf(page, 23) - line + 150);
    await barRisen(page);
    expect(await topOf(page, 24)).toBeLessThan(bottom);
    const [was, height] = [await topOf(page, 22), await heightOf(page, 23)];
    release();
    if (how === 'by Retry') await leaf(page, 23).getByRole('button', { name: 'Retry' }).click();
    await expect.poll(() => heightOf(page, 23)).toBeGreaterThan(height * 2);
    await frames(page);
    expect(Math.abs(await topOf(page, 22) - was)).toBeLessThan(1);
  });
}

test('a text that comes above a drawn one under a finger shows only once it has its own height', async ({ page, samples }) => {
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=17(&|$)`));
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await show(page, 'Text');
  await expect(leaf(page, 18).locator('.words')).toBeVisible();
  await scrollAbove(page, 100);
  const height = await heightOf(page, 17);
  await touch(leaf(page, 18), 'touchstart', 1);
  release();
  await expect(leaf(page, 17).locator('.words')).toBeAttached();
  await frames(page);
  expect(await heightOf(page, 17)).toBe(height);
  await expect(leaf(page, 17).locator('.words')).toBeHidden();
  await expect(leaf(page, 17).locator('.words-wait')).toBeVisible();
  await touch(leaf(page, 18), 'touchend', 0);
  await expect(leaf(page, 17).locator('.words')).toBeVisible();
  expect(await heightOf(page, 17)).not.toBe(height);
  await expect(leaf(page, 17).locator('.words-wait')).toHaveCount(0);
});

for (const [how, down] of [['at rest', false], ['under a finger', true]]) {
  test(`${how} at the very end, a last text shorter than its place moves nothing above it, and leaves no gap behind`, async ({ page, samples }) => {
    const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=48(&|$)`),
      (route) => route.fulfill({ json: { page: 48, total_pages: 48, text: 'Signed', ranges: [] } }));
    // Tall enough for the last page to begin below the reading line, where it need not wait for its height.
    await page.setViewportSize({ width: page.viewportSize().width, height: 1600 });
    await open(page, samples.agreement, 40);
    await expect(picture(page, 40)).toBeVisible();
    await show(page, 'Text');
    await barRisen(page);
    await scrollBy(page, 1e6);
    await expect(leaf(page, 47).locator('.words')).toBeVisible();
    await expect(leaf(page, 48)).toHaveAttribute('aria-busy', 'true');
    await frames(page);
    if (down) await touch(leaf(page, 47), 'touchstart', 1);
    const [was, height] = [await topOf(page, 47), await heightOf(page, 48)];
    release();
    await expect.poll(() => heightOf(page, 48)).toBeLessThan(height);
    await frames(page);
    expect(Math.abs(await topOf(page, 47) - was)).toBeLessThanOrEqual(1);
    if (down) await touch(leaf(page, 47), 'touchend', 0);
    await frames(page);
    // Once the reader has gone from there, the document ends where its last page does.
    const tall = () => page.evaluate(() => document.scrollingElement.scrollHeight);
    const before = await tall();
    await scrollBy(page, -900);
    await expect.poll(tall).toBeLessThan(before);
    await scrollBy(page, 1e6);
    await frames(page);
    expect(await page.evaluate(() => document.querySelector('.pages-column').getBoundingClientRect().bottom - [...document.querySelectorAll('.leaf')].at(-1).getBoundingClientRect().bottom)).toBeLessThanOrEqual(1);
  });
}

test('after a switch to the text, one drawn below the page still to come is not moved as that one arrives', async ({ page, samples }) => {
  const release = await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=17(&|$)`),
    (route) => route.fulfill({ json: { page: 17, total_pages: 48, text: 'word\n'.repeat(60), ranges: [] } }));
  await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/text\\?page=16(&|$)`));
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollAbove(page, 150);
  await show(page, 'Text');
  await expect(leaf(page, 18).locator('.words')).toBeVisible();
  await frames(page);
  expect((await onTheLine(page)).label).toBe('Page 17 of 48');
  const [was, height] = [await topOf(page, 18), await heightOf(page, 17)];
  release();
  await expect.poll(() => heightOf(page, 17)).toBeGreaterThan(height * 2);
  await frames(page);
  expect(Math.abs(await topOf(page, 18) - was)).toBeLessThanOrEqual(1);
});

test('the page a reader was sent to is still the one counted after a switch to the text and back', async ({ page, samples }) => {
  // So tall that the page after a landscape one fills more of the window.
  await page.setViewportSize({ width: page.viewportSize().width, height: 1400 });
  await open(page, samples.agreement, 16);
  await expect(picture(page, 16)).toBeVisible();
  // As to a match of a search, part of the way down its page.
  await page.evaluate(async () => {
    const { pages } = (await window.appModule('document/state.js')).st.scroll;
    await pages.go(17, { el: document.querySelectorAll('.leaf')[16].querySelector('.face'), fy: 0.7, y: 300, jump: true });
  });
  await expect(counter(page)).toHaveText('17 of 48');
  for (const mode of ['Text', 'Page']) {
    await show(page, mode);
    if (mode === 'Text') await textShown(page);
    else await expect(picture(page, 17)).toBeVisible();
    await frames(page);
    await expect(counter(page)).toHaveText('17 of 48');
  }
  await scrollBy(page, 900);
  await expect(counter(page)).not.toHaveText('17 of 48');
});

for (const [what, answer] of [['still to come', null], ['that failed', 422]]) {
  test(`low down a page ${what}, what it says is in the window`, async ({ page, samples, expectError }) => {
    const path = `/api/documents/${samples.receipt}/pages/1`;
    await holdBack(page, `**/api/documents/${samples.receipt}/pages/1?*`);
    if (answer) {
      await page.route(`**${path}?*`, (route) => route.fulfill({ status: answer }));
      expectError(answer, path);
    }
    await open(page, samples.receipt);
    const said = answer ? leaf(page, 1, 1).getByRole('button', { name: 'Try again' }) : leaf(page, 1, 1).getByText('Page 1', { exact: true });
    await expect(said).toBeAttached();
    await barRisen(page);
    await scrollBy(page, await leaf(page, 1, 1).evaluate((el) => el.offsetHeight * 0.6));
    const { top, bottom } = await between(page);
    const r = await said.evaluate((el) => el.getBoundingClientRect().toJSON());
    expect(r.top).toBeGreaterThanOrEqual(top);
    expect(r.bottom).toBeLessThanOrEqual(bottom);
  });
}

test('shapes that could not be read are asked for once more when a picture comes, and move nothing', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.agreement}/sizes`;
  let times = 0;
  const release = await holdBack(page, `**${path}`);
  await page.route(`**${path}`, (route) => {
    times += 1;
    return times === 1 ? route.fulfill({ status: 503 }) : route.fallback();
  });
  expectError(503, path);
  await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await open(page, samples.agreement, 18);
  await expect(picture(page, 18)).toBeVisible();
  await scrollBy(page, 150);
  expect(await shape(page, 17)).toBeGreaterThan(1);
  const spot = await onTheLine(page);
  release();
  await expect.poll(() => shape(page, 17)).toBeLessThan(1);
  expect(await movedBy(page, spot)).toBeLessThanOrEqual(1);
  expect(times).toBe(2);
});

test('a small picture that could not be had is asked for again on a later glance, and not over and over', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.book}/pages/200`;
  let refused = 0;
  await page.route(`**${path}?*`, (route) => { refused += 1; return route.fulfill({ status: 422 }); }, { times: 1 });
  expectError(422, path);
  await open(page, samples.book);
  await expect(picture(page, 1, 500)).toBeVisible();
  const glance = () => page.evaluate(async () => (await window.appModule('document/state.js')).st.pages.peek(200));
  await expect.poll(async () => { await glance(); return refused; }).toBe(1);
  const again = [];
  page.on('request', (r) => { if (r.url().includes(`${path}?`)) again.push(r.url()); });
  // Looked at all the while, as under a pointer that moves.
  for (let i = 0; i < 4; i += 1) {
    await glance();
    await page.waitForTimeout(120);
  }
  expect(again).toEqual([]);
  await page.evaluate(() => { const now = Date.now.bind(Date); Date.now = () => now() + 60_000; });
  await expect.poll(glance).toContain('/pages/200?');
});

test('a drag through the pages says only the page it ends on', async ({ page, samples }) => {
  await open(page, samples.agreement);
  await expect(picture(page, 1)).toBeVisible();
  await barRisen(page);
  await page.evaluate(() => {
    window.said = [];
    const status = document.querySelector('.bar.doc .at [role="status"]');
    new MutationObserver(() => window.said.push(status.textContent)).observe(status, { childList: true, characterData: true, subtree: true });
  });
  // The page line of a wide window, or the handle that comes with a scroll on a narrow one.
  const wide = page.viewportSize().width >= 1060;
  if (!wide) await scrollBy(page, 300);
  const held = wide ? page.getByRole('slider', { name: 'Page' }) : page.locator('.line-handle');
  await expect(held).toBeVisible();
  const r = await held.boundingBox();
  const [x, y] = [r.x + r.width - (wide ? 14 : 20), wide ? r.y + 5 : r.y + r.height / 2];
  await page.mouse.move(x, y);
  await page.mouse.down();
  for (let i = 1; i <= 6; i += 1) {
    await page.mouse.move(x, y + i * 50);
    await frames(page);
  }
  expect(await page.evaluate(() => window.said)).toEqual([]);
  await page.mouse.up();
  const n = parseInt(await counter(page).textContent(), 10);
  expect(n).toBeGreaterThan(5);
  await expect.poll(() => page.evaluate(() => window.said)).toEqual([`Page ${n} of 48`]);
});

for (const mode of ['pages', 'text']) {
  test(`trying a page of the ${mode} again from the keyboard shows that the focus is on the page`, async ({ page, samples, expectError }) => {
    const path = `/api/documents/${samples.bill}/${mode === 'pages' ? 'pages/1' : 'text'}`;
    await page.route(mode === 'pages' ? `**${path}?*` : `**${path}?page=1`, (route) => route.fulfill({ status: 422 }), { times: 1 });
    expectError(422, path);
    await open(page, samples.bill);
    await expect(picture(page, mode === 'pages' ? 2 : 1, 3)).toBeAttached();
    if (mode === 'text') await show(page, 'Text');
    await leaf(page, 1, 3).getByRole('button', { name: /^(Try again|Retry)$/ }).press('Enter');
    await expect(leaf(page, 1, 3)).toBeFocused();
    expect(await leaf(page, 1, 3).evaluate((el) => getComputedStyle(el).outlineStyle)).not.toBe('none');
  });
}

test('without the shapes of the pages, a picture being read under a finger stays as its page takes its height', async ({ page, samples, expectError }) => {
  await noShapes(page, samples.agreement, expectError);
  await holdBack(page, new RegExp(`/api/documents/${samples.agreement}/pages/(?!17\\?)`));
  const release = await holdBack(page, `**/api/documents/${samples.agreement}/pages/17?*`);
  await page.setViewportSize({ width: page.viewportSize().width, height: 1400 });
  await open(page, samples.agreement, 17);
  await expect(leaf(page, 17)).toHaveAttribute('aria-busy', 'true');
  await barRisen(page);
  const { line } = await between(page);
  // Low enough for the page after it to fill more of the window.
  await scrollBy(page, await topOf(page, 17) + await heightOf(page, 17) * 0.88 - line);
  await touch(leaf(page, 17), 'touchstart', 1);
  release();
  await expect(leaf(page, 17)).toHaveAttribute('data-state', 'ok');
  await scrollBy(page, -10);
  await expect(counter(page)).toHaveText('18 of 48');
  // The foot of the picture, shown whole in the middle of the room there was.
  const foot = () => picture(page, 17).evaluate((el) => {
    const r = el.getBoundingClientRect();
    return (r.top + r.bottom + Math.min(r.height, r.width * el.naturalHeight / el.naturalWidth)) / 2;
  });
  const was = await foot();
  await touch(leaf(page, 17), 'touchend', 0);
  await expect.poll(() => shape(page, 17)).toBeLessThan(1);
  expect(Math.abs(await foot() - was)).toBeLessThanOrEqual(1);
});
