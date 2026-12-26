const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings'] });

const all = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;
const byName = async (page, name) => (await all(page)).find((a) => a.name === name);

async function open(page, name) {
  await page.goto('/#/library');
  const { key } = await byName(page, name);
  await page.goto(`/#/settings/attributes/${key}`);
  await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
  return key;
}

async function fromMenu(page, name, item) {
  await page.getByRole('button', { name: `Actions for ${name}`, exact: true }).click();
  await page.getByRole('menuitem', { name: item }).click();
}

const said = (page, text) => page.locator('.toasts .msg').filter({ hasText: text });
const unsaved = (page) => page.getByRole('region', { name: 'Unsaved changes' });
const summary = (page) => page.locator('.attr-more summary');
const row = (page, name) => page.locator('.tax tbody tr').filter({ hasText: name });
// An account's row, by one of its IDs: two accounts may share a sender's name.
const account = (page, id) => row(page, id);

test.describe('reading', () => {
  test('each kind of attribute shows its rule, its settings and the values it keeps', async ({ page }) => {
    await open(page, 'Team');
    await expect(page.locator('.attr-head .sub')).toHaveText(/^One name from a list · on \d+ documents$/);
    await expect(page.getByRole('button', { name: 'Could be better' })).toBeVisible();
    await expect(summary(page)).toHaveText('Only in Sam’s school · left empty when unsure');
    await expect(page.locator('.attr-values .ttl')).toHaveText('Names');
    await expect(page.getByRole('cell', { name: 'Under-12s', exact: true })).toBeVisible();
    await summary(page).click();
    await expect(page.getByRole('switch', { name: 'Show on rows' })).toBeVisible();
    await noSidewaysScroll(page);

    await open(page, 'Sender');
    await expect(page.getByText('This rule looks good')).toBeVisible();
    await expect(page.locator('.attr-values .ttl')).toHaveText('Senders');
    await summary(page).click();
    await expect(page.getByRole('group', { name: 'Where it applies' })).toBeVisible();
    await expect(page.getByRole('switch', { name: 'Show on rows' })).toHaveCount(0);
    await noSidewaysScroll(page);
    // Find goes by the other names too.
    await page.getByRole('searchbox', { name: 'Find', exact: true }).fill('holdings');
    await expect(page.locator('.tax tbody tr')).toHaveCount(1);
    await expect(page.locator('.tax tbody tr')).toContainText('Acme Energy');

    await open(page, 'Account');
    await expect(page.locator('.attr-values .ttl')).toHaveText('Accounts');
    await expect(account(page, '1234 5678').locator('.also')).toContainText('1234 5678');
    await noSidewaysScroll(page);

    await open(page, 'Note');
    await expect(summary(page)).toBeVisible();
    await expect(page.locator('.attr-values')).toHaveCount(0);
  });

  test('a merge does not tell whoever may not see the Trash that nothing has the attribute', async ({ page }) => {
    await page.route('**/api/me', async (route) => {
      const res = await route.fetch();
      const me = await res.json();
      await route.fulfill({ response: res, json: { ...me, perms: me.perms.filter((p) => !['trash', 'restore', 'empty_trash'].includes(p)) } });
    });
    await page.route('**/merge-impact*', (route) => route.fulfill({ json: { documents: 0, both: 0 } }));
    await open(page, 'Club');
    await fromMenu(page, 'Club', 'Merge into…');
    const dialog = page.getByRole('dialog', { name: 'Merge “Club”' });
    await dialog.getByRole('radio', { name: /^Team/ }).check();
    await expect(dialog).toContainText('though some in the Trash may');
  });

  test('somebody who does not see every collection is offered no merge, delete or removal', async ({ page }) => {
    await page.route('**/api/me', async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), all_collections: false } });
    });
    await open(page, 'Team');
    // With no column of ticks, the names still take the room: one is not broken over lines.
    const name = page.getByRole('cell', { name: 'Under-12s', exact: true });
    expect(await name.evaluate((td) => {
      const words = document.createRange();
      words.selectNodeContents(td);
      return words.getClientRects().length;
    })).toBe(1);
    await open(page, 'Account');
    await account(page, '1234 5678').locator('.also').click();
    await expect(page.locator('.tax .chip').first()).toBeVisible();
    await expect(page.locator('.tax .chip .x')).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Add an ID' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Actions for Account', exact: true }).click();
    await expect(page.getByRole('menuitem', { name: 'Rename' })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: /Delete|Merge/ })).toHaveCount(0);
  });
});

