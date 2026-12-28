// One paper, large: opened where it lies, stepped along, closed, and opened as a document.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-household'] });

const view = (page) => page.getByRole('dialog').filter({ has: page.locator('.l-view-full') });
const cards = (page) => page.locator('.l-open .l-card');
const get = async (page, path) => (await page.request.get(path)).json();
const address = (page) => page.evaluate(() => location.hash);
const count = (page) => page.locator('.l-view-count');

async function openNewest(page, at = 1) {
  await page.goto('/#/library?sort=newest');
  await expect(cards(page).first()).toBeVisible();
  const card = cards(page).nth(at);
  const id = Number(await card.getAttribute('data-id'));
  await card.click();
  await expect(view(page)).toBeVisible();
  return { id, card };
}

test('a paper opens large and closing it gives the focus back to it', async ({ page }) => {
  const { id, card } = await openNewest(page);
  const d = await get(page, `/api/documents/${id}`);
  const { total } = await get(page, '/api/documents?sort=newest&limit=1');
  await expect(view(page)).toHaveAccessibleName(d.title);
  await expect(page.locator('.l-view-when')).toContainText(d.type.name);
  await expect(count(page)).toHaveText(`2 of ${total}`);
  expect(await address(page)).toBe(`#/library?sort=newest&paper=${id}`);
  await expect(view(page).getByRole('link', { name: 'Open' })).toHaveAttribute('href', `#/doc/${id}`);
  await expect(view(page).getByRole('link', { name: 'Download' })).toHaveAttribute('href', `/api/documents/${id}/download`);
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
  await expect(card).toBeFocused();
  expect(await address(page)).toBe('#/library?sort=newest');
});

test('Next and Previous take the place of the address, and Back closes', async ({ page }) => {
  const { id } = await openNewest(page);
  const ids = await cards(page).evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
  const entries = await page.evaluate(() => history.length);
  await page.getByRole('button', { name: 'Next paper' }).click();
  await expect(count(page)).toHaveText(new RegExp('^3 of '));
  expect(await address(page)).toBe(`#/library?sort=newest&paper=${ids[2]}`);
  await page.keyboard.press('ArrowLeft');
  await expect(count(page)).toHaveText(new RegExp('^2 of '));
  expect(await address(page)).toBe(`#/library?sort=newest&paper=${id}`);
  expect(await page.evaluate(() => history.length)).toBe(entries);
  await page.goBack();
  await expect(view(page)).toHaveCount(0);
  expect(await address(page)).toBe('#/library?sort=newest');
});

test('the counts are the whole Library, and a press brings those papers out', async ({ page }) => {
  const { id } = await openNewest(page);
  const d = await get(page, `/api/documents/${id}`);
  const facets = await get(page, '/api/facets');
  const n = facets.sender.find((s) => s.value === String(d.sender.id)).count;
  const row = view(page).getByRole('button', { name: new RegExp(d.sender.name) });
  if (n > 1) await expect(row).toContainText(`${n} papers`);
  await row.click();
  await expect(view(page)).toHaveCount(0);
  expect(await address(page)).toBe(`#/library?sender=${d.sender.id}`);
  await expect(cards(page)).toHaveCount(Math.min(n, 60));
});

test('a paper reached by its pile says it is in one', async ({ page }) => {
  const [pile] = (await get(page, '/api/piles')).piles;
  const [first] = pile.papers;
  await page.goto(`/#/library?paper=${first}`);
  const row = view(page).getByRole('button', { name: /The pile it is in/ });
  await expect(row).toContainText(`${pile.count} papers`);
  await row.click();
  expect(await address(page)).toBe(`#/library?pile=${encodeURIComponent(pile.key).replace(/%20/g, '+')}`);
  await expect(cards(page)).toHaveCount(Math.min(pile.count, 60));
});

