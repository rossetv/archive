const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');
const { noSidewaysScroll, besidePaper, openDetails, closeDetails, saveSaid, openQuestion, pastMoment } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const saved = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();

async function open(page, standin) {
  const doc = await addDocument(page, standin);
  await page.goto(`/#/doc/${doc.id}`);
  return { ...doc, field: page.getByRole('textbox', { name: 'Title' }), note: page.getByRole('textbox', { name: 'Note' }) };
}

const leaveQuestion = (page) => page.getByRole('dialog', { name: 'Leave without saving?' });
async function keepEditing(page) {
  await leaveQuestion(page).getByRole('button', { name: 'Keep editing' }).click();
  await expect(leaveQuestion(page)).toHaveCount(0);
}

// Holds every request of one method back until release() is called.
async function hold(page, method, url) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(url, async (route) => {
    if (route.request().method() !== method) return route.fallback();
    await gate;
    await route.continue();
  });
  return release;
}

test('typing carries on while an earlier field is still being saved', async ({ page, standin }) => {
  const { id, field, note } = await open(page, standin);
  const release = await hold(page, 'PATCH', `**/api/documents/${id}`);
  await field.fill('A slow title');
  await field.press('Enter');
  await openDetails(page);
  await note.click();
  await page.keyboard.type('the quick ');
  release();
  await expect(page.locator('.history button', { hasText: 'Undo' }).first()).toBeAttached();
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  await page.keyboard.type('brown fox');
  await expect(note).toBeFocused();
  await expect(note).toHaveValue('the quick brown fox');
});

test('a failed save keeps the typed text, to retry or discard; Escape sends nothing', async ({ page, standin, expectError }) => {
  const { id, title, field, note } = await open(page, standin);
  let patches = 0;
  let broken = true;
  await page.route(`**/api/documents/${id}`, (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    patches++;
    return broken ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.continue();
  });
  await field.fill('Never sent');
  await field.press('Escape');
  await expect(field).toHaveValue(title);
  const panel = await openDetails(page);
  await note.click();
  expect(patches).toBe(0);

  expectError(500, `/api/documents/${id}`);
  await note.fill('Keep me');
  await note.blur();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  await expect(note).toHaveValue('Keep me');

  await page.evaluate(() => { location.hash = '#/library'; });
  await keepEditing(page);
  // The question took the sheet's place.
  await openDetails(page);
  await expect(note).toHaveValue('Keep me');

  broken = false;
  await panel.getByRole('button', { name: 'Retry' }).click();
  await expect(panel.getByText('Not saved', { exact: true })).toBeHidden();
  // The message goes as Retry is pressed, ahead of the save.
  await expect.poll(async () => (await saved(page, id)).note).toBe('Keep me');
});

test('a typed date is saved on Enter, and only with a full year', async ({ page, standin }) => {
  // A phone's calendar opens by itself and would take the keys.
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { id } = await open(page, standin);
  let patches = 0;
  page.on('request', (r) => { if (r.method() === 'PATCH') patches++; });
  await openDetails(page);
  const input = page.getByLabel('Date', { exact: true });
  const type = async (date) => {
    await page.getByRole('button', { name: /^Date:/ }).click();
    await input.dispatchEvent('keydown', { key: '2' });
    await input.fill(date);
  };
  await type('0002-04-01');
  await input.press('Enter');
  await expect(page.getByText('Not saved: type the full year')).toBeVisible();
  await page.getByRole('button', { name: 'Discard' }).click();

  await type('2021-04-01');
  expect(patches).toBe(0);
  await input.press('Enter');
  await expect(page.getByRole('button', { name: 'Date: 1 Apr 2021. Change' })).toBeVisible();
  await expect.poll(async () => (await saved(page, id)).date).toBe('2021-04-01');
  expect(patches).toBe(1);
});

test('a document waiting for its rules can be named into the collection it is in', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), waiting: true } });
  });
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await expect(page.getByText('Only people who see every collection')).toBeVisible();
  const { collection } = await saved(page, id);
  await page.getByRole('button', { name: /^Collection:/ }).click();
  const sent = page.waitForRequest((r) => r.method() === 'PATCH');
  await page.getByRole('combobox', { name: 'Collection' }).selectOption(String(collection.id));
  expect((await sent).postDataJSON()).toEqual({ collection: collection.id });
  await expect(page.getByText(`Filed in ${collection.name}`).first()).toBeVisible();
});

// Answers the document's GET with the given fields changed.
const shownAs = (page, id, fields) => page.route(`**/api/documents/${id}`, async (route) => {
  if (route.request().method() !== 'GET') return route.fallback();
  const response = await route.fetch();
  await route.fulfill({ response, json: { ...await response.json(), ...fields } });
});

test('a collection the reader may not see is named as such, not taken for the first', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await shownAs(page, id, { collection: { id: 0, name: 'another collection' } });
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: /^Collection:/ }).click();
  await expect(page.getByRole('combobox', { name: 'Collection' }).locator('option:checked')).toHaveText('another collection');
});

test('a document that needs a collection is kept in its own with one button', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const { collection } = await saved(page, id);
  await shownAs(page, id, { status: 'needs', fix: 'collection', reason: 'Choose a collection' });
  await page.goto(`/#/doc/${id}`);
  const sent = page.waitForRequest((r) => r.method() === 'PATCH');
  await openQuestion(page);
  const keep = page.getByRole('button', { name: `Keep in ${collection.name}` });
  await expect(keep).toBeVisible();
  // Past the moment in which a press on a question just shown is ignored.
  await pastMoment(page);
  await keep.click();
  expect((await sent).postDataJSON()).toEqual({ collection: collection.id });
});

test('a collection chosen where it is all that is asked is said, with an Undo', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const { collection } = await saved(page, id);
  await shownAs(page, id, { status: 'needs', fix: 'collection', reason: 'Choose a collection' });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const other = page.locator('.answers .chip').first();
  await expect(other).toBeVisible();
  await pastMoment(page);
  await other.click();
  await expect.poll(async () => (await saved(page, id)).collection.id).not.toBe(collection.id);
  await page.unrouteAll();
  await page.locator('.toast', { hasText: 'Filed as' }).getByRole('button', { name: 'Undo' }).click();
  await expect.poll(async () => (await saved(page, id)).collection.id).toBe(collection.id);
});

