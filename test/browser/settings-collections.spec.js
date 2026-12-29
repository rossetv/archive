// The Collections panel: the folders, who opens each, and the rules that say what goes into which.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { boardRead } = require('./support/session');

// Every test changes collections or rules, so each has an Archive of its own.
test.use({ standinFlags: ['-docs', '13'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const panelOf = (page) => page.getByRole('dialog', { name: 'Collections', exact: true });
const rows = (page) => panelOf(page).locator('.routes > li:not(.else)');
const ruleForm = (page) => panelOf(page).locator('li.open form, form.route-add');

async function call(page, method, path, data) {
  const res = await page.request.fetch(path, { method, data, headers: { 'X-Archive': '1', Origin: new URL(page.url()).origin } });
  expect(res.status(), `${method} ${path}`).toBeLessThan(300);
  return res.status() === 204 ? null : res.json();
}
const stored = async (page) => (await call(page, 'GET', '/api/collection-rules')).rules.map((r) => `${r.value} > ${r.collection.name}`);
const collectionsNow = (page) => call(page, 'GET', '/api/collections');

async function open(page, address = 'collections') {
  await page.goto(`/#/settings/${address}`);
  await expect(panelOf(page).locator('.routes')).toBeVisible();
}
// Household is the usual one; Garden and Cellar are empty, and Garden takes what is about plants.
async function household(page, rules = [['ai', 'Seed catalogues', 'Garden']]) {
  await page.goto('/#/library');
  const { collections, default_id: usual, version } = await collectionsNow(page);
  const made = await call(page, 'PUT', '/api/collections', {
    version, default_id: usual, collections: [...collections.map(({ id, name }) => ({ id, name })), { name: 'Garden' }, { name: 'Cellar' }],
  });
  const id = (name) => made.collections.find((c) => c.name === name).id;
  await call(page, 'PUT', '/api/collection-rules', {
    version: made.version, rules: rules.map(([kind, value, name]) => ({ kind, value, collection_id: id(name) })),
  });
  return id;
}
async function addRule(page, text, into) {
  const form = panelOf(page).locator('form.route-add');
  await form.getByRole('textbox', { name: 'What it is' }).fill(text);
  await form.getByRole('combobox', { name: 'Goes to' }).selectOption({ label: into });
  await form.getByRole('button', { name: 'Add' }).click();
}

test('a rule added after someone else changed the collections is not saved over theirs, and what was typed stays', async ({ page, expectError }) => {
  await household(page);
  expectError(409, '/api/collection-rules');
  await open(page);
  await boardRead(page);
  const { collections, default_id: usual, version } = await collectionsNow(page);
  await call(page, 'PUT', '/api/collections', {
    version, default_id: usual, collections: [...collections.map(({ id, name }) => ({ id, name })), { name: 'Attic' }],
  });

  await addRule(page, 'Invoices for timber', 'Garden');

  await expect(panelOf(page).getByRole('alert')).toContainText('Someone else changed this');
  await expect(panelOf(page).locator('form.route-add').getByRole('textbox', { name: 'What it is' })).toHaveValue('Invoices for timber');
  await expect.poll(() => stored(page)).toEqual(['Seed catalogues > Garden']);
});

test('deleting a collection lists the rules that point to it, and only a yes deletes it with them', async ({ page }) => {
  await household(page, [['ai', 'Seed catalogues', 'Garden'], ['sender', '*@nursery.example.com', 'Garden'], ['ai', 'Wine lists', 'Cellar']]);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await panel.getByRole('button', { name: 'Delete', exact: true }).click();

  const question = panel.getByRole('group', { name: 'Delete Garden?' });
  await expect(question).toContainText('Seed catalogues');
  await expect(question).toContainText('Post from *@nursery.example.com');
  await expect(question).not.toContainText('Wine lists');
  await question.getByRole('button', { name: 'Cancel' }).click();
  expect((await collectionsNow(page)).collections.map((c) => c.name)).toContain('Garden');

  await panel.getByRole('button', { name: 'Delete', exact: true }).click();
  await question.getByRole('button', { name: 'Delete it' }).click();
  await expect(panel.getByRole('button', { name: /^Garden/ })).toHaveCount(0);
  await expect(rows(page)).toHaveText([/Wine lists/]);
  await expect.poll(() => stored(page)).toEqual(['Wine lists > Cellar']);
});

test('a delete that got no answer speaks of typed words only where there are some', async ({ page, expectError }) => {
  await household(page, [['ai', 'Wine lists', 'Cellar']]);
  expectError(0, '/api/collections');
  expectError(0, '/api/collections');
  await page.route('**/api/collections', (route) => (route.request().method() === 'PUT' ? route.abort('connectionreset') : route.fallback()));
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await press(page, 'Delete');
  await confirmDelete(page);
  await expect(panel.getByRole('alert')).toContainText('No answer came back');
  await expect(panel.getByRole('alert')).not.toContainText('What you typed');

  await typedRule(page).fill('Bulb orders');
  await press(page, 'Try again');
  await expect(panel.getByRole('alert')).toContainText('What you typed is still here');
  await expect(typedRule(page)).toHaveValue('Bulb orders');
});

test('the usual collection stands first, then the fullest, on the board and in the panel', async ({ page }) => {
  const all = [['Allotment', 0], ['Car', 17], ['Household', 3], ['Medical', 17], ['School', 23]];
  await page.route('**/api/collections', (route) => route.fulfill({
    json: { version: 'x', default_id: 3, collections: all.map(([name, documents], i) => ({ id: i + 1, name, documents, seen_by: [] })) },
  }));
  const order = ['Household', 'School', 'Car', 'Medical', 'Allotment'];
  await page.goto('/#/settings');
  await expect(page.locator('.board .shelf .stand b')).toHaveText(order);
  await open(page);
  await expect(panelOf(page).locator('.big-shelf .stand b')).toHaveText([...order, 'New']);
  // A new rule goes to the first that is not the usual one.
  await expect(ruleForm(page).getByRole('combobox', { name: 'Goes to' }).locator('option:checked')).toHaveText('School');
});

test('the usual collection and one with documents have no Delete', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  await expect(panel.getByText('Anything that fits nowhere else goes here.')).toBeVisible();
  await expect(panel.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0);

  const { collections, default_id: usual } = await collectionsNow(page);
  const full = collections.find((c) => c.id !== usual && c.documents > 0);
  await panel.getByRole('button', { name: new RegExp(`^${full.name}, `) }).click();
  await expect(panel.getByText('It can be deleted once it’s empty, in the Trash too.')).toBeVisible();
  await expect(panel.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0);
});

test('someone who does not see every collection gets them read only, without the names of the others', async ({ page, context, standin }) => {
  const id = await household(page, [['ai', 'Seed catalogues', 'Garden'], ['ai', 'Wine lists', 'Cellar']]);
  const made = await call(page, 'POST', '/api/groups', { name: 'Gardeners', perms: ['view', 'manage_settings'], all_collections: false, collection_ids: [id('Garden')] });
  const sam = (await call(page, 'GET', '/api/users')).users.find((u) => u.name.startsWith('Sam'));
  await call(page, 'PATCH', `/api/users/${sam.id}`, { name: sam.name, email: sam.email, group_ids: [made.id], version: sam.version });
  const [cookie] = await context.cookies();
  // Alex's library is still fetching its thumbnails, which the server would refuse Sam.
  await page.goto('about:blank');
  await context.addCookies([{ ...cookie, value: standin.info.sam.session }]);
  // The first page of a person new to this tab is the library, whatever was asked for.
  await page.goto('/#/library');
  await expect(page.getByRole('button', { name: 'Account: Sam' })).toBeVisible();
  await open(page);

  const panel = panelOf(page);
  await expect(panel.getByText('There may be files you cannot see')).toBeVisible();
  await expect(panel.getByRole('button', { name: /^Garden/ })).toBeVisible();
  await expect(rows(page)).toHaveText([/Seed catalogues/]);
  await expect(panel).not.toContainText(/Cellar|Wine lists/);
  await expect(panel.getByRole('textbox')).toHaveCount(0);
  await expect(panel.getByRole('combobox')).toHaveCount(0);
  await expect(panel.getByRole('button', { name: /^(New collection|Delete|Add$|Change|Move )/ })).toHaveCount(0);
});

test('the rows and the rule targets follow a rename, which saves on leaving the field', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await panel.getByRole('textbox', { name: 'Name of the collection' }).fill('Allotment');
  await panel.getByRole('textbox', { name: 'Name of the collection' }).press('Enter');

  await expect(panel.getByRole('button', { name: /^Allotment/ })).toBeVisible();
  await expect(rows(page).first()).toContainText('Allotment');
  await expect.poll(() => stored(page)).toEqual(['Seed catalogues > Allotment']);
});

test('a name already taken keeps the panel open with the words in the field', async ({ page, expectError }) => {
  await household(page);
  expectError(400, '/api/collections');
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await panel.getByRole('textbox', { name: 'Name of the collection' }).fill('Cellar');
  await panel.getByRole('button', { name: 'Close' }).click();

  await expect(panel.getByRole('alert')).toContainText('its own name');
  await expect(panel.getByRole('textbox', { name: 'Name of the collection' })).toHaveValue('Cellar');
});

test('a new collection is named before it is made, and takes a rule at once', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  const before = (await collectionsNow(page)).collections.length;
  await panel.getByRole('button', { name: 'New collection' }).click();
  await panel.locator('.new-one').getByRole('button', { name: 'Add' }).click();
  await expect(panel.locator('.new-one')).toContainText('Every collection needs a name.');
  expect((await collectionsNow(page)).collections).toHaveLength(before);

  await panel.locator('.new-one').getByRole('textbox', { name: 'Name' }).fill('Attic');
  await panel.locator('.new-one').getByRole('button', { name: 'Add' }).click();
  await expect(panel.getByRole('button', { name: /^Attic/ })).toHaveAttribute('aria-pressed', 'true');
  await addRule(page, 'Boxes in the loft', 'Attic');
  await expect(rows(page).first()).toContainText('Boxes in the loft');
  await expect.poll(() => stored(page)).toEqual(['Boxes in the loft > Attic', 'Seed catalogues > Garden']);
});

