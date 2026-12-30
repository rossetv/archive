// What Claude changed, as Activity tells it, and the lines of Lately as more of them arrive.
const { test, expect } = require('./support/fixtures');
const { connectClaude } = require('./support/claude');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, ready } = require('./support/helpers');

const openList = (page) => page.goto('/#/activity/lately');

// What others did before on a shared Archive would be told on the same line.
test.describe('on an Archive of its own', () => {
  test.use({ ownStandin: true });

  test('what Claude did in a few minutes is one line, whose sheet shows each paper before and after and takes one back', async ({ page, standin }) => {
    const [kept, trashed] = [await addDocument(page, standin), await addDocument(page, standin)];
    const claude = await connectClaude(page);
    // A name is shown as written, whatever it holds.
    const name = `<b>Acme</b> ${kept.id}`;
    await claude('bulk_edit', { ids: [kept.id], op: 'set_sender', value: { name } });
    await claude('move_to_trash', { id: trashed.id });

    await openList(page);
    const line = page.locator('.of-lately .dk-note', { hasText: `Claude moved ‘${trashed.title}’ to Trash, and 1 more change` });
    // Several are taken back where what each did can be read first.
    await expect(line.getByRole('button')).toHaveText(['See changes']);
    const see = line.getByRole('button', { name: 'See what changed' });
    await ready(page);
    // By the keyboard: WebKit on a Mac gives a button pressed with the mouse no focus to go back to.
    await see.press('Enter');
    const sheet = page.locator('.dk-linesheet');
    const rows = sheet.locator('.dk-changes>li');
    await expect(rows).toHaveCount(2);
    await expect(rows.first().getByRole('link', { name: trashed.title })).toHaveAttribute('href', `#/doc/${trashed.id}`);
    await expect(rows.first()).toContainText(/Folder.*Trash/);
    await expect(rows.nth(1).getByRole('link', { name: kept.title })).toBeVisible();
    await expect(rows.nth(1)).toContainText(name);
    await expect(sheet.locator('.dk-why')).toContainText('Claude');
    await noSidewaysScroll(page);
    await page.keyboard.press('Escape');
    await expect(see).toBeFocused();

    await see.click();
    const undo = rows.first().getByRole('button', { name: /^Undo/ });
    await undo.focus();
    await page.keyboard.press('Enter');
    await expect(page.locator('.toasts')).toContainText('Brought back 1 paper from Trash');
    // The sheet stays, and the keyboard goes to what it is about.
    await expect(rows.first()).toContainText('Undone');
    await expect(rows.first().getByRole('button')).toHaveCount(0);
    await expect(sheet.getByRole('heading', { level: 2 })).toBeFocused();
    expect((await (await page.request.get(`/api/documents/${trashed.id}`)).json()).in_trash).toBeFalsy();
    await page.keyboard.press('Escape');
    // The line speaks of what still stands.
    await expect(page.locator('.of-lately .dk-note', { hasText: `Claude changed the sender of ‘${kept.title}’` })).toContainText('1 undone');
  });

  test('a change made again meanwhile stops the Undo of both, and then says what stays and takes back the rest', async ({ page, standin, expectError }) => {
    const [first, second] = [await addDocument(page, standin), await addDocument(page, standin)];
    const claude = await connectClaude(page);
    await claude('bulk_edit', { ids: [first.id], op: 'set_sender', value: { name: 'Initrode' } });
    await claude('bulk_edit', { ids: [second.id], op: 'set_sender', value: { name: 'Umbrella' } });
    const sender = async (doc) => (await (await page.request.get(`/api/documents/${doc.id}`)).json()).sender?.name;

    await openList(page);
    await ready(page);
    const note = page.locator('.of-lately .dk-note', { hasText: 'Claude changed the sender of 2 papers' });
    await note.getByRole('button', { name: 'See what changed' }).click();
    const sheet = page.locator('.dk-linesheet');
    const both = sheet.getByRole('button', { name: 'Undo: Claude changed the sender of 2 papers', exact: true });
    await expect(both).toHaveText('Undo both');
    const headers = { 'X-Archive': '1', Origin: standin.url };
    const patched = await page.request.patch(`/api/documents/${first.id}`, { headers, data: { sender: { name: 'By hand' } } });
    expect(patched.ok(), await patched.text()).toBe(true);
    const refused = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/undo'))
      .then((r) => expectError(409, new URL(r.url()).pathname));
    await both.click();
    await refused;
    await expect(page.locator('.toasts .msg', { hasText: 'Something changed meanwhile' })).toBeVisible();
    expect(await sender(second)).toBe('Umbrella');

    // The line is read again, and offers what can still go.
    const stays = sheet.locator('.dk-changes>li', { hasText: first.title });
    await expect(stays).toContainText('Changed again later');
    await expect(stays.getByRole('button')).toHaveCount(0);
    await expect(sheet.locator('.dk-does')).toContainText(/1 of the 2\..*stays: changed again later\./);
    await expect(both).toHaveText('Undo 1 of 2');
    await both.click();
    await expect(sheet).toHaveCount(0);
    // Nothing of it stands any more: one went back, and the other was changed again.
    await expect(note).toContainText('Undone');
    expect([await sender(first), await sender(second)]).toEqual(['By hand', expect.not.stringContaining('Umbrella')]);
  });

  test('a reader without a folder is told only of the papers they see, and that there may be more', async ({ page, standin }) => {
    const { documents } = await (await page.request.get('/api/documents?limit=100')).json();
    const { groups } = await (await page.request.get('/api/groups')).json();
    const theirs = new Set(groups.find((g) => g.name === 'Members').collections.map((c) => c.id));
    const folder = (d) => d.collection?.id ?? d.collection;
    const seen = documents.filter((d) => theirs.has(folder(d))).slice(0, 3);
    const hidden = documents.filter((d) => !theirs.has(folder(d))).slice(0, 2);
    expect([seen.length, hidden.length]).toEqual([3, 2]);
    const claude = await connectClaude(page);
    // Two changes in one line, each with a paper kept from the reader: one on two of theirs, one on a single paper.
    for (const [papers, kept] of [[seen.slice(0, 2), hidden[0]], [seen.slice(2), hidden[1]]]) {
      await claude('bulk_edit', { ids: [...papers, kept].map((d) => d.id), op: 'set_sender', value: { name: 'Initrode' } });
    }

    await page.context().addCookies([{ name: '__Host-archive', value: standin.info.sam.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    await openList(page);
    // The count says what they see.
    const line = page.locator('.of-lately .dk-note', { hasText: 'Claude set the sender of 3 papers to ‘Initrode’' });
    await ready(page);
    // The sheet comes once the server has judged each change of the line, which on a busy machine outlasts an expect.
    const read = page.waitForResponse((r) => /\/api\/changes\/[^/]+\/[^/]+$/.test(new URL(r.url()).pathname));
    await line.getByRole('button', { name: 'See what changed' }).click();
    await read;
    const sheet = page.locator('.dk-linesheet');
    await expect(sheet.locator('.changes li')).toHaveCount(3);
    for (const doc of seen) await expect(sheet.getByRole('link', { name: doc.title, exact: true }).first()).toBeVisible();
    await expect(sheet.getByText('There may be more in collections you can’t see.')).toHaveCount(2);
    for (const doc of hidden) await expect(page.locator('.dk')).not.toContainText(doc.title);
  });
});

const answer = (entries) => ({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [], came: [], changed: [], new: false,
  processing_total: 0, needs_look_total: 0, lately: { entries, more: false, changes: true } } });

// One line of Claude's among twenty-one newer documents and twenty older ones. A change that joins it takes it up
// past all but seven of the newer ones. Answers what arrives, and what an undo that brings a document back just
// under the line does.
async function lineAmongDocuments(page) {
  const at = (hour, n) => `2026-01-05T${hour}:${String(59 - n).padStart(2, '0')}:00Z`;
  const line = { id: 'c0', first: 'c0', at: at('12', 1), from: at('12', 1), what: 'Claude set the sender of ‘Water bill’ to ‘Acme’', tally: '', documents: 1,
    claude: true, trash: false, changes: 1, taken_back: 0, undone: false, see: false, undo: '/api/bulk/c0/undo' };
  const changed = { at: line.at, line };
  const filed = (id, when) => ({ at: when, document: { id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: when } });
  const entries = [
    ...Array.from({ length: 21 }, (_, n) => filed(100 + n, at('13', n))),
    changed,
    ...Array.from({ length: 20 }, (_, n) => filed(200 + n, at('11', n))),
  ];
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/activity**', (route) => route.fulfill(answer(entries)));
  await openList(page);
  const note = page.locator('.of-lately .dk-days [data-k="n-c0"]');
  await expect(note).toBeVisible();
  const undone = () => {
    Object.assign(line, { undo: '', undone: true, taken_back: 1 });
    entries.splice(entries.indexOf(changed) + 1, 0, filed(999, '2026-01-05T12:00:00Z'));
  };
  const arrive = async () => {
    entries.splice(entries.indexOf(changed), 1);
    changed.at = line.at = '2026-01-05T12:59:00Z';
    Object.assign(line, { id: 'c1', what: 'Claude set the sender of 2 papers to ‘Acme’', changes: 2, see: true, undo: '' });
    entries.splice(7, 0, changed);
    await page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
    await expect(note).toContainText('2 papers');
  };
  return { note, arrive, undone };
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

test('a line being read is followed when a new change joins it and moves it', async ({ page }) => {
  const { note, arrive } = await lineAmongDocuments(page);
  await bringTo(note, 0.5);
  const before = await middle(note);
  await arrive();
  expect(Math.abs(await middle(note) - before)).toBeLessThan(2);
});

for (const [where, id] of [['above', 110], ['below', 214]]) {
  test(`someone reading documents ${where} a line that moves is not carried off with it`, async ({ page }) => {
    const { arrive } = await lineAmongDocuments(page);
    await bringTo(page.locator(`.dk-doc[data-k="doc-${id}"]`), 0.55);
    const held = page.locator(`.dk-doc[data-k="${await read(page)}"]`);
    const before = await middle(held);
    await arrive();
    expect(Math.abs(await middle(held) - before)).toBeLessThan(2);
  });
}

test('a change’s note stays where its Undo was pressed, though a document comes back below it', async ({ page }) => {
  const { note, undone } = await lineAmongDocuments(page);
  await page.route('**/api/bulk/*/undo', async (route) => {
    undone();
    await route.fulfill({ json: { count: 1 } });
  });
  await bringTo(note, 0.4);
  const before = await middle(note);
  await ready(page);
  await note.getByRole('button', { name: /^Undo/ }).click();
  await expect(page.locator('.dk-doc[data-k="doc-999"]')).toBeAttached();
  expect(Math.abs(await middle(note) - before)).toBeLessThan(2);
});
