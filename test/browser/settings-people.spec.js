const { test, expect } = require('./support/fixtures');
const { boardRead, quiet } = require('./support/session');
const { noSidewaysScroll } = require('./support/helpers');

// These tests change people and groups, so this file gets a stand-in nothing else uses.
test.use({ standinFlags: ['-docs', '11'] });
test.describe.configure({ mode: 'parallel' });

// Calls the API as one of the household, whoever the page is signed in as.
async function as(playwright, standin, who, fn) {
  const api = await playwright.request.newContext({
    baseURL: standin.url,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info[who].session}`, 'X-Archive': '1', Origin: new URL(standin.url).origin },
  });
  try {
    return await fn(api);
  } finally {
    await api.dispose();
  }
}

const read = async (api, path) => (await api.get(path)).json();
const made = async (res) => {
  expect(res.ok(), await res.text()).toBe(true);
  return res.json();
};
const listed = async (api) => ({ ...(await read(api, '/api/users')), ...(await read(api, '/api/groups')) });
const group = (api, name, more) => api.post('/api/groups', { data: { name, perms: ['view'], all_collections: false, collection_ids: [], ...more } }).then(made);
const person = (api, name, groupIds) => api.post('/api/users', { data: { name, email: `${name.replace(/\W+/g, '.').toLowerCase()}@example.com`, group_ids: groupIds } }).then(made);
const patchUser = async (api, id, groupIds) => {
  const u = (await read(api, '/api/users')).users.find((x) => x.id === id);
  return made(await api.patch(`/api/users/${id}`, { data: { name: u.name, group_ids: groupIds, version: u.version } }));
};

const panel = (page) => page.getByRole('dialog', { name: 'People' });
const faceOf = (page, name) => panel(page).locator('.crowd').getByRole('button', { name: new RegExp(`^${name},`) });
// A group's chip on the person chosen.
const chip = (page, name) => panel(page).locator('.about .chips').first().getByRole('button', { name, exact: true });
const writes = (page) => {
  const sent = [];
  page.on('request', (r) => { if (r.method() !== 'GET' && r.url().includes('/api/')) sent.push(`${r.method()} ${new URL(r.url()).pathname}`); });
  return sent;
};

async function inviteSome(page, name, email) {
  await faceOf(page, 'Someone new').or(panel(page).getByRole('button', { name: 'Invite someone' })).first().click();
  const form = panel(page).locator('form');
  await form.getByRole('textbox', { name: 'Their name' }).fill(name);
  await form.getByRole('textbox', { name: 'Their email' }).fill(email);
  await panel(page).getByRole('button', { name: 'Only some collections' }).click();
  await panel(page).locator('.folder-picker .pick-folder').first().click();
  await panel(page).getByRole('button', { name: 'Make their link' }).click();
}

test('an invite names what its person sees, shows its link once, and can be renewed and cancelled', async ({ page }) => {
  await page.goto('/#/settings/users');
  await inviteSome(page, 'Nora', 'nora@example.com');
  await expect(panel(page).locator('.link-once code')).toContainText('invite/');
  const own = (await read(page.request, '/api/groups')).groups.find((g) => g.name === 'Shared with Nora');
  expect(own).toMatchObject({ perms: ['view'] });
  expect(own.collections).toHaveLength(1);
  await noSidewaysScroll(page);

  // Once it is left, it is not shown again.
  await faceOf(page, 'Alex[^,]*').click();
  await faceOf(page, 'Nora').click();
  await expect(panel(page).locator('.about')).toContainText('Hasn’t used the invite yet');
  await expect(panel(page).locator('.link-once')).toHaveCount(0);

  await panel(page).getByRole('button', { name: 'New invite link' }).click();
  await expect(panel(page).locator('.link-once')).toContainText('The old link has stopped working');
  await faceOf(page, 'Alex[^,]*').click();
  await faceOf(page, 'Nora').click();
  await expect(panel(page).locator('.link-once')).toHaveCount(0);

  await panel(page).getByRole('button', { name: 'Cancel invite' }).click();
  await expect(panel(page).locator('.asked')).toContainText('Shared with Nora');
  await panel(page).locator('.asked').getByRole('button', { name: 'Cancel invite' }).click();
  await expect(faceOf(page, 'Nora')).toHaveCount(0);
  expect((await read(page.request, '/api/groups')).groups.map((g) => g.name)).not.toContain('Shared with Nora');
});

test('an invite opened from its tile or by its address has the keyboard in its first field', async ({ page }) => {
  const name = panel(page).getByRole('textbox', { name: 'Their name' });
  await page.goto('/#/settings');
  await page.locator('.tile').getByRole('button', { name: 'Invite someone' }).press('Enter');
  await expect(name).toBeFocused();
  await page.goto('about:blank');
  await page.goto('/#/settings/users/invite');
  await expect(name).toBeFocused();
});

test('on a narrow screen the button for an invite comes after what they may see', async ({ page }) => {
  await page.setViewportSize({ width: 800, height: 900 });
  await page.goto('/#/settings/users/invite');
  const make = panel(page).getByRole('button', { name: 'Make their link' });
  const last = panel(page).locator('.about .chips .chip').last();
  await expect(make).toBeVisible();
  expect((await make.boundingBox()).y).toBeGreaterThan((await last.boundingBox()).y);
  expect(await make.evaluate((el) => Boolean([...document.querySelectorAll('.about .chip')].at(-1).compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING))).toBe(true);
});

// The invitation's chip of a group whose people may open something.
const openingChip = async (page) => {
  const { groups } = await read(page.request, '/api/groups');
  const opens = groups.find((g) => g.perms.includes('view') && g.collections.length > 0);
  return panel(page).locator('.about .chips').getByRole('button', { name: opens.name, exact: true });
};

test('a group that opens nothing is no access: the invite says so and asks', async ({ page, playwright, standin }) => {
  const g = await as(playwright, standin, 'alex', (api) => group(api, 'Nothing yet'));
  await page.goto('/#/settings/users/invite');
  const sent = writes(page);
  const chips = panel(page).locator('.about .chips');
  await chips.getByRole('button', { name: g.name, exact: true }).click();
  await expect(panel(page).getByText('They can’t open anything yet.')).toBeVisible();
  await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Empty');
  await panel(page).getByRole('textbox', { name: 'Their email' }).fill('empty@example.com');
  await panel(page).getByRole('button', { name: 'Make their link' }).click();
  await expect(panel(page).getByRole('group', { name: 'Invite Empty with access to nothing?' })).toBeVisible();
  expect(sent).toEqual([]);
  await (await openingChip(page)).click();
  await expect(panel(page).getByText('They can’t open anything yet.')).toBeHidden();
  await expect(panel(page).getByRole('group', { name: /^Invite Empty/ })).toHaveCount(0);
});

test('an invite says that it opens nothing for as long as nothing is chosen', async ({ page }) => {
  await page.goto('/#/settings/users/invite');
  const make = panel(page).getByRole('button', { name: 'Make their link' });
  const nothing = panel(page).getByText('They can’t open anything yet.');
  await expect(nothing).toBeVisible();
  await expect(make).toBeEnabled();
  await (await openingChip(page)).click();
  await expect(nothing).toBeHidden();
  await panel(page).getByRole('button', { name: 'Only some collections' }).click();
  await expect(nothing).toBeVisible();
  await panel(page).locator('.folder-picker .pick-folder').first().click();
  await expect(nothing).toBeHidden();
});

test('an invite that opens nothing goes out only once that is agreed to', async ({ page }) => {
  await page.goto('/#/settings/users/invite');
  const sent = writes(page);
  const email = panel(page).getByRole('textbox', { name: 'Their email' });
  const asked = panel(page).getByRole('group', { name: 'Invite Bare with access to nothing?' });
  await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Bare');
  await email.fill('bare@example.com');
  await email.press('Enter');
  await expect(asked).toBeVisible();
  // A second Enter, by habit, leads to the choice.
  await page.keyboard.press('Enter');
  await expect(asked).toHaveCount(0);
  await expect(panel(page).locator('.about .chips .chip:enabled').first()).toBeFocused();

  // Chosen while it is asked, there is nothing left to ask.
  await panel(page).getByRole('button', { name: 'Make their link' }).click();
  await expect(asked).toBeVisible();
  await (await openingChip(page)).click();
  await expect(asked).toHaveCount(0);
  await (await openingChip(page)).click();
  expect(sent).toEqual([]);

  await email.press('Enter');
  await asked.getByRole('button', { name: 'Invite with no access' }).click();
  await expect(panel(page).locator('.link-once')).toBeVisible();
  const { invites } = await read(page.request, '/api/invites');
  expect(invites.find((i) => i.email === 'bare@example.com').groups).toEqual([]);
});

test('the whole of a link shown once is in sight on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#/settings/users');
  await inviteSome(page, 'Wanda', 'wanda@example.com');
  const code = panel(page).locator('.link-once code');
  await expect(code).toContainText('invite/');
  expect(await code.evaluate((el) => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight)).toBe(true);
  await noSidewaysScroll(page);
});

test('what an invite gives cannot be pressed, and says why and what to do', async ({ page, standin, playwright }) => {
  await as(playwright, standin, 'alex', async (api) => {
    const g = await group(api, 'Waiting room');
    await made(await api.post('/api/invites', { data: { name: 'Wendy', email: 'wendy@example.com', group_ids: [g.id] } }));
  });
  await page.goto('/#/settings/users');
  await faceOf(page, 'Wendy').click();
  await expect(chip(page, 'Waiting room')).toBeDisabled();
  await expect(panel(page).locator('.about')).toContainText(/cancel it and invite them again/i);
});

test.describe('leaving a half-typed invite', () => {
  const asked = (page) => panel(page).getByRole('group', { name: 'Leave without saving?' });
  test.beforeEach(async ({ page }) => {
    await page.goto('/#/settings/users/invite');
    await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Half Typed');
    await faceOf(page, 'Sam').click();
    await expect(asked(page)).toHaveCount(1);
  });

  test('asks once, and leads to the face pressed last', async ({ page }) => {
    await faceOf(page, 'Alex').click();
    await expect(asked(page)).toHaveCount(1);
    await asked(page).getByRole('button', { name: 'Keep editing' }).click();
    await expect(asked(page)).toHaveCount(0);
    await expect(panel(page).getByRole('textbox', { name: 'Their name' })).toHaveValue('Half Typed');
    await faceOf(page, 'Alex').click();
    await faceOf(page, 'Sam').click();
    await asked(page).getByRole('button', { name: 'Leave' }).click();
    await expect(faceOf(page, 'Sam')).toHaveAttribute('aria-pressed', 'true');
    await expect(asked(page)).toHaveCount(0);
  });

  test('asks once when the panel is closed after a face was pressed', async ({ page }) => {
    const close = panel(page).locator('.panel-top').getByRole('button', { name: 'Close' });
    await close.click();
    await asked(page).getByRole('button', { name: 'Keep editing' }).click();
    await expect(asked(page)).toHaveCount(0);
    await close.click();
    await asked(page).getByRole('button', { name: 'Leave' }).click();
    await expect(panel(page)).toHaveCount(0);
  });
});

test('a slow list of groups shows nothing of a person until it has come', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/groups', async (route) => { await held; await route.continue(); });
  await page.goto('/#/settings/users');
  await expect(panel(page)).toBeVisible();
  await expect(panel(page).locator('.about, .crowd')).toHaveCount(0);
  release();
  await expect(panel(page).locator('.about .chip.on').first()).toBeVisible();
});

test('a refused invite leaves no group behind', async ({ page, expectError }) => {
  expectError(409, '/api/invites');
  await page.goto('/#/settings/users');
  const before = (await read(page.request, '/api/groups')).groups.length;
  await inviteSome(page, 'Twin', 'alex@example.com');
  await expect(panel(page).locator('form [role="alert"]')).toContainText('already has that email');
  expect((await read(page.request, '/api/groups')).groups).toHaveLength(before);
});

test('an invite gives what was chosen when its button was pressed', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/groups', async (route) => {
    if (route.request().method() === 'POST') await held;
    return route.fallback();
  });
  await page.goto('/#/settings/users/invite');
  await panel(page).locator('.about .chips .chip:enabled').first().click();
  const asked = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/api/groups'));
  const sent = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/api/invites'));
  const answered = page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/api/groups'));
  await inviteSome(page, 'Devon', 'devon@example.com');
  await asked;
  await panel(page).getByRole('button', { name: 'The same as a group' }).click();
  await expect(panel(page).locator('.about .chips .chip[aria-pressed="true"]')).toHaveCount(1);
  release();
  const own = await (await answered).json();
  expect((await sent).postDataJSON().group_ids).toEqual([own.id]);
});

test('a recovery link is shown once', async ({ page }) => {
  await page.goto('/#/settings/users');
  await faceOf(page, 'Sam').click();
  await panel(page).getByRole('button', { name: 'Help them back in' }).click();
  await expect(panel(page).locator('.link-once code')).toContainText('/setup/link/');
  await faceOf(page, 'Alex[^,]*').click();
  await faceOf(page, 'Sam').click();
  await expect(panel(page).getByRole('button', { name: 'Help them back in' })).toBeVisible();
  await expect(panel(page).locator('.link-once')).toHaveCount(0);
});

test('a chip that takes a right from yourself asks first, and saves nothing until the yes', async ({ page, standin, playwright }) => {
  const { users, groups } = await listed(page.request);
  const alex = users.find((u) => u.email.startsWith('alex'));
  const mine = alex.groups.map((g) => g.id);
  const extra = await as(playwright, standin, 'alex', async (api) => {
    // Alex keeps everything through Admins; this one is the only way to the Trash for a second person.
    const g = await group(api, 'Alex only', { perms: ['view', 'download'] });
    await patchUser(api, alex.id, [...mine, g.id]);
    return g;
  });
  const sent = writes(page);
  await page.goto(`/#/settings/users/${alex.id}`);
  const admins = groups.find((g) => mine.includes(g.id));

  await chip(page, admins.name).click();
  const asked = panel(page).locator('.asked');
  await expect(asked).toContainText('change settings');
  await expect(asked.getByRole('button', { name: 'Keep it as it was' })).toBeFocused();
  await quiet(page);
  expect(sent).toEqual([]);
  await asked.getByRole('button', { name: 'Keep it as it was' }).click();
  await expect(chip(page, admins.name)).toHaveAttribute('aria-pressed', 'true');
  await quiet(page);
  expect(sent).toEqual([]);

  // Taking the other one costs nothing, so it saves by itself.
  await chip(page, extra.name).click();
  await expect.poll(() => sent).toContain(`PATCH /api/users/${alex.id}`);
});

