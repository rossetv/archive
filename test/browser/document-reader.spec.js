const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { filed } = require('./support/documents');

// The seeded document with twelve pages.
async function longDocument(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  return documents.find((d) => d.pages === 12 && !d.photo);
}

const pageImage = (page, n) => page.getByRole('img', { name: `Page ${n} of 12` });
const bar = (page) => page.getByRole('toolbar', { name: 'Document' });

test('a search match deep in a long document is scrolled to, clear of the bars', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}?q=the&page=9`);
  const match = page.locator('.text-page').nth(8).locator('mark').first();
  await expect.poll(() => match.evaluate((el) => {
    const r = el.getBoundingClientRect();
    return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === el;
  }), { message: 'the match is on screen and uncovered' }).toBe(true);
});

test('a page that cannot be loaded says so and can be tried again', async ({ page, expectError }) => {
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/pages/1`;
  await page.route(`**${path}?*`, (route) => route.fulfill({ status: 500 }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('alert')).toContainText('couldn’t be shown');
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(pageImage(page, 1)).toBeVisible();
});

test('the next page replaces the one shown only once it has arrived, and starts at its top', async ({ page }) => {
  const { id } = await longDocument(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}/pages/2?*`, async (route) => { await held; await route.continue(); });
  // Not `load`, which a held picture can keep from coming.
  await page.goto(`/#/doc/${id}`, { waitUntil: 'commit' });
  await expect(pageImage(page, 1)).toBeVisible();
  await page.mouse.wheel(0, 600).catch(() => page.evaluate(() => scrollTo(0, 600)));
  await page.getByRole('group', { name: 'Pages' }).getByRole('button', { name: 'Page 2' }).click();
  await expect(page.getByRole('article', { name: 'Page 2 of 12' })).toHaveAttribute('aria-busy', 'true');
  await expect(pageImage(page, 1)).toBeVisible();
  release();
  await expect(pageImage(page, 2)).toBeVisible();
  await expect.poll(() => page.locator('.reader').evaluate((el) => el.getBoundingClientRect().top)).toBeGreaterThanOrEqual(0);
});

test('keys turn the pages and the address keeps the page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('j');
  await page.keyboard.press('k');
  await expect(pageImage(page, 2)).toBeVisible();
  await page.reload();
  await expect(pageImage(page, 2)).toBeVisible();
});

test('a swipe turns the page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await pageImage(page, 1).evaluate((el) => {
    const send = (type, x, down) => {
      const at = { clientX: x, clientY: 200 };
      const e = new Event(type, { bubbles: true });
      Object.defineProperties(e, { touches: { value: down ? [at] : [] }, changedTouches: { value: [at] } });
      el.dispatchEvent(e);
    };
    send('touchstart', 300, true);
    send('touchend', 100, false);
  });
  await expect(pageImage(page, 2)).toBeVisible();
});

test('the bar stays in place as pages turn, with every control named and on screen', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s bar holds neither page arrows nor Download');
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(bar(page).getByRole('link', { name: 'Library' })).toBeVisible();
  await expect(bar(page).getByRole('link', { name: 'Download' })).toBeVisible();
  await bar(page).evaluate((el) => { el.dataset.first = 'yes'; });
  const next = bar(page).getByRole('button', { name: 'Next page' });
  await next.focus();
  await next.press('Enter');
  await expect(bar(page)).toContainText('2 of 12');
  await expect(bar(page)).toHaveAttribute('data-first', 'yes');
  await expect(next).toBeFocused();
  const { width } = page.viewportSize();
  for (const control of await bar(page).locator('a, button').all()) {
    const box = await control.boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(width);
  }
});

test('a document trashed while still being read shows its pages', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'processing', in_trash: true } });
  });
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await expect(bar(page).getByRole('status')).toHaveText('p. 1 of 12');
});

