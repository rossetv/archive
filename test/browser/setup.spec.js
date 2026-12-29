const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');
const { totp } = require('./support/totp');
const { startStandin, startFromNothing } = require('./support/standin');
const { newPDF } = require('./support/documents');
const { readsAnswered } = require('./support/reads');
const { behindAGateway, signOutFromMenu } = require('./support/session');

test.use({ standinFlags: ['-empty'], ownStandin: true, user: null });
test.describe.configure({ mode: 'parallel' });

test('the setup link creates the first admin through the code step', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await noSidewaysScroll(page);
  await page.getByRole('button', { name: 'Continue' }).click();

  await confirmCode(page);
  await expect(page.getByText('Step 3 of 6')).toBeVisible();
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await expect(page.getByText('Step 5 of 6')).toBeVisible();
  for (const name of ['Sender', 'Type', 'People', 'Tags', 'Note']) await expect(tick(page, name)).toBeChecked();
  for (const name of ['Account', 'Amount', 'Due', 'Expires', 'About', 'Number']) await expect(tick(page, name)).not.toBeChecked();
  for (const name of ['Account', 'Amount', 'Due']) await tick(page, name).click();
  await noSidewaysScroll(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('heading', { name: 'Archive is ready' })).toBeVisible();
  await expect(page.locator('.stepper i.done')).toHaveCount(6);
  expect(await turnedOn(page)).toEqual(['sender', 'type', 'person', 'tag', 'note', 'account', 'amount', 'due']);
  await page.getByRole('link', { name: 'Open the library' }).click();
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
});

const tick = (page, name) => page.getByRole('checkbox', { name: new RegExp(`^${name}`) });
const turnedOn = (page) => page.evaluate(() => fetch('/api/attributes').then((r) => r.json()).then((a) => a.attributes.filter((x) => x.on).map((x) => x.builtin)));
const filling = (page) => page.getByRole('heading', { name: 'What should the AI fill in?' });
const finishPicks = (page) => page.getByRole('button', { name: 'Continue' }).click();

test('a failed save says so and loses no tick, a reload comes back, and none ticked is allowed', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(500, '/api/attributes/setup');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await expect(filling(page)).toBeFocused();
  await page.reload();
  await expect(filling(page)).toBeVisible();

  await page.route('**/api/attributes/setup', (route) => route.fulfill({ status: 500, json: { error: 'It could not be saved.' } }), { times: 1 });
  await tick(page, 'Account').click();
  await tick(page, 'Sender').click();
  await finishPicks(page);
  await expect(page.getByRole('alert')).toHaveText('It could not be saved.');
  await expect(tick(page, 'Account')).toBeChecked();
  await expect(tick(page, 'Sender')).not.toBeChecked();

  for (const name of ['Type', 'People', 'Tags', 'Note', 'Account']) await tick(page, name).click();
  await expect(page.getByRole('checkbox', { checked: true })).toHaveCount(0);
  await finishPicks(page);
  await expect(page.getByRole('heading', { name: 'Archive is ready' })).toBeVisible();
  expect(await turnedOn(page)).toEqual([]);
});

test('each new step of setup takes the focus', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  const heading = (name) => page.getByRole('heading', { name });
  await page.goto(standin.info.setup_link);
  await expect(heading('Set up Archive')).toBeFocused();
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await confirmCode(page);
  await expect(heading('How will everyone sign in?')).toBeFocused();
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await expect(heading('What should the AI fill in?')).toBeFocused();
  await finishPicks(page);
  await expect(heading('Archive is ready')).toBeFocused();
  // A notice, which has nothing to fill in.
  await page.context().clearCookies();
  expectError(401, '/api/me');
  await page.goto('about:blank');
  await page.goto(standin.info.setup_link);
  await expect(heading('This link has expired or was already used')).toBeFocused();
});

// Start to the code step with a password, as far as the first admin's account.
async function createAdmin(page, standin) {
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('heading', { name: 'Set up your code' })).toBeVisible();
}

