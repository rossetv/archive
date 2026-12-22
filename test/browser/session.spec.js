// Signing in, signing out, and a session or a server that goes away under an open page.
const { test, expect } = require('./support/fixtures');
const { account, signIn, endsSession, signOutFromMenu, ask, behindAGateway } = require('./support/session');
const { totp } = require('./support/totp');
const { addDocument } = require('./support/documents');

const reauth = (page) => page.locator('dialog.reauth');
const signInHeading = (page) => page.getByRole('heading', { name: 'Sign in', exact: true });

// Activity, with something half typed on it.
async function halfTyped(page) {
  // A first page still on its way as the session ends would be refused, and the browser logs that.
  await page.route('**/api/documents/*/thumb', (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>' }));
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  await page.evaluate(() => document.getElementById('page').append(Object.assign(document.createElement('input'), { id: 'probe' })));
  await page.locator('#probe').fill('half a note');
}

// A document with a note whose save has failed, so that leaving it would be questioned.
async function unsaved(page, standin, expectError) {
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  expectError(500, `/api/documents/${id}`);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('Not saved');
  await note.blur();
  await expect(page.getByText('Not saved', { exact: true }).last()).toBeVisible();
  const questions = [];
  page.on('dialog', (d) => { questions.push(d.type()); d.dismiss(); });
  return questions;
}

test('someone else signing in over an unsaved document is not asked to keep it', async ({ page, standin, expectError }) => {
  const questions = await unsaved(page, standin, expectError);
  await page.context().clearCookies();
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await signIn(reauth(page), standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  await expect(page.getByRole('textbox', { name: 'Note' })).toHaveCount(0);
  expect(questions).toEqual([]);
});

test('signing out from a document with an unsaved change asks nothing once signed out', async ({ page, standin, expectError }) => {
  const questions = await unsaved(page, standin, expectError);
  await endsSession(page);
  expectError(401, '/api/me');
  await signOutFromMenu(page);
  await expect(signInHeading(page)).toBeVisible();
  expect(questions).toEqual([]);
});

test('an ended session asks over the page, then sends what was refused again', async ({ page, standin, expectError, isMobile }) => {
  await halfTyped(page);
  await page.context().clearCookies();
  expectError(401, '/api/activity');
  expectError(401, '/api/activity');
  expectError(401, '/api/documents');
  await ask(page, '/api/activity');
  await ask(page, '/api/activity');
  await page.evaluate(() => window.appModule('api.js').then((m) => { m.api.upload('/api/documents', [new File(['not a pdf'], 'note.txt')]).then((r) => { window.reply = r; }); }));
  await expect(reauth(page)).toHaveCount(1);
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  if (isMobile) {
    await page.evaluate(() => history.back());
    await expect.poll(() => page.evaluate(() => Boolean(history.state?.lock))).toBe(true);
  }
  await signIn(reauth(page), standin, 'alex');
  await expect(reauth(page)).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => window.got)).toEqual(['ok', 'ok']);
  await expect.poll(() => page.evaluate(() => window.reply?.results?.length)).toBe(1);
  await expect(page.locator('#probe')).toHaveValue('half a note');
  await expect(page).toHaveURL(/#\/activity$/);
});

test('someone else signing in over the page gets a fresh one, with no leave question', async ({ page, standin, expectError }) => {
  await halfTyped(page);
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST' ? undefined : route.fallback()));
  await page.evaluate(() => window.appModule('upload.js').then((m) => { m.uploadFiles([new File(['%PDF'], 'mine.pdf')]); }));
  const questions = [];
  page.on('dialog', (d) => { questions.push(d.type()); d.dismiss(); });
  await page.context().clearCookies();
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await signIn(reauth(page), standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  await expect(page.locator('#probe')).toHaveCount(0);
  await expect(page.getByText('mine.pdf')).toHaveCount(0);
  expect(questions).toEqual([]);
});

test('leaving the question goes to sign-in, which comes back to the same page', async ({ page, standin, expectError }) => {
  await halfTyped(page);
  await page.context().clearCookies();
  expectError(401, '/api/activity');
  expectError(401, '/api/activity');
  await ask(page, '/api/activity');
  await reauth(page).getByRole('button', { name: 'Leave this page' }).click();
  await expect(signInHeading(page)).toBeVisible();
  await ask(page, '/api/activity');
  await expect.poll(() => page.evaluate(() => window.got?.length)).toBe(2);
  await expect(reauth(page)).toHaveCount(0);
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'alex');
  await expect(page).toHaveURL(/#\/activity$/);
});

test('an ended gateway session offers a reload', async ({ page, expectError }) => {
  await behindAGateway(page);
  await halfTyped(page);
  await page.route('**/api/trash', (route) => route.fulfill({ status: 401, body: 'expired' }));
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await expect(reauth(page).getByRole('button', { name: 'Reload' })).toBeVisible();
  await reauth(page).getByRole('button', { name: 'Not now' }).click();
  await expect(reauth(page)).toHaveCount(0);
  await expect(page.locator('#probe')).toHaveValue('half a note');
});

test('a session ended by switching the gateway on offers a reload, not buttons that cannot work', async ({ page, expectError }) => {
  await halfTyped(page);
  // The gateway has been switched on since this page asked who is signed in.
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { next: '/', mode: 'sso' } }));
  await page.route('**/api/trash', (route) => route.fulfill({ status: 401, json: { error: 'Sign in' } }));
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await expect(reauth(page).getByRole('button', { name: 'Reload' })).toBeVisible();
  await reauth(page).getByRole('button', { name: 'Not now' }).click();
  await expect(reauth(page)).toHaveCount(0);
  await expect(page.locator('#probe')).toHaveValue('half a note');
  await expect(page).toHaveURL(/#\/activity$/);
});

test('putting off setting up a way to sign in goes on to the page that was opened', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), needs_method: true } });
  });
  await page.goto('/#/trash');
  await expect(page).toHaveURL(/#\/setup$/);
  await page.getByRole('link', { name: 'Not now' }).click();
  await expect(page).toHaveURL(/#\/trash$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
});

