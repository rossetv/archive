const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// The card as it is for the given counts, made of real documents told apart by their state.
async function showCard(page, { arriving, needs }) {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  const processing = documents.slice(0, arriving).map((d) => ({ ...d, status: 'processing' }));
  const needsLook = documents.slice(arriving, arriving + needs).map((d) => ({ ...d, status: 'needs' }));
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing, processing_total: arriving, needs_look: needsLook, needs_look_total: needs },
  }));
  await page.goto('/#/library');
  return { card: page.getByRole('region', { name: 'Arriving and needing a look' }), processing, needsLook };
}

test('arriving documents come first in the card', async ({ page }) => {
  const { card, processing } = await showCard(page, { arriving: 1, needs: 5 });
  await expect(card).toContainText('1 arriving · 5 need a look');
  await expect(card.locator('.entry')).toHaveCount(4);
  await expect(card.locator('.entry').first()).toHaveAttribute('data-id', String(processing[0].id));
  await expect(card.getByRole('button', { name: 'Show 2 more' })).toBeVisible();
  await noSidewaysScroll(page);
});

test('with nothing arriving the card is one line and the documents stay in the list', async ({ page }) => {
  const { card, needsLook } = await showCard(page, { arriving: 0, needs: 1 });
  await expect(card).toContainText('1 needs a look');
  await expect(card).not.toContainText('arriving');
  await expect(card.locator('.entry')).toHaveCount(0);
  await expect(page.locator(`#results .entry[data-id="${needsLook[0].id}"]`)).toHaveCount(1);
  await noSidewaysScroll(page);
  const filtered = page.waitForRequest((r) => r.url().includes('/api/documents?') && new URL(r.url()).searchParams.get('status') === 'needs');
  await card.getByRole('button', { name: 'Show documents that need a look' }).click();
  await filtered;
  await expect(card).toHaveCount(0);
});

test('the card leads into going through the documents that need a look', async ({ page }) => {
  const { card } = await showCard(page, { arriving: 0, needs: 2 });
  await card.getByRole('button', { name: 'Review 2' }).click();
  await expect(page).toHaveURL(/#\/review/);
  await expect(page.getByRole('button', { name: 'Leave review' })).toBeVisible();
  await page.getByRole('button', { name: 'Leave review' }).click();
  await expect(page).toHaveURL(/#\/library$/);
});

test('the keyboard stays on Show more when the number on it changes', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  const processing = documents.slice(0, 4).map((d) => ({ ...d, status: 'processing' }));
  let total = 6;
  await page.route('**/api/arrivals', (route) => route.fulfill({ json: { processing, processing_total: total, needs_look: [], needs_look_total: 0 } }));
  await page.goto('/#/library');
  await page.getByRole('button', { name: 'Show 2 more' }).focus();
  total = 7;
  // Coming back to the page asks again at once.
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(page.getByRole('button', { name: 'Show 3 more' })).toBeFocused();
});

test('the keyboard stays on Review when the number on it changes', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  const processing = documents.slice(0, 1).map((d) => ({ ...d, status: 'processing' }));
  const needsLook = documents.slice(1, 3).map((d) => ({ ...d, status: 'needs' }));
  let needs = 2;
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing, processing_total: 1, needs_look: needsLook.slice(0, needs), needs_look_total: needs },
  }));
  await page.goto('/#/library');
  await page.getByRole('button', { name: 'Review 2' }).focus();
  needs = 1;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(page.getByRole('button', { name: 'Review 1' })).toBeFocused();
});

// Arrivals as answered at each asking, over the real list: change what comes, then look again.
async function changingArrivals(page, needs) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const needsLook = documents.slice(-needs - 2, -2).map((d) => ({ ...d, status: 'needs' }));
  const now = { processing: [] };
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: {
      processing: now.processing, processing_total: now.processing.length,
      needs_look: needs ? needsLook : [], needs_look_total: needs,
    },
  }));
  await page.goto('/#/library');
  const row = page.locator('#results section.group .entry').first();
  await expect(row).toBeVisible();
  const top = () => row.evaluate((el) => el.getBoundingClientRect().top);
  const before = await top();
  const look = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  const arriving = documents.slice(-2).map((d) => ({ ...d, status: 'processing' }));
  return { now, look, arriving, card: page.locator('#results .arrivals'), stillThere: async () => expect(await top()).toBe(before) };
}

for (const needs of [8, 0]) {
  test(`arrivals that land while the list is read do not push its rows, with ${needs} needing a look`, async ({ page }) => {
    const { now, look, arriving, card, stillThere } = await changingArrivals(page, needs);
    const asked = () => page.waitForResponse(/\/api\/documents\?/);
    now.processing = arriving;
    let done = asked();
    await look();
    await done;
    await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
    if (needs) await expect(card).toContainText('2 arriving · 8 need a look');
    await stillThere();
    now.processing = [];
    done = asked();
    await look();
    await done;
    if (needs) await expect(card).not.toContainText('arriving');
    await stillThere();
  });
}