// The key as the page shows it; on a phone it is folded away under the link that opens the app.
async function setupKey(page) {
  const elsewhere = page.getByText('The app is on another device');
  await expect(page.locator('.setup-key')).toHaveCount(1);
  if (await elsewhere.isVisible()) await elsewhere.click();
  return page.locator('.setup-key code').innerText();
}

// The sixth digit sends the form.
async function confirmCode(page, spaced) {
  const code = totp(await setupKey(page));
  await page.getByLabel('Code', { exact: true }).fill(spaced ? `${code.slice(0, 3)} ${code.slice(3)}` : code);
}

test('reloading in the middle of setup comes back to the same step', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Set up how you sign in' })).toBeVisible();
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  // A code pasted with a space in it.
  await confirmCode(page, true);
  await expect(page.getByText('Step 3 of 6')).toBeVisible();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByText('Step 4 of 6')).toBeVisible();
  await page.reload();
  await expect(page.getByText('Step 4 of 6')).toBeVisible();
});

test('going back keeps what was typed, and a temporary address is asked about first', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Back' }).click();
  await page.getByRole('button', { name: 'Start' }).click();
  await expect(page.getByLabel('Name', { exact: true })).toHaveValue('Alex');
  await expect(page.getByLabel('Email')).toHaveValue('alex@example.com');
  await expect(page.getByLabel('Password', { exact: true })).toHaveValue(standin.info.password);
  // The stand-in's own address is localhost, which will not last.
  await page.getByRole('radio', { name: /A passkey/ }).click();
  await page.getByRole('button', { name: 'Create passkey' }).click();
  await page.getByRole('button', { name: 'Change it' }).click();
  await expect(page.getByLabel('Public address')).toBeFocused();
  await expect(page.locator('.setup-key')).toHaveCount(0);
});

test('a refused AI key is not kept, and the last step lists what is left', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(400, '/api/settings/ai');
  expectError(400, '/api/settings/ai');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();

  const stored = () => page.evaluate(() => fetch('/api/settings/ai').then((r) => r.json()).then((a) => [a.anthropic_key.set, a.openai_key.set]));
  const key = page.getByLabel('API key');
  await key.fill('bad-key');
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(page.locator('#app').getByRole('status')).not.toBeEmpty();
  await expect.poll(stored).toEqual([false, false]);
  await standin.control('/ai', { mode: 'error500' });
  await key.fill('made-up-key');
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(page.locator('#app').getByRole('status')).toContainText('was not saved');
  await expect.poll(stored).toEqual([false, false]);
  await standin.control('/ai', { mode: 'ok' });
  await key.fill('made-up-key');
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(page.getByRole('button', { name: 'Continue' })).toBeVisible();
  // Another provider has not been tested.
  await page.getByRole('button', { name: 'OpenAI' }).click();
  await expect(page.getByRole('button', { name: 'Save and test' })).toBeVisible();
  await expect(page.locator('#app').getByRole('status')).toBeEmpty();
  // A typo over a good key leaves the good one saved.
  await page.getByRole('button', { name: 'Anthropic' }).click();
  await key.fill('bad-key');
  await page.getByRole('button', { name: 'Save and test' }).click();
  await expect(page.locator('#app').getByRole('status')).toContainText('unchanged');
  await expect.poll(stored).toEqual([true, false]);
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await finishPicks(page);

  await expect(page.getByRole('link', { name: 'Add an AI key' })).toHaveCount(0);
  await expect(page.getByRole('link', { name: /email inbox/ })).toHaveAttribute('href', '#/settings/email');
  await expect(page.getByRole('link', { name: 'Connect Claude' })).toHaveAttribute('href', '#/settings/claude');
  await expect(page.getByRole('link', { name: /Invite/ })).toHaveAttribute('href', '#/settings/users');
});