test('previous and next follow the list the document was opened from', async ({ page }) => {
  await page.goto('/#/library');
  const row = page.locator('.entry[data-id]').nth(1);
  await expect(row).toBeVisible();
  const id = Number(await row.getAttribute('data-id'));
  const ids = await page.evaluate(async () => (await window.appModule('library/context.js')).getList().ids);
  const at = ids.indexOf(id);
  await page.goto(`/#/doc/${id}`);
  await expect(bar(page)).toContainText(`${at + 1} of `);
  await bar(page).getByRole('button', { name: 'Next document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${ids[at + 1]}$`));
  await bar(page).getByRole('button', { name: 'Previous document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('next fetches more of the list at its end, and there are no arrows without a list', async ({ page }) => {
  const api = async (query) => (await page.request.get(`/api/documents?${query}`)).json();
  const first = await api('limit=2');
  const then = await api(`limit=2&cursor=${encodeURIComponent(first.next_cursor)}`);
  await page.goto(`/#/doc/${first.documents[1].id}`);
  await expect(bar(page)).toBeVisible();
  await expect(bar(page).getByRole('button', { name: 'Next document' })).toHaveCount(0);
  await page.evaluate(async (list) => (await window.appModule('library/context.js')).setList(list),
    { ids: first.documents.map((d) => d.id), query: 'limit=2', cursor: first.next_cursor, total: first.total });
  await page.reload();
  await bar(page).getByRole('button', { name: 'Next document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${then.documents[0].id}$`));
});

const viewer = (page) => page.getByRole('dialog', { name: 'Full screen' });

// Touch events as a browser would send them, which no test driver can make in every engine.
function touch(locator, type, down, lifted = []) {
  return locator.evaluate((el, [type, down, lifted]) => {
    const at = (list) => ({ value: list.map(([clientX, clientY]) => ({ clientX, clientY })) });
    const e = new Event(type, { bubbles: true, cancelable: true });
    Object.defineProperties(e, { touches: at(down), changedTouches: at(lifted.length ? lifted : down) });
    el.dispatchEvent(e);
  }, [type, down, lifted]);
}

test('a page opens full screen, pages there by button and swipe, and closing returns to that page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await pageImage(page, 1).click();
  await viewer(page).getByRole('button', { name: 'Next page' }).click();
  const shown = viewer(page).getByRole('img');
  await expect(shown).toHaveAccessibleName('Page 2 of 12');
  await touch(shown, 'touchstart', [[300, 300]]);
  await touch(shown, 'touchend', [], [[100, 300]]);
  await expect(shown).toHaveAccessibleName('Page 3 of 12');
  await page.keyboard.press('Escape');
  await expect(viewer(page)).toHaveCount(0);
  await expect(page.locator('.reader').getByRole('img', { name: 'Page 3 of 12' })).toBeVisible();
  await expect(page).toHaveURL(/page=3$/);
});

test('messages cover none of the full screen controls', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'Full screen' }).click();
  await expect(viewer(page).getByRole('img')).toBeVisible();
  await page.evaluate(async () => {
    const { toast } = await window.appModule('toast.js');
    toast('Restored', { undo: () => {} });
    toast('A newer version is ready', { action: { label: 'Reload', fn: () => {} } });
    toast('Filed');
  });
  for (const [width, height] of [[320, 640], [390, 844], [844, 390], [820, 1180]]) {
    await page.setViewportSize({ width, height });
    await expect.poll(() => page.evaluate(() => {
      for (const a of document.getAnimations()) a.finish();
      return [...document.querySelectorAll('.viewer button:not(:disabled)')].filter((b) => {
        const { x, y, width: w, height: h } = b.getBoundingClientRect();
        return !b.contains(document.elementFromPoint(x + w / 2, y + h / 2));
      }).map((b) => b.getAttribute('aria-label') || b.textContent);
    }), { message: `${width}x${height}` }).toEqual([]);
  }
});

test('zooming in by key or pinch asks for the sharper picture, and only then', async ({ page }) => {
  const { id } = await longDocument(page);
  const asked = [];
  page.on('request', (r) => { if (r.url().includes('w=2400')) asked.push(r.url()); });
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'Full screen' }).click();
  const shown = viewer(page).getByRole('img');
  await expect(shown).toBeVisible();
  const width = () => shown.evaluate((img) => img.offsetWidth);
  const fitted = await width();
  expect(asked).toEqual([]);
  await touch(shown, 'touchstart', [[150, 300], [200, 300]]);
  await touch(shown, 'touchmove', [[50, 300], [300, 300]]);
  await expect.poll(width).toBeGreaterThan(fitted * 2);
  for (let i = 0; i < 4; i += 1) await page.keyboard.press('+');
  await expect.poll(() => asked.length).toBe(1);
  await page.keyboard.press('0');
  await expect.poll(width).toBeCloseTo(fitted, 0);
});

