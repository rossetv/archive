// What both screens share for a locked PDF: the words, the field, sending a password, and what a sitting does with the
// answer. The server's answers are made up.
const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });

const answer = (more) => ({ unlocked: false, opened: [], left: 1, stuck: 0, this_stuck: false, this_failed: false, ...more });

test.beforeEach(async ({ page }) => {
  await page.clock.install();
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
});

test('the lines say how many other locked papers there are and what a password did', async ({ page }) => {
  const got = await page.evaluate(async (answers) => {
    const words = await window.appModule('review/unlock.js');
    return {
      note: [[2, false], [1, false], [0, false], [2, true], [1, true], [0, true]].map((of) => words.whyNote(...of)),
      review: [[2, false], [1, false], [0, false], [2, true]].map((of) => words.whyReview(...of)),
      refused: answers.refused.map(words.refused),
      unlocked: answers.unlocked.map(words.unlocked),
    };
  }, {
    refused: [
      answer({ left: 3 }), answer({ left: 1 }), answer({ opened: [2, 3], left: 1 }), answer({ opened: [2], left: 1 }),
      answer({ this_stuck: true, stuck: 1 }), answer({ this_stuck: true, stuck: 1, opened: [2] }),
      answer({ left: 3, stuck: 2 }), answer({ left: 3, stuck: 1 }), answer({ this_failed: true, stuck: 1, opened: [2, 3] }),
    ],
    unlocked: [
      answer({ opened: [1], left: 0 }), answer({ opened: [1], left: 1 }), answer({ opened: [1], left: 4 }),
      answer({ opened: [1, 2], left: 0 }), answer({ opened: [1, 2], left: 2 }),
      answer({ opened: [1], left: 1, stuck: 1 }), answer({ opened: [1, 2], left: 3, stuck: 2 }),
    ],
  });
  expect(got.note).toEqual([
    'Type its password. Archive tries it on the 2 other locked papers, and keeps it for new ones you add.',
    'Type its password. Archive tries it on the other locked paper, and keeps it for new ones you add.',
    'Type its password. Archive takes it off, and keeps it for new ones you add.',
    'It has another password. Archive tries it on the 2 other locked papers, and keeps it for new ones you add.',
    'It has another password. Archive tries it on the other locked paper, and keeps it for new ones you add.',
    'It has another password. Type it, and Archive takes it off and keeps it for new ones you add.',
  ]);
  expect(got.review).toEqual([
    'Type its password, and Archive takes it off, reads the paper and files it. It is tried on the other 2 locked papers too, and remembered for new ones you add.',
    'Type its password, and Archive takes it off, reads the paper and files it. It is tried on the other locked paper too, and remembered for new ones you add.',
    'Type its password, and Archive takes it off, reads the paper and files it. It is remembered for new ones you add.',
    'It has another password. Type it, and Archive takes it off, reads the paper and files it. It is tried on the other 2 locked papers too, and remembered for new ones you add.',
  ]);
  expect(got.refused).toEqual([
    'It opens none of them.',
    'That isn’t its password.',
    'Not this one’s, but it opened 2 others.',
    'Not this one’s, but it opened 1 other.',
    'The password is right, but Archive couldn’t take it off. The paper stays as it was.',
    'The password is right, but Archive couldn’t take it off this paper. It opened 1 other.',
    'Not this one’s, and Archive couldn’t open 2 others.',
    'Not this one’s, and Archive couldn’t open 1 other.',
    'It opened 2 others. Archive couldn’t open this one.',
  ]);
  expect(got.unlocked).toEqual([
    'Unlocked. Archive is reading it.',
    'Unlocked. The other one has another password.',
    'Unlocked. The other 4 have another password.',
    'Unlocked 2 papers. Archive is reading them.',
    'Unlocked 2 papers. The other 2 have another password.',
    'Unlocked. Archive is reading it. Archive couldn’t open 1 other.',
    'Unlocked 2 papers. The other one has another password. Archive couldn’t open 2 others.',
  ]);
});

