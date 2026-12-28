const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings'], ownStandin: true });

async function send(page, standin, method, path, data) {
  const res = await page.request.fetch(path, { method, data, headers: { 'X-Archive': '1', Origin: standin.url } });
  expect(res.ok(), `${method} ${path}: ${res.status()}`).toBe(true);
  return res.status() === 204 ? null : res.json();
}

const all = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;
const byName = async (page, name) => (await all(page)).find((a) => a.name === name);
const names = async (page) => (await all(page)).map((a) => a.name);
const accounts = async (page) => (await (await page.request.get('/api/values/account')).json());

const change = (page, what) => page.locator('[data-change]', { hasText: what });
const said = (page, text) => page.locator('.toasts .msg').filter({ hasText: text });

// Changes made close together are one line: each is opened, so that every change is in the page.
async function openGroups(page) {
  await expect(page.locator('.lately-head')).toBeVisible();
  const shut = page.locator('button.chg-line[aria-expanded="false"]');
  while (await shut.count()) await shut.first().click();
}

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

  await page.goto('/#/activity');
  await openGroups(page);
  const row = change(page, 'Deleted the attribute ‘Sender’');
  await expect(row).toContainText(/\d\d:\d\d · \d+ documents/);
  await noSidewaysScroll(page);
  // What the app knows of the attributes is asked for again.
  const asked = page.waitForRequest('**/api/me');
  await row.getByRole('button', { name: 'Undo' }).click();
  await asked;
  await expect(said(page, 'Brought back the attribute ‘Sender’')).toBeVisible();
  await expect(row).toContainText('Undone');
  expect(await names(page)).toContain('Sender');
  expect(await accounts(page)).toEqual(before);
});

test('a merge of Club into Team is undone here', async ({ page, standin }) => {
  await page.goto('/#/library');
  const [club, team] = [await byName(page, 'Club'), await byName(page, 'Team')];
  await send(page, standin, 'POST', `/api/attributes/${club.key}/merge`, { into: team.key });

  await page.goto('/#/activity');
  await openGroups(page);
  await change(page, 'Merged the attribute ‘Club’ into ‘Team’').getByRole('button', { name: 'Undo' }).click();
  await expect(said(page, 'Took the attribute ‘Club’ out of ‘Team’ again')).toBeVisible();
  expect((await byName(page, 'Club')).documents).toBe(club.documents);
  expect((await byName(page, 'Team')).documents).toBe(team.documents);
});

test('undoing an add that documents carry shows what they lose, and only the red button deletes', async ({ page, standin, expectError }) => {
  await page.goto('/#/library');
  await addWithValue(page, standin);
  await page.goto('/#/activity');
  await openGroups(page);
  const sent = [];
  page.on('request', (r) => { if (r.url().endsWith('/undo')) sent.push(r.postDataJSON()); });
  const undo = change(page, 'Added the attribute ‘Trip’').getByRole('button', { name: 'Undo' });
  const dialog = page.getByRole('dialog', { name: 'Undo and delete?' });

  const refused = () => page.waitForRequest('**/undo').then((r) => expectError(409, new URL(r.url()).pathname));
  let asked = refused();
  await undo.click();
  await asked;
  await expect(dialog).toContainText('1 document will lose its value in it.');
  await expect(dialog).toContainText('Its 1 value goes too');
  await noSidewaysScroll(page);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toHaveCount(0);
  expect(await names(page)).toContain('Trip');

  asked = refused();
  await undo.click();
  await asked;
  await dialog.getByRole('button', { name: 'Delete' }).click();
  await expect(said(page, 'Deleted the attribute ‘Trip’')).toBeVisible();
  await expect(dialog).toHaveCount(0);
  expect(await names(page)).not.toContain('Trip');
  expect(sent).toEqual([{}, {}, { confirm: true }]);
});

