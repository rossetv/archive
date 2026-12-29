const { test, expect } = require('./support/fixtures');
const { openDetails, searchBox } = require('./support/helpers');

// Each test has a stand-in of its own: it counts what was sent to be heard by meaning, and keeps vectors it has made.
test.use({ standinFlags: ['-attributes', 'library', '-docs', '120'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const finds = (page) => page.locator('.l-open .l-card:not(.l-find-under .l-card)');
const close = (page) => page.locator('.l-find-under .l-card');
const heading = (page) => page.locator('.l-find-head h1');
const line = (page) => page.locator('.l-find-line');
const quiet = (page) => page.locator('.l-find-quiet');
const HEATING = 'cover if the heating breaks';
const WARRANTY = 'Garantie Spülmaschine';
const SERVICE = 'when is the boiler service due';
const NO_ANSWER = 'Search by meaning isn’t answering just now.';
const LOOKING = 'Looking for what comes close in meaning…';

// A request kept back until it is let go, which makes certain what comes first.
const gate = () => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  return { held, release };
};

// The Library stands until the document has come, and going back before that visits nothing anew.
const gone = (page) => expect(page.locator('.l-frame')).toHaveCount(0);

const sent = async (standin) => (await fetch(`${standin.info.control}/embeds`, { signal: AbortSignal.timeout(10_000) })).json();

const open = async (page) => {
  await page.goto('/#/library');
  await expect(page.locator('.l-desk')).toBeAttached();
  return searchBox(page);
};

const asked = (page) => {
  const requests = [];
  page.on('request', (r) => { if (r.url().includes('/api/search/close')) requests.push(r.postDataJSON().text); });
  return requests;
};

const toDocument = async (page, id) => {
  await page.evaluate((doc) => { location.hash = `#/doc/${doc}`; }, id);
  await gone(page);
};

const filed = (page) => page.evaluate(async () => (await window.appModule('library/data.js')).filed());
// Past what the page does with an answer it has just had.
const drawn = (page) => page.evaluate(() => new Promise((resolve) => { requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(resolve))); }));
// As the page's own buttons do.
const change = (page, method, path, body) => page.evaluate(async ([m, p, b]) => { await (await window.appModule('api.js')).api[m](`/api/documents/${p}`, b); }, [method, path, body]);
const toTrash = (page, id) => change(page, 'post', `${id}/trash`);
const ids = (locator) => locator.evaluateAll((all) => all.map((el) => Number(el.dataset.id)));

test('words no page has together come close in meaning, quoted, and are kept for the way back', async ({ page }) => {
  const requests = asked(page);
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toContainText('Home insurance renewal');
  await expect(close(page).first()).toContainText('“Home emergency cover includes the boiler, plumbing and drains');
  await expect(page.locator('.l-find-lab')).toContainText(/^Close in meaning\d+$/);
  await expect(line(page)).toContainText('No page has all of these words. These come close in meaning, with the passage that does.');
  await expect(page).toHaveURL(/close=1/);

  await toDocument(page, (await ids(close(page)))[0]);
  await page.goBack();
  await expect(close(page).first()).toContainText('Home insurance renewal');
  expect(requests).toEqual([HEATING]);

  await page.reload();
  await expect(close(page).first()).toContainText('Home insurance renewal');
  expect(requests).toEqual([HEATING, HEATING]);
});

test('words of another language find the English papers', async ({ page }) => {
  const box = await open(page);
  await box.fill(WARRANTY);
  await expect(close(page).first()).toContainText('Appliance warranty');
});

test('what comes close goes under the finds, and moves no paper above it', async ({ page }) => {
  const held = gate();
  await page.route('**/api/search/close*', async (route) => { await held.held; await route.continue(); });
  const box = await open(page);
  await box.fill('salary 2025');
  const first = finds(page).first();
  await expect(first).toBeVisible();
  await expect(quiet(page)).toHaveText(LOOKING);
  // What the desk gives way with has ended.
  await page.waitForTimeout(800);
  const before = await first.boundingBox();
  await first.evaluate((el) => { el.kept = true; });
  held.release();
  await expect(close(page).filter({ hasText: 'Payslip' })).not.toHaveCount(0);
  expect(await first.boundingBox()).toEqual(before);
  expect(await first.evaluate((el) => el.kept)).toBe(true);
});

test('a search no page answers says it is looking, and one with nothing more close says that', async ({ page }) => {
  const held = gate();
  await page.route('**/api/search/close*', async (route) => { await held.held; await route.fulfill({ json: { state: 'ok', documents: [] } }); });
  const box = await open(page);
  await box.fill('xylophone zebra');
  await expect(quiet(page)).toHaveText(LOOKING);
  await expect(finds(page)).toHaveCount(0);
  held.release();
  await expect(page.locator('.l-find-none')).toContainText('No page says it or means it.');
  await (await searchBox(page)).fill('salary 2025');
  await expect(finds(page).first()).toBeVisible();
  await expect(quiet(page)).toHaveText('Nothing else comes close in meaning.');
});