test('a change the server refuses puts the chip back and says why', async ({ page, expectError }) => {
  const { users, groups } = await listed(page.request);
  const alex = users.find((u) => u.email.startsWith('alex'));
  const admins = groups.find((g) => g.all_collections && g.perms.includes('manage_users'));
  expectError(409, `/api/users/${alex.id}`);
  expectError(400, `/api/users/${alex.id}`);
  await page.goto(`/#/settings/users/${alex.id}`);
  await chip(page, admins.name).click();
  await panel(page).locator('.asked').getByRole('button', { name: 'Make the change' }).click();
  await expect(panel(page).locator('[role="alert"]')).toContainText('full access');
  await expect(chip(page, admins.name)).toHaveAttribute('aria-pressed', 'true');
});

test('a change that ends somebody’s way in asks before it says so to the server', async ({ page, expectError }) => {
  const { users, groups } = await listed(page.request);
  const robin = users.find((u) => u.email.startsWith('robin'));
  // Asked for twice without a yes.
  expectError(409, `/api/users/${robin.id}`);
  expectError(409, `/api/users/${robin.id}`);
  const bodies = [];
  await page.route(`**/api/users/${robin.id}`, async (route) => {
    const body = route.request().postDataJSON();
    bodies.push(body);
    if (!body.end_sign_in) return route.fulfill({ status: 409, json: { error: 'Saving signs out Robin.', new_sign_in: true } });
    return route.fulfill({ json: { ...robin, groups: body.group_ids.map((id) => ({ id, name: '' })) } });
  });
  const other = groups.find((g) => !robin.groups.some((x) => x.id === g.id));
  await page.goto(`/#/settings/users/${robin.id}`);
  await chip(page, other.name).click();
  const asked = panel(page).locator('.asked');
  await expect(asked).toContainText('Ask for a new way to sign in?');
  await asked.getByRole('button', { name: 'Keep it as it was' }).click();
  await expect(chip(page, other.name)).toHaveAttribute('aria-pressed', 'false');
  expect(bodies.map((b) => b.end_sign_in)).toEqual([undefined]);

  await chip(page, other.name).click();
  await panel(page).locator('.asked').getByRole('button', { name: 'Save and sign them out' }).click();
  await expect.poll(() => bodies.map((b) => b.end_sign_in)).toEqual([undefined, undefined, true]);
});

test('a chip that would end a waiting invite asks first, naming it', async ({ page, standin, playwright }) => {
  const { sam, inviters } = await as(playwright, standin, 'alex', async (api) => {
    const { users } = await read(api, '/api/users');
    const them = users.find((u) => u.email.startsWith('sam'));
    const g = await group(api, 'Inviters', { perms: ['view', 'manage_users'] });
    await patchUser(api, them.id, [...them.groups.map((x) => x.id), g.id]);
    return { sam: them, inviters: g };
  });
  await as(playwright, standin, 'sam', async (api) => {
    await made(await api.post('/api/invites', { data: { name: 'Waiting Wren', email: 'wren@example.com', group_ids: [] } }));
  });
  const sent = writes(page);
  await page.goto(`/#/settings/users/${sam.id}`);
  await chip(page, inviters.name).click();
  await expect(panel(page).locator('.asked')).toContainText('Waiting Wren');
  await quiet(page);
  expect(sent).toEqual([]);
  await panel(page).locator('.asked').getByRole('button', { name: 'Make the change' }).click();
  await expect(panel(page).locator('.about')).toContainText('1 unused invite ended');
});

