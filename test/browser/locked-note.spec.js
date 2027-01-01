// The password of a locked PDF, typed on its note in the Library.
const { test, expect } = require('./support/fixtures');
const { openQuestion, pastMoment, ready } = require('./support/helpers');

test.use({ standinFlags: ['-household'], ownStandin: true });

const note = (page) => page.locator('.l-note-paper');
// Review has a field of the same name, so only the note's counts.
const field = (page) => page.locator('.l-note').getByLabel('Password of this file');
const refusal = (page) => note(page).getByRole('alert');
const button = (page, name) => note(page).getByRole('button', { name, exact: true });
const get = (page, path) => page.evaluate(async (p) => (await window.appModule('api.js')).api.get(p), path);
const locked = async (page) => (await get(page, '/api/documents?status=needs')).documents.filter((d) => d.cause === 'locked');

// Locked papers have to wait already as the desk is drawn, the newest in front.
async function lockedWait(page, standin, count) {
  await page.goto('/#/trash');
  await standin.control('/mail', { files: Array(count).fill('locked') });
  await expect.poll(async () => (await locked(page)).length).toBe(count);
}

async function read(page) {
  await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
  await ready(page);
}

const trash = (page, id) => page.evaluate(async (n) => (await window.appModule('api.js')).api.post(`/api/documents/${n}/trash`), id);

// The server's part: what each password sent is answered with, the last one over again.
async function answers(page, ...results) {
  const sent = [];
  await page.route('**/api/documents/*/unlock', async (route) => {
    sent.push(route.request().postDataJSON().password);
    const result = results[Math.min(sent.length, results.length) - 1];
    const id = Number(new URL(route.request().url()).pathname.split('/').at(-2));
    await route.fulfill({ json: typeof result === 'function' ? await result(id) : result });
  });
  return sent;
}

const nothing = (left) => ({ unlocked: false, opened: [], left, stuck: 0, this_stuck: false });

const selected = (page) => field(page).evaluate((el) => el === document.activeElement && el.value.slice(el.selectionStart, el.selectionEnd));

async function open(page) {
  await page.goto('/#/library');
  await expect(field(page)).toBeVisible();
  await read(page);
}

test('what is typed is dropped without a question on leaving, and is nowhere afterwards', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  await open(page);
  const kept = () => page.evaluate(() => [location.href, JSON.stringify(localStorage), JSON.stringify(sessionStorage),
    document.documentElement.outerHTML, ...[...document.querySelectorAll('input')].map((i) => i.value)].join('\n'));

  await field(page).fill('heron');
  await button(page, 'Not now').click();
  await expect(field(page)).toHaveCount(0);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(await kept()).not.toContain('heron');

  await page.reload();
  await expect(field(page)).toBeVisible();
  await read(page);
  await field(page).fill('heron');
  await page.getByRole('link', { name: 'Activity' }).first().click();
  await expect(field(page)).toHaveCount(0);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.goBack();
  await expect(field(page)).toHaveValue('');
  expect(await kept()).not.toContain('heron');
});

test('Enter sends what is typed once, however long it is held, and nothing for an empty field', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  const sent = await answers(page, nothing(1));
  await open(page);

  await button(page, 'Unlock').click();
  await expect(field(page)).toBeFocused();
  await field(page).press('Enter');
  await field(page).fill(' heron ');
  await page.keyboard.down('Enter');
  await expect(refusal(page)).toHaveText('That isn’t its password.');
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  await read(page);
  expect(sent).toEqual([' heron ']);
  expect(await page.evaluate(() => location.href + JSON.stringify(localStorage) + JSON.stringify(sessionStorage))).not.toContain('heron');
});

test('a wrong password stays, selected, to be typed over', async ({ page, standin }) => {
  await lockedWait(page, standin, 3);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await answers(page, async () => { await held; return nothing(3); }, async (id) => {
    const other = (await locked(page)).find((d) => d.id !== id).id;
    await trash(page, other);
    return { ...nothing(2), opened: [other] };
  });
  await open(page);
  await expect(note(page)).toContainText('the 2 other locked papers');

  await field(page).fill('tide');
  await button(page, 'Unlock').click();
  await expect(field(page)).toHaveAttribute('readonly', '');
  await expect(button(page, 'Unlock')).toHaveAttribute('data-waiting', '');
  release();
  await expect(refusal(page)).toHaveText('It opens none of them.');
  await expect(field(page)).toHaveAttribute('aria-invalid', 'true');
  expect(await selected(page)).toBe('tide');

  await field(page).pressSequentially('heron');
  await expect(refusal(page)).toHaveCount(0);
  await expect(field(page)).not.toHaveAttribute('aria-invalid');

  await read(page);
  await field(page).press('Enter');
  await expect(refusal(page)).toHaveText('Not this one’s, but it opened 1 other.');
  // The count is drawn anew, around the same field.
  await expect(note(page)).toContainText('It has another password. Archive tries it on the other locked paper');
  await expect(field(page)).toHaveValue('heron');
  expect(await selected(page)).toBe('heron');
});

