// What is being read stays where it is while papers arrive, and the numbers beside it are true.
const { test, expect } = require('./support/fixtures');
const { openDetails } = require('./support/helpers');

test.use({ standinFlags: ['-household'] });

const ALL = '/#/library?sort=newest';
const cards = (page) => page.locator('.l-open .l-card');
const count = (page) => page.locator('.l-open-count');

// A phone's picking bar keeps it under More.
async function pickAll(page, n) {
  if (page.viewportSize().width >= 700) return page.getByRole('button', { name: `All ${n}`, exact: true }).click();
  await page.getByRole('toolbar', { name: 'Picked papers' }).getByRole('button', { name: 'More' }).click();
  await page.getByRole('menuitem', { name: `Pick all ${n}` }).click();
}

const look = (page) => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
const kept = (page) => page.evaluate(() => JSON.parse(sessionStorage.getItem('archive-list')).value.ids);

// Every paper and pile in sight, and where it stands.
const inSight = (page) => page.evaluate(() => [...document.querySelectorAll('.l-open :is(.l-card[data-id], .l-open-pile)')].flatMap((el) => {
  const r = el.getBoundingClientRect();
  return r.bottom > 0 && r.top < innerHeight ? [[el.dataset.id ?? el.dataset.key, Math.round(r.x), Math.round(r.y), Math.round(r.width)].join()] : [];
}));

// Once the blocks above have their own heights, and what grows or fades has ended.
const settled = (page) => expect.poll(async () => {
  const before = await inSight(page);
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  return before.length > 0 && JSON.stringify(await inSight(page)) === JSON.stringify(before);
}).toBe(true);

// The list as long as asked, answered from what is returned here, which a test may change.
async function listOf(page, length) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const all = Array.from({ length }, (_, i) => ({ ...documents[i % documents.length], id: 1000 + i, title: `Letter ${i}`, status: 'ready', added_at: '2026-01-05T09:00:00Z' }));
  const news = { processing: [] };
  await page.context().route(/\/api\/documents\/[159]\d{3}\/(thumb|pages\/)/, (route) => route.fulfill({ status: 204 }));
  await page.route(/\/api\/documents\?/, (route) => {
    const q = new URL(route.request().url()).searchParams;
    const from = q.get('cursor') ? all.findIndex((d) => d.id === Number(q.get('cursor'))) + 1 : 0;
    const to = from + Number(q.get('limit'));
    return route.fulfill({ json: { documents: all.slice(from, to), total: all.length, sort: 'newest', next_cursor: to < all.length ? String(all[to - 1].id) : '' } });
  });
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing: news.processing, needs_look: [], processing_total: news.processing.length, needs_look_total: 0, newest: [] },
  }));
  return { all, async arrive() { news.processing = [...news.processing, { ...all[0], id: 9000 + news.processing.length, status: 'processing', step: 1 }]; await look(page); } };
}

for (const [where, y] of [['at the top', 0], ['scrolled down', 900]]) {
  test(`${where} of a list, papers that arrive wait until it is opened again, but for those of a page still to come`, async ({ page }) => {
    const { all, arrive } = await listOf(page, 150);
    const had = all.slice(0, 60).map((d) => d.id);
    await page.goto(ALL);
    await expect(count(page)).toHaveText('150 papers');
    await page.evaluate((to) => scrollTo(0, to), y);
    await settled(page);
    const before = await inSight(page);
    all.splice(100, 0, { ...all[100], id: 5003, title: 'On a page to come' });
    all.splice(55, 0, { ...all[55], id: 5002, title: 'Far down' });
    all.unshift({ ...all[0], id: 5001, title: 'Just in' });
    await arrive();
    await expect(count(page)).toHaveText('153 papers');
    await settled(page);
    expect(await inSight(page)).toEqual(before);
    expect(await page.evaluate(() => scrollY)).toBe(y);
    expect(await kept(page)).toEqual(had);
    // Scrolled on, the rest comes, none of it lost nor told twice.
    await expect.poll(async () => {
      await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
      return (await kept(page)).length;
    }).toBe(151);
    const ids = await kept(page);
    expect(new Set(ids).size).toBe(151);
    expect(ids.slice(0, 60)).toEqual(had);
    expect(ids).toContain(5003);

    await page.getByRole('button', { name: 'Put away' }).click();
    await page.locator('.l-desk [data-key="all"]').click();
    await expect(cards(page).first()).toHaveAttribute('data-id', '5001');
  });
}