test('a chip that would delete the group made for an invite asks first', async ({ page, standin, playwright }) => {
  const { joined, own } = await as(playwright, standin, 'alex', async (api) => {
    const g = await group(api, 'Shared with Jo');
    return { own: g, joined: await person(api, 'Jo Joined', [g.id]) };
  });
  // Only an accepted invite leaves a person in a group still marked as made for it.
  await page.route('**/api/groups', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.groups.find((g) => g.id === own.id).for_invite = true;
    await route.fulfill({ response: res, json: body });
  });
  const sent = writes(page);
  await page.goto(`/#/settings/users/${joined.id}`);
  await chip(page, own.name).click();
  await expect(panel(page).locator('.asked')).toContainText('“Shared with Jo”');
  await quiet(page);
  expect(sent).toEqual([]);
  await panel(page).locator('.asked').getByRole('button', { name: 'Make the change' }).click();
  await expect.poll(() => sent).toContain(`PATCH /api/users/${joined.id}`);
});

test('a group with people in it is not offered for deletion, and an empty one asks first', async ({ page, standin, playwright }) => {
  await as(playwright, standin, 'alex', (api) => group(api, 'Empty one'));
  const { groups } = await read(page.request, '/api/groups');
  const full = groups.find((g) => g.members > 0);
  await page.goto('/#/settings/users/groups');
  await panel(page).getByRole('button', { name: full.name, exact: true }).click();
  await expect(panel(page).locator('.one-group')).toContainText('move its people to another one first');
  await expect(panel(page).getByRole('button', { name: 'Delete group' })).toHaveCount(0);

  await panel(page).getByRole('button', { name: 'Empty one', exact: true }).click();
  await panel(page).getByRole('button', { name: 'Delete group' }).click();
  await expect(panel(page).getByRole('button', { name: 'Empty one', exact: true })).toBeVisible();
  await panel(page).locator('.asked').getByRole('button', { name: 'Delete group' }).click();
  await expect(panel(page).getByRole('button', { name: 'Empty one', exact: true })).toHaveCount(0);
});

test('a new group needs its button, and what was typed is asked about', async ({ page }) => {
  const sent = writes(page);
  await page.goto('/#/settings/users/groups');
  await panel(page).getByRole('button', { name: 'New group' }).click();
  await panel(page).getByRole('textbox', { name: 'Name' }).fill('Lodgers');
  await panel(page).getByRole('button', { name: 'People', exact: true }).click();
  await panel(page).getByRole('button', { name: 'Keep editing' }).click();
  await expect(panel(page).getByRole('textbox', { name: 'Name' })).toHaveValue('Lodgers');
  expect(sent).toEqual([]);
  await panel(page).getByRole('button', { name: 'Make group' }).click();
  await expect(panel(page).getByRole('textbox', { name: 'Group name' })).toHaveValue('Lodgers');
});

test.describe('for someone who may manage people and nothing else', () => {
  test.use({ user: 'robin' });

  test('what gives more than they have cannot be changed', async ({ page, standin, playwright }) => {
    await as(playwright, standin, 'alex', async (api) => {
      const { users, groups } = await listed(api);
      const robin = users.find((u) => u.email.startsWith('robin'));
      const g = await group(api, 'People managers', { perms: ['manage_users', 'view'] });
      await patchUser(api, robin.id, [...robin.groups.map((x) => x.id), g.id]);
      const more = groups.find((x) => x.perms.includes('manage_settings'));
      await made(await api.post('/api/invites', { data: { name: 'Dana', email: 'dana@example.com', group_ids: [more.id] } }));
    });
    const { users, groups } = await listed(page.request);
    const alex = users.find((u) => u.email.startsWith('alex'));
    const admins = groups.find((g) => g.perms.includes('manage_settings'));

    await page.goto(`/#/settings/users/${alex.id}`);
    await expect(panel(page).locator('.about')).toContainText('only someone who has as much');
    await expect(chip(page, admins.name)).toBeDisabled();
    await expect(panel(page).getByRole('button', { name: 'Remove' })).toHaveCount(0);
    await expect(panel(page).getByRole('textbox', { name: 'Name' })).toHaveCount(0);

    await faceOf(page, 'Robin[^,]*').click();
    await expect(chip(page, admins.name)).toBeDisabled();
    await expect(panel(page).locator('.about')).toContainText('give more than you have');

    await faceOf(page, 'Dana').click();
    await expect(panel(page).locator('.about')).toContainText('only someone who has as much can renew or cancel it');
    await expect(panel(page).getByRole('button', { name: /New invite link|Cancel invite/ })).toHaveCount(0);
    await noSidewaysScroll(page);

    await panel(page).getByRole('button', { name: 'Groups', exact: true }).click();
    await panel(page).getByRole('button', { name: admins.name, exact: true }).click();
    await expect(panel(page).locator('.one-group')).toContainText('gives more than you have');
    await expect(panel(page).locator('.one-group').getByRole('button', { name: 'Change settings' })).toBeDisabled();
  });
});

test('removing a person says first which mail addresses and invites go with them', async ({ page }) => {
  const { users } = await read(page.request, '/api/users');
  const robin = users.find((u) => u.email.startsWith('robin'));
  await page.route('**/api/users', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    const them = body.users.find((u) => u.id === robin.id);
    them.senders = ['robin.work@example.com'];
    them.groups.push({ id: 77, name: 'Shared with them' });
    await route.fulfill({ response: res, json: body });
  });
  const own = { id: 77, name: 'Shared with them', perms: ['view'], all_collections: false, collections: [], members: 1, for_invite: true };
  await page.route('**/api/groups', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.groups.push(own);
    await route.fulfill({ response: res, json: body });
  });
  const invite = { id: 99, name: 'Casey', email: 'casey@example.com', groups: [], by: robin.id, expires_at: '2027-01-01T00:00:00Z' };
  await page.route('**/api/invites', (route) => route.fulfill({ json: { invites: [invite] } }));
  const sent = writes(page);
  await page.goto(`/#/settings/users/${robin.id}`);
  await panel(page).getByRole('button', { name: /^(Remove|Cancel invite)$/ }).click();
  const asked = panel(page).locator('.asked');
  await expect(asked).toContainText('robin.work@example.com');
  await expect(asked).toContainText('Casey');
  await expect(asked).toContainText('Shared with them');
  expect(sent).toEqual([]);
});

test('a name saved over somebody else’s change is refused, and can be reloaded', async ({ page, standin, playwright, expectError }) => {
  const sasha = await as(playwright, standin, 'alex', (api) => person(api, 'Sasha', []));
  expectError(409, `/api/users/${sasha.id}`);
  await page.goto(`/#/settings/users/${sasha.id}`);
  await boardRead(page);
  const name = panel(page).getByRole('textbox', { name: 'Name' });
  await expect(name).toHaveValue('Sasha');
  const { groups } = await read(page.request, '/api/groups');
  await as(playwright, standin, 'alex', (api) => patchUser(api, sasha.id, [groups[0].id]));
  await name.fill('Sasha Renamed');
  await name.press('Enter');
  await expect(panel(page).getByRole('alert')).toContainText('Someone else changed this');
  await panel(page).getByRole('button', { name: 'Reload' }).click();
  await expect(chip(page, groups[0].name)).toHaveAttribute('aria-pressed', 'true');
  await expect(name).toHaveValue('Sasha');
});

test('a saved name shows on the face and in the list at once', async ({ page, standin, playwright }) => {
  const them = await as(playwright, standin, 'alex', (api) => person(api, 'Ola Old', []));
  await page.goto(`/#/settings/users/${them.id}`);
  const name = panel(page).getByRole('textbox', { name: 'Name' });
  await name.fill('Nia New');
  await name.press('Enter');
  await expect(faceOf(page, 'Nia New')).toBeVisible();
});

test('a group change that ends invites says how many under the group', async ({ page, standin, playwright }) => {
  await as(playwright, standin, 'alex', (api) => group(api, 'Told group'));
  await page.route('**/api/groups/*', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), invites_ended: 2 } });
  });
  await page.goto('/#/settings/users/groups');
  await panel(page).getByRole('button', { name: 'Told group', exact: true }).click();
  await panel(page).locator('.one-group').getByRole('button', { name: 'Download them' }).click();
  await expect(panel(page).locator('.one-group')).toContainText('2 unused invites ended');
});

