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
    const { barParts } = await window.appModule('review/bar.js');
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
      if (!id && !list && !/^\/api\/(bulk|values|history|copies)/.test(url.pathname)) return real(path, init);
      if (list) {
        w.calls.push('list');
        if (w.listFails) return json({ error: 'The disk is full' }, 500);
        return json({ documents: w.waiting(), next_cursor: '' });
      }
      if (url.pathname.startsWith('/api/values')) {
        if (w.slow) await w.slow;
        return json({ values: [{ name: 'Northwind' }] });
      }
      const doc = w.docs.get(Number(id));
      if (method === 'GET') {
        // A paper in the Trash is still shown, and has no question.
        if (!doc || part === 'review' && doc.in_trash) return json({ error: 'Not found' }, 404);
        return json(part === 'review' ? { cause: doc.cause, can_retry: doc.can_retry, reason: doc.reason, doubts: doc.doubts, copy: doc.copy } : plain(doc));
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
      doc.history = [...doc.history, { id: 1000 * (doc.history.length + 1) + doc.id, kind: 'edit', can_undo: true, who: 'Alex' }];
      return json(plain(doc));
    };

    const ctx = {
      api, me: () => ({ user: { id: 1, name: 'Alex' }, trash_days: 30, attributes: ['sender', 'type', 'person', 'tag', 'note'].map((key) => ({ key, name: key, kind: 'one', builtin: key })), collections: [{ id: 1, name: 'Home' }, { id: 2, name: 'Work' }] }),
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
      progress() {}, mark() {}, busy() {}, loading() {}, started: () => w.started,
      field: () => w.text,
      ask: (text) => { w.log.push(`asked ${text}`); return { answer: Promise.resolve(w.leave ?? false), leave() {}, words: document.createElement('p') }; },
      filed: (step, doc) => { w.log.push(`filed ${doc.id}`); return w.words; },
    };

    // A press long enough after the question came up, also where it has yet to be seen.
    w.late = () => ({ timeStamp: Infinity, detail: 1 });
    // The first moment counts from when the question is on the screen.
    w.seen = () => w.until(() => Number.isFinite(w.s.since));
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
    // What the card says was answered here before.
    w.before = () => barParts({ step: w.s.step, data: w.s.step.data, on: {}, me: ctx.me() }).given.map((el) => el.textContent).join(' ');
    // Paper 2 asks about two scans; keeping both is saved, and it then asks about another two.
    w.askedTwice = async () => {
      const pair = (id) => ({ id, title: 'Paper 2', look: { suggest: '' }, new: { id: 2 }, old: { id: id + 10 } });
      w.paper(1);
      const doc = w.paper(2, { copy: pair(20) });
      await w.open({});
      w.answer = () => {
        w.answer = null;
        doc.copy = pair(21);
        doc.history = [{ id: 7, field: 'copy', what: 'Kept both scans', can_undo: true, who: 'Alex' }];
        return json({ kept: 2, entry: 7 });
      };
      w.s.keep(w.s.on, 'both', w.late());
      await w.until(() => w.toasts.length && w.s.step.data?.copy?.id === 21 && !w.s.saving);
    };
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
      await w.seen();
      const at = (ms, detail = 1) => ({ timeStamp: w.s.since + ms, detail });
      return [w.s.asIs(w.s.on, at(300)), w.s.asIs(w.s.on, at(900, 2)), w.sent().length, w.s.asIs(w.s.on, at(400))];
    });
    expect(taken).toEqual([false, false, 0, true]);
  });

  test('by the second click of a double click on what put it there is not taken, though the question is an old one', async ({ page }) => {
    const taken = await page.evaluate(async () => {
      w.paper(1);
      await w.open({});
      await w.seen();
      await new Promise((done) => setTimeout(done, 1100));
      const { s } = w;
      const now = (detail) => ({ timeStamp: performance.now() + 50, detail });
      const second = () => s.answer(s.on, 'Notice', false, now(2));
      s.edit(s.on, true, now(1));
      const said = [second()];
      s.cancel(s.on);
      said.push(second());
      await new Promise((done) => setTimeout(done, 1100));
      s.moved();
      said.push(second(), w.sent().length, s.answer(s.on, 'Notice', false, now(1)));
      return said;
    });
    expect(taken).toEqual([false, false, false, 0, true]);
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

// Calls move twice around one frame, with the frames and tasks stepped by hand: whether the time is set once the
// first call's wait has ended, and once the second's has.
const twice = (page, move) => page.evaluate(async (move) => {
  const { A, newlyThere } = await window.appModule('activity/ui.js');
  const calls = {
    activity: [() => newlyThere(), () => (A.st ??= {}).since],
    sitting: [() => w.s.moved(), () => w.s.laid],
  };
  const [call, time] = calls[move];
  if (move === 'activity') A.st = {};
  const real = [window.requestAnimationFrame, window.setTimeout];
  const frames = [];
  const tasks = [];
  window.requestAnimationFrame = (fn) => frames.push(fn);
  window.setTimeout = (fn) => tasks.push(fn);
  try {
    const frame = () => frames.splice(0).forEach((fn) => fn());
    call();
    frame();
    call();
    tasks.shift()();
    const early = Number.isFinite(time());
    frame();
    tasks.shift()();
    return [early, Number.isFinite(time())];
  } finally {
    [window.requestAnimationFrame, window.setTimeout] = real;
  }
}, move);

test('a second move before a paint is not counted from the first one’s', async ({ page }) => {
  await page.evaluate(async () => { w.paper(1); await w.open({}); await w.seen(); });
  expect(await twice(page, 'sitting')).toEqual([false, true]);
  expect(await twice(page, 'activity')).toEqual([false, true]);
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

test('every answer a paper still asks for goes from one press, and none where one is missing', async ({ page }) => {
  const got = await page.evaluate(async () => {
    w.paper(1, { doubts: [{ field: 'sender', why: '', others: [] }, { field: 'title', why: '', others: [] }] });
    await w.open({});
    const short = w.s.answerAll(w.s.on, [['Northwind', true]], w.late());
    const all = w.s.answerAll(w.s.on, [['Northwind', true], ['Rent', true]], w.late());
    await w.until(() => w.toasts.length);
    return { short, all, sent: w.sent() };
  });
  expect(got).toMatchObject({ short: false, all: true });
  expect(got.sent).toHaveLength(1);
  expect(got.sent[0].body).toMatchObject({ sender: { name: 'Northwind' }, title: 'Rent' });
});

test('a paper put in Trash goes without a word, and only a list asked for afterwards brings it back', async ({ page }) => {
  const got = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    const old = w.list();
    await w.rest();
    w.docs.get(2).in_trash = true;
    const taken = w.s.drop(2);
    await w.until(() => w.show() === '1');
    w.s.feed(old);
    const gone = w.order();
    w.docs.get(2).in_trash = false;
    await w.read();
    return { taken, gone, back: w.order(), show: w.show(), said: w.toasts.length };
  });
  expect(got).toEqual({ taken: true, gone: ['1'], back: ['1', '2'], show: '1', said: 0 });
});

test('the last paper put in Trash ends it, and none goes while an answer is on its way', async ({ page }) => {
  const got = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    let go;
    w.gate = new Promise((done) => { go = done; });
    w.s.asIs(w.s.on, w.late());
    await w.until(() => w.sent().length);
    const during = w.s.drop(1);
    go();
    await w.until(() => w.toasts.length);
    w.docs.get(1).in_trash = true;
    w.s.drop(1);
    return { during, show: w.show(), left: w.s.left };
  });
  expect(got).toEqual({ during: false, show: 'end', left: 0 });
});

