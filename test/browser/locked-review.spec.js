// A locked PDF's password in Review and on the card in Activity. The papers and the server's answers are made up.
const { test, expect } = require('./support/fixtures');
const { ready, pastMoment } = require('./support/helpers');
const { bar } = require('./support/pile');

test.describe.configure({ mode: 'parallel' });

const field = (page) => page.getByRole('textbox', { name: 'Password of this file' });
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const answer = (more) => ({ unlocked: false, opened: [], left: 2, stuck: 0, this_stuck: false, ...more });

const paper = (id, more) => ({
  id, title: `Payslip ${id}`, file: `payslip-${id}.pdf`, status: 'needs', in_trash: false, actions: ['edit'], cause: 'locked', can_retry: false,
  reason: 'Password protected', sender: null, type: null, date: '', people: [], tags: [], attributes: [], asked: [], history: [], pages: 0,
  waiting: false, added_at: '2026-12-28T12:00:00Z', collection: { id: 1, name: 'Household' }, ...more,
});

// The page hears of these papers and no others. reply answers each password: the answer, or a promise of it.
// listed is how many of those being read the server names, as it counts the rest without naming them. before: what its
// lists say still waits, where some have gone since.
async function serve(page, reply = () => answer(), papers = [paper(902), paper(901)]) {
  const server = { papers, came: [], sent: [], saved: [], listed: 50, desk: null, before: null };
  const waiting = () => server.papers.filter((d) => d.status === 'needs');
  const reading = () => server.papers.filter((d) => d.status === 'processing').map((d) => ({ ...d, step: 1 }));
  await page.context().route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.route('**/api/documents?status=needs*', (route) => route.fulfill({ json: { documents: waiting(), total: waiting().length, next_cursor: '' } }));
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    try {
      const json = await (await route.fetch()).json();
      await server.desk;
      const rows = server.before ?? waiting();
      await route.fulfill({ json: { ...json, processing: reading().slice(0, server.listed), processing_total: reading().length, came: server.came, held: [], rules_need: [], warnings: [], needs_look: rows, needs_look_total: rows.length } });
    } catch (e) {
      if (!/disposed|closed|Test ended/.test(e.message)) throw e;
    }
  });
  await page.route(/\/api\/documents\/9\d\d(\/\w+)?(\?|$)/, async (route) => {
    const [, id, part] = new URL(route.request().url()).pathname.match(/\/(\d+)(?:\/(\w+))?$/);
    const doc = server.papers.find((d) => d.id === Number(id));
    if (part === 'unlock') {
      const { password } = route.request().postDataJSON();
      server.sent.push(password);
      const got = await reply(password, doc);
      if (!got) return route.abort();
      for (const n of got.opened) server.papers.find((d) => d.id === n).status = 'processing';
      return route.fulfill({ json: got });
    }
    if (route.request().method() !== 'GET') {
      server.saved.push(route.request().url());
      return route.fulfill({ json: {} });
    }
    if (part === 'review') return route.fulfill({ json: { cause: doc.cause, can_retry: doc.can_retry, reason: doc.reason, doubts: [] } });
    if (part) return route.fulfill({ status: 204 });
    return route.fulfill({ json: doc });
  });
  return server;
}

async function open(page, at = '/#/review/902') {
  await page.goto(at);
  await expect(field(page)).toBeVisible();
  await ready(page);
}

const held = () => {
  let release;
  return { promise: new Promise((resolve) => { release = resolve; }), release: (value) => release(value) };
};

test('the question asks for the password, with filing as it is and the document beside it', async ({ page }) => {
  await serve(page);
  await open(page);
  await expect(bar(page)).toContainText('This file is locked');
  await expect(bar(page)).toContainText('Type its password, and Archive takes it off, reads the paper and files it. It is tried on the other locked paper too, and remembered for new ones you add.');
  await expect(bar(page).locator('.rv-answers button')).toHaveText(['Unlock', 'File it as it is', 'Open the document']);
});