for (const { name, path, label, choose } of [
  { name: 'a renewed invite', path: '**/api/invites/*/renew', label: 'New invite link', choose: 'Late Invite' },
  { name: 'a recovery link', path: '**/api/users/*/passkey-link', label: 'Help them back in', choose: 'Sam' },
]) {
  test(`${name} opens no link after the panel is closed`, async ({ page }) => {
    let release;
    const open = new Promise((resolve) => { release = resolve; });
    await page.route(path, async (route) => { await open; await route.fulfill({ json: { url: 'https://archive.example.com/#/x' } }); });
    await page.goto('/#/settings/users');
    if (label === 'New invite link') {
      await made(await page.request.post('/api/invites', { headers: { 'X-Archive': '1', Origin: new URL(page.url()).origin }, data: { name: 'Late Invite', email: 'late.invite@example.com', group_ids: [] } }));
      await page.reload();
    }
    await faceOf(page, choose).click();
    const asked = page.waitForRequest(path);
    await panel(page).getByRole('button', { name: label }).click();
    await asked;
    await panel(page).getByRole('button', { name: 'Close', exact: true }).click();
    await expect(panel(page)).toHaveCount(0);
    const answered = page.waitForResponse(path);
    release();
    await (await answered).finished();
    await quiet(page);
    await expect(page.locator('.link-once')).toHaveCount(0);
    await expect(page.locator('.toasts .msg').filter({ hasText: /The link for .+ wasn’t shown/ })).toBeVisible();
  });
}

test('an invite whose answer was lost says its link may be waiting, and lists it', async ({ page, expectError }) => {
  expectError(0, '/api/invites');
  await page.route('**/api/invites', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    await route.fetch();
    return route.abort();
  });
  await page.goto('/#/settings/users/invite');
  await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Robin Lost');
  await panel(page).getByRole('textbox', { name: 'Their email' }).fill('lost@example.com');
  await panel(page).locator('.about .chips .chip:enabled').first().click();
  await panel(page).getByRole('button', { name: 'Make their link' }).click();
  await expect(panel(page).locator('form [role="alert"]')).toContainText('may or may not have been saved');
  await expect(panel(page).locator('form [role="alert"]')).toContainText('New invite link');
  await expect(faceOf(page, 'Robin Lost')).toBeVisible();
});

// Presses for one collection only, losing the answer to the first POST at url, then presses again.
async function inviteTwice(page, url, name, lose, { said = 'may or may not have been saved', between } = {}) {
  let lost = false;
  await page.route(url, async (route) => {
    if (route.request().method() !== 'POST' || lost) return route.fallback();
    lost = true;
    return lose(route);
  });
  await page.goto('/#/settings/users');
  await inviteSome(page, name, `${name.replace(' ', '.').toLowerCase()}@example.com`);
  await expect(panel(page).locator('form [role="alert"]')).toContainText(said);
  await between?.();
  await panel(page).getByRole('button', { name: 'Make their link' }).click();
}

for (const { what, url, name, lose, said } of [
  { what: 'the invite never arrived', url: '**/api/invites', name: 'Sam Again', lose: (route) => route.abort() },
  // With no invite sent, nothing is in doubt.
  { what: 'the group made for it got no answer', url: '**/api/groups', name: 'Kim Again', lose: async (route) => { await route.fetch(); await route.abort(); }, said: 'Can’t reach the archive' },
]) {
  test(`an invite for some collections can be made again when ${what}`, async ({ page, expectError }) => {
    expectError(0, url.slice(2));
    await inviteTwice(page, url, name, lose, { said });
    await expect(panel(page).locator('.link-once')).toBeVisible();
  });
}

test('pressing again after an invite whose answer was lost uses the same group', async ({ page, expectError }) => {
  expectError(0, '/api/invites');
  await inviteTwice(page, '**/api/invites', 'Lee Again', async (route) => { await route.fetch(); await route.abort(); });
  await expect(panel(page).locator('.link-once')).toBeVisible();
  const { groups } = await read(page.request, '/api/groups');
  expect(groups.filter((g) => g.name.startsWith('Shared with Lee Again')).map((g) => g.name)).toEqual(['Shared with Lee Again']);
});

test('a group changed meanwhile is not used again', async ({ page, playwright, standin, expectError }) => {
  expectError(0, '/api/invites');
  let changed;
  const widen = () => as(playwright, standin, 'alex', async (api) => {
    const { groups, collections } = await read(api, '/api/groups');
    const g = groups.find((x) => x.name === 'Shared with Max Again');
    changed = g.id;
    await made(await api.patch(`/api/groups/${g.id}`, { data: { name: g.name, perms: ['view', 'download'], all_collections: false, collection_ids: collections.slice(0, 1).map((c) => c.id), version: g.version } }));
  });
  await inviteTwice(page, '**/api/invites', 'Max Again', (route) => route.abort(), { between: widen });
  await expect(panel(page).locator('.link-once')).toBeVisible();
  const { invites } = await read(page.request, '/api/invites');
  const sent = invites.find((i) => i.email === 'max.again@example.com');
  expect(sent.groups.map((g) => g.id)).not.toContain(changed);
});

const serverGroup = async (page, id) => {
  const g = (await read(page.request, '/api/groups')).groups.find((x) => x.id === id);
  return { all: g.all_collections, collections: g.collections.map((c) => c.id) };
};
const openGroup = async (page, name) => {
  await page.goto('/#/settings/users/groups');
  await panel(page).getByRole('button', { name, exact: true }).click();
  return panel(page).locator('.one-group');
};

test('pressing the chosen “Only these” again takes nothing from the group', async ({ page, standin, playwright }) => {
  const g = await as(playwright, standin, 'alex', async (api) => group(api, 'Keeps its folder', { collection_ids: [(await read(api, '/api/groups')).collections[0].id] }));
  const sent = writes(page);
  const one = await openGroup(page, 'Keeps its folder');
  await one.getByRole('button', { name: 'Only these' }).click();
  await quiet(page);
  expect(sent).toEqual([]);
  expect(await serverGroup(page, g.id)).toEqual({ all: false, collections: g.collections.map((c) => c.id) });
});

test('“Only these” saves nothing until a folder is pressed', async ({ page, standin, playwright }) => {
  const g = await as(playwright, standin, 'alex', (api) => group(api, 'Opens everything', { all_collections: true }));
  const sent = writes(page);
  const one = await openGroup(page, 'Opens everything');
  await one.getByRole('button', { name: 'Only these' }).click();
  await expect(one).toContainText('still opens everything until you choose a folder');
  await quiet(page);
  expect(sent).toEqual([]);
  expect(await serverGroup(page, g.id)).toEqual({ all: true, collections: [] });
  const folder = one.locator('.folder-picker .pick-folder').first();
  await folder.click();
  await expect(folder).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(async () => (await serverGroup(page, g.id)).all).toBe(false);
  expect((await serverGroup(page, g.id)).collections).toHaveLength(1);
});

test('“Everything” pressed by mistake and taken back leaves the group what it had', async ({ page, standin, playwright }) => {
  const g = await as(playwright, standin, 'alex', async (api) => group(api, 'Pressed by mistake', { collection_ids: [(await read(api, '/api/groups')).collections[0].id] }));
  const one = await openGroup(page, 'Pressed by mistake');
  await one.getByRole('button', { name: 'Everything' }).click();
  await expect.poll(async () => (await serverGroup(page, g.id)).all).toBe(true);
  await one.getByRole('button', { name: 'Only these' }).click();
  await expect.poll(() => serverGroup(page, g.id)).toEqual({ all: false, collections: g.collections.map((c) => c.id) });
});

// Holds the next list of people once the link has been made, until the returned function is called.
async function holdLists(page, link) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let wanted = false;
  page.on('response', (r) => { if (r.url().includes(link) && r.request().method() === 'POST') wanted = true; });
  await page.route('**/api/users', async (route) => {
    if (wanted) await held;
    await route.continue();
  });
  return release;
}

for (const { what, link, start } of [
  {
    what: 'a new invite', link: '/api/invites', start: async (page) => {
      await panel(page).getByRole('button', { name: 'Invite someone' }).click();
      await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Gone Meanwhile');
      await panel(page).getByRole('textbox', { name: 'Their email' }).fill('gone.meanwhile@example.com');
      await panel(page).locator('.about .chips .chip:enabled').first().click();
      await panel(page).getByRole('button', { name: 'Make their link' }).click();
    },
  },
  {
    what: 'a renewed invite', link: '/renew', start: async (page) => {
      await faceOf(page, 'Renewed Meanwhile').click();
      await panel(page).getByRole('button', { name: 'New invite link' }).click();
    },
  },
]) {
  test(`${what} whose face is left before it is shown says so`, async ({ page, standin, playwright }) => {
    if (link === '/renew') {
      await as(playwright, standin, 'alex', async (api) => made(await api.post('/api/invites', { data: { name: 'Renewed Meanwhile', email: 'renewed.meanwhile@example.com', group_ids: [] } })));
    }
    const release = await holdLists(page, link);
    await page.goto('/#/settings/users');
    const answered = page.waitForResponse((r) => r.url().includes(link) && r.request().method() === 'POST');
    await start(page);
    await (await answered).finished();
    await faceOf(page, 'Sam').click();
    release();
    await expect(page.locator('.toasts .msg').filter({ hasText: /The link for .+ wasn’t shown/ })).toBeVisible();
    await expect(faceOf(page, 'Sam')).toHaveAttribute('aria-pressed', 'true');
  });
}

