// A document's details: beside the paper on a wide window, above it and in a sheet on a narrow one.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });
test.describe.configure({ mode: 'parallel' });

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
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-card img').first().waitFor();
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
    '[data-key="people"]', '.drow[data-key="collection"]', '[data-key="tags"]', '[data-key="note"] textarea', '.acts-row', '.history-h'];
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
  for (const name of [/^Date/, /^Sender/, /^Type/, 'Add person', /^Collection/, 'Add tag', 'More actions', 'Move to Trash', 'History']) {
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
    for (const [label, value] of [['Sender', 'Lark Mutual'], ['Type', 'Policy']]) {
      await box.getByRole('button', { name: new RegExp(`^${label}`) }).click();
      await box.getByRole('combobox', { name: label }).fill(value);
      await box.getByRole('combobox', { name: label }).press('Enter');
    }
    await box.getByRole('button', { name: 'Add person' }).click();
    await box.getByRole('combobox', { name: 'Find or add a person' }).fill('Robin');
    await box.getByRole('combobox', { name: 'Find or add a person' }).press('Enter');
    await box.getByRole('button', { name: /^Collection/ }).click();
    const collection = box.getByRole('combobox', { name: 'Collection' });
    const to = await collection.locator('option:not([selected]):not([disabled])').first().textContent();
    await collection.selectOption({ label: to });
    await box.getByRole('button', { name: 'Add tag' }).click();
    await box.getByRole('combobox', { name: 'Find or add a tag' }).fill('quarterly');
    await box.getByRole('combobox', { name: 'Find or add a tag' }).press('Enter');
    await box.getByRole('textbox', { name: 'Note' }).fill('Paid by direct debit');
    await box.getByRole('button', { name: 'Close' }).click();

    await expect.poll(async () => {
      const d = await read(page, samples.bill);
      return [d.date, d.sender?.name, d.type?.name, d.people.some((p) => p.name === 'Robin'), d.collection.name, d.tags.some((t) => t.name === 'quarterly'), d.note];
    }).toEqual(['2026-03-02', 'Lark Mutual', 'Policy', true, to, true, 'Paid by direct debit']);
    await expect(summary(page)).toContainText(/2 Mar 2026 · Lark Mutual · Policy · .*Robin/);
  });

  test('a save begun on the page is said in the sheet, and leaves nothing covered once it is done', async ({ page, samples }) => {
    await page.setViewportSize({ width: 320, height: 640 });
    await listed(page, [samples.bill, samples.receipt]);
    await expect(along(page)).toContainText('1 of 2');
    let release;
    const gate = new Promise((resolve) => { release = resolve; });
    await page.route(`**/api/documents/${samples.bill}`, async (route) => {
      if (route.request().method() === 'PATCH') await gate;
      await route.fallback();
    });
    const paper = () => leaf(page, 1).evaluate((el) => el.getBoundingClientRect().top);
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Water again');
    await title.press('Enter');
    await title.blur();
    await frames(page);
    const was = await paper();

    await summary(page).click();
    const status = sheet(page).getByRole('status');
    await expect(status).toHaveText('Saving');
    // One save is announced once: the page behind the sheet says nothing.
    await expect(page.locator('#savepill')).toHaveAttribute('aria-hidden', 'true');
    release();
    await expect(status).toHaveText('Saved');
    // A field focused while the sheet is still sliding up scrolls the page to reach it, which no finger could do.
    await sheet(page).evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
    const note = sheet(page).getByRole('textbox', { name: 'Note' });
    // As a finger does: a filled box scrolls the page behind the sheet.
    await note.click();
    await note.pressSequentially('Paid');
    await note.blur();
    await expect(status).toHaveText('Saved');
    await sheet(page).getByRole('button', { name: 'Close' }).click();

    await expect(page.locator('#savepill')).toHaveText('Saved');
    await expect(page.locator('#savepill')).not.toHaveAttribute('aria-hidden');
    const covered = await page.evaluate(() => {
      const pill = document.querySelector('#savepill .pill').getBoundingClientRect();
      return ['.along .back', '.along-n', '.doc-title', '.summary'].filter((s) => {
        const r = document.querySelector(s).getBoundingClientRect();
        return pill.left < r.right && pill.right > r.left && pill.top < r.bottom && pill.bottom > r.top;
      });
    });
    expect(covered).toEqual([]);
    expect(Math.abs(await paper() - was)).toBeLessThanOrEqual(1);
  });

  test('where a date is asked for, the sheet says what is wrong with the one typed in it', async ({ page, samples, expectError }) => {
    // A phone's calendar opens by itself and would take the keys.
    await page.addInitScript(() => { delete HTMLInputElement.prototype.showPicker; });
    const path = `/api/documents/${samples.bill}`;
    let broken = true;
    await page.route(`**${path}`, async (route) => {
      if (route.request().method() === 'PATCH') return broken ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback();
      const response = await route.fetch();
      return route.fulfill({ response, json: { ...await response.json(), status: 'needs', fix: 'date', date: '', reason: 'No date found' } });
    });
    expectError(500, path);
    await open(page, samples.bill, NARROW);
    await summary(page).click();
    const box = sheet(page);
    const type = async (date) => {
      await box.getByRole('button', { name: /^Date/ }).click();
      const input = box.getByLabel('Date', { exact: true });
      await input.dispatchEvent('keydown', { key: '1' });
      await input.fill(date);
      await input.press('Enter');
    };
    await type('1800-01-01');
    await expect(box.getByRole('alert')).toContainText('use a date from 1900');
    await box.getByRole('button', { name: 'Discard' }).click();
    await expect(box.getByRole('alert')).toHaveCount(0);

    await type('2026-03-02');
    await expect(box.getByRole('alert')).toContainText('Not saved');
    await expect(box.getByRole('button', { name: 'Discard' })).toBeVisible();
    broken = false;
    await box.getByRole('button', { name: 'Retry' }).click();
    await expect.poll(async () => (await read(page, samples.bill)).date).toBe('2026-03-02');
    await expect(box.getByRole('alert')).toHaveCount(0);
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
      const { id } = documents.find((d) => d.status === 'ready' && d.sender && d.people.length);
      const { actions, people } = await read(page, id);
      await open(page, id, size);
      if (size === NARROW) await summary(page).click();
      const box = size === NARROW ? sheet(page) : side(page);
      await expect(box.locator('.drow[data-key="sender"]')).toBeVisible();
      await expect(box.locator('[data-key="people"] .chip')).toHaveText(people.map((p) => p.name));
      await expect(box.getByRole('link', { name: 'Download' })).toHaveCount(actions.includes('download') ? 1 : 0);
      await box.getByRole('button', { name: 'History' }).click();
      await expect(box.getByText('Came in')).toBeVisible();
      await expect(page.locator('.docframe, .doc-sheet').locator('button.edit, textarea, .tags-edit button')).toHaveCount(0);
      await expect(page.getByRole('button', { name: /More actions|Move to Trash|Undo/ })).toHaveCount(0);
    });
  }
});