test.describe('the order', () => {
  test('skipped papers come round again and again, and the only one left stays', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2, 3].forEach((id) => w.paper(id));
      await w.open({});
      const seen = [w.show()];
      for (let i = 0; i < 6; i++) {
        const { on } = w.s;
        w.s.next();
        await w.until(() => w.s.on !== on);
        seen.push(w.show());
      }
      w.settle(2);
      w.settle(1);
      await w.read();
      w.s.next();
      await w.rest();
      return { seen, last: w.show() };
    });
    expect(got.seen).toEqual(['3', '2', '1', '3', '2', '1', '3']);
    expect(got.last).toBe('3');
  });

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

  test('a paper settled elsewhere while on show stays, and goes when the person does', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      const { on } = w.s;
      w.settle(2);
      await w.read();
      const show = w.show();
      const taken = w.s.asIs(on, w.late());
      w.s.next();
      await w.until(() => w.show() === '1');
      return { show, taken, sent: w.sent(), left: w.s.left };
    });
    expect(got).toEqual({ show: '2 gone', taken: false, sent: [], left: 1 });
  });

  test('one settled elsewhere under what is typed can be left behind for good', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.type('Northw');
      w.settle(2);
      await w.read();
      const stays = [w.show(), w.text.value];
      w.s.next();
      await w.until(() => w.show() === '1');
      const { left } = w.s;
      w.type('Oakr');
      w.settle(1);
      await w.read();
      w.s.next();
      await w.rest();
      return { stays, left, show: w.show(), sent: w.sent() };
    });
    expect(got).toEqual({ stays: ['2', 'Northw'], left: 1, show: 'end', sent: [] });
  });

  test('one settled elsewhere under what is typed, and put back to wait, is only skipped', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.type('Northw');
      w.settle(2);
      await w.read();
      w.docs.get(2).status = 'needs';
      await w.read();
      w.s.next();
      await w.until(() => w.show() === '1');
      const { left } = w.s;
      w.s.next();
      await w.until(() => w.show() === '2');
      return { left, text: w.text?.value };
    });
    expect(got).toEqual({ left: 2, text: 'Northw' });
  });

  test('a typed answer that is saved is not asked about while the next paper loads', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      const made = window.fetch;
      window.fetch = (path, init) => (String(path).endsWith('/1/review') ? new Promise(() => {}) : made(path, init));
      await w.open({});
      w.type('Northwind');
      w.s.save(w.s.on, w.late());
      await w.until(() => w.s.loading);
      const leaves = await w.s.leaving();
      return { leaves, asked: w.log.filter((l) => l.startsWith('asked')), sent: w.sent().length };
    });
    expect(got).toEqual({ leaves: true, asked: [], sent: 1 });
  });

  test('Undo keeps what is typed on the paper that lay on top', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      const [step] = w.s.steps;
      const texts = [];
      for (const undo of [() => w.toasts.at(-1).undo(), () => w.s.undo(step)]) {
        w.s.asIs(w.s.on, w.late());
        await w.until(() => w.show() === '1');
        if (!w.text) w.type('Northw');
        await undo();
        await w.until(() => w.show() === '2');
        w.s.visit(1);
        await w.until(() => w.show() === '1');
        texts.push(w.text?.value);
        w.s.visit(2);
        await w.until(() => w.show() === '2');
      }
      return { texts, asked: w.log.filter((l) => l.startsWith('asked')) };
    });
    expect(got).toEqual({ texts: ['Northw', 'Northw'], asked: [] });
  });

  test('names found for one paper are not offered on the next', async ({ page }) => {
    const names = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.type('Oakr');
      w.s.visit(1);
      await w.until(() => w.show() === '1');
      w.type('Northw');
      let go;
      w.slow = new Promise((done) => { go = done; });
      const found = w.s.suggest('Northw');
      w.s.visit(2);
      await w.until(() => w.show() === '2' && w.text);
      go();
      return (await found) ?? 'none';
    });
    expect(names).toBe('none');
  });

  test('a paper that is out of the person’s sight does not stay on show', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.docs.delete(2);
      await w.read();
      await w.until(() => w.show() === '1');
      return { order: w.order(), said: w.toasts.map((t) => t.text) };
    });
    expect(got).toEqual({ order: ['1'], said: ['That one is no longer here'] });
  });

  test('a scan that somebody else dropped while it is on show stays, and goes when the person does', async ({ page }) => {
    const got = await page.evaluate(async () => {
      w.paper(1);
      const doc = w.paper(2, { copy: { id: 20, title: 'Paper 2', look: { suggest: '' }, new: { id: 2 }, old: { id: 12 } } });
      await w.open({});
      // They kept the old one.
      Object.assign(doc, { status: 'ready', in_trash: true });
      await w.read();
      return { show: w.show(), said: w.toasts.map((t) => t.text) };
    });
    expect(got).toEqual({ show: '2 gone', said: [] });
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

  test('those that come later join the one on show, which stays on top, and no press meant for it alone takes them all', async ({ page }) => {
    const got = await page.evaluate(async () => {
      const down = { cause: 'ai_down', can_retry: true };
      w.paper(1, down);
      await w.open({ groups: true });
      const alone = w.s.on;
      w.paper(2, down);
      w.paper(3);
      w.paper(4, down);
      await w.read();
      const { s } = w;
      await w.seen();
      const at = (ms) => ({ timeStamp: s.since + ms, detail: 1 });
      const taken = [s.retry(alone, w.late()), s.retryAll(s.on, at(100))];
      const show = w.show();
      taken.push(s.retryAll(s.on, at(400)));
      await w.until(() => w.toasts.length);
      return { show, taken, ids: w.sent().flatMap((c) => c.body.ids) };
    });
    expect(got).toEqual({ show: '1+4+2', taken: [false, false, true], ids: [1, 4, 2] });
  });

  const begun = {
    'its box is open': () => { w.s.edit(w.s.on, true, w.late()); },
    'its answer is on its way': () => { w.gate = new Promise(() => {}); w.s.retry(w.s.on, w.late()); },
    'its view has begun on it': () => { w.started = true; },
  };
  for (const [what, begin] of Object.entries(begun)) {
    test(`those that come later leave the one on show alone where ${what}`, async ({ page }) => {
      const down = { cause: 'ai_down', can_retry: true };
      await page.evaluate(async (more) => { w.paper(1, more); await w.open({ groups: true }); }, down);
      await page.evaluate(begin);
      const order = await page.evaluate(async (more) => {
        w.paper(2, more);
        w.paper(3, more);
        await w.read();
        return [w.show(), ...w.order()];
      }, down);
      expect(order).toEqual(['1', '1', '3+2']);
    });
  }

  test('all of them are tried again in requests of 500, but for those settled meanwhile', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 502; id++) w.paper(id, { cause: 'ai_down', can_retry: true });
      await w.open({ ...w.list(600), groups: true });
      w.settle(7);
      w.s.retryAll(w.s.on, w.late());
      await w.until(() => w.toasts.length);
      return { sent: w.sent().map((c) => [c.path, c.body.op, c.body.what, c.body.ids.length, c.body.ids.includes(7)]), said: w.toasts[0].text, show: w.show() };
    });
    expect(got).toEqual({ sent: [['/api/bulk', 'rerun', 'retry', 500, false], ['/api/bulk', 'rerun', 'retry', 1, false]], said: 'Trying 501 documents again', show: 'end' });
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
      expect(got.said).toMatch(made ? /^Trying 2 documents again/ : /^Not read again/);
      expect(got.left).toBe(made ? 0 : 2);
    });
  }

  test('a try that arrives long after its answer was lost is not sent again', async ({ page, expectError }) => {
    expectError(504, '/api/bulk');
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id, { cause: 'ai_down', can_retry: true }));
      await w.open({ groups: true });
      w.answer = () => { w.answer = null; return new Response('', { status: 504 }); };
      w.s.retryAll(w.s.on, w.late());
      await w.until(() => w.toasts.length);
      const doubt = w.s.left;
      [1, 2].forEach((id) => { w.docs.get(id).status = 'processing'; });
      w.s.retryAll(w.s.on, w.late());
      await w.until(() => w.s.left === 0);
      return { doubt, sent: w.sent().length };
    });
    expect(got).toEqual({ doubt: 2, sent: 1 });
  });

  test('one by one, and one picked out of them, stay apart when a list is read again', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 6; id++) w.paper(id, { cause: id > 3 ? 'failed' : 'ai_down', can_retry: true });
      await w.open({ groups: true });
      const orders = [w.order()];
      w.s.visit(2);
      await w.until(() => w.show() === '2');
      await w.read();
      orders.push(w.order());
      w.s.visit(6);
      await w.until(() => w.show() === '6');
      w.s.visit(5);
      await w.until(() => w.show() === '5');
      await w.read();
      orders.push(w.order());
      w.s.visit(3);
      await w.until(() => w.show() === '3');
      await w.read();
      orders.push(w.order());
      return orders;
    });
    expect(got).toEqual([['6+5+4', '3+2+1'], ['6+5+4', '2', '3+1'], ['6', '5', '4', '2', '3+1'], ['6', '5', '4', '2', '3', '1']]);
  });

  test('taken apart they are asked about one after the other', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2, 3].forEach((id) => w.paper(id, { cause: 'failed', can_retry: true }));
      await w.open({ groups: true });
      w.s.apart(w.s.on, w.late());
      await w.until(() => w.show() === '3');
      w.s.next();
      await w.until(() => w.show() === '2');
      await w.read();
      return w.order();
    });
    expect(got).toEqual(['3', '2', '1']);
  });

  test('those that wait for a key this person may not add lie last, and are not counted', async ({ page }) => {
    const got = await page.evaluate(async () => {
      w.admin = false;
      w.paper(1);
      w.paper(2, { cause: 'no_key' });
      w.paper(3, { cause: 'key_refused' });
      await w.open({ groups: true });
      const start = [w.order(), w.s.left, w.s.steps[1].others];
      w.s.next();
      await w.rest();
      start.push(w.show());
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '3+2');
      w.paper(4);
      await w.read();
      return [...start, w.show(), w.order()];
    });
    expect(got).toEqual([['1', '3+2'], 1, true, '1', '4', ['1', '4', '3+2']]);
  });
});

