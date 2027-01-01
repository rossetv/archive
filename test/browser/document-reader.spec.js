const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { filed } = require('./support/documents');
const { openDetails, closeDetails } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

// The seeded document with twelve pages.
async function longDocument(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  return documents.find((d) => d.pages === 12 && !d.photo);
}

const pageImage = (page, n) => page.getByRole('img', { name: `Page ${n} of 12` });
const bar = (page) => page.getByRole('toolbar', { name: 'Document' });
const count = (page) => bar(page).locator('.at .count');
const along = (page) => page.locator('.along');

test('a page that cannot be loaded says so and can be tried again', async ({ page, expectError }) => {
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/pages/1`;
  await page.route(`**${path}?*`, (route) => route.fulfill({ status: 500 }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('alert')).toContainText('couldn’t be shown');
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(pageImage(page, 1)).toBeVisible();
});

test('keys go from page to page, though not while typing, and a reload comes back to the page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('j');
  await page.keyboard.press('k');
  await expect(count(page)).toHaveText('2 of 12');
  // The box in the bar is at hand however far down the pages are read.
  await count(page).click();
  const box = bar(page).getByRole('textbox', { name: 'Page number' });
  await box.press('j');
  await box.press('ArrowRight');
  await expect(count(page)).toHaveText('2 of 12');
  await box.press('Escape');
  await expect(page).toHaveURL(/page=2$/);
  await page.reload();
  await expect(count(page)).toHaveText('2 of 12');
  await expect(pageImage(page, 2)).toBeInViewport();
});

test('the bar stays in place as the page read changes, with every control named and on screen', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await expect(page.locator('.along').getByRole('link', { name: 'Library' })).toBeVisible();
  await bar(page).evaluate((el) => { el.dataset.first = 'yes'; });
  const enlarge = bar(page).getByRole('button', { name: 'Enlarge' });
  await enlarge.focus();
  await page.keyboard.press('ArrowRight');
  await expect(count(page)).toHaveText('2 of 12');
  await expect(bar(page)).toHaveAttribute('data-first', 'yes');
  await expect(enlarge).toBeFocused();
  const { width } = page.viewportSize();
  // "Go" waits, out of sight, for a page number to be typed.
  for (const control of await bar(page).locator('a, button').filter({ visible: true }).all()) {
    await expect(control).toHaveAccessibleName(/./);
    const box = await control.boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(width);
  }
});

// What the server says of one that lies in the Trash.
const moved = () => ({ moved_by: 'Alex', moved_by_id: 1, by_claude: false, moved_at: new Date().toISOString(), goes_at: new Date(Date.now() + 30 * 86_400_000).toISOString() });

test('a document trashed while still being read shows its pages', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'processing', in_trash: true, trash: moved() } });
  });
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  await expect(bar(page).getByRole('status')).toHaveText('Page 1 of 12');
});

test('previous and next follow the list the document was opened from', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  const row = page.locator('.l-card[data-id]').nth(1);
  await expect(row).toBeVisible();
  const id = Number(await row.getAttribute('data-id'));
  const ids = await page.evaluate(async () => (await window.appModule('library/context.js')).getList().ids);
  const at = ids.indexOf(id);
  await page.goto(`/#/doc/${id}`);
  await expect(along(page)).toContainText(`${at + 1} of `);
  await along(page).getByRole('button', { name: 'Next document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${ids[at + 1]}$`));
  await along(page).getByRole('button', { name: 'Previous document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('next fetches more of the list at its end, and there are no arrows without a list', async ({ page }) => {
  const api = async (query) => (await page.request.get(`/api/documents?${query}`)).json();
  const first = await api('limit=2');
  const then = await api(`limit=2&cursor=${encodeURIComponent(first.next_cursor)}`);
  await page.goto(`/#/doc/${first.documents[1].id}`);
  await expect(bar(page)).toBeVisible();
  await expect(along(page).getByRole('button', { name: 'Next document' })).toHaveCount(0);
  await page.evaluate(async (list) => (await window.appModule('library/context.js')).setList(list),
    { ids: first.documents.map((d) => d.id), query: 'limit=2', cursor: first.next_cursor, total: first.total });
  await page.reload();
  await along(page).getByRole('button', { name: 'Next document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${then.documents[0].id}$`));
});

const view = (page) => page.getByRole('dialog', { name: 'Close up' });

test('a press on a page opens it close up, pages are gone through there, and closing returns to that page', async ({ page }) => {
  const { id } = await longDocument(page);
  await page.goto(`/#/doc/${id}`);
  await pageImage(page, 1).click();
  await view(page).getByRole('button', { name: 'Whole page' }).click();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('ArrowRight');
  // The last page on its way has arrived.
  await expect.poll(() => view(page).getByRole('group', { name: 'Page 3 of 12' }).evaluate((el) => el.getBoundingClientRect().top)).toBeLessThan(50);
  await page.keyboard.press('Escape');
  await expect(view(page)).toHaveCount(0);
  await expect(page.locator('.reader').getByRole('img', { name: 'Page 3 of 12' })).toBeVisible();
  await expect(page).toHaveURL(/page=3$/);
});

test('a refused Back after going to another page asks only once', async ({ page, expectError }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const doc = documents.find((d) => d.pages > 1 && d.status === 'ready');
  await page.route(`**/api/documents/${doc.id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  expectError(500, `/api/documents/${doc.id}`);
  await page.goto('/#/library');
  await expect(page.locator('.l-card').first()).toBeVisible();
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, doc.id);
  const panel = await openDetails(page);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('Keep me');
  await note.blur();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  await closeDetails(page);
  await page.keyboard.press('Home');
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

// The widths of the page pictures asked for, by page, for the pages in own. The pages near them are fetched too.
function widthsAsked(page, own) {
  const asked = [];
  page.on('request', (r) => {
    const at = r.url().match(/\/pages\/(\d+)\?w=(\d+)$/);
    if (at && own.includes(at[1])) asked.push(`${at[1]}:${at[2]}`);
  });
  return asked;
}

// The page column is 358 px wide on the phone and 880 on the laptop.
for (const [name, viewport, deviceScaleFactor, width] of [
  ['a phone at density 3', { width: 390, height: 844 }, 3, 1200],
  ['a laptop at density 1', { width: 1440, height: 900 }, 1, 1200],
  ['a laptop at density 2', { width: 1440, height: 900 }, 2, 2400],
]) {
  test.describe(name, () => {
    test.use({ viewport, deviceScaleFactor });

    test('asks for one picture of a page, at the width it is shown, close up at the normal size too', async ({ page }) => {
      const { id } = await longDocument(page);
      const asked = widthsAsked(page, ['1', '2']);
      // A slow machine’s WebKit can take over 5 s to show a page 1600 px wide.
      const painted = { timeout: 15_000 };
      await page.goto(`/#/doc/${id}`);
      await expect(pageImage(page, 1)).toBeVisible(painted);
      expect(asked.filter((one) => one.startsWith('1:'))).toEqual([`1:${width}`]);
      // A trackpad's pinch that has not moved yet opens it at the normal size.
      await pageImage(page, 1).dispatchEvent('wheel', { ctrlKey: true, deltaY: 0 });
      await expect(view(page).getByRole('img', { name: 'Page 1 of 12' })).toBeVisible(painted);
      await page.keyboard.press('ArrowRight');
      await expect(view(page).locator('.count')).toHaveText('2 of 12');
      await expect(view(page).getByRole('img', { name: 'Page 2 of 12' })).toBeVisible(painted);
      await page.keyboard.press('Escape');
      await expect(view(page)).toHaveCount(0);
      await expect(page.locator('.reader').getByRole('img', { name: 'Page 2 of 12' })).toBeVisible(painted);
      // Asked again, if at all, at the same address.
      expect([...new Set(asked)]).toEqual([`1:${width}`, `2:${width}`]);
    });
  });
}

test('a window made larger gets a sharper picture of the page shown, and a smaller one nothing', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { id } = await longDocument(page);
  const asked = widthsAsked(page, ['1']);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  const own = () => pageImage(page, 1).evaluate((img) => img.naturalWidth);
  expect(await own()).toBe(480);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect.poll(own).toBe(1200);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect([...new Set(asked)]).toEqual(['1:480', '1:1200']);
});

test('a sharper picture that did not arrive is asked for again when the window next grows', async ({ page, expectError }) => {
  const phone = { width: 390, height: 844 };
  const laptop = { width: 1440, height: 900 };
  await page.setViewportSize(phone);
  const { id } = await longDocument(page);
  const path = `/api/documents/${id}/pages/1`;
  await page.route(`**${path}?w=1200`, (route) => route.fulfill({ status: 500 }), { times: 1 });
  expectError(500, path);
  await page.goto(`/#/doc/${id}`);
  await expect(pageImage(page, 1)).toBeVisible();
  const failed = page.waitForResponse((r) => r.status() === 500);
  await page.setViewportSize(laptop);
  await failed;
  await page.setViewportSize(phone);
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  await page.setViewportSize(laptop);
  await expect.poll(() => pageImage(page, 1).evaluate((img) => img.naturalWidth)).toBe(1200);
});

test.describe('a phone on its side', () => {
  test.use({ viewport: { width: 844, height: 390 }, hasTouch: true });

  test('the page close up keeps the place when the screen turns', async ({ page }) => {
    const { id } = await longDocument(page);
    await page.goto(`/#/doc/${id}`);
    await pageImage(page, 1).click();
    const scroller = view(page).locator('.closeup-scroll');
    const shown = view(page).getByRole('img', { name: 'Page 1 of 12' });
    await expect(shown).toBeVisible();
    // Found and measured in one go: a sharper picture takes the first one's place, which then has no width.
    const width = () => scroller.evaluate((el) => el.querySelector('img').offsetWidth);
    await expect.poll(width).toBeGreaterThan(0);
    const wide = await width();
    // How far down the page the top of the screen is.
    const place = () => scroller.evaluate((el) => el.scrollTop / el.querySelector('img').offsetHeight);
    // The reader hears of a scroll at the next frame, which a turn made in the same one would beat.
    await scroller.evaluate((el) => new Promise((done) => { el.addEventListener('scroll', done, { once: true }); el.scrollTop += 100; }));
    const was = await place();
    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(width).toBeLessThan(wide);
    await page.setViewportSize({ width: 844, height: 390 });
    await expect.poll(place).toBeCloseTo(was, 1);
  });

  test('a screen turned while the page close up still opens, and turned back, shows the same place, though a picture came in between', async ({ page }) => {
    const { id } = await longDocument(page);
    await page.goto(`/#/doc/${id}`);
    await expect(pageImage(page, 1)).toBeVisible();
    let letCome;
    const upright = new Promise((resolve) => { letCome = resolve; });
    await page.route(`**/api/documents/${id}/pages/*`, async (route) => {
      await upright;
      await route.continue();
    });
    await pageImage(page, 1).click();
    const scroller = view(page).locator('.closeup-scroll');
    await expect(scroller).toBeVisible();
    // Held where it starts to open, as it still is for whoever turns the screen at once.
    await view(page).evaluate((el) => {
      window.opening = el.parentElement.getAnimations({ subtree: true });
      window.opening.forEach((a) => { a.pause(); a.currentTime = 0; });
    });
    const width = () => scroller.locator('.leaf').first().evaluate((el) => el.offsetWidth);
    const place = () => scroller.evaluate((el) => el.scrollTop / el.querySelector('.leaf').offsetHeight);
    const wide = await width();
    const was = await place();
    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(width).toBeLessThan(wide);
    await page.evaluate(() => window.opening.forEach((a) => a.finish()));
    letCome();
    await expect.poll(() => scroller.evaluate((el) => el.querySelector('img').naturalWidth)).toBeGreaterThan(1200);
    await page.setViewportSize({ width: 844, height: 390 });
    await expect.poll(width).toBe(wide);
    await expect.poll(place).toBeCloseTo(was, 2);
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
    await expect.poll(own).toBe(1200);
    await denser(page);
    // Asked at 2400, an A4 page comes 2378 wide: the server draws no more than 8 megapixels.
    await expect.poll(own).toBe(2378);
  });
});

test.describe('on a dense laptop', () => {
  // A page column of 748 px, which leaves full screen a sharper picture to ask for.
  test.use({ viewport: { width: 1280, height: 900 }, deviceScaleFactor: 2 });

  test('close up shows each page at its own shape, and sharp', async ({ page }) => {
    const { id } = await longDocument(page);
    // The second page lies on its side.
    await page.route(`**/api/documents/${id}/pages/*`, (route) => {
      const { pathname, searchParams } = new URL(route.request().url());
      const w = Number(searchParams.get('w'));
      const h = Math.round(pathname.endsWith('/2') ? w / 1.414 : w * 1.414);
      return route.fulfill({ contentType: 'image/svg+xml', body: `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}"/>` });
    });
    await page.goto(`/#/doc/${id}`);
    await pageImage(page, 1).click();
    const shown = (n) => view(page).getByRole('img', { name: `Page ${n} of 12` });
    const near = (n) => view(page).getByRole('group', { name: `Page ${n} of 12`, exact: true });
    await near(2).evaluate((el) => el.scrollIntoView());
    const shape = (n) => near(n).evaluate((el) => el.offsetHeight / el.offsetWidth);
    await expect.poll(() => shape(2)).toBeCloseTo(1 / 1.414, 2);
    expect(await shape(1)).toBeCloseTo(1.414, 2);
    await expect.poll(() => shown(2).evaluate((img) => img.naturalWidth)).toBe(2400);
  });
});

test.describe('a low window with a mouse', () => {
  test.use({ viewport: { width: 1280, height: 460 }, hasTouch: false, isMobile: false });

  const open = async (page) => {
    const { id } = await longDocument(page);
    await page.goto(`/#/doc/${id}`);
    await pageImage(page, 1).click();
    const scroller = view(page).locator('.closeup-scroll');
    await expect(view(page).getByRole('img', { name: 'Page 1 of 12' })).toBeVisible();
    return {
      button: (name) => view(page).getByRole('button', { name, exact: true }),
      down: () => scroller.evaluate((el) => el.scrollTop),
      whole: () => scroller.evaluate((el) => el.querySelector('.leaf').offsetHeight <= el.clientHeight),
    };
  };

  test('the whole page can be seen, and stays so when the screen turns', async ({ page }) => {
    const { button, whole } = await open(page);
    expect(await whole()).toBe(false);
    // The bar and the panel held where they start to slide into place, as they still are for whoever presses at once.
    const rising = (how) => button('Smaller').evaluate((el, to) => {
      const layer = el.closest('.sheet-layer');
      if (to === 'hold') layer.animate({ paddingTop: ['24px', '24px'] }, 60_000);
      for (const a of [el.closest('.bar'), layer].flatMap((n) => n.getAnimations())) {
        if (to === 'finish') a.finish();
        else { a.pause(); a.currentTime = 0; }
      }
    }, how);
    await rising('hold');
    await button('Smaller').focus();
    while (await button('Smaller').isEnabled()) await page.keyboard.press('Enter');
    await rising('finish');
    expect(await whole()).toBe(true);
    const bar = await button('Smaller').evaluate((el) => el.closest('.bar').getBoundingClientRect().top);
    // The page glides to where it stays.
    await expect.poll(() => view(page).locator('.leaf').first().evaluate((el) => el.getBoundingClientRect().bottom)).toBeLessThanOrEqual(bar);
    // Nor smaller than it need be: at rest the size is the same.
    const size = () => view(page).getByRole('status').textContent();
    const early = await size();
    await button('Whole page').click();
    expect(await size()).toBe(early);
    await page.setViewportSize({ width: 460, height: 1280 });
    // The page under it is drawn anew for a phone, which is not to take the keys.
    await page.evaluate(() => new Promise((done) => { requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done))); }));
    await page.setViewportSize({ width: 1280, height: 460 });
    await expect.poll(whole).toBe(true);
    // The button that had the focus is off now, and the keys still reach the view.
    await page.keyboard.press('+');
    await page.keyboard.press('+');
    await expect.poll(whole).toBe(false);
  });

  test('the keys that move the page work from the button just pressed', async ({ page }) => {
    const { button, down } = await open(page);
    await button('Larger').focus();
    const start = await down();
    await page.keyboard.press('ArrowDown');
    await expect.poll(down).toBeGreaterThan(start);
    const after = await down();
    await page.keyboard.press('PageDown');
    await expect.poll(down).toBeGreaterThan(after);
    await page.keyboard.press('Home');
    await expect.poll(down).toBe(0);
    const size = () => view(page).getByRole('status').textContent();
    const was = await size();
    await page.keyboard.press(' ');
    await expect.poll(size).not.toBe(was);
  });
});

