const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { openDetails, closeDetails, searchBox, openQuestion } = require('./support/helpers');

const seeded = async (page) => (await (await page.request.get('/api/documents?limit=60')).json()).documents;
const paged = async (page) => (await seeded(page)).find((d) => d.pages > 1 && !d.photo);
const bar = (page) => page.getByRole('toolbar', { name: 'Document' });

test('the keyboard stays with the tags through adding and removing them, and saving is said', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  const add = panel.getByRole('button', { name: 'Add tag' });
  for (const name of ['Garden', 'Roof']) {
    await add.press('Enter');
    await page.getByRole('combobox', { name: 'Find or add a tag' }).fill(name);
    await page.keyboard.press('Enter');
    await expect(page.getByRole('button', { name: `Remove tag ${name}` })).toBeVisible();
    await expect(add).toBeFocused();
  }
  // Said under the title, which stands behind the sheet of a narrow window.
  await expect(page.locator('#savepill')).toContainText('Saved');
  const chips = await page.locator('.tags-edit .x').evaluateAll((all) => all.map((x) => x.ariaLabel));
  const following = chips[chips.indexOf('Remove tag Garden') + 1];
  await page.getByRole('button', { name: 'Remove tag Garden' }).press('Enter');
  await expect(page.getByRole('button', { name: 'Remove tag Garden' })).toHaveCount(0);
  await expect(following ? page.getByRole('button', { name: following, exact: true }) : add).toBeFocused();
  await panel.getByRole('button', { name: 'History' }).press('Enter');
  await page.locator('.history').getByRole('button', { name: 'Undo' }).first().press('Enter');
  await expect(page.getByRole('button', { name: 'Remove tag Garden' })).toBeVisible();
  await expect(page.locator('.history button:focus, .history-h:focus')).toHaveCount(1);
});

test('Enter keeps the keyboard in the title, and a note left by Tab keeps it where it went', async ({ page, standin, browserName }) => {
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const title = page.getByRole('textbox', { name: 'Title' });
  await title.fill('Roof survey');
  await title.press('Enter');
  await expect.poll(async () => (await stored(page, id)).title).toBe('Roof survey');
  await expect(page.locator('#savepill')).toContainText('Saved');
  await expect(title).toBeFocused();
  await title.press('End');
  await title.pressSequentially(' draft');
  await title.press('Escape');
  await expect(title).toHaveValue('Roof survey');
  await expect(title).toBeFocused();

  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() === 'PATCH') await held;
    await route.continue();
  });
  const panel = await openDetails(page);
  const note = panel.getByRole('textbox', { name: 'Note' });
  await note.fill('In the blue folder');
  await note.press(browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab');
  const place = () => page.evaluate(() => [document.activeElement.nodeName, document.activeElement.closest('[data-key]')?.dataset.key]);
  const went = await place();
  await expect(panel.getByRole('link', { name: 'Download' })).toBeFocused();
  const entries = page.locator('.history .ev');
  const before = await entries.count();
  release();
  await expect(entries).toHaveCount(before + 1);
  expect(await place()).toEqual(went);
});

test('after the callout’s button has done its work the keyboard is on the page, not on nothing', async ({ page }) => {
  const { id } = (await seeded(page))[0];
  let doc;
  await page.route(`**/api/documents/${id}`, async (route) => {
    doc ||= { ...await (await route.fetch()).json(), status: 'needs', fix: 'date', date: '', reason: 'No date was found.' };
    if (route.request().method() === 'PATCH') doc = { ...doc, status: 'ready', date: route.request().postDataJSON().date };
    await route.fulfill({ json: doc });
  });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const callout = page.locator('.callout');
  await callout.getByLabel('Date of the document').fill('2026-02-03');
  await callout.getByRole('button', { name: 'Set date' }).press('Enter');
  await expect(callout).toHaveCount(0);
  await expect(page.locator('#page')).toBeFocused();
});

