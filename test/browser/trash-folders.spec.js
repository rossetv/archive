const { test, expect } = require('./support/fixtures');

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