test('an undo that is refused says why, and the row stays', async ({ page, standin, expectError }) => {
  await page.goto('/#/library');
  const { key } = await byName(page, 'Club');
  await send(page, standin, 'PATCH', `/api/attributes/${key}`, { name: 'Society' });
  await send(page, standin, 'PATCH', `/api/attributes/${key}`, { name: 'Circle' });
  await page.goto('/#/activity');
  await openGroups(page);
  const row = change(page, 'Renamed the attribute ‘Club’ to ‘Society’');
  const asked = page.waitForRequest('**/undo').then((r) => expectError(409, new URL(r.url()).pathname));
  await row.getByRole('button', { name: 'Undo' }).click();
  await asked;
  await expect(said(page, 'Undo the later change to “Circle” first')).toBeVisible();
  await expect(row.getByRole('button', { name: 'Undo' })).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

const answered = (change) => ({ processing: [], needs_look: [], held: [], warnings: [], rules_need: [], processing_total: 0, needs_look_total: 0,
  lately: { entries: [{ at: change.at, change }], more: false, changes: true } });

test('a change on no document says no count', async ({ page }) => {
  const change = { id: 'c1', at: '2026-01-05T12:00:00Z', what: 'Turned off ‘Due’', documents: 0, who: 'Sam' };
  await page.route('**/api/activity**', (route) => route.fulfill({ json: answered(change) }));
  await page.goto('/#/activity');
  await expect(page.locator('[data-change] .s')).toHaveText(/^Sam · \d\d:\d\d$/);
});

test('an undo answered after leaving Activity is still said, and the attributes are read again', async ({ page }) => {
  const change = { id: 'p1', at: '2026-01-05T12:00:00Z', what: 'Deleted the attribute ‘Sender’', documents: 0, undo: '/api/changes/p1/undo' };
  await page.route('**/api/activity**', (route) => route.fulfill({ json: answered(change) }));
  let answer;
  const held = new Promise((done) => { answer = done; });
  await page.route('**/api/changes/p1/undo', async (route) => {
    await held;
    await route.fulfill({ json: { message: 'Brought back the attribute ‘Sender’' } });
  });
  await page.goto('/#/activity');
  const asked = page.waitForRequest('**/api/changes/p1/undo');
  await page.getByRole('button', { name: 'Undo' }).click();
  await asked;
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.list-card')).toHaveCount(0);
  const read = page.waitForRequest((r) => new URL(r.url()).pathname === '/api/me');
  answer();
  await read;
  await expect(said(page, 'Brought back the attribute ‘Sender’')).toBeVisible();
});

test('five rules changed one after another are one line, each with its own Undo, which the line then counts', async ({ page, standin }) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const { lately } = await (await page.request.get('/api/activity')).json();
  const earlier = new Set(lately.entries.flatMap((e) => (e.change ? [e.change.id] : [])));
  const { attributes } = await (await page.request.get('/api/attributes')).json();
  let changed = 0;
  for (const a of attributes) {
    if (changed === 5) break;
    const res = await page.request.patch(`/api/attributes/${a.key}`, { headers, data: { rule: `The ${a.name} the paper prints.` } });
    if (res.ok()) changed++;
  }
  expect(changed).toBe(5);
  // The stand-in made changes of its own a moment ago, which would fold in with these.
  await page.route('**/api/activity**', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    json.lately.entries = json.lately.entries.filter((e) => !earlier.has(e.change?.id));
    await route.fulfill({ response, json });
  });
  await page.goto('/#/activity');
  const line = page.locator('button.chg-line');
  await expect(line.locator('.what')).toHaveText('Changed the rules of 5 attributes');
  await expect(line).toContainText('Show 5');
  await line.click();
  const second = page.locator('.chg-row').nth(1);
  await second.getByRole('button', { name: 'Undo' }).click();
  await expect(second).toContainText('Undone');
  await expect(second.locator('[data-act="undo"]')).toBeFocused();
  await expect(line).toContainText('1 undone');
  await expect(line.locator('.what')).toHaveText('Changed the rules of 5 attributes');
  await expect(line).toHaveAttribute('aria-expanded', 'true');
  await expect(page.locator('.chg-row').getByRole('button', { name: 'Undo' })).toHaveCount(4);
});