test('a passkey for another address is made there, or a password is set for now', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  const address = 'https://documents-of-everyone-in-this-house.archive.home.example.com';
  await page.getByLabel('Public address').fill(address);
  await page.getByRole('button', { name: 'Create passkey' }).click();
  await expect(page.getByRole('alert')).toContainText(address);
  await noSidewaysScroll(page);
  await page.getByRole('button', { name: 'Use a password' }).click();
  await expect(page.getByLabel('Password', { exact: true })).toBeFocused();
  await page.keyboard.type(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Choose another way' }).click();
  await expect(securing(page)).toBeVisible();
  await expect(page.getByText(`only works at ${address}`)).toBeVisible();
  await expect(page.getByRole('radio', { name: /A passkey/ })).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('the used setup link, opened again by its admin, shows what is left to do', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await finishPicks(page);
  await page.getByRole('link', { name: 'Add an AI key' }).click();
  await expect(page.getByRole('dialog', { name: 'AI', exact: true })).toBeVisible();
  await page.goBack();
  await expect(page.getByRole('heading', { name: 'Archive is ready' })).toBeVisible();
  await expect(page.getByRole('link', { name: /^Done:/ })).toHaveCount(0);
  await page.evaluate(async () => {
    const image = await new Promise((resolve) => Object.assign(document.createElement('canvas'), { width: 40, height: 40 }).toBlob(resolve));
    await (await window.appModule('api.js')).api.upload('/api/documents', [new File([image], 'first.png', { type: 'image/png' })]);
  });
  await page.goto('about:blank');
  await page.goto(standin.info.setup_link);
  await expect(page.getByRole('link', { name: 'Done: Upload or photograph your first document' })).toBeVisible();
});

test('on plain http from another machine the link is left unused and the way there is shown', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.addInitScript(() => Object.defineProperty(window, 'isSecureContext', { get: () => false }));
  await page.goto(standin.info.setup_link);
  await expect(page.getByRole('heading', { name: 'Open Archive over HTTPS' })).toBeVisible();
  await expect(page.getByText(/^ssh -L 8080:localhost:/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start' })).toHaveCount(0);
});

// Chrome keeps a Secure cookie over plain http on the machine itself; WebKit does not.
test('on plain http on this machine the link is used only where the browser keeps the sign-in', async ({ page, standin, browserName, expectError }) => {
  expectError(401, '/api/me');
  const link = new URL(standin.info.setup_link);
  await page.goto(`http://${link.hostname}:${link.port - 1}/${link.hash}`);
  const start = page.getByRole('button', { name: 'Start' });
  if (browserName !== 'webkit') {
    await expect(start).toBeVisible();
    expect((await page.context().cookies()).map((c) => c.name)).not.toContain('__Host-archive-probe');
    return;
  }
  await expect(page.getByRole('heading', { name: 'Open Archive over HTTPS' })).toBeVisible();
  await expect(page.getByText(/Chrome or Firefox/)).toBeVisible();
  await expect(start).toHaveCount(0);
  // Unused: the same link still sets up over https.
  expectError(401, '/api/me');
  await page.goto('about:blank');
  await page.goto(standin.info.setup_link);
  await expect(start).toBeVisible();
});

test('a slow answer keeps the button that asked for it busy', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  const held = [];
  const hold = (path) => page.route(path, (route) => { held.push(route); });
  await hold('**/api/settings/ai');
  const next = page.getByRole('button', { name: 'Continue' });
  await next.click();
  await expect.poll(() => held.length).toBe(1);
  await expect(next).toHaveAttribute('aria-disabled', 'true');
  await held.pop().continue();
  await page.unroute('**/api/settings/ai');

  await hold('**/api/attributes');
  const skip = page.getByRole('button', { name: 'Skip for now' });
  await skip.click();
  await expect.poll(() => held.length).toBe(1);
  await expect(skip).toHaveAttribute('data-waiting', '');
  await skip.click({ force: true });
  await held.pop().continue();
  await expect(filling(page)).toBeVisible();
  expect(held).toHaveLength(0);
});

test('a household with documents filed is not asked what to fill in', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.route('**/api/attributes', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), filed: 1 } });
  });
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await expect(page.getByRole('heading', { name: 'Archive is ready' })).toBeVisible();
});

