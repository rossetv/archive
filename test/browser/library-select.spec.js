const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

let sent;

test.beforeEach(async ({ page }) => {
  // The bulk call is answered here, so that the documents other tests read stay as they are.
  sent = [];
  await page.route('**/api/bulk', (route) => {
    const body = route.request().postDataJSON();
    sent.push(body);
    return route.fulfill({ json: { batch: 'b1', count: body.ids.length } });
  });
});

const cards = (page) => page.locator('.l-open .l-card[data-id]');
const bar = (page) => page.getByRole('toolbar', { name: 'Picked papers' });
const button = (page, name) => bar(page).getByRole('button', { name, exact: true });
const item = (page, name) => page.getByRole('menuitem', { name });
// The one open now: one just closed is still fading.
const menu = (page) => page.locator('.menu[role=menu]');
const idOf = async (card) => Number(await card.getAttribute('data-id'));
const run = (page, name, ...args) => page.evaluate(([fn, a]) => window.appModule('./library/pick.js').then((m) => m[fn](...a)), [name, args]);

const open = async (page, hash = '/#/library?sort=newest') => {
  await page.goto(hash);
  await expect(cards(page).first()).toBeVisible();
};
// While picking a press picks.
const pickCards = async (page, ...nth) => {
  await run(page, 'start');
  for (const n of nth) await cards(page).nth(n).click();
};
const rerun = async (page) => {
  await button(page, 'More').click();
  await item(page, 'File again with AI').click();
};
// A page of three, so that there is more than the list holds, and a total of the test's choosing.
const moreToLoad = async (page, total) => {
  await page.route('**/library/state.js', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, body: (await response.text()).replace(/PAGE = \d+/, 'PAGE = 3') });
  });
  await page.route(/\/api\/documents\?/, async (route) => {
    const json = await (await route.fetch()).json();
    await route.fulfill({ json: { ...json, total } });
  });
};

test('a press picks, Shift picks up to it, and Escape ends', async ({ page }) => {
  await open(page);
  await pickCards(page, 0);
  await cards(page).nth(2).click({ modifiers: ['Shift'] });
  await expect(bar(page)).toContainText('3 picked');
  await expect(page.locator('.l-card.picked')).toHaveCount(3);
  await expect(page).not.toHaveURL(/paper=/);
  await noSidewaysScroll(page);
  await page.keyboard.press('Escape');
  await expect(bar(page)).toHaveCount(0);
  await expect(page.locator('.l-card.picked')).toHaveCount(0);
});

test('a pick that the filters hide is said and not acted on', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const bill = documents.find((d) => d.type?.name === 'Bill');
  const other = documents.find((d) => d.type && d.type.name !== 'Bill');
  await open(page);
  await run(page, 'start');
  for (const d of [bill, other]) await page.locator(`.l-open .l-card[data-id="${d.id}"]`).click();
  await page.evaluate((id) => window.appModule('./library/state.js').then((m) => m.narrow('type', id)), bill.type.id);

  await expect(bar(page)).toContainText('2 picked');
  await expect(bar(page)).toContainText('1 not shown here');
  await noSidewaysScroll(page);
  await rerun(page);
  await expect.poll(() => sent.map((b) => b.ids)).toEqual([[bill.id]]);
  // The picks outlive the action.
  await expect(bar(page)).toContainText('2 picked');

  await button(page, 'Show').click();
  // The old cards, and what is said of them, stand until the list has answered.
  await page.locator('.l-open:not([aria-busy])').waitFor();
  await expect(bar(page).getByText('not shown here')).toBeHidden();
});

test('on a phone More stands whole under a message while a pick is not shown', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wider screen’s menu drops from its button');
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const bill = documents.find((d) => d.type?.name === 'Bill');
  const other = documents.find((d) => d.type && d.type.name !== 'Bill');
  await open(page);
  await run(page, 'start');
  for (const d of [bill, other]) await page.locator(`.l-open .l-card[data-id="${d.id}"]`).click();
  await page.evaluate((id) => window.appModule('./library/state.js').then((m) => m.narrow('type', id)), bill.type.id);
  await expect(bar(page)).toContainText('1 not shown here');
  await button(page, 'Move').click();
  await page.getByRole('menuitem').first().click();
  await expect(page.locator('.toast').getByRole('button', { name: 'Undo' })).toBeVisible();
  await button(page, 'More').click();
  await expect(item(page, 'Read the text again')).toBeEnabled();
  // The messages end above it, instead of stretching down the screen and leaving it a strip at the foot.
  const bottom = (el) => el.getBoundingClientRect().bottom;
  await expect.poll(async () => await page.locator('.toasts').evaluate(bottom) <= (await menu(page).boundingBox()).y).toBe(true);
  await expect(item(page, 'Search')).toBeInViewport({ ratio: 1 });
  await expect(item(page, 'Read the text again')).toBeInViewport({ ratio: 1 });
});

test('Drop forgets the picks that are not shown', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const bill = documents.find((d) => d.type?.name === 'Bill');
  const other = documents.find((d) => d.type && d.type.name !== 'Bill');
  await open(page);
  await run(page, 'start');
  for (const d of [bill, other]) await page.locator(`.l-open .l-card[data-id="${d.id}"]`).click();
  await page.evaluate((id) => window.appModule('./library/state.js').then((m) => m.narrow('type', id)), bill.type.id);
  await button(page, 'Drop').click();
  await expect(bar(page)).toContainText('1 picked');
  await expect(bar(page).getByText('not shown here')).toBeHidden();
});