test('a rule is changed only by its Save, and Cancel puts it back', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Change: Seed catalogues' }).click();
  await ruleForm(page).getByRole('textbox', { name: 'What it is' }).fill('Bulb orders');
  await panel.getByRole('button', { name: 'Close' }).click();
  await expect(panel.getByRole('group', { name: 'Leave without saving?' })).toBeVisible();
  await panel.getByRole('button', { name: 'Keep editing' }).click();

  await panel.getByRole('button', { name: 'Cancel' }).click();
  await expect.poll(() => stored(page)).toEqual(['Seed catalogues > Garden']);

  await panel.getByRole('button', { name: 'Change: Seed catalogues' }).click();
  await ruleForm(page).getByRole('textbox', { name: 'What it is' }).fill('Bulb orders');
  await ruleForm(page).getByRole('button', { name: 'Save' }).click();
  await expect(rows(page)).toHaveText([/Bulb orders/]);
  await expect.poll(() => stored(page)).toEqual(['Bulb orders > Garden']);
});

test('rules move and are deleted as each is pressed, and the keyboard stays on them', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Cellar'], ['ai', 'Gamma', 'Garden']]);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Move up: Gamma' }).press('Enter');
  await expect(rows(page)).toHaveText([/Alpha/, /Gamma/, /Beta/]);
  await expect(panel.getByRole('button', { name: 'Move up: Gamma' })).toBeFocused();
  await panel.getByRole('button', { name: 'Delete: Alpha' }).press('Enter');
  await panel.getByRole('button', { name: 'Delete it' }).press('Enter');
  await expect(rows(page)).toHaveText([/Gamma/, /Beta/]);
  await expect(rows(page).first().locator(':focus')).toHaveCount(1);
  await expect.poll(() => stored(page)).toEqual(['Gamma > Garden', 'Beta > Cellar']);
});