test.describe('changing', () => {
  test.use({ ownStandin: true });

  test('Delete in the menu shows what the documents lose, and only its own press deletes', async ({ page }) => {
    const key = await open(page, 'Club');
    const sent = [];
    page.on('request', (r) => { if (r.method() === 'DELETE') sent.push(new URL(r.url()).pathname); });
    await fromMenu(page, 'Club', 'Delete');
    const dialog = page.getByRole('dialog', { name: 'Delete “Club”?' });
    await expect(dialog).toContainText('will lose their Club');
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    await expect(dialog).toHaveCount(0);
    expect(sent).toEqual([]);

    await fromMenu(page, 'Club', 'Delete');
    await dialog.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByRole('heading', { level: 1, name: 'Attributes' })).toBeVisible();
    await expect(said(page, 'Club deleted. You can undo this in Activity.')).toBeVisible();
    expect((await all(page)).map((a) => a.key)).not.toContain(key);
  });

  test('the warning for a date says that what it holds is lost', async ({ page }) => {
    await page.route('**/impact', (route) => route.fulfill({ json: { documents: 1, samples: [], values: 0 } }));
    await open(page, 'Expires');
    await fromMenu(page, 'Expires', 'Delete');
    await expect(page.getByRole('dialog')).toContainText('1 document will lose what Expires holds.');
  });

  // Leaves the household one attribute of IDs, its own, with an account named after its sender.
  async function ownAccountsOnly(page, standin) {
    const headers = { 'X-Archive': '1', Origin: standin.url };
    const sent = async (res) => {
      expect(res.ok()).toBe(true);
      return res;
    };
    const added = await sent(await page.request.post('/api/attributes', { headers, data: { name: 'Policy', kind: 'id', rule: 'The policy number.' } }));
    const { key } = await added.json();
    const { documents } = await (await page.request.get('/api/documents')).json();
    const { id } = documents.find((d) => d.sender);
    await sent(await page.request.patch(`/api/documents/${id}`, { headers, data: { attributes: { [key]: { id: 'AE-20417' } } } }));
    await sent(await page.request.delete('/api/attributes/account?confirm=1', { headers }));
  }

  const UNNAMED = 'Accounts named after their sender will show only their ID.';

  test('deleting Sender warns of unnamed accounts when only the household’s own attribute holds them', async ({ page, standin }) => {
    await page.goto('/#/library');
    await ownAccountsOnly(page, standin);
    await open(page, 'Sender');
    await fromMenu(page, 'Sender', 'Delete');
    await expect(page.getByRole('dialog', { name: 'Delete “Sender”?' })).toContainText(UNNAMED);
  });

  test('merging Sender away warns of unnamed accounts', async ({ page, standin }) => {
    await page.goto('/#/library');
    await ownAccountsOnly(page, standin);
    await open(page, 'Sender');
    await fromMenu(page, 'Sender', 'Merge into…');
    const dialog = page.getByRole('dialog', { name: 'Merge “Sender”' });
    await dialog.getByRole('radio', { name: /^Type/ }).check();
    await expect(dialog).toContainText(UNNAMED);
    await noSidewaysScroll(page);
  });

  test('where it applies, what an unsure AI does and the row are saved from the bar', async ({ page, expectError }) => {
    const key = await open(page, 'Team');
    await summary(page).click();
    const chip = (name) => page.locator('.attr-more .chip', { hasText: name });
    const save = () => unsaved(page).getByRole('button', { name: 'Save' }).click();

    // None chosen is refused, in the server's words.
    expectError(400, `/api/attributes/${key}`);
    await chip('Sam’s school').click();
    await save();
    await expect(unsaved(page)).toContainText(/collection/i);

    await chip('Sam’s school').click();
    await chip('Car').click();
    await page.getByRole('button', { name: 'Ask me' }).click();
    await page.getByRole('switch', { name: 'Show on rows' }).click();
    await expect(summary(page)).toHaveText('Only in Car and Sam’s school · asks you when unsure');
    await save();
    await expect(unsaved(page)).toHaveCount(0);
    await expect(summary(page)).toHaveText('Only in Car and Sam’s school · asks you when unsure');
    const now = await byName(page, 'Team');
    expect([now.collections.length, now.ask, now.on_rows]).toEqual([2, true, true]);
    // The settings stay open over the redraw.
    await expect(page.getByRole('switch', { name: 'Show on rows' })).toBeVisible();
  });

  test('a new rule is saved alone, checked and its verdict shown', async ({ page }) => {
    const key = await open(page, 'Team');
    await page.getByRole('button', { name: 'Edit the rule', exact: true }).or(page.locator('.rule-say')).first().click();
    const field = page.getByRole('textbox', { name: 'Rule' });
    await field.fill('The sports team or school club the document is about. Leave it empty for anything else.');
    await field.press('Enter');
    await expect(field).toHaveCount(0);
    const sent = page.waitForRequest((r) => r.method() === 'PATCH');
    await unsaved(page).getByRole('button', { name: 'Save' }).click();
    expect((await sent).postDataJSON()).toMatchObject({ rule: 'The sports team or school club the document is about. Leave it empty for anything else.' });
    // Exact: a screen reader is told of it too, as "Your rule: …".
    await expect(page.getByText('This rule looks good', { exact: true })).toBeVisible();
    expect((await byName(page, 'Team')).key).toBe(key);
  });
  test('a check still running is shown again when the page is come back to', async ({ page }) => {
    let checks = 0;
    // Held for good.
    await page.route('**/api/attributes/check', () => { checks += 1; });
    await open(page, 'Team');
    await page.locator('.rule-say').click();
    await page.getByRole('textbox', { name: 'Rule' }).fill('The sports team the document is about.');
    await unsaved(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.locator('.adv-line')).toHaveText('Checking this rule…');
    const at = page.url();
    await page.goto('/#/settings/attributes');
    await expect(page.getByRole('heading', { level: 1, name: 'Attributes' })).toBeVisible();
    await page.goto(at);
    await expect(page.locator('.adv-line')).toHaveText('Checking this rule…');
    expect(checks).toBe(1);
  });

  test('a rule someone else changed meanwhile is not written over, and Reload shows theirs to work from', async ({ page, standin, expectError }) => {
    const key = await open(page, 'Team');
    const elsewhere = async (data) => {
      const saved = await page.request.patch(`/api/attributes/${key}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data });
      expect(saved.ok(), await saved.text()).toBe(true);
    };
    const field = page.getByRole('textbox', { name: 'Rule' });
    const type = async (text) => {
      await page.locator('.rule-say').click();
      await field.fill(text);
    };
    const save = page.locator('.savebar:not(.leaving)').getByRole('button', { name: 'Save' });
    const reload = page.locator('.savebar:not(.leaving)').getByRole('button', { name: 'Reload' });
    await type('Mine.');
    await elsewhere({ rule: 'Theirs.', name: 'Squad' });
    expectError(409, `/api/attributes/${key}`);
    await save.click();
    await expect(reload).toBeVisible();
    // What was typed stays until the person chooses, and a second try is refused too.
    await unsaved(page).getByRole('button', { name: 'Not yet' }).click();
    await expect(field).toHaveValue('Mine.');
    expectError(409, `/api/attributes/${key}`);
    await save.click();
    await reload.click();
    await expect(page.getByRole('heading', { level: 1, name: 'Squad' })).toBeVisible();
    await expect(page.locator('.rule-say')).toContainText('Theirs.');

    await type('Mine again.');
    await save.click();
    await expect(said(page, 'Saved. Recorded in the security log.')).toBeVisible();
    await expect(page.locator('.rule-say')).toContainText('Mine again.');
    // And once more over one's own save.
    await type('And once more.');
    await save.click();
    await expect(page.locator('.rule-say')).toContainText('And once more.');
    await expect.poll(async () => (await byName(page, 'Squad')).rule).toBe('And once more.');

    await type('Too late.');
    await page.request.delete(`/api/attributes/${key}?confirm=1`, { headers: { 'X-Archive': '1', Origin: standin.url } });
    expectError(409, `/api/attributes/${key}`);
    await save.click();
    await reload.click();
    await expect(page.locator('.spage')).toContainText('It may have been deleted.');
  });

  test('merging into another attribute says what moves and takes the merged one away', async ({ page }) => {
    await open(page, 'Club');
    const before = await byName(page, 'Team');
    await fromMenu(page, 'Club', 'Merge into…');
    const dialog = page.getByRole('dialog', { name: 'Merge “Club”' });
    const merge = dialog.locator('.merge-go');
    await expect(merge).toBeDisabled();
    // The household's own come first, and a list of one name may go into one of several.
    await expect(dialog.locator('.pick span:first-of-type')).toHaveText(['Team', 'Sender', 'Type', 'People', 'Tags']);
    await dialog.getByRole('radio', { name: /^Team/ }).check();
    await expect(dialog).toContainText('9 documents have Club filled in.');
    await expect(dialog).toContainText('4 of them also have Team: there, Team stays as it is.');
    await expect(dialog).toContainText('Club’s rule is not kept');
    await dialog.getByRole('radio', { name: /^Tags/ }).check();
    await expect(dialog).toContainText('they keep both');
    await dialog.getByRole('radio', { name: /^Team/ }).check();
    await merge.click();
    await expect(page.getByRole('heading', { level: 1, name: 'Attributes' })).toBeVisible();
    await expect(said(page, 'Merged into Team. You can undo this in Activity.')).toBeVisible();
    expect(await byName(page, 'Club')).toBeUndefined();
    expect((await byName(page, 'Team')).documents).toBe(before.documents + 5);
  });

  test('rename, off and on, and filling in older documents, all from the menu', async ({ page }) => {
    const key = await open(page, 'Team');
    await fromMenu(page, 'Team', 'Rename');
    await page.getByRole('textbox', { name: 'New name' }).fill('Squad');
    await page.getByRole('dialog').getByRole('button', { name: 'Rename' }).click();
    await expect(page.getByRole('heading', { level: 1, name: 'Squad' })).toBeVisible();

    await fromMenu(page, 'Squad', 'Turn off');
    await expect(page.locator('.attr-head .sub')).toHaveText('One name from a list · off');
    await expect(said(page, 'Squad is off. Its values are kept, and come back when you turn it on.')).toBeVisible();
    // The names of one that is off are still worked on.
    await expect(page.getByRole('cell', { name: 'Under-12s', exact: true })).toBeVisible();

    await fromMenu(page, 'Squad', 'Turn on');
    await expect(page.locator('.attr-head .sub')).toHaveText(/· on \d+ documents$/);
    await said(page, 'Squad is on for new documents').locator('..').getByRole('button', { name: 'Fill in older ones' }).click();
    const dialog = page.getByRole('dialog', { name: 'Fill in Squad on older documents?' });
    await expect(dialog).toContainText('already filed, in the background and with your AI key');
    const filled = page.waitForResponse((r) => r.url().endsWith(`/api/attributes/${key}/fill`));
    await dialog.getByRole('button', { name: 'Fill in' }).click();
    expect((await filled).ok()).toBe(true);
    await expect(said(page, /^Filling in Squad on \d+ documents?$/)).toBeVisible();
  });

  test('an attribute that is off offers no fill, in its menu or in an offer left standing', async ({ page }) => {
    await open(page, 'Team');
    await fromMenu(page, 'Team', 'Turn off');
    await expect(said(page, /^Team is off/)).toBeVisible();
    await fromMenu(page, 'Team', 'Turn on');
    const offer = page.getByRole('button', { name: 'Fill in older ones' });
    await expect(offer).toBeVisible();
    await fromMenu(page, 'Team', 'Turn off');
    await expect(offer).toHaveCount(0);
    await page.getByRole('button', { name: 'Actions for Team', exact: true }).click();
    await expect(page.getByRole('menuitem', { name: 'Rename' })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: 'Fill in older documents' })).toHaveCount(0);
  });

  for (const from of ['its own page', 'the list']) {
    test(`an offer to fill in made on ${from} goes once the fill is started from the menu`, async ({ page }) => {
      const key = await open(page, 'Team');
      if (from === 'the list') {
        await fromMenu(page, 'Team', 'Turn off');
        // Saved first, or the list would still show it on.
        await expect(said(page, /^Team is off/)).toBeVisible();
        await page.goto('/#/settings/attributes');
        await page.getByRole('switch', { name: 'Use Team' }).click();
        await expect(page.getByRole('button', { name: 'Fill in older ones' })).toBeVisible();
        await page.goto(`/#/settings/attributes/${key}`);
      } else {
        await fromMenu(page, 'Team', 'Turn off');
        await expect(said(page, /^Team is off/)).toBeVisible();
        await fromMenu(page, 'Team', 'Turn on');
      }
      const offer = page.getByRole('button', { name: 'Fill in older ones' });
      await expect(offer).toBeVisible();
      await fromMenu(page, 'Team', 'Fill in older documents');
      await page.getByRole('dialog').getByRole('button', { name: 'Fill in' }).click();
      await expect(offer).toHaveCount(0);
    });
  }

  test('a running fill is told under the name, over a reload, until it ends', async ({ page }) => {
    let filling = { done: 40, total: 218 };
    await page.route('**/api/attributes', async (route) => {
      const res = await route.fetch();
      const json = await res.json();
      for (const a of json.attributes) if (a.name === 'Team') a.filling = filling;
      await route.fulfill({ response: res, json });
    });
    await open(page, 'Team');
    const line = page.locator('.attr-head .hint[role="status"]');
    await expect(line).toHaveText('Filling in: 40 of 218');
    await page.reload();
    await expect(line).toHaveText('Filling in: 40 of 218');
    await page.getByRole('button', { name: 'Actions for Team', exact: true }).click();
    await expect(page.getByRole('menuitem', { name: 'Rename' })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: 'Fill in older documents' })).toHaveCount(0);
    await page.keyboard.press('Escape');
    // A later look writes into the line and leaves the keyboard where it was.
    const more = page.getByRole('button', { name: 'Actions for Team', exact: true });
    await more.focus();
    filling = { done: 41, total: 218 };
    await expect(line).toHaveText('Filling in: 41 of 218', { timeout: 15000 });
    await expect(more).toBeFocused();

    filling = { done: 0, total: 0, resting: true };
    await expect(line).toHaveText('Filling in older documents. Waiting for the AI provider, and carries on by itself.', { timeout: 15000 });
    const reread = page.waitForResponse((r) => r.url().includes('/api/taxonomy/'), { timeout: 15000 });
    filling = undefined;
    await reread;
    await expect(line).toBeHidden();
    await page.getByRole('button', { name: 'Actions for Team', exact: true }).click();
    await expect(page.getByRole('menuitem', { name: 'Fill in older documents' })).toBeVisible();
  });

  test('an account takes and loses IDs, keeps its last and goes back to its sender’s name', async ({ page, expectError }) => {
    const key = await open(page, 'Account');
    const first = account(page, 'INS 778 201');
    await first.locator('.also').click();
    const opened = page.locator('.tax tbody tr').filter({ has: page.locator('.also[aria-expanded="true"]') });

    const values = (await (await page.request.get(`/api/taxonomy/${key}`)).json()).values;
    const { id } = values.find((v) => v.ids.includes('INS 778 201'));
    // The last ID, then the question about a printed one, asked twice.
    for (let i = 0; i < 3; i++) expectError(409, `/api/taxonomy/${key}/${id}/ids`);
    await opened.getByRole('button', { name: 'Remove INS 778 201' }).click();
    await expect(page.locator('.toast.bad .msg')).toContainText(/ID/);
    await expect(opened.getByRole('button', { name: 'Remove INS 778 201' })).toBeVisible();

    await opened.getByRole('button', { name: 'Add an ID' }).click();
    await page.getByRole('textbox', { name: 'ID' }).fill('TEST 5550');
    await page.getByRole('dialog').getByRole('button', { name: 'Add' }).click();
    await opened.getByRole('button', { name: 'Remove TEST 5550' }).click();
    await expect(said(page, 'TEST 5550 is no longer part of Initech Insurance')).toBeVisible();
    await expect(opened.getByRole('button', { name: 'Remove TEST 5550' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Undo' }).click();
    await expect(opened.getByRole('button', { name: 'Remove TEST 5550' })).toBeVisible();

    const actions = () => opened.getByRole('button', { name: /^Actions for/ }).click();
    await actions();
    await page.getByRole('menuitem', { name: 'Rename' }).click();
    await expect(page.getByRole('dialog')).toContainText('It is named after its sender.');
    await page.getByRole('textbox', { name: 'New name' }).fill('Home cover');
    await page.getByRole('dialog').getByRole('button', { name: 'Rename' }).click();
    await expect(opened).toContainText('Home cover');
    await expect(opened.locator('.also')).toContainText('from Initech Insurance');
    await actions();
    await page.getByRole('menuitem', { name: 'Name it after Initech Insurance' }).click();
    await expect(opened).not.toContainText('Home cover');
    await expect(opened.locator('.also')).not.toContainText('from');

    // With a second ID this one can go, but documents print it, so what happens to them is asked first.
    const printed = page.getByRole('dialog', { name: 'Remove INS 778 201?' });
    await opened.getByRole('button', { name: 'Remove INS 778 201' }).click();
    await expect(printed).toContainText(/ prints? it\. (It moves|They move) to an account of (its|their) own\./);
    await expect(printed).toContainText('To go back, merge the two accounts.');
    await noSidewaysScroll(page);
    await printed.getByRole('button', { name: 'Cancel' }).click();
    await expect(opened.getByRole('button', { name: 'Remove INS 778 201' })).toBeVisible();

    await opened.getByRole('button', { name: 'Remove INS 778 201' }).click();
    await printed.getByRole('button', { name: 'Remove' }).click();
    await expect(said(page, 'INS 778 201 is on an account of its own now')).toBeVisible();
    await expect(opened).not.toContainText('INS 778 201');
    await expect(account(page, 'INS 778 201')).toHaveCount(1);
    const after = (await (await page.request.get(`/api/taxonomy/${key}`)).json()).values;
    const own = after.find((v) => v.ids.includes('INS 778 201'));
    expect(own.ids).toEqual(['INS 778 201']);
    expect(own.count).toBeGreaterThan(0);
  });

  test('another name a sender is written as is taken off and put back', async ({ page }) => {
    await open(page, 'Sender');
    const acme = row(page, 'Acme Energy').first();
    await acme.locator('.also').click();
    await acme.getByRole('button', { name: 'Remove Acme Energy Holdings Ltd' }).click();
    await expect(said(page, '“Acme Energy Holdings Ltd” is no longer another name for Acme Energy')).toBeVisible();
    await expect(acme.locator('.also')).toHaveCount(0);
    await page.getByRole('button', { name: 'Undo' }).click();
    await expect(acme.locator('.also')).toBeVisible();
  });
});
