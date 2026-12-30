const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { addDocument, filed } = require('./support/documents');
const { noSidewaysScroll, settled, besidePaper, openDetails, closeDetails, openQuestion, pastMoment } = require('./support/helpers');

test('a document opens and shows its page', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(title);
  await expect.poll(() => page.getByRole('img', { name: 'Page 1 of 1' }).evaluate((img) => img.naturalWidth)).toBeGreaterThan(0);
  await settled(page);
  await noSidewaysScroll(page);
});

test('an edited title is saved, and Undo restores it', async ({ page, standin }) => {
  const { id, title } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const field = page.getByRole('textbox', { name: 'Title' });
  await field.fill(`${title}, edited`);
  await field.press('Enter');
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  await page.reload();
  await expect(field).toHaveValue(`${title}, edited`);

  await openDetails(page);
  await page.getByRole('button', { name: 'History' }).click();
  await page.getByRole('button', { name: 'Undo' }).first().click();
  await expect(field).toHaveValue(title);
});

test('news of a change elsewhere redraws the page, keeping what is being typed and the page being read', async ({ page, standin }) => {
  const sample = fs.readFileSync(path.join(standin.info.samples, 'born-digital-12pages.pdf'));
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const added = await page.request.post('/api/documents', { headers, multipart: { files: { name: 'long.pdf', mimeType: 'application/pdf', buffer: sample } } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  await page.goto(`/#/doc/${id}?page=3`);
  const note = page.getByRole('textbox', { name: 'Note' });
  await openDetails(page);
  await note.fill('Half a sentence');
  const scrolled = await page.evaluate(() => scrollY);
  const changed = await page.request.patch(`/api/documents/${id}`, { headers, data: { title: 'Changed elsewhere' } });
  expect(changed.ok(), await changed.text()).toBe(true);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Changed elsewhere');
  await expect(note).toBeFocused();
  await expect(note).toHaveValue('Half a sentence');
  // Where the note is in a sheet, the reader has had to go back up to the line that opens it.
  if (besidePaper(page)) await expect(page.getByRole('group', { name: 'Page 3 of 12' })).toBeInViewport();
  else expect(await page.evaluate(() => scrollY)).toBe(scrolled);
});

test('news that comes while the page is first being read is not lost', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  let release, read;
  const held = new Promise((resolve) => { release = resolve; });
  const answered = new Promise((resolve) => { read = resolve; });
  await page.route(`**/api/documents/${id}`, async (route) => {
    const response = await route.fetch();
    read();
    await held;
    await route.fulfill({ response });
  }, { times: 1 });
  await page.goto(`/#/doc/${id}`);
  await answered;
  const changed = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { title: 'Changed meanwhile' } });
  expect(changed.ok(), await changed.text()).toBe(true);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  release();
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Changed meanwhile');
});