for (const days of [30, undefined]) {
  test(`what is thrown away is said to be in the Trash${days ? ' until the day it goes' : ', with no date while none is told'}`, async ({ page }) => {
    await page.route('**/api/me', async (route) => {
      const json = await (await route.fetch()).json();
      await route.fulfill({ json: { ...json, trash_days: days } });
    });
    await open(page);
    const until = days ? ` until ${await page.evaluate((n) => {
      const day = new Date();
      day.setDate(day.getDate() + n);
      return day.toLocaleDateString('en-GB', { day: 'numeric', month: 'long' });
    }, days)}` : '';
    const title = (await cards(page).first().locator('.l-card-title').textContent()).trim();
    await pickCards(page, 0);
    await button(page, 'Trash').click();
    await expect(page.locator('.toast .msg')).toHaveText(`“${title}” is in the Trash${until}`);
    await expect(page.getByRole('button', { name: 'Undo' })).toBeVisible();

    await pickCards(page, 0, 1, 2);
    await button(page, 'Trash').click();
    await expect(page.locator('.toast .msg')).toHaveText(`3 papers are in the Trash${until}`);
  });
}

test('what was skipped follows the message, and only what went is counted', async ({ page }) => {
  await page.route('**/api/bulk', (route) => {
    const { ids } = route.request().postDataJSON();
    return route.fulfill({ json: { batch: 'b1', count: ids.length - 1, skipped: [{ id: ids[0], why: 'being read already' }] } });
  });
  await open(page);
  await pickCards(page, 0, 1, 2);
  await button(page, 'Trash').click();
  await expect(page.locator('.toast .msg')).toHaveText(/^2 papers are in the Trash until \d+ \w+; 1 is being read already$/);
});

test('an action is sent once while it works, and the bar keeps its names', async ({ page }) => {
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route('**/api/bulk', async (route) => {
    sent.push(route.request().postDataJSON());
    await held;
    await route.fulfill({ json: { batch: 'b1', count: 1 } });
  });
  await open(page);
  await pickCards(page, 0);
  const id = await idOf(cards(page).first());
  for (const name of ['Tag', 'Move', 'For', 'Trash', 'More', 'Stop selecting']) await expect(button(page, name)).toBeVisible();
  await noSidewaysScroll(page);
  const trash = button(page, 'Trash');
  await trash.click();
  await expect(trash).toHaveAttribute('aria-busy', 'true');
  await trash.click({ force: true });
  release();
  await expect(page.getByRole('button', { name: 'Undo' })).toBeVisible();
  expect(sent).toEqual([{ ids: [id], op: 'trash' }]);
});

test('every match can be picked, up to 500', async ({ page, expectError }) => {
  await moreToLoad(page, 501);
  const far = Array.from({ length: 500 }, (_, i) => 10_000 + i);
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ json: { ids: far, total: 501 } }));
  // The last four picked are shown in the bar, and these are no papers of this server's.
  for (const id of far.slice(-4)) for (const path of ['', '/thumb']) expectError(404, `/api/documents/${id}${path}`);
  await open(page);
  await pickCards(page, 0);
  // A phone has it first under the dots.
  if (page.viewportSize().width < 700) {
    await button(page, 'More').click();
    await item(page, 'Pick the first 500 of 501').click();
  } else await button(page, 'First 500 of 501').click();
  await expect(bar(page)).toContainText('500 picked');
  await expect(bar(page).getByText('not shown here')).toBeHidden();
  await rerun(page);
  await expect.poll(() => sent[0]?.ids).toEqual(far);
});

test('a pile of more than 500 is put back when pressed again', async ({ page, expectError }) => {
  const far = Array.from({ length: 501 }, (_, i) => 10_000 + i);
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ json: { ids: far, total: 501 } }));
  // The last four picked are shown in the bar, and these are no papers of this server's.
  for (const id of far.slice(496, 500)) for (const path of ['', '/thumb']) expectError(404, `/api/documents/${id}${path}`);
  await open(page);
  await run(page, 'pickPile', { key: 'long' });
  await expect(bar(page)).toContainText('500 picked');
  await run(page, 'pickPile', { key: 'long' });
  await expect(bar(page)).toHaveCount(0);
});

test('a locked paper picked with its pile has its padlock in the hand, and its page once it is unlocked', async ({ page }) => {
  test.skip(page.viewportSize().width < 1000, 'the bar has no room for the hand');
  const id = 10_000;
  const row = (await (await page.request.get('/api/documents?limit=1')).json()).documents[0];
  let locked = true;
  let refused;
  const noPicture = new Promise((resolve) => { refused = resolve; });
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ json: { ids: [id], total: 1 } }));
  await page.route(`**/api/documents/${id}/thumb*`, async (route) => {
    if (!locked) return route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="210" height="297"/>' });
    await route.fulfill({ status: 204 });
    refused();
  });
  await page.route(`**/api/documents/${id}`, async (route) => {
    await noPicture;
    await route.fulfill({ json: { ...row, id, status: 'ready', cause: locked ? 'locked' : undefined } });
  });
  await open(page);
  await run(page, 'pickPile', { key: 'locked' });
  const hand = page.locator('.l-pick-hand > span');
  await expect(hand.locator('svg')).toBeVisible();

  locked = false;
  await page.evaluate(() => { location.hash = '#/settings'; });
  await expect(page.locator('.board')).toBeVisible();
  await open(page);
  // The list kept from before is there at once, and can be picked from once it has been confirmed.
  await expect.poll(() => page.evaluate(async () => (await window.appModule('library/state.js')).T.unchecked)).toBe(false);
  await run(page, 'pickPile', { key: 'locked' });
  await expect(hand.locator('img')).toBeVisible();
  await expect(hand.locator('svg')).toHaveCount(0);
});

