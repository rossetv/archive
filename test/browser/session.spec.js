// Signing in, signing out, and a session or a server that goes away under an open page.
const { test, expect } = require('./support/fixtures');
const { account, answerFirstPages, signIn, dropSession, endsSession, signOutFromMenu, ask, behindAGateway, boardRead } = require('./support/session');
const { totp } = require('./support/totp');
const { addDocument } = require('./support/documents');
const { openDetails, closeDetails } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const reauth = (page) => page.locator('dialog.reauth');
const signInHeading = (page) => page.getByRole('heading', { name: 'Sign in', exact: true });

test.beforeEach(({ page }) => answerFirstPages(page));

// Activity with no paper that needs a look, which would be read after the page, and something half typed on it.
async function halfTyped(page) {
  await page.route('**/api/activity', async (route) => {
    const response = await route.fetch();
    if (!response.ok()) return route.fulfill({ response });
    return route.fulfill({ response, json: { ...await response.json(), needs_look: [], needs_look_total: 0 } });
  });
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  await page.evaluate(() => document.getElementById('page').append(Object.assign(document.createElement('input'), { id: 'probe' })));
  await page.locator('#probe').fill('half a note');
}

// A document with a note whose save has failed, so that leaving it would be questioned.
async function unsaved(page, standin, expectError, answer = (d) => d.dismiss()) {
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  expectError(500, `/api/documents/${id}`);
  const note = page.getByRole('textbox', { name: 'Note' });
  await openDetails(page);
  await note.fill('Not saved');
  await note.blur();
  await expect(page.getByText('Not saved', { exact: true }).last()).toBeVisible();
  await closeDetails(page);
  const questions = [];
  page.on('dialog', (d) => { questions.push(d.type()); answer(d); });
  return questions;
}