test.describe('sending a password', () => {
  // Sends it, and moves the page's clock on until that is over.
  const send = async (page) => {
    await page.evaluate(async () => {
      const { api } = await window.appModule('api.js');
      const { tryPassword } = await window.appModule('review/unlock.js');
      window.over = null;
      tryPassword(api, 7, ' heron ').then((result) => { window.over = { result }; }, (e) => { window.over = { status: e.status, said: e.message, unanswered: e.unanswered }; });
    });
    await expect.poll(async () => { await page.clock.runFor(2000); return page.evaluate(() => window.over); }, { intervals: [50] }).not.toBeNull();
    return page.evaluate(() => window.over);
  };

  // The server's part: still at work, then what polls answers in turn, a lost connection where it is 'lost'.
  const serve = async (page, ...polls) => {
    const seen = { posted: [], polled: 0 };
    await page.route('**/api/documents/7/unlock', (route) => {
      seen.posted.push(route.request().postDataJSON());
      return route.fulfill({ json: answer({ try: 'abc', left: 0 }) });
    });
    await page.route('**/api/unlocks/abc', (route) => {
      const next = polls[seen.polled++];
      if (next === 'lost') return route.abort();
      if (next === 'stalls') return undefined;
      return next === 'forgotten' ? route.fulfill({ status: 404, json: { error: 'not found' } }) : route.fulfill({ json: next });
    });
    return seen;
  };

  test('asks again while the server is at work, through a connection lost three times in a row', async ({ page, expectError }) => {
    for (let i = 0; i < 3; i++) expectError(0, '/api/unlocks/abc');
    const done = answer({ unlocked: true, opened: [7], left: 0 });
    const seen = await serve(page, answer({ try: 'abc' }), 'lost', 'lost', 'lost', done);
    expect(await send(page)).toEqual({ result: done });
    expect(seen).toEqual({ posted: [{ password: ' heron ' }], polled: 5 });
  });

  test('gives up at the fourth lost connection, not knowing how it went', async ({ page, expectError }) => {
    for (let i = 0; i < 4; i++) expectError(0, '/api/unlocks/abc');
    const seen = await serve(page, 'lost', 'lost', 'lost', 'lost');
    expect(await send(page)).toMatchObject({ unanswered: true });
    expect(seen.polled).toBe(4);
  });

  test.describe('over a connection that stalls', () => {
    // The browser's own time limit does not follow the test's clock.
    test.beforeEach(({ page }) => page.evaluate(() => {
      AbortSignal.timeout = (ms) => {
        const c = new AbortController();
        setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
        return c.signal;
      };
    }));

    test('it ends, not knowing how it went', async ({ page, expectError }) => {
      expectError(0, '/api/documents/7/unlock');
      await page.route('**/api/documents/7/unlock', () => {});
      expect(await send(page)).toMatchObject({ unanswered: true });
    });

    test('the server is asked again how it went', async ({ page, expectError }) => {
      expectError(0, '/api/unlocks/abc');
      const done = answer({ unlocked: true, opened: [7], left: 0 });
      await serve(page, 'stalls', done);
      expect(await send(page)).toEqual({ result: done });
    });

    test('an answer held back as long as the server may is waited for', async ({ page }) => {
      const done = answer({ unlocked: true, opened: [7], left: 0 });
      let reply;
      await page.route('**/api/documents/7/unlock', (route) => { reply = () => route.fulfill({ json: done }); });
      await page.evaluate(async () => {
        const { api } = await window.appModule('api.js');
        const { tryPassword } = await window.appModule('review/unlock.js');
        window.over = tryPassword(api, 7, 'heron').catch((e) => e.message);
      });
      await expect.poll(() => Boolean(reply)).toBe(true);
      await page.clock.runFor(20_000);
      await reply();
      expect(await page.evaluate(() => window.over)).toEqual(done);
    });
  });

  test('that the server has forgotten is not taken for a paper that is gone', async ({ page, expectError }) => {
    expectError(404, '/api/unlocks/abc');
    await serve(page, 'forgotten');
    expect(await send(page)).toMatchObject({ status: 0, unanswered: true });
  });
});