test('an Undo that puts the document out of reach goes back to the Library', async ({ page, standin }) => {
  const { field } = await open(page, standin);
  await field.fill('Renamed');
  await field.press('Enter');
  await page.route('**/api/history/*/undo', (route) => route.fulfill({ status: 204 }));
  await openDetails(page);
  await page.getByRole('button', { name: 'History' }).click();
  await page.getByRole('button', { name: 'Undo' }).first().click();
  await expect(page).toHaveURL(/#\/library$/);
  await expect(page.getByText('Undone', { exact: true }).first()).toBeVisible();
});

test('a very long tag stays inside the page and can be removed', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const name = 'x'.repeat(200);
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { add_tags: [{ name }] } });
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  const remove = page.getByRole('button', { name: `Remove tag ${name}` });
  await expect(remove).toBeAttached();
  await noSidewaysScroll(page);
  // Phones have no remove buttons.
  if (page.viewportSize().width >= 700) {
    await remove.click();
    await expect(remove).toHaveCount(0);
  }
});

test('coming back to the tab shows what changed meanwhile', async ({ page, standin }) => {
  const { id, field } = await open(page, standin);
  await expect(field).toBeVisible();
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { title: 'Changed elsewhere' } });
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect(field).toHaveValue('Changed elsewhere');
});

test('leaving while a re-read is on its way leaves the next screen alone', async ({ page, standin }) => {
  const { id } = await open(page, standin);
  const release = await hold(page, 'POST', `**/api/documents/${id}/rerun`);
  await openDetails(page);
  await page.getByRole('button', { name: 'More actions' }).click();
  await page.getByRole('menuitem', { name: 'Read the text again' }).click();
  await closeDetails(page);
  await page.locator('.along a[href="#/library"]').click();
  await expect(page.locator('#q')).toBeAttached();
  const reply = page.waitForResponse((r) => r.url().endsWith('/rerun'));
  release();
  await reply;
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveCount(0);
});

// What the server says of one that lies in the Trash.
const moved = () => ({ moved_by: 'Alex', moved_by_id: 1, by_claude: false, moved_at: new Date().toISOString(), goes_at: new Date(Date.now() + 30 * 86_400_000).toISOString() });

test('a document trashed while being filed says filing is paused and is not polled', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  let gets = 0;
  await page.route(`**/api/documents/${id}`, async (route) => {
    gets++;
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'processing', step: 3, in_trash: true, trash: moved() } });
  });
  await page.clock.install();
  await page.goto(`/#/doc/${id}`);
  // A phone has the whole notice at the top of the details.
  if (page.viewportSize().width < 700) await openDetails(page);
  await expect(page.getByText('Filing paused while in the Trash.')).toBeVisible();
  await page.clock.runFor(10_000);
  expect(gets).toBe(1);
});

test('Set date sends the date in the box, however often the panel was redrawn since it was first typed', async ({ page, standin }) => {
  test.skip(page.viewportSize().width < 700, 'a phone has the box in a modal sheet: the details are not opened over it');
  const { id } = await addDocument(page, standin);
  const doc = { ...await saved(page, id), status: 'needs', fix: 'date', date: '', reason: 'No date found' };
  let sent;
  await page.route(`**/api/documents/${id}`, (route) => {
    if (route.request().method() === 'PATCH') sent = route.request().postDataJSON();
    return route.fulfill({ json: doc });
  });
  await page.goto(`/#/doc/${id}`);
  const input = page.getByLabel('Date of the document');
  await input.fill('2021-04-01');
  await openDetails(page);
  await page.getByRole('button', { name: 'Add tag' }).click();
  await page.getByRole('combobox', { name: 'Find or add a tag' }).press('Escape');
  await closeDetails(page);
  await input.fill('2022-05-02');
  await page.getByRole('button', { name: 'Set date' }).click();
  await expect.poll(() => sent).toEqual({ date: '2022-05-02' });
});

test('the tag being typed keeps its suggestions when the panel is redrawn', async ({ page, standin, expectError }) => {
  const { id, note } = await open(page, standin);
  await page.route('**/api/values/tag*', (route) => route.fulfill({ json: { values: [{ id: 1, name: 'for-' + new URL(route.request().url()).searchParams.get('q') }] } }));
  let release;
  const slow = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    await slow;
    await route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  expectError(500, `/api/documents/${id}`);
  const panel = await openDetails(page);
  await note.fill('A note');
  await note.blur();
  const input = page.getByRole('combobox', { name: 'Find or add a tag' });
  await page.getByRole('button', { name: 'Add tag' }).click();
  await input.fill('mine');
  const options = page.locator('#values-tag [role=option]').first();
  await expect(options).toHaveText('for-mine');
  release();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  await expect(options).toHaveText('for-mine');
  await input.fill('min');
  await expect(options).toHaveText('for-min');
});

test('a second tag starts empty while the first is still being saved', async ({ page, standin }) => {
  const { id } = await open(page, standin);
  const release = await hold(page, 'PATCH', `**/api/documents/${id}`);
  const input = page.getByRole('combobox', { name: 'Find or add a tag' });
  await openDetails(page);
  await page.getByRole('button', { name: 'Add tag' }).click();
  await input.fill('first-tag');
  await input.press('Enter');
  await page.getByRole('button', { name: 'Add tag' }).click();
  await expect(input).toHaveValue('');
  release();
});

const named = async (page, id) => (await saved(page, id)).people.map((p) => p.name);
// The people the document names are set, so that a test knows who is there.
const namePeople = async (page, standin, id, ...names) => {
  const data = { people: names.map((name) => ({ name })), seen: { people: await named(page, id) } };
  const res = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data });
  expect(res.ok(), await res.text()).toBe(true);
};

test('a second person is added beside the first and stays, and is not named twice', async ({ page, standin }) => {
  const { id } = await open(page, standin);
  // Another document names Sam, who is offered here.
  await namePeople(page, standin, (await addDocument(page, standin)).id, 'Sam Example');
  await namePeople(page, standin, id, 'Alex Example');
  await page.reload();
  const panel = await openDetails(page);
  const add = panel.getByRole('button', { name: 'Add person' });
  const box = page.getByRole('combobox', { name: 'Find or add a person' });
  await add.click();
  await box.fill('Sam');
  await expect(page.getByRole('option', { name: 'Sam Example', exact: true })).toBeVisible();
  await box.fill('Sam Example');
  await box.press('Enter');
  await expect(panel.getByRole('button', { name: 'Remove person Sam Example' })).toBeVisible();
  await expect(await saveSaid(page, 'Saved')).toBeVisible();

  const sent = changes(page);
  await add.click();
  await box.fill('sam example');
  await box.press('Enter');
  await expect(add).toBeVisible();
  await handedOver(page);
  expect(sent).toEqual([]);

  await page.reload();
  await openDetails(page);
  await expect(page.getByRole('button', { name: /^Remove person / })).toHaveCount(2);
  expect(await named(page, id)).toEqual(['Alex Example', 'Sam Example']);
});

