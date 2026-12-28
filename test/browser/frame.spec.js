// The frame and the way through: moving between pages, the account menu and undoing from a message.
const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openPage, openDetails } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

// Keeps every read of one document waiting until the returned function is called.
async function holdDocument(page, id) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    await gate;
    await route.continue();
  });
  return release;
}

// From here on only what a test lets run does, so the old page cannot time out under its checks.
async function stopClock(page) {
  await page.clock.install({ time: new Date('2026-06-01T12:00:00') });
  await page.clock.pauseAt(new Date('2026-06-01T12:00:05'));
}

// A wide window shows the row in the preview first, and opens it from there.
async function open(page, row) {
  await row.click();
  if (page.viewportSize().width >= 1100) await page.locator('.preview').getByRole('link', { name: 'Open' }).click();
}

test('the page left stays, out of reach, until the next one draws', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(page.locator('.entry .thumb.has-image').first()).toBeVisible();
  // A fade that is over is taken off its picture, or whatever moves its row would run it again.
  await expect(page.locator('.entry img.fresh')).toHaveCount(0);
  const release = await holdDocument(page, id);
  await stopClock(page);
  await open(page, row);
  const old = page.locator('.leaving-page');
  await expect(old.locator('.entry', { hasText: title })).toBeVisible();
  await expect(old).toHaveAttribute('inert', '');
  // Nor does anything in it play its way in a second time.
  expect(await old.evaluate((el) => el.getAnimations({ subtree: true }).filter((a) => a.animationName === 'fade-in').length)).toBe(0);
  await expect(page).toHaveTitle(/^Document/);
  await expect(page.locator('#page')).toBeFocused();
  release();
  await expect(page.locator('.docframe')).toBeVisible();
  await expect(old).toHaveCount(0);
});

test('a page slow to draw keeps the old one, under a spinner', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  const release = await holdDocument(page, id);
  await stopClock(page);
  await open(page, row);
  // Only once the move has begun is there a timer for the clock to run.
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  await page.clock.runFor(2000);
  await expect(page.getByRole('status').filter({ hasText: 'Loading' })).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  release();
  await expect(page.locator('.docframe')).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
});

test('the old page goes in the same frame as the new one shows', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  // What the first frame with the new page in it holds.
  await page.evaluate(() => new MutationObserver((changes, watch) => {
    if (!document.querySelector('#page .doc-side')) return;
    watch.disconnect();
    requestAnimationFrame(() => {
      const main = document.getElementById('page');
      window.seen = { old: document.querySelectorAll('.leaving-page').length, opacity: getComputedStyle(main).opacity, moving: main.getAnimations().length };
    });
  }).observe(document.getElementById('page'), { childList: true, subtree: true }));
  await open(page, row);
  await expect.poll(() => page.evaluate(() => window.seen)).toEqual({ old: 0, opacity: '1', moving: 0 });
});

test('stepping to the next document answers at once and keeps this one until that draws', async ({ page }) => {
  await page.goto('/#/library');
  await page.locator('#results .entry').nth(1).press('Enter');
  // The page on its way out keeps its own, so only the one in place is looked at.
  const next = page.locator('#page .along').getByRole('button', { name: 'Next document' });
  await expect(next).toBeVisible();
  await expect(page.locator('.docframe')).toBeVisible();
  // The first read of the next one asks whether it is still there, the second draws it.
  const gates = [];
  await page.route(/\/api\/documents\/\d+$/, async (route) => {
    await new Promise((resolve) => { gates.push(resolve); });
    await route.continue();
  });
  await next.click();
  await expect(next).toHaveAttribute('aria-busy', 'true');
  await expect.poll(() => gates.length).toBe(1);
  gates[0]();
  await expect.poll(() => gates.length).toBe(2);
  await expect(page.locator('.leaving-page .docframe')).toBeVisible();
  await expect(page.locator('.leaving-bar .bar')).toBeVisible();
  gates[1]();
  await expect(page.locator('.leaving-page, .leaving-bar')).toHaveCount(0);
  await expect(next).toBeVisible();
});

test('a heading only screen readers hear does not count as the new page', async ({ page }) => {
  // A screen that has no more than its hidden heading until what it asked for has come.
  await page.route('**/js/trash.js', (route) => route.fulfill({ contentType: 'text/javascript', body: `
    export async function render(root) {
      root.innerHTML = '<h1 class="vh">Trash</h1>';
      await new Promise((resolve) => { window.release = resolve; });
      root.innerHTML = '<h1>Trash</h1>';
    }
    export const destroy = () => {};` }));
  await page.goto('/#/library');
  await expect(page.locator('.group-h').first()).toBeVisible();
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(page.locator('#page h1.vh')).toBeAttached();
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  await page.evaluate(() => window.release());
  await expect(page.locator('.leaving-page')).toHaveCount(0);
});

