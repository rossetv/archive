// The desk kept up to date, and what it says when something is wrong.
const { test, expect } = require('./support/fixtures');
const { newPDF } = require('./support/documents');
const { SOON } = require('./support/helpers');

const doc = (id, more) => ({ id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'needs', pages: 1, added_at: '2026-01-05T12:00:00Z', ...more });
const undated = (id, more) => doc(id, { fix: 'date', reason: 'No date was found', cause: 'no_date', ...more });
const reading = (id) => doc(id, { title: '', status: 'processing', step: 1, via: { how: 'upload', by: 'Robin' } });
const letter = (id) => ({ id, from: 'sam@example.net', subject: `Letter ${id}`, files: 1, received_at: '2026-03-04T12:00:00Z', reason: 'unknown', can_allow: true });
const mailDown = { key: 'mail', state: 'bad', summary: 'Email inbox can’t connect', explain: 'The server did not answer.' };
const keyRefused = { key: 'ai_anthropic', state: 'bad', summary: 'The Anthropic key isn’t working', explain: 'Anthropic refused the key.' };
// The same part as /api/me names it.
const meMailDown = { key: 'email', title: 'Email', state: 'bad', summary: mailDown.summary };

async function meWarns(page, warnings) {
  const me = { asked: 0 };
  await page.route('**/api/me', async (route) => {
    me.asked++;
    const answer = await (await route.fetch()).json();
    await route.fulfill({ json: { ...answer, warnings } });
  });
  return me;
}

const lately = (documents) => ({ entries: documents.map((d) => ({ at: d.added_at, document: d })), more: false, changes: false });

// Answers /api/activity from `now`, which a test may change between two refreshes.
async function activity(page, more) {
  const server = { now: { processing: [], needs_look: [], recent: [], held: [], warnings: [], rules_need: [], came: [], changed: [], new: false, ...more }, asked: 0, status: 200 };
  // Made-up documents have no file to picture. On the context, which still answers for one asked for as the test ends.
  await page.context().route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/activity**', (route) => {
    server.asked++;
    // `recent` is only what `lately` is made from: the server answers no such key.
    const { recent, ...now } = server.now;
    return route.fulfill({ status: server.status, json: server.status === 200 ? { processing_total: now.processing.length, needs_look_total: now.needs_look.length, ...now, lately: lately(recent) } : { error: 'Something broke' } });
  });
  return server;
}

const comeBack = (page) => page.evaluate(() => dispatchEvent(new Event('focus')));
const hide = (page, hidden) => page.evaluate((h) => {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => h });
  document.dispatchEvent(new Event('visibilitychange'));
}, hidden);
const line = (page) => page.locator('.dk-state');
const problem = (page, name) => page.getByRole('button', { name, exact: true });
const panel = (page) => page.getByRole('dialog', { name: 'What is wrong' });
// The pile's place, when a problem is all there is.
const alone = (page) => page.locator('.dk-trouble');

test('a refresh brings the desk up to date', async ({ page }) => {
  const server = await activity(page, { held: [letter(1)] });
  await page.goto('/#/activity');
  await expect(line(page)).toHaveText('1 letter needs you');
  server.now.held = [letter(2), letter(1)];
  await comeBack(page);
  await expect(line(page)).toHaveText('2 letters need you');
});

test('a failed refresh keeps what is shown, says so, and recovers', async ({ page, expectError }) => {
  const server = await activity(page, { warnings: [mailDown] });
  await page.goto('/#/activity');
  await expect(alone(page)).toBeVisible();
  server.status = 500;
  expectError(500, '/api/activity');
  await comeBack(page);
  await expect(page.getByText('Couldn’t refresh')).toBeVisible();
  await expect(alone(page)).toBeVisible();
  server.status = 200;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.getByText('Couldn’t refresh')).toHaveCount(0);
  await expect(problem(page, mailDown.summary)).toBeVisible();
});

test('an idle page looks again after half a minute, and not while hidden', async ({ page }) => {
  await page.clock.install();
  const server = await activity(page);
  await page.goto('/#/activity');
  await expect(line(page)).toHaveText('All settled');
  await page.clock.runFor(20_000);
  expect(server.asked).toBe(1);
  server.now.held = [letter(1)];
  await page.clock.runFor(11_000);
  await expect(line(page)).toHaveText('1 letter needs you');
  await hide(page, true);
  const before = server.asked;
  await page.clock.runFor(180_000);
  expect(server.asked).toBe(before);
  await hide(page, false);
  await expect.poll(() => server.asked).toBe(before + 1);
});

