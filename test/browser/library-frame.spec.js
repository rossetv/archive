// The Library against the server itself: the desk, a folder in piles, a pile and the one-offs.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-household'] });

const desk = (page) => page.getByRole('heading', { level: 1, name: 'Library' });
const openHead = (page) => page.locator('.l-open h1');
const cards = (page) => page.locator('.l-open .l-card');
const ids = (locator) => locator.evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
const get = async (page, path) => (await page.request.get(path)).json();
const today = (page) => page.evaluate(() => new Date().toLocaleDateString('sv'));
const household = async (page) => (await get(page, '/api/me')).collections.find((c) => c.name === 'Household').id;
const papers = (n) => `${n} ${n === 1 ? 'paper' : 'papers'}`;

test('the desk shows the folders, the dates ahead and the newest papers', async ({ page }) => {
  await page.goto('/#/library');
  await expect(desk(page)).toBeVisible();
  const answer = await get(page, `/api/desk?today=${await today(page)}`);
  await expect(page.getByRole('button', { name: `All ${answer.total} papers, newest first` })).toBeVisible();
  expect(answer.folders).toHaveLength(5);
  for (const f of answer.folders) await expect(page.getByRole('button', { name: `${f.name}, ${papers(f.count)}` })).toBeVisible();
  for (const p of answer.people) await expect(page.locator(`.l-desk [data-key="face-${p.id}"]`)).toHaveText(new RegExp(`${p.name}$`));
  expect(answer.coming.map((c) => c.name)).toEqual(expect.arrayContaining(['Due', 'Appointment']));
  for (const c of answer.coming) await expect(page.locator(`.l-desk [data-key="coming-${c.document.id}-${c.key}"]`)).toContainText(c.title);
  expect(answer.newest).toHaveLength(5);
  // A question takes a card of its own beside the tray, which then has room for three papers.
  const { needs_look: asked } = await get(page, '/api/arrivals');
  await expect(page.locator('.l-desk-asked')).toBeVisible();
  expect(asked.map((d) => d.id)).toContain((await ids(page.locator('.l-desk-asked')))[0]);
  await expect.poll(() => ids(page.locator('.l-desk-paper'))).toEqual(answer.newest.slice(0, 3).map((d) => d.id));
  await expect(page.locator('.l-desk-paper img').first()).toBeVisible();
});

test('Household opens in piles, with its one-offs', async ({ page }) => {
  const home = await household(page);
  await page.goto('/#/library');
  await page.locator(`.l-desk [data-key="folder-${home}"]`).click();
  await expect(openHead(page)).toHaveText('Household');
  const answer = await get(page, `/api/piles?collection=${home}`);
  expect(answer.piles.length).toBeGreaterThan(0);
  for (const p of answer.piles) await expect(page.locator(`.l-open [data-key="${p.key}"]`)).toHaveAccessibleName(`${p.name}, pile of ${p.count}`);
  await expect.poll(() => ids(cards(page))).toEqual(answer.one_offs.map((d) => d.id));
});

test('a pile pressed lower down stands at its heading', async ({ page }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 420 });
  await page.goto(`/#/library?collection=${await household(page)}&view=piles`);
  const pile = page.locator('.l-open-pile').last();
  await pile.scrollIntoViewIfNeeded();
  expect(await page.evaluate(() => scrollY)).toBeGreaterThan(0);
  await pile.click();
  await expect(page.locator('.l-open-count')).toBeVisible();
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(0);
});

test('a pile’s link, opened afresh, brings out its papers', async ({ page }) => {
  const home = await household(page);
  const [pile] = (await get(page, `/api/piles?collection=${home}`)).piles;
  await page.goto(`/#/library?pile=${encodeURIComponent(pile.key)}`);
  await expect(cards(page).first()).toBeVisible();
  const { total, documents } = await get(page, `/api/documents?pile=${encodeURIComponent(pile.key)}&limit=60`);
  expect(total).toBeGreaterThanOrEqual(pile.count);
  await expect(page.locator('.l-open-count')).toHaveText(papers(total));
  await expect.poll(() => ids(cards(page))).toEqual(documents.map((d) => d.id));
});

test('the one-offs open as many as their button said', async ({ page }) => {
  const me = await get(page, '/api/me');
  const { people } = await get(page, `/api/desk?today=2000-01-01`);
  // A folder or face with more one-offs than the eight that lie out.
  const asked = [...me.collections.map((c) => `collection=${c.id}`), ...people.map((p) => `person=${p.id}`)];
  const answers = await Promise.all(asked.map((of) => get(page, `/api/piles?${of}`)));
  const at = answers.findIndex((a) => a.loose > a.one_offs.length);
  expect(at, 'a folder or face with more than eight one-offs').toBeGreaterThanOrEqual(0);
  const { loose } = answers[at];
  await page.goto(`/#/library?${asked[at]}&view=piles`);
  await page.getByRole('button', { name: `All ${loose}`, exact: true }).click();
  await expect(page.locator('.l-open-count')).toHaveText(papers(loose));
  await expect(cards(page)).toHaveCount(Math.min(loose, 60));
  expect(await page.evaluate(() => location.hash)).toBe(`#/library?${asked[at]}&loose=1&view=piles`);
});

test('a panel keeps its scroll on the page being left', async ({ page }) => {
  // Low enough that the paper's side has to scroll.
  await page.setViewportSize({ width: 1280, height: 500 });
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-card').first().waitFor();
  const [{ id }] = (await get(page, '/api/documents?limit=1')).documents;
  await page.evaluate((to) => { location.hash = `#/doc/${to}`; }, id);
  const side = page.locator('#page .doc-side');
  await expect(side).toBeVisible();
  await expect.poll(() => side.evaluate((el) => { el.scrollTop = 120; return el.scrollTop; })).toBe(120);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/documents?status=needs**', async (route) => {
    await gate;
    await route.continue();
  });
  await page.evaluate(() => { location.hash = '#/review'; });
  await expect.poll(() => page.locator('.leaving-page .doc-side').evaluate((el) => el.scrollTop)).toBe(120);
  release();
});
