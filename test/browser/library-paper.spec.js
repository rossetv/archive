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
  await expect.poll(() => address(page)).toBe(`#/library?sort=newest&paper=${id}`);
  await expect(view(page).getByRole('link', { name: 'Open' })).toHaveAttribute('href', `#/doc/${id}`);
  await expect(view(page).getByRole('link', { name: 'Download' })).toHaveAttribute('href', `/api/documents/${id}/download`);
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
  await expect(card).toBeFocused();
  await expect.poll(() => address(page)).toBe('#/library?sort=newest');
});

test('a paper opened by the keyboard keeps the focus in the large view', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  const card = cards(page).nth(1);
  await card.focus();
  // The router moves the focus once the address has changed, so that is waited for.
  await page.evaluate(() => { window.moved = new Promise((done) => addEventListener('hashchange', () => setTimeout(done, 200), { once: true })); });
  await page.keyboard.press('Enter');
  await page.evaluate(() => window.moved);
  await expect(page.getByRole('button', { name: 'Close' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(view(page)).toHaveCount(0);
  await expect(card).toBeFocused();
});

test('the words of a large paper can be selected, and a press on them leaves Close alone', async ({ page }) => {
  await openNewest(page);
  await expect(page.getByRole('button', { name: 'Close' })).toBeFocused();
  const when = page.locator('.l-view-when');
  await when.click({ clickCount: 3 });
  expect((await page.evaluate(() => getSelection().toString())).trim()).toBe((await when.innerText()).trim());
  await expect(page.getByRole('button', { name: 'Close' })).not.toBeFocused();
});

test('Next and Previous take the place of the address, and Back closes', async ({ page }) => {
  const { id } = await openNewest(page);
  const ids = await cards(page).evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
  // The paper is a step of its own, taken a moment after the press.
  await expect.poll(() => address(page)).toBe(`#/library?sort=newest&paper=${id}`);
  const entries = await page.evaluate(() => history.length);
  await page.getByRole('button', { name: 'Next paper' }).click();
  await expect(count(page)).toHaveText(new RegExp('^3 of '));
  await expect.poll(() => address(page)).toBe(`#/library?sort=newest&paper=${ids[2]}`);
  await page.keyboard.press('ArrowLeft');
  await expect(count(page)).toHaveText(new RegExp('^2 of '));
  await expect.poll(() => address(page)).toBe(`#/library?sort=newest&paper=${id}`);
  expect(await page.evaluate(() => history.length)).toBe(entries);
  await page.goBack();
  await expect(view(page)).toHaveCount(0);
  await expect.poll(() => address(page)).toBe('#/library?sort=newest');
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
  await expect.poll(() => address(page)).toBe(`#/library?sender=${d.sender.id}`);
  await expect(cards(page)).toHaveCount(Math.min(n, 60));
});

test('a paper reached by its pile says it is in one', async ({ page }) => {
  const [pile] = (await get(page, '/api/piles')).piles;
  const [first] = pile.papers;
  await page.goto(`/#/library?paper=${first}`);
  // Seen as the pile's own name, and heard as a pile.
  const row = view(page).getByRole('button', { name: `${pile.name}, pile of ${pile.count}` });
  await expect(row).toContainText(pile.name);
  await expect(row).toContainText(`${pile.count} papers`);
  await row.click();
  await expect.poll(() => address(page)).toBe(`#/library?pile=${encodeURIComponent(pile.key).replace(/%20/g, '+')}&sort=newest`);
  await expect(cards(page)).toHaveCount(Math.min(pile.count, 60));
});

test('the document page leads back to where the paper was opened from', async ({ page }) => {
  const { id } = await openNewest(page);
  await view(page).getByRole('link', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await expect(page.locator('.along a.back')).toHaveAttribute('href', `#/library?sort=newest&paper=${id}`);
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
  // The next papers are kept back, so that they can neither come in the middle of the press nor before the step.
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(/\/api\/documents\?.*cursor=/, async (route) => { await held; await route.continue(); });
  await page.goto('/#/library?sort=title');
  await expect(cards(page).first()).toBeVisible();
  await cards(page).nth(59).click();
  await expect(count(page)).toHaveText(`60 of ${total}`);
  await page.getByRole('button', { name: 'Next paper' }).click();
  release();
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

test('at either end of the list the keyboard goes to the other arrow', async ({ page }) => {
  const { sender } = await get(page, '/api/facets');
  await page.goto(`/#/library?sender=${sender.find((s) => s.count === 2).value}`);
  await cards(page).first().click();
  const next = page.getByRole('button', { name: 'Next paper' });
  const previous = page.getByRole('button', { name: 'Previous paper' });
  await next.focus();
  await page.keyboard.press('Enter');
  await expect(previous).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(next).toBeFocused();
});

test('a link to a paper that is not there says so', async ({ page, expectError }) => {
  expectError(404, '/api/documents/999999');
  await page.goto('/#/library?sort=newest&paper=999999');
  await expect(page.getByRole('heading', { name: 'This paper isn’t here' })).toBeVisible();
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
});

test('a link to a large paper over a search opens at the page its words are on', async ({ page }) => {
  const { documents: [first] } = await get(page, '/api/documents?q=bill&limit=1');
  await page.route(/\/api\/documents\?/, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const d of json.documents) if (d.id === first.id) d.match = { ...d.match, page: 3 };
    // Late, so that the large view is up before the list is.
    await new Promise((done) => setTimeout(done, 500));
    await route.fulfill({ response, json });
  });
  await page.context().route(`**/api/documents/${first.id}/pages/3?*`, (route) => route.fulfill({ status: 204 }));
  await page.goto(`/#/library?q=bill&paper=${first.id}`);
  await expect(view(page).getByRole('link', { name: 'Open' })).toHaveAttribute('href', `#/doc/${first.id}?page=3&q=bill`);
});

test('the household’s own details are told, and a page that did not load can be asked for again', async ({ page, expectError }) => {
  const { coming } = await get(page, `/api/desk?today=${await page.evaluate(() => new Date().toLocaleDateString('sv'))}`);
  const { document: { id }, name } = coming.find((c) => c.name === 'Appointment');
  let fail = true;
  expectError(500, `/api/documents/${id}/pages/1`);
  await page.route(`**/api/documents/${id}/pages/1?*`, (route) => (fail ? route.fulfill({ status: 500 }) : route.continue()));
  // Over the list: the desk beneath would ask for this page's picture too.
  await page.goto(`/#/library?sort=newest&paper=${id}`);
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

test('one paper of a pile, the next, its document and back', async ({ page }) => {
  const { collections } = await get(page, '/api/me');
  const home = collections.find((c) => c.name === 'Household').id;
  const { piles } = await get(page, `/api/piles?collection=${home}`);
  const pile = piles.find((p) => p.name === 'Electricity bill');
  await page.goto('/#/library');
  await page.locator(`.l-desk [data-key="folder-${home}"]`).click();
  await page.locator(`[data-key="${pile.key}"]`).click();
  const card = cards(page).nth(1);
  await card.click();
  await expect(count(page)).toHaveText(`2 of ${pile.count}`);
  const third = Number(await cards(page).nth(2).getAttribute('data-id'));
  await page.getByRole('button', { name: 'Next paper' }).click();
  await expect(count(page)).toHaveText(`3 of ${pile.count}`);
  const download = page.waitForEvent('download');
  await view(page).getByRole('link', { name: 'Download' }).click();
  await download;
  await expect.poll(() => address(page)).toMatch(new RegExp(`paper=${third}(&|$)`));
  const opened = await address(page);
  await view(page).getByRole('link', { name: 'Open' }).click();
  await expect(page).toHaveURL(/#\/doc\/\d+/);
  await page.goBack();
  await expect(count(page)).toHaveText(`3 of ${pile.count}`);
  await expect.poll(() => address(page)).toBe(opened);
  await page.keyboard.press('Escape');
  await expect(page.locator(`.l-open .l-card[data-id="${third}"]`)).toBeFocused();
});

test('a date of the household’s that has passed is told among the details', async ({ page }) => {
  const { attributes } = await get(page, '/api/me');
  const due = attributes.find((a) => a.builtin === 'due');
  const { documents: [doc, other] } = await get(page, '/api/documents?sort=newest&limit=2');
  const passed = '2020-03-04';
  const answer = (id, change) => page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), ...change } });
  });
  await answer(doc.id, { own: null, attributes: [{ key: due.key, date: passed }] });
  await answer(other.id, { own: { kind: 'date', key: 'expires', date: passed }, attributes: [{ key: 'expires', date: passed }] });
  for (const [id, name] of [[doc.id, due.name], [other.id, 'expires']]) {
    await page.goto(`/#/library?paper=${id}`);
    await expect(page.locator('.l-view-details dt').filter({ hasText: new RegExp(name, 'i') })).toBeVisible();
    await expect(page.locator('.l-view-details dd').filter({ hasText: '4 Mar 2020' })).toBeVisible();
    await expect(page.locator('.l-view-fee small')).toHaveCount(0);
  }
});

