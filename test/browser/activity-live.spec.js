const { test, expect } = require('./support/fixtures');
const { newPDF } = require('./support/documents');
const { SOON } = require('./support/helpers');

const doc = (id, more) => ({ id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'needs', pages: 1, added_at: '2026-01-05T12:00:00Z', ...more });
const undated = (id, more) => doc(id, { fix: 'date', reason: 'No date was found', cause: 'no_date', ...more });
const reading = (id) => doc(id, { title: '', status: 'processing', step: 1, via: { how: 'upload', by: 'Robin' } });
const mailDown = { key: 'mail', state: 'bad', summary: 'Email inbox can’t connect', explain: 'The server did not answer.' };
// The same part as /api/me names it.
const meMailDown = { key: 'email', title: 'Email inbox', state: 'bad', summary: mailDown.summary };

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
  const server = { now: { processing: [], needs_look: [], recent: [], held: [], warnings: [], rules_need: [], ...more }, asked: 0, status: 200 };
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

const review = (page, n) => page.getByRole('button', { name: `Review ${n}`, exact: true });

const comeBack = (page) => page.evaluate(() => dispatchEvent(new Event('focus')));
const hide = (page, hidden) => page.evaluate((h) => {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => h });
  document.dispatchEvent(new Event('visibilitychange'));
}, hidden);

test('a refresh brings the pile up to date', async ({ page }) => {
  const server = await activity(page, { needs_look: [undated(1)] });
  await page.goto('/#/activity');
  await expect(review(page, 1)).toBeVisible();
  server.now.needs_look = [undated(2), undated(1)];
  await comeBack(page);
  await expect(review(page, 2)).toBeVisible();
});

test('a failed refresh keeps what is shown, says so, and recovers', async ({ page, expectError }) => {
  const server = await activity(page, { needs_look: [undated(1)] });
  await page.goto('/#/activity');
  await expect(review(page, 1)).toBeVisible();
  server.status = 500;
  expectError(500, '/api/activity');
  await comeBack(page);
  await expect(page.getByText('Couldn’t refresh')).toBeVisible();
  await expect(review(page, 1)).toBeVisible();
  server.status = 200;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('Couldn’t refresh')).toHaveCount(0);
});

test('an idle page looks again after half a minute, and not while hidden', async ({ page }) => {
  await page.clock.install();
  const server = await activity(page);
  await page.goto('/#/activity');
  await expect(page.getByText('Nothing needs you')).toBeVisible();
  await page.clock.runFor(20_000);
  expect(server.asked).toBe(1);
  server.now.needs_look = [undated(1)];
  await page.clock.runFor(11_000);
  await expect(review(page, 1)).toBeVisible();
  await hide(page, true);
  const before = server.asked;
  await page.clock.runFor(180_000);
  expect(server.asked).toBe(before);
  await hide(page, false);
  await expect.poll(() => server.asked).toBe(before + 1);
});

test('what is arriving is the first entry, under what needs a person, and one button offers to add', async ({ page }) => {
  await activity(page, { needs_look: [undated(1)], processing: [reading(2)] });
  await page.goto('/#/activity');
  await expect(page.locator('#page h2')).toHaveText(['Needs a look', 'Lately']);
  await expect(page.locator('#page .entry').first()).toContainText('Arriving · Uploaded by Robin');
  await expect(page.getByRole('button', { name: /^(Upload|Add)$/ })).toHaveCount(1);
});