test('someone else signing in over an unsaved document is not asked to keep it', async ({ page, standin, expectError }) => {
  const questions = await unsaved(page, standin, expectError);
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await signIn(reauth(page), standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  await expect(page.getByRole('textbox', { name: 'Note' })).toHaveCount(0);
  expect(questions).toEqual([]);
});

test('signing out from a document with an unsaved change asks once', async ({ page, standin, expectError }) => {
  const native = await unsaved(page, standin, expectError);
  await endsSession(page);
  expectError(401, '/api/me');
  await signOutFromMenu(page);
  await page.getByRole('dialog', { name: 'Leave without saving?' }).getByRole('button', { name: 'Leave' }).click();
  await expect(signInHeading(page)).toBeVisible();
  expect(native).toEqual([]);
});

test('the sign-in question over an unsaved document says what leaving would lose', async ({ page, standin, expectError }) => {
  await unsaved(page, standin, expectError);
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await expect(reauth(page)).toContainText('what you have not saved is lost');
});

test('with passkeys off, the sign-in question starts on the password, the email being filled in', async ({ page, expectError }) => {
  await halfTyped(page);
  await page.route('**/api/login/next', (route) => route.fulfill({ json: { next: '/', mode: 'own', passkeys: false, password_code: true } }));
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await expect(reauth(page).getByLabel('Password')).toBeFocused();
});

test('an ended session asks over the page, then sends what was refused again', async ({ page, standin, expectError, isMobile }) => {
  await halfTyped(page);
  await dropSession(page);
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
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await signIn(reauth(page), standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  await expect(page.locator('#probe')).toHaveCount(0);
  await expect(page.getByText('mine.pdf')).toHaveCount(0);
  expect(questions).toEqual([]);
});

test('leaving the question goes to sign-in, which forgets the last search and comes back to the same page', async ({ page, standin, expectError }) => {
  const stored = () => page.evaluate(() => ['archive-list', 'archive-place'].filter((k) => sessionStorage.getItem(k) !== null));
  await page.goto('/#/library?sort=newest');
  await expect(page.locator('.l-card').first()).toBeVisible();
  await halfTyped(page);
  expect(await stored()).toEqual(['archive-list', 'archive-place']);
  await dropSession(page);
  expectError(401, '/api/activity');
  expectError(401, '/api/activity');
  await ask(page, '/api/activity');
  await reauth(page).getByRole('button', { name: 'Leave this page' }).click();
  await expect(signInHeading(page)).toBeVisible();
  expect(await stored()).toEqual([]);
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
  await page.getByRole('dialog', { name: 'You' }).getByRole('button', { name: 'Sign out here' }).click();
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
  await page.getByLabel('Code', { exact: true }).fill(totp(await page.locator('.setup-key code').textContent()));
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

test('signing out does not wait for the browser to empty its cache', async ({ page }) => {
  await behindAGateway(page);
  await page.route('**/api/logout', (route) => route.fulfill({ status: 204 }));
  let asked = false;
  // Never answered, as Chrome holds the answer back while it searches a large cache.
  await page.route('**/api/logout/cache', () => { asked = true; });
  await page.route('**/cdn-cgi/access/logout', (route) => route.fulfill({ contentType: 'text/html', body: '<h1>Gateway signed out</h1>' }));
  await page.goto('/#/library');
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
  expect(asked).toBe(true);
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
  // The Library's code can arrive only now, with nobody signed in: it asks for nothing and does not throw.
  expect(await page.evaluate(async () => (await window.appModule('library/data.js')).load())).toBe(false);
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
  await page.goto('/#/settings/signin/gateway');
  await page.getByLabel('Team domain').fill('house.cloudflareaccess.com');
  await page.getByLabel('Web app AUD tag').fill('aud-web');
  // The stand-in has no gateway: the switch is accepted, and from then on the server says it is on.
  await page.route('**/api/settings/signin', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: { ...route.request().postDataJSON(), version: 'next' } }) : route.fallback()));
  await page.route('**/api/settings/signin/test', (route) => route.fulfill({ json: { ok: true, message: '' } }));
  await behindAGateway(page);
  await page.getByRole('button', { name: 'Check it and switch' }).click();
  await page.getByRole('button', { name: 'Change it' }).click();
  await expect(page.getByText('Your gateway lets people in now.').first()).toBeVisible();
  // Signing out from the menu would be heard by the panel first.
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await signOutFromMenu(page);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
});

test('the account menu stays open when a save draws the page again under it', async ({ page, isMobile }) => {
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/rules', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    await held;
    return route.fulfill({ json: {} });
  });
  await page.goto('/#/settings/rules');
  await page.getByRole('button', { name: /^Change line 3:/ }).click();
  await page.locator('.p-filing').getByRole('button', { name: 'Down', exact: true }).click();
  if (isMobile) await closePanel(page);
  await account(page).click();
  // A save also asks who is signed in, and draws the bar anew with the answer.
  await page.evaluate(() => { window.barDrawn = new Promise((done) => addEventListener('archive:me', () => done(), { once: true })); });
  answer();
  await page.evaluate(() => window.barDrawn);
  await expect(account(page)).toHaveAttribute('aria-expanded', 'true');
  await expect(page.getByRole('menuitem', { name: 'Sign out' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(account(page)).toBeFocused();
  // Who is signed in is asked again by whatever changes the count, and may be answered only now.
  await drawBarAgain(page);
  await expect(account(page)).toBeFocused();
});

const drawBarAgain = (page) => page.evaluate(() => new Promise((done) => {
  addEventListener('archive:me', () => done(), { once: true });
  dispatchEvent(new Event('archive:rules'));
}));

test('a button of the bar that is made anew keeps the keyboard', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s bar has no Upload button');
  await page.goto('/#/library');
  const upload = page.getByRole('button', { name: 'Upload', exact: true });
  await upload.focus();
  await drawBarAgain(page);
  await expect(upload).toBeFocused();
});

test('signing in with a password goes where sign-in was asked from', async ({ page, standin, expectError }) => {
  await page.context().clearCookies();
  expectError(401, '/api/me');
  await page.goto('/#/login?next=%2F%23%2Ftrash');
  await page.getByRole('link', { name: 'Use email and password' }).click();
  await signIn(page, standin, 'sam');
  await expect(page).toHaveURL(/#\/trash$/);
});

const invitedName = (page) => page.getByRole('textbox', { name: 'Their name' });

// A settings panel with something typed and not saved.
async function unsavedInvite(page) {
  await page.goto('/#/settings/users/invite');
  await invitedName(page).fill('Not saved yet');
  await boardRead(page);
}

const leaveQuestion = (page) => page.getByRole('group', { name: 'Leave without saving?' });
// By its title: an open line of the Filing panel has a Close of its own.
const closePanel = (page) => page.getByTitle('Close', { exact: true }).click();
// A panel fills a phone's screen, over the account menu: there it is closed first, and closing asks the question.
const startLeaving = (page, isMobile) => (isMobile ? closePanel(page) : signOutFromMenu(page));
async function leave(page, isMobile) {
  await leaveQuestion(page).getByRole('button', { name: 'Leave' }).click();
  if (isMobile) await signOutFromMenu(page);
}

test('signing out with unsaved settings asks first, and staying keeps the session and the changes', async ({ page, expectError, isMobile }) => {
  await endsSession(page);
  expectError(401, '/api/me');
  const sent = [];
  page.on('request', (r) => { if (r.url().endsWith('/api/logout')) sent.push(r.url()); });
  const native = [];
  page.on('dialog', (d) => { native.push(d.type()); d.dismiss(); });
  await unsavedInvite(page);
  await startLeaving(page, isMobile);
  await leaveQuestion(page).getByRole('button', { name: 'Keep editing' }).click();
  await expect(leaveQuestion(page)).toHaveCount(0);
  await expect(invitedName(page)).toHaveValue('Not saved yet');
  expect(sent).toEqual([]);
  await startLeaving(page, isMobile);
  await leave(page, isMobile);
  await expect(signInHeading(page)).toBeVisible();
  await expect(leaveQuestion(page)).toHaveCount(0);
  expect(native).toEqual([]);
});

test('behind a gateway, signing out with unsaved settings asks before ending either session', async ({ page, isMobile }) => {
  await behindAGateway(page);
  let ended = false;
  await page.route('**/api/logout', (route) => { ended = true; return route.fulfill({ status: 204 }); });
  await page.route('**/cdn-cgi/access/logout', (route) => route.fulfill({ contentType: 'text/html', body: '<h1>Gateway signed out</h1>' }));
  await unsavedInvite(page);
  await startLeaving(page, isMobile);
  await leaveQuestion(page).getByRole('button', { name: 'Keep editing' }).click();
  expect(ended).toBe(false);
  await startLeaving(page, isMobile);
  await leave(page, isMobile);
  await expect(page.getByRole('heading', { name: 'Gateway signed out' })).toBeVisible();
  expect(ended).toBe(true);
});

test('someone else signing in over unsaved settings never sees them, and is not asked about them', async ({ page, standin, expectError }) => {
  const native = [];
  page.on('dialog', (d) => { native.push(d.type()); d.dismiss(); });
  await unsavedInvite(page);
  await dropSession(page);
  expectError(401, '/api/trash');
  await ask(page, '/api/trash');
  await signIn(reauth(page), standin, 'sam');
  await expect(account(page)).toHaveAccessibleName(/Sam/);
  await expect(invitedName(page)).toHaveCount(0);
  await expect(leaveQuestion(page)).toHaveCount(0);
  expect(native).toEqual([]);
});

test.describe('leaving a page whose session has ended', () => {
  const lost = (page) => reauth(page).getByText('what you have not saved is lost');

  test('says nothing is lost when nothing would be', async ({ page, expectError }) => {
    await halfTyped(page);
    await dropSession(page);
    expectError(401, '/api/activity');
    await ask(page, '/api/activity');
    await expect(reauth(page).getByRole('button', { name: 'Leave this page' })).toBeVisible();
    await expect(lost(page)).toHaveCount(0);
    await expect(reauth(page)).not.toContainText('false');
  });

  const unsaved = {
    'a change on a settings page': async (page) => {
      await page.goto('/#/settings/signin/address');
      await page.getByLabel('Public address').fill('https://elsewhere.example.com');
      await boardRead(page);
    },
    'a name typed into an invitation': unsavedInvite,
    'a save waiting for the sign-in': async (page) => {
      await halfTyped(page);
      await dropSession(page);
      await page.evaluate(() => { window.appModule('api.js').then((m) => m.api.patch('/api/documents/1', { note: 'x' }).catch(() => {})); });
    },
  };
  for (const [name, type] of Object.entries(unsaved)) {
    test(`says so for ${name}`, async ({ page, expectError }) => {
      await type(page);
      if (name === 'a save waiting for the sign-in') expectError(401, '/api/documents/1');
      else {
        await dropSession(page);
        expectError(401, '/api/activity');
        await ask(page, '/api/activity');
      }
      await expect(lost(page)).toBeVisible();
    });
  }
});
