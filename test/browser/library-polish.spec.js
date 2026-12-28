const { test, expect } = require('./support/fixtures');
const { searchBox, SOON } = require('./support/helpers');
const { newPDF } = require('./support/documents');

const PHONE = { width: 390, height: 844 };
// The rail and the preview pane are a desk's.
const DESK = { width: 1440, height: 900 };
const rows = (page) => page.locator('#results .entry');
const open = async (page, hash = '#/library') => {
  await page.goto('/' + hash);
  await expect(rows(page).first()).toBeVisible();
};
const dated = async (page) => (await (await page.request.get('/api/documents?limit=60')).json()).documents
  .find((d) => d.status === 'ready' && d.date && d.sender);
const choose = async (page) => {
  // A phone in the middle of a search has a Select above the list and one in the search bar.
  await page.getByRole('button', { name: 'Select', exact: true }).first().click();
  return page.getByRole('toolbar', { name: 'Selection' });
};

test('the month held at the top is marked, and none is at the top of the page', async ({ page }) => {
  await open(page);
  await expect(page.locator('.group-h.stuck')).toHaveCount(0);
  await page.evaluate(() => scrollTo(0, 400));
  await expect(page.locator('.group-h.stuck')).toHaveCount(1);
  await page.evaluate(() => scrollTo(0, 0));
  await expect(page.locator('.group-h.stuck')).toHaveCount(0);
});

test('a row under a month gives the day without its year, a search result the whole date', async ({ page }) => {
  const doc = await dated(page);
  await open(page);
  const row = page.locator(`#results .entry[data-id="${doc.id}"]`).last();
  await expect(row.locator('.date')).toHaveText(/^\d{1,2} [A-Z][a-z]{2}$/);
  await (await searchBox(page)).fill(doc.title);
  await expect(page.getByText('With your words')).toBeVisible();
  await expect(row.locator('.date')).toHaveText(/^\d{1,2} [A-Z][a-z]{2} \d{4}$/);
});

test('on a phone the day starts the grey line, and the right-hand column has no date', async ({ page }) => {
  await page.setViewportSize(PHONE);
  const doc = await dated(page);
  await open(page);
  const row = page.locator(`#results .entry[data-id="${doc.id}"]`).last();
  await expect(row.locator('.meta')).toHaveText(new RegExp(`^\\d{1,2} [A-Z][a-z]{2}·${doc.sender.name}`), { useInnerText: false });
  await expect(row.locator('.meta .day')).toBeVisible();
  await expect(row.locator('.side .date')).toBeHidden();
});

test('choosing on a phone puts the navigation away, and Select with it', async ({ page }) => {
  await page.setViewportSize(PHONE);
  await open(page);
  const nav = page.getByRole('navigation', { name: 'Main' });
  const bar = await choose(page);
  await expect(nav).toBeHidden();
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeHidden();
  await expect(bar.getByRole('button', { name: 'None yet' })).toBeFocused();
  await bar.getByRole('button', { name: 'End selection' }).click();
  await expect(nav).toBeVisible();
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeFocused();
});

test('the row of the document the pane shows by itself is marked, and keeps no focus', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  const title = await page.getByRole('complementary', { name: 'Preview' }).getByRole('heading').textContent();
  const marked = page.locator('#results .entry.current');
  await expect(marked).toHaveAccessibleName(title);
  await expect(marked).not.toBeFocused();
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(marked).toHaveCount(0);
});

test('the tag menu finds a tag, or adds the one typed', async ({ page }) => {
  let sent;
  await page.route('**/api/bulk', (route) => {
    sent = route.request().postDataJSON();
    return route.fulfill({ json: { batch: 'b1', count: 1 } });
  });
  await open(page);
  const bar = await choose(page);
  await rows(page).first().click();
  await bar.getByRole('button', { name: 'Tag' }).click();
  await expect(page.getByRole('menu').getByRole('menuitem').first()).toHaveText('Find or add a tag…');
  await page.getByRole('menuitem', { name: 'Find or add a tag…' }).click();
  await page.getByRole('dialog').getByRole('searchbox').fill('Made up');
  await page.getByRole('dialog').getByRole('button', { name: 'New tag “Made up”' }).click();
  await expect.poll(() => sent?.value).toEqual({ name: 'Made up' });
});

