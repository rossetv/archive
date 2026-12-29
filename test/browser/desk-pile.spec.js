// What the pile asks and offers, and what stands in its place when there is nothing to ask. How it is saved is in
// review.spec.js, and its two sizes in pile.spec.js.
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { bar, rows } = require('./support/pile');
const { ready } = require('./support/helpers');

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const line = (page) => page.locator('.dk-state');

const doc = (id, more) => ({ id, title: `Letter ${id}`, file: `letter-${id}.pdf`, status: 'needs', pages: 0, added_at: '2026-01-05T12:00:00Z', ...more });
const many = (n, more, from = 100) => Array.from({ length: n }, (_, i) => doc(from + i, more));
const failed = { cause: 'failed', can_retry: true, reason: 'Filing failed' };

// The page is told of these papers and no others: the newest fifty with the desk, all of them in the list.
async function waiting(page, docs, more = () => ({})) {
  // Made-up documents have no file to picture. On the context, which still answers for one asked for as the test ends.
  await page.context().route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/documents?status=needs*', (route) => route.fulfill({ json: { documents: docs(), total: docs().length, next_cursor: '' } }));
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    try {
      const json = await (await route.fetch()).json();
      await route.fulfill({ json: { ...json, processing: [], processing_total: 0, held: [], rules_need: [], warnings: [], needs_look: docs().slice(0, 50), needs_look_total: docs().length, ...more() } });
    } catch (e) {
      if (!/disposed|closed|Test ended/.test(e.message)) throw e;
    }
  });
}
const comeBack = (page) => page.evaluate(() => dispatchEvent(new Event('focus')));

test('Retry all covers the papers older than the rows the desk was sent', async ({ page }) => {
  const docs = many(60, failed);
  await waiting(page, () => docs);
  let sent;
  await page.route('**/api/bulk', (route) => { sent = route.request().postDataJSON(); return route.fulfill({ json: { batch: 'b', count: 60 } }); });
  await page.goto('/#/activity');
  await expect(bar(page)).toContainText('Filing them failed');
  await expect(bar(page)).toContainText('It happened to 60 papers. Nothing is lost.');
  await ready(page);
  await button(bar(page), 'Retry all 60').click();
  await expect(page.locator('.toasts')).toContainText('Trying 60 documents again');
  expect(sent).toMatchObject({ op: 'rerun', what: 'retry' });
  expect(sent.ids.sort((a, b) => a - b)).toEqual(docs.map((d) => d.id));
});

test('the number in a question about many goes down with those settled elsewhere', async ({ page }) => {
  let docs = many(3, failed);
  await waiting(page, () => docs);
  await page.goto('/#/activity');
  await expect(button(bar(page), 'Retry all 3')).toBeVisible();
  docs = docs.slice(1);
  await comeBack(page);
  await expect(button(bar(page), 'Retry all 2')).toBeVisible();
  await expect(bar(page)).toContainText('It happened to 2 papers.');
});

test('one question about the missing key counts every paper waiting for it, listed or not', async ({ page }) => {
  await waiting(page, () => many(60, { cause: 'no_key', can_retry: false }));
  await page.goto('/#/activity');
  await expect(bar(page)).toContainText('There is no AI key');
  await expect(bar(page)).toContainText('60 papers can’t be read without one. One key files them all.');
  await expect(line(page)).toHaveText('60 papers need you');
});

test('each reason is asked about apart, and every paper is counted', async ({ page }) => {
  const docs = [...many(2, { cause: 'no_key', can_retry: false }), ...many(2, failed, 200), ...many(3, { cause: 'doubt' }, 300)];
  await waiting(page, () => docs);
  // The pile reads the paper after the one on show ahead, and these are made up.
  await page.context().route(/\/api\/documents\/300(\/|\?|$)/, (route) => {
    const [, part] = new URL(route.request().url()).pathname.split('/300');
    if (part === '/review') return route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: '', doubts: [] } });
    if (part) return route.fulfill({ status: 204 });
    return route.fulfill({ json: { ...docs.at(-3), collection: { id: 1, name: 'Household' }, tags: [], people: [], history: [] } });
  });
  await page.goto('/#/activity');
  await expect(bar(page)).toContainText('2 papers can’t be read without one.');
  await expect(bar(page).locator('.rv-left')).toHaveText('7 left');
  await expect(line(page)).toHaveText('7 papers need you');
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('It happened to 2 papers.');
});

for (const user of ['sam', 'robin']) {
  test.describe(`${user}, who is no admin`, () => {
    test.use({ user });

    test('is told that papers waiting for a key wait for an admin, and not that all is done', async ({ page }) => {
      await waiting(page, () => many(6, { cause: 'no_key', can_retry: false }), () => ({ needs_look_causes: { no_key: 6 } }));
      await page.goto('/#/activity');
      const card = page.locator('.rv-bar');
      await expect(card).toContainText('6 papers wait for an admin');
      await expect(card).toContainText('An admin can add the AI key in Settings.');
      await expect(card.locator('.rv-left')).toBeHidden();
    });
  });
}

