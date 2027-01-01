const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings'] });
test.describe.configure({ mode: 'parallel' });

const all = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;
const byName = async (page, name) => (await all(page)).find((a) => a.name === name);
const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => (await window.appModule('api.js')).api[m](p, b), [method, path, body]);
const panel = (page) => page.getByRole('dialog', { name: 'Filing' });
const question = (page, name) => panel(page).getByRole('group', { name });
const nameField = (page) => page.getByRole('textbox', { name: 'Name of the detail' });
const rule = (page) => page.getByRole('textbox', { name: 'What to write here' });
const changes = (page) => {
  const sent = [];
  page.on('request', (r) => { if (['DELETE', 'POST', 'PATCH'].includes(r.method()) && /\/api\/(attributes|taxonomy)/.test(r.url()) && !/impact|check/.test(r.url())) sent.push(`${r.method()} ${new URL(r.url()).pathname}`); });
  return sent;
};

async function open(page, name) {
  await page.goto('/#/library');
  const { key } = await byName(page, name);
  await page.goto(`/#/settings/attributes/${key}`);
  await expect(nameField(page)).toHaveValue(name);
  return key;
}

test('a page left before its save lands does not leave the list showing what was', async ({ page }) => {
  await open(page, 'Amount');
  const release = await held(page, /\/api\/attributes\/[^/?]+$/);
  await page.getByRole('switch', { name: 'Note the Amount' }).click();
  await panel(page).getByRole('button', { name: 'All details' }).click();
  await expect(panel(page).getByRole('button', { name: 'Open Amount' })).toHaveCount(0);
  release();
  await expect(panel(page).getByRole('button', { name: 'Open Amount' })).toBeVisible();
});

const senders = async (page) => (await (await page.request.get('/api/taxonomy/sender')).json()).values;
const named = (page, name) => page.getByRole('button', { name: `Change ${name}`, exact: true });
async function openSenders(page) {
  await page.goto('/#/settings/attributes/sender');
  await expect(page.getByRole('heading', { name: 'Senders it knows' })).toBeVisible();
}

// Holds an answer back until it is let go.
async function held(page, url) {
  let release;
  const wait = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => { await wait; await route.fallback(); });
  return release;
}

