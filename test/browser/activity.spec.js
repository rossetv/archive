const { test, expect } = require('./support/fixtures');
const { addDocument, newPDF, filed } = require('./support/documents');
const { noSidewaysScroll, ready } = require('./support/helpers');
const { answerFirstPages, endsSession, signIn, signOutFromMenu } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

test('a new document opens from Activity', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/activity/lately');
  await noSidewaysScroll(page);
  await page.locator('.of-lately').getByRole('button', { name: title }).click();
  await page.getByRole('link', { name: 'Open the document' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('documents the AI refused are one question, and Retry all files them, leaving a doubted one', async ({ page, standin }) => {
  const ids = [];
  await standin.control('/ai', { mode: 'error400' });
  try {
    for (let n = 0; n < 2; n++) {
      const added = await page.request.post('/api/documents', { headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: newPDF(standin) } });
      ids.push((await added.json()).results[0].document_id);
      expect((await filed(page, ids[n])).status).toBe('needs');
    }
  } finally {
    await standin.control('/ai', { mode: 'ok' });
  }

  await page.goto('/#/activity');
  const all = page.getByRole('button', { name: 'Retry all 2' });
  await expect(all).toBeVisible();
  // A press that comes sooner than anybody reads is dropped.
  await ready(page);
  const asked = page.waitForRequest('**/api/bulk');
  await all.click();
  // The seeded document waits on a doubt, which reading again would pay to ask about twice.
  const sent = (await asked).postDataJSON();
  expect({ ...sent, ids: [...sent.ids].sort((a, b) => a - b) }).toEqual({ op: 'rerun', what: 'retry', ids });
  await expect(page.locator('.toasts')).toContainText('2 documents again');
  await expect(all).toHaveCount(0);
  for (const id of ids) await expect.poll(async () => (await filed(page, id)).status).toBe('ready');
});

test.describe('someone who may only view, after an update', () => {
  test.use({ user: 'robin' });

  test('"Show in the Library" keeps its filter across the reload on the way', async ({ page }) => {
    let release = '';
    await page.route('**/api/**', async (route) => {
      const response = await route.fetch();
      const headers = { ...response.headers(), ...(release && { 'Archive-Version': release }) };
      if (new URL(route.request().url()).pathname !== '/api/activity') return route.fulfill({ response, headers });
      const json = await response.json();
      return route.fulfill({ response, headers, json: { ...json, needs_look: [{ id: 1, title: 'Letter', file: 'a.pdf', status: 'needs', cause: 'failed' }], needs_look_total: 1 } });
    });
    // Registered last, so that it is asked first.
    await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
    await page.goto('/#/activity');
    const show = page.getByRole('link', { name: 'Show in the Library' });
    await expect(show).toBeVisible();
    release = '0000000000000000';
    await page.evaluate(async () => (await window.appModule('api.js')).api.get('/api/me'));
    await page.evaluate(() => { window.samePage = true; });
    await show.click();
    await expect.poll(() => page.evaluate(() => Boolean(window.samePage)).catch(() => true)).toBe(false);
    await expect(page).toHaveURL(/#\/library\?status=needs$/);
  });
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('is told who can settle a doubt, not that it takes a few seconds', async ({ page }) => {
    await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/activity**', async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      await route.fulfill({ response, json: { ...json, needs_look: [{ id: 1, title: 'Letter', file: 'a.pdf', status: 'needs', cause: 'doubt' }], needs_look_total: 1, needs_look_causes: { doubt: 1 } } });
    });
    await page.goto('/#/activity');
    await expect(page.getByText(/Someone who may edit can settle/)).toBeVisible();
    await expect(page.getByText('It takes a few seconds')).toHaveCount(0);
  });

  test('sees the pile, is offered nothing that changes it and is not counted as owing it', async ({ page }) => {
    // The made-up document has no file to picture.
    await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
    await page.route('**/api/activity**', async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      await route.fulfill({ response, json: { ...json, needs_look: [{ id: 1, title: 'Letter', file: 'a.pdf', status: 'needs', cause: 'failed', can_retry: true }], needs_look_total: 1, retry_ids: [1] } });
    });
    await page.goto('/#/activity');
    await expect(page.getByRole('link', { name: 'Show in the Library' })).toBeVisible();
    await expect(page.getByRole('button', { name: /^Review|Retry all/ })).toHaveCount(0);
    await expect(page.getByRole('navigation').getByLabel(/waiting/)).toHaveCount(0);
  });
});

