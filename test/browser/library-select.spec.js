const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, searchBox } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

let sent;
let rows;

test.beforeEach(async ({ page }) => {
  // The bulk call is answered here, so that the documents other tests read stay as they are.
  sent = [];
  await page.route('**/api/bulk', (route) => {
    const body = route.request().postDataJSON();
    sent.push(body);
    return route.fulfill({ json: { batch: 'b1', count: body.ids.length } });
  });
  rows = page.locator('#results .entry');
});

const open = async (page) => {
  await page.goto('/#/library');
  await expect(rows.first()).toBeVisible();
};
const idOf = async (row) => Number(await row.getAttribute('data-id'));
const bar = (page) => page.getByRole('toolbar', { name: 'Selection' });
const rerun = async (page) => {
  await bar(page).getByRole('button', { name: 'Read again' }).click();
  await page.getByRole('menuitem', { name: 'File again with AI' }).click();
};

// A page of three rows, so that there is more to load than the list holds, and a total of the test's choosing.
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

// A touch screen shows the tick boxes only once selecting.
const selectFirst = async (page, hasTouch) => {
  if (hasTouch) await page.getByRole('button', { name: 'Select', exact: true }).click();
};

test('a tick that the filters hide is said and not acted on', async ({ page, hasTouch }) => {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const bill = documents.find((d) => d.type?.name === 'Bill');
  const other = documents.find((d) => d.type && d.type.name !== 'Bill');
  await open(page);
  await selectFirst(page, hasTouch);
  for (const d of [bill, other]) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
  await page.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  if (page.viewportSize().width < 700) await expect(page.getByRole('button', { name: 'Filters, 1 on' })).toBeVisible();

  await expect(bar(page)).toContainText('2 selected');
  await expect(bar(page)).toContainText('1 hidden by filters');
  if (page.viewportSize().width >= 700) await expect(page.getByRole('searchbox', { name: 'Search' })).toBeVisible();
  await noSidewaysScroll(page);
  await rerun(page);
  await expect.poll(() => sent.map((b) => b.ids)).toEqual([[bill.id]]);
  // The selection outlives the action.
  await expect(bar(page)).toContainText('2 selected');

  await bar(page).getByRole('button', { name: 'Show', exact: true }).click();
  await expect(bar(page).getByRole('button', { name: 'Show', exact: true })).toBeHidden();
});

test('Shift ticks a range and the focus stays on the tick', async ({ page }) => {
  await open(page);
  const tick = (n) => rows.nth(n).getByRole('checkbox');
  await tick(1).focus();
  await page.keyboard.press('Space');
  await expect(tick(1)).toBeFocused();
  await tick(3).click({ modifiers: ['Shift'] });
  await expect(bar(page)).toContainText('3 selected');
  await expect(rows.locator('[aria-checked="true"]')).toHaveCount(3);
});

// Whether a press in the middle of el would reach it, once nothing on screen is moving.
const onTop = (el) => el.evaluate(async (node) => {
  await Promise.all([...document.querySelectorAll('.drop, .toast')].flatMap((n) => n.getAnimations()).map((a) => a.finished.catch(() => {})));
  const r = node.getBoundingClientRect();
  return node.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
});

test('a menu opens above a message, not under it', async ({ page, hasTouch }) => {
  await open(page);
  await selectFirst(page, hasTouch);
  await rows.first().getByRole('checkbox').click();
  await page.evaluate(async () => (await window.appModule('toast.js')).toast('12 documents moved to the Household collection', { undo: () => {} }));
  for (const size of [{ width: 844, height: 390 }, { width: 1440, height: 900 }]) {
    await page.setViewportSize(size);
    await bar(page).getByRole('button', { name: 'Details' }).click();
    for (const item of await page.getByRole('menuitem').all()) expect(await onTop(item), `${await item.textContent()} at ${size.width}`).toBe(true);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('menu')).toHaveCount(0);
  }
});

test('nothing is set until a value is chosen', async ({ page, hasTouch }) => {
  await open(page);
  await selectFirst(page, hasTouch);
  await rows.first().getByRole('checkbox').click();

  await bar(page).getByRole('button', { name: 'Details' }).click();
  await page.getByRole('menuitem', { name: 'Collection…' }).click();
  const sheet = page.getByRole('dialog');
  await expect(sheet.getByRole('button', { name: 'Set collection' })).toBeDisabled();
  await sheet.getByRole('button', { name: 'Cancel' }).click();

  await bar(page).getByRole('button', { name: 'Details' }).click();
  await page.getByRole('menuitem', { name: 'Sender…' }).click();
  await sheet.getByRole('searchbox').fill('globex');
  await sheet.getByRole('button', { name: /^Globex Water/ }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ op: 'set_sender', value: { id: expect.any(Number) } });
});