test('a mouse drags a zoomed page, and only a zoomed one', async ({ page, hasTouch }) => {
  test.skip(hasTouch, 'a finger pans by itself');
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'Full screen' }).click();
  const shown = viewer(page).getByRole('img');
  await expect(shown).toBeVisible();
  const stage = page.locator('.viewer-stage');
  const at = () => stage.evaluate((el) => [el.scrollLeft, el.scrollTop]);
  const width = () => shown.evaluate((img) => img.offsetWidth);
  const drag = async () => {
    const { x, y, width: w, height: h } = await stage.boundingBox();
    await page.mouse.move(x + w / 2, y + h / 2);
    await page.mouse.down();
    await page.mouse.move(x + w / 2 - 100, y + h / 2 - 80, { steps: 4 });
  };
  const fitted = await width();
  await expect(stage).not.toHaveCSS('cursor', 'grab');
  for (let i = 0; i < 3; i += 1) await page.keyboard.press('+');
  await expect.poll(width).toBeGreaterThan(fitted * 3);
  await expect(stage).toHaveCSS('cursor', 'grab');
  const [left, top] = await at();
  await drag();
  await expect(stage).toHaveCSS('cursor', 'grabbing');
  await page.mouse.up();
  await expect(stage).toHaveCSS('cursor', 'grab');
  expect(await at()).toEqual([left + 100, top + 80]);

  // A double click that did not move still zooms back out.
  await stage.dblclick();
  await expect.poll(width).toBeCloseTo(fitted, 0);
});

test('a refused Back after turning pages asks only once', async ({ page, expectError }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const doc = documents.find((d) => d.pages > 1 && d.status === 'ready');
  await page.route(`**/api/documents/${doc.id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  expectError(500, `/api/documents/${doc.id}`);
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, doc.id);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('Keep me');
  await note.blur();
  await expect(page.getByText('Not saved', { exact: true })).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await expect(page).toHaveURL(/\?page=2$/);
  await page.goBack();
  const question = page.getByRole('dialog', { name: 'Leave without saving?' });
  await question.getByRole('button', { name: 'Keep editing' }).click();
  await expect(page).toHaveURL(/\?page=2$/);
  // A second question would follow the way back at once.
  await page.waitForTimeout(500);
  await expect(question).toHaveCount(0);
});

// The widths of the page pictures asked for, by page. 480 wide is what the strip asks for too, so it is
// counted only where the page itself wants it, and then only for the first page.
function widthsAsked(page, own = (n, w) => w !== '480') {
  const asked = [];
  page.on('request', (r) => {
    const at = r.url().match(/\/pages\/(\d+)\?w=(\d+)$/);
    if (at && own(at[1], at[2])) asked.push(`${at[1]}:${at[2]}`);
  });
  return asked;
}

// The page column is 358 px wide on the phone and 700 on the laptop.
for (const [name, viewport, deviceScaleFactor, width] of [
  ['a phone at density 3', { width: 390, height: 844 }, 3, 1200],
  ['a laptop at density 1', { width: 1440, height: 900 }, 1, 800],
  ['a laptop at density 2', { width: 1440, height: 900 }, 2, 1600],
]) {
  test.describe(name, () => {
    test.use({ viewport, deviceScaleFactor });

    test('asks for one picture of a page, at the width it is shown, full screen too', async ({ page }) => {
      const { id } = await longDocument(page);
      const asked = widthsAsked(page);
      // A slow machine’s WebKit can take over 5 s to show a page 1600 px wide.
      const painted = { timeout: 15_000 };
      await page.goto(`/#/doc/${id}`);
      await expect(pageImage(page, 1)).toBeVisible(painted);
      expect(asked).toEqual([`1:${width}`]);
      await page.getByRole('button', { name: 'Full screen' }).click();
      await expect(viewer(page).getByRole('img', { name: 'Page 1 of 12' })).toBeVisible(painted);
      await viewer(page).getByRole('button', { name: 'Next page' }).click();
      await expect(viewer(page).getByRole('img', { name: 'Page 2 of 12' })).toBeVisible(painted);
      await page.keyboard.press('Escape');
      await expect(page.locator('.reader').getByRole('img', { name: 'Page 2 of 12' })).toBeVisible(painted);
      // Asked again, if at all, at the same address.
      expect([...new Set(asked)]).toEqual([`1:${width}`, `2:${width}`]);
    });
  });
}