test('the typed words are sent once, and nothing where filters or figures say it all', async ({ page, standin }) => {
  await open(page);
  // A phone puts its box away after Enter, so it is called up each time.
  const box = () => searchBox(page);
  for (const [typed, shown] of [['how much did I pay for water last year', /sender=\d/], ['ab', /q=ab/], ['20418 77', /q=20418/]]) {
    await (await box()).fill(typed);
    await expect(page).toHaveURL(shown);
    // Past the rest after which a search is sent.
    await page.waitForTimeout(1200);
    await (await box()).fill('');
  }
  expect(await sent(standin)).toEqual([]);

  await (await box()).pressSequentially('salary 2025', { delay: 60 });
  await expect(close(page).filter({ hasText: 'Payslip' })).not.toHaveCount(0);
  expect(await sent(standin)).toEqual(['salary']);
});

test('without a key nothing speaks of meaning', async ({ page }) => {
  await open(page);
  const status = await page.evaluate(async () => {
    const headers = { 'Content-Type': 'application/json', 'X-Archive': '1', 'X-Requested-With': 'XMLHttpRequest' };
    const now = await (await fetch('/api/settings/ai', { headers })).json();
    const body = JSON.stringify({ version: now.version, read: now.read, classify: now.classify, embed: { provider: '', model: '' } });
    return (await fetch('/api/settings/ai', { method: 'PUT', headers, body })).status;
  });
  expect(status).toBe(200);
  const requests = asked(page);
  const box = await searchBox(page);
  await box.fill('salary 2025');
  await expect(finds(page).first()).toBeVisible();
  await page.waitForTimeout(1200);
  await expect(page.locator('.l-find-under')).toBeEmpty();
  expect(requests).toEqual([]);
});

test('with no answer the words are searched all the same, and one line says so', async ({ page, standin }) => {
  await standin.control('/ai', { embed: 'down' });
  const box = await open(page);
  await box.fill(HEATING);
  await expect(quiet(page)).toHaveText(NO_ANSWER);
  await expect(close(page)).toHaveCount(0);
});

test('with no answer on the way back, what the person put in the Trash still leaves what is close in meaning', async ({ page, standin }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  const [opened, ...rest] = await ids(close(page));
  await toDocument(page, opened);
  await toTrash(page, opened);
  await page.route('**/api/search/close*', (route) => route.fulfill({ json: { state: 'silent', documents: [] } }));
  await fetch(`${standin.info.control}/embeds`, { method: 'POST', signal: AbortSignal.timeout(10_000) });
  const requests = asked(page);
  await page.goBack();
  await expect(close(page)).toHaveCount(rest.length);
  expect(await ids(close(page))).toEqual(rest);
  expect(requests).toEqual([HEATING]);
  expect(await sent(standin)).toEqual([]);
});

