const { test, expect } = require('./support/fixtures');
const { connectClaude } = require('./support/claude');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, ready } = require('./support/helpers');

const openList = (page) => page.goto('/#/activity/lately');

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

  await openList(page);
  await openGroups(page);
  const trashed = page.locator('.of-lately [data-change]', { hasText: `Moved ‘${title}’ to Trash` });
  await expect(page.locator('.of-lately [data-change]', { hasText: `Set sender to ‘${name}’` })).toBeVisible();
  await noSidewaysScroll(page);
  await ready(page);
  await trashed.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toasts')).toContainText('Brought back 1 document from Trash');
  await expect(trashed).toContainText('Undone');
  await expect(trashed.getByRole('button')).toHaveCount(0);
  expect((await (await page.request.get(`/api/documents/${id}`)).json()).in_trash).toBeFalsy();
});

const answer = (entries) => ({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [], came: [], changed: [], new: false,
  processing_total: 0, needs_look_total: 0, lately: { entries, more: false, changes: true } } });

test('quick changes by Claude fold where no name is told, and each keeps its own Undo', async ({ page }) => {
  // The server leaves the name out where only one person's Claude has made changes.
  const entries = [3, 2, 1, 0].map((n) => {
    const at = `2026-01-05T12:00:0${n}Z`;
    return { at, change: { id: `c${n}`, at, what: `Set sender to ‘Acme ${n}’`, documents: 1, undo: `/api/bulk/c${n}/undo`, claude: true } };
  });
  await page.route('**/api/activity**', (route) => route.fulfill(answer(entries)));
  await openList(page);
  const pile = page.locator('.of-lately .dk-pack');
  await expect(pile.locator('.what')).toHaveText('Claude made 4 changes');
  // Claude alone, with nobody named beside it.
  await expect(pile.locator('.dk-by')).toHaveText(/^Claude\s*\d\d:\d\d$/);
  await page.locator('button.chg-line').click();
  await expect(page.locator('.chg-row').getByRole('button', { name: 'Undo' })).toHaveCount(4);
});

// Claude's changes, three unless told, a minute apart, with twenty-one newer documents above them and twenty older ones below.
// A fourth change, arriving, takes the group up past all but seven of the newer ones. Answers what arrives, and what an undo of c0
// that brings a document back just under the group.
async function groupAmongDocuments(page, { rows = 3, open = true } = {}) {
  const at = (hour, n) => `2026-01-05T${hour}:${String(59 - n).padStart(2, '0')}:00Z`;
  const changed = (id, when) => ({ at: when, change: { id, at: when, what: `Set sender on ${id}`, documents: 1, claude: true, undo: `/api/bulk/${id}/undo` } });
  const filed = (id, when) => ({ at: when, document: { id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: when } });
  const entries = [
    ...Array.from({ length: 21 }, (_, n) => filed(100 + n, at('13', n))),
    ...Array.from({ length: rows }, (_, n) => changed(`c${n}`, at('12', n + 1))),
    ...Array.from({ length: 20 }, (_, n) => filed(200 + n, at('11', n))),
  ];
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/activity**', (route) => route.fulfill(answer(entries)));
  await openList(page);
  await expect(page.locator('button.chg-line')).toBeVisible();
  if (open) {
    await page.locator('button.chg-line').click();
    await expect(page.locator('.chg-row')).toHaveCount(rows);
  }
  const undone = () => {
    const change = entries.find((e) => e.change?.id === 'c0').change;
    delete change.undo;
    change.undone = true;
    entries.splice(entries.findLastIndex((e) => e.change) + 1, 0, filed(999, '2026-01-05T12:00:00Z'));
  };
  const arrive = async () => {
    // Within ten minutes of the group's newest, so it joins it; only the order of the answer places it.
    entries.splice(7, 0, changed('new', '2026-01-05T12:59:00Z'));
    await page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
    await expect(page.locator('.chg-row')).toHaveCount(4);
  };
  return { arrive, undone };
}

