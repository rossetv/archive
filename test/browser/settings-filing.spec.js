const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, SOON } = require('./support/helpers');

// A flag value of its own keeps the collections and rules changed here from other files' pages.
test.use({ standinFlags: ['-docs', '13'] });
test.describe.configure({ mode: 'parallel' });

const UPLOADER = { kind: 'uploader', user: { id: 2, name: 'Sam' }, collection: { id: 1, name: 'Household' } };

// Serves the rules from the test and records what a save sends.
async function fakeRules(page, rules) {
  const saved = [];
  await page.route('**/api/collection-rules', async (route) => {
    if (route.request().method() === 'PUT') saved.push(route.request().postDataJSON());
    await route.fulfill({ json: { rules } });
  });
  return saved;
}

// The buttons of the values' table; the page's own menu is named alike.
const rowActions = (page) => page.locator('.tax').getByRole('button', { name: /^Actions for / });

async function open(page, name, heading) {
  await page.goto(`/#/settings/${name}`);
  await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
}

test('a named rule shows what the AI is told, closed and open', async ({ page }) => {
  await open(page, 'rules', 'Classification rules');
  const closed = page.getByRole('button', { name: /^Edit instruction \d+: Document date/ });
  await expect(closed).toContainText('Use the date the document is about');
  await closed.click();
  await expect(page.getByRole('textbox', { name: /^Instruction \d+$/ })).toHaveValue(/If no date can be found/);
  await noSidewaysScroll(page);
});

test('someone who cannot manage people still sees who a rule names', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    const me = await res.json();
    me.perms = me.perms.filter((p) => p !== 'manage_users');
    await route.fulfill({ response: res, json: me });
  });
  await fakeRules(page, [UPLOADER]);
  await open(page, 'collections', 'Collections');
  await page.getByRole('button', { name: 'Edit rule' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('combobox', { name: 'Kind' })).toHaveValue('uploader');
  await expect(dialog.getByRole('textbox', { name: 'Person' })).toHaveValue('Sam');
  await dialog.getByRole('button', { name: 'Save rule' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText('Added by Sam')).toBeVisible();
});

test('a rule by the address received at names what can match and says why a saved one never does', async ({ page }) => {
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), accept_for: 'docs@archive.example' } });
  });
  await fakeRules(page, [{ kind: 'recipient', value: 'invoices', collection: UPLOADER.collection }]);
  await open(page, 'collections', 'Collections');
  await expect(page.getByText('Never matches', { exact: false })).toContainText('docs@archive.example');
  await page.getByRole('button', { name: 'Add rule' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('docs@archive.example');
  await dialog.getByRole('combobox', { name: 'Value' }).fill('*@example.com');
  await dialog.getByRole('button', { name: 'Save rule' }).click();
  await expect(dialog.getByRole('alert')).toBeVisible();
});

test('a rule about someone who has not signed in yet shows who it names', async ({ page }) => {
  await page.route('**/api/users', async (route) => {
    const res = await route.fetch();
    const { users } = await res.json();
    await route.fulfill({ response: res, json: { users: users.map((u) => ({ ...u, invited: u.id === UPLOADER.user.id })) } });
  });
  await fakeRules(page, [UPLOADER]);
  await open(page, 'collections', 'Collections');
  await page.getByRole('button', { name: 'Edit rule' }).click();
  await expect(page.getByRole('dialog').getByRole('combobox', { name: 'Person' })).toHaveValue(String(UPLOADER.user.id));
});

test('a rule about a removed person is marked and does not stop the others being saved', async ({ page }) => {
  const saved = await fakeRules(page, [
    { ...UPLOADER, user_removed: true },
    { kind: 'recipient', value: 'in@archive.example', collection: UPLOADER.collection },
    { kind: 'recipient', value: 'home@archive.example', collection: UPLOADER.collection },
  ]);
  await open(page, 'collections', 'Collections');
  await expect(page.getByText('This person was removed')).toBeVisible();
  await page.getByRole('button', { name: 'Delete rule' }).last().click();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect.poll(() => saved.map((s) => s.rules.map((r) => r.value))).toEqual([['in@archive.example']]);
});

