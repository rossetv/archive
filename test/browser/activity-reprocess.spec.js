const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, ready } = require('./support/helpers');

// gpt-6-luna has a known price, and a run changes values, so each test has a stand-in of its own.
test.use({ standinFlags: ['-attributes', 'settings', '-model', 'gpt-6-luna'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const NAMES = ['Invoice number', 'Account number'];

// Calls the API as the administrator, whoever the page is signed in as.
async function asAdmin(playwright, standin, fn) {
  const api = await playwright.request.newContext({
    baseURL: standin.url,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.alex.session}`, 'X-Archive': '1', Origin: new URL(standin.url).origin },
  });
  const call = async (method, path, data) => {
    const res = await api.fetch(path, { method, data });
    expect(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`).toBe(true);
    return res.status() === 204 ? null : res.json();
  };
  try {
    return await fn(call);
  } finally {
    await api.dispose();
  }
}

// Changes made close together are one line: each is opened, so that every change is in the page.
async function openGroups(page) {
  await expect(page.locator('.lately-head')).toBeVisible();
  const shut = page.locator('button.chg-line[aria-expanded="false"]');
  while (await shut.count()) await shut.first().click();
}

// One press that fills two new attributes on the documents already filed; answers once both runs are over.
async function press(call) {
  const keys = [];
  for (const name of NAMES) keys.push((await call('POST', '/api/attributes', { name, kind: 'id', rule: `The ${name} the document prints.` })).key);
  const subjects = keys.map((key) => ({ key, way: 'fill' }));
  const { agreed } = await call('POST', '/api/reprocess/estimate', { subjects });
  await call('POST', '/api/reprocess', { subjects, agreed });
  await expect.poll(async () => (await call('GET', '/api/reprocess')).runs.map((r) => r.state), { timeout: 30_000 }).toEqual(['ended', 'ended']);
  const [run] = (await call('GET', '/api/reprocess')).runs;
  const { documents } = await call('GET', `/api/reprocess/${run.id}/changes?limit=200`);
  return { keys, documents };
}

const filled = async (call, keys) => (await call('GET', '/api/attributes')).attributes.filter((a) => keys.includes(a.key)).map((a) => a.documents);
const change = (page, text) => page.locator('.of-lately [data-change]', { hasText: text });
const row = (page) => change(page, `Filled in ${NAMES[0]} and ${NAMES[1]}`);
const toast = (page, text) => page.locator('.toasts .msg').filter({ hasText: text });
const openList = (page) => page.goto('/#/activity/lately');

// The keyboard is on what names a change, not on a button that would take one back.
const expectOnATitle = (page) => expect.poll(() => page.evaluate(() => document.activeElement.matches('[data-change] .what'))).toBe(true);

test('the runs of one press are one row, which lists every change and has one Undo', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { keys, documents } = await press(call);
    await openList(page);
    await openGroups(page);
    await expect(change(page, 'Filled in')).toHaveCount(1);
    await expect(row(page)).toContainText(`${documents.length} papers`);
    await expect(row(page).getByRole('button', { name: 'Undo' })).toHaveCount(1);
    await noSidewaysScroll(page);

    const see = row(page).getByRole('button', { name: 'See what changed' });
    await see.focus();
    await page.keyboard.press('Enter');
    const dialog = page.getByRole('dialog', { name: /changed$/ });
    await expect(dialog.locator('.changes li')).toHaveCount(documents.length);
    for (const name of NAMES) await expect(dialog.locator('.changes li').filter({ hasText: new RegExp(`${name}\\s*was Nothing`) }).first()).toBeAttached();
    // The dialog's own stylesheet came with it.
    await expect(dialog.locator('.changes')).toHaveCSS('list-style-type', 'none');
    await page.keyboard.press('Escape');
    await expect(see).toBeFocused();

    await see.click();
    await page.getByRole('dialog').getByRole('button', { name: 'Undo all' }).click();
    await expect(row(page)).toContainText('Undone');
    await expect(row(page).getByRole('button', { name: 'Undo' })).toHaveCount(0);
    await expect(row(page).getByRole('button', { name: 'See what changed' })).toBeVisible();
    expect(await filled(call, keys)).toEqual([0, 0]);
  });
});