// An Archive that has people in it already, where the rest of the file starts from an empty one.
const seeded = test.extend({
  standin: async ({}, use) => {
    const standin = await startStandin(['-docs', '0']);
    await use(standin);
    await standin.stop();
  },
});

seeded.describe('links for someone who has an account already', () => {
  seeded('an invite opened by someone else says so first', async ({ page, standin, context, expectError }) => {
    expectError(401, '/api/me');
    await context.addCookies([{ name: '__Host-archive', value: standin.info.alex.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    const { url } = await standin.control('/link', { kind: 'invite', email: 'robin.new@example.com' });
    await page.goto(url);
    await expect(page.getByRole('heading', { name: 'This invite is for robin.new@example.com' })).toBeVisible();
    await page.getByRole('button', { name: 'Sign out' }).click();
    await expect(page.getByRole('heading', { name: /^Welcome/ })).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(0);
  });

  seeded('the list of what is left ticks what has been done', async ({ page, standin, context }) => {
    await context.addCookies([{ name: '__Host-archive', value: standin.info.alex.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    const card = (key, state, summary) => ({ key, title: key, state, summary, link: `#/settings/${key}` });
    let health = { parts: [card('email', 'bad', 'Email inbox can’t connect'), card('claude', 'info', 'Nobody has connected yet'), card('users', 'info', '1 person')], todo: [{ key: 'claude', text: 'Connect Claude', link: '#/settings/claude' }] };
    await page.route('**/api/health', (route) => route.fulfill({ json: health }));
    await page.goto('/#/setup/an-old-link');
    await expect(page.getByRole('heading', { name: 'Archive is ready' })).toBeVisible();
    for (const row of [/email inbox/, /Connect Claude/, /Invite the rest/]) await expect(page.getByRole('link', { name: row })).not.toHaveAccessibleName(/^Done:/);
    health = { parts: [card('email', 'ok', 'Connected'), card('claude', 'ok', 'Connected for Alex'), card('users', 'info', '1 person, 1 invite waiting')] };
    await page.reload();
    for (const row of [/email inbox/, /Connect Claude/, /Invite the rest/]) await expect(page.getByRole('link', { name: row })).toHaveAccessibleName(/^Done:/);
  });

  seeded('a recovery link lets the person set a new password', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    const { url } = await standin.control('/link', { kind: 'passkey', user: 'sam' });
    await page.goto(url);
    await page.getByRole('button', { name: 'Set a new password' }).click();
    await page.getByLabel('Password', { exact: true }).fill('a new made-up passphrase');
    await page.getByRole('button', { name: 'Save password' }).click();
    await expect(page.getByRole('heading', { name: 'Password saved' })).toBeVisible();
    await page.getByRole('button', { name: 'I still have my code' }).click();
    await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
    await expect(page.getByRole('dialog', { name: 'You' }).getByText('Sign out, then sign in to see your documents.')).toBeVisible();
  });

  seeded('a new code alone from a recovery link is not called being set', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    const { url } = await standin.control('/link', { kind: 'passkey', user: 'sam' });
    await page.goto(url);
    await page.getByRole('button', { name: 'Set up a new authenticator code' }).click();
    await confirmCode(page);
    await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
    await expect(page.getByText('Once you have added a way to sign in')).toBeVisible();
    await expect(page.getByText('You can sign in again')).toBeHidden();
  });

  seeded('the recover command’s link lands on the account, where passkeys are', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    const { url } = await standin.control('/link', { kind: 'recovery' });
    await page.goto(url);
    await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
  });
});

const gateway = test.extend({
  standin: async ({}, use) => {
    const standin = await startStandin(['-mode', 'access', '-docs', '0']);
    await use(standin);
    await standin.stop();
  },
});

gateway('an invite behind a gateway is joined, and the gateway does the signing in', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  const { url } = await standin.control('/link', { kind: 'invite', email: 'casey@example.com' });
  await page.goto(url);
  await page.getByRole('button', { name: 'Join' }).click();
  // This browser has passed no gateway, so the page loaded after joining says to go through it.
  await expect(page.getByRole('heading', { name: 'Couldn’t check your sign-in' })).toBeVisible();
  await page.goto(url);
  await expect(page.getByRole('heading', { name: 'This invite has expired or was already used' })).toBeVisible();
});

seeded('the approval page lets another person sign in and approve the same request', async ({ page, standin, context, expectError }) => {
  expectError(401, '/api/me');
  await context.addCookies([{ name: '__Host-archive', value: standin.info.alex.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
  const client = await page.request.post('/oauth/register', { data: { client_name: 'Claude', redirect_uris: ['https://claude.ai/api/mcp/auth_callback'] } });
  const { client_id: id } = await client.json();
  const query = new URLSearchParams({ client_id: id, redirect_uri: 'https://claude.ai/api/mcp/auth_callback', response_type: 'code', code_challenge: 'a'.repeat(43), code_challenge_method: 'S256', state: 'xyz' });
  await page.goto(`/oauth/authorize?${query}`);
  await expect(page.getByText(`(${standin.info.alex.email})`)).toBeVisible();
  await noSidewaysScroll(page);
  const emptied = page.waitForRequest('**/api/logout/cache');
  await page.getByRole('button', { name: 'Sign out and use another account' }).click();
  await emptied;
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await page.getByLabel('Email').fill(standin.info.sam.email);
  await page.getByLabel('Password', { exact: true }).fill(standin.info.sam.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  const { code } = await standin.control('/totp', { user: 'sam' });
  await page.getByLabel('Code', { exact: true }).fill(code);
  await expect(page.getByText(`(${standin.info.sam.email})`)).toBeVisible();
  await expect(page.locator('input[name=state]')).toHaveValue('xyz');
});

seeded('a used invite opened by someone signed in goes to the library', async ({ page, standin, context }) => {
  await context.addCookies([{ name: '__Host-archive', value: standin.info.alex.session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
  await page.goto(standin.info.links.invite_spent);
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('.toasts').getByText('You’re signed in. That invite was already used or has expired.')).toBeVisible();
});

test('sign-in leads someone with no way to sign in again back to the unfinished step', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await page.goto(`${standin.url}/#/login`);
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await confirmCode(page);
  await expect(page.getByText('Step 3 of 6')).toBeVisible();
});

const securing = (page) => page.getByRole('heading', { name: 'Set up how you sign in' });
const storedStep = (page) => page.evaluate(() => localStorage.getItem('archive-setup'));

test('someone with no way to sign in is taken to set one up from any page, and can put it off', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(403, '/api/password');
  await createAdmin(page, standin);
  await page.goto(`${standin.url}/#/library`);
  // WebKit logs an error for a page left while its scripts load.
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
  await page.reload();
  await expect(securing(page)).toBeVisible();
  // As the server answers once the hour has passed.
  await page.route('**/api/password', (route) => route.fulfill({ status: 403, json: { error: 'sign in again' } }));
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('alert')).toContainText('archive recover');
  await expect(page.getByRole('button', { name: 'Continue' })).toBeFocused();
  await page.getByRole('link', { name: 'Not now' }).click();
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
});

test('the recover command’s link takes someone with no way to sign in to set one up', async ({ page, standin, context, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await context.clearCookies();
  const { url } = await standin.control('/link', { kind: 'recovery' });
  await page.goto('about:blank');
  await page.goto(url);
  await expect(securing(page)).toBeVisible();
});

test('a sign-in cut short on the way to set-up still ends where it was asked from', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await page.goto(`${standin.url}/#/login?next=%2F%23%2Ftrash`);
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await confirmCode(page);
  await expect(page).toHaveURL(/#\/trash$/);
});

test('leaving the last setup step forgets how far setup got', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await finishPicks(page);
  await page.getByRole('link', { name: 'Open the library' }).click();
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
  expect(await storedStep(page)).toBeFalsy();
});

test('choosing the gateway in setup makes signing out end its session too', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  await expect(page.getByText('Step 3 of 6')).toBeVisible();
  // The stand-in has no gateway: the switch is accepted, and from then on the server says it is on.
  await page.route('**/api/settings/signin', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.fallback()));
  await behindAGateway(page);
  await page.route('**/cdn-cgi/access/logout', (route) => route.fulfill({ contentType: 'text/html', body: '<h1>Gateway signed out</h1>' }));
  await page.getByRole('radio', { name: /gateway/ }).click();
  await page.getByLabel('Team domain').fill('house.cloudflareaccess.com');
  await page.getByLabel('Web app AUD tag').fill('aud-web');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await finishPicks(page);
  await page.getByRole('link', { name: 'Open the library' }).click();
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();
  // What the desk asks for is answered before the session ends.
  await readsAnswered(page);
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
});

seeded('an invite offers only the ways to sign in that are on', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.context().clearCookies();
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { next: '/', mode: 'own', passkeys: true, password_code: false } }));
  const { url } = await standin.control('/link', { kind: 'invite', email: 'casey@example.com' });
  await page.goto(url);
  await expect(page.getByRole('button', { name: 'Create passkey' })).toBeVisible();
  await expect(page.getByRole('radio')).toHaveCount(0);
  await expect(page.getByLabel('Password', { exact: true })).toBeHidden();
});

