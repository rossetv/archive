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
    await expect(page.getByText('With your words')).toBeVisible();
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

test('a picture flying to its place in the grid takes no press meant for another card', async ({ page }) => {
  await expect(entry).toBeVisible();
  await expect(page.locator('#results .entry .thumb.has-image').nth(1)).toBeVisible();
  // Each flight is stopped as it starts, so that none can land before it is looked at.
  await page.evaluate(() => {
    const { animate } = Element.prototype;
    window.flights = [];
    Element.prototype.animate = function held(...args) {
      const flight = animate.apply(this, args);
      if (this.matches('.cards .thumb')) {
        flight.pause();
        window.flights.push(flight);
      }
      return flight;
    };
  });
  await page.getByRole('button', { name: 'Grid' }).click();
  await page.waitForFunction(() => window.flights.length > 1);
  const { flying, stolen } = await page.evaluate(() => {
    const { flights } = window;
    const seen = new Set();
    for (let part = 1; part < 100; part++) {
      for (const a of flights) {
        a.currentTime = a.effect.getTiming().duration * part / 100;
      }
      for (const card of document.querySelectorAll('.cards .entry')) {
        const box = card.getBoundingClientRect();
        const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 3)?.closest('.entry');
        if (hit && hit !== card) seen.add(card.dataset.id);
      }
    }
    return { flying: flights.length, stolen: seen.size };
  });
  expect(flying).toBeGreaterThan(1);
  expect(stolen).toBe(0);
});