test('the question about leaving calls people being added and removed "people"', async ({ page, standin }) => {
  await page.clock.install();
  const { id } = await open(page, standin);
  await namePeople(page, standin, id, 'Sam Example');
  await page.reload();
  const release = await hold(page, 'PATCH', `**/api/documents/${id}`);
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: 'Remove person Sam Example' }).click();
  await panel.getByRole('button', { name: 'Add person' }).click();
  const box = page.getByRole('combobox', { name: 'Find or add a person' });
  await box.fill('Robin Sample');
  await box.press('Enter');
  await closeDetails(page);
  await page.locator('.along a[href="#/library"]').click();
  await page.clock.runFor(5000);
  await expect(leaveQuestion(page)).toContainText('Your changes to the people are still being saved.');
  release();
});

test('a person removed comes back with Undo, and the others stay', async ({ page, standin }) => {
  const { id } = await open(page, standin);
  await namePeople(page, standin, id, 'Alex Example', 'Sam Example');
  await page.reload();
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: 'Remove person Sam Example' }).click();
  await expect.poll(() => named(page, id)).toEqual(['Alex Example']);
  await panel.getByRole('button', { name: 'History' }).click();
  await panel.locator('.history').getByRole('button', { name: 'Undo' }).first().click();
  await expect(panel.getByRole('button', { name: 'Remove person Sam Example' })).toBeVisible();
  expect(await named(page, id)).toEqual(['Alex Example', 'Sam Example']);
});

test('a removal that was not saved is not said back as something typed once the document is gone', async ({ page, standin, expectError }) => {
  const { id } = await open(page, standin);
  await namePeople(page, standin, id, 'Alex Example');
  await page.reload();
  const panel = await openDetails(page);
  const remove = panel.getByRole('button', { name: 'Remove person Alex Example' });
  await expect(remove).toBeVisible();
  await page.route(`**/api/documents/${id}`, (route) => route.fulfill({ status: 404, json: { error: 'No such document' } }));
  // The removal is refused, and so is the reading that follows.
  expectError(404, `/api/documents/${id}`);
  expectError(404, `/api/documents/${id}`);
  await remove.click();
  await expect(page.getByRole('heading', { name: 'This document isn’t here' })).toBeVisible();
  await expect(page.getByText('What you typed')).toHaveCount(0);
});

test('a date and a tag left half way by a link are saved, not dropped', async ({ page, standin }) => {
  // A phone's calendar opens by itself and would take the keys.
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { id, title } = await open(page, standin);
  const library = page.locator('.along a[href="#/library"]');
  // A sheet covers the link: where there is one, the address changes under it, as by a message's link.
  const leave = () => (besidePaper(page) ? library.click() : page.evaluate(() => { location.hash = '#/library'; }));
  await openDetails(page);
  await page.getByRole('button', { name: /^Date:/ }).click();
  const input = page.getByLabel('Date', { exact: true });
  await input.dispatchEvent('keydown', { key: '2' });
  await input.fill('2021-04-01');
  await leave();
  await expect(page).toHaveURL(/#\/library/);
  await expect.poll(async () => (await saved(page, id)).date).toBe('2021-04-01');

  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(title);
  await openDetails(page);
  await page.getByRole('button', { name: 'Add tag' }).click();
  await page.getByRole('combobox', { name: 'Find or add a tag' }).fill('left-behind');
  await leave();
  await expect(page).toHaveURL(/#\/library/);
  await expect.poll(async () => (await saved(page, id)).tags.map((t) => t.name)).toContain('left-behind');
});

test('a press on the Library link held while the save it began lands still leaves', async ({ page, standin }) => {
  const { field } = await open(page, standin);
  // A sheet covers the link: only the title, above the paper, can be left half typed with the link at hand.
  if (besidePaper(page)) {
    await page.getByRole('button', { name: 'Add tag' }).click();
    await page.getByRole('combobox', { name: 'Find or add a tag' }).fill('held-press');
  } else await field.fill('Held press');
  // The icon is what a phone's link shows, and what the press lands on.
  await page.locator('.along a[href="#/library"] svg').hover();
  await page.mouse.down();
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  await page.mouse.up();
  await expect(page).toHaveURL(/#\/library/);
});

test('a date typed where one is asked for is saved on leaving without "Set date"', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await shownAs(page, id, { status: 'needs', fix: 'date', date: '', reason: 'No date found' });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  await page.getByLabel('Date of the document').fill('2021-04-01');
  const sent = page.waitForRequest((r) => r.method() === 'PATCH', { timeout: 5000 });
  // On a phone the box is in the sheet, which hands it over as it shuts, as the details' sheet does.
  if (page.viewportSize().width < 700) await page.getByRole('button', { name: 'Close', exact: true }).click();
  else await page.locator('.along a[href="#/library"]').click();
  expect((await sent).postDataJSON()).toEqual({ date: '2021-04-01' });
});

test('every tag that could not be saved or removed stays with its own Retry', async ({ page, standin, expectError }) => {
  const { id } = await open(page, standin);
  let release;
  const slow = new Promise((resolve) => { release = resolve; });
  let fail = 1;
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH' || !fail) return route.fallback();
    fail--;
    await slow;
    await route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  expectError(500, `/api/documents/${id}`);
  const input = page.getByRole('combobox', { name: 'Find or add a tag' });
  await openDetails(page);
  for (const name of ['alpha', 'beta']) {
    await page.getByRole('button', { name: 'Add tag' }).click();
    await input.fill(name);
    await input.press('Enter');
  }
  release();
  await expect.poll(async () => (await saved(page, id)).tags.map((t) => t.name)).toContain('beta');
  const failed = page.getByRole('alert').filter({ hasText: '“alpha” not saved' });
  await failed.getByRole('button', { name: 'Retry' }).click();
  await expect(failed).toHaveCount(0);
  await expect.poll(async () => (await saved(page, id)).tags.map((t) => t.name)).toEqual(expect.arrayContaining(['alpha', 'beta']));

  // Phones have no remove buttons.
  if (page.viewportSize().width < 700) return;
  fail = 1;
  expectError(500, `/api/documents/${id}`);
  await page.getByRole('button', { name: 'Remove tag alpha' }).click();
  await expect(page.getByRole('alert').filter({ hasText: '“alpha” not removed' })).toBeVisible();
  await page.evaluate(() => { location.hash = '#/library'; });
  await keepEditing(page);
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
});

// Whether a reload or closing the tab would be questioned.
const asks = (page) => page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));