test('a tag just added to a pile the list has not loaded can be taken off it again', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60&sort=newest')).json();
  const tags = (await (await page.request.get('/api/values/tag?q=')).json()).values;
  const far = documents.slice(3).find((d) => tags.some((t) => !d.tags?.some((has) => has.id === t.id)));
  const tag = tags.find((t) => !far.tags?.some((has) => has.id === t.id));
  await moreToLoad(page, 900);
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ json: { ids: [far.id], total: 1 } }));
  await open(page);
  const told = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/documents/${far.id}`);
  await run(page, 'pickPile', { key: 'far' });
  await (await told).finished();
  await button(page, 'Tag').click();
  await menu(page).getByRole('searchbox').fill(tag.name);
  await item(page, tag.name).first().click();
  await expect.poll(() => sent[0]?.op).toBe('add_tag');
  await button(page, 'More').click();
  await item(page, 'Remove a tag…').click();
  const taking = menu(page).filter({ hasText: 'Take a tag off 1 paper' });
  await expect(taking.getByRole('menuitem', { name: tag.name }).first()).toBeVisible();
});

test('All lays the list out again where a match has come among those drawn and another gone', async ({ page }) => {
  const [a, b, c, newcomer] = (await (await page.request.get('/api/documents?limit=60')).json()).documents.map((d) => d.id);
  await moreToLoad(page, 900);
  // As many as before, one of them not in the list on screen.
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ json: { ids: [a, newcomer, b, c], total: 900 } }));
  await open(page);
  await pickCards(page, 0);
  const again = page.waitForRequest(/\/api\/documents\?/, { timeout: 5000 });
  if (page.viewportSize().width >= 700) await button(page, 'First 500 of 900').click();
  else {
    await button(page, 'More').click();
    await item(page, 'Pick the first 500 of 900').click();
  }
  await again;
});

test('a server that cannot list every match picks only what is shown', async ({ page, expectError }) => {
  expectError(404, '/api/documents/ids');
  await moreToLoad(page, 900);
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await open(page);
  await pickCards(page, 0);
  if (page.viewportSize().width >= 700) await button(page, 'First 500 of 900').click();
  else {
    await button(page, 'More').click();
    await item(page, 'Pick the first 500 of 900').click();
  }
  await expect(bar(page)).toContainText(`${await cards(page).count()} picked`);
  await expect(bar(page)).not.toContainText('900');
});

test('a sender is picked from those found, and said', async ({ page }) => {
  await open(page);
  await pickCards(page, 0);
  await button(page, 'More').click();
  await item(page, 'Who sent them…').click();
  await expect(menu(page)).toContainText('Sender of 1 paper');
  await page.getByRole('searchbox', { name: 'Find or add a sender' }).fill('globex');
  await item(page, /^Globex Water/).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ op: 'set_sender', value: { id: expect.any(Number) } });
  await expect(page.locator('.toast .msg')).toHaveText('1 paper now from Globex Water');
});

test('a kind is said by its own name, never made plural', async ({ page }) => {
  await open(page);
  const title = (await cards(page).first().locator('.l-card-title').textContent()).trim();
  const give = async (...nth) => {
    await pickCards(page, ...nth);
    await button(page, 'More').click();
    await item(page, 'Kind of paper…').click();
    await item(page, /^Bill\s*\d/).click();
  };
  await give(0);
  await expect(page.locator('.toast .msg')).toHaveText(`“${title}” is now “Bill”`);
  await button(page, 'Stop selecting').click();
  await give(0, 1, 2);
  await expect(page.locator('.toast .msg')).toHaveText('3 papers are now “Bill”');
});

test('a new sender is not offered beside the stored name written with another apostrophe', async ({ page }) => {
  await page.route('**/api/values/sender**', (route) => route.fulfill({ json: { values: [{ id: 1, name: 'O’Brien José', count: 1 }] } }));
  await open(page);
  await pickCards(page, 0);
  await button(page, 'More').click();
  await item(page, 'Who sent them…').click();
  const field = page.getByRole('searchbox', { name: 'Find or add a sender' });
  const asked = (q) => page.waitForResponse((r) => new URL(r.url()).searchParams.get('q') === q);
  let answer = asked("o'brien josé");
  await field.fill("o'brien josé");
  await answer;
  await expect(item(page, /O’Brien José/)).toBeVisible();
  await expect(item(page, /^Add “/)).toHaveCount(0);
  // An accent is part of the name, as the server has it.
  answer = asked("O'Brien Jose");
  await field.fill("O'Brien Jose");
  await answer;
  await expect(item(page, /^Add “/)).toBeVisible();
});

test('a new tag is typed and given', async ({ page }) => {
  await open(page);
  await pickCards(page, 0, 1);
  await button(page, 'Tag').click();
  await page.getByRole('searchbox', { name: 'Find or add a tag' }).fill('Keep');
  await item(page, 'Add “Keep”').click();
  await expect.poll(() => sent[0]).toMatchObject({ op: 'add_tag', value: { name: 'Keep' } });
  await expect(page.locator('.toast .msg')).toHaveText('Tagged 2 papers “Keep”');
});

// The people there are, found by the letters typed as the server finds them.
const people = (page) => page.route('**/api/values/person**', (route) => {
  const q = new URL(route.request().url()).searchParams.get('q').toLowerCase();
  return route.fulfill({ json: { values: [{ id: 1, name: 'Sam Example', count: 3 }, { id: 2, name: 'Alex Example', count: 5 }].filter((v) => v.name.toLowerCase().includes(q)) } });
});

test('For finds a person by the letters typed', async ({ page }) => {
  await people(page);
  await open(page);
  await pickCards(page, 0);
  await button(page, 'For').click();
  await expect(item(page, 'Alex Example')).toBeVisible();
  await menu(page).getByRole('searchbox', { name: 'Find or add a person' }).fill('sam');
  await expect(item(page, 'Alex Example')).toHaveCount(0);
  await item(page, 'Sam Example').click();
  await expect.poll(() => sent).toMatchObject([{ op: 'add_people', value: { id: 1 } }]);
});

test('where the papers have it already, that is what is said', async ({ page }) => {
  await people(page);
  await page.route('**/api/bulk', (route) => route.fulfill({ json: { batch: '', count: 0 } }));
  await open(page);
  const title = (await cards(page).first().locator('.l-card-title').textContent()).trim();
  const said = page.locator('.toast .msg');
  await pickCards(page, 0);
  await button(page, 'For').click();
  await item(page, 'Sam Example').click();
  await expect(said).toHaveText(`“${title}” is already for Sam Example`);
  await cards(page).nth(1).click();
  await button(page, 'More').click();
  await item(page, 'Who sent them…').click();
  await item(page, /^Globex Water/).click();
  await expect(said).toHaveText('2 papers are already from Globex Water');
});

test('Move takes a folder, and is not offered with only one', async ({ page }) => {
  await open(page);
  await pickCards(page, 0);
  await button(page, 'Move').click();
  const folder = page.getByRole('menuitem').first();
  const name = (await folder.textContent()).trim();
  await folder.click();
  await expect.poll(() => sent[0]).toMatchObject({ op: 'set_collection', value: { id: expect.any(Number) } });
  await expect(page.locator('.toast .msg')).toHaveText(`Moved 1 paper to ${name}`);

  await page.route('**/api/me', async (route) => {
    const json = await (await route.fetch()).json();
    await route.fulfill({ json: { ...json, collections: json.collections.slice(0, 1) } });
  });
  await page.reload();
  await expect(cards(page).first()).toBeVisible();
  await pickCards(page, 0);
  await expect(button(page, 'Tag')).toBeVisible();
  await expect(button(page, 'Move')).toHaveCount(0);
});

test('a finger held picks, and the press that follows does not open', async ({ page, hasTouch }) => {
  test.skip(!hasTouch, 'a finger is a touch screen’s');
  await open(page);
  const card = cards(page).first();
  await card.dispatchEvent('pointerdown', { pointerType: 'touch', bubbles: true });
  await expect(bar(page)).toContainText('1 picked');
  await card.dispatchEvent('pointerup', { pointerType: 'touch', bubbles: true });
  await card.dispatchEvent('click', { bubbles: true, cancelable: true });
  await expect(bar(page)).toContainText('1 picked');
  await expect(page).not.toHaveURL(/paper=/);
});

// How the bar is animated in the very turn that ends the picking.
const leaving = (page) => page.evaluate(() => {
  document.querySelector('.l-pick [aria-label="Stop selecting"]').click();
  const el = document.querySelector('.l-pick');
  return el && `${getComputedStyle(el).animationName}, ${el.inert ? 'inert' : 'live'}`;
});

for (const motion of ['no-preference', 'reduce']) {
  test(`an ended picking's bar goes out of reach at once, with motion ${motion}`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: motion });
    await open(page);
    await pickCards(page, 0);
    await expect(bar(page)).toBeVisible();
    if (motion === 'reduce') {
      expect(await leaving(page)).toMatch(/, inert$/);
      await expect(page.locator('.l-pick')).toBeHidden();
    } else expect(await leaving(page)).toBe('fade-out, inert');
    // Begun again at once: a new bar, which works.
    await pickCards(page, 0);
    await button(page, 'Stop selecting').click();
    await expect(page.locator('.l-pick')).toHaveCount(0);
  });
}