test('a sender rule that is no address is refused in words, and a domain is read back', async ({ page }) => {
  await household(page, []);
  await open(page);
  const form = panelOf(page).locator('form.route-add');
  await form.getByRole('combobox', { name: 'Kind' }).selectOption({ label: 'Post from' });
  await addRule(page, 'nursery', 'Garden');
  await expect(form.getByText('or *@example.com')).toBeVisible();
  await addRule(page, '*@nursery.example.com', 'Garden');
  await expect(rows(page)).toHaveText([/Post from \*@nursery\.example\.com/]);
  await expect.poll(() => stored(page)).toEqual(['*@nursery.example.com > Garden']);
});

test('a rule that can never match, or whose person is gone, says so', async ({ page }) => {
  await household(page, []);
  await page.route('**/api/collection-rules', (route) => route.fulfill({
    json: {
      version: 'x',
      rules: [{ kind: 'recipient', value: 'other@example.com', collection: { id: 1, name: 'Household' } },
        { kind: 'uploader', user: { id: 99, name: 'Pat' }, user_removed: true, collection: { id: 1, name: 'Household' } }],
    },
  }));
  await open(page);
  await expect(rows(page).first()).toContainText('Never matches');
  await expect(rows(page).nth(1)).toContainText('This person was removed');
});

test('a written rule’s advice is offered under it, and using it saves those words', async ({ page }) => {
  await household(page);
  await page.route('**/api/rule-advice?*', (route) => route.fulfill({
    json: { ready: true, not_working: false, advice: [{ text: 'Seed catalogues', verdict: 'improve', reason: 'It is short.', rewrite: 'Catalogues from seed merchants' }] },
  }));
  await open(page);
  await expect(panelOf(page)).toContainText('Catalogues from seed merchants');
  await panelOf(page).getByRole('button', { name: 'Use this' }).click();
  await expect.poll(() => stored(page)).toEqual(['Catalogues from seed merchants > Garden']);
  await expect(rows(page).locator('.route')).toHaveText('Catalogues from seed merchants');
});

test('the suggestion used in an open rule leaves the collection just picked there to be saved', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Seed catalogues', 'Garden']]);
  await page.route('**/api/rule-advice?*', (route) => route.fulfill({
    json: { ready: true, not_working: false, advice: [{ text: 'Seed catalogues', verdict: 'broken', reason: 'It is short.', rewrite: 'Catalogues from seed merchants' }] },
  }));
  await open(page);
  const use = panelOf(page).getByRole('button', { name: 'Use this' });
  await panelOf(page).getByRole('button', { name: 'Change: Seed catalogues' }).click();
  const field = ruleForm(page).getByRole('textbox', { name: 'What it is' });
  await expect(use).toBeVisible();
  // Words of one's own are not what was judged.
  await field.fill('Seeds');
  await expect(use).toHaveCount(0);
  await field.fill('Seed catalogues');
  await ruleForm(page).getByRole('combobox', { name: 'Goes to' }).selectOption({ label: 'Cellar' });
  await use.click();
  await expect.poll(() => stored(page)).toEqual(['Alpha > Garden', 'Catalogues from seed merchants > Garden']);
  await expect(field).toHaveValue('Catalogues from seed merchants');
  await expect(field).toBeFocused();
  await ruleForm(page).getByRole('button', { name: 'Save' }).click();
  await expect.poll(() => stored(page)).toEqual(['Alpha > Garden', 'Catalogues from seed merchants > Cellar']);
});

test('an address with a number opens that rule', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Cellar']]);
  await open(page, 'collections/2');
  await expect(ruleForm(page).getByRole('textbox', { name: 'What it is' })).toHaveValue('Beta');
});

