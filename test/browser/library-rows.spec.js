const { test, expect } = require('./support/fixtures');

let docs;

test.beforeEach(async ({ page }) => {
  docs = (await (await page.request.get('/api/documents?limit=60')).json()).documents;
  await page.goto('/#/library');
});

const row = (page, id) => page.locator(`#results .entry[data-id="${id}"]`);
const patch = (page, doc) => page.evaluate(async (d) => (await import('/js/library/list.js')).patchRow(d), doc);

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
