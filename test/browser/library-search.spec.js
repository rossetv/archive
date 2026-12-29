const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'library'] });
test.describe.configure({ mode: 'parallel' });

const heading = (page) => page.locator('.l-find-head h1');
const count = (page) => page.locator('.l-find-count');
const finds = (page) => page.locator('.l-open .l-card:not(.l-find-under .l-card)');
const line = (page) => page.locator('.l-find-line');
const chip = (page, name) => page.getByRole('button', { name: `Take off ${name}` });

const open = async (page, hash = '#/library') => {
  await page.goto(`/${hash}`);
  await expect(page.locator(hash === '#/library' ? '.l-desk' : '.l-open .l-card').first()).toBeAttached();
  return searchBox(page);
};

const total = async (page, q) => (await (await page.request.get(`/api/documents?limit=1&q=${q}`)).json()).total;

test('words typed on the desk bring the finds out under them, and cleared they give the desk back', async ({ page }) => {
  const box = await open(page);
  await box.fill('insurance');
  await expect(heading(page)).toHaveText('“insurance”');
  await expect(count(page)).toHaveText(`found in ${await total(page, 'insurance')} papers`);
  await expect(finds(page).first()).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: /papers found$/ })).toHaveCount(1);
  await box.fill('');
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('.l-open')).toBeHidden();
});

test('a misspelt word is put right and said', async ({ page }) => {
  const box = await open(page);
  await box.fill('warrenty dishwaser');
  await expect(line(page)).toContainText('No page says “warrenty” or “dishwaser”. Showing “warranty” and “dishwasher”.');
  await expect(finds(page).first()).toBeVisible();
});

test('in a folder the words look in there, and can be looked for everywhere', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  const { collections } = await (await page.request.get('/api/me')).json();
  let folder;
  let word;
  for (const w of ['boiler', 'your', 'account', 'cover', 'due']) {
    for (const c of collections) {
      const [first] = (await (await page.request.get(`/api/search/read?q=${w}&collection=${c.id}`)).json()).readings;
      // A word that is read as a filter would not be looked for.
      if (first?.words !== w) continue;
      const here = (await (await page.request.get(`/api/documents?limit=1&q=${w}&collection=${c.id}`)).json()).total;
      if (here && here < await total(page, w)) [folder, word] = [c, w];
    }
    if (folder) break;
  }
  const box = await open(page, `#/library?collection=${folder.id}`);
  await box.fill(word);
  const everywhere = line(page).getByRole('button', { name: `Look everywhere, ${await total(page, word)} papers` });
  await everywhere.click();
  await expect(page).not.toHaveURL(/collection=/);
  await expect(count(page)).toHaveText(`found in ${await total(page, word)} papers`);
  await expect(everywhere).toHaveCount(0);
});

test('words that all became filters in a folder can be looked for everywhere, and the folder stands before them', async ({ page }) => {
  const matching = async (query) => (await (await page.request.get(`/api/documents?limit=1&${query}`)).json()).total;
  const { year: years } = await (await page.request.get('/api/facets')).json();
  const { collections } = await (await page.request.get('/api/me')).json();
  let folder;
  let year;
  for (const c of collections) {
    for (const { value } of years) {
      const here = await matching(`collection=${c.id}&year=${value}`);
      if (here && here < await matching(`year=${value}`)) [folder, year] = [c, value];
    }
    if (folder) break;
  }
  const box = await open(page, `#/library?collection=${folder.id}`);
  await box.fill(year);
  const everywhere = line(page).getByRole('button', { name: `Look everywhere, ${await matching(`year=${year}`)} papers` });
  await expect(everywhere).toBeVisible();
  await expect(line(page)).toHaveText(new RegExp(`^${folder.name}.*Understood as.*${year}`));
  await everywhere.click();
  await expect(page).not.toHaveURL(/collection=/);
  await expect(page).toHaveURL(new RegExp(`year=${year}`));
  await expect(everywhere).toHaveCount(0);
});

