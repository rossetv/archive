const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// gpt-6-luna has a known price, and a run changes values, so each test has a stand-in of its own.
test.use({ standinFlags: ['-attributes', 'settings', '-model', 'gpt-6-luna'], ownStandin: true });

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
const list = (page) => page.locator('section', { has: page.getByRole('heading', { name: 'Changed in Settings' }) });
const row = (page) => list(page).locator('.li', { hasText: `Filled in ${NAMES[0]} and ${NAMES[1]}` });
const toast = (page, text) => page.locator('.toasts .msg').filter({ hasText: text });

// The keyboard is on what names a change, not on a button that would take one back.
const expectOnATitle = (page) => expect.poll(() => page.evaluate(() => document.activeElement.matches('.li.changed .t'))).toBe(true);

test('the runs of one press are one row, which lists every change and has one Undo', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { keys, documents } = await press(call);
    await page.goto('/#/activity');
    await expect(list(page).locator('.li', { hasText: 'Filled in' })).toHaveCount(1);
    await expect(row(page)).toContainText(`${documents.length} documents`);
    await expect(row(page).getByRole('button', { name: 'Undo' })).toHaveCount(1);
    await noSidewaysScroll(page);

    const see = row(page).getByRole('button', { name: 'See what changed' });
    await see.focus();
    await page.keyboard.press('Enter');
    const dialog = page.getByRole('dialog', { name: /changed$/ });
    await expect(dialog.locator('.changes li')).toHaveCount(documents.length);
    for (const name of NAMES) await expect(dialog.locator('.changes li').filter({ hasText: `${name}: was empty` }).first()).toBeAttached();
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
    await page.goto('/#/activity');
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
    const mine = (await (await page.request.get('/api/activity')).json()).people.rows.find((r) => r.run);
    expect(mine.documents).toBeGreaterThan(0);
    expect(mine.documents).toBeLessThan(documents.length);
    await page.goto('/#/activity');
    await expect(row(page)).toContainText(mine.documents === 1 ? '1 document ·' : `${mine.documents} documents ·`);
    await row(page).getByRole('button', { name: 'See what changed' }).click();
    const dialog = page.getByRole('dialog');
    await expect(dialog.locator('.changes li')).toHaveCount(mine.documents);
    await expect(dialog).toContainText('There may be more in collections you can’t see.');
    const seen = (await (await page.request.get(`/api/reprocess/${mine.run}/changes?limit=200`)).json()).documents;
    await page.keyboard.press('Escape');

    // All that they see is changed by hand, so only documents they can't see are put back.
    for (const [n, doc] of seen.entries()) {
      await call('PATCH', `/api/documents/${doc.id}`, { attributes: Object.fromEntries(keys.map((key) => [key, { id: `BY-HAND-${n}` }])) });
    }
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
    await page.goto('/#/activity');
    const line = list(page).locator('.li', { hasText: `Filled in ${NAMES[0]}` });
    await expect(line).toContainText('Stopped');
    await expect(line.getByRole('button', { name: 'See what changed' })).toHaveCount(0);
    await noSidewaysScroll(page);
    await standin.control('/ai', { batch: 'go' });
    const carry = line.getByRole('button', { name: /^Carry on · (about|less than) / });
    await carry.focus();
    await page.keyboard.press('Enter');
    // Its row is gone while it has changed nothing, so where it went is said, and the keyboard keeps a place.
    const told = toast(page, 'Carrying on. Follow it in Classification rules');
    await expect(told.getByRole('link', { name: 'Classification rules' })).toHaveAttribute('href', '#/settings/rules');
    await expectOnATitle(page);
    await page.keyboard.press('Enter');
    await expect.poll(async () => (await call('GET', '/api/reprocess')).runs[0].state, { timeout: 30_000 }).toBe('ended');
    await expect.poll(() => filled(call, [key])).not.toEqual([0]);

  });
});

test('each document that changed is a link to it, and Back returns', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    const { documents } = await press(call);
    await page.goto('/#/activity');
    await row(page).getByRole('button', { name: 'See what changed' }).click();
    const link = page.getByRole('dialog').getByRole('link', { name: documents[0].title, exact: true }).first();
    await link.click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${documents[0].id}$`));
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await page.goBack();
    await expect(row(page)).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(0);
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
      await page.route('**/api/activity', async (route) => {
        const res = await route.fetch();
        await route.fulfill({ response: res, body: (await res.text()).replace('"do":"carry_on"', '"do":"retry"') });
      });
      await page.goto('/#/activity');
      // The change next to the run’s, whose Undo would delete the attribute.
      await expect(list(page).locator('.li', { hasText: 'Added the attribute' }).getByRole('button', { name: 'Undo' })).toBeVisible();
      const again = list(page).getByRole('button', { name: /^Try those again/ });
      // A refused press leaves the row and its button, or finds them gone.
      if (answer) expectError(409, `/api/reprocess/${run.id}/retry`);
      await page.route('**/api/reprocess/*/retry', (route) => (answer ? route.fulfill(answer) : route.continue({ url: route.request().url().replace(/retry$/, 'carry-on') })));
      await again.focus();
      await page.keyboard.press('Enter');
      if (answer) {
        await expect(page.locator('.toasts .toast.bad')).toBeVisible();
        await expect(again).toBeFocused();
      } else {
        await expect(toast(page, 'Trying those again')).toBeVisible();
        await expectOnATitle(page);
        await page.keyboard.press('Enter');
        await expect(page.getByRole('dialog')).toHaveCount(0);
        expect((await call('GET', '/api/attributes')).attributes.some((a) => a.key === key)).toBe(true);
      }
    });
  });
}

test('an undo from Activity by somebody with limited sight says that more may be back than they see', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    await press(call);
    await page.route('**/api/reprocess/*/undo', (r) => r.fulfill({ json: { count: 46, unseen: true, skipped: [] } }));
    await page.goto('/#/activity');
    await row(page).getByRole('button', { name: 'Undo' }).click();
    await expect(toast(page, 'Put back 46 documents, and any in collections you can’t see')).toBeVisible();
  });
});

test('where to follow a run that goes on is said for long enough to reach it, and then no more', async ({ page, standin, playwright }) => {
  await asAdmin(playwright, standin, async (call) => {
    await press(call);
    await page.clock.install();
    // The stand-in leaves no run to be taken up without waiting, so the row is given the button.
    await page.route('**/api/activity', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      body.people.rows.find((r) => r.run).again = [{ id: 1, do: 'carry_on', name: NAMES[0], rest: '', known: true }];
      await route.fulfill({ response: res, json: body });
    });
    await page.route('**/api/reprocess/1/carry-on', (r) => r.fulfill({ json: {} }));
    await page.goto('/#/activity');
    await row(page).getByRole('button', { name: 'Carry on' }).click();
    const told = page.locator('.toasts .toast').filter({ hasText: 'Carrying on. Follow it in' });
    const link = told.getByRole('link', { name: 'Classification rules' });
    await expect(link).toBeVisible();
    // Longer than a message with nothing to reach stays.
    await page.clock.fastForward('00:05');
    await link.focus();
    await page.clock.fastForward('00:30');
    await expect(link).toBeFocused();
    await link.blur();
    await page.mouse.move(0, 0);
    await page.clock.fastForward('00:08');
    await expect(told).toHaveCount(0);
  });
});
