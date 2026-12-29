const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { boardRead } = require('./support/session');

// Flags no other file asks for give this one a stand-in of its own, which it may change.
test.use({ standinFlags: ['-docs', '2'] });
test.describe.configure({ mode: 'parallel' });

const SIGNIN = '**/api/settings/signin';
const TEST = '**/api/settings/signin/test';
const PROXIES = '**/api/settings/proxies';
const FINE = { ok: true, message: 'These values would let you in.' };

const panel = (page) => page.getByRole('dialog', { name: 'Sign-in' });
const button = (page, name) => panel(page).getByRole('button', { name, exact: true });
const press = (page, name) => button(page, name).click();
const asked = (page, title) => panel(page).getByRole('group', { name: title });
const way = (page, name) => panel(page).getByRole('switch', { name });
const passkey = (page) => way(page, 'With a passkey');
const password = (page) => way(page, 'With a password and a code');
const open = (page, rest = '') => page.goto(`/#/settings/signin${rest}`);
const saved = async (page) => (await page.request.get('/api/settings/signin')).json();

// Every test and save the page sends, in order.
function sent(page) {
  const all = [];
  page.on('request', (r) => {
    const { pathname } = new URL(r.url());
    if (r.method() !== 'GET' && pathname.startsWith('/api/settings/')) all.push(`${r.method()} ${pathname.replace('/api/settings/', '')}`);
  });
  return all;
}

// Changes what one read answers; nothing is saved by it.
const answering = (page, path, change) => page.route(path, async (route) => {
  if (route.request().method() !== 'GET') return route.fallback();
  const response = await route.fetch();
  return route.fulfill({ response, json: change(await response.json()) });
});
const behindGateway = (page) => answering(page, SIGNIN, (s) => ({ ...s, mode: 'sso', gateway: { team_name: 'example.cloudflareaccess.com', audiences: ['web-tag'] } }));
// This stand-in has no gateway in front, so the check is answered and the save goes no further than the browser.
async function gatewayAgrees(page) {
  await page.route(TEST, (route) => route.fulfill({ json: FINE }));
  await page.route(SIGNIN, (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: { ...route.request().postDataJSON(), version: 'next' } }) : route.fallback()));
}

async function typeGateway(page) {
  await open(page, '/gateway');
  await panel(page).getByLabel('Team domain').fill('yourteam');
  await panel(page).getByLabel('Web app AUD tag').fill('web-tag');
}

test('the last way in cannot be turned off, and nothing is sent', async ({ page }) => {
  await answering(page, SIGNIN, (s) => ({ ...s, passkeys: true, password_code: false }));
  const requests = sent(page);
  await open(page);
  await passkey(page).click();
  await expect(panel(page).getByRole('alert')).toHaveText('One of the two has to stay on.');
  await expect(passkey(page)).toBeChecked();
  expect(requests).toEqual([]);
});

test('a way the server will not let go comes back with its reason', async ({ page, expectError }) => {
  expectError(400, '/api/settings/signin');
  await open(page);
  // Alex has no passkey, so passwords are the only way Alex gets in.
  await password(page).click();
  await expect(panel(page).getByRole('alert')).toContainText('no way left to sign in');
  await expect(password(page)).toBeChecked();
  expect((await saved(page)).password_code).toBe(true);
});

test('a stored length that is none of the four is offered too', async ({ page }) => {
  await answering(page, SIGNIN, (s) => ({ ...s, session_days: 14 }));
  await open(page);
  await expect(button(page, '14 days')).toHaveAttribute('aria-pressed', 'true');
});

test.describe('how long people stay signed in', () => {
  test.use({ ownStandin: true });

  test('is saved as it is pressed', async ({ page }) => {
    await open(page);
    await press(page, 'A week');
    await expect.poll(async () => (await saved(page)).session_days).toBe(7);
    await noSidewaysScroll(page);
  });
});

