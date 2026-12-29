// The Trash in the states it is drawn in, made by changing the server's answers on their way, and the few things
// every Trash test does.
const { expect } = require('@playwright/test');
const { addDocument } = require('./documents');
const { connectClaude } = require('./claude');

const DAY = 86_400_000;

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });

async function throwAway(page, standin, ids) {
  for (const id of ids) {
    const moved = await page.request.post(`/api/documents/${id}/trash`, { headers: headers(standin) });
    expect(moved.ok(), await moved.text()).toBe(true);
  }
}

const emptied = new WeakSet();

// Puts back what the stand-in and earlier tests left in the Trash, once for each page: papers thrown away on one day
// stand in a pile, which has no tick and no Put back of its own.
async function clearTrash(page, standin) {
  if (emptied.has(page)) return;
  emptied.add(page);
  const { documents } = await (await page.request.get('/api/trash')).json();
  for (const { id } of documents) {
    const back = await page.request.post(`/api/documents/${id}/restore`, { headers: headers(standin) });
    expect(back.ok(), await back.text()).toBe(true);
  }
}

// Documents of the test's own, thrown away by the signed-in person.
async function addTrashed(page, standin, count = 1) {
  await clearTrash(page, standin);
  const docs = [];
  for (let i = 0; i < count; i++) {
    const doc = await addDocument(page, standin);
    await throwAway(page, standin, [doc.id]);
    docs.push(doc);
  }
  return docs;
}

// The same, moved by Claude, which waits for an answer.
async function addAsked(page, standin, count = 1) {
  await clearTrash(page, standin);
  const claude = await connectClaude(page);
  const docs = [];
  for (let i = 0; i < count; i++) docs.push(await addDocument(page, standin));
  for (const d of docs) await claude('move_to_trash', { id: d.id });
  return docs;
}

const paper = (page, id) => page.locator(`.td-p[data-id="${id}"]`);
const tray = (page) => page.getByRole('group', { name: 'Papers by the day they go' });
// The passkey sheet, which may lie over a grown paper.
const sheet = (page) => page.locator('.sheet-layer [role="dialog"]');

// Grows a paper and returns it.
async function grow(page, { id, title }) {
  // Near its left edge: a paper beside it may lie over its middle.
  await paper(page, id).locator('[data-role="name"]').click({ position: { x: 20, y: 50 } });
  const view = page.getByRole('dialog', { name: title });
  await expect(view).toBeVisible();
  return view;
}

// Eleven papers as drawn: title, sender, type, folder, who, days left, and whether Claude moved it.
const DRAWN = [
  ['Car service receipt Jan 2023', 'Stark Motors', 'Receipt', 'Car', 'Alex', 30],
  ['Boiler service record Mar 2023', 'O’Example Plumbing', 'Certificate', 'Household', 'Alex', 30],
  ['Notice of tax code Feb 2023', 'Wayne Tax Office', 'Notice', 'Household', 'Alex', 30],
  ['Car insurance quote Nov 2026', 'Initech Insurance', 'Insurance', 'Car', 'Sam', null],
  ['Mobile invoice Nov 2026', 'Hooli Mobile', 'Invoice', 'Household', 'Alex', null],
  ['Appointment letter Nov 2022', 'Example Clinic', 'Letter', 'Medical', 'Sam', 24],
  ['Under-12s fixtures 17 Nov 2026', 'Example School', 'Letter', 'Sam’s school', 'Sam', 22],
  ['scan0133.pdf', null, null, 'Household', 'Robin', 16],
  ['The plot in June', null, 'Photo', 'Allotment', 'Robin', 10],
  ['Home insurance renewal Aug 2022', 'Initech Insurance', 'Insurance', 'Household', 'Alex', 5],
  ['Mobile phone invoice Oct 2022', 'Hooli Mobile', 'Invoice', 'Household', 'Alex', 2],
];
const FOLDERS = ['Household', 'Car', 'Medical', 'Sam’s school', 'Allotment'];
const PEOPLE = ['Alex', 'Sam', 'Robin'];
const FIRST = 90_000;