test('a question asked while a chip is still saving stays, and Escape answers it', async ({ page, standin, playwright }) => {
  const { them, g } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Slow Saver', []), g: await group(api, 'Slow group') }));
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/users/${them.id}`, async (route) => { await held; await route.continue(); });
  await page.goto(`/#/settings/users/${them.id}`);
  const saving = page.waitForRequest(`**/api/users/${them.id}`);
  await chip(page, g.name).click();
  await saving;
  await panel(page).getByRole('button', { name: /^(Remove|Cancel invite)$/ }).click();
  const answered = page.waitForResponse(`**/api/users/${them.id}`);
  release();
  await (await answered).finished();
  await quiet(page);
  await expect(panel(page).locator('.asked')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel(page).locator('.asked')).toHaveCount(0);
  await expect(panel(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
});

test.describe('taking your own rights away', () => {
  test.use({ ownStandin: true });

  test('draws Settings anew as what you may now see', async ({ page, standin, playwright, expectError }) => {
    // What the old board still reads after the save is refused: the rights are gone by then.
    for (const path of ['security-log', 'users', 'invites', 'groups', 'health']) expectError(403, `/api/${path}`);
    const { alex, admins } = await as(playwright, standin, 'alex', async (api) => {
      const { users, groups } = await listed(api);
      const full = groups.find((g) => g.all_collections && g.perms.includes('manage_users'));
      const sam = users.find((u) => u.email.startsWith('sam'));
      await patchUser(api, sam.id, [...sam.groups.map((x) => x.id), full.id]);
      return { alex: users.find((u) => u.email.startsWith('alex')), admins: full };
    });
    await page.goto(`/#/settings/users/${alex.id}`);
    await chip(page, admins.name).click();
    await panel(page).locator('.asked').getByRole('button', { name: 'Make the change' }).click();
    await expect(page.locator('.t-email')).toHaveCount(0);
    await expect(page.locator('.t-account')).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
    await expect(page.getByText('Didn’t load')).toHaveCount(0);
    expect((await read(page.request, '/api/me')).perms || []).not.toContain('manage_settings');
  });
});

test('what a change ended is still told when only trying it again got an answer', async ({ page, standin, playwright, expectError }) => {
  const [extra, one] = await as(playwright, standin, 'alex', async (api) => {
    const first = await group(api, 'Retry first', {});
    return [await group(api, 'Retry second', {}), await person(api, 'Retry Person', [first.id])];
  });
  expectError(0, `/api/users/${one.id}`);
  let lost = false;
  await page.route(`**/api/users/${one.id}`, async (route) => {
    if (!lost) { lost = true; return route.abort(); }
    const response = await route.fetch();
    return route.fulfill({ response, json: { ...await response.json(), invites_ended: 1 } });
  });
  await page.goto(`/#/settings/users/${one.id}`);
  await chip(page, extra.name).click();
  await panel(page).getByRole('button', { name: 'Try again' }).click();
  await expect(panel(page)).toContainText('1 unused invite ended.');
});

test('“Keep Robin” gives the keyboard back to the button that asked', async ({ page }) => {
  const { users } = await read(page.request, '/api/users');
  await page.goto(`/#/settings/users/${users.find((u) => u.email.startsWith('robin')).id}`);
  const remove = panel(page).getByRole('button', { name: 'Remove', exact: true });
  await remove.click();
  await panel(page).locator('.asked').getByRole('button', { name: 'Keep Robin' }).click();
  await expect(remove).toBeFocused();
});

const folderAt = (one, i) => one.locator('.folder-picker .pick-folder').nth(i);
const pressed = (on) => ['aria-pressed', String(on)];
// Holds the answers to the saves at url; each call of the returned function lets the next one through.
async function holdAnswers(page, url) {
  const waiting = [];
  let free = 0;
  await page.route(url, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    const response = await route.fetch();
    if (free) free -= 1;
    else await new Promise((resolve) => { waiting.push(resolve); });
    return route.fulfill({ response });
  });
  return () => { if (waiting.length) waiting.shift()(); else free += 1; };
}

test('“Everything” taken back leaves a group that opened nothing with nothing', async ({ page, standin, playwright }) => {
  const g = await as(playwright, standin, 'alex', (api) => group(api, 'Opened nothing'));
  const one = await openGroup(page, 'Opened nothing');
  await one.getByRole('button', { name: 'Everything' }).click();
  await expect.poll(async () => (await serverGroup(page, g.id)).all).toBe(true);
  await one.getByRole('button', { name: 'Only these' }).click();
  await expect.poll(() => serverGroup(page, g.id)).toEqual({ all: false, collections: [] });
  await expect(one).not.toContainText('still opens everything');
});

for (const [i, next] of ['Try again', 'the next press'].entries()) {
  test(`a folder whose answer was lost is still open to the group after ${next}`, async ({ page, standin, playwright, expectError }) => {
    const name = `Lost answer ${i}`;
    const { g, folders } = await as(playwright, standin, 'alex', async (api) => ({ g: await group(api, name), folders: (await read(api, '/api/groups')).collections }));
    expectError(0, `/api/groups/${g.id}`);
    let lost = false;
    await page.route(`**/api/groups/${g.id}`, async (route) => {
      if (lost || route.request().postDataJSON().collection_ids.length !== 1) return route.fallback();
      lost = true;
      await route.fetch();
      return route.abort();
    });
    const one = await openGroup(page, name);
    await one.getByRole('button', { name: 'Everything' }).click();
    await expect.poll(async () => (await serverGroup(page, g.id)).all).toBe(true);
    await one.getByRole('button', { name: 'Only these' }).click();
    await folderAt(one, 0).click();
    await expect(panel(page).getByRole('button', { name: 'Try again' })).toBeVisible();
    await expect(folderAt(one, 0)).toHaveAttribute(...pressed(true));
    if (next === 'Try again') await panel(page).getByRole('button', { name: next }).click();
    else await folderAt(one, 1).click();
    await expect(panel(page).getByRole('button', { name: 'Try again' })).toHaveCount(0);
    const open = folders.slice(0, next === 'Try again' ? 1 : 2).map((c) => c.id);
    await expect.poll(() => serverGroup(page, g.id)).toEqual({ all: false, collections: open });
    await quiet(page);
    await expect(panel(page).getByRole('alert')).toHaveCount(0);
    await expect(folderAt(one, 0)).toHaveAttribute(...pressed(true));
  });
}

test('an earlier answer does not undo what was pressed on a group since', async ({ page, standin, playwright }) => {
  const { g, folders } = await as(playwright, standin, 'alex', async (api) => ({ g: await group(api, 'Pressed quickly'), folders: (await read(api, '/api/groups')).collections }));
  const release = await holdAnswers(page, `**/api/groups/${g.id}`);
  const one = await openGroup(page, 'Pressed quickly');
  const saves = [];
  page.on('response', (r) => { if (r.request().method() === 'PATCH') saves.push(r); });
  await folderAt(one, 0).click();
  await folderAt(one, 1).click();
  await one.getByRole('button', { name: 'Download them' }).click();
  release();
  await expect.poll(() => saves.length).toBe(1);
  await quiet(page);
  for (const it of [folderAt(one, 0), folderAt(one, 1), one.getByRole('button', { name: 'Download them' })]) await expect(it).toHaveAttribute(...pressed(true));
  for (let i = 0; i < 3; i++) release();
  await expect.poll(() => serverGroup(page, g.id)).toEqual({ all: false, collections: folders.slice(0, 2).map((c) => c.id) });
  await expect.poll(async () => (await read(page.request, '/api/groups')).groups.find((x) => x.id === g.id).perms).toContain('download');
});

test('an earlier answer does not undo what was pressed on a person since', async ({ page, standin, playwright }) => {
  const { them, two } = await as(playwright, standin, 'alex', async (api) => ({ two: [await group(api, 'Quick one'), await group(api, 'Quick two')], them: await person(api, 'Quick Person', []) }));
  const release = await holdAnswers(page, `**/api/users/${them.id}`);
  await page.goto(`/#/settings/users/${them.id}`);
  const saves = [];
  page.on('response', (r) => { if (r.request().method() === 'PATCH') saves.push(r); });
  for (const g of two) await chip(page, g.name).click();
  release();
  await expect.poll(() => saves.length).toBe(1);
  await quiet(page);
  for (const g of two) await expect(chip(page, g.name)).toHaveAttribute(...pressed(true));
  release();
  await expect.poll(async () => (await read(page.request, '/api/users')).users.find((u) => u.id === them.id).groups.map((g) => g.id).sort()).toEqual(two.map((g) => g.id).sort());
});

for (const { how, twice } of [
  { how: 'click', twice: (page, x, y) => page.mouse.dblclick(x, y) },
  // As a browser that counts no taps tells of them, and with no time between them for a busy machine to stretch.
  {
    how: 'tap', twice: (page, x, y) => page.evaluate(([clientX, clientY]) => {
      for (let i = 0; i < 2; i++) document.elementFromPoint(clientX, clientY).dispatchEvent(new PointerEvent('click', { bubbles: true, cancelable: true, pointerType: 'touch', detail: 1, clientX, clientY }));
    }, [x, y]),
  },
]) {
  test.describe(`a double ${how}`, () => {
    test('on a folder is one press', async ({ page, standin, playwright }) => {
      const { g, folders } = await as(playwright, standin, 'alex', async (api) => ({ g: await group(api, `Double ${how}`), folders: (await read(api, '/api/groups')).collections }));
      const one = await openGroup(page, `Double ${how}`);
      const sent = writes(page);
      await folderAt(one, 0).scrollIntoViewIfNeeded();
      const box = await folderAt(one, 0).boundingBox();
      const saved = page.waitForResponse((r) => r.request().method() === 'PATCH');
      await twice(page, box.x + box.width / 2, box.y + box.height / 2);
      await (await saved).finished();
      await quiet(page);
      expect(sent).toEqual([`PATCH /api/groups/${g.id}`]);
      expect(await serverGroup(page, g.id)).toEqual({ all: false, collections: [folders[0].id] });
    });
  });
}

test('“Everything” pressed over the question about narrowing answers it, and saves nothing', async ({ page }) => {
  const admins = (await read(page.request, '/api/groups')).groups.find((g) => g.all_collections && g.perms.includes('manage_users'));
  const sent = writes(page);
  const one = await openGroup(page, admins.name);
  await one.getByRole('button', { name: 'Only these' }).click();
  await folderAt(one, 0).click();
  await expect(panel(page).locator('.asked')).toContainText('Take this from yourself?');
  await one.getByRole('button', { name: 'Everything' }).click();
  await expect(panel(page).locator('.asked')).toHaveCount(0);
  await expect(one.getByRole('button', { name: 'Everything' })).toHaveAttribute(...pressed(true));
  await quiet(page);
  expect(sent).toEqual([]);
});

// Has the page learn that the person signed in may now do only this.
const nowMay = async (page, perms) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), perms } });
  });
  await page.evaluate(async () => {
    const [{ api }, { setMe }] = await Promise.all([window.appModule('api.js'), window.appModule('shell.js')]);
    setMe(await api.get('/api/me'));
  });
};