test('a reload is questioned only while something typed or picked is not saved', async ({ page, standin, expectError }) => {
  const { id, field, note } = await open(page, standin);
  const panel = await openDetails(page);
  await expect(note).toBeVisible();
  expect(await asks(page)).toBe(false);
  // A note written by another program may end its lines as Windows does, which a box shows its own way.
  await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { note: 'one\r\ntwo' } });
  await page.reload();
  await openDetails(page);
  await expect(note).toHaveValue('one\ntwo');
  expect(await asks(page)).toBe(false);
  await note.fill('half a note');
  expect(await asks(page)).toBe(true);
  await note.blur();
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  expect(await asks(page)).toBe(false);

  await page.getByRole('button', { name: /^Sender:/ }).click();
  expect(await asks(page)).toBe(false);
  await page.getByRole('combobox', { name: 'Sender' }).fill('Someone new');
  expect(await asks(page)).toBe(true);
  await page.getByRole('combobox', { name: 'Sender' }).press('Escape');
  expect(await asks(page)).toBe(false);

  const release = await hold(page, 'PATCH', `**/api/documents/${id}`);
  await closeDetails(page);
  await field.fill('Slow to save');
  await field.press('Enter');
  expect(await asks(page)).toBe(true);
  release();
  await expect.poll(() => asks(page)).toBe(false);

  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
  expectError(500, `/api/documents/${id}`);
  await openDetails(page);
  await note.fill('Not to be');
  await note.blur();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  expect(await asks(page)).toBe(true);
  await panel.getByRole('button', { name: 'Discard' }).click();
  expect(await asks(page)).toBe(false);
});

test('a save that never answers neither traps the reader nor loses the text', async ({ page, standin, expectError }) => {
  await page.clock.install();
  // The browser's own time limit does not follow the test's clock.
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
  const { id, note } = await open(page, standin);
  let hang = true;
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH' && hang ? null : route.fallback()));
  expectError(0, `/api/documents/${id}`);
  const panel = await openDetails(page);
  await note.fill('Stuck');
  await note.blur();
  await expect(await saveSaid(page, 'Saving')).toBeVisible();

  await closeDetails(page);
  await page.locator('.along a[href="#/library"]').click();
  await page.clock.runFor(5000);
  await expect(leaveQuestion(page)).toContainText('still being saved');
  await leaveQuestion(page).getByRole('button', { name: 'Keep editing' }).click();
  await page.clock.runFor(1000);
  await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
  await openDetails(page);
  await expect(note).toHaveValue('Stuck');

  await page.clock.runFor(30_000);
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  hang = false;
  await panel.getByRole('button', { name: 'Retry' }).click();
  await expect.poll(async () => (await saved(page, id)).note).toBe('Stuck');
});

for (const [ends, status] of [['the save gets through', 200], ['the save fails', 500]]) {
  test(`the question about leaving follows the save when ${ends}`, async ({ page, standin, expectError }) => {
    await page.clock.install();
    const { id, note } = await open(page, standin);
    let release;
    const gate = new Promise((resolve) => { release = resolve; });
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      await gate;
      return status === 200 ? route.continue() : route.fulfill({ status, json: { error: 'Out of order' } });
    });
    if (status !== 200) expectError(status, `/api/documents/${id}`);
    await openDetails(page);
    await note.fill('Slow');
    await note.blur();
    await closeDetails(page);
    await page.locator('.along a[href="#/library"]').click();
    await page.clock.runFor(5000);
    await expect(leaveQuestion(page)).toContainText('still being saved');
    release();
    if (status === 200) {
      await expect(leaveQuestion(page)).toHaveCount(0);
      await expect(page).toHaveURL(/#\/library$/);
    } else {
      await expect(leaveQuestion(page)).toContainText('was not saved');
    }
  });
}

test('a long sender with nowhere to break stays inside the panel', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const patched = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { sender: { name: 'x'.repeat(200) } } });
  expect(patched.ok()).toBe(true);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toBeVisible();
  await noSidewaysScroll(page);
  const panel = await openDetails(page);
  const over = await panel.locator('.drow[data-key="sender"] .v').evaluate((el) => el.getBoundingClientRect().right - el.closest('.doc-side, .doc-sheet').getBoundingClientRect().right);
  expect(over).toBeLessThanOrEqual(0);
  // Beside the page the panel scrolls by itself, and must not do so sideways.
  if (page.viewportSize().width >= 1100) expect(await page.locator('.doc-side').evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
});

test('the scrolled panel stays put when the question comes back above it', async ({ page }) => {
  // Short enough for the panel to scroll on its own.
  await page.setViewportSize({ width: 1440, height: 600 });
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  const { id } = documents.find((d) => d.reason.includes('two different dates'));
  await page.goto(`/#/doc/${id}`);
  await page.getByRole('button', { name: 'Looks right' }).click();
  await expect(page.locator('.doc-side .callout')).toBeHidden();
  const panel = page.locator('.doc-side');
  const heading = panel.getByRole('heading', { name: /^History/ });
  await panel.getByRole('button', { name: 'History' }).click();
  await panel.evaluate((el) => { el.scrollTop = el.scrollHeight; });
  const undo = panel.getByRole('button', { name: 'Undo' }).first();
  await undo.scrollIntoViewIfNeeded();
  expect(await panel.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  const before = (await heading.boundingBox()).y;
  await undo.click();
  await expect(panel.locator('.callout')).toContainText('Needs a look.');
  await expect.poll(async () => Math.abs((await heading.boundingBox()).y - before)).toBeLessThan(2);
});

test('a date the server would refuse is said, kept and not offered to be sent again', async ({ page, standin }) => {
  // A phone's calendar opens by itself and would take the keys.
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { id } = await open(page, standin);
  let patches = 0;
  page.on('request', (r) => { if (r.method() === 'PATCH') patches++; });
  await openDetails(page);
  const input = page.getByLabel('Date', { exact: true });
  await page.getByRole('button', { name: /^Date:/ }).click();
  await input.dispatchEvent('keydown', { key: '1' });
  await input.fill('1776-07-04');
  await input.press('Enter');
  await expect(page.getByText('Not saved: use a date from 1900 to a year from now')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Date: 4 Jul 1776. Change' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Retry' })).toHaveCount(0);
  expect(await asks(page)).toBe(true);
  expect(patches).toBe(0);
});