test.describe('a later list', () => {
  test('of all that wait starts it, and the newest of a longer one do not', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 60; id++) w.paper(id);
      await w.open(w.list(50));
      const long = [w.lists(), w.s.left];
      w.s.end();
      await w.open(w.list(60));
      return [...long, w.lists(), w.s.left];
    });
    expect(got).toEqual([1, 60, 1, 60]);
  });

  test('that holds the newest alone takes nothing away, and is read whole once for a new total', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 60; id++) w.paper(id);
      await w.open(w.list(50));
      await w.read(50);
      const same = [w.lists(), w.s.left];
      w.settle(1);
      w.s.feed(w.list(50));
      const before = w.s.left;
      await w.rest();
      const after = w.s.left;
      await w.read(50);
      return { same, before, after, lists: w.lists() };
    });
    expect(got).toEqual({ same: [1, 60], before: 60, after: 59, lists: 2 });
  });

  test('is read whole once more where another paper goes while it is being read', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 60; id++) w.paper(id);
      await w.open(w.list(50));
      const fetch = window.fetch;
      let arrive;
      const held = new Promise((done) => { arrive = done; });
      // Answered as things stand when it is asked for, and handed over later.
      window.fetch = async (...of) => {
        const response = await fetch(...of);
        await held;
        return response;
      };
      for (const id of [1, 2]) {
        w.settle(id);
        await w.read(50);
      }
      arrive();
      await w.rest();
      return { left: w.s.left, lists: w.lists() };
    });
    expect(got).toEqual({ left: 58, lists: 3 });
  });

  test('is not read whole for ever where the count cannot be made to fit', async ({ page }) => {
    const lists = await page.evaluate(async () => {
      for (let id = 1; id <= 60; id++) w.paper(id);
      await w.open(w.list(50));
      for (let i = 0; i < 3; i++) {
        w.s.feed({ ...w.list(50), total: 61 });
        await w.rest();
      }
      return w.lists();
    });
    expect(lists).toBe(2);
  });

  test('takes a settled paper away, but not one on show, typed on, picked for or in doubt', async ({ page }) => {
    const got = await page.evaluate(async () => {
      for (let id = 1; id <= 6; id++) w.paper(id, id === 5 ? { doubts: [{ field: 'sender', why: '', others: [] }, { field: 'title', why: '', others: [] }] } : {});
      await w.open({});
      w.type('Northw');
      w.s.visit(5);
      await w.until(() => w.show() === '5');
      w.s.answer(w.s.on, 'Northwind', false, w.late());
      w.s.visit(4);
      await w.until(() => w.show() === '4');
      // Its answer is lost, and nobody can say whether it arrived.
      w.answer = () => new Response('', { status: 504 });
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.toasts.length);
      w.s.visit(3);
      await w.until(() => w.show() === '3');
      for (let id = 1; id <= 6; id++) w.settle(id);
      await w.read();
      return { order: w.order(), show: w.show() };
    });
    expect(got).toEqual({ order: ['6', '5', '4', '3'], show: '3 gone' });
  });

  test('that comes while an answer is on its way leaves its paper alone, and it is filed once', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      let go;
      w.gate = new Promise((done) => { go = done; });
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.sent().length);
      // The server has it already, though its answer has not come.
      w.settle(2);
      await w.read();
      const during = w.show();
      go();
      await w.until(() => w.toasts.length);
      return { during, sent: w.sent().length, show: w.show(), log: w.log.filter((l) => /^(filed|said)/.test(l)).length };
    });
    expect(got).toEqual({ during: '2', sent: 1, show: '1', log: 2 });
  });

  test('asked for before an answer does not bring its paper back, and one asked for after does', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      const old = w.list();
      // WebKit's clock moves by whole milliseconds: what follows has to come later than the list was asked for.
      await w.rest();
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '1');
      w.s.feed(old);
      const before = w.s.left;
      w.docs.get(2).status = 'needs';
      await w.read();
      return { before, after: w.s.left, order: w.order(), show: w.show() };
    });
    expect(got).toEqual({ before: 1, after: 2, order: ['2', '1'], show: '1' });
  });

  test('that has a filed paper waiting again leaves only its next answer to take back', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '1');
      w.docs.get(2).status = 'needs';
      await w.read();
      await w.toasts[0].undo();
      const early = [w.sent().length, w.toasts.some((t) => t.text === 'Undone')];
      w.s.visit(2);
      await w.until(() => w.show() === '2');
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '1');
      await w.toasts.at(-1).undo();
      return { early, undone: w.sent().map((c) => c.path).filter((path) => path.includes('history')) };
    });
    expect(got).toEqual({ early: [1, false], undone: ['/api/history/2002/undo'] });
  });

  test('that has a paper waiting by an Undo that stopped halfway leaves the rest to take back', async ({ page, expectError }) => {
    expectError(500, '/api/history');
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      const undone = [];
      w.answer = ({ path }) => {
        if (!path.includes('history')) {
          // Two changes made by one answer.
          w.docs.get(2).history.push({ id: 7, kind: 'edit', can_undo: true, who: 'Alex' });
          return undefined;
        }
        undone.push(path.split('/')[3]);
        w.docs.get(2).status = 'needs';
        return new Response('{"error":"Busy"}', { status: undone.length === 2 ? 500 : 200 });
      };
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '1');
      await w.toasts.at(-1).undo();
      await w.read();
      await w.toasts.findLast((t) => t.undo).undo();
      return { undone, show: w.show() };
    });
    expect(got).toEqual({ undone: ['2002', '7', '7'], show: '2' });
  });

  test('takes away a paper that waited again and was then settled elsewhere', async ({ page }) => {
    const left = await page.evaluate(async () => {
      [1, 2, 3].forEach((id) => w.paper(id));
      await w.open({});
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '2');
      w.docs.get(3).status = 'needs';
      await w.read();
      const waits = w.s.left;
      w.settle(3);
      await w.read();
      return [waits, w.s.left];
    });
    expect(left).toEqual([3, 2]);
  });

  test('brings back a paper whose Undo arrived though its answer was lost', async ({ page, expectError }) => {
    expectError(504, '/api/history');
    const left = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '1');
      w.answer = () => new Response('', { status: 504 });
      await w.toasts[0].undo();
      const before = w.s.left;
      // No look of its own has found it yet.
      w.docs.get(2).status = 'needs';
      await w.read();
      return [before, w.s.left];
    });
    expect(left).toEqual([1, 2]);
  });

  test('asked for before an Undo does not take its paper away', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2, 3].forEach((id) => w.paper(id));
      await w.open({});
      w.s.asIs(w.s.on, w.late());
      await w.until(() => w.show() === '2');
      const old = w.list();
      await w.rest();
      await w.toasts[0].undo();
      w.s.next();
      await w.until(() => w.show() === '2');
      w.s.feed(old);
      await w.rest();
      return { order: w.order(), left: w.s.left };
    });
    expect(got).toEqual({ order: ['3', '2', '1'], left: 3 });
  });

  test('puts a new paper at the end, under the one on show and what is typed there', async ({ page }) => {
    const got = await page.evaluate(async () => {
      [1, 2].forEach((id) => w.paper(id));
      await w.open({});
      w.type('Northw');
      const { on } = w.s;
      const drawn = w.log.length;
      w.paper(3);
      await w.read();
      return { order: w.order(), same: w.s.on === on, drawn: w.log.length - drawn, text: w.text.value };
    });
    expect(got).toEqual({ order: ['2', '1', '3'], same: true, drawn: 0, text: 'Northw' });
  });

  test('brings a paper on show once none was left', async ({ page }) => {
    const show = await page.evaluate(async () => {
      await w.open({});
      const end = w.show();
      w.paper(1);
      await w.read();
      return [end, w.show()];
    });
    expect(show).toEqual(['end', '1']);
  });

  test('starts it where the first could not be read', async ({ page, expectError }) => {
    expectError(500, '/api/documents');
    const show = await page.evaluate(async () => {
      w.paper(1);
      w.listFails = true;
      await w.open({});
      const first = w.show();
      await w.read();
      return [first, w.show()];
    });
    expect(show).toEqual(['problem', '1']);
  });
});