test('one that cannot be filed as it is offers the password and the document alone', async ({ page }) => {
  await serve(page, undefined, [paper(902, { fix: 'date' })]);
  await open(page);
  await expect(bar(page).locator('.rv-answers button')).toHaveText(['Unlock', 'Open the document']);
});

test('a finger is not given the keyboard with the question, and a mouse is', async ({ page, isMobile }) => {
  await serve(page);
  await open(page);
  if (isMobile) await expect(field(page)).not.toBeFocused();
  else await expect(field(page)).toBeFocused();
});

test('what is typed is dropped on leaving, and is nowhere else', async ({ page }) => {
  await serve(page, undefined, [paper(902), paper(901, { cause: 'failed', can_retry: true, reason: 'Filing failed' })]);
  await open(page);
  await field(page).fill('heron');
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('Filing it failed');
  expect(await page.evaluate(() => [...document.querySelectorAll('input')].filter((i) => i.value === 'heron').length)).toBe(0);
  await pastMoment(page);
  await button(bar(page), 'Skip').click();
  await expect(field(page)).toHaveValue('');
  await field(page).fill('tide');
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
  await expect(page.getByRole('group', { name: 'Leave without filing?' })).toHaveCount(0);
  const kept = await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, location.href, history.state]) + document.documentElement.outerHTML);
  expect(kept).not.toMatch(/heron|tide/);
});

test('the field is empty as the address changes and as it goes, and holds a wrong password again', async ({ page }) => {
  await serve(page);
  await open(page);
  // What a browser that offers to save it would read at those moments.
  await page.evaluate(() => {
    window.read = [];
    const look = () => { const el = document.querySelector('.rv-unlock input'); if (el) window.read.push(el.value); };
    for (const [owner, name] of [[history, 'pushState'], [history, 'replaceState'], [Element.prototype, 'replaceChildren']]) {
      const real = owner[name];
      owner[name] = function (...args) { if (owner === history || this.querySelector('.rv-unlock')) look(); return real.apply(this, args); };
    }
  });
  const read = () => page.evaluate(() => window.read.splice(0));
  await field(page).fill('tide');
  await field(page).press('Enter');
  await expect(bar(page).getByRole('alert')).toBeVisible();
  await expect(field(page)).toHaveValue('tide');
  expect(new Set(await read())).toEqual(new Set(['']));
  await button(bar(page), 'Skip').click();
  await expect(page).toHaveURL(/901$/);
  expect(new Set(await read())).toEqual(new Set(['']));
});

const grown = (page) => page.locator('.dk-pile.dk-grown');

test('no change of size and no drawing takes what is typed out of the page, and the text, the caret and the keyboard are there after each', async ({ page }) => {
  // As Firefox, which offers to save what a password field holds as it, or anything around it, leaves the page.
  await page.addInitScript(() => {
    const supports = CSS.supports.bind(CSS);
    CSS.supports = (...asked) => asked[0] === '-moz-orient' || supports(...asked);
    const taken = window.taken = [];
    customElements.define('x-watch', class extends HTMLElement {
      disconnectedCallback() { taken.push(this.parentNode.querySelector('input').value); }
    });
  });
  const wide = { width: 1440, height: 900 };
  await page.setViewportSize(wide);
  const server = await serve(page);
  await open(page, '/#/activity');
  await field(page).focus();
  await field(page).evaluate((el) => el.form.append(document.createElement('x-watch')));
  await field(page).pressSequentially('heron');
  await field(page).evaluate((el) => el.setSelectionRange(1, 3));
  const holds = async (what) => {
    // In one reading: a changing address empties the field for a moment, which may fall between two.
    await expect.poll(() => field(page).evaluate((el) => [el.value, el.selectionStart, el.selectionEnd, el === document.activeElement]), what)
      .toEqual(['heron', 1, 3, true]);
    expect(await page.evaluate(() => window.taken.filter(Boolean)), what).toEqual([]);
  };
  const turned = async (what) => {
    for (const size of [{ width: 820, height: 1180 }, { width: 390, height: 844 }, wide]) {
      await page.setViewportSize(size);
      await page.evaluate(() => new Promise((drawn) => requestAnimationFrame(() => requestAnimationFrame(drawn))));
      await holds(`${what}, ${size.width} wide`);
    }
  };

  await turned('on the card');
  server.papers.unshift(paper(903));
  await turn(page, server, []);
  await expect(bar(page)).toContainText('tried on the other 2 locked papers too');
  await holds('as another comes in');
  await page.evaluate(() => { location.hash = '#/review/902'; });
  await expect(grown(page)).toHaveCount(1);
  await holds('grown');
  await turned('grown');
  await page.keyboard.press('Escape');
  await expect(grown(page)).toHaveCount(0);
  await expect(page.locator('.dk-pile')).toHaveCount(1);
  await holds('on the card again');
  // A press on a question only just shown is ignored.
  await pastMoment(page);
  // A refusal has the question drawn anew around the field.
  await field(page).press('Enter');
  await expect(bar(page).getByRole('alert')).toHaveText('It opens none of them.');
  await expect(field(page)).toHaveValue('heron');
  await expect(field(page)).toBeFocused();
  expect(await page.evaluate(() => window.taken.filter(Boolean))).toEqual([]);
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('x-watch')).toHaveCount(0);
  expect(await page.evaluate(() => window.taken.filter(Boolean))).toEqual([]);
});