test.describe('the field', () => {
  // WebKit takes a picture with a stylesheet of the runner's own, which the page's policy would refuse.
  test.use({ bypassCSP: true });

  const field = (page) => page.locator('input[aria-label="Password of this file"]');

  test.beforeEach(({ page }) => page.evaluate(async () => {
    const { passwordField, passwordForm } = await window.appModule('review/unlock.js');
    const input = passwordField({ class: 'field', 'aria-label': 'Password of this file' });
    // Over everything, so that the picture is of the field alone, and with no ring still fading after a blur.
    Object.assign(input.style, { position: 'fixed', top: '0', left: '0', width: '240px', zIndex: '999999', transition: 'none' });
    document.body.append(passwordForm({}, input));
  }));

  test('shows dots, whatever is typed in it', async ({ page }) => {
    const picture = async (text) => {
      await field(page).fill(text);
      await field(page).blur();
      return page.screenshot({ clip: await field(page).boundingBox() });
    };
    const first = await picture('heron');
    expect((await picture('tides')).equals(first)).toBe(true);
    // Not a field that draws nothing at all.
    expect((await picture('tide')).equals(first)).toBe(false);
    // With any other word Chromium would offer to save it over the person's Archive password.
    await expect(field(page)).toHaveAttribute('autocomplete', 'one-time-code');
    for (const name of ['data-1p-ignore', 'data-lpignore', 'data-bwignore']) await expect(field(page)).toHaveAttribute(name);
  });

  test('gives a screen reader none of what is typed', async ({ page, browserName }) => {
    await field(page).fill('heron');
    // WebKit's own tree can't be asked for here. It holds the typed letters of a field of any other type or with a role.
    await expect(field(page)).toHaveAttribute('type', 'password');
    await expect(field(page)).not.toHaveAttribute('role');
    if (browserName !== 'chromium') return;
    const cdp = await page.context().newCDPSession(page);
    const { nodes } = await cdp.send('Accessibility.getFullAXTree');
    const tree = JSON.stringify(nodes);
    expect(tree).toContain('Password of this file');
    expect(tree).not.toContain('heron');
  });

  test('takes what is typed or put in whole, and Enter leaves the page where it is', async ({ page }) => {
    await field(page).focus();
    await page.keyboard.insertText('heron');
    await page.keyboard.type(' tide');
    await expect(field(page)).toHaveValue('heron tide');
    await page.evaluate(() => document.addEventListener('submit', (e) => { window.stopped = e.defaultPrevented; }));
    await page.keyboard.press('Enter');
    await expect.poll(() => page.evaluate(() => window.stopped)).toBe(true);
  });

  // Firefox looks at a field that gets the focus ahead of everything on the page. seen is what it finds each time.
  const asInFirefox = (page) => page.evaluate(async () => {
    const { passwordField, passwordForm } = await window.appModule('review/unlock.js');
    const supports = CSS.supports.bind(CSS);
    CSS.supports = (...asked) => asked[0] === '-moz-orient' || supports(...asked);
    window.form = passwordForm({}, passwordField({}));
    window.now = () => { const { type, autocomplete, value } = window.form.elements[0]; return [type, autocomplete, value]; };
    window.seen = [];
    addEventListener('focusin', () => window.seen.push(window.now()), true);
    document.body.append(window.form);
    window.form.elements[0].focus();
  });

  test('is no password field as Firefox looks for one to fill in, and is one before a key can reach it', async ({ page }) => {
    await asInFirefox(page);
    expect(await page.evaluate(() => [window.seen, window.now()])).toEqual([[['text', 'off', '']], ['password', 'new-password', '']]);
  });

  test('is a new one where the focus comes back to it empty, and the same one where it holds something', async ({ page }) => {
    await asInFirefox(page);
    const back = () => page.evaluate(() => {
      window.seen = [];
      const was = window.form.elements[0];
      was.blur();
      was.focus();
      return { same: window.form.elements[0] === was, last: window.seen.at(-1), focused: document.activeElement === window.form.elements[0], now: window.now() };
    });
    expect(await back()).toEqual({ same: false, last: ['text', 'off', ''], focused: true, now: ['password', 'new-password', ''] });
    await page.keyboard.insertText('heron');
    expect(await back()).toMatchObject({ same: true, now: ['password', 'new-password', 'heron'] });
  });

  test('is a new one once it is emptied, and a password before the next key', async ({ page }) => {
    await asInFirefox(page);
    await page.keyboard.insertText('tide');
    await page.evaluate(() => { window.seen = []; window.was = window.form.elements[0]; window.was.select(); });
    await page.keyboard.press('Backspace');
    expect(await page.evaluate(() => ({ same: window.form.elements[0] === window.was, seen: window.seen, focused: document.activeElement === window.form.elements[0], now: window.now() })))
      .toEqual({ same: false, seen: [['text', 'off', '']], focused: true, now: ['password', 'new-password', ''] });
    await page.keyboard.type('heron');
    expect(await page.evaluate(() => window.now())).toEqual(['password', 'new-password', 'heron']);
  });

  test('keeps what it holds as it is drawn anew, and nothing once it has left the page', async ({ page }) => {
    await field(page).fill('heron');
    const input = await field(page).elementHandle();
    await input.evaluate((el) => { const { form } = el; form.remove(); document.body.append(form); });
    await expect(field(page)).toHaveValue('heron');
    await input.evaluate((el) => el.form.remove());
    expect(await input.evaluate((el) => el.value)).toBe('');
  });
});