test('a password half typed outlives an arrival', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  await open(page);
  await field(page).pressSequentially('her');
  const before = await page.locator('.l-note-foot span').textContent();
  await standin.control('/mail', { files: ['locked'] });
  await expect.poll(async () => (await locked(page)).length).toBe(2);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] })));
  await expect(page.locator('.l-note-foot span')).not.toHaveText(before);
  await expect(field(page)).toHaveValue('her');
  await expect(field(page)).toBeFocused();
});

// Has the desk read again what waits, as it does after an upload or a move to the Trash.
const reread = (page) => page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] })));

test('how many others are locked follows what waits, around a refusal and what is selected', async ({ page, standin }) => {
  await lockedWait(page, standin, 2);
  await answers(page, nothing(2));
  await open(page);
  await expect(note(page)).toContainText('on the other locked paper,');
  await field(page).fill('tide');
  await field(page).press('Enter');
  await expect(refusal(page)).toHaveText('It opens none of them.');
  await read(page);
  await field(page).evaluate((el) => el.setSelectionRange(1, 3));
  const stands = async () => {
    await expect(refusal(page)).toHaveText('It opens none of them.');
    await expect(field(page)).toHaveValue('tide');
    expect(await selected(page)).toBe('id');
  };
  const front = Number(await page.locator('.l-desk-asked').getAttribute('data-id'));
  const other = (await locked(page)).find((d) => d.id !== front).id;
  const post = (act) => page.evaluate(async (path) => (await window.appModule('api.js')).api.post(path), `/api/documents/${other}/${act}`);

  await standin.control('/mail', { files: ['locked'] });
  await expect.poll(async () => (await locked(page)).length).toBe(3);
  await reread(page);
  await expect(note(page)).toContainText('on the 2 other locked papers,');
  await stands();

  await post('trash');
  await reread(page);
  await expect(note(page)).toContainText('on the other locked paper,');
  await stands();

  await post('restore');
  await reread(page);
  await expect(note(page)).toContainText('on the 2 other locked papers,');
  await stands();
});

test('another paper unlocked and back with a question between two reads is no longer counted', async ({ page, standin }) => {
  await lockedWait(page, standin, 2);
  await open(page);
  await expect(note(page)).toContainText('on the other locked paper,');
  const front = Number(await page.locator('.l-desk-asked').getAttribute('data-id'));
  await page.route('**/api/arrivals*', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const d of json.needs_look) if (d.id !== front) d.cause = 'doubt';
    await route.fulfill({ response, json });
  });
  await reread(page);
  await expect(note(page)).toContainText('Archive takes it off, and keeps it');
});

// Firefox offers to save what a password field holds as it leaves the page, even to be put back at once. taken answers
// what the field held each time it, or anything around it, was taken out.
async function inFirefox(page) {
  await page.addInitScript(() => {
    const supports = CSS.supports.bind(CSS);
    CSS.supports = (...asked) => asked[0] === '-moz-orient' || supports(...asked);
    const taken = window.taken = [];
    customElements.define('x-watch', class extends HTMLElement {
      disconnectedCallback() { taken.push(this.parentNode.querySelector('input').value); }
    });
  });
  return () => page.evaluate(() => window.taken);
}
const watch = (page) => field(page).evaluate((el) => el.form.append(document.createElement('x-watch')));

const WIDE = { width: 1440, height: 900 };
const TABLET = { width: 820, height: 1180 };