seeded('a new code from a recovery link does not leave someone without a password', async ({ page, standin, context, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  await context.clearCookies();
  const invite = await standin.control('/link', { kind: 'invite', email: 'casey@example.com' });
  await page.goto(invite.url);
  await page.getByRole('button', { name: 'Create passkey' }).click();
  await expect(page.getByRole('heading', { name: 'Create your passkey' })).toBeVisible();
  await context.clearCookies();
  const { url } = await standin.control('/link', { kind: 'passkey', user: 'casey' });
  await page.goto('about:blank');
  await page.goto(url);
  await page.getByRole('button', { name: 'Set up a new authenticator code' }).click();
  await confirmCode(page);
  await expect(securing(page)).toBeVisible();
  // With the code made, the password is all that is left to set.
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('dialog', { name: 'You' })).toBeVisible();
});

seeded('a person with only a passkey who sets a password goes on to set up the code', async ({ page, standin, context, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  await context.clearCookies();
  await context.credentials.install();
  const invite = await standin.control('/link', { kind: 'invite', email: 'casey@example.com' });
  await page.goto(invite.url);
  await page.getByRole('button', { name: 'Create passkey' }).click();
  await page.getByRole('button', { name: 'Create passkey' }).click();
  await expect(page).toHaveURL(/#\/library$/);
  await page.goto('about:blank');
  await context.clearCookies();
  const { url } = await standin.control('/link', { kind: 'passkey', user: 'casey' });
  await page.goto(url);
  await page.getByRole('button', { name: 'Set a new password' }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Save password' }).click();
  await expect(page.getByRole('heading', { name: 'Set up your code' })).toBeVisible();
});

test('a step changes around the stepper, which stays and fills', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(standin.info.setup_link);
  const stepper = page.locator('.stepper');
  await stepper.evaluate((el) => { el.dataset.same = 'yes'; });
  await page.getByRole('button', { name: 'Start' }).click();
  await expect(stepper).toHaveAttribute('data-same', 'yes');
  await expect(stepper.locator('i.done')).toHaveCount(2);
  const animation = (what) => page.locator(what).evaluate((el) => getComputedStyle(el).animationName);
  expect(await animation('.entry-form')).toBe('fade-in, rise-in');
  expect(await animation('.stepper')).toBe('none');
});

test('the password can be shown, and the rule counts down to a tick', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  const password = page.getByLabel('Password', { exact: true });
  const rule = page.locator('#password-rule');
  await expect(rule).toHaveText('At least 12 characters');
  await password.fill('eight-ch');
  await expect(rule).toHaveText('4 more characters');
  await password.fill('eleven-char');
  await expect(rule).toHaveText('1 more character');
  await password.fill('twelve-chars');
  await expect(rule).toHaveText('At least 12 characters');
  await expect(rule.locator('svg')).toBeVisible();
  await page.getByRole('button', { name: 'Show the password' }).click();
  await expect(password).toHaveAttribute('type', 'text');
  await page.getByRole('button', { name: 'Hide the password' }).click();
  await expect(password).toHaveAttribute('type', 'password');
});

test('the setup key is copied whole', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.addInitScript(() => Object.defineProperty(navigator, 'clipboard', { value: { writeText: async (text) => { window.copied = text; } } }));
  await createAdmin(page, standin);
  const key = await setupKey(page);
  await page.getByRole('button', { name: 'Copy' }).click();
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: 'Copied' })).toHaveCount(1);
  expect(await page.evaluate(() => window.copied)).toBe(key.replaceAll(' ', ''));
});