test('a search marks the words in the title, and says nothing of page 1', async ({ page }) => {
  const doc = await dated(page);
  const word = doc.title.split(' ')[0];
  await open(page);
  await (await searchBox(page)).fill(word);
  await expect(page.getByText('With your words')).toBeVisible();
  await expect(rows(page).first().locator('.ttl mark').first()).toHaveText(new RegExp(`^${word}$`, 'i'));
  await expect(page.locator('#results')).not.toContainText('text, page');
});

test('the sort button says what it sorts by, and is its icon on a phone', async ({ page }) => {
  await page.setViewportSize(PHONE);
  await open(page);
  const sort = page.getByRole('button', { name: 'Sort: Newest' });
  await expect(sort).toBeVisible();
  await expect(sort.getByText('Newest')).toBeHidden();
});

test('a search that finds nothing keeps the choices, counting none, and offers no sorting', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  const rail = page.getByRole('complementary', { name: 'Filters' });
  await expect(rail.getByRole('button', { name: /^Bill\s*\d+$/ })).toBeVisible();
  await (await searchBox(page)).fill('qqzzqq');
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
  await expect(rail.getByRole('button', { name: /^Bill\s*0$/ })).toBeVisible();
  await expect(page.locator('#results').getByRole('button', { name: /^Sort/ })).toHaveCount(0);
  await expect(page.getByRole('group', { name: 'View' })).toHaveCount(0);
});

test('the dates are asked for by a button, which hands over to From', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  const rail = page.getByRole('complementary', { name: 'Filters' });
  await expect(rail.getByLabel('From date')).toBeHidden();
  await rail.getByRole('button', { name: 'Between dates…' }).click();
  await expect(rail.getByLabel('From date')).toBeFocused();
  await rail.getByLabel('To date').fill('2030-01-01');
  await page.getByRole('button', { name: 'Clear all' }).click();
  await expect(rail.getByRole('button', { name: 'Between dates…' })).toBeVisible();
});

test('a screen reader is told what a search came to', async ({ page }) => {
  const doc = await dated(page);
  await open(page);
  const said = page.locator('#barhost [role="status"]');
  await expect(said).toHaveText('');
  // Each thing said is kept: what came of asking by meaning follows the count at once.
  await said.evaluate((el) => {
    window.told = [];
    new MutationObserver(() => window.told.push(el.textContent)).observe(el, { childList: true });
  });
  await (await searchBox(page)).fill(doc.title);
  await expect(said).toHaveText(/^(\d+ more close in meaning|Nothing else comes close in meaning\.)$/);
  expect(await page.evaluate(() => window.told[0])).toMatch(/^\d+ of \d+ documents$/);
  await (await searchBox(page)).fill('qqzzqq');
  await expect(said).toHaveText('Nothing matches');
});

test('a row is described by its sender and by being selected', async ({ page }) => {
  const doc = await dated(page);
  await open(page);
  const row = page.locator(`#results .entry[data-id="${doc.id}"]`).last();
  await expect(row).toHaveAccessibleDescription(new RegExp(doc.sender.name));
  await (await choose(page)).waitFor();
  await row.click();
  await expect(row).toHaveAccessibleDescription(/Selected/);
});