test('nothing made up is shown while the rules are slow to come', async ({ page }) => {
  await household(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/collection-rules', async (route) => { await held; await route.continue(); });
  await page.goto('/#/settings/collections');
  await expect(panelOf(page)).toBeVisible();
  await expect(panelOf(page).getByText('Everything else')).toHaveCount(0);
  await expect(panelOf(page).getByRole('button', { name: /documents|Empty/ })).toHaveCount(0);
  release();
  await expect(rows(page)).toHaveText([/Seed catalogues/]);
});

test('the panel does not scroll sideways, and the folders name who may open them', async ({ page }) => {
  await household(page);
  await open(page);
  await expect(panelOf(page).getByText('Who can open it')).toBeVisible();
  await expect(panelOf(page).locator('.openers')).toContainText('Alex');
  await noSidewaysScroll(page);
});

// The open rule's field, and the question a rule's bin asks.
const what = (page) => ruleForm(page).getByRole('textbox', { name: 'What it is' });
const leaving = (page) => panelOf(page).getByRole('group', { name: 'Leave without saving?' });
async function newCollection(page, name) {
  const collections = await collectionsNow(page);
  await call(page, 'PUT', '/api/collections', {
    version: collections.version, default_id: collections.default_id, collections: [...collections.collections.map(({ id, name: n }) => ({ id, name: n })), { name }],
  });
}
// Holds each save of the rules, or of the collections, back until release() is called.
async function holdSaves(page, path = '**/api/collection-rules') {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  const sent = [];
  await page.route(path, async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sent.push(route.request().postDataJSON());
    await held;
    return route.continue();
  });
  return { sent, release };
}

test('an open rule saved after a collection took an earlier rule with it is written over itself alone', async ({ page }) => {
  await household(page, [['ai', 'Seed catalogues', 'Garden'], ['ai', 'Wine lists', 'Cellar'], ['ai', 'Loft insulation papers', 'Cellar']]);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Change: Wine lists' }).click();
  await what(page).fill('Wine and beer lists');
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await panel.getByRole('button', { name: 'Delete', exact: true }).click();
  await panel.getByRole('button', { name: 'Delete it' }).click();
  await expect(panel.getByRole('button', { name: /^Garden/ })).toHaveCount(0);
  await ruleForm(page).getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => stored(page)).toEqual(['Wine and beer lists > Cellar', 'Loft insulation papers > Cellar']);
});

test('an open rule saved after someone else moved the rules is written over itself alone', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Garden'], ['ai', 'Gamma', 'Garden']]);
  await newCollection(page, 'Attic');
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Change: Beta' }).click();
  await what(page).fill('Beta, changed');
  const { rules, version } = await call(page, 'GET', '/api/collection-rules');
  await call(page, 'PUT', '/api/collection-rules', {
    version, rules: [rules[2], rules[0], rules[1]].map((r) => ({ kind: r.kind, value: r.value, collection_id: r.collection.id })),
  });
  // Asking about a delete reads the lists anew, so the screen shows their order.
  await panel.getByRole('button', { name: /^Attic/ }).click();
  await panel.getByRole('button', { name: 'Delete', exact: true }).click();
  await panel.getByRole('group', { name: 'Delete Attic?' }).getByRole('button', { name: 'Cancel' }).click();
  await expect(rows(page).first()).toContainText('Gamma');
  await ruleForm(page).getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => stored(page)).toEqual(['Gamma > Garden', 'Alpha > Garden', 'Beta, changed > Garden']);
});

test('an open rule that goes with its collection keeps what was typed, and is only added', async ({ page }) => {
  await household(page, [['ai', 'Seed catalogues', 'Garden'], ['ai', 'Wine lists', 'Cellar']]);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Change: Seed catalogues' }).click();
  await what(page).fill('Bulb orders');
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await panel.getByRole('button', { name: 'Delete', exact: true }).click();
  await panel.getByRole('button', { name: 'Delete it' }).click();

  await expect(panel.getByText('This rule is gone')).toBeVisible();
  await expect(what(page)).toHaveValue('Bulb orders');
  await ruleForm(page).getByRole('button', { name: 'Add' }).click();
  await expect(ruleForm(page).getByText('Pick where it goes.')).toBeVisible();
  await ruleForm(page).getByRole('combobox', { name: 'Goes to' }).selectOption({ label: 'Cellar' });
  await ruleForm(page).getByRole('button', { name: 'Add' }).click();
  await expect.poll(() => stored(page)).toEqual(['Bulb orders > Cellar', 'Wine lists > Cellar']);
});

test('the bin asks before a rule goes', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Delete: Seed catalogues' }).click();
  await expect(panel.getByRole('group', { name: 'Delete this rule?' })).toContainText('Seed catalogues');
  await page.keyboard.press('Escape');
  await expect(panel.getByRole('button', { name: 'Delete: Seed catalogues' })).toBeVisible();
  await expect.poll(() => stored(page)).toEqual(['Seed catalogues > Garden']);
});

test('a name being typed for a new collection outlives an earlier save coming back', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  const { sent, release } = await holdSaves(page);
  await addRule(page, 'Wine lists', 'Cellar');
  await expect.poll(() => sent.length).toBe(1);
  await panel.getByRole('button', { name: 'New collection' }).click();
  await panel.locator('.new-one').getByRole('textbox', { name: 'Name' }).fill('Att');
  release();
  await expect(rows(page)).toHaveCount(2);
  await page.keyboard.type('ic');

  await expect(panel.locator('.new-one').getByRole('textbox', { name: 'Name' })).toHaveValue('Attic');
  await expect(panel.locator('form.route-add').getByRole('textbox', { name: 'What it is' })).toHaveValue('');
});

test('another folder pressed with a new name typed asks before dropping it', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'New collection' }).click();
  const name = panel.locator('.new-one').getByRole('textbox', { name: 'Name' });
  await name.fill('Attic');
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await leaving(page).getByRole('button', { name: 'Keep editing' }).click();
  await expect(name).toHaveValue('Attic');

  await panel.getByRole('button', { name: /^Garden/ }).click();
  await leaving(page).getByRole('button', { name: 'Leave' }).click();
  await expect(panel.getByRole('textbox', { name: 'Name of the collection' })).toHaveValue('Garden');
});

