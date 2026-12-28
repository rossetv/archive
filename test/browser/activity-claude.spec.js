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

// Claude's changes, three unless told, a minute apart, with twelve newer documents above them and twenty older ones below. A
// fourth change, arriving, takes the group above the newer documents. Answers what arrives, and what an undo of c0
// that brings a document back just under the group.
async function groupAmongDocuments(page, { rows = 3, open = true } = {}) {
  const at = (hour, n) => `2026-01-05T${hour}:${String(59 - n).padStart(2, '0')}:00Z`;
  const changed = (id, when) => ({ at: when, change: { id, at: when, what: `Set sender on ${id}`, documents: 1, claude: true, undo: `/api/bulk/${id}/undo` } });
  const filed = (id, when) => ({ at: when, document: { id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: when } });
  const entries = [
    ...Array.from({ length: 12 }, (_, n) => filed(100 + n, at('13', n))),
    ...Array.from({ length: rows }, (_, n) => changed(`c${n}`, at('12', n + 1))),
    ...Array.from({ length: 20 }, (_, n) => filed(200 + n, at('11', n))),
  ];
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/activity**', (route) => route.fulfill({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [],
    processing_total: 0, needs_look_total: 0, lately: { entries, more: false, changes: true } } }));
  await page.goto('/#/activity');
  await expect(page.locator('button.chg-line')).toBeVisible();
  if (open) {
    await page.locator('button.chg-line').click();
    await expect(page.locator('.chg-row')).toHaveCount(rows);
  }
  const undone = () => {
    const change = entries.find((e) => e.change?.id === 'c0').change;
    delete change.undo;
    change.undone = true;
    entries.splice(entries.findLastIndex((e) => e.change) + 1, 0, filed('back', '2026-01-05T12:00:00Z'));
  };
  const arrive = async () => {
    entries.unshift(changed('new', '2026-01-05T14:00:00Z'));
    // Within ten minutes of the group's newest, so it joins it; only the order of the answer places it.
    entries[0].at = entries[0].change.at = '2026-01-05T12:59:00Z';
    await page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
    await expect(page.locator('button.chg-line .what')).toHaveText('Claude made 4 changes');
  };
  return { arrive, undone };
}

const top = (locator) => locator.evaluate((el) => el.getBoundingClientRect().top);
// Scrolls so that the element starts that far down the screen, as a share of its height.
const bringTo = (locator, share) => locator.evaluate((el, s) => scrollBy(0, el.getBoundingClientRect().top - innerHeight * s), share);

test('an open group being read is followed when a new change moves it', async ({ page }) => {
  const { arrive } = await groupAmongDocuments(page);
  await bringTo(page.locator('button.chg-line'), 0.4);
  const row = page.locator('.chg-row', { hasText: 'Set sender on c0' });
  const before = await top(row);
  await arrive();
  expect(Math.abs(await top(row) - before)).toBeLessThan(2);
});

for (const [where, id, share] of [['above', 108, 0.5], ['below', 203, 0.5]]) {
  test(`someone reading documents ${where} an open group is not carried off with it`, async ({ page }) => {
    const { arrive } = await groupAmongDocuments(page);
    const read = page.locator('a.entry', { hasText: `Letter ${id}` });
    await bringTo(read, share);
    // Part of the group is in view all the same.
    await expect(page.locator('.chg-row').nth(where === 'above' ? 0 : 2)).toBeInViewport();
    const before = await top(read);
    await arrive();
    expect(Math.abs(await top(read) - before)).toBeLessThan(2);
  });
}

test('a group’s heading stays where it was pressed, to show and to hide', async ({ page }) => {
  await groupAmongDocuments(page, { rows: 8, open: false });
  const head = page.locator('button.chg-line');
  await bringTo(head, 0.2);
  const before = await top(head);
  await head.click();
  await expect(page.locator('.chg-row')).toHaveCount(8);
  expect(Math.abs(await top(head) - before)).toBeLessThan(2);
  await head.click();
  await expect(page.locator('.chg-row')).toHaveCount(0);
  expect(Math.abs(await top(head) - before)).toBeLessThan(2);
});

test('a change’s row stays where its Undo was pressed, though a document comes back below it', async ({ page }) => {
  const { undone } = await groupAmongDocuments(page);
  await page.route('**/api/bulk/*/undo', async (route) => {
    undone();
    await route.fulfill({ json: { count: 1 } });
  });
  const row = page.locator('.chg-row', { hasText: 'Set sender on c0' });
  await bringTo(row, 0.2);
  const before = await top(row);
  await row.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('a.entry', { hasText: 'Letter back' })).toBeAttached();
  expect(Math.abs(await top(row) - before)).toBeLessThan(2);
});

test('Back to Activity finds the group still open, and what was being read where it was', async ({ page }) => {
  await groupAmongDocuments(page);
  const read = page.locator('a.entry', { hasText: 'Letter 203' });
  await bringTo(read, 0.5);
  const before = await top(read);
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.chg-row')).toHaveCount(0);
  await page.goBack();
  await expect(page.locator('.chg-row')).toHaveCount(3);
  await expect.poll(async () => Math.abs(await top(read) - before)).toBeLessThan(2);
});