test('a window made larger gets a sharper picture of the page shown, and a smaller one nothing', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { id } = await longDocument(page);
  const asked = widthsAsked(page, (n) => n === '1');
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  const own = () => pageImage(page, 1).evaluate((img) => img.naturalWidth);
  expect(await own()).toBe(480);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect.poll(own).toBe(800);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect([...new Set(asked)]).toEqual(['1:480', '1:800']);
});

test('a sharper picture that did not arrive is asked for again when the window next grows', async ({ page, expectError }) => {
  const phone = { width: 390, height: 844 };
  const laptop = { width: 1440, height: 900 };
  await page.setViewportSize(phone);
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/pages/1`;
  await page.route(`**${path}?w=800`, (route) => route.fulfill({ status: 500 }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  const failed = page.waitForResponse((r) => r.status() === 500);
  await page.setViewportSize(laptop);
  await failed;
  await page.setViewportSize(phone);
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  await page.setViewportSize(laptop);
  await expect.poll(() => pageImage(page, 1).evaluate((img) => img.naturalWidth)).toBe(800);
});

test.describe('a phone on its side', () => {
  test.use({ viewport: { width: 844, height: 390 }, hasTouch: true });

  test('the full screen page is shown by its width, and each new one from its top', async ({ page }) => {
    const { id } = await longDocument(page);
    await page.goto(`/#/doc/${id}`);
    await page.getByRole('button', { name: 'Full screen' }).click();
    const shown = viewer(page).getByRole('img');
    const stage = page.locator('.viewer-stage');
    const width = () => shown.evaluate((img) => img.offsetWidth);
    const down = () => stage.evaluate((el) => el.scrollTop);
    await expect.poll(width).toBeGreaterThan(600);
    expect(await down()).toBe(0);
    // How far down the page the top of the screen is.
    const place = () => stage.evaluate((el) => el.scrollTop / el.querySelector('img').offsetHeight);
    // The reader hears of a scroll at the next frame, which a turn made in the same one would beat.
    await stage.evaluate((el) => new Promise((done) => { el.addEventListener('scroll', done, { once: true }); el.scrollTop = 200; }));
    const was = await place();
    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(width).toBeLessThanOrEqual(390);
    await page.setViewportSize({ width: 844, height: 390 });
    await expect.poll(place).toBeCloseTo(was, 1);
    await viewer(page).getByRole('button', { name: 'Next page' }).click();
    await expect(shown).toHaveAccessibleName('Page 2 of 12');
    await expect.poll(down).toBe(0);
  });
});

// As when the window is dragged to a screen of another density, which only a resize tells of.
const denser = (page) => page.evaluate(() => {
  Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 2 });
  window.dispatchEvent(new Event('resize'));
});

test.describe('on a laptop', () => {
  test.use({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 });

  test('a denser screen gets a sharper picture of the page shown', async ({ page }) => {
    const { id } = await longDocument(page);
    await page.goto(`/#/doc/${id}`);
    const own = () => pageImage(page, 1).evaluate((img) => img.naturalWidth);
    await expect.poll(own).toBe(800);
    await denser(page);
    await expect.poll(own).toBe(1600);
  });
});

