const { test, expect } = require('./support/fixtures');
const { addDocument, newPDF, filed } = require('./support/documents');
const { noSidewaysScroll } = require('./support/helpers');
const { answerFirstPages, endsSession, signIn, signOutFromMenu } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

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
const edit = (id, time, more) => ({ at: at(time), change: { id, at: at(time), what: `Change ${id}`, documents: 0, who: 'Alex', maker: 1, claude: false, undo: `/api/changes/${id}/undo`, ...more } });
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
  await answer(page, [edit('a', '11:20'), letter(1, '11:19'), edit('b', '11:12'), edit('c', '11:11', { maker: 2 }), edit('d', '11:10'), edit('e', '10:59')]);
  await page.goto('/#/activity');
  await expect(groups(page)).toHaveText(['2 changes in Settings']);
  await expect(page.locator('button.chg-line span.s')).toHaveText('Alex · 11:12 to 11:20');
  // By another of the same name, between them; and more than ten minutes apart.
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

const entries = (page) => page.locator('.sect[data-key="lately"] [data-key="list"] > *');
const topOf = (locator) => locator.evaluate((el) => el.getBoundingClientRect().top);

// Activity with older entries loaded, and a document far down it standing in the lower half of the screen.
async function farDown(page) {
  await page.goto('/#/activity');
  await expect(page.getByRole('button', { name: 'Show older' })).toBeVisible();
  const before = await entries(page).count();
  await page.getByRole('button', { name: 'Show older' }).click();
  await expect.poll(() => entries(page).count()).toBeGreaterThan(before);
  const link = page.locator('.sect[data-key="lately"] a.entry').nth(before + 5);
  await link.evaluate((el) => scrollBy(0, el.getBoundingClientRect().top - innerHeight * 0.6));
  return { link, count: await entries(page).count(), top: await topOf(link) };
}

async function stands(page, { link, count, top }) {
  await expect(entries(page)).toHaveCount(count);
  await expect.poll(async () => Math.abs(await topOf(link) - top)).toBeLessThan(2);
}

test('Back from a document finds Activity as it was left, older entries and all', async ({ page }) => {
  const left = await farDown(page);
  // Until the document is drawn, a copy of Activity is still on screen.
  const drawn = async () => {
    await expect(page).toHaveURL(/#\/doc\/\d+$/);
    await expect(entries(page)).toHaveCount(0);
  };
  await left.link.click();
  await drawn();
  await page.goBack();
  await stands(page, left);
  await page.goForward();
  await drawn();
  await page.goBack();
  await stands(page, left);
});

test('the menu opens Activity fresh with All, while Back and a reload bring it back as it was', async ({ page }) => {
  const nav = page.getByRole('navigation', { name: 'Main' });
  const chip = (name) => page.getByRole('button', { name, exact: true });
  const scrolled = () => page.evaluate(() => scrollY);
  const narrowed = async () => {
    await expect(chip('Documents')).toHaveAttribute('aria-pressed', 'true');
    await expect.poll(scrolled).toBeGreaterThan(500);
  };
  const fresh = async () => {
    await expect(chip('All')).toHaveAttribute('aria-pressed', 'true');
    await expect.poll(scrolled).toBe(0);
  };
  await page.goto('/#/activity');
  await chip('Documents').click();
  await expect(chip('Documents')).toHaveAttribute('aria-pressed', 'true');
  await page.evaluate(() => scrollTo(0, 600));
  await nav.getByRole('link', { name: 'Library' }).click();
  await expect(page).toHaveURL(/#\/library$/);
  await page.goBack();
  await narrowed();
  await page.reload();
  await narrowed();
  await nav.getByRole('link', { name: 'Library' }).click();
  await expect(page).toHaveURL(/#\/library$/);
  await nav.getByRole('link', { name: 'Activity' }).click();
  await fresh();
  // What is seen now is what a later Back returns to, also to the earlier visit.
  await page.goBack();
  await page.goBack();
  await expect(page).toHaveURL(/#\/activity$/);
  await fresh();
});

test('left at the very top, Activity comes back at the top, with what has arrived since', async ({ page }) => {
  const server = await answer(page, Array.from({ length: 20 }, (_, i) => letter(100 + i, '10:00')));
  await page.goto('/#/activity');
  await expect(page.getByRole('link', { name: /Letter 100/ })).toBeVisible();
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Library' }).click();
  // Gone once the Library is drawn, not as soon as the address says so.
  await expect(page.locator('a.entry')).toHaveCount(0);
  server.entries = [letter(1, '11:00'), letter(2, '11:00'), letter(3, '11:00'), ...server.entries];
  await page.goBack();
  await expect(page.getByRole('link', { name: /Letter 1\b/ })).toBeInViewport();
  // Rows are put back where they stood over a few frames.
  await page.evaluate(() => new Promise((done) => { let n = 6; const next = () => (n-- ? requestAnimationFrame(next) : done()); next(); }));
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('pressed on Activity, the menu goes to the top with All', async ({ page }) => {
  await page.goto('/#/activity');
  await page.getByRole('button', { name: 'Documents', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Documents', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await page.evaluate(() => scrollTo(0, 600));
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Activity' }).click();
  await expect(page.getByRole('button', { name: 'All', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(0);
});

test('Back from a held email finds Activity as it was left', async ({ page, standin }) => {
  const subject = `Statement ${Date.now()}`;
  await standin.control('/mail', { from: 'robin@example.net', subject });
  await expect.poll(async () => (await (await page.request.get('/api/activity')).json()).held.map((m) => m.subject)).toContain(subject);
  await farDown(page);
  const link = page.getByRole('link', { name: subject });
  await link.evaluate((el) => scrollBy(0, el.getBoundingClientRect().top - innerHeight * 0.4));
  const left = { link, count: await entries(page).count(), top: await topOf(link) };
  await link.click();
  await expect(page).toHaveURL(/#\/activity\/\d+$/);
  await expect(entries(page)).toHaveCount(0);
  await page.goBack();
  await stands(page, left);
  // The email's own way back is one too.
  await link.click();
  await expect(entries(page)).toHaveCount(0);
  await page.locator('.letter-back').click();
  await stands(page, left);
});

test.describe('after signing out', () => {
  test.use({ ownStandin: true });

  test('the next person finds nothing of where Activity was left', async ({ page, standin, expectError }) => {
    const kept = () => page.evaluate(() => sessionStorage.getItem('archive-activity'));
    await answerFirstPages(page);
    await farDown(page);
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Library' }).click();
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