test('a change to a gateway is checked, then asked about with what it costs, and only then saved', async ({ page }) => {
  await gatewayAgrees(page);
  const requests = sent(page);
  await typeGateway(page);
  await press(page, 'Check it and switch');
  const question = asked(page, 'Change the sign-in mode?');
  await expect(question).toContainText('Everyone else is signed out');
  await expect(question).toContainText('connection to Claude is ended');
  await expect(question.getByRole('button', { name: 'Leave it as it is' })).toBeFocused();
  expect(requests).toEqual(['POST signin/test']);
  await press(page, 'Leave it as it is');
  await expect(panel(page).getByLabel('Team domain')).toHaveValue('yourteam');
  expect(requests).toEqual(['POST signin/test']);
  await press(page, 'Check it and switch');
  await press(page, 'Change it');
  await expect.poll(() => requests).toEqual(['POST signin/test', 'POST signin/test', 'PUT signin']);
});

test('going back to Archive’s own sign-in is asked about before anything is saved', async ({ page }) => {
  await behindGateway(page);
  await gatewayAgrees(page);
  const requests = sent(page);
  await open(page);
  await expect(panel(page).getByText('Cloudflare Access lets people in')).toBeVisible();
  await press(page, 'Stop using it');
  await press(page, 'Check it and switch');
  await expect(asked(page, 'Change the sign-in mode?')).toContainText('connection to Claude is ended');
  await press(page, 'Leave it as it is');
  expect(requests).toEqual(['POST signin/test']);
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await press(page, 'Check it and switch');
  await press(page, 'Change it');
  expect((await put).postDataJSON().mode).toBe('own');
});

test('a change of mode is done although who is signed in is never answered', async ({ page }) => {
  await gatewayAgrees(page);
  await typeGateway(page);
  await page.route('**/api/me', () => {});
  await press(page, 'Check it and switch');
  await press(page, 'Change it');
  await expect(panel(page).getByRole('heading', { name: 'How does everyone get in?' })).toBeVisible();
});

test('gateway values the server refuses are not asked about, not saved and not offered to be saved anyway', async ({ page }) => {
  const requests = sent(page);
  await typeGateway(page);
  await press(page, 'Only check it');
  await expect(panel(page).getByRole('status').filter({ hasText: 'did not come through the gateway' })).toBeVisible();
  await press(page, 'Check it and switch');
  await expect(panel(page).getByRole('alert')).toContainText('did not come through the gateway');
  await expect(panel(page).getByRole('alert')).toContainText('Nothing is saved.');
  await expect(button(page, 'Save anyway')).toHaveCount(0);
  await expect(asked(page, 'Change the sign-in mode?')).toHaveCount(0);
  await expect(panel(page).getByLabel('Team domain')).toHaveValue('yourteam');
  expect(requests).toEqual(['POST signin/test', 'POST signin/test']);
  expect((await saved(page)).mode).toBe('own');
  await noSidewaysScroll(page);
});

test('a proxy is not saved until somebody has said which header names the visitor', async ({ page }) => {
  await page.route(TEST, (route) => route.fulfill({ json: FINE }));
  await page.route(PROXIES, (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: { ...route.request().postDataJSON(), peer: '127.0.0.1', client_ip: '127.0.0.1', forwarded: {}, version: 'next' } }) : route.fallback()));
  const requests = sent(page);
  await open(page, '/proxies');
  const header = panel(page).getByRole('combobox', { name: 'The header with the visitor’s address' });
  await expect(header).toHaveValue('');
  await panel(page).getByRole('textbox', { name: 'Their addresses' }).fill('192.0.2.7');
  await press(page, 'Try it and save');
  await expect(panel(page).getByRole('alert')).toContainText('Choose the header');
  await expect(header).toBeFocused();
  expect(requests).toEqual([]);
  await header.selectOption('X-Real-IP');
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await press(page, 'Try it and save');
  expect((await put).postDataJSON().header).toBe('X-Real-IP');
});

