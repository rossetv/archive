const { test, expect } = require('./support/fixtures');
const { quiet } = require('./support/session');
const { noSidewaysScroll } = require('./support/helpers');

// These tests change people and groups, so this file gets a stand-in nothing else uses.
test.use({ standinFlags: ['-docs', '11'] });
test.describe.configure({ mode: 'parallel' });

// Calls the API as the administrator, whoever the page is signed in as.
async function asAdmin(playwright, standin, fn) {
  const api = await playwright.request.newContext({
    baseURL: standin.url,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.alex.session}`, 'X-Archive': '1', Origin: new URL(standin.url).origin },
  });
  try {
    return await fn(api);
  } finally {
    await api.dispose();
  }
}

test('an invite can name what its person sees, and can be renewed and cancelled', async ({ page }) => {
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Invite someone' });
  await dialog.getByRole('textbox', { name: 'Name' }).fill('Nora');
  await dialog.getByRole('textbox', { name: 'Email' }).fill('nora@example.com');
  const collection = (await (await page.request.get('/api/groups')).json()).collections[0];
  await dialog.locator('div', { has: page.getByText('Or only these collections', { exact: true }) }).last()
    .getByRole('checkbox', { name: collection.name }).click();
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
  await page.getByRole('dialog', { name: 'Invite link' }).getByRole('button', { name: 'Done' }).click();

  const { groups } = await (await page.request.get('/api/groups')).json();
  const own = groups.find((g) => g.name === 'Shared with Nora');
  expect(own).toMatchObject({ perms: ['view'], collections: [{ id: collection.id }] });

  await noSidewaysScroll(page);
  await page.getByRole('button', { name: 'Renew the invite for Nora' }).click();
  await page.getByRole('dialog', { name: 'New invite link for Nora' }).getByRole('button', { name: 'Done' }).click();
  await page.getByRole('button', { name: 'Cancel the invite for Nora' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel invite' }).click();
  await expect(page.getByRole('button', { name: 'Renew the invite for Nora' })).toHaveCount(0);
  expect((await (await page.request.get('/api/groups')).json()).groups.map((g) => g.name)).not.toContain('Shared with Nora');
});

test('a refused invite leaves no group behind', async ({ page, expectError }) => {
  expectError(409, '/api/invites');
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Invite someone' });
  await dialog.getByRole('textbox', { name: 'Name' }).fill('Twin');
  await dialog.getByRole('textbox', { name: 'Email' }).fill('alex@example.com');
  const before = (await (await page.request.get('/api/groups')).json());
  await dialog.locator('div', { has: page.getByText('Or only these collections', { exact: true }) }).last()
    .getByRole('checkbox', { name: before.collections[0].name }).click();
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
  await expect(dialog.getByRole('alert')).toBeVisible();
  expect((await (await page.request.get('/api/groups')).json()).groups).toHaveLength(before.groups.length);
});

test('a tab that fails to load says so and can be tried again', async ({ page, expectError }) => {
  expectError(500, '/api/groups');
  await page.goto('/#/settings/users');
  await expect(page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
  await page.route('**/api/groups', (route) => route.fulfill({ status: 500, json: { error: 'no luck' } }), { times: 1 });
  await page.getByRole('tab', { name: 'Groups' }).click();
  await expect(page.getByRole('heading', { name: 'This page didn’t load' })).toBeVisible();
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('button', { name: 'New group' })).toBeVisible();
});

test('a group with people in it is not offered for deletion', async ({ page }) => {
  await page.goto('/#/settings/users');
  await page.getByRole('tab', { name: 'Groups' }).click();
  const { groups } = await (await page.request.get('/api/groups')).json();
  const full = groups.find((g) => g.members > 0);
  await page.getByRole('button', { name: `Edit ${full.name}`, exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
  const dialog = page.getByRole('dialog', { name: `Delete “${full.name}”?` });
  await expect(dialog).toContainText('Move them to another group first');
  await expect(dialog.getByRole('button', { name: 'Delete group' })).toHaveCount(0);
});

test.describe('for someone who may manage people and nothing else', () => {
  test.use({ user: 'robin' });

  test('the page works, and groups that give more cannot be changed', async ({ page, standin, playwright }) => {
    await asAdmin(playwright, standin, async (api) => {
      const made = await api.post('/api/groups', { data: { name: 'People managers', perms: ['manage_users'], all_collections: false, collection_ids: [] } });
      expect(made.status(), await made.text()).toBe(201);
      const group = await made.json();
      const { users } = await (await api.get('/api/users')).json();
      const robin = users.find((u) => u.email.startsWith('robin'));
      expect((await api.patch(`/api/users/${robin.id}`, { data: { name: robin.name, group_ids: [group.id], version: robin.version } })).status()).toBe(200);
    });

    await page.goto('/#/settings/users');
    await expect(page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
    await expect(page.locator('.people-tbl')).toContainText('robin');
    await noSidewaysScroll(page);

    await page.getByRole('tab', { name: 'Groups' }).click();
    await expect(page.getByRole('button', { name: 'Edit People managers' })).toBeVisible();
    await expect(page.locator('.group-locked').first()).toBeVisible();
  });

  test('an invite that gives more than they have cannot be renewed or cancelled', async ({ page, standin, playwright }) => {
    await asAdmin(playwright, standin, async (api) => {
      const { groups } = await (await api.get('/api/groups')).json();
      const more = groups.find((g) => g.perms.includes('manage_settings'));
      const sent = await api.post('/api/invites', { data: { name: 'Dana', email: 'dana@example.com', group_ids: [more.id] } });
      expect(sent.status(), await sent.text()).toBe(201);
      const made = await api.post('/api/groups', { data: { name: 'Invite managers', perms: ['manage_users'], all_collections: false, collection_ids: [] } });
      const { users } = await (await api.get('/api/users')).json();
      const robin = users.find((u) => u.email.startsWith('robin'));
      expect((await api.patch(`/api/users/${robin.id}`, { data: { name: robin.name, group_ids: [(await made.json()).id], version: robin.version } })).status()).toBe(200);
    });
    await page.goto('/#/settings/users');
    await expect(page.locator('.invite-row', { hasText: 'dana@example.com' })).toContainText('only someone who has as much');
    await expect(page.getByRole('button', { name: 'Renew the invite for Dana' })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Cancel the invite for Dana' })).toHaveCount(0);
  });
});

test('removing a person says first which mail addresses and invites go with them', async ({ page }) => {
  const { users } = await (await page.request.get('/api/users')).json();
  const robin = users.find((u) => u.email.startsWith('robin'));
  await page.route('**/api/users', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    const them = body.users.find((u) => u.id === robin.id);
    them.senders = ['robin.work@example.com'];
    them.groups.push({ id: 77, name: 'Shared with them' });
    await route.fulfill({ response: res, json: body });
  });
  const made = { id: 77, name: 'Shared with them', perms: ['view'], all_collections: false, collections: [], members: 1, for_invite: true };
  await page.route('**/api/groups', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.groups.push(made);
    await route.fulfill({ response: res, json: body });
  });
  const invite = { id: 99, name: 'Casey', email: 'casey@example.com', groups: [], by: robin.id, expires_at: '2027-01-01T00:00:00Z' };
  await page.route('**/api/invites', (route) => route.fulfill({ json: { invites: [invite] } }));
  await page.goto('/#/settings/users');
  await page.locator('.people-tbl tbody tr', { hasText: robin.email }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^(Remove access|Cancel invite)$/ }).click();
  const confirm = page.getByRole('dialog').last();
  await expect(confirm).toContainText('robin.work@example.com');
  await expect(confirm).toContainText('Casey');
  await expect(confirm).toContainText('Shared with them');
});

test('a person saved from a dialog opened before their groups changed is refused, and can be reloaded', async ({ page, expectError }) => {
  await page.goto('/#/settings/users');
  // Reloading while the page's scripts are still on their way fails their import.
  await expect(page.locator('.people-tbl tbody tr').first()).toBeVisible();
  const headers = { 'X-Archive': '1', Origin: new URL(page.url()).origin };
  const made = await page.request.post('/api/users', { headers, data: { name: 'Sasha', email: 'sasha@example.com', group_ids: [] } });
  const sasha = await made.json();
  expectError(409, `/api/users/${sasha.id}`);
  await page.reload();
  await page.locator('.people-tbl tbody tr', { hasText: 'sasha@example.com' }).click();
  const dialog = page.getByRole('dialog', { name: 'Sasha' });
  await dialog.getByRole('textbox', { name: 'Name' }).fill('Sasha Renamed');
  const group = (await (await page.request.get('/api/groups')).json()).groups[0];
  const given = await page.request.patch(`/api/users/${sasha.id}`, { headers, data: { name: 'Sasha', group_ids: [group.id], version: sasha.version } });
  expect(given.status()).toBe(200);
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog.getByRole('alert')).toContainText('changed since you opened it');
  await expect(dialog.getByRole('textbox', { name: 'Name' })).toHaveValue('Sasha Renamed');
  // In sight, not behind the buttons a phone pins to the foot of the sheet.
  const reload = dialog.getByRole('button', { name: 'Reload' });
  await expect.poll(() => reload.evaluate((el) => {
    const r = el.getBoundingClientRect();
    return el.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
  })).toBe(true);
  await reload.click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.locator('.people-tbl tbody tr', { hasText: 'sasha@example.com' })).toContainText(group.name);
});

test('a save that deletes the group made for an invite says so by name', async ({ page }) => {
  await page.route('**/api/users/*', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), groups_deleted: ['Shared with Nora'] } });
  });
  await page.goto('/#/settings/users');
  await page.locator('.people-tbl tbody tr', { hasText: 'robin' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await expect(page.locator('.toast', { hasText: '“Shared with Nora”' })).toContainText('deleted');
});

test('a group change that ends invites says how many', async ({ page }) => {
  await page.route('**/api/groups/*', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), invites_ended: 2 } });
  });
  await page.goto('/#/settings/users');
  await page.getByRole('tab', { name: 'Groups' }).click();
  await page.getByRole('button', { name: /^Edit / }).first().click();
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await expect(page.locator('.toast', { hasText: '2 unused invites ended' })).toBeVisible();
});

test.describe('your own name', () => {
  test.use({ ownStandin: true });

  test('is changed under Users and groups, and shows at once', async ({ page }) => {
    await page.goto('/#/settings/account');
    await page.getByRole('link', { name: 'Change it under Users and groups' }).click();
    await page.locator('tr', { hasText: 'alex@' }).click();
    const dialog = page.getByRole('dialog');
    await expect(dialog.getByRole('textbox', { name: 'Email' })).toHaveCount(0);
    await expect(dialog).toContainText('The email address can’t be changed.');
    await dialog.getByRole('textbox', { name: 'Name' }).fill('Alex Rivera');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog).toHaveCount(0);
    await page.evaluate(() => { location.hash = '#/settings/account'; });
    await expect(page.getByText('Alex Rivera', { exact: true }).first()).toBeVisible();
  });
});

test('a renewed link gives the keyboard back to its button', async ({ page }) => {
  await page.goto('/#/settings/users');
  const made = await page.request.post('/api/invites', { headers: { 'X-Archive': '1', Origin: new URL(page.url()).origin }, data: { name: 'Jo Example', email: 'jo@example.com', group_ids: [] } });
  expect(made.ok(), await made.text()).toBe(true);
  await page.reload();
  const renew = page.getByRole('button', { name: 'Renew the invite for Jo Example' });
  await renew.focus();
  await page.keyboard.press('Enter');
  await page.getByRole('dialog').getByRole('button', { name: 'Done' }).click();
  await expect(renew).toBeFocused();
});

test('a refused invite on a phone brings its reason into view', async ({ page, expectError }) => {
  expectError(400, '/api/invites');
  await page.setViewportSize({ width: 390, height: 560 });
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
  const reason = dialog.getByRole('alert');
  await expect(reason).toHaveText(/^[A-Z]/);
  await expect.poll(async () => {
    const said = await reason.boundingBox();
    return said.y >= 0 && said.y + said.height <= (await dialog.locator('.panel-foot').boundingBox()).y;
  }).toBe(true);
});

test('the pressed tab is marked at once, and an earlier answer that comes late changes nothing', async ({ page }) => {
  await page.goto('/#/settings/users');
  await expect(page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
  let release;
  const open = new Promise((resolve) => { release = resolve; });
  let earlier;
  await page.route('**/api/users', async (route) => {
    earlier = route.request();
    await open;
    const { users } = await (await route.fetch()).json();
    await route.fulfill({ json: { users: users.map((u) => ({ ...u, name: 'Stale Name' })) } });
  }, { times: 1 });
  await page.getByRole('tab', { name: 'Groups' }).click();
  await expect(page.getByRole('tab', { name: 'Groups' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tab', { name: 'People' })).toHaveAttribute('aria-selected', 'false');
  await page.getByRole('tab', { name: 'People' }).click();
  await expect(page.locator('.people-tbl')).toBeVisible();
  const late = page.waitForResponse((r) => r.request() === earlier);
  release();
  await (await late).finished();
  await quiet(page);
  await expect(page.locator('.people-tbl')).not.toContainText('Stale Name');
});

for (const { name, path, press } of [
  { name: 'a renewed invite', path: '**/api/invites/*/renew', press: async (page) => page.getByRole('button', { name: /^Renew the invite/ }).first() },
  {
    name: 'a recovery link', path: '**/api/users/*/passkey-link', press: async (page) => {
      await page.locator('.people-tbl tbody tr', { hasText: 'sam' }).click();
      return page.getByRole('dialog').getByRole('button', { name: 'Recovery link' });
    },
  },
]) {
  test(`${name} opens no link after the page is left`, async ({ page }) => {
    let release;
    const open = new Promise((resolve) => { release = resolve; });
    await page.route(path, async (route) => { await open; await route.fulfill({ json: { url: 'https://archive.example.com/#/x' } }); });
    await page.goto('/#/settings/users');
    const button = await press(page);
    const asked = page.waitForRequest(path);
    await button.click();
    await asked;
    await page.evaluate(() => { location.hash = '#/settings/claude'; });
    await expect(page.getByRole('heading', { level: 1, name: 'Claude connector' })).toBeVisible();
    const answered = page.waitForResponse(path);
    release();
    await (await answered).finished();
    await quiet(page);
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await expect(page.locator('.toasts .msg').filter({ hasText: /The link for .+ wasn’t shown/ })).toBeVisible();
  });
}

test('an invite made as the page is left says its link was not shown, and is listed on coming back', async ({ page }) => {
  let release;
  const open = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/invites', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    await open;
    await route.continue();
  });
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill('Robin Late');
  await dialog.getByLabel('Email', { exact: true }).fill('late@example.com');
  const asked = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/api/invites'));
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
  await asked;
  await page.evaluate(() => { location.hash = '#/settings/claude'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Claude connector' })).toBeVisible();
  await page.evaluate(() => { location.hash = '#/settings/users'; });
  await expect(page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
  release();
  await expect(page.locator('.toasts .msg')).toHaveText('The link for Robin Late wasn’t shown. Use Renew link under Users and groups.');
  await expect(page.getByRole('button', { name: 'Renew the invite for Robin Late' })).toBeVisible();
});

test('an invite whose answer was lost says its link may be waiting to be renewed, and lists it', async ({ page, expectError }) => {
  expectError(0, '/api/invites');
  await page.route('**/api/invites', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    await route.fetch();
    return route.abort();
  });
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill('Robin Lost');
  await dialog.getByLabel('Email', { exact: true }).fill('lost@example.com');
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
  await expect(dialog.getByRole('alert')).toContainText('may or may not have been saved');
  await expect(dialog.getByRole('alert')).toContainText('use Renew link');
  await expect(page.getByRole('button', { name: 'Renew the invite for Robin Lost' })).toBeAttached();
});

// Presses Create for one collection only, losing the answer to the first POST at url, then presses again.
async function inviteTwice(page, url, name, lose, { said = 'may or may not have been saved', between } = {}) {
  let lost = false;
  await page.route(url, async (route) => {
    if (route.request().method() !== 'POST' || lost) return route.fallback();
    lost = true;
    return lose(route);
  });
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill(name);
  await dialog.getByLabel('Email', { exact: true }).fill(`${name.replace(' ', '.').toLowerCase()}@example.com`);
  await dialog.locator('.perm-grid').getByRole('checkbox').first().click();
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
  await expect(dialog.getByRole('alert')).toContainText(said);
  await between?.();
  await dialog.getByRole('button', { name: 'Create invite link' }).click();
}

for (const { what, url, name, lose, said } of [
  { what: 'the invite never arrived', url: '**/api/invites', name: 'Sam Again', lose: (route) => route.abort() },
  // With no invite sent, nothing is in doubt.
  { what: 'the group made for it got no answer', url: '**/api/groups', name: 'Kim Again', lose: async (route) => { await route.fetch(); await route.abort(); }, said: 'Can’t reach the archive' },
]) {
  test(`an invite for some collections can be made again when ${what}`, async ({ page, expectError }) => {
    expectError(0, url.slice(2));
    await inviteTwice(page, url, name, lose, { said });
    await expect(page.getByRole('dialog', { name: 'Invite link' })).toBeVisible();
  });
}

test('pressing again after an invite whose answer was lost uses the same group', async ({ page, expectError }) => {
  expectError(0, '/api/invites');
  await inviteTwice(page, '**/api/invites', 'Lee Again', async (route) => { await route.fetch(); await route.abort(); });
  await expect(page.getByRole('dialog', { name: 'Invite link' })).toBeVisible();
  const { groups } = await (await page.request.get('/api/groups')).json();
  expect(groups.filter((g) => g.name.startsWith('Shared with Lee Again')).map((g) => g.name)).toEqual(['Shared with Lee Again']);
});

test('a group changed meanwhile is not used again', async ({ page, playwright, standin, expectError }) => {
  expectError(0, '/api/invites');
  let changed;
  const widen = () => asAdmin(playwright, standin, async (api) => {
    const { groups, collections } = await (await api.get('/api/groups')).json();
    const group = groups.find((g) => g.name === 'Shared with Max Again');
    changed = group.id;
    const answer = await api.patch(`/api/groups/${group.id}`, { data: { name: group.name, perms: group.perms, all_collections: false, collection_ids: collections.slice(0, 2).map((c) => c.id), version: group.version } });
    expect(answer.status(), await answer.text()).toBe(200);
  });
  await inviteTwice(page, '**/api/invites', 'Max Again', (route) => route.abort(), { between: widen });
  await expect(page.getByRole('dialog', { name: 'Invite link' })).toBeVisible();
  const { invites } = await (await page.request.get('/api/invites')).json();
  const ids = invites.find((i) => i.name === 'Max Again').groups.map((g) => g.id);
  expect(ids).toHaveLength(1);
  expect(ids).not.toContain(changed);
  const { groups } = await (await page.request.get('/api/groups')).json();
  expect(groups.find((g) => g.id === ids[0]).collections).toHaveLength(1);
});

test('a renewal whose answer was lost says the old link may have stopped working', async ({ page, expectError }) => {
  expectError(0, '/api/invites/41/renew');
  const invite = { id: 41, name: 'Kit', email: 'kit@example.com', groups: [], expires_at: '2030-01-05T12:00:00Z' };
  await page.route('**/api/invites', (route) => route.fulfill({ json: { invites: [invite] } }));
  await page.route('**/api/invites/41/renew', (route) => route.abort());
  await page.goto('/#/settings/users');
  const renew = page.getByRole('button', { name: 'Renew the invite for Kit' });
  await renew.press('Enter');
  await expect(page.locator('.toast.bad')).toContainText('may have stopped working: press Renew link again');
  await expect(renew).toBeFocused();
});

test('a second save after a lost answer says the change was perhaps one’s own', async ({ page, expectError }) => {
  await page.goto('/#/settings/users');
  await page.getByRole('tab', { name: 'Groups' }).click();
  const { groups } = await (await page.request.get('/api/groups')).json();
  const { id, name } = groups[0];
  expectError(0, `/api/groups/${id}`);
  expectError(409, `/api/groups/${id}`);
  await page.route(`**/api/groups/${id}`, (route) => route.abort(), { times: 1 });
  await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog.getByRole('alert')).toContainText('may or may not');
  await page.route(`**/api/groups/${id}`, (route) => route.fulfill({ status: 409, json: { error: 'this changed', stale: true } }));
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog.getByRole('alert')).toContainText('perhaps by your own save');
});

test('a slow tab says it is loading and puts the other tab’s rows out of reach', async ({ page }) => {
  await page.goto('/#/settings/users');
  await expect(page.locator('.people-tbl')).toBeVisible();
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/groups', async (route) => { await held; await route.fallback(); });
  await page.getByRole('tab', { name: 'Groups' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Loading' })).toBeVisible();
  await expect(page.locator('.spage > .card')).toHaveCSS('opacity', '0');
  await expect(page.locator('.spage > .card')).toHaveAttribute('inert');
  await expect(page.locator('.page-head button')).toBeDisabled();
  release();
  await expect(page.getByRole('button', { name: 'New group' })).toBeVisible();
  await expect(page.locator('.wait')).toHaveCount(0);
});

test('behind a gateway the invite says they sign in through it', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), mode: 'sso' } });
  });
  await page.goto('/#/settings/users');
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Invite someone' })).toContainText('sign in through your gateway');
});

test('a new group pressed again after a lost answer says its name was perhaps taken by that press', async ({ page, expectError }) => {
  expectError(0, '/api/groups');
  expectError(409, '/api/groups');
  await page.goto('/#/settings/users');
  await page.getByRole('tab', { name: 'Groups' }).click();
  await page.getByRole('button', { name: 'New group' }).click();
  const dialog = page.getByRole('dialog', { name: 'New group' });
  await dialog.getByRole('textbox', { name: 'Name' }).fill('Made once');
  // The group is made, and the answer saying so never arrives.
  await page.route('**/api/groups', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    await route.fetch();
    await route.abort();
  }, { times: 2 });
  await dialog.getByRole('button', { name: 'Create group' }).click();
  await expect(dialog.getByRole('alert')).toContainText('may or may not');
  await page.unroute('**/api/groups');
  await dialog.getByRole('button', { name: 'Create group' }).click();
  await expect(dialog.getByRole('alert')).toContainText('perhaps made by your own press');
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(page.getByRole('button', { name: 'Edit Made once' })).toBeVisible();

  // Another name, taken all along, was not this person's doing.
  const { groups } = await (await page.request.get('/api/groups')).json();
  expectError(0, '/api/groups');
  expectError(409, '/api/groups');
  await page.getByRole('button', { name: 'New group' }).click();
  await dialog.getByRole('textbox', { name: 'Name' }).fill('Never sent');
  await page.route('**/api/groups', (route) => (route.request().method() === 'POST' ? route.abort() : route.fallback()), { times: 1 });
  await dialog.getByRole('button', { name: 'Create group' }).click();
  await expect(dialog.getByRole('alert')).toContainText('may or may not');
  await dialog.getByRole('textbox', { name: 'Name' }).fill(groups[0].name);
  await dialog.getByRole('button', { name: 'Create group' }).click();
  await expect(dialog.getByRole('alert')).toContainText('name exists');
  await expect(dialog.getByRole('alert')).not.toContainText('your own press');
});