test('nor do they on the narrowest phone, whatever the card comes to say', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 700 });
  const { now, look, arriving, card, stillThere } = await changingArrivals(page, 8);
  for (const [processing, words] of [[arriving, '2 arriving · 8 need a look'], [[], '8 need a look']]) {
    now.processing = processing;
    await look();
    await expect(card).toContainText(words);
    await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
    await stillThere();
  }
});

test('a card that has settled holds its place, and takes what arrives next without moving a row', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const arriving = documents.slice(-2).map((d) => ({ ...d, status: 'processing' }));
  const now = { processing: arriving };
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing: now.processing, processing_total: now.processing.length, needs_look: [], needs_look_total: 0 },
  }));
  await page.goto('/#/library');
  const card = page.locator('#results .arrivals');
  await expect(card.locator('.entry')).toHaveCount(2);
  const row = page.locator('#results section.group .entry').first();
  const before = await row.evaluate((el) => el.getBoundingClientRect().top);
  const look = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  for (const [processing, words] of [[[], 'All settled'], [arriving, '2 arriving']]) {
    now.processing = processing;
    await look();
    await expect(card).toContainText(words);
    expect(await row.evaluate((el) => el.getBoundingClientRect().top)).toBe(before);
  }
  // The room is held for this width only.
  now.processing = [];
  await look();
  await expect(card).toContainText('All settled');
  const tall = (await card.boundingBox()).height;
  await page.setViewportSize({ width: page.viewportSize().width + 200, height: page.viewportSize().height });
  await expect.poll(async () => (await card.boundingBox()).height).toBeLessThan(tall / 2);
});

test('coming back to what needs a look since shows the card, as one line', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const now = { needs: 0 };
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: {
      processing: now.needs ? [{ ...documents.at(-1), status: 'processing' }] : [], processing_total: now.needs ? 1 : 0,
      needs_look: documents.slice(-4, -1).slice(0, now.needs).map((d) => ({ ...d, status: 'needs' })), needs_look_total: now.needs,
    },
  }));
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
  now.needs = 3;
  await page.goBack();
  const card = page.locator('#results .arrivals');
  await expect(card).toContainText('1 arriving · 3 need a look');
  await expect(card.getByRole('button', { name: 'Review 3' })).toBeVisible();
  await expect(card.locator('.entry')).toHaveCount(0);
  const filtered = page.waitForRequest((r) => r.url().includes('/api/documents?') && new URL(r.url()).searchParams.getAll('status').includes('processing'));
  await card.getByRole('button', { name: 'Show arriving documents' }).click();
  // Newest added first: what is still unread has no date, and any order by date would put it last.
  expect(new URL((await filtered).url()).searchParams.get('sort')).toBe('added');
});

test('a file added in another tab brings the card to a Library already open', async ({ page, context }) => {
  const { now, arriving, card } = await changingArrivals(page, 0);
  const own = arriving[0];
  const other = await context.newPage();
  await other.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ json: { results: [{ document_id: own.id }] } }) : route.fallback()));
  await other.goto('/#/settings/account');
  await expect(other.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
  now.processing = [own];
  await other.evaluate(() => dispatchEvent(new CustomEvent('archive:upload', { detail: { files: [new File(['%PDF'], 'own.pdf')] } })));
  await expect(card).toContainText('1 arriving');
});

test('one\u2019s own upload brings the card as one line, without moving the rows being read', async ({ page }) => {
  const { now, look, arriving, card } = await changingArrivals(page, 0);
  const [others, own] = arriving;
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ json: { results: [{ document_id: own.id }] } }) : route.fallback()));
  await page.evaluate(() => scrollTo(0, 600));
  const id = await page.locator('#results .entry').evaluateAll((els) => els.find((el) => el.getBoundingClientRect().top > 100).dataset.id);
  const top = () => page.locator(`#results .entry[data-id="${id}"]`).evaluate((el) => el.getBoundingClientRect().top);
  // What came by another way waits until the person comes back.
  now.processing = [others];
  const asked = page.waitForResponse(/\/api\/documents\?/);
  await look();
  await asked;
  await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
  await expect(card).toHaveCount(0);
  const before = await top();
  now.processing = [own];
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:upload', { detail: { files: [new File(['%PDF'], 'own.pdf')] } })));
  await expect(card).toContainText('1 arriving');
  await expect(card.getByRole('button', { name: 'Show arriving documents' })).toBeVisible();
  await expect(card.locator('.entry')).toHaveCount(0);
  await expect.poll(async () => Math.abs(await top() - before)).toBeLessThanOrEqual(1);
  await noSidewaysScroll(page);
});

test('Show stays on an open card once nothing is arriving', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  const now = { arriving: 1, needs: 2 };
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: {
      processing: documents.slice(0, now.arriving).map((d) => ({ ...d, status: 'processing' })), processing_total: now.arriving,
      needs_look: documents.slice(1, 1 + now.needs).map((d) => ({ ...d, status: 'needs' })), needs_look_total: now.needs,
    },
  }));
  const look = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await page.goto('/#/library');
  const card = page.locator('#results .arrivals');
  await expect(card.locator('.entry')).toHaveCount(3);
  now.arriving = 0;
  await look();
  await expect(card).not.toContainText('arriving');
  const show = card.getByRole('button', { name: 'Show documents that need a look' });
  await expect(show).toBeVisible();
});

