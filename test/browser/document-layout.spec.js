// The document page's layout: the paper with the details beside it, and nothing on it moving the reader.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });
test.describe.configure({ mode: 'parallel' });

const leaf = (page, n, of = 48) => page.getByRole('group', { name: `Page ${n} of ${of}`, exact: true });
const counter = (page) => page.locator('.bar.doc .at .count');
const open = (page, id, n) => page.goto(`/#/doc/${id}${n ? `?page=${n}` : ''}`, { waitUntil: 'commit' });
const topOf = (page, n, of) => leaf(page, n, of).evaluate((el) => el.getBoundingClientRect().top);
const wide = (page) => page.viewportSize().width >= 1060 && page.viewportSize().height >= 500;
// The window's scroll bar, or the room kept for one, takes width from the page on Linux and Windows, not on a Mac.
// Read from the body: clientWidth does not count room kept for a bar that is hidden.
const scrollBar = (page) => page.evaluate(() => innerWidth - document.body.getBoundingClientRect().width);

// Page 17 with its picture, a little way down it, as someone reading it would stand.
async function readingPage17(page, id) {
  await open(page, id, 17);
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  await page.evaluate(() => new Promise((done) => {
    addEventListener('scroll', () => requestAnimationFrame(() => requestAnimationFrame(done)), { once: true });
    window.scrollBy({ top: 120, behavior: 'instant' });
  }));
  return topOf(page, 17);
}

async function unmoved(page, was) {
  // The title is given its height, and the panel its place, a moment after the redraw.
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect(Math.abs(await topOf(page, 17) - was)).toBeLessThanOrEqual(1);
}

const patch = (page, title) => page.evaluate(async (t) => (await window.appModule('document/state.js')).patch({ title: t }, 'title', t), title);
// What says a question waits, or that the document is in the Trash: a phone has it on its tabs.
const question = (page) => page.locator(page.viewportSize().width < 700 ? '.nav button.ask-line' : '.callout');
const inTrash = (page) => page.locator(page.viewportSize().width < 700 ? '.nav .in-trash' : '.bar.doc .in-trash');
const changedElsewhere = (page) => page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));

// The server's answer with a change of status, as an answered question or another person's doing would bring.
const asNeedingALook = (page, id, method) => page.route(`**/api/documents/${id}`, async (route) => {
  if (route.request().method() !== method) return route.fallback();
  const response = await route.fetch();
  await route.fulfill({ response, json: { ...await response.json(), status: 'needs' } });
});

test.describe('while page 17 is being read', () => {
  test.use({ ownStandin: true });

  test('a save moves nothing', async ({ page, samples }) => {
    await asNeedingALook(page, samples.agreement, 'PATCH');
    const was = await readingPage17(page, samples.agreement);
    await patch(page, 'Lease of the garden flat, signed');
    await expect(question(page)).toBeVisible();
    await unmoved(page, was);
  });

  test('a save that makes the details taller leaves the counter on the page gone to', async ({ page, samples }) => {
    await asNeedingALook(page, samples.agreement, 'PATCH');
    // Page 17 lies on its side: on a narrow window the next one fills more of it, so only the going there names it.
    await open(page, samples.agreement, 17);
    await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
    await expect(counter(page)).toHaveText('17 of 48');
    await patch(page, 'Lease of the garden flat, signed');
    await expect(question(page)).toBeVisible();
    await page.evaluate(() => new Promise((done) => setTimeout(done, 300)));
    await expect(counter(page)).toHaveText('17 of 48');
  });

  test('an update made elsewhere moves nothing', async ({ page, samples }) => {
    const was = await readingPage17(page, samples.agreement);
    await asNeedingALook(page, samples.agreement, 'GET');
    await changedElsewhere(page);
    await expect(question(page)).toBeVisible();
    await unmoved(page, was);
  });

  test('a move to the bin elsewhere, and the way back from it, move nothing', async ({ page, samples }) => {
    const was = await readingPage17(page, samples.agreement);
    await page.evaluate(async (id) => (await window.appModule('api.js')).api.post(`/api/documents/${id}/trash`), samples.agreement);
    await changedElsewhere(page);
    await expect(inTrash(page)).toBeAttached();
    await unmoved(page, was);
    await page.evaluate(async () => (await window.appModule('document/actions.js')).restore());
    await expect(inTrash(page)).toHaveCount(0);
    await unmoved(page, was);
  });
});