test.describe('view only', () => {
  test.use({ user: 'robin' });

  test('nothing is picked, and a press opens', async ({ page }) => {
    await open(page);
    await run(page, 'start');
    await expect(bar(page)).toHaveCount(0);
    await cards(page).first().click();
    await expect(page).toHaveURL(/paper=\d+/);
  });
});

test.describe('against the server itself', () => {
  test.use({ ownStandin: true });

  test('a pile is picked whole, stays picked over a reload, and goes to the folder asked for', async ({ page, standin }) => {
    const headers = { 'X-Archive': '1', Origin: standin.url };
    const three = (await (await page.request.get('/api/documents?limit=60')).json()).documents.slice(0, 3);
    for (const d of three) {
      const change = { title: 'Water bill', sender: { name: 'Globex Water' }, type: { name: 'Bill' }, seen: { title: d.title, sender: d.sender?.name ?? '', type: d.type?.name ?? '' } };
      const res = await page.request.patch(`/api/documents/${d.id}`, { headers, data: change });
      expect(res.ok(), await res.text()).toBe(true);
    }
    const { piles } = await (await page.request.get('/api/piles')).json();
    const pile = piles.find((p) => p.name === 'Water bill');
    const at = three[0].collection.id;
    const query = new URLSearchParams({ collection: at, pile: pile.key });
    const { ids } = await (await page.request.get(`/api/documents/ids?${query}`)).json();
    await page.goto(`/#/library?collection=${at}&view=piles`);
    await expect(page.locator('.l-open [data-key]').first()).toBeVisible();

    await run(page, 'pickPile', pile);
    await expect(bar(page)).toContainText(`${ids.length} picked`);
    await expect(page.locator(`.l-open [data-key="${pile.key}"]`)).toHaveClass(/\bpicked\b/);
    await expect(bar(page).getByText('not shown here')).toBeHidden();

    await page.evaluate(() => window.appModule('./library/data.js').then((m) => m.load()));
    await expect(button(page, 'Tag')).toHaveAttribute('aria-disabled', 'false');
    await expect(bar(page).getByText('not shown here')).toBeHidden();
    await rerun(page);
    await expect.poll(() => [...(sent[0]?.ids ?? [])].sort()).toEqual([...ids].sort());

    // Pressed again, it is put back.
    await run(page, 'pickPile', pile);
    await expect(bar(page)).toHaveCount(0);
  });

  test('a pile’s ids that did not come are asked for at the next refresh', async ({ page, standin, expectError }) => {
    const headers = { 'X-Archive': '1', Origin: standin.url };
    const three = (await (await page.request.get('/api/documents?limit=60')).json()).documents.slice(0, 3);
    for (const d of three) {
      const change = { title: 'Water bill', sender: { name: 'Globex Water' }, type: { name: 'Bill' }, seen: { title: d.title, sender: d.sender?.name ?? '', type: d.type?.name ?? '' } };
      const res = await page.request.patch(`/api/documents/${d.id}`, { headers, data: change });
      expect(res.ok(), await res.text()).toBe(true);
    }
    const pile = (await (await page.request.get('/api/piles')).json()).piles.find((p) => p.name === 'Water bill');
    await page.goto(`/#/library?collection=${three[0].collection.id}&view=piles`);
    await expect(page.locator('.l-open [data-key]').first()).toBeVisible();
    await run(page, 'pickPile', pile);
    await expect(button(page, 'Tag')).toHaveAttribute('aria-disabled', 'false');

    const lost = /\/api\/documents\/ids\?/;
    expectError(0, '/api/documents/ids');
    await page.route(lost, (route) => route.abort());
    const load = (options) => page.evaluate((o) => window.appModule('./library/data.js').then((m) => m.load(o)), options);
    await load();
    await expect(bar(page)).toContainText('not shown here');
    await expect(button(page, 'Tag')).toHaveAttribute('aria-disabled', 'true');
    await page.unroute(lost);
    await load({ quiet: true });
    await expect(button(page, 'Tag')).toHaveAttribute('aria-disabled', 'false');
    await expect(bar(page).getByText('not shown here')).toBeHidden();
  });

  test('a change whose answer is lost is said to be perhaps made, and the list asked again', async ({ page, expectError }) => {
    expectError(0, '/api/bulk');
    await page.unroute('**/api/bulk');
    await page.route('**/api/bulk', async (route) => {
      await route.fetch();
      await route.abort();
    });
    await open(page);
    await pickCards(page, 0);
    const id = await idOf(cards(page).first());
    await button(page, 'Trash').click();
    await expect(page.locator('.toast').filter({ hasText: 'it may or may not have been saved' })).toBeVisible();
    await expect(page.locator(`.l-open .l-card[data-id="${id}"]`)).toHaveCount(0);
  });

  test('papers put in the Trash and brought back lie where they were', async ({ page }) => {
    await page.unroute('**/api/bulk');
    await open(page);
    await expect(cards(page).nth(5)).toBeVisible();
    const first = async () => (await cards(page).evaluateAll((all) => all.map((el) => el.dataset.id))).slice(0, 6);
    const before = await first();
    await pickCards(page, 1, 2, 3);
    await button(page, 'Trash').click();
    await expect(cards(page).nth(1)).toHaveAttribute('data-id', before[4]);
    await page.getByRole('button', { name: 'Undo' }).click();
    await expect.poll(first).toEqual(before);
  });

  test('a sender or kind can be taken off several papers at once, and Undo gives them back', async ({ page }) => {
    await page.unroute('**/api/bulk');
    const read = async () => (await (await page.request.get('/api/documents?limit=60')).json()).documents;
    const two = (await read()).filter((d) => d.sender && d.type).slice(0, 2);
    expect(two).toHaveLength(2);
    const held = async (kind) => (await read()).filter((d) => two.some((t) => t.id === d.id)).map((d) => d[kind]?.name ?? null);
    await open(page);
    await run(page, 'start');
    for (const d of two) await page.locator(`.l-open .l-card[data-id="${d.id}"]`).click();
    for (const [kind, name, line] of [['sender', 'No sender', 'Who sent them…'], ['type', 'No kind', 'Kind of paper…']]) {
      const before = await held(kind);
      await button(page, 'More').click();
      await item(page, line).click();
      await item(page, name).click();
      await expect.poll(() => held(kind)).toEqual([null, null]);
      await page.locator('.toast', { hasText: `${kind === 'sender' ? 'Sender' : 'Kind'} taken off 2 papers` }).getByRole('button', { name: 'Undo' }).click();
      await expect.poll(() => held(kind)).toEqual(before);
    }
  });

  test('a person is added to and taken off several papers, keeping anyone else they name', async ({ page, standin }) => {
    await page.unroute('**/api/bulk');
    const read = async () => (await (await page.request.get('/api/documents?limit=60')).json()).documents;
    const two = (await read()).slice(0, 2);
    const headers = { 'X-Archive': '1', Origin: standin.url };
    // One of the two already names somebody; the other names nobody.
    for (const [d, people] of [[two[0], [{ name: 'Alex Example' }]], [two[1], []]]) {
      expect((await page.request.patch(`/api/documents/${d.id}`, { headers, data: { people, seen: { people: d.people.map((p) => p.name) } } })).status()).toBe(200);
    }
    const names = async () => {
      const all = await read();
      return two.map((t) => all.find((d) => d.id === t.id).people.map((p) => p.name).sort().join(', '));
    };
    await open(page);
    await run(page, 'start');
    for (const d of two) await page.locator(`.l-open .l-card[data-id="${d.id}"]`).click();

    await button(page, 'For').click();
    await page.getByRole('searchbox', { name: 'Find or add a person' }).fill('Sam Example');
    await item(page, 'Add “Sam Example”').click();
    await expect.poll(names).toEqual(['Alex Example, Sam Example', 'Sam Example']);
    await expect(page.locator('.toast .msg')).toHaveText('2 papers now also for Sam Example');

    await button(page, 'More').click();
    await item(page, 'Remove a person…').click();
    await item(page, /^Sam Example/).click();
    await expect.poll(names).toEqual(['Alex Example', '']);
    await page.locator('.toast', { hasText: 'Sam Example taken off 2 papers' }).getByRole('button', { name: 'Undo' }).click();
    await expect.poll(names).toEqual(['Alex Example, Sam Example', 'Sam Example']);
  });
});