test('a slow test of the key keeps the button lit, in place and pressed only once', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  let tests = 0;
  let answer;
  await page.route('**/api/settings/ai/test', (route) => {
    tests++;
    answer = () => route.fulfill({ json: { ok: false, message: 'No.' } });
  });
  await page.getByLabel('API key').fill('made-up-key');
  const save = page.getByRole('button', { name: 'Save and test' });
  const { width } = await save.boundingBox();
  await save.press('Enter');
  await expect(save).toHaveAttribute('data-waiting', '');
  await expect(save).toHaveAttribute('aria-disabled', 'true');
  await expect(save).toBeFocused();
  await expect(save).toHaveCSS('opacity', '1');
  expect((await save.boundingBox()).width).toBeGreaterThanOrEqual(width);
  await save.press('Enter');
  await save.click({ force: true });
  // The page may not have asked yet.
  await expect.poll(() => tests).toBeGreaterThan(0);
  answer();
  await expect(save).not.toHaveAttribute('aria-disabled');
  expect(tests).toBe(1);
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 640 }, hasTouch: true, isMobile: true });

  test('the app is opened first, the code to scan is folded away and the main button is tall', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await createAdmin(page, standin);
    const open = page.getByRole('link', { name: 'Open in authenticator app' });
    const qr = page.getByRole('img', { name: 'QR code for your authenticator app' });
    await expect(open).toBeVisible();
    await expect(qr).toBeHidden();
    await expect(page.getByRole('heading', { name: 'Set up your code' })).toBeFocused();
    expect((await page.getByRole('button', { name: 'Confirm' }).boundingBox()).height).toBe(48);
    await page.getByText('The app is on another device').click();
    await expect(qr).toBeVisible();
  });

  test('a new step starts at the top, and a tap leaves no button lit', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await createAdmin(page, standin);
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    await confirmCode(page);
    await expect(page.getByRole('heading', { name: 'How will everyone sign in?' })).toBeFocused();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    const next = page.getByRole('button', { name: 'Continue' });
    const rest = await next.evaluate((el) => getComputedStyle(el).backgroundColor);
    await next.hover();
    await page.waitForTimeout(300);
    expect(await next.evaluate((el) => getComputedStyle(el).backgroundColor)).toBe(rest);
  });
});