test('another rule opened with the first one changed asks before dropping the change', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Cellar']]);
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Change: Alpha' }).click();
  await what(page).fill('Alpha, changed');
  await panel.getByRole('button', { name: 'Change: Beta' }).click();
  await leaving(page).getByRole('button', { name: 'Keep editing' }).click();
  await expect(what(page)).toHaveValue('Alpha, changed');

  await panel.getByRole('button', { name: 'Change: Beta' }).click();
  await leaving(page).getByRole('button', { name: 'Leave' }).click();
  await expect(what(page)).toHaveValue('Beta');
});

test('a refused delete of the open rule leaves what is typed in it counted as unsaved', async ({ page, expectError }) => {
  await household(page);
  expectError(400, '/api/collection-rules');
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: 'Change: Seed catalogues' }).click();
  await what(page).fill('Bulb orders');
  await page.route('**/api/collection-rules', (route) => (route.request().method() === 'PUT'
    ? route.fulfill({ status: 400, json: { error: 'not now' } }) : route.fallback()));
  await panel.getByRole('button', { name: 'Delete: Seed catalogues' }).click();
  await panel.getByRole('button', { name: 'Delete it' }).click();
  await expect(panel.getByRole('alert')).toContainText(/not now/i);
  // Another save draws the rules anew, the open one from what was typed in it.
  await panel.getByRole('combobox', { name: 'Everything else goes to' }).selectOption({ label: 'Cellar' });
  await expect(panel.locator('.else')).toContainText('Cellar');
  await expect.poll(async () => { const now = await collectionsNow(page); return now.collections.find((c) => c.id === now.default_id).name; }).toBe('Cellar');
  await expect(what(page)).toHaveValue('Bulb orders');
  await panel.getByRole('button', { name: 'Close' }).click();

  await expect(leaving(page)).toBeVisible();
  await expect(what(page)).toHaveValue('Bulb orders');
});

test('Enter pressed twice adds one rule, and one collection without a complaint', async ({ page }) => {
  await household(page, []);
  await open(page);
  const panel = panelOf(page);
  const { sent, release } = await holdSaves(page);
  const field = panel.locator('form.route-add').getByRole('textbox', { name: 'What it is' });
  await field.fill('Wine lists');
  await field.press('Enter');
  await field.press('Enter');
  release();
  await expect(rows(page)).toHaveCount(1);
  expect(sent).toHaveLength(1);

  await panel.getByRole('button', { name: 'New collection' }).click();
  const name = panel.locator('.new-one').getByRole('textbox', { name: 'Name' });
  await name.fill('Attic');
  // Held, so that the second press comes while the first save is still on its way and the field still there.
  const made = await holdSaves(page, '**/api/collections');
  await name.press('Enter');
  await name.press('Enter');
  made.release();
  await expect(panel.getByRole('button', { name: /^Attic/ })).toBeVisible();
  await expect(panel.getByRole('alert')).toHaveCount(0);
  expect(made.sent).toHaveLength(1);
});

test('a save that got no answer goes on from where it was started once tried again', async ({ page, expectError }) => {
  await household(page, []);
  await open(page);
  expectError(0, '/api/collection-rules');
  let first = true;
  await page.route('**/api/collection-rules', (route) => {
    if (route.request().method() !== 'PUT' || !first) return route.fallback();
    first = false;
    return route.abort('connectionreset');
  });
  await addRule(page, 'Wine lists', 'Cellar');
  await panelOf(page).getByRole('button', { name: 'Try again' }).click();

  await expect(rows(page)).toHaveText([/Wine lists/]);
  await expect(panelOf(page).locator('form.route-add').getByRole('textbox', { name: 'What it is' })).toHaveValue('');
});

const press = (page, name) => panelOf(page).getByRole('button', { name, exact: true }).click();
const confirmDelete = (page) => press(page, 'Delete it');
const typedRule = (page) => panelOf(page).locator('form.route-add').getByRole('textbox', { name: 'What it is' });
const newName = (page) => panelOf(page).locator('.new-one').getByRole('textbox', { name: 'Name' });

for (const [thing, path, save, field, landed] of [
  ['a changed rule', 'collection-rules', async (page) => {
    await press(page, 'Change: Alpha');
    await what(page).fill('Alpha, changed');
    await press(page, 'Save');
  }, async (page) => { await press(page, 'New collection'); return newName(page); }, (page) => expect(rows(page).first()).toContainText('Alpha, changed')],
  ['a deleted rule', 'collection-rules', async (page) => { await press(page, 'Delete: Alpha'); await confirmDelete(page); },
    async (page) => { await press(page, 'New collection'); return newName(page); }, (page) => expect(rows(page)).toHaveCount(1)],
  ['a rule moved to the end', 'collection-rules', (page) => press(page, 'Move up: Beta'),
    async (page) => { await press(page, 'New collection'); return newName(page); }, (page) => expect(rows(page).first()).toContainText('Beta')],
  ['a new collection', 'collections', async (page) => { await press(page, 'New collection'); await newName(page).fill('Attic'); await newName(page).press('Enter'); },
    typedRule, (page) => expect(panelOf(page).getByRole('button', { name: /^Attic/ })).toBeVisible()],
  ['a deleted collection', 'collections', async (page) => { await panelOf(page).getByRole('button', { name: /^Cellar/ }).click(); await press(page, 'Delete'); await confirmDelete(page); },
    typedRule, (page) => expect(panelOf(page).getByRole('button', { name: /^Cellar/ })).toHaveCount(0)],
]) {
  test(`${thing} that is saved late leaves the keyboard where somebody is typing by then`, async ({ page }) => {
    await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Garden']]);
    await open(page);
    const { sent, release } = await holdSaves(page, `**/api/${path}`);
    await save(page);
    await expect.poll(() => sent.length).toBe(1);
    const typing = await field(page);
    await typing.fill('Pay');
    release();
    await landed(page);

    await expect(typing).toBeFocused();
    await expect(typing).toHaveValue('Pay');
  });
}

