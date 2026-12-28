const { test, expect } = require('./support/fixtures');
const { openDetails, closeDetails } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const along = (page) => page.locator('.along');
const next = (page) => along(page).getByRole('button', { name: 'Next document' });
const onDocument = (page, id) => expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));

const seeded = async (page) => (await (await page.request.get('/api/documents?limit=60')).json()).documents.map((d) => d.id);

test('stepping takes the place of the address, so Back returns to the list', async ({ page }) => {
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').nth(1).press('Enter');
  await page.getByRole('dialog').getByRole('link', { name: 'Open' }).click();
  await expect(next(page)).toBeVisible();
  const opened = page.url();
  const entries = await page.evaluate(() => history.length);
  await next(page).click();
  await expect(page).not.toHaveURL(opened);
  expect(await page.evaluate(() => history.length)).toBe(entries);
  await page.goBack();
  // The paper opened, large, over the list it was opened from.
  await expect(page).toHaveURL(/#\/library\?sort=newest&paper=\d+$/);
});

test('a change that was not saved is asked about once before stepping', async ({ page, expectError }) => {
  const [first, second] = await seeded(page);
  await page.route(`**/api/documents/${first}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500 }) : route.fallback()));
  expectError(500, `/api/documents/${first}`);
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 2 }), [first, second]);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, first);
  const note = page.getByRole('textbox', { name: 'Note' });
  const panel = await openDetails(page);
  await note.fill('Keep me');
  await note.blur();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  await closeDetails(page);

  const question = page.getByRole('dialog', { name: 'Leave without saving?' });
  await next(page).click();
  await expect(question).toContainText('Your change to the note was not saved');
  await question.getByRole('button', { name: 'Keep editing' }).click();
  await onDocument(page, first);
  await openDetails(page);
  await expect(note).toHaveValue('Keep me');
  await closeDetails(page);
  await next(page).click();
  await question.getByRole('button', { name: 'Leave' }).click();
  await onDocument(page, second);
});

const question = (page) => page.getByRole('dialog', { name: 'Leave without saving?' });

// Opens a document of a two-long list, reached from the Library, with a note that cannot be saved.
async function openUnsaved(page, expectError, at) {
  const ids = (await seeded(page)).slice(0, 2);
  await page.route(`**/api/documents/${ids[at]}`, (route) => (route.request().method() === 'PATCH' ? route.fulfill({ status: 500 }) : route.fallback()));
  expectError(500, `/api/documents/${ids[at]}`);
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 2 }), ids);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, ids[at]);
  const panel = await openDetails(page);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('Keep me');
  await note.blur();
  await expect(panel.getByText('Not saved', { exact: true })).toBeVisible();
  await closeDetails(page);
  return ids;
}

for (const [name, at, go, to] of [
  ['Next', 0, (page) => next(page).click(), 1],
  ['Previous', 1, (page) => along(page).getByRole('button', { name: 'Previous document' }).click(), 0],
  ['the Library link', 0, (page) => along(page).getByRole('link', { name: 'Library' }).click()],
  ['Back', 0, (page) => page.goBack()],
]) {
  test(`leaving a change behind by ${name} arrives, and Back stays in step`, async ({ page, expectError }) => {
    const ids = await openUnsaved(page, expectError, at);
    await go(page);
    await question(page).getByRole('button', { name: 'Leave' }).click();
    await expect(question(page)).toHaveCount(0);
    if (to === undefined) return expect(page).toHaveURL(/#\/library\?sort=newest$/);
    await onDocument(page, ids[to]);
    await openDetails(page);
    await expect(page.getByRole('textbox', { name: 'Note' })).not.toHaveValue('Keep me');
    await closeDetails(page);
    await page.goBack();
    await expect(page).toHaveURL(/#\/library\?sort=newest$/);
  });
}

test('the question names every change that would be lost', async ({ page, expectError }) => {
  const [id] = await openUnsaved(page, expectError, 0);
  expectError(500, `/api/documents/${id}`);
  const title = page.getByRole('textbox', { name: 'Title' });
  await title.fill('Another title');
  await title.press('Enter');
  // The title's stands above the paper, the note's with the details.
  await openDetails(page);
  await expect(page.getByRole('alert').filter({ hasText: 'Not saved' })).toHaveCount(2);
  await closeDetails(page);
  await along(page).getByRole('link', { name: 'Library' }).click();
  await expect(question(page)).toContainText('Your changes to the note and title were not saved. If you leave, they are lost.');
});

// A list of the seeded documents, stored as the Library stores one, with the first of them opened.
async function walkList(page, list) {
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').first().waitFor();
  await page.evaluate(async (list) => (await window.appModule('library/context.js')).setList(list), list);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, list.ids[0]);
  await expect(next(page)).toBeVisible();
}

// The list was in the order a b c d; a correction has since moved a behind c.
for (const [name, query, total] of [['searched', 'q=a', 4], ['sorted', 'sort=newest', 4]]) {
  test(`a ${name} list is walked once through after a correction moves a document in it`, async ({ page }) => {
    const [a, b, c, d] = await seeded(page);
    const rows = (...ids) => ids.map((id) => ({ id }));
    await page.route(/\/api\/documents\/ids\?/, (route) => route.fulfill({ json: { ids: [b, c, a, d], total } }));
    await page.route(/\/api\/documents\?.*cursor=/, (route) => route.fulfill({ json: query.startsWith('q=')
      // Paged by position, c has moved up past where the last page ended.
      ? { documents: rows(a, d), next_cursor: '' }
      : { documents: rows(c, a, d), next_cursor: '' } }));
    await walkList(page, { ids: [a, b], query, cursor: 'x', total });
    for (const [i, id] of [b, c, d].entries()) {
      await next(page).click();
      await onDocument(page, id);
      await expect(along(page)).toContainText(`${i + 2} of 4`);
    }
    await expect(next(page)).toBeDisabled();
  });
}

test('a dialog over a walked list on a phone is not squeezed out by the messages', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const [a, b] = await seeded(page);
  await walkList(page, { ids: [a, b], query: '', cursor: '', total: 2 });
  await page.evaluate(async () => {
    const tall = document.createElement('div');
    tall.append(Object.assign(document.createElement('div'), { style: 'height: 300px' }), Object.assign(document.createElement('p'), { textContent: 'The end' }));
    (await window.appModule('sheet.js')).sheet(tall, { label: 'Note' });
  });
  await expect(page.getByRole('dialog', { name: 'Note' }).getByText('The end')).toBeInViewport();
});

test('a document that has gone is passed over', async ({ page, expectError }) => {
  const [a, b] = await seeded(page);
  expectError(404, '/api/documents/999999');
  await walkList(page, { ids: [a, 999999, b], query: '', cursor: '', total: 3 });
  await next(page).click();
  await onDocument(page, b);
  await expect(along(page)).toContainText('2 of 2');
  await along(page).getByRole('button', { name: 'Previous document' }).click();
  await onDocument(page, a);
});

test('focus stays on the step button, also at the end of the list', async ({ page, browserName }) => {
  const [a, b, c] = await seeded(page);
  await walkList(page, { ids: [a, b, c], query: '', cursor: '', total: 3 });
  await next(page).click();
  await onDocument(page, b);
  await expect(next(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await onDocument(page, c);
  await expect(next(page)).toBeFocused();
  await expect(next(page)).toBeDisabled();
  await page.keyboard.press('Enter');
  await expect(next(page)).toBeFocused();
  await onDocument(page, c);
  // WebKit on a Mac tabs to buttons only with Option held.
  await page.keyboard.press(browserName === 'webkit' ? 'Alt+Shift+Tab' : 'Shift+Tab');
  await expect(along(page).getByRole('button', { name: 'Previous document' })).toBeFocused();
  await page.keyboard.press('Space');
  await onDocument(page, b);
  await expect(along(page).getByRole('button', { name: 'Previous document' })).toBeFocused();
});

test('a step taken once the slow save lands leaves the focus on the page, not on the step button', async ({ page }) => {
  await page.clock.install();
  const ids = (await seeded(page)).slice(0, 3);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${ids[0]}`, async (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    await gate;
    await route.continue();
  });
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 3 }), ids);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, ids[0]);
  const note = page.getByRole('textbox', { name: 'Note' });
  await openDetails(page);
  await note.fill(`Slow ${Date.now()}`);
  await note.blur();
  await closeDetails(page);
  await next(page).click();
  await page.clock.runFor(5000);
  await expect(question(page)).toBeVisible();
  release();
  await onDocument(page, ids[1]);
  await expect(next(page)).toBeVisible();
  await expect(page.locator('#page')).toBeFocused();
  await page.keyboard.press('Enter');
  await onDocument(page, ids[1]);
});

