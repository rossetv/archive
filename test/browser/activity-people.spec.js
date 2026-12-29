const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, ready } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings'], ownStandin: true });

const openList = (page) => page.goto('/#/activity/lately');

async function send(page, standin, method, path, data) {
  const res = await page.request.fetch(path, { method, data, headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(res.ok(), `${method} ${path}: ${res.status()}`).toBe(true);
  return res.status() === 204 ? null : res.json();
}

const all = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;
const byName = async (page, name) => (await all(page)).find((a) => a.name === name);
const names = async (page) => (await all(page)).map((a) => a.name);
const accounts = async (page) => (await (await page.request.get('/api/values/account')).json());

const said = (page, text) => page.locator('.toasts .msg').filter({ hasText: text });
const sheet = (page) => page.locator('.dk-linesheet');
const things = (page, what) => sheet(page).locator('.dk-changes>li', { hasText: what });

// The line of the attributes the stand-in added, which a test's own settings join.
const ADDED = /Added \d+ attributes/;

// What the stand-in changed a moment ago is in one line with what a test changes, so each is found in the sheet.
async function seeLine(page, what) {
  await page.locator('.of-lately .dk-note', { hasText: what }).getByRole('button', { name: 'See what changed' }).click();
  await expect(sheet(page)).toBeVisible();
}

// The stand-in merged a sender a while ago, which is in one line with a delete or merge made within ten minutes of
// it. The Undo of the one is then at the end of its row, and else at the foot; it is called the same.
const undoOf = (page, what) => sheet(page).getByRole('button', { name: `Undo: ${what}`, exact: true });

async function addWithValue(page, standin) {
  const { key } = await send(page, standin, 'POST', '/api/attributes', { name: 'Trip', kind: 'one', rule: 'The holiday the document is part of.' });
  const { documents } = await (await page.request.get('/api/documents')).json();
  await send(page, standin, 'PATCH', `/api/documents/${documents[0].id}`, { attributes: { [key]: { ref: { name: 'Lisbon' } } } });
  return key;
}

test('a deleted Sender is undone here, and the senders and the accounts’ names are back', async ({ page, standin }) => {
  await page.goto('/#/library');
  const before = await accounts(page);
  expect(JSON.stringify(before)).toContain('"of":');
  const { key } = await byName(page, 'Sender');
  await send(page, standin, 'DELETE', `/api/attributes/${key}?confirm=1`);
  expect(await names(page)).not.toContain('Sender');

  await openList(page);
  await ready(page);
  await seeLine(page, 'Deleted the attribute ‘Sender’');
  await noSidewaysScroll(page);
  // What the app knows of the attributes is asked for again.
  const asked = page.waitForRequest('**/api/me');
  await undoOf(page, 'Deleted the attribute ‘Sender’').click();
  await asked;
  await expect(said(page, 'Brought back the attribute ‘Sender’')).toBeVisible();
  await expect(page.locator('.of-lately .dk-note', { hasText: 'Deleted the attribute ‘Sender’' })).toContainText(/undone/i);
  expect(await names(page)).toContain('Sender');
  expect(await accounts(page)).toEqual(before);
});

test('a merge of Club into Team is undone here', async ({ page, standin }) => {
  await page.goto('/#/library');
  const [club, team] = [await byName(page, 'Club'), await byName(page, 'Team')];
  await send(page, standin, 'POST', `/api/attributes/${club.key}/merge`, { into: team.key });

  await openList(page);
  await ready(page);
  await seeLine(page, 'Merged the attribute ‘Club’ into ‘Team’');
  await undoOf(page, 'Merged the attribute ‘Club’ into ‘Team’').click();
  await expect(said(page, 'Took the attribute ‘Club’ out of ‘Team’ again')).toBeVisible();
  expect((await byName(page, 'Club')).documents).toBe(club.documents);
  expect((await byName(page, 'Team')).documents).toBe(team.documents);
});

test('undoing an add that documents carry shows what they lose, and only the red button deletes', async ({ page, standin, expectError }) => {
  await page.goto('/#/library');
  await addWithValue(page, standin);
  await openList(page);
  const sent = [];
  page.on('request', (r) => { if (r.url().endsWith('/undo')) sent.push(r.postDataJSON()); });
  const undo = things(page, 'Added the attribute ‘Trip’').getByRole('button', { name: /^Undo/ });
  const dialog = page.getByRole('dialog', { name: 'Undo and delete?' });

  const refused = () => page.waitForRequest('**/undo').then((r) => expectError(409, new URL(r.url()).pathname));
  await ready(page);
  await seeLine(page, ADDED);
  let asked = refused();
  await undo.click();
  await asked;
  await expect(dialog).toContainText('1 document will lose its value in it.');
  await expect(dialog).toContainText('Its 1 value goes too');
  await noSidewaysScroll(page);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toHaveCount(0);
  expect(await names(page)).toContain('Trip');

  // The question took the sheet's place.
  await seeLine(page, ADDED);
  asked = refused();
  await undo.click();
  await asked;
  await dialog.getByRole('button', { name: 'Delete' }).click();
  await expect(said(page, 'Deleted the attribute ‘Trip’')).toBeVisible();
  await expect(dialog).toHaveCount(0);
  expect(await names(page)).not.toContain('Trip');
  expect(sent).toEqual([{}, {}, { confirm: true }]);
});

test('the Undo of a whole line asks before it deletes, and only then writes anything', async ({ page, standin, expectError }) => {
  await page.goto('/#/library');
  await addWithValue(page, standin);
  const { key } = await byName(page, 'Club');
  await send(page, standin, 'PATCH', `/api/attributes/${key}`, { name: 'Society' });
  await openList(page);
  await ready(page);
  await seeLine(page, ADDED);
  const all = sheet(page).locator('.dk-linefoot .undo-all');
  const dialog = page.getByRole('dialog', { name: 'Undo and delete?' });
  const press = async () => {
    const asked = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/undo'))
      .then((r) => expectError(409, new URL(r.url()).pathname));
    await all.click();
    await asked;
  };

  await press();
  await expect(dialog).toContainText('Added the attribute ‘Trip’');
  await expect(dialog).toContainText(/changes? (is|are) taken back too/);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toHaveCount(0);
  expect(await names(page)).toEqual(expect.arrayContaining(['Trip', 'Society']));

  await seeLine(page, ADDED);
  await press();
  await dialog.getByRole('button', { name: 'Delete, and undo the rest' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.locator('.of-lately .dk-note', { hasText: ADDED })).toContainText(/undone/i);
  const after = await names(page);
  expect(after).not.toContain('Trip');
  expect(after).not.toContain('Society');
});

test('an undo refused because something changed meanwhile says why, and the sheet is read anew', async ({ page, standin, expectError }) => {
  await page.goto('/#/library');
  const { key } = await byName(page, 'Club');
  await send(page, standin, 'PATCH', `/api/attributes/${key}`, { name: 'Society' });
  await openList(page);
  await ready(page);
  await seeLine(page, ADDED);
  const row = things(page, 'Renamed the attribute ‘Club’');
  await send(page, standin, 'PATCH', `/api/attributes/${key}`, { name: 'Circle' });
  const asked = page.waitForRequest('**/undo').then((r) => expectError(409, new URL(r.url()).pathname));
  await row.getByRole('button', { name: /^Undo/ }).click();
  await asked;
  await expect(said(page, 'Circle')).toBeVisible();
  // The line is read as it stood, and says why this can no longer go.
  await expect(row).toContainText('Changed again later');
  await expect(row.getByRole('button')).toHaveCount(0);
  expect(await names(page)).toContain('Circle');
});

// A line of one change, as the server sends it.
const oneLine = (more) => ({ id: 'c1', first: 'c1', at: '2026-01-05T12:00:00Z', from: '2026-01-05T12:00:00Z', what: 'Turned off ‘Due’', tally: '', documents: 0,
  claude: false, trash: false, changes: 1, taken_back: 0, undone: false, see: false, undo: '', ...more });
const answered = (line) => ({ processing: [], needs_look: [], held: [], warnings: [], rules_need: [], came: [], changed: [], processing_total: 0, needs_look_total: 0,
  lately: { entries: [{ at: line.at, line }], more: false, changes: true } });

test('a change on no document says no count', async ({ page }) => {
  await page.route('**/api/activity**', (route) => route.fulfill({ json: answered(oneLine({ who: 'Sam' })) }));
  await openList(page);
  await expect(page.locator('.of-lately [data-change] .dk-by > span:last-child')).toHaveText(/^Sam\s*\d\d:\d\d$/);
});

test('the sheet of one deleted thing says how many papers carried it', async ({ page }) => {
  const line = oneLine({ what: 'Deleted the attribute ‘Due’', who: 'Sam', documents: 3, see: true });
  await page.route('**/api/activity**', (route) => route.fulfill({ json: answered(line) }));
  await page.route('**/api/changes/c1/c1', (route) => route.fulfill({ json: { ...line, undo: null, stays: 'Older than 30 days',
    changes: [{ id: 'c1', what: line.what, tally: '3 papers' }] } }));
  await openList(page);
  await ready(page);
  await seeLine(page, line.what);
  await expect(sheet(page).locator('.dk-why')).toContainText('Sam · 3 papers · ');
});

test('an undo answered after leaving Activity is still said, and the attributes are read again', async ({ page }) => {
  const change = oneLine({ id: 'p1', first: 'p1', what: 'Deleted the attribute ‘Sender’', undo: '/api/changes/p1/undo' });
  await page.route('**/api/activity**', (route) => route.fulfill({ json: answered(change) }));
  let answer;
  const held = new Promise((done) => { answer = done; });
  await page.route('**/api/changes/p1/undo', async (route) => {
    await held;
    await route.fulfill({ json: { message: 'Brought back the attribute ‘Sender’' } });
  });
  await openList(page);
  const undo = page.getByRole('button', { name: 'Undo' });
  await expect(undo).toBeVisible();
  const asked = page.waitForRequest('**/api/changes/p1/undo');
  await ready(page);
  await undo.click();
  await asked;
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.dk')).toHaveCount(0);
  const read = page.waitForRequest((r) => new URL(r.url()).pathname === '/api/me');
  answer();
  await read;
  await expect(said(page, 'Brought back the attribute ‘Sender’')).toBeVisible();
});

test('five rules changed one after another are one line, each shown before and after with its own Undo, which the line then counts', async ({ page, standin }) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const { attributes } = await (await page.request.get('/api/attributes')).json();
  let changed = 0;
  for (const a of attributes) {
    if (changed === 5) break;
    const res = await page.request.patch(`/api/attributes/${a.key}`, { headers, data: { rule: `The ${a.name} the paper prints.` } });
    if (res.ok()) changed++;
  }
  expect(changed).toBe(5);
  await openList(page);
  await ready(page);
  const note = page.locator('.of-lately .dk-note', { hasText: 'more change' });
  await note.getByRole('button', { name: 'See what changed' }).click();
  const rules = sheet(page).locator('.dk-changes>li:has(.dk-two)');
  await expect(rules).toHaveCount(5);
  await expect(rules.first().locator('.dk-two')).toContainText(/Before.*Now.*the paper prints/s);
  await noSidewaysScroll(page);
  await rules.nth(1).getByRole('button', { name: /^Undo/ }).click();
  await expect(rules.nth(1)).toContainText('Undone');
  await expect(rules.getByRole('button', { name: /^Undo:/ })).toHaveCount(4);
  await page.keyboard.press('Escape');
  await expect(note).toContainText('1 undone');
});