// A change made by somebody else of the household, while the page stands open.
async function samChanges(playwright, standin, id, data) {
  const api = await playwright.request.newContext({
    baseURL: standin.url,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info.sam.session}`, 'X-Archive': '1', Origin: new URL(standin.url).origin },
  });
  const res = await api.patch(`/api/documents/${id}`, { data });
  expect(res.ok(), await res.text()).toBe(true);
  await api.dispose();
}

const message = (page, text) => page.locator('.toast:not(.leaving)', { hasText: text });

// A document of the test's own, in the collection Sam may edit too.
async function openOwn(page, standin) {
  const doc = await addDocument(page, standin);
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const [household] = (await (await page.request.get('/api/me')).json()).collections.filter((c) => c.name === 'Household');
  const moved = await page.request.patch(`/api/documents/${doc.id}`, { headers, data: { collection: household.id } });
  expect(moved.ok(), await moved.text()).toBe(true);
  await page.goto(`/#/doc/${doc.id}`);
  const field = page.getByRole('textbox', { name: 'Title' });
  await expect(field).toHaveValue(doc.title);
  const read = async () => (await page.request.get(`/api/documents/${doc.id}`)).json();
  const rename = async (to) => {
    await field.fill(to);
    await field.press('Enter');
  };
  return { ...doc, field, read, rename };
}

test('what was saved is said, with an Undo that Control+Z presses too', async ({ page, standin }) => {
  const { title, field, read, rename } = await openOwn(page, standin);
  await rename(`${title}, edited`);
  await message(page, 'Title saved').getByRole('button', { name: 'Undo' }).click();
  await expect(field).toHaveValue(title);

  const panel = await openDetails(page);
  await panel.getByRole('button', { name: 'Add tag' }).click();
  await panel.getByRole('combobox', { name: 'Find or add a tag' }).fill('Boiler');
  await panel.getByRole('combobox', { name: 'Find or add a tag' }).press('Enter');
  await expect(message(page, 'Tags saved')).toBeVisible();
  await expect(message(page, /saved/i)).toHaveCount(1);
  await page.keyboard.press('Control+z');
  await expect.poll(async () => (await read()).tags.map((t) => t.name)).not.toContain('Boiler');
});

test('the Undo of a saved field changes nothing once somebody else has changed it', async ({ page, playwright, standin, expectError }) => {
  const { id, title, read, rename } = await openOwn(page, standin);
  await rename(`${title}, mine`);
  const undo = message(page, 'Title saved').getByRole('button', { name: 'Undo' });
  await expect(undo).toBeVisible();
  const mine = (await read()).history.find((e) => e.field === 'title');
  await samChanges(playwright, standin, id, { title: `${title}, theirs` });
  expectError(400, `/api/history/${mine.id}/undo`);
  await undo.click();
  await expect(message(page, '“Title” was changed since, so nothing was undone')).toBeVisible();
  expect((await read()).title).toBe(`${title}, theirs`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(`${title}, theirs`);
});

test('an Undo takes back the field saved and nothing somebody else did meanwhile', async ({ page, playwright, standin }) => {
  const { id, title, field, read, rename } = await openOwn(page, standin);
  // Somebody else's note arrives between the reading of the page and the save.
  await samChanges(playwright, standin, id, { note: 'Sam was here' });
  await rename(`${title}, mine`);
  await message(page, 'Title saved').getByRole('button', { name: 'Undo' }).click();
  await expect(field).toHaveValue(title);
  expect((await read()).note).toBe('Sam was here');
});

test('a save that wrote nothing offers no Undo of what somebody else wrote', async ({ page, playwright, standin }) => {
  const { id, title, rename } = await openOwn(page, standin);
  await samChanges(playwright, standin, id, { title: `${title}, theirs` });
  await rename(`${title}, theirs`);
  await expect(page.locator('#savepill').getByText('Saved')).toBeAttached();
  await expect(page.locator('.toast')).toHaveCount(0);
});

test('the Undo of an answered collection leaves what somebody else changed before it', async ({ page, playwright, standin }) => {
  const doc = await addDocument(page, standin);
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const { collections } = await (await page.request.get('/api/me')).json();
  const household = collections.find((c) => c.name === 'Household');
  await page.request.patch(`/api/documents/${doc.id}`, { headers, data: { collection: household.id } });
  await page.route(`**/api/documents/${doc.id}`, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'needs', fix: 'collection', reason: 'Choose a collection' } });
  });
  await page.goto(`/#/doc/${doc.id}`);
  await openQuestion(page);
  const other = page.locator('.answers .chip').first();
  await expect(other).toBeVisible();
  await samChanges(playwright, standin, doc.id, { title: `${doc.title}, theirs` });
  await pastMoment(page);
  await other.click();
  await page.unrouteAll();
  await message(page, 'Filed as').getByRole('button', { name: 'Undo' }).click();
  await expect(message(page, 'Undone')).toBeVisible();
  const now = await (await page.request.get(`/api/documents/${doc.id}`)).json();
  expect([now.collection.id, now.title]).toEqual([household.id, `${doc.title}, theirs`]);
});

// The document's own Undo in the details, rather than the one in a message.
async function undoInHistory(page) {
  const details = await openDetails(page);
  await details.locator('.history-h').click();
  await details.locator('.history button', { hasText: 'Undo' }).first().click();
}

test('a change already undone from the history is called that by the message, not changed since', async ({ page, standin, expectError }) => {
  const { title, field, read, rename } = await openOwn(page, standin);
  await rename(`${title}, mine`);
  const undo = message(page, 'Title saved').getByRole('button', { name: 'Undo' });
  await expect(undo).toBeVisible();
  const mine = (await read()).history.find((e) => e.field === 'title');
  await undoInHistory(page);
  await expect.poll(async () => (await read()).title).toBe(title);
  await closeDetails(page);
  await expect(field).toHaveValue(title);
  expectError(400, `/api/history/${mine.id}/undo`);
  await undo.click();
  await expect(message(page, '“Title” was already undone')).toBeVisible();
});

test('an Undo whose answer is lost after leaving the paper is said to have gone through', async ({ page, standin, expectError }) => {
  const { title, read, rename } = await openOwn(page, standin);
  await rename(`${title}, mine`);
  const undo = message(page, 'Title saved').getByRole('button', { name: 'Undo' });
  await expect(undo).toBeVisible();
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveCount(0);
  await page.route('**/api/history/*/undo', async (route) => {
    await route.fetch();
    await route.abort();
  });
  const mine = (await read()).history.find((e) => e.field === 'title');
  expectError(0, `/api/history/${mine.id}/undo`);
  await undo.click();
  await expect(message(page, /^Undone$/)).toBeVisible();
  expect((await read()).title).toBe(title);
});