test('the keyboard stays on Show when its name changes', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  let arriving = 0;
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: {
      processing: documents.slice(0, arriving).map((d) => ({ ...d, status: 'processing' })), processing_total: arriving,
      needs_look: documents.slice(1, 3).map((d) => ({ ...d, status: 'needs' })), needs_look_total: 2,
    },
  }));
  await page.goto('/#/library');
  await page.getByRole('button', { name: 'Show documents that need a look' }).focus();
  arriving = 1;
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(page.getByRole('button', { name: 'Show arriving documents' })).toBeFocused();
});

for (const [news, send] of [
  ['another tab', () => new BroadcastChannel('archive-added').postMessage([])],
  ['this tab', () => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] }))],
]) {
  test(`news of an upload from ${news} does not cut short a Show more on its way`, async ({ page }) => {
    await page.route('**/library/state.js', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, body: (await response.text()).replace(/PAGE = \d+/, 'PAGE = 3') });
    });
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route(/\/api\/documents\?.*cursor=/, async (route) => { await held; await route.fallback().catch(() => {}); });
    await page.goto('/#/library');
    const rows = page.locator('#results section.group .entry');
    const asked = page.waitForRequest(/cursor=/);
    await page.getByRole('button', { name: 'Show 3 more' }).click();
    await asked;
    // A second listener, made after the Library's, hears the news after it.
    await page.evaluate(`new Promise((heard) => {
      const after = new BroadcastChannel('archive-added');
      after.onmessage = () => heard();
      (${send})();
      if ('${news}' === 'this tab') heard();
    })`);
    release();
    await expect(rows).toHaveCount(6);
  });
}

test('the order Show gave goes when the Library tab or Clear all takes its filters off', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing: documents.slice(0, 6).map((d) => ({ ...d, status: 'processing' })), processing_total: 6, needs_look: [], needs_look_total: 0 },
  }));
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Sort: / }).click();
  await page.getByRole('menuitemradio', { name: 'Title A–Z' }).click();
  await expect(page).toHaveURL(/sort=title/);
  const show = page.getByRole('button', { name: 'Show 2 more' });
  await show.click();
  await expect(page).toHaveURL(/status=processing.*sort=added/);
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Library' }).click();
  await expect(page).toHaveURL(/#\/library\?sort=title$/);
  await page.goBack();
  await expect(page).toHaveURL(/status=processing.*sort=added/);
  await page.goForward();
  await expect(page).toHaveURL(/#\/library\?sort=title$/);
  await show.click();
  await expect(page).toHaveURL(/sort=added/);
  await page.getByRole('button', { name: 'Clear all' }).click();
  await expect(page).toHaveURL(/#\/library\?sort=title$/);
});

test('a browser with no channel between tabs still draws the Library', async ({ page }) => {
  await page.addInitScript(() => { delete window.BroadcastChannel; });
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
});

// Three rows to a page, and arrivals that the test changes, with news of them from another tab.
async function newsDuringLoads(page) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const own = { ...documents.at(-1), status: 'processing' };
  const now = { processing: [] };
  await page.route('**/library/state.js', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, body: (await response.text()).replace(/PAGE = \d+/, 'PAGE = 3') });
  });
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing: now.processing, processing_total: now.processing.length, needs_look: [], needs_look_total: 0 },
  }));
  await page.goto('/#/library');
  await expect(page.locator('#results section.group .entry')).toHaveCount(3);
  const send = () => {
    now.processing = [own];
    return page.evaluate((id) => new Promise((heard) => {
      new BroadcastChannel('archive-added').onmessage = () => heard();
      new BroadcastChannel('archive-added').postMessage([id]);
    }), own.id);
  };
  return { send, card: page.locator('#results .arrivals'), more: page.getByRole('button', { name: 'Show 3 more' }) };
}

test('news that comes while a Show more fails is still shown after Try again', async ({ page, expectError }) => {
  const { send, card, more } = await newsDuringLoads(page);
  expectError(500, '/api/documents');
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let failed = false;
  await page.route(/\/api\/documents\?.*cursor=/, async (route) => {
    if (failed) return route.fallback();
    failed = true;
    await held;
    return route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  const asked = page.waitForRequest(/cursor=/);
  await more.click();
  await asked;
  await send();
  release();
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(card).toContainText('1 arriving');
});

test('a Show more pressed while the news is being fetched does not lose the news', async ({ page }) => {
  const { send, card, more } = await newsDuringLoads(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let holding = true;
  await page.route(/\/api\/documents\?(?!.*cursor=)/, async (route) => {
    if (holding) { holding = false; await held; }
    await route.fallback().catch(() => {});
  });
  const asked = page.waitForRequest(/\/api\/documents\?(?!.*cursor=)/);
  await send();
  await asked;
  await more.click();
  await expect(card).toContainText('1 arriving');
  await expect(page.locator('#results section.group .entry')).toHaveCount(6);
  release();
});