test('no move of the note takes what is typed out of the page, and the text and the caret are there after each', async ({ page, standin }) => {
  await page.setViewportSize(WIDE);
  await lockedWait(page, standin, 1);
  const taken = await inFirefox(page);
  await page.goto('about:blank');
  await open(page);
  await field(page).focus();
  await watch(page);
  await field(page).pressSequentially('heron');
  await field(page).evaluate((el) => el.setSelectionRange(1, 3));
  const holds = async (what) => {
    // In one reading: a changing address empties the field for a moment, which may fall between two.
    await expect.poll(() => field(page).evaluate((el) => [el.value, el.selectionStart, el.selectionEnd]), what).toEqual(['heron', 1, 3]);
    expect((await taken()).filter(Boolean), what).toEqual([]);
  };
  const turned = async (at, stacked) => {
    await page.setViewportSize(stacked ? TABLET : WIDE);
    await expect(page.locator('.l-desk-low-tray'), at).toHaveCount(stacked ? 1 : 0);
    await holds(at);
  };
  const [{ id }] = await locked(page);

  await turned('narrow', true);
  await expect(field(page)).toBeFocused();
  await turned('wide', false);
  await expect(field(page)).toBeFocused();
  for (const at of ['view', 'desk']) {
    if (at === 'view') await page.evaluate((n) => { location.hash = `#/library?paper=${n}`; }, id);
    else await page.keyboard.press('Escape');
    await expect(page.locator('.l-note')).toHaveAttribute('data-at', at);
    // Escape draws the desk before the address has changed.
    await expect(page).toHaveURL(at === 'view' ? new RegExp(`paper=${id}$`) : /#\/library$/);
    await holds(at);
    // Opening and closing say where the keyboard goes.
    await expect(field(page)).not.toBeFocused();
    if (at === 'view') {
      await turned('narrow beside the large paper', true);
      await turned('wide beside the large paper', false);
    }
  }
});

async function openUnheard(page) {
  const { documents: [{ id }] } = await get(page, '/api/documents?status=ready');
  await page.route(new RegExp(`/api/documents/${id}$`), async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'needs', cause: 'no_text' } });
  });
  await page.evaluate((n) => { location.hash = `#/library?paper=${n}`; }, id);
  await expect(page.locator('.l-note')).toHaveAttribute('data-at', 'view');
}

test('back from a large paper that took its place, the field is empty again as the address changes', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  await inFirefox(page);
  await page.goto('about:blank');
  await open(page);
  await openUnheard(page);
  await expect(field(page)).toHaveCount(0);
  await page.keyboard.press('Escape');
  // Or the step back empties the field by itself, before the change made here is looked at.
  await expect(page).toHaveURL(/#\/library$/);
  await field(page).fill('heron');
  expect(await field(page).evaluate((el) => { dispatchEvent(new HashChangeEvent('hashchange', { oldURL: location.href, newURL: location.href })); return el.value; })).toBe('');
  await expect(field(page)).toHaveValue('heron');
});

for (const [what, leave] of [
  ['Not now', (page) => button(page, 'Not now').click()],
  ['another screen', (page) => page.getByRole('link', { name: 'Activity' }).first().click()],
  ['a large paper the desk has not heard waits', openUnheard],
  ['a Library the person may no longer see', async (page, standin, expectError) => {
    await page.route('**/api/desk?*', (route) => route.fulfill({ status: 403, json: { error: 'not allowed' } }));
    expectError(403, '/api/desk');
    await reread(page);
  }],
]) {
  test(`the field is empty as it goes for ${what}`, async ({ page, standin, expectError }) => {
    await lockedWait(page, standin, 1);
    const taken = await inFirefox(page);
    await page.goto('about:blank');
    await open(page);
    await field(page).focus();
    await watch(page);
    await field(page).pressSequentially('heron');
    await leave(page, standin, expectError);
    await expect(field(page)).toHaveCount(0);
    // A picture of the old page may stay a moment longer.
    await expect(page.locator('x-watch')).toHaveCount(0);
    const held = await taken();
    expect(held.length).toBeGreaterThan(0);
    expect(held.filter(Boolean)).toEqual([]);
  });
}

test('beside the large paper the field keeps the keyboard, and the paper stays up once it opens', async ({ page, standin }) => {
  await lockedWait(page, standin, 1);
  const [paper] = await locked(page);
  let opened = false;
  let looks = 0;
  await answers(page, nothing(1), () => {
    opened = true;
    return { ...nothing(0), unlocked: true, opened: [paper.id] };
  });
  // Once opened it is being read at the first look, and read at the next.
  await page.route(new RegExp(`/api/documents/${paper.id}$`), async (route) => {
    const response = await route.fetch();
    const doc = await response.json();
    if (!opened) return route.fulfill({ response });
    const reading = ++looks === 1;
    return route.fulfill({ json: { ...doc, cause: undefined, status: reading ? 'processing' : 'ready', title: reading ? doc.title : 'Opened letter' } });
  });
  await page.goto(`/#/library?paper=${paper.id}`);
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Password of this file')).toBeVisible();
  await read(page);

  await field(page).fill('tide');
  const again = page.waitForResponse((r) => r.url().endsWith(`/api/documents/${paper.id}`));
  await field(page).press('Enter');
  await expect(refusal(page)).toHaveText('That isn’t its password.');
  await again;
  await read(page);
  expect(await selected(page)).toBe('tide');

  await field(page).pressSequentially('heron');
  await field(page).press('Enter');
  await expect(page.locator('.toasts').getByText('Unlocked. Archive is reading it.')).toBeVisible();
  await expect(dialog.getByLabel('Password of this file')).toHaveCount(0);
  await expect(dialog).toBeFocused();
  await expect(dialog.getByRole('heading', { name: 'Opened letter' })).toBeVisible();
});