test.describe('with the whole page in', () => {
  test('Select in the bar, a tick and Done pick and end', async ({ page, isMobile }) => {
    test.skip(isMobile, 'a phone has its Select in the head of what is open, not in the bar');
    await open(page);
    await page.getByRole('button', { name: 'Select', exact: true }).click();
    await cards(page).first().getByRole('checkbox').click();
    await expect(cards(page).first().getByRole('checkbox')).toHaveAttribute('aria-checked', 'true');
    await expect(bar(page)).toContainText('1 picked');
    await page.getByRole('button', { name: 'Done', exact: true }).click();
    await expect(bar(page)).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeFocused();
  });

  test('picks stay while their papers leave the page', async ({ page }) => {
    await open(page);
    await run(page, 'start');
    await cards(page).first().click();
    const id = await idOf(cards(page).first());
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
    await page.evaluate(() => scrollTo(0, 0));
    await expect(page.locator(`.l-card[data-id="${id}"]`)).toHaveClass(/\bpicked\b/);
    await expect(bar(page)).toContainText('1 picked');
  });
});

test('a phone reaches the search while picking, and the picks stay', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wider screen keeps the search on show');
  await page.setViewportSize({ width: 360, height: 740 });
  await open(page);
  await pickCards(page, 0);
  const field = page.getByRole('combobox', { name: 'Search' });
  const search = async () => {
    await button(page, 'More').click();
    await expect(menu(page).getByRole('menuitem').first()).toHaveText('Search');
    await item(page, 'Search').click();
    await expect(field).toBeFocused();
    await expect(bar(page)).toBeHidden();
  };
  await search();
  // Words that find none of the picked papers, so that no action has anything to act on.
  await field.fill('zzzqqq');
  await expect(page).toHaveURL(/q=zzzqqq/);
  // Emptied for other words, it stays off the desk, where nothing is picked.
  await field.fill('');
  await field.press('Escape');
  await expect(bar(page)).toContainText('1 picked');
  await expect(bar(page)).toContainText('1 not shown here');
  await search();
  await page.getByRole('search').getByRole('button', { name: 'Clear search' }).click();
  await expect(field).toHaveValue('');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(bar(page)).toContainText('1 picked');
  await expect(field).toBeHidden();
});