test('what is typed stays when somebody else changes your rights, and Settings follows once it is left', async ({ page }) => {
  await page.goto('/#/settings/users/invite');
  const name = panel(page).getByRole('textbox', { name: 'Their name' });
  await name.fill('Half Typed');
  await nowMay(page, ['view', 'manage_users']);
  await quiet(page);
  await expect(name).toHaveValue('Half Typed');
  await panel(page).getByRole('button', { name: 'Close', exact: true }).click();
  await panel(page).getByRole('button', { name: 'Leave' }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(page.locator('.t-email')).toHaveCount(0);
  await expect(page.locator('.t-users')).toBeVisible();
});

test('Back leaves Settings at once after a panel went with your rights', async ({ page }) => {
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { name: 'Trash' }).first()).toBeVisible();
  await page.goto('/#/settings');
  // Clear of the faces in its middle.
  await page.getByRole('button', { name: 'Open People' }).click({ position: { x: 14, y: 14 } });
  await expect(panel(page).locator('.crowd')).toBeVisible();
  await nowMay(page, ['view']);
  await expect(page.locator('.t-email')).toHaveCount(0);
  await expect(panel(page)).toHaveCount(0);
  await expect(page).toHaveURL(/#\/settings$/);
  await quiet(page);
  await page.goBack();
  await expect(page).toHaveURL(/#\/trash$/);
});

test('a recovery link that came behind a question is told of when the panel closes', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/users/*/passkey-link', async (route) => { await held; await route.fulfill({ json: { url: 'https://archive.example.com/#/x' } }); });
  // A step back through history can take a while, and frames are drawn while the panel waits for it to go.
  await page.addInitScript(() => {
    for (const name of ['back', 'go']) {
      const step = history[name].bind(history);
      history[name] = (...args) => { setTimeout(step, 200, ...args); };
    }
  });
  // Opened from the board, so that closing it is a step back.
  await page.goto('/#/settings');
  await page.getByRole('button', { name: 'Open People' }).click({ position: { x: 14, y: 14 } });
  await faceOf(page, 'Sam').click();
  await panel(page).getByRole('button', { name: 'Help them back in' }).click();
  await panel(page).getByRole('button', { name: 'Remove', exact: true }).click();
  const answered = page.waitForResponse('**/api/users/*/passkey-link');
  release();
  await (await answered).finished();
  await quiet(page);
  await expect(panel(page).locator('.asked')).toBeVisible();
  await panel(page).locator('.panel-top').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(page.locator('.toasts .msg').filter({ hasText: /The link for .+ wasn’t shown/ })).toBeVisible();
});

test('a name about to be typed keeps its caret when an answer draws the card anew', async ({ page, standin, playwright }) => {
  const { them, g } = await as(playwright, standin, 'alex', async (api) => ({ g: await group(api, 'Caret group'), them: await person(api, 'Caret', []) }));
  const release = await holdAnswers(page, `**/api/users/${them.id}`);
  await page.goto(`/#/settings/users/${them.id}`);
  await chip(page, g.name).click();
  const name = panel(page).getByRole('textbox', { name: 'Name' });
  await name.focus();
  await name.evaluate((el) => el.setSelectionRange(3, 3));
  const old = await name.elementHandle();
  release();
  await page.waitForFunction((el) => !el.isConnected, old);
  await expect(name).toBeFocused();
  await page.keyboard.type('p');
  await expect(name).toHaveValue('Carpet');
});

// Loses the first save at each of these addresses. landed: it reaches the server all the same.
async function loseFirst(page, urls, landed = false) {
  const lost = new Set();
  await page.route(/\/api\/(users|groups)\/\d+$/, async (route) => {
    const { pathname } = new URL(route.request().url());
    if (route.request().method() !== 'PATCH' || !urls.includes(pathname) || lost.has(pathname)) return route.fallback();
    lost.add(pathname);
    if (landed) await route.fetch();
    return route.abort();
  });
}
const again = (page) => panel(page).getByRole('button', { name: 'Try again' });
const groupsOf = async (page, id) => (await read(page.request, '/api/users')).users.find((u) => u.id === id).groups.map((g) => g.id).sort();

for (const [i, between] of [false, true].entries()) {
  test(`two people whose answers were lost are both saved by trying again${between ? ', also after another press on one' : ''}`, async ({ page, standin, playwright, expectError }) => {
    const { one, two, g, other } = await as(playwright, standin, 'alex', async (api) => ({
      one: await person(api, `Early${i} Lost`, []), two: await person(api, `Later${i} Lost`, []), g: await group(api, `Lost twice ${i}`), other: await group(api, `Lost other ${i}`),
    }));
    for (const u of [one, two]) expectError(0, `/api/users/${u.id}`);
    await loseFirst(page, [one, two].map((u) => `/api/users/${u.id}`));
    await page.goto(`/#/settings/users/${one.id}`);
    await chip(page, g.name).click();
    await expect(again(page)).toBeVisible();
    await faceOf(page, `Later${i}[^,]*`).click();
    const second = page.waitForEvent('requestfailed', (r) => r.url().endsWith(`/users/${two.id}`));
    await chip(page, g.name).click();
    await second;
    if (between) {
      await chip(page, other.name).click();
      await expect.poll(() => groupsOf(page, two.id)).toEqual([g.id, other.id].sort());
      await quiet(page);
      await expect(panel(page).getByRole('alert')).toContainText(one.name);
    }
    await again(page).click();
    await expect.poll(() => groupsOf(page, one.id)).toEqual([g.id]);
    await expect.poll(async () => (await groupsOf(page, two.id)).includes(g.id)).toBe(true);
    await expect(again(page)).toHaveCount(0);
  });
}

for (const landed of [true, false]) {
  test(`a group renamed after a lost answer still says that the press may not be saved, when it was${landed ? '' : ' not'}`, async ({ page, standin, playwright, expectError }) => {
    const [before, after] = [`Before rename ${landed}`, `After rename ${landed}`];
    const { g, folders } = await as(playwright, standin, 'alex', async (api) => ({ g: await group(api, before), folders: (await read(api, '/api/groups')).collections }));
    expectError(0, `/api/groups/${g.id}`);
    await loseFirst(page, [`/api/groups/${g.id}`], landed);
    const one = await openGroup(page, before);
    await folderAt(one, 0).click();
    await expect(again(page)).toBeVisible();
    await quiet(page);
    const name = one.getByRole('textbox', { name: 'Group name' });
    await name.fill(after);
    await name.press('Enter');
    await expect.poll(async () => (await read(page.request, '/api/groups')).groups.find((x) => x.id === g.id).name).toBe(after);
    await quiet(page);
    await expect(folderAt(one, 0)).toHaveAttribute(...pressed(true));
    await again(page).click();
    await expect.poll(() => serverGroup(page, g.id)).toEqual({ all: false, collections: [folders[0].id] });
    await expect(again(page)).toHaveCount(0);
  });
}

