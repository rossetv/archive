const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

// Each test has a stand-in of its own: it counts what was sent to be heard by meaning, and keeps vectors it has made.
test.use({ standinFlags: ['-attributes', 'library', '-docs', '120'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const rows = (page) => page.locator('#results .entry[data-id]');
const close = (page) => page.locator('#close .entry');
const panel = (page) => page.locator('#search-panel');
const HEATING = 'cover if the heating breaks';
const NO_ANSWER = 'Search by meaning isn’t answering just now. These are found by your words alone.';

// A request kept back until it is let go, which makes certain what comes first.
const gate = () => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  return { held, release };
};

// The Library stands until the document has come, and going back before that visits nothing anew.
const gone = (page) => expect(page.locator('#results')).toHaveCount(0);

const sent = async (standin) => (await fetch(`${standin.info.control}/embeds`, { signal: AbortSignal.timeout(10_000) })).json();

const open = async (page) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  return searchBox(page);
};

const asked = (page) => {
  const requests = [];
  page.on('request', (r) => { if (r.url().includes('/api/search/close')) requests.push(r.postDataJSON().text); });
  return requests;
};

test('words no page has together come close in meaning, quoted, and are kept for the way back', async ({ page }) => {
  const requests = asked(page);
  const box = await open(page);
  await box.fill(HEATING);
  await expect(panel(page).getByRole('option').first()).toHaveText(/^Close in meaning to “cover if the heating breaks”\d+ documents$/);
  await expect(panel(page).getByRole('option').first()).toHaveAttribute('aria-selected', 'true');
  await expect(close(page).first()).toContainText('Home insurance renewal');
  await expect(close(page).first().locator('.quote')).toContainText('“Home emergency cover includes the boiler, plumbing and drains');
  await expect(page.locator('.search-note')).toHaveText('No page has all of these words. These come close in meaning, with the passage that does.');
  await expect(page.locator('#results .sort')).toHaveCount(0);
  await expect(page).toHaveURL(/close=1/);

  await box.press('Enter');
  // A search by meaning leaves all of it in the box.
  await expect(page.locator('#q')).toHaveValue(HEATING);
  await close(page).first().dblclick();
  // Nothing of what was typed is on the page to be marked.
  await expect(page).toHaveURL(/#\/doc\/\d+(\?page=\d+)?$/);
  await gone(page);
  await page.goBack();
  await expect(close(page).first()).toContainText('Home insurance renewal');
  // On the way back our own server is asked again, which has the vector.
  await expect.poll(() => requests).toEqual([HEATING, HEATING]);

  await page.reload();
  await expect(close(page).first()).toContainText('Home insurance renewal');
  expect(requests).toEqual([HEATING, HEATING, HEATING]);
});

test('words of another language find the English papers', async ({ page }) => {
  const box = await open(page);
  await box.fill('Garantie Spülmaschine');
  await expect(close(page).first()).toContainText('Appliance warranty');
});

test('what comes close goes under the words, and moves no row under the pointer', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/search/close*', async (route) => { await held; await route.continue(); });
  const box = await open(page);
  await box.fill('salary 2025');
  await expect(page.getByText('Looking for what comes close in meaning…')).toBeVisible();
  await box.press('Enter');
  const row = rows(page).first();
  await row.hover();
  const before = await row.boundingBox();
  await row.evaluate((el) => { el.kept = true; });
  release();
  await expect(close(page).filter({ hasText: 'Payslip' })).not.toHaveCount(0);
  expect(await row.boundingBox()).toEqual(before);
  expect(await row.evaluate((el) => el.kept)).toBe(true);
  await expect(page.locator('#results .sub .to-close')).toHaveAttribute('aria-label', /^\d+ more close in meaning$/);
  await expect(page.locator('#results .group-h .group-name').first()).toContainText('With your words');
});

test('the typed words are sent once, and nothing where filters or figures say it all', async ({ page, standin }) => {
  await open(page);
  // A phone puts its box away after Enter, so it is called up each time.
  const box = () => searchBox(page);
  for (const [typed, shown] of [['how much did I pay for water last year', 'Globex Water'], ['ab', null], ['20418 77', null]]) {
    await (await box()).fill(typed);
    if (shown) await expect(page.getByRole('button', { name: `Remove ${shown}` })).toBeVisible();
    // Past the rest after which a search is sent.
    await page.waitForTimeout(1200);
    await page.locator('#q').press('Enter');
    await (await box()).fill('');
  }
  expect(await sent(standin)).toEqual([]);

  const payslip = close(page).filter({ hasText: 'Payslip' });
  await (await box()).pressSequentially('salary 2025', { delay: 60 });
  await expect(payslip).not.toHaveCount(0);
  await page.locator('#q').press('Enter');
  // Another filter asks the server again, which has the vector.
  await page.getByRole('button', { name: 'Remove 2025' }).click();
  await expect(payslip).not.toHaveCount(0);
  await (await box()).fill('');
  await (await box()).fill('salary 2025');
  await expect(payslip).not.toHaveCount(0);
  expect(await sent(standin)).toEqual(['salary']);
});

test('without a key nothing speaks of meaning', async ({ page, standin }) => {
  await open(page);
  const status = await page.evaluate(async () => {
    const headers = { 'Content-Type': 'application/json', 'X-Archive': '1', 'X-Requested-With': 'XMLHttpRequest' };
    const now = await (await fetch('/api/settings/ai', { headers })).json();
    const body = JSON.stringify({ version: now.version, read: now.read, classify: now.classify, embed: { provider: '', model: '' } });
    return (await fetch('/api/settings/ai', { method: 'PUT', headers, body })).status;
  });
  expect(status).toBe(200);
  const box = await searchBox(page);
  await box.fill(HEATING);
  await expect(panel(page).getByRole('option').first()).toContainText('“heating”');
  await expect(rows(page).first()).toBeVisible();
  await page.waitForTimeout(1200);
  await expect(page.locator('#results')).not.toContainText('meaning');
  await expect(panel(page)).not.toContainText('meaning');
  expect(await sent(standin)).toEqual([]);
});

test('with no answer the words are searched all the same, and one line says so', async ({ page, standin }) => {
  await standin.control('/ai', { embed: 'down' });
  const box = await open(page);
  await box.fill(HEATING);
  const options = panel(page).getByRole('option');
  await expect(options.first()).toContainText('No answer');
  await expect(options.nth(1)).toHaveAttribute('aria-selected', 'true');
  await expect(rows(page).first()).toBeVisible();
  await expect(page.locator('#under')).toHaveText(NO_ANSWER);
  await expect(close(page)).toHaveCount(0);
});

const toTrash = (page, id) => page.evaluate(async (doc) => (await fetch(`/api/documents/${doc}/trash`, { method: 'POST', headers: { 'X-Archive': '1', 'X-Requested-With': 'XMLHttpRequest' } })).status, id);

test('with no answer on the way back, what has left the Library still leaves what is close in meaning', async ({ page, standin, expectError }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  await page.locator('#q').press('Enter');
  const ids = await close(page).evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
  const [opened, moved] = ids;
  // Read further down, so that what goes is above the row being read.
  const read = page.locator(`#close .entry[data-id="${ids[3]}"]`);
  await read.evaluate((el) => scrollBy(0, el.getBoundingClientRect().top - 300));
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, opened);
  await gone(page);
  expect(await toTrash(page, opened)).toBe(204);
  // As if it had gone to a collection this person cannot see.
  const looked = gate();
  await page.route(`**/api/documents/${moved}`, async (route) => { await looked.held; await route.fulfill({ status: 404, json: { error: 'not found' } }); });
  expectError(404, `/api/documents/${moved}`);
  await page.route('**/api/search/close*', (route) => route.fulfill({ json: { state: 'silent', documents: [] } }));
  await fetch(`${standin.info.control}/embeds`, { method: 'POST', signal: AbortSignal.timeout(10_000) });
  const requests = asked(page);
  let checked = 0;
  page.on('response', (r) => { if (/\/api\/documents\/\d+$/.test(r.url())) checked++; });
  await page.goBack();
  await expect(read).toBeVisible();
  // Read in one go: the list that follows draws the row anew.
  const top = () => page.evaluate((id) => document.querySelector(`#close .entry[data-id="${id}"]`).getBoundingClientRect().y, ids[3]);
  const before = await top();
  looked.release();
  await expect(page.locator(`#close .entry[data-id="${opened}"]`)).toHaveCount(0);
  await expect(page.locator(`#close .entry[data-id="${moved}"]`)).toHaveCount(0);
  await expect(close(page)).toHaveCount(ids.length - 2);
  expect(checked).toBe(ids.length);
  expect(Math.abs(await top() - before)).toBeLessThan(1);
  expect(requests).toEqual([HEATING]);
  expect(await sent(standin)).toEqual([]);
});