test('a paper pressed among what a phone’s search found is picked too', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wider screen keeps the search on show');
  await open(page);
  await pickCards(page, 0);
  await button(page, 'More').click();
  await item(page, 'Search').click();
  await cards(page).nth(1).tap();
  await expect(bar(page)).toContainText('2 picked');
});

test.describe('by keyboard, against the server itself', () => {
  test.use({ ownStandin: true });
  test.skip(({ isMobile }) => isMobile, 'keys are a keyboard’s');

  test('a paper put in the Trash hands the keyboard to the one in its place, the one before, then the heading', async ({ page, standin }) => {
    await page.unroute('**/api/bulk');
    const headers = { 'X-Archive': '1', Origin: standin.url };
    for (const d of (await (await page.request.get('/api/documents?limit=60')).json()).documents.slice(0, 3)) {
      const change = { sender: { name: 'Initrode Post' }, seen: { sender: d.sender?.name ?? '' } };
      const res = await page.request.patch(`/api/documents/${d.id}`, { headers, data: change });
      expect(res.ok(), await res.text()).toBe(true);
    }
    const { sender } = await (await page.request.get('/api/facets')).json();
    await open(page, `/#/library?sort=newest&sender=${sender.find((s) => s.name === 'Initrode Post').value}`);
    await expect(cards(page)).toHaveCount(3);
    const [a, b, c] = await cards(page).evaluateAll((all) => all.map((el) => el.dataset.id));
    const card = (id) => page.locator(`.l-open .l-card[data-id="${id}"]`);
    const trash = async (id) => {
      await card(id).focus();
      await page.keyboard.press('x');
      await button(page, 'Trash').focus();
      await page.keyboard.press('Enter');
      await expect(card(id)).toHaveCount(0);
    };
    await trash(b);
    await expect(card(c)).toBeFocused();
    await trash(c);
    await expect(card(a)).toBeFocused();
    await trash(a);
    const heading = page.locator('.l-open h1');
    await expect(heading).toBeFocused();
    await page.keyboard.press('Control+z');
    await expect(card(a)).toBeVisible();
    await expect(heading).toBeFocused();
    // Undone by its button, which goes with the press.
    await trash(a);
    await page.getByRole('button', { name: 'Undo' }).focus();
    await page.keyboard.press('Enter');
    await expect(card(a)).toBeFocused();
  });
});