test('the desk is read anew only once the paper counts as filed here', async ({ page }) => {
  const got = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    const first = w.s.step;
    const read = [];
    w.s.ctx.refreshMe = async () => { read.push(first.done); };
    w.s.asIs(w.s.on, w.late());
    await w.until(() => w.show() === '1');
    return read;
  });
  expect(got).toEqual(['filed']);
});

test('an Undo that leaves the kept scan in the other’s collection says where it stays', async ({ page }) => {
  const said = await page.evaluate(async () => {
    await w.askedTwice();
    w.answer = () => {
      w.answer = null;
      return new Response(JSON.stringify({ title: 'Paper 2', file: '2.pdf', collection: { id: 2, name: 'Work' }, stayed: true }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    };
    w.s.back(w.late());
    await w.until(() => w.toasts.some((t) => t.text.startsWith('Undone')));
    return w.toasts.at(-1).text;
  });
  expect(said).toBe('Undone. “Paper 2” stays in Work.');
});

test('once an Undo is refused, the later look for the one that was lost says nothing', async ({ page }) => {
  const said = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    w.s.asIs(w.s.on, w.late());
    await w.until(() => w.show() === '1');
    // The line goes down with the answer, so that nobody can tell.
    w.answer = () => {
      const line = window.fetch;
      window.fetch = () => { window.fetch = line; return Promise.reject(new TypeError('down')); };
      throw new TypeError('lost');
    };
    await w.toasts[0].undo();
    w.answer = () => {
      w.docs.get(2).title = 'Renamed elsewhere';
      return new Response('{"error":"Changed"}', { status: 409 });
    };
    await w.toasts.findLast((t) => t.undo).undo();
    await w.rest();
    // The first one reaches the server after all.
    const doc = w.docs.get(2);
    doc.history = doc.history.map((e) => ({ ...e, undone: true }));
    const from = w.toasts.length;
    dispatchEvent(new Event('online'));
    await w.rest();
    return w.toasts.slice(from).map((t) => t.text);
  });
  expect(said).toEqual([]);
});