test('a new collection can take a rule at once, and removing it names the rule that goes too', async ({ page }) => {
  await open(page, 'collections', 'Collections');
  await page.getByRole('button', { name: 'New collection' }).click();
  await page.getByRole('textbox', { name: 'Collection name' }).last().fill('Garden');
  await page.getByRole('button', { name: 'Add rule' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: 'Value' }).fill('garden@archive.example');
  await dialog.getByRole('combobox', { name: 'Collection' }).selectOption({ label: 'Garden' });
  await dialog.getByRole('button', { name: 'Save rule' }).click();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const stored = async () => (await (await page.request.get('/api/collection-rules')).json()).rules.map((r) => `${r.value} > ${r.collection.name}`);
  await expect.poll(stored).toContain('garden@archive.example > Garden');

  await expect(page.getByRole('region', { name: 'Unsaved changes' })).toBeHidden();
  await page.getByRole('button', { name: 'Remove Garden' }).click();
  await expect(dialog).toContainText('garden@archive.example');
  await dialog.getByRole('button', { name: 'Remove', exact: true }).click();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect.poll(stored).not.toContain('garden@archive.example > Garden');
});

test('a save from a page opened before someone added a collection is refused, says so in the bar until dealt with and keeps what was typed', async ({ page, expectError }) => {
  // Saved twice, refused twice.
  expectError(409, '/api/collections');
  expectError(409, '/api/collections');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.clock.install();
  await open(page, 'collections', 'Collections');
  const { collections, default_id: fallback } = await (await page.request.get('/api/collections')).json();
  const added = await page.request.put('/api/collections', {
    headers: { 'X-Archive': '1', Origin: new URL(page.url()).origin },
    data: { collections: [...collections.map(({ id, name }) => ({ id, name })), { name: 'Cellar' }], default_id: fallback },
  });
  expect(added.status()).toBe(200);
  const name = page.getByRole('textbox', { name: 'Collection name' }).first();
  await name.fill('Renamed here');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const bar = page.getByRole('region', { name: 'Unsaved changes' });
  const refusal = 'Someone else changed this while you were here. Reloading shows theirs and drops yours.';
  await expect(bar).toContainText(refusal);
  await expect(page.locator('.toast')).toHaveCount(0, SOON);
  await page.clock.fastForward(60_000);
  await expect(bar.getByRole('button', { name: 'Reload' })).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: refusal })).toHaveCount(1);
  await bar.getByRole('button', { name: 'Not yet' }).click();
  await expect(bar).not.toContainText('Someone else');
  await expect(bar.getByRole('button', { name: 'Save' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(bar).toContainText(refusal);
  await expect(name).toHaveValue('Renamed here');
  const now = (await (await page.request.get('/api/collections')).json()).collections.map((c) => c.name);
  expect(now).toContain('Cellar');
  expect(now).not.toContain('Renamed here');
  await bar.getByRole('button', { name: 'Reload' }).click();
  await expect(bar).toHaveCount(0);
  await expect(page.getByRole('textbox', { name: 'Collection name' })).toHaveCount(now.length);
});

test('on a phone each collection says who sees it', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'collections', 'Collections');
  await expect(page.locator('tbody tr').first().getByText(/^Seen by \S/)).toBeVisible();
});

test.describe('a long collection name', () => {
  test.use({ ownStandin: true });
  test('on a phone it is read whole, stays one line of text and saves', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await open(page, 'collections', 'Collections');
    const name = page.getByRole('textbox', { name: 'Collection name' }).first();
    await name.fill('Papers of a household with a remarkably long\nname to test wrapping');
    await name.press('Enter');
    const long = 'Papers of a household with a remarkably long name to test wrapping';
    await expect(name).toHaveValue(long);
    expect(await name.evaluate((el) => el.scrollHeight <= el.clientHeight && el.scrollWidth <= el.clientWidth)).toBe(true);
    const bar = page.getByRole('region', { name: 'Unsaved changes' });
    await bar.getByRole('button', { name: 'Save' }).click();
    await expect(bar).toHaveCount(0);
    // Turned on its side, the box still grows.
    await page.setViewportSize({ width: 844, height: 390 });
    await page.reload();
    // Listed by name, so it is no longer the first.
    await expect.poll(() => page.getByRole('textbox', { name: 'Collection name' }).evaluateAll((els) => els.map((el) => [el.tagName, el.value]))).toContainEqual(['TEXTAREA', long]);
  });
});