test.describe('on a dense laptop', () => {
  test.use({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });

  test('full screen asks for a page it has had at that page’s own shape, not the one before', async ({ page }) => {
    const { id } = await longDocument(page);
    // The second page lies on its side.
    await page.route(`**/api/documents/${id}/pages/*`, (route) => {
      const { pathname, searchParams } = new URL(route.request().url());
      const w = Number(searchParams.get('w'));
      const h = Math.round(pathname.endsWith('/2') ? w / 1.414 : w * 1.414);
      return route.fulfill({ contentType: 'image/svg+xml', body: `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}"/>` });
    });
    const asked = widthsAsked(page);
    await page.goto(`/#/doc/${id}`);
    await expect(pageImage(page, 1)).toBeVisible();
    await page.keyboard.press('ArrowRight');
    await expect(pageImage(page, 2)).toBeVisible();
    await page.getByRole('button', { name: 'Full screen' }).click();
    const shown = viewer(page).getByRole('img');
    await expect.poll(() => shown.evaluate((img) => img.naturalWidth)).toBe(2400);
    await viewer(page).getByRole('button', { name: 'Previous page' }).click();
    await expect(shown).toHaveAccessibleName('Page 1 of 12');
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    expect([...new Set(asked)]).toEqual(['1:1600', '2:1600', '2:2400']);
  });
});

test.describe('a low window with a mouse', () => {
  test.use({ viewport: { width: 1280, height: 460 }, hasTouch: false, isMobile: false });

  const open = async (page) => {
    const { id } = await longDocument(page);
    await page.goto(`/#/doc/${id}`);
    await page.getByRole('button', { name: 'Full screen' }).click();
    const stage = page.locator('.viewer-stage');
    const shown = viewer(page).getByRole('img');
    await expect.poll(() => shown.evaluate((img) => img.offsetWidth)).toBe(700);
    return {
      stage,
      shown,
      button: (name) => viewer(page).getByRole('button', { name }),
      down: () => stage.evaluate((el) => el.scrollTop),
      whole: () => stage.evaluate((el) => el.querySelector('img').offsetHeight <= el.clientHeight),
    };
  };

  test('the page zooms out until all of it is seen, and stays so when the screen turns', async ({ page }) => {
    const { stage, shown, button, whole } = await open(page);
    const width = () => shown.evaluate((img) => img.offsetWidth);
    const place = () => stage.evaluate((el) => el.scrollTop / el.querySelector('img').offsetHeight);
    const turned = async () => {
      await page.setViewportSize({ width: 460, height: 1280 });
      await expect.poll(width).toBeLessThanOrEqual(460);
      await page.setViewportSize({ width: 1280, height: 460 });
    };
    await button('Zoom out').click();
    await expect.poll(width).toBeLessThan(700);
    await stage.evaluate((el) => new Promise((done) => { el.addEventListener('scroll', done, { once: true }); el.scrollTop = 100; }));
    const was = await place();
    await turned();
    await expect.poll(place).toBeCloseTo(was, 1);
    await button('Zoom out').focus();
    while (await button('Zoom out').isEnabled()) await page.keyboard.press('Enter');
    expect(await whole()).toBe(true);
    await turned();
    await expect.poll(whole).toBe(true);
    await expect(button('Zoom out')).toBeDisabled();
    // The button that had the focus is off now, and the keys still reach the viewer.
    await page.keyboard.press('+');
    await expect.poll(whole).toBe(false);
    // The width the page opens at is a stop on the way in.
    await page.keyboard.press('+');
    await page.keyboard.press('+');
    await expect.poll(width).toBe(700);
  });

  test('a mouse drags the page at the width it opens at', async ({ page }) => {
    const { stage, down } = await open(page);
    const { x, y, width, height } = await stage.boundingBox();
    await page.mouse.move(x + width / 2, y + height / 2);
    await page.mouse.down();
    await page.mouse.move(x + width / 2, y + height / 2 - 80, { steps: 4 });
    await page.mouse.up();
    expect(await down()).toBe(80);
  });

  test('the keys that move the page work from the button just pressed', async ({ page }) => {
    const { button, shown, down } = await open(page);
    await button('Next page').focus();
    await page.keyboard.press('Enter');
    await expect(shown).toHaveAccessibleName('Page 2 of 12');
    await expect.poll(() => shown.evaluate((img) => img.offsetWidth)).toBe(700);
    await page.keyboard.press('ArrowDown');
    await expect.poll(down).toBeGreaterThan(0);
    const after = await down();
    await page.keyboard.press('PageDown');
    await expect.poll(down).toBeGreaterThan(after);
    await page.keyboard.press('Home');
    await expect.poll(down).toBe(0);
    await page.keyboard.press(' ');
    await expect(shown).toHaveAccessibleName('Page 3 of 12');
  });
});