// Every word of "pay" is on more pages than the list first shows, and some documents come close to it besides.
const both = async (page) => {
  const box = await open(page);
  await box.fill('pay');
  await expect(close(page).first()).toBeVisible();
  await page.locator('#q').press('Enter');
  await expect(page.locator('#results .more-row')).toBeVisible();
};

// What a bulk action would send, without doing it.
const bulkSent = async (page) => {
  const sentIds = [];
  await page.route('**/api/bulk', async (route) => {
    sentIds.push(route.request().postDataJSON().ids);
    await route.fulfill({ json: { count: 0, skipped: [], batch: 0 } });
  });
  return sentIds;
};

const trash = (page) => page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Trash' });

test('a row ticked under what is close in meaning is what a bulk action reaches, also once it is asked again', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone shows no tick box until selecting, and has no filter rail');
  const sentIds = await bulkSent(page);
  await both(page);
  const row = close(page).first();
  const id = Number(await row.getAttribute('data-id'));
  const type = (await (await page.request.get(`/api/documents/${id}`)).json()).type.name;
  await row.getByRole('checkbox').click();
  await expect(page.getByRole('button', { name: '1 selected' })).toBeVisible();
  // Its own type, so that it is still close in the list that follows.
  await page.getByRole('complementary', { name: 'Filters' }).getByRole('button', { name: new RegExp(`^${type}\\s*\\d+$`) }).click();
  await expect(page.locator(`#close .entry[data-id="${id}"]`)).toHaveClass(/picked/);
  await expect(page.getByText(/hidden by filters/)).toBeHidden();
  await trash(page).click();
  await expect.poll(() => sentIds).toEqual([[id]]);
});