// Keys for 31 February. The order of a date box's parts is the machine's, so a box of our own is asked first.
async function noSuchDay(page) {
  // As it opens, the page takes the keyboard, and with it the keys typed here.
  await expect(page.locator('.doc-title')).toBeVisible();
  await page.evaluate(() => {
    const box = Object.assign(document.createElement('input'), { type: 'date', id: 'probe' });
    document.body.append(box);
    box.focus();
  });
  await page.keyboard.type('02032026');
  const dayFirst = await page.evaluate(() => {
    const box = document.getElementById('probe');
    box.remove();
    return box.value === '2026-03-02';
  });
  return dayFirst ? '31022026' : '02312026';
}

test('a day that does not exist stays in its box, said and asked about until discarded', async ({ page, standin, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { id } = await open(page, standin);
  const before = (await saved(page, id)).date;
  let patches = 0;
  page.on('request', (r) => { if (r.method() === 'PATCH') patches++; });
  const keys = await noSuchDay(page);
  await openDetails(page);
  const input = page.getByLabel('Date', { exact: true });
  await page.getByRole('button', { name: /^Date:/ }).click();
  await page.keyboard.type(keys);
  await input.press('Enter');
  const problem = page.getByText('Not saved: not a real date');
  await expect(problem).toBeVisible();
  await input.blur();
  // Longer than the moment a box the keyboard has left takes to hand its value over.
  await pastMoment(page);
  expect(await input.evaluate((el) => el.validity.badInput)).toBe(true);
  expect(await asks(page)).toBe(true);
  await page.evaluate(() => { location.hash = '#/library'; });
  await keepEditing(page);
  await openDetails(page);
  await expect(problem).toBeVisible();
  await page.getByRole('button', { name: 'Discard' }).click();
  await expect(problem).toHaveCount(0);
  await expect(input).toHaveCount(0);
  expect(await asks(page)).toBe(false);
  expect(patches).toBe(0);
  expect((await saved(page, id)).date).toBe(before);
});

test('a day that does not exist is said at the box that asks for a date', async ({ page, standin, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  const { id } = await addDocument(page, standin);
  await shownAs(page, id, { status: 'needs', fix: 'date', date: '', reason: 'No date found' });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const input = page.getByLabel('Date of the document');
  await expect(input).toBeVisible();
  const keys = await noSuchDay(page);
  await input.focus();
  await page.keyboard.type(keys);
  await input.press('Enter');
  await expect(page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout').getByText('Not saved: not a real date')).toBeVisible();
  expect(await input.evaluate((el) => el.validity.badInput)).toBe(true);
});

// Every body sent to change a document, from now on.
function changes(page) {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PATCH') sent.push(r.postDataJSON()); });
  return sent;
}

const refuseChanges = (page, id) => page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));

// Long enough for a box the keyboard has left to have handed its value over.
const handedOver = pastMoment;

for (const [field, label, typedIn] of [['date', 'Date', '2021-04-01'], ['sender', 'Sender', 'Someone new'], ['type', 'Type', 'Some kind']]) {
  test(`discarding a ${field} that was not saved, with its box open again, sends nothing`, async ({ page, standin, expectError, hasTouch }) => {
    // A phone's calendar opens by itself and would take the keys.
    await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
    const { id } = await open(page, standin);
    const before = await saved(page, id);
    await refuseChanges(page, id);
    const sent = changes(page);
    const panel = await openDetails(page);
    const edit = page.locator(`.drow[data-key="${field}"] button.edit`);
    const box = page.locator(`.drow[data-key="${field}"] input`);
    const notSaved = panel.getByText('Not saved', { exact: true });
    const discard = page.getByRole('button', { name: 'Discard' });
    const ways = [
      () => (hasTouch ? discard.tap() : discard.click()),
      async () => { await discard.focus(); await discard.press('Enter'); },
    ];
    for (const discardIt of ways) {
      expectError(500, `/api/documents/${id}`);
      await edit.click();
      await box.dispatchEvent('keydown', { key: '2' });
      await box.fill(typedIn);
      await box.press('Enter');
      await expect(notSaved).toBeVisible();
      await edit.click();
      await expect(box, `${label} shows what was not saved`).toHaveValue(typedIn);
      sent.length = 0;
      await discardIt();
      await expect(notSaved).toHaveCount(0);
      await handedOver(page);
      expect(sent).toEqual([]);
    }
    await page.reload();
    await openDetails(page);
    await expect(edit).toBeVisible();
    expect((await saved(page, id))[field]).toEqual(before[field]);
  });
}

test('discarding a note that was not saved sends nothing typed since either', async ({ page, standin, expectError, hasTouch }) => {
  const { id, note } = await open(page, standin);
  await refuseChanges(page, id);
  const sent = changes(page);
  expectError(500, `/api/documents/${id}`);
  await openDetails(page);
  await note.fill('Not to be');
  await note.blur();
  const discard = page.getByRole('button', { name: 'Discard' });
  await expect(discard).toBeVisible();
  await note.press('End');
  await page.keyboard.type(' nor this');
  sent.length = 0;
  await (hasTouch ? discard.tap() : discard.click());
  await expect(discard).toHaveCount(0);
  await note.blur();
  await expect(note).toHaveValue('');
  expect(sent).toEqual([]);
});

test('discarding a day that does not exist sends nothing and keeps the saved date', async ({ page, standin, browserName, hasTouch }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { id } = await open(page, standin);
  const before = (await saved(page, id)).date;
  const sent = changes(page);
  const keys = await noSuchDay(page);
  await openDetails(page);
  await page.getByRole('button', { name: /^Date:/ }).click();
  await page.keyboard.type(keys);
  await page.getByLabel('Date', { exact: true }).press('Enter');
  const discard = page.getByRole('button', { name: 'Discard' });
  await (hasTouch ? discard.tap() : discard.click());
  await expect(discard).toHaveCount(0);
  await handedOver(page);
  expect(sent).toEqual([]);
  await page.reload();
  await openDetails(page);
  await expect(page.getByRole('button', { name: /^Date:/ })).toBeVisible();
  expect((await saved(page, id)).date).toBe(before);
});

test('a reload is not questioned after a save that finished with the cursor back in the box', async ({ page, standin }) => {
  const { id, field, note } = await open(page, standin);
  for (const box of [note, field]) {
    // The note is in the sheet where there is one, the title behind it.
    await (box === note ? openDetails : closeDetails)(page);
    const release = await hold(page, 'PATCH', `**/api/documents/${id}`);
    await box.fill('Saved under the cursor');
    await box.blur();
    await box.focus();
    release();
    await expect(await saveSaid(page, 'Saved')).toBeVisible();
    await expect(box).toBeFocused();
    expect(await asks(page)).toBe(false);
    await box.blur();
  }
});

test('"Set date" with the date already saved leaves nothing to ask about', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const { date } = await saved(page, id);
  await shownAs(page, id, { status: 'needs', fix: 'date', reason: 'Is this the date?' });
  await page.goto(`/#/doc/${id}`);
  const sent = changes(page);
  await openQuestion(page);
  await page.getByLabel('Date of the document').fill(date);
  await page.getByRole('button', { name: 'Set date' }).click();
  expect(await asks(page)).toBe(false);
  expect(sent).toEqual([]);
});