test('a slow first load keeps one spinner until the screen is there', async ({ page }) => {
  let answerMe;
  let sendScreen;
  const me = new Promise((resolve) => { answerMe = resolve; });
  const screen = new Promise((resolve) => { sendScreen = resolve; });
  await page.route('**/api/me', async (route) => { await me; await route.continue(); });
  await page.route('**/js/library.js', async (route) => { await screen; await route.continue(); });
  await page.goto('/#/library', { waitUntil: 'commit' });
  await page.locator('.wait').evaluate((el) => { el.dataset.first = ''; });
  answerMe();
  // The title is set as the router takes over, with the screen's script still on its way.
  await expect(page).toHaveTitle('Library · Archive');
  await expect(page.locator('.wait')).toHaveCount(1);
  await expect(page.locator('.wait[data-first]')).toHaveCount(1);
  sendScreen();
  await expect(page.locator('.wait')).toHaveCount(0);
});

test('a server that is away at load says so and comes back by itself', async ({ page, expectError }) => {
  expectError(502, '/api/me');
  expectError(502, '/healthz');
  await page.route(/\/(api\/me|healthz)$/, (route) => route.fulfill({ status: 502, body: 'bad gateway' }));
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Can’t reach the archive' })).toBeVisible();
  await page.unrouteAll();
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible({ timeout: 10_000 });
});

test('signing out in Settings ends the session without asking to sign in again', async ({ page, standin, expectError }) => {
  // A session of this test's own, so that ending it for real harms no other.
  await page.context().clearCookies();
  expectError(401, '/api/me');
  expectError(401, '/api/me');
  await page.goto('/#/login/password');
  await signIn(page, standin, 'robin');
  await expect(account(page)).toBeVisible();
  await page.goto('/#/settings/account');
  await page.locator('.after').getByRole('button', { name: 'Sign out' }).click();
  await expect(signInHeading(page)).toBeVisible();
  await expect(reauth(page)).toHaveCount(0);
  expect((await page.request.get('/api/me')).status()).toBe(401);
});

test('signing out on someone else’s passkey link stays on the link, which then works', async ({ page, standin, expectError }) => {
  const { url } = await standin.control('/link', { kind: 'passkey', user: 'sam' });
  await endsSession(page);
  expectError(401, '/api/me');
  await page.goto(url);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await page.getByRole('button', { name: 'Set up a new authenticator code' }).click();
  await expect(page.getByRole('heading', { name: 'Add it to an authenticator app' })).toBeVisible();
  await expect(page).toHaveURL(url);
});

