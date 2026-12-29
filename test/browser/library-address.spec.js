// The Library's addresses and history: what each address shows, and what Back, Esc and "Put away" do.
const { test, expect } = require('./support/fixtures');
const { answerFirstPages, endsSession, signOutFromMenu } = require('./support/session');

const DOCUMENTS = /\/api\/documents\?/;
const PILES = /\/api\/piles/;
const DESK = /\/api\/desk\?/;

const desk = (page) => page.getByRole('heading', { level: 1, name: 'Library' });
const openHead = (page) => page.locator('.l-open h1');
const cards = (page) => page.locator('.l-open .l-card');
const view = (page) => page.getByRole('dialog');
const hash = (page) => page.evaluate(() => location.hash);
// A step is taken a moment after the press that asks for it.
const at = (page, want) => expect.poll(() => hash(page)).toMatch(want);
const paperIsAStep = (page) => expect.poll(() => page.evaluate(() => Boolean(history.state?.under) && location.hash.includes('paper='))).toBe(true);
const get = async (page, path) => (await page.request.get(path)).json();
const facetsOf = (page) => get(page, '/api/facets');
const opened = (page) => page.evaluate(async () => (await window.appModule('library/state.js')).opened());
const kindOpened = async (page) => (await opened(page))?.kind;
const state = (page, name, ...args) => page.evaluate(async ([name, args]) => {
  await (await window.appModule('library/state.js'))[name](...args);
}, [name, args]);

// What the desk and the piles answer, built from the list's own answers.
async function answers(page) {
  await page.route(DESK, async (route) => {
    const [me, facets, list] = await Promise.all([get(page, '/api/me'), facetsOf(page), get(page, '/api/documents?sort=added&limit=5')]);
    await route.fulfill({
      json: {
        total: facets.total, added_week: facets.added_week, newest: list.documents, coming: [], coming_total: 0,
        folders: me.collections.map((c) => ({ id: c.id, name: c.name, count: facets.collection?.find((v) => Number(v.value) === c.id)?.count || 0, papers: [] })),
        people: facets.person.map((v) => ({ id: Number(v.value), name: v.name, count: v.count })),
      },
    });
  });
  await page.route(PILES, (route) => route.fulfill({
    json: { piles: [{ key: '1.1.electricity bill', name: 'Electricity bill', sender: { id: 1, name: 'Acme Energy' }, type: { id: 1, name: 'Bill' }, count: 3, latest: '2026-01-01', papers: [] }], one_offs: [], loose: 0 },
  }));
}

// Every ready-made attribute on, for the links that name one.
test.use({ standinFlags: ['-attributes', 'library'] });
test.beforeEach(async ({ page }) => answers(page));

// The queries of the list the page asked for since this was called, newest last.
function listAsked(page, path = DOCUMENTS) {
  const asked = [];
  page.on('request', (r) => { if (path.test(r.url())) asked.push(new URL(r.url()).searchParams); });
  return asked;
}

async function goto(page, address) {
  await page.goto(`/#/library${address && `?${address}`}`);
  if (address.includes('paper=')) await expect(view(page)).toBeVisible();
  else if (address) await expect(openHead(page)).toBeVisible();
  else await expect(desk(page)).toBeVisible();
}

// The folder with the most papers.
async function folder(page) {
  const [{ collections }, facets] = await Promise.all([get(page, '/api/me'), facetsOf(page)]);
  const count = (c) => facets.collection.find((v) => Number(v.value) === c.id)?.count || 0;
  return collections.toSorted((a, b) => count(b) - count(a))[0];
}
const someDocument = async (page, query = '') => (await get(page, `/api/documents?limit=60&${query}`)).documents[0];