test('a new Archive asks for its first paper', async ({ page }) => {
  await waiting(page, () => [], () => ({ new: true, came: [], changed: [], processing: [] }));
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Put your first paper here' })).toBeVisible();
  await expect(line(page)).toHaveText('Ready');
  const chooser = page.waitForEvent('filechooser');
  await button(page.locator('.dk-first'), 'Upload').click();
  await chooser;
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('a long instruction’s note ends above the question, so that its buttons can be pressed', async ({ page }) => {
    const paper = doc(100, { cause: 'doubt', date: '' });
    const reason = 'One instruction says that bills from Acme Energy go to Household, and the other says that anything about energy goes to Alex, so a bill from them cannot follow both of them';
    const rules = [{ list: 'filing', id: '1-2', numbers: [1, 2], reason }, { list: 'collection', numbers: [2], reason: 'No such collection' }];
    await waiting(page, () => [paper], () => ({ rules_need: rules }));
    await page.context().route(/\/api\/documents\/100(\/|\?|$)/, (route) => {
      const [, part] = new URL(route.request().url()).pathname.split('/100');
      if (part === '/review') return route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: '', doubts: [{ field: 'date', why: 'The page says only “Friday 14”', guess: null, others: [{ value: '2026-12-14' }] }] } });
      return part ? route.fulfill({ status: 204 }) : route.fulfill({ json: { ...paper, collection: { id: 1, name: 'Household' }, tags: [], people: [], history: [], actions: ['edit'] } });
    });
    await page.goto('/#/activity');
    await expect(bar(page).getByRole('heading')).toHaveText('What date should it be filed under?');
    const note = page.locator('.dk-clash');
    for (const pressed of [note.getByRole('link', { name: 'Settle: Instructions 1 and 2 clash' }), note.getByRole('button', { name: 'and 1 more' })]) {
      await expect.poll(() => pressed.evaluate((el) => {
        const r = el.getBoundingClientRect();
        return el.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2));
      })).toBe(true);
    }
    await expect(note).toContainText(reason);
  });
});

