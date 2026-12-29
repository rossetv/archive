const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, SOON } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const since = '2026-01-05T12:00:00Z';
const used = '2026-02-03T12:00:00Z';
const alex = { id: 7, user: { id: 1, name: 'Alex Rowe' }, since, last_used_at: used };
const sam = { id: 8, user: { id: 2, name: 'Sam Featherstonehaugh-Worthington' }, since };
const activity = [{ at: used, what: 'Moved “MOT certificate” to Car', for: 'Sam Okafor', for_id: 2 }];

const connector = (answer) => ({ url: '', clients: [alex, sam], activity: [], ...answer });
const open = async (page, answer = {}) => {
  const deleted = [];
  await page.route('**/api/connector', (route) => route.fulfill({ json: connector(answer) }));
  await page.route('**/api/connector/clients/**', (route) => {
    deleted.push(new URL(route.request().url()).pathname.replace(/^.*\/api/, '/api'));
    return route.fulfill({ status: 204 });
  });
  await page.goto('/#/settings/claude');
  await expect(panel(page).getByRole('heading', { name: 'Connect yours' })).toBeVisible();
  return deleted;
};
const panel = (page) => page.getByRole('dialog', { name: 'Claude', exact: true });
const question = (page, name) => panel(page).getByRole('group', { name });
const press = (scope, name) => scope.getByRole('button', { name, exact: true }).click();

test('disconnecting one person leaves the others', async ({ page }) => {
  const deleted = await open(page);
  await press(panel(page), 'Disconnect Sam Featherstonehaugh-Worthington');
  const ask = question(page, 'Disconnect Claude for Sam Featherstonehaugh-Worthington?');
  await expect(ask).toContainText('Claude stops working for Sam at once, until they connect again.');
  await press(ask, 'Disconnect');
  await expect(panel(page).getByRole('button', { name: /^Disconnect Sam/ })).toHaveCount(0);
  await expect(panel(page).getByRole('button', { name: 'Disconnect Alex Rowe' })).toBeVisible();
  expect(deleted).toEqual(['/api/connector/clients/8/users/2']);
  await noSidewaysScroll(page);
});

const together = [alex, { ...sam, id: 7 }];
const WHOM = 'Who should Claude stop working for?';
const asked = async (page) => {
  const deleted = await open(page, { clients: together });
  const row = panel(page).locator('.item');
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('Alex Rowe and Sam Featherstonehaugh-Worthington');
  await press(row, 'Disconnect Alex Rowe and Sam Featherstonehaugh-Worthington');
  return { deleted, ask: question(page, WHOM) };
};

test('one of two on a shared connection is disconnected, and the other stays', async ({ page }) => {
  const { deleted, ask } = await asked(page);
  await expect(ask).toContainText('Claude stops working for them at once, until they connect again.');
  await press(ask, 'Sam Featherstonehaugh-Worthington');
  await expect(panel(page).getByRole('button', { name: 'Disconnect Alex Rowe', exact: true })).toBeVisible();
  await expect(panel(page).locator('.item b')).toHaveText(['Alex Rowe']);
  await expect(ask).toHaveCount(0);
  expect(deleted).toEqual(['/api/connector/clients/7/users/2']);
});

test('a shared connection is ended for everybody, once it says it ends for all of them', async ({ page }) => {
  const { deleted, ask } = await asked(page);
  await expect(ask).toContainText('Claude stops working for all of them at once, until they connect again.');
  await press(ask, 'Everybody');
  await expect(panel(page).getByText('Nobody has connected yet.')).toBeVisible();
  expect(deleted).toEqual(['/api/connector/clients/7']);
});