// A phone closes a menu by a step back in history, which a reload begun meanwhile can collide with.
async function escapeMenu(page) {
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menu')).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);
}

test.describe('a file with no pages', () => {
  // It adds a document, which other tests must not see.
  test.use({ ownStandin: true });

  test('says so, with nothing to retry or open full screen, and no count', async ({ page, standin }) => {
    const buffer = fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf'));
    const added = await page.request.post('/api/documents', {
      headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: { name: 'locked.pdf', mimeType: 'application/pdf', buffer } },
    });
    const [{ document_id: id }] = (await added.json()).results;
    expect((await filed(page, id)).pages).toBe(0);
    await page.goto(`/#/doc/${id}`);
    const sheet = page.locator('.reader');
    await expect(sheet).toContainText('This file has no pages to show');
    await expect(sheet.getByRole('button')).toHaveCount(0);
    // No password opens from here, and there is nothing to switch between.
    await expect(page.getByRole('button', { name: 'Retry now' })).toHaveCount(0);
    await expect(bar(page).getByRole('group', { name: 'Show' })).toHaveCount(0);
    // Once on screen: in the bar where it has the room, else under the words.
    await expect(page.getByRole('link', { name: 'Download' })).toHaveCount(1);
    await expect(page.locator('.doc-side .file small')).not.toContainText('page');

    await page.getByRole('button', { name: 'More actions' }).click();
    await expect(page.getByRole('menuitem', { name: 'Move to Trash' })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: /File again|Read the text/ })).toHaveCount(0);
    // Nothing to divide from leaves no dividing line.
    await expect(page.getByRole('menu').locator('.m-sep:first-child, .m-sep + .m-sep')).toHaveCount(0);
    await escapeMenu(page);

    // Saying it looks right takes its cause away, not the lock.
    expect((await page.request.post(`/api/documents/${id}/confirm`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    await page.reload();
    await expect(sheet).toContainText('This file has no pages to show');
    await page.getByRole('button', { name: 'More actions' }).click();
    await expect(page.getByRole('menuitem', { name: 'Move to Trash' })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: /File again|Read the text/ })).toHaveCount(0);
    await escapeMenu(page);

    // While it is being read the count is not known, which is not the same as none.
    await page.route(`**/api/documents/${id}`, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), status: 'processing' } });
    });
    await page.reload();
    await expect(sheet.locator('.spinner')).toBeVisible();
    await expect(sheet).not.toContainText('no pages');
    // Nor is it known that there is nothing to read again.
    await page.getByRole('button', { name: 'More actions' }).click();
    await expect(page.getByRole('menuitem', { name: 'Read the text again' })).toBeVisible();
  });

  test('shows the text where it has some, though it has no page', async ({ page }) => {
    const { id } = await longDocument(page);
    await page.route(`**/api/documents/${id}`, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), pages: 0 } });
    });
    await page.route(`**/api/documents/${id}/text*`, (route) => route.fulfill({ json: { page: 1, total_pages: 0, text: 'Words kept from it', ranges: [] } }));
    await page.goto(`/#/doc/${id}`);
    await expect(page.locator('.reader')).toContainText('Words kept from it');
    await expect(bar(page).getByRole('group', { name: 'Show' })).toHaveCount(0);
  });
});