test('a code set up from a link long after signing in is followed by the password', async ({ page, standin, expectError }) => {
  await page.context().clearCookies();
  expectError(401, '/api/me');
  // Joined, then left before the passkey was made: no way to sign in again, and the session is now old.
  const invite = await standin.control('/link', { kind: 'invite', email: 'casey@example.com' });
  await page.goto(invite.url);
  await page.getByRole('button', { name: 'Create passkey' }).click();
  await expect(page.getByRole('heading', { name: 'Create your passkey' })).toBeVisible();
  await standin.control('/age', { user: 'casey' });
  const { url } = await standin.control('/link', { kind: 'passkey', user: 'casey' });
  await page.goto('about:blank');
  await page.goto(url);
  await page.getByRole('button', { name: 'Set up a new authenticator code' }).click();
  await page.getByLabel('Code', { exact: true }).fill(totp(await page.locator('.setup-key').innerText()));
  await page.getByRole('button', { name: 'Confirm' }).click();
  await expect(page.getByRole('heading', { name: 'Set up how you sign in' })).toBeVisible();
  await page.getByRole('radio', { name: /Password \+ 6-digit code/ }).click();
  await page.getByLabel('Password', { exact: true }).fill(standin.info.password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page).toHaveURL(/#\/library$/);
  expect(await (await page.request.get('/api/me')).json()).not.toHaveProperty('needs_method');
});

test('a failed sign-out stays signed in with one message, and can be tried again', async ({ page, expectError }) => {
  await page.goto('/#/library');
  await page.route('**/api/logout', (route) => route.fulfill({ status: 500, json: { error: 'no' } }));
  expectError(500, '/api/logout');
  expectError(500, '/api/logout');
  const message = page.locator('.toast:not(.leaving)', { hasText: 'Signing out failed' });
  await signOutFromMenu(page);
  await expect(message).toHaveCount(1);
  await signOutFromMenu(page);
  await expect(message).toHaveCount(1);
  await expect(page).toHaveURL(/#\/library$/);
  await expect(message.getByRole('button', { name: 'Dismiss' })).toBeVisible();

  // A session that is already over counts as signed out.
  await page.unroute('**/api/logout');
  await endsSession(page, 401);
  expectError(401, '/api/logout');
  expectError(401, '/api/me');
  await message.getByRole('button', { name: 'Try again' }).click();
  await expect(signInHeading(page)).toBeVisible();
  await expect(reauth(page)).toHaveCount(0);
});

test('signing out behind a gateway ends the gateway’s session too', async ({ page }) => {
  await behindAGateway(page);
  let ended = false;
  await page.route('**/api/logout', (route) => { ended = true; return route.fulfill({ status: 204 }); });
  await page.route('**/cdn-cgi/access/logout', (route) => route.fulfill({ contentType: 'text/html', body: '<h1>Gateway signed out</h1>' }));
  await page.goto('/#/library');
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
  expect(ended).toBe(true);
});

test('the page shown before a gateway sign-out is loaded again if Back brings it back', async ({ page }) => {
  await behindAGateway(page);
  await page.route('**/api/logout', (route) => route.fulfill({ status: 204 }));
  // Answering nothing keeps the page, as a browser's page cache would.
  let left = false;
  await page.route('**/cdn-cgi/access/logout', (route) => { left = true; return route.fulfill({ status: 204 }); });
  await page.goto('/#/library');
  await signOutFromMenu(page);
  await expect.poll(() => left).toBe(true);
  const again = page.waitForEvent('load');
  await page.evaluate(() => { setTimeout(() => dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))); });
  await again;
});

test('signing out from a phone’s menu reaches the gateway even when the first try comes to nothing', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await behindAGateway(page);
  await page.route('**/api/logout', (route) => route.fulfill({ status: 204 }));
  // Answering nothing leaves the page where it was, as a navigation the browser cancels does.
  let asked = 0;
  await page.route('**/cdn-cgi/access/logout', (route) => (asked++
    ? route.fulfill({ contentType: 'text/html', body: '<h1>Gateway signed out</h1>' })
    : route.fulfill({ status: 204 })));
  await page.goto('/#/library');
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
});

test('switching to the gateway in Settings makes signing out end its session too', async ({ page }) => {
  await page.route('**/cdn-cgi/access/logout', (route) => route.fulfill({ contentType: 'text/html', body: '<h1>Gateway signed out</h1>' }));
  await page.route('**/api/logout', (route) => route.fulfill({ status: 204 }));
  await page.goto('/#/settings/signin');
  await page.getByRole('radio', { name: /gateway/ }).click();
  await page.getByLabel('Team name').fill('house.cloudflareaccess.com');
  await page.getByLabel('Audience codes').fill('aud-web');
  // The stand-in has no gateway: the switch is accepted, and from then on the server says it is on.
  await page.route('**/api/settings/signin', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.fallback()));
  await behindAGateway(page);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('button', { name: 'Change it' }).click();
  await expect(page.getByText('Saved.').first()).toBeVisible();
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
});

test('signing in with a password goes where sign-in was asked from', async ({ page, standin, expectError }) => {
  await page.context().clearCookies();
  expectError(401, '/api/me');
  await page.goto('/#/login?next=%2F%23%2Ftrash');
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'sam');
  await expect(page).toHaveURL(/#\/trash$/);
});
