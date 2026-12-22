const { test, expect } = require('./support/fixtures');

const bar = (page) => page.getByRole('toolbar', { name: 'Document' });
const next = (page) => bar(page).getByRole('button', { name: 'Next document' });
const onDocument = (page, id) => expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));

const seeded = async (page) => (await (await page.request.get('/api/documents?limit=60')).json()).documents.map((d) => d.id);

test('stepping takes the place of the address, so Back returns to the list', async ({ page }) => {
  await page.goto('/#/library');
  await page.locator('#results .entry').nth(1).press('Enter');
  await expect(next(page)).toBeVisible();
  const opened = page.url();
  const entries = await page.evaluate(() => history.length);
  await next(page).click();
  await expect(page).not.toHaveURL(opened);
  expect(await page.evaluate(() => history.length)).toBe(entries);
  await page.goBack();
  await expect(page).toHaveURL(/#\/library$/);
});

test('a change that was not saved is asked about once before stepping', async ({ page, expectError }) => {
  const [first, second] = await seeded(page);
  await page.route(`**/api/documents/${first}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500 }) : route.fallback()));
  expectError(500, `/api/documents/${first}`);
  await page.goto('/#/library');
  await page.locator('#results .entry').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 2 }), [first, second]);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, first);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('Keep me');
  await note.blur();
  await expect(page.getByText('Not saved', { exact: true })).toBeVisible();

  const answers = ['dismiss', 'accept'];
  let asked = 0;
  page.on('dialog', (dialog) => dialog[answers[asked++] || 'dismiss']());
  await next(page).click();
  await expect.poll(() => asked).toBe(1);
  await onDocument(page, first);
  await expect(note).toHaveValue('Keep me');
  await next(page).click();
  await onDocument(page, second);
  expect(asked).toBe(2);
});