for (const [what, paged] of [['what is loaded', false], ['more than is loaded', true]]) {
  test(`All takes what comes close in meaning too, over ${what}`, async ({ page }) => {
    const all = (await (await page.request.get('/api/documents?limit=60')).json()).documents;
    const hits = await (await page.request.get('/api/documents?q=water&limit=60')).json();
    const near = all.filter((d) => !hits.documents.some((h) => h.id === d.id)).slice(0, 2);
    await page.route(/\/api\/search\/read/, (route) => route.fulfill({ json: { ask: 'water' } }));
    await page.route(/\/api\/search\/close/, (route) => route.fulfill({ json: { state: 'ok', documents: near.map((d) => ({ ...d, match: { quote: 'a passage', page: 1 } })) } }));
    if (paged) await moreToLoad(page, hits.total);
    await open(page, '/#/library?q=water');
    await expect(page.locator('.l-find-under .l-card')).toHaveCount(2);
    await run(page, 'start');
    const count = hits.total + 2;
    // A phone has it first under the dots.
    if (page.viewportSize().width >= 700) await button(page, `All ${count}`).click();
    else {
      await cards(page).first().click();
      await button(page, 'More').click();
      await item(page, `Pick all ${count}`).click();
    }
    await expect(bar(page).locator('.l-pick-count')).toHaveText(`${count} picked`);
    await rerun(page);
    await expect.poll(() => sent[0]?.ids.length).toBe(count);
  });
}

