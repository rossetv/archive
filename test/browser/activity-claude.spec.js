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
  const section = page.locator('section', { has: page.getByRole('heading', { name: 'Changed by Claude' }) });
  const trashed = section.locator('.li', { hasText: `Moved ‘${title}’ to Trash` });
  await expect(section.locator('.li', { hasText: `Set sender to ‘${name}’` })).toBeVisible();
  await noSidewaysScroll(page);
  await trashed.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toasts')).toContainText('Brought back 1 document from Trash');
  await expect(trashed).toContainText('Undone');
  await expect(trashed.getByRole('button')).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});