test('"Select all matching" takes the documents with the words, and no other', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone shows no tick box until selecting');
  const sentIds = await bulkSent(page);
  await both(page);
  const total = Number((await (await page.request.get('/api/documents?limit=1&q=pay')).json()).total);
  await close(page).first().getByRole('checkbox').click();
  await page.getByRole('button', { name: '1 selected' }).click();
  await page.getByRole('menuitem', { name: `Select all ${total} matching` }).click();
  await expect(page.getByRole('button', { name: `${total} selected` })).toBeVisible();
  await expect(close(page).first()).not.toHaveClass(/picked/);
  await trash(page).click();
  const { ids } = await (await page.request.get('/api/documents/ids?q=pay')).json();
  await expect.poll(() => sentIds.length).toBe(1);
  expect(new Set(sentIds[0])).toEqual(new Set(ids));
  expect(sentIds[0]).toHaveLength(total);
});

test.describe('for somebody who does not see every collection', () => {
  test('nothing out of reach comes close', async ({ page, context, standin }) => {
    const found = async (who) => {
      await context.addCookies([{ name: '__Host-archive', value: standin.info[who].session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
      const box = await open(page);
      await box.fill(HEATING);
      await expect(close(page).first()).toBeVisible();
      return close(page).evaluateAll((all) => all.map((el) => Number(el.dataset.id)));
    };
    const alex = await found('alex');
    await page.goto('about:blank');
    const sam = await found('sam');
    // Asked as Sam, so that the answer says what Sam may open.
    const out = [];
    for (const id of new Set([...alex, ...sam])) {
      if ((await page.request.get(`/api/documents/${id}`)).status() !== 200) out.push(id);
    }
    expect(out.length, 'some of what Alex finds is out of Sam’s reach').toBeGreaterThan(0);
    expect(sam.filter((id) => out.includes(id))).toEqual([]);
  });
});

test('with no answer, a search that becomes a filter alone still says so, until it changes', async ({ page, standin }) => {
  await standin.control('/ai', { embed: 'down' });
  const box = await open(page);
  await box.fill('invoice embarrassing');
  await expect(page.getByRole('button', { name: 'Remove Invoice' })).toBeVisible();
  await expect(page.locator('#under')).toHaveText(NO_ANSWER);
  await page.getByRole('button', { name: 'Clear search' }).first().click();
  await expect(page.getByRole('button', { name: 'Remove Invoice' })).toHaveCount(0);
  await expect(rows(page).first()).toBeVisible();
  await expect(page.locator('#under')).toHaveCount(0);
});

test('a search reloaded has what is close in meaning again, asked for once', async ({ page, standin }) => {
  const requests = asked(page);
  const box = await open(page);
  await box.fill('salary 2025');
  const payslip = close(page).filter({ hasText: 'Payslip' });
  await expect(payslip).not.toHaveCount(0);
  await box.press('Enter');
  await page.reload();
  await expect(payslip).not.toHaveCount(0);
  await expect(page.locator('#results .sub .to-close')).toBeVisible();
  expect(requests).toEqual(['salary', 'salary']);
  expect(await sent(standin)).toEqual(['salary']);
});

test('Enter ahead of the answer leaves the keyboard on the first result once it comes', async ({ page, standin, isMobile }) => {
  test.skip(isMobile, 'a touch keyboard goes away at Enter, and nothing takes the focus');
  let release;
  let held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/search/close*', async (route) => { await held; await route.continue(); });
  const box = await open(page);
  const enter = async (typed) => {
    await box.fill(typed);
    await box.press('Enter');
    await expect(panel(page)).toBeHidden();
    await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
  };
  await enter(HEATING);
  release();
  await expect(close(page).first()).toBeFocused();

  // Gone on typing, the keyboard stays.
  held = new Promise((resolve) => { release = resolve; });
  await box.focus();
  await enter('Garantie Spülmaschine');
  await box.pressSequentially(' x');
  release();
  await expect(close(page).filter({ hasText: 'Appliance warranty' }).first()).toBeVisible();
  await expect(box).toBeFocused();

  // With no answer, the first of what the words alone find.
  await standin.control('/ai', { embed: 'down' });
  await enter('cover if the boiler breaks');
  await expect(rows(page).first()).toBeFocused();
});

test('the note promises a passage only where a row quotes one', async ({ page }) => {
  await page.route('**/api/search/close*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    for (const d of body.documents) d.match = null;
    await route.fulfill({ response: res, json: body });
  });
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  await expect(page.locator('.search-note')).toHaveText('No page has all of these words. These come close in meaning.');
});

const WARRANTY = 'Garantie Spülmaschine';

// Past what the page does with an answer it has just had.
const drawn = (page) => page.evaluate(() => new Promise((resolve) => { requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(resolve))); }));
const holdList = (page, q, held) => page.route('**/api/documents?*', async (route) => {
  if (new URL(route.request().url()).searchParams.get('q') === q) await held;
  await route.continue();
});
const listAsked = (page, q) => page.waitForRequest((r) => r.url().includes('/api/documents?') && new URL(r.url()).searchParams.get('q') === q);