for (const [width, height] of [[1280, 800], [1728, 1000]]) {
  test(`at ${width} wide the details stay beside the paper and can all be reached`, async ({ page, samples }) => {
    await page.setViewportSize({ width, height });
    await readingPage17(page, samples.agreement);
    const side = page.locator('.doc-side');
    const boxes = () => Promise.all([side, leaf(page, 17)].map((l) => l.boundingBox()));
    const [details, paper] = await boxes();
    expect(details.x).toBeGreaterThanOrEqual(paper.x + paper.width);
    // The paper has what the panel and the line leave of the window, up to 880.
    expect(paper.width).toBe(Math.min(880, width - 532 - await scrollBar(page)));
    await expect(page.locator('.doc-title')).toBeInViewport();
    const y = await page.evaluate(() => scrollY);
    // The panel scrolls by itself, down to its last line, and the paper stays.
    await side.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await expect(side.locator('.history-h')).toBeInViewport();
    expect(await page.evaluate(() => scrollY)).toBe(y);
  });
}

test('the panel is scrolled by itself when the details are taller than the window', async ({ page, samples }) => {
  await page.setViewportSize({ width: 1280, height: 520 });
  await open(page, samples.agreement);
  const side = page.locator('.doc-side');
  await expect(side.locator('.history')).toBeAttached();
  expect(await side.evaluate((el) => el.scrollHeight - el.clientHeight)).toBeGreaterThan(0);
  await side.evaluate((el) => { el.scrollTop = el.scrollHeight; });
  await expect(side.locator('.history-h')).toBeInViewport({ ratio: 0.99 });
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('Back from page 17 is one step to the list where it was left, and Forward and a reload come back to the same spot', async ({ page, samples }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  await page.goto('/#/library');
  await expect(page.locator('.l-card').first()).toBeVisible();
  // The last part of the desk to come: it stands above the folders and would move them under the scroll.
  await expect(page.locator('.l-note-paper')).toBeVisible();
  await page.evaluate(() => scrollBy(0, 200));
  const left = await page.evaluate(() => scrollY);
  expect(left).toBeGreaterThan(0);
  // The document puts its reader back itself, so the browser is told not to, and only for as long as it is shown.
  const restoration = () => page.evaluate(() => history.scrollRestoration);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, samples.agreement);
  await expect.poll(restoration).toBe('manual');
  // Until it has taken its own shape, a landscape one, what is on it is still to move.
  await expect.poll(() => leaf(page, 17).evaluate((el) => el.offsetHeight / el.offsetWidth)).toBeLessThan(1);
  await leaf(page, 17).evaluate((el) => el.scrollIntoView({ behavior: 'instant' }));
  await expect(page).toHaveURL(/page=17/);
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  // Part of the way down it.
  await page.evaluate(() => scrollBy(0, 300));
  await expect.poll(() => topOf(page, 17)).toBeLessThan(0);
  const spot = await topOf(page, 17);
  // How far the spot kept for Back is from where it was on the screen.
  await expect.poll(() => page.evaluate(() => {
    const { at } = history.state.spot ?? {};
    if (!at) return Infinity;
    const r = document.querySelectorAll('.leaf')[at.n - 1].getBoundingClientRect();
    return Math.abs(r.top + at.fy * r.height + at.over - at.y);
  })).toBeLessThanOrEqual(1);
  // On a short window the next page fills more of it by now.
  const said = await counter(page).textContent();

  const there = () => expect(async () => {
    await expect(counter(page)).toHaveText(said);
    expect(Math.abs(await topOf(page, 17) - spot)).toBeLessThanOrEqual(3);
  }).toPass();
  await page.goBack();
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('.l-note-paper')).toBeVisible();
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(left);
  await page.goForward();
  await there();
  await page.reload();
  await there();
  // Once more when the picture has come.
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  await there();
  // By a new address, as each entry of the history remembers the setting for itself.
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect.poll(restoration).toBe('auto');
  // A link followed afresh goes to the top of its page.
  await page.evaluate((id) => { location.hash = `#/doc/${id}?page=17`; }, samples.agreement);
  await expect(counter(page)).toHaveText('17 of 48');
  await expect.poll(() => topOf(page, 17)).toBeGreaterThan(0);
  expect(await topOf(page, 17)).toBeLessThan(150);
});