test('a press beside the count lays the papers that wait, from the top', async ({ page }) => {
  const { all, arrive } = await listOf(page, 16);
  await page.goto(ALL);
  await expect(cards(page)).toHaveCount(16);
  const waiting = page.getByRole('button', { name: '2 new' });
  await expect(page.locator('.l-open-new')).toHaveCount(0);
  all.unshift({ ...all[0], id: 5002, title: 'Just in' }, { ...all[0], id: 5001, title: 'And this' });
  await arrive();
  await expect(count(page)).toHaveText('18 papers');
  await expect(cards(page)).toHaveCount(16);
  await waiting.focus();
  await page.keyboard.press('Enter');
  await expect(cards(page)).toHaveCount(18);
  await expect(cards(page).first()).toHaveAttribute('data-id', '5002');
  await expect(page.locator('.l-open-new')).toHaveCount(0);
  await expect(page.locator('.l-open h1')).toBeFocused();
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('a list of three stays as large as it was when a fourth arrives', async ({ page }) => {
  const { all, arrive } = await listOf(page, 3);
  await page.goto(ALL);
  await expect(count(page)).toHaveText('3 papers');
  await settled(page);
  const before = await inSight(page);
  all.unshift({ ...all[0], id: 5001, title: 'Just in' });
  await arrive();
  await expect(count(page)).toHaveText('4 papers');
  await settled(page);
  expect(await inSight(page)).toEqual(before);
});

test('a list most of which has gone is laid anew, as after a change of folders', async ({ page }) => {
  const { all, arrive } = await listOf(page, 16);
  await page.goto(ALL);
  await expect(cards(page)).toHaveCount(16);
  const other = all.slice(0, 10).map((d, i) => ({ ...d, id: 5001 + i }));
  all.splice(0, 15, ...other);
  await arrive();
  await expect(count(page)).toHaveText('11 papers');
  await expect(cards(page)).toHaveCount(11);
});

test('the first paper of a new year adds no tab while the list is read', async ({ page }) => {
  const { all, arrive } = await listOf(page, 3);
  const years = [{ value: '2025', count: 2 }, { value: '2024', count: 1 }];
  await page.route('**/api/facets?*', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), year: years, no_date: 0 } });
  });
  await page.goto(ALL);
  const tabs = page.locator('.l-open-tab');
  await expect(tabs).toHaveText(['2025', '2024']);
  years.unshift({ value: '2026', count: 1 });
  all.unshift({ ...all[0], id: 5001, title: 'Just in' });
  await arrive();
  await expect(count(page)).toHaveText('4 papers');
  await expect(tabs).toHaveText(['2025', '2024']);
});

test('All on a list shown whole picks what is drawn, and not a paper that came since', async ({ page }) => {
  const { all, arrive } = await listOf(page, 16);
  await page.goto(ALL);
  await expect(cards(page)).toHaveCount(16);
  all.unshift({ ...all[0], id: 5001, title: 'Just in' });
  await arrive();
  await expect(count(page)).toHaveText('17 papers');
  await cards(page).first().focus();
  await page.keyboard.press('x');
  await pickAll(page, 16);
  await expect(page.getByRole('toolbar', { name: 'Picked papers' })).toContainText('16 picked');
  await expect(page.locator('.l-open .l-card.picked')).toHaveCount(16);
});

