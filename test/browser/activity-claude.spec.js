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

test('quick changes by Claude fold where no name is told, and each keeps its own Undo', async ({ page }) => {
  // The server leaves the name out where only one person's Claude has made changes.
  const entries = [3, 2, 1, 0].map((n) => {
    const at = `2026-01-05T12:00:0${n}Z`;
    return { at, change: { id: `c${n}`, at, what: `Set sender to ‘Acme ${n}’`, documents: 1, undo: `/api/bulk/c${n}/undo`, claude: true } };
  });
  await page.route('**/api/activity**', (route) => route.fulfill({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [],
    processing_total: 0, needs_look_total: 0, lately: { entries, more: false, changes: true } } }));
  await page.goto('/#/activity');
  const line = page.locator('button.chg-line');
  await expect(line.locator('.what')).toHaveText('Claude made 4 changes');
  // Only the time: there is no name to say.
  await expect(line.locator('span.s')).toHaveText(/^\d\d:\d\d$/);
  await line.click();
  await expect(page.locator('.chg-row').getByRole('button', { name: 'Undo' })).toHaveCount(4);
});