test('each address shows what it says', async ({ page }) => {
  const { id: home, name } = await folder(page);
  const doc = await someDocument(page);
  const piles = listAsked(page, PILES);
  const list = listAsked(page);

  await goto(page, '');
  await expect(page.locator('.l-open')).toBeHidden();

  await goto(page, 'sort=newest');
  await expect(openHead(page)).toHaveText('All papers');
  await expect.poll(() => opened(page)).toEqual({ kind: 'all', id: null, key: null });
  await expect.poll(() => list.at(-1)?.get('sort')).toBe('newest');

  await goto(page, `collection=${home}`);
  await expect(openHead(page)).toHaveText(name);
  await expect(cards(page).first()).toBeVisible();
  expect(piles.filter((q) => q.get('collection'))).toEqual([]);
  expect(await hash(page)).toBe(`#/library?collection=${home}`);

  await goto(page, `collection=${home}&view=piles`);
  await expect(page.getByRole('button', { name: 'Electricity bill, pile of 3' })).toBeVisible();
  expect(piles.at(-1).get('collection')).toBe(String(home));

  await goto(page, `collection=${home}&view=lines`);
  await expect(cards(page).first()).toBeVisible();
  expect(await hash(page)).toBe(`#/library?collection=${home}&view=lines`);

  // The old name of pictures.
  await goto(page, `collection=${home}&view=grid`);
  await expect(cards(page).first()).toBeVisible();
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${home}`);

  await goto(page, 'pile=1.1.electricity%20bill');
  await expect.poll(() => list.at(-1)?.get('pile')).toBe('1.1.electricity bill');
  await expect.poll(() => kindOpened(page)).toBe('pile');

  await goto(page, `collection=${home}&loose=1`);
  await expect.poll(() => list.at(-1)?.get('loose')).toBe('1');

  await goto(page, `paper=${doc.id}`);
  await expect(view(page)).toBeVisible();
  await expect(page.locator('.l-desk')).toContainText('Library');
  await expect.poll(() => opened(page)).toBeNull();

  await goto(page, `collection=${home}&paper=${doc.id}`);
  await expect(view(page)).toBeVisible();
  await expect(openHead(page)).toHaveText(name);
});

test('a link whose only filter is of an attribute since switched off opens all papers', async ({ page }) => {
  await goto(page, 'switched_off=3');
  await expect(openHead(page)).toHaveText('All papers');
  await expect.poll(() => hash(page)).toBe('#/library?sort=newest');
});

test('a folder pressed lies in piles, one named in an address is a list, after a reload too', async ({ page }) => {
  const { id: home } = await folder(page);
  await goto(page, '');
  await page.locator(`.l-desk [data-key="folder-${home}"]`).click();
  await expect(page.getByRole('button', { name: 'Electricity bill, pile of 3' })).toBeVisible();
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${home}&view=piles`);
  await page.reload();
  await expect(page.getByRole('button', { name: 'Electricity bill, pile of 3' })).toBeVisible();

  await goto(page, `collection=${home}`);
  await expect(page.getByRole('button', { name: 'Electricity bill, pile of 3' })).toHaveCount(0);
  await page.reload();
  await expect(cards(page).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Electricity bill, pile of 3' })).toHaveCount(0);
});

test('what was opened stays first, and what narrows it comes after', async ({ page }) => {
  const { id: home } = await folder(page);
  const person = (await facetsOf(page)).person[0].value;
  const sender = (await facetsOf(page)).sender[0].value;

  await goto(page, `collection=${home}&person=${person}`);
  await expect.poll(() => opened(page)).toEqual({ kind: 'folder', id: home, key: 'collection' });
  expect(await hash(page)).toBe(`#/library?collection=${home}&person=${person}`);

  await goto(page, `person=${person}&collection=${home}`);
  await expect.poll(() => opened(page)).toEqual({ kind: 'face', id: Number(person), key: 'person' });
  expect(await hash(page)).toBe(`#/library?person=${person}&collection=${home}`);

  await goto(page, `sort=newest&sender=${sender}`);
  await expect.poll(() => kindOpened(page)).toBe('all');
  expect(await hash(page)).toBe(`#/library?sort=newest&sender=${sender}`);

  // Taken off, the next one is what is open; with none left, all papers.
  await goto(page, `collection=${home}&person=${person}`);
  await expect.poll(() => kindOpened(page)).toBe('folder');
  await state(page, 'takeOff', 'collection', home);
  await expect.poll(() => hash(page)).toBe(`#/library?person=${person}`);
  await expect.poll(() => kindOpened(page)).toBe('face');
  await state(page, 'takeOff', 'person', person);
  await expect.poll(() => hash(page)).toBe('#/library?sort=newest');
});

