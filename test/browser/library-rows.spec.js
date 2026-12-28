const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

let docs;

test.beforeEach(async ({ page }) => {
  docs = (await (await page.request.get('/api/documents?limit=60')).json()).documents;
  await page.goto('/#/library');
  // WebKit logs an error for a page left while its scripts load, and several tests here leave it at once.
  await expect(page.locator('#results .entry').first()).toBeVisible();
});

const row = (page, id) => page.locator(`#results .entry[data-id="${id}"]`);
const patch = (page, doc) => page.evaluate(async (d) => (await window.appModule('library/list.js')).patchRow(d), doc);

test('a changed document redraws its own row and leaves focus on it', async ({ page }) => {
  const [first, second] = docs;
  await row(page, first.id).focus();
  await row(page, second.id).evaluate((el) => { el.dataset.untouched = '1'; });
  await patch(page, { ...first, title: 'Renamed letter' });
  await expect(row(page, first.id)).toContainText('Renamed letter');
  await expect(row(page, first.id)).toBeFocused();
  await expect(row(page, second.id)).toHaveAttribute('data-untouched', '1');
});

test('the tick box keeps the focus when its row is redrawn', async ({ page }) => {
  const [first] = docs;
  const box = row(page, first.id).getByRole('checkbox');
  await box.focus();
  await patch(page, { ...first, title: 'Renamed letter' });
  await expect(box).toBeFocused();
  await expect(row(page, first.id)).toContainText('Renamed letter');
});

test('a tile keeps the whole text of a line it cuts within reach', async ({ page }) => {
  const [first] = docs;
  const name = 'The Very Long Named Mutual Friendly Society of Homeowners and Tenants';
  await page.getByRole('button', { name: 'Grid' }).click();
  await patch(page, { ...first, status: 'ready', sender: { id: 1, name }, date: '2026-11-18', type: { id: 1, name: 'Statement' } });
  await expect(row(page, first.id).getByTitle(`18 Nov 2026 · ${name}`, { exact: true })).toBeVisible();
});

const made = (first, more) => ({ ...first, status: 'ready', date: '2025-12-14', own: null, amount: { figure: '36.10', currency: 'GBP' }, match: null, ...more });

test('a row has its amount over its date, and its date alone without one', async ({ page, isMobile }) => {
  const [first] = docs;
  await patch(page, made(first));
  const side = row(page, first.id).locator('.side');
  await expect(side.locator('.amount')).toHaveText('£36.10');
  // A phone leaves the date to the grey line.
  if (isMobile) await expect(side.locator('.date')).toBeHidden();
  else {
    const [amount, date] = await Promise.all([side.locator('.amount').boundingBox(), side.locator('.date').boundingBox()]);
    expect(date.y).toBeGreaterThanOrEqual(amount.y + amount.height);
  }
  await patch(page, made(first, { amount: undefined }));
  await expect(side.locator('.amount')).toHaveCount(0);
  await expect(row(page, first.id)).toContainText('14 Dec');
});

test('a row that needs a look keeps its date', async ({ page, isMobile }) => {
  const [first] = docs;
  await patch(page, made(first, { status: 'needs' }));
  await expect(row(page, first.id).locator('.meta .state.bad')).toBeVisible();
  await expect(row(page, first.id).locator(isMobile ? '.meta .day' : '.side .date')).toHaveText(/^14 Dec/);
});

test('beside an amount a row has one line, and not one that only says the sum again', async ({ page }) => {
  const [first] = docs;
  const due = { text: 'Amount due £36.10', ranges: [], page: 1, more: { text: 'Please pay by 28 December', ranges: [] } };
  await patch(page, made(first, { match: due }));
  await expect(row(page, first.id).locator('.match')).toHaveText('Please pay by 28 December');
  await patch(page, made(first, { match: due, amount: undefined }));
  await expect(row(page, first.id).locator('.match')).toHaveText('Amount due £36.10 · Please pay by 28 December');
});

test('twelve results or fewer from filters alone stand in one group, without months', async ({ page }) => {
  const some = docs.slice(0, 3);
  await page.route('**/api/documents?*year=2025*', (route) => route.fulfill({ json: { documents: some, total: some.length, next_cursor: '' } }));
  await page.goto('/#/library?year=2025');
  // The list before this one stays up until the address is acted on, and has headings of its own.
  await expect(page.getByRole('button', { name: 'Remove 2025' })).toBeVisible();
  await expect(page.locator('#results .group-h')).toHaveText(`Newest first${some.length}`);
});

