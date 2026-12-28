// Going through the papers that need an answer, without a screen: a view that only notes what it is told, and a server
// made up in the page.
const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });

test.beforeEach(async ({ page }) => {
  // Neither Activity nor Review: a sitting stands on any screen.
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  await page.evaluate(async () => {
    const { api } = await window.appModule('api.js');
    const sitting = await window.appModule('review/sitting.js');
    const real = window.fetch;
    // docs: what the server holds. calls: what it was asked, changes and whole lists alone. gate: what a change waits for.
    const w = window.w = { docs: new Map(), calls: [], log: [], toasts: [], gate: null, answer: null, admin: true, text: null, words: null };
    const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const plain = ({ doubts, ...doc }) => structuredClone(doc);

    w.paper = (id, more) => {
      const doc = {
        id, title: `Paper ${id}`, file: `${id}.pdf`, status: 'needs', in_trash: false, actions: ['edit', 'rerun'], cause: 'doubt', can_retry: false, reason: 'Not sure',
        doubts: [{ field: 'sender', why: 'Not sure', others: [] }], sender: { id: 1, name: 'Acme Energy' }, type: null, date: '2026-01-05',
        people: [], tags: [], attributes: [], collection: { id: 1, name: 'Home' }, history: [], pages: 1, ...more,
      };
      w.docs.set(id, doc);
      return doc;
    };
    w.waiting = () => [...w.docs.values()].filter((d) => d.status === 'needs').sort((a, b) => b.id - a.id).map(plain);
    w.settle = (id) => { w.docs.get(id).status = 'ready'; };

    window.fetch = async (path, init = {}) => {
      const url = new URL(path, location.href);
      const method = init.method || 'GET';
      const body = init.body && JSON.parse(init.body);
      const [, id, part] = url.pathname.match(/^\/api\/documents\/(\d+)(?:\/(\w+))?$/) || [];
      const list = url.pathname === '/api/documents' && url.searchParams.get('status') === 'needs';
      if (!id && !list && !/^\/api\/(bulk|values|history)/.test(url.pathname)) return real(path, init);
      if (list) {
        w.calls.push('list');
        if (w.listFails) return json({ error: 'The disk is full' }, 500);
        return json({ documents: w.waiting(), next_cursor: '' });
      }
      if (url.pathname.startsWith('/api/values')) return json({ values: [] });
      const doc = w.docs.get(Number(id));
      if (method === 'GET') {
        if (!doc) return json({ error: 'Not found' }, 404);
        return json(part === 'review' ? { cause: doc.cause, can_retry: doc.can_retry, reason: doc.reason, doubts: doc.doubts } : plain(doc));
      }
      w.calls.push({ method, path: url.pathname, body });
      if (w.gate) await w.gate;
      const other = w.answer?.({ method, path: url.pathname, body });
      if (other) return other;
      if (url.pathname === '/api/bulk') {
        body.ids.forEach((n) => { w.docs.get(n).status = 'processing'; });
        return json({ count: body.ids.length });
      }
      if (url.pathname.startsWith('/api/history')) {
        const back = [...w.docs.values()].find((d) => d.history.some((e) => e.id === Number(url.pathname.split('/')[3])));
        back.status = 'needs';
        back.history = [];
        return json({});
      }
      if (part === 'rerun') { doc.status = 'processing'; return json({}); }
      if (body.sender) doc.sender = { id: 2, name: body.sender.name };
      if (body.title) doc.title = body.title;
      if (body.collection) doc.collection = { id: body.collection, name: 'Work' };
      doc.status = 'ready';
      doc.history = [...doc.history, { id: 1000 + doc.id, kind: 'edit', can_undo: true }];
      return json(plain(doc));
    };

    const ctx = {
      api, me: () => ({ attributes: ['sender', 'type', 'person', 'tag', 'note'].map((key) => ({ key, name: key, kind: 'one', builtin: key })), collections: [{ id: 1, name: 'Home' }, { id: 2, name: 'Work' }] }),
      can: (right) => right !== 'manage_settings' || w.admin,
      refreshMe: async () => {}, navigate: () => {},
      toast(text, more = {}) { w.toasts.push({ text, ...more }); w.log.push(`said ${text}`); return { close() {} }; },
    };
    const named = (s) => (s.problem ? 'problem' : s.ended ? 'end' : s.step.docs.map((d) => d.id).join('+') + (s.step.done ? ` ${s.step.done}` : ''));
    const field = document.createElement('input');
    const view = {
      draw() { w.text = null; w.log.push(`drew ${named(sitting.now())}`); view.question(); },
      question() {
        const s = sitting.now();
        w.drawn = named(s);
        const open = !s.ended && !s.problem && s.editing;
        if (open !== (w.text !== null)) {
          field.value = field.defaultValue = '';
          field.readOnly = false;
        }
        if (open && s.kept() !== undefined) field.value = s.kept();
        w.text = open ? field : null;
      },
      progress() {}, mark() {}, busy() {}, loading() {},
      field: () => w.text,
      ask: (text) => { w.log.push(`asked ${text}`); return { answer: Promise.resolve(w.leave ?? false), leave() {}, words: document.createElement('p') }; },
      filed: (step, doc) => { w.log.push(`filed ${doc.id}`); return w.words; },
    };

    // A press long enough after the question came up.
    w.late = () => ({ timeStamp: performance.now() + 5000, detail: 1 });
    w.until = async (test) => {
      for (let i = 0; i < 400; i++) {
        if (test()) return;
        await new Promise((done) => setTimeout(done, 10));
      }
      throw new Error(`never: ${test}; ${JSON.stringify(w.log)}`);
    };
    w.open = async (opts) => { await sitting.open(ctx, view, opts); return (w.s = sitting.now()); };
    // What the desk reads: the newest of all that wait.
    w.list = (count = 50, asked = performance.now()) => ({ rows: w.waiting().slice(0, count), total: w.waiting().length, asked });
    w.read = async (...of) => { w.s.feed(w.list(...of)); await w.rest(); };
    // Until everything under way has come back: the made-up server answers at once.
    w.rest = () => new Promise((done) => setTimeout(done, 60));
    w.show = () => w.drawn;
    w.order = () => w.s.steps.map((s) => s.docs.map((d) => d.id).join('+'));
    w.sent = () => w.calls.filter((c) => c !== 'list');
    w.lists = () => w.calls.filter((c) => c === 'list').length;
    w.type = (text) => { w.s.edit(w.s.on, true, w.late()); field.value = text; };
    // The next change is made but its answer is lost, or never reaches the server.
    w.lose = (made) => {
      w.answer = ({ body }) => {
        w.answer = null;
        if (made) body.ids.forEach((n) => { w.docs.get(n).status = 'processing'; });
        throw new TypeError('lost');
      };
    };
  });
});