test('Enter in the field unlocks once, and on an empty field or on the question it sends nothing', async ({ page }) => {
  const reply = held();
  const server = await serve(page, () => reply.promise);
  await open(page);
  await field(page).focus();
  await page.keyboard.press('Enter');
  await page.locator('.rv-q').focus();
  await page.keyboard.press('Enter');
  expect([server.sent, server.saved]).toEqual([[], []]);
  await field(page).fill(' heron ');
  await page.keyboard.down('Enter');
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  await page.keyboard.press('Enter');
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(button(bar(page), 'Unlock')).toHaveAttribute('aria-busy', 'true');
  await expect(bar(page).locator('.btn .spinner')).toHaveCount(1);
  reply.release(answer());
  await expect(bar(page).getByRole('alert')).toBeVisible();
  await expect(button(bar(page), 'Unlock')).not.toHaveAttribute('aria-busy');
  await expect(bar(page).locator('.btn .spinner')).toHaveCount(0);
  expect([server.sent, server.saved]).toEqual([[' heron '], []]);
});

test('a wrong password stays in the field, selected, to be typed over', async ({ page }) => {
  const server = await serve(page);
  await open(page);
  await field(page).fill('tide');
  await button(bar(page), 'Unlock').click();
  await expect(bar(page).getByRole('alert')).toHaveText('It opens none of them.');
  await expect(button(bar(page), 'Try again')).toHaveCount(0);
  await expect(field(page)).toHaveAttribute('aria-invalid', 'true');
  await expect(field(page)).toBeFocused();
  expect(await field(page).evaluate((i) => [i.value, i.selectionStart, i.selectionEnd])).toEqual(['tide', 0, 4]);
  expect(await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, location.href, history.state]))).not.toContain('tide');
  await page.keyboard.type('h');
  await expect(field(page)).toHaveValue('h');
  await expect(field(page)).not.toHaveAttribute('aria-invalid');
  await expect(bar(page).getByRole('alert')).toHaveCount(0);
  expect(server.sent).toEqual(['tide']);
});

test('a password for the others says so, and the one shown is asked about anew with its field', async ({ page }) => {
  await serve(page, () => answer({ opened: [901], left: 2 }), [paper(902), paper(901), paper(900)]);
  await open(page);
  await field(page).fill('tide');
  await button(bar(page), 'Unlock').click();
  await expect(bar(page).getByRole('alert')).toHaveText('Not this one’s, but it opened 1 other.');
  await expect(bar(page)).toContainText('It has another password. Type it, and Archive takes it off, reads the paper and files it. It is tried on the other locked paper too');
  await expect(field(page)).toHaveValue('tide');
  await expect(bar(page).locator('.rv-left')).toHaveText('2 left');
});