test('an answer found to have arrived does not move on somebody who went back to its paper', async ({ page }) => {
  const got = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    const line = window.fetch;
    // The answer arrives, and the line goes down before that is heard.
    w.answer = () => {
      w.answer = null;
      Object.assign(w.docs.get(2), { status: 'ready', sender: { id: 2, name: 'Northwind' } });
      window.fetch = () => Promise.reject(new TypeError('down'));
      throw new TypeError('lost');
    };
    w.s.answer(w.s.on, 'Northwind', false, w.late());
    await w.until(() => w.toasts.length);
    w.s.next();
    await w.until(() => w.show() === '1');
    w.s.previous();
    await w.until(() => w.show() === '2');
    window.fetch = line;
    dispatchEvent(new Event('online'));
    await w.until(() => w.toasts.length > 1);
    await w.rest();
    return { show: w.show(), said: w.toasts.at(-1).text };
  });
  expect(got).toEqual({ show: '2 filed', said: 'Filed from Northwind' });
});

test('an answer about two scans whose reply was lost still says that what was typed went with the other', async ({ page }) => {
  const said = await page.evaluate(async () => {
    w.paper(1);
    const doc = w.paper(2, { copy: { id: 20, title: 'Paper 2', look: { suggest: '' }, new: { id: 2 }, old: { id: 12 } } });
    await w.open({});
    w.answer = () => {
      w.answer = null;
      doc.status = 'ready';
      doc.history = [{ id: 7, field: 'copy', what: 'Kept this scan instead of the old one', answer: 'new', left: true, who: 'Alex' }];
      throw new TypeError('lost');
    };
    w.s.keep(w.s.on, 'new', w.late());
    await w.until(() => w.toasts.length);
    return w.toasts.at(-1).text;
  });
  expect(said).toContain('What was typed or chosen on it went with it.');
});