test('an answer to older words that comes while the newer list is on its way is not taken for theirs', async ({ page }) => {
  const old = gate();
  const list = gate();
  await page.route('**/api/search/close*', async (route) => {
    if (route.request().postDataJSON().text !== WARRANTY) return route.continue();
    await old.held;
    await route.fulfill({ json: { state: 'ok', documents: [] } });
  });
  await holdList(page, HEATING, list.held);
  const box = await open(page);
  const first = page.waitForRequest('**/api/search/close*');
  await box.fill(WARRANTY);
  await first;
  const next = listAsked(page, HEATING);
  await box.fill(HEATING);
  await next;
  const answered = page.waitForResponse('**/api/search/close*');
  old.release();
  await (await answered).finished();
  await drawn(page);
  list.release();
  await expect(close(page).first()).toContainText('Home insurance renewal');
  await expect(panel(page).getByRole('option').first()).toHaveAttribute('aria-selected', 'true');
});

test('words that have been typed over are not sent when the list for them comes', async ({ page }) => {
  const list = gate();
  const read = gate();
  const earlier = 'cover if the heating';
  await holdList(page, earlier, list.held);
  await page.route('**/api/search/read?*', async (route) => {
    if (new URL(route.request().url()).searchParams.get('q') === HEATING) await read.held;
    await route.continue();
  });
  const requests = asked(page);
  const box = await open(page);
  const waiting = listAsked(page, earlier);
  await box.fill(earlier);
  await waiting;
  const reading = page.waitForRequest((r) => r.url().includes('/api/search/read?') && new URL(r.url()).searchParams.get('q') === HEATING);
  await box.fill(HEATING);
  await reading;
  const listed = page.waitForResponse((r) => r.url().includes('/api/documents?'));
  list.release();
  await (await listed).finished();
  await drawn(page);
  await box.press('Enter');
  read.release();
  await expect(close(page).first()).toContainText('Home insurance renewal');
  expect(requests).toEqual([HEATING]);
});

