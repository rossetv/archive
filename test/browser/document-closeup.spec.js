// The paper close up: the same scroll of all the pages over the whole window, only larger.
const { test, expect } = require('./support/fixtures');
const { tabKey } = require('./support/helpers');

test.use({ standinFlags: ['-pages'] });
test.describe.configure({ mode: 'parallel' });
test.beforeEach(({ page }) => page.emulateMedia({ reducedMotion: 'reduce' }));

const view = (page) => page.getByRole('dialog', { name: 'Close up' });
const button = (page, name) => view(page).getByRole('button', { name, exact: true });
const percent = (page) => view(page).getByRole('status');
const scroller = (page) => view(page).locator('.closeup-scroll');
const leaf = (page, n, of) => page.locator('.reader').getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const near = (page, n, of) => view(page).getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const picture = (page, n, of) => page.locator('.reader').getByRole('img', { name: `Page ${n} of ${of}`, exact: true });
const bill = async (page, samples, n = 2) => {
  await page.goto(`/#/doc/${samples.bill}?page=${n}`);
  await expect(picture(page, n, 3)).toBeVisible();
};

// Where a place on a page is in the window, and the other way round.
const at = (locator, fx, fy) => locator.evaluate((el, [fx, fy]) => {
  const r = el.getBoundingClientRect();
  return { x: r.left + fx * r.width, y: r.top + fy * r.height };
}, [fx, fy]);
const spot = (locator, x, y) => locator.evaluate((el, [x, y]) => {
  const r = el.getBoundingClientRect();
  return [(x - r.left) / r.width, (y - r.top) / r.height];
}, [x, y]);
const centre = (page) => [page.viewportSize().width / 2, page.viewportSize().height / 2];

async function press(page, locator, fx = 0.3, fy = 0.3) {
  const p = await at(locator, fx, fy);
  await page.mouse.click(p.x, p.y);
  return p;
}
const size = async (page) => parseInt(await percent(page).textContent(), 10);
const scrollTop = (page) => scroller(page).evaluate((el) => el.scrollTop);

// Events as a browser would send them, which no test driver can make in every engine.
const send = (locator, type, init) => locator.evaluate((el, [type, init]) => {
  const e = new (type === 'wheel' ? WheelEvent : Event)(type, { bubbles: true, cancelable: true, ...init });
  if (type !== 'wheel') {
    const own = (list) => ({ value: (list ?? []).map(([clientX, clientY]) => ({ clientX, clientY })) });
    Object.defineProperties(e, { touches: own(init.fingers), scale: { value: init.scale }, clientX: { value: init.x }, clientY: { value: init.y } });
  }
  el.dispatchEvent(e);
  return e.defaultPrevented;
}, [type, init]);
const pinchWheel = (locator, { x, y }, deltaY) => send(locator, 'wheel', { ctrlKey: true, deltaY, clientX: x, clientY: y });

test('a press on the paper enlarges the spot pressed, where it was', async ({ page, samples }) => {
  await bill(page, samples);
  const p = await at(leaf(page, 2, 3), 0.4, 0.3);
  const [fx, fy] = await spot(leaf(page, 2, 3), p.x, p.y);
  await page.mouse.click(p.x, p.y);
  await expect(view(page)).toBeVisible();
  expect(await size(page)).toBeGreaterThanOrEqual(200);
  const now = await at(near(page, 2, 3), fx, fy);
  expect(Math.abs(now.y - p.y)).toBeLessThanOrEqual(3);
  // Narrower than the window, it stands in the middle.
  if (await near(page, 2, 3).evaluate((el) => el.offsetWidth > innerWidth)) expect(Math.abs(now.x - p.x)).toBeLessThanOrEqual(3);
});

test('read on to the next page and closed, the normal page is there at the same spot', async ({ page, samples }) => {
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  await expect(view(page)).toBeVisible();
  const [x, y] = centre(page);
  await near(page, 3, 3).evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await expect(view(page).locator('.count')).toHaveText('3 of 3');
  const [, fy] = await spot(near(page, 3, 3), x, y);
  await page.keyboard.press('Escape');
  await expect(view(page)).toHaveCount(0);
  await expect(page).toHaveURL(/page=3$/);
  expect(Math.abs((await at(leaf(page, 3, 3), 0, fy)).y - y)).toBeLessThanOrEqual(3);
});