test('a press refused because somebody else changed the person is taken off the screen at once', async ({ page, standin, playwright, expectError }) => {
  const { them, mine, theirs } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Stale Person', []), mine: await group(api, 'Stale mine'), theirs: await group(api, 'Stale theirs') }));
  expectError(409, `/api/users/${them.id}`);
  await page.goto(`/#/settings/users/${them.id}`);
  await boardRead(page);
  await expect(chip(page, mine.name)).toBeVisible();
  await as(playwright, standin, 'alex', (api) => patchUser(api, them.id, [theirs.id]));
  await chip(page, mine.name).click();
  await expect(panel(page).getByRole('alert')).toContainText('Someone else changed this');
  await expect(chip(page, mine.name)).toHaveAttribute(...pressed(false));
});

test('“Only these” puts back the folders another admin has chosen since', async ({ page, standin, playwright }) => {
  const { g, folders } = await as(playwright, standin, 'alex', async (api) => {
    const folders = (await read(api, '/api/groups')).collections;
    await group(api, 'Read by a press here');
    return { folders, g: await group(api, 'Narrowed by another', { collection_ids: [folders[0].id] }) };
  });
  const theyChoose = (data) => as(playwright, standin, 'alex', async (api) => {
    const now = (await read(api, '/api/groups')).groups.find((x) => x.id === g.id);
    await made(await api.patch(`/api/groups/${g.id}`, { data: { name: now.name, perms: now.perms, version: now.version, all_collections: false, collection_ids: [], ...data } }));
  });
  const one = await openGroup(page, 'Narrowed by another');
  await one.getByRole('button', { name: 'Everything' }).click();
  await expect.poll(async () => (await serverGroup(page, g.id)).all).toBe(true);
  // A press on another group has the lists read again.
  const seen = async (name, scope) => {
    await panel(page).getByRole('button', { name: 'Read by a press here', exact: true }).click();
    await one.getByRole('button', { name }).click();
    await panel(page).getByRole('button', { name: 'Narrowed by another', exact: true }).click();
    await expect(one.getByRole('button', { name: scope })).toHaveAttribute(...pressed(true));
  };
  await theyChoose({ collection_ids: [folders[1].id] });
  await seen('Download them', 'Only these');
  await theyChoose({ all_collections: true });
  await seen('Add new ones', 'Everything');
  await one.getByRole('button', { name: 'Only these' }).click();
  await expect.poll(() => serverGroup(page, g.id)).toEqual({ all: false, collections: [folders[1].id] });
});

// Holds the first save of this person back, then refuses it.
async function refuseFirst(page, id) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let n = 0;
  await page.route(`**/api/users/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH' || n++) return route.fallback();
    await held;
    return route.fulfill({ status: 400, json: { error: 'Not this one.' } });
  });
  return release;
}

test('a refused press leaves the ones pressed after it to be saved', async ({ page, standin, playwright, expectError }) => {
  const { them, a, b } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Queue Person', []), a: await group(api, 'Queue first'), b: await group(api, 'Queue second') }));
  expectError(400, `/api/users/${them.id}`);
  const release = await refuseFirst(page, them.id);
  await page.goto(`/#/settings/users/${them.id}`);
  await chip(page, a.name).click();
  await chip(page, b.name).click();
  release();
  await expect.poll(() => groupsOf(page, them.id)).toEqual([b.id]);
  await expect(panel(page).getByRole('alert')).toHaveText('Not this one.');
  await quiet(page);
  await expect(chip(page, a.name)).toHaveAttribute(...pressed(false));
  await expect(chip(page, b.name)).toHaveAttribute(...pressed(true));
  await expect(panel(page).getByRole('alert')).toHaveText('Not this one.');
});

test('a press in doubt is kept until the lists are read, and closing asks first', async ({ page, standin, playwright, expectError }) => {
  const { them, g } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Doubted Person', []), g: await group(api, 'Doubted group') }));
  expectError(0, `/api/users/${them.id}`);
  expectError(0, '/api/users');
  await loseFirst(page, [`/api/users/${them.id}`]);
  await page.goto(`/#/settings/users/${them.id}`);
  await boardRead(page);
  await chip(page, g.name).click();
  await expect(again(page)).toBeVisible();
  await quiet(page);
  await page.route('**/api/users', (route) => (route.request().method() === 'GET' ? route.abort() : route.fallback()));
  const failed = page.waitForEvent('requestfailed', (r) => r.url().endsWith('/api/users'));
  await panel(page).getByRole('button', { name: 'Show what Archive holds' }).click();
  await failed;
  await quiet(page);
  await expect(again(page)).toBeVisible();
  await panel(page).locator('.panel-top').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(panel(page).locator('.asked')).toContainText('Leave without saving?');
});

test('a link that comes while leaving its form is asked about does not stop the leaving', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/invites', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    await held;
    return route.fulfill({ json: { url: 'https://archive.example.com/#/x' } });
  });
  await page.goto('/#/settings/users/invite');
  await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Slow Link');
  await panel(page).getByRole('textbox', { name: 'Their email' }).fill('slow.link@example.com');
  await panel(page).locator('.about .chips .chip:enabled').first().click();
  await panel(page).getByRole('button', { name: 'Make their link' }).click();
  await faceOf(page, 'Alex[^,]*').click();
  const asked = panel(page).locator('.asked');
  await expect(asked).toContainText('Leave without saving?');
  release();
  await expect(panel(page).locator('.link-once')).toBeVisible();
  await asked.getByRole('button', { name: 'Leave' }).click();
  await expect(faceOf(page, 'Alex[^,]*')).toHaveAttribute(...pressed(true));
});

test('a refusal that comes after another face was chosen names who it is about', async ({ page, standin, playwright, expectError }) => {
  const { them, g } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Late Refusal', []), g: await group(api, 'Late group') }));
  expectError(400, `/api/users/${them.id}`);
  const release = await refuseFirst(page, them.id);
  await page.goto(`/#/settings/users/${them.id}`);
  await chip(page, g.name).click();
  await faceOf(page, 'Alex[^,]*').click();
  release();
  await expect(panel(page).getByRole('alert')).toHaveText('Late Refusal: Not this one.');
});

test('of many collections, every one that somebody can open is named', async ({ page }) => {
  await page.route('**/api/groups', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    json.collections.push(...Array.from({ length: 13 }, (_, i) => ({ id: 9001 + i, name: `Shelf ${i + 1}` })));
    return route.fulfill({ response, json });
  });
  await page.goto('/#/settings/users');
  await faceOf(page, 'Alex[^,]*').click();
  const keys = panel(page).locator('.about .keys');
  await expect(keys.getByText('Shelf 13', { exact: true })).toBeVisible();
  await noSidewaysScroll(page);
});

test('a press on a new group that cannot be read back is refused once, not asked for again and again', async ({ page, expectError }) => {
  // Once after the group is made, once for the press.
  expectError(503, '/api/groups');
  expectError(503, '/api/groups');
  await page.goto('/#/settings/users/groups');
  await panel(page).getByRole('button', { name: 'New group' }).click();
  await panel(page).getByRole('textbox', { name: 'Name' }).fill('Not read back');
  let reads = 0;
  await page.route('**/api/groups', async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    reads += 1;
    return route.fulfill({ status: 503, json: { error: 'Not now.' } });
  });
  await panel(page).getByRole('button', { name: 'Make group' }).click();
  await expect(panel(page).getByRole('textbox', { name: 'Group name' })).toHaveValue('Not read back');
  const everything = panel(page).getByRole('button', { name: 'Everything', exact: true });
  await everything.click();
  await expect(panel(page).getByRole('alert')).toBeVisible();
  await expect(everything).toHaveAttribute('aria-pressed', 'false');
  expect(reads).toBe(2);
});

test('“Only these” after a lost “Everything” gives back no folder another admin has taken', async ({ page, standin, playwright, expectError }) => {
  const { g, folders } = await as(playwright, standin, 'alex', async (api) => {
    const folders = (await read(api, '/api/groups')).collections;
    return { folders, g: await group(api, 'Taken from meanwhile', { collection_ids: [folders[0].id, folders[1].id] }) };
  });
  expectError(0, `/api/groups/${g.id}`);
  await loseFirst(page, [`/api/groups/${g.id}`]);
  const one = await openGroup(page, 'Taken from meanwhile');
  const reread = page.waitForResponse((r) => r.request().method() === 'GET' && r.url().endsWith('/api/groups'));
  await one.getByRole('button', { name: 'Everything' }).click();
  await reread;
  await expect(again(page)).toBeVisible();
  await quiet(page);
  await as(playwright, standin, 'alex', async (api) => {
    const now = (await read(api, '/api/groups')).groups.find((x) => x.id === g.id);
    await made(await api.patch(`/api/groups/${g.id}`, { data: { name: now.name, perms: now.perms, version: now.version, all_collections: false, collection_ids: [folders[0].id] } }));
  });
  const saved = page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(`/api/groups/${g.id}`));
  await one.getByRole('button', { name: 'Only these' }).click();
  expect((await saved).ok()).toBe(true);
  expect(await serverGroup(page, g.id)).toEqual({ all: false, collections: [folders[0].id] });
});

