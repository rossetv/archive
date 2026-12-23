const { test, expect } = require('./support/fixtures');
const { addDocument } = require('./support/documents');

const seeded = async (page) => (await (await page.request.get('/api/documents?limit=60')).json()).documents;
const paged = async (page) => (await seeded(page)).find((d) => d.pages > 1 && !d.photo);
const bar = (page) => page.getByRole('toolbar', { name: 'Document' });

test('the keyboard stays with the tags through adding and removing them, and saving is said', async ({ page, standin }) => {
  const { id } = await addDocument(page, standin);
  await page.goto(`/#/doc/${id}`);
  const add = page.getByRole('button', { name: 'Add tag' });
  for (const name of ['Garden', 'Roof']) {
    await add.press('Enter');
    await page.getByRole('combobox', { name: 'New tag' }).fill(name);
    await page.keyboard.press('Enter');
    await expect(page.getByRole('button', { name: `Remove tag ${name}` })).toBeVisible();
    await expect(add).toBeFocused();
  }
  await expect(page.getByRole('status').filter({ hasText: 'Saved' })).toBeAttached();
  const chips = await page.locator('.tags-edit .x').evaluateAll((all) => all.map((x) => x.ariaLabel));
  const following = chips[chips.indexOf('Remove tag Garden') + 1];
  await page.getByRole('button', { name: 'Remove tag Garden' }).press('Enter');
  await expect(page.getByRole('button', { name: 'Remove tag Garden' })).toHaveCount(0);
  await expect(following ? page.getByRole('button', { name: following, exact: true }) : add).toBeFocused();
  await page.getByRole('button', { name: 'History' }).press('Enter');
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
  await expect(page.locator('.history')).toContainText('Roof survey');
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
  const note = page.getByRole('textbox', { name: 'Note' });
  await note.fill('In the blue folder');
  await note.press(browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab');
  const place = () => page.evaluate(() => [document.activeElement.nodeName, document.activeElement.closest('[data-key]')?.dataset.key]);
  const went = await place();
  expect(went[0]).toBe('BUTTON');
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
  const callout = page.locator('.doc-side .callout');
  await callout.getByLabel('Date of the document').fill('2026-02-03');
  await callout.getByRole('button', { name: 'Set date' }).press('Enter');
  await expect(callout).toHaveCount(0);
  await expect(page.locator('#page')).toBeFocused();
});

test('a turned page is said, and the button pressed keeps the keyboard at the last one', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s bar has no page arrows');
  const doc = await paged(page);
  await page.goto(`/#/doc/${doc.id}`);
  const next = bar(page).getByRole('button', { name: 'Next page' });
  for (let n = 2; n <= doc.pages; n++) {
    await next.press('Enter');
    await expect(bar(page).getByRole('status')).toHaveText(`Page ${n} of ${doc.pages}`);
  }
  await expect(next).toBeFocused();
  await expect(next).toBeDisabled();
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

test('a row in Activity is named by all it shows, not by its title alone', async ({ page }) => {
  await page.goto('/#/activity');
  const { recent } = await (await page.request.get('/api/activity')).json();
  const doc = recent.find((d) => d.via?.how === 'upload' && d.title);
  await expect(page.locator(`a.entry[href="#/doc/${doc.id}"]`)).toHaveAccessibleName(new RegExp(`Uploaded by ${doc.via.by}`));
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
  const more = page.getByRole('button', { name: 'More actions' });
  await more.press('Enter');
  await page.getByRole('menuitem', { name: 'File again with AI' }).press('Enter');
  await expect(bar(page).getByRole('status')).toHaveCount(0);
  await expect(more).toBeFocused();
});

for (const [who, says, links] of [['alex', 'No AI key is set yet. Set it up in Settings, AI providers.', 1], ['sam', 'No AI key is set yet. An admin needs to set it up.', 0]]) {
  test.describe(who, () => {
    test.use({ user: who });

    test(`a document waiting for an AI key tells ${who} what they can do about it`, async ({ page }) => {
      const { id } = (await seeded(page))[0];
      await page.route(`**/api/documents/${id}`, async (route) => {
        const doc = await (await route.fetch()).json();
        await route.fulfill({ json: { ...doc, status: 'needs', fix: 'retry', cause: 'no_key', reason: 'Set a model and its key in Settings' } });
      });
      await page.goto(`/#/doc/${id}`);
      const callout = page.locator('.doc-side .callout');
      await expect(callout).toContainText(says);
      await expect(callout.getByRole('link', { name: 'Settings, AI providers' })).toHaveCount(links);
    });
  });
}