const asSomebody = async (context, standin, who) => context.addCookies([{ name: '__Host-archive', value: standin.info[who].session, domain: new URL(standin.url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);

test('nothing out of reach comes close', async ({ page, context, standin }) => {
  const found = async (who) => {
    await asSomebody(context, standin, who);
    const box = await open(page);
    await box.fill(HEATING);
    await expect(close(page).first()).toBeVisible();
    return ids(close(page));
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

test('a search reloaded has what is close in meaning again, asked for once', async ({ page, standin }) => {
  const requests = asked(page);
  const box = await open(page);
  await box.fill('salary 2025');
  const payslip = close(page).filter({ hasText: 'Payslip' });
  await expect(payslip).not.toHaveCount(0);
  await page.reload();
  await expect(payslip).not.toHaveCount(0);
  expect(requests).toEqual(['salary', 'salary']);
  expect(await sent(standin)).toEqual(['salary']);
});

test('the note promises a passage only where a paper quotes one', async ({ page }) => {
  await page.route('**/api/search/close*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    for (const d of body.documents) d.match = null;
    await route.fulfill({ response: res, json: body });
  });
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  await expect(line(page)).toContainText('These come close in meaning.');
  await expect(line(page)).not.toContainText('with the passage');
});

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

test('a title corrected on a result’s own page is the one shown on the way back', async ({ page, standin }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  const [id] = await ids(close(page));
  await toDocument(page, id);
  await change(page, 'patch', id, { title: 'Boiler cover, corrected' });
  await fetch(`${standin.info.control}/embeds`, { method: 'POST', signal: AbortSignal.timeout(10_000) });
  await page.goBack();
  await expect(page.locator(`.l-find-under .l-card[data-id="${id}"]`)).toContainText('Boiler cover, corrected');
  expect(await sent(standin)).toEqual([]);
});

test('a document moved out of reach does not come back with the words', async ({ page, context, standin, playwright, expectError }) => {
  const alex = await playwright.request.newContext({
    baseURL: standin.url, ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.alex.session}`, 'X-Archive': '1', Origin: standin.url },
  });
  await asSomebody(context, standin, 'sam');
  const box = await open(page);
  const mine = (await (await page.request.get('/api/me')).json()).collections.map((c) => c.id);
  const elsewhere = (await (await alex.get('/api/collections')).json()).collections.find((c) => !mine.includes(c.id));
  const move = async (id) => expect((await alex.patch(`/api/documents/${id}`, { data: { collection: elsewhere.id } })).status()).toBe(200);
  const card = (id) => page.locator(`.l-find-under .l-card[data-id="${id}"]`);
  await box.fill(HEATING);
  await expect(close(page).nth(1)).toBeVisible();
  const [first] = await ids(close(page));

  await move(first);
  // A picture of it not yet asked for is refused from here on.
  await expectError(404, `/api/documents/${first}/thumb`);
  await (await searchBox(page)).fill(WARRANTY);
  await expect(close(page).first()).toContainText('Appliance warranty');
  const answered = page.waitForResponse('**/api/search/close*');
  await (await searchBox(page)).fill(HEATING);
  await answered;
  await expect(close(page).first()).toContainText('Home insurance');
  await expect(card(first)).toHaveCount(0);
  await alex.dispose();
});

test('a reload sends nothing more to be heard by meaning, though the address holds only the words', async ({ page, standin }) => {
  const box = await open(page);
  await box.fill(SERVICE);
  await expect(close(page).first()).toBeVisible();
  const heard = await sent(standin);
  expect(heard).toHaveLength(1);
  const answered = page.waitForResponse('**/api/search/close*');
  await page.reload();
  await answered;
  await expect(close(page).first()).toBeVisible();
  expect(await sent(standin)).toEqual(heard);
});

test('a link to a search by meaning shows what comes close, also once one of them is put in the Trash on its page', async ({ page }) => {
  await page.goto(`/#/library?q=${encodeURIComponent(HEATING)}&close=1`);
  await expect(close(page).first()).toContainText('Home insurance renewal');
  const [first, ...rest] = await ids(close(page));
  await toDocument(page, first);
  await openDetails(page);
  await page.getByRole('button', { name: 'Move to Trash' }).click();
  await expect.poll(() => ids(close(page))).toEqual(rest);
});

test('with filters on, no page and no answer, what is said still says meaning gave none', async ({ page, standin }) => {
  await standin.control('/ai', { embed: 'down' });
  await page.goto('/#/library?year=2025');
  await expect(finds(page).first()).toBeAttached();
  await (await searchBox(page)).fill('lagoon flamingo');
  await expect(heading(page)).toHaveText('Nothing says “lagoon flamingo”');
  await expect(page.locator('.l-find-none')).toContainText('isn’t answering just now');
});

// Each paper close in meaning and where it stands.
const lying = (page) => close(page).evaluateAll((all) => all.map((el) => { const r = el.getBoundingClientRect(); return [el.dataset.id, r.x, r.y].map(Math.round).join(); }));

// The list as it is asked for again when an upload has been filed, and what is drawn of it.
async function news(page) {
  const listed = page.waitForResponse((r) => r.url().includes('/api/documents?'));
  await filed(page);
  await (await listed).finished();
  await drawn(page);
}

test('a paper with the words that comes while only close ones are up waits, and moves none of them', async ({ page, standin }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).first()).toBeVisible();
  // What the desk gives way with has ended.
  await page.waitForTimeout(800);
  const before = await lying(page);
  const near = await ids(close(page));
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const other = documents.find((d) => !near.includes(d.id)).id;
  const res = await page.request.patch(`/api/documents/${other}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { title: HEATING } });
  expect(res.status()).toBe(200);
  await news(page);
  expect(await lying(page)).toEqual(before);
  await expect(finds(page)).toHaveCount(0);
  await page.reload();
  await expect(page.locator(`.l-open .l-card[data-id="${other}"]`).first()).toBeVisible();
  await expect(finds(page)).toHaveCount(1);
});

test('a paper that comes closer in meaning than one that is up waits until the search is made again', async ({ page }) => {
  let come = false;
  await page.context().route(/\/api\/documents\/9001\/(thumb|pages\/)/, (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/search/close*', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    if (come) json.documents.splice(1, json.documents.length - 1, { ...json.documents[1], id: 9001, title: 'Just in' });
    await route.fulfill({ response, json });
  });
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).nth(1)).toBeVisible();
  await page.waitForTimeout(800);
  const before = await lying(page);
  const requests = asked(page);
  come = true;
  await news(page);
  await page.waitForTimeout(300);
  expect(await lying(page)).toEqual(before);
  expect(requests).toEqual([]);
  await page.reload();
  await expect(close(page).filter({ hasText: 'Just in' })).toBeVisible();
});

test('an answer asked for earlier that comes after a later one is dropped', async ({ page }) => {
  const box = await open(page);
  await box.fill(HEATING);
  await expect(close(page).nth(1)).toBeVisible();
  const [first, second] = await ids(close(page));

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
  const card = page.locator(`.l-find-under .l-card[data-id="${second}"]`);
  await toTrash(page, first);
  await filed(page);
  await fetched.held;
  await toTrash(page, second);
  await filed(page);
  await expect(card).toHaveCount(0);
  const late = page.waitForResponse('**/api/search/close*');
  old.release();
  await (await late).finished();
  await drawn(page);
  await expect(card).toHaveCount(0);
});

test('a tab gone back to after somebody else signed in starts afresh, and sends nothing of the search left in it', async ({ page, context, standin, expectError }) => {
  const picture = (request) => request.url().match(/\/api\/documents\/\d+\/(thumb|pages\/\d+)/)?.[0];
  const coming = new Set();
  page.on('request', (r) => { if (picture(r)) coming.add(r); });
  page.on('requestfinished', (r) => coming.delete(r));
  const box = await open(page);
  await box.fill(SERVICE);
  await expect(close(page).first()).toBeVisible();
  const heard = await sent(standin);
  const comeBack = async () => {
    const answered = page.waitForResponse('**/api/me');
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await (await answered).finished();
  };
  // The first person's page is refused a picture that reaches the server as the second, until it is told of the change.
  const refusable = [...coming];
  const asks = (r) => { if (picture(r)) refusable.push(r); };
  page.on('request', asks);
  page.on('response', (r) => { if (r.url().endsWith('/api/me')) page.off('request', asks); });
  await asSomebody(context, standin, 'sam');
  await comeBack();
  for (const request of refusable) await expectError(404, picture(request));
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.getByRole('button', { name: 'Account: Sam' })).toBeVisible();
  await expect(page.locator('#q')).toHaveValue('');
  await expect(page.locator('.l-open')).not.toContainText('boiler');
  expect(await sent(standin)).toEqual(heard);
});

test.describe('with the whole page', () => {
  test('with no answer, a search that becomes a filter alone still says so, until it is cleared', async ({ page, standin }) => {
    await standin.control('/ai', { embed: 'down' });
    const box = await open(page);
    await box.fill('invoice embarrassing');
    await expect(page.getByRole('button', { name: 'Take off Invoice' })).toBeVisible();
    await expect(quiet(page)).toHaveText(NO_ANSWER);
    await page.getByRole('button', { name: 'Clear search' }).first().click();
    await expect(page).toHaveURL(/#\/library$/);
  });

  test('a correction is said where the words became filters, until its filter is taken off', async ({ page }) => {
    const box = await open(page);
    await box.fill('alex insurence');
    await expect(line(page)).toContainText('No page says “insurence”. Showing “insurance”.');
    await page.reload();
    await expect(line(page)).toContainText('insurance');
    // The other filter of the same words stays.
    await page.getByRole('button', { name: 'Take off Insurance' }).click();
    // A face on its own is told by the heading, with no chip to speak of.
    await expect(page.locator('.l-find-head h1')).toHaveText('Alex’s papers');
    await expect(page).toHaveURL(/person=/);
    await expect(line(page)).not.toContainText(/insurence|Understood as/);
  });

  test('a correction outlasts a reload that loses what the page kept only as it went', async ({ page }) => {
    const box = await open(page);
    await box.fill('alex insurence');
    await expect(line(page)).toContainText('Showing “insurance”.');
    await expect(page).toHaveURL(/person=/);
    // As browsers do with what a history entry was given late, and may do with what is stored on leaving.
    await page.evaluate(() => addEventListener('pagehide', (e) => e.stopImmediatePropagation(), true));
    await page.addInitScript(() => history.replaceState(null, ''));
    await page.reload();
    await expect(line(page)).toContainText('No page says “insurence”. Showing “insurance”.');
  });

  test('Enter ahead of the answer leaves the keyboard on the first paper once it comes', async ({ page, isMobile }) => {
    test.skip(isMobile, 'a touch keyboard goes away at Enter, and nothing takes the focus');
    const held = gate();
    await page.route('**/api/search/close*', async (route) => { await held.held; await route.continue(); });
    const box = await open(page);
    await box.fill(HEATING);
    await box.press('Enter');
    await expect(page.locator('.l-open')).not.toHaveAttribute('aria-busy');
    held.release();
    await expect(close(page).first()).toBeFocused();
  });
});