test('closed without moving, the page under it has not moved', async ({ page, samples }) => {
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  await expect(view(page)).toBeVisible();
  const before = await page.evaluate(() => scrollY);
  await button(page, 'Close').click();
  await expect(view(page)).toHaveCount(0);
  expect(await page.evaluate(() => scrollY)).toBe(before);
});

for (const [name, of, n] of [['bill', 3, 2], ['agreement', 48, 17], ['receipt', 1, 1], ['photo', 1, 1]]) {
  test(`the ${name} goes to 400% and can be seen whole`, async ({ page, samples }) => {
    let id = samples[name];
    if (name === 'photo') id = (await (await page.request.get('/api/documents')).json()).documents.find((d) => d.photo).id;
    await page.goto(`/#/doc/${id}?page=${n}`);
    await expect(picture(page, n, of)).toBeVisible();
    await press(page, leaf(page, n, of), 0.5, 0.1);
    while (await button(page, 'Larger').isEnabled()) await button(page, 'Larger').click();
    await expect(percent(page)).toHaveText('400%');
    await button(page, 'Whole page').click();
    await expect.poll(() => near(page, n, of).evaluate((el) => {
      const r = el.getBoundingClientRect();
      const bar = document.querySelector('.closeup .bar').getBoundingClientRect();
      return r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= bar.top;
    })).toBe(true);
  });
}

test('a sharper picture is asked for only once the page is enlarged', async ({ page, samples }) => {
  const asked = [];
  page.on('request', (r) => { const w = /\/pages\/\d+\?w=(\d+)/.exec(r.url()); if (w) asked.push(Number(w[1])); });
  await bill(page, samples);
  const widest = Math.max(...asked);
  await press(page, leaf(page, 2, 3));
  for (let i = 0; i < 3; i += 1) await page.keyboard.press('+');
  await expect.poll(() => Math.max(...asked)).toBeGreaterThan(widest);
});

test('Ctrl with the wheel keeps the point under the pointer, and counts a pinch once', async ({ page, samples }) => {
  await bill(page, samples);
  await press(page, leaf(page, 2, 3), 0.5, 0.4);
  while (await size(page) < 300) await page.keyboard.press('+');
  const [x, y] = centre(page);
  const [fx, fy] = await spot(near(page, 2, 3), x, y);
  const was = await size(page);
  expect(await pinchWheel(scroller(page), { x, y }, -20)).toBe(true);
  await expect.poll(() => size(page)).toBeCloseTo(was * Math.exp(0.2), -1);
  await expect.poll(() => near(page, 2, 3).evaluate((el) => el.closest('.pages-column').style.transform)).toBe('');
  const now = await at(near(page, 2, 3), fx, fy);
  expect(Math.hypot(now.x - x, now.y - y)).toBeLessThanOrEqual(4);

  // Safari on a Mac tells of one pinch both ways.
  await page.keyboard.press('-');
  const from = await size(page);
  await send(scroller(page), 'gesturestart', { x, y, scale: 1 });
  await send(scroller(page), 'gesturechange', { x, y, scale: 1.2 });
  await pinchWheel(scroller(page), { x, y }, -30);
  await send(scroller(page), 'gestureend', { x, y, scale: 1.2 });
  expect(Math.abs(await size(page) - from * 1.2)).toBeLessThanOrEqual(1);
});

test('Ctrl with the wheel over the paper goes straight into the close up', async ({ page, samples }) => {
  await bill(page, samples);
  const p = await at(leaf(page, 2, 3), 0.5, 0.4);
  expect(await pinchWheel(leaf(page, 2, 3), p, -20)).toBe(true);
  await expect(view(page)).toBeVisible();
  await expect.poll(() => size(page)).toBeGreaterThan(110);
  expect(await size(page)).toBeLessThan(140);
});

for (const [way, paused] of [['one pinch', false], ['a pinch with a pause in it', true]]) {
  test(`${way} from the normal page enlarges the spot under the pointer`, async ({ page, samples }) => {
    await bill(page, samples);
    const p = await at(leaf(page, 2, 3), 0.7, 0.4);
    const [fx, fy] = await spot(leaf(page, 2, 3), p.x, p.y);
    // All at once, so that no gap between them can end the gesture.
    const pinch = (locator, times) => locator.evaluate((el, [x, y, times]) => {
      for (let i = 0; i < times; i += 1) el.dispatchEvent(new WheelEvent('wheel', { bubbles: true, cancelable: true, ctrlKey: true, deltaY: -30, clientX: x, clientY: y }));
    }, [p.x, p.y, times]);
    const laidOut = () => expect.poll(() => near(page, 2, 3).evaluate((el) => el.closest('.pages-column').style.transform)).toBe('');
    await pinch(leaf(page, 2, 3), paused ? 1 : 5);
    if (paused) {
      await laidOut();
      await pinch(scroller(page), 4);
    }
    await laidOut();
    expect(await size(page)).toBe(400);
    const now = await at(near(page, 2, 3), fx, fy);
    expect(Math.abs(now.x - p.x)).toBeLessThanOrEqual(4);
    expect(Math.abs(now.y - p.y)).toBeLessThanOrEqual(4);
  });
}