test('Next on a result goes on through the search it was opened from, also one answered before', async ({ page }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toContainText('Home insurance renewal');
  await (await searchBox(page)).fill(WARRANTY);
  await expect(close(page).first()).toContainText('Appliance warranty');
  await (await searchBox(page)).fill(HEATING);
  await expect(close(page).first()).toContainText('Home insurance renewal');
  await box.press('Enter');
  const ids = await close(page).evaluateAll((all) => all.map((el) => el.dataset.id));
  await close(page).first().dblclick();
  await expect(page.locator('.reader').first()).toBeVisible();
  await page.getByRole('button', { name: 'Next document' }).first().click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${ids[1]}\\b`));
});

test('a title corrected on a result’s own page is the one shown on the way back', async ({ page, standin }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  await box.press('Enter');
  const id = await close(page).first().getAttribute('data-id');
  await close(page).first().dblclick();
  await gone(page);
  const res = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { title: 'Boiler cover, corrected' } });
  expect(res.status()).toBe(200);
  await fetch(`${standin.info.control}/embeds`, { method: 'POST', signal: AbortSignal.timeout(10_000) });
  await page.goBack();
  await expect(page.locator(`#close .entry[data-id="${id}"]`)).toContainText('Boiler cover, corrected');
  expect(await sent(standin)).toEqual([]);
});

test('the row being read stays where it is while the list above it and what is close are brought up to date', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone shows no tick box until selecting');
  await both(page);
  await close(page).first().getByRole('checkbox').click();
  const ticked = await close(page).first().getAttribute('data-id');
  const id = await close(page).nth(1).getAttribute('data-id');
  const read = page.locator(`#close .entry[data-id="${id}"]`);
  // Low enough that only what is close is in sight.
  await page.setViewportSize({ width: 1440, height: 420 });
  // Room below, so that the end of the page does not move the row by itself.
  await page.evaluate(() => {
    const room = new CSSStyleSheet();
    room.replaceSync('#results { padding-bottom: 800px }');
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, room];
  });
  await read.evaluate((el) => scrollBy(0, el.getBoundingClientRect().top - 40));
  // Read in one go: an answer that comes meanwhile draws the row anew.
  const top = () => page.evaluate((doc) => document.querySelector(`#close .entry[data-id="${doc}"]`).getBoundingClientRect().y, id);
  let before = await top();

  // As when an upload has been filed and the list above is shorter for it.
  await page.route('**/api/documents?*', async (route) => {
    const answer = await (await route.fetch()).json();
    answer.documents.splice(-3);
    answer.next_cursor = '';
    await route.fulfill({ json: answer });
  });
  const count = await rows(page).count();
  await page.evaluate(async () => (await window.appModule('library/data.js')).filed());
  await expect(rows(page)).toHaveCount(count - 3);
  expect(Math.abs(await top() - before)).toBeLessThan(1);
  await page.unroute('**/api/documents?*');

  const again = gate();
  await page.route('**/api/search/close*', async (route) => { await again.held; await route.continue(); });
  const asking = page.waitForRequest('**/api/search/close*');
  await trash(page).click();
  await asking;
  await expect(page.locator('#results .more-row')).toContainText('Showing 60 of');
  before = await top();
  again.release();
  await expect(page.locator(`#close .entry[data-id="${ticked}"]`)).toHaveCount(0);
  expect(Math.abs(await top() - before)).toBeLessThan(1);
});

test('a document pressed in the panel is the one selected, in the order the person has', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s panel offers no documents');
  await open(page);
  await page.getByRole('button', { name: 'Sort: Newest' }).click();
  await page.getByRole('menuitemradio', { name: 'Oldest first' }).click();
  await expect(page.getByRole('button', { name: 'Sort: Oldest' })).toBeVisible();
  const box = await searchBox(page);
  const reply = page.waitForResponse((r) => r.url().includes('/api/search/read?'));
  await box.fill('pay');
  const [first] = (await (await reply).json()).documents;
  await panel(page).locator('.m-item.doc').first().click();
  await expect(panel(page)).toBeHidden();
  await expect(page.locator('#results .entry.current')).toHaveAttribute('data-id', String(first.id));
});