test('the deeper ground under the frame is only for the Library’s month headings', async ({ page }) => {
  const ground = () => page.locator('.fade-top').first().evaluate((el) => getComputedStyle(el, '::after').opacity);
  await page.goto('/#/library');
  await expect(page.locator('.group-h').first()).toBeVisible();
  await page.evaluate(() => scrollTo(0, 300));
  await expect.poll(ground).toBe('1');
  await page.goto('/#/settings/account');
  await expect(page.locator('.sgroup-h').first()).toBeVisible();
  await page.evaluate(() => scrollTo(0, 300));
  await expect(page.locator('html')).toHaveClass(/scrolled/);
  await expect.poll(ground).toBe('0');
});

const fetched = (page) => page.evaluate(() => performance.getEntriesByType('resource').some((e) => e.name.endsWith('/js/document.js')));
const idle = (page) => page.evaluate(() => new Promise((done) => (window.requestIdleCallback ? requestIdleCallback(done) : setTimeout(done, 1500))));

test('the document page’s code is fetched before anyone opens one', async ({ page }) => {
  await page.goto('/#/library');
  await expect.poll(() => fetched(page)).toBe(true);
});

test('it is left alone when the browser asks to save data', async ({ page }) => {
  await page.addInitScript(() => Object.defineProperty(navigator, 'connection', { value: { saveData: true } }));
  await page.goto('/#/library');
  await expect(page.locator('.entry').first()).toBeVisible();
  await idle(page);
  expect(await fetched(page)).toBe(false);
});

test('going back while the next page waits shows the page again', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/library');
  const row = page.locator('.entry', { hasText: title });
  await expect(row).toBeVisible();
  const release = await holdDocument(page, id);
  await stopClock(page);
  await open(page, row);
  await expect(page.locator('.leaving-page')).toHaveCount(1);
  await page.goBack();
  await expect(page.locator('#page .entry', { hasText: title })).toBeVisible();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  release();
});

test.describe('in a short wide window', () => {
  test.use({ viewport: { width: 1440, height: 500 }, isMobile: false, hasTouch: false });

  test('a panel of the page left stays where it was scrolled', async ({ page }) => {
    await page.goto('/#/library');
    const rail = page.locator('.rail');
    await expect(rail.getByRole('button').first()).toBeVisible();
    await rail.evaluate((el) => { el.scrollTop = 120; });
    expect(await rail.evaluate((el) => el.scrollTop)).toBe(120);
    const { documents } = await (await page.request.get('/api/documents')).json();
    const { id } = documents.find((d) => d.status === 'ready');
    // A page that draws nothing until its document is read, so the one left stays.
    const release = await holdDocument(page, id);
    await stopClock(page);
    await page.evaluate((doc) => { location.hash = `#/doc/${doc}`; }, id);
    await expect(page.locator('.leaving-page .rail')).toBeVisible();
    expect(await page.locator('.leaving-page .rail').evaluate((el) => el.scrollTop)).toBe(120);
    release();
  });
});

test('turning the page before the first has come leaves no stand-in under the next', async ({ page }) => {
  await page.goto('/#/library');
  const { documents } = await (await page.request.get('/api/documents')).json();
  const { id } = documents.find((d) => d.pages > 1 && d.status === 'ready');
  await page.locator(`.entry[data-id="${id}"]`).scrollIntoViewIfNeeded();
  await expect(page.locator(`.entry[data-id="${id}"] .thumb.has-image`)).toBeVisible();
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route('**/pages/**', async (route) => {
    await gate;
    await route.continue();
  });
  await page.evaluate((doc) => { location.hash = `#/doc/${doc}`; }, id);
  await expect(page.locator('.page-soft')).toHaveCount(1);
  await page.keyboard.press('ArrowRight');
  await expect(page.locator('.bar.doc .at .count')).toContainText(/^2 of/);
  await expect(page.getByRole('group', { name: /^Page 2 of/ }).locator('.page-soft')).toHaveCount(0);
  release();
});

