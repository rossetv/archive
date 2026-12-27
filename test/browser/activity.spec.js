const { test, expect } = require('./support/fixtures');
const { addDocument, newPDF, filed } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');

test('a new document opens from Activity', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeVisible();
  await noSidewaysScroll(page);
  await page.getByRole('link', { name: title }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

test('a document the AI refused is in the pile, and Retry all files it, leaving a doubted one', async ({ page, standin }) => {
  const file = newPDF(standin);
  let id;
  await standin.control('/ai', { mode: 'error400' });
  try {
    const added = await page.request.post('/api/documents', { headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: file } });
    id = (await added.json()).results[0].document_id;
    expect((await filed(page, id)).status).toBe('needs');
  } finally {
    await standin.control('/ai', { mode: 'ok' });
  }

  await page.goto('/#/activity');
  const asked = page.waitForRequest('**/api/bulk');
  await page.getByRole('button', { name: 'Retry all' }).click();
  // The seeded document waits on a doubt, which reading again would pay to ask about twice.
  expect((await asked).postDataJSON()).toEqual({ op: 'rerun', what: 'retry', ids: [id] });
  await expect(page.locator('.toasts')).toContainText('Trying 1 document again');
  await expect(page.getByRole('button', { name: 'Retry all' })).toHaveCount(0);
  expect((await filed(page, id)).status).toBe('ready');
});

test.describe('someone who may only view, after an update', () => {
  test.use({ user: 'robin' });
  test.afterEach(({ page }) => page.unrouteAll({ behavior: 'ignoreErrors' }));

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
    const show = page.getByRole('button', { name: 'Show in the Library' });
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
    await expect(page.getByText('Someone who may edit can settle it')).toBeVisible();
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
    await expect(page.getByRole('button', { name: 'Show in the Library' })).toBeVisible();
    await expect(page.getByRole('button', { name: /^Review|Retry all/ })).toHaveCount(0);
    await expect(page.getByRole('navigation').getByLabel(/waiting/)).toHaveCount(0);
  });
});

const at = (time, day = '05') => new Date(`2026-01-${day}T${time}:00`).toISOString();
const edit = (id, time, more) => ({ at: at(time), change: { id, at: at(time), what: `Change ${id}`, documents: 0, who: 'Alex', claude: false, undo: `/api/changes/${id}/undo`, ...more } });
const letter = (id, time, day) => ({ at: at(time, day), document: { id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'ready', pages: 1, added_at: at(time, day) } });

// Activity with made-up entries, which a test may change between two looks, cut as the server cuts them.
async function answer(page, entries, more) {
  const server = { entries, more, asked: [] };
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route(/\/api\/activity(\?|$)/, (route) => {
    const asks = new URL(route.request().url()).searchParams;
    const show = asks.get('show') || 'all';
    const count = Number(asks.get('count') || 30);
    server.asked.push([show, count]);
    const of = server.entries.filter((e) => show === 'all' || (show === 'changes') === !!e.change);
    return route.fulfill({ json: { processing: [], needs_look: [], held: [], warnings: [], rules_need: [], processing_total: 0, needs_look_total: 0, ...server.more,
      lately: { entries: of.slice(0, count), more: of.length > count, changes: true } } });
  });
  return server;
}

const groups = (page) => page.locator('button.chg-line .what');

test('a document between two changes does not split their line, and another person’s change does', async ({ page }) => {
  await answer(page, [edit('a', '11:20'), letter(1, '11:19'), edit('b', '11:12'), edit('c', '11:11', { who: 'Sam' }), edit('d', '11:10'), edit('e', '10:59')]);
  await page.goto('/#/activity');
  await expect(groups(page)).toHaveText(['2 changes in Settings']);
  await expect(page.locator('button.chg-line span.s')).toHaveText('Alex · 11:12 to 11:20');
  // By another, between them; and more than ten minutes apart.
  await expect(page.locator('[data-change]')).toHaveText([/Change c/, /Change d/, /Change e/]);
});

test('the three buttons choose what the list holds', async ({ page }) => {
  await answer(page, [edit('a', '11:00'), letter(1, '10:00')], { processing: [{ id: 2, file: 'arriving.pdf', status: 'processing', added_at: at('12:00') }], processing_total: 1 });
  await page.goto('/#/activity');
  const rows = page.locator('.entry, [data-change]');
  await expect(rows).toHaveText([/arriving\.pdf/, /Change a/, /Letter 1/]);
  await page.getByRole('button', { name: 'Documents', exact: true }).click();
  await expect(rows).toHaveText([/arriving\.pdf/, /Letter 1/]);
  await expect(page.getByRole('button', { name: 'Documents', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await page.getByRole('button', { name: 'Changes', exact: true }).click();
  await expect(rows).toHaveText([/Change a/]);
});

test('"Show older" adds below what was there, which stays where it stood', async ({ page }) => {
  const server = await answer(page, Array.from({ length: 40 }, (_, i) => letter(100 + i, '10:00')));
  await page.goto('/#/activity');
  const older = page.getByRole('button', { name: 'Show older' });
  await older.scrollIntoViewIfNeeded();
  const last = page.getByRole('link', { name: /Letter 129/ });
  const top = () => last.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const before = await top();
  await older.focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('a.entry')).toHaveCount(40);
  expect(await top()).toBe(before);
  await expect(older).toHaveCount(0);
  await expect(page.getByRole('link', { name: /Letter 130/ })).toBeFocused();
  expect(server.asked.at(-1)).toEqual(['all', 60]);
});

test('a day with nothing to do says so, above today’s document', async ({ page }) => {
  await answer(page, [letter(1, '09:00')]);
  await page.goto('/#/activity');
  await expect(page.locator('#page .quiet + section h2')).toHaveText('Lately');
  await expect(page.getByRole('link', { name: /Letter 1/ })).toBeVisible();
});