const asSomebody = async (context, standin, who) => context.addCookies([{ name: '__Host-archive', value: standin.info[who].session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);

test('the line under “Library” is as tall before what comes close as after, at every width', async ({ page, context, standin, isMobile }) => {
  test.skip(isMobile, 'the widths are all set here');
  let held = gate();
  await page.route('**/api/search/close*', async (route) => { await held.held; await route.continue(); });
  // Where the first row stands, which is what moves when the line above grows.
  const heights = async () => {
    const out = {};
    for (const width of [320, 390, 700, 900, 1060, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      out[width] = await page.evaluate(() => Math.round(document.querySelector('#results .entry[data-id]').getBoundingClientRect().top + scrollY));
    }
    return out;
  };
  for (const who of ['sam', 'alex']) {
    held = gate();
    await asSomebody(context, standin, who);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto('about:blank');
    const box = await open(page);
    await box.fill('pay');
    await expect(page.getByText('Looking for what comes close in meaning…')).toBeVisible();
    await box.press('Enter');
    const before = await heights();
    held.release();
    await expect(close(page).first()).toBeAttached();
    expect(await heights(), who).toEqual(before);
  }
});

test('a document moved out of reach leaves what is close in meaning, and does not come back with the words', async ({ page, context, standin, playwright }) => {
  const alex = await playwright.request.newContext({
    baseURL: standin.url, ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.alex.session}`, 'X-Archive': '1', Origin: standin.url },
  });
  await asSomebody(context, standin, 'sam');
  const box = await open(page);
  const mine = (await (await page.request.get('/api/me')).json()).collections.map((c) => c.id);
  const elsewhere = (await (await alex.get('/api/collections')).json()).collections.find((c) => !mine.includes(c.id));
  const move = async (id) => expect((await alex.patch(`/api/documents/${id}`, { data: { collection: elsewhere.id } })).status()).toBe(200);
  await box.fill(HEATING);
  await expect(close(page).nth(1)).toBeVisible();
  await box.press('Enter');
  const [first, second] = await close(page).evaluateAll((all) => all.map((el) => el.dataset.id));

  await move(first);
  // As when an upload has been filed: the list is fetched again with nothing said.
  await page.evaluate(async () => (await window.appModule('library/data.js')).filed());
  await expect(page.locator(`#close .entry[data-id="${first}"]`)).toHaveCount(0);

  await move(second);
  await (await searchBox(page)).fill(WARRANTY);
  await expect(close(page).first()).toContainText('Appliance warranty');
  const answered = page.waitForResponse('**/api/search/close*');
  await (await searchBox(page)).fill(HEATING);
  await answered;
  await expect(close(page).first()).toContainText('Home insurance');
  await expect(page.locator(`#close .entry[data-id="${second}"]`)).toHaveCount(0);
  await alex.dispose();
});

test('every word put right is said, also where the words became filters', async ({ page }) => {
  const box = await open(page);
  const note = page.locator('.search-note');
  await box.fill('the insurence');
  await expect(page.getByRole('button', { name: 'Remove Insurance' })).toBeVisible();
  await expect(note).toHaveText('No page says “insurence”. Showing “insurance”.');
  await box.fill('');
  await box.fill('warrenty dishwaser');
  await expect(note).toHaveText('No page says “warrenty” or “dishwaser”. Showing “warranty” and “dishwasher”.');
});

test('a reload sends nothing more to be heard by meaning, though the address holds only the words', async ({ page, standin }) => {
  const box = await open(page);
  await box.fill('when is the boiler service due');
  await expect(close(page).first()).toBeVisible();
  await box.press('Enter');
  const heard = await sent(standin);
  expect(heard).toHaveLength(1);
  const answered = page.waitForResponse('**/api/search/close*');
  await page.reload();
  await answered;
  await expect(close(page).first()).toBeVisible();
  expect(await sent(standin)).toEqual(heard);
});

test('with filters on, no page and no answer, the empty list still says meaning gave none', async ({ page, standin }) => {
  await standin.control('/ai', { embed: 'down' });
  await open(page);
  await page.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await (await searchBox(page)).fill('lagoon flamingo');
  await expect(page.locator('.empty')).toContainText('Some filters are on');
  await expect(page.locator('.empty')).toContainText('isn’t answering just now');
});

test('what was put right is no longer said once its filter has been taken off', async ({ page }) => {
  const box = await open(page);
  await box.fill('alex insurence');
  await expect(page.getByRole('button', { name: 'Remove Insurance' })).toBeVisible();
  await expect(page.locator('.search-note')).toContainText('insurance');
  await box.press('Enter');
  // The other filter of the same words stays.
  await page.getByRole('button', { name: 'Remove Insurance' }).click();
  await expect(page.getByRole('button', { name: 'Remove Alex' })).toBeVisible();
  await expect(page.locator('.search-note')).toHaveCount(0);
});

// To Activity and back to the bare Library, as its links do.
const elsewhereAndBack = async (page) => {
  await page.evaluate(() => { location.hash = '#/activity'; });
  await gone(page);
  await page.evaluate(() => { location.hash = '#/library'; });
};

test('a correction is still said after a reload and on the way back, while its filter stands', async ({ page }) => {
  const box = await open(page);
  await box.fill('the insurence');
  await expect(page.getByRole('button', { name: 'Remove Insurance' })).toBeVisible();
  await box.press('Enter');
  const note = page.locator('.search-note');
  await page.reload();
  await expect(note).toContainText('insurance');
  await elsewhereAndBack(page);
  await expect(note).toContainText('insurance');
});

test('a correction does not come back over what was picked by hand', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no filter rail');
  const box = await open(page);
  await box.fill('the insurence');
  await expect(page.locator('.search-note')).toContainText('insurance');
  await box.press('Enter');
  await page.getByRole('button', { name: 'Clear all' }).click();
  await elsewhereAndBack(page);
  await page.getByRole('complementary', { name: 'Filters' }).getByRole('button', { name: /^Sam\s*\d+$/ }).click();
  await expect(page.getByRole('button', { name: 'Remove Sam' })).toBeVisible();
  await expect(rows(page).first()).toBeVisible();
  await expect(page.locator('.search-note')).toHaveCount(0);
});

test('an answer asked for earlier that comes after a later one is dropped', async ({ page }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).nth(1)).toBeVisible();
  await box.press('Enter');
  const [first, second] = await close(page).evaluateAll((all) => all.map((el) => el.dataset.id));

  const old = gate();
  const fetched = gate();
  let asks = 0;
  await page.route('**/api/search/close*', async (route) => {
    if (asks++) return route.continue();
    // Answered before the second has gone, and kept back.
    const response = await route.fetch();
    fetched.release();
    await old.held;
    await route.fulfill({ response });
  });
  const filed = () => page.evaluate(async () => (await window.appModule('library/data.js')).filed());
  expect(await toTrash(page, first)).toBe(204);
  await filed();
  await fetched.held;
  expect(await toTrash(page, second)).toBe(204);
  await filed();
  await expect(page.locator(`#close .entry[data-id="${second}"]`)).toHaveCount(0);
  const late = page.waitForResponse('**/api/search/close*');
  old.release();
  await (await late).finished();
  await drawn(page);
  await expect(page.locator(`#close .entry[data-id="${second}"]`)).toHaveCount(0);
});

test('on a phone the line under "Library" says "in meaning" in full, clear of the buttons', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const box = await open(page);
  await box.fill('salary 2025');
  const more = page.locator('#results .sub .to-close');
  await expect(more.locator('.noun')).toBeVisible();
  const [button, tools] = await Promise.all([more.boundingBox(), page.locator('#results .lib-tools').boundingBox()]);
  expect(button.x + button.width).toBeLessThanOrEqual(tools.x);
});