test('a problem is told in place of what needs the person, and pressing it says what to do', async ({ page }) => {
  await activity(page, { held: [letter(1)], warnings: [mailDown] });
  await page.goto('/#/activity');
  await expect(line(page)).toHaveText(mailDown.summary);
  await problem(page, mailDown.summary).click();
  await expect(panel(page)).toContainText(mailDown.explain);
  await expect(panel(page).getByRole('link', { name: 'Open Email' })).toHaveAttribute('href', '#/settings/email');
  await expect(panel(page).getByRole('button', { name: 'Try again now' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await expect(problem(page, mailDown.summary)).toBeFocused();
});

test('several problems are counted, and the open list follows what a refresh finds', async ({ page }) => {
  const server = await activity(page, { warnings: [mailDown, keyRefused] });
  await page.goto('/#/activity');
  await problem(page, '2 things need attention').click();
  await expect(panel(page).getByRole('heading')).toHaveText([mailDown.summary, keyRefused.summary]);
  await expect(panel(page).getByRole('link', { name: 'Open AI' })).toHaveAttribute('href', '#/settings/ai');
  server.now.warnings = [keyRefused];
  await comeBack(page);
  await expect(panel(page).getByRole('heading')).toHaveText([keyRefused.summary]);
  server.now.warnings = [];
  await comeBack(page);
  await expect(panel(page)).toHaveCount(0);
  await expect(line(page)).toHaveText('All settled');
  await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeFocused();
});

test('a missing password is to be entered, not tried again', async ({ page }) => {
  await activity(page, { warnings: [{ ...mailDown, fault: 'needs_password' }] });
  await page.goto('/#/activity');
  await expect(alone(page).getByRole('link', { name: 'Settings, Email' })).toHaveAttribute('href', '#/settings/email');
  await expect(alone(page).getByRole('button', { name: 'Try again now' })).toHaveCount(0);
});

test('a letterbox is given what to do about an inbox that cannot connect', async ({ page }) => {
  const server = await activity(page, { warnings: [mailDown] });
  await page.goto('/#/activity');
  await expect(alone(page)).toBeVisible();
  const given = () => page.evaluate(async () => {
    const { mailActs } = await window.appModule('activity/trouble.js');
    const box = Object.assign(document.createElement('div'), { id: 'given' });
    box.append(...mailActs());
    document.getElementById('given')?.remove();
    document.querySelector('.dk').prepend(box);
    return [...box.children].map((el) => el.textContent);
  });
  expect(await given()).toEqual(['Try again now', 'What to do']);
  await page.locator('#given').getByRole('button', { name: 'What to do' }).click();
  await expect(panel(page)).toContainText(mailDown.explain);
  await page.keyboard.press('Escape');
  server.now.warnings = [{ ...mailDown, fault: 'needs_password' }];
  await comeBack(page);
  await expect(alone(page).getByRole('link', { name: 'Settings, Email' })).toBeVisible();
  expect(await given()).toEqual(['Enter the password', 'What to do']);
  server.now.warnings = [keyRefused];
  await comeBack(page);
  await expect(alone(page)).toContainText(keyRefused.summary);
  expect(await given()).toEqual([]);
});

test('a refresh that changes a problem keeps the keyboard on what it was on', async ({ page }) => {
  const server = await activity(page, { warnings: [mailDown] });
  await page.goto('/#/activity');
  const again = alone(page).getByRole('button', { name: 'Try again now' });
  await again.focus();
  server.now.warnings = [{ ...mailDown, summary: 'Email inbox refused the login' }];
  await comeBack(page);
  await expect(alone(page).getByRole('heading')).toHaveText('Email inbox refused the login');
  await expect(again).toBeFocused();
  await problem(page, 'Email inbox refused the login').focus();
  server.now.warnings = [mailDown, keyRefused];
  await comeBack(page);
  await expect(problem(page, '2 things need attention')).toBeFocused();
});

test('one request brings the screen and its badge, and a warning that appears reaches the line and the pill', async ({ page }) => {
  const server = await activity(page, { processing: [reading(2)], needs_look: [undated(1)], held: [letter(9001)], processing_total: 3, needs_look_total: 2 });
  let others = 0;
  await page.route('**/api/arrivals', (route) => { others++; return route.continue(); });
  await page.goto('/#/activity');
  await expect(page.getByRole('navigation').getByLabel('3 waiting')).toBeVisible();
  await meWarns(page, [meMailDown]);
  server.now.warnings = [mailDown];
  await comeBack(page);
  await expect(problem(page, mailDown.summary)).toBeVisible();
  expect(others).toBe(0);
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(page.locator('.top .health')).toContainText(mailDown.summary);
});

test('a warning already shown does not have the account read again on each visit', async ({ page }) => {
  // A crossfade over the whole Library can stall software-rendered WebKit for seconds.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const me = await meWarns(page, [meMailDown]);
  const server = await activity(page, { warnings: [mailDown], needs_look_total: 7 });
  const nav = page.getByRole('navigation');
  await page.goto('/#/activity');
  await expect(nav.getByLabel('7 waiting')).toBeVisible();
  await nav.getByRole('link', { name: 'Library' }).click();
  await expect(page.getByRole('heading', { name: 'Activity' })).toHaveCount(0);
  const before = me.asked;
  server.now.needs_look_total = 8;
  await nav.getByRole('link', { name: 'Activity' }).click();
  // The badge is set only after the warnings have been compared.
  await expect(nav.getByLabel('8 waiting')).toBeVisible();
  expect(me.asked).toBe(before);
});

test('the keyboard stays on a held message’s button when its row is built anew', async ({ page, expectError }) => {
  const mail = { id: 9001, from: 'sam@example.net', subject: 'Letter', files: 2, received_at: '2026-03-04T12:00:00Z', reason: 'unknown', can_allow: true };
  const server = await activity(page, { held: [mail] });
  await page.route('**/api/held/*/drop', (route) => {
    server.now.held = [{ ...mail, filed: 1 }];
    return route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  expectError(500, '/api/held/9001/drop');
  await page.goto('/#/activity');
  const drop = page.getByRole('button', { name: 'Discard', exact: true });
  await drop.press('Enter');
  await expect(page.getByText('Partly filed')).toBeVisible();
  await expect(drop).toBeFocused();
});

// The inbox is down, and checked is when the server last looked at it.
async function inbox(page) {
  await page.clock.install();
  const server = await activity(page, { warnings: [mailDown] });
  const mail = { checked: '2026-01-05T12:00:00Z' };
  await page.route('**/api/settings/mail', (route) => route.fulfill({ json: { status: { state: 'error', checked_at: mail.checked } } }));
  await page.route('**/api/settings/mail/poll', (route) => route.fulfill({ status: 204 }));
  await page.goto('/#/activity');
  await alone(page).getByRole('button', { name: 'Try again now' }).click();
  return { server, mail };
}

test('Try again now says it is still checking until the server has checked, then how it ended', async ({ page }) => {
  const { server, mail } = await inbox(page);
  const toasts = page.locator('.toast');
  await page.clock.runFor(12_000);
  await expect(alone(page).getByRole('button', { name: 'Still checking' })).toHaveAttribute('aria-disabled', 'true');
  await expect(toasts.filter({ hasText: /working|connected/ })).toHaveCount(0, SOON);
  server.now.warnings = [];
  mail.checked = '2026-01-05T12:00:20Z';
  await page.clock.runFor(4_000);
  await expect(toasts.filter({ hasText: 'The inbox is connected' })).toBeVisible();
  await expect(line(page)).toHaveText('All settled');
});

test('a check that never ends is given up on in words', async ({ page }) => {
  await inbox(page);
  // In steps, since each wait is set only once the answer before it is in.
  await expect(async () => {
    await page.clock.runFor(3_000);
    await expect(page.locator('.toast').filter({ hasText: 'taking a long time' })).toBeVisible({ timeout: 50 });
  }).toPass({ intervals: [50] });
  await expect(alone(page).getByRole('button', { name: 'Try again now' })).toBeVisible();
});

test('leaving while the inbox is being checked breaks nothing', async ({ page }) => {
  await activity(page, { warnings: [mailDown] });
  await page.route('**/api/settings/mail', (route) => route.fulfill({ json: { status: { state: 'error', checked_at: '2026-01-05T12:00:00Z' } } }));
  let answer;
  const sent = new Promise((resolve) => page.route('**/api/settings/mail/poll', (route) => {
    answer = () => route.fulfill({ status: 204 });
    resolve();
  }));
  await page.goto('/#/activity');
  await alone(page).getByRole('button', { name: 'Try again now' }).click();
  await sent;
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(page.getByRole('heading', { name: 'Activity' })).toHaveCount(0);
  await answer();
  await expect(page.locator('.toasts')).toContainText('Checking the inbox now');
});

test('an upload made while scrolled down does not move what is being read', async ({ page, standin }) => {
  // Short, so that the desk scrolls with little on it.
  await page.setViewportSize({ width: 390, height: 500 });
  const server = await activity(page);
  await page.goto('/#/activity');
  const read = page.getByRole('heading', { name: 'Came in' });
  await read.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  expect(await page.evaluate(() => scrollY)).toBeGreaterThan(0);
  const top = () => read.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await top();
  // What the upload's own read finds is taller at the top than what was there.
  server.now.processing = [reading(2)];
  server.now.warnings = [mailDown];
  // A real upload: it is after one that the browser stops holding the place by itself.
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: /^(Upload|Add)$/ }).click();
  await (await chooser).setFiles(newPDF(standin));
  await expect(problem(page, mailDown.summary)).toBeAttached();
  await expect.poll(async () => Math.abs((await top()) - before)).toBeLessThanOrEqual(1);
});

test('an older answer arriving last does not replace a newer one', async ({ page }) => {
  const server = await activity(page, { held: [letter(1)] });
  await page.goto('/#/activity');
  await expect(line(page)).toHaveText('1 letter needs you');
  const held = [];
  await page.route('**/api/activity**', (route) => { held.push(route); });
  const answer = (route, letters) => route.fulfill({ json: { ...server.now, held: letters, processing_total: 0, needs_look_total: 0, lately: lately([]) } });
  const look = () => page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
  await look();
  await expect.poll(() => held.length).toBe(1);
  await look();
  await expect.poll(() => held.length).toBe(2);
  await answer(held[1], [letter(3), letter(2), letter(1)]);
  await expect(line(page)).toHaveText('3 letters need you');
  const late = page.waitForResponse('**/api/activity**');
  await answer(held[0], [letter(2), letter(1)]);
  await (await late).finished();
  // Another round trip, so the page has handled the late answer.
  await page.evaluate(() => fetch('/api/me'));
  await expect(line(page)).toHaveText('3 letters need you');
});

// The newest fifty rows, none of which says anything about the rest.
const fifty = (more) => Array.from({ length: 50 }, (_, i) => doc(100 + i, more));

test('Retry all is offered for documents older than the rows listed, and sends them', async ({ page }) => {
  await activity(page, { needs_look: fifty({ cause: 'doubt' }), needs_look_total: 60, needs_look_causes: { doubt: 50, failed: 10 }, retry_ids: [1, 2] });
  let sent;
  await page.route('**/api/bulk', (route) => { sent = route.request().postDataJSON(); return route.fulfill({ json: { batch: 'b', count: 2 } }); });
  await page.goto('/#/activity');
  await page.getByRole('button', { name: 'Retry all' }).click();
  await expect(page.locator('.toasts')).toContainText('Trying 2 documents again');
  expect(sent).toEqual({ op: 'rerun', what: 'retry', ids: [1, 2] });
});

test('the pile counts every document waiting for a key, listed or not', async ({ page }) => {
  await activity(page, { needs_look: fifty({ cause: 'no_key' }), needs_look_total: 60, needs_look_causes: { no_key: 55, key_refused: 5 } });
  await page.goto('/#/activity');
  await expect(page.getByText('60 documents are waiting for an AI key')).toBeVisible();
});

test('the pile says why each document needs a look when the AI was not unsure of all', async ({ page }) => {
  await activity(page, { needs_look: [doc(1, { cause: 'doubt' })], needs_look_total: 9, needs_look_causes: { doubt: 3, no_date: 1, no_key: 2, no_collection: 1, failed: 2 } });
  await page.goto('/#/activity');
  await expect(page.getByText('9 need a look')).toBeVisible();
  await expect(page.getByText('4 the AI wasn’t sure about · 2 waiting for an AI key · 1 waiting for a collection · 2 couldn’t be filed')).toBeVisible();
  await expect(page.getByText(/^The AI wasn’t sure/)).toHaveCount(0);
});

test('one document the AI was not asked about needs a look', async ({ page }) => {
  await activity(page, { needs_look: [doc(1, { cause: 'locked' })], needs_look_causes: { locked: 1 } });
  await page.goto('/#/activity');
  await expect(page.getByText('1 needs a look')).toBeVisible();
});

test('a document’s row says when it came and how', async ({ page }) => {
  await activity(page, { recent: [doc(5, { status: 'ready', date: '2022-02-02', added_at: '2025-03-04T12:00:00Z', via: { how: 'upload', by: 'Robin' } })] });
  await page.goto('/#/activity');
  const row = page.locator('a.entry', { hasText: 'Letter 5' });
  await expect(row).toContainText('Uploaded by Robin');
  await expect(page.getByRole('heading', { name: '4 March 2025' })).toBeVisible();
  await expect(row.locator('.date')).toHaveText(/^\d\d:\d\d$/);
  await expect(row).not.toContainText('2022');
});

test('filing a held message says which one', async ({ page }) => {
  await activity(page, { held: [{ id: 9001, from: 'sam@example.net', subject: 'March statement', files: 1, received_at: '2026-03-04T12:00:00Z', reason: 'unknown', can_allow: true }] });
  await page.goto('/#/activity');
  await page.getByRole('button', { name: /^File( once|…)$/ }).click();
  await expect(page.getByRole('dialog')).toContainText('March statement');
});