test('where no page says it, it is said, with a way back and a kind of paper to start from', async ({ page }) => {
  const box = await open(page);
  await box.fill('flamingo');
  await expect(heading(page)).toHaveText('Nothing says “flamingo”');
  await expect(finds(page)).toHaveCount(0);
  await expect(page.locator('.l-find-starts .chip').first()).toBeVisible();
  await page.getByRole('button', { name: 'Clear search' }).last().click();
  await expect(page).toHaveURL(/#\/library$/);
});

test('where nothing is found, the heading keeps clear of the buttons, and there is nothing to order or pick', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const box = await open(page);
  await box.fill('insurance');
  const order = page.locator('.l-open-order');
  const select = page.locator('.l-pick-select');
  await expect(finds(page).first()).toBeVisible();
  await expect(order).toBeVisible();
  await expect(select).toBeVisible();
  // The papers go while the keyboard is on the order.
  await page.route('**/api/documents?*', (route) => route.fulfill({ json: { total: 0, documents: [], next_cursor: '' } }));
  await page.route('**/api/search/close*', (route) => route.fulfill({ json: { state: 'ok', documents: [] } }));
  await order.focus();
  await page.evaluate(async () => (await window.appModule('library/data.js')).load());
  await expect(heading(page)).toHaveText('Nothing says “insurance”');
  await expect(order).toBeHidden();
  await expect(select).toBeHidden();
  await expect(heading(page)).toBeFocused();
  const [said, away] = await Promise.all([heading(page), page.locator('.l-open-away')].map((l) => l.boundingBox()));
  expect(said.x + said.width).toBeLessThanOrEqual(away.x);
  await page.unroute('**/api/documents?*');
  await page.evaluate(async () => (await window.appModule('library/data.js')).load());
  await expect(order).toBeVisible();
  await expect(select).toBeVisible();
  // A long title of what was found stops short of them too.
  await page.setViewportSize({ width: 360, height: 780 });
  await (await searchBox(page)).fill('warranty dishwasher');
  await expect(heading(page)).toContainText('warranty dishwasher');
  await expect(finds(page).first()).toBeVisible();
  await expect.poll(async () => {
    const [title, press] = await Promise.all([heading(page), select].map((l) => l.boundingBox()));
    return title.x + title.width - press.x;
  }).toBeLessThanOrEqual(0);
});

test('the order and Select come back with what meaning finds', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { documents } = await (await page.request.get('/api/documents?limit=1')).json();
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/search/close*', async (route) => { await held; await route.fulfill({ json: { state: 'ok', documents } }); });
  const box = await open(page);
  await box.fill('xylophone zebra');
  await expect(heading(page)).toHaveText('“xylophone zebra”');
  await expect(page.locator('.l-open-away')).toBeVisible();
  await expect(page.locator('.l-open-order')).toBeHidden();
  release();
  await expect(page.locator('.l-find-under .l-card')).toBeVisible();
  await expect(page.locator('.l-open-order')).toBeVisible();
  await expect(page.locator('.l-pick-select')).toBeVisible();
});

test('an answer to older words that comes late does not take the place of the newer one', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/search/read?*', async (route) => {
    if (new URL(route.request().url()).searchParams.get('q') === 'payslip') await held;
    await route.continue().catch(() => {});
  });
  const box = await open(page);
  const first = page.waitForRequest((r) => r.url().includes('/api/search/read?') && r.url().includes('q=payslip'));
  await box.fill('payslip');
  await first;
  await box.fill('insurance');
  await expect(heading(page)).toHaveText('“insurance”');
  release();
  // Past what an answer would take to be drawn.
  await page.waitForTimeout(500);
  await expect(heading(page)).toHaveText('“insurance”');
  await expect(page).toHaveURL(/q=insurance/);
});

test('a name nothing has is said, whether what is shown was read as a kind of paper or comes close in meaning', async ({ page }) => {
  await page.route('**/api/search/close*', (route) => route.fulfill({ json: { state: 'ok', documents: [] } }));
  const box = await open(page);
  await box.fill('Priyanka insurance');
  await expect(heading(page)).toHaveText('Insurance');
  await expect(line(page)).toContainText('No page says “Priyanka”. Showing Insurance.');
  await page.reload();
  await expect(line(page)).toContainText('No page says “Priyanka”.');
  await chip(page, 'Insurance').click();
  await expect(page.locator('.l-open')).toBeHidden();

  const { documents } = await (await page.request.get('/api/documents?limit=1')).json();
  await page.route('**/api/search/close*', (route) => route.fulfill({ json: { state: 'ok', documents } }));
  await (await searchBox(page)).fill('Priyanka policy');
  await expect(line(page)).toContainText('No page says “Priyanka”. These come close in meaning');
  await (await searchBox(page)).fill('"Priyanka Example"');
  await expect(line(page)).toContainText('No page says “Priyanka Example”. These come close in meaning');
});