const SERVICE = 'when is the boiler service due';
const nav = (page, name) => page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name });
// Searches for SERVICE and goes on to Activity; gives what was sent to be heard by then.
const searchedAndGone = async (page, standin) => {
  const box = await open(page);
  await box.fill(SERVICE);
  await expect(close(page).first()).toBeVisible();
  await box.press('Enter');
  const heard = await sent(standin);
  expect(heard).toHaveLength(1);
  await nav(page, 'Activity').click();
  await gone(page);
  return heard;
};

test('the search the menu brings back after a reload elsewhere sends nothing more', async ({ page, standin }) => {
  const heard = await searchedAndGone(page, standin);
  await page.reload();
  const answered = page.waitForResponse('**/api/search/close*');
  await nav(page, 'Library').click();
  await answered;
  await expect(close(page).first()).toBeVisible();
  expect(await sent(standin)).toEqual(heard);
});

test('an entry somebody else left opens without their words, and sends nothing of them', async ({ page, context, standin }) => {
  const heard = await searchedAndGone(page, standin);
  // As when another tab has signed out and somebody else has signed in there.
  await asSomebody(context, standin, 'sam');
  await page.reload();
  // Sam has no Activity, and is shown the Library in its place.
  await expect(rows(page).first()).toBeVisible();
  const listed = page.waitForRequest((r) => r.url().includes('/api/documents?'));
  await page.goBack();
  await listed;
  // The page left is still up beside the new one for a moment.
  await expect(page.locator('#results')).toHaveCount(1);
  await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('#q')).toHaveValue('');
  expect(await sent(standin)).toEqual(heard);
});