const at = (time, day = '05') => new Date(`2026-01-${day}T${time}:00`).toISOString();
const edit = (id, time, more) => ({ at: at(time), change: { id, at: at(time), what: `Change ${id}`, documents: 0, who: 'Alex', maker: 1, claude: false, undo: `/api/changes/${id}/undo`, ...more } });
const letter = (id, time, day) => ({ at: at(time, day), document: { id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: at(time, day) } });

// Activity with made-up entries, which a test may change between two looks, cut as the server cuts them.
async function answer(page, entries, more) {
  // since: answer `from` as the server does, with all since then if those are more than asked for.
  const server = { entries, more, changes: true, since: false, asked: [] };
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route(/\/api\/activity(\?|$)/, (route) => {
    const asks = new URL(route.request().url()).searchParams;
    const show = asks.get('show') || 'all';
    const count = Number(asks.get('count') || 30);
    const from = server.since && asks.get('from');
    server.asked.push([show, count]);
    const of = server.entries.filter((e) => show === 'all' || (show === 'changes') === !!e.change);
    const end = Math.max(count, from ? of.filter((e) => e.at >= from).length : 0);
    return route.fulfill({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [], came: [], changed: [], new: false, processing_total: 0, needs_look_total: 0, ...server.more,
      lately: { entries: of.slice(0, end), more: of.length > end, changes: server.changes } } });
  });
  return server;
}

const openList = (page) => page.goto('/#/activity/lately');
const list = (page) => page.locator('.of-lately .dk-days');
const cards = (page) => page.locator('.of-lately .dk-doc');
const card = (page, id) => page.locator(`.of-lately .dk-doc[data-k="doc-${id}"]`);
const chip = (page, name) => page.getByRole('button', { name, exact: true });
const nav = (page) => page.getByRole('navigation', { name: 'Main' });
const topOf = (locator) => locator.evaluate((el) => Math.round(el.getBoundingClientRect().top));
const scrolled = (page) => list(page).evaluate((el) => el.scrollTop);
const comeBack = (page) => page.evaluate(() => dispatchEvent(new Event('focus')));
const away = (page) => page.evaluate(() => { location.hash = '#/library'; });
const letters = (n, from = 100) => Array.from({ length: n }, (_, i) => letter(from + i, '10:00'));

test('a document between two changes does not split their line, and another person’s change does', async ({ page }) => {
  await answer(page, [edit('a', '11:20'), letter(1, '11:19'), edit('b', '11:12'), edit('c', '11:11', { maker: 2 }), edit('d', '11:10'), edit('e', '10:59')]);
  await openList(page);
  await expect(page.locator('.dk-pack .what')).toHaveText(['2 changes in Settings']);
  await expect(page.locator('.dk-pack .dk-by > span:last-child')).toHaveText(/^Alex\s*11:12 to 11:20$/);
  // By another of the same name, between them; and more than ten minutes apart.
  await expect(page.locator('.of-lately [data-change]')).toHaveText([/Change c/, /Change d/, /Change e/]);
});

test('the three buttons choose what the list holds, and in one column a day’s papers come before its changes', async ({ page, isMobile }) => {
  const server = await answer(page, [edit('a', '11:00'), letter(1, '10:00')]);
  server.more = { processing: [{ id: 2, file: 'arriving.pdf', status: 'processing', step: 1, added_at: new Date().toISOString() }], processing_total: 13 };
  await openList(page);
  const things = page.locator('.of-lately :is(.dk-doc, [data-change])');
  await expect(things).toHaveText(isMobile ? [/arriving\.pdf.*Reading it/, /Letter 1/, /Change a/] : [/arriving\.pdf.*Reading it/, /Change a/, /Letter 1/]);
  await expect(list(page)).toContainText('And 12 more are arriving');
  await chip(page, 'Papers').click();
  await expect(things).toHaveText([/arriving\.pdf/, /Letter 1/]);
  await expect(chip(page, 'Papers')).toHaveAttribute('aria-pressed', 'true');
  await chip(page, 'Changes').click();
  await expect(things).toHaveText([/Change a/]);
  await noSidewaysScroll(page);
});