test('a reload while still scrolling comes back to the page and the spot scrolled to', async ({ page, samples }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  await open(page, samples.agreement, 17);
  await expect(page.getByRole('img', { name: 'Page 17 of 48', exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => history.state.spot?.at?.n)).toBe(17);
  // In one go, as the spot is otherwise kept a moment after the scroll has stopped.
  // What was on screen is read back after the reload, which may cut off an answer still on its way.
  await page.evaluate(() => {
    window.beforeReload = true;
    const top = document.querySelector('.leaf[aria-label="Page 17 of 48"]');
    scrollBy({ top: 350, behavior: 'instant' });
    requestAnimationFrame(() => requestAnimationFrame(() => {
      const was = { said: document.querySelector('.bar.doc .at .count').textContent, spot: top.getBoundingClientRect().top };
      sessionStorage.setItem('test-was', JSON.stringify(was));
      location.reload();
    }));
  });
  let was;
  await expect(async () => {
    was = await page.evaluate(() => !window.beforeReload && JSON.parse(sessionStorage.getItem('test-was')));
    expect(was).toBeTruthy();
  }).toPass({ timeout: 15_000 });
  await expect(async () => {
    await expect(counter(page)).toHaveText(was.said);
    expect(Math.abs(await topOf(page, 17) - was.spot)).toBeLessThanOrEqual(3);
  }).toPass();
  // For that reload alone: once the tab has been elsewhere, a link to a page opens that page.
  await page.goto('about:blank');
  await page.goto('/#/library');
  await expect(page.locator('.l-card').first()).toBeVisible();
  await page.reload();
  await expect(page.locator('.l-card').first()).toBeVisible();
  await page.evaluate((id) => { location.hash = `#/doc/${id}?page=3`; }, samples.agreement);
  await expect(counter(page)).toHaveText('3 of 48');
});

test('a reload comes back to the same spot of the text', async ({ page, samples }) => {
  await open(page, samples.agreement);
  await expect(leaf(page, 1)).toBeVisible();
  await page.evaluate(async () => (await window.appModule('document/reader.js')).setMode('text'));
  await page.evaluate(async () => (await window.appModule('document/state.js')).st.scroll.pages.go(6, { jump: true }));
  await expect(leaf(page, 6).locator('.words')).toBeVisible();
  const kept = () => page.evaluate(() => JSON.stringify([history.state.spot?.mode, history.state.spot?.at ?? null]));
  await expect.poll(kept).toContain('"n":6');
  const before = await kept();
  await page.evaluate(() => scrollBy(0, 150));
  await expect.poll(kept).not.toBe(before);
  expect(await kept()).toContain('"text"');
  const spot = await topOf(page, 6);
  await page.reload();
  await expect(leaf(page, 6).locator('.words')).toBeVisible();
  await expect.poll(async () => Math.abs(await topOf(page, 6) - spot)).toBeLessThanOrEqual(3);
});

test('printing gives only the page being read, with its details and a note', async ({ page, samples }) => {
  await readingPage17(page, samples.agreement);
  const n = Number((await counter(page).textContent()).split(' ')[0]);
  const top = await topOf(page, n);
  await page.emulateMedia({ media: 'print' });
  // The window is moved in the layout for paper, which is not the reader's doing.
  await page.evaluate(() => new Promise((done) => setTimeout(done, 300)));
  await page.evaluate(() => dispatchEvent(new Event('beforeprint')));
  expect(await page.locator('.slot').evaluateAll((all) => all.filter((el) => getComputedStyle(el).display !== 'none').length)).toBe(1);
  await expect(page.locator('.leaf:visible')).toHaveAttribute('aria-label', `Page ${n} of 48`);
  await expect(page.locator('.doc-title')).toBeVisible();
  // What a narrow window keeps in a sheet is on the paper too, and nothing that is only for pressing.
  for (const value of ['.drow[data-key="sender"]', '[data-key="tags"]', 'textarea[aria-label="Note"]', '.drow[data-key="file"]']) await expect(page.locator(value)).toBeVisible();
  await expect(page.locator('.history, .history-h, .along, .summary, .acts-row').filter({ visible: true })).toHaveCount(0);
  await expect(page.locator('.reader')).toContainText(`Only page ${n} of 48 is printed here.`);
  await page.emulateMedia({ media: 'screen' });
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  await page.evaluate(() => dispatchEvent(new Event('afterprint')));
  await expect.poll(async () => Math.abs(await topOf(page, n) - top)).toBeLessThanOrEqual(1);
  await expect(counter(page)).toHaveText(`${n} of 48`);
});

// Records what the details hold as a print ends. Added before the page's own scripts, so that it is heard before
// the page takes away what it put there for the paper.
const watchPrint = (page) => page.addInitScript(() => addEventListener('afterprint', () => {
  window.onPaper = [...document.querySelectorAll('.doc-side [data-key]')].map((el) => el.dataset.key);
}));

for (const size of [{ width: 1280, height: 800 }, { width: 390, height: 844 }]) {
  test(`a print from a window ${size.width} wide has the details, and leaves the page as it was`, async ({ page, samples, browserName }) => {
    test.skip(browserName !== 'chromium', 'only Chromium prints to a file');
    await page.setViewportSize(size);
    await watchPrint(page);
    await readingPage17(page, samples.agreement);
    const top = await topOf(page, 17);
    const patches = [];
    page.on('request', (r) => { if (r.method() === 'PATCH') patches.push(r); });
    const beside = wide(page);
    // Typed and not yet sent: a print is no reason to send it.
    if (beside) await page.getByRole('textbox', { name: 'Note' }).evaluate((el) => { el.focus({ preventScroll: true }); el.value = 'Not sent'; });
    await page.pdf();
    expect(await page.evaluate(() => window.onPaper)).toEqual(expect.arrayContaining(['date', 'sender', 'tags', 'note', 'file']));
    await expect(page.locator('.doc-side .drow[data-key="sender"]')).toHaveCount(beside ? 1 : 0);
    await expect.poll(async () => Math.abs(await topOf(page, 17) - top)).toBeLessThanOrEqual(1);
    if (beside) {
      await expect(page.getByRole('textbox', { name: 'Note' })).toBeFocused();
      expect(patches).toEqual([]);
    }
  });
}

test('a window made narrow while it is printing is drawn narrow once the print ends', async ({ page, samples }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await open(page, samples.bill);
  await expect(page.locator('.doc-side .drow[data-key="sender"]')).toBeVisible();
  await page.emulateMedia({ media: 'print' });
  await page.evaluate(() => dispatchEvent(new Event('beforeprint')));
  await page.setViewportSize({ width: 390, height: 844 });
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  await expect(page.locator('.doc-side .drow[data-key="sender"]')).toHaveCount(1);
  await page.emulateMedia({ media: 'screen' });
  await page.evaluate(() => dispatchEvent(new Event('afterprint')));
  await expect(page.getByRole('button', { name: /All details$/ })).toBeVisible();
  await expect(page.locator('.doc-side .drow')).toHaveCount(0);
});

test('printing the text of a long document says that only one page of it is printed', async ({ page, samples }) => {
  await open(page, `${samples.bill}?q=Brindlewick`);
  await expect(leaf(page, 1, 3).locator('.words')).toBeVisible();
  await page.evaluate(() => dispatchEvent(new Event('beforeprint')));
  await expect(page.locator('.reader')).toContainText('Only the text of page 1 of 3 is printed here.');
});

test('the text of a photo is set on the screen, not on a print of it', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  await open(page, `${documents.find((d) => d.photo).id}?q=a`);
  const sheet = page.locator('.pages.reading-words .leaf[data-state="ok"]').first();
  await expect(sheet).toBeVisible();
  expect(await sheet.evaluate((el) => [getComputedStyle(el).boxShadow, getComputedStyle(el).cursor])).toEqual(['none', 'auto']);
});