function rows(state, count) {
  const at = (days) => new Date(Date.now() + days * DAY).toISOString();
  const is = (name) => state.includes(name);
  let folders = [...FOLDERS];
  const list = Array.from({ length: count }, (_, i) => {
    let [title, sender, type, folder, who, left] = DRAWN[i % DRAWN.length];
    if (count > DRAWN.length && left !== null) left = 30 - Math.floor((i * 31) / count);
    if (i >= DRAWN.length) title = `${title} (${i})`;
    const claude = left === null;
    const d = {
      id: FIRST + i, title, date: '2023-01-03', photo: type === 'Photo',
      ...(sender && { sender: { id: 1, name: sender } }), ...(type && { type: { id: 1, name: type } }),
      folder, moved_by: who, moved_by_id: PEOPLE.indexOf(who) + 1, by_claude: claude, moved_at: at((left ?? 29) - 30), days_left: left,
      ...(left !== null && { goes_at: at(left) }),
    };
    if (is('agreed') && (i === 3 || i === 4)) Object.assign(d, { agreed_at: at(-2), agreed_by: 'Alex', goes_at: at(28), days_left: 28 });
    if (is('last-day') && i >= 9) Object.assign(d, { goes_at: at(i === 10 ? 0 : 1), moved_at: at(i === 10 ? -30 : -29) });
    if (is('removed') && i === 8) { d.moved_by = 'a removed user'; delete d.moved_by_id; }
    if (is('long') && i === 0) d.title = 'Service receipt and list of parts for the blue estate car, with the notes the garage left about the brakes and the tyres, January 2023';
    if (is('one-folder') || is('two-folders')) d.folder = !is('one-folder') && folder === 'Car' ? 'Car' : 'Household';
    if (is('many-folders') && (i === 1 || i === 2)) d.folder = i === 1 ? 'Guarantees' : 'Tax and work';
    return d;
  });
  if (is('many-folders')) folders = [...folders, 'Money', 'Tax and work', 'Holidays', 'Guarantees'];
  if (is('one-folder')) folders = ['Household'];
  if (is('two-folders')) folders = ['Household', 'Car'];
  const collections = folders.map((name, i) => ({ id: i + 1, name }));
  for (const d of list) {
    d.collection = collections.find((c) => c.name === d.folder) || collections[0];
    delete d.folder;
  }
  if (is('hidden-folder') && list[0]) list[0].collection = { name: 'another collection' };
  return { list, collections };
}

const without = {
  'only-restore': ['empty_trash', 'trash'],
  'only-delete': ['restore', 'trash'],
  'only-throw': ['restore', 'empty_trash'],
};

// The pictures of the oldest document that has one. The newest may be one a test has just added, still without.
async function borrowed(page) {
  const picture = async (path) => {
    const response = await page.request.get(path);
    return response.status() === 200 && { status: 200, contentType: 'image/jpeg', body: await response.body() };
  };
  for (let id = 1; id <= 40; id++) {
    const thumb = await picture(`/api/documents/${id}/thumb`);
    if (thumb) return { id, thumb, small: await picture(`/api/documents/${id}/thumb?w=240`), page: await picture(`/api/documents/${id}/pages/1?w=800`) };
  }
  throw new Error('no document with a picture to borrow');
}