test('an empty list says what there is none of, and without changes to see there is no filter', async ({ page }) => {
  const server = await answer(page, []);
  await openList(page);
  await expect(list(page)).toContainText('Nothing has been filed yet.');
  await chip(page, 'Changes').click();
  await expect(list(page)).toContainText('Nothing has been changed yet.');
  server.changes = false;
  await comeBack(page);
  await expect(page.locator('.of-lately .seg')).toHaveCount(0);
});

test('a change older than today says its clock time in the list, spread out too, and only its day on the desk', async ({ page }) => {
  const changes = [edit('a', '11:20', { maker: 2 }), edit('b', '11:12'), edit('c', '11:11')];
  const server = await answer(page, changes);
  server.more = { changed: [{ changes: [changes[0].change], total: 1, undone: 0, first: changes[0].change }] };
  await page.goto('/#/activity');
  await expect(page.locator('.dk-notes [data-change="a"] .dk-by')).not.toContainText(/\d\d:\d\d/);
  await openList(page);
  const said = page.locator('.of-lately [data-change] .dk-by > span:last-child');
  await expect(said).toHaveText([/^Alex\s*11:20$/]);
  await page.getByRole('button', { name: /^Show 2/ }).click();
  await expect(said).toHaveText([/^Alex\s*11:20$/, /^Alex\s*11:12$/, /^Alex\s*11:11$/]);
});

test('a paper on its way says how it came and when', async ({ page }) => {
  const server = await answer(page, []);
  const coming = (id, via) => ({ id, file: `scan-${id}.pdf`, status: 'processing', step: 1, added_at: new Date().toISOString(), via });
  server.more = { processing: [coming(1, { how: 'upload', by: 'Sam' }), coming(2, { how: 'email' })], processing_total: 2 };
  await openList(page);
  await expect(cards(page)).toContainText([/Uploaded by Sam · just now/, /By email · just now/]);
});

test('"Show older" adds below what was there, which stays where it stood', async ({ page }) => {
  const server = await answer(page, letters(40));
  await openList(page);
  const older = page.getByRole('button', { name: 'Show older' });
  await older.scrollIntoViewIfNeeded();
  const before = await topOf(card(page, 129));
  await older.focus();
  await page.keyboard.press('Enter');
  await expect(cards(page)).toHaveCount(40);
  expect(await topOf(card(page, 129))).toBe(before);
  await expect(older).toHaveCount(0);
  await expect(card(page, 130)).toBeFocused();
  expect(server.asked.at(-1)).toEqual(['all', 60]);
});

test('a read that fails is said in the list, with a way to try again', async ({ page, expectError }) => {
  const server = await answer(page, letters(40));
  let down = false;
  await page.route(/\/api\/activity(\?|$)/, (route) => (down ? route.fulfill({ status: 500, json: { error: 'Down' } }) : route.fallback()));
  await openList(page);
  await expect(cards(page)).toHaveCount(30);
  expectError(500, '/api/activity');
  down = true;
  await page.getByRole('button', { name: 'Show older' }).click();
  const panel = page.locator('.of-lately');
  await expect(panel).toContainText('Couldn’t refresh');
  down = false;
  const again = panel.getByRole('button', { name: 'Try again' });
  await again.focus();
  await page.keyboard.press('Enter');
  await expect(panel).not.toContainText('Couldn’t refresh');
  await expect(chip(page, 'All')).toBeFocused();
  expect(server.asked.at(-1)).toEqual(['all', 30]);
});