test('a refusal after a press that was saved but never answered shows what was saved', async ({ page, standin, playwright, expectError }) => {
  const { them, a, b } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Kept Unheard', []), a: await group(api, 'Unheard first'), b: await group(api, 'Unheard second') }));
  expectError(0, `/api/users/${them.id}`);
  expectError(0, '/api/users');
  expectError(400, `/api/users/${them.id}`);
  await loseFirst(page, [`/api/users/${them.id}`], true);
  await page.goto(`/#/settings/users/${them.id}`);
  await expect(chip(page, a.name)).toBeVisible();
  // Claude's tile reads the people too, and may come after the panel.
  await boardRead(page);
  const away = (route) => (route.request().method() === 'GET' ? route.abort() : route.fallback());
  await page.route('**/api/users', away);
  const failed = page.waitForEvent('requestfailed', (r) => r.url().endsWith('/api/users'));
  await chip(page, a.name).click();
  await failed;
  await quiet(page);
  await page.unroute('**/api/users', away);
  await page.route(`**/api/users/${them.id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 400, json: { error: 'Not this one.' } }) : route.fallback()));
  await chip(page, b.name).click();
  await expect(panel(page).getByRole('alert')).toContainText('Not this one.');
  await expect(chip(page, b.name)).toHaveAttribute(...pressed(false));
  await expect(chip(page, a.name)).toHaveAttribute(...pressed(true));
});

test('a refusal whose panel was closed while the next press was saved is still told', async ({ page, standin, playwright, expectError }) => {
  const { them, a, b } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Closed Over', []), a: await group(api, 'Closed first'), b: await group(api, 'Closed second') }));
  expectError(400, `/api/users/${them.id}`);
  const refuse = await refuseFirst(page, them.id);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let n = 0;
  await page.route(`**/api/users/${them.id}`, async (route) => {
    if (route.request().method() !== 'PATCH' || !n++) return route.fallback();
    await held;
    return route.fallback();
  });
  await page.goto(`/#/settings/users/${them.id}`);
  await chip(page, a.name).click();
  await chip(page, b.name).click();
  const second = page.waitForRequest((r) => r.method() === 'PATCH' && n === 1);
  refuse();
  await second;
  await panel(page).locator('.panel-top').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(panel(page)).toHaveCount(0);
  release();
  await expect(page.getByText('Not saved: People. Not this one.').last()).toBeVisible();
});

test('a press tried again is told of when the panel closed before the lists could be read', async ({ page, standin, playwright, expectError }) => {
  const { them, g } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Gone Before', []), g: await group(api, 'Gone group') }));
  expectError(0, `/api/users/${them.id}`);
  expectError(0, '/api/users');
  await loseFirst(page, [`/api/users/${them.id}`]);
  await page.goto(`/#/settings/users/${them.id}`);
  await boardRead(page);
  await chip(page, g.name).click();
  await expect(again(page)).toBeVisible();
  await quiet(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/users', async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    await held;
    return route.abort();
  });
  const asked = page.waitForRequest((r) => r.url().endsWith('/api/users'));
  await again(page).click();
  await asked;
  await panel(page).locator('.panel-top').getByRole('button', { name: 'Close', exact: true }).click();
  await panel(page).locator('.asked').getByRole('button', { name: 'Leave' }).click();
  await expect(panel(page)).toHaveCount(0);
  release();
  await expect(page.getByText('No answer: People.').last()).toBeVisible();
});

test('a second question about signing somebody out waits for the first', async ({ page, standin, playwright, expectError }) => {
  const { one, two, g } = await as(playwright, standin, 'alex', async (api) => ({
    one: await person(api, 'Early Sign', []), two: await person(api, 'Later Sign', []), g: await group(api, 'Signs out'),
  }));
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  for (const u of [one, two]) {
    expectError(409, `/api/users/${u.id}`);
    await page.route(`**/api/users/${u.id}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      if (u === one) await held;
      return route.fulfill({ status: 409, json: { error: `Saving signs out ${u.name}.`, new_sign_in: true } });
    });
  }
  await page.goto(`/#/settings/users/${one.id}`);
  await chip(page, g.name).click();
  await faceOf(page, 'Later Sign').click();
  await chip(page, g.name).click();
  const second = page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(`/users/${two.id}`));
  release();
  const asked = panel(page).locator('.asked');
  await expect(asked).toContainText('Early Sign');
  await second;
  await quiet(page);
  await expect(asked).toContainText('Early Sign');
  await asked.getByRole('button', { name: 'Keep it as it was' }).click();
  await expect(asked).toContainText('Later Sign');
});

test('People opened again shows what was saved after it was closed', async ({ page, standin, playwright }) => {
  const { them, a, b } = await as(playwright, standin, 'alex', async (api) => ({ them: await person(api, 'Still Saving', []), a: await group(api, 'Saving first'), b: await group(api, 'Saving second') }));
  const next = await holdAnswers(page, `**/api/users/${them.id}`);
  await page.goto(`/#/settings/users/${them.id}`);
  await chip(page, a.name).click();
  await chip(page, b.name).click();
  await panel(page).locator('.panel-top').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(panel(page)).toHaveCount(0);
  await page.getByRole('button', { name: `Open ${them.name}` }).or(page.getByRole('button', { name: /^All \d+ people$/ })).first().click();
  await faceOf(page, 'Still[^,]*').click();
  await expect(chip(page, b.name)).toHaveAttribute(...pressed(false));
  next();
  next();
  await expect(chip(page, b.name)).toHaveAttribute(...pressed(true));
  await expect(chip(page, a.name)).toHaveAttribute(...pressed(true));
});

test('somebody who needs a recovery link still shows when they were last here', async ({ page }) => {
  await page.route('**/api/users', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    Object.assign(json.users.find((u) => u.email.startsWith('sam')), { name: 'Linkless', signin: 'needs_link', last_seen_at: '2020-03-04T10:00:00Z' });
    return route.fulfill({ response, json });
  });
  await page.goto('/#/settings/users');
  await faceOf(page, 'Linkless').click();
  await expect(panel(page).locator('.about')).toContainText(/Needs a recovery link to sign in again · last here .*2020/);
});

test('the face chosen is in sight in the row of faces', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#/settings/users/invite');
  await expect(panel(page).locator('.crowd').getByRole('button', { name: 'Invite someone' })).toBeInViewport({ ratio: 0.99 });
});

test('the face chosen is in sight though the faces came while the panel still grew', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#/settings');
  await page.evaluate(() => {
    const growing = new CSSStyleSheet();
    growing.replaceSync('[role="dialog"] { scale: 0.8; }');
    document.adoptedStyleSheets.push(growing);
    location.hash = '#/settings/users/invite';
  });
  await expect(panel(page).locator('.crowd').getByRole('button', { name: 'Invite someone' })).toBeInViewport({ ratio: 0.99 });
});

test('the faces stay in sight when a field gets the keyboard while the panel still grows', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#/settings');
  await boardRead(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/groups', async (route) => { await held; return route.fallback(); });
  await page.evaluate(() => {
    // The growing stands still at its start, as on a slow machine, until the field has the keyboard.
    const animate = Element.prototype.animate;
    Element.prototype.animate = function held(...args) {
      const anim = animate.apply(this, args);
      if (this.matches('.p-users')) { anim.pause(); window.growing = anim; }
      return anim;
    };
    location.hash = '#/settings/users/invite';
  });
  await page.waitForFunction(() => window.growing);
  release();
  await expect(panel(page).getByRole('textbox', { name: 'Their name' })).toBeFocused();
  await page.evaluate(() => window.growing.play());
  await expect(panel(page).locator('.crowd').getByRole('button', { name: 'Invite someone' })).toBeInViewport({ ratio: 0.99 });
});

test('“People” pressed again while leaving a half-typed invite is asked about keeps the invite', async ({ page }) => {
  await page.goto('/#/settings/users/invite');
  await panel(page).getByRole('textbox', { name: 'Their name' }).fill('Half Typed');
  await panel(page).getByRole('button', { name: 'Groups', exact: true }).click();
  await expect(panel(page).locator('.asked')).toContainText('Leave without saving?');
  await panel(page).getByRole('button', { name: 'People', exact: true }).click();
  await expect(panel(page).locator('.asked')).toHaveCount(0);
  await expect(panel(page).getByRole('textbox', { name: 'Their name' })).toHaveValue('Half Typed');
});

test('a face drawn from a name alone has the initials the server gives the same person', async ({ page }) => {
  await page.goto('/#/settings');
  const drawn = await page.evaluate(async () => (await import('/js/art.js')).face({ id: 1, name: 'Ana Maria Costa' }, 's').textContent);
  expect(drawn).toBe('AM');
});