test('behind a gateway only Claude’s own tag is saved without a check, and a changed web tag is still checked', async ({ page }) => {
  await behindGateway(page);
  // As it answers somebody who did not come through the gateway.
  await page.route(TEST, (route) => route.fulfill({ json: { ok: false, message: 'Not through the gateway.' } }));
  await page.route(SIGNIN, (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: { ...route.request().postDataJSON(), version: 'next' } }) : route.fallback()));
  const requests = sent(page);
  await open(page, '/gateway');
  const web = panel(page).getByLabel('Web app AUD tag');
  await web.fill('other-web-tag');
  await press(page, 'Check it and save');
  await expect(panel(page).getByRole('alert')).toContainText('Nothing is saved.');
  expect(requests).toEqual(['POST signin/test']);
  await web.fill('web-tag');
  await panel(page).getByLabel('Claude (/mcp) AUD tag').fill('claude-tag');
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await press(page, 'Check it and save');
  expect((await put).postDataJSON().gateway.audiences).toEqual(['web-tag', 'claude-tag']);
  expect(requests).toEqual(['POST signin/test', 'PUT signin']);
});

test.describe('a move to another address', () => {
  test.use({ ownStandin: true });

  test('is checked and asked about, as the old passkeys stop working', async ({ page }) => {
    const requests = sent(page);
    const was = (await saved(page)).public_url;
    await open(page);
    await press(page, 'Move');
    await panel(page).getByRole('textbox', { name: 'Public address' }).fill('https://new.example.com');
    await press(page, 'Try it and move');
    await expect(asked(page, 'Move to a new address?')).toContainText('Passkeys made for the old address stop working');
    await press(page, 'Stay here');
    expect(requests).toEqual(['POST signin/test']);
    expect((await saved(page)).public_url).toBe(was);
    await press(page, 'Try it and move');
    await asked(page, 'Move to a new address?').getByRole('button', { name: 'Move' }).click();
    await expect(panel(page).getByText('new.example.com')).toBeVisible();
    expect((await saved(page)).public_url).toBe('https://new.example.com');
  });
});

test('proxies are saved only once the check has passed', async ({ page }) => {
  let answer = { ok: false, message: 'Not from here.' };
  await page.route(TEST, (route) => route.fulfill({ json: answer }));
  // Answered here, so that the other tests find the proxies as they were.
  await page.route(PROXIES, (route) => (route.request().method() === 'PUT'
    ? route.fulfill({ json: { cidrs: [], header: '', peer: '127.0.0.1', client_ip: '203.0.113.9', forwarded: {}, version: 'next' } }) : route.fallback()));
  const requests = sent(page);
  await open(page, '/proxies');
  await panel(page).getByRole('textbox', { name: 'Their addresses' }).fill('192.0.2.7');
  await panel(page).getByRole('combobox', { name: 'The header with the visitor’s address' }).selectOption('X-Real-IP');
  await press(page, 'Try it and save');
  await expect(panel(page).getByRole('alert')).toContainText('Not from here. Nothing is saved.');
  await expect(button(page, 'Save anyway')).toHaveCount(0);
  expect(requests).toEqual(['POST signin/test']);
  answer = FINE;
  await press(page, 'Try it and save');
  await expect(panel(page).getByText('Saved. Archive sees you as 203.0.113.9.')).toBeVisible();
  expect(requests).toEqual(['POST signin/test', 'POST signin/test', 'PUT proxies']);
});

test.describe('a proxy in front', () => {
  test.use({ ownStandin: true });

  test('is warned about, filled in from the visit and saved', async ({ page, context }) => {
    await context.setExtraHTTPHeaders({ 'X-Forwarded-For': '203.0.113.9' });
    await open(page);
    await expect(panel(page).getByText('A proxy seems to be in front.')).toBeVisible();
    await press(page, 'Look');
    await press(page, 'Fill in from this visit');
    await expect(panel(page).getByRole('textbox', { name: 'Their addresses' })).toHaveValue('127.0.0.1');
    await expect(panel(page).getByRole('combobox', { name: 'The header with the visitor’s address' })).toHaveValue('X-Forwarded-For');
    await noSidewaysScroll(page);
    await press(page, 'Try it and save');
    await expect(panel(page).getByRole('heading', { name: 'How does everyone get in?' })).toBeVisible();
    await expect(panel(page).getByText('A proxy seems to be in front.')).toHaveCount(0);
    await panel(page).getByText('For whoever runs the server').click();
    await expect(panel(page).getByText('Behind a proxy at 127.0.0.1')).toBeVisible();
    await expect(panel(page).getByText('Archive takes your address to be 203.0.113.9')).toBeVisible();
  });
});