test('a search that finds nothing offers types to start from', async ({ page }) => {
  await (await searchBox(page)).fill('qqzzqq');
  const type = page.getByRole('group', { name: 'Types' }).getByRole('button').first();
  const name = await type.textContent();
  await type.click();
  await expect(page.getByRole('button', { name: `Remove ${name}` })).toBeVisible();
  await expect(page.locator('#results .entry').first()).toBeVisible();
  await expect(page).not.toHaveURL(/q=/);
});

test('a row names everyone on its document and grows no taller for long names', async ({ page }) => {
  const [first] = docs;
  const doc = { ...first, status: 'ready', sender: { id: 1, name: 'Northwind' } };
  await patch(page, { ...doc, people: [{ id: 1, name: 'Alex Example' }] });
  const one = (await row(page, first.id).boundingBox()).height;
  const names = ['Alexandra Example-Featherstonehaugh '.repeat(3).trim(), 'Sam Example'];
  await patch(page, { ...doc, people: names.map((name, i) => ({ id: i + 1, name })) });
  const who = row(page, first.id).locator('.meta > .who:not(.sep)');
  await expect(who).toHaveText(names.join(', '));
  // Cut with the row's own ellipsis, inside its line.
  expect(await who.evaluate((el) => el.scrollWidth > el.clientWidth && el.getBoundingClientRect().right <= el.parentElement.getBoundingClientRect().right + 1)).toBe(true);
  expect((await row(page, first.id).boundingBox()).height).toBe(one);
});

test('a touch screen shows no tick box until selecting', async ({ page, hasTouch }) => {
  test.skip(!hasTouch, 'with a mouse the box shows on hover');
  await page.getByRole('button', { name: 'Grid' }).click();
  const tile = page.locator('#results .cards .entry').first();
  // A tapped row stays hovered on a touch screen.
  await tile.hover();
  const box = tile.getByRole('checkbox');
  await box.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
  await expect(box).toHaveCSS('opacity', '0');
});