test('going Back while a step waits for a save is not undone by the step', async ({ page }) => {
  const ids = (await seeded(page)).slice(0, 2);
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: 2 }), ids);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, ids[0]);
  await openDetails(page);
  // The save's answer is let in at the very moment of going back.
  await page.evaluate((second) => {
    const fetched = window.fetch;
    window.fetch = async (...args) => {
      const answer = await fetched(...args);
      if (args[0] === `/api/documents/${second}`) {
        const read = answer.json.bind(answer);
        answer.json = async () => {
          const body = await read();
          // A task later, when the step has had the document and waits for the save.
          setTimeout(() => { window.waiting = true; });
          return body;
        };
      }
      if (args[1]?.method !== 'PATCH') return answer;
      window.answered = true;
      await new Promise((resolve) => { window.letInOnBack = () => addEventListener('popstate', resolve, { once: true, capture: true }); });
      return answer;
    };
  }, ids[1]);
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('Saved on the way out');
  await note.blur();
  await closeDetails(page);
  await expect.poll(() => page.evaluate(() => window.answered)).toBe(true);
  // Only now: on a phone, closing the sheet of the details has gone a step back as well.
  await page.evaluate(() => window.letInOnBack());
  await next(page).click();
  await expect.poll(() => page.evaluate(() => window.waiting)).toBe(true);
  await page.goBack();
  await expect(page.locator('.l-open .l-card').first()).toBeVisible();
  await expect(page).toHaveURL(/#\/library\?sort=newest$/);
});