test('every match can be selected, not only the rows loaded', async ({ page, hasTouch }) => {
  await moreToLoad(page, 900);
  const far = Array.from({ length: 500 }, (_, i) => 10_000 + i);
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ json: { ids: far, total: 900 } }));
  await open(page);
  await selectFirst(page, hasTouch);
  await rows.first().getByRole('checkbox').click();
  await bar(page).getByRole('button', { name: '1 selected' }).click();
  await page.getByRole('menuitem', { name: 'Select first 500 of 900 matching' }).click();
  await expect(bar(page)).toContainText('500 selected');
  await expect(bar(page).getByText('not shown')).toBeHidden();
  await rerun(page);
  await expect.poll(() => sent[0]?.ids).toEqual(far);
});

test('a server that cannot list every match offers only what is shown', async ({ page, hasTouch, expectError }) => {
  expectError(404, '/api/documents/ids');
  await moreToLoad(page, 900);
  await page.route('**/api/documents/ids?*', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await open(page);
  await selectFirst(page, hasTouch);
  await rows.first().getByRole('checkbox').click();
  await bar(page).getByRole('button', { name: '1 selected' }).click();
  await expect(page.getByRole('menuitem', { name: /^Select all \d+ shown/ })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /matching/ })).toHaveCount(0);
});

test('the keyboard ticks the focused row, ends the selection and follows the grid', async ({ page }) => {
  await open(page);
  await rows.first().focus();
  await page.keyboard.press('j');
  await rows.nth(3).focus();
  await page.keyboard.press('x');
  await expect(rows.nth(3).getByRole('checkbox')).toBeChecked();
  await expect(bar(page)).toContainText('1 selected');
  await rows.nth(4).focus();
  await page.keyboard.press('Enter');
  await expect(bar(page)).toContainText('2 selected');
  await page.keyboard.press('Escape');
  await expect(bar(page)).toHaveCount(0);

  await page.getByRole('button', { name: 'Grid' }).click();
  const cards = page.locator('#results .cards .entry');
  await cards.first().focus();
  await page.keyboard.press('ArrowRight');
  await expect(cards.nth(1)).toBeFocused();
  const tops = await cards.evaluateAll((els) => els.map((el) => el.offsetTop));
  const columns = tops.filter((t) => t === tops[0]).length;
  await page.keyboard.press('ArrowDown');
  await expect(cards.nth(1 + columns)).toBeFocused();
});

test('the Search key of a touch keyboard shows the results and puts the keyboard away', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'with a mouse or trackpad Enter opens the best match');
  await open(page);
  const search = await searchBox(page);
  await search.fill('invoice');
  await search.press('Enter');
  // A phone puts the box itself away with the keyboard.
  await expect(page.locator('#q')).not.toBeFocused();
  await expect(page.locator('#results .match').first()).toBeVisible();
  await expect(page).toHaveURL(/#\/library\?q=invoice/);
});

test('Enter in the search box opens the best match', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a touch keyboard only shows the results');
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const wanted = documents.find((d) => d.sender?.name === 'Initech Insurance');
  const best = await (await page.request.get(`/api/documents?q=${encodeURIComponent(wanted.title)}`)).json();
  await open(page);
  const search = await searchBox(page);
  await search.fill(wanted.title);
  await search.press('Enter');
  await expect(page).toHaveURL(new RegExp(`#/doc/${best.documents[0].id}\\b`));
});