test.describe('an action', () => {
  test('drawn for the question or the paper before sends nothing', async ({ page }) => {
    const got = await page.evaluate(async () => {
      const { s } = Object.assign(w, { s: null });
      w.paper(1);
      w.paper(2, { doubts: [{ field: 'sender', why: '', others: [] }, { field: 'title', why: '', others: [] }] });
      await w.open({});
      const first = w.s.on;
      const taken = [w.s.answer(first, 'Acme', false, w.late())];
      taken.push(w.s.answer(first, 'Acme', false, w.late()), w.s.asIs(first, w.late()), w.s.edit(first, true, w.late()), w.s.save(first, w.late()));
      const second = w.s.on;
      w.s.next();
      await w.until(() => w.show() === '1');
      taken.push(w.s.answer(second, 'Rent', false, w.late()), w.s.retry(second, w.late()), w.s.key(second, w.late()), w.s.cancel(second));
      await w.rest();
      return { s, taken, sent: w.sent(), show: w.show() };
    });
    expect(got.taken).toEqual([true, ...Array(8).fill(false)]);
    expect(got.sent).toEqual([]);
    expect(got.show).toBe('1');
  });

  test('within the first moment, or by the second click of a double click, is not taken', async ({ page }) => {
    const taken = await page.evaluate(async () => {
      w.paper(1);
      await w.open({});
      const at = (ms, detail = 1) => ({ timeStamp: w.s.since + ms, detail });
      return [w.s.asIs(w.s.on, at(300)), w.s.asIs(w.s.on, at(900, 2)), w.sent().length, w.s.asIs(w.s.on, at(400))];
    });
    expect(taken).toEqual([false, false, 0, true]);
  });

  test('saved after the sitting has ended is still said to be filed, in its collection', async ({ page }) => {
    const said = await page.evaluate(async () => {
      w.paper(1, { doubts: [{ field: 'collection', why: '', others: [] }], waiting: true, fix: 'collection' });
      await w.open({});
      let go;
      w.gate = new Promise((done) => { go = done; });
      w.s.answer(w.s.on, 2, false, w.late());
      await w.until(() => w.sent().length);
      w.s.end();
      go();
      await w.until(() => w.toasts.length);
      return w.toasts[0].text;
    });
    expect(said).toMatch(/^Filed/);
  });
});