test('a name being changed takes all that is typed while an added rule is saved', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  const { sent, release } = await holdSaves(page);
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await addRule(page, 'Wine lists', 'Cellar');
  await expect.poll(() => sent.length).toBe(1);
  await panel.getByRole('textbox', { name: 'Name of the collection' }).fill('Allot');
  release();
  await expect(rows(page)).toHaveCount(2);
  await page.keyboard.type('ment');
  await page.keyboard.press('Enter');

  await expect.poll(() => stored(page)).toEqual(['Wine lists > Cellar', 'Seed catalogues > Allotment']);
});

test('a rule typed at once after a rename says exactly what was typed', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  await page.route('**/api/**', async (route) => { await new Promise((go) => { setTimeout(go, 250); }); await route.fallback(); });
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await panel.getByRole('textbox', { name: 'Name of the collection' }).fill('Allotment');
  const form = panel.locator('form.route-add');
  const rule = form.getByRole('textbox', { name: 'What it is' });
  await rule.click();
  await page.keyboard.type('Letters about the allotment', { delay: 60 });

  await expect(panel.getByRole('button', { name: /^Allotment/ })).toBeVisible();
  await expect(rule).toHaveValue('Letters about the allotment');
  await form.getByRole('combobox', { name: 'Goes to' }).selectOption({ label: 'Allotment' });
  await form.getByRole('button', { name: 'Add' }).click();
  await expect.poll(() => stored(page)).toContain('Letters about the allotment > Allotment');
});

test('a deleted rule closes only itself, not the rule opened meanwhile', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Cellar']]);
  await open(page);
  const { sent, release } = await holdSaves(page);
  await press(page, 'Change: Alpha');
  await press(page, 'Delete: Alpha');
  await confirmDelete(page);
  await expect.poll(() => sent.length).toBe(1);
  await press(page, 'Change: Beta');
  await what(page).fill('Beta, changed');
  release();
  await expect(rows(page)).toHaveCount(1);

  await expect(what(page)).toHaveValue('Beta, changed');
  await press(page, 'Save');
  await expect.poll(() => stored(page)).toEqual(['Beta, changed > Cellar']);
});

test('words typed on in a rule after its Save stay when the save lands, and can be saved too', async ({ page }) => {
  // The words saved first may be gone by the time the server is asked to judge them.
  await page.route('**/api/rule-advice/check', (route) => route.fulfill({ json: { text: route.request().postDataJSON().text, verdict: 'works' } }));
  await household(page);
  await open(page);
  const { sent, release } = await holdSaves(page);
  await press(page, 'Change: Seed catalogues');
  await what(page).fill('Bulb');
  await what(page).press('Enter');
  await expect.poll(() => sent.length).toBe(1);
  await what(page).fill('Bulb orders');
  release();
  await expect(panelOf(page).getByRole('button', { name: 'Delete: Bulb', exact: true })).toBeVisible();

  await expect(what(page)).toHaveValue('Bulb orders');
  await press(page, 'Save');
  await expect.poll(() => stored(page)).toEqual(['Bulb orders > Garden']);
});

test('a name typed on after Add stays when the collection is made', async ({ page }) => {
  await household(page);
  await open(page);
  const { sent, release } = await holdSaves(page, '**/api/collections');
  await press(page, 'New collection');
  await newName(page).fill('Attic');
  await newName(page).press('Enter');
  await expect.poll(() => sent.length).toBe(1);
  await newName(page).fill('Attic boxes');
  release();
  await expect(panelOf(page).getByRole('button', { name: /^Attic,/ })).toBeVisible();

  await expect(newName(page)).toHaveValue('Attic boxes');
  await expect(newName(page)).toBeFocused();
});

// Says of the rule Alpha that it can't work.
const alphaFails = (page) => page.route('**/api/rule-advice?*', (route) => route.fulfill({
  json: { ready: true, not_working: false, advice: [{ text: 'Alpha', verdict: 'broken', reason: 'It is short.', rewrite: 'Letters about alpha' }] },
}));

for (const [how, words] of [['with words typed in it', 'Beta, changed'], ['with nothing typed in it', '']]) {
  test(`a suggestion saved late leaves another rule opened meanwhile, ${how}, as it is`, async ({ page }) => {
    await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Cellar']]);
    await alphaFails(page);
    await open(page, 'collections/1');
    const { sent, release } = await holdSaves(page);
    await press(page, 'Use this');
    await expect.poll(() => sent.length).toBe(1);
    await press(page, 'Change: Beta');
    if (words) await what(page).fill(words);
    release();
    await expect(panelOf(page).getByRole('button', { name: 'Change: Letters about alpha' })).toBeVisible();

    await expect(what(page)).toHaveValue(words || 'Beta');
    await expect(what(page)).toBeFocused();
    await press(page, 'Save');
    await expect.poll(() => stored(page)).toEqual(['Letters about alpha > Garden', `${words || 'Beta'} > Cellar`]);
  });
}