test('right-to-left text is read from the right', async ({ page, samples }) => {
  await page.route('**/api/documents/*/text?*', (route) => route.fulfill({ json: { text: 'שלום לכולם\nWater bill', ranges: [] } }));
  await open(page, `${samples.bill}?q=bill`);
  const words = leaf(page, 1, 3).locator('.words');
  await expect(words).toBeVisible();
  // How far each line stops short of the box's two sides.
  const [hebrew, english] = await words.evaluate((el) => {
    const box = el.getBoundingClientRect();
    return el.textContent.split('\n').map((line) => {
      const range = document.createRange();
      const from = el.textContent.indexOf(line);
      range.setStart(el.firstChild, from);
      range.setEnd(el.firstChild, from + line.length);
      const r = range.getBoundingClientRect();
      return { left: r.left - box.left, right: box.right - r.right };
    });
  });
  expect(hebrew.right).toBeLessThanOrEqual(1);
  expect(english.left).toBeLessThanOrEqual(1);
});

test('a search link past the last page lands on that page’s first match', async ({ page, samples }) => {
  await open(page, `${samples.agreement}?q=Quillon&page=99`);
  await expect(counter(page)).toHaveText('48 of 48');
  await expect(leaf(page, 48).locator('mark.on')).toBeInViewport();
});