test.describe('the sheet of a phone on its side', () => {
  test.use({ ownStandin: true });

  test('the sheet says that a save is done however far down it is read', async ({ page, samples }) => {
    await open(page, samples.bill, { width: 844, height: 390 });
    await summary(page).click();
    await sheet(page).getByRole('button', { name: 'History' }).click();
    const note = sheet(page).getByRole('textbox', { name: 'Note' });
    await note.fill('Paid');
    await sheet(page).evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await note.evaluate((el) => el.blur());
    await expect(sheet(page).getByRole('status')).toHaveText('Saved');
    await expect(sheet(page).getByRole('status')).toBeInViewport({ ratio: 0.99 });
  });
});

test('a tablet turned while a field is being typed in leaves the keyboard on that field', async ({ page, samples }) => {
  const upright = { width: 820, height: 1180 };
  const turned = { width: 1180, height: 820 };
  await open(page, samples.bill, upright);
  await page.locator('.doc-top').getByRole('textbox', { name: 'Title' }).focus();
  await page.setViewportSize(turned);
  await expect(side(page).getByRole('textbox', { name: 'Title' })).toBeFocused();
  await page.setViewportSize(upright);
  await expect(page.locator('.doc-top').getByRole('textbox', { name: 'Title' })).toBeFocused();
  await summary(page).click();
  await expect(sheet(page)).toBeVisible();
  await page.setViewportSize(turned);
  await expect(sheet(page)).toHaveCount(0);
  await expect(page.locator('#page')).toBeFocused();
});

test.describe('printing', () => {
  test.use({ ownStandin: true });

  test('a change drawn while the page is laid out for paper leaves a wide window its details', async ({ page, samples }) => {
    await open(page, samples.bill, WIDE);
    await page.emulateMedia({ media: 'print' });
    // The paper's width.
    await page.setViewportSize(NARROW);
    await page.evaluate(async () => (await window.appModule('document/state.js')).patch({ title: 'Printed' }, 'title', 'Printed'));
    await page.setViewportSize(WIDE);
    await page.emulateMedia({ media: 'screen' });
    await page.evaluate(() => dispatchEvent(new Event('afterprint')));
    await expect(side(page).locator('.drow[data-key="sender"]')).toBeVisible();
  });
});

test('the last row of an opened history can be scrolled clear of the faded foot', async ({ page, samples }) => {
  await open(page, samples.bill, { width: 1280, height: 520 });
  await side(page).getByRole('button', { name: 'History' }).click();
  const last = side(page).locator('.drow[data-key="via"]');
  await expect(last).toBeVisible();
  await expect.poll(() => side(page).evaluate((el) => {
    el.scrollTop = el.scrollHeight;
    return Math.round(el.querySelector('.drow[data-key="via"]').getBoundingClientRect().bottom - document.querySelector('.fade-bottom').getBoundingClientRect().top);
  })).toBeLessThanOrEqual(0);
});