test('Undo of Trash puts the document back and leaves you where you are', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  await expect(page.locator('.toast .msg')).toContainText(`“${title}” is in the Trash until `);
  await expect(page.locator('.entry', { hasText: title })).toHaveCount(0);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.entry', { hasText: title })).toBeVisible();
  await expect(page).toHaveURL(/#\/library$/);
});

test('choosing a theme keeps the menu open, with the choice ticked', async ({ page }) => {
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Account:/ }).click();
  const light = page.getByRole('menuitemradio', { name: 'Light' });
  await light.click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await expect(light).toHaveAttribute('aria-checked', 'true');
  await expect(page.getByRole('menuitemradio', { name: 'Dark' })).toHaveAttribute('aria-checked', 'false');
  await expect(page.getByRole('menu')).toBeVisible();
});

// Holds what matches the address until the returned function is called.
async function holdRequests(page, pattern) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(pattern, async (route) => {
    await gate;
    await route.continue();
  });
  return release;
}

const go = (page, hash) => page.evaluate((to) => { location.hash = to; }, hash);

test('a page left while it was still loading draws nothing later', async ({ page }) => {
  const rules = await holdRequests(page, '**/js/settings/rules.js');
  const account = await holdRequests(page, '**/js/settings/account.js');
  // The first page shown, with nothing before it to stand in for it.
  const asked = page.waitForRequest('**/js/settings/rules.js');
  await page.goto('/#/settings/rules', { waitUntil: 'commit' });
  await asked;
  await go(page, '#/settings/account');
  await expect(page).toHaveTitle(/^Settings/);
  rules();
  // Its module is in, and what waited for it has had its turn.
  await page.evaluate(async () => {
    await import('/js/settings/rules.js');
    await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
  });
  account();
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  await expect(page.locator('.spage h1')).toHaveText(['Your account']);
});

test('discarding a change and leaving at once shows only the page gone to', async ({ page }) => {
  await page.goto('/#/settings/rules');
  await page.getByRole('button', { name: /^Edit instruction 3: / }).click();
  await page.getByRole('button', { name: 'Move instruction 3 down' }).click();
  await expect(page.getByRole('button', { name: 'Discard' })).toBeVisible();
  // In one turn, so that the page is still being drawn afresh as it is left.
  await page.evaluate(() => {
    [...document.querySelectorAll('button')].find((b) => b.textContent === 'Discard').click();
    location.hash = '#/settings/account';
  });
  await expect(page.locator('.spage h1')).toHaveText(['Your account']);
  await expect(page.locator('.leaving-page')).toHaveCount(0);
});

test('without View there is no Activity tab, its address says why, and nothing offers to open a document', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const me = await (await route.fetch()).json();
    await route.fulfill({ json: { ...me, perms: ['upload'] } });
  });
  let refuse = false;
  await page.route('**/api/documents', (route) => route.fulfill({ json: { results: [refuse ? { error: 'not a PDF' } : { document_id: 1 }] } }));
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity isn’t available to you' })).toBeVisible();
  const nav = page.getByRole('navigation', { name: 'Main' });
  await expect(nav.getByRole('link', { name: 'Library' })).toBeVisible();
  await expect(nav.getByRole('link', { name: 'Activity' })).toHaveCount(0);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:upload', { detail: { files: [new File(['%PDF'], 'own.pdf')] } })));
  await expect(page.locator('.toast:not(.leaving) .msg')).toContainText('own.pdf added');
  const open = page.locator('.toasts').getByRole('button', { name: /^Open/ }).or(page.locator('.toasts').getByRole('link'));
  await expect(open).toHaveCount(0);
  // The list of what happened to each file offers no way in either.
  await page.route('**/api/documents', async (route) => { await route.fallback(); refuse = !refuse; });
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:upload', { detail: { files: [new File(['x'], 'a.pdf'), new File(['x'], 'b.pdf')] } })));
  const report = page.getByRole('region', { name: 'Files being added' });
  await expect(report).toContainText('Not a PDF');
  await expect(report).toContainText('Added');
  await expect(open).toHaveCount(0);
});

test('the count of Activity stands clear of its icon', async ({ page }) => {
  await page.goto('/#/library');
  const tab = page.locator('.nav a[data-tab="activity"]');
  await expect(tab.locator('.n')).toBeVisible();
  const [icon, count] = await Promise.all([tab.locator('.i').boundingBox(), tab.locator('.n').boundingBox()]);
  const apart = count.x >= icon.x + icon.width || count.x + count.width <= icon.x || count.y >= icon.y + icon.height || count.y + count.height <= icon.y;
  expect(apart).toBe(true);
});

