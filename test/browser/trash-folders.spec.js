const { test, expect } = require('./support/fixtures');
const { trashAs, pressPutBack } = require('./support/trash');

test.use({ standinFlags: ['-household', '-trash', '11'] });

// One card as the page would draw it, whatever it is handed.
const card = (page, f) => page.evaluate(async (folder) => {
  const { folderCard } = await window.appModule('trash/folders.js');
  const el = folderCard(folder, { press: () => {} });
  return {
    pressed: el.getAttribute('aria-pressed'), name: el.getAttribute('aria-label'), words: el.textContent,
    pages: el.querySelectorAll('.art-page').length, coloured: Boolean(el.querySelector('[class*="art-c"]:not(.art-cover)')),
    all: el.outerHTML,
  };
}, f);

test('a folder card says its name and count, and nothing of a collection the reader may not see', async ({ page }) => {
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { level: 1 }).first()).toBeVisible();

  expect(await card(page, { id: 2, name: 'Car', count: 17, papers: [{ id: 1 }] })).toMatchObject({ name: 'Car, 17 papers', pressed: 'false', pages: 1, coloured: true });
  expect(await card(page, { id: 2, name: 'Car', count: 0, papers: [] })).toMatchObject({ name: 'Car, Empty' });
  expect(await card(page, { id: 2, name: 'Car', count: null, papers: [] })).toMatchObject({ name: 'Car', words: 'Car' });

  const hidden = await card(page, { id: 0, name: 'Money', count: 987, papers: [{ id: 1 }] });
  expect(hidden).toMatchObject({ name: 'Another collection', words: 'Another collection', pressed: null, pages: 0, coloured: false });
  expect(hidden.all).not.toMatch(/Money|987|<img/);
});

const row = (page) => page.locator('.td-folds > .td-fold');
const names = (page) => row(page).evaluateAll((els) => els.map((el) => el.getAttribute('aria-label')));
// Each folder the signed-in person may see, with the number of documents filed there that they see.
const mine = async (page) => {
  const me = await (await page.request.get('/api/me')).json();
  const facets = await (await page.request.get('/api/facets')).json();
  const count = new Map(facets.collection.map((v) => [Number(v.value), v.count]));
  return [...me.collections].sort((a, b) => a.id - b.id).map((c) => {
    const n = count.get(c.id) || 0;
    return `${c.name}, ${n ? `${n} ${n === 1 ? 'paper' : 'papers'}` : 'Empty'}`;
  });
};

test.describe('putting one back', () => {
  test.use({ ownStandin: true });

  test('its folder counts one more paper', async ({ page }) => {
    await page.goto('/#/trash');
    const car = page.getByRole('button', { name: /^Car, / });
    const count = async () => Number((await car.getAttribute('aria-label')).match(/\d+/)[0]);
    await expect(car).toHaveAttribute('aria-label', /^Car, \d+ papers?$/);
    const before = await count();
    await pressPutBack(page.getByRole('button', { name: 'Put back Car service receipt Jan 2023' }));
    await expect.poll(count).toBe(before + 1);
  });
});

test.describe('as somebody who sees one collection', () => {
  test.use({ user: 'robin' });

  test('the row has that folder and its count, and no other', async ({ page }) => {
    // Robin may only look, which opens no Trash: the page is told otherwise and given an empty one. The folders and
    // their counts stay the server's own.
    await page.route('**/api/me', async (route) => {
      const response = await route.fetch();
      const me = await response.json();
      await route.fulfill({ response, json: { ...me, perms: [...me.perms, 'restore'] } });
    });
    await page.route('**/api/trash', (route) => route.fulfill({ json: { documents: [], total: 0, waiting: 0, seen: '' } }));
    await page.goto('/#/trash');
    const expected = await mine(page);
    expect(expected).toHaveLength(1);
    await expect.poll(() => names(page)).toEqual(expected);
  });
});

test('pressing a folder keeps what came from it, and pressing it again shows all', async ({ page }) => {
  await page.goto('/#/trash');
  const car = page.getByRole('button', { name: /^Car, / });
  await car.click();
  await expect(car).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.td-n')).toHaveText(/ of 11 papers$/);
  await car.click();
  await expect(car).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('.td-n')).toHaveText('11 papers');
});

test('a folder pressed with the keyboard keeps the focus when what it says arrives after', async ({ page, expectError }) => {
  expectError(500, '/api/facets');
  let asked = 0;
  await page.route('**/api/facets', (route) => (asked++ ? route.continue() : route.fulfill({ status: 500, json: { error: 'no' } })));
  // Says when the page has read the refusal and done what follows from it.
  await page.addInitScript(() => {
    const real = window.fetch;
    window.fetch = async (...args) => {
      const res = await real(...args);
      if (!res.ok && String(args[0]).includes('/api/facets')) {
        const read = res.json.bind(res);
        res.json = () => read().finally(() => setTimeout(() => { window.refused = true; }));
      }
      return res;
    };
  });
  await page.goto('/#/trash');
  // A press while the counts are still on their way would wait for those, which fail, and read none again.
  await page.waitForFunction(() => window.refused);
  await page.getByRole('button', { name: 'Car', exact: true }).press('Enter');
  const car = page.getByRole('button', { name: /^Car, \d+ papers?$/ });
  await expect(car).toHaveAttribute('aria-pressed', 'true');
  await expect(car).toBeFocused();
});

test('a folder whose count cannot be read stands without one', async ({ page, expectError }) => {
  expectError(500, '/api/facets');
  await page.route('**/api/facets', (route) => route.fulfill({ status: 500, json: { error: 'no' } }));
  await page.goto('/#/trash');
  await expect(page.getByRole('button', { name: 'Car', exact: true })).toBeVisible();
  await expect(row(page).getByText(/papers?$|^Empty$/)).toHaveCount(0);
});

test('a paper from a collection the reader cannot see stands behind one grey folder that says nothing of it', async ({ page }) => {
  await trashAs(page, 'hidden-folder');
  await page.goto('/#/trash');
  const hidden = row(page).last();
  await expect(hidden).toHaveAttribute('aria-label', 'Another collection');
  await expect(hidden).toHaveText('Another collection');
  await expect(hidden).toHaveJSProperty('tagName', 'DIV');
  await expect(row(page)).toHaveCount(6);
});

test('with more folders than fit, the rest are in a menu that narrows the page', async ({ page }) => {
  await trashAs(page, 'many-folders');
  await page.goto('/#/trash');
  await expect(row(page)).toHaveCount(5);
  const all = page.getByRole('button', { name: 'All folders' });
  await expect(all).toHaveText('+5All folders');
  await all.click();
  await expect(page.getByRole('menuitem')).toHaveCount(9);
  await expect(page.getByRole('menuitem', { name: /^Guarantees/ })).toHaveText('Guarantees1 here');
  await page.getByRole('menuitem', { name: /^Guarantees/ }).click();
  await expect(page.locator('.td-n')).toHaveText('1 of 11 papers');
  await expect(all.locator('.art-bigfold')).toHaveClass(/art-open/);
});

test('the one folder of a household is a picture and not a button', async ({ page }) => {
  await trashAs(page, 'one-folder');
  await page.goto('/#/trash');
  await expect(page.getByRole('img', { name: /^Household, / })).toBeVisible();
  await expect(page.locator('.td-folds button')).toHaveCount(0);
});