test.describe('on a paper of its own', () => {
  test.use({ ownStandin: true });

  // A paper whose questions are these, the only one that waits. details is laid over what the server says of it.
  async function paper(page, standin, doubts, details = {}) {
    await standin.control('/ai', { mode: 'error400' });
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    await standin.control('/ai', { mode: 'ok' });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts } }));
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const json = await (await route.fetch()).json();
      await route.fulfill({ json: { ...json, ...details } });
    });
    await rows(page, (docs) => docs.filter((d) => d.id === id));
    return id;
  }

  const doubt = (field, why, others = []) => ({ field, why, guess: null, others: others.map((value) => ({ value })) });
  const TWO = [doubt('sender', 'Someone else may have sent it', ['Acme Energy']), doubt('title', 'Two titles fit it', ['Water bill'])];
  const readIt = async (page) => {
    await expect(bar(page)).toBeVisible();
    await ready(page);
  };
  const grown = (page) => page.getByRole('dialog', { name: 'Papers that need you' });

  test('what was answered stands above the next question, and can be changed', async ({ page, standin }) => {
    await paper(page, standin, TWO);
    await page.goto('/#/activity');
    await readIt(page);
    await button(bar(page), 'Acme Energy').click();
    await expect(bar(page).getByRole('heading')).toHaveText('What should it be called?');
    await expect(bar(page)).toContainText('Sender: Acme Energy');
    await button(bar(page), 'Change Sender: Acme Energy').click();
    await expect(bar(page).getByRole('heading')).toHaveText('Who is it from?');
    await expect(bar(page)).not.toContainText('Sender: Acme Energy');
  });

  test('Back goes back to the question before it goes to the paper before', async ({ page, standin }) => {
    const id = await paper(page, standin, TWO);
    await page.goto(`/#/review/${id}`);
    await readIt(page);
    await button(bar(page), 'Acme Energy').click();
    await expect(bar(page).getByRole('heading')).toHaveText('What should it be called?');
    // A press this soon after a question appears is ignored.
    await ready(page);
    await button(grown(page), 'Back').click();
    await expect(bar(page).getByRole('heading')).toHaveText('Who is it from?');
  });

  test('a name nobody has used is said to be new', async ({ page, standin }) => {
    await paper(page, standin, [TWO[0]]);
    await page.goto('/#/activity');
    await readIt(page);
    await button(bar(page), 'Someone else…').click();
    const field = bar(page).getByRole('textbox', { name: 'Sender' });
    await field.fill('Zyx Works');
    await expect(bar(page).getByRole('status')).toHaveText('“Zyx Works” would be a new name.');
    await field.fill('');
    await expect(bar(page).getByRole('status')).toHaveText('');
  });

  test('with no date on the paper, the one date suggested is the answer Enter gives', async ({ page, standin }) => {
    const id = await paper(page, standin, [doubt('date', 'The date is missing', ['2026-12-14'])], { date: '' });
    await page.goto(`/#/review/${id}`);
    await readIt(page);
    await expect(bar(page).locator('[data-main]')).toHaveText('14 December 2026');
    await expect(bar(page).locator('[data-main]')).toBeFocused();
    // A press this soon after a question appears is ignored.
    await ready(page);
    await page.keyboard.press('Enter');
    await expect.poll(async () => (await (await page.request.get(`/api/documents/${id}`)).json()).date).toBe('2026-12-14');
  });

  test('where several dates are suggested, the button that asks for another one stands out', async ({ page, standin }) => {
    await paper(page, standin, [doubt('date', 'Two dates appear on it', ['2026-12-14', '2026-12-21'])], { date: '' });
    await page.goto('/#/activity');
    await expect(bar(page).locator('[data-main]')).toHaveText('Another date…');
  });

  test('a collection is a folder to press', async ({ page, standin }) => {
    const id = await paper(page, standin, [], { waiting: true });
    const { collection } = await (await page.request.get(`/api/documents/${id}`)).json();
    const { collections } = await (await page.request.get('/api/me')).json();
    const other = collections.find((c) => c.id !== collection.id);
    await page.goto('/#/activity');
    await readIt(page);
    await bar(page).getByRole('group', { name: 'Another collection' }).getByRole('button', { name: other.name, exact: true }).click();
    await expect.poll(async () => (await (await page.request.get(`/api/documents/${id}`)).json()).collection.id).toBe(other.id);
  });

  test('one the AI was not asked about says why, with no offer to try it again', async ({ page, standin }) => {
    await paper(page, standin, []);
    await page.route('**/api/documents/*/review', (route) => route.fulfill({ json: { cause: 'locked', can_retry: false, reason: 'Password protected', doubts: [] } }));
    await page.goto('/#/activity');
    await expect(bar(page)).toContainText('This file is locked');
    await expect(bar(page)).toContainText('Archive can’t open it without its password. Upload a copy saved without one, or file this one as it is, unread.');
    await expect(button(bar(page), 'Try again')).toHaveCount(0);
    await expect(line(page)).toHaveText(/^1 paper .*you$|^1 paper and/);
  });

  test('one that could not be read can still be looked at, though that is not what Enter gives', async ({ page, standin }) => {
    const id = await paper(page, standin, []);
    await page.route('**/api/documents/*/review', (route) => route.fulfill({ json: { cause: 'ai_down', can_retry: true, reason: 'AI provider unavailable', doubts: [] } }));
    await page.goto('/#/activity');
    await expect(bar(page).locator('[data-main]')).toHaveText('Try again');
    await button(bar(page), 'Open the document').click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  });

  test('once the last is answered the cup says how much was settled', async ({ page, standin }) => {
    await paper(page, standin, [TWO[0]]);
    await page.goto('/#/activity');
    await readIt(page);
    await page.route(/\/api\/activity(\?|$)/, async (route) => {
      const json = await (await route.fetch()).json();
      await route.fulfill({ json: { ...json, needs_look: [], needs_look_total: 0, held: [], rules_need: [], warnings: [] } });
    });
    await button(bar(page), 'Acme Energy').click();
    await expect(page.getByRole('heading', { name: 'Nothing needs you' })).toBeVisible();
    await expect(page.getByText('1 thing settled. New papers file themselves.')).toBeVisible();
  });

  test('one somebody else settles says who did', async ({ page, standin }) => {
    const id = await paper(page, standin, [TWO[0]]);
    await page.goto(`/#/review/${id}`);
    await readIt(page);
    await page.route(`**/api/documents/${id}`, async (route) => {
      const json = await (await route.fetch()).json();
      const theirs = { id: 900000, kind: 'edit', field: 'sender', what: '', who: 'Sam Okafor', by_claude: false, at: new Date().toISOString(), undone: false, can_undo: false };
      await route.fulfill({ json: { ...json, status: 'ready', sender: { id: 1, name: 'Globex Water' }, history: [theirs, ...json.history] } });
    });
    await page.unroute('**/api/documents?status=needs*');
    await page.route('**/api/documents?status=needs*', (route) => route.fulfill({ json: { documents: [], total: 0, next_cursor: '' } }));
    await page.route(/\/api\/activity(\?|$)/, async (route) => {
      const json = await (await route.fetch()).json();
      await route.fulfill({ json: { ...json, needs_look: [], needs_look_total: 0 } });
    });
    await comeBack(page);
    await expect(bar(page)).toContainText('Sam Okafor settled this one');
    await expect(bar(page)).toContainText('Filed from Globex Water, just now. Your answer was not needed.');
  });

  test('a paper whose sender’s address is unknown is said to have come by email', async ({ page, standin }) => {
    const id = await paper(page, standin, [TWO[0]], { via: { how: 'email' } });
    await page.goto(`/#/review/${id}`);
    await expect(grown(page)).toContainText('by email');
    await expect(grown(page)).not.toContainText('undefined');
  });
});
