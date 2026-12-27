const { test, expect } = require('./support/fixtures');
const { connectClaude } = require('./support/claude');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

test('what Claude changed is listed on Activity, and Undo takes it back', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  const claude = await connectClaude(page);
  // A name is shown as written, whatever it holds.
  const name = `<b>Acme</b> ${id}`;
  await claude('bulk_edit', { ids: [id], op: 'set_sender', value: { name } });
  await claude('move_to_trash', { id });

  await page.goto('/#/activity');
  const list = (name) => page.locator('section', { has: page.getByRole('heading', { name }) });
  const section = list('Changed by Claude');
  const trashed = section.locator('.li', { hasText: `Moved ‘${title}’ to Trash` });
  await expect(list('Details edited by Claude').locator('.li', { hasText: `Set sender to ‘${name}’` })).toBeVisible();
  await noSidewaysScroll(page);
  await trashed.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toasts')).toContainText('Brought back 1 document from Trash');
  await expect(trashed).toContainText('Undone');
  await expect(trashed.getByRole('button')).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});

test('older changes are a page away, and the newer ones come back', async ({ page }) => {
  const change = (what) => ({ id: what, at: '2026-01-05T12:00:00Z', what, documents: 1 });
  await page.route('**/api/activity*', (route) => {
    const older = new URL(route.request().url()).searchParams.get('edits') === '1';
    return route.fulfill({ json: { processing: [], needs_look: [], recent: [], held: [], warnings: [], rules_need: [], processing_total: 0, needs_look_total: 0,
      claude_edits: { rows: [change(older ? 'An older edit' : 'A newer edit')], more: !older } } });
  });
  await page.goto('/#/activity');
  await page.getByRole('button', { name: 'Older' }).click();
  await expect(page.getByText('An older edit')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Older' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Newer' }).click();
  await expect(page.getByText('A newer edit')).toBeVisible();
});