test('a password that opens it moves on, and says how many it unlocked', async ({ page }) => {
  await serve(page, () => answer({ unlocked: true, opened: [902], left: 1 }));
  await open(page);
  // The page on its way out is a copy of the one that stood there.
  await page.evaluate(() => {
    window.left = [];
    new MutationObserver((list) => {
      for (const el of list.flatMap((m) => [...m.addedNodes])) if (el.matches?.('.rv-page') && !el.closest('.rv-stage')) window.left.push(Boolean(el.querySelector('svg')));
    }).observe(document.body, { childList: true, subtree: true });
  });
  await field(page).fill('heron');
  await button(bar(page), 'Unlock').click();
  await expect(page.locator('.toasts')).toContainText('Unlocked. The other one has another password.');
  await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
  await expect(field(page)).toHaveValue('');
  // No padlock on the one that is open; the next one is still locked.
  expect(await page.evaluate(() => window.left)).toEqual([false]);
  await expect(page.locator('.rv-stage .rv-page.blank svg')).toBeVisible();
});

for (const [at, where] of [['/#/activity', 'the card'], ['/#/review/902', 'Review']]) {
  for (const way of ['Enter', 'the mouse']) {
    test(`unlocking by ${way} in ${where} puts the keyboard in the next locked file’s field`, async ({ page, isMobile }) => {
      const server = await serve(page, () => answer({ unlocked: true, opened: [902], left: 1 }));
      await open(page, at);
      await field(page).fill('heron');
      if (way === 'Enter') await field(page).press('Enter');
      else await button(bar(page), 'Unlock').click();
      await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
      // A finger would be given the on-screen keyboard with the field.
      if (isMobile) return expect(field(page)).not.toBeFocused();
      await expect(field(page)).toBeFocused();
      await page.keyboard.press('Enter');
      await page.keyboard.type('tide');
      await expect(field(page)).toHaveValue('tide');
      return expect(server.sent).toEqual(['heron']);
    });
  }
}

test('unlocking leaves the keyboard on a next question that is no locked file', async ({ page }) => {
  await serve(page, () => answer({ unlocked: true, opened: [902], left: 0 }), [paper(902), paper(901, { cause: 'doubt' })]);
  await open(page, '/#/activity');
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect(bar(page)).toContainText('Does it look right?');
  await expect(bar(page).locator('.rv-q')).toBeFocused();
});

test('an ordinary answer given elsewhere while a password is being tried leads to a locked paper that waits for it', async ({ page }) => {
  const reply = held();
  const server = await serve(page, () => reply.promise);
  await open(page, '/#/activity');
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect(button(bar(page), 'Unlock')).toHaveAttribute('aria-busy', 'true');
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();

  const letter = paper(903, { cause: 'doubt' });
  server.papers.unshift(letter);
  await page.route('**/api/documents/903', (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    letter.status = 'ready';
    return route.fulfill({ json: letter });
  });
  await page.evaluate(() => { location.hash = '#/activity'; });
  await ready(page);
  await bar(page).getByRole('button', { name: 'Looks right' }).click();
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(page.locator('.toasts')).toContainText('Filed as it is');
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(button(bar(page), 'Unlock')).toHaveAttribute('aria-busy', 'true');
  reply.release(answer({ unlocked: true, opened: [902], left: 1 }));
  await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
  await expect(field(page)).not.toHaveAttribute('readonly');
  await expect(bar(page).locator('.btn .spinner')).toHaveCount(0);
});

test('a paper that a password being tried has opened since the list was read is passed without a word', async ({ page }) => {
  const reply = held();
  await serve(page, () => reply.promise);
  await open(page, '/#/activity');
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect(button(bar(page), 'Unlock')).toHaveAttribute('aria-busy', 'true');
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
  await page.route('**/api/documents/902', (route) => route.fulfill({ json: paper(902, { status: 'processing' }) }));
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(bar(page)).toContainText('Payslip 901');
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(page.locator('.toast')).toHaveCount(0);
  reply.release(answer({ unlocked: true, opened: [902], left: 1 }));
  await expect(page.locator('.toast')).toHaveText(['Unlocked. The other one has another password.']);
});