test('scrolling within one page close up writes nothing to its bar', async ({ page, samples }) => {
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  await expect(view(page)).toBeVisible();
  const written = await view(page).locator('.bar').evaluate(async (bar) => {
    const scroller = bar.parentElement.querySelector('.closeup-scroll');
    const frame = () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
    let count = 0;
    const seen = new MutationObserver((list) => { count += list.length; });
    await frame();
    seen.observe(bar, { subtree: true, childList: true, characterData: true, attributes: true });
    for (let i = 0; i < 3; i += 1) {
      scroller.scrollBy({ top: 12, behavior: 'instant' });
      await frame();
    }
    return count;
  });
  expect(written).toBe(0);
});

test('two fingers change the size close up, and on the normal page are left to the browser', async ({ page, samples }) => {
  await bill(page, samples);
  const fingers = (gap) => [[150 - gap, 300], [150 + gap, 300]];
  await send(leaf(page, 2, 3), 'touchstart', { fingers: fingers(20) });
  expect(await send(leaf(page, 2, 3), 'touchmove', { fingers: fingers(100) })).toBe(false);
  await send(leaf(page, 2, 3), 'touchend', {});
  await expect(view(page)).toHaveCount(0);

  await press(page, leaf(page, 2, 3));
  const was = await size(page);
  await send(scroller(page), 'touchstart', { fingers: fingers(80) });
  expect(await send(scroller(page), 'touchmove', { fingers: fingers(40) })).toBe(true);
  await send(scroller(page), 'touchend', {});
  await expect.poll(() => size(page)).toBeCloseTo(was / 2, -1);
});

test('a mouse drags the enlarged page, and a drag is no press', async ({ page, samples, hasTouch }) => {
  test.skip(hasTouch, 'a finger scrolls by itself');
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  const [x, y] = centre(page);
  const was = await scrollTop(page);
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x, y - 80, { steps: 4 });
  await page.mouse.up();
  expect(await scrollTop(page) - was).toBeCloseTo(80, -1);
  // Back where it began before letting go, which is still no press.
  await page.mouse.down();
  await page.mouse.move(x, y - 140, { steps: 4 });
  await page.mouse.move(x, y - 80, { steps: 4 });
  await page.mouse.up();
  await expect(view(page)).toBeVisible();
});

test('a double click neither opens and closes it, nor closes and opens it', async ({ page, samples }) => {
  await bill(page, samples);
  const p = await at(leaf(page, 2, 3), 0.5, 0.3);
  await page.mouse.dblclick(p.x, p.y);
  await expect(view(page)).toBeVisible();
  await page.mouse.dblclick(p.x, p.y);
  await expect(view(page)).toHaveCount(0);
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  await expect(view(page)).toHaveCount(0);
});

for (const [way, shut] of [
  ['the close button', (page) => button(page, 'Close').click()],
  ['a press on the paper', (page) => page.mouse.click(...centre(page))],
  ['Esc', (page) => page.keyboard.press('Escape')],
  ['0', (page) => page.keyboard.press('0')],
]) {
  test(`${way} closes it, and the focus goes back`, async ({ page, samples }) => {
    await bill(page, samples);
    await page.locator('#page').focus();
    await press(page, leaf(page, 2, 3));
    await expect(scroller(page)).toBeFocused();
    await shut(page);
    await expect(view(page)).toHaveCount(0);
    await expect(page.locator('#page')).toBeFocused();
  });
}