test('merging shows three of the titles and counts the rest', async ({ page }) => {
  const samples = ['One', 'Two', 'Three', 'Four', 'Five'];
  await page.route('**/api/taxonomy/*/*/impact', (route) => route.fulfill({ json: { id: 1, name: 'x', documents: 15, in_trash: 2, samples } }));
  await open(page, 'attributes/sender', 'Sender');
  await rowActions(page).first().click();
  await page.getByRole('menuitem', { name: 'Merge into…' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('listitem')).toHaveText(['One', 'Two', 'Three']);
  await expect(dialog).toContainText('and 14 more');
});

test('a new collection on a phone is in view and ready to type in, and Save goes back to one left unnamed', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'collections', 'Collections');
  await page.getByRole('button', { name: 'New collection' }).press('Enter');
  const added = page.getByRole('textbox', { name: 'Collection name' }).last();
  await expect(added).toBeFocused();
  await expect(added).toBeInViewport({ ratio: 1 });
  await page.getByRole('textbox', { name: 'Collection name' }).first().focus();
  const bar = page.getByRole('region', { name: 'Unsaved changes' });
  await bar.getByRole('button', { name: 'Save' }).click();
  await expect(bar).toContainText('Every collection needs a name.');
  await expect(added).toBeFocused();
  await expect(page.locator('.toast')).toHaveCount(0, SOON);
});

test('moving or deleting a filing rule keeps the keyboard among the rules', async ({ page }) => {
  await fakeRules(page, ['a', 'b', 'c'].map((n) => ({ kind: 'sender', value: `${n}@example.com`, collection: UPLOADER.collection })));
  await open(page, 'collections', 'Collections');
  const at = (i, name) => page.locator('.rule').nth(i).getByRole('button', { name });
  await at(0, 'Move down').press('Enter');
  await expect(at(1, 'Move down')).toBeFocused();
  await page.keyboard.press('Enter');
  // The last rule cannot move down.
  await expect(at(2, 'Move up')).toBeFocused();
  await at(2, 'Delete rule').press('Enter');
  await expect(at(1, 'Delete rule')).toBeFocused();
  await at(0, 'Delete rule').press('Enter');
  await expect(at(0, 'Delete rule')).toBeFocused();
});

test('each button of a filing rule takes the clicks on all of its width', async ({ page }) => {
  await fakeRules(page, ['a', 'b', 'c'].map((n) => ({ kind: 'sender', value: `${n}@example.com`, collection: UPLOADER.collection })));
  await open(page, 'collections', 'Collections');
  const buttons = page.locator('.rule').nth(1).getByRole('button');
  await expect(buttons).toHaveCount(4);
  await buttons.first().scrollIntoViewIfNeeded();
  const reached = await buttons.evaluateAll((all) => all.map((b) => {
    const { left, right, top, height } = b.getBoundingClientRect();
    return [left + 1, (left + right) / 2, right - 1].map((x) => document.elementFromPoint(x, top + height / 2)?.closest('button')?.ariaLabel);
  }));
  expect(reached).toEqual(['Move up', 'Move down', 'Edit rule', 'Delete rule'].map((name) => [name, name, name]));
});

// On a phone, by tap as well as by key, so that no press meant for a moved rule lands on Discard or Save.
for (const by of ['tap', 'key']) {
  test(`a filing rule moved by ${by} keeps its buttons clear of the bars`, async ({ page }, testInfo) => {
    test.skip(by === 'tap' && !testInfo.project.name.endsWith('phone'), 'a finger');
    await page.setViewportSize({ width: 390, height: 664 });
    await fakeRules(page, [...'abcdefghijkl'].map((n) => ({ kind: 'sender', value: `${n}@example.com`, collection: UPLOADER.collection })));
    await open(page, 'collections', 'Collections');
    const at = (i, name) => page.locator('.rule').nth(i).getByRole('button', { name });
    const move = async (from, to, name) => {
      if (by === 'tap') await at(from, name).tap();
      else await at(from, name).press('Enter');
      await expect(page.locator('.rule').nth(to)).toContainText('a@example.com');
      const reached = await at(to, 'Edit rule').evaluate((el) => {
        const { left, right, top, bottom } = el.getBoundingClientRect();
        return [top + 1, bottom - 1].map((y) => el.contains(document.elementFromPoint((left + right) / 2, y)));
      });
      expect(reached, `${name} from ${from + 1}`).toEqual([true, true]);
    };
    for (let i = 0; i < 11; i++) await move(i, i + 1, 'Move down');
    for (let i = 11; i > 0; i--) await move(i, i - 1, 'Move up');
  });
}