test('on the desk the opened paper leaves and the next one is asked about', async ({ page, standin }) => {
  await lockedWait(page, standin, 2);
  await answers(page, async (id) => {
    await trash(page, id);
    return { ...nothing(1), unlocked: true, opened: [id] };
  });
  await open(page);
  const front = await page.locator('.l-desk-asked').getAttribute('data-id');
  // The sheet on its way to its folder is a copy, straight under the body.
  await page.evaluate(() => {
    window.flown = [];
    new MutationObserver((list) => {
      for (const el of list.flatMap((m) => [...m.addedNodes])) if (el.matches?.('.l-desk-page')) window.flown.push(Boolean(el.querySelector('.l-desk-lock')));
    }).observe(document.body, { childList: true });
  });
  await field(page).fill('heron');
  await field(page).press('Enter');
  await expect(page.locator('.toasts').getByText('Unlocked. The other one has another password.')).toBeVisible();
  await expect(page.locator('.l-desk-asked')).not.toHaveAttribute('data-id', front);
  await expect(note(page)).toContainText('It has another password. Type it,');
  await expect(field(page)).toHaveValue('');
  // No padlock on the one that is open; the next one is still locked.
  expect(await page.evaluate(() => window.flown)).toEqual([false]);
  await expect(page.locator('.l-desk-asked .l-desk-lock')).toBeVisible();
});