test.describe('a file with no pages', () => {
  // It adds a document, which other tests must not see.
  test.use({ ownStandin: true });

  test('says so, with nothing to retry or enlarge, and no count', async ({ page, standin }) => {
    const buffer = fs.readFileSync(path.join(standin.info.samples, 'password-protected.pdf'));
    const added = await page.request.post('/api/documents', {
      headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: { name: 'locked.pdf', mimeType: 'application/pdf', buffer } },
    });
    const [{ document_id: id }] = (await added.json()).results;
    expect((await filed(page, id)).pages).toBe(0);
    await page.goto(`/#/doc/${id}`);
    const sheet = page.locator('.reader');
    await expect(sheet).toContainText('This file is locked with a password');
    await expect(sheet.getByRole('button')).toHaveText(['Unlock it']);
    await page.evaluate(async () => (await window.appModule('document/closeup.js')).openCloseup());
    await expect(view(page)).toHaveCount(0);
    // No password opens from here, and there is nothing to switch between.
    await expect(page.getByRole('button', { name: 'Retry now' })).toHaveCount(0);
    await expect(bar(page).getByRole('group', { name: 'Show' })).toHaveCount(0);
    // Once on screen: in the bar where it has the room, else under the words.
    await expect(page.getByRole('link', { name: 'Download' })).toHaveCount(1);
    await openDetails(page);
    await expect(page.locator(':is(.doc-side, .doc-sheet) .file small')).not.toContainText('page');

    await expect(page.getByRole('button', { name: 'Move to Trash' })).toBeVisible();
    // With nothing to read again there is no menu at all.
    await expect(page.getByRole('button', { name: 'More actions' })).toHaveCount(0);

    // Saying it looks right does not take the lock off.
    expect((await page.request.post(`/api/documents/${id}/confirm`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    await page.reload();
    await expect(sheet).toContainText('This file is locked with a password');
    await expect(sheet.getByRole('button')).toHaveCount(0);
    await openDetails(page);
    await expect(page.getByRole('button', { name: 'Move to Trash' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'More actions' })).toHaveCount(0);

    // While it is being read the count is not known, which is not the same as none.
    await page.route(`**/api/documents/${id}`, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), status: 'processing' } });
    });
    await page.reload();
    await expect(sheet.locator('.spinner')).toBeVisible();
    await expect(sheet).not.toContainText('no pages');
    // Nor is it known that there is nothing to read again.
    await openDetails(page);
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