// How far the focused control reaches into the fade at the foot of the window.
const faded = (page) => page.evaluate(() => Math.round(document.activeElement.getBoundingClientRect().bottom - document.querySelector('.fade-bottom').getBoundingClientRect().top));

test('tabbing down a tall panel keeps the focused row clear of its faded foot', async ({ page, samples, browserName }) => {
  // WebKit on a Mac tabs past buttons without Alt.
  const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
  await open(page, samples.bill, { width: 1280, height: 520 });
  await side(page).getByRole('textbox', { name: 'Title' }).focus();
  for (let i = 0; i < 12; i++) {
    await page.keyboard.press(tab);
    await expect(side(page).locator(':focus')).toHaveCount(1);
    // Where the panel comes to rest.
    const name = await page.evaluate(() => document.activeElement.ariaLabel || document.activeElement.textContent);
    await expect.poll(() => faded(page), name).toBeLessThanOrEqual(0);
  }
});

test('someone who asked for less motion sees the history open without a turning arrow', async ({ page, samples }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await open(page, samples.bill, WIDE);
  await expect(side(page).locator('.history-h > .i')).toHaveCSS('transition-duration', '0s');
});

test.describe('filing again', () => {
  test.use({ ownStandin: true });

  test('filing again with an answer picked and not saved asks before it is run', async ({ page, samples }) => {
    let runs = 0;
    page.on('request', (r) => { if (r.url().endsWith(`/api/documents/${samples.certificate}/rerun`)) runs++; });
    await open(page, samples.certificate, WIDE);
    const picked = side(page).locator('.callout [data-q="0"] .ask-c > button:not(.ask-see)').first();
    // A press just after a question appears is not taken.
    await expect(async () => {
      await picked.click();
      await expect(picked).toHaveAttribute('aria-pressed', 'true', { timeout: 100 });
    }).toPass();
    const again = async () => {
      await side(page).getByRole('button', { name: 'More actions' }).click();
      await page.getByRole('menuitem', { name: /File again with AI/ }).click();
    };
    const ask = page.getByRole('dialog', { name: 'File again with AI?' });
    await again();
    await ask.getByRole('button', { name: 'Keep editing' }).click();
    await expect(ask).toHaveCount(0);
    await expect(picked).toHaveAttribute('aria-pressed', 'true');
    expect(runs).toBe(0);
    await again();
    await ask.getByRole('button', { name: 'File again' }).click();
    await expect.poll(() => runs).toBe(1);
  });
});

test('discarding a name with a quote in it keeps the keyboard', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.bill}`;
  await open(page, samples.bill, WIDE);
  await page.route(`**${path}`, (route) => (route.request().method() === 'PATCH' ? route.abort() : route.fallback()));
  expectError(0, path);
  const add = side(page).getByRole('button', { name: 'Add person' });
  await add.click();
  const box = side(page).getByRole('combobox', { name: 'Find or add a person' });
  await box.fill('Sam "Sammy" Example');
  await box.press('Enter');
  await side(page).getByRole('button', { name: 'Discard' }).press('Enter');
  await expect(add).toBeFocused();
});

test('a note half typed when the document turns out to be gone is said back and not sent', async ({ page, samples, expectError }) => {
  const path = `/api/documents/${samples.bill}`;
  await open(page, samples.bill, NARROW);
  await summary(page).click();
  await sheet(page).getByRole('textbox', { name: 'Note' }).fill('Half a thought');
  let sent = 0;
  await page.route(`**${path}`, (route) => {
    if (route.request().method() === 'PATCH') sent++;
    return route.fulfill({ status: 404, json: { error: 'Not found' } });
  });
  expectError(404, path);
  await page.evaluate(() => dispatchEvent(new Event('archive:uploaded')));
  await expect(page.getByRole('alert')).toContainText('Half a thought');
  await expect(sheet(page)).toHaveCount(0);
  await frames(page);
  expect(sent).toBe(0);
});

test('with names that cannot be looked up, a second Enter in the details adds the one typed', async ({ page, standin, samples, expectError }) => {
  await open(page, samples.certificate, WIDE);
  await page.route('**/api/values/**', (route) => route.abort());
  for (let n = 0; n < 8; n++) expectError(0, `${standin.url}/api/values/`);
  await side(page).getByRole('button', { name: 'Add person' }).click();
  const box = side(page).getByRole('combobox', { name: 'Find or add a person' });
  await box.fill('Robin Example');
  await box.press('Enter');
  await expect(page.getByRole('option', { name: 'Add “Robin Example”' })).toHaveAttribute('aria-selected', 'true');
  await box.press('Enter');
  await expect.poll(async () => JSON.stringify(await read(page, samples.certificate))).toContain('Robin Example');
});