// The middle of a thing, which a note's tilt does not move.
const middle = (locator) => locator.evaluate((el) => { const r = el.getBoundingClientRect(); return r.top + r.height / 2; });
// Scrolls the list so that the element's middle is that far down the screen, as a share of its height.
const bringTo = (locator, share) => locator.evaluate((el, s) => {
  const r = el.getBoundingClientRect();
  el.closest('.dk-days').scrollBy(0, r.top + r.height / 2 - innerHeight * s);
}, share);
// The paper in the middle of the list, which is what is being read.
const read = (page) => page.evaluate(() => {
  const list = document.querySelector('.dk-days').getBoundingClientRect();
  const found = [...document.querySelectorAll('.dk-days .dk-doc')].map((el) => [el, el.getBoundingClientRect()])
    .filter(([, r]) => r.top <= list.top + list.height / 2 && r.bottom >= list.top + list.height / 2);
  return found.sort(([, a], [, b]) => Math.abs(a.x + a.width / 2 - list.x - list.width / 2) - Math.abs(b.x + b.width / 2 - list.x - list.width / 2))[0][0].dataset.k;
});

test('an open group being read is followed when a new change moves it', async ({ page }) => {
  const { arrive } = await groupAmongDocuments(page);
  const row = page.locator('.chg-row', { hasText: 'Set sender on c0' });
  await bringTo(row, 0.5);
  const before = await middle(row);
  await arrive();
  expect(Math.abs(await middle(row) - before)).toBeLessThan(2);
});

for (const [where, id] of [['above', 110], ['below', 214]]) {
  test(`someone reading documents ${where} an open group is not carried off with it`, async ({ page }) => {
    const { arrive } = await groupAmongDocuments(page);
    await bringTo(page.locator(`.dk-doc[data-k="doc-${id}"]`), 0.55);
    const held = page.locator(`.dk-doc[data-k="${await read(page)}"]`);
    const before = await middle(held);
    await arrive();
    expect(Math.abs(await middle(held) - before)).toBeLessThan(2);
  });
}

test('a group’s note stays where it was pressed, to show and to hide', async ({ page }) => {
  await groupAmongDocuments(page, { rows: 8, open: false });
  const pile = page.locator('.of-lately .dk-pack');
  await bringTo(pile, 0.4);
  const before = await middle(pile);
  await page.locator('button.chg-line').click();
  await expect(page.locator('.chg-row')).toHaveCount(8);
  expect(Math.abs(await middle(page.locator('.chg-row').first()) - before)).toBeLessThan(2);
  await page.locator('button.chg-line').click();
  await expect(page.locator('.chg-row')).toHaveCount(0);
  expect(Math.abs(await middle(pile) - before)).toBeLessThan(2);
});

test('the keyboard follows a group as it is spread out and shut', async ({ page }) => {
  await groupAmongDocuments(page, { rows: 12, open: false });
  const fold = page.locator('button.chg-line');
  await fold.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Hide: Claude made 12 changes' })).toBeFocused();
  // Not on to the Undo of a note that has just appeared.
  await page.getByRole('button', { name: 'Show 4 more' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('.chg-row')).toHaveCount(12);
  await expect(fold).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Show 12: Claude made 12 changes' })).toBeFocused();
});

test('a change’s note stays where its Undo was pressed, though a document comes back below it', async ({ page }) => {
  const { undone } = await groupAmongDocuments(page);
  await page.route('**/api/bulk/*/undo', async (route) => {
    undone();
    await route.fulfill({ json: { count: 1 } });
  });
  const row = page.locator('.chg-row', { hasText: 'Set sender on c0' });
  await bringTo(row, 0.4);
  const before = await middle(row);
  await ready(page);
  await row.getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.dk-doc[data-k="doc-999"]')).toBeAttached();
  expect(Math.abs(await middle(row) - before)).toBeLessThan(2);
});

test('Back to Activity finds the group still open, and what was being read where it was', async ({ page }) => {
  await groupAmongDocuments(page);
  await bringTo(page.locator('.dk-doc[data-k="doc-214"]'), 0.5);
  const held = page.locator(`.dk-doc[data-k="${await read(page)}"]`);
  const before = await middle(held);
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.chg-row')).toHaveCount(0);
  await page.goBack();
  await expect(page.locator('.chg-row')).toHaveCount(3);
  await expect.poll(async () => Math.abs(await middle(held) - before)).toBeLessThan(2);
});