test('one request brings the screen and its badge, and a warning that appears reaches the pill', async ({ page }) => {
  const held = [{ id: 9001, from: 'sam@example.net', subject: 'Letter', files: 1, received_at: '2026-03-04T12:00:00Z', reason: 'unknown', can_allow: true }];
  const server = await activity(page, { processing: [reading(2)], needs_look: [undated(1)], held, processing_total: 3, needs_look_total: 2 });
  let others = 0;
  await page.route('**/api/arrivals', (route) => { others++; return route.continue(); });
  await page.goto('/#/activity');
  await expect(page.getByRole('navigation').getByLabel('3 waiting')).toBeVisible();
  await meWarns(page, [meMailDown]);
  server.now.warnings = [mailDown];
  await comeBack(page);
  await expect(page.locator('.top .health')).toContainText(mailDown.summary);
  expect(others).toBe(0);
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

test('the keyboard stays on Review when the count changes', async ({ page }) => {
  // Retry all stands before Review, so the first button of the new card is the wrong one.
  const server = await activity(page, { needs_look: [undated(1)], retry_ids: [1] });
  await page.goto('/#/activity');
  await review(page, 1).focus();
  server.now.needs_look = [undated(2), undated(1)];
  await comeBack(page);
  await expect(review(page, 2)).toBeFocused();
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
  await page.getByRole('button', { name: 'Try again now' }).click();
  return { server, mail };
}

test('Try again now says it is still checking until the server has checked, then how it ended', async ({ page }) => {
  const { server, mail } = await inbox(page);
  const toasts = page.locator('.toast');
  await page.clock.runFor(12_000);
  await expect(page.getByRole('button', { name: 'Still checking' })).toBeVisible();
  await expect(toasts.filter({ hasText: /working|connected/ })).toHaveCount(0, SOON);
  server.now.warnings = [];
  mail.checked = '2026-01-05T12:00:20Z';
  await page.clock.runFor(4_000);
  await expect(toasts.filter({ hasText: 'The inbox is connected' })).toBeVisible();
});

test('a check that never ends is given up on in words', async ({ page }) => {
  await inbox(page);
  // In steps, since each wait is set only once the answer before it is in.
  await expect(async () => {
    await page.clock.runFor(3_000);
    await expect(page.locator('.toast').filter({ hasText: 'taking a long time' })).toBeVisible({ timeout: 50 });
  }).toPass({ intervals: [50] });
  await expect(page.getByRole('button', { name: 'Try again now' })).toBeVisible();
});

test('an upload made while scrolled down does not move what is being read', async ({ page, standin }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const server = await activity(page, { recent: Array.from({ length: 30 }, (_, i) => doc(100 + i, { status: 'ready' })) });
  await page.goto('/#/activity');
  const row = page.locator('a.entry', { hasText: 'Letter 112' });
  await row.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  const top = () => row.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await top();
  server.now.processing = [reading(2)];
  // A real upload: it is after one that the browser stops holding the place by itself.
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: /^(Upload|Add)$/ }).click();
  await (await chooser).setFiles(newPDF(standin));
  await expect(page.getByText('letter-2.pdf')).toBeAttached();
  await expect.poll(top).toBe(before);
});

test('an older answer arriving last does not replace a newer one', async ({ page }) => {
  const server = await activity(page, { needs_look: [undated(1)] });
  await page.goto('/#/activity');
  await expect(review(page, 1)).toBeVisible();
  const held = [];
  await page.route('**/api/activity**', (route) => { held.push(route); });
  const answer = (route, needs) => route.fulfill({ json: { ...server.now, needs_look: needs, needs_look_total: needs.length, processing_total: 0, lately: lately([]) } });
  const look = () => page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
  await look();
  await expect.poll(() => held.length).toBe(1);
  await look();
  await expect.poll(() => held.length).toBe(2);
  await answer(held[1], [undated(1), undated(2), undated(3)]);
  await expect(review(page, 3)).toBeVisible();
  const late = page.waitForResponse('**/api/activity**');
  await answer(held[0], [undated(1), undated(2)]);
  await (await late).finished();
  // Another round trip, so the page has handled the late answer.
  await page.evaluate(() => fetch('/api/me'));
  await expect(review(page, 3)).toBeVisible();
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

test('leaving while an action is still running breaks nothing', async ({ page }) => {
  await activity(page, { needs_look: [doc(1, { cause: 'failed', can_retry: true })], retry_ids: [1] });
  let answer;
  const sent = new Promise((resolve) => page.route('**/api/bulk', (route) => {
    answer = () => route.fulfill({ json: { batch: 'b', count: 1 } });
    resolve();
  }));
  await page.goto('/#/activity');
  await page.getByRole('button', { name: 'Retry all' }).click();
  await sent;
  await page.getByRole('navigation').getByRole('link', { name: 'Library' }).click();
  await expect(page.getByRole('heading', { name: 'Activity' })).toHaveCount(0);
  await answer();
  await expect(page.locator('.toasts')).toContainText('Trying 1 document again');
});

test('a section shows only when it has something, and the keyboard stays on the page when one goes', async ({ page, expectError }) => {
  const mail = { id: 9001, from: 'sam@example.net', subject: 'Letter', files: 1, received_at: '2026-03-04T12:00:00Z', reason: 'unknown', can_allow: true };
  const server = await activity(page, { recent: [doc(5, { status: 'ready' })] });
  await page.route('**/api/held/9001/drop', (route) => {
    server.now.held = [];
    return route.fulfill({ json: { undo: true } });
  });
  await page.goto('/#/activity');
  const quiet = page.getByText('Nothing needs you. New documents file themselves.');
  const headings = page.getByRole('heading', { name: /^(Needs a look|Held mail)/ });
  await expect(quiet).toBeVisible();
  await expect(headings).toHaveCount(0);
  server.now.held = [mail];
  await comeBack(page);
  await expect(headings).toHaveText([/^Held mail/]);
  await expect(quiet).toHaveCount(0);
  await page.getByRole('button', { name: 'Discard', exact: true }).press('Enter');
  await expect(quiet).toBeVisible();
  await expect(headings).toHaveCount(0);
  await expect(page.getByRole('link', { name: /Letter 5/ })).toBeFocused();
  server.status = 500;
  expectError(500, '/api/activity');
  await comeBack(page);
  await expect(page.getByText('Couldn’t refresh')).toBeVisible();
  await expect(quiet).toHaveCount(0);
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