test('two answers to one paper go in one save, and the view hears of the filing before the next paper is drawn', async ({ page }) => {
  const got = await page.evaluate(async () => {
    w.paper(1);
    w.paper(2, { doubts: [{ field: 'sender', why: '', others: [] }, { field: 'title', why: '', others: [] }] });
    w.words = { text: 'Filed in Home', mark: 'folder' };
    await w.open({});
    w.s.answer(w.s.on, 'Northwind', false, w.late());
    const between = w.sent().length;
    w.s.answer(w.s.on, 'Rent', false, w.late());
    await w.until(() => w.toasts.length);
    return { between, sent: w.sent(), log: w.log, toast: { ...w.toasts[0], undo: !!w.toasts[0].undo } };
  });
  expect(got.between).toBe(0);
  expect(got.sent).toHaveLength(1);
  expect(got.sent[0].body).toMatchObject({ sender: { name: 'Northwind' }, title: 'Rent' });
  expect(got.log.indexOf('filed 2')).toBeLessThan(got.log.indexOf('drew 1'));
  expect(got.toast).toMatchObject({ text: 'Filed in Home', mark: 'folder', undo: true });
});

test.describe('the order', () => {
  test('text typed stays with its paper while another is looked at', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.type('Northw');
      w.s.visit(1);
      await w.until(() => w.show() === '1');
      const asks = w.s.leaving() !== true;
      const other = w.text;
      w.s.visit(2);
      await w.until(() => w.show() === '2');
      return { asks, other, text: w.text.value, unknown: w.s.visit(99) };
    });
    expect(got).toEqual({ asks: true, other: null, text: 'Northw', unknown: false });
  });

  test('the last answer ends it, and its Undo puts the paper back on top', async ({ page }) => {
    const got = await page.evaluate(async () => {
      w.paper(1);
      await w.open({});
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.toasts.length);
      const end = [w.show(), w.s.on];
      await w.toasts[0].undo();
      return { end, show: w.show(), left: w.s.left };
    });
    expect(got).toEqual({ end: ['end', null], show: '1', left: 1 });
  });
});

test.describe('many for one reason', () => {
  const alone = ['doubt', 'locked', 'unreadable', 'too_large'];
  const together = ['no_key', 'key_refused', 'no_credit', 'ai_down', 'ai_refused', 'failed', 'unread_pages', 'no_text'];

  test('are asked about once, for the causes that are not the paper’s own', async ({ page }) => {
    const got = await page.evaluate(async (causes) => {
      let id = 0;
      const groups = {};
      for (const cause of causes) {
        w.docs.clear();
        const can_retry = !/key/.test(cause) && !['doubt', 'locked', 'unreadable', 'too_large'].includes(cause);
        w.paper(++id, { cause, can_retry });
        w.paper(++id);
        w.paper(++id, { cause, can_retry });
        await w.open({ groups: true });
        groups[cause] = w.s.steps.map((s) => s.docs.length);
        w.s.end();
      }
      return groups;
    }, [...alone, ...together]);
    for (const cause of alone) expect(got[cause], cause).toEqual([1, 1, 1]);
    for (const cause of together) expect(got[cause], cause).toEqual([2, 1]);
  });

  test('one that has been read again already is asked about alone, and so is a single one', async ({ page }) => {
    const order = await page.evaluate(async () => {
      const again = { cause: 'unread_pages', can_retry: true };
      w.paper(1, again);
      w.paper(2, { ...again, retried: true });
      w.paper(3, { cause: 'failed', can_retry: true });
      w.paper(4, again);
      await w.open({ groups: true });
      return w.order();
    });
    expect(order).toEqual(['4+1', '3', '2']);
  });

  test('all of them are tried again in requests of 500, but for those settled meanwhile', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 502; id++) w.paper(id, { cause: 'ai_down', can_retry: true });
      await w.open({ ...w.list(600), groups: true });
      w.settle(7);
      w.s.retryAll(w.s.on, w.late());
      await w.until(() => w.toasts.length);
      return { sent: w.sent().map((c) => [c.path, c.body.op, c.body.what, c.body.ids.length, c.body.ids.includes(7)]), said: w.toasts[0].text, show: w.show() };
    });
    expect(got).toEqual({ sent: [['/api/bulk', 'rerun', 'retry', 500, false], ['/api/bulk', 'rerun', 'retry', 1, false]], said: 'Reading 501 documents again', show: 'end' });
  });

  for (const made of [true, false]) {
    test(`a try whose answer was lost ${made ? 'after' : 'before'} it arrived is found out, and not sent twice`, async ({ page }) => {
      const got = await page.evaluate(async (made) => {
        [1, 2].forEach((id) => w.paper(id, { cause: 'ai_down', can_retry: true }));
        await w.open({ groups: true });
        w.lose(made);
        w.s.retryAll(w.s.on, w.late());
        await w.until(() => w.toasts.length);
        return { sent: w.sent().length, said: w.toasts[0].text, left: w.s.left };
      }, made);
      expect(got.sent).toBe(1);
      expect(got.said).toMatch(made ? /^Reading 2 documents again/ : /^Not read again/);
      expect(got.left).toBe(made ? 0 : 2);
    });
  }
});