test('an order picked holds for lists, a folder pressed lies in piles all the same, and a link keeps its own', async ({ page }) => {
  const [first, second] = (await get(page, '/api/me')).collections;
  const list = listAsked(page);
  await goto(page, `collection=${first.id}`);
  await state(page, 'narrow', 'sort', 'oldest');
  await expect.poll(() => list.at(-1).get('sort')).toBe('oldest');

  await state(page, 'open', { collection: (second ?? first).id });
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${(second ?? first).id}&sort=oldest&view=piles`);
  await state(page, 'open', {});
  await expect.poll(() => list.at(-1).get('sort')).toBe('oldest');

  await goto(page, `collection=${first.id}&sort=title`);
  await expect.poll(() => list.at(-1).get('sort')).toBe('title');
  await state(page, 'open', { collection: first.id });
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${first.id}&sort=oldest&view=piles`);

  // Picked in the folder, it lays that one out as a list; In piles brings the piles back and forgets nothing.
  await state(page, 'narrow', 'sort', 'title');
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${first.id}&sort=title`);
  await state(page, 'narrow', 'view', 'piles');
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${first.id}&sort=title&view=piles`);
  await state(page, 'open', { person: (await facetsOf(page)).person[0].value });
  await expect.poll(() => hash(page)).toContain('view=piles');
});

test('each link of before asks the server for the same papers', async ({ page }) => {
  const sender = (await facetsOf(page)).sender[0].value;
  const list = listAsked(page);
  const links = [
    [`sender=${sender}`, { sender }],
    ['status=needs&sort=oldest', { status: 'needs', sort: 'oldest' }],
    ['added=7d', { added: '7d' }],
    ['date=none', { date: 'none' }],
    [`sender=${sender}&made=sender.${sender}`, { sender }],
    ['q=bill&close=1', { q: 'bill' }],
    [`sender=${sender}&view=grid`, { sender }],
    ['sort=added&view=grid', { sort: 'added' }],
  ];
  await goto(page, '');
  for (const [link, want] of links) {
    list.length = 0;
    await page.evaluate((to) => { location.hash = `#/library?${to}`; }, link);
    await expect.poll(() => list.map((q) => Object.fromEntries([...q].filter(([k]) => k !== 'limit'))).at(-1), link).toEqual(want);
  }
});