test('a lost answer found while its paper is being looked at again is not called sorted out', async ({ page }) => {
  const got = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    const line = window.fetch;
    w.answer = () => {
      w.answer = null;
      Object.assign(w.docs.get(2), { status: 'ready', sender: { id: 2, name: 'Northwind' } });
      window.fetch = () => Promise.reject(new TypeError('down'));
      throw new TypeError('lost');
    };
    w.s.answer(w.s.on, 'Northwind', false, w.late());
    await w.until(() => w.toasts.length);
    w.s.next();
    await w.until(() => w.show() === '1');
    // The look that going back starts is answered only after the one for the lost answer.
    let release;
    const slow = new Promise((done) => { release = done; });
    window.fetch = async (path, init) => {
      if (String(path).endsWith('/2/review')) await slow;
      return line(path, init);
    };
    w.s.previous();
    dispatchEvent(new Event('online'));
    await w.until(() => w.toasts.length > 1);
    release();
    await w.rest();
    return { show: w.show(), said: w.toasts.slice(1).map((t) => t.text) };
  });
  expect(got).toEqual({ show: '2 filed', said: ['Filed from Northwind'] });
});

test('a typed answer is in the box again on going back to its question', async ({ page }) => {
  const got = await page.evaluate(async () => {
    w.paper(1, { doubts: [{ field: 'sender', why: '', others: [] }, { field: 'title', why: '', others: [] }] });
    await w.open({});
    w.type('Northwind Water');
    w.s.save(w.s.on, w.late());
    w.s.change(w.s.on, 0);
    const box = w.text?.value;
    w.s.save(w.s.on, w.late());
    w.type('Water bill');
    w.s.save(w.s.on, w.late());
    await w.until(() => w.sent().length);
    return { box, sent: [w.sent()[0].body.sender.name, w.sent()[0].body.title] };
  });
  expect(got).toEqual({ box: 'Northwind Water', sent: ['Northwind Water', 'Water bill'] });
});