test('the pictures move from the list to the grid, and not when motion is reduced', async ({ page }) => {
  await page.addInitScript(() => {
    const animate = Element.prototype.animate;
    window.moved = 0;
    Element.prototype.animate = function (...args) {
      if (this.classList.contains('thumb')) window.moved++;
      return animate.apply(this, args);
    };
  });
  await open(page);
  await page.getByRole('button', { name: 'Grid' }).click();
  await expect.poll(() => page.evaluate(() => window.moved)).toBeGreaterThan(0);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.evaluate(() => { window.moved = 0; });
  await page.getByRole('button', { name: 'List', exact: true }).click();
  await expect(page.locator('#results .cards')).toHaveCount(0);
  expect(await page.evaluate(() => window.moved)).toBe(0);
});

test('a grid caption is the title and one line of date and sender', async ({ page }) => {
  const doc = await dated(page);
  await open(page);
  await page.getByRole('button', { name: 'Grid' }).click();
  const tile = page.locator(`#results .cards .entry[data-id="${doc.id}"]`);
  await expect(tile.locator('.text > :visible:not(.vh)')).toHaveCount(2);
  await expect(tile.locator('.meta')).toContainText(doc.sender.name);
});

test('a larger text size in the browser enlarges the text', async ({ page }) => {
  await open(page);
  const size = () => rows(page).first().locator('.ttl').evaluate((el) => parseFloat(getComputedStyle(el).fontSize));
  const before = await size();
  await page.evaluate(() => { document.documentElement.style.fontSize = '20px'; });
  expect(await size()).toBeGreaterThan(before);
});

test('an upload is said to be filed once the list shows it', async ({ page, standin }) => {
  let checked = false;
  let release;
  const released = new Promise((resolve) => { release = resolve; });
  let held = 0;
  page.on('response', (r) => { if (/\/api\/documents\/\d+$/.test(new URL(r.url()).pathname)) checked = true; });
  await page.route(/\/api\/documents\?/, async (route) => {
    if (checked) {
      held++;
      await released;
    }
    await route.continue();
  });
  await open(page);
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: /^(Upload|Add)$/ }).click();
  await (await chooser).setFiles(newPDF(standin));
  const message = page.locator('.toast:not(.leaving) .msg');
  await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
  await expect(message.filter({ hasText: 'Filed: ' })).toHaveCount(0, SOON);
  // A list that does not answer holds the message only so long.
  await expect(message).toContainText('Filed: ', { timeout: 10_000 });
  release();
});

for (const width of [320, 390]) {
  test(`at ${width} wide the choosing bar keeps its count inside it and clear of Tag`, async ({ page }) => {
    await page.setViewportSize({ width, height: 700 });
    await open(page);
    const bar = await choose(page);
    for (const n of [0, 1, 2]) await rows(page).nth(n).click();
    const count = bar.getByRole('button', { name: '3 selected' });
    // Nothing of the count reaches out of its button, which lies inside the bar and ends before Tag.
    expect(await count.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
    const [outer, inner, tag] = await Promise.all([bar, count, bar.getByRole('button', { name: 'Tag' })].map((l) => l.boundingBox()));
    expect(inner.x).toBeGreaterThanOrEqual(outer.x);
    expect(inner.x + inner.width).toBeLessThanOrEqual(tag.x + 0.5);
    expect(await count.getByText('selected').evaluate((el) => el.offsetWidth > 1)).toBe(width >= 400);
  });
}

test('a search that finds nothing leaves every row of the filters where it was, taking no press', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  const rail = page.getByRole('complementary', { name: 'Filters' });
  const type = rail.getByRole('heading', { name: 'Type' });
  const before = (await type.boundingBox()).y;
  await (await searchBox(page)).fill('qqzzqq');
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
  await expect(rail).toHaveAttribute('inert');
  // Layout may round a fraction of a pixel differently.
  expect(Math.abs((await type.boundingBox()).y - before)).toBeLessThanOrEqual(1);
});