test('Back closes the large paper, then what is open, also after narrowing', async ({ page }) => {
  const { id: home, name } = await folder(page);
  await goto(page, '');
  await page.locator(`.l-desk [data-key="folder-${home}"]`).click();
  await expect(openHead(page)).toHaveText(name);
  await state(page, 'narrow', 'year', '2025');
  await state(page, 'narrow', 'view', '');
  await state(page, 'takeOff', 'year');
  await expect(cards(page).first()).toBeVisible();
  const open = `#/library?collection=${home}`;
  await expect.poll(() => hash(page)).toBe(open);

  await cards(page).first().click();
  await expect(view(page)).toBeVisible();
  await paperIsAStep(page);
  await page.goBack();
  await expect(view(page)).toHaveCount(0);
  await expect.poll(() => hash(page)).toBe(open);
  await page.goBack();
  await expect(desk(page)).toBeVisible();
  await at(page, /^#\/library$/);
});

test('a pasted link closes to the layer below, without a new step', async ({ page }) => {
  const { id: home } = await folder(page);
  const doc = await someDocument(page, `collection=${home}`);
  await page.goto(`/#/library?collection=${home}&paper=${doc.id}`);
  await expect(view(page)).toBeVisible();
  const steps = await page.evaluate(() => history.length);
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
  await expect.poll(() => hash(page)).toBe(`#/library?collection=${home}`);
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(desk(page)).toBeVisible();
  await at(page, /^#\/library$/);
  expect(await page.evaluate(() => history.length)).toBe(steps);
});

test('a reload on each layer keeps the way back', async ({ page }) => {
  const { id: home } = await folder(page);
  await goto(page, '');
  await page.locator(`.l-desk [data-key="folder-${home}"]`).click();
  await expect(openHead(page)).toBeVisible();
  await state(page, 'narrow', 'view', '');
  await expect(cards(page).first()).toBeVisible();
  await cards(page).first().click();
  await expect(view(page)).toBeVisible();
  await paperIsAStep(page);
  await page.reload();
  await expect(view(page)).toBeVisible();
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(view(page)).toHaveCount(0);
  await expect.poll(() => hash(page)).not.toContain('paper=');
  await page.reload();
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(desk(page)).toBeVisible();
  await at(page, /^#\/library$/);
  // Each closing stepped back, so what is ahead is still there.
  await page.goForward();
  await expect(openHead(page)).toBeVisible();
});

test('Esc twice at once on a pasted link ends on the desk, with Archive still there', async ({ page }) => {
  const { id: home } = await folder(page);
  const doc = await someDocument(page, `collection=${home}`);
  await page.goto(`/#/library?collection=${home}&paper=${doc.id}`);
  await expect(view(page)).toBeVisible();
  await page.evaluate(() => {
    for (let i = 0; i < 2; i++) document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  });
  await expect(desk(page)).toBeVisible();
  await expect(view(page)).toHaveCount(0);
  await expect.poll(() => hash(page)).toBe('#/library');
});

test('the last word cleared and a letter typed at once leave the search open, one Back from the desk', async ({ page }) => {
  await goto(page, '');
  await page.keyboard.press('/');
  await page.locator('#q').fill('bill');
  await expect.poll(() => hash(page)).toContain('q=bill');
  await page.locator('#q').evaluate((box) => {
    for (const value of ['', 'a']) {
      box.value = value;
      box.dispatchEvent(new Event('input'));
    }
  });
  await expect.poll(() => hash(page)).toBe('#/library?q=a');
  await expect(openHead(page)).toBeVisible();
  await expect(page.locator('#q')).toBeFocused();
  await page.goBack();
  await expect(desk(page)).toBeVisible();
  await at(page, /^#\/library$/);
});

test('the Library link goes back to the desk from anything open', async ({ page }) => {
  await goto(page, 'sort=newest');
  await page.locator('a[href="#/library"]:visible').first().click();
  await expect(desk(page)).toBeVisible();
  await expect.poll(() => hash(page)).toBe('#/library');
});

test('the desk asks while it is on show, not while the tab is hidden, and hears of a paper filed between', async ({ page }) => {
  let newest = [];
  await page.route('**/api/arrivals', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), newest } });
  });
  const asked = listAsked(page, /\/api\/arrivals/);
  const deskAsked = listAsked(page, DESK);
  await page.clock.install();
  await goto(page, '');
  await expect.poll(() => asked.length).toBeGreaterThan(0);
  await expect(page.locator('.l-desk .l-card').first()).toBeVisible();
  const hide = (hidden) => page.evaluate((hidden) => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);

  await hide(true);
  const before = asked.length;
  await page.clock.runFor(120_000);
  expect(asked.length).toBe(before);

  const desks = deskAsked.length;
  newest = [{ ...(await someDocument(page)), id: 999_999 }];
  await hide(false);
  await expect.poll(() => deskAsked.length).toBeGreaterThan(desks);
});