test.describe('the one bar at the foot of a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  const bar = (page) => page.getByRole('navigation', { name: 'Main' });
  const box = (page) => page.getByRole('combobox', { name: 'Search' });

  test('Search on another page opens the Library with the keyboard in its box', async ({ page }) => {
    await page.goto('/#/activity');
    await bar(page).getByRole('button', { name: 'Search' }).click();
    await expect(page).toHaveURL(/#\/library/);
    await expect(box(page)).toBeFocused();
    await expect(bar(page)).toBeHidden();
  });

  test('Trash and Settings are under the initials, which say when one is shown', async ({ page }) => {
    await page.goto('/#/library');
    const account = page.getByRole('button', { name: /^Account/ });
    await expect(bar(page).getByRole('link')).toHaveText([/^Library/, /^Activity/]);
    await expect(account).not.toHaveAttribute('aria-current');
    await openPage(page, 'Trash');
    await expect(page).toHaveURL(/#\/trash/);
    await expect(account).toHaveAttribute('aria-current', 'page');
    await openPage(page, 'Settings');
    await expect(page).toHaveURL(/#\/settings/);
  });

  test('a document has its tools at the top and this as its only bar at the foot', async ({ page, standin }) => {
    const { id } = await addDocument(page, standin);
    await page.goto(`/#/doc/${id}`);
    const tools = page.getByRole('toolbar', { name: 'Document' });
    await expect(tools.getByRole('button', { name: 'Enlarge' })).toBeVisible();
    expect((await tools.boundingBox()).y).toBeLessThan(100);
    expect((await bar(page).boundingBox()).y).toBeGreaterThan(700);
    await expect(page.locator('.brand:visible, .top-tool.add:visible')).toHaveCount(0);
  });

  test('Add opens the file picker', async ({ page }) => {
    await page.goto('/#/library');
    const chooser = page.waitForEvent('filechooser');
    await bar(page).getByRole('button', { name: 'Add' }).click();
    await chooser;
  });

  test('the search box rides on the keyboard, and goes with it', async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('.entry').first()).toBeVisible();
    await bar(page).getByRole('button', { name: 'Search' }).click();
    // No test can raise a phone's keyboard, so what it covers is told to the page.
    const keyboard = (covered) => page.evaluate((px) => {
      Object.defineProperty(visualViewport, 'height', { configurable: true, get: () => innerHeight - px });
      visualViewport.dispatchEvent(new Event('resize'));
    }, covered);
    const search = page.getByRole('search');
    await keyboard(300);
    await expect.poll(async () => { const r = await search.boundingBox(); return r.y + r.height; }).toBeLessThanOrEqual(844 - 300);
    await keyboard(0);
    await expect(search).toBeHidden();
    await expect(bar(page)).toBeVisible();
  });

  test('choosing from the middle of a search shows the selection’s bar', async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('.entry').first()).toBeVisible();
    await bar(page).getByRole('button', { name: 'Search' }).click();
    await page.getByRole('search').getByRole('button', { name: 'Select' }).click();
    await expect(page.getByRole('toolbar', { name: 'Selection' })).toBeVisible();
  });

  test('the narrowest phone still reaches Search while choosing', async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 700 });
    await page.goto('/#/library');
    await page.getByRole('button', { name: 'Select', exact: true }).click();
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'None yet' }).click();
    await page.getByRole('menuitem', { name: 'Search' }).click();
    await expect(box(page)).toBeFocused();
  });

  test('the Filters chip has the focus again when its sheet has changed the list', async ({ page }) => {
    await page.goto('/#/library');
    await page.getByRole('button', { name: 'Filters' }).click();
    const sheet = page.getByRole('dialog', { name: 'Filters' });
    await sheet.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
    await expect(page.locator('.filters-chip')).toHaveAccessibleName('Filters, 1 on');
    await page.keyboard.press('Escape');
    await expect(page.locator('.filters-chip')).toBeFocused();
  });

  test('Clear all takes off the search that is shown as a chip', async ({ page }) => {
    await page.goto('/#/library?q=water');
    await page.locator('.kinds').getByRole('button', { name: /^Bill/ }).click();
    await page.getByRole('button', { name: 'Clear all' }).click();
    await expect(page.getByRole('button', { name: 'Clear search' })).toHaveCount(0);
    await expect(page).toHaveURL(/#\/library$/);
  });
});