test.describe('Enter before the list has caught up with what was typed', () => {
  const TAGS = [{ id: 1, name: 'Taxes', count: 9 }, { id: 2, name: 'Car insurance', count: 5 }, { id: 3, name: 'Car', count: 1 }, { id: 4, name: 'Van insurance', count: 2 }];

  // The tag list, holding the answer for `slow` until it is let go; a status fails the answer instead.
  const tags = async (page, slow, { status = 200, once = false } = {}) => {
    let holding = true;
    let release;
    const held = new Promise((r) => { release = r; });
    await page.route('**/api/values/tag**', async (route) => {
      const q = new URL(route.request().url()).searchParams.get('q');
      const late = q === slow && holding;
      if (late) {
        holding = !once;
        await held;
      }
      if (late && status !== 200) return route.fulfill({ status, json: { error: 'The list did not come' } });
      return route.fulfill({ json: { values: TAGS.filter((t) => t.name.toLowerCase().includes(q.toLowerCase())) } });
    });
    // Answered, and everything that waited for the answer has run.
    return async () => {
      const answered = page.waitForResponse((r) => new URL(r.url()).searchParams.get('q') === slow);
      release();
      await (await answered).finished();
      await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
    };
  };
  const tagField = async (page) => {
    await open(page);
    await pickCards(page, 0);
    await button(page, 'Tag').click();
    await expect(item(page, 'Taxes')).toBeVisible();
    return page.getByRole('searchbox', { name: 'Find or add a tag' });
  };

  test('the name typed is given, once however often Enter is pressed', async ({ page }) => {
    const answer = await tags(page, 'Zebra');
    const field = await tagField(page);
    await field.fill('Zebra');
    await field.press('Enter');
    await field.press('Enter');
    await answer();
    await expect.poll(() => sent).toMatchObject([{ op: 'add_tag', value: { name: 'Zebra' } }]);
  });

  test('a tag that only holds the typed name waits for a second Enter, not a held one', async ({ page }) => {
    const answer = await tags(page, 'Van');
    const field = await tagField(page);
    await field.fill('Van');
    await page.keyboard.down('Enter');
    await answer();
    await expect(item(page, /^Van insurance/)).toBeFocused();
    // Down again without coming up is a key held.
    await page.keyboard.down('Enter');
    await page.keyboard.up('Enter');
    expect(sent).toEqual([]);
    await page.keyboard.press('Enter');
    await expect.poll(() => sent).toMatchObject([{ op: 'add_tag', value: { id: 4 } }]);
  });

  test('typing on after that goes into the field', async ({ page }) => {
    const answer = await tags(page, 'Van');
    const field = await tagField(page);
    await field.fill('Van');
    await field.press('Enter');
    await answer();
    await expect(item(page, /^Van insurance/)).toBeFocused();
    await page.keyboard.type(' hire');
    await expect(field).toHaveValue('Van hire');
    expect(sent).toEqual([]);
  });

  // With the list already up for what was typed, a row that only holds it is not taken for it: the new name is on offer.
  test('a listed row that merely holds the typed name gets the keyboard, and a second Enter takes it', async ({ page }) => {
    await tags(page);
    const field = await tagField(page);
    await field.fill('Van');
    await expect(item(page, /^Add “Van”/)).toBeVisible();
    await field.press('Enter');
    await expect(item(page, /^Van insurance/)).toBeFocused();
    expect(sent).toEqual([]);
    await page.keyboard.press('Enter');
    await expect.poll(() => sent).toMatchObject([{ op: 'add_tag', value: { id: 4 } }]);
  });

  test('a listed tag of exactly the typed name, or the adding of it where that is all there is, is taken at once', async ({ page }) => {
    await tags(page);
    let field = await tagField(page);
    await field.fill('Car');
    await expect(item(page, 'Taxes')).toHaveCount(0);
    await field.press('Enter');
    await expect.poll(() => sent).toMatchObject([{ op: 'add_tag', value: { id: 3 } }]);
    // The first menu's field stays in the page a moment while it fades: the new one is found within the new menu.
    await button(page, 'Tag').click();
    field = menu(page).getByRole('searchbox', { name: 'Find or add a tag' });
    await field.fill('Yak');
    await expect(item(page, 'Add “Yak”')).toBeVisible();
    await field.press('Enter');
    await expect.poll(() => sent.at(-1)).toMatchObject({ op: 'add_tag', value: { name: 'Yak' } });
  });

  test('a tag of exactly the typed name is taken before a commoner one that holds it', async ({ page }) => {
    const answer = await tags(page, 'car');
    const field = await tagField(page);
    await field.fill('car');
    await field.press('Enter');
    await answer();
    await expect.poll(() => sent).toMatchObject([{ op: 'add_tag', value: { id: 3 } }]);
  });

  test('nothing is chosen where the field has changed since, even back again', async ({ page }) => {
    const answer = await tags(page, 'Zebra', { once: true });
    const field = await tagField(page);
    await field.fill('Zebra');
    await field.press('Enter');
    await field.fill('Yak');
    await expect(item(page, 'Add “Yak”')).toBeVisible();
    await field.fill('Zebra');
    await expect(item(page, 'Add “Zebra”')).toBeVisible();
    await answer();
    expect(sent).toEqual([]);
  });

  test('nothing is chosen once the menu has closed', async ({ page }) => {
    const answer = await tags(page, 'Zebra');
    const field = await tagField(page);
    await field.fill('Zebra');
    await field.press('Enter');
    await page.locator('.menu-layer').click({ position: { x: 5, y: 5 } });
    await answer();
    expect(sent).toEqual([]);
  });

  test('a list that does not come is said, and nothing is chosen', async ({ page, expectError }) => {
    expectError(500, '/api/values/tag');
    const answer = await tags(page, 'Zebra', { status: 500 });
    const field = await tagField(page);
    await field.fill('Zebra');
    await field.press('Enter');
    await answer();
    await expect(menu(page)).toContainText('The list did not come');
    expect(sent).toEqual([]);
  });

  test('a late failure of an earlier search leaves the list that came after it', async ({ page, expectError }) => {
    expectError(500, '/api/values/tag');
    const answer = await tags(page, 'Zebra', { status: 500 });
    const field = await tagField(page);
    const asked = page.waitForRequest((r) => new URL(r.url()).searchParams.get('q') === 'Zebra');
    await field.fill('Zebra');
    await asked;
    await field.fill('Yak');
    await expect(item(page, 'Add “Yak”')).toBeVisible();
    await answer();
    await expect(item(page, 'Add “Yak”')).toBeVisible();
  });

  test('taking off takes nothing that does not match what was typed', async ({ page }) => {
    const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
    const tagged = documents.find((d) => d.tags?.length);
    await open(page);
    await run(page, 'start');
    await page.locator(`.l-open .l-card[data-id="${tagged.id}"]`).click();
    await button(page, 'More').click();
    await item(page, 'Remove a tag…').click();
    await expect(item(page, tagged.tags[0].name)).toBeVisible();
    const field = menu(page).getByRole('searchbox');
    await field.fill('Zebra');
    await field.press('Enter');
    await expect(menu(page)).toContainText('Nothing matches.');
    expect(sent).toEqual([]);
  });

  test('taking off takes the one match left, where nothing else is offered', async ({ page }) => {
    await tags(page);
    // With a picked paper not loaded, every tag there is is offered.
    await page.route('**/library/pick.js', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, body: (await response.text()).replace('rows: field ? named(field, sendable()) : null', 'rows: null') });
    });
    await open(page);
    await pickCards(page, 0);
    await button(page, 'More').click();
    await item(page, 'Remove a tag…').click();
    const field = menu(page).getByRole('searchbox');
    await field.fill('Van');
    await expect(item(page, 'Taxes')).toHaveCount(0);
    await field.press('Enter');
    await expect.poll(() => sent).toMatchObject([{ op: 'remove_tag', value: { id: 4 } }]);
  });
});
