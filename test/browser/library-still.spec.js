// What is being read stays where it is while papers arrive, and the numbers beside it are true.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-household'] });

const ALL = '/#/library?sort=newest';
const cards = (page) => page.locator('.l-open .l-card');
const count = (page) => page.locator('.l-open-count');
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
  test(`${where} of a list, a paper that sorts first moves nothing in sight, and one that sorts below goes in`, async ({ page }) => {
    const { all, arrive } = await listOf(page, 150);
    const last = all[59].id;
    await page.goto(ALL);
    await expect(count(page)).toHaveText('150 papers');
    await page.evaluate((to) => scrollTo(0, to), y);
    await settled(page);
    const before = await inSight(page);
    all.splice(55, 0, { ...all[55], id: 5002, title: 'Far down' });
    all.unshift({ ...all[0], id: 5001, title: 'Just in' });
    await arrive();
    await expect(count(page)).toHaveText('152 papers');
    await settled(page);
    expect(await inSight(page)).toEqual(before);
    expect(await page.evaluate(() => scrollY)).toBe(y);
    const ids = await kept(page);
    expect(ids).toContain(5002);
    expect(ids).not.toContain(5001);
    // None that was there is lost off the end, nor told twice once the rest has come.
    expect(ids).toContain(last);
    await expect.poll(async () => {
      await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
      return (await kept(page)).length;
    }).toBe(151);
    expect(new Set(await kept(page)).size).toBe(151);

    await page.getByRole('button', { name: 'Put away' }).click();
    await page.locator('.l-desk [data-key="all"]').click();
    await expect(cards(page).first()).toHaveAttribute('data-id', '5001');
  });
}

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

test.describe('in a folder', () => {
  test('a paper that arrives moves neither the one-offs nor the piles, also where it makes a pile of some', async ({ page }) => {
    let news = false;
    const change = (pattern, fn) => page.route(pattern, async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      await route.fulfill({ response, json: news ? fn(json) : json });
    });
    await page.context().route(/\/api\/documents\/9\d{3}\/(thumb|pages\/)/, (route) => route.fulfill({ status: 204 }));
    await change('**/api/facets?*', (f) => ({ ...f, total: f.total + 2 }));
    await change('**/api/piles?*', (p) => {
      const [a, b, ...rest] = p.one_offs;
      return {
        ...p,
        loose: p.loose - 1,
        one_offs: [{ ...a, id: 9001, title: 'Just in' }, ...rest],
        piles: [{ ...p.piles[0], key: '998.999.made', name: 'Made', count: 3, papers: [9002, a.id, b.id] }, ...p.piles],
      };
    });
    const { collection } = await (await page.request.get('/api/facets')).json();
    const largest = collection.sort((x, y) => y.count - x.count)[0];
    await page.goto(`/#/library?collection=${largest.value}&view=piles`);
    await expect(page.locator('.l-open-pile').first()).toBeAttached();
    await expect(page.locator('.l-open-fan .l-card').first()).toBeVisible();
    await settled(page);
    const before = await inSight(page);
    const total = await count(page).textContent();
    news = true;
    // As after an upload.
    await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] })));
    await expect(count(page)).not.toHaveText(total);
    await settled(page);
    expect(await inSight(page)).toEqual(before);
  });
});

test.describe('against the server itself', () => {
  test.use({ ownStandin: true });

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