test('a name typed to be added is still added after going back to its question', async ({ page }) => {
  const names = await page.evaluate(async () => {
    w.paper(1, { tags: [{ id: 5, name: 'bills' }], doubts: [{ field: 'tag', why: '', others: [] }, { field: 'title', why: '', others: [] }] });
    await w.open({});
    w.s.edit(w.s.on, false, w.late());
    w.text.value = 'water';
    w.s.save(w.s.on, w.late());
    w.s.change(w.s.on, 0);
    w.s.save(w.s.on, w.late());
    return w.s.step.picks.tag;
  });
  expect(names).toBe('bills\nwater');
});

test('a paper opened by its address stays alone when another of its cause arrives', async ({ page }) => {
  const got = await page.evaluate(async () => {
    const refused = { cause: 'ai_refused', can_retry: true };
    w.paper(1, refused);
    await w.open({ groups: true, wanted: 1 });
    w.paper(2, refused);
    await w.read();
    const asked = w.order();
    // The one already on show is not opened anew by naming it, and others still join it.
    w.s.end();
    w.docs.delete(2);
    await w.open({ groups: true });
    w.s.visit(1);
    w.paper(3, refused);
    await w.read();
    return [asked, w.order()];
  });
  expect(got).toEqual([['1', '2'], ['1+3']]);
});