test('"Show 3" on the desk opens a list with those three, however much is newer', async ({ page }) => {
  const newer = Array.from({ length: 31 }, (_, i) => edit(`n${i}`, `11:${String(59 - i).padStart(2, '0')}`, { maker: 2 }));
  const older = ['11:02', '11:01', '11:00'].map((time, i) => edit(`o${i}`, time, { at: at(time, '04') })).map((e) => ({ ...e, at: e.change.at }));
  const server = await answer(page, [...newer, ...older]);
  server.since = true;
  server.more = { changed: [{ changes: older.map((e) => e.change), total: 3, undone: 0, first: { id: 'o2', at: older[2].at } }] };
  await page.goto('/#/activity');
  await page.getByRole('button', { name: /^Show 3/ }).click();
  await expect(page.locator('.of-lately [data-change^="o"]')).toHaveCount(3);
});

test('where the read for "Show 3" fails, trying again brings those three and not everything', async ({ page, expectError }) => {
  const older = ['11:02', '11:01', '11:00'].map((time, i) => edit(`o${i}`, time, { at: at(time, '04') })).map((e) => ({ ...e, at: e.change.at }));
  const server = await answer(page, [edit('n0', '11:30', { maker: 2 }), ...older]);
  server.since = true;
  server.more = { changed: [{ changes: older.map((e) => e.change), total: 3, undone: 0, first: { id: 'o2', at: older[2].at } }] };
  let down = true;
  const asked = [];
  await page.route(/\/api\/activity(\?|$)/, (route) => {
    const from = new URL(route.request().url()).searchParams.get('from');
    asked.push(from);
    return down && from ? route.fulfill({ status: 500, json: { error: 'Down' } }) : route.fallback();
  });
  await page.goto('/#/activity');
  expectError(500, '/api/activity');
  await ready(page);
  await page.getByRole('button', { name: /^Show 3/ }).click();
  const panel = page.locator('.of-lately');
  await expect(panel).toContainText('Couldn’t refresh');
  down = false;
  await panel.getByRole('button', { name: 'Try again' }).click();
  await expect(panel).not.toContainText('Couldn’t refresh');
  expect(asked.at(-1)).toBe(older[2].at);
});

test('a paper’s card says its day and time, and opened it says how it came', async ({ page }) => {
  const added = '2025-03-04T12:00:00Z';
  const doc = { ...letter(5, '12:00').document, added_at: added, date: '2022-02-02', people: [], tags: [], via: { how: 'upload', by: 'Robin' } };
  await answer(page, [{ at: added, document: doc }]);
  await page.route('**/api/documents/5', (route) => route.fulfill({ json: doc }));
  await page.route('**/api/documents/5/pages/**', (route) => route.fulfill({ status: 204 }));
  await openList(page);
  await expect(page.getByRole('heading', { name: '4 March 2025' })).toBeVisible();
  await expect(card(page, 5)).toHaveText(/^Letter 5\d\d:\d\d$/);
  await card(page, 5).click();
  await expect(page.locator('.of-paper')).toContainText('Uploaded by Robin');
});

test('a paper that has since arrived does not move what is being read', async ({ page }) => {
  const server = await answer(page, letters(30));
  await openList(page);
  await card(page, 110).evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await card(page, 110).evaluate((el) => { el.dataset.kept = 'yes'; });
  const before = await topOf(card(page, 110));
  server.entries = [...letters(12, 1), ...server.entries];
  await comeBack(page);
  await expect(card(page, 1)).toBeAttached();
  expect(Math.abs(await topOf(card(page, 110)) - before)).toBeLessThan(2);
  // Brought up to date, not built anew: its picture is not asked for again.
  await expect(card(page, 110)).toHaveAttribute('data-kept', 'yes');
});

// The list with older entries loaded, and a paper far down it standing in the middle.
async function farDown(page) {
  const server = await answer(page, letters(70));
  await openList(page);
  await page.getByRole('button', { name: 'Show older' }).click();
  await expect(cards(page)).toHaveCount(60);
  const link = card(page, 145);
  await link.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  return { server, link, top: await topOf(link) };
}