test('a year typed with two digits is this century\'s, as in the filters', async ({ page, standin }) => {
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { id } = await open(page, standin);
  await openDetails(page);
  const input = page.getByLabel('Date', { exact: true });
  await page.getByRole('button', { name: /^Date:/ }).click();
  await input.dispatchEvent('keydown', { key: '2' });
  await input.fill('0026-04-01');
  await input.press('Enter');
  await expect(page.getByRole('button', { name: 'Date: 1 Apr 2026. Change' })).toBeVisible();
  await expect.poll(async () => (await saved(page, id)).date).toBe('2026-04-01');

  await shownAs(page, id, { status: 'needs', fix: 'date', date: '', reason: 'No date found' });
  await page.reload();
  await openQuestion(page);
  await page.getByLabel('Date of the document').fill('0025-05-02');
  const sent = page.waitForRequest((r) => r.method() === 'PATCH', { timeout: 5000 });
  await page.getByRole('button', { name: 'Set date' }).click();
  expect((await sent).postDataJSON()).toEqual({ date: '2025-05-02' });
});

test('a year half typed is said and kept, never finished for the person', async ({ page, standin }) => {
  await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
  const { note } = await open(page, standin);
  const sent = changes(page);
  const input = page.getByLabel('Date', { exact: true });
  const problem = page.getByText('Not saved: type the full year');
  const discard = page.getByRole('button', { name: 'Discard' });
  const type = async (date) => {
    await openDetails(page);
    await page.getByRole('button', { name: /^Date:/ }).click();
    await input.dispatchEvent('keydown', { key: '2' });
    await input.fill(date);
  };
  // 2 and 20 are both on the way to 2026, and 19 to 1999.
  await type('0002-12-20');
  await note.click();
  await expect(problem).toBeVisible();
  await discard.click();
  for (const half of ['0019-12-20', '0020-12-20']) {
    await type(half);
    if (besidePaper(page)) await page.locator('.along a[href="#/library"]').click();
    else await page.evaluate(() => { location.hash = '#/library'; });
    await keepEditing(page);
    await openDetails(page);
    await expect(problem).toBeVisible();
    await discard.click();
  }
  expect(sent).toEqual([]);
});

test('opening the sender selects the old name, so that typing replaces it', async ({ page, standin }) => {
  const { id } = await open(page, standin);
  const sender = page.getByRole('combobox', { name: 'Sender' });
  await openDetails(page);
  for (const name of ['First Water', 'Second Gas']) {
    await page.locator('.drow[data-key="sender"] .edit').click();
    await sender.pressSequentially(name);
    await sender.press('Enter');
    await expect.poll(async () => (await saved(page, id)).sender?.name).toBe(name);
  }
});

test('a name typed with another apostrophe than the stored one is that name, even when the answer is lost', async ({ page, standin, expectError }) => {
  const { id } = await addDocument(page, standin);
  // Names no other test looks for: the server is shared.
  const other = await addDocument(page, standin);
  const change = async (doc, data) => (await page.request.patch(`/api/documents/${doc}`, { headers: headers(standin), data })).json();
  // Another document has both names, so that they are among those offered.
  await change(other.id, { sender: { name: 'O’Hara' }, add_tags: [{ name: 'Max’s' }] });
  await change(id, { sender: {} });
  await page.goto(`/#/doc/${id}`);
  // Each change is made, and its answer never arrives.
  const sent = [];
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    sent.push(route.request().postDataJSON());
    // Sent on by the test, the request loses the header by which the browser vouches for it.
    await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } });
    await route.abort();
  });
  const suggested = (kind, q) => page.waitForResponse((r) => r.url().includes(`/api/values/${kind}`) && new URL(r.url()).searchParams.get('q') === q);
  const type = async (kind, box, name) => {
    const answer = suggested(kind, name);
    await box.fill(name);
    await answer;
    await box.press('Enter');
  };

  expectError(0, `/api/documents/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: 'Sender: not set. Add' }).click();
  await type('sender', page.locator('[data-field="sender"]'), "O'Hara");
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].sender).toEqual({ name: "O'Hara" });
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);

  expectError(0, `/api/documents/${id}`);
  await page.getByRole('button', { name: 'Add tag' }).click();
  await type('tag', page.getByRole('combobox', { name: 'Find or add a tag' }), "Max's");
  await expect(page.getByRole('button', { name: 'Add tag' })).toBeVisible();
  await expect.poll(() => sent.length).toBe(2);
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);

  // The document has it already, so there is nothing to send.
  await page.getByRole('button', { name: 'Add tag' }).click();
  await type('tag', page.getByRole('combobox', { name: 'Find or add a tag' }), "max's");
  await expect(page.getByRole('button', { name: 'Add tag' })).toBeVisible();
  expect(sent).toHaveLength(2);
});

test('a switch between two names an apostrophe apart that never arrived is not called saved, nor when retried', async ({ page, standin, expectError }) => {
  const { id } = await addDocument(page, standin);
  // Only an older archive holds two such names, so both are made up here.
  const twins = (name) => [{ id: 9001, name: `${name}’s` }, { id: 9002, name: `${name}'s` }];
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'GET') return route.abort();
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), sender: twins('Kim')[0], tags: [twins('Sam')[0]] } });
  });
  await page.route('**/api/values/sender**', (route) => route.fulfill({ json: { values: twins('Kim') } }));
  await page.route('**/api/values/tag**', (route) => route.fulfill({ json: { values: twins('Sam') } }));
  await page.goto(`/#/doc/${id}`);
  const type = async (kind, box, name) => {
    const answer = page.waitForResponse((r) => r.url().includes(`/api/values/${kind}`) && new URL(r.url()).searchParams.get('q') === name);
    await box.fill(name);
    await answer;
    await box.press('Enter');
  };
  const lost = () => expectError(0, `/api/documents/${id}`);
  const unsaved = (name) => page.getByRole('alert').filter({ hasText: `“${name}” not` });

  lost();
  await openDetails(page);
  await page.getByRole('button', { name: 'Sender: Kim’s. Change' }).click();
  await type('sender', page.locator('[data-field="sender"]'), "Kim's");
  const sender = page.getByRole('alert').filter({ hasText: /not saved/i });
  await expect(sender).toHaveCount(1);
  lost();
  const again = page.waitForEvent('requestfailed', (r) => r.method() === 'PATCH');
  await sender.getByRole('button', { name: 'Retry' }).click();
  await again;
  await expect(sender).toHaveCount(1);

  lost();
  await page.getByRole('button', { name: 'Add tag' }).click();
  await type('tag', page.getByRole('combobox', { name: 'Find or add a tag' }), "Sam's");
  await expect(unsaved("Sam's")).toBeVisible();
});