test('where two proxies named the visitor the nearer one is filled in, written as people write it', async ({ page, context }) => {
  await context.setExtraHTTPHeaders({ 'CF-Connecting-IP': '203.0.113.9', 'X-Real-IP': '203.0.113.9' });
  await answering(page, PROXIES, (p) => ({ ...p, header: 'X-Real-Ip' }));
  await open(page, '/proxies');
  const header = panel(page).getByRole('combobox', { name: 'The header with the visitor’s address' });
  await expect(header).toHaveValue('X-Real-IP');
  await header.selectOption('X-Forwarded-For');
  await press(page, 'Fill in from this visit');
  await expect(header).toHaveValue('X-Real-IP');
});

test.describe('a change someone else made since the panel was opened', () => {
  test.use({ ownStandin: true });

  const theirs = async (page, standin, path, change) => {
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    const now = await (await page.request.get(path)).json();
    expect((await page.request.put(path, { headers, data: change(now) })).status()).toBe(200);
  };

  test('to a sign-in setting is not undone by a switch or a typed address', async ({ page, standin, expectError }) => {
    expectError(409, '/api/settings/signin');
    expectError(409, '/api/settings/signin/test');
    await open(page);
    await boardRead(page);
    await expect(passkey(page)).toBeVisible();
    await theirs(page, standin, '/api/settings/signin', (s) => ({ ...s, session_days: 1 }));
    await press(page, 'A week');
    await expect(panel(page).getByRole('alert')).toContainText('Someone else changed this');
    await press(page, 'Move');
    await panel(page).getByRole('textbox', { name: 'Public address' }).fill('https://new.example.com');
    await press(page, 'Try it and move');
    await expect(panel(page).getByText('Nothing is saved.')).toBeVisible();
    await expect(asked(page, 'Move to a new address?')).toHaveCount(0);
    expect((await saved(page)).session_days).toBe(1);
  });

  test('to the trusted proxies is not undone', async ({ page, standin, expectError }) => {
    expectError(409, '/api/settings/proxies');
    await open(page, '/proxies');
    await boardRead(page);
    await panel(page).getByRole('textbox', { name: 'Their addresses' }).fill('192.0.2.12');
    await panel(page).getByRole('combobox', { name: 'The header with the visitor’s address' }).selectOption('X-Forwarded-For');
    await theirs(page, standin, '/api/settings/proxies', (p) => ({ ...p, cidrs: ['192.0.2.11'], header: 'X-Real-IP' }));
    await press(page, 'Try it and save');
    await expect(panel(page).getByText('Someone else changed this')).toBeVisible();
    expect((await (await page.request.get('/api/settings/proxies')).json()).cidrs).toEqual(['192.0.2.11/32']);
  });
});

test('by a recovery link the trusted proxies are neither shown nor asked for', async ({ page }) => {
  await answering(page, '**/api/me', (me) => ({ ...me, recovery: true }));
  const reads = [];
  page.on('request', (r) => { if (r.url().endsWith('/api/settings/proxies')) reads.push(r.url()); });
  await open(page, '/proxies');
  await expect(panel(page).getByText('Archive checks people itself')).toBeVisible();
  await expect(panel(page).getByRole('button', { name: /proxies/i })).toHaveCount(0);
  await expect(panel(page).getByRole('heading', { name: 'Which proxies are yours?' })).toHaveCount(0);
  expect(reads).toEqual([]);
});

test('nothing stands in the panel until all of it has come', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/health', async (route) => { await held; await route.fallback(); });
  const asking = page.waitForRequest('**/api/health');
  await open(page);
  await asking;
  await expect(panel(page)).toBeVisible();
  await expect(panel(page).getByRole('switch')).toHaveCount(0);
  release();
  await expect(panel(page).getByText(/passkeys?$/).first()).toBeVisible();
  await expect(passkey(page)).toBeVisible();
});