test('a press on the paper closes it, though a sharper picture comes before it is let go', async ({ page, samples }) => {
  await bill(page, samples);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${samples.bill}/pages/2?*`, async (route) => { await gate; await route.continue(); });
  await press(page, leaf(page, 2, 3));
  await expect(scroller(page)).toBeFocused();
  const src = () => near(page, 2, 3).getByRole('img').getAttribute('src');
  const was = await src();
  await page.mouse.move(...centre(page));
  await page.mouse.down();
  release();
  await expect.poll(src).not.toBe(was);
  await page.mouse.up();
  await expect(view(page)).toHaveCount(0);
});

test('the focus stays inside it', async ({ page, samples, hasTouch }) => {
  test.skip(hasTouch, 'no Tab key');
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  for (let i = 0; i < 8; i += 1) {
    await page.keyboard.press(tabKey(page));
    expect(await page.evaluate(() => Boolean(document.activeElement.closest('[aria-label="Close up"]')))).toBe(true);
  }
});

test('on a phone Back closes it, and no empty step is left; a wide window takes no step', async ({ page, samples, hasTouch }) => {
  await page.goto('/#/library?sort=newest');
  await expect(page.locator('.l-card img').first()).toBeVisible();
  await bill(page, samples);
  const url = page.url();
  const steps = await page.evaluate(() => history.length);
  const extra = () => page.evaluate(() => Boolean(history.state?.overlay));
  await press(page, leaf(page, 2, 3));
  await expect(view(page)).toBeVisible();
  if (!hasTouch) {
    expect(await page.evaluate(() => history.length)).toBe(steps);
    return;
  }
  expect(await extra()).toBe(true);
  await page.goBack();
  await expect(view(page)).toHaveCount(0);
  expect(page.url()).toBe(url);

  await press(page, leaf(page, 2, 3));
  await button(page, 'Close').click();
  await expect.poll(extra).toBe(false);
  await page.goForward();
  await expect.poll(extra).toBe(false);
  await expect(view(page)).toHaveCount(0);
  await page.goBack();
  await expect(page).toHaveURL(/#\/library/);
});

test('the keys change the size, and move about a page wider or narrower than the window', async ({ page, samples }) => {
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  const count = view(page).locator('.count');
  const left = () => scroller(page).evaluate((el) => el.scrollLeft);
  await button(page, 'Whole page').click();
  const whole = await size(page);
  await page.keyboard.press('+');
  expect(await size(page)).toBeGreaterThan(whole);
  await page.keyboard.press('-');
  expect(await size(page)).toBe(whole);
  await page.keyboard.press('ArrowRight');
  await expect(count).toHaveText('3 of 3');
  await page.keyboard.press('ArrowLeft');
  await expect(count).toHaveText('2 of 3');
  await page.keyboard.press('Home');
  await expect(count).toHaveText('1 of 3');
  await page.keyboard.press('End');
  await expect(count).toHaveText('3 of 3');

  while (await button(page, 'Larger').isEnabled()) await page.keyboard.press('+');
  const was = [await left(), await count.textContent()];
  await page.keyboard.press('ArrowRight');
  await expect.poll(left).toBeGreaterThan(was[0]);
  await expect(count).toHaveText(was[1]);
  // The page's own keys rest.
  await page.keyboard.press('t');
  await expect(view(page).getByRole('img').first()).toBeVisible();
});

test('messages cover none of its controls', async ({ page, samples }) => {
  await bill(page, samples);
  await press(page, leaf(page, 2, 3));
  await expect(button(page, 'Close')).toBeVisible();
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    toast('Restored', { undo: () => {} });
    toast('Filed');
  });
  for (const [width, height] of [[320, 640], [390, 844], [844, 390], [820, 1180]]) {
    await page.setViewportSize({ width, height });
    await expect.poll(() => page.evaluate(() => {
      // One without an end, such as a spinner's, cannot be finished.
      for (const a of document.getAnimations()) if (a.effect.getComputedTiming().endTime < Infinity) a.finish();
      return [...document.querySelectorAll('.closeup button:not(:disabled)')].filter((b) => {
        const { x, y, width: w, height: h } = b.getBoundingClientRect();
        return x < 0 || x + w > innerWidth || !b.contains(document.elementFromPoint(x + w / 2, y + h / 2));
      }).map((b) => b.getAttribute('aria-label') || b.textContent);
    }), { message: `${width}x${height}` }).toEqual([]);
  }
});

test('pages built anew while it is open leave the reader at the page looked at', async ({ page, samples }) => {
  await page.goto(`/#/doc/${samples.agreement}?page=30`);
  await expect(picture(page, 30, 48)).toBeVisible();
  await press(page, leaf(page, 30, 48));
  await near(page, 31, 48).evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await expect(view(page).locator('.count')).toHaveText('31 of 48');
  await page.evaluate(async () => {
    const { st } = await window.appModule('document/state.js');
    st.doc = { ...st.doc, pages: 40 };
    (await window.appModule('document.js')).draw();
  });
  await expect(view(page)).toHaveCount(0);
  await expect(page.locator('.bar.doc .at .count')).toHaveText('31 of 40');
  const under = () => page.evaluate(() => parseFloat(getComputedStyle(document.querySelector('.reader')).scrollMarginTop));
  await expect.poll(async () => Math.abs((await at(leaf(page, 31, 40), 0, 0)).y - await under())).toBeLessThanOrEqual(1);
});

