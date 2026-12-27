const { test, expect } = require('./support/fixtures');
const { connectClaude } = require('./support/claude');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

// Changes made close together are one line: each is opened, so that every change is in the page.
async function openGroups(page) {
  await expect(page.locator('.lately-head')).toBeVisible();
  const shut = page.locator('button.chg-line[aria-expanded="false"]');
  while (await shut.count()) await shut.first().click();
}

test('what Claude changed is listed on Activity, and Undo takes it back', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  const claude = await connectClaude(page);
  // A name is shown as written, whatever it holds.
  const name = `<b>Acme</b> ${id}`;
  await claude('bulk_edit', { ids: [id], op: 'set_sender', value: { name } });
  await claude('move_to_trash', { id });

  await page.goto('/#/activity');
  await openGroups(page);
  const trashed = page.locator('[data-change]', { hasText: `Moved ‘${title}’ to Trash` });
  await expect(page.locator('[data-change]', { hasText: `Set sender to ‘${name}’` })).toBeVisible();
  await noSidewaysScroll(page);
  await trashed.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toasts')).toContainText('Brought back 1 document from Trash');
  await expect(trashed).toContainText('Undone');
  await expect(trashed.getByRole('button')).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});