test.describe('in a sitting', () => {
  // docs: what the server holds, newest first on the list. replies: what each password is answered with.
  const sitting = async (page, ids, replies) => {
    const docs = new Map(ids.map((id) => [id, {
      id, title: `Paper ${id}`, file: `${id}.pdf`, status: 'needs', in_trash: false, actions: ['edit'], cause: 'locked', can_retry: false,
      reason: 'Password protected', sender: null, type: null, date: '', people: [], tags: [], attributes: [], collection: { id: 1, name: 'Home' }, history: [], pages: 0,
    }]));
    const server = { docs, sent: [] };
    await page.route(/\/api\/documents(\/|\?status=needs)/, (route) => {
      const url = new URL(route.request().url());
      const [, id, part] = url.pathname.match(/^\/api\/documents\/(\d+)(?:\/(\w+))?$/) || [];
      if (!id) return route.fulfill({ json: { documents: [...docs.values()].filter((d) => d.status === 'needs').sort((a, b) => b.id - a.id), next_cursor: '' } });
      if (part === 'unlock') {
        const { password } = route.request().postDataJSON();
        server.sent.push([Number(id), password]);
        const reply = replies[password];
        if (!reply) return route.abort();
        reply.opened.forEach((n) => { if (docs.has(n)) docs.get(n).status = 'processing'; });
        return route.fulfill({ json: reply });
      }
      const doc = docs.get(Number(id));
      return route.fulfill({ json: part === 'review' ? { cause: 'locked', can_retry: false, reason: doc.reason, doubts: [] } : doc });
    });
    await page.evaluate(async () => {
      const { api } = await window.appModule('api.js');
      const { open, now } = await window.appModule('review/sitting.js');
      const w = window.w = { log: [], said: [] };
      const shown = () => (now().ended ? 'end' : now().step.docs[0].id);
      const view = {
        draw() { w.log.push(`drew ${shown()}`); }, question() {}, progress() {}, mark() {}, busy() {}, loading() {}, field: () => null,
        ask: () => { w.log.push('asked about leaving'); return { answer: Promise.resolve(false) }; },
        unlocked: (step, result) => w.log.push(`unlocked ${step.docs[0].id} of ${result.opened.length}`),
        refused: (step) => w.log.push(`refused ${step.docs[0].id}`),
        wrong: (text, again) => { w.log.push(`wrong ${text}${again ? ' (again)' : ''}`); return true; },
      };
      const ctx = {
        api, me: () => ({ user: { id: 1 }, attributes: [], collections: [] }), can: () => true, refreshMe: () => w.log.push('refreshed'),
        toast: (text, { kind } = {}) => { w.said.push([kind, text]); return { close() {} }; },
      };
      await open(ctx, view);
      w.s = now();
      // A press long enough after the question came up.
      w.unlock = (password) => w.s.unlock(w.s.on, password, { timeStamp: Infinity, detail: 1 });
    });
    return server;
  };

  // Every place the page could keep what was typed.
  const kept = (page) => page.evaluate(() => JSON.stringify([w.s.steps, w.s.trail, w.said, w.log, { ...localStorage }, { ...sessionStorage }, location.href, history.state])
    + document.documentElement.outerHTML);

  test('the papers it opens leave, the one on show last, and the next is asked about', async ({ page }) => {
    const server = await sitting(page, [1, 2, 3, 4], { heron: answer({ unlocked: true, opened: [4, 2], left: 2 }) });
    const taken = await page.evaluate(() => [w.unlock('heron'), w.unlock('heron')]);
    await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('drew 3');
    const got = await page.evaluate(() => ({ log: w.log, said: w.said, order: w.s.steps.map((s) => s.docs[0].id), left: w.s.left }));
    expect({ taken, ...got }).toEqual({
      taken: [true, false], order: [3, 1], left: 2, said: [['ok', 'Unlocked 2 papers. The other 2 have another password.']],
      log: ['drew 4', 'refreshed', 'unlocked 4 of 2', 'drew 3'],
    });
    expect(server.sent).toEqual([[4, 'heron']]);
    expect(await kept(page)).not.toContain('heron');
  });

  test('a paper it leaves locked stays in front, and those still locked are known to have another', async ({ page }) => {
    await sitting(page, [1, 2, 3], { tide: answer({ opened: [1], left: 2 }) });
    // The one behind has its question read ahead.
    await expect.poll(() => page.evaluate(() => !!w.s.steps[1].data)).toBe(true);
    await page.evaluate(() => { w.unlock('tide'); });
    await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('refused 3');
    const got = await page.evaluate(async () => {
      const { isAnother } = await window.appModule('review/unlock.js');
      return { show: w.s.step.docs[0].id, order: w.s.steps.map((s) => s.docs[0].id), others: w.s.lockedOthers, another: [3, 2, 1, 9].map(isAnother), leaving: w.s.leaving(), unsaved: w.s.unsaved() };
    });
    expect(got).toEqual({ show: 3, order: [3, 2], others: 1, another: [true, true, false, false], leaving: true, unsaved: false });
    expect(await kept(page)).not.toContain('tide');
  });

  for (const [when, more, marked] of [
    ['one of the others failed, none of them', { stuck: 1 }, [true, false, false]],
    ['this one alone failed, each of the others and not this one', { stuck: 1, this_failed: true }, [false, true, true]],
    ['this one and another failed, no paper', { stuck: 2, this_failed: true }, [false, false, false]],
  ]) {
    test(`where ${when} is said to have another password`, async ({ page }) => {
      await sitting(page, [1, 2, 3, 4], { tide: answer({ opened: [1], left: 3, ...more }) });
      await page.evaluate(() => { w.unlock('tide'); });
      await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('refused 4');
      expect(await page.evaluate(async () => {
        const { isAnother } = await window.appModule('review/unlock.js');
        return [4, 3, 2].map(isAnother);
      })).toEqual(marked);
    });
  }

  test('a password that opens nothing marks no paper, and a lost connection is told with no second try', async ({ page, expectError }) => {
    expectError(0, '/api/documents/2/unlock');
    await sitting(page, [1, 2], { tide: answer({ left: 2 }) });
    await page.evaluate(() => { w.unlock('tide'); });
    await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('refused 2');
    expect(await page.evaluate(async () => (await window.appModule('review/unlock.js')).isAnother(1))).toBe(false);
    await page.evaluate(() => { w.unlock('heron'); });
    await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('wrong No answer came back, so it may or may not be unlocked.');
    expect(await page.evaluate(() => [w.s.step.docs[0].id, w.s.again(w.s.on, { timeStamp: Infinity })])).toEqual([2, false]);
    expect(await kept(page)).not.toContain('heron');
  });

  for (const [what, reply, said] of [
    ['opened none', answer({ left: 2 }), 'It opens none of them.'],
    ['opened others', answer({ opened: [1], left: 2 }), 'Not this one’s, but it opened 1 other.'],
    ['could not be taken off', answer({ left: 2, stuck: 1, this_stuck: true }), 'The password is right, but Archive couldn’t take it off. The paper stays as it was.'],
    ['was not answered', null, 'No answer came back, so it may or may not be unlocked.'],
  ]) {
    test(`a password that ${what} is told of by the name of its paper where another is on show`, async ({ page, expectError }) => {
      if (!reply) expectError(0, '/api/documents/3/unlock');
      await sitting(page, [1, 2, 3], { tide: reply });
      expect(await page.evaluate(() => [w.unlock('tide'), w.s.visit(2)])).toEqual([true, true]);
      await expect.poll(() => page.evaluate(() => w.said)).toEqual([['bad', `“Paper 3”: ${said}`]]);
      expect(await page.evaluate(() => [w.s.step.docs[0].id, w.log.filter((l) => /^(refused|wrong)/.test(l))])).toEqual([2, []]);
    });
  }

  test('a password left out of sight by its own screen is told of in a message, by the name of its paper', async ({ page }) => {
    await sitting(page, [1, 2], { tide: answer({ left: 2 }) });
    await page.evaluate(() => { w.s.view.refused = () => false; w.unlock('tide'); });
    await expect.poll(() => page.evaluate(() => w.said)).toEqual([['bad', '“Paper 2”: It opens none of them.']]);
  });

  test('a password that surely never went out, or that the server refused, is not unlocked, with the reason', async ({ page, expectError }) => {
    expectError(409, '/api/documents/2/unlock');
    expectError(0, '/api/documents/2/unlock');
    await sitting(page, [1, 2], {});
    await page.route('**/api/documents/2/unlock', (route) => route.fulfill({ status: 409, json: { error: 'this file is being read' } }), { times: 1 });
    await page.evaluate(() => { w.unlock('tide'); });
    await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('wrong Not unlocked: This file is being read');
    await page.context().setOffline(true);
    await page.evaluate(() => { w.unlock('tide'); });
    await expect.poll(() => page.evaluate(() => w.log.at(-1))).toBe('wrong Not unlocked: Can’t reach the archive. Check your connection and try again.');
  });
});