test('the Text view does not open it', async ({ page, samples }) => {
  await bill(page, samples);
  await page.evaluate(async () => {
    (await window.appModule('document/reader.js')).setMode('text');
    (await window.appModule('document/closeup.js')).openCloseup();
  });
  await expect(view(page)).toHaveCount(0);
});

test('the answers to open questions are framed close up, and a press on one goes to it', async ({ page, samples }) => {
  await page.goto(`/#/doc/${samples.certificate}`);
  const box = view(page).locator('.asked-box').first();
  await expect(picture(page, 1, 2)).toBeVisible();
  // The questions push the page down as they arrive, and a press aimed before that misses it. A phone's arrive as a
  // line on its tabs.
  await expect(page.locator(page.viewportSize().width < 700 ? '.nav button.ask-line' : '.callout .answers').first()).toBeVisible();
  await press(page, leaf(page, 1, 2), 0.5, 0.1);
  await expect(box).toBeAttached();
  const at = await box.getAttribute('data-at');
  await box.scrollIntoViewIfNeeded();
  await box.click();
  await expect(view(page)).toHaveCount(0);
  await expect(page.locator(`.callout [data-answer="${at}"] > button:focus`)).toHaveCount(1);
});

test('closed after the reader has gone on from what opened it, a narrow window stays where it was', async ({ page, samples }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/#/doc/${samples.certificate}`);
  // A phone has the answers in the sheet its line opens.
  await page.locator('.nav button.ask-line').click();
  const see = page.locator('.callout').getByRole('button', { name: 'Show it on page 2' }).first();
  // Past the moment in which a press on a question just shown is ignored.
  await expect(see).toBeVisible();
  await page.waitForTimeout(400);
  await see.press('Enter');
  const leafTwo = leaf(page, 2, 2);
  await expect.poll(async () => (await leafTwo.boundingBox()).y).toBeLessThan(400);
  await page.waitForTimeout(400);
  const before = await page.evaluate(() => scrollY);
  await page.keyboard.press('+');
  await expect(view(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(view(page)).toHaveCount(0);
  await page.waitForTimeout(300);
  expect(Math.abs(await page.evaluate(() => scrollY) - before)).toBeLessThanOrEqual(3);
});

test('J and K go to the next and previous page of the enlarged view', async ({ page, samples }) => {
  await bill(page, samples, 1);
  await page.keyboard.press('+');
  await expect(view(page)).toBeVisible();
  const count = view(page).locator('.bar .count');
  await page.keyboard.press('Home');
  await expect(count).toHaveText('1 of 3');
  await page.keyboard.press('j');
  await expect(count).toHaveText('2 of 3');
  await page.keyboard.press('k');
  await expect(count).toHaveText('1 of 3');
});

test('the keyboard on the enlarged pages is shown by a ring', async ({ page, samples }) => {
  const ring = () => view(page).locator('.closeup').evaluate((el) => getComputedStyle(el, '::after').outlineStyle);
  await bill(page, samples, 1);
  await press(page, leaf(page, 1, 3));
  await expect(scroller(page)).toBeFocused();
  expect(await ring(), 'no ring for a mouse').toBe('none');
  // Away and back, as Tab goes.
  await page.keyboard.press('Tab');
  await page.keyboard.press('Shift+Tab');
  await expect(scroller(page)).toBeFocused();
  expect(await ring()).toBe('solid');
});

test('a screen reader is told the page the enlarged view comes to rest on', async ({ page, samples }) => {
  await bill(page, samples, 1);
  await page.keyboard.press('+');
  await expect(view(page)).toBeVisible();
  const said = view(page).locator('[aria-live]');
  await page.keyboard.press('Home');
  await expect(said).toHaveText('Page 1 of 3');
  await page.keyboard.press('j');
  await expect(said).toHaveText('Page 2 of 3');
  await page.keyboard.press('End');
  await expect(said).toHaveText('Page 3 of 3');
});