test('the keyboard goes with the notice to a phone’s line and back, as the window changes', async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 800 });
  const { id } = (await seeded(page))[0];
  await page.route(`**/api/documents/${id}`, async (route) => {
    const doc = await (await route.fetch()).json();
    await route.fulfill({ json: { ...doc, status: 'needs', fix: 'date', date: '', reason: 'No date was found.' } });
  });
  await page.goto(`/#/doc/${id}`);
  const inNotice = page.locator('.doc-top .callout button').first();
  await inNotice.focus();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.nav button.ask-line')).toBeFocused();
  await page.setViewportSize({ width: 900, height: 800 });
  await expect(inNotice).toBeFocused();
});

test('a turned page is said, to the last one',async ({ page }) => {
  const doc = await paged(page);
  await page.goto(`/#/doc/${doc.id}`);
  await expect(bar(page).getByRole('status')).toHaveText(`Page 1 of ${doc.pages}`);
  for (let n = 2; n <= doc.pages; n++) {
    await page.keyboard.press('ArrowRight');
    await expect(bar(page).getByRole('status')).toHaveText(`Page ${n} of ${doc.pages}`);
  }
});

test('printing a document of several pages says that only one is on the paper', async ({ page }) => {
  const doc = await paged(page);
  await page.goto(`/#/doc/${doc.id}`);
  await expect(page.getByRole('img', { name: `Page 1 of ${doc.pages}` })).toBeVisible();
  const note = page.getByText(`Only page 1 of ${doc.pages} is printed here. To print every page, download the original and print that.`);
  await page.evaluate(() => dispatchEvent(new Event('beforeprint')));
  await expect(note).toBeVisible();
  await page.evaluate(() => dispatchEvent(new Event('afterprint')));
  await expect(note).toHaveCount(0);
});

test('a paper in Activity is named by all its card shows, not by its title alone', async ({ page }) => {
  await page.goto('/#/activity/lately');
  const { lately } = await (await page.request.get('/api/activity')).json();
  const doc = lately.entries.map((e) => e.document).filter(Boolean).find((d) => d.title);
  const card = page.locator(`.of-lately .dk-doc[data-k="doc-${doc.id}"]`);
  await expect(card).toHaveAccessibleName(new RegExp(`${doc.title.replace(/[.*+?^()|[\]{}\\]/g, '\\$&')}\\s*\\d\\d:\\d\\d`));
});

test('the bar keeps the keyboard when an action of its menu changes what it holds', async ({ page }) => {
  const doc = await paged(page);
  let busy = false;
  await page.route(`**/api/documents/${doc.id}`, async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), ...busy && { status: 'processing', step: 'classify' } } });
  });
  await page.route(`**/api/documents/${doc.id}/rerun`, async (route) => {
    busy = true;
    const res = await page.request.get(`/api/documents/${doc.id}`);
    await route.fulfill({ json: { ...await res.json(), status: 'processing', step: 'classify' } });
  });
  await page.goto(`/#/doc/${doc.id}`);
  const more = (await openDetails(page)).getByRole('button', { name: 'More actions' });
  await more.press('Enter');
  await page.getByRole('menuitem', { name: 'File again with AI' }).press('Enter');
  await expect(bar(page).getByRole('status')).toHaveCount(0);
  await expect(more).toBeFocused();
});

for (const [who, says, links] of [['alex', 'No AI key is set yet. Set it up in Settings, AI.', 1], ['sam', 'No AI key is set yet. An admin needs to set it up.', 0]]) {
  test.describe(who, () => {
    test.use({ user: who });

    test(`a document waiting for an AI key tells ${who} what they can do about it`, async ({ page }) => {
      const { id } = (await seeded(page))[0];
      await page.route(`**/api/documents/${id}`, async (route) => {
        const doc = await (await route.fetch()).json();
        await route.fulfill({ json: { ...doc, status: 'needs', fix: 'retry', cause: 'no_key', reason: 'Set a model and its key in Settings' } });
      });
      await page.goto(`/#/doc/${id}`);
      await openQuestion(page);
      const callout = page.locator('.callout');
      await expect(callout).toContainText(says);
      await expect(callout.getByRole('link', { name: 'Settings, AI' })).toHaveCount(links);
    });
  });
}