test('a Save pressed while the suggestion of the same rule is on its way does not undo it, and says it was not saved', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Cellar']]);
  await alphaFails(page);
  await open(page);
  const { sent, release } = await holdSaves(page);
  await press(page, 'Use this');
  await expect.poll(() => sent.length).toBe(1);
  await press(page, 'Change: Alpha');
  await ruleForm(page).getByRole('combobox', { name: 'Goes to' }).selectOption({ label: 'Cellar' });
  await press(page, 'Save');
  await expect(page.locator('.toast')).toContainText('Not saved');
  release();

  await expect(what(page)).toHaveValue('Letters about alpha');
  await expect(ruleForm(page).getByRole('combobox', { name: 'Goes to' }).locator('option:checked')).toHaveText('Cellar');
  await expect.poll(() => stored(page)).toEqual(['Letters about alpha > Garden', 'Beta > Cellar']);
  await press(page, 'Save');
  await expect.poll(() => stored(page)).toEqual(['Letters about alpha > Cellar', 'Beta > Cellar']);
});

test('of two rules that say the same, the one opened is the one changed, also after one above it goes', async ({ page }) => {
  await household(page, [['ai', 'Same', 'Garden'], ['ai', 'Beta', 'Cellar'], ['ai', 'Same', 'Garden'], ['ai', 'Delta', 'Cellar']]);
  await open(page);
  await rows(page).nth(2).locator('.route').click();
  await what(page).fill('Same, changed');
  await press(page, 'Delete: Beta');
  await confirmDelete(page);
  await expect(rows(page)).toHaveCount(3);
  await press(page, 'Save');

  await expect.poll(() => stored(page)).toEqual(['Same > Garden', 'Same, changed > Garden', 'Delta > Cellar']);
});

for (const [done, change, result] of [
  ['added', (page) => addRule(page, 'Wine lists', 'Cellar'), ['Wine lists', 'Alpha', 'Beta', 'Gamma']],
  ['moved', (page) => press(page, 'Move up: Gamma'), ['Alpha', 'Gamma', 'Beta']],
]) {
  test(`a rule ${done} whose answer was lost is not ${done} again by Try again once the lists were read anew`, async ({ page, expectError }) => {
    await household(page, [['ai', 'Alpha', 'Garden'], ['ai', 'Beta', 'Garden'], ['ai', 'Gamma', 'Garden']]);
    await open(page);
    expectError(0, '/api/collection-rules');
    expectError(409, '/api/collection-rules');
    const puts = [];
    await page.route('**/api/collection-rules', async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      puts.push(1);
      if (puts.length > 1) return route.fallback();
      await route.fetch();
      return route.abort('connectionreset');
    });
    const panel = panelOf(page);
    await change(page);
    await expect(panel.getByRole('alert')).toContainText('No answer');
    await panel.getByRole('button', { name: /^Cellar/ }).click();
    await press(page, 'Delete');
    await panel.getByRole('group', { name: 'Delete Cellar?' }).getByRole('button', { name: 'Cancel' }).click();
    await press(page, 'Try again');

    await expect(panel.getByRole('alert')).toContainText('Someone else changed this');
    expect(puts).toHaveLength(2);
    expect((await stored(page)).map((r) => r.split(' > ')[0])).toEqual(result);
  });
}

test('a rule can be saved while another is still being added', async ({ page }) => {
  await household(page);
  await open(page);
  const panel = panelOf(page);
  const { sent, release } = await holdSaves(page);
  await addRule(page, 'Wine lists', 'Cellar');
  await expect.poll(() => sent.length).toBe(1);
  await panel.getByRole('button', { name: 'Change: Seed catalogues' }).click();
  await what(page).fill('Bulb orders');
  await panel.locator('li.open').getByRole('button', { name: 'Save' }).click();
  release();
  await expect.poll(() => stored(page)).toEqual(['Wine lists > Cellar', 'Bulb orders > Garden']);
});

test('a new name that was refused stays until it is asked about', async ({ page, expectError }) => {
  await household(page);
  expectError(400, '/api/collections');
  await open(page);
  const panel = panelOf(page);
  const name = panel.getByRole('textbox', { name: 'Name of the collection' });
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await name.fill('Cellar');
  await name.press('Enter');
  await expect(panel.getByRole('alert')).toContainText('its own name');
  // Another save lands with the keyboard elsewhere.
  await addRule(page, 'Wine lists', 'Cellar');
  await expect(rows(page)).toHaveCount(2);
  await expect(name).toHaveValue('Cellar');

  await panel.getByRole('button', { name: 'New collection' }).click();
  await leaving(page).getByRole('button', { name: 'Keep editing' }).click();
  await panel.getByRole('button', { name: /^Household/ }).click();
  await expect(leaving(page)).toBeVisible();
  await panel.getByRole('button', { name: /^Household/ }).click();
  await expect(leaving(page).locator(':focus')).toHaveCount(1);
  await leaving(page).getByRole('button', { name: 'Leave' }).click();
  await expect(name).toHaveValue('Household');
});

test('“Added by” offers somebody who has not signed in yet', async ({ page }) => {
  await household(page);
  await call(page, 'POST', '/api/users', { name: 'Not Yet', email: 'not.yet@example.com', group_ids: [] });
  await open(page);
  const form = panelOf(page).locator('form.route-add');
  await form.getByRole('combobox', { name: 'Kind' }).selectOption({ label: 'Added by' });
  await form.getByRole('combobox', { name: 'Who' }).selectOption({ label: 'Not Yet' });
  await form.getByRole('button', { name: 'Add' }).click();
  await expect(rows(page).first()).toContainText('Anything Not Yet adds');
});