test('a change put back leaves nothing to save', async ({ page }) => {
  await open(page, 'rules', 'Classification rules');
  const bar = page.getByRole('region', { name: 'Unsaved changes' });
  await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
  const rule = page.getByRole('textbox', { name: 'Instruction 1', exact: true });
  const was = await rule.inputValue();
  await rule.fill(`${was} And more.`);
  await expect(bar).toBeVisible();
  await rule.fill(was);
  await expect(bar).toHaveCount(0);
  await page.getByRole('button', { name: 'Move instruction 1 down' }).press('Enter');
  await expect(bar).toBeVisible();
  await page.getByRole('button', { name: 'Move instruction 2 up' }).press('Enter');
  await expect(bar).toHaveCount(0);
});

test('a delete says how many of the documents are in Trash', async ({ page }) => {
  await page.route('**/api/taxonomy/*/*/impact', (route) => route.fulfill({ json: { id: 1, name: 'x', documents: 9, in_trash: 3, samples: [] } }));
  await open(page, 'attributes/sender', 'Sender');
  await rowActions(page).first().click();
  await page.getByRole('menuitem', { name: 'Delete' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('12 documents, 3 of them in Trash, will lose this sender');
  await expect(dialog).not.toContainText('false');
});

test('finding a value does not need its accents', async ({ page }) => {
  const values = ['Müller', 'Crèche', 'Søren', 'Robin’s Bakery', 'Acme', 'Energy', 'Farm', 'Garage', 'Hall'].map((name, i) => ({ id: i + 1, name, count: 1 }));
  await page.route('**/api/taxonomy/sender', (route) => route.fulfill({ json: { kind: 'sender', values } }));
  await page.route('**/api/taxonomy/*/*/impact', (route) => route.fulfill({ json: { id: 4, name: 'Acme', documents: 1, samples: [] } }));
  await open(page, 'attributes/sender', 'Sender');
  const find = page.getByRole('searchbox', { name: 'Find', exact: true });
  await find.fill('creche');
  await expect(page.getByRole('cell', { name: 'Crèche', exact: true })).toBeVisible();
  await find.fill("robin's");
  await expect(page.getByRole('cell', { name: 'Robin’s Bakery', exact: true })).toBeVisible();
  await find.fill('');
  await page.getByRole('button', { name: 'Actions for Acme' }).click();
  await page.getByRole('menuitem', { name: 'Merge into…' }).click();
  const picker = page.getByRole('dialog').getByRole('radiogroup');
  for (const [typed, found] of [['muller', 'Müller'], ['soren', 'Søren'], ["robin's", 'Robin’s']]) {
    await page.getByRole('searchbox', { name: 'Find the one to keep' }).fill(typed);
    await expect(picker.getByRole('radio')).toHaveCount(1);
    await expect(picker.getByRole('radio', { name: new RegExp(found) })).toBeVisible();
  }
});

test('Enter in the merge picker takes the only name left and sends nothing', async ({ page }) => {
  const values = ['Acme', 'Borough Council', 'Borough Water'].map((name, i) => ({ id: i + 1, name, count: 1 }));
  await page.route('**/api/taxonomy/sender', (route) => route.fulfill({ json: { kind: 'sender', values } }));
  await page.route('**/api/taxonomy/*/*/impact', (route) => route.fulfill({ json: { id: 1, name: 'Acme', documents: 1, samples: [] } }));
  let sent = false;
  await page.route('**/api/taxonomy/*/*/merge', (route) => { sent = true; return route.fulfill({ json: values[1] }); });
  await open(page, 'attributes/sender', 'Sender');
  await page.getByRole('button', { name: 'Actions for Acme' }).click();
  await page.getByRole('menuitem', { name: 'Merge into…' }).click();
  const dialog = page.getByRole('dialog');
  const search = dialog.getByRole('searchbox', { name: 'Find the one to keep' });
  await search.fill('borough');
  await search.press('Enter');
  await expect(dialog.getByRole('radio', { checked: true })).toHaveCount(0);
  await search.fill('water');
  await search.press('Enter');
  await expect(dialog.getByRole('radio', { name: /Borough Water/ })).toBeChecked();
  await expect(dialog.getByRole('button', { name: 'Merge into “Borough Water”' })).toBeEnabled();
  await search.fill('nobody');
  await expect(dialog.getByRole('status').filter({ hasText: 'Nothing matches.' })).toBeVisible();
  await search.fill('council');
  await dialog.getByRole('radio', { name: /Borough Council/ }).focus();
  await page.keyboard.press('Enter');
  await expect(dialog.getByRole('radio', { name: /Borough Council/ })).toBeChecked();
  await expect(dialog).toBeVisible();
  expect(sent).toBe(false);
});

test('a long rule of your own shows all its words on a narrow screen', async ({ page }) => {
  const long = 'Anything from the council about the flat on the corner goes with the household papers, unless it names a person. '.repeat(2).trim();
  await page.route('**/api/rules', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    await route.fulfill({ response: res, json: { ...body, rules: [{ id: body.rules[0].id, text: long }] } });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'rules', 'Classification rules');
  await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
  const rule = page.getByRole('textbox', { name: 'Instruction 1' });
  await expect(rule).toHaveValue(long);
  await expect.poll(() => rule.evaluate((el) => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight)).toBe(true);
});

test('delete and merge wait until what they will do is shown, and merge picks nothing by itself', async ({ page }) => {
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/taxonomy/*/*/impact', async (route) => { await held; await route.continue(); });
  await open(page, 'attributes/sender', 'Sender');
  const actions = rowActions(page);
  const dialog = page.getByRole('dialog');

  await actions.first().click();
  await page.getByRole('menuitem', { name: 'Delete' }).click();
  await expect(dialog.getByRole('button', { name: 'Delete', exact: true })).toBeDisabled();
  answer();
  await expect(dialog.getByRole('button', { name: 'Delete', exact: true })).toBeEnabled();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();

  await actions.first().click();
  await page.getByRole('menuitem', { name: 'Merge into…' }).click();
  await expect(dialog).toContainText('will move');
  const merge = dialog.getByRole('button', { name: 'Merge', exact: true });
  await expect(merge).toBeDisabled();
  const choices = dialog.getByRole('radio');
  const last = await dialog.locator('.pick span:first-of-type').last().textContent();
  await dialog.getByRole('searchbox').fill(last);
  await expect(choices.filter({ visible: true })).toHaveCount(1);
  await choices.filter({ visible: true }).check();
  const named = dialog.getByRole('button', { name: `Merge into “${last}”`, exact: true });
  await expect(named).toBeEnabled();

  // A choice the search hides is no longer chosen.
  await dialog.getByRole('searchbox').fill('no such name');
  await expect(merge).toBeDisabled();
  await dialog.getByRole('searchbox').fill('');
  await expect(dialog.getByRole('radio', { checked: true })).toHaveCount(0);
});

test('a list that fails to load says so and can be tried again', async ({ page, expectError }) => {
  let broken = true;
  await page.route('**/api/taxonomy/tag', (route) => (broken ? route.fulfill({ status: 500, json: { error: 'the database is busy' } }) : route.continue()));
  expectError(500, '/api/taxonomy/tag');
  await open(page, 'attributes/tag', 'Tags');
  await expect(page.getByText('the database is busy')).toBeVisible();
  broken = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(rowActions(page).first()).toBeVisible();
});

async function seeingOnlySome(page) {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), all_collections: false } });
  });
}