test('a filter that leaves nothing stays in the column, to be taken off', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  const rail = page.getByRole('complementary', { name: 'Filters' });
  const bill = rail.getByRole('button', { name: /^Bill\s*\d+$/ });
  await bill.click();
  await expect(page.getByText(/of \d+ documents/).first()).toBeVisible();
  await (await searchBox(page)).fill('qqzzqq');
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
  await expect(page.getByRole('group', { name: 'View' })).toHaveCount(0);
  await expect(rail.getByRole('heading', { name: 'People' })).toBeVisible();
  await bill.click();
  await expect(rail).toHaveAttribute('inert');
});

test('date boxes opened and left empty close again', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  const rail = page.getByRole('complementary', { name: 'Filters' });
  await rail.getByRole('button', { name: 'Between dates…' }).click();
  await rail.getByLabel('To date').focus();
  await (await searchBox(page)).focus();
  await expect(rail.getByRole('button', { name: 'Between dates…' })).toBeVisible();
  await expect(rail.getByLabel('From date')).toBeHidden();
});

// Answers a bulk call here, and leaves what it named out of the list from then on.
const trashed = async (page) => {
  let gone = [];
  await page.route('**/api/bulk', (route) => {
    gone = route.request().postDataJSON().ids;
    return route.fulfill({ json: { batch: 'b1', count: gone.length } });
  });
  await page.route(/\/api\/documents\?/, async (route) => {
    const json = await (await route.fetch()).json();
    await route.fulfill({ json: { ...json, documents: json.documents.filter((d) => !gone.includes(d.id)) } });
  });
};

test('after Trash the focus is on the row that took the place, or on Select when none is left', async ({ page }) => {
  await trashed(page);
  await open(page);
  const bar = await choose(page);
  const next = await rows(page).nth(2).getAttribute('data-id');
  await rows(page).nth(1).click();
  await bar.getByRole('button', { name: 'Trash' }).press('Enter');
  await expect(page.locator(`#results .entry[data-id="${next}"]`)).toBeFocused();

  const doc = await dated(page);
  await (await searchBox(page)).fill(doc.title);
  await expect(rows(page)).toHaveCount(1);
  await (await choose(page)).waitFor();
  await rows(page).first().click();
  await bar.getByRole('button', { name: 'Trash' }).press('Enter');
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeFocused();
});

test('dropping the last hidden ticks leaves the focus on a row', async ({ page }) => {
  const doc = await dated(page);
  await open(page);
  const bar = await choose(page);
  await page.locator(`#results .entry:not([data-id="${doc.id}"])`).first().click();
  await (await searchBox(page)).fill(doc.title);
  // A phone's search box stands where the selection's bar was until the keyboard leaves it.
  await page.locator('#q').blur();
  await expect(bar.getByText('1 hidden by filters')).toBeVisible();
  await bar.getByRole('button', { name: 'Drop' }).press('Enter');
  await expect(rows(page).first()).toBeFocused();
});

test('a search that found nothing still has its filters after a visit elsewhere', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  await (await searchBox(page)).fill('qqzzqq');
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Trash' }).click();
  await expect(page.locator('#results')).toHaveCount(0);
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Library' }).click();
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
  const rail = page.getByRole('complementary', { name: 'Filters' });
  await expect(rail.getByRole('heading', { name: 'People' })).toBeVisible();
  await expect(rail).toHaveAttribute('inert');
});

test('a row is described alike however wide the window has become', async ({ page }) => {
  const doc = await dated(page);
  await open(page);
  const row = page.locator(`#results .entry[data-id="${doc.id}"]`).last();
  const full = new RegExp(`${doc.sender.name}.*${doc.type.name}.*${doc.date.slice(0, 4)}`);
  await expect(row).toHaveAccessibleDescription(full);
  await page.setViewportSize(PHONE);
  await expect(row).toHaveAccessibleDescription(full);
});