// Every message from here on.
const messages = async (page) => {
  await page.evaluate(() => {
    window.messages = [];
    new MutationObserver((list) => { for (const el of list.flatMap((m) => [...m.addedNodes])) window.messages.push(el.textContent); })
      .observe(document.querySelector('.toasts + [role="status"]'), { childList: true });
  });
  return () => page.evaluate(() => window.messages);
};

test('a paper opened by its address whose password ends before the list comes is not called sorted out', async ({ page }) => {
  const reply = held();
  const desk = held();
  const server = await serve(page, () => reply.promise, [paper(902), paper(901), paper(900)]);
  await open(page, '/#/activity');
  const said = await messages(page);
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect.poll(() => server.sent.length).toBe(1);
  await toLibrary(page);

  server.desk = desk.promise;
  await page.evaluate(() => { location.hash = '#/review/902'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toHaveCount(0);
  reply.release(answer({ unlocked: true, opened: [902], left: 2 }));
  await expect.poll(said).toHaveLength(1);
  desk.release();
  await expect(bar(page)).toContainText('Payslip 901');
  // The desk is read once more for a paper that the pile does not have.
  await page.evaluate(async () => {
    const { A } = await window.appModule('activity/ui.js');
    while (A.st?.loading) await new Promise((done) => setTimeout(done, 20));
  });
  await expect(field(page)).toBeVisible();
  expect(await said()).toEqual(['Unlocked. The other 2 have another password.']);
});

test('another paper can be turned to while a password is being tried, whose end is told by the name of its own', async ({ page }) => {
  const reply = held();
  const server = await serve(page, () => reply.promise, [paper(903, { cause: 'doubt' }), paper(902), paper(901)]);
  await open(page);
  const said = await messages(page);
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect.poll(() => server.sent.length).toBe(1);
  await page.evaluate(() => { location.hash = '#/review/903'; });
  await expect(bar(page)).toContainText('Payslip 903');
  await expect(bar(page)).not.toHaveAttribute('aria-busy');
  expect(await page.evaluate(() => location.hash)).toBe('#/review/903');
  await page.evaluate(() => { location.hash = '#/review/901'; });
  await expect(bar(page)).toContainText('Payslip 901');
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(field(page)).toHaveValue('');
  expect(await said()).toEqual([]);
  reply.release(answer());
  await expect.poll(said).toEqual(['“Payslip 902”: It opens none of them.']);
  await expect(field(page)).not.toHaveAttribute('readonly');
});

test('a link to the paper whose password is being tried says nothing of it once it has left the pile', async ({ page }) => {
  const reply = held();
  const server = await serve(page, () => reply.promise, [paper(903, { cause: 'doubt' }), paper(902), paper(901)]);
  await open(page);
  const said = await messages(page);
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect.poll(() => server.sent.length).toBe(1);
  await page.evaluate(() => { location.hash = '#/review/903'; });
  await expect(bar(page)).toContainText('Payslip 903');
  await turn(page, server, [[902, 'processing']]);
  await expect(bar(page).locator('.rv-left')).toHaveText('2 left');
  await page.evaluate(() => { location.hash = '#/review/902'; });
  await expect.poll(() => page.evaluate(() => location.hash)).toBe('#/review/903');
  expect(await said()).toEqual([]);
});

test.describe('how a password went is the message that stays', () => {
  const only = 'Unlocked. Archive is reading it.';
  const another = 'Unlocked. The other one has another password.';
  const review = (page, id) => page.evaluate(async (n) => (await window.appModule('review/pile.js')).openReview((hash) => { location.hash = hash; }, n), id);

  // A password for 902 on its way, and the Library on show. said: every message from then on.
  async function sent(page, papers) {
    const reply = held();
    const server = await serve(page, () => reply.promise, papers);
    await open(page, '/#/activity');
    const said = await messages(page);
    await field(page).fill('heron');
    await field(page).press('Enter');
    await expect.poll(() => server.sent.length).toBe(1);
    await toLibrary(page);
    return { server, reply, said };
  }

  test('where it ends while Review, come to by a link, still reads a list that is empty by then', async ({ page }) => {
    const { server, reply, said } = await sent(page, [paper(902)]);
    const desk = held();
    server.desk = desk.promise;
    await review(page, 902);
    await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toHaveCount(0);
    reply.release(answer({ unlocked: true, opened: [902], left: 0 }));
    await expect.poll(said).toEqual([only]);
    desk.release();
    await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
    expect(await said()).toEqual([only]);
  });

  test('where the list that Review comes with was made before it ended', async ({ page }) => {
    const { server, reply, said } = await sent(page, [paper(902), paper(901)]);
    const desk = held();
    Object.assign(server, { desk: desk.promise, before: [paper(902), paper(901)] });
    await review(page, 902);
    await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toHaveCount(0);
    reply.release(answer({ unlocked: true, opened: [902], left: 1 }));
    await expect.poll(said).toEqual([another]);
    desk.release();
    await expect(bar(page)).toContainText('Payslip 901');
    expect(await said()).toEqual([another]);
  });

  // 902 unlocked on the card in Activity, which gives its message.
  async function unlocked(page, left) {
    const said = await messages(page);
    await field(page).fill('heron');
    await field(page).press('Enter');
    await expect(bar(page).locator('.rv-left')).toHaveText(`${left} left`);
    return said;
  }

  test('where the paper that comes next was skipped before', async ({ page }) => {
    await serve(page, () => answer({ unlocked: true, opened: [902], left: 0 }), [paper(903, { cause: 'doubt' }), paper(902)]);
    await page.goto('/#/activity');
    await expect(bar(page)).toContainText('Does it look right?');
    await ready(page);
    await pastMoment(page);
    await button(bar(page), 'Skip').click();
    await expect(field(page)).toBeVisible();
    await ready(page);
    const said = await unlocked(page, 1);
    await expect(bar(page)).toContainText('Does it look right?');
    expect(await said()).toEqual([only]);
  });

  const goes = (page, server, expectError, id) => {
    expectError(404, `/api/documents/${id}`);
    // A list that comes meanwhile would have the paper asked for a second time.
    server.desk = new Promise(() => {});
    return page.route(new RegExp(`/api/documents/${id}$`), (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  };

  for (const [what, change] of [
    ['is gone', (page, server, expectError) => goes(page, server, expectError, 901)],
    ['was changed by somebody else', (page, server) => Object.assign(server.papers.find((d) => d.id === 901), { reason: 'The sender is not clear', date: '2026-12-01' })],
  ]) {
    test(`where the paper that comes next ${what}`, async ({ page, expectError }) => {
      const server = await serve(page, () => answer({ unlocked: true, opened: [902], left: 0 }), [paper(902), paper(901, { cause: 'doubt' }), paper(900, { cause: 'doubt' })]);
      await open(page, '/#/activity');
      await change(page, server, expectError);
      const said = await unlocked(page, what === 'is gone' ? 1 : 2);
      await expect(bar(page)).toContainText(what === 'is gone' ? 'Payslip 900' : 'The sender is not clear');
      expect(await said()).toEqual([only]);
    });
  }

  for (const [what, press, text] of [
    ['a link to a paper that somebody else has sorted out', async (page, server) => {
      server.papers.find((d) => d.id === 910).status = 'ready';
      await page.evaluate(() => { location.hash = '#/review/910'; });
    }, '“Payslip 910” was already sorted out'],
    ['an answer to a paper that is gone', async (page, server, expectError) => {
      await goes(page, server, expectError, 901);
      await button(bar(page), 'File it as it is').click();
    }, 'That one is no longer here'],
  ]) {
    test(`but for what is said to ${what}, pressed after it`, async ({ page, expectError }) => {
      const server = await serve(page, () => answer({ unlocked: true, opened: [902], left: 3 }), [paper(902), paper(901), paper(900), paper(910)]);
      await open(page, '/#/activity');
      const said = await unlocked(page, 3);
      await ready(page);
      await pastMoment(page);
      await press(page, server, expectError);
      await expect.poll(said).toEqual(['Unlocked. The other 3 have another password.', text]);
    });
  }
});

// As some seconds later, when the message of the password has gone.
const quiet = (page) => page.evaluate(async () => (await window.appModule('toast.js')).clearToasts());

// So many newer papers that what is read now lands out of sight, where it would be told of in a message.
const newer = () => Array.from({ length: 8 }, (_, i) => paper(980 + i, { status: 'ready' }));

// Starts or ends the reading of papers, and has the desk read again.
async function turn(page, server, statuses) {
  for (const [id, status] of statuses) {
    const doc = server.papers.find((d) => d.id === id);
    doc.status = status;
    server.came = server.came.filter((d) => d !== doc);
    if (status === 'ready') server.came.push(doc);
  }
  await page.evaluate(async () => {
    const { A } = await window.appModule('activity/ui.js');
    while (A.st?.loading) await new Promise((done) => setTimeout(done, 20));
    dispatchEvent(new Event('focus'));
  });
}

test('the message of what a password opened outlasts their reading and that of another paper, and papers read after it are announced', async ({ page }) => {
  const other = paper(950, { status: 'processing', title: 'Letter from elsewhere', cause: undefined });
  const server = await serve(page, () => answer({ unlocked: true, opened: [902, 901], left: 1 }), [paper(902), paper(901), paper(900), other]);
  server.came = newer();
  const toasts = page.locator('.toast:not(.leaving)');
  await open(page, '/#/activity');
  await field(page).fill('heron');
  await button(bar(page), 'Unlock').click();
  const message = 'Unlocked 2 papers. The other one has another password.';
  await expect(toasts).toHaveText([message]);
  // Both it opened are seen being read, beside the other one.
  await expect(page.locator('.dk-came .dk-box')).toContainText('2 more');

  // One that now needs a look makes the pile longer, which shows that the read has been drawn.
  await turn(page, server, [[901, 'ready'], [902, 'needs']]);
  await expect(bar(page).locator('.rv-left')).toHaveText('2 left');
  await expect(toasts).toHaveText([message]);

  await turn(page, server, [[950, 'ready']]);
  await expect(page.locator('.dk-came .dk-box')).toHaveCount(0);
  await expect(toasts).toHaveText([message]);

  await quiet(page);
  await turn(page, server, [[950, 'processing']]);
  await expect(page.locator('.dk-box[data-paper="950"]')).toBeVisible();
  await turn(page, server, [[950, 'ready']]);
  await expect(toasts).toHaveText(['Filed: Letter from elsewhere']);

  // Read again, it is news like any other.
  await turn(page, server, [[901, 'processing']]);
  await expect(page.locator('.dk-box[data-paper="901"]')).toBeVisible();
  await turn(page, server, [[901, 'ready']]);
  await expect(toasts).toHaveText(['Filed: Payslip 901']);
});

const toLibrary = async (page) => {
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
};
const toActivity = (page) => page.evaluate(() => { location.hash = '#/activity'; });
const box = (page, id) => page.locator(`.dk-box[data-paper="${id}"]`);
// What was last said, which stands here after its message has gone.
const lastSaid = (page) => page.locator('.toasts + [role="status"]');

test('a paper that a password opened and that was read out of sight is announced when it is read again', async ({ page }) => {
  const server = await serve(page, () => answer({ unlocked: true, opened: [902], left: 1 }));
  server.came = newer();
  await open(page, '/#/activity');
  await field(page).fill('heron');
  await button(bar(page), 'Unlock').click();
  await expect(box(page, 902)).toBeVisible();
  await toLibrary(page);
  await turn(page, server, [[902, 'ready']]);
  await toActivity(page);
  await expect(page.locator('.dk-came .dk-row').first()).toBeVisible();

  await quiet(page);
  await turn(page, server, [[902, 'processing']]);
  await expect(box(page, 902)).toBeVisible();
  await turn(page, server, [[902, 'ready']]);
  await expect(lastSaid(page)).toHaveText('Filed: Payslip 902');
});

for (const [listed, which] of [[50, 'all of them listed'], [1, 'more of them than are listed']]) {
  test(`coming back while what a password opened is still read, ${which}, says nothing of their reading`, async ({ page }) => {
    const server = await serve(page, () => answer({ unlocked: true, opened: [902, 901], left: 1 }), [paper(902), paper(901), paper(900)]);
    Object.assign(server, { came: newer(), listed });
    await open(page, '/#/activity');
    await field(page).fill('heron');
    await button(bar(page), 'Unlock').click();
    await expect(page.locator('.dk-box')).toContainText('1 more');
    await toLibrary(page);
    await toActivity(page);
    await expect(page.locator('.dk-box')).toContainText('1 more');

    await quiet(page);
    const said = await messages(page);
    await turn(page, server, [[902, 'ready']]);
    await expect(box(page, 901)).not.toContainText('more');
    await turn(page, server, [[901, 'ready']]);
    await expect(page.locator('.dk-box')).toHaveCount(0);
    expect(await said()).toEqual([]);
  });
}

test('a paper that a password opened stays untold when newer ones push it off the list for a while', async ({ page }) => {
  const server = await serve(page, () => answer({ unlocked: true, opened: [902], left: 1 }));
  Object.assign(server, { came: newer(), listed: 1 });
  await open(page, '/#/activity');
  await field(page).fill('heron');
  await button(bar(page), 'Unlock').click();
  await expect(box(page, 902)).toBeVisible();
  await quiet(page);
  const said = await messages(page);

  server.papers.unshift(paper(950, { status: 'processing', cause: undefined }));
  await turn(page, server, []);
  await expect(box(page, 950)).toBeVisible();
  server.papers.shift();
  await turn(page, server, []);
  await expect(box(page, 902)).toBeVisible();
  await turn(page, server, [[902, 'ready']]);
  await expect(page.locator('.dk-box')).toHaveCount(0);
  expect(await said()).toEqual([]);
});

for (const at of ['/#/activity', '/#/review/902']) {
  test(`at ${at}, how many others are locked follows what waits, around a refusal and what is selected`, async ({ page }) => {
    const server = await serve(page);
    await open(page, at);
    await field(page).fill('tide');
    await field(page).press('Enter');
    await expect(bar(page).getByRole('alert')).toHaveText('It opens none of them.');
    await field(page).evaluate((i) => i.setSelectionRange(1, 3));
    const stands = async () => {
      await expect(bar(page).getByRole('alert')).toHaveText('It opens none of them.');
      await expect(field(page)).toBeFocused();
      expect(await field(page).evaluate((i) => [i.value, i.selectionStart, i.selectionEnd])).toEqual(['tide', 1, 3]);
    };

    server.papers.unshift(paper(903));
    await turn(page, server, []);
    await expect(bar(page)).toContainText('tried on the other 2 locked papers too');
    await stands();

    server.papers.shift();
    await turn(page, server, [[901, 'processing']]);
    await expect(bar(page)).toContainText('files it. It is remembered for new ones');
    await stands();
  });
}

test('a password that does not reach the server is told of with no offer to send it again', async ({ page, expectError }) => {
  expectError(0, '/api/documents/902/unlock');
  await serve(page, () => null);
  await open(page);
  await field(page).fill('heron');
  await button(bar(page), 'Unlock').click();
  await expect(bar(page).getByRole('alert')).toContainText('No answer came back, so it may or may not be unlocked.');
  await expect(button(bar(page), 'Try again')).toHaveCount(0);
  await expect(field(page)).toHaveValue('heron');
});