test('someone who does not see every collection gets the collections and rules read only', async ({ page }) => {
  await seeingOnlySome(page);
  await fakeRules(page, [UPLOADER]);
  await open(page, 'collections', 'Collections');
  await expect(page.getByText('There may be files you cannot see')).toBeVisible();
  await expect(page.getByRole('cell', { name: /you can see$/ }).first()).toBeVisible();
  await expect(page.getByText('Added by Sam')).toBeVisible();
  await expect(page.getByRole('button', { name: /^(Remove |New collection|Add rule|Edit rule|Delete rule|Move )/ })).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('someone who does not see every collection can rename a tag or sender but not merge or delete it', async ({ page }) => {
  await seeingOnlySome(page);
  await open(page, 'attributes/sender', 'Sender');
  await expect(page.getByText('There may be files you cannot see')).toBeVisible();
  await expect(page.getByRole('cell', { name: /you can see$/ }).first()).toBeVisible();
  await rowActions(page).first().click();
  await expect(page.getByRole('menuitem', { name: 'Rename' })).toBeVisible();
  await expect(page.getByRole('menuitem')).toHaveCount(1);
});

async function addSenderRule(page, value) {
  await page.getByRole('button', { name: 'Add rule' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: 'Kind' }).selectOption({ label: 'From an email address' });
  await expect(dialog).toContainText('*@example.com');
  await dialog.getByRole('textbox', { name: 'Value' }).fill(value);
  await dialog.getByRole('button', { name: 'Save rule' }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
}

test('a rule by sender is read back in words, and a bad address is refused by name', async ({ page, expectError }) => {
  await open(page, 'collections', 'Collections');
  expectError(400, '/api/collection-rules');
  await addSenderRule(page, 'example.org');
  await expect(page.getByText('the sender rule "example.org" is not an address').first()).toBeVisible();
  await page.reload();
  await addSenderRule(page, '@Example.org');
  await expect(page.getByRole('region', { name: 'Unsaved changes' })).toBeHidden();
  await expect(page.getByText('Email from anyone at example.org')).toBeVisible();
  await noSidewaysScroll(page);
});

test('someone who cannot manage people is told why a rule by uploader is not offered', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    const me = await res.json();
    me.perms = me.perms.filter((p) => p !== 'manage_users');
    await route.fulfill({ response: res, json: me });
  });
  await open(page, 'collections', 'Collections');
  await page.getByRole('button', { name: 'Add rule' }).click();
  await expect(page.getByRole('option', { name: 'Added by (needs someone who manages people)' })).toBeDisabled();
});