test('what somebody else searched and filtered goes from the entries they left, of the Library and of a document', async ({ page, context, standin }) => {
  const box = await open(page);
  await box.fill('invoice 2025');
  await expect(page.getByRole('button', { name: 'Remove 2025' })).toBeVisible();
  await box.press('Enter');
  const id = await rows(page).first().getAttribute('data-id');
  await page.goto(`/#/doc/${id}?q=boiler`);
  await gone(page);
  await nav(page, 'Activity').click();
  await expect(page).toHaveURL(/#\/activity$/);
  await asSomebody(context, standin, 'sam');
  await page.reload();
  await expect(rows(page).first()).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await page.goBack();
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.locator('#q')).toHaveValue('');
  await expect(page.getByRole('button', { name: /^Remove / })).toHaveCount(0);
});

test('a tab gone back to after somebody else signed in starts afresh, and sends nothing of the search left in it', async ({ page, context, standin }) => {
  const box = await open(page);
  await box.fill(SERVICE);
  await expect(close(page).first()).toBeVisible();
  await box.press('Enter');
  const heard = await sent(standin);
  const comeBack = async () => {
    const answered = page.waitForResponse('**/api/me');
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await (await answered).finished();
  };
  await page.evaluate(() => { window.stayed = true; });
  await comeBack();
  await drawn(page);
  expect(await page.evaluate(() => window.stayed)).toBe(true);
  await asSomebody(context, standin, 'sam');
  await comeBack();
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.getByRole('button', { name: 'Account: Sam' })).toBeVisible();
  expect(await page.evaluate(() => window.stayed)).toBeUndefined();
  await expect(rows(page).first()).toBeVisible();
  await expect(page.locator('#q')).toHaveValue('');
  expect(await sent(standin)).toEqual(heard);
});

test('the count of what comes close leaves the page where it is when the group is already in sight', async ({ page }) => {
  // Tall enough to show the group, and short enough to leave the page something to scroll.
  await page.setViewportSize({ width: 1440, height: 1270 });
  await page.goto('/#/library?q=passport');
  await expect(close(page)).toHaveCount(1);
  await expect(page.locator('#close .group-h')).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => document.documentElement.scrollHeight - innerHeight)).toBeGreaterThan(20);
  await page.locator('#results .sub .to-close').click();
  await page.evaluate(() => new Promise((resolve) => { setTimeout(resolve, 500); }));
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

// How far the group stands from where a scroll to it leaves it.
const offGroup = (page) => page.locator('#close').evaluate((el) => Math.abs(el.getBoundingClientRect().top - parseFloat(getComputedStyle(el).scrollMarginTop)));

test('the count of what comes close reaches the group past tiles not yet laid out', async ({ page }) => {
  await page.goto('/#/library?q=your+account&view=grid');
  await expect(page.locator('#results .sub .to-close')).toBeVisible();
  const before = await rows(page).count();
  await page.locator('.more-row button').click();
  await expect.poll(() => rows(page).count()).toBeGreaterThan(before);
  await page.evaluate(() => scrollTo(0, 0));
  await page.locator('#results .sub .to-close').click();
  await expect.poll(() => offGroup(page)).toBeLessThan(2);
});

test('a result close in meaning, under words with a further page, steps on through the close ones', async ({ page }) => {
  await page.goto('/#/library?q=your+account');
  await expect(close(page).first()).toBeVisible();
  await expect(page.locator('.more-row')).toBeVisible();
  const ids = await close(page).evaluateAll((all) => all.map((el) => el.dataset.id));
  await close(page).first().click();
  // A wide window selects on the first press.
  if (page.viewportSize().width >= 1400) await page.locator('.preview a', { hasText: 'Open' }).click();
  await gone(page);
  await page.getByRole('button', { name: 'Next document' }).first().click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${ids[1]}\\b`));
});