test('papers that start waiting for the key join the one step it has', async ({ page }) => {
  const got = await page.evaluate(async () => {
    w.paper(1);
    w.paper(2, { cause: 'no_key' });
    await w.open({});
    w.paper(3, { cause: 'no_key' });
    w.paper(4, { cause: 'no_key' });
    await w.read();
    return w.order();
  });
  expect(got).toEqual(['1', '2+4+3']);
});

test('the last paper of one’s own put in Trash turns to those only an admin can settle', async ({ page }) => {
  const got = await page.evaluate(async () => {
    w.admin = false;
    w.paper(1);
    w.paper(2, { cause: 'no_key' });
    await w.open({ others: true });
    w.docs.get(1).in_trash = true;
    w.s.drop(1);
    await w.rest();
    return w.show();
  });
  expect(got).toBe('2');
});

test('Back on a paper that asks one more thing says why the answer before can’t be taken back', async ({ page }) => {
  const got = await page.evaluate(async () => {
    await w.askedTwice();
    w.answer = () => new Response('{"error":"This paper has moved on since."}', { status: 409 });
    const from = w.toasts.length;
    w.s.back(w.late());
    await w.until(() => w.sent().length === 2 && !w.s.saving);
    return { show: w.show(), said: w.toasts.slice(from).map((t) => t.text) };
  });
  expect(got.show).toBe('2');
  expect(got.said).toEqual([expect.stringContaining('This paper has moved on since.')]);
});

test('an Undo refused for a paper that somebody else has waiting again does not say that it was taken back', async ({ page }) => {
  const got = await page.evaluate(async () => {
    [1, 2].forEach((id) => w.paper(id));
    await w.open({});
    w.s.answer(w.s.on, 'Northwind', false, w.late());
    await w.until(() => w.show() === '1');
    w.answer = () => {
      Object.assign(w.docs.get(2), { title: 'Renamed elsewhere', status: 'needs' });
      return new Response('{"error":"Changed"}', { status: 409 });
    };
    await w.toasts[0].undo();
    return { show: w.show(), before: w.before(), said: w.toasts.at(-1).text };
  });
  expect(got).toEqual({ show: '2', before: '', said: expect.stringMatching(/^Not done/) });
});

test('an Undo that never arrived does not say that the answer was taken back', async ({ page }) => {
  const got = await page.evaluate(async () => {
    await w.askedTwice();
    // The line goes down with the Undo, so that nobody can tell.
    w.answer = () => {
      const line = window.fetch;
      window.fetch = () => { window.fetch = line; return Promise.reject(new TypeError('down')); };
      throw new TypeError('lost');
    };
    w.s.back(w.late());
    await w.until(() => w.sent().length === 2 && !w.s.saving);
    dispatchEvent(new Event('online'));
    await w.until(() => w.toasts.at(-1).text.startsWith('Not undone'));
    await w.rest();
    return { show: w.show(), before: w.before(), again: Boolean(w.toasts.at(-1).undo) };
  });
  expect(got).toEqual({ show: '2', before: '', again: true });
});