test('back from a document, the paper stands over the list where it was', async ({ page }) => {
  await goto(page, 'sort=newest');
  await expect(cards(page).nth(20)).toBeVisible();
  await page.evaluate(() => scrollTo(0, 500));
  const id = await page.evaluate(() => {
    const card = [...document.querySelectorAll('.l-open .l-card')].find((c) => c.getBoundingClientRect().top > 100);
    return card.dataset.id;
  });
  const card = page.locator(`.l-open .l-card[data-id="${id}"]`);
  // By its centre: a click of the card's own would scroll the page to it first.
  const box = await card.boundingBox();
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  await expect(view(page)).toBeVisible();
  expect(await page.evaluate(() => scrollY)).toBe(500);
  await paperIsAStep(page);
  await view(page).getByRole('link', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}`));
  await page.goBack();
  await expect(view(page)).toBeVisible();
  await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(400);
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(card).toBeFocused();
  expect(Math.abs(await page.evaluate(() => scrollY) - 500)).toBeLessThan(5);
});

test('signing out forgets what was open', async ({ page, expectError }) => {
  expectError(401, '/api/me');
  await answerFirstPages(page);
  await goto(page, 'sort=oldest');
  // A phone has its account button on the desk alone.
  if (page.viewportSize().width < 700) {
    await page.getByRole('button', { name: 'Put away' }).click();
    // What the desk asks for is answered before the session ends.
    await page.waitForLoadState('networkidle');
  }
  await endsSession(page);
  await signOutFromMenu(page);
  await expect(page.getByRole('link', { name: 'Use email and password' })).toBeVisible();
  expect(await page.evaluate(() => Object.keys(sessionStorage).filter((k) => /place|list|sort/.test(k)))).toEqual([]);
});

test('a link between two amounts or dates asks for the same papers', async ({ page }) => {
  const list = listAsked(page);
  await goto(page, 'amount.from=100&due.to=2030-01-01');
  await expect.poll(() => list.at(-1)?.get('amount.from')).toBe('100');
  expect(list.at(-1).get('due.to')).toBe('2030-01-01');
  await expect.poll(() => kindOpened(page)).toBe('chosen');
});

test('Keep editing keeps the address, after "Put away" has stepped back', async ({ page }) => {
  const { id: home } = await folder(page);
  await goto(page, '');
  await page.locator(`.l-desk [data-key="folder-${home}"]`).click();
  await expect(openHead(page)).toBeVisible();
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(desk(page)).toBeVisible();
  await at(page, /^#\/library$/);

  await page.evaluate(() => { location.hash = '#/settings/email'; });
  await page.getByRole('button', { name: 'Change', exact: true }).click();
  await page.getByLabel('Folder').fill('Half typed');
  await page.goBack();
  await page.getByRole('button', { name: 'Keep editing' }).click();
  await expect.poll(() => hash(page)).toBe('#/settings/email');
});

test('"Put away" and Esc bring the desk back to where it was scrolled', async ({ page }) => {
  const { id: home } = await folder(page);
  await page.setViewportSize({ width: 1280, height: 300 });
  await goto(page, '');
  await expect(page.locator('.l-desk .l-card').first()).toBeVisible();
  const putAways = [
    () => page.getByRole('button', { name: 'Put away' }).dispatchEvent('click'),
    () => page.keyboard.press('Escape'),
  ];
  for (const away of putAways) {
    await page.evaluate(() => new Promise((resolve) => {
      addEventListener('scroll', resolve, { once: true });
      scrollTo(0, 120);
    }));
    await state(page, 'open', { collection: home });
    await expect(openHead(page)).toBeVisible();
    await at(page, /collection=/);
    await away();
    await at(page, /^#\/library$/);
    await expect.poll(() => page.evaluate(() => scrollY)).toBe(120);
    await page.evaluate(() => scrollTo(0, 0));
  }
});

test('a desk refused while a folder is open is not shown again', async ({ page, expectError }) => {
  const { id: home } = await folder(page);
  await goto(page, '');
  await expect(page.locator(`.l-desk [data-key="folder-${home}"]`)).toBeVisible();
  // As a list, not in piles.
  await state(page, 'open', { collection: home, view: '' });
  await expect(cards(page).first()).toBeVisible();

  for (const refused of ['documents', 'facets', 'facets', 'arrivals']) expectError(403, `/api/${refused}`);
  await page.route(/\/api\/(documents\?|facets|desk|arrivals|piles)/, (route) => route.fulfill({ status: 403, json: { error: 'forbidden' } }));
  await state(page, 'narrow', 'year', '2025');
  await expect(cards(page)).toHaveCount(0);
  // The desk's own request is not answered, so what shows is what was held.
  await page.route(DESK, () => {});
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(desk(page)).toBeVisible();
  await expect(page.locator('.l-desk [data-key^="folder-"]')).toHaveCount(0);
});

for (const [part, path] of [['desk', DESK], ['choices', /\/api\/facets/]]) {
  test(`the ${part}, not fetched at first, is fetched by a later look for news`, async ({ page, expectError }) => {
    expectError(500, part === 'desk' ? '/api/desk' : '/api/facets');
    let asked = 0;
    await page.route(path, (route) => (asked++ ? route.fallback() : route.fulfill({ status: 500, json: { error: 'failed' } })));
    await page.clock.install();
    await page.goto('/#/library');
    await expect.poll(() => asked).toBe(1);
    await expect(desk(page)).toBeVisible();
    await page.clock.runFor(31_000);
    await expect.poll(() => asked).toBe(2);
    if (part === 'desk') await expect(page.locator('.l-desk [data-key^="folder-"]').first()).toBeVisible();
  });
}