test('words in quotes are looked for as a phrase, and shown in one pair', async ({ page }) => {
  await page.route('**/api/search/close*', (route) => route.fulfill({ json: { state: 'ok', documents: [] } }));
  const box = await open(page);
  await box.fill('"boiler service"');
  await expect(heading(page)).toHaveText('“boiler service”');
  const narrow = await total(page, '"boiler service"');
  expect(narrow).toBeLessThan(await total(page, 'boiler service'));
  await expect(count(page)).toHaveText(new RegExp(`^found in ${narrow} papers?$`));
  await expect(finds(page).locator('mark').first()).toHaveText(/^boiler service$/i);
  // One not closed yet makes no phrase, and is not shown.
  await box.fill('"boiler serv');
  await expect(heading(page)).toHaveText('“boiler serv”');
  await box.fill('“boiler service” 2025x');
  await expect(line(page)).toContainText('No page says “2025x”. Showing “boiler service”.');
});

test.describe('for somebody who sees one collection', () => {
  test.use({ user: 'sam' });

  // Chess club fixtures are all in a collection Sam has no access to.
  test('a word only other documents hold is neither offered nor mended to', async ({ page }) => {
    const box = await open(page);
    const read = async (word) => {
      const reply = page.waitForResponse((r) => r.url().includes('/api/search/read?') && r.url().includes(`q=${word}`));
      await box.fill(word);
      return (await reply).json();
    };
    const chess = await read('chess');
    expect(chess.readings.map((r) => [r.kind, r.words])).toEqual([['meaning', 'chess']]);
    await expect(heading(page)).toHaveText('Nothing says “chess”');
    await expect(finds(page)).toHaveCount(0);
    expect(JSON.stringify(await read('fixtres'))).not.toContain('fixtures');
    await expect(page.locator('.l-open')).not.toContainText('fixtures');
  });
});

test.describe('with the whole page', () => {
  test('understood words are said, and a filter of theirs can be taken off', async ({ page }) => {
    const box = await open(page);
    await box.fill('insurance 2025');
    await expect(heading(page)).toHaveText('Insurance, 2025');
    await expect(line(page)).toContainText('Understood as');
    await expect(line(page).getByRole('button', { name: /^Or papers that say “insurance”$/ })).toBeVisible();
    const narrow = await count(page).textContent();
    await chip(page, '2025').click();
    await expect(heading(page)).toHaveText('Insurance');
    await expect(count(page)).not.toHaveText(narrow);
  });

  test('another reading of the words, pressed, is what is shown', async ({ page }) => {
    const box = await open(page);
    await box.fill('bank');
    await line(page).getByRole('button', { name: /^Only from Umbrella Bank/ }).click();
    await expect(heading(page)).toHaveText('Umbrella Bank');
    // A phone puts its field away with the search, so it is opened again.
    await expect(await searchBox(page)).toHaveValue('');
  });

  test('after a reload a search’s own filters still go with the next search', async ({ page }) => {
    const box = await open(page);
    await box.fill('boiler 2025');
    await expect(chip(page, '2025')).toBeVisible();
    await box.press('Enter');
    await page.reload();
    await (await searchBox(page)).fill('boiler service');
    await expect(page).toHaveURL(/q=boiler\+service/);
    await expect(chip(page, '2025')).toBeVisible();
  });

  test('Enter pressed before the words are read takes the first find', async ({ page, isMobile }) => {
    test.skip(isMobile, 'a touch keyboard goes away at Enter, and nothing takes the focus');
    const box = await open(page);
    await box.fill('insurance');
    await box.press('Enter');
    await expect(finds(page).first()).toBeFocused();
  });

  test('Enter leaves what was made of the words in sight above the first paper', async ({ page, isMobile }) => {
    test.skip(isMobile, 'a touch keyboard goes away at Enter, and nothing takes the focus');
    await page.setViewportSize({ width: 1280, height: 640 });
    const inSight = () => line(page).locator('.l-find-note').evaluate((note) => {
      const { left, top, height } = note.getBoundingClientRect();
      return note.contains(document.elementFromPoint(left + 4, top + height / 2));
    });
    const box = await open(page);
    await box.fill('xylophone boiler');
    await box.press('Enter');
    await expect(page.locator('.l-open .l-card').first()).toBeFocused();
    await expect(line(page)).toContainText('No page');
    await expect.poll(inSight).toBe(true);
    // The first paper may also come after the key.
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/search/close*', async (route) => { await held; await route.continue(); });
    await (await searchBox(page)).fill('xylophone heating');
    await page.keyboard.press('Enter');
    await expect(page.locator('.l-open')).not.toHaveAttribute('aria-busy');
    release();
    await expect(page.locator('.l-open .l-card').first()).toBeFocused();
    await expect.poll(inSight).toBe(true);
  });
});