test('rules refused after the page was left say that the collections were saved', async ({ page, expectError }) => {
  expectError(500, '/api/collection-rules');
  // Answered here, so that the other tests find the collections as they were.
  await page.route('**/api/collections', (route) => (route.request().method() === 'PUT'
    ? route.fulfill({ json: { version: 99, collections: route.request().postDataJSON().collections } }) : route.fallback()));
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/collection-rules', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    await held;
    return route.fulfill({ status: 500, json: { error: 'no room left' } });
  });
  await open(page, 'collections', 'Collections');
  await page.getByRole('textbox', { name: 'Collection name' }).first().fill('Renamed');
  const sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().endsWith('/api/collection-rules'));
  await addSenderRule(page, '@example.org');
  await sent;
  await page.evaluate(() => { location.hash = '#/settings/email'; });
  await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Email inbox' })).toBeVisible();
  release();
  await expect(page.locator('.toasts .msg')).toHaveText('Partly saved: Collections. The collections were saved, the rules were not: No room left');
});

test('collections that got no answer leave the rules typed, and say they were not sent', async ({ page, expectError }) => {
  await page.clock.install();
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
  expectError(0, '/api/collections');
  await page.route('**/api/collections', (route) => (route.request().method() === 'PUT' ? undefined : route.fallback()));
  await open(page, 'collections', 'Collections');
  await page.getByRole('textbox', { name: 'Collection name' }).first().fill('Renamed');
  const sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().endsWith('/api/collections'));
  await addSenderRule(page, '@example.org');
  await sent;
  await page.clock.runFor(61_000);
  await expect(page.locator('.savebar')).toContainText(/the rules were not sent/i);
});

// Nine senders made up, with what the page sends about several at once.
async function severalSenders(page) {
  let values = ['Acme', 'Acme Ltd', 'Borough', 'Council', 'Dentist', 'Energy', 'Farm', 'Garage', 'Hall'].map((name, i) => ({ id: i + 1, name, count: 1 }));
  const sent = [];
  await page.route('**/api/taxonomy/sender', (route) => route.fulfill({ json: { kind: 'sender', values } }));
  await page.route(/\/api\/taxonomy\/sender\/(impact|merge|delete)$/, (route) => {
    const op = route.request().url().split('/').pop();
    const body = route.request().postDataJSON();
    if (op === 'impact') return route.fulfill({ json: { id: 0, name: '', documents: body.ids.length, samples: ['A letter'] } });
    sent.push([op, body]);
    values = values.filter((v) => !body.ids.includes(v.id));
    return op === 'merge' ? route.fulfill({ json: values[0] }) : route.fulfill({ status: 204 });
  });
  await open(page, 'attributes/sender', 'Sender');
  return sent;
}