test('the question about a temporary address is brought into view, and a refusal marks the field', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(400, '/api/setup');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example');
  // As a person at the keyboard has it: the button at the foot of the screen, where the question then opens.
  const create = page.getByRole('button', { name: 'Create passkey' });
  await create.focus();
  await create.evaluate((el) => el.scrollIntoView({ block: 'end' }));
  await create.press('Enter');
  const anyway = page.getByRole('button', { name: 'Use it anyway' });
  await expect(anyway).toBeFocused();
  await expect(page.locator('.address-ask')).toBeInViewport({ ratio: 0.99 });
  await anyway.click();
  await expect(page.getByRole('alert')).toContainText('Check the email');
  await expect(page.getByLabel('Email')).toBeFocused();
  await expect(page.getByLabel('Email')).toHaveAttribute('aria-invalid', 'true');
  await page.getByLabel('Email').press('a');
  await expect(page.getByLabel('Email')).not.toHaveAttribute('aria-invalid');
});

test('arrow keys choose between the round choices', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  const passkey = page.getByRole('radio', { name: /A passkey/ });
  const password = page.getByRole('radio', { name: /Password \+ 6-digit code/ });
  await passkey.focus();
  await passkey.press('ArrowDown');
  await expect(password).toBeFocused();
  await expect(password).toHaveAttribute('aria-checked', 'true');
  await expect(page.getByLabel('Password', { exact: true })).toBeVisible();
  // Only the chosen one is in the tab order.
  await expect(passkey).toHaveAttribute('tabindex', '-1');
  await password.press('ArrowDown');
  await expect(passkey).toBeFocused();
  await expect(passkey).toHaveAttribute('aria-checked', 'true');
});