test('the document page leads back to where the paper was opened from', async ({ page }) => {
  const { id } = await openNewest(page);
  await view(page).getByRole('link', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await expect(page.locator('.along a.back')).toHaveAttribute('href', '#/library?sort=newest');
  await page.goBack();
  await expect(view(page)).toBeVisible();
  await expect(count(page)).toHaveText(new RegExp('^2 of '));
});

test('a paper that has gone since the list was made is stepped past', async ({ page, expectError }) => {
  const { id } = await openNewest(page);
  const ids = await cards(page).evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
  expectError(404, `/api/documents/${ids[2]}`);
  await page.route(`**/api/documents/${ids[2]}`, (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await page.getByRole('button', { name: 'Next paper' }).click();
  await expect.poll(() => address(page)).toBe(`#/library?sort=newest&paper=${ids[3]}`);
  await page.keyboard.press('ArrowLeft');
  await expect.poll(() => address(page)).toBe(`#/library?sort=newest&paper=${id}`);
});

test('stepping goes on past the papers first loaded', async ({ page }) => {
  const { total } = await get(page, '/api/documents?sort=newest&limit=1');
  await page.goto('/#/library?sort=title');
  await expect(cards(page).first()).toBeVisible();
  await cards(page).nth(59).click();
  await expect(count(page)).toHaveText(`60 of ${total}`);
  await page.getByRole('button', { name: 'Next paper' }).click();
  await expect(count(page)).toHaveText(`61 of ${total}`);
});

test('the last of the list has nowhere further to go', async ({ page }) => {
  const { sender } = await get(page, '/api/facets');
  const few = sender.find((s) => s.count === 2);
  await page.goto(`/#/library?sender=${few.value}`);
  await expect(cards(page)).toHaveCount(2);
  await cards(page).last().click();
  await expect(count(page)).toHaveText('2 of 2');
  await expect(page.getByRole('button', { name: 'Next paper' })).toBeDisabled();
});

test('a link to a paper that is not there says so', async ({ page, expectError }) => {
  expectError(404, '/api/documents/999999');
  await page.goto('/#/library?sort=newest&paper=999999');
  await expect(page.getByRole('heading', { name: 'This paper isn’t here' })).toBeVisible();
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
});

test('the household’s own details are told, and a page that did not load can be asked for again', async ({ page, expectError }) => {
  const { coming } = await get(page, '/api/desk?today=2000-01-01');
  const { document: { id }, name } = coming.find((c) => c.name === 'Appointment');
  let fail = true;
  expectError(500, `/api/documents/${id}/pages/1`);
  await page.route(`**/api/documents/${id}/pages/1?*`, (route) => (fail ? route.fulfill({ status: 500 }) : route.continue()));
  await page.goto(`/#/library?paper=${id}`);
  await expect(page.locator('.l-view-details, .l-view-fee').filter({ hasText: name })).toBeVisible();
  await expect(view(page).getByText('This page didn’t load.')).toBeVisible();
  fail = false;
  await view(page).getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.l-view-paper img')).toBeVisible();
  await expect(view(page).getByText('This page didn’t load.')).toHaveCount(0);
});

test('a paper out of sight as it closes keeps its focus', async ({ page }) => {
  const { card } = await openNewest(page, 0);
  await page.evaluate(() => scrollTo(0, 4000));
  await page.keyboard.press('Escape');
  await expect(view(page)).toHaveCount(0);
  await expect(card).toBeFocused();
});

test('one paper of a pile, the next, its document and back', { tag: '@together' }, async ({ page }) => {
  const { collections } = await get(page, '/api/me');
  const home = collections.find((c) => c.name === 'Household').id;
  const { piles } = await get(page, `/api/piles?collection=${home}`);
  const pile = piles.find((p) => p.name === 'Electricity bill');
  await page.goto('/#/library');
  await page.locator(`[data-key="folder-${home}"]`).click();
  await page.locator(`[data-key="${pile.key}"]`).click();
  const card = cards(page).nth(1);
  await card.click();
  await expect(count(page)).toHaveText(`2 of ${pile.count}`);
  await page.getByRole('button', { name: 'Next paper' }).click();
  await expect(count(page)).toHaveText(`3 of ${pile.count}`);
  const download = page.waitForEvent('download');
  await view(page).getByRole('link', { name: 'Download' }).click();
  await download;
  const opened = await address(page);
  await view(page).getByRole('link', { name: 'Open' }).click();
  await expect(page).toHaveURL(/#\/doc\/\d+/);
  await page.goBack();
  await expect(count(page)).toHaveText(`3 of ${pile.count}`);
  expect(await address(page)).toBe(opened);
  const third = Number(new URLSearchParams(opened.split('?')[1]).get('paper'));
  await page.keyboard.press('Escape');
  await expect(page.locator(`.l-open .l-card[data-id="${third}"]`)).toBeFocused();
});