test('a name that is offered only with another apostrophe is sent as typed, for the server to match', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  // Its twin is one this person is not offered: on documents they do not see, or past the end of the list.
  await page.route('**/api/values/sender**', (route) => route.fulfill({ json: { values: [{ id: 9001, name: 'Jo’s' }] } }));
  let sent;
  await page.route(`**/api/documents/${id}`, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    sent = route.request().postDataJSON();
    await route.fulfill({ json: await (await page.request.get(`/api/documents/${id}`)).json() });
  });
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  await panel.locator('.drow[data-key="sender"] button').click();
  const box = page.locator('[data-field="sender"]');
  const offered = page.waitForResponse((r) => r.url().includes('/api/values/sender') && new URL(r.url()).searchParams.get('q') === "Jo's");
  await box.fill("Jo's");
  await offered;
  await box.press('Enter');
  await expect.poll(() => sent).toEqual({ sender: { name: "Jo's" } });
});

// The changes sent for a document from here on.
const patches = (page, id) => {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PATCH' && r.url().endsWith(`/api/documents/${id}`)) sent.push(r.postDataJSON()); });
  return sent;
};
const senderBox = async (page, standin) => {
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: /^Sender:/ }).click();
  return { id, panel, box: panel.getByRole('combobox', { name: 'Sender' }), sent: patches(page, id) };
};

test('Enter on part of a sender\'s name points at that sender, and a second Enter takes it', async ({ page, standin }) => {
  const { id, box, sent } = await senderBox(page, standin);
  await box.fill('Globex');
  await box.press('Enter');
  await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toHaveAttribute('aria-selected', 'true');
  expect(sent).toEqual([]);
  await box.press('Enter');
  await expect.poll(async () => (await saved(page, id)).sender?.name).toBe('Globex Water');
});

test('a name that is part of another is still added, by choosing to', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await namePeople(page, standin, (await addDocument(page, standin)).id, 'Sam Example');
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  const sent = patches(page, id);
  await panel.getByRole('button', { name: 'Add person' }).click();
  const box = page.getByRole('combobox', { name: 'Find or add a person' });
  await box.fill('Sa');
  await box.press('Enter');
  await expect(page.getByRole('option', { name: 'Sam Example', exact: true })).toBeVisible();
  expect(sent).toEqual([]);
  await page.getByRole('option', { name: 'Add “Sa”' }).click();
  await expect(panel.getByRole('button', { name: 'Remove person Sa', exact: true })).toBeVisible();
  await expect.poll(() => named(page, id)).toContain('Sa');
});

test('part of a sender\'s name left in its box is not saved, and which was meant is asked', async ({ page, standin }) => {
  const { id, panel, box, sent } = await senderBox(page, standin);
  await box.fill('Globex');
  await box.blur();
  const asked = panel.getByRole('alert').filter({ hasText: 'Globex Water' });
  await expect(asked.getByRole('button', { name: 'Add “Globex”' })).toBeVisible();
  expect(sent).toEqual([]);
  await asked.getByRole('button', { name: 'Globex Water', exact: true }).click();
  await expect.poll(async () => (await saved(page, id)).sender?.name).toBe('Globex Water');
  await expect(asked).toHaveCount(0);
});

// Leaves a box for a name once its list has come for what was typed, as someone does who reads it first.
const leaveWithList = async (page, box, name, option = name) => {
  await box.fill(name);
  await expect(page.getByRole('option', { name: option, exact: true })).toBeVisible();
  await box.blur();
};

test('a name left in its box once its list has come is saved, one there is and a new one', async ({ page, standin }) => {
  const { id, panel, box } = await senderBox(page, standin);
  await leaveWithList(page, box, 'Globex Water');
  await expect.poll(async () => (await saved(page, id)).sender?.name).toBe('Globex Water');
  await panel.getByRole('button', { name: 'Add tag' }).click();
  await leaveWithList(page, page.getByRole('combobox', { name: 'Find or add a tag' }), 'zinnias', 'Add “zinnias”');
  await expect.poll(async () => (await saved(page, id)).tags.map((t) => t.name)).toContain('zinnias');
  await expect(page.getByRole('alert')).toHaveCount(0);
});

for (const how of ['left', 'Enter']) {
  test(`an emptied sender is taken off, by ${how}`, async ({ page, standin }) => {
    const { id, panel, box } = await senderBox(page, standin);
    await box.fill('Globex Water');
    await box.press('Enter');
    await expect.poll(async () => (await saved(page, id)).sender?.name).toBe('Globex Water');
    await panel.getByRole('button', { name: /^Sender:/ }).click();
    await box.fill('');
    if (how === 'left') await box.blur();
    else await box.press('Enter');
    await expect.poll(async () => (await saved(page, id)).sender ?? null).toBeNull();
    await expect(page.getByRole('alert')).toHaveCount(0);
  });
}

test('the name lit by the arrow keys is what Enter takes, in an empty box and over the name there was', async ({ page, standin }) => {
  const { id, panel, box } = await senderBox(page, standin);
  const lit = page.getByRole('option', { selected: true });
  const pick = async () => {
    // The list has to come for what the box holds now.
    await expect(async () => {
      await box.press('ArrowDown');
      await expect(lit).toHaveCount(1, { timeout: 200 });
    }).toPass();
    const name = await lit.textContent();
    await box.press('Enter');
    await expect.poll(async () => (await saved(page, id)).sender?.name).toBe(name);
    return name;
  };
  await box.fill('');
  await pick();
  // As it opens, the box holds the name there is. Another is lit once the list is of them all.
  await panel.getByRole('button', { name: /^Sender:/ }).click();
  const { values } = await (await page.request.get('/api/values/sender?q=Globex%20Water')).json();
  const other = values.find((v) => v.name === 'Globex Water');
  await page.route('**/api/values/sender**', (route) => route.fulfill({ json: { values: [other] } }));
  await box.press('Escape');
  await panel.getByRole('button', { name: /^Sender:/ }).click();
  await expect(page.locator('#values-sender [role=option]').first()).toHaveText('Globex Water');
  await box.press('ArrowDown');
  await box.press('Enter');
  await expect.poll(async () => (await saved(page, id)).sender?.name).toBe('Globex Water');
});