const SIZES = [['a narrow window', { width: 390, height: 844 }], ['a wide window', { width: 1280, height: 800 }]];
const stored = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();

for (const [where, size] of SIZES) {
  test(`on ${where} what is discarded is never sent`, async ({ page, standin, expectError, browserName }) => {
    await page.setViewportSize(size);
    const { id } = await addDocument(page, standin);
    const before = await stored(page, id);
    const sent = [];
    let failing = true;
    await page.route(`**/api/documents/${id}`, (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      sent.push(route.request().postDataJSON());
      return failing ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback();
    });
    expectError(500, `/api/documents/${id}`);
    expectError(500, `/api/documents/${id}`);
    await page.goto(`/#/doc/${id}`);
    const panel = await openDetails(page);
    const leave = () => page.evaluate(() => document.activeElement.blur());
    const row = panel.getByRole('button', { name: /^Sender:/ });
    const sender = panel.getByRole('combobox', { name: 'Sender' });
    await row.click();
    await sender.fill('Nobody Ltd');
    await sender.press('Enter');
    await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
    const note = panel.getByRole('textbox', { name: 'Note' });
    await note.fill('Never this');
    await note.blur();
    await expect(panel.getByText('Not saved', { exact: true })).toHaveCount(2);
    failing = false;

    const discard = panel.getByRole('button', { name: 'Discard' });
    await row.click();
    await expect(sender).toHaveValue('Nobody Ltd');
    await discard.first().click();
    await leave();
    await note.click();
    await note.press('End');
    await note.pressSequentially(' at all');
    await discard.click();
    await expect(note).toHaveValue('');
    await leave();
    // Longer than the moment a box the keyboard has left takes to hand its value over.
    await page.waitForTimeout(500);
    expect(sent).toHaveLength(2);
    expect(await stored(page, id)).toMatchObject({ sender: before.sender, note: before.note ?? '' });

    // The headless WebKit ignores typing in a date field.
    if (browserName === 'webkit') return;
    await panel.getByRole('button', { name: /^Date:/ }).click();
    // Where there is no fine pointer the calendar opens by itself and takes the keys until it is closed.
    if (await page.evaluate(() => matchMedia('(pointer: coarse)').matches)) await page.keyboard.press('Escape');
    // A day taken out leaves half a date.
    await page.keyboard.press('Backspace');
    await leave();
    await expect(panel.getByText('Not saved: not a real date')).toBeVisible();
    await discard.click();
    await expect(panel.getByLabel('Date', { exact: true })).toHaveCount(0);
    await expect(panel.getByRole('button', { name: /^Date:/ })).toBeVisible();
    expect(sent).toHaveLength(2);
    expect(await stored(page, id)).toMatchObject({ date: before.date });
  });
}

test('in the sheet the keyboard goes to what takes the place of what was pressed', async ({ page, standin }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  const add = panel.getByRole('button', { name: 'Add tag' });
  await add.press('Enter');
  await panel.getByRole('combobox', { name: 'Find or add a tag' }).fill('Garden');
  await page.keyboard.press('Enter');
  await expect(panel.getByRole('button', { name: 'Remove tag Garden' })).toBeVisible();
  // The last chip, so that "Add tag" is what takes its place.
  const last = (await panel.locator('.tags-edit .x').evaluateAll((all) => all.map((x) => x.ariaLabel))).at(-1);
  await panel.getByRole('button', { name: last, exact: true }).press('Enter');
  await expect(panel.getByRole('button', { name: last, exact: true })).toHaveCount(0);
  await expect(add).toBeFocused();
  await panel.getByRole('button', { name: 'History' }).press('Enter');
  await panel.locator('.history').getByRole('button', { name: 'Undo' }).first().press('Enter');
  await expect(panel.getByRole('button', { name: last, exact: true })).toBeVisible();
  await expect(panel.locator('.history button:focus, .history-h:focus')).toHaveCount(1);
});