test('the row’s Undo leaves a value changed since, and says so', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { keys, documents } = await press(call);
    const both = documents.find((d) => d.changes.length === 2);
    await call('PATCH', `/api/documents/${both.id}`, { attributes: { [keys[0]]: { id: 'BY-HAND-1' } } });
    await openList(page);
    await openGroups(page);
    await ready(page);
    await row(page).getByRole('button', { name: 'Undo' }).click();
    // The document put back in part is counted and named, and both are true of it.
    await expect(toast(page, `Put back ${documents.length} documents. 1 has a later change, which stays`)).toBeVisible();
    await expect(row(page)).toContainText('Undone');
    expect((await filled(call, keys)).sort()).toEqual([0, 1]);
  });
});

test('somebody with limited sight is told only of what they see, and nothing untrue of the rest', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { keys, documents } = await press(call);
    const { users } = await call('GET', '/api/users');
    const sam = users.find((u) => u.email.startsWith('sam'));
    // Three of the documents the run filled go where Sam can't see them.
    const { groups, collections } = await call('GET', '/api/groups');
    const theirs = groups.filter((g) => sam.groups.some((s) => s.id === g.id)).flatMap((g) => g.collections.map((c) => c.id));
    const elsewhere = collections.find((c) => !theirs.includes(c.id));
    for (const doc of documents.slice(0, 3)) await call('PATCH', `/api/documents/${doc.id}`, { collection: elsewhere.id });
    const group = await call('POST', '/api/groups', { name: 'Sam settles', perms: ['view', 'manage_settings'], all_collections: false, collection_ids: theirs });
    await call('PATCH', `/api/users/${sam.id}`, { name: sam.name, group_ids: [group.id], version: sam.version });

    await page.context().addCookies([{ name: '__Host-archive', value: standin.info.sam.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    const mine = (await (await page.request.get('/api/activity')).json()).lately.entries.find((e) => e.change?.run).change;
    expect(mine.documents).toBeGreaterThan(0);
    expect(mine.documents).toBeLessThan(documents.length);
    await openList(page);
    await openGroups(page);
    await expect(row(page)).toContainText(mine.documents === 1 ? 'Filled in' : `${mine.documents} papers`);
    await row(page).getByRole('button', { name: 'See what changed' }).click();
    const dialog = page.getByRole('dialog', { name: /changed$/ });
    await expect(dialog.locator('.changes li')).toHaveCount(mine.documents);
    await expect(dialog).toContainText('There may be more in collections you can’t see.');
    const seen = (await (await page.request.get(`/api/reprocess/${mine.run}/changes?limit=200`)).json()).documents;
    await page.keyboard.press('Escape');

    // All that they see is changed by hand, so only documents they can't see are put back.
    for (const [n, doc] of seen.entries()) {
      await call('PATCH', `/api/documents/${doc.id}`, { attributes: Object.fromEntries(keys.map((key) => [key, { id: `BY-HAND-${n}` }])) });
    }
    await ready(page);
    await row(page).getByRole('button', { name: 'Undo' }).click();
    await expect(toast(page, 'Nothing you can see was put back')).toBeVisible();
    expect(await filled(call, keys)).toEqual([seen.length, seen.length]);
  });
});

test('a closed row leaves the rules page only: the attribute and Activity still offer to carry on', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { key } = await call('POST', '/api/attributes', { name: NAMES[0], kind: 'id', rule: `The ${NAMES[0]} the document prints.` });
    const subjects = [{ key, way: 'fill' }];
    const { agreed } = await call('POST', '/api/reprocess/estimate', { subjects });
    await standin.control('/ai', { batch: 'hold' });
    const { runs: [run] } = await call('POST', '/api/reprocess', { subjects, agreed });
    await call('POST', `/api/reprocess/${run.id}/stop`);
    const stopped = page.locator('.job').filter({ hasText: `Stopped: ${NAMES[0]}` });

    await page.goto('/#/settings/rules');
    await stopped.getByRole('button', { name: /^Close/ }).click();
    await expect(stopped).toHaveCount(0);
    await page.goto(`/#/settings/attributes/${key}`);
    await expect(stopped.getByRole('button', { name: /^Carry on · / })).toBeVisible();
    await expect(stopped.getByRole('button', { name: /^Close/ })).toHaveCount(0);

    // It changed nothing, and is still in Activity, where it can be taken up.
    await openList(page);
    await openGroups(page);
    const line = change(page, `Stopped filling in ${NAMES[0]}`);
    await expect(line.getByRole('button', { name: 'See what changed' })).toHaveCount(0);
    await noSidewaysScroll(page);
    await standin.control('/ai', { batch: 'go' });
    const carry = line.getByRole('button', { name: /^Carry on · (about|less than) / });
    await ready(page);
    await carry.focus();
    await page.keyboard.press('Enter');
    // Its row is gone while it has changed nothing, so where it went is said, and the keyboard keeps a place.
    const told = toast(page, 'Carrying on. Follow it in Filing');
    await expect(told.getByRole('link', { name: 'Filing' })).toHaveAttribute('href', '#/settings/rules');
    await expectOnATitle(page);
    await page.keyboard.press('Enter');
    await expect.poll(async () => (await call('GET', '/api/reprocess')).runs[0].state, { timeout: 30_000 }).toBe('ended');
    await expect.poll(() => filled(call, [key])).not.toEqual([0]);

  });
});