test('where a new rule goes stays as picked through another save, and is asked again once that folder is deleted', async ({ page }) => {
  const id = await household(page);
  await open(page);
  const panel = panelOf(page);
  const form = panel.locator('form.route-add');
  const goesTo = form.getByRole('combobox', { name: 'Goes to' });
  await form.getByRole('textbox', { name: 'What it is' }).fill('Wine lists');
  await goesTo.selectOption({ label: 'Cellar' });
  const reread = page.waitForResponse((r) => r.request().method() === 'GET' && r.url().endsWith('/api/collection-rules'));
  await panel.getByRole('combobox', { name: 'Everything else goes to' }).selectOption({ label: 'Garden' });
  await reread;
  await expect(panel.locator('.stand').first()).toContainText('Garden');
  await expect(goesTo).toHaveValue(String(id('Cellar')));

  await panel.getByRole('button', { name: /^Cellar/ }).click();
  await panel.getByRole('button', { name: 'Delete', exact: true }).click();
  await panel.getByRole('button', { name: 'Delete it' }).click();
  await expect(panel.getByRole('button', { name: /^Cellar/ })).toHaveCount(0);
  await expect(goesTo).toHaveValue('');
  await expect(form.getByRole('textbox', { name: 'What it is' })).toHaveValue('Wine lists');
});

test('a new collection made although its answer was lost is found by Try again', async ({ page, expectError }) => {
  await household(page, []);
  await open(page);
  expectError(0, '/api/collections');
  expectError(400, '/api/collections');
  let first = true;
  await page.route('**/api/collections', async (route) => {
    if (route.request().method() !== 'PUT' || !first) return route.fallback();
    first = false;
    await route.fetch();
    return route.abort('connectionreset');
  });
  await press(page, 'New collection');
  await newName(page).fill('Attic');
  await newName(page).press('Enter');
  await press(page, 'Try again');

  await expect(panelOf(page).getByRole('button', { name: /^Attic/ })).toHaveAttribute('aria-pressed', 'true');
  await expect(newName(page)).toHaveCount(0);
  await expect(panelOf(page).getByRole('alert')).toHaveCount(0);
});

test('the chosen folder pressed again with its new name refused, and left, shows the name it has', async ({ page, expectError }) => {
  await household(page);
  expectError(400, '/api/collections');
  await open(page);
  const panel = panelOf(page);
  await panel.getByRole('button', { name: /^Garden/ }).click();
  const name = panel.getByRole('textbox', { name: 'Name of the collection' });
  await name.fill('Cellar');
  await name.press('Enter');
  await expect(panel.getByRole('alert')).toContainText('its own name');
  await panel.getByRole('button', { name: /^Garden/ }).click();
  await leaving(page).getByRole('button', { name: 'Leave' }).click();
  await expect(name).toHaveValue('Garden');
});

test('“Use this” pressed again once saved, before the lists are read, says nothing', async ({ page }) => {
  await household(page, [['ai', 'Alpha', 'Garden']]);
  await alphaFails(page);
  await open(page, 'collections/1');
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/collection-rules', async (route) => {
    if (route.request().method() === 'GET') await held;
    return route.fallback();
  });
  const saved = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/api/collection-rules'));
  const reread = page.waitForRequest((r) => r.method() === 'GET' && r.url().endsWith('/api/collection-rules'));
  await press(page, 'Use this');
  await saved;
  await reread;
  await press(page, 'Use this');
  await expect(page.locator('.toast').filter({ hasText: 'Not saved' })).toHaveCount(0);
  release();
  await expect.poll(() => stored(page)).toEqual(['Letters about alpha > Garden']);
});

test('a Save pressed while the suggestion is tried again does not undo it', async ({ page, expectError }) => {
  await household(page, [['ai', 'Alpha', 'Garden']]);
  await alphaFails(page);
  await open(page);
  expectError(0, '/api/collection-rules');
  let puts = 0;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/collection-rules', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    puts += 1;
    if (puts === 1) return route.abort('connectionreset');
    await held;
    return route.fallback();
  });
  await press(page, 'Use this');
  await press(page, 'Try again');
  await expect.poll(() => puts).toBe(2);
  await press(page, 'Change: Alpha');
  await press(page, 'Save');
  await expect(page.locator('.toast')).toContainText('Not saved');
  release();
  await expect.poll(() => stored(page)).toEqual(['Letters about alpha > Garden']);
});

test('a collection there already is not taken for one whose answer was lost', async ({ page, expectError }) => {
  await household(page, []);
  await open(page);
  expectError(0, '/api/collections');
  expectError(400, '/api/collections');
  let first = true;
  await page.route('**/api/collections', async (route) => {
    if (route.request().method() !== 'PUT' || !first) return route.fallback();
    first = false;
    return route.abort('connectionreset');
  });
  await press(page, 'New collection');
  await newName(page).fill('Loft');
  await newName(page).press('Enter');
  await expect(panelOf(page).getByRole('button', { name: 'Try again' })).toBeVisible();
  await newName(page).fill('Garden');
  await newName(page).press('Enter');

  await expect(panelOf(page).getByRole('alert').filter({ hasText: 'own name' })).toBeVisible();
  await expect(newName(page)).toHaveValue('Garden');
});