test('the way out of the question disconnects nobody', async ({ page }) => {
  const { deleted, ask } = await asked(page);
  await expect(ask.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(ask).toHaveCount(0);
  await expect(panel(page).locator('.item b')).toHaveText(['Alex Rowe and Sam Featherstonehaugh-Worthington']);
  expect(deleted).toEqual([]);
});

test('more names than fit end in how many more, all of them in the title', async ({ page }) => {
  const clients = ['Alex', 'Sam', 'Robin', 'Casey', 'Jo'].map((name, i) => ({ id: 7, user: { id: i + 1, name }, since }));
  await open(page, { clients });
  const names = panel(page).locator('.item b');
  await expect(names).toHaveText('Alex, Sam and 3 more');
  await expect(names).toHaveAttribute('title', 'Alex, Sam, Robin, Casey and Jo');
});

test('a person who may not change settings sees their own connection, and nobody else’s', async ({ browser, standin }) => {
  const context = await browser.newContext({ baseURL: standin.url, ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 } });
  const { hostname } = new URL(standin.url);
  await context.addCookies([{ name: '__Host-archive', value: standin.info.sam.session, domain: hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
  const page = await context.newPage();
  let asked = 0;
  await page.route('**/api/connector', (route) => { asked++; return route.fulfill({ json: connector({ activity }) }); });
  await page.route('**/api/me/claude', (route) => route.fulfill({ json: { set_up: true, url: 'https://archive.example.com/mcp', clients: [{ ...sam, user: { id: 2, name: 'Sam' } }] } }));
  await page.goto('/#/settings');
  await expect(page.locator('.t-claude')).toContainText('I’m connected to you');
  await page.getByRole('button', { name: 'Open Claude' }).click();
  await expect(panel(page).getByRole('heading', { name: 'Yours', exact: true })).toBeVisible();
  await expect(panel(page).locator('.item b')).toHaveText(['Sam']);
  await expect(panel(page)).not.toContainText('Alex');
  await expect(panel(page)).not.toContainText('MOT certificate');
  await expect(panel(page).getByRole('switch')).toHaveCount(0);
  await expect(panel(page)).toContainText('move to Trash and put back. It never changes any setting or user');
  await expect(panel(page)).not.toContainText('the details noted on them');
  expect(asked).toBe(0);
  await context.close();
});

test('Claude Code is allowed with the sign-in settings as they are, version and all', async ({ page }) => {
  let sent;
  await page.route('**/api/settings/signin', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sent = route.request().postDataJSON();
    return route.fulfill({ json: { ...sent, version: `${sent.version}+` } });
  });
  const before = await (await page.request.get('/api/settings/signin')).json();
  await open(page);
  await panel(page).getByText('For whoever runs the server').click();
  const toggle = panel(page).getByRole('switch', { name: 'Allow Claude Code on the same computer' });
  await toggle.click();
  await expect.poll(() => sent).toBeTruthy();
  expect(before.version).toBeTruthy();
  expect(sent.version).toBe(before.version);
  expect(sent.allow_loopback_redirects).toBe(true);
  expect(sent.public_url).toBe(before.public_url);
  await expect(panel(page).locator('.saved-mark.on:not(.busy)')).toBeVisible();
  await expect(toggle).toHaveAttribute('aria-checked', 'true');
});

test('behind a gateway the panel names who has connected and offers no Disconnect', async ({ page }) => {
  const recent = [alex, sam].map((x) => ({ user: x.user, since, at: used }));
  await open(page, { mode: 'sso', clients: [], recent });
  for (const x of recent) await expect(panel(page).locator('.item', { hasText: x.user.name })).toContainText(/Since .*2026 · last used .*Feb/);
  await expect(panel(page).getByRole('button', { name: /Disconnect/ })).toHaveCount(0);
  await expect(panel(page)).toContainText('end the session at the gateway');
  await expect(panel(page).getByText('Searching and reading are not listed.')).toBeVisible();
  await noSidewaysScroll(page);
});

test('whom Claude changed something for is told apart from a user who never connected it', async ({ page }) => {
  await page.route('**/api/users', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, users: [...body.users, { ...body.users[0], id: 99, name: 'Sam Reed' }] } });
  });
  await page.route('**/api/connector', (route) => route.fulfill({ json: connector({ clients: [alex], activity }) }));
  await page.goto('/#/settings');
  await expect(page.locator('.t-claude')).toContainText('for Sam Okafor,');
  await page.getByRole('button', { name: 'Open Claude' }).click({ position: { x: 14, y: 14 } });
  await expect(panel(page)).toContainText('for Sam Okafor,');
});

test('the tile says what Claude did and for whom, and the panel has the address and the upload domain to copy', async ({ page }) => {
  await page.addInitScript(() => { navigator.clipboard.writeText = () => Promise.resolve(); });
  await page.route('**/api/connector', (route) => route.fulfill({ json: connector({ url: 'https://archive.example.com/mcp', activity }) }));
  await page.goto('/#/settings');
  const tile = page.locator('.t-claude');
  await expect(tile).toContainText('Moved “MOT certificate” to Car');
  await expect(tile).toContainText(/for Sam,/);
  await expect(tile.getByRole('img', { name: 'Connected: Alex Rowe and Sam Featherstonehaugh-Worthington' })).toBeVisible();
  await page.getByRole('button', { name: 'Open Claude' }).click({ position: { x: 14, y: 14 } });
  await expect(panel(page).locator('.howto .copy-line code')).toHaveText(['https://archive.example.com/mcp']);
  await expect(panel(page)).toContainText('change the details noted on them and their names');
  await panel(page).getByText('More about these steps').click();
  await expect(panel(page).getByRole('button', { name: 'Copy archive.example.com' })).toBeVisible();
  const copy = panel(page).getByRole('button', { name: 'Copy https://archive.example.com/mcp' });
  await copy.click();
  await expect(copy).toHaveText('Copied');
  await expect(copy).toHaveText('Copy', SOON);
  await noSidewaysScroll(page);
});