test.describe('in a folder', () => {
  // Opens the largest folder in piles. The answers change from before to after once told that a paper was uploaded.
  async function openPiles(page, before, after, more) {
    let news = false;
    const change = (pattern, fn) => page.route(pattern, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: fn(await response.json()) });
    });
    await page.context().route(/\/api\/documents\/9\d{3}\/(thumb|pages\/)/, (route) => route.fulfill({ status: 204 }));
    await change('**/api/facets?*', (f) => ({ ...f, total: f.total + (news ? more : 0) }));
    await change('**/api/piles?*', (p) => (news ? after(before(p)) : before(p)));
    const { collection } = await (await page.request.get('/api/facets')).json();
    const largest = collection.sort((x, y) => y.count - x.count)[0];
    await page.goto(`/#/library?collection=${largest.value}&view=piles`);
    await expect(page.locator('.l-open-pile').first()).toBeAttached();
    await expect(page.locator('.l-open-fan .l-card').first()).toBeVisible();
    await settled(page);
    return async () => {
      const total = await count(page).textContent();
      news = true;
      await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] })));
      await expect(count(page)).not.toHaveText(total);
      await settled(page);
    };
  }

  test('a paper that pushes the eighth one-off out of the answer moves none of the eight', async ({ page }) => {
    // The server names eight at most, and those with no date come last, the newest of them first.
    const eight = (p) => ({ ...p, loose: 8, one_offs: Array.from({ length: 8 }, (_, i) => ({ ...p.one_offs[i % p.one_offs.length], id: 9010 + i, date: i < 7 ? `2026-01-${20 - i}` : null })) });
    const upload = await openPiles(page, eight, (p) => ({
      ...p, loose: 9, one_offs: [...p.one_offs.slice(0, 7), { ...p.one_offs[7], id: 9030, title: 'Just in', status: 'processing', step: 1 }],
    }), 1);
    const before = await inSight(page);
    expect(before.filter((at) => at.startsWith('901'))).toHaveLength(8);
    await upload();
    expect(await inSight(page)).toEqual(before);
    await expect(page.locator('.l-open-all')).toHaveText('All 9');
  });

  test('a paper that arrives moves neither the one-offs nor the piles, also where it makes a pile of some', async ({ page }) => {
    const upload = await openPiles(page, (p) => p, (p) => {
      const [a, b, ...rest] = p.one_offs;
      return {
        ...p,
        loose: p.loose - 1,
        one_offs: [{ ...a, id: 9001, title: 'Just in' }, ...rest],
        piles: [{ ...p.piles[0], key: '998.999.made', name: 'Made', count: 3, papers: [9002, a.id, b.id] }, ...p.piles],
      };
    }, 2);
    const before = await inSight(page);
    await upload();
    expect(await inSight(page)).toEqual(before);
  });
});

test.describe('against the server itself', () => {
  test.use({ ownStandin: true });

  test('a paper put in the Trash on its own page and taken back has its place again, and one somebody else took back waits', async ({ page, standin }) => {
    const elsewhere = async (id, op) => expect((await page.request.post(`/api/documents/${id}/${op}`, { headers: { 'X-Archive': '1', Origin: standin.url } })).ok()).toBe(true);
    const { documents, total } = await (await page.request.get('/api/documents?limit=3')).json();
    const other = documents[1].id;
    await elsewhere(other, 'trash');
    await page.goto(ALL);
    await expect(count(page)).toHaveText(`${total - 1} papers`);
    const had = await kept(page);
    const id = had[3];
    await cards(page).nth(3).click();
    await page.locator('.l-view-box').getByRole('link', { name: 'Open', exact: true }).click();
    await openDetails(page);
    await page.getByRole('button', { name: 'Move to Trash' }).click();
    await expect(count(page)).toHaveText(`${total - 2} papers`);
    await expect.poll(() => kept(page)).not.toContain(id);
    await elsewhere(other, 'restore');
    await page.locator('.toasts').getByRole('button', { name: 'Undo' }).click();
    await expect(count(page)).toHaveText(`${total} papers`);
    await expect(page.locator(`.l-open .l-card[data-id="${id}"]`)).toBeVisible();
    expect(await kept(page)).toEqual(had);
  });

  test('the counts beside a large paper follow a change of several and its Undo, asked for once each', async ({ page }) => {
    const { sender } = await (await page.request.get('/api/facets')).json();
    const { value, count: had } = sender.sort((a, b) => b.count - a.count)[0];
    await page.goto(`/#/library?sender=${value}&sort=newest`);
    await expect(count(page)).toHaveText(`${had} papers`);
    let asked = 0;
    page.on('request', (r) => { if (r.url().endsWith('/api/facets')) asked++; });
    const beside = async (n) => {
      await cards(page).last().click();
      await expect(page.locator('.l-view [data-key="sender"] small')).toHaveText(`${n} papers`);
      await page.keyboard.press('Escape');
      await expect(page.locator('.l-view-box')).toHaveCount(0);
    };
    for (const i of [0, 1]) {
      await cards(page).nth(i).focus();
      await page.keyboard.press('x');
    }
    await page.getByRole('button', { name: 'Trash', exact: true }).click();
    await expect(count(page)).toHaveText(`${had - 2} papers`);
    await beside(had - 2);
    expect(asked).toBe(1);
    await page.getByRole('button', { name: 'Undo' }).click();
    await expect(count(page)).toHaveText(`${had} papers`);
    await beside(had);
    expect(asked).toBe(2);
  });
});