// state: names of states.js, joined by a comma, such as 'agreed,last-day'. count: how many papers, 11 as drawn.
// Answers the Trash's own requests from a list held here, so that pressing works as on a server.
async function trashAs(page, state = '', { count = 11 } = {}) {
  const is = (name) => state.split(',').includes(name);
  const made = rows(state.split(','), count);
  let list = made.list;
  // Put back, which their folders then count.
  const back = [];
  const unlisted = is('over') ? 240 : 0;
  const json = (route, body, status = 200) => route.fulfill({ status, json: body });
  const find = (id) => list.find((d) => d.id === Number(id));

  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    const gone = Object.entries(without).filter(([name]) => is(name)).flatMap(([, perms]) => perms);
    await route.fulfill({ response, json: { ...me, collections: made.collections, perms: me.perms.filter((p) => !gone.includes(p)) } });
  });
  await page.route('**/api/facets', async (route) => {
    const response = await route.fetch();
    const counts = [84, 17, 12, 23, 0, 64, 41, 18, 31];
    const now = (c, i) => (counts[i] ?? 5) + back.filter((d) => d.collection.id === c.id).length;
    await route.fulfill({ response, json: { ...await response.json(), collection: made.collections.map((c, i) => ({ value: String(c.id), name: c.name, count: now(c, i) })).filter((c) => c.count) } });
  });
  await page.route('**/api/trash', (route) => {
    if (is('loading')) return new Promise(() => {});
    if (is('failed')) return json(route, { error: 'Archive couldn’t be reached.' }, 500);
    const waiting = list.filter((d) => d.by_claude && !d.agreed_at).length;
    return json(route, { documents: list, total: list.length + unlisted || undefined, waiting, seen: `seen-${list.length}` });
  });
  // A made-up paper's pictures and page are a real document's, read before the page asks for any, so that none is
  // still on its way from the server as a test ends.
  const real = await borrowed(page);
  await page.route(/\/api\/documents\/9\d{4}(\/.*)?(\?.*)?$/, async (route) => {
    const url = new URL(route.request().url());
    const [, id, rest = ''] = url.pathname.match(/\/api\/documents\/(\d+)(\/.*)?$/);
    const d = find(id);
    const method = route.request().method();
    if (method === 'DELETE' && d) {
      list = list.filter((x) => x !== d);
      return route.fulfill({ status: 204 });
    }
    if (rest === '/restore') {
      if (!d || is('gone')) {
        list = list.filter((x) => x !== d);
        return json(route, { error: 'not found' }, 404);
      }
      if (is('put-fails')) return json(route, { error: 'Something broke' }, 500);
      list = list.filter((x) => x !== d);
      back.push(d);
      return route.fulfill({ status: 204 });
    }
    if (rest.startsWith('/thumb')) return route.fulfill(url.searchParams.has('w') ? real.small : real.thumb);
    if (rest.startsWith('/pages')) return route.fulfill(real.page);
    if (!d) return json(route, { error: 'not found' }, 404);
    const response = await route.fetch({ url: url.href.replace(`/documents/${id}`, `/documents/${real.id}`) });
    const { moved_by, moved_by_id, by_claude, moved_at, agreed_at, agreed_by, goes_at } = d;
    return route.fulfill({
      response,
      json: {
        ...await response.json(), id: d.id, title: d.title, in_trash: true,
        trash: { moved_by, moved_by_id, by_claude, moved_at, agreed_at, agreed_by, goes_at },
      },
    });
  });
  const answer = (change) => (route) => {
    const hit = route.request().postDataJSON().ids.map(find).filter((d) => d?.by_claude);
    return json(route, change(hit));
  };
  await page.route('**/api/trash/agree', answer((hit) => {
    const goes = new Date(Date.now() + 30 * DAY).toISOString();
    const done = hit.filter((d) => !d.agreed_at);
    for (const d of done) Object.assign(d, { agreed_at: new Date().toISOString(), agreed_by: 'Alex', goes_at: goes, days_left: 30 });
    return { ids: done.map((d) => d.id), goes_at: goes };
  }));
  await page.route('**/api/trash/ask-again', answer((hit) => {
    const done = hit.filter((d) => d.agreed_at);
    for (const d of done) {
      delete d.agreed_at;
      delete d.agreed_by;
      delete d.goes_at;
      d.days_left = null;
    }
    return { ids: done.map((d) => d.id) };
  }));
  await page.route('**/api/trash/empty', (route) => {
    if (is('changed')) return json(route, { error: 'The Trash changed', stale: true }, 409);
    const n = list.length;
    list = [];
    return json(route, { count: n });
  });
  await page.route('**/api/stepup/begin', (route) => (is('no-passkey') ? json(route, { error: 'no passkey' }, 409)
    : json(route, { ceremony: 'c', options: { publicKey: { challenge: 'AAAA' } } })));
  await page.route('**/api/stepup/finish', (route) => (is('passkey-fails') ? json(route, { error: 'That passkey is not one of yours' }, 403) : json(route, { token: 't' })));
  if (is('passkey-fails')) await page.route('**/api/passkeys', (route) => json(route, { passkeys: [{}] }));
  if (is('no-passkey')) await page.route('**/api/passkeys', (route) => json(route, { passkeys: [] }));
  await page.addInitScript(() => {
    const bytes = new ArrayBuffer(1);
    const get = async () => ({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, authenticatorData: bytes, signature: bytes } });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { get } });
  });
  return { papers: () => list };
}

// A finger has no tick until it is selecting, so a test that ticks starts there first.
async function startPicking(page) {
  if (await page.evaluate(() => matchMedia('(hover: none)').matches)) await page.getByRole('button', { name: 'Select', exact: true }).click();
}

// A paper lifts under the mouse and takes its button along: a press made as the mouse arrives can land beside it.
async function pressPutBack(button) {
  await button.hover();
  await button.click();
}

// Held as by a mouse over it: by itself a message with Undo goes after 7 seconds, however slow the machine.
const holdMessage = (page) => page.locator('.toast').dispatchEvent('pointerenter', { pointerType: 'mouse' });

module.exports = { holdMessage, pressPutBack, startPicking, headers, throwAway, clearTrash, addTrashed, addAsked, paper, tray, sheet, grow, trashAs };
