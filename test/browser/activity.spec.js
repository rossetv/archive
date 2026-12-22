const { test, expect } = require('./support/fixtures');
const { addDocument, newPDF, filed } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

test('a recently added document opens from Activity', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  await noSidewaysScroll(page);
  await page.getByRole('link', { name: title }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('a document the AI refused is in the pile, and Retry all files it, leaving a doubted one', async ({ page, standin }) => {
  const file = newPDF(standin);
  let id;
  await standin.control('/ai', { mode: 'error400' });
  try {
    const added = await page.request.post('/api/documents', { headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: file } });
    id = (await added.json()).results[0].document_id;
    expect((await filed(page, id)).status).toBe('needs');
  } finally {
    await standin.control('/ai', { mode: 'ok' });
  }

  await page.goto('/#/activity');
  const asked = page.waitForRequest('**/api/bulk');
  await page.getByRole('button', { name: 'Retry all' }).click();
  // The seeded document waits on a doubt, which reading again would pay to ask about twice.
  expect((await asked).postDataJSON()).toEqual({ op: 'rerun', what: 'retry', ids: [id] });
  await expect(page.locator('.toasts')).toContainText('Trying 1 document again');
  await expect(page.getByRole('button', { name: 'Retry all' })).toHaveCount(0);
  expect((await filed(page, id)).status).toBe('ready');
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('sees the pile, is offered nothing that changes it and is not counted as owing it', async ({ page }) => {
    // The made-up document has no file to picture.
    await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/activity', async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      await route.fulfill({ response, json: { ...json, needs_look: [{ id: 1, title: 'Letter', file: 'a.pdf', status: 'needs', cause: 'failed', can_retry: true }], needs_look_total: 1, retry_ids: [1] } });
    });
    await page.goto('/#/activity');
    await expect(page.getByRole('button', { name: 'Show in the Library' })).toBeVisible();
    await expect(page.getByRole('button', { name: /^Review|Retry all/ })).toHaveCount(0);
    await expect(page.getByRole('navigation').getByLabel(/waiting/)).toHaveCount(0);
  });
});