test('a date still being typed as the sheet closes is saved though the document is left at once', async ({ page, standin, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  await page.setViewportSize({ width: 390, height: 844 });
  const { id } = await addDocument(page, standin);
  const { date } = await stored(page, id);
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: /^Date:/ }).click();
  // One part of the date stepped down by hand.
  await page.keyboard.press('ArrowDown');
  const typed = await panel.getByLabel('Date', { exact: true }).inputValue();
  expect(typed).not.toBe(date);
  // Both in one turn: sooner than a box the keyboard has left hands its value over.
  await panel.getByRole('button', { name: 'Close', exact: true }).evaluate((el) => {
    el.click();
    location.hash = '#/library';
  });
  await expect(page).toHaveURL(/#\/library/);
  await expect.poll(async () => (await stored(page, id)).date).toBe(typed);
});

test('"/" opens the search from the page, but not from a box or over what is open', async ({ page }) => {
  const doc = await paged(page);
  await page.goto(`/#/doc/${doc.id}`);
  await expect(page.getByRole('img', { name: `Page 1 of ${doc.pages}` })).toBeVisible();
  const stays = async () => {
    await page.keyboard.press('/');
    await expect(page).toHaveURL(new RegExp(`#/doc/${doc.id}`));
  };
  await page.getByRole('textbox', { name: 'Title' }).focus();
  await stays();
  await page.getByRole('textbox', { name: 'Title' }).press('Escape');
  await page.evaluate(() => document.activeElement.blur());

  const panel = await openDetails(page);
  const sheet = page.getByRole('dialog', { name: 'Details' });
  if (await sheet.isVisible()) await stays();
  await panel.getByRole('button', { name: 'More actions' }).click();
  await expect(page.getByRole('menu')).toBeVisible();
  await stays();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menu')).toHaveCount(0);
  await closeDetails(page);

  await page.evaluate(async () => (await window.appModule('document/closeup.js')).openCloseup());
  const close = page.getByRole('dialog', { name: 'Close up' });
  await expect(close).toBeVisible();
  await stays();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);

  await page.keyboard.press('/');
  const box = page.getByRole('combobox', { name: 'Search' });
  await expect(page).toHaveURL(/#\/library/);
  await expect(box).toHaveCount(1);
  await expect(box).toBeFocused();
  await expect(box).toHaveValue('');
});

test('"/" with a change that was not saved asks before leaving', async ({ page, standin, expectError }) => {
  const { id } = await addDocument(page, standin);
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
    ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  expectError(500, `/api/documents/${id}`);
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  const note = panel.getByRole('textbox', { name: 'Note' });
  await note.fill('In the blue folder');
  await note.blur();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  await closeDetails(page);
  await page.keyboard.press('/');
  await expect(page.getByRole('dialog', { name: 'Leave without saving?' })).toBeVisible();
});

test('"/" after a search takes its words as a whole, so what is typed replaces them', async ({ page }) => {
  await page.goto('/#/library');
  const found = page.waitForResponse((r) => new URL(r.url()).searchParams.has('q'));
  await (await searchBox(page)).fill('records');
  await found;
  const box = page.getByRole('combobox', { name: 'Search' });
  // Out of the box, as someone who has gone on to look at what was found.
  await box.blur();
  await page.keyboard.press('/');
  await expect(box).toBeFocused();
  await expect(box).toHaveValue('records');
  await page.keyboard.type('rent');
  await expect(box).toHaveValue('rent');
});

test('"/" on the page of a document found by a search goes back to the finds with their words selected', async ({ page }) => {
  await page.goto('/#/library');
  const found = page.waitForResponse((r) => new URL(r.url()).searchParams.has('q'));
  await (await searchBox(page)).fill('records');
  await found;
  // A search left before its finds are up is not one to go back to.
  await expect(page.locator('.l-open .l-card').first()).toBeVisible();
  const [{ id }] = await seeded(page);
  await page.evaluate((to) => { location.hash = `#/doc/${to}`; }, id);
  await expect(bar(page)).toBeVisible();
  await page.keyboard.press('/');
  await expect(page).toHaveURL(/#\/library\?q=records/);
  const box = page.getByRole('combobox', { name: 'Search' });
  await expect(box).toBeFocused();
  await expect(box).toHaveValue('records');
  await page.keyboard.type('rent');
  await expect(box).toHaveValue('rent');
});