test('each document that changed is a link to it, and Back returns', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { documents } = await press(call);
    await openList(page);
    await openGroups(page);
    const see = row(page).getByRole('button', { name: 'See what changed' });
    await see.evaluate((el) => el.closest('.dk-days').scrollBy(0, el.getBoundingClientRect().top - innerHeight * 0.3));
    const stood = await see.evaluate((el) => el.getBoundingClientRect().top);
    await see.click();
    const link = page.getByRole('dialog').getByRole('link', { name: documents[0].title, exact: true }).first();
    await link.click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${documents[0].id}$`));
    await expect(page.locator('.sheet-layer')).toHaveCount(0);
    // Going back before the document is drawn can leave its page on screen.
    await expect(page.getByRole('heading', { name: documents[0].title }).first()).toBeVisible();
    await page.goBack();
    await expect.poll(async () => Math.abs(await see.evaluate((el) => el.getBoundingClientRect().top) - stood)).toBeLessThan(2);
    await expect(page.locator('.sheet-layer')).toHaveCount(0);
  });
});

for (const [what, answer] of [['takes the press', null], ['refuses it', { status: 409, json: { error: 'nothing' } }]]) {
  test(`after “Try those again” the keyboard is on no other change’s button, where the server ${what}`, async ({ page, standin, playwright, expectError }) => {
    await asAdmin(playwright, standin, async (call) => {
      const { key } = await call('POST', '/api/attributes', { name: NAMES[0], kind: 'id', rule: `The ${NAMES[0]} the document prints.` });
      const subjects = [{ key, way: 'fill' }];
      const { agreed } = await call('POST', '/api/reprocess/estimate', { subjects });
      await standin.control('/ai', { batch: 'hold' });
      const { runs: [run] } = await call('POST', '/api/reprocess', { subjects, agreed });
      await call('POST', `/api/reprocess/${run.id}/stop`);
      // The stand-in ends no run unanswered in good time, so the stopped one is listed as one to try again.
      await page.route('**/api/activity**', async (route) => {
        const res = await route.fetch();
        await route.fulfill({ response: res, body: (await res.text()).replaceAll('"do":"carry_on"', '"do":"retry"') });
      });
      await openList(page);
      await openGroups(page);
      // The change next to the run’s, whose Undo would delete the attribute.
      await expect(change(page, `Added the attribute ‘${NAMES[0]}’`).getByRole('button', { name: 'Undo' })).toBeVisible();
      const again = page.getByRole('button', { name: /^Try those again/ });
      // A refused press leaves the row and its button, or finds them gone.
      if (answer) expectError(409, `/api/reprocess/${run.id}/retry`);
      await page.route('**/api/reprocess/*/retry', (route) => (answer ? route.fulfill(answer) : route.continue({ url: route.request().url().replace(/retry$/, 'carry-on') })));
      await ready(page);
      await again.focus();
      await page.keyboard.press('Enter');
      if (answer) {
        await expect(page.locator('.toasts .toast.bad')).toBeVisible();
        await expect(again).toBeFocused();
      } else {
        await expect(toast(page, 'Trying those again')).toBeVisible();
        await expectOnATitle(page);
        await page.keyboard.press('Enter');
        await expect(page.locator('.sheet-layer')).toHaveCount(0);
        expect((await call('GET', '/api/attributes')).attributes.some((a) => a.key === key)).toBe(true);
      }
    });
  });
}

test('an undo from Activity by somebody with limited sight says that more may be back than they see', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    await press(call);
    await page.route('**/api/reprocess/*/undo', (r) => r.fulfill({ json: { count: 46, unseen: true, skipped: [] } }));
    await openList(page);
    await openGroups(page);
    await ready(page);
    await row(page).getByRole('button', { name: 'Undo' }).click();
    await expect(toast(page, 'Put back 46 documents, and any in collections you can’t see')).toBeVisible();
  });
});

test('a group closed by hand says that a run in it is stopped, or got no answer', async ({ page }) => {
  const at = '2026-01-05T12:00:00Z';
  const made = (id, more) => ({ at, change: { id, at, what: `Filled in ${id}`, documents: 1, who: 'Sam', maker: 1, ...more } });
  const again = (id, what) => ({ run: id, again: [{ id, do: what, name: NAMES[0], rest: '$0.10', known: true }] });
  const entries = [made('r1', again(1, 'carry_on')), made('r2', again(2, 'retry')), made('p1')];
  await page.route('**/api/activity**', (route) => route.fulfill({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [], came: [], changed: [],
    processing_total: 0, needs_look_total: 0, lately: { entries, more: false, changes: true } } }));
  await openList(page);
  const line = page.locator('button.chg-line');
  // Open by itself, where the rows inside say it.
  await expect(line).toHaveAttribute('aria-expanded', 'true');
  await expect(line).not.toContainText('Stopped');
  await line.click();
  await expect(line).toHaveAttribute('aria-expanded', 'false');
  await expect(page.locator('.of-lately .dk-pack .dk-by')).toContainText('Stopped, Some got no answer');
});

const answer = (entries, more = false) => ({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [], came: [], changed: [], processing_total: 0, needs_look_total: 0,
  lately: { entries, more, changes: true } } });

test('every button of a run in an opened group is within its row, and can be pressed', async ({ page }) => {
  const at = '2026-01-05T12:00:00Z';
  const run = (id, what, again) => ({ at, change: { id, at, what, documents: 46, who: 'Sam', maker: 1, run: 1, undo: `/api/reprocess/1/undo`,
    again: again.map(([n, how, name]) => ({ run: n, id: n, do: how, name, rest: '$0.02', known: true })) } });
  const entries = [run('r1', 'Filled in Meter number', [[1, 'carry_on', 'Meter number']]),
    run('r2', 'Filled in Invoice number and Account number', [[2, 'retry', NAMES[0]], [3, 'retry', NAMES[1]]])];
  await page.route('**/api/activity**', (route) => route.fulfill(answer(entries)));
  await openList(page);
  const rows = page.locator('.chg-row');
  await expect(rows).toHaveCount(2);
  await noSidewaysScroll(page);
  const outside = await rows.evaluateAll((all) => all.flatMap((row) => [...row.querySelectorAll('button')]
    .filter((b) => b.getBoundingClientRect().right > row.getBoundingClientRect().right + 1).map((b) => b.textContent)));
  expect(outside).toEqual([]);
  for (const row of await rows.all()) await row.getByRole('button', { name: 'Undo' }).click({ trial: true });
});

test('Show older goes on for as long as there is something older', async ({ page }) => {
  const at = '2026-01-05T12:00:00Z';
  // One line holds them all, so a long list costs the page little.
  const entries = Array.from({ length: 1000 }, (_, n) => ({ at, change: { id: `c${n}`, at, what: `Set sender on ${n}`, documents: 1, claude: true } }));
  await page.route('**/api/activity**', (route) => route.fulfill(answer(entries, true)));
  await openList(page);
  const older = page.getByRole('button', { name: 'Show older' });
  // More than the line already holds is asked for, so that pressing brings something.
  const asked = page.waitForRequest((r) => new URL(r.url()).searchParams.get('count') === '1030');
  await older.click();
  await asked;
  await expect(older).toBeEnabled();
});

test('a list read again says how far back it goes, so that nothing shown drops off its end', async ({ page }) => {
  const entries = Array.from({ length: 30 }, (_, n) => {
    const at = `2026-01-05T12:00:${String(59 - n).padStart(2, '0')}Z`;
    return { at, change: { id: `c${n}`, at, what: `Set sender on ${n}`, documents: 1, claude: true } };
  });
  await page.route('**/api/activity**', (route) => route.fulfill(answer(entries, true)));
  const read = () => page.waitForRequest('**/api/activity**').then((r) => Object.fromEntries(new URL(r.url()).searchParams));
  let asked = read();
  await openList(page);
  expect(await asked).toEqual({});
  await expect(page.locator('button.chg-line')).toBeVisible();
  asked = read();
  await page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
  expect(await asked).toEqual({ from: entries.at(-1).at });
  // Another list has its own end.
  asked = read();
  await page.getByRole('button', { name: 'Changes', exact: true }).click();
  expect(await asked).toEqual({ show: 'changes' });
});
