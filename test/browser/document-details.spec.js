// A document's details: beside the paper on a wide window, above it and in a sheet on a narrow one.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });

const WIDE = { width: 1280, height: 800 };
const NARROW = { width: 390, height: 844 };

const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const leaf = (page, n) => page.getByRole('group', { name: `Page ${n} of 3`, exact: true });
const summary = (page) => page.getByRole('button', { name: /All details$/ });
const sheet = (page) => page.getByRole('dialog', { name: 'Details' });
const side = (page) => page.getByRole('complementary', { name: 'Details' });
const along = (page) => page.getByRole('group', { name: 'Documents' });
const frames = (page) => page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));

async function open(page, id, size) {
  await page.setViewportSize(size);
  await page.goto(`/#/doc/${id}`);
  await expect(page.locator('.along')).toHaveCount(1);
}

async function listed(page, ids) {
  await page.goto('/#/library');
  await page.locator('#results .entry').first().waitFor();
  await page.evaluate(async (ids) => (await window.appModule('library/context.js')).setList({ ids, query: '', cursor: '', total: ids.length }), ids);
  await page.evaluate((id) => { location.hash = `#/doc/${id}`; }, ids[0]);
}

// Names that more than one control of the page answers to.
const twice = (page) => page.evaluate(() => {
  const ids = [...document.querySelectorAll('[id]')].map((el) => el.id);
  const names = [...document.querySelectorAll('.docframe :is(button, input, textarea, select, a)[aria-label], .doc-sheet [aria-label]')]
    .filter((el) => el.matches('button, input, textarea, select, a') && !el.matches('.x, .asked-box'))
    .map((el) => el.getAttribute('aria-label'));
  return [...ids, ...names].filter((name, i, all) => all.indexOf(name) !== i);
});

test('beside the paper the details stand in order, and each can be reached', async ({ page, samples }) => {
  await page.setViewportSize(WIDE);
  await listed(page, [samples.certificate, samples.bill]);
  const panel = side(page);
  await expect(panel.locator('.callout')).toBeVisible();
  const order = ['.along', '.doc-title', '.callout', '.drow[data-key="date"]', '.drow[data-key="sender"]', '.drow[data-key="type"]',
    '.drow[data-key="person"]', '.drow[data-key="collection"]', '.tags-edit', '[data-key="note"] textarea', '.acts-row', '.history-h'];
  const tops = await panel.evaluate((el, order) => order.map((s) => el.querySelector(s).getBoundingClientRect().top), order);
  expect(tops).toEqual([...tops].sort((a, b) => a - b));
  for (const s of order) {
    await panel.locator(s).scrollIntoViewIfNeeded();
    await expect(panel.locator(s)).toBeInViewport();
  }
  await expect(along(page)).toContainText('1 of 2');
  // The file's name and how it came in are folded away with the history.
  await expect(panel.getByText('Came in')).toBeHidden();
  await panel.getByRole('button', { name: 'History' }).press('Enter');
  await expect(panel.getByText('Came in')).toBeVisible();
});

test('above the paper stand the title and one line, which opens every other detail and action', async ({ page, samples }) => {
  const doc = await read(page, samples.bill);
  await open(page, samples.bill, NARROW);
  const head = page.locator('.doc-top');
  await expect(head.getByRole('textbox', { name: 'Title' })).toHaveValue(doc.title);
  await expect(summary(page)).toContainText(doc.sender.name);
  await expect(summary(page)).not.toContainText('Not set');
  await expect(page.getByRole('button', { name: /^Date:/ })).toHaveCount(0);
  const above = (await head.boundingBox()).y;
  expect(above).toBeLessThan((await leaf(page, 1).boundingBox()).y);

  await summary(page).click();
  const box = sheet(page);
  for (const name of [/^Date/, /^Sender/, /^Type/, /^Person/, /^Collection/, 'Add tag', 'More actions', 'Move to Trash', 'History']) {
    await expect(box.getByRole('button', { name })).toHaveCount(1);
  }
  await expect(box.getByRole('link', { name: 'Download' })).toBeVisible();
  await expect(box.getByRole('textbox', { name: 'Note' })).toBeVisible();
  await box.getByRole('button', { name: 'History' }).click();
  await expect(box.getByText('Came in')).toBeVisible();
  expect(await twice(page)).toEqual([]);
});