test('all the senders found are selected and deleted at once, and no others', async ({ page }) => {
  const sent = await severalSenders(page);
  const bar = page.getByRole('region', { name: 'Selection' });
  await page.getByRole('checkbox', { name: 'Select Dentist' }).click();
  await expect(bar).toContainText('1 selected');
  // Hidden by the search, Dentist is no longer selected.
  await page.getByRole('searchbox', { name: 'Find', exact: true }).fill('acme');
  await expect(bar).toHaveCount(0);
  await page.getByRole('checkbox', { name: 'Select all shown' }).click();
  await expect(bar).toContainText('2 selected');
  await noSidewaysScroll(page);
  await bar.getByRole('button', { name: 'Delete' }).click();
  const dialog = page.getByRole('dialog', { name: 'Delete 2 senders?' });
  await expect(dialog).toContainText('Acme, Acme Ltd');
  await expect(dialog).toContainText('2 documents will lose these senders.');
  await dialog.getByRole('button', { name: 'Delete' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(bar).toHaveCount(0);
  await expect(page.getByRole('cell', { name: 'Nothing matches.' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Actions for Sender' })).toBeFocused();
  expect(sent).toEqual([['delete', { ids: [1, 2] }]]);
});

test('several senders are merged into one of those selected', async ({ page }) => {
  const sent = await severalSenders(page);
  const bar = page.getByRole('region', { name: 'Selection' });
  await page.getByRole('checkbox', { name: 'Select Acme', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Select Borough' }).click({ modifiers: ['Shift'] });
  await expect(bar).toContainText('3 selected');
  await bar.getByRole('button', { name: 'Merge into…' }).click();
  const dialog = page.getByRole('dialog', { name: 'Merge 3 senders' });
  await expect(dialog).toContainText('3 documents will move.');
  await expect(dialog.getByRole('button', { name: 'Merge', exact: true })).toBeDisabled();
  await dialog.getByRole('radio', { name: /^Acme Ltd/ }).click();
  await expect(dialog).toContainText('2 documents will move.');
  await dialog.getByRole('button', { name: 'Merge into “Acme Ltd”' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(bar).toHaveCount(0);
  await expect(page.getByRole('checkbox', { name: 'Select Acme Ltd' })).not.toBeChecked();
  await expect(page.getByRole('checkbox', { name: 'Select all shown' })).toBeFocused();
  expect(sent).toEqual([['merge', { ids: [1, 3], into_id: 2 }]]);
});

test('a selection ends with its page', async ({ page }) => {
  await severalSenders(page);
  const bar = page.getByRole('region', { name: 'Selection' });
  const first = page.getByRole('checkbox', { name: 'Select Acme', exact: true });
  await first.click();
  await expect(bar).toBeVisible();
  await page.goto('/#/settings/rules');
  await expect(page.getByRole('heading', { level: 1, name: 'Classification rules' })).toBeVisible();
  await expect(bar).toHaveCount(0);
  await open(page, 'attributes/sender', 'Sender');
  await expect(first).not.toBeChecked();
});

test.describe("the AI's advice on collection rules", () => {
  test.use({ ownStandin: true });

  const SCHOOL = { kind: 'sender', value: '*@school.example' };
  const SCANNED = 'Documents I scanned last week';
  const rows = (page) => page.locator('.rule:not(.otherwise)');
  const bar = (page) => page.getByRole('region', { name: 'Unsaved changes' });

  // The checks the page has asked for.
  function checksOf(page) {
    const texts = [];
    page.on('request', (r) => { if (r.url().endsWith('/api/rule-advice/check')) texts.push(r.postDataJSON().text); });
    return texts;
  }

  async function store(page, standin, rules) {
    const { version } = await (await page.request.get('/api/collection-rules')).json();
    const { default_id: id } = await (await page.request.get('/api/collections')).json();
    const put = await page.request.put('/api/collection-rules', {
      headers: { 'X-Archive': '1', Origin: new URL(standin.url).origin },
      data: { version, rules: rules.map((r) => ({ ...r, collection_id: id })) },
    });
    expect(put.ok()).toBe(true);
  }

  // Saves, and waits for the advice the page drawn anew reads.
  async function save(page) {
    const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
    await bar(page).getByRole('button', { name: 'Save' }).click();
    await read;
    await expect(bar(page)).toHaveCount(0);
  }

  async function add(page, text) {
    await page.getByRole('button', { name: 'Add rule' }).click();
    const dialog = page.getByRole('dialog', { name: 'Add rule' });
    await dialog.getByRole('combobox', { name: 'Kind' }).selectOption('ai');
    await dialog.getByRole('textbox', { name: 'Value' }).fill(text);
    await dialog.getByRole('button', { name: 'Save rule' }).click();
    await save(page);
    return rows(page).last();
  }

  test("a rule that can't work is opened after its save and its suggestion is a change to save, while a fixed rule is never sent", async ({ page, standin }) => {
    await store(page, standin, [SCHOOL]);
    const checks = checksOf(page);
    await open(page, 'collections', 'Collections');
    const row = await add(page, SCANNED);
    await expect(row.getByRole('button', { name: 'Can’t work' })).toHaveAttribute('aria-expanded', 'true');
    await expect(row).toHaveClass(/has-bad/);
    await expect(rows(page).first().locator('.adv-line')).toHaveCount(0);

    await row.getByRole('button', { name: 'Use this rule' }).click();
    await expect(row).toContainText('Documents dated in the last seven days');
    await expect(row).not.toHaveClass(/has-bad/);
    await expect(row.getByRole('button', { name: 'Edit rule' })).toBeFocused();
    await row.getByRole('button', { name: 'Edit rule' }).click();
    const dialog = page.getByRole('dialog', { name: 'Edit rule' });
    await expect(dialog.getByRole('textbox', { name: 'Value' })).toHaveValue('Documents dated in the last seven days');
    await page.keyboard.press('Escape');
    await save(page);
    await expect(row.getByText('This rule looks good')).toBeVisible();
    expect(checks).toEqual([SCANNED]);
  });

  test('a rule added or edited by keyboard keeps the keyboard through the save', async ({ page }) => {
    await open(page, 'collections', 'Collections');
    const press = (where, name) => where.getByRole('button', { name }).press('Enter');
    const value = (dialog) => dialog.getByRole('textbox', { name: 'Value' });
    const keptThroughSave = async () => {
      const edit = rows(page).last().getByRole('button', { name: 'Edit rule' });
      await expect(edit).toBeFocused();
      const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
      await press(bar(page), 'Save');
      await read;
      await expect(bar(page)).toHaveCount(0);
      await expect(edit).toBeFocused();
    };
    await press(page, 'Add rule');
    let dialog = page.getByRole('dialog', { name: 'Add rule' });
    await dialog.getByRole('combobox', { name: 'Kind' }).selectOption('ai');
    await value(dialog).fill(SCANNED);
    await press(dialog, 'Save rule');
    await keptThroughSave();

    await press(rows(page).last(), 'Edit rule');
    dialog = page.getByRole('dialog', { name: 'Edit rule' });
    await value(dialog).fill('Payslips and letters from an employer');
    await press(dialog, 'Save rule');
    await keptThroughSave();
  });

  test('a rule only moved keeps what was made of it and is not checked again', async ({ page, standin }) => {
    const checks = checksOf(page);
    await open(page, 'collections', 'Collections');
    await add(page, 'Payslips and letters from an employer');
    await expect(rows(page).last().getByText('This rule looks good')).toBeVisible();
    await standin.control('/ai', { mode: 'error500' });
    await add(page, SCANNED);
    await expect(rows(page).last().getByText('Saved, but not checked: the AI didn’t answer.')).toBeVisible();
    await standin.control('/ai', { mode: 'ok' });
    const asked = checks.length;

    await rows(page).last().getByRole('button', { name: 'Move up' }).click();
    await save(page);
    await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
    await expect(page.getByText('This rule looks good')).toHaveCount(0);
    expect(checks).toHaveLength(asked);
  });

  test('somebody who may not change every rule sees them without advice', async ({ page, standin }) => {
    await store(page, standin, [{ kind: 'ai', value: SCANNED }]);
    await page.route('**/api/me', async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), all_collections: false } });
    });
    const asked = [];
    page.on('request', (r) => { if (r.url().includes('/api/rule-advice')) asked.push(r.url()); });
    await open(page, 'collections', 'Collections');
    await expect(rows(page).first()).toContainText(SCANNED);
    await page.waitForLoadState('networkidle');
    await expect(page.locator('.adv-line')).toHaveCount(0);
    expect(asked).toEqual([]);
  });
});