test('the keys start from the row marked for the preview', async ({ page }) => {
  await page.setViewportSize(DESK);
  await open(page);
  await expect(page.locator('#results .entry.current')).toHaveCount(1);
  await page.keyboard.press('ArrowDown');
  await expect(rows(page).nth(1)).toBeFocused();
  await page.reload();
  await expect(page.locator('#results .entry.current')).toHaveCount(1);
  const marked = await page.locator('#results .entry.current').getAttribute('data-id');
  await page.keyboard.press('x');
  await expect(page.locator(`#results .entry[data-id="${marked}"]`)).toHaveClass(/picked/);
});

test('a row is marked when the one chosen before is no longer listed', async ({ page }) => {
  await page.setViewportSize(DESK);
  const doc = await dated(page);
  await open(page);
  await page.locator(`#results .entry:not([data-id="${doc.id}"])`).nth(1).click();
  await page.route(/\/api\/documents\?/, async (route) => {
    const json = await (await route.fetch()).json();
    await route.fulfill({ json: { ...json, documents: json.documents.filter((d) => d.id === doc.id), total: 1, next_cursor: '' } });
  });
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).first()).toHaveClass(/current/);
});

test('a tick made from the keyboard is said', async ({ page }) => {
  await open(page);
  await rows(page).first().focus();
  await page.keyboard.press('x');
  await expect(page.locator('#barhost [role="status"]')).toHaveText('1 selected');
});

test('a search only other types match leaves those types to be pressed, with their counts', async ({ page }) => {
  await page.setViewportSize(DESK);
  const all = await (await page.request.get('/api/documents?limit=60')).json();
  const letter = all.documents.find((d) => d.type?.name === 'Letter');
  await open(page);
  const rail = page.getByRole('complementary', { name: 'Filters' });
  await rail.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await expect(page.getByText(/of \d+ documents/).first()).toBeVisible();
  // The one word of it that no bill holds: where one does, the bills that hold it are shown.
  await (await searchBox(page)).fill(letter.title.split(' ')[0]);
  await expect(page.getByRole('heading', { name: /Nothing matches/ })).toBeVisible();
  await rail.getByRole('button', { name: /^Letter\s*[1-9]\d*$/ }).click({ timeout: 2000 });
  await expect(rows(page).first()).toBeVisible();
});

test('the row the pane shows is marked as it is drawn, with nothing fading in', async ({ page }) => {
  await page.setViewportSize(DESK);
  await page.addInitScript(() => {
    window.faded = 0;
    addEventListener('transitionrun', (e) => { if (e.target.classList?.contains('entry')) window.faded++; }, true);
  });
  await open(page);
  await expect(page.locator('#results .entry.current')).toHaveCount(1);
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect(await page.evaluate(() => window.faded)).toBe(0);
});

test('a filter that leaves fewer choices keeps the place the filter sheet was scrolled to', async ({ page }) => {
  await page.setViewportSize(PHONE);
  await open(page);
  await page.getByRole('button', { name: 'Filters' }).click();
  const sheet = page.getByRole('dialog', { name: 'Filters' });
  const bill = sheet.getByRole('button', { name: /^Bill\s*\d+$/ });
  const body = sheet.locator('.panel-body');
  // Where the choice stands under the sheet's top edge: what is above it may go, and it is not to move.
  const place = () => bill.evaluate((el) => Math.round(el.getBoundingClientRect().top - el.closest('.panel-body').getBoundingClientRect().top));
  // By key, as a press would be aimed by scrolling again. Further down than the shorter list alone could go.
  await bill.focus();
  // WebKit scrolls to what has the focus a frame later.
  await expect(bill).toBeInViewport({ ratio: 1 });
  await body.evaluate((el) => { el.scrollTop = 150; });
  expect(await body.evaluate((el) => el.scrollTop)).toBe(150);
  const before = await place();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Remove Bill' })).toBeAttached();
  await expect(bill).toBeFocused();
  // A fraction of a pixel may round the other way.
  expect(Math.abs(await place() - before)).toBeLessThanOrEqual(1);
});