test('a lost answer on the first admin says the account may be ready and how to get in', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(0, `${new URL(standin.url).origin}/api/setup`);
  expectError(409, '/api/setup');
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  const go = page.getByRole('button', { name: 'Continue' });
  await page.route('**/api/setup', (route) => route.abort(), { times: 1 });
  await go.click();
  await expect(page.getByRole('alert')).toContainText('account may be ready');
  await page.route('**/api/setup', (route) => route.fulfill({ status: 409, json: { error: 'setup is already done' } }));
  await go.click();
  // The command comes right after the words that ask for it to be run.
  await expect(page.getByRole('alert')).toContainText(/account may be ready\. Go to sign-in\. If you can’t sign in, run this on the server:\s*docker exec archive \/archive recover/);
});

test('a code whose answer was lost is not marked as wrong', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(0, `${new URL(standin.url).origin}/api/totp/confirm`);
  await createAdmin(page, standin);
  await page.route('**/api/totp/confirm', (route) => route.abort());
  await confirmCode(page);
  await expect(page.getByRole('alert')).toBeVisible();
  await expect(page.getByLabel('Code', { exact: true })).not.toHaveAttribute('aria-invalid');
});

test('reloading after a lost answer on the first admin still says how to get in', async ({ page, context, standin, expectError }) => {
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  expectError(0, `${new URL(standin.url).origin}/api/setup`);
  await page.goto(standin.info.setup_link);
  await page.getByRole('button', { name: 'Start' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex');
  await page.getByLabel('Email').fill('alex@example.com');
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  // The admin is made, and the answer never arrives.
  await page.route('**/api/setup', async (route) => {
    // Sent on by the test, the request loses the header by which the browser vouches for it.
    const made = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } });
    expect(made.status()).toBeLessThan(300);
    await route.abort();
  });
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('alert')).toContainText('account may be ready');
  // Nor, then, did its cookie.
  await context.clearCookies();
  await page.reload();
  await expect(page.getByRole('heading', { name: 'This link has expired or was already used' })).toBeVisible();
  await expect(page.getByText('archive recover')).toBeVisible();
});

const firstStart = test.extend({
  standin: async ({}, use) => {
    const standin = await startFromNothing(['-empty']);
    await use(standin);
    await standin.stop();
  },
});

// Started from nothing, not from a copy: what an Archive gets wrong before its first restart shows only here.
firstStart('a new Archive takes its first admin and first document before any restart', async ({ page, standin, expectError }) => {
  expectError(401, '/api/me');
  await createAdmin(page, standin);
  await confirmCode(page);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Skip for now' }).click();
  await finishPicks(page);
  await page.getByRole('link', { name: 'Open the library' }).click();
  await expect(page.getByRole('heading', { name: 'Your archive is empty' })).toBeVisible();

  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: /^(Upload|Add)$/ }).first().click();
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/documents'),
    (await chooser).setFiles(newPDF(standin)),
  ]);
  const [{ document_id: id }] = (await response.json()).results;
  await expect(page.locator(`.l-card[data-id="${id}"]`).first()).toBeVisible();
});