test('somebody who does not see every collection is offered no merge or delete', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), all_collections: false } });
  });
  await open(page, 'Team');
  await expect(page.getByRole('button', { name: 'Change Under-12s' })).toBeVisible();
  await expect(page.getByRole('button', { name: /^(Delete|Merge into another…|Choose several)$/ })).toHaveCount(0);
  await page.getByRole('button', { name: 'Change Under-12s' }).click();
  await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Same as…' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Delete Under-12s' })).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('an address for a detail that is not there opens the list', async ({ page }) => {
  await page.goto('/#/settings/attributes/a9999');
  await expect(page.getByRole('button', { name: 'Open Sender' })).toBeVisible();
  await expect(page).toHaveURL(/#\/settings\/attributes$/);
});

test.describe('changing', () => {
  test.use({ ownStandin: true });

  test('the usual collection stands first among the folders', async ({ page }) => {
    await page.route('**/api/collections', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      await route.fulfill({ response: res, json: { ...body, collections: [...body.collections].reverse() } });
    });
    await open(page, 'Team');
    const { collections, default_id: usual } = await (await page.request.get('/api/collections')).json();
    await expect(panel(page).locator('.sb-where button[aria-pressed]').first()).toHaveAccessibleName(collections.find((c) => c.id === usual).name);
  });

  test('what is chosen is saved as it is pressed, and a collection always has to be left', async ({ page, expectError }) => {
    const key = await open(page, 'Team');
    const choices = page.getByRole('group', { name: 'When it isn’t sure' }).getByRole('button');
    await expect(choices).toHaveText(['Use its best guess', 'Ask me', 'Leave it empty']);
    // Each of the three, starting from another than the detail had.
    for (const [name, unsure] of [['Use its best guess', 'guess'], ['Leave it empty', 'leave'], ['Ask me', 'ask']]) {
      await page.getByRole('button', { name }).click();
      await expect.poll(async () => (await byName(page, 'Team')).unsure).toBe(unsure);
      await expect(page.getByRole('button', { name })).toHaveAttribute('aria-pressed', 'true');
    }
    await page.reload();
    await expect(page.getByRole('button', { name: 'Ask me' })).toHaveAttribute('aria-pressed', 'true');
    await page.getByRole('switch', { name: 'Show it in the Library list' }).click();
    await page.getByRole('button', { name: 'Car', exact: true }).click();
    await expect.poll(async () => { const a = await byName(page, 'Team'); return [a.unsure, a.on_rows, a.collections.length]; }).toEqual(['ask', true, 2]);

    await page.getByRole('button', { name: 'Car', exact: true }).click();
    await expect.poll(async () => (await byName(page, 'Team')).collections.length).toBe(1);
    // None chosen is refused, and the folder stays pressed.
    expectError(400, `/api/attributes/${key}`);
    await page.getByRole('button', { name: 'Sam’s school', exact: true }).click();
    await expect(panel(page).getByRole('alert')).toContainText(/collection/i);
    await expect(page.getByRole('button', { name: 'Sam’s school', exact: true })).toHaveAttribute('aria-pressed', 'true');

    await page.getByRole('combobox', { name: 'On documents in' }).selectOption('all');
    await expect.poll(async () => (await byName(page, 'Team')).everywhere).toBe(true);
  });

  test('a collection the reader cannot see is told as another, and is still there after they save', async ({ page, standin }) => {
    await page.goto('/#/library');
    const { users } = await api(page, 'get', '/api/users');
    const sam = users.find((u) => u.email.startsWith('sam'));
    const { groups, collections } = await api(page, 'get', '/api/groups');
    const theirs = groups.filter((g) => sam.groups.some((s) => s.id === g.id)).flatMap((g) => g.collections.map((c) => c.id));
    const hidden = collections.find((c) => !theirs.includes(c.id));
    const { key } = await byName(page, 'Team');
    await api(page, 'patch', `/api/attributes/${key}`, { everywhere: false, collections: [hidden.id] });
    const group = await api(page, 'post', '/api/groups', { name: 'Sam settles', perms: ['view', 'manage_settings'], all_collections: false, collection_ids: theirs });
    await api(page, 'patch', `/api/users/${sam.id}`, { name: sam.name, group_ids: [group.id], version: sam.version });
    const stored = async () => {
      const res = await page.request.get('/api/attributes', { headers: { cookie: `__Host-archive=${standin.info.alex.session}` } });
      const a = (await res.json()).attributes.find((x) => x.key === key);
      return [a.everywhere, a.collections];
    };
    // The first person's page is left before the cookie changes, or what it still asks for is refused.
    await page.goto('about:blank');
    await page.context().addCookies([{ name: '__Host-archive', value: standin.info.sam.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);

    // The app sends whoever takes over from another to the Library first.
    await page.goto('/#/library');
    await expect(page.getByRole('button', { name: 'Account: Sam' })).toBeVisible();
    await page.goto('/#/settings/attributes');
    await expect(page.locator('.index-card > div').filter({ hasText: 'Team' })).toContainText('another collection');
    await page.getByRole('button', { name: 'Open Team' }).click();
    await expect(panel(page)).toContainText('Also in 1 collection you can’t see. It stays.');
    await expect(panel(page)).not.toContainText(hidden.name);
    await page.getByRole('button', { name: 'Ask me' }).click();
    await expect(page.locator('.saved-mark.on:not(.busy)')).toBeVisible();
    expect(await stored()).toEqual([false, [hidden.id]]);
  });

  test('a new name and a new rule typed together are sent by Save alone, in one save and one check', async ({ page }) => {
    const key = await open(page, 'Team');
    const sent = [];
    page.on('request', (r) => {
      const { pathname } = new URL(r.url());
      if (r.method() === 'PATCH' || pathname === '/api/attributes/check') sent.push([r.method(), pathname, r.postDataJSON()]);
    });
    const text = 'The sports team or school club the document is about. Leave it empty for anything else.';
    await nameField(page).fill('Squad');
    await rule(page).fill(text);
    await rule(page).blur();
    await panel(page).locator('.sb-typed').getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.getByText('Your rule: This rule looks good')).toBeAttached();
    expect(sent).toEqual([
      ['PATCH', `/api/attributes/${key}`, expect.objectContaining({ name: 'Squad', rule: text })],
      ['POST', '/api/attributes/check', expect.objectContaining({ name: 'Squad', rule: text })],
    ]);
    await expect(page.getByRole('group', { name: 'Saved for new documents' })).toBeInViewport({ ratio: 0.99 });
  });

  test('what is pressed is saved at once, and leaves a typed rule waiting for Save', async ({ page }) => {
    await open(page, 'Team');
    const { rule: was } = await byName(page, 'Team');
    await rule(page).fill('The sports team the document is about.');
    await page.getByRole('button', { name: 'Ask me' }).click();
    await expect.poll(async () => (await byName(page, 'Team')).unsure).toBe('ask');
    await expect(page.locator('.saved-mark.on:not(.busy)')).toBeVisible();
    expect((await byName(page, 'Team')).rule).toBe(was);
    await expect(rule(page)).toHaveValue('The sports team the document is about.');
    await expect(panel(page).locator('.sb-typed').getByRole('button', { name: 'Save', exact: true })).toBeEnabled();
  });

  test('advice on a rule stands open with what can be done, and a press goes on under it as it comes', async ({ page }) => {
    await page.route('**/api/attributes/check', async (route) => {
      await gate;
      await route.fulfill({ json: { text: 'The team.', verdict: 'improve', reason: 'It is short.', rewrite: 'The sports team named in it.' } });
    });
    let come;
    const gate = new Promise((resolve) => { come = resolve; });
    await open(page, 'Team');
    await rule(page).fill('The team.');
    await rule(page).press('Enter');
    await expect(page.getByRole('group', { name: 'Saved for new documents' }).getByRole('button', { name: 'Check them' })).toBeEnabled();
    const ask = page.getByRole('button', { name: 'Ask me' });
    const checked = page.waitForResponse('**/api/attributes/check');
    await ask.hover();
    await page.mouse.down();
    come();
    await (await checked).finished();
    await page.waitForTimeout(150);
    await page.mouse.up();
    await expect(ask).toHaveAttribute('aria-pressed', 'true');
    const advice = page.locator('.sb-advised');
    await expect(advice).toContainText('It is short.');
    await expect(advice.getByRole('button', { name: 'Keep mine' })).toBeVisible();
    // The suggestion is for the rule: a name being typed beside it waits for Save.
    await nameField(page).fill('Squad');
    await advice.getByRole('button', { name: 'Use this' }).click();
    await expect.poll(async () => (await byName(page, 'Team'))?.rule).toBe('The sports team named in it.');
    await expect(nameField(page)).toHaveValue('Squad');
    await expect(panel(page).locator('.sb-typed').getByRole('button', { name: 'Save', exact: true })).toBeEnabled();
    // The rule before the suggestion is a press away.
    const { rule: was } = await byName(page, 'Team');
    await panel(page).getByRole('button', { name: 'Put the wording back' }).click();
    await expect.poll(async () => (await byName(page, 'Team')).rule).not.toBe(was);
    expect((await byName(page, 'Team')).rule).toBe('The team.');
  });

  test('once the rule is edited, filling the empty ones stays beside checking them all, each its own way', async ({ page }) => {
    await open(page, 'Team');
    const ways = [];
    page.on('request', (r) => { if (r.url().endsWith('/api/reprocess/estimate')) ways.push(r.postDataJSON().subjects.map((s) => s.way).join()); });
    await rule(page).fill('The sports team the document is about.');
    await rule(page).press('Enter');
    const foot = page.locator('.sb-foot');
    for (const [label, way] of [[/^Check .*filed/, 'redo'], ['Fill in older ones', 'fill']]) {
      await foot.getByRole('button', { name: label }).click();
      await expect.poll(() => ways.at(-1)).toBe(way);
      await panel(page).locator('.asked').getByRole('button', { name: 'Cancel' }).click();
      await expect(panel(page).locator('.asked')).toHaveCount(0);
    }
  });

  test('a rule someone else changed meanwhile is not written over', async ({ page }) => {
    const key = await open(page, 'Team');
    await api(page, 'patch', `/api/attributes/${key}`, { rule: 'Theirs.' });
    // Another save of the same detail reads theirs, which the field still does not show.
    await page.getByRole('button', { name: 'Ask me' }).click();
    await expect(page.locator('.saved-mark.on:not(.busy)')).toBeVisible();
    await rule(page).fill('Mine.');
    await rule(page).press('Enter');
    await expect(panel(page).getByRole('alert')).toContainText('Someone else changed this');
    expect((await byName(page, 'Team')).rule).toBe('Theirs.');
  });

  test('a detail is renamed by Enter, and a taken name is refused and stays in the field', async ({ page, expectError }) => {
    const key = await open(page, 'Team');
    expectError(400, `/api/attributes/${key}`);
    await nameField(page).fill('Club');
    await nameField(page).press('Enter');
    await expect(panel(page).getByRole('alert')).toContainText('“Club”');
    await expect(nameField(page)).toHaveValue('Club');
    await nameField(page).fill('Squad');
    await nameField(page).press('Enter');
    await expect.poll(async () => (await all(page)).find((a) => a.key === key).name).toBe('Squad');
  });

  test('a name being typed keeps every letter, its caret and its place as unsaved while an earlier rename lands', async ({ page }) => {
    await openSenders(page);
    const [first, second] = await senders(page);
    const field = page.getByRole('textbox', { name: 'Name', exact: true });
    const unsaved = () => page.evaluate(() => !dispatchEvent(new Event('archive:unsaved', { cancelable: true })));
    const stored = async (id) => (await senders(page)).find((v) => v.id === id).name;
    const release = await held(page, '**/rename');
    await named(page, first.name).click();
    await page.keyboard.type('First renamed');
    await named(page, second.name).click();
    await page.keyboard.type('Second named');
    for (let i = 0; i < 'named'.length; i += 1) await page.keyboard.press('ArrowLeft');
    release();
    await expect(named(page, 'First renamed')).toBeVisible();
    await expect(field).toHaveValue('Second named');
    expect(await unsaved()).toBe(true);
    await page.keyboard.type('re');
    await expect(field).toHaveValue('Second renamed');
    await page.keyboard.press('Enter');
    await expect.poll(() => stored(second.id)).toBe('Second renamed');
    expect(await stored(first.id)).toBe('First renamed');
    await expect.poll(unsaved).toBe(false);
  });

  // Down, held while what the names wait for is answered, and up.
  async function pressAcross(page, target, answer) {
    await target.hover();
    await page.mouse.down();
    await answer();
    await page.waitForTimeout(150);
    await page.mouse.up();
  }

  test('one press on another name opens it, though the first is refused before it is let go', async ({ page, expectError }) => {
    await openSenders(page);
    const [first, second] = await senders(page);
    expectError(422, `/api/taxonomy/sender/${first.id}/rename`);
    await page.route('**/rename', (route) => route.fulfill({ status: 422, json: { error: 'not today' } }));
    await named(page, first.name).click();
    await page.keyboard.type('First renamed');
    const refused = page.waitForResponse('**/rename');
    await pressAcross(page, named(page, second.name), async () => (await refused).finished());
    await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(second.name);
  });

  test('one press on another name opens it, though the names are read anew before it is let go', async ({ page }) => {
    await openSenders(page);
    const [first, second] = await senders(page);
    const release = await held(page, '**/api/taxonomy/sender');
    const read = page.waitForResponse('**/api/taxonomy/sender');
    await named(page, first.name).click();
    await page.keyboard.type('First renamed');
    const asked = page.waitForRequest('**/api/taxonomy/sender');
    await page.keyboard.press('Enter');
    await asked;
    await pressAcross(page, named(page, second.name), async () => { release(); await (await read).finished(); });
    await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(second.name);
  });

  test('a name typed whole before an earlier rename lands is saved as it is left', async ({ page }) => {
    await openSenders(page);
    const [first, second] = await senders(page);
    const release = await held(page, '**/rename');
    await named(page, first.name).click();
    await page.keyboard.type('First renamed');
    await named(page, second.name).click();
    await page.keyboard.type('Second renamed');
    release();
    await expect(named(page, 'First renamed')).toBeVisible();
    await page.getByRole('button', { name: 'Done', exact: true }).click();
    await expect.poll(async () => (await senders(page)).find((v) => v.id === second.id).name).toBe('Second renamed');
  });

  test('a detail is deleted only after what its documents lose is shown, and by its own button', async ({ page }) => {
    const key = await open(page, 'Club');
    const sent = changes(page);
    const release = await held(page, '**/impact');
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    const ask = question(page, 'Delete “Club”?');
    await expect(ask.getByRole('button', { name: 'Delete Club' })).toBeDisabled();
    release();
    await expect(ask).toContainText('will lose their Club');
    await expect(ask).toContainText('You can undo this in Activity for 30 days.');
    await expect(ask.getByRole('button', { name: 'Cancel' })).toBeFocused();
    await ask.getByRole('button', { name: 'Cancel' }).click();
    expect(sent).toEqual([]);

    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await ask.getByRole('button', { name: 'Delete Club' }).click();
    await expect(page.getByRole('button', { name: 'Open Sender' })).toBeVisible();
    expect((await all(page)).map((a) => a.key)).not.toContain(key);
  });

  test('a detail is merged into another only after what moves is shown', async ({ page }) => {
    const key = await open(page, 'Club');
    const sent = changes(page);
    const release = await held(page, '**/merge-impact*');
    await page.getByRole('button', { name: 'Merge into another…' }).click();
    await panel(page).locator('.asked').getByRole('button', { name: 'Team', exact: true }).click();
    const ask = question(page, 'Merge Club into Team?');
    await expect(ask.getByRole('button', { name: 'Merge into Team' })).toBeDisabled();
    release();
    await expect(ask).toContainText(/\d+ documents? (has|have) Club filled in/);
    await expect(ask).toContainText('You can undo this in Activity for 30 days.');
    await ask.getByRole('button', { name: 'Keep both' }).click();
    expect(sent).toEqual([]);

    await page.getByRole('button', { name: 'Merge into another…' }).click();
    await panel(page).locator('.asked').getByRole('button', { name: 'Team', exact: true }).click();
    await ask.getByRole('button', { name: 'Merge into Team' }).click();
    await expect(page.getByRole('button', { name: 'Open Sender' })).toBeVisible();
    expect((await all(page)).map((a) => a.key)).not.toContain(key);
  });

  test('off keeps the values and offers no fill', async ({ page }) => {
    await open(page, 'Team');
    await page.getByRole('switch', { name: 'Note the Team' }).click();
    await expect(panel(page)).toContainText('Its values are kept');
    await expect(page.getByRole('button', { name: /Fill in/ })).toHaveCount(0);
    expect((await byName(page, 'Team')).on).toBe(false);
  });
});

test.describe('a detail\'s page', () => {
  test.use({ ownStandin: true });

  test('Escape asks before words typed in the rule are dropped', async ({ page }) => {
    await open(page, 'Team');
    await rule(page).fill('Typed and not saved.');
    await page.keyboard.press('Escape');
    await expect(question(page, 'Leave without saving?')).toBeVisible();
    await question(page, 'Leave without saving?').getByRole('button', { name: 'Keep editing' }).click();
    await expect(rule(page)).toHaveValue('Typed and not saved.');
  });

  test('closing while Save still reads what stands says that the words are being saved', async ({ page }) => {
    await open(page, 'Team');
    await rule(page).fill('The sports team the document is about.');
    const release = await held(page, /\/api\/attributes$/);
    const asked = page.waitForRequest(/\/api\/attributes$/);
    await rule(page).press('Enter');
    await asked;
    await panel(page).locator('.panel-top').getByRole('button', { name: 'Close', exact: true }).click();
    await expect(question(page, 'Leave without saving?')).toContainText('still being saved');
    release();
    await expect(panel(page)).toHaveCount(0);
    expect((await byName(page, 'Team')).rule).toBe('The sports team the document is about.');
  });

  test('the wording before a suggestion is not offered beside what somebody else has saved since', async ({ page }) => {
    await page.route('**/api/attributes/check', (route) => route.fulfill({ json: { text: 'The team.', verdict: 'improve', reason: 'It is short.', rewrite: 'The sports team named in it.' } }));
    const key = await open(page, 'Team');
    await rule(page).fill('The team.');
    await rule(page).press('Enter');
    await page.locator('.sb-advised').getByRole('button', { name: 'Use this' }).click();
    const back = panel(page).getByRole('button', { name: 'Put the wording back' });
    await expect(back).toBeVisible();
    await nameField(page).fill('Squad');
    await expect(back).toBeVisible();
    await api(page, 'patch', `/api/attributes/${key}`, { name: 'Side', rule: 'Theirs.' });
    await nameField(page).press('Enter');
    await expect(panel(page).getByRole('alert')).toContainText('The name is now “Side”');
    await expect(back).toBeHidden();
    expect((await byName(page, 'Side')).rule).toBe('Theirs.');
  });

  test('All details goes back to where one was in the list, on that detail', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 700 });
    await page.goto('/#/settings/rules');
    const row = panel(page).getByRole('button', { name: 'Open Team' });
    // The examples draw the rows anew as they come.
    await expect(panel(page).locator('.index-card dd').first()).not.toBeEmpty();
    await row.scrollIntoViewIfNeeded();
    const top = () => row.evaluate((el) => Math.round(el.getBoundingClientRect().top));
    // As it stood when it was pressed, after whatever the press itself scrolled.
    await row.evaluate((el) => el.addEventListener('click', () => { window.was = Math.round(el.getBoundingClientRect().top); }, { once: true, capture: true }));
    await row.click();
    await expect(nameField(page)).toHaveValue('Team');
    await panel(page).getByRole('button', { name: 'All details' }).click();
    await expect(row).toBeFocused();
    await expect.poll(top).toBe(await page.evaluate(() => window.was));
  });

  test('a date detail is renamed and checked without a list of names to read anew', async ({ page }) => {
    await page.goto('/#/library');
    const { key } = (await all(page)).find((a) => a.kind === 'date');
    await api(page, 'patch', `/api/attributes/${key}`, { on: true });
    await page.goto(`/#/settings/attributes/${key}`);
    await rule(page).fill('The date by which this has to be paid.');
    await nameField(page).fill('Pay by');
    await nameField(page).press('Enter');
    await page.getByRole('group', { name: 'Saved for new documents' }).getByRole('button', { name: 'Check them' }).click();
    await expect(page.locator('.p-filing .rp-job.done')).toBeVisible({ timeout: 20_000 });
    const { documents } = (await all(page)).find((a) => a.key === key);
    await expect(panel(page).locator('.side-head .hint')).toContainText(documents ? `on ${documents} document` : 'for new documents');
  });

  test('added again after somebody else deleted it, a detail is set as it was', async ({ page }) => {
    const key = await open(page, 'Team');
    await page.getByRole('button', { name: 'Ask me' }).click();
    await expect.poll(async () => (await byName(page, 'Team')).unsure).toBe('ask');
    await rule(page).fill('Mine.');
    await api(page, 'del', `/api/attributes/${key}?confirm=1`);
    await rule(page).press('Enter');
    await expect(panel(page).getByRole('alert')).toContainText('deleted');
    await panel(page).locator('.sb-typed').getByRole('button', { name: 'Save', exact: true }).click();
    await expect.poll(async () => (await byName(page, 'Team'))?.unsure).toBe('ask');
  });
});