test('a title already saved on another of the person’s screens is not said to be saved, nor undone', async ({ page, standin }) => {
  const { id, title, read, rename } = await openOwn(page, standin);
  const theirs = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { title: `${title}, from the phone` } });
  expect(theirs.ok(), await theirs.text()).toBe(true);
  await rename(`${title}, from the phone`);
  await expect(page.locator('#savepill').getByText('Saved')).toBeAttached();
  await expect(page.locator('.toast')).toHaveCount(0);
  expect((await read()).title).toBe(`${title}, from the phone`);
});

// The sheet of the details of a paper on a phone, filled enough to reach as high as it may.
for (const [held, viewport] of [['upright', { width: 390, height: 844 }], ['sideways', { width: 844, height: 390 }]]) {
  test(`on a phone held ${held} a saved field leaves the sheet of the details where it was`, async ({ page, standin }) => {
    await page.setViewportSize(viewport);
    const { id } = await openOwn(page, standin);
    const note = 'A line of the note\n'.repeat(30);
    const long = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { note } });
    expect(long.ok(), await long.text()).toBe(true);
    await page.reload();
    const sheet = await openDetails(page);
    const place = async () => {
      await settled(page);
      return sheet.boundingBox();
    };
    const before = await place();
    await sheet.getByRole('button', { name: 'Add tag' }).click();
    await sheet.getByRole('combobox', { name: 'Find or add a tag' }).fill('Boiler');
    await sheet.getByRole('combobox', { name: 'Find or add a tag' }).press('Enter');
    const said = message(page, 'Tags saved');
    await expect(said).toBeVisible();
    expect(await place()).toEqual(before);
    const box = await said.boundingBox();
    expect(box.y + box.height).toBeLessThanOrEqual(before.y);
    await said.getByRole('button', { name: 'Undo' }).click();
    await expect(message(page, 'Tags saved')).toHaveCount(0);
    expect(await place()).toEqual(before);
  });
}

for (const [box, key] of [['Title', 'title'], ['Note', 'note']]) {
  test(`Control+Z in the ${box.toLowerCase()} just saved undoes the save, until something is typed there`, async ({ page, standin }) => {
    const { read } = await openOwn(page, standin);
    if (key === 'note') await openDetails(page);
    const field = page.getByRole('textbox', { name: box });
    const was = (await read())[key];
    await field.click();
    const save = async (to) => {
      await field.press('ControlOrMeta+a');
      await field.pressSequentially(to);
      // The note keeps its Enter for a new line: it is saved as a change, with the cursor still in it.
      if (key === 'title') await field.press('Enter');
      else await field.dispatchEvent('change');
      await expect(message(page, `${box === 'Title' ? 'Title' : 'Note'} saved`)).toBeVisible();
      await expect(field).toBeFocused();
    };
    await save('Saved first');
    await field.press('ControlOrMeta+z');
    await expect.poll(async () => (await read())[key]).toBe(was);
    await expect(field).toHaveValue(was);

    await save('Saved again');
    await field.press('End');
    await field.pressSequentially('!');
    await field.press('ControlOrMeta+z');
    // The box's own undo takes the mark back, on a Mac Safari's all that was typed, and the save stays.
    await expect(field).not.toHaveValue(/!/);
    expect((await read())[key]).toBe('Saved again');
  });

  test(`a ${box.toLowerCase()} taken back past its save with the box's own undo is saved as it stands`, async ({ page, standin }) => {
    const { read } = await openOwn(page, standin);
    if (key === 'note') await openDetails(page);
    const field = page.getByRole('textbox', { name: box });
    const was = (await read())[key];
    await field.click();
    await field.press('ControlOrMeta+a');
    await field.pressSequentially('New');
    if (key === 'title') await field.press('Enter');
    else await field.dispatchEvent('change');
    await expect.poll(async () => (await read())[key]).toBe('New');
    await field.press('End');
    await field.pressSequentially('!');
    for (let n = 0; n < 5 && await field.inputValue() !== was; n++) await field.press('ControlOrMeta+z');
    await expect(field).toHaveValue(was);
    await field.blur();
    await expect.poll(async () => (await read())[key]).toBe(was);
  });
}

test('a note typed in and rubbed out again does not write over one changed elsewhere meanwhile', async ({ page, standin }) => {
  const { id, read } = await openOwn(page, standin);
  await openDetails(page);
  const field = page.getByRole('textbox', { name: 'Note' });
  await field.click();
  await field.press('x');
  await field.press('Backspace');
  const other = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { note: 'From elsewhere' } });
  expect(other.ok(), await other.text()).toBe(true);
  const again = page.waitForResponse((r) => new URL(r.url()).pathname === `/api/documents/${id}`);
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await again;
  await expect.poll(() => field.evaluate((el) => el.defaultValue)).toBe('From elsewhere');
  let sent = 0;
  page.on('request', (r) => { if (r.method() === 'PATCH') sent++; });
  await field.blur();
  await settled(page);
  expect(sent).toBe(0);
  expect((await read()).note).toBe('From elsewhere');
});