test.describe('changing', () => {
  test.use({ ownStandin: true });

  test('every kind of value is changed from the sheet, and the line above follows', async ({ page, samples }) => {
    await open(page, samples.bill, NARROW);
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Water, third quarter');
    await title.press('Enter');
    await expect.poll(async () => (await read(page, samples.bill)).title).toBe('Water, third quarter');

    await summary(page).click();
    const box = sheet(page);
    await box.getByRole('button', { name: /^Date/ }).click();
    await box.getByLabel('Date').fill('2026-03-02');
    await box.getByLabel('Date').press('Enter');
    for (const [label, value] of [['Sender', 'Lark Mutual'], ['Type', 'Policy'], ['Person', 'Robin']]) {
      await box.getByRole('button', { name: new RegExp(`^${label}`) }).click();
      await box.getByRole('combobox', { name: label }).fill(value);
      await box.getByRole('combobox', { name: label }).press('Enter');
    }
    await box.getByRole('button', { name: /^Collection/ }).click();
    const collection = box.getByRole('combobox', { name: 'Collection' });
    const to = await collection.locator('option:not([selected]):not([disabled])').first().textContent();
    await collection.selectOption({ label: to });
    await box.getByRole('button', { name: 'Add tag' }).click();
    await box.getByRole('combobox', { name: 'New tag' }).fill('quarterly');
    await box.getByRole('combobox', { name: 'New tag' }).press('Enter');
    await box.getByRole('textbox', { name: 'Note' }).fill('Paid by direct debit');
    await box.getByRole('button', { name: 'Close' }).click();

    await expect.poll(async () => {
      const d = await read(page, samples.bill);
      return [d.date, d.sender?.name, d.type?.name, d.person?.name, d.collection.name, d.tags.some((t) => t.name === 'quarterly'), d.note];
    }).toEqual(['2026-03-02', 'Lark Mutual', 'Policy', 'Robin', to, true, 'Paid by direct debit']);
    await expect(summary(page)).toContainText('2 Mar 2026 · Lark Mutual · Policy · Robin');
  });

  // On a phone the head stands above the window while page 2 is read.
  for (const [where, size] of [['beside the paper', WIDE], ['above the paper', NARROW]]) {
    test(`a save that makes the title longer, ${where}, moves nothing being read`, async ({ page, samples }) => {
      await open(page, samples.bill, size);
      await expect(leaf(page, 2).locator('img')).toBeVisible();
      await leaf(page, 2).evaluate((el) => window.scrollBy({ top: el.getBoundingClientRect().top - 100, behavior: 'instant' }));
      await frames(page);
      const top = () => leaf(page, 2).evaluate((el) => el.getBoundingClientRect().top);
      const was = await top();
      await page.evaluate(async () => {
        const long = 'The water bill for the house and the garden tap, from July to the end of September, paid';
        await (await window.appModule('document/state.js')).patch({ title: long }, 'title', long);
      });
      await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(/garden tap/);
      await frames(page);
      expect(Math.abs(await top() - was)).toBeLessThanOrEqual(1);
    });
  }

  test('a window that turns wide while a note is typed keeps what was typed', async ({ page, samples }) => {
    await open(page, samples.bill, NARROW);
    await summary(page).click();
    await sheet(page).getByRole('textbox', { name: 'Note' }).fill('Keep this');
    await page.setViewportSize(WIDE);
    await expect(sheet(page)).toHaveCount(0);
    await expect(side(page).getByRole('textbox', { name: 'Note' })).toHaveValue('Keep this');
    await expect.poll(async () => (await read(page, samples.bill)).note).toBe('Keep this');
    await side(page).getByRole('textbox', { name: 'Title' }).fill('Typed while wide');
    await page.setViewportSize(NARROW);
    await expect(page.locator('.doc-top').getByRole('textbox', { name: 'Title' })).toHaveValue('Typed while wide');
    expect(await twice(page)).toEqual([]);
  });
});

test('Back closes the sheet and stays on the document', async ({ page, samples }) => {
  await open(page, samples.bill, NARROW);
  await summary(page).click();
  await expect(sheet(page)).toBeVisible();
  await page.goBack();
  await expect(sheet(page)).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`#/doc/${samples.bill}$`));
});

for (const [where, size] of [['beside', WIDE], ['above', NARROW]]) {
  test(`${where} the paper, a list gives the way along it, and without one only the way back`, async ({ page, samples }) => {
    await open(page, samples.bill, size);
    await expect(page.getByRole('link', { name: 'Library' }).and(page.locator('.back'))).toBeVisible();
    await expect(along(page)).toHaveCount(0);
    await listed(page, [samples.bill, samples.receipt]);
    await expect(along(page)).toContainText('1 of 2');
    await along(page).getByRole('button', { name: 'Next document' }).click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${samples.receipt}$`));
    await expect(along(page)).toContainText('2 of 2');
  });
}

test('a file with no pages offers Download on the page wherever its details are out of sight', async ({ page, samples }) => {
  await page.route(`**/api/documents/${samples.bill}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), pages: 0, page_sizes: [] } });
  });
  await page.route('**/api/documents/*/text?*', (route) => route.fulfill({ json: { text: '', ranges: [] } }));
  await open(page, samples.bill, { width: 820, height: 1180 });
  await expect(page.locator('.reader').getByRole('link', { name: 'Download' })).toBeVisible();
});

test.describe('someone who may only read', () => {
  test.use({ user: 'robin' });

  for (const [where, size] of [['beside', WIDE], ['above', NARROW]]) {
    test(`reads everything ${where} the paper and is offered no change`, async ({ page }) => {
      const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
      const { id } = documents.find((d) => d.status === 'ready' && d.sender);
      const { actions } = await read(page, id);
      await open(page, id, size);
      if (size === NARROW) await summary(page).click();
      const box = size === NARROW ? sheet(page) : side(page);
      await expect(box.locator('.drow[data-key="sender"]')).toBeVisible();
      await expect(box.getByRole('link', { name: 'Download' })).toHaveCount(actions.includes('download') ? 1 : 0);
      await box.getByRole('button', { name: 'History' }).click();
      await expect(box.getByText('Came in')).toBeVisible();
      await expect(page.locator('.docframe, .doc-sheet').locator('button.edit, textarea, .tags-edit button')).toHaveCount(0);
      await expect(page.getByRole('button', { name: /More actions|Move to Trash|Undo/ })).toHaveCount(0);
    });
  }
});