test('a tap where the hidden tick box sits opens the document', async ({ page, hasTouch }) => {
  test.skip(!hasTouch, 'with a mouse the box shows on hover');
  await page.getByRole('button', { name: 'Grid' }).click();
  const tile = page.locator('#results .cards .entry').first();
  const id = await tile.getAttribute('data-id');
  const { x, y, width, height } = await tile.getByRole('checkbox').boundingBox();
  await page.touchscreen.tap(x + width / 2, y + height / 2);
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('the tick box shows when its row has the keyboard focus', async ({ page }) => {
  const [first] = docs;
  await row(page, first.id).focus();
  await expect(row(page, first.id).getByRole('checkbox')).toHaveCSS('opacity', '1');
});

const thumbs = '**/api/documents/*/thumb*';
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUQAAAABJRU5ErkJggg==', 'base64');

// Routes the thumbnail address before the Library first asks, and returns the requests made to it.
async function serveThumbs(page, reply) {
  const asked = [];
  // Left first, so that the drawn list cannot ask once more after the route is in place.
  await page.goto('about:blank');
  await page.route(thumbs, (route) => { asked.push(route.request().url()); return route.fulfill(reply); });
  await page.goto('/#/library');
  return asked;
}

test('a document with no picture keeps its drawing', async ({ page }) => {
  const asked = await serveThumbs(page, { status: 204 });
  await expect.poll(() => asked.length).toBeGreaterThan(0);
  await page.getByRole('button', { name: 'Grid' }).click();
  await expect(page.locator('#results .cards .thumb').first()).toBeVisible();
  await expect(page.locator('#results .cards .thumb').first().locator('img')).toHaveCount(0);
});

test('a first page covers its drawing once it has loaded', async ({ page }) => {
  await serveThumbs(page, { contentType: 'image/png', body: PNG });
  await expect(row(page, docs[0].id).locator('.thumb')).toHaveClass(/has-image/);
});

test('a thumbnail that cannot be shown leaves the drawing', async ({ page }) => {
  const asked = await serveThumbs(page, { contentType: 'image/jpeg', body: 'not an image' });
  await expect.poll(() => asked.length).toBeGreaterThan(0);
  await expect(row(page, docs[0].id).locator('.thumb img')).toHaveCount(0);
  await expect(row(page, docs[0].id).locator('.thumb')).not.toHaveClass(/has-image/);
});

// The first document's picture is lost to a dropped connection, once; every later one arrives.
async function dropFirstThumb(page, expectError) {
  const path = `/api/documents/${docs[0].id}/thumb`;
  let dropped = false;
  await page.goto('about:blank');
  await page.route(thumbs, (route) => {
    if (dropped || !route.request().url().includes(path)) return route.fulfill({ contentType: 'image/png', body: PNG });
    dropped = true;
    return route.abort('connectionreset');
  });
  expectError(0, path);
  await page.goto('/#/library');
  await expect.poll(() => dropped).toBe(true);
  await expect(row(page, docs[0].id).locator('.thumb img')).toHaveCount(0);
}

test('a thumbnail lost to a dropped connection comes back when its row is drawn again', async ({ page, expectError }) => {
  await dropFirstThumb(page, expectError);
  await patch(page, { ...docs[0], title: 'Renamed letter' });
  await expect(row(page, docs[0].id).locator('.thumb')).toHaveClass(/has-image/);
});

test('a thumbnail lost to a dropped connection comes back when the connection does', async ({ page, expectError }) => {
  await dropFirstThumb(page, expectError);
  await page.evaluate(() => dispatchEvent(new Event('online')));
  await expect(row(page, docs[0].id).locator('.thumb')).toHaveClass(/has-image/);
});

test('a document with no picture is asked for once, however often its row is drawn', async ({ page }) => {
  const asked = await serveThumbs(page, { status: 204 });
  const path = `/api/documents/${docs[0].id}/thumb`;
  await expect.poll(() => asked.filter((u) => u.includes(path)).length).toBe(1);
  await expect(row(page, docs[0].id).locator('.thumb img')).toHaveCount(0);
  await page.evaluate(() => dispatchEvent(new Event('online')));
  await patch(page, { ...docs[0], title: 'Renamed letter' });
  await expect(row(page, docs[0].id)).toContainText('Renamed letter');
  await expect(row(page, docs[0].id).locator('.thumb img')).toHaveCount(0);
  expect(asked.filter((u) => u.includes(path))).toHaveLength(1);
});

test('a search in the grid shows where the words were found', async ({ page }) => {
  await page.getByRole('button', { name: 'Grid' }).click();
  const match = { text: 'Amount due £36.10', ranges: [[0, 6]], page: 1 };
  await page.route('**/api/documents?q=*', (route) => route.fulfill({ json: { documents: [{ ...docs[0], match }], total: 1, next_cursor: '' } }));
  await (await searchBox(page)).fill('amount');
  await expect(page.locator('#results .cards .match mark')).toHaveText('Amount');
});

test.describe('the preview', () => {
  test.skip(({ viewport }) => viewport.width < 1400, 'the preview is only on a wide window');
  const pages = '**/api/documents/*/pages/*';

  test('a page that fails says so and can be tried again', async ({ page, expectError }) => {
    const ready = docs.find((d) => d.status === 'ready');
    let fail = true;
    await page.route(pages, (route) => (fail ? route.fulfill({ status: 422, body: '' }) : route.fulfill({ contentType: 'image/png', body: PNG })));
    expectError(422, `/api/documents/${ready.id}/pages/1`);
    await page.reload();
    await row(page, ready.id).click();
    const preview = page.getByRole('complementary', { name: 'Preview' });
    await expect(preview.getByText('This page didn’t load.')).toBeVisible();
    fail = false;
    await preview.getByRole('button', { name: 'Try again' }).click();
    await expect(preview.getByRole('img', { name: /^Page 1 of/ })).toBeVisible();
  });

  test('redrawing the list keeps the page that is shown', async ({ page }) => {
    const img = page.getByRole('complementary', { name: 'Preview' }).getByRole('img', { name: /^Page 1 of/ });
    await expect(img).toBeVisible();
    await img.evaluate((el) => { el.dataset.untouched = '1'; });
    await page.getByRole('button', { name: 'Grid' }).click();
    await page.evaluate(async () => (await window.appModule('library/preview.js')).drawPreview());
    await expect(img).toHaveAttribute('data-untouched', '1');
  });
});

test('a row keeps its names after a visit to Settings', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s rows leave the collection out');
  const [first] = docs;
  const named = { ...first, status: 'ready', sender: { id: 1, name: 'Acme Energy' }, collection: { id: 9, name: 'Medical' } };
  // Settings' styles stay loaded once its pages have been seen.
  for (const settingsPage of ['attributes', 'collections', 'rules']) {
    await page.goto(`/#/settings/${settingsPage}`);
    await expect(page.locator('.spage h1')).toBeVisible();
    await page.goto('/#/library');
    const meta = row(page, first.id).locator('.meta');
    // The Library may not be drawn yet, and its own answer puts back a row patched before it.
    await expect(async () => {
      await patch(page, named);
      await expect(meta.locator('> span', { hasText: 'Acme Energy' }), `after ${settingsPage}`).toBeVisible({ timeout: 1000 });
      await expect(meta.locator('> .coll:not(.sep)'), `after ${settingsPage}`).toBeVisible({ timeout: 1000 });
    }).toPass();
  }
});