test('closing a paper over the desk puts the question that came meanwhile on the desk', async ({ page }) => {
  await page.route('**/js/library/note.js', (route) => route.fulfill({
    contentType: 'text/javascript',
    body: `
      import { redrawDesk } from './desk.js';
      let front = null;
      const box = document.createElement('div');
      box.textContent = 'A question';
      window.ask = (paper) => { front = { paper, place: '1 of 1', behind: [] }; redrawDesk('note'); };
      export const asking = () => front;
      export const awaited = () => !front;
      export const note = () => box;
      export const feed = () => {};
      export const leaving = () => true;
    `,
  }));
  const { documents: [doc] } = await get(page, '/api/documents?sort=oldest&limit=1');
  // By its own address, where closing is no step Back that would draw the desk anyway.
  await page.goto(`/#/library?paper=${doc.id}`);
  await expect(view(page)).toBeVisible();
  await expect(page.locator('.l-desk-paper').first()).toBeAttached();
  await page.evaluate((paper) => window.ask(paper), doc);
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
  await expect(page.locator('.l-desk-note')).toContainText('A question');
});

test.describe('for who may only look', () => {
  test.use({ user: 'robin' });

  test('a large paper that needs a look says so beside its date', async ({ page }) => {
    await page.goto('/#/library?status=needs');
    await cards(page).first().click();
    await expect(page.locator('.l-view-when')).toContainText('· Needs a look');
  });
});

test('once its question is answered the paper on show is read again, the focus kept', async ({ page }) => {
  await page.route('**/js/library/note.js', (route) => route.fulfill({
    contentType: 'text/javascript',
    body: `
      import { answered } from './view.js';
      window.answered = answered;
      export const asking = () => null;
      export const awaited = () => false;
      export const note = () => document.createElement('div');
      export const feed = () => {};
      export const leaving = () => true;
    `,
  }));
  const { id } = await openNewest(page);
  const download = view(page).getByRole('link', { name: 'Download' });
  await download.focus();
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), title: 'Gas certificate' } });
  });
  await page.evaluate(() => window.answered());
  await expect(view(page)).toHaveAccessibleName('Gas certificate');
  await expect(download).toBeFocused();
});