async function stands(page, { link, top }) {
  await expect(cards(page)).toHaveCount(60);
  await expect.poll(async () => Math.abs(await topOf(link) - top)).toBeLessThan(2);
}

test('Back to Activity finds the list as it was left, older entries and all', async ({ page }) => {
  const left = await farDown(page);
  const gone = async () => {
    await away(page);
    await expect(page.locator('.dk')).toHaveCount(0);
  };
  await gone();
  await page.goBack();
  await stands(page, left);
  await page.goForward();
  await expect(page.locator('.dk')).toHaveCount(0);
  await page.goBack();
  await stands(page, left);
});

test('a paper opened from the list closes back to where it was being read', async ({ page }) => {
  const left = await farDown(page);
  const doc = { ...letter(145, '10:00').document, people: [], tags: [] };
  await page.route('**/api/documents/145', (route) => route.fulfill({ json: doc }));
  await page.route('**/api/documents/145/pages/**', (route) => route.fulfill({ status: 204 }));
  await left.link.click();
  await page.getByRole('button', { name: 'Back to lately' }).click();
  await expect(page.locator('.of-paper')).toHaveCount(0);
  await stands(page, left);
  await expect(left.link).toBeFocused();
});

test('the list comes back as it was on Back and a reload, and opened anew it starts at the top with All', async ({ page }) => {
  await answer(page, [...letters(30), edit('a', '09:00')]);
  await openList(page);
  await chip(page, 'Papers').click();
  await expect(chip(page, 'Papers')).toHaveAttribute('aria-pressed', 'true');
  await expect(cards(page)).toHaveCount(30);
  await list(page).evaluate((el) => { el.scrollTop = 400; });
  const narrowed = async () => {
    await expect(chip(page, 'Papers')).toHaveAttribute('aria-pressed', 'true');
    await expect.poll(() => scrolled(page)).toBeGreaterThan(300);
  };
  await away(page);
  await expect(page.locator('.dk')).toHaveCount(0);
  await page.goBack();
  await narrowed();
  await page.reload();
  await narrowed();
  await away(page);
  await expect(page.locator('.dk')).toHaveCount(0);
  await nav(page).getByRole('link', { name: 'Activity' }).click();
  await page.getByRole('button', { name: 'Everything lately' }).click();
  await expect(chip(page, 'All')).toHaveAttribute('aria-pressed', 'true');
  expect(await scrolled(page)).toBe(0);
});

test('left at the very top, the list comes back at the top, with what has arrived since', async ({ page }) => {
  const server = await answer(page, letters(20));
  await openList(page);
  await expect(card(page, 100)).toBeVisible();
  await away(page);
  await expect(page.locator('.dk')).toHaveCount(0);
  server.entries = [...letters(3, 1), ...server.entries];
  await page.goBack();
  await expect(card(page, 1)).toBeInViewport();
  // Rows are put back where they stood over a few frames.
  await page.evaluate(() => new Promise((done) => { let n = 6; const next = () => (n-- ? requestAnimationFrame(next) : done()); next(); }));
  expect(await scrolled(page)).toBe(0);
});

test.describe('someone who may not see the changes', () => {
  test.use({ user: 'robin' });

  test('is listed the papers, with no filter and no note', async ({ page }) => {
    await openList(page);
    await expect(cards(page).first()).toBeVisible();
    await expect(page.locator('.of-lately .seg')).toHaveCount(0);
    await expect(page.locator('.of-lately .dk-note')).toHaveCount(0);
  });
});

test.describe('after signing out', () => {
  test.use({ ownStandin: true });

  test('the next person finds nothing of where Activity was left', async ({ page, standin, expectError }) => {
    const kept = () => page.evaluate(() => sessionStorage.getItem('archive-activity'));
    await answerFirstPages(page);
    await farDown(page);
    await away(page);
    await expect.poll(kept).not.toBeNull();
    await endsSession(page);
    expectError(401, '/api/me');
    await signOutFromMenu(page);
    await page.getByRole('link', { name: 'Use email and password' }).click();
    await signIn(page, standin, 'sam');
    await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toHaveCount(0);
    expect(await kept()).toBeNull();
  });
});