test.describe('in Review, a password that opens the last that waits', () => {
  const bar = (page) => page.locator('.rv-bar');

  // Every message from here on.
  const messages = async (page) => {
    await page.evaluate(() => {
      window.messages = [];
      new MutationObserver((list) => { for (const el of list.flatMap((m) => [...m.addedNodes])) window.messages.push(el.textContent); })
        .observe(document.querySelector('.toasts + [role="status"]'), { childList: true });
    });
    return () => page.evaluate(() => window.messages);
  };

  // So many locked papers wait and nothing else does. Answers the id of the newest.
  async function wait(page, standin, count) {
    await lockedWait(page, standin, count);
    for (const { id, cause } of (await get(page, '/api/documents?status=needs')).documents) if (cause !== 'locked') await trash(page, id);
    return (await locked(page))[0].id;
  }

  async function unlock(page) {
    const input = bar(page).getByLabel('Password of this file');
    await expect(input).toBeVisible();
    await ready(page);
    await input.fill('heron');
    await input.press('Enter');
  }

  const fromPage = async (page, id) => {
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    await page.locator(':is(.doc-side, .ask-sheet) .callout').getByRole('button', { name: 'Unlock it' }).click();
  };
  const fromNote = async (page) => {
    await open(page);
    await button(page, 'Fill it in').click();
  };

  for (const [from, go, back] of [['its page', fromPage, /#\/doc\/\d+$/], ['the note', fromNote, /#\/library$/]]) {
    for (const [count, text] of [[1, 'Unlocked. Archive is reading it.'], [3, 'Unlocked 3 papers. Archive is reading them.']]) {
      test(`come to from ${from}, ${count === 1 ? 'the only one' : 'three at once'}, goes back there and says that alone`, async ({ page, standin }) => {
        await go(page, await wait(page, standin, count));
        const said = await messages(page);
        await unlock(page);
        await expect(page).toHaveURL(back);
        await expect(bar(page)).toHaveCount(0);
        // The Library tells by itself of what has been read since.
        expect((await said()).filter((t) => !t.includes('is filed in'))).toEqual([text]);
      });
    }
  }

  test('is the last thing said, also where another was filed before it', async ({ page, standin }) => {
    const id = await wait(page, standin, 2);
    await fromPage(page, id);
    await expect(bar(page)).toBeVisible();
    await ready(page);
    await pastMoment(page);
    const said = await messages(page);
    await bar(page).getByRole('button', { name: 'File it as it is' }).click();
    await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
    await unlock(page);
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
    await expect(bar(page)).toHaveCount(0);
    expect((await said()).at(-1)).toBe('Unlocked. Archive is reading it.');
  });

  test('before another is filed there, leaves the last word to the count', async ({ page, standin }) => {
    await wait(page, standin, 1);
    await standin.control('/mail', { files: ['locked-tide'] });
    await expect.poll(async () => (await locked(page)).length).toBe(2);
    const id = (await locked(page))[1].id;
    await fromPage(page, id);
    const said = await messages(page);
    await unlock(page);
    await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
    await ready(page);
    await pastMoment(page);
    await bar(page).getByRole('button', { name: 'File it as it is' }).click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
    await expect.poll(async () => (await said()).at(-1)).toBe('1 paper filed');
  });

  test('on the card in Activity, leaves it to be said to who then follows a link that nothing waits', async ({ page, standin }) => {
    const id = await wait(page, standin, 1);
    await page.evaluate(() => { location.hash = '#/activity'; });
    await unlock(page);
    await expect(bar(page)).toBeHidden();
    const said = await messages(page);
    await page.evaluate(async (n) => (await window.appModule('review/pile.js')).openReview((hash) => { location.hash = hash; }, n), id);
    await expect.poll(said).toContain('Nothing needs a look');
  });
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('the large paper says it is locked, and offers no field', async ({ page, standin }) => {
    await standin.control('/mail', { files: ['locked'] });
    await page.goto('/#/library');
    await expect.poll(async () => (await locked(page)).length).toBe(1);
    const [paper] = await locked(page);
    await page.goto(`/#/library?paper=${paper.id}`);
    await expect(page.getByRole('dialog')).toContainText('Locked with a password');
    await expect(page.getByRole('dialog')).not.toContainText('Needs a look');
    await expect(field(page)).toHaveCount(0);
  });
});

test.describe('while a password is being tried', () => {
  const on = (page, screen) => page.locator(screen === 'Library' ? '.l-note' : '.rv-bar');
  const password = (page, screen) => on(page, screen).getByLabel('Password of this file');
  const go = async (page, screen) => {
    await page.evaluate((to) => { location.hash = to; }, screen === 'Library' ? '#/library' : '#/activity');
    await expect(password(page, screen)).toBeVisible();
  };
  const unlockOn = (page, screen) => on(page, screen).getByRole('button', { name: 'Unlock', exact: true });
  const dim = (el) => el.evaluate((e) => Number(getComputedStyle(e).opacity) < 1);

  const tried = async (page, screen) => {
    await expect(password(page, screen)).toHaveAttribute('readonly', '');
    await expect(unlockOn(page, screen)).toHaveAttribute(screen === 'Library' ? 'data-waiting' : 'aria-busy', /^(true)?$/);
  };

  // A password typed on screen whose answer waits for release. said: every message from then on.
  async function start(page, standin, count, screen, result) {
    await lockedWait(page, standin, count);
    const ids = (await locked(page)).map((d) => d.id).sort((a, b) => b - a);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    const sent = await answers(page, async () => {
      await held;
      const { opened = [] } = result(ids);
      // One the server has opened before is gone by now.
      for (const { id } of await locked(page)) if (opened.includes(id)) await trash(page, id);
      return { ...nothing(count - opened.length), ...result(ids) };
    });
    await go(page, screen);
    await read(page);
    await page.evaluate(() => {
      window.messages = [];
      new MutationObserver((list) => { for (const el of list.flatMap((m) => [...m.addedNodes])) window.messages.push(el.textContent); })
        .observe(document.querySelector('.toasts + [role="status"]'), { childList: true });
    });
    await password(page, screen).fill('heron');
    await unlockOn(page, screen).click();
    await expect.poll(() => sent.length).toBe(1);
    return { ids, sent, release, said: () => page.evaluate(() => window.messages) };
  }

  for (const [from, to] of [['Library', 'Activity'], ['Activity', 'Library']]) {
    for (const back of [false, true]) {
      const seen = back ? from : to;
      test(`started in the ${from} and looked at ${back ? 'there again' : `in the ${to}`}, it waits for its end, which is told once`, async ({ page, standin }) => {
        const { sent, release, said } = await start(page, standin, 2, from, ([first]) => ({ unlocked: true, opened: [first] }));
        await go(page, to);
        if (back) await go(page, from);
        await tried(page, seen);
        await expect(password(page, seen)).toHaveValue('');
        await ready(page);
        await unlockOn(page, seen).click();
        await on(page, seen).getByRole('button', { name: /^(Not now|Skip)$/ }).click();
        await tried(page, seen);

        release();
        await expect(password(page, seen)).not.toHaveAttribute('readonly');
        await expect(on(page, seen)).toContainText('It has another password. Type it,');
        expect(await said()).toEqual(['Unlocked. The other one has another password.']);
        expect(sent).toEqual(['heron']);
      });
    }

    test(`a wrong one typed in the ${from} is told of in the ${to}`, async ({ page, standin }) => {
      const { release, said } = await start(page, standin, 2, from, () => ({}));
      await go(page, to);
      await tried(page, to);
      release();
      await expect(on(page, to).getByRole('alert')).toHaveText('It opens none of them.');
      await expect(password(page, to)).not.toHaveAttribute('readonly');
      expect(await said()).toEqual([]);
    });
  }

  test('a locked paper behind the one it was typed for waits too, and goes without a word of its own', async ({ page, standin }) => {
    const { ids: [first, second], release, said } = await start(page, standin, 3, 'Library', (ids) => ({ unlocked: true, opened: ids.slice(0, 2) }));
    // The server opens them one after the other, and answers after the last.
    await trash(page, first);
    await go(page, 'Activity');
    await tried(page, 'Activity');
    await go(page, 'Library');
    await tried(page, 'Library');
    await expect(page.locator('.l-desk-asked')).toHaveAttribute('data-id', String(second));
    release();
    await expect(page.locator('.l-desk-asked')).not.toHaveAttribute('data-id', String(second));
    await expect(password(page, 'Library')).not.toHaveAttribute('readonly');
    expect(await said()).toEqual(['Unlocked 2 papers. The other one has another password.']);
  });

  test('beside another locked paper opened large, a wrong one is told of by the name of its own', async ({ page, standin }) => {
    const { ids: [first, second], release, said } = await start(page, standin, 2, 'Library', () => ({}));
    const { title, file } = await get(page, `/api/documents/${first}`);
    await page.evaluate((id) => { location.hash = `#/library?paper=${id}`; }, second);
    await expect(page.locator('.l-note')).toHaveAttribute('data-at', 'view');
    await tried(page, 'Library');
    release();
    await expect.poll(said).toEqual([`“${title || file}”: It opens none of them.`]);
    await expect(refusal(page)).toHaveCount(0);
  });

  test('the note keeps its spinner on its way from the large paper to the desk', async ({ page, standin }) => {
    await lockedWait(page, standin, 1);
    const [paper] = await locked(page);
    await answers(page, () => new Promise(() => {}));
    await page.goto(`/#/library?paper=${paper.id}`);
    await expect(field(page)).toBeVisible();
    await read(page);
    await field(page).fill('heron');
    await field(page).press('Enter');
    await tried(page, 'Library');
    await page.keyboard.press('Escape');
    await expect(page.locator('.l-note')).toHaveAttribute('data-at', 'desk');
    await tried(page, 'Library');
  });

  test('the answers on the note that take no press are dimmed, until it ends', async ({ page, standin }) => {
    const { release } = await start(page, standin, 2, 'Library', () => ({}));
    await tried(page, 'Library');
    for (const name of ['Fill it in', 'Trash', 'Not now']) expect(await dim(button(page, name)), name).toBe(true);
    expect(await dim(button(page, 'Unlock'))).toBe(false);
    release();
    await expect(refusal(page)).toBeVisible();
    for (const name of ['Fill it in', 'Trash', 'Not now']) expect(await dim(button(page, name)), name).toBe(false);
  });

  test('another paper opened large has its answers undimmed, and so has the desk after it', async ({ page, standin }) => {
    await start(page, standin, 1, 'Library', () => ({}));
    const { documents } = await get(page, '/api/documents?status=needs');
    const { id } = documents.find((d) => d.cause !== 'locked');
    await page.evaluate((n) => { location.hash = `#/library?paper=${n}`; }, id);
    for (const at of ['view', 'desk']) {
      if (at === 'desk') await page.keyboard.press('Escape');
      await expect(page.locator('.l-note')).toHaveAttribute('data-at', at);
      await expect(field(page)).toHaveCount(0);
      await expect(note(page).locator('.l-note-opt').first()).toHaveCSS('opacity', '1');
    }
  });
});