test('Enter in the search box asks for its results once', async ({ page, isMobile }) => {
  await open(page);
  const asked = [];
  page.on('request', (r) => { if (r.url().includes('/api/documents?') && r.url().includes('q=')) asked.push(r.url()); });
  const search = await searchBox(page);
  await search.fill('invoice');
  await search.press('Enter');
  if (isMobile) await expect(page.locator('#results .match').first()).toBeVisible();
  else await expect(page).toHaveURL(/#\/doc\//);
  expect(asked).toHaveLength(1);
});

test('the bar keeps its names and sends an action once while it works', async ({ page }) => {
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route('**/api/bulk', async (route) => {
    sent.push(route.request().postDataJSON());
    await held;
    await route.fulfill({ json: { batch: 'b1', count: 1 } });
  });
  await open(page);
  await expect(page.getByRole('button', { name: 'Select', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await rows.first().click();
  const id = await idOf(rows.first());
  for (const name of ['Tag', 'Details', 'Read again', 'Trash']) await expect(bar(page).getByRole('button', { name, exact: true })).toBeVisible();
  await noSidewaysScroll(page);
  const trash = bar(page).getByRole('button', { name: 'Trash' });
  await trash.click();
  await expect(trash).toHaveAttribute('aria-busy', 'true');
  await trash.click({ force: true });
  release();
  await expect(page.getByRole('button', { name: 'Undo' })).toBeVisible();
  expect(sent).toEqual([{ ids: [id], op: 'trash' }]);
});

test.describe('against the server itself', () => {
  test.use({ ownStandin: true });

  test('a sender or type can be taken off many documents at once, and Undo gives them back', async ({ page, hasTouch }) => {
    await page.unroute('**/api/bulk');
    const read = async () => (await (await page.request.get('/api/documents?limit=60')).json()).documents;
    const two = (await read()).filter((d) => d.sender && d.type).slice(0, 2);
    expect(two).toHaveLength(2);
    const held = async (kind) => (await read()).filter((d) => two.some((t) => t.id === d.id)).map((d) => d[kind]?.name ?? null);
    await open(page);
    await selectFirst(page, hasTouch);
    for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
    for (const [kind, label] of [['sender', 'Sender'], ['type', 'Type']]) {
      const before = await held(kind);
      await bar(page).getByRole('button', { name: 'Details' }).click();
      await page.getByRole('menuitem', { name: `${label}…` }).click();
      await page.getByRole('dialog').getByRole('button', { name: `No ${kind}`, exact: true }).click();
      await expect.poll(() => held(kind)).toEqual([null, null]);
      await page.locator('.toast', { hasText: `${label} cleared for 2 documents` }).getByRole('button', { name: 'Undo' }).click();
      await expect.poll(() => held(kind)).toEqual(before);
    }
  });

  test('a person is added to and taken off several documents, keeping anyone else they name', async ({ page, hasTouch, standin }) => {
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
    await selectFirst(page, hasTouch);
    for (const d of two) await page.getByRole('checkbox', { name: `Select ${d.title}`, exact: true }).click();
    const people = async (item) => {
      await bar(page).getByRole('button', { name: 'Details' }).click();
      await page.getByRole('menuitem', { name: item }).click();
    };
    const undo = (said) => page.locator('.toast', { hasText: said }).getByRole('button', { name: 'Undo' }).click();
    const dialog = page.getByRole('dialog');

    await people('Add person…');
    await dialog.getByRole('searchbox').fill('Sam Example');
    await dialog.getByRole('button', { name: 'New person “Sam Example”' }).click();
    await expect.poll(names).toEqual(['Alex Example, Sam Example', 'Sam Example']);

    // Either of the chosen people, and a document naming both comes once.
    const { values } = await (await page.request.get('/api/values/person')).json();
    const ids = ['Alex Example', 'Sam Example'].map((n) => values.find((v) => v.name === n).id);
    const found = async (...chosen) => (await (await page.request.get(`/api/documents?limit=60${chosen.map((id) => `&person=${id}`).join('')}`)).json()).documents.map((d) => d.id).sort();
    const both = two.map((d) => d.id).sort();
    expect(await found(ids[0])).toEqual([two[0].id]);
    expect(await found(ids[1])).toEqual(both);
    expect(await found(...ids)).toEqual(both);

    await people('Remove person…');
    await dialog.getByRole('button', { name: /^Sam Example/ }).click();
    await expect.poll(names).toEqual(['Alex Example', '']);
    await undo('Person “Sam Example” removed from 2 documents');
    await expect.poll(names).toEqual(['Alex Example, Sam Example', 'Sam Example']);
  });
});

// How the selection bar is animated in the very turn that ends the selection.
const leaving = (page) => page.evaluate(() => {
  document.querySelector('.selection [aria-label="End selection"]').click();
  const bar = document.querySelector('.selection');
  return bar && `${getComputedStyle(bar).animationName}, ${bar.inert ? 'inert' : 'live'}`;
});

for (const [motion, left] of [['no-preference', 'fade-out, inert'], ['reduce', 'none']]) {
  test(`an ended selection's bar goes out of reach at once, with motion ${motion}`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: motion });
    await page.goto('/#/library');
    const select = page.getByRole('button', { name: 'Select', exact: true });
    await select.click();
    const toolbar = page.getByRole('toolbar', { name: 'Selection' });
    await expect(toolbar).toBeVisible();
    if (motion === 'reduce') {
      expect(await leaving(page)).toMatch(/, inert$/);
      await expect(page.locator('.selection')).toBeHidden();
    } else expect(await leaving(page)).toBe(left);
    // Begun again at once: a new bar, which works.
    await select.click();
    await expect(toolbar).toBeVisible();
    await toolbar.getByRole('button', { name: 'End selection' }).click();
    await expect(page.locator('.selection')).toHaveCount(0);
  });
}

test('on a low screen the search bar steps aside while choosing, and the list stays where it was', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await open(page);
  await page.evaluate(() => scrollTo(0, 500));
  const search = page.getByRole('search');
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await expect(bar(page)).toBeVisible();
  await expect(search).toBeHidden();
  const at = await page.evaluate(() => scrollY);
  await page.keyboard.press('Escape');
  await expect(bar(page)).toHaveCount(0);
  await expect(search).toBeVisible();
  expect(await page.evaluate(() => scrollY)).toBe(at);
});

