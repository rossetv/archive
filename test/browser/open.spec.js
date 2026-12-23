// Getting from the Library to a document, by every door.
const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

let doc;
let entry;

test.beforeEach(async ({ page }) => {
  [doc] = (await (await page.request.get('/api/documents?limit=1')).json()).documents;
  entry = page.locator('#results').getByRole('link', { name: doc.title, exact: true }).first();
  await page.goto('/#/library');
});

const views = {
  list: async () => {},
  grid: async (page) => page.getByRole('button', { name: 'Grid' }).click(),
  'search results': async (page) => {
    await (await searchBox(page)).fill(doc.title);
    await expect(page.getByText('Best matches')).toBeVisible();
  },
};

for (const [view, show] of Object.entries(views)) {
  test(`a document opens from the ${view} by click`, async ({ page, isMobile }) => {
    await show(page);
    // On a wide window one click only shows the preview.
    await (isMobile ? entry.click() : entry.dblclick());
    await expect(page).toHaveURL(new RegExp(`#/doc/${doc.id}(\\?|$)`));
    await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(doc.title);
  });

  test(`a document opens from the ${view} by Enter`, async ({ page }) => {
    await show(page);
    await entry.press('Enter');
    await expect(page).toHaveURL(new RegExp(`#/doc/${doc.id}(\\?|$)`));
    await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(doc.title);
  });
}