for (const [width, height, paperWidth] of [[320, 640, 288], [844, 390, 760]]) {
  test(`at ${width} by ${height} the paper reads at a comfortable width with no sideways scroll`, async ({ page, samples }) => {
    await page.setViewportSize({ width, height });
    await open(page, samples.bill);
    await expect(page.getByRole('img', { name: 'Page 1 of 3', exact: true })).toBeAttached();
    const paper = (await leaf(page, 1, 3).boundingBox()).width;
    const over = await page.evaluate(() => document.body.scrollWidth - document.body.clientWidth);
    // Together, so that a failure says both.
    expect({ paper, over: Math.max(0, over) }).toEqual({ paper: Math.min(paperWidth, width - 32 - await scrollBar(page)), over: 0 });
    expect(wide(page)).toBe(false);
    await expect(page.getByRole('button', { name: /All details$/ })).toBeAttached();
  });
}

test('leaving a 500-page document shows the list at once and asks for no page again', async ({ page, samples }) => {
  await page.goto('/#/library');
  await open(page, samples.book, 250);
  await expect(page.getByRole('img', { name: 'Page 250 of 500', exact: true })).toBeVisible();
  // The pages near it are asked for a moment later, two at a time, and are not what leaving asks for.
  await page.evaluate(() => new Promise((done) => setTimeout(done, 1000)));
  const asked = [];
  page.on('request', (r) => { // Page 1 is what the list's own preview shows.
    if (/\/pages\/(?!1\?)\d+\?/.test(r.url())) asked.push(r.url()); });
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.l-card').first()).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  expect(asked).toEqual([]);
});