test('on a low screen the search can still be changed while choosing', async ({ page, hasTouch }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  const { documents } = await (await page.request.get('/api/documents?limit=1')).json();
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await rows.first().getByRole('checkbox').click();
  await bar(page).getByRole('button', { name: 'Search' }).click();
  const box = page.getByRole('searchbox', { name: 'Search' });
  await expect(box).toBeFocused();
  await expect(bar(page)).toBeHidden();
  await box.fill(documents[0].title);
  await expect(page.getByText('Best matches')).toBeVisible();
  // Its own buttons are pressed without the bar going from under them.
  await page.getByRole('button', { name: 'Clear search' }).click();
  await expect(page.getByText('Best matches')).toHaveCount(0);
  await expect(box).toBeFocused();
  // A sheet opened from the search gives the keyboard back to it.
  await page.getByRole('button', { name: /^Filters/ }).click();
  await expect(page.getByRole('dialog', { name: 'Filters' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(box).toBeFocused();
  // Escape empties the search, and once more goes back to the selection.
  await box.fill('water');
  await box.press('Escape');
  await expect(box).toHaveValue('');
  await expect(box).toBeFocused();
  await box.press('Escape');
  await expect(bar(page).getByRole('button', { name: '1 selected' })).toBeFocused();
  await expect(box).toBeHidden();
});

test('ticks made under Best match are still counted once the search is cleared', async ({ page, hasTouch }) => {
  const { documents } = await (await page.request.get('/api/documents?sort=title&limit=200')).json();
  // Three rows to a page, so that the ticked document is not among those the cleared list loads.
  await moreToLoad(page, documents.length);
  await open(page);
  await page.getByRole('button', { name: /^Sort: / }).click();
  await page.getByRole('menuitemradio', { name: 'Title A–Z' }).click();
  await (await searchBox(page)).fill(documents.at(-1).title);
  await expect(page.getByText('Best matches')).toBeVisible();
  await page.getByRole('button', { name: 'Sort: Title' }).click();
  await page.getByRole('menuitemradio', { name: 'Best match' }).click();
  await expect(page).toHaveURL(/sort=best/);
  await selectFirst(page, hasTouch);
  await rows.and(page.locator(`[data-id="${documents.at(-1).id}"]`)).getByRole('checkbox').click();
  const asked = page.waitForResponse(/\/api\/documents\/ids\?/);
  await page.getByRole('button', { name: 'Clear search' }).click();
  expect((await asked).status()).toBe(200);
});

test('a new sender is not offered beside the stored name written with another apostrophe', async ({ page, hasTouch }) => {
  await page.route('**/api/values/sender**', (route) => route.fulfill({ json: { values: [{ id: 1, name: 'O’Brien José', count: 1 }] } }));
  await open(page);
  await selectFirst(page, hasTouch);
  await rows.first().getByRole('checkbox').click();
  await bar(page).getByRole('button', { name: 'Details' }).click();
  await page.getByRole('menuitem', { name: 'Sender…' }).click();
  const finder = page.getByRole('dialog');
  const asked = (q) => page.waitForResponse((r) => new URL(r.url()).searchParams.get('q') === q);
  let answer = asked("o'brien josé");
  await finder.getByRole('searchbox').fill("o'brien josé");
  await answer;
  await expect(finder.getByRole('button', { name: /O’Brien José/ })).toBeVisible();
  await expect(finder.getByRole('button', { name: /New sender/ })).toHaveCount(0);
  // An accent is part of the name, as the server has it.
  answer = asked("O'Brien Jose");
  await finder.getByRole('searchbox').fill("O'Brien Jose");
  await answer;
  await expect(finder.getByRole('button', { name: /New sender/ })).toBeVisible();
});