test('Down and Enter before the list has come for what was typed take nothing from the list before it', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const other = await addDocument(page, standin);
  const made = await page.request.patch(`/api/documents/${other.id}`, { headers: headers(standin), data: { add_tags: [{ name: 'meadowland' }] } });
  expect(made.ok(), await made.text()).toBe(true);
  await page.goto(`/#/doc/${id}`);
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: 'Add tag' }).click();
  const names = async () => (await saved(page, id)).tags.map((t) => t.name);
  const before = await names();
  const box = page.getByRole('combobox', { name: 'Find or add a tag' });
  await expect(page.locator('#values-tag [role=option]').first()).toBeAttached();
  const release = await hold(page, 'GET', '**/api/values/tag?q=meado');
  await box.fill('meado');
  await box.press('ArrowDown');
  await box.press('Enter');
  release();
  await expect(page.getByRole('option', { name: 'meadowland', exact: true })).toHaveAttribute('aria-selected', 'true');
  await expect(box).toHaveValue('meado');
  expect(await names()).toEqual(before);
  await box.press('Enter');
  await expect.poll(async () => (await names()).filter((name) => !before.includes(name))).toEqual(['meadowland']);
});

for (const [kind, add, label, name] of [['person', 'Add person', 'Find or add a person', 'Quentin Example'], ['tag', 'Add tag', 'Find or add a tag', 'quarterly-rates']]) {
  test(`the ${kind} chosen where part of a name was left is saved with nothing still unsaved`, async ({ page, standin }) => {
    const { id } = await addDocument(page, standin);
    const other = await addDocument(page, standin);
    const made = await page.request.patch(`/api/documents/${other.id}`, { headers: headers(standin), data: { [kind === 'tag' ? 'add_tags' : 'add_people']: [{ name }] } });
    expect(made.ok(), await made.text()).toBe(true);
    await page.goto(`/#/doc/${id}`);
    const panel = await openDetails(page);
    await panel.getByRole('button', { name: add }).click();
    const box = page.getByRole('combobox', { name: label });
    await box.fill(name.slice(0, 5));
    await box.blur();
    await panel.getByRole('alert').getByRole('button', { name, exact: true }).click();
    await expect(panel.getByRole('button', { name: `Remove ${kind} ${name}` })).toBeVisible();
    await expect(await saveSaid(page, 'Saved')).toBeVisible();
    await expect(panel.getByRole('alert')).toHaveCount(0);
    await closeDetails(page);
    await page.locator('.along a[href^="#/library"]').click();
    await expect(page).toHaveURL(/#\/library/);
    await expect(leaveQuestion(page)).toHaveCount(0);
  });
}

test('part of a name still waiting to be saved as the page is left says once, in words, that it was not', async ({ page, standin }) => {
  await page.clock.install();
  const { id, panel, box, sent } = await senderBox(page, standin);
  const release = await hold(page, 'PATCH', `**/api/documents/${id}`);
  await panel.getByRole('button', { name: 'Add tag' }).click();
  await page.getByRole('combobox', { name: 'Find or add a tag' }).fill('first-in-line');
  await page.getByRole('combobox', { name: 'Find or add a tag' }).press('Enter');
  await expect.poll(() => sent.length).toBe(1);
  await panel.getByRole('button', { name: /^Sender:/ }).click();
  await box.fill('Globex');
  await box.blur();
  await closeDetails(page);
  await page.locator('.along a[href^="#/library"]').click();
  await page.clock.runFor(5000);
  await leaveQuestion(page).getByRole('button', { name: 'Leave', exact: true }).click();
  await expect(page).toHaveURL(/#\/library/);
  release();
  await expect(page.locator('.toast').filter({ hasText: 'Globex' })).toHaveText(/^Not saved: “Globex” is part of “Globex Water”/);
  expect(sent).toHaveLength(1);
});

test('what says a change is saved covers nothing there is to press or read', async ({ page, standin }) => {
  const { panel } = await open(page, standin).then(async (doc) => ({ ...doc, panel: await openDetails(page) }));
  await panel.getByRole('button', { name: /^Date/ }).click();
  await panel.getByLabel('Date', { exact: true }).fill('2024-05-02');
  await expect(await saveSaid(page, 'Saved')).toBeVisible();
  await panel.getByRole('button', { name: /^Date/ }).click();
  await expect(panel.getByLabel('Date', { exact: true })).toBeVisible();
  const covered = await (await saveSaid(page, 'Saved')).evaluate((pill) => {
    const p = pill.getBoundingClientRect();
    const all = pill.closest('.doc-side, .panel').querySelectorAll('a, button, input, textarea, h2, .k, .v');
    return [...all].filter((el) => {
      const r = el.getBoundingClientRect();
      return r.width && r.left < p.right - 1 && r.right > p.left + 1 && r.top < p.bottom - 1 && r.bottom > p.top + 1;
    }).map((el) => el.ariaLabel || el.textContent);
  });
  expect(covered).toEqual([]);
});

test('a move to another collection is said once, with an Undo', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const { collection } = await saved(page, id);
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await page.getByRole('button', { name: /^Collection:/ }).click();
  const select = page.getByRole('combobox', { name: 'Collection' });
  const other = await select.locator('option:not(:checked)').first().getAttribute('value');
  await select.selectOption(other);
  const said = page.locator('.toast:not(.leaving)');
  await expect(said).toHaveCount(1);
  await expect(said).toContainText('Moved to');
  await said.getByRole('button', { name: 'Undo' }).click();
  await expect.poll(async () => (await saved(page, id)).collection.id).toBe(collection.id);
});

test('“It has no date” is said, with an Undo', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  const { date } = await saved(page, id);
  expect(date).not.toBe('');
  await shownAs(page, id, { status: 'needs', fix: 'date', reason: 'The date is missing', date: '' });
  // The stand-in has no paper without a date: the press takes the date off, which is what it writes down.
  await page.route(`**/api/documents/${id}/no-date`, async (route) => {
    const response = await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '' } });
    await route.fulfill({ response });
  });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  await pastMoment(page);
  await page.getByRole('button', { name: 'It has no date' }).click();
  await page.locator('.toast', { hasText: 'Date saved' }).getByRole('button', { name: 'Undo' }).click();
  await expect.poll(async () => (await saved(page, id)).date).toBe(date);
});
